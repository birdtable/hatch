package oscalls

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/birdtable/hatch/internal/census"
)

// use is one place a file names an identifier of a package outside the module.
type use struct {
	file string // from the repository's root, with /
	id   string // as the census writes it; <path>.* for a blank or dot import
	line int
}

// reading is what the types of a module's files said, over every system.
type reading struct {
	uses []use
	// files are the Go files a load held, from the repository's root.
	files []string
	// unread are the Go files of the module that no load held, from the repository's root. When the
	// patterns are not the whole module, only those in a folder a load read.
	unread []string
}

const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedImports |
	packages.NeedTypes | packages.NeedTypesInfo | packages.NeedModule

// loadForm is the trial's switch, set by -ldflags: "deps" or "drop".
var loadForm = "drop" //nolint:gochecknoglobals // set by the linker

// read loads the packages matching patterns in dir once for each of ports, with their tests and cgo
// off, under environ, and returns each use once however many systems build its file. A package that
// does not load or type is an error: what was not read has passed nothing. A folder a pattern names
// with no file for one system is no error: the other systems' loads, or the unread files, answer for it.
// On the whole module, a package of it that only an import reaches, as one in testdata, is read too.
//
// Where tags are given and a file is left unread, each system is loaded once more with them, which
// only adds. A file those loads leave unread and a build with cgo holds is read by one more load, with cgo on,
// for the machine's own system: Linux in CI. That load needs a C compiler. When it fails on the whole
// module that is an error; on part of it the files stay unread, unless a //line comment moved a use,
// which is an error on any run.
func read(ctx context.Context, dir string, environ []string, ports []census.Port, patterns, tags []string) (*reading, error) {
	root, err := resolved(dir)
	if err != nil {
		return nil, err
	}
	l := &loader{root: root, environ: environ, seen: map[use]map[int]bool{}, built: map[string]bool{}, excluded: map[string]bool{}, whole: wholeModule(patterns)}
	for _, port := range ports {
		if err := l.load(ctx, port, patterns); err != nil {
			return nil, err
		}
	}
	if err := l.withTags(ctx, ports, patterns, tags); err != nil {
		return nil, err
	}
	if err := l.withCgo(ctx); err != nil {
		return nil, err
	}
	return l.reading(patterns)
}

// errMoved is a //line comment taking a use out of the file cgo made it of.
var errMoved = errors.New("a //line comment moves a use")

// resolved is the module's folder as git names it: absolute, with no link in it.
func resolved(dir string) (string, error) {
	out, err := filepath.Abs(dir)
	if err == nil {
		out, err = filepath.EvalSymlinks(out)
	}
	if err != nil {
		return "", fmt.Errorf("the module's folder %s: %w", dir, err)
	}
	return out, nil
}

// loader loads the packages of the module at root and gathers what their types say.
type loader struct {
	root    string
	environ []string
	// seen holds the offsets each use stands at.
	seen  map[use]map[int]bool
	built map[string]bool
	// tags are the project's own build tags, once a load has needed them.
	tags []string
	// excluded are the folders, from root, that a load was asked for and had no file of for its system.
	excluded map[string]bool
	// whole says that the patterns are the whole module.
	whole bool
}

// withTags loads each port again with tags, when a file is still unread.
func (l *loader) withTags(ctx context.Context, ports []census.Port, patterns, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	left, err := unread(l.root, l.built, l.excluded, wholeModule(patterns))
	if err != nil || len(left) == 0 {
		return err
	}
	l.tags = tags
	for _, port := range ports {
		if err := l.load(ctx, port, patterns); err != nil {
			return fmt.Errorf("with the tags %s: %w", strings.Join(tags, ","), err)
		}
	}
	return nil
}

// flags are the go tool's build flags of a load.
func (l *loader) flags() []string {
	if len(l.tags) == 0 {
		return nil
	}
	return []string{"-tags=" + strings.Join(l.tags, ",")}
}

func (l *loader) load(ctx context.Context, port census.Port, patterns []string, env ...string) error {
	conf := packages.Config{
		Context: ctx, Dir: l.root, Mode: loadMode, Tests: true, BuildFlags: l.flags(),
		// GOPACKAGESDRIVER=off: no program on PATH answers in place of the go command.
		Env: slices.Concat(l.environ, []string{"GOTOOLCHAIN=local", "GOPACKAGESDRIVER=off"}, census.ListEnv(port), env),
	}
	// A load with more of an environment is the one with cgo on, which reads exports.
	var src *sources
	if len(env) == 0 {
		src = &sources{root: l.root, as: cgoOn(port, l.tags)}
		conf.Mode |= packages.NeedDeps
		conf.ParseFile = src.parse
	}
	pkgs, err := packages.Load(&conf, patterns...)
	if err == nil && l.whole {
		pkgs, err = src.module(conf, pkgs)
	}
	if err != nil {
		return fmt.Errorf("loading for %s: %w", port.GOOS, err)
	}
	src.excuse(pkgs)
	for _, p := range pkgs {
		if err := l.failed(p); err != nil {
			return fmt.Errorf("loading %s for %s: %w", p.PkgPath, port.GOOS, err)
		}
	}
	if err := src.broken(pkgs); err != nil {
		return fmt.Errorf("loading a dependency for %s: %w", port.GOOS, err)
	}
	for _, p := range pkgs {
		if !noFileFor(p) {
			if err := l.uses(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// failed is what kept p from loading. A folder with no file for the system loaded is none: it goes to
// excluded.
func (l *loader) failed(p *packages.Package) error {
	if noFileFor(p) {
		for _, f := range p.IgnoredFiles {
			if rel, err := filepath.Rel(l.root, f); err == nil {
				l.excluded[path.Dir(filepath.ToSlash(rel))] = true
			}
		}
		return nil
	}
	return errors.Join(asErrors(p.Errors)...)
}

// imported is pkgs and every package of their module that one of them imports and pkgs does not hold,
// and what those import of it, without their tests: ./... leaves out a testdata folder and one that
// starts with _, and a package in one that is imported is built all the same.
func imported(conf packages.Config, pkgs []*packages.Package) ([]*packages.Package, error) {
	conf.Tests = false
	have := map[string]bool{}
	for _, p := range pkgs {
		have[p.ID] = true
	}
	for from := pkgs; ; {
		var want []string
		module := ""
		for _, p := range from {
			if p.Module == nil {
				continue
			}
			module = p.Module.Path
			for name, im := range p.Imports {
				// By ID: an external test of t has the path t_test, which a folder can have too.
				if !have[im.ID] && strings.HasPrefix(name, module+"/") {
					have[im.ID] = true
					want = append(want, name)
				}
			}
		}
		if len(want) == 0 {
			return pkgs, nil
		}
		slices.Sort(want)
		more, err := packages.Load(&conf, want...)
		if err != nil {
			return nil, fmt.Errorf("loading %s: %w", strings.Join(want, " "), err)
		}
		// A module below this one can carry its name as a prefix: its go.mod is counted by itself.
		from = slices.DeleteFunc(more, func(p *packages.Package) bool { return p.Module != nil && p.Module.Path != module })
		pkgs = append(pkgs, from...)
	}
}

// noFileFor reports whether p did not load only because its folder's build lines leave out every
// file.
func noFileFor(p *packages.Package) bool {
	for _, e := range p.Errors {
		if !strings.Contains(e.Msg, "build constraints exclude all Go files") {
			return false
		}
	}
	return len(p.Errors) > 0 && len(p.IgnoredFiles) > 0
}

// withCgo loads, with cgo on, the folders that hold an unread file a build with cgo would hold.
func (l *loader) withCgo(ctx context.Context) error {
	left, err := unread(l.root, l.built, l.excluded, l.whole)
	if err != nil {
		return err
	}
	folders, err := cgoFolders(l.root, left, l.tags)
	if err != nil || len(folders) == 0 {
		return err
	}
	own := census.Port{GOOS: build.Default.GOOS, GOARCH: build.Default.GOARCH}
	if err := l.load(ctx, own, folders, "CGO_ENABLED=1"); err != nil && (l.whole || errors.Is(err, errMoved)) {
		return fmt.Errorf("with cgo on, which needs a C compiler, in %s: %w", strings.Join(folders, " "), err)
	}
	return nil
}

// reading is what the loads gathered, every file named from the repository's root.
func (l *loader) reading(patterns []string) (*reading, error) {
	left, err := unread(l.root, l.built, l.excluded, wholeModule(patterns))
	if err != nil {
		return nil, err
	}
	// A module with no Go file has nothing to read; one with files and none read has proved nothing.
	if len(l.built) == 0 && len(l.excluded) == 0 && len(left) > 0 {
		return nil, fmt.Errorf("no package matches %s, and the module has Go files", strings.Join(patterns, " "))
	}
	prefix, err := fromRepository(l.root)
	if err != nil {
		return nil, err
	}
	out := &reading{}
	for u, offsets := range l.seen {
		u.file = path.Join(prefix, u.file)
		for range offsets {
			out.uses = append(out.uses, u)
		}
	}
	for f := range l.built {
		out.files = append(out.files, path.Join(prefix, f))
	}
	for _, f := range left {
		out.unread = append(out.unread, path.Join(prefix, f))
	}
	return out, nil
}

// wholeModule reports whether patterns name every package of the module.
func wholeModule(patterns []string) bool { return slices.Equal(patterns, []string{"./..."}) }

// cgoFolders are the folders, as patterns, of the files of left that a build with cgo on holds on
// this machine's system.
func cgoFolders(root string, left, tags []string) ([]string, error) {
	with := build.Default
	with.CgoEnabled = true
	with.BuildTags = tags
	var out []string
	for _, f := range left {
		folder, name := path.Split(f)
		ok, err := with.MatchFile(filepath.Join(root, filepath.FromSlash(folder)), name)
		if err != nil {
			return nil, fmt.Errorf("the build lines of %s: %w", f, err)
		}
		if ok {
			out = append(out, "./"+path.Clean(folder))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// fromRepository is dir from the root of the repository that holds it, the nearest folder at or above
// it with a .git, and "." when none has one.
func fromRepository(dir string) (string, error) {
	for at := dir; ; at = filepath.Dir(at) {
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			rel, err := filepath.Rel(at, dir)
			return filepath.ToSlash(rel), err
		}
		if filepath.Dir(at) == at {
			return ".", nil
		}
	}
}

func asErrors(es []packages.Error) []error {
	out := make([]error, len(es))
	for i, e := range es {
		out[i] = e
	}
	return out
}

// uses adds the uses of p's files under the root to seen, keyed by file, identifier and line, and the
// files to built.
//
// A //line comment moves what a position says, so a file the author wrote is named and counted by
// where it stands. Only what cgo made of one is read through those comments, which are how it names
// its source, and there a position that leaves that source is refused.
func (l *loader) uses(p *packages.Package) error {
	owners := fieldOwners(p)
	source := map[string]bool{}
	for _, name := range p.GoFiles {
		source[name] = true
	}
	for _, f := range p.Syntax {
		name, made := p.Fset.File(f.Pos()).Name(), false
		if !source[name] {
			named := p.Fset.Position(f.Package).Filename
			if named == name {
				continue // cgo's own file, made of no source
			}
			if !source[named] {
				return fmt.Errorf("%w: %s is named by one, and is no file of %s", errMoved, named, p.PkgPath)
			}
			name, made = named, true
		}
		if rel, err := filepath.Rel(l.root, name); err == nil {
			l.built[filepath.ToSlash(rel)] = true
		}
		l.imports(written(p.Fset, f, name))
		if err := l.idents(p, f, owners, name, made); err != nil {
			return err
		}
	}
	return nil
}

// idents adds the uses the identifiers of f, the file name of p, make. made says that f is what cgo
// made of name.
func (l *loader) idents(p *packages.Package, f *ast.File, owners map[*ast.Ident]string, name string, made bool) error {
	var moved error
	ast.Inspect(f, func(n ast.Node) bool {
		ident, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		id := identifier(p.TypesInfo.Uses[ident], owners[ident])
		if id == "" {
			return true
		}
		at := p.Fset.PositionFor(ident.Pos(), made)
		if made && at.Filename != name {
			moved = fmt.Errorf("%w: the use of %s in %s is put in %s", errMoved, id, name, at.Filename)
		}
		l.add(at, id)
		return true
	})
	return moved
}

// written is f as its author wrote it, with its set of positions: f itself, or, when what was loaded
// is what cgo made of the file name, the imports of name. cgo adds a blank import of unsafe, which is
// no use of the author's.
func written(fset *token.FileSet, f *ast.File, name string) (*token.FileSet, *ast.File) {
	if fset.File(f.Pos()).Name() == name {
		return fset, f
	}
	own := token.NewFileSet()
	parsed, err := parser.ParseFile(own, name, nil, parser.ImportsOnly)
	if err != nil {
		return fset, f
	}
	return own, parsed
}

// imports adds f's blank and dot imports, each a use of its whole package.
func (l *loader) imports(fset *token.FileSet, f *ast.File) {
	for _, im := range f.Imports {
		if im.Name == nil || (im.Name.Name != "_" && im.Name.Name != ".") {
			continue
		}
		if imported, err := strconv.Unquote(im.Path.Value); err == nil {
			l.add(fset.PositionFor(im.Pos(), false), imported+".*")
		}
	}
}

// add adds the use of id at at, when that is in a file under the root.
func (l *loader) add(at token.Position, id string) {
	rel, err := filepath.Rel(l.root, at.Filename)
	if err != nil || !filepath.IsLocal(rel) {
		return
	}
	u := use{file: filepath.ToSlash(rel), id: id, line: at.Line}
	if l.seen[u] == nil {
		l.seen[u] = map[int]bool{}
	}
	l.seen[u][at.Offset] = true
}

// identifier is obj's name as the census writes it, "" for what is no exported identifier of a
// package: a local, a package's name, a builtin. owner is the type that declares obj when it is a
// field.
func identifier(obj types.Object, owner string) string {
	if obj == nil || obj.Pkg() == nil || !obj.Exported() {
		return ""
	}
	path := obj.Pkg().Path()
	switch o := obj.(type) {
	case *types.Func:
		if recv := o.Origin().Signature().Recv(); recv != nil {
			if named := namedOf(recv.Type()); named != "" {
				return path + "." + named + "." + o.Name()
			}
			return ""
		}
	case *types.Var:
		if o.IsField() {
			if owner == "" {
				return ""
			}
			return path + "." + owner + "." + o.Name()
		}
	}
	if obj.Parent() != obj.Pkg().Scope() {
		return ""
	}
	return path + "." + obj.Name()
}

// namedOf is the name of the named type t is or points to, "" for another type.
func namedOf(t types.Type) string {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := types.Unalias(t).(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

// fieldOwners is, for each identifier of p that names a field, the named type that declares the
// field.
func fieldOwners(p *packages.Package) map[*ast.Ident]string {
	out := map[*ast.Ident]string{}
	selectorOwners(p, out)
	for _, f := range p.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok {
				keyOwners(p, lit, out)
			}
			return true
		})
	}
	return out
}

// selectorOwners adds the owners of the fields selected, through any embedded fields.
func selectorOwners(p *packages.Package, out map[*ast.Ident]string) {
	for sel, s := range p.TypesInfo.Selections {
		if s.Kind() != types.FieldVal {
			continue
		}
		t := s.Recv()
		index := s.Index()
		for _, i := range index[:len(index)-1] {
			t = structOf(t).Field(i).Type()
		}
		out[sel.Sel] = namedOf(t)
	}
}

// keyOwners adds the owner of the fields that are keys of lit.
func keyOwners(p *packages.Package, lit *ast.CompositeLit, out map[*ast.Ident]string) {
	t := p.TypesInfo.TypeOf(lit)
	if t == nil || structOf(t) == nil {
		return
	}
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok {
				out[key] = namedOf(t)
			}
		}
	}
}

// structOf is the struct t is or points to, nil for another type.
func structOf(t types.Type) *types.Struct {
	u := t.Underlying()
	if p, ok := u.(*types.Pointer); ok {
		u = p.Elem().Underlying()
	}
	if s, ok := u.(*types.Struct); ok {
		return s
	}
	return nil
}

// unread are the Go files under root that built does not hold, leaving out what the go tool never
// builds by itself: testdata, vendor, names that start with . or _, linked folders and other modules.
// A folder that a load was in all the same, being imported or named, is looked in, whatever its name.
// When whole is false, only the files in a folder where built holds one.
func unread(root string, built, excluded map[string]bool, whole bool) ([]string, error) {
	folders := readFolders(built, excluded)
	var out []string
	entered := map[string]bool{".": true}
	err := filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil || at == root {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if outside(at, name) {
				return filepath.SkipDir
			}
			return enter(root, at, entered)
		}
		if hidden(name) || !strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, at)
		if err != nil {
			return fmt.Errorf("naming %s: %w", at, err)
		}
		if rel = filepath.ToSlash(rel); !built[rel] && (whole || folders[path.Dir(rel)]) {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("looking for unread files: %w", err)
	}
	out, err = unreadLeftOut(root, folders, entered, built, out)
	slices.Sort(out)
	return out, err
}

// readFolders are the folders a load was in.
func readFolders(built, excluded map[string]bool) map[string]bool {
	folders := maps.Clone(excluded)
	for f := range built {
		folders[path.Dir(f)] = true
	}
	return folders
}

// enter adds the folder at to those the walk of root was in.
func enter(root, at string, entered map[string]bool) error {
	rel, err := filepath.Rel(root, at)
	if err != nil {
		return fmt.Errorf("naming %s: %w", at, err)
	}
	entered[filepath.ToSlash(rel)] = true
	return nil
}

// unreadLeftOut adds to out the Go files built does not hold in those of folders that the walk did
// not enter.
func unreadLeftOut(root string, folders, entered, built map[string]bool, out []string) ([]string, error) {
	for folder := range folders {
		if entered[folder] {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(folder)))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", folder, err)
		}
		for _, e := range entries {
			rel := path.Join(folder, e.Name())
			if !e.IsDir() && !hidden(e.Name()) && strings.HasSuffix(rel, ".go") && !built[rel] {
				out = append(out, rel)
			}
		}
	}
	return out, nil
}

// hidden reports whether the go tool builds nothing named name.
func hidden(name string) bool { return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") }

// outside reports whether the folder at, named name, holds no file of the module.
func outside(at, name string) bool {
	// A folder named go.mod makes no module: the go command asks for a file.
	mod, err := os.Lstat(filepath.Join(at, "go.mod"))
	return err == nil && !mod.IsDir() || hidden(name) || name == "testdata" || name == "vendor"
}
