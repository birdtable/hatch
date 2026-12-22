package secrets

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/testgit"
)

// Where the pinned gitleaks cuts a file with no blank line: its first chunk, and a later one. Each test below probes
// the cut it uses, so a gitleaks with another chunk size turns it red.
const (
	firstCut = 125_000
	laterCut = 153_672
)

// longRepo is a repository, its first commit and what a test needs to make commits and tags of any text on it.
type longRepo struct {
	dir, base, bin string
	heads          map[string]string
}

func newLongRepo(t *testing.T) longRepo {
	t.Helper()
	bin := realGitleaksInPush(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", base+"^{tree}"))
	const who = "T <t@example.invalid> 1 +0000\n"
	return longRepo{dir, base, bin, map[string]string{
		"commit": "tree " + tree + "\nparent " + base + "\nauthor " + who + "committer " + who + "\n",
		"tag":    "object " + base + "\ntype commit\ntag v\ntagger " + who + "\n",
	}}
}

// scan makes the object of kind with message, scans it and returns its id, the exit code and the output.
func (r longRepo) scan(t *testing.T, kind, message string) (string, int, string) {
	t.Helper()
	write(t, r.dir, ".git/made-object", r.heads[kind]+message)
	id := strings.TrimSpace(testgit.Out(t, r.dir, "hash-object", "-t", kind, "-w", "--literally", ".git/made-object"))
	args := []string{"--gitleaks", r.bin, "--dir", r.dir, "--range", r.base + ".." + id}
	if kind == "tag" {
		args = []string{"--gitleaks", r.bin, "--dir", r.dir, "--range", r.base + ".." + r.base, "--tag", id}
	}
	code, stdout, stderr := runSecrets(t, args...)
	return id, code, stdout + stderr
}

// message is one whose byte at is byte offset of the file the scan writes for the whole object: lines with no blank
// one among them, then before, then after, then lines again to 250,000 bytes.
func (r longRepo) message(kind string, offset int, text string) string {
	n := offset - farPadding - len(withoutGitIDs(kind, []byte(r.heads[kind])))
	line := "some plain words here\n"
	lines := strings.Repeat(line, 250_000/len(line))
	return lines[:n-1] + " " + text + "\n" + lines[:250_000-n]
}

// missedWhole says whether the pinned gitleaks finds nothing in the whole object alone, written as the scan writes it.
func (r longRepo) missedWhole(t *testing.T, kind, message string) bool {
	t.Helper()
	return missedBy(t, r.bin, padded(withoutGitIDs(kind, []byte(r.heads[kind]+message))))
}

// missedBy says whether the gitleaks at bin finds nothing in file, read alone.
func missedBy(t *testing.T, bin string, file []byte) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "whole"), file, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := proc.Run(context.Background(), proc.Cmd{Path: bin, Args: []string{"dir", "--no-banner", "--redact", "--exit-code", "1", "."}, Dir: dir, Env: gitenv.Env(proc.Bare()), Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Code > 1 {
		t.Fatalf("gitleaks exited %d:\n%s", res.Code, res.Stderr)
	}
	return res.Code == 0
}

// A token across a cut gitleaks makes in a long commit or tag, at the first cut and at a later one, is found.
//
// What it costs when this fails: a push publishes a token written into a long message, and the scan says it found none.
func TestASecretAcrossACutOfALongObjectIsFound(t *testing.T) {
	t.Parallel()
	r := newLongRepo(t)
	secret := tokenForTest(t)
	for _, kind := range []string{"commit", "tag"} {
		for _, cut := range []int{firstCut, laterCut} {
			message := r.message(kind, cut-len(secret)/2, secret)
			if !r.missedWhole(t, kind, message) {
				t.Errorf("%s, cut %d: gitleaks finds the token in the whole object, so it does not cut there", kind, cut)
			}
			id, code, all := r.scan(t, kind, message)
			if code != 1 || !strings.Contains(all, "rule github-pat in "+kind+" "+id) || strings.Contains(all, secret) {
				t.Errorf("%s, cut %d: exit %d, want 1 naming it and no token:\n%s", kind, cut, code, all)
			}
		}
	}
}

// A match that holds a blank line, at which gitleaks ends its first chunk, is found.
//
// What it costs when this fails: an encrypted key in a long message is published.
func TestAMatchThatHoldsABlankLineAtACutIsFound(t *testing.T) {
	t.Parallel()
	r := newLongRepo(t)
	// Made up and put together at run time.
	const kindOfKey = "RSA PRIVATE" + " KEY-----"
	body := strings.Repeat(plant(t)+plant(t)+"\n", 8)
	key := "-----BEGIN " + kindOfKey + "\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,00112233445566778899AABBCCDDEEFF\n\n" + body + "-----END " + kindOfKey
	message := r.message("commit", 110_000-60, "\n"+key)
	if !r.missedWhole(t, "commit", message) {
		t.Error("gitleaks finds the key in the whole object, so it does not cut at its blank line")
	}
	id, code, all := r.scan(t, "commit", message)
	if code != 1 || !strings.Contains(all, "rule private-key in commit "+id) || strings.Contains(all, body[:40]) {
		t.Errorf("exit %d, want 1 naming the commit and no key:\n%s", code, all)
	}
}

// A long object with nothing in it is green, and one finding seen in the whole and in two pieces is said once.
//
// What it costs when this fails: a clean long message is refused, or one secret is reported as several.
func TestALongObjectIsGreenWhenCleanAndSaysAFindingOnce(t *testing.T) {
	t.Parallel()
	r := newLongRepo(t)
	secret := tokenForTest(t)
	if _, code, all := r.scan(t, "commit", r.message("commit", 90_000, "nothing")); code != 0 {
		t.Errorf("clean: exit %d, want 0:\n%s", code, all)
	}
	// Byte 50,000 of the object lies in the overlap of the first two pieces.
	id, code, all := r.scan(t, "commit", r.message("commit", farPadding+50_000, secret))
	if code != 1 || strings.Count(all, "rule github-pat in commit "+id) != 1 || !strings.Contains(all, " 1 finding(s)") {
		t.Errorf("exit %d, want 1 naming the commit once:\n%s", code, all)
	}
}

// Two tokens of one rule in a short object are two findings.
//
// What it costs when this fails: whoever removes the one they are told of pushes the other.
func TestTwoTokensOfOneRuleInAShortObjectAreTwoFindings(t *testing.T) {
	t.Parallel()
	r := newLongRepo(t)
	first, second := tokenForTest(t), tokenForTest(t)
	id, code, all := r.scan(t, "commit", "token = "+first+"\nother = "+second+"\n")
	if code != 1 || strings.Count(all, "rule github-pat in commit "+id) != 2 || !strings.Contains(all, " 2 finding(s)") {
		t.Errorf("exit %d, want 1 naming the commit twice:\n%s", code, all)
	}
}

// A short object is one file. A long one is the whole, and beside it pieces that gitleaks reads in one chunk each:
// each padded as an object is, together all of it, two neighbours sharing 16 KiB or more, and a piece starting at the
// start of a line where one lies near.
//
// What it costs when this fails: a part of a long object is in no file, or a cut falls inside a match again.
func TestTheFilesOfALongObject(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	tree := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD^{tree}"))
	g, err := gitrun.Open(time.Minute, maxOutput)
	if err != nil {
		t.Fatal(err)
	}
	var lines, words strings.Builder
	for i := 0; lines.Len() < 200_000; i++ {
		fmt.Fprintf(&lines, "line %07d of words\n", i)
		fmt.Fprintf(&words, "word %07d in a row ", i)
	}
	for name, message := range map[string]string{"short": "short\n", "lines": lines.String(), "one line": words.String() + "\n"} {
		write(t, dir, ".git/message", message)
		id := strings.TrimSpace(testgit.Out(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit-tree", tree, "-F", ".git/message"))
		out := t.TempDir()
		if _, reason := (rulesScan{g: g, top: dir}).writeObjects(t.Context(), g, out, []string{id}, nil); reason != "" {
			t.Fatal(reason)
		}
		entries, err := os.ReadDir(out)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := g.Objects(t.Context(), dir, "commit", []string{id})
		if err != nil {
			t.Fatal(err)
		}
		obj := withoutGitIDs("commit", raw[0])
		whole, err := os.ReadFile(filepath.Join(out, id))
		if err != nil || !bytes.Equal(whole, padded(obj)) {
			t.Fatalf("%s: the whole object is not written as one: %v", name, err)
		}
		if name == "short" {
			if len(entries) != 1 {
				t.Errorf("%s: %d files, want 1", name, len(entries))
			}
			continue
		}
		var starts, ends []int
		for _, e := range entries {
			if e.Name() == id {
				continue
			}
			file, err := os.ReadFile(filepath.Join(out, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			piece := bytes.TrimLeft(file, "\n")
			at := bytes.Index(obj, piece)
			if len(file) > 100_000 || at < 0 || !bytes.Equal(file, padded(obj[at:at+len(piece)])) {
				t.Fatalf("%s: %s is no padded piece of the object of at most 100000 bytes: %d bytes", name, e.Name(), len(file))
			}
			starts, ends = append(starts, at), append(ends, at+len(piece))
		}
		slices.Sort(starts)
		slices.Sort(ends)
		if len(starts) < 2 || starts[0] != 0 || ends[len(ends)-1] != len(obj) {
			t.Fatalf("%s: pieces from %v to %v do not cover %d bytes", name, starts, ends, len(obj))
		}
		for i := 1; i < len(starts); i++ {
			if shared := ends[i-1] - starts[i]; shared < 16<<10 {
				t.Errorf("%s: two neighbours share %d bytes, want 16384 or more", name, shared)
			}
			if name == "lines" && obj[starts[i]-1] != '\n' {
				t.Errorf("%s: a piece starts inside a line, at byte %d", name, starts[i])
			}
		}
	}
}
