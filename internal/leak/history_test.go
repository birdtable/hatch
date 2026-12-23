package leak

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// madeUp is a name no one has, on the list these rows use.
const madeUp = "zork" + "mid"

// overHistory runs --names-history in dir with the list of lines, and more arguments and variables after.
func overHistory(t *testing.T, dir, lines string, args []string, env ...string) (int, string, string) {
	t.Helper()
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	environ := append(os.Environ(), "NAMES_FILE="+list)
	args = append([]string{"--names-list-env", "NAMES_FILE"}, args...)
	code := Run(context.Background(), dir, append(environ, env...), args, &out, &errb)
	return code, out.String(), errb.String()
}

func history(rev string) []string { return []string{"--names-history", rev} }

// A name anywhere in what a commit reaches is found by place and line, and neither the name nor what the other
// steps would refuse is printed. One repository is made, and every row reads it.
func TestANameInAWholeHistoryIsFoundByPlaceAndLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	root := apply(t, dir, "seed "+madeUp, map[string]*string{"kept.txt": new("one\n" + madeUp + "\n")})
	added := apply(t, dir, "add a line", map[string]*string{"gone.txt": new(madeUp + "\n")})
	apply(t, dir, "remove it", map[string]*string{"gone.txt": new("nothing\n")})
	apply(t, dir, "hooks and a home path", map[string]*string{
		"hooks/pre-commit": new("#!/bin/sh\n"), "where.txt": new("/Us" + "ers/someone/notes\n"),
	})
	git(t, dir, "switch", "-q", "-c", "side")
	apply(t, dir, "on the side", map[string]*string{"side.txt": new("side\n")})
	git(t, dir, "switch", "-q", "main")
	apply(t, dir, "on main", map[string]*string{"main.txt": new("main\n")})
	git(t, dir, "merge", "-q", "--no-ff", "--no-commit", "side")
	merged := apply(t, dir, "merge", map[string]*string{"merged.txt": new("a\nb\n" + madeUp + "\n")})
	exempted := apply(t, dir, "a file", map[string]*string{"passed.txt": new(madeUp + " again\n")})
	blob := git(t, dir, "rev-parse", "HEAD:passed.txt")
	apply(t, dir, "an exemption", map[string]*string{exemptFile: new(blob + " passed.txt\n")})

	git(t, dir, "tag", "-a", "-m", "first\n"+madeUp, "zork"+"end", added)
	inner := git(t, dir, "rev-parse", "refs/tags/zork"+"end")
	git(t, dir, "tag", "-a", "-m", "over "+madeUp, "outer", inner)
	outer := git(t, dir, "rev-parse", "refs/tags/outer")
	// No ref names the inner tag now, and the clone still holds it.
	git(t, dir, "tag", "-d", "zork"+"end")
	git(t, dir, "tag", "-a", "-m", "a blob", "of-a-blob", blob)
	git(t, dir, "switch", "-q", "-c", "elsewhere", root)
	apply(t, dir, "not reached", map[string]*string{"far.txt": new("far\n")})
	git(t, dir, "tag", "-a", "-m", madeUp, "far")
	far := git(t, dir, "rev-parse", "refs/tags/far")
	git(t, dir, "switch", "-q", "main")
	// What origin holds changes nothing, and a replace ref does not swap a commit for another.
	git(t, dir, "update-ref", "refs/remotes/origin/main", "main")
	git(t, dir, "replace", merged, root)

	code, out, errb := overHistory(t, dir, "zork(mid|end)\n", history("main"))
	if code != exitRefused {
		t.Fatalf("exit %d, want %d\nout %s\nerr %s", code, exitRefused, out, errb)
	}
	const what = "a name on the private list"
	for row, want := range map[string]string{
		"the root's message":                  "commit " + root + ", message line 1: " + what,
		"a file unchanged since the root":     "commit " + root + ", kept.txt, line 2: " + what,
		"a line added and then removed":       "commit " + added + ", gone.txt, line 1: " + what,
		"a line only a merge brings in":       "commit " + merged + ", merged.txt, line 3: " + what,
		"a file the exemption list names":     "commit " + exempted + ", passed.txt, line 1: " + what,
		"a tag's own name, by its object":     "tag object " + inner + ", line 3: " + what,
		"a tag's text, no ref naming the tag": "tag object " + inner + ", line 7: " + what,
		"the text of a tag of a tag":          "tag object " + outer + ", line 6: " + what,
		"the exemption list is not used":      exemptFile + " does not hold here and was not used",
		"the count":                           "8 hits, none of them printed",
		"a tag of no commit":                  "annotated tags that name no commit, not read: 1",
		"that it is no push check":            notPush,
		"what is not read":                    "Not read: ref names",
	} {
		if !strings.Contains(out+errb, want) {
			t.Errorf("%s: want %q\nout %s\nerr %s", row, want, out, errb)
		}
	}
	for _, never := range []string{"zork", "hooks/", "where.txt", far, "names ok"} {
		if strings.Contains(out+errb, never) {
			t.Errorf("the output holds %q\nout %s\nerr %s", never, out, errb)
		}
	}
}

func TestACleanHistoryIsNamesOk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	apply(t, dir, "seed", map[string]*string{"a.txt": new("a\n")})
	apply(t, dir, "more", map[string]*string{"b.txt": new("b\n")})
	git(t, dir, "tag", "-a", "-m", "a release", "v1")

	code, out, errb := overHistory(t, dir, "# two entries\n"+madeUp+"\n\nqzv\n", history("v1"))
	want := "hatch leak: names ok, 2 commits, 2 files and 1 tags, 2 entries; " + notPush + "\n"
	if code != exitOK || !strings.HasSuffix(out, want) || errb != "" {
		t.Errorf("exit %d, want %d and a last line %q\nout %s\nerr %s", code, exitOK, want, out, errb)
	}
}

// A binary's short match in no run of text, beside no marker and in no field of its own, is not counted, and the
// file is named, a root commit's too.
func TestAShortMatchInABinaryOfAHistoryIsSaid(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	root := apply(t, dir, "seed", map[string]*string{"blob.bin": new("\x00\x01qzv\x00\x02\x00")})

	code, out, errb := overHistory(t, dir, "qzv\n", history("HEAD"))
	if code != exitOK || !strings.Contains(out, "commit "+root+", blob.bin: 1") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

func TestPastAThousandHitsTheRestAreCounted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	apply(t, dir, "seed", map[string]*string{"many.txt": new(strings.Repeat(madeUp+"\n", hitsListed+5))})

	code, out, errb := overHistory(t, dir, madeUp+"\n", history("HEAD"))
	listed := strings.Count(errb, "many.txt, line ")
	want := fmt.Sprintf("%d hits", hitsListed+5)
	if code != exitRefused || listed != hitsListed || !strings.Contains(errb, want) || !strings.Contains(errb, "and 5 more") {
		t.Errorf("exit %d, %d hits listed\nout %s\nerr %.300s", code, listed, out, errb)
	}
}

// Only --names-list-env and --timeout stand beside --names-history, and it never runs where a hook's refs are set.
func TestNamesHistoryIsNoPushCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	apply(t, dir, "seed", map[string]*string{"a.txt": new("a\n")})

	for row, c := range map[string]struct {
		args []string
		env  []string
	}{
		"the hook's refs":    {args: history("HEAD"), env: []string{RefsVar + "=a:b"}},
		"empty hook's refs":  {args: history("HEAD"), env: []string{RefsVar + "="}},
		"a graft variable":   {args: history("HEAD"), env: []string{"GIT_GRAFT_FILE=" + os.DevNull}},
		"a shallow variable": {args: history("HEAD"), env: []string{"GIT_SHALLOW_FILE=" + os.DevNull}},
		"a base ref":         {args: append(history("HEAD"), "--base-ref", "HEAD")},
		"warm":               {args: append(history("HEAD"), "--warm")},
		"a secrets config":   {args: append(history("HEAD"), "--secrets-config", "a.toml")},
		"a size cap":         {args: append(history("HEAD"), "--max-target-megabytes", "1")},
		"a scanner":          {args: append(history("HEAD"), "--gitleaks", "g")},
		"no commit named":    {args: history("")},
		"a name of nothing":  {args: history("no-such-ref")},
	} {
		code, out, errb := overHistory(t, dir, madeUp+"\n", c.args, c.env...)
		if code != exitError || strings.Contains(out, "names ok") {
			t.Errorf("%s: exit %d, want %d\nout %s\nerr %s", row, code, exitError, out, errb)
		}
	}
	code, out, errb := overHistory(t, dir, madeUp+"\n", append(history("HEAD"), "--timeout", "1m"))
	if code != exitOK {
		t.Errorf("--timeout beside it: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A history that is not all there is exit 2, in words of this check's own: git's can quote a path.
func TestAHistoryThatIsNotAllThereIsExit2(t *testing.T) {
	t.Parallel()
	// The words a row's line ends in, where they are narrower than one of the three below.
	words := map[string]string{
		"a tag inside a tag gone":   "a tag's chain of tags does not resolve: a tag in it names no object this check can read",
		"an object that is damaged": "an object of the clone cannot be read",
	}
	for row, cut := range map[string]func(t *testing.T, dir string) string{
		"a shallow clone": func(t *testing.T, dir string) string {
			t.Helper()
			shallow := filepath.Join(t.TempDir(), "shallow")
			git(t, dir, "clone", "-q", "--no-local", "--depth", "1", dir, shallow)
			return shallow
		},
		"a graft file": func(t *testing.T, dir string) string {
			t.Helper()
			info := filepath.Join(dir, ".git", "info")
			if err := os.MkdirAll(info, 0o755); err != nil {
				t.Fatal(err)
			}
			line := git(t, dir, "rev-parse", "HEAD") + "\n"
			if err := os.WriteFile(filepath.Join(info, "grafts"), []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		},
		"a file's object gone": func(t *testing.T, dir string) string {
			t.Helper()
			drop(t, dir, "HEAD~1:"+madeUp+".txt")
			return dir
		},
		"an object that is not there": func(t *testing.T, dir string) string {
			t.Helper()
			drop(t, dir, "HEAD~1:"+madeUp+".txt")
			if err := os.Remove(filepath.Join(dir, madeUp+".txt")); err != nil {
				t.Fatal(err)
			}
			return dir
		},
		"an object that is damaged": func(t *testing.T, dir string) string {
			t.Helper()
			folder := filepath.Join(dir, ".git", "objects", "aa")
			if err := os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, strings.Repeat("a", 38)), []byte("junk"), 0o600); err != nil {
				t.Fatal(err)
			}
			return dir
		},
		"a commit gone": func(t *testing.T, dir string) string {
			t.Helper()
			drop(t, dir, "HEAD~1")
			return dir
		},
		"a tag's object gone": func(t *testing.T, dir string) string {
			t.Helper()
			git(t, dir, "tag", "-a", "-m", "a release", "v1")
			drop(t, dir, "refs/tags/v1")
			return dir
		},
		"a tag inside a tag gone": func(t *testing.T, dir string) string {
			t.Helper()
			git(t, dir, "tag", "-a", "-m", "a release", "inner")
			git(t, dir, "tag", "-a", "-m", "over it", "outer", "inner")
			id := git(t, dir, "rev-parse", "refs/tags/inner")
			git(t, dir, "tag", "-d", "inner")
			drop(t, dir, id)
			return dir
		},
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gittest.Init(t, dir, "-b", "main")
			apply(t, dir, "seed", map[string]*string{madeUp + ".txt": new("a\n")})
			apply(t, dir, "more", map[string]*string{"b.txt": new("b\n")})
			dir = cut(t, dir)

			code, out, errb := overHistory(t, dir, madeUp+"\n", history("HEAD"))
			if code != exitError || strings.Contains(out, "names ok") {
				t.Errorf("exit %d, want %d\nout %s\nerr %s", code, exitError, out, errb)
			}
			// One line, ending in words of this check's own.
			fixed := strings.HasSuffix(errb, notWhole+"\n") || strings.HasSuffix(errb, "not all here\n") ||
				strings.HasSuffix(errb, "not the commits' own\n")
			if want := words[row]; want != "" {
				fixed = strings.HasSuffix(errb, want+"\n")
			}
			if !fixed || strings.Count(errb, "\n") != 1 {
				t.Errorf("err %q, want one line of fixed words", errb)
			}
			for _, never := range []string{madeUp, "fatal:", "error:"} {
				if strings.Contains(out+errb, never) {
					t.Errorf("the output holds %q\nout %s\nerr %s", never, out, errb)
				}
			}
		})
	}
}

// drop removes the loose object expr names.
func drop(t *testing.T, dir, expr string) {
	t.Helper()
	id := git(t, dir, "rev-parse", expr)
	if err := os.Remove(filepath.Join(dir, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
}
