package client_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

type rec struct {
	Method, Path, RawQuery string
	Header                 http.Header
	Body                   []byte
}

func (r rec) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("body not JSON: %v: %q", err, r.Body)
	}
	return m
}

func newServer(t *testing.T, h func(r rec, w http.ResponseWriter)) (*client.Client, *[]rec) {
	t.Helper()
	var reqs []rec
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r := rec{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), b}
		reqs = append(reqs, r)
		h(r, w)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(&config.Config{URL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	return c, &reqs
}

func TestSearchPaginationAndLimit(t *testing.T) {
	const total = 250
	handler := func(r rec, w http.ResponseWriter) {
		// Runs on the server goroutine: report with Errorf, never Fatalf.
		var b struct{ StartAt, MaxResults int }
		if err := json.Unmarshal(r.Body, &b); err != nil {
			t.Errorf("body not JSON: %v: %q", err, r.Body)
			return
		}
		start, max := b.StartAt, b.MaxResults
		var issues []map[string]any
		for i := start; i < start+max && i < total; i++ {
			issues = append(issues, map[string]any{"key": "P-" + string(rune('A'+i%26)), "id": "1"})
		}
		json.NewEncoder(w).Encode(map[string]any{"startAt": start, "maxResults": max, "total": total, "issues": issues})
	}

	t.Run("all", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("project = P", []string{"summary", "status"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != total || res.Total != total {
			t.Fatalf("got %d issues total %d", len(res.Issues), res.Total)
		}
		// The combined result must not claim a page window it doesn't have.
		out, _ := json.Marshal(res)
		if strings.Contains(string(out), "maxResults") || strings.Contains(string(out), "startAt") {
			t.Errorf("combined result carries page fields: %s", out)
		}
		if len(*reqs) != 3 {
			t.Fatalf("want 3 requests, got %d", len(*reqs))
		}
		for i, r := range *reqs {
			if r.Method != "POST" || r.Path != "/rest/api/2/search" {
				t.Errorf("req %d: %s %s", i, r.Method, r.Path)
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("content-type %q", ct)
			}
			b := r.json(t)
			if b["jql"] != "project = P" || int(b["startAt"].(float64)) != i*100 {
				t.Errorf("req %d body %v", i, b)
			}
			if !reflect.DeepEqual(b["fields"], []any{"summary", "status"}) {
				t.Errorf("fields %v", b["fields"])
			}
		}
		if m := int((*reqs)[2].json(t)["maxResults"].(float64)); m != 100 {
			t.Errorf("maxResults %d", m)
		}
	})

	t.Run("limit", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("x", nil, 130)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != 130 || len(*reqs) != 2 {
			t.Fatalf("issues %d reqs %d", len(res.Issues), len(*reqs))
		}
		b := (*reqs)[1].json(t)
		if int(b["startAt"].(float64)) != 100 || int(b["maxResults"].(float64)) != 30 {
			t.Errorf("second page body %v", b)
		}
	})

	t.Run("small limit single page", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("x", nil, 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != 5 || len(*reqs) != 1 || int((*reqs)[0].json(t)["maxResults"].(float64)) != 5 {
			t.Fatalf("issues %d reqs %d", len(res.Issues), len(*reqs))
		}
	})

	t.Run("empty page stops", func(t *testing.T) {
		c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
			io.WriteString(w, `{"total":500,"issues":[]}`)
		})
		res, err := c.Search("x", nil, 0)
		if err != nil || len(res.Issues) != 0 || len(*reqs) != 1 {
			t.Fatalf("err %v issues %d reqs %d", err, len(res.Issues), len(*reqs))
		}
	})
}

func TestTransitionByName(t *testing.T) {
	handler := func(r rec, w http.ResponseWriter) {
		if r.Method == "GET" {
			io.WriteString(w, `{"transitions":[{"id":"11","name":"Start Progress"},{"id":"21","name":"Done"}]}`)
			return
		}
		w.WriteHeader(204)
	}
	c, reqs := newServer(t, handler)
	if err := c.Transition("ABC-1", "start progress"); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 2 {
		t.Fatalf("reqs %d", len(*reqs))
	}
	g, p := (*reqs)[0], (*reqs)[1]
	if g.Method != "GET" || g.Path != "/rest/api/2/issue/ABC-1/transitions" {
		t.Errorf("get: %s %s", g.Method, g.Path)
	}
	if p.Method != "POST" || p.Path != "/rest/api/2/issue/ABC-1/transitions" {
		t.Errorf("post: %s %s", p.Method, p.Path)
	}
	if !reflect.DeepEqual(p.json(t), map[string]any{"transition": map[string]any{"id": "11"}}) {
		t.Errorf("body %s", p.Body)
	}

	// by ID
	c, reqs = newServer(t, handler)
	if err := c.Transition("ABC-1", "21"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual((*reqs)[1].json(t), map[string]any{"transition": map[string]any{"id": "21"}}) {
		t.Errorf("body %s", (*reqs)[1].Body)
	}

	// unknown
	c, reqs = newServer(t, handler)
	err := c.Transition("ABC-1", "Nope")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, s := range []string{"Nope", "Start Progress (11)", "Done (21)"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q missing %q", err, s)
		}
	}
	if len(*reqs) != 1 {
		t.Errorf("POST must not be sent for unknown transition; reqs=%d", len(*reqs))
	}
}

func TestTransitionAmbiguousName(t *testing.T) {
	handler := func(r rec, w http.ResponseWriter) {
		if r.Method == "GET" {
			io.WriteString(w, `{"transitions":[{"id":"31","name":"Done","to":{"name":"Closed"}},{"id":"41","name":"done","to":{"name":"Resolved"}},{"id":"51","name":"Reopen","to":{"name":"Open"}}]}`)
			return
		}
		w.WriteHeader(204)
	}
	c, reqs := newServer(t, handler)
	err := c.Transition("ABC-1", "DONE")
	if err == nil {
		t.Fatal("expected ambiguity error")
	}
	for _, s := range []string{"ambiguous", "Done (31 -> Closed)", "done (41 -> Resolved)", "--to"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q missing %q", err, s)
		}
	}
	if strings.Contains(err.Error(), "Reopen") || len(*reqs) != 1 {
		t.Errorf("error %q, reqs %d", err, len(*reqs))
	}

	// the ID of one of the ambiguous transitions still works
	c, reqs = newServer(t, handler)
	if err := c.Transition("ABC-1", "41"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual((*reqs)[1].json(t), map[string]any{"transition": map[string]any{"id": "41"}}) {
		t.Errorf("body %s", (*reqs)[1].Body)
	}
}

func TestCreateIssueBody(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"1","key":"ABC-9"}`)
	})
	out, err := c.CreateIssue(client.CreateParams{
		Project: "ABC", Type: "Bug", Summary: "boom", Description: "h1. hi", Assignee: "jdoe", Labels: []string{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["key"] != "ABC-9" {
		t.Errorf("out %v", out)
	}
	r := (*reqs)[0]
	if r.Method != "POST" || r.Path != "/rest/api/2/issue" {
		t.Errorf("%s %s", r.Method, r.Path)
	}
	want := map[string]any{"fields": map[string]any{
		"project":     map[string]any{"key": "ABC"},
		"issuetype":   map[string]any{"name": "Bug"},
		"summary":     "boom",
		"description": "h1. hi",
		"assignee":    map[string]any{"name": "jdoe"},
		"labels":      []any{"a", "b"},
	}}
	if got := r.json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body\n got %v\nwant %v", got, want)
	}

	// optional fields omitted
	c, reqs = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{}`) })
	if _, err := c.CreateIssue(client.CreateParams{Project: "ABC", Type: "Task", Summary: "s"}); err != nil {
		t.Fatal(err)
	}
	f := (*reqs)[0].json(t)["fields"].(map[string]any)
	for _, k := range []string{"description", "assignee", "labels"} {
		if _, ok := f[k]; ok {
			t.Errorf("%s should be omitted", k)
		}
	}
}

func TestAssign(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(204) })
	if err := c.Assign("ABC-1", "jdoe"); err != nil {
		t.Fatal(err)
	}
	if err := c.Assign("ABC-1", ""); err != nil {
		t.Fatal(err)
	}
	for _, r := range *reqs {
		if r.Method != "PUT" || r.Path != "/rest/api/2/issue/ABC-1/assignee" {
			t.Errorf("%s %s", r.Method, r.Path)
		}
	}
	if got := string((*reqs)[0].Body); got != `{"name":"jdoe"}` {
		t.Errorf("assign body %s", got)
	}
	if got := string((*reqs)[1].Body); got != `{"name":null}` {
		t.Errorf("unassign body %s", got)
	}
}

func TestAuthHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	c, _ := client.New(&config.Config{URL: srv.URL, Token: "sekret", Username: "u", Password: "p"})
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	if a := got.Get("Authorization"); a != "Bearer sekret" {
		t.Errorf("auth %q", a)
	}
	if got.Get("Accept") != "application/json" {
		t.Errorf("accept %q", got.Get("Accept"))
	}

	c, _ = client.New(&config.Config{URL: srv.URL, Username: "alice", Password: "pw"})
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	// base64("alice:pw")
	if a := got.Get("Authorization"); a != "Basic YWxpY2U6cHc=" {
		t.Errorf("auth %q", a)
	}

	if _, err := client.New(&config.Config{URL: srv.URL}); err == nil {
		t.Error("expected error without credentials")
	}
	if _, err := client.New(&config.Config{Token: "x"}); err == nil {
		t.Error("expected error without URL")
	}
}

func TestAttach(t *testing.T) {
	var (
		hdr      http.Header
		method   string
		path     string
		filename string
		content  string
		field    string
		length   int64
		te       []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr, method, path = r.Header.Clone(), r.Method, r.URL.Path
		length, te = r.ContentLength, r.TransferEncoding
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart: %v", err)
			return
		}
		for k, fhs := range r.MultipartForm.File {
			field = k
			filename = fhs[0].Filename
			f, _ := fhs[0].Open()
			b, _ := io.ReadAll(f)
			content = string(b)
		}
		io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	c, _ := client.New(&config.Config{URL: srv.URL, Token: "t"})
	if err := c.Attach("ABC-1", "/tmp/some/dir/log.txt", strings.NewReader("hello"), 5); err != nil {
		t.Fatal(err)
	}
	if method != "POST" || path != "/rest/api/2/issue/ABC-1/attachments" {
		t.Errorf("%s %s", method, path)
	}
	if hdr.Get("X-Atlassian-Token") != "no-check" {
		t.Errorf("xsrf header %q", hdr.Get("X-Atlassian-Token"))
	}
	if !strings.HasPrefix(hdr.Get("Content-Type"), "multipart/form-data; boundary=") {
		t.Errorf("content-type %q", hdr.Get("Content-Type"))
	}
	if hdr.Get("Authorization") != "Bearer t" {
		t.Errorf("auth %q", hdr.Get("Authorization"))
	}
	if field != "file" || filename != "log.txt" || content != "hello" {
		t.Errorf("field %q filename %q content %q", field, filename, content)
	}
	if length <= 0 || len(te) != 0 {
		t.Errorf("upload must be sent with a Content-Length, not chunked: length %d, TE %v", length, te)
	}
}

// A 200 KiB upload must arrive intact, with a Content-Length that matches the
// body exactly (the transport would fail the request otherwise).
func TestUploadLargeExactLength(t *testing.T) {
	data := strings.Repeat("0123456789abcdef", 12800)
	var got string
	var length int64
	var chunked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		length, chunked = r.ContentLength, len(r.TransferEncoding) > 0
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart: %v", err)
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("form file: %v", err)
			return
		}
		b, _ := io.ReadAll(f)
		got = string(b)
		io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	c, _ := client.New(&config.Config{URL: srv.URL, Token: "t"})
	if err := c.Attach("ABC-1", "big.bin", strings.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if got != data || chunked || length <= int64(len(data)) {
		t.Errorf("content ok %v, chunked %v, length %d", got == data, chunked, length)
	}
}

func TestNonJSONSuccessIsDiagnosable(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<html><head><title>Sign in to\n  Corp WiFi</title></head><body>"+strings.Repeat("x", 500)+"</body></html>")
	})
	_, err := c.Myself()
	if err == nil {
		t.Fatal("expected error")
	}
	want := "jira: GET /rest/api/2/myself: HTTP 200 but response is not JSON (text/html): Sign in to Corp WiFi"
	if err.Error() != want {
		t.Errorf("got %q\nwant %q", err, want)
	}
}

func TestErrorBodySummaries(t *testing.T) {
	status := func(h func(w http.ResponseWriter)) string {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) { h(w) })
		_, err := c.Myself()
		if err == nil {
			t.Fatal("expected error")
		}
		return err.Error()
	}
	html := "<html><head><title>Gateway   Timeout</title></head><body>" + strings.Repeat("<p>noise</p>", 100) + "</body></html>"
	if got := status(func(w http.ResponseWriter) { w.WriteHeader(504); io.WriteString(w, html) }); got != "jira: HTTP 504: Gateway Timeout" {
		t.Errorf("title: %q", got)
	}
	got := status(func(w http.ResponseWriter) {
		w.Header().Set("X-Authentication-Denied-Reason", "CAPTCHA_CHALLENGE; login-url=https://j/login")
		w.WriteHeader(401)
		io.WriteString(w, html)
	})
	if !strings.Contains(got, "HTTP 401") || !strings.Contains(got, "CAPTCHA_CHALLENGE") || strings.Contains(got, "noise") {
		t.Errorf("denied reason: %q", got)
	}
	// multi-byte text cut at the limit must stay valid UTF-8
	got = status(func(w http.ResponseWriter) { w.WriteHeader(500); io.WriteString(w, strings.Repeat("é", 300)) })
	if !utf8.ValidString(got) || len(got) > 260 {
		t.Errorf("utf-8 truncation: len %d valid %v", len(got), utf8.ValidString(got))
	}
}

func TestErrorParsing(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(400)
		io.WriteString(w, `{"errorMessages":["Issue does not exist"],"errors":{"summary":"You must specify a summary"}}`)
	})
	_, err := c.CreateIssue(client.CreateParams{Project: "ABC", Type: "Bug"})
	var je *client.Error
	if !errors.As(err, &je) {
		t.Fatalf("not *client.Error: %T %v", err, err)
	}
	if je.Status != 400 || !reflect.DeepEqual(je.Messages, []string{"Issue does not exist"}) ||
		!reflect.DeepEqual(je.Fields, map[string]string{"summary": "You must specify a summary"}) {
		t.Errorf("parsed %+v", je)
	}
	want := "jira: HTTP 400: Issue does not exist; summary: You must specify a summary"
	if je.Error() != want {
		t.Errorf("message %q want %q", je.Error(), want)
	}

	// non-JSON body falls back to raw text
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(502)
		io.WriteString(w, "Bad Gateway")
	})
	_, err = c.Myself()
	if !errors.As(err, &je) || je.Status != 502 || !strings.Contains(je.Error(), "Bad Gateway") {
		t.Errorf("raw fallback: %v", err)
	}

	// 401 with empty body gets a hint
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(401) })
	_, err = c.Myself()
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), "unauthorized") {
		t.Errorf("401: %v", err)
	}
}

func TestCreateMetaPaginationAndPaths(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		page := `{"startAt":0,"isLast":false,"values":[{"id":"1","name":"Bug"}]}`
		if strings.Contains(r.RawQuery, "startAt=1") {
			page = `{"startAt":1,"isLast":true,"values":[{"id":"2","name":"Task"}]}`
		}
		w.Write([]byte(page))
	})
	types, err := c.CreateMetaTypes("ACM")
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 2 || types[1]["name"] != "Task" {
		t.Fatalf("types = %v", types)
	}
	if len(*reqs) != 2 || (*reqs)[0].Method != "GET" || (*reqs)[0].Path != "/rest/api/2/issue/createmeta/ACM/issuetypes" {
		t.Fatalf("unexpected requests: %+v", *reqs)
	}
	if _, err := c.CreateMetaFields("ACM", "10100"); err != nil {
		t.Fatal(err)
	}
	if got := (*reqs)[len(*reqs)-2].Path; got != "/rest/api/2/issue/createmeta/ACM/issuetypes/10100" {
		t.Fatalf("fields path = %s", got)
	}
}

func TestCreateIssueExtraFields(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { w.Write([]byte(`{"key":"ACM-1"}`)) })
	_, err := c.CreateIssue(client.CreateParams{
		Project: "ACM", Type: "Bug", Summary: "s",
		Extra: map[string]any{"customfield_1": map[string]any{"value": "X"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := (*reqs)[0].json(t)["fields"].(map[string]any)
	if !reflect.DeepEqual(f["customfield_1"], map[string]any{"value": "X"}) || f["summary"] != "s" {
		t.Fatalf("fields = %v", f)
	}
}

func TestProjectsLeadExpand(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { w.Write([]byte(`[]`)) })
	if _, err := c.Projects(false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Projects(true, 0); err != nil {
		t.Fatal(err)
	}
	if (*reqs)[0].RawQuery != "" || (*reqs)[1].RawQuery != "expand=lead" || (*reqs)[1].Path != "/rest/api/2/project" {
		t.Fatalf("requests = %+v", *reqs)
	}
}

func TestGetIssueFieldsQuery(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { w.Write([]byte(`{}`)) })
	if _, err := c.GetIssueFields("ACM-1", []string{"summary", "status"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetIssueFields("ACM-1", nil); err != nil {
		t.Fatal(err)
	}
	if (*reqs)[0].RawQuery != "fields=summary%2Cstatus" || (*reqs)[1].RawQuery != "" {
		t.Fatalf("requests = %+v", *reqs)
	}
}

func TestRedirectIsError(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Header().Set("Location", "https://jira.example/rest/api/2/issue/K-1/comment")
		w.WriteHeader(302)
	})
	err := c.AddComment("K-1", "hi")
	var je *client.Error
	if !errors.As(err, &je) || je.Status != 302 || !strings.Contains(je.Error(), "redirected to https://jira.example/") {
		t.Fatalf("redirect: %v", err)
	}
	if len(*reqs) != 1 {
		t.Errorf("followed redirect: %d requests", len(*reqs))
	}
}

func TestProjectsLimitTruncates(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) { w.Write([]byte(`[{"key":"A"},{"key":"B"},{"key":"C"}]`)) })
	got, err := c.Projects(false, 2)
	if err != nil || len(got) != 2 || got[1]["key"] != "B" {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestBoardsFiltersAndLimit(t *testing.T) {
	page := func(start, n int, last bool) string {
		var vs []string
		for i := start; i < start+n; i++ {
			vs = append(vs, fmt.Sprintf(`{"id":%d}`, i))
		}
		return fmt.Sprintf(`{"isLast":%v,"values":[%s]}`, last, strings.Join(vs, ","))
	}
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		q, _ := url.ParseQuery(r.RawQuery)
		start, _ := strconv.Atoi(q.Get("startAt"))
		max, _ := strconv.Atoi(q.Get("maxResults"))
		io.WriteString(w, page(start, max, false))
	})
	got, err := c.Boards("Scrum", "ACM", 60)
	if err != nil || len(got) != 60 {
		t.Fatalf("len %d err %v", len(got), err)
	}
	if len(*reqs) != 2 {
		t.Fatalf("want 2 requests (stop at limit), got %d", len(*reqs))
	}
	q0, _ := url.ParseQuery((*reqs)[0].RawQuery)
	q1, _ := url.ParseQuery((*reqs)[1].RawQuery)
	if (*reqs)[0].Path != "/rest/agile/1.0/board" || q0.Get("name") != "Scrum" || q0.Get("projectKeyOrId") != "ACM" ||
		q0.Get("maxResults") != "50" || q0.Get("startAt") != "0" {
		t.Errorf("req0 %+v", (*reqs)[0])
	}
	if q1.Get("startAt") != "50" || q1.Get("maxResults") != "10" || q1.Get("name") != "Scrum" {
		t.Errorf("req1 %+v", (*reqs)[1])
	}

	// no filters: no extra params
	c, reqs = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"isLast":true,"values":[]}`) })
	if _, err := c.Boards("", "", 0); err != nil {
		t.Fatal(err)
	}
	if (*reqs)[0].RawQuery != "maxResults=50&startAt=0" {
		t.Errorf("query %q", (*reqs)[0].RawQuery)
	}
}

func TestSprintsLimit(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"isLast":false,"values":[{"id":1},{"id":2},{"id":3}]}`)
	})
	got, err := c.Sprints(7, "active", 2)
	if err != nil || len(got) != 2 || len(*reqs) != 1 {
		t.Fatalf("len %d reqs %d err %v", len(got), len(*reqs), err)
	}
	if (*reqs)[0].Path != "/rest/agile/1.0/board/7/sprint" || (*reqs)[0].RawQuery != "maxResults=2&startAt=0&state=active" {
		t.Errorf("req %+v", (*reqs)[0])
	}
}

func TestPagedStopsOnEmptyPage(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"isLast":false,"values":[]}`) })
	got, err := c.Boards("", "", 0)
	if err != nil || len(got) != 0 || len(*reqs) != 1 {
		t.Fatalf("len %d reqs %d err %v", len(got), len(*reqs), err)
	}
}

func TestUnauthorizedAlwaysHinted(t *testing.T) {
	const hint = "unauthorized (check token/credentials)"
	cases := map[string]struct {
		hdr, body string
		want      string
	}{
		"sso html":   {"", "<html><head><title>Log in - Jira</title></head></html>", "jira: HTTP 401: " + hint + ": Log in - Jira"},
		"basic fail": {"", "Basic Authentication Failure - Reason : AUTHENTICATED_FAILED", "jira: HTTP 401: " + hint + ": Basic Authentication Failure - Reason : AUTHENTICATED_FAILED"},
		"denied":     {"CAPTCHA_CHALLENGE", "", "jira: HTTP 401: " + hint + ": CAPTCHA_CHALLENGE"},
		"json":       {"", `{"errorMessages":["You are not logged in"]}`, "jira: HTTP 401: " + hint + ": You are not logged in"},
		"fields":     {"", `{"errors":{"x":"y"}}`, "jira: HTTP 401: " + hint + "; x: y"},
		"empty":      {"", "", "jira: HTTP 401: " + hint},
		"has hint":   {"", `{"errorMessages":["bad (check token/credentials)"]}`, "jira: HTTP 401: bad (check token/credentials)"},
	}
	for name, tc := range cases {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
			if tc.hdr != "" {
				w.Header().Set("X-Authentication-Denied-Reason", tc.hdr)
			}
			w.WriteHeader(401)
			io.WriteString(w, tc.body)
		})
		_, err := c.Myself()
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v want %q", name, err, tc.want)
		}
	}
}

func TestEmptyErrorBodyUsesStatusText(t *testing.T) {
	for _, body := range []string{"", " \n\t "} {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(502); io.WriteString(w, body) })
		_, err := c.Myself()
		if err == nil || err.Error() != "jira: HTTP 502: Bad Gateway" {
			t.Errorf("body %q: %v", body, err)
		}
	}
	// unknown status: no dangling colon
	if got := (&client.Error{Status: 599}).Error(); got != "jira: HTTP 599" {
		t.Errorf("unknown status: %q", got)
	}
}

func TestUploadWithoutNew(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Atlassian-Token")
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	for name, c := range map[string]*client.Client{
		"http set": {BaseURL: srv.URL, Token: "t", HTTP: srv.Client()},
		"bare":     {BaseURL: srv.URL, Token: "t"},
	} {
		got = ""
		if err := c.Upload("/x", "f.txt", strings.NewReader("abc"), 3); err != nil || got != "no-check" {
			t.Errorf("%s: err %v header %q", name, err, got)
		}
	}
	// still never follows redirects
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	t.Cleanup(redir.Close)
	c := &client.Client{BaseURL: redir.URL, Token: "t", HTTP: redir.Client()}
	if err := c.Upload("/x", "f.txt", strings.NewReader("abc"), 3); err == nil || !strings.Contains(err.Error(), "/elsewhere") {
		t.Errorf("redirect: %v", err)
	}
}

func TestSendRejectsNonJSONWithoutResult(t *testing.T) {
	const page = "<html><head><title>Sign in to Corp WiFi</title></head><body>hi</body></html>"
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, page)
	})
	err := c.Do("POST", "/rest/api/2/issue/K-1/comment", nil, map[string]string{"body": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "not JSON (text/html)") || !strings.Contains(err.Error(), "Sign in to Corp WiFi") {
		t.Errorf("POST html: %v", err)
	}
	if err := c.Upload("/x", "f.txt", strings.NewReader("abc"), 3); err == nil || !strings.Contains(err.Error(), "not JSON (text/html)") {
		t.Errorf("Upload html: %v", err)
	}

	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(204) })
	if err := c.Do("POST", "/x", nil, nil, nil); err != nil {
		t.Errorf("204: %v", err)
	}
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, "  \n") })
	if err := c.Do("POST", "/x", nil, nil, nil); err != nil {
		t.Errorf("whitespace body: %v", err)
	}
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"id":"1"}`) })
	if err := c.Do("POST", "/x", nil, nil, nil); err != nil {
		t.Errorf("JSON body with nil out: %v", err)
	}
}
