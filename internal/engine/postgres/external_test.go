package postgres

import (
	"strings"
	"testing"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

func TestAccessFromOutsideHasToBeOffered(t *testing.T) {
	open := func(db *v1alpha1.Database) {
		db.Spec.Exposure = v1alpha1.Exposure{External: true, AllowedAddresses: []string{"203.0.113.7/32"}}
	}
	closed, opened := database(nil), database(open)
	var without, with postgres
	with.external = External{Domain: "db.example.com", Port: 443, EntryPoint: "websecure"}
	if err := without.checkExposure(closed, opened); err == nil || !strings.Contains(err.Error(), "external.domain") {
		t.Errorf("opened where it is not offered: %v", err)
	}
	for name, err := range map[string]error{
		"a database that stays closed": without.checkExposure(closed, closed),
		"one that was open before":     without.checkExposure(opened, opened),
		"one that is closed":           without.checkExposure(opened, closed),
		"where it is offered":          with.checkExposure(nil, opened),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSettingsOfAccessFromOutside(t *testing.T) {
	for _, bad := range []External{{Domain: "*.db.example.com", Port: 443, EntryPoint: "websecure"}, {Domain: "db.example.com", EntryPoint: "websecure"}, {Domain: "db.example.com", Port: 443}} {
		if bad.Check() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
	for _, good := range []External{{}, {Port: 443, EntryPoint: "websecure"}, {Domain: "db.example.com", Port: 5432, EntryPoint: "postgres"}} {
		if err := good.Check(); err != nil {
			t.Error(err)
		}
	}
}

func TestDatabasesNeverShareAName(t *testing.T) {
	e := External{Domain: "db.example.com"}
	one, other := database(nil), database(nil)
	one.Name, one.Namespace = "a-b", "iso-c"
	other.Name, other.Namespace = "a", "iso-b-c"
	if got := e.host(one); got != "a-b.c.db.example.com" || got == e.host(other) {
		t.Errorf("%s and %s", got, e.host(other))
	}
}

func TestAPersonConnectsFromOutsideOnlyWhileItIsOn(t *testing.T) {
	db := database(nil)
	db.Status.Endpoints = &v1alpha1.Endpoints{External: "orders.shop.db.example.com:443"}
	if c := (postgres{}).Connection(db, "role", "word"); c.ExternalURI != "" {
		t.Errorf("a connection from outside to a closed database: %s", c.ExternalHost)
	}
	db.Spec.Exposure.External = true
	c := (postgres{}).Connection(db, "role", "word")
	if !strings.HasPrefix(c.ExternalURI, "postgresql://role:word@orders.shop.db.example.com:443/") || !strings.HasSuffix(c.ExternalURI, "?sslmode=require") || !strings.Contains(c.URI, "-pooled.") {
		t.Errorf("%+v", c)
	}
}
