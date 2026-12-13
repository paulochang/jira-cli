package main

// CLI-level tests for `tempo log`. The Tempo fake fails the test on any write
// it was not told to expect (f.writes), so a dry run that leaks a POST, PUT or
// DELETE is caught.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// newLogCloud is a fake for the plan tests: Monday 2026-10-19 to Friday are
// working days, "today" is 2026-10-24, ACM-1 was last booked on 1000000004.
func newLogCloud(t *testing.T) *cloudFake {
	t.Helper()
	pinNow(t, time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC))
	captureStderr(t) // keep warnings out of the test log
	f := newCloud(t)
	for _, d := range []string{"13", "14", "15", "16", "19", "20", "21", "22", "23", "26", "27"} {
		f.schedule = append(f.schedule, fakeDay("2026-10-"+d, "WORKING_DAY", 28800, ""))
	}
	for _, d := range []string{"17", "18", "24", "25"} {
		f.schedule = append(f.schedule, fakeDay("2026-10-"+d, "NON_WORKING_DAY", 0, ""))
	}
	f.worklogs = []map[string]any{f.wl(1, "2026-10-05", "09:00:00", "ACM-1", 3600, "1000000004", "old")}
	return f
}

func captureStderr(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	return &b
}

func (f *cloudFake) creating() []call { return f.tempoCalls("POST", "/worklogs") }

func (f *cloudFake) bodies() []map[string]any {
	var out []map[string]any
	for _, c := range f.creating() {
		out = append(out, c.json(f.t))
	}
	return out
}

func attrs(key, v string) []any {
	return []any{map[string]any{"key": key, "value": v}}
}

func writePlan(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTempoLogDryRunSendsNoWrite(t *testing.T) {
	f := newLogCloud(t) // writes disabled: the fake fails the test on any create
	errb := captureStderr(t)
	out, err := f.run("tempo", "log", "--issue", "acm-1", "--date", "2026-10-20", "--hours", "2", "--comment", "did **x**\nand y")
	if err != nil {
		t.Fatal(err)
	}
	want := "2026-10-20 0→2 (+2) / 8\n" +
		"  ACM-1\t2\t1000000004(last-used)\tdid **x** ⏎ and y"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if errb.String() != "note: account allocation is checked by Tempo at create time\ndry run: add --apply to write\n" {
		t.Errorf("stderr %q", errb.String())
	}
	if len(f.creating()) != 0 {
		t.Error("write sent")
	}
	// existing worklogs of the range get their keys with at most one search
	if n := len(f.jiraPaths("/rest/api/2/search/jql")); n > 1 {
		t.Errorf("%d issue searches", n)
	}
	// plan mode, file and stdin
	p := writePlan(t, `[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"c"}]`)
	if _, err = f.run("tempo", "log", "--plan", p); err != nil || len(f.creating()) != 0 {
		t.Fatalf("plan file: %v", err)
	}
	withStdin(t, `{"entries":[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"c"}],"days":[],"warnings":[]}`)
	if _, err = f.run("tempo", "log", "--plan", "-"); err != nil || len(f.creating()) != 0 {
		t.Fatalf("plan stdin: %v", err)
	}
}

func TestTempoLogApplyBodies(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	out, err := f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1.5", "--comment", "c", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "logged 1 worklog: 100" {
		t.Errorf("out %q", out)
	}
	want := map[string]any{"issueId": 101.0, "authorAccountId": acct1, "startDate": "2026-10-20", "startTime": "09:00:00",
		"timeSpentSeconds": 5400.0, "description": "c", "attributes": attrs("_Contract_", "1000000004")}
	got := f.bodies()
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("body %v\nwant %v", got, want)
	}
	if _, ok := got[0]["billableSeconds"]; ok {
		t.Error("billableSeconds sent without --billable")
	}
	if c := f.creating()[0]; c.RawQuery != "" || c.Header.Get("Content-Type") != "application/json" {
		t.Errorf("create request %q %v", c.RawQuery, c.Header)
	}
	if n := len(f.tempoCalls("GET", "/work-attributes")); n != 1 {
		t.Errorf("%d work attribute lookups", n)
	}

	// --start overrides 09:00; --billable 0 is sent (non-billable); --json summary
	f = newLogCloud(t)
	f.writes = true
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--start", "14:30",
		"--billable", "0", "--account", "ACC-F", "--apply", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"created":[100]}` {
		t.Errorf("json out %q", out)
	}
	b := f.bodies()[0]
	if b["startTime"] != "14:30:00" || b["billableSeconds"] != 0.0 || !reflect.DeepEqual(b["attributes"], attrs("_Contract_", "ACC-F")) {
		t.Errorf("body %v", b)
	}
}

const roundTripPlan = `[
 {"date":"2026-10-20","issue":"ACM-1","hours":3,"comment":"a"},
 {"date":"2026-10-20","issue":"HR-9","hours":"fill","comment":"b","billable":1.5},
 {"date":"2026-10-21","issue":"ACM-1","hours":1.5,"comment":"","start":"10:15"}]`

func TestTempoLogRoundTrip(t *testing.T) {
	f := newLogCloud(t)
	dry, err := f.run("tempo", "log", "--plan", writePlan(t, roundTripPlan), "--json")
	if err != nil || len(f.creating()) != 0 {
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

	f.writes = true
	if _, err = f.run("tempo", "log", "--plan", writePlan(t, roundTripPlan), "--apply"); err != nil {
		t.Fatal(err)
	}
	direct := f.bodies()
	f.creates = 0
	withStdin(t, dry)
	if _, err = f.run("tempo", "log", "--plan", "-", "--apply"); err != nil {
		t.Fatal(err)
	}
	fed := f.bodies()
	if len(direct) != 3 || !reflect.DeepEqual(direct, fed) {
		t.Errorf("direct %v\nfed back %v", direct, fed)
	}
	// the fill entry is on HR-9 (another project than ACM-1)
	if direct[1]["issueId"] != 109.0 || direct[1]["billableSeconds"] != 5400.0 || direct[1]["timeSpentSeconds"] != 18000.0 {
		t.Errorf("fill body %v", direct[1])
	}
}

func TestTempoLogOverRequiredWarns(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	errb := captureStderr(t)
	plan := `[{"date":"2026-10-20","issue":"ACM-1","hours":9,"comment":"a"},
	          {"date":"2026-10-21","issue":"ACM-1","hours":2,"comment":"b"}]`
	if _, err := f.run("tempo", "log", "--plan", writePlan(t, plan), "--apply"); err != nil {
		t.Fatal(err)
	}
	if len(f.creating()) != 2 {
		t.Errorf("creates %d, want 2", len(f.creating()))
	}
	if !strings.Contains(errb.String(), "2026-10-20: 0h logged plus 9h new is over the 8h required") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestTempoLogAccountOrder(t *testing.T) {
	f := newLogCloud(t)
	run := func(issue string, extra ...string) (string, error) {
		args := append([]string{"tempo", "log", "--issue", issue, "--date", "2026-10-20", "--hours", "1", "--comment", "c", "--json"}, extra...)
		return f.run(args...)
	}
	acct := func(out string) string {
		var d struct{ Entries []struct{ Account string } }
		if err := json.Unmarshal([]byte(out), &d); err != nil || len(d.Entries) != 1 {
			t.Fatalf("%v: %s", err, out)
		}
		return d.Entries[0].Account
	}
	out, err := run("ACM-1", "--account", "ACC-F") // flag beats last-used and the issue's own
	if err != nil || acct(out) != "ACC-F" || !strings.Contains(out, `"source":"flag"`) {
		t.Errorf("flag: %v %s", err, out)
	}
	if n := len(f.tempoCalls("POST", "/worklogs/search")); n != 2 { // the plan's range plus ONE lookback
		t.Errorf("%d searches", n)
	}
	out, err = run("ACM-1") // last-used beats the issue's own (ACC-D)
	if err != nil || acct(out) != "1000000004" || !strings.Contains(out, `"source":"last-used"`) {
		t.Errorf("last-used: %v %s", err, out)
	}
	out, err = run("HR-9") // no history: the issue's own
	if err != nil || acct(out) != "ACC-D" || !strings.Contains(out, `"source":"issue default"`) {
		t.Errorf("own: %v %s", err, out)
	}
	is := f.issues["HR-9"]
	is.acct = ""
	f.issues["HR-9"] = is
	out, err = run("HR-9")
	if err != nil || acct(out) != "" || !strings.Contains(out, `"source":"none"`) ||
		!strings.Contains(out, `"warnings":["HR-9: no account, sent without one; Tempo may reject it at --apply"]`) {
		t.Errorf("none: %v %s", err, out)
	}
	// an account that isn't offered for the issue is a warning, not an error
	out, err = run("ACM-1", "--account", "NOPE")
	if err != nil || !strings.Contains(out, "account NOPE is not in the issue's account list") {
		t.Errorf("unlisted: %v %s", err, out)
	}
}

func TestTempoLogUsesTheCanonicalKey(t *testing.T) {
	f := newLogCloud(t)
	f.alias = map[string]string{"ACM-OLD": "ACM-1"} // a moved issue: Jira answers with its current key
	out, err := f.run("tempo", "log", "--issue", "acm-old", "--date", "2026-10-20", "--hours", "1", "--comment", "c")
	if err != nil || !strings.Contains(out, "  ACM-1\t1\t1000000004(last-used)") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestTempoLogMidBatchFailure(t *testing.T) {
	plan := `[{"date":"2026-10-20","issue":"ACM-1","hours":2,"comment":"a"},
	          {"date":"2026-10-21","issue":"ACM-1","hours":2,"comment":"b"},
	          {"date":"2026-10-22","issue":"ACM-1","hours":2,"comment":"c"}]`
	f := newLogCloud(t)
	f.writes, f.failOn = true, 2
	out, err := f.run("tempo", "log", "--plan", writePlan(t, plan), "--apply")
	if err == nil || exitCode(err, &bytes.Buffer{}) != 1 {
		t.Fatalf("err %v", err)
	}
	if out != "logged 1 of 3 worklogs: 100" {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(err.Error(), "2026-10-21 ACM-1") || !strings.Contains(err.Error(), "account not allowed") {
		t.Errorf("err %v", err)
	}
	if n := len(f.creating()); n != 2 {
		t.Errorf("%d creates, want to stop after the failing second", n)
	}

	f = newLogCloud(t)
	f.writes, f.failOn = true, 2
	out, err = f.run("tempo", "log", "--plan", writePlan(t, plan), "--apply", "--json")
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
	for _, status := range []string{"APPROVED", "IN_REVIEW", "SOMETHING_NEW"} {
		// dry run: a warning, exit 0
		f := newLogCloud(t)
		f.status["2026-10-19"] = status
		errb := captureStderr(t)
		if _, err := f.run(args...); err != nil {
			t.Fatalf("%s dry run: %v", status, err)
		}
		if !strings.Contains(errb.String(), "warning: approval: period "+week+" is "+status) {
			t.Errorf("%s: stderr %q", status, errb.String())
		}
		// --apply: an error, nothing written
		f = newLogCloud(t)
		f.status["2026-10-19"] = status
		f.writes = true
		errb = captureStderr(t)
		_, err := f.run(append(args, "--apply")...)
		if err == nil || len(f.creating()) != 0 || !strings.Contains(errb.String(), "error: approval: period "+week+" is "+status+", pass --force") {
			t.Errorf("%s apply: err %v creates %d stderr %q", status, err, len(f.creating()), errb.String())
		}
		// --apply --force: written, warning kept
		f = newLogCloud(t)
		f.status["2026-10-19"] = status
		f.writes = true
		errb = captureStderr(t)
		_, err = f.run(append(args, "--apply", "--force")...)
		if err != nil || len(f.creating()) != 1 || !strings.Contains(errb.String(), "warning: approval: period "+week) {
			t.Errorf("%s force: err %v creates %d stderr %q", status, err, len(f.creating()), errb.String())
		}
	}
	// OPEN passes silently
	f := newLogCloud(t)
	f.writes = true
	errb := captureStderr(t)
	if _, err := f.run(append(args, "--apply")...); err != nil || len(f.creating()) != 1 || strings.Contains(errb.String(), "approval") {
		t.Errorf("OPEN: err %v creates %d stderr %q", err, len(f.creating()), errb.String())
	}
	// the period is found from the entry's own date, then asked for with its exact bounds
	if p := f.tempoCalls("GET", "/periods"); len(p) != 1 || p[0].RawQuery != "from=2026-10-20&to=2026-10-20" {
		t.Errorf("periods %v", p)
	}
	if a := f.tempoCalls("GET", "/timesheet-approvals/user/"+acct1); len(a) != 1 || a[0].RawQuery != "from=2026-10-19&to=2026-10-25" {
		t.Errorf("approvals %v", a)
	}
}

func TestTempoLogOneApprovalLookupPerPeriod(t *testing.T) {
	f := newLogCloud(t)
	plan := `[{"date":"2026-10-19","issue":"ACM-1","hours":1,"comment":"a"},
	          {"date":"2026-10-21","issue":"ACM-1","hours":1,"comment":"b"},
	          {"date":"2026-10-26","issue":"ACM-1","hours":1,"comment":"c"}]`
	if _, err := f.run("tempo", "log", "--plan", writePlan(t, plan)); err != nil {
		t.Fatal(err)
	}
	if n := len(f.tempoCalls("GET", "/periods")); n != 2 {
		t.Errorf("%d period lookups for 2 weeks", n)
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
		f := newLogCloud(t)
		_, err := f.run(append([]string{"tempo", "log"}, args...)...)
		if err == nil || exitCode(err, &bytes.Buffer{}) != 2 {
			t.Errorf("%s: err %v", name, err)
		}
		if n := len(f.jiraCalls) + len(f.tempoLog); n != 0 {
			t.Errorf("%s: %d requests before the usage error", name, n)
		}
	}
}

func TestTempoLogUnknownIssueWritesNothing(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	_, err := f.run("tempo", "log", "--issue", "NOPE-1", "--date", "2026-10-20", "--hours", "1", "--apply")
	if err == nil || !strings.Contains(err.Error(), "NOPE-1") || len(f.creating()) != 0 {
		t.Errorf("err %v creates %d", err, len(f.creating()))
	}
}

func TestTempoLogNonWorkingDayAndHoliday(t *testing.T) {
	for _, typ := range []string{"HOLIDAY", "HOLIDAY_AND_NON_WORKING_DAY", "NON_WORKING_DAY"} {
		f := newLogCloud(t)
		f.schedule = append(f.schedule, fakeDay("2026-10-28", typ, 0, "X"))
		f.writes = true
		errb := captureStderr(t)
		args := []string{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-28", "--hours", "1", "--comment", "c", "--apply"}
		if _, err := f.run(args...); err != nil || len(f.creating()) != 1 {
			t.Errorf("%s: err %v creates %d", typ, err, len(f.creating()))
		}
		if !strings.Contains(errb.String(), "2026-10-28: non-working day (") || !strings.Contains(errb.String(), "), no hours are required") {
			t.Errorf("%s: stderr %q", typ, errb.String())
		}
		// fill has no required hours to take: an error, and nothing is written
		_, err := f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-28", "--hours", "fill", "--comment", "d", "--apply")
		if err == nil || !strings.Contains(errb.String(), "no required hours") {
			t.Errorf("%s fill: err %v stderr %q", typ, err, errb.String())
		}
		// the fake's request log is reset on every run, so this counts the fill run only
		if len(f.creating()) != 0 {
			t.Errorf("%s fill: creates %d, want 0", typ, len(f.creating()))
		}
	}
}

func TestTempoLogSkipsAlreadyLogged(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	f.worklogs = append(f.worklogs, f.wl(55, "2026-10-20", "09:00:00", "ACM-1", 7200, "1000000004", "c"))
	args := []string{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "2", "--comment", "c"}
	errd := captureStderr(t)
	out, err := f.run(args...)
	if err != nil || !strings.Contains(out, "skip\t2026-10-20\tACM-1\t2\tskip: already logged as ID 55") {
		t.Errorf("dry run: %v\n%s", err, out)
	}
	if !strings.HasSuffix(errd.String(), "nothing to do: 1 already logged\n") || strings.Contains(errd.String(), "dry run:") {
		t.Errorf("dry run stderr %q", errd.String())
	}
	errb := captureStderr(t)
	out, err = f.run(append(args, "--apply")...)
	if err != nil || out != "" || errb.String() != "nothing to do: 1 already logged\n" || len(f.creating()) != 0 {
		t.Errorf("apply: %v %q %q", err, out, errb.String())
	}
	// a fill is skipped too when its issue and comment exist, before it is resolved
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "fill", "--comment", "c")
	if err != nil || !strings.Contains(out, fillSkipNote) {
		t.Errorf("fill: %v\n%s", err, out)
	}
}

func TestTempoLogDuplicateMatchesByIssueIDWhenJiraHidesTheKey(t *testing.T) {
	f := newLogCloud(t)
	f.writes = true
	f.hidden = map[int]bool{101: true} // the search no longer returns ACM-1
	f.worklogs = append(f.worklogs, f.wl(55, "2026-10-20", "09:00:00", "ACM-1", 7200, "1000000004", "c"))
	args := []string{"tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "2", "--comment", "c", "--apply"}
	out, err := f.run(args...)
	if err != nil || out != "" || len(f.creating()) != 0 {
		t.Errorf("%v %q creates %d", err, out, len(f.creating()))
	}
}

func TestTempoLogClosedAccounts(t *testing.T) {
	// --account naming a closed account is sent, with a warning
	f := newLogCloud(t)
	f.writes = true
	out, err := f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--account", "OLD", "--apply", "--json")
	if err != nil || len(f.creating()) != 1 || !strings.Contains(out, `"created":[`) {
		t.Errorf("err %v creates %d out %s", err, len(f.creating()), out)
	}
	if got := f.bodies()[0]["attributes"]; !reflect.DeepEqual(got, attrs(attrKey, "OLD")) {
		t.Errorf("attributes %v", got)
	}
	f = newLogCloud(t)
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--account", "OLD", "--json")
	if err != nil || !strings.Contains(out, "account OLD is CLOSED, not OPEN; Tempo may reject it at --apply") ||
		!strings.Contains(out, "account OLD is not in the issue's account list") {
		t.Errorf("err %v out %s", err, out)
	}
	// the issue's own account is closed: never the default, the worklog goes without one
	f = newLogCloud(t)
	f.writes = true
	f.worklogs = nil
	f.issues["ACM-1"] = fakeIssue{101, "10015", "OLD"} // own account OLD is closed (linked, id 4)
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--comment", "c", "--json")
	if err != nil || !strings.Contains(out, "ACM-1: no account, sent without one; Tempo may reject it at --apply") {
		t.Errorf("err %v out %s", err, out)
	}
	// the dry run's --json fed back through --plan - sends the same request: no account attribute
	withStdin(t, out)
	if _, err = f.run("tempo", "log", "--plan", "-", "--apply"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-21", "--hours", "1", "--comment", "c", "--apply"); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.tempoCalls("POST", "/worklogs") {
		if _, ok := c.json(t)["attributes"]; ok {
			t.Errorf("attribute sent for a worklog without account: %s", c.Body)
		}
	}
	// a last-used account that has been closed since is skipped
	f = newLogCloud(t)
	f.worklogs = []map[string]any{f.wl(1, "2026-10-05", "09:00:00", "ACM-1", 3600, "OLD", "old")}
	out, err = f.run("tempo", "log", "--issue", "ACM-1", "--date", "2026-10-20", "--hours", "1", "--json")
	if err != nil || !strings.Contains(out, `"account":"ACC-D"`) || !strings.Contains(out, `"source":"issue default"`) {
		t.Errorf("err %v out %s", err, out)
	}
}
