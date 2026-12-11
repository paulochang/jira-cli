package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

// checkServer fakes the reads `check` makes on Jira. Every permission is
// granted except those in denied; agile is "ok", "scope" (401 scope error) or
// "denied" (403) or "error" (500).
func checkServer(denied map[string]bool, agile string) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		switch c.Path {
		case "/rest/api/2/myself":
			json.NewEncoder(w).Encode(map[string]any{"accountId": "acc-1", "displayName": "J Doe"})
		case "/rest/api/2/mypermissions":
			if !strings.Contains(c.RawQuery, "permissions=") {
				w.WriteHeader(400)
				io.WriteString(w, `{"code":400,"message":"The 'permissions' query parameter is required."}`)
				return
			}
			perms := map[string]any{}
			for _, cp := range capabilities() {
				if cp.perm != "" {
					perms[cp.perm] = map[string]any{"havePermission": !denied[cp.perm]}
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"permissions": perms})
		case "/rest/agile/1.0/board":
			switch agile {
			case "scope":
				w.WriteHeader(401)
				io.WriteString(w, `{"code":401,"message":"Unauthorized; scope does not match"}`)
			case "denied":
				w.WriteHeader(403)
				io.WriteString(w, `{"message":"You do not have permission to see boards."}`)
			case "error":
				w.WriteHeader(500)
			default:
				io.WriteString(w, `{"values":[{"id":1}],"isLast":true}`)
			}
		default:
			w.WriteHeader(500)
		}
	}
}

// tempoFake serves /work-attributes (status 200 or 401) and records the calls.
func cloudTempoFake(t *testing.T, status int) *[]call {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, call{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone()})
		if status != 200 {
			w.WriteHeader(status)
			io.WriteString(w, `{"errors":[{"message":"Token is invalid"}]}`)
			return
		}
		io.WriteString(w, `{"results":[{"key":"_Contract_","type":"ACCOUNT"}]}`)
	}))
	t.Cleanup(srv.Close)
	seedTempoURL, seedTempoToken = srv.URL+"/4", "tempo-tok"
	t.Cleanup(func() { seedTempoURL, seedTempoToken = "", "" })
	return &calls
}

func TestCheckOutput(t *testing.T) {
	tcalls := cloudTempoFake(t, 200)
	out, errOut, calls, code := runAtt(t, checkServer(map[string]bool{"CREATE_ISSUES": true}, "ok"), "check", "--project", "ACM")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	// The notes are advice, not the report: they go to stderr, so a pipe gets clean lines.
	if strings.Contains(out, "note:") || !strings.Contains(errOut, "note: permissions are the user's, not the token's scopes") || !strings.Contains(errOut, "note: Tempo also checks") {
		t.Errorf("notes: stdout %q stderr %q", out, errOut)
	}
	for _, want := range []string{"site: http://127.0.0.1", "route: site http://127.0.0.1", "user: J Doe (acc-1)\n", "project: ACM\n",
		"yes\tread issues, projects", "no\tcreate issues\tissue create\n", "yes\tcomment\tissue comment --body\n", "yes\tTempo: log work\ttempo log\n",
		"board/sprint: yes\n", "tempo: ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	for _, c := range calls {
		if c.Method != "GET" {
			t.Errorf("check sent %s %s; it must only read", c.Method, c.Path)
		}
		if c.Path == "/rest/api/2/mypermissions" && !strings.Contains(c.RawQuery, "projectKey=ACM") {
			t.Errorf("mypermissions query = %q", c.RawQuery)
		}
		if c.Path == "/rest/agile/1.0/board" && !strings.Contains(c.RawQuery, "maxResults=1") {
			t.Errorf("board query = %q", c.RawQuery)
		}
	}
	if len(*tcalls) != 1 || (*tcalls)[0].Path != "/4/work-attributes" || (*tcalls)[0].Header.Get("Authorization") != "Bearer tempo-tok" {
		t.Errorf("tempo calls = %+v", *tcalls)
	}
}

func TestCheckAlwaysSendsThePermissionsParameter(t *testing.T) {
	_, calls, err := runCLI(t, checkServer(nil, "ok"), "check")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if c.Path == "/rest/api/2/mypermissions" && !strings.Contains(c.RawQuery, "BROWSE_PROJECTS") {
			t.Errorf("mypermissions query = %q", c.RawQuery)
		}
	}
}

func TestCheckAgileScopeError(t *testing.T) {
	out, errOut, _, code := runAtt(t, checkServer(nil, "scope"), "check")
	if code != 1 || !strings.Contains(errOut, "check found problems: board/sprint") {
		t.Fatalf("exit %d, stderr %q: a failing agile row must exit 1", code, errOut)
	}
	// The user's permissions are fine; the token's scopes are what is missing.
	if !strings.Contains(out, "board/sprint: no (token scope)\n") || !strings.Contains(out, "yes\tcomment") {
		t.Errorf("stdout:\n%s", out)
	}
	out, _, _, code = runAtt(t, checkServer(nil, "error"), "check")
	if code != 1 || !strings.Contains(out, "board/sprint: no (jira: HTTP 500") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckTempoNotConfigured(t *testing.T) {
	out, _, calls, code := runAtt(t, checkServer(nil, "ok"), "check")
	if code != 0 { // a Tempo token that was never set is not a failure
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "tempo: not configured") || !strings.Contains(out, "no\tTempo: log work") ||
		!strings.Contains(out, "yes\tcomment") || !strings.Contains(out, "project: none given") {
		t.Errorf("stdout:\n%s", out)
	}
	for _, c := range calls {
		if strings.Contains(c.Path, "work-attributes") {
			t.Errorf("Tempo request reached the Jira host: %s", c.Path)
		}
	}
}

func TestCheckTempoRejectsTheToken(t *testing.T) {
	cloudTempoFake(t, 401)
	out, _, _, code := runAtt(t, checkServer(nil, "ok"), "check")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(out, "tempo: tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid (token from TEMPO_TOKEN in the environment)") || !strings.Contains(out, "no\tTempo: log work") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckJSONShape(t *testing.T) {
	cloudTempoFake(t, 200)
	out, _, _, code := runAtt(t, checkServer(map[string]bool{"ASSIGN_ISSUES": true}, "scope"), "check", "--json")
	if code != 1 { // the agile row fails, but the JSON is still printed in full
		t.Fatalf("exit %d, want 1", code)
	}
	// macos/JiraSetup.swift decodes these fields; keep them stable.
	for _, want := range []string{`{"name":"assign","commands":"issue assign","allowed":false}`, `{"name":"comment","commands":"issue comment --body","allowed":true}`, `"user":"J Doe"`, `"displayName":"J Doe"`,
		`"accountId":"acc-1"`, `"capabilities":[`, `"route":{"type":"site","url":"http://127.0.0.1`,
		`"agile":{"allowed":false,"reason":"token scope"}`, `"tempo":{"configured":true,"ok":true}`} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %s: %s", want, out)
		}
	}
	var v struct {
		Server string `json:"server"`
		Route  struct{ Type, URL string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Route.URL != v.Server || v.Route.Type != "site" {
		t.Errorf("decode: %v %+v", err, v)
	}
	seedTempoURL, seedTempoToken = "", ""
	out, _, _, code = runAtt(t, checkServer(nil, "ok"), "check", "--json")
	if code != 0 || !strings.Contains(out, `"tempo":{"configured":false,"ok":false,"error":"no Tempo token configured`) || !strings.Contains(out, `"agile":{"allowed":true}`) {
		t.Errorf("no tempo token: %s", out)
	}
}

func TestCheckTokenStdinAndEmailUseThose(t *testing.T) {
	withStdin(t, "candidate\n")
	_, calls, err := runCLI(t, checkServer(nil, "ok"), "check", "--token-stdin", "--email", "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) == 0 || calls[0].Header.Get("Authorization") != basicAuth("other@example.com", "candidate") {
		t.Errorf("calls = %+v", calls)
	}
}

func TestCheckTempoTokenStdinChecksThatToken(t *testing.T) {
	tcalls := cloudTempoFake(t, 200)
	seedTempoToken = "" // only the stdin token exists
	withStdin(t, "candidate\n")
	out, _, err := runCLI(t, checkServer(nil, "ok"), "check", "--tempo-token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if len(*tcalls) != 1 || (*tcalls)[0].Header.Get("Authorization") != "Bearer candidate" || !strings.Contains(out, "tempo: ok") {
		t.Errorf("tempo calls = %+v\n%s", *tcalls, out)
	}
}

func TestCheckStdinFlagsAreExclusive(t *testing.T) {
	withStdin(t, "x\n")
	_, calls, err := runCLI(t, checkServer(nil, "ok"), "check", "--token-stdin", "--tempo-token-stdin")
	if !errors.As(err, new(usageError)) || len(calls) != 0 {
		t.Errorf("err = %v, calls = %d", err, len(calls))
	}
}

// Saved or environment credentials belong to the configured site.
func TestCheckOtherURLDoesNotGetSavedCredentials(t *testing.T) {
	_, calls, err := runCLI(t, checkServer(nil, "ok"), "check", "--url", "https://other.example.com")
	if err == nil || !strings.Contains(err.Error(), "no credentials configured") || len(calls) != 0 {
		t.Errorf("err = %v, calls = %d", err, len(calls))
	}
}

func TestCheckResolvesTheGatewayAndReportsIt(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/ex/jira/cid-9")
		checkServer(nil, "ok")(call{Path: path, RawQuery: r.URL.RawQuery}, w)
	}))
	t.Cleanup(gw.Close)
	old := client.GatewayBase
	client.GatewayBase = gw.URL + "/ex/jira"
	t.Cleanup(func() { client.GatewayBase = old })
	withStdin(t, "scoped\n")
	out, _, err := runCLI(t, func(c call, w http.ResponseWriter) {
		if c.Path == "/_edge/tenant_info" {
			io.WriteString(w, `{"cloudId":"cid-9"}`)
			return
		}
		w.WriteHeader(401)
	}, "check", "--token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "route: gateway "+gw.URL+"/ex/jira/cid-9\n") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckShowsEnvTokenHidingTheKeychain(t *testing.T) {
	cloudTempoFake(t, 200)
	kc := useFakeKeychain(t)
	primeRun = func(u string) { kc[config.Origin(u)] = "kc-secret" }
	seedConfig = `{"url":"{{URL}}","email":"saved@example.com","token_in_keychain":true,"tempo_token_in_keychain":true}`
	t.Cleanup(func() { seedConfig = "" })
	out, _, err := runCLI(t, checkServer(nil, "ok"), "check")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"jira login: email env (JIRA_EMAIL), token env (JIRA_TOKEN; hides the keychain login saved by jira login)\n",
		"tempo token: env (TEMPO_TOKEN; hides the keychain token saved by jira login)\n"} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "route:") > strings.Index(out, "jira login:") || strings.Contains(out, "kc-secret") {
		t.Errorf("line order or leak:\n%s", out)
	}
	cloudTempoFake(t, 200)
	out, _, err = runCLI(t, checkServer(nil, "ok"), "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	want := `"credentials":{"jira":{"email":"env","shadows":"keychain","token":"env"},"tempo":{"shadows":"keychain","token":"env"}}`
	if !strings.Contains(out, want) {
		t.Errorf("stdout lacks %s: %s", want, out)
	}
}

func TestCheckStdinAndFlagSources(t *testing.T) {
	cloudTempoFake(t, 200)
	withStdin(t, "candidate\n")
	out, _, err := runCLI(t, checkServer(nil, "ok"), "check", "--token-stdin", "--email", "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "jira login: email flag, token stdin\n") || !strings.Contains(out, "tempo token: env (TEMPO_TOKEN)\n") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckOmitsUnconfiguredTempoCredentials(t *testing.T) {
	seedTempoToken = ""
	out, _, err := runCLI(t, checkServer(nil, "ok"), "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"credentials":{"jira":{`) || strings.Contains(out, `"credentials":{"jira":{"email":"env","token":"env"},"tempo"`) {
		t.Errorf("stdout: %s", out)
	}
	out, _, _ = runCLI(t, checkServer(nil, "ok"), "check")
	if strings.Contains(out, "tempo token:") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckExitCode(t *testing.T) {
	// Tempo configured but rejected: the whole report is printed, then exit 1.
	cloudTempoFake(t, 401)
	out, errOut, _, code := runAtt(t, checkServer(nil, "ok"), "check", "--json")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	var v struct {
		Tempo struct{ Configured, OK bool }
		Caps  []map[string]any `json:"capabilities"`
		User  string
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.User != "J Doe" || len(v.Caps) == 0 || !v.Tempo.Configured || v.Tempo.OK {
		t.Errorf("stdout is not the full report: %v %+v\n%s", err, v, out)
	}
	if !strings.Contains(errOut, "check found problems: tempo") {
		t.Errorf("stderr = %q", errOut)
	}
	// Everything configured works: exit 0 and nothing on stderr.
	cloudTempoFake(t, 200)
	if _, errOut, _, code = runAtt(t, checkServer(nil, "ok"), "check", "--json"); code != 0 || errOut != "" {
		t.Errorf("all ok: exit %d, stderr %q", code, errOut)
	}
}

func TestCheckAgileExitRule(t *testing.T) {
	for _, tc := range []struct {
		agile string
		code  int
		want  string
	}{
		{"denied", 0, "board/sprint: no ("}, // the user has no board access: a "no", like the permission rows
		{"scope", 1, "board/sprint: no (token scope)"},
		{"error", 1, "board/sprint: no (jira: HTTP 500"},
	} {
		out, errOut, _, code := runAtt(t, checkServer(nil, tc.agile), "check")
		if code != tc.code || !strings.Contains(out, tc.want) {
			t.Errorf("%s: exit %d (stderr %q), stdout:\n%s", tc.agile, code, errOut, out)
		}
	}
}
