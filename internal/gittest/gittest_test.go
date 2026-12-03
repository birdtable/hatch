package gittest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// Each repository Init makes, bare or not, and each clone Quiet is given, holds both settings in its own config.
//
// What it costs when this fails: a commit in a test starts a detached git that can still hold the run's output,
// and the test fails on a runner at no change of its own.
func TestATestRepositoryHoldsNoAutomaticMaintenance(t *testing.T) {
	top := t.TempDir()
	work, bare, clone := filepath.Join(top, "work"), filepath.Join(top, "bare.git"), filepath.Join(top, "clone")
	Init(t, work, "-b", "main")
	Init(t, bare, "--bare", "-b", "main")
	testgit.Out(t, top, "clone", "-q", work, clone)
	Quiet(t, clone)
	for _, dir := range []string{work, bare, clone} {
		for key, want := range map[string]string{"maintenance.auto": "false", "gc.auto": "0"} {
			res := testgit.Run(t, dir, "config", "--local", "--get", key)
			if res.Code != 0 || strings.TrimSpace(res.Stdout) != want {
				t.Errorf("%s: %s is %q (exit %d), want %q", filepath.Base(dir), key, res.Stdout, res.Code, want)
			}
		}
	}
}

// No file of the module but a _test.go file imports this package.
//
// What it costs when this fails: a command links a helper that skips or fails a test that is not there.
func TestOnlyTestsImportThisPackage(t *testing.T) {
	root := filepath.Join("..", "..")
	read := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		read++
		for _, spec := range f.Imports {
			if name, err := strconv.Unquote(spec.Path.Value); err != nil || name == "github.com/birdtable/hatch/internal/gittest" {
				t.Errorf("%s imports %s", filepath.ToSlash(path), spec.Path.Value)
			}
		}
		return nil
	})
	if err != nil || read == 0 {
		t.Fatalf("read %d files: %v", read, err)
	}
}
