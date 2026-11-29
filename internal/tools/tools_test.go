package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/birdtable/go-files/filestest"
	"github.com/birdtable/go-proc/proc"
)

// entry is one entry of an archive a test builds: a regular file, or a link when link is set.
type entry struct {
	name, body, link string
}

func tarGz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			h = &tar.Header{Name: e.name, Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: e.link}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.link == "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipOf(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		body := e.body
		if e.link != "" {
			h.SetMode(fs.ModeSymlink | 0o777)
			body = e.link
		} else {
			h.SetMode(0o755)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// server serves each path's bytes over TLS and counts the requests; a path not in files is 404.
type server struct {
	*httptest.Server
	hits atomic.Int64
}

func serve(t *testing.T, files map[string][]byte) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if r.URL.Path == "/redirect-to-http.tar.gz" {
			// The userinfo and the signed query are the server's alone, so only the redirect's url can print them.
			http.Redirect(w, r, "http://user:hunter2@"+r.Host+"/z.tar.gz"+signedQuery, http.StatusFound)
			return
		}
		if status, ok := badStatuses[r.URL.Path]; ok {
			// A reason phrase of the server's own, written raw, as ResponseWriter writes only the standard one.
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = buf.WriteString("HTTP/1.1 " + status + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			_ = buf.Flush()
			return
		}
		if loc, ok := badLocations[r.URL.Path]; ok {
			// Set straight on the header, as http.Redirect would clean it.
			w.Header()["Location"] = []string{loc}
			w.WriteHeader(http.StatusFound)
			return
		}
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

// client is the test server's client, which trusts its certificate, with hatch's redirect rule.
func (s *server) client() *http.Client {
	c := s.Client()
	c.CheckRedirect = httpsRedirect
	return c
}

// pinRow is one tool's row as a pins file holds it, for testPlatform.
type pinRow struct {
	id, from, url, archive, member, sha string
	extra                               string // more lines in the platform entry
}

func pinsYAML(rows ...pinRow) string {
	var b strings.Builder
	b.WriteString("tools:\n")
	for _, r := range rows {
		from := r.from
		if from == "" {
			from = "release"
		}
		b.WriteString("  - id: " + r.id + "\n    why: a row key hatch does not read\n    from: " + from + "\n    platforms:\n")
		b.WriteString("      " + testPlatform + ":\n")
		b.WriteString("        url: " + r.url + "\n        archive: " + r.archive + "\n        member: " + r.member + "\n        sha256: " + r.sha + "\n")
		b.WriteString(r.extra)
	}
	b.WriteString("expected:\n  a key hatch does not read: 1\n")
	return b.String()
}

// setup is a repository folder holding the pins file text, and the job that reads it.
func setup(t *testing.T, s *server, check bool, pins string, ids ...string) job {
	t.Helper()
	dir := filestest.Private(t)
	filestest.WriteFile(t, filepath.Join(dir, "tools.yaml"), []byte(pins))
	goos, _, _ := strings.Cut(testPlatform, "/")
	j := job{check: check, pins: filepath.Join(dir, "tools.yaml"), bin: filepath.Join(dir, ".tools", "bin"), goos: goos, platform: testPlatform, ids: ids}
	if s != nil {
		j.client = s.client()
	}
	return j
}

func runJob(t *testing.T, j job) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), j, &out, &errOut)
	return code, out.String(), errOut.String()
}

const program = "#!/bin/sh\necho the pinned program\n"

func programName() string {
	goos, _, _ := strings.Cut(testPlatform, "/")
	return proc.FileName(goos, "zizmor")
}

// A right pin is fetched, placed whole and executable under the system's name, and then checked green
// with no request made; a second fetch makes no request either. Both archive forms.
func TestARightPinIsFetchedThenCheckedGreen(t *testing.T) {
	for _, kind := range []string{"tar.gz", "zip"} {
		t.Run(kind, func(t *testing.T) {
			archive := tarGz(t, entry{name: "dist/README", body: "not this"}, entry{name: "dist/zizmor", body: program})
			if kind == "zip" {
				archive = zipOf(t, entry{name: "dist/README", body: "not this"}, entry{name: "dist/zizmor", body: program})
			}
			s := serve(t, map[string][]byte{"/z." + kind: archive})
			pins := pinsYAML(pinRow{id: "zizmor", url: s.URL + "/z." + kind, archive: sum(archive), member: "dist/zizmor", sha: sum([]byte(program))})

			j := setup(t, s, false, pins, "zizmor")
			if code, out, errOut := runJob(t, j); code != exitGreen || !strings.Contains(out, "placed "+programName()) {
				t.Fatalf("fetch: code %d, stdout %q, stderr %q", code, out, errOut)
			}
			got, err := os.ReadFile(filepath.Join(j.bin, programName()))
			if err != nil || string(got) != program {
				t.Fatalf("placed %q, %v", got, err)
			}
			hits := s.hits.Load()

			j.check = true
			if code, out, errOut := runJob(t, j); code != exitGreen || !strings.Contains(out, "is the pinned program") {
				t.Fatalf("check: code %d, stdout %q, stderr %q", code, out, errOut)
			}
			j.check = false
			if code, _, errOut := runJob(t, j); code != exitGreen {
				t.Fatalf("second fetch: code %d, stderr %q", code, errOut)
			}
			if s.hits.Load() != hits {
				t.Fatalf("a check or a fetch of a program in place made %d requests", s.hits.Load()-hits)
			}
		})
	}
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// rightRow is the row that pins program, the entry member of the archive at url.
func rightRow(member string) func(string, []byte) pinRow {
	return func(url string, archive []byte) pinRow {
		return pinRow{id: "zizmor", url: url, archive: sum(archive), member: member, sha: sum([]byte(program))}
	}
}

// Each pin or archive that must be refused: fetch is red and places nothing, and check is red.
func TestEachWrongPinIsRedAndPlacesNothing(t *testing.T) {
	right := func(t *testing.T) []byte { return tarGz(t, entry{name: "zizmor", body: program}) }
	cases := []struct {
		name    string
		archive func(t *testing.T) []byte
		row     func(url string, archive []byte) pinRow
		want    string
	}{
		{"a wrong archive sha256", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.archive = strings.Repeat("0", 64)
			return r
		}, "the archive has sha256"},
		{"a wrong program sha256", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.sha = strings.Repeat("0", 64)
			return r
		}, "zizmor has sha256"},
		{"an entry named ../ in the pin", func(t *testing.T) []byte { return tarGz(t, entry{name: "../zizmor", body: program}) },
			rightRow("../zizmor"), "not a clean relative path"},
		{"an entry named ../ in the archive alone", func(t *testing.T) []byte { return tarGz(t, entry{name: "../zizmor", body: program}) },
			rightRow("zizmor"), "no entry named zizmor"},
		{"an entry named ./ is not the exact name", func(t *testing.T) []byte { return tarGz(t, entry{name: "./zizmor", body: program}) },
			rightRow("zizmor"), "no entry named zizmor"},
		{"a tar link of the member's name", func(t *testing.T) []byte { return tarGz(t, entry{name: "zizmor", link: "../../outside"}) },
			rightRow("zizmor"), "not a regular file"},
		{"a zip link of the member's name", func(t *testing.T) []byte { return zipOf(t, entry{name: "zizmor", link: "../../outside"}) },
			rightRow("zizmor"), "not a regular file"},
		{"the member twice", func(t *testing.T) []byte {
			return tarGz(t, entry{name: "zizmor", body: program}, entry{name: "zizmor", body: "another"})
		}, rightRow("zizmor"), "twice"},
		{"a pin with no archive sha256", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.archive = `""`
			return r
		}, "not complete"},
		{"a sha256 in upper case", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.sha = strings.ToUpper(r.sha)
			return r
		}, "not 64 lowercase hex"},
		{"a key the entry does not have", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.extra = "        insecure: true\n"
			return r
		}, "not exactly url, archive, member and sha256"},
		{"a row not from release", right, func(url string, a []byte) pinRow {
			r := rightRow("zizmor")(url, a)
			r.from = "go"
			return r
		}, "does not say from: release"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			archive := c.archive(t)
			path := "/z.tar.gz"
			if bytes.HasPrefix(archive, []byte("PK")) {
				path = "/z.zip"
			}
			s := serve(t, map[string][]byte{path: archive})
			j := setup(t, s, false, pinsYAML(c.row(s.URL+path, archive)), "zizmor")
			code, out, errOut := runJob(t, j)
			if code != exitRed || !strings.Contains(errOut, c.want) {
				t.Fatalf("fetch: code %d, want %d and %q; stdout %q, stderr %q", code, exitRed, c.want, out, errOut)
			}
			assertNothingPlaced(t, j)
			j.check = true
			if code, _, errOut := runJob(t, j); code != exitRed {
				t.Fatalf("check: code %d, stderr %q", code, errOut)
			}
		})
	}
}

// assertNothingPlaced fails the test when the bin folder, or the folder above the repository, holds a file.
func assertNothingPlaced(t *testing.T, j job) {
	t.Helper()
	entries, err := os.ReadDir(j.bin)
	if err == nil && len(entries) > 0 {
		t.Fatalf("a refused fetch placed %v in %s", entries, j.bin)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(j.bin), "..", "..", "zizmor")); err == nil {
		t.Fatal("a refused fetch wrote outside the bin folder")
	}
}

// A tool with no row, or no entry for the system, is red for fetch and for check, and nothing is requested.
func TestAnUnpinnedToolIsRed(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	other := "plan9/386"
	for _, c := range []struct {
		name, pins, id, want string
	}{
		{"no row", pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), "ast-grep", "has no row for ast-grep"},
		{"no entry for the system", strings.Replace(pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), testPlatform, other, 1), "zizmor", "pins no program of zizmor for " + testPlatform},
	} {
		for _, check := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: " fetch", true: " check"}[check], func(t *testing.T) {
				j := setup(t, s, check, c.pins, c.id)
				code, _, errOut := runJob(t, j)
				if code != exitRed || !strings.Contains(errOut, c.want) {
					t.Fatalf("check=%v: code %d, stderr %q, want %q", check, code, errOut, c.want)
				}
			})
		}
	}
	if s.hits.Load() != 0 {
		t.Fatalf("an unpinned tool made %d requests", s.hits.Load())
	}
}

// check reads no network: with no program in place it is red, and names fetch.
func TestCheckWithNothingPlacedIsRed(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	j := setup(t, s, true, pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), "zizmor")
	code, _, errOut := runJob(t, j)
	if code != exitRed || !strings.Contains(errOut, "is not in") || !strings.Contains(errOut, "hatch tools fetch") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if s.hits.Load() != 0 {
		t.Fatalf("check made %d requests", s.hits.Load())
	}
}

// A program in place whose sha256 is not the pin's is red for check, and fetch replaces it.
func TestAWrongProgramInPlaceIsRedThenReplaced(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	j := setup(t, s, true, pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), "zizmor")
	if err := os.MkdirAll(j.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	filestest.WriteProgram(t, filepath.Join(j.bin, programName()), []byte("an older program"))
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "has sha256") {
		t.Fatalf("check: code %d, stderr %q", code, errOut)
	}
	j.check = false
	if code, _, errOut := runJob(t, j); code != exitGreen {
		t.Fatalf("fetch: code %d, stderr %q", code, errOut)
	}
	if got, _ := os.ReadFile(filepath.Join(j.bin, programName())); string(got) != program {
		t.Fatalf("fetch left %q", got)
	}
}

// A pin whose url is not https is refused before any request, and a redirect to http is refused.
func TestOnlyHTTPSIsFetched(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	plain := strings.Replace(s.URL, "https://", "http://", 1) + "/z.tar.gz"
	j := setup(t, s, false, pinsYAML(rightRow("zizmor")(plain, archive)), "zizmor")
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "not https") {
		t.Fatalf("http pin: code %d, stderr %q", code, errOut)
	}
	if s.hits.Load() != 0 {
		t.Fatalf("an http pin made %d requests", s.hits.Load())
	}

	j = setup(t, s, false, pinsYAML(rightRow("zizmor")(s.URL+"/redirect-to-http.tar.gz", archive)), "zizmor")
	code, out, errOut := runJob(t, j)
	if code != exitRed || !strings.Contains(errOut, "which is not https") {
		t.Fatalf("redirect to http: code %d, stderr %q", code, errOut)
	}
	if strings.Contains(out+errOut, "hunter2") || strings.Contains(out+errOut, "user:") {
		t.Fatalf("the redirect's userinfo was printed: %q", out+errOut)
	}
	assertNoQuery(t, out+errOut)
	assertNothingPlaced(t, j)
}

// signedQuery is the query a release's redirect to signed storage carries: its tokens are never printed.
const signedQuery = "?X-Amz-Signature=secret&token=secret#secret"

// assertNoQuery fails when printed holds a url's query or fragment, or a token from one.
func assertNoQuery(t *testing.T, printed string) {
	t.Helper()
	if strings.Contains(printed, "secret") || strings.Contains(printed, "?") || strings.Contains(printed, "#") {
		t.Fatalf("a url's query or fragment was printed: %q", printed)
	}
}

// badLocations are the Location headers net/http cannot parse, by the path that sends each: a bad
// scheme, and a control byte. Each carries a token in its query.
var badLocations = map[string]string{
	"/bad-scheme.tar.gz":   "ht!tp://x/?token=secret",
	"/control-byte.tar.gz": "https://x/\x01z.tar.gz?token=secret",
}

// A redirect whose Location cannot be read is refused in one fixed line, with nothing of the
// header: a Location that does not parse is the redirect step's refusal, and one with a control
// byte is a head net/http cannot read.
func TestAnUnreadableLocationIsNeverPrinted(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	want := map[string]string{
		"/bad-scheme.tar.gz":   ": a redirect was refused: its Location could not be read\n",
		"/control-byte.tar.gz": ": the answer was refused: its header could not be read\n",
	}
	for path, loc := range badLocations {
		t.Run(path, func(t *testing.T) {
			j := setup(t, s, false, pinsYAML(rightRow("zizmor")(s.URL+path, archive)), "zizmor")
			code, out, errOut := runJob(t, j)
			if code != exitRed || !strings.HasSuffix(errOut, want[path]) {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			if strings.Contains(out+errOut, "secret") || strings.Contains(out+errOut, loc) || strings.Contains(out+errOut, "Location header") {
				t.Fatalf("the Location header was printed: %q", out+errOut)
			}
			assertNothingPlaced(t, j)
		})
	}
}

// badStatuses are status lines whose reason phrase is the server's own, by the path that sends
// each: terminal escapes and an echoed query, on a known code and on one with no standard words.
var badStatuses = map[string]string{
	"/escaped-reason.tar.gz": "404 \x1b]0;planted\x07\x1b[2J?token=secret",
	"/unknown-code.tar.gz":   "599 \x1b[2J?token=secret",
}

// An answer that is not 200 is printed by its code and the standard words for it, never by the
// server's reason phrase.
func TestAReasonPhraseIsNeverPrinted(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	want := map[string]string{
		"/escaped-reason.tar.gz": ": the answer was 404 Not Found\n",
		"/unknown-code.tar.gz":   ": the answer was 599\n",
	}
	for path := range badStatuses {
		t.Run(path, func(t *testing.T) {
			j := setup(t, s, false, pinsYAML(rightRow("zizmor")(s.URL+path, archive)), "zizmor")
			code, out, errOut := runJob(t, j)
			if code != exitRed || !strings.HasSuffix(errOut, want[path]) {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			if strings.ContainsAny(out+errOut, "\x1b\x07") || strings.Contains(out+errOut, "planted") || strings.Contains(out+errOut, "secret") {
				t.Fatalf("the reason phrase was printed: %q", out+errOut)
			}
			assertNothingPlaced(t, j)
		})
	}
}

// An error on an https url with a query names the url by scheme, host and path alone: a wrong
// archive, a 404 and a url that is no archive.
func TestAURLsQueryIsNeverPrinted(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	wrong := rightRow("zizmor")(s.URL+"/z.tar.gz"+signedQuery, archive)
	wrong.archive = strings.Repeat("0", 64)
	for name, row := range map[string]pinRow{
		"a wrong archive sha256": wrong,
		"a 404":                  rightRow("zizmor")(s.URL+"/missing.tar.gz"+signedQuery, archive),
		"no archive form":        rightRow("zizmor")(s.URL+"/z.bin"+signedQuery, archive),
	} {
		t.Run(name, func(t *testing.T) {
			j := setup(t, s, false, pinsYAML(row), "zizmor")
			code, out, errOut := runJob(t, j)
			if code != exitRed || !strings.Contains(errOut, "https://") {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			assertNoQuery(t, out+errOut)
			assertNothingPlaced(t, j)
		})
	}
}

// A pin whose url carries userinfo is refused, and the userinfo is never printed.
func TestAURLWithUserinfoIsRefusedUnprinted(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	withUser := strings.Replace(s.URL, "https://", "https://token-abc123@", 1) + "/z.tar.gz"
	j := setup(t, s, false, pinsYAML(rightRow("zizmor")(withUser, archive)), "zizmor")
	code, out, errOut := runJob(t, j)
	if code != exitRed || !strings.Contains(errOut, "userinfo") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if strings.Contains(out+errOut, "token-abc123") {
		t.Fatalf("the userinfo was printed: %q", out+errOut)
	}
	if s.hits.Load() != 0 {
		t.Fatalf("a url with userinfo made %d requests", s.hits.Load())
	}
}

// shown removes the whole userinfo, a user alone included, which url.Redacted keeps, and the
// query and fragment.
func TestShownRemovesUserinfo(t *testing.T) {
	for _, raw := range []string{"https://tok@example.com/a.tar.gz", "https://u:p@example.com/a.tar.gz", "https://example.com/a.tar.gz" + signedQuery, "https://example.com/a.tar.gz?"} {
		u := mustParse(t, raw)
		if got := shown(u); got != "https://example.com/a.tar.gz" {
			t.Errorf("shown(%s) = %s", raw, got)
		}
	}
}

// Every tool is tried, and each red one is named: one wrong pin does not hide another's state.
func TestEveryToolIsTriedAndEachRedOneNamed(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	pins := pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive))
	j := setup(t, s, false, pins, "actionlint", "zizmor", "ast-grep")
	code, out, errOut := runJob(t, j)
	if code != exitRed || !strings.Contains(errOut, "actionlint") || !strings.Contains(errOut, "ast-grep") || !strings.Contains(out, "placed "+programName()) {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// A pins file that is not YAML, has two rows of one id, or is missing, is exit 2: no tool is judged.
func TestAPinsFileThatCannotBeReadIsExit2(t *testing.T) {
	for _, c := range []struct{ name, pins string }{
		{"not yaml", "tools: [\n"},
		{"two rows of one id", "tools:\n  - id: zizmor\n    from: release\n  - id: zizmor\n    from: release\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			j := setup(t, nil, true, c.pins, "zizmor")
			if code, _, errOut := runJob(t, j); code != exitUsage || !strings.Contains(errOut, "no tool is judged") {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		j := setup(t, nil, true, "", "zizmor")
		j.pins += ".gone"
		if code, _, _ := runJob(t, j); code != exitUsage {
			t.Fatalf("code %d", code)
		}
	})
}

// The command line: a mode, --platform as goos/goarch and at least one plain id are required.
func TestUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"install", "--platform", "linux/amd64", "zizmor"},
		{"check", "zizmor"},
		{"check", "--platform", "linux", "zizmor"},
		{"check", "--platform", "linux/amd64"},
		{"check", "--platform", "linux/amd64", "../zizmor"},
		{"check", "--platform", "linux/amd64", "bin/zizmor"},
		{"check", "--platform", "linux/amd64", ".hidden"},
	} {
		var errOut bytes.Buffer
		if _, code := parse(args, &errOut); code != exitUsage {
			t.Errorf("parse(%q) = %d, want %d", args, code, exitUsage)
		}
	}
	j, code := parse([]string{"check", "zizmor", "-C", "repo", "--platform", "windows/arm64", "actionlint"}, &bytes.Buffer{})
	if code != exitGreen || !j.check || j.goos != "windows" || len(j.ids) != 2 || j.bin != filepath.Join("repo", ".tools", "bin") {
		t.Fatalf("parse = %+v, %d", j, code)
	}
}
