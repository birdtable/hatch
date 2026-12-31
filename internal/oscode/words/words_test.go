package words

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// plants is one file of each kind, in each spelling that is read, and the controls near each: a
// comment or a string that only mentions one, a URL path, a constant a + joins and a local name that
// shadows a package. A file under p/ is a hit of the kind its name starts with.
func plants() map[string]string {
	pkg := "package x\n\n"
	bs := string(rune(92))
	return map[string]string{
		"p/a1.go":           pkg + "import \"syscall\"\n\nvar A = syscall.Getpid\n",
		"p/a2.go":           pkg + "import _ \"os/signal\"\n",
		"p/a3.go":           pkg + "import u \"golang.org/x/sys/unix\"\n\nvar A = u.Getpid\n",
		"p/b3.go":           pkg + "import \"os\"\n\nfunc f(i os.FileInfo) any { return i.Mode().Perm() }\n",
		"p/b4.go":           pkg + "import \"os\"\n\nfunc f(i os.FileInfo) any { return i.Mode() &^ 0 }\n",
		"p/b7.go":           pkg + "const mode = 0o644\n",
		"p/b8.go":           pkg + "import \"os\"\n\nfunc f(i os.FileInfo) bool { return i.Mode() == 0755 }\n",
		"p/b9.go":           pkg + "import \"os\"\n\nvar B = os.ModePerm\n",
		"p/c9.go":           pkg + "var C = `dir" + bs + "file.txt`\n",
		"p/c10.go":          pkg + "var C = `" + bs + bs + "host" + bs + "share`\n",
		"p/c11.go":          pkg + "var C = `in C:" + bs + "Users`\n",
		"p/d4.go":           pkg + "var D = \"#!/" + "bin/sh\\n\"\n",
		"p/d5.go":           pkg + "var D = \"/" + "private/var/x\"\n",
		"p/d6.go":           pkg + "var D = \"/" + "Volumes/disk\"\n",
		"p/d7.go":           pkg + "var D = \"a,/" + "tmp/x\"\n",
		"p/e1.go":           pkg + "var E = \"HOME\"\n",
		"p/e2.go":           pkg + "var E = \"XDG_CONFIG_HOME\"\n",
		"p/e3.go":           pkg + "var E = \"USERPROFILE\"\n",
		"p/f1.go":           pkg + "var F = \"git.exe\"\n",
		"p/f2.go":           pkg + "var F = \".exe\"\n",
		"p/f3.go":           pkg + "var F = \"setup.BAT\"\n",
		"p/f4.go":           pkg + "var F = \"run.cmd\"\n",
		"p/f5.go":           pkg + "var F = \"GIT.EXE\"\n",
		"p/e4.go":           pkg + "var E = \"$" + "HOME/x\"\n",
		"p/e5.go":           pkg + "var E = \"${" + "HOME}\"\n",
		"p/e6.go":           pkg + "var E = \"%" + "APPDATA%/x\"\n",
		"p/e7.go":           pkg + "var E = \"HOME" + "=/x\"\n",
		"p/c15.go":          pkg + "var C = `go" + bs + "changie`\n",
		"p/c16.go":          pkg + "var C = `svc" + bs + "a.go`\n",
		"p/c17.go":          pkg + "var C = `.." + bs + "a.go`\n",
		"p/c18.go":          pkg + "var C = `internal" + bs + "api`\n",
		"p/c19.go":          pkg + "var C = `zorb" + bs + "quux`\n",
		"plain/esc1.go":     pkg + "var C = `a" + bs + "b`\n",
		"plain/esc2.go":     pkg + "var C = `zorb" + bs + "tquux`\n",
		"plain/esc3.go":     pkg + "var C = `land" + bs + "nboth`\n",
		"plain/esc4.go":     pkg + "var C = `fil" + bs + "u0065s`\n",
		"plain/esc5.go":     pkg + "var C = `a" + bs + "x1b`\n",
		"plain/esc6.go":     pkg + "var C = `name" + bs + "U0000fe0f`\n",
		"plain/esc7.go":     pkg + "var C = `zorb" + bs + "161uux`\n",
		"plain/esc8.go":     pkg + "var C = `" + bs + "" + bs + "x1b`\n",
		"plain/esc9.go":     pkg + "var C = `" + bs + "" + bs + "'quux`\n",
		"plain/esc10.go":    pkg + "var C = `" + bs + "" + bs + "/`\n",
		"p/c20.go":          pkg + "var C = `" + bs + bs + "nas" + bs + "tmp`\n",
		"p/d13.go":          pkg + "var J = " + strings.Repeat(`"" + `, 30) + `"/ho" + "me/x"` + "\n",
		"plain/env2.go":     pkg + "var E = \"$" + "HOMEPAGE\"\nvar F = \"%" + "HOME\"\nvar G = \"HOME" + "WORK=1\"\n",
		"plain/env.go":      pkg + "var E = \"HOME is where\"\nvar H = \"HOMEPAGE\"\nvar X = \"XDG\"\n",
		"plain/exe.go":      pkg + "var F = \"the exe file\"\nvar G = \"a.exec\"\nvar H = \"exe\"\n",
		"plain/re.go":       pkg + "var R = `^a" + bs + "d+$`\nvar S = \"a" + bs + "n\"\n",
		"plain/dec.go":      pkg + "var D = 0\nvar E = 1.5\nvar F = 0x1f\nvar G = 755\n",
		"plain/sep1.go":     pkg + "import \"path/filepath\"\n\nvar C = filepath.Separator\n",
		"plain/sep2.go":     pkg + "import \"os\"\n\nvar C = os.PathSeparator\n",
		"p/c6.go":           pkg + "var C = `C:" + bs + "Users`\n",
		"p/d1.go":           pkg + "var D = \"/" + "home/runner/work\"\n",
		"p/d2.go":           pkg + "var D = []string{\"--root\", \"/" + "tmp\"}\n",
		"p/d3.go":           pkg + "var D = \"PATH=/" + "usr/bin:" + "/" + "bin\"\n",
		"plain/comment.go":  pkg + "// syscall, os.FileMode, filepath.Separator and /" + "home/x in a comment name no system.\nvar Plain = 1\n",
		"plain/url.go":      pkg + "var U = \"https://example.org/home/x\"\n",
		"p/d12.go":          pkg + "const dir = \"/ho\"\n\nvar J = dir + \"me/x\"\n",
		"p/e9.go":           pkg + "var E = \"LocalAppData\"\n",
		"plain/word.go":     pkg + "var W = \"the /tmpl and /homes folders\"\n",
		"plain/local.go":    pkg + "var os = struct{ FileMode, PathSeparator int }{}\n\nvar L = os.FileMode + os.PathSeparator\n",
		"plain/mode.go":     pkg + "type M struct{}\n\nfunc (M) Mode() int { return 1 }\n\nvar P = M{}.Mode() + 644\n",
		"plain/zero.go":     pkg + "import \"os\"\n\nfunc f() error { return os.Truncate(\"d\", 0) }\n",
		"plain/fp.go":       pkg + "import \"path/filepath\"\n\nvar F = filepath.Join(\"a\", \"b\")\n",
		"plain/mode1.go":    pkg + "import \"os\"\n\nvar B os.FileMode\n",
		"plain/mode2.go":    pkg + "import \"io/fs\"\n\nvar B fs.FileMode\n",
		"plain/perm1.go":    pkg + "import \"os\"\n\nfunc f() error { return os.MkdirAll(\"d\", 0o755) }\n",
		"plain/perm2.go":    pkg + "import \"os\"\n\nfunc f() error { return os.WriteFile(\"d\", nil, 0644) }\n",
		"plain/perm3.go":    pkg + "import \"io/fs\"\n\nvar M = fs.FileMode(0o600)\n",
		"plain/slash.go":    pkg + "import fp \"path/filepath\"\n\nvar C = fp.ToSlash\nvar D = fp.FromSlash\n",
		"plain/list.go":     pkg + "import \"os\"\nimport \"path/filepath\"\n\nvar C = filepath.ListSeparator\nvar D = os.PathListSeparator\nvar E = filepath.SplitList\n",
		"plain/bs.go":       pkg + "var C = \"" + bs + bs + "\"\nvar D = '" + bs + bs + "'\n",
		"plain/pct.go":      pkg + "var P = \"%s://%s%s\"\n",
		"plain/devnull1.go": pkg + "var W = func(w string) bool { return w == \"/" + "dev/null\" || \"/" + "dev/null\" != w }\n",
		"plain/devnull2.go": pkg + "func f(w string) bool {\n\tswitch w {\n\tcase \"/" + "dev/null\":\n\t\treturn true\n\t}\n\treturn false\n}\n",
		"p/c12.go":          pkg + "var C = `x C:" + bs + "y`\n",
		"p/d8.go":           pkg + "var D = \"/" + "dev/null\"\n",
		"p/d9.go":           pkg + "func f(p string) bool { return p == \"/" + "etc/x\" }\n",
		"p/d10.go":          pkg + "func f(p string) bool {\n\tswitch p {\n\tcase \"/" + "tmp\":\n\t\treturn true\n\t}\n\treturn false\n}\n",
		"p/d11.go":          pkg + "func f(p string) bool { return p == \"/" + "dev/null/x\" }\n",
		"p/b10.go":          pkg + "func wantMode(t any, p string, m uint32) {}\n\nfunc f() { wantMode(nil, \"p\", 0o600) }\n",
		"p/b11.go":          pkg + "type h struct{}\n\nfunc (h) Want(m uint32) {}\n\nfunc f() { h{}.Want(0o600) }\n",
		"p/b12.go":          pkg + "import \"os\"\n\nfunc f() error { return os.Truncate(\"d\", 0o644) }\n",
		"p/b13.go":          pkg + "import \"os\"\n\nfunc f() error { return os.WriteFile(\"d\", nil, 0o644, 0o600) }\n",
		"p/c13.go":          pkg + "import \"fmt\"\n\nvar C = fmt.Sprintf(`%c:" + bs + "`, 'C')\n",
		"p/c14.go":          pkg + "import \"fmt\"\n\nvar C = fmt.Sprintf(\"%c:" + "/x\", 'C')\n",
		"plain/pct2.go":     pkg + "var P = \"%s://%s\"\nvar Q = \"%d:%d\"\nvar R = \"%v: %v\"\n",
		"plain/perm4.go":    pkg + "import \"os\"\n\nfunc f(r *os.Root, h interface{ SetMode(uint32) }) error {\n\th.SetMode(0o755)\n\treturn r.MkdirAll(\"d\", 0o700)\n}\n",
		"plain/perm5.go":    pkg + "import \"github.com/birdtable/go-files/write\"\nimport c \"github.com/birdtable/go-files/confine\"\n\nvar W = write.Mode(0o600)\nvar M = c.Mkdir\nvar D, _ = c.Mkdir(nil, \"d\", 0o700)\n",
		"plain/perm6.go":    pkg + "import \"github.com/birdtable/go-files/trust/trusttest\"\n\nfunc f() { trusttest.Perm(nil, \"p\", 0o700) }\n",
		"p/c1.go":           pkg + "import \"path/filepath\"\n\nfunc f() bool { return '/' == filepath.Separator }\n",
		"plain/sep.go":      pkg + "import \"path/filepath\"\n\nfunc f(r rune) bool { return r == filepath.Separator }\n",
		"p/c2.go":           pkg + "import \"os\"\n\nvar C = os.PathSeparator == '/'\n",
	}
}

// A word a constant of a join already holds is that constant's hit, and not the join's too. A
// constant declared by itself never ends, so it is read to the bound and said.
func TestAJoinedConstantsWordIsCountedOnce(t *testing.T) {
	t.Parallel()
	words, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseGo("p/a.go", []byte("package p\n\nconst dir = \"/tmp\"\n\nconst loop = loop + \"x\"\n\nvar A = dir + \"/y\"\nvar B = loop\n"))
	if err != nil {
		t.Fatal(err)
	}
	hits, notes := scanGo(words, []goFile{f})
	if len(hits) != 1 || hits[0].line != 3 {
		t.Errorf("hits %+v, want one on line 3", hits)
	}
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "p/a.go:5: a join too long or too deep") {
		t.Errorf("notes %q, want one for the constant declared by itself", notes)
	}
}

// Constants that each use the next twice make more parts than are read, and that is said.
func TestAJoinTooLongIsSaidNotRead(t *testing.T) {
	t.Parallel()
	words, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	src := "package p\n\nconst c0 = \"/tmp/x\"\n"
	for i := 1; i <= 14; i++ {
		src += fmt.Sprintf("const c%d = c%d + c%d\n", i, i-1, i-1)
	}
	f, err := parseGo("p/a.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	hits, notes := scanGo(words, []goFile{f})
	if len(notes) == 0 || !strings.Contains(notes[len(notes)-1], "too long") || len(hits) != 1 {
		t.Errorf("hits %d, notes %q; want the one literal and a note", len(hits), notes)
	}
}

// A package whose folder is its major version goes by the folder above.
func TestAPackageOfAMajorVersionIsNamed(t *testing.T) {
	t.Parallel()
	words, err := table(builtinWords, []byte("ours-run | F | example.com/run/v2.Daemon | selector | - | why | instead\n"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseGo("p/a.go", []byte("package p\n\nimport \"example.com/run/v2\"\n\nvar A = run.Daemon\n"))
	if err != nil {
		t.Fatal(err)
	}
	if hits, _ := scanGo(words, []goFile{f}); len(hits) != 1 || hits[0].id != "ours-run" {
		t.Errorf("hits %+v, want ours-run", hits)
	}
}

// A release a project's row claims would open it at every move of the pin.
func TestAProjectsFileHasNoSinceLine(t *testing.T) {
	t.Parallel()
	_, err := table(builtinWords, []byte("since v99.0.0\n"))
	if err == nil || !strings.Contains(err.Error(), "since line") {
		t.Errorf("%v, want the line refused", err)
	}
}

func TestEachKindIsSeenAndNoControlIs(t *testing.T) {
	t.Parallel()
	words, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, w := range words {
		kinds[w.id] = w.kind
	}
	var files []goFile
	for name, body := range plants() {
		f, err := parseGo(name, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b goFile) int { return strings.Compare(a.rel, b.rel) })
	found := map[string]string{}
	hits, _ := scanGo(words, files)
	for _, h := range hits {
		if !strings.Contains(found[h.file], kinds[h.id]) {
			found[h.file] += kinds[h.id]
		}
	}
	for name := range plants() {
		got := found[name]
		switch {
		case strings.HasPrefix(name, "p/") && got != strings.ToUpper(name[2:3]):
			t.Errorf("the plant %s: kinds %q, want %q", name, got, strings.ToUpper(name[2:3]))
		case strings.HasPrefix(name, "plain/") && got != "":
			t.Errorf("the control %s is a hit of kinds %q", name, got)
		}
	}
}
