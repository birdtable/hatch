package lap

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 22, 3, 0, 0, 0, time.UTC)

// lapRun runs one lap word in dir at the instant t0+at, the clock injected (row 11), and returns its
// exit code and what it printed.
func lapRun(t *testing.T, dir string, at time.Duration, words ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args := words
	if dir != "" {
		args = append([]string{"--dir", dir}, words...)
	}
	code := run(context.Background(), args, func() time.Time { return t0.Add(at) }, &out, &errb)
	return code, out.String(), errb.String()
}

// steps runs each word at its instant, and fails on any exit but 0 or anything said.
func steps(t *testing.T, dir string, ss ...step) {
	t.Helper()
	for _, s := range ss {
		if code, _, errb := lapRun(t, dir, s.at, s.words...); code != 0 || errb != "" {
			t.Fatalf("lap %v = %d, %q; want 0 and nothing said", s.words, code, errb)
		}
	}
}

type step struct {
	at    time.Duration
	words []string
}

func at(d time.Duration, words ...string) step { return step{d, words} }

// members is the report's member lines as "name" or "unfinished:name", in order.
func members(out string) []string {
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		f := strings.Fields(l)
		if strings.Contains(l, "never ended") {
			f[2] = "unfinished:" + f[2]
		}
		names = append(names, f[2])
	}
	return names
}

// TestSlowestFirst (rows 4, 5, 6 and 7): members that begin and end side by side are each timed from
// their own two files, the report lists them slowest first, a member that began and never ended is
// marked with the time it had run, a member that ran twice is its later run, and the head names the
// count and the span.
func TestSlowestFirst(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir,
		at(0, "reset"),
		at(time.Second, "begin", "format"),
		at(time.Second, "begin", "vet-system"),
		at(2*time.Second, "begin", "lint-diff-system"),
		at(3*time.Second, "end", "format"),
		at(9*time.Second, "end", "vet-system"),
		at(12*time.Second, "begin", "tidy"),
		at(12*time.Second, "begin", "vet-system-linux/amd64"),
	)
	code, out, _ := lapRun(t, dir, 14*time.Second, "report")
	if code != 0 {
		t.Fatalf("report = %d", code)
	}
	want := []string{"unfinished:lint-diff-system", "vet-system", "format", "unfinished:tidy", "unfinished:vet-system-linux/amd64"}
	if got := members(out); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the report lists %v, want %v:\n%s", got, want, out)
	}
	if !strings.HasPrefix(out, "lap: 5 members, slowest first; the tier ran 8s from the first begin\n") {
		t.Errorf("the head names the count and the span, first begin to last end:\n%s", out)
	}
	if !strings.Contains(out, "lap:      12s  lint-diff-system  (never ended: red, or killed)\n") {
		t.Errorf("the member with no end is marked with the time it had run:\n%s", out)
	}
}

func TestAMemberThatBeginsAgainIsItsLaterRun(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir,
		at(0, "begin", "a"), at(10*time.Second, "end", "a"),
		at(11*time.Second, "begin", "a"), at(12*time.Second, "end", "a"),
	)
	_, out, _ := lapRun(t, dir, 20*time.Second, "report")
	if !strings.Contains(out, "lap: 1 members") || !strings.Contains(out, "lap:       1s  a\n") {
		t.Errorf("a ran 10 s and then 1 s; the report is the later run:\n%s", out)
	}
	steps(t, dir, at(13*time.Second, "begin", "a"))
	_, out, _ = lapRun(t, dir, 20*time.Second, "report")
	if !strings.Contains(out, "lap:       7s  a  (never ended") {
		t.Errorf("a begun again and not ended is unfinished, from its last begin:\n%s", out)
	}
}

// TestTiesKeepTheOrderTheyBegan (row 4): members of one time keep the order they began, slowest
// time first, which an unstable sort does not keep for this many with these ties.
func TestTiesKeepTheOrderTheyBegan(t *testing.T) {
	var evs []event
	byTime := map[int][]string{}
	for i := range 60 {
		name, secs := fmt.Sprintf("m%02d", i), (i*7)%5
		byTime[secs] = append(byTime[secs], name)
		begin := t0.Add(time.Duration(i) * time.Second).UnixNano()
		evs = append(evs, event{"begin", name, begin}, event{"end", name, begin + int64(secs)*int64(time.Second)})
	}
	slices.SortStableFunc(evs, func(a, b event) int { return cmp.Compare(a.at, b.at) })
	var want []string
	for secs := 4; secs >= 0; secs-- {
		want = append(want, byTime[secs]...)
	}
	out := report(evs, t0.Add(time.Hour))
	if got := strings.Join(members(out), ","); got != strings.Join(want, ",") {
		t.Errorf("got %s\nwant %s", got, strings.Join(want, ","))
	}
}

func TestTheSpanRunsToNowWhenNothingEnded(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir, at(time.Second, "begin", "a"), at(2*time.Second, "begin", "b"))
	_, out, _ := lapRun(t, dir, 7*time.Second, "report")
	if !strings.HasPrefix(out, "lap: 2 members, slowest first; the tier ran 6s from the first begin\n") {
		t.Errorf("with no end, the span is from the first begin to now:\n%s", out)
	}
}

func TestTimesAreRoundedToATenth(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir, at(0, "begin", "a"), at(1249*time.Millisecond, "end", "a"),
		at(0, "begin", "b"), at(1251*time.Millisecond, "end", "b"))
	_, out, _ := lapRun(t, dir, 2*time.Second, "report")
	if !strings.Contains(out, "lap:     1.3s  b\n") || !strings.Contains(out, "lap:     1.2s  a\n") || !strings.Contains(out, "ran 1.3s") {
		t.Errorf("1.249 s is 1.2s and 1.251 s is 1.3s:\n%s", out)
	}
}

func TestALogWithNoMemberPrintsNothing(t *testing.T) {
	dir := t.TempDir()
	if code, out, errb := lapRun(t, dir, 0, "report"); code != 0 || out != "" || errb != "" {
		t.Errorf("no lap folder: %d, %q, %q; want 0 and nothing", code, out, errb)
	}
	steps(t, dir, at(0, "reset"), at(time.Second, "end", "never-begun"))
	if code, out, errb := lapRun(t, dir, 2*time.Second, "report"); code != 0 || out != "" || errb != "" {
		t.Errorf("an end alone: %d, %q, %q; want 0 and nothing", code, out, errb)
	}
}

// TestOneFilePerEventWrittenWhole (row 2): each begin and end is its own file, named for the word and
// the escaped member, holding the instant; a slash, a dot, a colon and an upper case letter are
// escaped, so two members that differ only in case are two files on a case-insensitive system.
func TestOneFilePerEventWrittenWhole(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir, at(time.Second, "begin", "vet-linux/amd64"), at(2*time.Second, "end", "vet-linux/amd64"),
		at(3*time.Second, "begin", "Format"), at(4*time.Second, "begin", "format"), at(5*time.Second, "begin", "a.b:c"))
	want := map[string]time.Duration{
		"begin.vet-linux%2Famd64": time.Second, "end.vet-linux%2Famd64": 2 * time.Second,
		"begin.%46ormat": 3 * time.Second, "begin.format": 4 * time.Second, "begin.a%2Eb%3Ac": 5 * time.Second,
	}
	entries, err := os.ReadDir(filepath.Join(dir, "lap"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Errorf("%d files, want %d: %v", len(entries), len(want), entries)
	}
	for name, d := range want {
		data, err := os.ReadFile(filepath.Join(dir, "lap", name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if string(data) != strconv.FormatInt(t0.Add(d).UnixNano(), 10) {
			t.Errorf("%s holds %q, want the instant in Unix nanoseconds", name, data)
		}
	}
	_, out, _ := lapRun(t, dir, 6*time.Second, "report")
	for _, name := range []string{"vet-linux/amd64", "Format", "format", "a.b:c"} {
		if !strings.Contains(out, "  "+name+"\n") && !strings.Contains(out, "  "+name+"  (never") {
			t.Errorf("the report names %s as begun:\n%s", name, out)
		}
	}
}

// TestResetRemovesEveryLapFile (row 3): reset removes every lap file, leaving the folder empty, and
// an older log that was one file named lap.
func TestResetRemovesEveryLapFile(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir, at(0, "begin", "a"), at(time.Second, "end", "a"), at(0, "reset"))
	entries, err := os.ReadDir(filepath.Join(dir, "lap"))
	if err != nil || len(entries) != 0 {
		t.Errorf("after reset the folder holds %v (%v)", entries, err)
	}
	if _, out, _ := lapRun(t, dir, 2*time.Second, "report"); out != "" {
		t.Errorf("a report after reset: %q", out)
	}

	old := t.TempDir()
	if err := os.WriteFile(filepath.Join(old, "lap"), []byte("begin a 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps(t, old, at(0, "reset"), at(time.Second, "begin", "a"))
	if st, err := os.Stat(filepath.Join(old, "lap")); err != nil || !st.IsDir() {
		t.Errorf("the older log is gone and the folder takes its place: %v, %v", st, err)
	}
}

func TestTheFolderDefaultsToTools(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, ".tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	steps(t, "", at(0, "begin", "a"))
	if _, err := os.Stat(filepath.Join(cwd, ".tools", "lap", "begin.a")); err != nil {
		t.Errorf("with no --dir the lap is in .tools/lap: %v", err)
	}
}

// TestReadsPastAGarbledLine (row 9): a torn or garbled file, a name that is not a lap's, and an end
// with no begin are skipped, and the members around them are still timed.
func TestReadsPastAGarbledLine(t *testing.T) {
	dir := t.TempDir()
	steps(t, dir, at(time.Second, "begin", "a"), at(3*time.Second, "end", "a"),
		at(4*time.Second, "begin", "b"), at(5*time.Second, "end", "b"), at(6*time.Second, "end", "c"))
	for name, body := range map[string]string{
		"begin.torn":     "17642",
		"begin.garbled":  "notanumber",
		"begin.empty":    "",
		"surprise.d":     strconv.FormatInt(t0.UnixNano(), 10),
		"begin.bad%zz":   strconv.FormatInt(t0.UnixNano(), 10),
		"begin.short%2":  strconv.FormatInt(t0.UnixNano(), 10),
		"begin.toolong":  strings.Repeat("9", 40),
		"begin.negative": "-5",
	} {
		if err := os.WriteFile(filepath.Join(dir, "lap", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errb := lapRun(t, dir, 10*time.Second, "report")
	if code != 0 || errb != "" {
		t.Fatalf("report = %d, %q", code, errb)
	}
	if got := strings.Join(members(out), ","); got != "a,b" {
		t.Errorf("the members are a and b, got %s:\n%s", got, out)
	}
	if !strings.Contains(out, "lap: 2 members, slowest first; the tier ran 4s from") || !strings.Contains(out, "lap:       2s  a\n") || !strings.Contains(out, "lap:       1s  b\n") {
		t.Errorf("the two members are timed past the garbled files:\n%s", out)
	}
}

// TestNeverFailsATier (row 10): a folder that is not there, a name with whitespace or a control
// character, and a log that cannot be read (a file named lap where its folder is) all exit 0 and say "not timed"; a missing or unknown word, or the wrong number of
// arguments, is the one usage failure.
func TestNeverFailsATier(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name  string
		dir   string
		words []string
	}{
		{"missing folder", filepath.Join(dir, "missing"), []string{"begin", "x"}},
		{"missing folder report", filepath.Join(dir, "missing"), []string{"report"}},
		{"space", dir, []string{"begin", "a b"}},
		{"tab", dir, []string{"end", "a\tb"}},
		{"empty name", dir, []string{"begin", ""}},
		{"escape", dir, []string{"begin", "a\x1b[31mb"}},
		{"delete", dir, []string{"end", "a\x7fb"}},
	} {
		if code, _, errb := lapRun(t, tc.dir, 0, tc.words...); code != 0 || !strings.HasPrefix(errb, "hatch lap: not timed: ") {
			t.Errorf("%s: %d, %q; want 0 and a note", tc.name, code, errb)
		}
	}
	unreadable := t.TempDir()
	if err := os.WriteFile(filepath.Join(unreadable, "lap"), []byte("an older log"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{{"report"}, {"begin", "a"}} {
		if code, _, errb := lapRun(t, unreadable, 0, words...); code != 0 || !strings.Contains(errb, "not timed") {
			t.Errorf("lap %v on a log that cannot be read: %d, %q; want 0 and a note", words, code, errb)
		}
	}
	for _, words := range [][]string{nil, {"stop"}, {"begin"}, {"end", "a", "b"}, {"reset", "x"}, {"report", "x"}, {"--nope", "report"}} {
		if code, _, _ := lapRun(t, dir, 0, words...); code != exitUsage {
			t.Errorf("lap %q = %d, want the usage code %d", words, code, exitUsage)
		}
	}
}

// TestReadGetsBackWhatMarkWrote: read returns each begin and end mark wrote, by word, name and instant,
// through the folder's own separator, so a step that drops an event is named without going through report.
func TestReadGetsBackWhatMarkWrote(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	want := []event{{"begin", "a", 0}, {"begin", "A.b:c/d", 1}, {"end", "a", 2}}
	for _, e := range want {
		if err := mark(root, e.word, e.name, t0.Add(time.Duration(e.at))); err != nil {
			t.Fatalf("mark %v: %v", e, err)
		}
	}
	got, err := read(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		want[i].at += t0.UnixNano()
	}
	if !slices.Equal(got, want) {
		t.Errorf("read = %v, want %v", got, want)
	}
}

// TestAClockBefore2001IsNotTimed: an instant before 2001 is fewer than 19 digits, so a lap there says
// "not timed" and writes nothing, rather than a file read back as torn.
func TestAClockBefore2001IsNotTimed(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"--dir", dir, "begin", "a"}, func() time.Time { return time.Unix(0, 0) }, &out, &errb)
	if code != 0 || !strings.Contains(errb.String(), "not timed: the clock reads 1970-01-01T00:00:00Z, before 2001") {
		t.Errorf("a 1970 clock: %d, %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "lap")); !os.IsNotExist(err) {
		t.Errorf("a 1970 clock made the lap folder: %v", err)
	}
}

func TestEscapedNamesReadBack(t *testing.T) {
	for _, name := range []string{"a", "vet-system-linux/amd64", "A.b:c%d", "é", "x_y-z"} {
		word, got, ok := parseName(fileName("end", name))
		if !ok || word != "end" || got != name {
			t.Errorf("%q: read back as %q %q %v", name, word, got, ok)
		}
	}
}
