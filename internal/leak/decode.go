package leak

import (
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// The names list reads a line as it stands, and once more with each code in it replaced by what it stands for, when
// the line holds one. birdtable/ci's check decodes by the same rule, and both run testdata/names-codes.json.
//
// Decoding is one pass from left to right, and what it writes is not read again. A code is a byte, written %HH,
// \xHH or \ and one to three octal digits up to 377, or a character, written \uHHHH, \u{H...}, \UHHHHHHHH,
// &#D...;, &#xH...; or &sol;, a slash. Adjacent bytes are one run of UTF-8, in which a byte that is part of no character is the
// character of its number. Anything else stays as it stands, a surrogate with no partner and a number past the last
// character among it. A decoded line end is one space.
//
// In what that pass writes, every backslash directly before a slash is taken away, however many there are, and a line
// that holds such a pair is read decoded too.

// slashes is a slash with the backslashes directly before it.
var slashes = regexp.MustCompile(`\\+/`)

// decoded is line as the second reading has it, and whether that reading decodes a code or takes a backslash away.
func decoded(line string) (string, bool) {
	if !strings.ContainsAny(line, `%\`) && !strings.Contains(line, "&#") && !strings.Contains(line, "&sol;") {
		return line, false
	}
	var out strings.Builder
	var run []byte // the adjacent byte codes not yet written
	found := false
	write := func(r rune) {
		switch r {
		case '\n', '\r', '\u2028', '\u2029':
			r = ' '
		}
		out.WriteRune(r)
	}
	flush := func() {
		for b := run; len(b) > 0; {
			r, n := utf8.DecodeRune(b)
			if r == utf8.RuneError && n == 1 {
				r = rune(b[0])
			}
			write(r)
			b = b[n:]
		}
		run = run[:0]
	}
	for i := 0; i < len(line); {
		if b, n := byteCode(line[i:]); n > 0 {
			run, found, i = append(run, b), true, i+n
			continue
		}
		flush()
		if r, n := runeCode(line[i:]); n > 0 {
			write(r)
			found, i = true, i+n
			continue
		}
		out.WriteByte(line[i])
		i++
	}
	flush()
	text := out.String()
	if strings.Contains(text, `\/`) {
		text, found = slashes.ReplaceAllLiteralString(text, "/"), true
	}
	return text, found
}

// byteCode is the byte the code that starts s stands for, and the code's length, 0 when s starts none.
func byteCode(s string) (byte, int) {
	switch {
	case len(s) >= 3 && s[0] == '%':
		if b, err := hex.DecodeString(s[1:3]); err == nil {
			return b[0], 3
		}
	case len(s) >= 4 && s[0] == '\\' && s[1] == 'x':
		if b, err := hex.DecodeString(s[2:4]); err == nil {
			return b[0], 4
		}
	case len(s) >= 2 && s[0] == '\\':
		// The most digits, three at most, whose value is a byte's.
		v, n := 0, 1
		for ; n < len(s) && n <= 3 && s[n] >= '0' && s[n] <= '7'; n++ {
			next := v*8 + int(s[n]-'0')
			if next > 0o377 {
				break
			}
			v = next
		}
		if n > 1 {
			return byte(v), n
		}
	}
	return 0, 0
}

// runeCode is the character the code that starts s stands for, and the code's length, 0 when s starts none.
func runeCode(s string) (rune, int) {
	switch {
	case strings.HasPrefix(s, "&sol;"):
		return '/', len("&sol;")
	case strings.HasPrefix(s, `\u{`):
		return closed(s, 3, 16, '}')
	case strings.HasPrefix(s, `\u`):
		return unit(s)
	case strings.HasPrefix(s, `\U`) && len(s) >= 10:
		if v, ok := hexOf(s[2:10]); ok && utf8.ValidRune(v) {
			return v, 10
		}
	case strings.HasPrefix(s, "&#x"), strings.HasPrefix(s, "&#X"):
		return closed(s, 3, 16, ';')
	case strings.HasPrefix(s, "&#"):
		return closed(s, 2, 10, ';')
	}
	return 0, 0
}

// unit reads the \uHHHH that starts s, or the two of a high and a low surrogate.
func unit(s string) (rune, int) {
	if len(s) < 6 {
		return 0, 0
	}
	v, ok := hexOf(s[2:6])
	if !ok {
		return 0, 0
	}
	if !utf16.IsSurrogate(v) {
		return v, 6
	}
	if len(s) >= 12 && s[6:8] == `\u` {
		if low, ok := hexOf(s[8:12]); ok {
			if r := utf16.DecodeRune(v, low); r != utf8.RuneError {
				return r, 12
			}
		}
	}
	return 0, 0
}

// closed reads the number in base that starts at s[from] and ends at end: one digit or more, however many, whose
// value is a character's.
func closed(s string, from int, base rune, end byte) (rune, int) {
	var v rune
	i := from
	for ; i < len(s) && digit(s[i]) < base; i++ {
		v = grow(v, base, digit(s[i]))
	}
	if i == from || i == len(s) || s[i] != end || !utf8.ValidRune(v) {
		return 0, 0
	}
	return v, i + 1
}

// hexOf is the number the hex digits s write, and whether all of s is hex digits.
func hexOf(s string) (rune, bool) {
	var v rune
	for i := range len(s) {
		if digit(s[i]) >= 16 {
			return 0, false
		}
		v = grow(v, 16, digit(s[i]))
	}
	return v, true
}

// grow is v with the digit d written after it in base. A value past the last character stays past it, so a long
// number does not overflow.
func grow(v rune, base, d rune) rune {
	if v > unicode.MaxRune {
		return v
	}
	return v*base + d
}

// digit is the value of the hex digit b, and 16 when b is none.
func digit(b byte) rune {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0')
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return rune(b-'A') + 10
	}
	return 16
}
