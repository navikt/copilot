package runtimecfg

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"slices"
	"testing"
)

const controlCopy = "../../../fleet-control/internal/runtimecfg/config.go"

// decls maps each top-level declaration to its printed source, comments
// dropped: the key is the declared name (first name of a const/var group).
func decls(t *testing.T, src []byte) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "config.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		var name string
		switch d := d.(type) {
		case *ast.FuncDecl:
			name = d.Name.Name
		case *ast.GenDecl:
			switch s := d.Specs[0].(type) {
			case *ast.TypeSpec:
				name = s.Name.Name
			case *ast.ValueSpec:
				name = s.Names[0].Name
			default:
				continue // imports
			}
		}
		var b bytes.Buffer
		if err := printer.Fprint(&b, fset, d); err != nil {
			t.Fatal(err)
		}
		out[name] = b.String()
	}
	return out
}

// diverged lists declarations of the worker copy that are missing from or differ in fleet-control's.
// fleet-control may hold more (model policy); the worker's copy may not hold anything different.
func diverged(t *testing.T, worker, control []byte) []string {
	w, c := decls(t, worker), decls(t, control)
	var bad []string
	for name, src := range w {
		if c[name] != src {
			bad = append(bad, name)
		}
	}
	slices.Sort(bad)
	return bad
}

func TestCopiesEqual(t *testing.T) {
	w, err := os.ReadFile("config.go")
	if err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile(controlCopy)
	if err != nil {
		t.Fatal(err)
	}
	if bad := diverged(t, w, c); len(bad) > 0 {
		t.Fatalf("runtimecfg differs from apps/fleet-control/internal/runtimecfg in %v: change both together", bad)
	}
}

func TestDivergenceIsCaught(t *testing.T) {
	a := []byte("package p\nconst X = 1\nfunc F() int { return 1 }\n")
	same := []byte("package p\n// comment\nconst X = 1\nconst Y = 2\nfunc F() int { return 1 }\n")
	diff := []byte("package p\nconst X = 1\nfunc F() int { return 2 }\n")
	if bad := diverged(t, a, same); len(bad) != 0 {
		t.Errorf("comment and extra control decls must not count: %v", bad)
	}
	if bad := diverged(t, a, diff); !slices.Equal(bad, []string{"F"}) {
		t.Errorf("changed body not caught: %v", bad)
	}
	if bad := diverged(t, a, []byte("package p\nconst X = 1\n")); !slices.Equal(bad, []string{"F"}) {
		t.Errorf("missing decl not caught: %v", bad)
	}
}
