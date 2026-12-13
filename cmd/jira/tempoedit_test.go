package main

// CLI-level tests for `tempo edit` and `tempo delete`. The Tempo fake fails the
// test on any PUT or DELETE unless the test sets f.allow.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func newEditCloud(t *testing.T) *cloudFake {
	f := newLogCloud(t)
	f.worklogs = []map[string]any{
		f.wl(11, "2026-10-20", "09:00:00", "ACM-1", 7200, "1000000004", "first\nline"),
		f.wl(12, "2026-10-20", "13:00:00", "ACM-2", 14400, "1000000004", "other"),
		f.wl(13, "2026-10-21", "09:00:00", "ACM-1", 3600, "1000000004", "short"),
		f.wl(14, "2026-10-12", "09:00:00", "ACM-1", 3600, "1000000004", "approved"),
	}
	f.worklogs[2]["author"] = map[string]any{"accountId": acct2}
	f.worklogs[3]["billableSeconds"] = 1800
	f.status["2026-10-12"] = "APPROVED"
	return f
}

func (f *cloudFake) writesSent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.puts) + len(f.dels) + f.creates
}

// baseBody is the update body of worklog 11 as the fixture decodes it.
func baseBody() map[string]any {
	return map[string]any{"authorAccountId": acct1, "startDate": "2026-10-20", "startTime": "09:00:00",
		"timeSpentSeconds": 7200.0, "billableSeconds": 7200.0, "description": "first\nline", "attributes": attrs("_Contract_", "1000000004")}
}

func TestTempoEditDryRunSendsNoWrite(t *testing.T) {
	f := newEditCloud(t)
	out, err := f.run("tempo", "edit", "11", "--hours", "1")
	if err != nil {
		t.Fatal(err)
	}
	want := "before:\n  id: 11\n  date: 2026-10-20\n  start: 09:00\n  issue: ACM-1\n  hours: 2\n  billable: 2\n  account: 1000000004\n  comment: first ⏎ line\n" +
		"after:\n  id: 11\n  date: 2026-10-20\n  start: 09:00\n  issue: ACM-1\n  hours: 1\n  billable: 1\n  account: 1000000004\n  comment: first ⏎ line"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if f.writesSent() != 0 {
		t.Error("writes sent")
	}
	// lowering the hours needs neither the schedule nor a worklog search
	for _, c := range f.tempoLog {
		if strings.HasPrefix(strings.TrimPrefix(c.Path, "/4"), "/user-schedule") || strings.HasSuffix(c.Path, "/worklogs/search") {
			t.Errorf("unexpected %s", c.Path)
		}
	}
	out, err = f.run("tempo", "edit", "11", "--comment", "x", "--json")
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
		{"comment", []string{"--comment", "new"}, "description", "new", nil},
		{"empty comment", []string{"--comment", ""}, "description", "", nil},
		{"account", []string{"--account", "ACC-F"}, "attributes", attrs("_Contract_", "ACC-F"), nil},
		{"hours down", []string{"--hours", "1.5"}, "timeSpentSeconds", 5400.0, map[string]any{"billableSeconds": 5400.0}},
		{"hours up", []string{"--hours", "3"}, "timeSpentSeconds", 10800.0, map[string]any{"billableSeconds": 10800.0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEditCloud(t)
			f.allow = true
			out, err := f.run(append([]string{"tempo", "edit", "11", "--apply"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(out, "updated worklog 11") {
				t.Errorf("out %q", out)
			}
			if len(f.puts) != 1 || f.puts[0].Path != "/4/worklogs/11" {
				t.Fatalf("puts %v", f.puts)
			}
			want := baseBody()
			want[tc.key] = tc.val
			for k, v := range tc.also {
				want[k] = v
			}
			if got := f.puts[0].json(t); !reflect.DeepEqual(got, want) {
				t.Errorf("body %v\nwant %v", got, want)
			}
		})
	}
}

func TestTempoEditKeepsOtherAttributes(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	f.worklogs[0]["attributes"] = map[string]any{"values": []any{
		map[string]any{"key": "Other", "value": "keep"}, map[string]any{"key": "_Contract_", "value": "1000000004"}}}
	if _, err := f.run("tempo", "edit", "11", "--account", "ACC-F", "--apply"); err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{"key": "Other", "value": "keep"}, map[string]any{"key": "_Contract_", "value": "ACC-F"}}
	if got := f.puts[0].json(t)["attributes"]; !reflect.DeepEqual(got, want) {
		t.Errorf("attributes %v", got)
	}
}

func TestTempoEditBillableKept(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	f.worklogs[0]["billableSeconds"] = 3600 // differs from the hours: stays
	if _, err := f.run("tempo", "edit", "11", "--hours", "1", "--apply"); err != nil {
		t.Fatal(err)
	}
	if b := f.puts[0].json(t)["billableSeconds"]; b != 3600.0 {
		t.Errorf("billable %v", b)
	}
}

func TestTempoEditApplyJSON(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	out, err := f.run("tempo", "edit", "11", "--comment", "c", "--apply", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if json.Unmarshal([]byte(out), &got) != nil || got["updated"] != 11.0 || got["after"] == nil {
		t.Errorf("out %s", out)
	}
}

func TestTempoEditRaiseOverRequiredWarns(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	errb := captureStderr(t)
	// day has 2h (this) + 4h (other) = 6h of 8h: 4h would be 8h, 4.5h is over
	if _, err := f.run("tempo", "edit", "11", "--hours", "4", "--apply"); err != nil || len(f.puts) != 1 {
		t.Fatalf("4h: %v %v", err, f.puts)
	}
	if strings.Contains(errb.String(), "over the") {
		t.Errorf("4h warned: %q", errb.String())
	}
	f = newEditCloud(t)
	f.allow = true
	errb = captureStderr(t)
	if _, err := f.run("tempo", "edit", "11", "--hours", "4.5", "--apply"); err != nil || len(f.puts) != 1 {
		t.Fatalf("4.5h: %v %v", err, f.puts)
	}
	if !strings.Contains(errb.String(), "over the 8h required") {
		t.Errorf("stderr %q", errb.String())
	}
	// the dry run succeeds too, sends no PUT and warns
	f = newEditCloud(t)
	f.allow = true
	errb = captureStderr(t)
	if _, err := f.run("tempo", "edit", "11", "--hours", "4.5"); err != nil || len(f.puts) != 0 {
		t.Fatalf("dry run: %v %v", err, f.puts)
	}
	if !strings.Contains(errb.String(), "over the 8h required") {
		t.Errorf("dry run stderr %q", errb.String())
	}
}

func TestTempoEditRaiseDuplicate(t *testing.T) {
	f := newEditCloud(t)
	f.allow = true
	f.worklogs = append(f.worklogs, f.wl(15, "2026-10-20", "15:00:00", "ACM-1", 10800, "1000000004", "first\nline"))
	f.worklogs[1]["timeSpentSeconds"] = 3600
	_, err := f.run("tempo", "edit", "11", "--hours", "3", "--apply")
	if err == nil || !strings.Contains(err.Error(), "duplicate worklog 15") || len(f.puts) != 0 {
		t.Errorf("err %v puts %d", err, len(f.puts))
	}
}

func TestTempoEditAccountWarning(t *testing.T) {
	f := newEditCloud(t)
	errb := captureStderr(t)
	if _, err := f.run("tempo", "edit", "11", "--account", "NOPE"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "account NOPE is not in the account list of ACM-1") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestTempoEditDeleteForeignWorklog(t *testing.T) {
	for _, args := range [][]string{{"edit", "13", "--comment", "x"}, {"delete", "13"}} {
		f := newEditCloud(t)
		f.allow = true
		_, err := f.run(append(append([]string{"tempo"}, args...), "--apply")...)
		if err == nil || !strings.Contains(err.Error(), acct2) || f.writesSent() != 0 {
			t.Errorf("%v: err %v", args, err)
		}
		if _, err = f.run(append(append([]string{"tempo"}, args...), "--apply", "--force")...); err != nil {
			t.Errorf("%v --force: %v", args, err)
		}
		if f.writesSent() != 1 {
			t.Errorf("%v --force: %d writes", args, f.writesSent())
		}
		if len(f.puts) == 1 && f.puts[0].json(t)["authorAccountId"] != acct2 {
			t.Errorf("a forced edit must keep the author: %s", f.puts[0].Body)
		}
	}
}

func TestTempoEditDeleteApproval(t *testing.T) {
	for _, cmd := range [][]string{{"edit", "14", "--comment", "x"}, {"delete", "14"}} {
		f := newEditCloud(t)
		f.allow = true
		pre := append([]string{"tempo"}, cmd...)
		errb := captureStderr(t)
		if _, err := f.run(pre...); err != nil {
			t.Fatalf("%v dry run: %v", cmd, err)
		}
		if !strings.Contains(errb.String(), "warning: approval: period 2026-10-12..2026-10-18 is APPROVED") {
			t.Errorf("%v stderr %q", cmd, errb.String())
		}
		_, err := f.run(append(pre, "--apply")...)
		if err == nil || !strings.Contains(err.Error(), "is APPROVED, pass --force") || f.writesSent() != 0 {
			t.Errorf("%v apply: %v", cmd, err)
		}
		if _, err = f.run(append(pre, "--apply", "--force")...); err != nil || f.writesSent() != 1 {
			t.Errorf("%v force: %v", cmd, err)
		}
	}
}

func TestTempoDelete(t *testing.T) {
	f := newEditCloud(t)
	out, err := f.run("tempo", "delete", "11")
	if err != nil {
		t.Fatal(err)
	}
	want := "would delete worklog 11: 2026-10-20 ACM-1 2h first ⏎ line"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if f.writesSent() != 0 {
		t.Error("writes sent")
	}
	f.allow = true
	out, err = f.run("tempo", "delete", "11", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	if out != "deleted worklog 11: 2026-10-20 ACM-1 2h first ⏎ line" {
		t.Errorf("out %q", out)
	}
	if len(f.dels) != 1 || f.dels[0].Path != "/4/worklogs/11" || len(f.dels[0].Body) != 0 || f.dels[0].RawQuery != "" {
		t.Errorf("dels %v", f.dels)
	}
	f.dels = nil
	out, err = f.run("tempo", "delete", "11", "--apply", "--json")
	var got map[string]any
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got["deleted"] != 11.0 || got["issue"] != "ACM-1" {
		t.Errorf("json %q %v", out, err)
	}
}

func TestTempoEditMissingWorklog(t *testing.T) {
	f := newEditCloud(t)
	_, err := f.run("tempo", "edit", "999", "--hours", "1")
	if err == nil || err.Error() != "worklog 999 not found; list them with jira tempo list" {
		t.Errorf("err %v", err)
	}
}

func TestTempoEditDeleteUsageErrors(t *testing.T) {
	f := newEditCloud(t)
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
		{"tempo", "delete", "1", "x"},
	} {
		_, err := f.run(args...)
		var b bytes.Buffer
		if code := exitCode(err, &b); code != 2 {
			t.Errorf("%v: exit %d (%v)", args, code, err)
		}
		if n := len(f.jiraCalls) + len(f.tempoLog); n != 0 {
			t.Errorf("%v: sent %d requests", args, n)
		}
	}
}

func TestTempoEditAccountOfAnIssueJiraHidesAndClosedAccounts(t *testing.T) {
	f := newEditCloud(t)
	f.hidden = map[int]bool{101: true} // worklog 11's issue shows as #101
	out, err := f.run("tempo", "edit", "11", "--account", "ACC-F")
	if err != nil || !strings.Contains(out, "issue: #101") {
		t.Fatalf("err %v\n%s", err, out)
	}
	if n := len(f.jiraPaths("/rest/api/2/issue/101")); n != 1 {
		t.Errorf("issue read by id %d times", n)
	}
	f.allow = true
	errb := captureStderr(t)
	_, err = f.run("tempo", "edit", "11", "--account", "OLD", "--apply")
	if err != nil || len(f.puts) != 1 || !strings.Contains(errb.String(), "warning: account OLD is CLOSED, not OPEN; Tempo may reject it at --apply") {
		t.Errorf("err %v puts %d stderr %q", err, len(f.puts), errb.String())
	}
}
