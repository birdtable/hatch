//go:build windows

package budget

// keepsALoadAverage is false: Windows keeps none, so TestHostLoadReadsTheRunningSystem wants the
// typed refusal here.
const keepsALoadAverage = false
