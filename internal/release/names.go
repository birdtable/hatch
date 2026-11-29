package release

import (
	"fmt"
	"strings"
)

// reserved are the base names Windows refuses or sends to a device, whatever the extension and the
// case: CON.txt and nul.tar.gz are no file there.
var reserved = func() map[string]bool {
	m := map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}
	for d := '0'; d <= '9'; d++ {
		m["com"+string(d)] = true
		m["lpt"+string(d)] = true
	}
	return m
}()

// partOK is nil when part is a name every system makes the same file of: ASCII letters, digits and
// ._+- only, not . or .., not ending in a dot, and no reserved Windows base name. One rule on every
// host, so a name passed here is not refused, folded or sent to a device where it is unpacked.
func partOK(part string) error {
	switch {
	case part == "":
		return fmt.Errorf("an empty name")
	case part == "." || part == "..":
		return fmt.Errorf("%q, which is not a name", part)
	case strings.HasSuffix(part, "."):
		return fmt.Errorf("%q ends in a dot, which Windows drops", part)
	}
	for i := 0; i < len(part); i++ {
		c := part[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '+' || c == '-') {
			return fmt.Errorf("%q holds %q, and a name is ASCII letters, digits and ._+- only", part, rune(c))
		}
	}
	base, _, _ := strings.Cut(part, ".")
	if reserved[strings.ToLower(base)] {
		return fmt.Errorf("%q is a reserved name on Windows", part)
	}
	return nil
}

// entryName is nil when name is an archive entry's name every part of which is partOK, its parts
// separated by /; a folder's may end in one /. It answers the name without that /.
func entryName(name string) (string, error) {
	trimmed := strings.TrimSuffix(name, "/")
	for part := range strings.SplitSeq(trimmed, "/") {
		if err := partOK(part); err != nil {
			return "", err
		}
	}
	return trimmed, nil
}

// fold is a name as macOS and Windows compare names: in one ASCII case. partOK admits ASCII only,
// so this is the whole of their folding for a name it passes.
func fold(name string) string { return strings.ToLower(name) }
