package leak

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dlclark/regexp2"
)

// Every string here the check refuses is put together at run time, so the file holds none of them.
const (
	homeAt    = "/ho" + "me/"
	milestone = "G" + "12"
	bareID    = "D" + "34"
	plan      = "g" + "1.2"
	cmd       = "CM" + "D-"
	label     = "W" + "-14"
)

// Each class and key of patterns.json refuses and passes what the shared check's does.
//
// What it costs when this fails: the push check and the pull request's check disagree on a line.
func TestEachClassAndKeyRefusesAndPasses(t *testing.T) {
	t.Parallel()
	sum := "example.org/m v1.0.0 h1:+" + milestone + "/+" + bareID + "/" + strings.Repeat("a", 33) + "="
	classes := mustClasses(t)
	for _, c := range []struct {
		line   string
		binary bool
		want   []string
	}{
		{homeAt + "a/f", false, []string{"home"}},
		{homeAt + "x/f", false, nil},
		{homeAt + "me/f", false, nil},
		{homeAt + "test/f", false, nil},
		{homeAt + "someone/f", false, nil},
		{"/Us" + "ers/<user>/f", false, nil},
		{"see " + plan, false, []string{"plan"}},
		{"see g12", false, nil},
		{"by " + milestone, false, []string{"milestone"}},
		{"by G201", false, nil},
		{"by G" + "99 and G" + "799 and G" + "800", false, []string{"milestone", "milestone"}},
		{"by " + bareID, false, []string{"bare-decision"}},
		{"by 3D", false, nil},
		{"at U+D" + "800", false, nil},
		{"at CPU+D" + "7", false, []string{"bare-decision"}},
		{"by GM-" + cmd + "1 and OC-" + cmd + "012", false, nil},
		{"by " + cmd + "1 and GM-" + cmd + "2", false, []string{"decision"}},
		{"by fix-" + cmd + "1", false, []string{"decision"}},
		{"ci-" + "lead said", false, []string{"agent"}},
		{"L-hea" + "vy said", false, []string{"agent"}},
		{"ci-runner said", false, nil},
		{sum, false, nil},
		{sum + " more", false, []string{"milestone", "bare-decision"}},
		{"\x01 " + plan + " " + milestone + " " + bareID, true, nil},
		{"\x01 " + milestone, false, []string{"milestone"}},
		{"text " + milestone, true, []string{"milestone"}},
		{"\x01 " + label + " " + cmd + "7", true, nil},
		{"\x01 " + label + " " + cmd + "7", false, []string{"decision", "agent"}},
		{"text " + label + " " + cmd + "7", true, []string{"decision", "agent"}},
		{"\x01 " + label + " ci-" + "lead", true, []string{"agent", "agent"}},
		{cmd + "7 \x01 " + cmd + "12", true, []string{"decision", "decision"}},
	} {
		hs, err := scanAs(classes, c.line, c.binary)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range hs {
			got = append(got, h.cls.name)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q, binary %v: classes %v, want %v", c.line, c.binary, got, c.want)
		}
	}
}

// A patterns file this scanner would read only in part is no patterns file.
//
// What it costs when this fails: a key added to the shared file changes what the pull request's check refuses, and
// the push check goes on without it.
func TestAPatternsKeyTheScannerDoesNotKnowIsAnError(t *testing.T) {
	t.Parallel()
	const class = `{"name":"a","what":"b","pattern":"c"`
	for name, text := range map[string]string{
		"a class key":                 `{"version":1,"classes":[` + class + `,"denyLine":[]}]}`,
		"a class key in another case": `{"version":1,"classes":[` + class + `,"AllowLine":[]}]}`,
		"a top key":                   `{"version":1,"more":1,"classes":[` + class + `}]}`,
		"allowLine with no anchor":    `{"version":1,"classes":[` + class + `,"allowLine":["x"]}]}`,
		"binaryLine with no end":      `{"version":1,"classes":[` + class + `,"binaryLine":["^x\\$"]}]}`,
		"allowLine as no list":        `{"version":1,"classes":[` + class + `,"allowLine":"^x$"}]}`,
	} {
		if _, err := loadClasses([]byte(text)); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

// home lets by the temp folder of runneradmin, under either name, and no other path of that account or of runner.
//
// What it costs when this fails: the push check and the pull request's check disagree on a runner's path.
func TestHomeLetsByTheTempFolderOfRunneradminAlone(t *testing.T) {
	t.Parallel()
	const (
		usersAt = "/Us" + "ers/"
		winAt   = "C:\\Us" + "ers\\"
		twiceAt = "C:\\\\Us" + "ers\\\\"
		admin   = winAt + "runneradmin\\"
		short   = winAt + "RUNNER~1\\"
		temp    = "AppData\\Local\\Temp"
		cache   = "go\\pkg\\mod\\github.com\\fixture\\sample@v1.2.3\\x.go"
	)
	classes := mustClasses(t)
	m, err := newMatcher(classes, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(text string, want int) {
		t.Helper()
		scanned, err := scanAs(classes, text, false)
		if err != nil {
			t.Fatal(err)
		}
		matched, err := scanPiece(context.Background(), []*matcher{m}, text)
		if err != nil {
			t.Fatal(err)
		}
		for name, found := range map[string][]hit{"scan": scanned, "the matcher": matched[0]} {
			if len(found) != want || (len(found) > 0 && found[0].cls.name != "home") {
				t.Errorf("%q: %s finds %d hits, want %d of home", text, name, len(found), want)
			}
		}
	}
	for _, line := range []string{
		homeAt + "runner2/x",
		usersAt + "runner-x/x",
		winAt + "runneradmin.old\\x",
		winAt + "RUNNER~2\\x",
		winAt + "RUNNER~10\\x",
		homeAt + "runner/x",
		usersAt + "runner/x",
		winAt + "runner\\x",
		homeAt + "runner/work/fixture/fixture/x",
		admin + cache,
		short + cache,
		admin + "AppData\\Local\\fixture\\x",
		admin + "AppData\\Roaming\\x",
		admin + temp + "2\\x",
		short + temp + "-x\\x",
		twiceAt + "runneradmin\\\\x",
		admin + temp + "\\x " + admin + cache,
	} {
		check(line, 1)
	}
	for _, line := range []string{
		admin + temp + "\\x",
		twiceAt + "RUNNER~1\\\\AppData\\\\Local\\\\Temp\\\\x",
		admin + temp,
		short + temp,
	} {
		check(line, 0)
		// The folder ends the line, whichever way the line ends.
		check(line+"\nnext", 0)
		check(line+"\r\nnext", 0)
	}
}

// home keeps its literal gate: its lookarounds are cut whole, so the matcher runs it only on a line with a home in it.
//
// What it costs when this fails: home runs on every line, and a large read takes longer.
func TestHomeKeepsItsGate(t *testing.T) {
	t.Parallel()
	for _, c := range mustClasses(t) {
		if c.name != "home" {
			continue
		}
		lits, ok := requiredLiterals(c.src, c.opts&regexp2.IgnoreCase != 0)
		var got []string
		for _, l := range lits {
			got = append(got, l.text)
		}
		slices.Sort(got)
		if got = slices.Compact(got); !ok || !slices.Equal(got, []string{"home", "users"}) {
			t.Errorf("home is gated by %q, %v; want home and users", got, ok)
		}
		return
	}
	t.Error("no class home")
}
