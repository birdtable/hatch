package hook

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/shim"
)

// hatchBuild is the build info of a hatch at version.
func hatchBuild(version string) *debug.BuildInfo {
	return &debug.BuildInfo{Main: debug.Module{Path: hatchModule, Version: version}}
}

// What passes is a release of hatch no older than the armed one, and nothing else.
//
// What it costs when this fails: a worktree's old hatch checks a push by its old rules.
func TestBehindTakesAHatchNoOlderThanTheArmedOne(t *testing.T) {
	t.Parallel()
	replaced := hatchBuild("v0.22.0")
	replaced.Main.Replace = &debug.Module{Path: "../hatch"}
	other := hatchBuild("v0.22.0")
	other.Main.Path = "example.com/other\n" + strings.Repeat("x", 500)
	for name, c := range map[string]struct {
		bi   *debug.BuildInfo
		want string
	}{
		"older":             {hatchBuild("v0.21.0"), "v0.21.0, which is older"},
		"equal":             {hatchBuild("v0.22.0"), ""},
		"newer":             {hatchBuild("v0.100.0"), ""},
		"another program":   {other, "another program"},
		"a replaced module": {replaced, "replaced module"},
		"a local build":     {hatchBuild("(devel)"), "names no version"},
		"changed sources":   {hatchBuild("v0.23.0+dirty"), "names no version"},
		"a pseudo-version":  {hatchBuild("v0.22.1-0.20261222000000-0123456789ab"), "names no version"},
	} {
		got := behind(c.bi, "v0.22.0")
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) || strings.Contains(got, "\n") || len(got) > 200 {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The push is refused, and no task runs, for a worktree hatch that is older, missing or no Go program; one
// equal or newer lets it go on, and with no setting nothing is looked at. The setting is the install's alone:
// files a pushed branch carries under its name change nothing.
//
// What it costs when this fails: the push is checked by the old hatch, or a branch turns the check off.
//
//nolint:paralleltest // it swaps readBuild and runningProgram
func TestThePrePushHookRefusesAnOldWorktreeHatch(t *testing.T) {
	tr := newTree(t, standinCfg{})
	put(t, tr.top, "hatch.worktree", "\n")
	put(t, tr.top, "hooks/hatch.worktree", "a.txt\n")
	gitT(t, tr.top, "add", "-A")
	gitT(t, tr.top, "commit", "-q", "-m", "a branch's own setting")
	head := gitOut(t, tr.top, "rev-parse", "HEAD")
	push := func() (int, string) { return tr.prePush(t, head, []string{"refs/heads/x"}) }

	if code, out := push(); code != 0 || len(tr.calls(t)) != 1 {
		t.Fatalf("the setting off: exit %d\n%s", code, out)
	}
	put(t, tr.top, ".git/hatch-hooks/hatch.worktree", ".tools/bin/hatch\ntake main, then task tools\n")
	// The running hatch is not the install's: a hook line that starts the worktree's own pin.
	if code, out := push(); code != exitRefused || len(tr.calls(t)) != 1 || !strings.Contains(out, "installed beside the hook alone") {
		t.Fatalf("another program than the installed hatch: exit %d\n%s", code, out)
	}
	installed := filepath.Join(tr.top, ".git", installName, binaryName())
	put(t, tr.top, ".git/"+installName+"/"+binaryName(), "the armed hatch")
	self := runningProgram
	t.Cleanup(func() { runningProgram = self })
	runningProgram = func() (string, error) { return installed, nil }
	refused := func(what string) {
		t.Helper()
		code, out := push()
		if code != exitRefused || len(tr.calls(t)) != 1 || !strings.Contains(out, "is "+what) || !strings.Contains(out, "hatch v0.19.0: take main, then task tools") {
			t.Fatalf("exit %d, want a refusal of one %s:\n%s", code, what, out)
		}
	}
	refused("not there")
	name := ".tools/bin/" + proc.LocalFileName("hatch")
	put(t, tr.top, name, "#!/bin/sh\n")
	refused("not a Go program")

	real := readBuild
	t.Cleanup(func() { readBuild = real })
	version := "v0.18.0"
	readBuild = func(p string) (*debug.BuildInfo, error) {
		if !strings.HasSuffix(filepath.ToSlash(p), name) {
			t.Errorf("read %s", p)
		}
		return hatchBuild(version), nil
	}
	refused("hatch v0.18.0, which is older")
	for i, v := range []string{"v0.19.0", "v0.20.0"} {
		version = v
		if code, out := push(); code != 0 || len(tr.calls(t)) != i+2 {
			t.Fatalf("%s: exit %d\n%s", v, code, out)
		}
	}
}

// arm records the setting, keeps it when it arms again without the flag, as the hook does when main moves, and
// drops it for an empty path; armed prints it and takes neither flag. An older hatch leaves a newer install, and
// with it the setting and the bar.
//
// What it costs when this fails: the check goes off by itself at the next move of main.
func TestArmKeepsTheWorktreeHatchSettingUntilToldOtherwise(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.7", "pinned")
	top := libTree(t, "v0.99.7", fx)
	env := libEnv(fx)
	held := filepath.Join(installedOf(t, top), worktreeName)
	run := func(want int, args ...string) string {
		t.Helper()
		code, out := hookRun(t, top, env, "", args...)
		if code != want {
			t.Fatalf("%q: exit %d, want %d\n%s", args, code, want, out)
		}
		return out
	}
	run(exitRefused, "arm", "--worktree-hatch-remedy", "words")
	run(0, "arm", "--worktree-hatch", ".tools/bin/hatch")
	run(0, "arm")
	if got := string(mustRead(t, held)); got != ".tools/bin/hatch\n"+defaultRemedy+"\n" {
		t.Fatalf("after a second arm: %q", got)
	}
	run(0, "arm", "--worktree-hatch-remedy", "take main")
	if out := run(0, "armed"); !strings.Contains(out, "worktree whose .tools/bin/hatch is older") || !strings.Contains(out, "take main") {
		t.Fatalf("armed does not print the setting:\n%s", out)
	}
	run(exitUsage, "armed", "--worktree-hatch", "x")
	run(exitUsage, "arm", "--worktree-hatch", "../hatch")
	run(exitUsage, "arm", "--worktree-hatch", "", "--worktree-hatch-remedy", "words")
	run(exitUsage, "arm", "--worktree-hatch-remedy", "two\nlines")

	newer := filepath.Join(installedOf(t, top), versionName)
	must(t, os.WriteFile(newer, []byte("v0.30.0\n"), 0o600))
	program := mustRead(t, filepath.Join(installedOf(t, top), binaryName()))
	run(exitRefused, "arm", "--worktree-hatch", "")
	if got := string(mustRead(t, held)); got != ".tools/bin/hatch\ntake main\n" || !bytes.Equal(program, mustRead(t, filepath.Join(installedOf(t, top), binaryName()))) {
		t.Fatalf("an older hatch's arm changed the newer install: %q", got)
	}
	must(t, os.Remove(newer))

	run(0, "arm", "--worktree-hatch", "")
	if exists(held) {
		t.Fatal("an empty path left the setting on")
	}
}

// The hatch of hatch's own clone is built from its commit and names no version, so arm refuses the setting there.
func TestArmRefusesTheWorktreeHatchSettingForAHatchWithNoVersion(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	code, out := hookRun(t, top, baseEnv(), "", "arm", "--worktree-hatch", ".tools/bin/hatch")
	if code != exitRefused || !strings.Contains(out, "names no version") || exists(installedOf(t, top)) {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// Through git and the installed hook file, so that which program runs is not assumed: a hook that starts the hatch
// beside it gets the worktree's hatch looked at, and one that starts another copy, as a worktree's own pin is, is
// refused for that.
//
// What it costs when this fails: a hook line that starts the worktree's old hatch passes its pushes.
func TestOnlyTheInstalledHatchChecksAWorktreeHatch(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	remote := t.TempDir()
	gittest.Init(t, remote, "--bare")
	self, err := os.Executable()
	must(t, err)
	program := mustRead(t, self)
	installed := filepath.Join(tr.top, ".git", installName)
	must(t, os.MkdirAll(installed, 0o755))
	must(t, os.WriteFile(filepath.Join(installed, binaryName()), program, 0o755))
	pinned := filepath.Join(t.TempDir(), binaryName())
	must(t, os.WriteFile(pinned, program, 0o755))
	put(t, tr.top, ".git/"+installName+"/"+worktreeName, ".tools/bin/hatch\ntake main\n")
	put(t, tr.top, ".tools/bin/"+proc.LocalFileName("hatch"), "no Go program")
	gitT(t, tr.top, "config", "core.hooksPath", filepath.ToSlash(installed))
	for start, want := range map[string]string{
		`"$(cd "$(dirname "$0")" && pwd)/hatch"`: "is not a Go program that can be read",
		"'" + filepath.ToSlash(pinned) + "'":     "installed beside the hook alone",
	} {
		line := "#!/bin/sh\nexec " + start + " hook pre-push --remote=\"$1\" --url=\"$2\" --sources tools.mod -- git version\n"
		must(t, os.WriteFile(filepath.Join(installed, "pre-push"), []byte(line), 0o755))
		code, out := gitPush(t, tr.top, remote)
		if code == 0 || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d, want %q\n%s", start, code, want, out)
		}
	}
}

// arm takes the setting for a hatch that looks at it, and keeps it for none older: a pin that goes back below the
// first such release is refused, armed is not green for that install, and the library shim is refused outright.
//
// What it costs when this fails: armed says a worktree is held to a hatch that never looks.
//
//nolint:paralleltest // it raises worktreeSince
func TestArmRefusesTheSettingForAHatchThatDoesNotLookAtIt(t *testing.T) {
	for version, refused := range map[string]bool{"v0.22.9": true, "v0.23.0-rc.1": true, "v0.23.0": false, "v0.23.1": false, "(devel)": true, "": true} {
		if got := tooOld(version); (got != "") != refused {
			t.Errorf("%q: %q", version, got)
		}
	}
	fx := hatchProxy(t, "v0.99.6", "older")
	newer := hatchProxy(t, "v0.99.7", "pinned")
	top := libTree(t, "v0.99.7", newer)
	since := worktreeSince
	t.Cleanup(func() { worktreeSince = since })
	worktreeSince = "v0.99.7"
	if code, out := hookRun(t, top, libEnv(newer), "", "arm", "--worktree-hatch", "a/hatch"); code != exitDone {
		t.Fatalf("the first release with the check: exit %d\n%s", code, out)
	}
	put(t, top, "tools/hatch.mod", pinMod("v0.99.6"))
	put(t, top, "tools/hatch.sum", fx.sum)
	gitT(t, top, "commit", "-q", "-am", "the pin goes back")
	fetched(t, top)
	code, out := hookRun(t, top, libEnv(fx), "", "arm")
	if code != exitRefused || !strings.Contains(out, "v0.99.6") || !strings.Contains(out, "v0.99.7") {
		t.Fatalf("a kept setting and an older pin: exit %d\n%s", code, out)
	}
	if code, out := hookRun(t, top, libEnv(fx), "", "arm", "--worktree-hatch", ""); code != exitDone {
		t.Fatalf("turning it off: exit %d\n%s", code, out)
	}
	put(t, top, ".git/"+installName+"/"+worktreeName, "a/hatch\nwords\n")
	if code, out := hookRun(t, top, libEnv(fx), "", "armed"); code != 1 || !strings.Contains(out, "from before v0.99.7") {
		t.Fatalf("armed with an older hatch: exit %d\n%s", code, out)
	}
}

// arm refuses the setting where the ref's pre-push is the library shim.
func TestArmRefusesTheWorktreeHatchSettingForTheShim(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.7", "pinned")
	top := libTree(t, "v0.99.7", fx)
	putHook(t, top, "pre-push", shim.Text)
	gitT(t, top, "commit", "-q", "-am", "the shim")
	fetched(t, top)
	code, out := hookRun(t, top, libEnv(fx), "", "arm", "--worktree-hatch", "a/hatch")
	if code != exitRefused || !strings.Contains(out, "library shim") || exists(installedOf(t, top)) {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// gitPush pushes HEAD of top to remote through the clone's hooks, and returns git's exit code and what it printed.
func gitPush(t *testing.T, top, remote string) (int, string) {
	t.Helper()
	git, err := exec.LookPath("git")
	must(t, err)
	res, err := proc.Run(t.Context(), proc.Cmd{Path: git, Args: []string{"push", remote, "HEAD:refs/heads/x"}, Dir: top, Env: baseEnv(), Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
	must(t, err)
	return res.Code, string(res.Stdout) + string(res.Stderr)
}

// With the setting on, a built-in line too is checked by the installed hatch alone, so a line that starts another
// one shows at its first push.
//
// What it costs when this fails: a ref whose hook starts a pin of the checkout is armed with the setting and never
// refused.
func TestABuiltInLineTooIsCheckedByTheInstalledHatchAlone(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck
	tr, head := shimTree(t, standinCfg{}, releasePin)
	standinCheck(t, tr, time.Minute)
	if code, out := shimPush(t, tr, head); code != 0 || len(tr.calls(t)) != 3 {
		t.Fatalf("the setting off: exit %d\n%s", code, out)
	}
	put(t, tr.top, ".git/"+installName+"/"+worktreeName, ".tools/bin/hatch\ntake main\n")
	if code, out := shimPush(t, tr, head); code != exitRefused || len(tr.calls(t)) != 3 || !strings.Contains(out, "installed beside the hook alone") {
		t.Fatalf("another program than the installed hatch: exit %d\n%s", code, out)
	}
}
