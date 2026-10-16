package main

// CLI-level tests for --limit/--name/--project on the list commands, the
// ambiguous-transition error and the attach edge cases.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

// pagedHandler serves endless agile pages: ids start..start+maxResults-1, never isLast.
func pagedHandler(c call, w http.ResponseWriter) {
	q, _ := url.ParseQuery(c.RawQuery)
	start, _ := strconv.Atoi(q.Get("startAt"))
	max, _ := strconv.Atoi(q.Get("maxResults"))
	vals := make([]any, 0, max)
	for i := start; i < start+max; i++ {
		vals = append(vals, map[string]any{"id": i, "type": "scrum", "name": "B" + strconv.Itoa(i), "state": "active"})
	}
	json.NewEncoder(w).Encode(map[string]any{"isLast": false, "values": vals})
}

func TestBoardListFlags(t *testing.T) {
	out, calls, err := runCLI(t, pagedHandler, "board", "list", "--name", "Scrum", "--project", "ACM", "--limit", "3")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1 (stop at limit)", len(calls))
	}
	q, _ := url.ParseQuery(calls[0].RawQuery)
	if q.Get("name") != "Scrum" || q.Get("projectKeyOrId") != "ACM" || q.Get("maxResults") != "3" {
		t.Fatalf("query = %s", calls[0].RawQuery)
	}
	if n := strings.Count(out, "\n") + 1; n != 4 { // header + 3 rows
		t.Fatalf("stdout = %q", out)
	}
}

func TestSprintListLimit(t *testing.T) {
	out, calls, err := runCLI(t, pagedHandler, "sprint", "list", "--board", "3", "--limit", "2")
	if err != nil || len(calls) != 1 || strings.Count(out, "\n")+1 != 3 {
		t.Fatalf("err %v calls %d stdout %q", err, len(calls), out)
	}
}

func TestProjectListLimit(t *testing.T) {
	h := jsonHandler([]map[string]any{{"key": "A", "name": "a"}, {"key": "B", "name": "b"}, {"key": "C", "name": "c"}})
	out, _, err := runCLI(t, h, "project", "list", "--limit", "2")
	if err != nil || out != "KEY\tNAME\nA\ta\nB\tb" {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestListNegativeLimitIsUsageError(t *testing.T) {
	for _, args := range [][]string{{"project", "list"}, {"board", "list"}, {"sprint", "list", "--board", "1"}} {
		_, calls, err := runCLI(t, nil, append(args, "--limit", "-1")...)
		if !errors.As(err, new(usageError)) || len(calls) != 0 {
			t.Errorf("%v: err %v (%T), calls %d", args, err, err, len(calls))
		}
	}
}

func TestIssueTransitionAmbiguousNameListsIDs(t *testing.T) {
	h := jsonHandler(map[string]any{"transitions": []any{
		map[string]any{"id": "31", "name": "Done", "to": map[string]any{"name": "Closed"}},
		map[string]any{"id": "41", "name": "Done", "to": map[string]any{"name": "Resolved"}},
	}})
	_, calls, err := runCLI(t, h, "issue", "transition", "ACM-1", "--to", "done")
	if err == nil || !strings.Contains(err.Error(), "31") || !strings.Contains(err.Error(), "41") || len(calls) != 1 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
	// listing keeps showing IDs
	out, _, err := runCLI(t, h, "issue", "transition", "ACM-1")
	if err != nil || !strings.Contains(out, "31\tDone\tClosed") {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestIssueAttachRejectsDirectory(t *testing.T) {
	_, calls, err := runCLI(t, nil, "issue", "attach", "ACM-1", os.TempDir())
	if err == nil || len(calls) != 0 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
}

func TestIssueListNegativeLimitIsUsageError(t *testing.T) {
	_, calls, err := runCLI(t, nil, "issue", "list", "--jql", "x", "--limit", "-1")
	if !errors.As(err, new(usageError)) || len(calls) != 0 {
		t.Errorf("err %v (%T), calls %d", err, err, len(calls))
	}
}

func TestIssueListShowingLineUsesStderrVar(t *testing.T) {
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	h := func(c call, w http.ResponseWriter) {
		w.Write([]byte(`{"total":5,"issues":[{"key":"K-1","fields":{"summary":"s"}}]}`))
	}
	if _, _, err := runCLI(t, h, "issue", "list", "--jql", "x", "--limit", "1"); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != "showing 1 of 5 issues\n" {
		t.Errorf("stderr %q", got)
	}
}
