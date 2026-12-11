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
	// project/search pages with startAt/maxResults/isLast; --limit stops the paging.
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		start, _ := strconv.Atoi(q.Get("startAt"))
		max, _ := strconv.Atoi(q.Get("maxResults"))
		vals := []any{}
		for i := start; i < start+max && i < 3; i++ {
			vals = append(vals, map[string]any{"key": string(rune('A' + i)), "name": string(rune('a' + i))})
		}
		json.NewEncoder(w).Encode(map[string]any{"startAt": start, "maxResults": max, "total": 3, "isLast": start+max >= 3, "values": vals})
	}
	out, calls, err := runCLI(t, h, "project", "list", "--limit", "2")
	if err != nil || out != "KEY\tNAME\nA\ta\nB\tb" || len(calls) != 1 {
		t.Fatalf("out %q err %v calls %d", out, err, len(calls))
	}
	if q, _ := url.ParseQuery(calls[0].RawQuery); q.Get("maxResults") != "2" || q.Get("startAt") != "0" {
		t.Errorf("query = %s", calls[0].RawQuery)
	}
	// The default is 50, so 3 projects fit in one page.
	out, calls, err = runCLI(t, h, "project", "list")
	if err != nil || out != "KEY\tNAME\nA\ta\nB\tb\nC\tc" || len(calls) != 1 {
		t.Fatalf("out %q err %v calls %d", out, err, len(calls))
	}
}

func TestProjectListFollowsStartAt(t *testing.T) {
	// A server that caps the page size below what was asked for still gets paged fully.
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		start, _ := strconv.Atoi(q.Get("startAt"))
		vals := []any{map[string]any{"key": "P" + strconv.Itoa(start), "name": "n"}}
		json.NewEncoder(w).Encode(map[string]any{"isLast": start >= 2, "values": vals})
	}
	out, calls, err := runCLI(t, h, "project", "list")
	if err != nil || out != "KEY\tNAME\nP0\tn\nP1\tn\nP2\tn" || len(calls) != 3 {
		t.Fatalf("out %q err %v calls %d", out, err, len(calls))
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
	_, calls, err := runCLI(t, h, "issue", "transition", "ACM-1", "--to", "done", "--apply")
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
	_, calls, err := runCLI(t, nil, "issue", "attach", "ACM-1", os.TempDir(), "--apply")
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

// tokenPages serves n issues per page, always with a nextPageToken, as the
// real search/jql does until the last page.
func tokenPages(perPage, pages int) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		var req struct {
			NextPageToken string `json:"nextPageToken"`
			MaxResults    int    `json:"maxResults"`
		}
		json.Unmarshal(c.Body, &req)
		page, _ := strconv.Atoi(strings.TrimPrefix(req.NextPageToken, "tok"))
		n := perPage
		if req.MaxResults < n {
			n = req.MaxResults
		}
		issues := []any{}
		for i := 0; i < n; i++ {
			issues = append(issues, map[string]any{"key": "K-" + strconv.Itoa(page*perPage+i+1), "fields": map[string]any{"summary": "s"}})
		}
		resp := map[string]any{"issues": issues, "isLast": page+1 >= pages}
		if page+1 < pages {
			resp["nextPageToken"] = "tok" + strconv.Itoa(page+1)
		}
		json.NewEncoder(w).Encode(resp)
	}
}

func TestIssueListLimitStopsTokenPaging(t *testing.T) {
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	out, calls, err := runCLI(t, tokenPages(3, 5), "issue", "list", "--jql", "x", "--limit", "4")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || strings.Count(out, "\n") != 4 || !strings.Contains(out, "K-4\t") || strings.Contains(out, "K-5\t") {
		t.Fatalf("calls %d out %q", len(calls), out)
	}
	var second struct {
		MaxResults    int    `json:"maxResults"`
		NextPageToken string `json:"nextPageToken"`
	}
	json.Unmarshal(calls[1].Body, &second)
	if second.MaxResults != 1 || second.NextPageToken != "tok1" { // only what the limit still needs
		t.Errorf("second body = %s", calls[1].Body)
	}
	if got := b.String(); got != "more: showing 4, more exist; --limit N for more, --limit 0 for all\n" {
		t.Errorf("stderr %q", got)
	}
}

func TestIssueListLimitZeroFollowsAllPages(t *testing.T) {
	out, calls, err := runCLI(t, tokenPages(2, 3), "issue", "list", "--jql", "x", "--limit", "0", "--json")
	if err != nil || len(calls) != 3 || strings.Count(out, `"key"`) != 6 {
		t.Fatalf("calls %d err %v out %s", len(calls), err, out)
	}
	if strings.Contains(out, "total") || strings.Contains(out, "nextPageToken") {
		t.Errorf("envelope leaked: %s", out)
	}
}

func TestIssueListLastPageEndsWithoutHint(t *testing.T) {
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	// The limit lands exactly on the last page: nothing more matches, so no hint.
	if _, calls, err := runCLI(t, tokenPages(2, 1), "issue", "list", "--jql", "x", "--limit", "2"); err != nil || len(calls) != 1 {
		t.Fatalf("calls %d err %v", len(calls), err)
	}
	if b.String() != "" {
		t.Errorf("stderr %q", b.String())
	}
}

// listPages serves total items with ids 0..total-1 as startAt/maxResults pages
// under "values"; withTotal adds the total, isLast is always present.
func listPages(total int, withTotal bool) func(call, http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		start, _ := strconv.Atoi(q.Get("startAt"))
		max, _ := strconv.Atoi(q.Get("maxResults"))
		vals := []any{}
		for i := start; i < start+max && i < total; i++ {
			vals = append(vals, map[string]any{"id": i, "key": "K" + strconv.Itoa(i), "type": "scrum", "name": "N" + strconv.Itoa(i), "state": "active"})
		}
		resp := map[string]any{"isLast": start+max >= total, "values": vals}
		if withTotal {
			resp["total"] = total
		}
		json.NewEncoder(w).Encode(resp)
	}
}

func TestListsDefaultLimitAndMoreHint(t *testing.T) {
	cmds := [][]string{{"project", "list"}, {"board", "list"}, {"sprint", "list", "--board", "3"}}
	for _, args := range cmds {
		for _, withTotal := range []bool{true, false} {
			errb := captureStderr(t)
			out, calls, err := runCLI(t, listPages(120, withTotal), args...)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(out, "\n"); n != 50 { // header + 50 rows, no trailing newline
				t.Errorf("%v: %d lines", args, n)
			}
			q, _ := url.ParseQuery(calls[0].RawQuery)
			if len(calls) != 1 || q.Get("maxResults") != "50" {
				t.Errorf("%v: calls %d query %s", args, len(calls), calls[0].RawQuery)
			}
			want := "more: showing 50, more exist; --limit N for more, --limit 0 for all\n"
			if withTotal {
				want = "more: showing 50 of 120; --limit N for more, --limit 0 for all\n"
			}
			if errb.String() != want {
				t.Errorf("%v total=%v: stderr %q", args, withTotal, errb.String())
			}
		}
	}
}

func TestListsNoHintWhenEverythingFits(t *testing.T) {
	for _, args := range [][]string{{"project", "list"}, {"board", "list"}, {"sprint", "list", "--board", "3"}, {"project", "list", "--limit", "5"}} {
		errb := captureStderr(t)
		if _, _, err := runCLI(t, listPages(5, true), args...); err != nil {
			t.Fatal(err)
		}
		if errb.String() != "" {
			t.Errorf("%v: stderr %q", args, errb.String())
		}
	}
}

func TestListsLimitZeroFetchesEverythingWithoutHint(t *testing.T) {
	for _, args := range [][]string{{"project", "list"}, {"board", "list"}, {"sprint", "list", "--board", "3"}} {
		errb := captureStderr(t)
		out, calls, err := runCLI(t, listPages(120, false), append(args, "--limit", "0")...)
		if err != nil || len(calls) != 3 || strings.Count(out, "\n") != 120 || errb.String() != "" {
			t.Errorf("%v: err %v calls %d lines %d stderr %q", args, err, len(calls), strings.Count(out, "\n"), errb.String())
		}
	}
}

func TestListJSONStaysValidWithHint(t *testing.T) {
	errb := captureStderr(t)
	out, _, err := runCLI(t, listPages(120, true), "board", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var v []any
	if err := json.Unmarshal([]byte(out), &v); err != nil || len(v) != 50 {
		t.Fatalf("stdout is not one JSON array of 50: %v %d", err, len(v))
	}
	if !strings.HasPrefix(errb.String(), "more: showing 50 of 120;") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestIssueListDefaultLimitHintAndJSON(t *testing.T) {
	errb := captureStderr(t)
	out, calls, err := runCLI(t, tokenPages(10, 10), "issue", "list", "--jql", "x", "--json")
	var v struct{ Issues []any }
	if err != nil || json.Unmarshal([]byte(out), &v) != nil || len(v.Issues) != 50 || len(calls) != 5 {
		t.Fatalf("err %v calls %d out %.80s", err, len(calls), out)
	}
	if errb.String() != "more: showing 50, more exist; --limit N for more, --limit 0 for all\n" {
		t.Errorf("stderr %q", errb.String())
	}
}
