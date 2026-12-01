package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/names"
)

// mountRow is one HATCH_MOUNTS value, and what hatch names makes of it.
type mountRow struct {
	name, value, want string
	code              int
}

// unixMountRows are the rows go-files judges at the read, on Unix alone:
// Windows reads no mount. mounts_unix_test.go fills it.
var unixMountRows func(t *testing.T) []mountRow

// hatch names reads the trusted mounts from HATCH_MOUNTS, in the system's list
// form, and passes them to the read of the list, read by main's own path in a
// child hatch: an empty or a relative entry refuses the run with exit 2,
// naming the entry by its place and never by its text, and on Unix an entry
// that is no mount's root is refused by go-files at the read, so the setting
// reaches it. Unset, and a mount's root, read the list as before.
//
// What it costs when this fails: a list on a disk mounted nosuid, as a
// hardened /home is, is refused on every run with no way to name the mount,
// or a wrong setting is passed over and the run reads as if none were given.
func TestHatchNamesReadsTheTrustedMountsFromHatchMounts(t *testing.T) {
	gp, err := gitrun.Find()
	if err != nil {
		t.Skip("git is not on PATH")
	}
	git := gitrun.Git{Path: gp, Timeout: time.Minute, MaxOutput: 1 << 20}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Init(t, dir, "-b", "main")
	for _, args := range [][]string{{"add", "a.txt"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "first"}} {
		if _, err := git.Out(context.Background(), dir, args...); err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
	}
	ls, err := names.HashLines("quillfax", false)
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(t.TempDir(), "list")
	if err := os.WriteFile(list, []byte(strings.Join(ls, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	rows := []mountRow{
		{"unset", "", "", 0},
		{"a relative entry", "relative-entry", "HATCH_MOUNTS: entry 1 of 1 is not an absolute, clean path", 2},
		{"an empty entry", t.TempDir() + sep + sep + t.TempDir(), "HATCH_MOUNTS: entry 2 of 3 is empty", 2},
		{"an entry that is not clean", filepath.Join(t.TempDir(), "x") + string(filepath.Separator) + "..", "HATCH_MOUNTS: entry 1 of 1 is not an absolute, clean path", 2},
	}
	if unixMountRows != nil {
		rows = append(rows, unixMountRows(t)...)
	}
	for _, r := range rows {
		code, out := runHatch(t, "HATCH_MOUNTS="+r.value, nil, "names", "--list", list, "--dir", dir, "--tree")
		if code != r.code || !strings.Contains(out, r.want) || strings.Contains(out, "relative-entry") {
			t.Errorf("%s: exit %d, want %d with %q, and no entry's text:\n%s", r.name, code, r.code, r.want, out)
		}
	}
	// hatch names hash reads no file, so no mount: a wrong setting leaves it be.
	if code, out := runHatch(t, "HATCH_MOUNTS=relative-entry", strings.NewReader("quillfax\n"), "names", "hash"); code != 0 || !strings.Contains(out, ls[0]) {
		t.Errorf("hash with a relative entry: exit %d, want 0 and the list line:\n%s", code, out)
	}
}

// TestMountsHelperRunsMain is hatch itself when this test binary is started
// by runHatch: it runs main on the arguments after "--", which exits.
func TestMountsHelperRunsMain(t *testing.T) {
	if os.Getenv("HATCH_TEST_RUN_MAIN") != "1" {
		return
	}
	for i, a := range os.Args {
		if a == "--" {
			os.Args = append([]string{"hatch"}, os.Args[i+1:]...)
			main()
		}
	}
	os.Exit(4)
}

// runHatch runs hatch on args in a child of this test binary, with env added
// to its environment and stdin on its stdin (none when nil), so main's own
// path reads it, and gives its exit code and its stdout and stderr as one
// string.
func runHatch(t *testing.T, env string, stdin io.Reader, args ...string) (int, string) {
	t.Helper()
	res, err := proc.Run(context.Background(), proc.Cmd{
		Path:      os.Args[0],
		Args:      append([]string{"-test.run=^TestMountsHelperRunsMain$", "--"}, args...),
		Env:       append(os.Environ(), "HATCH_TEST_RUN_MAIN=1", env),
		Stdin:     stdin,
		Timeout:   time.Minute,
		Drain:     2 * time.Second,
		MaxOutput: 1 << 20,
	})
	if err != nil {
		t.Fatalf("the child hatch did not run: %v", err)
	}
	return res.Code, string(res.Stdout) + string(res.Stderr)
}
