package oscalls

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"golang.org/x/tools/go/packages"

	"github.com/birdtable/hatch/internal/census"
)

// sources makes a load type its dependencies from their source, so that the go command compiles
// none of them for the system asked: an export of each is what a load without NeedDeps reads.
type sources struct {
	root string
	// as is the build of the system loaded, with cgo on.
	as build.Context
	// cut holds the names of the files whose function bodies parse dropped.
	cut sync.Map
}

// parse reads a file as go/packages does by itself, and drops the function bodies of a file outside
// the module: no use in it is counted, and its declarations are all a package of the module sees.
func (s *sources) parse(fset *token.FileSet, filename string, src []byte) (*ast.File, error) {
	f, err := parser.ParseFile(fset, filename, src, parser.AllErrors|parser.ParseComments)
	if f == nil || loadForm != "drop" {
		return f, err //nolint:wrapcheck // go/packages reads the parser's own error list
	}
	if rel, relErr := filepath.Rel(s.root, filename); relErr == nil && filepath.IsLocal(rel) {
		return f, err //nolint:wrapcheck // go/packages reads the parser's own error list
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil && mayBeBare(fn) {
			fn.Body = nil
			s.cut.Store(filename, true)
		}
	}
	return f, err //nolint:wrapcheck // go/packages reads the parser's own error list
}

// mayBeBare reports whether the type checker takes fn without its body: it refuses a generic
// function, an init and a main that has none.
func mayBeBare(fn *ast.FuncDecl) bool {
	if fn.Type.TypeParams.NumFields() > 0 {
		return false
	}
	return fn.Recv != nil || fn.Name.Name != "init" && fn.Name.Name != "main"
}

var unusedImport = regexp.MustCompile(`^".*" imported( as \S+)? and not used$`)

// ofTheCut reports whether e only says that an import is unused in a file whose bodies were
// dropped: the body was where it was used.
func (s *sources) ofTheCut(e types.Error) bool {
	if !e.Soft || !unusedImport.MatchString(e.Msg) {
		return false
	}
	_, cut := s.cut.Load(e.Fset.PositionFor(e.Pos, false).Filename)
	return cut
}

// errorsOf are the errors of p that stand.
func (s *sources) errorsOf(p *packages.Package) []packages.Error {
	excused := map[string]bool{}
	for _, e := range p.TypeErrors {
		if s.ofTheCut(e) {
			excused[e.Fset.Position(e.Pos).String()+"\x00"+e.Msg] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(p.Errors), func(e packages.Error) bool {
		return e.Kind == packages.TypeError && excused[e.Pos+"\x00"+e.Msg]
	})
}

// module is pkgs and the rest of their module that they import: from the load itself where it holds
// its dependencies, and by more loads where s is nil.
func (s *sources) module(conf packages.Config, pkgs []*packages.Package) ([]*packages.Package, error) {
	if s == nil {
		return imported(conf, pkgs)
	}
	return reached(pkgs), nil
}

// excuse takes out of pkgs the errors that dropping the bodies made.
func (s *sources) excuse(pkgs []*packages.Package) {
	if s == nil {
		return
	}
	for _, p := range pkgs {
		p.Errors = s.errorsOf(p)
	}
}

// broken is the errors of every package that pkgs import, down to the last, pkgs' own left out. A
// dependency that does not type leaves holes in the types of what imports it, and a use with no type
// is a use not seen. Cgo is off in these loads, so a package that does not type for the files that
// takes out of it is let by, and so is one that does not for importing such a package.
func (s *sources) broken(pkgs []*packages.Package) error {
	if s == nil {
		return nil
	}
	asked := map[*packages.Package]bool{}
	for _, p := range pkgs {
		asked[p] = true
	}
	withoutCgo := map[*packages.Package]bool{}
	var out []error
	var failed error
	// Visit calls a package after its imports.
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		errs := s.errorsOf(p)
		if len(errs) == 0 {
			return
		}
		cgo, err := s.lacksCgo(p)
		failed = errors.Join(failed, err)
		for _, im := range p.Imports {
			cgo = cgo || withoutCgo[im]
		}
		if cgo {
			withoutCgo[p] = true
		} else if !asked[p] {
			out = append(out, asErrors(errs)...)
		}
	})
	return errors.Join(append(out, failed)...)
}

// lacksCgo reports whether p is without a file only because cgo is off.
func (s *sources) lacksCgo(p *packages.Package) (bool, error) {
	for _, f := range p.IgnoredFiles {
		if filepath.Ext(f) != ".go" {
			continue
		}
		ok, err := s.as.MatchFile(filepath.Dir(f), filepath.Base(f))
		if err != nil {
			return false, fmt.Errorf("the build lines of %s: %w", f, err)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// cgoOn is the build of port with cgo on and the tags.
func cgoOn(port census.Port, tags []string) build.Context {
	as := build.Default
	as.GOOS, as.GOARCH, as.CgoEnabled, as.BuildTags = port.GOOS, port.GOARCH, true, tags
	return as
}

// reached is pkgs and every package of their module that one of them imports, down to the last, as
// imported loads them: with NeedDeps the load holds them already.
func reached(pkgs []*packages.Package) []*packages.Package {
	have := map[string]bool{}
	for _, p := range pkgs {
		have[p.ID] = true
	}
	for i := 0; i < len(pkgs); i++ {
		p := pkgs[i]
		if p.Module == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(p.Imports)) {
			im := p.Imports[name]
			if !have[im.ID] && im.Module != nil && im.Module.Path == p.Module.Path {
				have[im.ID] = true
				pkgs = append(pkgs, im)
			}
		}
	}
	return pkgs
}
