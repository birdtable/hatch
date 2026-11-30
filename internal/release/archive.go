package release

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// The caps. Each is counted as bytes are read or entries met, never taken from what a header
// claims. Tests lower them through limits.
type limits struct {
	file    int64 // an artifact's bytes on disk, and the checksum file's
	entry   int64 // one entry's bytes as read, decompressed
	total   int64 // all of an archive's entries' bytes as read, decompressed
	entries int   // an archive's entries, folders included
	out     int   // bytes kept of each stream of the --run program, which is killed past them
}

var caps = limits{file: 256 << 20, entry: 256 << 20, total: 256 << 20, entries: 100_000, out: outCap}

// entries holds what an archive's entries are as they are met: their names, by fold, the bytes
// read, and the folder every one must be under when --wrapped is set.
type entries struct {
	lim   limits
	wrap  string          // "<folder>/" under --wrapped, else ""
	seen  map[string]bool // every name met, folded
	files map[string]bool // the names of regular files, folded
	n     int
	read  int64
}

func newEntries(lim limits, wrap string) *entries {
	return &entries{lim: lim, wrap: wrap, seen: map[string]bool{}, files: map[string]bool{}}
}

// add holds one entry's name, and its kind, to the rules: a safe name, met once by fold, under the
// wrap folder, within the count.
func (e *entries) add(name string, isDir bool) error {
	e.n++
	if e.n > e.lim.entries {
		return fmt.Errorf("the archive holds more than %d entries", e.lim.entries)
	}
	trimmed, err := entryName(name)
	if err != nil {
		return fmt.Errorf("an entry's name: %w", err)
	}
	if !isDir && strings.HasSuffix(name, "/") {
		return fmt.Errorf("the entry %s ends in / and is not a folder", name)
	}
	if e.wrap != "" {
		if trimmed+"/" == e.wrap {
			if !isDir {
				return fmt.Errorf("the entry %s is the wrap folder's name and is not a folder", name)
			}
		} else if !strings.HasPrefix(trimmed, e.wrap) {
			return fmt.Errorf("the entry %s is outside the folder %s", name, e.wrap)
		}
	}
	key := fold(trimmed)
	if e.seen[key] {
		return fmt.Errorf("the archive holds %s twice, by name or by case", trimmed)
	}
	e.seen[key] = true
	if !isDir {
		e.files[key] = true
	}
	return nil
}

// done holds the entries as a whole: no file stands where another entry needs a folder.
func (e *entries) done() error {
	for key := range e.seen {
		for parent := key; ; {
			i := strings.LastIndexByte(parent, '/')
			if i < 0 {
				break
			}
			parent = parent[:i]
			if e.files[parent] {
				return fmt.Errorf("the archive holds %s as a file, and an entry beneath it", parent)
			}
		}
	}
	return nil
}

// body reads one entry's bytes to its end and drops them, counted against the entry and archive caps.
func (e *entries) body(name string, r io.Reader) error {
	left := min(e.lim.entry, e.lim.total-e.read)
	n, err := io.Copy(io.Discard, io.LimitReader(r, left+1))
	e.read += n
	switch {
	case err != nil:
		return fmt.Errorf("the entry %s: %w", name, err)
	case n > e.lim.entry:
		return fmt.Errorf("the entry %s is more than %d bytes as read", name, e.lim.entry)
	case e.read > e.lim.total:
		return fmt.Errorf("the archive's entries are more than %d bytes as read", e.lim.total)
	}
	return nil
}

// errKind is an artifact named as an archive that is neither of the two.
var errKind = errors.New("not a .tar.gz or a .zip")

// archiveKind is the kind of archive an artifact's name says, in any case, and its name without it.
func archiveKind(name string) (kind, stem string) {
	low := fold(name)
	switch {
	case strings.HasSuffix(low, ".tar.gz"):
		return "tar.gz", name[:len(name)-len(".tar.gz")]
	case strings.HasSuffix(low, ".zip"):
		return "zip", name[:len(name)-len(".zip")]
	}
	return "", name
}

// unread are the names, in any case, of archives of many entries this check does not read: a green
// would leave their entries unchecked.
var unread = []string{".tgz", ".tar", ".tar.xz", ".txz", ".tar.zst", ".tzst", ".tar.bz2", ".tbz2", ".tbz", ".7z", ".rar"}

// unreadArchive is the kind of archive, of those not read, that name says, or "".
func unreadArchive(name string) string {
	low := fold(name)
	for _, s := range unread {
		if strings.HasSuffix(low, s) {
			return s
		}
	}
	return ""
}

// checkArchive holds the bytes of one archive to the entry rules, as kind reads it.
func checkArchive(kind string, data []byte, lim limits, wrap string) (int, error) {
	e := newEntries(lim, wrap)
	var err error
	switch kind {
	case "tar.gz":
		err = checkTarGz(data, e)
	case "zip":
		err = checkZip(data, e)
	default:
		return 0, errKind
	}
	if err != nil {
		return 0, err
	}
	if err := e.done(); err != nil {
		return 0, err
	}
	if wrap != "" && e.n == 0 {
		return 0, fmt.Errorf("the archive holds nothing in its folder %s", wrap)
	}
	return e.n, nil
}
