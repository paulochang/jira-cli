package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/paulochang/jira-cli/internal/client"
)

// attachment is the part of Jira's attachment object the commands use. Size is
// -1 when Jira gave none (the byte count check is then skipped).
type attachment struct {
	ID, Name, Mime, Created, Author string
	Size                            int64
	obj                             map[string]any
}

func attachmentOf(m map[string]any) attachment {
	a := attachment{ID: str(m, "id"), Name: str(m, "filename"), Mime: str(m, "mimeType"),
		Created: str(m, "created"), Author: str(m, "author", "displayName"), Size: -1, obj: m}
	if n, ok := m["size"].(float64); ok {
		a.Size = int64(n)
	}
	return a
}

// attachmentsOf lists the attachments of an issue object, newest first.
func attachmentsOf(issue map[string]any) []attachment {
	list, _ := get(issue, "fields", "attachment").([]any)
	var out []attachment
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			out = append(out, attachmentOf(m))
		}
	}
	sortNewest(out)
	return out
}

// created parses Jira's timestamp (2026-11-27T13:11:48.611+0200); the zero
// time when it does not parse.
func (a attachment) created() time.Time {
	for _, layout := range []string{"2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700", time.RFC3339} {
		if t, err := time.Parse(layout, a.Created); err == nil {
			return t
		}
	}
	return time.Time{}
}

// newer reports whether a is newer than b: by creation time, then by ID.
func (a attachment) newer(b attachment) bool {
	if ta, tb := a.created(), b.created(); !ta.Equal(tb) {
		return ta.After(tb)
	}
	ia, _ := strconv.Atoi(a.ID)
	ib, _ := strconv.Atoi(b.ID)
	return ia > ib
}

func sortNewest(as []attachment) {
	sort.SliceStable(as, func(i, j int) bool { return as[i].newer(as[j]) })
}

// attFilter holds the --name and --type filters shared by the list and the
// download. No filter keeps everything.
type attFilter struct{ names, types []string }

func newAttFilter(names, types []string) (attFilter, error) {
	f := attFilter{types: types}
	for _, g := range names {
		if _, err := path.Match(strings.ToLower(g), ""); err != nil {
			return f, usageError(fmt.Sprintf("bad --name glob %q", g))
		}
		f.names = append(f.names, strings.ToLower(g))
	}
	return f, nil
}

func (f attFilter) any() bool { return len(f.names) > 0 || len(f.types) > 0 }

// match keeps a file that matches any --name and any --type (when given).
func (f attFilter) match(a attachment) bool {
	if len(f.names) > 0 {
		ok := false
		for _, g := range f.names {
			if m, _ := path.Match(g, strings.ToLower(a.Name)); m {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(f.types) > 0 {
		ok := false
		mime := strings.ToLower(a.Mime)
		for _, t := range f.types {
			t = strings.ToLower(t)
			if strings.HasSuffix(t, "/") && strings.HasPrefix(mime, t) || mime == t {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (f attFilter) apply(as []attachment) []attachment {
	var out []attachment
	for _, a := range as {
		if f.match(a) {
			out = append(out, a)
		}
	}
	return out
}

// describe renders the filters for an error message: --name '*.pdf' --type 'image/'.
func (f attFilter) describe(origNames []string) string {
	var parts []string
	for _, n := range origNames {
		parts = append(parts, "--name "+strconv.Quote(n))
	}
	for _, t := range f.types {
		parts = append(parts, "--type "+strconv.Quote(t))
	}
	return strings.Join(parts, " ")
}

// shown quotes a server-supplied string only when it holds non-printable characters.
func shown(s string) string {
	for _, r := range s {
		if !strconv.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func sizeOf(a attachment) string {
	if a.Size < 0 {
		return "?"
	}
	return humanSize(float64(a.Size))
}

func totalSize(as []attachment) float64 {
	var n int64
	for _, a := range as {
		if a.Size > 0 {
			n += a.Size
		}
	}
	return float64(n)
}

// issueAttachments is `jira issue attachments KEY`.
func issueAttachments(args []string) error {
	fs, c := newFlags("issue attachments")
	var names, types multi
	fs.Var(&names, "name", "only files whose name matches GLOB, case-insensitive (repeatable)")
	fs.Var(&types, "type", "only this MIME type, or a prefix ending in / such as image/ (repeatable)")
	limit := fs.Int("limit", 20, "max files (default 20, 0 = all)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue attachments KEY"); err != nil {
		return err
	}
	if *limit < 0 {
		return usageError("--limit must be >= 0")
	}
	filter, err := newAttFilter(names, types)
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	m, err := cl.GetIssueFields(pos[0], []string{"attachment"})
	if err != nil {
		return err
	}
	all := filter.apply(attachmentsOf(m))
	shownAtts := all
	if *limit > 0 && len(all) > *limit {
		shownAtts = all[:*limit]
	}
	if c.json {
		list := make([]any, 0, len(shownAtts))
		for _, a := range shownAtts {
			if !c.raw {
				delete(a.obj, "content")
				delete(a.obj, "thumbnail")
			}
			list = append(list, a.obj)
		}
		if err := c.printJSON(list); err != nil {
			return err
		}
	} else if len(shownAtts) == 0 {
		noResults()
	} else {
		rows := make([][]string, len(shownAtts))
		for i, a := range shownAtts {
			rows[i] = []string{a.ID, shown(a.Name), a.Mime, sizeOf(a), date(a.Created), orDash(shown(a.Author))}
		}
		table([]string{"ID", "FILENAME", "MIME", "SIZE", "CREATED", "AUTHOR"}, rows)
	}
	printMore(moreHint(len(shownAtts), len(all), len(shownAtts) < len(all)))
	if len(shownAtts) > 0 {
		fmt.Fprintf(stderr, "note: %s, %s; download with jira attachment download --issue %s (same filters) or by ID\n",
			plural(len(all), "file"), humanSize(totalSize(all)), pos[0])
	}
	return nil
}

// problemsError is the error of a download refused before anything was
// fetched: at most five problems, then "+N more".
func problemsError(problems []string) error {
	return fmt.Errorf("nothing downloaded; fix these first:\n  %s", strings.Join(capLines(problems), "\n  "))
}

func cmdAttachment(args []string) error {
	if err := checkGroup("attachment", args); err != nil {
		return err
	}
	switch args[0] {
	case "download":
		return attachmentDownload(args[1:])
	}
	return unknownSub("attachment", args[0])
}

// isTextual reports whether a MIME type is text a terminal can show.
func isTextual(mime string) bool {
	mime, _, _ = strings.Cut(mime, ";")
	mime = strings.ToLower(strings.TrimSpace(mime))
	return strings.HasPrefix(mime, "text/") || mime == "application/json" || mime == "application/xml" ||
		strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml")
}

// stdoutIsTerminal: stdout is a character device that is not /dev/null.
func stdoutIsTerminal() bool {
	fi, err := os.Stdout.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if dn, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, dn) {
		return false
	}
	return true
}

// isTerminal is a var so a test can stand in for a terminal.
var isTerminal = stdoutIsTerminal

// linkFile is os.Link; a test replaces it to force the fallback.
var linkFile = os.Link

// unsafeName says why a file name from the server cannot be used as is, or "".
func unsafeName(name string) string {
	switch {
	case name == "":
		return "empty name"
	case name == "." || name == "..":
		return "name is " + name
	case strings.ContainsAny(name, "/\\\x00"):
		return "name contains a path separator or NUL"
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "name contains a control character"
		}
	}
	return ""
}

// joinDir joins a directory and a file name; "." gives "./name", as printed.
func joinDir(dir, name string) string {
	return strings.TrimSuffix(dir, "/") + "/" + name
}

// writeAtomic fills a temp file next to dst through fetch, checks the byte
// count against size (when >= 0) and moves it to dst. Without force an
// existing dst is an error, even one that appeared meanwhile. On any error
// nothing is left behind.
func writeAtomic(dst string, size int64, force bool, fetch func(io.Writer) (int64, error)) (err error) {
	dir, base := filepath.Split(dst)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, "."+base+".*.part")
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				tmp.Close()
			}
			os.Remove(tmp.Name())
		}
	}()
	n, err := fetch(tmp)
	if err != nil {
		return err
	}
	if size >= 0 && n != size {
		return fmt.Errorf("got %d bytes, expected %d", n, size)
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Chmod(0o644); err != nil {
		return err
	}
	closed = true
	if err = tmp.Close(); err != nil {
		return err
	}
	if force {
		return os.Rename(tmp.Name(), dst)
	}
	exists := fmt.Errorf("%s exists (use --force to overwrite)", dst)
	switch lerr := linkFile(tmp.Name(), dst); {
	case lerr == nil:
		os.Remove(tmp.Name())
		return nil
	case errors.Is(lerr, fs.ErrExist):
		return exists
	}
	// No hard links here (some filesystems): check, then rename.
	if _, serr := os.Lstat(dst); serr == nil {
		return exists
	}
	return os.Rename(tmp.Name(), dst)
}

// dlItem is one planned download.
type dlItem struct {
	att       attachment
	name      string // name it is saved under
	dest      string // "" for stdout
	renamed   bool
	overwrite bool
}

func (it dlItem) entry(dry bool) map[string]any {
	m := map[string]any{"id": it.att.ID, "filename": it.att.Name, "size": it.att.Size, "mimeType": it.att.Mime,
		"path": it.dest, "renamed": it.renamed}
	if dry {
		m["dryRun"] = true
		m["overwrite"] = it.overwrite
	}
	return m
}

func attachmentDownload(args []string) error {
	fs, c := newFlags("attachment download")
	var names, types multi
	issue := fs.String("issue", "", "download the attachments of this issue (with --name/--type: only those)")
	fs.Var(&names, "name", "with --issue: only files whose name matches GLOB, case-insensitive (repeatable)")
	fs.Var(&types, "type", "with --issue: only this MIME type, or a prefix ending in / such as image/ (repeatable)")
	dir := fs.String("dir", "", "directory to save into, must exist (default .)")
	var output string
	fs.StringVar(&output, "output", "", "one ID only: file, existing directory, or - for stdout")
	fs.StringVar(&output, "o", "", "same as --output")
	force := fs.Bool("force", false, "overwrite existing files; with -o -, allow binary data to a terminal")
	dry := fs.Bool("dry-run", false, "print the plan (same metadata requests, no download)")
	follow := fs.Bool("follow-redirects", false, "follow a redirect Jira answers (https only; credentials go only to the Jira site)")
	ids, err := parse(fs, args)
	if err != nil {
		return err
	}
	switch {
	case len(ids) > 0 && *issue != "":
		return usageError("attachment download: give IDs or --issue, not both")
	case len(ids) == 0 && *issue == "":
		return usageError("attachment download: expected ID... or --issue KEY")
	case *issue == "" && (len(names) > 0 || len(types) > 0):
		return usageError("attachment download: --name and --type need --issue")
	case output != "" && *issue != "":
		return usageError("attachment download: -o works with one ID, not with --issue")
	case output != "" && len(ids) > 1:
		return usageError("attachment download: -o works with one ID, not several")
	case output == "-" && c.json:
		return usageError("attachment download: -o - cannot be combined with --json")
	case output != "" && *dir != "":
		return usageError("attachment download: --dir cannot be combined with -o")
	}
	for _, id := range ids {
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			return usageError(fmt.Sprintf("attachment download: %q is not a numeric attachment ID", id))
		}
	}
	filter, err := newAttFilter(names, types)
	if err != nil {
		return err
	}
	saveDir := *dir
	if saveDir == "" {
		saveDir = "."
	}
	if output == "" {
		if fi, err := os.Stat(saveDir); err != nil || !fi.IsDir() {
			return fmt.Errorf("--dir %s: no such directory", saveDir)
		}
	}
	cl, err := c.client()
	if err != nil {
		return err
	}

	// Request 1: metadata.
	var atts []attachment
	var problems []string
	if *issue != "" {
		m, err := cl.GetIssueFields(*issue, []string{"attachment"})
		if err != nil {
			return err
		}
		atts = filter.apply(attachmentsOf(m))
		if len(atts) == 0 {
			if filter.any() {
				return fmt.Errorf("no attachment on %s matches %s", *issue, filter.describe(names))
			}
			return fmt.Errorf("no attachment on %s", *issue)
		}
	} else {
		seen := map[string]bool{}
		for _, id := range ids {
			id = strings.TrimLeft(id, "0") // 0042 is 42
			if id == "" {
				id = "0"
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			var m map[string]any
			err := cl.Do("GET", "/rest/api/2/attachment/"+url.PathEscape(id), nil, nil, &m)
			var ce *client.Error
			if errors.As(err, &ce) && (ce.Status == 400 || ce.Status == 403 || ce.Status == 404) {
				problems = append(problems, fmt.Sprintf("attachment %s: %v", id, err))
				continue
			}
			if err != nil {
				return err
			}
			a := attachmentOf(m)
			if a.ID == "" {
				a.ID = id
			}
			atts = append(atts, a)
		}
	}

	// Plan: names, destinations and every conflict, before any byte.
	newest := map[string]string{} // name -> ID of the newest file with it
	for _, a := range atts {
		if id, ok := newest[a.Name]; !ok || a.newer(attachmentByID(atts, id)) {
			newest[a.Name] = a.ID
		}
	}
	used := map[string]string{}
	var items []dlItem
	for _, a := range atts {
		it := dlItem{att: a, name: a.Name}
		if output == "" || output != "-" && isDir(output) {
			target := saveDir
			if output != "" {
				target = output
			}
			if why := unsafeName(a.Name); why != "" {
				problems = append(problems, fmt.Sprintf("attachment %s: unsafe file name %s from the server (%s); download it by ID with --output FILE", a.ID, strconv.QuoteToASCII(a.Name), why))
				continue
			}
			if newest[a.Name] != a.ID {
				it.name, it.renamed = a.ID+"-"+a.Name, true
			}
			it.dest = joinDir(target, it.name)
		} else if output != "-" {
			it.dest = output // a file path the user chose
			if strings.HasSuffix(output, "/") {
				problems = append(problems, fmt.Sprintf("attachment %s: %s is not an existing directory", a.ID, output))
				continue
			}
			if fi, err := os.Stat(filepath.Dir(output)); err != nil || !fi.IsDir() {
				problems = append(problems, fmt.Sprintf("attachment %s: the directory of %s does not exist", a.ID, output))
				continue
			}
			it.name = filepath.Base(output)
		} else if isTerminal() && !isTextual(a.Mime) && !*force {
			problems = append(problems, fmt.Sprintf("attachment %s: %s is not text and stdout is a terminal (use --force, or redirect it)", a.ID, a.Mime))
			continue
		}
		if it.dest != "" {
			if other, ok := used[it.dest]; ok {
				problems = append(problems, fmt.Sprintf("attachment %s: %s is also the destination of %s", a.ID, it.dest, other))
				continue
			}
			used[it.dest] = a.ID
			if fi, err := os.Lstat(it.dest); err == nil {
				switch {
				case fi.IsDir():
					problems = append(problems, fmt.Sprintf("attachment %s: %s is a directory", a.ID, it.dest))
					continue
				case !*force:
					problems = append(problems, fmt.Sprintf("attachment %s: %s exists (use --force to overwrite)", a.ID, it.dest))
					continue
				}
				it.overwrite = true
			}
		}
		items = append(items, it)
	}
	if len(problems) > 0 {
		return problemsError(problems)
	}

	files := make([]attachment, len(items))
	for i, it := range items {
		files[i] = it.att
	}
	where := saveDir
	if output != "" {
		where = output
	}

	if *dry {
		if c.json {
			list := make([]any, len(items))
			for i, it := range items {
				list[i] = it.entry(true)
			}
			return printEntries(list)
		}
		for _, it := range items {
			fmt.Printf("would save %s (%s) to %s%s\n", shown(it.att.ID+" "+it.att.Name), sizeOf(it.att), destOrStdout(it), notes(it, true))
		}
		fmt.Printf("total: %s, %s\n", plural(len(items), "file"), humanSize(totalSize(files)))
		return nil
	}

	// Request 2: content, one file at a time.
	var saved []any
	var savedAtts []attachment
	fail := func(i int, err error) error {
		if c.json && len(saved) > 0 {
			printEntries(saved)
		}
		var rest []string
		for _, it := range items[i:] {
			rest = append(rest, it.att.ID)
		}
		var re *client.RedirectError
		if errors.As(err, &re) {
			err = fmt.Errorf("Jira redirected the download to %s; rerun with --follow-redirects to follow it (credentials are sent only to the Jira site)", re.Location)
		}
		return fmt.Errorf("attachment %s %s: %w; not downloaded: %s", items[i].att.ID, shown(items[i].att.Name), err, strings.Join(rest, ", "))
	}
	for i, it := range items {
		q := url.Values{"redirect": {"false"}}
		p := "/rest/api/2/attachment/content/" + url.PathEscape(it.att.ID)
		if it.dest == "" {
			n, err := cl.Download(p, q, os.Stdout, *follow)
			if err != nil {
				return fail(i, err)
			}
			if it.att.Size >= 0 && n != it.att.Size {
				return fail(i, fmt.Errorf("got %d bytes, expected %d", n, it.att.Size))
			}
			fmt.Fprintf(stderr, "note: saved %s (%s) to stdout\n", shown(it.att.Name), sizeOf(it.att))
			return nil
		}
		err := writeAtomic(it.dest, it.att.Size, *force, func(w io.Writer) (int64, error) { return cl.Download(p, q, w, *follow) })
		if err != nil {
			return fail(i, err)
		}
		saved = append(saved, it.entry(false))
		savedAtts = append(savedAtts, it.att)
		if !c.json {
			fmt.Printf("saved %s (%s) to %s%s\n", shown(it.name), sizeOf(it.att), shown(it.dest), notes(it, false))
		}
	}
	if c.json {
		return printEntries(saved)
	}
	if len(items) > 1 {
		fmt.Printf("saved %s (%s) to %s\n", plural(len(items), "file"), humanSize(totalSize(savedAtts)), shown(where))
	}
	return nil
}

func attachmentByID(as []attachment, id string) attachment {
	for _, a := range as {
		if a.ID == id {
			return a
		}
	}
	return attachment{}
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func destOrStdout(it dlItem) string {
	if it.dest == "" {
		return "stdout"
	}
	return shown(it.dest)
}

// notes is the parenthesised tail of an output line.
func notes(it dlItem, dry bool) string {
	var n []string
	if it.renamed {
		n = append(n, "renamed: duplicate name")
	}
	if dry && it.overwrite {
		n = append(n, "overwrite")
	}
	if len(n) == 0 {
		return ""
	}
	return " (" + strings.Join(n, ", ") + ")"
}

// printEntries prints the unpruned summary array of a download.
func printEntries(list []any) error {
	s, err := encodeJSON(list)
	if err != nil {
		return err
	}
	fmt.Println(s)
	return nil
}
