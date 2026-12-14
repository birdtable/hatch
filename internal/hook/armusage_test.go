package hook

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/shim"
)

// The usage text of arm says what really runs: the hooks run from the installed copy, and a library's pre-push shim
// runs the hatch its tools/hatch.mod pins, which it refuses when that pin or its sum differs from origin/main's. It
// never says that no branch's code is the check.
//
// What it costs when this fails: an operator believes a branch cannot pick its own check, and trusts a push the
// branch's own pin judged.
func TestArmUsageSaysWhatTheShimRuns(t *testing.T) {
	t.Parallel()
	if strings.Contains(armUsage, "no branch's own code is the check") {
		t.Errorf("arm's usage still says no branch's own code is the check:\n%s", armUsage)
	}
	for _, want := range []string{shim.PinPath, shim.SumPath, "origin/main", "checksum database"} {
		if !strings.Contains(armUsage, want) {
			t.Errorf("arm's usage does not name %q, which the shim's refusal of a differing pin turns on:\n%s", want, armUsage)
		}
	}
	for _, want := range []string{shim.PinPath, "origin/main"} {
		if !strings.Contains(shim.Text, want) {
			t.Errorf("the shim does not name %q, which the usage says it checks", want)
		}
	}
}
