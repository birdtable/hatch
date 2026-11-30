package census

import (
	"slices"
	"strings"
)

// Split is a name's import path and the rest after it: the path ends at the first dot after its last
// slash that no digit follows, since a name never starts with one, so crypto/internal/entropy/v1.0.0.Seed
// is Seed of crypto/internal/entropy/v1.0.0, and p..Close is the method .Close of p. A name with no
// such dot is all path, with "" after it.
func Split(name string) (path, key string) {
	at := strings.LastIndex(name, "/") + 1
	for {
		dot := strings.Index(name[at:], ".")
		if dot < 0 {
			return name, ""
		}
		at += dot + 1
		if at == len(name) || name[at] < '0' || name[at] > '9' {
			return name[:at-1], name[at:]
		}
	}
}

// Settled are the identifiers of the census that differ only by reach, each true when it reaches
// nothing that differs once the reach also stops at every name allowed accepts. An accepted name
// settles what differs through it alone; a name allowed does not accept settles nothing, so each name
// that reaches it stays open, however it is wrapped. allowed is asked of the names the reach passes
// through, as Stop names them, internal and unexported ones included. A census built by hand, with
// nothing read, settles none.
func (c *Census) Settled(allowed Stop) map[string]bool {
	out := map[string]bool{}
	if c.w == nil {
		return out
	}
	both := func(path, name string) bool { return runtimeHelper(path, name) || allowed(path, name) }
	open := c.w.reach(c.order, both)
	for _, id := range c.Differ {
		if !slices.Equal(id.Why, []string{WhyReach}) {
			continue
		}
		path, key := Split(id.Name)
		d := c.w[path]
		self := selfOf(key)
		out[id.Name] = !slices.ContainsFunc(d.perPort, func(m map[string]decl) bool {
			x, ok := m[key]
			return ok && c.w.via(d, x.uses, self, open, both) != ""
		})
	}
	return out
}

// Reaches is whether the census found name to differ, by its own declarations or by its reach: name
// is <import path>.<name> for a func, var or const, or <import path>..<name> for a method, of either
// case, of any package the census read, internal and vendored ones included. A type, a field or a
// method as <type>.<name> is none: those are in Differ. A census built by hand, with nothing read,
// reaches none.
func (c *Census) Reaches(name string) bool {
	if c.w == nil {
		return false
	}
	path, key := Split(name)
	d := c.w.resolve(path)
	if d == nil || d.syms[key] == nil {
		return false
	}
	_, ok := c.found[d.syms[key]]
	return ok
}
