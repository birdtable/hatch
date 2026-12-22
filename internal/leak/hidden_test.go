package leak

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// unprinted wants a run that did not pass, holds each of wants and holds the planted word nowhere.
func unprinted(t *testing.T, want int, code int, text string, wants ...string) {
	t.Helper()
	if code != want {
		t.Fatalf("exit %d, want %d:\n%s", code, want, text)
	}
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("the output lacks %q:\n%s", w, text)
		}
	}
	if strings.Contains(strings.ToLower(text), planted) {
		t.Errorf("a step printed a path that holds a listed name:\n%s", text)
	}
}

// A path the names list hits is given by number by public-text too, which finds something else in the file, while
// the push holds the file and after a later commit of the push deletes it.
//
// What it costs when this fails: the log of a check prints the name it exists to hold back.
func TestAPathOnAnyListIsNumberedWhenItsTextIsAHit(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	name := planted + ".txt"
	apply(t, dir, "add", map[string]*string{name: new(plantedHome)})
	code, out, errb := pushed(t, dir, "")
	unprinted(t, 1, code, out+errb, "public-text refused", "file 1 of the diff, line 1: a home folder path")
	apply(t, dir, "remove", map[string]*string{name: nil})
	code, out, errb = pushed(t, dir, "")
	unprinted(t, 1, code, out+errb, "public-text refused", "file 1 of the diff, line 1: a home folder path")
}

// The same for a binary past the cap, whose refusal is made before the names step runs.
//
// What it costs when this fails: the refusal of a large file prints a listed name.
func TestAPathOnAnyListIsNumberedWhenItsBinaryIsPastTheCap(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	name := planted + ".bin"
	apply(t, dir, "add", map[string]*string{name: new(binaryOf(1, binaryCap+1, 0, ""))})
	code, out, errb := pushed(t, dir, "")
	unprinted(t, 2, code, out+errb, "file 1 of the range's paths", "so it was not read")
	apply(t, dir, "remove", map[string]*string{name: nil})
	code, out, errb = pushed(t, dir, "")
	unprinted(t, 2, code, out+errb, "file 1 of the range's paths", "so it was not read")
}

// The hooks step, which runs before either list is read, and the note of a file an exemption leaves out number such
// a path too.
//
// What it costs when this fails: a step with no list of its own prints the name.
func TestAPathOnAnyListIsNumberedByEveryStepThatNamesPaths(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	apply(t, dir, "hook", map[string]*string{"hooks/" + planted: new("fine\n")})
	code, out, errb := pushed(t, dir, "")
	unprinted(t, 1, code, out+errb, "hooks refused", "file 1 under hooks/")

	name, text := planted+".md", "licence text\n"
	scratch := t.TempDir()
	gittest.Init(t, scratch, "-b", "main")
	apply(t, scratch, "x", map[string]*string{name: &text})
	blob := git(t, scratch, "rev-parse", "HEAD:"+name)
	dir, _ = based(t, map[string]*string{exemptFile: new(blob + " " + name + "\n")})
	apply(t, dir, "add", map[string]*string{name: &text})
	code, out, errb = pushed(t, dir, "")
	unprinted(t, 1, code, out+errb, "hatch leak: public-text ok", "file 1 of the diff at blob "+blob)
}
