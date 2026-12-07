//go:build unix

package start

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program that is there and may not be run is not reported as missing.
func TestAProgramThatIsNotExecutableSaysSo(t *testing.T) {
	program := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := Run(t.Context(), []string{"--runs", "1", "--best-max", "1s", "--", program}, &out, &errs)
	if code != 2 || !strings.Contains(errs.String(), "permission denied") || strings.Contains(errs.String(), "not found") {
		t.Fatalf("exit %d, want 2 and permission denied:\n%s%s", code, out.String(), errs.String())
	}
}
