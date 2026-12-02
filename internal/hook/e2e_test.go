package hook

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gittest"
)

// The hatch program the end-to-end row runs, built once for the test binary
// and removed by TestMain.
var (
	hatchOnce sync.Once
	hatchPath string
	hatchDir  string
	hatchErr  error
)

// hatchBinary is the path of the hatch program built from cmd/hatch. It is
// built once, into a folder that holds the one file, so the test names no
// system's suffix. A -short run skips the row: the build is its cost.
func hatchBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("a row on the built hatch and real git hooks: the release tier and CI run it")
	}
	hatchOnce.Do(func() { hatchPath, hatchErr = buildHatch() })
	if hatchErr != nil {
		t.Fatal(hatchErr)
	}
	return hatchPath
}

func buildHatch() (string, error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("go is not on PATH: %v", err)
	}
	dir, err := os.MkdirTemp("", "hatch-bin")
	if err != nil {
		return "", err
	}
	hatchDir = dir
	src, err := filepath.Abs(filepath.Join("..", "..", "cmd", "hatch"))
	if err != nil {
		return "", err
	}
	res, err := proc.Run(context.Background(), proc.Cmd{
		Path:      goPath,
		Args:      []string{"build", "-o", dir + string(filepath.Separator), src},
		Env:       os.Environ(),
		Timeout:   10 * time.Minute,
		MaxOutput: 1 << 20,
		Drain:     proc.DefaultDrain,
	})
	if err != nil || res.Code != 0 {
		return "", fmt.Errorf("go build of hatch failed: %v\n%s", err, res.Stderr)
	}
	built, err := os.ReadDir(dir)
	if err != nil || len(built) != 1 {
		return "", fmt.Errorf("the build folder holds %d files, want the one program: %v", len(built), err)
	}
	return filepath.Join(dir, built[0].Name()), nil
}

// TestAFreshCloneRunsItsHooksAndAPlantedFailureStopsTheCommitAndThePush runs
// git itself: a clone's hooks are each one committed line that runs the built
// hatch hook, under core.hooksPath, and the task is the stand-in, red while
// state.txt says red. A red state stops the commit; a red commit pushed while
// its fix waits in the work tree, and a red branch pushed from a green
// checkout, are each stopped by the red task run in a throwaway tree of the
// red commit; the red branch pushed from its own clean checkout is stopped by
// the red task at the top; and a green commit passes. Nothing refused reaches the
// remote. The hooks are sh scripts, which git runs through its own sh on every
// system, Git for Windows included.
func TestAFreshCloneRunsItsHooksAndAPlantedFailureStopsTheCommitAndThePush(t *testing.T) {
	t.Parallel()
	hatch := filepath.ToSlash(hatchBinary(t))
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := gitenv.Repo(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid")
	attempt := func(dir string, args ...string) (int, string) {
		t.Helper()
		res, err := proc.Run(t.Context(), proc.Cmd{
			Path: gitPath, Args: append([]string{"-c", "commit.gpgsign=false"}, args...),
			Dir: dir, Env: env, Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain,
		})
		if err != nil {
			t.Fatalf("git %v did not run: %v", args, err)
		}
		return res.Code, string(res.Stdout) + string(res.Stderr)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		code, out := attempt(dir, args...)
		if code != 0 {
			t.Fatalf("git %v in %s: exit %d\n%s", args, dir, code, out)
		}
		return strings.TrimSpace(out)
	}
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	gittest.Init(t, remote, "--bare", "-b", "main")
	clone := filepath.Join(base, "clone")
	git(base, "clone", "-q", remote, clone)
	gittest.Quiet(t, clone)
	git(clone, "switch", "-q", "-c", "main")
	tr := tree{top: clone}
	tr.writeCfg(t, standinCfg{red: "state.txt"})
	task := `"` + filepath.ToSlash(exe) + `" standin-task "` + filepath.ToSlash(tr.cfg) + `"`
	put(t, clone, "hooks/pre-commit", "#!/bin/sh\nexec \""+hatch+"\" hook pre-commit -- "+task+" pre-commit\n")
	put(t, clone, "hooks/pre-push", "#!/bin/sh\nexec \""+hatch+"\" hook pre-push --remote=\"$1\" --url=\"$2\" --sources hooks/pre-commit -- "+task+" pre-push\n")
	for _, h := range []string{"pre-commit", "pre-push"} {
		if err := os.Chmod(filepath.Join(clone, "hooks", h), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(t, clone, "state.txt", "green\n")
	git(clone, "add", "-A")
	git(clone, "update-index", "--chmod=+x", "hooks/pre-commit", "hooks/pre-push")
	git(clone, "commit", "-q", "-m", "base")
	git(clone, "config", "core.hooksPath", "hooks")
	git(clone, "push", "-q", "origin", "main")

	put(t, clone, "state.txt", "red\n")
	git(clone, "add", "state.txt")
	if code, out := attempt(clone, "commit", "-q", "-m", "planted"); code == 0 || !strings.Contains(out, "planted red") {
		t.Fatalf("a red pre-commit task did not stop the commit (exit %d):\n%s", code, out)
	}
	git(clone, "commit", "-q", "--no-verify", "-m", "red")
	git(clone, "branch", "red")
	// The fix waits in the work tree; the pushed commit is the red one.
	put(t, clone, "state.txt", "green\n")
	if code, out := attempt(clone, "push", "-q", "origin", "main"); code == 0 || !strings.Contains(out, "pre-push is red: planted red") {
		t.Fatalf("a red commit pushed with its fix in the work tree was not stopped by the red task in a throwaway tree (exit %d):\n%s", code, out)
	}
	git(clone, "add", "state.txt")
	git(clone, "commit", "-q", "-m", "fix")
	if code, out := attempt(clone, "push", "-q", "origin", "red"); code == 0 || !strings.Contains(out, "pre-push is red: planted red") {
		t.Fatalf("a red branch pushed from a green checkout was not stopped by the red task in a throwaway tree (exit %d):\n%s", code, out)
	}
	git(clone, "switch", "-q", "red")
	if code, out := attempt(clone, "push", "-q", "origin", "red"); code == 0 || !strings.Contains(out, "pre-push is red: planted red") {
		t.Fatalf("a red branch pushed from its own checkout was not stopped by the red task (exit %d):\n%s", code, out)
	}
	if out := git(remote, "branch", "--list"); strings.Contains(out, "red") || strings.Contains(git(remote, "log", "--format=%s", "main"), "red") {
		t.Fatalf("a refused push reached the remote:\n%s", out)
	}
	git(clone, "switch", "-q", "main")
	if code, out := attempt(clone, "push", "-q", "origin", "main"); code != 0 {
		t.Fatalf("a green push was refused (exit %d):\n%s", code, out)
	}
	var tiers []string
	for _, c := range tr.calls(t) {
		tiers = append(tiers, strings.Fields(c)[0])
	}
	// The base's push, the red commit's pre-commit, its push with the fix in the work tree (in a
	// throwaway tree), the fix's pre-commit, the red branch's push from the green checkout (in a
	// throwaway tree) and from its own, and the green push.
	if want := []string{"pre-push", "pre-commit", "pre-push", "pre-commit", "pre-push", "pre-push", "pre-push"}; !slices.Equal(tiers, want) {
		t.Errorf("the tiers run were %q, want %q", tiers, want)
	}
}
