package layerscmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/layers"
)

const table = `module: example.com/m
renders:
  doc: docs/layers.md
  lint: .golangci.yml
layers:
  - layer: app
    kind: host
    packages: [internal/app]
    holds: the program
    why: the program is one layer
`

// repo is a folder holding files, by slash path.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, s := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func run(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

const lintFile = "linters:\n  rules:\n    " + layers.BeginMark + "\n    " + layers.EndMark + "\n"

// TestLayersWritesThenCheckIsGreenAndRedOnAnEdit: hatch layers writes the doc and the lint block, --check
// is then green, and red, naming the file, once a written file is edited or removed.
func TestLayersWritesThenCheckIsGreenAndRedOnAnEdit(t *testing.T) {
	dir := repo(t, map[string]string{layers.File: table, ".golangci.yml": lintFile})
	if code, _, _ := run("-C", dir, "--check"); code != exitDiffer {
		t.Fatalf("--check before a write: exit %d, want %d", code, exitDiffer)
	}
	code, out, errOut := run("-C", dir)
	if code != exitOK || !strings.Contains(out, "wrote docs/layers.md") {
		t.Fatalf("write: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	lint, err := os.ReadFile(filepath.Join(dir, ".golangci.yml"))
	if err != nil || !strings.Contains(string(lint), "layer-app:") {
		t.Fatalf("the lint file has no layer rule (%v):\n%s", err, lint)
	}
	if code, out, _ := run("-C", dir, "--check"); code != exitOK || !strings.Contains(out, "2 files match") {
		t.Fatalf("--check after a write: exit %d, %q", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "layers.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = run("-C", dir, "--check")
	if code != exitDiffer || !strings.Contains(out, "layers.md differs") || strings.Contains(out, ".golangci.yml differs") {
		t.Fatalf("--check after an edit: exit %d, %q", code, out)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "docs", "layers.md")); string(got) != "edited\n" {
		t.Error("--check wrote the doc")
	}
	if err := os.Remove(filepath.Join(dir, "docs", "layers.md")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("-C", dir, "--check"); code != exitDiffer {
		t.Fatalf("--check with the doc removed: exit %d", code)
	}
}

// TestLayersJoinsTheLintFileWhenTheTableNamesABase: with lint-base and lint-project the lint file is
// written whole from them.
func TestLayersJoinsTheLintFileWhenTheTableNamesABase(t *testing.T) {
	joined := strings.Replace(table, "  lint: .golangci.yml\n", "  lint: .golangci.yml\n  lint-base: lint/base.yml\n  lint-project: lint/project.yml\n", 1)
	dir := repo(t, map[string]string{
		layers.File:        joined,
		"lint/base.yml":    "rules:\n  # slot layer-rows begin\n  # slot layer-rows end\n  # slot exclusions-generated begin\n  # slot exclusions-generated end\n",
		"lint/project.yml": "",
	})
	if code, _, errOut := run("-C", dir); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	lint, _ := os.ReadFile(filepath.Join(dir, ".golangci.yml"))
	if !strings.Contains(string(lint), "layer-app:") || strings.Contains(string(lint), "# slot") {
		t.Errorf("the joined lint file:\n%s", lint)
	}
}

// TestLayersExitsTwoOnUsageAndOnATableThatDoesNotHold: exit 2 is a usage error, a table that does not
// parse, a render path outside the root, or a lint file without its markers.
func TestLayersExitsTwoOnUsageAndOnATableThatDoesNotHold(t *testing.T) {
	for name, c := range map[string]struct {
		args  []string
		files map[string]string
		want  string
	}{
		"an argument":        {[]string{"extra"}, nil, "usage:"},
		"an unknown flag":    {[]string{"--nope"}, nil, "usage:"},
		"no table":           {nil, map[string]string{}, layers.File},
		"a bad table":        {nil, map[string]string{layers.File: "module: x\n"}, layers.File},
		"a path outside":     {nil, map[string]string{layers.File: strings.Replace(table, "doc: docs/layers.md", "doc: ../layers.md", 1)}, "not a path inside"},
		"an absolute path":   {nil, map[string]string{layers.File: strings.Replace(table, "doc: docs/layers.md", "doc: /tmp/layers.md", 1)}, "not a path inside"},
		"no markers":         {nil, map[string]string{layers.File: table, ".golangci.yml": "linters: {}\n"}, "hatch layers:"},
		"no render is named": {nil, map[string]string{layers.File: strings.Replace(strings.Replace(table, "  doc: docs/layers.md\n", "", 1), "  lint: .golangci.yml\n", "  {}\n", 1)}, "hatch layers:"},
	} {
		t.Run(name, func(t *testing.T) {
			args := c.args
			if c.files != nil {
				args = append([]string{"-C", repo(t, c.files)}, args...)
			}
			code, _, errOut := run(args...)
			if code != exitUsage || !strings.Contains(errOut, c.want) {
				t.Errorf("exit %d, stderr %q; want %d naming %q", code, errOut, exitUsage, c.want)
			}
		})
	}
}
