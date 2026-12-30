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
		{"text " + milestone, true, nil},
		{"text " + bareID, true, []string{"bare-decision"}},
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

// homeCheck holds a text to want hits of home, read by scan and by the matcher, which runs home only on a line its
// gate lets through.
func homeCheck(t *testing.T) func(text string, want int) {
	t.Helper()
	classes := mustClasses(t)
	m, err := newMatcher(classes, false)
	if err != nil {
		t.Fatal(err)
	}
	return func(text string, want int) {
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
}

// home finds a path that ends at the account name, one with JSON's escaped slashes and a \Users\ path with no
// drive; it lets by the names an example uses, with closing punctuation behind them, and a route under /users/.
//
// What it costs when this fails: the push check and the pull request's check disagree on a path.
func TestHomeFindsAPathThatEndsAtTheName(t *testing.T) {
	t.Parallel()
	const (
		usersAt = "/Us" + "ers/"
		bareAt  = "\\Us" + "ers\\"
		escaped = "\\/ho" + "me\\/"
	)
	check := homeCheck(t)
	for _, line := range []string{
		homeAt + "fixture",
		homeAt + "fixture).",
		homeAt + "me.last,",
		homeAt + "list",
		"C:" + bareAt + "runneradmin",
		bareAt + "fixture",
		bareAt + "fixture\\x",
		"\\\\Us" + "ers\\\\fixture",
		escaped + "fixture",
		"\\/Us" + "ers\\/fixture\\/x",
	} {
		check(line, 1)
	}
	for _, name := range []string{"<name>", "<user>", "user", "you", "User", "$USER", "${HOME}", "...", "..", "someone"} {
		for _, after := range []string{"", ",", ".", ")"} {
			check(homeAt+name+after, 0)
		}
	}
	for _, line := range []string{
		usersAt + "<name>",
		"/us" + "ers/list",
		"GET /us" + "ers/list?page=2",
		"dir" + bareAt + "fixture",
		"https:\\/\\/fixture.example" + escaped + "fixture",
	} {
		check(line, 0)
	}
}

// Each arm of home has a line no other arm finds, and the matcher finds it through the gate.
//
// What it costs when this fails: the gate misses a literal of one arm, and a home path is let out.
func TestEachArmOfHomeIsFoundThroughItsGate(t *testing.T) {
	t.Parallel()
	check := homeCheck(t)
	for _, line := range []string{
		// Under /Users/ or /home/ as written, to the name.
		"/Us" + "ers/fixture",
		homeAt + "fixture",
		// After a drive, Users in any letter case.
		"C:/uS" + "eRs/fixture",
		// Under \Users\ with no drive.
		"\\Us" + "ers\\fixture",
		// The two folders in another letter case, with a separator after the name.
		"/uS" + "eRs/fixture/x",
		"/Ho" + "Me/fixture/x",
		// Git Bash, WSL and Cygwin, also with JSON's escaped slashes.
		"/c/Us" + "ers/fixture",
		"/mnt/c/Us" + "ers/fixture",
		"/cygdrive/c/Us" + "ers/fixture",
		"\\/c\\/Us" + "ers\\/fixture",
		// A share on a server, also with its backslashes doubled.
		"\\\\server\\Us" + "ers\\fixture",
		"\\\\\\\\server\\\\Us" + "ers\\\\fixture",
		// Up from the folder a path is read in.
		"..\\..\\Us" + "ers\\fixture",
		"..\\Us" + "ers\\fixture",
	} {
		check(line, 1)
	}
	for _, line := range []string{
		"/c/Us" + "ers/<name>",
		"/mnt/c/Us" + "ers/someone",
		"/cygdrive/c/Us" + "ers/x",
		"\\\\server\\Us" + "ers\\user",
		"..\\..\\Us" + "ers\\you",
		"/c/Us" + "ers/runneradmin/AppData/Local/Temp/x",
		"/c/us" + "ers/fixture",
		"https://fixture.example/c/Us" + "ers/fixture",
		"..\\Us" + "ers.md",
		"C:\\\\data\\\\Us" + "ers\\\\fixture",
	} {
		check(line, 0)
	}
}

// A lookaround is cut whole, and a pattern whose lookarounds cannot be told apart has no gate.
//
// What it costs when this fails: a gate is made of what a pattern does not have to hold, and the matcher passes a
// line scan refuses.
func TestALookaroundIsCutWhole(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`ab(?![,)\]}>]+(?:x|$))cd`:      `ab(?:)cd`,
		`ab(?!x(y|(z))w)cd`:             `ab(?:)cd`,
		`ab(?=\))cd`:                    `ab(?:)cd`,
		`(?<![\w.-]\\{1,8})(?<=[)(])cd`: `(?:)(?:)cd`,
		`ab[(?!]cd`:                     `ab[(?!]cd`,
		`ab\(?!cd`:                      `ab\(?!cd`,
		`ab(?!x)*cd`:                    `ab(?:)*cd`,
		`ab\\Qcd`:                       `ab\\Qcd`,
	} {
		if got, ok := cutLookarounds(src); !ok || got != want {
			t.Errorf("%q: cut to %q, %v; want %q", src, got, ok, want)
		}
	}
	for _, src := range []string{
		`ab(?!cd`, `ab(?!(c)d`, `ab(?![c)d`, `ab(?!c\)d`, `ab(?![]c)]d)`, `ab(?![[]c)d`, `ab(?!(?#())c)d`,
		`(SECRET(?!\c\)zz)?(?!\c\\))key`,
		`ab\Qcd\E`, `ab\x{63}d`, `ab[ſ]cd`, `x{1,05}`,
	} {
		if got, ok := cutLookarounds(src); ok {
			t.Errorf("%q: cut to %q; want none", src, got)
		}
		if lits, ok := requiredLiterals(src, false); ok {
			t.Errorf("%q: gated by %v; want no gate", src, lits)
		}
	}
	// An escaped backslash before a Q is no \Q.
	if _, ok := requiredLiterals(`ab\\Qcd`, false); !ok {
		t.Error(`ab\\Qcd: no gate; want one`)
	}
	// A count with no leading zero is read alike.
	for _, src := range []string{`ab{0,2}`, `ab{10}`, `ab{1,20}`} {
		if _, ok := requiredLiterals(src, false); !ok {
			t.Errorf("%q: no gate; want one", src)
		}
	}
}

// A line scan refuses by a pattern Go reads differently is refused by the matcher too.
//
// What it costs when this fails: the gate is made of Go's reading, and the matcher lets out what scan refuses.
func TestAPatternReadApartHasNoGate(t *testing.T) {
	t.Parallel()
	const opts = regexp2.ECMAScript | regexp2.IgnoreCase
	for src, line := range map[string]string{
		`ab\Qcd\E`: "abQcdE",
		`abſcd`:    "abſcd",
		`ab{02}`:   "abb",
	} {
		re, err := compile(src, opts)
		if err != nil {
			t.Fatal(err)
		}
		classes := []class{{name: "apart", src: src, re: re, opts: opts}}
		m, err := newMatcher(classes, false)
		if err != nil {
			t.Fatal(err)
		}
		scanned, err := scan(classes, line)
		if err != nil {
			t.Fatal(err)
		}
		matched, err := scanPiece(context.Background(), []*matcher{m}, line)
		if err != nil {
			t.Fatal(err)
		}
		if len(scanned) != 1 || len(matched[0]) != 1 {
			t.Errorf("%q on %q: scan finds %d hits, the matcher %d; want 1 each", src, line, len(scanned), len(matched[0]))
		}
	}
}

// Letters spelled in either case are joined into one literal only when nothing stands between them.
//
// What it costs when this fails: a gate asks for letters in a row that a match need not hold, and a home path is let
// out.
func TestSpelledLettersApartAreNotJoined(t *testing.T) {
	t.Parallel()
	got, ok := requiredLiterals(`[Aa][Bb]x?[Cc]`, false)
	if want := []literal{{"ab", true}}; !ok || !slices.Equal(got, want) {
		t.Errorf("gated by %v, %v; want %v", got, ok, want)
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
	check := homeCheck(t)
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

// home keeps its literal gate: its lookarounds are cut whole and a letter spelled [Ss] is read in either case, so the
// matcher runs it only on a line with home or users in it.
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
			if l.fold {
				l.text += "/i" // found in either case
			}
			got = append(got, l.text)
		}
		slices.Sort(got)
		if got = slices.Compact(got); !ok || !slices.Equal(got, []string{"/Users", "Users", "home", "home/i", "users/i"}) {
			t.Errorf("home is gated by %q, %v; want home and users", got, ok)
		}
		return
	}
	t.Error("no class home")
}
