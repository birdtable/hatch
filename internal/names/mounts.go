package names

import (
	"fmt"
	"path/filepath"

	"github.com/birdtable/go-files/trust"
)

// MountsVar is the environment variable the hatch command reads the trusted
// mounts from: the folders root mounted a disk on for this machine, in the
// system's list form (: on Unix, ; on Windows). It is hatch's own name, so a
// caller sets it from whatever its own settings call the same folders.
const MountsVar = "HATCH_MOUNTS"

// Mounts is the trust.Who that value, MountsVar's, names: none when it is
// empty. An empty entry, or one that is not an absolute, clean path, is an
// error naming the entry by its place in the list, never by its text, since
// a folder's name may be the machine's. trust.ReadOwned judges each entry
// further, at every read: one that is no mount's root, a link, or below a
// folder an account but root can change refuses the read.
func Mounts(value string) ([]trust.Who, error) {
	if value == "" {
		return nil, nil
	}
	list := filepath.SplitList(value)
	for i, m := range list {
		switch {
		case m == "":
			return nil, fmt.Errorf("%s: entry %d of %d is empty", MountsVar, i+1, len(list))
		case !filepath.IsAbs(m) || filepath.Clean(m) != m:
			return nil, fmt.Errorf("%s: entry %d of %d is not an absolute, clean path", MountsVar, i+1, len(list))
		}
	}
	return []trust.Who{{Mounts: list}}, nil
}
