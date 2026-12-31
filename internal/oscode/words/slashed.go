package words

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// A system's path, which holds "\\" on Windows, met by a text that holds "/". Only what one function
// shows is followed: a value from another function or a field is not.

// sources are the calls that answer a path as the system spells it.
func sources(name string) bool {
	return slices.Contains([]string{
		"path/filepath.Join", "path/filepath.Abs", "path/filepath.Rel", "path/filepath.Clean", "path/filepath.Dir",
		"path/filepath.EvalSymlinks", "path/filepath.FromSlash", "os.Getwd", "os.Executable", "os.TempDir",
		"github.com/birdtable/go-testkit.TempDir", "github.com/birdtable/go-testkit.SystemTemp",
	}, name)
}

// A pathFlow is what the names of one function hold.
type pathFlow struct {
	r     *reader
	held  map[*object]token.Pos // the names a system's path is given to, and where first
	keyed map[*object]bool      // the maps that have a key with "/"
}

func (r *reader) slashed(fn *ast.FuncDecl) {
	if fn.Body == nil {
		return
	}
	p := pathFlow{r: r, held: map[*object]token.Pos{}, keyed: map[*object]bool{}}
	turned := map[*object]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			p.assigned(x.Lhs, x.Rhs, turned)
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(x.Names))
			for i, id := range x.Names {
				names[i] = id
			}
			p.assigned(names, x.Values, turned)
		}
		return true
	})
	for o := range turned { // a name that is given its "/" spelling somewhere is not followed
		delete(p.held, o)
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		p.meets(n)
		return true
	})
}

// assigned follows each value to its name. Of a call that answers two, the first is the path.
func (p pathFlow) assigned(names, values []ast.Expr, turned map[*object]bool) {
	for i, v := range values {
		if i >= len(names) { // a file that does not compile may give more values than names
			break
		}
		id, ok := names[i].(*ast.Ident)
		if !ok {
			if x, index := names[i].(*ast.IndexExpr); index && p.slashText(x.Index) {
				p.key(x.X)
			}
			continue
		}
		switch {
		case id.Obj == nil:
		case p.turns(v):
			turned[id.Obj] = true
		case p.is(v):
			if _, held := p.held[id.Obj]; !held {
				p.held[id.Obj] = id.Pos()
			}
		case p.slashKeys(v):
			p.keyed[id.Obj] = true
		}
	}
	for _, l := range names { // m["a/b"] += 1 and the like have their key all the same
		if x, ok := l.(*ast.IndexExpr); ok && p.slashText(x.Index) {
			p.key(x.X)
		}
	}
}

func (p pathFlow) key(m ast.Expr) {
	if id, ok := m.(*ast.Ident); ok && id.Obj != nil {
		p.keyed[id.Obj] = true
	}
}

// turns is whether e gives a value its "/" spelling: filepath.ToSlash, or the same by hand.
func (p pathFlow) turns(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := p.r.named(sel)
	return name == "path/filepath.ToSlash" || replaces(name) && len(c.Args) > 2 && p.text(c.Args[1]) == `\` && p.text(c.Args[2]) == "/"
}

// is whether e is a path as the system spells it.
func (p pathFlow) is(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return p.is(x.X)
	case *ast.Ident:
		at, held := p.held[x.Obj]
		return x.Obj != nil && held && x.Pos() > at // before that it holds something else
	case *ast.BinaryExpr:
		return x.Op == token.ADD && (p.is(x.X) || p.is(x.Y))
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		return ok && (sources(p.r.named(sel)) || sel.Sel.Name == "TempDir" && len(x.Args) == 0)
	}
	return false
}

// text is what e holds where that is fixed, else "".
func (p pathFlow) text(e ast.Expr) string {
	v, ok := p.r.fold(e, 0, &join{})
	if !ok {
		return ""
	}
	return v
}

// slashText is whether e is a fixed text that holds "/".
func (p pathFlow) slashText(e ast.Expr) bool {
	v, ok := p.r.fold(e, 0, &join{})
	return ok && strings.Contains(v, "/")
}

// slashKeys is whether e is a map written out with a key that holds "/".
func (p pathFlow) slashKeys(e ast.Expr) bool {
	c, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}
	if _, ok := c.Type.(*ast.MapType); !ok {
		return false
	}
	return slices.ContainsFunc(c.Elts, func(el ast.Expr) bool {
		kv, ok := el.(*ast.KeyValueExpr)
		return ok && p.slashText(kv.Key)
	})
}

// meets adds a hit where n puts a system's path beside a text with "/".
func (p pathFlow) meets(n ast.Node) {
	pair := func(a, b ast.Expr) bool { return p.is(a) && p.slashText(b) || p.is(b) && p.slashText(a) }
	met := false
	switch x := n.(type) {
	case *ast.BinaryExpr:
		met = (x.Op == token.EQL || x.Op == token.NEQ) && pair(x.X, x.Y)
	case *ast.SwitchStmt:
		met = x.Tag != nil && p.is(x.Tag) && slices.ContainsFunc(x.Body.List, p.slashCase)
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		met = ok && strings.HasPrefix(p.r.named(sel), "strings.") && !replaces(p.r.named(sel)) &&
			slices.ContainsFunc(x.Args, p.is) && slices.ContainsFunc(x.Args, p.slashText)
	case *ast.IndexExpr:
		id, ok := x.X.(*ast.Ident)
		met = p.is(x.Index) && (ok && id.Obj != nil && p.keyed[id.Obj] || p.slashKeys(x.X))
	}
	if met {
		p.r.byMatch(matchSlashed, "filepath", n)
	}
}

// slashCase is whether a case of a switch holds a text with "/".
func (p pathFlow) slashCase(s ast.Stmt) bool {
	c, ok := s.(*ast.CaseClause)
	return ok && slices.ContainsFunc(c.List, p.slashText)
}

// replaces is whether the call of strings turns one text into another, as ToSlash does by hand.
func replaces(name string) bool { return name == "strings.Replace" || name == "strings.ReplaceAll" }
