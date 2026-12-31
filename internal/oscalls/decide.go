// Package oscalls refuses each use of a standard library identifier that differs by system unless it
// is decided: banned with what to call instead, or allowed with why it is the same everywhere. A
// differing identifier with no decision is refused where it is used.
//
// Built on: internal/census for what differs, golang.org/x/tools/go/packages for the types of a
// module's files, tests included, as each system builds them.
// Adds: the one decisions file (calls.txt), the judgement, and the counts by file and identifier.
// Configured by: the folder and the package patterns the caller gives. A project cannot allow a call.
package oscalls

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/birdtable/hatch/internal/census"
)

//go:embed calls.txt
var calls string

const (
	ban = "ban"
	// report is a ban that is not red yet: nothing of ours does what the call does.
	report = "report"
	allow  = "allow"
)

// decision is one line of calls.txt.
type decision struct {
	name, kind string
	// since is the hatch version a ban or a report came in.
	since string
	// text is what to call instead for a ban or a report, and why it is safe for an allow.
	text string
	// was is the kind of hatch's line a project's ban stands over.
	was string
}

// parse reads a decisions file: <name> ban|report <version> <instead>, or <name> allow <why>, the names in
// byte order, each once.
func parse(text string) (map[string]decision, error) {
	out := map[string]decision{}
	prev, n := "", 0
	for line := range strings.Lines(text) {
		n++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		var d decision
		switch {
		case len(f) >= 4 && (f[1] == ban || f[1] == report) && strings.HasPrefix(f[2], "v"):
			d = decision{name: f[0], kind: f[1], since: f[2], text: strings.Join(f[3:], " ")}
		case len(f) >= 3 && f[1] == allow && !strings.HasSuffix(f[0], ".*"):
			d = decision{name: f[0], kind: allow, text: strings.Join(f[2:], " ")}
		default:
			return nil, fmt.Errorf("line %d: %q is no <name> ban|report <version> <instead> and no <name> allow <why>", n, line)
		}
		if d.name <= prev {
			return nil, fmt.Errorf("line %d: %s is not after %s in byte order: each name once, sorted", n, d.name, prev)
		}
		prev = d.name
		out[d.name] = d
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the decisions hold no line")
	}
	return out, nil
}

// undecided are the identifiers of c that have no decision, each with why it differs: none by its own
// name, none for its package, and not only reaching what is allowed.
func undecided(c *census.Census, ds map[string]decision) map[string]string {
	settled := c.Settled(func(path, name string) bool {
		d := ds[path+"."+name]
		return d.kind == allow || d.was == allow
	})
	out := map[string]string{}
	for _, id := range c.Differ {
		path, _ := census.Split(id.Name)
		if ds[id.Name].kind == "" && ds[path+".*"].kind == "" && !settled[id.Name] {
			out[id.Name] = strings.Join(id.Why, "; ")
		}
	}
	return out
}

// stale are the decisions that name nothing c found to differ.
func stale(c *census.Census, ds map[string]decision) []string {
	differ, packages := map[string]bool{}, map[string]bool{}
	for _, id := range c.Differ {
		differ[id.Name] = true
		path, _ := census.Split(id.Name)
		packages[path+".*"] = true
	}
	var out []string
	for name := range ds {
		if !differ[name] && !packages[name] && !c.Reaches(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
