package main

import (
	"errors"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func pinVersion(t *testing.T, v string, bi *debug.BuildInfo) {
	t.Helper()
	oldV, oldBI := version, buildInfo
	version = v
	buildInfo = func() (*debug.BuildInfo, bool) { return bi, bi != nil }
	t.Cleanup(func() { version, buildInfo = oldV, oldBI })
}

func vcs(rev, modified string) *debug.BuildInfo {
	return &debug.BuildInfo{
		Main:     debug.Module{Version: "v0.0.0-20261102122744-1ebe4904abcd"},
		Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}},
	}
}

func TestVersionOutput(t *testing.T) {
	gv := runtime.Version()
	for _, tc := range []struct {
		name string
		ver  string
		bi   *debug.BuildInfo
		args []string
		want string
	}{
		{"ldflags", "0.1.0", vcs("1ebe4904abcdef", "false"), []string{"version"},
			"version: 0.1.0\ncommit: 1ebe490\ngo: " + gv},
		{"--version", "0.1.0", vcs("1ebe4904abcdef", "false"), []string{"--version"},
			"version: 0.1.0\ncommit: 1ebe490\ngo: " + gv},
		{"module version, dirty", "", vcs("1ebe4904abcdef", "true"), []string{"version"},
			"version: v0.0.0-20261102122744-1ebe4904abcd\ncommit: 1ebe490-dirty\ngo: " + gv},
		{"devel, no vcs", "", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, []string{"version"},
			"version: dev\ngo: " + gv},
		{"no build info", "", nil, []string{"version"},
			"version: dev\ngo: " + gv},
		{"json drops empty commit", "0.2.0", nil, []string{"version", "--json"},
			`{"go":"` + gv + `","version":"0.2.0"}`},
	} {
		pinVersion(t, tc.ver, tc.bi)
		out, calls, err := runCLI(t, nil, tc.args...)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if out != tc.want {
			t.Errorf("%s: stdout = %q, want %q", tc.name, out, tc.want)
		}
		if len(calls) != 0 {
			t.Errorf("%s: sent %d requests, want none", tc.name, len(calls))
		}
	}
}

func TestVersionRejectsArgs(t *testing.T) {
	_, _, err := runCLI(t, nil, "version", "extra")
	if !errors.As(err, new(usageError)) {
		t.Errorf("err = %v, want usageError", err)
	}
}

// TestVersionFileAndChangelog keeps the release version in step: VERSION is
// exactly X.Y.Z, the first CHANGELOG.md heading names it, every heading is
// `## X.Y.Z (unreleased)` or `## X.Y.Z (YYYY-MM-DD)` with a real date, the
// versions strictly descend and only the first may be unreleased. Offline.
func TestVersionFileAndChangelog(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	ver := strings.TrimSpace(string(raw))
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(ver) {
		t.Fatalf("VERSION = %q, want X.Y.Z such as 0.4.0", ver)
	}
	log, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	headingRe := regexp.MustCompile(`^## (\d+)\.(\d+)\.(\d+) \((unreleased|\d{4}-\d{2}-\d{2})\)$`)
	var prev [3]int
	n := 0
	for _, line := range strings.Split(string(log), "\n") {
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		m := headingRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			t.Errorf("CHANGELOG.md heading %q is not `## X.Y.Z (unreleased)` or `## X.Y.Z (YYYY-MM-DD)`", line)
			n++
			continue
		}
		var cur [3]int
		for i := range cur {
			cur[i], _ = strconv.Atoi(m[i+1])
		}
		name := m[1] + "." + m[2] + "." + m[3]
		if n == 0 && name != ver {
			t.Errorf("first CHANGELOG.md heading is %q, want one for %s", line, ver)
		}
		if m[4] == "unreleased" {
			if n > 0 {
				t.Errorf("CHANGELOG.md heading %q: only the first entry may be unreleased", line)
			}
		} else if _, err := time.Parse("2006-01-02", m[4]); err != nil {
			t.Errorf("CHANGELOG.md heading %q: %q is not a date", line, m[4])
		}
		if n > 0 && slices.Compare(cur[:], prev[:]) >= 0 {
			t.Errorf("CHANGELOG.md heading %q is not older than the one above it", line)
		}
		prev = cur
		n++
	}
	if n == 0 {
		t.Error("CHANGELOG.md has no '## ' heading")
	}
}
