package release

import (
	"archive/tar"
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func sym(name, target string) ent { return ent{name: name, typ: tar.TypeSymlink, body: target} }

// An app beside links into it, one of them before its target, with spaces in the names.
func TestALinkToAFileOfTheArchiveAndASpaceInANamePass(t *testing.T) {
	t.Parallel()
	ents := []ent{
		dir("app/"), sym("app/tool", "Big App.app/Contents/MacOS/tool"),
		dir("app/Big App.app/"), file("app/Big App.app/Contents/MacOS/tool", "1"),
		file("app/Big App.app/Contents/Helpers/Big Database.app/db", "2"),
		sym("app/tool-database", "Big App.app/Contents/Helpers/Big Database.app/db"),
		sym("app/Big App.app/Contents/Helpers/tool", "../MacOS/tool"),
	}
	for _, args := range [][]string{nil, {"--wrapped"}} {
		code, _, stderr := one(t, "app.tar.gz", tgz(t, ents...), nil, args...)
		if code != 0 {
			t.Fatalf("%q: exit %d: %s", args, code, stderr)
		}
	}
}

// Without --wrapped the top folder is one like another, so a link may leave it and come back.
func TestAnUnwrappedLinkMayClimbToTheArchivesTop(t *testing.T) {
	t.Parallel()
	data := tgz(t, file("app/a", "1"), sym("app/l", "../app/a"), file("b", "2"), sym("app/m", "../b"))
	code, _, stderr := one(t, "app.tar.gz", data, nil)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestALinkOrASpaceThatIsRed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ents []ent
		has  string
	}{
		{"absolute", []ent{file("a", "1"), sym("l", "/a")}, "an empty name"},
		{"empty", []ent{sym("l", "")}, "an empty name"},
		{"dot", []ent{file("a", "1"), sym("l", "./a")}, `".", which is not a name`},
		{"up in the middle", []ent{file("b", "1"), file("d/a/x", "1"), sym("d/l", "a/../../b")}, `"..", which is not a name`},
		{"doubled slash", []ent{file("d/a", "1"), sym("l", "d//a")}, "an empty name"},
		{"slash at the end", []ent{file("a", "1"), sym("l", "a/")}, "an empty name"},
		{"backslash", []ent{file("a", "1"), sym("l", `.\a`)}, "ASCII letters"},
		{"out of the archive", []ent{file("a", "1"), sym("l", "../a")}, "leads out of the archive"},
		{"out of the archive from a folder", []ent{file("a", "1"), sym("d/l", "../../a")}, "leads out of the archive"},
		{"not there", []ent{sym("l", "a")}, `no regular file of exactly the name "a"`},
		{"case", []ent{file("A", "1"), sym("l", "a")}, `no regular file of exactly the name "a"`},
		{"a folder", []ent{dir("d/"), sym("l", "d")}, "no regular file"},
		{"a link", []ent{file("a", "1"), sym("m", "a"), sym("l", "m")}, `the link "l" to "m"`},
		{"beneath a link", []ent{file("a", "1"), sym("l", "a"), file("l/x", "2")}, "holds l as a file"},
		{"beneath a link by case", []ent{file("a", "1"), file("L/x", "2"), sym("l", "a")}, "holds l as a file"},
		{"name twice", []ent{file("a", "1"), sym("l", "a"), file("L", "2")}, "holds L twice"},
		{"name", []ent{file("a", "1"), sym("CON", "a")}, "reserved name"},
		{"name ends in a slash", []ent{file("a", "1"), sym("l/", "a")}, "ends in / and is not a folder"},
		{"space at a start", []ent{file("d/ a", "1")}, "starts or ends with a space"},
		{"space at an end", []ent{file("d /a", "1")}, "starts or ends with a space"},
		{"space at a target's end", []ent{file("a", "1"), sym("l", "a ")}, "starts or ends with a space"},
		{"reserved before a space", []ent{file("CON .txt", "1")}, "reserved name"},
		{"reserved before a space and two dots", []ent{file("d/nul .tar.gz", "1")}, "reserved name"},
		{"tab", []ent{file("a\tb", "1")}, "ASCII letters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, _, stderr := one(t, "a.tar.gz", tgz(t, tc.ents...), nil)
			wantRed(t, code, stderr, tc.has)
		})
	}
}

// Under --wrapped a link may climb to the wrap folder and no higher, though the path would end at an
// entry again: it breaks when the folder is renamed.
func TestAWrappedLinkStaysInItsFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, link, target string }{
		{"out and back in", "app/l", "../app/a"},
		{"from a folder", "app/d/l", "../../app/a"},
		{"out", "app/l", "../a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data := tgz(t, dir("app/"), file("app/a", "1"), sym(tc.link, tc.target))
			code, _, stderr := one(t, "app.tar.gz", data, nil, "--wrapped")
			wantRed(t, code, stderr, "leads out of the folder app/")
		})
	}
}

// meta is one header block of the type given and its data, as it stands before an entry.
func meta(t *testing.T, typ byte, data string) []byte {
	t.Helper()
	all := tarBytes(t, file("m", data))
	b := slices.Clone(all[:len(all)-2*block]) // every block of the data
	b[156] = typ
	checksum(b)
	return b
}

// checksum writes the header block's own sum into it.
func checksum(b []byte) {
	copy(b[148:156], "        ")
	sum := 0
	for _, c := range b[:block] {
		sum += int(c)
	}
	copy(b[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

// patched is the entry as Go writes it, with its header's bytes at each offset given replaced.
func patched(t *testing.T, e ent, at map[int]string) []byte {
	t.Helper()
	all := tarBytes(t, e)
	b := slices.Clone(all[:len(all)-2*block]) // without the end blocks
	for off, s := range at {
		copy(b[off:], s)
	}
	checksum(b)
	return b
}

// Each is an archive another reader takes another way, by the bytes of a header block.
func TestAHeaderTwoReadersCouldReadApartIsRed(t *testing.T) {
	t.Parallel()
	const gnu, nuls = "ustar  \x00", "\x00\x00\x0000001000\x00"
	x := patched(t, file("x", "1"), nil)
	hidden := string(patched(t, sym("hidden", "/etc/passwd"), nil))
	long := meta(t, tar.TypeGNULongName, hidden)
	copy(long[124:136], nuls)
	checksum(long[:block])
	pax := meta(t, tar.TypeXHeader, record("comment", "a"))
	copy(pax[124:136], "\x00\x0000000015\x00\x00")
	checksum(pax[:block])
	link := patched(t, sym("l", "x"), nil)
	inA := patched(t, file("a", hidden), nil) // its data is a link's header
	paxOf := func(records string) []byte { return meta(t, tar.TypeXHeader, records) }
	key := func(k string) string { return "the PAX record " + strconv.Quote(k) }
	for _, tc := range []struct {
		name  string
		parts [][]byte
		has   string
	}{
		{"a GNU prefix", [][]byte{x, patched(t, sym("l", "../../x"), map[int]string{257: gnu, 345: "a/b"}), patched(t, file("l/f", "1"), nil)}, "where a ustar one has a prefix"},
		{"a size after NULs", [][]byte{patched(t, file("a", hidden), map[int]string{124: nuls})}, "11 octal digits"},
		{"an extended size after NULs", [][]byte{x, pax, link}, "11 octal digits"},
		{"a long name after the last entry", [][]byte{x, long}, "after the last entry"},
		{"another magic", [][]byte{patched(t, file("ok", "1"), map[int]string{257: "ustar 00", 345: "../.."})}, "neither of the ustar"},
		{"star's trailer", [][]byte{patched(t, file("ok", "1"), map[int]string{508: "tar\x00"})}, "star's form"},
		{"an empty long link", [][]byte{x, meta(t, tar.TypeGNULongLink, "\x00"), link}, "empty GNU long name or long link"},
		{"an empty PAX size", [][]byte{paxOf(record("size", "")), inA}, key("size")},
		{"a signed PAX size", [][]byte{paxOf(record("size", "+512")), inA}, key("size")},
		{"a right PAX size", [][]byte{paxOf(record("size", "1")), x}, key("size")},
		{"a charset", [][]byte{paxOf(record("hdrcharset", "BINARY")), x}, key("hdrcharset")},
		{"a key nobody knows", [][]byte{paxOf(record("who", "a")), x}, key("who")},
		{"a real size", [][]byte{paxOf(record("SCHILY.realsize", "3")), patched(t, file("a", "123456789"), nil)}, key("SCHILY.realsize")},
		{"a signed record length", [][]byte{paxOf("+14 path=good\n"), patched(t, file("../../evil", "1"), nil)}, "record's length"},
		{"a record length after a zero", [][]byte{paxOf("012 path=ok\n"), x}, "record's length"},
		{"a record of a million bytes", [][]byte{paxOf(record("uname", strings.Repeat("u", 1_000_000))), x}, "record's length"},
		{"an empty long name", [][]byte{meta(t, tar.TypeGNULongName, "\x00"), x}, "empty GNU long name or long link"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data := slices.Concat(append(tc.parts, make([]byte, 2*block))...)
			code, _, stderr := one(t, "a.tar.gz", gz(t, data), nil)
			wantRed(t, code, stderr, tc.has)
		})
	}
}

// The stream ends inside the padding of a long link whose size archive/tar reads past its NULs:
// it answers as at a whole end, and another reader lists the header the link's data starts with.
func TestAStreamCutInAnExtendedHeaderIsRed(t *testing.T) {
	t.Parallel()
	x := patched(t, file("x", strings.Repeat("a", block)), nil)
	long := meta(t, tar.TypeGNULongLink, string(patched(t, file("../../evil", ""), nil))+strings.Repeat("a", 300))
	copy(long[124:136], "\x00\x00\x0000001454\x00")
	checksum(long[:block])
	code, _, stderr := one(t, "a.tar.gz", gz(t, append(x, long[:block+812]...)), nil)
	wantRed(t, code, stderr, "after the last entry")
}

func TestAPAXHeaderOfTheKeysThatMayStandPasses(t *testing.T) {
	t.Parallel()
	var records string
	for _, kv := range [][2]string{
		{"path", "a"}, {"linkpath", "b"}, {"mtime", "1"}, {"atime", "1"}, {"ctime", "1"},
		{"uid", "1"}, {"gid", "1"}, {"uname", "u"}, {"gname", "g"},
	} {
		records += record(kv[0], kv[1])
	}
	data := slices.Concat(tarBytes(t, file("b", "1"))[:2*block], meta(t, tar.TypeXHeader, records), tarBytes(t, sym("l", "x")))
	code, _, stderr := one(t, "a.tar.gz", gz(t, data), nil)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

// macOS tar lists the first of these as x and l -> ../../x: the link ._l gives its target to the file l.
func TestAMacMetadataNameInATarIsRed(t *testing.T) {
	t.Parallel()
	for name, ents := range map[string][]ent{
		"a link":   {file("x", "1"), sym("a/b/._l", "../../x"), file("l", "12")},
		"a file":   {file("._x", "123"), file("x", "1")},
		"a folder": {dir("._d/"), file("x", "1")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, _, stderr := one(t, "a.tar.gz", tgz(t, ents...), nil)
			wantRed(t, code, stderr, "reads as metadata")
		})
	}
}

func TestAFolderThatSaysItHoldsBytesIsRed(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "d/", Typeflag: tar.TypeDir, Size: 5}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := one(t, "a.tar.gz", gz(t, b.Bytes()), nil)
	wantRed(t, code, stderr, "says it holds 5 bytes")
}

// Each of these stands before a link that reads as one to a, while another reader may take another
// target.
func TestAnEntryWithHeadersTwoReadersCouldReadApartIsRed(t *testing.T) {
	t.Parallel()
	whole := tarBytes(t, file("a", "1"), sym("l", "a"))
	first, rest := whole[:2*block], whole[2*block:]
	out := meta(t, tar.TypeXHeader, "17 linkpath=/etc\n")
	other := meta(t, tar.TypeXHeader, "11 mtime=1\n")
	long := meta(t, tar.TypeGNULongLink, "a\x00")
	for _, tc := range []struct {
		name  string
		metas [][]byte
		has   string
	}{
		{"two PAX headers", [][]byte{out, other}, "two extended headers"},
		{"a PAX and a GNU one", [][]byte{out, long}, "two extended headers"},
		{"two long links", [][]byte{long, long}, "two extended headers"},
		{"an empty PAX linkpath", [][]byte{meta(t, tar.TypeXHeader, "13 linkpath=\n")}, "an empty PAX linkpath"},
		{"headers with no end", [][]byte{bytes.Repeat(other, headMax/len(other)+1)}, "bytes of headers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data := bytes.Join(slices.Concat([][]byte{first}, tc.metas, [][]byte{rest}), nil)
			code, _, stderr := one(t, "a.tar.gz", gz(t, data), nil)
			wantRed(t, code, stderr, tc.has)
		})
	}
	// What the two writers make: one PAX header, or one GNU long name and one long link.
	for _, format := range []tar.Format{tar.FormatPAX, tar.FormatGNU} {
		t.Run("a long name and a long link pass, "+format.String(), func(t *testing.T) {
			t.Parallel()
			name := strings.Repeat("n", 150)
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			for _, h := range []*tar.Header{
				{Name: name, Typeflag: tar.TypeReg, Format: format},
				{Name: name + "l", Typeflag: tar.TypeSymlink, Linkname: name, Format: format},
			} {
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			code, _, stderr := one(t, "a.tar.gz", gz(t, b.Bytes()), nil)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
		})
	}
}

// record is one PAX record: its own length in decimal, a space, key=value and a newline.
func record(key, value string) string {
	rest := " " + key + "=" + value + "\n"
	n := len(rest)
	for n != len(rest)+len(strconv.Itoa(n)) {
		n = len(rest) + len(strconv.Itoa(n))
	}
	return strconv.Itoa(n) + rest
}

// archive/tar reads this entry as the file a; a reader that knows no sparse file writes ../../x.
func TestASparseRecordIsRed(t *testing.T) {
	t.Parallel()
	x := meta(t, tar.TypeXHeader, record("path", "../../x")+record("GNU.sparse.name", "a")+
		record("GNU.sparse.numblocks", "1")+record("GNU.sparse.map", "0,1")+record("GNU.sparse.size", "1"))
	data := append(x, tarBytes(t, file("m", "1"))...)
	code, _, stderr := one(t, "a.tar.gz", gz(t, data), nil)
	wantRed(t, code, stderr, "the PAX record \"GNU.sparse.")
}

// A name alone, with no sparse version or map: archive/tar leaves the link a/b/link, which stays in
// the archive, while libarchive reads it as top, from where ../../x leads out.
func TestASparseNameOnALinkIsRed(t *testing.T) {
	t.Parallel()
	x := meta(t, tar.TypeXHeader, record("GNU.sparse.name", "top"))
	data := slices.Concat(tarBytes(t, file("x", "1"))[:2*block], x, tarBytes(t, sym("a/b/link", "../../x")))
	code, _, stderr := one(t, "a.tar.gz", gz(t, data), nil)
	wantRed(t, code, stderr, "the PAX record \"GNU.sparse.")
}

func TestALinkThatSaysItHoldsBytesIsRed(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "a", Size: 5}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := one(t, "a.tar.gz", gz(t, b.Bytes()), nil)
	wantRed(t, code, stderr, "says it holds 5 bytes")
}

func TestASpaceStaysRedInAnArtifactAndItsLine(t *testing.T) {
	t.Parallel()
	t.Run("artifact", func(t *testing.T) {
		t.Parallel()
		code, _, stderr := one(t, "a b.tar.gz", tgz(t, file("x", "1")), nil)
		wantRed(t, code, stderr, "ASCII letters")
	})
	t.Run("a line", func(t *testing.T) {
		t.Parallel()
		d := dist(t, map[string][]byte{"a.tar.gz": tgz(t, file("x", "1"))}, "a.tar.gz")
		writeSums(t, d, strings.Repeat("0", 64)+"  a b.tar.gz\n")
		code, _, stderr := check(t, d, nil, "a.tar.gz")
		wantRed(t, code, stderr, "ASCII letters")
	})
}
