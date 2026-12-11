// Package apispec holds a lean index of Atlassian's published OpenAPI specs
// (Jira platform and Jira Software), embedded in the binary so that
// `jira api search` and `jira api describe` never touch the network.
package apispec

//go:generate go run ./gen -o index.json.gz $APISPEC_DIR/platform.json $APISPEC_DIR/agile.json

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Spec is one indexed OpenAPI document.
type Spec struct {
	Name    string `json:"name"`    // platform or agile
	Title   string `json:"title"`   // info.title
	Version string `json:"version"` // info.version
	Date    string `json:"date"`    // download date, YYYY-MM-DD
}

// Param is a path, query or header parameter.
type Param struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required,omitempty"`
	Type     string `json:"type,omitempty"`
}

// Prop is a top-level property of a request body.
type Prop struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// Body is a request body: its content type, schema and top-level properties
// ($ref resolved one level).
type Body struct {
	ContentType string `json:"contentType,omitempty"`
	Schema      string `json:"schema,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Props       []Prop `json:"props,omitempty"`
}

// Op is one operation.
type Op struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	Summary     string   `json:"summary,omitempty"`
	OperationID string   `json:"operationId,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Deprecated  bool     `json:"deprecated,omitempty"`
	Params      []Param  `json:"params,omitempty"`
	Body        *Body    `json:"body,omitempty"`
	Spec        int      `json:"spec"` // index into Index.Specs
}

// Index is the whole embedded index.
type Index struct {
	Specs []Spec `json:"specs"`
	Ops   []Op   `json:"ops"`
}

// Raw is one downloaded spec as given to Build.
type Raw struct {
	Name string
	Data []byte
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type doc struct {
	Info struct {
		Title   string `json:"title"`
		Version string `json:"version"`
	} `json:"info"`
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas    map[string]schema `json:"schemas"`
		Parameters map[string]param  `json:"parameters"`
	} `json:"components"`
}

type schema struct {
	Ref        string            `json:"$ref"`
	Type       string            `json:"type"`
	Format     string            `json:"format"`
	Items      *schema           `json:"items"`
	Properties map[string]schema `json:"properties"`
	Required   []string          `json:"required"`
}

type param struct {
	Ref      string  `json:"$ref"`
	Name     string  `json:"name"`
	In       string  `json:"in"`
	Required bool    `json:"required"`
	Schema   *schema `json:"schema"`
}

type operation struct {
	Summary     string   `json:"summary"`
	OperationID string   `json:"operationId"`
	Tags        []string `json:"tags"`
	Deprecated  bool     `json:"deprecated"`
	Parameters  []param  `json:"parameters"`
	RequestBody *struct {
		Required bool `json:"required"`
		Content  map[string]struct {
			Schema *schema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
}

func refName(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }

// typeOf names a schema's type: a $ref's name, "array of X" or the type.
func typeOf(s *schema) string {
	switch {
	case s == nil:
		return ""
	case s.Ref != "":
		return refName(s.Ref)
	case s.Type == "array":
		if t := typeOf(s.Items); t != "" {
			return "array of " + t
		}
		return "array"
	}
	return s.Type
}

// Build turns downloaded specs into an index. It is deterministic: operations
// are sorted by path, then method, then spec. date is the download date.
func Build(specs []Raw, date string) (*Index, error) {
	ix := &Index{}
	for si, r := range specs {
		var d doc
		if err := json.Unmarshal(r.Data, &d); err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		if len(d.Paths) == 0 {
			return nil, fmt.Errorf("%s: no paths", r.Name)
		}
		ix.Specs = append(ix.Specs, Spec{r.Name, d.Info.Title, d.Info.Version, date})
		for path, item := range d.Paths {
			var shared []param
			if raw, ok := item["parameters"]; ok {
				if err := json.Unmarshal(raw, &shared); err != nil {
					return nil, fmt.Errorf("%s %s: parameters: %w", r.Name, path, err)
				}
			}
			for _, m := range methods {
				raw, ok := item[m]
				if !ok {
					continue
				}
				var o operation
				if err := json.Unmarshal(raw, &o); err != nil {
					return nil, fmt.Errorf("%s %s %s: %w", r.Name, m, path, err)
				}
				op := Op{Method: strings.ToUpper(m), Path: path, Summary: strings.TrimSpace(o.Summary),
					OperationID: o.OperationID, Tags: o.Tags, Deprecated: o.Deprecated, Spec: si}
				op.Params = params(&d, shared, o.Parameters)
				op.Body = body(&d, o)
				ix.Ops = append(ix.Ops, op)
			}
		}
	}
	sort.SliceStable(ix.Ops, func(i, j int) bool {
		a, b := ix.Ops[i], ix.Ops[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Spec < b.Spec
	})
	return ix, nil
}

func params(d *doc, shared, own []param) []Param {
	var out []Param
	seen := map[string]int{}
	for _, p := range append(append([]param{}, shared...), own...) {
		if p.Ref != "" {
			p = d.Components.Parameters[refName(p.Ref)]
		}
		if p.Name == "" {
			continue
		}
		q := Param{Name: p.Name, In: p.In, Required: p.Required || p.In == "path", Type: typeOf(p.Schema)}
		k := p.In + "\x00" + p.Name
		if i, ok := seen[k]; ok { // an operation parameter overrides a shared one
			out[i] = q
			continue
		}
		seen[k] = len(out)
		out = append(out, q)
	}
	order := map[string]int{"path": 0, "query": 1, "header": 2, "cookie": 3}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].In] < order[out[j].In] })
	return out
}

func body(d *doc, o operation) *Body {
	if o.RequestBody == nil || len(o.RequestBody.Content) == 0 {
		return nil
	}
	var cts []string
	for ct := range o.RequestBody.Content {
		cts = append(cts, ct)
	}
	sort.Strings(cts)
	ct := cts[0]
	for _, c := range cts {
		if c == "application/json" {
			ct = c
		}
	}
	s := o.RequestBody.Content[ct].Schema
	b := &Body{ContentType: ct, Required: o.RequestBody.Required, Schema: typeOf(s)}
	eff := s
	if eff != nil && eff.Type == "array" && eff.Items != nil {
		eff = eff.Items
	}
	if eff != nil && eff.Ref != "" {
		if r, ok := d.Components.Schemas[refName(eff.Ref)]; ok {
			eff = &r
		}
	}
	if eff != nil {
		req := map[string]bool{}
		for _, n := range eff.Required {
			req[n] = true
		}
		for n, p := range eff.Properties {
			p := p
			b.Props = append(b.Props, Prop{Name: n, Type: typeOf(&p), Required: req[n]})
		}
		sort.Slice(b.Props, func(i, j int) bool { return b.Props[i].Name < b.Props[j].Name })
	}
	return b
}

// Encode writes ix as gzipped compact JSON, byte-stable for a given ix.
func Encode(ix *Index) ([]byte, error) {
	var js bytes.Buffer
	enc := json.NewEncoder(&js)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ix); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestCompression) // header carries no mtime or name
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(js.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Decode reads what Encode wrote.
func Decode(data []byte) (*Index, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	ix := &Index{}
	return ix, json.Unmarshal(b, ix)
}

//go:embed index.json.gz
var embedded []byte

var (
	once   sync.Once
	loaded *Index
	loadEr error
)

// Load returns the embedded index.
func Load() (*Index, error) {
	once.Do(func() { loaded, loadEr = Decode(embedded) })
	return loaded, loadEr
}

// Search returns the operations matching every term (case-insensitive, in the
// path, summary, operationId or a tag), optionally of one method. Order: not
// deprecated first, then by how many terms hit the path, then path and method.
func (ix *Index) Search(terms []string, method string) []*Op {
	type hit struct {
		op   *Op
		path int
	}
	var hits []hit
	method = strings.ToUpper(method)
	for i := range ix.Ops {
		op := &ix.Ops[i]
		if method != "" && op.Method != method {
			continue
		}
		path := strings.ToLower(op.Path)
		other := strings.ToLower(op.Summary + "\n" + op.OperationID + "\n" + strings.Join(op.Tags, "\n"))
		ok, inPath := true, 0
		for _, t := range terms {
			t = strings.ToLower(t)
			switch {
			case strings.Contains(path, t):
				inPath++
			case strings.Contains(other, t):
			default:
				ok = false
			}
		}
		if ok {
			hits = append(hits, hit{op, inPath})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.op.Deprecated != b.op.Deprecated {
			return !a.op.Deprecated
		}
		return a.path > b.path // stable: the index order (path, method) breaks ties
	})
	out := make([]*Op, len(hits))
	for i, h := range hits {
		out[i] = h.op
	}
	return out
}

func isTemplate(seg string) bool { return strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") }

// match reports whether the concrete path matches the template and, if so,
// which segments matched literally. A "{...}" segment in the concrete path
// (a placeholder, as the client's patterns are written) matches any template
// segment but not a literal one.
func match(tmpl, path []string) ([]bool, bool) {
	if len(tmpl) != len(path) {
		return nil, false
	}
	lit := make([]bool, len(tmpl))
	for i, t := range tmpl {
		switch {
		case isTemplate(t):
			if path[i] == "" {
				return nil, false
			}
		case t == path[i]:
			lit[i] = true
		default:
			return nil, false
		}
	}
	return lit, true
}

// Lookup finds the operation for a method and a template or concrete path.
// Literal segments win over templates, the leftmost first. When the path
// exists but not for that method, it returns the methods it has.
func (ix *Index) Lookup(method, path string) (op *Op, have []string) {
	method = strings.ToUpper(method)
	path = strings.TrimRight(path, "/")
	segs := strings.Split(path, "/")
	var best []bool
	haveSet := map[string]bool{}
	better := func(a, b []bool) bool { // a beats b
		for i := range a {
			if a[i] != b[i] {
				return a[i]
			}
		}
		return false
	}
	var bestPath string
	for i := range ix.Ops {
		o := &ix.Ops[i]
		lit, ok := match(strings.Split(o.Path, "/"), segs)
		if !ok {
			continue
		}
		haveSet[o.Method] = true
		if o.Method != method {
			continue
		}
		if op == nil || better(lit, best) || (!better(best, lit) && o.Path < bestPath) {
			op, best, bestPath = o, lit, o.Path
		}
	}
	if op != nil {
		return op, nil
	}
	for m := range haveSet {
		have = append(have, m)
	}
	sort.Strings(have)
	return nil, have
}
