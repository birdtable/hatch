package layers

import (
	"slices"
	"strings"
)

// Wildcard ends a pattern: folder/... is every package below the folder.
const Wildcard = "/..."

// IsPattern is whether name is a pattern, folder/..., and not a package.
func IsPattern(name string) bool { return strings.HasSuffix(name, Wildcard) }

// Folder is the folder a pattern names: internal/cmd for internal/cmd/...
func Folder(pattern string) string { return strings.TrimSuffix(pattern, Wildcard) }

// Under is whether pkg is a package below the folder of pattern, at any depth. The folder itself is not
// below it, and a name that is no pattern holds nothing.
func Under(pattern, pkg string) bool {
	return IsPattern(pattern) && strings.HasPrefix(pkg, Folder(pattern)+"/")
}

// heldByPattern is whether a pattern of some row holds pkg, whether or not the package exists.
func (t *Table) heldByPattern(pkg string) bool {
	return slices.ContainsFunc(t.Rows, func(r Row) bool {
		return slices.ContainsFunc(r.Patterns, func(pat string) bool { return Under(pat, pkg) })
	})
}

// RowOf is the row holding pkg, a path relative to the module, or nil when no row holds it. A row that
// lists pkg holds it even where another row's pattern reaches it: the row with the pattern carves it out.
func (t *Table) RowOf(pkg string) *Row {
	for i := range t.Rows {
		if slices.Contains(t.Rows[i].Packages, pkg) {
			return &t.Rows[i]
		}
	}
	for i := range t.Rows {
		if slices.ContainsFunc(t.Rows[i].Patterns, func(pat string) bool { return Under(pat, pkg) }) {
			return &t.Rows[i]
		}
	}
	return nil
}

// StandIns are the packages of the stand-in rows, in the table's order.
func (t *Table) StandIns() []string {
	var out []string
	for _, r := range t.Rows {
		if r.Kind == KindStandIn {
			out = append(out, r.Packages...)
		}
	}
	return out
}

// May is whether from may import to, both packages relative to the module: its own package, a package its
// row's may names or a pattern there holds, and, from a test file, a stand-in. A package no row holds may
// import nothing.
func (t *Table) May(from, to string, test bool) bool {
	r := t.RowOf(from)
	switch {
	case r == nil:
		return false
	case from == to, slices.Contains(r.May, to), slices.ContainsFunc(r.May, func(m string) bool { return Under(m, to) }):
		return true
	}
	return test && slices.Contains(t.StandIns(), to)
}

// Owner is the library whose path is the longest that is the import path imp or a folder above it. It does
// not know the caller's extra keys: a caller whose key narrows a row reads it with External.Extra on the
// library returned, and applies it itself.
func (t *Table) Owner(imp string) (External, bool) {
	var best External
	found := false
	for _, e := range t.External {
		if (imp == e.Path || strings.HasPrefix(imp, e.Path+"/")) && len(e.Path) > len(best.Path) {
			best, found = e, true
		}
	}
	return best, found
}

// Effect is whether the import path imp is a package only an edge or a host layer imports: an effect path
// holds itself and the packages below it, and one ending in $ holds itself alone.
func (t *Table) Effect(imp string) bool {
	for _, e := range t.Effects {
		if exact, ok := strings.CutSuffix(e, "$"); ok {
			if imp == exact {
				return true
			}
			continue
		}
		if imp == e || strings.HasPrefix(imp, e+"/") {
			return true
		}
	}
	return false
}

// PureMay is whether a non-test file of pkg may import imp, a path outside the module, when pkg is in a pure
// row: one of its row's standard packages, exactly, or a pure library pkg owns. It is true for a package of
// any other row; the other rows hold that import. It does not know the caller's extra keys: a caller whose
// key narrows a library row applies it itself.
func (t *Table) PureMay(pkg, imp string) bool {
	r := t.RowOf(pkg)
	if r == nil || r.Kind != KindPure {
		return true
	}
	if slices.Contains(r.Std, imp) {
		return true
	}
	e, ok := t.Owner(imp)
	return ok && e.Pure && e.Owner == pkg
}

// AlsoOwner is whether pkg is one of the other owners of the library.
func (e External) AlsoOwner(pkg string) bool {
	return slices.ContainsFunc(e.Also, func(a Also) bool { return a.Owner == pkg })
}

// WithinPattern is whether pkg is a package below one of the patterns the library may be imported within.
func (e External) WithinPattern(pkg string) bool {
	return slices.ContainsFunc(e.Within, func(pat string) bool { return Under(pat, pkg) })
}

// WideAlsos is a line for each also that covers its owner's whole folder, so a width no row narrowed is
// seen. It does not know the caller's extra keys: a caller whose key narrows a row applies it itself.
func (t *Table) WideAlsos() []string {
	var out []string
	for _, e := range t.External {
		for _, a := range e.Also {
			if len(a.Files) == 0 {
				out = append(out, "wide: "+a.Owner+" may import "+e.Path+" in every file of its folder; its also names no files")
			}
		}
	}
	return out
}

// ProgramAdapters are the packages that start an outside program, each once, in the order the table names
// them. It does not know the caller's extra keys: a caller whose key narrows a row applies it itself.
func (t *Table) ProgramAdapters() []string {
	var out []string
	for _, pr := range t.Programs {
		if !slices.Contains(out, pr.Adapter) {
			out = append(out, pr.Adapter)
		}
	}
	return out
}
