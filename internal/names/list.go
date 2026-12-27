package names

import (
	"errors"
	"fmt"

	"github.com/birdtable/hatch/namelist"
)

// ErrEmpty is a scan given nothing to read: it fails closed, since a scan of
// nothing proves nothing.
var ErrEmpty = errors.New("nothing to scan")

// readList reads the list as namelist.Read does, and says what it refuses in
// the command's words: a list of no hash is ErrEmpty too, and a line it cannot
// take is named by its number alone, with the command that makes one.
func readList(data []byte) (*namelist.List, error) {
	l, err := namelist.Read(data)
	var bad *namelist.LineError
	switch {
	case errors.As(err, &bad):
		return nil, fmt.Errorf("line %d of the list is not a SHA-256 in hex (64 digits), with an optional letter count and a what after it: make the line with hatch names hash", bad.Line)
	case errors.Is(err, namelist.ErrEmpty):
		return nil, fmt.Errorf("%w: %w", ErrEmpty, err)
	case err != nil:
		return nil, fmt.Errorf("the list cannot be read: %w", err)
	}
	return l, nil
}
