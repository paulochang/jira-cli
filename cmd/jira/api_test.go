package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// runAPI is runCLI that also returns what went to stderr (hints, not errors).
func runAPI(t *testing.T, h func(call, http.ResponseWriter), args ...string) (string, string, []call, error) {
	t.Helper()
	var b bytes.Buffer
	old := stderr
	stderr = &b
	defer func() { stderr = old }()
	out, calls, err := runCLI(t, h, args...)
	return out, b.String(), calls, err
}

func TestAPIPath(t *testing.T) {
	ok := []struct{ in, path, query string }{
		{"/rest/api/2/myself", "/rest/api/2/myself", ""},
		{"rest/api/2/myself", "/rest/api/2/myself", ""},
		{"/rest/api/2/issue/ACM-1/comment?maxResults=5&startAt=2", "/rest/api/2/issue/ACM-1/comment", "maxResults=5&startAt=2"},
		{"/rest/api/2/user%20x/a+b", "/rest/api/2/user%20x/a+b", ""},
		{"/rest/api/2/search/jql?jql=project = ACM AND key=ACM-1&fields=summary", "/rest/api/2/search/jql", "fields=summary&jql=project+%3D+ACM+AND+key%3DACM-1"},
	}
	for _, c := range ok {
		p, q, err := apiPath(c.in)
		if err != nil || p != c.path || q.Encode() != c.query {
			t.Errorf("apiPath(%q) = %q, %q, %v; want %q, %q", c.in, p, q.Encode(), err, c.path, c.query)
		}
	}
	bad := []string{
		"", "/", "/rest", "/rest/", "/api/2/myself", "https://x.test/rest/api/2/myself", "//x.test/rest/api/2/a",
		"mailto:x/rest/", "/rest/api/2/../x", "/rest/api/2/./x", "/rest/api/2//x", "/rest/api/2/x/",
		"/rest/api/2/%2e%2e/x", "/rest/api/2/%2E/x", "/rest/api/2/a%2fb", "/rest/api/2/a%2Fb", "/rest/api/2/a%5Cb",
		`/rest/api/2/a\b`, "/rest/api/2/a#b", "/rest/api/2/a\nb", "/rest/api/2/a\x00b", "/rest/api/2/a%00b",
		"/rest/api/2/a%zz", "/rest/api/2/a?x=1;y=2",
	}
	for _, in := range bad {
		_, _, err := apiPath(in)
		var ue usageError
		if err == nil || !errors.As(err, &ue) {
			t.Errorf("apiPath(%q) err = %v, want a usage error", in, err)
		}
	}
}

func TestAPIGetRejectedPathMakesNoRequest(t *testing.T) {
	_, _, calls, err := runAPI(t, okJSON(`{}`), "api", "get", "https://evil.test/rest/api/2/myself")
	var ue usageError
	if !errors.As(err, &ue) || len(calls) != 0 {
		t.Fatalf("err %v, calls %d", err, len(calls))
	}
}

func TestAPIGetGatewayBaseAndQuery(t *testing.T) {
	primeRun = func(u string) { os.Setenv("JIRA_API_URL", u+"/ex/jira/abc") }
	out, _, calls, err := runAPI(t, okJSON(`{"accountId":"a1","self":"http://x","avatarUrls":{"48x48":"u"},"displayName":"Me"}`),
		"api", "get", "/rest/api/2/search/jql?jql=project = ACM ORDER BY key&fields=summary")
	if err != nil || len(calls) != 1 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
	c := calls[0]
	q, _ := url.ParseQuery(c.RawQuery)
	if c.Method != "GET" || c.Path != "/ex/jira/abc/rest/api/2/search/jql" || q.Get("jql") != "project = ACM ORDER BY key" || q.Get("fields") != "summary" {
		t.Fatalf("request = %s %s ?%s", c.Method, c.Path, c.RawQuery)
	}
	if out != `{"accountId":"a1","displayName":"Me"}` {
		t.Fatalf("pruned stdout = %s", out)
	}
}

func TestAPIGetEscapedPathArrivesAsGiven(t *testing.T) {
	_, _, calls, err := runAPI(t, okJSON(`{}`), "api", "get", "/rest/api/2/user%20x/a+b")
	if err != nil || len(calls) != 1 {
		t.Fatal(err)
	}
	if calls[0].Path != "/rest/api/2/user x/a+b" { // Path is the decoded form of %20
		t.Fatalf("path = %q", calls[0].Path)
	}
}

func TestAPIGetRawVerbatim(t *testing.T) {
	body := `{ "b":1,  "self":"http://x", "a":[ ] , "n":null }`
	out, _, _, err := runAPI(t, okJSON(body), "api", "get", "/rest/api/2/x", "--raw")
	if err != nil || out != body {
		t.Fatalf("err %v out %q", err, out)
	}
	out, _, _, _ = runAPI(t, okJSON(`{"id":"1","key":"K-1","self":"s"}`), "api", "get", "/rest/api/2/x", "--json")
	if out != `{"id":"1","key":"K-1"}` {
		t.Fatalf("--json out %q", out)
	}
}

func TestAPIGetNotJSON(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("\x89PNG"))
	}
	out, _, _, err := runAPI(t, h, "api", "get", "/rest/api/2/attachment/content/5")
	if err == nil || out != "" || !strings.Contains(err.Error(), "not JSON") || !strings.Contains(err.Error(), "(use jira attachment download ID)") {
		t.Fatalf("out %q err %v", out, err)
	}
	_, _, _, err = runAPI(t, h, "api", "get", "/rest/api/2/other")
	if err == nil || strings.Contains(err.Error(), "attachment download") {
		t.Fatalf("err %v", err)
	}
}

func TestAPIGetMoreHint(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"isLast":false,"values":[{"id":1},{"id":2}]}`, "more: showing 2, more exist; --paginate --limit N for more, or startAt=/maxResults= in PATH"},
		{`{"startAt":0,"total":312,"comments":[{"id":1}]}`, "more: showing 1 of 312; --paginate --limit N for more, or startAt=/maxResults= in PATH"},
		{`{"nextPageToken":"t","issues":[{"key":"A-1"}]}`, "more: showing 1, more exist"},
		{`{"isLast":true,"values":[{"id":1}]}`, ""},
		{`{"startAt":0,"total":1,"comments":[{"id":1}]}`, ""},
	}
	for _, c := range cases {
		_, errOut, _, err := runAPI(t, okJSON(c.body), "api", "get", "/rest/api/2/x")
		if err != nil || (c.want == "" && errOut != "") || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: err %v stderr %q, want %q", c.body, err, errOut, c.want)
		}
	}
}

func TestAPIGetMaxBytes(t *testing.T) {
	big := `{"fields":{` + strings.TrimSuffix(strings.Repeat(`"k":"v",`, 1), ",") + `},"names":{"a":"b"},"list":[1,2,3],"x":"` + strings.Repeat("z", 3000) + `"}`
	out, _, _, err := runAPI(t, okJSON(big), "api", "get", "/rest/api/2/x", "--max-bytes", "1000")
	if err == nil || out != "" {
		t.Fatalf("out %q err %v", out, err)
	}
	var b bytes.Buffer
	if code := exitCode(err, &b); code != 1 {
		t.Fatalf("exit %d", code)
	}
	for _, w := range []string{"error: response is 3 KB after pruning, over --max-bytes 1000 bytes", "outline: ", "list (array, 3 items)", "narrow it: ?fields=a,b in PATH, --limit N, or --max-bytes 0 for all"} {
		if !strings.Contains(b.String(), w) {
			t.Errorf("stderr lacks %q:\n%s", w, b.String())
		}
	}
	out, _, _, err = runAPI(t, okJSON(big), "api", "get", "/rest/api/2/x", "--max-bytes", "0")
	if err != nil || len(out) < 3000 {
		t.Fatalf("--max-bytes 0: err %v len %d", err, len(out))
	}
	_, _, _, err = runAPI(t, okJSON(big), "api", "get", "/rest/api/2/x", "--raw", "--max-bytes", "1000")
	if err == nil || strings.Contains(err.Error(), "after pruning") {
		t.Fatalf("raw budget err %v", err)
	}
}

func TestAPIGetLimitNeedsPaginate(t *testing.T) {
	_, _, calls, err := runAPI(t, okJSON(`{}`), "api", "get", "/rest/api/2/x", "--limit", "5")
	var ue usageError
	if !errors.As(err, &ue) || len(calls) != 0 {
		t.Fatalf("err %v calls %d", err, len(calls))
	}
}

func TestAPIPaginateIsLastValues(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		if q.Get("startAt") == "2" {
			fmt.Fprint(w, `{"startAt":2,"maxResults":2,"isLast":true,"values":[{"id":3}]}`)
			return
		}
		fmt.Fprint(w, `{"startAt":0,"maxResults":2,"isLast":false,"values":[{"id":1,"self":"s"},{"id":2}]}`)
	}
	out, errOut, calls, err := runAPI(t, h, "api", "get", "/rest/agile/1.0/board", "--paginate")
	if err != nil || len(calls) != 2 || errOut != "" {
		t.Fatalf("err %v calls %d stderr %q", err, len(calls), errOut)
	}
	if out != `{"isLast":true,"values":[{"id":1},{"id":2},{"id":3}]}` {
		t.Fatalf("out %s", out)
	}
}

func TestAPIPaginateTotalComments(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		if q.Get("startAt") == "1" {
			fmt.Fprint(w, `{"startAt":1,"total":2,"comments":[{"id":"b"}]}`)
			return
		}
		fmt.Fprint(w, `{"startAt":0,"total":2,"comments":[{"id":"a"}]}`)
	}
	out, _, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/issue/K-1/comment?startAt=0", "--paginate")
	if err != nil || len(calls) != 2 || out != `{"comments":[{"id":"a"},{"id":"b"}],"isLast":true,"total":2}` {
		t.Fatalf("err %v calls %d out %s", err, len(calls), out)
	}
}

func TestAPIPaginateStartAtInPathIsFirstPage(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		fmt.Fprint(w, `{"startAt":5,"total":6,"worklogs":[{"id":"w"}]}`)
	}
	_, _, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/issue/K-1/worklog?startAt=5", "--paginate")
	if err != nil || len(calls) != 1 || !strings.Contains(calls[0].RawQuery, "startAt=5") {
		t.Fatalf("err %v calls %+v", err, calls)
	}
}

func TestAPIPaginateNextPageToken(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		if q.Get("nextPageToken") == "T1" {
			fmt.Fprint(w, `{"issues":[{"key":"A-2","id":"2","fields":{"summary":"s"}}]}`)
			return
		}
		fmt.Fprint(w, `{"nextPageToken":"T1","issues":[{"key":"A-1","id":"1","fields":{"summary":"s"}}]}`)
	}
	out, _, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/search/jql?jql=x", "--paginate")
	if err != nil || len(calls) != 2 || strings.Contains(out, "nextPageToken") || !strings.Contains(out, `"A-1"`) || !strings.Contains(out, `"A-2"`) {
		t.Fatalf("err %v calls %d out %s", err, len(calls), out)
	}
}

func TestAPIPaginateBareArrayAndNotPaged(t *testing.T) {
	out, errOut, calls, err := runAPI(t, okJSON(`[{"id":"f1","self":"s"},{"id":"f2"}]`), "api", "get", "/rest/api/2/field", "--paginate")
	if err != nil || len(calls) != 1 || errOut != "" || out != `[{"id":"f1"},{"id":"f2"}]` {
		t.Fatalf("err %v calls %d stderr %q out %s", err, len(calls), errOut, out)
	}
	out, errOut, _, err = runAPI(t, okJSON(`{"id":"7","name":"n"}`), "api", "get", "/rest/api/2/x", "--paginate")
	if err != nil || !strings.Contains(errOut, "not a paged list") || out != `{"id":"7","name":"n"}` {
		t.Fatalf("err %v stderr %q out %s", err, errOut, out)
	}
}

func TestAPIPaginateLimit(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		var start int
		fmt.Sscan(q.Get("startAt"), &start)
		fmt.Fprintf(w, `{"startAt":%d,"total":1000,"values":[{"id":%d},{"id":%d},{"id":%d}]}`, start, start, start+1, start+2)
	}
	out, errOut, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/x", "--paginate", "--limit", "4")
	if err != nil || len(calls) != 2 || !strings.Contains(out, `{"id":3}`) || strings.Contains(out, `{"id":4}`) {
		t.Fatalf("err %v calls %d out %s", err, len(calls), out)
	}
	if !strings.Contains(errOut, "more: showing 4 of 1000; --limit N for more, --limit 0 for all") {
		t.Fatalf("stderr %q", errOut)
	}
	// Default limit is 100 items: 34 pages of 3 reach it.
	_, _, calls, err = runAPI(t, h, "api", "get", "/rest/api/2/x", "--paginate", "--max-bytes", "0")
	if err != nil || len(calls) != 34 {
		t.Fatalf("default limit: err %v calls %d", err, len(calls))
	}
}

func TestAPIPaginatePageCap(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		q, _ := url.ParseQuery(c.RawQuery)
		var start int
		fmt.Sscan(q.Get("startAt"), &start)
		fmt.Fprintf(w, `{"startAt":%d,"isLast":false,"values":[{"id":%d}]}`, start, start)
	}
	out, _, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/x", "--paginate", "--limit", "0")
	if err == nil || out != "" || !strings.Contains(err.Error(), "more than 100 pages; narrow the query or pass --limit") || len(calls) != 100 {
		t.Fatalf("out %q err %v calls %d", out, err, len(calls))
	}
}

func TestAPIPaginateNeverFollowsBodyURLs(t *testing.T) {
	other := 0
	srv2 := http.NewServeMux()
	srv2.HandleFunc("/", func(http.ResponseWriter, *http.Request) { other++ })
	ts := newOtherServer(srv2)
	defer ts.Close()
	h := func(c call, w http.ResponseWriter) {
		fmt.Fprintf(w, `{"isLast":true,"self":%q,"nextPage":%q,"values":[{"id":1}]}`, ts.URL+"/self", ts.URL+"/next")
	}
	_, _, calls, err := runAPI(t, h, "api", "get", "/rest/api/2/x", "--paginate")
	if err != nil || other != 0 || len(calls) != 1 {
		t.Fatalf("err %v other %d calls %d", err, other, len(calls))
	}
}

func TestAPIHelp(t *testing.T) {
	for _, args := range [][]string{{"api"}, {"api", "-h"}} {
		h := helpOf(t, args...)
		if !strings.Contains(h.out, "api get PATH") || h.calls != 0 {
			t.Errorf("%v: %+v", args, h)
		}
	}
	if h := helpOf(t, "api", "get", "-h"); h.code != 0 || h.calls != 0 || !strings.Contains(h.out, "-paginate") || !strings.Contains(h.out, "changes nothing") {
		t.Errorf("api get -h: %+v", h)
	}
}

func newOtherServer(h http.Handler) *httptest.Server { return httptest.NewServer(h) }

func failOnCall(t *testing.T) func(call, http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		t.Errorf("unexpected request %s %s", c.Method, c.Path)
		w.WriteHeader(500)
	}
}

func TestAPIWriteMethods(t *testing.T) {
	for _, m := range []string{"post", "put"} {
		withStdin(t, `{"a": 1}`)
		out, _, calls, err := runAPI(t, okJSON(`{"id":"1","self":"s","n":null}`), "api", m, "/rest/api/2/x?b=2&a=1", "--input", "-")
		if err != nil || len(calls) != 1 {
			t.Fatalf("%s: err %v calls %d", m, err, len(calls))
		}
		c := calls[0]
		if c.Method != strings.ToUpper(m) || c.Path != "/rest/api/2/x" || c.RawQuery != "a=1&b=2" ||
			c.Header.Get("Content-Type") != "application/json" || string(c.Body) != `{"a":1}` ||
			c.Header.Get("X-Atlassian-Token") != "" {
			t.Errorf("%s: %+v", m, c)
		}
		if out != `{"id":"1"}` {
			t.Errorf("%s out %q", m, out)
		}
	}
	// No body: no Content-Type.
	_, _, calls, err := runAPI(t, okJSON(`{}`), "api", "post", "/rest/api/2/x")
	if err != nil || len(calls) != 1 || len(calls[0].Body) != 0 || calls[0].Header.Get("Content-Type") != "" {
		t.Fatalf("no body: %v %+v", err, calls)
	}
}

func TestAPIWriteInputFile(t *testing.T) {
	f := t.TempDir() + "/b.json"
	os.WriteFile(f, []byte(`{"k":"v"}`), 0o600)
	_, _, calls, err := runAPI(t, okJSON(`{}`), "api", "put", "/rest/api/2/x", "--input", f)
	if err != nil || len(calls) != 1 || string(calls[0].Body) != `{"k":"v"}` {
		t.Fatalf("%v %+v", err, calls)
	}
}

func TestAPIDelete204Summary(t *testing.T) {
	h := func(c call, w http.ResponseWriter) { w.WriteHeader(204) }
	out, _, calls, err := runAPI(t, h, "api", "delete", "/rest/api/2/issue/K-1/remotelink/5")
	if err != nil || len(calls) != 1 || calls[0].Method != "DELETE" {
		t.Fatalf("%v %+v", err, calls)
	}
	if out != `{"method":"DELETE","path":"/rest/api/2/issue/K-1/remotelink/5","ok":true}` {
		t.Errorf("out %q", out)
	}
}

func TestAPIWriteUsageErrorsSendNothing(t *testing.T) {
	bigFile := t.TempDir() + "/big.json"
	os.WriteFile(bigFile, []byte(`"`+strings.Repeat("x", 10<<20)+`"`), 0o600)
	cases := []struct {
		stdin string
		args  []string
	}{
		{`{bad`, []string{"api", "post", "/rest/api/2/x", "--input", "-"}},
		{``, []string{"api", "put", "/rest/api/2/x", "--input", "-"}},
		{``, []string{"api", "post", "/rest/api/2/x", "--input", bigFile}},
		{``, []string{"api", "delete", "/rest/api/2/x", "--input", "-"}},
		{``, []string{"api", "post", "https://evil.test/rest/api/2/x"}},
		{``, []string{"api", "delete", "/rest/api/2/../x"}},
		{``, []string{"api", "post"}},
		{``, []string{"api", "post", "/rest/api/2/x", "--input", "/nonexistent/file.json"}},
	}
	for _, tc := range cases {
		withStdin(t, tc.stdin)
		_, _, calls, err := runAPI(t, failOnCall(t), tc.args...)
		var ue usageError
		var fe flagError
		if !errors.As(err, &ue) && !errors.As(err, &fe) || len(calls) != 0 {
			t.Errorf("%v: err %v calls %d", tc.args, err, len(calls))
		}
	}
}

func TestAPIWriteDryRun(t *testing.T) {
	withStdin(t, `{"a":[1,2]}`)
	out, _, calls, err := runAPI(t, failOnCall(t), "api", "post", "/rest/api/2/x?z=1", "--input", "-", "--dry-run")
	want := "would POST /rest/api/2/x?z=1 (11 bytes)\n{\"a\":[1,2]}"
	if err != nil || len(calls) != 0 || out != want {
		t.Fatalf("err %v calls %d out %q", err, len(calls), out)
	}
	out, _, calls, err = runAPI(t, failOnCall(t), "api", "delete", "/rest/api/2/x/1", "--dry-run")
	if err != nil || len(calls) != 0 || out != "would DELETE /rest/api/2/x/1" {
		t.Fatalf("err %v calls %d out %q", err, len(calls), out)
	}
}

func TestAPIWrite400FieldErrors(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		w.Write([]byte(`{"errorMessages":[],"errors":{"summary":"Summary is required"}}`))
	}
	withStdin(t, `{}`)
	_, _, _, err := runAPI(t, h, "api", "post", "/rest/api/2/issue", "--input", "-")
	if err == nil || !strings.Contains(err.Error(), "summary") || !strings.Contains(err.Error(), "Summary is required") {
		t.Fatalf("err %v", err)
	}
}

func TestAPIWriteRawVerbatim(t *testing.T) {
	body := `{ "b":1,  "self":"http://x", "n":null }`
	out, _, _, err := runAPI(t, okJSON(body), "api", "post", "/rest/api/2/x", "--raw")
	if err != nil || out != body {
		t.Fatalf("err %v out %q", err, out)
	}
}

func TestAPIWriteHelp(t *testing.T) {
	for _, m := range []string{"post", "put", "delete"} {
		h := helpOf(t, "api", m, "-h")
		if h.code != 0 || h.calls != 0 || !strings.Contains(h.out, "-dry-run") || strings.Contains(h.out, "-yes") {
			t.Errorf("%s -h: %+v", m, h)
		}
	}
}
