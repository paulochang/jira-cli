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
		"--field", `customfield_10010={"value":"X"}`, "--field", "customfield_2=42")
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
	_, calls, err := runCLI(t, okJSON(`{"id":"1","key":"ACM-99"}`), "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S")
	if err != nil || len(calls) != 1 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
	if _, ok := calls[0].json(t)["fields"].(map[string]any)["assignee"]; ok {
		t.Errorf("body = %s", calls[0].Body)
	}
}

func TestIssueCreateUnknownAssigneeCreatesNothing(t *testing.T) {
	_, calls, err := runCLI(t, okJSON(`[]`), "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--assignee", "Nobody")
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
		"issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S", "--json")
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
	}, "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "S")
	if err == nil {
		t.Fatal("expected error")
	}
	if got, want := err.Error(), "jira: HTTP 400: customfield_1: Field is required; summary: too long"; got != want {
		t.Fatalf("err = %q, want %q", got, want)
	}
}

func TestIssueComment(t *testing.T) {
	out, calls, err := runCLI(t, okJSON(`{"id":"10"}`), "issue", "comment", "ACM-1", "--body", "looks good")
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
	out, _, err := runCLI(t, okJSON(`{}`), "issue", "comment", "ACM-1", "--body", "x", "--json")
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
		out, calls, err := runCLI(t, transitionsHandler, "issue", "transition", "ACM-1", "--to", to)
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
	_, calls, err := runCLI(t, transitionsHandler, "issue", "transition", "ACM-1", "--to", "Nope")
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
		{[]string{"--user", "User 2"}, []string{"/rest/api/2/user/assignable/search"}, map[string]any{"accountId": acct2},
			"ACM-1 assigned to User 2 (" + acct2 + ")", `{"assignee":{"accountId":"` + acct2 + `","displayName":"User 2"},"key":"ACM-1"}`},
		{[]string{"--user", "me"}, []string{"/rest/api/2/myself"}, map[string]any{"accountId": acct1},
			"ACM-1 assigned to User 1 (" + acct1 + ")", ""},
		{[]string{"--user", acct3}, []string{"/rest/api/2/user"}, map[string]any{"accountId": acct3},
			"ACM-1 assigned to User 3 (" + acct3 + ")", ""},
		{[]string{"--user", "user2@example.com"}, []string{"/rest/api/2/user/assignable/search"}, map[string]any{"accountId": acct2},
			"ACM-1 assigned to User 2 (" + acct2 + ")", ""},
		{[]string{"--user", "-1"}, nil, map[string]any{"accountId": "-1"}, "ACM-1 assigned to the automatic assignee", ""},
		{[]string{"--unassign"}, nil, map[string]any{"accountId": nil}, "ACM-1 unassigned", `{"assignee":null,"key":"ACM-1"}`},
		{[]string{"--user", ""}, nil, map[string]any{"accountId": nil}, "ACM-1 unassigned", ""},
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
		_, calls, err := runCLI(t, h, "issue", "assign", "ACM-1", "--user", tc.user)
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
	out, calls, err := runCLI(t, okJSON(`[{"id":"1"}]`), "issue", "attach", "ACM-1", file)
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
		{"issue", "create", "--project", "K", "--type", "Bug", "--summary", "S"},
		{"issue", "comment", "K-1", "--body", "x"},
		{"issue", "transition", "K-1", "--to", "Done"},
		{"issue", "assign", "K-1", "--user", "u"},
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
	_, calls, err := runCLI(t, okJSON(`[{"id":"1"}]`), "issue", "attach", "ACM-1", fifo)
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
	}, "issue", "comment", "ACM-1", "--body", "hi")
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
