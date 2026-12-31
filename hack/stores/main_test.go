package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestOnlyWhatPassedIsOnTheList(t *testing.T) {
	outcomes := read(strings.NewReader(`making a cluster
{"Action":"output","Test":"TestIsotope/parts/backups","Output":"hello\n"}
{"Action":"pass","Test":"TestIsotope/parts/backups/a"}
{"Action":"fail","Test":"TestIsotope/parts/backups/b"}`), io.Discard)
	if len(outcomes) != 2 || outcomes["TestIsotope/parts/backups/a"] != "pass" || outcomes["TestIsotope/parts/backups/b"] != "fail" {
		t.Errorf("read %v", outcomes)
	}
	all := map[string]string{"Backup": "pass", "Point-in-time restore": "pass", "Expiry": "pass"}
	text := page([]store{{Name: "Good", Version: "2"}, {Name: "Older", Version: "3"}, {Name: "Bad"}, {Name: "New"}, {Name: "Lax"}}, []result{
		{Store: "Good", Version: "2", Tested: "2026-12-31", Checks: all},
		{Store: "Older", Version: "2", Checks: all},
		{Store: "Lax", Tested: "2026-12-30", Checks: all, Failed: []string{"TestIsotope/parts/backups/wrong"}},
		{Store: "Bad", Tested: "2026-12-30", Checks: map[string]string{"Backup": "pass", "Point-in-time restore": "fail"}},
	})
	for _, want := range []string{"| Good 2 | 2026-12-31 |", "**Older 3**: not tested yet", "**Bad**: did not pass on 2026-12-30 (Point-in-time restore: fail; Expiry: ).", "**New**: not tested yet", "**Lax**: did not pass on 2026-12-30 (another test of the suite failed)"} {
		if !strings.Contains(text, want) {
			t.Errorf("there is no %q in\n%s", want, text)
		}
	}
}

// The list says what the results do, and each store that is made here is made in the version named.
func TestTheListIsUpToDate(t *testing.T) {
	t.Chdir("../..")
	var stores []store
	var results []result
	for name, to := range map[string]any{storesFile: &stores, resultsFile: &results} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, ".json") {
			err = json.Unmarshal(text, to)
		} else {
			err = yaml.UnmarshalStrict(text, to)
		}
		if err != nil {
			t.Fatal(name, err)
		}
	}
	text, err := os.ReadFile(listFile)
	if err != nil || string(text) != page(stores, results) {
		t.Errorf("%s is not what the results say; run go run ./hack/stores -list (%v)", listFile, err)
	}
	for _, s := range stores {
		if s.Manifest == "" {
			continue
		}
		if text, err := os.ReadFile(s.Manifest); err != nil || !strings.Contains(string(text), ":"+s.Version+"\n") {
			t.Errorf("%s is not version %s of %s (%v)", s.Manifest, s.Version, s.Name, err)
		}
	}
}
