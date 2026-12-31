// Package words is the words half of hatch oscode: it finds the code that knows one operating system
// by what it says, which is its imports, modes, separators, paths, variables and program names, and
// TMPDIR set alone. It reports golden text that holds one system's path or variable.
//
// Built on: go/ast, mvdan.cc/sh, the YAML parser, internal/gitrun, which lists the files git knows,
// and the falling list of oscode/fall.
// Adds: the built-in table of words, and the scan.
// Configured by: the caller: its own words, its list, its golden files and the base to hold the list to.
package words

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/oscode"
	"github.com/birdtable/hatch/internal/oscode/fall"
)

const usage = `usage: hatch oscode words [flags] [changed file...]

Finds the code that knows one operating system by what it says. With no file it reads the whole tree
git tracks; with changed files (as git names them, from the root) it reads each one, and for a Go file
its whole package.

  --dir DIR          a folder of the work tree (default ".")
  --words FILE       the project's own rows, added to the built-in table: "id | kind | word | match | home | why | instead"
  --list FILE        the places not yet mended: file, id, count and reason, tab-split. Exact, and it only falls
  --base REV         what the list is held to, at its merge base with HEAD (default "origin/main")
  --write REASON     rewrite the list first: counts are lowered and dead lines dropped. The first list,
                     with none at the merge base, takes every hit with REASON
  --golden PATHSPEC  golden files to read, a git pathspec; give it again for more. Their hits are
                     reported and are never red

matches: rooted, first, first-any, env, env-any, envs, suffix, text, unescaped, file, build,
import, selector, name, compared, mode, octal

exit codes of hatch oscode words:
  0  green
  1  red: a hit with no line, a list that is not exact or that grew, or a file that cannot be read
  2  a usage or run error
`

// Half is the words half of hatch oscode.
func Half() oscode.Half {
	return oscode.Half{Name: "words", Summary: "words and paths one system alone has, and TMPDIR set alone", Run: run}
}

// A repeated is a flag given any number of times.
type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

type options struct {
	dir, words, list, base, write string
	golden                        repeated
	changed                       []string
}

// A printer writes lines for a reader: a failed write changes no exit code.
type printer struct{ w io.Writer }

func (p printer) say(format string, a ...any) {
	fmt.Fprintf(p.w, format, a...) //nolint:errcheck // see printer
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var o options
	errs := printer{stderr}
	f := flag.NewFlagSet("hatch oscode words", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { errs.say("%s", usage) }
	f.StringVar(&o.dir, "dir", ".", "")
	f.StringVar(&o.words, "words", "", "")
	f.StringVar(&o.list, "list", "", "")
	f.StringVar(&o.base, "base", "origin/main", "")
	f.StringVar(&o.write, "write", "", "")
	f.Var(&o.golden, "golden", "")
	if err := f.Parse(args); err != nil {
		return oscode.Usage
	}
	if o.write != "" && o.list == "" {
		errs.say("hatch oscode words: --write needs --list\n")
		return oscode.Usage
	}
	for _, p := range f.Args() {
		o.changed = append(o.changed, path.Clean(filepath.ToSlash(p)))
	}
	code, err := check(ctx, o, printer{stdout})
	if err != nil {
		errs.say("hatch oscode words: %v\n", err)
		return oscode.Usage
	}
	return code
}

// A tree is the repository the check reads.
type tree struct {
	git  gitrun.Git
	root string
}

func open(ctx context.Context, dir string) (tree, error) {
	git, err := gitrun.Open(10*time.Second, gitrun.MaxListing)
	if err != nil {
		return tree{}, fmt.Errorf("git cannot be run: %w", err)
	}
	root, err := git.Top(ctx, dir)
	if err != nil {
		return tree{}, fmt.Errorf("%s is in no work tree: %w", dir, gitrun.Bare(err))
	}
	return tree{git, root}, nil
}

// read is a file's bytes; ok is false for a name that is no regular file: deleted, a link, a submodule.
func (t tree) read(rel string) (data []byte, ok bool, err error) {
	full := filepath.Join(t.root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("the file system says: %w", gitrun.Bare(err))
	}
	data, err = os.ReadFile(full) //nolint:gosec // a tracked file of the repository the caller named
	if err != nil {
		return nil, false, fmt.Errorf("the file system says: %w", gitrun.Bare(err))
	}
	return data, true, nil
}

// skipped is whether a path is under a folder that holds no code of the project's.
func skipped(rel string) bool {
	for part := range strings.SplitSeq(path.Dir(rel), "/") {
		if part == "testdata" || part == "vendor" {
			return true
		}
	}
	return false
}

// chosen is the files of all to read: all of them, or the changed ones, with the rest of each changed
// Go file's package. seen says which names the run has judged, a deleted one included.
func chosen(all, changed []string) (files []string, seen func(string) bool) {
	if len(changed) == 0 {
		return all, func(string) bool { return true }
	}
	named, dirs := map[string]bool{}, map[string]bool{}
	for _, c := range changed {
		named[c] = true
		if path.Ext(c) == ".go" {
			dirs[path.Dir(c)] = true
		}
	}
	seen = func(p string) bool { return named[p] || path.Ext(p) == ".go" && dirs[path.Dir(p)] }
	for _, p := range all {
		if seen(p) {
			files = append(files, p)
		}
	}
	return files, seen
}

// unknown names each changed file that git neither tracks nor held at the merge base, so a name
// misspelled or not yet added does not pass in silence. A deleted one was held there.
func (t tree) unknown(ctx context.Context, base string, changed, tracked []string) []string {
	var out []string
	mb, noBase := t.git.MergeBase(ctx, t.root, base, "HEAD")
	for _, c := range changed {
		if slices.Contains(tracked, c) {
			continue
		}
		there := false
		if noBase == nil {
			var err error
			_, there, err = fall.At(ctx, t.git, t.root, mb, c)
			there = there && err == nil
		}
		if !there {
			out = append(out, c+": git neither tracks it nor has it at the merge base, so it was not read")
		}
	}
	return out
}

// A result is what the scan of a tree gave.
type result struct {
	hits   []hit
	golden []hit    // reported, never red
	broken []string // files that could not be read or parsed
	notes  []string // what was not read, and why
}

func (t tree) scan(table []word, files []string) result {
	var out result
	var goFiles []goFile
	for _, rel := range files {
		if skipped(rel) {
			continue
		}
		src, ok, err := t.read(rel)
		switch {
		case err != nil:
			out.broken = append(out.broken, fmt.Sprintf("%s cannot be read: %v", rel, err))
		case !ok:
		case path.Ext(rel) == ".go":
			f, err := parseGo(rel, src)
			if err != nil {
				out.broken = append(out.broken, err.Error())
				continue
			}
			goFiles = append(goFiles, f)
		default:
			hits, notes, err := scanTemps(rel, src)
			if err != nil {
				out.broken = append(out.broken, err.Error())
			}
			out.hits = append(out.hits, hits...)
			out.notes = append(out.notes, notes...)
		}
	}
	hits, notes := scanGo(table, goFiles)
	out.hits = append(out.hits, hits...)
	out.notes = append(out.notes, notes...)
	return out
}

// golden reads the golden files the pathspecs name.
func (t tree) golden(ctx context.Context, table []word, specs []string, seen func(string) bool, out *result) error {
	done := map[string]bool{}
	for _, spec := range specs {
		list, err := t.git.Read(ctx, t.root, []string{"ls-files", "-z", "--"}, gitrun.Expr, spec)
		if err != nil {
			return fmt.Errorf("the golden files of --golden %s cannot be listed: %w", spec, err)
		}
		if list == "" {
			return fmt.Errorf("--golden %s names no file git tracks", spec)
		}
		for rel := range strings.SplitSeq(list, "\x00") {
			if rel == "" || done[rel] || !seen(rel) {
				continue
			}
			done[rel] = true
			t.goldenFile(table, rel, out)
		}
	}
	return nil
}

func (t tree) goldenFile(table []word, rel string, out *result) {
	src, ok, err := t.read(rel)
	switch {
	case err != nil:
		out.broken = append(out.broken, fmt.Sprintf("%s cannot be read: %v", rel, err))
	case !ok:
	case bytes.IndexByte(src, 0) >= 0:
		out.notes = append(out.notes, rel+": a binary golden file is not read")
	default:
		out.golden = append(out.golden, scanGolden(table, rel, src)...)
	}
}

// tables is the built-in table with the project's rows, and the ids of the project's rows.
func (t tree) tables(file string) (all, own []word, err error) {
	texts := [][]byte{builtinWords}
	if file != "" {
		data, ok, err := t.read(file)
		if err != nil || !ok {
			return nil, nil, fmt.Errorf("the words file %s cannot be read", file)
		}
		texts = append(texts, data)
	}
	all, err = table(texts...)
	if err != nil {
		return nil, nil, fmt.Errorf("the words: %w", err)
	}
	built, err := table(builtinWords)
	if err != nil {
		return nil, nil, fmt.Errorf("the built-in words: %w", err)
	}
	return all, all[len(built):], nil
}

// isWords is whether text is a project's words file with a row.
func isWords(text []byte) bool {
	built, err := table(builtinWords)
	if err != nil {
		return false
	}
	all, err := table(builtinWords, text)
	return err == nil && len(all) > len(built)
}

// ownDoor opens the list for the project's rows that its words file did not hold at the merge base,
// and says where that file is new or lost its name.
func (t tree) ownDoor(ctx context.Context, file, base string, own []word) (fall.Door, fall.Result, error) {
	var said fall.Result
	mb, err := t.git.MergeBase(ctx, t.root, base, "HEAD")
	if err != nil {
		return nil, said, fmt.Errorf("no merge base of %s and HEAD to hold the list to (fetch it, or give --base): %w", base, err)
	}
	var was []word
	text, there, err := fall.Held(ctx, t.git, t.root, mb, file)
	if err != nil {
		return nil, said, fmt.Errorf("the words file: %w", err)
	}
	if there {
		if was, err = table(text); err != nil {
			return nil, said, fmt.Errorf("the words at the merge base: %w", err)
		}
	} else {
		lost, err := fall.Lost(ctx, t.git, t.root, mb, isWords)
		if err != nil {
			return nil, said, fmt.Errorf("the words file: %w", err)
		}
		if lost == "" {
			said.Notes = []string{file + " is not at the merge base, so its rows are taken as new"}
		} else {
			said.Problems = []string{fmt.Sprintf("%s is not at the merge base, and %s, which this change removes, reads as a words file: move it with its rows, and change them in a later change", file, lost)}
		}
	}
	lost := len(said.Problems) > 0
	return func(id string) (string, bool) {
		named := func(w word) bool { return w.id == id }
		return "row added in " + file, !lost && slices.ContainsFunc(own, named) && !slices.ContainsFunc(was, named)
	}, said, nil
}

func check(ctx context.Context, o options, out printer) (int, error) {
	t, err := open(ctx, o.dir)
	if err != nil {
		return 0, err
	}
	table, own, err := t.tables(o.words)
	if err != nil {
		return 0, err
	}
	tracked, err := t.git.Paths(ctx, t.root)
	if err != nil {
		return 0, fmt.Errorf("the tracked files cannot be listed: %w", err)
	}
	files, seen := chosen(tracked, o.changed)
	got := t.scan(table, files)
	got.notes = append(got.notes, t.unknown(ctx, o.base, o.changed, tracked)...)
	if len(o.golden) == 0 {
		got.notes = append(got.notes, "golden files weren't read: name them with --golden")
	} else if err := t.golden(ctx, table, o.golden, seen, &got); err != nil {
		return 0, err
	}
	held, err := t.hold(ctx, o, table, own, got.hits, seen)
	if err != nil {
		return 0, err
	}
	got.notes = append(got.notes, held.Notes...)
	return report(out, table, got, held), nil
}

// hold holds the hits to the caller's list.
func (t tree) hold(ctx context.Context, o options, table, own []word, hits []hit, seen func(string) bool) (fall.Result, error) {
	q := fall.Request{Dir: t.root, File: o.list, Base: o.base, Write: o.write, Found: map[fall.Key]int{}, Judged: seen}
	for _, h := range hits {
		q.Found[fall.Key{File: h.file, ID: h.id}]++
	}
	since := map[string]string{tmpID: tmpWord().since}
	for _, w := range table {
		since[w.id] = w.since
	}
	q.Since = func(id string) string { return since[id] }
	var said fall.Result
	if o.list != "" && o.words != "" {
		door, about, err := t.ownDoor(ctx, o.words, o.base, own)
		if err != nil {
			return fall.Result{}, err
		}
		q.Doors, said = []fall.Door{door}, about
	}
	held, err := fall.Check(ctx, q)
	if err != nil {
		return fall.Result{}, fmt.Errorf("%s: %w", o.list, err)
	}
	held.Notes = append(held.Notes, said.Notes...)
	held.Problems = append(held.Problems, said.Problems...)
	return held, nil
}

// report prints each hit that no line spares, then what else is wrong, then what is only reported and
// what was not read.
func report(out printer, table []word, got result, held fall.Result) int {
	words := map[string]word{tmpID: tmpWord()}
	for _, row := range table {
		words[row.id] = row
	}
	line := func(prefix string, h hit) {
		row := words[h.id]
		out.say("%s%s:%d: kind %s, %s %q: %s. Use %s\n", prefix, h.file, h.line, row.kind, h.id, clipped(h.text), row.why, row.use)
	}
	slices.SortStableFunc(got.hits, func(a, b hit) int { return strings.Compare(a.file, b.file) })
	n := 0
	for _, h := range got.hits {
		if !held.Spared[fall.Key{File: h.file, ID: h.id}] {
			line("", h)
			n++
		}
	}
	problems := slices.Concat(got.broken, held.Problems)
	for _, p := range problems {
		out.say("%s\n", p)
	}
	for _, h := range got.golden {
		line("report: ", h)
	}
	for _, note := range got.notes {
		out.say("note: %s\n", note)
	}
	if n == 0 && len(problems) == 0 {
		out.say("hatch oscode words: green\n")
		return oscode.Green
	}
	out.say("hatch oscode words: red: %d hits with no line, %d other problems\n", n, len(problems))
	return oscode.Red
}

// clipped keeps a hit's text to one short line.
func clipped(s string) string {
	const most = 60
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "..."
	}
	return s
}
