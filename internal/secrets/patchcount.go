package secrets

import "bytes"

// patchCount counts the commits gitleaks will scan in git's patch as the patch is written to it, and keeps no more
// of the patch than the first bytes of the line in hand: the patch of a large history is read as it comes, with no
// bound on its size. See rangeCount for what counts.
type patchCount struct {
	// head is the first bytes of the current line, n of them: the longest prefix read is "deleted file mode ".
	head [18]byte
	n    int
	// commits is the count so far; counted and deleted are the state of the commit and the file in hand.
	commits          int
	counted, deleted bool
	// read is how many bytes were written.
	read int64
}

// Write reads one chunk of the patch. A line may cross chunks, in any place.
func (c *patchCount) Write(p []byte) (int, error) {
	c.read += int64(len(p))
	for rest := p; len(rest) > 0; {
		i := bytes.IndexByte(rest, '\n')
		seg := rest
		if i >= 0 {
			seg = rest[:i]
		}
		if c.n < len(c.head) {
			c.n += copy(c.head[c.n:], seg)
		}
		if i < 0 {
			break
		}
		c.line()
		rest = rest[i+1:]
	}
	return len(p), nil
}

// finish reads the last line when the patch does not end in a newline, and answers the count.
func (c *patchCount) finish() int {
	if c.n > 0 {
		c.line()
	}
	return c.commits
}

// line reads the line whose first bytes are in head, then starts the next.
func (c *patchCount) line() {
	h := c.head[:c.n]
	c.n = 0
	switch {
	case bytes.HasPrefix(h, []byte("commit ")):
		c.counted, c.deleted = false, false
	case bytes.HasPrefix(h, []byte("diff --git ")):
		c.deleted = false
	case bytes.HasPrefix(h, []byte("deleted file mode ")):
		c.deleted = true
	case bytes.HasPrefix(h, []byte("@@")) && !c.deleted && !c.counted:
		c.counted = true
		c.commits++
	}
}
