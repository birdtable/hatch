package secrets

import (
	"os"
	"path/filepath"
	"testing"
)

// A finding in a file that is not one of hatch's own rules-N.txt copies is red: there is no added-lines map for it,
// so it cannot be told from an added line, and a green scan would let it by.
//
// What it costs when this fails: a report that hatch did not write could decide the result.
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
