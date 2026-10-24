package main

// CLI-level tests for the read commands, against a fake server like write_test.go.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func jsonHandler(body any) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) { json.NewEncoder(w).Encode(body) }
}

func TestProjectListLeadHeaderFollowsFlagValue(t *testing.T) {
	h := jsonHandler([]map[string]any{{"key": "ACM", "name": "Acm", "lead": map[string]any{"name": "jdoe"}}})
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"project", "list"}, "KEY\tNAME\nACM\tAcm"},
		{[]string{"project", "list", "--lead"}, "KEY\tNAME\tLEAD\nACM\tAcm\tjdoe"},
		{[]string{"project", "list", "--lead=false"}, "KEY\tNAME\nACM\tAcm"},
	} {
		out, _, err := runCLI(t, h, tc.args...)
		if err != nil || out != tc.want {
			t.Errorf("%v: out %q err %v, want %q", tc.args, out, err, tc.want)
		}
	}
}

func TestIssueFieldsRequiredFiltersJSON(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		if strings.HasSuffix(c.Path, "/issuetypes") {
			json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{map[string]any{"id": "1", "name": "Bug"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{
			map[string]any{"fieldId": "summary", "name": "Summary", "required": true},
			map[string]any{"fieldId": "labels", "name": "Labels", "required": false},
		}})
	}
	out, _, err := runCLI(t, h, "issue", "fields", "--project", "ACM", "--type", "Bug", "--required", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"summary"`) || strings.Contains(out, `"labels"`) {
		t.Fatalf("stdout = %s", out)
	}
}

func TestIssueListFieldsCellsStayOnOneLine(t *testing.T) {
	h := jsonHandler(map[string]any{"total": 1, "issues": []any{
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
	for _, tc := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"full", map[string]any{"name": "jdoe", "displayName": "J Doe", "emailAddress": "j@example.com", "key": "JIRAUSER1", "timeZone": "Europe/Madrid"},
			"name: jdoe\ndisplayName: J Doe\nemailAddress: j@example.com"},
		{"no email", map[string]any{"name": "jdoe", "displayName": "J Doe", "key": "JIRAUSER1"},
			"name: jdoe\ndisplayName: J Doe"},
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

func TestServerInfoOutput(t *testing.T) {
	h := jsonHandler(map[string]any{"version": "9.17.4", "deploymentType": "Server", "baseUrl": "https://jira.example.com", "buildNumber": 917004})
	out, calls, err := runCLI(t, h, "serverinfo")
	if err != nil {
		t.Fatal(err)
	}
	if want := "version: 9.17.4\ndeploymentType: Server\nbaseUrl: https://jira.example.com"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/rest/api/2/serverInfo" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestIssueListDefaultTable(t *testing.T) {
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	// Search keeps paging while startAt < total, so later pages come back empty.
	h := func(c call, w http.ResponseWriter) {
		var req struct{ StartAt int }
		json.Unmarshal(c.Body, &req)
		issues := []any{}
		if req.StartAt == 0 {
			issues = []any{
				map[string]any{"key": "ACM-1", "fields": map[string]any{
					"summary":  "first\nline\twith  gaps",
					"status":   map[string]any{"name": "Open"},
					"assignee": map[string]any{"name": "jdoe", "displayName": "J Doe"},
				}},
				map[string]any{"key": "ACM-2", "fields": map[string]any{
					"summary": "second",
					"status":  map[string]any{"name": "Done"},
				}},
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"total": 5, "issues": issues})
	}
	out, calls, err := runCLI(t, h, "issue", "list", "--jql", "project=ACM")
	if err != nil {
		t.Fatal(err)
	}
	want := "KEY\tSTATUS\tASSIGNEE\tSUMMARY\nACM-1\tOpen\tjdoe\tfirst line with gaps\nACM-2\tDone\t-\tsecond"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if got := b.String(); got != "showing 2 of 5 issues\n" {
		t.Errorf("stderr = %q", got)
	}
	if len(calls) == 0 || calls[0].Method != "POST" || calls[0].Path != "/rest/api/2/search" {
		t.Fatalf("calls = %+v", calls)
	}
	var body struct {
		JQL    string   `json:"jql"`
		Fields []string `json:"fields"`
	}
	if err := json.Unmarshal(calls[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.JQL != "project=ACM" || strings.Join(body.Fields, ",") != "summary,status,assignee" {
		t.Errorf("body = %s", calls[0].Body)
	}
}
