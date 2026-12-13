package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
)

// defaultMaxBytes is the output budget of `jira api` (0 = unlimited).
const defaultMaxBytes = 64 * 1024

// defaultAPILimit is the item limit of `jira api get --paginate`.
const defaultAPILimit = 100

func cmdAPI(args []string) error {
	if err := checkGroup("api", args); err != nil {
		return err
	}
	switch args[0] {
	case "search":
		return cmdAPISearch(args[1:])
	case "describe":
		return cmdAPIDescribe(args[1:])
	case "get":
		return cmdAPIGet(args[1:])
	case "post":
		return cmdAPIWrite("POST", args[1:])
	case "put":
		return cmdAPIWrite("PUT", args[1:])
	case "delete":
		return cmdAPIWrite("DELETE", args[1:])
	}
	return unknownSub("api", args[0])
}

// moreHint is the stderr line for a list that was cut off: shown rows, the
// total when Jira gave one (total <= 0 means none) and whether more exist. It
// returns "" when nothing was cut off.
func moreHint(shown, total int, more bool) string {
	switch {
	case !more:
		return ""
	case total > 0:
		return fmt.Sprintf("more: showing %d of %d; --limit N for more, --limit 0 for all", shown, total)
	}
	return fmt.Sprintf("more: showing %d, more exist; --limit N for more, --limit 0 for all", shown)
}

// printMore writes a moreHint to stderr, if it is not empty.
func printMore(hint string) {
	if hint != "" {
		fmt.Fprintln(stderr, hint)
	}
}

var (
	schemeRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	badPathRe = regexp.MustCompile(`(?i)%2e|%2f|%5c`)
)

// apiPath checks and splits the PATH argument of `jira api`. It returns the
// path exactly as the user escaped it (never the decoded form) and the parsed
// query. It is pure and method-agnostic. Every failure is a usage error.
func apiPath(s string) (string, url.Values, error) {
	bad := func(why string) (string, url.Values, error) {
		return "", nil, usageError(fmt.Sprintf("api: invalid PATH %q: %s", s, why))
	}
	if strings.HasPrefix(s, "//") || schemeRe.MatchString(s) {
		return bad("give a path such as /rest/api/2/myself, not a URL")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return bad("control characters are not allowed")
		}
	}
	if strings.ContainsAny(s, `\#`) {
		return bad(`"\" and "#" are not allowed`)
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	path, rawQuery, hasQuery := strings.Cut(s, "?")
	if !strings.HasPrefix(path, "/rest/") {
		return bad("the path must start with /rest/")
	}
	if badPathRe.MatchString(path) {
		return bad("%2e, %2f and %5c are not allowed in the path")
	}
	dec, err := url.PathUnescape(path)
	if err != nil {
		return bad("bad percent-escape in the path")
	}
	for _, r := range dec {
		if r < 0x20 || r == 0x7f {
			return bad("control characters are not allowed")
		}
	}
	for _, seg := range strings.Split(dec[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return bad(`the path has an empty, "." or ".." segment`)
		}
	}
	var q url.Values
	if hasQuery {
		if q, err = url.ParseQuery(rawQuery); err != nil {
			return bad("bad query string: " + err.Error())
		}
	}
	return path, q, nil
}

func cmdAPIGet(args []string) error {
	fs, c := newFlags("api get")
	fs.Lookup("json").Usage = "accepted and changes nothing: the output is JSON already (pruned unless --raw)"
	fs.Lookup("raw").Usage = "print the body exactly as Jira sent it (with --paginate: re-encoded and merged)"
	var paginate bool
	var limit, maxBytes int
	fs.BoolVar(&paginate, "paginate", false, "follow the paging of a list and merge the pages")
	fs.IntVar(&limit, "limit", defaultAPILimit, "with --paginate, stop after N items (default 100, 0 = all)")
	fs.IntVar(&maxBytes, "max-bytes", defaultMaxBytes, "fail instead of printing more than N bytes (default 64 KB, 0 = all)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError("api get: expected PATH")
	}
	path, q, err := apiPath(pos[0])
	if err != nil {
		return err
	}
	limitSet := false
	fs.Visit(func(f *flag.Flag) { limitSet = limitSet || f.Name == "limit" })
	if limitSet && !paginate {
		return usageError("api get: --limit needs --paginate (without it, use maxResults= in PATH)")
	}
	if limit < 0 || maxBytes < 0 {
		return usageError("api get: --limit and --max-bytes must be >= 0")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if paginate {
		res, err := cl.PagesRaw(path, q, limit)
		if err != nil {
			return apiError(path, err)
		}
		if res.Paged {
			printMore(moreHint(res.Items, res.Total, res.More))
		} else if _, isMap := res.Body.(map[string]any); isMap {
			fmt.Fprintln(stderr, "note: the response is not a paged list; printed as is")
		}
		return c.emitAPI(res.Body, nil, maxBytes)
	}
	var raw json.RawMessage
	if err := cl.Do("GET", path, q, nil, &raw); err != nil {
		return apiError(path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	if m, ok := v.(map[string]any); ok {
		if h := pageHint(m); h != "" {
			fmt.Fprintln(stderr, h)
		}
	}
	return c.emitAPI(v, raw, maxBytes)
}

// apiError adds the pointer to `attachment download` to the not-JSON error of
// the attachment content endpoint.
func apiError(path string, err error) error {
	var ce *client.Error
	if errors.As(err, &ce) && ce.Status == 404 {
		return fmt.Errorf("%w (find the endpoint with jira api search)", err)
	}
	if !errors.As(err, &ce) && strings.Contains(err.Error(), "response is not JSON") &&
		strings.HasPrefix(path, "/rest/api/2/attachment/content/") {
		return fmt.Errorf("%w (use jira attachment download ID)", err)
	}
	return err
}

// pageHint is the stderr line for a single page of a list envelope that has
// more behind it ("" when it has none, or is no list).
func pageHint(m map[string]any) string {
	key := client.ItemKey(m)
	if key == "" {
		return ""
	}
	n := len(m[key].([]any))
	total := client.IntOf(m["total"], -1)
	last, hasLast := m["isLast"].(bool)
	token, _ := m["nextPageToken"].(string)
	more := token != "" || (hasLast && !last) ||
		(!hasLast && total >= 0 && client.IntOf(m["startAt"], 0)+n < total)
	if !more {
		return ""
	}
	const tail = "; --paginate --limit N for more, or startAt=/maxResults= in PATH"
	if total > 0 {
		return fmt.Sprintf("more: showing %d of %d%s", n, total, tail)
	}
	return fmt.Sprintf("more: showing %d, more exist%s", n, tail)
}

// emitAPI prints v: pruned, or with --raw verbatim (raw, when given, else
// re-encoded). Over the maxBytes budget (0 = unlimited) it prints nothing and
// returns an error carrying the outline.
func (c *common) emitAPI(v any, raw []byte, maxBytes int) error {
	var out string
	orig := v
	if c.raw && raw != nil {
		out = strings.TrimRight(string(raw), "\n")
	} else {
		if !c.raw {
			if v = prune(v); v == nil {
				v = map[string]any{}
				if _, isList := orig.([]any); isList {
					v = []any{}
				}
			}
		}
		s, err := encodeJSON(v)
		if err != nil {
			return err
		}
		out = s
	}
	if maxBytes > 0 && len(out) > maxBytes {
		tree := v
		if c.raw && raw != nil {
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			d.Decode(&tree)
		}
		after := " after pruning"
		if c.raw {
			after = ""
		}
		return fmt.Errorf("response is %s%s, over --max-bytes %s\noutline: %s\nnarrow it: ?fields=a,b in PATH, --limit N, or --max-bytes 0 for all",
			byteSize(len(out)), after, byteSize(maxBytes), outline(tree))
	}
	fmt.Println(out)
	return nil
}

func byteSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

// outline lists the top-level containers of v with their kind and size, the
// biggest first, one level deep.
func outline(v any) string {
	describe := func(x any) string {
		switch t := x.(type) {
		case map[string]any:
			return fmt.Sprintf("object, %d keys", len(t))
		case []any:
			return fmt.Sprintf("array, %d items", len(t))
		}
		return "scalar"
	}
	m, ok := v.(map[string]any)
	if !ok {
		return describe(v)
	}
	type ent struct {
		key  string
		size int
	}
	var ents []ent
	for k, x := range m {
		switch x.(type) {
		case map[string]any, []any:
			b, _ := json.Marshal(x)
			ents = append(ents, ent{k, len(b)})
		}
	}
	if len(ents) == 0 {
		return describe(v)
	}
	sort.Slice(ents, func(i, j int) bool {
		if ents[i].size != ents[j].size {
			return ents[i].size > ents[j].size
		}
		return ents[i].key < ents[j].key
	})
	const maxEnts = 12
	var parts []string
	for i, e := range ents {
		if i == maxEnts {
			parts = append(parts, fmt.Sprintf("%d more", len(ents)-maxEnts))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", e.key, describe(m[e.key])))
	}
	return strings.Join(parts, ", ")
}

// maxAPIBody is the largest request body `jira api post|put` accepts.
const maxAPIBody = 10 << 20

// readAPIBody reads the JSON request body from FILE, or from stdin for "-",
// and checks it. Anything wrong is a usage error, so nothing is sent.
func readAPIBody(src string) (json.RawMessage, error) {
	var r io.Reader = os.Stdin
	if src != "-" {
		f, err := os.Open(src)
		if err != nil {
			return nil, usageError("api: --input: " + err.Error())
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, maxAPIBody+1))
	if err != nil {
		return nil, usageError("api: --input: " + err.Error())
	}
	if len(b) > maxAPIBody {
		return nil, usageError("api: --input is over 10 MiB")
	}
	if !json.Valid(b) {
		return nil, usageError("api: --input is not valid JSON")
	}
	return json.RawMessage(b), nil
}

// cmdAPIWrite is `jira api post|put|delete`: the method is the subcommand.
// --dry-run prints the request and sends nothing.
func cmdAPIWrite(method string, args []string) error {
	name := "api " + strings.ToLower(method)
	fs, c := newFlags(name)
	fs.Lookup("json").Usage = "accepted and changes nothing: the output is JSON already (pruned unless --raw)"
	fs.Lookup("raw").Usage = "print the response body exactly as Jira sent it"
	var input string
	var dry bool
	if method != "DELETE" {
		fs.StringVar(&input, "input", "", "JSON request body: a file, or - for stdin (default: no body)")
	}
	fs.BoolVar(&dry, "dry-run", false, "print the request and send nothing")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError(name + ": expected PATH")
	}
	path, q, err := apiPath(pos[0])
	if err != nil {
		return err
	}
	var body json.RawMessage
	if input != "" {
		if body, err = readAPIBody(input); err != nil {
			return err
		}
	}
	if dry {
		target := path
		if len(q) > 0 {
			target += "?" + q.Encode()
		}
		var one bytes.Buffer
		if body != nil {
			if err := json.Compact(&one, body); err != nil {
				return err
			}
		}
		if c.json {
			v := map[string]any{"dryRun": true, "method": method, "path": target}
			if body != nil {
				v["body"] = json.RawMessage(one.Bytes())
			}
			js, err := encodeJSON(v)
			if err != nil {
				return err
			}
			fmt.Println(js)
		} else if body != nil {
			fmt.Printf("would %s %s (%d bytes)\n%s\n", method, target, one.Len(), one.String())
		} else {
			fmt.Printf("would %s %s\n", method, target)
		}
		fmt.Fprintln(stderr, "dry run: drop --dry-run to send")
		return nil
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	var payload any
	if body != nil {
		payload = body
	}
	var raw json.RawMessage
	if err := cl.Do(method, path, q, payload, &raw); err != nil {
		return apiError(path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		pj, err := encodeJSON(path)
		if err != nil {
			return err
		}
		fmt.Printf("{\"method\":%q,\"path\":%s,\"ok\":true}\n", method, pj)
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	return c.emitAPI(v, raw, 0)
}
