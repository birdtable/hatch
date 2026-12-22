package leak

import (
	"errors"
	"fmt"
	"regexp/syntax"
	"time"

	"github.com/dlclark/regexp2"
)

// lead is the start of a pattern that is a set of characters repeated min to max times and then one literal, as the
// email class's is: up to 8 characters and an @. A match of it starts that many characters before one of those literals
// and nowhere else, so only those places are tried, and a line without the literal is not read by the pattern at all.
// What is found is what a search of the whole line finds.
type lead struct {
	min, max int
	lit      rune
	at       *regexp2.Regexp // the pattern, held to the place a try starts at
}

// leadOf is the lead of the pattern src, or nil when it has none: then the pattern searches the line itself. A literal
// that folds case is none.
func leadOf(src string, opts regexp2.RegexOptions) (*lead, error) {
	if opts&regexp2.IgnoreCase != 0 {
		return nil, nil
	}
	tree, err := syntax.Parse(src, syntax.Perl)
	if err != nil || tree.Op != syntax.OpConcat || len(tree.Sub) < 2 {
		return nil, nil // a pattern Go does not read has no lead
	}
	set, lit := tree.Sub[0], tree.Sub[1]
	if set.Op != syntax.OpRepeat || set.Min < 0 || set.Max < set.Min || set.Sub[0].Op != syntax.OpCharClass {
		return nil, nil
	}
	if lit.Op != syntax.OpLiteral || lit.Flags&syntax.FoldCase != 0 {
		return nil, nil
	}
	at, err := compile(`\G(?:`+src+`)`, opts)
	if err != nil {
		return nil, err
	}
	at.MatchTimeout = matchTimeout
	return &lead{min: set.Min, max: set.Max, lit: lit.Rune[0], at: at}, nil
}

var errPastTime = errors.New("the match ran past its time")

// matches calls f with each match of the class in line, in the order and from the places FindNextMatch gives them.
func (c *class) matches(line []rune, f func(*regexp2.Match) error) error {
	if c.lead != nil {
		return c.lead.matches(line, f)
	}
	m, err := c.re.FindRunesMatch(line)
	for ; err == nil && m != nil; m, err = c.re.FindNextMatch(m) {
		if ferr := f(m); ferr != nil {
			return ferr
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errPastTime, err)
	}
	return nil
}

// matches is class.matches for a pattern with a lead: it tries the places before each of the lead's literals.
func (l *lead) matches(line []rune, f func(*regexp2.Match) error) error {
	from := 0           // every match that starts before it is found
	since := time.Now() // of the last match, or of the line: the tries of one search share one limit
	for at, r := range line {
		if r != l.lit {
			continue
		}
		for p := max(from, at-l.max); p <= at-l.min; p++ {
			m, err := l.at.FindRunesMatchStartingAt(line, p)
			if err != nil {
				return fmt.Errorf("%w: %w", errPastTime, err)
			}
			if time.Since(since) > l.at.MatchTimeout {
				return errPastTime
			}
			from = p + 1
			if m != nil {
				if ferr := f(m); ferr != nil {
					return ferr
				}
				from, since = m.Index+m.Length, time.Now()
				break
			}
		}
	}
	return nil
}
