package shim

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
)

// The shim, run by a real git push on this system's sh, runs the tool the pin names with git's two arguments and
// its ref lines, and answers its exit code; with a vendor folder or a replace in the pin it refuses before go
// runs anything. The pin here names a stand-in module in place of hatch, by a replace, so the one row that runs
// the tool writes the replace in a go.mod form the shim's own line does not read: a go.work cannot be used, as
// the shim turns it off. That row therefore runs the shim's last line by itself.
//
// What it costs when this fails: a library's push runs no check, or runs the branch's own code as the check.
func TestTheShimRunsThePinnedToolAndRefusesWhatWouldStandInForIt(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	env := gitenv.Repo(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local",
		// A UTF-8 locale, where a tool of the shim's may stop at a byte that is none.
		"LC_ALL=en_US.UTF-8")
	attemptIn := func(env []string, dir string, args ...string) (int, string) {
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
	attempt := func(dir string, args ...string) (int, string) {
		t.Helper()
		return attemptIn(env, dir, args...)
	}
	git := func(dir string, args ...string) {
		t.Helper()
		if code, out := attempt(dir, args...); code != 0 {
			t.Fatalf("git %v: exit %d\n%s", args, code, out)
		}
	}
	// repo is a clone whose pre-push is hook, with files beside it, and a bare origin.
	repo := func(hook string, files map[string]string) string {
		t.Helper()
		base := t.TempDir()
		remote, dir := filepath.Join(base, "remote.git"), filepath.Join(base, "clone")
		gittest.Init(t, remote, "--bare", "-b", "main")
		gittest.Init(t, dir, "-b", "main")
		files[Path] = hook
		for name, text := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		git(dir, "add", "-A")
		git(dir, "update-index", "--chmod=+x", Path)
		git(dir, "commit", "-q", "-m", "base")
		git(dir, "update-ref", "refs/remotes/origin/main", "HEAD")
		git(dir, "config", "core.hooksPath", "hooks")
		git(dir, "remote", "add", "origin", remote)
		return dir
	}
	standIn := func() map[string]string {
		return map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.24\n",
			PinPath: "module example.com/lib/tools/hatch\n\ngo 1.24\n\ntool example.com/standin/cmd/hatch\n\n" +
				"require example.com/standin v0.0.0\n\nreplace example.com/standin => ./standin\n",
			SumPath:                     "",
			"standin/go.mod":            "module example.com/standin\n\ngo 1.24\n",
			"standin/cmd/hatch/main.go": "package main\n\nimport (\n\t\"fmt\"\n\t\"io\"\n\t\"os\"\n)\n\nfunc main() {\n\tin, _ := io.ReadAll(os.Stdin)\n\tfmt.Fprintf(os.Stderr, \"stand-in ran %v lines=%q\\n\", os.Args[1:], in)\n\tos.Exit(7)\n}\n",
		}
	}
	lines := strings.Split(strings.TrimSuffix(Text, "\n"), "\n")
	last := "#!/bin/sh\n" + lines[len(lines)-1] + "\n"

	code, out := attempt(repo(last, standIn()), "push", "origin", "main")
	if code == 0 || !strings.Contains(out, "stand-in ran [hook pre-push --remote=origin --url=") || !strings.Contains(out, "refs/heads/main") {
		t.Errorf("the shim's go line did not run the pinned tool with git's arguments and lines, or its red passed (exit %d):\n%s", code, out)
	}

	for name, files := range map[string]map[string]string{
		"a replace in the pin":                     standIn(),
		"an indented replace":                      {PinPath: "module x\n\n  replace(\n\ta => ./a\n)\n"},
		"a vendor folder":                          {PinPath: "module x\n", "vendor/modules.txt": "# x\n"},
		"a replace before a byte that is no UTF-8": {PinPath: "module x\n\nreplace a => ./a // \xff\n"},
	} {
		code, out := attempt(repo(Text, files), "push", "origin", "main")
		if code == 0 || !strings.Contains(out, "pre-push: refused: vendor/ or a replace") || strings.Contains(out, "stand-in ran") {
			t.Errorf("%s: the shim did not refuse before go ran (exit %d):\n%s", name, code, out)
		}
	}

	for name, pin := range map[string]string{
		"a pseudo-version":                          "require github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // indirect\n",
		"a pre-release in a block":                  "require (\n\tgithub.com/birdtable/hatch v0.14.0\n\tgithub.com/birdtable/go-files v0.17.0-rc.1\n)\n",
		"a nested module's":                         "require github.com/birdtable/go-testkit/taskfile v0.1.2-0.20261130163556-3abcedc467a5\n",
		"a version that is a branch":                "require github.com/birdtable/go-proc main\n",
		"a release with a capital V":                "require github.com/birdtable/go-proc V0.24.0\n",
		"a quoted path":                             "require \"github.com/birdtable/go-pro\\x63\" v0.24.1-0.20261130163556-3abcedc467a5\n",
		"a back-quoted path":                        "require `github.com/birdtable/go-proc` v0.24.0\n",
		"a third party's quoted version":            "require example.com/unasked \"v0.0.0-20260101000000-abcdefabcdef\"\n",
		"the same quoted version in a block":        "require (\n\texample.com/unasked \"v0.0.0-20260101000000-abcdefabcdef\"\n)\n",
		"a release in the comment":                  "require github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // birdtable/x v1.0.0\n",
		"the same in a block":                       "require (\n\tgithub.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // birdtable/x v1.0.0\n)\n",
		"the same after a byte that is no UTF-8":    "require github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // \xff birdtable/x v1.0.0\n",
		"the same after a NUL byte in a line ahead": "\x00\nrequire github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5\n",
		"an owner in another case":                  "tool github.com/Birdtable/hatch/cmd/hatch\n\nrequire github.com/Birdtable/hatch v0.14.1-0.20261130163556-3abcedc467a5\n",
	} {
		files := standIn()
		files[PinPath] = "module x\n\ngo 1.24\n\n" + pin
		code, out := attempt(repo(Text, files), "push", "origin", "main")
		if code == 0 || !strings.Contains(out, "pre-push: refused: tools/hatch.mod must name each github.com/birdtable module") {
			t.Errorf("%s: the shim did not refuse before go ran (exit %d):\n%s", name, code, out)
		}
	}

	// A pin with none of these passes the shim's own lines and reaches go, which answers for it.
	passes := "module github.com/birdtable/lib/tools/hatch\n\ngo 1.24\n// replace is only a comment here\n// birdtable/hatch is the check\n\n" +
		"tool github.com/birdtable/hatch/cmd/hatch // the check\n\n" +
		"require (\n\tgithub.com/birdtable/hatch v0.14.0\n\tgithub.com/birdtable/go-proc v0.24.0 // indirect\n" +
		"\tgithub.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6 // not birdtable/x main\n)\n"
	// The pin is origin/main's own, so the shim's own lines are all that can refuse it.
	code, out = attempt(repo(Text, map[string]string{"go.mod": "module example.com/lib\n\ngo 1.24\n", PinPath: passes, "tools/hatch.sum": ""}), "push", "origin", "main")
	if code == 0 || strings.Contains(out, "pre-push: refused:") {
		t.Errorf("a pin of releases with no replace: want go's own refusal with no sum, not the shim's (exit %d):\n%s", code, out)
	}
}
