// Package secrets runs the caller's gitleaks over every ref's history, over
// the commits of a range or of one ref's history, over the staged change, or
// over the work tree, and is green only when gitleaks ran, scanned what was
// asked and found nothing. A run that names no mode is a usage error. Beside
// the patches, the stored text of every commit of the scope, and of each
// annotated tag named with --tag, or under --all named by a ref, is scanned as
// files (objects.go). A long commit or tag text, or pushed rules file, is also
// scanned in overlapping pieces. They do not cover every match: one longer than
// what two pieces share, or an encoded text on one line longer than that, may
// be looked for in the whole text only.
//
// Built on: the standard library, internal/gitrun (each git call but the
// three scope reads in its legacy.go, through go-gitrun's verbs) and go-proc's
// proc.Run, which starts gitleaks.
// Adds: the guards gitleaks leaves to its caller. gitleaks v8.30.1 exits 0
// on a repository with no commit, and on one whose config sets format.pretty,
// where it reads no commit; both are red here, as is a count it does not
// print, prints twice or prints as 0. For a range it holds gitleaks's count to
// git's: gitleaks v8.30.1 counts the commits that add text, so the count to meet
// is the commits of git log --text -p --diff-merges=first-parent <range> with a
// line added, merges among them. When both counts are 0 there is nothing to
// scan, and that is green. hatch counts the commits that add a line rather
// than those with a hunk, since gitleaks counts a commit that only deletes as
// none, and a hunk count would be red on every delete. The history of one
// ref is the log of its commit, every root included, held to the same count. A staged change
// is that range of one temporary commit of the index on HEAD (an object, no ref,
// index or work tree moved), so it has every guard of a range. The work tree
// (--tree) is the same: a root commit of the tree git stash create records, or
// of HEAD's when nothing is changed, so an unstaged edit is read.
// Nothing in the repository silences a finding: gitleaks runs with
// --ignore-gitleaks-allow, and a .gitleaksignore in the work tree's root, which
// gitleaks reads tracked or not, or at any path that what is scanned adds or
// changes, and a path holding gitleaks.toml, which its default allow-list
// skips, are refused (but for a regular file in the root that a --config
// names). Outside --all the whole tree the scope ends at is read for both. A
// file over the size cap turns the run red. Where the rules are another file of
// the tree, a changed root .gitleaks.toml is refused. A finding is printed
// without its author's name and address. A .gitleaks.toml in the root is refused
// too when no --config is named, since gitleaks then takes it as its config,
// tracked or not. A range or a staged change that
// adds or changes a file a --config names is refused too, and so is one where a
// --config in the work tree extends another file by path. A file of the tree an
// outside --config extends is held as an in-tree config is. So are a shallow
// clone and a grafts file, which cut the history both counts read.
// Two things hid a secret from every mode, and are shut. The branch's own
// .gitattributes could mark a file -diff or binary, and git then prints it as
// binary and gitleaks reads nothing of it: every git call, gitleaks's own
// included, reads its attributes from the empty tree (GIT_ATTR_SOURCE, git 2.42
// or later; an older git is refused by name, never run without it). And a
// secret written only in a merge's resolution is in no parent's diff: each
// merge's own diff, against its first parent, is put before gitleaks with
// --diff-merges=first-parent, and merges are in both counts. A third hid a
// file git judges binary, as one NUL byte makes it: git prints no line of it,
// and gitleaks reads nothing. Binary content is read as text: --text is in the
// log options gitleaks gets and the count's git call, and a staged change is
// read as a range, since gitleaks's own staged mode takes no option and reads
// no binary file. A clean image is green, as any file is.
// Configured by: the caller. The gitleaks is the caller's pinned binary: the
// one --gitleaks names, or "gitleaks" on PATH, with no other default and no
// fetch. Each --config is a gitleaks pass of its own, and each must be green.
package secrets

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gitrun"
)

const (
	exitGreen  = 0
	exitRed    = 1
	exitUsage  = 2
	exitNoGit  = 3
	maxOutput  = 64 << 20
	gitTimeout = 2 * time.Minute
)

const usage = `usage: hatch secrets (--all | --range <base>..<head> | --ref <ref> | --staged | --tree) [--gitleaks <path>] [--config <file>]... [--tag <id>]... [--dir <folder>] [--max-target-megabytes <n>] [--timeout <duration>]

One mode is named, and only one: a run with none is a usage error, so an empty variable in a
caller's line cannot widen the scan.

--all       scan the whole history of every ref
--range     scan only the commits of <base>..<head>, and be red unless gitleaks scanned as many commits as
            git counts in it (a commit that adds no text is in neither count; a merge is, by its diff
            against its first parent; the paths of a merge are those where its file differs from
            every parent's, as git's combined diff gives them). The rules are read from <base>, the
            left end, so it must be a commit already reviewed, never the branch's own last push
--ref       scan only the commits reachable from <ref> (a ref or a sha), every root included, under the
            count of --range; a name git knows as no commit is red
--staged    scan only the staged change, as a range of one temporary commit of the index on HEAD (an
            object left for git gc; no ref, index or work tree moves), under the rules of --range
--tree      scan the work tree's tracked files as they are on disk, unstaged edits included (git stash
            create, or HEAD when nothing is changed), as one temporary root commit, under the rules of
            --range; an untracked file is not read
--gitleaks  the caller's pinned gitleaks: a path, or a name looked up on PATH (default gitleaks);
            hatch does not fetch it
--config    a gitleaks config, passed to it as --config; named again, each is a gitleaks pass of its
            own over the same commits, and every pass must be green
--tag       the full object id of an annotated tag, whose stored text is scanned with that of every tag it
            names in turn; may be named again
--dir       a folder of the repository to scan (default .)
--max-target-megabytes
            gitleaks skips a file of at least n+1 MB (decimal) and says nothing of it, and exits 0; hatch names each
            file it skips, with its size, on stdout, and the run is red, since that file was not read (default 10; 0 is
            no cap, and none is skipped). hatch counts each file that a commit adds or changes by its whole size
--timeout   how long each gitleaks pass may run (default 10m)

The attributes of the work tree and its branch are not read, so a .gitattributes cannot hide a file
(git 2.42 or later is required: an older git is red by name). A merge is scanned by its own diff
against its first parent, so a secret written only in a merge's resolution is read. A merge's
paths are those where its file differs from every parent's (git's combined diff): merging in a main
is not itself a change of the paths main changed, and a resolution that writes one is.
What the base holds is not read again, though its paths are: a range is trusted as far as its base is.

A file git calls binary is read as text, as is any other, so a secret in an image or after a NUL
byte is found.

Nothing silences a finding: gitleaks runs with --ignore-gitleaks-allow, so a gitleaks:allow comment
is read as any line, and the scan is red on a .gitleaksignore in the work tree's root (gitleaks reads
it, tracked or not), and on any path that a commit of what is scanned adds or changes and that is a .gitleaksignore or
holds gitleaks.toml (gitleaks's default allow-list skips that one unread). A deletion of either, or the old side of a
rename, passes; a rename is read as a deletion and an addition, so the renamed file is read whole. In every mode but --all
the whole tree the scope ends at is read too (a range's head, the ref's or the tree's commit, a staged change's
index): a .gitleaksignore at any path of it, or a path holding gitleaks.toml, is red though no commit of the scope
changes it, so rename it; the root .gitleaks.toml and a file in the root that a --config names pass. With no --config it is red on a
.gitleaks.toml in the work tree's root, which gitleaks then takes as its config, tracked or not, and
whose allow-list could drop any finding: delete it, or name a config. One path holding gitleaks.toml passes:
a regular file in the work tree's root that a --config names, where every commit of what is scanned that adds
or changes it leaves a regular file. With --range or --staged and a --config named, the root .gitleaks.toml also passes where every commit leaves a regular
file or deletes it: it is read by the base's rules as the config, and its pushed text is scanned as text under another name, since
gitleaks's default allow-list skips that path unread (red on a NUL byte, or an [extend] path in it). Where the rules
are another file of the tree (a --config in the work tree, or the file hatch leak's --secrets-config names) and none of
them is the root one, a commit that adds or changes the root .gitleaks.toml is red: delete it, or scan by it. With only
--config files from outside the tree it passes as said above. With --range or --staged a --config in the work tree is read from the
base of what is scanned, never the pushed copy, and is red when the base holds no regular file at its path, or the
config or a folder of its path is a link. A scope with no
base (a staged change with no commit yet) is red with such a config. Each --config in the work tree passes, changed, as the root
.gitleaks.toml does: its pushed text is scanned apart by the same rules (red on a NUL byte or an [extend] path in it), and each
of these files that changed is named on stdout, "hatch secrets: rules changed:"; the scan is red too when what is scanned adds or changes a tracked file an
outside --config extends, or one it is read through by a link; a deletion passes. It is red too when a --config in
the work tree holds more than useDefault under [extend], or the word extend elsewhere outside a comment.
A --config outside the work tree is read for its [extend] path only, relative to the work tree's top as
gitleaks reads it: a file of the tree it leads to is held as an in-tree config is. One whose [extend]
path is not a plain quoted string on one line, or that spells a key with an escape, is red.
With --all, --ref or --tree, gitleaks's default allow-list skips the root .gitleaks.toml's own text, so a secret written
in it is not found; with --range or --staged and a --config named, its changed text is scanned apart.
Any mode but --all counts commits from git's patch as it is written, with no bound on its size. A shallow clone and a grafts file are
red, since git then shows a history other than the one it holds.

It runs gitleaks, with --redact, over what the mode names, and is green only when gitleaks ran,
found nothing, and scanned what was asked: at least one commit with --all, and with any other mode
as many commits as git counts. When both counts are 0 there is nothing to scan, and that is green,
in one line. Red, with its reason on stderr: git reports no commit (--all); the repository's config
sets format.pretty (gitleaks then reads no commit and exits 0); gitleaks is not found or does not
start; gitleaks exits with anything but 0; gitleaks logs an error; its output does not hold one
count of commits scanned; the count is 0 with --all, or is not git's. Nothing a finding holds is
printed beyond what gitleaks prints with --redact, and its Author and Email lines are left out. A red over findings names each one by rule id and file:line on its stderr line, up to 20 and then a count, and never a matched value.

exit codes of hatch secrets:
  0  green: gitleaks found nothing in what it was asked to scan
  1  red, with its reason on stderr
  2  a usage error (no mode or two, a --range that is not <base>..<head>, or an empty --ref or --config)
  3  git not found on PATH
`

// modes is the line a run with no mode, or two, prints before the usage.
const modes = "hatch secrets: name one mode: --all, --range <base>..<head>, --ref <ref>, --staged or --tree"

var (
	countLine = regexp.MustCompile(`(?m)\b([0-9]+) commits? scanned`)
	errLine   = regexp.MustCompile(`(?m)\bERR\b`)
	rangeForm = regexp.MustCompile(`^[^\s-][^\s]*\.\.[^\s.][^\s]*$`)
)

// configs is each --config the caller names, in order.
type configs []string

func (c *configs) String() string { return strings.Join(*c, " ") }

func (c *configs) Set(s string) error {
	if s == "" {
		return errors.New("an empty --config")
	}
	*c = append(*c, s)
	return nil
}

// Run runs hatch secrets and returns its exit code. It fails closed: a result
// it cannot read is red, never green.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, false, "", stdout, stderr)
}

// RunAllowingRules is Run, but a commit of what is scanned may add or change the root .gitleaks.toml, as a
// regular file: not delete it, and no other path holding gitleaks.toml. It is hatch leak's, under the switch a
// person sets for one push, and the caller names a --config of its own, so the file's rules scan nothing.
// gitleaks's default allow-list skips the file under its own name; where a --config is named on a range, the
// file's changed text is also scanned apart under another name. hatch secrets has no flag for it.
func RunAllowingRules(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, true, "", stdout, stderr)
}

// RunCopy is Run, or with allow RunAllowingRules, for a caller whose --config is a copy it made outside the tree of
// the base's standsFor, a slash path from the work tree's top ("" for no such copy). A range then holds the file of
// that path as it holds an in-tree --config. It is hatch leak's; hatch secrets has no flag for it.
func RunCopy(ctx context.Context, args []string, standsFor string, allow bool, stdout, stderr io.Writer) int {
	return run(ctx, args, allow, standsFor, stdout, stderr)
}

// rulesFile is the root path RunAllowingRules lets a commit add or change.
const rulesFile = ".gitleaks.toml"

//nolint:gocognit,gocyclo // the command's checks in their order; splitting them is a change of its own
func run(ctx context.Context, args []string, rules bool, standsFor string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("secrets", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var gitleaks, dir, rng, ref string
	var cfgs configs
	var all, staged, tree bool
	capMB := DefaultMaxTargetMegabytes
	timeout := 10 * time.Minute
	fl.IntVar(&capMB, "max-target-megabytes", capMB, "")
	fl.StringVar(&gitleaks, "gitleaks", "gitleaks", "")
	fl.Var(&cfgs, "config", "")
	fl.StringVar(&dir, "dir", ".", "")
	fl.BoolVar(&all, "all", false, "")
	fl.StringVar(&rng, "range", "", "")
	fl.StringVar(&ref, "ref", "", "")
	fl.BoolVar(&staged, "staged", false, "")
	fl.BoolVar(&tree, "tree", false, "")
	var tags configs
	fl.Var(&tags, "tag", "")
	fl.DurationVar(&timeout, "timeout", timeout, "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || gitleaks == "" || timeout <= 0 || capMB < 0 || capMB > maxCap {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	ranged, reffed := false, false
	fl.Visit(func(f *flag.Flag) {
		ranged = ranged || f.Name == "range"
		reffed = reffed || f.Name == "ref"
	})
	named := 0
	for _, on := range []bool{all, ranged, reffed, staged, tree} {
		if on {
			named++
		}
	}
	// One mode, never none: v0.9.0 read every ref when none was named, so a
	// caller's empty variable widened the scan without a word.
	if named != 1 {
		fmt.Fprintln(stderr, modes)
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	for _, id := range tags {
		if !objectID(id) {
			if _, err := fmt.Fprintln(stderr, "hatch secrets: --tag takes the full object id of an annotated tag"); err != nil {
				return exitRed
			}
			return exitUsage
		}
	}
	if (ranged && (strings.Contains(rng, "...") || !rangeForm.MatchString(rng))) || (reffed && ref == "") {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	red := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "hatch secrets: red: "+format+"\n", a...)
		return exitRed
	}
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		fmt.Fprintf(stderr, "hatch secrets: %v\n", err)
		if errors.Is(err, gitrun.ErrNoGit) {
			return exitNoGit
		}
		return exitRed
	}
	top, err := g.Top(ctx, dir)
	if err != nil {
		return red("the folder is not in a git work tree, or git could not read it: %v", gitrun.Bare(err))
	}
	// A history cut short or rejoined is not the one gitleaks would be asked
	// to read: refused in names' words.
	cut, err := g.Cut(ctx, top)
	if err != nil {
		return red("git could not say whether the clone is shallow or grafted: %v", gitrun.Bare(err))
	}
	if len(cut) > 0 {
		return red("%s", strings.Join(cut, "; "))
	}
	// gitleaks reads a .gitleaksignore in the folder it scans whatever its
	// mode, tracked or not, and with --config too, and drops each finding it
	// names.
	switch _, err := os.Lstat(filepath.Join(top, ".gitleaksignore")); {
	case err == nil:
		return red("a .gitleaksignore is in the work tree's root, and gitleaks v8.30.1 reads it, tracked or not, and drops each finding it names: delete it")
	case !errors.Is(err, fs.ErrNotExist):
		return red("the work tree's root cannot be looked at for a .gitleaksignore: %v", gitrun.Bare(err))
	}
	// With no --config, gitleaks takes its config from a .gitleaks.toml in the
	// folder it scans, tracked or not, and that config's allow-list can drop
	// every finding. proc.Bare keeps GITLEAKS_CONFIG and GITLEAKS_CONFIG_TOML
	// out, so the file is the one way in; a named --config shuts it.
	if len(cfgs) == 0 {
		switch _, err := os.Lstat(filepath.Join(top, ".gitleaks.toml")); {
		case err == nil:
			return red("a .gitleaks.toml is in the work tree's root, and with no --config gitleaks v8.30.1 takes it as its config, tracked or not, so its allow-list can drop any finding: delete it, or name a config with --config")
		case !errors.Is(err, fs.ErrNotExist):
			return red("the work tree's root cannot be looked at for a .gitleaks.toml: %v", gitrun.Bare(err))
		}
	}
	if all {
		if reason := history(ctx, g, top); reason != "" {
			return red("%s", reason)
		}
	} else if reason := formatPretty(ctx, g, top); reason != "" {
		// A staged change needs no commit, and a ref is checked by name below.
		return red("%s", reason)
	}
	// A tag that is not there, or is no tag, is a wrong call, told before anything is scanned.
	held, err := tagObjects(ctx, g, top, tags)
	if err != nil {
		if _, werr := fmt.Fprintf(stderr, "hatch secrets: %v\n", err); werr != nil {
			return exitRed
		}
		return exitUsage
	}
	attrs, err := attrTree(ctx, g, top)
	if err != nil {
		return red("%v", err)
	}
	label := rng
	switch {
	case staged:
		// The staged change is the diff of the index against HEAD: a commit
		// of the index's tree on HEAD, made as an object and no more, is that
		// diff as a range of one, which every guard of a range then holds.
		var reason string
		if rng, reason = stagedCommit(ctx, g, top); reason != "" {
			return red("%s", reason)
		}
		label = "the staged change"
	case tree:
		// The work tree as one root commit: its every tracked file is added
		// text, held to the count of a range.
		var reason string
		if rng, reason = treeCommit(ctx, g, top, attrs); reason != "" {
			return red("%s", reason)
		}
		label = "the work tree"
	case reffed:
		// The history of one ref is every commit reachable from it, every root
		// included, which no <base>..<head> can name: the log of the commit
		// alone. gitleaks and the count are given the commit's full name, never
		// the caller's text, so a ref cannot become a log option.
		c, reason := refCommit(ctx, g, top, ref)
		if reason != "" {
			return red("%s", reason)
		}
		rng, label = c, ref
	}
	if ranged {
		// The clean dir below holds no ref: a range is named by the ids of its two ends.
		var reason string
		if rng, reason = rangeIDs(ctx, g, top, rng); reason != "" {
			return red("%s", reason)
		}
	}
	// From here every git of the scan, and gitleaks, reads a git directory of hatch's own, never the repository's.
	g, removeDir, reason := cleanDir(ctx, g, top, objectFormat(attrs), all)
	defer func() {
		if err := removeDir(); err != nil {
			red("the scan's git directory could not be removed: %v", gitrun.Bare(err))
		}
	}()
	if reason != "" {
		return red("%s", reason)
	}
	scope := []string{rng}
	if all {
		scope = []string{"--full-history", "--all"}
	}
	want := 0
	if !all {
		if want, err = rangeCount(ctx, g, top, attrs, rng); err != nil {
			return red("%v", err)
		}
	}
	// A range and a staged change never bring the rules that scan them: an in-tree config is read from the base.
	passes, own, frozen, cleanup, reason := scanConfigs(ctx, g, top, rng, cfgs, ranged || staged)
	defer func() {
		if err := cleanup(); err != nil {
			red("a copy of the base's config could not be removed: %v", gitrun.Bare(err))
		}
	}()
	if reason != "" {
		return red("%s", reason)
	}
	// The rules files of a range or a staged change: each is read by the base's copy, and its own text apart.
	explicit := len(cfgs) > 0 && (ranged || staged)
	files := map[string]bool{}
	other := "" // the file of the tree that holds the rules, when none of them is the root one
	if explicit {
		tree := own
		if standsFor != "" {
			tree = append([]string{standsFor}, own...)
		}
		if len(tree) > 0 && !slices.Contains(tree, rulesFile) {
			other = tree[0]
		}
		files[rulesFile] = true
		for _, p := range tree {
			files[p] = true
		}
	}
	// The commit whose tree is read whole: a range's head, else the one commit of the scope. --all has none.
	head := rng
	if _, after, ok := strings.Cut(rng, ".."); ok {
		head = after
	}
	reason, texts, changed := ignoredPath(ctx, pathScan{g: g, top: top, attrs: attrs, head: head, scope: scope, rules: rules, explicit: explicit, files: files, other: other, named: rootConfigs(top, cfgs), frozen: frozen})
	if reason != "" {
		return red("%s", reason)
	}
	bin, err := find(gitleaks)
	if err != nil {
		return red("%v", err)
	}
	skipped, err := overCap(ctx, g, top, attrs, scope, capMB)
	if err != nil {
		return red("%v", err)
	}
	if err := reportSkipped(stdout, skipped, capMB); err != nil {
		return red("the files over the cap could not be named: %v", err)
	}
	if err := reportChanged(stdout, changed, len(own) > 0 || standsFor != ""); err != nil {
		return red("the changed rules files could not be named: %v", err)
	}
	scanner := rulesScan{g: g, top: top, bin: bin, timeout: timeout, stdout: stdout, stderr: stderr, capMB: capMB}
	if reason := scanner.run(ctx, passes, texts); reason != "" {
		return red("%s", reason)
	}
	n := 0
	for i, config := range passes {
		pass := red
		if len(passes) > 1 {
			pass = func(format string, a ...any) int {
				return red("with --config %s: "+format, append([]any{cfgs[i]}, a...)...)
			}
		}
		var reason string
		if n, reason = scanner.scan(ctx, config, attrs, scope); reason != "" {
			return pass("%s", reason)
		}
		if all && n < 1 {
			return pass("gitleaks scanned 0 commits")
		}
		if !all && n != want {
			return pass("gitleaks scanned %d commits of %s and git counts %d, so a commit went unread", n, label, want)
		}
	}
	// Every ref's history holds the text of the annotated tags the refs name.
	if all {
		ids, err := annotatedTags(ctx, scanner.g, top)
		if err != nil {
			return red("git could not list the annotated tags: %v", err)
		}
		named, err := tagObjects(ctx, scanner.g, top, ids)
		if err != nil {
			return red("an annotated tag cannot be read: %v", err)
		}
		held = append(held, named...)
	}
	for i, c := range cfgs {
		ids, err := pathRules(passes[i])
		if err != nil {
			return red("--config %s cannot be read: %v", c, gitrun.Bare(err))
		}
		for _, id := range ids {
			if _, err := fmt.Fprintf(stdout, "hatch secrets: rule %s of --config %s has a path of its own: it reads a commit's or a tag's text only where that path matches the object's id\n", plain(id), c); err != nil {
				return red("the rules with a path could not be named: %v", err)
			}
		}
	}
	if reason := scanner.objects(ctx, passes, scope, held); reason != "" {
		return red("%s", reason)
	}
	// Last, so that a finding in what was read is reported first; each unread file is already named on stdout.
	if len(skipped) > 0 {
		return red("%d files over the cap of %d MB went unread, so they are not known to be clean: raise --max-target-megabytes (hatch leak also reads HATCH_MAX_TARGET_MEGABYTES), or 0 for no cap", len(skipped), capMB)
	}
	switch {
	case !all && n == 0:
		fmt.Fprintln(stdout, "hatch secrets: green, 0 commits add text: nothing to scan")
	case staged || tree:
		fmt.Fprintf(stdout, "hatch secrets: green, %s scanned, no secret found\n", label)
	case len(passes) > 1:
		fmt.Fprintf(stdout, "hatch secrets: green, %d commits scanned by each of %d configs, no secret found\n", n, len(passes))
	default:
		fmt.Fprintf(stdout, "hatch secrets: green, %d commits scanned, no secret found\n", n)
	}
	return exitGreen
}

// reportChanged names each rules file that what is scanned changes, on stdout, so that a run, a green one too, says
// that the rules changed: a change of them is for a reviewer, since it decides what the next push is scanned by.
func reportChanged(stdout io.Writer, changed []string, baseCopy bool) error {
	by := "the rules the scan was given did it, not this file"
	if baseCopy {
		by = "the base's copy of the rules did the scan, not this one"
	}
	for _, p := range changed {
		if _, err := fmt.Fprintf(stdout, "hatch secrets: rules changed: %q: what is scanned changes it, and %s\n", p, by); err != nil {
			return fmt.Errorf("print that the rules changed: %w", err)
		}
	}
	return nil
}

// withoutAuthor is gitleaks's verbose output without the lines that give a finding's author by name and address,
// which gitleaks v8.30.1 has no setting to leave out. The commit, the rule and the place stay.
func withoutAuthor(out []byte) []byte {
	kept := make([]byte, 0, len(out))
	for line := range bytes.Lines(out) {
		if !bytes.HasPrefix(line, []byte("Author:")) && !bytes.HasPrefix(line, []byte("Email:")) {
			kept = append(kept, line...)
		}
	}
	return kept
}

// scan is one gitleaks pass over scope with config ("" for gitleaks's own) and
// the count of commits it scanned, or the reason the pass is red. What gitleaks
// printed goes through, redacted by its own --redact, without the author's lines.
func (s rulesScan) scan(ctx context.Context, config, attrs string, scope []string) (n int, reason string) {
	// The JSON report is how a refusal names each finding's rule and place: it is read only for those, and the match
	// and the secret in it are never decoded.
	folder, remove, err := reportFolder()
	if err != nil {
		return 0, "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := remove(); err != nil && reason == "" {
			n, reason = 0, "the report of gitleaks could not be removed: "+gitrun.Bare(err).Error()
		}
	}()
	report := filepath.Join(folder, "report.json")
	args := []string{"git", "--no-banner", "--no-color", "--redact", "--verbose", "--exit-code", "1", "--ignore-gitleaks-allow", "--report-format", "json", "--report-path", report}
	if s.capMB > 0 {
		args = append(args, "--max-target-megabytes", strconv.Itoa(s.capMB))
	}
	if config != "" {
		abs, err := filepath.Abs(config)
		if err != nil {
			return 0, "the config path cannot be resolved: " + gitrun.Bare(err).Error()
		}
		args = append(args, "--config", abs)
	}
	opts := []string{noFilters, binaryAsText, mergeDiffs, noRenames, noSignature, allSubmodules}
	if strings.HasPrefix(scope[0], "-") {
		// --all: the log options of v0.9.0's run with no mode, in its order.
		opts = append(scope, opts...)
	} else {
		opts = append(opts, scope...)
	}
	args = append(args, "--log-opts="+strings.Join(opts, " "), s.g.Over)
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      s.bin,
		Args:      args,
		Dir:       s.g.Over,
		Env:       gitenv.Env(proc.Bare(), append(append(s.g.Hold(), "GIT_ATTR_SOURCE="+attrs), displayEnv()...)...),
		Timeout:   s.timeout,
		MaxOutput: maxOutput,
		// Windows refuses a run of no Drain: it bounds each read of the output
		// after the kill, and gitleaks's own git is waited for.
		Drain: 2 * time.Second,
	})
	// What gitleaks printed goes through whatever its verdict; a write that fails is a reason only when none comes first.
	_, outErr := s.stdout.Write(withoutAuthor(res.Stdout))
	_, errErr := s.stderr.Write(res.Stderr)
	if err != nil {
		return 0, "gitleaks did not run to its end: " + gitrun.Bare(err).Error()
	}
	if werr := errors.Join(outErr, errErr); werr != nil && res.Code == 0 {
		return 0, "what gitleaks printed could not be passed on: " + gitrun.Bare(werr).Error()
	}
	if res.Code != 0 {
		if line := findingsLine(report); line != "" {
			return 0, fmt.Sprintf("gitleaks exited %d: %s", res.Code, line)
		}
		return 0, fmt.Sprintf("gitleaks exited %d: it found a secret, or failed", res.Code)
	}
	if errLine.Match(res.Stderr) || errLine.Match(res.Stdout) {
		return 0, "gitleaks logged an error and exited 0, so what it read cannot be trusted"
	}
	counts := countLine.FindAllSubmatch(append(append([]byte{}, res.Stderr...), res.Stdout...), -1)
	if len(counts) != 1 {
		return 0, fmt.Sprintf("gitleaks's output holds %d counts of commits scanned, not one, so the count cannot be read", len(counts))
	}
	n, err = strconv.Atoi(string(counts[0][1]))
	if err != nil {
		return 0, "gitleaks's count of commits scanned cannot be read"
	}
	return n, ""
}

// ignoredPath is why a path of what scope names would silence gitleaks, or "":
// a .gitleaksignore at any path, and a path holding gitleaks.toml, which
// gitleaks's default allow-list skips unread. Every path a commit of scope
// adds, changes or deletes is read, a merge's as git's combined diff gives it:
// a path where the merge's file differs from every parent's. With
// rules, the root .gitleaks.toml passes where leftRegular allows it with no
// deletion; a root file in named passes where leftRegular allows it. A path
// that is one of the frozen files on disk is refused unless it is only deleted. With explicit, the root rules file
// passes where leftRegular allows it. Each of files passes the same way unless its path holds gitleaks.toml outside
// the root; the blob of each of their changes is returned for rulesScan, and the name of each that changed, sorted.
func ignoredPath(ctx context.Context, s pathScan) (string, []rulesChange, []string) {
	g := s.g
	g.MaxOutput = maxOutput
	args := append([]string{"--attr-source=" + s.attrs, "log", "--no-show-signature", allSubmodules, pathDiffs, "--no-renames", "--raw", "--no-abbrev", "-z", "--format="}, s.scope...)
	res, err := g.Run(ctx, s.top, withDisplay(args)...)
	if err != nil {
		return "git could not list the paths of what is scanned: " + gitrun.Bare(err).Error(), nil, nil
	}
	if res.Code != 0 {
		return "git could not list the paths of what is scanned", nil, nil
	}
	var blobs []rulesChange
	changed := map[string]bool{}
	// Each change is a meta field and then the path (see leftRegular). A rename is read as a deletion of
	// the old path and an addition of the new, so the old side of a rename is a deletion here.
	fields := strings.Split(string(res.Stdout), "\x00")
	for i := 0; i+1 < len(fields); i++ {
		meta := strings.Fields(strings.Trim(fields[i], "\n"))
		if len(meta) == 0 {
			continue
		}
		parents := len(meta[0]) - len(strings.TrimLeft(meta[0], ":"))
		if parents < 1 || len(meta) != 2*parents+3 {
			continue
		}
		deleted := meta[parents] == "000000" // what the commit leaves: its new mode, or a merge's own
		p := strings.Trim(fields[i+1], "\n")
		i++
		if reason := s.entry(ctx, p, deleted); reason != "" {
			return reason, nil, nil
		}
		// A rules file a push changes is read by the base's copy: its pushed text is scanned apart,
		// under a name gitleaks's default allow-list does not skip.
		if s.files[p] {
			changed[p] = true
			if !deleted {
				blobs = append(blobs, rulesChange{path: p, blob: meta[2*parents+1], olds: meta[parents+1 : 2*parents+1]})
			}
		}
	}
	if reason := s.tree(ctx); reason != "" {
		return reason, nil, nil
	}
	return "", blobs, slices.Sorted(maps.Keys(changed))
}

// tree is why a path of the tree that head holds is refused, or "": a .gitleaksignore, or a path holding
// gitleaks.toml, whether or not the scope changes it. The root rules file and a root file a --config names pass.
func (s pathScan) tree(ctx context.Context) string {
	if s.head == "" {
		return ""
	}
	g := s.g
	g.MaxOutput = maxOutput
	res, err := g.Run(ctx, s.top, "ls-tree", "-r", "-z", "--full-tree", "--name-only", s.head)
	if err != nil {
		return "git could not list the tree that is scanned: " + gitrun.Bare(err).Error()
	}
	if res.Code != 0 {
		return "git could not list the tree that is scanned"
	}
	for p := range strings.SplitSeq(string(res.Stdout), "\x00") {
		switch {
		case path.Base(p) == ".gitleaksignore":
			return fmt.Sprintf("%q is a .gitleaksignore in the tree that is scanned, which gitleaks reads to drop findings, and the scan refuses one at any path: rename it or delete it", p)
		case p == rulesFile || s.named[p]:
		case strings.Contains(p, "gitleaks.toml"):
			return fmt.Sprintf("%q holds gitleaks.toml, which gitleaks's default allow-list skips unread, and the scan refuses it in the tree that is scanned: rename it", p)
		}
	}
	return ""
}

// entry is why one path that a commit of the scope adds, changes or deletes is refused, or "".
func (s pathScan) entry(ctx context.Context, p string, deleted bool) string {
	left := func(name string, mayDelete, frozen bool) string {
		return leftRegular(ctx, s.g, s.top, s.attrs, s.scope, name, mayDelete, frozen)
	}
	if p != "" && sameAsAny(filepath.Join(s.top, filepath.FromSlash(p)), s.frozen) {
		if reason := left(p, true, true); reason != "" {
			return reason
		}
	}
	switch {
	case p == "":
	case s.other != "" && p == rulesFile && !deleted:
		return fmt.Sprintf("%q is changed in what is scanned, and the rules of this scan are another file of the tree, %q: delete %s, or scan by it (hatch secrets: name it with --config; hatch leak: leave out --secrets-config)", p, s.other, rulesFile)
	case s.rules && p == rulesFile:
		return left(rulesFile, false, false)
	case path.Base(p) == ".gitleaksignore" && !deleted:
		return fmt.Sprintf("%q is a .gitleaksignore in what is scanned, which gitleaks reads to drop findings, and the scan refuses one at any path: rename it or delete it", p)
	case s.named[p]:
		return left(p, true, false)
	case s.explicit && p == rulesFile:
		return left(rulesFile, true, false)
	case s.files[p] && !strings.Contains(p, "gitleaks.toml"):
		return left(p, true, false)
	case strings.Contains(p, "gitleaks.toml") && !deleted:
		return fmt.Sprintf("%q holds gitleaks.toml, which gitleaks's default allow-list skips unread, and the scan refuses it: rename it", p)
	}
	return ""
}

// pathScan is what ignoredPath reads: the scope of a scan and the files its configs hold. rules is the switch of
// RunAllowingRules; explicit is a range or a staged change with a --config named, files its rules files, and other
// the one of the tree that stands where the root rules file does not.
type pathScan struct {
	g          gitrun.Git
	top, attrs string
	head       string // the commit whose tree is read whole; "" with --all
	scope      []string
	rules      bool
	explicit   bool
	files      map[string]bool
	other      string
	named      map[string]bool
	frozen     []fs.FileInfo
}

// rootConfigs is the name of each file of configs that is a regular file
// directly in top, the work tree's root: a link is none, and neither is a path
// that cannot be looked at. The folder is compared as a file, so a --config
// written through another spelling of the root still names it, and the file's
// name is compared as it is written.
func rootConfigs(top string, configs []string) map[string]bool {
	root, err := os.Stat(top)
	if err != nil {
		return nil
	}
	named := map[string]bool{}
	for _, c := range configs {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		file, err := os.Lstat(abs)
		if err != nil || !file.Mode().IsRegular() {
			continue
		}
		if folder, err := os.Stat(filepath.Dir(abs)); err == nil && os.SameFile(root, folder) {
			named[filepath.Base(abs)] = true
		}
	}
	return named
}

// configFiles is every file, link and folder on disk that reading a --config
// passes through: the path as written, each link its name leads to and the
// file at the end, each with the folders above it. Those outside the work tree
// match no path of it. A path is held as the file it is, so another case or
// spelling of its name on a system that reads both as one is the same file.
func configFiles(configs []string) []fs.FileInfo {
	var held []fs.FileInfo
	hold := func(p string) {
		for {
			if fi, err := os.Lstat(p); err == nil {
				held = append(held, fi)
			}
			up := filepath.Dir(p)
			if up == p {
				return
			}
			p = up
		}
	}
	for _, c := range configs {
		p, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if end, err := filepath.EvalSymlinks(p); err == nil {
			hold(end)
		}
		// 40 is past the links any system follows.
		for range 40 {
			hold(p)
			to, err := os.Readlink(p)
			if err != nil {
				break
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(p), to)
			}
			p = to
		}
	}
	return held
}

// extendsAPath is why a --config read from the work tree at top is refused for
// what it extends, or "": gitleaks reads that file from the tree too, and
// nothing holds it to the rules. A config that is read through no file or link
// of the tree is the caller's own and is not read here, and one that is gone is
// left to gitleaks.
func extendsAPath(top string, configs []string) string {
	root, err := os.Stat(top)
	if err != nil {
		return fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	for _, c := range configs {
		if !inTree(root, c) {
			continue
		}
		body, err := os.ReadFile(c) //nolint:gosec // the rules file the caller named
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Sprintf("--config %s cannot be read: %v", c, gitrun.Bare(err))
		}
		if err := NoExtendPath(body); err != nil {
			return fmt.Sprintf("--config %s is in the work tree, and a range or a staged change could loosen what it extends: %v", c, err)
		}
	}
	return ""
}

// inTree is whether reading config passes through the work tree whose folder
// is root.
func inTree(root fs.FileInfo, config string) bool {
	return slices.ContainsFunc(configFiles([]string{config}), func(held fs.FileInfo) bool { return os.SameFile(root, held) })
}

// extendDepth is how many [extend] paths gitleaks follows from a --config.
const extendDepth = 2

// heldConfigs is the configs a range or a staged change may not bring: each
// --config, and for one outside the work tree at top the file of the tree its
// [extend] path leads to, itself or through another outside file. A relative
// path is read from top, where gitleaks runs. An outside file is read for that
// path only; one that cannot be read is left to gitleaks. The reason is why a
// path cannot be told, or "".
func heldConfigs(top string, configs []string) (held []string, reason string) {
	root, err := os.Stat(top)
	if err != nil {
		return nil, fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	held = slices.Clone(configs)
	for _, c := range configs {
		at := c
		for hop := 0; hop < extendDepth && !inTree(root, at); hop++ {
			body, err := os.ReadFile(at) //nolint:gosec // a rules file the caller named, or one it extends
			if err != nil {
				break
			}
			next, err := extendPath(body)
			if err != nil {
				return nil, fmt.Sprintf("--config %s: %v", c, err)
			}
			if next == "" {
				break
			}
			if !filepath.IsAbs(next) {
				next = filepath.Join(top, next)
			}
			at = next
			if inTree(root, at) {
				held = append(held, at)
			}
		}
	}
	return held, ""
}

// sameAsAny is whether the file or link at p is one of held.
func sameAsAny(p string, held []fs.FileInfo) bool {
	if len(held) == 0 {
		return false
	}
	at, err := os.Lstat(p)
	return err == nil && slices.ContainsFunc(held, func(h fs.FileInfo) bool { return os.SameFile(at, h) })
}

// leftRegular is why a change of the root file name in scope is refused, or "":
// every commit that lists it leaves a regular file under exactly that name or,
// with mayDelete, nothing. A link, a submodule, and a name that differs by a
// line break are refused. With frozen, any commit that leaves something at
// name is.
func leftRegular(ctx context.Context, g gitrun.Git, top, attrs string, scope []string, name string, mayDelete, frozen bool) string {
	g.MaxOutput = maxOutput
	args := append([]string{"--attr-source=" + attrs, "log", "--no-show-signature", allSubmodules, pathDiffs, "--no-renames", "--raw", "-z", "--format="}, scope...)
	res, err := g.Run(ctx, top, withDisplay(args)...)
	if err != nil {
		return fmt.Sprintf("git could not read what a commit leaves at %q: %v", name, gitrun.Bare(err))
	}
	if res.Code != 0 {
		return fmt.Sprintf("git could not read what a commit leaves at %q", name)
	}
	// Each change is two fields, then the path. A commit's is ":<old mode> <new mode> <old> <new> <status>";
	// a merge's, in git's combined form, has a colon, a mode, a blob and a status for each of its parents
	// and then the merge's own mode and blob: "::<mode>... <mode> <blob>... <blob> <status>".
	fields := strings.Split(string(res.Stdout), "\x00")
	for i := 0; i+1 < len(fields); i++ {
		meta := strings.Fields(strings.Trim(fields[i], "\n"))
		if len(meta) == 0 {
			continue
		}
		parents := len(meta[0]) - len(strings.TrimLeft(meta[0], ":"))
		if parents < 1 || len(meta) != 2*parents+3 {
			continue
		}
		p := fields[i+1]
		i++
		if strings.Trim(p, "\n") != name {
			continue
		}
		mode := meta[parents] // what the commit leaves: its new mode, or a merge's own
		regular := mode == "100644" || mode == "100755"
		deleted := mode == "000000"
		if frozen && !deleted {
			return fmt.Sprintf("%q is named by --config, and what is scanned adds or changes it: a range or a staged change cannot bring the rules that scan it", name)
		}
		if p != name || (!regular && (!deleted || !mayDelete)) {
			if mayDelete {
				return fmt.Sprintf("%q is left as no regular file in what is scanned: only a regular file of that name, or its deletion, passes", name)
			}
			return fmt.Sprintf("%q is deleted, or left as no regular file, in what is scanned: only an added or changed regular file of that name passes", name)
		}
	}
	return ""
}

// treeCommit is a root commit of the work tree's tracked files as they are on
// disk, unstaged edits included: the tree of git stash create, or of HEAD when
// nothing is changed. It is an object and no more: no ref, stash or work tree
// moves. A reason is why it cannot be made.
func treeCommit(ctx context.Context, g gitrun.Git, top, attrs string) (string, string) {
	if _, err := g.Commit(ctx, top, "HEAD"); errors.Is(err, gitrun.ErrNoCommit) {
		return "", "git reports no commit in this repository, so there is no work tree to record"
	} else if err != nil {
		return "", "git could not read HEAD: " + gitrun.Bare(err).Error()
	}
	if g.R == nil {
		return "", "the Git has no go-gitrun: make it with gitrun.Open"
	}
	if marked, why := markedFiles(ctx, g, top); why != "" {
		return "", why
	} else if len(marked) > 0 {
		return "", "the index marks " + strings.Join(marked, ", ") + " as unchanged or as left out of the work tree, so git's record of the work tree would not read what is on disk: clear the mark (git update-index --no-assume-unchanged, --no-skip-worktree)"
	}
	// The snapshot is go-gitrun's check that nothing a repository's settings run is in the way (a filter, a
	// submodule's own config, a merge in progress); the tree is not its commit's, which stands on git's stat cache.
	if _, err := g.R.Snapshot(ctx, top); err != nil {
		return "", "git could not record the work tree: " + gitrun.Bare(err).Error()
	}
	t, reason := trackedTree(ctx, g, top, attrs)
	if reason != "" {
		return "", reason
	}
	c, err := g.R.CommitTree(ctx, top, t, "", "hatch secrets: the work tree")
	if err != nil {
		return "", "git could not make the commit of the work tree: " + gitrun.Bare(err).Error()
	}
	return strings.TrimSpace(c), ""
}

// stagedCommit is the range of a commit of the index's tree on HEAD (alone,
// when there is no HEAD), as its object and no more: no ref, no index and no
// work tree moves, and the object is left for git gc. A reason is why it
// cannot be made, an unmerged index among them.
func stagedCommit(ctx context.Context, g gitrun.Git, top string) (string, string) {
	head, err := g.Commit(ctx, top, "HEAD")
	if errors.Is(err, gitrun.ErrNoCommit) {
		head = ""
	} else if err != nil {
		return "", "git could not read HEAD: " + gitrun.Bare(err).Error()
	}
	// write-tree is the one call that reads the index the caller names: a
	// hook of git commit -a or git commit <path> is handed another file than
	// .git/index. It takes that file's lock and writes its cache tree back.
	if g.R == nil {
		return "", "the Git has no go-gitrun: make it with gitrun.Open"
	}
	tree, err := g.R.WriteTree(ctx, top, callerIndex(ctx, g, top))
	if err != nil {
		if ex, ok := errors.AsType[*gg.Exited](err); ok && bytes.Contains(ex.Stderr, []byte("lock")) {
			return "", "git could not write the index as a tree because its lock is held by another git (is GIT_INDEX_FILE the index being committed?), so the staged change cannot be read"
		}
		return "", "git could not write the index as a tree (an unmerged path?), so the staged change cannot be read: " + gitrun.Bare(err).Error()
	}
	c, err := g.R.CommitTree(ctx, top, strings.TrimSpace(tree), head, "hatch secrets: the staged change")
	if err != nil {
		return "", "git could not make the commit of the staged change: " + gitrun.Bare(err).Error()
	}
	c = strings.TrimSpace(c)
	if head == "" {
		return c, ""
	}
	return head + ".." + c, ""
}

// refCommit is the full name of the commit ref names, or a reason it names
// none: git rev-parse --verify of <ref>^{commit}, after --end-of-options, so
// a ref that starts with a dash is read as a name.
func refCommit(ctx context.Context, g gitrun.Git, top, ref string) (string, string) {
	c, err := g.Commit(ctx, top, ref)
	if _, exited := gitrun.Code(err); exited {
		err = gitrun.ErrNoCommit
	}
	if err != nil && !errors.Is(err, gitrun.ErrNoCommit) {
		return "", "git could not read the ref: " + gitrun.Bare(err).Error()
	}
	if err != nil || c == "" || strings.ContainsAny(c, " \t\n-") {
		return "", fmt.Sprintf("git knows no commit named %q, so there is no history to scan", ref)
	}
	return c, ""
}

// callerIndex is the caller's GIT_INDEX_FILE, made absolute, when it is a file
// directly in the git folder of the work tree being scanned, and "" otherwise.
// Every index git hands a hook (index, index.lock, next-index-<pid>.lock) is
// there, a linked work tree's own folder included. A hook of another repository,
// or of another work tree of this one, hands its index to a run on this folder
// with --dir, and that is not this work tree's staged change: write-tree on it
// would read what is not here, so it is dropped, as it was before.
func callerIndex(ctx context.Context, g gitrun.Git, top string) string {
	idx := os.Getenv("GIT_INDEX_FILE")
	if idx == "" {
		return ""
	}
	abs, err := filepath.Abs(idx)
	if err != nil {
		return ""
	}
	file, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return ""
	}
	out, err := g.Read(ctx, top, []string{"rev-parse", "--absolute-git-dir"}, gitrun.Expr)
	if err != nil {
		return ""
	}
	folder, err := filepath.EvalSymlinks(strings.TrimSpace(out))
	if err != nil || filepath.Dir(file) != folder {
		return ""
	}
	return abs
}

// rangeCount is how many commits of the range gitleaks v8.30.1 will scan: the
// commits that change the text of a file, a merge by its diff against its first parent. A commit that only
// deletes a whole file, changes its mode or adds an empty file changes none (a rename is a deletion and an
// addition of the whole file, as the scan reads it, so it counts), and gitleaks does not
// count it; one that only removes lines from a file it does count. The patch says it, as gitleaks reads it: a
// commit with a hunk in a file that is not deleted, every file as text (--numstat prints - for
// a binary file even under --text, so it cannot say), and the attributes are the
// empty tree's, so none turns a file's diff off. A gitleaks bump
// can move this set, and the real-gitleaks test shows it.
func rangeCount(ctx context.Context, g gitrun.Git, top, tree, rng string) (int, error) {
	var c patchCount
	res, err := g.Stream(ctx, top, &c, withDisplay([]string{"--attr-source=" + tree, "log", binaryAsText, mergeDiffs, noRenames, noSignature, allSubmodules, "-p", "-U0", "--no-color", "--no-ext-diff", "--no-textconv", "--format=commit %H", rng})...)
	if err != nil {
		return 0, fmt.Errorf("git could not count the commits of the range (read %d bytes of git's patch): %w", c.read, gitrun.Bare(err))
	}
	if res.Code != 0 {
		return 0, errors.New("git could not read the range: name <base>..<head> as git knows them")
	}
	return c.finish(), nil
}

// history is why the repository's history cannot be scanned, or "": git
// reports no commit, or its config sets format.pretty.
func history(ctx context.Context, g gitrun.Git, top string) string {
	out, err := g.Read(ctx, top, []string{"rev-list", "--count", "--end-of-options"}, gitrun.Expr, "HEAD")
	if _, exited := gitrun.Code(err); exited {
		return "git reports no commit in this repository"
	}
	if err != nil {
		return "git could not count the commits: " + gitrun.Bare(err).Error()
	}
	if n, err := strconv.Atoi(strings.TrimSpace(out)); err != nil || n < 1 {
		return "git reports no commit in this repository"
	}
	return formatPretty(ctx, g, top)
}

// formatPretty is why gitleaks would read no commit of the repository, or "":
// the config sets format.pretty.
func formatPretty(ctx context.Context, g gitrun.Git, top string) string {
	// format.pretty set: gitleaks reads git's log in that format, reads no
	// commit, and exits 0. git config exits 1 when the key is unset.
	if g.R == nil {
		return "the Git has no go-gitrun: make it with gitrun.Open"
	}
	set, err := g.R.FormatPretty(ctx, top)
	if err != nil {
		return "git could not read its configuration, so format.pretty cannot be ruled out: " + gitrun.Bare(err).Error()
	}
	if set {
		return "the repository's config sets format.pretty, which makes gitleaks v8.30.1 read no commit and exit 0: unset it"
	}
	return ""
}

// find is the gitleaks the caller names: a path as it is, or a name looked up
// on PATH. It is never fetched and has no other default.
func find(name string) (string, error) {
	if strings.ContainsAny(name, `/\`) {
		abs, err := filepath.Abs(name)
		if err != nil {
			return "", fmt.Errorf("gitleaks's path cannot be resolved: %w", gitrun.Bare(err))
		}
		return abs, nil
	}
	p, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("%s not found on PATH: name the caller's pinned gitleaks with --gitleaks", name)
		}
		return "", fmt.Errorf("%s cannot be found: %w", name, err)
	}
	return filepath.Abs(p)
}

// pathDiffs is the log option that lists the paths a merge adds of its own: a
// path counts only where the merge's file differs from every parent's, so what
// a merge of main brings from main's side is not the merge's, and a conflict
// resolved with a file neither parent had still is. Read against the first
// parent alone, a merge of a main that changed .gitleaks.toml was refused for
// main's change. The text gitleaks reads stays mergeDiffs.
const pathDiffs = "--diff-merges=combined"

// mergeDiffs is the log option that shows a merge's own diff, against its
// first parent: what the merge adds that main did not hold. A secret written
// only in the resolution is in it, and so is what the side branch brought,
// which its own commits showed already. --cc would show the resolution alone,
// in a combined format gitleaks does not read.
const mergeDiffs = "--diff-merges=first-parent"

// noFilters is what keeps a repository's own diff.external and textconv driver
// from changing the text gitleaks reads: its own git log -p passes neither.
const noFilters = "--no-ext-diff --no-textconv"

// binaryAsText makes git print the diff of a file it judges binary, as one NUL
// byte does, as it would a text file's: without it gitleaks reads nothing of
// the file and --numstat prints - for it.
const binaryAsText = "--text"

// noRenames makes git print a rename as a deletion of the old path and an addition of the new one, with the
// whole content under the new name. Git's default pairs them, and a pure rename has no hunk, so gitleaks read
// nothing of a file renamed in the range: not under the old name (the path rule skips a deletion) and not
// under the new one. The path rules read a rename the same way.
const noRenames = "--no-renames"

// noSignature keeps a signature check, and the program a configuration names for it, out of the log gitleaks and the
// count read.
const noSignature = "--no-show-signature"

// allSubmodules lists a submodule's entry whatever the repository's own files say of it: only the option, and no
// setting, outranks a submodule's own.
const allSubmodules = "--ignore-submodules=none"

// markedFiles names each tracked file the index marks assume-unchanged or skip-worktree, as git's own snapshot of the
// work tree leaves it out, and a reason when it cannot say.
func markedFiles(ctx context.Context, g gitrun.Git, top string) ([]string, string) {
	g.MaxOutput = maxOutput
	res, err := g.Run(ctx, top, "ls-files", "-v", "-z")
	if err != nil {
		return nil, "git could not list the files of the index: " + gitrun.Bare(err).Error()
	}
	var out []string
	for e := range strings.SplitSeq(string(res.Stdout), "\x00") {
		// A tag, a space and the path: a lower-case tag is assume-unchanged, S is skip-worktree.
		if len(e) > 2 && (e[0] >= 'a' && e[0] <= 'z' || e[0] == 'S') {
			out = append(out, strconv.Quote(e[2:]))
		}
	}
	return out, ""
}

// Git's empty trees: the attributes of a tree that holds no file.
const (
	emptyTreeSHA1   = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	emptyTreeSHA256 = "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"
)

// attrTree is the empty tree's id in the repository's object format, the
// source every git call reads its attributes from, or an error naming why
// there is none: a git older than 2.42 has no GIT_ATTR_SOURCE, and a scan
// without it would read the branch's own .gitattributes.
func attrTree(ctx context.Context, g gitrun.Git, top string) (string, error) {
	v, err := g.Read(ctx, top, []string{"version"}, gitrun.Expr)
	if err != nil {
		return "", fmt.Errorf("git's version cannot be read: %w", gitrun.Bare(err))
	}
	if err := CheckGitVersion(v); err != nil {
		return "", err
	}
	f, err := g.Read(ctx, top, []string{"rev-parse", "--show-object-format"}, gitrun.Expr)
	if err != nil {
		return "", fmt.Errorf("git's object format cannot be read: %w", gitrun.Bare(err))
	}
	switch strings.TrimSpace(f) {
	case "sha1":
		return emptyTreeSHA1, nil
	case "sha256":
		return emptyTreeSHA256, nil
	}
	return "", errors.New("git's object format is neither sha1 nor sha256, so its empty tree is not known")
}

var versionLine = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)`)

// CheckGitVersion is an error unless the line git --version printed names 2.42
// or later, the first git whose GIT_ATTR_SOURCE this scan needs.
func CheckGitVersion(line string) error {
	m := versionLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return &gitrun.Told{Words: "git's version cannot be read, so GIT_ATTR_SOURCE cannot be relied on"}
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 42) {
		return &gitrun.Told{Words: fmt.Sprintf("git %d.%d is older than 2.42 and has no GIT_ATTR_SOURCE, so a .gitattributes of the branch could hide a file from gitleaks: use git 2.42 or later", major, minor)}
	}
	return nil
}
