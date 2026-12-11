package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type memKeychain map[string]string

func (m memKeychain) Get(s string) (string, error) {
	if t, ok := m[s]; ok {
		return t, nil
	}
	return "", ErrNotFound
}
func (m memKeychain) Set(s, t string) error { m[s] = t; return nil }
func (m memKeychain) Delete(s string) error { delete(m, s); return nil }

func loadWith(t *testing.T, file string, kc KeychainStore, env map[string]string) *Config {
	t.Helper()
	for _, k := range []string{"JIRA_URL", "JIRA_API_URL", "JIRA_EMAIL", "JIRA_TOKEN", "TEMPO_TOKEN", "TEMPO_URL", "JIRA_CA_FILE", "JIRA_INSECURE"} {
		t.Setenv(k, env[k])
	}
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(file), 0o600)
	t.Setenv("JIRA_CONFIG", p)
	Keychain = kc
	t.Cleanup(func() { Keychain = nil })
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadReadsKeychainToken(t *testing.T) {
	kc := memKeychain{"https://j.example.com": "kc-pat"}
	marked := `{"url":"https://J.example.com/","token_in_keychain":true}`
	if c := loadWith(t, marked, kc, nil); c.Token != "kc-pat" {
		t.Errorf("marked: token = %q", c.Token)
	}
	if c := loadWith(t, `{"url":"https://j.example.com"}`, kc, nil); c.Token != "" {
		t.Errorf("no marker: token = %q", c.Token)
	}
	if c := loadWith(t, marked, kc, map[string]string{"JIRA_TOKEN": "env"}); c.Token != "env" {
		t.Errorf("env token: token = %q", c.Token)
	}
	// A JIRA_URL for another server must not get this server's token.
	if c := loadWith(t, marked, kc, map[string]string{"JIRA_URL": "https://other.example.com"}); c.Token != "" {
		t.Errorf("other server: token = %q", c.Token)
	}
}

func TestLoadReadsTempoKeychainToken(t *testing.T) {
	kc := memKeychain{"https://j.example.com": "kc-jira", "tempo:https://j.example.com": "kc-tempo"}
	both := `{"url":"https://J.example.com/","token_in_keychain":true,"tempo_token_in_keychain":true}`
	if c := loadWith(t, both, kc, nil); c.Token != "kc-jira" || c.TempoToken != "kc-tempo" {
		t.Errorf("both: %q %q", c.Token, c.TempoToken)
	}
	// Each marker is independent.
	onlyTempo := `{"url":"https://j.example.com","tempo_token_in_keychain":true}`
	if c := loadWith(t, onlyTempo, kc, nil); c.Token != "" || c.TempoToken != "kc-tempo" {
		t.Errorf("only tempo: %q %q", c.Token, c.TempoToken)
	}
	if c := loadWith(t, both, kc, map[string]string{"TEMPO_TOKEN": "env"}); c.TempoToken != "env" || c.Token != "kc-jira" {
		t.Errorf("env tempo: %q %q", c.TempoToken, c.Token)
	}
	if c := loadWith(t, both, kc, map[string]string{"JIRA_URL": "https://other.example.com"}); c.Token != "" || c.TempoToken != "" {
		t.Errorf("other site: %q %q", c.Token, c.TempoToken)
	}
	if got := TempoAccount("https://J.example.com:443/x"); got != "tempo:https://j.example.com" {
		t.Errorf("TempoAccount = %q", got)
	}
}

// fakeSecurity writes a stand-in for /usr/bin/security that records its argv
// and stdin, and answers find-generic-password with $FIND_OUT/$FIND_EXIT.
func fakeSecurity(t *testing.T, findOut string, findExit int) (Security, string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "security")
	os.WriteFile(script, []byte(`#!/bin/sh
echo "$*" >> "`+dir+`/argv"
if [ "$1" = "-i" ]; then cat >> "`+dir+`/stdin"; exit 0; fi
if [ "$1" = "find-generic-password" ]; then printf '%s\n' '`+findOut+`'; exit `+strconv.Itoa(findExit)+`; fi
exit 0
`), 0o700)
	return Security{Path: script}, dir
}

func TestSecuritySetPassesTokenOnStdin(t *testing.T) {
	s, dir := fakeSecurity(t, `SE"KR\IT`, 0)
	if err := s.Set("https://j.example.com", `SE"KR\IT`); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if strings.Contains(string(argv), "KR") {
		t.Errorf("token in argv: %q", argv)
	}
	if want := `add-generic-password -U -s jira-cli -a "https://j.example.com" -l "jira-cli token" -w "SE\"KR\\IT"` + "\n"; string(stdin) != want {
		t.Errorf("stdin = %q, want %q", stdin, want)
	}
}

func TestSecuritySetDetectsSilentFailure(t *testing.T) {
	s, _ := fakeSecurity(t, "", 44) // -i "succeeded", but nothing was stored
	if err := s.Set("https://j.example.com", "pat"); err == nil {
		t.Fatal("want an error")
	}
	if err := s.Set("https://j.example.com", "a\nb"); err == nil {
		t.Fatal("line break: want an error")
	}
}

func TestSecurityGetNotFound(t *testing.T) {
	s, _ := fakeSecurity(t, "", 44)
	if _, err := s.Get("https://j.example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	s, _ = fakeSecurity(t, "pat", 0)
	if got, err := s.Get("https://j.example.com"); err != nil || got != "pat" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestLoadRecordsCredentialSources(t *testing.T) {
	kc := memKeychain{"https://j.example.com": "kc-pat", "tempo:https://j.example.com": "kc-tempo"}
	// file: email and token from the file, Tempo from the keychain
	file := `{"url":"https://j.example.com","email":"f@x","token":"ft","tempo_token_in_keychain":true}`
	c := loadWith(t, file, kc, nil)
	if c.EmailSource != SourceFile || c.TokenSource != SourceFile || c.TempoTokenSource != SourceKeychain ||
		c.TokenShadows != "" || c.TempoTokenShadows != "" {
		t.Errorf("file/keychain: %+v", c)
	}
	// keychain token
	c = loadWith(t, `{"url":"https://j.example.com","token_in_keychain":true}`, kc, nil)
	if c.TokenSource != SourceKeychain || c.EmailSource != "" {
		t.Errorf("keychain: %+v", c)
	}
	// env over keychain, env over file, same server
	both := `{"url":"https://j.example.com","email":"f@x","token":"ft","tempo_token_in_keychain":true}`
	c = loadWith(t, both, kc, map[string]string{"JIRA_EMAIL": "e@x", "JIRA_TOKEN": "et", "TEMPO_TOKEN": "tt"})
	if c.EmailSource != SourceEnv || c.TokenSource != SourceEnv || c.TokenShadows != SourceFile ||
		c.TempoTokenSource != SourceEnv || c.TempoTokenShadows != SourceKeychain {
		t.Errorf("env: %+v", c)
	}
	c = loadWith(t, `{"url":"https://j.example.com","token_in_keychain":true}`, kc, map[string]string{"JIRA_TOKEN": "et"})
	if c.TokenShadows != SourceKeychain {
		t.Errorf("keychain shadow: %+v", c)
	}
	// env with nothing saved: no shadow
	c = loadWith(t, `{"url":"https://j.example.com"}`, kc, map[string]string{"JIRA_TOKEN": "et"})
	if c.TokenSource != SourceEnv || c.TokenShadows != "" {
		t.Errorf("nothing saved: %+v", c)
	}
	// another server: saved credentials dropped, so no shadows and no file sources
	c = loadWith(t, both, kc, map[string]string{"JIRA_URL": "https://other.example.com", "JIRA_TOKEN": "et"})
	if c.TokenSource != SourceEnv || c.TokenShadows != "" || c.EmailSource != "" || c.TempoTokenSource != "" || c.TempoTokenShadows != "" {
		t.Errorf("other server: %+v", c)
	}
}

func TestSaveNeverPersistsSources(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	c := &Config{URL: "https://j.example.com", EmailSource: SourceEnv, TokenSource: SourceEnv, TempoTokenSource: SourceKeychain,
		TokenShadows: SourceKeychain, TempoTokenShadows: SourceFile}
	if _, err := Save(c); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	for _, bad := range []string{"env", "keychain", "Source", "Shadows", "source", "shadows"} {
		if strings.Contains(string(data), bad) {
			t.Errorf("saved file mentions %q: %s", bad, data)
		}
	}
}
