package oscalls

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/birdtable/hatch/internal/census"
	"github.com/birdtable/hatch/internal/oscode/fall"
)

// project is what a project's own file adds: bans and build tags. It can allow nothing.
type project struct {
	bans map[string]decision
	tags []string
}

// parseProject reads a project's file: <name> ban <instead>, or tag <name>.
func parseProject(text string) (project, error) {
	out := project{bans: map[string]decision{}}
	n := 0
	for line := range strings.Lines(text) {
		n++
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || strings.HasPrefix(f[0], "#"):
		case len(f) == 2 && f[0] == "tag":
			out.tags = append(out.tags, f[1])
		case len(f) >= 3 && f[1] == ban && strings.TrimSuffix(f[0], ".*") != "unread":
			out.bans[f[0]] = decision{name: f[0], kind: ban, text: strings.Join(f[2:], " ")}
		default:
			return project{}, fmt.Errorf("line %d: %q is no <name> ban <instead> and no tag <name>", n, strings.TrimSpace(line))
		}
	}
	return out, nil
}

// readProject is the project file rel, named from the root of the repository that holds dir.
func readProject(ctx context.Context, dir, rel string) (project, error) {
	r, err := openRepository(ctx, dir)
	if err != nil {
		return project{}, err
	}
	text, err := r.now(rel)
	if err != nil {
		return project{}, err
	}
	if text == nil {
		return project{}, fmt.Errorf("the project's file %s is not there", rel)
	}
	out, err := parseProject(string(text))
	if err != nil {
		return project{}, fmt.Errorf("%s: %w", rel, err)
	}
	return out, nil
}

// over is ds with the project's bans, which stand over hatch's allow and report, by name or by
// package; a call hatch bans already keeps hatch's line. One hatch bans in test files alone keeps it
// there and takes the project's everywhere else.
func (p project) over(ds map[string]decision) map[string]decision {
	out := maps.Clone(ds)
	put := func(name string, d decision) {
		switch was := out[name]; was.kind {
		case ban:
		case banInTests:
			was.elsewhere, was.elsewhereRed = d.text, true
			out[name] = was
		default:
			d.name, d.was = name, was.kind
			out[name] = d
		}
	}
	for name, d := range p.bans {
		put(name, d)
	}
	for name := range ds {
		path, _ := census.Split(name)
		if d, ok := p.bans[path+".*"]; ok {
			put(name, d)
		}
	}
	return out
}

// isProject is whether text reads as a project's file with a ban.
func isProject(text []byte) bool {
	p, err := parseProject(string(text))
	return err == nil && len(p.bans) > 0
}

// redAlready says whether hatch's own decisions refuse k's id in k's file with no ban of a
// project's: banned, banned in a test file, or undecided.
func redAlready(c *census.Census, hatch map[string]decision) func(k fall.Key) bool {
	open := undecided(c, hatch)
	return func(k fall.Key) bool {
		path, _ := census.Split(k.ID)
		kind := cmp.Or(hatch[k.ID], hatch[path+".*"]).kind
		return kind == ban || kind == banInTests && strings.HasSuffix(k.File, "_test.go") || open[k.ID] != ""
	}
}

// door is open for a use of an identifier the project bans now and did not ban before, that was not
// red without its ban.
func (p project) door(before project, red func(k fall.Key) bool) fall.Door {
	return func(k fall.Key) (string, bool) {
		path, _ := census.Split(k.ID)
		banned := func(q project) bool { return q.bans[k.ID].kind == ban || q.bans[path+".*"].kind == ban }
		return "banned by the project's own file", banned(p) && !banned(before) && !red(k)
	}
}
