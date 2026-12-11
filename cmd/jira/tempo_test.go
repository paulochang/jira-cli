package main

// CLI-level tests for the tempo read commands, and the fake they share with
// the write tests. Jira and Tempo are two separate fake servers, as in real
// life; each fails the test when it sees the other's credentials. The shapes
// follow the sanitised live captures in testdata/cloud (t_*.json).

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

const (
	tempoBearer = "Bearer TEMPO-TOKEN"
	attrKey     = "_Contract_"
)

// fakeIssue is what the Jira fake knows about an issue.
type fakeIssue struct {
	id      int
	project string
	acct    string // the issue's own Account field (optionProperties.key), "" for none
}

// cloudFake is a Jira Cloud plus Tempo Cloud pair of fakes.
type cloudFake struct {
	t         *testing.T
	tz        string
	me        string // the current user's accountId
	issues    map[string]fakeIssue
	worklogs  []map[string]any // in Tempo's read shape
	schedule  []map[string]any
	status    map[string]string // approval status by period start date; default OPEN
	accounts  []fakeAccount     // linked to every project
	alias     map[string]string // old key -> current key
	ownStatus string            // status of the issues' own account, default OPEN
	hidden    map[int]bool      // issue ids the search leaves out (no permission)

	writes  bool // creates/updates/deletes are expected
	failOn  int  // 1-based create that answers 400
	creates int
	allow   bool

	mu        sync.Mutex
	tempoLog  []call
	puts      []call
	dels      []call
	jiraCalls []call
}

type fakeAccount struct {
	id          int
	key, status string
}

func newCloud(t *testing.T) *cloudFake {
	t.Helper()
	return &cloudFake{t: t, tz: "Europe/Zurich", me: acct1,
		issues: map[string]fakeIssue{
			"ACM-1":  {101, "10015", "ACC-D"},
			"ACM-2":  {102, "10015", ""},
			"ACM-3":  {103, "10015", ""},
			"HR-9":   {109, "10200", "ACC-D"},
			"ACM-10": {110, "10015", ""},
		},
		status:   map[string]string{},
		accounts: []fakeAccount{{1, "ACC-D", "OPEN"}, {2, "1000000004", "OPEN"}, {3, "ACC-F", "OPEN"}, {4, "OLD", "CLOSED"}},
	}
}

func (f *cloudFake) issueByID(id int) (string, bool) {
	for k, v := range f.issues {
		if v.id == id {
			return k, true
		}
	}
	return "", false
}

// wl is a worklog in Tempo's read shape, by the current user.
func (f *cloudFake) wl(id int, date, start, issue string, secs int, account, comment string) map[string]any {
	m := map[string]any{
		"self":             "https://api.eu.tempo.io/4/worklogs/" + strconv.Itoa(id),
		"tempoWorklogId":   id,
		"issue":            map[string]any{"self": "https://example.atlassian.net/rest/api/2/issue/x", "id": f.issues[issue].id},
		"timeSpentSeconds": secs,
		"billableSeconds":  secs,
		"startDate":        date,
		"startTime":        start,
		"description":      comment,
		"author":           map[string]any{"self": "https://example.atlassian.net/x", "accountId": f.me},
		"attributes":       map[string]any{"self": "https://api.eu.tempo.io/4/worklogs/x/work-attribute-values", "values": []any{}},
	}
	if account != "" {
		m["attributes"] = map[string]any{"values": []any{map[string]any{"key": attrKey, "value": account}}}
	}
	return m
}

func fakeDay(date, typ string, required int, holiday string) map[string]any {
	m := map[string]any{"date": date, "requiredSeconds": required, "type": typ}
	if holiday != "" {
		m["holiday"] = map[string]any{"id": 1, "name": holiday, "durationSeconds": 86400}
	}
	return m
}

// weekOfDate returns Monday and Sunday of the week containing date.
func weekOfDate(date string) (string, string) {
	t, _ := time.Parse("2006-01-02", date)
	return weekOf(t)
}

// ---- Jira side ----

func (f *cloudFake) serveJira(c call, w http.ResponseWriter) {
	f.mu.Lock()
	f.jiraCalls = append(f.jiraCalls, c)
	f.mu.Unlock()
	if a := strings.Join(c.Header.Values("Authorization"), ""); strings.Contains(a, "TEMPO") || strings.HasPrefix(a, "Bearer") {
		f.t.Errorf("Tempo token reached Jira: %s %s", c.Method, c.Path)
	}
	enc := json.NewEncoder(w)
	switch {
	case c.Path == "/rest/api/2/myself":
		enc.Encode(map[string]any{"accountId": f.me, "displayName": "Test User", "emailAddress": "tester@example.com", "timeZone": f.tz})
	case c.Path == "/rest/api/2/user": // GET by accountId
		enc.Encode(map[string]any{"accountId": acct2, "displayName": "User 2"})
	case c.Path == "/rest/api/2/field":
		enc.Encode([]any{
			map[string]any{"id": "customfield_10079", "name": "Account", "schema": map[string]any{"type": "object", "custom": "ari:cloud:ecosystem::extension/aaa/bbb/static/account"}},
		})
	case strings.HasPrefix(c.Path, "/rest/api/2/issue/"):
		key := strings.TrimPrefix(c.Path, "/rest/api/2/issue/")
		if cur, ok := f.alias[key]; ok {
			key = cur
		}
		if id, err := strconv.Atoi(key); err == nil { // a numeric id works as a key
			if k, ok := f.issueByID(id); ok {
				key = k
			}
		}
		is, ok := f.issues[key]
		if !ok {
			w.WriteHeader(404)
			w.Write([]byte(`{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`))
			return
		}
		fields := map[string]any{"summary": "Summary of " + key, "project": map[string]any{"id": is.project, "key": strings.SplitN(key, "-", 2)[0]}}
		if is.acct != "" {
			aid := 0
			for _, a := range f.accounts {
				if a.key == is.acct {
					aid = a.id
				}
			}
			fields["customfield_10079"] = map[string]any{"id": aid, "value": "Name of " + is.acct,
				"optionProperties": map[string]any{"key": is.acct, "name": "Name of " + is.acct, "status": "OPEN", "global": false}}
		}
		enc.Encode(map[string]any{"id": strconv.Itoa(is.id), "key": key, "fields": fields})
	case c.Path == "/rest/api/2/search/jql":
		var b struct{ JQL string }
		json.Unmarshal(c.Body, &b)
		m := regexp.MustCompile(`^id in \(([\d,]+)\)$`).FindStringSubmatch(b.JQL)
		if m == nil {
			f.t.Errorf("unexpected JQL %q", b.JQL)
		}
		issues := []any{}
		if m != nil {
			for _, s := range strings.Split(m[1], ",") {
				id, _ := strconv.Atoi(s)
				if key, ok := f.issueByID(id); ok && !f.hidden[id] {
					issues = append(issues, map[string]any{"id": s, "key": key, "fields": map[string]any{"summary": "Summary of " + key}})
				}
			}
		}
		enc.Encode(map[string]any{"issues": issues, "isLast": true})
	default:
		w.WriteHeader(404)
	}
}

// ---- Tempo side ----

func (f *cloudFake) serveTempo(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c := call{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b}
	f.mu.Lock()
	f.tempoLog = append(f.tempoLog, c)
	f.mu.Unlock()
	if got := c.Header.Get("Authorization"); got != tempoBearer {
		f.t.Errorf("Tempo request %s %s with Authorization %q", c.Method, c.Path, got)
	}
	enc := json.NewEncoder(w)
	q := r.URL.Query()
	path := strings.TrimPrefix(c.Path, "/4")
	fail := func(st int, msg string) {
		w.WriteHeader(st)
		w.Write([]byte(`{"errors":[{"message":` + strconv.Quote(msg) + `}]}`))
	}
	switch {
	case c.Method == "POST" && path == "/worklogs/search":
		var body struct {
			AuthorIDs []string `json:"authorIds"`
			From, To  string
			IssueIDs  []int `json:"issueIds"`
		}
		json.Unmarshal(c.Body, &body)
		if len(body.AuthorIDs) == 0 {
			f.t.Errorf("worklog search without authorIds: %s", c.Body)
		}
		res := []any{}
		for _, m := range f.worklogs {
			d := m["startDate"].(string)
			au := m["author"].(map[string]any)["accountId"].(string)
			if d >= body.From && d <= body.To && containsStr(body.AuthorIDs, au) {
				res = append(res, m)
			}
		}
		enc.Encode(map[string]any{"metadata": map[string]any{"count": len(res)}, "results": res})
	case c.Method == "GET" && path == "/work-attributes":
		w.Write([]byte(readFile(f.t, "t_wattr")))
	case c.Method == "GET" && strings.HasPrefix(path, "/user-schedule/"):
		if strings.TrimPrefix(path, "/user-schedule/") == "" {
			fail(400, "no user")
			return
		}
		res := []any{}
		for _, d := range f.schedule {
			ds := d["date"].(string)
			if ds >= q.Get("from") && ds <= q.Get("to") {
				res = append(res, d)
			}
		}
		enc.Encode(map[string]any{"metadata": map[string]any{"count": len(res)}, "results": res})
	case c.Method == "GET" && path == "/periods":
		from, to := weekOfDate(q.Get("from"))
		enc.Encode(map[string]any{"periods": []any{map[string]any{"from": from, "to": to}}})
	case c.Method == "GET" && strings.HasPrefix(path, "/timesheet-approvals/user/"):
		from, to := weekOfDate(q.Get("from"))
		if q.Get("from") != from || q.Get("to") != to {
			fail(400, "This is not a valid period. Did you mean from '"+from+"' to '"+to+"'?")
			return
		}
		a := fixture(f.t, "t_appr_wk")
		a["period"] = map[string]any{"from": from, "to": to}
		st := f.status[from]
		if st == "" {
			st = "OPEN"
		}
		a["status"] = map[string]any{"key": st}
		enc.Encode(a)
	case c.Method == "GET" && strings.HasPrefix(path, "/account-links/project/"):
		res := []any{}
		for _, a := range f.accounts {
			res = append(res, map[string]any{"account": map[string]any{"self": "https://api.eu.tempo.io/4/accounts/" + strconv.Itoa(a.id)}})
		}
		enc.Encode(map[string]any{"metadata": map[string]any{"count": len(res)}, "results": res})
	case c.Method == "GET" && strings.HasPrefix(path, "/accounts/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/accounts/"))
		for _, a := range f.accounts {
			if a.id == id {
				enc.Encode(map[string]any{"id": a.id, "key": a.key, "name": "Name of " + a.key, "status": a.status, "global": false})
				return
			}
		}
		fail(404, "Account not found")
	case c.Method == "GET" && strings.HasPrefix(path, "/worklogs/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/worklogs/"))
		for _, m := range f.worklogs {
			if m["tempoWorklogId"] == id {
				enc.Encode(m)
				return
			}
		}
		fail(404, "Worklog not found")
	case c.Method == "POST" && path == "/worklogs":
		if !f.writes {
			f.t.Errorf("unexpected write POST %s", c.Path)
			w.WriteHeader(500)
			return
		}
		f.mu.Lock()
		f.creates++
		n := f.creates
		f.mu.Unlock()
		if n == f.failOn {
			fail(400, "account not allowed")
			return
		}
		enc.Encode(map[string]any{"tempoWorklogId": n * 100, "timeSpentSeconds": 1})
	case c.Method == "PUT" || c.Method == "DELETE":
		if !f.allow {
			f.t.Errorf("unexpected %s %s", c.Method, c.Path)
			w.WriteHeader(500)
			return
		}
		f.mu.Lock()
		if c.Method == "PUT" {
			f.puts = append(f.puts, c)
		} else {
			f.dels = append(f.dels, c)
		}
		f.mu.Unlock()
		if c.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		enc.Encode(map[string]any{"tempoWorklogId": 1})
	default:
		f.t.Errorf("unexpected Tempo request %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := json.Marshal(fixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// run starts the Tempo fake and runs the CLI against both fakes. It returns
// stdout and run's error; the requests are in f.jiraCalls and f.tempoLog.
func (f *cloudFake) run(args ...string) (string, error) {
	f.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serveTempo))
	f.t.Cleanup(srv.Close)
	seedTempoURL, seedTempoToken = srv.URL+"/4", "TEMPO-TOKEN"
	f.t.Cleanup(func() { seedTempoURL, seedTempoToken = "", "" })
	f.mu.Lock()
	f.tempoLog, f.jiraCalls = nil, nil
	f.mu.Unlock()
	out, _, err := runCLI(f.t, f.serveJira, args...)
	return out, err
}

// tempoCalls returns the recorded Tempo requests, optionally only the given method and path suffix.
func (f *cloudFake) tempoCalls(method, path string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.tempoLog {
		if (method == "" || c.Method == method) && (path == "" || strings.TrimPrefix(c.Path, "/4") == path) {
			out = append(out, c)
		}
	}
	return out
}

func (f *cloudFake) jiraPaths(path string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.jiraCalls {
		if c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

// pinNow pins the clock. It returns a UTC time and never touches time.Local:
// HTTP server goroutines read that variable (time.Now), so writing it from a
// test is a data race. A command that forgot to convert "now" into the user's
// zone would show up as UTC, which the zone tests tell apart.
func pinNow(t *testing.T, tm time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return tm }
	t.Cleanup(func() { now = old })
}

func TestFakeWorklogMatchesDecoder(t *testing.T) {
	f := newCloud(t)
	b, _ := json.Marshal(f.wl(77, "2026-10-01", "09:30:00", "ACM-1", 5400, "1000000004", "a\nb"))
	var got client.Worklog
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 77 || got.IssueID != 101 || got.Author != acct1 || got.StartDate != "2026-10-01" || got.StartTime != "09:30:00" ||
		got.Seconds != 5400 || got.BillableSeconds != 5400 || got.Comment != "a\nb" ||
		!reflect.DeepEqual(got.Attrs, []client.Attribute{{Key: attrKey, Value: "1000000004"}}) {
		t.Errorf("%+v", got)
	}
}

func TestTempoListTable(t *testing.T) {
	long := strings.Repeat("é", 81)
	f := newCloud(t)
	f.worklogs = []map[string]any{
		f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 28800, "1000000004", "crlf one\r\ntwo"),
		f.wl(2, "2026-10-02", "09:00:00", "ACM-2", 5400, "1000000004", "lf one\ntwo"),
		f.wl(3, "2026-10-03", "09:00:00", "ACM-3", 900, "", "tab\there **ACM-3** bold"),
		f.wl(4, "2026-10-04", "09:00:00", "ACM-1", 3600, "X", long),
		f.wl(5, "2026-10-05", "09:00:00", "ACM-2", 3600, "X", strings.Repeat("é", 80)),
	}
	out, err := f.run("tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"ID\tDATE\tISSUE\tHOURS\tACCOUNT\tCOMMENT",
		"1\t2026-10-01\tACM-1\t8\t1000000004\tcrlf one ⏎ two",
		"2\t2026-10-02\tACM-2\t1.5\t1000000004\tlf one ⏎ two",
		"3\t2026-10-03\tACM-3\t0.25\t\ttab here **ACM-3** bold",
		"4\t2026-10-04\tACM-1\t1\tX\t" + strings.Repeat("é", 80) + "...",
		"5\t2026-10-05\tACM-2\t1\tX\t" + strings.Repeat("é", 80),
	}, "\n")
	if out != want {
		t.Errorf("table:\n%s\nwant:\n%s", out, want)
	}
	// keys come from ONE batched Jira search
	s := f.jiraPaths("/rest/api/2/search/jql")
	if len(s) != 1 {
		t.Fatalf("%d issue searches", len(s))
	}
	if b := s[0].json(t); b["jql"] != "id in (101,102,103)" || b["maxResults"] != 3.0 {
		t.Errorf("search %v", b)
	}
	if len(f.jiraPaths("/rest/api/2/myself")) != 1 {
		t.Error("myself not called exactly once")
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
	w := client.Worklog{StartDate: "2026-10-01", StartTime: "09:30:00"}
	if startOf(w) != "2026-10-01 09:30" || cut("2026", 10) != "2026" {
		t.Error("startOf/cut")
	}
}

func TestTempoListJSON(t *testing.T) {
	f := newCloud(t)
	f.worklogs = []map[string]any{
		f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 7200, "1000000004", "**ACM-1** a\r\nb\nc"),
		f.wl(2, "2026-10-02", "10:15:00", "ACM-2", 3600, "", ""),
		f.wl(3, "2026-10-03", "10:15:00", "ACM-1", 1800, "A", "x"),
	}
	f.worklogs[2]["billableSeconds"] = 0
	out, err := f.run("tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07", "--json")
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
		{"id": 3.0, "started": "2026-10-03 10:15", "issue": "ACM-1", "summary": "Summary of ACM-1", "hours": 0.5,
			"account": "A", "comment": "x"}, // billable 0 differs from the hours: billableHours 0 is dropped by prune
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("json:\n%v\nwant:\n%v", got, want)
	}
}

func TestTempoListEmptyAndUnknownIssue(t *testing.T) {
	f := newCloud(t)
	out, err := f.run("tempo", "list", "--json")
	if err != nil || out != "[]" {
		t.Errorf("--json: %q %v", out, err)
	}
	if n := len(f.jiraPaths("/rest/api/2/search/jql")); n != 0 {
		t.Errorf("%d issue searches for no worklog", n)
	}
	if n := len(f.tempoCalls("GET", "/work-attributes")); n != 0 {
		t.Errorf("work attribute lookup for no worklog")
	}
	out, err = f.run("tempo", "list")
	if err != nil || out != "ID\tDATE\tISSUE\tHOURS\tACCOUNT\tCOMMENT" {
		t.Errorf("table: %q %v", out, err)
	}
	// an issue Jira doesn't return (no permission) shows as #id
	f.worklogs = []map[string]any{f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 3600, "A", "x")}
	f.worklogs[0]["issue"] = map[string]any{"id": 999}
	out, err = f.run("tempo", "list", "--from", "2026-10-01", "--to", "2026-10-02")
	if err != nil || !strings.Contains(out, "\t#999\t") {
		t.Errorf("%q %v", out, err)
	}
}

func TestTempoListIssueFilter(t *testing.T) {
	f := newCloud(t)
	f.worklogs = []map[string]any{
		f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 3600, "A", "a"),
		f.wl(2, "2026-10-01", "10:00:00", "ACM-2", 3600, "A", "b"),
		f.wl(3, "2026-10-01", "11:00:00", "HR-9", 3600, "A", "c"),
	}
	out, err := f.run("tempo", "list", "--issue", "acm-1", "--issue", "HR-9", "--from", "2026-10-01", "--to", "2026-10-07")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(out, "\n"); len(lines) != 3 || !strings.Contains(lines[1], "ACM-1") || !strings.Contains(lines[2], "HR-9") {
		t.Errorf("out:\n%s", out)
	}
	s := f.tempoCalls("POST", "/worklogs/search")
	if len(s) != 1 {
		t.Fatalf("%d searches", len(s))
	}
	want := map[string]any{"from": "2026-10-01", "to": "2026-10-07", "authorIds": []any{acct1}}
	if got := s[0].json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body %v want %v", got, want)
	}
	if q := s[0].RawQuery; q != "limit=1000&offset=0" {
		t.Errorf("query %q", q)
	}
}

func TestTempoDay(t *testing.T) {
	f := newCloud(t)
	f.schedule = []map[string]any{
		fakeDay("2026-12-21", "WORKING_DAY", 28800, ""),
		fakeDay("2026-12-22", "WORKING_DAY", 28800, ""),
		fakeDay("2026-12-23", "WORKING_DAY", 28800, ""),
		fakeDay("2026-12-24", "HOLIDAY", 0, "Company Christmas Eve"),
		fakeDay("2026-12-25", "HOLIDAY", 0, "1. Weihnachtstag"),
		fakeDay("2026-12-26", "HOLIDAY_AND_NON_WORKING_DAY", 0, "2. Weihnachtstag"),
		fakeDay("2026-12-27", "NON_WORKING_DAY", 0, ""),
	}
	f.worklogs = []map[string]any{
		f.wl(1, "2026-12-21", "09:00:00", "ACM-1", 28800, "A", "x"),
		f.wl(2, "2026-12-22", "09:00:00", "ACM-1", 21600, "A", "x"),
		f.wl(3, "2026-12-22", "15:00:00", "HR-9", 10800, "A", "y"), // 9h in total: overbooked
		f.wl(4, "2026-12-23", "09:00:00", "ACM-1", 9000, "A", "x"),
		f.wl(5, "2026-12-27", "09:00:00", "ACM-1", 3600, "A", "x"), // booked on a day off
	}
	out, err := f.run("tempo", "day", "--from", "2026-12-21", "--to", "2026-12-27")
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
	if n := len(f.tempoCalls("POST", "/worklogs/search")); n != 1 {
		t.Errorf("%d searches", n)
	}
	sc := f.tempoCalls("GET", "/user-schedule/"+acct1)
	if len(sc) != 1 || sc[0].RawQuery != "from=2026-12-21&to=2026-12-27" {
		t.Errorf("schedule requests %v", sc)
	}
	if n := len(f.jiraPaths("/rest/api/2/search/jql")); n != 0 {
		t.Errorf("tempo day needs no issue keys, got %d searches", n)
	}

	out, err = f.run("tempo", "day", "--from", "2026-12-21", "--to", "2026-12-27", "--json")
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
	// Monday 00:30 in Madrid, still Sunday 23:30 in UTC. The developer machine
	// may itself be in Madrid; the pinned clock is in UTC, so a command that
	// ignored the profile zone would show up as the previous week.
	pinNow(t, time.Date(2026, 10, 25, 23, 30, 0, 0, time.UTC))
	for _, tc := range []struct{ tz, from, to string }{
		{"Europe/Madrid", "2026-10-26", "2026-11-01"},
		{"America/Los_Angeles", "2026-10-19", "2026-10-25"}, // 16:30 on Sunday
	} {
		f := newCloud(t)
		f.tz = tc.tz
		if _, err := f.run("tempo", "list"); err != nil {
			t.Fatal(err)
		}
		b := f.tempoCalls("POST", "/worklogs/search")[0].json(t)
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
	f := newCloud(t)
	f.tz = "Mars/Olympus_Mons"
	if _, err := f.run("tempo", "list", "--from", "2026-10-01", "--to", "2026-10-02"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "warning: using local time zone") {
		t.Errorf("stderr = %q", b.String())
	}
}

func TestTempoUserFlagGoesThroughTheResolver(t *testing.T) {
	f := newCloud(t)
	f.worklogs = []map[string]any{f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 3600, "A", "mine")}
	other := f.wl(2, "2026-10-01", "10:00:00", "ACM-1", 7200, "A", "theirs")
	other["author"] = map[string]any{"accountId": acct2}
	f.worklogs = append(f.worklogs, other)
	out, err := f.run("tempo", "list", "--user", acct2, "--from", "2026-10-01", "--to", "2026-10-02")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "theirs") || strings.Contains(out, "mine") {
		t.Errorf("out:\n%s", out)
	}
	u := f.jiraPaths("/rest/api/2/user")
	if len(u) != 1 || u[0].RawQuery != "accountId="+strings.ReplaceAll(acct2, ":", "%3A") {
		t.Errorf("user lookups %v", u)
	}
	if got := f.tempoCalls("POST", "/worklogs/search")[0].json(t)["authorIds"]; !reflect.DeepEqual(got, []any{acct2}) {
		t.Errorf("authorIds = %v", got)
	}
}

func TestTempoRangeErrorsAreUsageErrors(t *testing.T) {
	f := newCloud(t)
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
		_, err := f.run(args...)
		var b bytes.Buffer
		if code := exitCode(err, &b); code != 2 {
			t.Errorf("%v: exit %d (%v)", args, code, err)
		}
		if len(f.jiraCalls)+len(f.tempoLog) != 0 {
			t.Errorf("%v: sent %d requests", args, len(f.jiraCalls)+len(f.tempoLog))
		}
	}
}

func TestTempoWithoutTokenFailsBeforeAnyRequest(t *testing.T) {
	f := newCloud(t)
	_, calls, err := runCLI(t, f.serveJira, "tempo", "list") // no TEMPO_TOKEN
	if err == nil || !strings.HasPrefix(err.Error(), "no Tempo token configured") {
		t.Fatalf("err = %v", err)
	}
	if len(calls) != 0 || len(f.tempoLog) != 0 {
		t.Errorf("requests sent: jira %d tempo %d", len(calls), len(f.tempoLog))
	}
}

func TestTempoPeriod(t *testing.T) {
	pinNow(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	f := newCloud(t)
	f.status["2026-09-21"] = "APPROVED"
	f.status["2026-10-19"] = "IN_REVIEW"
	out, err := f.run("tempo", "period")
	if err != nil {
		t.Fatal(err)
	}
	// the fixture's own seconds: 144000 required, 57600 spent
	if want := "period: 2026-10-19..2026-10-25\nstatus: IN_REVIEW\nworked: 16\nrequired: 40"; out != want {
		t.Errorf("current:\n%s\nwant:\n%s", out, want)
	}
	if p := f.tempoCalls("GET", "/periods"); len(p) != 1 || p[0].RawQuery != "from=2026-10-22&to=2026-10-22" {
		t.Errorf("periods %v", p)
	}
	out, err = f.run("tempo", "period", "--date", "2026-09-24")
	if err != nil {
		t.Fatal(err)
	}
	if want := "period: 2026-09-21..2026-09-27\nstatus: APPROVED\nworked: 16\nrequired: 40"; out != want {
		t.Errorf("past:\n%s\nwant:\n%s", out, want)
	}
	ap := f.tempoCalls("GET", "/timesheet-approvals/user/"+acct1)
	if len(ap) != 1 || ap[0].RawQuery != "from=2026-09-21&to=2026-09-27" {
		t.Errorf("approval requests %v", ap)
	}

	out, err = f.run("tempo", "period", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal([]byte(out), &got)
	if want := map[string]any{"period": "2026-10-19..2026-10-25", "status": "IN_REVIEW", "worked": 16.0, "required": 40.0}; !reflect.DeepEqual(got, want) {
		t.Errorf("json %v want %v", got, want)
	}

	out, err = f.run("tempo", "period", "--raw")
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	json.Unmarshal([]byte(out), &got)
	if got["requiredSeconds"] != 144000.0 || got["status"].(map[string]any)["key"] != "IN_REVIEW" || got["user"] == nil {
		t.Errorf("raw %v", got)
	}
}

func TestTempoAccounts(t *testing.T) {
	f := newCloud(t)
	f.worklogs = []map[string]any{ // unsorted on purpose; the client sorts
		f.wl(3, "2026-09-02", "09:00:00", "ACM-2", 3600, "ACC-F", "other issue"),
		f.wl(2, "2026-09-01", "09:00:00", "ACM-1", 3600, "1000000004", "newest on ACM-1"),
		f.wl(1, "2026-08-01", "09:00:00", "ACM-1", 3600, "ACC-D", "older"),
	}
	pinNow(t, time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
	errb := captureStderr(t)
	out, err := f.run("tempo", "accounts", "acm-1")
	if err != nil {
		t.Fatal(err)
	}
	if errb.String() != "1 non-OPEN accounts hidden (--all lists them)\n" {
		t.Errorf("hint %q", errb.String())
	}
	want := "KEY\tNAME\tDEFAULT\tLAST\n1000000004\tName of 1000000004\t\tyes\nACC-D\tName of ACC-D\tyes\t\nACC-F\tName of ACC-F"
	if out != want {
		t.Errorf("table:\n%q\nwant:\n%q", out, want)
	}
	if n := len(f.tempoCalls("POST", "/worklogs/search")); n != 1 {
		t.Errorf("%d searches, want exactly 1", n)
	}
	b := f.tempoCalls("POST", "/worklogs/search")[0].json(t)
	if b["issueIds"] != nil || !reflect.DeepEqual(b["authorIds"], []any{acct1}) {
		t.Errorf("search body %v", b)
	}
	if n := len(f.tempoCalls("GET", "/account-links/project/10015")); n != 1 {
		t.Errorf("%d link requests", n)
	}
	out, err = f.run("tempo", "accounts", "ACM-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var js []map[string]any
	json.Unmarshal([]byte(out), &js)
	if len(js) != 3 || js[1]["key"] != "ACC-D" || js[1]["selected"] != true || js[0]["last"] != true || js[2]["selected"] != nil {
		t.Errorf("json: %s", out)
	}
	out, err = f.run("tempo", "accounts", "ACM-1", "--all")
	if err != nil {
		t.Fatal(err)
	}
	want = "KEY\tNAME\tSTATUS\tDEFAULT\tLAST\n1000000004\tName of 1000000004\tOPEN\t\tyes\nACC-D\tName of ACC-D\tOPEN\tyes\t\nACC-F\tName of ACC-F\tOPEN\t\t\nOLD\tName of OLD\tCLOSED"
	if out != want {
		t.Errorf("--all table:\n%q\nwant:\n%q", out, want)
	}
	out, err = f.run("tempo", "accounts", "ACM-1", "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	js = nil
	json.Unmarshal([]byte(out), &js)
	if len(js) != 4 || js[3]["key"] != "OLD" || js[3]["status"] != "CLOSED" || js[3]["selected"] != nil {
		t.Errorf("--all json: %s", out)
	}
	// no closed accounts: no hint
	f.accounts = f.accounts[:3]
	errb.Reset()
	if _, err := f.run("tempo", "accounts", "ACM-1"); err != nil || errb.Len() != 0 {
		t.Errorf("err %v hint %q", err, errb.String())
	}
	if _, err := f.run("tempo", "accounts", "NOPE-1"); err == nil || !strings.Contains(err.Error(), "NOPE-1") {
		t.Errorf("err %v", err)
	}
}
