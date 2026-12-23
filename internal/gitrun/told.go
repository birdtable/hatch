package gitrun

// Told is a failure in hatch's own words, with the cause under them. The cause may quote git, so a caller that prints
// to a push says Words alone and finds the cause with errors.Is.
type Told struct {
	Words string
	Cause error
}

func (t *Told) Error() string {
	if t.Cause == nil {
		return t.Words
	}
	return t.Words + ": " + t.Cause.Error()
}

func (t *Told) Unwrap() error { return t.Cause }
