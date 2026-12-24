package leak

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
)

// --names-history is the names step's reading over another set of commits, every one a named commit reaches, with
// an output of its own. It never stands for the check before a push. No text git wrote is in that output, since it
// can quote a path or a line: every failed read has fixed words.

// hitsListed is the most hits a --names-history run lists; the rest are counted.
const hitsListed = 1000

// notPush is what every --names-history run says of itself.
const notPush = "this is no push check: hooks, public-text and secrets did not run"

// notWhole is why a read failed, where no narrower words say it.
const notWhole = "it could not be read whole (an object the clone does not hold, a commit git cannot give as " +
	"stored, or a read or a pattern past its cap or time)"

// ownWords is a failed read whose text is this package's own, such as a place and a size, and git's none.
type ownWords string

func (e ownWords) Error() string { return string(e) }

// historyUsage is what is wrong with a --names-history run's arguments and environment, or nil.
func historyUsage(environ []string, rev string, beside bool) error {
	set := func(name string) bool {
		return slices.ContainsFunc(environ, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	}
	switch {
	case beside:
		return errors.New("only --names-list-env and --timeout may stand beside --names-history")
	case rev == "":
		return errors.New("--names-history names a commit")
	case set(RefsVar):
		return errors.New(RefsVar + " is set: --names-history is no push check and runs outside a hook")
	// Each moves what git takes a commit's parents to be.
	case set("GIT_GRAFT_FILE"), set("GIT_SHALLOW_FILE"):
		return errors.New("GIT_GRAFT_FILE or GIT_SHALLOW_FILE is set, so the history is not the commits' own")
	}
	return nil
}

const inTime = "it did not end in time"

// timedOut is whether err is a read that ran out of time.
func timedOut(err error) bool {
	return errors.Is(err, gg.ErrDeadline) || errors.Is(err, context.DeadlineExceeded)
}

// readFailed is why a read failed, in words of this check's or hatch's own.
func readFailed(err error) string {
	if own, ok := errors.AsType[ownWords](err); ok {
		return own.Error()
	}
	if told, ok := errors.AsType[*gitrun.Told](err); ok {
		if timedOut(told.Cause) {
			return told.Words + ": " + inTime
		}
		return told.Words
	}
	switch {
	case errors.Is(err, gg.ErrPastCap):
		return "past the cap of a read"
	case timedOut(err):
		return inTime
	}
	return notWhole
}

// inWords is err for a message of the push check: it says readFailed's fixed words, as git's own text can quote a path
// or a line, and errors.Is finds err through it.
func inWords(err error) error { return worded{err} }

type worded struct{ err error }

func (w worded) Error() string { return readFailed(w.err) }

func (w worded) Unwrap() error { return w.err }

// namesHistory runs --names-history in dir and returns its exit code.
func (r *runner) namesHistory(dir, listVar, rev string) (code int) {
	fail := func(line string) int {
		return say(r.stderr, exitError, "hatch leak: names: %s\n", line)
	}
	list := value(r.environ, listVar)
	if list == "" {
		return fail(listVar + " is not set: the private-names list is required")
	}
	var err error
	if r.git, err = gitrun.OpenLogin(r.timeout, gitrun.MaxListing); err != nil {
		return fail("git cannot be run")
	}
	if r.top, err = r.git.Top(r.ctx, dir); err != nil {
		return fail("the work tree's top cannot be read")
	}
	// As at a first push: the whole history, and no exemption, since no base ref holds one.
	r.namesList, r.onNames, r.first = list, true, true
	classes, err := loadNames(list, r.top)
	if err != nil {
		return fail(err.Error())
	}
	if problem := r.cutHistory(); problem != "" {
		return fail(problem)
	}
	head, err := r.git.Commit(r.ctx, r.top, rev)
	if err != nil {
		return fail("--names-history names no commit of this clone")
	}
	// Every read from here is of the objects alone, but the clone's refs.
	clone := r.top
	tmp, problem := r.objectsOnly()
	if tmp != "" {
		defer func() {
			if err := os.RemoveAll(tmp); err != nil {
				code = fail("the folder it read through cannot be removed")
			}
		}()
	}
	if problem != "" {
		return fail(problem)
	}
	if say(r.stdout, exitOK, "hatch leak: names over the history of %s; %s. Not read: ref names, the content of "+
		"submodules, and all that is not in git (issues, pull requests, releases)\n", head, notPush) != exitOK {
		return exitError
	}
	if err := r.exemptUnused(head); err != nil {
		return fail("whether the commit holds " + exemptFile + " cannot be read")
	}
	got, problem := r.readHistory(classes, clone, head)
	if problem != "" {
		return fail(problem)
	}
	return r.sayHistory(got, len(classes))
}

// cutHistory is why this clone's history is not all there as the commits hold it, or "".
func (r *runner) cutHistory() string {
	ask := func(args ...string) (string, bool) {
		res, err := r.git.Run(r.ctx, r.top, append([]string{"rev-parse"}, args...)...)
		return strings.TrimRight(string(res.Stdout), "\r\n"), err == nil && res.Code == 0
	}
	shallow, ok := ask("--is-shallow-repository")
	if !ok || shallow != "false" {
		return "the clone is shallow, or whether it is cannot be read, so the history is not all here"
	}
	grafts, ok := ask("--git-path", "info/grafts")
	if !ok || grafts == "" {
		return "where the clone's graft file would be cannot be read"
	}
	if !filepath.IsAbs(grafts) {
		grafts = filepath.Join(r.top, grafts)
	}
	st, err := os.Stat(grafts)
	if errors.Is(err, os.ErrNotExist) || err == nil && st.Size() == 0 {
		return ""
	}
	return "the clone has a graft file, so its history is not the commits' own"
}

// objectsOnly points r at a repository borrow makes, for a run that reads there everything but the refs. tmp is the
// folder to remove, or "".
func (r *runner) objectsOnly() (tmp, problem string) {
	tmp, top, problem := r.borrow()
	if problem == "" {
		r.top, r.content = top, top
	}
	return tmp, problem
}

// contentTop is the folder the content of a commit or a range is read in, its patch and its line counts: one borrow
// makes at the first such read and kept for the run, which dropBorrowed removes.
func (r *runner) contentTop() (string, error) {
	if r.content == "" {
		tmp, top, problem := r.borrow()
		r.borrowed = tmp
		if problem != "" {
			return "", errors.New(problem)
		}
		r.content = top
	}
	return r.content, nil
}

// dropBorrowed removes the folder contentTop made, if it made one.
func (r *runner) dropBorrowed() {
	if r.borrowed == "" {
		return
	}
	if err := os.RemoveAll(r.borrowed); err != nil {
		// The run's own exit code stands: the folder holds no file of the clone's.
		say(r.stderr, exitOK, "hatch leak: the folder it read through cannot be removed\n")
	}
	r.borrowed, r.content = "", ""
}

// borrow makes a new repository that borrows the objects of the one at r.top and holds no file and no index, so what
// is read there is an object, and one that is not there is an error. tmp is the folder to remove, or "", and top the
// repository's work tree, which holds no file.
func (r *runner) borrow() (tmp, top, problem string) {
	const not = "a folder to read the objects through cannot be made"
	ask := func(args ...string) (string, bool) {
		res, err := r.git.Run(r.ctx, r.top, append([]string{"rev-parse"}, args...)...)
		return strings.TrimRight(string(res.Stdout), "\r\n"), err == nil && res.Code == 0
	}
	objects, ok := ask("--path-format=absolute", "--git-path", "objects")
	format, ok2 := ask("--show-object-format")
	if !ok || !ok2 || objects == "" || strings.ContainsAny(objects, "\r\n") {
		return "", "", "where the clone's objects are cannot be read"
	}
	tmp, err := os.MkdirTemp("", "hatch-leak-objects-")
	if err != nil {
		return "", "", not
	}
	res, err := r.git.Run(r.ctx, tmp, "init", "--quiet", "--template=", "--object-format="+format)
	if err != nil || res.Code != 0 {
		return tmp, "", not
	}
	info := filepath.Join(tmp, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return tmp, "", not
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(filepath.ToSlash(objects)+"\n"), 0o600); err != nil {
		return tmp, "", not
	}
	if top, err = r.git.Top(r.ctx, tmp); err != nil {
		return tmp, "", not
	}
	return tmp, top, ""
}

// exemptUnused says that the named commit's .hatch-exempt was not used, when it holds one.
func (r *runner) exemptUnused(head string) error {
	meta, err := r.entry(head, exemptFile)
	if err == nil && meta != "" {
		if say(r.stdout, exitOK, "hatch leak: names: %s does not hold here and was not used\n", exemptFile) != exitOK {
			return errors.New("the output cannot be written")
		}
	}
	return err
}

// historyRead is what a --names-history run read and found.
type historyRead struct {
	hits                 []string
	commits, files, tags int
	noCommit             int // the tag objects that name a tree or a blob
}

// readHistory reads every commit head reaches and the tags of those commits, or says in fixed words what it could
// not read.
func (r *runner) readHistory(classes []class, clone, head string) (historyRead, string) {
	var got historyRead
	base, err := r.emptyBase()
	if err != nil {
		return got, "the empty tree cannot be read"
	}
	entries, err := r.git.R.Log(r.ctx, r.top, "", head)
	if err != nil {
		return got, "the history cannot be read: " + readFailed(err)
	}
	changes, err := r.changes(span{base: base, head: head})
	if err != nil {
		return got, "the history cannot be read: " + readFailed(err)
	}
	for _, c := range changes {
		n, hits, _, err := r.scanChange(classes, c)
		if err != nil {
			return got, "commit " + c.head + " cannot be read: " + readFailed(err)
		}
		got.files += n
		got.hits = append(got.hits, hits...)
	}
	hits, err := r.commitHits(classes, entries)
	if err != nil {
		return got, "the commits' headers cannot be read: " + readFailed(err)
	}
	got.hits = append(got.hits, hits...)
	got.commits = len(entries)
	reached := make(map[string]bool, len(entries))
	for _, e := range entries {
		reached[e.ID] = true
	}
	if err := r.readTags(classes, clone, reached, &got); err != nil {
		return got, "the annotated tags cannot be read: " + readFailed(err)
	}
	return got, ""
}

// readTags reads the text of every annotated tag object the clone holds, whether a ref names it or not, whose
// commit is reached, a tag of a tag included.
func (r *runner) readTags(classes []class, clone string, reached map[string]bool, got *historyRead) error {
	g := r.git
	g.MaxOutput = 64 << 20
	// A ref that names an object the clone does not hold fails here: its tag would be passed over in the list below.
	if res, err := g.Run(r.ctx, clone, "for-each-ref", "--format=%(objecttype)"); err != nil || res.Code != 0 {
		return errors.New("the clone's refs cannot be read")
	}
	res, err := g.Run(r.ctx, r.top, "cat-file", "--batch-all-objects", "--unordered", "--batch-check=%(objecttype) %(objectname)")
	if err != nil || res.Code != 0 {
		return errors.New("the clone's objects cannot be listed")
	}
	var ids []string
	for line := range strings.Lines(string(res.Stdout)) {
		// An object git cannot read is listed with another word, and could be a tag.
		kind, id, ok := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch {
		case !ok || !full(id) || !slices.Contains([]string{"blob", "commit", "tag", "tree"}, kind):
			return ownWords("an object of the clone cannot be read")
		case kind == "tag":
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	objs, err := r.git.Objects(r.ctx, r.top, "tag", ids)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	text := make(map[string]string, len(ids))
	for i, id := range ids {
		text[id] = string(objs[i])
	}
	for _, id := range ids {
		kind, target, err := tagged(text, id)
		switch {
		case err != nil:
			return err
		case kind != "commit":
			got.noCommit++
		case reached[target]:
			hits, err := tagHits(classes, "tag object "+id, text[id])
			if err != nil {
				return err
			}
			got.hits = append(got.hits, hits...)
			got.tags++
		}
	}
	return nil
}

// tagged is what the tag object id names at the end of its chain of tags: its kind and object name.
func tagged(text map[string]string, id string) (kind, target string, err error) {
	for range 16 {
		object, rest, _ := strings.Cut(text[id], "\n")
		typed, _, _ := strings.Cut(rest, "\n")
		target, ok := strings.CutPrefix(object, "object ")
		kind, ok2 := strings.CutPrefix(typed, "type ")
		if !ok || !ok2 || !full(target) {
			return "", "", ownWords("a tag's chain of tags does not resolve: a tag in it names no object this check can read")
		}
		if kind != "tag" {
			return kind, target, nil
		}
		id = target
	}
	return "", "", ownWords("a tag's chain of tags does not resolve: it is more than 16 tags deep")
}

// sayHistory prints what a run found and returns its exit code.
func (r *runner) sayHistory(got historyRead, entries int) int {
	note := r.shortNote()
	if got.noCommit > 0 {
		note += fmt.Sprintf("; annotated tags that name no commit, not read: %d", got.noCommit)
	}
	if len(got.hits) > 0 {
		listed, more := got.hits, ""
		if len(listed) > hitsListed {
			listed, more = listed[:hitsListed], fmt.Sprintf("\n  and %d more", len(got.hits)-hitsListed)
		}
		if say(r.stderr, exitRefused, "hatch leak: names: %d hits, none of them printed%s:\n  %s%s\n",
			len(got.hits), note, strings.Join(listed, "\n  "), more) != exitRefused {
			return exitError
		}
		return say(r.stdout, exitRefused, "hatch leak: names refused; %s\n", notPush)
	}
	return say(r.stdout, exitOK, "hatch leak: names ok, %d commits, %d files and %d tags, %d entries%s; %s\n",
		got.commits, got.files, got.tags, entries, note, notPush)
}

// say writes one line of a --names-history run and returns code, or exitError when it cannot be written: a result
// nobody could read is no result.
func say(w io.Writer, code int, format string, a ...any) int {
	if _, err := fmt.Fprintf(w, format, a...); err != nil {
		return exitError
	}
	return code
}
