package config

import (
	"os"
	"testing"
)

// TestMain keeps every test away from the real macOS keychain.
func TestMain(m *testing.M) {
	Keychain = nil
	os.Exit(m.Run())
}
