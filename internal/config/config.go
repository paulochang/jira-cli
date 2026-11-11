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

type Config struct {
	URL      string `json:"url"`
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Insecure bool   `json:"insecure,omitempty"`
	CAFile   string `json:"ca_file,omitempty"`
	// TokenInKeychain records that login stored the token in Keychain (for
	// this URL's origin) instead of in the file.
	TokenInKeychain bool `json:"token_in_keychain,omitempty"`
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

// passwordValue returns JIRA_PASSWORD with only a trailing "\r\n" or "\r"
// (CRLF line ending) removed: a password may legitimately start or end with
// spaces.
func passwordValue() string {
	v := os.Getenv("JIRA_PASSWORD")
	if s, ok := strings.CutSuffix(v, "\r\n"); ok {
		return s
	}
	return strings.TrimSuffix(v, "\r")
}

// Load reads the config file (if present) and overlays environment variables.
func Load() (*Config, error) {
	c, err := LoadFile()
	if err != nil {
		return nil, err
	}
	if v := envValue("JIRA_URL"); v != "" {
		c.URL = v
	}
	if v := envValue("JIRA_TOKEN"); v != "" {
		c.Token = v
	}
	if v := envValue("JIRA_USER"); v != "" {
		c.Username = v
	}
	if v := passwordValue(); v != "" {
		c.Password = v
	}
	if v := envValue("JIRA_CA_FILE"); v != "" {
		c.CAFile = v
	}
	if v := envValue("JIRA_INSECURE"); v == "1" || strings.EqualFold(v, "true") {
		c.Insecure = true
	}
	c.URL = strings.TrimRight(c.URL, "/")
	// The keychain is only consulted when login put the token there and no
	// token came from elsewhere. It is looked up by the effective URL, so a
	// JIRA_URL for another server finds nothing rather than this server's token.
	if c.Token == "" && c.TokenInKeychain && Keychain != nil {
		t, err := Keychain.Get(Origin(c.URL))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		c.Token = t
	}
	return c, nil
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
