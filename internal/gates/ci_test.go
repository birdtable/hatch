package main

import (
	"slices"
	"testing"
)

// Linux alone runs the race detector, and every job leaves out the rows that run elsewhere and reaches
// CI_PKGS, or the whole module without it.
//
// What it costs when this fails: test.yml turns go-lib's race job off, so a lost -race leaves every check
// green and no pull request raced.
func TestTheTestJobRacesOnLinuxAlone(t *testing.T) {
	t.Parallel()
	const skip = "-skip=^(TestAListAnotherAccountOwnsIsRefused|TestTheExemptStepTimeOnSixteenMiB|" +
		"TestTheExemptStepTimeOnOneBlobOf6Dot5MB|TestTheExemptStepTimeOnEighteenBlobsOf6Dot5MB|" +
		"TestThePatternsAreTheSharedFilesAtThePinnedCommit|TestTheGoScannerFindsWhatTheSharedCheckFinds)$"
	base := []string{"test", "-json", "-shuffle=on", "-count=1"}
	for _, c := range []struct {
		runner, timeout string
		pkgs, args, env []string
	}{
		{"Linux", "", nil, []string{"-timeout=10m", skip, "-race", "./..."}, []string{"CGO_ENABLED=1"}},
		{"macOS", "7m", []string{"./a", "./b"}, []string{"-timeout=7m", skip, "./a", "./b"}, nil},
		{"Windows", "", nil, []string{"-timeout=10m", skip, "./..."}, nil},
	} {
		args, env := testArgs(c.runner, c.timeout, c.pkgs)
		if want := slices.Concat(base, c.args); !slices.Equal(args, want) {
			t.Errorf("%s: args %q, want %q", c.runner, args, want)
		}
		if !slices.Equal(env, c.env) {
			t.Errorf("%s: env %q, want %q", c.runner, env, c.env)
		}
	}
}
