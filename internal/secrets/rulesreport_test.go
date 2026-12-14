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

// A finding in a file that is not one of hatch's own rules-N.txt copies is red: there is no added-lines map for it,
// so it cannot be told from an added line, and a green scan would let it by.
//
// What it costs when this fails: a report that names a file hatch did not write turns a push green.
func TestAFindingInAnUnknownFileIsRed(t *testing.T) {
	t.Parallel()
	report := filepath.Join(t.TempDir(), "report.json")
	body := `[{"File":"/elsewhere/other.txt","StartLine":1,"EndLine":1}]`
	if err := os.WriteFile(report, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	added := map[string]map[int]bool{"rules-1.txt": {1: true}}
	if got := reportReason(report, 1, added); got == "" {
		t.Error("a finding in other.txt, which is none of the copies: green, want red")
	}
	known := `[{"File":"/x/rules-1.txt","StartLine":2,"EndLine":2}]`
	if err := os.WriteFile(report, []byte(known), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reportReason(report, 1, added); got != "" {
		t.Errorf("a finding in a known copy on a line it does not add: red (%s), want green", got)
	}
}

// The report is written inside a folder of its own, never at dir + "-report.json" beside the scan folder: a link or
// a file planted at that old name is neither written through nor read.
//
// What it costs when this fails: another local user on a shared temp folder swaps the report and a red push goes green.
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
		t.Skipf("no symlink here: %v", err)
	}
	config := filepath.Join(t.TempDir(), "gitleaks.toml")
	if err := os.WriteFile(config, []byte("title = \"t\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "path")
	fake := filepath.Join(t.TempDir(), "gitleaks")
	script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --report-path ]; then\n    printf '%s' \"$2\" > '" + seen + "'\n    printf '[]' > \"$2\"\n  fi\n  shift\ndone\nexit 0\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil { //nolint:gosec // G306: a test script that must run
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
	if after, _ := os.ReadFile(target); string(after) != planted { //nolint:gosec // G304: the test's own file
		t.Errorf("the file behind the planted link was written through: %q", after)
	}
	if _, err := os.Stat(filepath.Dir(path)); err == nil {
		t.Errorf("the report folder %q is left behind", filepath.Dir(path))
	}
}
