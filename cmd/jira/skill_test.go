package main

// Size and content limits of the shipped skill (skill/jira-cli).

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	skillMaxBytes = 10240
	descMaxBytes  = 350
)

func shippedSkillFiles(t *testing.T) map[string]string {
	t.Helper()
	dir := filepath.Join("..", "..", "skill", "jira-cli")
	files := map[string]string{}
	paths, err := filepath.Glob(filepath.Join(dir, "references", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	paths = append(paths, filepath.Join(dir, "SKILL.md"))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files[p] = string(b)
	}
	return files
}

func shippedSkillMain(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "skill", "jira-cli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSkillSize(t *testing.T) {
	if n := len(shippedSkillMain(t)); n > skillMaxBytes {
		t.Errorf("SKILL.md is %d bytes, the limit is %d", n, skillMaxBytes)
	}
}

func TestSkillDescriptionLength(t *testing.T) {
	m := regexp.MustCompile(`(?m)^description: (.*)$`).FindStringSubmatch(shippedSkillMain(t))
	if m == nil {
		t.Fatal("no description in the frontmatter")
	}
	if len(m[1]) > descMaxBytes {
		t.Errorf("description is %d bytes, the limit is %d", len(m[1]), descMaxBytes)
	}
}

// The skill ships to colleagues: nothing about this machine's setup.
func TestSkillHasNoMachineSpecifics(t *testing.T) {
	for path, text := range shippedSkillFiles(t) {
		for _, bad := range []string{"/Users/", "op run", "." + "env", "1Pass" + "word", "OP_" + "ENV"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains %q", path, bad)
			}
		}
	}
}
