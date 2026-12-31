// Command stores runs the release tests of object stores, keeps their results and makes the
// published list from them. Run it with make test-stores. Arguments are the names of the stores to
// test, or none for all; -list only makes the list again.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

const (
	storesFile, resultsFile, listFile = "test/stores/stores.yaml", "test/stores/results.json", "docs/object-stores.md"
	// from is how the settings of a store that is not made here begin.
	from = "ISOTOPE_TEST_"
)

type store struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Manifest string `json:"manifest"`
	About    string `json:"about"`
}

// result is what the last run of the tests against a store found.
type result struct {
	Store   string            `json:"store"`
	Version string            `json:"version,omitempty"`
	Tested  string            `json:"tested"`
	Checks  map[string]string `json:"checks"`
	// Failed are all the tests that failed, those that no check names too.
	Failed []string `json:"failed,omitempty"`
}

// checks are what has to pass, and the tests that show it.
//
//nolint:gochecknoglobals // It is a table.
var checks = []struct {
	name  string
	tests []string
}{
	{"Backup", []string{"backups/a_new_database_is_backed_up_without_being_asked"}},
	{"Point-in-time restore", []string{"restores/to_a_time_after_the_last_change_of_a_quiet_database,_on_less_compute", "restores/copies/at-a-time"}},
	{"Expiry", []string{"backups/a_named_backup_outlasts_the_retention_period", "backups/and_goes_after_it_is_deleted"}},
}

func main() {
	list := flag.Bool("list", false, "only make the list from the results that there are")
	flag.Parse()
	if err := run(*list, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(list bool, only []string) error {
	var stores []store
	text, err := os.ReadFile(storesFile)
	if err == nil {
		err = yaml.UnmarshalStrict(text, &stores)
	}
	if err != nil {
		return err
	}
	var results []result
	if text, err := os.ReadFile(resultsFile); err == nil {
		if err := json.Unmarshal(text, &results); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range only {
		if !slices.ContainsFunc(stores, func(s store) bool { return s.Name == name }) {
			return fmt.Errorf("%s has no store %q", storesFile, name)
		}
	}
	var failed []string
	for _, s := range stores {
		if list || len(only) > 0 && !slices.Contains(only, s.Name) {
			continue
		}
		if s.Manifest == "" && os.Getenv(from+"BUCKET") == "" {
			fmt.Printf("%s: not tested, because the environment has no %sBUCKET\n", s.Name, from) //nolint:forbidigo // It is for who runs this.
			continue
		}
		r, err := test(s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		results = append(slices.DeleteFunc(results, func(r result) bool { return r.Store == s.Name }), r)
		if !r.passed() {
			failed = append(failed, s.Name)
		}
		// After each, because the next may take the cluster down with it.
		text, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(resultsFile, append(text, '\n'), 0o600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(listFile, []byte(page(stores, results)), 0o600); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("these did not pass: %s", strings.Join(failed, ", "))
	}
	return nil
}

func (r result) passed() bool {
	for _, check := range checks {
		if r.Checks[check.name] != "pass" {
			return false
		}
	}
	return len(r.Failed) == 0
}

// test runs the end-to-end tests of backups and restores against one store, on a cluster of its own.
func test(s store) (result, error) {
	command := exec.Command("hack/e2e.sh", "-run=TestIsotope/parts/(backups|restores)$", "-json")
	command.Env = append(os.Environ(), "E2E_CLUSTER=isotope-stores")
	if s.Manifest != "" {
		command.Env = append(command.Env, "E2E_STORE_MANIFEST="+s.Manifest)
	} else {
		// In a corner of its own, which the tests clear afterwards.
		command.Env = append(command.Env, "E2E_PREFIX=isotope-tests/"+time.Now().UTC().Format("20060102-150405"))
		for _, name := range []string{"BUCKET", "REGION", "ENDPOINT", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY"} {
			command.Env = append(command.Env, "E2E_"+strings.Replace(name, "ENDPOINT", "STORE", 1)+"="+os.Getenv(from+name))
		}
	}
	command.Stderr = os.Stderr
	out, err := command.StdoutPipe()
	if err != nil {
		return result{}, err
	}
	if err := command.Start(); err != nil {
		return result{}, err
	}
	outcomes := read(out, os.Stdout)
	runErr := command.Wait()
	r := result{Store: s.Name, Version: s.Version, Tested: time.Now().UTC().Format(time.DateOnly), Checks: map[string]string{}}
	for _, check := range checks {
		r.Checks[check.name] = "pass"
		for _, name := range check.tests {
			switch outcome := outcomes["TestIsotope/parts/"+name]; outcome {
			case "pass":
			case "":
				r.Checks[check.name] = "did not run"
			default:
				r.Checks[check.name] = outcome
			}
		}
	}
	if len(outcomes) == 0 {
		return result{}, fmt.Errorf("the tests did not start: %w", runErr)
	}
	for name, outcome := range outcomes {
		if outcome == "fail" {
			r.Failed = append(r.Failed, name)
		}
	}
	slices.Sort(r.Failed)
	if runErr != nil && len(r.Failed) == 0 {
		r.Failed = []string{"the run itself: " + runErr.Error()}
	}
	return r, nil
}

// read passes on what "go test -json" says, and returns what became of each test.
func read(in io.Reader, to io.Writer) map[string]string {
	outcomes := map[string]string{}
	lines := bufio.NewReader(in)
	for {
		line, err := lines.ReadString('\n')
		var event struct{ Action, Test, Output string }
		if json.Unmarshal([]byte(line), &event) != nil {
			_, _ = io.WriteString(to, line) // Of the script before the tests.
		} else if event.Action == "output" {
			_, _ = io.WriteString(to, event.Output)
		} else if event.Test != "" && (event.Action == "pass" || event.Action == "fail" || event.Action == "skip") {
			outcomes[event.Test] = event.Action
		}
		if err != nil {
			return outcomes
		}
	}
}

// page is the published list.
func page(stores []store, results []result) string {
	var tested, others strings.Builder
	for _, s := range stores {
		i := slices.IndexFunc(results, func(r result) bool { return r.Store == s.Name && r.Version == s.Version })
		name := strings.TrimSpace(s.Name + " " + s.Version)
		switch {
		case i < 0:
			fmt.Fprintf(&others, "- **%s**: not tested yet.\n", name)
		case !results[i].passed():
			var not []string
			for _, check := range checks {
				if got := results[i].Checks[check.name]; got != "pass" {
					not = append(not, check.name+": "+got)
				}
			}
			if len(not) == 0 {
				not = append(not, "another test of the suite failed")
			}
			fmt.Fprintf(&others, "- **%s**: did not pass on %s (%s).\n", name, results[i].Tested, strings.Join(not, "; "))
		default:
			fmt.Fprintf(&tested, "| %s | %s |\n", name, results[i].Tested)
		}
	}
	out := `# Tested object stores

<!-- Made by "make test-stores" from test/stores/results.json. Do not edit. -->

Isotope keeps backups in an S3-compatible object store that you bring. It is tested with these.
With each, a database was backed up, restored to a point in time, and its old backups expired, on a
real cluster.

`
	if tested.Len() > 0 {
		out += "| Object store | Tested on |\n|---|---|\n" + tested.String()
	} else {
		out += "None yet.\n"
	}
	if others.Len() > 0 {
		out += "\nNot on the list:\n\n" + others.String()
	}
	return out + `
Another store that speaks S3 may work. Isotope tests writing, reading and deleting when you
register it, which does not show that a restore works.
`
}
