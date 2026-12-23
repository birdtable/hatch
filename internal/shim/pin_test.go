package shim

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
)

// The shim runs a pin and sum that are origin/main's, and a different one only as an upgrade of the pinned hatch that
// the public checksum database vouches for: an older hatch, a version that is no plain release, a replace, a prerelease,
// a sum line altered for a newer version (with GONOSUMDB set or not), a sum or pin that is no upgrade, a push with
// no origin/main and a main that holds no pin are refused before go runs, HATCH_ALLOW_HOOKS=1 passes only those that are no verified upgrade (a replace, a pseudo-version and a prerelease stay refused), and
// a newer release whose sum lines are the database's passes.
//
// It needs the network and proxy.golang.org: it plants real hatch releases and asks the public database, which the shim
// itself does, so no local proxy can stand in. With no network it fails, by this name, and does not skip.
//
// What it costs when this fails: a branch pins an older hatch that lacks a check, or a hatch the database never
// vouched for, and the push is judged by it.
func TestTheShimRunsAPinThatIsMainsOrAnUpgradeTheCheckSumDatabaseVouchesFor(t *testing.T) {
	t.Parallel()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("sh is not on PATH: %v", err)
	}
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go is not on PATH: %v", err)
	}
	mod := func(v string) string {
		return "module x\n\ngo 1.24\n\ntool github.com/birdtable/hatch/cmd/hatch\n\nrequire github.com/birdtable/hatch " + v + "\n"
	}
	const (
		old, upper = "v0.19.3", "v0.19.4"
	)
	run := func(dir, name string, extra []string, args ...string) (int, string) {
		t.Helper()
		env := gitenv.Repo(os.Environ(), append([]string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid",
			"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local"}, extra...)...)
		res, err := proc.Run(t.Context(), proc.Cmd{Path: name, Args: args, Dir: dir, Env: env, Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
		if err != nil {
			t.Fatalf("%s %v did not run: %v", name, args, err)
		}
		return res.Code, string(res.Stdout) + string(res.Stderr)
	}
	// sums are the two lines of tools/hatch.sum that the public database gives a hatch release.
	sums := func(v string) string {
		t.Helper()
		res, err := proc.Run(t.Context(), proc.Cmd{Path: goPath, Args: []string{"mod", "download", "-json", "github.com/birdtable/hatch@" + v}, Dir: t.TempDir(),
			Env:     append(os.Environ(), "GOENV=off", "GOFLAGS=", "GOSUMDB=sum.golang.org", "GOPROXY=https://proxy.golang.org", "GOWORK=off", "GONOSUMDB=", "GOPRIVATE="),
			Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
		if err != nil || res.Code != 0 {
			t.Fatalf("go mod download %s: %v (exit %d): %s", v, err, res.Code, res.Stderr)
		}
		var got struct{ Sum, GoModSum string }
		if err := json.Unmarshal(res.Stdout, &got); err != nil {
			t.Fatal(err)
		}
		return "github.com/birdtable/hatch " + v + " " + got.Sum + "\ngithub.com/birdtable/hatch " + v + "/go.mod " + got.GoModSum + "\n"
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// setup is a clone whose origin/main holds the pin and the sum, and whose work tree holds the given ones.
	setup := func(mainPin, mainSum, pin, sum string, withMain bool) string {
		t.Helper()
		dir := t.TempDir()
		gittest.Init(t, dir, "-b", "main")
		if err := os.MkdirAll(filepath.Join(dir, "tools"), 0o755); err != nil {
			t.Fatal(err)
		}
		if mainPin != "" {
			write(dir, PinPath, mainPin)
			write(dir, SumPath, mainSum)
		}
		if code, out := run(dir, gitPath, nil, "add", "-A"); code != 0 {
			t.Fatalf("git add: %s", out)
		}
		if code, out := run(dir, gitPath, nil, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "main"); code != 0 {
			t.Fatalf("git commit: %s", out)
		}
		if withMain {
			if code, out := run(dir, gitPath, nil, "update-ref", "refs/remotes/origin/main", "HEAD"); code != 0 {
				t.Fatalf("git update-ref: %s", out)
			}
		}
		write(dir, "go.mod", "module x\n")
		write(dir, PinPath, pin)
		write(dir, SumPath, sum)
		write(dir, "pre-push", Text)
		return dir
	}
	shim := func(dir string, extra ...string) (int, string) {
		return run(dir, shPath, extra, "pre-push", "origin", "https://example.invalid/r.git")
	}
	const refusal = "pre-push: refused: "
	good := sums(upper)
	// asked is the line hatch's own go.mod brings into a pin at the release next, and askedSums its sum lines.
	const (
		prev, next = "v0.25.3", "v0.26.0"
		asked      = "require github.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6 // indirect\n"
		askedSums  = "github.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6 h1:jL3a8soXdzuTCcRnKhOmtcsVOObdDTFf4O2B403HPRU=\n" +
			"github.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6/go.mod h1:OmDBASR4679mdNQnz2pUhc2G8CO2JrUAVFDRBDP/hJE=\n"
	)
	nextSums := sums(next) + askedSums
	// other is perfstat at a pseudo-version hatch does not ask for, unasked a module hatch does not ask for at all.
	const (
		other   = "require github.com/power-devops/perfstat v0.0.0-20260101000000-abcdefabcdef // indirect\n"
		unasked = "require example.com/unasked v0.0.0-20260101000000-abcdefabcdef\n"
	)
	// block is a one-line require written as a block, and crlf the same lines with a CR at each one's end.
	block := func(line string) string { return "require (\n\t" + strings.TrimPrefix(line, "require ") + ")\n" }
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	bad := strings.Replace(good, "h1:", "h1:A", 1)

	// granted are the pins that HATCH_ALLOW_HOOKS=1 passes: a change that is no verified newer release. A replace, a
	// pseudo-version and a prerelease stay refused under it.
	granted := map[string]bool{
		"a pin older than main's": true, "a sum changed from main's": true, "a sum altered for a newer version": true,
		"the same, with GONOSUMDB set": true, "the same, with GOFLAGS=-insecure": true,
		"an exclude above an older require": true, "a toolchain line": true, "hatch required twice": true,
		"a first push, with no origin/main": true, "a main that holds no pin": true,
		"main's pin but for a CR in a line": true, "main's sum but for a CR in a line": true, "hatch required twice, one with a CR": true,
	}
	type row = struct {
		mainPin, mainSum, pin, sum string
		withMain                   bool
		extra                      string
		want                       string
	}
	refused := map[string]row{
		"a pin older than main's":             {mod(upper), "a\n", mod(old), "a\n", true, "", "not newer than origin/main's"},
		"a sum changed from main's":           {mod(upper), "a\n", mod(upper), "b\n", true, "", "not newer than origin/main's"},
		"a pseudo-version":                    {mod(old), "a\n", mod("v0.19.4-0.20261201000000-abcdefabcdef"), "a\n", true, "", "release"},
		"a prerelease":                        {mod(old), "a\n", mod("v0.19.4-rc1"), "a\n", true, "", "release"},
		"a replace":                           {mod(old), "a\n", mod(upper) + "replace github.com/birdtable/hatch => ../h\n", "a\n", true, "", "replace"},
		"a sum altered for a newer version":   {mod(old), "a\n", mod(upper), bad, true, "", "checksum the public database gives"},
		"the same, with GONOSUMDB set":        {mod(old), "a\n", mod(upper), bad, true, "GONOSUMDB=*", "checksum the public database gives"},
		"the same, with GOFLAGS=-insecure":    {mod(old), "a\n", mod(upper), bad, true, "GOFLAGS=-insecure", "checksum the public database gives"},
		"an exclude above an older require":   {mod(upper), "a\n", "exclude github.com/birdtable/hatch v0.19.5\n" + mod(old), "a\n", true, "", "directive"},
		"a toolchain line":                    {mod(old), "a\n", mod(upper) + "toolchain go1.99.0\n", "a\n", true, "", "directive"},
		"hatch required twice":                {mod(old), "a\n", mod(upper) + "require github.com/birdtable/hatch " + old + "\n", "a\n", true, "", "more than once"},
		"a first push, with no origin/main":   {mod(upper), "a\n", mod(upper), "a\n", false, "", "origin/main"},
		"a main that holds no pin":            {"", "", mod(upper), "a\n", true, "", "origin/main"},
		"main's pin but for a CR in a line":   {mod(upper), "a\n", strings.Replace(mod(upper), "require ", "require\r", 1), "a\n", true, "", "not newer than origin/main's"},
		"main's sum but for a CR in a line":   {mod(upper), "ab\n", mod(upper), "a\rb\n", true, "", "not newer than origin/main's"},
		"hatch required twice, one with a CR": {mod(old), "a\n", mod(upper) + "require github.com/birdtable/hatch\r" + old + "\n", "a\n", true, "", "more than once"},
	}
	// Each of these is a newer release with the database's sums, beside one line whose version has a suffix and is not
	// what that release asks for. They are no verified upgrade, so the person's grant passes them.
	for name, line := range map[string]string{
		"perfstat at another pseudo-version":       other,
		"the same, with a CR at the line's end":    crlf(other),
		"the same, in a block with CRs":            crlf(block(other)),
		"a module hatch does not ask for":          unasked,
		"that one, with a CR at the line's end":    crlf(unasked),
		"that one, in a block with CRs":            crlf(block(unasked)),
		"a CR between the path and the version":    strings.Replace(unasked, " v0", "\rv0", 1),
		"the version asked for, of another module": strings.Replace(asked, "github.com/power-devops/", "example.com/", 1),
		"a third party's pre-release":              "require example.com/unasked v1.0.0-rc.1\n",
		"a third party's build suffix":             "require example.com/unasked v2.0.0+incompatible\n",
		"one asked for beside one that is not":     asked + unasked,
	} {
		refused[name] = row{mod(prev) + asked, "a\n", mod(next) + line, nextSums, true, "", "does not require of that module"}
		granted[name] = true
	}
	if cache := backslashCache(t); cache != "" {
		const name = "a go.mod that cannot be read"
		refused[name] = row{mod(prev) + asked, "a\n", mod(next) + asked, nextSums, true, "GOMODCACHE=" + cache, "cannot be read where go says it is"}
		granted[name] = true
	}
	for name, c := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, out := shim(setup(c.mainPin, c.mainSum, c.pin, c.sum, c.withMain), c.extra)
			if code != 2 || !strings.Contains(out, refusal) || !strings.Contains(out, c.want) {
				t.Errorf("the shim did not refuse before go ran, naming %q (exit %d):\n%s", c.want, code, out)
			}
			code, out = shim(setup(c.mainPin, c.mainSum, c.pin, c.sum, c.withMain), "HATCH_ALLOW_HOOKS=1", c.extra)
			if granted[name] {
				if strings.Contains(out, refusal) {
					t.Errorf("HATCH_ALLOW_HOOKS=1 did not pass a pin that is no verified upgrade (exit %d):\n%s", code, out)
				}
			} else if code != 2 || !strings.Contains(out, refusal) {
				t.Errorf("HATCH_ALLOW_HOOKS=1 passed a pin that is unsafe in itself (exit %d):\n%s", code, out)
			}
		})
	}
	for name, dir := range map[string]func() string{
		"the pin and sum main holds": func() string { return setup(mod(upper), "a\n", mod(upper), "a\n", true) },
		"a CRLF checkout of main's LF files": func() string {
			return setup(mod(upper), "a\n", strings.ReplaceAll(mod(upper), "\n", "\r\n"), "a\r\n", true)
		},
		"an LF checkout of main's CRLF files": func() string {
			return setup(strings.ReplaceAll(mod(upper), "\n", "\r\n"), "a\r\n", mod(upper), "a\n", true)
		},
		"a newer release whose sums are the database": func() string { return setup(mod(old), "a\n", mod(upper), good, true) },
		"a move to the next release with the line hatch asks for": func() string {
			return setup(mod(prev)+asked, "a\n", mod(next)+asked, nextSums, true)
		},
		"the same, where that line differs from main's": func() string {
			return setup(mod(prev)+other, "a\n", mod(next)+asked, nextSums, true)
		},
		"the same in a block, with CRs": func() string {
			return setup(mod(prev)+asked, "a\n", crlf(mod(next)+block(asked)), crlf(nextSums), true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if code, out := shim(dir()); strings.Contains(out, refusal) {
				t.Errorf("the shim refused (exit %d):\n%s", code, out)
			}
		})
	}
}

// backslashCache is a module cache in a folder with a backslash in its name, for the row of a go.mod that cannot be
// read: go writes the path of the release's go.mod with that backslash doubled, the shim reads a doubled one as a
// Windows separator, and no file is where it then looks. Where a backslash parts folders, as on Windows, that reading
// is right: the one Mkdir finds no parent, and the answer is "" for no row.
func backslashCache(t *testing.T) string {
	t.Helper()
	cache := filepath.Join(t.TempDir(), `mod\cache`)
	if err := os.Mkdir(cache, 0o700); errors.Is(err, fs.ErrNotExist) {
		return ""
	} else if err != nil {
		t.Fatal(err)
	}
	// go leaves a module cache read-only; this runs before TempDir's removal, which would fail on it.
	t.Cleanup(func() {
		_ = filepath.WalkDir(cache, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
	return cache
}
