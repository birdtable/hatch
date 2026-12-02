//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
)

// The pre-commit hook's commands, every line that is no comment: gofmt over the staged Go files and nothing else.
const preCommit = `set -eu
cd "$(git rev-parse --show-toplevel)"
staged=$(git diff --cached --name-only --diff-filter=ACMR -- '*.go')
[ -n "$staged" ] || exit 0
unformatted=$(git diff --cached --name-only -z --diff-filter=ACMR -- '*.go' | xargs -0 gofmt -l --)
[ -n "$unformatted" ] || exit 0
echo 'pre-commit: refused: gofmt would change these staged files: format them and stage them again' >&2
printf '%s\n' "$unformatted" >&2
exit 1
`

// Neither test is built on Windows: git runs the hook there with its own sh, which is not on PATH for the second.
//
// A commit runs gofmt and no more: go vet and go test are CI's.
//
// What it costs when this fails: every commit starts a build or a test run on the committer's machine.
func TestThePreCommitHookRunsGofmtAlone(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../../hooks/pre-commit")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	if lines[0] != "#!/bin/sh" {
		t.Errorf("the first line is %q", lines[0])
	}
	var got strings.Builder
	for _, l := range lines {
		if l != "" && !strings.HasPrefix(l, "#") {
			got.WriteString(l + "\n")
		}
	}
	if got.String() != preCommit {
		t.Errorf("hooks/pre-commit runs:\n%s\nwant:\n%s", got.String(), preCommit)
	}
}

// The hook refuses a staged Go file gofmt would change, and names it; it passes a formatted one, one with a space
// in its name, and a commit with no Go file.
//
// What it costs when this fails: an unformatted file is committed, or no commit can be made.
func TestThePreCommitHookRefusesAnUnformattedStagedFile(t *testing.T) {
	t.Parallel()
	hook, err := filepath.Abs("../../hooks/pre-commit")
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir, name string, args ...string) (int, string) {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatalf("%s is not on PATH: %v", name, err)
		}
		res, err := proc.Run(t.Context(), proc.Cmd{Path: path, Args: args, Dir: dir, Env: os.Environ(), Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return res.Code, string(res.Stdout) + string(res.Stderr)
	}
	for name, c := range map[string]struct {
		file, text string
		code       int
	}{
		"unformatted":  {"a.go", "package a\nfunc  A() {}\n", 1},
		"formatted":    {"a b.go", "package a\n", 0},
		"no Go file":   {"a.txt", "func  A\n", 0},
		"not a parse":  {"a.go", "not go\n", 1},
		"a dash first": {"-a.go", "package a\n", 0},
	} {
		dir := t.TempDir()
		gittest.Init(t, dir, "-b", "main")
		if err := os.WriteFile(filepath.Join(dir, c.file), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, out := run(dir, "git", "add", "--", c.file); code != 0 {
			t.Fatalf("%s: git add exit %d: %s", name, code, out)
		}
		code, out := run(dir, "sh", hook)
		if (code == 0) != (c.code == 0) || (c.code != 0 && !strings.Contains(out, c.file)) {
			t.Errorf("%s: exit %d, want %d:\n%s", name, code, c.code, out)
		}
	}
}
