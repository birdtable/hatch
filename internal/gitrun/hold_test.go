package gitrun

import (
	"slices"
	"testing"
)

// Every git of a scan carries the variable that names no protocol, whatever the version of git: a repository's own
// protocol.<name>.allow outranks a -c protocol.allow, and GIT_NO_LAZY_FETCH is read only by git 2.45 and later.
//
// What it costs when this fails: on git 2.42 to 2.44 a repository that allows the file protocol and names a promisor
// remote's program has the program run by a scan that lacks one of its objects.
func TestEveryGitOfAScanHoldsNoProtocol(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"GIT_ALLOW_PROTOCOL=-", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1"} {
		if !slices.Contains(HoldEnv(), want) {
			t.Errorf("HoldEnv lacks %s: %v", want, HoldEnv())
		}
	}
}
