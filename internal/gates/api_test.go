package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// apiModule is a module of its own in a git repository of its own, with the apidiff pin hatch holds, a
// package p of two names, and empty api files, all committed.
func apiModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"apidiff.mod", "apidiff.sum"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "tools", f))
		if err != nil {
			t.Fatal(err)
		}
		writeAt(t, dir, "tools/"+f, string(data))
	}
	writeAt(t, dir, "go.mod", "module example.com/m\n\ngo 1.27.4\n")
	writeAt(t, dir, "p/p.go", "// Package p is two names.\npackage p\n\n// A is one.\nfunc A() {}\n\n// B is the other.\nfunc B() {}\n")
	writeAt(t, dir, "api/systems.txt", "# what differs between the systems\n")
	writeAt(t, dir, "api/marks.txt", "# each name marked other than experimental\n")
	gitAt(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, "the module")
	return dir
}

func writeAt(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitAt(t *testing.T, dir string, args ...string) {
	t.Helper()
	var errb strings.Builder
	args = append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	if code, err := start(context.Background(), "git", dir, nil, time.Minute, io.Discard, &errb, args...); err != nil || code != 0 {
		t.Fatalf("git %v: exit %d, %v\n%s", args, code, err, errb.String())
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitAt(t, dir, "add", "-A")
	gitAt(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// apiAt runs the gate in dir and fails the test unless its exit is want and its stdout holds each of says.
func apiAt(t *testing.T, dir string, want int, says ...string) {
	t.Helper()
	var out, errb strings.Builder
	code := api(context.Background(), dir, &out, &errb)
	ok := code == want
	for _, s := range says {
		ok = ok && strings.Contains(out.String(), s)
	}
	if !ok {
		t.Fatalf("exit %d, want %d, and stdout to hold %q\nstdout: %s\nstderr: %s", code, want, says, out.String(), errb.String())
	}
}

// The api gate on a module of its own, at the apidiff hatch pins: each of its three holds is red when the
// tree differs from its file, and green when the file says what the tree does.
//
// What it costs when this fails: a public name hatch removes, or one that exists on one system alone,
// reaches a tag with no line that says so, and a caller's build breaks on an upgrade the changelog
// called safe.
func TestTheAPIGateHoldsTheTreeToItsFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("a row on the real apidiff: the release tier and CI run it")
	}
	t.Parallel()
	dir := apiModule(t)

	t.Run("no tag yet", func(t *testing.T) {
		apiAt(t, dir, exitOK, "no tag before this head yet")
	})
	gitAt(t, dir, "tag", "v0.1.0")
	t.Run("a tag on the head itself is not the base", func(t *testing.T) {
		apiAt(t, dir, exitOK, "no tag before this head yet")
	})

	writeAt(t, dir, "p/p.go", "// Package p is one name.\npackage p\n\n// B is the other.\nfunc B() {}\n")
	commitAll(t, dir, "A removed")
	t.Run("a break with no line", func(t *testing.T) {
		apiAt(t, dir, exitRed, "the breaks since v0.1.0 are not api/breaks/v0.1.0.txt", "+ - ./p.A: removed")
	})
	writeAt(t, dir, "api/breaks/v0.1.0.txt", "# breaks since v0.1.0\n- ./p.A: removed\n")
	commitAll(t, dir, "the break said")
	t.Run("a break with its line", func(t *testing.T) {
		apiAt(t, dir, exitOK, "the breaks since v0.1.0 are the 1 lines of api/breaks/v0.1.0.txt")
	})
	writeAt(t, dir, "api/breaks/v0.1.0.txt", "- ./p.A: removed\n- ./p.B: removed\n")
	t.Run("a line for a break the tree does not make", func(t *testing.T) {
		apiAt(t, dir, exitRed, "- - ./p.B: removed")
	})
	writeAt(t, dir, "api/breaks/v0.1.0.txt", "- ./p.A: removed\n")

	writeAt(t, dir, "p/linux.go", "//go:build linux\n\npackage p\n\n// L is on Linux alone.\nfunc L() {}\n")
	t.Run("a name on one system alone, not in systems.txt", func(t *testing.T) {
		apiAt(t, dir, exitRed, "the systems' surfaces are not what api/systems.txt says", "+ linux\t- ./p.L: added")
	})
	writeAt(t, dir, "api/systems.txt", "# what differs between the systems\nlinux\tCompatible changes:\nlinux\t- ./p.L: added\n")
	t.Run("a name on one system alone, in systems.txt", func(t *testing.T) {
		apiAt(t, dir, exitOK, "differ only as api/systems.txt says")
	})
	writeAt(t, dir, "api/systems.txt", "# what differs between the systems\nlinux\tCompatible changes:\nlinux\t- ./p.L: added\nwindows\t- ./p.W: added\n")
	t.Run("a line in systems.txt the tree does not make", func(t *testing.T) {
		apiAt(t, dir, exitRed, "- windows\t- ./p.W: added")
	})
	writeAt(t, dir, "api/systems.txt", "# what differs between the systems\nlinux\tCompatible changes:\nlinux\t- ./p.L: added\n")

	for _, c := range []struct {
		name, line string
		want       int
		says       string
	}{
		{"a marked name go doc finds", "p\tB\tstable", exitOK, "marks 1 names"},
		{"a marked name go doc does not find", "p\tZ\tstable", exitRed, "marks p Z, which go doc does not find"},
		{"a mark of experimental", "p\tB\texperimental", exitRed, "which every name not listed already is"},
		{"a line of two fields", "p\tB", exitRed, "is not <package>, <name> and a mark"},
		{"a package outside the module", "../p\tB\tstable", exitRed, "names a package outside the module"},
		{"a package outside the module by backslash", `..\p` + "\tB\tstable", exitRed, "names a package outside the module"},
		{"a package on a volume", `C:\p` + "\tB\tstable", exitRed, "names a package outside the module"},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeAt(t, dir, "api/marks.txt", "# marks\n"+c.line+"\n")
			apiAt(t, dir, c.want, c.says)
		})
	}
	writeAt(t, dir, "api/marks.txt", "# marks\np\tB\tstable\n")
	commitAll(t, dir, "the systems and the marks said")

	t.Run("a shallow clone", func(t *testing.T) {
		clone := filepath.Join(t.TempDir(), "c")
		gitAt(t, dir, "clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(dir), clone)
		apiAt(t, clone, exitRed, "this clone is shallow")
	})
}

// A file the gate reads is its lines less the empty ones and the # ones; a breaks file not there is no
// line, and any other file not there is an error.
//
// What it costs when this fails: a comment in an api file is held as a line of the surface, or a missing
// systems or marks file passes as an empty one.
func TestTheAPIFilesAreReadAsLines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAt(t, dir, "f.txt", "# a note\r\n\r\none\r\n\ntwo\n# another\n")
	got, err := apiLines(filepath.Join(dir, "f.txt"), false)
	if err != nil || strings.Join(got, "|") != "one|two" {
		t.Errorf("got %q, %v, want one and two", got, err)
	}
	if got, err := apiLines(filepath.Join(dir, "none.txt"), true); err != nil || got != nil {
		t.Errorf("a breaks file not there: got %q, %v, want no line and no error", got, err)
	}
	if _, err := apiLines(filepath.Join(dir, "none.txt"), false); err == nil {
		t.Error("a systems or marks file not there: no error")
	}
}

// Two lists of lines differ when they hold other lines or the same ones in another order, and the
// difference names each line one side alone holds.
//
// What it costs when this fails: a report that differs from its file passes, or fails with nothing said.
func TestLineDiffNamesEachSide(t *testing.T) {
	t.Parallel()
	if d := lineDiff([]string{"a", "b"}, []string{"a", "b"}); d != "" {
		t.Errorf("the same lines: %q, want nothing", d)
	}
	if d := lineDiff(nil, nil); d != "" {
		t.Errorf("no lines: %q, want nothing", d)
	}
	if d := lineDiff([]string{"a", "b"}, []string{"b", "c"}); d != "- a\n+ c\n" {
		t.Errorf("a for c: %q", d)
	}
	if d := lineDiff([]string{"a", "b"}, []string{"b", "a"}); d == "" {
		t.Error("another order: nothing, want a difference")
	}
}
