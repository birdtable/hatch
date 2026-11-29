package layers

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// shapes holds every text the renders write to its shape, so a table cannot write into the doc or the lint
// file anything but what it means: a package, pattern or library is an import path, a prose text is one
// line, and a file the renders name is a local path in slash form, the same on every system.
func (p *parser) shapes(t *Table) {
	p.importPath("module", t.Module)
	p.line("about", t.About)
	for i, f := range []string{t.DocFile, t.LintFile, t.LintBase, t.LintProject} {
		if f != "" && !localPath(f) {
			p.fault("renders: %s %q is not a path inside the repository, written with / and no \\ or :", renderKeys[i], f)
		}
	}
	for _, r := range t.Rows {
		where := "layer " + r.Layer
		p.line("layer", r.Layer)
		p.line(where+": holds", r.Holds)
		p.line(where+": why", r.Why)
		for _, pkg := range r.Packages {
			p.relative(where+": package", pkg)
		}
		for _, pat := range r.Patterns {
			p.relative(where+": pattern", pat)
		}
		for _, c := range r.Carves {
			p.relative(where+": carve", c)
		}
		for _, m := range r.May {
			p.relative(where+": may", m)
		}
		for _, s := range r.Std {
			p.importPath(where+": std", s)
		}
	}
	p.line("effects: why", t.EffectsWhy)
	for _, e := range t.Effects {
		p.importPath("effects: package", strings.TrimSuffix(e, "$"))
	}
	for _, c := range t.EffectCalls {
		p.importPath("effects: call", c)
	}
	for _, e := range t.External {
		p.importPath("external: path", e.Path)
		where := "external " + e.Path
		if e.Owner != "" {
			p.relative(where+": owner", e.Owner)
		}
		p.line(where+": why", e.Why)
		for _, w := range e.Within {
			p.relative(where+": within", w)
		}
		for _, old := range e.Replaces {
			p.importPath(where+": replaces", old)
		}
		for _, a := range e.Also {
			p.relative(where+": also", a.Owner)
			p.line(where+": also "+a.Owner+": until", a.Until)
			p.line(where+": also "+a.Owner+": why", a.Why)
		}
	}
	for _, pr := range t.Programs {
		p.relative("program "+pr.Name+": adapter", pr.Adapter)
	}
	for _, layer := range slices.Sorted(maps.Keys(t.pending)) {
		for _, pkg := range t.pending[layer] {
			p.relative("pending for "+layer, pkg)
		}
	}
}

// relative holds a package of the module, or a pattern of its packages, to an import path's shape.
func (p *parser) relative(where, name string) {
	if !importShape(strings.TrimSuffix(name, Wildcard)) {
		p.fault("%s %q is not an import path"+pathShape, where, name)
	}
}

// importPath holds name to the shape of an import path, narrower than Go's own: elements of ASCII letters,
// digits and -._~, none empty, none starting with a dot, so no glob, quote, brace, comma, colon, space or
// line break reaches a file the renders write.
func (p *parser) importPath(where, name string) {
	if !importShape(name) {
		p.fault("%s %q is not an import path"+pathShape, where, name)
	}
}

// pathShape is the rule a fault of importPath or relative says.
const pathShape = ": elements of ASCII letters, digits and -._~, none empty or starting with a dot"

// importShape is whether name has an import path's shape, as importPath says.
func importShape(name string) bool {
	for _, el := range strings.Split(name, "/") {
		if el == "" || el[0] == '.' {
			return false
		}
		for _, r := range el {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
				return false
			}
		}
	}
	return true
}

// line holds a prose text to one line: no control character and no line or paragraph separator, which
// would end a line of the doc's table or of the lint file's quoted text.
func (p *parser) line(where, s string) {
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) {
		p.fault("%s %q is not one line of text", where, s)
	}
}

// localPath is a file inside the repository, written with / alone: no \ or :, which one system reads as a
// separator or a volume and another as a letter, no . or .. element, no empty element and no control
// character.
func localPath(f string) bool {
	return !strings.ContainsAny(f, `\:`) && path.Clean(f) == f && !strings.HasPrefix(f, "./") &&
		!strings.ContainsFunc(f, unicode.IsControl) && filepath.IsLocal(filepath.FromSlash(f))
}
