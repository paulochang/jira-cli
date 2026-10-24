package main

// CLI-level tests for `tempo edit` and `tempo delete`. The fake fails the test
// on any PUT or DELETE unless the test enables writes.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const worklogPath = "/rest/tempo-timesheets/4/worklogs/"

type editSrv struct {
	*logSrv
	puts  []call
	dels  []call
	allow bool
	body  string // response body of PUT/DELETE; empty = 204
}

func (s *editSrv) handler(c call, w http.ResponseWriter) {
	rest, ok := strings.CutPrefix(c.Path, worklogPath)
	if !ok || rest == "search" || rest == "" {
		s.logSrv.handler(c, w)
		return
	}
	switch c.Method {
	case "GET":
		id, _ := strconv.Atoi(rest)
		for _, m := range s.worklogs {
			if m["tempoWorklogId"] == id {
				json.NewEncoder(w).Encode(m)
				return
			}
		}
		w.WriteHeader(400)
		w.Write([]byte(`{"errorMessages":[],"errors":{}}`))
	case "PUT", "DELETE":
		if !s.allow {
			s.t.Errorf("unexpected %s %s", c.Method, c.Path)
			w.WriteHeader(500)
			return
		}
		if c.Method == "PUT" {
			s.puts = append(s.puts, c)
		} else {
			s.dels = append(s.dels, c)
		}
		if s.body == "" {
			w.WriteHeader(204)
		} else {
			w.Write([]byte(s.body))
		}
	default:
		s.t.Errorf("unexpected %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	}
}

func newEditSrv(t *testing.T) *editSrv {
	s := &editSrv{logSrv: newLogSrv(t)}
	s.worklogs = []map[string]any{
		fakeWorklog(11, "2026-10-20 09:00:00.000", "ACM-1", 7200, "1000000004", "first\nline"),
		fakeWorklog(12, "2026-10-20 13:00:00.000", "ACM-2", 14400, "1000000004", "other"),
		fakeWorklog(13, "2026-10-21 09:00:00.000", "ACM-1", 3600, "1000000004", "short"),
		fakeWorklog(14, "2026-10-12 09:00:00.000", "ACM-1", 3600, "1000000004", "approved"),
	}
	s.worklogs[2]["worker"] = "someone.else"
	s.worklogs[3]["billableSeconds"] = 1800
	s.periods["2026-10-12"] = fakePeriod("approved", "2026-10-12", "2026-10-18", 0, 0, 144000, "")
	return s
}

func nonGet(calls []call) []call {
	var out []call
	for _, c := range calls {
		if c.Method != "GET" && c.Path != searchPath {
			out = append(out, c)
		}
	}
	return out
}

// baseBody is toWrite of worklog 11 as the fixture decodes it.
func baseBody() map[string]any {
	return map[string]any{"worker": "alice.example", "originTaskId": "2447035", "started": "2026-10-20 09:00:00.000",
		"timeSpentSeconds": 7200.0, "billableSeconds": 7200.0, "comment": "first\nline", "attributes": contract(1.0, "1000000004")}
}

func TestTempoEditDryRunSendsNoWrite(t *testing.T) {
	s := newEditSrv(t)
	out, calls, err := runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "1")
	if err != nil {
		t.Fatal(err)
	}
	want := "before:\n  id: 11\n  date: 2026-10-20\n  start: 09:00\n  issue: ACM-1\n  hours: 2\n  billable: 2\n  account: 1000000004\n  comment: first ⏎ line\n" +
		"after:\n  id: 11\n  date: 2026-10-20\n  start: 09:00\n  issue: ACM-1\n  hours: 1\n  billable: 1\n  account: 1000000004\n  comment: first ⏎ line"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if n := nonGet(calls); len(n) != 0 {
		t.Errorf("writes sent: %v", n)
	}
	// lowering the hours needs neither the schedule nor a search
	for _, c := range calls {
		if c.Path == searchPath || strings.Contains(c.Path, "schedule") {
			t.Errorf("unexpected %s", c.Path)
		}
	}
	out, _, err = runCLI(t, s.handler, "tempo", "edit", "11", "--comment", "x", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["before"]["comment"] != "first\nline" || got["after"]["comment"] != "x" || got["after"]["id"] != 11.0 {
		t.Errorf("json %s", out)
	}
}

func TestTempoEditPutBody(t *testing.T) {
	cases := []struct {
		name string
		args []string
		key  string
		val  any
		also map[string]any // further keys that change with it
	}{
		{"comment", []string{"--comment", "new"}, "comment", "new", nil},
		{"empty comment", []string{"--comment", ""}, "comment", "", nil},
		{"account", []string{"--account", "ACC-F"}, "attributes", contract(1.0, "ACC-F"), nil},
		{"hours down", []string{"--hours", "1.5"}, "timeSpentSeconds", 5400.0, map[string]any{"billableSeconds": 5400.0}},
		{"hours up", []string{"--hours", "3"}, "timeSpentSeconds", 10800.0, map[string]any{"billableSeconds": 10800.0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newEditSrv(t)
			s.allow = true
			args := append([]string{"tempo", "edit", "11", "--apply"}, tc.args...)
			out, calls, err := runCLI(t, s.handler, args...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(out, "updated worklog 11") {
				t.Errorf("out %q", out)
			}
			if len(s.puts) != 1 || s.puts[0].Path != worklogPath+"11" {
				t.Fatalf("puts %v (calls %v)", s.puts, nonGet(calls))
			}
			want := baseBody()
			want[tc.key] = tc.val
			for k, v := range tc.also {
				want[k] = v
			}
			if got := s.puts[0].json(t); !reflect.DeepEqual(got, want) {
				t.Errorf("body %v\nwant %v", got, want)
			}
		})
	}
}

func TestTempoEditBillableKept(t *testing.T) {
	s := newEditSrv(t)
	s.allow = true
	s.worklogs[0]["billableSeconds"] = 3600 // differs from the hours: stays
	if _, _, err := runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "1", "--apply"); err != nil {
		t.Fatal(err)
	}
	if b := s.puts[0].json(t)["billableSeconds"]; b != 3600.0 {
		t.Errorf("billable %v", b)
	}
}

func TestTempoEditApplyJSON(t *testing.T) {
	s := newEditSrv(t)
	s.allow = true
	s.body = `{"tempoWorklogId":11}`
	out, _, err := runCLI(t, s.handler, "tempo", "edit", "11", "--comment", "c", "--apply", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if json.Unmarshal([]byte(out), &got) != nil || got["updated"] != 11.0 || got["after"] == nil {
		t.Errorf("out %s", out)
	}
}

func TestTempoEditRaiseOverCap(t *testing.T) {
	s := newEditSrv(t)
	s.allow = true
	// day has 2h (this) + 4h (other) = 6h of 8h: 4h would be 8h, 4.5h is over
	if _, calls, err := runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "4", "--apply"); err != nil || len(s.puts) != 1 {
		t.Fatalf("4h: %v %v", err, nonGet(calls))
	}
	s = newEditSrv(t)
	s.allow = true
	_, _, err := runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "4.5", "--apply")
	if err == nil || !strings.Contains(err.Error(), "cap") {
		t.Fatalf("err %v", err)
	}
	if len(s.puts) != 0 {
		t.Error("PUT sent")
	}
	// the dry run fails the same way
	if _, _, err = runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "4.5"); err == nil {
		t.Error("dry run passed")
	}
}

func TestTempoEditRaiseDuplicate(t *testing.T) {
	s := newEditSrv(t)
	s.allow = true
	s.worklogs = append(s.worklogs, fakeWorklog(15, "2026-10-20 15:00:00.000", "ACM-1", 10800, "1000000004", "first\nline"))
	s.worklogs[1]["timeSpentSeconds"] = 3600
	_, _, err := runCLI(t, s.handler, "tempo", "edit", "11", "--hours", "3", "--apply")
	if err == nil || !strings.Contains(err.Error(), "duplicate worklog 15") || len(s.puts) != 0 {
		t.Errorf("err %v puts %d", err, len(s.puts))
	}
}

func TestTempoEditAccountWarning(t *testing.T) {
	s := newEditSrv(t)
	errb := captureStderr(t)
	if _, _, err := runCLI(t, s.handler, "tempo", "edit", "11", "--account", "NOPE"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "account NOPE is not in the account list of ACM-1") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestTempoEditDeleteForeignWorklog(t *testing.T) {
	for _, args := range [][]string{{"edit", "13", "--comment", "x"}, {"delete", "13"}} {
		s := newEditSrv(t)
		s.allow = true
		_, _, err := runCLI(t, s.handler, append(append([]string{"tempo"}, args...), "--apply")...)
		if err == nil || !strings.Contains(err.Error(), "someone.else") || len(s.puts)+len(s.dels) != 0 {
			t.Errorf("%v: err %v", args, err)
		}
		if _, _, err = runCLI(t, s.handler, append(append([]string{"tempo"}, args...), "--apply", "--force")...); err != nil {
			t.Errorf("%v --force: %v", args, err)
		}
		if len(s.puts)+len(s.dels) != 1 {
			t.Errorf("%v --force: %d writes", args, len(s.puts)+len(s.dels))
		}
	}
}

func TestTempoEditDeleteApproval(t *testing.T) {
	for _, cmd := range [][]string{{"edit", "14", "--comment", "x"}, {"delete", "14"}} {
		s := newEditSrv(t)
		s.allow = true
		pre := append([]string{"tempo"}, cmd...)
		errb := captureStderr(t)
		if _, _, err := runCLI(t, s.handler, pre...); err != nil {
			t.Fatalf("%v dry run: %v", cmd, err)
		}
		if !strings.Contains(errb.String(), "warning: approval: period 2026-10-12..2026-10-18 is approved") {
			t.Errorf("%v stderr %q", cmd, errb.String())
		}
		_, _, err := runCLI(t, s.handler, append(pre, "--apply")...)
		if err == nil || !strings.Contains(err.Error(), "is approved, pass --force") || len(s.puts)+len(s.dels) != 0 {
			t.Errorf("%v apply: %v", cmd, err)
		}
		if _, _, err = runCLI(t, s.handler, append(pre, "--apply", "--force")...); err != nil || len(s.puts)+len(s.dels) != 1 {
			t.Errorf("%v force: %v", cmd, err)
		}
	}
}

func TestTempoDelete(t *testing.T) {
	s := newEditSrv(t)
	out, calls, err := runCLI(t, s.handler, "tempo", "delete", "11")
	if err != nil {
		t.Fatal(err)
	}
	want := "id: 11\ndate: 2026-10-20\nissue: ACM-1\nhours: 2\naccount: 1000000004\ncomment: first ⏎ line"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if n := nonGet(calls); len(n) != 0 {
		t.Errorf("writes: %v", n)
	}
	s.allow = true
	out, _, err = runCLI(t, s.handler, "tempo", "delete", "11", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "deleted worklog 11: 2026-10-20 ACM-1 2h first ⏎ line" {
		t.Errorf("out %q", out)
	}
	if len(s.dels) != 1 || s.dels[0].Path != worklogPath+"11" || len(s.dels[0].Body) != 0 {
		t.Errorf("dels %v", s.dels)
	}
	s.body = `{"ok":true}`
	out, _, err = runCLI(t, s.handler, "tempo", "delete", "11", "--apply", "--json")
	var got map[string]any
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got["deleted"] != 11.0 || got["issue"] != "ACM-1" {
		t.Errorf("json %q %v", out, err)
	}
}

func TestTempoEditDeleteUsageErrors(t *testing.T) {
	s := newEditSrv(t)
	for _, args := range [][]string{
		{"tempo", "edit"},
		{"tempo", "edit", "abc", "--hours", "1"},
		{"tempo", "edit", "0", "--hours", "1"},
		{"tempo", "edit", "11"},
		{"tempo", "edit", "11", "--force", "--apply"},
		{"tempo", "edit", "11", "--hours", "fill"},
		{"tempo", "edit", "11", "--hours", "0"},
		{"tempo", "edit", "11", "--account", ""},
		{"tempo", "edit", "11", "12", "--hours", "1"},
		{"tempo", "delete"},
		{"tempo", "delete", "x1"},
		{"tempo", "delete", "1", "2"},
	} {
		_, calls, err := runCLI(t, s.handler, args...)
		var b bytes.Buffer
		if code := exitCode(err, &b); code != 2 {
			t.Errorf("%v: exit %d (%v)", args, code, err)
		}
		if len(calls) != 0 {
			t.Errorf("%v: sent %d requests", args, len(calls))
		}
	}
}
