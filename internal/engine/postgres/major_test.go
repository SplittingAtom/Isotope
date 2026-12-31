package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/pgtest"
)

func TestVerdict(t *testing.T) {
	line := func(text string) string { return `{"level":"info","logger":"pg_upgrade","msg":"` + text + `"}` + "\n" }
	noise := `not JSON` + "\n" + `{"logger":"initdb","msg":"something fatal"}` + "\n" + line("Checking cluster versions                                     ok")
	for want, log := range map[string]string{
		"": noise,
		"Checking database connection settings: All non-template0 databases must allow connections.": noise + line("Checking database connection settings      fatal") + line("") + line("All non-template0 databases must allow connections.") + line("Failure, exiting"),
		"Checking for data types: Your installation contains reg* columns.":                          noise + line("Checking for data types    fatal") + line("Your installation contains reg* columns. A list of the problem columns is in the file:") + line("/var/lib/secret.txt"),
		"Restoring database schemas failed. Consult the last few lines.":                             noise + line("Restoring database schemas  *failure*") + line("Consult the last few lines."),
	} {
		if got := verdict(log); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := verdict(line("x  fatal") + line(strings.Repeat("long ", 500))); len(got) > 510 {
		t.Errorf("%d characters", len(got))
	}
}

func TestObstacles(t *testing.T) {
	catalog := &v1alpha1.PostgresCatalog{Spec: v1alpha1.PostgresCatalogSpec{Versions: []v1alpha1.PostgresVersion{
		{Major: "18", Version: "18.7", Image: "example.com/postgres:18.7", Extensions: []v1alpha1.CatalogExtension{{Name: "vector"}, {Name: "timescaledb"}}},
		{Major: "19", Version: "19.0", Image: "example.com/postgres:19.0", Extensions: []v1alpha1.CatalogExtension{{Name: "vector"}}},
	}}}
	for name, test := range map[string]struct {
		to     string
		change func(*v1alpha1.Database)
		want   []string
	}{
		"nothing":                  {"19", func(*v1alpha1.Database) {}, nil},
		"an extension that it has": {"19", func(db *v1alpha1.Database) { db.Spec.Flavor = v1alpha1.FlavorVector }, nil},
		"the same version":         {"18", func(*v1alpha1.Database) {}, []string{"goes to a later version"}},
		"not published":            {"20", func(*v1alpha1.Database) {}, []string{"Postgres 20 is not published"}},
		"stopped":                  {"19", func(db *v1alpha1.Database) { db.Spec.State = v1alpha1.StateStopped }, []string{"start it first"}},
		"all at once": {"19", func(db *v1alpha1.Database) {
			db.Status.Phase, db.Status.StorageUsedPercent, db.Spec.Postgres.Extensions = v1alpha1.PhaseFailed, 95, []string{"timescaledb"}
		}, []string{"not running as it should", "95% full", `"timescaledb" has no image for Postgres 19`}},
	} {
		db := &v1alpha1.Database{Spec: v1alpha1.DatabaseSpec{State: v1alpha1.StateRunning, Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
		db.Name, db.Status.Phase, db.Status.Version = "notes", v1alpha1.PhaseReady, "18.7"
		test.change(db)
		got := obstacles(catalog, db, test.to)
		if len(got) != len(test.want) {
			t.Errorf("%s: got %q", name, got)
			continue
		}
		for i, want := range test.want {
			if !strings.Contains(got[i], want) {
				t.Errorf("%s: got %q, want %q", name, got[i], want)
			}
		}
	}
}

func TestInsideBeforeAndAfterAnUpgrade(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	do := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			if _, err := conn.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	// These two types are carried over.
	do("CREATE TABLE fine (a regclass, b regtype, c regrole)", "INSERT INTO fine VALUES (NULL, NULL, NULL)", `CREATE SCHEMA "Mixed"`, `CREATE TABLE "Mixed"."Case" (n int)`)
	if found, err := obstaclesInside(ctx, conn); err != nil || len(found) > 0 {
		t.Errorf("got %q, %v", found, err)
	}
	do(`CREATE TABLE "Mixed".bad (a regproc, b regnamespace)`)
	found, err := obstaclesInside(ctx, conn)
	if err != nil || len(found) != 1 || !strings.Contains(found[0], "Mixed.bad.a (regproc), Mixed.bad.b (regnamespace)") {
		t.Errorf("got %q, %v", found, err)
	}

	if left, err := analyze(ctx, conn, time.Minute); err != nil || left != 0 {
		t.Errorf("%d left, %v", left, err)
	}
	var without int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_stat_user_tables WHERE last_analyze IS NULL").Scan(&without); err != nil || without != 0 {
		t.Errorf("%d without statistics, %v", without, err)
	}
}
