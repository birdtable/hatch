// Package tools fetches and checks the release programs a project pins by sha256: the tools that
// are not Go, so go.mod's tool directive or a tools/*.mod cannot pin them.
//
// Built on: the standard library's https client (its transport, and the proxy it reads from the
// environment), archive/tar, archive/zip and go.yaml.in/yaml/v3; go-files' write, which places a
// program whole by an atomic replace, and confine, which reads one without following a link and
// asks whether it runs; and go-proc's proc.FileName, which names a program's file on each system.
// Adds: the pin read from the caller's file, the archive held to its sha256 before it is opened,
// the one entry of the pinned name taken from it and held to its own sha256 before it is placed (or,
// for a raw pin, the download held to the program's sha256 and placed as it is), and a check, with no network, that the placed program is the pinned one and runs.
// Configured by: the caller. The pins file, the bin folder, the system and the tools are its
// flags and arguments; hatch pins no tool of its own.
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-files/write"
	"github.com/birdtable/go-proc/proc"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
)

const usage = `usage: hatch tools <fetch|check> --platform <goos>/<goarch> [-C <dir>] [--pins <file>] [--bin <dir>] <id>...

hatch tools fetch places each tool's pinned program in --bin; hatch tools check reads the network for
nothing, and is green only when each tool's program in --bin is the pinned one and runs.

--platform  the system whose pins are read, as goos/goarch (darwin/arm64, linux/amd64, windows/amd64);
            required, as the caller's Taskfile names it ({{OS}}/{{ARCH}})
-C          the folder --pins and --bin are read from when they are relative (default .)
--pins      the file that pins the tools (default tools.yaml)
--bin       the folder the programs are placed in (default .tools/bin)

The pins file is YAML. hatch reads its tools list, and in it only the rows that say from: release:

  tools:
    - id: zizmor
      from: release
      platforms:
        linux/amd64:
          url: https://.../zizmor-x86_64-unknown-linux-gnu.tar.gz
          archive: <sha256 of the archive>
          member: zizmor
          sha256: <sha256 of the program>

Every other key of a row is the caller's and is not read. A system's entry has exactly these four keys:
url is https with no userinfo and ends in .tar.gz or .zip; member is the entry's exact name in the
archive, a clean relative path with no ..; each sha256 is 64 lowercase hex digits.

A program released as itself, not in an archive, is pinned with exactly raw: true, url and sha256:
the download is the program, held to sha256 and placed as below. archive and member are refused
there, and a url is never taken for a raw program by its name.

A download is tried three times in all, 1 s and then 3 s apart, when the connection breaks, a try times out or the
answer is a 5xx. A 4xx, a refused redirect, an unverified certificate, too large a body and a wrong sha256 fail at once.

fetch, for each tool: a program already in --bin with the pinned sha256 that runs is left as it is.
Otherwise the archive is downloaded over https (every redirect https too, at most 5, at most 256 MiB),
refused unless its sha256 is the pin's archive, then the one entry named exactly member is taken,
refused unless it is a regular file whose sha256 is the pin's, and written whole to --bin under the
program's name on that system (id, with .exe on windows), executable on Unix, by an atomic replace.
The name the archive gives is never used as a path.

check, for each tool: red when the program is missing from --bin, is a link, is not the pinned sha256,
or does not run (no exec bit on Unix).

A tool with no row, a row not from: release, or no entry for --platform, is red: nothing unpinned is
fetched or passed. Every tool is tried, and each that is red is named on stderr.

exit codes of hatch tools:
  0  green: every tool is its pinned program
  1  red: a tool is not, each named on a line of its own
  2  a usage error, or a pins file that cannot be read
`

// job is one run of hatch tools: the mode, the paths, the system and the tools.
type job struct {
	check          bool
	pins, bin      string
	goos, platform string
	ids            []string
	client         *http.Client
	waits          []time.Duration // between the tries of one download; a test sets its own
	stderr         io.Writer
}

// Run is hatch tools: args are the words after it, the mode first.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	j, code := parse(args, stderr)
	if code != exitGreen {
		return code
	}
	j.client, j.waits = newClient(), retryWaits()
	return run(ctx, j, stdout, stderr)
}

// parse reads args into a job, or answers exitUsage with the usage or the reason on stderr.
func parse(args []string, stderr io.Writer) (job, int) {
	if len(args) == 0 || (args[0] != "fetch" && args[0] != "check") {
		fmt.Fprint(stderr, usage)
		return job{}, exitUsage
	}
	fl := flag.NewFlagSet("hatch tools "+args[0], flag.ContinueOnError)
	fl.SetOutput(stderr)
	fl.Usage = func() { fmt.Fprint(stderr, usage) }
	dir := fl.String("C", ".", "")
	pins := fl.String("pins", "tools.yaml", "")
	bin := fl.String("bin", filepath.Join(".tools", "bin"), "")
	platform := fl.String("platform", "", "")
	ids, err := interspersed(fl, args[1:])
	if err != nil {
		return job{}, exitUsage
	}
	switch {
	case len(ids) == 0:
		fmt.Fprint(stderr, "hatch tools: name at least one tool\n"+usage)
		return job{}, exitUsage
	case !platformForm.MatchString(*platform):
		fmt.Fprint(stderr, "hatch tools: --platform is required, as goos/goarch\n"+usage)
		return job{}, exitUsage
	}
	for _, id := range ids {
		if !idForm.MatchString(id) || strings.Contains(id, "..") {
			fmt.Fprintf(stderr, "hatch tools: %q is not a tool id: letters, digits, dot, dash and underscore, not starting with a dot\n", id)
			return job{}, exitUsage
		}
	}
	goos, _, _ := strings.Cut(*platform, "/")
	return job{
		check:    args[0] == "check",
		pins:     under(*dir, *pins),
		bin:      under(*dir, *bin),
		goos:     goos,
		platform: *platform,
		ids:      ids,
	}, exitGreen
}

// interspersed parses fl over args with its flags before or after the ids, and answers the ids.
func interspersed(fl *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := fl.Parse(args); err != nil {
			return nil, err
		}
		if fl.NArg() == 0 {
			return words, nil
		}
		words = append(words, fl.Arg(0))
		args = fl.Args()[1:]
	}
}

// under is p read from dir, or p when it is absolute.
func under(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// run is a parsed job: every tool tried, each red one named on stderr.
func run(ctx context.Context, j job, stdout, stderr io.Writer) int {
	j.stderr = stderr
	data, err := os.ReadFile(j.pins)
	if err != nil {
		fmt.Fprintf(stderr, "hatch tools: %v: no tool is judged\n", err)
		return exitUsage
	}
	set, err := readPins(data, j.pins)
	if err != nil {
		fmt.Fprintf(stderr, "hatch tools: %v: no tool is judged\n", err)
		return exitUsage
	}
	mode := "fetch"
	if j.check {
		mode = "check"
	}
	code := exitGreen
	for _, id := range j.ids {
		line, err := one(ctx, j, set, id)
		if err != nil {
			fmt.Fprintf(stderr, "hatch tools %s: %s: %v\n", mode, id, err)
			code = exitRed
			continue
		}
		fmt.Fprintf(stdout, "hatch tools %s: %s: %s\n", mode, id, line)
	}
	return code
}

// one fetches or checks the tool id, and answers what it found when it holds.
func one(ctx context.Context, j job, set *pinSet, id string) (string, error) {
	p, err := set.pinFor(id, j.platform)
	if err != nil {
		return "", err
	}
	name := proc.FileName(j.goos, id)
	held := placed(j.bin, name, p.SHA256)
	if held == nil {
		return name + " in " + j.bin + " is the pinned program for " + j.platform, nil
	}
	if j.check {
		return "", fmt.Errorf("%v: run hatch tools fetch", held)
	}
	if err := fetch(ctx, j, p, name); err != nil {
		return "", err
	}
	return "placed " + name + " in " + j.bin + ", the pinned program for " + j.platform, nil
}

// placed is nil when the file name in bin is a regular file, not a link, whose sha256 is want and
// which this system would run; else why it is not. The sha256 and the run bit are read from one
// handle, opened without following a link.
func placed(bin, name, want string) error {
	root, err := os.OpenRoot(bin)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not in %s", name, bin)
	}
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := confine.Open(root, name, os.O_RDONLY, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s is not in %s", name, bin)
	case errors.Is(err, confine.ErrOutside):
		return fmt.Errorf("%s in %s is a link, which is refused", name, bin)
	case err != nil:
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s in %s is not a regular file", name, bin)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxBytes+1)); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s in %s has sha256 %s, and the pin is %s", name, bin, got, want)
	}
	runs, err := confine.IsRunnableFile(f)
	if err != nil {
		return err
	}
	if !runs {
		return fmt.Errorf("%s in %s has the pinned sha256 but is not executable", name, bin)
	}
	return nil
}

// fetch downloads p's program, then writes it whole to bin under name, executable, by an atomic
// replace. Nothing is written unless every sha256 the pin has holds.
func fetch(ctx context.Context, j job, p pin, name string) error {
	program, err := fetched(ctx, j, p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(j.bin, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(j.bin)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := write.FileIn(root, name, program, write.Runnable()); err != nil {
		return err
	}
	// What was placed is read back as check reads it, so fetch is never green on a file check refuses.
	return placed(j.bin, name, p.SHA256)
}

// fetched is p's program: the download itself for a raw pin; else the one entry of p's member name
// in the downloaded archive, which is held to its sha256 before it is opened. Either way the program
// is held to the pin's sha256.
func fetched(ctx context.Context, j job, p pin) ([]byte, error) {
	body, err := downloaded(ctx, j, p.URL)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", shown(p.URL), err)
	}
	program, what := body, "the program"
	if !p.Raw {
		if got := sum(body); got != p.Archive {
			return nil, fmt.Errorf("refused %s: the archive has sha256 %s, and the pin is %s", shown(p.URL), got, p.Archive)
		}
		if program, err = unpack(archiveKind(p.URL), body, p.Member); err != nil {
			return nil, fmt.Errorf("refused %s: %w", shown(p.URL), err)
		}
		what = p.Member
	}
	if got := sum(program); got != p.SHA256 {
		return nil, fmt.Errorf("refused %s: %s has sha256 %s, and the pin is %s", shown(p.URL), what, got, p.SHA256)
	}
	return program, nil
}

// sum is the sha256 of b, as 64 lowercase hex digits.
func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
