// Package size counts the lines of a module's non-test Go files and holds the count to a ceiling.
//
// Built on: the standard library, and internal/gitrun, which lists the files git knows.
// Adds: the count (one per newline, as wc -l gives it), the per-module lines, and the ceiling's verdict.
// Configured by: the caller. The ceiling, the folders left out and the folder counted are flags; hatch holds
// no number and no folder of its own, and the history of a ceiling stays with the library that owns it.
package size

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/hatch/internal/gitrun"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
	exitNoGit = 3
	gitTime   = 2 * time.Minute
	gitMax    = 256 << 20
)

const usage = `usage: hatch size --ceiling <n> [--exclude <pathspec>]... [--by-module] [--dir <folder>]

hatch size counts the newlines of every *.go file that is not *_test.go, among the files git knows in --dir
(default .): tracked, or untracked and not ignored. It prints the total on a line of its own, and is red when
the total is above --ceiling.

--ceiling   the most lines allowed (required, no default; a whole number, 0 or more)
--exclude   a git pathspec left out of the count, as tools or ui/testdata, and every file under it (repeat it)
--by-module first prints, for each go.mod in --dir or below it, "module <folder>: <n>" with the folder of the
            go.mod from --dir ("." for the one in --dir itself), in order of folder; a file is counted in the
            nearest go.mod above it, and a file with none above it in "."
--dir       the folder to count (default .), which must be inside a git work tree

exit codes of hatch size:
  0  green: the total is at or under the ceiling
  1  red: the total is above the ceiling, or git could not list the files or a file could not be read
  2  a usage error
  3  git not found on PATH
`

// Count is the number of lines of data: one for each newline, as wc -l counts them.
func Count(data []byte) int { return bytes.Count(data, []byte("\n")) }

// ModuleOf is the folder of the go.mod a file belongs to: the nearest folder above the file that is in modules, "."
// when none is. modules and file are slash paths from the same root, a module's folder "." for the root.
func ModuleOf(modules map[string]bool, file string) string {
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if modules[dir] {
			return dir
		}
		if dir == "." {
			return "."
		}
	}
}

type excludes []string

func (e *excludes) String() string { return strings.Join(*e, " ") }
func (e *excludes) Set(v string) error {
	if v == "" || strings.HasPrefix(v, ":") || strings.HasPrefix(v, "-") {
		return errors.New("an exclude is a plain pathspec, not empty and not starting with : or -")
	}
	*e = append(*e, v)
	return nil
}

// Run is hatch size: it counts the files of --dir, prints the lines and answers the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("size", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	ceiling := fl.Int("ceiling", -1, "")
	byModule := fl.Bool("by-module", false, "")
	dir := fl.String("dir", ".", "")
	var skip excludes
	fl.Var(&skip, "exclude", "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || *ceiling < 0 || *dir == "" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	g, err := gitrun.Open(gitTime, gitMax)
	if errors.Is(err, gitrun.ErrNoGit) {
		fmt.Fprintln(stderr, "hatch size:", err)
		return exitNoGit
	}
	if err != nil {
		fmt.Fprintln(stderr, "hatch size:", err)
		return exitUsage
	}
	return count(ctx, g, *dir, *ceiling, *byModule, skip, stdout, stderr)
}

// listed is the files git knows in dir that match the pathspec words, less the excludes, as slash paths from dir.
func listed(ctx context.Context, g gitrun.Git, dir string, words, skip []string) ([]string, error) {
	specs := slices.Clone(words)
	for _, s := range skip {
		specs = append(specs, ":(exclude)"+s)
	}
	v := gg.Verb{Name: "list-files", Args: gitrun.Word("ls-files", "-z", "--cached", "--others", "--exclude-standard", "--"), Max: gitrun.MaxListing}
	for range specs {
		v.Args = append(v.Args, gg.Slot(gitrun.Spec))
	}
	vals, err := gitrun.Values(gitrun.Spec, specs...)
	if err != nil {
		return nil, err
	}
	out, err := g.Do(ctx, dir, v, vals...)
	if err != nil {
		return nil, err
	}
	var files []string
	for name := range strings.SplitSeq(out, "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func count(ctx context.Context, g gitrun.Git, dir string, ceiling int, byModule bool, skip []string, stdout, stderr io.Writer) int {
	files, err := listed(ctx, g, dir, []string{"*.go"}, skip)
	if err != nil {
		fmt.Fprintf(stderr, "hatch size: git cannot list the files of %s: %v\n", dir, gitrun.Bare(err))
		return exitRed
	}
	modules := map[string]bool{}
	if byModule {
		mods, err := listed(ctx, g, dir, []string{":(glob)**/go.mod"}, skip)
		if err != nil {
			fmt.Fprintf(stderr, "hatch size: git cannot list the go.mod files of %s: %v\n", dir, gitrun.Bare(err))
			return exitRed
		}
		for _, m := range mods {
			modules[path.Dir(m)] = true
		}
	}
	perModule := map[string]int{}
	total := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, ok, err := gitrun.ReadTracked(dir, f)
		if err != nil {
			fmt.Fprintf(stderr, "hatch size: a file cannot be read: %v\n", err)
			return exitRed
		}
		if !ok {
			continue
		}
		n := Count(data)
		total += n
		perModule[ModuleOf(modules, f)] += n
	}
	if byModule {
		for _, m := range slices.Sorted(maps.Keys(modules)) {
			fmt.Fprintf(stdout, "module %s: %d\n", m, perModule[m])
		}
	}
	fmt.Fprintln(stdout, total)
	if total > ceiling {
		fmt.Fprintf(stderr, "hatch size: %d lines is over the ceiling of %d\n", total, ceiling)
		return exitRed
	}
	return exitGreen
}
