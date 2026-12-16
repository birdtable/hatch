package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The rows on the real gitleaks are found by reading internal/secrets: a top-level test that names a realGitleaks
// helper is one, and a helper that names it, a test that does not, and a file of another folder are not.
//
// What it costs when this fails: the ci task leaves out a row no job runs, or runs a row twice.
func TestTheRowsOnTheRealGitleaksAreTheTestsThatNameTheHelper(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `package x

import "testing"

func realGitleaksHelper(t *testing.T) string { return "" }

func TestOnTheReal(t *testing.T) { _ = realGitleaksInPush(t) }

func TestOnTheRealTwice(t *testing.T) {
	t.Run("a", func(t *testing.T) { _ = realGitleaks(t) })
	_ = realGitleaks(t)
}

func TestOnTheStandIn(t *testing.T) {}
`
	if err := os.WriteFile(filepath.Join(dir, "a_test.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := realTests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"TestOnTheReal", "TestOnTheRealTwice"}; !slices.Equal(got, want) {
		t.Errorf("rows: got %v, want %v", got, want)
	}
	if _, err := realTests(t.TempDir()); err == nil {
		t.Error("a folder with no such row: nil, want red, so a renamed helper cannot empty the list unseen")
	}
}

// The real folder has the rows the ci task leaves out, among them the row for --ref.
//
// What it costs when this fails: the job of the real gitleaks runs nothing and is green.
func TestTheSecretsFolderHoldsRowsOnTheRealGitleaks(t *testing.T) {
	t.Parallel()
	got, err := realTests(filepath.Join("..", "secrets"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "TestTheRealGitleaksReadsTheHistoryOfOneRef") {
		t.Errorf("rows %v do not hold the row for --ref", got)
	}
}

// The run of the real gitleaks is green only when each row it lists passed and none skipped.
//
// What it costs when this fails: a row that skipped passes a job that checked nothing.
func TestTheRealGitleaksRunIsRedOnASkipOrARowThatDidNotPass(t *testing.T) {
	t.Parallel()
	names := []string{"TestA", "TestAB"}
	pass := "--- PASS: TestA (0.01s)\n--- PASS: TestAB (0.20s)\nok\n"
	if err := gitleaksJudged(pass, names); err != nil {
		t.Errorf("both passed: %v, want nil", err)
	}
	for name, out := range map[string]string{
		"a skip":          pass + "    --- SKIP: TestA/x (0.00s)\n",
		"one ran":         "--- PASS: TestAB (0.20s)\n",
		"a prefix alone":  "--- PASS: TestAB (0.20s)\n--- PASS: TestABC (0.20s)\n",
		"none ran":        "testing: warning: no tests to run\nok\n",
		"a subtest alone": "    --- PASS: TestA/x (0.01s)\n--- PASS: TestAB (0.20s)\n",
	} {
		if err := gitleaksJudged(out, names); err == nil {
			t.Errorf("%s: nil, want red", name)
		}
	}
	if err := gitleaksJudged(pass, nil); err == nil {
		t.Error("no row listed: nil, want red")
	}
}
