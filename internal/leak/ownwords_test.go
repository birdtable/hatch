package leak

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/secrets"
)

// A push whose origin cannot be asked is told so, with the base ref's name.
//
// What it costs when this fails: the refusal does not say that origin is what could not be asked.
func TestAnOriginThatCannotBeAskedIsNamedAsSuch(t *testing.T) {
	t.Parallel()
	dir, _ := unpushed(t, map[string]*string{"a.txt": new("fine\n")})
	gone := filepath.Join(t.TempDir(), "gone")
	git(t, dir, "remote", "set-url", "origin", gone)
	code, out, errb := pushed(t, dir, "")
	want := defaultBase + " is no commit, and origin could not be asked whether it is empty"
	if code != exitError || !strings.Contains(errb, want) || strings.Contains(errb, gone) {
		t.Errorf("exit %d, want %d with %q and none of git's text:\n%s%s", code, exitError, want, out, errb)
	}
}

// An ask of origin that runs out of time says so.
//
// What it costs when this fails: a slow origin reads as a broken clone.
func TestAnAskOfOriginPastItsTimeSaysSo(t *testing.T) {
	t.Parallel()
	dir, _ := unpushed(t, map[string]*string{"a.txt": new("fine\n")})
	g, err := gitrun.OpenLogin(time.Minute, gitrun.MaxListing)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	r := &runner{ctx: ctx, git: g, top: dir, baseRef: defaultBase}
	_, err = r.emptyOrigin()
	if err == nil {
		t.Fatal("no error past the deadline")
	}
	got := inWords(err).Error()
	if !strings.Contains(got, defaultBase) || !strings.HasSuffix(got, ": it did not end in time") {
		t.Errorf("past the deadline reads %q", got)
	}
}

// An older git is told which git to use.
//
// What it costs when this fails: the refusal does not say that git is what to change.
func TestAnOlderGitIsToldWhichToUse(t *testing.T) {
	t.Parallel()
	err := secrets.CheckGitVersion("git version 2.39.5\n")
	if err == nil {
		t.Fatal("git 2.39.5 is not refused")
	}
	if got := inWords(err).Error(); !strings.Contains(got, "use git 2.42 or later") {
		t.Errorf("an older git reads %q", got)
	}
}
