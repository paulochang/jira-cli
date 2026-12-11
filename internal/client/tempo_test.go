package client_test

// Tests for the Tempo Cloud endpoints. The fixtures are sanitised live
// responses (testdata/cloud/t_*.json, 2026-12-09); the write shapes follow the
// OpenAPI file of https://apidocs.tempo.io (tempo-openapi.yaml). Nothing here
// reaches a real server.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

const (
	me       = "557058:00000000-0000-0000-0000-000000000001"
	acctKey1 = "1000000001"
)

func raw(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cloud", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// twoHosts returns a client whose Jira and Tempo targets are separate fakes,
// and the logs of both. The Tempo base is <fake>/4.
func twoHosts(t *testing.T, jira, tempo func(rec, http.ResponseWriter)) (*client.Client, *hostLog, *hostLog) {
	t.Helper()
	if jira == nil {
		jira = func(r rec, w http.ResponseWriter) {
			t.Errorf("unexpected Jira request %s %s", r.Method, r.Path)
			w.WriteHeader(500)
		}
	}
	js, jl := fakeHost(t, jira)
	ts, tl := fakeHost(t, tempo)
	c, err := client.New(&config.Config{URL: js.URL, APIURL: js.URL, Email: "me@example.com", Token: "JIRA-SECRET",
		TempoToken: "TEMPO-SECRET", TempoURL: ts.URL + "/4"})
	if err != nil {
		t.Fatal(err)
	}
	return c, jl, tl
}

func serve(routes map[string]string) func(rec, http.ResponseWriter) {
	return func(r rec, w http.ResponseWriter) {
		body, ok := routes[r.Method+" "+r.Path]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `{"errors":[{"message":"no route `+r.Method+" "+r.Path+`"}]}`)
			return
		}
		io.WriteString(w, body)
	}
}

func TestSearchWorklogsRequestShapeAndMapping(t *testing.T) {
	c, jl, tl := twoHosts(t, nil, serve(map[string]string{
		"POST /4/worklogs/search": raw(t, "t_wl_search"),
		"GET /4/work-attributes":  raw(t, "t_wattr"),
	}))
	ws, err := c.SearchWorklogs(client.WorklogQuery{From: "2026-12-01", To: "2026-12-09", AuthorIDs: []string{me}})
	if err != nil {
		t.Fatal(err)
	}
	if len(jl.reqs) != 0 {
		t.Errorf("Jira got %d requests", len(jl.reqs))
	}
	r := tl.reqs[0]
	if r.Method != "POST" || r.Path != "/4/worklogs/search" || r.RawQuery != "limit=1000&offset=0" {
		t.Errorf("request %s %s?%s", r.Method, r.Path, r.RawQuery)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer TEMPO-SECRET" {
		t.Errorf("auth %q", got)
	}
	want := map[string]any{"authorIds": []any{me}, "from": "2026-12-01", "to": "2026-12-09"}
	if got := r.json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body %v, want %v", got, want)
	}
	if len(ws) != 3 {
		t.Fatalf("%d worklogs", len(ws))
	}
	for i := 1; i < len(ws); i++ { // sorted by date, time, id
		a, b := ws[i-1], ws[i]
		if a.StartDate+a.StartTime > b.StartDate+b.StartTime {
			t.Errorf("not sorted: %v before %v", a.ID, b.ID)
		}
	}
	w := ws[0]
	if w.ID != 5141625 || w.IssueID != 239165 || w.Author != me || w.StartDate != "2026-12-01" || w.StartTime != "08:00:00" ||
		w.Seconds != 23400 || w.BillableSeconds != 23400 || !strings.HasPrefix(w.Comment, "**ACM-1**") ||
		w.Account != acctKey1 || w.AttrKey != "_Contract_" {
		t.Errorf("%+v", w)
	}
}

func TestSearchWorklogsSendsIssueIDsAndNeedsAnAuthor(t *testing.T) {
	c, _, tl := twoHosts(t, nil, serve(map[string]string{"POST /4/worklogs/search": `{"metadata":{"count":0},"results":[]}`}))
	if _, err := c.SearchWorklogs(client.WorklogQuery{From: "2026-12-01", To: "2026-12-02"}); err == nil ||
		!strings.Contains(err.Error(), "author") {
		t.Errorf("err = %v", err)
	}
	if len(tl.reqs) != 0 {
		t.Errorf("a search without author sent %d requests", len(tl.reqs))
	}
	ws, err := c.SearchWorklogs(client.WorklogQuery{From: "2026-12-01", To: "2026-12-02", AuthorIDs: []string{me}, IssueIDs: []int64{239165, 7}})
	if err != nil || len(ws) != 0 {
		t.Fatalf("%v %v", ws, err)
	}
	if got := tl.reqs[0].json(t)["issueIds"]; !reflect.DeepEqual(got, []any{float64(239165), float64(7)}) {
		t.Errorf("issueIds %v", got)
	}
	if len(tl.reqs) != 1 {
		t.Errorf("no worklog, so no work attribute lookup: %d requests", len(tl.reqs))
	}
}

// metadata.next (and self) point at another host in real responses. They must
// never be requested; the next page comes from offset/limit on the own base.
func TestSearchWorklogsPagesWithOffsetAndNeverFollowsNext(t *testing.T) {
	defer client.SetPageSize(2)()
	foreign, fl := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"results":[]}`) })
	page := func(ids ...int) string {
		var rs []string
		for _, id := range ids {
			rs = append(rs, `{"tempoWorklogId":`+strconv.Itoa(id)+`,"issue":{"id":1},"startDate":"2026-12-01","startTime":"0`+strconv.Itoa(id)+`:00:00","timeSpentSeconds":60,"author":{"accountId":"`+me+`"}}`)
		}
		return strings.Join(rs, ",")
	}
	var seen []string
	c, _, tl := twoHosts(t, nil, func(r rec, w http.ResponseWriter) {
		if r.Path == "/4/work-attributes" {
			io.WriteString(w, raw(t, "t_wattr"))
			return
		}
		seen = append(seen, r.RawQuery)
		next := `,"next":"` + foreign.URL + `/4/worklogs/search?offset=X"`
		switch r.RawQuery {
		case "limit=2&offset=0":
			io.WriteString(w, `{"self":"`+foreign.URL+`/x","metadata":{"count":2`+next+`},"results":[`+page(1, 2)+`]}`)
		case "limit=2&offset=2":
			io.WriteString(w, `{"metadata":{"count":2`+next+`},"results":[`+page(3, 4)+`]}`)
		default:
			io.WriteString(w, `{"metadata":{"count":1},"results":[`+page(5)+`]}`)
		}
	})
	ws, err := c.SearchWorklogs(client.WorklogQuery{From: "2026-12-01", To: "2026-12-09", AuthorIDs: []string{me}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 5 {
		t.Errorf("%d worklogs", len(ws))
	}
	if want := []string{"limit=2&offset=0", "limit=2&offset=2", "limit=2&offset=4"}; !reflect.DeepEqual(seen, want) {
		t.Errorf("queries %v", seen)
	}
	if len(fl.reqs) != 0 {
		t.Errorf("a foreign next/self URL was requested: %v", fl.paths())
	}
	for _, r := range tl.reqs {
		if strings.Contains(r.Header.Get("Authorization"), "JIRA") {
			t.Error("Jira credentials sent to Tempo")
		}
	}
}

func TestGetWorklog(t *testing.T) {
	c, _, _ := twoHosts(t, nil, serve(map[string]string{
		"GET /4/worklogs/5029122": raw(t, "t_wl_one"),
		"GET /4/work-attributes":  raw(t, "t_wattr"),
	}))
	w, err := c.GetWorklog(5029122)
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != 5029122 || w.Author != me || w.Account != acctKey1 || w.StartTime != "10:00:00" || w.IssueID != 239165 {
		t.Errorf("%+v", w)
	}
	_, err = c.GetWorklog(9)
	if err == nil || err.Error() != "tempo: worklog 9 not found" {
		t.Errorf("err = %v", err)
	}
}

func TestCreateWorklogBody(t *testing.T) {
	var got rec
	c, _, _ := twoHosts(t, nil, func(r rec, w http.ResponseWriter) {
		got = r
		io.WriteString(w, raw(t, "t_wl_one"))
	})
	b := 3600
	w, err := c.CreateWorklog(client.NewWorklog{IssueID: 239165, AuthorAccountID: me, StartDate: "2026-12-01", StartTime: "09:00:00",
		TimeSpentSeconds: 7200, BillableSeconds: &b, Description: "did x",
		Attributes: []client.Attribute{{Key: "_Contract_", Value: acctKey1}}})
	if err != nil || w.ID != 5029122 {
		t.Fatalf("%+v %v", w, err)
	}
	if got.Method != "POST" || got.Path != "/4/worklogs" || got.RawQuery != "" {
		t.Errorf("request %s %s?%s", got.Method, got.Path, got.RawQuery)
	}
	want := map[string]any{"issueId": float64(239165), "authorAccountId": me, "startDate": "2026-12-01", "startTime": "09:00:00",
		"timeSpentSeconds": float64(7200), "billableSeconds": float64(3600), "description": "did x",
		"attributes": []any{map[string]any{"key": "_Contract_", "value": acctKey1}}}
	if g := got.json(t); !reflect.DeepEqual(g, want) {
		t.Errorf("body %v\nwant %v", g, want)
	}
	// billableSeconds is left out when unset
	if _, err := c.CreateWorklog(client.NewWorklog{IssueID: 1, AuthorAccountID: me, StartDate: "2026-12-01", TimeSpentSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.json(t)["billableSeconds"]; ok {
		t.Errorf("body %s", got.Body)
	}
}

func TestUpdateWorklogSendsTheFullBodyBuiltFromTheRead(t *testing.T) {
	var puts []rec
	c, _, _ := twoHosts(t, nil, func(r rec, w http.ResponseWriter) {
		switch {
		case r.Method == "PUT":
			puts = append(puts, r)
			io.WriteString(w, raw(t, "t_wl_one"))
		case r.Path == "/4/work-attributes":
			io.WriteString(w, raw(t, "t_wattr"))
		default:
			io.WriteString(w, raw(t, "t_wl_one"))
		}
	})
	w, err := c.GetWorklog(5029122)
	if err != nil {
		t.Fatal(err)
	}
	w.Seconds, w.Account, w.Comment = 3600, "2000000002", ""
	w.Attrs = append(w.Attrs, client.Attribute{Key: "Other", Value: "keep"})
	body := w.WriteBody()
	body.IssueID = 5 // an update can't change the issue: never sent
	if err := c.UpdateWorklog(5029122, body); err != nil {
		t.Fatal(err)
	}
	p := puts[0]
	if p.Path != "/4/worklogs/5029122" {
		t.Errorf("path %s", p.Path)
	}
	want := map[string]any{"authorAccountId": me, "startDate": "2026-11-02", "startTime": "10:00:00",
		"timeSpentSeconds": float64(3600), "billableSeconds": float64(23400), "description": "",
		"attributes": []any{map[string]any{"key": "_Contract_", "value": "2000000002"}, map[string]any{"key": "Other", "value": "keep"}}}
	if g := p.json(t); !reflect.DeepEqual(g, want) {
		t.Errorf("body %v\nwant %v", g, want)
	}
}

func TestDeleteWorklog(t *testing.T) {
	c, _, tl := twoHosts(t, nil, func(r rec, w http.ResponseWriter) { w.WriteHeader(204) })
	if err := c.DeleteWorklog(42); err != nil {
		t.Fatal(err)
	}
	if r := tl.reqs[0]; r.Method != "DELETE" || r.Path != "/4/worklogs/42" || len(r.Body) != 0 || r.RawQuery != "" {
		t.Errorf("%+v", r)
	}
}

func TestSchedule(t *testing.T) {
	c, _, tl := twoHosts(t, nil, serve(map[string]string{"GET /4/user-schedule/" + me: raw(t, "t_sched_h")}))
	days, err := c.Schedule(me, "2026-12-24", "2026-12-27")
	if err != nil {
		t.Fatal(err)
	}
	if q := tl.reqs[0].RawQuery; q != "from=2026-12-24&to=2026-12-27" {
		t.Errorf("query %s", q)
	}
	if len(days) != 3 || days[0].Type != "HOLIDAY" || days[0].Holiday != "Company Christmas Eve" ||
		days[2].Type != "HOLIDAY_AND_NON_WORKING_DAY" || days[2].RequiredSeconds != 0 {
		t.Errorf("%+v", days)
	}
}

func TestApprovalFindsThePeriodFirst(t *testing.T) {
	c, _, tl := twoHosts(t, nil, serve(map[string]string{
		"GET /4/periods":                        raw(t, "t_periods"),
		"GET /4/timesheet-approvals/user/" + me: raw(t, "t_appr_wk"),
	}))
	a, err := c.Approval(me, "2026-12-09")
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.reqs) != 2 || tl.reqs[0].RawQuery != "from=2026-12-09&to=2026-12-09" ||
		tl.reqs[1].RawQuery != "from=2026-12-07&to=2026-12-13" {
		t.Errorf("requests %v %v", tl.paths(), tl.reqs)
	}
	if a.From != "2026-12-07" || a.To != "2026-12-13" || a.Status != "OPEN" || a.RequiredSeconds != 144000 || a.SpentSeconds != 57600 {
		t.Errorf("%+v", a)
	}
	if a.Raw["requiredSeconds"] != float64(144000) {
		t.Errorf("raw %v", a.Raw)
	}
}

func TestApprovalStatusAndNoPeriod(t *testing.T) {
	c, _, _ := twoHosts(t, nil, serve(map[string]string{
		"GET /4/periods":                        raw(t, "t_periods"),
		"GET /4/timesheet-approvals/user/" + me: raw(t, "t_appr_old"),
	}))
	if a, err := c.Approval(me, "2026-12-01"); err != nil || a.Status != "OPEN" && a.Status != "APPROVED" {
		t.Errorf("%+v %v", a, err)
	}
	if _, err := c.Approval(me, "2027-01-01"); err == nil || !strings.Contains(err.Error(), "no approval period contains 2027-01-01") {
		t.Errorf("err = %v", err)
	}
}

func TestAccountAttrKeyIsFoundByTypeAndCached(t *testing.T) {
	c, _, tl := twoHosts(t, nil, serve(map[string]string{"GET /4/work-attributes": `{"metadata":{"count":2},"results":[
		{"key":"Other","type":"INPUT_FIELD"},{"key":"_Renamed_","type":"ACCOUNT"}]}`}))
	for i := 0; i < 2; i++ {
		if k, err := c.AccountAttrKey(); err != nil || k != "_Renamed_" {
			t.Fatalf("%q %v", k, err)
		}
	}
	if len(tl.reqs) != 1 {
		t.Errorf("%d requests", len(tl.reqs))
	}
	c2, _, _ := twoHosts(t, nil, serve(map[string]string{"GET /4/work-attributes": `{"results":[{"key":"Other","type":"INPUT_FIELD"}]}`}))
	if _, err := c2.AccountAttrKey(); err == nil || !strings.Contains(err.Error(), "ACCOUNT") {
		t.Errorf("err = %v", err)
	}
}

func TestIssueInfosUsesOneBatchedSearch(t *testing.T) {
	var got rec
	c, _, tl := twoHosts(t, func(r rec, w http.ResponseWriter) {
		got = r
		io.WriteString(w, `{"issues":[{"id":"239165","key":"ACM-10003","fields":{"summary":"S1"}},{"id":"7","key":"ACM-7","fields":{"summary":"S7"}}],"isLast":true}`)
	}, nil)
	m, err := c.IssueInfos([]int64{239165, 7, 239165, 0})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "/rest/api/2/search/jql" {
		t.Errorf("path %s", got.Path)
	}
	b := got.json(t)
	if b["jql"] != "id in (239165,7)" || b["maxResults"] != float64(2) || !reflect.DeepEqual(b["fields"], []any{"summary"}) {
		t.Errorf("body %v", b)
	}
	if m[239165].Key != "ACM-10003" || m[7].Summary != "S7" || len(m) != 2 {
		t.Errorf("%v", m)
	}
	if len(tl.reqs) != 0 {
		t.Error("Tempo was called")
	}
	if m, err := c.IssueInfos(nil); err != nil || len(m) != 0 {
		t.Errorf("%v %v", m, err)
	}
}

// jiraWithAccountField serves the field list (the Forge Account field among
// others) and the issue of the fixture.
func jiraWithAccountField(t *testing.T, issueJSON string) func(rec, http.ResponseWriter) {
	return func(r rec, w http.ResponseWriter) {
		switch r.Path {
		case "/rest/api/2/field":
			io.WriteString(w, `[{"id":"customfield_10001","schema":{"custom":"com.atlassian.jira.plugin.system.customfieldtypes:float"}},
				{"id":"customfield_10079","schema":{"custom":"ari:cloud:ecosystem::extension/aaaa-1/bbbb-2/static/account"}}]`)
		case "/rest/api/2/issue/ACM-10003":
			io.WriteString(w, issueJSON)
		default:
			w.WriteHeader(404)
		}
	}
}

const issueWithAccount = `{"id":"239165","key":"ACM-10003","fields":{"summary":"Issue summary 1","project":{"id":"10015","key":"ACM"},
	"customfield_10079":{"id":5209,"value":"Account 1","optionProperties":{"name":"Account 1","id":5209,"status":"OPEN","global":false,"key":"1000000001"}}}}`

func TestTempoIssueReadsTheForgeAccountField(t *testing.T) {
	var issueReq rec
	jira := jiraWithAccountField(t, issueWithAccount)
	c, _, _ := twoHosts(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/rest/api/2/issue/ACM-10003" {
			issueReq = r
		}
		jira(r, w)
	}, nil)
	ti, err := c.TempoIssue("ACM-10003")
	if err != nil {
		t.Fatal(err)
	}
	if ti.ID != 239165 || ti.Key != "ACM-10003" || ti.Summary != "Issue summary 1" || ti.ProjectID != "10015" ||
		ti.Own == nil || ti.Own.Key != acctKey1 || ti.Own.Name != "Account 1" || !ti.Own.Selected {
		t.Errorf("%+v %+v", ti, ti.Own)
	}
	if f := issueReq.RawQuery; !strings.Contains(f, "fields=summary%2Cproject%2Ccustomfield_10079") {
		t.Errorf("query %s", f)
	}
	// the field is looked up once per run
	if _, err := c.TempoIssue("ACM-10003"); err != nil {
		t.Fatal(err)
	}
}

func TestTempoIssueWithoutAccountField(t *testing.T) {
	c, _, _ := twoHosts(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/rest/api/2/field" {
			io.WriteString(w, `[{"id":"summary","schema":{"type":"string"}}]`)
			return
		}
		io.WriteString(w, `{"id":"1","key":"ACM-1","fields":{"summary":"s","project":{"id":"10015"}}}`)
	}, nil)
	ti, err := c.TempoIssue("ACM-1")
	if err != nil || ti.Own != nil || ti.ProjectID != "10015" {
		t.Errorf("%+v %v", ti, err)
	}
}

func accountJSON(id int, key, status string) string {
	return `{"self":"https://api.eu.tempo.io/4/accounts/` + strconv.Itoa(id) + `","id":` + strconv.Itoa(id) + `,"key":"` + key +
		`","name":"Account ` + key + `","status":"` + status + `","global":false}`
}

func TestAccountsFromProjectLinksWithStatus(t *testing.T) {
	foreign, fl := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{}`) })
	c, _, tl := twoHosts(t, jiraWithAccountField(t, issueWithAccount), func(r rec, w http.ResponseWriter) {
		switch r.Path {
		case "/4/account-links/project/10015":
			// the account.self URLs point elsewhere: they are parsed for the id, never requested
			links := strings.ReplaceAll(raw(t, "t_acct_links"), "https://api.tempo.io", foreign.URL)
			io.WriteString(w, links)
		case "/4/accounts/5209":
			io.WriteString(w, accountJSON(5209, acctKey1, "OPEN"))
		case "/4/accounts/2976":
			io.WriteString(w, accountJSON(2976, "0000000009", "CLOSED"))
		case "/4/accounts/5182":
			io.WriteString(w, accountJSON(5182, "0000000003", "OPEN"))
		default:
			t.Errorf("unexpected Tempo request %s", r.Path)
			w.WriteHeader(404)
		}
	})
	ti, err := c.TempoIssue("ACM-10003")
	if err != nil {
		t.Fatal(err)
	}
	accts, err := c.Accounts(ti)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range accts {
		got = append(got, a.Key+":"+strconv.FormatBool(a.Selected)+":"+a.Status)
	}
	if want := []string{"0000000003:false:OPEN", "0000000009:false:CLOSED", "1000000001:true:OPEN"}; !reflect.DeepEqual(got, want) {
		t.Errorf("accounts %v, want %v", got, want)
	}
	if !c.IsClosedAccount("0000000009") {
		t.Error("closed linked account not tracked")
	}
	if len(fl.reqs) != 0 {
		t.Errorf("self URL requested: %v", fl.paths())
	}
	n := len(tl.reqs)
	if _, err := c.Accounts(ti); err != nil { // linked accounts are cached for the run
		t.Fatal(err)
	}
	if extra := len(tl.reqs) - n; extra != 1 { // only the links again: closed accounts are cached with their status
		t.Errorf("%d extra requests", extra)
	}
}

func TestAccountsAppendsTheIssuesOwnWhenNotLinked(t *testing.T) {
	c, _, _ := twoHosts(t, nil, serve(map[string]string{
		"GET /4/account-links/project/10015": `{"metadata":{"count":1},"results":[{"account":{"self":"https://api.eu.tempo.io/4/accounts/5182"}},{"account":{"self":"https://api.eu.tempo.io/4/accounts/abc"}}]}`,
		"GET /4/accounts/5182":               accountJSON(5182, "0000000003", "OPEN"),
	}))
	own := &client.Account{Key: "OWN", Name: "Own", Selected: true}
	accts, err := c.Accounts(client.TempoIssue{ProjectID: "10015", Own: own})
	if err != nil || len(accts) != 2 || accts[0].Key != "0000000003" || accts[1].Key != "OWN" || !accts[1].Selected {
		t.Errorf("%+v %v", accts, err)
	}
}

func TestTempoErrorBodiesAndMissingToken(t *testing.T) {
	c, _, _ := twoHosts(t, nil, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(400)
		io.WriteString(w, raw(t, "t_appr"))
	})
	_, err := c.Approval(me, "2026-12-09")
	if err == nil || !strings.Contains(err.Error(), "tempo: HTTP 400") {
		t.Errorf("err = %v", err)
	}
	jira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("Jira got %s", r.URL.Path) }))
	defer jira.Close()
	nc, _ := client.New(&config.Config{URL: jira.URL, APIURL: jira.URL, Email: "a@x", Token: "t"})
	if err := nc.RequireTempo(); err == nil || !strings.HasPrefix(err.Error(), "no Tempo token configured") {
		t.Errorf("err = %v", err)
	}
	if _, err := nc.SearchWorklogs(client.WorklogQuery{AuthorIDs: []string{me}}); err == nil || !strings.HasPrefix(err.Error(), "no Tempo token configured") {
		t.Errorf("err = %v", err)
	}
}

func TestAccountsListsAClosedOwnAccountUnselected(t *testing.T) {
	// the field's own copy says OPEN, Tempo says CLOSED: Tempo wins
	c, _, _ := twoHosts(t, jiraWithAccountField(t, issueWithAccount), serve(map[string]string{
		"GET /4/accounts/5209":               accountJSON(5209, acctKey1, "CLOSED"),
		"GET /4/account-links/project/10015": `{"results":[{"account":{"self":"https://x/4/accounts/5182"}}]}`,
		"GET /4/accounts/5182":               accountJSON(5182, "0000000003", "OPEN"),
	}))
	ti, err := c.TempoIssue("ACM-10003")
	if err != nil {
		t.Fatal(err)
	}
	accts, err := c.Accounts(ti)
	if err != nil || len(accts) != 2 || accts[0].Key != "0000000003" || accts[0].Selected ||
		accts[1].Key != acctKey1 || accts[1].Status != "CLOSED" || accts[1].Selected {
		t.Fatalf("%+v %v", accts, err)
	}
	if !c.IsClosedAccount(acctKey1) || c.IsClosedAccount("0000000003") {
		t.Error("closed accounts not tracked")
	}
}
