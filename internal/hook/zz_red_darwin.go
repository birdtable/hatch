//go:build darwin

package hook

import "fmt"

// redDarwin is a vet error that exists on darwin alone.
func redDarwin() string { return fmt.Sprintf("%d", "not a number") }
