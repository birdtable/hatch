package layers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The keys the table reads, by place, and the ones each place must hold.
var (
	topKeys      = []string{"module", "about", "renders", "layers", "effects", "external", "programs"}
	topNeed      = []string{"module", "layers"}
	renderKeys   = []string{"doc", "lint", "lint-base", "lint-project"}
	rowKeys      = []string{"layer", "kind", "packages", "patterns", "carves", "holds", "may", "std", "why"}
	rowNeed      = []string{"layer", "kind", "holds", "why"}
	effectKeys   = []string{"why", "packages", "calls"}
	externalKeys = []string{"path", "owner", "also", "within", "why", "pure", "replaces"}
	alsoKeys     = []string{"owner", "until", "why", "files"}
	programKeys  = []string{"program", "adapter", "file"}
)

// programName is the shape of an outside program's name. The name is written into the lint file, so
// nothing else is taken: no newline, quote, colon or space could start a rule of its own there.
var programName = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// Parse reads the table from data, then holds it to itself. Every problem it finds is in the error, which
// matches ErrTable, or ErrOption for an option it cannot follow.
func Parse(data []byte, opts ...Option) (*Table, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	extra, err := extraKeys(o.extra)
	if err != nil {
		return nil, err
	}
	doc, err := document(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTable, err)
	}
	p := &parser{extra: extra}
	t := p.table(doc)
	t.pending = p.pending(t, o.pending)
	p.check(t)
	if len(p.bad) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrTable, strings.Join(p.bad, "; "))
	}
	return t, nil
}

// extraKeys sorts the keys Extra named by their place: "" for the top, renders, layers, external and
// programs.
func extraKeys(keys []string) (map[string][]string, error) {
	out := map[string][]string{}
	own := map[string][]string{"": topKeys, "renders": renderKeys, "layers": rowKeys, "external": externalKeys, "programs": programKeys}
	for _, k := range keys {
		place, name, dotted := strings.Cut(k, ".")
		if !dotted {
			place, name = "", k
		}
		known, ok := own[place]
		switch {
		case !ok || name == "" || strings.Contains(name, "."):
			return nil, fmt.Errorf("%w: extra key %q is not a top-level key, renders.<name>, layers.<name>, external.<name> or programs.<name>", ErrOption, k)
		case slices.Contains(known, name):
			return nil, fmt.Errorf("%w: extra key %q is a key the table reads itself", ErrOption, k)
		}
		out[place] = append(out[place], name)
	}
	return out, nil
}

// document is the one YAML document of data, as a mapping. Each mapping in it holds a key once, and no
// node is an alias or carries an anchor: a table is read as it is written.
func document(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file is empty")
		}
		return nil, err
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, errors.New("the file holds more than one document")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the file is not a mapping")
	}
	if err := plain(doc.Content[0]); err != nil {
		return nil, err
	}
	return doc.Content[0], nil
}

// plain refuses an alias, an anchor and a key written twice anywhere below n.
func plain(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return fmt.Errorf("line %d: an anchor or an alias is not read", n.Line)
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return fmt.Errorf("line %d: a key is not text", k.Line)
			}
			if seen[k.Value] {
				return fmt.Errorf("line %d: %s is written twice", k.Line, k.Value)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if err := plain(c); err != nil {
			return err
		}
	}
	return nil
}

// parser gathers the problems of one table.
type parser struct {
	bad   []string
	extra map[string][]string
}

func (p *parser) add(line int, format string, args ...any) {
	p.bad = append(p.bad, fmt.Sprintf("line %d: ", line)+fmt.Sprintf(format, args...))
}

// fault is a problem of the table as a whole, with no line of its own.
func (p *parser) fault(format string, args ...any) {
	p.bad = append(p.bad, fmt.Sprintf(format, args...))
}

// mapping is a YAML mapping node read by its keys.
type mapping struct{ n *yaml.Node }

// get is the value of key, or nil.
func (m mapping) get(key string) *yaml.Node {
	for i := 0; i+1 < len(m.n.Content); i += 2 {
		if m.n.Content[i].Value == key {
			return m.n.Content[i+1]
		}
	}
	return nil
}

// line is the line of key, or the mapping's own when it does not hold the key.
func (m mapping) line(key string) int {
	for i := 0; i+1 < len(m.n.Content); i += 2 {
		if m.n.Content[i].Value == key {
			return m.n.Content[i].Line
		}
	}
	return m.n.Line
}

// keys refuses a key of m that is neither in known nor an extra key of the place, and a missing one of need.
// It returns the extra keys m holds.
func (p *parser) keys(m mapping, where string, known, need, extra []string) map[string]*yaml.Node {
	var out map[string]*yaml.Node
	for i := 0; i+1 < len(m.n.Content); i += 2 {
		k := m.n.Content[i]
		switch {
		case slices.Contains(known, k.Value):
		case slices.Contains(extra, k.Value):
			if out == nil {
				out = map[string]*yaml.Node{}
			}
			out[k.Value] = m.n.Content[i+1]
		default:
			p.add(k.Line, "%s is not a key of %s", k.Value, where)
		}
	}
	for _, k := range need {
		if m.get(k) == nil {
			p.add(m.n.Line, "%s is missing %s", where, k)
		}
	}
	return out
}

// text is the text of key, or "" when m does not hold it. A value that is not text is refused.
func (p *parser) text(m mapping, key string) string {
	v := m.get(key)
	if v == nil {
		return ""
	}
	if v.Kind != yaml.ScalarNode || v.Tag == "!!null" {
		p.add(v.Line, "%s is not text", key)
		return ""
	}
	return v.Value
}

// texts is the list of key, each item text, or nil when m does not hold it. Any other shape is refused.
func (p *parser) texts(m mapping, key string) []string {
	v := m.get(key)
	if v == nil {
		return nil
	}
	if v.Kind != yaml.SequenceNode {
		p.add(v.Line, "%s is not a list", key)
		return nil
	}
	out := make([]string, 0, len(v.Content))
	for _, item := range v.Content {
		if item.Kind != yaml.ScalarNode || item.Tag == "!!null" || item.Value == "" {
			p.add(item.Line, "an item of %s is not text", key)
			continue
		}
		out = append(out, item.Value)
	}
	return out
}

// maps is the list of key, each item a mapping, or nil when m does not hold it. Any other shape is refused.
func (p *parser) maps(m mapping, key string) []mapping {
	v := m.get(key)
	if v == nil {
		return nil
	}
	if v.Kind != yaml.SequenceNode {
		p.add(v.Line, "%s is not a list", key)
		return nil
	}
	var out []mapping
	for _, item := range v.Content {
		if item.Kind != yaml.MappingNode {
			p.add(item.Line, "an item of %s is not a mapping", key)
			continue
		}
		out = append(out, mapping{item})
	}
	return out
}

// sub is the mapping of key, or false when m does not hold it. Any other shape is refused.
func (p *parser) sub(m mapping, key string) (mapping, bool) {
	v := m.get(key)
	if v == nil {
		return mapping{}, false
	}
	if v.Kind != yaml.MappingNode {
		p.add(v.Line, "%s is not a mapping", key)
		return mapping{}, false
	}
	return mapping{v}, true
}

func (p *parser) table(n *yaml.Node) *Table {
	doc := mapping{n}
	t := &Table{}
	t.extra = p.keys(doc, "the table", topKeys, topNeed, p.extra[""])
	t.Module, t.About = p.text(doc, "module"), p.text(doc, "about")
	if r, ok := p.sub(doc, "renders"); ok {
		for k, v := range p.keys(r, "renders", renderKeys, nil, p.extra["renders"]) {
			if t.extra == nil {
				t.extra = map[string]*yaml.Node{}
			}
			t.extra["renders."+k] = v
		}
		t.DocFile, t.LintFile = p.text(r, "doc"), p.text(r, "lint")
		t.LintBase, t.LintProject = p.text(r, "lint-base"), p.text(r, "lint-project")
		if (t.LintBase == "") != (t.LintProject == "") || t.LintBase != "" && t.LintFile == "" {
			p.add(r.n.Line, "renders: lint-base and lint-project are named together, and only with lint")
		}
	}
	if v := doc.get("layers"); v != nil && (v.Kind != yaml.SequenceNode || len(v.Content) == 0) {
		p.add(v.Line, "layers is not a list of rows")
	}
	for _, m := range p.maps(doc, "layers") {
		t.Rows = append(t.Rows, p.row(m))
	}
	if e, ok := p.sub(doc, "effects"); ok {
		p.keys(e, "effects", effectKeys, []string{"why", "packages"}, nil)
		t.Effects, t.EffectsWhy, t.EffectCalls = p.texts(e, "packages"), p.text(e, "why"), p.texts(e, "calls")
	}
	p.externals(doc, t)
	for _, m := range p.maps(doc, "programs") {
		held := p.keys(m, "a program", programKeys, []string{"program", "adapter"}, p.extra["programs"])
		pr := Program{Name: p.text(m, "program"), Adapter: p.text(m, "adapter"), File: p.text(m, "file")}
		if m.get("file") != nil && !plainGoFile(pr.File) {
			p.add(m.line("file"), "program %s: file %q is no plain non-test .go file name", pr.Name, pr.File)
		}
		if held != nil {
			pr.extra = &held
		}
		t.Programs = append(t.Programs, pr)
	}
	return t
}

// row reads one row of layers.
func (p *parser) row(m mapping) Row {
	r := Row{Layer: p.text(m, "layer"), Kind: p.text(m, "kind")}
	r.extra = p.keys(m, "a row", rowKeys, rowNeed, p.extra["layers"])
	r.Packages, r.Patterns, r.Carves = p.texts(m, "packages"), p.texts(m, "patterns"), p.texts(m, "carves")
	r.Holds, r.May, r.Std, r.Why = p.text(m, "holds"), p.texts(m, "may"), p.texts(m, "std"), p.text(m, "why")
	if m.get("kind") != nil && !slices.Contains(kinds, r.Kind) {
		p.add(m.line("kind"), "layer %s: kind %q is not one of %s", r.Layer, r.Kind, strings.Join(kinds, ", "))
	}
	if (r.Kind == KindPure) != (m.get("std") != nil) {
		p.add(m.n.Line, "layer %s: a pure layer, and only a pure layer, lists its standard packages in std", r.Layer)
	}
	return r
}

// plainGoFile is a bare non-test Go file name of lower-case letters, digits and underscores: no path, no
// glob character, no brace or comma that a depguard glob would read, no leading dot.
func plainGoFile(f string) bool {
	stem, ok := strings.CutSuffix(f, ".go")
	if !ok || stem == "" || strings.HasSuffix(stem, "_test") {
		return false
	}
	return !strings.ContainsFunc(stem, func(r rune) bool {
		return r != '_' && (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

// externals reads the external rows into t. A library has one row: a path written twice is refused, since
// Owner reads only one; a second owner is an also of the one row.
func (p *parser) externals(doc mapping, t *Table) {
	seen := map[string]bool{}
	for _, m := range p.maps(doc, "external") {
		held := p.keys(m, "a library", externalKeys, []string{"path"}, p.extra["external"])
		ext := External{Path: p.text(m, "path"), Owner: p.text(m, "owner"), Why: p.text(m, "why"),
			Within: p.texts(m, "within"), Replaces: p.texts(m, "replaces"), extra: held}
		if seen[ext.Path] {
			p.add(m.n.Line, "external: %s is listed twice: a library has one owner row, and a second owner is an also of it", ext.Path)
		}
		seen[ext.Path] = true
		if v := m.get("pure"); v != nil {
			if v.Kind != yaml.ScalarNode || v.Tag != "!!bool" {
				p.add(v.Line, "%s: pure is not true or false", ext.Path)
			}
			ext.Pure = v.Tag == "!!bool" && v.Value == "true"
		}
		p.also(m, &ext)
		if ext.Owner == "" && ext.Why == "" {
			p.add(m.n.Line, "%s: a library with no owner says why", ext.Path)
		}
		t.External = append(t.External, ext)
	}
}

// also reads the other owners of a library: a list of mappings, each an owner with an until or a why,
// neither blank. Any other shape is refused, not dropped.
func (p *parser) also(m mapping, ext *External) {
	for _, a := range p.maps(m, "also") {
		p.keys(a, "an also", alsoKeys, []string{"owner"}, nil)
		al := Also{Owner: p.text(a, "owner"), Until: p.text(a, "until"), Why: p.text(a, "why"), Files: p.alsoFiles(a, ext.Path)}
		switch {
		case a.get("until") != nil && strings.TrimSpace(al.Until) == "", a.get("why") != nil && strings.TrimSpace(al.Why) == "":
			p.add(a.n.Line, "%s: also %s has a blank until or why", ext.Path, al.Owner)
		case (al.Until == "") == (al.Why == ""):
			p.add(a.n.Line, "%s: also %s names an until or a why, one of the two", ext.Path, al.Owner)
		}
		ext.Also = append(ext.Also, al)
	}
}

// alsoFiles reads the files of an also: a list of file names in the owner's folder, or TestsOnly for its
// test files. Any other shape is refused, not dropped.
func (p *parser) alsoFiles(a mapping, path string) []string {
	v := a.get("files")
	if v == nil {
		return nil
	}
	if v.Kind != yaml.SequenceNode || len(v.Content) == 0 {
		p.add(v.Line, "%s: the files of also %s are a list of file names or tests", path, p.text(a, "owner"))
		return nil
	}
	var out []string
	for _, item := range v.Content {
		f := item.Value
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || f != TestsOnly && (!strings.HasSuffix(f, ".go") || f == ".go" || strings.ContainsAny(f, "/*?[]{}\\,")) || slices.Contains(out, f) {
			p.add(item.Line, "%s: the files of also %s hold %q, which is not tests or a file name ending in .go, or is named twice", path, p.text(a, "owner"), f)
			continue
		}
		out = append(out, f)
	}
	return out
}

// pending holds the packages Pending named to the rows: each names a layer that is a row, is in no row, and
// is named once.
func (p *parser) pending(t *Table, named []pending) map[string][]string {
	if len(named) == 0 {
		return nil
	}
	out := map[string][]string{}
	once := map[string]string{}
	for _, pn := range named {
		if !slices.ContainsFunc(t.Rows, func(r Row) bool { return r.Layer == pn.layer }) {
			p.fault("pending: layer %s is no row", pn.layer)
		}
		for _, pkg := range pn.pkgs {
			if r := t.RowOf(pkg); r != nil {
				p.fault("%s is pending and is in layer %s already", pkg, r.Layer)
			}
			if prev, twice := once[pkg]; twice {
				p.fault("%s is pending twice, for layers %s and %s", pkg, prev, pn.layer)
			}
			once[pkg] = pn.layer
			out[pn.layer] = append(out[pn.layer], pkg)
		}
	}
	return out
}
