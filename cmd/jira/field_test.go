package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

var testFields = []map[string]any{
	{"id": "summary", "name": "Summary", "schema": map[string]any{"type": "string", "system": "summary"}},
	{"id": "customfield_10010", "name": "Story Points", "schema": map[string]any{"type": "number", "custom": "com.atlassian.jira.plugin.system.customfieldtypes:float"}},
	{"id": "customfield_10020", "name": "Sprint", "description": "story points per sprint", "schema": map[string]any{"type": "array", "custom": "com.pyxis.greenhopper.jira:gh-sprint"}},
	{"id": "assignee", "name": "assignee", "schema": map[string]any{"type": "user"}},
}

// fieldHandler fakes /field/search: query matches name or description, id is
// exact, type=custom keeps custom fields, and the result is paged.
func fieldHandler(c call, w http.ResponseWriter) {
	q, _ := url.ParseQuery(c.RawQuery)
	var m []any
	for _, f := range testFields {
		if q.Get("type") == "custom" && f["schema"].(map[string]any)["custom"] == nil {
			continue
		}
		if s := q.Get("query"); s != "" && !strings.Contains(strings.ToLower(f["name"].(string)+" "+str(f, "description")), strings.ToLower(s)) {
			continue
		}
		if s := q.Get("id"); s != "" && f["id"] != s {
			continue
		}
		m = append(m, f)
	}
	start, _ := strconv.Atoi(q.Get("startAt"))
	max, _ := strconv.Atoi(q.Get("maxResults"))
	end := min(start+max, len(m))
	json.NewEncoder(w).Encode(map[string]any{"values": m[start:end], "isLast": end >= len(m), "total": len(m)})
}

func TestFieldListDefaultAndLimit(t *testing.T) {
	errb := captureStderr(t)
	out, calls, err := runCLI(t, fieldHandler, "field", "list", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(calls[0].RawQuery)
	if calls[0].Path != "/rest/api/2/field/search" || q.Get("orderBy") != "name" || q.Get("maxResults") != "2" {
		t.Fatalf("call %s?%s", calls[0].Path, calls[0].RawQuery)
	}
	if want := "ID\tNAME\tTYPE\nsummary\tSummary\tstring\ncustomfield_10010\tStory Points\tnumber (float)"; out != want {
		t.Fatalf("stdout = %q", out)
	}
	if got := errb.String(); !strings.Contains(got, "more: showing 2 of 4;") {
		t.Fatalf("stderr = %q", got)
	}
}

func TestFieldListCustom(t *testing.T) {
	out, calls, err := runCLI(t, fieldHandler, "field", "list", "--custom")
	if err != nil || !strings.Contains(calls[0].RawQuery, "type=custom") {
		t.Fatalf("err %v call %v", err, calls)
	}
	if strings.Contains(out, "summary") || !strings.Contains(out, "customfield_10020\tSprint\tarray (gh-sprint)") {
		t.Fatalf("stdout = %q", out)
	}
}

func TestFieldListSearch(t *testing.T) {
	// Name match, case-insensitive; the description-only hit (Sprint) is dropped.
	out, _, err := runCLI(t, fieldHandler, "field", "list", "--search", "STORY")
	if err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, "customfield_10010\tStory Points") {
		t.Fatalf("err %v stdout %q", err, out)
	}
	// An exact ID is found although the server's query ignores IDs.
	out, calls, err := runCLI(t, fieldHandler, "field", "list", "--search", "customfield_10020")
	if err != nil || !strings.Contains(out, "customfield_10020\tSprint") || len(calls) != 2 {
		t.Fatalf("err %v calls %d stdout %q", err, len(calls), out)
	}
	// Matches are sorted by name and cut to the limit with the hint.
	errb := captureStderr(t)
	out, _, err = runCLI(t, fieldHandler, "field", "list", "--search", "s", "--limit", "1")
	if err != nil || out != "ID\tNAME\tTYPE\nassignee\tassignee\tuser" {
		t.Fatalf("err %v stdout %q", err, out)
	}
	if got := errb.String(); !strings.Contains(got, "more: showing 1 of 4;") {
		t.Fatalf("stderr = %q", got)
	}
}

func TestFieldListJSON(t *testing.T) {
	out, _, err := runCLI(t, fieldHandler, "field", "list", "--json", "--limit", "0")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 4 {
		t.Fatalf("err %v out %s", err, out)
	}
	for _, f := range got {
		if f["id"] == nil || f["description"] != nil {
			t.Fatalf("field = %v", f)
		}
	}
	if got[1]["custom"] != true || got[1]["schema"].(map[string]any)["type"] != "number" || got[0]["custom"] != false {
		t.Fatalf("fields = %v", got)
	}
	raw, _, _ := runCLI(t, fieldHandler, "field", "list", "--raw", "--limit", "0")
	if !strings.Contains(raw, `"description":"story points per sprint"`) {
		t.Fatalf("raw = %s", raw)
	}
}
