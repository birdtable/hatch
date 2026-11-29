//go:build !windows

package hook

// runsByMode is whether git on this system runs a hook by its file's mode:
// it does wherever a file has an execute bit.
func runsByMode() bool { return true }
