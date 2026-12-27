package leak

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// The secrets step of hatch leak passes the cap on: a file over it is named as skipped with its size in bytes and the
// push is refused for it, and a planted fake secret in a file under it still refuses the push.
//
// What it costs when this fails: a secret in a large file passes the pre-push tier unread and unnamed, or a file
// under the cap is no longer scanned.
func TestTheCapIsPassedAndAFileOverItIsNamedWhileOneUnderItStillRefuses(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("a row on the real gitleaks: the release tier runs it") //nolint:forbidigo // like secrets' realGitleaks: the pre-push tier runs -short, and the real gitleaks is the release tier's
	}
	bin := pinnedGitleaks(t)
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	line := "token = ghp_" + hex.EncodeToString(b) + "\n"
	run := func(capMB int, files map[string]string) (int, string, string) {
		dir, refs := push(t, files, "add")
		head, base, _ := strings.Cut(refs, ":")
		var out bytes.Buffer
		r := &runner{ctx: t.Context(), git: openGit(t), top: dir, baseRef: "refs/remotes/origin/main", timeout: time.Minute, capMB: capMB, stdout: &out}
		code, msg := r.scan([]span{{base: base, head: head}}, filepath.Clean(bin))
		return code, msg, out.String()
	}
	over := line + strings.Repeat("x", 2_500_000) + "\n" // at a cap of 1, gitleaks skips a file of 2 MB or more
	under := line + strings.Repeat("x", 1_500_000) + "\n"

	code, msg, out := run(1, map[string]string{"big.txt": over})
	if code != exitRefused || !strings.Contains(msg, "over the cap of 1 MB went unread") || !strings.Contains(out, "skipped, not read by gitleaks: \"big.txt\", "+strconv.Itoa(len(over))+" bytes") {
		t.Errorf("a file over the cap: want refused with the file and its size printed, got exit %d %q:\n%s", code, msg, out)
	}
	code, msg, out = run(1, map[string]string{"mid.txt": under})
	if code != exitRefused || strings.Contains(out, "skipped") || strings.Contains(msg+out, line[len("token = "):len(line)-1]) {
		t.Errorf("a secret in a file under the cap: want refused, not named, never printed; got exit %d %q:\n%s", code, msg, out)
	}
	if code, msg, out = run(0, map[string]string{"big.txt": over}); code != exitRefused || strings.Contains(out, "skipped") {
		t.Errorf("no cap: want refused with nothing skipped, got exit %d %q:\n%s", code, msg, out)
	}
}

// A path that holds a newline is printed quoted, on one line with its size, through hatch leak (finding 2 of
// 7764792618).
//
// What it costs when this fails: the name splits the line, hatch leak keeps the half before the newline without its
// size, and a person reads a skip that does not say how big the file was.
func TestAnOverCapPathWithANewlineIsOneQuotedLineWithItsSize(t *testing.T) {
	t.Parallel()
	// A file system that refuses a newline in a name (windows) gets a right-to-left override instead, which a
	// terminal would also act on, and which %q also escapes: the row runs everywhere and skips nowhere.
	name := "a\nb.txt"
	if err := os.WriteFile(filepath.Join(t.TempDir(), name), nil, 0o600); err != nil {
		name = "a" + string(rune(0x202e)) + "b.txt"
	}
	if testing.Short() {
		t.Skip("a row on the real gitleaks: the release tier runs it") //nolint:forbidigo // like the row above
	}
	bin := pinnedGitleaks(t)
	over := "token = nothing\n" + strings.Repeat("x", 2_500_000) + "\n"
	dir, refs := push(t, map[string]string{name: over}, "add")
	head, base, _ := strings.Cut(refs, ":")
	var out bytes.Buffer
	r := &runner{ctx: t.Context(), git: openGit(t), top: dir, baseRef: "refs/remotes/origin/main", timeout: time.Minute, capMB: 1, stdout: &out}
	if code, msg := r.scan([]span{{base: base, head: head}}, filepath.Clean(bin)); code != exitRefused {
		t.Fatalf("exit %d %q:\n%s", code, msg, &out)
	}
	want := "hatch secrets: skipped, not read by gitleaks: " + strconv.Quote(name) + ", " + strconv.Itoa(len(over)) + " bytes, over the cap of 1 MB\n"
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), name) {
		t.Errorf("want one quoted line %q with its size, got:\n%s", want, &out)
	}
}

// HATCH_MAX_TARGET_MEGABYTES is the cap of hatch leak when no flag names one, so a library on the shim, whose
// push check has a fixed argv, can set 0 (finding 3 of 7764792618).
//
// What it costs when this fails: a library on the shim cannot read a file of 11 MB or more in a push, as the usage
// says a push that must read every file can.
func TestTheCapComesFromTheVariableWhenNoFlagNamesOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		environ []string
		want    int
		ok      bool
	}{
		{"unset", nil, 10, true},
		{"zero", []string{CapVar + "=0"}, 0, true},
		{"five", []string{CapVar + "=5"}, 5, true},
		{"empty", []string{CapVar + "="}, 10, true},
		{"negative", []string{CapVar + "=-1"}, 0, false},
		{"not a number", []string{CapVar + "=big"}, 0, false},
	} {
		got, err := defaultCap(c.environ)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("%s: cap %d, error %v; want %d, ok %v", c.name, got, err, c.want, c.ok)
		}
	}
	// The flag wins over the variable, a bad variable included; with no flag the variable wins over the default.
	for _, c := range []struct {
		name    string
		flagged bool
		flag    int
		environ []string
		want    int
	}{
		{"flag 2 over variable 0", true, 2, []string{CapVar + "=0"}, 2},
		{"flag 0 over variable 5", true, 0, []string{CapVar + "=5"}, 0},
		{"flag over a bad variable", true, 7, []string{CapVar + "=big"}, 7},
		{"variable over default", false, 10, []string{CapVar + "=0"}, 0},
	} {
		if got, err := capFor(c.flagged, c.flag, c.environ); err != nil || got != c.want {
			t.Errorf("%s: cap %d, error %v; want %d", c.name, got, err, c.want)
		}
	}
	var out, errb bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), []string{CapVar + "=big"}, []string{"--names-list-env", "X"}, &out, &errb); code != exitError || !strings.Contains(errb.String(), CapVar) {
		t.Errorf("a variable that is no number: want exit %d naming %s, got %d:\n%s", exitError, CapVar, code, &errb)
	}
}

// pinnedGitleaks builds the gitleaks that tools/gitleaks.mod pins, and names it.
func pinnedGitleaks(t *testing.T) string {
	t.Helper()
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go is not on PATH: %v", err)
	}
	modfile, err := filepath.Abs(filepath.Join("..", "..", "tools", "gitleaks.mod"))
	if err != nil {
		t.Fatalf("the pin's path: %v", err)
	}
	res, err := proc.Run(context.Background(), proc.Cmd{Path: goPath, Args: []string{"tool", "-n", "-modfile=" + modfile, "gitleaks"}, Env: os.Environ(), Timeout: 10 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("go tool could not build the pinned gitleaks: %v\n%s", err, res.Stderr)
	}
	return strings.TrimSpace(string(res.Stdout))
}
