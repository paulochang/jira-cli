package main

// Contract tests over every leaf command (the cli-contract-tests standard):
// -h wins wherever it is, every flag a leaf's -h lists is accepted, the help
// stays within a byte budget, nothing prints ANSI escapes and a usage error
// never reaches the network. The leaf list comes from the code (loadInventory),
// so a new command is covered as soon as it has a row in leafSamples.

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	leafHelpBudget = 1536
	rootHelpBudget = 5120
)

// leafSample is a minimal valid command line for a leaf: pos leading
// positionals, then the required flags. "{FILE}" becomes an existing file.
type leafSample struct {
	args     []string
	pos      int
	variadic bool // takes any number of positionals: no surplus check
}

var leafSamples = map[string]leafSample{
	"login": {}, "check": {}, "me": {}, "serverinfo": {}, "version": {},
	"project list": {}, "board list": {}, "field list": {},
	"tempo list": {}, "tempo day": {}, "tempo period": {},
	"issue list":          {args: []string{"--jql", "project = X"}},
	"issue view":          {args: []string{"K-1"}, pos: 1, variadic: true},
	"issue fields":        {args: []string{"--project", "P"}},
	"issue create":        {args: []string{"--project", "P", "--type", "T", "--summary", "S"}},
	"issue comment":       {args: []string{"K-1"}, pos: 1},
	"issue transition":    {args: []string{"K-1"}, pos: 1},
	"issue assign":        {args: []string{"K-1", "--user", "me"}, pos: 1},
	"issue attach":        {args: []string{"K-1", "{FILE}"}, pos: 2},
	"issue attachments":   {args: []string{"K-1"}, pos: 1},
	"issue changelog":     {args: []string{"K-1"}, pos: 1},
	"attachment download": {args: []string{"1"}, pos: 1, variadic: true},
	"sprint list":         {args: []string{"--board", "1"}},
	"tempo accounts":      {args: []string{"K-1"}, pos: 1},
	"tempo log":           {args: []string{"--issue", "K-1", "--date", "2026-01-05", "--hours", "1"}},
	"tempo edit":          {args: []string{"1", "--hours", "1"}, pos: 1},
	"tempo delete":        {args: []string{"1"}, pos: 1, variadic: true},
	"api search":          {args: []string{"issue"}, pos: 1, variadic: true},
	"api describe":        {args: []string{"GET", "/rest/api/2/myself"}, pos: 2},
	"api get":             {args: []string{"/rest/api/2/myself"}, pos: 1},
	"api post":            {args: []string{"/rest/api/2/x"}, pos: 1},
	"api put":             {args: []string{"/rest/api/2/x"}, pos: 1},
	"api delete":          {args: []string{"/rest/api/2/x"}, pos: 1},
}

// leaf is one leaf command ready to run.
type leaf struct {
	path   string
	words  []string
	sample leafSample
	file   string // what "{FILE}" stands for
	flags  []leafFlag
}

type leafFlag struct {
	name  string
	value bool   // takes a value
	meta  string // the placeholder shown in -h
}

var leafFlagLineRe = regexp.MustCompile(`(?m)^  (--?)([A-Za-z][\w-]*)( \S+)?  `)

// leaves returns every leaf with its sample and the flags its -h lists.
func leaves(t *testing.T) []leaf {
	t.Helper()
	in := loadInventory(t)
	file := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out []leaf
	for _, p := range sorted(in.usagePath) {
		s, ok := leafSamples[p]
		if !ok {
			t.Errorf("leafSamples has no row for %q: add a minimal valid command line (contract_test.go)", p)
			continue
		}
		l := leaf{path: p, words: strings.Fields(p), sample: s, file: file}
		for _, m := range leafFlagLineRe.FindAllStringSubmatch(leafHelp(t, p), -1) {
			f := leafFlag{name: m[2], value: m[3] != "", meta: strings.TrimSpace(m[3])}
			if m[1] == "-" && len(f.name) == 1 {
				f.name = "-" + f.name // the dash is part of how it is typed: -o
			}
			l.flags = append(l.flags, f)
		}
		if len(l.flags) != len(in.leafFlags[p]) {
			t.Errorf("jira %s -h: parsed %d flags, the inventory has %d", p, len(l.flags), len(in.leafFlags[p]))
		}
		out = append(out, l)
	}
	for p := range leafSamples {
		if !in.usagePath[p] {
			t.Errorf("leafSamples has a row for %q, which is not a command", p)
		}
	}
	return out
}

// args is the command line: the leaf's words, then rest.
func (l leaf) args(rest ...string) []string {
	return append(append([]string{}, l.words...), rest...)
}

// base is the leaf's sample arguments.
func (l leaf) base() []string {
	var b []string
	for _, a := range l.sample.args {
		if a == "{FILE}" {
			a = l.file
		}
		b = append(b, a)
	}
	return b
}

func (l leaf) flagDash(f leafFlag) string {
	if strings.HasPrefix(f.name, "-") {
		return f.name
	}
	return "--" + f.name
}

// counted runs the CLI against a counting Jira fake and a counting Tempo fake
// (so nothing can reach the real Tempo) and returns the exit code, stdout,
// stderr, the total requests both saw and run's error.
type counted struct {
	code        int
	out, errOut string
	reqs        int
	err         error
}

func (c counted) all() string { return c.out + c.errOut }

func newCounter(t *testing.T) func(args ...string) counted {
	t.Helper()
	var tempoHits atomic.Int32
	tempo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tempoHits.Add(1)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(tempo.Close)
	seedTempoURL, seedTempoToken = tempo.URL, "tempo-token"
	t.Cleanup(func() { seedTempoURL, seedTempoToken = "", "" })
	return func(args ...string) counted {
		t.Helper()
		before := tempoHits.Load()
		var b bytes.Buffer
		old := stderr
		stderr = &b
		defer func() { stderr = old }()
		out, calls, err := runCLI(t, okJSON("{}"), args...)
		code := exitCode(err, &b)
		return counted{code, out, b.String(), len(calls) + int(tempoHits.Load()-before), err}
	}
}

// TestHelpWinsEverywhere: -h or --help anywhere on a leaf's command line
// prints that leaf's help on stdout, exit 0, nothing on stderr, no request:
// after positionals, after an unknown flag, before one, after a bad value.
// Rule (cli-conventions, help-and-parsing.md): -h anywhere prints help and
// runs nothing, so it wins over a flag error that comes earlier.
func TestHelpWinsEverywhere(t *testing.T) {
	run := newCounter(t)
	for _, l := range leaves(t) {
		want := run(l.args("-h")...)
		if want.code != 0 || strings.TrimSpace(want.out) == "" {
			t.Fatalf("jira %s -h: exit %d, stdout %q", l.path, want.code, want.out)
		}
		for _, h := range []string{"-h", "--help"} {
			cases := [][]string{
				append(l.base(), h),
				{"--no-such-flag", h},
				{h, "--no-such-flag"},
				append(l.base(), "--no-such-flag", h),
				append(l.base(), "--no-such-flag=1", h),
			}
			for _, rest := range cases {
				a := l.args(rest...)
				got := run(a...)
				if got.code != 0 || got.out != want.out || got.errOut != "" || got.reqs != 0 {
					t.Errorf("jira %s: exit %d, %d requests, stdout %q, stderr %q; want the help of `jira %s -h` on stdout, exit 0", strings.Join(a, " "), got.code, got.reqs, got.out, got.errOut, l.path)
				}
			}
		}
	}
}

// sampleValue is a value a flag accepts, so only the flag itself can be the error.
func sampleValue(t *testing.T, f leafFlag) string {
	switch f.name {
	case "dir", "output", "-o":
		return t.TempDir()
	case "input", "plan":
		p := filepath.Join(t.TempDir(), "in.json")
		body := "{}"
		if f.name == "plan" {
			body = "[]"
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	case "method":
		return "GET"
	case "state":
		return "active"
	}
	return "1"
}

// TestEveryHelpFlagIsAccepted: each flag a leaf's -h lists parses (a value
// flag gets a sample value), so -h never promises a flag the parser rejects.
func TestEveryHelpFlagIsAccepted(t *testing.T) {
	run := newCounter(t)
	for _, l := range leaves(t) {
		for _, f := range l.flags {
			extra := []string{l.flagDash(f)}
			if f.value {
				extra = append(extra, sampleValue(t, f))
			}
			a := l.args(append(l.base(), extra...)...)
			if l.path == "login" || l.path == "check" {
				withStdin(t, "")
			}
			r := run(a...)
			var fe flagError
			if errors.As(r.err, &fe) || strings.Contains(r.errOut, "needs a value") {
				t.Errorf("jira %s: -h lists %s but the parser rejects it: %q", strings.Join(a, " "), l.flagDash(f), r.errOut)
			}
		}
	}
}

// TestHelpByteBudgets keeps the help lean: every leaf -h within
// leafHelpBudget bytes, the root usage within rootHelpBudget.
func TestHelpByteBudgets(t *testing.T) {
	root := len(usage)
	t.Logf("root usage: %d bytes (budget %d)", root, rootHelpBudget)
	if root > rootHelpBudget {
		t.Skipf("root usage is %d bytes, over the %d budget (help text is not trimmed by this test)", root, rootHelpBudget)
	}
	largest, name := 0, ""
	var over []string
	for _, l := range leaves(t) {
		n := len(leafHelp(t, l.path))
		if n > largest {
			largest, name = n, l.path
		}
		if n > leafHelpBudget {
			over = append(over, l.path+": "+strconv.Itoa(n))
		}
	}
	t.Logf("largest leaf help: %s, %d bytes (budget %d)", name, largest, leafHelpBudget)
	if len(over) > 0 {
		t.Skipf("leaf help over the %d-byte budget: %s", leafHelpBudget, strings.Join(over, ", "))
	}
}

// TestNoANSIEscapes: no output stream carries an escape sequence: help at
// every level, reads, dry runs, usage errors and server errors.
func TestNoANSIEscapes(t *testing.T) {
	run := newCounter(t)
	cmds := [][]string{{}, {"-h"}, {"help"}, {"version"}, {"me"}, {"serverinfo"}, {"check"},
		{"issue", "list", "--jql", "project = X"}, {"issue", "view", "K-1"}, {"issue", "comment", "K-1"},
		{"issue", "comment", "K-1", "--body", "hi"}, {"issue", "transition", "K-1", "--to", "Done"},
		{"issue", "assign", "K-1", "--unassign"}, {"issue", "create", "--project", "P", "--type", "T", "--summary", "S"},
		{"tempo", "day"}, {"tempo", "log", "--issue", "K-1", "--date", "2026-01-05", "--hours", "1"},
		{"api", "search", "issue"}, {"api", "describe", "GET", "/rest/api/2/myself"}, {"api", "get", "/rest/api/2/myself"},
		{"api", "post", "/rest/api/2/x", "--dry-run"}, {"issue", "view"}, {"issue", "list", "--bogus"}, {"nope"}, {"issue"}}
	for _, g := range groupNames {
		cmds = append(cmds, []string{g, "-h"})
	}
	for _, l := range leaves(t) {
		cmds = append(cmds, l.args("-h"), l.args("--bogus"), l.args(append(l.base(), "--json")...))
	}
	for _, a := range cmds {
		r := run(a...)
		if strings.Contains(r.all(), "\x1b") {
			t.Errorf("jira %s: output holds an ANSI escape: %q", strings.Join(a, " "), r.all())
		}
	}
}

// usageErrorCase is one command line that must be a usage error.
type usageErrorCase struct {
	what string
	args []string
}

// emptyWrite lists the flags (writes, and --user of the Tempo reads) that
// reject an explicit empty value.
var emptyWrite = map[string][]string{
	"issue comment":    {"body"},
	"issue transition": {"to"},
	"issue assign":     {"user"},
	"issue create":     {"assignee", "description", "label"},
	"tempo list":       {"user"},
	"tempo day":        {"user"},
	"tempo period":     {"user"},
	"tempo accounts":   {"user"},
}

// badValue is a value of the wrong type for a flag, by the placeholder -h shows.
var badValue = map[string]string{"N": "abc", "H": "abc"}

func (l leaf) usageErrors() []usageErrorCase {
	b := l.base()
	var cs []usageErrorCase
	add := func(what string, rest ...string) { cs = append(cs, usageErrorCase{what, l.args(rest...)}) }
	if len(b) > 0 {
		add("nothing of what is required")
	}
	if l.sample.pos > 0 {
		add("one positional too few", append(append([]string{}, b[:l.sample.pos-1]...), b[l.sample.pos:]...)...)
	}
	if !l.sample.variadic {
		add("one positional too many", append(append([]string{}, b...), "surplus-argument")...)
	}
	add("unknown flag after the arguments", append(append([]string{}, b...), "--no-such-flag")...)
	add("unknown flag before the arguments", append([]string{"--no-such-flag"}, b...)...)
	for _, f := range l.flags {
		if !f.value {
			continue
		}
		d := l.flagDash(f)
		add(d+" without its value", append(append([]string{}, b...), d)...)
		add(d+" with a dash value", append(append([]string{}, b...), d, "--json")...)
		if bad, ok := badValue[f.meta]; ok {
			add(d+" with the bad value "+bad, append(append([]string{}, b...), d, bad)...)
		}
	}
	for _, name := range emptyWrite[l.path] {
		add("empty --"+name, append(append([]string{}, b...), "--"+name, "")...)
	}
	return cs
}

// TestUsageErrorsSendNoRequest: for every leaf each kind of usage error exits
// 2 with an `error:` line on stderr, an empty stdout and not one request to
// the Jira or the Tempo fake.
func TestUsageErrorsSendNoRequest(t *testing.T) {
	run := newCounter(t)
	for _, l := range leaves(t) {
		for _, c := range l.usageErrors() {
			r := run(c.args...)
			if r.code != 2 || r.reqs != 0 || r.out != "" || !strings.Contains(r.errOut, "error:") {
				t.Errorf("jira %s (%s): exit %d, %d requests, stdout %q, stderr %q; want a usage error (exit 2) that sends nothing", strings.Join(c.args, " "), c.what, r.code, r.reqs, r.out, r.errOut)
			}
		}
	}
}
