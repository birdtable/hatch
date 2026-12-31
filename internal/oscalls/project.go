package oscalls

import (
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
		case len(f) >= 3 && f[1] == ban:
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

// over is ds with the project's bans; a call hatch bans already keeps hatch's line.
func (p project) over(ds map[string]decision) map[string]decision {
	out := maps.Clone(ds)
	for name, d := range p.bans {
		if out[name].kind != ban {
			out[name] = d
		}
	}
	return out
}

// door is open for an identifier the project bans now and did not ban before.
func (p project) door(before project) fall.Door {
	return func(id string) (string, bool) {
		path, _ := census.Split(id)
		banned := func(q project) bool { return q.bans[id].kind == ban || q.bans[path+".*"].kind == ban }
		return "banned by the project's own file", banned(p) && !banned(before)
	}
}
