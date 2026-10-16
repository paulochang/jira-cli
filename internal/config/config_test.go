package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/paulochang/jira-cli/internal/config"
)

func clearEnv(t *testing.T) {
	for _, k := range []string{"JIRA_URL", "JIRA_TOKEN", "JIRA_USER", "JIRA_PASSWORD", "JIRA_CA_FILE", "JIRA_INSECURE"} {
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
	if _, err := config.Save(&config.Config{URL: "https://file.example/", Token: "filetok", Username: "fileuser"}); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://file.example" || c.Token != "filetok" || c.Username != "fileuser" {
		t.Errorf("file values: %+v", c)
	}

	t.Setenv("JIRA_URL", "https://env.example//")
	t.Setenv("JIRA_TOKEN", "envtok")
	t.Setenv("JIRA_INSECURE", "true")
	c, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://env.example" || c.Token != "envtok" || c.Username != "fileuser" || !c.Insecure {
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
	t.Setenv("JIRA_USER", "env-user")

	f, err := config.LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if f.URL != "https://file" || f.Token != "file-token" || f.Username != "" {
		t.Fatalf("LoadFile = %+v", f)
	}
	l, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://env" || l.Token != "env-token" || l.Username != "env-user" {
		t.Fatalf("Load = %+v", l)
	}
}

func TestLoadTrimsEnvironmentValues(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("JIRA_CONFIG", p)
	if _, err := config.Save(&config.Config{URL: "https://file.example", Token: "filetok", Username: "fileuser"}); err != nil {
		t.Fatal(err)
	}
	// CRLF line endings and an all-whitespace value (which must not clear the file's).
	t.Setenv("JIRA_URL", "https://env.example/\r")
	t.Setenv("JIRA_TOKEN", "  envtok\r\n")
	t.Setenv("JIRA_USER", " \r")
	t.Setenv("JIRA_INSECURE", "true\r")
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://env.example" || c.Token != "envtok" || c.Username != "fileuser" || !c.Insecure {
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
