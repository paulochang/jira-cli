package main

import (
	"encoding/json"
	"errors"
	"os"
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
