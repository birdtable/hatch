//go:build darwin

package hook

import "syscall"

// redDarwin imports a package depguard denies, on darwin alone.
var redDarwin = syscall.Getpid
