package release

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdtable/go-files/appdirs"
)

// TestMain makes the test binary the program a --run test unpacks and runs: copied into an archive
// as tool, it is told what to do by its first argument. Anywhere else it is the tests.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "tool" {
		os.Exit(tool(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func tool(args []string) int {
	switch args[0] {
	case "version":
		fmt.Println("tool 1.2.3")
	case "fail":
		fmt.Fprintln(os.Stderr, "tool: broken")
		return 1
	case "sleep":
		time.Sleep(time.Minute)
	case "flood":
		fmt.Print(strings.Repeat("x", 4096))
	case "leak":
		fmt.Printf("leak=%q\n", os.Getenv("HATCH_RELEASE_TEST_LEAK"))
	case "args":
		fmt.Println(strings.Join(args[1:], "|"))
	}
	return 0
}

// toolName is the member the test program is stored as.
func toolName() string {
	if goos, _ := host(); goos == "windows" {
		return "tool.exe"
	}
	return "tool"
}

// hostName is an artifact name for this host, in goreleaser's shape, with suffix.
func hostName(suffix string) string {
	goos, goarch := host()
	return fmt.Sprintf("hatch_1.2.3_%s_%s%s", goos, goarch, suffix)
}

var testBinary = sync.OnceValue(func() []byte {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		panic(err)
	}
	return b
})

// toolTgz is a .tar.gz holding the test program as member, and a README beside it.
func toolTgz(t *testing.T, member string) []byte {
	t.Helper()
	return tgz(t, file(member, string(testBinary())), file("README.md", "r"))
}

func toolZip(t *testing.T, member string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(testBinary()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// unpacked are the folders --run left in the account's temp folder.
func unpacked(t *testing.T) []string {
	t.Helper()
	tmp, err := appdirs.Temp("hatch")
	if err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		if strings.HasPrefix(e.Name(), "release-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestRunUnpacksTheMemberRunsItAndRemovesItsFolder(t *testing.T) {
	for _, kind := range []string{"tar.gz", "zip"} {
		t.Run(kind, func(t *testing.T) {
			name := hostName("." + kind)
			data := toolTgz(t, toolName())
			if kind == "zip" {
				data = toolZip(t, toolName())
			}
			d := dist(t, map[string][]byte{name: data}, name)
			code, out, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "30s",
				"--run-expect", `^tool 1\.2\.3$`, "--", "version")
			if code != exitGreen {
				t.Fatalf("code %d:\n%s", code, stderr)
			}
			if want := "release: " + name + " ran " + toolName() + "\n"; !strings.Contains(out, want) {
				t.Errorf("stdout lacks %q:\n%s", want, out)
			}
			if left := unpacked(t); len(left) != 0 {
				t.Errorf("the unpacked folder is still there: %v", left)
			}
		})
	}
}

func TestRunPassesTheArgumentsAfterTheDashesAsGiven(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "30s",
		"--run-expect", `^a b\|--dist\|-x$`, "--", "args", "a b", "--dist", "-x")
	if code != exitGreen {
		t.Fatalf("code %d:\n%s", code, stderr)
	}
}

func TestRunIsRedWhenTheProgramExitsNonZeroAndNamesTheArtifact(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "30s", "--", "fail")
	wantRed(t, code, stderr, "the artifact "+name+", run: "+toolName()+" exited 1")
	if !strings.Contains(stderr, "tool: broken") {
		t.Errorf("stderr lacks the program's own message:\n%s", stderr)
	}
	if left := unpacked(t); len(left) != 0 {
		t.Errorf("the unpacked folder is still there: %v", left)
	}
}

func TestRunIsRedWhenTheProgramPassesTheTimeoutAndItsFolderIsGone(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "1s", "--", "sleep")
	wantRed(t, code, stderr, "the artifact "+name+", run: "+toolName()+" was killed at --run-timeout 1s")
	if left := unpacked(t); len(left) != 0 {
		t.Errorf("the unpacked folder is still there: %v", left)
	}
}

func TestRunIsRedWhenTheOutputDoesNotMatch(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "30s",
		"--run-expect", `^tool 9\.9\.9$`, "--", "version")
	wantRed(t, code, stderr, "the artifact "+name+", run: the stdout of "+toolName()+" does not match --run-expect")
}

func TestRunIsRedWhenTheMemberIsNotInTheArchive(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"=other", "--run-timeout", "30s", "--", "version")
	wantRed(t, code, stderr, "the artifact "+name+", run: the archive has no member other")
	if left := unpacked(t); len(left) != 0 {
		t.Errorf("the unpacked folder is still there: %v", left)
	}
}

func TestRunIsRedWhenTheProgramWritesPastTheOutputCap(t *testing.T) {
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, func(j *job) { j.lim.out = 64 }, name, "--run", name+"="+toolName(),
		"--run-timeout", "30s", "--", "flood")
	wantRed(t, code, stderr, "the artifact "+name+", run: "+toolName()+" did not run")
	if left := unpacked(t); len(left) != 0 {
		t.Errorf("the unpacked folder is still there: %v", left)
	}
}

func TestRunGivesTheProgramABareEnvironment(t *testing.T) {
	t.Setenv("HATCH_RELEASE_TEST_LEAK", "secret")
	name := hostName(".tar.gz")
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	code, _, stderr := check(t, d, nil, name, "--run", name+"="+toolName(), "--run-timeout", "30s",
		"--run-expect", `^leak=""$`, "--", "leak")
	if code != exitGreen {
		t.Fatalf("code %d:\n%s", code, stderr)
	}
}

func TestRunWaitsForTheOtherChecksAndRunsNothingWhenOneIsRed(t *testing.T) {
	name := hostName(".tar.gz")
	files := map[string][]byte{name: toolTgz(t, toolName()), "b.zip": zipOf(t, "", "", "b/")}
	d := dist(t, files, name) // b.zip has no line in the checksum file
	code, out, stderr := check(t, d, nil, name, "b.zip", "--run", name+"="+toolName(), "--run-timeout", "30s", "--", "version")
	wantRed(t, code, stderr, "b.zip")
	if strings.Contains(out, " ran ") || strings.Contains(stderr, ", run:") {
		t.Errorf("the program ran after a red check:\n%s\n%s", out, stderr)
	}
}

func TestRunIsRefusedForAnArchiveNotNamedForTheHost(t *testing.T) {
	foreign := "darwin_arm64"
	if goos, goarch := host(); goos == "darwin" && goarch == "arm64" {
		foreign = "linux_amd64"
	}
	name := "hatch_1.2.3_" + foreign + ".tar.gz"
	d := dist(t, map[string][]byte{name: toolTgz(t, toolName())}, name)
	var out, errb bytes.Buffer
	code := Run(t.Context(), []string{"check", "--dist", d, name, "--run", name + "=" + toolName(), "--run-timeout", "30s", "--", "version"}, &out, &errb)
	if code != exitUsage || !strings.Contains(errb.String(), "is not named for this host") {
		t.Fatalf("code %d, want %d naming the host:\n%s", code, exitUsage, errb.String())
	}
	if out.Len() != 0 {
		t.Errorf("stdout is not empty, so something was read:\n%s", out.String())
	}
	if left := unpacked(t); len(left) != 0 {
		t.Errorf("something was unpacked: %v", left)
	}
}

func TestDashDashEndsTheFlagsWithoutRunAsBefore(t *testing.T) {
	a, b := zipOf(t, "", "", "a/"), zipOf(t, "", "", "b/")
	d := dist(t, map[string][]byte{"a.zip": a, "b.zip": b}, "a.zip", "b.zip")
	code, out, stderr := check(t, d, nil, "a.zip", "--", "b.zip")
	if code != exitGreen {
		t.Fatalf("code %d:\n%s", code, stderr)
	}
	for _, want := range []string{"release: a.zip sha256 ", "release: b.zip sha256 ", "release: 2 artifacts hold"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestDashDashIsAFlagsValueWhenAFlagTakesIt(t *testing.T) {
	// --sums takes the next word whatever it is, so this -- is a value (and a bad one), not the end.
	var errb bytes.Buffer
	if _, err := parse([]string{"--dist", "d", "--run", "a.zip=x", "--sums", "--", "a.zip"}, &errb); err == nil {
		t.Fatal("a -- that is --sums' value was taken as the end of the flags")
	}
}

func TestRunUsage(t *testing.T) {
	name := hostName(".tar.gz")
	run := name + "=tool"
	for _, tc := range []struct {
		why  string
		args []string
	}{
		{"no timeout", []string{name, "--run", run}},
		{"a zero timeout", []string{name, "--run", run, "--run-timeout", "0s"}},
		{"a timeout with no run", []string{name, "--run-timeout", "1s"}},
		{"an expect with no run", []string{name, "--run-expect", "x"}},
		{"a run twice", []string{name, "--run", run, "--run", run, "--run-timeout", "1s"}},
		{"no =", []string{name, "--run", name, "--run-timeout", "1s"}},
		{"an artifact not named", []string{name, "--run", "other.tar.gz=tool", "--run-timeout", "1s"}},
		{"not an archive", []string{"x.sbom", "--run", "x.sbom=tool", "--run-timeout", "1s"}},
		{"a member that is a folder", []string{name, "--run", name + "=a/", "--run-timeout", "1s"}},
		{"a member outside", []string{name, "--run", name + "=../tool", "--run-timeout", "1s"}},
		{"an empty member", []string{name, "--run", name + "=", "--run-timeout", "1s"}},
		{"a bad expect", []string{name, "--run", run, "--run-timeout", "1s", "--run-expect", "["}},
	} {
		var out, errb bytes.Buffer
		args := append([]string{"check", "--dist", t.TempDir()}, tc.args...)
		if code := Run(t.Context(), args, &out, &errb); code != exitUsage {
			t.Errorf("%s: code %d, want %d:\n%s", tc.why, code, exitUsage, errb.String())
		}
	}
}
