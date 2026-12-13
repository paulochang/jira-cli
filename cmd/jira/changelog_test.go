package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// clFake serves n changelog entries, oldest first: entry i (1-based) is on
// 2026-11-<i> (days 1..28, then December) by Ana Lima; odd entries change
// status, even ones assignee, every 7th also a long description.
func clFake(n int) func(call, http.ResponseWriter) {
	entry := func(i int) string {
		day := fmt.Sprintf("2026-11-%02d", i)
		if i > 28 {
			day = fmt.Sprintf("2026-12-%02d", i-28)
		}
		items := `{"field":"status","fieldId":"status","from":"1","fromString":"A` + strconv.Itoa(i) + `","to":"2","toString":"B` + strconv.Itoa(i) + `"}`
		if i%2 == 0 {
			items = `{"field":"assignee","fieldId":"assignee","from":"` + acct1 + `","fromString":"Ana Lima","to":null,"toString":null}`
		}
		if i%7 == 0 {
			items += `,{"field":"description","fieldId":"description","from":null,"fromString":"` + strings.Repeat("x", 100) + `","to":null,"toString":"new"}`
		}
		return `{"id":"` + strconv.Itoa(1000+i) + `","author":{"accountId":"` + acct1 + `","displayName":"Ana Lima"},"created":"` + day + `T09:15:00.000+0100","items":[` + items + `]}`
	}
	return func(c call, w http.ResponseWriter) {
		if c.Path == "/rest/api/2/myself" {
			w.Write([]byte(`{"accountId":"` + acct1 + `","displayName":"Ana Lima","timeZone":"Europe/Lisbon"}`))
			return
		}
		q := parseQuery(c.RawQuery)
		start, _ := strconv.Atoi(q["startAt"])
		max, _ := strconv.Atoi(q["maxResults"])
		var vals []string
		for i := start + 1; i <= n && len(vals) < max; i++ {
			vals = append(vals, entry(i))
		}
		fmt.Fprintf(w, `{"values":[%s],"isLast":%v,"maxResults":%d,"startAt":%d,"total":%d,"self":"http://elsewhere/x","nextPage":"http://elsewhere/y"}`,
			strings.Join(vals, ","), start+len(vals) >= n, max, start, n)
	}
}

func parseQuery(s string) map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Split(s, "&") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestChangelogNewestNPaging(t *testing.T) {
	out, errOut, calls, code := runAtt(t, clFake(50), "issue", "changelog", "ACM-1", "--limit", "3")
	lines := strings.Split(out, "\n")
	// entries 48..50 (49 also changes the description), oldest first
	if code != 0 || len(lines) != 4 || !strings.HasSuffix(lines[0], "Ana Lima: assignee Ana Lima → -") ||
		!strings.Contains(lines[1], "status A49 → B49") || !strings.Contains(lines[3], "2026-12-22") {
		t.Errorf("code %d, out:\n%s", code, out)
	}
	if len(calls) != 2 || calls[0].RawQuery != "maxResults=0&startAt=0" || calls[1].RawQuery != "maxResults=3&startAt=47" {
		t.Errorf("calls = %+v", calls)
	}
	for _, c := range calls {
		if c.Path != "/rest/api/2/issue/ACM-1/changelog" {
			t.Errorf("unexpected request %s", c.Path)
		}
	}
	if errOut != "note: 1 values cut to 80 chars; --json shows them whole\nmore: showing 3 of 50; --limit N for more, --limit 0 for all\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestChangelogAllAndNoHint(t *testing.T) {
	out, errOut, calls, code := runAtt(t, clFake(5), "issue", "changelog", "ACM-1")
	if code != 0 || strings.Count(out, "\n") != 4 || errOut != "" || len(calls) != 2 {
		t.Errorf("code %d, stderr %q, calls %d, out:\n%s", code, errOut, len(calls), out)
	}
	if !strings.HasPrefix(out, "2026-11-01 Ana Lima: status A1 → B1\n") {
		t.Errorf("not oldest first:\n%s", out)
	}
	out, errOut, calls, _ = runAtt(t, clFake(250), "issue", "changelog", "ACM-1", "--limit", "0")
	if strings.Count(out, "\n") < 249 || errOut != "note: 35 values cut to 80 chars; --json shows them whole\n" || len(calls) != 4 { // probe + 100 + 100 + 50
		t.Errorf("stderr %q, calls %d", errOut, len(calls))
	}
}

func TestChangelogFieldFilter(t *testing.T) {
	out, errOut, _, code := runAtt(t, clFake(50), "issue", "changelog", "ACM-1", "--field", "STATUS", "--limit", "2")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "status A47 → B47") || !strings.Contains(lines[1], "status A49 → B49") {
		t.Errorf("out:\n%s", out)
	}
	// filtered: the total says nothing, so the hint has none
	if errOut != "more: showing 2, more exist; --limit N for more, --limit 0 for all\n" {
		t.Errorf("stderr = %q", errOut)
	}
	// two fields, one of them an id, and only the matching items are shown
	out, _, _, _ = runAtt(t, clFake(14), "issue", "changelog", "ACM-1", "--field", "description", "--field", "assignee", "--limit", "0")
	if strings.Contains(out, "status") || strings.Count(out, "description") != 2 || strings.Count(out, "assignee") != 7 {
		t.Errorf("out:\n%s", out)
	}
	// nothing matches: nothing printed, "no results", no more hint
	out, errOut, _, code = runAtt(t, clFake(5), "issue", "changelog", "ACM-1", "--field", "labels")
	if code != 0 || out != "" || errOut != "no results\n" {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestChangelogSince(t *testing.T) {
	// entries 29..31 are 2026-12-01..03; --since uses the Lisbon zone (UTC+0 in
	// winter), so 09:15+0100 on 12-01 is 08:15 local on that day
	out, errOut, calls, code := runAtt(t, clFake(31), "issue", "changelog", "ACM-1", "--since", "2026-12-02")
	lines := strings.Split(out, "\n")
	if code != 0 || len(lines) != 2 || !strings.HasPrefix(lines[0], "2026-12-02 ") || !strings.HasPrefix(lines[1], "2026-12-03 ") {
		t.Errorf("code %d, out:\n%s", code, out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q", errOut)
	}
	var tz bool
	for _, c := range calls {
		tz = tz || c.Path == "/rest/api/2/myself"
	}
	if !tz {
		t.Error("the time zone was not read from myself")
	}
	// limit hit while older entries still match the bound: the hint says so
	_, errOut, _, _ = runAtt(t, clFake(31), "issue", "changelog", "ACM-1", "--since", "2026-12-01", "--limit", "2")
	if errOut != "more: showing 2, more exist; --limit N for more, --limit 0 for all\n" {
		t.Errorf("stderr = %q", errOut)
	}
	_, _, _, code = runAtt(t, clFake(3), "issue", "changelog", "ACM-1", "--since", "12/01")
	if code != 2 {
		t.Errorf("bad --since: code %d", code)
	}
}

func TestChangelogLongValueCut(t *testing.T) {
	out, _, _, _ := runAtt(t, clFake(7), "issue", "changelog", "ACM-1", "--field", "description")
	want := "2026-11-07 Ana Lima: description " + strings.Repeat("x", 79) + "… → new"
	if out != want {
		t.Errorf("out %q\nwant %q", out, want)
	}
}

func TestChangelogJSONAndRaw(t *testing.T) {
	out, errOut, _, code := runAtt(t, clFake(8), "issue", "changelog", "ACM-1", "--json", "--limit", "2")
	var list []struct {
		Created  string `json:"created"`
		Author   string `json:"author"`
		AuthorID string `json:"authorId"`
		Items    []struct {
			Field, From, To, FromID, ToID string
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || len(list) != 2 {
		t.Fatalf("%v: %s", err, out)
	}
	if list[0].Author != "Ana Lima" || list[0].AuthorID != acct1 || !strings.HasPrefix(list[0].Created, "2026-11-07") ||
		len(list[0].Items) != 2 || list[0].Items[0].Field != "status" || list[0].Items[0].From != "A7" || list[0].Items[0].FromID != "1" {
		t.Errorf("entry = %+v", list[0])
	}
	if strings.Contains(out, "null") || strings.Contains(out, `"to":""`) {
		t.Errorf("not pruned: %s", out)
	}
	if !strings.HasPrefix(errOut, "more: showing 2 of 8;") || strings.Count(out, "\n") != 0 {
		t.Errorf("stderr %q, stdout lines %d", errOut, strings.Count(out, "\n"))
	}
	out, _, _, _ = runAtt(t, clFake(8), "issue", "changelog", "ACM-1", "--raw", "--limit", "1", "--field", "description")
	if !strings.Contains(out, strings.Repeat("x", 100)) || !strings.Contains(out, `"id":"1007"`) || !strings.Contains(out, `"from":null`) {
		t.Errorf("raw: %s", out)
	}
	out, _, _, _ = runAtt(t, clFake(0), "issue", "changelog", "ACM-1", "--json")
	if out != "[]" {
		t.Errorf("empty = %q", out)
	}
}

func TestChangelogUsage(t *testing.T) {
	for _, args := range [][]string{{"issue", "changelog"}, {"issue", "changelog", "A-1", "--limit", "-1"}} {
		if _, _, _, code := runAtt(t, clFake(1), args...); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
}
