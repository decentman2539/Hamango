package archive

import (
	"context"
	"io"
	"slices"

	"github.com/nwaples/rardecode/v2"
)

const RARDictionary = 64 << 20

type rarMember struct {
	*rardecode.File
	path    string
	observe IOObserver
	index   int // physical entry number, including non-pages and duplicate names
	size    uint64
	window  int64
}

func (m rarMember) Open() (io.ReadCloser, error) {
	if !m.Solid {
		return m.File.Open()
	}
	var stream SolidReader
	if err := stream.advance(context.Background(), m.path, m.index, m.observe); err != nil {
		return nil, err
	}
	return stream.stream, nil
}

// SolidReader owns a single RAR dictionary. Only the most recently opened
// page is readable; closing a page does not discard the dictionary.
type SolidReader struct {
	v        *Volume
	stream   *rardecode.ReadCloser
	next     int
	broken   error
	brokenAt int
}

func (v *Volume) SolidReader() *SolidReader {
	for _, page := range v.Pages {
		file, ok := page.memberSource.(rarMember)
		if !ok {
			break
		}
		if file.Solid {
			return &SolidReader{v: v}
		}
	}
	return nil
}

// PageOrder returns positions in the supplied one-based page list, or nil
// if a forward pass already visits members in physical order.
func (s *SolidReader) PageOrder(pages []int) []int {
	index := func(i int) int { return s.v.Pages[pages[i]-1].memberSource.(rarMember).index }
	ordered := true
	for i, n := range pages {
		if n < 1 || n > len(s.v.Pages) {
			return nil
		}
		if i > 0 && index(i) < index(i-1) {
			ordered = false
		}
	}
	if ordered {
		return nil
	}
	order := make([]int, len(pages))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int { return index(i) - index(j) })
	return order
}

func (s *SolidReader) Active() bool { return s.stream != nil }

func (s *SolidReader) Close() {
	if s.stream != nil {
		s.stream.Close()
		s.stream = nil
		s.next = 0
	}
}

func (s *SolidReader) advance(ctx context.Context, path string, index int, observe IOObserver) error {
	if index < s.next {
		s.Close()
	}
	if s.stream == nil {
		stream, err := rardecode.OpenReader(path, rardecode.MaxDictionarySize(RARDictionary), rardecode.FileSystem(observe))
		if err != nil {
			return err
		}
		s.stream = stream
	}
	for s.next <= index {
		if err := ctx.Err(); err != nil {
			s.Close()
			return err
		}
		if _, err := s.stream.Next(); err != nil {
			s.brokenAt = s.next
			s.Close()
			s.broken = err
			return err
		}
		s.next++
	}
	return ctx.Err()
}

func (s *SolidReader) Open(ctx context.Context, page int) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if page < 1 || page > len(s.v.Pages) {
		return nil, ErrPageMissing
	}
	file := s.v.Pages[page-1].memberSource.(rarMember)
	err := s.broken
	if err == nil || file.index < s.brokenAt {
		err = s.advance(ctx, file.path, file.index, file.observe)
	}
	if err != nil {
		// A damaged chain does not make independent entries unreadable.
		if !file.Solid && ctx.Err() == nil {
			s.Close()
			return file.Open()
		}
		return nil, err
	}
	return io.NopCloser(s.stream), nil
}

// PreviewBytes includes the dictionary needed before the first pixel can be
// read. Keep ImageBytes ZIP-only so RAR originals still bypass transcoding.
func (m member) PreviewBytes() (size uint64, window int64) {
	if f, ok := m.memberSource.(rarMember); ok {
		return f.size, f.window
	}
	return m.ImageBytes(), 0
}

func (o IOObserver) openRAR(path string, order pageOrder) (*Volume, error) {
	v := new(Volume)
	if err := v.loadRAR(path, o); err != nil {
		return nil, err
	}
	return v.ordered(order)
}

func (v *Volume) loadRAR(path string, observe IOObserver) error {
	dictionary := rardecode.MaxDictionarySize(RARDictionary)
	files, err := rardecode.List(path, dictionary, rardecode.FileSystem(observe))
	if err != nil {
		return err
	}
	for index, file := range files {
		if !file.Mode().IsRegular() {
			continue
		}
		source := rarMember{File: file, path: path, observe: observe, index: index, window: RARDictionary}
		if !file.UnKnownSize && file.UnPackedSize > 0 {
			source.size = uint64(file.UnPackedSize)
			// rardecode bounds a fresh dictionary by the unpacked length
			// with a 256 KiB floor. Solid entries replay earlier files.
			if !file.Solid {
				source.window = min(RARDictionary, max(256<<10, file.UnPackedSize))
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
	var stream SolidReader
	defer stream.Close()
	for index := 0; len(pending) != 0 && ctx.Err() == nil; index++ {
		if err := stream.advance(ctx, path, index, nil); err != nil {
			return
		}
		if i, ok := pending[index]; ok {
			visit(i, stream.stream)
			delete(pending, index)
		}
	}
}
