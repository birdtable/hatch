package secrets

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-files/appdirs"
	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
)

// rulesScan scans the pushed text of a rules file: the root .gitleaks.toml, or one a --config stands for. gitleaks's default allow-list skips a path holding
// gitleaks.toml unread, so each text is written under a neutral name in a folder of its own and read there.
type rulesScan struct {
	g              gitrun.Git
	top, bin       string
	timeout        time.Duration
	stdout, stderr io.Writer
	capMB          int    // --max-target-megabytes, 0 for none
	name           string // the rules file being scanned, "" for rulesFile
}

// file is the path of the rules file being scanned, as a reason names it.
func (r rulesScan) file() string { return cmp.Or(r.name, rulesFile) }

// run scans the blobs of each rules file apart, in the order the files are first seen.
func (r rulesScan) run(ctx context.Context, passes []string, blobs []rulesChange) (reason string) {
	var names []string
	of := map[string][]rulesChange{}
	for _, b := range blobs {
		if _, seen := of[b.path]; !seen {
			names = append(names, b.path)
		}
		of[b.path] = append(of[b.path], b)
	}
	for _, name := range names {
		r.name = name
		if reason := r.one(ctx, passes, of[name]); reason != "" {
			return reason
		}
	}
	return ""
}

// one scans each blob of blobs with each of passes (the base's rules) as the config. A blob that holds a NUL byte is
// red, since git's own tools show a reader nothing past one, and so is one whose [extend] holds more than useDefault, which is the
// file's check as a base. A reason is why the scan is red.
func (r rulesScan) one(ctx context.Context, passes []string, blobs []rulesChange) (reason string) {
	dir, err := os.MkdirTemp("", "hatch-secrets-rules-")
	if err != nil {
		return "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil && reason == "" {
			reason = "a copy of the pushed rules could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	added, reason := r.write(ctx, dir, blobs)
	if reason != "" {
		return reason
	}
	for _, config := range passes {
		if reason := r.pass(ctx, dir, config, added); reason != "" {
			return reason
		}
	}
	return ""
}

// rulesChange is one change of the rules file at path: the blob it leaves and the blobs it came from (one per parent,
// the zero oid for an addition).
type rulesChange struct {
	path string
	blob string
	olds []string
}

// zeroOID is the blob git names for a side that has no file.
func zeroOID(oid string) bool { return strings.Trim(oid, "0") == "" }

// added is the numbers (from 1) of the lines of body that no blob of olds holds. A line already in the base was
// accepted there, so a finding that lies wholly on such lines is no refusal; a line a push adds or changes is read
// with the whole text around it, so a match that starts on an old line and ends on a new one is still found.
func (r rulesScan) added(ctx context.Context, body string, olds []string) (map[int]bool, error) {
	have := map[string]bool{}
	for _, oid := range olds {
		if zeroOID(oid) {
			continue
		}
		old, err := r.g.Blob(ctx, r.top, oid)
		if err != nil {
			return nil, fmt.Errorf("read blob %s: %w", oid, err)
		}
		for line := range strings.SplitSeq(old, "\n") {
			have[line] = true
		}
	}
	out := map[int]bool{}
	n := 0
	for line := range strings.SplitSeq(body, "\n") {
		n++
		if !have[line] {
			out[n] = true
		}
	}
	return out, nil
}

// write puts the whole text of each distinct change of blobs in dir as rules-N, a name with no extension, so that no
// path allow-list written for a kind of file passes over it, and returns the added lines of each file by its name, or
// says why it cannot be scanned. The blob is checked for a NUL byte and a loosened [extend].
func (r rulesScan) write(ctx context.Context, dir string, blobs []rulesChange) (map[string]map[int]bool, string) {
	seen := map[string]bool{}
	lines := map[string]map[int]bool{}
	for _, change := range blobs {
		key := change.blob + " " + strings.Join(change.olds, " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		body, err := r.g.Blob(ctx, r.top, change.blob)
		if err != nil {
			return nil, fmt.Sprintf("the pushed %s cannot be read: %v", r.file(), gitrun.Bare(err))
		}
		if strings.ContainsRune(body, 0) {
			return nil, fmt.Sprintf("the pushed %s holds a NUL byte, past which git's own tools show a reader nothing", r.file())
		}
		if err := NoExtendPath([]byte(body)); err != nil {
			return nil, fmt.Sprintf("the pushed %s would loosen the rules of the push after it: %v", r.file(), err)
		}
		add, err := r.added(ctx, body, change.olds)
		if err != nil {
			return nil, fmt.Sprintf("the base's %s cannot be read: %v", r.file(), gitrun.Bare(err))
		}
		name := fmt.Sprintf("rules-%d", len(seen))
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return nil, "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
		}
		lines[name] = add
		if err := writeRulesPieces(dir, len(seen), []byte(body)); err != nil {
			return nil, "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
		}
	}
	return lines, ""
}

// writeRulesPieces writes a body longer than one chunk as overlapping pieces too, beside the whole, each starting at a
// line's start. A line longer than a piece is cut inside, and each piece of it is placed at that line.
func writeRulesPieces(dir string, n int, body []byte) error {
	if len(body) <= oneChunk {
		return nil
	}
	starts, parts := pieces(body, pieceLength)
	for i, part := range parts {
		name := fmt.Sprintf("rules-%d+%d+%d", n, bytes.Count(body[:starts[i]], []byte("\n")), i)
		if err := os.WriteFile(filepath.Join(dir, name), part, 0o600); err != nil {
			return fmt.Errorf("write a piece: %w", err)
		}
	}
	return nil
}

// placed is the whole copy that the file name shows, and how many of its lines come before what name holds.
func placed(name string) (whole string, before int) {
	stem, rest, isPiece := strings.Cut(name, "+")
	number, _, _ := strings.Cut(rest, "+")
	before, err := strconv.Atoi(number)
	if !isPiece || err != nil {
		return name, 0
	}
	return stem, before
}

// finding is the part of a gitleaks JSON report that says where a match lies.
type finding struct {
	RuleID             string
	File               string
	StartLine, EndLine int
}

// pass is one gitleaks run over dir with config. A finding that lies wholly on lines already in the base's copy
// (added says which lines each file adds) is no refusal; any other finding, or a report that cannot be read, is.
func (r rulesScan) pass(ctx context.Context, dir, config string, added map[string]map[int]bool) (reason string) {
	abs, err := filepath.Abs(config)
	if err != nil {
		return "the config path cannot be resolved: " + gitrun.Bare(err).Error()
	}
	// The report lives in a fresh folder this run makes in the account's own temp folder, outside dir so gitleaks does
	// not scan it. go-files makes it owner-only on every system: os.MkdirTemp's 0700 holds on Unix alone, and on
	// Windows that folder takes the access list of the user's TEMP.
	tmp, err := appdirs.Temp("hatch")
	if err != nil {
		return "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	base, err := os.OpenRoot(tmp)
	if err != nil {
		return "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := base.Close(); err != nil && reason == "" {
			reason = "the folder for the report of gitleaks could not be closed: " + gitrun.Bare(err).Error()
		}
	}()
	folder, name, err := confine.MkdirFresh(base, "hatch-secrets-report-")
	if err != nil {
		return "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := confine.RemoveAll(base, name); err != nil && reason == "" {
			reason = "the report of gitleaks could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	// Nothing here uses the root MkdirFresh answers, and an open handle on the folder stops its removal on Windows,
	// so it is closed now, before the removal above runs on any path.
	if err := folder.Close(); err != nil {
		return "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	home := filepath.Join(tmp, name)
	report := filepath.Join(home, "report.json")
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      r.bin,
		Args:      []string{"dir", "--no-banner", "--no-color", "--redact", "--verbose", "--exit-code", "1", "--ignore-gitleaks-allow", "--report-format", "json", "--report-path", report, "--config", abs, dir},
		Dir:       dir,
		Env:       gitenv.Env(proc.Bare()),
		Timeout:   r.timeout,
		MaxOutput: maxOutput,
		Drain:     2 * time.Second,
	})
	red := func(reason string) string {
		if _, werr := r.stdout.Write(res.Stdout); werr != nil {
			return "the output of gitleaks cannot be written: " + werr.Error()
		}
		if _, werr := r.stderr.Write(res.Stderr); werr != nil {
			return "the output of gitleaks cannot be written: " + werr.Error()
		}
		return reason
	}
	if err != nil {
		return red("gitleaks did not run to its end over the pushed " + r.file() + ": " + gitrun.Bare(err).Error())
	}
	if errLine.Match(res.Stderr) || errLine.Match(res.Stdout) {
		return red("gitleaks logged an error over the pushed " + r.file() + ", so what it read cannot be trusted")
	}
	if reason := reportReason(report, res.Code, added, r.file()); reason != "" {
		return red(reason)
	}
	// No padding here: a finding is placed by its line. A file of this pass that gitleaks passes over is red.
	if !readWhole(res, dir) {
		return red("gitleaks did not read the whole of the pushed " + r.file() + ", so it is not known to be clean")
	}
	return ""
}

// placing is where a finding lies: whether a piece showed it, its first line in the whole file, and whether it
// touches a line the push adds.
type placing struct {
	inPiece bool
	line    int
	added   bool
}

// place reads where f lies in a copy of the rules file named file, or says why that cannot be told.
func place(f finding, added map[string]map[int]bool, file string) (placing, string) {
	if f.StartLine < 1 || f.EndLine < f.StartLine {
		return placing{}, "gitleaks reported a finding in the pushed " + file + " with no line, so it cannot be told from an added one"
	}
	name := filepath.Base(f.File)
	whole, before := placed(name)
	lines, known := added[whole]
	if !known {
		return placing{}, "gitleaks reported a finding in a file that is not one of the pushed " + file + " copies, so it cannot be told from an added line"
	}
	at := placing{inPiece: whole != name, line: f.StartLine + before}
	for n := at.line; n <= f.EndLine+before; n++ {
		at.added = at.added || lines[n]
	}
	return at, ""
}

// reportReason is why the JSON report at path (a file this run asked gitleaks to write, in a folder of its own) is
// red, or "": it cannot be read, gitleaks failed with no finding, or a finding touches a line the push adds. Each such
// finding in a whole copy is listed; a piece adds only a rule and line not listed yet.
func reportReason(path string, code int, added map[string]map[int]bool, file string) string {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path is the report this run named, in a 0700 folder it made
	var found []finding
	if err != nil || json.Unmarshal(raw, &found) != nil {
		return "the report of gitleaks over the pushed " + file + " cannot be read, so what it found cannot be trusted"
	}
	if code != 0 && len(found) == 0 {
		return fmt.Sprintf("gitleaks exited %d over the pushed %s and reports no finding: it failed", code, file)
	}
	var named []string
	listed := map[string]bool{}
	for _, inPiece := range []bool{false, true} {
		for _, f := range found {
			at, reason := place(f, added, file)
			if reason != "" {
				return reason
			}
			if at.inPiece != inPiece || !at.added {
				continue
			}
			one := fmt.Sprintf("rule %s at %s:%d", plain(f.RuleID), file, at.line)
			if inPiece && listed[one] {
				continue
			}
			listed[one] = true
			named = append(named, one)
		}
	}
	if len(named) == 0 {
		return ""
	}
	more := ""
	if len(named) > maxNamed {
		more, named = fmt.Sprintf("; and %d more", len(named)-maxNamed), named[:maxNamed]
	}
	return fmt.Sprintf("gitleaks exited %d over the pushed %s: it found a secret in it, named by rule and line, never by value: %s%s", max(code, 1), file, strings.Join(named, "; "), more)
}
