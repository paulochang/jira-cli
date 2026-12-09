package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/config"
)

func clearEnv(t *testing.T) {
	for _, k := range []string{"JIRA_URL", "JIRA_API_URL", "JIRA_EMAIL", "JIRA_TOKEN", "TEMPO_TOKEN", "TEMPO_URL", "JIRA_CA_FILE", "JIRA_INSECURE"} {
		t.Setenv(k, "")
	}
}

func TestSaveMode0600(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	t.Setenv("JIRA_CONFIG", p)
	got, err := config.Save(&config.Config{URL: "https://j.example", Token: "t"})
	if err != nil || got != p {
		t.Fatalf("save: %q %v", got, err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	// overwriting a looser existing file tightens it
	os.Chmod(p, 0o644)
	if _, err := config.Save(&config.Config{URL: "https://j.example"}); err != nil {
		t.Fatal(err)
	}
	fi, _ = os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode after resave %v", fi.Mode().Perm())
	}
}

func TestEnvOverridesFile(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	if _, err := config.Save(&config.Config{URL: "https://file.example/", Token: "filetok", Email: "file@x"}); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://file.example" || c.Token != "filetok" || c.Email != "file@x" {
		t.Errorf("file values: %+v", c)
	}

	t.Setenv("JIRA_URL", "https://env.example//")
	t.Setenv("JIRA_TOKEN", "envtok")
	t.Setenv("JIRA_INSECURE", "true")
	c, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://env.example" || c.Token != "envtok" || c.Email != "" || !c.Insecure {
		t.Errorf("env overlay: %+v", c)
	}
}

func TestLoadMissingFile(t *testing.T) {
	clearEnv(t)
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("JIRA_URL", "https://x")
	c, err := config.Load()
	if err != nil || c.URL != "https://x" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestLoadFileIgnoresEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{"url":"https://file","token":"file-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIRA_URL", "https://env")
	t.Setenv("JIRA_TOKEN", "env-token")
	t.Setenv("JIRA_EMAIL", "env@x")

	f, err := config.LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if f.URL != "https://file" || f.Token != "file-token" || f.Email != "" {
		t.Fatalf("LoadFile = %+v", f)
	}
	l, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://env" || l.Token != "env-token" || l.Email != "env@x" {
		t.Fatalf("Load = %+v", l)
	}
}

func TestLoadTrimsEnvironmentValues(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	if _, err := config.Save(&config.Config{URL: "https://file.example", Token: "filetok", Email: "file@x"}); err != nil {
		t.Fatal(err)
	}
	// CRLF line endings and an all-whitespace value (which must not clear the file's).
	t.Setenv("JIRA_URL", "https://env.example/\r")
	t.Setenv("JIRA_TOKEN", "  envtok\r\n")
	t.Setenv("JIRA_EMAIL", " \r")
	t.Setenv("JIRA_INSECURE", "true\r")
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://env.example" || c.Token != "envtok" || c.Email != "" || !c.Insecure {
		t.Errorf("Load = %+v", c)
	}
}

func TestSameServer(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"https://jira.example.com", "https://JIRA.example.com/", true},
		{"https://jira.example.com:443", "https://jira.example.com", true},
		{"http://jira.example.com:80/", "http://jira.example.com", true},
		{"https://jira.example.com/jira", "https://jira.example.com", true},
		{"https://jira.example.com", "http://jira.example.com", false},
		{"https://jira.example.com", "https://jira.other.com", false},
		{"https://jira.example.com:8443", "https://jira.example.com", false},
	} {
		if got := config.SameServer(tc.a, tc.b); got != tc.same {
			t.Errorf("SameServer(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestSaveReplacesLooseFileAtomically(t *testing.T) {
	clearEnv(t)
	dir := filepath.Join(t.TempDir(), "d")
	p := filepath.Join(dir, "config.json")
	t.Setenv("JIRA_CONFIG", p)
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(p, []byte(`{"url":"old"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(&config.Config{URL: "https://new", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("leftover files in config dir: %v", ents)
	}
	// A failing save (target is a non-empty directory) leaves no temp file.
	bad := filepath.Join(t.TempDir(), "cfg")
	os.MkdirAll(filepath.Join(bad, "x"), 0o700)
	t.Setenv("JIRA_CONFIG", bad)
	if _, err := config.Save(&config.Config{URL: "u"}); err == nil {
		t.Fatal("expected error")
	}
	if ents, _ := os.ReadDir(filepath.Dir(bad)); len(ents) != 1 {
		t.Errorf("temp file not cleaned up: %v", ents)
	}
}

func TestSaveKeepsSymlink(t *testing.T) {
	clearEnv(t)
	d := t.TempDir()
	target := filepath.Join(d, "dotfiles", "jira.json")
	os.MkdirAll(filepath.Dir(target), 0o700)
	os.WriteFile(target, []byte(`{"url":"https://j.example","token":"old"}`), 0o600)
	link := filepath.Join(d, "cfg", "config.json")
	os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("JIRA_CONFIG", link)
	if _, err := config.Save(&config.Config{URL: "https://j.example", Token: "NEW"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v %v", fi, err)
	}
	data, _ := os.ReadFile(target)
	if !strings.Contains(string(data), `"NEW"`) {
		t.Errorf("target not updated: %s", data)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func TestCloudEnvOverlay(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	os.WriteFile(p, []byte(`{"url":"https://x.atlassian.net","api_url":"https://api.atlassian.com/ex/jira/abc","email":"f@x","tempo_token":"ftempo"}`), 0o600)
	c, err := config.Load()
	if err != nil || c.APIURL != "https://api.atlassian.com/ex/jira/abc" || c.TempoToken != "ftempo" || c.TempoURL != "" {
		t.Fatalf("file: %+v %v", c, err)
	}
	t.Setenv("JIRA_API_URL", " https://gw.example/ex/jira/z/\r")
	t.Setenv("TEMPO_TOKEN", "etempo\r\n")
	t.Setenv("TEMPO_URL", "http://127.0.0.1:9/4/")
	t.Setenv("JIRA_EMAIL", "e@x")
	c, _ = config.Load()
	if c.APIURL != "https://gw.example/ex/jira/z" || c.TempoToken != "etempo" || c.TempoURL != "http://127.0.0.1:9/4" || c.Email != "e@x" {
		t.Errorf("env: %+v", c)
	}
	// TempoURL is env-only: it is never written to the file.
	if _, err := config.Save(c); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); strings.Contains(string(data), "127.0.0.1:9") {
		t.Errorf("TEMPO_URL saved: %s", data)
	}
}

func TestSavedGatewayIsDroppedForAnotherSite(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	os.WriteFile(p, []byte(`{"url":"https://x.atlassian.net","api_url":"https://api.atlassian.com/ex/jira/abc"}`), 0o600)
	t.Setenv("JIRA_URL", "https://y.atlassian.net")
	if c, _ := config.Load(); c.APIURL != "" {
		t.Errorf("api_url kept for another site: %q", c.APIURL)
	}
	t.Setenv("JIRA_URL", "https://X.atlassian.net/")
	if c, _ := config.Load(); c.APIURL == "" {
		t.Error("api_url dropped for the same site")
	}
}

func TestOldPasswordFieldsAreIgnored(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	os.WriteFile(p, []byte(`{"url":"https://x","username":"u","password":"p"}`), 0o600)
	t.Setenv("JIRA_USER", "u")
	t.Setenv("JIRA_PASSWORD", "p")
	c, err := config.Load()
	if err != nil || c.Email != "" || c.Token != "" {
		t.Errorf("%+v %v", c, err)
	}
}

func TestPathTrimsJiraConfig(t *testing.T) {
	want := filepath.Join(t.TempDir(), "jira.json")
	t.Setenv("JIRA_CONFIG", want+"\r")
	if got, err := config.Path(); err != nil || got != want {
		t.Errorf("got %q %v", got, err)
	}
	t.Setenv("JIRA_CONFIG", " \r")
	t.Setenv("HOME", "/h")
	if got, _ := config.Path(); got != filepath.Join("/h", ".config", "jira-cli", "config.json") {
		t.Errorf("default path %q", got)
	}
}

func TestOtherSiteGetsNoSavedCredentials(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	os.WriteFile(p, []byte(`{"url":"https://a.atlassian.net","email":"a@x","token":"atok","tempo_token":"ttok","token_in_keychain":true,"tempo_token_in_keychain":true}`), 0o600)
	t.Setenv("JIRA_URL", "https://b.atlassian.net")
	c, err := config.Load()
	if err != nil || c.Email != "" || c.Token != "" || c.TempoToken != "" || c.TokenInKeychain || c.TempoTokenInKeychain {
		t.Fatalf("%+v %v", c, err)
	}
	// Values the environment supplies are kept.
	t.Setenv("JIRA_EMAIL", "b@x")
	t.Setenv("JIRA_TOKEN", "btok")
	if c, _ = config.Load(); c.Email != "b@x" || c.Token != "btok" || c.TempoToken != "" {
		t.Errorf("%+v", c)
	}
}

func TestURLsMustBeHTTPSExceptLoopback(t *testing.T) {
	clearEnv(t)
	t.Setenv("JIRA_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	for _, ok := range []string{"https://x.atlassian.net", "http://127.0.0.1:8080", "http://localhost:1", "http://[::1]:2"} {
		t.Setenv("JIRA_URL", ok)
		if _, err := config.Load(); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, name := range []string{"JIRA_URL", "JIRA_API_URL", "TEMPO_URL"} {
		clearEnv(t)
		t.Setenv("JIRA_URL", "https://x.atlassian.net")
		t.Setenv(name, "http://evil.example.com")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
