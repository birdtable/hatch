// Package leak is the leak tier of a push: what a library's pre-push task runs in place of its tests. It
// guards what leaves, and tests nothing. It reads the pushed range from HATCH_HOOK_REFS, which hatch hook
// pre-push gives the task, and runs these steps in order, each printing one line, the first that does not pass
// ending the run, which then names the steps after it on a line "not read:". The steps:
//
//	exempt       the pushed head's .hatch-exempt, when it has one: a list that is no regular file or does not parse
//	             is refused. An entry counts from the base ref alone
//	hooks        a change under hooks/ is refused, unless HATCH_ALLOW_HOOKS=1 allows it and names the files; a
//	             file equal to the base ref's, as last fetched, is left out and named. A change that leaves hooks/
//	             at every pushed head as hatch's shim alone (internal/shim), byte for byte and executable, beside a
//	             tools/hatch.mod that pins a release, passes without the variable
//	public-text  the lines, paths and commit messages and identities the range adds, against the shared
//	             patterns.json (home path, email, decision id, session link, agent name, private tracker); a
//	             file .hatch-exempt names at its exact blob id (the base ref's entry)
//	             has its content left out and named
//	             It reads the range's net diff, and each commit of the range as its own change, so a line one commit
//	             adds and a later one removes is read, and refused by that commit's id. The commits read are the ones
//	             neither the ref's sha on the remote nor the base ref reaches. A merge is read
//	             for the lines it adds that no file of any parent holds whole; a root commit over the empty tree. An exemption holds
//	             at a commit only where the file has the exempted blob. Messages and identities are read for each
//	             commit of the range, and so is every header of its stored object past its tree and parents, a merged
//	             tag's and a signature's among them
//	             Each binary file the range adds or changes (git's rule, attributes of the empty tree) is read raw by blob
//	             id, in the same pieces, under 60 MiB, and kept out of the patch, whose 4 MiB cap a binary would meet; a
//	             binary past 60 MiB is refused by place and size. A root commit of a first push keeps its binary files
//	             in the patch, under the cap, which refuses them and never passes them unread; against patterns.json
//	             they are read there, by line
//	names        the same reading against the private-names list the --names-list-env variable names, one
//	             regular expression a line, read without case; a name never prints. A root commit's binary files are
//	             read raw here, and in a binary file a short match counts in a run of text, after a marker in its
//	             run, or where it fills a field (shortmatch.go)
//	secrets      hatch secrets over the range, with the gitleaks that tools/gitleaks.mod pins and, when the
//	             base ref holds a root .gitleaks.toml, that file from the base ref as its --config
//
// No step builds, vets or tests the pushed packages: that is CI's. The one go run is the secrets step's go tool -n,
// which builds the pinned gitleaks when go's cache does not hold it and names it.
//
// A first push, to a repository whose origin holds no ref (asked with git ls-remote when the base ref names no
// commit, every pushed ref being new), has no range: each step reads everything reachable from the pushed commit,
// every hooks file is new, and secrets scans that whole history with hatch's own gitleaks pin and default rules,
// obeying no config of the push. The report says so. Any other ref with no merge base is refused.
//
// Built on: the standard library, internal/gitrun, internal/secrets, internal/shim, github.com/dlclark/regexp2
// (ECMAScript mode, for the lookbehind the shared patterns use) and go-proc's proc.Run.
// Adds: the pushed range, and the refusal of anything it cannot read: no variable, a base
// that is no commit, a pushed commit that is not the run's HEAD, and a pattern that runs past its time are exit 2,
// never a pass.
// Configured by: the caller, in the flags of the Taskfile's line, and the variables the hook keeps.
package leak

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/secrets"
	"github.com/birdtable/hatch/internal/shim"
)

// RefsVar is the variable the pushed refs come in; the hook's own name for it.
const RefsVar = "HATCH_HOOK_REFS"

// AllowHooksVar allows a change under hooks/ at one push, when the person sets it to 1.
const AllowHooksVar = "HATCH_ALLOW_HOOKS"

// AllowRulesVar lets one push add or change the root .gitleaks.toml, when the person sets it to 1. It is not
// AllowHooksVar, and neither stands for the other.
const AllowRulesVar = "HATCH_ALLOW_LEAK_RULES"

// CapVar is the variable that sets the size cap of the secrets step when no --max-target-megabytes names one: the
// built-in push check of a library on the shim has a fixed argv, so this is its way to another cap, 0 for none.
const CapVar = "HATCH_MAX_TARGET_MEGABYTES"

// defaultCap is the cap the flag starts from: CapVar's value when it is set and not empty, else the default of
// hatch secrets. A value that is no whole number of 0 or more is an error that names the variable.
func defaultCap(environ []string) (int, error) {
	v := value(environ, CapVar)
	if v == "" {
		return secrets.DefaultMaxTargetMegabytes, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return secrets.DefaultMaxTargetMegabytes, fmt.Errorf("%s is %q, not a whole number of megabytes of 0 or more", CapVar, v)
	}
	return n, nil
}

// capFor is the cap of a run: the flag's value when the flag was given, else CapVar's, else the default.
func capFor(flagged bool, flagValue int, environ []string) (int, error) {
	if flagged {
		return flagValue, nil
	}
	return defaultCap(environ)
}

const usage = `usage: hatch leak --names-list-env <VAR> [--base-ref <ref>] [--secrets-config <path>] [--max-target-megabytes <n>] [--gitleaks <path>] [--timeout <duration>]
       hatch leak --names-list-env <VAR> --names-history <commit> [--timeout <duration>]
       hatch leak --warm [--base-ref <ref>] [--gitleaks <path>] [--timeout <duration>]
  --names-history   run the names step alone over every commit the named one reaches, the root included: diffs, paths,
                    messages, identities and headers, and the text of each annotated tag object in the clone whose
                    commit is reached. It is no push check: hooks, public-text and secrets do not run, and
                    .hatch-exempt does not hold. It reads this clone whatever origin holds, fetches nothing and changes
                    nothing. Not read: ref names, the content of submodules, and all that is not in git (issues, pull
                    requests, releases). A shallow clone, a graft file or an object the clone does not hold is exit 2;
                    replace refs are not followed. Every hit is listed, and past 1000 they are counted. Only
                    --names-list-env and --timeout may stand beside it, and HATCH_HOOK_REFS set to anything is exit 2.
  --warm            check nothing: build the pinned gitleaks the secrets step would run, when go's cache lacks it
  --gitleaks        run this gitleaks and build none. It is a path, never looked up on PATH, and no pushed commit may
                    track it. It runs only when its build info, read without running it, says it is the tool of
                    the --base-ref's tools/gitleaks.mod (on a first push, of hatch's own pin) at exactly that
                    version, with the sum the pin's tools/gitleaks.sum gives it and no module or dependency
                    replaced; anything else is exit 2. On Windows the name ends in .exe. Build info is what a
                    file says of itself:
                    whoever sets the command is trusted with the path
  --secrets-config  a file of the work tree, a slash path below its top, that the secrets step reads as its rules in
                    place of the root .gitleaks.toml. The file is read from the --base-ref
                    ref for every range (never the pushed copy, nor the range's own base): one that is a link, or under a link,
                    or that the ref holds as no regular file, or whose [extend] holds more than useDefault, or whose name holds
                    gitleaks.toml, is exit 2. A first push has no base ref and obeys no config of the push, so the flag does not
                    change it.
  --max-target-megabytes
                    the size cap passed to gitleaks (default 10, hatch secrets's own, or the value of HATCH_MAX_TARGET_MEGABYTES
                    when that is set, which is how a library on the shim, whose push check has no flags, sets it; 0 is no cap).
                    gitleaks skips a file of at least n+1 MB and says nothing of it, so the secrets step names each file it
                    skips with its size, on stdout, and refuses the push: a push of such a file raises the cap, or sets 0
  --names-list-env  the variable that holds the absolute path of the private-names list. Required: a
                    variable that is unset, or a list that cannot be read, is exit 2. Nothing of the list prints.
  --base-ref        the ref a new branch is measured from (refs/remotes/origin/main by default)
  --timeout         how long each program run may take (30m by default)

hatch leak runs at a push, from the pre-push task, and reads the pushed refs from HATCH_HOOK_REFS, or, with it unset, checks HEAD against its merge base with --base-ref. It runs the
exempt, hooks, public-text, names and secrets steps and prints one line for each. A step that does not pass ends
the run, and the steps after it are named on a line "not read:". The names line counts the list's entries. A change under hooks/ is
refused unless HATCH_ALLOW_HOOKS=1 is set on the push, and then the files it allowed are printed. A hooks
file whose mode and content equal the base ref's, as last fetched, is left out and named; with a base ref
that is no commit, a push that lists a hooks file is exit 2. A change also passes without the variable when
hooks/ at every pushed head holds hatch's shim alone (hatch hook shim prints it), as hooks/pre-push with mode
100755, and that head's tools/hatch.mod pins a release of hatch.
A push that adds or changes the root .gitleaks.toml, where the base ref holds that file and no --secrets-config is
given, is scanned by the base ref's rules, and the file's pushed text is scanned apart. With --secrets-config the rules
are that file, and a push that adds or changes the root .gitleaks.toml is refused: delete it, or leave out --secrets-config. Where the base ref holds
none and no --secrets-config is given, such a push is refused unless HATCH_ALLOW_LEAK_RULES=1 is set on it, and is
then scanned by gitleaks' default rules. Under that variable a push that deletes the file is refused. The secrets
step names each rules file a push changes, on a line that starts "hatch secrets: rules changed:".
A base ref's .gitleaks.toml whose [extend] table holds more than useDefault, or that holds the word extend
elsewhere or a \u, \U or \x escape outside a comment line, is exit 2: it could name another file.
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
	tag        string // the tag object the push names, "" when it names a commit
}

type runner struct {
	ctx     context.Context
	git     gitrun.Git
	top     string
	environ []string
	// content is where the commits' own objects are read (contentTop), and borrowed the folder to remove.
	content, borrowed string
	// onNames is set while the names step reads, so a binary file is read against the names list as well.
	onNames       bool
	short         []string // the binary files with matches not counted, since the step began
	stdout        io.Writer
	stderr        io.Writer
	timeout       time.Duration
	baseRef       string // the ref the gitleaks pin is read from: the armed one, never the pushed tree
	secretsConfig string // --secrets-config: a file of the tree (slash path) the secrets step reads as its rules, from the base ref
	capMB         int    // --max-target-megabytes, given to hatch secrets
	// refuseRead is for tests alone, which cannot set go-gitrun's cap: asked the size of a patch go-gitrun has read,
	// true refuses it as past that cap, so that a small change is read in batches. It can only refuse. Nil unless the
	// context holds one under refuseReadKey, which only this package's tests can set.
	refuseRead func(size int) bool
	first      bool // a first push to an empty origin: no base ref, and the whole history is read
	rules      bool // AllowRulesVar is 1: the push may add or change the root .gitleaks.toml
	exempt     struct {
		read bool
		list []exemption
		err  error
	} // the base ref's exemptFile, read once for public-text and names
	lines struct {
		read bool
		list []lineEntry
		err  error
		used map[lineSource]int // the lines each entry let pass the email check, since the step began
	} // the base ref's lineFile, read once, and what it allowed
	empty string             // the empty tree, asked of git once
	idLen int                // the length of an object name, asked of git once
	reads map[string]reading // each change's paths and patch, read once for public-text and names

	dir          string   // where the run was started, which a relative --gitleaks is under
	gitleaksPath string   // --gitleaks: the caller's scanner, checked against the pin and never built
	heads        []string // the pushed commits, which may not track --gitleaks

	namesList string          // the names list's path, "" when the run was given none
	lists     []class         // every list the run has, read at the first path a step would print
	hits      map[string]bool // what hidden found of each path
}

// refuseReadKey is the context key of a test's refuseRead, a func(size int) bool.
type refuseReadKey struct{}

// Run runs hatch leak in dir with environ, as the pre-push task, and returns its exit code.
func Run(ctx context.Context, dir string, environ, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("leak", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var listVar, baseRef, secretsConfig string
	timeout := 30 * time.Minute
	fl.StringVar(&listVar, "names-list-env", "", "")
	fl.StringVar(&secretsConfig, "secrets-config", "", "")
	var warm bool
	fl.BoolVar(&warm, "warm", false, "")
	var lookAt string
	fl.StringVar(&lookAt, "names-history", "", "")
	var gitleaksPath string
	fl.StringVar(&gitleaksPath, "gitleaks", "", "")
	fl.StringVar(&baseRef, "base-ref", "refs/remotes/origin/main", "")
	fl.DurationVar(&timeout, "timeout", timeout, "")
	capMB := secrets.DefaultMaxTargetMegabytes
	fl.IntVar(&capMB, "max-target-megabytes", capMB, "")
	err := fl.Parse(args)
	flagged, unnamedScanner := false, false
	whole, beside := false, false // --names-history, and a flag that may not stand beside it
	fl.Visit(func(f *flag.Flag) {
		whole = whole || f.Name == "names-history"
		beside = beside || !slices.Contains([]string{"names-history", "names-list-env", "timeout"}, f.Name)
		flagged = flagged || f.Name == "max-target-megabytes"
		unnamedScanner = unnamedScanner || f.Name == "gitleaks" && gitleaksPath == ""
	})
	if err == nil && unnamedScanner {
		err = errors.New("--gitleaks names a program's path")
	}
	if err == nil {
		capMB, err = capFor(flagged, capMB, environ)
	}
	if err == nil && capMB < 0 {
		err = errors.New("--max-target-megabytes is not negative")
	}
	if reason := secretsConfigProblem(secretsConfig); err == nil && reason != "" {
		err = errors.New(reason)
	}
	if err == nil && whole {
		err = historyUsage(environ, lookAt, beside)
	}
	if err != nil || fl.NArg() != 0 || (listVar == "" && !warm) || timeout <= 0 {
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
	if whole {
		r := &runner{ctx: ctx, environ: environ, stdout: stdout, stderr: stderr, timeout: timeout}
		return r.namesHistory(dir, listVar, lookAt) //nolint:contextcheck // r holds ctx, as for every step
	}
	g, err := gitrun.OpenLogin(timeout, gitrun.MaxListing)
	if err != nil {
		return fail("%v", err)
	}
	r := &runner{ctx: ctx, git: g, environ: environ, stdout: stdout, stderr: stderr, timeout: timeout, baseRef: baseRef, rules: value(environ, AllowRulesVar) == "1"}
	r.secretsConfig = secretsConfig
	r.capMB = capMB
	if refuse, ok := ctx.Value(refuseReadKey{}).(func(size int) bool); ok {
		r.refuseRead = refuse
	}
	r.dir, r.gitleaksPath = dir, gitleaksPath
	defer r.dropBorrowed()
	if r.top, err = r.git.Top(ctx, dir); err != nil {
		return fail("the work tree's top cannot be read: %v", inWords(err))
	}
	if warm {
		_, err := r.git.Commit(ctx, r.top, baseRef)
		r.first = err != nil
		if head, err := r.git.Commit(ctx, r.top, "HEAD"); err == nil {
			r.heads = []string{head}
		}
		if _, err := r.gitleaks(); err != nil {
			return fail("%v", err)
		}
		return exitOK
	}
	list := value(environ, listVar)
	if list == "" {
		return fail("%s is not set: the private-names list is required", listVar)
	}
	r.namesList = list
	refs := value(environ, RefsVar)
	unnamed := false
	if refs == "" {
		// No pushed refs (a hook that runs the task directly): the range is HEAD against its merge base with
		// --base-ref, the same as a new ref's. A range that cannot be resolved is exit 2 in spans.
		head, err := r.git.Commit(ctx, r.top, "HEAD")
		if err != nil {
			return fail("%s is not set and HEAD is no commit: %v", RefsVar, inWords(err))
		}
		refs = head + ":" + strings.Repeat("0", 40)
		unnamed = true
	}
	spans, head, err := r.spans(refs, baseRef, unnamed)
	if err != nil {
		return fail("%v", err)
	}
	if r.first {
		fmt.Fprintln(stdout, firstNote)
	}
	for _, s := range spans {
		r.heads = append(r.heads, s.head)
	}
	steps := checkSteps()
	for i, step := range steps {
		code, line := step.run(r, spans, head, list)
		if code != exitOK {
			fmt.Fprintf(stderr, "hatch leak: %s: %s\n", step.name, line)
			if code == exitRefused {
				fmt.Fprintf(stdout, "hatch leak: %s refused\n", step.name)
			}
			var unread []string
			for _, later := range steps[i+1:] {
				unread = append(unread, later.name)
			}
			if len(unread) > 0 {
				return say(stdout, code, "hatch leak: not read: %s\n", strings.Join(unread, ", "))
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
	head, err := r.git.Commit(r.ctx, r.top, "HEAD")
	if err != nil {
		return nil, "", fmt.Errorf("HEAD is no commit: %w", inWords(err))
	}
	empty := ""
	if allNew(refs) {
		if r.first, err = r.emptyOrigin(); err != nil {
			return nil, "", fmt.Errorf("whether origin is empty cannot be read: %w", inWords(err))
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
		peeled, err := r.git.Commit(r.ctx, r.top, l)
		if err != nil {
			return nil, "", errors.New("a pushed object is no commit and names none, so the pushed range is unknown")
		}
		tags, err := r.tagTexts(l)
		if err != nil {
			return nil, "", err
		}
		tag := ""
		if len(tags) > 0 {
			tag = l
		}
		l = peeled
		if l != head {
			return nil, "", errors.New("a pushed commit is not this run's HEAD, so what names and secrets read is not what is pushed")
		}
		base := remote
		if r.first {
			base = empty
		} else if strings.Trim(remote, "0") == "" {
			mb, err := r.git.MergeBase(r.ctx, r.top, l, baseRef)
			if err != nil {
				return nil, "", fmt.Errorf("a new ref has no merge base with %s, so its range is unknown: %w", baseRef, inWords(err))
			}
			base = mb
		} else if _, err := r.git.Commit(r.ctx, r.top, remote); err != nil {
			return nil, "", errors.New("the remote's commit is not in this clone, so the pushed range is unknown: fetch first")
		}
		out = append(out, span{base: base, head: l, ref: name, tags: tags, tag: tag})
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
		names, err := r.git.R.Names(r.ctx, r.top, s.base, s.head, gg.NoRenames)
		if err != nil {
			return exitError, "the range's hooks/ cannot be read: " + why(err)
		}
		for _, f := range names {
			if !strings.HasPrefix(f, "hooks/") {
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
				if _, err := r.git.Commit(r.ctx, r.top, r.baseRef); err != nil {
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
	// shown is each listed file as it is printed: by its number where a list hits its path.
	shown := map[string]string{}
	for i, f := range listed {
		hide, err := r.hidden(f)
		if err != nil {
			return exitError, err.Error()
		}
		shown[f] = f
		if hide {
			shown[f] = fmt.Sprintf("file %d under hooks/", i+1)
		}
	}
	var equal []string
	for _, f := range listed {
		if !slices.Contains(differing, f) {
			equal = append(equal, shown[f])
		}
	}
	note := ""
	if len(equal) > 0 {
		note = "; left out as equal to " + strings.TrimPrefix(r.baseRef, "refs/remotes/") + ": " + strings.Join(equal, ", ")
	}
	if len(differing) == 0 {
		return exitOK, ", nothing under hooks/ differs from the base ref" + note
	}
	for i, f := range differing {
		differing[i] = shown[f]
	}
	list := strings.Join(differing, ", ")
	if value(r.environ, AllowHooksVar) == "1" {
		return exitOK, ", " + AllowHooksVar + "=1 allowed " + list + note
	}
	version, err := r.shimmed(spans)
	if err != nil {
		return exitError, err.Error()
	}
	if version != "" {
		return exitOK, ", hooks/ is hatch's shim beside a release pin (" + version + "), so no variable is needed for " + list + note
	}
	verb := "the push changes "
	if r.first {
		verb = "the first push adds "
	}
	return exitRefused, verb + list + "; set " + AllowHooksVar + "=1 on the push only when your lead authorized it" + note
}

// shimmed is the versions of hatch the pushed heads pin, when hooks/ at every one of them is hatch's shim and
// nothing else (this hatch's text, byte for byte, as an executable file) and its tools/hatch.mod pins a release;
// "" when any head is otherwise. The shim runs the pinned hatch, so such a change moves no behaviour but the
// pin's.
func (r *runner) shimmed(spans []span) (string, error) {
	var versions []string
	for _, s := range spans {
		out, err := r.git.Tree(r.ctx, r.top, s.head, "hooks/", true)
		if err != nil {
			return "", fmt.Errorf("the pushed hooks/ cannot be read: %s", why(err))
		}
		meta, name, _ := strings.Cut(strings.TrimSuffix(out, "\x00"), "\t")
		oid, ok := strings.CutPrefix(meta, shim.Mode+" blob ")
		if !ok || name != shim.Path {
			return "", nil
		}
		text, err := r.git.Blob(r.ctx, r.top, oid)
		if err != nil {
			return "", fmt.Errorf("the pushed %s cannot be read: %w", shim.Path, inWords(err))
		}
		if text != shim.Text {
			return "", nil
		}
		pin, err := r.entry(s.head, shim.PinPath)
		if err != nil {
			return "", fmt.Errorf("%s: %w", shim.PinPath, err)
		}
		mode, rest, _ := strings.Cut(pin, " ")
		oid, ok = strings.CutPrefix(rest, "blob ")
		if !ok || (mode != "100644" && mode != "100755") {
			return "", nil
		}
		body, err := r.git.Blob(r.ctx, r.top, oid)
		if err != nil {
			return "", fmt.Errorf("the pushed %s cannot be read: %w", shim.PinPath, inWords(err))
		}
		version, err := shim.CheckPin([]byte(body))
		if err != nil {
			return "", nil
		}
		if !slices.Contains(versions, version) {
			versions = append(versions, version)
		}
	}
	return strings.Join(versions, ", "), nil
}

// entry is the tree entry of path at rev: its mode and object id, or "" when the path is absent there. The
// path is read as a literal pathspec and the entry is used only when its name is the path byte for byte; any
// other answer (a second entry, another name) is an error, never equal.
func (r *runner) entry(rev, p string) (string, error) {
	out, err := r.git.Tree(r.ctx, r.top, rev, ":(literal)"+p, false)
	if err != nil {
		// Neither error holds the path: it can be one the push alone holds, a hit itself. A caller that asks for a
		// fixed file names it.
		return "", fmt.Errorf("an entry at %s cannot be read: %s", rev, why(err))
	}
	if out == "" {
		return "", nil
	}
	rec := strings.TrimSuffix(out, "\x00")
	meta, name, ok := strings.Cut(rec, "\t")
	if !ok || strings.Contains(rec, "\x00") || name != p {
		return "", fmt.Errorf("an entry at %s is read as an entry other than itself", rev)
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

// rewrite is what a refusal over a commit says to do.
const rewrite = "a commit named here has to be rewritten, or the branch started again from the base: a later commit " +
	"that removes the line does not help"

// scanRange reads what each range adds, its paths, lines, commit messages and identities, against classes,
// and refuses on a hit. A hit prints its place and what it is, never the text.
func (r *runner) scanRange(classes []class, spans []span) (int, string) {
	var found []string
	var left []leftOut
	nfiles, ncommits := 0, 0
	for si, s := range spans {
		changes, err := r.changes(s)
		if err != nil {
			return exitError, err.Error()
		}
		for i, c := range changes {
			n, hits, ex, err := r.scanChange(classes, c)
			if err != nil {
				return exitError, err.Error()
			}
			// The report counts the files of the net diff, or of every commit of a first push.
			if i == 0 || r.first {
				nfiles += n
			}
			found = append(found, hits...)
			for _, e := range ex {
				if !slices.Contains(left, e) {
					left = append(left, e)
				}
			}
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
			hits, err := tagHits(classes, fmt.Sprintf("the pushed tag object %d", i+1), text)
			if err != nil {
				return exitError, err.Error()
			}
			found = append(found, hits...)
		}
		base := s.base
		if r.first {
			base = ""
		}
		entries, err := r.git.R.Log(r.ctx, r.top, base, s.head)
		if err != nil {
			return exitError, fmt.Sprintf("the range's commits cannot be read: %v", inWords(err))
		}
		hits, err := r.commitHits(classes, entries)
		if err != nil {
			return exitError, err.Error()
		}
		found = append(found, hits...)
		ncommits += len(entries)
	}
	note := leftOutNote(left) + r.lineNote() + r.shortNote()
	r.lines.used, r.short = nil, nil
	if len(found) > 0 {
		line := fmt.Sprintf("%d hits, none of them printed%s:\n  %s", len(found), note, strings.Join(found, "\n  "))
		if slices.ContainsFunc(found, func(f string) bool { return strings.HasPrefix(f, "commit ") }) {
			line += "\n" + rewrite
		}
		return exitRefused, line
	}
	entries := ""
	if r.onNames {
		entries = fmt.Sprintf(", %d entries", len(classes))
	}
	return exitOK, fmt.Sprintf(", %d files and %d commits%s%s", nfiles, ncommits, entries, note)
}

// tagHits reads each line of an annotated tag object's text, and names a hit by place and line.
func tagHits(classes []class, place, text string) ([]string, error) {
	var found []string
	signed := tagSignature(text)
	for n, line := range strings.Split(text, "\n") {
		hits, err := scan(classes, line)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if !chance(h.cls, signed[n+1]) {
				found = append(found, fmt.Sprintf("%s, line %d: %s", place, n+1, h.cls.what))
			}
		}
	}
	return found, nil
}

// commitHits reads each commit's message, identities and headers. entries are Log's, and the hits are listed
// newest first.
func (r *runner) commitHits(classes []class, entries []gg.LogEntry) ([]string, error) {
	var found []string
	ids := make([]string, len(entries))
	for i, e := range entries {
		if !full(e.ID) {
			return nil, errors.New("git log wrote a record the check cannot read")
		}
		ids[i] = e.ID
	}
	objs, err := r.git.Objects(r.ctx, r.top, "commit", ids)
	if err != nil {
		return nil, fmt.Errorf("%w", inWords(err))
	}
	// Log answers each commit after its parents; the hits are listed newest first, as git log did.
	for i, e := range slices.Backward(entries) {
		read := map[string]map[string]bool{"author": {}, "committer": {}}
		author := e.Author.Name + " <" + e.Author.Email + ">"
		committer := e.Committer.Name + " <" + e.Committer.Email + ">"
		for _, t := range []struct{ place, text string }{{"author", author}, {"committer", committer}, {"message", e.Message}} {
			hs, err := scan(classes, t.text)
			if err != nil {
				return nil, err
			}
			for _, h := range hs {
				found = append(found, fmt.Sprintf("commit %s, %s line %d: %s", e.ID, t.place, h.line, h.cls.what))
				if read[t.place] != nil {
					read[t.place][h.cls.what] = true
				}
			}
		}
		more, err := r.headerHits(classes, e.ID, objs[i], read)
		if err != nil {
			return nil, err
		}
		found = append(found, more...)
	}
	return found, nil
}

// leftOut is a file whose content an exemption left unread: the exemption, and the place the note gives it,
// its path, or its number in the diff when any list of the run hits the path, as a hit's place is.
type leftOut struct {
	e     exemption
	place string
}

// leftOutNote names each file whose content an exemption left unread, by its place, with its blob id, or is ""
// when none was. A path that is a hit is never printed: it would print what the step refuses to print.
func leftOutNote(left []leftOut) string {
	if len(left) == 0 {
		return ""
	}
	var parts []string
	for _, l := range left {
		part := l.place + " at blob " + l.e.blob
		parts = append(parts, part)
	}
	return "; content left out by " + exemptFile + ": " + strings.Join(parts, ", ")
}

// scanChange reads the paths and lines one diff adds against classes, and returns how many files it read and its
// hits, each by its place and what it is, and the files whose content an exemption left unread, each by its place.
func (r *runner) scanChange(classes []class, c change) (int, []string, []leftOut, error) {
	got, err := r.read(c)
	if err != nil {
		return 0, nil, nil, err
	}
	paths, ex, raw := got.paths, got.ex, got.raw
	allow, err := r.lineAllow(classes, c)
	if err != nil {
		return 0, nil, nil, err
	}
	// A root commit's binary files stay in its patch, so their lines are told apart here, for the patterns' reading.
	var binary []string
	var bins []exemption
	if c.root {
		if bins, err = r.binaries(c); err != nil {
			return 0, nil, nil, err
		}
		for _, b := range bins {
			binary = append(binary, b.path)
		}
	}
	files, hits, err := scanDiffAllowing(classes, string(got.diff), binary, allow.passes)
	if err != nil {
		return 0, nil, nil, err
	}
	allow.count()
	// The names list reads a root commit's binary files raw, as it reads every other binary: what stands around a short
	// match is read from the file's bytes, not from a line of the patch.
	if c.root && r.onNames {
		hits = slices.DeleteFunc(hits, func(h placed) bool { return h.line > 0 && slices.Contains(binary, files[h.file]) })
		raw = bins
	}
	if c.merge {
		if hits, err = r.ownHits(c, got.paths, files, hits); err != nil {
			return 0, nil, nil, err
		}
	}
	// git prints no ---, +++ or rename line for an empty file, so scanDiff never sees its path: scan each path
	// the range changes that the diff did not show, an exempted file's among them.
	for _, p := range paths {
		if p == "" || slices.Contains(files, p) {
			continue
		}
		hs, err := scan(classes, p)
		if err != nil {
			return 0, nil, nil, err
		}
		files = append(files, p)
		for _, h := range hs {
			hits = append(hits, placed{len(files) - 1, 0, h.cls})
		}
	}
	// A file whose path any list hits is given by its number, and so is one whose path this step found a hit in. Only
	// the paths about to be printed are asked about.
	named := map[int]bool{}
	for _, h := range hits {
		if h.line == 0 {
			named[h.file] = true
		}
	}
	printed := map[int]bool{}
	for _, h := range hits {
		printed[h.file] = true
	}
	for i, p := range files {
		if !printed[i] && !slices.ContainsFunc(ex, func(e exemption) bool { return e.path == p }) {
			continue
		}
		hide, err := r.hidden(p)
		if err != nil {
			return 0, nil, nil, err
		}
		named[i] = named[i] || hide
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
	_, rawHits, err := r.readBinaries(classes, r.onNames, raw, paths, c.where)
	if err != nil {
		return 0, nil, nil, err
	}
	found = append(found, rawHits...)
	var left []leftOut
	for _, e := range ex {
		place := c.where + e.path
		if i := slices.Index(files, e.path); i >= 0 && named[i] {
			place = fmt.Sprintf("%sfile %d of the diff", c.where, i+1)
		}
		left = append(left, leftOut{e, place})
	}
	return len(files), found, left, nil
}

// ownHits keeps of a merge's hits over its first parent those on a line no parent holds: a line any file of a parent
// has whole is that parent's, published or read at its own commit, wherever the merge moved it. A hit on a path
// stays.
func (r *runner) ownHits(c change, paths, files []string, hits []placed) ([]placed, error) {
	lines := map[string][]string{} // each file of the merge with a hit, by line
	var own []placed
	for _, h := range hits {
		if h.line == 0 {
			own = append(own, h)
			continue
		}
		path := files[h.file]
		if lines[path] == nil {
			text, err := r.fileAt(c.head, path)
			if err != nil {
				return nil, fmt.Errorf("a merge's file cannot be read at commit %s: %s: %s", c.head, fileOf(paths, path), why(err))
			}
			lines[path] = strings.Split(text, "\n")
		}
		if h.line > len(lines[path]) {
			return nil, fmt.Errorf("a merge's patch and its file differ at commit %s", c.head)
		}
		held, err := r.held(append([]string{c.base}, c.others...), lines[path][h.line-1])
		if err != nil {
			return nil, fmt.Errorf("whether a parent holds a line cannot be read at commit %s: %s", c.head, why(err))
		}
		if !held {
			own = append(own, h)
		}
	}
	return own, nil
}

// fileAt is the bytes of the file at path in the commit rev.
func (r *runner) fileAt(rev, path string) (string, error) {
	meta, err := r.entry(rev, path)
	if err != nil {
		return "", err
	}
	_, kind, id, ok := splitEntry(meta)
	if !ok || kind != "blob" {
		return "", errors.New("it is no file")
	}
	text, err := r.git.Blob(r.ctx, r.top, id)
	if err != nil {
		return "", fmt.Errorf("its blob: %w", inWords(err))
	}
	return text, nil
}

// held says whether any text file of any of the commits has line as a whole line: a line of a binary file is read
// under other rules, so it stands in for no text file's. git grep tells the two apart by its own test, with the
// attributes of the empty tree, in the folder binaries reads through, so no attributes file decides. The line goes to
// git on stdin alone, since a process list shows arguments, and is in no error.
func (r *runner) held(commits []string, line string) (bool, error) {
	// A pattern holds no NUL: such a line is taken as no parent's, which refuses it.
	if strings.ContainsRune(line, 0) {
		return false, nil
	}
	// Escaped: what a basic regular expression reads as more than itself.
	basic := strings.NewReplacer(`\`, `\\`, `.`, `\.`, `*`, `\*`, `[`, `\[`, `^`, `\^`, `$`, `\$`)
	pattern := "^" + basic.Replace(line) + "$\n"
	tree, err := r.emptyBase()
	if err != nil {
		return false, fmt.Errorf("the empty tree: %w", err)
	}
	objects, err := r.contentTop()
	if err != nil {
		return false, err
	}
	for _, commit := range commits {
		res, err := r.git.RunInput(r.ctx, objects, strings.NewReader(pattern),
			"--attr-source="+tree, "grep", "-q", "-I", "-G", "--no-textconv", "--no-recurse-submodules", "-f", "-", commit)
		if err != nil {
			return false, fmt.Errorf("git grep: %w", inWords(err))
		}
		switch res.Code {
		case 0:
			return true, nil
		case 1:
		default:
			return false, fmt.Errorf("git grep exited %d", res.Code)
		}
	}
	return false, nil
}

// checkStep is one step of the push check.
type checkStep struct {
	name string
	run  func(*runner, []span, string, string) (int, string)
}

// checkSteps are the steps of the push check, in the order Run runs them.
func checkSteps() []checkStep {
	return []checkStep{{"exempt", (*runner).exemptRead}, {"hooks", (*runner).hooks}, {"public-text", (*runner).publicText}, {"names", (*runner).names}, {"secrets", (*runner).secrets}}
}

// names reads what each range adds against the private-names list the caller's variable names, in the list's
// own format: one regular expression a line, read without case, as the fleet's names.mjs reads it.
func (r *runner) names(spans []span, _, list string) (int, string) {
	classes, err := loadNames(list, r.top)
	if err != nil {
		return exitError, err.Error()
	}
	r.onNames = true
	defer func() { r.onNames = false }()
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
	if code == exitOK && r.rules {
		line += ", " + AllowRulesVar + "=1 lets the root .gitleaks.toml change, and a pushed one scans nothing of this push"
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
		if r.rules {
			if reason := r.pushedRulesRefused(s.head); reason != "" {
				return exitRefused, reason
			}
		}
		var out, errs bytes.Buffer
		// A first push has no base: the scan is the whole history of the pushed commit, every root included.
		mode, rng := "--range", s.base+".."+s.head
		if r.first {
			mode, rng = "--ref", s.head
		}
		args := []string{mode, rng, "--gitleaks", bin, "--dir", r.top, "--timeout", r.timeout.String(), "--max-target-megabytes", strconv.Itoa(r.capMB)}
		if config != "" {
			args = append(args, "--config", config)
		}
		if s.tag != "" {
			args = append(args, "--tag", s.tag)
		}
		code := secrets.RunCopy(r.ctx, args, r.standsFor(), r.rules, &out, &errs)
		// What hatch secrets names as skipped for its size, as a rule with a path of its own, or as rules that changed, is printed whatever its
		// verdict: never a silent skip. The config it names is this run's copy, so the repository's file is named for it.
		for line := range strings.SplitSeq(out.String(), "\n") {
			if strings.HasPrefix(line, "hatch secrets: skipped") || strings.HasPrefix(line, "hatch secrets: rule ") || strings.HasPrefix(line, "hatch secrets: rules changed: ") || strings.Contains(line, "files over the cap went unread") {
				if config != "" {
					line = strings.Replace(line, config, cmp.Or(r.secretsConfig, ".gitleaks.toml"), 1)
				}
				if _, err := io.WriteString(r.stdout, line+"\n"); err != nil {
					return exitError, err.Error()
				}
			}
		}
		switch code {
		case 0:
		case 1:
			return exitRefused, redReason(out.String(), errs.String())
		default:
			return exitError, strings.TrimSpace(errs.String())
		}
	}
	return exitOK, ""
}

// standsFor is the file of the tree whose copy by the base ref the scan's config is, or "" when it is hatch's own.
func (r *runner) standsFor() string {
	switch {
	case r.first:
		return ""
	case r.secretsConfig != "":
		return r.secretsConfig
	case r.git.Has(r.ctx, r.top, r.baseRef+":.gitleaks.toml"):
		return ".gitleaks.toml"
	}
	return ""
}

// redReason is why hatch secrets was red: the first line it wrote to stderr, where it keeps its reason, or its
// stdout when stderr is empty.
func redReason(stdout, stderr string) string {
	// What gitleaks printed of a scan that passed comes first on stderr, so hatch secrets's own red line is looked for.
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.HasPrefix(line, "hatch secrets: red: ") {
			return strings.TrimSpace(line)
		}
	}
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
	if !r.git.Has(r.ctx, r.top, r.baseRef+":.gitleaks.toml") {
		return "", nil
	}
	text, err := r.git.Blob(r.ctx, r.top, r.baseRef+":.gitleaks.toml")
	if err != nil {
		return "", fmt.Errorf("%s has a .gitleaks.toml that cannot be read", r.baseRef)
	}
	if err := secrets.NoExtendPath([]byte(text)); err != nil {
		return "", fmt.Errorf("%s has a .gitleaks.toml that is refused: %w", r.baseRef, err)
	}
	p := filepath.Join(dir, "gitleaks.toml")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// pushedRulesRefused is why the root .gitleaks.toml a push leaves at head would lock out the pushes after it, or "":
// once it lands it is the base ref's file, and baseConfig refuses a base file secrets.NoExtendPath refuses, so the same
// check holds the pushed one, under AllowRulesVar, before it can land. A head with no such file passes here.
func (r *runner) pushedRulesRefused(head string) string {
	if !r.git.Has(r.ctx, r.top, head+":.gitleaks.toml") {
		return ""
	}
	text, err := r.git.Blob(r.ctx, r.top, head+":.gitleaks.toml")
	if err != nil {
		return "the pushed .gitleaks.toml cannot be read"
	}
	if err := secrets.NoExtendPath([]byte(text)); err != nil {
		return fmt.Sprintf("the pushed .gitleaks.toml is refused, as it would be as the base ref's file, and every later push with it: %v", err)
	}
	return ""
}

// gitleaks is the path of the program the base ref's tools/gitleaks.mod pins: go builds it on first use and keeps
// it in its cache. The pin is read from the base ref's objects, never the pushed tree, so a branch that edits
// tools/gitleaks.mod and its sum is still scanned by the ref's gitleaks. On a first push it is hatch's own.
// With --gitleaks it is the caller's program instead, held to that pin, and nothing is built.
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
	if r.gitleaksPath != "" {
		return r.named(filepath.Join(dir, "go.mod"))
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

// goRunIn runs go with args in dir. Each name set in extra replaces the caller's value of it, in any case. A
// non-zero exit is an error, with the result.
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
		err = fmt.Errorf("go %s exited %d", args[0], res.Code)
	}
	return res, err
}

// pinFrom writes the base ref's tools/gitleaks.mod and tools/gitleaks.sum into dir as go.mod and go.sum, read as
// blobs (no textconv), and returns the go.mod's path. A ref that holds no pin is an error: there is no gitleaks
// to trust.
func (r *runner) pinFrom(dir string) (string, error) {
	for _, name := range []string{"gitleaks.mod", "gitleaks.sum"} {
		text, err := r.git.Blob(r.ctx, r.top, r.baseRef+":tools/"+name)
		if err != nil {
			return "", fmt.Errorf("%s has no tools/%s, so there is no pinned gitleaks to build", r.baseRef, name)
		}
		if err := os.WriteFile(filepath.Join(dir, "go"+filepath.Ext(name)), []byte(text), 0o600); err != nil {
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
		kind, err := r.git.Kind(r.ctx, r.top, obj)
		if err != nil {
			return nil, fmt.Errorf("a pushed object cannot be read: %w", inWords(err))
		}
		if kind != "tag" {
			return texts, nil
		}
		text, err := r.git.Tag(r.ctx, r.top, obj)
		if err != nil {
			return nil, fmt.Errorf("a pushed tag cannot be read: %w", inWords(err))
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
