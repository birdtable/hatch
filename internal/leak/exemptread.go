package leak

import (
	"archive/tar"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// The bound on the read of a pushed entry's blob.
const (
	// pieceSize is the most bytes one piece holds: 1 MiB, under go-gitrun's 4 MiB read cap (gitrun.MaxListing), so
	// no piece meets the cap a whole blob read meets.
	pieceSize = 1 << 20
	// pieceOverlap is how many bytes each piece repeats of the end of the one before it: 4 KiB. A run whose longest
	// pattern or name is not at least one byte shorter than this is exit 2, so the overlap is always at least the
	// longest pattern or name, plus one byte.
	pieceOverlap = 4 << 10
	// archiveCap is the most bytes the tar of the pushed head's tree may take: go-gitrun's most for Archive.
	archiveCap = 64 << 20
)

// pieceHit is the hits of one class in one piece of a blob: what a refusal prints, never the text.
type pieceHit struct {
	piece, count int
	what         string
}

// exemptRead reads, before any other step, the blob of each entry of the pushed head's exemptFile that the base ref's
// list does not hold as it is (a new path, or a path at another blob id), against patterns.json and the names list.
// An entry whose blob reads clean, and whose blob id is the id its pushed file has, exempts that file in this push;
// an entry already on the base ref is not read again. Anything else refuses the push, so the entry and its file land
// only through a push whose hook read the file.
func (r *runner) exemptRead(_ []span, head, list string) (int, string) {
	base, err := r.exemptions()
	if err != nil {
		return exitError, err.Error()
	}
	meta, err := r.entry(head, exemptFile)
	if err != nil {
		return exitError, err.Error()
	}
	if meta == "" {
		return exitOK, ""
	}
	mode, kind, id, ok := splitEntry(meta)
	if !ok || kind != "blob" || (mode != "100644" && mode != "100755") {
		return exitRefused, "the pushed " + exemptFile + " is no regular file, and as the base ref's it would stop every push after it"
	}
	idLen, err := r.idLength()
	if err != nil {
		return exitError, err.Error()
	}
	text, err := r.git.Blob(r.ctx, r.top, id)
	if err != nil {
		return exitError, fmt.Sprintf("the pushed %s cannot be read: %v", exemptFile, gitrun.Bare(err))
	}
	pushedList, err := parseExemptions(text, idLen)
	if err != nil {
		return exitRefused, fmt.Sprintf("the pushed %s is refused, as it would be as the base ref's, and every push after it: %v", exemptFile, err)
	}
	var pushed []exemption
	for _, e := range pushedList {
		if !slices.Contains(base, e) {
			pushed = append(pushed, e)
		}
	}
	if len(pushed) == 0 {
		return exitOK, ", no entry of " + exemptFile + " is added or changed"
	}
	patterns, err := loadClasses(patternsJSON)
	if err != nil {
		return exitError, err.Error()
	}
	names, err := loadNames(list, r.top)
	if err != nil {
		return exitError, err.Error()
	}
	if err := overlapHolds(patterns, names); err != nil {
		return exitError, err.Error()
	}
	// Each entry's place: its path, or its number in the pushed list when the path is itself a hit, which would
	// print what the step refuses to print.
	places := map[exemption]string{}
	for _, e := range pushed {
		n := slices.Index(pushedList, e) + 1
		places[e] = e.path
		for _, cs := range [][]class{patterns, names} {
			hs, err := scan(cs, e.path)
			if err != nil {
				return exitError, err.Error()
			}
			if len(hs) > 0 {
				places[e] = fmt.Sprintf("entry %d of the pushed %s", n, exemptFile)
			}
		}
	}
	var found []string
	for _, e := range pushed {
		meta, err := r.entry(head, e.path)
		if err != nil {
			return exitError, err.Error()
		}
		mode, kind, got, ok := splitEntry(meta)
		if !ok || kind != "blob" || (mode != "100644" && mode != "100755") || got != e.blob {
			found = append(found, places[e]+": the pushed file is not a regular file at the blob id its entry names")
		}
	}
	if len(found) > 0 {
		return exitRefused, fmt.Sprintf("%d entries name no pushed file at their blob id, so they exempt nothing:\n  %s", len(found), strings.Join(found, "\n  "))
	}
	reads, err := r.readBlobs(head, pushed, idLen, [][]class{patterns, names})
	if err != nil {
		return exitError, err.Error()
	}
	var notes []string
	bad := 0
	for _, e := range pushed {
		rd, ok := reads[e.path]
		if !ok || rd.id != e.blob || len(rd.hits) > 0 {
			bad++
		}
		switch {
		case !ok:
			found = append(found, places[e]+": not in the pushed tree's archive (an export-ignore attribute), so it was not read")
		case rd.id != e.blob:
			found = append(found, places[e]+": read as another blob than its entry names (an attribute of the pushed tree changed it on the way out)")
		case len(rd.hits) > 0:
			for _, h := range rd.hits {
				found = append(found, fmt.Sprintf("%s, piece %d of %d: %d hits of %s", places[e], h.piece, rd.pieces, h.count, h.what))
			}
		default:
			r.exempt.pushed = append(r.exempt.pushed, e)
			notes = append(notes, fmt.Sprintf("%s at blob %s read in %d pieces", places[e], e.blob, rd.pieces))
		}
	}
	if len(found) > 0 {
		r.exempt.pushed = nil
		return exitRefused, fmt.Sprintf("%d entries not read clean, none of their text printed, so they exempt nothing:\n  %s", bad, strings.Join(found, "\n  "))
	}
	return exitOK, ", " + strings.Join(notes, ", ")
}

// overlapHolds is an error when a pattern of either list, or a name, is not at least one byte shorter than
// pieceOverlap: a hit that straddles two pieces could then be whole in neither.
func overlapHolds(lists ...[]class) error {
	for _, cs := range lists {
		for _, c := range cs {
			if len(c.re.String())+1 > pieceOverlap {
				return fmt.Errorf("a pattern or name is longer than the %d-byte overlap of a piece allows, so a pushed %s entry cannot be read", pieceOverlap, exemptFile)
			}
		}
	}
	return nil
}

// blobRead is what the read of one file found: the blob id of the bytes read, how many pieces, and the hits.
type blobRead struct {
	id     string
	pieces int
	hits   []pieceHit
}

// readBlobs streams the tar of head's tree (go-gitrun's Archive, under archiveCap) and reads each file at an entry's
// path in pieces against each list, hashing the bytes as git does a blob. A file the archive holds at no listed path
// is skipped unread. A tree whose tar is past the cap, or a tar that cannot be read, is an error.
func (r *runner) readBlobs(head string, entries []exemption, idLen int, lists [][]class) (map[string]blobRead, error) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.git.R.Archive(r.ctx, r.top, head, pw, archiveCap)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	out, err := readTar(pr, entries, idLen, lists)
	if err != nil {
		_ = pr.CloseWithError(err)
		<-done
		return nil, err
	}
	// The rest of the tar is read to its end, so Archive finishes and says whether it was whole.
	_, cerr := io.Copy(io.Discard, pr)
	if aerr := <-done; aerr != nil || cerr != nil {
		if aerr == nil {
			aerr = cerr
		}
		return nil, fmt.Errorf("the pushed tree cannot be read whole within %d MiB, so a pushed %s entry was not read: %v", archiveCap>>20, exemptFile, gitrun.Bare(aerr))
	}
	return out, nil
}

// readTar reads the tar in src, keeping only the regular files at an entry's path.
func readTar(src io.Reader, entries []exemption, idLen int, lists [][]class) (map[string]blobRead, error) {
	out := map[string]blobRead{}
	tr := tar.NewReader(src)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the pushed tree's archive cannot be read: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg || !slices.ContainsFunc(entries, func(e exemption) bool { return e.path == hdr.Name }) {
			continue
		}
		if _, dup := out[hdr.Name]; dup {
			return nil, fmt.Errorf("the pushed tree's archive holds a listed path twice")
		}
		rd, err := readPieces(tr, hdr.Size, idLen, lists)
		if err != nil {
			return nil, err
		}
		out[hdr.Name] = rd
	}
}

// readPieces reads size bytes of src in pieces of pieceSize, each after the first starting with the last
// pieceOverlap bytes of the one before, and scans each piece against each list. The id is git's blob id of the
// bytes read: sha1 or sha256 of "blob <size>\0" and the content, as idLen says.
func readPieces(src io.Reader, size int64, idLen int, lists [][]class) (blobRead, error) {
	var h hash.Hash = sha1.New()
	if idLen == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", size)
	var rd blobRead
	var carry []byte
	var total int64
	for {
		fresh := make([]byte, pieceSize-len(carry))
		n, err := io.ReadFull(src, fresh)
		fresh = fresh[:n]
		total += int64(n)
		h.Write(fresh)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return blobRead{}, fmt.Errorf("a pushed %s entry's file cannot be read: %v", exemptFile, err)
		}
		last := err != nil
		if n == 0 && rd.pieces > 0 {
			break
		}
		piece := append(carry, fresh...)
		rd.pieces++
		for _, cs := range lists {
			hs, serr := scan(cs, string(piece))
			if serr != nil {
				return blobRead{}, serr
			}
			counts := map[string]int{}
			var order []string
			for _, x := range hs {
				if counts[x.cls.what] == 0 {
					order = append(order, x.cls.what)
				}
				counts[x.cls.what]++
			}
			for _, w := range order {
				rd.hits = append(rd.hits, pieceHit{rd.pieces, counts[w], w})
			}
		}
		if last {
			break
		}
		carry = slices.Clone(piece[len(piece)-pieceOverlap:])
	}
	if total != size {
		return blobRead{}, fmt.Errorf("a pushed %s entry's file ended after %d of its %d bytes", exemptFile, total, size)
	}
	rd.id = hex.EncodeToString(h.Sum(nil))
	return rd, nil
}
