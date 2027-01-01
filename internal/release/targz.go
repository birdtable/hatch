package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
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

// oneHead holds the header blocks of one entry, the extended ones and the last, to one form, and
// the extended ones to one PAX header, or one GNU long name and one long link. archive/tar keeps the
// last PAX header alone, puts a GNU name over a PAX one, and keeps the header's own name where a GNU
// one is empty; another reader may not, and would see another name, target or length than the one
// held here.
func oneHead(b []byte) error {
	var pax, long, longLink int
	for b = b[len(b)%block:]; len(b) >= block && !zeros(b[:block]); {
		if err := headerForm(b[:block]); err != nil {
			return err
		}
		typ := b[156]
		switch typ {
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
		next, err := extended(b)
		if err != nil {
			return err
		}
		b = next
	}
	return nil
}

// extended holds the data of the extended header b starts with, and returns what follows it.
func extended(b []byte) ([]byte, error) {
	size, err := strconv.ParseInt(string(b[124:135]), 8, 64)
	if err != nil || size > int64(len(b)-block) {
		return nil, errors.New("an extended header's size runs past it")
	}
	if b[156] == tar.TypeXHeader {
		if err := paxForm(b[block : block+int(size)]); err != nil {
			return nil, err
		}
	} else if size == 0 || b[block] == 0 {
		return nil, errors.New("it has an empty GNU long name or long link")
	}
	return b[block+(int(size)+block-1)/block*block:], nil
}

// paxForm holds a PAX header's records to a list, as another reader takes more keys than
// archive/tar does, and some of them move the next header or rename the entry. A length is digits
// alone with no zero at its start and under a million: libarchive drops a record of another, and
// every one after it. size is not on the list: 11 octal digits hold more than an entry may.
func paxForm(data []byte) error {
	for len(data) > 0 {
		length, _, _ := bytes.Cut(data, []byte(" "))
		n, err := strconv.Atoi(string(length))
		if err != nil || length[0] < '1' || length[0] > '9' || n > 999_999 || n <= len(length)+1 || n > len(data) {
			return errors.New("a PAX record's length is not a plain number under a million")
		}
		key, value, _ := bytes.Cut(data[len(length)+1:n-1], []byte("="))
		switch string(key) {
		case "path", "linkpath":
			// archive/tar keeps the header's own name where one of these is empty.
			if len(value) == 0 {
				return fmt.Errorf("it has an empty PAX %s", key)
			}
		case "mtime", "atime", "ctime", "uid", "gid", "uname", "gname":
		default:
			return fmt.Errorf("the PAX record %q is not one a release archive may hold", key)
		}
		data = data[n:]
	}
	return nil
}

// headerForm holds one header block to what every reader takes one way: the ustar magic without
// star's trailer, or GNU's with nothing where ustar has its prefix, and a size of 11 octal digits.
// archive/tar reads a GNU header's bytes there as a prefix when they are no time, drops the prefix
// under another magic, and skips NULs before a size.
func headerForm(h []byte) error {
	switch string(h[257:265]) {
	case "ustar\x0000":
		if string(h[508:512]) == "tar\x00" {
			return errors.New("a header is of star's form")
		}
	case "ustar  \x00":
		if !zeros(h[345:]) {
			return errors.New("a GNU header holds bytes where a ustar one has a prefix")
		}
	default:
		return errors.New("a header is neither of the ustar nor of the GNU form")
	}
	if bytes.ContainsFunc(h[124:135], func(r rune) bool { return r < '0' || r > '7' }) || h[135] != 0 && h[135] != ' ' {
		return errors.New("a header's size is not 11 octal digits and a NUL or a space")
	}
	return nil
}

// zeros is whether b holds zero bytes alone.
func zeros(b []byte) bool { return !bytes.ContainsFunc(b, func(r rune) bool { return r != 0 }) }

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
			// No entry follows, so no header belongs here: a stream cut off inside an extended one
			// ends as a whole one does.
			if !zeros(head.buf) {
				return errors.New("after the last entry: bytes that are no entry's stand before the end")
			}
			break
		}
		if err != nil {
			return fmt.Errorf("the tar stream: %w", err)
		}
		if err := oneHead(head.buf); err != nil {
			return fmt.Errorf("the entry %q: %w", h.Name, err)
		}
		// macOS tar takes such an entry, of any kind, for metadata of the one after it: it does not
		// unpack it, and a link's target stays set for the next.
		if strings.HasPrefix(path.Base(h.Name), "._") {
			return fmt.Errorf("the entry %q starts its name with ._, which macOS tar reads as metadata of the next entry", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			// archive/tar reads no bytes for a folder, and another reader may skip its size.
			if h.Size != 0 {
				return fmt.Errorf("the folder %q says it holds %d bytes", h.Name, h.Size)
			}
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
