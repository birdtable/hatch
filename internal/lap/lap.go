// Package lap times each member of a tier by its wall clock and lists them slowest first when the
// tier ends. A lap is a note, never a check: it cannot fail a tier.
//
// Built on: go-files' write, which makes each lap file whole by an atomic replace, and confine,
// which reads one without following a link, both beneath an os.Root.
// Adds: one small file a begin or an end, named for the word and the member, holding the instant in
// Unix nanoseconds, so members that begin and end side by side never share a file and nothing is
// appended to; a report of each member's wall time, slowest first, a member that never ended
// marked; and every failure to time said on stderr, with exit 0.
// Configured by: the caller. The folder, the word and the member's name are its flag and
// arguments; the clock is injected for tests.
package lap

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-files/write"
)

const (
	exitGreen = 0
	exitUsage = 2
)

// folder is the folder of lap files beneath --dir; an older log was one file of this name.
const folder = "lap"

const usage = `usage: hatch lap [--dir <folder>] reset | begin <name> | end <name> | report

Times each member of a tier by its wall clock. A tier's first command is "lap reset", each member's
first is "lap begin <name>" and its last, red or green, "lap end <name>", and the tier's last, red
or green, is "lap report", which lists each member's wall time slowest first. The laps are kept in
<folder>/lap (--dir is .tools by default), one file a begin or an end.

A lap never fails a tier: a folder that is not there, a name with whitespace or a control character,
a clock before 2001, or a log that cannot be read or written is said on stderr as "not timed: ..." and exits 0.

Exit codes:
  0  timed, or not timed and said so
  2  a missing or unknown word, or the wrong number of arguments
`

// Run is `hatch lap <args>`. ctx is taken as every command's is, and not read: a lap is a few small
// file operations, none of which waits.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, time.Now, stdout, stderr)
}

func run(_ context.Context, args []string, now func() time.Time, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("hatch lap", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", ".tools", "the folder the laps are kept in")
	if err := fl.Parse(args); err != nil || fl.NArg() == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	word, rest := fl.Arg(0), fl.Args()[1:]
	switch {
	case (word == "begin" || word == "end") && len(rest) == 1:
	case (word == "reset" || word == "report") && len(rest) == 0:
	default:
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	notTimed := func(err error) int {
		fmt.Fprintf(stderr, "hatch lap: not timed: %v\n", err)
		return exitGreen
	}
	if word == "begin" || word == "end" {
		if rest[0] == "" || strings.ContainsFunc(rest[0], func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return notTimed(errors.New("a member's name is not empty and holds no whitespace and no control character"))
		}
	}
	// A folder that is not there is a tier with no tools: nothing to time, and no failure.
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return notTimed(err)
	}
	defer root.Close()
	switch word {
	case "reset":
		err = reset(root)
	case "begin", "end":
		err = mark(root, word, rest[0], now())
	case "report":
		var evs []event
		if evs, err = read(root); err == nil {
			fmt.Fprint(stdout, report(evs, now()))
		}
	}
	if err != nil {
		return notTimed(err)
	}
	return exitGreen
}

// fileName is a lap file's name: the word, a dot, and the member's name with every byte but a
// lowercase ASCII letter, a digit, - and _ escaped as %XX. A slash, a dot, a colon and an upper
// case letter are escaped, so the name is one file on every system, two members never fold into one
// file on a case-insensitive one, and the first dot ends the word.
func fileName(word, name string) string {
	var b strings.Builder
	b.WriteString(word + ".")
	for i := 0; i < len(name); i++ {
		c := name[i]
		if 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// parseName reads a lap file's name back to its word and member, false when it is not one.
func parseName(file string) (word, name string, ok bool) {
	word, esc, ok := strings.Cut(file, ".")
	if !ok || (word != "begin" && word != "end") || esc == "" {
		return "", "", false
	}
	var b strings.Builder
	for i := 0; i < len(esc); i++ {
		if esc[i] != '%' {
			b.WriteByte(esc[i])
			continue
		}
		if i+2 >= len(esc) {
			return "", "", false
		}
		v, err := strconv.ParseUint(esc[i+1:i+3], 16, 8)
		if err != nil {
			return "", "", false
		}
		b.WriteByte(byte(v))
		i += 2
	}
	return word, b.String(), true
}

// mark writes one begin or end, whole, by an atomic replace.
func mark(root *os.Root, word, name string, at time.Time) error {
	// An instant is 19 digits, from 2001 on; a clock before that would write a time read back as torn.
	if at.UnixNano() < 1e18 {
		return fmt.Errorf("the clock reads %s, before 2001, a time a lap cannot hold", at.UTC().Format(time.RFC3339))
	}
	if err := root.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	return write.FileIn(root, inFolder(fileName(word, name)), []byte(strconv.FormatInt(at.UnixNano(), 10)))
}

// reset removes every file of the lap folder, folders left, and an older log that was one file named lap, so the tier starts
// with no member timed.
func reset(root *os.Root) error {
	st, err := root.Lstat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return root.Remove(folder)
	}
	entries, err := fs.ReadDir(root.FS(), folder)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := root.Remove(inFolder(e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// inFolder is the name of the lap file f beneath the root, in the system's own separator: confine.Open
// refuses a name filepath.Clean would change, and on Windows it changes a slash.
func inFolder(f string) string { return filepath.Join(folder, f) }

// event is one begin or end read back.
type event struct {
	word, name string
	at         int64
}

// read reads the lap files in the order of their instants. A file whose name is not a lap's, or
// whose bytes are not an instant (a torn or garbled file), is left out: a lap is a note.
func read(root *os.Root) ([]event, error) {
	// The folder is stated first: on Windows a read of a file as a folder is ErrNotExist, which would
	// pass a file named lap as no log.
	st, err := root.Lstat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", folder)
	}
	entries, err := fs.ReadDir(root.FS(), folder)
	if err != nil {
		return nil, err
	}
	var evs []event
	for _, e := range entries {
		word, name, ok := parseName(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		at, ok := instant(root, inFolder(e.Name()))
		if !ok {
			continue
		}
		evs = append(evs, event{word, name, at})
	}
	slices.SortStableFunc(evs, func(a, b event) int { return cmp.Compare(a.at, b.at) })
	return evs, nil
}

// instant reads a lap file's Unix nanoseconds, false when it holds anything else. An instant from
// 2001 to 2286 is 19 digits, and a file of fewer is a torn write, never a time.
func instant(root *os.Root, name string) (int64, bool) {
	f, err := confine.Open(root, name, os.O_RDONLY, 0)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 32))
	if err != nil {
		return 0, false
	}
	text := strings.TrimSpace(string(data))
	if len(text) != 19 || strings.ContainsFunc(text, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, false
	}
	at, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, false
	}
	return at, true
}

// times are what the events say: when each member began and ended, the members in the order they
// began, and the first begin and the last end. A member has one begin file and one end file, so a
// member that begins again replaces its begin, its earlier end sorts before it and is dropped, and
// it counts as its later run.
type times struct {
	begun, ended map[string]int64
	order        []string
	first, last  int64
}

func tally(evs []event) times {
	t := times{begun: map[string]int64{}, ended: map[string]int64{}}
	for _, e := range evs {
		_, began := t.begun[e.name]
		switch {
		case e.word == "begin":
			if !began {
				t.order = append(t.order, e.name)
			}
			t.begun[e.name] = e.at
			if t.first == 0 || e.at < t.first {
				t.first = e.at
			}
		case e.word == "end" && began:
			t.ended[e.name] = e.at
			t.last = max(t.last, e.at)
		}
	}
	return t
}

// lapTime is one member's wall time, and whether it ended.
type lapTime struct {
	name     string
	ran      time.Duration
	finished bool
}

// report is what `lap report` prints: a head with the member count and the tier's span, from the
// first begin to the last end (or to now, when nothing ended), then each member's wall time slowest
// first, in a stable sort, a member that never ended marked with the time it had run. It prints
// nothing when no member began.
func report(evs []event, now time.Time) string {
	t := tally(evs)
	if len(t.order) == 0 {
		return ""
	}
	laps := make([]lapTime, 0, len(t.order))
	for _, name := range t.order {
		l := lapTime{name: name, ran: max(0, now.Sub(time.Unix(0, t.begun[name])))}
		if end, ok := t.ended[name]; ok {
			l.ran, l.finished = time.Duration(end-t.begun[name]), true
		}
		laps = append(laps, l)
	}
	slices.SortStableFunc(laps, func(a, b lapTime) int { return cmp.Compare(b.ran, a.ran) })
	if t.last == 0 {
		t.last = now.UnixNano()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "lap: %d members, slowest first; the tier ran %s from the first begin\n", len(laps), round(time.Duration(t.last-t.first)))
	for _, l := range laps {
		note := ""
		if !l.finished {
			note = "  (never ended: red, or killed)"
		}
		fmt.Fprintf(&b, "lap: %8s  %s%s\n", round(l.ran), l.name, note)
	}
	return b.String()
}

// round shows a time to a tenth of a second, which is what a member's wall time is good to.
func round(d time.Duration) string { return d.Round(100 * time.Millisecond).String() }
