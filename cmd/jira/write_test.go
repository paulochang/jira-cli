package main

// CLI-level tests for the write commands. Every test points the CLI at an
// httptest server (JIRA_URL is overridden and the config file is a temp path),
// so nothing here can reach a real Jira instance.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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
var seedConfig string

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
	t.Setenv("JIRA_TOKEN", "test-token")
	t.Setenv("JIRA_USER", "")
	t.Setenv("JIRA_PASSWORD", "")
	t.Setenv("JIRA_CA_FILE", "")
	t.Setenv("JIRA_INSECURE", "")
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if seedConfig != "" {
		if err := os.WriteFile(os.Getenv("JIRA_CONFIG"), []byte(seedConfig), 0o600); err != nil {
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

func TestIssueCreateSendsFields(t *testing.T) {
	out, calls, err := runCLI(t, func(c call, w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"1","key":"ACM-99"}`))
	}, "issue", "create", "--project", "ACM", "--type", "Bug", "--summary", "Broken",
		"--description", "h1. Hi", "--assignee", "jdoe", "--label", "a", "--label", "b",
		"--field", `customfield_10010={"value":"X"}`, "--field", "customfield_2=42")
	if err != nil {
		t.Fatal(err)
	}
	if out != "ACM-99" {
		t.Fatalf("stdout = %q", out)
	}
	if len(calls) != 1 || calls[0].Method != "POST" || calls[0].Path != "/rest/api/2/issue" {
		t.Fatalf("calls = %+v", calls)
	}
	if got := calls[0].Header.Get("Authorization"); got != "Bearer test-token" {
		t.Fatalf("Authorization = %q", got)
	}
	f := calls[0].json(t)["fields"].(map[string]any)
	want := map[string]any{
		"project":           map[string]any{"key": "ACM"},
		"issuetype":         map[string]any{"name": "Bug"},
		"summary":           "Broken",
		"description":       "h1. Hi",
		"assignee":          map[string]any{"name": "jdoe"},
		"labels":            []any{"a", "b"},
		"customfield_10010": map[string]any{"value": "X"},
		"customfield_2":     float64(42),
	}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("fields = %v\nwant   %v", f, want)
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
		{"issue", "comment", "ACM-1"},
		{"issue", "comment", "--body", "x"},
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
		args []string
		body map[string]any
		out  string
	}{
		{[]string{"--user", "jdoe"}, map[string]any{"name": "jdoe"}, "ACM-1 assigned to jdoe"},
		{[]string{"--unassign"}, map[string]any{"name": nil}, "ACM-1 unassigned"},
		{[]string{"--user", ""}, map[string]any{"name": nil}, "ACM-1 unassigned"},
	}
	for _, c := range cases {
		out, calls, err := runCLI(t, noContent, append([]string{"issue", "assign", "ACM-1"}, c.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if out != c.out {
			t.Errorf("%v: stdout = %q, want %q", c.args, out, c.out)
		}
		if len(calls) != 1 || calls[0].Method != "PUT" || calls[0].Path != "/rest/api/2/issue/ACM-1/assignee" {
			t.Fatalf("%v: calls = %+v", c.args, calls)
		}
		if !reflect.DeepEqual(calls[0].json(t), c.body) {
			t.Errorf("%v: body = %s", c.args, calls[0].Body)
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

func TestLoginWritesConfigWith0600AndMakesNoRequest(t *testing.T) {
	_, calls, err := runCLI(t, nil, "login", "--url", "https://jira.example.com/", "--token", "pat-123", "--insecure")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("login made %d request(s)", len(calls))
	}
	path := os.Getenv("JIRA_CONFIG")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["url"] != "https://jira.example.com" || saved["token"] != "pat-123" || saved["insecure"] != true {
		t.Fatalf("saved config = %v", saved)
	}
}

func TestWriteCommandsFailWithoutCredentials(t *testing.T) {
	// No URL/token anywhere: must error out before any request is possible.
	t.Setenv("JIRA_URL", "")
	t.Setenv("JIRA_TOKEN", "")
	t.Setenv("JIRA_USER", "")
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

// The env vars runCLI sets (JIRA_URL = fake server, JIRA_TOKEN = test-token)
// must never be written to the config file by login.
func TestLoginDoesNotPersistEnvironment(t *testing.T) {
	seedConfig = `{"url":"https://file.example.com","token":"file-token"}`
	t.Cleanup(func() { seedConfig = "" })
	_, _, err := runCLI(t, nil, "login", "--user", "bob", "--password", "pw")
	if err != nil {
		t.Fatal(err)
	}
	saved := readSavedConfig(t)
	// --user/--password replace the file token (a token would shadow them).
	want := map[string]any{"url": "https://file.example.com", "username": "bob", "password": "pw"}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
	if data, _ := os.ReadFile(os.Getenv("JIRA_CONFIG")); strings.Contains(string(data), "test-token") {
		t.Fatal("environment token leaked into config file")
	}
}

func TestLoginFlagsOverrideFileValues(t *testing.T) {
	seedConfig = `{"url":"https://old.example.com","token":"old"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--url", "https://new.example.com", "--token", "new"); err != nil {
		t.Fatal(err)
	}
	saved := readSavedConfig(t)
	if saved["url"] != "https://new.example.com" || saved["token"] != "new" {
		t.Fatalf("saved = %v", saved)
	}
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

func TestLoginUserPasswordReplacesFileToken(t *testing.T) {
	seedConfig = `{"url":"https://file.example.com","token":"file-token"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--user", "bob", "--password", "pw"); err != nil {
		t.Fatal(err)
	}
	saved := readSavedConfig(t)
	want := map[string]any{"url": "https://file.example.com", "username": "bob", "password": "pw"}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
	if data, _ := os.ReadFile(os.Getenv("JIRA_CONFIG")); strings.Contains(string(data), "test-token") {
		t.Fatal("environment token leaked into config file")
	}
}

func TestLoginTokenReplacesFileBasicAuth(t *testing.T) {
	seedConfig = `{"url":"https://file.example.com","username":"bob","password":"pw"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--token", "pat"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"url": "https://file.example.com", "token": "pat"}
	if saved := readSavedConfig(t); !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
}

func TestLoginRejectsTokenWithUserFlags(t *testing.T) {
	_, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--token", "t", "--user", "bob")
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want usageError", err)
	}
}

// Credentials saved for server A must not survive a login to server B.
func TestLoginNewHostDropsStoredCredentials(t *testing.T) {
	seedConfig = `{"url":"https://a.example.com","token":"a-pat","username":"u","password":"p"}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "  b-pat \r\n")
	if _, _, err := runCLI(t, nil, "login", "--url", "https://b.example.com"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"url": "https://b.example.com", "token": "b-pat"}
	if saved := readSavedConfig(t); !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
}

func TestLoginSameHostKeepsStoredCredentials(t *testing.T) {
	seedConfig = `{"url":"https://a.example.com","token":"a-pat"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--url", "https://A.example.com:443/"); err != nil {
		t.Fatal(err)
	}
	saved := readSavedConfig(t)
	if saved["token"] != "a-pat" || saved["url"] != "https://A.example.com:443" {
		t.Fatalf("saved = %v", saved)
	}
}

func TestLoginUserWithoutPasswordIsUsageError(t *testing.T) {
	withStdin(t, "")
	_, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--user", "bob")
	var ue usageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "--password") {
		t.Fatalf("err = %v, want usageError naming --password", err)
	}
	if _, statErr := os.Stat(os.Getenv("JIRA_CONFIG")); statErr == nil {
		t.Fatal("config was written despite the error")
	}
}

func TestLoginRejectsPositionalArguments(t *testing.T) {
	_, _, err := runCLI(t, nil, "login", "https://j.example.com", "--token", "t")
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want usageError", err)
	}
	if _, statErr := os.Stat(os.Getenv("JIRA_CONFIG")); statErr == nil {
		t.Fatal("config was written despite the error")
	}
}

func TestLoginSavesAbsoluteCAFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("corp-ca.pem", []byte("pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--token", "t", "--ca-file", "./corp-ca.pem"); err != nil {
		t.Fatal(err)
	}
	got, _ := readSavedConfig(t)["ca_file"].(string)
	if !filepath.IsAbs(got) || filepath.Base(got) != "corp-ca.pem" {
		t.Fatalf("ca_file = %q, want absolute path to corp-ca.pem", got)
	}
	// A missing file is a clear error and nothing is saved.
	_, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--token", "t", "--ca-file", "./nope.pem")
	if err == nil || !strings.Contains(err.Error(), "--ca-file") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginPromptsTrimmedToken(t *testing.T) {
	withStdin(t, " https://j.example.com/ \r\n pat-from-prompt\r\n")
	if _, _, err := runCLI(t, nil, "login"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"url": "https://j.example.com", "token": "pat-from-prompt"}
	if saved := readSavedConfig(t); !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
}

func TestLoginNewHostDropsInsecureAndCAFile(t *testing.T) {
	seedConfig = `{"url":"https://test.example.com","token":"t","insecure":true,"ca_file":"/etc/test-ca.pem"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--url", "https://prod.example.com", "--token", "P"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"url": "https://prod.example.com", "token": "P"}
	if saved := readSavedConfig(t); !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
	// Passing it again on the same invocation keeps it.
	if _, _, err := runCLI(t, nil, "login", "--url", "https://other.example.com", "--token", "P", "--insecure"); err != nil {
		t.Fatal(err)
	}
	if saved := readSavedConfig(t); saved["insecure"] != true {
		t.Fatalf("saved = %v, want insecure kept", saved)
	}
}

func TestLoginExplicitInsecureFalseAndEmptyCAFileClear(t *testing.T) {
	seedConfig = `{"url":"https://a.example.com","token":"t","insecure":true,"ca_file":"/etc/test-ca.pem"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login", "--insecure=false", "--ca-file", ""); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"url": "https://a.example.com", "token": "t"}
	if saved := readSavedConfig(t); !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved = %v\nwant  %v", saved, want)
	}
}

func TestLoginNewUserDropsSavedPassword(t *testing.T) {
	seedConfig = `{"url":"https://a.example.com","username":"alice","password":"alicepw"}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "")
	_, _, err := runCLI(t, nil, "login", "--user", "bob")
	var ue usageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "--password") {
		t.Fatalf("err = %v, want usageError naming --password", err)
	}
	if saved := readSavedConfig(t); saved["username"] != "alice" || saved["password"] != "alicepw" {
		t.Fatalf("config changed despite the error: %v", saved)
	}
	// The same user re-passed keeps the saved password.
	if _, _, err := runCLI(t, nil, "login", "--user", "alice"); err != nil {
		t.Fatal(err)
	}
	if saved := readSavedConfig(t); saved["password"] != "alicepw" {
		t.Fatalf("saved = %v, want password kept", saved)
	}
}

func TestLoginPasswordWithoutUserIsUsageError(t *testing.T) {
	seedConfig = `{"url":"https://a.example.com","token":"tok"}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "newtoken\n")
	_, _, err := runCLI(t, nil, "login", "--password", "pw")
	var ue usageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "--user") {
		t.Fatalf("err = %v, want usageError naming --user", err)
	}
	if saved := readSavedConfig(t); saved["token"] != "tok" || saved["password"] != nil {
		t.Fatalf("config changed despite the error: %v", saved)
	}
}

func TestLoginPasswordIsNotTrimmed(t *testing.T) {
	if _, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--user", "bob", "--password", "  pw "); err != nil {
		t.Fatal(err)
	}
	if got := readSavedConfig(t)["password"]; got != "  pw " {
		t.Fatalf("password = %q, want verbatim", got)
	}
	// A prompted value only loses its line ending.
	for in, want := range map[string]string{" pw \r\n": " pw ", " pw \n": " pw ", " pw ": " pw "} {
		got, err := promptLine(bufio.NewReader(strings.NewReader(in)), "Password", false)
		if err != nil || got != want {
			t.Fatalf("promptLine(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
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
