package leak

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2"
)

// PatternsSHA is the commit of birdtable/ci whose public-text/patterns.json is embedded as
// patterns.json. A test holds the embedded file to the one at that commit, and a CI job holds this step's
// verdicts to those of the shared check.mjs there, so the one list is one behaviour.
const PatternsSHA = "84b6c6f583f12dbe46d8c996db0ead3d1a6e5569"

//go:embed patterns.json
var patternsJSON []byte

// matchTimeout bounds one match of one line: a pattern that runs on is a refusal, never a pass.
var matchTimeout = 5 * time.Second

// class is one pattern of patterns.json, compiled in ECMAScript mode, which reads the lookbehind, the \w and the \s
// of the JavaScript the file is written in; compile reads its \b.
type class struct {
	name, what string
	src        string // the expression as written
	re         *regexp2.Regexp
	opts       regexp2.RegexOptions // the options re was compiled with, as the matcher's alternation needs them
	allow      []*regexp2.Regexp
	allowLine  []*regexp2.Regexp // whole lines that hold no hit of the class
	binaryLine []*regexp2.Regexp // the same, for the lines of a binary file alone
	group      int
	codes      bool  // a line of text is read with its codes decoded as well: the names list's classes
	lead       *lead // where its matches can start, when the pattern says so; nil when it does not
}

// wholeLine says whether the class holds no hit in line, whatever it matches there.
func (c *class) wholeLine(line string, binary bool) (bool, error) {
	exprs := c.allowLine
	if binary {
		exprs = slices.Concat(c.allowLine, c.binaryLine)
	}
	for _, e := range exprs {
		ok, err := e.MatchString(line)
		if err != nil {
			return false, fmt.Errorf("a pattern of class %s ran past its time", c.name)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

type rawClass struct {
	Name       string   `json:"name"`
	What       string   `json:"what"`
	Pattern    string   `json:"pattern"`
	Flags      string   `json:"flags"`
	Allow      []string `json:"allow"`
	AllowGroup int      `json:"allowGroup"`
	AllowLine  []string `json:"allowLine"`
	BinaryLine []string `json:"binaryLine"`
}

// knownKeys holds a patterns.json to the keys this scanner reads. Any other is an error: a key it passed over would
// change what the shared check refuses and not what this one does.
func knownKeys(text []byte) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(text, &doc); err != nil {
		return fmt.Errorf("patterns: %w", err)
	}
	for key := range doc {
		if !slices.Contains([]string{"version", "about", "classes"}, key) {
			return fmt.Errorf("patterns: key %q is not one this check reads", key)
		}
	}
	var classes []map[string]json.RawMessage
	if err := json.Unmarshal(doc["classes"], &classes); err != nil {
		return fmt.Errorf("patterns: classes: %w", err)
	}
	for _, c := range classes {
		for key := range c {
			if !slices.Contains([]string{"name", "what", "pattern", "flags", "allow", "allowGroup", "allowLine", "binaryLine"}, key) {
				return fmt.Errorf("patterns: class key %q is not one this check reads", key)
			}
		}
	}
	return nil
}

// anchored is an expression of allowLine or binaryLine as it has to be written.
var anchored = regexp.MustCompile(`^\^.*[^\\]\$$`)

// lineExprs compiles a class's allowLine or binaryLine, each matching a whole line and no part of one, with case.
func lineExprs(class, key string, written []string) ([]*regexp2.Regexp, error) {
	var out []*regexp2.Regexp
	for _, a := range written {
		if !anchored.MatchString(a) {
			return nil, fmt.Errorf("patterns: class %s: %s is a list of expressions anchored by ^ and $", class, key)
		}
		re, err := compile("^(?:"+a+")$", regexp2.ECMAScript)
		if err != nil {
			return nil, fmt.Errorf("patterns: class %s: %w", class, err)
		}
		re.MatchTimeout = matchTimeout
		out = append(out, re)
	}
	return out, nil
}

var classNameRe = regexp.MustCompile(`^[a-z][a-z-]*$`)

// loadClasses reads a patterns.json's text into its classes, refusing a file it cannot read whole, as
// check.mjs's load does.
func loadClasses(text []byte) ([]class, error) {
	var doc struct {
		Version int        `json:"version"`
		Classes []rawClass `json:"classes"`
	}
	if err := json.Unmarshal(text, &doc); err != nil {
		return nil, fmt.Errorf("patterns: %w", err)
	}
	if err := knownKeys(text); err != nil {
		return nil, err
	}
	if doc.Version != 1 || len(doc.Classes) == 0 {
		return nil, errors.New("patterns: want version 1 and at least one class")
	}
	seen := map[string]bool{}
	var out []class
	for _, c := range doc.Classes {
		if !classNameRe.MatchString(c.Name) || seen[c.Name] {
			return nil, errors.New("patterns: every class has a distinct name of lower-case letters and -")
		}
		seen[c.Name] = true
		if c.What == "" || c.Pattern == "" {
			return nil, fmt.Errorf("patterns: class %s wants what and pattern", c.Name)
		}
		opts := regexp2.RegexOptions(regexp2.ECMAScript)
		for _, f := range c.Flags {
			switch f {
			case 'i':
				opts |= regexp2.IgnoreCase
			case 'm':
				opts |= regexp2.Multiline
			case 's':
				opts |= regexp2.Singleline
			case 'u':
			default:
				return nil, fmt.Errorf("patterns: class %s: flags may hold only i, m, s and u", c.Name)
			}
		}
		if c.AllowGroup < 0 {
			return nil, fmt.Errorf("patterns: class %s: allowGroup is a group number", c.Name)
		}
		re, err := compile(c.Pattern, opts)
		if err != nil {
			return nil, fmt.Errorf("patterns: class %s: %w", c.Name, err)
		}
		re.MatchTimeout = matchTimeout
		cl := class{name: c.Name, what: c.What, src: c.Pattern, re: re, opts: opts, group: c.AllowGroup}
		if cl.lead, err = leadOf(c.Pattern, opts); err != nil {
			return nil, fmt.Errorf("patterns: class %s: %w", c.Name, err)
		}
		for _, a := range c.Allow {
			are, err := compile(a, regexp2.ECMAScript|regexp2.IgnoreCase)
			if err != nil {
				return nil, fmt.Errorf("patterns: class %s: %w", c.Name, err)
			}
			are.MatchTimeout = matchTimeout
			cl.allow = append(cl.allow, are)
		}
		if cl.allowLine, err = lineExprs(c.Name, "allowLine", c.AllowLine); err != nil {
			return nil, err
		}
		if cl.binaryLine, err = lineExprs(c.Name, "binaryLine", c.BinaryLine); err != nil {
			return nil, err
		}
		out = append(out, cl)
	}
	return out, nil
}

// hit is one match of a class, at a 1-based line of the text scanned.
type hit struct {
	line int
	cls  *class
}

// scan is the hits in text, one a match, as check.mjs's scan is: a match is a hit unless an allow
// expression finds the match's allow group. A match that times out is an error.
func scan(classes []class, text string) ([]hit, error) {
	return scanAs(classes, text, false)
}

// hits is how many matches of the class in line no allow expression lets through.
func (c *class) hits(line string) (int, error) {
	n := 0
	err := c.matches([]rune(line), func(m *regexp2.Match) error {
		part := ""
		if g := m.GroupByNumber(c.group); g != nil {
			part = g.String()
		}
		allowed, err := c.allows(part)
		if !allowed {
			n++
		}
		return err
	})
	if errors.Is(err, errPastTime) {
		return 0, fmt.Errorf("a pattern of class %s ran past its time", c.name)
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

// allows says whether an allow expression of the class finds part.
func (c *class) allows(part string) (bool, error) {
	for _, a := range c.allow {
		ok, err := a.MatchString(part)
		if err != nil {
			return false, fmt.Errorf("a pattern of class %s ran past its time", c.name)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// lineHits counts c's hits on line: for a class that reads codes, in line or in one of the further readings more gives,
// whichever has the most.
func (c *class) lineHits(line string, more func() []string) (int, error) {
	n, err := c.hits(line)
	if err != nil || !c.codes {
		return n, err
	}
	for _, text := range more() {
		m, err := c.hits(text)
		if err != nil {
			return 0, err
		}
		n = max(n, m)
	}
	return n, nil
}

// scanAs is scan, with each class's binaryLine read too when text is lines of a binary file. A class that reads
// codes has on a line the hits of the reading with the most of them: the line as it stands, or one of readings.
func scanAs(classes []class, text string, binary bool) ([]hit, error) {
	var out []hit
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		more := sync.OnceValue(func() []string { return readings(line) })
		for ci := range classes {
			c := &classes[ci]
			if whole, err := c.wholeLine(line, binary); err != nil {
				return nil, err
			} else if whole {
				continue
			}
			n, err := c.lineHits(line, more)
			if err != nil {
				return nil, err
			}
			for range n {
				out = append(out, hit{i + 1, c})
			}
		}
	}
	return out, nil
}

// pathHit and lineHit place a hit: the index of the file in the diff, and a line of it, 0 for its path.
type placed struct {
	file, line int
	cls        *class
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// unquote reads a path as git writes it in a diff header: bare, or in double quotes with C escapes.
func unquote(p string) string {
	if !strings.HasPrefix(p, `"`) || len(p) < 2 {
		return p
	}
	body := p[1 : len(p)-1]
	var out []byte
	for i := 0; i < len(body); i++ {
		ch := body[i]
		if ch != '\\' || i+1 >= len(body) {
			out = append(out, ch)
			continue
		}
		i++
		next := body[i]
		if next >= '0' && next <= '7' {
			end := min(i+3, len(body))
			n, err := strconv.ParseUint(body[i:end], 8, 8)
			if err == nil {
				out = append(out, byte(n))
				i = end - 1
				continue
			}
		}
		switch next {
		case 'n':
			out = append(out, 10)
		case 't':
			out = append(out, 9)
		case 'r':
			out = append(out, 13)
		case 'a':
			out = append(out, 7)
		case 'b':
			out = append(out, 8)
		case 'f':
			out = append(out, 12)
		case 'v':
			out = append(out, 11)
		default:
			out = append(out, next)
		}
	}
	return string(out)
}

// scanDiff is the hits in a diff written with --unified=0: in the lines it adds, each at its line in the
// new file, and in the paths it adds, changes or renames to, as check.mjs's scanDiff is. files are the
// paths in the diff's order.
func scanDiff(classes []class, diff string) (files []string, hits []placed, err error) {
	return scanDiffAllowing(classes, diff, nil, nil)
}

// scanAdded is the hits in one added line of path, less its email-class hits when allow says true for it.
func scanAdded(classes []class, path, line string, binary bool, allow func(path, line string) bool) ([]hit, error) {
	hs, err := scanAs(classes, line, binary)
	if err != nil {
		return nil, err
	}
	isEmail := func(h hit) bool { return h.cls.name == emailClass }
	if allow != nil && slices.ContainsFunc(hs, isEmail) && allow(path, line) {
		hs = slices.DeleteFunc(hs, isEmail)
	}
	return hs, nil
}

// diffScan is the state of one pass over a diff written with --unified=0.
type diffScan struct {
	classes    []class
	allow      func(path, line string) bool
	binary     []string // the paths of the diff whose new content is binary
	files      []string
	hits       []placed
	file, next int
	olds, news int
}

// begin starts a file: its path is scanned as a name, once for each run of lines under one path.
func (d *diffScan) begin(path string) error {
	if d.file != -1 && d.files[d.file] == path {
		return nil
	}
	d.files = append(d.files, path)
	d.file = len(d.files) - 1
	hs, err := scan(d.classes, path)
	for _, h := range hs {
		d.hits = append(d.hits, placed{d.file, 0, h.cls})
	}
	return err
}

// body reads one line inside a hunk.
func (d *diffScan) body(raw string) error {
	switch {
	case strings.HasPrefix(raw, "+") && d.news > 0:
		hs, err := scanAdded(d.classes, d.files[d.file], raw[1:], slices.Contains(d.binary, d.files[d.file]), d.allow)
		if err != nil {
			return err
		}
		for _, h := range hs {
			d.hits = append(d.hits, placed{d.file, d.next, h.cls})
		}
		d.next++
		d.news--
	case strings.HasPrefix(raw, "-") && d.olds > 0:
		d.olds--
	case !strings.HasPrefix(raw, `\`):
		return errors.New("the diff has a hunk shorter than its header says")
	}
	return nil
}

// hunk reads a hunk header.
func (d *diffScan) hunk(raw string) error {
	m := hunkRe.FindStringSubmatch(raw)
	if m == nil {
		return errors.New("the diff has a hunk header this check cannot read")
	}
	var err error
	if d.olds, err = hunkCount(m[1]); err != nil {
		return err
	}
	if d.news, err = hunkCount(m[3]); err != nil {
		return err
	}
	if d.next, err = strconv.Atoi(m[2]); err != nil {
		return fmt.Errorf("the diff has a hunk header this check cannot read: %w", err)
	}
	return nil
}

// hunkCount is the line count a hunk header gives, which is 1 when the header leaves it out.
func hunkCount(s string) (int, error) {
	if s == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("the diff has a hunk header this check cannot read: %w", err)
	}
	return n, nil
}

// header reads one line outside a hunk.
func (d *diffScan) header(raw string) error {
	switch {
	case strings.HasPrefix(raw, "diff --git "):
		d.file = -1
	case strings.HasPrefix(raw, "rename to "):
		return d.begin(unquote(strings.TrimPrefix(raw, "rename to ")))
	case strings.HasPrefix(raw, "+++ "):
		// git adds a tab after a name that holds a space; a tab of the name itself is inside its quotes.
		if p := unquote(strings.TrimSuffix(raw[4:], "\t")); p != "/dev/null" {
			return d.begin(strings.TrimPrefix(p, "b/"))
		}
	case strings.HasPrefix(raw, "@@ "):
		return d.hunk(raw)
	}
	return nil
}

// scanDiffAllowing is scanDiff, except that a line added to a file for which allow says true has its email-class
// hits dropped: lineFile's entries, and no other class, no other line. The line allow is given is as scan reads it,
// without its line ending.
func scanDiffAllowing(classes []class, diff string, binary []string, allow func(path, line string) bool) (files []string, hits []placed, err error) {
	d := &diffScan{classes: classes, binary: binary, allow: allow, file: -1}
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(nil, 1<<30)
	for sc.Scan() {
		if d.olds+d.news > 0 {
			err = d.body(sc.Text())
		} else {
			err = d.header(sc.Text())
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, fmt.Errorf("reading the diff: %w", err)
	}
	return d.files, d.hits, nil
}
