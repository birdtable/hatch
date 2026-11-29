package hook

// runsByMode is whether git on this system runs a hook by its file's mode:
// Windows has no execute bit, and Go reports none there.
func runsByMode() bool { return false }
