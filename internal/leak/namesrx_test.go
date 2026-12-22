package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNames(t *testing.T) {
	t.Parallel()
	cl, err := parseNames("# note\n\n  Zed+ie\t\nfoo(bar)?baz\n")
	if err != nil || len(cl) != 2 {
		t.Fatalf("want 2 entries, got %d, %v", len(cl), err)
	}
	hs, err := scan(cl, "a ZEDDIE here\nnothing\nfoobaz")
	if err != nil || len(hs) != 2 || hs[0].line != 1 || hs[1].line != 3 {
		t.Fatalf("hits %v, %v", hs, err)
	}
	for _, bad := range []string{"", "# only\n\n", "ok\n(unclosed\n"} {
		_, err := parseNames(bad)
		if err == nil {
			t.Errorf("%q should be refused", bad)
		} else if strings.Contains(err.Error(), "unclosed") {
			t.Errorf("an error printed an entry: %v", err)
		}
	}
	if _, err := parseNames("ok\n(unclosed\n"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("a bad line is named by number: %v", err)
	}
}

func TestLoadNamesRefusals(t *testing.T) {
	t.Parallel()
	top, out := t.TempDir(), t.TempDir()
	good := filepath.Join(out, "names.txt")
	if err := os.WriteFile(good, []byte("secretword\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cl, err := loadNames(good, top); err != nil || len(cl) != 1 {
		t.Fatalf("a list outside the tree reads: %v", err)
	}
	inside := filepath.Join(top, "names.txt")
	if err := os.WriteFile(inside, []byte("secretword\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(out, "link.txt")
	if err := os.Symlink(inside, link); err != nil {
		t.Skip("no symlinks here")
	}
	for name, p := range map[string]string{"relative": "names.txt", "unclean": out + "/../" + filepath.Base(out) + "/names.txt", "inside": inside, "link into the tree": link, "missing": filepath.Join(out, "none"), "a folder": out} {
		if _, err := loadNames(p, top); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
}
