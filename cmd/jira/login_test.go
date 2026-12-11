package main

import (
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

func noConfigWritten(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(os.Getenv("JIRA_CONFIG")); err == nil {
		t.Fatalf("config was written: %v", readSavedConfig(t))
	}
}

func seed(t *testing.T, s string) {
	seedConfig = s
	t.Cleanup(func() { seedConfig = "" })
}

// origin is the keychain account of the fake server runCLI started.
func origin() string { return config.Origin(os.Getenv("JIRA_URL")) }

func TestLoginVerifiesAndSaves(t *testing.T) {
	withStdin(t, " pat-123 ")
	out, calls, err := runCLI(t, okJSON(`{"accountId":"a1","displayName":"Ann"}`),
		"login", "--url", "{{URL}}/", "--email", " ann@example.com ", "--token-stdin", "--insecure")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/myself" {
		t.Fatalf("calls = %+v", calls)
	}
	if got := calls[0].Header.Get("Authorization"); got != basicAuth("ann@example.com", "pat-123") {
		t.Errorf("Authorization = %q", got)
	}
	info, err := os.Stat(os.Getenv("JIRA_CONFIG"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config: %v %v", info, err)
	}
	s := readSavedConfig(t)
	if s["url"] != os.Getenv("JIRA_URL") || s["email"] != "ann@example.com" || s["token"] != "pat-123" || s["insecure"] != true || s["api_url"] != nil {
		t.Errorf("saved = %v", s)
	}
	if !strings.Contains(out, "saved ") || !strings.Contains(out, "route: site") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginWithBadCredentialsSavesNothing(t *testing.T) {
	withStdin(t, "bad")
	_, _, err := runCLI(t, func(c call, w http.ResponseWriter) {
		w.WriteHeader(401)
		io.WriteString(w, `{"message":"Unauthorized"}`)
	}, "login", "--url", "{{URL}}", "--email", "a@x", "--token-stdin")
	if err == nil || !strings.Contains(err.Error(), "login failed, nothing saved") || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("err = %v", err)
	}
	noConfigWritten(t)
}

func TestLoginResolvesTheGatewayAndSavesAPIURL(t *testing.T) {
	var gwCalls []string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gwCalls = append(gwCalls, r.URL.Path+" "+r.Header.Get("Authorization"))
		io.WriteString(w, `{"accountId":"a1"}`)
	}))
	t.Cleanup(gw.Close)
	old := client.GatewayBase
	client.GatewayBase = gw.URL + "/ex/jira"
	t.Cleanup(func() { client.GatewayBase = old })

	withStdin(t, "scoped")
	out, calls, err := runCLI(t, func(c call, w http.ResponseWriter) {
		if c.Path == "/_edge/tenant_info" {
			io.WriteString(w, `{"cloudId":"cid-1"}`)
			return
		}
		w.WriteHeader(401)
		io.WriteString(w, `{"message":"Unauthorized"}`)
	}, "login", "--url", "{{URL}}", "--email", "a@x", "--token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1].Path != "/_edge/tenant_info" || calls[1].Header.Get("Authorization") != "" {
		t.Errorf("site calls = %+v", calls)
	}
	if len(gwCalls) != 1 || gwCalls[0] != "/ex/jira/cid-1/rest/api/2/myself "+basicAuth("a@x", "scoped") {
		t.Errorf("gateway calls = %v", gwCalls)
	}
	if s := readSavedConfig(t); s["api_url"] != gw.URL+"/ex/jira/cid-1" {
		t.Errorf("saved = %v", s)
	}
	if !strings.Contains(out, "route: gateway") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginStoresTokenInKeychain(t *testing.T) {
	kc := useFakeKeychain(t)
	seed(t, `{"url":"{{URL}}","email":"a@x","token":"pat-1"}`)
	withStdin(t, "tp-1")
	out, _, err := runCLI(t, nil, "login", "--tempo-token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if kc[origin()] != "pat-1" || kc["tempo:"+origin()] != "tp-1" || len(kc) != 2 {
		t.Errorf("keychain = %v", kc)
	}
	s := readSavedConfig(t)
	if s["token"] != nil || s["tempo_token"] != nil || s["token_in_keychain"] != true || s["tempo_token_in_keychain"] != true {
		t.Errorf("saved = %v", s)
	}
	if !strings.Contains(out, "(token in the keychain, tempo token in the keychain)") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginTokenStdinReplacesKeychainToken(t *testing.T) {
	kc := useFakeKeychain(t)
	seed(t, `{"url":"{{URL}}","email":"a@x","token_in_keychain":true}`)
	withStdin(t, "  new-pat \n")
	_, calls, err := runCLI(t, nil, "login", "--token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if kc[origin()] != "new-pat" {
		t.Errorf("keychain = %v", kc)
	}
	if calls[0].Header.Get("Authorization") != basicAuth("a@x", "new-pat") {
		t.Errorf("verified with %q", calls[0].Header.Get("Authorization"))
	}
}

func TestLoginTempoTokenAloneKeepsTheJiraLoginAndSendsNothing(t *testing.T) {
	kc := useFakeKeychain(t)
	primeRun = func(u string) { kc[config.Origin(u)] = "jira-secret" }
	seed(t, `{"url":"{{URL}}","api_url":"{{URL}}/gw","email":"a@x","token_in_keychain":true}`)
	withStdin(t, " tempo-secret \r\n")
	_, calls, err := runCLI(t, nil, "login", "--tempo-token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Errorf("a Tempo-only login sent %d request(s)", len(calls))
	}
	s := readSavedConfig(t)
	if s["email"] != "a@x" || s["token_in_keychain"] != true || s["api_url"] != os.Getenv("JIRA_URL")+"/gw" || s["tempo_token_in_keychain"] != true || s["tempo_token"] != nil {
		t.Errorf("saved = %v", s)
	}
	if kc["tempo:"+origin()] != "tempo-secret" || kc[origin()] != "jira-secret" {
		t.Errorf("keychain = %v", kc)
	}
}

func TestLoginTempoTokenWithoutKeychainGoesToTheFile(t *testing.T) {
	seed(t, `{"url":"{{URL}}","email":"a@x","token":"jt"}`)
	withStdin(t, "tp\n")
	if _, calls, err := runCLI(t, nil, "login", "--tempo-token-stdin"); err != nil || len(calls) != 0 {
		t.Fatalf("%v %v", err, calls)
	}
	if s := readSavedConfig(t); s["tempo_token"] != "tp" || s["token"] != "jt" {
		t.Errorf("saved = %v", s)
	}
}

func TestLoginTempoTokenAloneNeedsASavedJiraLogin(t *testing.T) {
	for _, saved := range []string{``, `{"url":"https://x.atlassian.net","email":"a@x"}`, `{"url":"https://x.atlassian.net","token":"t"}`} {
		seed(t, saved)
		withStdin(t, "tp\n")
		_, _, err := runCLI(t, nil, "login", "--tempo-token-stdin")
		if !errors.As(err, new(usageError)) {
			t.Errorf("saved %q: err = %v, want usageError", saved, err)
		}
	}
}

func TestLoginJiraTokenOnSameSiteKeepsTheTempoToken(t *testing.T) {
	kc := useFakeKeychain(t)
	primeRun = func(u string) { kc[config.Origin(u)] = "old"; kc["tempo:"+config.Origin(u)] = "keep-me" }
	seed(t, `{"url":"{{URL}}","email":"a@x","token_in_keychain":true,"tempo_token_in_keychain":true}`)
	withStdin(t, "new")
	if _, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--token-stdin"); err != nil {
		t.Fatal(err)
	}
	if kc[origin()] != "new" || kc["tempo:"+origin()] != "keep-me" {
		t.Errorf("keychain = %v", kc)
	}
	if s := readSavedConfig(t); s["tempo_token_in_keychain"] != true || s["token_in_keychain"] != true || s["email"] != "a@x" {
		t.Errorf("saved = %v", s)
	}
}

func TestLoginNewSiteDropsEverythingSaved(t *testing.T) {
	kc := useFakeKeychain(t)
	kc["https://a.example.com"] = "a-pat"
	kc["tempo:https://a.example.com"] = "a-tempo"
	seed(t, `{"url":"https://a.example.com","api_url":"https://api.atlassian.com/ex/jira/old","email":"old@x","token_in_keychain":true,"tempo_token_in_keychain":true,"insecure":true,"ca_file":"/etc/a-ca.pem"}`)
	withStdin(t, "b-pat")
	_, calls, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--email", "new@x", "--token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if got := calls[0].Header.Get("Authorization"); got != basicAuth("new@x", "b-pat") {
		t.Errorf("verified with %q", got)
	}
	if len(kc) != 1 || kc[origin()] != "b-pat" {
		t.Errorf("keychain = %v (both old items must go)", kc)
	}
	s := readSavedConfig(t)
	for _, k := range []string{"api_url", "tempo_token", "tempo_token_in_keychain", "insecure", "ca_file"} {
		if s[k] != nil {
			t.Errorf("%s survived the site change: %v", k, s)
		}
	}
	if s["email"] != "new@x" || s["token_in_keychain"] != true {
		t.Errorf("saved = %v", s)
	}
}

func TestLoginNewSiteNeedsEmailAndToken(t *testing.T) {
	seed(t, `{"url":"https://a.example.com","email":"old@x","token":"a-pat","tempo_token":"a-tempo"}`)
	// No email and no way to ask for one: a usage error, and nothing changes.
	withStdin(t, "b")
	_, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--token-stdin")
	if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "--email") {
		t.Fatalf("err = %v", err)
	}
	if s := readSavedConfig(t); s["email"] != "old@x" || s["token"] != "a-pat" || s["tempo_token"] != "a-tempo" {
		t.Errorf("config changed: %v", s)
	}
}

func TestLoginNewSiteDropsInsecureAndCAFileUnlessPassedAgain(t *testing.T) {
	seed(t, `{"url":"https://a.example.com","email":"e@x","token":"t","insecure":true,"ca_file":"/etc/a-ca.pem"}`)
	withStdin(t, "P")
	if _, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--email", "e@x", "--token-stdin"); err != nil {
		t.Fatal(err)
	}
	if s := readSavedConfig(t); s["insecure"] != nil || s["ca_file"] != nil {
		t.Errorf("saved = %v", s)
	}
	seed(t, `{"url":"https://a.example.com","email":"e@x","token":"t"}`)
	withStdin(t, "P")
	if _, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--email", "e@x", "--token-stdin", "--insecure"); err != nil {
		t.Fatal(err)
	}
	if s := readSavedConfig(t); s["insecure"] != true {
		t.Errorf("saved = %v, want insecure kept", s)
	}
}

func TestLoginSameSiteKeepsSavedCredentials(t *testing.T) {
	seed(t, `{"url":"{{URL}}","email":"e@x","token":"a-pat"}`)
	_, calls, err := runCLI(t, nil, "login", "--url", "{{URL}}/", "--insecure")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Header.Get("Authorization") != basicAuth("e@x", "a-pat") {
		t.Errorf("verified with %q", calls[0].Header.Get("Authorization"))
	}
	if s := readSavedConfig(t); s["token"] != "a-pat" || s["email"] != "e@x" || s["insecure"] != true {
		t.Errorf("saved = %v", s)
	}
}

// runCLI's JIRA_* environment must never be written to the config file or used
// to verify the login.
func TestLoginIgnoresTheEnvironment(t *testing.T) {
	seed(t, `{"url":"{{URL}}","email":"file@x","token":"file-token"}`)
	_, calls, err := runCLI(t, nil, "login", "--email", "new@x")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Header.Get("Authorization") != basicAuth("new@x", "file-token") {
		t.Errorf("verified with %q", calls[0].Header.Get("Authorization"))
	}
	data, _ := os.ReadFile(os.Getenv("JIRA_CONFIG"))
	if strings.Contains(string(data), "test-token") || strings.Contains(string(data), "tester@example.com") {
		t.Fatalf("environment leaked into the config file: %s", data)
	}
}

func TestLoginUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"pat\n", []string{"--token-stdin", "--tempo-token-stdin"}},
		{" \n", []string{"--url", "{{URL}}", "--email", "a@x", "--token-stdin"}},
		{" \n", []string{"--url", "{{URL}}", "--email", "a@x", "--tempo-token-stdin"}},
		{"t\n", []string{"--url", "{{URL}}", "--email", "", "--token-stdin"}},
		{"t\n", []string{"https://j.example.com", "--token-stdin"}},
		{"", []string{"--url", "{{URL}}", "--email", "a@x"}}, // no token and nothing to read one from
	} {
		withStdin(t, tc.stdin)
		_, calls, err := runCLI(t, nil, append([]string{"login"}, tc.args...)...)
		if !errors.As(err, new(usageError)) {
			t.Errorf("%v: err = %v, want usageError", tc.args, err)
		}
		if len(calls) != 0 {
			t.Errorf("%v: sent %d request(s)", tc.args, len(calls))
		}
		noConfigWritten(t)
	}
	// The Server-era flags and the argv token flags are gone: a token on the
	// command line would show in the process list.
	for _, f := range []string{"--user", "--password", "--token", "--tempo-token"} {
		_, _, err := runCLI(t, nil, "login", f, "x")
		if !errors.As(err, new(flagError)) {
			t.Errorf("%s: err = %v, want a flag error", f, err)
		}
	}
}

func TestLoginPromptsEmailAndToken(t *testing.T) {
	seed(t, `{"url":"{{URL}}"}`)
	withStdin(t, "  ann@example.com \r\n pat-from-prompt\r\n")
	_, calls, err := runCLI(t, nil, "login")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Header.Get("Authorization") != basicAuth("ann@example.com", "pat-from-prompt") {
		t.Errorf("verified with %q", calls[0].Header.Get("Authorization"))
	}
	if s := readSavedConfig(t); s["email"] != "ann@example.com" || s["token"] != "pat-from-prompt" {
		t.Errorf("saved = %v", s)
	}
}

func TestLoginStaleKeychainMarkerPrompts(t *testing.T) {
	kc := useFakeKeychain(t) // marker set, but the item was deleted by hand
	seed(t, `{"url":"{{URL}}","email":"a@x","token_in_keychain":true}`)
	withStdin(t, "typed\n")
	if _, _, err := runCLI(t, nil, "login"); err != nil {
		t.Fatal(err)
	}
	if kc[origin()] != "typed" {
		t.Errorf("keychain = %v", kc)
	}
}

func TestLoginKeepsKeychainTokenWithoutPrompt(t *testing.T) {
	kc := useFakeKeychain(t)
	primeRun = func(u string) { kc[config.Origin(u)] = "pat" }
	seed(t, `{"url":"{{URL}}","email":"a@x","token_in_keychain":true}`)
	withStdin(t, "") // a prompt would fail on EOF
	_, calls, err := runCLI(t, nil, "login", "--insecure")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Header.Get("Authorization") != basicAuth("a@x", "pat") {
		t.Errorf("verified with %q", calls[0].Header.Get("Authorization"))
	}
	if s := readSavedConfig(t); s["token_in_keychain"] != true || s["insecure"] != true || kc[origin()] != "pat" {
		t.Errorf("saved = %v, keychain = %v", s, kc)
	}
}

func TestLoginKeychainFailureKeepsTokenInFile(t *testing.T) {
	config.Keychain = failingKeychain{fakeKeychain{}}
	t.Cleanup(func() { config.Keychain = nil })
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	seed(t, `{"url":"{{URL}}","email":"a@x","token":"pat"}`)
	withStdin(t, "tp")
	if _, _, err := runCLI(t, nil, "login", "--tempo-token-stdin"); err != nil {
		t.Fatal(err)
	}
	if s := readSavedConfig(t); s["token"] != "pat" || s["tempo_token"] != "tp" || s["token_in_keychain"] != nil || s["tempo_token_in_keychain"] != nil {
		t.Errorf("saved = %v", s)
	}
	if !strings.Contains(b.String(), "keychain locked") {
		t.Errorf("stderr = %q", b.String())
	}
}

func TestLoginSavesAbsoluteCAFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// Any valid certificate will do: the fake server speaks plain HTTP.
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsSrv.Close)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	if err := os.WriteFile("corp-ca.pem", pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	withStdin(t, "t")
	if _, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--email", "a@x", "--token-stdin", "--ca-file", "./corp-ca.pem"); err != nil {
		t.Fatal(err)
	}
	got, _ := readSavedConfig(t)["ca_file"].(string)
	if !filepath.IsAbs(got) || filepath.Base(got) != "corp-ca.pem" {
		t.Fatalf("ca_file = %q, want absolute path to corp-ca.pem", got)
	}
	// A missing file is a clear error and nothing is saved over it.
	withStdin(t, "t")
	_, _, err := runCLI(t, nil, "login", "--url", "{{URL}}", "--email", "a@x", "--token-stdin", "--ca-file", "./nope.pem")
	if err == nil || !strings.Contains(err.Error(), "--ca-file") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginExplicitInsecureFalseAndEmptyCAFileClear(t *testing.T) {
	seed(t, `{"url":"{{URL}}","email":"a@x","token":"t","insecure":true,"ca_file":"/etc/test-ca.pem"}`)
	if _, _, err := runCLI(t, nil, "login", "--insecure=false", "--ca-file", ""); err != nil {
		t.Fatal(err)
	}
	s := readSavedConfig(t)
	if s["insecure"] != nil || s["ca_file"] != nil || s["token"] != "t" {
		t.Fatalf("saved = %v", s)
	}
}

func TestLoginRequiresHTTPS(t *testing.T) {
	withStdin(t, "t")
	_, calls, err := runCLI(t, nil, "login", "--url", "http://x.example.com", "--email", "a@x", "--token-stdin")
	if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "--url") || len(calls) != 0 {
		t.Fatalf("err = %v", err)
	}
	noConfigWritten(t)
}
