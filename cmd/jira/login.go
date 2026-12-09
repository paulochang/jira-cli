package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

func cmdLogin(args []string) error {
	fs, c := newFlags("login")
	url := fs.String("url", "", "Jira site URL, e.g. https://yourcompany.atlassian.net")
	email := fs.String("email", "", "Atlassian account email")
	token := fs.String("token", "", "Jira API token")
	tokenStdin := fs.Bool("token-stdin", false, "read the Jira API token from stdin (keeps it out of argv)")
	tempoToken := fs.String("tempo-token", "", "Tempo API token")
	tempoStdin := fs.Bool("tempo-token-stdin", false, "read the Tempo API token from stdin")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("login takes no arguments, got " + strings.Join(pos, " "))
	}
	*url, *email = strings.TrimSpace(*url), strings.TrimSpace(*email)
	*token, *tempoToken = strings.TrimSpace(*token), strings.TrimSpace(*tempoToken)
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch {
	case *tokenStdin && *tempoStdin:
		return usageError("login: --token-stdin and --tempo-token-stdin both read stdin; use one per run")
	case *tokenStdin && set["token"]:
		return usageError("login: --token-stdin cannot be combined with --token")
	case *tempoStdin && set["tempo-token"]:
		return usageError("login: --tempo-token-stdin cannot be combined with --tempo-token")
	}
	stdinUsed := *tokenStdin || *tempoStdin
	if *tokenStdin {
		if *token, err = readTokenStdin("--token-stdin"); err != nil {
			return err
		}
	}
	if *tempoStdin {
		if *tempoToken, err = readTokenStdin("--tempo-token-stdin"); err != nil {
			return err
		}
	}
	if (set["token"] && *token == "") || (set["tempo-token"] && *tempoToken == "") || (set["email"] && *email == "") || (set["url"] && *url == "") {
		return usageError("login: an empty value was given for --url, --email or a token")
	}
	cfg, err := config.LoadFile()
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	oldURL, oldJiraKC, oldTempoKC := cfg.URL, cfg.TokenInKeychain, cfg.TempoTokenInKeychain
	jiraTouched := *url != "" || *email != "" || *token != "" || set["insecure"] || set["ca-file"] || *tempoToken == ""
	if *url != "" {
		// Credentials saved for another site must never be sent to this one.
		// The same goes for TLS settings made for the old site, unless passed again.
		if cfg.URL != "" && !config.SameServer(cfg.URL, *url) {
			cfg.Token, cfg.Email, cfg.APIURL, cfg.TempoToken = "", "", "", ""
			cfg.TokenInKeychain, cfg.TempoTokenInKeychain = false, false
			if !set["insecure"] {
				cfg.Insecure = false
			}
			if !set["ca-file"] {
				cfg.CAFile = ""
			}
		}
		cfg.URL = *url
	}
	if !jiraTouched {
		// Tempo token alone: keep the saved site, email and Jira token, send nothing.
		if cfg.URL == "" || cfg.Email == "" || (cfg.Token == "" && !cfg.TokenInKeychain) {
			return usageError("login: no Jira login saved yet; give --url, --email and a token first")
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
	// ask prompts for a missing value; with stdin used by a -stdin flag, or no
	// answer available, the value has to come from a flag.
	ask := func(label, flagName string, secret bool) (string, error) {
		if stdinUsed {
			return "", usageError("login: " + flagName + " is required (stdin carries a token)")
		}
		v, err := promptLine(in, label, secret)
		if err != nil {
			return "", usageError("login: " + flagName + " is required (could not read " + label + ")")
		}
		return strings.TrimSpace(v), nil
	}
	if *email != "" {
		cfg.Email = *email
	}
	if *token != "" {
		cfg.Token, cfg.TokenInKeychain = *token, false
	}
	if err := config.CheckURL("--url", cfg.URL); err != nil {
		return usageError("login: " + err.Error())
	}
	if cfg.URL == "" {
		if cfg.URL, err = ask("Jira site URL (https://yourcompany.atlassian.net)", "--url", false); err != nil {
			return err
		}
	}
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if cfg.Email == "" && jiraTouched {
		if cfg.Email, err = ask("Atlassian account email", "--email", false); err != nil {
			return err
		}
	}
	// A marker whose keychain item is gone (deleted by hand) must not stop the prompt.
	if cfg.TokenInKeychain && !keychainHas(config.Origin(cfg.URL)) {
		cfg.TokenInKeychain = false
	}
	if cfg.Token == "" && !cfg.TokenInKeychain && jiraTouched {
		if cfg.Token, err = ask("Jira API token", "--token", true); err != nil {
			return err
		}
	}
	if *tempoToken != "" {
		cfg.TempoToken, cfg.TempoTokenInKeychain = *tempoToken, false
	}
	if cfg.URL == "" || (jiraTouched && (cfg.Email == "" || (cfg.Token == "" && !cfg.TokenInKeychain))) {
		return usageError("login: url, email and token are required")
	}
	route := ""
	if jiraTouched {
		// Prove the Jira credentials and find the route; nothing is saved if they fail.
		vcfg := *cfg
		if vcfg.Token == "" {
			t, err := config.Keychain.Get(config.Origin(cfg.URL))
			if err != nil {
				return fmt.Errorf("reading the saved token: %w", err)
			}
			vcfg.Token = t
		}
		vcfg.APIURL, vcfg.TempoToken = "", ""
		cl, err := client.New(&vcfg)
		if err != nil {
			return err
		}
		if _, err := cl.Myself(); err != nil {
			return fmt.Errorf("login failed, nothing saved: %w", err)
		}
		cfg.APIURL = ""
		route = "site"
		if cl.Gateway() {
			cfg.APIURL, route = cl.JiraBase(), "gateway"
		}
	}
	notes := storeTokens(cfg)
	p, err := config.Save(cfg)
	if err != nil {
		return err
	}
	// Only after a successful save: drop keychain items the new settings no
	// longer use (another site, or a token that now lives in the file).
	if config.Keychain != nil {
		siteChanged := config.Origin(oldURL) != config.Origin(cfg.URL)
		if oldJiraKC && (!cfg.TokenInKeychain || siteChanged) {
			config.Keychain.Delete(config.Origin(oldURL))
		}
		if oldTempoKC && (!cfg.TempoTokenInKeychain || siteChanged) {
			config.Keychain.Delete(config.TempoAccount(oldURL))
		}
	}
	where := ""
	if len(notes) > 0 {
		where = " (" + strings.Join(notes, ", ") + ")"
	}
	fmt.Println("saved", p+where)
	if route != "" {
		fmt.Println("route:", route)
	}
	return nil
}

// storeTokens moves the tokens from cfg into the keychain when there is one,
// so the file keeps only the markers. If the keychain fails, the token stays in
// the 0600 file, with a warning. It returns notes for the "saved" line.
func storeTokens(cfg *config.Config) []string {
	var notes []string
	move := func(tok *string, marker *bool, account, label string) {
		if *tok == "" {
			if *marker {
				notes = append(notes, label+" in the keychain")
			}
			return
		}
		if config.Keychain == nil {
			return
		}
		if err := config.Keychain.Set(account, *tok); err != nil {
			fmt.Fprintf(stderr, "warning: %v; the %s is saved in the config file instead\n", err, label)
			return
		}
		*tok, *marker = "", true
		notes = append(notes, label+" in the keychain")
	}
	move(&cfg.Token, &cfg.TokenInKeychain, config.Origin(cfg.URL), "token")
	move(&cfg.TempoToken, &cfg.TempoTokenInKeychain, config.TempoAccount(cfg.URL), "tempo token")
	return notes
}

// keychainHas reports whether the keychain holds an item for account.
func keychainHas(account string) bool {
	if config.Keychain == nil {
		return false
	}
	_, err := config.Keychain.Get(account)
	return err == nil
}

// readTokenStdin reads a token from all of stdin, trimmed; empty is a usage error.
func readTokenStdin(flagName string) (string, error) {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("reading token from stdin: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", usageError(flagName + ": stdin is empty")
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
