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
  login [--url SITE] [--email E] [--token-stdin | --tempo-token-stdin]   verify and save the Jira login and/or the Tempo token (one -stdin flag per run; macOS: tokens in the keychain)
  check [--project KEY] [--url SITE] [--email E] [--token-stdin | --tempo-token-stdin]   verify the credentials, show the route and list what they allow
  me                            show the current user
  serverinfo                    show server information
  version                       show the CLI version and commit
  issue list --jql Q [--limit N (default 50, 0 = all)] [--fields a,b,c]
  issue view KEY... [--fields a,b,c]   (several keys: blocks separated by a blank line, --json an array; one failing key does not stop the rest)
  issue fields --project P [--type T] [--required]   (createmeta: types, or fields of a type)
  issue create --project P --type T --summary S [--description D] [--assignee USER] [--label L]... [--field ID=VALUE]... [--apply]   (dry run unless --apply)
  issue comment KEY [--body B [--apply]] [--limit N (default 20, 0 = all)]   (lists comments without --body; with --body a dry run unless --apply)
  issue transition KEY [--to NAME_OR_ID [--apply]]   (lists transitions without --to; with --to a dry run unless --apply)
  issue assign KEY --user USER | --unassign [--apply]   (dry run unless --apply)
  issue attach KEY FILE [--apply]   (dry run unless --apply)
  issue attachments KEY [--name GLOB]... [--type T]... [--limit N (default 20, 0 = all)]   (files attached to an issue, newest first; the same filters as attachment download)
  attachment download ID... [--dir DIR | -o|--output FILE|DIR|-] [--force] [--dry-run] [--follow-redirects]   (-o: one ID only; - writes to stdout; --dry-run prints the plan and downloads nothing)
  attachment download --issue KEY [--name GLOB]... [--type T]... [--dir DIR] [--force] [--dry-run] [--follow-redirects]   (every attachment of the issue, or the filtered ones; plans and checks everything before any download)
  issue changelog KEY [--field F]... [--limit N (default 20, 0 = all)] [--since D]   (field changes, newest entries, printed oldest to newest; --since D is YYYY-MM-DD in your time zone)
  project list [--lead] [--limit N (default 50, 0 = all)]
  board list [--name S] [--project KEY] [--limit N (default 50, 0 = all)]
  sprint list --board ID [--state active|future|closed] [--limit N (default 50, 0 = all)]
  field list [--search S] [--custom] [--limit N (default 20, 0 = all)]
  tempo list [--from D] [--to D] [--user U] [--issue KEY]...   (Tempo worklogs; default: this week)
  tempo day [--from D] [--to D] [--user U]   (per day: required, logged, remaining hours)
  tempo period [--user U] [--date D]   (approval period containing D, default today; status OPEN, IN_REVIEW or APPROVED)
  tempo accounts KEY [--user U] [--all]   (accounts allowed for an issue, --all adds the non-OPEN ones; DEFAULT = the issue's Account field, LAST = last used in the past 365 days)
  tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A] [--start HH:MM] [--billable H] [--force] [--apply]   (dry run unless --apply)
  tempo log --plan FILE|- [--force] [--apply]   (dry run unless --apply; --plan takes a JSON array or a dry run's --json output)
  tempo edit ID [--hours H] [--comment C] [--account A] [--force] [--apply]   (at least one of --hours, --comment, --account; dry run unless --apply)
  tempo delete ID... [--force] [--apply]   (one or more worklogs; dry run unless --apply; one failing ID does not stop the rest)
  api search TERMS... [--method M] [--limit N (default 20, 0 = all)]   (find a REST endpoint in the embedded OpenAPI index; offline)
  api describe METHOD PATH   (parameters and body of an endpoint, and the jira command that wraps it; offline)
  api get PATH [--paginate] [--limit N (default 100, 0 = all)] [--max-bytes N (default 64 KB, 0 = all)]   (GET any /rest/ path; pruned JSON, --raw verbatim; --limit needs --paginate)
  api post PATH [--input FILE|-] [--dry-run]   (POST to any /rest/ path with an optional JSON body; a WRITE; --dry-run prints "would METHOD PATH" and sends nothing)
  api put PATH [--input FILE|-] [--dry-run]   (PUT to any /rest/ path with an optional JSON body; a WRITE; --dry-run prints "would METHOD PATH" and sends nothing)
  api delete PATH [--dry-run]   (DELETE any /rest/ path; a WRITE; --dry-run prints "would METHOD PATH" and sends nothing; an empty answer prints {"method","path","ok":true})

USER is me, an accountId, an email or a display name; reads accept a single partial name, writes (issue create --assignee, issue assign --user) need it exact; ambiguous is an error listing the candidates.
All commands accept --json (pruned; check's is never pruned), --raw (JSON without pruning), --insecure and --ca-file.
Run 'jira <command> -h' for its flags (e.g. jira issue list -h).
Environment: JIRA_URL JIRA_EMAIL JIRA_TOKEN JIRA_API_URL TEMPO_TOKEN TEMPO_URL JIRA_INSECURE JIRA_CA_FILE JIRA_CONFIG
`

type usageError string

func (e usageError) Error() string { return string(e) }

// currentCmd is the command whose flags parse read last ("issue list"), so a
// usage error raised after parsing can point at that command's own help. run
// resets it; exitCode reads it.
var currentCmd string

// usageHint is a usageError raised before any flag parsing (an unknown
// subcommand) that names the command whose help to read.
type usageHint struct {
	usageError
	cmd string
}

func (e usageHint) Unwrap() error { return e.usageError }

// helpFor is the help invocation a usage error points at: the command's own,
// or the root's when no command is known.
func helpFor(cmd string) string {
	if cmd == "" {
		return "jira help"
	}
	return "jira " + cmd + " -h"
}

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
	fs.Usage = func() { leafUsage(fs) }
	return fs, c
}

// parse allows flags and positionals to be interleaved (e.g. KEY --body B).
// After a "--" terminator every remaining argument is a positional. --raw
// implies --json from here on, so output code only needs to check c.json.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	currentCmd = fs.Name()
	for {
		err := dashValue(fs, args)
		if err == nil {
			err = fs.Parse(args)
		}
		if err != nil && !errors.Is(err, flag.ErrHelp) && asksHelp(args) {
			err = flag.ErrHelp // -h anywhere wins over an earlier flag error
		}
		if err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fs.SetOutput(os.Stdout) // requested help goes to stdout (read at call time, so tests can capture it)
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

// asksHelp reports whether args (up to a "--" terminator) hold a help flag.
func asksHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// terminated reports whether consumed (the arguments fs.Parse used up) ended
// at a "--" terminator, as opposed to "--" being a flag's value ("--body --").
// dashValue rejects a non-bool flag whose value is a separate argument
// starting with "-" (--body --json, --assignee -1): such a value is almost
// always a forgotten value, so it must be written --flag=VALUE. A lone "-"
// (stdin or stdout) is a fine value, and a value that is a help flag asks for
// help. It scans the flags up to the first positional or "--", like Parse.
func dashValue(fs *flag.FlagSet, args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || a[0] != '-' || a == "--" {
			return nil
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		f := fs.Lookup(name)
		if hasValue || f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 == len(args) {
			return nil // Parse reports the missing value
		}
		i++
		switch n := args[i]; {
		case n == "-h" || n == "-help" || n == "--help":
			return flag.ErrHelp
		case len(n) > 1 && n[0] == '-':
			dashes := a[:len(a)-len(strings.TrimLeft(a, "-"))]
			return usageError(fmt.Sprintf("%s%s needs a value; to pass one that starts with -, write %s%s=VALUE", dashes, name, dashes, name))
		}
	}
	return nil
}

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
	var gh groupHelp
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errNoCommand):
		fmt.Fprint(w, usage) // bare `jira` is a request for help
		return 2
	case errors.As(err, &gh):
		if gh.asked {
			return 0 // checkGroup already printed it to stdout
		}
		fmt.Fprint(w, groupUsage(gh.group)) // no subcommand: help as an error, on stderr
		return 2
	case errors.As(err, new(usageError)):
		cmd := currentCmd
		var uh usageHint
		if errors.As(err, &uh) {
			cmd = uh.cmd
		}
		fmt.Fprintf(w, "error: %v\nrun '%s' for usage\n", err, helpFor(cmd))
		return 2
	case errors.As(err, &fe):
		fmt.Fprintf(w, "error: %v\nrun 'jira %s -h' for flags\n", err, fe.cmd)
		return 2
	case errors.As(err, new(batchFailed)):
		return 1 // each failure was reported as it happened
	default:
		fmt.Fprintf(w, "error: %v\n", err)
		return 1
	}
}

var errNoCommand = usageError("missing command")

// groupHelp is returned for a command group without a subcommand (exit 2, like
// a bare jira: exitCode prints the help to stderr) or after -h/help (asked:
// checkGroup has already printed the help to stdout, exit 0).
type groupHelp struct {
	group string
	asked bool
}

func (g groupHelp) Error() string { return g.group + ": missing subcommand" }

// checkGroup returns a groupHelp when args holds no subcommand or a request
// for help in its place, and nil when a subcommand is there to dispatch.
func checkGroup(group string, args []string) error {
	if len(args) == 0 {
		return groupHelp{group: group}
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		fmt.Print(groupUsage(group))
		return groupHelp{group: group, asked: true}
	}
	return nil
}

// groupUsage is the help of a command group: its lines of usage, so the two
// can't drift apart.
func groupUsage(group string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: jira %s <subcommand> [flags]\n\nSubcommands:\n", group)
	for _, l := range strings.Split(usage, "\n") {
		if strings.HasPrefix(l, "  "+group+" ") {
			b.WriteString(l + "\n")
		}
	}
	fmt.Fprintf(&b, "\nRun 'jira %s <subcommand> -h' for its flags.\n", group)
	return b.String()
}

func run(args []string) error {
	if len(args) == 0 {
		return errNoCommand
	}
	currentCmd = ""
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "--help":
		fmt.Print(usage)
		return nil
	case "help":
		return helpPath(rest)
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
	case "field":
		return cmdField(rest)
	case "tempo":
		return cmdTempo(rest)
	case "api":
		return cmdAPI(rest)
	case "attachment":
		return cmdAttachment(rest)
	}
	return unknownCommand(cmd)
}

// unknownCommand is the usage error for a command jira does not have.
func unknownCommand(cmd string) error {
	return usageHint{usageError("unknown command " + cmd + "; commands: " + strings.Join(append(topNames(), "help"), ", ")), ""}
}

// groupNames are the commands that take a subcommand.
var groupNames = []string{"issue", "project", "board", "sprint", "field", "tempo", "api", "attachment"}

// helpPath is `jira help [PATH...]`: the help of that command, the same text
// as `jira PATH -h` (stdout, exit 0). An unknown name lists the valid ones.
func helpPath(path []string) error {
	for len(path) > 0 && contains([]string{"-h", "--help", "help"}, path[len(path)-1]) {
		path = path[:len(path)-1] // `help -h`, `help issue help` ask for the same help
	}
	for _, p := range path {
		if strings.HasPrefix(p, "-") {
			return usageHint{usageError("help takes a command path, e.g. jira help issue list; got " + p), "help"}
		}
	}
	if len(path) == 0 {
		fmt.Print(usage)
		return nil
	}
	if !contains(topNames(), path[0]) {
		return unknownCommand(path[0])
	}
	max := 1
	if subs := subNames(path[0]); contains(groupNames, path[0]) {
		max = 2
		if len(path) > 1 && !contains(subs, path[1]) {
			return unknownSub(path[0], path[1])
		}
	}
	if len(path) > max {
		return usageHint{usageError("help: unexpected argument " + path[max]), "help"}
	}
	return run(append(path, "-h"))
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

// applyFlag adds --apply to a write command: without it the command does its
// reads and checks, prints what it would do and sends no write.
func applyFlag(fs *flag.FlagSet, apply *bool) {
	fs.BoolVar(apply, "apply", false, "send the write (default: dry run, nothing is sent)")
}

// batchFailed is returned after a batch command has reported each failure on
// stderr itself: exit 1 without a second message.
type batchFailed struct{ n int }

func (b batchFailed) Error() string { return fmt.Sprintf("%d failed", b.n) }

// noResults is the status line for an empty list; stdout stays empty.
func noResults() { fmt.Fprintln(stderr, "no results") }

// nothingToDoView is the JSON form of "nothing to do", used by every command.
func nothingToDoView(reason string) map[string]any {
	return map[string]any{"nothingToDo": true, "reason": reason}
}

// nothingToDo reports a write that would change nothing: the reason on
// stderr, and with --json the one-line object on stdout. Nothing is sent.
func nothingToDo(c *common, reason string) error {
	fmt.Fprintln(stderr, "nothing to do: "+reason)
	if c.json {
		s, err := encodeJSON(nothingToDoView(reason))
		if err != nil {
			return err
		}
		fmt.Println(s)
	}
	return nil
}

// batchError reports one failed item of a batch on stderr.
func batchError(id string, err error) {
	if strings.Contains(err.Error(), id) { // the message already names it
		fmt.Fprintf(stderr, "error: %v\n", err)
		return
	}
	fmt.Fprintf(stderr, "error: %s: %v\n", id, err)
}

// dryRun reports what a write would do instead of doing it: the compact JSON
// object (v plus "dryRun":true) or the text lines, then a hint on stderr.
func dryRun(c *common, v map[string]any, lines ...string) error {
	if c.json {
		v["dryRun"] = true
		s, err := encodeJSON(v)
		if err != nil {
			return err
		}
		fmt.Println(s)
	} else {
		for _, l := range lines {
			fmt.Println(l)
		}
	}
	dryRunHint()
	return nil
}

// dryRunHint ends a dry run on stderr.
func dryRunHint() { fmt.Fprintln(stderr, "dry run: add --apply to write") }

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

// maxErrLines is how many lines of a failure list are shown.
const maxErrLines = 5

// capLines keeps the first maxErrLines lines and replaces the rest with
// "+N more".
func capLines(lines []string) []string {
	if len(lines) <= maxErrLines {
		return lines
	}
	out := append([]string(nil), lines[:maxErrLines]...)
	return append(out, fmt.Sprintf("+%d more", len(lines)-maxErrLines))
}
