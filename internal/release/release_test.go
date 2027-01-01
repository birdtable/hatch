package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ent is one tar entry a test writes.
type ent struct {
	name string
	typ  byte
	body string
}

func file(name, body string) ent { return ent{name: name, typ: tar.TypeReg, body: body} }
func dir(name string) ent        { return ent{name: name, typ: tar.TypeDir} }

func tarBytes(t *testing.T, ents ...ent) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range ents {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Size: int64(len(e.body))}
		body := e.body
		if e.typ == tar.TypeSymlink || e.typ == tar.TypeLink {
			h.Linkname, h.Size, body = e.body, 0, "" // a link's body is its target
		}
		if e.typ == tar.TypeDir {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gz(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func tgz(t *testing.T, ents ...ent) []byte { return gz(t, tarBytes(t, ents...)) }

// zipOf writes a zip of the names, after prefix: a name ending in / is a folder, any other holds "x".
func zipOf(t *testing.T, prefix string, comment string, names ...string) []byte {
	t.Helper()
	b := bytes.NewBufferString(prefix)
	zw := zip.NewWriter(b)
	zw.SetOffset(int64(len(prefix)))
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(n, "/") {
			if _, err := io.WriteString(w, "x"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if comment != "" {
		if err := zw.SetComment(comment); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// dist writes files into a new folder, and a checksums.txt with a line for each name in listed.
func dist(t *testing.T, files map[string][]byte, listed ...string) string {
	t.Helper()
	d := t.TempDir()
	var sums strings.Builder
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(d, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range listed {
		fmt.Fprintf(&sums, "%s  %s\n", sum(files[name]), name)
	}
	if err := os.WriteFile(filepath.Join(d, "checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// check runs hatch release check on folder d with args, mod setting the caps or the seam.
func check(t *testing.T, d string, mod func(*job), args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	j, err := parse(append([]string{"--dist", d}, args...), &errb)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if mod != nil {
		mod(&j)
	}
	code := run(context.Background(), j, &out, &errb)
	return code, out.String(), errb.String()
}

func wantRed(t *testing.T, code int, stderr, has string) {
	t.Helper()
	if code != exitRed || !strings.Contains(stderr, has) {
		t.Fatalf("code %d, want %d with %q in stderr:\n%s", code, exitRed, has, stderr)
	}
}

func TestGreen(t *testing.T) {
	files := map[string][]byte{
		"app-1.0.tar.gz": tgz(t, dir("app-1.0/"), file("app-1.0/app", "bin"), file("app-1.0/README.md", "r")),
		"app-1.0.zip":    zipOf(t, "", "", "app-1.0/", "app-1.0/app.exe"),
		"app-1.0.sbom":   []byte("{}"),
	}
	d := dist(t, files, "app-1.0.tar.gz", "app-1.0.zip", "app-1.0.sbom")
	code, out, stderr := check(t, d, nil, "--wrapped", "--held", "*.tar.gz", "--held", "*.zip",
		"app-1.0.tar.gz", "app-1.0.zip", "app-1.0.sbom")
	if code != exitGreen {
		t.Fatalf("code %d:\n%s", code, stderr)
	}
	for _, want := range []string{
		"release: app-1.0.tar.gz sha256 " + sum(files["app-1.0.tar.gz"]) + ", 3 entries\n",
		"release: app-1.0.zip sha256 " + sum(files["app-1.0.zip"]) + ", 2 entries\n",
		"release: app-1.0.sbom sha256 " + sum(files["app-1.0.sbom"]) + ", not an archive\n",
		"release: 3 artifacts hold to checksums.txt (sha256 ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"verify"}, {"check"}, {"check", "--dist", "x"}, {"check", "a.zip"},
		{"check", "--dist", "x", "--held", "[", "a.zip"}, {"check", "--dist", "x", "--sums", "../s", "a.zip"}} {
		var out, errb bytes.Buffer
		if code := Run(context.Background(), args, &out, &errb); code != exitUsage {
			t.Errorf("%q: code %d, want %d", args, code, exitUsage)
		}
	}
	d := t.TempDir()
	if code, _, _ := check(t, d, nil, "a.zip"); code != exitUsage {
		t.Errorf("no checksum file: code %d, want %d", code, exitUsage)
	}
}

func TestTheFolderAgreesWithItsChecksumFile(t *testing.T) {
	a, b := tgz(t, file("a", "1")), tgz(t, file("b", "2"))
	t.Run("tampered", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a}, "a.tar.gz")
		if err := os.WriteFile(filepath.Join(d, "a.tar.gz"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := check(t, d, nil, "a.tar.gz")
		wantRed(t, code, stderr, "has sha256 "+sum(b))
	})
	t.Run("missing line", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a, "b.tar.gz": b}, "a.tar.gz")
		code, _, stderr := check(t, d, nil, "a.tar.gz", "b.tar.gz")
		wantRed(t, code, stderr, "b.tar.gz has no line")
	})
	t.Run("extra line", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a, "b.tar.gz": b}, "a.tar.gz", "b.tar.gz")
		code, _, stderr := check(t, d, nil, "a.tar.gz")
		wantRed(t, code, stderr, "b.tar.gz has a line in checksums.txt and is not an artifact named")
	})
	t.Run("unlisted held", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a, "b.tar.gz": b}, "a.tar.gz")
		code, _, stderr := check(t, d, nil, "--held", "*.tar.gz", "a.tar.gz")
		wantRed(t, code, stderr, "b.tar.gz matches --held and has no line")
	})
	t.Run("unlisted held in another case", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a, "X.TAR.GZ": b}, "a.tar.gz")
		code, _, stderr := check(t, d, nil, "--held", "*.tar.gz", "a.tar.gz")
		wantRed(t, code, stderr, "X.TAR.GZ matches --held and has no line")
	})
	t.Run("unlisted archive with no --held", func(t *testing.T) {
		for _, name := range []string{"b.tar.gz", "B.ZIP"} {
			d := dist(t, map[string][]byte{"a.tar.gz": a, name: b}, "a.tar.gz")
			code, _, stderr := check(t, d, nil, "a.tar.gz")
			wantRed(t, code, stderr, name+" matches --held and has no line")
		}
	})
	t.Run("a --held replaces the default", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a, "b.tar.gz": b}, "a.tar.gz")
		if code, _, stderr := check(t, d, nil, "--held", "*.none", "a.tar.gz"); code != exitGreen {
			t.Fatalf("code %d:\n%s", code, stderr)
		}
	})
	t.Run("an archive of a kind not read", func(t *testing.T) {
		for _, name := range []string{"a.tgz", "a.TAR.XZ", "a.7z"} {
			d := dist(t, map[string][]byte{name: a}, name)
			code, _, stderr := check(t, d, nil, name)
			wantRed(t, code, stderr, "which this check does not read")
		}
	})
	t.Run("artifact named twice by case", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a}, "a.tar.gz")
		code, _, stderr := check(t, d, nil, "a.tar.gz", "A.tar.gz")
		wantRed(t, code, stderr, "is named twice")
	})
}

func TestTheChecksumFileIsReadStrictly(t *testing.T) {
	a := tgz(t, file("a", "1"))
	line := sum(a) + "  a.tar.gz\n"
	for _, tc := range []struct{ name, text, has string }{
		{"empty", "", "it is empty"},
		{"malformed", "not a line\n", "line 1 is not"},
		{"one space", sum(a) + " a.tar.gz\n", "line 1 is not"},
		{"uppercase hex", strings.ToUpper(sum(a)) + "  a.tar.gz\n", "line 1 is not"},
		{"no last newline", strings.TrimSuffix(line, "\n"), "no newline"},
		{"duplicate", line + line, "line 2 names a.tar.gz"},
		{"case-fold duplicate", line + sum(a) + "  A.TAR.GZ\n", "line 2 names A.TAR.GZ"},
		{"non-ASCII", line + sum(a) + "  é.tar.gz\n", "ASCII letters"},
		{"trailing dot", line + sum(a) + "  a.tar.gz.\n", "ends in a dot"},
		{"nul.txt", line + sum(a) + "  nul.txt\n", "reserved name"},
		{"Com1", line + sum(a) + "  Com1\n", "reserved name"},
		{"colon", line + sum(a) + "  a:b\n", "ASCII letters"},
		{"slash", line + sum(a) + "  d/a.tar.gz\n", "ASCII letters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := dist(t, map[string][]byte{"a.tar.gz": a})
			if err := os.WriteFile(filepath.Join(d, "checksums.txt"), []byte(tc.text), 0o644); err != nil {
				t.Fatal(err)
			}
			code, _, stderr := check(t, d, nil, "a.tar.gz")
			wantRed(t, code, stderr, tc.has)
		})
	}
}

func TestFilesAreReadAsStatedAndNeverThroughALink(t *testing.T) {
	a, b := tgz(t, file("a", "1")), tgz(t, file("b", "2"))
	t.Run("artifact is a link", func(t *testing.T) {
		d := dist(t, map[string][]byte{"real.tar.gz": a}, "real.tar.gz")
		if err := os.Symlink("real.tar.gz", filepath.Join(d, "a.tar.gz")); err != nil {
			t.Skipf("no symbolic link here: %v", err)
		}
		writeSums(t, d, sum(a)+"  a.tar.gz\n")
		code, _, stderr := check(t, d, nil, "a.tar.gz")
		wantRed(t, code, stderr, "not a regular file")
	})
	t.Run("checksum file is a link", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a}, "a.tar.gz")
		if err := os.Rename(filepath.Join(d, "checksums.txt"), filepath.Join(d, "real.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.txt", filepath.Join(d, "checksums.txt")); err != nil {
			t.Skipf("no symbolic link here: %v", err)
		}
		code, _, stderr := check(t, d, nil, "a.tar.gz")
		wantRed(t, code, stderr, "the checksum file checksums.txt: not a regular file")
	})
	t.Run("swapped between stat and open", func(t *testing.T) {
		d := dist(t, map[string][]byte{"a.tar.gz": a}, "a.tar.gz")
		swap := func(j *job) {
			j.opening = func(name string) {
				if name != "a.tar.gz" {
					return
				}
				other := filepath.Join(d, "other")
				if err := os.WriteFile(other, b, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(other, filepath.Join(d, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		code, _, stderr := check(t, d, swap, "a.tar.gz")
		wantRed(t, code, stderr, "it was swapped")
	})
}

func writeSums(t *testing.T, d, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(d, "checksums.txt"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// one checks a single archive artifact named name, holding data, under mod and args.
func one(t *testing.T, name string, data []byte, mod func(*job), args ...string) (int, string, string) {
	t.Helper()
	d := dist(t, map[string][]byte{name: data}, name)
	return check(t, d, mod, append(args, name)...)
}

func TestEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		ents []ent
		has  string
	}{
		{"climbs out", []ent{file("a/../../x", "1")}, `".."`},
		{"absolute", []ent{file("/etc/x", "1")}, "an empty name"},
		{"hard link", []ent{file("a", "1"), {name: "l", typ: tar.TypeLink, body: "a"}}, "not a regular file, a folder or a symbolic link"},
		{"duplicate", []ent{file("a", "1"), file("a", "2")}, "holds a twice"},
		{"case-fold duplicate", []ent{file("README", "1"), file("readme", "2")}, "holds readme twice"},
		{"file and a folder beneath it", []ent{file("a", "1"), file("a/b", "2")}, "holds a as a file"},
		{"non-ASCII", []ent{file("d/é", "1")}, "ASCII letters"},
		{"reserved", []ent{file("d/CON.txt", "1")}, "reserved name"},
		{"trailing dot", []ent{file("d/a.", "1")}, "ends in a dot"},
		{"backslash", []ent{file(`d\a`, "1")}, "ASCII letters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := one(t, "a.tar.gz", tgz(t, tc.ents...), nil)
			wantRed(t, code, stderr, tc.has)
		})
	}
	t.Run("outside the wrap folder", func(t *testing.T) {
		code, _, stderr := one(t, "app.tar.gz", tgz(t, dir("app/"), file("app/x", "1"), file("other/y", "2")), nil, "--wrapped")
		wantRed(t, code, stderr, "outside the folder app/")
	})
	t.Run("zip outside the wrap folder", func(t *testing.T) {
		code, _, stderr := one(t, "app.zip", zipOf(t, "", "", "app/x", "appx"), nil, "--wrapped")
		wantRed(t, code, stderr, "outside the folder app/")
	})
	t.Run("zip link", func(t *testing.T) {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		h := &zip.FileHeader{Name: "l", Method: zip.Store}
		h.SetMode(fs.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("target")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := one(t, "a.zip", b.Bytes(), nil)
		wantRed(t, code, stderr, "not a regular file or a folder")
	})
	t.Run("zip climbs out", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", zipOf(t, "", "", "../x"), nil)
		wantRed(t, code, stderr, `".."`)
	})
}

func TestTarGzIsReadAsOneMember(t *testing.T) {
	raw := tarBytes(t, file("a", "1"))
	t.Run("second gzip member", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", append(gz(t, raw), gz(t, tarBytes(t, file("hidden", "2")))...), nil)
		wantRed(t, code, stderr, "follow the gzip member")
	})
	t.Run("bytes after the gzip member", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", append(gz(t, raw), "junk"...), nil)
		wantRed(t, code, stderr, "follow the gzip member")
	})
	t.Run("not zero after tar's end", func(t *testing.T) {
		tail := make([]byte, 512)
		copy(tail, tarBytes(t, file("hidden", "2")))
		code, _, stderr := one(t, "a.tar.gz", gz(t, append(raw, tail...)), nil)
		wantRed(t, code, stderr, "not zero follow the tar's end")
	})
	t.Run("zero after tar's end", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", gz(t, append(raw, make([]byte, 10240)...)), nil)
		if code != exitGreen {
			t.Fatalf("code %d:\n%s", code, stderr)
		}
	})
}

func TestZipIsWalkedRecordByRecord(t *testing.T) {
	t.Run("prepended bytes", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", zipOf(t, "MZ-stub", "", "a"), nil)
		wantRed(t, code, stderr, "first local record is at 7")
	})
	t.Run("comment", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", zipOf(t, "", "note", "a"), nil)
		wantRed(t, code, stderr, "a comment or bytes follow it")
	})
	t.Run("comment length with no comment", func(t *testing.T) {
		data := zipOf(t, "", "", "a")
		binary.LittleEndian.PutUint16(data[len(data)-2:], 4)
		code, _, stderr := one(t, "a.zip", data, nil)
		wantRed(t, code, stderr, "the zip has a comment")
	})
	t.Run("bytes after the end record", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", append(zipOf(t, "", "", "a"), 0), nil)
		wantRed(t, code, stderr, "does not end in its end record")
	})
	t.Run("hidden local record", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", dropCentral(t, zipOf(t, "", "", "a", "hidden")), nil)
		wantRed(t, code, stderr, "bytes lie between the last local record and the central directory")
	})
	t.Run("local name differs", func(t *testing.T) {
		data := zipOf(t, "", "", "a", "b")
		data[localLen] = 'c' // the first local header's name, a, now c; its central record still says a
		code, _, stderr := one(t, "a.zip", data, nil)
		wantRed(t, code, stderr, `does not name "a"`)
	})
	t.Run("data descriptor disagrees", func(t *testing.T) {
		data := zipOf(t, "", "", "a")
		at := descriptorAt(t, data)
		data[at+4] ^= 0xff
		code, _, stderr := one(t, "a.zip", data, nil)
		wantRed(t, code, stderr, "data descriptor")
	})
	t.Run("count in the end record lies", func(t *testing.T) {
		data := zipOf(t, "", "", "a", "b", "c")
		binary.LittleEndian.PutUint16(data[len(data)-endLen+8:], 2)
		binary.LittleEndian.PutUint16(data[len(data)-endLen+10:], 2)
		code, _, stderr := one(t, "a.zip", data, nil)
		wantRed(t, code, stderr, "between the central directory and the end records")
	})
	t.Run("not a zip", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", []byte("plain text, not an archive"), nil)
		wantRed(t, code, stderr, "does not end in its end record")
	})
}

// TestZipExtraFieldsHoldAllowedBlocksOnly: each extra field, local and central, is a run of
// blocks that tiles it, each an NTFS time, an extended time or a Unix owner. A Unicode Path, the second
// name bsdtar and 7-Zip unpack an entry under, is red in either place, as is a Unicode Comment, a block
// of any other id, and a field a block runs past or a short tail is left in.
func TestZipExtraFieldsHoldAllowedBlocksOnly(t *testing.T) {
	// extraZip writes one entry, a, whose local and central extra fields each hold field.
	extraZip := func(t *testing.T, field []byte) []byte {
		t.Helper()
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "a", Method: zip.Store, Extra: field})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, "x"); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	block := func(id uint16, body string) []byte {
		return append(binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(nil, id), uint16(len(body))), body...)
	}
	// setID puts id as the first block's id in the local extra field, the central one, or both.
	setID := func(data []byte, id uint16, local, central bool) []byte {
		if local {
			binary.LittleEndian.PutUint16(data[localLen+1:], id)
		}
		if central {
			cd := int(le32(data, len(data)-endLen+16))
			binary.LittleEndian.PutUint16(data[cd+centralLen+1:], id)
		}
		return data
	}
	for _, id := range []uint16{0x000a, 0x5455, 0x7875} {
		data := extraZip(t, append(block(id, "abcde"), block(0x5455, "\x01wxyz")...))
		if code, _, stderr := one(t, "a.zip", data, nil); code != exitGreen {
			t.Errorf("extra block 0x%04x: code %d:\n%s", id, code, stderr)
		}
	}
	for _, tc := range []struct {
		name           string
		id             uint16
		local, central bool
		place, has     string
	}{
		{"Unicode Path, local", 0x7075, true, false, "the local header", "Unicode Path"},
		{"Unicode Path, central", 0x7075, false, true, "the central record", "Unicode Path"},
		{"Unicode Comment, local", 0x6375, true, false, "the local header", "Unicode Comment"},
		{"Unicode Comment, central", 0x6375, false, true, "the central record", "Unicode Comment"},
		{"another id, local", 0x9901, true, false, "the local header", "extra block 0x9901"},
		{"another id, central", 0x9901, false, true, "the central record", "extra block 0x9901"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := setID(extraZip(t, block(0x5455, "\x01wxyz")), tc.id, tc.local, tc.central)
			code, _, stderr := one(t, "a.zip", data, nil)
			wantRed(t, code, stderr, tc.place+` of "a": `)
			wantRed(t, code, stderr, tc.has)
		})
	}
	t.Run("a block runs past the field", func(t *testing.T) {
		field := block(0x5455, "\x01wxyz")
		field[2] = 9
		code, _, stderr := one(t, "a.zip", extraZip(t, field), nil)
		wantRed(t, code, stderr, "runs past the extra field")
	})
	t.Run("a tail that is no block", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", extraZip(t, append(block(0x5455, "\x01wxyz"), 0x55, 0x54)), nil)
		wantRed(t, code, stderr, "bytes that are no block")
	})
}

// descriptorAt is where the first entry's data descriptor starts, from its central record's size.
func descriptorAt(t *testing.T, data []byte) int {
	t.Helper()
	cd := int(le32(data, len(data)-endLen+16))
	if le16(data, cd+8)&flagDescriptor == 0 {
		t.Fatal("the writer wrote no data descriptor")
	}
	return localLen + int(le16(data, 26)) + int(le16(data, 28)) + int(le32(data, cd+20))
}

// dropCentral removes the last central record from a zip, so its local record is named by none.
func dropCentral(t *testing.T, data []byte) []byte {
	t.Helper()
	end := len(data) - endLen
	cd := int(le32(data, end+16))
	count := int(le16(data, end+8))
	p := cd
	for range count - 1 {
		p += centralLen + int(le16(data, p+28)) + int(le16(data, p+30)) + int(le16(data, p+32))
	}
	out := append([]byte{}, data[:p]...)
	eocd := append([]byte{}, data[end:]...)
	binary.LittleEndian.PutUint16(eocd[8:], uint16(count-1))
	binary.LittleEndian.PutUint16(eocd[10:], uint16(count-1))
	binary.LittleEndian.PutUint32(eocd[12:], uint32(p-cd))
	return append(out, eocd...)
}

func TestCaps(t *testing.T) {
	small := func(j *job) { j.lim = limits{file: 1 << 20, entry: 1000, total: 1500, entries: 3} }
	t.Run("entry over the cap", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", tgz(t, file("a", strings.Repeat("x", 1001))), small)
		wantRed(t, code, stderr, "the entry a is more than 1000 bytes as read")
	})
	t.Run("entry at the cap", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", tgz(t, file("a", strings.Repeat("x", 1000))), small)
		if code != exitGreen {
			t.Fatalf("code %d:\n%s", code, stderr)
		}
	})
	t.Run("zip entry whose header claims less", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", lyingZip(t, 10, 5000), small)
		wantRed(t, code, stderr, "the entry a")
	})
	t.Run("archive over the sum cap", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", tgz(t, file("a", strings.Repeat("x", 800)), file("b", strings.Repeat("x", 800))), small)
		wantRed(t, code, stderr, "more than 1500 bytes as read")
	})
	t.Run("zip over the sum cap", func(t *testing.T) {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, name := range []string{"a", "b"} {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(make([]byte, 800)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := one(t, "a.zip", b.Bytes(), small)
		wantRed(t, code, stderr, "more than 1500 bytes as read")
	})
	t.Run("zeros after tar's end count", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", gz(t, append(tarBytes(t, file("a", "1")), make([]byte, 4096)...)), small)
		wantRed(t, code, stderr, "more than 1500 bytes as read")
	})
	t.Run("entries over the count", func(t *testing.T) {
		code, _, stderr := one(t, "a.tar.gz", tgz(t, dir("a/"), dir("b/"), dir("c/"), dir("d/")), small)
		wantRed(t, code, stderr, "more than 3 entries")
	})
	t.Run("entries at the count", func(t *testing.T) {
		code, _, stderr := one(t, "a.zip", zipOf(t, "", "", "a/", "b/", "c/"), small)
		if code != exitGreen {
			t.Fatalf("code %d:\n%s", code, stderr)
		}
	})
	t.Run("artifact over the file cap", func(t *testing.T) {
		code, _, stderr := one(t, "a.bin", make([]byte, 1<<20+1), small)
		wantRed(t, code, stderr, "more than 1048576 bytes")
	})
	t.Run("zip of 100001 empty entries", func(t *testing.T) {
		if testing.Short() {
			t.Skip("writes a zip of 100001 entries")
		}
		names := make([]string, 100_001)
		for i := range names {
			names[i] = fmt.Sprintf("d%d/", i)
		}
		code, _, stderr := one(t, "a.zip", zipOf(t, "", "", names...), nil)
		wantRed(t, code, stderr, "more than 100000 entries")
	})
}

// lyingZip is a zip of one entry a, deflated from n zeros, whose headers say it is claim bytes.
func lyingZip(t *testing.T, claim, n int) []byte {
	t.Helper()
	var packed bytes.Buffer
	fw, err := flate.NewWriter(&packed, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(make([]byte, n)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name: "a", Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(make([]byte, claim)),
		CompressedSize64: uint64(packed.Len()), UncompressedSize64: uint64(claim),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(packed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
