// Command licencecheck fails when a dependency's licence is not one Isotope may
// ship. It holds a list of what is accepted, not of what is refused, so AGPL,
// SSPL, BUSL and the like fail, and so does a licence nobody has looked at.
//
//	go run ./hack/licencecheck -npm console/package-lock.json
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/licensecheck"
)

// accepted licences, by SPDX id. All allow use in a product offered as a service.
var accepted = []string{
	"0BSD", "Apache-2.0", "BlueOak-1.0.0", "BSD-2-Clause", "BSD-3-Clause", "CC-BY-4.0", "CC0-1.0",
	"ISC", "MIT", "MIT-0", "MPL-2.0", "OFL-1.1", "PostgreSQL", "Python-2.0", "Unlicense", "Zlib",
}

// minCoverage is how much of a licence file must be recognised licence text, in
// percent. Below it, terms may have been added that the scan does not know.
const minCoverage = 75

type finding struct{ name, licence string }

func main() {
	npm := flag.String("npm", "", "package-lock.json to check as well as the Go modules")
	flag.Parse()

	findings, checked, err := checkGo(".")
	if err == nil && *npm != "" {
		var more []finding
		var n int
		more, n, err = checkNPM(*npm)
		findings, checked = append(findings, more...), checked+n
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "licencecheck:", err)
		os.Exit(2)
	}
	for _, f := range findings {
		fmt.Printf("REFUSED %s: %s\n", f.name, f.licence)
	}
	if len(findings) > 0 {
		fmt.Printf("%d of %d dependencies refused. Accepted licences: %s.\n", len(findings), checked, strings.Join(accepted, ", "))
		os.Exit(1)
	}
	fmt.Printf("%d dependencies, all under accepted licences.\n", checked)
}

// checkGo checks every module that a package, test or tool of this module builds from.
func checkGo(dir string) ([]finding, int, error) {
	command := exec.Command("go", "list", "-deps", "-test", "-json=Module", "./...", "tool")
	command.Dir = dir
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		return nil, 0, fmt.Errorf("go list: %w\n%s", err, stderr.String())
	}

	modules := map[string]string{}
	for decoder := json.NewDecoder(bytes.NewReader(out)); ; {
		var pkg struct {
			Module *struct {
				Path, Version, Dir string
				Main               bool
			}
		}
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, 0, err
		}
		if pkg.Module != nil && !pkg.Module.Main {
			modules[pkg.Module.Path+"@"+pkg.Module.Version] = pkg.Module.Dir
		}
	}
	var findings []finding
	for name, dir := range modules {
		if problem := checkDir(dir); problem != "" {
			findings = append(findings, finding{name, problem})
		}
	}
	slices.SortFunc(findings, func(a, b finding) int { return strings.Compare(a.name, b.name) })
	return findings, len(modules), nil
}

var licenceFile = regexp.MustCompile(`(?i)^(un)?(licen[cs]e|copying)([.\-_].*)?$`)

// checkDir says what is wrong with the licence files at the top of a module, or "".
func checkDir(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "cannot be read: " + err.Error()
	}
	found := false
	for _, entry := range entries {
		if entry.IsDir() || !licenceFile.MatchString(entry.Name()) || filepath.Ext(entry.Name()) == ".go" {
			continue
		}
		text, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return "cannot be read: " + err.Error()
		}
		found = true
		if problem := checkText(text); problem != "" {
			return entry.Name() + " is " + problem
		}
	}
	if !found {
		return "no licence file"
	}
	return ""
}

func checkText(text []byte) string {
	coverage := licensecheck.Scan(text)
	for _, match := range coverage.Match {
		if !slices.Contains(accepted, match.ID) {
			return match.ID
		}
	}
	if len(coverage.Match) == 0 || coverage.Percent < minCoverage {
		return fmt.Sprintf("not recognised (%.0f%% known licence text)", coverage.Percent)
	}
	return ""
}

// checkNPM checks the licence each package in the lock file declares.
func checkNPM(path string) ([]finding, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	var lock struct {
		Packages map[string]struct {
			Version string
			License string
			Link    bool
		}
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, err)
	}
	if len(lock.Packages) == 0 {
		return nil, 0, fmt.Errorf("%s: no packages; a version 2 or 3 lock file is needed", path)
	}
	var findings []finding
	checked := 0
	for name, pkg := range lock.Packages {
		if name == "" || pkg.Link {
			continue
		}
		checked++
		if pkg.License == "" {
			findings = append(findings, finding{"npm " + name + "@" + pkg.Version, "declares no licence"})
		} else if !acceptedExpression(pkg.License) {
			findings = append(findings, finding{"npm " + name + "@" + pkg.Version, pkg.License})
		}
	}
	slices.SortFunc(findings, func(a, b finding) int { return strings.Compare(a.name, b.name) })
	return findings, checked, nil
}

// acceptedExpression reads an SPDX expression: one side of an OR is enough, and
// every part of an AND is needed. Mixed nesting is read strictly, as all AND.
func acceptedExpression(expression string) bool {
	parts := strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(expression))
	either := !slices.Contains(parts, "AND") && slices.Contains(parts, "OR")
	seen := false
	for _, part := range parts {
		if part == "AND" || part == "OR" {
			continue
		}
		seen = true
		if ok := slices.Contains(accepted, part); ok == either {
			return either
		}
	}
	return seen && !either
}
