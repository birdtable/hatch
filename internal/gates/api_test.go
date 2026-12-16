package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gittest"
)

// The gate's tests download nothing: CI's setup fetches the modules the gate's tools need (prepare.sh), and a test
// that needs one it does not have is an error, not a fetch.
var offline = []string{"GOPROXY=off", "GOFLAGS=-mod=mod"} //nolint:gochecknoglobals // two settings a test reads

// A gate that needs a module of its tools that is not in the module cache fails and names the module, where it
// would have fetched it: a download inside a test is what ran a Windows part past a failed run with no cause.
//
// What it costs when this fails: a test fetches a module on a runner whose network or file locks fail it now and
// then, and the failure names no cause.
func TestAGateThatNeedsAModuleItDoesNotHaveFailsNamingIt(t *testing.T) {
	t.Parallel()
	var out, errb strings.Builder
	env := append([]string{"GOMODCACHE=" + t.TempDir()}, offline...)
	code := apiIn(context.Background(), filepath.Join("..", ".."), env, &out, &errb)
	if code == 0 || !strings.Contains(out.String()+errb.String(), "golang.org/x/") {
		t.Errorf("exit %d, want a failure naming a golang.org/x module\nstdout: %s\nstderr: %s", code, out.String(), errb.String())
	}
}

// hatch's own api gate is hatch apigate with -before-head: at a head that carries its own tag, a name removed
// since the tag before is still held.
//
// What it costs when this fails: the release tier, run at a tag, reads the tag as its own base, and a public
// name removed with no line that says so passes.
func TestTheAPIGateAtATagHoldsTheBreaksSinceTheTagBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("a row on the real apidiff: the release tier and CI run it")
	}
	t.Parallel()
	dir := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tagged := func(tag string) {
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", tag}, {"tag", tag}} {
			var errb strings.Builder
			args = append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
			if code, err := start(context.Background(), "git", dir, nil, time.Minute, &errb, &errb, args...); err != nil || code != 0 {
				t.Fatalf("git %v: exit %d, %v\n%s", args, code, err, errb.String())
			}
		}
	}
	for _, f := range []string{"apidiff.mod", "apidiff.sum"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "tools", f))
		if err != nil {
			t.Fatal(err)
		}
		write("tools/"+f, string(data))
	}
	write("go.mod", "module example.com/m\n\ngo 1.27.4\n")
	write("p/p.go", "// Package p is two names.\npackage p\n\n// A is one.\nfunc A() {}\n\n// B is the other.\nfunc B() {}\n")
	write("api/systems.txt", "# what differs between the systems\n")
	write("api/marks.txt", "# each name marked other than experimental\n")
	gittest.Init(t, dir, "-b", "main")
	tagged("v0.1.0")
	write("p/p.go", "// Package p is one name.\npackage p\n\n// B is the other.\nfunc B() {}\n")
	tagged("v0.2.0")

	var out, errb strings.Builder
	code := apiIn(context.Background(), dir, offline, &out, &errb)
	if code != exitRed || !strings.Contains(out.String(), "v0.1.0") || !strings.Contains(out.String(), "./p.A: removed") {
		t.Fatalf("exit %d, want %d and the removal of A since v0.1.0\nstdout: %s\nstderr: %s", code, exitRed, out.String(), errb.String())
	}
}
