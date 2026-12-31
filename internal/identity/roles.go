package identity

import (
	"slices"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// AdministratorsGroup is the Catalyst group whose members are platform administrators.
// Nobody else is, Catalyst's super admins included (decision 57).
const AdministratorsGroup = "Isotope Administrators"

// The groups Catalyst seeds for the other roles. They mean nothing until a project binds them,
// as the first project of an installation does.
const (
	SeededOwnersGroup  = "Isotope Owners"
	SeededMembersGroup = "Isotope Members"
	SeededViewersGroup = "Isotope Viewers"
)

// Role is what a person is in one project. A higher one can do all a lower one can.
type Role int

// The roles, lowest first.
const (
	RoleNone Role = iota
	RoleViewer
	RoleMember
	RoleOwner
	RoleAdministrator
)

func (r Role) String() string {
	return [...]string{"none", "viewer", "member", "owner", "platform administrator"}[r]
}

// Action is something a caller asks to do.
type Action int

const (
	// View status, metrics, logs and history.
	View Action = iota
	// RunSQL in a database. Who may only read runs only what reads.
	RunSQL
	// CreateDatabase in a project.
	CreateDatabase
	// ManageDatabase is everything that changes a database, its credentials and backups
	// included, or gives access to it.
	ManageDatabase
	// ManageProject changes who has which role in a project.
	ManageProject
	// Administer is everything reserved to platform administrators.
	Administer
)

// Target is what an action is on. Fields that do not apply are left empty.
type Target struct {
	// Project by name, with its group bindings.
	Project string
	Groups  v1alpha1.GroupBindings
	// Database by name, and the id of the person who created it.
	Database, CreatedBy string
}

// Limits narrow what an access token may do. They never add anything.
type Limits struct {
	Project string
	// Database in the project, or empty for all of them.
	Database string
	ReadOnly bool
}

// Principal is an authenticated caller.
type Principal struct {
	Person Person
	// TokenID is set when the caller used an Isotope access token.
	TokenID string
	// Limits of that token, or nil.
	Limits *Limits
	// ReadOnly is set when the sign-in itself allows only reading.
	ReadOnly bool
	// Agent that acts for the person: the name of the access token or the address of the
	// application. Empty when the person acts.
	Agent string
}

// RoleIn is the highest role the person's groups give them in a project.
func (p Principal) RoleIn(groups v1alpha1.GroupBindings) Role {
	in := func(bound []string) bool {
		return slices.ContainsFunc(p.Person.Groups, func(g string) bool { return slices.Contains(bound, g) })
	}
	switch {
	case in([]string{AdministratorsGroup}):
		return RoleAdministrator
	case in(groups.Owners):
		return RoleOwner
	case in(groups.Members):
		return RoleMember
	case in(groups.Viewers):
		return RoleViewer
	}
	return RoleNone
}

// May says whether the caller may do something.
func (p Principal) May(action Action, target Target) bool {
	if p.Person.ID == "" {
		return false
	}
	if p.ReadOnly && action != View && action != RunSQL {
		return false
	}
	if l := p.Limits; l != nil {
		switch {
		case l.ReadOnly && action != View && action != RunSQL,
			action == Administer,
			target.Project != l.Project,
			l.Database != "" && target.Database != l.Database,
			// A database token is for a database that exists.
			l.Database != "" && (action == CreateDatabase || action == ManageProject):
			return false
		}
	}
	role := p.RoleIn(target.Groups)
	switch action {
	case View:
		return role >= RoleViewer
	case RunSQL, CreateDatabase:
		return role >= RoleMember
	case ManageDatabase:
		return role >= RoleOwner || role == RoleMember && target.CreatedBy == p.Person.ID
	case ManageProject:
		return role >= RoleOwner
	case Administer:
		return role == RoleAdministrator
	}
	return false
}
