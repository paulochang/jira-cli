package main

import (
	"errors"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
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

// TestVersionFileAndChangelog keeps the release version in step: VERSION holds
// a dotted version and the newest CHANGELOG.md entry names it. Offline, no git.
func TestVersionFileAndChangelog(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	ver := strings.TrimSpace(string(raw))
	if !regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`).MatchString(ver) {
		t.Fatalf("VERSION = %q, want dotted numbers such as 0.4.0", ver)
	}
	log, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(log), "\n") {
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		if f := strings.Fields(line); len(f) < 2 || f[1] != ver {
			t.Errorf("first CHANGELOG.md heading is %q, want one for %s", line, ver)
		}
		return
	}
	t.Error("CHANGELOG.md has no '## ' heading")
}
