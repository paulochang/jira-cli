package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// version is set at build time by scripts/package-macos.sh
// (-ldflags "-X main.version=0.1.0"). Other builds fall back to the module
// version the Go toolchain stamps from VCS, else "dev".
var version string

// buildInfo is debug.ReadBuildInfo; tests replace it.
var buildInfo = debug.ReadBuildInfo

// versionInfo returns the CLI version, the VCS commit (short hash, "-dirty"
// for a modified tree; empty if unknown) and the Go version it was built with.
func versionInfo() (ver, commit, goVer string) {
	ver, goVer = version, runtime.Version()
	bi, ok := buildInfo()
	if !ok {
		if ver == "" {
			ver = "dev"
		}
		return ver, "", goVer
	}
	if ver == "" {
		ver = bi.Main.Version
		if ver == "" || ver == "(devel)" {
			ver = "dev"
		}
	}
	var dirty bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value
			if len(commit) > 7 {
				commit = commit[:7]
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if commit != "" && dirty {
		commit += "-dirty"
	}
	return ver, commit, goVer
}

func cmdVersion(args []string) error {
	fs, c := newFlags("version")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("version: unexpected argument " + pos[0])
	}
	ver, commit, goVer := versionInfo()
	if c.json {
		return c.printJSON(map[string]any{"version": ver, "commit": commit, "go": goVer})
	}
	fmt.Println("version: " + ver)
	if commit != "" {
		fmt.Println("commit: " + commit)
	}
	fmt.Println("go: " + goVer)
	return nil
}
