package leak

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A token written into a commit's message, a merge's, a mergetag header or a pushed tag's message is refused by the
// secrets step, which names the object and never the token; the same push with none passes.
//
// What it costs when this fails: a push publishes a token that lies in no file.
func TestASecretInACommitOrTagObjectIsRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks") //nolint:forbidigo // as the first-push tests: short runs do not build gitleaks, CI proves it
	}
	t.Parallel()
	token := "token = " + "ghp" + "_" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU5oTi"
	list := "NAMES_FILE=" + namesFile(t)
	files := map[string]*string{"a.txt": new("fine\n")}
	for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
		pin, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = new(string(pin))
	}
	dir, refs := unpushed(t, files)
	clean := git(t, dir, "rev-parse", "HEAD")
	tree := git(t, dir, "rev-parse", "HEAD^{tree}")
	if code, out, errb := leak(t, dir, RefsVar+"="+refs, list); code != 0 {
		t.Fatalf("a clean push: exit %d\n%s%s", code, out, errb)
	}
	refused := func(name, object, refs string) {
		t.Helper()
		var code int
		var out, errb string
		// The first goes through the whole check, the rest through the secrets step.
		if name == "a message" {
			code, out, errb = leak(t, dir, RefsVar+"="+refs, list)
		} else {
			code, out, errb = stepped(t, dir, []string{"secrets"}, RefsVar+"="+refs, list)
		}
		if code != 1 || !strings.Contains(out, "secrets refused") || !strings.Contains(errb, "rule github-pat in "+object) || strings.Contains(out+errb, token[8:]) {
			t.Errorf("%s: exit %d, want the secrets step to name %q\n%s%s", name, code, object, out, errb)
		}
	}
	zero := strings.Repeat("0", 40)
	at := func(commit string) string {
		git(t, dir, "reset", "-q", "--soft", commit)
		return commit + ":" + zero
	}
	message := git(t, dir, "commit-tree", tree, "-p", clean, "-m", token)
	refused("a message", "commit "+message, at(message))
	side := git(t, dir, "commit-tree", tree, "-p", clean, "-m", "side")
	merge := git(t, dir, "commit-tree", tree, "-p", clean, "-p", side, "-m", token)
	refused("a merge's message", "commit "+merge, at(merge))
	git(t, dir, "reset", "-q", "--soft", clean)
	mergetag := rewritten(t, dir, "mergetag object "+clean+"\n type commit\n tag v0\n \n "+token+"\n", "", clean)
	refused("a mergetag header", "commit "+mergetag, mergetag+":"+zero)
	git(t, dir, "reset", "-q", "--soft", clean)
	// A release tag goes out alone, on a commit the remote holds: the range is empty.
	git(t, dir, "push", "-q", "origin", clean+":refs/heads/main")
	git(t, dir, "fetch", "-q", "origin")
	git(t, dir, "tag", "-a", "-m", token, "v1", clean)
	tag := git(t, dir, "rev-parse", "v1")
	refused("a pushed tag's message", "tag "+tag, tag+":"+zero+":"+hex.EncodeToString([]byte("refs/tags/v1")))
}
