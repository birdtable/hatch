package words

// Two faults that no one word says. A test that sets HOME and not USERPROFILE keeps the home of whoever
// runs it on Windows, and a program built under a name with no .exe does not start there.

import (
	"go/ast"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	// matchHome is a row "SET TWIN": a test's function that sets the first variable and not the second.
	matchHome = "home"
	// matchOutput is a row for a go build in a Taskfile or a shell script whose -o has no .exe.
	matchOutput = "output"
)

// homeAlone adds a hit where fn, a test's, sets a home row's variable for the process, by name or in a
// loop over a list of names, and not its twin. A child's variables, "NAME=" in a list or a map, are not
// judged.
func (r *reader) homeAlone(fn *ast.FuncDecl) {
	if fn.Body == nil || !strings.HasSuffix(r.rel, "_test.go") {
		return
	}
	set := map[string]ast.Node{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if setsVariable(x) {
				if s, ok := r.fold(x.Args[0], 0, &join{}); ok {
					set[s] = x
				}
			}
		case *ast.RangeStmt:
			for _, s := range r.setInTurn(x) {
				set[s] = x
			}
		}
		return true
	})
	for _, w := range r.table {
		if w.match != matchHome {
			continue
		}
		home, twin, _ := strings.Cut(w.word, " ")
		if set[home] != nil && set[twin] == nil {
			r.add(w, set[home], home)
		}
	}
}

func setsVariable(call *ast.CallExpr) bool {
	return calledName(call) == "Setenv" && len(call.Args) == 2
}

// setInTurn is the names a loop over a list written in the code sets, each in its turn: the list's values
// or its keys, whichever the loop hands to Setenv.
func (r *reader) setInTurn(x *ast.RangeStmt) []string {
	list, ok := x.X.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	keys, values := setsInBody(x.Body, x.Key), setsInBody(x.Body, x.Value)
	var out []string
	for _, e := range list.Elts {
		kv, pair := e.(*ast.KeyValueExpr)
		switch {
		case pair && keys:
			e = kv.Key
		case pair && values:
			e = kv.Value
		case pair || !values:
			continue
		}
		if s, ok := r.fold(e, 0, &join{}); ok {
			out = append(out, s)
		}
	}
	return out
}

// setsInBody is whether a call in body sets the variable that loop variable v names.
func setsInBody(body *ast.BlockStmt, v ast.Expr) bool {
	id, ok := v.(*ast.Ident)
	if !ok {
		return false
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if call, is := n.(*ast.CallExpr); is && setsVariable(call) {
			a, is := call.Args[0].(*ast.Ident)
			found = found || is && a.Obj != nil && a.Obj == id.Obj
		}
		return true
	})
	return found
}

var (
	// goBuilds opens a go build, or a go test -c, which builds one too.
	goBuilds = regexp.MustCompile(`\bgo\s+(?:-C\s+(?:` + shellWord + `)\s+)?(?:build|test)\b`)
	// blank is what stands between two words of one command: a new line only after a backslash.
	blank = regexp.MustCompile(`^(?:[ \t]|\\\n)+`)
	// argument is the next word of a command, or a redirection in it.
	argument = regexp.MustCompile(`^(?:` + shellWord + `|\d*[<>]+&?)`)
	// folds opens a YAML block that folds its lines, so that a new line in it is a space.
	folds = regexp.MustCompile(`(?:^\s*-|:)\s+>[-+0-9]*\s*$`)
	// variable is one in a name, the shell's or go-task's.
	variable = regexp.MustCompile(`\$\{?(\w+)\}?|\{\{\s*\.(\w+)\s*\}\}`)
	// exeNamed is a name with the system's own ending: go-task's word for it, go's, or written out.
	exeNamed = regexp.MustCompile(`\bexeExt\b|\bGOEXE\b|\.exe\b`)
)

// shellWord is one word of a command: a template and a quoted text are whole, spaces and all.
const shellWord = `(?:\$\((?:[^()\n]|\([^()\n]*\))*\)|\{\{.*?\}\}|"(?:\{\{.*?\}\}|\\\n|[^"\n])*"|'[^'\n]*'|\\.|[^\s"';&|()<>\\])+`

// outputHits is a hit for each program a Taskfile or a shell script builds under a name that gets no
// .exe: the name has no ending of the system's, nor has what the variable it is was given. A folder is
// none, since go names the program in it, and nor is the null device.
func outputHits(table []word, rel string, src []byte) []hit {
	if !isTaskfile(rel) && !isShell(rel, src) {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	if isTaskfile(rel) {
		fold(lines)
	}
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines[i] = "" // a comment builds nothing
		}
	}
	text := strings.Join(lines, "\n")
	var out []hit
	for _, at := range goBuilds.FindAllStringIndex(text, -1) {
		given, ok := outputName(text[at[1]:])
		if !ok {
			continue
		}
		name := strings.Trim(given, `"'`)
		if strings.HasSuffix(name, "/") || name == "/dev/null" || ends(text, at[0], name) {
			continue
		}
		for _, w := range table {
			if w.match == matchOutput && !slices.Contains(w.home, path.Dir(rel)) {
				out = append(out, hit{rel, strings.Count(text[:at[0]], "\n") + 1, w.id, given})
			}
		}
	}
	return out
}

// outputName is where -o puts what the command that goes on in rest builds. The command is read word by
// word, so that what a quoted text or a $( ) holds ends nothing.
func outputName(rest string) (string, bool) {
	put := false // the word before was -o
	for {
		rest = rest[len(blank.FindString(rest)):]
		w := argument.FindString(rest)
		switch {
		case w == "" || strings.HasPrefix(w, "#"):
			return "", false
		case put:
			return w, true
		}
		if flag, v, ok := strings.Cut(w, "="); ok && (flag == "-o" || flag == "--o") {
			return v, true
		}
		put = w == "-o" || w == "--o"
		rest = rest[len(w):]
	}
}

// fold ends each line of a folded block but its last with a backslash, so that the block reads as the one
// line YAML makes of it, and every line keeps its number.
func fold(lines []string) {
	depth := func(l string) int {
		if strings.TrimSpace(l) == "" {
			return 0
		}
		return len(l) - len(strings.TrimLeft(l, " "))
	}
	for i := 0; i+1 < len(lines); i++ {
		if !folds.MatchString(lines[i]) {
			continue
		}
		body := depth(lines[i+1])
		for j := i + 1; body > 0 && j+1 < len(lines) && depth(lines[j+1]) >= body; j++ {
			lines[j] += " \\"
		}
	}
}

// ends is whether name, built at text[at:], has the system's ending: in itself, or in what one of its
// variables stands for there.
func ends(text string, at int, name string) bool {
	if exeNamed.MatchString(name) {
		return true
	}
	for _, v := range variable.FindAllStringSubmatch(name, -1) {
		if v[1] != "" && shellEnds(text[:at], v[1]) || v[2] != "" && taskEnds(text, v[2]) {
			return true
		}
	}
	return false
}

// shellEnds is whether the last value the shell gave v in before has the ending.
func shellEnds(before, v string) bool {
	set := regexp.MustCompile(`(?:^|[\s;(&])`+v+`=(`+shellWord+`)`).FindAllStringSubmatch(before, -1)
	return len(set) > 0 && exeNamed.MatchString(set[len(set)-1][1])
}

// taskEnds is whether every value the Taskfile gives v has the ending.
func taskEnds(text, v string) bool {
	set := regexp.MustCompile(`(?m)^\s+`+v+`:[ \t]*(\S.*)$`).FindAllStringSubmatch(text, -1)
	for _, s := range set {
		if !exeNamed.MatchString(s[1]) {
			return false
		}
	}
	return len(set) > 0
}
