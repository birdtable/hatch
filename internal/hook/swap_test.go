package hook

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// A test that calls a helper which swaps a package variable (standinCheck, swapRemovals) is not parallel: the swap
// is a write that every test reading the variable at the same time races with, and the race detector, which every
// Linux unit run has on, fails each test running then, 12 of them at once, on one schedule in a few.
//
// The row reads the package's tests, not a run, so it does not wait for the schedule that shows the race.
//
// What it costs when this fails: the unit leg is red now and then with "race detected during execution of test" on
// tests that are not at fault, and a retry makes it green.
func TestATestThatSwapsAPackageVariableIsNotParallel(t *testing.T) {
	t.Parallel()
	swaps := map[string]bool{"standinCheck": true, "swapRemovals": true}
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("the package's test files: %v (%d found)", err, len(files))
	}
	fset := token.NewFileSet()
	for _, name := range files {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || len(fn.Name.Name) < 4 || fn.Name.Name[:4] != "Test" {
				continue
			}
			var parallel, swap string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.SelectorExpr:
					// t.Parallel() on the test's own t, whether it is the first line or later; a subtest's t is
					// another name, and a subtest that swaps is held by the swap in the test that holds it.
					if id, ok := fun.X.(*ast.Ident); ok && id.Name == "t" && fun.Sel.Name == "Parallel" {
						parallel = fset.Position(call.Pos()).String()
					}
				case *ast.Ident:
					if swaps[fun.Name] {
						swap = fun.Name + " at " + fset.Position(call.Pos()).String()
					}
				}
				return true
			})
			if parallel != "" && swap != "" {
				t.Errorf("%s calls t.Parallel (%s) and %s, which swaps a package variable", fn.Name.Name, parallel, swap)
			}
		}
	}
}
