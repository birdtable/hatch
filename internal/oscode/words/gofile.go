package words

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A hit is one place a file names a word of the table.
type hit struct {
	file string
	line int
	id   string
	text string
}

// A goFile is a parsed file, with its path below the root.
type goFile struct {
	rel   string
	ast   *ast.File
	set   *token.FileSet
	tags  []string          // the tags of its //go:build line
	names map[string]string // the path of each package it imports, by the file's name for it
	bare  []string          // the path of each package whose names it takes bare, by a dot import
}

func parseGo(rel string, src []byte) (goFile, error) {
	f := goFile{rel: rel, set: token.NewFileSet(), names: map[string]string{}}
	var err error
	// The parser's objects are kept: they tell a local name from the package's own.
	if f.ast, err = parser.ParseFile(f.set, rel, src, 0); err != nil {
		return f, fmt.Errorf("%s does not parse: %w", rel, err)
	}
	for l := range strings.Lines(string(src[:f.set.Position(f.ast.Package).Offset])) {
		if l = strings.TrimSpace(l); !constraint.IsGoBuild(l) {
			continue
		}
		x, err := constraint.Parse(l)
		if err != nil {
			return f, fmt.Errorf("%s: %w", rel, err)
		}
		x.Eval(func(tag string) bool { f.tags = append(f.tags, tag); return false })
	}
	for _, im := range f.ast.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		switch {
		case im.Name == nil:
			f.names[strings.TrimPrefix(path.Base(p), "go-")] = p // go-testkit's package is testkit
			// A major version's folder is no name: example.com/yaml/v2 is package yaml.
			if major.MatchString(path.Base(p)) {
				if short := strings.TrimPrefix(path.Base(path.Dir(p)), "go-"); f.names[short] == "" {
					f.names[short] = p
				}
			}
		case im.Name.Name == ".":
			f.bare = append(f.bare, p)
		default:
			f.names[im.Name.Name] = p
		}
	}
	return f, nil
}

var major = regexp.MustCompile(`^v([2-9]|[1-9][0-9]+)$`)

// named is "path.Name" where e names a thing of a package the file imports, else "".
func (f goFile) named(e ast.Expr) string {
	if s, ok := e.(*ast.SelectorExpr); ok {
		if id, ok := s.X.(*ast.Ident); ok && id.Obj == nil && f.names[id.Name] != "" {
			return f.names[id.Name] + "." + s.Sel.Name
		}
	}
	return ""
}

// A goPackage is what a file's reader knows of the files beside it.
type goPackage struct {
	files  []goFile
	consts map[string]ast.Expr // its constants, by name
	seps   *separatorSet
}

// pkg is the package f is of: its folder and its name, since a folder may hold a package and its
// external test.
func (f goFile) pkg() string { return path.Dir(f.rel) + " " + f.ast.Name.Name }

// scanGo is every hit of table in files, which are whole packages.
func scanGo(table []word, files []goFile) ([]hit, []string) {
	pkgs := map[string]*goPackage{}
	for _, f := range files {
		p := pkgs[f.pkg()]
		if p == nil {
			p = &goPackage{consts: map[string]ast.Expr{}}
			pkgs[f.pkg()] = p
		}
		p.files = append(p.files, f)
		packageConsts(f.ast, p.consts)
	}
	for _, p := range pkgs {
		p.seps = separators(p.files)
	}
	var out []hit
	var notes []string
	for _, f := range files {
		r := &reader{table: table, goFile: f, pkg: pkgs[f.pkg()], skip: map[ast.Node]bool{}, matched: map[ast.Node]bool{}, unjoined: map[ast.Node]bool{}}
		out = append(out, r.read()...)
		notes = append(notes, r.notes...)
	}
	return out, notes
}

// packageConsts adds to into the constants file declares outside a function.
func packageConsts(file *ast.File, into map[string]ast.Expr) {
	for _, d := range file.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			if v, ok := s.(*ast.ValueSpec); ok {
				for i := range min(len(v.Names), len(v.Values)) {
					into[v.Names[i].Name] = v.Values[i]
				}
			}
		}
	}
}

// A reader reads one file.
type reader struct {
	goFile
	table []word
	pkg   *goPackage
	skip  map[ast.Node]bool // nodes that count for nothing where they stand
	hits  []hit
	// The values that text is matched against, which the program therefore does not write there.
	matched map[ast.Node]bool
	notes   []string
	// The parts of a join that was not read whole, which are then read one by one.
	unjoined map[ast.Node]bool
}

func (r *reader) add(w word, n ast.Node, text string) {
	if slices.Contains(w.home, path.Dir(r.rel)) {
		return
	}
	r.hits = append(r.hits, hit{r.rel, r.set.Position(n.Pos()).Line, w.id, text})
}

// byMatch adds a hit at n for each row matched as match whose word is text.
func (r *reader) byMatch(match, text string, n ast.Node) {
	for _, w := range r.table {
		if w.match == match && w.word == text {
			r.add(w, n, text)
		}
	}
}

func (r *reader) read() []hit {
	for _, w := range r.table {
		if w.match == matchFile && w.re.MatchString(path.Base(r.rel)) {
			r.add(w, r.ast.Name, path.Base(r.rel))
		}
		if w.match == matchBuild {
			for _, tag := range r.tags {
				if w.re.MatchString(tag) {
					r.add(w, r.ast.Name, tag)
				}
			}
		}
	}
	r.imports()
	ast.Inspect(r.ast, r.node)
	return r.othersWords()
}

// imports reads what the file imports, whose paths are then no strings of the program's.
func (r *reader) imports() {
	for _, im := range r.ast.Imports {
		r.skip[im.Path] = true
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		for _, w := range r.table {
			if w.match == matchImport && (p == w.word || strings.HasPrefix(p, w.word+"/")) {
				r.add(w, im, p)
			}
		}
	}
}

// node is ast.Inspect's visit.
func (r *reader) node(n ast.Node) bool {
	if n == nil || r.skip[n] {
		return false
	}
	switch x := n.(type) {
	case *ast.Field: // a tag is a name for a reader of the struct, not a string of the program's
		if x.Tag != nil {
			r.skip[x.Tag] = true
		}
	case *ast.Ident:
		r.byMatch(matchName, x.Name, x)
		for _, p := range r.bare {
			if x.Obj == nil {
				r.byMatch(matchSelector, p+"."+x.Name, x)
			}
		}
	case *ast.SelectorExpr:
		r.byMatch(matchSelector, r.named(x), x)
	case *ast.FuncDecl:
		r.slashed(x)
		r.homeAlone(x)
	case *ast.CallExpr:
		r.call(x)
	case *ast.SwitchStmt:
		r.separatorSwitch(x)
		r.errorSwitch(x)
	case *ast.CaseClause:
		for _, e := range x.List {
			r.devNull(e)
		}
	case *ast.BinaryExpr:
		return r.binary(x)
	case *ast.BasicLit:
		r.literal(x)
	}
	return true
}

func (r *reader) call(x *ast.CallExpr) {
	r.errorCall(x)
	if sel, ok := x.Fun.(*ast.SelectorExpr); ok && len(x.Args) == 1 {
		r.byMatch(matchConvert, r.named(sel), x) // a conversion reads as a call of one value
	}
	if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Perm" && len(x.Args) == 0 && !r.permOf(sel.X) {
		r.byMatch(matchMode, "Mode", x) // a file's mode, asked at once or through a name it was given
	}
	if i, ok := r.permArg(x); ok {
		if lit, ok := x.Args[i].(*ast.BasicLit); ok && octalLiteral(lit) {
			r.skip[lit] = true // the permission a call is given
		}
	}
}

// A join of constants is read once, whole.
func (r *reader) binary(x *ast.BinaryExpr) bool {
	switch x.Op { //nolint:exhaustive // no other operator says anything of a system
	case token.EQL, token.NEQ:
		r.devNull(x.X)
		r.devNull(x.Y)
		r.compared(x.X, x.Y, x)
		r.compared(x.Y, x.X, x)
		r.errorWords(x.X)
		r.errorWords(x.Y)
	case token.AND, token.AND_NOT:
		if modeCall(x.X) || modeCall(x.Y) {
			r.byMatch(matchMode, "Mode", x)
		}
	case token.ADD:
		if r.unjoined[x] {
			return true
		}
		j := &join{}
		v, ok := r.fold(x, 0, j)
		switch {
		case j.cut:
			r.notes = append(r.notes, fmt.Sprintf("%s:%d: a join too long or too deep is not read whole", r.rel, r.set.Position(x.Pos()).Line))
			ast.Inspect(x, func(n ast.Node) bool {
				r.unjoined[n] = true
				return true
			})
		case ok:
			r.text(v, x, j.named)
			return false
		}
	}
	return true
}

// literal reads a number and a string.
func (r *reader) literal(x *ast.BasicLit) {
	if octalLiteral(x) {
		r.byMatch(matchOctal, "0", x)
	}
	if x.Kind == token.STRING {
		if v, ok := r.fold(x, 0, &join{}); ok {
			r.text(v, x, nil)
		}
	}
}

// text adds a hit at n for each row whose pattern v holds, but one that a string of named holds
// already: that word is a hit where the constant is declared.
func (r *reader) text(v string, n ast.Node, named []string) {
	for _, w := range r.table {
		if w.texts() && w.holds(v) && !slices.ContainsFunc(named, w.holds) {
			r.add(w, n, v)
		}
	}
}

// devNull marks the literal "/dev/null" compared with a value or a case of a switch: text another
// program wrote, as a shell's word or git's +++ line.
func (r *reader) devNull(e ast.Expr) {
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		if s, err := strconv.Unquote(lit.Value); err == nil && s == "/dev/null" {
			r.skip[lit] = true
		}
	}
}

// constant is what the constant id names is declared as, nil where id is no constant of the file's or
// its package's.
func (r *reader) constant(id *ast.Ident) ast.Expr {
	if id.Obj == nil {
		return r.pkg.consts[id.Name]
	}
	v, ok := id.Obj.Decl.(*ast.ValueSpec)
	if !ok || id.Obj.Kind != ast.Con {
		return nil
	}
	for i, n := range v.Names {
		if n.Name == id.Name && i < len(v.Values) {
			return v.Values[i]
		}
	}
	return nil
}

// A join is bounded by the constants followed, one through another, since code that does not compile
// may declare one by itself, and by the parts read in all, since each may use the next many times.
const (
	deepest = 16
	longest = 10000
)

// A join is what one fold went through.
type join struct {
	named []string // the value of each constant it used by name
	parts int
	cut   bool // a bound ended it
}

// fold is the value of a constant string or char: a literal, a constant the file or its package
// declares, a parenthesised one, or a + of such. A constant of another package is not followed.
func (r *reader) fold(e ast.Expr, depth int, j *join) (string, bool) {
	if j.parts++; depth > deepest || j.parts > longest {
		j.cut = true
		return "", false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING && x.Kind != token.CHAR {
			return "", false
		}
		v, err := strconv.Unquote(x.Value)
		return v, err == nil
	case *ast.ParenExpr:
		return r.fold(x.X, depth, j)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		a, ok := r.fold(x.X, depth, j)
		if !ok {
			return "", false
		}
		b, ok := r.fold(x.Y, depth, j)
		return a + b, ok
	case *ast.Ident:
		return r.used(x, depth, j)
	}
	return "", false
}

// used is the value of the constant id names, which is kept with the join's.
func (r *reader) used(id *ast.Ident, depth int, j *join) (string, bool) {
	c := r.constant(id)
	if c == nil {
		return "", false
	}
	had := len(j.named)
	v, ok := r.fold(c, depth+1, j)
	j.named = j.named[:had] // what it is made of is a hit where it is declared
	if ok {
		j.named = append(j.named, v)
	}
	return v, ok
}

// fixed is whether e is a value written in the code.
func (r *reader) fixed(e ast.Expr) bool {
	_, ok := r.fold(e, 0, &join{})
	return ok
}

// octalLiteral is whether an integer is written in octal, 0o755 or 0755.
func octalLiteral(x *ast.BasicLit) bool {
	v := x.Value
	if x.Kind != token.INT {
		return false
	}
	if strings.HasPrefix(v, "0o") || strings.HasPrefix(v, "0O") {
		return true
	}
	return len(v) > 1 && v[0] == '0' && strings.Trim(v[1:], "01234567_") == ""
}

// modeCall is whether e calls a method named Mode with no argument.
func modeCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Mode" && len(call.Args) == 0
}

// permOf is whether e makes a mode of a number, os.FileMode(n): one the code holds, not a file's.
func (r *reader) permOf(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	name := r.named(call.Fun)
	return name == "os.FileMode" || name == "io/fs.FileMode"
}

// permAt is where a call takes its permission: the index of the argument, of a call of so many.
type permAt struct{ arg, of int }

// permFunc is the functions and conversions that take a permission, by import path and name. A call
// of anything else gives its octal no pass.
func permFunc(name string) (permAt, bool) {
	at, ok := map[string]permAt{
		"os.Chmod": {1, 2}, "os.Mkdir": {1, 2}, "os.MkdirAll": {1, 2}, "os.WriteFile": {2, 3}, "os.OpenFile": {2, 3},
		"os.FileMode": {0, 1}, "io/fs.FileMode": {0, 1},
		"github.com/birdtable/go-files/write.Mode": {0, 1}, "github.com/birdtable/go-files/write.LogMode": {0, 1},
		"github.com/birdtable/go-files/confine.Mkdir": {2, 3}, "github.com/birdtable/go-files/confine.Open": {3, 4},
		"github.com/birdtable/go-files/trust/trusttest.Perm": {2, 3},
		"github.com/birdtable/go-socket/listen.SocketMode":   {0, 1},
	}[name]
	return at, ok
}

// permMethods is the methods that take a permission, of *os.File, *os.Root and *zip.FileHeader, read
// by name and count of arguments: a receiver's type is not on the syntax tree.
func permMethods(name string) []permAt {
	return map[string][]permAt{
		"Chmod": {{0, 1}, {1, 2}}, "Mkdir": {{1, 2}}, "MkdirAll": {{1, 2}},
		"WriteFile": {{2, 3}}, "OpenFile": {{2, 3}}, "SetMode": {{0, 1}},
	}[name]
}

// permArg is the argument where call takes a permission, and whether it takes one there.
func (r *reader) permArg(call *ast.CallExpr) (int, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return 0, false
	}
	if name := r.named(sel); name != "" {
		at, ok := permFunc(name)
		return at.arg, ok && at.of == len(call.Args)
	}
	for _, at := range permMethods(sel.Sel.Name) {
		if at.of == len(call.Args) {
			return at.arg, true
		}
	}
	return 0, false
}
