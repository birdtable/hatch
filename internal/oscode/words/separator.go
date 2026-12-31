package words

import "go/ast"

// What holds a path separator, and where it is compared with something fixed: the system's name under
// another. A separator that splits, joins or trims a path is no hit.

// object is what a name of one file stands for, as the parser alone tells it.
type object = ast.Object //nolint:staticcheck // SA1019: type checking would need every dependency

// A separatorSet is what holds this system's path separator in a package: the variables, constants
// and parameters it is given to, by object, and the package's own by name, as another file of the
// package reads them.
type separatorSet struct {
	held  map[*object]bool
	names map[string]bool
}

// separators is what holds the separator in files, one package's: each name it is assigned to, then
// each parameter a call in the package gives it to, a function's or a method's by its name, never one
// of another package. One step: what a function does with its parameter in a call of its own is not
// followed.
func separators(files []goFile) *separatorSet {
	s := &separatorSet{held: map[*object]bool{}, names: map[string]bool{}}
	funcs := map[string][]*ast.FuncDecl{}
	for _, f := range files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				funcs[x.Name.Name] = append(funcs[x.Name.Name], x)
			case *ast.AssignStmt:
				s.assigned(f, x.Lhs, x.Rhs)
			case *ast.ValueSpec:
				names := make([]ast.Expr, len(x.Names))
				for i, id := range x.Names {
					names[i] = id
				}
				s.assigned(f, names, x.Values)
			}
			return true
		})
		for name, o := range f.ast.Scope.Objects {
			if s.held[o] {
				s.names[name] = true
			}
		}
	}
	var given []*ast.Ident
	for _, f := range files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				given = append(given, s.given(f, call, funcs[calledName(call)])...)
			}
			return true
		})
	}
	for _, p := range given { // only now, so a parameter gives nothing on
		s.hold(p)
	}
	return s
}

func (s *separatorSet) hold(id *ast.Ident) {
	if id.Obj != nil {
		s.held[id.Obj] = true
	}
}

// assigned holds each of names whose value, one each, is the separator.
func (s *separatorSet) assigned(f goFile, names, values []ast.Expr) {
	if len(names) != len(values) {
		return
	}
	for i, l := range names {
		if id, ok := l.(*ast.Ident); ok && s.is(f, values[i]) {
			s.hold(id)
		}
	}
}

// given is the parameters of funcs, the package's functions of the name call calls, that call hands
// the separator to.
func (s *separatorSet) given(f goFile, call *ast.CallExpr, funcs []*ast.FuncDecl) []*ast.Ident {
	_, method := call.Fun.(*ast.SelectorExpr)
	if f.named(call.Fun) != "" {
		return nil // another package's
	}
	var out []*ast.Ident
	for i, a := range call.Args {
		if !s.is(f, a) {
			continue
		}
		for _, fn := range funcs {
			if p := param(fn, i); p != nil && method == (fn.Recv != nil) {
				out = append(out, p)
			}
		}
	}
	return out
}

// is whether e is the separator in f: filepath's or os's, one a name holds, or either converted, as
// string(filepath.Separator).
func (s *separatorSet) is(f goFile, e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return s.is(f, x.X)
	case *ast.CallExpr:
		id, ok := x.Fun.(*ast.Ident)
		return ok && len(x.Args) == 1 && (id.Name == "string" || id.Name == "rune" || id.Name == "byte") && s.is(f, x.Args[0])
	case *ast.SelectorExpr:
		name := f.named(x)
		return name == "path/filepath.Separator" || name == "os.PathSeparator" ||
			name == "path/filepath.ListSeparator" || name == "os.PathListSeparator"
	case *ast.Ident:
		if x.Obj == nil {
			return s.names[x.Name]
		}
		return s.held[x.Obj]
	}
	return false
}

// calledName is the name of the function or method call calls, "" for neither.
func calledName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// param is fn's parameter number i, nil where it has none by a name.
func param(fn *ast.FuncDecl, i int) *ast.Ident {
	for _, f := range fn.Type.Params.List {
		if i < len(f.Names) {
			return f.Names[i]
		}
		i -= max(len(f.Names), 1)
		if i < 0 {
			return nil
		}
	}
	return nil
}

// compared adds a hit at n where a holds the separator and b is fixed.
func (r *reader) compared(a, b ast.Expr, n ast.Node) {
	if r.pkg.seps.is(r.goFile, a) && r.fixed(b) {
		r.byMatch(matchCompared, "separator", n)
	}
}

// separatorSwitch is compared for each case of a switch over the separator.
func (r *reader) separatorSwitch(x *ast.SwitchStmt) {
	if x.Tag == nil {
		return
	}
	for _, s := range x.Body.List {
		if c, ok := s.(*ast.CaseClause); ok {
			for _, e := range c.List {
				r.compared(x.Tag, e, e)
				r.compared(e, x.Tag, e)
			}
		}
	}
}
