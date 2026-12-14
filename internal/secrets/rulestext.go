package secrets

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
)

// rulesScan scans the pushed text of a root .gitleaks.toml. gitleaks's default allow-list skips a path holding
// gitleaks.toml unread, so each text is written under a neutral name in a folder of its own and read there.
type rulesScan struct {
	g              gitrun.Git
	top, bin       string
	timeout        time.Duration
	stdout, stderr io.Writer
}

// run scans each blob of blobs with each of passes (the base's rules) as the config. A blob that holds a NUL byte is
// red, since gitleaks skips a binary file, and so is one whose [extend] holds more than useDefault, which is the
// file's check as a base. A reason is why the scan is red.
func (r rulesScan) run(ctx context.Context, passes []string, blobs []rulesChange) (reason string) {
	if len(blobs) == 0 {
		return ""
	}
	dir, err := os.MkdirTemp("", "hatch-secrets-rules-")
	if err != nil {
		return "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil && reason == "" {
			reason = "a copy of the pushed rules could not be removed: " + gitrun.Bare(err).Error()
		}
	}()
	if reason := r.write(ctx, dir, blobs); reason != "" {
		return reason
	}
	for _, config := range passes {
		if reason := r.pass(ctx, dir, config); reason != "" {
			return reason
		}
	}
	return ""
}

// rulesChange is one change of the root rules file: the blob it leaves and the blobs it came from (one per parent,
// the zero oid for an addition).
type rulesChange struct {
	blob string
	olds []string
}

// zeroOID is the blob git names for a side that has no file.
func zeroOID(oid string) bool { return strings.Trim(oid, "0") == "" }

// added is the lines of body that no blob of olds holds. A line already in the base was accepted there, and
// scanning it again would refuse a config for a key-shaped line it already names; a line a
// push adds or changes is read whole.
func (r rulesScan) added(ctx context.Context, body string, olds []string) (string, error) {
	have := map[string]bool{}
	for _, oid := range olds {
		if zeroOID(oid) {
			continue
		}
		old, err := r.g.Blob(ctx, r.top, oid)
		if err != nil {
			return "", fmt.Errorf("read blob %s: %w", oid, err)
		}
		for line := range strings.SplitSeq(old, "\n") {
			have[line] = true
		}
	}
	var out strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if !have[line] {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return out.String(), nil
}

// write puts the added lines of each distinct change of blobs in dir as rules-N.txt, or says why it cannot be
// scanned. The whole blob is still checked for a NUL byte and a loosened [extend].
func (r rulesScan) write(ctx context.Context, dir string, blobs []rulesChange) string {
	seen := map[string]bool{}
	for _, change := range blobs {
		key := change.blob + " " + strings.Join(change.olds, " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		body, err := r.g.Blob(ctx, r.top, change.blob)
		if err != nil {
			return fmt.Sprintf("the pushed %s cannot be read: %v", rulesFile, gitrun.Bare(err))
		}
		if strings.ContainsRune(body, 0) {
			return fmt.Sprintf("the pushed %s holds a NUL byte, which gitleaks reads as a binary file and skips", rulesFile)
		}
		if err := NoExtendPath([]byte(body)); err != nil {
			return fmt.Sprintf("the pushed %s would loosen the rules of the push after it: %v", rulesFile, err)
		}
		lines, err := r.added(ctx, body, change.olds)
		if err != nil {
			return fmt.Sprintf("the base's %s cannot be read: %v", rulesFile, gitrun.Bare(err))
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("rules-%d.txt", len(seen))), []byte(lines), 0o600); err != nil {
			return "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
		}
	}
	return ""
}

// pass is one gitleaks run over dir with config.
func (r rulesScan) pass(ctx context.Context, dir, config string) string {
	abs, err := filepath.Abs(config)
	if err != nil {
		return "the config path cannot be resolved: " + gitrun.Bare(err).Error()
	}
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      r.bin,
		Args:      []string{"dir", "--no-banner", "--no-color", "--redact", "--verbose", "--exit-code", "1", "--ignore-gitleaks-allow", "--config", abs, dir},
		Dir:       dir,
		Env:       gitenv.Env(proc.Bare()),
		Timeout:   r.timeout,
		MaxOutput: maxOutput,
		Drain:     2 * time.Second,
	})
	if _, werr := r.stdout.Write(res.Stdout); werr != nil {
		return "the output of gitleaks cannot be written: " + werr.Error()
	}
	if _, werr := r.stderr.Write(res.Stderr); werr != nil {
		return "the output of gitleaks cannot be written: " + werr.Error()
	}
	if err != nil {
		return "gitleaks did not run to its end over the pushed " + rulesFile + ": " + gitrun.Bare(err).Error()
	}
	if res.Code != 0 {
		return fmt.Sprintf("gitleaks exited %d over the pushed %s: it found a secret in it, or failed", res.Code, rulesFile)
	}
	if errLine.Match(res.Stderr) || errLine.Match(res.Stdout) {
		return "gitleaks logged an error and exited 0 over the pushed " + rulesFile + ", so what it read cannot be trusted"
	}
	return ""
}
