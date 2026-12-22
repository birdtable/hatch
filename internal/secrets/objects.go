package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
)

// A patch holds what a commit does to files, so the message and the other headers of a commit, and the text of an
// annotated tag, are read here: each stored object is written to a file named by its id, and gitleaks reads the folder.
// A long one is also written as overlapping pieces, beside the whole.

// maxTagDepth is how many annotated tags one --tag may name through.
const maxTagDepth = 16

// tagObject is one annotated tag object a run was given, or one that such a tag names.
type tagObject struct {
	id   string
	text []byte
}

// tagObjects reads each tag of ids, and each tag those name in turn, each once: the tags of one depth in one read,
// since a read is two git processes. An id that names no tag object is an error.
func tagObjects(ctx context.Context, g gitrun.Git, top string, ids []string) ([]tagObject, error) {
	g.MaxOutput = maxOutput
	seen := map[string]bool{}
	var out []tagObject
	var level []string
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			level = append(level, id)
		}
	}
	for _, id := range ids {
		add(id)
	}
	for depth := 0; len(level) > 0; depth++ {
		if depth == maxTagDepth {
			return nil, fmt.Errorf("a tag names tags more than %d deep", maxTagDepth)
		}
		read := level
		level = nil
		objs, err := g.Objects(ctx, top, "tag", read)
		if err != nil {
			return nil, unread(ctx, g, top, read, err)
		}
		for i, id := range read {
			out = append(out, tagObject{id, objs[i]})
			first, rest, _ := strings.Cut(string(objs[i]), "\n")
			next, ok := strings.CutPrefix(first, "object ")
			if !ok {
				return nil, fmt.Errorf("tag %s names no object the scan can read", id)
			}
			if strings.HasPrefix(rest, "type tag\n") {
				add(next)
			}
		}
	}
	return out, nil
}

// unread names the first of ids that is no tag object that can be read, after a read of them all failed with err.
func unread(ctx context.Context, g gitrun.Git, top string, ids []string, err error) error {
	for _, id := range ids {
		if _, one := g.Objects(ctx, top, "tag", []string{id}); one != nil {
			return fmt.Errorf("%s names no annotated tag that can be read: %w", id, one)
		}
	}
	return fmt.Errorf("the annotated tags cannot be read: %w", err)
}

// objects scans the stored bytes of every commit scope names, and of each of tags, once with each of passes. A reason is why the scan is red. It names a finding by its object and rule
// alone, and passes nothing gitleaks printed on, so no path of the folder is shown.
func (s rulesScan) objects(ctx context.Context, passes, scope []string, tags []tagObject) (reason string) {
	g := s.g
	g.MaxOutput = maxOutput
	res, err := g.Run(ctx, s.top, append([]string{"rev-list"}, scope...)...)
	if err != nil {
		return "git could not list the commits of what is scanned: " + gitrun.Bare(err).Error()
	}
	if res.Code != 0 {
		return "git could not list the commits of what is scanned"
	}
	commits := strings.Fields(string(res.Stdout))
	if len(commits) == 0 && len(tags) == 0 {
		return ""
	}
	dir, err := os.MkdirTemp("", "hatch-secrets-objects-")
	if err != nil {
		return "a copy of the objects cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil && reason == "" {
			reason = "a copy of the objects could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	kinds, reason := s.writeObjects(ctx, g, dir, commits, tags)
	if reason != "" {
		return reason
	}
	if reason := s.saysHeld(ctx); reason != "" {
		return reason
	}
	for _, config := range passes {
		if reason := s.objectsPass(ctx, dir, config, kinds); reason != "" {
			return reason
		}
	}
	return ""
}

// writeObjects writes each commit of commits and each of tags into dir, a file an object, named by its id. It gives
// the kind of each by that name, or why they cannot all be written.
func (s rulesScan) writeObjects(ctx context.Context, g gitrun.Git, dir string, commits []string, tags []tagObject) (map[string]string, string) {
	kinds := map[string]string{}
	put := func(kind, id string, obj []byte) string {
		// git's own tools cut a message at a NUL byte, so what follows one is hidden from whoever reads it there.
		if bytes.IndexByte(obj, 0) >= 0 {
			return fmt.Sprintf("%s %s holds a NUL byte, past which git's own tools show a reader nothing", kind, id)
		}
		kinds[id] = kind
		text := withoutGitIDs(kind, obj)
		files := map[string][]byte{id: padded(text)}
		if len(files[id]) > oneChunk {
			_, parts := pieces(text, lineRoom)
			for i, piece := range parts {
				files[id+pieceMark+strconv.Itoa(i)] = padded(piece)
			}
		}
		for name, file := range files {
			if err := os.WriteFile(filepath.Join(dir, name), file, 0o600); err != nil {
				return "a copy of the objects cannot be made: " + gitrun.Bare(err).Error()
			}
		}
		return ""
	}
	objs, err := g.Objects(ctx, s.top, "commit", commits)
	if err != nil {
		return nil, err.Error()
	}
	for i, id := range commits {
		if reason := put("commit", id, objs[i]); reason != "" {
			return nil, reason
		}
	}
	for _, t := range tags {
		if reason := put("tag", t.id, t.text); reason != "" {
			return nil, reason
		}
	}
	return kinds, ""
}

// gitleaks takes a file whose first chunk carries another file type's mark for a binary one, and ends green without
// reading it, so each object is written after newlines. Read in gitleaks 8.30.1 (h2non/filetype 1.1.3, its matchers):
// those that search a range (the office documents, to 6000 bytes on; matroska and webm, in 4096) and those that follow
// a length inside the file (zstd, the ftyp family) need a magic in the first 16 bytes, which a newline is not. The
// other fixed offsets end at byte 513, but for CD001 at 32769, which is read only in a chunk longer than 32773 bytes.
// So nearPadding passes the near offsets and leaves a short object too short for the far one, and a longer object gets
// farPadding, past it. A finding here names no line, so none moves.
const (
	nearPadding = 1024
	farPadding  = 40_000
	farLength   = 32773
)

// padded is obj after the newlines that keep gitleaks from taking it for another type.
func padded(obj []byte) []byte {
	n := nearPadding
	if n+len(obj) > farLength {
		n = farPadding
	}
	return append(bytes.Repeat([]byte("\n"), n), obj...)
}

// oneChunk is the longest file gitleaks 8.30.1 reads in one chunk. A piece and its padding fit in it, and two
// neighbour pieces share pieceOverlap or more. lineRoom is how much further back a piece may start to start a line, so
// that wrapped encoded text keeps its lines.
const (
	oneChunk     = 100_000
	pieceLength  = oneChunk - farPadding
	pieceOverlap = 16 << 10
	lineRoom     = 4 << 10
	// pieceMark ends the id in a piece's file name, ahead of its number. No id holds it.
	pieceMark = "-"
)

// pieces is text cut into overlapping parts of at most pieceLength bytes, and where in text each starts. A part starts
// at the start of a line where one is at most room bytes back and past the start of the part before it.
func pieces(text []byte, room int) (starts []int, parts [][]byte) {
	for start := 0; ; {
		end := min(start+pieceLength, len(text))
		starts, parts = append(starts, start), append(parts, text[start:end])
		if end == len(text) {
			return starts, parts
		}
		prev := start
		start = end - pieceOverlap
		from := max(prev, start-room)
		if i := bytes.LastIndexByte(text[from:start], '\n'); i >= 0 {
			start = from + i + 1
		}
	}
}

// objectOf is the id of the object a file of the scan shows: the whole of it, or one of its pieces.
func objectOf(path string) string {
	id, _, _ := strings.Cut(filepath.Base(path), pieceMark)
	return id
}

var (
	readLine    = regexp.MustCompile(`(?m)\bscanned ~([0-9]+) bytes`)
	skippedLine = regexp.MustCompile(`(?m)\bskipping [^\n]*\bpath=(\S+)`)
)

// readWhole says whether gitleaks, by its own count, read every byte of the files in dir. It passes over a file for
// more than one reason and ends green each time, saying so only at debug level.
func readWhole(res proc.Result, dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var written int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return false
		}
		written += info.Size()
	}
	counts := readLine.FindAllSubmatch(slices.Concat(res.Stdout, []byte("\n"), res.Stderr), -1)
	return len(counts) == 1 && string(counts[0][1]) == strconv.FormatInt(written, 10)
}

// withoutGitIDs is obj without the object ids git itself writes, its lines kept in number: one rule of gitleaks
// reads any 40 hex digits as a token once its product is named anywhere in the text. Left out are a commit's leading
// tree and parent lines, the object line that opens a mergetag header of one of those parents, and a tag's first
// line, each only as git writes it, with a whole id. Every other line is read as it is.
func withoutGitIDs(kind string, obj []byte) []byte {
	lines := strings.Split(string(obj), "\n")
	// cut takes the id off line i when the line is name and a whole id, and says which.
	cut := func(i int, name string) (string, bool) {
		id, ok := strings.CutPrefix(lines[i], name+" ")
		if !ok || !objectID(id) {
			return "", false
		}
		lines[i] = name
		return id, true
	}
	if kind == "tag" {
		cut(0, "object")
		return []byte(strings.Join(lines, "\n"))
	}
	if _, ok := cut(0, "tree"); !ok {
		return obj
	}
	parents := map[string]bool{}
	i := 1
	for ; i < len(lines); i++ {
		id, ok := cut(i, "parent")
		if !ok {
			break
		}
		parents[id] = true
	}
	// The headers end at the first empty line.
	for ; i < len(lines) && lines[i] != ""; i++ {
		if id, ok := strings.CutPrefix(lines[i], "mergetag object "); ok && parents[id] {
			lines[i] = "mergetag object"
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// annotatedTags is the id of every annotated tag object a ref names.
func annotatedTags(ctx context.Context, g gitrun.Git, top string) ([]string, error) {
	g.MaxOutput = maxOutput
	res, err := g.Run(ctx, top, "for-each-ref", "--format=%(objecttype) %(objectname)")
	if err != nil {
		return nil, fmt.Errorf("git for-each-ref: %w", gitrun.Bare(err))
	}
	if res.Code != 0 {
		return nil, errors.New("git for-each-ref failed")
	}
	var ids []string
	for line := range strings.SplitSeq(string(res.Stdout), "\n") {
		if id, ok := strings.CutPrefix(line, "tag "); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// objectsPass is one gitleaks run over the objects in dir with config ("" for gitleaks's own). No size cap is given,
// so no object is skipped for its size.
func (s rulesScan) objectsPass(ctx context.Context, dir, config string, kinds map[string]string) (reason string) {
	folder, remove, err := reportFolder()
	if err != nil {
		return "a folder for the report of gitleaks cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := remove(); err != nil && reason == "" {
			reason = "the report of gitleaks could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	report := filepath.Join(folder, "report.json")
	args := []string{"dir", "--no-banner", "--no-color", "--redact", "--exit-code", "1", "--ignore-gitleaks-allow", "--report-format", "json", "--report-path", report}
	if config != "" {
		abs, err := filepath.Abs(config)
		if err != nil {
			return "the config path cannot be resolved: " + gitrun.Bare(err).Error()
		}
		args = append(args, "--config", abs)
	}
	run := func(more ...string) (proc.Result, error) {
		return proc.Run(ctx, proc.Cmd{
			Path:      s.bin,
			Args:      slices.Concat(args, more, []string{"."}),
			Dir:       dir,
			Env:       gitenv.Env(proc.Bare()),
			Timeout:   s.timeout,
			MaxOutput: maxOutput,
			Drain:     2 * time.Second,
		})
	}
	res, err := run()
	if err != nil {
		return "gitleaks did not run to its end over the commit and tag objects: " + gitrun.Bare(err).Error()
	}
	if errLine.Match(res.Stderr) || errLine.Match(res.Stdout) {
		return "gitleaks logged an error over the commit and tag objects, so what it read cannot be trusted"
	}
	found, err := readFindings(report)
	if err != nil || (res.Code != 0 && len(found) == 0) {
		return fmt.Sprintf("gitleaks exited %d over the commit and tag objects and no report of it can be read: it failed", res.Code)
	}
	if len(found) > 0 {
		return namedByObject(res.Code, found, kinds)
	}
	if readWhole(res, dir) {
		return traced(run, kinds)
	}
	// A second run, at debug level, is where the file passed over is named; none of its output is shown.
	again, err := run("--log-level", "debug")
	if m := skippedLine.FindSubmatch(again.Stderr); err == nil && m != nil {
		if id := objectOf(string(m[1])); kinds[id] != "" {
			return fmt.Sprintf("gitleaks did not read %s %s, so it is not known to be clean", kinds[id], id)
		}
	}
	return "gitleaks did not read all of the commit and tag objects, so they are not known to be clean"
}

// namedByObject is the red reason for what gitleaks found in the objects, each finding by its rule and object. Each
// finding in a whole object is listed; a piece adds only a rule and object not listed yet.
func namedByObject(code int, found []finding, kinds map[string]string) string {
	var named []string
	listed := map[string]bool{}
	for _, inPiece := range []bool{false, true} {
		for _, f := range found {
			id := objectOf(f.File)
			kind, known := kinds[id]
			if !known {
				return "gitleaks reported a finding in a file that is no object of the scan"
			}
			one := fmt.Sprintf("rule %s in %s %s", plain(f.RuleID), kind, id)
			if (filepath.Base(f.File) != id) != inPiece || (inPiece && listed[one]) {
				continue
			}
			listed[one] = true
			named = append(named, one)
		}
	}
	count := len(named)
	if count > maxNamed {
		named = append(named[:maxNamed], fmt.Sprintf("and %d more", count-maxNamed))
	}
	return fmt.Sprintf("gitleaks exited %d: it found a secret: %d finding(s), named by rule and object, never by value: %s", max(code, 1), count, strings.Join(named, "; "))
}

// readFindings is the JSON report at path, a file this run asked gitleaks to write in a folder of its own.
func readFindings(path string) ([]finding, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the report this run named, in a folder it made
	if err != nil {
		return nil, errors.New("the report cannot be read")
	}
	var found []finding
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, errors.New("the report is not JSON")
	}
	return found, nil
}

// objectID says whether s is a whole object id, in lower-case hex.
func objectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}
