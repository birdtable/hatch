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

// rulesText scans the pushed text of a root .gitleaks.toml, one blob of blobs at a time, with each of passes (the
// base's rules) as the config. gitleaks's default allow-list skips a path holding gitleaks.toml unread, so the text
// is written under a neutral name in a folder of its own and read there as a folder of files. A blob that holds a NUL
// byte is red, since gitleaks skips a binary file, and so is one whose [extend] holds more than useDefault, which is
// the file's check as a base. A reason is why the scan is red.
func rulesText(ctx context.Context, g gitrun.Git, top, bin string, passes, blobs []string, timeout time.Duration, stdout, stderr io.Writer) string {
	if len(blobs) == 0 {
		return ""
	}
	dir, err := os.MkdirTemp("", "hatch-secrets-rules-")
	if err != nil {
		return "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
	}
	defer func() { _ = os.RemoveAll(dir) }()
	seen := map[string]bool{}
	for _, oid := range blobs {
		if seen[oid] {
			continue
		}
		seen[oid] = true
		body, err := g.Blob(ctx, top, oid)
		if err != nil {
			return fmt.Sprintf("the pushed %s cannot be read: %v", rulesFile, gitrun.Bare(err))
		}
		if strings.ContainsRune(body, 0) {
			return fmt.Sprintf("the pushed %s holds a NUL byte, which gitleaks reads as a binary file and skips", rulesFile)
		}
		if err := NoExtendPath([]byte(body)); err != nil {
			return fmt.Sprintf("the pushed %s would loosen the rules of the push after it: %v", rulesFile, err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("rules-%d.txt", len(seen))), []byte(body), 0o600); err != nil {
			return "a copy of the pushed rules cannot be made: " + gitrun.Bare(err).Error()
		}
	}
	for _, config := range passes {
		abs, err := filepath.Abs(config)
		if err != nil {
			return "the config path cannot be resolved: " + gitrun.Bare(err).Error()
		}
		res, err := proc.Run(ctx, proc.Cmd{
			Path:      bin,
			Args:      []string{"dir", "--no-banner", "--no-color", "--redact", "--verbose", "--exit-code", "1", "--ignore-gitleaks-allow", "--config", abs, dir},
			Dir:       dir,
			Env:       gitenv.Env(proc.Bare()),
			Timeout:   timeout,
			MaxOutput: maxOutput,
			Drain:     2 * time.Second,
		})
		_, _ = stdout.Write(res.Stdout)
		_, _ = stderr.Write(res.Stderr)
		if err != nil {
			return "gitleaks did not run to its end over the pushed " + rulesFile + ": " + gitrun.Bare(err).Error()
		}
		if res.Code != 0 {
			return fmt.Sprintf("gitleaks exited %d over the pushed %s: it found a secret in it, or failed", res.Code, rulesFile)
		}
		if errLine.Match(res.Stderr) || errLine.Match(res.Stdout) {
			return "gitleaks logged an error and exited 0 over the pushed " + rulesFile + ", so what it read cannot be trusted"
		}
	}
	return ""
}
