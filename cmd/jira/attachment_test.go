package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// fakeAtt is one attachment of the fake Jira. Size defaults to len(Body);
// Fail makes its content request answer 404.
type fakeAtt struct {
	ID, Name, Mime, Created, Body string
	Size                          int
	Fail                          bool
}

func (f fakeAtt) obj() map[string]any {
	size := f.Size
	if size == 0 {
		size = len(f.Body)
	}
	return map[string]any{
		"self": "https://example.atlassian.net/rest/api/2/attachment/" + f.ID, "id": f.ID, "filename": f.Name,
		"author":  map[string]any{"accountId": acct1, "displayName": "Ana Lima", "emailAddress": "ana@example.com", "active": true},
		"created": f.Created, "size": size, "mimeType": f.Mime,
		"content":   "https://example.atlassian.net/rest/api/2/attachment/content/" + f.ID,
		"thumbnail": "https://example.atlassian.net/secure/thumbnail/" + f.ID,
	}
}

// attFake serves issue ACM-1, GET /attachment/{id} and the content endpoint.
// A content request calls onContent first (a test can fail on it).
func attFake(t *testing.T, atts []fakeAtt, onContent func(c call)) func(call, http.ResponseWriter) {
	t.Helper()
	byID := map[string]fakeAtt{}
	var list []any
	for _, a := range atts {
		byID[a.ID] = a
		list = append(list, a.obj())
	}
	return func(c call, w http.ResponseWriter) {
		switch {
		case c.Path == "/rest/api/2/issue/ACM-1":
			json.NewEncoder(w).Encode(map[string]any{"key": "ACM-1", "fields": map[string]any{"attachment": list}})
		case strings.HasPrefix(c.Path, "/rest/api/2/attachment/content/"):
			if onContent != nil {
				onContent(c)
			}
			a, ok := byID[strings.TrimPrefix(c.Path, "/rest/api/2/attachment/content/")]
			if !ok || a.Fail {
				w.WriteHeader(404)
				w.Write([]byte(`{"errorMessages":["gone"]}`))
				return
			}
			w.Header().Set("Content-Type", a.Mime)
			w.Write([]byte(a.Body))
		case strings.HasPrefix(c.Path, "/rest/api/2/attachment/"):
			a, ok := byID[strings.TrimPrefix(c.Path, "/rest/api/2/attachment/")]
			if !ok {
				w.WriteHeader(404)
				w.Write([]byte(`{"errorMessages":["The attachment does not exist"]}`))
				return
			}
			json.NewEncoder(w).Encode(a.obj())
		default:
			w.WriteHeader(500)
		}
	}
}

// runAtt is runCLI plus stderr and the exit code.
func runAtt(t *testing.T, h func(call, http.ResponseWriter), args ...string) (out, errOut string, calls []call, code int) {
	t.Helper()
	var b bytes.Buffer
	old := stderr
	stderr = &b
	defer func() { stderr = old }()
	out, calls, err := runCLI(t, h, args...)
	code = exitCode(err, &b)
	return out, b.String(), calls, code
}

func contentCalls(calls []call) (n int) {
	for _, c := range calls {
		if strings.HasPrefix(c.Path, "/rest/api/2/attachment/content/") {
			n++
		}
	}
	return
}

func noContent2(t *testing.T) func(call) {
	return func(c call) { t.Errorf("unexpected content request %s", c.Path) }
}

var threeAtts = []fakeAtt{
	{ID: "100", Name: "Old.csv", Mime: "text/csv", Created: "2026-11-01T10:00:00.000+0200", Body: "a,b\n1,2\n"},
	{ID: "102", Name: "Shot.png", Mime: "image/png", Created: "2026-11-03T10:00:00.000+0200", Body: "PNGDATA"},
	{ID: "101", Name: "Page.csv", Mime: "text/csv", Created: "2026-11-02T10:00:00.000+0200", Body: "x,y\n"},
}

func slurp(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func noParts(t *testing.T, dir string) {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, ".*.part"))
	if len(m) > 0 {
		t.Errorf("left temp files: %v", m)
	}
}

func TestIssueAttachmentsTable(t *testing.T) {
	out, errOut, calls, code := runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1")
	want := "ID\tFILENAME\tMIME\tSIZE\tCREATED\tAUTHOR\n" +
		"102\tShot.png\timage/png\t7B\t2026-11-03\tAna Lima\n" +
		"101\tPage.csv\ttext/csv\t4B\t2026-11-02\tAna Lima\n" +
		"100\tOld.csv\ttext/csv\t8B\t2026-11-01\tAna Lima"
	if code != 0 || out != want {
		t.Errorf("code %d, out:\n%s\nwant:\n%s", code, out, want)
	}
	if len(calls) != 1 || calls[0].Path != "/rest/api/2/issue/ACM-1" || calls[0].RawQuery != "fields=attachment" {
		t.Errorf("calls = %+v", calls)
	}
	if errOut != "note: 3 files, 19B; download with jira attachment download --issue ACM-1 (same filters) or by ID\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestIssueAttachmentsFilters(t *testing.T) {
	ids := func(out string) string {
		var ids []string
		for i, l := range strings.Split(out, "\n") {
			if i > 0 && l != "" {
				ids = append(ids, strings.Split(l, "\t")[0])
			}
		}
		return strings.Join(ids, ",")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--name", "*.CSV"}, "101,100"},
		{[]string{"--name", "page*", "--name", "SHOT.*"}, "102,101"},
		{[]string{"--type", "text/csv"}, "101,100"},
		{[]string{"--type", "image/"}, "102"},
		{[]string{"--type", "image/", "--type", "text/csv"}, "102,101,100"},
		{[]string{"--name", "*.csv", "--type", "image/"}, ""},
		{[]string{"--name", "*.pdf"}, ""},
	} {
		out, errOut, _, code := runAtt(t, attFake(t, threeAtts, nil), append([]string{"issue", "attachments", "ACM-1"}, tc.args...)...)
		if code != 0 || ids(out) != tc.want {
			t.Errorf("%v: code %d, ids %q, want %q", tc.args, code, ids(out), tc.want)
		}
		if tc.want == "" && (out != "" || errOut != "no results\n") {
			t.Errorf("%v: nothing matched but printed %q / %q", tc.args, out, errOut)
		}
	}
}

func TestIssueAttachmentsLimitAndJSON(t *testing.T) {
	out, errOut, _, code := runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1", "--limit", "2")
	if code != 0 || strings.Count(out, "\n") != 2 {
		t.Errorf("code %d, out %q", code, out)
	}
	if !strings.HasPrefix(errOut, "more: showing 2 of 3; --limit N for more, --limit 0 for all\n") ||
		!strings.Contains(errOut, "note: 3 files, 19B;") {
		t.Errorf("stderr = %q", errOut)
	}
	out, _, _, _ = runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1", "--limit", "0", "--json")
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 3 {
		t.Fatalf("%v: %s", err, out)
	}
	for _, a := range list {
		if _, ok := a["content"]; ok {
			t.Errorf("content survived: %v", a)
		}
		if _, ok := a["thumbnail"]; ok {
			t.Errorf("thumbnail survived: %v", a)
		}
		if a["id"] == nil || a["filename"] == nil {
			t.Errorf("lost id/filename: %v", a)
		}
	}
	if strings.Contains(out, "example.atlassian.net") || strings.Contains(out, "ana@example.com") {
		t.Errorf("urls or emails in %s", out)
	}
	out, _, _, _ = runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1", "--name", "*.pdf", "--json")
	if out != "[]" {
		t.Errorf("empty json = %q", out)
	}
	_, _, _, code = runAtt(t, attFake(t, threeAtts, nil), "issue", "attachments", "ACM-1", "--name", "[")
	if code != 2 {
		t.Errorf("bad glob exit %d, want 2", code)
	}
}

func TestDownloadOneID(t *testing.T) {
	dir := t.TempDir()
	out, _, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "--dir", dir)
	if code != 0 || out != "saved Page.csv (4B) to "+dir+"/Page.csv" {
		t.Errorf("code %d, out %q", code, out)
	}
	if slurp(t, filepath.Join(dir, "Page.csv")) != "x,y\n" {
		t.Error("wrong content")
	}
	fi, _ := os.Stat(filepath.Join(dir, "Page.csv"))
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
	if len(calls) != 2 || calls[0].Path != "/rest/api/2/attachment/101" || calls[1].Path != "/rest/api/2/attachment/content/101" ||
		calls[1].RawQuery != "redirect=false" || calls[1].Method != "GET" {
		t.Errorf("calls = %+v", calls)
	}
	for _, c := range calls {
		if c.Header.Get("Authorization") == "" {
			t.Errorf("no auth on %s", c.Path)
		}
	}
	noParts(t, dir)
}

func TestDownloadDefaultDirIsCwd(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
	out, _, _, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101")
	if code != 0 || out != "saved Page.csv (4B) to ./Page.csv" {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestDownloadSeveralIDs(t *testing.T) {
	dir := t.TempDir()
	out, _, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "102", "100", "--dir", dir)
	want := "saved Shot.png (7B) to " + dir + "/Shot.png\nsaved Old.csv (8B) to " + dir + "/Old.csv\nsaved 2 files (15B) to " + dir
	if code != 0 || out != want {
		t.Errorf("code %d, out:\n%s\nwant:\n%s", code, out, want)
	}
	var paths []string
	for _, c := range calls {
		paths = append(paths, c.Path)
	}
	wantPaths := "/rest/api/2/attachment/102 /rest/api/2/attachment/100 /rest/api/2/attachment/content/102 /rest/api/2/attachment/content/100"
	if strings.Join(paths, " ") != wantPaths {
		t.Errorf("paths = %v", paths)
	}
}

func TestDownloadIssue(t *testing.T) {
	dir := t.TempDir()
	_, _, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "--issue", "ACM-1", "--dir", dir)
	if code != 0 || len(calls) != 4 || calls[0].Path != "/rest/api/2/issue/ACM-1" {
		t.Errorf("code %d, calls %+v", code, calls)
	}
	for _, n := range []string{"Old.csv", "Page.csv", "Shot.png"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Error(err)
		}
	}
	dir = t.TempDir()
	out, _, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "--issue", "ACM-1", "--type", "image/", "--dir", dir)
	if code != 0 || len(calls) != 2 || !strings.HasPrefix(out, "saved Shot.png") {
		t.Errorf("code %d, calls %+v, out %q", code, calls, out)
	}
	// nothing matches: exit 1, no content request
	_, errOut, calls, code := runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "--issue", "ACM-1", "--name", "*.pdf", "--dir", dir)
	if code != 1 || len(calls) != 1 || !strings.Contains(errOut, "no attachment on ACM-1 matches --name \"*.pdf\"") {
		t.Errorf("code %d, calls %d, stderr %q", code, len(calls), errOut)
	}
}

func TestDownloadPlanBeforeAnyByte(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Page.csv"), []byte("keep"), 0o644)
	atts := append([]fakeAtt{}, threeAtts...)
	atts = append(atts, fakeAtt{ID: "103", Name: "../x", Mime: "text/plain", Created: "2026-11-04T10:00:00.000+0200", Body: "evil"})
	_, errOut, calls, code := runAtt(t, attFake(t, atts, noContent2(t)), "attachment", "download", "101", "103", "100", "999", "--dir", dir)
	if code != 1 || contentCalls(calls) != 0 {
		t.Errorf("code %d, content calls %d", code, contentCalls(calls))
	}
	for _, want := range []string{"attachment 101:", "Page.csv exists", "attachment 103: unsafe file name", "--output FILE", "attachment 999:"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "Old.csv")); err == nil {
		t.Error("a file was written although the plan failed")
	}
	if slurp(t, filepath.Join(dir, "Page.csv")) != "keep" {
		t.Error("existing file touched")
	}
}

func TestDownloadDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	atts := []fakeAtt{
		{ID: "200", Name: "R.csv", Mime: "text/csv", Created: "2026-11-01T10:00:00.000+0200", Body: "old"},
		{ID: "201", Name: "R.csv", Mime: "text/csv", Created: "2026-11-05T10:00:00.000+0200", Body: "newest"},
		{ID: "202", Name: "R.csv", Mime: "text/csv", Created: "2026-11-03T10:00:00.000+0200", Body: "mid"},
	}
	out, _, _, code := runAtt(t, attFake(t, atts, nil), "attachment", "download", "--issue", "ACM-1", "--dir", dir)
	if code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if slurp(t, filepath.Join(dir, "R.csv")) != "newest" || slurp(t, filepath.Join(dir, "200-R.csv")) != "old" ||
		slurp(t, filepath.Join(dir, "202-R.csv")) != "mid" {
		t.Errorf("files wrong: %s", out)
	}
	if strings.Count(out, "(renamed: duplicate name)") != 2 || !strings.Contains(out, "saved 200-R.csv (3B) to "+dir+"/200-R.csv (renamed: duplicate name)") {
		t.Errorf("out:\n%s", out)
	}
	// --json: always an array, with renamed
	dir = t.TempDir()
	out, _, _, _ = runAtt(t, attFake(t, atts, nil), "attachment", "download", "--issue", "ACM-1", "--dir", dir, "--json")
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 3 {
		t.Fatalf("%v: %s", err, out)
	}
	if list[0]["id"] != "201" || list[0]["renamed"] != false || list[1]["renamed"] != true || list[0]["mimeType"] != "text/csv" ||
		list[0]["path"] != dir+"/R.csv" || list[0]["size"] != float64(6) || list[0]["filename"] != "R.csv" {
		t.Errorf("json = %s", out)
	}
	dir = t.TempDir()
	out, _, _, _ = runAtt(t, attFake(t, atts, nil), "attachment", "download", "201", "--dir", dir, "--json")
	if !strings.HasPrefix(out, "[") {
		t.Errorf("one file must still be an array: %s", out)
	}
}

func TestDownloadDryRun(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Page.csv"), []byte("keep"), 0o644)
	out, _, calls, code := runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "--issue", "ACM-1", "--dir", dir, "--dry-run", "--force")
	want := "would save 102 Shot.png (7B) to " + dir + "/Shot.png\n" +
		"would save 101 Page.csv (4B) to " + dir + "/Page.csv (overwrite)\n" +
		"would save 100 Old.csv (8B) to " + dir + "/Old.csv\n" +
		"total: 3 files, 19B"
	if code != 0 || out != want || len(calls) != 1 {
		t.Errorf("code %d, calls %d, out:\n%s\nwant:\n%s", code, len(calls), out, want)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("dry run wrote files: %v", entries)
	}
	_, _, calls, code = runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "101", "100", "--dir", t.TempDir(), "--dry-run")
	if code != 0 || len(calls) != 2 {
		t.Errorf("code %d, calls %d", code, len(calls))
	}
}

func TestDownloadFailureMidBatch(t *testing.T) {
	dir := t.TempDir()
	atts := append([]fakeAtt{}, threeAtts...)
	atts[1].Fail = true // 102 vanished meanwhile
	out, errOut, _, code := runAtt(t, attFake(t, atts, nil), "attachment", "download", "100", "102", "101", "--dir", dir)
	if code != 1 || !strings.HasPrefix(out, "saved Old.csv") {
		t.Errorf("code %d, out %q", code, out)
	}
	if !strings.Contains(errOut, "not downloaded: 102, 101") {
		t.Errorf("stderr = %q", errOut)
	}
	if slurp(t, filepath.Join(dir, "Old.csv")) != "a,b\n1,2\n" {
		t.Error("earlier file lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "Shot.png")); err == nil {
		t.Error("failed file exists")
	}
	if _, err := os.Stat(filepath.Join(dir, "Page.csv")); err == nil {
		t.Error("later file downloaded")
	}
	noParts(t, dir)
}

func TestDownloadShortBody(t *testing.T) {
	dir := t.TempDir()
	atts := []fakeAtt{{ID: "300", Name: "s.txt", Mime: "text/plain", Created: "2026-11-01T10:00:00.000+0200", Body: "abc", Size: 10}}
	_, errOut, _, code := runAtt(t, attFake(t, atts, nil), "attachment", "download", "300", "--dir", dir)
	if code != 1 || !strings.Contains(errOut, "got 3 bytes, expected 10") || !strings.Contains(errOut, "not downloaded: 300") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
}

func TestDownloadFileSafety(t *testing.T) {
	for _, name := range []string{"../x", "a/b", "a\\b", "a\x00b", "..", ".", "a\x07b", ""} {
		atts := []fakeAtt{{ID: "400", Name: name, Mime: "text/plain", Created: "2026-11-01T10:00:00.000+0200", Body: "data"}}
		dir := t.TempDir()
		_, errOut, calls, code := runAtt(t, attFake(t, atts, noContent2(t)), "attachment", "download", "400", "--dir", dir)
		if code != 1 || contentCalls(calls) != 0 || !strings.Contains(errOut, "unsafe file name") {
			t.Errorf("%q: code %d, stderr %q", name, code, errOut)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("%q: created %v", name, entries)
		}
		// the same name is fine for one ID with --output FILE
		dst := filepath.Join(dir, "chosen.txt")
		_, errOut, _, code = runAtt(t, attFake(t, atts, nil), "attachment", "download", "400", "-o", dst)
		if code != 0 || slurp(t, dst) != "data" {
			t.Errorf("%q with -o: code %d, stderr %q", name, code, errOut)
		}
		// and with --issue: still rejected
		_, _, _, code = runAtt(t, attFake(t, atts, noContent2(t)), "attachment", "download", "--issue", "ACM-1", "--dir", dir)
		if code != 1 {
			t.Errorf("%q with --issue: code %d", name, code)
		}
	}
}

func TestDownloadForce(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "Page.csv")
	os.WriteFile(dst, []byte("old"), 0o600)
	_, errOut, calls, code := runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "101", "--dir", dir)
	if code != 1 || !strings.Contains(errOut, "exists (use --force") || contentCalls(calls) != 0 || slurp(t, dst) != "old" {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
	_, _, _, code = runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "--dir", dir, "--force")
	if code != 0 || slurp(t, dst) != "x,y\n" {
		t.Errorf("code %d, content %q", code, slurp(t, dst))
	}
	fi, _ := os.Stat(dst)
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
	noParts(t, dir)
}

func TestDownloadOutputDirAndFile(t *testing.T) {
	dir := t.TempDir()
	out, _, _, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "--output", dir)
	if code != 0 || out != "saved Page.csv (4B) to "+dir+"/Page.csv" || slurp(t, filepath.Join(dir, "Page.csv")) != "x,y\n" {
		t.Errorf("code %d, out %q", code, out)
	}
	file := filepath.Join(dir, "any name.dat")
	out, _, _, code = runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "-o", file, "102")
	if code != 0 || slurp(t, file) != "PNGDATA" || !strings.Contains(out, "saved any name.dat (7B) to "+file) {
		t.Errorf("code %d, out %q", code, out)
	}
	_, errOut, _, code := runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "102", "-o", filepath.Join(dir, "nodir", "f"))
	if code != 1 || !strings.Contains(errOut, "does not exist") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
}

func TestDownloadStdout(t *testing.T) {
	out, errOut, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "-o", "-")
	if code != 0 || out != "x,y" { // runCLI trims the captured stdout
		t.Errorf("code %d, out %q", code, out)
	}
	if !strings.Contains(errOut, "note: saved Page.csv (4B) to stdout") || len(calls) != 2 {
		t.Errorf("stderr %q, calls %d", errOut, len(calls))
	}
	// a terminal refuses binary data unless --force
	oldT := isTerminal
	isTerminal = func() bool { return true }
	t.Cleanup(func() { isTerminal = oldT })
	out, errOut, calls, code = runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "102", "-o", "-")
	if code != 1 || out != "" || contentCalls(calls) != 0 || !strings.Contains(errOut, "stdout is a terminal") {
		t.Errorf("code %d, out %q, stderr %q", code, out, errOut)
	}
	out, _, _, code = runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "102", "-o", "-", "--force")
	if code != 0 || out != "PNGDATA" {
		t.Errorf("force: code %d, out %q", code, out)
	}
	out, _, _, code = runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "-o", "-")
	if code != 0 || out != "x,y" {
		t.Errorf("text to a terminal: code %d, out %q", code, out)
	}
}

func TestDownloadStdoutSizeMismatch(t *testing.T) {
	atts := []fakeAtt{{ID: "300", Name: "s.txt", Mime: "text/plain", Created: "2026-11-01T10:00:00.000+0200", Body: "abc", Size: 10}}
	out, errOut, _, code := runAtt(t, attFake(t, atts, nil), "attachment", "download", "300", "-o", "-")
	if code != 1 || out != "abc" || !strings.Contains(errOut, "got 3 bytes, expected 10") {
		t.Errorf("code %d, out %q, stderr %q", code, out, errOut)
	}
}

func TestDownloadMetadata404(t *testing.T) {
	_, errOut, calls, code := runAtt(t, attFake(t, threeAtts, noContent2(t)), "attachment", "download", "555", "--dir", t.TempDir())
	if code != 1 || len(calls) != 1 || contentCalls(calls) != 0 || !strings.Contains(errOut, "attachment 555") {
		t.Errorf("code %d, calls %d, stderr %q", code, len(calls), errOut)
	}
}

func TestDownloadNeverUsesMetadataContentURL(t *testing.T) {
	dir := t.TempDir()
	_, _, calls, code := runAtt(t, attFake(t, threeAtts, nil), "attachment", "download", "101", "--dir", dir)
	if code != 0 {
		t.Fatal(code)
	}
	for _, c := range calls {
		if strings.Contains(c.Header.Get("Host"), "example.atlassian.net") {
			t.Errorf("request to %s", c.Header.Get("Host"))
		}
	}
	if len(calls) != 2 { // a request to the example host would have failed or been missed; all went to the fake
		t.Errorf("calls %d", len(calls))
	}
}

func TestDownloadNonNumericID(t *testing.T) {
	for _, id := range []string{"abc", "../1", "12a", "-1", ""} {
		_, errOut, calls, code := runAtt(t, nil, "attachment", "download", "--dir", t.TempDir(), "--", id)
		if code != 2 || len(calls) != 0 {
			t.Errorf("%q: code %d, calls %d, stderr %q", id, code, len(calls), errOut)
		}
	}
}

func TestDownloadUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"101", "--issue", "ACM-1"},
		{"101", "--name", "*.csv"},
		{"101", "--type", "text/csv"},
		{"101", "102", "-o", "x"},
		{"--issue", "ACM-1", "-o", "x"},
		{"101", "-o", "-", "--json"},
		{"101", "--dir", dir, "-o", "x"},
		{},
		{"--issue", "ACM-1", "--name", "["},
		{"--force"},
	} {
		_, errOut, calls, code := runAtt(t, nil, append([]string{"attachment", "download"}, args...)...)
		if code != 2 || len(calls) != 0 {
			t.Errorf("%v: code %d, calls %d, stderr %q", args, code, len(calls), errOut)
		}
	}
}

func TestDownloadOutputFlagParsing(t *testing.T) {
	for _, args := range [][]string{
		{"-o", "-", "5"}, {"--output", "-", "5"}, {"--output=-", "5"}, {"5", "-o", "-"}, {"-o=-", "5"}, {"5", "--output", "-"},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		var o string
		fs.StringVar(&o, "output", "", "")
		fs.StringVar(&o, "o", "", "")
		pos, err := parse(fs, args)
		if err != nil || o != "-" || len(pos) != 1 || pos[0] != "5" {
			t.Errorf("%v: o=%q pos=%v err=%v", args, o, pos, err)
		}
	}
}

func TestAttachmentGroupHelp(t *testing.T) {
	for _, args := range [][]string{{"attachment"}, {"attachment", "-h"}} {
		h := helpOf(t, args...)
		want := 2
		if len(args) > 1 {
			want = 0
		}
		if h.code != want || !strings.Contains(h.out, "attachment download ID...") || !strings.Contains(h.out, "attachment download --issue KEY") || h.calls != 0 {
			t.Errorf("%v: code %d, out %q", args, h.code, h.out)
		}
	}
}

func TestIssueViewAttachmentField(t *testing.T) {
	h := attFake(t, threeAtts, nil)
	out, _, _, _ := runAtt(t, h, "issue", "view", "ACM-1", "--fields", "attachment")
	if !strings.Contains(out, "102 Shot.png (7B)") || strings.Contains(out, "example.atlassian.net") {
		t.Errorf("text = %q", out)
	}
	out, _, _, _ = runAtt(t, h, "issue", "view", "ACM-1", "--fields", "attachment", "--json")
	if strings.Contains(out, "example.atlassian.net") || strings.Contains(out, "thumbnail") || !strings.Contains(out, `"id":"102"`) {
		t.Errorf("json = %s", out)
	}
	out, _, _, _ = runAtt(t, h, "issue", "view", "ACM-1", "--fields", "attachment", "--raw")
	if !strings.Contains(out, "example.atlassian.net/rest/api/2/attachment/content/102") || !strings.Contains(out, "thumbnail") {
		t.Errorf("raw lost fields: %s", out)
	}
}

func TestIssueListAttachmentCells(t *testing.T) {
	h := func(c call, w http.ResponseWriter) {
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{map[string]any{"key": "ACM-1", "fields": map[string]any{
			"attachment": []any{threeAtts[0].obj(), threeAtts[1].obj()}}}}, "isLast": true})
	}
	out, _, _, _ := runAtt(t, h, "issue", "list", "--jql", "x", "--fields", "attachment")
	if !strings.Contains(out, "ACM-1\t100 Old.csv (8B) | 102 Shot.png (7B)") {
		t.Errorf("out = %q", out)
	}
}

func TestAPIGetAttachmentDropsURLs(t *testing.T) {
	h := attFake(t, threeAtts, nil)
	out, _, _, _ := runAtt(t, h, "api", "get", "/rest/api/2/issue/ACM-1?fields=attachment")
	if strings.Contains(out, "example.atlassian.net") || strings.Contains(out, "thumbnail") || !strings.Contains(out, `"id":"102"`) {
		t.Errorf("api get = %s", out)
	}
}

func TestIsTextual(t *testing.T) {
	for m, want := range map[string]bool{
		"text/csv": true, "text/plain; charset=utf-8": true, "TEXT/HTML": true, "application/json": true, "application/xml": true,
		"application/vnd.api+json": true, "image/svg+xml": true, "image/png": false, "application/pdf": false,
		"application/octet-stream": false, "": false, "application/zip": false,
	} {
		if isTextual(m) != want {
			t.Errorf("isTextual(%q) = %v", m, !want)
		}
	}
}

func TestUnsafeName(t *testing.T) {
	for n, bad := range map[string]bool{"a.csv": false, "Sample+Report.csv": false, "a b": false, "ü.txt": false,
		"": true, ".": true, "..": true, "a/b": true, "a\\b": true, "a\x00": true, "a\n": true, "a\x7f": true} {
		if (unsafeName(n) != "") != bad {
			t.Errorf("unsafeName(%q) = %q", n, unsafeName(n))
		}
	}
}

func TestShown(t *testing.T) {
	if shown("a b.csv") != "a b.csv" || shown("a\x07b") != strconv.Quote("a\x07b") {
		t.Errorf("%q %q", shown("a b.csv"), shown("a\x07b"))
	}
}

func TestWriteAtomicLinkFallback(t *testing.T) {
	old := linkFile
	t.Cleanup(func() { linkFile = old })
	linkFile = func(a, b string) error { return &os.LinkError{Op: "link", Old: a, New: b, Err: syscall.EPERM} }
	fetch := func(s string) func(w io.Writer) (int64, error) {
		return func(w io.Writer) (int64, error) { n, err := w.Write([]byte(s)); return int64(n), err }
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "f")
	if err := writeAtomic(dst, 3, false, fetch("abc")); err != nil || slurp(t, dst) != "abc" {
		t.Fatalf("fallback: %v", err)
	}
	// the fallback still refuses to clobber
	err := writeAtomic(dst, 3, false, fetch("xyz"))
	if err == nil || !strings.Contains(err.Error(), "exists") || slurp(t, dst) != "abc" {
		t.Errorf("clobbered: %v", err)
	}
	// EEXIST from Link is an error too
	linkFile = func(a, b string) error { return &os.LinkError{Op: "link", Old: a, New: b, Err: syscall.EEXIST} }
	if err := writeAtomic(filepath.Join(dir, "g"), 3, false, fetch("abc")); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("EEXIST: %v", err)
	}
	noParts(t, dir)
	if err := writeAtomic(dst, 3, true, fetch("new")); err != nil || slurp(t, dst) != "new" {
		t.Errorf("force: %v", err)
	}
	if err := writeAtomic(dst, 5, true, fetch("new")); err == nil || slurp(t, dst) != "new" {
		t.Errorf("size mismatch must leave dst alone: %v", err)
	}
	noParts(t, dir)
}

// redirectingFake answers the content request with a 302 to target.
func redirectingFake(t *testing.T, target func() string) func(call, http.ResponseWriter) {
	inner := attFake(t, threeAtts, nil)
	return func(c call, w http.ResponseWriter) {
		if strings.HasPrefix(c.Path, "/rest/api/2/attachment/content/") {
			w.Header().Set("Location", target())
			w.WriteHeader(302)
			return
		}
		inner(c, w)
	}
}

func TestDownloadRedirectIsReportedByDefault(t *testing.T) {
	dir := t.TempDir()
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect target was requested: %s", r.URL)
	}))
	t.Cleanup(media.Close)
	h := redirectingFake(t, func() string { return media.URL + "/file/abc/binary?token=secret" })
	out, errOut, _, code := runAtt(t, h, "attachment", "download", "101", "--dir", dir)
	if code != 1 || out != "" {
		t.Errorf("code %d, out %q", code, out)
	}
	for _, want := range []string{"attachment 101", "Jira redirected the download to " + media.URL + "/file/abc/binary;", "--follow-redirects"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q: %q", want, errOut)
		}
	}
	if strings.Contains(errOut, "secret") {
		t.Errorf("secret in stderr: %q", errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*")); len(m) != 0 {
		t.Errorf("files left: %v", m)
	}
	noParts(t, dir)
}

func TestDownloadFollowRedirects(t *testing.T) {
	dir := t.TempDir()
	var mediaAuth []string
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaAuth = append(mediaAuth, r.Header.Get("Authorization"))
		w.Write([]byte("x,y\n"))
	}))
	t.Cleanup(media.Close)
	h := redirectingFake(t, func() string { return media.URL + "/file/abc/binary?token=secret" })
	out, errOut, _, code := runAtt(t, h, "attachment", "download", "101", "--dir", dir, "--follow-redirects")
	if code != 0 || out != "saved Page.csv (4B) to "+dir+"/Page.csv" {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errOut)
	}
	if slurp(t, filepath.Join(dir, "Page.csv")) != "x,y\n" {
		t.Error("wrong content")
	}
	if len(mediaAuth) != 1 || mediaAuth[0] != "" {
		t.Errorf("media auth: %q", mediaAuth)
	}
}
