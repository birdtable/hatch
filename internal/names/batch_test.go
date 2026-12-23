package names

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// big is about size bytes of ordinary lines.
func big(size int) string {
	const line = "a line of ordinary filler text\n"
	return strings.Repeat(line, size/len(line))
}

// A commit of many files whose patch is past the cap together passes when clean, and a name in the last of them is
// found.
//
// What it costs when this fails: a large clean commit cannot be scanned, or a batch of it goes unread.
func TestACommitPastTheCapIsReadInBatches(t *testing.T) {
	t.Parallel()
	list := listFile(t, wordOne)
	dir := repo(t)
	for i := range 40 {
		write(t, dir, fmt.Sprintf("data-%02d.txt", i), big(150_000))
	}
	commitAll(t, dir, "add the data")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--base", "HEAD~1"); code != 0 {
		t.Fatalf("clean: exit %d\n%.2000s", code, out)
	}
	write(t, dir, "data-39.txt", big(150_000)+"see "+wordOne+"\n")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "--amend", "--no-edit")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--base", "HEAD~1"); code != 1 || !strings.Contains(out, "data-39.txt") {
		t.Fatalf("a name in the last file: exit %d, want 1\n%.2000s", code, out)
	}
}

// A commit past the cap that turns a folder into a file of its name stays refused when a batched read would take the
// file as a move and answer its changed lines alone.
//
// What it costs when this fails: lines the commit writes in the new file are not read.
func TestAFolderThatBecameAFileIsNotReadInPartPastTheCap(t *testing.T) {
	t.Parallel()
	list := listFile(t, wordOne)
	dir := repo(t)
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o750); err != nil {
		t.Fatal(err)
	}
	kept := big(2000) + "see " + wordOne + "\n"
	write(t, dir, "d/x", kept)
	commitAll(t, dir, "a folder")
	gitT(t, dir, "rm", "-q", "-r", "d")
	write(t, dir, "d", kept+"one more line\n")
	for i := range 40 {
		write(t, dir, fmt.Sprintf("data-%02d.txt", i), big(150_000))
	}
	commitAll(t, dir, "a file")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--base", "HEAD~1"); code == 0 || !strings.Contains(out, "printed more than its cap") {
		t.Fatalf("exit %d\n%.2000s", code, out)
	}
}
