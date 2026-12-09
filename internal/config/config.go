// Package config loads connection settings from env vars or a 0600 file.
package config

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Config holds the connection settings for Jira Cloud and Tempo Cloud.
type Config struct {
	// URL is the site, e.g. https://x.atlassian.net.
	URL string `json:"url"`
	// APIURL is where Jira requests go when that is not the site: the gateway
	// https://api.atlassian.com/ex/jira/<cloudId>, which scoped tokens need.
	// Resolved by login and check; empty means the site.
	APIURL     string `json:"api_url,omitempty"`
	Email      string `json:"email,omitempty"`
	Token      string `json:"token,omitempty"`
	TempoToken string `json:"tempo_token,omitempty"`
	Insecure   bool   `json:"insecure,omitempty"`
	CAFile     string `json:"ca_file,omitempty"`
	// TokenInKeychain records that login stored the Jira token in Keychain (for
	// this URL's origin) instead of in the file.
	TokenInKeychain bool `json:"token_in_keychain,omitempty"`
	// TempoTokenInKeychain is the same for the Tempo token (account
	// TempoAccount(URL)).
	TempoTokenInKeychain bool `json:"tempo_token_in_keychain,omitempty"`
	// TempoURL overrides the Tempo API base (tests, other regions). It comes
	// from TEMPO_URL only and is never saved.
	TempoURL string `json:"-"`
}

func Path() (string, error) {
	if p := envValue("JIRA_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".config", "jira-cli", "config.json"), nil
}

// LoadFile reads only the config file (no environment overlay). A missing file
// yields an empty config. Use it when the result will be written back, so
// environment values are never persisted.
func LoadFile() (*Config, error) {
	c := &Config{}
	p, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, c); err != nil {
			return nil, errors.New("invalid config file " + p + ": " + err.Error())
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	return c, nil
}

// envValue returns the trimmed value of an environment variable, so CRLF line
// endings or stray spaces never reach a header or URL. All-whitespace counts
// as empty.
func envValue(name string) string { return strings.TrimSpace(os.Getenv(name)) }

// Load reads the config file (if present) and overlays environment variables.
func Load() (*Config, error) {
	c, err := LoadFile()
	if err != nil {
		return nil, err
	}
	fileURL := c.URL
	if v := envValue("JIRA_URL"); v != "" {
		c.URL = v
	}
	if fileURL != "" && !SameServer(fileURL, c.URL) {
		// Everything saved belongs to the saved site: a gateway, the email and
		// both tokens (file or keychain) must never go to another JIRA_URL.
		// Only values the environment supplies below survive.
		c.APIURL, c.Email, c.Token, c.TempoToken = "", "", "", ""
		c.TokenInKeychain, c.TempoTokenInKeychain = false, false
	}
	if v := envValue("JIRA_API_URL"); v != "" {
		c.APIURL = v
	}
	if v := envValue("JIRA_EMAIL"); v != "" {
		c.Email = v
	}
	if v := envValue("JIRA_TOKEN"); v != "" {
		c.Token = v
	}
	if v := envValue("TEMPO_TOKEN"); v != "" {
		c.TempoToken = v
	}
	if v := envValue("TEMPO_URL"); v != "" {
		c.TempoURL = strings.TrimRight(v, "/")
	}
	if v := envValue("JIRA_CA_FILE"); v != "" {
		c.CAFile = v
	}
	if v := envValue("JIRA_INSECURE"); v == "1" || strings.EqualFold(v, "true") {
		c.Insecure = true
	}
	c.URL = strings.TrimRight(c.URL, "/")
	c.APIURL = strings.TrimRight(c.APIURL, "/")
	if err := CheckURL("JIRA_URL", c.URL); err != nil {
		return nil, err
	}
	if err := CheckURL("JIRA_API_URL", c.APIURL); err != nil {
		return nil, err
	}
	if err := CheckURL("TEMPO_URL", c.TempoURL); err != nil {
		return nil, err
	}
	// The keychain is only consulted when login put a token there and no token
	// came from elsewhere. It is looked up by the effective URL, so a JIRA_URL
	// for another site finds nothing rather than this site's tokens.
	if c.Token == "" && c.TokenInKeychain && Keychain != nil {
		t, err := Keychain.Get(Origin(c.URL))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		c.Token = t
	}
	if c.TempoToken == "" && c.TempoTokenInKeychain && Keychain != nil {
		t, err := Keychain.Get(TempoAccount(c.URL))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		c.TempoToken = t
	}
	return c, nil
}

// CheckURL requires an https URL for name (credentials travel to it), except
// for loopback hosts (127.0.0.1, ::1, localhost), which keeps local fakes
// usable. An empty URL is fine: other checks report missing values.
func CheckURL(name, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New(name + " must be an https URL, got " + raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if h := u.Hostname(); u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1") {
		return nil
	}
	return errors.New(name + " must be an https URL (credentials are sent to it), got " + raw)
}

// SameServer reports whether two base URLs name the same scheme and host,
// ignoring case, a trailing slash, the path and a default port.
func SameServer(a, b string) bool {
	return origin(a) == origin(b)
}

func origin(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(raw, "/"))
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") { // IPv6 literal
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

// Save writes the config with 0600 permissions. The data goes to a 0600 temp
// file in the same directory that is renamed over the target, so secrets are
// never visible with looser permissions and a failed write keeps the old file.
// A symlinked config file is written through, so the link survives.
func Save(c *Config) (string, error) {
	p, err := Path()
	if err != nil {
		return "", err
	}
	// Write through a symlinked config (stow, chezmoi) instead of replacing the
	// link; a missing or dangling path keeps its own name.
	target := p
	if r, err := filepath.EvalSymlinks(p); err == nil {
		target = r
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp") // created 0600
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", err
	}
	ok = true
	return p, nil
}
