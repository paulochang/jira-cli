// Package config loads connection settings from env vars or a 0600 file.
package config

import (
	"encoding/json"
	"errors"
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
}

func Path() (string, error) {
	if p := os.Getenv("JIRA_CONFIG"); p != "" {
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

// Load reads the config file (if present) and overlays environment variables.
func Load() (*Config, error) {
	c, err := LoadFile()
	if err != nil {
		return nil, err
	}
	if v := os.Getenv("JIRA_URL"); v != "" {
		c.URL = v
	}
	if v := os.Getenv("JIRA_TOKEN"); v != "" {
		c.Token = v
	}
	if v := os.Getenv("JIRA_USER"); v != "" {
		c.Username = v
	}
	if v := os.Getenv("JIRA_PASSWORD"); v != "" {
		c.Password = v
	}
	if v := os.Getenv("JIRA_CA_FILE"); v != "" {
		c.CAFile = v
	}
	if v := os.Getenv("JIRA_INSECURE"); v == "1" || strings.EqualFold(v, "true") {
		c.Insecure = true
	}
	c.URL = strings.TrimRight(c.URL, "/")
	return c, nil
}

// Save writes the config with 0600 permissions.
func Save(c *Config) (string, error) {
	p, err := Path()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return "", err
	}
	return p, os.Chmod(p, 0o600)
}
