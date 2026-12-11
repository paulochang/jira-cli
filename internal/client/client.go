// Package client is a minimal Jira Cloud REST v2 and Tempo Cloud client.
package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/paulochang/jira-cli/internal/config"
)

// Client talks to two hosts: Jira (Basic email:token, on the site or on the
// Atlassian gateway) and Tempo (Bearer token). Each request picks its
// credentials from the target it is sent to, so neither secret can reach the
// other host.
type Client struct {
	BaseURL    string // Jira base: the site, or the gateway once api_url is set or resolved
	Email      string
	Token      string
	TempoBase  string // Tempo API base (default DefaultTempoBase)
	TempoToken string
	HTTP       *http.Client // JSON requests; has a total-duration timeout
	upload     *http.Client // same transport, no total timeout (slow uploads must not be killed)

	tc tempoCache // answers reused within one run (see tempo.go)

	// Where the credentials came from (config.Source values), for the source
	// note on 401 and 403 errors. Empty means unknown.
	emailSource, tokenSource, tempoTokenSource, tokenShadows, tempoTokenShadows config.Source

	site    string // the configured site; BaseURL's origin until the route changes
	settled bool   // the Jira route is final: api_url set, resolved, or the site accepted the token
}

// DefaultTempoBase is the Tempo Cloud API.
const DefaultTempoBase = "https://api.tempo.io/4"

// GatewayBase is the Atlassian gateway; the Jira target becomes
// GatewayBase + "/" + cloudId when the site rejects the token. A variable so
// tests can point it at a fake.
var GatewayBase = "https://api.atlassian.com/ex/jira"

// target selects the host and credentials of a request.
type target int

const (
	jiraTarget target = iota
	tempoTarget
)

func (t target) String() string {
	if t == tempoTarget {
		return "tempo"
	}
	return "jira"
}

// Error is a parsed Jira or Tempo error response.
type Error struct {
	Status   int
	Messages []string
	Fields   map[string]string
	Raw      string
	Service  string // "jira" (default) or "tempo"
	// Source says where the rejected credential came from, e.g. "token from
	// the keychain". Set on 401 and 403 only; never a value, length or prefix.
	Source string
	// foreign marks an error from a host a download was redirected to: it says
	// nothing about the Jira route, so settleRoute ignores it.
	foreign bool
}

func (e *Error) Error() string {
	var parts []string
	parts = append(parts, e.Messages...)
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, k+": "+e.Fields[k])
	}
	if len(parts) == 0 {
		parts = append(parts, snippet(e.Raw, 200))
	}
	msg := strings.Join(parts, "; ")
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	svc := e.Service
	if svc == "" {
		svc = "jira"
	}
	if msg == "" { // an unknown status with no body
		return fmt.Sprintf("%s: HTTP %d", svc, e.Status)
	}
	if e.Source != "" {
		msg += " (" + e.Source + ")"
	}
	return fmt.Sprintf("%s: HTTP %d: %s", svc, e.Status, msg)
}

// credentialSource describes where the credentials of a target came from, or
// "" when unknown. Jira's covers the email too when its source differs from
// the token's; neither target ever mentions the other's.
func (c *Client) credentialSource(t target) string {
	if t == tempoTarget {
		return tokenPhrase("TEMPO_TOKEN", c.tempoTokenSource, c.tempoTokenShadows, "token from the keychain, saved by jira login", "the keychain token saved by jira login")
	}
	tok := tokenPhrase("JIRA_TOKEN", c.tokenSource, c.tokenShadows, "token from the keychain", "the keychain login saved by jira login")
	if tok == "" {
		return ""
	}
	if c.emailSource != "" && c.emailSource != c.tokenSource {
		var em string
		switch c.emailSource {
		case config.SourceEnv:
			em = "email from JIRA_EMAIL in the environment"
		case config.SourceFile:
			em = "email from the config file"
		case config.SourceFlag:
			em = "email from --email"
		case config.SourceKeychain:
			em = "email from the keychain"
		}
		if em != "" {
			return em + ", " + tok
		}
	}
	return tok
}

func tokenPhrase(env string, src, shadows config.Source, keychain, shadowedKeychain string) string {
	switch src {
	case config.SourceEnv:
		s := "token from " + env + " in the environment"
		switch shadows {
		case config.SourceKeychain:
			s += ", which overrides " + shadowedKeychain
		case config.SourceFile:
			s += ", which overrides the token saved in the config file"
		}
		return s
	case config.SourceKeychain:
		return keychain
	case config.SourceFile:
		return "token from the config file"
	case config.SourceFlag:
		return "token from --token"
	case config.SourceStdin:
		return "token from stdin"
	}
	return ""
}

func New(cfg *config.Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("no Jira URL configured (set JIRA_URL or run `jira login`)")
	}
	if cfg.Token == "" {
		return nil, fmt.Errorf("no credentials configured (set JIRA_TOKEN or run `jira login`)")
	}
	if cfg.Email == "" {
		return nil, fmt.Errorf("no Jira email configured (set JIRA_EMAIL or run `jira login`)")
	}
	for name, u := range map[string]string{"JIRA_URL": cfg.URL, "JIRA_API_URL": cfg.APIURL, "TEMPO_URL": cfg.TempoURL} {
		if err := config.CheckURL(name, u); err != nil {
			return nil, err
		}
	}
	// --insecure and --ca-file apply to every host (site, gateway, Tempo): they
	// exist for corporate TLS proxies. A configured api_url also means no site
	// fallback: an unscoped token needs the site, so leave api_url empty then.
	tlsCfg := &tls.Config{InsecureSkipVerify: cfg.Insecure}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates found in %s", cfg.CAFile)
		}
		tlsCfg.RootCAs = pool
	}
	// Clone the default transport so HTTP/2, proxy and dial/TLS timeouts are kept.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	// Bounds the wait for the response, not the request body, so it is safe for uploads.
	tr.ResponseHeaderTimeout = 60 * time.Second
	// Following a 301/302/303 would replay a POST/PUT as a bodyless GET
	// and report success, so Do, Upload and DoTempo surface redirects as
	// errors. Download (GET only) reports them as *RedirectError, or follows them
	// itself when asked, under its own rules.
	c := &Client{
		BaseURL:    cfg.URL,
		Email:      cfg.Email,
		Token:      cfg.Token,
		TempoBase:  DefaultTempoBase,
		TempoToken: cfg.TempoToken,
		HTTP:       &http.Client{Timeout: 60 * time.Second, Transport: tr, CheckRedirect: noRedirect},
		upload:     &http.Client{Transport: tr, CheckRedirect: noRedirect},
		site:       cfg.URL,

		emailSource: cfg.EmailSource, tokenSource: cfg.TokenSource, tempoTokenSource: cfg.TempoTokenSource,
		tokenShadows: cfg.TokenShadows, tempoTokenShadows: cfg.TempoTokenShadows,
	}
	if cfg.TempoURL != "" {
		c.TempoBase = cfg.TempoURL
	}
	if cfg.APIURL != "" {
		c.BaseURL, c.settled = cfg.APIURL, true
	}
	return c, nil
}

// noRedirect makes an http.Client hand back a 3xx response instead of following it.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// JiraBase is the base URL Jira requests go to now. It changes to the gateway
// when the first request finds the site rejecting the token.
func (c *Client) JiraBase() string { return c.BaseURL }

// Gateway reports whether Jira requests go through the Atlassian gateway
// instead of the site.
func (c *Client) Gateway() bool {
	return c.site != "" && !config.SameServer(c.BaseURL, c.site)
}

// HasTempoToken reports whether a Tempo token is configured.
func (c *Client) HasTempoToken() bool { return c.TempoToken != "" }

// RequireTempo returns the missing-token error when no Tempo token is
// configured, so a command can fail before it sends anything.
func (c *Client) RequireTempo() error {
	if c.TempoToken == "" {
		return errNoTempoToken
	}
	return nil
}

// errNoTempoToken is returned for a Tempo request without a token.
var errNoTempoToken = fmt.Errorf("no Tempo token configured (run 'jira login --tempo-token-stdin')")

// authorize sets the credentials of the request's target.
func (c *Client) authorize(req *http.Request, t target) error {
	if t == tempoTarget {
		if c.TempoToken == "" {
			return errNoTempoToken
		}
		req.Header.Set("Authorization", "Bearer "+c.TempoToken)
		return nil
	}
	if c.Email == "" {
		return fmt.Errorf("no Jira email configured (set JIRA_EMAIL or run `jira login`)")
	}
	req.SetBasicAuth(c.Email, c.Token)
	return nil
}

func (c *Client) base(t target) string {
	if t == tempoTarget {
		if c.TempoBase != "" {
			return c.TempoBase
		}
		return DefaultTempoBase
	}
	return c.BaseURL
}

// Do sends a JSON request to Jira. body and out may be nil.
func (c *Client) Do(method, path string, query url.Values, body, out any) error {
	return c.do(jiraTarget, method, path, query, body, out)
}

// DoTempo sends a JSON request to the Tempo API (base TempoBase, Bearer token).
func (c *Client) DoTempo(method, path string, query url.Values, body, out any) error {
	return c.do(tempoTarget, method, path, query, body, out)
}

func (c *Client) do(t target, method, path string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}
	newReq := func() (*http.Request, error) {
		u := c.base(t) + path
		if len(query) > 0 {
			u += "?" + query.Encode()
		}
		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := http.NewRequest(method, u, rdr)
		if err != nil {
			return nil, err
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	}
	req, err := newReq()
	if err != nil {
		return err
	}
	err = c.send(c.jsonClient(), t, req, out)
	if t == jiraTarget {
		err = c.settleRoute(err, func() error {
			req, err := newReq()
			if err != nil {
				return err
			}
			return c.send(c.jsonClient(), t, req, out)
		})
	}
	return err
}

// settleRoute is the route resolution. Without a settled route, a 401 from the
// site makes it look up the cloudId (unauthenticated), switch to the gateway
// and retry once; any other answer from the site settles the route as it is.
// If the gateway doesn't help either, the route goes back to the site.
func (c *Client) settleRoute(err error, retry func() error) error {
	if c.settled {
		return err
	}
	var e *Error
	if errors.As(err, &e) && e.foreign {
		return err // a redirect target's answer says nothing about the route
	}
	if !errors.As(err, &e) || e.Status != 401 {
		// Settle only on a definite answer: success, or a client error that is
		// not transient. 5xx, 408, 429 and network errors say nothing about the route.
		if err == nil || (errors.As(err, &e) && e.Status >= 400 && e.Status < 500 && e.Status != 408 && e.Status != 429) {
			c.settled = true
		}
		return err
	}
	c.settled = true // one attempt per run, whatever happens
	site := c.BaseURL
	gw, gerr := c.gatewayURL(site)
	if gerr != nil {
		return err // not a Cloud site, or no tenant info: the 401 stands
	}
	c.BaseURL = gw
	rerr := retry()
	var re *Error
	if errors.As(rerr, &re) && re.Status == 401 && !strings.Contains(re.Error(), scopeMismatch) {
		c.BaseURL = site // the gateway rejects the credentials too
	}
	return rerr
}

const scopeMismatch = "scope does not match"

var cloudIDRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// gatewayURL fetches <site>/_edge/tenant_info, without credentials, and builds
// the gateway URL from its cloudId.
func (c *Client) gatewayURL(site string) (string, error) {
	req, err := http.NewRequest("GET", strings.TrimRight(site, "/")+"/_edge/tenant_info", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.jsonClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var ti struct {
		CloudID string `json:"cloudId"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(data, &ti) != nil || !cloudIDRe.MatchString(ti.CloudID) {
		return "", fmt.Errorf("no tenant info at %s", site)
	}
	return strings.TrimRight(GatewayBase, "/") + "/" + ti.CloudID, nil
}

// Upload attaches size bytes read from r as a multipart "file" part (needs the
// XSRF opt-out header). The body is streamed with an exact Content-Length, so
// the request is not chunked and the file is never held in memory. The body
// can't be replayed, so an unsettled Jira route is resolved first with a
// cheap GET myself.
func (c *Client) Upload(path, filename string, r io.Reader, size int64) error {
	if !c.settled {
		if err := c.Do("GET", "/rest/api/2/myself", nil, nil, nil); err != nil {
			return err
		}
	}
	// Write the part header and the trailer into a scratch buffer to learn their exact sizes.
	var scratch bytes.Buffer
	mw := multipart.NewWriter(&scratch)
	if _, err := mw.CreateFormFile("file", filepath.Base(filename)); err != nil {
		return err
	}
	head := append([]byte(nil), scratch.Bytes()...)
	if err := mw.Close(); err != nil {
		return err
	}
	tail := append([]byte(nil), scratch.Bytes()[len(head):]...)

	body := io.MultiReader(bytes.NewReader(head), io.LimitReader(r, size), bytes.NewReader(tail))
	req, err := http.NewRequest("POST", c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(head)) + size + int64(len(tail))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Atlassian-Token", "no-check")
	return c.send(c.uploadClient(), jiraTarget, req, nil)
}

// jsonClient returns HTTP, or a redirect-refusing default for a Client built
// without New.
func (c *Client) jsonClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second, CheckRedirect: noRedirect}
}

// uploadClient returns the client for uploads: the same transport as HTTP but
// no total timeout. A Client built without New derives one from HTTP, so Upload
// neither panics nor follows redirects.
func (c *Client) uploadClient() *http.Client {
	if c.upload != nil {
		return c.upload
	}
	if c.HTTP == nil {
		return &http.Client{CheckRedirect: noRedirect}
	}
	return &http.Client{Transport: c.HTTP.Transport, CheckRedirect: noRedirect}
}

func (c *Client) send(hc *http.Client, t target, req *http.Request, out any) error {
	if err := c.authorize(req, t); err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return c.responseError(t, resp, data)
	}
	var bad bool
	switch {
	case out != nil && len(data) > 0:
		bad = json.Unmarshal(data, out) != nil
	case out == nil && len(bytes.TrimSpace(data)) > 0:
		bad = !json.Valid(data)
	}
	if bad {
		// Typically a captive portal, SSO page or wrong site URL answering 200 with HTML.
		ct, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
		return fmt.Errorf("%s: %s %s: HTTP %d but response is not JSON (%s): %s",
			t, req.Method, req.URL.Path, resp.StatusCode, strings.TrimSpace(ct), bodySummary(data, 200))
	}
	return nil
}

// responseError turns a non-2xx response and its (already read) body into an
// *Error: parsed body, service, credential source on 401/403, and for a 3xx the
// Location without its query string or fragment, since a signed redirect URL
// carries a secret in its query.
func (c *Client) responseError(t target, resp *http.Response, body []byte) *Error {
	e := parseError(resp.StatusCode, body)
	e.Service = t.String()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		e.Source = c.credentialSource(t)
	}
	if loc := resp.Header.Get("Location"); resp.StatusCode < 400 && loc != "" {
		e.Messages = append(e.Messages, "redirected to "+hideQuery(loc)+" (check the Jira URL)")
	}
	return e
}

// hideQuery drops the query string, fragment and user info of a URL. An
// unparsable value is cut at the first '?' or '#'.
func hideQuery(loc string) string {
	if u, err := url.Parse(loc); err == nil {
		u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment, u.User = "", false, "", "", nil
		return u.String()
	}
	if i := strings.IndexAny(loc, "?#"); i >= 0 {
		return loc[:i]
	}
	return loc
}

// maxDownloadError caps how much of an error body Download reads.
const maxDownloadError = 1 << 20

// countWriter counts the bytes written through it.
type countWriter struct {
	w io.Writer
	n int64
}

func (cw *countWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	cw.n += int64(n)
	return n, err
}

// maxRedirects is how many redirects Download follows before giving up.
const maxRedirects = 5

// maxRedirectBody caps how much of a followed redirect's body is drained.
const maxRedirectBody = 64 << 10

// followable reports whether Download follows a redirect with this status.
func followable(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// redirectTargetOK is the scheme rule for a redirect target: https, or http
// only on a loopback host (as config.CheckURL), so tests can use httptest.
func redirectTargetOK(u *url.URL) bool {
	if u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

// RedirectError is what Download returns when Jira answers a followable
// redirect and follow is false. Nothing was requested from the target.
type RedirectError struct {
	Status   int
	Method   string
	Path     string // request path, without query
	Location string // absolute, query and fragment already removed
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("jira: %s %s: redirected (HTTP %d) to %s", e.Method, e.Path, e.Status, e.Location)
}

// Download streams the body of a Jira GET to w and returns the byte count. Any
// content type is accepted (the "2xx must be JSON" rule is Do's). It uses the
// upload client: no total timeout and the shared response-header timeout.
// Callers add redirect=false to query themselves, which makes Jira answer 200
// with the bytes. If Jira redirects anyway (301, 302, 303, 307, 308 with a
// Location; e.g. to the media service with a signed URL) and follow is false,
// the result is a *RedirectError whose Location has no query, and nothing is
// written or requested. With follow, Download follows it itself, building each
// request anew: at most 5 redirects, only to https (http only on loopback),
// and Authorization only to the configured Jira origin, so a signed URL's host
// never sees the credentials. Errors name a redirect target without its query
// string. An unsettled route is resolved as in Do (a RedirectError neither
// settles it nor triggers the fallback); the retry happens only when nothing
// has been written to w yet.
func (c *Client) Download(path string, query url.Values, w io.Writer, follow bool) (int64, error) {
	cw := &countWriter{w: w}
	attempt := func() error {
		base := c.base(jiraTarget)
		u := base + path
		if len(query) > 0 {
			u += "?" + query.Encode()
		}
		cur, err := url.Parse(u)
		if err != nil {
			return err
		}
		for hop := 0; ; hop++ {
			req, err := http.NewRequest("GET", cur.String(), nil)
			if err != nil {
				return err
			}
			// Only the configured Jira origin gets the credentials.
			if config.SameServer(base, cur.String()) {
				if err := c.authorize(req, jiraTarget); err != nil {
					return err
				}
			}
			req.Header.Set("Accept", "*/*")
			resp, err := c.uploadClient().Do(req)
			if err != nil {
				return err
			}
			if followable(resp.StatusCode) && resp.Header.Get("Location") != "" {
				loc := resp.Header.Get("Location")
				io.Copy(io.Discard, io.LimitReader(resp.Body, maxRedirectBody))
				resp.Body.Close()
				if !follow {
					shown := loc
					if next, err := cur.Parse(loc); err == nil {
						shown = next.String()
					}
					return &RedirectError{Status: resp.StatusCode, Method: "GET", Path: req.URL.Path, Location: hideQuery(shown)}
				}
				if hop >= maxRedirects {
					return fmt.Errorf("download: too many redirects (last to %s)", hideQuery(loc))
				}
				next, err := cur.Parse(loc)
				if err != nil {
					return fmt.Errorf("download: bad redirect to %s", hideQuery(loc))
				}
				if !redirectTargetOK(next) {
					return fmt.Errorf("download: refusing redirect to %s (https required)", hideQuery(next.String()))
				}
				cur = next
				continue
			}
			err = func() error {
				defer resp.Body.Close()
				if resp.StatusCode >= 300 {
					data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadError))
					if err != nil {
						return err
					}
					e := c.responseError(jiraTarget, resp, data)
					if !config.SameServer(base, cur.String()) {
						// Not the Jira origin's answer: no credentials were sent, so
						// no credentials hint, and it says nothing about the route.
						e.foreign = true
						e.Source = ""
						e.Service = "jira download from " + cur.Host
						if resp.StatusCode == 401 {
							e.Messages = []string{"unauthorized by the redirect target (no Jira credentials were sent to it)"}
						}
					}
					return e
				}
				_, err := io.Copy(cw, resp.Body)
				return err
			}()
			return err
		}
	}
	err := attempt()
	err = c.settleRoute(err, func() error {
		if cw.n > 0 {
			return err
		}
		return attempt()
	})
	return cw.n, err
}

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// bodySummary describes a non-JSON body briefly: the HTML <title> if there is
// one, else the whitespace-collapsed start of the body.
func bodySummary(data []byte, max int) string {
	s := string(data)
	if m := titleRe.FindStringSubmatch(s); m != nil {
		if t := snippet(m[1], max); t != "" {
			return t
		}
	}
	return snippet(s, max)
}

// snippet collapses whitespace and truncates to at most max bytes on a rune boundary.
func snippet(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// parseError understands Jira's {errorMessages, errors{field: msg}}, Cloud's
// {code, message} and Tempo's {errors:[{message}]}; anything else (proxy, login
// page) is summarised, never dumped.
func parseError(status int, data []byte) *Error {
	e := &Error{Status: status, Raw: string(data)}
	var p struct {
		ErrorMessages []string        `json:"errorMessages"`
		Errors        json.RawMessage `json:"errors"`
		Message       string          `json:"message"`
	}
	if json.Unmarshal(data, &p) == nil {
		e.Messages = p.ErrorMessages
		var fields map[string]string
		var list []struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(p.Errors, &fields) == nil {
			e.Fields = fields
		} else if json.Unmarshal(p.Errors, &list) == nil {
			for _, m := range list {
				if m.Message != "" {
					e.Messages = append(e.Messages, m.Message)
				}
			}
		}
		if p.Message != "" {
			e.Messages = append(e.Messages, p.Message)
		}
	}
	if len(e.Messages) == 0 && len(e.Fields) == 0 && len(bytes.TrimSpace(data)) > 0 {
		e.Messages = []string{bodySummary(data, 200)}
	}
	if status == 401 {
		// Always carry a hint, whatever filled Messages (an SSO login page's
		// title says nothing about credentials), but never twice.
		joined := strings.Join(e.Messages, "; ")
		switch {
		case strings.Contains(joined, scopeMismatch):
			const hint = "token lacks the scope for this API (recreate the API token with the needed scopes)"
			e.Messages[0] = hint + ": " + e.Messages[0]
		case len(e.Messages) == 0:
			e.Messages = []string{credentialsHint}
		case !strings.Contains(joined, "check token/credentials"):
			e.Messages[0] = credentialsHint + ": " + e.Messages[0]
		}
	}
	return e
}

const credentialsHint = "unauthorized (check token/credentials)"
