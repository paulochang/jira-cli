// Package client is a minimal Jira Server/Data Center 9.x REST v2 client.
package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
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

type Client struct {
	BaseURL  string
	Token    string
	Username string
	Password string
	HTTP     *http.Client // JSON requests; has a total-duration timeout
	upload   *http.Client // same transport, no total timeout (slow uploads must not be killed)
}

// Error is a parsed Jira error response.
type Error struct {
	Status   int
	Messages []string
	Fields   map[string]string
	Raw      string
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
	if msg == "" {
		return fmt.Sprintf("jira: HTTP %d", e.Status)
	}
	return fmt.Sprintf("jira: HTTP %d: %s", e.Status, msg)
}

func New(cfg *config.Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("no Jira URL configured (set JIRA_URL or run `jira login`)")
	}
	if cfg.Token == "" && cfg.Username == "" {
		return nil, fmt.Errorf("no credentials configured (set JIRA_TOKEN or run `jira login`)")
	}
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
	// and report success, so surface redirects as errors instead.
	return &Client{
		BaseURL:  cfg.URL,
		Token:    cfg.Token,
		Username: cfg.Username,
		Password: cfg.Password,
		HTTP:     &http.Client{Timeout: 60 * time.Second, Transport: tr, CheckRedirect: noRedirect},
		upload:   &http.Client{Transport: tr, CheckRedirect: noRedirect},
	}, nil
}

// noRedirect makes an http.Client hand back a 3xx response instead of following it.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) authorize(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	} else {
		req.SetBasicAuth(c.Username, c.Password)
	}
}

// Do sends a JSON request. body and out may be nil.
func (c *Client) Do(method, path string, query url.Values, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequest(method, u, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.send(c.HTTP, req, out)
}

// Upload attaches size bytes read from r as a multipart "file" part (needs the
// XSRF opt-out header). The body is streamed with an exact Content-Length, so
// the request is not chunked and the file is never held in memory.
func (c *Client) Upload(path, filename string, r io.Reader, size int64) error {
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
	return c.send(c.uploadClient(), req, nil)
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

func (c *Client) send(hc *http.Client, req *http.Request, out any) error {
	c.authorize(req)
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
		e := parseError(resp.StatusCode, resp.Header, data)
		if loc := resp.Header.Get("Location"); resp.StatusCode < 400 && loc != "" {
			e.Messages = append(e.Messages, "redirected to "+loc+" (check the Jira URL)")
		}
		return e
	}
	var bad bool
	switch {
	case out != nil && len(data) > 0:
		bad = json.Unmarshal(data, out) != nil
	case out == nil && len(bytes.TrimSpace(data)) > 0:
		bad = !json.Valid(data)
	}
	if bad {
		// Typically a captive portal, SSO page or wrong JIRA_URL answering 200 with HTML.
		ct, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
		return fmt.Errorf("jira: %s %s: HTTP %d but response is not JSON (%s): %s",
			req.Method, req.URL.Path, resp.StatusCode, strings.TrimSpace(ct), bodySummary(data, 200))
	}
	return nil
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

func parseError(status int, hdr http.Header, data []byte) *Error {
	e := &Error{Status: status, Raw: string(data)}
	var p struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
		Message       string            `json:"message"`
	}
	if json.Unmarshal(data, &p) == nil {
		e.Messages = p.ErrorMessages
		e.Fields = p.Errors
		if p.Message != "" {
			e.Messages = append(e.Messages, p.Message)
		}
	}
	if len(e.Messages) == 0 && len(e.Fields) == 0 {
		// Not a Jira JSON error (proxy, login page, ...): don't dump the raw body.
		if reason := strings.TrimSpace(hdr.Get("X-Authentication-Denied-Reason")); reason != "" {
			e.Messages = []string{snippet(reason, 200)}
		} else if len(bytes.TrimSpace(data)) > 0 {
			e.Messages = []string{bodySummary(data, 200)}
		}
	}
	if status == 401 {
		// Always carry the hint, whatever filled Messages (an SSO login page's
		// title says nothing about credentials), but never twice.
		const hint = "unauthorized (check token/credentials)"
		if len(e.Messages) == 0 {
			e.Messages = []string{hint}
		} else if !strings.Contains(strings.Join(e.Messages, "; "), "check token/credentials") {
			e.Messages[0] = hint + ": " + e.Messages[0]
		}
	}
	return e
}
