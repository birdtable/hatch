package budget

import (
	"testing"

	"github.com/birdtable/go-proc/proc"
)

// A tree not read because a descendant outlived the tier names what go-proc says the tree still held:
// each process by pid, image and parent where read, and why it counts. Linux and macOS give no list,
// and their words are as before.
//
// What it costs when this fails: a red "a descendant outlived the tier" on a busy Windows tier names no
// process, and nobody can tell a console host slow to end from a real descendant left running.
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
			`: pid 4120 C:\Windows\System32\conhost.exe, parent 3900 (not-ended)`},
		{"a process read by pid alone, and a failed read", []proc.HeldProcess{{Pid: 77, Why: proc.HeldNotNamed}, {Why: proc.HeldUnread}},
			": pid 77 (not-named); a read of the tree failed (unread)"},
	} {
		if got := heldWords(c.held); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	err := notRead("a descendant outlived the tier%s", heldWords([]proc.HeldProcess{{Pid: 9, Why: proc.HeldNotNamed}}))
	if want := "tree not read: a descendant outlived the tier: pid 9 (not-named)"; err.Error() != want {
		t.Errorf("the message: %q, want %q", err.Error(), want)
	}
}
