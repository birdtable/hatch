package leak

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"
)

// tarred is a tar of one empty file, in format, with the user and group names given.
func tarred(t *testing.T, format tar.Format, user, group string) string {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: "a", Mode: 0o600, Uname: user, Gname: group, Format: format}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// In a binary file a short name counts where it fills a field and after a marker in its run of text, however short
// that run is, and counts nowhere else without a long run. One push holds every row.
//
// What it costs when this fails: a name in an archive's header or a picture's text goes out, or a new binary file is
// refused for bytes that came by chance.
func TestAShortNameOfABinaryIsCountedByItsFieldAndItsMarker(t *testing.T) {
	t.Parallel()
	// A file with no newline is cut at pieceSize, here after one NUL of the field's two: the piece that follows
	// reads the whole of what stands after the name, which makes no field.
	cut := "\x00" + strings.Repeat("\x01", pieceSize-7) + "\x00\x00" + short + "\x00" + strings.Repeat("\x01", 200)
	counted := map[string]string{
		"ustar-user":  tarred(t, tar.FormatUSTAR, short, ""),
		"ustar-group": tarred(t, tar.FormatUSTAR, "", short),
		"gnu-user":    tarred(t, tar.FormatGNU, short, ""),
		"gnu-group":   tarred(t, tar.FormatGNU, "", short),
		"pax-user":    tarred(t, tar.FormatPAX, short, ""),
		"pax-group":   tarred(t, tar.FormatPAX, "", short),
		"text-chunk":  "\x00\x01tEXtBy\x00" + short + "\x01",
		"field":       "\x01\x00\x00" + short + "\x00\x00\x01",
		"file-start":  short + "\x00\x00\x01",
		"file-end":    "\x01\x00\x00" + short,
		"first-nul":   "\x00" + short + "\x00\x00\x01",
		"last-nul":    "\x01\x00\x00" + short + "\x00",
		"cut":         cut,
	}
	passed := map[string]string{
		"two-bytes":     "\x00\x01" + short + "\xff\x02",
		"one-nul-left":  "\x01\x00" + short + "\x00\x00\x01",
		"one-nul-right": "\x01\x00\x00" + short + "\x00\x01",
		"marker-after":  "\x00\x01" + short + "\x00tEXt\x01",
		"marker-apart":  "\x00\x01ustar\x00\x00" + short + "\x01",
	}
	files := map[string]string{}
	for row, content := range counted {
		files["art/"+row+".bin"] = content
	}
	for row, content := range passed {
		files["art/"+row+".bin"] = content
	}
	dir, refs := exemptRepo(t, nil, files)
	head, _, _ := strings.Cut(refs, ":")
	code, out, errb := stepped(t, dir, []string{"names"}, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, short))
	all := out + errb
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	for row := range counted {
		if !strings.Contains(errb, "commit "+head+", art/"+row+".bin, piece 1 of ") {
			t.Errorf("%s: not counted", row)
		}
	}
	for row := range passed {
		path := "commit " + head + ", art/" + row + ".bin"
		if strings.Contains(errb, path+", piece") || !strings.Contains(all, path+": 1") {
			t.Errorf("%s: want it said as not counted, and no hit", row)
		}
	}
	if t.Failed() {
		t.Logf("out %s\nerr %s", out, errb)
	}
}
