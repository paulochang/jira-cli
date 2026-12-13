package main

// Contract tests: the usage text, each command's -h, the code's dispatch
// tables and environment reads, SKILL.md and README.md must agree. The command
// inventory comes from the Go source (go/ast), not from the docs.

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	skillDir  = "../../skill/jira-cli"
	skillDoc  = skillDir + "/SKILL.md"
	readmeDoc = "../../README.md"
)

// skillFiles is SKILL.md plus every file in skill/jira-cli/references: the
// skill's text is spread over them (progressive disclosure), so the checks
// treat them as one.
func skillFiles(t *testing.T) []string {
	t.Helper()
	refs, err := filepath.Glob(skillDir + "/references/*.md")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(refs)
	return append([]string{skillDoc}, refs...)
}

// skillText is the text of all skill files joined.
func skillText(t *testing.T) string {
	t.Helper()
	var parts []string
	for _, f := range skillFiles(t) {
		parts = append(parts, readDoc(t, f))
	}
	return strings.Join(parts, "\n")
}

var (
	flagTokenRe = regexp.MustCompile(`--[a-z][a-z-]*`)
	helpFlagRe  = regexp.MustCompile(`(?m)^  --?([A-Za-z][\w-]*)`)
	commonFlags = []string{"json", "raw", "insecure", "ca-file"} // newFlags adds these to every command
	helpAliases = []string{"help", "-h", "--help", "--version"}
	shortFlags  = map[string]string{"o": "output"} // short flag -> the long flag it aliases
)

// helped is the outcome of running one help request.
type helped struct {
	code  int
	out   string // stdout plus what went to stderr
	calls int    // HTTP requests the fake server saw
	err   error
}

func helpOf(t *testing.T, args ...string) helped {
	t.Helper()
	var b bytes.Buffer
	old := stderr
	stderr = &b
	defer func() { stderr = old }()
	out, calls, err := runCLI(t, nil, args...)
	code := exitCode(err, &b)
	return helped{code, out + b.String(), len(calls), err}
}

// inventory is everything the tests derive once from the code and the usage text.
type inventory struct {
	groups    map[string][]string // group -> subcommands dispatched in code
	tops      []string            // every dispatched top-level command (aliases left out)
	usagePath map[string]bool     // command paths named by the usage lines ("me", "issue list")
	usageFlag map[string][]string // path -> every --flag on its usage lines
	leafFlags map[string][]string // path -> flags the leaf's -h lists
	allLeaf   map[string]bool     // union of leafFlags
}

var inv *inventory

func loadInventory(t *testing.T) *inventory {
	t.Helper()
	if inv != nil {
		return inv
	}
	in := &inventory{groups: map[string][]string{}, usagePath: map[string]bool{},
		usageFlag: map[string][]string{}, leafFlags: map[string][]string{}, allLeaf: map[string]bool{}}
	fset := token.NewFileSet()
	var files []*ast.File
	names, _ := filepath.Glob("*.go")
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	// Dispatch: case literals of run, cmdIssue and cmdTempo, plus the literal
	// `subcommand` compares against for project, board and sprint.
	for _, c := range funcStrings(files, "run", true) {
		if !slices.Contains(helpAliases, c) {
			in.tops = append(in.tops, c)
		}
	}
	subs := map[string][]string{"issue": funcStrings(files, "cmdIssue", true), "tempo": funcStrings(files, "cmdTempo", true), "api": funcStrings(files, "cmdAPI", true), "attachment": funcStrings(files, "cmdAttachment", true)}
	for _, g := range []string{"project", "board", "sprint", "field"} {
		subs[g] = funcStrings(files, "subcommand", false)
	}
	for _, top := range in.tops {
		if h := helpOf(t, top, "-h"); errors.As(h.err, new(groupHelp)) {
			in.groups[top] = subs[top]
			if len(subs[top]) == 0 {
				t.Errorf("%q is a command group but the code dispatches no subcommands for it (drift test cannot find them)", top)
			}
		}
	}
	// Usage: lines of the Commands block.
	block := usage[strings.Index(usage, "Commands:\n")+len("Commands:\n"):]
	for _, l := range strings.Split(block[:strings.Index(block, "\n\n")], "\n") {
		w := strings.Fields(l)
		path := w[0]
		if _, ok := in.groups[w[0]]; ok {
			path += " " + w[1]
		}
		in.usagePath[path] = true
		in.usageFlag[path] = append(in.usageFlag[path], flagTokenRe.FindAllString(l, -1)...)
	}
	for p := range in.usagePath {
		h := helpOf(t, append(strings.Fields(p), "-h")...)
		for _, m := range helpFlagRe.FindAllStringSubmatch(h.out, -1) {
			in.leafFlags[p] = append(in.leafFlags[p], m[1])
			in.allLeaf[m[1]] = true
		}
	}
	inv = in
	return in
}

// funcStrings returns the string literals of function name: its case values
// (cases true) or the operands of its != comparisons (cases false).
func funcStrings(files []*ast.File, name string, cases bool) []string {
	var out []string
	add := func(e ast.Expr) {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
			s, _ := strconv.Unquote(l.Value)
			out = append(out, s)
		}
	}
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name != name {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CaseClause:
					if cases {
						for _, e := range n.List {
							add(e)
						}
					}
				case *ast.BinaryExpr:
					if !cases && n.Op == token.NEQ {
						add(n.Y)
					}
				}
				return true
			})
		}
	}
	return out
}

func sorted(m map[string]bool) []string {
	var s []string
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

func readDoc(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// dispatched is every command path the code accepts.
func (in *inventory) dispatched() map[string]bool {
	d := map[string]bool{}
	for _, top := range in.tops {
		if subs, ok := in.groups[top]; ok {
			for _, s := range subs {
				d[top+" "+s] = true
			}
		} else {
			d[top] = true
		}
	}
	return d
}

// TestUsageMatchesDispatch prevents a command that exists in code but not in
// `jira --help`, or the reverse.
func TestUsageMatchesDispatch(t *testing.T) {
	in := loadInventory(t)
	d := in.dispatched()
	for _, p := range sorted(d) {
		if !in.usagePath[p] {
			t.Errorf("main.go usage has no line for %q, which the code dispatches", p)
		}
	}
	for _, p := range sorted(in.usagePath) {
		if !d[p] {
			t.Errorf("main.go usage lists %q, which the code does not dispatch", p)
		}
	}
}

// TestHelpAtEveryLevel prevents -h/--help/help failing, printing nothing or
// hitting the network at the root, a group or a leaf.
func TestHelpAtEveryLevel(t *testing.T) {
	in := loadInventory(t)
	check := func(args ...string) helped {
		h := helpOf(t, args...)
		if h.code != 0 || strings.TrimSpace(h.out) == "" || strings.Contains(h.out, "error:") || h.calls != 0 {
			t.Errorf("jira %s: exit %d, %d requests, output %q; want exit 0, no requests, help text", strings.Join(args, " "), h.code, h.calls, h.out)
		}
		return h
	}
	for _, f := range []string{"-h", "--help", "help"} {
		check(f)
	}
	for g := range in.groups {
		for _, f := range []string{"-h", "--help", "help"} {
			check(g, f)
		}
	}
	for p := range in.usagePath {
		for _, f := range []string{"-h", "--help"} {
			if h := check(append(strings.Fields(p), f)...); !strings.Contains(h.out, "--json") {
				t.Errorf("jira %s %s prints no flag help (no --json in %q)", p, f, h.out)
			}
		}
	}
}

// TestUsageFlagsMatchLeafHelp prevents usage lines naming flags a command
// lacks, and registered flags the usage never mentions.
func TestUsageFlagsMatchLeafHelp(t *testing.T) {
	in := loadInventory(t)
	for _, p := range sorted(in.usagePath) {
		for _, f := range in.usageFlag[p] {
			if !slices.Contains(in.leafFlags[p], f[2:]) {
				t.Errorf("main.go usage line for %q mentions %s, which `jira %s -h` does not list", p, f, p)
			}
		}
		for _, f := range in.leafFlags[p] {
			if long, ok := shortFlags[f]; ok { // a short alias, documented as -o|--output
				f = long
			}
			if !slices.Contains(commonFlags, f) && !slices.Contains(in.usageFlag[p], "--"+f) {
				t.Errorf("`jira %s` registers --%s, which no main.go usage line for it mentions", p, f)
			}
		}
	}
}

// TestDocsFlagsAreRegistered prevents SKILL.md, a skill reference file or
// README.md recommending a flag no command has.
func TestDocsFlagsAreRegistered(t *testing.T) {
	in := loadInventory(t)
	// Flags of other tools the docs mention; keep empty unless a doc needs one.
	other := map[string]bool{}
	for _, doc := range append(skillFiles(t), readmeDoc) {
		seen := map[string]bool{}
		for _, f := range flagTokenRe.FindAllString(readDoc(t, doc), -1) {
			if !seen[f] && !in.allLeaf[f[2:]] && !other[f] {
				t.Errorf("%s mentions %s, which no command registers", filepath.Base(doc), f)
			}
			seen[f] = true
		}
	}
}

var docSpanRe = regexp.MustCompile("`(jira [^`\n]+)`")

// TestDocsFlagsPerCommand is TestDocsFlagsAreRegistered per command: a
// `jira <path> ... --flag` span in SKILL.md, a reference file or README.md may
// only use flags that <path> registers (the global ones every command has
// included). A span naming no known command is left to TestSkillCoversCommands.
func TestDocsFlagsPerCommand(t *testing.T) {
	in := loadInventory(t)
	var bad []string
	for _, doc := range append(skillFiles(t), readmeDoc) {
		for _, m := range docSpanRe.FindAllStringSubmatch(readDoc(t, doc), -1) {
			words := strings.Fields(m[1])[1:]
			path := ""
			switch {
			case len(words) > 1 && in.usagePath[words[0]+" "+words[1]]:
				path = words[0] + " " + words[1]
			case len(words) > 0 && in.usagePath[words[0]]:
				path = words[0]
			}
			if path == "" {
				continue
			}
			for _, f := range flagTokenRe.FindAllString(m[1], -1) {
				if !slices.Contains(in.leafFlags[path], f[2:]) && !slices.Contains(commonFlags, f[2:]) {
					bad = append(bad, filepath.Base(doc)+": `"+m[1]+"` uses "+f+", which `jira "+path+"` does not register")
				}
			}
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		t.Errorf("%d doc spans use a flag their command lacks:\n%s", len(bad), strings.Join(slices.Compact(bad), "\n"))
	}
}

// TestSkillCoversCommands prevents the skill (SKILL.md or any reference file)
// missing a command, or showing `jira ...` examples with a command that does
// not exist.
func TestSkillCoversCommands(t *testing.T) {
	in := loadInventory(t)
	skill := skillText(t)
	var spans []string
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(skill, -1) {
		spans = append(spans, m[1])
	}
	for _, p := range sorted(in.usagePath) {
		found := false
		for _, s := range spans {
			found = found || s == "jira "+p || strings.HasPrefix(s, "jira "+p+" ")
		}
		if !found {
			t.Errorf("the skill (SKILL.md and references/) has no `jira %s ...` code span for the command %q", p, p)
		}
	}
	d := in.dispatched()
	for _, s := range spans {
		w := strings.Fields(s)
		if len(w) < 2 || w[0] != "jira" || strings.ContainsAny(w[1], "<-[.") || w[1] == "help" {
			continue
		}
		path := w[1]
		if _, ok := in.groups[w[1]]; ok && len(w) > 2 && !strings.ContainsAny(w[2], "<-[.") {
			path += " " + w[2]
		} else if ok {
			continue // a bare group, or one followed by a placeholder
		}
		if !d[path] {
			t.Errorf("skill code span `%s` names %q, which is not a command", s, path)
		}
	}
}

// TestEnvironmentLine prevents the usage's Environment: line drifting from
// the variables the code reads.
func TestEnvironmentLine(t *testing.T) {
	read := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range []string{".", "../../internal/config", "../../internal/client"} {
		names, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, n := range names {
			if strings.HasSuffix(n, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, n, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				name := ""
				switch fn := call.Fun.(type) {
				case *ast.Ident:
					name = fn.Name
				case *ast.SelectorExpr:
					name = fn.Sel.Name
				}
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING &&
					(name == "Getenv" || name == "LookupEnv" || name == "envValue") {
					s, _ := strconv.Unquote(lit.Value)
					read[s] = true
				}
				return true
			})
		}
	}
	line := ""
	for _, l := range strings.Split(usage, "\n") {
		if rest, ok := strings.CutPrefix(l, "Environment:"); ok {
			line = rest
		}
	}
	listed := map[string]bool{}
	for _, v := range strings.Fields(line) {
		listed[v] = true
		if !read[v] {
			t.Errorf("main.go usage Environment: lists %s, which the code never reads", v)
		}
	}
	for _, v := range sorted(read) {
		if !listed[v] {
			t.Errorf("main.go usage Environment: line lacks %s, which the code reads", v)
		}
	}
}

// TestMoreHintInSkill pins moreHint's wording against the skill text (the
// examples live in references/output-and-users.md).
func TestMoreHintInSkill(t *testing.T) {
	skill := skillText(t)
	for _, h := range []string{moreHint(20, 312, true), moreHint(50, 0, true)} {
		if !strings.Contains(skill, h) {
			t.Errorf("the skill lacks the stderr line %q", h)
		}
	}
	if moreHint(5, 5, false) != "" {
		t.Error("moreHint prints something when nothing was cut off")
	}
}

// TestSkillReferencesLinked prevents SKILL.md linking a references file that
// does not exist, and a references file SKILL.md never links (the agent only
// finds a reference through SKILL.md).
func TestSkillReferencesLinked(t *testing.T) {
	linked := map[string]bool{}
	for _, m := range regexp.MustCompile("references/[A-Za-z0-9_.-]+\\.md").FindAllString(readDoc(t, skillDoc), -1) {
		linked[m] = true
		if _, err := os.Stat(filepath.Join(skillDir, m)); err != nil {
			t.Errorf("SKILL.md links %s, which does not exist", m)
		}
	}
	for _, f := range skillFiles(t)[1:] {
		rel := "references/" + filepath.Base(f)
		if !linked[rel] {
			t.Errorf("%s exists but SKILL.md does not link it", rel)
		}
	}
}
