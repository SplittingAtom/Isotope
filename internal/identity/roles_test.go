package identity_test

import (
	"testing"

	"github.com/splittingatom/isotope/api/v1alpha1"
	. "github.com/splittingatom/isotope/internal/identity"
)

var bindings = v1alpha1.GroupBindings{Owners: []string{"Isotope Owners"}, Members: []string{"Isotope Members"}, Viewers: []string{"Isotope Viewers"}}

func TestTheHighestRoleCounts(t *testing.T) {
	for _, test := range []struct {
		groups []string
		want   Role
	}{
		{nil, RoleNone},
		{[]string{"Analysts"}, RoleNone},
		{[]string{"Isotope Viewers"}, RoleViewer},
		{[]string{"Isotope Viewers", "Isotope Owners"}, RoleOwner},
		{[]string{"Isotope Members", "Isotope Administrators"}, RoleAdministrator},
		{[]string{"isotope administrators"}, RoleNone},
	} {
		if got := (Principal{Person: Person{ID: "1", Groups: test.groups}}).RoleIn(bindings); got != test.want {
			t.Errorf("%v: %v, want %v", test.groups, got, test.want)
		}
	}
}

func TestWhatEachRoleMayDo(t *testing.T) {
	actions := []Action{View, RunSQL, CreateDatabase, ManageDatabase, ManageProject, Administer}
	mine := Target{Project: "apps", Groups: bindings, Database: "notes", CreatedBy: "me"}
	theirs := mine
	theirs.CreatedBy = "somebody"
	limited := func(l Limits) *Limits { return &l }
	for _, test := range []struct {
		name     string
		group    string
		limits   *Limits
		readOnly bool
		target   Target
		want     []bool
	}{
		{"nobody", "Analysts", nil, false, mine, []bool{false, false, false, false, false, false}},
		{"viewer, even of a database they made", "Isotope Viewers", nil, false, mine, []bool{true, false, false, false, false, false}},
		{"member, own database", "Isotope Members", nil, false, mine, []bool{true, true, true, true, false, false}},
		{"member, another's database", "Isotope Members", nil, false, theirs, []bool{true, true, true, false, false, false}},
		{"owner", "Isotope Owners", nil, false, theirs, []bool{true, true, true, true, true, false}},
		{"administrator", "Isotope Administrators", nil, false, theirs, []bool{true, true, true, true, true, true}},
		{"read-only sign-in", "Isotope Administrators", nil, true, mine, []bool{true, true, false, false, false, false}},
		{"token for the project", "Isotope Administrators", limited(Limits{Project: "apps"}), false, theirs, []bool{true, true, true, true, true, false}},
		{"token for the database", "Isotope Owners", limited(Limits{Project: "apps", Database: "notes"}), false, theirs, []bool{true, true, false, true, false, false}},
		{"token for another database", "Isotope Owners", limited(Limits{Project: "apps", Database: "shop"}), false, mine, []bool{false, false, false, false, false, false}},
		{"token for another project", "Isotope Owners", limited(Limits{Project: "bank"}), false, mine, []bool{false, false, false, false, false, false}},
		{"same database name, another project", "Isotope Owners", limited(Limits{Project: "bank", Database: "notes"}), false, mine, []bool{false, false, false, false, false, false}},
		{"read-only token", "Isotope Owners", limited(Limits{Project: "apps", ReadOnly: true}), false, mine, []bool{true, true, false, false, false, false}},
		{"a token adds nothing to a viewer", "Isotope Viewers", limited(Limits{Project: "apps"}), false, mine, []bool{true, false, false, false, false, false}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := Principal{Person: Person{ID: "me", Groups: []string{test.group}}, Limits: test.limits, ReadOnly: test.readOnly}
			for i, action := range actions {
				if got := p.May(action, test.target); got != test.want[i] {
					t.Errorf("action %d: %v, want %v", action, got, test.want[i])
				}
			}
		})
	}
	if (Principal{}).May(View, mine) {
		t.Error("an empty principal may view")
	}
	if (Principal{Person: Person{Groups: []string{AdministratorsGroup}}}).May(Administer, Target{}) {
		t.Error("a principal without a person may administer")
	}
}
