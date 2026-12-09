// Command jira is a small CLI for Jira Cloud and Tempo Cloud.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

const usage = `jira - Jira Cloud and Tempo Cloud CLI

Usage: jira <command> [flags]

Commands:
  login [--url SITE] [--email E] [--token T | --token-stdin] [--tempo-token T | --tempo-token-stdin]   verify and save the Jira login and/or the Tempo token (macOS: tokens in the keychain)
  check [--project KEY] [--url SITE] [--email E] [--token-stdin | --tempo-token-stdin]   verify the credentials, show the route and list what they allow
  me                            show the current user
  serverinfo                    show server information
  version                       show the CLI version and commit
  issue list --jql Q [--limit N] [--fields a,b,c]
  issue view KEY [--fields a,b,c]
  issue fields --project P [--type T] [--required]   (createmeta: types, or fields of a type)
  issue create --project P --type T --summary S [--description D] [--assignee USER] [--label L]... [--field ID=VALUE]...
  issue comment KEY --body B
  issue transition KEY [--to NAME_OR_ID]   (lists transitions without --to)
  issue assign KEY --user USER | --unassign
  issue attach KEY FILE
  project list [--lead] [--limit N]
  board list [--name S] [--project KEY] [--limit N]
  sprint list --board ID [--state active|future|closed] [--limit N]
  tempo list [--from D] [--to D] [--user U] [--issue KEY]...   (Tempo worklogs; default: this week)
  tempo day [--from D] [--to D] [--user U]   (per day: required, logged, remaining hours)
  tempo period [--user U] [--date D]   (approval period containing D, default today; status OPEN, IN_REVIEW or APPROVED)
  tempo accounts KEY [--user U]   (accounts allowed for an issue; DEFAULT = the issue's Account field, LAST = last used in the past 365 days)
  tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A] [--start HH:MM] [--billable H] [--force] [--apply]
  tempo log --plan FILE|- [--force] [--apply]   (dry run unless --apply; --plan takes a JSON array or a dry run's --json output)
  tempo edit ID [--hours H] [--comment C] [--account A] [--force] [--apply]   (dry run unless --apply)
  tempo delete ID [--force] [--apply]   (dry run unless --apply)

USER is me, an accountId, an email or (part of) a display name; an ambiguous name is an error that lists the candidates.
All commands accept --json (pruned; not for check), --raw (JSON without pruning), --insecure and --ca-file.
Run 'jira <command> -h' for its flags (e.g. jira issue list -h).
Environment: JIRA_URL JIRA_EMAIL JIRA_TOKEN JIRA_API_URL TEMPO_TOKEN TEMPO_URL JIRA_INSECURE JIRA_CA_FILE JIRA_CONFIG
`

type usageError string

func (e usageError) Error() string { return string(e) }

// flagError is a flag parse error. The FlagSet's own output is discarded, so
// exitCode prints the message once plus a hint naming the command (cmd).
type flagError struct {
	error
	cmd string
}

func (e flagError) Unwrap() error { return e.error }

// common holds flags shared by every command.
type common struct {
	json     bool
	raw      bool
	insecure bool
	caFile   string
}

func newFlags(name string) (*flag.FlagSet, *common) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are printed once by exitCode; -h re-enables output in parse
	c := &common{}
	fs.BoolVar(&c.json, "json", false, "print compact JSON (noise pruned)")
	fs.BoolVar(&c.raw, "raw", false, "print JSON without pruning")
	fs.BoolVar(&c.insecure, "insecure", false, "skip TLS verification")
	fs.StringVar(&c.caFile, "ca-file", "", "extra CA bundle (PEM)")
	return fs, c
}

// parse allows flags and positionals to be interleaved (e.g. KEY --body B).
// After a "--" terminator every remaining argument is a positional. --raw
// implies --json from here on, so output code only needs to check c.json.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fs.SetOutput(stderr)
				fs.Usage()
				return nil, err
			}
			return nil, flagError{err, fs.Name()}
		}
		if fs.NArg() == 0 {
			break
		}
		rest := fs.Args()
		if terminated(fs, args[:len(args)-len(rest)]) {
			pos = append(pos, rest...)
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	if f := fs.Lookup("raw"); f != nil && f.Value.String() == "true" {
		if j := fs.Lookup("json"); j != nil {
			j.Value.Set("true")
		}
	}
	return pos, nil
}

// terminated reports whether consumed (the arguments fs.Parse used up) ended
// at a "--" terminator, as opposed to "--" being a flag's value ("--body --").
func terminated(fs *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		a := consumed[i]
		if a == "--" {
			return true
		}
		if len(a) < 2 || a[0] != '-' || strings.Contains(a, "=") {
			continue
		}
		if f := fs.Lookup(strings.TrimLeft(a, "-")); f != nil {
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
				i++ // the next argument is this flag's value
			}
		}
	}
	return false
}

func (c *common) client() (*client.Client, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return c.clientFor(cfg)
}

// clientFor builds a client from cfg plus the --insecure/--ca-file flags.
func (c *common) clientFor(cfg *config.Config) (*client.Client, error) {
	if c.insecure {
		cfg.Insecure = true
	}
	if c.caFile != "" {
		cfg.CAFile = c.caFile
	}
	return client.New(cfg)
}

// stderr is where errors and -h output go; tests replace it.
var stderr io.Writer = os.Stderr

func main() {
	os.Exit(exitCode(run(os.Args[1:]), stderr))
}

// exitCode reports err on w and returns the process exit code: 0 for success
// and help, 2 for usage and flag errors, 1 for everything else.
func exitCode(err error, w io.Writer) int {
	var fe flagError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errNoCommand):
		fmt.Fprint(w, usage) // bare `jira` is a request for help
		return 2
	case errors.As(err, new(usageError)):
		fmt.Fprintf(w, "error: %v\nrun 'jira help' for usage\n", err)
		return 2
	case errors.As(err, &fe):
		fmt.Fprintf(w, "error: %v\nrun 'jira %s -h' for flags\n", err, fe.cmd)
		return 2
	default:
		fmt.Fprintf(w, "error: %v\n", err)
		return 1
	}
}

var errNoCommand = usageError("missing command")

func run(args []string) error {
	if len(args) == 0 {
		return errNoCommand
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "version", "--version":
		return cmdVersion(rest)
	case "login":
		return cmdLogin(rest)
	case "check":
		return cmdCheck(rest)
	case "me":
		return simple("me", rest, (*client.Client).Myself, func(m map[string]any) {
			kv(m, "accountId", "displayName", "emailAddress", "timeZone")
		})
	case "serverinfo":
		return simple("serverinfo", rest, (*client.Client).ServerInfo, func(m map[string]any) {
			kv(m, "deploymentType", "version", "displayUrl")
		})
	case "issue":
		return cmdIssue(rest)
	case "project":
		return cmdProject(rest)
	case "board":
		return cmdBoard(rest)
	case "sprint":
		return cmdSprint(rest)
	case "tempo":
		return cmdTempo(rest)
	}
	return usageError("unknown command " + cmd)
}

// simple runs a no-argument command that returns one JSON object.
func simple(name string, args []string, call func(*client.Client) (map[string]any, error), show func(map[string]any)) error {
	fs, c := newFlags(name)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError(name + ": unexpected argument " + pos[0])
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	m, err := call(cl)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(m)
	}
	show(m)
	return nil
}

func needArgs(pos []string, n int, what string) error {
	if len(pos) != n {
		return usageError("expected " + what)
	}
	return nil
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

// done reports success for commands that don't print Jira's response.
func done(c *common, v any, msg string) error {
	if c.json {
		s, err := encodeJSON(v)
		if err != nil {
			return err
		}
		fmt.Println(s)
		return nil
	}
	fmt.Println(msg)
	return nil
}
