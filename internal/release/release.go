// Package release checks a release's build output before it is published: that its folder agrees
// with its checksum file both ways, and that each archive holds only entries every unpacker on
// every system reads the same way and places inside its folder.
//
// Built on: the standard library's crypto/sha256, archive/tar, compress/gzip and archive/zip, go-files'
// confine, which opens a file without following a link, and appdirs, whose temp folder a --run
// unpacks into, and go-proc's proc.Run, which runs the unpacked program bounded in time and output.
// Adds: one host-independent rule for a name; a checksum file read strictly, its lines held to the
// artifacts named and to every file the held patterns match; each artifact read once, from the file
// opened, and held to its line; a .tar.gz read as one gzip member with nothing after tar's end, and a
// .zip walked record by record so its local records and central directory agree and tile the file;
// and caps on bytes as read and on entries met. A green is self-consistency and safe entries, not
// provenance: anything that can write the folder can write its checksum file. Only the opt-in --run
// runs anything: once every check is green, it unpacks one member of one archive named for this host
// and runs it with a bare environment, a timeout and an output cap.
// Configured by: the caller. The folder, the checksum file's name, the held patterns, the artifacts
// and --wrapped are its flags and arguments.
package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/birdtable/go-files/confine"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
)

const usage = `usage: hatch release check --dist <dir> [--sums <name>] [--held <pattern>]... [--wrapped]
                          [--run <artifact>=<member> --run-timeout <duration> [--run-expect <regexp>]]
                          <artifact>... [-- <program args>]

Holds the artifacts in --dist to the checksum file there (default checksums.txt), both ways: every
artifact named has a line, every line is an artifact named, and every file in --dist a --held
pattern matches, in any case, has a line (*.tar.gz and *.zip when no --held is given). Each
artifact is read once from the file opened, never through a link, and held to its sha256; a
.tar.gz or .zip is then read entry by entry:
  - every name, of an artifact and of each part of an entry, is ASCII letters, digits and ._+-
    only, not . or .., not ending in a dot, and no reserved Windows name (CON, NUL, COM1, ...);
    no two are the same in any case; a part of an entry may hold a space, not at its start or end
  - entries are regular files and folders, and in a .tar.gz symbolic links whose target, ../ at
    its start alone, is a regular file of the archive (of its folder, under --wrapped); each at most 256 MiB and all at most 256 MiB as
    read, and at most 100000 of them
  - a .tar.gz is one gzip member with nothing after it, and only zero bytes after tar's end
  - a .zip's local records tile it from its first byte to its central directory and agree with it,
    and its end record is its last bytes, with no comment
  - with --wrapped, every entry is under the folder named as the archive without .tar.gz or .zip
An artifact named as an archive of another kind (.tgz, .tar.xz, .7z, ...) is red: its entries
would go unread.
With --run, once every artifact holds, the one member named is extracted alone into a fresh 0700
folder of the account's temp folder and run there, with the arguments after --, a bare environment,
no stdin, --run-timeout (required) as its bound and 1 MiB of output kept of each stream. It is red,
naming the artifact, when the member is missing, the program exits non-zero or is killed at the
timeout or past the output cap, or its stdout, less one trailing line end, does not match
--run-expect. The folder is removed after, however the run ended. The artifact must be an archive
named for this host: its name, less .tar.gz or .zip, holds <GOOS>_<GOARCH> as two parts between
underscores (name_1.2.3_linux_amd64.tar.gz), else the run is a usage error and nothing is unpacked.
-- begins the program's arguments only when --run is given; otherwise it ends the flags, and every
word after it is an artifact.
A green says the folder is consistent and its entries safe; it is not provenance.

Exit codes:
  0  every artifact holds
  1  one or more do not, each named on stderr
  2  a usage error, a --dist that cannot be opened, a checksum file that is missing, or a --run
     for an artifact not named for this host
`

// patterns is a repeated --held flag.
type patterns []string

func (p *patterns) String() string     { return strings.Join(*p, ",") }
func (p *patterns) Set(v string) error { *p = append(*p, v); return nil }

// job is a parsed command, with the caps and the seam the tests set.
type job struct {
	dist      string
	sums      string
	held      []string
	wrapped   bool
	artifacts []string
	smoke     *runSpec
	lim       limits
	// opening runs between a file's Lstat and its open; tests swap the file there.
	opening func(name string)
}

// Run is `hatch release <args>`.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	j, err := parse(args[1:], stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stderr, "release: %v\n", err)
		}
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	return run(ctx, j, stdout, stderr)
}

// flags is a new command's flag set, with what its flags set.
func flags(j *job, held *patterns, rf *runFlags, stderr io.Writer) *flag.FlagSet {
	fl := flag.NewFlagSet("hatch release check", flag.ContinueOnError)
	fl.SetOutput(stderr)
	fl.Usage = func() {}
	fl.StringVar(&j.dist, "dist", "", "the folder the release was built into")
	fl.StringVar(&j.sums, "sums", "checksums.txt", "the checksum file's name in --dist")
	fl.Var(held, "held", "a pattern of names in --dist that must each have a line (repeatable; *.tar.gz and *.zip when none is given)")
	fl.BoolVar(&j.wrapped, "wrapped", false, "every entry is under the folder named as its archive")
	rf.define(fl)
	return fl
}

func parse(args []string, stderr io.Writer) (job, error) {
	j := job{lim: caps, opening: func(string) {}}
	var held patterns
	var rf runFlags
	fl := flags(&j, &held, &rf, stderr)
	// A -- begins the program's arguments only when --run is given; otherwise it ends the flags, as
	// it did before --run, and every word after it is an artifact.
	var progArgs []string
	if before, after, found, run := splitArgs(fl, args); found && run {
		args, progArgs = before, after
	}
	words, err := interspersed(fl, args)
	if err != nil {
		return j, err
	}
	switch {
	case j.dist == "":
		return j, errors.New("--dist is required")
	case len(words) == 0:
		return j, errors.New("name one artifact or more")
	}
	if err := partOK(j.sums); err != nil {
		return j, fmt.Errorf("--sums: %w", err)
	}
	for _, p := range held {
		if _, err := path.Match(p, ""); err != nil || strings.Contains(p, "/") {
			return j, fmt.Errorf("--held %q is not a pattern of one name", p)
		}
	}
	if len(held) == 0 {
		held = patterns{"*.tar.gz", "*.zip"}
	}
	j.held = held
	j.artifacts = words
	goos, goarch := host()
	if j.smoke, err = rf.spec(words, progArgs, goos, goarch); err != nil {
		return j, err
	}
	return j, nil
}

// interspersed parses flags before, between and after the arguments, and answers the arguments.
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

// run tries every artifact and names each red one on stderr.
func run(ctx context.Context, j job, stdout, stderr io.Writer) int {
	root, err := os.OpenRoot(j.dist)
	if err != nil {
		fmt.Fprintf(stderr, "release: --dist: %v\n", err)
		return exitUsage
	}
	defer root.Close()

	sumsData, err := readFile(root, j.sums, j.lim.file, j.opening)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "release: the checksum file %s: %v\n", j.sums, err)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(stderr, "release: red: the checksum file %s: %v\n", j.sums, err)
		return exitRed
	}
	lines, err := parseSums(sumsData)
	if err != nil {
		fmt.Fprintf(stderr, "release: red: the checksum file %s: %v\n", j.sums, err)
		return exitRed
	}

	var smokeData []byte // the verified bytes of the archive --run names
	red := 0
	fail := func(format string, a ...any) {
		red++
		fmt.Fprintf(stderr, "release: red: "+format+"\n", a...)
	}

	named := map[string]string{} // folded name to the name as given
	for _, a := range j.artifacts {
		if err := partOK(a); err != nil {
			fail("the artifact %q: %v", a, err)
			continue
		}
		if prev, ok := named[fold(a)]; ok {
			fail("the artifact %s is named twice, by name or by case (%s)", a, prev)
			continue
		}
		named[fold(a)] = a
	}
	for _, l := range lines.order {
		if _, ok := named[fold(l)]; !ok {
			fail("%s has a line in %s and is not an artifact named", l, j.sums)
		}
	}
	if len(j.held) > 0 {
		listed, err := os.ReadDir(j.dist)
		if err != nil {
			fail("--dist cannot be listed: %v", err)
		}
		for _, de := range listed {
			name := de.Name()
			if !heldBy(j.held, name) || fold(name) == fold(j.sums) {
				continue
			}
			if _, ok := lines.sum[fold(name)]; !ok {
				fail("%s matches --held and has no line in %s", name, j.sums)
			}
		}
	}

	for _, a := range j.artifacts {
		if ctx.Err() != nil {
			fail("stopped: %v", ctx.Err())
			break
		}
		if named[fold(a)] != a {
			continue // refused above
		}
		want, ok := lines.sum[fold(a)]
		if !ok {
			fail("the artifact %s has no line in %s", a, j.sums)
			continue
		}
		if lines.name[fold(a)] != a {
			fail("the artifact %s is %s in %s, which differs in case", a, lines.name[fold(a)], j.sums)
			continue
		}
		data, err := readFile(root, a, j.lim.file, j.opening)
		if err != nil {
			fail("the artifact %s: %v", a, err)
			continue
		}
		got := sum(data)
		if got != want {
			fail("the artifact %s has sha256 %s, and %s says %s", a, got, j.sums, want)
			continue
		}
		kind, stem := archiveKind(a)
		if other := unreadArchive(a); kind == "" && other != "" {
			fail("the artifact %s is a %s archive, which this check does not read: only .tar.gz and .zip", a, other)
			continue
		}
		if kind == "" {
			fmt.Fprintf(stdout, "release: %s sha256 %s, not an archive\n", a, got)
			continue
		}
		wrap := ""
		if j.wrapped {
			wrap = stem + "/"
		}
		n, err := checkArchive(kind, data, j.lim, wrap)
		if err != nil {
			fail("the artifact %s: %v", a, err)
			continue
		}
		fmt.Fprintf(stdout, "release: %s sha256 %s, %d entries\n", a, got, n)
		if j.smoke != nil && a == j.smoke.artifact {
			smokeData = data
		}
	}

	if red == 0 && j.smoke != nil {
		kind, _ := archiveKind(j.smoke.artifact)
		if err := smoke(ctx, j.smoke, kind, smokeData, j.lim); err != nil {
			fail("the artifact %s, run: %v", j.smoke.artifact, err)
		} else {
			fmt.Fprintf(stdout, "release: %s ran %s\n", j.smoke.artifact, j.smoke.member)
		}
	}

	if red > 0 {
		fmt.Fprintf(stderr, "release: red: %d findings over %d artifacts\n", red, len(j.artifacts))
		return exitRed
	}
	fmt.Fprintf(stdout, "release: %d artifacts hold to %s (sha256 %s)\n", len(j.artifacts), j.sums, sum(sumsData))
	return exitGreen
}

// heldBy is whether a --held pattern matches name, both read in one ASCII case.
func heldBy(held []string, name string) bool {
	for _, p := range held {
		if ok, _ := path.Match(fold(p), fold(name)); ok {
			return true
		}
	}
	return false
}

// sums is a parsed checksum file: each name's sha256 and its spelling, by folded name, in order.
type sums struct {
	sum   map[string]string
	name  map[string]string
	order []string
}

// parseSums reads a checksum file as goreleaser and sha256sum write it: one `<64 lowercase hex>
// <two spaces><name>` a line, each line ending in a newline. Anything else is red: an empty file,
// another digest, a name the rule refuses, a name twice or twice by case.
func parseSums(data []byte) (sums, error) {
	s := sums{sum: map[string]string{}, name: map[string]string{}}
	if len(data) == 0 {
		return s, errors.New("it is empty")
	}
	text, ok := strings.CutSuffix(string(data), "\n")
	if !ok {
		return s, errors.New("its last line has no newline")
	}
	for i, line := range strings.Split(text, "\n") {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || len(digest) != 64 || !isLowerHex(digest) {
			return s, fmt.Errorf("line %d is not `<sha256 in lowercase hex>  <name>`", i+1)
		}
		if err := partOK(name); err != nil {
			return s, fmt.Errorf("line %d: %w", i+1, err)
		}
		key := fold(name)
		if prev, ok := s.name[key]; ok {
			return s, fmt.Errorf("line %d names %s, as an earlier line names %s, by name or by case", i+1, name, prev)
		}
		s.sum[key], s.name[key] = digest, name
		s.order = append(s.order, name)
	}
	return s, nil
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// readFile reads name in root whole, up to most bytes: a regular file by Lstat, opened without
// following a link, and the same file when opened as when stated. Every byte checked is a byte of
// that open file.
func readFile(root *os.Root, name string, most int64, opening func(string)) ([]byte, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file (%v): a link or a folder is refused", before.Mode().Type())
	}
	opening(name)
	f, err := confine.Open(root, name, os.O_RDONLY, 0)
	if errors.Is(err, confine.ErrOutside) {
		return nil, errors.New("it became a link after it was stated")
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) {
		return nil, errors.New("the file opened is not the file stated: it was swapped")
	}
	data, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > most {
		return nil, fmt.Errorf("more than %d bytes", most)
	}
	return data, nil
}

// sum is the lowercase hex sha256 of b.
func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
