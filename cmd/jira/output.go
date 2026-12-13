package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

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
	userNoise := []string{"active", "emailAddress", "timeZone", "accountType", "locale", "guest"}
	switch {
	case userKeys[parent]:
		if _, ok := m["displayName"]; ok {
			return userNoise
		}
	case parent != "" && isUser(m) && !isIssue(m): // user pickers, watchers, ...
		return userNoise
	case parent == "attachment": // URLs an agent might be tempted to fetch; use attachment download
		return []string{"content", "thumbnail"}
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
// With no rows it prints nothing on stdout and "no results" on stderr.
func table(header []string, rows [][]string) {
	if len(rows) == 0 {
		noResults()
		return
	}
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

// flat renders any JSON value as compact text. Users show as their display name (the accountId survives in --json),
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
			return t["displayName"].(string)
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

// isUser reports whether m is a Jira Cloud user object: an accountId and a
// displayName (which a component, project or status never has).
func isUser(m map[string]any) bool {
	_, ok := m["accountId"].(string)
	_, ok2 := m["displayName"].(string)
	return ok && ok2
}

// flatEntry renders one comment, worklog, issue link, attachment or issue
// (subtask) as a single compact entry.
func flatEntry(m map[string]any) (string, bool) {
	_, hasAuthor := m["author"].(map[string]any)
	switch {
	case hasAuthor && m["body"] != nil: // comment
		who := str(m, "author", "displayName")
		body, _ := m["body"].(string)
		return who + " " + date(str(m, "created")) + ": " + compactWiki(body), true
	case m["timeSpent"] != nil: // worklog
		return strings.Join(strings.Fields(str(m, "author", "displayName")+" "+str(m, "timeSpent")+" "+date(str(m, "started"))), " "), true
	case m["outwardIssue"] != nil || m["inwardIssue"] != nil: // issue link
		dir, other := "outward", m["outwardIssue"]
		if other == nil {
			dir, other = "inward", m["inwardIssue"]
		}
		im, _ := other.(map[string]any)
		return strings.TrimSpace(str(m, "type", dir) + " " + flatIssue(im)), true
	case m["filename"] != nil: // attachment
		s := str(m, "filename")
		if id := str(m, "id"); id != "" {
			s = id + " " + s
		}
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

// mentionRe matches a Jira Cloud wiki mention, [~accountid:712020:abc-...].
var mentionRe = regexp.MustCompile(`\[~accountid:([^\]\s]+)\]`)

// splitCode splits wiki text into pieces with the outside text at even
// indexes and {code}/{noformat} blocks (tags included) at odd ones; an
// unclosed block runs to the end, as in compactWiki.
func splitCode(s string) []string {
	var parts []string
	for {
		loc := codeRe.FindStringSubmatchIndex(s)
		if loc == nil {
			return append(parts, s)
		}
		parts = append(parts, s[:loc[0]])
		name := s[loc[2]:loc[3]]
		rest := s[loc[1]:]
		end := strings.Index(rest, "{"+name+"}")
		if end < 0 {
			return append(parts, s[loc[0]:])
		}
		end += len(name) + 2
		parts = append(parts, s[loc[0]:loc[1]+end])
		s = rest[end:]
	}
}

// walkWiki calls fn on every string under a description or body key, at any
// depth, and stores its result back (maps and slices are changed in place).
func walkWiki(v any, parent string, fn func(string) string) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if str, ok := x.(string); ok && (k == "description" || k == "body") {
				t[k] = fn(str)
				continue
			}
			walkWiki(x, k, fn)
		}
	case []any:
		for _, x := range t {
			walkWiki(x, parent, fn)
		}
	}
}

// expandMentions rewrites [~accountid:ID] in the description and body strings
// of v as @displayName, with one bulk lookup for all distinct ids. It never
// fails: ids that don't resolve, or a failed lookup, leave the markup as is.
// Text inside {code} and {noformat} blocks is not touched.
func expandMentions(cl *client.Client, v any) {
	var ids []string
	seen := map[string]bool{}
	walkWiki(v, "", func(s string) string {
		parts := splitCode(s)
		for i := 0; i < len(parts); i += 2 {
			for _, m := range mentionRe.FindAllStringSubmatch(parts[i], -1) {
				if !seen[m[1]] {
					seen[m[1]] = true
					ids = append(ids, m[1])
				}
			}
		}
		return s
	})
	if len(ids) == 0 {
		return
	}
	users, _ := cl.UsersBulk(ids) // partial results are still useful
	names := map[string]string{}
	for _, u := range users {
		if id, n := str(u, "accountId"), str(u, "displayName"); id != "" && n != "" {
			names[id] = n
		}
	}
	if len(names) == 0 {
		return
	}
	walkWiki(v, "", func(s string) string {
		parts := splitCode(s)
		for i := 0; i < len(parts); i += 2 {
			parts[i] = mentionRe.ReplaceAllStringFunc(parts[i], func(m string) string {
				if n, ok := names[mentionRe.FindStringSubmatch(m)[1]]; ok {
					return "@" + n
				}
				return m
			})
		}
		return strings.Join(parts, "")
	})
}
