package hook

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/leak"
	"github.com/birdtable/hatch/internal/shim"
)

const releasePin = "module example.com/lib/tools/hatch\n\ngo 1.27\n\ntool github.com/birdtable/hatch/cmd/hatch\n\n" +
	"require github.com/birdtable/hatch v0.14.0\n"

// shimTree is newTree with pin committed as tools/hatch.mod beside its sum, and that commit's sha.
func shimTree(t *testing.T, cfg standinCfg, pin string) (tree, string) {
	t.Helper()
	tr := newTree(t, cfg)
	put(t, tr.top, shim.PinPath, pin)
	put(t, tr.top, shim.SumPath, "")
	gitT(t, tr.top, "add", "-A")
	gitT(t, tr.top, "commit", "-q", "-m", "pin")
	return tr, gitOut(t, tr.top, "rev-parse", "HEAD")
}

// standinCheck makes the built-in push check run the stand-in for its warm-up and its check and its gofmt, in budget. A test
// that calls it is not parallel.
func standinCheck(t *testing.T, tr tree, budget time.Duration) {
	t.Helper()
	was := selfCheck
	t.Cleanup(func() { selfCheck = was })
	args := func(tier string) []string { return tr.task(t, tier)[1:] }
	selfCheck = func() builtin {
		b := pushCheck()
		b.warm, b.checks, b.gofmt, b.budget = args("warm"), [][]string{args("leak")}, tr.task(t, "fmt"), budget
		return b
	}
}

// shimPush runs the shim's line, hatch hook pre-push with git's two values, for a push of sha.
func shimPush(t *testing.T, tr tree, sha string, env ...string) (int, string) {
	t.Helper()
	line := "refs/heads/topic " + sha + " refs/heads/topic " + zero + "\n"
	return hookRun(t, tr.top, append(baseEnv(), env...), line, "pre-push", "--remote=origin", "--url=https://example.invalid/r.git")
}

// The built-in check is hatch's leak with the private-names list and gofmt -l over the tree, in a minute, after
// a warm-up of leak's scanner, and each is a line hatch takes.
//
// What it costs when this fails: a library on the shim pushes with a step gone, another budget, or a line hatch
// refuses as usage.
func TestTheBuiltInPushCheckIsLeakAndGofmtInAMinute(t *testing.T) {
	t.Parallel()
	b := pushCheck()
	if want := []string{"leak", "--warm"}; !slices.Equal(b.warm, want) {
		t.Errorf("the warm-up is %q, want %q", b.warm, want)
	}
	want := [][]string{{"leak", "--names-list-env", "GRAGAS_NAMES_FILE"}}
	if !slices.EqualFunc(b.checks, want, slices.Equal) || b.budget != time.Minute {
		t.Errorf("the checks are %q in %s", b.checks, b.budget)
	}
	if want := []string{"gofmt", "-l", "."}; !slices.Equal(b.gofmt, want) {
		t.Errorf("the format step is %q, want %q", b.gofmt, want)
	}
	dir := t.TempDir()
	for _, args := range [][]string{b.warm, b.checks[0]} {
		var out bytes.Buffer
		leak.Run(context.Background(), dir, baseEnv(), args[1:], &out, &out)
		if strings.Contains(out.String(), "usage:") {
			t.Errorf("hatch %q is a usage error:\n%s", args, &out)
		}
	}
}

// A line with git's two values or nothing, and no --, is the shim's; any other line without a task is refused.
//
// What it costs when this fails: a hook line that lost its task runs another check than the one it names, or a
// remote named like a flag changes the check.
func TestOnlyAPrePushLineWithNoOtherFlagIsTheShims(t *testing.T) {
	for _, args := range [][]string{
		{"pre-push"}, {"pre-push", "--remote=origin", "--url=https://example.invalid/r.git"},
		// git's own call: the remote and the url, bare, in that order, alone or with the same two as flags.
		{"pre-push", "origin", "https://example.invalid/r.git"},
		{"pre-push", "origin", "u", "--remote=origin", "--url=u"},
	} {
		if c, err := parse(args); err != nil || !c.builtin || !slices.Equal(c.sources, []string{shim.PinPath, shim.SumPath}) {
			t.Errorf("%q: %+v, %v", args, c, err)
		}
	}
	for _, args := range [][]string{
		{"pre-commit"}, {"pre-push", "a", "b", "c"}, {"pre-push", "--sources", "tools.mod"},
		{"pre-push", "--remote=origin", "--url=u", "--"}, {"pre-push", "--keep", "HOME"}, {"pre-push", "--timeout=1h"},
		{"pre-push", "origin"}, {"pre-push", "--remote=origin"}, {"pre-push", "--url=u"},
		// One bare argument, a third, and bare values that the flags contradict, whichever flag disagrees.
		{"pre-push", "origin", "u", "v"}, {"pre-push", "origin", "u", "--remote=other", "--url=u"},
		{"pre-push", "origin", "u", "--remote=origin", "--url=v"}, {"pre-push", "origin", "u", "--url=u"},
		// A bare value that starts with - is a flag to the parser and is refused as one, in either place.
		{"pre-push", "--tools=x", "u"}, {"pre-push", "origin", "--isolated"}, {"pre-push", "origin", "-u"},
		{"pre-push", "--remote", "origin", "--url", "u"}, {"pre-push", "--remote=origin", "--url=u", "--isolated"},
		{"pre-push", "--remote=--tools=x", "--url=u"}, {"pre-push", "--tools=x", "--isolated"},
	} {
		if c, err := parse(args); err == nil || c.builtin {
			t.Errorf("%q was taken: %+v, %v", args, c, err)
		}
	}
}

// hatch hook shim prints the shim byte for byte.
//
// What it costs when this fails: a library commits a hook hatch leak then refuses.
func TestHookShimPrintsTheShim(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), baseEnv(), []string{"shim"}, strings.NewReader(""), &out, &errb); code != 0 || out.String() != shim.Text {
		t.Errorf("exit %d, printed %q\n%s", code, out.String(), &errb)
	}
}

// The shim's push of the clean HEAD runs the warm-up, then each check, at the top, with the pushed refs and the
// names list's variable and no other variable of the caller's.
//
// What it costs when this fails: the push check reads no names list or no range, or hands a check the caller's secrets.
func TestTheShimsPushRunsTheChecksAtTheTop(t *testing.T) {
	tr, head := shimTree(t, standinCfg{show: []string{"GRAGAS_NAMES_FILE", RefsVar, "PLANTED_TOKEN"}}, releasePin)
	standinCheck(t, tr, time.Minute)
	code, out := shimPush(t, tr, head, "GRAGAS_NAMES_FILE=list", "PLANTED_TOKEN=planted")
	if code != 0 || !strings.Contains(out, "running the push check of hatch v0.14.0, 1m0s in all (git push --no-verify skips it)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	env := " GRAGAS_NAMES_FILE=list " + RefsVar + "=" + head + ":" + zero + ":" + hexName("refs/heads/topic") + " PLANTED_TOKEN= @top"
	if got, want := tr.calls(t), []string{"warm" + env, "leak" + env, "fmt" + env}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
}

// git calls pre-push with the remote and the url as its two arguments, so a hook that forwards "$@" gives hatch
// both bare. They run the push check as --remote and --url do, with or without the flags beside them.
//
// What it costs when this fails: a library whose hook forwards "$@", as each library's old hook did, cannot push.
func TestAPositionalRemoteAndUrlRunThePushCheckAsTheFlagsDo(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	const url = "https://example.invalid/r.git"
	for name, git := range map[string][]string{
		"bare":                      {"origin", url},
		"bare, then the same flags": {"origin", url, "--remote=origin", "--url=" + url},
	} {
		tr, head := shimTree(t, standinCfg{show: []string{RefsVar}}, releasePin)
		standinCheck(t, tr, time.Minute)
		line := "refs/heads/topic " + head + " refs/heads/topic " + zero + "\n"
		code, out := hookRun(t, tr.top, baseEnv(), line, append([]string{"pre-push"}, git...)...)
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", name, code, out)
		}
		env := " " + RefsVar + "=" + head + ":" + zero + ":" + hexName("refs/heads/topic") + " @top"
		if got, want := tr.calls(t), []string{"warm" + env, "leak" + env, "fmt" + env}; !slices.Equal(got, want) {
			t.Errorf("%s: ran %q, want %q", name, got, want)
		}
	}
}

// Bare values that the flags contradict, one bare value, three, and a bare value that starts with - run nothing.
//
// What it costs when this fails: a remote named like a flag, or a url the flags did not give, reaches the check.
func TestABareRemoteAndUrlThatAreWrongRunNothing(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	for name, git := range map[string][]string{
		"one":          {"origin"},
		"three":        {"origin", "u", "v"},
		"disagreeing":  {"origin", "u", "--remote=other", "--url=u"},
		"a flag first": {"--tools=x", "u"},
	} {
		tr, head := shimTree(t, standinCfg{}, releasePin)
		standinCheck(t, tr, time.Minute)
		line := "refs/heads/topic " + head + " refs/heads/topic " + zero + "\n"
		if code, out := hookRun(t, tr.top, baseEnv(), line, append([]string{"pre-push"}, git...)...); code != exitUsage {
			t.Errorf("%s: exit %d, want %d:\n%s", name, code, exitUsage, out)
		}
		if got := tr.calls(t); got != nil {
			t.Errorf("%s: a refused call ran %q", name, got)
		}
	}
}

// The built-in check hands the rules-file switch and the hooks switch on to its checks, and nothing else a person
// has set: without the switch the leak step reads it unset, so a rules-file push is refused there.
//
// What it costs when this fails: HATCH_ALLOW_LEAK_RULES=1 never reaches hatch leak through the shim, so a
// library on the shim cannot push a change to its rules file at all.
func TestTheShimsPushHandsTheRulesSwitchOn(t *testing.T) {
	tr, head := shimTree(t, standinCfg{show: []string{leak.AllowRulesVar, leak.AllowHooksVar, "PLANTED_TOKEN"}}, releasePin)
	standinCheck(t, tr, time.Minute)
	for _, c := range []struct {
		name string
		env  []string
		want string
	}{
		{"the rules switch set", []string{leak.AllowRulesVar + "=1", "PLANTED_TOKEN=planted"}, " " + leak.AllowRulesVar + "=1 " + leak.AllowHooksVar + "= PLANTED_TOKEN= @top"},
		{"both switches set", []string{leak.AllowRulesVar + "=1", leak.AllowHooksVar + "=1"}, " " + leak.AllowRulesVar + "=1 " + leak.AllowHooksVar + "=1 PLANTED_TOKEN= @top"},
		{"no switch set", nil, " " + leak.AllowRulesVar + "= " + leak.AllowHooksVar + "= PLANTED_TOKEN= @top"},
	} {
		if code, out := shimPush(t, tr, head, append([]string{"GRAGAS_NAMES_FILE=list"}, c.env...)...); code != 0 {
			t.Fatalf("%s: exit %d:\n%s", c.name, code, out)
		}
		if got := tr.calls(t); !slices.Contains(got, "leak"+c.want) {
			t.Errorf("%s: ran %q, want leak%q", c.name, got, c.want)
		}
	}
}

// The built-in check hands the size cap's variable on to its checks, 0 included, so a library on the shim can set
// the cap its fixed argv has no flag for (finding 3 of 7764792618).
//
// What it costs when this fails: a library on the shim reads no file past the default cap of 10 MB and has no way
// to a push that reads every file.
func TestTheShimsPushHandsTheCapOn(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	tr, head := shimTree(t, standinCfg{show: []string{leak.CapVar}}, releasePin)
	standinCheck(t, tr, time.Minute)
	for _, c := range []struct{ name, env, want string }{
		{"zero", leak.CapVar + "=0", " " + leak.CapVar + "=0 @top"},
		{"three", leak.CapVar + "=3", " " + leak.CapVar + "=3 @top"},
		{"unset", "", " " + leak.CapVar + "= @top"},
	} {
		env := []string{"GRAGAS_NAMES_FILE=list"}
		if c.env != "" {
			env = append(env, c.env)
		}
		if code, out := shimPush(t, tr, head, env...); code != 0 {
			t.Fatalf("%s: exit %d:\n%s", c.name, code, out)
		}
		if got := tr.calls(t); !slices.Contains(got, "leak"+c.want) {
			t.Errorf("%s: ran %q, want leak%q", c.name, got, c.want)
		}
	}
}

// A pushed commit that is not the clean HEAD is checked in a throwaway tree.
//
// What it costs when this fails: a push is checked on files it does not send.
func TestTheShimsPushOfAnotherCommitIsCheckedInItsOwnTree(t *testing.T) {
	tr, pinned := shimTree(t, standinCfg{}, releasePin)
	put(t, tr.top, "a.txt", "three\n")
	gitT(t, tr.top, "commit", "-q", "-am", "three")
	standinCheck(t, tr, time.Minute)
	if code, out := shimPush(t, tr, pinned); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"warm @elsewhere", "leak @elsewhere", "fmt @elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
}

// The first red check ends the push with its own code, and no later one runs; a red warm-up is said and stops
// nothing.
//
// What it costs when this fails: a refused leak is pushed because fmt was green, or a scanner that cannot be warmed
// blocks a push the check itself would answer.
func TestTheFirstRedCheckEndsTheShimsPush(t *testing.T) {
	tr, head := shimTree(t, standinCfg{fail: []string{"leak"}, exit: 7}, releasePin)
	standinCheck(t, tr, time.Minute)
	if code, out := shimPush(t, tr, head); code != 7 {
		t.Errorf("a red leak: exit %d, want 7:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"warm @top", "leak @top"}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
	tr, head = shimTree(t, standinCfg{fail: []string{"warm"}, exit: 7}, releasePin)
	standinCheck(t, tr, time.Minute)
	if code, out := shimPush(t, tr, head); code != 0 || !strings.Contains(out, "the warm-up exited 7") {
		t.Errorf("a red warm-up: exit %d, want 0 and its word:\n%s", code, out)
	}
}

// A pin that is no release is refused before anything runs.
//
// What it costs when this fails: a branch pins an untagged hatch, and its push is checked by that code in silence.
func TestTheShimsPushRefusesAPinThatIsNoRelease(t *testing.T) {
	for name, pin := range map[string]string{
		"a pseudo-version":           strings.Replace(releasePin, "v0.14.0", "v0.11.1-0.20261130163556-3abcedc467a5", 1),
		"a replace":                  releasePin + "\nreplace github.com/birdtable/hatch => ../hatch\n",
		"a library's pseudo-version": releasePin + "require github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // indirect\n",
	} {
		tr, head := shimTree(t, standinCfg{}, pin)
		standinCheck(t, tr, time.Minute)
		code, out := shimPush(t, tr, head)
		if code != exitRefused || !strings.Contains(out, "hatch hook pre-push: refused: tools/hatch.mod") {
			t.Errorf("%s: exit %d, want %d and the refusal:\n%s", name, code, exitRefused, out)
		}
		if got := tr.calls(t); got != nil {
			t.Errorf("%s: ran %q", name, got)
		}
	}
}

// A check that runs past the push's time is ended and the push refused.
//
// What it costs when this fails: a push waits on a check with no end, or passes with part of it unrun.
func TestTheShimsPushIsRefusedPastItsBudget(t *testing.T) {
	tr, head := shimTree(t, standinCfg{hang: []string{"leak"}}, releasePin)
	standinCheck(t, tr, 3*time.Second)
	code, out := shimPush(t, tr, head)
	if code != exitRefused || !strings.Contains(out, "ran past its 3s at hatch standin-task: time ran out, which is not a finding") {
		t.Errorf("exit %d, want %d and the budget's refusal:\n%s", code, exitRefused, out)
	}
	if got, want := tr.calls(t), []string{"warm @top"}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
}

// A check that ended by itself after the push's time is not said to have found nothing.
//
// What it costs when this fails: a person takes a real finding for a slow computer and pushes past it.
func TestACheckThatEndedPastTheBudgetIsNotCalledNoFinding(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	for _, c := range []struct {
		cfg  standinCfg
		want string
	}{
		{standinCfg{fail: []string{"leak"}}, "ran past its 1m0s at hatch standin-task, which had ended with 1: what it said is above"},
		{standinCfg{}, "ran past its 1m0s at hatch standin-task: time ran out, so what came after it is unchecked"},
	} {
		tr, head := shimTree(t, c.cfg, releasePin)
		standinCheck(t, tr, time.Minute)
		was := selfCheck
		selfCheck = func() builtin {
			b := was()
			b.since = func(time.Time) time.Duration { return 2 * time.Minute }
			return b
		}
		code, out := shimPush(t, tr, head)
		selfCheck = was
		if code != exitRefused || !strings.Contains(out, c.want) || strings.Contains(out, "not a finding") {
			t.Errorf("exit %d, want %d and %q:\n%s", code, exitRefused, c.want, out)
		}
	}
}
