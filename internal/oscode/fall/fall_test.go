package fall

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func all(string) bool { return true }

// said is whether each of want is part of the problem at its place, and there is no other problem.
func said(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("problems:\n%s\nwant %d: %q", strings.Join(got, "\n"), len(want), want)
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("problem %q holds no %q", got[i], w)
		}
	}
}

func TestParseRefusesALineInAnotherForm(t *testing.T) {
	t.Parallel()
	l, err := Parse([]byte("# why\n\na/b.go\tpath-tmp\t2\tmended with the next release\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := l[Key{"a/b.go", "path-tmp"}]; got != (Line{2, "mended with the next release"}) || len(l) != 1 {
		t.Fatalf("read %v", l)
	}
	for _, c := range []struct{ name, line, want string }{
		{"spaces for tabs", "a.go path-tmp 1 why", "split by tabs"},
		{"no reason", "a.go\tpath-tmp\t1\t ", "split by tabs"},
		{"a fifth field", "a.go\tpath-tmp\t1\twhy\tmore", "split by tabs"},
		{"a count of 0", "a.go\tpath-tmp\t0\twhy", "count above 0"},
		{"backslashes", `a\b.go` + "\tpath-tmp\t1\twhy", "another form"},
		{"from here", "./a.go\tpath-tmp\t1\twhy", "another form"},
		{"twice", "a.go\tpath-tmp\t1\twhy\na.go\tpath-tmp\t1\twhy", "second line"},
	} {
		if _, err := Parse([]byte(c.line)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", c.name, err, c.want)
		}
	}
}

func TestTheCountIsExact(t *testing.T) {
	t.Parallel()
	k := Key{"a.go", "path-tmp"}
	list := List{k: {2, "why"}}
	for _, c := range []struct {
		name   string
		found  map[Key]int
		spared bool
		want   []string
	}{
		{"as listed", map[Key]int{k: 2}, true, nil},
		{"above", map[Key]int{k: 3}, false, []string{"3 found, and its line allows 2"}},
		{"below", map[Key]int{k: 1}, true, []string{"lower the line"}},
		{"gone or clean", nil, false, []string{"take the line out"}},
	} {
		spared, got := list.Hold(c.found, all)
		if spared[k] != c.spared {
			t.Errorf("%s: spared %v", c.name, spared[k])
		}
		said(t, got, c.want...)
	}
	unread := func(string) bool { return false }
	for _, found := range []map[Key]int{nil, {k: 1}} {
		_, got := list.Hold(found, unread)
		said(t, got)
	}
}

func TestTheListOnlyFalls(t *testing.T) {
	t.Parallel()
	list := func(lines ...string) List {
		l, err := Parse([]byte(strings.Join(lines, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	base := list("p/a.go\tx\t3\twhy")
	moved := Changes{Moved: map[string]string{"q/b.go": "p/a.go"}}
	added := Changes{Added: []string{"p/b.go"}}
	for _, c := range []struct {
		name    string
		now     List
		changes Changes
		want    []string
	}{
		{"lower", list("p/a.go\tx\t2\twhy"), Changes{}, nil},
		{"higher", list("p/a.go\tx\t4\twhy"), Changes{}, []string{"1 more"}},
		{"a new line", list("p/a.go\tx\t3\twhy", "p/c.go\tx\t1\twhy"), Changes{}, []string{"p/c.go x"}},
		{"moved", list("q/b.go\tx\t3\twhy"), moved, nil},
		{"moved and grown", list("q/b.go\tx\t4\twhy"), moved, []string{"1 more"}},
		{"split", list("p/a.go\tx\t1\twhy", "p/b.go\tx\t2\twhy"), added, nil},
		{"split and grown", list("p/a.go\tx\t2\twhy", "p/b.go\tx\t2\twhy"), added, []string{"p/b.go x"}},
		{"split elsewhere", list("p/a.go\tx\t1\twhy", "q/b.go\tx\t2\twhy"), Changes{Added: []string{"q/b.go"}}, []string{"q/b.go x"}},
		{"not split, added to", list("p/a.go\tx\t1\twhy", "p/b.go\tx\t2\twhy"), Changes{}, []string{"p/b.go x"}},
		{"moved and split", list("p/m.go\tx\t1\twhy", "p/b.go\tx\t2\twhy"), Changes{Moved: map[string]string{"p/m.go": "p/a.go"}, Added: []string{"p/b.go"}}, nil},
		{"moved, split the other way", list("p/m.go\tx\t2\twhy", "p/b.go\tx\t1\twhy"), Changes{Moved: map[string]string{"p/b.go": "p/a.go"}, Added: []string{"p/m.go"}}, nil},
		{"moved, split and grown", list("p/m.go\tx\t2\twhy", "p/b.go\tx\t2\twhy"), Changes{Moved: map[string]string{"p/m.go": "p/a.go"}, Added: []string{"p/b.go"}}, []string{"p/b.go x"}},
		{"moved, split the other way and grown", list("p/m.go\tx\t2\twhy", "p/b.go\tx\t2\twhy"), Changes{Moved: map[string]string{"p/b.go": "p/a.go"}, Added: []string{"p/m.go"}}, []string{"p/m.go x"}},
		{"moved to another folder and split there", list("q/a.go\tx\t1\twhy", "q/b.go\tx\t2\twhy"), Changes{Moved: map[string]string{"q/a.go": "p/a.go"}, Added: []string{"q/b.go"}}, nil},
		{"moved to another folder and split elsewhere", list("q/a.go\tx\t1\twhy", "r/b.go\tx\t2\twhy"), Changes{Moved: map[string]string{"q/a.go": "p/a.go"}, Added: []string{"r/b.go"}}, []string{"r/b.go x"}},
		{"another id", list("p/a.go\tx\t1\twhy", "p/b.go\ty\t1\twhy"), added, []string{"p/b.go y"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			said(t, Grown(c.now, base, c.changes), c.want...)
		})
	}
}

func TestADoorOpensForItsIdsAlone(t *testing.T) {
	t.Parallel()
	since := func(id string) string { return map[string]string{"old": "v0.2.0", "new": "v0.4.0"}[id] }
	now := List{Key{"a.go", "old"}: {1, "why"}, Key{"a.go", "new"}: {1, "why"}, Key{"a.go", "first"}: {1, "why"}}
	for _, c := range []struct {
		name, was, is string
		want          []string
	}{
		{"the pin moved past the new id", "v0.3.0", "v0.4.0", []string{"a.go first", "a.go old"}},
		{"the pin stayed", "v0.3.0", "v0.3.0", []string{"a.go first", "a.go new", "a.go old"}},
		{"the pin went back", "v0.3.0", "v0.1.0", []string{"a.go first", "a.go new", "a.go old"}},
		{"no pin before", "", "v0.4.0", []string{"a.go first", "a.go new", "a.go old"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			said(t, Grown(now, List{}, Changes{}, pinDoor(c.was, c.is, since)), c.want...)
		})
	}
}

func TestRewriteOnlyLowersUnlessADoorIsOpen(t *testing.T) {
	t.Parallel()
	a, gone, unread, fresh := Key{"a.go", "x"}, Key{"gone.go", "x"}, Key{"unread.go", "x"}, Key{"new.go", "x"}
	list := List{a: {3, "why"}, gone: {1, "why"}, unread: {2, "why"}}
	judged := func(f string) bool { return f != "unread.go" }
	found := map[Key]int{a: 5, fresh: 1, unread: 1}
	want := List{a: {3, "why"}, unread: {2, "why"}}
	if got := list.Rewrite(found, judged, nil, ""); !maps.Equal(got, want) {
		t.Errorf("rewritten %v, want %v", got, want)
	}
	open := func(string) (string, bool) { return "found by hatch v9.0.0", true }
	want = List{a: {5, "why"}, unread: {2, "why"}, fresh: {1, "found by hatch v9.0.0"}}
	if got := list.Rewrite(found, judged, nil, "", open); !maps.Equal(got, want) {
		t.Errorf("rewritten with a door %v, want %v", got, want)
	}
	want = List{a: {5, "first"}, unread: {2, "why"}, fresh: {1, "first"}}
	if got := list.Rewrite(found, judged, nil, "first"); !maps.Equal(got, want) {
		t.Errorf("first list %v, want %v", got, want)
	}
	to := Key{"to.go", "x"}
	got := List{gone: {2, "why"}}.Rewrite(map[Key]int{to: 1}, all, map[string]string{"to.go": "gone.go"}, "")
	if !maps.Equal(got, List{to: {1, "why"}}) {
		t.Errorf("moved %v", got)
	}
	if s := string(List{a: {1, "why"}, gone: {2, "so"}}.Format()); s != "a.go\tx\t1\twhy\ngone.go\tx\t2\tso\n" {
		t.Errorf("written %q", s)
	}
}

func TestGitsNameStatusIsRead(t *testing.T) {
	t.Parallel()
	c := parseChanges("M\x00m.go\x00R087\x00from.go\x00to.go\x00A\x00added.go\x00D\x00d.go\x00")
	if !maps.Equal(c.Moved, map[string]string{"to.go": "from.go"}) || !slices.Equal(c.Added, []string{"added.go"}) || !slices.Equal(c.Gone, []string{"d.go"}) {
		t.Errorf("read %+v", c)
	}
}
