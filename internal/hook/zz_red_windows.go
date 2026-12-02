//go:build windows

package hook

import "runtime"

// redWindows reads the name forbidigo denies, on windows alone.
var redWindows = runtime.GOOS
