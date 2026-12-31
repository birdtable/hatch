package words

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// An error known by its words: another system, or another release of Go, says it differently. Only
// the words the system or Go's standard library writes are held, one row each, and only where they
// are matched against: a text the program writes itself is its own.

// errorWords adds a hit for each row whose words e, a value text is matched against, holds.
func (r *reader) errorWords(e ast.Expr) {
	if c, ok := e.(*ast.CallExpr); ok && len(c.Args) == 1 {
		if _, ok := c.Fun.(*ast.ArrayType); ok { // []byte("...")
			e = c.Args[0]
		}
	}
	v, ok := r.fold(e, 0, &join{})
	if b, joined := e.(*ast.BinaryExpr); !ok && joined && b.Op == token.ADD {
		r.errorWords(b.X) // a text matched against that is joined to a value
		r.errorWords(b.Y)
		return
	}
	if !ok {
		return // what is not fixed text may hold what the file writes
	}
	r.matched[e] = true
	for _, w := range r.table {
		if w.match == matchError && w.re.MatchString(v) {
			r.add(w, e, v)
		}
	}
}

// errorCall is errorWords for each argument of a call of strings or bytes.
func (r *reader) errorCall(x *ast.CallExpr) {
	sel, ok := x.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if name := r.named(sel); !strings.HasPrefix(name, "strings.") && !strings.HasPrefix(name, "bytes.") {
		return
	}
	for _, a := range x.Args {
		r.errorWords(a)
	}
}

// errorSwitch is errorWords for each case of a switch over a value.
func (r *reader) errorSwitch(x *ast.SwitchStmt) {
	if x.Tag == nil {
		return
	}
	for _, s := range x.Body.List {
		if c, ok := s.(*ast.CaseClause); ok {
			for _, e := range c.List {
				r.errorWords(e)
			}
		}
	}
}

// othersWords is the hits less those of a word the file writes itself, anywhere but where it matches
// or declares it: that text is the program's own, as a test's made-up error is.
func (r *reader) othersWords() []hit {
	var written []string
	ast.Inspect(r.ast, func(n ast.Node) bool {
		if _, ok := n.(*ast.ValueSpec); ok {
			return false
		}
		if e, ok := n.(ast.Expr); ok && r.matched[e] {
			return false
		}
		if x, ok := n.(*ast.BasicLit); ok && x.Kind == token.STRING {
			if v, err := strconv.Unquote(x.Value); err == nil {
				written = append(written, v)
			}
		}
		return true
	})
	return slices.DeleteFunc(r.hits, func(h hit) bool {
		return slices.ContainsFunc(r.table, func(w word) bool {
			return w.id == h.id && w.match == matchError && slices.ContainsFunc(written, w.re.MatchString)
		})
	})
}
