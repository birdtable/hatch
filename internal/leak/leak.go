// Package leak is the leak tier of a push: what a library's pre-push task runs in place of its tests. It
// guards what leaves, and tests nothing. It reads the pushed range from HATCH_HOOK_REFS, which hatch hook
// pre-push gives the task, and runs these steps in order, each printing one line, the first refusal ending
// the run:
//
//	hooks        a change under hooks/ is refused, unless HATCH_ALLOW_HOOKS=1 allows it and names the files; a
//	             file equal to the base ref's, as last fetched, is left out and named
//	public-text  the lines, paths and commit messages and identities the range adds, against the shared
//	             patterns.json (home path, email, decision id, session link, agent name, private tracker)
//	names        the same reading against the private-names list the --names-list-env variable names, one
//	             regular expression a line, read without case; a name never prints
//	secrets      hatch secrets over the range, with the gitleaks that tools/gitleaks.mod pins and, when the
//	             base ref holds a root .gitleaks.toml, that file from the base ref as its --config
//	build        go build and go vet of the packages the range changes, on this system
//
// A first push, to a repository whose origin holds no ref (asked with git ls-remote when the base ref names no
// commit, every pushed ref being new), has no range: each step reads everything reachable from the pushed commit,
// every hooks file is new, and secrets scans that whole history with hatch's own gitleaks pin and default rules,
// obeying no config of the push. The report says so. Any other ref with no merge base is refused.
//
// Built on: the standard library, internal/gitrun, internal/secrets, github.com/dlclark/regexp2
// (ECMAScript mode, for the lookbehind the shared patterns use) and go-proc's proc.Run.
// Adds: the pushed range, the changed packages, and the refusal of anything it cannot read: no variable, a base
// that is no commit, a pushed commit that is not the run's HEAD, and a pattern that runs past its time are exit 2,
// never a pass.
// Configured by: the caller, in the flags of the Taskfile's line, and the variables the hook keeps.
package leak

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/secrets"
)

// RefsVar is the variable the pushed refs come in; the hook's own name for it.
const RefsVar = "HATCH_HOOK_REFS"

// AllowHooksVar allows a change under hooks/ at one push, when the person sets it to 1.
const AllowHooksVar = "HATCH_ALLOW_HOOKS"

const usage = `usage: hatch leak --names-list-env <VAR> [--base-ref <ref>] [--timeout <duration>]
  --names-list-env  the variable that holds the absolute path of the private-names list. Required: a
                    variable that is unset, or a list that cannot be read, is exit 2. Nothing of the list prints.
  --base-ref        the ref a new branch is measured from (refs/remotes/origin/main by default)
  --timeout         how long each program run may take (30m by default)

hatch leak runs at a push, from the pre-push task, and reads the pushed refs from HATCH_HOOK_REFS, or, with it unset, checks HEAD against its merge base with --base-ref. It runs the
hooks, public-text, names, secrets and build steps and prints one line for each. A change under hooks/ is
refused unless HATCH_ALLOW_HOOKS=1 is set on the push, and then the files it allowed are printed. A hooks
file whose mode and content equal the base ref's, as last fetched, is left out and named; with a base ref
that is no commit, a push that lists a hooks file is exit 2.
A first push (the base ref left at its default and naming no commit, every pushed ref new, and git ls-remote
origin listing no ref) reads every commit reachable from the pushed commit through every step, lists every hooks
file as new, and scans with hatch's own gitleaks pin and default rules, obeying no config of the push.
exit codes: 0 nothing leaks, 1 a step refused, 2 a usage error or a check that could not run
`

const (
	exitOK      = 0
	exitRefused = 1
	exitError   = 2
	zeros       = "0000000000000000000000000000000000000000"
)

// span is one pushed ref's range.
// A span is a pushed range. tags holds the text of each annotated tag object the push names for it (a tag of a
// tag included), which no commit of the range carries.
type span struct {
	base, head string
	ref        string // the remote ref name the push publishes
	tags       []string
}

type runner struct {
	ctx     context.Context
	git     gitrun.Git
	top     string
	environ []string
	stdout  io.Writer
	stderr  io.Writer
	timeout time.Duration
	baseRef string // the ref the gitleaks pin is read from: the armed one, never the pushed tree
	first   bool   // a first push to an empty origin: no base ref, and the whole history is read
}

// Run runs hatch leak in dir with environ, as the pre-push task, and returns its exit code.
func Run(ctx context.Context, dir string, environ, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("leak", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var listVar, baseRef string
	timeout := 30 * time.Minute
	fl.StringVar(&listVar, "names-list-env", "", "")
	fl.StringVar(&baseRef, "base-ref", "refs/remotes/origin/main", "")
	fl.DurationVar(&timeout, "timeout", timeout, "")
	if err := fl.Parse(args); err != nil || fl.NArg() != 0 || listVar == "" || timeout <= 0 {
		if err == nil {
			err = errors.New("--names-list-env is required, and --timeout more than zero, and no argument follows")
		}
		fmt.Fprintln(stderr, "hatch leak:", err)
		io.WriteString(stderr, usage)
		return exitError
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "hatch leak: "+format+"\n", a...)
		return exitError
	}
	gp, err := gitrun.Find()
	if err != nil {
		return fail("%v", err)
	}
	r := &runner{ctx: ctx, git: gitrun.Git{Path: gp, Timeout: timeout, MaxOutput: 1 << 28}, environ: environ, stdout: stdout, stderr: stderr, timeout: timeout, baseRef: baseRef}
	if r.top, err = r.git.Top(ctx, dir); err != nil {
		return fail("the work tree's top cannot be read: %v", gitrun.Bare(err))
	}
	list := value(environ, listVar)
	if list == "" {
		return fail("%s is not set: the private-names list is required", listVar)
	}
	refs := value(environ, RefsVar)
	unnamed := false
	if refs == "" {
		// No pushed refs (a hook that runs the task directly): the range is HEAD against its merge base with
		// --base-ref, the same as a new ref's. A range that cannot be resolved is exit 2 in spans.
		head, err := r.git.Out(ctx, r.top, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return fail("%s is not set and HEAD is no commit: %v", RefsVar, gitrun.Bare(err))
		}
		refs = strings.TrimSpace(head) + ":" + strings.Repeat("0", 40)
		unnamed = true
	}
	spans, head, err := r.spans(refs, baseRef, unnamed)
	if err != nil {
		return fail("%v", err)
	}
	if r.first {
		fmt.Fprintln(stdout, firstNote)
	}
	for _, step := range []struct {
		name string
		run  func(*runner, []span, string, string) (int, string)
	}{{"hooks", (*runner).hooks}, {"public-text", (*runner).publicText}, {"names", (*runner).names}, {"secrets", (*runner).secrets}, {"build", (*runner).build}} {
		code, line := step.run(r, spans, head, list)
		if code != exitOK {
			fmt.Fprintf(stderr, "hatch leak: %s: %s\n", step.name, line)
			if code == exitRefused {
				fmt.Fprintf(stdout, "hatch leak: %s refused\n", step.name)
			}
			return code
		}
		fmt.Fprintf(stdout, "hatch leak: %s ok%s\n", step.name, line)
	}
	fmt.Fprintf(stdout, "hatch leak: %d refs, no test, race, vulnerability or lint step run\n", len(spans))
	return exitOK
}

// value is the last value of name in environ, "" when it holds none.
func value(environ []string, name string) string {
	v := ""
	for _, kv := range environ {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

// allNew says whether every entry of refs pushes a ref the remote does not hold: its remote sha is all zeros.
func allNew(refs string) bool {
	for _, pair := range strings.Split(refs, ",") {
		_, rest, _ := strings.Cut(pair, ":")
		remote, _, _ := strings.Cut(rest, ":")
		if !full(remote) || strings.Trim(remote, "0") != "" {
			return false
		}
	}
	return true
}

// spans reads the pairs of RefsVar into ranges. A new ref's base is the merge base with baseRef, or on a first
// push the empty tree. Every
// pushed commit must be the run's HEAD, which is what names and secrets read; anything else is refused.
// With unnamed, no ref is pushed and each entry is two shas: there is no name to read.
func (r *runner) spans(refs, baseRef string, unnamed bool) ([]span, string, error) {
	headOut, err := r.git.Out(r.ctx, r.top, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return nil, "", fmt.Errorf("HEAD is no commit: %v", gitrun.Bare(err))
	}
	head := strings.TrimSpace(headOut)
	empty := ""
	if allNew(refs) {
		if r.first, err = r.emptyOrigin(); err != nil {
			return nil, "", err
		}
		if r.first {
			if empty, err = r.emptyBase(); err != nil {
				return nil, "", err
			}
		}
	}
	var out []span
	for _, pair := range strings.Split(refs, ",") {
		l, rest, ok := strings.Cut(pair, ":")
		remote, enc, ok2 := strings.Cut(rest, ":")
		if unnamed {
			remote, ok2 = rest, true
		}
		if !ok || !ok2 || !full(l) || !full(remote) {
			return nil, "", fmt.Errorf("%s holds an entry that is not <sha>:<sha>:<hex of the ref name>", RefsVar)
		}
		name := ""
		if !unnamed {
			var err error
			if name, err = refName(enc); err != nil {
				return nil, "", err
			}
		}
		// An annotated tag is pushed as its tag object: the commit it names is what is pushed.
		peeled, err := r.git.Out(r.ctx, r.top, "rev-parse", "--verify", "--quiet", l+"^{commit}")
		if err != nil {
			return nil, "", errors.New("a pushed object is no commit and names none, so the pushed range is unknown")
		}
		tags, err := r.tagTexts(l)
		if err != nil {
			return nil, "", err
		}
		l = strings.TrimSpace(peeled)
		if l != head {
			return nil, "", errors.New("a pushed commit is not this run's HEAD, so what names and secrets read is not what is pushed")
		}
		base := remote
		if r.first {
			base = empty
		} else if strings.Trim(remote, "0") == "" {
			mb, err := r.git.Out(r.ctx, r.top, "merge-base", l, baseRef)
			if err != nil {
				return nil, "", fmt.Errorf("a new ref has no merge base with %s, so its range is unknown: %v", baseRef, gitrun.Bare(err))
			}
			base = strings.TrimSpace(mb)
		} else if _, err := r.git.Out(r.ctx, r.top, "rev-parse", "--verify", "--quiet", remote+"^{commit}"); err != nil {
			return nil, "", errors.New("the remote's commit is not in this clone, so the pushed range is unknown: fetch first")
		}
		out = append(out, span{base: base, head: l, ref: name, tags: tags})
	}
	return out, head, nil
}

// refName reads the remote ref name a pair carries: lower-case hex of its bytes, not empty, UTF-8, no NUL.
func refName(enc string) (string, error) {
	b, err := hex.DecodeString(enc)
	if err != nil || enc != hex.EncodeToString(b) || len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", fmt.Errorf("%s holds a ref name that is not lower-case hex of a non-empty UTF-8 name", RefsVar)
	}
	return string(b), nil
}

func full(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// hooks refuses a change under hooks/, unless the person allowed it. A path the range lists is left out when
// its tree entry (mode and object id) at the pushed head equals the base ref's, which is what the armed hooks
// are, and was read when it landed there; it is judged at each span's own head, so a path is left out
// only when it is equal at every head that lists it. A path that differs is refused as before. On a first push
// there is nothing to be equal to, so every hooks file differs.
func (r *runner) hooks(spans []span, _, _ string) (int, string) {
	var listed, differing []string
	baseChecked := false
	for _, s := range spans {
		out, err := r.git.Out(r.ctx, r.top, "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", s.base, s.head, "--", "hooks/")
		if err != nil {
			return exitError, fmt.Sprintf("the range's hooks/ cannot be read: %v", gitrun.Bare(err))
		}
		for _, f := range strings.Split(out, "\x00") {
			if f == "" {
				continue
			}
			if !slices.Contains(listed, f) {
				listed = append(listed, f)
			}
			if r.first {
				if !slices.Contains(differing, f) {
					differing = append(differing, f)
				}
				continue
			}
			if !baseChecked {
				if _, err := r.git.Out(r.ctx, r.top, "rev-parse", "--verify", "--quiet", r.baseRef+"^{commit}"); err != nil {
					return exitError, fmt.Sprintf("%s is no commit, so a hooks file cannot be compared with it: fetch first", r.baseRef)
				}
				baseChecked = true
			}
			if slices.Contains(differing, f) {
				continue
			}
			want, err := r.entry(r.baseRef, f)
			if err != nil {
				return exitError, err.Error()
			}
			got, err := r.entry(s.head, f)
			if err != nil {
				return exitError, err.Error()
			}
			if got != want {
				differing = append(differing, f)
			}
		}
	}
	if len(listed) == 0 {
		return exitOK, ""
	}
	sort.Strings(listed)
	sort.Strings(differing)
	var equal []string
	for _, f := range listed {
		if !slices.Contains(differing, f) {
			equal = append(equal, f)
		}
	}
	note := ""
	if len(equal) > 0 {
		note = "; left out as equal to " + strings.TrimPrefix(r.baseRef, "refs/remotes/") + ": " + strings.Join(equal, ", ")
	}
	if len(differing) == 0 {
		return exitOK, ", nothing under hooks/ differs from the base ref" + note
	}
	list := strings.Join(differing, ", ")
	if value(r.environ, AllowHooksVar) == "1" {
		return exitOK, ", " + AllowHooksVar + "=1 allowed " + list + note
	}
	verb := "the push changes "
	if r.first {
		verb = "the first push adds "
	}
	return exitRefused, verb + list + "; set " + AllowHooksVar + "=1 on the push only when your lead authorized it" + note
}

// entry is the tree entry of path at rev: its mode and object id, or "" when the path is absent there. The
// path is read as a literal pathspec and the entry is used only when its name is the path byte for byte; any
// other answer (a second entry, another name) is an error, never equal.
func (r *runner) entry(rev, p string) (string, error) {
	out, err := r.git.Out(r.ctx, r.top, "ls-tree", "-z", rev, "--", ":(literal)"+p)
	if err != nil {
		return "", fmt.Errorf("%s at %s cannot be read: %v", p, rev, gitrun.Bare(err))
	}
	if out == "" {
		return "", nil
	}
	rec := strings.TrimSuffix(out, "\x00")
	meta, name, ok := strings.Cut(rec, "\t")
	if !ok || strings.Contains(rec, "\x00") || name != p {
		return "", fmt.Errorf("%s at %s is read as an entry other than itself", p, rev)
	}
	return meta, nil
}

// publicText reads the text the range would publish against the shared patterns.
func (r *runner) publicText(spans []span, _, _ string) (int, string) {
	classes, err := loadClasses(patternsJSON)
	if err != nil {
		return exitError, err.Error()
	}
	return r.scanRange(classes, spans)
}

// scanRange reads what each range adds, its paths, lines, commit messages and identities, against classes,
// and refuses on a hit. A hit prints its place and what it is, never the text.
func (r *runner) scanRange(classes []class, spans []span) (int, string) {
	var found []string
	nfiles, ncommits := 0, 0
	for si, s := range spans {
		changes, err := r.changes(s)
		if err != nil {
			return exitError, err.Error()
		}
		for _, c := range changes {
			n, hits, err := r.scanChange(classes, c)
			if err != nil {
				return exitError, err.Error()
			}
			nfiles += n
			found = append(found, hits...)
		}
		// The name the push publishes for this ref, read as a commit message is: its place, never its text.
		nameHits, err := scan(classes, s.ref)
		if err != nil {
			return exitError, err.Error()
		}
		for _, h := range nameHits {
			found = append(found, fmt.Sprintf("the pushed ref name %d: %s", si+1, h.cls.what))
		}
		for i, text := range s.tags {
			for n, line := range strings.Split(text, "\n") {
				hs, err := scan(classes, line)
				if err != nil {
					return exitError, err.Error()
				}
				for _, h := range hs {
					found = append(found, fmt.Sprintf("the pushed tag object %d, line %d: %s", i+1, n+1, h.cls.what))
				}
			}
		}
		commits := s.base + ".." + s.head
		if r.first {
			commits = s.head
		}
		log, err := r.git.Out(r.ctx, r.top, "log", "-z", "--no-show-signature", "--format=%H%n%an <%ae>%n%cn <%ce>%n%B", commits)
		if err != nil {
			return exitError, fmt.Sprintf("the range's commits cannot be read: %v", gitrun.Bare(err))
		}
		for _, rec := range strings.Split(log, "\x00") {
			if rec == "" {
				continue
			}
			parts := strings.SplitN(rec, "\n", 4)
			if len(parts) < 3 || !full(parts[0]) {
				return exitError, "git log wrote a record the check cannot read"
			}
			ncommits++
			msg := ""
			if len(parts) == 4 {
				msg = parts[3]
			}
			for _, t := range []struct{ place, text string }{{"author", parts[1]}, {"committer", parts[2]}, {"message", msg}} {
				hs, err := scan(classes, t.text)
				if err != nil {
					return exitError, err.Error()
				}
				for _, h := range hs {
					found = append(found, fmt.Sprintf("commit %s, %s line %d: %s", parts[0], t.place, h.line, h.cls.what))
				}
			}
		}
	}
	if len(found) > 0 {
		return exitRefused, fmt.Sprintf("%d hits, none of them printed:\n  %s", len(found), strings.Join(found, "\n  "))
	}
	return exitOK, fmt.Sprintf(", %d files and %d commits", nfiles, ncommits)
}

// scanChange reads the paths and lines one diff adds against classes, and returns how many files it read and its
// hits, each by its place and what it is.
func (r *runner) scanChange(classes []class, c change) (int, []string, error) {
	diff, err := r.git.Out(r.ctx, r.top, "-c", "core.quotePath=false", "diff", "--text", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=0", "-M", c.base, c.head)
	if err != nil {
		return 0, nil, fmt.Errorf("the range's diff cannot be read: %v", gitrun.Bare(err))
	}
	files, hits, err := scanDiff(classes, diff)
	if err != nil {
		return 0, nil, err
	}
	// git prints no ---, +++ or rename line for an empty file, so scanDiff never sees its path: read the
	// paths the range changes by name too, and scan each the diff did not show.
	paths, err := r.git.Out(r.ctx, r.top, "-c", "core.quotePath=false", "diff", "--name-only", "-z", "--no-ext-diff", "--diff-filter=d", "-M", c.base, c.head)
	if err != nil {
		return 0, nil, fmt.Errorf("the range's paths cannot be read: %v", gitrun.Bare(err))
	}
	for _, p := range strings.Split(paths, "\x00") {
		if p == "" || slices.Contains(files, p) {
			continue
		}
		hs, err := scan(classes, p)
		if err != nil {
			return 0, nil, err
		}
		files = append(files, p)
		for _, h := range hs {
			hits = append(hits, placed{len(files) - 1, 0, h.cls})
		}
	}
	named := map[int]bool{}
	for _, h := range hits {
		if h.line == 0 {
			named[h.file] = true
		}
	}
	var found []string
	for _, h := range hits {
		switch {
		case h.line == 0:
			found = append(found, fmt.Sprintf("%sthe path of file %d of the diff: %s", c.where, h.file+1, h.cls.what))
		case named[h.file]:
			found = append(found, fmt.Sprintf("%sfile %d of the diff, line %d: %s", c.where, h.file+1, h.line, h.cls.what))
		default:
			found = append(found, fmt.Sprintf("%s%s, line %d: %s", c.where, files[h.file], h.line, h.cls.what))
		}
	}
	return len(files), found, nil
}

// names reads what each range adds against the private-names list the caller's variable names, in the list's
// own format: one regular expression a line, read without case, as the fleet's names.mjs reads it.
func (r *runner) names(spans []span, _, list string) (int, string) {
	classes, err := loadNames(list, r.top)
	if err != nil {
		return exitError, err.Error()
	}
	return r.scanRange(classes, spans)
}

// secrets runs hatch secrets over each range, with the gitleaks tools/gitleaks.mod pins, built on first use. When the
// base ref holds a root .gitleaks.toml it is the scan's --config, so a repository's own rules and allow-list apply.
func (r *runner) secrets(spans []span, _, _ string) (int, string) {
	bin, err := r.gitleaks()
	if err != nil {
		return exitError, err.Error()
	}
	code, line := r.scan(spans, bin)
	if code == exitOK && r.first {
		line = ", first-push rules"
	}
	return code, line
}

// scan runs hatch secrets over each range with the gitleaks at bin.
func (r *runner) scan(spans []span, bin string) (int, string) {
	dir, err := os.MkdirTemp("", "hatch-leak-config-")
	if err != nil {
		return exitError, err.Error()
	}
	defer func() { _ = os.RemoveAll(dir) }()
	config, err := r.scanConfig(dir)
	if err != nil {
		return exitError, err.Error()
	}
	for _, s := range spans {
		var out, errs bytes.Buffer
		// A first push has no base: the scan is the whole history of the pushed commit, every root included.
		mode, rng := "--range", s.base+".."+s.head
		if r.first {
			mode, rng = "--ref", s.head
		}
		args := []string{mode, rng, "--gitleaks", bin, "--dir", r.top, "--timeout", r.timeout.String()}
		if config != "" {
			args = append(args, "--config", config)
		}
		switch code := secrets.Run(r.ctx, args, &out, &errs); code {
		case 0:
		case 1:
			return exitRefused, redReason(out.String(), errs.String())
		default:
			return exitError, strings.TrimSpace(errs.String())
		}
	}
	return exitOK, ""
}

// redReason is why hatch secrets was red: the first line it wrote to stderr, where it keeps its reason, or its
// stdout when stderr is empty.
func redReason(stdout, stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return strings.TrimSpace(stdout)
}

// baseConfig writes the base ref's root .gitleaks.toml into dir and returns its path, or "" when the ref holds none.
// It is read from the ref's objects as a blob, never from the work tree or the pushed range, so a push cannot
// loosen its own scan.
func (r *runner) baseConfig(dir string) (string, error) {
	if res, err := r.git.Run(r.ctx, r.top, "cat-file", "-e", r.baseRef+":.gitleaks.toml"); err != nil || res.Code != 0 {
		return "", nil
	}
	res, err := r.git.Run(r.ctx, r.top, "cat-file", "blob", r.baseRef+":.gitleaks.toml")
	if err != nil || res.Code != 0 {
		return "", fmt.Errorf("%s has a .gitleaks.toml that cannot be read", r.baseRef)
	}
	p := filepath.Join(dir, "gitleaks.toml")
	if err := os.WriteFile(p, res.Stdout, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// gitleaks is the path of the program the base ref's tools/gitleaks.mod pins: go builds it on first use and keeps
// it in its cache. The pin is read from the base ref's objects, never the pushed tree, so a branch that edits
// tools/gitleaks.mod and its sum is still scanned by the ref's gitleaks. On a first push it is hatch's own.
func (r *runner) gitleaks() (string, error) {
	dir, err := os.MkdirTemp("", "hatch-leak-gitleaks-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if r.first {
		err = ownPin(dir)
	} else {
		_, err = r.pinFrom(dir)
	}
	if err != nil {
		return "", err
	}
	// The pin is the module of a folder of its own, so no file of the pushed tree is read: a vendor/ there is
	// not built as gitleaks. GOWORK is off and GOFLAGS is -mod=readonly whatever the caller set.
	res, err := r.goRunIn(dir, []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}, "tool", "-n", "gitleaks")
	if err != nil {
		return "", fmt.Errorf("the pinned gitleaks could not be built: %w: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	bin := strings.TrimSpace(string(res.Stdout))
	if bin == "" || strings.ContainsAny(bin, "\r\n") || !filepath.IsAbs(bin) {
		return "", errors.New("go tool -n named no program for the pinned gitleaks")
	}
	return bin, nil
}

// moduleOf is the folder, slash-separated and relative to the tree's top, of the module a folder belongs to: the
// nearest folder at or above it that holds a go.mod, never above the top. A tree with no go.mod up to the top gives
// the top ("."), where go says so itself.
func (r *runner) moduleOf(dir string) string {
	for dir != "." && dir != "/" && dir != "" {
		if st, err := os.Stat(filepath.Join(r.top, filepath.FromSlash(dir), "go.mod")); err == nil && st.Mode().IsRegular() {
			return dir
		}
		dir = path.Dir(dir)
	}
	return "."
}

// modPkgs is what one module's run builds: every package of it, or the folders the ranges change in it.
type modPkgs struct {
	all  bool
	dirs map[string]bool
}

// build runs go build and go vet over the packages the ranges change, once for each module they change, in the
// module's own folder with GOWORK=off and -mod=readonly, so a nested module (a folder with a go.mod of its own,
// which is not a package of the root module) resolves from its own go.mod and go.sum.
func (r *runner) build(spans []span, _, _ string) (int, string) {
	mods := map[string]*modPkgs{}
	of := func(m string) *modPkgs {
		if mods[m] == nil {
			mods[m] = &modPkgs{dirs: map[string]bool{}}
		}
		return mods[m]
	}
	for _, s := range spans {
		out, err := r.git.Out(r.ctx, r.top, "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--diff-filter=ACMRT", s.base, s.head)
		if err != nil {
			return exitError, fmt.Sprintf("the range's files cannot be read: %v", gitrun.Bare(err))
		}
		for _, f := range strings.Split(out, "\x00") {
			switch base := path.Base(f); {
			case f == "":
			case base == "go.mod" || base == "go.sum":
				of(r.moduleOf(path.Dir(f))).all = true
			case base == "go.work" || base == "go.work.sum" || strings.HasPrefix(f, "tools/") && strings.HasSuffix(f, ".mod"):
				of(".").all = true
			case strings.HasSuffix(f, ".go"):
				d := path.Dir(f)
				if st, err := os.Stat(filepath.Join(r.top, filepath.FromSlash(d))); err != nil || !st.IsDir() {
					continue
				}
				of(r.moduleOf(d)).dirs[d] = true
			}
		}
	}
	names := make([]string, 0, len(mods))
	for m := range mods {
		names = append(names, m)
	}
	sort.Strings(names)
	total := 0
	for _, m := range names {
		var pkgs, built []string
		if mods[m].all {
			pkgs = []string{"./..."}
			built = pkgs
		} else {
			for d := range mods[m].dirs {
				rel := "./" + d
				if d == m {
					rel = "."
				} else if m != "." {
					rel = "./" + strings.TrimPrefix(d, m+"/")
				}
				src, tests, err := r.filesOf(m, rel)
				if err != nil {
					return exitError, "go list" + moduleWhere(m) + ": " + err.Error()
				}
				if src || tests {
					pkgs = append(pkgs, rel)
				}
				if src {
					built = append(built, rel)
				}
			}
			sort.Strings(pkgs)
			sort.Strings(built)
		}
		total += len(pkgs)
		for _, verb := range []string{"build", "vet"} {
			use := pkgs
			if verb == "build" {
				use = built
			}
			if len(use) == 0 {
				continue
			}
			args := []string{"-C", filepath.Join(r.top, filepath.FromSlash(m)), verb}
			if verb == "build" && len(use) == 1 {
				main, err := r.oneMain(m, use[0])
				if err != nil {
					return exitError, "go list" + moduleWhere(m) + ": " + err.Error()
				}
				if main {
					// go build writes a lone main package's program into the module's folder, so it goes to a
					// folder of the step's own, removed when the step returns.
					out, err := os.MkdirTemp("", "hatch-leak-build-")
					if err != nil {
						return exitError, err.Error()
					}
					defer func() { _ = os.RemoveAll(out) }()
					args = append(args, "-o", filepath.Join(out, "program"))
				}
			}
			res, err := r.goRunIn(r.top, []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}, append(args, use...)...)
			if err == nil {
				continue
			}
			where := moduleWhere(m)
			text := strings.TrimSpace(string(res.Stdout) + string(res.Stderr))
			if text == "" {
				text = err.Error()
			}
			var ended proc.Ended
			if errors.As(err, &ended) || res.Code == 0 {
				return exitError, "go " + verb + where + ": " + err.Error()
			}
			return exitRefused, "go " + verb + " refused" + where + ":\n" + text
		}
	}
	if total == 0 {
		return exitOK, ", no Go package changed"
	}
	return exitOK, fmt.Sprintf(", go build and go vet of %d packages in modules %s", total, strings.Join(names, ", "))
}

// oneMain says whether pattern, in module m, names one package go build would build and that package is a main one.
// A package with no non-test file for this system is none, as go build leaves it out.
func (r *runner) oneMain(m, pattern string) (bool, error) {
	res, err := r.goRunIn(r.top, []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}, "-C", filepath.Join(r.top, filepath.FromSlash(m)), "list", "-e", "-f", "{{if or .GoFiles .CgoFiles}}{{.Name}}{{end}}", pattern)
	if err != nil {
		return false, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	return slices.Equal(strings.Fields(string(res.Stdout)), []string{"main"}), nil
}

// goRun runs go with args in the tree's top; a non-zero exit is an error, with the result.
func (r *runner) goRun(args ...string) (proc.Result, error) {
	return r.goRunIn(r.top, nil, args...)
}

// goRunIn runs go with args in dir. Each name set in extra replaces the caller's value of it, in any case.
func (r *runner) goRunIn(dir string, extra []string, args ...string) (proc.Result, error) {
	gp, err := goPath()
	if err != nil {
		return proc.Result{}, err
	}
	env := append(os.Environ(), "GOENV=off")
	if len(r.environ) > 0 {
		env = append(slices.Clone(r.environ), "GOENV=off")
	}
	env = slices.DeleteFunc(env, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(extra, func(e string) bool { n, _, _ := strings.Cut(e, "="); return strings.EqualFold(n, k) })
	})
	env = append(env, extra...)
	res, err := proc.Run(r.ctx, ending.Graced(proc.Cmd{Path: gp, Args: args, Dir: dir, Env: env, Timeout: r.timeout, Drain: 10 * time.Second, MaxOutput: 1 << 26}))
	if err == nil && res.Code != 0 {
		verb := args[0]
		if verb == "-C" && len(args) > 2 {
			verb = args[2]
		}
		err = fmt.Errorf("go %s exited %d", verb, res.Code)
	}
	return res, err
}

// pinFrom writes the base ref's tools/gitleaks.mod and tools/gitleaks.sum into dir as go.mod and go.sum, read as
// blobs (no textconv), and returns the go.mod's path. A ref that holds no pin is an error: there is no gitleaks
// to trust.
func (r *runner) pinFrom(dir string) (string, error) {
	for _, name := range []string{"gitleaks.mod", "gitleaks.sum"} {
		res, err := r.git.Run(r.ctx, r.top, "cat-file", "blob", r.baseRef+":tools/"+name)
		if err != nil || res.Code != 0 {
			return "", fmt.Errorf("%s has no tools/%s, so there is no pinned gitleaks to build", r.baseRef, name)
		}
		if err := os.WriteFile(filepath.Join(dir, "go"+filepath.Ext(name)), res.Stdout, 0o600); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "go.mod"), nil
}

// tagTexts is the text of each annotated tag object obj is, and of each tag it names in turn, until a commit: a
// tag's name, tagger and message are published by a push and no commit of the range holds them. A commit is none.
func (r *runner) tagTexts(obj string) ([]string, error) {
	var texts []string
	for range 16 {
		kind, err := r.git.Out(r.ctx, r.top, "cat-file", "-t", obj)
		if err != nil {
			return nil, fmt.Errorf("a pushed object cannot be read: %v", gitrun.Bare(err))
		}
		if strings.TrimSpace(kind) != "tag" {
			return texts, nil
		}
		text, err := r.git.Out(r.ctx, r.top, "cat-file", "tag", obj)
		if err != nil {
			return nil, fmt.Errorf("a pushed tag cannot be read: %v", gitrun.Bare(err))
		}
		texts = append(texts, text)
		first, _, _ := strings.Cut(text, "\n")
		next, ok := strings.CutPrefix(first, "object ")
		if !ok || !full(next) {
			return nil, errors.New("a pushed tag names no object this check can read")
		}
		obj = next
	}
	return nil, errors.New("a pushed tag names tags more than 16 deep")
}

// moduleWhere is " in module <m>" for a nested module and nothing for the top.
func moduleWhere(m string) string {
	if m == "." {
		return ""
	}
	return " in module " + m
}

// filesOf says whether the folder rel of module m holds, for this system, a non-test Go file (src) and a test file
// (tests). go build refuses a folder with no non-test file, and go build and go vet both refuse one whose files are
// all left out by build constraints, so each is run only on a folder that holds files for it.
func (r *runner) filesOf(m, rel string) (src, tests bool, err error) {
	res, err := r.goRunIn(r.top, []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}, "-C", filepath.Join(r.top, filepath.FromSlash(m)), "list", "-e", "-f", "{{len .GoFiles}} {{len .CgoFiles}} {{len .TestGoFiles}} {{len .XTestGoFiles}}", rel)
	if err != nil {
		return false, false, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	var g, c, tg, xt int
	if _, err := fmt.Sscan(string(res.Stdout), &g, &c, &tg, &xt); err != nil {
		return false, false, fmt.Errorf("the files of %s cannot be read: %v", rel, err)
	}
	return g+c > 0, tg+xt > 0, nil
}
