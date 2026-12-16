package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// secretsFolder holds the rows that build the pinned gitleaks and run it, which are the slowest of the unit job on
// a slow system. They run in a job of their own, `gates gitleaks`, and the ci task leaves them out: each runs once.
const secretsFolder = "internal/secrets"

// realTests are the top-level tests of the folder's test files that name a realGitleaks helper, found by reading the
// files, so a new row on the real gitleaks moves with the rest and a rename of the helper cannot empty the list
// unseen: no name found is an error. Build constraints are not read, so a name of a file for one system is listed
// on every system, where -skip and -run take it as a name no test has.
func realTests(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	var names []string
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && strings.HasPrefix(id.Name, "realGitleaks") {
					names = append(names, fn.Name.Name)
					return false
				}
				return true
			})
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("%s has no test that names realGitleaks: the helper was renamed or moved", dir)
	}
	return names, nil
}

// gitleaksRun runs the rows on the real gitleaks, the ones the ci task leaves out, and is red unless each passed and
// none skipped. test-counts does not read an extra check, so the run is judged here.
func gitleaksRun(ctx context.Context, stdout, stderr io.Writer) int {
	names, err := realTests(secretsFolder)
	if err != nil {
		say(stderr, "gates: gitleaks: %v", err)
		return exitRed
	}
	pkg := "./" + secretsFolder
	pattern := "^(" + strings.Join(names, "|") + ")$"
	var listed strings.Builder
	code, err := start(ctx, "go", "", nil, 10*time.Minute, &listed, stderr, "test", "-list", pattern, pkg)
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	var here []string
	for line := range strings.Lines(listed.String()) {
		if name := strings.TrimSpace(line); slices.Contains(names, name) {
			here = append(here, name)
		}
	}
	timeout := os.Getenv("CI_TEST_TIMEOUT") //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if timeout == "" {
		timeout = "10m"
	}
	args := []string{"test", "-v", "-shuffle=on", "-count=1", "-timeout=" + timeout, "-run", pattern}
	var env []string
	if os.Getenv("RUNNER_OS") == "Linux" { //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
		args = append(args, "-race")
		env = []string{"CGO_ENABLED=1"}
	}
	var out strings.Builder
	code, err = start(ctx, "go", "", env, time.Hour, io.MultiWriter(stdout, &out), stderr, append(args, pkg)...)
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	if err := gitleaksJudged(out.String(), here); err != nil {
		say(stderr, "gates: gitleaks: %v", err)
		return exitRed
	}
	say(stdout, "gitleaks: %d rows passed", len(here))
	return exitOK
}

// gitleaksJudged is nil when go test -v's output shows each of the named rows passed and none skipped.
func gitleaksJudged(out string, names []string) error {
	if len(names) == 0 {
		return errors.New("no row on the real gitleaks was listed")
	}
	if strings.Contains(out, "--- SKIP") {
		return errors.New("a row skipped")
	}
	for _, name := range names {
		if !strings.Contains(out, "--- PASS: "+name+" (") {
			return fmt.Errorf("%s did not run and pass", name)
		}
	}
	return nil
}
