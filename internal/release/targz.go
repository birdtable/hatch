package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// checkTarGz holds a .tar.gz to the entry rules as any unpacker reads it: one gzip member and no
// byte after it, only regular files and folders, and after tar's end-of-archive blocks only zero
// bytes, so nothing lies past the point archive/tar stops at for another reader to find.
func checkTarGz(data []byte, e *entries) error {
	src := bytes.NewReader(data) // an io.ByteReader, so gzip reads no byte past its member
	zr, err := gzip.NewReader(src)
	if err != nil {
		return fmt.Errorf("not a gzip stream: %w", err)
	}
	zr.Multistream(false)
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the tar stream: %w", err)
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
			if err := e.body(h.Name, tr); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the entry %q is not a regular file or a folder (type %q)", h.Name, h.Typeflag)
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
