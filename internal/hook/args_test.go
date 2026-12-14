package hook

import (
	"strings"
	"testing"
)

// git's remote name and url reach hatch only as the values of --remote and --url, and one that starts with - is
// refused. The old line, which passes them bare, is refused whatever they hold.
//
// What it costs when this fails: a remote's name is read as a flag, so it puts a work tree's folder on the task's
// PATH, runs a pushed file, or changes what is checked.
func TestARemoteNamedAsAFlagIsRefusedAndRunsNothing(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	const url = "https://example.invalid/r.git"
	line := "refs/heads/topic " + tr.second + " refs/heads/topic " + zero + "\n"
	for name, c := range map[string]struct {
		git  []string
		want string
	}{
		"bare, a remote named --tools=x":      {[]string{"--tools=x", url}, "--remote"},
		"bare, a remote named --prepare=y":    {[]string{"--prepare=y", url}, "--remote"},
		"bare, a url that starts with -":      {[]string{"origin", "--isolated"}, "--remote"},
		"bare, three":                         {[]string{"origin", url, "extra"}, "--remote"},
		"bare, one":                           {[]string{"origin"}, "--remote"},
		"a value, a remote named --tools=x":   {[]string{"--remote=--tools=x", "--url=" + url}, "starts with -"},
		"a value, a remote named --prepare=y": {[]string{"--remote=--prepare=y", "--url=" + url}, "starts with -"},
		"a value, a url that starts with -":   {[]string{"--remote=origin", "--url=--isolated"}, "starts with -"},
	} {
		args := append(append([]string{"pre-push"}, c.git...), "--sources", "tools.mod", "--")
		code, out := hookRun(t, tr.top, baseEnv(), line, append(args, tr.task(t, "pre-push")...)...)
		if code != exitUsage || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d, want %d and a refusal saying %q:\n%s", name, code, exitUsage, c.want, out)
		}
	}
	if got := tr.calls(t); got != nil {
		t.Errorf("a refused call ran the task: %q", got)
	}
}

// A hook that runs a task takes git's remote and url bare too, as the first two arguments, and runs its task: the
// bare pair stands for the two flags on any pre-push line.
//
// What it costs when this fails: a task hook that forwards "$@" is refused although the built-in check's is not,
// or the text that says which lines take the pair is wrong.
func TestABarePairBeforeASourcesFlagAndATaskRunsTheTask(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	line := "refs/heads/topic " + tr.second + " refs/heads/topic " + zero + "\n"
	args := append([]string{"pre-push", "origin", "https://example.invalid/r.git", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	if code, out := hookRun(t, tr.top, baseEnv(), line, args...); code != exitDone {
		t.Fatalf("exit %d, want %d:\n%s", code, exitDone, out)
	}
	if got := tr.calls(t); len(got) != 1 {
		t.Errorf("the task ran %q, want once", got)
	}
}
