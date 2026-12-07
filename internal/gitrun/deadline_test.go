package gitrun

import (
	"testing"
	"time"
)

// A checkout has 10 seconds at least and 15 minutes at most, whatever the
// command's --timeout.
func TestTheCheckoutDeadlineIsHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ limit, want time.Duration }{
		{0, 10 * time.Second},
		{time.Second, 10 * time.Second},
		{time.Minute, time.Minute},
		{time.Hour, 15 * time.Minute},
	} {
		if got := checkoutDeadline(c.limit); got != c.want {
			t.Errorf("a limit of %v: %v, want %v", c.limit, got, c.want)
		}
	}
}
