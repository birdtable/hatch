package words

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"mvdan.cc/sh/v3/syntax"
)

// TMPDIR set alone: Windows reads TMP and TEMP, so what runs there keeps its own temp folder.

const tmpID = "tmpdir-alone"

func tmpWord() word {
	return word{
		id: tmpID, since: "v0.35.0", kind: "temp",
		why: "TMPDIR is set without TMP and TEMP, which Windows reads",
		use: "all three; in Go, go-proc's proc.TempEnv(dir) gives them",
	}
}

var (
	taskfileName = regexp.MustCompile(`(?i)^(.+\.)?taskfile(\.[A-Za-z0-9_-]+)?\.ya?ml$`)
	// A template's control action prints nothing, and any other stands for a word. An else parts two
	// commands, only one of which is printed.
	otherwise = regexp.MustCompile(`;?[ \t]*\{\{-?\s*else\b.*?\}\}`)
	control   = regexp.MustCompile(`\{\{-?\s*(if|else|end|range|with|define|block|template)\b.*?\}\}`)
	templated = regexp.MustCompile(`\$?\{\{.*?\}\}`)
	shebang   = regexp.MustCompile(`^#![^\n]*\b(ba|da|z)?sh\b`)
)

func isWorkflow(rel string) bool {
	ext := path.Ext(rel)
	if ext != ".yml" && ext != ".yaml" {
		return false
	}
	return path.Dir(rel) == ".github/workflows" ||
		strings.HasPrefix(rel, ".github/actions/") && strings.TrimSuffix(path.Base(rel), ext) == "action"
}

func isTaskfile(rel string) bool { return taskfileName.MatchString(path.Base(rel)) }

// isShell is whether a file is a script of a Unix shell, by its name, or by its first line when its
// name has no extension.
func isShell(rel string, src []byte) bool {
	switch path.Ext(rel) {
	case ".sh", ".bash":
		return true
	case "":
		return shebang.Match(src)
	}
	return false
}

// A temps reads one file for TMPDIR set alone.
type temps struct {
	rel   string
	hits  []hit
	notes []string
	seen  map[*yaml.Node]bool // the env: keys that have given their hit
	// given is, for a script, the hits each of its lines has given.
	given  map[*yaml.Node]map[int]int
	walked int             // the pairs and merged mappings read in this file
	known  map[string]bool // the listed commands and the declared tools
	parted map[int]bool    // the lines a template's else parts
}

func (t *temps) add(line int) {
	t.hits = append(t.hits, hit{t.rel, line, tmpID, "TMPDIR"})
}

// all is whether TMP and TEMP are among names.
func all(names map[string]bool) bool { return names["TMP"] && names["TEMP"] }

// A setting is a line that sets TMPDIR, with what is set for its one command alone.
type setting struct {
	line int
	also map[string]bool
}

// printed is a word as it is written.
func printed(w *syntax.Word) string {
	var b bytes.Buffer
	if err := syntax.NewPrinter().Print(&b, w); err != nil {
		return ""
	}
	return b.String()
}

// declared reads export, readonly, local and declare: what they set holds for the script.
func declared(c *syntax.DeclClause, off int, shell map[string]bool) []setting {
	var sets []setting
	for _, a := range c.Args {
		if a.Name == nil || a.Naked {
			continue
		}
		shell[a.Name.Value] = true
		if a.Name.Value == "TMPDIR" {
			sets = append(sets, setting{line: off + int(a.Pos().Line())})
		}
	}
	return sets
}

// called reads a command: its own assignments, those env gives it, and the lines echo adds to
// GITHUB_ENV.
func called(s *syntax.Stmt, c *syntax.CallExpr, off int, shell map[string]bool) []setting {
	own := map[string]bool{}
	at := 0
	assign := func(name string, pos syntax.Pos) {
		own[name] = true
		if name == "TMPDIR" {
			at = off + int(pos.Line())
		}
	}
	for _, a := range c.Assigns {
		if a.Name != nil {
			assign(a.Name.Value, a.Pos())
		}
	}
	toEnv := slices.ContainsFunc(s.Redirs, func(r *syntax.Redirect) bool {
		return r.Word != nil && strings.Contains(printed(r.Word), "GITHUB_ENV")
	})
	if len(c.Args) > 0 && (c.Args[0].Lit() == "env" || toEnv) {
		for _, a := range c.Args[1:] {
			if name, _, ok := strings.Cut(strings.Trim(printed(a), `"'`), "="); ok {
				assign(name, a.Pos())
			}
		}
	}
	whole := len(c.Args) == 0 || toEnv // the assignment stands for the script, or for the job
	if whole {
		maps.Copy(shell, own)
	}
	switch {
	case at == 0:
		return nil
	case whole:
		return []setting{{line: at}}
	}
	return []setting{{line: at, also: own}}
}

// script reads src, a shell script that starts after the line off of its file. beside is what is set
// around it.
func (t *temps) script(src string, off int, beside map[string]bool) error {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		return fmt.Errorf("%s: the script at line %d does not parse: %w", t.rel, off+1, err)
	}
	t.commandWords(f, off)
	shell := map[string]bool{} // set for the whole script
	maps.Copy(shell, beside)
	var sets []setting
	syntax.Walk(f, func(n syntax.Node) bool {
		if s, ok := n.(*syntax.Stmt); ok {
			switch c := s.Cmd.(type) {
			case *syntax.DeclClause:
				sets = append(sets, declared(c, off, shell)...)
			case *syntax.CallExpr:
				sets = append(sets, called(s, c, off, shell)...)
			}
		}
		return true
	})
	for _, s := range sets {
		names := map[string]bool{}
		maps.Copy(names, shell)
		maps.Copy(names, s.also)
		if !all(names) {
			t.add(s.line)
		}
	}
	return nil
}

// merges bounds the mappings merged one into another, and mapped what is read through them in one
// file: a mapping may merge itself, and more than once.
const (
	merges = 16
	mapped = 100000
)

// behind is the node n stands for, through an alias.
func behind(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// A pair is a key of a mapping and its value.
type pair struct{ key, value *yaml.Node }

// pairs are what the mapping m holds, with what it merges in by <<, each value followed through its
// alias. An own key stands over a merged one.
func (t *temps) pairs(m *yaml.Node, depth int) []pair {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	if t.walked += 1 + len(m.Content)/2; t.walked > mapped {
		return nil
	}
	var own, merged []pair
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], behind(m.Content[i+1])
		if k.Value != "<<" {
			own = append(own, pair{k, v})
			continue
		}
		from := []*yaml.Node{v}
		if v != nil && v.Kind == yaml.SequenceNode {
			from = v.Content
		}
		t.walked += len(from)
		for _, f := range from {
			if f = behind(f); depth >= merges || f == nil || f.Kind != yaml.MappingNode {
				t.note(k.Line, "what is merged here is not read")
				continue
			}
			merged = append(merged, t.pairs(f, depth+1)...)
		}
	}
	for _, p := range merged {
		if !slices.ContainsFunc(own, func(o pair) bool { return o.key.Value == p.key.Value }) {
			own = append(own, p)
		}
	}
	return own
}

// note says once what was not read at a line.
func (t *temps) note(line int, what string) {
	if n := fmt.Sprintf("%s:%d: %s", t.rel, line, what); !slices.Contains(t.notes, n) {
		t.notes = append(t.notes, n)
	}
}

// field is the value of key in the mapping m, nil where there is none.
func (t *temps) field(m *yaml.Node, key string) *yaml.Node {
	for _, p := range t.pairs(m, 0) {
		if p.key.Value == key {
			return p.value
		}
	}
	return nil
}

// values is the values of a mapping.
func (t *temps) values(m *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for _, p := range t.pairs(m, 0) {
		out = append(out, p.value)
	}
	return out
}

// once keeps of what read reads of n what no earlier use of n gave. A node an alias repeats is one
// place in the file, and each use of it is judged with its own names.
func (t *temps) once(n *yaml.Node, read func() error) error {
	had := len(t.hits)
	err := read()
	if t.given[n] == nil {
		t.given[n] = map[int]int{}
	}
	now := map[int]int{}
	kept := t.hits[:had]
	for _, h := range t.hits[had:] {
		if now[h.line]++; now[h.line] > t.given[n][h.line] {
			t.given[n][h.line] = now[h.line]
			kept = append(kept, h)
		}
	}
	t.hits = kept
	return err
}

func text(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// env reads an env: mapping: the names it sets, with a hit where TMPDIR is there alone.
func (t *temps) env(m *yaml.Node) map[string]bool {
	names := map[string]bool{}
	var tmpdir *yaml.Node
	for _, p := range t.pairs(m, 0) {
		names[p.key.Value] = true
		if p.key.Value == "TMPDIR" {
			tmpdir = p.key
		}
	}
	if tmpdir != nil && !all(names) && !t.seen[tmpdir] {
		t.seen[tmpdir] = true
		t.add(tmpdir.Line)
	}
	return names
}

// block reads a scalar that is a shell script, its templates put aside.
func (t *temps) block(n *yaml.Node, beside map[string]bool) error {
	if n == nil || n.Kind != yaml.ScalarNode {
		return nil
	}
	off := n.Line - 1
	if n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		off = n.Line // the text starts below its mark
	}
	line := off
	for text := range strings.Lines(n.Value) {
		if line++; otherwise.MatchString(text) {
			t.parted[line] = true
		}
	}
	src := control.ReplaceAllString(otherwise.ReplaceAllString(n.Value, " ; "), " ")
	return t.once(n, func() error { return t.script(templated.ReplaceAllString(src, templateWord), off, beside) })
}

// steps reads the steps of a job or of a composite action. shell is their default, on their runner.
func (t *temps) steps(of *yaml.Node, shell, on string) error {
	if of == nil || of.Kind != yaml.SequenceNode {
		return nil
	}
	for _, s := range of.Content {
		s = behind(s)
		beside := t.env(t.field(s, "env"))
		run := t.field(s, "run")
		if run == nil {
			continue
		}
		with := shell
		if own := text(t.field(s, "shell")); own != "" {
			with = own
		}
		if with == "" && strings.Contains(strings.ToLower(on), "windows") {
			with = "pwsh"
		}
		if first, _, _ := strings.Cut(with, " "); first != "" && first != "bash" && first != "sh" {
			t.notes = append(t.notes, fmt.Sprintf("%s:%d: a block for %s is not read", t.rel, run.Line, first))
			continue
		}
		if err := t.block(run, beside); err != nil {
			return err
		}
	}
	return nil
}

// workflow reads a workflow or a composite action: each env: and each run: of a Unix shell.
func (t *temps) workflow(root *yaml.Node) error {
	t.env(t.field(root, "env"))
	shell := text(t.field(t.field(t.field(root, "defaults"), "run"), "shell"))
	if err := t.steps(t.field(t.field(root, "runs"), "steps"), shell, ""); err != nil {
		return err
	}
	for _, job := range t.values(t.field(root, "jobs")) {
		t.env(t.field(job, "env"))
		with := shell
		if own := text(t.field(t.field(t.field(job, "defaults"), "run"), "shell")); own != "" {
			with = own
		}
		if err := t.steps(t.field(job, "steps"), with, text(t.field(job, "runs-on"))); err != nil {
			return err
		}
	}
	return nil
}

// commands reads a task's command, or its list of them.
func (t *temps) commands(n *yaml.Node, beside map[string]bool) error {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.ScalarNode {
		return t.block(n, beside)
	}
	for _, c := range n.Content {
		c = behind(c)
		if c.Kind != yaml.MappingNode {
			if err := t.block(c, beside); err != nil {
				return err
			}
			continue
		}
		own := t.env(t.field(c, "env"))
		maps.Copy(own, beside)
		for _, k := range []string{"cmd", "sh", "defer"} {
			if err := t.block(t.field(c, k), own); err != nil {
				return err
			}
		}
	}
	return nil
}

// taskfile reads a Taskfile: each env: and each command.
func (t *temps) taskfile(root *yaml.Node) error {
	global := t.env(t.field(root, "env"))
	for _, task := range t.values(t.field(root, "tasks")) {
		if task.Kind != yaml.MappingNode { // a task written as its command, or as the list of them
			if err := t.commands(task, global); err != nil {
				return err
			}
			continue
		}
		beside := t.env(t.field(task, "env"))
		maps.Copy(beside, global)
		for _, k := range []string{"cmd", "cmds", "status"} {
			if err := t.commands(t.field(task, k), beside); err != nil {
				return err
			}
		}
	}
	return nil
}

// scanTemps reads a script, a Taskfile or a workflow for TMPDIR set alone and for commands that not
// every image has. tools are those the project declares.
func scanTemps(rel string, src []byte, tools ...string) ([]hit, []string, error) {
	t := &temps{rel: rel, seen: map[*yaml.Node]bool{}, given: map[*yaml.Node]map[int]int{}, known: map[string]bool{}, parted: map[int]bool{}}
	for _, c := range slices.Concat(commands(), tools) {
		t.known[c] = true
	}
	workflow, taskfile := isWorkflow(rel), isTaskfile(rel)
	if !workflow && !taskfile {
		if !isShell(rel, src) {
			return nil, nil, nil
		}
		err := t.script(string(src), 0, nil)
		return t.hits, t.notes, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, nil, fmt.Errorf("%s does not parse: %w", rel, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil, nil
	}
	read := t.workflow
	if taskfile {
		read = t.taskfile
	}
	err := read(doc.Content[0])
	if err == nil && t.walked > mapped {
		err = fmt.Errorf("%s is not read: more is merged into its mappings than is read", rel)
	}
	slices.SortStableFunc(t.hits, func(a, b hit) int { return cmp.Compare(a.line, b.line) })
	return t.hits, t.notes, err
}
