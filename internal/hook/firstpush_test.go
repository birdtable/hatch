package hook

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	proc "github.com/birdtable/go-proc/process"

	"github.com/birdtable/hatch/internal/gittest"
)

// seedPrePush is a new library's pre-push in the shape the libraries commit:
// the armed check, then the hook runner, with leak as its task.
const seedPrePush = `#!/bin/sh
set -eu
d=$(cd "$(dirname "$0")" && pwd)
h="$d/hatch"
cd "$(git rev-parse --show-toplevel)"
env -u GIT_DIR -u GIT_WORK_TREE -u GIT_COMMON_DIR "$h" hook armed >&2 || exit 2
exec "$h" hook pre-push --remote="${1:-}" --url="${2:-}" --sources hooks/pre-push \
  --keep HATCH_ALLOW_HOOKS,SEED_NAMES -- "$h" leak --names-list-env SEED_NAMES
`

// seed is a new library before its first push: one commit with the hooks, an
// empty bare origin, and the clone armed from that commit with the hatch
// built from this tree. push runs git push there as a person would.
func seed(t *testing.T) (top, remote, commit string, push func(args ...string) (int, string)) {
	t.Helper()
	hatch := hatchBinary(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	base := t.TempDir()
	top, remote = filepath.Join(base, "clone"), filepath.Join(base, "remote.git")
	gittest.Init(t, remote, "--bare", "-b", "main")
	gittest.Init(t, top, "-b", "main")
	gittest.Quiet(t, top)
	gitT(t, top, "remote", "add", "origin", remote)
	putHook(t, top, "pre-push", seedPrePush)
	put(t, top, "a.txt", "fine\n")
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/pre-push")
	gitT(t, top, "commit", "-q", "-m", "seed")
	commit = gitOut(t, top, "rev-parse", "HEAD")

	names := filepath.Join(base, "names")
	must(t, os.WriteFile(names, []byte("zzqx-no-such-name\n"), 0o600))
	env := setEnv(gitenv.Repo(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"),
		"PATH="+filepath.Dir(hatch)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HATCH_ALLOW_HOOKS=1", "SEED_NAMES="+names)
	var out, errb bytes.Buffer
	if code := Run(t.Context(), top, env, []string{"arm", "--from", commit}, strings.NewReader(""), &out, &errb); code != exitDone {
		t.Fatalf("arm --from the seed: exit %d\n%s%s", code, out.String(), errb.String())
	}
	push = func(args ...string) (int, string) {
		t.Helper()
		res, err := proc.Run(t.Context(), proc.Cmd{
			Path: gitPath, Args: append([]string{"push"}, args...),
			Dir: top, Env: env, Timeout: 10 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain,
		})
		if err != nil {
			t.Fatalf("git push %v did not run: %v", args, err)
		}
		return res.Code, string(res.Stdout) + string(res.Stderr)
	}
	return top, remote, commit, push
}

// TestAWholeFirstPushThroughTheInstalledPrePushPasses: a new library's first
// push, of the commit the clone was armed from, to an empty origin, passes
// the installed pre-push whole: hook armed, then hook pre-push and leak.
//
// What it costs when this fails: no new library can make its first push
// through its own hook.
func TestAWholeFirstPushThroughTheInstalledPrePushPasses(t *testing.T) {
	t.Parallel()
	_, remote, commit, push := seed(t)
	code, out := push("origin", "HEAD:main")
	if code != 0 || !strings.Contains(out, "first push: origin holds no ref") {
		t.Fatalf("the first push of the armed commit: exit %d, want 0 with leak's first push:\n%s", code, out)
	}
	if got := gitOut(t, remote, "rev-parse", "refs/heads/main"); got != commit {
		t.Errorf("origin's main is %s, want %s", got, commit)
	}
}

// TestAFirstPushOfAnotherCommitThanTheArmedOneIsRefused: to an empty origin
// only the commit the clone was armed from goes.
//
// What it costs when this fails: a first push is checked by the hooks and
// hatch of one commit and carries another.
func TestAFirstPushOfAnotherCommitThanTheArmedOneIsRefused(t *testing.T) {
	t.Parallel()
	top, remote, commit, push := seed(t)
	put(t, top, "b.txt", "more\n")
	commitAll(t, top, "past the armed commit")
	code, out := push("origin", "HEAD:main")
	if code == 0 || !strings.Contains(out, "armed from "+commit) {
		t.Fatalf("a first push past the armed commit: exit %d, want refused naming it:\n%s", code, out)
	}
	if got := gitOut(t, remote, "for-each-ref"); got != "" {
		t.Errorf("a refused push reached origin:\n%s", got)
	}
}

// emptyOriginTree is armTree with an empty bare origin and no origin/main.
func emptyOriginTree(t *testing.T) (top, remote string) {
	t.Helper()
	top = armTree(t)
	remote = filepath.Join(t.TempDir(), "remote.git")
	gittest.Init(t, remote, "--bare", "-b", "main")
	gitT(t, top, "remote", "add", "origin", remote)
	gitT(t, top, "update-ref", "-d", "refs/remotes/origin/main")
	return top, remote
}

// runHook runs hatch hook args in top.
func runHook(t *testing.T, top string, args ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := gitenv.Repo(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	code := Run(t.Context(), top, env, args, strings.NewReader(""), &out, &errb)
	return code, out.String() + errb.String()
}

// TestArmedOnAnEmptyOriginRefusesAnUnarmedClone: an empty origin arms
// nothing by itself.
//
// What it costs when this fails: a clone no one armed is taken as checked on
// its first push.
func TestArmedOnAnEmptyOriginRefusesAnUnarmedClone(t *testing.T) {
	t.Parallel()
	top, _ := emptyOriginTree(t)
	code, out := runHook(t, top, "armed")
	if code != exitRefused || !strings.Contains(out, "names no commit here: fetch it first") {
		t.Errorf("armed in an unarmed clone of an empty origin: exit %d, want refused:\n%s", code, out)
	}
}

// TestArmedWantsOriginMainOfAnOriginThatHoldsARef: an armed clone of an
// origin that holds a ref, with no origin/main fetched, is refused as ever.
//
// What it costs when this fails: a clone is judged against a commit of its
// own choosing while origin's main is there to be fetched.
func TestArmedWantsOriginMainOfAnOriginThatHoldsARef(t *testing.T) {
	t.Parallel()
	top, remote := emptyOriginTree(t)
	if code, out := runHook(t, top, "arm", "--from", "HEAD"); code != exitDone {
		t.Fatalf("arm --from HEAD: exit %d\n%s", code, out)
	}
	if code, out := runHook(t, top, "armed"); code != exitDone {
		t.Errorf("armed while origin is empty: exit %d, want 0:\n%s", code, out)
	}
	gitT(t, top, "push", "-q", "--no-verify", remote, "HEAD:refs/heads/other")
	code, out := runHook(t, top, "armed")
	if code != exitRefused || !strings.Contains(out, "names no commit here: fetch it first") {
		t.Errorf("armed while origin holds a ref and origin/main is not fetched: exit %d, want refused:\n%s", code, out)
	}
}
