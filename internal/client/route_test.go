package client_test

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

// hostLog is a fake host that records every request it gets.
type hostLog struct {
	mu   sync.Mutex
	reqs []rec
}

func (h *hostLog) add(r rec) { h.mu.Lock(); h.reqs = append(h.reqs, r); h.mu.Unlock() }
func (h *hostLog) paths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var p []string
	for _, r := range h.reqs {
		p = append(p, r.Method+" "+r.Path)
	}
	return p
}

func fakeHost(t *testing.T, h func(r rec, w http.ResponseWriter)) (*httptest.Server, *hostLog) {
	t.Helper()
	log := &hostLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r := rec{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), b}
		log.add(r)
		h(r, w)
	}))
	t.Cleanup(srv.Close)
	return srv, log
}

func basic(email, token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+token))
}

const cloudID = "11111111-2222-3333-4444-555555555555"

// cloudFakes sets up a site that rejects the token (401), serves tenant_info,
// and a gateway (GatewayBase) that accepts it.
func cloudFakes(t *testing.T, siteStatus int, gwFn ...func(rec, http.ResponseWriter)) (site, gw *httptest.Server, siteLog, gwLog *hostLog) {
	t.Helper()
	site, siteLog = fakeHost(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/_edge/tenant_info" {
			io.WriteString(w, `{"cloudId":"`+cloudID+`"}`)
			return
		}
		w.WriteHeader(siteStatus)
		io.WriteString(w, `{"code":`+"401"+`,"message":"Unauthorized"}`)
	})
	gw, gwLog = fakeHost(t, func(r rec, w http.ResponseWriter) {
		if len(gwFn) > 0 {
			gwFn[0](r, w)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.Path, "/attachments") {
			io.WriteString(w, `[]`)
			return
		}
		io.WriteString(w, `{"accountId":"acc-1","displayName":"Ann"}`)
	})
	old := client.GatewayBase
	client.GatewayBase = gw.URL + "/ex/jira"
	t.Cleanup(func() { client.GatewayBase = old })
	return
}

func newCloudClient(t *testing.T, site string, apiURL string) *client.Client {
	t.Helper()
	c, err := client.New(&config.Config{URL: site, APIURL: apiURL, Email: "ann@example.com", Token: "scoped"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSiteAcceptingTheTokenNeedsNoResolution(t *testing.T) {
	site, siteLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"accountId":"a"}`) })
	c := newCloudClient(t, site.URL, "")
	for i := 0; i < 2; i++ {
		if _, err := c.Myself(); err != nil {
			t.Fatal(err)
		}
	}
	if got := siteLog.paths(); len(got) != 2 || got[0] != "GET /rest/api/2/myself" {
		t.Errorf("site requests %v", got)
	}
	if c.Gateway() || c.JiraBase() != site.URL {
		t.Errorf("gateway %v base %q", c.Gateway(), c.JiraBase())
	}
	if a := siteLog.reqs[0].Header.Get("Authorization"); a != basic("ann@example.com", "scoped") {
		t.Errorf("auth %q", a)
	}
}

func TestSite401ResolvesGatewayAndRetriesOnce(t *testing.T) {
	site, siteLog, gw, gwLog := func() (*httptest.Server, *hostLog, *httptest.Server, *hostLog) {
		s, g, sl, gl := cloudFakes(t, 401)
		return s, sl, g, gl
	}()
	_ = gw
	c := newCloudClient(t, site.URL, "")
	me, err := c.Myself()
	if err != nil || me["accountId"] != "acc-1" {
		t.Fatalf("%v %v", me, err)
	}
	if got := strings.Join(siteLog.paths(), ","); got != "GET /rest/api/2/myself,GET /_edge/tenant_info" {
		t.Errorf("site requests: %s", got)
	}
	if h := siteLog.reqs[1].Header.Get("Authorization"); h != "" {
		t.Errorf("tenant_info got credentials: %q", h)
	}
	if got := gwLog.paths(); len(got) != 1 || got[0] != "GET /ex/jira/"+cloudID+"/rest/api/2/myself" {
		t.Errorf("gateway requests: %v", got)
	}
	if a := gwLog.reqs[0].Header.Get("Authorization"); a != basic("ann@example.com", "scoped") {
		t.Errorf("gateway auth %q", a)
	}
	if !c.Gateway() || !strings.HasSuffix(c.JiraBase(), "/ex/jira/"+cloudID) {
		t.Errorf("gateway %v base %q", c.Gateway(), c.JiraBase())
	}
	// The rest of the run goes straight to the gateway.
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	if len(siteLog.paths()) != 2 || len(gwLog.paths()) != 2 {
		t.Errorf("site %v gateway %v", siteLog.paths(), gwLog.paths())
	}
}

func TestRetryReplaysTheBody(t *testing.T) {
	site, gw, _, gwLog := cloudFakes(t, 401)
	_ = gw
	c := newCloudClient(t, site.URL, "")
	if err := c.AddComment("K-1", "hello"); err != nil {
		t.Fatal(err)
	}
	r := gwLog.reqs[0]
	if r.Method != "POST" || string(r.Body) != `{"body":"hello"}` || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("%s %s %q", r.Method, r.Path, r.Body)
	}
}

func TestConfiguredAPIURLSkipsResolution(t *testing.T) {
	site, siteLog := fakeHost(t, func(r rec, w http.ResponseWriter) { t.Errorf("site was contacted: %s", r.Path) })
	api, apiLog := fakeHost(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(401)
		io.WriteString(w, `{"message":"Unauthorized"}`)
	})
	c := newCloudClient(t, site.URL, api.URL)
	if _, err := c.Myself(); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("err = %v", err)
	}
	if len(siteLog.paths()) != 0 || len(apiLog.paths()) != 1 {
		t.Errorf("site %v api %v", siteLog.paths(), apiLog.paths())
	}
	if !c.Gateway() || c.JiraBase() != api.URL {
		t.Errorf("gateway %v base %q", c.Gateway(), c.JiraBase())
	}
}

func TestResolutionFailureKeepsTheOriginal401(t *testing.T) {
	site, siteLog := fakeHost(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/_edge/tenant_info" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(401)
		io.WriteString(w, `{"message":"Unauthorized"}`)
	})
	c := newCloudClient(t, site.URL, "")
	for i := 0; i < 2; i++ {
		if _, err := c.Myself(); err == nil || !strings.Contains(err.Error(), "check token/credentials") {
			t.Errorf("err = %v", err)
		}
	}
	// One lookup per run, not one per request.
	if got := strings.Join(siteLog.paths(), ","); got != "GET /rest/api/2/myself,GET /_edge/tenant_info,GET /rest/api/2/myself" {
		t.Errorf("site requests: %s", got)
	}
	if c.Gateway() {
		t.Error("switched to a gateway without a cloudId")
	}
}

func TestWrongCredentialsFallBackToTheSite(t *testing.T) {
	site, _, _, _ := cloudFakes(t, 401, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(401)
		io.WriteString(w, `{"code":401,"message":"Unauthorized"}`)
	})
	c := newCloudClient(t, site.URL, "")
	if _, err := c.Myself(); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("err = %v", err)
	}
	if c.Gateway() {
		t.Errorf("kept the gateway after it rejected the credentials: %q", c.JiraBase())
	}
}

func TestScopeErrorOnTheGatewayKeepsTheRoute(t *testing.T) {
	site, _, _, _ := cloudFakes(t, 401, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(401)
		io.WriteString(w, `{"code":401,"message":"Unauthorized; scope does not match"}`)
	})
	c := newCloudClient(t, site.URL, "")
	_, _, err := c.Boards("", "", 1)
	if err == nil || !strings.Contains(err.Error(), "token lacks the scope for this API (recreate the API token with the needed scopes)") ||
		strings.Contains(err.Error(), "check token/credentials") {
		t.Errorf("err = %v", err)
	}
	if !c.Gateway() {
		t.Error("route reverted to the site")
	}
}

func TestUploadResolvesTheRouteFirst(t *testing.T) {
	site, gw, siteLog, gwLog := cloudFakes(t, 401)
	_ = gw
	c := newCloudClient(t, site.URL, "")
	if err := c.Attach("K-1", "a.txt", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(siteLog.paths(), ","); got != "GET /rest/api/2/myself,GET /_edge/tenant_info" {
		t.Errorf("site requests (the upload body must never be sent there): %s", got)
	}
	want := "GET /ex/jira/" + cloudID + "/rest/api/2/myself,POST /ex/jira/" + cloudID + "/rest/api/2/issue/K-1/attachments"
	if got := strings.Join(gwLog.paths(), ","); got != want {
		t.Errorf("gateway requests: %s", got)
	}
	// With the route settled, a second upload sends no probe.
	if err := c.Attach("K-1", "b.txt", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if n := len(gwLog.paths()); n != 3 {
		t.Errorf("gateway requests after second upload: %d", n)
	}
}

func TestUploadWithConfiguredRouteSendsNoProbe(t *testing.T) {
	api, apiLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `[]`) })
	c := newCloudClient(t, "https://x.atlassian.net", api.URL)
	if err := c.Attach("K-1", "a.txt", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if got := apiLog.paths(); len(got) != 1 || got[0] != "POST /rest/api/2/issue/K-1/attachments" {
		t.Errorf("requests %v", got)
	}
}

func TestCredentialsNeverCrossHosts(t *testing.T) {
	jira, jiraLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"accountId":"a"}`) })
	tempo, tempoLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `[]`) })
	c, err := client.New(&config.Config{URL: jira.URL, APIURL: jira.URL, Email: "ann@example.com", Token: "JIRA-SECRET",
		TempoToken: "TEMPO-SECRET", TempoURL: tempo.URL + "/4"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	var out []any
	if err := c.DoTempo("GET", "/work-attributes", nil, nil, &out); err != nil {
		t.Fatal(err)
	}
	if got := jiraLog.reqs[0].Header.Get("Authorization"); got != basic("ann@example.com", "JIRA-SECRET") {
		t.Errorf("jira auth %q", got)
	}
	tr := tempoLog.reqs[0]
	if tr.Path != "/4/work-attributes" || tr.Header.Get("Authorization") != "Bearer TEMPO-SECRET" {
		t.Errorf("tempo request %s auth %q", tr.Path, tr.Header.Get("Authorization"))
	}
	for _, r := range jiraLog.reqs {
		if strings.Contains(strings.Join(r.Header.Values("Authorization"), ""), "TEMPO-SECRET") {
			t.Error("Tempo token reached the Jira host")
		}
	}
	for _, r := range tempoLog.reqs {
		if a := r.Header.Get("Authorization"); strings.Contains(a, "JIRA-SECRET") || a == basic("ann@example.com", "JIRA-SECRET") {
			t.Error("Jira credentials reached the Tempo host")
		}
	}
}

func TestTempoRequestsNeverTriggerRouteResolution(t *testing.T) {
	site, siteLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{}`) })
	tempo, _ := fakeHost(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(401)
		io.WriteString(w, `{"errors":[{"message":"Token is invalid"}]}`)
	})
	c, _ := client.New(&config.Config{URL: site.URL, Email: "a@x", Token: "t", TempoToken: "bad", TempoURL: tempo.URL})
	err := c.DoTempo("GET", "/work-attributes", nil, nil, nil)
	if err == nil || err.Error() != "tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid" {
		t.Errorf("err = %v", err)
	}
	if len(siteLog.paths()) != 0 {
		t.Errorf("the Jira site was contacted: %v", siteLog.paths())
	}
}

func TestMissingTempoTokenIsAnErrorOnlyForTempoRequests(t *testing.T) {
	jira, jiraLog := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{}`) })
	c, _ := client.New(&config.Config{URL: jira.URL, APIURL: jira.URL, Email: "a@x", Token: "t"})
	if c.HasTempoToken() {
		t.Error("HasTempoToken")
	}
	if _, err := c.Myself(); err != nil {
		t.Fatal(err)
	}
	err := c.DoTempo("GET", "/work-attributes", nil, nil, nil)
	if err == nil || err.Error() != "no Tempo token configured (run 'jira login --tempo-token-stdin')" {
		t.Errorf("err = %v", err)
	}
	if len(jiraLog.paths()) != 1 {
		t.Errorf("a Tempo request reached the Jira host: %v", jiraLog.paths())
	}
}

func TestTempoDefaultBase(t *testing.T) {
	c, _ := client.New(&config.Config{URL: "https://x", Email: "a@x", Token: "t", TempoToken: "k"})
	if c.TempoBase != "https://api.tempo.io/4" {
		t.Errorf("TempoBase = %q", c.TempoBase)
	}
}

func TestCloudAndTempoErrorBodies(t *testing.T) {
	for name, tc := range map[string]struct{ status, body, want string }{
		"cloud code+message": {"400", `{"code":400,"message":"The 'permissions' query parameter is required."}`, "jira: HTTP 400: The 'permissions' query parameter is required."},
		"tempo errors list":  {"400", `{"errors":[{"message":"Worklog not found"},{"message":"second"}]}`, "jira: HTTP 400: Worklog not found; second"},
		"jira fields":        {"400", `{"errorMessages":[],"errors":{"summary":"required"}}`, "jira: HTTP 400: summary: required"},
		"410 removed":        {"410", `{"errorMessages":["The requested API has been removed."],"errors":{}}`, "jira: HTTP 410: The requested API has been removed."},
	} {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
			w.WriteHeader(map[string]int{"400": 400, "410": 410}[tc.status])
			io.WriteString(w, tc.body)
		})
		if _, err := c.Myself(); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestTransientAnswersDoNotSettleTheRoute(t *testing.T) {
	n := 0
	site, siteLog := fakeHost(t, func(r rec, w http.ResponseWriter) {
		if r.Path == "/_edge/tenant_info" {
			io.WriteString(w, `{"cloudId":"`+cloudID+`"}`)
			return
		}
		n++
		if n == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(401)
	})
	gw, _ := fakeHost(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"accountId":"g"}`) })
	old := client.GatewayBase
	client.GatewayBase = gw.URL + "/ex/jira"
	t.Cleanup(func() { client.GatewayBase = old })
	c := newCloudClient(t, site.URL, "")
	if _, err := c.Myself(); err == nil {
		t.Fatal("expected the 503")
	}
	me, err := c.Myself()
	if err != nil || me["accountId"] != "g" || !c.Gateway() {
		t.Errorf("%v %v gateway=%v (site saw %v)", me, err, c.Gateway(), siteLog.paths())
	}
}

func TestNewRequiresHTTPS(t *testing.T) {
	for name, cfg := range map[string]config.Config{
		"JIRA_URL":     {URL: "http://x.example.com", Email: "a@x", Token: "t"},
		"JIRA_API_URL": {URL: "https://x", APIURL: "http://gw.example.com", Email: "a@x", Token: "t"},
		"TEMPO_URL":    {URL: "https://x", TempoURL: "http://t.example.com", Email: "a@x", Token: "t"},
	} {
		if _, err := client.New(&cfg); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
