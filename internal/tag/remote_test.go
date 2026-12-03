package tag

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
)

// A remote that serves the branch read and fails the tags read is a refusal that says the tags could not be read,
// and not a pass: a failed read is no proof that the tag is absent.
//
// go-gitrun never runs a repository's own uploadpack, so a stand-in remote cannot fail one read after the first; the
// guard's read of the remote's refs is replaced by one that serves the branch and fails the tag's.
//
// What it costs when this fails: a remote that could not be asked about its tags is read as holding none, and a
// tag that was released is batched again.
func TestTheTagGuardRefusesWhenTheTagsReadFails(t *testing.T) {
	work, _ := repoFor(t, "main")
	req, ok := parse([]string{"--dir", work, "--remote", "origin", "--branch", "main", "v0.1.0"})
	if !ok {
		t.Fatal("the arguments do not parse")
	}
	gr, err := gitrun.OpenLogin(time.Minute, 1<<20)
	if err != nil {
		t.Skip("git is not on PATH")
	}
	g := &guard{ctx: context.Background(), git: gr, req: req}
	g.ask = func(ctx context.Context, dir, remote string, q gg.RefQuery) ([]gg.RemoteRef, error) {
		if q == gg.TagRef("v0.1.0") {
			return nil, errors.New("the remote broke")
		}
		return gr.R.RemoteRefs(ctx, dir, remote, q)
	}
	_, err = g.step()
	if err == nil || !strings.Contains(err.Error(), "origin's tags could not be read") {
		t.Fatalf("a tags read that failed gave %v", err)
	}
}
