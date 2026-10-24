package main

// CLI-level tests for `tempo log`. The fake server fails the test on any write
// it was not told to expect, so a dry run that leaks a POST/PUT/DELETE is caught.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	searchPath = "/rest/tempo-timesheets/4/worklogs/search"
	createPath = "/rest/tempo-timesheets/4/worklogs"
	attrPath   = "/rest/tempo-core/1/work-attribute"
	// the live capture of the work attribute list (see internal/client/tempo_test.go)
	workAttrJSON = `[{"id":1,"key":"_Contract_","name":"Contract","type":{"name":"Account","value":"ACCOUNT","systemType":false},"externalUrl":"/rest/tempo-rest/1.0/accounts/json/billingKeyList/{IssueKey}","required":true,"sequence":0}]`
)

type logSrv struct {
	tempoFake
	t       *testing.T
	writes  bool // creates are expected
	failOn  int  // 1-based create that answers 400
	creates int
}

func (s *logSrv) handler(c call, w http.ResponseWriter) {
	switch {
	case c.Method == "PUT" || c.Method == "DELETE":
		s.t.Errorf("unexpected %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	case c.Method == "POST" && c.Path == createPath:
		if !s.writes {
			s.t.Errorf("unexpected write POST %s", c.Path)
			w.WriteHeader(500)
			return
		}
		s.creates++
		if s.creates == s.failOn {
			w.WriteHeader(400)
			w.Write([]byte(`{"errorMessages":["account not allowed"],"errors":{}}`))
			return
		}
		w.Write([]byte(`[{"tempoWorklogId":` + string(rune('0'+s.creates)) + `00}]`))
	case c.Method == "POST" && c.Path != searchPath:
		s.t.Errorf("unexpected POST %s", c.Path)
		w.WriteHeader(500)
	case c.Path == attrPath:
		w.Write([]byte(workAttrJSON))
	default:
		s.tempoFake.handler(c, w)
	}
}

func newLogSrv(t *testing.T) *logSrv {
	oldNow, oldLocal := now, time.Local
	t.Cleanup(func() { now, time.Local = oldNow, oldLocal })
	now = func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }
	time.Local = time.UTC
	captureStderr(t) // keep warnings out of the test log
	var sched []map[string]any
	for _, d := range []string{"13", "14", "15", "16", "19", "20", "21", "22", "23", "26", "27"} {
		sched = append(sched, fakeDay("2026-10-"+d, "WORKING_DAY", 28800, ""))
	}
	for _, d := range []string{"17", "18", "24", "25"} {
		sched = append(sched, fakeDay("2026-10-"+d, "NON_WORKING_DAY", 0, ""))
	}
	return &logSrv{t: t, tempoFake: tempoFake{
		tz: "Europe/Zurich", key: "alice.example", schedule: sched,
		acctField: "ACC-D",
		projAccts: []map[string]any{
			{"key": "ACC-D", "name": "Default", "status": "OPEN", "global": false},
			{"key": "1000000004", "name": "Core", "status": "OPEN", "global": false},
			{"key": "ACC-F", "name": "Flag", "status": "OPEN", "global": false},
		},
		periods: map[string]map[string]any{
			"2026-10-19": fakePeriod("open", "2026-10-19", "2026-10-25", 0, 0, 144000, ""),
			"2026-10-26": fakePeriod("open", "2026-10-26", "2026-11-01", 0, 0, 144000, ""),
		},
		worklogs: []map[string]any{
			fakeWorklog(1, "2026-10-05 09:00:00.000", "ACM-1", 3600, "1000000004", "old"),
		},
	}}
}

func captureStderr(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	return &b
}

func creates(calls []call) []call {
	var out []call
	for _, c := range calls {
		if c.Method == "POST" && c.Path == createPath {
			out = append(out, c)
		}
	}
	return out
}

func bodies(t *testing.T, calls []call) []map[string]any {
	var out []map[string]any
	for _, c := range creates(calls) {
		out = append(out, c.json(t))
	}
	return out
}

func contract(id any, v string) map[string]any {
	return map[string]any{"_Contract_": map[string]any{"name": "Contract", "workAttributeId": id, "value": v}}
}

func writePlan(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTempoLogDryRunSendsNoWrite(t *testing.T) {
	s := newLogSrv(t) // writes disabled: the handler fails the test on any create
	errb := captureStderr(t)
	out, calls, err := runCLI(t, s.handler, "tempo", "log", "--issue", "acm-1", "--date", "2026-10-20",
		"--hours", "2", "--comment", "did **x**\nand y")
	if err != nil {
		t.Fatal(err)
	}
	want := "2026-10-20 0→2 (+2) / 8\n" +
		"  ACM-1\t2\t1000000004(last-used)\tdid **x** ⏎ and y\n" +
		"account allocation is checked by Tempo at create time"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if errb.Len() != 0 {
		t.Errorf("stderr %q", errb.String())
	}
	if len(creates(calls)) != 0 {
		t.Error("write sent")
	}
	// plan mode, file and stdin
	p := writePlan(t, `[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"c"}]`)
	if _, calls, err = runCLI(t, s.handler, "tempo", "log", "--plan", p); err != nil || len(creates(calls)) != 0 {
		t.Fatalf("plan file: %v", err)
	}
	withStdin(t, `{"entries":[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"c"}],"days":[],"warnings":[]}`)
	if _, calls, err = runCLI(t, s.handler, "tempo", "log", "--plan", "-"); err != nil || len(creates(calls)) != 0 {
		t.Fatalf("plan stdin: %v", err)
	}
}

func TestTempoLogApplyBodies(t *testing.T) {
	s := newLogSrv(t)
	s.writes = true
	out, calls, err := runCLI(t, s.handler, "tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20",
		"--hours", "1.5", "--comment", "c", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "logged 1 worklog: 100" {
		t.Errorf("out %q", out)
	}
	want := map[string]any{"worker": "alice.example", "originTaskId": "ACM-1", "started": "2026-10-20 09:00:00.000",
		"timeSpentSeconds": 5400.0, "comment": "c", "attributes": contract(1.0, "1000000004")}
	got := bodies(t, calls)
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("body %v\nwant %v", got, want)
	}
	if _, ok := got[0]["billableSeconds"]; ok {
		t.Error("billableSeconds sent without --billable")
	}
	// the attribute id is looked up before the first create
	var order []string
	for _, c := range calls {
		if c.Path == attrPath || c.Path == createPath {
			order = append(order, c.Path)
		}
	}
	if !reflect.DeepEqual(order, []string{attrPath, createPath}) {
		t.Errorf("order %v", order)
	}

	// --start overrides 09:00; --billable 0 is sent (non-billable); --json summary
	s = newLogSrv(t)
	s.writes = true
	out, calls, err = runCLI(t, s.handler, "tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20",
		"--hours", "1", "--start", "14:30", "--billable", "0", "--account", "ACC-F", "--apply", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"created":[100]}` {
		t.Errorf("json out %q", out)
	}
	b := bodies(t, calls)[0]
	if b["started"] != "2026-10-20 14:30:00.000" || b["billableSeconds"] != 0.0 || !reflect.DeepEqual(b["attributes"], contract(1.0, "ACC-F")) {
		t.Errorf("body %v", b)
	}
}

const roundTripPlan = `[
 {"date":"2026-10-20","issue":"ACM-1","hours":3,"comment":"a"},
 {"date":"2026-10-20","issue":"HR-2","hours":"fill","comment":"b","billable":1.5},
 {"date":"2026-10-21","issue":"ACM-1","hours":1.5,"comment":"","start":"10:15"}]`

func TestTempoLogRoundTrip(t *testing.T) {
	s := newLogSrv(t)
	dry, calls, err := runCLI(t, s.handler, "tempo", "log", "--plan", writePlan(t, roundTripPlan), "--json")
	if err != nil || len(creates(calls)) != 0 {
		t.Fatalf("dry run: %v", err)
	}
	var d struct {
		Entries  []map[string]any `json:"entries"`
		Days     []map[string]any `json:"days"`
		Skipped  []any            `json:"skipped"`
		Warnings []string         `json:"warnings"`
		Errors   []string         `json:"errors"`
	}
	if err := json.Unmarshal([]byte(dry), &d); err != nil {
		t.Fatalf("%v: %s", err, dry)
	}
	allowed := map[string]bool{"date": true, "issue": true, "hours": true, "comment": true, "account": true, "start": true, "billable": true}
	if len(d.Entries) != 3 {
		t.Fatalf("entries %v", d.Entries)
	}
	for _, e := range d.Entries {
		for k := range e {
			if !allowed[k] {
				t.Errorf("entry has key %q", k)
			}
		}
		if e["hours"] == "fill" || e["account"] == nil || e["start"] == nil {
			t.Errorf("entry not concrete: %v", e)
		}
	}
	if d.Entries[1]["hours"] != 5.0 || d.Entries[1]["account"] != "ACC-D" {
		t.Errorf("fill entry %v", d.Entries[1])
	}
	if d.Days[0]["required"] != 8.0 || d.Days[0]["new"] != 8.0 || d.Days[0]["logged"] != 0.0 {
		t.Errorf("day %v", d.Days[0])
	}
	if d.Skipped == nil || d.Warnings == nil || d.Errors == nil {
		t.Errorf("null arrays in %s", dry)
	}

	s.writes = true
	_, direct, err := runCLI(t, s.handler, "tempo", "log", "--plan", writePlan(t, roundTripPlan), "--apply")
	if err != nil {
		t.Fatal(err)
	}
	s.creates = 0
	withStdin(t, dry)
	_, fed, err := runCLI(t, s.handler, "tempo", "log", "--plan", "-", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	a, b := bodies(t, direct), bodies(t, fed)
	if len(a) != 3 || !reflect.DeepEqual(a, b) {
		t.Errorf("direct %v\nfed back %v", a, b)
	}
}

func TestTempoLogOverCapWritesNothing(t *testing.T) {
	s := newLogSrv(t)
	s.writes = true
	errb := captureStderr(t)
	plan := `[{"date":"2026-10-20","issue":"ACM-1","hours":9,"comment":"a"},
	          {"date":"2026-10-21","issue":"ACM-1","hours":2,"comment":"b"}]`
	out, calls, err := runCLI(t, s.handler, "tempo", "log", "--plan", writePlan(t, plan), "--apply")
	if err == nil || exitCode(err, &bytes.Buffer{}) != 1 {
		t.Fatalf("err %v", err)
	}
	if len(creates(calls)) != 0 {
		t.Error("something was written")
	}
	if !strings.Contains(errb.String(), "error: 2026-10-20: 0h logged plus 9h new exceeds the 8h day cap") || !strings.Contains(out, "2026-10-21") {
		t.Errorf("stderr %q stdout %q", errb.String(), out)
	}
}

func TestTempoLogAccountOrder(t *testing.T) {
	run := func(s *logSrv, issue string, extra ...string) (string, []call, error) {
		args := append([]string{"tempo", "log", "--issue", issue, "--date", "2026-10-20", "--hours", "1", "--comment", "c", "--json"}, extra...)
		return runCLI(t, s.handler, args...)
	}
	acct := func(out string) string {
		var d struct{ Entries []struct{ Account string } }
		if err := json.Unmarshal([]byte(out), &d); err != nil || len(d.Entries) != 1 {
			t.Fatalf("%v: %s", err, out)
		}
		return d.Entries[0].Account
	}
	s := newLogSrv(t)
	out, calls, err := run(s, "ACM-1", "--account", "ACC-F") // flag beats last-used and selected
	if err != nil || acct(out) != "ACC-F" || !strings.Contains(out, `"source":"flag"`) {
		t.Errorf("flag: %v %s", err, out)
	}
	if n := len(searches(calls)); n != 2 { // the plan's range plus ONE lookback
		t.Errorf("%d searches", n)
	}
	out, _, err = run(s, "ACM-1") // last-used beats selected (ACC-D)
	if err != nil || acct(out) != "1000000004" || !strings.Contains(out, `"source":"last-used"`) {
		t.Errorf("last-used: %v %s", err, out)
	}
	out, _, err = run(s, "HR-9") // no history: the issue's own
	if err != nil || acct(out) != "ACC-D" || !strings.Contains(out, `"source":"issue default"`) {
		t.Errorf("selected: %v %s", err, out)
	}
	s.acctField = ""
	out, _, err = run(s, "HR-9")
	if err == nil || !strings.Contains(out, `"errors":["no account for HR-9, pass --account"]`) {
		t.Errorf("none: %v %s", err, out)
	}
}

func TestTempoLogMidBatchFailure(t *testing.T) {
	plan := `[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"a"},
	          {"date":"2026-10-21","issue":"ACM-1","hours":2,"comment":"b"},
	          {"date":"2026-10-22","issue":"ACM-1","hours":2,"comment":"c"}]`
	s := newLogSrv(t)
	s.writes, s.failOn = true, 2
	out, calls, err := runCLI(t, s.handler, "tempo", "log", "--plan", writePlan(t, plan), "--apply")
	if err == nil || exitCode(err, &bytes.Buffer{}) != 1 {
		t.Fatalf("err %v", err)
	}
	if out != "logged 1 of 3 worklogs: 100" {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(err.Error(), "2026-10-21 ACM-1") || !strings.Contains(err.Error(), "account not allowed") {
		t.Errorf("err %v", err)
	}
	if n := len(creates(calls)); n != 2 {
		t.Errorf("%d creates, want to stop after the failing second", n)
	}

	s = newLogSrv(t)
	s.writes, s.failOn = true, 2
	out, _, err = runCLI(t, s.handler, "tempo", "log", "--plan", writePlan(t, plan), "--apply", "--json")
	if err == nil {
		t.Fatal("no error")
	}
	var j struct {
		Created []int
		Failed  map[string]any
	}
	if e := json.Unmarshal([]byte(out), &j); e != nil || !reflect.DeepEqual(j.Created, []int{100}) || j.Failed["date"] != "2026-10-21" {
		t.Errorf("json %v: %s", e, out)
	}
}

func TestTempoLogApproval(t *testing.T) {
	week := "2026-10-19..2026-10-25"
	args := []string{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--comment", "c"}
	for _, status := range []string{"approved", "waiting_for_approval", "something_new"} {
		set := func(s *logSrv) {
			s.periods["2026-10-19"] = fakePeriod(status, "2026-10-19", "2026-10-25", 0, 0, 144000, "")
		}
		// dry run: a warning, exit 0
		s := newLogSrv(t)
		set(s)
		errb := captureStderr(t)
		if _, _, err := runCLI(t, s.handler, args...); err != nil {
			t.Fatalf("%s dry run: %v", status, err)
		}
		if !strings.Contains(errb.String(), "warning: approval: period "+week+" is "+status) {
			t.Errorf("%s: stderr %q", status, errb.String())
		}
		// --apply: an error, nothing written
		s = newLogSrv(t)
		set(s)
		s.writes = true
		errb = captureStderr(t)
		_, calls, err := runCLI(t, s.handler, append(args, "--apply")...)
		if err == nil || len(creates(calls)) != 0 || !strings.Contains(errb.String(), "error: approval: period "+week+" is "+status) {
			t.Errorf("%s apply: err %v creates %d stderr %q", status, err, len(creates(calls)), errb.String())
		}
		// --apply --force: written, warning kept
		s = newLogSrv(t)
		set(s)
		s.writes = true
		errb = captureStderr(t)
		_, calls, err = runCLI(t, s.handler, append(args, "--apply", "--force")...)
		if err != nil || len(creates(calls)) != 1 || !strings.Contains(errb.String(), "warning: approval: period "+week) {
			t.Errorf("%s force: err %v creates %d stderr %q", status, err, len(creates(calls)), errb.String())
		}
	}
	// ready_to_submit and open pass silently
	for _, status := range []string{"ready_to_submit", "open"} {
		s := newLogSrv(t)
		s.periods["2026-10-19"] = fakePeriod(status, "2026-10-19", "2026-10-25", 0, 0, 144000, "")
		s.writes = true
		errb := captureStderr(t)
		_, calls, err := runCLI(t, s.handler, append(args, "--apply")...)
		if err != nil || len(creates(calls)) != 1 || strings.Contains(errb.String(), "approval") {
			t.Errorf("%s: err %v creates %d stderr %q", status, err, len(creates(calls)), errb.String())
		}
	}
	// the period is asked for with the Monday of the entry's week
	s := newLogSrv(t)
	_, calls, _ := runCLI(t, s.handler, args...)
	found := false
	for _, c := range calls {
		if c.Path == "/rest/tempo-timesheets/4/timesheet-approval/current" && strings.Contains(c.RawQuery, "periodStartDate=2026-10-19") {
			found = true
		}
	}
	if !found {
		t.Error("no period query for the Monday")
	}
}

func TestTempoLogUsageErrors(t *testing.T) {
	plan := writePlan(t, `[{"date":"2026-10-20","issue":"ACM-1","hours":1}]`)
	typo := writePlan(t, `[{"date":"2026-10-20","issue":"ACM-1","hours":1,"comemnt":"x"}]`)
	for name, args := range map[string][]string{
		"plan with --issue":  {"--plan", plan, "--issue", "ACM-1"},
		"plan with --hours":  {"--plan", plan, "--hours", "1"},
		"plan with --start":  {"--plan", plan, "--start", "09:00"},
		"missing hours":      {"--issue", "ACM-1", "--date", "2026-10-20"},
		"missing issue":      {"--date", "2026-10-20", "--hours", "1"},
		"missing date":       {"--issue", "ACM-1", "--hours", "1"},
		"typo field":         {"--plan", typo},
		"bad date":           {"--issue", "ACM-1", "--date", "2026-13-20", "--hours", "1"},
		"bad hours":          {"--issue", "ACM-1", "--date", "2026-10-20", "--hours", "lots"},
		"zero hours":         {"--issue", "ACM-1", "--date", "2026-10-20", "--hours", "0"},
		"bad start":          {"--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--start", "25:00"},
		"negative billable":  {"--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--billable", "-1"},
		"stray positional":   {"--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "extra"},
		"empty plan":         {"--plan", writePlan(t, `[]`)},
		"plan without hours": {"--plan", writePlan(t, `[{"date":"2026-10-20","issue":"ACM-1"}]`)},
	} {
		s := newLogSrv(t)
		_, calls, err := runCLI(t, s.handler, append([]string{"tempo", "log"}, args...)...)
		if err == nil || exitCode(err, &bytes.Buffer{}) != 2 {
			t.Errorf("%s: err %v", name, err)
		}
		if len(calls) != 0 {
			t.Errorf("%s: %d requests before the usage error", name, len(calls))
		}
	}
}

func TestTempoLogSkipsAlreadyLogged(t *testing.T) {
	s := newLogSrv(t)
	s.writes = true
	s.worklogs = append(s.worklogs, fakeWorklog(55, "2026-10-20 09:00:00.000", "ACM-1", 7200, "1000000004", "c"))
	args := []string{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "2", "--comment", "c"}
	out, _, err := runCLI(t, s.handler, args...)
	if err != nil || !strings.Contains(out, "skip\t2026-10-20\tACM-1\t2\tskip: already logged as ID 55") {
		t.Errorf("dry run: %v\n%s", err, out)
	}
	out, calls, err := runCLI(t, s.handler, append(args, "--apply")...)
	if err != nil || out != "nothing to log: 1 already logged" || len(creates(calls)) != 0 {
		t.Errorf("apply: %v %q", err, out)
	}
	for _, c := range calls {
		if c.Path == attrPath {
			t.Error("looked up the attribute with nothing to write")
		}
	}
}
