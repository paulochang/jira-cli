// Package client is a minimal Jira Server/Data Center 9.x REST v2 client.
package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/config"
)

type Client struct {
	BaseURL  string
	Token    string
	Username string
	Password string
	HTTP     *http.Client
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
		msg := strings.TrimSpace(e.Raw)
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		parts = append(parts, msg)
	}
	return fmt.Sprintf("jira: HTTP %d: %s", e.Status, strings.Join(parts, "; "))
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
	return &Client{
		BaseURL:  cfg.URL,
		Token:    cfg.Token,
		Username: cfg.Username,
		Password: cfg.Password,
		HTTP: &http.Client{
			Timeout:   60 * time.Second,
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: tlsCfg},
			// Following a 301/302/303 would replay a POST/PUT as a bodyless GET
			// and report success, so surface redirects as errors instead.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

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
	return c.send(req, out)
}

// Upload attaches a file to an issue (multipart; needs the XSRF opt-out header).
func (c *Client) Upload(path, filename string, data []byte, out any) error {
	var buf bytes.Buffer
	mw := newMultipart(&buf, filename, data)
	req, err := http.NewRequest("POST", c.BaseURL+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw)
	req.Header.Set("X-Atlassian-Token", "no-check")
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	c.authorize(req)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		e := parseError(resp.StatusCode, data)
		if loc := resp.Header.Get("Location"); resp.StatusCode < 400 && loc != "" {
			e.Messages = append(e.Messages, "redirected to "+loc+" (check the Jira URL)")
		}
		return e
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func parseError(status int, data []byte) *Error {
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
	if status == 401 && len(e.Messages) == 0 {
		e.Messages = []string{"unauthorized (check token/credentials)"}
	}
	return e
}
