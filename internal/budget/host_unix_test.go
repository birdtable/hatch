//go:build !windows

package budget

// keepsALoadAverage is true: Linux and macOS keep one, so TestHostLoadReadsTheRunningSystem wants
// the load and the CPU count read and above zero here.
const keepsALoadAverage = true
