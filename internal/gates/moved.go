package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/hatch/internal/leak"
)

// The checks test.yml's lint and checks jobs ran as shell steps, here in Go so the Taskfile holds no shell:
// birdtable/ci's go-lib.yml runs them as the extra-checks ci-lint and ci-checks.

// others are the systems lint reads besides Linux: go-lib.yml's static job reads the code as Linux builds it.
var others = []struct{ os, arch string }{ //nolint:gochecknoglobals // a fixed list of systems
	{"darwin", "arm64"}, {"windows", "amd64"},
}

// sharedRepo is the repository whose public-text folder the parity tests read.
const sharedRepo = "https://github.com/birdtable/.github"

// lintOthers runs go vet, then golangci-lint, for each of the other systems with GOOS set, and runs every one
// before it is red, as test.yml's lint job did. golangci-lint is built for the runner first (go tool -n), so
// GOOS is set on the run alone and never on the build of the tool.
func lintOthers(ctx context.Context, stdout, stderr io.Writer) int {
	status := exitOK
	for _, s := range others {
		say(stdout, "gates: go vet, GOOS=%s GOARCH=%s", s.os, s.arch)
		env := []string{"CGO_ENABLED=0", "GOOS=" + s.os, "GOARCH=" + s.arch}
		if code, err := start(ctx, "go", "", env, 10*time.Minute, stdout, stderr, "vet", "./..."); err != nil || code != 0 {
			finish(code, err, stderr)
			status = exitRed
		}
	}
	var built strings.Builder
	code, err := start(ctx, "go", "", nil, 10*time.Minute, &built, stderr, "tool", "-modfile=tools/golangci-lint.mod", "-n", "golangci-lint")
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	lint := strings.TrimSpace(built.String())
	for _, s := range others {
		say(stdout, "gates: golangci-lint, GOOS=%s GOARCH=%s", s.os, s.arch)
		env := []string{"CGO_ENABLED=0", "GOOS=" + s.os, "GOARCH=" + s.arch}
		if code, err := start(ctx, lint, "", env, 15*time.Minute, stdout, stderr, "run", "./..."); err != nil || code != 0 {
			finish(code, err, stderr)
			status = exitRed
		}
	}
	return status
}

// parityRun runs the parity tests with the shared public-text folder, read at the commit leak.PatternsSHA names,
// as test.yml's checks job did: red when either test skipped or did not pass. Both skip without the folder,
// which is why a skip is red here.
func parityRun(ctx context.Context, stdout, stderr io.Writer) int {
	dir, code, err := sharedFolder(ctx, stdout, stderr)
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder; the result is already decided
	var out bytes.Buffer
	env := []string{"HATCH_PUBLIC_TEXT_DIR=" + filepath.Join(dir, "public-text")}
	code, err = start(ctx, "go", "", env, 10*time.Minute, io.MultiWriter(stdout, &out), stderr,
		"test", "-count=1", "-v", "-run", "^("+strings.Join(parity, "|")+")$", "./internal/leak")
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	if err := parityJudged(out.String()); err != nil {
		say(stderr, "gates: parity: %v", err)
		return exitRed
	}
	return exitOK
}

// sharedFolder checks out birdtable/.github at the commit leak.PatternsSHA names into a new temporary folder and
// returns it, which the caller removes. A non-zero code or an error means the folder was not made, and it is removed.
func sharedFolder(ctx context.Context, stdout, stderr io.Writer) (string, int, error) {
	dir, err := os.MkdirTemp("", "hatch-parity-")
	if err != nil {
		return "", exitRed, fmt.Errorf("the shared public-text folder: %w", err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		// The patterns file is compared byte for byte: no line-ending conversion on checkout, as on Windows's git.
		{"config", "core.autocrlf", "false"},
		{"config", "core.eol", "lf"},
		{"fetch", "-q", "--depth", "1", sharedRepo, leak.PatternsSHA},
		{"checkout", "-q", "FETCH_HEAD"},
	} {
		if code, err := start(ctx, "git", dir, nil, 5*time.Minute, stdout, stderr, args...); err != nil || code != 0 {
			say(stderr, "gates: parity: git %s, for %s at %s", args[0], sharedRepo, leak.PatternsSHA)
			if rmErr := os.RemoveAll(dir); rmErr != nil {
				say(stderr, "gates: parity: %v", rmErr)
			}
			return "", max(code, exitRed), err
		}
	}
	return dir, exitOK, nil
}

// parityJudged is nil when go test -v's output shows each parity test passed and none skipped.
func parityJudged(out string) error {
	if strings.Contains(out, "--- SKIP") {
		return errors.New("a parity test skipped")
	}
	for _, name := range parity {
		if !strings.Contains(out, "--- PASS: "+name+" (") {
			return fmt.Errorf("%s did not run and pass", name)
		}
	}
	return nil
}
