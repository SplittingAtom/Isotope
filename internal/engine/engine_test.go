package engine_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
)

func TestSetFindsTheEngineOfADatabase(t *testing.T) {
	set := engine.NewSet(postgres.New())
	db := &v1alpha1.Database{Spec: v1alpha1.DatabaseSpec{Engine: v1alpha1.EnginePostgres}}
	if e, err := set.For(db); err != nil || e.Name() != v1alpha1.EnginePostgres {
		t.Errorf("got %v, %v", e, err)
	}
	db.Spec.Engine = "valkey"
	if _, err := set.For(db); err == nil || !strings.Contains(err.Error(), "the engines are: postgres") {
		t.Errorf("got %v", err)
	}
}

func TestTheSchemeKnowsWhatTheEngineOwns(t *testing.T) {
	e, scheme := postgres.New(), runtime.NewScheme()
	if err := e.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, object := range e.Owns() {
		if _, _, err := scheme.ObjectKinds(object); err != nil {
			t.Error(err)
		}
	}
}

// Postgres is reachable only through Engine: one package imports CloudNativePG, and only
// binaries, which put the engines together, import that package. The sources are read here,
// not through the go command, so that the test cache notices when one changes.
func TestPostgresIsBehindTheInterface(t *testing.T) {
	const root, module = "../..", "github.com/splittingatom/isotope/"
	files := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(strings.TrimPrefix(filepath.Dir(path), root+"/"))
		if entry.IsDir() && (entry.Name() == "console" || entry.Name() == "bin" || path != root && strings.HasPrefix(entry.Name(), ".")) {
			return fs.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, source, parser.ImportsOnly)
		if err != nil {
			return err
		}
		files++
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if strings.HasPrefix(imported, "github.com/cloudnative-pg/") && pkg != "internal/engine/postgres" {
				t.Errorf("%s imports %s; only internal/engine/postgres may", path, imported)
			}
			if imported == module+"internal/engine/postgres" && !strings.HasPrefix(pkg, "cmd/") {
				t.Errorf("%s imports the Postgres engine; use engine.Engine", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 10 {
		t.Errorf("only %d files were checked", files)
	}
}
