package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpressions(t *testing.T) {
	for expression, want := range map[string]bool{
		"MIT":                                true,
		"AGPL-3.0-only":                      false,
		"SSPL-1.0":                           false,
		"BUSL-1.1":                           false,
		"SEE LICENSE IN LICENSE.md":          false,
		"UNLICENSED":                         false,
		"(MIT OR AGPL-3.0-only)":             true,
		"(AGPL-3.0-only OR SSPL-1.0)":        false,
		"MIT AND AGPL-3.0-only":              false,
		"MIT AND ISC":                        true,
		"(MIT OR AGPL-3.0) AND BSD-3-Clause": false,
		"":                                   false,
	} {
		if got := acceptedExpression(expression); got != want {
			t.Errorf("%q: got %v, want %v", expression, got, want)
		}
	}
}

func TestLicenceFiles(t *testing.T) {
	mit, err := os.ReadFile("testdata/MIT.txt")
	if err != nil {
		t.Fatal(err)
	}
	agpl, err := os.ReadFile("testdata/AGPL-3.0.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, file, text, want string }{
		{"MIT", "LICENSE", string(mit), ""},
		{"British spelling", "LICENCE.md", string(mit), ""},
		{"AGPL", "COPYING", string(agpl), "AGPL"},
		{"added terms", "LICENSE", string(mit) + strings.Repeat("You may not offer this software to others as a hosted service. ", 20), "not recognised"},
		{"made-up terms", "LICENSE", "Ask us first.", "not recognised"},
		{"source code is not a licence", "license.go", "package licence", "no licence file"},
		{"no licence", "README.md", string(mit), "no licence file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, test.file), []byte(test.text), 0o600); err != nil {
				t.Fatal(err)
			}
			got := checkDir(dir)
			if test.want == "" && got != "" || !strings.Contains(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestNPMLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "package-lock.json")
	lock := `{"lockfileVersion": 3, "packages": {
		"": {"name": "console"},
		"node_modules/good": {"version": "1.0.0", "license": "MIT"},
		"node_modules/bad": {"version": "2.0.0", "license": "AGPL-3.0-or-later"},
		"node_modules/silent": {"version": "3.0.0"}}}`
	if err := os.WriteFile(path, []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	findings, checked, err := checkNPM(path)
	if err != nil {
		t.Fatal(err)
	}
	if checked != 3 || len(findings) != 2 {
		t.Fatalf("checked %d, findings %v", checked, findings)
	}
	if findings[0].licence != "AGPL-3.0-or-later" || findings[1].licence != "declares no licence" {
		t.Errorf("findings %v", findings)
	}
}
