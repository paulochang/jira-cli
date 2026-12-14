package scripts

// Tests for macos/scripts/postinstall, run against a fake install location in
// a temp dir (the script's $2), never against /Applications. COMMAND_LINE_INSTALL
// is set, so the script never opens the app.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const (
	setupName = "Jira Setup"
	idOld     = "biz.netcentric.jira-cli.setup"
	idNew     = "io.github.paulochang.jira-cli.setup"
	idForeign = "com.example.other.setup"
)

// fakeApp writes dir/<setupName>.app with the bundle id and a marker file naming it.
func fakeApp(t *testing.T, dir, id, marker string) {
	t.Helper()
	contents := filepath.Join(dir, setupName+".app", "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string></dict></plist>
`, id)
	for name, body := range map[string]string{"Info.plist": plist, "marker": marker} {
		if err := os.WriteFile(filepath.Join(contents, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// relocated writes what Installer leaves when it won't replace the app: a
// "<name>.localized" folder with a .localized marker and the app, at time mtime.
func relocated(t *testing.T, apps, folder, id, marker string, mtime time.Time) {
	t.Helper()
	dir := filepath.Join(apps, folder)
	if err := os.MkdirAll(filepath.Join(dir, ".localized"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeApp(t, dir, id, marker)
	if err := os.Chtimes(dir, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func runPostinstall(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", filepath.Join("..", "macos", "scripts", "postinstall"), "jira.pkg", root, "/", "/")
	cmd.Env = append(os.Environ(), "COMMAND_LINE_INSTALL=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("postinstall: %v\n%s", err, out)
	}
}

// entries lists /Applications in the fake root as name -> marker of the app in it ("" if none).
func entries(t *testing.T, apps string) map[string]string {
	t.Helper()
	des, err := os.ReadDir(apps)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, de := range des {
		app := filepath.Join(apps, de.Name())
		if de.Name() != setupName+".app" {
			app = filepath.Join(app, setupName+".app")
		}
		b, _ := os.ReadFile(filepath.Join(app, "Contents", "marker"))
		got[de.Name()] = string(b)
	}
	return got
}

func TestPostinstallMovesRelocatedSetupApp(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs plutil (macOS)")
	}
	base := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, apps string)
		want  map[string]string
	}{
		{"fresh install: nothing to do",
			func(t *testing.T, apps string) { fakeApp(t, apps, idNew, "new") },
			map[string]string{setupName + ".app": "new"}},
		{"old bundle id in place: the relocated app replaces it",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idOld, "old")
				relocated(t, apps, setupName+".localized", idNew, "new", base)
			},
			map[string]string{setupName + ".app": "new"}},
		{"two relocated copies: the newest wins, both folders go",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idOld, "old")
				relocated(t, apps, setupName+".localized", idNew, "earlier", base)
				relocated(t, apps, setupName+"-1.localized", idNew, "latest", base.Add(time.Minute))
			},
			map[string]string{setupName + ".app": "latest"}},
		{"current app in place: a stale relocated copy is deleted, the app kept",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idNew, "current")
				relocated(t, apps, setupName+".localized", idNew, "stale", base)
			},
			map[string]string{setupName + ".app": "current"}},
		{"no app in place: the relocated one moves in",
			func(t *testing.T, apps string) { relocated(t, apps, setupName+".localized", idNew, "new", base) },
			map[string]string{setupName + ".app": "new"}},
		{"another app owns the name: nothing is touched",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idForeign, "foreign")
				relocated(t, apps, setupName+".localized", idNew, "new", base)
			},
			map[string]string{setupName + ".app": "foreign", setupName + ".localized": "new"}},
		{"a relocated folder with other files is kept",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idOld, "old")
				relocated(t, apps, setupName+".localized", idNew, "new", base)
				relocated(t, apps, setupName+"-1.localized", idNew, "older", base.Add(-time.Minute))
				dir := filepath.Join(apps, setupName+"-1.localized")
				if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(dir, base.Add(-time.Minute), base.Add(-time.Minute)); err != nil {
					t.Fatal(err) // writing the file made the folder the newest
				}
			},
			map[string]string{setupName + ".app": "new", setupName + "-1.localized": "older"}},
		{"a relocated folder holding someone else's app is kept",
			func(t *testing.T, apps string) {
				fakeApp(t, apps, idOld, "old")
				relocated(t, apps, setupName+".localized", idNew, "new", base)
				relocated(t, apps, setupName+"-1.localized", idForeign, "foreign", base.Add(time.Minute))
			},
			map[string]string{setupName + ".app": "new", setupName + "-1.localized": "foreign"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			apps := filepath.Join(root, "Applications")
			if err := os.MkdirAll(apps, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, apps)
			runPostinstall(t, root)
			got := entries(t, apps)
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("Applications after postinstall:\n got %v\nwant %v", got, tc.want)
			}
		})
	}
}
