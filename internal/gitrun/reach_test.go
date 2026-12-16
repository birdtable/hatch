package gitrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A repository that allows the file protocol, names a promisor remote with a program of its own, and lacks an object
// has no program run by a git that is handed HoldEnv without GIT_NO_LAZY_FETCH, which is what git 2.42 to 2.44 read of
// it: the repository's protocol.file.allow outranks the -c protocol.allow of noFetch, so only the list of allowed
// protocols holds.
//
// What it costs when this fails: on those versions a scan that lacks an object of a scanned commit runs a program the
// repository names.
func TestNoProgramRunsWhenTheRepositoryAllowsTheFileProtocolAndNoLazyFetchIsRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testgit.Run(t, dir, "init", "-q")
	testgit.Run(t, dir, "config", "user.name", "T")
	testgit.Run(t, dir, "config", "user.email", "t@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testgit.Run(t, dir, "add", "a.txt")
	testgit.Run(t, dir, "commit", "-q", "-m", "one")
	blob := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD:a.txt"))
	loose := filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])
	if err := os.Chmod(loose, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(loose); err != nil {
		t.Fatal(err)
	}
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "marker"))
	prog := filepath.ToSlash(filepath.Join(t.TempDir(), "prog.sh"))
	body := "#!/bin/sh\necho ran > '" + marker + "'\ncat >/dev/null 2>&1\nexit 0\n"
	if err := os.WriteFile(prog, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	testgit.Run(t, dir, "config", "remote.p.url", filepath.ToSlash(t.TempDir()))
	testgit.Run(t, dir, "config", "remote.p.promisor", "true")
	testgit.Run(t, dir, "config", "remote.p.uploadpack", prog)
	testgit.Run(t, dir, "config", "protocol.file.allow", "always")

	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	for _, v := range HoldEnv() {
		if !strings.HasPrefix(v, "GIT_NO_LAZY_FETCH=") {
			env = append(env, v)
		}
	}
	if !slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "GIT_ALLOW_PROTOCOL=") }) {
		t.Fatal("HoldEnv names no list of allowed protocols")
	}
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, noFetch([]string{"cat-file", "--batch-check"})...)...) //nolint:gosec // git, with arguments this test built
	cmd.Env = env
	cmd.Stdin = strings.NewReader(blob + "\n")
	_ = cmd.Run() // a missing object is an error of the run; only the marker is asserted
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("the promisor's program ran")
	}
}
