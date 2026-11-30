package census

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// The fake go tool's ports: two systems on the arch x, and one of them on y too, which the other
// lacks, so y is left out.
const dist = `[
 {"GOOS": "aos", "GOARCH": "x", "FirstClass": true},
 {"GOOS": "bos", "GOARCH": "x", "FirstClass": true},
 {"GOOS": "aos", "GOARCH": "y", "FirstClass": true},
 {"GOOS": "cos", "GOARCH": "x", "FirstClass": false}
]`

// fakeGo is a go tool that answers the dist list with dist and go list std with listing[GOOS]; it
// starts no program.
func fakeGo(dist string, listing map[string]string) Go {
	return func(_ context.Context, env []string, args ...string) ([]byte, error) {
		if slices.Equal(args, DistArgs()) {
			return []byte(dist), nil
		}
		if !slices.Equal(args, ListArgs()) {
			return nil, errors.New("the fake go tool was asked " + strings.Join(args, " "))
		}
		for _, e := range env {
			if goos, ok := strings.CutPrefix(e, "GOOS="); ok {
				return []byte(listing[goos]), nil
			}
		}
		return nil, errors.New("the fake go tool was given no GOOS")
	}
}

// goroot is a GOROOT that plants one identifier of each reason in package p, one that differs in
// nothing, a package of internal no program may import, and runtime. Each reach plant is red when its
// rule goes: TwoHop without the fixed point (it sorts before mid), Inner and Other without internal
// packages or a value's names, CallsMethod without the dot of a method's name, ViaMethod without
// exported methods, and runtime.Caller without the stop at runtime's helpers.
func goroot() fstest.MapFS {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"src/p/common.go": file(`package p

import (
	"internal/q"
	"syscall"
)

// Same is the same everywhere.
func Same() {}

// Helped calls a helper each system has its own of.
func Helped() { helper() }

// TwoHop calls a helper that calls one each system has its own of.
func TwoHop() { mid() }

func mid() { helper() }

// Inner calls an internal package's helper each system has its own of.
func Inner() { q.PerSys() }

// Other is another package's constant, which each system has its own of.
const Other = q.Sep

// T holds methods.
type T struct{}

// helper is a method named as the per-system func is.
func (T) helper() {}

// CallsMethod calls the method, which is the same everywhere.
func CallsMethod() { T{}.helper() }

// Exported calls the per-system helper.
func (T) Exported() { helper() }

// ViaMethod reaches the helper through the exported method.
func ViaMethod() { T{}.Exported() }

// Sys reaches syscall.
func Sys() error { return syscall.EINVAL }

// Wraps reaches Sys through settle, a name no program writes.
func Wraps() error { return settle() }

func settle() error { return Sys() }

// Doc says one thing. It works on aos alone.
func Doc() {}
`),
		"src/p/p_a.go":             file("package p\n\nfunc helper() {}\n\n// Only is one system's.\nfunc Only() {}\n\nconst Sep = '/'\n"),
		"src/p/p_b.go":             file("package p\n\nfunc helper() {}\n\nconst Sep = '\\\\'\n"),
		"src/internal/q/q.go":      file("package q\n\nfunc Hidden() {}\n"),
		"src/internal/q/q_a.go":    file("package q\n\nfunc PerSys() {}\n\nconst Sep = 1\n"),
		"src/internal/q/q_b.go":    file("package q\n\nfunc PerSys() {}\n\nconst Sep = 2\n"),
		"src/runtime/common.go":    file("package runtime\n\n// Caller is judged on its own declaration.\nfunc Caller() { callers() }\n"),
		"src/runtime/runtime_a.go": file("package runtime\n\nfunc callers() {}\n"),
		"src/runtime/runtime_b.go": file("package runtime\n\nfunc callers() {}\n"),
	}
}

func listing() map[string]string {
	return map[string]string{
		"aos": "p common.go p_a.go\ninternal/q q.go q_a.go\nruntime common.go runtime_a.go\n",
		"bos": "p common.go p_b.go\ninternal/q q.go q_b.go\nruntime common.go runtime_b.go\n",
	}
}

// taken is the census of goroot under the fake go tool.
func taken(t *testing.T) *Census {
	t.Helper()
	c, err := Take(t.Context(), fakeGo(dist, listing()), goroot())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTheCensusFindsEachReason(t *testing.T) {
	t.Parallel()
	c := taken(t)
	if want := []Port{{GOOS: "aos", GOARCH: "x"}, {GOOS: "bos", GOARCH: "x"}}; !slices.Equal(c.Ports, want) {
		t.Errorf("the ports are %v, want %v: an arch some first-class system lacks is left out, and a port not first class too", c.Ports, want)
	}
	if c.Packages != 2 || c.Read != 15 {
		t.Errorf("read %d packages and %d identifiers, want 2 and 15: internal/q is no program's to import", c.Packages, c.Read)
	}
	reach := []string{WhyReach}
	want := []Ident{
		{Name: "p.Doc", Why: []string{WhyDoc}, Doc: "It works on aos alone."},
		{Name: "p.Helped", Why: reach, Via: "p.helper"},
		{Name: "p.Inner", Why: reach, Via: "internal/q.PerSys"},
		{Name: "p.Only", Why: []string{WhyPartial, WhyFile}},
		{Name: "p.Other", Why: reach, Via: "internal/q.Sep"},
		{Name: "p.Sep", Why: []string{WhyDefined, WhyFile}},
		{Name: "p.Sys", Why: []string{WhySyscall}},
		{Name: "p.T.Exported", Why: reach, Via: "p.helper"},
		{Name: "p.TwoHop", Why: reach, Via: "p.mid"},
		{Name: "p.ViaMethod", Why: reach, Via: "p..Exported"},
		{Name: "p.Wraps", Why: reach, Via: "p.settle"},
	}
	if !slices.EqualFunc(c.Differ, want, func(a, b Ident) bool {
		return a.Name == b.Name && a.Doc == b.Doc && a.Via == b.Via && slices.Equal(a.Why, b.Why)
	}) {
		t.Errorf("the census found\n%v\nwant\n%v", c.Differ, want)
	}
	if got := c.TSV(); !strings.Contains(got, "p.Doc\t"+WhyDoc+"\tIt works on aos alone.\t\n") {
		t.Errorf("the TSV does not carry the doc sentence that matched:\n%s", got)
	}
}

func TestACensusWithNothingToReadIsRefused(t *testing.T) {
	t.Parallel()
	noFirst := `[{"GOOS": "aos", "GOARCH": "x", "FirstClass": false}]`
	if _, err := Take(t.Context(), fakeGo(noFirst, listing()), goroot()); !errors.Is(err, ErrNoPort) {
		t.Errorf("a dist list with no first-class port gave %v, want %v", err, ErrNoPort)
	}
	empty := map[string]string{"aos": "p\n", "bos": "p\n"}
	if _, err := Take(t.Context(), fakeGo(dist, empty), goroot()); !errors.Is(err, ErrNoIdent) {
		t.Errorf("a listing whose packages build no file gave %v, want %v", err, ErrNoIdent)
	}
	none := map[string]string{"aos": "", "bos": ""}
	if _, err := Take(t.Context(), fakeGo(dist, none), goroot()); err == nil {
		t.Error("a listing that names no package was taken as a census")
	}
	if _, err := Take(t.Context(), fakeGo(dist, listing()), fstest.MapFS{}); err == nil {
		t.Error("a GOROOT that holds none of the files the listing names was taken as a census")
	}
}

// accepting is a Stop that accepts each name of names, as <import path>.<name>.
func accepting(names ...string) Stop {
	return func(path, name string) bool { return slices.Contains(names, path+"."+name) }
}

// theNames are a name each that the reach in goroot passes through and differs by its own
// declarations, or by syscall: accepting them all settles every identifier that differs only by reach.
var theNames = []string{"internal/q.PerSys", "internal/q.Sep", "p.Sys", "p.helper"} //nolint:gochecknoglobals // the rows' one list

func TestAnAcceptedNameSettlesWhatReachesItAlone(t *testing.T) {
	t.Parallel()
	c := taken(t)
	byReach := []string{"p.Helped", "p.Inner", "p.Other", "p.T.Exported", "p.TwoHop", "p.ViaMethod", "p.Wraps"}
	got := c.Settled(accepting(theNames...))
	for _, name := range byReach {
		if !got[name] {
			t.Errorf("with each name it reaches accepted, %s is not settled: %v", name, got)
		}
	}
	if len(got) != len(byReach) {
		t.Errorf("Settled holds %v, want only the identifiers that differ by reach alone, %v", got, byReach)
	}
	got = c.Settled(accepting(slices.DeleteFunc(slices.Clone(theNames), func(n string) bool { return n == "p.helper" })...))
	for _, name := range []string{"p.Helped", "p.T.Exported", "p.TwoHop", "p.ViaMethod"} {
		if got[name] {
			t.Errorf("with p.helper not accepted, %s reaches it and is settled", name)
		}
	}
	if !got["p.Inner"] {
		t.Error("p.Inner reaches only internal/q.PerSys, which is accepted, yet is not settled")
	}
	for name, want := range map[string]bool{
		"p.helper": true, "p.mid": true, "p..Exported": true, "internal/q.PerSys": true, "p.settle": true,
		"internal/q.Hidden": false, "p.Same": false, "p.missing": false, "nowhere.helper": false, "runtime.callers": true,
	} {
		if c.Reaches(name) != want {
			t.Errorf("Reaches(%q) is %v, want %v", name, !want, want)
		}
	}
	byHand := &Census{Differ: c.Differ}
	if len(byHand.Settled(accepting(theNames...))) != 0 || byHand.Reaches("p.helper") {
		t.Error("a census built by hand, with nothing read, settles or reaches a name")
	}
	for name, want := range map[string][2]string{
		"crypto/internal/entropy/v1.0.0.Seed": {"crypto/internal/entropy/v1.0.0", "Seed"},
		"p..Exported":                         {"p", ".Exported"},
		"os/exec.Cmd.Run":                     {"os/exec", "Cmd.Run"},
		"os":                                  {"os", ""},
	} {
		if path, key := Split(name); path != want[0] || key != want[1] {
			t.Errorf("Split(%q) is %q and %q, want %q and %q", name, path, key, want[0], want[1])
		}
	}
}

// TestANameNotAcceptedSettlesNoWrapperButAnAcceptedOneBetweenDoes plants the two sides of Settled for
// a wrapper. A name allowed does not accept stops nothing, so a name that reaches it stays open, under
// any spelling; the same wrapper, reaching it only through an accepted name between, is settled.
func TestANameNotAcceptedSettlesNoWrapperButAnAcceptedOneBetweenDoes(t *testing.T) {
	t.Parallel()
	c := taken(t)
	without := slices.DeleteFunc(slices.Clone(theNames), func(n string) bool { return n == "p.Sys" })
	for _, tc := range []struct {
		name    string
		names   []string
		settled bool
	}{
		{"a wrapper of a name not accepted", without, false},
		{"the same wrapper through an accepted name between", append(slices.Clone(without), "p.settle"), true},
	} {
		got := c.Settled(accepting(tc.names...))
		if got["p.Wraps"] != tc.settled {
			t.Errorf("%s: p.Wraps settled is %v, want %v", tc.name, got["p.Wraps"], tc.settled)
		}
		for name, ok := range got {
			if name != "p.Wraps" && !ok {
				t.Errorf("%s: %s is not settled, and only p.Wraps reaches p.Sys", tc.name, name)
			}
		}
	}
}

// FuzzFirstClass holds the dist list's reader to what the census leans on: it never panics, and a list
// it reads gives ports whose every GOARCH has a port for every GOOS among them, and systems sorted,
// each once, that hold every port's GOOS.
func FuzzFirstClass(f *testing.F) {
	for _, seed := range []string{"", "[", "[]", "null", "{}", dist,
		`[{"GOOS":"a","GOARCH":"x","FirstClass":true}]`,
		`[{"GOOS":"","GOARCH":"x","FirstClass":true}]`,
		`[{"GOOS":"a","GOARCH":"x","FirstClass":false}]`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		ports, systems, err := firstClass(data)
		if err != nil {
			return
		}
		if len(ports) == 0 {
			t.Fatal("a list that reads gave no port and no error")
		}
		if !slices.IsSorted(systems) || len(slices.Compact(slices.Clone(systems))) != len(systems) {
			t.Fatalf("systems %v are not sorted, each once", systems)
		}
		goos, on := map[string]bool{}, map[string]map[string]bool{}
		for _, p := range ports {
			if _, ok := slices.BinarySearch(systems, p.GOOS); !ok {
				t.Fatalf("port %s has a GOOS that systems %v lack", p, systems)
			}
			goos[p.GOOS] = true
			if on[p.GOARCH] == nil {
				on[p.GOARCH] = map[string]bool{}
			}
			on[p.GOARCH][p.GOOS] = true
		}
		for arch, has := range on {
			if len(has) != len(goos) {
				t.Fatalf("GOARCH %s has %d of the %d systems among the ports %v", arch, len(has), len(goos), ports)
			}
		}
	})
}
