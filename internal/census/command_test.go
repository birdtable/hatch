package census

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestArgumentsTheCommandDoesNotTakeExitTwo: a flag it does not know and an argument after the flags
// each exit 2, say why on stderr and print nothing on stdout, before any go command runs.
func TestArgumentsTheCommandDoesNotTakeExitTwo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
		say  string
	}{
		{"a flag it does not know", []string{"-dir", "."}, "flag provided but not defined: -dir"},
		{"an argument after the flags", []string{"-C", ".", "std"}, `census: takes no arguments but -C, and was given ["std"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out, errOut bytes.Buffer
			if code := Run(context.Background(), tc.args, &out, &errOut); code != 2 {
				t.Fatalf("Run(%q) exits %d, want 2; stderr:\n%s", tc.args, code, errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.say) {
				t.Errorf("Run(%q) says on stderr:\n%s\nwant a line holding %q", tc.args, errOut.String(), tc.say)
			}
			if out.Len() != 0 {
				t.Errorf("Run(%q) prints on stdout:\n%s\nwant nothing", tc.args, out.String())
			}
		})
	}
}

// TestAGoCommandThatFailsExitsOneAndSaysWhich: -C naming a folder that is not there fails the first go
// command, go env; the command exits 1, names that go command on stderr and prints nothing on stdout.
func TestAGoCommandThatFailsExitsOneAndSaysWhich(t *testing.T) {
	t.Parallel()
	gone := filepath.Join(t.TempDir(), "not-there")
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), []string{"-C", gone}, &out, &errOut); code != 1 {
		t.Fatalf("run with -C %s exits %d, want 1; stderr:\n%s", gone, code, errOut.String())
	}
	if want := "census: go env GOROOT GOVERSION: "; !strings.HasPrefix(errOut.String(), want) {
		t.Errorf("stderr is:\n%s\nwant it to start %q", errOut.String(), want)
	}
	if out.Len() != 0 {
		t.Errorf("stdout is:\n%s\nwant nothing", out.String())
	}
}

// floor are names of std that differ by system on any toolchain the module builds with: the census of
// the go on PATH that lacks one has stopped reading what it reads.
var floor = []string{ //nolint:gochecknoglobals // the row's fixed list of names
	"os.PathSeparator",
	"os.PathListSeparator",
	"os.Getuid",
	"os.Getwd",
	"os.TempDir",
	"path/filepath.Separator",
	"path/filepath.VolumeName",
	"path/filepath.IsAbs",
	"runtime.GOOS",
}

// TestTheCensusOfTheGoOnPathHoldsTheFloor: run on the real toolchain, from a folder with no go.mod,
// the command exits 0; stdout is the census, each line of four tab-split fields with a name and a
// reason, the floor's names among them; stderr is the one line of the toolchain and its counts, with
// as many identifiers differing as stdout has lines.
func TestTheCensusOfTheGoOnPathHoldsTheFloor(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), []string{"-C", t.TempDir()}, &out, &errOut); code != 0 {
		t.Fatalf("run exits %d, want 0; stderr:\n%s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	names := map[string]bool{}
	for i, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || fields[0] == "" || fields[1] == "" {
			t.Fatalf("stdout line %d is %q: want four tab-split fields, a name and a reason first", i+1, line)
		}
		names[fields[0]] = true
	}
	for _, name := range floor {
		if !names[name] {
			t.Errorf("the census of %d lines lacks %s", len(lines), name)
		}
	}
	report := regexp.MustCompile(`^go\S+: (\d+) packages and (\d+) identifiers read for (\d+) ports; (\d+) differ by system\n$`)
	m := report.FindStringSubmatch(errOut.String())
	if m == nil {
		t.Fatalf("stderr is %q, want one line of the form %s", errOut.String(), report)
	}
	if m[1] == "0" || m[2] == "0" || m[3] == "0" {
		t.Errorf("stderr is %q: want packages, identifiers and ports each more than none", errOut.String())
	}
	if want := strconv.Itoa(len(lines)); m[4] != want {
		t.Errorf("stderr says %s differ, and stdout has %s lines", m[4], want)
	}
}

// TestEveryGoCommandRunsTheGoOnPathWithNoWorkspaceAndCgoOff: under a caller whose environment names
// another toolchain, a go.work and cgo on, each go command the census runs, from a folder holding that
// go.work, still runs the go on PATH, with no workspace and cgo off. Without GOTOOLCHAIN=local the go
// on PATH would switch to go1.999, which no proxy serves, and go env would fail.
func TestEveryGoCommandRunsTheGoOnPathWithNoWorkspaceAndCgoOff(t *testing.T) {
	// serial: it sets the process's environment.
	dir := t.TempDir()
	work := filepath.Join(dir, "go.work")
	if err := os.WriteFile(work, []byte("go 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTOOLCHAIN", "go1.999")
	t.Setenv("GOWORK", work)
	t.Setenv("CGO_ENABLED", "1")
	out, err := mustGo(t, dir)(context.Background(), nil, "env", "GOTOOLCHAIN", "GOWORK", "CGO_ENABLED")
	if err != nil {
		t.Fatalf("go env under GOTOOLCHAIN=go1.999, GOWORK=%s and CGO_ENABLED=1: %v", work, err)
	}
	if got, want := string(out), "local\noff\n0\n"; got != want {
		t.Errorf("go env GOTOOLCHAIN GOWORK CGO_ENABLED gives %q, want %q", got, want)
	}
}

// TestListEnvKeepsTheCallersGoEnvFileOut: under a caller whose go env file holds
// GOFLAGS=-tags=purego, as go env -w writes it, and whose environment's GOFLAGS is empty, a go list
// the census runs in ListEnv, for linux/amd64 from any host, builds with no tag of that file.
// The same go list without ListEnv builds with purego, so the file is read, and an empty GOFLAGS
// alone does not keep it out.
func TestListEnvKeepsTheCallersGoEnvFileOut(t *testing.T) {
	// serial: it sets the process's environment.
	dir := t.TempDir()
	file := filepath.Join(dir, "env")
	if err := os.WriteFile(file, []byte("GOFLAGS=-tags=purego\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", file)
	t.Setenv("GOFLAGS", "")
	tags := []string{"list", "-f", "{{context.BuildTags}}", "unsafe"}
	out, err := mustGo(t, dir)(context.Background(), nil, tags...)
	if err != nil {
		t.Fatalf("go list under GOENV=%s: %v", file, err)
	}
	if got, want := string(out), "[purego]\n"; got != want {
		t.Fatalf("go list's tags without ListEnv are %q, want %q: the go env file was not read", got, want)
	}
	env := ListEnv(Port{GOOS: "linux", GOARCH: "amd64"})
	out, err = mustGo(t, dir)(context.Background(), env, tags...)
	if err != nil {
		t.Fatalf("go list in ListEnv under GOENV=%s: %v", file, err)
	}
	if got, want := string(out), "[]\n"; got != want {
		t.Errorf("go list's tags in ListEnv are %q, want %q: the go env file's GOFLAGS reached it", got, want)
	}
}

// mustGo is the go on PATH run in dir, as Run runs it; a PATH with no go fails the test.
func mustGo(t *testing.T, dir string) Go {
	t.Helper()
	g, err := inDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestAGoCommandThatExitsNonzeroExitsOneAndSaysWhatGoWrote: in a folder whose go.mod asks for a go no
// toolchain here is, go env still answers but go list exits 1; the command exits 1 with nothing on
// stdout, and its stderr names that go command, its exit status and the line go wrote.
func TestAGoCommandThatExitsNonzeroExitsOneAndSaysWhatGoWrote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\ngo 9.99.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), []string{"-C", dir}, &out, &errOut); code != 1 {
		t.Fatalf("Run exits %d, want 1; stderr:\n%s", code, errOut.String())
	}
	for _, want := range []string{"census: go list ", "exit status 1", "go.mod requires go >= 9.99.99"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr is:\n%s\nwant it to hold %q", errOut.String(), want)
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout is:\n%s\nwant nothing", out.String())
	}
}
