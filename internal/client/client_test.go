package client_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	c, err := client.New(&config.Config{URL: srv.URL, APIURL: srv.URL, Email: "me@example.com", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	return c, &reqs
}

// searchServer serves total issues, perPage at most per request, as the
// token-paged search/jql: tokens are "t<offset>", the last page has no token
// and isLast:true, and there is no total.
func searchServer(t *testing.T, total int) func(r rec, w http.ResponseWriter) {
	return func(r rec, w http.ResponseWriter) {
		// Runs on the server goroutine: report with Errorf, never Fatalf.
		var b struct {
			MaxResults    int
			NextPageToken string
		}
		if err := json.Unmarshal(r.Body, &b); err != nil {
			t.Errorf("body not JSON: %v: %q", err, r.Body)
			return
		}
		start := 0
		if b.NextPageToken != "" {
			start, _ = strconv.Atoi(strings.TrimPrefix(b.NextPageToken, "t"))
		}
		issues := []map[string]any{}
		for i := start; i < start+b.MaxResults && i < total; i++ {
			issues = append(issues, map[string]any{"key": fmt.Sprintf("P-%d", i+1), "id": "1"})
		}
		resp := map[string]any{"issues": issues, "isLast": start+b.MaxResults >= total}
		if start+b.MaxResults < total {
			resp["nextPageToken"] = fmt.Sprintf("t%d", start+b.MaxResults)
		}
		json.NewEncoder(w).Encode(resp)
	}
}

func TestSearchTokenPaginationAndLimit(t *testing.T) {
	handler := searchServer(t, 250)

	t.Run("all", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("project = P", []string{"summary", "status"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != 250 || res.More || res.Issues[249].Key != "P-250" {
			t.Fatalf("got %d issues, more %v", len(res.Issues), res.More)
		}
		// The combined result must not claim a total or a page window.
		out, _ := json.Marshal(res)
		for _, k := range []string{"maxResults", "startAt", "total", "nextPageToken", "isLast", "more"} {
			if strings.Contains(string(out), k) {
				t.Errorf("combined result carries %s: %s", k, out)
			}
		}
		if len(*reqs) != 3 {
			t.Fatalf("want 3 requests, got %d", len(*reqs))
		}
		for i, r := range *reqs {
			if r.Method != "POST" || r.Path != "/rest/api/2/search/jql" || r.RawQuery != "" {
				t.Errorf("req %d: %s %s?%s", i, r.Method, r.Path, r.RawQuery)
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("content-type %q", ct)
			}
			b := r.json(t)
			if b["jql"] != "project = P" || b["maxResults"] != float64(100) || !reflect.DeepEqual(b["fields"], []any{"summary", "status"}) {
				t.Errorf("req %d body %v", i, b)
			}
			// the first request has no token, later ones carry the previous page's
			if tok, has := b["nextPageToken"]; (i == 0) == has || (has && tok != fmt.Sprintf("t%d", i*100)) {
				t.Errorf("req %d nextPageToken %v (%v)", i, tok, has)
			}
			if _, has := b["startAt"]; has {
				t.Errorf("req %d sends startAt", i)
			}
		}
	})

	t.Run("limit", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("x", []string{"summary"}, 130)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != 130 || len(*reqs) != 2 || !res.More {
			t.Fatalf("issues %d reqs %d more %v", len(res.Issues), len(*reqs), res.More)
		}
		b := (*reqs)[1].json(t)
		if b["nextPageToken"] != "t100" || b["maxResults"] != float64(30) {
			t.Errorf("second page body %v", b)
		}
	})

	t.Run("small limit single page", func(t *testing.T) {
		c, reqs := newServer(t, handler)
		res, err := c.Search("x", []string{"summary"}, 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Issues) != 5 || len(*reqs) != 1 || (*reqs)[0].json(t)["maxResults"] != float64(5) || !res.More {
			t.Fatalf("issues %d reqs %d", len(res.Issues), len(*reqs))
		}
	})

	t.Run("limit equal to the total is not more", func(t *testing.T) {
		c, _ := newServer(t, searchServer(t, 5))
		res, err := c.Search("x", []string{"summary"}, 5)
		if err != nil || len(res.Issues) != 5 || res.More {
			t.Fatalf("err %v issues %d more %v", err, len(res.Issues), res.More)
		}
	})

	t.Run("empty page stops", func(t *testing.T) {
		c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
			io.WriteString(w, `{"issues":[],"isLast":false,"nextPageToken":"x"}`)
		})
		res, err := c.Search("x", []string{"summary"}, 0)
		if err != nil || len(res.Issues) != 0 || len(*reqs) != 1 {
			t.Fatalf("err %v issues %d reqs %d", err, len(res.Issues), len(*reqs))
		}
		if out, _ := json.Marshal(res); string(out) != `{"issues":[]}` {
			t.Errorf("empty result marshals as %s", out)
		}
	})

	t.Run("missing token ends the loop", func(t *testing.T) {
		c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"issues":[{"key":"A-1"}],"isLast":false}`) })
		res, err := c.Search("x", []string{"summary"}, 0)
		if err != nil || len(res.Issues) != 1 || len(*reqs) != 1 {
			t.Fatalf("err %v issues %d reqs %d", err, len(res.Issues), len(*reqs))
		}
	})
}

func TestSearchCloudFixturePages(t *testing.T) {
	p1, p2 := readFixture(t, "search1"), readFixture(t, "search2")
	var token string
	json.Unmarshal(p1["nextPageToken"], &token)
	p2["isLast"] = json.RawMessage("true") // the fixture is a middle page; end it here
	delete(p2, "nextPageToken")
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		if r.json(t)["nextPageToken"] == nil {
			json.NewEncoder(w).Encode(p1)
			return
		}
		json.NewEncoder(w).Encode(p2)
	})
	res, err := c.Search("assignee = currentUser()", []string{"summary", "status", "assignee"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 4 || len(*reqs) != 2 || res.Issues[0].Key != "ACM-10005" || res.Issues[2].Key != "ACM-10010" {
		t.Fatalf("issues = %+v", res.Issues)
	}
	if got := (*reqs)[1].json(t)["nextPageToken"]; got != token {
		t.Errorf("second request token %v, want the first page's", got)
	}
	if as, _ := res.Issues[0].Fields["assignee"].(map[string]any); as["accountId"] != "557058:00000000-0000-0000-0000-000000000001" {
		t.Errorf("assignee = %v", res.Issues[0].Fields["assignee"])
	}
}

// readFixture loads a sanitised live Cloud response as raw per-key values.
func readFixture(t *testing.T, name string) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cloud", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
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
	if err := transition(c, "ABC-1", "start progress"); err != nil {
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
	if err := transition(c, "ABC-1", "21"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual((*reqs)[1].json(t), map[string]any{"transition": map[string]any{"id": "21"}}) {
		t.Errorf("body %s", (*reqs)[1].Body)
	}

	// unknown
	c, reqs = newServer(t, handler)
	err := transition(c, "ABC-1", "Nope")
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
	err := transition(c, "ABC-1", "DONE")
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
	if err := transition(c, "ABC-1", "41"); err != nil {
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
		Project: "ABC", Type: "Bug", Summary: "boom", Description: "h1. hi", Assignee: "557058:abc", Labels: []string{"a", "b"},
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
		"assignee":    map[string]any{"accountId": "557058:abc"},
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
	if err := c.Assign("ABC-1", "557058:abc"); err != nil {
		t.Fatal(err)
	}
	if err := c.Assign("ABC-1", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Assign("ABC-1", "-1"); err != nil {
		t.Fatal(err)
	}
	for _, r := range *reqs {
		if r.Method != "PUT" || r.Path != "/rest/api/2/issue/ABC-1/assignee" {
			t.Errorf("%s %s", r.Method, r.Path)
		}
	}
	if got := string((*reqs)[0].Body); got != `{"accountId":"557058:abc"}` {
		t.Errorf("assign body %s", got)
	}
	if got := string((*reqs)[1].Body); got != `{"accountId":null}` {
		t.Errorf("unassign body %s", got)
	}
	if got := string((*reqs)[2].Body); got != `{"accountId":"-1"}` {
		t.Errorf("automatic assignee body %s", got)
	}
}

func TestAuthHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	// Jira is always Basic email:token, never Bearer.
	c, _ := client.New(&config.Config{URL: srv.URL, Email: "alice@example.com", Token: "sekret"})
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	if a, want := got.Get("Authorization"), "Basic "+base64.StdEncoding.EncodeToString([]byte("alice@example.com:sekret")); a != want {
		t.Errorf("auth %q, want %q", a, want)
	}
	if got.Get("Accept") != "application/json" {
		t.Errorf("accept %q", got.Get("Accept"))
	}

	for name, cfg := range map[string]config.Config{
		"no credentials": {URL: srv.URL, Email: "a@x"},
		"no URL":         {Email: "a@x", Token: "x"},
		"no email":       {URL: srv.URL, Token: "x"},
	} {
		if _, err := client.New(&cfg); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := client.New(&config.Config{URL: srv.URL, Token: "x"}); err == nil || err.Error() != "no Jira email configured (set JIRA_EMAIL or run `jira login`)" {
		t.Errorf("no email: %v", err)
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
	c, _ := client.New(&config.Config{URL: srv.URL, APIURL: srv.URL, Email: "a@x", Token: "t"})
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
	if !strings.HasPrefix(hdr.Get("Authorization"), "Basic ") {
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
	c, _ := client.New(&config.Config{URL: srv.URL, APIURL: srv.URL, Email: "a@x", Token: "t"})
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
	// The Server-only denied-reason header is no longer read.
	got := status(func(w http.ResponseWriter) {
		w.Header().Set("X-Authentication-Denied-Reason", "CAPTCHA_CHALLENGE")
		w.WriteHeader(401)
		io.WriteString(w, html)
	})
	if !strings.Contains(got, "HTTP 401") || strings.Contains(got, "CAPTCHA_CHALLENGE") || strings.Contains(got, "noise") {
		t.Errorf("html 401: %q", got)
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
	if q := (*reqs)[0].RawQuery; q != "maxResults=50&startAt=0" {
		t.Fatalf("createmeta types query = %q, want the default page size 50", q)
	}
	if _, err := c.CreateMetaFields("ACM", "10100"); err != nil {
		t.Fatal(err)
	}
	if q := (*reqs)[len(*reqs)-2].RawQuery; q != "maxResults=50&startAt=0" {
		t.Fatalf("createmeta fields query = %q, want the default page size 50", q)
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
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { w.Write([]byte(`{"isLast":true,"values":[]}`)) })
	if _, _, err := c.Projects(false, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Projects(true, 0); err != nil {
		t.Fatal(err)
	}
	if (*reqs)[0].Path != "/rest/api/2/project/search" || (*reqs)[0].RawQuery != "maxResults=50&startAt=0" ||
		(*reqs)[1].RawQuery != "expand=lead&maxResults=50&startAt=0" {
		t.Fatalf("requests = %+v", *reqs)
	}
}

func TestProjectsPageThroughStartAt(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		q, _ := url.ParseQuery(r.RawQuery)
		if q.Get("startAt") == "0" {
			w.Write([]byte(`{"startAt":0,"maxResults":2,"total":3,"isLast":false,"values":[{"key":"A"},{"key":"B"}]}`))
			return
		}
		w.Write([]byte(`{"startAt":2,"maxResults":2,"total":3,"isLast":true,"values":[{"key":"C"}]}`))
	})
	got, _, err := c.Projects(true, 0)
	if err != nil || len(got) != 3 || got[2]["key"] != "C" || len(*reqs) != 2 {
		t.Fatalf("got %v err %v reqs %d", got, err, len(*reqs))
	}
	if q, _ := url.ParseQuery((*reqs)[1].RawQuery); q.Get("startAt") != "2" || q.Get("expand") != "lead" {
		t.Errorf("second request %s", (*reqs)[1].RawQuery)
	}
}

func TestProjectsFixture(t *testing.T) {
	page := readFixture(t, "project_search_lead")
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Write([]byte(`{"isLast":true,"values":` + string(page["values"]) + `}`))
	})
	got, _, err := c.Projects(true, 0)
	if err != nil || len(got) != 2 || got[0]["key"] != "PRJA" {
		t.Fatalf("got %v err %v", got, err)
	}
	if lead, _ := got[0]["lead"].(map[string]any); lead["displayName"] != "User 7" {
		t.Errorf("lead = %v", got[0]["lead"])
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

func TestProjectsLimitStopsPaging(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Write([]byte(`{"isLast":false,"values":[{"key":"A"},{"key":"B"},{"key":"C"}]}`))
	})
	got, _, err := c.Projects(false, 2)
	if err != nil || len(got) != 2 || got[1]["key"] != "B" || len(*reqs) != 1 {
		t.Fatalf("got %v err %v reqs %d", got, err, len(*reqs))
	}
	if (*reqs)[0].RawQuery != "maxResults=2&startAt=0" {
		t.Errorf("query %q", (*reqs)[0].RawQuery)
	}
}

func TestCreateMetaCloudShapes(t *testing.T) {
	// Cloud keeps the items under issueTypes/fields and has no isLast: paging ends at total.
	types, fields := readFixture(t, "cm_types"), readFixture(t, "cm_type")
	// the fixtures are trimmed to a few items but keep the live total: make it consistent
	var fl, tl []json.RawMessage
	json.Unmarshal(fields["fields"], &fl)
	json.Unmarshal(types["issueTypes"], &tl)
	fields["total"], types["total"] = json.RawMessage(strconv.Itoa(len(fl))), json.RawMessage(strconv.Itoa(len(tl)))
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		src := types
		if strings.HasSuffix(r.Path, "/10001") {
			src = fields
		}
		body, _ := json.Marshal(map[string]json.RawMessage{"startAt": src["startAt"], "total": src["total"], "issueTypes": src["issueTypes"], "fields": src["fields"]})
		w.Write(body)
	})
	got, err := c.CreateMetaFields("ACM", "10001")
	if err != nil || len(got) != len(fl) || got[0]["fieldId"] != "assignee" {
		t.Fatalf("fields: len %d err %v", len(got), err)
	}
	if len(*reqs) != 1 {
		t.Fatalf("total reached after one page, got %d requests", len(*reqs))
	}
	if ts, err := c.CreateMetaTypes("ACM"); err != nil || len(ts) != len(tl) || ts[0]["name"] != "Epic" || len(*reqs) != 2 {
		t.Fatalf("types: %v err %v reqs %d", ts, err, len(*reqs))
	}
}

func TestUserEndpoints(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/rest/api/2/user" {
			io.WriteString(w, `{"accountId":"557058:x","displayName":"X"}`)
			return
		}
		io.WriteString(w, `[{"accountId":"557058:x","displayName":"X","active":true}]`)
	})
	u, err := c.UserByAccountID("557058:x")
	if err != nil || u["displayName"] != "X" {
		t.Fatalf("%v %v", u, err)
	}
	if _, err := c.SearchUsers("Ann B"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AssignableUsers("ACM-1", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AssignableUsers("", "ACM", "ann"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct{ path, query string }{
		{"/rest/api/2/user", "accountId=557058%3Ax"},
		{"/rest/api/2/user/search", "query=Ann+B"},
		{"/rest/api/2/user/assignable/search", "issueKey=ACM-1&query=ann"},
		{"/rest/api/2/user/assignable/search", "project=ACM&query=ann"},
	} {
		r := (*reqs)[i]
		if r.Method != "GET" || r.Path != want.path || r.RawQuery != want.query {
			t.Errorf("req %d = %s %s?%s, want GET %s?%s", i, r.Method, r.Path, r.RawQuery, want.path, want.query)
		}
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
	got, _, err := c.Boards("Scrum", "ACM", 60)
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
	if _, _, err := c.Boards("", "", 0); err != nil {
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
	got, _, err := c.Sprints(7, "active", 2)
	if err != nil || len(got) != 2 || len(*reqs) != 1 {
		t.Fatalf("len %d reqs %d err %v", len(got), len(*reqs), err)
	}
	if (*reqs)[0].Path != "/rest/agile/1.0/board/7/sprint" || (*reqs)[0].RawQuery != "maxResults=2&startAt=0&state=active" {
		t.Errorf("req %+v", (*reqs)[0])
	}
}

func TestPagedStopsOnEmptyPage(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"isLast":false,"values":[]}`) })
	got, _, err := c.Boards("", "", 0)
	if err != nil || len(got) != 0 || len(*reqs) != 1 {
		t.Fatalf("len %d reqs %d err %v", len(got), len(*reqs), err)
	}
}

func TestUnauthorizedAlwaysHinted(t *testing.T) {
	const hint = "unauthorized (check token/credentials)"
	const scopeHint = "token lacks the scope for this API (recreate the API token with the needed scopes)"
	cases := map[string]struct {
		body string
		want string
	}{
		"sso html":   {"<html><head><title>Log in - Jira</title></head></html>", "jira: HTTP 401: " + hint + ": Log in - Jira"},
		"basic fail": {"Basic Authentication Failure - Reason : AUTHENTICATED_FAILED", "jira: HTTP 401: " + hint + ": Basic Authentication Failure - Reason : AUTHENTICATED_FAILED"},
		"cloud body": {`{"code":401,"message":"Client must be authenticated to access this resource."}`, "jira: HTTP 401: " + hint + ": Client must be authenticated to access this resource."},
		"scope":      {`{"code":401,"message":"Unauthorized; scope does not match"}`, "jira: HTTP 401: " + scopeHint + ": Unauthorized; scope does not match"},
		"json":       {`{"errorMessages":["You are not logged in"]}`, "jira: HTTP 401: " + hint + ": You are not logged in"},
		"fields":     {`{"errors":{"x":"y"}}`, "jira: HTTP 401: " + hint + "; x: y"},
		"empty":      {"", "jira: HTTP 401: " + hint},
		"has hint":   {`{"errorMessages":["bad (check token/credentials)"]}`, "jira: HTTP 401: bad (check token/credentials)"},
	}
	for name, tc := range cases {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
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
		"http set": {BaseURL: srv.URL, Email: "a@x", Token: "t", HTTP: srv.Client()},
		"bare":     {BaseURL: srv.URL, Email: "a@x", Token: "t"},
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
	c := &client.Client{BaseURL: redir.URL, Email: "a@x", Token: "t", HTTP: redir.Client()}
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

func TestUsersBulkRequestShape(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `{"isLast":true,"values":[{"accountId":"712020:a","displayName":"A"}]}`)
	})
	got, err := c.UsersBulk([]string{"712020:a", "557058:b"})
	if err != nil || len(got) != 1 || got[0]["displayName"] != "A" || len(*reqs) != 1 {
		t.Fatalf("got %v err %v reqs %d", got, err, len(*reqs))
	}
	r := (*reqs)[0]
	if r.Method != "GET" || r.Path != "/rest/api/2/user/bulk" ||
		r.RawQuery != "accountId=712020%3Aa&accountId=557058%3Ab&maxResults=200&startAt=0" {
		t.Errorf("request = %s %s?%s", r.Method, r.Path, r.RawQuery)
	}
}

func TestUsersBulkChunksAndPages(t *testing.T) {
	ids := make([]string, 450)
	for i := range ids {
		ids[i] = fmt.Sprintf("id%d", i)
	}
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		q, _ := url.ParseQuery(r.RawQuery)
		n := len(q["accountId"])
		io.WriteString(w, fmt.Sprintf(`{"isLast":true,"values":[{"accountId":%q}]}`, fmt.Sprint(n)))
	})
	got, err := c.UsersBulk(ids)
	if err != nil || len(got) != 3 || len(*reqs) != 3 {
		t.Fatalf("got %d err %v reqs %d", len(got), err, len(*reqs))
	}
	for i, want := range []string{"200", "200", "50"} {
		if got[i]["accountId"] != want {
			t.Errorf("chunk %d had %v ids, want %s", i, got[i]["accountId"], want)
		}
	}
}

func TestDownloadStreamsBytes(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write([]byte{0, 1, 2, 'a', 'b', 0xff})
	})
	var buf strings.Builder
	q := url.Values{"redirect": {"false"}}
	n, err := c.Download("/rest/api/2/attachment/content/90001", q, &buf, true)
	if err != nil || n != 6 || buf.String() != "\x00\x01\x02ab\xff" {
		t.Fatalf("n=%d err=%v body=%q", n, err, buf.String())
	}
	r := (*reqs)[0]
	if r.Method != "GET" || r.Path != "/rest/api/2/attachment/content/90001" || r.RawQuery != "redirect=false" {
		t.Errorf("request: %+v", r)
	}
	if r.Header.Get("Accept") != "*/*" {
		t.Errorf("Accept = %q", r.Header.Get("Accept"))
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("me@example.com:tok"))
	if r.Header.Get("Authorization") != want {
		t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
	}
}

// redirSrv starts a loopback server (its own port, hence its own origin) and
// records the Authorization header of each request.
func redirSrv(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *[]string) {
	t.Helper()
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &auth
}

func newDownloader(t *testing.T, url string) *client.Client {
	t.Helper()
	c, err := client.New(&config.Config{URL: url, APIURL: url, Email: "me@example.com", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDownloadFollowsRedirectWithoutCredentialsToOtherOrigin(t *testing.T) {
	media, mediaAuth := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "token=secret" || r.Header.Get("Accept") != "*/*" {
			t.Errorf("media request: %s accept %q", r.URL, r.Header.Get("Accept"))
		}
		w.Write([]byte("file-bytes"))
	})
	jira, jiraAuth := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, media.URL+"/m/1?token=secret", 302)
	})
	c := newDownloader(t, jira.URL)
	var buf strings.Builder
	n, err := c.Download("/rest/api/2/attachment/content/1", url.Values{"redirect": {"false"}}, &buf, true)
	if err != nil || n != 10 || buf.String() != "file-bytes" {
		t.Fatalf("n=%d err=%v body=%q", n, err, buf.String())
	}
	if len(*jiraAuth) != 1 || !strings.HasPrefix((*jiraAuth)[0], "Basic ") {
		t.Errorf("jira auth: %q", *jiraAuth)
	}
	if len(*mediaAuth) != 1 || (*mediaAuth)[0] != "" {
		t.Errorf("media auth: %q", *mediaAuth)
	}
}

func TestDownloadSameOriginRedirectKeepsCredentials(t *testing.T) {
	jira, auth := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			w.Write([]byte("ok"))
			return
		}
		w.Header().Set("Location", "/next")
		w.WriteHeader(307)
	})
	c := newDownloader(t, jira.URL)
	var buf strings.Builder
	n, err := c.Download("/start", nil, &buf, true)
	if err != nil || n != 2 || buf.String() != "ok" {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if len(*auth) != 2 || !strings.HasPrefix((*auth)[1], "Basic ") {
		t.Errorf("auth: %q", *auth)
	}
}

func TestDownloadTooManyRedirects(t *testing.T) {
	hits := 0
	jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Location", fmt.Sprintf("/hop%d?token=secret", hits))
		w.WriteHeader(302)
	})
	c := newDownloader(t, jira.URL)
	n, err := c.Download("/start", nil, io.Discard, true)
	if err == nil || n != 0 || !strings.Contains(err.Error(), "too many redirects") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if hits != 6 {
		t.Errorf("hits = %d, want 6 (the first request plus 5 redirects)", hits)
	}
}

func TestDownloadForeignErrorNamesHostHidesQueryAndKeepsRoute(t *testing.T) {
	for _, status := range []int{401, 403} {
		media, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"message":"denied"}`))
		})
		tenant := 0
		var jiraURL string
		jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/_edge/") {
				tenant++
				return
			}
			http.Redirect(w, r, media.URL+"/m/1?token=secret", 302)
		})
		jiraURL = jira.URL
		// No api_url: the route is unsettled, as on a first run.
		c, err := client.New(&config.Config{URL: jiraURL, Email: "me@example.com", Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Download("/rest/api/2/attachment/content/1", nil, io.Discard, true)
		host := strings.TrimPrefix(media.URL, "http://")
		var je *client.Error
		if !errors.As(err, &je) || je.Status != status || !strings.Contains(err.Error(), "from "+host) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "check token") || je.Source != "" {
			t.Fatalf("status %d: err = %v", status, err)
		}
		if tenant != 0 || c.JiraBase() != jiraURL {
			t.Errorf("status %d: tenant lookups %d, base %q", status, tenant, c.JiraBase())
		}
	}
}

func TestDownloadRefusesBadRedirectTargets(t *testing.T) {
	for _, loc := range []string{"ftp://files.example/x?token=secret", "http://example.com/x?token=secret", "//example.com/x"} {
		jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(302)
		})
		c := newDownloader(t, jira.URL)
		n, err := c.Download("/start", nil, io.Discard, true)
		if err == nil || n != 0 || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "refusing redirect") {
			t.Errorf("%s: n=%d err=%v", loc, n, err)
		}
	}
}

func TestDownloadUnfollowableRedirectStaysError(t *testing.T) {
	jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(304)
	})
	c := newDownloader(t, jira.URL)
	_, err := c.Download("/start", nil, io.Discard, true)
	var je *client.Error
	if !errors.As(err, &je) || je.Status != 304 {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadErrorBody(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(404)
		w.Write([]byte(`{"errorMessages":["Attachment not found"],"errors":{}}`))
	})
	var buf strings.Builder
	n, err := c.Download("/rest/api/2/attachment/content/9", nil, &buf, true)
	var je *client.Error
	if !errors.As(err, &je) || je.Status != 404 || !strings.Contains(err.Error(), "Attachment not found") || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestDownloadErrorBodyIsCapped(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(500)
		w.Write([]byte(strings.Repeat("x", 3<<20)))
	})
	_, err := c.Download("/x", nil, io.Discard, true)
	var je *client.Error
	if !errors.As(err, &je) || len(je.Raw) != 1<<20 {
		t.Fatalf("raw len = %d, err %v", len(je.Raw), err)
	}
}

func TestDownloadKeepsGatewayPrefixAndSource(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.WriteHeader(403)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(&config.Config{URL: srv.URL, APIURL: srv.URL + "/ex/jira/CLOUD", Email: "a@x", Token: "t", TokenSource: config.SourceEnv})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Download("/rest/api/2/attachment/content/1", nil, io.Discard, true)
	if path != "/ex/jira/CLOUD/rest/api/2/attachment/content/1" {
		t.Errorf("path = %q", path)
	}
	var je *client.Error
	if !errors.As(err, &je) || je.Status != 403 || je.Source == "" {
		t.Errorf("err = %#v", err)
	}
}

func TestDownloadClientHasNoTotalTimeout(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {})
	if got := c.UploadHTTP().Timeout; got != 0 {
		t.Errorf("Timeout = %v", got)
	}
	bare := &client.Client{BaseURL: "http://x", Email: "a", Token: "t"}
	if got := bare.UploadHTTP().Timeout; got != 0 {
		t.Errorf("bare Timeout = %v", got)
	}
}

func TestSendRedirectHidesQuery(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		w.Header().Set("Location", "https://files.example/a/b?X-Amz-Signature=SECRET#f")
		w.WriteHeader(302)
	})
	err := c.AddComment("K-1", "hi")
	if err == nil || !strings.Contains(err.Error(), "redirected to https://files.example/a/b ") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadSameOriginRedirectErrorKeepsCredentialHint(t *testing.T) {
	jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/next" {
			http.Redirect(w, r, "/next", 302)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		w.Write([]byte(`{"errorMessages":["nope"]}`))
	})
	c := newDownloader(t, jira.URL)
	_, err := c.Download("/rest/api/2/attachment/content/1", nil, io.Discard, true)
	var e *client.Error
	if !errors.As(err, &e) || e.Status != 401 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(e.Service, "download from") || strings.Contains(err.Error(), "no Jira credentials were sent") {
		t.Errorf("same-origin 401 treated as foreign: %v", err)
	}
}

func TestDownloadRedirectIsReportedWithoutFollow(t *testing.T) {
	media, mediaAuth := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("file-bytes"))
	})
	tenant := 0
	jira, _ := redirSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_edge/") {
			tenant++
			return
		}
		http.Redirect(w, r, media.URL+"/m/1?token=secret#f", 302)
	})
	// No api_url: the route is unsettled.
	c, err := client.New(&config.Config{URL: jira.URL, Email: "me@example.com", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	n, err := c.Download("/rest/api/2/attachment/content/10001", url.Values{"redirect": {"false"}}, &buf, false)
	var re *client.RedirectError
	if !errors.As(err, &re) || re.Status != 302 || re.Location != media.URL+"/m/1" {
		t.Fatalf("err = %#v", err)
	}
	want := "jira: GET /rest/api/2/attachment/content/10001: redirected (HTTP 302) to " + media.URL + "/m/1"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
	if strings.Contains(err.Error(), "secret") || n != 0 || buf.Len() != 0 {
		t.Errorf("n=%d buf=%q err=%v", n, buf.String(), err)
	}
	if len(*mediaAuth) != 0 {
		t.Errorf("the target got %d requests", len(*mediaAuth))
	}
	if tenant != 0 || c.JiraBase() != jira.URL {
		t.Errorf("tenant lookups %d, base %q", tenant, c.JiraBase())
	}
}

// transition is FindTransition followed by DoTransition, as `issue transition --apply` does.
func transition(c *client.Client, key, nameOrID string) error {
	tr, err := c.FindTransition(key, nameOrID)
	if err != nil {
		return err
	}
	return c.DoTransition(key, tr.ID)
}
