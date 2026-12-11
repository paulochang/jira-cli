package main

// CLI-level tests for the write commands. Every test points the CLI at an
// httptest server (JIRA_URL is overridden and the config file is a temp path),
// so nothing here can reach a real Jira instance.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

type call struct {
	Method, Path, RawQuery string
	Header                 http.Header
	Body                   []byte
}

func (c call) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(c.Body, &m); err != nil {
		t.Fatalf("body is not JSON: %v: %q", err, c.Body)
	}
	return m
}

// seedConfig, when set by a test, is written to the temp config file before run.
// "{{URL}}" in it, and in runCLI's arguments, becomes the fake server's URL.
var seedConfig string

// seedTempoURL and seedTempoToken, when set, become TEMPO_URL and TEMPO_TOKEN
// for the run (a second fake server for the Tempo API).
var seedTempoURL, seedTempoToken string

// primeRun, when set by a test, runs after the fake server starts and before
// the CLI, with the server's URL (to seed keychain items named after it).
var primeRun func(serverURL string)

func basicAuth(email, token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+token))
}

// runCLI runs the CLI against a fake server and returns stdout, the recorded
// requests and run's error.
func runCLI(t *testing.T, h func(c call, w http.ResponseWriter), args ...string) (string, []call, error) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b}
		calls = append(calls, c)
		if h != nil {
			h(c, w)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("JIRA_URL", srv.URL)
	t.Setenv("JIRA_API_URL", srv.URL) // settled route: no tenant_info lookups
	t.Setenv("JIRA_EMAIL", "tester@example.com")
	t.Setenv("JIRA_TOKEN", "test-token")
	t.Setenv("TEMPO_TOKEN", seedTempoToken)
	t.Setenv("TEMPO_URL", seedTempoURL)
	if primeRun != nil {
		primeRun(srv.URL)
		t.Cleanup(func() { primeRun = nil })
	}
	for i, a := range args {
		args[i] = strings.ReplaceAll(a, "{{URL}}", srv.URL)
	}
	t.Setenv("JIRA_CA_FILE", "")
	t.Setenv("JIRA_INSECURE", "")
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if seedConfig != "" {
		if err := os.WriteFile(os.Getenv("JIRA_CONFIG"), []byte(strings.ReplaceAll(seedConfig, "{{URL}}", srv.URL)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		io.Copy(&buf, r)
		done <- buf.String()
	}()
	runErr := run(args)
	os.Stdout = old
	w.Close()
	return strings.TrimSpace(<-done), calls, runErr
}

func okJSON(body string) func(call, http.ResponseWriter) {
	return func(_ call, w http.ResponseWriter) { w.Write([]byte(body)) }
}

func noContent(_ call, w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

const (
	acct1 = "557058:00000000-0000-0000-0000-000000000001"
	acct2 = "557058:00000000-0000-0000-0000-000000000002"
	acct3 = "557058:00000000-0000-0000-0000-000000000003"
)

// userHandler serves the user endpoints from the Cloud fixtures (assignable
// search: users 1-3) and answers everything else with st and body.
func userHandler(t *testing.T, st int, body string) func(c call, w http.ResponseWriter) {
	assignable := fixtureList(t, "assignable")
	return func(c call, w http.ResponseWriter) {
		switch c.Path {
		case "/rest/api/2/user/assignable/search":
			json.NewEncoder(w).Encode(assignable)
		case "/rest/api/2/myself":
			json.NewEncoder(w).Encode(fixture(t, "myself"))
		case "/rest/api/2/user":
			json.NewEncoder(w).Encode(fixture(t, "user_other"))
		default:
			w.WriteHeader(st)
			w.Write([]byte(body))
		}
	}
}

func TestIssueCreateSendsFields(t *testing.T) {
	out, calls, err := runCLI(t, userHandler(t, http.StatusCreated, `{"id":"1","key":"ACM-99"}`),
		"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "Broken",
		"--description", "h1. Hi", "--assignee", "User 2", "--label", "a", "--label", "b",
		"--field", `customfield_10010={"value":"X"}`, "--field", "customfield_2=42", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "ACM-99" {
		t.Fatalf("stdout = %q", out)
	}
	// The name is resolved among the users assignable in the project, then the issue is created.
	if len(calls) != 2 || calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/user/assignable/search" {
		t.Fatalf("calls = %+v", calls)
	}
	if q, _ := url.ParseQuery(calls[0].RawQuery); q.Get("project") != "ACM" || q.Get("query") != "User 2" || q.Get("issueKey") != "" {
		t.Errorf("assignable query = %s", calls[0].RawQuery)
	}
	if calls[1].Method != "POST" || calls[1].Path != "/rest/api/2/issue" {
		t.Fatalf("calls = %+v", calls)
	}
	if got := calls[1].Header.Get("Authorization"); got != basicAuth("tester@example.com", "test-token") {
		t.Fatalf("Authorization = %q", got)
	}
	f := calls[1].json(t)["fields"].(map[string]any)
	want := map[string]any{
		"project":           map[string]any{"key": "ACM"},
		"issuetype":         map[string]any{"name": "Bug"},
		"summary":           "Broken",
		"description":       "h1. Hi",
		"assignee":          map[string]any{"accountId": acct2},
		"labels":            []any{"a", "b"},
		"customfield_10010": map[string]any{"value": "X"},
		"customfield_2":     float64(42),
	}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("fields = %v\nwant   %v", f, want)
	}
}

func TestIssueCreateWithoutAssigneeSendsNone(t *testing.T) {
	_, calls, err := runCLI(t, okJSON(`{"id":"1","key":"ACM-99"}`), "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--apply")
	if err != nil || len(calls) != 1 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
	if _, ok := calls[0].json(t)["fields"].(map[string]any)["assignee"]; ok {
		t.Errorf("body = %s", calls[0].Body)
	}
}

func TestIssueCreateUnknownAssigneeCreatesNothing(t *testing.T) {
	_, calls, err := runCLI(t, okJSON(`[]`), "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--assignee", "Nobody", "--apply")
	if err == nil || !strings.Contains(err.Error(), `no user matches "Nobody"`) {
		t.Fatalf("err = %v", err)
	}
	for _, c := range calls {
		if c.Method == "POST" {
			t.Fatalf("unexpected POST %+v", c)
		}
	}
}

func TestIssueCreateJSONOutput(t *testing.T) {
	out, _, err := runCLI(t, okJSON(`{"id":"1","key":"ACM-99","self":"http://x"}`),
		"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--json", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"id":"1","key":"ACM-99"}` { // pruned: "self" dropped
		t.Fatalf("stdout = %q", out)
	}
}

func TestIssueCreateUsageErrorsMakeNoRequest(t *testing.T) {
	cases := [][]string{
		{"issue", "create", "--type", "Bug", "--summary", "S"},
		{"issue", "create", "--project", "ACM", "--summary", "S"},
		{"issue", "create", "--project", "ACM", "--type", "Bug"},
		{"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--field", "novalue"},
	}
	for _, args := range cases {
		_, calls, err := runCLI(t, nil, args...)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("%v: err = %v, want usageError", args, err)
		}
		if len(calls) != 0 {
			t.Errorf("%v: made %d request(s)", args, len(calls))
		}
	}
}

func TestIssueCreateAPIErrorIsParsed(t *testing.T) {
	_, _, err := runCLI(t, func(c call, w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"errorMessages":[],"errors":{"customfield_1":"Field is required","summary":"too long"}}`))
	}, "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--apply")
	if err == nil {
		t.Fatal("expected error")
	}
	if got, want := err.Error(), "jira: HTTP 400: customfield_1: Field is required; summary: too long"; got != want {
		t.Fatalf("err = %q, want %q", got, want)
	}
}

func TestIssueComment(t *testing.T) {
	out, calls, err := runCLI(t, okJSON(`{"id":"10"}`), "issue", "comment", "ACM-1", "--body", "looks good", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "commented on ACM-1" {
		t.Fatalf("stdout = %q", out)
	}
	if len(calls) != 1 || calls[0].Method != "POST" || calls[0].Path != "/rest/api/2/issue/ACM-1/comment" {
		t.Fatalf("calls = %+v", calls)
	}
	if !reflect.DeepEqual(calls[0].json(t), map[string]any{"body": "looks good"}) {
		t.Fatalf("body = %s", calls[0].Body)
	}
}

func TestIssueCommentJSONAndUsage(t *testing.T) {
	out, _, err := runCLI(t, okJSON(`{}`), "issue", "comment", "ACM-1", "--body", "x", "--json", "--apply")
	if err != nil || out != `{"commented":true,"key":"ACM-1"}` {
		t.Fatalf("out = %q err = %v", out, err)
	}
	for _, args := range [][]string{
		{"issue", "comment", "--body", "x"},
		{"issue", "comment", "ACM-1", "--body", ""},
		{"issue", "comment", "ACM-1", "--body", "x", "--limit", "3"},
		{"issue", "comment", "ACM-1", "--limit", "-1"},
		{"issue", "transition", "ACM-1", "--to", ""},
		{"issue", "comment", "ACM-1", "ACM-2", "--body", "x"},
	} {
		_, calls, err := runCLI(t, nil, args...)
		var ue usageError
		if !errors.As(err, &ue) || len(calls) != 0 {
			t.Errorf("%v: err = %v, calls = %d", args, err, len(calls))
		}
	}
}

func transitionsHandler(c call, w http.ResponseWriter) {
	if c.Method == "GET" {
		w.Write([]byte(`{"transitions":[{"id":"241","name":"Pass Quality Gate","to":{"name":"Ready for Testing"}},{"id":"211","name":"Put back to in development","to":{"name":"In Development"}}]}`))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func TestIssueTransitionByNameAndID(t *testing.T) {
	for _, to := range []string{"pass quality gate", "241"} {
		out, calls, err := runCLI(t, transitionsHandler, "issue", "transition", "ACM-1", "--to", to, "--apply")
		if err != nil {
			t.Fatalf("%s: %v", to, err)
		}
		if out != "ACM-1 transitioned via "+to {
			t.Fatalf("stdout = %q", out)
		}
		if len(calls) != 2 || calls[0].Method != "GET" || calls[1].Method != "POST" ||
			calls[1].Path != "/rest/api/2/issue/ACM-1/transitions" {
			t.Fatalf("calls = %+v", calls)
		}
		if !reflect.DeepEqual(calls[1].json(t), map[string]any{"transition": map[string]any{"id": "241"}}) {
			t.Fatalf("body = %s", calls[1].Body)
		}
	}
}

func TestIssueTransitionUnknownNameDoesNotPost(t *testing.T) {
	_, calls, err := runCLI(t, transitionsHandler, "issue", "transition", "ACM-1", "--to", "Nope", "--apply")
	if err == nil || !strings.Contains(err.Error(), "Pass Quality Gate") || !strings.Contains(err.Error(), "Put back to in development") {
		t.Fatalf("err = %v, want it to list available transitions", err)
	}
	for _, c := range calls {
		if c.Method == "POST" {
			t.Fatalf("unexpected POST: %+v", c)
		}
	}
}

func TestIssueTransitionWithoutToIsReadOnly(t *testing.T) {
	out, calls, err := runCLI(t, transitionsHandler, "issue", "transition", "ACM-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Method != "GET" {
		t.Fatalf("calls = %+v", calls)
	}
	if !strings.Contains(out, "241\tPass Quality Gate\tReady for Testing") {
		t.Fatalf("stdout = %q", out)
	}
}

func TestIssueAssign(t *testing.T) {
	cases := []struct {
		args  []string
		reads []string // paths of the lookups before the PUT
		body  map[string]any
		out   string
		json  string
	}{
		{[]string{"--user", "User 2", "--apply"}, []string{"/rest/api/2/user/assignable/search"}, map[string]any{"accountId": acct2},
			"ACM-1 assigned to User 2 (" + acct2 + ")", `{"assignee":{"accountId":"` + acct2 + `","displayName":"User 2"},"key":"ACM-1"}`},
		{[]string{"--user", "me", "--apply"}, []string{"/rest/api/2/myself"}, map[string]any{"accountId": acct1},
			"ACM-1 assigned to User 1 (" + acct1 + ")", ""},
		{[]string{"--user", acct3, "--apply"}, []string{"/rest/api/2/user"}, map[string]any{"accountId": acct3},
			"ACM-1 assigned to User 3 (" + acct3 + ")", ""},
		{[]string{"--user", "user2@example.com", "--apply"}, []string{"/rest/api/2/user/assignable/search"}, map[string]any{"accountId": acct2},
			"ACM-1 assigned to User 2 (" + acct2 + ")", ""},
		{[]string{"--user=-1", "--apply"}, nil, map[string]any{"accountId": "-1"}, "ACM-1 assigned to the automatic assignee", ""},
		{[]string{"--unassign", "--apply"}, nil, map[string]any{"accountId": nil}, "ACM-1 unassigned", `{"assignee":null,"key":"ACM-1"}`},
	}
	for _, c := range cases {
		out, calls, err := runCLI(t, userHandler(t, http.StatusNoContent, ""), append([]string{"issue", "assign", "ACM-1"}, c.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if out != c.out {
			t.Errorf("%v: stdout = %q, want %q", c.args, out, c.out)
		}
		if len(calls) != len(c.reads)+1 {
			t.Fatalf("%v: calls = %+v", c.args, calls)
		}
		for i, p := range c.reads {
			if calls[i].Method != "GET" || calls[i].Path != p {
				t.Errorf("%v: call %d = %s %s, want GET %s", c.args, i, calls[i].Method, calls[i].Path, p)
			}
		}
		put := calls[len(calls)-1]
		if put.Method != "PUT" || put.Path != "/rest/api/2/issue/ACM-1/assignee" {
			t.Fatalf("%v: calls = %+v", c.args, calls)
		}
		if !reflect.DeepEqual(put.json(t), c.body) {
			t.Errorf("%v: body = %s", c.args, put.Body)
		}
		if len(c.reads) > 0 && c.reads[0] == "/rest/api/2/user/assignable/search" {
			if q, _ := url.ParseQuery(calls[0].RawQuery); q.Get("issueKey") != "ACM-1" || q.Get("project") != "" {
				t.Errorf("%v: assignable query = %s", c.args, calls[0].RawQuery)
			}
		}
		if c.json != "" {
			out, _, err := runCLI(t, userHandler(t, http.StatusNoContent, ""), append([]string{"issue", "assign", "ACM-1", "--json"}, c.args...)...)
			if err != nil || out != c.json {
				t.Errorf("%v --json: %q err %v, want %q", c.args, out, err, c.json)
			}
		}
	}
}

func TestIssueAssignAmbiguousOrUnknownSendsNoPut(t *testing.T) {
	for _, tc := range []struct{ user, want string }{
		{"User", "User 1 <user1@example.com> " + acct1}, // three substring matches, none exact
		{"zzz", ""},
	} {
		h := userHandler(t, http.StatusNoContent, "")
		if tc.user == "zzz" {
			h = func(c call, w http.ResponseWriter) { w.Write([]byte(`[]`)) }
		}
		_, calls, err := runCLI(t, h, "issue", "assign", "ACM-1", "--user", tc.user, "--apply")
		if err == nil {
			t.Fatalf("%s: no error", tc.user)
		}
		if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to list %q", tc.user, err, tc.want)
		}
		for _, c := range calls {
			if c.Method == "PUT" {
				t.Errorf("%s: unexpected PUT", tc.user)
			}
		}
	}
}

func TestIssueAssignRequiresUserOrUnassign(t *testing.T) {
	_, calls, err := runCLI(t, nil, "issue", "assign", "ACM-1")
	var ue usageError
	if !errors.As(err, &ue) || len(calls) != 0 {
		t.Fatalf("err = %v, calls = %d", err, len(calls))
	}
}

func TestIssueAttach(t *testing.T) {
	file := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(file, []byte("hello attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, calls, err := runCLI(t, okJSON(`[{"id":"1"}]`), "issue", "attach", "ACM-1", file, "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "attached ") || !strings.HasSuffix(out, "to ACM-1") {
		t.Fatalf("stdout = %q", out)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	c := calls[0]
	if c.Method != "POST" || c.Path != "/rest/api/2/issue/ACM-1/attachments" {
		t.Fatalf("calls = %+v", calls)
	}
	if c.Header.Get("X-Atlassian-Token") != "no-check" {
		t.Fatalf("X-Atlassian-Token = %q", c.Header.Get("X-Atlassian-Token"))
	}
	mt, params, err := mime.ParseMediaType(c.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		t.Fatalf("Content-Type = %q (%v)", c.Header.Get("Content-Type"), err)
	}
	part, err := multipart.NewReader(bytes.NewReader(c.Body), params["boundary"]).NextPart()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(part)
	if part.FormName() != "file" || part.FileName() != "report.txt" || string(data) != "hello attachment" {
		t.Fatalf("part = %q %q %q", part.FormName(), part.FileName(), data)
	}
}

func TestIssueAttachErrors(t *testing.T) {
	_, calls, err := runCLI(t, nil, "issue", "attach", "ACM-1", filepath.Join(t.TempDir(), "missing.txt"))
	if err == nil || len(calls) != 0 {
		t.Fatalf("missing file: err = %v, calls = %d", err, len(calls))
	}
	_, calls, err = runCLI(t, nil, "issue", "attach", "ACM-1")
	var ue usageError
	if !errors.As(err, &ue) || len(calls) != 0 {
		t.Fatalf("missing FILE arg: err = %v, calls = %d", err, len(calls))
	}
}

func TestWriteCommandsFailWithoutCredentials(t *testing.T) {
	// No URL/token anywhere: must error out before any request is possible.
	t.Setenv("JIRA_URL", "")
	t.Setenv("JIRA_TOKEN", "")
	t.Setenv("JIRA_API_URL", "")
	t.Setenv("JIRA_EMAIL", "")
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	for _, args := range [][]string{
		{"issue", "create", "--project", "K", "--type", "Bug", "--summary", "S", "--apply"},
		{"issue", "comment", "K-1", "--body", "x"},
		{"issue", "assign", "K-1", "--unassign"},
		{"issue", "attach", "K-1", os.Args[0]},
		{"issue", "transition", "K-1", "--to", "Done"},
		{"issue", "assign", "K-1", "--user", "u"},
		{"issue", "create", "--project", "K", "--type", "Bug", "--summary", "S"},
		{"issue", "comment", "K-1", "--body", "x", "--apply"},
		{"issue", "transition", "K-1", "--to", "Done", "--apply"},
		{"issue", "assign", "K-1", "--user", "u", "--apply"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "no Jira URL configured") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func readSavedConfig(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("JIRA_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// withStdin replaces os.Stdin with a pipe holding s for the test's duration.
func withStdin(t *testing.T, s string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	w.WriteString(s)
	w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })
}

func TestIssueAttachFIFOIsSpooled(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "app.log.gz")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo unavailable:", err)
	}
	payload := bytes.Repeat([]byte("piped bytes\n"), 10000)
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		w.Write(payload)
		w.Close()
	}()
	_, calls, err := runCLI(t, okJSON(`[{"id":"1"}]`), "issue", "attach", "ACM-1", fifo, "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	c := calls[0]
	_, params, _ := mime.ParseMediaType(c.Header.Get("Content-Type"))
	part, err := multipart.NewReader(bytes.NewReader(c.Body), params["boundary"]).NextPart()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(part)
	if part.FileName() != "app.log.gz" || !bytes.Equal(data, payload) {
		t.Fatalf("filename = %q, got %d bytes, want %d", part.FileName(), len(data), len(payload))
	}
}

func TestCommentHTML200IsFailure(t *testing.T) {
	out, calls, err := runCLI(t, func(_ call, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><head><title>Sign in</title></head></html>"))
	}, "issue", "comment", "ACM-1", "--body", "hi", "--apply")
	if err == nil || !strings.Contains(err.Error(), "not JSON (text/html)") {
		t.Fatalf("err = %v", err)
	}
	if code := exitCode(err, io.Discard); code != 1 {
		t.Errorf("exit code = %d", code)
	}
	if out != "" || len(calls) != 1 {
		t.Errorf("stdout %q, calls %d", out, len(calls))
	}
}

// commentPages serves n comments newest first, pageSize per page; comment i
// is written by "A<i>", and the newest one mentions user u1.
func commentPages(n, pageSize int) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		if c.Method != "GET" {
			panic("write on a read-only command: " + c.Method + " " + c.Path)
		}
		if c.Path == "/rest/api/2/user/bulk" {
			w.Write([]byte(`{"isLast":true,"values":[{"accountId":"u1","displayName":"Ann Lee"}]}`))
			return
		}
		start := 0
		if m := regexp.MustCompile(`startAt=(\d+)`).FindStringSubmatch(c.RawQuery); m != nil {
			start, _ = strconv.Atoi(m[1])
		}
		var items []string
		for i := start; i < n && i < start+pageSize; i++ {
			id := n - i
			body := fmt.Sprintf("body %d", id)
			if id == n {
				body = "hi [~accountid:u1]"
			}
			items = append(items, fmt.Sprintf(`{"id":"%d","author":{"accountId":"a","displayName":"A%d"},"created":"2026-01-%02dT10:00:00.000+0000","body":%q}`, id, id, id%28+1, body))
		}
		fmt.Fprintf(w, `{"startAt":%d,"maxResults":%d,"total":%d,"comments":[%s]}`, start, pageSize, n, strings.Join(items, ","))
	}
}

func TestIssueCommentListsNewest20OldestFirst(t *testing.T) {
	out, calls, err := runCLI(t, commentPages(57, 100), "issue", "comment", "ACM-1")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/issue/ACM-1/comment" || !strings.Contains(calls[0].RawQuery, "orderBy=-created") {
		t.Fatalf("calls[0] = %+v", calls[0])
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 20 || !strings.HasPrefix(lines[0], "A38 ") {
		t.Fatalf("lines = %d, first = %q", len(lines), lines[0])
	}
	if !strings.HasPrefix(lines[19], "A57 ") || !strings.Contains(lines[19], "hi @Ann Lee") {
		t.Fatalf("last = %q", lines[19])
	}
}

func TestIssueCommentHintAndLimitZeroPages(t *testing.T) {
	var errb strings.Builder
	old := stderr
	stderr = &errb
	t.Cleanup(func() { stderr = old })
	if _, _, err := runCLI(t, commentPages(57, 100), "issue", "comment", "ACM-1"); err != nil {
		t.Fatal(err)
	}
	if want := "more: showing 20 of 57; --limit N for more, --limit 0 for all\n"; errb.String() != want {
		t.Fatalf("stderr = %q", errb.String())
	}
	errb.Reset()
	out, calls, err := runCLI(t, commentPages(5, 3), "issue", "comment", "ACM-1", "--limit", "0")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Split(out, "\n")); n != 5 || errb.String() != "" {
		t.Fatalf("lines = %d, stderr = %q", n, errb.String())
	}
	gets := 0
	for _, c := range calls {
		if c.Path == "/rest/api/2/issue/ACM-1/comment" {
			gets++
		}
	}
	if gets != 2 {
		t.Fatalf("comment GETs = %d, want 2", gets)
	}
	jout, _, err := runCLI(t, commentPages(2, 100), "issue", "comment", "ACM-1", "--json")
	if err != nil || !strings.HasPrefix(jout, `[{`) || strings.Index(jout, `"A1"`) > strings.Index(jout, `"A2"`) {
		t.Fatalf("json = %q err = %v", jout, err)
	}
}

// readOnly wraps h and fails the test on any request that isn't a GET, so a
// dry run is proven to send no write.
func readOnly(t *testing.T, h func(call, http.ResponseWriter)) func(call, http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		if c.Method != "GET" {
			t.Errorf("dry run sent %s %s", c.Method, c.Path)
		}
		h(c, w)
	}
}

var issueJSON = okJSON(`{"key":"ACM-1","fields":{"summary":"Login broken","status":{"name":"Open"}}}`)

const dryNote = "dry run: add --apply to write"

func TestJiraWritesAreDryRunsWithoutApply(t *testing.T) {
	file := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(file, make([]byte, 12*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		h      func(call, http.ResponseWriter)
		args   []string
		out    string // stdout, exact
		reads  int    // GET requests the dry run makes
		jsonIn string // a substring of the --json form
	}{
		{"transition", transitionsHandler, []string{"issue", "transition", "ACM-1", "--to", "pass quality gate"},
			"would transition ACM-1: Pass Quality Gate -> Ready for Testing (id 241)", 1, `"dryRun":true`},
		{"comment", issueJSON, []string{"issue", "comment", "ACM-1", "--body", "looks good"},
			`would comment on ACM-1 "Login broken" (10 chars)`, 1, `"dryRun":true`},
		{"assign", userHandler(t, 204, ""), []string{"issue", "assign", "ACM-1", "--user", "User 2"},
			"would assign ACM-1 to User 2 (" + acct2 + ")", 1, `"dryRun":true`},
		{"unassign", issueJSON, []string{"issue", "assign", "ACM-1", "--unassign"},
			`would unassign ACM-1 "Login broken"`, 1, `"assignee":null`},
		{"attach", issueJSON, []string{"issue", "attach", "ACM-1", file},
			"would attach " + file + ` (12KB) to ACM-1 "Login broken"`, 1, `"bytes":12288`},
		{"create", userHandler(t, 201, `{"key":"ACM-99"}`), []string{"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "Broken",
			"--assignee", "User 2", "--label", "a", "--label", "b", "--description", "h1. Hi", "--field", "customfield_2=42"},
			"would create in ACM: Bug \"Broken\"\nassignee: User 2 (" + acct2 + ")\ndescription: 6 chars\nlabels: a,b\nfield customfield_2: 42", 1, `"dryRun":true`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, calls, code := runAtt(t, readOnly(t, tc.h), tc.args...)
			if code != 0 || out != tc.out {
				t.Errorf("exit %d, stdout %q, want %q", code, out, tc.out)
			}
			if strings.TrimSpace(errOut) != dryNote {
				t.Errorf("stderr = %q", errOut)
			}
			if len(calls) != tc.reads {
				t.Errorf("%d request(s), want %d: %+v", len(calls), tc.reads, calls)
			}
			jout, _, _, code := runAtt(t, readOnly(t, tc.h), append(append([]string{}, tc.args...), "--json")...)
			if code != 0 || !strings.Contains(jout, tc.jsonIn) || !strings.Contains(jout, `"dryRun":true`) || strings.Contains(jout, "\n") {
				t.Errorf("--json: exit %d, %q", code, jout)
			}
		})
	}
}

func TestJiraDryRunFailsLikeTheWrite(t *testing.T) {
	// Checks that run before the write also run in the dry run.
	_, _, _, code := runAtt(t, readOnly(t, transitionsHandler), "issue", "transition", "ACM-1", "--to", "Nope")
	if code != 1 {
		t.Errorf("unknown transition: exit %d, want 1", code)
	}
	_, errOut, _, code := runAtt(t, readOnly(t, okJSON(`[]`)), "issue", "assign", "ACM-1", "--user", "Nobody")
	if code != 1 || strings.Contains(errOut, dryNote) {
		t.Errorf("unknown user: exit %d, stderr %q", code, errOut)
	}
	_, _, _, code = runAtt(t, readOnly(t, issueJSON), "issue", "attach", "ACM-1", filepath.Join(t.TempDir(), "missing.txt"))
	if code != 1 {
		t.Errorf("missing file: exit %d, want 1", code)
	}
}

func TestJiraDryRunNeverSpoolsAPipe(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFOs here")
	}
	out, _, calls, code := runAtt(t, readOnly(t, issueJSON), "issue", "attach", "ACM-1", fifo) // would block if it opened the FIFO
	if code != 0 || out != "would attach "+fifo+` to ACM-1 "Login broken"` || len(calls) != 1 {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestJiraApplyOnTheListingFormsIsAUsageError(t *testing.T) {
	for _, args := range [][]string{
		{"issue", "comment", "ACM-1", "--apply"},
		{"issue", "transition", "ACM-1", "--apply"},
	} {
		_, _, calls, code := runAtt(t, nil, args...)
		if code != 2 || len(calls) != 0 {
			t.Errorf("%v: exit %d, %d calls", args, code, len(calls))
		}
	}
}

func TestIssueAssignEmptyUserIsAUsageError(t *testing.T) {
	for _, extra := range [][]string{nil, {"--apply"}} {
		_, errOut, calls, code := runAtt(t, nil, append([]string{"issue", "assign", "ACM-1", "--user", ""}, extra...)...)
		if code != 2 || len(calls) != 0 || !strings.Contains(errOut, "--user is empty; use --unassign to clear the assignee") {
			t.Errorf("%v: exit %d, calls %d, stderr %q", extra, code, len(calls), errOut)
		}
	}
}

func TestIssueCreateEmptyFlagsAreUsageErrors(t *testing.T) {
	base := []string{"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--apply"}
	for _, flag := range []string{"--assignee", "--description", "--label"} {
		for _, empty := range []string{"", " \t"} {
			if flag == "--description" && empty != "" {
				continue // whitespace is a legal description
			}
			_, errOut, calls, code := runAtt(t, nil, append(append([]string{}, base...), flag, empty)...)
			if code != 2 || len(calls) != 0 || !strings.Contains(errOut, flag+" is empty") {
				t.Errorf("%s %q: exit %d, calls %d, stderr %q", flag, empty, code, len(calls), errOut)
			}
		}
	}
	// One empty label among good ones is still an error.
	_, _, _, code := runAtt(t, nil, append(append([]string{}, base...), "--label", "a", "--label", "")...)
	if code != 2 {
		t.Errorf("empty second label: exit %d", code)
	}
}

// A value that is a separate argument starting with "-" is never taken as the
// value (--body --json, --assignee -1): it must be written --flag=VALUE. A lone
// "-" is still a value (stdin, stdout).
func TestDashValuesNeedTheEqualsForm(t *testing.T) {
	for _, args := range [][]string{
		{"issue", "comment", "ACM-1", "--body", "--json", "--apply"},
		{"issue", "comment", "ACM-1", "--body", "-x", "--apply"},
		{"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--assignee", "-1", "--apply"},
		{"issue", "assign", "ACM-1", "--user", "-1", "--apply"},
	} {
		_, errOut, calls, code := runAtt(t, nil, args...)
		if code != 2 || len(calls) != 0 || !strings.Contains(errOut, "needs a value; to pass one that starts with -, write --") || !strings.Contains(errOut, "=VALUE") {
			t.Errorf("%v: exit %d, calls %d, stderr %q", args, code, len(calls), errOut)
		}
	}
	// The = form carries any value.
	_, calls, err := runCLI(t, okJSON(`{"key":"ACM-99"}`), "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--assignee=-1", "--apply")
	if err != nil || len(calls) != 1 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
	if a := calls[0].json(t)["fields"].(map[string]any)["assignee"]; !reflect.DeepEqual(a, map[string]any{"accountId": "-1"}) {
		t.Errorf("assignee = %v", a)
	}
	for _, body := range []string{"-x", "- item", "--json"} {
		_, calls, err = runCLI(t, okJSON(`{}`), "issue", "comment", "ACM-1", "--body="+body, "--apply")
		if err != nil || len(calls) != 1 || calls[0].json(t)["body"] != body {
			t.Errorf("--body=%q: err %v calls %+v", body, err, calls)
		}
	}
	// A lone "-" is a value: stdin for --input and --plan, stdout for -o.
	withStdin(t, `{"a":1}`)
	if _, calls, err := runCLI(t, okJSON(`{}`), "api", "post", "/rest/api/2/x", "--input", "-"); err != nil || len(calls) != 1 || string(calls[0].Body) != `{"a":1}` {
		t.Errorf("--input -: err %v calls %+v", err, calls)
	}
	// Bool flags, "--" and -h are unaffected.
	if _, _, calls, code := runAtt(t, issueJSON, "issue", "comment", "ACM-1", "--body", "ok", "--apply", "--json"); code != 0 || len(calls) != 1 {
		t.Errorf("bool flag after a value: exit %d", code)
	}
	if out, _, _, code := runAtt(t, nil, "issue", "comment", "ACM-1", "--body", "-h"); code != 0 || !strings.Contains(out, "usage: jira issue comment") {
		t.Errorf("--body -h: exit %d, %q", code, out)
	}
}

// Every non-bool flag of every leaf rejects a separate value starting with "-".
func TestEveryValueFlagRejectsADashValue(t *testing.T) {
	in := loadInventory(t)
	flagLine := regexp.MustCompile(`^  (--[a-z][a-z-]*|-[a-z]) \S+  `) // a placeholder after the name: not a bool flag
	n := 0
	for _, p := range sorted(in.usagePath) {
		for _, l := range strings.Split(leafHelp(t, p), "\n") {
			m := flagLine.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			args := append(strings.Fields(p), m[1], "-zzz")
			_, errOut, calls, code := runAtt(t, nil, args...)
			if code != 2 || len(calls) != 0 || !strings.Contains(errOut, "needs a value") {
				t.Errorf("%v: exit %d, calls %d, stderr %q", args, code, len(calls), errOut)
			}
			n++
		}
	}
	if n < 40 {
		t.Errorf("only %d value flags checked", n)
	}
}
