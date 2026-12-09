package tag

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
)

// hatch tag --snapshot run from inside the repository passes with the default --dir and with a relative one:
// --dir is made an absolute, clean root before go-gitrun is asked, which takes no other path.
//
// What it costs when this fails: every caller that leaves --dir at its default, as a release recipe does, is
// refused with "git status failed" on every machine, and no release is cut.
func TestADirThatIsNotAbsoluteIsResolved(t *testing.T) {
	work, _ := repoFor(t, "main")
	for _, c := range []struct {
		name, cwd string
		args      []string
	}{
		{"default", work, nil},
		{"dot", work, []string{"--dir", "."}},
		{"relative", filepath.Dir(work), []string{"--dir", filepath.Base(work)}},
		{"unclean", work, []string{"--dir", "./../" + filepath.Base(work) + "/"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(c.cwd)
			var out, errs strings.Builder
			code := Run(context.Background(), append(c.args, "--remote", "origin", "--snapshot"), &out, &errs)
			if code != 0 || !strings.Contains(out.String(), "ok: main at") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errs.String())
			}
		})
	}
}

// A git status that fails is a refusal that names go-gitrun's reason after "git status failed", not the words
// alone. The guard is asked with a relative folder, which go-gitrun refuses, past Run's resolution of --dir.
//
// What it costs when this fails: a refusal says only that status failed, and the caller cannot tell a path
// go-gitrun refused from a git that broke.
func TestAStatusThatFailsNamesItsReason(t *testing.T) {
	work, _ := repoFor(t, "main")
	t.Chdir(filepath.Dir(work))
	req, ok := parse([]string{"--dir", filepath.Base(work), "--remote", "origin", "--snapshot"})
	if !ok {
		t.Fatal("the arguments do not parse")
	}
	gr, err := gitrun.OpenLogin(time.Minute, 1<<20)
	if err != nil {
		t.Skip("git is not on PATH")
	}
	g := &guard{ctx: context.Background(), git: gr, req: req}
	_, err = g.step()
	if err == nil || !strings.Contains(err.Error(), "git status failed: ") || !strings.Contains(err.Error(), "is not an absolute, clean path") {
		t.Fatalf("a status go-gitrun refused gave %v", err)
	}
}

// hatch tag --tagged with no --dir, run from inside a clone at an annotated tag the remote holds, passes: the form
// a release workflow runs in its checkout.
//
// What it costs when this fails: a release workflow that leaves --dir at its default is refused on every tag, even
// an annotated one on main, and no release is cut.
func TestTaggedWithNoDirPassesFromInsideAClone(t *testing.T) {
	work, _ := repoFor(t, "main")
	gitT(t, work, "tag", "-a", "-m", "release", "v1.2.3")
	gitT(t, work, "push", "-q", "origin", "v1.2.3")
	t.Chdir(work)
	var out, errs strings.Builder
	code := Run(context.Background(), []string{"--remote", "origin", "--tagged", "v1.2.3"}, &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "ok:") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}
