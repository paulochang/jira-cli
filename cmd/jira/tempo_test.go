package main

// CLI-level tests for the tempo read commands. The fake server speaks the
// shapes pinned by the sanitized captures of the live server (see
// internal/client/tempo_test.go); the builders below emit exactly those shapes,
// and TestFakeWorklogMatchesDecoder keeps them from drifting from the decoder.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

// fakeWorklog is a worklog in Tempo's read shape. issue is "KEY" and its id,
// summary and project come from KEY, so equal keys give equal issues.
func fakeWorklog(id int, started, issue string, secs int, account, comment string) map[string]any {
	issueID := 2447000 + len(issue)*7
	m := map[string]any{
		"billableSeconds":  secs,
		"timeSpent":        "x",
		"comment":          comment,
		"location":         map[string]any{"name": "Utopia", "id": 3},
		"timeSpentSeconds": secs,
		"tempoWorklogId":   id,
		"issue": map[string]any{
			"versions": []any{}, "key": issue, "id": issueID, "issueStatus": "Open",
			"summary": "Summary of " + issue, "projectId": 10999, "projectKey": strings.SplitN(issue, "-", 2)[0],
			"parentIssue": map[string]any{"summary": "Parent", "issueType": "Task"},
		},
		"originId":     id,
		"worker":       "alice.example",
		"updater":      "alice.example",
		"started":      started,
		"originTaskId": issueID,
		"dateCreated":  "2026-10-01 05:43:49.000",
		"dateUpdated":  "2026-10-01 05:43:49.000",
		"attributes":   map[string]any{},
	}
	if account != "" {
		m["attributes"] = map[string]any{"_Contract_": map[string]any{
			"workAttributeId": 1, "value": account, "type": "ACCOUNT", "key": "_Contract_", "name": "Contract"}}
	}
	return m
}

func fakeDay(date, typ string, required int, holiday string) map[string]any {
	m := map[string]any{"date": date, "requiredSeconds": required, "type": typ}
	if holiday != "" {
		m["holiday"] = map[string]any{"name": holiday, "description": "", "durationSeconds": 86400}
	}
	return m
}

func fakePeriod(status, from, to string, worked, submitted, required int, reviewer string) map[string]any {
	m := map[string]any{
		"user":   map[string]any{"name": "alice.example", "key": "alice.example", "displayName": "Alice Example"},
		"status": status, "workedSeconds": worked, "submittedSeconds": submitted, "requiredSeconds": required,
		"requiredSecondsRelativeToday": required,
		"period":                       map[string]any{"periodView": "WEEK", "dateFrom": from, "dateTo": to},
		"smartDateString":              "Period",
	}
	if reviewer != "" {
		m["action"] = map[string]any{"name": "approve", "comment": "",
			"reviewer": map[string]any{"name": reviewer, "key": "JIRAUSER10001", "displayName": "J Reviewer"}}
	}
	return m
}

type tempoFake struct {
	tz        string
	key       string // the current user's key
	worklogs  []map[string]any
	schedule  []map[string]any
	periods   map[string]map[string]any // by periodStartDate ("" = current)
	acctField string                    // the issue's Account field value key, "" for none
	projAccts []map[string]any
}

func (f tempoFake) handler(c call, w http.ResponseWriter) {
	enc := json.NewEncoder(w)
	switch {
	case c.Path == "/rest/api/2/myself":
		enc.Encode(map[string]any{"name": "alice.example", "key": f.key, "timeZone": f.tz})
	case c.Path == "/rest/api/2/user":
		enc.Encode(map[string]any{"name": "jdoe", "key": "JIRAUSER42"})
	case c.Path == "/rest/tempo-timesheets/4/worklogs/search":
		enc.Encode(orEmpty(f.worklogs))
	case c.Path == "/rest/tempo-core/1/user/schedule":
		enc.Encode(map[string]any{"numberOfWorkingDays": 0, "requiredSeconds": 0, "days": f.schedule})
	case c.Path == "/rest/tempo-timesheets/4/timesheet-approval/current":
		for _, kv := range strings.Split(c.RawQuery, "&") {
			if d, ok := strings.CutPrefix(kv, "periodStartDate="); ok {
				enc.Encode(f.periods[d])
				return
			}
		}
		enc.Encode(f.periods[""])
	case c.Path == "/rest/api/2/field":
		enc.Encode([]any{map[string]any{"id": "customfield_10801", "name": "Account",
			"schema": map[string]any{"custom": "com.tempoplugin.tempo-accounts:accounts.customfield"}}})
	case strings.HasPrefix(c.Path, "/rest/api/2/issue/"):
		fields := map[string]any{"project": map[string]any{"id": "10200", "key": "HR"}}
		if f.acctField != "" {
			fields["customfield_10801"] = map[string]any{"key": f.acctField, "name": "Name of " + f.acctField}
		}
		enc.Encode(map[string]any{"id": "1", "key": strings.TrimPrefix(c.Path, "/rest/api/2/issue/"), "fields": fields})
	case c.Path == "/rest/tempo-accounts/1/account/project/10200":
		enc.Encode(f.projAccts)
	default:
		w.WriteHeader(404)
	}
}

func orEmpty(l []map[string]any) []map[string]any {
	if l == nil {
		return []map[string]any{}
	}
	return l
}

func searches(calls []call) []call {
	var out []call
	for _, c := range calls {
		if c.Path == "/rest/tempo-timesheets/4/worklogs/search" {
			out = append(out, c)
		}
	}
	return out
}

func TestFakeWorklogMatchesDecoder(t *testing.T) {
	b, err := json.Marshal(fakeWorklog(77, "2026-10-01 09:30:00.000", "ACM-10003", 5400, "1000000004", "a\nb"))
	if err != nil {
		t.Fatal(err)
	}
	var got client.Worklog
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := client.Worklog{ID: 77, Started: "2026-10-01 09:30:00.000", Seconds: 5400, BillableSeconds: 5400,
		Comment: "a\nb", Worker: "alice.example", Account: "1000000004"}
	want.Issue.Key, want.Issue.Summary = "ACM-10003", "Summary of ACM-10003"
	// Compare the exported fields (the unexported write-shape ones can't be named here).
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Errorf("decoded %s\nwant    %s", gb, wb)
	}
	// Without an account the attribute is absent, as on the live server.
	b, _ = json.Marshal(fakeWorklog(78, "2026-10-01 09:30:00.000", "ACM-1", 3600, "", ""))
	if strings.Contains(string(b), "_Contract_") {
		t.Errorf("account-less worklog has _Contract_: %s", b)
	}
}

func TestTempoListTable(t *testing.T) {
	long := strings.Repeat("é", 81)
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example", worklogs: []map[string]any{
		fakeWorklog(1, "2026-10-01 09:00:00.000", "ACM-1", 28800, "1000000004", "crlf one\r\ntwo"),
		fakeWorklog(2, "2026-10-02 09:00:00.000", "ACM-2", 5400, "1000000004", "lf one\ntwo"),
		fakeWorklog(3, "2026-10-03 09:00:00.000", "ACM-3", 900, "", "tab\there **ACM-3** bold"),
		fakeWorklog(4, "2026-10-04 09:00:00.000", "ACM-4", 3600, "X", long),
		fakeWorklog(5, "2026-10-05 09:00:00.000", "ACM-5", 3600, "X", strings.Repeat("é", 80)),
	}}
	out, _, err := runCLI(t, f.handler, "tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"ID\tDATE\tISSUE\tHOURS\tACCOUNT\tCOMMENT",
		"1\t2026-10-01\tACM-1\t8\t1000000004\tcrlf one ⏎ two",
		"2\t2026-10-02\tACM-2\t1.5\t1000000004\tlf one ⏎ two",
		"3\t2026-10-03\tACM-3\t0.25\t\ttab here **ACM-3** bold",
		"4\t2026-10-04\tACM-4\t1\tX\t" + strings.Repeat("é", 80) + "...",
		"5\t2026-10-05\tACM-5\t1\tX\t" + strings.Repeat("é", 80),
	}, "\n")
	if out != want {
		t.Errorf("table:\n%s\nwant:\n%s", out, want)
	}
}

func TestTempoCommentHelpers(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"a\r\nb\rc\nd", "a ⏎ b ⏎ c ⏎ d"},
		{"x\ty", "x y"},
		{"**ACM-1** done", "**ACM-1** done"},
	} {
		if got := commentCell(tc.in); got != tc.want {
			t.Errorf("commentCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := truncRunes("日本語日本語", 3); got != "日本語..." {
		t.Errorf("truncRunes = %q", got)
	}
	if got := truncRunes("日本語", 3); got != "日本語" {
		t.Errorf("truncRunes exact = %q", got)
	}
	if hoursText(28800) != "8" || hoursText(5400) != "1.5" || hoursText(900) != "0.25" || hoursText(-3600) != "-1" {
		t.Error("hoursText")
	}
	if dayOf("2026-10-01 09:00:00.000") != "2026-10-01" || minuteOf("2026-10-01 09:00:00.000") != "2026-10-01 09:00" ||
		dayOf("2026") != "2026" {
		t.Error("dayOf/minuteOf")
	}
}

func TestTempoListJSON(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example", worklogs: []map[string]any{
		fakeWorklog(1, "2026-10-01 09:00:00.000", "ACM-1", 7200, "1000000004", "**ACM-1** a\r\nb\nc"),
		fakeWorklog(2, "2026-10-02 10:15:00.000", "ACM-2", 3600, "", ""),
	}}
	out, _, err := runCLI(t, f.handler, "tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := []map[string]any{
		{"id": 1.0, "started": "2026-10-01 09:00", "issue": "ACM-1", "summary": "Summary of ACM-1", "hours": 2.0,
			"account": "1000000004", "comment": "**ACM-1** a\nb\nc"}, // ** and LF kept, CRLF normalised
		{"id": 2.0, "started": "2026-10-02 10:15", "issue": "ACM-2", "summary": "Summary of ACM-2", "hours": 1.0}, // empty comment and account dropped
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("json:\n%v\nwant:\n%v", got, want)
	}
}

func TestTempoListEmpty(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example"}
	out, _, err := runCLI(t, f.handler, "tempo", "list", "--json")
	if err != nil || out != "[]" {
		t.Errorf("--json: %q %v", out, err)
	}
	out, _, err = runCLI(t, f.handler, "tempo", "list")
	if err != nil || out != "ID\tDATE\tISSUE\tHOURS\tACCOUNT\tCOMMENT" {
		t.Errorf("table: %q %v", out, err)
	}
}

func TestTempoListIssueFilterRepeats(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "K1"}
	_, calls, err := runCLI(t, f.handler, "tempo", "list", "--issue", "ACM-10003", "--issue", "HR-10001",
		"--from", "2026-10-01", "--to", "2026-10-07")
	if err != nil {
		t.Fatal(err)
	}
	s := searches(calls)
	if len(s) != 1 {
		t.Fatalf("%d searches", len(s))
	}
	want := map[string]any{"from": "2026-10-01", "to": "2026-10-07", "worker": []any{"K1"},
		"taskKey": []any{"ACM-10003", "HR-10001"}}
	if got := s[0].json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body %v want %v", got, want)
	}
}

func TestTempoDay(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example",
		schedule: []map[string]any{
			fakeDay("2026-12-21", "WORKING_DAY", 28800, ""),
			fakeDay("2026-12-22", "WORKING_DAY", 28800, ""),
			fakeDay("2026-12-23", "WORKING_DAY", 28800, ""),
			fakeDay("2026-12-24", "HOLIDAY", 0, "Company Christmas Eve"),
			fakeDay("2026-12-25", "HOLIDAY", 0, "1. Weihnachtstag"),
			fakeDay("2026-12-26", "HOLIDAY_AND_NON_WORKING_DAY", 0, "2. Weihnachtstag"),
			fakeDay("2026-12-27", "NON_WORKING_DAY", 0, ""),
		},
		worklogs: []map[string]any{
			fakeWorklog(1, "2026-12-21 09:00:00.000", "ACM-1", 28800, "A", "x"),
			fakeWorklog(2, "2026-12-22 09:00:00.000", "ACM-1", 21600, "A", "x"),
			fakeWorklog(3, "2026-12-22 15:00:00.000", "HR-1", 10800, "A", "y"), // 9h in total: overbooked
			fakeWorklog(4, "2026-12-23 09:00:00.000", "ACM-1", 9000, "A", "x"),
			fakeWorklog(5, "2026-12-27 09:00:00.000", "ACM-1", 3600, "A", "x"), // booked on a day off
		}}
	out, calls, err := runCLI(t, f.handler, "tempo", "day", "--from", "2026-12-21", "--to", "2026-12-27")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"DATE\tTYPE\tREQUIRED\tLOGGED\tREMAINING",
		"2026-12-21\tWORKING_DAY\t8\t8\t0",
		"2026-12-22\tWORKING_DAY\t8\t9\t-1",
		"2026-12-23\tWORKING_DAY\t8\t2.5\t5.5",
		"2026-12-24\tCompany Christmas Eve\t0\t0\t0",
		"2026-12-25\t1. Weihnachtstag\t0\t0\t0",
		"2026-12-26\t2. Weihnachtstag\t0\t0\t0",
		"2026-12-27\tNON_WORKING_DAY\t0\t1\t-1",
	}, "\n")
	if out != want {
		t.Errorf("table:\n%s\nwant:\n%s", out, want)
	}
	if len(searches(calls)) != 1 {
		t.Errorf("%d searches", len(searches(calls)))
	}
	for _, c := range calls {
		if c.Path == "/rest/tempo-core/1/user/schedule" && c.RawQuery != "from=2026-12-21&to=2026-12-27&user=alice.example" {
			t.Errorf("schedule query %q", c.RawQuery)
		}
	}

	out, _, err = runCLI(t, f.handler, "tempo", "day", "--from", "2026-12-21", "--to", "2026-12-27", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var days []map[string]any
	if err := json.Unmarshal([]byte(out), &days); err != nil || len(days) != 7 {
		t.Fatalf("json: %v %s", err, out)
	}
	if want := (map[string]any{"date": "2026-12-22", "type": "WORKING_DAY", "required": 8.0, "logged": 9.0, "remaining": -1.0}); !reflect.DeepEqual(days[1], want) {
		t.Errorf("overbooked day: %v", days[1])
	}
	if want := (map[string]any{"date": "2026-12-24", "type": "Company Christmas Eve", "required": 0.0, "logged": 0.0, "remaining": 0.0}); !reflect.DeepEqual(days[3], want) {
		t.Errorf("holiday: %v (zeros must survive prune)", days[3])
	}
}

func TestTempoDefaultWeekUsesProfileZone(t *testing.T) {
	oldNow, oldLocal := now, time.Local
	t.Cleanup(func() { now, time.Local = oldNow, oldLocal })
	// Monday 00:30 in Madrid, still Sunday 23:30 in UTC. The developer machine
	// may itself be in Madrid, so pin the machine zone to UTC: a bug that used
	// time.Local would then show up as the previous week.
	now = func() time.Time { return time.Date(2026, 10, 25, 23, 30, 0, 0, time.UTC) }
	time.Local = time.UTC
	for _, tc := range []struct{ tz, from, to string }{
		{"Europe/Madrid", "2026-10-26", "2026-11-01"},
		{"America/Los_Angeles", "2026-10-19", "2026-10-25"}, // 16:30 on Sunday
	} {
		f := tempoFake{tz: tc.tz, key: "alice.example"}
		_, calls, err := runCLI(t, f.handler, "tempo", "list")
		if err != nil {
			t.Fatal(err)
		}
		b := searches(calls)[0].json(t)
		if b["from"] != tc.from || b["to"] != tc.to {
			t.Errorf("%s: range %v..%v, want %s..%s", tc.tz, b["from"], b["to"], tc.from, tc.to)
		}
	}
}

func TestWeekOf(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Madrid")
	for _, tc := range []struct {
		day, from, to string
	}{
		{"2026-10-26", "2026-10-26", "2026-11-01"}, // Monday
		{"2026-10-29", "2026-10-26", "2026-11-01"},
		{"2026-11-01", "2026-10-26", "2026-11-01"}, // Sunday
		{"2026-01-01", "2025-12-29", "2026-01-04"}, // across a year
	} {
		d, _ := time.ParseInLocation("2006-01-02", tc.day, loc)
		if f, to := weekOf(d.Add(13 * time.Hour)); f != tc.from || to != tc.to {
			t.Errorf("%s: %s..%s", tc.day, f, to)
		}
	}
}

func TestTempoUnknownTimeZoneWarns(t *testing.T) {
	var b bytes.Buffer
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	f := tempoFake{tz: "Mars/Olympus_Mons", key: "alice.example"}
	if _, _, err := runCLI(t, f.handler, "tempo", "list", "--from", "2026-10-01", "--to", "2026-10-02"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "warning: using local time zone") {
		t.Errorf("stderr = %q", b.String())
	}
}

func TestTempoUserFlagResolvesKey(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example"}
	_, calls, err := runCLI(t, f.handler, "tempo", "list", "--user", "jdoe", "--from", "2026-10-01", "--to", "2026-10-02")
	if err != nil {
		t.Fatal(err)
	}
	var sawUser bool
	for _, c := range calls {
		if c.Method == "GET" && c.Path == "/rest/api/2/user" {
			sawUser = c.RawQuery == "username=jdoe"
		}
	}
	if !sawUser {
		t.Errorf("no GET /rest/api/2/user?username=jdoe in %+v", calls)
	}
	if w := searches(calls)[0].json(t)["worker"]; !reflect.DeepEqual(w, []any{"JIRAUSER42"}) {
		t.Errorf("worker = %v", w)
	}
}

func TestTempoRangeErrorsAreUsageErrors(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example"}
	for _, args := range [][]string{
		{"tempo", "list", "--from", "2026-10-08", "--to", "2026-10-01"},
		{"tempo", "day", "--from", "2026-10-08", "--to", "2026-10-01"},
		{"tempo", "list", "--from", "2026-13-01"},
		{"tempo", "list", "--to", "yesterday"},
		{"tempo", "list", "extra"},
		{"tempo", "period", "--date", "nope"},
		{"tempo", "accounts"},
		{"tempo", "bogus"},
		{"tempo"},
		{"tempo", "log"},
		{"tempo", "edit"},
		{"tempo", "delete"},
	} {
		_, calls, err := runCLI(t, f.handler, args...)
		var b bytes.Buffer
		if code := exitCode(err, &b); code != 2 {
			t.Errorf("%v: exit %d (%v)", args, code, err)
		}
		if len(calls) != 0 {
			t.Errorf("%v: sent %d requests", args, len(calls))
		}
	}
	_, _, err := runCLI(t, f.handler, "tempo", "log")
	if err == nil || err.Error() != "tempo log: not implemented yet" {
		t.Errorf("log: %v", err)
	}
}

func TestTempoPeriod(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example", periods: map[string]map[string]any{
		"":           fakePeriod("ready_to_submit", "2026-09-28", "2026-10-04", 108000, 0, 144000, ""),
		"2026-09-24": fakePeriod("approved", "2026-09-21", "2026-09-27", 144000, 144000, 144000, "jreviewer"),
	}}
	out, _, err := runCLI(t, f.handler, "tempo", "period")
	if err != nil {
		t.Fatal(err)
	}
	if want := "period: 2026-09-28..2026-10-04\nstatus: ready_to_submit\nworked: 30\nsubmitted: 0\nrequired: 40"; out != want {
		t.Errorf("current:\n%s\nwant:\n%s", out, want)
	}
	out, calls, err := runCLI(t, f.handler, "tempo", "period", "--date", "2026-09-24")
	if err != nil {
		t.Fatal(err)
	}
	if want := "period: 2026-09-21..2026-09-27\nstatus: approved\nworked: 40\nsubmitted: 40\nrequired: 40\nreviewer: jreviewer"; out != want {
		t.Errorf("past:\n%s\nwant:\n%s", out, want)
	}
	if last := calls[len(calls)-1]; last.RawQuery != "periodStartDate=2026-09-24&userKey=alice.example" {
		t.Errorf("query %q", last.RawQuery)
	}

	out, _, err = runCLI(t, f.handler, "tempo", "period", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal([]byte(out), &got)
	if want := map[string]any{"period": "2026-09-28..2026-10-04", "status": "ready_to_submit", "worked": 30.0, "submitted": 0.0, "required": 40.0}; !reflect.DeepEqual(got, want) {
		t.Errorf("json %v want %v", got, want)
	}

	out, _, err = runCLI(t, f.handler, "tempo", "period", "--raw")
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	json.Unmarshal([]byte(out), &got)
	b, _ := json.Marshal(f.periods[""])
	var want map[string]any
	json.Unmarshal(b, &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("raw %v want %v", got, want)
	}
}

func TestTempoAccountsLastFromOneSearch(t *testing.T) {
	f := tempoFake{tz: "Europe/Zurich", key: "alice.example", acctField: "A1",
		projAccts: []map[string]any{
			{"id": 2, "key": "B2", "name": "Beta", "status": "OPEN", "global": false},
			{"id": 1, "key": "A1", "name": "Alpha", "status": "OPEN", "global": false},
			{"id": 3, "key": "C3", "name": "Gone", "status": "CLOSED", "global": false},
		},
		worklogs: []map[string]any{ // unsorted on purpose; the client sorts
			fakeWorklog(3, "2026-09-02 09:00:00.000", "OTHER-1", 3600, "Z9", "x"),
			fakeWorklog(2, "2026-09-01 09:00:00.000", "HR-10001", 3600, "B2", "newest on HR"),
			fakeWorklog(1, "2026-08-01 09:00:00.000", "HR-10001", 3600, "A1", "older"),
		}}
	out, calls, err := runCLI(t, f.handler, "tempo", "accounts", "HR-10001")
	if err != nil {
		t.Fatal(err)
	}
	want := "KEY\tNAME\tDEFAULT\tLAST\nA1\tAlpha\tyes\t\nB2\tBeta\t\tyes"
	if out != want {
		t.Errorf("table:\n%q\nwant:\n%q", out, want)
	}
	s := searches(calls)
	if len(s) != 1 {
		t.Fatalf("%d searches, want exactly 1", len(s))
	}
	if b := s[0].json(t); b["taskKey"] != nil || !reflect.DeepEqual(b["worker"], []any{"alice.example"}) {
		t.Errorf("search body %v", b)
	}

	out, _, err = runCLI(t, f.handler, "tempo", "accounts", "HR-10001", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var js []map[string]any
	json.Unmarshal([]byte(out), &js)
	if want := []map[string]any{{"key": "A1", "name": "Alpha", "selected": true}, {"key": "B2", "name": "Beta", "last": true}}; !reflect.DeepEqual(js, want) {
		t.Errorf("json: %s", out)
	}
}
