package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/paulochang/jira-cli/internal/config"
)

func cmdLogin(args []string) error {
	fs, c := newFlags("login")
	url := fs.String("url", "", "Jira base URL")
	token := fs.String("token", "", "personal access token")
	user := fs.String("user", "", "username (basic auth)")
	pass := fs.String("password", "", "password (basic auth)")
	tokenStdin := fs.Bool("token-stdin", false, "read the token from stdin (keeps it out of argv)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("login takes no arguments, got " + strings.Join(pos, " "))
	}
	// Passwords are used verbatim: they may legitimately start or end with whitespace.
	*url, *token, *user = strings.TrimSpace(*url), strings.TrimSpace(*token), strings.TrimSpace(*user)
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if *token != "" && (*user != "" || *pass != "") {
		return usageError("login: --token cannot be combined with --user/--password")
	}
	if *tokenStdin {
		if *token != "" || *user != "" || *pass != "" {
			return usageError("login: --token-stdin cannot be combined with --token/--user/--password")
		}
		if *token, err = readTokenStdin(); err != nil {
			return err
		}
	}
	cfg, err := config.LoadFile()
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	oldURL, oldInKeychain := cfg.URL, cfg.TokenInKeychain
	if *url != "" {
		// Credentials saved for another server must never be sent to this one.
		// The same goes for TLS settings made for the old server, unless passed again.
		if cfg.URL != "" && !config.SameServer(cfg.URL, *url) {
			cfg.Token, cfg.Username, cfg.Password, cfg.TokenInKeychain = "", "", "", false
			if !set["insecure"] {
				cfg.Insecure = false
			}
			if !set["ca-file"] {
				cfg.CAFile = ""
			}
		}
		cfg.URL = *url
	}
	if *pass != "" && *user == "" && cfg.Username == "" {
		return usageError("login: --password needs --user (no username saved)")
	}
	// A token always wins over user/password, so supplying one kind of
	// credential replaces the other instead of leaving it shadowed.
	if *token != "" {
		cfg.Token, cfg.Username, cfg.Password, cfg.TokenInKeychain = *token, "", "", false
	}
	if *user != "" || *pass != "" {
		cfg.Token, cfg.TokenInKeychain = "", false
		if *user != "" {
			// A saved password belongs to the saved user only.
			if *user != cfg.Username && *pass == "" {
				cfg.Password = ""
			}
			cfg.Username = *user
		}
		if *pass != "" {
			cfg.Password = *pass
		}
	}
	if set["insecure"] {
		cfg.Insecure = c.insecure
	}
	if set["ca-file"] && c.caFile == "" {
		cfg.CAFile = ""
	} else if c.caFile != "" {
		abs, err := filepath.Abs(c.caFile)
		if err != nil {
			return err
		}
		f, err := os.Open(abs)
		if err != nil {
			return fmt.Errorf("--ca-file: %w", err)
		}
		f.Close()
		cfg.CAFile = abs
	}
	if cfg.URL == "" {
		if cfg.URL, err = promptLine(in, "Jira URL", false); err != nil {
			return err
		}
	}
	// A marker whose keychain item is gone (deleted by hand) must not stop the prompt.
	if cfg.TokenInKeychain && !keychainHas(cfg.URL) {
		cfg.TokenInKeychain = false
	}
	// Only prompt for a token when no other credentials were supplied.
	if cfg.Token == "" && cfg.Username == "" && !cfg.TokenInKeychain {
		if cfg.Token, err = promptLine(in, "Personal access token", true); err != nil {
			return err
		}
		cfg.Token = strings.TrimSpace(cfg.Token)
	}
	if cfg.Token == "" && cfg.Username != "" && cfg.Password == "" {
		if _, ok := ttyState(); !ok {
			return usageError("login: --user " + cfg.Username + " needs --password (stdin is not a terminal)")
		}
		if cfg.Password, err = promptLine(in, "Password for "+cfg.Username, true); err != nil {
			return err
		}
	}
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if cfg.URL == "" || (cfg.Token == "" && !cfg.TokenInKeychain && (cfg.Username == "" || cfg.Password == "")) {
		return errors.New("url and token (or user/password) are required")
	}
	where := storeToken(cfg)
	// Drop a keychain token the new settings no longer use (another server, or
	// user/password instead of a token).
	if oldInKeychain && config.Keychain != nil &&
		(!cfg.TokenInKeychain || config.Origin(oldURL) != config.Origin(cfg.URL)) {
		config.Keychain.Delete(config.Origin(oldURL))
	}
	p, err := config.Save(cfg)
	if err != nil {
		return err
	}
	fmt.Println("saved", p+where)
	return nil
}

// storeToken moves a token from cfg into the keychain when there is one, so
// the file keeps only the marker. If the keychain fails, the token stays in
// the 0600 file, with a warning. It returns a note for the "saved" line.
func storeToken(cfg *config.Config) string {
	if cfg.Token == "" {
		if cfg.TokenInKeychain {
			return " (token in the keychain)"
		}
		return ""
	}
	if config.Keychain == nil {
		return ""
	}
	if err := config.Keychain.Set(config.Origin(cfg.URL), cfg.Token); err != nil {
		fmt.Fprintf(stderr, "warning: %v; the token is saved in the config file instead\n", err)
		return ""
	}
	cfg.Token, cfg.TokenInKeychain = "", true
	return " (token in the keychain)"
}

func keychainHas(url string) bool {
	if config.Keychain == nil {
		return false
	}
	_, err := config.Keychain.Get(config.Origin(url))
	return err == nil
}

// readTokenStdin reads a token from all of stdin, trimmed; empty is a usage error.
func readTokenStdin() (string, error) {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("reading token from stdin: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", usageError("--token-stdin: stdin is empty")
	}
	return t, nil
}

// promptLine reads one line from in after printing label to stderr, minus its
// line ending; callers trim what they don't want kept (never for passwords).
// With secret set and stdin a terminal, echo is off while typing.
func promptLine(in *bufio.Reader, label string, secret bool) (string, error) {
	fmt.Fprintf(stderr, "%s: ", label)
	if secret {
		if state, ok := ttyState(); ok {
			restore := hideEcho(state)
			defer restore()
			defer fmt.Fprintln(stderr)
		}
	}
	s, err := in.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", fmt.Errorf("reading %s: %w", label, err)
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// ttyState returns the terminal settings of stdin (via `stty -g`) when stdin
// is a terminal. A pipe, file or /dev/null yields ok == false.
func ttyState() (state string, ok bool) {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return "", false
	}
	cmd := exec.Command("stty", "-g")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// hideEcho turns terminal echo off and returns a func that restores the saved
// state. It is also restored if the prompt is interrupted (SIGINT, SIGTERM, SIGQUIT).
func hideEcho(state string) (restore func()) {
	stty := func(arg string) {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = os.Stdin
		cmd.Run()
	}
	stty("-echo")
	sig := make(chan os.Signal, 1)
	stop := make(chan struct{})
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT)
	go func() {
		select {
		case <-sig:
			stty(state)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-stop:
		}
	}()
	return func() {
		signal.Stop(sig)
		close(stop)
		stty(state)
	}
}
