package budget

import (
	"strings"
	"testing"

	"github.com/birdtable/go-proc/proc"
)

// A tree not read because a descendant outlived the tier names what go-proc says the tree still held:
// each process by pid, image (quoted) and parent where read, and why it counts. Linux and macOS give
// no list, and their words are as before.
//
// What it costs when this fails: a red "a descendant outlived the tier" on a busy Windows tier names no
// process, and nobody can tell a console host slow to end from a real descendant left running; or an
// image the tree chose writes a line that reads as hatch's own, or turns hatch's words around.
func TestATreeNotReadNamesWhatTheTreeStillHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		held []proc.HeldProcess
		want string
	}{
		{"no list, as on Linux and macOS", nil, ""},
		{"an empty list", []proc.HeldProcess{}, ": go-proc named no process"},
		{"a console host not ended", []proc.HeldProcess{{Pid: 4120, Image: `C:\Windows\System32\conhost.exe`, Parent: 3900, Why: proc.HeldNotEnded}},
			`: pid 4120 "C:\\Windows\\System32\\conhost.exe", parent 3900 (not-ended)`},
		{"a process read by pid alone, and a failed read", []proc.HeldProcess{{Pid: 77, Why: proc.HeldNotNamed}, {Why: proc.HeldUnread}},
			": pid 77 (not-named); a read of the tree failed (unread)"},
		{"an image holding U+202E", []proc.HeldProcess{{Pid: 5, Image: "C:\\t\\a\u202eexe.txt", Why: proc.HeldNotNamed}},
			`: pid 5 "C:\\t\\a\u202eexe.txt" (not-named)`},
		{"an image holding a newline", []proc.HeldProcess{{Pid: 6, Image: "C:\\t\\x\nhatch budget: release: under", Why: proc.HeldNotNamed}},
			`: pid 6 "C:\\t\\x\nhatch budget: release: under" (not-named)`},
	} {
		if got := heldWords(c.held); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	err := notRead("a descendant outlived the tier%s", heldWords([]proc.HeldProcess{{Pid: 9, Why: proc.HeldNotNamed}}))
	if want := "tree not read: a descendant outlived the tier: pid 9 (not-named)"; err.Error() != want {
		t.Errorf("the message: %q, want %q", err.Error(), want)
	}
	err = notRead("a descendant outlived the tier%s", heldWords([]proc.HeldProcess{
		{Pid: 5, Image: "a\u202eb", Why: proc.HeldNotNamed}, {Pid: 6, Image: "c\nd\re", Why: proc.HeldNotEnded}}))
	if msg := err.Error(); strings.ContainsAny(msg, "\u202e\n\r") {
		t.Errorf("the message holds an image's U+202E, newline or carriage return raw: %q", msg)
	}
}

// The hung line says a process outlived the kill when go-proc says so, and names what it still held;
// when go-proc says none did, it adds nothing, whatever the list holds.
func TestTheHungLineNamesWhatOutlivedTheKill(t *testing.T) {
	held := []proc.HeldProcess{{Pid: 9, Why: proc.HeldNotEnded}}
	for _, row := range []struct {
		name string
		res  proc.Result
		want string
	}{
		{"none left", proc.Result{Held: held}, ""},
		{"left, no list", proc.Result{Left: true}, "; a descendant outlived the kill"},
		{"left and named", proc.Result{Left: true, Held: held}, "; a descendant outlived the kill: pid 9 (not-ended)"},
	} {
		if got := stillAlive(row.res); got != row.want {
			t.Errorf("%s: got %q, want %q", row.name, got, row.want)
		}
	}
}
