package leak

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
)

// The variables that turn a copy of this test binary into the go a test puts first on PATH: the file each call is
// written to, the real go, and the PATH the real go runs with.
const (
	goShimLog  = "HATCH_LEAK_TEST_GO_LOG"
	goShimReal = "HATCH_LEAK_TEST_REAL_GO"
	goShimPath = "HATCH_LEAK_TEST_REAL_PATH"
)

func TestMain(m *testing.M) {
	if log := os.Getenv(goShimLog); log != "" {
		os.Exit(goShim(log))
	}
	os.Exit(m.Run())
}

// goShim writes its arguments as one line of log, runs the real go with them and returns its exit code. A call it
// cannot record or run is 125.
func goShim(log string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "go shim:", err)
		return 125
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fail(err)
	}
	_, err = fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}
	if err := os.Setenv("PATH", os.Getenv(goShimPath)); err != nil {
		return fail(err)
	}
	res, err := proc.Run(context.Background(), proc.Cmd{Path: os.Getenv(goShimReal), Args: os.Args[1:], Dir: ".", Env: os.Environ(), Timeout: 20 * time.Minute, MaxOutput: 1 << 26, Drain: proc.DefaultDrain})
	_, _ = os.Stdout.Write(res.Stdout)
	_, _ = os.Stderr.Write(res.Stderr)
	if err != nil && res.Code == 0 {
		return fail(err)
	}
	return res.Code
}

// recordGo puts a go first on PATH that records each call and passes it to the real one, and returns a function that
// reads the calls.
func recordGo(t *testing.T) func() []string {
	t.Helper()
	realGo, err := goPath()
	if err != nil {
		t.Fatalf("go is not on PATH: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	name := "go"
	if strings.EqualFold(filepath.Ext(self), ".exe") {
		name += ".exe"
	}
	shim := t.TempDir()
	if err := os.WriteFile(filepath.Join(shim, name), program, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "go.log")
	path := os.Getenv("PATH")
	t.Setenv(goShimReal, realGo)
	t.Setenv(goShimPath, path)
	t.Setenv(goShimLog, log)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+path)
	return func() []string {
		t.Helper()
		text, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("no go call was recorded: %v", err)
		}
		return strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	}
}

// A push that changes Go files, in packages and in a main package, runs go once: for the pinned gitleaks of the
// secrets step. It builds, vets and lists none of the pushed tree.
//
// What it costs when this fails: a push compiles the pushed code on the machine that pushes, which is CI's work.
func TestAPushOfGoFilesRunsNoGoOnThePushedTree(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks")
	}
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	commit := func(message string, files map[string]string) string {
		for name, text := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", name)
		}
		git(t, dir, "commit", "-q", "-m", message)
		return git(t, dir, "rev-parse", "HEAD")
	}
	pin := map[string]string{"go.mod": "module example.com/root\n\ngo 1.21\n"}
	for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
		text, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		pin[name] = string(text)
	}
	base := commit("base", pin)
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	head := commit("change", map[string]string{
		"p/p.go":           "package p\n\nfunc F() int { return 1 }\n",
		"cmd/tool/main.go": "package main\n\nfunc main() {}\n",
	})
	list := namesFile(t)
	calls := recordGo(t)

	code, out, errb := leak(t, dir, RefsVar+"="+head+":"+base, "NAMES_FILE="+list)
	if code != exitOK || !strings.Contains(out, "secrets ok") {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if got, want := calls(), []string{"tool -n gitleaks"}; !slices.Equal(got, want) {
		t.Errorf("go ran %q, want %q", got, want)
	}
}
