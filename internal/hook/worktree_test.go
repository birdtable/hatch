package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/birdtable/go-proc/proc"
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
//nolint:paralleltest // it swaps readBuild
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
