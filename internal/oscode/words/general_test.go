package words

import (
	"slices"
	"strconv"
	"testing"
)

// Code that names a program, a variable or a file one system alone has is a hit of its row, and the words
// left out as mostly false are none.
//
// What it costs when this fails: code that runs on one system passes, or a project lists words that are no
// fault.
func TestWhatOneSystemAloneHasIsAHit(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(name, src string) []string {
		f, perr := parseGo(name, []byte(src))
		if perr != nil {
			t.Fatal(name, perr)
		}
		hits, _ := scanGo(all, []goFile{f})
		var out []string
		for _, h := range hits {
			out = append(out, h.id)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	texts := map[string]string{"prog-osascript": "osascript -e x", "prog-apt-get": "apt-get install x", "env-SystemRoot": "systemroot", "env-WSL": "$WSL_DISTRO_NAME", "end-plist": "a.plist"}
	for _, p := range []string{"launchctl", "systemctl", "loginctl", "journalctl", "schtasks", "crontab", "sysctl", "uname", "sw_vers", "vm_stat", "pmset", "tasklist", "taskkill", "powershell", "pwsh", "ioreg", "lsappinfo", "plutil", "codesign", "dscl", "icacls", "cygpath", "xdg-open", "pbcopy", "ldd", "otool", "brew", "apt"} {
		texts["prog-"+p] = p
	}
	for _, v := range []string{"windir", "ProgramFiles", "ComSpec"} {
		texts["env-"+v] = v
	}
	for _, v := range []string{"DBUS_SESSION_BUS_ADDRESS", "DISPLAY", "WAYLAND_DISPLAY"} {
		texts["env-"+v] = v
	}
	for id, text := range texts {
		if got := ids("p/a.go", "package p\nvar _ = "+strconv.Quote(text)+"\n"); !slices.Contains(got, id) {
			t.Errorf("%q: the hits are %q, want %s", text, got, id)
		}
	}
	for _, text := range []string{"cmd", "kind.service", "linux", "windows/amd64", "macos", "systemd"} {
		if got := ids("p/a.go", "package p\nvar _ = "+strconv.Quote(text)+"\n"); len(got) != 0 {
			t.Errorf("%q: the hits are %q, want none", text, got)
		}
	}
	for name, want := range map[string][]string{
		"p/a_unix_test.go": {"file-system"}, "p/a_linux_arm64.go": {"file-system"}, "p/a_other.go": {"file-system"},
		"p/a_other_test.go": {"file-system"}, "p/a_other_form_test.go": nil,
	} {
		if got := ids(name, "package p\n"); !slices.Equal(got, want) {
			t.Errorf("%s: the hits are %q, want %q", name, got, want)
		}
	}
	if got := ids("p/a.go", "//go:build darwin\n\npackage p\n"); !slices.Contains(got, "build-system") {
		t.Errorf("a build line: the hits are %q", got)
	}
	if got := ids("p/a.go", "package p\nimport _ \"github.com/shirou/gopsutil/v4/cpu\"\n"); !slices.Contains(got, "import-gopsutil") {
		t.Errorf("gopsutil: the hits are %q", got)
	}
	if got := ids("p/a.go", "package p\nfunc f() { C.sysctlbyname() }\n"); !slices.Contains(got, "code-sysctl") {
		t.Errorf("sysctlbyname: the hits are %q", got)
	}
}
