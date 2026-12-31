package oscalls

import (
	"context"
	"errors"
	"fmt"
	"go/types"
	"maps"
	"os"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/birdtable/hatch/internal/census"
)

// Every ban names what the reader can say of a use. The reader names a method or a field by the type
// that declares it, so a ban by the name of a type that only takes it over from an embedded one
// would never be met.
func TestEveryBanCanBeMet(t *testing.T) {
	t.Parallel()
	silent, err := unmet(t.Context(), os.Environ(), decisions(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range silent {
		t.Errorf("calls.txt bans %s, which no use is ever read as", name)
	}
}

// A method that a type takes over from an embedded one is read by the declaring type's name.
func TestAPromotedNameIsFound(t *testing.T) {
	t.Parallel()
	silent, err := unmet(t.Context(), os.Environ(), map[string]decision{
		"testing.T.TempDir":      {kind: ban},
		"testing.TB.TempDir":     {kind: ban},
		"testing.common.TempDir": {kind: ban},
		"testing.*":              {kind: ban},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"testing.T.TempDir"}; !slices.Equal(silent, want) {
		t.Errorf("never met: %q, want %q", silent, want)
	}
}

// unmet are the bans of ds, sorted, that no use is ever read as, on Linux, macOS or Windows.
func unmet(ctx context.Context, environ []string, ds map[string]decision) ([]string, error) {
	left, paths := map[string]bool{}, map[string]bool{}
	for name, d := range ds {
		if d.kind != allow {
			path, _ := census.Split(name)
			left[name], paths[path] = true, true
		}
	}
	for _, port := range []census.Port{{GOOS: "linux", GOARCH: "amd64"}, {GOOS: "darwin", GOARCH: "arm64"}, {GOOS: "windows", GOARCH: "amd64"}} {
		pkgs, err := packages.Load(&packages.Config{
			Context: ctx, Mode: packages.NeedName | packages.NeedTypes,
			Env: slices.Concat(environ, []string{"GOTOOLCHAIN=local"}, census.ListEnv(port)),
		}, slices.Sorted(maps.Keys(paths))...)
		if err != nil {
			return nil, fmt.Errorf("loading for %s: %w", port.GOOS, err)
		}
		for _, p := range pkgs {
			// A package one system lacks is met on another.
			if len(p.Errors) > 0 {
				continue
			}
			delete(left, p.PkgPath+".*")
			for _, name := range readable(p.Types) {
				delete(left, name)
			}
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("the decisions hold no ban")
	}
	return slices.Sorted(maps.Keys(left)), nil
}

// readable are the names identifier gives the uses of what p declares.
func readable(p *types.Package) []string {
	var out []string
	add := func(obj types.Object, owner string) {
		if id := identifier(obj, owner); id != "" {
			out = append(out, id)
		}
	}
	for _, name := range p.Scope().Names() {
		obj := p.Scope().Lookup(name)
		add(obj, "")
		named, ok := types.Unalias(obj.Type()).(*types.Named)
		if _, isType := obj.(*types.TypeName); !isType || !ok {
			continue
		}
		for m := range named.Methods() {
			add(m, "")
		}
		switch u := named.Underlying().(type) {
		case *types.Struct:
			for f := range u.Fields() {
				add(f, named.Obj().Name())
			}
		case *types.Interface:
			for m := range u.ExplicitMethods() {
				add(m, "")
			}
		}
	}
	return out
}
