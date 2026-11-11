package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/config"
)

// TestMain keeps every test away from the real macOS keychain: by default
// there is no store (tokens stay in the config file, as the older login tests
// expect); keychain tests install a fakeKeychain.
func TestMain(m *testing.M) {
	config.Keychain = nil
	os.Exit(m.Run())
}

type fakeKeychain map[string]string

func (f fakeKeychain) Get(server string) (string, error) {
	if t, ok := f[server]; ok {
		return t, nil
	}
	return "", config.ErrNotFound
}
func (f fakeKeychain) Set(server, token string) error { f[server] = token; return nil }
func (f fakeKeychain) Delete(server string) error     { delete(f, server); return nil }

func useFakeKeychain(t *testing.T) fakeKeychain {
	t.Helper()
	f := fakeKeychain{}
	config.Keychain = f
	t.Cleanup(func() { config.Keychain = nil })
	return f
}

type failingKeychain struct{ fakeKeychain }

func (failingKeychain) Set(string, string) error { return errors.New("keychain locked") }

func savedConfig(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("JIRA_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLoginStoresTokenInKeychain(t *testing.T) {
	kc := useFakeKeychain(t)
	out, _, err := runCLI(t, nil, "login", "--url", "https://J.example.com:443/", "--token", "pat-1")
	if err != nil {
		t.Fatal(err)
	}
	if kc["https://j.example.com"] != "pat-1" || len(kc) != 1 {
		t.Errorf("keychain = %v", kc)
	}
	s := savedConfig(t)
	if s["token"] != nil || s["token_in_keychain"] != true {
		t.Errorf("saved = %v", s)
	}
	if !strings.HasSuffix(out, "(token in the keychain)") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginTokenStdinReplacesKeychainToken(t *testing.T) {
	kc := useFakeKeychain(t)
	kc["https://j.example.com"] = "old"
	seedConfig = `{"url":"https://j.example.com","token_in_keychain":true}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "  new-pat \n")
	if _, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--token-stdin"); err != nil {
		t.Fatal(err)
	}
	if kc["https://j.example.com"] != "new-pat" {
		t.Errorf("keychain = %v", kc)
	}
}

func TestLoginTokenStdinErrors(t *testing.T) {
	useFakeKeychain(t)
	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"pat\n", []string{"--token-stdin", "--token", "x"}},
		{"pat\n", []string{"--token-stdin", "--user", "bob"}},
		{" \n", []string{"--url", "https://j.example.com", "--token-stdin"}},
	} {
		withStdin(t, tc.stdin)
		_, _, err := runCLI(t, nil, append([]string{"login"}, tc.args...)...)
		if !errors.As(err, new(usageError)) {
			t.Errorf("%v: err = %v, want usageError", tc.args, err)
		}
	}
}

func TestLoginKeepsKeychainTokenWithoutPrompt(t *testing.T) {
	kc := useFakeKeychain(t)
	kc["https://j.example.com"] = "pat"
	seedConfig = `{"url":"https://j.example.com","token_in_keychain":true}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "") // a prompt would fail on EOF
	if _, _, err := runCLI(t, nil, "login", "--insecure"); err != nil {
		t.Fatal(err)
	}
	if s := savedConfig(t); s["token_in_keychain"] != true || s["insecure"] != true || kc["https://j.example.com"] != "pat" {
		t.Errorf("saved = %v, keychain = %v", s, kc)
	}
}

func TestLoginStaleKeychainMarkerPrompts(t *testing.T) {
	kc := useFakeKeychain(t) // marker set, but the item was deleted by hand
	seedConfig = `{"url":"https://j.example.com","token_in_keychain":true}`
	t.Cleanup(func() { seedConfig = "" })
	withStdin(t, "typed\n")
	if _, _, err := runCLI(t, nil, "login"); err != nil {
		t.Fatal(err)
	}
	if kc["https://j.example.com"] != "typed" {
		t.Errorf("keychain = %v", kc)
	}
}

func TestLoginDropsKeychainTokenItNoLongerUses(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want map[string]string
	}{
		{"user/password", []string{"--user", "bob", "--password", "pw"}, map[string]string{}},
		{"other server", []string{"--url", "https://b.example.com", "--token", "b"}, map[string]string{"https://b.example.com": "b"}},
	} {
		kc := useFakeKeychain(t)
		kc["https://a.example.com"] = "a"
		seedConfig = `{"url":"https://a.example.com","token_in_keychain":true}`
		if _, _, err := runCLI(t, nil, append([]string{"login"}, tc.args...)...); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(kc) != len(tc.want) || kc["https://b.example.com"] != tc.want["https://b.example.com"] {
			t.Errorf("%s: keychain = %v, want %v", tc.name, kc, tc.want)
		}
		if tc.name == "user/password" && savedConfig(t)["token_in_keychain"] != nil {
			t.Errorf("%s: marker kept: %v", tc.name, savedConfig(t))
		}
	}
	seedConfig = ""
}

func TestLoginMovesFileTokenToKeychain(t *testing.T) {
	kc := useFakeKeychain(t)
	seedConfig = `{"url":"https://j.example.com","token":"file-pat"}`
	t.Cleanup(func() { seedConfig = "" })
	if _, _, err := runCLI(t, nil, "login"); err != nil {
		t.Fatal(err)
	}
	if s := savedConfig(t); kc["https://j.example.com"] != "file-pat" || s["token"] != nil {
		t.Errorf("saved = %v, keychain = %v", s, kc)
	}
}

func TestLoginKeychainFailureKeepsTokenInFile(t *testing.T) {
	config.Keychain = failingKeychain{fakeKeychain{}}
	t.Cleanup(func() { config.Keychain = nil })
	var b strings.Builder
	old := stderr
	stderr = &b
	t.Cleanup(func() { stderr = old })
	if _, _, err := runCLI(t, nil, "login", "--url", "https://j.example.com", "--token", "pat"); err != nil {
		t.Fatal(err)
	}
	if s := savedConfig(t); s["token"] != "pat" || s["token_in_keychain"] != nil {
		t.Errorf("saved = %v", s)
	}
	if !strings.Contains(b.String(), "keychain locked") {
		t.Errorf("stderr = %q", b.String())
	}
}
