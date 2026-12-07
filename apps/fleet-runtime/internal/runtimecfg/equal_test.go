package runtimecfg

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strings"
	"testing"
)

const controlCopy = "../../../fleet-control/internal/runtimecfg/config.go"

// decls maps each top-level declaration to its printed source, comments and
// layout dropped. The key is the declared name (first name of a const/var group),
// with the receiver for methods and imports keyed by path and alias.
func decls(t *testing.T, src []byte) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "config.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	add := func(name string, d ast.Decl) {
		var b bytes.Buffer
		if err := printer.Fprint(&b, fset, d); err != nil {
			t.Fatal(err)
		}
		for n := 2; ; n++ { // same name twice (init, methods on one name): keep both
			if _, dup := out[name]; !dup {
				break
			}
			name = fmt.Sprintf("%s#%d", name, n)
		}
		out[name] = tokens(b.Bytes())
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = types.ExprString(d.Recv.List[0].Type) + "." + name
			}
			add(name, d)
		case *ast.GenDecl:
			if len(d.Specs) == 0 {
				continue
			}
			switch s := d.Specs[0].(type) {
			case *ast.TypeSpec:
				add(s.Name.Name, d)
			case *ast.ValueSpec:
				add(s.Names[0].Name, d)
			case *ast.ImportSpec:
				for _, s := range d.Specs {
					is := s.(*ast.ImportSpec)
					alias := ""
					if is.Name != nil {
						alias = is.Name.Name
					}
					out["import "+alias+" "+is.Path.Value] = "import"
				}
			}
		}
	}
	return out
}

// tokens is the declaration as Go tokens: layout is dropped, literal text is kept.
func tokens(src []byte) string {
	var sc scanner.Scanner
	fs := token.NewFileSet()
	sc.Init(fs.AddFile("", fs.Base(), len(src)), src, nil, 0)
	var b strings.Builder
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			return b.String()
		}
		fmt.Fprintf(&b, "%s\x00%s\x00", tok, lit)
	}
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
	// Blank line is layout; an import behind the same alias, a method behind
	// the same bare name, and an empty group are not holes.
	if bad := diverged(t, []byte("package p\nfunc F() int {\na := 1\nreturn a\n}\nconst ()\n"), []byte("package p\nfunc F() int {\na := 1\n\nreturn a\n}\n")); len(bad) != 0 {
		t.Errorf("layout counted as drift: %v", bad)
	}
	if bad := diverged(t, []byte("package p\nimport f \"path\"\n"), []byte("package p\nimport f \"path/filepath\"\n")); len(bad) != 1 {
		t.Errorf("import change not caught: %v", bad)
	}
	if bad := diverged(t, []byte("package p\nconst X = \"a  b\"\n"), []byte("package p\nconst X = \"a b\"\n")); len(bad) != 1 {
		t.Errorf("literal change not caught: %v", bad)
	}
	m1 := "package p\ntype A int\ntype B int\nfunc (A) F() int { return 1 }\nfunc (B) F() int { return 2 }\n"
	m2 := "package p\ntype A int\ntype B int\nfunc (A) F() int { return 3 }\nfunc (B) F() int { return 2 }\n"
	if bad := diverged(t, []byte(m1), []byte(m2)); len(bad) != 1 {
		t.Errorf("method change not caught: %v", bad)
	}
}
