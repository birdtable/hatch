package layers

import (
	"slices"
	"strings"
)

// check holds the table to itself: each layer named once, each package in one row, each name a row's may,
// an owner, an also or a within uses a package of a row, a pattern or a pending package, and each program
// started by an adapter of a host row.
func (p *parser) check(t *Table) {
	layers := map[string]bool{}
	for _, r := range t.Rows {
		if layers[r.Layer] {
			p.fault("layer %s is written twice", r.Layer)
		}
		layers[r.Layer] = true
	}
	seen := p.packages(t)
	p.carves(t)
	known := func(pkg string) bool {
		_, listed := seen[pkg]
		return listed || t.heldByPattern(pkg) || t.isPending(pkg)
	}
	for _, r := range t.Rows {
		if len(r.Packages) == 0 && len(r.Patterns) == 0 && len(t.pending[r.Layer]) == 0 {
			p.fault("layer %s holds no package and none is pending for it", r.Layer)
		}
		for _, m := range r.May {
			if !known(m) {
				p.fault("layer %s may import %s, which is in no layer", r.Layer, m)
			}
		}
	}
	p.checkExternal(t, known)
	p.programs(t)
}

// isPending is whether Pending named pkg.
func (t *Table) isPending(pkg string) bool {
	for _, pkgs := range t.pending {
		if slices.Contains(pkgs, pkg) {
			return true
		}
	}
	return false
}

// packages is every package and pattern of t by its layer; a package or a pattern in two layers is a
// problem.
func (p *parser) packages(t *Table) map[string]string {
	seen := map[string]string{}
	for _, r := range t.Rows {
		for _, pat := range r.Patterns {
			p.pattern(t, r, pat, seen)
		}
		for _, pkg := range r.Packages {
			if IsPattern(pkg) {
				p.fault("layer %s: package %s is a pattern; it is listed under patterns", r.Layer, pkg)
			}
			if prev, twice := seen[pkg]; twice {
				p.fault("%s is in layer %s and in layer %s", pkg, prev, r.Layer)
			}
			seen[pkg] = r.Layer
		}
	}
	return seen
}

// pattern holds one pattern of a row to the table: it names a folder, and no other pattern holds it or a
// folder inside it. A package a row lists inside the folder is held by that row only when the pattern's
// row carves it out by name. The pattern joins seen, so a row's may can name it.
func (p *parser) pattern(t *Table, r Row, pat string, seen map[string]string) {
	if !IsPattern(pat) || Folder(pat) == "" || strings.Contains(Folder(pat), "...") {
		p.fault("layer %s: pattern %q is not of the shape folder/...", r.Layer, pat)
		return
	}
	if prev, twice := seen[pat]; twice {
		p.fault("pattern %s is in layer %s and in layer %s", pat, prev, r.Layer)
	}
	seen[pat] = r.Layer
	for _, o := range t.Rows {
		for _, other := range o.Patterns {
			if other != pat && (Under(pat, Folder(other)) || Under(other, Folder(pat))) {
				p.fault("pattern %s (layer %s) and pattern %s (layer %s) hold the same packages", pat, r.Layer, other, o.Layer)
			}
		}
		for _, pkg := range o.Packages {
			if Under(pat, pkg) && !slices.Contains(r.Carves, pkg) {
				p.fault("%s is in layer %s, and pattern %s of layer %s holds it", pkg, o.Layer, pat, r.Layer)
			}
		}
	}
}

// carves holds each package a row carves out to a package some row lists that one of the row's own
// patterns holds.
func (p *parser) carves(t *Table) {
	for _, r := range t.Rows {
		for _, c := range r.Carves {
			switch {
			case !slices.ContainsFunc(t.Rows, func(o Row) bool { return slices.Contains(o.Packages, c) }):
				p.fault("layer %s carves %s, which no layer lists", r.Layer, c)
			case !slices.ContainsFunc(r.Patterns, func(pat string) bool { return Under(pat, c) }):
				p.fault("layer %s carves %s, which none of its patterns holds", r.Layer, c)
			}
		}
	}
}

// checkExternal holds each library's owners to the packages of the table.
func (p *parser) checkExternal(t *Table, known func(string) bool) {
	for _, e := range t.External {
		if e.Owner != "" && !known(e.Owner) {
			p.fault("%s is owned by %s, which is in no layer", e.Path, e.Owner)
		}
		for _, a := range e.Also {
			if !known(a.Owner) {
				p.fault("%s has the other owner %s, which is in no layer", e.Path, a.Owner)
			}
		}
		for _, w := range e.Within {
			if !IsPattern(w) || !known(w) {
				p.fault("%s may be imported within %s, which is no pattern of a layer", e.Path, w)
			}
		}
	}
}

// programs holds the outside programs to the rows: each is named once, by a name of the shape programName,
// and its adapter is a package of a host row that a row lists or a pattern holds, never a pending one, since
// the lint exclusion written for it spares a package that is there.
func (p *parser) programs(t *Table) {
	named := map[string]bool{}
	for _, pr := range t.Programs {
		if named[pr.Name] {
			p.fault("program %s is named twice: one adapter starts it", pr.Name)
		}
		named[pr.Name] = true
		if !programName.MatchString(pr.Name) {
			p.fault("program %q is not a name of the shape %s", pr.Name, programName)
		}
		if r := t.RowOf(pr.Adapter); r == nil || r.Kind != KindHost {
			p.fault("program %s: its adapter %s is not a package of a host layer", pr.Name, pr.Adapter)
		}
	}
}
