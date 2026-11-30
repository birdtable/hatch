package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/birdtable/go-files/appdirs"
	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-proc/proc"
)

// outCap is how many bytes of the program's stdout and stderr are kept, each; a program that writes
// more is killed and the run is red.
const outCap = 1 << 20

// runSpec is the opt-in smoke run of one archive's program: --run, --run-timeout, --run-expect and
// the arguments after --.
type runSpec struct {
	artifact string
	member   string
	timeout  time.Duration
	expect   *regexp.Regexp
	args     []string
}

// runFlags are the flags of the run, read into a runSpec once the rest of the command is known.
type runFlags struct {
	run     string
	timeout time.Duration
	expect  string
	runs    int
}

func (r *runFlags) define(fl *flag.FlagSet) {
	fl.Func("run", "an archive and the program in it to run once the checks pass: <artifact>=<member>, its arguments after --", func(v string) error {
		r.runs++
		r.run = v
		return nil
	})
	fl.DurationVar(&r.timeout, "run-timeout", 0, "how long the program may run, required with --run")
	fl.StringVar(&r.expect, "run-expect", "", "a regular expression the program's stdout must match")
}

func (r *runFlags) set() bool { return r.runs > 0 || r.timeout != 0 || r.expect != "" }

// spec is the runSpec the flags say, with args after --, or the reason they are a usage error.
// artifacts are the words named, host the GOOS and GOARCH the artifact's name is held to.
func (r *runFlags) spec(artifacts []string, args []string, goos, goarch string) (*runSpec, error) {
	if !r.set() {
		return nil, nil
	}
	switch {
	case r.runs == 0:
		return nil, errors.New("--run-timeout and --run-expect are for a --run")
	case r.runs > 1:
		return nil, errors.New("--run is given once")
	case r.timeout <= 0:
		return nil, errors.New("--run needs a --run-timeout of more than zero")
	}
	artifact, member, ok := strings.Cut(r.run, "=")
	if !ok {
		return nil, fmt.Errorf("--run %q is not <artifact>=<member>", r.run)
	}
	if !slicesContains(artifacts, artifact) {
		return nil, fmt.Errorf("--run %q: the artifact %s is not one of the artifacts named", r.run, artifact)
	}
	if kind, _ := archiveKind(artifact); kind == "" {
		return nil, fmt.Errorf("--run %q: %s is not a .tar.gz or a .zip", r.run, artifact)
	}
	if _, err := entryName(member); err != nil || member == "" || strings.HasSuffix(member, "/") {
		return nil, fmt.Errorf("--run %q: the member is not a file name the rule admits", r.run)
	}
	if !namedFor(artifact, goos, goarch) {
		return nil, fmt.Errorf("--run %q: %s is not named for this host (%s_%s): a foreign program cannot run here", r.run, artifact, goos, goarch)
	}
	s := &runSpec{artifact: artifact, member: member, timeout: r.timeout, args: args}
	if r.expect != "" {
		re, err := regexp.Compile(r.expect)
		if err != nil {
			return nil, fmt.Errorf("--run-expect: %w", err)
		}
		s.expect = re
	}
	return s, nil
}

func slicesContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// namedFor is whether an artifact's name, without its archive suffix, holds goos and then goarch as
// two neighbouring parts between underscores, in any case: goreleaser's name_1.2.3_linux_amd64.
func namedFor(artifact, goos, goarch string) bool {
	_, stem := archiveKind(artifact)
	parts := strings.Split(fold(stem), "_")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == goos && parts[i+1] == goarch {
			return true
		}
	}
	return false
}

// host is the GOOS and GOARCH this program runs on.
func host() (string, string) { return runtime.GOOS, runtime.GOARCH }

// splitArgs cuts args at the first -- that is not a flag's value, answering what is before it and
// what is after it, and whether --run is among the flags before it. found is false when there is no
// --. A word that is no flag is skipped, as flag stops at it and interspersed goes on.
func splitArgs(fl *flag.FlagSet, args []string) (before, after []string, found, run bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return args[:i], args[i+1:], true, run
		}
		if len(a) < 2 || a[0] != '-' {
			continue
		}
		name, _, valued := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		run = run || name == "run"
		f := fl.Lookup(name)
		if f == nil || valued {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
			i++ // its value is the next word, whatever it is
		}
	}
	return args, nil, false, run
}

// smoke runs the member of the archive's verified bytes once, and answers why it is red, or nil.
// The member is extracted alone into a fresh 0700 folder of the account's temp folder, which is
// removed after the run, however it ended.
func smoke(ctx context.Context, s *runSpec, kind string, data []byte, lim limits) (err error) {
	tmp, err := appdirs.Temp("hatch")
	if err != nil {
		return fmt.Errorf("the temp folder: %w", err)
	}
	base, err := os.OpenRoot(tmp)
	if err != nil {
		return fmt.Errorf("the temp folder: %w", err)
	}
	defer base.Close()
	dir, name, err := confine.MkdirFresh(base, "release-")
	if err != nil {
		return fmt.Errorf("a folder to unpack in: %w", err)
	}
	defer dir.Close()
	defer func() {
		if rmErr := confine.RemoveAll(base, name); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("the unpacked folder %s was not removed: %w", name, rmErr))
		}
	}()

	file := path.Base(s.member)
	if err := extract(kind, data, s.member, dir, file, lim); err != nil {
		return err
	}
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      filepath.Join(tmp, name, file),
		Args:      s.args,
		Dir:       filepath.Join(tmp, name),
		Timeout:   s.timeout,
		MaxOutput: lim.out,
	})
	var ended proc.Ended
	switch {
	case errors.As(err, &ended) && ended.Why == proc.WhyDeadline:
		return fmt.Errorf("%s was killed at --run-timeout %s", s.member, s.timeout)
	case errors.As(err, &ended) && ended.Why == proc.WhyCap:
		return fmt.Errorf("%s was killed at the output cap of %d bytes", s.member, lim.out)
	case err != nil:
		return fmt.Errorf("%s did not run: %w", s.member, err)
	case res.Code != 0:
		return fmt.Errorf("%s exited %d%s", s.member, res.Code, tail(res.Stderr))
	}
	if s.expect != nil {
		out := strings.TrimSuffix(strings.TrimSuffix(string(res.Stdout), "\n"), "\r")
		if !s.expect.MatchString(out) {
			return fmt.Errorf("the stdout of %s does not match --run-expect %q: %q", s.member, s.expect, clip(out))
		}
	}
	return nil
}

// clip is s cut to 200 bytes, for a message.
func clip(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

// tail is stderr as a short suffix of a message, or nothing.
func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if s == "" {
		return ""
	}
	return ": " + fmt.Sprintf("%q", clip(s))
}

// extract writes the one member of a checked archive as file in dir, 0700, up to the entry cap.
func extract(kind string, data []byte, member string, dir *os.Root, file string, lim limits) error {
	var src io.Reader
	switch kind {
	case "tar.gz":
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("not a gzip stream: %w", err)
		}
		tr := tar.NewReader(zr)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("the archive has no member %s", member)
			}
			if err != nil {
				return fmt.Errorf("the tar stream: %w", err)
			}
			if h.Name == member {
				if h.Typeflag != tar.TypeReg {
					return fmt.Errorf("the member %s is not a regular file", member)
				}
				src = tr
				break
			}
		}
	case "zip":
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return fmt.Errorf("not a zip: %w", err)
		}
		for _, f := range zr.File {
			if f.Name != member {
				continue
			}
			if !f.Mode().IsRegular() {
				return fmt.Errorf("the member %s is not a regular file", member)
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("the member %s: %w", member, err)
			}
			defer rc.Close()
			src = rc
			break
		}
		if src == nil {
			return fmt.Errorf("the archive has no member %s", member)
		}
	default:
		return errKind
	}
	out, err := confine.Open(dir, file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return fmt.Errorf("the member %s cannot be written: %w", member, err)
	}
	n, err := io.Copy(out, io.LimitReader(src, lim.entry+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("the member %s: %w", member, err)
	}
	if n > lim.entry {
		return fmt.Errorf("the member %s is more than %d bytes", member, lim.entry)
	}
	return nil
}
