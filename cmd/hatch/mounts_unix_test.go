//go:build unix

package main

import "testing"

// On Unix go-files judges each HATCH_MOUNTS entry at the read: a folder that
// is no mount's root refuses it, and /dev, a mount's root on Linux and macOS,
// passes.
func init() {
	unixMountRows = func(t *testing.T) []mountRow {
		return []mountRow{
			{"a folder that is no mount's root", t.TempDir(), "--list: HATCH_MOUNTS names a folder that is not a mount's root", 2},
			{"a mount's root, /dev", "/dev", "", 0},
		}
	}
}
