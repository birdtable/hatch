package secrets

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
)

// wrapName is the name the test binary is given, to stand in front of git: TestMain sees it in os.Args[0].
const wrapName = "gitwrap"

// copyName is the argument on which the test binary writes a copy of itself to the path after it (TestMain).
const copyName = "standin-copy"

// copySelf writes this binary to path, executable.
func copySelf(path string) int {
	exe, err := os.Executable()
	if err != nil {
		return 96
	}
	data, err := os.ReadFile(exe)
	if err != nil || os.WriteFile(path, data, 0o700) != nil {
		return 96
	}
	return 0
}

// wrapGit runs the git named in the file "real" beside the binary, and writes its arguments to the file "log" beside
// it, one run a line, each argument ended by a unit separator.
func wrapGit(args []string) int {
	exe, err := os.Executable()
	if err != nil {
		return 96
	}
	dir := filepath.Dir(exe)
	real, err := os.ReadFile(filepath.Join(dir, "real"))
	if err != nil {
		return 96
	}
	f, err := os.OpenFile(filepath.Join(dir, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 96
	}
	_, err = f.WriteString(strings.Join(args, "\x1f") + "\n")
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return 96
	}
	cmd := exec.CommandContext(context.Background(), string(real), args...) //nolint:gosec // the stand-in runs the git the test named
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr      //nolint:forbidigo // the stand-in is a child process: it passes the streams of git through
	if err := cmd.Run(); err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return ee.ExitCode()
		}
		return 96
	}
	return 0
}

// gitCalls runs trackedTree on dir with a recording git in front of the real one, and returns the arguments of each run.
func gitCalls(t *testing.T, dir string) [][]string {
	t.Helper()
	g, err := gitrun.Open(time.Minute, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	wrap := filepath.Join(folder, wrapName+filepath.Ext(self))
	// This process never holds the program open for writing: a process another test starts would inherit the file, and
	// Linux will not run a file that is open for writing. So it is a link, else a copy that a child makes.
	if os.Link(self, wrap) != nil {
		if out, err := exec.CommandContext(t.Context(), self, copyName, wrap).CombinedOutput(); err != nil { //nolint:gosec // the test binary itself
			t.Fatal(err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "real"), []byte(g.Path), 0o600); err != nil {
		t.Fatal(err)
	}
	g.Path = wrap
	if _, reason := trackedTree(context.Background(), g, dir, emptyTreeSHA1); reason != "" {
		t.Fatal(reason)
	}
	log, err := os.ReadFile(filepath.Join(folder, "log"))
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for line := range strings.SplitSeq(strings.TrimSpace(string(log)), "\n") {
		calls = append(calls, strings.Split(line, "\x1f"))
	}
	return calls
}

// has is whether args holds the setting key=value after a -c.
func has(args []string, setting string) bool {
	for i, a := range args {
		if a == "-c" && i+1 < len(args) && args[i+1] == setting {
			return true
		}
	}
	return false
}

// The two gits that record the work tree, update-index and add, are told the settings of the repository that the scan's
// own git directory cannot give them: core.ignoreCase=false and core.splitIndex=false on both, and the repository's own
// core.sharedRepository on the add (none where it sets none). The scan's directory takes ignoreCase from a probe of the
// temp folder, so a row of names one case apart can show it only on a volume that differs from the repository's; this
// row reads what git was asked, on every system.
//
// What it costs when this fails: --tree is green on a token in K.txt beside k.txt, is red on every run where the
// repository splits its index, or writes object folders other accounts of its group cannot.
func TestATreeScanTellsGitTheSettingsOfTheRepositoryTheRunsDirectoryLacks(t *testing.T) {
	t.Parallel()
	for name, shared := range map[string]string{"a shared repository": "0660", "no setting": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n"})
			if shared != "" {
				gitT(t, dir, "config", "core.sharedRepository", shared)
			}
			write(t, dir, "a.txt", "two\n")
			var index, add []string
			for _, call := range gitCalls(t, dir) {
				switch {
				case slices.Contains(call, "update-index") && slices.Contains(call, "--index-info"):
					index = call
				case slices.Contains(call, "add") && slices.Contains(call, "--update"):
					add = call
				}
			}
			if index == nil || add == nil {
				t.Fatalf("the scan ran no update-index (%v) or no add (%v)", index, add)
			}
			for what, call := range map[string][]string{"update-index": index, "add": add} {
				for _, want := range []string{"core.ignoreCase=false", "core.splitIndex=false"} {
					if !has(call, want) {
						t.Errorf("git %s was not given -c %s: %q", what, want, call)
					}
				}
			}
			if got := has(add, "core.sharedRepository="+shared); shared != "" && !got {
				t.Errorf("git add was not given -c core.sharedRepository=%s: %q", shared, add)
			}
			if shared == "" {
				for _, a := range add {
					if strings.HasPrefix(a, "core.sharedRepository=") {
						t.Errorf("git add was given %s where the repository sets none", a)
					}
				}
			}
		})
	}
}
