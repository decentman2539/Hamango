package archive

import (
	"context"
	"io"

	"github.com/nwaples/rardecode/v2"
)

const rarDictionary = 64 << 20

type rarMember struct {
	*rardecode.File
	path   string
	index  int // physical entry number, including non-pages and duplicate names
	size   uint64
	window int64
}

func (m rarMember) Open() (io.ReadCloser, error) {
	if !m.Solid {
		return m.File.Open()
	}
	stream, err := rardecode.OpenReader(m.path, rardecode.MaxDictionarySize(rarDictionary))
	if err != nil {
		return nil, err
	}
	for i := 0; i <= m.index; i++ {
		if _, err = stream.Next(); err != nil {
			stream.Close()
			return nil, err
		}
	}
	return stream, nil
}

// PreviewBytes includes the dictionary needed before the first pixel can be
// read. Keep ImageBytes ZIP-only so RAR originals still bypass transcoding.
func (m member) PreviewBytes() (size uint64, window int64) {
	if f, ok := m.memberSource.(rarMember); ok {
		return f.size, f.window
	}
	return m.ImageBytes(), 0
}

func openRAR(path string, order pageOrder) (*Volume, error) {
	v := new(Volume)
	if err := v.loadRAR(path); err != nil {
		return nil, err
	}
	return v.ordered(order)
}

func (v *Volume) loadRAR(path string) error {
	dictionary := rardecode.MaxDictionarySize(rarDictionary)
	files, err := rardecode.List(path, dictionary)
	if err != nil {
		return err
	}
	for index, file := range files {
		if !file.Mode().IsRegular() {
			continue
		}
		source := rarMember{File: file, path: path, index: index, window: rarDictionary}
		if !file.UnKnownSize && file.UnPackedSize > 0 {
			source.size = uint64(file.UnPackedSize)
			// rardecode bounds a fresh dictionary by the unpacked length
			// with a 256 KiB floor. Solid entries replay earlier files.
			if !file.Solid {
				source.window = min(rarDictionary, max(256<<10, file.UnPackedSize))
			}
		}
		v.visitMember(file.Name, source, v.appendPage)
	}
	return nil
}

// A solid entry depends on its predecessors. Walk the archive in physical
// order once, assigning each result to its already sorted reading position.
// Leave unvisited entries in pending so independent pages can still be read
// if a broken compressed block prevents further sequential decoding.
func readSolidRAR(ctx context.Context, path string, pending map[int]int, visit func(int, io.Reader)) {
	stream, err := rardecode.OpenReader(path, rardecode.MaxDictionarySize(rarDictionary))
	if err != nil {
		return
	}
	defer stream.Close()
	for index := 0; len(pending) != 0 && ctx.Err() == nil; index++ {
		if _, err := stream.Next(); err != nil || ctx.Err() != nil {
			return
		}
		if i, ok := pending[index]; ok {
			visit(i, stream)
			delete(pending, index)
		}
	}
}
