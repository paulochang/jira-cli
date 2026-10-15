// Command jira is a small CLI for Jira Server/Data Center 9.x.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

const usage = `jira - Jira Server CLI

Usage: jira <command> [flags]

Commands:
  login                         save connection settings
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
  project list [--lead]
  board list
  sprint list --board ID [--state active|future|closed]

All commands accept --json (pruned), --raw (JSON without pruning), --insecure and --ca-file.
Environment: JIRA_URL JIRA_TOKEN JIRA_USER JIRA_PASSWORD JIRA_INSECURE JIRA_CA_FILE JIRA_CONFIG
`

type usageError string

func (e usageError) Error() string { return string(e) }

// flagError is a flag parse error. flag has already printed the command's
// flag usage, so main exits 2 without the global usage text.
type flagError struct{ error }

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
	c := &common{}
	fs.BoolVar(&c.json, "json", false, "print compact JSON (noise pruned)")
	fs.BoolVar(&c.raw, "raw", false, "print JSON without pruning")
	fs.BoolVar(&c.insecure, "insecure", false, "skip TLS verification")
	fs.StringVar(&c.caFile, "ca-file", "", "extra CA bundle (PEM)")
	return fs, c
}

// parse allows flags and positionals to be interleaved (e.g. KEY --body B).
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, flagError{err}
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func (c *common) client() (*client.Client, error) {
	if c.raw {
		c.json = true
	}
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

func main() {
	err := run(os.Args[1:])
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.As(err, new(usageError)):
		fmt.Fprintf(os.Stderr, "error: %v\n\n%s", err, usage)
		os.Exit(2)
	case errors.As(err, new(flagError)):
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError("missing command")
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

// prune removes noisy keys, nulls and empty strings/collections.
func prune(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if noisyKeys[k] {
				delete(t, k)
				continue
			}
			if x = prune(x); x == nil {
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
			t[i] = prune(x)
		}
		if len(t) == 0 {
			return nil
		}
	case string:
		if t == "" {
			return nil
		}
	}
	return v
}

// printJSON writes compact JSON, pruned unless --raw was given.
func (c *common) printJSON(v any) error {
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
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// table prints tab-separated rows: no column padding, which wastes tokens.
func table(header []string, rows [][]string) {
	fmt.Println(strings.Join(header, "\t"))
	for _, r := range rows {
		fmt.Println(strings.Join(r, "\t"))
	}
}

// date trims an ISO timestamp to its date part.
func date(s string) string {
	if len(s) > 10 && s[4] == '-' && s[10] == 'T' {
		return s[:10]
	}
	return s
}

var (
	panelRe = regexp.MustCompile(`\{panel:(?:title=)?([^|}]*)[^}]*\}`)
	blankRe = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
	spaceRe = regexp.MustCompile(`[ \t]+\n`)
)

// compactWiki strips panel styling parameters and collapses blank lines.
func compactWiki(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = panelRe.ReplaceAllString(s, "{panel:$1}")
	s = spaceRe.ReplaceAllString(s, "\n")
	return strings.TrimSpace(blankRe.ReplaceAllString(s, "\n\n"))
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

// flat renders any JSON value as compact text: objects collapse to their
// display name (displayName, name, value, key or summary), lists are comma-joined.
func flat(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			if s := flat(x); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		for _, k := range []string{"displayName", "name", "value", "key", "summary"} {
			if s, ok := t[k].(string); ok && s != "" {
				return s
			}
		}
		b, _ := json.Marshal(prune(t))
		if string(b) == "null" {
			return ""
		}
		return string(b)
	default:
		return fmt.Sprint(v)
	}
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
	if _, err := parse(fs, args); err != nil {
		return err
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
	if _, err := parse(fs, args); err != nil {
		return err
	}
	cfg, err := config.LoadFile()
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	ask := func(label string) (string, error) {
		fmt.Fprintf(os.Stderr, "%s: ", label)
		s, err := in.ReadString('\n')
		if err != nil && (err != io.EOF || s == "") {
			return "", fmt.Errorf("reading %s: %w", label, err)
		}
		return strings.TrimSpace(s), nil
	}
	if *url != "" {
		cfg.URL = *url
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *user != "" {
		cfg.Username = *user
	}
	if *pass != "" {
		cfg.Password = *pass
	}
	if c.insecure {
		cfg.Insecure = true
	}
	if c.caFile != "" {
		cfg.CAFile = c.caFile
	}
	if cfg.URL == "" {
		if cfg.URL, err = ask("Jira URL"); err != nil {
			return err
		}
	}
	// Only prompt for a token when no other credentials were supplied.
	if cfg.Token == "" && cfg.Username == "" {
		if cfg.Token, err = ask("Personal access token"); err != nil {
			return err
		}
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if cfg.URL == "" || (cfg.Token == "" && cfg.Username == "") {
		return errors.New("url and token (or user/password) are required")
	}
	p, err := config.Save(cfg)
	if err != nil {
		return err
	}
	fmt.Println("saved", p)
	return nil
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
				cell := strings.Join(strings.Fields(flat(is.Fields[name])), " ")
				rows[i] = append(rows[i], orDash(date(cell)))
			}
		}
		table(append([]string{"KEY"}, fields...), rows)
		if res.Total > len(res.Issues) {
			fmt.Fprintf(os.Stderr, "showing %d of %d issues\n", len(res.Issues), res.Total)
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
		fmt.Fprintf(os.Stderr, "showing %d of %d issues\n", len(res.Issues), res.Total)
	}
	return nil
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
		fields = []string{"summary", "issuetype", "status", "priority", "assignee", "reporter", "updated", "labels", "description"}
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
			v := date(flat(get(m, "fields", name)))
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

// allowedNames summarises allowedValues compactly (first few names).
func allowedNames(v any) string {
	vals, _ := v.([]any)
	var names []string
	for _, x := range vals {
		if s := flat(x); s != "" {
			names = append(names, s)
		}
	}
	const max = 8
	if len(names) > max {
		return strings.Join(names[:max], "|") + fmt.Sprintf("|+%d", len(names)-max)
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
	if *unassign {
		*user = ""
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
	data, err := os.ReadFile(pos[1])
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.Attach(pos[0], pos[1], data); err != nil {
		return err
	}
	return done(c, map[string]any{"key": pos[0], "attached": pos[1]}, "attached "+pos[1]+" to "+pos[0])
}

// done reports success for commands that don't print Jira's response.
func done(c *common, v any, msg string) error {
	if c.json {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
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
	return list("project list", rest, func(fs *flag.FlagSet) func() error {
		fs.BoolVar(&lead, "lead", false, "include the project lead column")
		return nil
	}, func(cl *client.Client) ([]map[string]any, error) {
		return cl.Projects(lead)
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
	return list("board list", rest, nil, (*client.Client).Boards,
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
	return list("sprint list", rest, func(fs *flag.FlagSet) func() error {
		fs.IntVar(&board, "board", 0, "board ID")
		fs.StringVar(&state, "state", "", "active, future or closed")
		return func() error {
			if board == 0 {
				return usageError("sprint list: --board is required")
			}
			return nil
		}
	}, func(cl *client.Client) ([]map[string]any, error) {
		return cl.Sprints(board, state)
	}, func() []string { return []string{"ID", "STATE", "NAME", "START", "END"} },
		func(m map[string]any) []string {
			return []string{str(m, "id"), str(m, "state"), str(m, "name"),
				orDash(date(str(m, "startDate"))), orDash(date(str(m, "endDate")))}
		})
}
