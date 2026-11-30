// Package charter holds a library's charter line to the packages it ships.
//
// Built on: the standard library, and go-proc's proc.Run, which starts the go command.
// Adds: the reading of the module's tagline (the first line of its README.md after the # heading that is
// neither blank nor an HTML block), the list of the module's public packages from go list, and the
// comparison of the two: each public package is a part of the line, and each part of the line is a package.
// Configured by: the caller. The README is the -readme flag; hatch holds no line and no package of its own.
package charter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
	exitNoGo  = 3
	listLimit = 64 << 20
	listTime  = 5 * time.Minute
	drain     = 10 * time.Second
)

const usage = `usage: hatch charter [-readme <file>]

hatch charter holds a library's charter line to its packages. Run it from the module's root. The line is the
tagline of the README (default README.md): the first line after its # heading that is not blank and not an HTML
block (a block starts at a line that begins with < and ends at the next blank line). It has the form
"<summary>: <part>, <part>, ...", the parts being what follows the last ": ", split on ", ". A package is a
part of the line by the first element of its path from the module root (uitest/golden is part of uitest); the
root package is the last element of the module path. A package under internal or cmd, and a package with no Go
file besides its tests, is none.

Red, each fault on a line of its own on stdout: a package the line does not name, a part that is no package, a
part named twice, and a tagline that has no parts.

exit codes of hatch charter:
  0  green: the line names the packages, and only them
  1  red
  2  a usage error, a README with no tagline, or a go list that failed
  3  go not found on PATH
`

// Tagline is the tagline of a README: the first line after its first # heading that is not blank and not part of an
// HTML block.
func Tagline(readme string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(readme, "\r\n", "\n"), "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "# ") })
	if i < 0 {
		return "", errors.New("the README has no # heading")
	}
	inBlock := false
	for _, l := range lines[i+1:] {
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			inBlock = false
		case inBlock:
		case strings.HasPrefix(t, "<"):
			inBlock = true
		case strings.HasPrefix(t, "#"):
			return "", errors.New("the README has a heading before any tagline")
		default:
			return t, nil
		}
	}
	return "", errors.New("the README has no tagline after its heading")
}

// Parts are the names a charter line holds: what follows its last ": ", split on ", ". A line with no ": " has none.
func Parts(line string) []string {
	i := strings.LastIndex(line, ": ")
	if i < 0 {
		return nil
	}
	var out []string
	for p := range strings.SplitSeq(strings.TrimSuffix(strings.TrimSpace(line[i+2:]), "."), ", ") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var major = regexp.MustCompile(`^v[0-9]+$`)

// Part is the part of the charter line a package is: the first element of its path from the module's root, or for
// the root package the last element of the module path (not a major version suffix).
func Part(modulePath, importPath string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(importPath, modulePath), "/")
	if rel == "" {
		elems := strings.Split(modulePath, "/")
		if n := len(elems); n > 1 && major.MatchString(elems[n-1]) {
			return elems[n-2]
		}
		return elems[len(elems)-1]
	}
	first, _, _ := strings.Cut(rel, "/")
	return first
}

// Faults are the lines the comparison of a charter line with the parts the packages make is red on, none when
// they agree.
func Faults(line string, packageParts []string) []string {
	named := Parts(line)
	if len(named) == 0 {
		return []string{fmt.Sprintf("the tagline %q has no parts: it must end in \": <part>, <part>\"", line)}
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range named {
		if seen[n] {
			out = append(out, fmt.Sprintf("the charter line names %s twice", n))
		}
		seen[n] = true
	}
	have := map[string]bool{}
	for _, p := range packageParts {
		if have[p] {
			continue
		}
		have[p] = true
		if !seen[p] {
			out = append(out, fmt.Sprintf("package %s is not named by the charter line", p))
		}
	}
	for _, n := range named {
		if !have[n] {
			out = append(out, fmt.Sprintf("the charter line names %s, which is no package", n))
			have[n] = true
		}
	}
	return out
}

type listed struct {
	ImportPath string
	GoFiles    []string
	CgoFiles   []string
	Module     *struct{ Path string }
}

// public reports whether the package is one the charter line speaks for.
func public(p listed) bool {
	if len(p.GoFiles)+len(p.CgoFiles) == 0 || p.Module == nil {
		return false
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(p.ImportPath, p.Module.Path), "/")
	return !slices.ContainsFunc(strings.Split(rel, "/"), func(e string) bool { return e == "internal" || e == "cmd" || e == "testdata" })
}

// packageParts are the parts the module's public packages make, from go list in dir.
func packageParts(ctx context.Context, goPath, dir string) ([]string, error) {
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      goPath,
		Args:      []string{"list", "-json=ImportPath,GoFiles,CgoFiles,Module", "./..."},
		Dir:       dir,
		Env:       os.Environ(),
		Timeout:   listTime,
		Drain:     drain,
		MaxOutput: listLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("go list did not run to its end: %w", err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("go list exited %d: %s", res.Code, strings.TrimSpace(string(res.Stderr)))
	}
	var parts []string
	dec := json.NewDecoder(bytes.NewReader(res.Stdout))
	for {
		var p listed
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list printed what is not a package: %w", err)
		}
		if public(p) {
			parts = append(parts, Part(p.Module.Path, p.ImportPath))
		}
	}
	return parts, nil
}

// Run is hatch charter: it reads the README and the module in the working folder, prints each fault on stdout and
// answers the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("charter", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	readme := fl.String("readme", "README.md", "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || *readme == "" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	return check(ctx, ".", *readme, stdout, stderr)
}

func check(ctx context.Context, dir, readme string, stdout, stderr io.Writer) int {
	goPath, err := exec.LookPath("go")
	if errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintln(stderr, "hatch charter: go not found on PATH")
		return exitNoGo
	}
	if err == nil {
		goPath, err = filepath.Abs(goPath)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hatch charter:", err)
		return exitUsage
	}
	data, err := os.ReadFile(filepath.Join(dir, readme))
	if err != nil {
		fmt.Fprintln(stderr, "hatch charter:", err)
		return exitUsage
	}
	line, err := Tagline(string(data))
	if err != nil {
		fmt.Fprintf(stderr, "hatch charter: %s: %v\n", readme, err)
		return exitUsage
	}
	parts, err := packageParts(ctx, goPath, dir)
	if err != nil {
		fmt.Fprintln(stderr, "hatch charter:", err)
		return exitUsage
	}
	faults := Faults(line, parts)
	for _, f := range faults {
		fmt.Fprintln(stdout, f)
	}
	if len(faults) > 0 {
		fmt.Fprintf(stdout, "hatch charter: %d faults\n", len(faults))
		return exitRed
	}
	fmt.Fprintf(stdout, "hatch charter: the line names its %d parts\n", len(slices.Compact(slices.Sorted(slices.Values(parts)))))
	return exitGreen
}
