package leak

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The pin a first push is scanned with is the repository's own, byte for byte.
//
// What it costs when this fails: a first push is scanned by a gitleaks nobody moved with the repository's.
func TestTheEmbeddedPinIsTheToolsPin(t *testing.T) {
	t.Parallel()
	for name, own := range map[string][]byte{"gitleaks.mod": ownMod, "gitleaks.sum": ownSum} {
		tools, err := os.ReadFile(filepath.Join("..", "..", "tools", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(tools, own) {
			t.Errorf("internal/leak/%s differs from tools/%s: copy it", name, name)
		}
	}
}
