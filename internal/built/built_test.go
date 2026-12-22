package built

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A Go program is read without running it; anything else is an error, and only a missing one is ErrNotExist.
func TestReadTakesAGoProgramAlone(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if bi, err := Read(self); err != nil || bi.Main.Path != "github.com/birdtable/hatch" {
		t.Fatalf("this test's program: %v, %v", bi, err)
	}
	dir := t.TempDir()
	text := filepath.Join(dir, "text")
	if err := os.WriteFile(text, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{text, dir} {
		if _, err := Read(p); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := Read(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a path that holds nothing: %v", err)
	}
}
