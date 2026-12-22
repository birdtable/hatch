package secrets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
)

// An allowance by path held to one rule, the rule's own or by targetRules, leaves the file read and that rule unrun, so
// no count of bytes shows it. gitleaks says it at trace level alone, a line for each rule and file, and only for a rule
// it would have run: one with no keyword, or with a keyword the text holds. That is its log text and no promise of its,
// so a made-up rule held so is planted first, and a build that does not say it is red. The trace holds text of the
// objects, so it is a run of its own, apart from the checks that read the first run's words, and none of it is shown.

var (
	ruleSkipped = regexp.MustCompile(`(?m)^\S+ TRC skipping file: rule allowlist\b[^\n]*`)
	skippedPath = regexp.MustCompile(`\spath=(\S+)`)
	skippedRule = regexp.MustCompile(`\brule-id=("(?:[^"\\]|\\.)*"|\S+)`)
)

// plantName is the made-up rule, the file it reads and the word it looks for.
const plantName = "hatch-plant"

const plantConfig = "[[rules]]\nid = \"" + plantName + "\"\nregex = '''" + plantName + "'''\nkeywords = [\"" + plantName + "\"]\n[[rules.allowlists]]\npaths = ['''^" + plantName + "$''']\n"

// saysHeld is why this gitleaks cannot be asked which rules it leaves unrun, or "": it is run over a plant.
func (s rulesScan) saysHeld(ctx context.Context) (reason string) {
	dir, err := os.MkdirTemp("", "hatch-secrets-plant-")
	if err != nil {
		return "a plant for gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil && reason == "" {
			reason = "a plant for gitleaks could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	scanned, config := filepath.Join(dir, "scan"), filepath.Join(dir, "plant.toml")
	if err := os.Mkdir(scanned, 0o700); err != nil {
		return "a plant for gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	for file, body := range map[string]string{config: plantConfig, filepath.Join(scanned, plantName): plantName + "\n"} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			return "a plant for gitleaks cannot be made: " + gitrun.Bare(err).Error()
		}
	}
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      s.bin,
		Args:      []string{"dir", "--no-banner", "--no-color", "--log-level", "trace", "--config", config, "."},
		Dir:       scanned,
		Env:       gitenv.Env(proc.Bare()),
		Timeout:   s.timeout,
		MaxOutput: maxOutput,
		Drain:     2 * time.Second,
	})
	if err != nil || res.Code != 0 {
		return "gitleaks did not run to its end over a plant, so a rule an allowance leaves unrun cannot be told"
	}
	if !plantShown(res) {
		return "this gitleaks does not say which rule an allowance by path leaves unrun, so that cannot be checked over the commit and tag objects: run the pinned version"
	}
	return ""
}

// plantShown is whether the trace of res says the plant's rule was left unrun on the plant.
func plantShown(res proc.Result) bool {
	for _, out := range [][]byte{res.Stdout, res.Stderr} {
		for _, line := range ruleSkipped.FindAll(out, -1) {
			path, rule := skippedPath.FindSubmatch(line), skippedRule.FindSubmatch(line)
			if path != nil && rule != nil && filepath.Base(string(path[1])) == plantName && string(rule[1]) == plantName {
				return true
			}
		}
	}
	return false
}

// traced is why the objects scan is red for a second run of gitleaks over the objects, at trace level, or "".
func traced(run func(...string) (proc.Result, error), kinds map[string]string) string {
	res, err := run("--log-level", "trace")
	if err != nil || res.Code != 0 {
		return fmt.Sprintf("gitleaks did not run to its end a second time over the commit and tag objects (exit %d), so a rule it left unrun cannot be told", res.Code)
	}
	return ruleHeld(res, kinds)
}

// ruleHeld is why the objects scan is red for the rules gitleaks left unrun on an object, or "", read from the trace of
// its run over them.
func ruleHeld(res proc.Result, kinds map[string]string) string {
	var named []string
	for _, out := range [][]byte{res.Stdout, res.Stderr} {
		for _, line := range ruleSkipped.FindAll(out, -1) {
			path, rule := skippedPath.FindSubmatch(line), skippedRule.FindSubmatch(line)
			if path == nil || rule == nil || kinds[objectOf(string(path[1]))] == "" {
				return "gitleaks left a rule unrun for an allowance by path, and which rule or object cannot be read"
			}
			id := objectOf(string(path[1]))
			named = append(named, "rule "+plain(strings.Trim(string(rule[1]), `"`))+" on "+kinds[id]+" "+id)
		}
	}
	if len(named) == 0 {
		return ""
	}
	slices.Sort(named)
	named = slices.Compact(named)
	if more := len(named) - maxNamed; more > 0 {
		named = append(named[:maxNamed], "and more")
	}
	return "an allowance by path of one rule, its own or by targetRules, keeps that rule from a commit's or a tag's text, so it is not known to be clean: " + strings.Join(named, "; ")
}

var (
	tableLine = regexp.MustCompile(`^\[`)
	ruleTable = regexp.MustCompile(`(?i)^\[\[[ \t]*rules[ \t]*\]\][ \t]*(#.*)?$`)
	ruleID    = regexp.MustCompile(`(?i)^id[ \t]*=[ \t]*["']+([^"']*)`)
	rulePath  = regexp.MustCompile(`(?i)^path[ \t]*=`)
)

// pathRules is the id of each rule of the config at file that has a path of its own. Such a rule says what files it is
// for and is no allowance, so it is named and not red. It reads the text, as there is no TOML parser here.
func pathRules(file string) ([]string, error) {
	body, err := os.ReadFile(file) //nolint:gosec // G304: the config the caller named, or the base's copy of it
	if err != nil {
		return nil, fmt.Errorf("it cannot be read: %w", gitrun.Bare(err))
	}
	var ids []string
	var id string
	inRule, hasPath := false, false
	end := func() {
		if inRule && hasPath {
			ids = append(ids, id)
		}
		inRule, hasPath, id = false, false, ""
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		text := strings.TrimSpace(line)
		switch {
		case tableLine.MatchString(text):
			end()
			inRule = ruleTable.MatchString(text)
		case inRule && rulePath.MatchString(text):
			hasPath = true
		case inRule:
			if m := ruleID.FindStringSubmatch(text); m != nil {
				id = m[1]
			}
		}
	}
	end()
	return ids, nil
}
