package leak

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gg "github.com/birdtable/go-gitrun/gitrun"
)

// A failed read says fixed words and nothing of the error's own text, which errors.Is still finds.
//
// What it costs when this fails: a path or a line git quotes is printed by a refused push.
func TestAFailedReadSaysFixedWords(t *testing.T) {
	t.Parallel()
	quoted := errors.New("fatal: " + planted)
	for _, err := range []error{quoted, errors.Join(quoted, gg.ErrPastCap)} {
		got := inWords(err)
		if strings.Contains(got.Error(), planted) || !errors.Is(got, quoted) {
			t.Errorf("%q does not hide the error's text, or loses it", got)
		}
	}
	if got := inWords(gg.ErrPastCap).Error(); got != "past the cap of a read" {
		t.Errorf("past the cap reads %q", got)
	}
}

// The push check says the fixed words where the clone lacks an object it reads.
//
// What it costs when this fails: the refusal carries git's text.
func TestAPushCheckThatCannotReadSaysFixedWords(t *testing.T) {
	t.Parallel()
	dir, base := based(t, map[string]*string{exemptFile: new("# none\n")})
	blob := strings.TrimSpace(git(t, dir, "rev-parse", base+":"+exemptFile))
	apply(t, dir, "add", map[string]*string{"a.txt": new("fine\n")})
	if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	code, out, errb := pushed(t, dir, "")
	if code != exitError || !strings.Contains(errb, "cannot be read: "+notWhole) {
		t.Errorf("exit %d, want %d and the fixed words:\n%s%s", code, exitError, out, errb)
	}
}
