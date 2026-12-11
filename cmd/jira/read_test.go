package main

// CLI-level tests for the read commands, against a fake server like write_test.go.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture loads a sanitised live Jira Cloud response from testdata/cloud.
func fixture(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cloud", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		// arrays (user search) are wrapped so callers can still use one helper
		var l []any
		if err2 := json.Unmarshal(b, &l); err2 != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return map[string]any{"_list": l}
	}
	return m
}

// fixtureList loads a fixture whose body is a JSON array.
func fixtureList(t *testing.T, name string) []any {
	t.Helper()
	return fixture(t, name)["_list"].([]any)
}

func jsonHandler(body any) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) { json.NewEncoder(w).Encode(body) }
}

func TestProjectListLeadHeaderFollowsFlagValue(t *testing.T) {
	page := fixture(t, "project_search_lead")
	page["isLast"] = true // the fixture is the first of many pages
	h := jsonHandler(page)
	for _, tc := range []struct {
		args []string
		want string
		q    string
	}{
		{[]string{"project", "list"}, "KEY\tNAME\nPRJA\tProject 5\nPRJB\tProject 6", ""},
		{[]string{"project", "list", "--lead"}, "KEY\tNAME\tLEAD\nPRJA\tProject 5\tUser 7\nPRJB\tProject 6\tUser 8", "lead"},
		{[]string{"project", "list", "--lead=false"}, "KEY\tNAME\nPRJA\tProject 5\nPRJB\tProject 6", ""},
	} {
		out, calls, err := runCLI(t, h, tc.args...)
		if err != nil || out != tc.want {
			t.Errorf("%v: out %q err %v, want %q", tc.args, out, err, tc.want)
		}
		if len(calls) != 1 || calls[0].Path != "/rest/api/2/project/search" {
			t.Fatalf("%v: calls = %+v", tc.args, calls)
		}
		if q, _ := url.ParseQuery(calls[0].RawQuery); q.Get("expand") != tc.q {
			t.Errorf("%v: expand = %q, want %q", tc.args, q.Get("expand"), tc.q)
		}
	}
}

func TestProjectListRawDropsTheEnvelope(t *testing.T) {
	page := fixture(t, "project_search_lead")
	page["isLast"] = true
	out, _, err := runCLI(t, jsonHandler(page), "project", "list", "--raw")
	if err != nil || !strings.HasPrefix(out, `[{`) || strings.Contains(out, `"nextPage"`) {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestIssueFieldsRequiredFiltersJSON(t *testing.T) {
	// Cloud's createmeta keeps the items under issueTypes and fields, with no isLast.
	h := func(c call, w http.ResponseWriter) {
		if strings.HasSuffix(c.Path, "/issuetypes") {
			json.NewEncoder(w).Encode(map[string]any{"total": 1, "issueTypes": []any{map[string]any{"id": "1", "name": "Bug"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"total": 2, "fields": []any{
			map[string]any{"fieldId": "summary", "name": "Summary", "required": true},
			map[string]any{"fieldId": "labels", "name": "Labels", "required": false},
		}})
	}
	out, calls, err := runCLI(t, h, "issue", "fields", "--project", "ACM", "--type", "Bug", "--required", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"summary"`) || strings.Contains(out, `"labels"`) {
		t.Fatalf("stdout = %s", out)
	}
	if len(calls) != 2 { // total reached: no third, empty page request
		t.Fatalf("calls = %d, want 2", len(calls))
	}
}

func TestIssueFieldsListsTypesFromFixture(t *testing.T) {
	out, _, err := runCLI(t, jsonHandler(fixture(t, "cm_types")), "issue", "fields", "--project", "ACM")
	if err != nil || !strings.HasPrefix(out, "ID\tNAME\n10000\tEpic") {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestIssueListFieldsCellsStayOnOneLine(t *testing.T) {
	h := jsonHandler(map[string]any{"isLast": true, "issues": []any{
		map[string]any{"key": "ACM-1", "fields": map[string]any{"description": "line one\n\tline two"}},
	}})
	out, _, err := runCLI(t, h, "issue", "list", "--jql", "project=ACM", "--fields", "description")
	if err != nil {
		t.Fatal(err)
	}
	if want := "KEY\tdescription\nACM-1\tline one line two"; out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

func TestSprintListBoardCheckedBeforeCredentials(t *testing.T) {
	// No URL or credentials anywhere: a missing --board must still be a usage error.
	t.Setenv("JIRA_URL", "")
	t.Setenv("JIRA_TOKEN", "")
	t.Setenv("JIRA_USER", "")
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if err := run([]string{"sprint", "list"}); !errors.As(err, new(usageError)) {
		t.Fatalf("err = %v (%T), want usageError", err, err)
	}
}

func TestSprintListQuery(t *testing.T) {
	h := jsonHandler(map[string]any{"isLast": true, "values": []any{map[string]any{"id": 7, "state": "active", "name": "S7"}}})
	out, calls, err := runCLI(t, h, "sprint", "list", "--board", "3", "--state", "active")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(calls[0].RawQuery)
	if calls[0].Path != "/rest/agile/1.0/board/3/sprint" || q.Get("state") != "active" || q.Get("maxResults") != "50" || q.Get("startAt") != "0" {
		t.Fatalf("call = %s?%s", calls[0].Path, calls[0].RawQuery)
	}
	if !strings.Contains(out, "7\tactive\tS7") {
		t.Fatalf("stdout = %q", out)
	}
}

func TestFlagErrorsAreFlagErrors(t *testing.T) {
	for _, args := range [][]string{
		{"issue", "list", "--limt", "5"},
		{"issue", "list", "--json=maybe"},
		{"issue", "list", "---x"},
		{"issue", "list", "--jql"},
	} {
		if _, _, err := runCLI(t, nil, args...); !errors.As(err, new(flagError)) {
			t.Errorf("%v: err = %v (%T), want flagError", args, err, err)
		}
	}
}

func TestMeOutput(t *testing.T) {
	full := fixture(t, "myself")
	noEmail := fixture(t, "myself")
	delete(noEmail, "emailAddress")
	for _, tc := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"full", full, "accountId: 557058:00000000-0000-0000-0000-000000000001\ndisplayName: User 1\nemailAddress: user1@example.com\ntimeZone: Europe/Bucharest"},
		{"no email", noEmail, "accountId: 557058:00000000-0000-0000-0000-000000000001\ndisplayName: User 1\ntimeZone: Europe/Bucharest"},
	} {
		out, calls, err := runCLI(t, jsonHandler(tc.body), "me")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if out != tc.want {
			t.Errorf("%s: stdout = %q, want %q", tc.name, out, tc.want)
		}
		if len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/myself" {
			t.Errorf("%s: calls = %+v", tc.name, calls)
		}
	}
}

func TestMeJSONKeepsTheCompleteUser(t *testing.T) {
	out, _, err := runCLI(t, jsonHandler(fixture(t, "myself")), "me", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"accountId"`, `"emailAddress"`, `"timeZone"`, `"active":true`, `"accountType"`} {
		if !strings.Contains(out, k) {
			t.Errorf("me --json lacks %s: %s", k, out)
		}
	}
}

func TestServerInfoOutput(t *testing.T) {
	out, calls, err := runCLI(t, jsonHandler(fixture(t, "serverinfo")), "serverinfo")
	if err != nil {
		t.Fatal(err)
	}
	if want := "deploymentType: Cloud\nversion: 1001.0.0-SNAPSHOT\ndisplayUrl: https://example.atlassian.net"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/serverInfo" {
		t.Errorf("calls = %+v", calls)
	}
}

// searchPages serves search1 (with a token), then search2 (the last page).
func searchPages(t *testing.T) func(c call, w http.ResponseWriter) {
	p1, p2 := fixture(t, "search1"), fixture(t, "search2")
	p2["isLast"] = true
	delete(p2, "nextPageToken")
	return func(c call, w http.ResponseWriter) {
		var req struct {
			NextPageToken string `json:"nextPageToken"`
		}
		json.Unmarshal(c.Body, &req)
		if req.NextPageToken == "" {
			json.NewEncoder(w).Encode(p1)
			return
		}
		json.NewEncoder(w).Encode(p2)
	}
}

func TestIssueListDefaultTable(t *testing.T) {
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	out, calls, err := runCLI(t, searchPages(t), "issue", "list", "--jql", "assignee = currentUser()", "--limit", "0")
	if err != nil {
		t.Fatal(err)
	}
	want := "KEY\tSTATUS\tASSIGNEE\tSUMMARY\n" +
		"ACM-10005\tReady for Development\tUser 1\tIssue summary 2\n" +
		"ACM-10011\tReady for Development\tUser 1\tIssue summary 8\n" +
		"ACM-10010\tOpen\t-\tIssue summary 9\n" +
		"ACM-10009\tIn Testing\t-\tIssue summary 10"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if b.String() != "" {
		t.Errorf("stderr = %q", b.String())
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2 pages", len(calls))
	}
	for _, c := range calls {
		if c.Method != "POST" || c.Path != "/rest/api/2/search/jql" {
			t.Fatalf("call = %+v", c)
		}
	}
	var body struct {
		JQL           string   `json:"jql"`
		Fields        []string `json:"fields"`
		MaxResults    int      `json:"maxResults"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := json.Unmarshal(calls[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.JQL != "assignee = currentUser()" || strings.Join(body.Fields, ",") != "summary,status,assignee" ||
		body.MaxResults != 100 || body.NextPageToken != "" {
		t.Errorf("first body = %s", calls[0].Body)
	}
	if err := json.Unmarshal(calls[1].Body, &body); err != nil || body.NextPageToken != fixture(t, "search1")["nextPageToken"] {
		t.Errorf("second body = %s (%v)", calls[1].Body, err)
	}
}

func TestIssueViewFixture(t *testing.T) {
	out, calls, err := runCLI(t, jsonHandler(fixture(t, "issue_fields")), "issue", "view", "ACM-10005")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Path != "/rest/api/2/issue/ACM-10005" {
		t.Fatalf("calls = %+v", calls)
	}
	for _, want := range []string{"Key: ACM-10005\n", "Summary: Issue summary 2\n", "Assignee: User 1\n", "Reporter: User ",
		"Parent: ACM-6560 Issue summary 3\n", "Links:\n  ", "Placeholder *text*"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "accountId") || strings.Contains(out, "557058") {
		t.Errorf("an accountId leaked into the text view:\n%s", out)
	}
}

func TestIssueViewFieldsRendersCommentAuthorsAsDisplayNames(t *testing.T) {
	out, _, err := runCLI(t, jsonHandler(fixture(t, "issue_fields")), "issue", "view", "ACM-10005", "--fields", "comment,attachment,assignee")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "comment:\n  User 3 ") || strings.Contains(out, "557058") || !strings.Contains(out, "assignee: User 1") {
		t.Errorf("stdout:\n%s", out)
	}
}

const (
	mentionA = "712020:aaaa-1111"
	mentionB = "712020:bbbb-2222"
)

// mentionServer serves one issue whose description and comment mention users,
// and /user/bulk with the given status and body.
func mentionServer(bulkStatus int, bulk string, issue map[string]any) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		switch c.Path {
		case "/rest/api/2/user/bulk":
			w.WriteHeader(bulkStatus)
			w.Write([]byte(bulk))
		case "/rest/api/2/search/jql":
			json.NewEncoder(w).Encode(map[string]any{"isLast": true, "issues": []any{issue}})
		default:
			json.NewEncoder(w).Encode(issue)
		}
	}
}

func mentionIssue() map[string]any {
	return map[string]any{"key": "K-1", "fields": map[string]any{
		"summary":     "S",
		"description": "Ping [~accountid:" + mentionA + "] and [~accountid:" + mentionB + "], again [~accountid:" + mentionA + "]\n{code}\n[~accountid:" + mentionA + "]\n{code}",
		"comment": map[string]any{"comments": []any{map[string]any{
			"author": map[string]any{"accountId": "557058:z", "displayName": "Zed"},
			"body":   "thanks [~accountid:" + mentionA + "]", "created": "2026-10-14T10:00:00.000+0200"}}},
	}}
}

const bulkAB = `{"isLast":true,"values":[{"accountId":"` + mentionA + `","displayName":"Ann A"},{"accountId":"` + mentionB + `","displayName":"Bob B"}]}`

func bulkCalls(calls []call) (n int, q url.Values) {
	for _, c := range calls {
		if c.Path == "/rest/api/2/user/bulk" {
			n++
			q, _ = url.ParseQuery(c.RawQuery)
		}
	}
	return
}

func TestIssueViewExpandsMentionsWithOneBulkRequest(t *testing.T) {
	out, calls, err := runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "view", "K-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Ping @Ann A and @Bob B, again @Ann A\n{code}\n[~accountid:"+mentionA+"]\n{code}") {
		t.Errorf("stdout:\n%s", out)
	}
	if n, q := bulkCalls(calls); n != 1 || len(q["accountId"]) != 2 { // distinct ids only
		t.Errorf("bulk requests %d, ids %v", n, q["accountId"])
	}
	out, calls, err = runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "view", "K-1", "--fields", "comment")
	if err != nil || !strings.Contains(out, "Zed 2026-10-14: thanks @Ann A") {
		t.Errorf("fields view: %q err %v", out, err)
	}
	if n, _ := bulkCalls(calls); n != 1 {
		t.Errorf("bulk requests %d", n)
	}
}

func TestIssueListCellsExpandMentions(t *testing.T) {
	out, calls, err := runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "list", "--jql", "x", "--fields", "comment")
	if err != nil || !strings.Contains(out, "K-1\tZed 2026-10-14: thanks @Ann A") {
		t.Fatalf("out %q err %v", out, err)
	}
	if n, _ := bulkCalls(calls); n != 1 {
		t.Errorf("bulk requests %d", n)
	}
}

func TestMentionsUnresolvedAndBulkErrorsAreTolerated(t *testing.T) {
	partial := `{"isLast":true,"values":[{"accountId":"` + mentionA + `","displayName":"Ann A"}]}`
	out, _, err := runCLI(t, mentionServer(200, partial, mentionIssue()), "issue", "view", "K-1")
	if err != nil || !strings.Contains(out, "@Ann A and [~accountid:"+mentionB+"]") {
		t.Errorf("partial: %q err %v", out, err)
	}
	for _, st := range []int{403, 404, 500} {
		out, _, err = runCLI(t, mentionServer(st, `{"errorMessages":["no"]}`, mentionIssue()), "issue", "view", "K-1")
		if err != nil || !strings.Contains(out, "[~accountid:"+mentionA+"]") {
			t.Errorf("bulk %d: %q err %v", st, out, err)
		}
	}
}

func TestNoBulkRequestWithoutMentions(t *testing.T) {
	_, calls, err := runCLI(t, mentionServer(200, bulkAB, map[string]any{"key": "K-1", "fields": map[string]any{"summary": "S", "description": "plain"}}), "issue", "view", "K-1")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := bulkCalls(calls); n != 0 {
		t.Errorf("bulk requests %d", n)
	}
	// a mention only inside a code block needs no lookup either
	_, calls, _ = runCLI(t, mentionServer(200, bulkAB, map[string]any{"key": "K-1", "fields": map[string]any{"description": "{code}[~accountid:x:y]{code}"}}), "issue", "view", "K-1")
	if n, _ := bulkCalls(calls); n != 0 {
		t.Errorf("code-only mention: bulk requests %d", n)
	}
}

func TestMentionsInJSONButNotRaw(t *testing.T) {
	out, _, err := runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "view", "K-1", "--json")
	if err != nil || !strings.Contains(out, "@Ann A and @Bob B") || strings.Contains(out, "thanks") {
		t.Errorf("json: %q err %v", out, err)
	}
	// comment bodies are only in the JSON when asked for
	out, _, err = runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "view", "K-1", "--json", "--fields", "comment")
	if err != nil || !strings.Contains(out, `thanks @Ann A`) {
		t.Errorf("json comment: %q err %v", out, err)
	}
	out, calls, err := runCLI(t, mentionServer(200, bulkAB, mentionIssue()), "issue", "view", "K-1", "--raw")
	if err != nil || !strings.Contains(out, "[~accountid:"+mentionA+"]") || strings.Contains(out, "@Ann") {
		t.Errorf("raw: %q err %v", out, err)
	}
	if n, _ := bulkCalls(calls); n != 0 {
		t.Errorf("--raw made %d bulk requests", n)
	}
}
