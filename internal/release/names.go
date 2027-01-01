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
func partOK(part string) error { return nameOK(part, false) }

// entryPartOK is partOK for a part of an entry's name, which may hold a space inside it: a macOS app
// is "Name Helper.app". At the part's start or end it is red, as Windows drops it at the end.
func entryPartOK(part string) error {
	if strings.HasPrefix(part, " ") || strings.HasSuffix(part, " ") {
		return fmt.Errorf("%q starts or ends with a space", part)
	}
	return nameOK(part, true)
}

func nameOK(part string, spaces bool) error {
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
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '.', c == '_', c == '+', c == '-', c == ' ' && spaces:
		default:
			return fmt.Errorf("%q holds %q, and a name is ASCII letters, digits and ._+- only", part, rune(c))
		}
	}
	base, _, _ := strings.Cut(part, ".")
	// Windows drops the spaces that end a base too, so "CON .txt" is the device.
	if reserved[strings.ToLower(strings.TrimRight(base, " "))] {
		return fmt.Errorf("%q is a reserved name on Windows", part)
	}
	return nil
}

// entryName is nil when name is an archive entry's name every part of which is entryPartOK, its parts
// separated by /; a folder's may end in one /. It answers the name without that /.
func entryName(name string) (string, error) {
	trimmed := strings.TrimSuffix(name, "/")
	for part := range strings.SplitSeq(trimmed, "/") {
		if err := entryPartOK(part); err != nil {
			return "", err
		}
	}
	return trimmed, nil
}

// fold is a name as macOS and Windows compare names: in one ASCII case. a passed name is ASCII only,
// so this is the whole of their folding for a name it passes.
func fold(name string) string { return strings.ToLower(name) }
