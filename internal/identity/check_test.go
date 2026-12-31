package identity_test

import (
	"strings"
	"testing"

	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/identity/catalysttest"
)

func TestCheck(t *testing.T) {
	c := catalysttest.New(t)
	check := func(key string) error {
		client, err := identity.NewCatalyst(identity.CatalystConfig{URL: c.URL, Resource: catalysttest.Resource, ConsoleClientID: catalysttest.ConsoleClientID, DirectoryKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return client.Check(t.Context())
	}
	refused := func(err error, want, key string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), key) {
			t.Errorf("got %v, want %q and not the key", err, want)
		}
	}
	if err := check(catalysttest.DirectoryKey); err != nil {
		t.Error(err)
	}
	refused(check("sk_live_unknown"), "does not accept the directory key", "sk_live_unknown")
	c.Set(func(c *catalysttest.Catalyst) {
		c.Credentials["sk_live_other"] = catalysttest.Credential{TokenType: "service_key"}
		c.Version = "2"
	})
	refused(check(catalysttest.DirectoryKey), `at version "2", and Isotope needs version 1`, catalysttest.DirectoryKey)
	c.Set(func(c *catalysttest.Catalyst) { c.Version = "1" })
	refused(check("sk_live_other"), "may not read the directory", "sk_live_other")
	c.Set(func(c *catalysttest.Catalyst) { c.Down = true })
	refused(check(catalysttest.DirectoryKey), "502", catalysttest.DirectoryKey)
}
