package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// test.yml calls birdtable/ci's go-lib.yml with this repository's own test target, which runs gates ci, and
// the one required check joins that call with every job of test.yml's own.
//
// What it costs when this fails: go-lib runs go test without the skips and the root row, or a job of
// test.yml's own goes red and verdict stays green.
func TestTheWorkflowRunsTheTestsThroughGoLib(t *testing.T) {
	t.Parallel()
	read := func(name string, into any) {
		t.Helper()
		b, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(b, into); err != nil {
			t.Fatal(err)
		}
	}
	var wf struct {
		Jobs map[string]struct {
			Uses  string         `yaml:"uses"`
			Needs any            `yaml:"needs"`
			With  map[string]any `yaml:"with"`
		} `yaml:"jobs"`
	}
	read("../../.github/workflows/test.yml", &wf)
	ci := wf.Jobs["ci"]
	if !strings.HasPrefix(ci.Uses, "birdtable/ci/.github/workflows/go-lib.yml@") {
		t.Errorf("job ci uses %q, want go-lib.yml", ci.Uses)
	}
	for key, want := range map[string]any{"task": "ci", "select": "off", "draft": "full", "race": "off", "gragas": "blocking", "api": false, "prepare": ".github/ci/prepare.sh"} {
		if got := ci.With[key]; got != want {
			t.Errorf("job ci has %s %v, want %v", key, got, want)
		}
	}
	script, err := os.ReadFile("../../.github/ci/prepare.sh")
	if err != nil || !strings.Contains(string(script), "go mod download -modfile=tools/apidiff.mod") {
		t.Errorf("prepare.sh does not fetch the modules of tools/apidiff.mod before the tests: %v\n%s", err, script)
	}
	needs, ok := wf.Jobs["verdict"].Needs.([]any)
	if !ok || len(needs) != len(wf.Jobs)-1 {
		t.Errorf("verdict needs %v, want each of the other %d jobs", wf.Jobs["verdict"].Needs, len(wf.Jobs)-1)
	}
	var tasks struct {
		Tasks map[string]taskfileTask `yaml:"tasks"`
	}
	read("../../Taskfile.yml", &tasks)
	if c := tasks.Tasks["ci"].Cmds; len(c) != 1 || c[0].Cmd != "go tool gates ci" {
		t.Errorf("task ci holds %v, want the one call `go tool gates ci`", c)
	}
}

// The root row's own events are counted, and no other test's or action's.
//
// What it costs when this fails: a root row that skipped or never ran reads as passed.
func TestPassesCountsTheNamedTestsPassEvents(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "events")
	if err := os.WriteFile(p, []byte("not json\n"+
		`{"Action":"run","Test":"TestX"}`+"\n"+
		`{"Action":"pass","Test":"TestX"}`+"\n"+
		`{"Action":"pass","Test":"TestY"}`+"\n"+
		`{"Action":"pass"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := passes(p, "TestX"); err != nil || n != 1 {
		t.Errorf("passes = %d, %v, want 1", n, err)
	}
}
