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
//
// A line that holds a repeated mark is read a third time, by the same pass with each such mark read as one: a run of
// backslashes before a code is one, and so is % with 25 written once or more before two hex digits, and & with amp;
// once or more before a numbered entity or sol;. A code written in a code of another mark stays as the pass leaves it.

// slashes is a slash with the backslashes directly before it.
var slashes = regexp.MustCompile(`\\+/`)

// readings is what the names list reads of line beyond line as it stands: the second reading when line holds a code or
// a backslash to take away, and the third when line holds a repeated mark.
func readings(line string) []string {
	var out []string
	if text, coded, _ := decode(line, false); coded {
		out = append(out, text)
	}
	// Every repeated mark holds one of these.
	if strings.Contains(line, `\\`) || strings.Contains(line, "%25") || strings.Contains(line, "&amp;") {
		if text, _, repeated := decode(line, true); repeated {
			out = append(out, text)
		}
	}
	return out
}

// decode is line in one pass, with a repeated mark read as one when through; whether it decodes a code or takes a
// backslash away; and whether it read a repeated mark.
func decode(line string, through bool) (text string, coded, repeated bool) {
	if !through && !strings.ContainsAny(line, `%\`) && !strings.Contains(line, "&#") && !strings.Contains(line, "&sol;") {
		return line, false, false
	}
	var out strings.Builder
	var run []byte // the adjacent byte codes not yet written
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
		p := nextPiece(line[i:], through)
		switch p.kind {
		case aByte:
			run = append(run, p.b)
		case aRune:
			flush()
			write(p.r)
		case asItStands:
			flush()
			out.WriteString(line[i : i+p.n])
		}
		coded = coded || p.kind != asItStands
		repeated = repeated || p.repeated
		i += p.n
	}
	flush()
	text = out.String()
	if strings.Contains(text, `\/`) {
		text, coded = slashes.ReplaceAllLiteralString(text, "/"), true
	}
	return text, coded, repeated
}

// piece is what the pass reads next: n bytes of the line, which are a byte's code, a character's, or text that stays.
type piece struct {
	kind     int
	n        int
	b        byte
	r        rune
	repeated bool // whether it was read through a repeated mark
}

const (
	asItStands = iota
	aByte
	aRune
)

// nextPiece is the piece that starts s, with a repeated mark read as one when through.
func nextPiece(s string, through bool) piece {
	skip := 0 // the backslashes before the one that starts a code
	if through {
		if b, n := percent25(s); n > 0 {
			return piece{kind: aByte, n: n, b: b, repeated: true}
		}
		if r, n := ampersand(s); n > 0 {
			return piece{kind: aRune, n: n, r: r, repeated: true}
		}
		// Only the last backslash of a run can start a code. When it starts none, the whole run stays, and is not
		// read again from its second backslash.
		skip = max(backslashes(s)-1, 0)
	}
	code := s[skip:]
	if b, n := byteCode(code); n > 0 {
		return piece{kind: aByte, n: skip + n, b: b, repeated: skip > 0}
	}
	if r, n := runeCode(code, through); n > 0 {
		// A surrogate pair longer than its two codes has a run before its second.
		longPair := strings.HasPrefix(code, `\u`) && !strings.HasPrefix(code, `\u{`) && n > len(`\uHHHH\uHHHH`)
		return piece{kind: aRune, n: skip + n, r: r, repeated: skip > 0 || longPair}
	}
	return piece{kind: asItStands, n: skip + 1}
}

// backslashes is the length of the run of backslashes that starts s.
func backslashes(s string) int {
	return len(s) - len(strings.TrimLeft(s, `\`))
}

// percent25 is the byte of the %, 25 once or more and two hex digits that start s, and their length, 0 when s does not
// start so.
func percent25(s string) (byte, int) {
	if !strings.HasPrefix(s, "%25") {
		return 0, 0
	}
	// Each 25 is passed over while the two bytes after it are another 25 with two hex digits after that.
	for i := 1; ; i += 2 {
		if len(s) < i+4 || s[i:i+2] != "25" {
			return 0, 0
		}
		b, err := hex.DecodeString(s[i+2 : i+4])
		if err != nil {
			return 0, 0
		}
		if len(s) >= i+6 && s[i+2:i+4] == "25" {
			if _, ok := hexOf(s[i+4 : i+6]); ok {
				continue
			}
		}
		return b[0], i + 4
	}
}

// ampersand is the character of the &, amp; once or more and numbered entity or sol; that start s, and their length, 0
// when s does not start so.
func ampersand(s string) (rune, int) {
	if !strings.HasPrefix(s, "&") {
		return 0, 0
	}
	n := 1
	for strings.HasPrefix(s[n:], "amp;") {
		n += len("amp;")
	}
	if n == 1 {
		return 0, 0
	}
	if r, m := entity(s[n:]); m > 0 {
		return r, n + m
	}
	return 0, 0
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
func runeCode(s string, through bool) (rune, int) {
	switch {
	case strings.HasPrefix(s, "&"):
		if r, n := entity(s[1:]); n > 0 {
			return r, n + 1
		}
	case strings.HasPrefix(s, `\u{`):
		return closed(s, 3, 16, '}')
	case strings.HasPrefix(s, `\u`):
		return unit(s, through)
	case strings.HasPrefix(s, `\U`) && len(s) >= 10:
		if v, ok := hexOf(s[2:10]); ok && utf8.ValidRune(v) {
			return v, 10
		}
	}
	return 0, 0
}

// entity is the character of the numbered entity or sol; that s, the text after an &, starts, and its length there.
func entity(s string) (rune, int) {
	switch {
	case strings.HasPrefix(s, "sol;"):
		return '/', len("sol;")
	case strings.HasPrefix(s, "#x"), strings.HasPrefix(s, "#X"):
		return closed(s, 2, 16, ';')
	case strings.HasPrefix(s, "#"):
		return closed(s, 1, 10, ';')
	}
	return 0, 0
}

// unit reads the \uHHHH that starts s, or the two of a high and a low surrogate; when through, the second may follow
// a run of backslashes.
func unit(s string, through bool) (rune, int) {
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
	next := 6 // where the second half's \u starts
	if through {
		if n := backslashes(s[next:]); n > 1 {
			next += n - 1
		}
	}
	if len(s) >= next+6 && s[next:next+2] == `\u` {
		if low, ok := hexOf(s[next+2 : next+6]); ok {
			if r := utf16.DecodeRune(v, low); r != utf8.RuneError {
				return r, next + 6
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
