package layers

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The lint file is written whole from three inputs: a shared base, the project's own text and the table.
// The base names each place a project may change with a pair of comment lines,
//
//	# slot <name> begin
//	# slot <name> end
//
// and what lies between them is the base's default. The project file is a mapping from a slot's name to
// the text that takes the default's place; a slot the project does not name keeps the default. The slot
// lines are not written to the lint file. Two slots are the table's, whether or not the project names
// them: SlotLayerRows and SlotExclusions.
const (
	slotPrefix = "# slot "
	slotBegin  = " begin"
	slotEnd    = " end"
)

// The slots the table fills. A project's text for SlotLayerRows is what stands before the generated block;
// SlotExclusions takes no text.
const (
	SlotLayerRows  = "layer-rows"
	SlotExclusions = "exclusions-generated"
)

// ProgramsToken in a project's text is written out as the files of the programs' adapters, as quoted
// depguard globs for a files list: ProgramGlobs.
const ProgramsToken = "{{programs}}"

// ErrSlots is a base and a project that do not fit: a slot never ended, begun twice or ended unbegun, a
// slot the table fills missing from the base, text for a slot the base does not have or that takes none,
// or a project file that is no mapping of slot names to text.
var ErrSlots = errors.New("the base and the project do not fit")

// Join is the lint file the base and the project make, with the table's blocks in their slots and filled.
// extra is as Lint takes it.
func (t *Table) Join(base, project []byte, extra ...string) ([]byte, error) {
	text, err := projectText(project)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name(t.LintProject, "the project lint file"), err)
	}
	baseName := name(t.LintBase, "the base lint file")
	lines := strings.SplitAfter(string(base), "\n")
	var out []string
	seen := map[string]bool{}
	for i := 0; i < len(lines); i++ {
		slot, indent, ok := slotLine(lines[i], slotBegin)
		if !ok {
			if _, _, stray := slotLine(lines[i], slotEnd); stray {
				return nil, fmt.Errorf("%s: %w: line %d ends a slot that was not begun", baseName, ErrSlots, i+1)
			}
			out = append(out, lines[i])
			continue
		}
		if seen[slot] {
			return nil, fmt.Errorf("%s: %w: slot %s is there twice", baseName, ErrSlots, slot)
		}
		seen[slot] = true
		end := slices.IndexFunc(lines[i+1:], func(l string) bool { n, _, ok := slotLine(l, slotEnd); return ok && n == slot })
		if end < 0 {
			return nil, fmt.Errorf("%s: %w: slot %s is never ended", baseName, ErrSlots, slot)
		}
		filled, err := t.fill(slot, indent, lines[i+1:i+1+end], text)
		if err != nil {
			return nil, err
		}
		out = append(out, filled...)
		i += end + 1
	}
	for _, slot := range slices.Sorted(maps.Keys(text)) {
		if !seen[slot] {
			return nil, fmt.Errorf("%s: %w: it names slot %s, which %s does not have", name(t.LintProject, "the project lint file"), ErrSlots, slot, baseName)
		}
	}
	for _, slot := range []string{SlotLayerRows, SlotExclusions} {
		if !seen[slot] {
			return nil, fmt.Errorf("%s: %w: it has no slot %s, which the table fills", baseName, ErrSlots, slot)
		}
	}
	return t.Lint([]byte(strings.Join(out, "")), extra...)
}

// fill is the lines a slot becomes: the project's text for it, or the base's default in body, with the
// table's markers where the table fills the slot.
func (t *Table) fill(slot, indent string, body []string, text map[string]string) ([]string, error) {
	given, named := text[slot]
	switch {
	case slot == SlotExclusions:
		if named {
			return nil, fmt.Errorf("%s: %w: slot %s is filled from the table and takes no text", name(t.LintProject, "the project lint file"), ErrSlots, slot)
		}
		if len(t.ProgramAdapters()) == 0 {
			return nil, nil
		}
		return []string{indent + ProgramsBeginMark + "\n", indent + ProgramsEndMark + "\n"}, nil
	case slot == SlotLayerRows:
		lead := body
		if named {
			lead = indented(t.expand(given), indent)
		}
		return append(slices.Clone(lead), indent+BeginMark+"\n", indent+EndMark+"\n"), nil
	case named:
		return indented(t.expand(given), indent), nil
	}
	return body, nil
}

// slotLine reads a slot line of the given kind: its slot's name and its indent.
func slotLine(l, kind string) (slot, indent string, ok bool) {
	trimmed := strings.TrimSpace(l)
	if !strings.HasPrefix(trimmed, slotPrefix) || !strings.HasSuffix(trimmed, kind) {
		return "", "", false
	}
	slot = strings.TrimSuffix(strings.TrimPrefix(trimmed, slotPrefix), kind)
	if slot == "" || strings.ContainsAny(slot, " \t") {
		return "", "", false
	}
	return slot, l[:len(l)-len(strings.TrimLeft(l, " "))], true
}

// expand is text with the programs' token written out.
func (t *Table) expand(text string) string {
	return strings.ReplaceAll(text, ProgramsToken, t.ProgramGlobs())
}

// ProgramGlobs are the files of the programs' adapters as quoted depguard globs joined by commas, each the
// whole package or, where the table names a file, that file alone: the places that may start a program.
func (t *Table) ProgramGlobs() string {
	var globs []string
	for _, pr := range t.Programs {
		g := `"!**/` + pr.Adapter + `/**"`
		if pr.File != "" {
			g = `"!**/` + pr.Adapter + "/" + pr.File + `"`
		}
		if !slices.Contains(globs, g) {
			globs = append(globs, g)
		}
	}
	return strings.Join(globs, ", ")
}

// indented is text's lines, each behind indent unless it is empty.
func indented(text, indent string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(strings.TrimSuffix(text, "\n"), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			lines[i] = indent + l
		}
	}
	lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\n") + "\n"
	return lines
}

// projectText reads the project file: a mapping from slot name to text, each name once. An empty file
// names no slot.
func projectText(project []byte) (map[string]string, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(project, &n); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSlots, err)
	}
	out := map[string]string{}
	if n.Kind == 0 {
		return out, nil
	}
	m := n.Content[0]
	if m.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: it is not a mapping of slot names to text", ErrSlots)
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if _, twice := out[k.Value]; twice {
			return nil, fmt.Errorf("%w: slot %s is named twice", ErrSlots, k.Value)
		}
		if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!str" {
			return nil, fmt.Errorf("%w: slot %s is not text", ErrSlots, k.Value)
		}
		out[k.Value] = v.Value
	}
	return out, nil
}

// name is f, or what when f is empty.
func name(f, what string) string {
	if f == "" {
		return what
	}
	return f
}
