package apispec

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func small(t *testing.T) *Index {
	t.Helper()
	b, err := os.ReadFile("../../testdata/apispec/small.json")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := Build([]Raw{{"small", b}}, "2026-01-02")
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func find(ix *Index, method, path string) *Op {
	for i := range ix.Ops {
		if ix.Ops[i].Method == method && ix.Ops[i].Path == path {
			return &ix.Ops[i]
		}
	}
	return nil
}

func TestBuildResolvesRefs(t *testing.T) {
	ix := small(t)
	if want := []Spec{{"small", "Small test API", "9.9.9", "2026-01-02"}}; !reflect.DeepEqual(ix.Specs, want) {
		t.Errorf("specs = %+v", ix.Specs)
	}
	if len(ix.Ops) != 8 {
		t.Fatalf("%d ops, want 8", len(ix.Ops))
	}
	// A shared path parameter is overridden by the operation's own; a
	// parameter $ref is resolved.
	get := find(ix, "GET", "/rest/api/2/thing/{thingId}")
	wantP := []Param{{"thingId", "path", true, "integer"}, {"expand", "query", false, "string"}}
	if !reflect.DeepEqual(get.Params, wantP) {
		t.Errorf("params = %+v, want %+v", get.Params, wantP)
	}
	// Shared parameters apply to operations that declare none.
	put := find(ix, "PUT", "/rest/api/2/thing/{thingId}")
	if len(put.Params) != 1 || put.Params[0].Type != "string" {
		t.Errorf("put params = %+v", put.Params)
	}
	// The body $ref is resolved one level: Owner stays a name.
	wantB := &Body{ContentType: "application/json", Schema: "ThingInput", Required: true, Props: []Prop{
		{"labels", "array of string", false}, {"name", "string", true}, {"owner", "Owner", false}}}
	if !reflect.DeepEqual(put.Body, wantB) {
		t.Errorf("body = %+v, want %+v", put.Body, wantB)
	}
	post := find(ix, "POST", "/rest/api/2/things")
	if post.Body.Schema != "array of ThingInput" || len(post.Body.Props) != 3 || post.Body.Required {
		t.Errorf("array body = %+v", post.Body)
	}
	if q := find(ix, "GET", "/rest/api/2/things").Params[0]; q.Type != "array of string" {
		t.Errorf("query type = %q", q.Type)
	}
	if !find(ix, "DELETE", "/rest/api/2/thing/{thingId}").Deprecated || get.Deprecated {
		t.Error("deprecated flags wrong")
	}
}

func TestBuildIsStable(t *testing.T) {
	first, err := Encode(small(t))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ { // map iteration order differs per run
		again, _ := Encode(small(t))
		if !bytes.Equal(first, again) {
			t.Fatal("two builds of the same spec differ")
		}
	}
	back, err := Decode(first)
	if err != nil || !reflect.DeepEqual(back, small(t)) {
		t.Errorf("round trip: %v", err)
	}
}

func TestLookup(t *testing.T) {
	ix := small(t)
	for _, c := range []struct{ method, path, want string }{
		{"GET", "/rest/api/2/thing/{thingId}", "/rest/api/2/thing/{thingId}"},
		{"get", "/rest/api/2/thing/42", "/rest/api/2/thing/{thingId}"},
		{"GET", "/rest/api/2/thing/special", "/rest/api/2/thing/special"}, // literal beats template
		{"PUT", "/rest/api/2/thing/special", "/rest/api/2/thing/{thingId}"},
		{"GET", "/rest/api/2/thing/special/part/7", "/rest/api/2/thing/special/part/{partId}"},
		{"GET", "/rest/api/2/thing/other/part/7", "/rest/api/2/thing/{thingId}/part/{partId}"},
		{"GET", "/rest/api/2/things/", "/rest/api/2/things"},
	} {
		op, _ := ix.Lookup(c.method, c.path)
		if op == nil || op.Path != c.want {
			t.Errorf("Lookup(%s %s) = %v, want %s", c.method, c.path, op, c.want)
		}
	}
	if op, have := ix.Lookup("POST", "/rest/api/2/thing/1"); op != nil || !reflect.DeepEqual(have, []string{"DELETE", "GET", "PUT"}) {
		t.Errorf("wrong method: %v %v", op, have)
	}
	if op, have := ix.Lookup("GET", "/rest/api/2/nothing"); op != nil || have != nil {
		t.Errorf("unknown path: %v %v", op, have)
	}
	if op, _ := ix.Lookup("GET", "/rest/api/2/thing/1/part"); op != nil {
		t.Error("a shorter path must not match")
	}
}

func TestSearch(t *testing.T) {
	ix := small(t)
	paths := func(terms []string, method string) []string {
		var out []string
		for _, o := range ix.Search(terms, method) {
			out = append(out, o.Method+" "+o.Path)
		}
		return out
	}
	if got := paths([]string{"THING", "part"}, ""); len(got) != 2 {
		t.Errorf("AND, case-insensitive: %v", got)
	}
	if got := paths([]string{"parts"}, ""); len(got) != 2 { // a tag
		t.Errorf("tag match: %v", got)
	}
	if got := paths([]string{"getSpecial"}, ""); len(got) != 2 { // operationId, prefix of getSpecialPart
		t.Errorf("operationId match: %v", got)
	}
	if got := paths([]string{"thing", "nonsense"}, ""); len(got) != 0 {
		t.Errorf("a missing term must exclude: %v", got)
	}
	// Path hits first, deprecated last.
	got := paths([]string{"thing", "create"}, "")
	if len(got) != 1 || got[0] != "POST /rest/api/2/things" {
		t.Errorf("got %v", got)
	}
	all := paths([]string{"thing"}, "")
	if all[len(all)-1] != "DELETE /rest/api/2/thing/{thingId}" {
		t.Errorf("deprecated must be last: %v", all)
	}
	if got := paths([]string{"part"}, ""); got[0] != "GET /rest/api/2/thing/special/part/{partId}" {
		t.Errorf("order: %v", got)
	}
	if got := paths([]string{"thing"}, "post"); len(got) != 1 {
		t.Errorf("--method: %v", got)
	}
	// A path hit outranks a summary-only hit ("special" is in the summary
	// of getSpecialPart, and in two paths).
	r := ix.Search([]string{"things", "search"}, "")
	if len(r) != 1 || r[0].OperationID != "searchThings" {
		t.Errorf("%v", r)
	}
}

func TestEmbeddedIndex(t *testing.T) {
	ix, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Ops) <= 400 {
		t.Errorf("only %d operations", len(ix.Ops))
	}
	if len(ix.Specs) != 2 || ix.Specs[0].Name != "platform" || ix.Specs[1].Name != "agile" {
		t.Fatalf("specs = %+v", ix.Specs)
	}
	for _, s := range ix.Specs {
		if s.Version == "" || len(s.Date) != 10 {
			t.Errorf("spec %+v lacks version or date", s)
		}
	}
	agile := 0
	for _, o := range ix.Ops {
		if strings.HasPrefix(o.Path, "/rest/agile/1.0/") && o.Spec == 1 {
			agile++
		}
	}
	if agile < 30 {
		t.Errorf("only %d agile operations", agile)
	}
}

// clientPaths returns every "/rest/..." path pattern that internal/client
// builds: literals, "a"+x+"b" concatenations and fmt.Sprintf formats, with
// each variable part written "{}".
func clientPaths(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob("../client/*.go")
	var out []string
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n.(type) {
			case *ast.BasicLit, *ast.BinaryExpr, *ast.CallExpr:
			default:
				return true
			}
			s := flatten(n.(ast.Expr))
			if strings.HasPrefix(s, "/rest/") {
				out = append(out, s)
				return false
			}
			return true
		})
	}
	return out
}

func flatten(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, _ := strconv.Unquote(e.Value)
			return s
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return flatten(e.X) + flatten(e.Y)
		}
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(e.Args) > 0 {
			s := flatten(e.Args[0])
			var b strings.Builder
			for i := 0; i < len(s); i++ {
				if s[i] == '%' && i+1 < len(s) {
					b.WriteString("{}")
					i++
					continue
				}
				b.WriteByte(s[i])
			}
			return b.String()
		}
	}
	return "{}"
}

func TestClientPathsAreIndexed(t *testing.T) {
	ix, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	paths := clientPaths(t)
	if len(paths) < 15 {
		t.Fatalf("found only %d client paths: %v", len(paths), paths)
	}
	agile := false
	for _, p := range paths {
		agile = agile || strings.HasPrefix(p, "/rest/agile/")
		found := false
		for _, o := range ix.Ops {
			if _, ok := match(strings.Split(o.Path, "/"), strings.Split(strings.TrimRight(p, "/"), "/")); ok {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the client calls %s, which is not in the index", p)
		}
	}
	if !agile {
		t.Error("no agile path found in the client")
	}
}
