package oscalls

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/birdtable/hatch/internal/census"
)

// use is one place a file names an identifier of a package outside the module.
type use struct {
	file string // from the module's root, with /
	id   string // as the census writes it; <path>.* for a blank or dot import
	line int
}

// reading is what the types of a module's files said, over every system.
type reading struct {
	uses []use
	// unread are the Go files of the module that no system's build holds.
	unread []string
}

const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedImports |
	packages.NeedTypes | packages.NeedTypesInfo

// read loads the packages matching patterns in dir once for each of ports, with their tests, and
// returns each use once however many systems build its file. A package that does not load or type is
// an error: what was not read has passed nothing.
func read(ctx context.Context, dir string, ports []census.Port, patterns []string) (*reading, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	seen, built := map[use]map[int]bool{}, map[string]bool{}
	for _, port := range ports {
		pkgs, err := packages.Load(&packages.Config{
			Context: ctx, Dir: root, Mode: loadMode, Tests: true,
			Env: append(append(os.Environ(), "GOTOOLCHAIN=local"), census.ListEnv(port)...),
		}, patterns...)
		if err != nil {
			return nil, fmt.Errorf("loading for %s: %w", port.GOOS, err)
		}
		for _, p := range pkgs {
			if len(p.Errors) > 0 {
				return nil, fmt.Errorf("loading %s for %s: %w", p.PkgPath, port.GOOS, errors.Join(asErrors(p.Errors)...))
			}
			usesOf(p, root, seen, built)
		}
	}
	out := &reading{}
	for u, offsets := range seen {
		for range offsets {
			out.uses = append(out.uses, u)
		}
	}
	if out.unread, err = unread(root, built); err != nil {
		return nil, err
	}
	// A module with no Go file has nothing to read; one with files and none read has proved nothing.
	if len(built) == 0 && len(out.unread) > 0 {
		return nil, fmt.Errorf("no package matches %s, and the module has Go files", strings.Join(patterns, " "))
	}
	return out, nil
}

func asErrors(es []packages.Error) []error {
	out := make([]error, len(es))
	for i, e := range es {
		out[i] = e
	}
	return out
}

// usesOf adds the uses of p's files under root to seen, keyed by file, identifier and line, each with
// the offsets it stands at, and the files to built.
func usesOf(p *packages.Package, root string, seen map[use]map[int]bool, built map[string]bool) {
	owners := fieldOwners(p)
	add := func(n ast.Node, id string) {
		at := p.Fset.Position(n.Pos())
		rel, err := filepath.Rel(root, at.Filename)
		if err != nil || !filepath.IsLocal(rel) {
			return
		}
		u := use{file: filepath.ToSlash(rel), id: id, line: at.Line}
		if seen[u] == nil {
			seen[u] = map[int]bool{}
		}
		seen[u][at.Offset] = true
	}
	for _, f := range p.Syntax {
		name := p.Fset.Position(f.Package).Filename
		if rel, err := filepath.Rel(root, name); err == nil {
			built[filepath.ToSlash(rel)] = true
		}
		for _, im := range f.Imports {
			if path, err := strconv.Unquote(im.Path.Value); err == nil && im.Name != nil && (im.Name.Name == "_" || im.Name.Name == ".") {
				add(im, path+".*")
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if ident, ok := n.(*ast.Ident); ok {
				if id := identifier(p.TypesInfo.Uses[ident], owners[ident]); id != "" {
					add(ident, id)
				}
			}
			return true
		})
	}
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
// field: of a selector, through any embedded fields, and of a key of a composite literal.
func fieldOwners(p *packages.Package) map[*ast.Ident]string {
	out := map[*ast.Ident]string{}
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
	for _, f := range p.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			t := p.TypesInfo.TypeOf(lit)
			if t == nil || structOf(t) == nil {
				return true
			}
			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok {
						out[key] = namedOf(t)
					}
				}
			}
			return true
		})
	}
	return out
}

// structOf is the struct t is or points to, nil for another type.
func structOf(t types.Type) *types.Struct {
	u := t.Underlying()
	if p, ok := u.(*types.Pointer); ok {
		u = p.Elem().Underlying()
	}
	s, _ := u.(*types.Struct)
	return s
}

// unread are the Go files under root that built does not hold, leaving out what the go tool never
// builds: testdata, vendor, names that start with . or _, and other modules.
func unread(root string, built map[string]bool) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		name := d.Name()
		skip := strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
		if d.IsDir() {
			_, mod := os.Lstat(filepath.Join(path, "go.mod"))
			if skip || name == "testdata" || name == "vendor" || mod == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if skip || !strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); !built[rel] {
			out = append(out, rel)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}
