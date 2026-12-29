package archive

import (
	"archive/zip"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
)

var (
	errVideoOnly    = errors.New("压缩包仅含视频，没有漫画页")
	errZIPDirectory = errors.New("ZIP 目录与文件头不一致，请检查归档")
)

// Keep the normal ZIP path free of extra reads. Some CBZ downloads are
// RAR archives renamed without repacking; only a verified signature selects RAR.
var errRenamedRAR = errors.New("RAR archive with ZIP extension")

func zipDirectory(r io.ReaderAt, size int64) (*zip.Reader, error) {
	z, err := zip.NewReader(r, size)
	if errors.Is(err, zip.ErrFormat) {
		var sig [8]byte
		if _, e := r.ReadAt(sig[:], 0); e == nil && (string(sig[:7]) == "Rar!\x1a\x07\x00" || string(sig[:]) == "Rar!\x1a\x07\x01\x00") {
			return nil, errRenamedRAR
		}
	}
	return z, err
}

func (o IOObserver) openZIP(filename string) (*zip.Reader, sourceFile, error) {
	f, err := o.OpenFile(filename)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	z, err := zipDirectory(f, info.Size())
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return z, f, nil
}

// Diagnose only page-less archives. Keep this bounded and never inflate members;
// valid pages retain the existing stream, decompression and checksum checks.
func noZIPPages(z *zip.Reader, r io.ReaderAt) error {
	const maxEntries = 256
	if len(z.File) == 0 || len(z.File) > maxEntries {
		return errNoPages
	}
	type localEntry struct {
		file *zip.File
		body int64
	}
	entries := make([]localEntry, 0, len(z.File))
	for _, f := range z.File {
		offset, err := f.DataOffset()
		if err != nil {
			if errors.Is(err, zip.ErrFormat) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errZIPDirectory
			}
			return err
		}
		entries = append(entries, localEntry{f, offset})
	}
	slices.SortFunc(entries, func(a, b localEntry) int { return cmp.Compare(a.body, b.body) })

	var offset int64
	namesRemaining := 1 << 20
	video, other := false, false
	for _, entry := range entries {
		var header [30]byte
		if _, err := r.ReadAt(header[:], offset); err != nil {
			return errNoPages
		}
		if binary.LittleEndian.Uint32(header[:4]) != 0x04034b50 {
			// Prefixes and unreferenced local entries need not be corrupt.
			return errNoPages
		}
		nameLen := int(binary.LittleEndian.Uint16(header[26:28]))
		extraLen := int(binary.LittleEndian.Uint16(header[28:30]))
		if offset+30+int64(nameLen+extraLen) != entry.body || nameLen > namesRemaining {
			return errNoPages
		}
		namesRemaining -= nameLen
		f := entry.file
		name := make([]byte, nameLen)
		if _, err := r.ReadAt(name, offset+30); err != nil {
			return errNoPages
		}
		flags := binary.LittleEndian.Uint16(header[6:8])
		method := binary.LittleEndian.Uint16(header[8:10])
		if string(name) != f.Name || flags != f.Flags || method != f.Method {
			return errZIPDirectory
		}
		normalized := strings.ReplaceAll(f.Name, `\`, "/")
		if !FilesystemMetadata(normalized) && !f.FileInfo().IsDir() {
			switch {
			case !f.Mode().IsRegular():
				other = true
			case videoMember(normalized):
				video = true
			case !videoMetadata(normalized):
				other = true
			}
		}
		if f.CompressedSize64 > uint64(1<<63-1-entry.body) {
			return errZIPDirectory
		}
		offset = entry.body + int64(f.CompressedSize64)
		if flags&8 != 0 {
			var signature [4]byte
			if _, err := r.ReadAt(signature[:], offset); err != nil {
				return errNoPages
			}
			if binary.LittleEndian.Uint32(signature[:]) == 0x08074b50 {
				offset += 4
			}
			offset += 12
			if binary.LittleEndian.Uint32(header[18:22]) == 0xffffffff || binary.LittleEndian.Uint32(header[22:26]) == 0xffffffff {
				offset += 8
			}
		}
	}
	if video && !other {
		return errVideoOnly
	}
	return errNoPages
}

func videoMember(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".webm", ".mkv", ".mov", ".m4v", ".avi", ".wmv", ".mpg", ".mpeg", ".ogv", ".flv":
		return true
	}
	return false
}

func videoMetadata(name string) bool {
	switch strings.ToLower(path.Base(name)) {
	case "comicinfo.xml", ".ds_store", "thumbs.db", "desktop.ini",
		"metadata.json", "metadata.xml", "info.nfo", "readme.txt", "readme.md", "description.txt":
		return true
	}
	return false
}
