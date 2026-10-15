package client_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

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
		b := r.json(t)
		start, max := int(b["startAt"].(float64)), int(b["maxResults"].(float64))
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
		res, _ := c.Search("x", nil, 5)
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
	for _, s := range []string{"Nope", "Start Progress", "Done"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q missing %q", err, s)
		}
	}
	if len(*reqs) != 1 {
		t.Errorf("POST must not be sent for unknown transition; reqs=%d", len(*reqs))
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
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr, method, path = r.Header.Clone(), r.Method, r.URL.Path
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
	if err := c.Attach("ABC-1", "/tmp/some/dir/log.txt", []byte("hello")); err != nil {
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
	if _, err := c.Projects(false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Projects(true); err != nil {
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
	if _, err := c.GetIssue("ACM-1"); err != nil {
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
