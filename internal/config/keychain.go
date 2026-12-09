package config

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// KeychainStore holds tokens outside the config file, keyed by server origin.
type KeychainStore interface {
	Get(server string) (string, error) // ErrNotFound if there is no token
	Set(server, token string) error
	Delete(server string) error
}

var ErrNotFound = errors.New("no token in the keychain")

// Keychain is the token store used by Load and login: the macOS login
// keychain, nil (no store, tokens stay in the file) elsewhere. Tests replace it.
var Keychain KeychainStore

func init() {
	if runtime.GOOS == "darwin" {
		Keychain = Security{Path: "/usr/bin/security"}
	}
}

// Security stores tokens as generic passwords (service "jira-cli", account =
// server origin) through the macOS security tool. Items it creates trust
// /usr/bin/security, so reading them back never shows a keychain prompt.
type Security struct{ Path string }

const service = "jira-cli"

func (s Security) Get(server string) (string, error) {
	out, err := s.run(nil, "find-generic-password", "-s", service, "-a", server, "-w")
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 44 { // errSecItemNotFound
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("reading the token from the keychain: %w (set JIRA_TOKEN instead if the keychain is locked)", err)
	}
	return strings.TrimRight(out, "\n"), nil
}

// Set passes the token on stdin (`security -i`), never in argv, where other
// processes could see it. That mode doesn't report failures reliably, so the
// token is read back to confirm it was stored.
func (s Security) Set(server, token string) error {
	if strings.ContainsAny(token+server, "\r\n") {
		return errors.New("token and server must not contain line breaks")
	}
	q := func(v string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"` }
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -l %s -w %s\n", service, q(server), q("jira-cli token"), q(token))
	// The tool's output may echo the command, so it is never shown.
	if _, err := s.run([]byte(cmd), "-i"); err != nil {
		return errors.New("saving the token to the keychain failed")
	}
	if got, err := s.Get(server); err != nil || got != token {
		return errors.New("saving the token to the keychain failed")
	}
	return nil
}

func (s Security) Delete(server string) error {
	_, err := s.run(nil, "delete-generic-password", "-s", service, "-a", server)
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 44 {
		return nil
	}
	return err
}

func (s Security) run(stdin []byte, args ...string) (string, error) {
	cmd := exec.Command(s.Path, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// Origin is the keychain account for a base URL: scheme and host, lowercased,
// without a default port or path, so a token is only ever used for the server
// it was saved for.
func Origin(url string) string { return origin(url) }

// TempoAccount is the keychain account of the Tempo token for a site.
func TempoAccount(url string) string { return "tempo:" + origin(url) }
