package leak

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"

	"github.com/birdtable/hatch/internal/gitrun"
)

// The bound on the read of a pushed entry's blob.
const (
	// pieceSize is the most bytes one piece holds: 1 MiB, under go-gitrun's 4 MiB read cap (gitrun.MaxListing), so
	// no piece meets the cap a whole blob read meets.
	pieceSize = 1 << 20
	// pieceOverlap is how many bytes a piece repeats of the end of the one before it, when that one held no newline
	// and was cut at pieceSize: 4 KiB. A piece that holds a newline ends at it, and repeats nothing. A run whose
	// longest pattern or name is not at least one byte shorter than this is exit 2, so the overlap is always at
	// least the longest pattern or name, plus one byte.
	pieceOverlap = 4 << 10
	// blobCap is the most bytes one pushed entry's blob may hold: 16 MiB, go-gitrun's BlobTo limit for each read.
	// The entries are read one at a time, never in parallel, and BlobTo holds up to about twice its limit with a
	// reader slower than git, so a read holds about 32 MiB at most. A blob past the cap is exit 2: it is never read,
	// so it never exempts its file.
	blobCap = 16 << 20
)

// pieceHit is the hits of one class in one piece of a blob: what a refusal prints, never the text.
type pieceHit struct {
	piece, count int
	what         string
}

// exemptRead reads, before any other step, the pushed head's exemptFile and refuses a push whose list is no regular
// file or does not parse: once it lands it is the base ref's list, and one that cannot be read would stop every push
// after it. What it lists counts only from the base ref: an entry the push adds or changes exempts nothing in that
// push, so the file it names is read as usual, and the entry and its file land in the push after.
func (r *runner) exemptRead(_ []span, head, _ string) (int, string) {
	if _, err := r.exemptions(); err != nil {
		return exitError, err.Error()
	}
	meta, err := r.entry(head, exemptFile)
	if err != nil {
		return exitError, exemptFile + ": " + err.Error()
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
	if _, err := parseExemptions(text, idLen); err != nil {
		return exitRefused, fmt.Sprintf("the pushed %s is refused, as it would be as the base ref's, and every push after it: %v", exemptFile, err)
	}
	return exitOK, fmt.Sprintf(", the pushed %s is well formed, and counts from the base ref alone", exemptFile)
}

// overlapHolds is an error when a pattern of either list, or a name, is not at least one byte shorter than
// pieceOverlap: a hit that straddles two pieces could then be whole in neither.
func overlapHolds(lists ...[]class) error {
	for _, cs := range lists {
		for _, c := range cs {
			if len(c.src)+1 > pieceOverlap {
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

// readBlob streams the blob e names through go-gitrun's BlobTo, under binaryCap, and reads it in pieces against
// each list, hashing the bytes as git does a blob. A blob past the cap, or a read that
// fails, is an error; place names the entry in a failed read's, sized in the cap's. A read of all the blob's bytes
// that hash to another id is no error here, though BlobTo gives one: the caller refuses it by the id returned.
func (r *runner) readBlob(ctx context.Context, e exemption, idLen int, ms []*matcher, place, sized string) (blobRead, error) {
	size, err := r.git.Size(ctx, r.top, e.blob)
	if err != nil {
		return blobRead{}, fmt.Errorf("%s: the size of its blob cannot be read: %v", place, gitrun.Bare(err))
	}
	if size > binaryCap {
		return blobRead{}, ownWords(fmt.Sprintf("%s: its blob is %d bytes, past the %d MiB a read of it may take, so it was not read", sized, size, binaryCap>>20))
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.git.R.BlobTo(ctx, r.top, e.blob, pw, binaryCap)
		_ = pw.CloseWithError(nil)
		done <- err
	}()
	rd, err := readPieces(ctx, pr, size, idLen, ms)
	if err != nil {
		_ = pr.CloseWithError(err)
		if berr := <-done; berr != nil {
			return blobRead{}, fmt.Errorf("%s: its blob cannot be read whole: %w", place, gitrun.Bare(berr))
		}
		return blobRead{}, fmt.Errorf("%s: %v", place, err)
	}
	// The rest of the stream is read to its end, so BlobTo finishes and says whether the read was whole.
	_, cerr := io.Copy(io.Discard, pr)
	// rd holds all the bytes of the blob's size, so another id is BlobTo's own refusal too.
	if berr := <-done; (berr != nil && rd.id == e.blob) || cerr != nil {
		if berr == nil {
			berr = cerr
		}
		return blobRead{}, fmt.Errorf("%s: its blob cannot be read whole: %v", place, gitrun.Bare(berr))
	}
	return rd, nil
}

// readPieces reads size bytes of src in pieces of at most pieceSize, and scans each piece against each list. A piece
// ends at its last newline, and the next starts at the line that newline ends, so every line is read whole in one
// piece and no piece makes a false line start or end. Only a piece that holds no newline (a line of pieceSize or
// more) is cut at pieceSize, and the next then starts with the last pieceOverlap bytes of it: there a match longer
// than the overlap can escape, and the cut can make a false line start or end, which only adds hits. The id is
// git's blob id of the bytes read: sha1 or sha256 of "blob <size>\0" and the content, as idLen says.
func readPieces(ctx context.Context, src io.Reader, size int64, idLen int, ms []*matcher) (blobRead, error) {
	var h hash.Hash = sha1.New()
	if idLen == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", size)
	var rd blobRead
	var buf []byte
	unread := 0 // how many bytes at the end of buf no piece has scanned yet
	var total int64
	for {
		fresh := make([]byte, pieceSize-len(buf))
		n, err := io.ReadFull(src, fresh)
		fresh = fresh[:n]
		total += int64(n)
		h.Write(fresh)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return blobRead{}, fmt.Errorf("its blob cannot be read: %v", err)
		}
		last := err != nil
		unread += n
		if unread == 0 && rd.pieces > 0 {
			break
		}
		buf = append(buf, fresh...)
		piece, carry, carryUnread := buf, []byte(nil), 0
		if !last {
			if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
				piece, carry, carryUnread = buf[:i+1], buf[i+1:], len(buf)-i-1
			} else {
				carry = buf[len(buf)-pieceOverlap:]
			}
		}
		rd.pieces++
		at := pieceAt{before: rd.pieces > 1, after: total < size || carryUnread > 0, seen: len(buf) - unread}
		scanned, serr := scanPieceAt(ctx, ms, string(piece), at)
		if serr != nil {
			return blobRead{}, serr
		}
		for _, hs := range scanned {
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
		buf, unread = slices.Clone(carry), carryUnread
	}
	if total != size {
		return blobRead{}, fmt.Errorf("its blob ended after %d of its %d bytes", total, size)
	}
	rd.id = hex.EncodeToString(h.Sum(nil))
	return rd, nil
}
