// Command jira is a small CLI for Jira Server/Data Center 9.x.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

const usage = `jira - Jira Server CLI

Usage: jira <command> [flags]

Commands:
  login [--url U] [--token T | --user N --password P]   save connection settings
  me                            show the current user
  serverinfo                    show server information
  issue list --jql Q [--limit N] [--fields a,b,c]
  issue view KEY [--fields a,b,c]
  issue fields --project P [--type T] [--required]   (createmeta: types, or fields of a type)
  issue create --project P --type T --summary S [--description D] [--assignee NAME] [--label L]... [--field ID=VALUE]...
  issue comment KEY --body B
  issue transition KEY [--to NAME_OR_ID]   (lists transitions without --to)
  issue assign KEY --user NAME | --unassign
  issue attach KEY FILE
  project list [--lead] [--limit N]
  board list [--name S] [--project KEY] [--limit N]
  sprint list --board ID [--state active|future|closed] [--limit N]

All commands accept --json (pruned), --raw (JSON without pruning), --insecure and --ca-file.
Environment: JIRA_URL JIRA_TOKEN JIRA_USER JIRA_PASSWORD JIRA_INSECURE JIRA_CA_FILE JIRA_CONFIG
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
	case "login":
		return cmdLogin(rest)
	case "me":
		return simple("me", rest, (*client.Client).Myself, func(m map[string]any) {
			kv(m, "name", "displayName", "emailAddress")
		})
	case "serverinfo":
		return simple("serverinfo", rest, (*client.Client).ServerInfo, func(m map[string]any) {
			kv(m, "version", "deploymentType", "baseUrl")
		})
	case "issue":
		return cmdIssue(rest)
	case "project":
		return cmdProject(rest)
	case "board":
		return cmdBoard(rest)
	case "sprint":
		return cmdSprint(rest)
	}
	return usageError("unknown command " + cmd)
}

// ---- output helpers ----

// noisyKeys are response keys that carry no information for a reader
// (URLs, icons, expand hints); --json drops them, --raw keeps everything.
var noisyKeys = map[string]bool{
	"self": true, "avatarUrls": true, "expand": true, "iconUrl": true, "statusCategory": true,
}

// userKeys are the parent keys under which Jira puts user objects.
var userKeys = map[string]bool{
	"assignee": true, "reporter": true, "creator": true, "author": true, "updateAuthor": true, "lead": true,
}

// shapeNoise lists extra keys to drop from an object, decided by the key it
// sits under (a global list would also delete issue keys, field IDs and
// transition IDs). Users are also recognised by shape (isUser) under any
// parent key; a top-level user object (`me`) has no parent key, so it keeps
// its emailAddress and the rest.
func shapeNoise(parent string, m map[string]any) []string {
	userNoise := []string{"active", "key", "emailAddress", "timeZone"}
	switch {
	case userKeys[parent]:
		if _, ok := m["displayName"]; ok {
			return userNoise
		}
	case parent != "" && isUser(m) && !isIssue(m): // user pickers, watchers, ...
		return userNoise
	case parent == "status":
		return []string{"id", "description"}
	case parent == "issuetype":
		if sub, _ := m["subtask"].(bool); sub { // subtask:true carries meaning
			return []string{"description", "avatarId"}
		}
		return []string{"description", "avatarId", "subtask"}
	case parent == "priority":
		return []string{"id"}
	}
	return nil
}

// isIssue reports whether m looks like an issue (as opposed to a field or
// transition): it has a key and a fields object.
func isIssue(m map[string]any) bool {
	_, hasKey := m["key"].(string)
	_, hasFields := m["fields"].(map[string]any)
	return hasKey && hasFields
}

// prune removes noisy keys, nulls and empty strings/collections, trims
// timestamps to the minute and tidies wiki text (see pruneIn).
func prune(v any) any { return pruneIn("", v) }

// pruneIn is prune with the key the value sits under, which selects the
// per-shape noise rules. Array elements inherit their array's key.
func pruneIn(parent string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range shapeNoise(parent, t) {
			delete(t, k)
		}
		if isIssue(t) {
			delete(t, "id") // redundant next to key
		}
		for k, x := range t {
			if noisyKeys[k] {
				delete(t, k)
				continue
			}
			if x = pruneIn(k, x); x == nil {
				if parent == "" && k == "issues" {
					t[k] = []any{} // issue list --json with no matches
					continue
				}
				delete(t, k)
			} else {
				t[k] = x
			}
		}
		if len(t) == 0 {
			return nil
		}
	case []any:
		for i, x := range t {
			t[i] = pruneIn(parent, x)
		}
		if len(t) == 0 {
			return nil
		}
	case string:
		switch parent {
		case "description", "body":
			t = compactWiki(t)
		default:
			t = strings.ReplaceAll(t, "\r\n", "\n")
		}
		if t == "" {
			return nil
		}
		if m := tsRe.FindStringSubmatch(t); m != nil && m[2] != "" && validDate(m[1]) {
			return m[1] + "T" + m[2] + m[3]
		}
		return t
	}
	return v
}

// encodeJSON is compact JSON without HTML escaping (a < b stays literal).
func encodeJSON(v any) (string, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// printJSON writes compact JSON, pruned unless --raw was given. An empty
// top-level list prints as [] (never {} or null) so consumers can iterate.
func (c *common) printJSON(v any) error {
	rv := reflect.ValueOf(v)
	isList := rv.Kind() == reflect.Slice
	if !c.raw {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var generic any
		if err := json.Unmarshal(b, &generic); err != nil {
			return err
		}
		if v = prune(generic); v == nil {
			v = map[string]any{}
			if isList {
				v = []any{}
			}
		}
	} else if isList && rv.IsNil() {
		v = []any{}
	}
	s, err := encodeJSON(v)
	if err != nil {
		return err
	}
	fmt.Println(s)
	return nil
}

// table prints tab-separated rows: no column padding, which wastes tokens.
func table(header []string, rows [][]string) {
	fmt.Println(strings.Join(header, "\t"))
	for _, r := range rows {
		fmt.Println(strings.Join(r, "\t"))
	}
}

// tsRe matches a Jira timestamp (2026-10-14T03:00:12.345+0200, millis and
// offset optional) or a plain date; the whole string must match.
var tsRe = regexp.MustCompile(`^(\d{4}-\d\d-\d\d)(?:T(\d\d:\d\d):\d\d(?:\.\d+)?([+-]\d\d:?\d\d|Z)?)?$`)

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// date trims a Jira timestamp to its date part. Anything that is not
// entirely a timestamp or date (e.g. "Page-load Time ...") is left alone.
func date(s string) string {
	if m := tsRe.FindStringSubmatch(s); m != nil && validDate(m[1]) {
		return m[1]
	}
	return s
}

var (
	panelRe   = regexp.MustCompile(`\{panel(?::([^}]*))?\}`)
	codeRe    = regexp.MustCompile(`\{(code|noformat)(?::([^}]*))?\}`)
	colorRe   = regexp.MustCompile(`\{color(?::[^}]*)?\}`)
	imageRe   = regexp.MustCompile(`(?i)!([^\s!|][^!|\n]*?\.(?:png|jpe?g|gif|bmp|svg|webp|tiff?))\|[^!\n|]*!`)
	blankRe   = regexp.MustCompile(`\n[ \t\x{a0}]*\n(?:[ \t\x{a0}]*\n)+`)
	spaceRe   = regexp.MustCompile(`[ \t\x{a0}]+\n`)
	langParam = regexp.MustCompile(`^[A-Za-z0-9+#_.-]+$`)
)

// compactWiki strips styling parameters from panels, code, noformat, color
// and image markup, and collapses blank lines. The content of {code} and
// {noformat} blocks is kept byte-for-byte (an unclosed block runs to the end).
func compactWiki(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var parts []string // outside text at even indexes, tag+content at odd ones
	for {
		loc := codeRe.FindStringSubmatchIndex(s)
		if loc == nil {
			parts = append(parts, s)
			break
		}
		parts = append(parts, s[:loc[0]])
		name := s[loc[2]:loc[3]]
		raw := compactCodeTag(s[loc[0]:loc[1]])
		rest := s[loc[1]:]
		end := strings.Index(rest, "{"+name+"}")
		if end < 0 {
			parts = append(parts, raw+rest)
			break
		}
		end += len(name) + 2
		parts = append(parts, raw+rest[:end])
		s = rest[end:]
	}
	for i := 0; i < len(parts); i += 2 {
		parts[i] = compactOutside(parts[i])
	}
	parts[0] = strings.TrimLeft(parts[0], " \t\n\u00a0")
	if last := len(parts) - 1; last%2 == 0 {
		parts[last] = strings.TrimRight(parts[last], " \t\n\u00a0")
	}
	return strings.Join(parts, "")
}

// compactCodeTag drops the styling parameters of an opening {code}/{noformat}
// tag, keeping its language and title.
func compactCodeTag(tag string) string {
	m := codeRe.FindStringSubmatch(tag)
	var keep []string // language and title carry content; the rest is styling
	for i, p := range strings.Split(m[2], "|") {
		if strings.HasPrefix(p, "title=") || i == 0 && m[1] == "code" && langParam.MatchString(p) {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		return "{" + m[1] + "}"
	}
	return "{" + m[1] + ":" + strings.Join(keep, "|") + "}"
}

// compactOutside applies the wiki cleanup rules to text outside code blocks.
func compactOutside(s string) string {
	s = panelRe.ReplaceAllStringFunc(s, func(tag string) string {
		params := panelRe.FindStringSubmatch(tag)[1]
		first, _, _ := strings.Cut(params, "|")
		for _, p := range strings.Split(params, "|") {
			if strings.HasPrefix(p, "title=") {
				return "{panel:" + strings.TrimPrefix(p, "title=") + "}"
			}
		}
		if first != "" && !strings.Contains(first, "=") {
			return "{panel:" + first + "}" // bare title; the rest is styling
		}
		return "{panel}"
	})
	s = colorRe.ReplaceAllString(s, "")
	s = imageRe.ReplaceAllString(s, "!$1!")
	s = spaceRe.ReplaceAllString(s, "\n")
	return blankRe.ReplaceAllString(s, "\n\n")
}

// get walks nested maps and returns the value, or nil if any step is missing.
func get(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

// str returns the value at path as a single-line string ("" if absent).
func str(m map[string]any, path ...string) string {
	switch v := get(m, path...).(type) {
	case nil:
		return ""
	case string:
		return strings.Join(strings.Fields(v), " ")
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// splitFields parses a comma-separated field list.
func splitFields(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// flat renders any JSON value as compact text. Users show as their username,
// compound fields (comments, issue links, attachments, subtasks, worklogs)
// get one compact line per entry, other objects collapse to their display
// name (displayName, name, value, key or summary) and lists are comma-joined.
// Unknown compound objects fall back to pruned JSON.
func flat(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []any:
		if es := entries(t); es != nil {
			return strings.Join(es, "\n")
		}
		parts := make([]string, 0, len(t))
		for _, x := range t {
			if s := flat(x); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		if isUser(t) {
			return t["name"].(string)
		}
		for _, k := range []string{"comments", "worklogs"} { // paged envelopes
			if es, ok := t[k].([]any); ok {
				return flat(es)
			}
		}
		if s, ok := flatEntry(t); ok {
			return s
		}
		for _, k := range []string{"displayName", "name", "value", "key", "summary"} {
			if s, ok := t[k].(string); ok && s != "" {
				return s
			}
		}
		b, err := encodeJSON(prune(t))
		if err != nil || b == "null" {
			return ""
		}
		return b
	default:
		return fmt.Sprint(v)
	}
}

// flatField is flat for a named issue field: a parent renders as "KEY summary".
func flatField(name string, v any) string {
	if m, ok := v.(map[string]any); ok && name == "parent" && isIssue(m) {
		return strings.TrimSpace(str(m, "key") + " " + str(m, "fields", "summary"))
	}
	return flat(v)
}

// isUser reports whether m is a user object: it has name and displayName plus
// at least one other user-only key (so a component or project is not one).
func isUser(m map[string]any) bool {
	if _, ok := m["name"].(string); !ok {
		return false
	}
	if _, ok := m["displayName"].(string); !ok {
		return false
	}
	for _, k := range []string{"key", "emailAddress", "active", "timeZone"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

// flatEntry renders one comment, worklog, issue link, attachment or issue
// (subtask) as a single compact entry.
func flatEntry(m map[string]any) (string, bool) {
	_, hasAuthor := m["author"].(map[string]any)
	switch {
	case hasAuthor && m["body"] != nil: // comment
		who := str(m, "author", "displayName")
		if u := str(m, "author", "name"); u != "" && u != who {
			who = strings.TrimSpace(who + " (" + u + ")")
		}
		body, _ := m["body"].(string)
		return who + " " + date(str(m, "created")) + ": " + compactWiki(body), true
	case m["timeSpent"] != nil: // worklog
		return strings.Join(strings.Fields(str(m, "author", "name")+" "+str(m, "timeSpent")+" "+date(str(m, "started"))), " "), true
	case m["outwardIssue"] != nil || m["inwardIssue"] != nil: // issue link
		dir, other := "outward", m["outwardIssue"]
		if other == nil {
			dir, other = "inward", m["inwardIssue"]
		}
		im, _ := other.(map[string]any)
		return strings.TrimSpace(str(m, "type", dir) + " " + flatIssue(im)), true
	case m["filename"] != nil: // attachment
		s := str(m, "filename")
		if n, ok := m["size"].(float64); ok {
			s += " (" + humanSize(n) + ")"
		}
		return s, true
	case isIssue(m): // subtask
		return flatIssue(m), true
	}
	return "", false
}

// entries returns the rendered entries of a compound list (or of a paged
// comments/worklogs envelope), one string per entry (an entry can span lines),
// or nil when v is not a compound list.
func entries(v any) []string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range []string{"comments", "worklogs"} {
			if es, ok := t[k].([]any); ok {
				return entries(es)
			}
		}
	case []any:
		for _, x := range t {
			if x == nil {
				continue
			}
			if !compound(x) { // the first non-nil element decides
				return nil
			}
			break
		}
		var out []string
		for _, x := range t {
			if s := flat(x); s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// compound reports whether x renders as an entry that deserves its own line.
func compound(x any) bool {
	m, ok := x.(map[string]any)
	if !ok || isUser(m) {
		return false
	}
	_, ok = flatEntry(m)
	return ok
}

// flatIssue renders an issue (or linked issue) as "KEY [status] summary".
func flatIssue(m map[string]any) string {
	s := str(m, "key")
	if st := str(m, "fields", "status", "name"); st != "" {
		s += " [" + st + "]"
	}
	return strings.TrimSpace(s + " " + str(m, "fields", "summary"))
}

func humanSize(n float64) string {
	units := []string{"B", "KB", "MB", "GB"}
	i := 0
	for math.Round(n*10)/10 >= 1024 && i < len(units)-1 { // 1023.96KB rounds up to 1024KB
		n /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatFloat(n, 'f', 0, 64) + "B"
	}
	return strings.TrimSuffix(strconv.FormatFloat(n, 'f', 1, 64), ".0") + units[i]
}

func kv(m map[string]any, keys ...string) {
	for _, k := range keys {
		if s := str(m, k); s != "" {
			fmt.Printf("%s: %s\n", k, s)
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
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

// ---- login ----

func cmdLogin(args []string) error {
	fs, c := newFlags("login")
	url := fs.String("url", "", "Jira base URL")
	token := fs.String("token", "", "personal access token")
	user := fs.String("user", "", "username (basic auth)")
	pass := fs.String("password", "", "password (basic auth)")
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
	cfg, err := config.LoadFile()
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	if *url != "" {
		// Credentials saved for another server must never be sent to this one.
		// The same goes for TLS settings made for the old server, unless passed again.
		if cfg.URL != "" && !config.SameServer(cfg.URL, *url) {
			cfg.Token, cfg.Username, cfg.Password = "", "", ""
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
		cfg.Token, cfg.Username, cfg.Password = *token, "", ""
	}
	if *user != "" || *pass != "" {
		cfg.Token = ""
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
	// Only prompt for a token when no other credentials were supplied.
	if cfg.Token == "" && cfg.Username == "" {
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
	if cfg.URL == "" || (cfg.Token == "" && (cfg.Username == "" || cfg.Password == "")) {
		return errors.New("url and token (or user/password) are required")
	}
	p, err := config.Save(cfg)
	if err != nil {
		return err
	}
	fmt.Println("saved", p)
	return nil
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

// ---- issue ----

func cmdIssue(args []string) error {
	if len(args) == 0 {
		return usageError("issue: missing subcommand")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return issueList(rest)
	case "view":
		return issueView(rest)
	case "create":
		return issueCreate(rest)
	case "fields":
		return issueFields(rest)
	case "comment":
		return issueComment(rest)
	case "transition":
		return issueTransition(rest)
	case "assign":
		return issueAssign(rest)
	case "attach":
		return issueAttach(rest)
	}
	return usageError("unknown issue subcommand " + sub)
}

func needArgs(pos []string, n int, what string) error {
	if len(pos) != n {
		return usageError("expected " + what)
	}
	return nil
}

func issueList(args []string) error {
	fs, c := newFlags("issue list")
	jql := fs.String("jql", "", "JQL query")
	limit := fs.Int("limit", 50, "max issues (0 = all)")
	fieldsFlag := fs.String("fields", "", "comma-separated Jira fields to show as columns after KEY (default status,assignee,summary)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 || *jql == "" {
		return usageError("issue list: --jql is required")
	}
	if *limit < 0 {
		return usageError("--limit must be >= 0")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	fields := splitFields(*fieldsFlag)
	custom := len(fields) > 0
	if !custom {
		fields = []string{"summary", "status", "assignee"}
	}
	res, err := cl.Search(*jql, fields, *limit)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(res)
	}
	if custom {
		rows := make([][]string, len(res.Issues))
		for i, is := range res.Issues {
			rows[i] = []string{is.Key}
			for _, name := range fields {
				rows[i] = append(rows[i], orDash(date(listCell(name, is.Fields[name]))))
			}
		}
		table(append([]string{"KEY"}, fields...), rows)
		if res.Total > len(res.Issues) {
			fmt.Fprintf(stderr, "showing %d of %d issues\n", len(res.Issues), res.Total)
		}
		return nil
	}
	rows := make([][]string, len(res.Issues))
	for i, is := range res.Issues {
		f := map[string]any{"f": is.Fields}
		rows[i] = []string{is.Key, str(f, "f", "status", "name"),
			orDash(str(f, "f", "assignee", "name")), str(f, "f", "summary")}
	}
	table([]string{"KEY", "STATUS", "ASSIGNEE", "SUMMARY"}, rows)
	if res.Total > len(res.Issues) {
		fmt.Fprintf(stderr, "showing %d of %d issues\n", len(res.Issues), res.Total)
	}
	return nil
}

// listCell renders a field as one table cell: whitespace collapsed to single
// spaces, and the entries of a compound list (comments, links, ...) joined
// with " | " so their boundaries survive.
func listCell(name string, v any) string {
	if es := entries(v); es != nil {
		for i, e := range es {
			es[i] = strings.Join(strings.Fields(e), " ")
		}
		return strings.Join(es, " | ")
	}
	return strings.Join(strings.Fields(flatField(name, v)), " ")
}

func issueView(args []string) error {
	fs, c := newFlags("issue view")
	fieldsFlag := fs.String("fields", "", "comma-separated Jira field names to fetch and show (e.g. summary,status,customfield_10010)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue view KEY"); err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	fields := splitFields(*fieldsFlag)
	custom := len(fields) > 0
	if !custom && !c.raw {
		fields = []string{"summary", "issuetype", "status", "priority", "assignee", "reporter", "updated", "labels", "parent", "subtasks", "issuelinks", "description"}
	}
	m, err := cl.GetIssueFields(pos[0], fields)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(m)
	}
	f := func(path ...string) string { return str(m, append([]string{"fields"}, path...)...) }
	row := func(k, v string) {
		if v != "" {
			fmt.Printf("%s: %s\n", k, v)
		}
	}
	row("Key", str(m, "key"))
	if custom {
		for _, name := range fields {
			val := get(m, "fields", name)
			if es := entries(val); es != nil { // like Subtasks/Links: one indented block
				fmt.Printf("%s:\n", name)
				for _, e := range es {
					for i, l := range strings.Split(e, "\n") {
						switch {
						case i == 0:
							fmt.Printf("  %s\n", l)
						case l == "": // no trailing whitespace on blank lines
							fmt.Println()
						default:
							fmt.Printf("    %s\n", l)
						}
					}
				}
				continue
			}
			v := date(flatField(name, val))
			if name == "description" {
				v = compactWiki(v)
			}
			row(name, v)
		}
		return nil
	}
	row("Summary", f("summary"))
	row("Type", f("issuetype", "name"))
	row("Status", f("status", "name"))
	row("Priority", f("priority", "name"))
	row("Assignee", f("assignee", "name"))
	row("Reporter", f("reporter", "name"))
	row("Updated", date(f("updated")))
	if ls, ok := get(m, "fields", "labels").([]any); ok && len(ls) > 0 {
		names := make([]string, len(ls))
		for i, l := range ls {
			names[i] = fmt.Sprint(l)
		}
		row("Labels", strings.Join(names, ","))
	}
	row("Parent", flatField("parent", get(m, "fields", "parent")))
	for _, name := range []string{"subtasks", "issuelinks"} {
		if s := flat(get(m, "fields", name)); s != "" {
			fmt.Printf("%s:\n  %s\n", map[string]string{"subtasks": "Subtasks", "issuelinks": "Links"}[name],
				strings.ReplaceAll(s, "\n", "\n  "))
		}
	}
	if d, _ := get(m, "fields", "description").(string); d != "" {
		fmt.Printf("\n%s\n", compactWiki(d))
	}
	return nil
}

// parseExtra turns ID=VALUE pairs into a field map. VALUE is decoded as JSON
// when it parses as JSON (object, array, number, bool, null or a quoted string,
// which is how to force a numeric-looking value to stay a string); otherwise it is a plain string.
func parseExtra(pairs []string) (map[string]any, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(pairs))
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("--field %q must be ID=VALUE", kv)
		}
		dec := json.NewDecoder(strings.NewReader(v))
		dec.UseNumber() // keep large integers exact
		var j any
		if dec.Decode(&j) == nil && dec.Decode(new(any)) == io.EOF {
			out[strings.TrimSpace(k)] = j
			continue
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func issueCreate(args []string) error {
	fs, c := newFlags("issue create")
	var p client.CreateParams
	var labels multi
	fs.StringVar(&p.Project, "project", "", "project key")
	fs.StringVar(&p.Type, "type", "", "issue type name")
	fs.StringVar(&p.Summary, "summary", "", "summary")
	fs.StringVar(&p.Description, "description", "", "description (wiki markup)")
	fs.StringVar(&p.Assignee, "assignee", "", "assignee username")
	fs.Var(&labels, "label", "label (repeatable)")
	var extra multi
	fs.Var(&extra, "field", "extra field as ID=VALUE, repeatable; VALUE may be JSON, e.g. customfield_10010='{\"value\":\"X\"}'")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 || p.Project == "" || p.Type == "" || p.Summary == "" {
		return usageError("issue create: --project, --type and --summary are required")
	}
	p.Labels = labels
	if p.Extra, err = parseExtra(extra); err != nil {
		return usageError("issue create: " + err.Error())
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	m, err := cl.CreateIssue(p)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(m)
	}
	fmt.Println(str(m, "key"))
	return nil
}

// allowedNames lists every allowed value's name, | separated. There is no
// cap: a truncated list forces a much larger --json rerun to find a value.
func allowedNames(v any) string {
	vals, _ := v.([]any)
	var names []string
	for _, x := range vals {
		if s := flat(x); s != "" {
			names = append(names, s)
		}
	}
	return strings.Join(names, "|")
}

// issueFields shows what `issue create` needs for a project (Jira 9 createmeta).
func issueFields(args []string) error {
	fs, c := newFlags("issue fields")
	project := fs.String("project", "", "project key")
	typ := fs.String("type", "", "issue type name or ID (omit to list issue types)")
	required := fs.Bool("required", false, "only required fields")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 || *project == "" {
		return usageError("issue fields: --project is required")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	types, err := cl.CreateMetaTypes(*project)
	if err != nil {
		return err
	}
	if *typ == "" {
		if c.json {
			return c.printJSON(types)
		}
		rows := make([][]string, len(types))
		for i, t := range types {
			rows[i] = []string{str(t, "id"), str(t, "name")}
		}
		table([]string{"ID", "NAME"}, rows)
		return nil
	}
	id := ""
	for _, t := range types {
		if str(t, "id") == *typ || strings.EqualFold(str(t, "name"), *typ) {
			id = str(t, "id")
			break
		}
	}
	if id == "" {
		return fmt.Errorf("no issue type %q in %s (run without --type to list them)", *typ, *project)
	}
	fields, err := cl.CreateMetaFields(*project, id)
	if err != nil {
		return err
	}
	if *required {
		fields = slices.DeleteFunc(fields, func(f map[string]any) bool {
			req, _ := f["required"].(bool)
			return !req
		})
	}
	if c.json {
		return c.printJSON(fields)
	}
	var rows [][]string
	for _, f := range fields {
		req, _ := f["required"].(bool)
		mark := "-"
		if req {
			mark = "yes"
		}
		kind := str(f, "schema", "type")
		if it := str(f, "schema", "items"); it != "" {
			kind += "<" + it + ">"
		}
		rows = append(rows, []string{str(f, "fieldId"), str(f, "name"), mark, kind, orDash(allowedNames(f["allowedValues"]))})
	}
	table([]string{"FIELD", "NAME", "REQ", "TYPE", "ALLOWED"}, rows)
	return nil
}

func issueComment(args []string) error {
	fs, c := newFlags("issue comment")
	body := fs.String("body", "", "comment text (wiki markup)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue comment KEY --body B"); err != nil {
		return err
	}
	if *body == "" {
		return usageError("issue comment: --body is required")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.AddComment(pos[0], *body); err != nil {
		return err
	}
	return done(c, map[string]any{"key": pos[0], "commented": true}, "commented on "+pos[0])
}

func issueTransition(args []string) error {
	fs, c := newFlags("issue transition")
	to := fs.String("to", "", "transition name or ID")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue transition KEY [--to NAME_OR_ID]"); err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if *to != "" {
		if err := cl.Transition(pos[0], *to); err != nil {
			return err
		}
		return done(c, map[string]any{"key": pos[0], "transition": *to}, pos[0]+" transitioned via "+*to)
	}
	ts, err := cl.Transitions(pos[0])
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(ts)
	}
	rows := make([][]string, len(ts))
	for i, t := range ts {
		rows[i] = []string{t.ID, t.Name, t.To.Name}
	}
	table([]string{"ID", "NAME", "TO"}, rows)
	return nil
}

func issueAssign(args []string) error {
	fs, c := newFlags("issue assign")
	user := fs.String("user", "", "username (empty to unassign)")
	unassign := fs.Bool("unassign", false, "remove the assignee")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue assign KEY --user NAME | --unassign"); err != nil {
		return err
	}
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "user" })
	if !set && !*unassign {
		return usageError("issue assign: --user or --unassign is required")
	}
	if set && *unassign {
		return usageError("issue assign: --user and --unassign are mutually exclusive")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.Assign(pos[0], *user); err != nil {
		return err
	}
	msg := pos[0] + " assigned to " + *user
	if *user == "" {
		msg = pos[0] + " unassigned"
	}
	return done(c, map[string]any{"key": pos[0], "assignee": nilIfEmpty(*user)}, msg)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func issueAttach(args []string) error {
	fs, c := newFlags("issue attach")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 2, "issue attach KEY FILE"); err != nil {
		return err
	}
	// Stat before Open: opening a named FIFO would block until a writer shows up.
	info, err := os.Stat(pos[1])
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory, not a file", pos[1])
	}
	f, err := os.Open(pos[1])
	if err != nil {
		return err
	}
	defer f.Close()
	size := info.Size()
	if !info.Mode().IsRegular() {
		// Pipes, FIFOs and devices (/dev/stdin, <(cmd)) have no known length:
		// spool to a temp file so the upload gets an exact Content-Length.
		tmp, err := os.CreateTemp("", "jira-attach-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if size, err = io.Copy(tmp, f); err != nil {
			return err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		f = tmp
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.Attach(pos[0], pos[1], f, size); err != nil {
		return err
	}
	return done(c, map[string]any{"key": pos[0], "attached": pos[1]}, "attached "+pos[1]+" to "+pos[0])
}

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

// ---- project / board / sprint ----

// list runs a "<noun> list" command that returns a slice of objects. extra
// registers flags and may return a check run after parsing; header is called
// after parsing so it can depend on flags.
func list(name string, args []string, extra func(*flag.FlagSet) func() error, fetch func(*client.Client) ([]map[string]any, error),
	header func() []string, cols func(map[string]any) []string) error {
	fs, c := newFlags(name)
	var check func() error
	if extra != nil {
		check = extra(fs)
	}
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError(name + ": unexpected argument " + pos[0])
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	items, err := fetch(cl)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(items)
	}
	rows := make([][]string, len(items))
	for i, it := range items {
		rows[i] = cols(it)
	}
	table(header(), rows)
	return nil
}

// limitFlag registers --limit (0 = all) and returns its post-parse check.
func limitFlag(fs *flag.FlagSet, limit *int) func() error {
	fs.IntVar(limit, "limit", 0, "maximum number of rows (0 = all)")
	return func() error {
		if *limit < 0 {
			return usageError("--limit must be >= 0")
		}
		return nil
	}
}

func subcommand(group string, args []string) ([]string, error) {
	if len(args) == 0 || args[0] != "list" {
		return nil, usageError(group + ": expected subcommand 'list'")
	}
	return args[1:], nil
}

func cmdProject(args []string) error {
	rest, err := subcommand("project", args)
	if err != nil {
		return err
	}
	var lead bool
	var limit int
	return list("project list", rest, func(fs *flag.FlagSet) func() error {
		fs.BoolVar(&lead, "lead", false, "include the project lead column")
		return limitFlag(fs, &limit)
	}, func(cl *client.Client) ([]map[string]any, error) {
		return cl.Projects(lead, limit)
	}, func() []string {
		if lead {
			return []string{"KEY", "NAME", "LEAD"}
		}
		return []string{"KEY", "NAME"}
	}, func(m map[string]any) []string {
		row := []string{str(m, "key"), str(m, "name")}
		if lead {
			row = append(row, orDash(str(m, "lead", "name")))
		}
		return row
	})
}

func cmdBoard(args []string) error {
	rest, err := subcommand("board", args)
	if err != nil {
		return err
	}
	var name, project string
	var limit int
	return list("board list", rest, func(fs *flag.FlagSet) func() error {
		fs.StringVar(&name, "name", "", "only boards whose name contains this text")
		fs.StringVar(&project, "project", "", "only boards of this project key or ID")
		return limitFlag(fs, &limit)
	}, func(cl *client.Client) ([]map[string]any, error) {
		return cl.Boards(name, project, limit)
	},
		func() []string { return []string{"ID", "TYPE", "NAME"} },
		func(m map[string]any) []string { return []string{str(m, "id"), str(m, "type"), str(m, "name")} })
}

func cmdSprint(args []string) error {
	rest, err := subcommand("sprint", args)
	if err != nil {
		return err
	}
	var board int
	var state string
	var limit int
	return list("sprint list", rest, func(fs *flag.FlagSet) func() error {
		fs.IntVar(&board, "board", 0, "board ID")
		fs.StringVar(&state, "state", "", "active, future or closed")
		checkLimit := limitFlag(fs, &limit)
		return func() error {
			if board == 0 {
				return usageError("sprint list: --board is required")
			}
			return checkLimit()
		}
	}, func(cl *client.Client) ([]map[string]any, error) {
		return cl.Sprints(board, state, limit)
	}, func() []string { return []string{"ID", "STATE", "NAME", "START", "END"} },
		func(m map[string]any) []string {
			return []string{str(m, "id"), str(m, "state"), str(m, "name"),
				orDash(date(str(m, "startDate"))), orDash(date(str(m, "endDate")))}
		})
}
