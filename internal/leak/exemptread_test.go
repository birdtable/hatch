package leak

import (
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// probeID is the blob id git gives text, in a repository of its own.
func probeID(t *testing.T, text string) string {
	t.Helper()
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	return blobID(t, probe, text)
}
