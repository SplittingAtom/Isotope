package mcp

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The guides name every tool there is and no other, tell nobody but an installer to run a
// command, and link to what exists.
func TestTheGuides(t *testing.T) {
	paths, err := filepath.Glob("../../docs/guides/*.md")
	if err != nil || len(paths) != 4 {
		t.Fatalf("the guides are %v, %v", paths, err)
	}
	for _, path := range paths {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		if name != "install.md" {
			if found := regexp.MustCompile("(?m)^```|^    \\S|`(kubectl|helm|psql|isoctl) ").FindString(string(text)); found != "" {
				t.Errorf("%s has something to type: %q", name, found)
			}
			if !strings.Contains(strings.ToLower(string(text)), "no approvals") {
				t.Errorf("%s does not say that there are no approvals", name)
			}
		}
		for _, link := range regexp.MustCompile(`\]\(([^)#]+)[^)]*\)`).FindAllStringSubmatch(string(text), -1) {
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), link[1])); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}

	text, err := os.ReadFile("../../docs/guides/agents.md")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(text), "<!-- tools -->")
	list, _, _ = strings.Cut(list, "<!-- end of tools -->")
	var named, there []string
	for _, match := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(list, -1) {
		named = append(named, match[1])
	}
	for _, one := range tools {
		there = append(there, one.name)
	}
	slices.Sort(named)
	slices.Sort(there)
	if !slices.Equal(named, there) {
		t.Errorf("the guide has the tools\n%v\nand there are\n%v", named, there)
	}
}
