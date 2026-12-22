//go:build unix

package secrets

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The report is written inside a folder of its own: a file at the old dir + "-report.json" name is neither written
// through nor read.
//
// What it costs when this fails: a report that is not this run's own decides the scan.
func TestTheReportIsWrittenInAFolderOfItsOwn(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir, err := os.MkdirTemp("", "hatch-secrets-rules-")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "planted.json")
	const planted = `[{"File":"rules-1.txt","StartLine":1,"EndLine":1}]`
	if err := os.WriteFile(target, []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir+"-report.json"); err != nil {
		t.Fatalf("a link cannot be made at the old report name: %v", err)
	}
	config := filepath.Join(t.TempDir(), "gitleaks.toml")
	if err := os.WriteFile(config, []byte("title = \"t\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "path")
	fake := filepath.Join(t.TempDir(), "gitleaks")
	script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --report-path ]; then\n    printf '%s' \"$2\" > '" + seen + "'\n    ls -ld \"$(dirname \"$2\")\" > '" + seen + ".mode'\n    printf '[]' > \"$2\"\n  fi\n  shift\ndone\necho 'INF scanned ~0 bytes' >&2\nexit 0\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	r := rulesScan{bin: fake, timeout: 30 * time.Second, stdout: &out, stderr: &errb}
	added := map[string]map[int]bool{"rules-1.txt": {1: true}}
	if reason := r.pass(context.Background(), dir, config, added); reason != "" {
		t.Fatalf("a scan that reports no finding, with a link planted at the old name: red (%s), want green", reason)
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	path := string(got)
	if path == dir+"-report.json" || filepath.Dir(path) == filepath.Dir(dir) || strings.HasPrefix(path, dir+string(filepath.Separator)) {
		t.Errorf("the report path is %q: want a folder of its own, outside the scan folder and not beside it", path)
	}
	if mode, err := os.ReadFile(seen + ".mode"); err != nil || !strings.HasPrefix(string(mode), "drwx------") {
		t.Errorf("the report folder's listing is %q (%v): want it owner-only, drwx------", mode, err)
	}
	if after, _ := os.ReadFile(target); string(after) != planted {
		t.Errorf("the file behind the planted link was written through: %q", after)
	}
	if _, err := os.Stat(filepath.Dir(path)); err == nil {
		t.Errorf("the report folder %q is left behind", filepath.Dir(path))
	}
}
