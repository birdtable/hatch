package hook

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// gofmtPush is the shim's push of a commit that adds body as b.go, with the stand-in for the other steps and the
// push check's own gofmt. A test that calls it is not parallel.
func gofmtPush(t *testing.T, body string) (int, string) {
	t.Helper()
	tr, _ := shimTree(t, standinCfg{}, releasePin)
	put(t, tr.top, "b.go", body)
	gitT(t, tr.top, "add", "-A")
	gitT(t, tr.top, "commit", "-q", "-m", "go")
	standinCheck(t, tr, time.Minute)
	stood := selfCheck
	selfCheck = func() builtin {
		b := stood()
		b.gofmt = pushCheck().gofmt
		return b
	}
	return shimPush(t, tr, gitOut(t, tr.top, "rev-parse", "HEAD"))
}

// A push of a file gofmt would change is red with its name, and a formatted one is not.
//
// What it costs when this fails: unformatted code is pushed, or a clean push is refused.
func TestTheShimsPushIsRedOnAFileGofmtWouldChange(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	if code, out := gofmtPush(t, "package x\n"); code != exitDone {
		t.Errorf("formatted: exit %d, want 0:\n%s", code, out)
	}
	code, out := gofmtPush(t, "package x\nfunc  f( ) {}\n")
	if code != exitUnformatted || !strings.Contains(out, "b.go\n") || !strings.Contains(out, "gofmt would change 1 files") {
		t.Errorf("misformatted: exit %d, want %d naming b.go:\n%s", code, exitUnformatted, out)
	}
}

// A push of a file gofmt cannot parse is red, though gofmt lists no file for it.
//
// What it costs when this fails: a file that does not compile passes the push check.
func TestTheShimsPushIsRedOnAFileGofmtCannotParse(t *testing.T) { //nolint:paralleltest // standinCheck swaps the package's selfCheck, so the test is not parallel
	code, out := gofmtPush(t, "package x\nfunc {\n")
	if code != exitUnformatted || !strings.Contains(out, "gofmt exited 2") {
		t.Errorf("unparsable: exit %d, want %d and gofmt's exit:\n%s", code, exitUnformatted, out)
	}
}

// With no gofmt on the PATH of its env the step is red.
//
// What it costs when this fails: a machine without gofmt pushes unchecked code in silence.
func TestTheFormatStepIsRedWithNoGofmtOnPath(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	h := &hook{b: pushCheck(), stdout: &out, stderr: &out}
	code := h.gofmt(context.Background(), t.TempDir(), []string{"PATH=" + t.TempDir()})
	if code != exitNoGofmt || !strings.Contains(out.String(), "gofmt not found on PATH") {
		t.Errorf("exit %d, want %d and the word for it:\n%s", code, exitNoGofmt, &out)
	}
}
