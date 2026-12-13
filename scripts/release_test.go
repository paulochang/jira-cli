package scripts

// Tests for release.sh, run offline in a throwaway git repository with a bare
// "origin" next to it and a fake packaging script, never against this repo.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const changelogDated = "# Changelog\n\n## 0.5.0 (2026-12-12)\n\n- A change.\n\n## 0.4.1 (2026-12-11)\n\n- Older.\n"

// releaseEnv is a temporary repo (on main, equal to origin/main, with release.sh
// committed under scripts/), its bare origin and a fake package script.
type releaseEnv struct {
	t          *testing.T
	repo       string
	origin     string
	pkg        string // the fake package script
	record     string // where the fake writes its arguments, once per call
	originMain string // origin's main before the run
}

func (e *releaseEnv) git(dir string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = e.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *releaseEnv) env(extra ...string) []string {
	home := filepath.Join(filepath.Dir(e.repo), "home")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "VERSION=9.9.9", "TEAM_ID=", "NOTARY_PROFILE="}
	return append(env, extra...)
}

func newReleaseEnv(t *testing.T, changelog string) *releaseEnv {
	t.Helper()
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	root := t.TempDir()
	e := &releaseEnv{t: t, repo: filepath.Join(root, "repo"), origin: filepath.Join(root, "origin.git"),
		pkg: filepath.Join(root, "fake-package.sh"), record: filepath.Join(root, "package-calls")}
	for _, d := range []string{e.repo, e.origin, filepath.Join(root, "home")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("release.sh")
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, body string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(e.repo, "scripts", "release.sh"), string(script), 0o755)
	write(filepath.Join(e.repo, "VERSION"), "0.5.0\n", 0o644)
	write(filepath.Join(e.repo, "CHANGELOG.md"), changelog, 0o644)
	write(e.pkg, "#!/usr/bin/env bash\nprintf 'args=%s VERSION=%s\\n' \"$*\" \"${VERSION-unset}\" >>"+e.record+"\n", 0o755)

	e.git(e.origin, "init", "-q", "--bare")
	e.git(e.repo, "init", "-q")
	e.git(e.repo, "symbolic-ref", "HEAD", "refs/heads/main")
	e.git(e.repo, "config", "user.name", "Test")
	e.git(e.repo, "config", "user.email", "test@example.com")
	e.git(e.repo, "add", ".")
	e.git(e.repo, "commit", "-q", "-m", "release")
	e.git(e.repo, "remote", "add", "origin", e.origin)
	e.git(e.repo, "push", "-q", "origin", "main")
	e.originMain = e.git(e.origin, "rev-parse", "main")
	return e
}

// release runs the copied release.sh with the fake package script.
func (e *releaseEnv) release(args ...string) (code int, out, errOut string) {
	e.t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(e.repo, "scripts", "release.sh")}, args...)...)
	cmd.Dir = e.repo
	cmd.Env = e.env("PACKAGE_SCRIPT="+e.pkg, "RELEASE_ALLOW_BRANCH=1")
	var so, se strings.Builder
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return code, so.String(), se.String()
}

func (e *releaseEnv) tags(dir string) string { return e.git(dir, "tag", "--list") }

// calls is what the fake package script recorded, "" if it never ran.
func (e *releaseEnv) calls() string {
	b, _ := os.ReadFile(e.record)
	return string(b)
}

// wantNothingDone fails when a tag exists in the repo, the fake ran, or origin changed.
func (e *releaseEnv) wantNothingDone(wantTags string) {
	e.t.Helper()
	if got := e.tags(e.repo); got != wantTags {
		e.t.Errorf("tags in the repo = %q, want %q", got, wantTags)
	}
	if got := e.calls(); got != "" {
		e.t.Errorf("the package script ran: %q", got)
	}
	e.wantNotPushed()
}

func (e *releaseEnv) wantNotPushed() {
	e.t.Helper()
	if got := e.tags(e.origin); got != "" {
		e.t.Errorf("origin has tags %q: release.sh must never push", got)
	}
	if got := e.git(e.origin, "rev-parse", "main"); got != e.originMain {
		e.t.Errorf("origin main moved from %s to %s", e.originMain, got)
	}
}

func TestReleaseDryRun(t *testing.T) {
	e := newReleaseEnv(t, changelogDated)
	code, out, errOut := e.release("--dry-run")
	if code != 0 || !strings.Contains(out, "dry run: nothing tagged or packaged") || !strings.Contains(out, "- A change.") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	e.wantNothingDone("")
}

func TestReleaseRefusesUnreleasedHeading(t *testing.T) {
	e := newReleaseEnv(t, strings.Replace(changelogDated, "(2026-12-12)", "(unreleased)", 1))
	code, _, errOut := e.release()
	if code != 1 || !strings.Contains(errOut, "(unreleased)") || !strings.Contains(errOut, "set the release date") {
		t.Errorf("exit %d, stderr %q; want a refusal naming the unreleased heading", code, errOut)
	}
	e.wantNothingDone("")
}

func TestReleaseRefusesExistingTag(t *testing.T) {
	e := newReleaseEnv(t, changelogDated)
	e.git(e.repo, "tag", "v0.5.0")
	code, _, errOut := e.release()
	if code != 1 || !strings.Contains(errOut, "tag v0.5.0 already exists") {
		t.Errorf("exit %d, stderr %q; want the existing tag refused", code, errOut)
	}
	e.wantNothingDone("v0.5.0")
}

func TestReleaseRefusesBadPackageScriptBeforeTagging(t *testing.T) {
	for name, prepare := range map[string]func(e *releaseEnv){
		"not executable": func(e *releaseEnv) {
			if err := os.Chmod(e.pkg, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"missing": func(e *releaseEnv) {
			if err := os.Remove(e.pkg); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newReleaseEnv(t, changelogDated)
			prepare(e)
			for _, args := range [][]string{nil, {"--dry-run"}} {
				code, _, errOut := e.release(args...)
				if code != 1 || !strings.Contains(errOut, "package script") {
					t.Errorf("release %v: exit %d, stderr %q; want the package script refused", args, code, errOut)
				}
				e.wantNothingDone("")
			}
		})
	}
}

func TestReleaseTagsAndPackagesOnce(t *testing.T) {
	e := newReleaseEnv(t, changelogDated)
	code, out, errOut := e.release()
	if code != 0 || !strings.Contains(out, "==> tagged v0.5.0") || !strings.Contains(out, "git push origin v0.5.0") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := e.tags(e.repo); got != "v0.5.0" {
		t.Errorf("tags = %q, want v0.5.0", got)
	}
	if msg := e.git(e.repo, "tag", "-l", "--format=%(contents)", "v0.5.0"); !strings.Contains(msg, "- A change.") || strings.Contains(msg, "Older") {
		t.Errorf("tag message is not the 0.5.0 changelog section (git strips the heading line as a comment): %q", msg)
	}
	if msg := e.git(e.repo, "tag", "-l", "--format=%(contents)", "v0.5.0"); !strings.HasPrefix(msg, "## 0.5.0 (2026-12-12)\n") {
		t.Errorf("tag message lacks the changelog heading line (git strips it unless the tag is made with --cleanup=verbatim): %q", msg)
	}
	if got, want := e.calls(), "args=0.5.0 VERSION=unset\n"; got != want {
		t.Errorf("package script calls = %q, want %q (one call, version argument, VERSION unset)", got, want)
	}
	e.wantNotPushed()
}
