package words

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"mvdan.cc/sh/v3/syntax"
)

// A script's command that one of the three images lacks: it runs where the script was written and
// not on the next system.

const toolID = "script-tool"

// ownTool marks a project's line "tool | name | reason": a command the project means to call.
const ownTool = "declared:"

// declare spares the hits of the tools the project's words file declares. On a run of the whole tree
// a line that spares nothing is a problem, so that none stays dead.
func declare(got result, own []word, file string, whole bool) result {
	used := map[string]bool{}
	for _, w := range own {
		if w.match == ownTool {
			used[w.word] = false
		}
	}
	got.hits = slices.DeleteFunc(got.hits, func(h hit) bool {
		if _, ok := used[h.text]; !ok || h.id != toolID {
			return false
		}
		used[h.text] = true
		return true
	})
	for _, name := range slices.Sorted(maps.Keys(used)) {
		switch {
		case slices.Contains(commands(), name):
			got.broken = append(got.broken, fmt.Sprintf("%s: tool %s is on every one of the three systems, so its line is dead", file, name))
		case slices.Contains(got.pinned, name):
			got.broken = append(got.broken, fmt.Sprintf("%s: tool %s is Go's or one tools.yaml declares, so its line is dead", file, name))
		case whole && !used[name]:
			got.broken = append(got.broken, fmt.Sprintf("%s: tool %s: no script the check reads calls it, so its line is dead", file, name))
		}
	}
	return got
}

func toolWord() word {
	return word{
		id: toolID, since: "v0.36.0", kind: "tool",
		why: "a command that not every one of the Linux, macOS and Windows images has",
		use: "a command all three have, a file of the repository, or a tool tools.yaml or the words file declares" +
			" (a function of a sourced file is not known here, and is declared on a line of the words file too)",
	}
}

//go:embed commands.txt
var commandsText string

// commands are the lines of commands.txt.
func commands() []string {
	var out []string
	for line := range strings.Lines(commandsText) {
		if line = strings.TrimSuffix(line, "\n"); line != "" && !strings.HasPrefix(line, "# ") {
			out = append(out, line)
		}
	}
	return out
}

// declaredTools are the ids of the tools a pins file declares, and Go's own, which go.mod declares.
func declaredTools(pins []byte) ([]string, error) {
	var f struct {
		Tools []struct {
			ID string `yaml:"id"`
		} `yaml:"tools"`
	}
	if err := yaml.Unmarshal(pins, &f); err != nil {
		return nil, fmt.Errorf("tools.yaml does not parse: %w", err)
	}
	out := []string{"go", "gofmt"}
	for _, t := range f.Tools {
		out = append(out, t.ID)
	}
	return out, nil
}

// templateWord stands for what a template prints.
const templateWord = "TEMPLATED"

// commandWords checks each command word of a script: a builtin or another listed command, a
// function of the script, a path, or a declared tool.
func (t *temps) commandWords(f *syntax.File, off int) {
	functions := map[string]bool{}
	syntax.Walk(f, func(n syntax.Node) bool {
		if d, ok := n.(*syntax.FuncDecl); ok && d.Name != nil {
			functions[d.Name.Value] = true
		}
		return true
	})
	syntax.Walk(f, func(n syntax.Node) bool {
		if c, ok := n.(*syntax.CallExpr); ok {
			t.command(c.Args, off, functions)
		}
		return true
	})
}

// command checks the command words of one call, which is several where one runs the next.
func (t *temps) command(args []*syntax.Word, off int, functions map[string]bool) {
	for len(args) > 0 {
		line := off + int(args[0].Pos().Line())
		name, known := literal(args[0])
		if !known || strings.Contains(name, templateWord) {
			t.note(line, "a command named by a variable or a template is not checked")
			return
		}
		switch {
		case strings.Contains(name, "/") || functions[name] || t.known[name]:
		case t.parted[line]:
			t.note(line, "a command on a line a template's else parts is not checked")
		default:
			t.hits = append(t.hits, hit{t.rel, line, toolID, name})
		}
		switch name {
		case "command", "env", "exec", "nohup", "time", "xargs": // each runs the command named after it
			args = after(name, args[1:])
		default:
			return
		}
	}
}

// after is the command that by runs: what follows its flags and, for env, its assignments.
func after(by string, args []*syntax.Word) []*syntax.Word {
	for len(args) > 0 {
		s, known := literal(args[0])
		switch {
		case by == "command" && known && (s == "-v" || s == "-V"):
			return nil
		case known && strings.HasPrefix(s, "-"):
			if len(args) > 1 && takesNext(by, s) {
				args = args[1:]
			}
		case by == "env" && strings.Contains(printed(args[0]), "="):
		default:
			return args
		}
		args = args[1:]
	}
	return nil
}

// takesNext is whether the flag of by is given its value in the word after it.
func takesNext(by, flag string) bool {
	switch by {
	case "env":
		return flag == "-u" || flag == "-C"
	case "xargs":
		return len(flag) == 2 && strings.ContainsAny(flag[1:], "nILPdsEa")
	}
	return false
}

// literal is the text of a word that holds no expansion, its quotes taken off.
func literal(w *syntax.Word) (string, bool) {
	var out strings.Builder
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			out.WriteString(strings.ReplaceAll(x.Value, `\`, ""))
		case *syntax.SglQuoted:
			out.WriteString(x.Value)
		case *syntax.DblQuoted:
			s, ok := literal(&syntax.Word{Parts: x.Parts})
			if !ok {
				return "", false
			}
			out.WriteString(s)
		default:
			return "", false
		}
	}
	return out.String(), true
}
