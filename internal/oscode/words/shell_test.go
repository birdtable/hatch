package words

import (
	"slices"
	"testing"
)

func TestTMPDIRAloneIsSeenInScriptsTaskfilesAndWorkflows(t *testing.T) {
	t.Parallel()
	const flow = "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"
	for name, tc := range map[string]struct {
		file, src string
		lines     []int
	}{
		"a command's own":            {"a.sh", "TMPDIR=/x go test ./...\n", []int{1}},
		"an export":                  {"a.sh", "set -e\nexport TMPDIR=\"$d\"\n", []int{2}},
		"a script by its first line": {"tool", "#!/bin/sh\nexport TMPDIR=$d\n", []int{2}},
		"all three":                  {"a.sh", "TMPDIR=$d TMP=$d TEMP=$d go test ./...\n", nil},
		"all three exported":         {"a.sh", "export TMPDIR=$d\nexport TMP=$d TEMP=$d\n", nil},
		"a file that is no script":   {"a.txt", "TMPDIR=/x\n", nil},
		"a workflow's env":           {".github/workflows/a.yml", flow + "      - env:\n          TMPDIR: /x\n        run: go test ./...\n", []int{7}},
		"a workflow's block":         {".github/workflows/a.yml", flow + "      - run: |\n          export TMPDIR=$d\n", []int{7}},
		"a workflow with all three":  {".github/workflows/a.yml", flow + "      - env: {TMPDIR: /x, TMP: /x, TEMP: /x}\n        run: go test ./...\n", nil},
		"a task's env":               {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    env:\n      TMPDIR: /x\n    cmds:\n      - go test ./...\n", []int{5}},
		"a task's command":           {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - TMPDIR={{.D}} go test ./...\n", []int{5}},
		"a task in a template":       {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - '{{if .D}}TMPDIR={{.D}} TMP={{.D}} TEMP={{.D}}{{else}}true{{end}} go test'\n", nil},
		"a task's deferred command":  {"Taskfile.yml", "version: '3'\ntasks:\n  a:\n    cmds:\n      - defer: TMPDIR=$d go test ./...\n", []int{5}},
		"an env by alias":            {"Taskfile.yml", "version: '3'\nx: &e\n  TMPDIR: /x\ntasks:\n  a:\n    env: *e\n  b:\n    env: *e\n", []int{3}},
		"a command by alias":         {".github/workflows/a.yml", "x: &r TMPDIR=$d go test\n" + flow + "      - run: *r\n      - run: *r\n", []int{1}},
		"all three merged in":        {".github/workflows/a.yml", "x: &e {TMP: /x, TEMP: /x}\n" + flow + "      - env: {<<: *e, TMPDIR: /x}\n        run: go test ./...\n", nil},
		"TMPDIR merged in":           {".github/workflows/a.yml", "x: &e {TMPDIR: /x}\n" + flow + "      - env: {<<: *e}\n        run: go test ./...\n", []int{1}},
	} {
		hits, _, err := scanTemps(tc.file, []byte(tc.src))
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
