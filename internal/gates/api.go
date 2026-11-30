package main

// The API gate, the shape of the API gates of the birdtable libraries, in Go where theirs is shell.
// apidiff (tools/apidiff.mod) writes the module's export data once per system, darwin, linux and
// windows, all from this host with GOOS set and cgo off; apidiff reads no internal package, so the
// surface is the public packages alone. Three things are then held, each says so when it fails, and
// the gate is red if any fails:
//
//  1. The systems alike. apidiff's full report from darwin to linux and from darwin to windows, each
//     line led by the system and a tab, equals api/systems.txt less its # lines. The full report, not
//     -incompatible: a name added on one system is "compatible".
//  2. The breaks since the last tag. The base is the newest v* tag that is an ancestor of the head and
//     does not point at it. Its tree is written out of the repository through an index of its own, and
//     apidiff -incompatible from the base's export data to the head's, per system, the three joined,
//     sorted and made unique, equals api/breaks/<base>.txt, or nothing where that file is not there.
//     So a break with no line is red, and so is a line for a break the tree does not make. A clone
//     with no tag holds no break and says so; a shallow one is red, as its last tag may be one it
//     never fetched.
//  3. The marks. A name api/marks.txt does not list is experimental. Each line it holds is
//     <package><tab><name><tab><mark>, the mark a word other than experimental, and go doc must find
//     the name in the package.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
)

// apiSystems are the systems whose surfaces are written, the first the one the others are held to.
var apiSystems = []string{"darwin", "linux", "windows"}

// api runs the API gate in the module at dir.
func api(ctx context.Context, dir string, stdout, stderr io.Writer) int {
	tmp, err := os.MkdirTemp("", "hatch-api-")
	if err != nil {
		return finish(exitRed, err, stderr)
	}
	defer os.RemoveAll(tmp)

	var where strings.Builder
	code, err := start(ctx, "go", dir, []string{"CGO_ENABLED=0"}, 10*time.Minute, &where, stderr, "tool", "-modfile=tools/apidiff.mod", "-n", "apidiff")
	if err != nil || code != 0 {
		fmt.Fprintln(stderr, "api: go cannot build apidiff from tools/apidiff.mod")
		return finish(max(code, exitRed), err, stderr)
	}
	apidiff := strings.TrimSpace(where.String())

	head := map[string]string{}
	for _, goos := range apiSystems {
		exp := filepath.Join(tmp, goos+".exp")
		if err := writeExport(ctx, apidiff, dir, goos, exp, stderr); err != nil {
			fmt.Fprintf(stderr, "api: apidiff cannot write the module's export data for %s, so nothing is held: %v\n", goos, err)
			return exitRed
		}
		head[goos] = exp
	}

	red := false

	// 1. The systems alike.
	var got []string
	for _, goos := range apiSystems[1:] {
		report, err := compare(ctx, apidiff, head[apiSystems[0]], head[goos], false)
		if err != nil {
			fmt.Fprintf(stderr, "api: apidiff cannot compare %s with %s: %v\n", apiSystems[0], goos, err)
			return exitRed
		}
		for _, l := range report {
			got = append(got, goos+"\t"+l)
		}
	}
	want, err := apiLines(filepath.Join(dir, "api", "systems.txt"), false)
	if err != nil {
		return finish(exitRed, err, stderr)
	}
	if d := lineDiff(want, got); d != "" {
		fmt.Fprintf(stdout, "api: the systems' surfaces are not what api/systems.txt says (- the file, + apidiff from %s to each system)\n%s", apiSystems[0], d)
		red = true
	} else {
		fmt.Fprintln(stdout, "api: the three systems' surfaces differ only as api/systems.txt says")
	}

	// 2. The breaks since the last tag.
	if ok, err := breaks(ctx, apidiff, dir, tmp, head, stdout, stderr); err != nil {
		return finish(exitRed, err, stderr)
	} else if !ok {
		red = true
	}

	// 3. The marks.
	if ok, err := marks(ctx, dir, stdout); err != nil {
		return finish(exitRed, err, stderr)
	} else if !ok {
		red = true
	}

	if red {
		return exitRed
	}
	return exitOK
}

// writeExport writes the export data of the module at dir, as goos builds it, to exp. apidiff's own
// words are printed only when it fails: it names each internal package it leaves out.
func writeExport(ctx context.Context, apidiff, dir, goos, exp string, stderr io.Writer) error {
	var errb strings.Builder
	code, err := start(ctx, apidiff, dir, []string{"GOOS=" + goos, "CGO_ENABLED=0", "GOWORK=off"}, 10*time.Minute, io.Discard, &errb, "-m", "-w", exp, ".")
	if err == nil && code != 0 {
		err = fmt.Errorf("apidiff exited %d", code)
	}
	if err != nil {
		fmt.Fprint(stderr, errb.String())
	}
	return err
}

// compare is apidiff's report from old to new, one line a change: every change, or the breaks alone.
// apidiff exits 0 on a break, so its report decides; an apidiff that fails is an error, never an empty
// report.
func compare(ctx context.Context, apidiff, old, new string, incompatible bool) ([]string, error) {
	args := []string{"-m"}
	if incompatible {
		args = append(args, "-incompatible")
	}
	var out strings.Builder
	code, err := start(ctx, apidiff, "", nil, 5*time.Minute, &out, io.Discard, append(args, old, new)...)
	if err == nil && code != 0 {
		err = fmt.Errorf("apidiff exited %d", code)
	}
	if err != nil {
		return nil, err
	}
	return splitLines(out.String()), nil
}

// breaks holds the breaks since the last tag before the head to api/breaks/<tag>.txt.
func breaks(ctx context.Context, apidiff, dir, tmp string, head map[string]string, stdout, stderr io.Writer) (bool, error) {
	path, err := gitrun.Find()
	if err != nil {
		return false, err
	}
	git := gitrun.Git{Path: path, Timeout: 5 * time.Minute, MaxOutput: maxOutput}
	shallow, err := git.Out(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(shallow) != "false" {
		fmt.Fprintln(stdout, "api: this clone is shallow, so its last tag is not known; fetch the whole history")
		return false, nil
	}
	here, err := git.Out(ctx, dir, "tag", "--points-at", "HEAD", "--list", "v*")
	if err != nil {
		return false, err
	}
	args := []string{"describe", "--tags", "--abbrev=0", "--match", "v*"}
	for _, t := range splitLines(here) {
		args = append(args, "--exclude="+t)
	}
	res, err := git.Run(ctx, dir, args...)
	if err != nil {
		return false, err
	}
	if res.Code != 0 {
		fmt.Fprintln(stdout, "api: no tag before this head yet, so no break is held; the systems and the marks are")
		return true, nil
	}
	base := strings.TrimSpace(string(res.Stdout))

	old := filepath.Join(tmp, "old")
	index := filepath.Join(tmp, "index")
	for _, a := range [][]string{{"read-tree", base}, {"checkout-index", "-a", "--prefix=" + filepath.ToSlash(old) + "/"}} {
		r, err := git.RunIndex(ctx, dir, index, a...)
		if err != nil {
			return false, err
		}
		if r.Code != 0 {
			return false, &gitrun.ExitError{Verb: a[0], Code: r.Code, Stderr: r.Stderr}
		}
	}
	var got []string
	for _, goos := range apiSystems {
		exp := filepath.Join(tmp, "old-"+goos+".exp")
		if err := writeExport(ctx, apidiff, old, goos, exp, stderr); err != nil {
			return false, fmt.Errorf("apidiff cannot write %s's export data for %s: %w", base, goos, err)
		}
		report, err := compare(ctx, apidiff, exp, head[goos], true)
		if err != nil {
			return false, fmt.Errorf("apidiff cannot compare %s with the tree for %s: %w", base, goos, err)
		}
		got = append(got, report...)
	}
	slices.Sort(got)
	got = slices.Compact(got)

	name := "api/breaks/" + base + ".txt"
	want, err := apiLines(filepath.Join(dir, filepath.FromSlash(name)), true)
	if err != nil {
		return false, err
	}
	if d := lineDiff(want, got); d != "" {
		fmt.Fprintf(stdout, "api: the breaks since %s are not %s (- the file, + apidiff); a commit that removes or changes an exported name adds apidiff's line there\n%s", base, name, d)
		return false, nil
	}
	fmt.Fprintf(stdout, "api: the breaks since %s are the %d lines of %s\n", base, len(got), name)
	return true, nil
}

// marks holds each line of api/marks.txt to a package, a name go doc finds there, and a mark.
func marks(ctx context.Context, dir string, stdout io.Writer) (bool, error) {
	lines, err := apiLines(filepath.Join(dir, "api", "marks.txt"), false)
	if err != nil {
		return false, err
	}
	ok := true
	for _, l := range lines {
		pkg, name, bad := markLine(l)
		if bad != "" {
			fmt.Fprintf(stdout, "api: api/marks.txt line %q %s\n", l, bad)
			ok = false
			continue
		}
		code, err := start(ctx, "go", dir, []string{"CGO_ENABLED=0"}, 5*time.Minute, io.Discard, io.Discard, "doc", "./"+pkg, name)
		if err != nil {
			return false, err
		}
		if code != 0 {
			fmt.Fprintf(stdout, "api: api/marks.txt marks %s %s, which go doc does not find\n", pkg, name)
			ok = false
		}
	}
	fmt.Fprintf(stdout, "api: api/marks.txt marks %d names other than experimental\n", len(lines))
	return ok, nil
}

// markLine reads one line of api/marks.txt, or says what is wrong with it.
func markLine(l string) (pkg, name, bad string) {
	f := strings.Split(l, "\t")
	switch {
	case len(f) != 3 || f[0] == "" || f[1] == "" || f[2] == "":
		return "", "", "is not <package>, <name> and a mark, tab-separated"
	case f[2] == "experimental":
		return "", "", "marks a name experimental, which every name not listed already is"
	case strings.HasPrefix(f[0], "/") || slices.Contains(strings.Split(f[0], "/"), ".."):
		return "", "", "names a package outside the module"
	}
	return f[0], f[1], ""
}

// apiLines are the lines of an api/ file, less each empty line and each # line. A file not there is
// an error, but for a breaks file, where it is no line.
func apiLines(path string, mayLack bool) ([]string, error) {
	data, err := os.ReadFile(path)
	if mayLack && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("api: %w", err)
	}
	var out []string
	for _, l := range splitLines(string(data)) {
		if !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out, nil
}

// splitLines is the non-empty lines of s, any carriage return before a newline dropped.
func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSuffix(l, "\r"); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// lineDiff is empty when want and got hold the same lines in the same order, and otherwise each line
// only want holds, led by "- ", and each only got holds, led by "+ ".
func lineDiff(want, got []string) string {
	if slices.Equal(want, got) {
		return ""
	}
	var b bytes.Buffer
	for _, l := range want {
		if !slices.Contains(got, l) {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			fmt.Fprintf(&b, "+ %s\n", l)
		}
	}
	if b.Len() == 0 {
		b.WriteString("  the same lines in another order\n")
	}
	return b.String()
}
