// Package built reads what a Go program's file says it was built from, without running it.
package built

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
)

// Read is the build info of the program at path. A path that holds nothing is an fs.ErrNotExist, and one that
// is no regular file is refused before it is opened, as a pipe would hold the read forever.
func Read(path string) (*debug.BuildInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read build info: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	bi, err := buildinfo.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read build info: %w", err)
	}
	return bi, nil
}
