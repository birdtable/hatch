package words

import (
	"slices"
	"strings"
	"testing"
)

func TestTMPDIRAloneIsSeenInScriptsTaskfilesAndWorkflows(t *testing.T) {
	t.Parallel()
	const flow = "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"
	for name, tc := range map[string]struct {
		file, src string
		lines     []int
	}{
		"a command's own":                         {"a.sh", "TMPDIR=/x go test ./...\n", []int{1}},
		"an export":                               {"a.sh", "set -e\nexport TMPDIR=\"$d\"\n", []int{2}},
		"a script by its first line":              {"tool", "#!/bin/sh\nexport TMPDIR=$d\n", []int{2}},
		"all three":                               {"a.sh", "TMPDIR=$d TMP=$d TEMP=$d go test ./...\n", nil},
		"all three exported":                      {"a.sh", "export TMPDIR=$d\nexport TMP=$d TEMP=$d\n", nil},
		"a file that is no script":                {"a.txt", "TMPDIR=/x\n", nil},
		"a workflow's env":                        {".github/workflows/a.yml", flow + "      - env:\n          TMPDIR: /x\n        run: go test ./...\n", []int{7}},
		"a workflow's block":                      {".github/workflows/a.yml", flow + "      - run: |\n          export TMPDIR=$d\n", []int{7}},
		"a workflow with all three":               {".github/workflows/a.yml", flow + "      - env: {TMPDIR: /x, TMP: /x, TEMP: /x}\n        run: go test ./...\n", nil},
		"a task's env":                            {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    env:\n      TMPDIR: /x\n    cmds:\n      - go test ./...\n", []int{5}},
		"a task's command":                        {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - TMPDIR={{.D}} go test ./...\n", []int{5}},
		"a task in a template":                    {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - '{{if .D}}TMPDIR={{.D}} TMP={{.D}} TEMP={{.D}}{{else}}true{{end}} go test'\n", nil},
		"a task's deferred command":               {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - defer: TMPDIR=$d go test ./...\n", []int{5}},
		"an env by alias":                         {"Taskfile.yml", "version: '3'\nx: &e\n  TMPDIR: /x\ntasks:\n  a:\n    env: *e\n  b:\n    env: *e\n", []int{3}},
		"a command by alias":                      {".github/workflows/a.yml", "x: &r TMPDIR=$d go test\n" + flow + "      - run: *r\n      - run: *r\n", []int{1}},
		"a script by alias, judged at each place": {".github/workflows/a.yml", "x: &r |\n  TMP=b TMPDIR=a go test\n  TMPDIR=a go test\n" + flow + "      - env: {TEMP: /x}\n        run: *r\n      - run: *r\n", []int{2, 3}},
		"all three merged in":                     {".github/workflows/a.yml", "x: &e {TMP: /x, TEMP: /x}\n" + flow + "      - env: {<<: *e, TMPDIR: /x}\n        run: go test ./...\n", nil},
		"TMPDIR merged in":                        {".github/workflows/a.yml", "x: &e {TMPDIR: /x}\n" + flow + "      - env: {<<: *e}\n        run: go test ./...\n", []int{1}},
	} {
		hits, _, err := scanTemps(tc.file, []byte(tc.src), "go")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var lines []int
		for _, h := range hits {
			lines = append(lines, h.line)
		}
		if !slices.Equal(lines, tc.lines) {
			t.Errorf("%s: hits on lines %v, want %v", name, lines, tc.lines)
		}
	}
}

func TestABlockOfAnotherShellIsSaidNotRead(t *testing.T) {
	t.Parallel()
	const src = "on: push\njobs:\n  a:\n    runs-on: windows-latest\n    steps:\n      - run: $env:TMPDIR = 'x'\n"
	hits, notes, err := scanTemps(".github/workflows/a.yml", []byte(src))
	if err != nil || len(hits) != 0 || len(notes) != 1 {
		t.Fatalf("hits %v, notes %q, err %v; want one note", hits, notes, err)
	}
}

// A mapping that merges itself twice over is read to the bound, and the file is not passed.
func TestAMappingThatMergesItselfTwiceIsNotRead(t *testing.T) {
	t.Parallel()
	_, _, err := scanTemps(".github/workflows/a.yml", []byte("on: push\nx: &a\n  <<: [*a, *a]\nenv: *a\njobs: {}\n"))
	if err == nil || !strings.Contains(err.Error(), "more is merged") {
		t.Errorf("err %v, want the file said not read", err)
	}
}

// A mapping that merges itself once is read to the depth, and that is said.
func TestAMappingThatMergesItselfIsNamed(t *testing.T) {
	t.Parallel()
	_, notes, err := scanTemps(".github/workflows/a.yml", []byte("on: push\nx: &a\n  <<: *a\nenv: *a\njobs: {}\n"))
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "what is merged here is not read") {
		t.Errorf("notes %q, err %v, want the merge named", notes, err)
	}
}
