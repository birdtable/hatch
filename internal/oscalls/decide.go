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
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/birdtable/hatch/internal/census"
)

//go:embed calls.txt
var calls string

const (
	ban = "ban"
	// report is a ban that is not red yet: nothing of ours does what the call does.
	report = "report"
	// banInTests is a ban in a _test.go file and a report in any other: the call to use instead is a
	// test's alone.
	banInTests = "ban-tests"
	allow      = "allow"
)

// hand marks a ban of a name the census does not hold, added by hand.
const hand = "hand"

// release is the field of a line that says from which Go release the census finds its name.
var release = regexp.MustCompile(`^go1\.[0-9]+$`)

// ahead is how many releases past the Go hatch is built with a line may name: further is a mistype,
// and a line that names one is never read as stale.
const ahead = 2

// tooFar says the release from is more than ahead past the Go named own. It says no where either
// does not read as a release.
func tooFar(from, own string) bool {
	minor := func(v string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimPrefix(version.Lang(v), "go1."))
		return n, err == nil
	}
	f, fine := minor(from)
	o, known := minor(own)
	return fine && known && f > o+ahead
}

// decision is one line of calls.txt.
type decision struct {
	name, kind string
	// since is the hatch version a ban or a report came in.
	since string
	// text is what to call instead for a ban or a report, and why it is safe for an allow. For a
	// banInTests it is what to call in a test file, and elsewhere what stands for the others.
	text, elsewhere string
	// elsewhereRed says a project bans a banInTests in the other files too.
	elsewhereRed bool
	// byHand says the line is marked as added by hand.
	byHand bool
	// from is the Go release the census finds the name from, as go1.28; "" for a name of an earlier one.
	from string
	// was is the kind of hatch's line a project's ban stands over.
	was string
}

// parse reads a decisions file: <name> ban|report <version> <instead>, <name> ban-tests <version>
// <instead in a test> | <instead elsewhere>, or <name> allow <why>, the names in byte order, each once.
// Before the text, a go release as go1.28 says the census finds the name from it, and hand marks a
// ban of a name the census does not hold.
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
		at := 2
		if len(f) > 1 && f[1] != allow {
			at = 3
		}
		f, from, err := releaseAt(f, at, runtime.Version())
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		byHand := len(f) > at && f[at] == hand
		if byHand {
			f = slices.Delete(f, at, at+1)
		}
		d, ok := decisionOf(f)
		if !ok || byHand && d.kind != ban {
			return nil, fmt.Errorf("line %d: %q is no <name> ban|report <version> <instead>, no <name> ban-tests <version> <instead> | <elsewhere> and no <name> allow <why>; hand marks a ban alone", n, line)
		}
		d.byHand = byHand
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

// releaseAt takes the go release out of the field at of a line, where it has one: the other fields,
// and the release, which may be at most ahead past own.
func releaseAt(f []string, at int, own string) ([]string, string, error) {
	if len(f) <= at || !release.MatchString(f[at]) {
		return f, "", nil
	}
	from := f[at]
	if tooFar(from, own) {
		return nil, "", fmt.Errorf("%s is more than %d releases past %s, which hatch is built with", from, ahead, own)
	}
	return slices.Delete(f, at, at+1), from, nil
}

// decisionOf reads the fields of a line, its marks taken out.
func decisionOf(f []string) (decision, bool) {
	switch {
	case len(f) >= 3 && f[1] == allow && !strings.HasSuffix(f[0], ".*"):
		return decision{name: f[0], kind: allow, text: strings.Join(f[2:], " ")}, true
	case len(f) < 4 || !strings.HasPrefix(f[2], "v"):
		return decision{}, false
	}
	d := decision{name: f[0], kind: f[1], since: f[2], text: strings.Join(f[3:], " ")}
	switch d.kind {
	case ban, report:
		return d, true
	case banInTests:
		var two bool
		d.text, d.elsewhere, two = strings.Cut(d.text, " | ")
		return d, two
	}
	return decision{}, false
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
// goVersion. A line from a later release than that is none. A line added by hand is the other way
// round: it is stale once the census does find its name, and then loses its mark.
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
		if held := differ[name] || packages[name] || c.Reaches(name); held == d.byHand {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
