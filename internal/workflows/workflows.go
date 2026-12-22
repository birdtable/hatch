// Package workflows holds a repository's CI workflows to four rules.
//
// Built on: go.yaml.in/yaml/v3, whose nodes keep each value's line.
// Adds: aliases and merge keys followed before any rule reads, the rules (pinned, permissions,
// secrets, pull_request_target), a failure naming its file, line and rule, and the exit codes: 0 green, 1 red, 2 when something could not be read.
// Configured by: the caller, with -C and --allow-secret.
package workflows

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
)

// folder is where GitHub reads workflows from, under the repository.
const folder = ".github/workflows"

const usage = `usage: hatch workflows [-C <dir>] [--allow-secret <NAME>]... [--allow-main <owner>/<repo>]...

Reads every .github/workflows/*.yml and *.yaml under -C (default .) and holds each to four rules:

  pinned               every uses: of a job or a step ends in @ and a full 40-hex commit sha; a
                       local ./ one is exempt, and so is one of an --allow-main repository at @main
  permissions          the top-level permissions: is there and read-only (read-all, or each scope
                       read or none), and no job grants a write
  secrets              no expression reads a secret --allow-secret does not name, none takes the
                       whole secrets context, and no job says secrets: inherit
  pull_request_target  the trigger is not used

Aliases and merge keys are followed before a rule reads, in keys and values alike. One that cannot be
(a cycle, an anchor never defined, a merge of what is not a mapping) is red as alias, and nothing
else of that file is judged.

--allow-secret is repeated, one name each; a name is matched in any case, as GitHub matches it.

--allow-main names a repository of shared workflows that its callers follow at main, and is repeated,
one each. A uses: of it may then end in @main, written so, as well as in a sha; its owner and name are
matched as written. A nightly report job of birdtable/ci at @main then keeps its two writes.

Each failure is one line on stderr: the file, the line, the rule and what is wrong. A folder with no
workflow file is green, and says so. The actions a workflow uses, local ones too, are not read.

Exit codes:
  0  green
  1  red: a rule failed
  2  a usage error, or a folder or file that could not be read as a workflow
`

// secretName is a name GitHub gives a secret.
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// repoName is a repository as --allow-main names one: its owner and its name.
var repoName = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)

// config is a parsed command line.
type config struct {
	dir     string
	allowed []string
	atMain  []string
}

func parse(args []string) (config, error) {
	var c config
	fl := flag.NewFlagSet("hatch workflows", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.StringVar(&c.dir, "C", ".", "")
	fl.Func("allow-secret", "", func(name string) error {
		if !secretName.MatchString(name) {
			return errors.New("not a secret's name: one name a flag, of letters, digits and underscore")
		}
		c.allowed = append(c.allowed, name)
		return nil
	})
	fl.Func("allow-main", "", func(repo string) error {
		if !repoName.MatchString(repo) {
			return errors.New("not a repository: one <owner>/<repo> a flag")
		}
		c.atMain = append(c.atMain, repo)
		return nil
	})
	if err := fl.Parse(args); err != nil {
		return c, err
	}
	if fl.NArg() > 0 {
		return c, fmt.Errorf("unexpected argument %q", fl.Arg(0))
	}
	return c, nil
}

// Run is `hatch workflows <args>`.
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	c, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(stderr, "hatch workflows: %v\n\n%s", err, usage)
		return exitUsage
	}
	names, err := list(c.dir)
	if err != nil {
		fmt.Fprintf(stderr, "hatch workflows: %v: nothing is judged\n", err)
		return exitUsage
	}
	if len(names) == 0 {
		fmt.Fprintf(stdout, "hatch workflows: no workflow file in %s: nothing to hold\n", folder)
		return exitGreen
	}
	code, failures := exitGreen, 0
	for _, name := range names {
		shown := path.Join(folder, name)
		found, err := judge(filepath.Join(c.dir, filepath.FromSlash(shown)), c.allowed, c.atMain)
		if err != nil {
			fmt.Fprintf(stderr, "hatch workflows: %s: %v: not judged\n", shown, err)
			code = exitUsage
			continue
		}
		for _, f := range found {
			fmt.Fprintf(stderr, "%s:%d: %s: %s\n", shown, f.line, f.rule, f.what)
		}
		failures += len(found)
	}
	if code == exitGreen && failures > 0 {
		code = exitRed
	}
	fmt.Fprintf(stdout, "hatch workflows: %d workflow files, %d failures\n", len(names), failures)
	return code
}

// list is the names of the workflow files under dir. dir must be there; its workflow folder need not.
func list(dir string) ([]string, error) {
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(folder)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if ext := path.Ext(e.Name()); !e.IsDir() && (ext == ".yml" || ext == ".yaml") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// failure is one broken rule at one line.
type failure struct {
	line       int
	rule, what string
}

// judge reads the one workflow in file and answers what it breaks, in line order.
func judge(file string, allowed, atMain []string) ([]failure, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, more yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if line := undefined(data, err); line > 0 {
			return []failure{{line, "alias", strings.TrimPrefix(err.Error(), "yaml: ")}}, nil
		}
		return nil, fmt.Errorf("not YAML: %w", err)
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one YAML document")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("not a workflow: no mapping at the top")
	}
	root, broken := (&resolver{done: map[*yaml.Node]*yaml.Node{}, open: map[*yaml.Node]bool{}}).node(doc.Content[0])
	if broken != nil {
		return []failure{*broken}, nil
	}
	r := &read{lines: strings.Split(string(data), "\n"), allowed: allowed, atMain: atMain, seen: map[visit]bool{}}
	jobs := values(root, "jobs")
	if len(jobs) == 0 {
		return nil, errors.New("not a workflow: no jobs")
	}
	top := values(root, "permissions")
	if len(top) == 0 {
		r.fail(root.Line, "permissions", "no top-level permissions: the token has the repository's default, which may write")
	}
	for _, p := range top {
		r.permissions(p, "the top-level permissions", false)
	}
	for _, j := range jobs {
		if j.Kind != yaml.MappingNode {
			return nil, errors.New("not a workflow: jobs is not a mapping")
		}
		for i := 0; i+1 < len(j.Content); i += 2 {
			r.job(j.Content[i].Value, j.Content[i+1])
		}
	}
	for _, on := range values(root, "on") {
		r.triggers(on)
	}
	r.expressions(root, false)
	slices.SortStableFunc(r.found, func(a, b failure) int { return a.line - b.line })
	return r.found, nil
}

// read is one workflow being judged.
type read struct {
	lines   []string
	allowed []string
	atMain  []string
	found   []failure
	seen    map[visit]bool
}

// visit is a node already read for its expressions, so that one many aliases name is read once.
type visit struct {
	node      *yaml.Node
	condition bool
}

func (r *read) fail(line int, rule, format string, args ...any) {
	f := failure{line: line, rule: rule, what: fmt.Sprintf(format, args...)}
	if !slices.Contains(r.found, f) {
		r.found = append(r.found, f)
	}
}

// undefined is the line of the alias that err says names no anchor, or 0 when err says something else.
// The parser gives no line, so the file is read again, a line longer each time, until it says the same.
func undefined(data []byte, err error) int {
	if !strings.HasPrefix(err.Error(), "yaml: unknown anchor ") {
		return 0
	}
	end := 0
	for line := 1; end < len(data); line++ {
		if i := bytes.IndexByte(data[end:], '\n'); i >= 0 {
			end += i + 1
		} else {
			end = len(data)
		}
		var n yaml.Node
		if again := yaml.Unmarshal(data[:end], &n); again != nil && again.Error() == err.Error() {
			return line
		}
	}
	return 0
}

// resolver rewrites a parsed tree with every alias and merge key followed, so that a rule reads what
// the workflow means. done holds each node already rewritten, so one many aliases name is rewritten
// once; open holds the nodes being rewritten, which an alias may not name.
type resolver struct {
	done map[*yaml.Node]*yaml.Node
	open map[*yaml.Node]bool
}

// node is n resolved, or why it cannot be.
func (s *resolver) node(n *yaml.Node) (*yaml.Node, *failure) {
	if n.Kind == yaml.AliasNode {
		if s.open[n.Alias] {
			return nil, &failure{n.Line, "alias", "*" + n.Value + " is inside what it names: a cycle"}
		}
		named, broken := s.node(n.Alias)
		if broken != nil || named.Kind != yaml.ScalarNode {
			return named, broken
		}
		// A scalar is read where its alias stands.
		here := *named
		here.Line = n.Line
		return &here, nil
	}
	if out, ok := s.done[n]; ok {
		return out, nil
	}
	s.open[n] = true
	defer delete(s.open, n)
	out := *n
	out.Content = nil
	for _, child := range n.Content {
		resolved, broken := s.node(child)
		if broken != nil {
			return nil, broken
		}
		out.Content = append(out.Content, resolved)
	}
	if out.Kind == yaml.MappingNode {
		pairs, broken := merge(out.Content)
		if broken != nil {
			return nil, broken
		}
		out.Content = pairs
	}
	s.done[n] = &out
	return &out, nil
}

// merge is the pairs of a mapping with each merge key replaced by the pairs it brings in: a key written
// in the mapping stands over a merged one, and an earlier source over a later.
func merge(pairs []*yaml.Node) ([]*yaml.Node, *failure) {
	var out, sources []*yaml.Node
	have := map[string]bool{}
	for i := 0; i+1 < len(pairs); i += 2 {
		key, value := pairs[i], pairs[i+1]
		switch {
		case key.Value != "<<" || key.ShortTag() != "!!merge":
			out = append(out, key, value)
			have[key.Value] = true
		case value.Kind == yaml.SequenceNode:
			sources = append(sources, value.Content...)
		default:
			sources = append(sources, value)
		}
	}
	for _, source := range sources {
		if source.Kind != yaml.MappingNode {
			return nil, &failure{source.Line, "alias", "a merge key takes a mapping, or a list of mappings"}
		}
		var brought []string
		for i := 0; i+1 < len(source.Content); i += 2 {
			if key := source.Content[i]; !have[key.Value] {
				out = append(out, key, source.Content[i+1])
				brought = append(brought, key.Value)
			}
		}
		for _, key := range brought {
			have[key] = true
		}
	}
	return out, nil
}

// values is every value of key in the mapping m: a key written twice is read twice.
func values(m *yaml.Node, key string) []*yaml.Node {
	var out []*yaml.Node
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			out = append(out, m.Content[i+1])
		}
	}
	return out
}

// job holds one job: what it and its steps use, its permissions, and what secrets it passes on.
func (r *read) job(id string, j *yaml.Node) {
	for _, u := range values(j, "uses") {
		r.uses(u)
	}
	var all []*yaml.Node
	for _, steps := range values(j, "steps") {
		all = append(all, steps.Content...)
		for _, step := range steps.Content {
			for _, u := range values(step, "uses") {
				r.uses(u)
			}
		}
	}
	// Only a job that is nothing but the action: no job-level uses, and one step.
	report := len(values(j, "uses")) == 0 && len(all) == 1 && len(values(all[0], "uses")) == 1 && nightlyReport.MatchString(values(all[0], "uses")[0].Value) &&
		(pinned.MatchString(values(all[0], "uses")[0].Value) || r.followed(values(all[0], "uses")[0].Value))
	for _, p := range values(j, "permissions") {
		r.permissions(p, "job "+id+" widens the token: its permissions", report)
	}
	for _, s := range values(j, "secrets") {
		if s.Kind == yaml.ScalarNode && s.Value == "inherit" {
			r.fail(s.Line, "secrets", "secrets: inherit passes every secret to the workflow job %s calls", id)
		}
	}
}

// nightlyReport is birdtable/ci's nightly-report action at a full commit sha or at main: the job that is only that step opens and
// closes the night's issue and cancels the runs it supersedes, so it may give issues and actions write, and
// no other scope.
var nightlyReport = regexp.MustCompile(`^birdtable/ci/actions/nightly-report@([0-9a-fA-F]{40}|main)$`)

// pinned is an action or reusable workflow named at a full commit sha.
var pinned = regexp.MustCompile(`^[^@]+@[0-9a-fA-F]{40}$`)

func (r *read) uses(u *yaml.Node) {
	if !strings.HasPrefix(u.Value, "./") && !pinned.MatchString(u.Value) && !r.followed(u.Value) {
		r.fail(u.Line, "pinned", "uses %q, not a full 40-hex commit sha", u.Value)
	}
}

// followed is a use of an --allow-main repository, its root or a path of it, at main.
func (r *read) followed(uses string) bool {
	what, ref, _ := strings.Cut(uses, "@")
	return ref == "main" && slices.ContainsFunc(r.atMain, func(repo string) bool {
		return what == repo || strings.HasPrefix(what, repo+"/")
	})
}

// permissions holds one permissions value to read-only: read-all, or a mapping of read and none. A
// job is held to the same, which leaves it free to read a scope the top does not name.
func (r *read) permissions(p *yaml.Node, whose string, report bool) {
	switch {
	case p.Kind == yaml.ScalarNode && p.Value == "read-all":
	case p.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(p.Content); i += 2 {
			if v, k := p.Content[i+1], p.Content[i].Value; v.Value != "read" && v.Value != "none" && (!report || v.Value != "write" || (k != "issues" && k != "actions")) {
				r.fail(v.Line, "permissions", "%s give %s: %q, not read or none", whose, p.Content[i].Value, v.Value)
			}
		}
	default:
		r.fail(p.Line, "permissions", "%s are %q, not read-all or a mapping of read and none", whose, p.Value)
	}
}

// triggers refuses pull_request_target in each form on: takes: one name, a list or a mapping.
func (r *read) triggers(on *yaml.Node) {
	var names []*yaml.Node
	switch on.Kind {
	case yaml.ScalarNode:
		names = []*yaml.Node{on}
	case yaml.SequenceNode:
		names = on.Content
	case yaml.MappingNode:
		for i := 0; i < len(on.Content); i += 2 {
			names = append(names, on.Content[i])
		}
	}
	for _, n := range names {
		if n.Value == "pull_request_target" {
			r.fail(n.Line, "pull_request_target", "the trigger runs a pull request with the base repository's token and secrets")
		}
	}
}

// expressions reads every expression under n: each ${{ }} of a value, and the whole of an if: value
// written without one.
func (r *read) expressions(n *yaml.Node, condition bool) {
	if r.seen[visit{n, condition}] {
		return
	}
	r.seen[visit{n, condition}] = true
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			r.expressions(n.Content[i], false)
			r.expressions(n.Content[i+1], n.Content[i].Value == "if")
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			r.expressions(c, condition)
		}
	case yaml.ScalarNode:
		r.secrets(n, condition)
	}
}

// secrets fails each secret the scalar n reads that is not allowed.
func (r *read) secrets(n *yaml.Node, condition bool) {
	var bodies []string
	rest := n.Value
	for {
		_, after, ok := strings.Cut(rest, "${{")
		if !ok {
			break
		}
		end := closing(after)
		bodies, rest = append(bodies, after[:end]), after[end:]
	}
	if len(bodies) == 0 && condition {
		bodies = []string{n.Value}
	}
	from := n.Line - 1
	for _, body := range bodies {
		for _, ref := range references(body) {
			// The line is the first at or after the value's own that holds the reference as written: a
			// block's value does not keep its lines' numbers.
			line := n.Line
			for i := from; i < len(r.lines); i++ {
				if strings.Contains(r.lines[i], ref.written) {
					line, from = i+1, i
					break
				}
			}
			switch {
			case ref.name == "":
				r.fail(line, "secrets", "an expression takes the secrets context, not one secret by name")
			case !slices.ContainsFunc(r.allowed, func(a string) bool { return strings.EqualFold(a, ref.name) }):
				r.fail(line, "secrets", "%s is read, and no --allow-secret names it", ref.name)
			}
		}
	}
}

// closing is where the expression s begins ends: at its first }} outside a quoted string, or at the
// end of s.
func closing(s string) int {
	quoted := false
	for i := range len(s) {
		switch {
		case s[i] == '\'':
			quoted = !quoted
		case !quoted && strings.HasPrefix(s[i:], "}}"):
			return i
		}
	}
	return len(s)
}

// reference is one use of the secrets context: the secret's name, empty when it is not one secret by
// name, and the text it was written as.
type reference struct{ name, written string }

var (
	// token is a quoted string, matched so that nothing inside one is read, or a name with the dot
	// that may come before it.
	token = regexp.MustCompile(`'(?:[^']|'')*'|\.?\s*[A-Za-z_][A-Za-z0-9_-]*`)
	// member is the one secret named after the context: .NAME or ['NAME'].
	member = regexp.MustCompile(`^\s*(?:\.\s*([A-Za-z_][A-Za-z0-9_]*)|\[\s*'([A-Za-z_][A-Za-z0-9_]*)'\s*\])`)
)

// references is each use of the secrets context in the expression body. A property of another
// context that is named secrets is none.
func references(body string) []reference {
	var out []reference
	for _, at := range token.FindAllStringIndex(body, -1) {
		// A token that is a property begins with its dot, and a string with its quote, so neither is
		// the context's name.
		if !strings.EqualFold(strings.TrimSpace(body[at[0]:at[1]]), "secrets") {
			continue
		}
		ref := reference{written: strings.TrimSpace(body[at[0]:at[1]])}
		if m := member.FindStringSubmatch(body[at[1]:]); m != nil {
			ref.name = m[1] + m[2]
			ref.written += strings.TrimRight(m[0], " ")
		}
		out = append(out, ref)
	}
	return out
}
