package workflows

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sha = "3d3c42e5aac5ba805825da76410c181273ba90b1"

// clean is a workflow every rule passes; a planted one replaces one line of it.
const clean = `name: test
on:
  pull_request:
permissions:
  contents: read
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@` + sha + ` # v7
      - uses: ./.github/actions/local
      - run: cat secrets.json # secrets.NOT_AN_EXPRESSION, pull_request_target
`

// planted runs hatch workflows, with the flags, on a tree holding the files, named under
// .github/workflows.
func planted(t *testing.T, files map[string]string, flags ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	folder := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errs bytes.Buffer
	code := Run(t.Context(), append([]string{"-C", dir}, flags...), &out, &errs)
	return code, out.String(), errs.String()
}

// changed is clean with from, which it holds once, replaced by to.
func changed(t *testing.T, from, to string) string {
	t.Helper()
	if strings.Count(clean, from) != 1 {
		t.Fatalf("clean does not hold %q once", from)
	}
	return strings.Replace(clean, from, to, 1)
}

func TestACleanWorkflowIsGreen(t *testing.T) {
	code, out, errs := planted(t, map[string]string{"a.yml": clean, "b.yaml": clean, "notes.txt": "pull_request_target"})
	if code != 0 || !strings.Contains(out, "2 workflow files") || errs != "" {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}

func TestNoWorkflowIsGreenAndSaysSo(t *testing.T) {
	if code, out, errs := planted(t, nil); code != 0 || !strings.Contains(out, "no workflow file") {
		t.Fatalf("empty folder: exit %d\n%s%s", code, out, errs)
	}
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"-C", t.TempDir()}, &out, &errs); code != 0 || !strings.Contains(out.String(), "no workflow file") {
		t.Fatalf("no folder: exit %d\n%s%s", code, &out, &errs)
	}
}

// Each planted workflow breaks one rule once, and the one failure names the file, line and rule.
func TestEachRuleIsRedAndNamesItsLine(t *testing.T) {
	const uses = "actions/checkout@" + sha
	const perms = "permissions:\n  contents: read\n"
	const run = "      - run: cat secrets.json # secrets.NOT_AN_EXPRESSION, pull_request_target\n"
	for name, c := range map[string]struct{ from, to, want string }{
		"a tag":                {uses, "actions/checkout@v7", ":10: pinned: "},
		"a short sha":          {uses, "actions/checkout@3d3c42e", ":10: pinned: "},
		"a reusable workflow":  {"    runs-on: ubuntu-latest\n    steps:\n      - uses: " + uses + " # v7\n      - uses: ./.github/actions/local\n" + run, "    uses: o/r/.github/workflows/w.yml@main\n", ":8: pinned: "},
		"no permissions":       {perms, "", ":1: permissions: "},
		"write at the top":     {"  contents: read\n", "  contents: write\n", ":5: permissions: "},
		"write-all":            {perms, "permissions: write-all\n", ":4: permissions: "},
		"a job that widens":    {"    runs-on: ubuntu-latest\n", "    runs-on: ubuntu-latest\n    permissions:\n      id-token: write\n", ":10: permissions: job test "},
		"a secret":             {run, "      - run: echo\n        env:\n          T: ${{ secrets.TOKEN }}\n", ":14: secrets: TOKEN "},
		"a secret by index":    {run, "      - run: echo ${{ format('{{0}}', secrets['TOKEN']) }}\n", ":12: secrets: TOKEN "},
		"a secret in a block":  {run, "      - run: |\n          echo\n          echo ${{ SECRETS.TOKEN }}\n", ":14: secrets: TOKEN "},
		"a secret in an if":    {run, "      - run: echo\n        if: secrets.TOKEN != ''\n", ":13: secrets: TOKEN "},
		"every secret":         {run, "      - run: echo '${{ toJSON(secrets) }}'\n", ":12: secrets: "},
		"secrets: inherit":     {"    runs-on: ubuntu-latest\n", "    runs-on: ubuntu-latest\n    secrets: inherit\n", ":9: secrets: "},
		"the trigger":          {"  pull_request:\n", "  pull_request_target:\n", ":3: pull_request_target: "},
		"the trigger, listed":  {"on:\n  pull_request:\n", "on: [push, pull_request_target]\n", ":2: pull_request_target: "},
		"the trigger, alone":   {"on:\n  pull_request:\n", "on: pull_request_target\n", ":2: pull_request_target: "},
		"a step by its anchor": {"      - uses: ./.github/actions/local\n", "      - &s\n        uses: o/a@main\n      - *s\n", ":12: pinned: "},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, errs := planted(t, map[string]string{"x.yml": changed(t, c.from, c.to)})
			if code != 1 || !strings.Contains(errs, ".github/workflows/x.yml"+c.want) {
				t.Fatalf("exit %d, want 1 and %q:\n%s%s", code, c.want, out, errs)
			}
		})
	}
}

// A secret --allow-secret names is allowed, in any case, and no other is; the flag repeats, and
// allows neither the whole context nor secrets: inherit.
func TestAnAllowedSecretPasses(t *testing.T) {
	text := clean + "      - run: echo ${{ secrets.One }} ${{ secrets.TWO }} ${{ secrets.THREE }}\n"
	code, out, errs := planted(t, map[string]string{"x.yml": text}, "--allow-secret", "ONE", "--allow-secret", "three")
	if code != 1 || strings.Contains(errs, "One") || strings.Contains(errs, "THREE") || !strings.Contains(errs, "secrets: TWO ") {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	all := clean + "      - run: echo '${{ toJSON(secrets) }}'\n"
	if code, out, errs := planted(t, map[string]string{"x.yml": all}, "--allow-secret", "ONE"); code != 1 {
		t.Fatalf("the whole context: exit %d\n%s%s", code, out, errs)
	}
}

// What cannot be read is not judged: exit 2.
func TestWhatCannotBeReadIsNotJudged(t *testing.T) {
	for name, text := range map[string]string{
		"not YAML":      "on: [\n",
		"no jobs":       "on: push\n",
		"two documents": clean + "---\non: push\n",
	} {
		if code, out, errs := planted(t, map[string]string{"x.yml": text}); code != 2 {
			t.Errorf("%s: exit %d, want 2:\n%s%s", name, code, out, errs)
		}
	}
	var out, errs bytes.Buffer
	for _, args := range [][]string{{"x"}, {"--allow-secret", ""}, {"--allow-secret", "A,B"}, {"-C", filepath.Join(t.TempDir(), "none")}} {
		if code := Run(t.Context(), args, &out, &errs); code != 2 {
			t.Errorf("Run(%q) = %d, want 2", args, code)
		}
	}
}

// hatch's own workflows pass its gate, with the one allow Taskfile.yml's workflows task gives:
// --allow-secret PUBLIC_TEXT_NAMES, the secret public-text.yml passes as its names, and nothing wider.
func TestHatchsOwnWorkflowsPass(t *testing.T) {
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"--allow-secret", "PUBLIC_TEXT_NAMES", "--allow-main", "birdtable/ci", "-C", filepath.Join("..", "..")}, &out, &errs); code != 0 || !strings.Contains(out.String(), "4 workflow files") {
		t.Fatalf("exit %d\n%s%s", code, &out, &errs)
	}
}

// edited is clean with each pair's first, which it holds once, replaced by its second.
func edited(t *testing.T, pairs ...string) string {
	t.Helper()
	text := clean
	for i := 0; i+1 < len(pairs); i += 2 {
		if strings.Count(text, pairs[i]) != 1 {
			t.Fatalf("the workflow does not hold %q once", pairs[i])
		}
		text = strings.Replace(text, pairs[i], pairs[i+1], 1)
	}
	return text
}

// A rule broken only through an alias or a merge key is broken all the same: each is resolved before
// a rule reads. What cannot be resolved is red.
func TestAnAliasOrMergeKeyHidesNothing(t *testing.T) {
	const (
		name  = "name: test\n"
		job   = "    runs-on: ubuntu-latest\n"
		local = "      - uses: ./.github/actions/local\n"
		perms = "permissions:\n  contents: read\n"
		on    = "on:\n  pull_request:\n"
		run   = "      - run: cat secrets.json # secrets.NOT_AN_EXPRESSION, pull_request_target\n"
	)
	for row, c := range map[string]struct {
		pairs []string
		want  string
	}{
		"pinned, by a key":                 {[]string{name, "name: &u uses\n", local, "      - *u : o/a@main\n"}, ":11: pinned: "},
		"pinned, by a value":               {[]string{name, "name: &r o/a@main\n", local, "      - uses: *r\n"}, ":11: pinned: "},
		"pinned, by a merge":               {[]string{name, "name: &m {uses: o/a@main}\n", local, "      - <<: *m\n"}, ":1: pinned: "},
		"permissions, at the top":          {[]string{name, "name: &p permissions\n", perms, "*p : write-all\n"}, ":4: permissions: "},
		"permissions, of a job":            {[]string{name, "name: &p permissions\n", job, job + "    *p : write-all\n"}, ":9: permissions: job test "},
		"permissions, by a merge":          {[]string{name, "name: &m {permissions: write-all}\n", job, job + "    <<: *m\n"}, ":1: permissions: job test "},
		"secrets, by the key of an if":     {[]string{name, "name: &i if\n", run, "      - run: echo\n        *i : secrets.TOKEN != ''\n"}, ":13: secrets: TOKEN "},
		"secrets, by the value of an if":   {[]string{name, "name: &c secrets.TOKEN != ''\n", run, "      - run: echo\n        if: *c\n"}, ":13: secrets: TOKEN "},
		"secrets, inherit":                 {[]string{name, "name: &s secrets\n", job, job + "    *s : inherit\n"}, ":9: secrets: "},
		"pull_request_target, by a key":    {[]string{name, "name: &o on\n", on, "*o : pull_request_target\n"}, ":2: pull_request_target: "},
		"a cycle":                          {[]string{name, "name: &a [*a]\n"}, ":1: alias: "},
		"an anchor never defined":          {[]string{name, "name: test # *nowhere\n", local, "      - uses: *nowhere\n"}, ":11: alias: "},
		"a merge of what is not a mapping": {[]string{name, "name: &n test\n", job, job + "    <<: *n\n"}, ":9: alias: "},
	} {
		t.Run(row, func(t *testing.T) {
			code, out, errs := planted(t, map[string]string{"x.yml": edited(t, c.pairs...)})
			if code != 1 || !strings.Contains(errs, ".github/workflows/x.yml"+c.want) {
				t.Fatalf("exit %d, want 1 and %q:\n%s%s", code, c.want, out, errs)
			}
		})
	}
}

// A key written beside a merge key stands over the merged one.
func TestAMergedKeyWrittenAgainIsTheOneRead(t *testing.T) {
	text := edited(t, "name: test\n", "name: &w {contents: write}\n", "  contents: read\n", "  <<: *w\n  contents: read\n")
	if code, out, errs := planted(t, map[string]string{"x.yml": text}); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}

// The job that runs birdtable/ci's nightly-report at a full sha may give issues and actions write, as the
// action opens the night's issue and cancels the runs it supersedes; no other scope, and no other job.
//
// What it costs when this fails: a night's report cannot be written, or any job can widen the token.
func TestOnlyTheNightlyReportJobMayWriteIssuesAndActions(t *testing.T) {
	t.Parallel()
	const report = "birdtable/ci/actions/nightly-report@" + sha
	job := func(uses, perms string) string {
		return clean + "  report:\n    runs-on: ubuntu-latest\n    permissions:\n" + perms + "    steps:\n      - uses: " + uses + " # main\n"
	}
	const both = "      issues: write\n      actions: write\n"
	if code, out, errs := planted(t, map[string]string{"x.yml": job(report, both)}); code != 0 {
		t.Fatalf("the report job: exit %d\n%s%s", code, out, errs)
	}
	for name, c := range map[string]struct{ uses, perms, want string }{
		"another action":  {"actions/checkout@" + sha, both, "x.yml:16: permissions: job report "},
		"a tag":           {"birdtable/ci/actions/nightly-report@v1", both, "x.yml:"},
		"a wider scope":   {report, both + "      contents: write\n", "x.yml:18: permissions: job report "},
		"another scope":   {report, "      id-token: write\n", "x.yml:16: permissions: job report "},
		"the other write": {report, "      pull-requests: write\n", "x.yml:16: permissions: job report "},
		"and a run step":  {report + " # main\n      - run: echo x #", both, "x.yml:16: permissions: job report "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, out, errs := planted(t, map[string]string{"x.yml": job(c.uses, c.perms)})
			if code != 1 || !strings.Contains(errs, c.want) {
				t.Fatalf("exit %d, want 1 and %q:\n%s%s", code, c.want, out, errs)
			}
		})
	}
}

// --allow-main lets the named repository be followed at main, its nightly report job with its writes, and
// nothing else: not another ref, another repository, one whose name only starts the same, or the same
// uses without the flag.
//
// What it costs when this fails: an action nobody pinned runs with the repository's token.
func TestAllowMainAllowsThatRepositoryAtMainAlone(t *testing.T) {
	t.Parallel()
	step := func(uses string) string { return clean + "      - uses: " + uses + "\n" }
	const flag, repo = "--allow-main", "birdtable/ci"
	for _, uses := range []string{repo + "@main", repo + "/actions/verdict@main", repo + "/.github/workflows/go-lib.yml@main"} {
		if code, out, errs := planted(t, map[string]string{"x.yml": step(uses)}, flag, repo); code != 0 {
			t.Errorf("%s: exit %d\n%s%s", uses, code, out, errs)
		}
		if code, _, errs := planted(t, map[string]string{"x.yml": step(uses)}); code != 1 || !strings.Contains(errs, "pinned") {
			t.Errorf("%s without the flag: exit %d\n%s", uses, code, errs)
		}
	}
	for _, uses := range []string{
		repo + "/actions/verdict@v1", repo + "/actions/verdict@Main", repo + "/actions/verdict@main@v1",
		repo + "-fork/actions/verdict@main", "other/ci/actions/verdict@main", "actions/checkout@main",
	} {
		if code, _, errs := planted(t, map[string]string{"x.yml": step(uses)}, flag, repo); code != 1 || !strings.Contains(errs, "pinned") {
			t.Errorf("%s: exit %d, want pinned\n%s", uses, code, errs)
		}
	}
	report := clean + "  report:\n    runs-on: ubuntu-latest\n    permissions:\n      issues: write\n    steps:\n      - uses: " + repo + "/actions/nightly-report@main\n"
	if code, out, errs := planted(t, map[string]string{"x.yml": report}, flag, repo); code != 0 {
		t.Errorf("the report job at main: exit %d\n%s%s", code, out, errs)
	}
	if code, _, errs := planted(t, map[string]string{"x.yml": report}); code != 1 || !strings.Contains(errs, "permissions") {
		t.Errorf("the report job at main without the flag: exit %d, want permissions\n%s", code, errs)
	}
	if code, _, _ := planted(t, nil, flag, "birdtable"); code != 2 {
		t.Errorf("a flag that names no repository: exit %d, want 2", code)
	}
}
