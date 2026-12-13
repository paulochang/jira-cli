package main

// Tests for the output conventions: status lines on stderr, "no results",
// "nothing to do", dry-run hints, batch commands and cut values. Everything
// runs against httptest fakes.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func failOnAnyCall(t *testing.T) func(call, http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		t.Errorf("unexpected request %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	}
}

// 4.1: an empty list prints nothing on stdout and "no results" on stderr.
func TestEmptyListsSayNoResults(t *testing.T) {
	cases := []struct {
		name string
		body string
		args []string
	}{
		{"issue list", `{"issues":[],"isLast":true}`, []string{"issue", "list", "--jql", "project = X"}},
		{"issue list --fields", `{"issues":[],"isLast":true}`, []string{"issue", "list", "--jql", "project = X", "--fields", "summary"}},
		{"project list", `{"values":[],"isLast":true}`, []string{"project", "list"}},
		{"issue attachments", `{"key":"ACM-1","fields":{"attachment":[]}}`, []string{"issue", "attachments", "ACM-1"}},
		{"issue changelog", `{"values":[],"total":0}`, []string{"issue", "changelog", "ACM-1"}},
		{"issue comment", `{"comments":[],"total":0,"startAt":0,"maxResults":50}`, []string{"issue", "comment", "ACM-1"}},
		{"issue transition", `{"transitions":[]}`, []string{"issue", "transition", "ACM-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errb := captureStderr(t)
			out, _, err := runCLI(t, okJSON(tc.body), tc.args...)
			if err != nil || out != "" {
				t.Fatalf("out %q err %v", out, err)
			}
			if got := errb.String(); got != "no results\n" {
				t.Errorf("stderr %q", got)
			}
		})
	}
	t.Run("json keeps []", func(t *testing.T) {
		captureStderr(t)
		out, _, err := runCLI(t, okJSON(`{"values":[],"isLast":true}`), "project", "list", "--json")
		if err != nil || out != "[]" {
			t.Errorf("out %q err %v", out, err)
		}
	})
	t.Run("tempo list", func(t *testing.T) {
		f := newLogCloud(t)
		f.worklogs = nil
		errb := captureStderr(t)
		out, err := f.run("tempo", "list", "--from", "2026-10-19", "--to", "2026-10-20")
		if err != nil || out != "" || errb.String() != "no results\n" {
			t.Errorf("out %q err %v stderr %q", out, err, errb.String())
		}
	})
}

// 4.2: a transition to the status the issue is in is nothing to do.
func TestTransitionNothingToDo(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		switch {
		case c.Method == "POST":
			t.Errorf("unexpected write %s", c.Path)
		case strings.HasSuffix(c.Path, "/transitions"):
			w.Write([]byte(`{"transitions":[{"id":"11","name":"Start","to":{"name":"In Progress"}}]}`))
		default:
			w.Write([]byte(`{"key":"ACM-1","fields":{"summary":"S","status":{"name":"Done"}}}`))
		}
	}
	for _, apply := range []bool{false, true} {
		args := []string{"issue", "transition", "ACM-1", "--to", "done"}
		if apply {
			args = append(args, "--apply")
		}
		errb := captureStderr(t)
		out, _, err := runCLI(t, h, args...)
		if err != nil || out != "" || errb.String() != "nothing to do: ACM-1 is already Done\n" {
			t.Errorf("apply=%v: out %q err %v stderr %q", apply, out, err, errb.String())
		}
	}
	errb := captureStderr(t)
	out, _, err := runCLI(t, h, "issue", "transition", "ACM-1", "--to", "done", "--json")
	if err != nil || out != `{"nothingToDo":true,"reason":"ACM-1 is already Done"}` {
		t.Errorf("json: out %q err %v", out, err)
	}
	_ = errb
	// a status that is not the current one stays an error
	if _, _, err := runCLI(t, h, "issue", "transition", "ACM-1", "--to", "Reopen"); err == nil || !strings.Contains(err.Error(), "no transition") {
		t.Errorf("err %v", err)
	}
}

func TestTempoEditNothingToDo(t *testing.T) {
	f := newEditCloud(t) // f.allow is off: a PUT fails the test
	for _, apply := range []bool{false, true} {
		args := []string{"tempo", "edit", "11", "--comment", "first\nline", "--hours", "2"}
		if apply {
			args = append(args, "--apply")
		}
		errb := captureStderr(t)
		out, err := f.run(args...)
		if err != nil || out != "" || errb.String() != "nothing to do: worklog 11 already has these values\n" {
			t.Errorf("apply=%v: out %q err %v stderr %q", apply, out, err, errb.String())
		}
	}
	if f.writesSent() != 0 {
		t.Error("write sent")
	}
}

func TestTempoDeleteMissingIsNothingToDo(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	errb := captureStderr(t)
	out, err := f.run("tempo", "delete", "999", "--apply")
	if err != nil || out != "" || errb.String() != "nothing to do: worklog 999 not found (already deleted?)\n" {
		t.Errorf("out %q err %v stderr %q", out, err, errb.String())
	}
	if f.writesSent() != 0 {
		t.Error("write sent")
	}
}

// 4.2: everything already logged.
func TestTempoLogNothingToDoGoesToStderr(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	f.worklogs = append(f.worklogs, f.wl(55, "2026-10-20", "09:00:00", "ACM-1", 7200, "1000000004", "c"))
	errb := captureStderr(t)
	out, err := f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "2", "--comment", "c", "--apply")
	if err != nil || out != "" || errb.String() != "nothing to do: 1 already logged\n" {
		t.Errorf("out %q err %v stderr %q", out, err, errb.String())
	}
	errb.Reset()
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "2", "--comment", "c", "--apply", "--json")
	if err != nil || out != `{"nothingToDo":true,"reason":"1 already logged"}` {
		t.Errorf("json: out %q err %v", out, err)
	}
}

// 4.3: Tempo dry runs end with the standard hint, and the banner is on stderr.
func TestTempoDryRunsHintOnStderr(t *testing.T) {
	f := newEditCloud(t)
	for _, args := range [][]string{
		{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1"},
		{"tempo", "edit", "11", "--hours", "1"},
		{"tempo", "delete", "11"},
	} {
		errb := captureStderr(t)
		out, err := f.run(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.HasSuffix(errb.String(), "dry run: add --apply to write\n") {
			t.Errorf("%v: stderr %q", args, errb.String())
		}
		if strings.Contains(out, "dry run") || strings.Contains(out, "account allocation") {
			t.Errorf("%v: stdout %q", args, out)
		}
		if args[1] == "log" && !strings.Contains(errb.String(), "note: account allocation is checked by Tempo at create time\n") {
			t.Errorf("banner missing on stderr: %q", errb.String())
		}
	}
}

// 4.5: tempo delete takes several IDs.
func TestTempoDeleteBatch(t *testing.T) {
	f := newEditCloud(t)
	errb := captureStderr(t)
	out, err := f.run("tempo", "delete", "11", "12")
	if err != nil {
		t.Fatal(err)
	}
	want := "would delete worklog 11: 2026-10-20 ACM-1 2h first ⏎ line\nwould delete worklog 12: 2026-10-20 ACM-2 4h other"
	if out != want || !strings.HasSuffix(errb.String(), "dry run: add --apply to write\n") || f.writesSent() != 0 {
		t.Errorf("dry run: out %q stderr %q", out, errb.String())
	}
	f.allow = true
	errb = captureStderr(t)
	out, err = f.run("tempo", "delete", "11", "999", "13", "12", "--apply")
	if err == nil || exitCode(err, new(strings.Builder)) != 1 {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(out, "deleted worklog 11:") || !strings.Contains(out, "deleted worklog 12:") || len(f.dels) != 2 {
		t.Errorf("out %q dels %d", out, len(f.dels))
	}
	es := errb.String()
	if !strings.Contains(es, "nothing to do: worklog 999 not found (already deleted?)") || !strings.Contains(es, "error: worklog 13 belongs to") {
		t.Errorf("stderr %q", es)
	}
	if strings.Count(es, "error:") != 1 {
		t.Errorf("the failure must be reported once: %q", es)
	}
	if o, _ := f.run("tempo", "delete", "999", "--json"); !strings.Contains(o, `"id":999`) {
		t.Errorf("nothing-to-do element lacks id: %q", o)
	}
	// --force covers every worklog
	f.dels = nil
	if _, err = f.run("tempo", "delete", "11", "13", "--apply", "--force"); err != nil || len(f.dels) != 2 {
		t.Errorf("force: %v %d", err, len(f.dels))
	}
	// several IDs in JSON: one array
	f.dels = nil
	out, err = f.run("tempo", "delete", "11", "12", "--apply", "--json")
	var arr []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &arr) != nil || len(arr) != 2 || arr[1]["deleted"] != 12.0 {
		t.Errorf("json %q %v", out, err)
	}
}

// 4.5: issue view takes several keys.
func TestIssueViewBatch(t *testing.T) {
	f := newCloud(t)
	errb := captureStderr(t)
	out, err := f.run("issue", "view", "ACM-1", "ACM-99", "ACM-2", "--fields", "summary")
	if err == nil || exitCode(err, new(strings.Builder)) != 1 {
		t.Fatalf("err %v", err)
	}
	want := "Key: ACM-1\nsummary: Summary of ACM-1\n\nKey: ACM-2\nsummary: Summary of ACM-2"
	if out != want {
		t.Errorf("out:\n%s", out)
	}
	if !strings.Contains(errb.String(), "error: issue ACM-99 not found; find it with jira issue list --jql ...") {
		t.Errorf("stderr %q", errb.String())
	}
	// one key: today's object; several: an array
	out, err = f.run("issue", "view", "ACM-1", "--fields", "summary", "--json")
	var one map[string]any
	if err != nil || json.Unmarshal([]byte(out), &one) != nil || one["key"] != "ACM-1" {
		t.Errorf("one: %q %v", out, err)
	}
	out, err = f.run("issue", "view", "ACM-1", "ACM-2", "--fields", "summary", "--json")
	var many []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &many) != nil || len(many) != 2 || many[1]["key"] != "ACM-2" || strings.Count(out, "\n") != 0 {
		t.Errorf("many: %q %v", out, err)
	}
	// --raw applies to each
	out, err = f.run("issue", "view", "ACM-1", "ACM-2", "--raw")
	if err != nil || json.Unmarshal([]byte(out), &many) != nil || len(many) != 2 {
		t.Errorf("raw: %q %v", out, err)
	}
	if _, err = f.run("issue", "view"); err == nil || exitCode(err, new(strings.Builder)) != 2 {
		t.Errorf("no key: %v", err)
	}
}

// 4.6: a 404 names what is missing and how to find it.
func TestNotFoundHints(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		w.WriteHeader(404)
		w.Write([]byte(`{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`))
	}
	for _, args := range [][]string{
		{"issue", "view", "ACM-9"},
		{"issue", "transition", "ACM-9"},
		{"issue", "comment", "ACM-9"},
		{"issue", "changelog", "ACM-9"},
		{"issue", "attachments", "ACM-9"},
	} {
		_, _, err := runCLI(t, h, args...)
		if err == nil || !strings.HasPrefix(err.Error(), "issue ACM-9 not found; find it with jira issue list --jql ...") ||
			!strings.Contains(err.Error(), "Issue does not exist") {
			t.Errorf("%v: %v", args, err)
		}
	}
	f := newEditCloud(t)
	_, err := f.run("tempo", "edit", "999", "--hours", "1")
	if err == nil || err.Error() != "worklog 999 not found; list them with jira tempo list" {
		t.Errorf("edit: %v", err)
	}
}

// 4.6: long failure lists are cut after five lines.
func TestListErrorsCapAtFive(t *testing.T) {
	var msgs []string
	for i := 1; i <= 8; i++ {
		msgs = append(msgs, fmt.Sprintf("m%d", i))
	}
	got := capLines(msgs)
	if strings.Join(got, "|") != "m1|m2|m3|m4|m5|+3 more" {
		t.Errorf("got %v", got)
	}
	if got = capLines(msgs[:5]); len(got) != 5 {
		t.Errorf("five stay: %v", got)
	}
}

func TestDownloadProblemsCapped(t *testing.T) {
	var ps []string
	for i := 1; i <= 8; i++ {
		ps = append(ps, fmt.Sprintf("attachment %d: exists", i))
	}
	got := problemsError(ps).Error()
	if strings.Count(got, "attachment ") != 5 || !strings.HasSuffix(got, "\n  +3 more") {
		t.Errorf("got %q", got)
	}
}

func TestTempoLogErrorsCapped(t *testing.T) {
	f := newLogCloud(t)
	errb := captureStderr(t)
	// a fill on seven days with no schedule: one error per day
	var entries []string
	for i := 2; i <= 8; i++ {
		entries = append(entries, fmt.Sprintf(`{"date":"2026-11-0%d","issue":"ACM-1","hours":"fill"}`, i))
	}
	p := writePlan(t, "["+strings.Join(entries, ",")+"]")
	_, err := f.run("tempo", "log", "--plan", p, "--apply")
	if err == nil {
		t.Fatal("want an error")
	}
	s := errb.String()
	if n := strings.Count(s, "error: "); n != 5 || !strings.Contains(s, "\n+2 more\n") {
		t.Errorf("stderr %q", s)
	}
}

// 4.7: status lines on stderr with the standard labels.
func TestStatusLabels(t *testing.T) {
	f := newLogCloud(t)
	errb := captureStderr(t)
	out, err := f.run("tempo", "accounts", "ACM-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "more:") || errb.String() != "more: 1 non-OPEN accounts, --all\n" {
		t.Errorf("accounts: out %q stderr %q", out, errb.String())
	}
}

func TestIssueViewHintIsANoteOnStderr(t *testing.T) {
	errb := captureStderr(t)
	h := okJSON(`{"key":"ACM-1","fields":{"summary":"S","comment":{"total":2,"comments":[]},"attachment":[{"id":"1"}]}}`)
	out, _, err := runCLI(t, h, "issue", "view", "ACM-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "comments:") {
		t.Errorf("stdout %q", out)
	}
	if !strings.HasPrefix(errb.String(), "note: comments: 2, attachments: 1 (") {
		t.Errorf("stderr %q", errb.String())
	}
}

// 4.8: cut values end with an ellipsis inside the 80 characters, and say so once.
func TestCutValuesNote(t *testing.T) {
	long := strings.Repeat("x", 100)
	if got := commentCell(long); len([]rune(got)) != 80 || !strings.HasSuffix(got, "…") {
		t.Errorf("commentCell = %q (%d)", got, len([]rune(got)))
	}
	if got := clCut(long); len([]rune(got)) != 80 || !strings.HasSuffix(got, "…") {
		t.Errorf("clCut = %q (%d)", got, len([]rune(got)))
	}
	f := newLogCloud(t)
	f.worklogs = []map[string]any{f.wl(1, "2026-10-20", "09:00:00", "ACM-1", 3600, "1000000004", long),
		f.wl(2, "2026-10-20", "10:00:00", "ACM-2", 3600, "1000000004", long), f.wl(3, "2026-10-21", "10:00:00", "ACM-2", 3600, "1000000004", "short")}
	errb := captureStderr(t)
	out, err := f.run("tempo", "list", "--from", "2026-10-19", "--to", "2026-10-23")
	if err != nil || strings.Contains(out, "...") || !strings.Contains(out, "…") {
		t.Errorf("out %q err %v", out, err)
	}
	if errb.String() != "note: 2 values cut to 80 chars; --json shows them whole\n" {
		t.Errorf("stderr %q", errb.String())
	}
	errb = captureStderr(t)
	h := okJSON(`{"total":1,"values":[{"created":"2026-12-10T09:15:00.000+0100","author":{"displayName":"A"},"items":[{"field":"description","fromString":"` + long + `","toString":"` + long + `"}]}]}`)
	out, _, err = runCLI(t, h, "issue", "changelog", "ACM-1")
	if err != nil || !strings.Contains(out, "…") {
		t.Errorf("out %q err %v", out, err)
	}
	if errb.String() != "note: 2 values cut to 80 chars; --json shows them whole\n" {
		t.Errorf("changelog stderr %q", errb.String())
	}
}

// 4.9: api write dry runs are text by default and end with the hint.
func TestAPIDryRunText(t *testing.T) {
	errb := captureStderr(t)
	withStdin(t, "{\n  \"a\": 1\n}")
	out, _, err := runCLI(t, failOnAnyCall(t), "api", "post", "/rest/api/2/x?z=1", "--input", "-", "--dry-run")
	if err != nil || out != "would POST /rest/api/2/x?z=1 (7 bytes)\n{\"a\":1}" {
		t.Errorf("out %q err %v", out, err)
	}
	if errb.String() != "dry run: drop --dry-run to send\n" {
		t.Errorf("stderr %q", errb.String())
	}
	errb = captureStderr(t)
	out, _, err = runCLI(t, failOnAnyCall(t), "api", "delete", "/rest/api/2/x/1", "--dry-run")
	if err != nil || out != "would DELETE /rest/api/2/x/1" || errb.String() != "dry run: drop --dry-run to send\n" {
		t.Errorf("delete: out %q err %v stderr %q", out, err, errb.String())
	}
	captureStderr(t)
	withStdin(t, `{"a":1}`)
	out, _, err = runCLI(t, failOnAnyCall(t), "api", "put", "/rest/api/2/x", "--input", "-", "--dry-run", "--json")
	if err != nil || out != `{"body":{"a":1},"dryRun":true,"method":"PUT","path":"/rest/api/2/x"}` {
		t.Errorf("json: out %q err %v", out, err)
	}
}
