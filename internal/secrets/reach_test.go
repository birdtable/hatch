package secrets

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the checksum git's commit-graph file ends in
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// markerProgram writes a script that leaves a marker file when it runs, and names both, as slash paths.
func markerProgram(t *testing.T) (prog, marker string) {
	t.Helper()
	marker = filepath.ToSlash(filepath.Join(t.TempDir(), "marker"))
	prog = filepath.ToSlash(filepath.Join(t.TempDir(), "prog.sh"))
	body := "#!/bin/sh\necho ran > '" + marker + "'\ncat >/dev/null 2>&1\nexit 0\n"
	if err := os.WriteFile(prog, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return prog, marker
}

// A program a submodule's own configuration names to diff its files does not run in the scan, when the repository's
// config asks for a submodule's diff to be shown as a diff: the scan reads a submodule's change as its two commits.
//
// What it costs when this fails: a program a repository names runs on the machine of whoever scans it, and what it
// prints is read as the log.
func TestASubmodulesOwnDiffProgramDoesNotRunInTheScan(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := signedRepo(t)
	sub := repo(t, map[string]string{"s.txt": "one\n"})
	gitT(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", filepath.ToSlash(sub), "sm")
	gitT(t, dir, "commit", "-q", "-m", "add the submodule")
	inner := filepath.Join(dir, "sm")
	commit(t, inner, "two", map[string]string{"s.txt": "two\n"})
	gitT(t, dir, "add", "sm")
	gitT(t, dir, "commit", "-q", "-m", "move the submodule")
	prog, marker := markerProgram(t)
	gitT(t, inner, "config", "diff.external", prog)
	gitT(t, dir, "config", "diff.submodule", "diff")
	for _, mode := range [][]string{{"--ref", "HEAD"}, {"--all"}, {"--range", "HEAD~4..HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, mode...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%v: want red for k1.txt, got exit %d:\n%s%s", mode, code, out, errb)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%v: a program a submodule's config names ran", mode)
			_ = os.Remove(marker)
		}
	}
}

// A repository that names a promisor remote, whose upload program is one of its own, and lacks an object of a scanned
// commit, is read without a fetch: the scan is red for the object it cannot read, and the program does not run.
//
// What it costs when this fails: a program the repository names, or an address it chooses, is run or reached by a
// scan.
func TestAMissingObjectIsNeverFetchedByTheScan(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := signedRepo(t)
	blob := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD:b.txt"))
	loose := filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])
	if err := os.Chmod(loose, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(loose); err != nil {
		t.Fatal(err)
	}
	prog, marker := markerProgram(t)
	gitT(t, dir, "config", "remote.p.url", filepath.ToSlash(t.TempDir()))
	gitT(t, dir, "config", "remote.p.promisor", "true")
	gitT(t, dir, "config", "remote.p.uploadpack", prog)
	// The repository's own allowance of the file protocol outranks a -c protocol.allow, which is all that holds a git
	// before 2.45; the row runs with it, and the environment's own hold is asserted in the gitrun package.
	for _, allow := range []string{"", "always"} {
		if allow != "" {
			gitT(t, dir, "config", "protocol.file.allow", allow)
		}
		for _, mode := range [][]string{{"--ref", "HEAD"}, {"--all"}, {"--range", "HEAD~2..HEAD"}} {
			code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, mode...)...)
			if code == 0 {
				t.Errorf("%v, protocol.file.allow=%q: a missing object must be red, got exit 0:\n%s%s", mode, allow, out, errb)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Errorf("%v, protocol.file.allow=%q: the promisor's program ran", mode, allow)
				_ = os.Remove(marker)
			}
		}
	}
}

// A commit-graph file that gives a commit another tree than the commit names does not hide what the commit added:
// the scan does not read the file.
//
// What it costs when this fails: a secret goes unread because the history git shows is not the one a push sends.
func TestACommitGraphThatChangesATreeHidesNothingFromTheScan(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := signedRepo(t)
	// The secret is added by the signed commit and deleted by the one after the next, so a tree of the signed commit
	// that is its parent's leaves it in no diff.
	gitT(t, dir, "rm", "-q", "k1.txt")
	gitT(t, dir, "commit", "-q", "-m", "delete it")
	gitT(t, dir, "commit-graph", "write", "--reachable")
	baseTree := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD~3^{tree}"))
	graph := filepath.Join(dir, ".git", "objects", "info", "commit-graph")
	for _, rev := range []string{"HEAD~2", "HEAD~1"} { // the signed commit, and the one between it and the deletion
		setGraphTree(t, graph, strings.TrimSpace(testgit.Out(t, dir, "rev-parse", rev)), baseTree)
	}
	for _, mode := range [][]string{{"--ref", "HEAD"}, {"--all"}, {"--range", "HEAD~3..HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, mode...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%v: want red for k1.txt, got exit %d:\n%s%s", mode, code, out, errb)
		}
	}
}

// setGraphTree gives the commit of a commit-graph file the tree named, and fixes the file's checksum.
func setGraphTree(t *testing.T, file, commitID, treeID string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 28 || string(data[:4]) != "CGPH" || data[5] != 1 {
		t.Fatalf("not a commit-graph file of sha-1 objects")
	}
	chunks := int(data[6])
	offsets := map[string]int{}
	for i := 0; i <= chunks; i++ {
		row := data[8+12*i:]
		offsets[string(row[:4])] = int(binary.BigEndian.Uint64(row[4:12]))
	}
	oidl, cdat := offsets["OIDL"], offsets["CDAT"]
	if oidl == 0 || cdat == 0 {
		t.Fatalf("the file has no OIDL or CDAT chunk: %v", offsets)
	}
	id, err := hex.DecodeString(commitID)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := hex.DecodeString(treeID)
	if err != nil {
		t.Fatal(err)
	}
	at := -1
	for i := 0; oidl+20*(i+1) <= cdat; i++ {
		if bytes.Equal(data[oidl+20*i:oidl+20*(i+1)], id) {
			at = i
			break
		}
	}
	if at < 0 {
		t.Fatalf("commit %s is not in the file", commitID)
	}
	copy(data[cdat+36*at:], tree)
	sum := sha1.Sum(data[:len(data)-20]) //nolint:gosec // git's own checksum of the file
	copy(data[len(data)-20:], sum[:])
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
