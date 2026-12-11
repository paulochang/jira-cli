package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/apispec"
)

// offline is a fake server handler that fails the test on any request.
func offline(t *testing.T) func(call, http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		t.Errorf("unexpected HTTP request: %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	}
}

func TestAPISearch(t *testing.T) {
	out, errOut, _, err := runAPI(t, offline(t), "api", "search", "remote", "LINK", "--method", "get")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "GET\t/rest/api/2/issue/{issueIdOrKey}/remotelink\t") || strings.Contains(out, "POST") {
		t.Errorf("out = %q", out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q", errOut)
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if len(strings.Split(l, "\t")) != 3 {
			t.Errorf("line %q is not method, path, summary", l)
		}
	}
}

func TestAPISearchLimit(t *testing.T) {
	out, errOut, _, err := runAPI(t, offline(t), "api", "search", "issue")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Split(strings.TrimSpace(out), "\n")); n != 20 {
		t.Errorf("default limit: %d rows", n)
	}
	if !strings.HasPrefix(errOut, "more: showing 20 of ") || !strings.Contains(errOut, "--limit N for more, --limit 0 for all") {
		t.Errorf("hint = %q", errOut)
	}
	out, errOut, _, _ = runAPI(t, offline(t), "api", "search", "issue", "--limit", "3")
	if n := len(strings.Split(strings.TrimSpace(out), "\n")); n != 3 || !strings.HasPrefix(errOut, "more: showing 3 of ") {
		t.Errorf("--limit 3: %d rows, %q", n, errOut)
	}
	out, errOut, _, _ = runAPI(t, offline(t), "api", "search", "issue", "--limit", "0")
	if n := len(strings.Split(strings.TrimSpace(out), "\n")); n <= 20 || errOut != "" {
		t.Errorf("--limit 0: %d rows, %q", n, errOut)
	}
	if _, _, _, err := runAPI(t, offline(t), "api", "search", "issue", "--limit", "-1"); !errors.As(err, new(usageError)) {
		t.Errorf("negative limit: %v", err)
	}
}

func TestAPISearchRanking(t *testing.T) {
	// Deprecated operations come last.
	ix, _ := apispec.Load()
	hits := ix.Search([]string{"issue"}, "")
	seen := false
	for _, o := range hits {
		if o.Deprecated {
			seen = true
		} else if seen {
			t.Fatalf("%s %s follows a deprecated operation", o.Method, o.Path)
		}
	}
	if !seen {
		t.Skip("no deprecated issue operation in the index")
	}
}

func TestAPISearchNoMatchAndUsage(t *testing.T) {
	_, _, _, err := runAPI(t, offline(t), "api", "search", "zzzznothing", "issue")
	if err == nil || err.Error() != "no endpoint matches; try fewer or other words" || errors.As(err, new(usageError)) {
		t.Errorf("err = %v", err)
	}
	if code := exitCode(err, &strings.Builder{}); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if _, _, _, err := runAPI(t, offline(t), "api", "search"); !errors.As(err, new(usageError)) {
		t.Errorf("no terms: %v", err)
	}
}

func TestAPISearchJSON(t *testing.T) {
	out, _, _, err := runAPI(t, offline(t), "api", "search", "attachments", "--method", "POST", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) == 0 {
		t.Fatalf("%v: %s", err, out)
	}
	r := rows[0]
	for _, k := range []string{"method", "path", "summary", "operationId", "tags"} {
		if r[k] == nil {
			t.Errorf("row lacks %s: %v", k, r)
		}
	}
}

func TestAPIDescribe(t *testing.T) {
	out, _, _, err := runAPI(t, offline(t), "api", "describe", "post", "/rest/api/2/issue/ACM-1/attachments")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"POST /rest/api/2/issue/{issueIdOrKey}/attachments\n",
		"summary: Add attachment\n",
		"spec: platform ", "(downloaded 20",
		"wrapped by: jira issue attach",
		"path\tissueIdOrKey\tyes\tstring\n",
		"body: multipart/form-data, array of MultipartFile, required\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// The template form gives the same answer; no wrapper means no note.
	out2, _, _, err := runAPI(t, offline(t), "api", "describe", "POST", "/rest/api/2/issue/{issueIdOrKey}/attachments")
	if err != nil || out2 != out {
		t.Errorf("template differs: %v\n%s", err, out2)
	}
	out, _, _, _ = runAPI(t, offline(t), "api", "describe", "GET", "/rest/api/2/issue/ACM-1/remotelink")
	if strings.Contains(out, "wrapped by") || !strings.Contains(out, "GET /rest/api/2/issue/{issueIdOrKey}/remotelink") {
		t.Errorf("out = %s", out)
	}
}

func TestAPIDescribeAgileSpec(t *testing.T) {
	out, _, _, err := runAPI(t, offline(t), "api", "describe", "GET", "/rest/agile/1.0/board/5/sprint")
	if err != nil || !strings.Contains(out, "spec: agile ") || !strings.Contains(out, "wrapped by: jira sprint list") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestAPIDescribeLiteralBeatsTemplate(t *testing.T) {
	// /issue/createmeta (a literal) must win over /issue/{issueIdOrKey}.
	out, _, _, err := runAPI(t, offline(t), "api", "describe", "GET", "/rest/api/2/issue/createmeta")
	if err != nil || !strings.HasPrefix(out, "GET /rest/api/2/issue/createmeta\n") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestAPIDescribeErrors(t *testing.T) {
	_, _, _, err := runAPI(t, offline(t), "api", "describe", "GET", "/rest/api/2/nothing/here")
	if err == nil || !strings.Contains(err.Error(), "jira api search") || errors.As(err, new(usageError)) {
		t.Errorf("unknown path: %v", err)
	}
	_, _, _, err = runAPI(t, offline(t), "api", "describe", "PATCH", "/rest/api/2/issue/ACM-1/attachments")
	if err == nil || !strings.Contains(err.Error(), "only POST") {
		t.Errorf("wrong method: %v", err)
	}
	for _, args := range [][]string{{"api", "describe"}, {"api", "describe", "GET"}, {"api", "describe", "GET", "https://x.test/rest/api/2/myself"}} {
		if _, _, _, err := runAPI(t, offline(t), args...); !errors.As(err, new(usageError)) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestAPIDescribeJSON(t *testing.T) {
	out, _, _, err := runAPI(t, offline(t), "api", "describe", "POST", "/rest/api/2/issue", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["wrappedBy"] != "issue create" || m["spec"].(map[string]any)["name"] != "platform" {
		t.Errorf("%v", m)
	}
}

// TestWrappersTable checks the hand-kept table: every path+method is in the
// index and every command is in the usage and dispatch.
func TestWrappersTable(t *testing.T) {
	ix, err := apispec.Load()
	if err != nil {
		t.Fatal(err)
	}
	in := loadInventory(t)
	disp := in.dispatched()
	for k, cmd := range wrappers {
		method, path, _ := strings.Cut(k, " ")
		op, _ := ix.Lookup(method, path)
		if op == nil || op.Path != path {
			t.Errorf("%s: not a template in the index", k)
		}
		if !disp[cmd] || !in.usagePath[cmd] {
			t.Errorf("%s: command %q is not dispatched or not in the usage", k, cmd)
		}
	}
}

func TestAPIUsageLists(t *testing.T) {
	i, d, g := strings.Index(usage, "  api search "), strings.Index(usage, "  api describe "), strings.Index(usage, "  api get ")
	if i < 0 || !(i < d && i < g) {
		t.Errorf("api search must be the first api line of the usage")
	}
}

func TestAPIGet404Hint(t *testing.T) {
	_, _, _, err := runAPI(t, func(c call, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		w.Write([]byte(`{"errorMessages":["nope"]}`))
	}, "api", "get", "/rest/api/2/nothing")
	if err == nil || !strings.Contains(err.Error(), "(find the endpoint with jira api search)") {
		t.Errorf("err = %v", err)
	}
}
