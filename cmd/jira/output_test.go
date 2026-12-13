package main

// Tests for output shaping: pruning, timestamps, wiki compaction, compound
// field rendering and the JSON edge cases. CLI-level tests use runCLI.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func unmarshal(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDateOnlyTrimsWholeTimestamps(t *testing.T) {
	cases := map[string]string{
		"2026-10-14T03:00:12.345+0200":              "2026-10-14",
		"2026-10-14T03:00:12+0200":                  "2026-10-14",
		"2026-10-14T03:00:12.345Z":                  "2026-10-14",
		"2026-10-14T03:00:12":                       "2026-10-14",
		"2026-10-14":                                "2026-10-14",
		"Page-load Time regression on PDP":          "Page-load Time regression on PDP",
		"2026-10-14T03:00Z backup failed on node 3": "2026-10-14T03:00Z backup failed on node 3",
		"2026-10-14T03:00:12.345+0200 and more":     "2026-10-14T03:00:12.345+0200 and more",
		"2026-13-45":                                "2026-13-45",
		"Open":                                      "Open",
	}
	for in, want := range cases {
		if got := date(in); got != want {
			t.Errorf("date(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssueListAndViewFieldsKeepPlainText(t *testing.T) {
	const summary = "Page-load Time regression on PDP"
	const desc = "2026-10-14T03:00Z backup failed on node 3"
	h := func(c call, w http.ResponseWriter) {
		if c.Method == "POST" {
			json.NewEncoder(w).Encode(map[string]any{"isLast": true, "issues": []any{
				map[string]any{"key": "ACM-1", "fields": map[string]any{"summary": summary, "description": desc}}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"key": "ACM-1", "fields": map[string]any{"summary": summary, "description": desc}})
	}
	out, _, err := runCLI(t, h, "issue", "list", "--jql", "project=ACM", "--fields", "summary,description")
	if err != nil {
		t.Fatal(err)
	}
	if want := "KEY\tsummary\tdescription\nACM-1\t" + summary + "\t" + desc; out != want {
		t.Fatalf("list = %q, want %q", out, want)
	}
	out, _, err = runCLI(t, h, "issue", "view", "ACM-1", "--fields", "summary,description")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Key: ACM-1\nsummary: " + summary + "\ndescription: " + desc; out != want {
		t.Fatalf("view = %q, want %q", out, want)
	}
}

func TestPruneShapes(t *testing.T) {
	user := `{"self":"u","accountId":"557058:aaa","accountType":"atlassian","emailAddress":"j@x","avatarUrls":{"a":"b"},"displayName":"John Doe","active":true,"timeZone":"Europe/Berlin","locale":"en_US"}`
	in := `{"id":"100","key":"K-1","self":"s","fields":{
		"summary":"s","updated":"2026-10-14T03:00:12.345+0200","duedate":"2026-10-20",
		"description":"line\r\n\r\n\r\n\r\n{color:#f00}red{color} {code:java|borderStyle=solid}x{code}",
		"assignee":` + user + `,"reporter":` + user + `,
		"status":{"self":"u","id":"3","name":"Open","description":"long text","iconUrl":"i","statusCategory":{"id":1}},
		"issuetype":{"id":"1","name":"Bug","description":"d","avatarId":10,"subtask":false},
		"priority":{"self":"u","iconUrl":"i","name":"High","id":"2"},
		"subtasks":[{"id":"101","key":"K-2","fields":{"summary":"sub","issuetype":{"id":"5","name":"Sub-task","subtask":true,"description":"x"}}}]}}`
	got, _ := encodeJSON(prune(unmarshal(t, in)))
	for _, bad := range []string{`"id":"100"`, `"id":"101"`, "emailAddress", "timeZone", `"active"`, "accountType", "locale", "long text", `"id":"3"`, `"id":"2"`, "avatarId", `"subtask":false`, `"description":"d"`, "\r"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s should have been pruned from %s", bad, got)
		}
	}
	for _, keep := range []string{`"key":"K-1"`, `"key":"K-2"`, `"accountId":"557058:aaa"`, `"displayName":"John Doe"`, `"name":"Open"`, `"name":"High"`,
		`"name":"Bug"`, `"subtask":true`, `"updated":"2026-10-14T03:00+0200"`, `"duedate":"2026-10-20"`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s missing from %s", keep, got)
		}
	}
	if !strings.Contains(got, `"description":"line\n\nred {code:java}x{code}"`) {
		t.Errorf("description not compacted: %s", got)
	}
	// A top-level user object (`me`) keeps its email address.
	me, _ := encodeJSON(prune(unmarshal(t, user)))
	if !strings.Contains(me, `"emailAddress":"j@x"`) || !strings.Contains(me, `"accountType":"atlassian"`) || !strings.Contains(me, `"timeZone"`) {
		t.Errorf("me lost user fields: %s", me)
	}
	// Field and transition IDs must survive (needed for --field and --to).
	ids, _ := encodeJSON(prune(unmarshal(t, `[{"fieldId":"customfield_1","name":"X","allowedValues":[{"id":"7","name":"a"}]},{"id":"31","name":"Done","to":{"name":"Closed"}}]`)))
	if !strings.Contains(ids, `"id":"7"`) || !strings.Contains(ids, `"id":"31"`) || !strings.Contains(ids, "customfield_1") {
		t.Errorf("ids pruned: %s", ids)
	}
}

func TestCompactWikiStyling(t *testing.T) {
	cases := []struct{ in, want string }{
		{"{code:java|borderStyle=solid}x{code}", "{code:java}x{code}"},
		{"{code:borderStyle=solid}x{code}", "{code}x{code}"},
		{"{code}x{code}", "{code}x{code}"},
		{"{noformat:borderStyle=solid|title=T}x{noformat}", "{noformat:title=T}x{noformat}"},
		{"{noformat:borderStyle=solid}x{noformat}", "{noformat}x{noformat}"},
		{"{code:title=Foo.java|borderStyle=solid}x{code}", "{code:title=Foo.java}x{code}"},
		{"{code:java|title=A.java|bgColor=#eee}x{code}", "{code:java|title=A.java}x{code}"},
		{"{color:#ff0000}red{color} text", "red text"},
		{"!x.png|thumbnail!", "!x.png!"},
		{"!x.png|width=100,height=50!", "!x.png!"},
		{"!x.png!", "!x.png!"},
		{"!image (11).png|width=401,height=148! !b.png|thumbnail!", "!image (11).png! !b.png!"},
		{"a\n\n \n\nb", "a\n\nb"},
		{"wow! a|b! ok", "wow! a|b! ok"},
		{"{panel:borderStyle=dashed|bgColor=#fff}\nx\n{panel}", "{panel}\nx\n{panel}"},
		{"{panel:title=X|borderStyle=solid}", "{panel:X}"},
		{"{panel:bgColor=#fff|title=X}", "{panel:X}"},
		{"{panel}", "{panel}"},
	}
	for _, c := range cases {
		if got := compactWiki(c.in); got != c.want {
			t.Errorf("compactWiki(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFlatCompound(t *testing.T) {
	jd := map[string]any{"accountId": "557058:aaa", "displayName": "John Doe", "emailAddress": "j@x", "active": true}
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"comments", unmarshal(t, `{"total":2,"comments":[
			{"author":{"accountId":"557058:aaa","displayName":"John Doe","active":true},"body":"first\r\n\r\n\r\n\r\nsecond","created":"2026-10-14T03:00:12.345+0200","updateAuthor":{"accountId":"557058:aaa","displayName":"John Doe"}},
			{"author":{"accountId":"557058:bbb","displayName":"bob"},"body":"{color:red}hi{color}","created":"2026-10-15T10:00:00.000+0200"}]}`),
			"John Doe 2026-10-14: first\n\nsecond\nbob 2026-10-15: hi"},
		{"no comments", unmarshal(t, `{"total":0,"comments":[]}`), ""},
		{"links", unmarshal(t, `[
			{"type":{"name":"Blocks","inward":"is blocked by","outward":"blocks"},"outwardIssue":{"key":"K-2","fields":{"summary":"Other","status":{"name":"Open"},"priority":{"name":"High"}}}},
			{"type":{"name":"Blocks","inward":"is blocked by","outward":"blocks"},"inwardIssue":{"key":"K-3","fields":{"summary":"Third","status":{"name":"Done"}}}}]`),
			"blocks K-2 [Open] Other\nis blocked by K-3 [Done] Third"},
		{"attachments", unmarshal(t, `[{"filename":"a.png","size":512},{"filename":"b.zip","size":1572864},{"filename":"c.txt","size":2048}]`),
			"a.png (512B)\nb.zip (1.5MB)\nc.txt (2KB)"},
		{"subtasks", unmarshal(t, `[{"key":"K-4","fields":{"summary":"Sub","status":{"name":"To Do"}}}]`), "K-4 [To Do] Sub"},
		{"worklog", unmarshal(t, `{"worklogs":[{"author":{"accountId":"557058:aaa","displayName":"John Doe"},"timeSpent":"2h","started":"2026-10-14T08:00:00.000+0200"}]}`), "John Doe 2h 2026-10-14"},
		{"user", jd, "John Doe"},
		{"users", []any{jd, map[string]any{"accountId": "557058:bbb", "displayName": "Bob"}}, "John Doe,Bob"},
		{"project is not a user", map[string]any{"name": "Acm", "displayName": "x"}, "x"},
		{"a Server-shaped user is not recognised", map[string]any{"name": "jdoe", "displayName": "J", "key": "JIRAUSER1"}, "J"},
		{"unknown compound", map[string]any{"x": map[string]any{"self": "u", "y": 1.0}}, `{"x":{"y":1}}`},
	}
	for _, c := range cases {
		if got := flat(c.in); got != c.want {
			t.Errorf("%s: flat = %q, want %q", c.name, got, c.want)
		}
	}
	parent := unmarshal(t, `{"key":"K-1","fields":{"summary":"Epic","status":{"name":"Open"}}}`)
	if got := flatField("parent", parent); got != "K-1 Epic" {
		t.Errorf("parent = %q", got)
	}
}

func TestIssueViewDefaultShowsParentSubtasksLinks(t *testing.T) {
	body := `{"key":"ACM-5","fields":{"summary":"S","status":{"name":"Open"},
		"parent":{"key":"ACM-1","fields":{"summary":"Epic","status":{"name":"Open"}}},
		"subtasks":[{"key":"ACM-6","fields":{"summary":"Sub","status":{"name":"To Do"}}}],
		"issuelinks":[{"type":{"outward":"blocks","inward":"is blocked by"},"outwardIssue":{"key":"ACM-7","fields":{"summary":"Other","status":{"name":"Done"}}}}]}}`
	out, calls, err := runCLI(t, okJSON(body), "issue", "view", "ACM-5")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"parent", "subtasks", "issuelinks"} {
		if !strings.Contains(calls[0].RawQuery, f) {
			t.Errorf("fields query %q lacks %s", calls[0].RawQuery, f)
		}
	}
	for _, want := range []string{"Parent: ACM-1 Epic\n", "Subtasks:\n  ACM-6 [To Do] Sub\n", "Links:\n  blocks ACM-7 [Done] Other"} {
		if !strings.Contains(out, want) {
			t.Errorf("view lacks %q:\n%s", want, out)
		}
	}
	// Empty values print nothing.
	out, _, err = runCLI(t, okJSON(`{"key":"ACM-5","fields":{"summary":"S","subtasks":[],"issuelinks":[]}}`), "issue", "view", "ACM-5")
	if err != nil || strings.Contains(out, "Subtasks") || strings.Contains(out, "Links") || strings.Contains(out, "Parent") {
		t.Errorf("empty fields printed: %q %v", out, err)
	}
}

func TestIssueFieldsAllowedValuesNotCapped(t *testing.T) {
	var vals []any
	var names []string
	for i := 0; i < 30; i++ {
		n := fmt.Sprintf("v%d", i)
		vals = append(vals, map[string]any{"id": fmt.Sprint(i), "value": n})
		names = append(names, n)
	}
	h := func(c call, w http.ResponseWriter) {
		if strings.HasSuffix(c.Path, "/issuetypes") {
			json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{map[string]any{"id": "1", "name": "Bug"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{
			map[string]any{"fieldId": "customfield_1", "name": "Sel", "schema": map[string]any{"type": "option"}, "allowedValues": vals}}})
	}
	out, _, err := runCLI(t, h, "issue", "fields", "--project", "ACM", "--type", "Bug")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, strings.Join(names, "|")) {
		t.Fatalf("allowed values capped: %s", out)
	}
}

func TestJSONEmptyListsPrintAsArrays(t *testing.T) {
	typesAndNone := func(c call, w http.ResponseWriter) {
		if strings.HasSuffix(c.Path, "/issuetypes") {
			json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{map[string]any{"id": "1", "name": "Bug"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"isLast": true, "values": []any{
			map[string]any{"fieldId": "labels", "name": "Labels", "required": false}}})
	}
	for _, tc := range []struct {
		name string
		h    func(call, http.ResponseWriter)
		args []string
	}{
		{"board", okJSON(`{"isLast":true,"values":[]}`), []string{"board", "list"}},
		{"transitions", okJSON(`{"transitions":[]}`), []string{"issue", "transition", "K-1"}},
		{"fields", typesAndNone, []string{"issue", "fields", "--project", "ACM", "--type", "Bug", "--required"}},
	} {
		for _, flag := range []string{"--json", "--raw"} {
			out, _, err := runCLI(t, tc.h, append(tc.args, flag)...)
			if err != nil || out != "[]" {
				t.Errorf("%s %s: out %q err %v, want []", tc.name, flag, out, err)
			}
		}
	}
	// A non-empty list is unaffected, and a fully pruned object stays {}.
	out, _, _ := runCLI(t, okJSON(`{"isLast":true,"values":[{"id":1,"name":"B"}]}`), "board", "list", "--json")
	if out != `[{"id":1,"name":"B"}]` {
		t.Errorf("board list = %q", out)
	}
	// A search with no matches keeps its issues array.
	out, _, err := runCLI(t, okJSON(`{"isLast":true,"issues":[]}`), "issue", "list", "--jql", "x", "--json")
	if err != nil || out != `{"issues":[]}` {
		t.Errorf("empty issue list = %q, err %v", out, err)
	}
	out, _, err = runCLI(t, okJSON(`{"isLast":true,"issues":[]}`), "issue", "list", "--jql", "x", "--raw")
	if err != nil || out != `{"issues":[]}` {
		t.Errorf("empty issue list --raw = %q, err %v", out, err)
	}
}

func TestJSONLiteralHTMLAndRawUntrimmed(t *testing.T) {
	body := `{"key":"K-1","id":"9","self":"s","fields":{"summary":"a < b && c > d","updated":"2026-10-14T03:00:12.345+0200"}}`
	out, _, err := runCLI(t, okJSON(body), "issue", "view", "K-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"fields":{"summary":"a < b && c > d","updated":"2026-10-14T03:00+0200"},"key":"K-1"}`; out != want {
		t.Fatalf("json = %s\nwant %s", out, want)
	}
	out, _, err = runCLI(t, okJSON(body), "issue", "view", "K-1", "--raw")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id":"9"`, `"self":"s"`, "2026-10-14T03:00:12.345+0200", "a < b && c > d"} {
		if !strings.Contains(out, want) {
			t.Errorf("raw lacks %s: %s", want, out)
		}
	}
}

// fakeSearch builds a realistic search response: Jira returns id/self/expand
// on each issue and full user, status and issuetype objects.
func fakeSearch(n int) map[string]any {
	user := func(i int) map[string]any {
		return map[string]any{"self": "https://j/rest/api/2/user?accountId=u", "accountId": fmt.Sprintf("557058:%d", i),
			"accountType": "atlassian", "locale": "en_US", "emailAddress": fmt.Sprintf("user%d@example.com", i),
			"avatarUrls":  map[string]any{"48x48": "https://j/avatar/48", "24x24": "https://j/avatar/24", "16x16": "https://j/avatar/16", "32x32": "https://j/avatar/32"},
			"displayName": fmt.Sprintf("User Number %d", i), "active": true, "timeZone": "Europe/Berlin"}
	}
	var issues []any
	for i := 1; i <= n; i++ {
		issues = append(issues, map[string]any{"expand": "operations,versionedRepresentations", "id": fmt.Sprint(200000 + i),
			"self": "https://j/rest/api/2/issue/200", "key": fmt.Sprintf("ACM-%d", i), "fields": map[string]any{
				"summary":  fmt.Sprintf("Fix the thing number %d", i),
				"assignee": user(i),
				"status": map[string]any{"self": "https://j/rest/api/2/status/3", "description": "This issue is being actively worked on at the moment by the assignee.",
					"iconUrl": "https://j/images/icons/statuses/inprogress.png", "name": "In Progress", "id": "3",
					"statusCategory": map[string]any{"self": "https://j/rest/api/2/statuscategory/4", "id": 4, "key": "indeterminate", "colorName": "yellow", "name": "In Progress"}},
				"issuetype": map[string]any{"self": "https://j/rest/api/2/issuetype/1", "id": "1", "description": "A problem which impairs or prevents the functions of the product.",
					"iconUrl": "https://j/icon", "name": "Bug", "subtask": false, "avatarId": 10303},
				"updated": "2026-10-14T03:00:12.345+0200"}})
	}
	return map[string]any{"expand": "schema,names", "startAt": 0, "maxResults": 50, "isLast": true, "issues": issues}
}

func TestIssueListJSONSize(t *testing.T) {
	body, _ := json.Marshal(fakeSearch(5))
	raw, _, err := runCLI(t, okJSON(string(body)), "issue", "list", "--jql", "project=ACM", "--fields", "summary,assignee,status,issuetype,updated", "--raw")
	if err != nil {
		t.Fatal(err)
	}
	pruned, _, err := runCLI(t, okJSON(string(body)), "issue", "list", "--jql", "project=ACM", "--fields", "summary,assignee,status,issuetype,updated", "--json")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("issue list --json, 5 issues: raw %d bytes, pruned %d bytes: %s", len(raw), len(pruned), pruned)
	if len(pruned)*2 > len(raw) {
		t.Fatalf("pruned output (%d) should be well under half of raw (%d)", len(pruned), len(raw))
	}
	if strings.Contains(pruned, "emailAddress") || strings.Contains(pruned, "accountType") || strings.Contains(pruned, "avatarId") {
		t.Fatalf("noise left: %s", pruned)
	}
}

func TestCompactWikiKeepsNonImageText(t *testing.T) {
	for _, in := range []string{
		"if [ ! -f a.txt ]; then cat a.txt|sort; fi; echo done!",
		"|Done! see log.txt|ok!|",
	} {
		if got := compactWiki(in); got != in {
			t.Errorf("compactWiki(%q) = %q, want unchanged", in, got)
		}
	}
	if got := compactWiki("!http://x/y.png|width=300,height=200!"); got != "!http://x/y.png!" {
		t.Errorf("url image: %q", got)
	}
}

func TestCompactWikiCodeBlocksVerbatim(t *testing.T) {
	cases := []struct{ in, want string }{
		{"{code}\nsee {color:red} here  \n\n\n\nx!a.png|b!\n{code}", "{code}\nsee {color:red} here  \n\n\n\nx!a.png|b!\n{code}"},
		{"{color:red}a{color}\n{code:bash|bgColor=#eee}\n{panel:x=y} \n{code}\n\n\n\n{noformat}{color}{noformat}", "a\n{code:bash}\n{panel:x=y} \n{code}\n\n{noformat}{color}{noformat}"},
		{"x {color:red}\n{code}\n{color:red}  \n\n\n", "x\n{code}\n{color:red}  \n\n\n"}, // unclosed: rest untouched
	}
	for _, c := range cases {
		if got := compactWiki(c.in); got != c.want {
			t.Errorf("compactWiki(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCompactWikiPanelKeepsLabel(t *testing.T) {
	cases := []struct{ in, want string }{
		{"{panel:Notes|bgColor=#eee}", "{panel:Notes}"},
		{"{panel:title=Notes|bgColor=#eee}", "{panel:Notes}"},
		{"{panel:Notes}", "{panel:Notes}"},
	}
	for _, c := range cases {
		if got := compactWiki(c.in); got != c.want {
			t.Errorf("compactWiki(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPruneStripsUserNoiseUnderAnyKey(t *testing.T) {
	in := `{"customfield_10100":{"accountId":"557058:e","accountType":"atlassian","displayName":"E","emailAddress":"e@x","timeZone":"Z","active":true,"locale":"en_US"}}`
	got, _ := encodeJSON(prune(unmarshal(t, in)))
	if want := `{"customfield_10100":{"accountId":"557058:e","displayName":"E"}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// top-level user (me) keeps everything
	me, _ := encodeJSON(prune(unmarshal(t, `{"accountId":"557058:e","displayName":"E","emailAddress":"e@x","active":true}`)))
	if !strings.Contains(me, "emailAddress") || !strings.Contains(me, `"active":true`) {
		t.Errorf("me pruned: %s", me)
	}
	// an issue stays an issue
	is, _ := encodeJSON(prune(unmarshal(t, `{"links":[{"key":"A-1","fields":{"summary":"s"}}]}`)))
	if !strings.Contains(is, `"key":"A-1"`) {
		t.Errorf("issue lost key: %s", is)
	}
}

func TestHumanSizeBoundaries(t *testing.T) {
	for n, want := range map[float64]string{
		1023: "1023B", 1024: "1KB", 1048575: "1MB", 1048576: "1MB", 1024*1024 - 40: "1MB",
		1536: "1.5KB", 1073741823: "1GB", 5 * 1024 * 1024 * 1024 * 1024: "5120GB",
	} {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%v) = %q, want %q", n, got, want)
		}
	}
}

func TestCompoundListWithLeadingNull(t *testing.T) {
	links := `[null,{"type":{"outward":"blocks"},"outwardIssue":{"key":"A-1","fields":{"summary":"s"}}},{"type":{"outward":"blocks"},"outwardIssue":{"key":"A-2","fields":{"summary":"t"}}}]`
	if got, want := flat(unmarshal(t, links)), "blocks A-1 s\nblocks A-2 t"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFlatJSONFallbackNoHTMLEscape(t *testing.T) {
	if got, want := flat(unmarshal(t, `{"a":"x<y&z>"}`)), `{"a":"x<y&z>"}`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

const commentsIssue = `{"key":"K-1","fields":{"summary":"S","comment":{"comments":[
 {"author":{"accountId":"557058:a","displayName":"A"},"created":"2026-10-14T10:00:00.000+0200","body":"x\n\ny"},
 {"author":{"accountId":"557058:b","displayName":"B"},"created":"2026-10-15T10:00:00.000+0200","body":"z"}]}}}`

func TestIssueViewFieldsIndentsEntries(t *testing.T) {
	h := func(c call, w http.ResponseWriter) { fmt.Fprint(w, commentsIssue) }
	out, _, err := runCLI(t, h, "issue", "view", "K-1", "--fields", "comment,summary")
	want := "Key: K-1\ncomment:\n  A 2026-10-14: x\n\n    y\n  B 2026-10-15: z\nsummary: S"
	if err != nil || out != want {
		t.Errorf("out %q err %v, want %q", out, err, want)
	}
}

func TestIssueListFieldsJoinsEntries(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		fmt.Fprint(w, `{"isLast":true,"issues":[`+commentsIssue+`]}`)
	}
	out, _, err := runCLI(t, h, "issue", "list", "--jql", "x", "--fields", "comment")
	want := "KEY\tcomment\nK-1\tA 2026-10-14: x y | B 2026-10-15: z"
	if err != nil || out != want {
		t.Errorf("out %q err %v, want %q", out, err, want)
	}
}

func TestIssueViewCommentAttachmentLine(t *testing.T) {
	body := `{"key":"ACM-5","fields":{"summary":"S","description":"Desc",
		"comment":{"comments":[{"body":"SECRET BODY","author":{"displayName":"A"}}],"maxResults":1,"startAt":0,"total":7},
		"attachment":[{"id":"1","filename":"a.txt"},{"id":"2","filename":"b.txt"}]}}`
	errb := captureStderr(t)
	out, calls, err := runCLI(t, okJSON(body), "issue", "view", "ACM-5")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"comment", "attachment"} {
		if !strings.Contains(calls[0].RawQuery, f) {
			t.Errorf("fields query %q lacks %s", calls[0].RawQuery, f)
		}
	}
	// total (7) wins over the one embedded comment
	want := "note: comments: 7, attachments: 2 (jira issue comment ACM-5, jira issue attachments ACM-5)\n"
	if errb.String() != want || out != "Key: ACM-5\nSummary: S\n\nDesc" || strings.Contains(out, "SECRET BODY") {
		t.Errorf("view:\n%q\nstderr %q", out, errb.String())
	}
	// absent when both counts are zero
	out, _, err = runCLI(t, okJSON(`{"key":"ACM-5","fields":{"summary":"S","comment":{"comments":[],"total":0},"attachment":[]}}`), "issue", "view", "ACM-5")
	if err != nil || strings.Contains(out, "comments:") {
		t.Errorf("line printed for zero counts: %q %v", out, err)
	}
}

func TestIssueViewDefaultJSONCounts(t *testing.T) {
	body := `{"key":"ACM-5","fields":{"summary":"S",
		"comment":{"comments":[{"body":"SECRET BODY"}],"total":7},
		"attachment":[{"id":"1","filename":"a.txt"}]}}`
	out, _, err := runCLI(t, okJSON(body), "issue", "view", "ACM-5", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "SECRET BODY") || strings.Contains(out, "a.txt") || !strings.Contains(out, `"commentCount":7`) || !strings.Contains(out, `"attachmentCount":1`) {
		t.Errorf("json: %s", out)
	}
	out, _, err = runCLI(t, okJSON(`{"key":"ACM-5","fields":{"summary":"S","comment":{"comments":[],"total":0},"attachment":[]}}`), "issue", "view", "ACM-5", "--json")
	if err != nil || strings.Contains(out, "Count") {
		t.Errorf("zero counts in json: %q %v", out, err)
	}
	// --raw sends no fields and keeps Jira's body
	out, calls, err := runCLI(t, okJSON(body), "issue", "view", "ACM-5", "--raw")
	if err != nil || calls[0].RawQuery != "" && strings.Contains(calls[0].RawQuery, "fields") || !strings.Contains(out, "SECRET BODY") {
		t.Errorf("raw: %q %q %v", calls[0].RawQuery, out, err)
	}
}
