//go:build !windows

package tools

// testPlatform is the --platform the tests pin and run with: one of this system's, so the program's
// name is the one this system runs (no extension off Windows).
const testPlatform = "linux/amd64"
