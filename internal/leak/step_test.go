package leak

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

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/secrets"
)

// stepRunner is a runner over dir as Run makes one, with env's values over this process's, the names list of a word
// no test writes unless env names another, and the buffers it writes to.
func stepRunner(t *testing.T, dir string, env []string) (*runner, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("a-word-no-test-writes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environ := append(append(os.Environ(), "NAMES_FILE="+list), named(env)...)
	g, err := gitrun.OpenLogin(time.Minute, gitrun.MaxListing)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	r := &runner{ctx: context.Background(), git: g, environ: environ, stdout: &out, stderr: &errb, timeout: time.Minute,
		baseRef: "refs/remotes/origin/main", rules: value(environ, AllowRulesVar) == "1", capMB: secrets.DefaultMaxTargetMegabytes}
	if r.top, err = g.Top(r.ctx, dir); err != nil {
		t.Fatal(err)
	}
	r.namesList = value(environ, "NAMES_FILE")
	return r, &out, &errb
}

// stepped reads the pushed range as Run does and runs the named steps of the check alone, in Run's order, printing
// what Run prints of each. It is for a test of those steps: the steps before them, and the gitleaks build of the
// secrets step, are not paid for. That Run calls each step is held by the tests that call leak.
// The step table here is a copy of Run's: a step added to Run is added here too.
func stepped(t *testing.T, dir string, steps []string, env ...string) (int, string, string) {
	t.Helper()
	r, out, errb := stepRunner(t, dir, env)
	spans, head, err := r.spans(value(r.environ, RefsVar), r.baseRef, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.first {
		fmt.Fprintln(out, firstNote)
	}
	ran := 0
	for _, step := range []struct {
		name string
		run  func(*runner, []span, string, string) (int, string)
	}{{"exempt", (*runner).exemptRead}, {"hooks", (*runner).hooks}, {"public-text", (*runner).publicText}, {"names", (*runner).names}, {"secrets", (*runner).secrets}} {
		if !slices.Contains(steps, step.name) {
			continue
		}
		ran++
		code, line := step.run(r, spans, head, r.namesList)
		if code != exitOK {
			fmt.Fprintf(errb, "hatch leak: %s: %s\n", step.name, line)
			if code == exitRefused {
				fmt.Fprintf(out, "hatch leak: %s refused\n", step.name)
			}
			return code, out.String(), errb.String()
		}
		fmt.Fprintf(out, "hatch leak: %s ok%s\n", step.name, line)
	}
	if ran != len(steps) {
		t.Fatalf("no such step among %s", strings.Join(steps, ", "))
	}
	return exitOK, out.String(), errb.String()
}

// steppedPush is pushed, over the named steps alone.
func steppedPush(t *testing.T, dir, remote string, steps ...string) (int, string, string) {
	t.Helper()
	if remote == "" {
		remote = strings.Repeat("0", 40)
	}
	return stepped(t, dir, steps, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+remote, "NAMES_FILE="+namesFile(t))
}

// logRead is what scanRange hands headerHits as already found in a commit the log read: nothing, under the two
// headers the log reads. Without it a find on the committer line past the time is never compared with it.
func logRead() map[string]map[string]bool {
	return map[string]map[string]bool{"author": {}, "committer": {}}
}

// headerRead is what each text step's classes find in the headers of the commit object obj: public-text's, then the
// names step's. No object is written and the range is not walked.
func headerRead(t *testing.T, dir, id, obj string) (public, private []string) {
	t.Helper()
	list := namesFile(t)
	r, _, _ := stepRunner(t, dir, []string{"NAMES_FILE=" + list})
	classes, err := loadClasses(patternsJSON)
	if err != nil {
		t.Fatal(err)
	}
	if public, err = r.headerHits(classes, id, []byte(obj), logRead()); err != nil {
		t.Fatal(err)
	}
	if classes, err = loadNames(list, r.top); err != nil {
		t.Fatal(err)
	}
	r.onNames = true
	if private, err = r.headerHits(classes, id, []byte(obj), logRead()); err != nil {
		t.Fatal(err)
	}
	return public, private
}

// found wants headerRead's finds to be those of the step alone, one of them holding want, and no planted text in any.
// With no step, neither finds anything.
func found(t *testing.T, step, want string, public, private []string) {
	t.Helper()
	got, other := public, private
	if step == "names" {
		got, other = private, public
	}
	all := strings.Join(append(slices.Clone(got), other...), "\n")
	switch {
	case step == "" && all != "":
		t.Errorf("want nothing found:\n%s", all)
	case step != "" && !strings.Contains(strings.Join(got, "\n"), want):
		t.Errorf("%s lacks %q:\n%s", step, want, all)
	// A public-text refusal stops the run before names; a names refusal means public-text passed.
	case step == "names" && len(other) != 0:
		t.Errorf("public-text refused first:\n%s", all)
	}
	if strings.Contains(strings.ToLower(all), planted) {
		t.Errorf("a find printed the text:\n%s", all)
	}
}
