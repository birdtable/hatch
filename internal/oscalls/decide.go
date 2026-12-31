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
	"go/version"
	"regexp"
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

// release is the field of a line that says from which Go release the census finds its name.
var release = regexp.MustCompile(`^go1\.[0-9]+$`)

// decision is one line of calls.txt.
type decision struct {
	name, kind string
	// since is the hatch version a ban or a report came in.
	since string
	// text is what to call instead for a ban or a report, and why it is safe for an allow.
	text string
	// from is the Go release the census finds the name from, as go1.28; "" for a name of an earlier one.
	from string
	// was is the kind of hatch's line a project's ban stands over.
	was string
}

// parse reads a decisions file: <name> ban|report <version> <instead>, or <name> allow <why>, the names in
// byte order, each once. A go release before the text, as go1.28, says the census finds the name from it.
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
		from, at := "", 2
		if len(f) > 1 && f[1] != allow {
			at = 3
		}
		if len(f) > at && release.MatchString(f[at]) {
			from = f[at]
			f = slices.Delete(f, at, at+1)
		}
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
		d.from = from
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

// stale are the decisions that name nothing c found to differ, c being the census of the Go named
// goVersion. A line from a later release than that is none.
func stale(c *census.Census, ds map[string]decision, goVersion string) []string {
	differ, packages := map[string]bool{}, map[string]bool{}
	for _, id := range c.Differ {
		differ[id.Name] = true
		path, _ := census.Split(id.Name)
		packages[path+".*"] = true
	}
	var out []string
	for name, d := range ds {
		if d.from != "" && goVersion != "" && version.Compare(version.Lang(goVersion), d.from) < 0 {
			continue
		}
		if !differ[name] && !packages[name] && !c.Reaches(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
