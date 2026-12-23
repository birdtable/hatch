package leak

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// unpushed makes a repository whose origin is an empty bare repository, with one commit for each set of files, and
// returns the folder and the shas a hook would give for a first push of main. A nil text removes the file.
func unpushed(t *testing.T, commits ...map[string]*string) (string, string) {
	t.Helper()
	bare := t.TempDir()
	gittest.Init(t, bare, "--bare", "-b", "main")
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	git(t, dir, "remote", "add", "origin", bare)
	for _, files := range commits {
		for name, body := range files {
			if body == nil {
				git(t, dir, "rm", "-q", name)
				continue
			}
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(*body), 0o600); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", name)
		}
		git(t, dir, "commit", "-q", "-m", "seed")
	}
	return dir, git(t, dir, "rev-parse", "HEAD") + ":" + strings.Repeat("0", 40)
}

func holds(s string) *string { return &s }

func namesFile(t *testing.T) string {
	t.Helper()
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return list
}

// The first push of one commit to an empty remote is read as a first push and every step runs over that commit and
// passes it, with the real gitleaks, the checksum lines in the sum file of a modfile among what it reads.
//
// What it costs when this fails: no repository can be seeded through its hook, or one is seeded unchecked.
func TestAFirstPushRunsEveryStepOverTheCommit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the real gitleaks")
	}
	sum := "example.com/" + "token" + " v1.0.0 h1:" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU5oTiPnBxCy0" + "=\n"
	dir, refs := unpushed(t, map[string]*string{
		"go.mod":         holds("module example.com/seed\n\ngo 1.21\n"),
		"a.go":           holds("// Package seed is a seed.\npackage seed\n"),
		"tools/task.sum": holds(sum),
	})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
	if code != 0 {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	for _, want := range []string{"first push: origin holds no ref", "hooks ok", "public-text ok, 3 files and 1 commits", "names ok, 3 files and 1 commits", "secrets ok, first-push rules"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
}

// A key in a file of a first push is refused by the real gitleaks, and so is one in a .sum file on a line that is no
// module checksum.
//
// What it costs when this fails: a seed publishes a key.
func TestAKeyInAFirstPushIsRefused(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the real gitleaks")
	}
	line := "api_key = \"" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU" + "\"\n"
	for _, name := range []string{"conf.txt", "tools/task.sum"} {
		dir, refs := unpushed(t, map[string]*string{name: holds(line)})
		code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
		if code != 1 || !strings.Contains(out, "names ok") || !strings.Contains(out, "secrets refused") || strings.Contains(out, "not read:") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

// A checksum-shaped line in a .sum file anywhere but directly under tools/ is refused by the real gitleaks.
//
// What it costs when this fails: a key written in that shape, in any file named .sum, is published by a seed.
func TestAChecksumLineOutsideToolsIsRefused(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the real gitleaks")
	}
	sum := "example.com/" + "token" + " v1.0.0 h1:" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU5oTiPnBxCy0" + "=\n"
	for i, name := range []string{"task.sum", "docs/task.sum", "docs/tools/task.sum", "tools/deep/task.sum"} {
		dir, refs := unpushed(t, map[string]*string{name: holds(sum)})
		env := []string{RefsVar + "=" + refs, "NAMES_FILE=" + namesFile(t)}
		var code int
		var out, errb string
		// The first goes through the whole check, the rest through the secrets step.
		if i == 0 {
			code, out, errb = leak(t, dir, env...)
		} else {
			code, out, errb = stepped(t, dir, []string{"secrets"}, env...)
		}
		if code != 1 || (i == 0 && !strings.Contains(out, "names ok")) || !strings.Contains(out, "secrets refused") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

// A planted name is refused, in the one commit of a first push and in a file a later commit removed, with and
// without the refs variable.
//
// What it costs when this fails: the history of a new repository publishes a name no step read.
func TestAPlantedNameInAFirstPushIsRefused(t *testing.T) {
	t.Parallel()
	word := "zork" + "mid"
	for name, commits := range map[string][]map[string]*string{
		"one commit":    {{"a.txt": holds("say " + word + "\n")}},
		"removed later": {{"a.txt": holds("say " + word + "\n"), "b.txt": holds("fine\n")}, {"a.txt": nil}},
		"an empty file": {{word + ".txt": holds(""), "b.txt": holds("fine\n")}, {word + ".txt": nil}},
	} {
		dir, refs := unpushed(t, commits...)
		for _, extra := range [][]string{{RefsVar + "=" + refs}, nil} {
			env := append(extra, "NAMES_FILE="+namesFile(t))
			var code int
			var out, errb string
			// One push goes through the whole check, with refs and without; the others through the names step.
			switch {
			case name == "one commit":
				code, out, errb = leak(t, dir, env...)
			case extra != nil:
				code, out, errb = stepped(t, dir, []string{"names"}, env...)
			default:
				continue
			}
			if code != 1 || !strings.Contains(out, "first push") || !strings.Contains(out, "names refused") {
				t.Errorf("%s, refs %v: exit %d\nout %s\nerr %s", name, extra != nil, code, out, errb)
			}
			if strings.Contains(out+errb, word) {
				t.Errorf("%s: the refusal printed the name:\n%s%s", name, out, errb)
			}
		}
	}
}

// Every hooks file of a first push is new: refused, and allowed only by the variable.
//
// What it costs when this fails: a seed brings hooks nobody said could run.
func TestAFirstPushListsEveryHooksFileAsNew(t *testing.T) {
	t.Parallel()
	dir, refs := unpushed(t, map[string]*string{"hooks/pre-push": holds("#!/bin/sh\n")})
	list := "NAMES_FILE=" + namesFile(t)
	code, out, errb := leak(t, dir, RefsVar+"="+refs, list)
	if code != 1 || !strings.Contains(out, "hooks refused") || !strings.Contains(errb, "hooks/pre-push") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
	// The run goes on past the hooks step; the secrets step needs the real gitleaks, which this row does not.
	_, out, errb = leak(t, dir, RefsVar+"="+refs, list, AllowHooksVar+"=1")
	if !strings.Contains(out, "hooks ok, "+AllowHooksVar+"=1 allowed hooks/pre-push") {
		t.Errorf("allowed? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A ref with no merge base is refused as before when origin holds anything, when it holds main and this clone has
// forgotten it, when origin cannot be asked, and when the caller names a base ref of its own.
//
// What it costs when this fails: a flag, a deleted ref or an unrelated branch gets a push read under rules that are
// only for a repository that holds nothing.
func TestOnlyAnEmptyOriginMakesAFirstPush(t *testing.T) {
	t.Parallel()
	list := "NAMES_FILE=" + namesFile(t)
	zeroAndName := ":" + strings.Repeat("0", 40) + ":" + topic
	refused := func(name, dir string, args ...string) {
		t.Helper()
		var out, errb bytes.Buffer
		head := git(t, dir, "rev-parse", "HEAD")
		environ := append(os.Environ(), list, RefsVar+"="+head+zeroAndName)
		code := Run(t.Context(), dir, environ, append([]string{"--names-list-env", "NAMES_FILE"}, args...), &out, &errb)
		if code != 2 || strings.Contains(out.String(), "first push") || strings.Contains(out.String(), " ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out.String(), errb.String())
		}
	}

	dir, _ := unpushed(t, map[string]*string{"a.txt": holds("fine\n")})
	git(t, dir, "push", "-q", "origin", "main")
	git(t, dir, "checkout", "-q", "--orphan", "other")
	git(t, dir, "commit", "-q", "-m", "unrelated")
	refused("unrelated to origin/main", dir)
	git(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	refused("origin/main deleted here", dir)

	dir, _ = unpushed(t, map[string]*string{"a.txt": holds("fine\n")})
	refused("a base ref of the caller's", dir, "--base-ref", "refs/remotes/origin/none")
	git(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	refused("origin cannot be asked", dir)
}

// A first push goes through every step when the git configuration names a hook, as an account that runs checks of
// its own before a push has it. The hook is named in this repository's configuration alone. A git older than 2.54
// reads no configured hook, so the row proves nothing there.
//
// What it costs when this fails: no repository can be seeded from a machine whose configuration names a hook.
func TestAFirstPushWithAConfiguredHookRunsEveryStep(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the real gitleaks")
	}
	dir, refs := unpushed(t, map[string]*string{"a.txt": holds("fine\n")})
	git(t, dir, "config", "hook.seed.command", "true")
	git(t, dir, "config", "hook.seed.event", "pre-push")
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
	if code != 0 || !strings.Contains(out, "first push: origin holds no ref") || !strings.Contains(out, "secrets ok, first-push rules") {
		t.Errorf("a first push with a configured hook: exit %d, want 0 with every step run\nout %s\nerr %s", code, out, errb)
	}
}
