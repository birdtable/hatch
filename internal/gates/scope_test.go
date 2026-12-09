package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
	"go.yaml.in/yaml/v3"
)

// scopeScript is the script of the scope job's diff step in .github/workflows/test.yml, as the workflow runs it.
func scopeScript(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				ID  string `yaml:"id"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	for _, s := range wf.Jobs["scope"].Steps {
		if s.ID == "diff" && s.Run != "" {
			return s.Run
		}
	}
	t.Fatal("test.yml has no scope job with a diff step that runs a script")
	return ""
}

// gitIn runs git in dir with a bare environment and the identity a commit needs.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	env := append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	res, err := proc.Run(t.Context(), proc.Cmd{Path: path, Args: args, Dir: dir, Env: env, Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("git %s: %v, exit %d\n%s%s", strings.Join(args, " "), err, res.Code, res.Stdout, res.Stderr)
	}
}

// The scope job decides from the pull request's merge commit against its first parent whether a pull request runs
// the tests: one that changes only CHANGELOG.md and .changes/ does not, and every other does. A code file renamed
// into .changes/ shows git diff --name-only only its new name, which is under .changes/, so the pull request would
// skip the tests and the verdict would pass it: the diff counts both sides of a rename. The script is read from the
// workflow and run as it runs there, on a merge commit of each shape.
//
// What it costs when this fails: a pull request that moves code under .changes/ lands with no test, no lint and no
// check run, and the verdict is green.
func TestScopeRunsTheTestsForARenameOutOfCodeIntoTheChangelog(t *testing.T) {
	t.Parallel()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	script := scopeScript(t)
	for _, c := range []struct {
		name string
		edit func(t *testing.T, dir string)
		code string
	}{
		{"a changelog entry", func(t *testing.T, dir string) {
			write(t, dir, ".changes/unreleased/Fixed-1.yaml", "kind: Fixed\n")
			write(t, dir, "CHANGELOG.md", "# Changelog\n\nmore\n")
		}, "false"},
		{"only an svg under docs/mark/", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "docs/mark/x.svg", "<svg/>\n")
		}, "false"},
		{"only a png at the root", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "x.png", "png\n")
		}, "false"},
		{"a go file under docs/mark/", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "docs/mark/x.go", "package mark\n")
		}, "true"},
		{"an svg under testdata/", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "ui/testdata/x.svg", "<svg/>\n")
		}, "true"},
		{"an svg and a go file", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "docs/mark/x.svg", "<svg/>\n")
			write(t, dir, "b.go", "package b\n")
		}, "true"},
		{"a markdown file under docs/", func(t *testing.T, dir string) {
			t.Helper()
			write(t, dir, "docs/x.md", "text\n")
		}, "true"},
		{"a code file", func(t *testing.T, dir string) { write(t, dir, "b.go", "package b\n") }, "true"},
		{"a code file renamed into .changes/", func(t *testing.T, dir string) {
			gitIn(t, dir, "mv", "a.go", ".changes/a.go")
		}, "true"},
		{"a changelog file renamed into code", func(t *testing.T, dir string) {
			gitIn(t, dir, "mv", ".changes/note.md", "note.go")
		}, "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gitIn(t, dir, "init", "-q", "-b", "main")
			write(t, dir, "a.go", "package a\n\nfunc A() int { return 1 }\n\nfunc B() int { return 2 }\n")
			write(t, dir, ".changes/note.md", "a note of some length, long enough for git to see the same file\n")
			write(t, dir, "CHANGELOG.md", "# Changelog\n")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "base")
			gitIn(t, dir, "switch", "-q", "-c", "pr")
			c.edit(t, dir)
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "pr")
			gitIn(t, dir, "switch", "-q", "main")
			gitIn(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "pr")
			out := filepath.Join(t.TempDir(), "output")
			res, err := proc.Run(t.Context(), proc.Cmd{Path: bash, Args: []string{"-c", script}, Dir: dir,
				Env: append(os.Environ(), "EVENT=pull_request", "GITHUB_OUTPUT="+out), Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
			if err != nil || res.Code != 0 {
				t.Fatalf("the scope script: %v, exit %d\n%s%s", err, res.Code, res.Stdout, res.Stderr)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if want := "code=" + c.code + "\n"; string(got) != want {
				t.Errorf("scope wrote %q, want %q", got, want)
			}
		})
	}
}

// The scope script reads a long file list as it reads a short one. Under the pipefail GitHub gives a bash step, a
// pipeline of printf into grep -q fails on a list longer than the pipe holds: grep exits at the first code path, printf
// dies of SIGPIPE, and the script takes the pull request for a changelog-only one. A stand-in git prints the list, so the
// test needs no repository of that size, and the script runs with bash -eo pipefail, as the workflow's step does.
//
// What it costs when this fails: a big code pull request skips the test, lint and check jobs, and only the verdict runs.
func TestScopeReadsALongFileListAsAShortOne(t *testing.T) {
	t.Parallel()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal("bash is not on PATH:", err)
	}
	script := scopeScript(t)
	var changes strings.Builder
	for i := range 5000 {
		changes.WriteString(".changes/unreleased/Fixed-a-long-entry-name-" + strconv.Itoa(i) + ".yaml\n")
	}
	for _, c := range []struct {
		name  string
		files string
		code  string
	}{
		{"one code file among thousands of changelog paths", "main.go\nCHANGELOG.md\n" + changes.String(), "true"},
		{"only thousands of changelog paths", "CHANGELOG.md\n" + changes.String(), "false"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			bin := t.TempDir()
			write(t, bin, "files", c.files)
			// The stand-in answers git diff with the list and nothing else.
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ncat \"$(dirname \"$0\")/files\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "output")
			res, err := proc.Run(t.Context(), proc.Cmd{Path: bash, Args: []string{"-eo", "pipefail", "-c", script}, Dir: t.TempDir(),
				Env:     append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "EVENT=pull_request", "GITHUB_OUTPUT="+out),
				Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
			if err != nil || res.Code != 0 {
				t.Fatalf("the scope script: %v, exit %d\n%.2000s%.2000s", err, res.Code, res.Stdout, res.Stderr)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if want := "code=" + c.code + "\n"; string(got) != want {
				t.Errorf("scope wrote %q, want %q", got, want)
			}
		})
	}
}

// The scope script takes an error of its own check for code. A stand-in awk exits 2 as awk does on an error, and the
// list is only the changelog, which would be no code if the check had run: the script must still write code=true.
//
// What it costs when this fails: a broken awk on the runner skips the test, lint and check jobs of every pull request.
func TestScopeTakesAnErroringCheckForCode(t *testing.T) {
	t.Parallel()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal("bash is not on PATH:", err)
	}
	script := scopeScript(t)
	bin := t.TempDir()
	write(t, bin, "files", "CHANGELOG.md\n")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ncat \"$(dirname \"$0\")/files\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "awk"), []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "output")
	res, err := proc.Run(t.Context(), proc.Cmd{Path: bash, Args: []string{"-eo", "pipefail", "-c", script}, Dir: t.TempDir(),
		Env:     append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "EVENT=pull_request", "GITHUB_OUTPUT="+out),
		Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("the scope script: %v, exit %d\n%.2000s%.2000s", err, res.Code, res.Stdout, res.Stderr)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "code=true\n"; string(got) != want {
		t.Errorf("scope wrote %q, want %q", got, want)
	}
}

// write puts text at name under dir, making its folders.
func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
