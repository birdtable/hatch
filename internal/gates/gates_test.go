package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdtable/go-testkit/taskfile"
	"go.yaml.in/yaml/v3"
)

// The Taskfile calls Go: testkit's lint holds Taskfile.yml to no shell utility, pipe, redirection, shell loop,
// /tmp path or path joined in shell.
//
// What it costs when this fails: a Taskfile step runs in go-task's interpreter, which does not run shell as
// a Unix shell's does on Windows.
func TestTheTaskfileCallsGo(t *testing.T) {
	t.Parallel()
	taskfile.Check(t, "../..")
}

func runGates(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

// fmt lists the files gofmt would change and fails, and passes a folder of formatted files.
//
// What it costs when this fails: an unformatted file passes the commit tier, or a formatted one fails it.
func TestFmtFailsOnAFileGofmtWouldChange(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.go"), []byte("package x\n\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errb := runGates(t, "fmt", dir); code != 0 || out != "" {
		t.Errorf("a formatted folder: exit %d, want 0 and nothing printed\nstdout: %s\nstderr: %s", code, out, errb)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package x\nfunc  G( ) {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := runGates(t, "fmt", dir)
	if code != 1 || !strings.Contains(out, "gofmt would change:") || !strings.Contains(out, "bad.go") || strings.Contains(out, "ok.go") {
		t.Errorf("an unformatted file: exit %d, want 1 naming bad.go alone\nstdout: %s\nstderr: %s", code, out, errb)
	}
}

// A form the usage does not give is exit 2.
//
// What it costs when this fails: a mistyped step in the Taskfile passes as a gate that ran.
func TestAFormOfNoUsageIsExit2(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"nope"}, {"vet", "extra"}, {"api", "x"}, {"now", "x"}, {"budget"}, {"budget", "a", "b", "c", "d"}, {"fmt", "a", "b"}, {"lint-others", "x"}, {"parity", "x"}, {"gitleaks", "x"}} {
		if code, _, errb := runGates(t, args...); code != 2 || !strings.Contains(errb, "usage: gates") {
			t.Errorf("%v: exit %d, want 2 and the usage\nstderr: %s", args, code, errb)
		}
	}
}

// The budget a tier is held to depends on the kind of host: the tier's own row on the kind of host the file names,
// the -session row on a Linux or Windows x86-64 release session that is no hosted runner and where the file has
// one, and none on any other host or on any hosted runner, the file's own kind of host included.
//
// What it costs when this fails: a tier is held to a budget of another kind of host, or to none on a host that has one.
func TestTheBudgetRowFollowsTheKindOfHost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                 string
		kind, host, tier     string
		onRunner, hasSession bool
		want                 string
	}{
		{"the file's own kind of host", "Darwin-arm64", "Darwin-arm64", "pre-commit", false, false, "pre-commit"},
		{"a hosted darwin runner has none", "Darwin-arm64", "Darwin-arm64", "release", true, true, ""},
		{"a hosted darwin pre-commit has none", "Darwin-arm64", "Darwin-arm64", "pre-commit", true, false, ""},
		{"a hosted darwin pre-push has none", "Darwin-arm64", "Darwin-arm64", "pre-push", true, false, ""},
		{"a hosted windows runner has none", "Windows-x86_64", "Darwin-arm64", "release", true, true, ""},
		{"a Linux release session", "Linux-x86_64", "Darwin-arm64", "release", false, true, "release-session"},
		{"a Windows release session", "Windows-x86_64", "Darwin-arm64", "release", false, true, "release-session"},
		{"a hosted runner has none", "Linux-x86_64", "Darwin-arm64", "release", true, true, ""},
		{"no -session row has none", "Linux-x86_64", "Darwin-arm64", "pre-commit", false, false, ""},
		{"an Intel Mac has none", "Darwin-x86_64", "Darwin-arm64", "pre-commit", false, true, ""},
		{"Linux on arm has none", "Linux-arm64", "Darwin-arm64", "release", false, true, ""},
	} {
		if got := budgetID(c.kind, c.host, c.tier, c.onRunner, c.hasSession); got != c.want {
			t.Errorf("%s: row %q, want %q", c.name, got, c.want)
		}
	}
}

// The toolchain's names for a system and a processor make the kind of host budgets.yaml names.
//
// What it costs when this fails: a macOS tier is held to no budget, or a Linux one to macOS's.
func TestTheKindOfHostIsTheSystemAndTheProcessor(t *testing.T) {
	t.Parallel()
	for in, want := range map[[2]string]string{
		{"darwin", "arm64"}: "Darwin-arm64", {"darwin", "amd64"}: "Darwin-x86_64",
		{"linux", "amd64"}: "Linux-x86_64", {"windows", "amd64"}: "Windows-x86_64", {"freebsd", "arm64"}: "freebsd-arm64",
	} {
		if got := kindOf(in[0], in[1]); got != want {
			t.Errorf("kindOf(%s, %s) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// taskCmd is one command of a task: a plain string, or a mapping with a cmd, a timeout and the systems it
// runs on, or the task it calls.
type taskCmd struct {
	Cmd       string   `yaml:"cmd"`
	Task      string   `yaml:"task"`
	Timeout   string   `yaml:"timeout"`
	Platforms []string `yaml:"platforms"`
}

func (c *taskCmd) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&c.Cmd)
	}
	type plain taskCmd
	return n.Decode((*plain)(c))
}

// taskfileTask is the part of a task of Taskfile.yml the rows read.
type taskfileTask struct {
	Deps []string  `yaml:"deps"`
	Cmds []taskCmd `yaml:"cmds"`
}

// The release tier runs verify first and alone, then its other members together, then its budget: go mod
// verify reads the module zips in the module cache, which the other members' go commands download into.
//
// What it costs when this fails: on Windows, which refuses to open a file another process holds, verify is red
// now and then in a release tier with nothing wrong in it.
func TestTheReleaseTierVerifiesBeforeItsOtherMembersStart(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Tasks map[string]taskfileTask `yaml:"tasks"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	release := file.Tasks["release"]
	if !slices.Equal(release.Deps, []string{"verify"}) {
		t.Errorf("task release has deps %v, want verify alone", release.Deps)
	}
	var calls []string
	for _, c := range release.Cmds {
		calls = append(calls, c.Task)
	}
	if want := []string{"release-members", "budget"}; !slices.Equal(calls, want) {
		t.Errorf("task release calls %v, want %v", calls, want)
	}
	want := []string{"fmt", "vet", "lint", "build", "test", "taskfile", "second-consumer", "vuln", "licenses", "changelog", "api"}
	if got := file.Tasks["release-members"].Deps; !slices.Equal(got, want) {
		t.Errorf("task release-members has deps %v, want %v", got, want)
	}
}

// The three members of a tier that are one go command, lint, taskfile and second-consumer, repeat the command
// their Taskfile task holds, with its deadline on each system: the task and the tier are the same step. lint's
// task holds the command once for each system, each with the deadline the member has there.
//
// What it costs when this fails: `task lint` and the lint the push tier runs differ, so a change to one is
// not the other's.
func TestTheMembersOfATierAreTheTaskfilesTasks(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Tasks map[string]taskfileTask `yaml:"tasks"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	// The command and the deadline are read from the member the tier runs, not from the values it was
	// built from, so a member built with another deadline is red here. A task holds one command for every
	// system gates names, or one command for each (`platforms:`), each with the member's deadline on the
	// systems it names: go-task takes no variable in a timeout, so a deadline that differs by
	// system is a command for each.
	named := map[string]bool{}
	for _, s := range systems {
		named[s.os] = true
	}
	for _, name := range []string{"lint", "taskfile", "second-consumer", "charter"} {
		m := members[name]
		if m.goArgs == nil {
			t.Errorf("member %s is not one go command", name)
			continue
		}
		task, ok := file.Tasks[name]
		if !ok || len(task.Cmds) == 0 {
			t.Errorf("task %s: want its command in Taskfile.yml", name)
			continue
		}
		rows := map[string]int{}
		for _, c := range task.Cmds {
			got := strings.ReplaceAll(c.Cmd, "'", "")
			if wantCmd := "go " + strings.Join(m.goArgs, " "); got != wantCmd {
				t.Errorf("task %s holds %q, the tier's member %q", name, got, wantCmd)
			}
			on := c.Platforms
			if len(on) == 0 {
				on = slices.Sorted(maps.Keys(named))
			}
			for _, system := range on {
				rows[system]++
				if !named[system] {
					t.Errorf("task %s holds a command for %s, which is no system of gates", name, system)
					continue
				}
				if d, err := time.ParseDuration(c.Timeout); err != nil || d != m.deadline(system) {
					t.Errorf("task %s has timeout %q on %s, the tier's member %v", name, c.Timeout, system, m.deadline(system))
				}
			}
		}
		for system := range named {
			if rows[system] != 1 {
				t.Errorf("task %s holds %d commands for %s, want one: with none it does not run there, with two it runs twice", name, rows[system], system)
			}
		}
	}
	for tier, names := range tiers {
		for _, name := range names {
			if _, ok := members[name]; !ok {
				t.Errorf("tier %s names %s, which is no member", tier, name)
			}
			if _, ok := file.Tasks[name]; !ok {
				t.Errorf("tier %s names %s, which is no task of Taskfile.yml", tier, name)
			}
		}
		task, ok := file.Tasks[tier]
		if !ok || len(task.Cmds) != 1 || task.Cmds[0].Cmd != "go tool gates tier "+tier {
			t.Errorf("task %s is not the one call `go tool gates tier %s`", tier, tier)
		}
	}
}

// A tier runs its members together, answers 0 only when every one did, and ends the others when one fails.
//
// What it costs when this fails: a failed member leaves a tier green, or a tier waits out the members a red
// one has already made pointless.
func TestATierRunsItsMembersTogetherAndStopsAtAFailure(t *testing.T) {
	t.Parallel()
	pass := step(func(_ context.Context, o, _ io.Writer) int { fmt.Fprintln(o, "ran"); return 0 })
	fail := step(func(context.Context, io.Writer, io.Writer) int { return 1 })
	var cancelled atomic.Bool
	wait := step(func(ctx context.Context, _, _ io.Writer) int {
		select {
		case <-ctx.Done():
			cancelled.Store(true)
			return 1
		case <-time.After(30 * time.Second):
			return 0
		}
	})
	var out, errb bytes.Buffer
	if code := together(context.Background(), []string{"a", "b"}, map[string]member{"a": pass, "b": pass}, &out, &errb); code != 0 || strings.Count(out.String(), "ran") != 2 {
		t.Errorf("two members that pass: exit %d\n%s", code, out.String())
	}
	if code := together(context.Background(), []string{"a", "b"}, map[string]member{"a": pass, "b": fail}, &out, &errb); code != 1 {
		t.Errorf("one member that fails: exit %d, want 1", code)
	}
	if code := together(context.Background(), []string{"a", "w"}, map[string]member{"a": fail, "w": wait}, &out, &errb); code != 1 || !cancelled.Load() {
		t.Errorf("a failure must end the member still waiting: exit %d, cancelled %v", code, cancelled.Load())
	}
	if code := together(context.Background(), []string{"nope"}, map[string]member{}, &out, &errb); code != 2 {
		t.Errorf("a name that is no member: exit %d, want 2", code)
	}
}

// The tiers gates runs are pre-commit alone: the pre-push tier is hatch leak's, and a tier that is none is a usage
// error. No tier runs the tests: a push tests nothing, and public CI runs them on every pull request.
//
// What it costs when this fails: a tier the Taskfile no longer holds still runs by name, or a tier tests on a push
// what public CI is to test.
func TestNoTierRunsTheTestsAndOnlyPreCommitIsLeft(t *testing.T) {
	t.Parallel()
	if code, _, errb := runGates(t, "tier", "no-such-tier"); code != 2 || !strings.Contains(errb, "usage") {
		t.Errorf("a tier that is none: exit %d, want 2 with the usage\n%s", code, errb)
	}
	if code, _, _ := runGates(t, "tier", "pre-push"); code != 2 {
		t.Errorf("the pre-push tier is hatch leak's: exit %d, want 2", code)
	}
	if code, _, _ := runGates(t, "members", "pre-commit"); code != 2 {
		t.Errorf("members is no command: exit %d, want 2", code)
	}
	if got := tiers["pre-commit"]; slicesHas(got, "test") {
		t.Errorf("the pre-commit tier holds %v, which runs no tests", got)
	}
	if len(tiers) != 1 {
		t.Errorf("tiers holds %d tiers, want pre-commit alone", len(tiers))
	}
}

func slicesHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// A member of a tier sees the go variables its caller set, each unchanged: GOMODCACHE, GOCACHE, GOPROXY,
// GOPRIVATE and GOFLAGS, read back by go env, which a member starts as start starts every go step.
//
// What it costs when this fails: a push with a fresh GOMODCACHE builds and tests from the default cache, so
// a "fresh cache" proof through the hook is not fresh.
func TestAMemberSeesTheCallersGoVariablesUnchanged(t *testing.T) {
	dir := t.TempDir()
	set := [][2]string{
		{"GOMODCACHE", filepath.Join(dir, "modcache")},
		{"GOCACHE", filepath.Join(dir, "buildcache")},
		{"GOPROXY", "https://proxy.example.invalid"},
		{"GOPRIVATE", "example.invalid/private"},
		{"GOFLAGS", "-mod=mod"},
	}
	args := []string{"env"}
	for _, v := range set {
		t.Setenv(v[0], v[1])
		args = append(args, v[0])
	}
	var out, errb bytes.Buffer
	code, err := start(context.Background(), "go", "", nil, time.Minute, &out, &errb, args...)
	if err != nil || code != exitOK {
		t.Fatalf("go env as a member: got %d, %v, err %q", code, err, errb.String())
	}
	got := strings.Split(strings.ReplaceAll(out.String(), "\r\n", "\n"), "\n")
	if len(got) < len(set) {
		t.Fatalf("go env as a member printed %q, want %d values", out.String(), len(set))
	}
	for i, v := range set {
		if got[i] != v[1] {
			t.Errorf("%s as a member: got %q, want the caller's %q", v[0], got[i], v[1])
		}
	}
}

// The parity run is green only when each parity test passed and none skipped: both skip without the shared
// folder, so a skip would pass a run that checked nothing.
//
// What it costs when this fails: the embedded patterns drift from the shared check's while checks stays green.
func TestParityIsRedOnASkipOrATestThatDidNotPass(t *testing.T) {
	t.Parallel()
	pass := "--- PASS: " + parity[0] + " (0.01s)\n--- PASS: " + parity[1] + " (0.20s)\nok\n"
	if err := parityJudged(pass); err != nil {
		t.Errorf("both passed: %v, want nil", err)
	}
	for name, out := range map[string]string{
		"a skip":          pass + "--- SKIP: " + parity[0] + " (0.00s)\n",
		"one ran":         "--- PASS: " + parity[1] + " (0.20s)\n",
		"none ran":        "testing: warning: no tests to run\nok\n",
		"a subtest alone": "    --- PASS: " + parity[0] + "/x (0.01s)\n--- PASS: " + parity[1] + " (0.20s)\n",
	} {
		if err := parityJudged(out); err == nil {
			t.Errorf("%s: nil, want red", name)
		}
	}
}
