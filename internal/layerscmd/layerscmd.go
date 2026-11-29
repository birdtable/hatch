// Package layerscmd is hatch layers: it writes the files a layer table names under renders, or with
// --check writes nothing and is red when one of them differs from what the table makes.
//
// Built on: the standard library, and the public layers package, which reads the table and renders it.
package layerscmd

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/birdtable/hatch/layers"
)

const usage = `usage: hatch layers [-C dir] [--check]

Reads layers.yaml in dir (the current folder by default) and writes each file its renders: names: the
layer document (doc) and the generated block of the lint file (lint). Where renders names lint-base and
lint-project, the lint file is written whole, joined from those two and the table.

  -C dir    the repository root, where layers.yaml is
  --check   write nothing, and name each file that differs from what the table makes

exit codes:
  0  every file was written, or with --check every file matches
  1  --check: a file differs, or is missing
  2  a usage error, a table that does not hold, a render path outside the root, or a file that cannot be
     read or written
`

const (
	exitOK     = 0
	exitDiffer = 1
	exitUsage  = 2
)

// Run runs hatch layers and returns its exit code.
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("layers", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := "."
	var check bool
	fl.StringVar(&dir, "C", dir, "")
	fl.BoolVar(&check, "check", false, "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || dir == "" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	files, err := render(dir)
	if err != nil {
		fmt.Fprintln(stderr, "hatch layers:", err)
		return exitUsage
	}
	differ := 0
	for _, f := range files {
		have, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.path)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(stderr, "hatch layers:", err)
			return exitUsage
		}
		if err == nil && bytes.Equal(have, f.want) {
			continue
		}
		differ++
		if check {
			fmt.Fprintf(stdout, "hatch layers: %s differs from what %s makes: run hatch layers\n", f.path, layers.File)
			continue
		}
		to := filepath.Join(dir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			fmt.Fprintln(stderr, "hatch layers:", err)
			return exitUsage
		}
		if err := os.WriteFile(to, f.want, 0o644); err != nil {
			fmt.Fprintln(stderr, "hatch layers:", err)
			return exitUsage
		}
		fmt.Fprintf(stdout, "hatch layers: wrote %s\n", f.path)
	}
	switch {
	case check && differ > 0:
		return exitDiffer
	case differ == 0:
		fmt.Fprintf(stdout, "hatch layers: %d files match %s\n", len(files), layers.File)
	}
	return exitOK
}

// file is a render: its path from the root, with slashes, and what the table makes of it.
type file struct {
	path string
	want []byte
}

// render is each file the table in dir names, with what the table makes of it.
func render(dir string) ([]file, error) {
	data, err := os.ReadFile(filepath.Join(dir, layers.File))
	if err != nil {
		return nil, err
	}
	t, err := layers.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", layers.File, err)
	}
	for _, p := range []string{t.DocFile, t.LintFile, t.LintBase, t.LintProject} {
		if p != "" && !filepath.IsLocal(filepath.FromSlash(p)) {
			return nil, fmt.Errorf("%s: renders names %s, which is not a path inside the repository", layers.File, p)
		}
	}
	read := func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))) }
	var files []file
	if t.DocFile != "" {
		files = append(files, file{t.DocFile, []byte(t.Doc())})
	}
	if t.LintFile != "" {
		var lint []byte
		if t.LintBase != "" {
			base, err := read(t.LintBase)
			if err != nil {
				return nil, err
			}
			project, err := read(t.LintProject)
			if err != nil {
				return nil, err
			}
			lint, err = t.Join(base, project)
			if err != nil {
				return nil, err
			}
		} else {
			current, err := read(t.LintFile)
			if err != nil {
				return nil, err
			}
			if lint, err = t.Lint(current); err != nil {
				return nil, err
			}
		}
		files = append(files, file{t.LintFile, lint})
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s: renders names no file to write", layers.File)
	}
	return files, nil
}
