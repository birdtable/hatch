package words

import (
	"testing"

	"github.com/birdtable/hatch/internal/oscode"
)

// A test's function that sets HOME and not USERPROFILE is a hit, and one that sets both is none.
//
// What it costs when this fails: a test reads and writes the home of whoever runs it on Windows.
func TestHomeSetAloneInATestIsAHit(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	const head = "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n"
	for name, c := range map[string]struct {
		file, body string
		want       int
	}{
		"alone":            {"p/a_test.go", `t.Setenv("HOME", "x")`, 1},
		"with its twin":    {"p/a_test.go", "t.Setenv(\"HOME\", \"x\")\nt.Setenv(\"USERPROFILE\", \"x\")", 0},
		"a list's values":  {"p/a_test.go", "for _, k := range []string{\"HOME\", \"TMPDIR\"} {\nt.Setenv(k, \"x\")\n}", 1},
		"a list with both": {"p/a_test.go", "for _, k := range []string{\"HOME\", \"USERPROFILE\"} {\nt.Setenv(k, \"x\")\n}", 0},
		"a map's keys":     {"p/a_test.go", "for k, v := range map[string]string{\"HOME\": \"x\"} {\nt.Setenv(k, v)\n}", 1},
		"not a test file":  {"p/a.go", `t.Setenv("HOME", "x")`, 0},
	} {
		f, perr := parseGo(c.file, []byte(head+c.body+"\n}\n"))
		if perr != nil {
			t.Fatal(name, perr)
		}
		hits, _ := scanGo(all, []goFile{f})
		got := 0
		for _, h := range hits {
			if h.id == "test-home" {
				got++
			}
		}
		if got != c.want {
			t.Errorf("%s: %d hits of test-home, want %d", name, got, c.want)
		}
	}
}

// A go build whose -o names a program with no .exe is a hit.
//
// What it costs when this fails: a task builds a program Windows does not start.
func TestABuildWithNoExeIsAHit(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	const task = "version: '3'\ntasks:\n  a:\n    cmds:\n      - "
	for name, c := range map[string]struct {
		file, src string
		want      int
	}{
		"a bare name":                   {"Taskfile.yml", task + "go build -o bin/a ./cmd/a\n", 1},
		"go test -c":                    {"x.sh", "go test -c -o a.test ./p\n", 1},
		"the task's ending":             {"Taskfile.yml", task + "go build -o bin/a{{exeExt}} ./cmd/a\n", 0},
		"written out":                   {"x.sh", "go build -o a.exe ./p\n", 0},
		"a folder":                      {"x.sh", "go build -o bin/ ./...\n", 0},
		"the null device":               {"x.sh", "go build -o /dev/null ./...\n", 0},
		"a shell variable":              {"x.sh", "out=a$(go env GOEXE)\ngo build -o \"$out\" ./p\n", 0},
		"a command in the name":         {"x.sh", "go build -o a$(go env GOEXE) ./p\n", 0},
		"the next line's -o":            {"x.sh", "go test ./... > out.txt\ngrep -o \"ok\" out.txt\n", 0},
		"the next line's after a build": {"x.sh", "go build ./...\nsort -o out in\n", 0},
		"a later line's -o":             {"x.sh", "go build ./...\necho built\ncurl -o f.txt \"$url\"\n", 0},
		"a shell option":                {"x.sh", "go test ./p\nset -o pipefail\n", 0},
		"a build on the next line":      {"x.sh", "go test ./p\ngo build -o a ./p\n", 1},
		"a build continued":             {"x.sh", "go build -trimpath \\\n  -o a ./p\n", 1},
		"a folded block":                {"Taskfile.yml", task + ">-\n          go build -trimpath\n          -o a ./p\n      - sort -o out in\n", 1},
		"a literal block":               {"Taskfile.yml", task + "|\n          go build ./...\n          sort -o out in\n", 0},
		"quoted separators":             {"x.sh", "go build -ldflags \"-X m.v=a;b\" -o a ./p\n", 1},
		"a substitution before -o":      {"x.sh", "go build -ldflags \"-X m.v=$(git describe || echo dev)\" -o a ./p\n", 1},
		"an -o joined to its name":      {"x.sh", "go build -o=bin/a ./p\n", 1},
		"two dashes and a name":         {"x.sh", "go build --o=bin/a ./p\n", 1},
		"a build named in a text":       {"x.sh", "echo \"run go build\"\necho \"then sort -o out\"\n", 0},
		"a task variable":               {"Taskfile.yml", "version: '3'\nvars:\n  OUT: a{{exeExt}}\ntasks:\n  a:\n    cmds:\n      - go build -o {{.OUT}} ./p\n", 0},
		"a comment":                     {"x.sh", "# go build -o a ./p\n", 0},
		"another command's -o":          {"x.sh", "go build ./... && sort -o out in\n", 0},
		"a file that is neither":        {"a.md", "go build -o a ./p\n", 0},
	} {
		if got := outputHits(all, c.file, []byte(c.src)); len(got) != c.want {
			t.Errorf("%s: hits %v, want %d", name, got, c.want)
		}
	}
}

// The scan of a tree reports a form's hit in a script.
//
// What it costs when this fails: the row is in the table and no run of the check reads a script for it.
func TestTheScanReadsAScriptForABuild(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "x.sh", "#!/bin/sh\ngo build -o a ./p\n")
	commit(t, dir)
	ran(t, dir, oscode.Red, nil, "build-exe")
}
