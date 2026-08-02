package main_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/moeghifar/darkhold"

// The binary's own packages: the module root (main.go) and the climd builders.
// These are the only ones allowed to read the environment or end the process.
var binaryOnly = map[string]bool{
	"":    true,
	"cmd": true,
}

// processOwningExempt additionally excuses test-only helpers. pgtest reads a DSN
// from the environment because that is how a test is configured; it is never
// linked into a host binary, and internal/ makes that unimportable from outside.
var processOwningExempt = map[string]bool{
	"internal/pgtest": true,
}

// forbiddenCalls are process-owning operations. A library that calls them takes
// a decision away from the host that imports it.
var forbiddenCalls = map[string]string{
	"os.Getenv":    "read configuration from the environment",
	"os.LookupEnv": "read configuration from the environment",
	"os.Exit":      "end the process",
	"log.Fatal":    "end the process",
	"log.Fatalf":   "end the process",
	"log.Fatalln":  "end the process",
	"log.Panic":    "end the process",
}

// TestLibraryPackagesDoNotOwnTheProcess is the guard on consumption mode 2.
//
// It is trivially true today and quietly false in three months. That is exactly
// why it is a test and not a convention.
func TestLibraryPackagesDoNotOwnTheProcess(t *testing.T) {
	forEachGoFile(t, func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet) {
		if binaryOnly[pkgDir] || processOwningExempt[pkgDir] {
			return
		}

		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}

			name := ident.Name + "." + sel.Sel.Name
			if reason, bad := forbiddenCalls[name]; bad {
				t.Errorf("%s: %s calls %s — only cmd/ may %s",
					fset.Position(call.Pos()), pkgDir, name, reason)
			}
			return true
		})
	})
}

// TestNoPackageLevelInit guards against import order becoming load-bearing.
//
// The migration registry is the one place that would want an init(); it uses a
// memoised accessor instead, so this rule has no exceptions.
func TestNoPackageLevelInit(t *testing.T) {
	forEachGoFile(t, func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != "init" {
				continue
			}
			t.Errorf("%s: %s declares init() — package init makes import order load-bearing",
				fset.Position(fn.Pos()), pkgDir)
		}
	})
}

// supersededImports are packages this codebase has deliberately replaced. Left
// unguarded they creep back in through editor auto-import, one file at a time.
var supersededImports = map[string]string{
	"encoding/json": "use github.com/goccy/go-json — two encoders means two " +
		"normalizations, and schema registration depends on one canonical form",
	"github.com/google/uuid": "use github.com/flexstack/uuid",
}

func TestSupersededPackagesStayOut(t *testing.T) {
	forEachGoFile(t, func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet) {
		for _, imp := range file.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import literal %s", path, imp.Path.Value)
			}
			if reason, superseded := supersededImports[p]; superseded {
				t.Errorf("%s: imports %q — %s", fset.Position(imp.Pos()), p, reason)
			}
		}
	})
}

// TestImportGraph enforces the layer boundaries from AGENTS.md.
func TestImportGraph(t *testing.T) {
	rules := []struct {
		// pkg matches when the package directory has this prefix.
		pkg string
		// forbidden are module-internal import path suffixes it may not use.
		forbidden []string
		why       string
	}{
		{
			pkg:       "module/content/entity",
			forbidden: []string{"infra", "config", "lib", "migrations", "module/", "pkg"},
			why:       "entity is the innermost ring and imports nothing inward",
		},
		{
			pkg:       "lib",
			forbidden: []string{"infra", "config", "migrations", "module/", "pkg"},
			why:       "lib is the foundation and may not import an app package",
		},
		{
			pkg:       "config",
			forbidden: []string{"infra", "lib", "migrations", "module/", "pkg"},
			why:       "config is imported by every layer and must stay dependency-free",
		},
		{
			pkg:       "module/content/service",
			forbidden: []string{"infra", "config"},
			why:       "only repository may touch infra; no layer reads config",
		},
		{
			pkg:       "module/content/usecase",
			forbidden: []string{"infra", "config"},
			why:       "only repository may touch infra; no layer reads config",
		},
		{
			pkg:       "module/content/presenter",
			forbidden: []string{"infra", "config"},
			why:       "only repository may touch infra; no layer reads config",
		},
		{
			pkg:       "infra",
			forbidden: []string{"config", "module/", "migrations", "pkg"},
			why:       "infra sits below the module layers and below config",
		},
	}

	forEachGoFile(t, func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet) {
		for _, rule := range rules {
			if !strings.HasPrefix(pkgDir, rule.pkg) {
				continue
			}

			for _, imp := range file.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatalf("%s: bad import literal %s", path, imp.Path.Value)
				}
				if !strings.HasPrefix(p, modulePath) {
					continue
				}

				rel := strings.TrimPrefix(strings.TrimPrefix(p, modulePath), "/")
				// Importing your own subpackages is fine; importing a sibling
				// layer named in forbidden is not.
				if strings.HasPrefix(rel, rule.pkg) {
					continue
				}

				for _, f := range rule.forbidden {
					if strings.HasPrefix(rel, f) {
						t.Errorf("%s: %s imports %q — %s",
							fset.Position(imp.Pos()), pkgDir, p, rule.why)
					}
				}
			}
		}
	})
}

// TestOnlyRepositoryImportsInfra is the single most load-bearing boundary: it is
// what keeps a raw database handle out of the service and usecase layers.
func TestOnlyRepositoryImportsInfra(t *testing.T) {
	forEachGoFile(t, func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet) {
		switch {
		case binaryOnly[pkgDir], pkgDir == "infra":
			return
		case strings.Contains(pkgDir, "/repository"):
			return
		}

		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == modulePath+"/infra" {
				t.Errorf("%s: %s imports infra — only repository packages may",
					fset.Position(imp.Pos()), pkgDir)
			}
		}
	})
}

// forEachGoFile parses every non-test Go file in the module and reports its
// package directory relative to the module root.
func forEachGoFile(t *testing.T, fn func(t *testing.T, pkgDir, path string, file *ast.File, fset *token.FileSet)) {
	t.Helper()

	fset := token.NewFileSet()

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "example" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		// Bodies are needed, not just imports: the forbidden-call and init()
		// checks inspect statements.
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		pkgDir := filepath.ToSlash(filepath.Dir(path))
		if pkgDir == "." {
			pkgDir = ""
		}
		fn(t, pkgDir, path, file, fset)
		return nil
	})
	if err != nil {
		t.Fatalf("walking module: %v", err)
	}
}
