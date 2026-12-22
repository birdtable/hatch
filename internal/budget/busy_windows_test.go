//go:build windows

package budget

import (
	"strings"
	"testing"
)

// On Windows the budget reads the real busy CPUs for a tier over its limit and prints them. The verdict is
// the machine's, so the row holds the reading's lines and no exit code.
func TestTheRealBusyReadIsUsedAndPrinted(t *testing.T) {
	t.Parallel()
	before, err := BusySample(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, out, errb := over(t, HostLoad, hostBusy, "--busy-share", "0.9", "--loaded-when", "end", "--busy-before", before)
	t.Logf("sampled %s\nstdout: %s\nstderr: %s", before, out, errb)
	for _, s := range []string{"CPUs busy before the tier\n", "CPUs busy after the tier\n"} {
		if !strings.Contains(out, s) {
			t.Fatalf("stdout lacks %q:\n%s", s, out)
		}
	}
}
