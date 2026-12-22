package leak

import (
	"regexp"
	"strings"

	"github.com/birdtable/hatch/internal/commithead"
)

// A signature is random base64, where the letters and digits of a short id come by chance: about 1 signed commit or
// tag in 200 holds one. The classes of those ids are not read on the base64 lines of a signature that stands where
// git puts one. Every other class reads them, the names list and the secrets step too, and every other line of a
// signature is read by all. A class added to patterns.json is read everywhere until chance names it.
var base64Line = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)

// chance says whether a hit of cls is left out on a line that is, or is not, a base64 line of a signature.
func chance(cls *class, signature bool) bool {
	switch cls.name {
	case "plan", "milestone", "bare-decision":
		return signature
	}
	return false
}

// armour is the kind of signature line opens or closes, edge being BEGIN or END, or "".
func armour(line, edge string) string {
	for _, kind := range []string{"PGP", "SSH"} {
		if strings.TrimSuffix(line, "\r") == "-----"+edge+" "+kind+" SIGNATURE-----" {
			return kind
		}
	}
	return ""
}

// base64Between marks, by their numbers from 1, the base64 lines of lines between begin and end.
func base64Between(lines []string, begin, end int) map[int]bool {
	out := map[int]bool{}
	for i := begin + 1; i < end; i++ {
		if base64Line.MatchString(strings.TrimSuffix(lines[i], "\r")) {
			out[i+1] = true
		}
	}
	return out
}

// tagSignature is the base64 lines of the signature that ends the text of a tag object, with nothing after it.
func tagSignature(text string) map[int]bool {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	end := len(lines) - 1
	kind := armour(lines[end], "END")
	if kind == "" {
		return nil
	}
	for i := end - 1; i >= 0; i-- {
		if armour(lines[i], "END") != "" {
			return nil
		}
		if begin := armour(lines[i], "BEGIN"); begin != "" {
			if begin != kind {
				return nil
			}
			return base64Between(lines, i, end)
		}
	}
	return nil
}

// headerSignature is the base64 lines of the signature a commit's header holds: the whole value of a gpgsig or
// gpgsig-sha256 header, or the one that ends the tag of a mergetag header.
func headerSignature(h commithead.Header) map[int]bool {
	switch h.Name {
	case "mergetag":
		return tagSignature(h.Text)
	case "gpgsig", "gpgsig-sha256":
		lines := strings.Split(strings.TrimSuffix(h.Text, "\n"), "\n")
		kind := armour(strings.TrimPrefix(lines[0], h.Name+" "), "BEGIN")
		if kind == "" {
			return nil
		}
		// The block ends the value: the first other edge after its start closes it, or it is not well formed.
		for i := 1; i < len(lines); i++ {
			if armour(lines[i], "END") == kind && i == len(lines)-1 {
				return base64Between(lines, 0, i)
			}
			if armour(lines[i], "BEGIN") != "" || armour(lines[i], "END") != "" {
				return nil
			}
		}
	}
	return nil
}
