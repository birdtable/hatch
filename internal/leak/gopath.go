package leak

import (
	"os/exec"
	"path/filepath"
)

// goPath is the absolute path of the go on PATH.
func goPath() (string, error) {
	p, err := exec.LookPath("go")
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}
