package names

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/namelist"
)

// On Windows, a list inside the work tree reached through a directory
// junction outside it is refused, the flag given or not. A junction is a
// mount point, which filepath.EvalSymlinks has not followed since Go 1.23, so
// this row holds the walk to go-files' confine.Resolve, which follows it.
//
// What it costs when this fails: on Windows, where a junction needs no
// privilege as a symbolic link does, a list a commit can write is read from
// inside the tree through a junction that sits outside it.
func TestAListThroughAJunctionIntoTheTreeIsRefused(t *testing.T) {
	dir := repo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	ls, _ := namelist.Lines(wordOne, false)
	write(t, sub, "list", strings.Join(ls, "\n")+"\n")
	junction := filepath.Join(t.TempDir(), "j")
	cmd := os.Getenv("ComSpec")
	if cmd == "" {
		cmd = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	res, err := proc.Run(context.Background(), proc.Cmd{
		Path:      cmd,
		Args:      []string{"/c", "mklink", "/J", junction, sub},
		Timeout:   time.Minute,
		Drain:     2 * time.Second,
		MaxOutput: 1 << 16,
	})
	if err != nil || res.Code != 0 {
		t.Fatalf("mklink /J did not make the junction: %v, exit %d", err, res.Code)
	}
	list := filepath.Join(junction, "list")
	for _, args := range [][]string{{"--list", list}, {"--list", list, "--outside-tree"}} {
		code, out := runNames(t, "", append(args, "--dir", dir, "--tree")...)
		if code != 2 || !strings.Contains(out, "the list lies inside the work tree") {
			t.Errorf("%v: a list through a junction into the tree: exit %d, want 2 and the list inside the tree:\n%s", args[2:], code, out)
		}
	}
}

// On Windows, a list outside the work tree, reached through a junction outside
// it to a folder in the tree whose junction leads back out, is refused: the
// junction in the tree is one a commit can change.
//
// What it costs when this fails: a commit that rewrites the junction in the
// tree picks which file is read as the list, so an empty one passes every
// scan.
func TestAJunctionInTheTreeReachedThroughOneOutsideIsRefused(t *testing.T) {
	dir := repo(t)
	sub := filepath.Join(dir, "sub2")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	ls, _ := namelist.Lines(wordOne, false)
	write(t, out, "list", strings.Join(ls, "\n")+"\n")
	outside := t.TempDir()
	for _, j := range [][2]string{{filepath.Join(sub, "back"), out}, {filepath.Join(outside, "l2"), sub}} {
		junction(t, j[0], j[1])
	}
	list := filepath.Join(outside, "l2", "back", "list")
	code, text := runNames(t, "", "--list", list, "--dir", dir, "--tree")
	if code != 2 || !strings.Contains(text, "the list lies inside the work tree") {
		t.Errorf("a list through a junction outside the tree and a junction in it: exit %d, want 2 and the list inside the tree:\n%s", code, text)
	}
}

// junction makes the directory junction at name, to target.
func junction(t *testing.T, name, target string) {
	t.Helper()
	cmd := os.Getenv("ComSpec")
	if cmd == "" {
		cmd = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	res, err := proc.Run(context.Background(), proc.Cmd{
		Path:      cmd,
		Args:      []string{"/c", "mklink", "/J", name, target},
		Timeout:   time.Minute,
		Drain:     2 * time.Second,
		MaxOutput: 1 << 16,
	})
	if err != nil || res.Code != 0 {
		t.Fatalf("mklink /J did not make the junction: %v, exit %d", err, res.Code)
	}
}
