// Package internal_test checks the dependencies described in ARCHITECTURE.md.
package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// features lists the packages with HaaS's rules, and the features that each may
// use. They must not know HTTP, SQL, Docker or the configuration.
var features = map[string][]string{
	"environment": nil,
	"execution":   {"environment"},
	"file":        {"environment"},
	"job":         {"environment"},
	"snapshot":    {"environment"},
	"skill":       {"environment", "file"},
	"lifecycle":   {"environment", "skill", "snapshot"},
}

func TestFeatureDependencies(t *testing.T) {
	for feature, uses := range features {
		eachImport(t, feature, func(file, imported string) {
			internal, isInternal := strings.CutPrefix(imported, "haas/internal/")
			switch {
			case isInternal && (slices.Contains(uses, internal) || strings.HasPrefix(internal, "platform/") && internal != "platform/config"):
			case !isInternal && !strings.Contains(imported, ".") && !strings.HasPrefix(imported, "haas/") &&
				!strings.HasPrefix(imported, "net/http") && !strings.HasPrefix(imported, "database/"):
			default:
				t.Errorf("%s: feature %q must not import %s; declare an interface that an adapter implements", file, feature, imported)
			}
		})
	}
}

// Adapters are independent of each other. Only app knows which ones are in use.
func TestAdapterDependencies(t *testing.T) {
	for _, adapter := range subdirectories(t, "adapters") {
		eachImport(t, "adapters/"+adapter, func(file, imported string) {
			other, isAdapter := strings.CutPrefix(imported, "haas/internal/adapters/")
			if isAdapter && other != adapter && !strings.HasPrefix(other, adapter+"/") || imported == "haas/internal/app" {
				t.Errorf("%s: adapter %q must not import %s", file, adapter, imported)
			}
		})
	}
}

// The helper is copied into every container that needs it, so it must be small
// and free of server code.
func TestContainerHelperDependencies(t *testing.T) {
	for _, dir := range []string{"../cmd/haas-job", "adapters/docker/jobproto"} {
		eachImport(t, dir, func(file, imported string) {
			if strings.HasPrefix(imported, "haas/") && imported != "haas/internal/adapters/docker/jobproto" {
				t.Errorf("%s: the container helper must not import %s", file, imported)
			}
		})
	}
}

// A new package must be given a place, or the other tests would not cover it.
func TestEveryPackageHasAPlace(t *testing.T) {
	for _, dir := range subdirectories(t, ".") {
		if _, isFeature := features[dir]; !isFeature && !slices.Contains([]string{"adapters", "app", "platform", "testkit"}, dir) {
			t.Errorf("internal/%s: add it to features, or move it to adapters or platform", dir)
		}
	}
}

func subdirectories(t *testing.T, dir string) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// eachImport calls check for every import in dir and below, except in tests.
func eachImport(t *testing.T, dir string, check func(file, imported string)) {
	t.Helper()
	files := 0
	err := filepath.WalkDir(dir, func(file string, _ fs.DirEntry, err error) error {
		if err != nil || path.Ext(file) != ".go" || strings.HasSuffix(file, "_test.go") {
			return err
		}
		files++
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			check(file, imported)
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatalf("%s: read %d files: %v", dir, files, err)
	}
}
