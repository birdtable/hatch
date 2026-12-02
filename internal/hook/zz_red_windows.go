//go:build windows

package hook

// redWindows is a type error that exists on windows alone.
func redWindows() int { return undefinedOnWindows }
