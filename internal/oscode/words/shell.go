package words

import (
	"bytes"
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
		use: "set all three; in Go, go-proc's proc.TempEnv(dir) gives them",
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

// field is the value of key in the mapping m, nil where there is none.
func field(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// values is the values of a mapping.
func values(m *yaml.Node) []*yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	var out []*yaml.Node
	for i := 1; i < len(m.Content); i += 2 {
		out = append(out, m.Content[i])
	}
	return out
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
	if m == nil || m.Kind != yaml.MappingNode {
		return names
	}
	line := 0
	for i := 0; i+1 < len(m.Content); i += 2 {
		names[m.Content[i].Value] = true
		if m.Content[i].Value == "TMPDIR" {
			line = m.Content[i].Line
		}
	}
	if line > 0 && !all(names) {
		t.add(line)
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
	src := control.ReplaceAllString(otherwise.ReplaceAllString(n.Value, " ; "), " ")
	return t.script(templated.ReplaceAllString(src, "x"), off, beside)
}

// steps reads the steps of a job or of a composite action. shell is their default, on their runner.
func (t *temps) steps(of *yaml.Node, shell, on string) error {
	if of == nil || of.Kind != yaml.SequenceNode {
		return nil
	}
	for _, s := range of.Content {
		beside := t.env(field(s, "env"))
		run := field(s, "run")
		if run == nil {
			continue
		}
		with := shell
		if own := text(field(s, "shell")); own != "" {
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
	t.env(field(root, "env"))
	shell := text(field(field(field(root, "defaults"), "run"), "shell"))
	if err := t.steps(field(field(root, "runs"), "steps"), shell, ""); err != nil {
		return err
	}
	for _, job := range values(field(root, "jobs")) {
		t.env(field(job, "env"))
		with := shell
		if own := text(field(field(field(job, "defaults"), "run"), "shell")); own != "" {
			with = own
		}
		if err := t.steps(field(job, "steps"), with, text(field(job, "runs-on"))); err != nil {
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
		if c.Kind != yaml.MappingNode {
			if err := t.block(c, beside); err != nil {
				return err
			}
			continue
		}
		own := t.env(field(c, "env"))
		maps.Copy(own, beside)
		for _, k := range []string{"cmd", "sh"} {
			if err := t.block(field(c, k), own); err != nil {
				return err
			}
		}
	}
	return nil
}

// taskfile reads a Taskfile: each env: and each command.
func (t *temps) taskfile(root *yaml.Node) error {
	global := t.env(field(root, "env"))
	for _, task := range values(field(root, "tasks")) {
		if task.Kind != yaml.MappingNode { // a task written as its command, or as the list of them
			if err := t.commands(task, global); err != nil {
				return err
			}
			continue
		}
		beside := t.env(field(task, "env"))
		maps.Copy(beside, global)
		for _, k := range []string{"cmd", "cmds", "status"} {
			if err := t.commands(field(task, k), beside); err != nil {
				return err
			}
		}
	}
	return nil
}

// scanTemps reads a script, a Taskfile or a workflow for TMPDIR set alone.
func scanTemps(rel string, src []byte) ([]hit, []string, error) {
	t := &temps{rel: rel}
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
	return t.hits, t.notes, err
}
