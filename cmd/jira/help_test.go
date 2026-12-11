package main

// Tests for the -h text of leaf commands (usage line, one line per flag, the
// notes about output) and for the errors that point at it. They only use
// httptest servers, like the other CLI tests.

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func leafHelp(t *testing.T, path string) string {
	t.Helper()
	h := helpOf(t, append(strings.Fields(path), "-h")...)
	if h.code != 0 {
		t.Fatalf("jira %s -h: exit %d: %q", path, h.code, h.out)
	}
	return h.out
}

// TestLeafHelpHasNoDoubledDefault: Go's flag package appends "(default N)" to
// a flag whose text already says it.
func TestLeafHelpHasNoDoubledDefault(t *testing.T) {
	in := loadInventory(t)
	for _, p := range sorted(in.usagePath) {
		for _, l := range strings.Split(leafHelp(t, p), "\n") {
			if strings.HasPrefix(l, "  ") && strings.Count(l, "(default") > 1 { // flag lines
				t.Errorf("jira %s -h doubles a default: %q", p, l)
			}
		}
	}
	if out := leafHelp(t, "issue list"); !strings.Contains(out, "--limit N  max issues (default 50, 0 = all)\n") {
		t.Errorf("issue list -h: %q", out)
	}
}

var helpFlagLineRe = regexp.MustCompile(`^  (--[a-z][a-z-]*|-[a-z])( [^ ]+)?  \S`)

// TestLeafHelpShape: every leaf's -h starts with its usage line(s) from the
// root usage, then one line per flag with --long names, and no blank lines.
func TestLeafHelpShape(t *testing.T) {
	in := loadInventory(t)
	for _, p := range sorted(in.usagePath) {
		out := leafHelp(t, p)
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		var want []string
		for _, l := range strings.Split(usage, "\n") {
			if strings.HasPrefix(l, "  "+p+" ") {
				l = strings.TrimSpace(l)
				if i := strings.Index(l, "   "); i >= 0 {
					l = l[:i]
				}
				want = append(want, l)
			}
		}
		if len(want) == 0 {
			t.Fatalf("no usage line for %q", p)
		}
		for i, w := range want {
			if i >= len(lines) || !strings.HasSuffix(lines[i], "jira "+w) {
				t.Errorf("jira %s -h line %d should end with the usage line %q: %q", p, i, w, out)
			}
		}
		if !strings.HasPrefix(lines[0], "usage: jira "+p) {
			t.Errorf("jira %s -h starts with %q", p, lines[0])
		}
		flags := 0
		for _, l := range lines[len(want):] {
			switch {
			case l == "":
				t.Errorf("jira %s -h has a blank line", p)
			case strings.HasPrefix(l, "  "):
				flags++
				if !helpFlagLineRe.MatchString(l) {
					t.Errorf("jira %s -h flag line %q: want `  --long VALUE  text` or `  -s VALUE  text`", p, l)
				}
			}
		}
		if flags < 4 { // the four common flags at least
			t.Errorf("jira %s -h lists %d flags", p, flags)
		}
	}
}

func TestLeafHelpNamesPositionals(t *testing.T) {
	for path, pos := range map[string][]string{
		"issue view": {"KEY"}, "issue attach": {"KEY", "FILE"}, "issue comment": {"KEY"},
		"api get": {"PATH"}, "api describe": {"METHOD", "PATH"}, "api search": {"TERMS..."},
		"attachment download": {"ID..."}, "tempo edit": {"ID"}, "tempo accounts": {"KEY"},
	} {
		first := strings.SplitN(leafHelp(t, path), "\n", 2)[0]
		for _, w := range pos {
			if !strings.Contains(first, " "+w) {
				t.Errorf("jira %s -h starts with %q, lacking %s", path, first, w)
			}
		}
	}
	out := leafHelp(t, "attachment download")
	if !strings.Contains(out, "\n   or: jira attachment download --issue KEY") || !strings.Contains(out, "\n  -o FILE|DIR|-  same as --output\n") {
		t.Errorf("attachment download -h: %q", out)
	}
}

// TestUsageDefaultsMatchFlags: the root usage names every --limit/--max-bytes
// default, and the flag's -h agrees with it.
func TestUsageDefaultsMatchFlags(t *testing.T) {
	in := loadInventory(t)
	usageRe := regexp.MustCompile(`--(limit|max-bytes) N( \(default ([^,)]+)[^)]*\))?`)
	helpRe := regexp.MustCompile(`--(limit|max-bytes) N  .*\(default ([^,)]+)`)
	for _, p := range sorted(in.usagePath) {
		var usageDefs, helpDefs []string
		for _, l := range strings.Split(usage, "\n") {
			if strings.HasPrefix(l, "  "+p+" ") {
				for _, m := range usageRe.FindAllStringSubmatch(l, -1) {
					if m[2] == "" {
						t.Errorf("usage line of %q: --%s N names no default: %q", p, m[1], l)
					}
					usageDefs = append(usageDefs, m[1]+"="+m[3])
				}
			}
		}
		for _, m := range helpRe.FindAllStringSubmatch(leafHelp(t, p), -1) {
			helpDefs = append(helpDefs, m[1]+"="+m[2])
		}
		sort.Strings(usageDefs)
		sort.Strings(helpDefs)
		if strings.Join(usageDefs, " ") != strings.Join(helpDefs, " ") {
			t.Errorf("%q: usage defaults %v, -h defaults %v", p, usageDefs, helpDefs)
		}
	}
	for _, want := range []string{"--limit N (default 100, 0 = all)", "--max-bytes N (default 64 KB, 0 = all)", "--limit N (default 20, 0 = all)"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q", want)
		}
	}
}

// columnsOf returns the table headers a Columns: line names, e.g. "KEY NAME"
// and "KEY NAME LEAD" for "Columns: KEY NAME; with --lead: KEY NAME LEAD".
func columnsOf(help string) []string {
	var out []string
	for _, l := range strings.Split(help, "\n") {
		rest, ok := strings.CutPrefix(l, "Columns: ")
		if !ok {
			continue
		}
		for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == ';' || r == '(' || r == ')' }) {
			if i := strings.LastIndex(seg, ": "); i >= 0 {
				seg = seg[i+2:]
			}
			out = append(out, strings.TrimSpace(seg))
		}
	}
	return out
}

func headerLine(out string) string {
	return strings.ReplaceAll(strings.SplitN(out, "\n", 2)[0], "\t", " ")
}

// TestColumnsLineMatchesPrintedHeader runs every table leaf against a fake and
// compares the header it prints with the Columns: line of its -h.
func TestColumnsLineMatchesPrintedHeader(t *testing.T) {
	searchOK := jsonHandler(map[string]any{"isLast": true, "issues": []any{
		map[string]any{"key": "ACM-1", "fields": map[string]any{"summary": "s", "status": map[string]any{"name": "Open"}}}}})
	createMeta := func(c call, w http.ResponseWriter) {
		if strings.HasSuffix(c.Path, "/issuetypes") {
			json.NewEncoder(w).Encode(map[string]any{"total": 1, "issueTypes": []any{map[string]any{"id": "1", "name": "Bug"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"total": 1, "fields": []any{map[string]any{"fieldId": "summary", "name": "Summary", "required": true}}})
	}
	transitions := jsonHandler(map[string]any{"transitions": []any{
		map[string]any{"id": "31", "name": "Done", "to": map[string]any{"name": "Closed"}}}})
	fieldsHandler := jsonHandler(map[string]any{"isLast": true, "values": []any{map[string]any{"id": "summary", "name": "Summary", "schema": map[string]any{"type": "string"}}}})

	type tc struct {
		path string
		h    func(call, http.ResponseWriter)
		args []string
	}
	cases := []tc{
		{"issue list", searchOK, []string{"issue", "list", "--jql", "x"}},
		{"issue fields", createMeta, []string{"issue", "fields", "--project", "ACM"}},
		{"issue fields", createMeta, []string{"issue", "fields", "--project", "ACM", "--type", "Bug"}},
		{"issue transition", transitions, []string{"issue", "transition", "ACM-1"}},
		{"project list", listPages(3, true), []string{"project", "list"}},
		{"project list", listPages(3, true), []string{"project", "list", "--lead"}},
		{"board list", listPages(3, true), []string{"board", "list"}},
		{"sprint list", listPages(3, true), []string{"sprint", "list", "--board", "3"}},
		{"field list", fieldsHandler, []string{"field", "list"}},
	}
	for _, c := range cases {
		out, _, err := runCLI(t, c.h, c.args...)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if h := headerLine(out); !contains(columnsOf(leafHelp(t, c.path)), h) {
			t.Errorf("jira %s: prints header %q, but -h says %q", strings.Join(c.args, " "), h, columnsOf(leafHelp(t, c.path)))
		}
	}

	out, _, _, _ := runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1")
	if h := headerLine(out); !contains(columnsOf(leafHelp(t, "issue attachments")), h) {
		t.Errorf("issue attachments prints %q, -h says %q", h, columnsOf(leafHelp(t, "issue attachments")))
	}

	pinNow(t, time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC))
	f := newCloud(t)
	f.worklogs = []map[string]any{f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 28800, "ACC-D", "x")}
	f.schedule = []map[string]any{fakeDay("2026-10-01", "WORKING_DAY", 28800, "")}
	for _, args := range [][]string{
		{"tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07"},
		{"tempo", "day", "--from", "2026-10-01", "--to", "2026-10-07"},
		{"tempo", "accounts", "ACM-1"},
		{"tempo", "accounts", "ACM-1", "--all"},
	} {
		out, err := f.run(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		path := args[0] + " " + args[1]
		if h := headerLine(out); !contains(columnsOf(leafHelp(t, path)), h) {
			t.Errorf("jira %s: prints header %q, but -h says %q", strings.Join(args, " "), h, columnsOf(leafHelp(t, path)))
		}
	}
}

// TestJSONFieldsLineCoversPrintedKeys: the keys of a fixed --json shape appear
// on the JSON fields: line of the command's -h.
func TestJSONFieldsLineCoversPrintedKeys(t *testing.T) {
	words := func(path string) map[string]bool {
		set := map[string]bool{}
		for _, l := range strings.Split(leafHelp(t, path), "\n") {
			if i := strings.Index(l, "JSON fields:"); i >= 0 {
				for _, w := range regexp.MustCompile(`[A-Za-z]+`).FindAllString(l[i:], -1) {
					set[w] = true
				}
			}
		}
		if len(set) == 0 {
			t.Errorf("jira %s -h has no JSON fields: line", path)
		}
		return set
	}
	check := func(path, out string) {
		t.Helper()
		var v any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%s: %v: %q", path, err, out)
		}
		var first map[string]any
		switch x := v.(type) {
		case []any:
			if len(x) == 0 {
				t.Fatalf("%s: empty array", path)
			}
			first, _ = x[0].(map[string]any)
		case map[string]any:
			first = x
		}
		if len(first) == 0 {
			t.Fatalf("%s: no object in %q", path, out)
		}
		set := words(path)
		for k := range first {
			if !set[k] {
				t.Errorf("jira %s --json prints key %q, which -h does not list", path, k)
			}
		}
	}
	out, _, err := runCLI(t, nil, "version", "--json")
	if err != nil {
		t.Fatal(err)
	}
	check("version", out)

	pinNow(t, time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC))
	f := newCloud(t)
	f.worklogs = []map[string]any{f.wl(1, "2026-10-01", "09:00:00", "ACM-1", 28800, "ACC-D", "x")}
	f.schedule = []map[string]any{fakeDay("2026-10-01", "WORKING_DAY", 28800, "")}
	for _, args := range [][]string{
		{"tempo", "list", "--from", "2026-10-01", "--to", "2026-10-07"},
		{"tempo", "day", "--from", "2026-10-01", "--to", "2026-10-07"},
		{"tempo", "period"},
		{"tempo", "accounts", "ACM-1", "--all"},
	} {
		out, err := f.run(append(args, "--json")...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		check(args[0]+" "+args[1], out)
	}
	out, _, err = runCLI(t, jsonHandler(map[string]any{"isLast": true, "values": []any{
		map[string]any{"id": "customfield_1", "name": "X", "schema": map[string]any{"type": "string", "custom": "a:b"}}}}), "field", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	check("field list", out)
	for _, args := range [][]string{{"api", "search", "issue"}, {"api", "describe", "GET", "/rest/api/2/issue/{issueIdOrKey}"}} {
		out, _, err = runCLI(t, nil, append(args, "--json")...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		check(args[0]+" "+args[1], out)
	}
}

// TestNotesNameRealCommands: a helpNotes key that matches no command would
// silently print nothing.
func TestNotesNameRealCommands(t *testing.T) {
	in := loadInventory(t)
	for k := range helpNotes {
		if !in.usagePath[k] {
			t.Errorf("helpNotes has %q, which is no command", k)
		}
	}
}

func TestCappedListsNameTheStderrHint(t *testing.T) {
	for _, p := range []string{"issue list", "issue comment", "issue attachments", "issue changelog", "project list",
		"board list", "sprint list", "field list", "api search", "api get"} {
		if out := leafHelp(t, p) + "\n"; !strings.Contains(out, "\nCapped: prints \"more: ...\" on stderr\n") {
			t.Errorf("jira %s -h does not name the more: hint", p)
		}
	}
}

func TestSurplusPositionalIsNotAMissingFlag(t *testing.T) {
	for _, args := range [][]string{
		{"issue", "list", "foo", "--jql", "x"},
		{"issue", "create", "foo", "--project", "K", "--type", "T", "--summary", "S"},
		{"issue", "fields", "foo", "--project", "K"},
	} {
		_, calls, err := runCLI(t, nil, args...)
		if !errors.As(err, new(usageError)) || err == nil || !strings.Contains(err.Error(), "unexpected argument foo") || strings.Contains(err.Error(), "required") || len(calls) != 0 {
			t.Errorf("%v: err = %v, calls = %d", args, err, len(calls))
		}
	}
	// A missing flag still says so.
	if _, _, err := runCLI(t, nil, "issue", "list"); err == nil || !strings.Contains(err.Error(), "--jql is required") {
		t.Errorf("issue list: %v", err)
	}
}

func TestUnknownSubcommandsListTheValidNames(t *testing.T) {
	cases := []struct {
		args []string
		want []string
		hint string
	}{
		{[]string{"issue", "nope"}, []string{"unknown issue subcommand nope", "list", "view", "changelog"}, "jira issue -h"},
		{[]string{"tempo", "nope"}, []string{"unknown tempo subcommand nope", "list", "accounts", "delete"}, "jira tempo -h"},
		{[]string{"api", "nope"}, []string{"unknown api subcommand nope", "search", "describe", "delete"}, "jira api -h"},
		{[]string{"attachment", "nope"}, []string{"unknown attachment subcommand nope", "download"}, "jira attachment -h"},
		{[]string{"project", "nope"}, []string{"unknown project subcommand nope", "list"}, "jira project -h"},
		{[]string{"sprint", "nope"}, []string{"unknown sprint subcommand nope", "list"}, "jira sprint -h"},
		{[]string{"nope"}, []string{"unknown command nope", "login", "issue", "tempo", "api"}, "jira help"},
	}
	for _, tc := range cases {
		code, out := runErrors(t, tc.args...)
		if code != 2 || strings.Count(out, "error:") != 1 || !strings.HasSuffix(out, "run '"+tc.hint+"' for usage\n") {
			t.Errorf("%v: code=%d out=%q", tc.args, code, out)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: output lacks %q: %q", tc.args, w, out)
			}
		}
	}
}

func TestUsageErrorHintNamesTheCommand(t *testing.T) {
	cases := []struct {
		args []string
		hint string
	}{
		{[]string{"issue", "list"}, "jira issue list -h"},
		{[]string{"issue", "view"}, "jira issue view -h"},
		{[]string{"me", "extra"}, "jira me -h"},
		{[]string{"tempo", "day", "--from", "x"}, "jira tempo day -h"},
		{[]string{"sprint", "list"}, "jira sprint list -h"},
	}
	for _, tc := range cases {
		code, out := runErrors(t, tc.args...)
		if code != 2 || !strings.HasSuffix(out, "run '"+tc.hint+"' for usage\n") {
			t.Errorf("%v: code=%d out=%q", tc.args, code, out)
		}
	}
}

// helpPaths is every node with help: the groups and every leaf.
func helpPaths(t *testing.T) []string {
	in := loadInventory(t)
	paths := sorted(in.usagePath)
	for g := range in.groups {
		paths = append(paths, g)
	}
	sort.Strings(paths)
	return paths
}

// TestRequestedHelpIsStdout: -h, --help and `help PATH` print on stdout, exit
// 0, with nothing on stderr, and `help PATH` equals `PATH -h`.
func TestRequestedHelpIsStdout(t *testing.T) {
	for _, p := range helpPaths(t) {
		var first string
		for i, args := range [][]string{append(strings.Fields(p), "-h"), append(strings.Fields(p), "--help"), append([]string{"help"}, strings.Fields(p)...)} {
			code, out, errOut := runStreams(t, args...)
			if code != 0 || strings.TrimSpace(out) == "" || errOut != "" {
				t.Errorf("jira %s: exit %d, stdout %q, stderr %q; want help on stdout, exit 0, empty stderr", strings.Join(args, " "), code, out, errOut)
			}
			if i == 0 {
				first = out
			} else if out != first {
				t.Errorf("jira %s differs from jira %s -h:\n%s\n---\n%s", strings.Join(args, " "), p, out, first)
			}
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		code, out, errOut := runStreams(t, args...)
		if code != 0 || out+"\n" != usage || errOut != "" {
			t.Errorf("jira %v: exit %d, stderr %q", args, code, errOut)
		}
	}
	// Trailing help tokens after `help` are ignored.
	for _, args := range [][]string{{"help", "-h"}, {"help", "--help"}, {"help", "help"}} {
		if code, out, errOut := runStreams(t, args...); code != 0 || out+"\n" != usage || errOut != "" {
			t.Errorf("jira %v: exit %d, stdout %q, stderr %q; want the root usage", args, code, out, errOut)
		}
	}
	_, groupOut, _ := runStreams(t, "issue", "-h")
	_, leafOut, _ := runStreams(t, "issue", "list", "-h")
	for args, want := range map[string]string{"help issue -h": groupOut, "help issue help": groupOut, "help issue --help": groupOut,
		"help issue list -h": leafOut, "help issue list --help": leafOut, "help issue list help": leafOut} {
		if code, out, errOut := runStreams(t, strings.Fields(args)...); code != 0 || out != want || errOut != "" {
			t.Errorf("jira %s: exit %d, stderr %q, stdout differs from the plain help: %q", args, code, errOut, out)
		}
	}
	// `help issue` is the group help.
	if code, out, _ := runStreams(t, "help", "issue"); code != 0 || !strings.Contains(out, "  issue list ") {
		t.Errorf("help issue: %d %q", code, out)
	}
}

// TestHelpAfterAnErrorIsStderr: a bare jira, a bare group and the hint after a
// usage or flag error go to stderr, exit 2, nothing on stdout.
func TestHelpAfterAnErrorIsStderr(t *testing.T) {
	for _, args := range [][]string{{}, {"issue"}, {"tempo"}, {"issue", "view"}, {"issue", "list", "--limt", "5"},
		{"nope"}, {"issue", "nope"}, {"help", "nope"}, {"help", "issue", "nope"}, {"help", "issue", "list", "extra"}, {"help", "--json"}, {"help", "issue", "--json"}} {
		code, out, errOut := runStreams(t, args...)
		if code != 2 || out != "" || errOut == "" {
			t.Errorf("jira %v: exit %d, stdout %q, stderr %q; want exit 2, stderr only", args, code, out, errOut)
		}
	}
	code, _, errOut := runStreams(t, "help", "nope")
	if !strings.Contains(errOut, "unknown command nope; commands: ") {
		t.Errorf("help nope: %d %q", code, errOut)
	}
	if _, _, errOut = runStreams(t, "help", "--json"); !strings.Contains(errOut, "help takes a command path") || strings.Contains(errOut, "unknown command") {
		t.Errorf("help --json: %q", errOut)
	}
	if _, _, errOut = runStreams(t, "help", "nope"); !strings.Contains(errOut, "commands: ") || !strings.Contains(errOut, ", help") {
		t.Errorf("help nope does not list help: %q", errOut)
	}
	_, _, errOut = runStreams(t, "help", "issue", "nope")
	if !strings.Contains(errOut, "unknown issue subcommand nope; valid: list") {
		t.Errorf("help issue nope: %q", errOut)
	}
}
