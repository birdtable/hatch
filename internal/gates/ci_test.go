package main

import (
	"slices"
	"testing"
)

// The test job runs go test with the race detector on Linux alone, and says so in its log: the job's summary names
// go-lib.yml's race input, which test.yml turns off, so a reader of the summary alone takes the unit leg for a run
// with no race detector, and reads "race detected during execution of test" as a stray.
//
// What it costs when this fails: a race in a test is read as a flake of a run that has no detector, and is retried.
func TestTheTestJobsRaceDetectorIsOnForLinuxAlone(t *testing.T) {
	t.Parallel()
	for runner, race := range map[string]bool{"Linux": true, "macOS": false, "Windows": false} {
		args, env := ciTestArgs(runner, "15m")
		if got := slices.Contains(args, "-race"); got != race {
			t.Errorf("%s: -race is %v in %v, want %v", runner, got, args, race)
		}
		if got := slices.Contains(env, "CGO_ENABLED=1"); got != race {
			t.Errorf("%s: CGO_ENABLED=1 is %v in %v, want %v (-race needs cgo)", runner, got, env, race)
		}
		for _, want := range []string{"-json", "-shuffle=on", "-count=1", "-timeout=15m"} {
			if !slices.Contains(args, want) {
				t.Errorf("%s: %s is missing from %v", runner, want, args)
			}
		}
	}
}
