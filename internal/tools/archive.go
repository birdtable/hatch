package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// maxBytes is the most an archive, or the program in it, may weigh; more is refused.
const maxBytes = 256 << 20

// unpack is the bytes of the one entry of archive whose name is exactly
// member, in the form kind names ("tar.gz" or "zip"). The entry must be a
// regular file of at most maxBytes: a link, a folder or a device of that name
// is refused, and so is an archive with two entries of that name, or none.
// No other entry is read past its header, and nothing is written: the name
// the archive gives is only matched, never used as a path.
func unpack(kind string, archive []byte, member string) ([]byte, error) {
	switch kind {
	case "tar.gz":
		return unpackTarGz(archive, member)
	case "zip":
		return unpackZip(archive, member)
	}
	return nil, errors.New("the archive is neither a .tar.gz nor a .zip")
}

// unpackTarGz is unpack for a .tar.gz archive.
func unpackTarGz(archive []byte, member string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(io.LimitReader(zr, maxBytes*2))
	var body []byte
	found := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Name != member {
			continue
		}
		if found {
			return nil, fmt.Errorf("the archive has %s twice", member)
		}
		found = true
		if h.Typeflag != tar.TypeReg || h.Size > maxBytes {
			return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", member, maxBytes)
		}
		if body, err = io.ReadAll(io.LimitReader(tr, maxBytes)); err != nil {
			return nil, err
		}
	}
	if !found {
		return nil, fmt.Errorf("the archive has no entry named %s", member)
	}
	return body, nil
}

// unpackZip is unpack for a .zip archive. The size the entry's header claims is
// not trusted: the read stops past maxBytes, and reading to the end holds its CRC-32.
func unpackZip(archive []byte, member string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	var entry *zip.File
	for _, f := range zr.File {
		if f.Name != member {
			continue
		}
		if entry != nil {
			return nil, fmt.Errorf("the archive has %s twice", member)
		}
		entry = f
	}
	if entry == nil {
		return nil, fmt.Errorf("the archive has no entry named %s", member)
	}
	if !entry.Mode().IsRegular() || entry.UncompressedSize64 > maxBytes {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", member, maxBytes)
	}
	return readZipEntry(entry)
}

// readZipEntry is f's bytes, refused past maxBytes.
func readZipEntry(f *zip.File) (body []byte, err error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rc.Close()) }()
	b, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err == nil && len(b) > maxBytes {
		return nil, fmt.Errorf("%s is more than %d bytes", f.Name, maxBytes)
	}
	return b, err
}
