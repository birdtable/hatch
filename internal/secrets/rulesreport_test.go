package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A finding in a file that is not one of hatch's own rules-N copies is red: there is no added-lines map for it,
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
	if got := reportReason(report, 1, added, rulesFile); got == "" {
		t.Error("a finding in other.txt, which is none of the copies: green, want red")
	}
	known := `[{"File":"/x/rules-1.txt","StartLine":2,"EndLine":2}]`
	if err := os.WriteFile(report, []byte(known), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reportReason(report, 1, added, rulesFile); got != "" {
		t.Errorf("a finding in a known copy on a line it does not add: red (%s), want green", got)
	}
}

// A refusal over findings on lines the push adds to the rules file names each finding's rule id and line, and holds
// no byte of a matched value; a finding on a line the push does not add is not named.
//
// What it costs when this fails: a pushed rules file is refused with no word of which rule fired or where, or a
// refusal writes the secret into a log.
func TestARulesFileRefusalNamesEachRuleAndLineAndNoValue(t *testing.T) {
	t.Parallel()
	report := filepath.Join(t.TempDir(), "report.json")
	body := `[{"RuleID":"aws-access-token","File":"/x/rules-1.txt","StartLine":3,"EndLine":3,"Match":"` + plantedOne + `","Secret":"` + plantedOne + `"},` +
		`{"RuleID":"generic-api-key","File":"/x/rules-1.txt","StartLine":9,"EndLine":9,"Match":"key=` + plantedTwo + `","Secret":"` + plantedTwo + `"},` +
		`{"RuleID":"unadded-rule","File":"/x/rules-1.txt","StartLine":5,"EndLine":5,"Match":"m","Secret":"s"}]`
	if err := os.WriteFile(report, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	added := map[string]map[int]bool{"rules-1.txt": {3: true, 9: true}}
	got := reportReason(report, 1, added, rulesFile)
	for _, want := range []string{"rule aws-access-token at " + rulesFile + ":3", "rule generic-api-key at " + rulesFile + ":9"} {
		if !strings.Contains(got, want) {
			t.Errorf("the refusal lacks %q: %s", want, got)
		}
	}
	if strings.Contains(got, "unadded-rule") {
		t.Errorf("the refusal names a finding on a line the push does not add: %s", got)
	}
	for _, value := range []string{plantedOne, plantedTwo} {
		for i := 0; i+6 <= len(value); i++ {
			if strings.Contains(got, value[i:i+6]) {
				t.Errorf("the refusal holds %q, a part of a matched value: %s", value[i:i+6], got)
			}
		}
	}
}
