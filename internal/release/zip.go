package release

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// The signatures and fixed sizes of a zip's records (APPNOTE 4.3).
const (
	sigLocal      = 0x04034b50
	sigCentral    = 0x02014b50
	sigDescriptor = 0x08074b50
	sigEnd        = 0x06054b50
	sigEnd64      = 0x06064b50
	sigLocator64  = 0x07064b50

	localLen     = 30
	centralLen   = 46
	endLen       = 22
	end64Len     = 56
	locator64Len = 20
	descLen      = 16 // signed, with 32-bit sizes, as Go's writer emits for an entry under 4 GiB

	flagEncrypted  = 1 << 0
	flagDescriptor = 1 << 3
)

// The extra blocks a zip entry may hold: the ones Go's writer and the usual zip tools emit, each
// only a file's times or owner (APPNOTE 4.5, and Info-ZIP's extra.fld). Any other id is red, and
// the Info-ZIP Unicode Path and Unicode Comment by name: archive/zip never reads a Unicode Path,
// while libarchive and 7-Zip unpack the entry under the name it holds, so the name held to the
// entry rules would not be the one written.
const (
	extraNTFS           = 0x000a
	extraTime           = 0x5455
	extraUnix           = 0x7875
	extraUnicodePath    = 0x7075
	extraUnicodeComment = 0x6375
)

// central is what one central-directory record says of its entry.
type central struct {
	name         []byte
	flags        uint16
	method       uint16
	crc          uint32
	csize, usize uint32
	offset       uint32
}

// checkZip holds a .zip to the entry rules as any unpacker reads it. Go's archive/zip reads the
// central directory only, so the file's layout is walked here first: one end record, at the very
// end, with no comment; the central directory just before it (and before a zip64 end and its
// locator, when the count needs them); each central record's local header at its offset, with
// the same name, flags, method, CRC and sizes; each extra field, local and central, of allowed
// blocks only; and the local records, data and descriptors tiling
// the file from offset 0 to the central directory, with no gap and no overlap. Only then is each
// entry read, through archive/zip, which holds its CRC-32.
func checkZip(data []byte, e *entries) error {
	dir, cdStart, err := zipDirectory(data, e.lim.entries)
	if err != nil {
		return err
	}
	if err := zipTiles(data, dir, cdStart); err != nil {
		return err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if len(zr.File) != len(dir) {
		return fmt.Errorf("archive/zip reads %d entries, and the central directory walked holds %d", len(zr.File), len(dir))
	}
	for i, f := range zr.File {
		if f.Name != string(dir[i].name) {
			return fmt.Errorf("archive/zip reads entry %d as %q, and the central directory as %q", i+1, f.Name, dir[i].name)
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := e.add(f.Name, true); err != nil {
				return err
			}
			if f.UncompressedSize64 != 0 {
				return fmt.Errorf("the folder %s holds bytes", f.Name)
			}
		case mode.IsRegular():
			if err := e.add(f.Name, false); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("the entry %s: %w", f.Name, err)
			}
			err = e.body(f.Name, rc)
			if cerr := rc.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("the entry %q is not a regular file or a folder (mode %v)", f.Name, mode)
		}
	}
	return nil
}

// zipDirectory reads the end record, and the zip64 end record when the count needs one, and walks
// the central directory they name. It answers the records in their order and where they start.
func zipDirectory(data []byte, most int) ([]central, int, error) {
	n := len(data)
	if n < endLen {
		return nil, 0, errors.New("not a zip: too short for an end record")
	}
	end := data[n-endLen:]
	if le32(end, 0) != sigEnd {
		return nil, 0, errors.New("the zip does not end in its end record: a comment or bytes follow it")
	}
	if le16(end, 20) != 0 {
		return nil, 0, errors.New("the zip has a comment")
	}
	if le16(end, 4) != 0 || le16(end, 6) != 0 {
		return nil, 0, errors.New("the zip spans more than one disk")
	}
	count, total := uint64(le16(end, 8)), uint64(le16(end, 10))
	cdSize, cdOff := uint64(le32(end, 12)), uint64(le32(end, 16))
	dirEnd := n - endLen
	if count == 0xffff || total == 0xffff || cdSize == 0xffffffff || cdOff == 0xffffffff {
		// zip64: its locator just before the end record, and its end record just before that.
		if dirEnd < locator64Len+end64Len {
			return nil, 0, errors.New("the zip says zip64 and has no room for its records")
		}
		loc := data[dirEnd-locator64Len : dirEnd]
		at := dirEnd - locator64Len - end64Len
		if le32(loc, 0) != sigLocator64 || le32(loc, 4) != 0 || le64(loc, 8) != uint64(at) || le32(loc, 16) != 1 {
			return nil, 0, errors.New("the zip64 locator is missing, or names a zip64 end record not just before it")
		}
		e64 := data[at : at+end64Len]
		if le32(e64, 0) != sigEnd64 || le64(e64, 4) != end64Len-12 || le32(e64, 16) != 0 || le32(e64, 20) != 0 {
			return nil, 0, errors.New("the zip64 end record is not one this check reads (one disk, no extensible data)")
		}
		count, total, cdSize, cdOff = le64(e64, 24), le64(e64, 32), le64(e64, 40), le64(e64, 48)
		dirEnd = at
	}
	if count != total {
		return nil, 0, errors.New("the zip's two entry counts differ")
	}
	if count > uint64(most) {
		return nil, 0, fmt.Errorf("the archive holds more than %d entries", most)
	}
	if cdOff > uint64(dirEnd) || cdSize != uint64(dirEnd)-cdOff {
		return nil, 0, errors.New("the central directory does not end where the end records begin")
	}
	dir := make([]central, 0, count)
	p := int(cdOff)
	for range count {
		if p+centralLen > dirEnd || le32(data, p) != sigCentral {
			return nil, 0, fmt.Errorf("the central directory has no record at %d", p)
		}
		r := data[p:]
		nameLen, extraLen, commentLen := int(le16(r, 28)), int(le16(r, 30)), int(le16(r, 32))
		next := p + centralLen + nameLen + extraLen + commentLen
		if next > dirEnd {
			return nil, 0, fmt.Errorf("the central record at %d runs past the central directory", p)
		}
		if commentLen != 0 {
			return nil, 0, fmt.Errorf("the central record at %d has a comment", p)
		}
		if le16(r, 34) != 0 {
			return nil, 0, fmt.Errorf("the central record at %d is on another disk", p)
		}
		c := central{
			name: r[centralLen : centralLen+nameLen], flags: le16(r, 8), method: le16(r, 10),
			crc: le32(r, 16), csize: le32(r, 20), usize: le32(r, 24), offset: le32(r, 42),
		}
		if c.csize == 0xffffffff || c.usize == 0xffffffff || c.offset == 0xffffffff {
			return nil, 0, fmt.Errorf("the entry %q has zip64 sizes, which no entry under the caps needs", c.name)
		}
		if err := zipExtra(r[centralLen+nameLen : centralLen+nameLen+extraLen]); err != nil {
			return nil, 0, fmt.Errorf("the central record of %q: %w", c.name, err)
		}
		if c.flags&flagEncrypted != 0 {
			return nil, 0, fmt.Errorf("the entry %q is encrypted", c.name)
		}
		if c.method != zip.Store && c.method != zip.Deflate {
			return nil, 0, fmt.Errorf("the entry %q is compressed by method %d, not stored or deflated", c.name, c.method)
		}
		dir = append(dir, c)
		p = next
	}
	if p != dirEnd {
		return nil, 0, errors.New("bytes lie between the central directory and the end records")
	}
	return dir, int(cdOff), nil
}

// zipTiles holds each central record to the local record at its offset, and the local records to
// tile the file from 0 to the central directory: no byte before the first, between two, or after
// the last, so no entry is hidden from a reader that walks local headers.
func zipTiles(data []byte, dir []central, cdStart int) error {
	order := make([]int, len(dir))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return int(dir[a].offset) - int(dir[b].offset) })
	at := 0
	for _, i := range order {
		c := dir[i]
		if int(c.offset) != at {
			if at == 0 {
				return fmt.Errorf("the first local record is at %d, not 0: bytes are put before it", c.offset)
			}
			return fmt.Errorf("the local record of %q is at %d, and the one before it ends at %d", c.name, c.offset, at)
		}
		if at+localLen > cdStart || le32(data, at) != sigLocal {
			return fmt.Errorf("the entry %q has no local header at %d", c.name, at)
		}
		r := data[at:]
		nameLen, extraLen := int(le16(r, 26)), int(le16(r, 28))
		body := at + localLen + nameLen + extraLen
		if body > cdStart || !bytes.Equal(data[at+localLen:at+localLen+nameLen], c.name) {
			return fmt.Errorf("the local header at %d does not name %q", at, c.name)
		}
		if err := zipExtra(data[at+localLen+nameLen : body]); err != nil {
			return fmt.Errorf("the local header of %q: %w", c.name, err)
		}
		if le16(r, 6) != c.flags || le16(r, 8) != c.method {
			return fmt.Errorf("the local header of %q differs from its central record in flags or method", c.name)
		}
		next := body + int(c.csize)
		if next > cdStart {
			return fmt.Errorf("the data of %q runs into the central directory", c.name)
		}
		if c.flags&flagDescriptor != 0 {
			if next+descLen > cdStart || le32(data, next) != sigDescriptor ||
				le32(data, next+4) != c.crc || le32(data, next+8) != c.csize || le32(data, next+12) != c.usize {
				return fmt.Errorf("the data descriptor of %q is missing, or differs from its central record", c.name)
			}
			next += descLen
		} else if le32(r, 14) != c.crc || le32(r, 18) != c.csize || le32(r, 22) != c.usize {
			return fmt.Errorf("the local header of %q differs from its central record in CRC or sizes", c.name)
		}
		at = next
	}
	if at != cdStart {
		return fmt.Errorf("%d bytes lie between the last local record and the central directory", cdStart-at)
	}
	return nil
}

// zipExtra holds one extra field to a run of blocks, each a 2-byte id, a 2-byte length and that
// many bytes, that tiles it exactly, each block of an allowed id.
func zipExtra(extra []byte) error {
	for p := 0; p < len(extra); {
		if p+4 > len(extra) {
			return fmt.Errorf("its extra field ends in %d bytes that are no block", len(extra)-p)
		}
		id, size := le16(extra, p), int(le16(extra, p+2))
		if p+4+size > len(extra) {
			return fmt.Errorf("its extra block 0x%04x runs past the extra field", id)
		}
		switch id {
		case extraNTFS, extraTime, extraUnix:
		case extraUnicodePath:
			return errors.New("it holds an Info-ZIP Unicode Path extra block (0x7075), a second name an unpacker writes the entry under")
		case extraUnicodeComment:
			return errors.New("it holds an Info-ZIP Unicode Comment extra block (0x6375)")
		default:
			return fmt.Errorf("it holds the extra block 0x%04x, not one of 0x000a, 0x5455 and 0x7875", id)
		}
		p += 4 + size
	}
	return nil
}

func le16(b []byte, i int) uint16 { return binary.LittleEndian.Uint16(b[i:]) }
func le32(b []byte, i int) uint32 { return binary.LittleEndian.Uint32(b[i:]) }
func le64(b []byte, i int) uint64 { return binary.LittleEndian.Uint64(b[i:]) }
