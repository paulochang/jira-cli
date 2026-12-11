package main

// Tests for argument parsing, usage/flag error output and exit codes. They
// live in their own file; like the other CLI tests they only talk to httptest
// servers.

import (
	"bytes"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"
)

func TestParseTerminator(t *testing.T) {
	cases := []struct {
		args []string
		pos  []string
		json bool
	}{
		{[]string{"--", "ACM-1", "-notes.txt"}, []string{"ACM-1", "-notes.txt"}, false},
		{[]string{"ACM-1", "--json", "--", "-x"}, []string{"ACM-1", "-x"}, true},
		{[]string{"--", "ACM-1", "--json"}, []string{"ACM-1", "--json"}, false},
		// "--" as a flag value (the = form) is not a terminator
		{[]string{"--ca-file=--", "ACM-1", "--json"}, []string{"ACM-1"}, true},
		{[]string{"--raw", "A"}, []string{"A"}, true},
	}
	for _, tc := range cases {
		fs, c := newFlags("t")
		pos, err := parse(fs, tc.args)
		if err != nil || !reflect.DeepEqual(pos, tc.pos) || c.json != tc.json {
			t.Errorf("%v: pos=%q json=%v err=%v, want %q json=%v", tc.args, pos, c.json, err, tc.pos, tc.json)
		}
	}
}

// A separate value that starts with "-" is a usage error, "--" included.
func TestParseRejectsDashValue(t *testing.T) {
	fs, _ := newFlags("t")
	_, err := parse(fs, []string{"--ca-file", "--", "ACM-1"})
	if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "--ca-file needs a value; to pass one that starts with -, write --ca-file=VALUE") {
		t.Errorf("err = %v", err)
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		err   error
		code  int
		wants string
	}{
		{nil, 0, ""},
		{flag.ErrHelp, 0, ""},
		{usageError("bad"), 2, "error: bad\nrun 'jira help' for usage\n"},
		{flagError{errors.New("boom"), "issue list"}, 2, "error: boom\nrun 'jira issue list -h' for flags\n"},
		{errors.New("x"), 1, "error: x\n"},
	}
	currentCmd = ""
	for _, tc := range cases {
		var b bytes.Buffer
		if code := exitCode(tc.err, &b); code != tc.code || b.String() != tc.wants {
			t.Errorf("%v: code=%d out=%q", tc.err, code, b.String())
		}
	}
	// A usage error names the help of the command that was parsed last, or of the group.
	currentCmd = "issue list"
	var hb bytes.Buffer
	if exitCode(usageError("bad"), &hb) != 2 || hb.String() != "error: bad\nrun 'jira issue list -h' for usage\n" {
		t.Errorf("usage error after parsing issue list: %q", hb.String())
	}
	hb.Reset()
	if exitCode(usageHint{usageError("bad"), "issue"}, &hb) != 2 || hb.String() != "error: bad\nrun 'jira issue -h' for usage\n" {
		t.Errorf("usage hint for a group: %q", hb.String())
	}
	currentCmd = ""
	var b bytes.Buffer
	if exitCode(run(nil), &b) != 2 || b.String() != usage {
		t.Errorf("bare jira: %q", b.String())
	}
}

// runErrors runs args and returns the exit code and stderr as main would.
func runErrors(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var b bytes.Buffer
	old := stderr
	stderr = &b
	defer func() { stderr = old }()
	_, _, err := runCLI(t, nil, args...)
	return exitCode(err, stderr), b.String()
}

// runStreams runs args and returns the exit code, stdout and stderr.
func runStreams(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var b bytes.Buffer
	old := stderr
	stderr = &b
	defer func() { stderr = old }()
	out, _, err := runCLI(t, nil, args...)
	code := exitCode(err, stderr)
	return code, out, b.String()
}

// runErrors' sibling for help: requested help is stdout with exit 0 and an
// empty stderr; help after a usage error is stderr with exit 2 and empty stdout.
func runHelp(t *testing.T, args ...string) (int, string) {
	t.Helper()
	code, out, errOut := runStreams(t, args...)
	if (code == 0 && errOut != "") || (code != 0 && out != "") {
		t.Errorf("%v: exit %d, stdout %q, stderr %q: help is on the wrong stream", args, code, out, errOut)
	}
	return code, out + errOut
}

func TestErrorOutputIsShort(t *testing.T) {
	code, out := runErrors(t, "issue", "view")
	if code != 2 || len(out) > 150 || strings.Count(out, "error:") != 1 || !strings.HasSuffix(out, "run 'jira issue view -h' for usage\n") {
		t.Errorf("issue view: code=%d out=%q", code, out)
	}
	code, out = runErrors(t, "issue", "list", "--limt", "5")
	if code != 2 || strings.Count(out, "limt") != 1 || strings.Contains(out, "-jql") || !strings.Contains(out, "run 'jira issue list -h' for flags") {
		t.Errorf("issue list --limt: code=%d out=%q", code, out)
	}
}

func TestHelpFlagListsFlags(t *testing.T) {
	code, out := runHelp(t, "issue", "list", "-h")
	if code != 0 {
		t.Errorf("exit = %d", code)
	}
	if !strings.Contains(out, "--jql") || !strings.Contains(out, "--limit") {
		t.Errorf("-h output = %q", out)
	}
}

func TestMeServerinfoRejectArgs(t *testing.T) {
	for _, cmd := range []string{"me", "serverinfo"} {
		_, calls, err := runCLI(t, nil, cmd, "extra")
		if !errors.As(err, new(usageError)) || len(calls) != 0 {
			t.Errorf("%s extra: err=%v calls=%d", cmd, err, len(calls))
		}
	}
}

func TestIssueAssignUserAndUnassignConflict(t *testing.T) {
	_, calls, err := runCLI(t, nil, "issue", "assign", "ACM-1", "--user", "jdoe", "--unassign", "--apply")
	if !errors.As(err, new(usageError)) {
		t.Fatalf("err = %v, want usageError", err)
	}
	if len(calls) != 0 {
		t.Fatalf("sent %d requests, want none", len(calls))
	}
}

func TestGroupHelpListsSubcommands(t *testing.T) {
	cases := []struct {
		args []string
		code int
		want []string
	}{
		{[]string{"issue", "-h"}, 0, []string{"  issue list ", "  issue attach ", "jira issue <subcommand> -h"}},
		{[]string{"issue", "--help"}, 0, []string{"  issue view "}},
		{[]string{"issue"}, 2, []string{"  issue create "}},
		{[]string{"tempo", "help"}, 0, []string{"  tempo list ", "  tempo delete "}},
		{[]string{"tempo"}, 2, []string{"  tempo log "}},
		{[]string{"project", "-h"}, 0, []string{"  project list "}},
		{[]string{"board", "-h"}, 0, []string{"  board list "}},
		{[]string{"field", "-h"}, 0, []string{"  field list "}},
		{[]string{"sprint"}, 2, []string{"  sprint list "}},
	}
	for _, tc := range cases {
		code, out := runHelp(t, tc.args...)
		if code != tc.code || strings.Contains(out, "error:") {
			t.Errorf("%v: code=%d out=%q", tc.args, code, out)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: output lacks %q: %q", tc.args, w, out)
			}
		}
		if strings.Contains(out, "  me ") || strings.Contains(out, "Environment:") {
			t.Errorf("%v: output has other groups' lines: %q", tc.args, out)
		}
	}
	// A subcommand's own -h still prints its flags.
	if code, out := runHelp(t, "tempo", "log", "-h"); code != 0 || !strings.Contains(out, "--apply") {
		t.Errorf("tempo log -h: code=%d out=%q", code, out)
	}
	if code, out := runErrors(t, "issue", "nope"); code != 2 || !strings.Contains(out, "unknown issue subcommand nope") {
		t.Errorf("issue nope: code=%d out=%q", code, out)
	}
}
