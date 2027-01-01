package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	block = 512
	// headMax bounds what one step of the reader takes in headers: three extended ones of 1 MiB, the
	// most archive/tar reads of one, and room.
	headMax = 4 << 20
)

// heads keeps what a tar.Reader takes while on is set: the padding left of the entry before, then
// the header blocks up to the next entry.
type heads struct {
	r   io.Reader
	on  bool
	buf []byte
}

func (h *heads) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if h.on {
		if len(h.buf)+n > headMax {
			return 0, fmt.Errorf("more than %d bytes of headers stand before one entry", headMax)
		}
		h.buf = append(h.buf, p[:n]...)
	}
	return n, err //nolint:wrapcheck // archive/tar reads io.EOF
}

// oneHead holds the extended headers before one entry to one PAX header, or one GNU long name and
// one long link. archive/tar keeps the last PAX header alone and puts a GNU name over a PAX one,
// where another reader may not, and would see another name or target than the one held here.
func oneHead(b []byte) error {
	var pax, long, longLink int
	for b = b[len(b)%block:]; len(b) >= block; {
		switch b[156] {
		case tar.TypeXHeader:
			pax++
		case tar.TypeGNULongName:
			long++
		case tar.TypeGNULongLink:
			longLink++
		default:
			return nil
		}
		if pax > 1 || long > 1 || longLink > 1 || pax > 0 && long+longLink > 0 {
			return errors.New("it has two extended headers of one kind, or a PAX and a GNU one")
		}
		size, err := strconv.ParseInt(strings.Trim(string(b[124:136]), " \x00"), 8, 64)
		if err != nil || size < 0 || size > int64(len(b)-block) {
			return errors.New("an extended header's size is not one this check reads")
		}
		b = b[block+(int(size)+block-1)/block*block:]
	}
	return nil
}

// checkTarGz holds a .tar.gz to the entry rules as any unpacker reads it: one gzip member and no
// byte after it, only regular files, folders and symbolic links to a
// regular file of the archive, and after tar's end-of-archive blocks only zero
// bytes, so nothing lies past the point archive/tar stops at for another reader to find.
func checkTarGz(data []byte, e *entries) error {
	src := bytes.NewReader(data) // an io.ByteReader, so gzip reads no byte past its member
	zr, err := gzip.NewReader(src)
	if err != nil {
		return fmt.Errorf("not a gzip stream: %w", err)
	}
	zr.Multistream(false)
	head := &heads{r: zr}
	tr := tar.NewReader(head)
	for {
		head.on, head.buf = true, head.buf[:0]
		h, err := tr.Next()
		head.on = false
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the tar stream: %w", err)
		}
		if err := oneHead(head.buf); err != nil {
			return fmt.Errorf("the entry %q: %w", h.Name, err)
		}
		// archive/tar keeps the header's own name where a PAX record is empty.
		for _, k := range []string{"path", "linkpath"} {
			if v, ok := h.PAXRecords[k]; ok && v == "" {
				return fmt.Errorf("the entry %q has an empty PAX %s", h.Name, k)
			}
		}
		// archive/tar puts GNU.sparse.name over the path and reads the data by a map, where another
		// reader may write the path, never held here, as it stands.
		for k := range h.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse.") {
				return fmt.Errorf("the entry %q has the PAX record %q: a release archive has no sparse file", h.Name, k)
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := e.add(h.Name, true); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := e.add(h.Name, false); err != nil {
				return err
			}
			e.plain[h.Name] = true
			if err := e.body(h.Name, tr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := e.link(h.Name, h.Linkname, h.Size); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the entry %q is not a regular file, a folder or a symbolic link (type %q)", h.Name, h.Typeflag)
		}
	}
	// What follows tar's end, to the end of the gzip member, is zero bytes, counted against the cap.
	rest := io.LimitReader(zr, e.lim.total-e.read+1)
	var buf [32 << 10]byte
	for {
		n, err := rest.Read(buf[:])
		e.read += int64(n)
		if bytes.ContainsFunc(buf[:n], func(r rune) bool { return r != 0 }) {
			return errors.New("bytes that are not zero follow the tar's end")
		}
		if e.read > e.lim.total {
			return fmt.Errorf("the archive's entries are more than %d bytes as read", e.lim.total)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the gzip stream: %w", err)
		}
	}
	if err := zr.Close(); err != nil {
		return err
	}
	if src.Len() != 0 {
		return fmt.Errorf("%d bytes follow the gzip member: a second member, or data after it", src.Len())
	}
	return nil
}
