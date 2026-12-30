package archive

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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
	return m.open(context.Background())
}

func (m rarMember) open(ctx context.Context) (io.ReadCloser, error) {
	if !m.Solid {
		return m.File.Open()
	}
	var stream SolidReader
	if err := stream.advance(ctx, m.path, m.index, m.observe); err != nil {
		stream.Close()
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

const solidMetadataMaxSkip = 4 << 20

// analyzeRAR counts pages and reads ComicInfo.xml without sorting every page
// name. In a solid RAR, skip decompressing ComicInfo.xml if reaching it would
// require unpacking more than 4 MiB of preceding compressed entries.
func (o IOObserver) analyzeRAR(ctx context.Context, path string) (Analysis, []*rardecode.File, error) {
	dictionary := rardecode.MaxDictionarySize(RARDictionary)
	files, err := rardecode.List(path, dictionary, rardecode.FileSystem(o))
	if err != nil {
		return Analysis{}, nil, err
	}
	var v Volume
	var count int
	var packedBefore int64
	var metaPackedBefore int64
	for index, file := range files {
		if file.Mode().IsRegular() {
			hadMeta := v.metadata != nil
			source := rarMember{File: file, path: path, observe: o, index: index, window: RARDictionary}
			v.visitMember(file.Name, source, func(member) { count++ })
			if !hadMeta && v.metadata != nil {
				metaPackedBefore = packedBefore
			}
		}
		if file.PackedSize > 0 {
			packedBefore += file.PackedSize
		}
	}
	if count == 0 {
		return Analysis{}, nil, errNoPages
	}
	if v.metadata != nil {
		m := v.metadata.memberSource.(rarMember)
		v.metadata.memberSource = openFunc(func() (io.ReadCloser, error) { return m.open(ctx) })
		if m.Solid && metaPackedBefore > solidMetadataMaxSkip {
			return Analysis{Pages: count, deferred: v.metadata}, files, nil
		}
	}
	return v.analysis(count), files, nil
}

func (o IOObserver) analyzeRARIdentity(ctx context.Context, path string, size int64) (Analysis, string, string, error) {
	a, files, err := o.analyzeRAR(ctx, path)
	if err != nil {
		return a, "", "", err
	}
	if err := ctx.Err(); err != nil {
		return a, "", "", err
	}
	h := sha256.New()
	var buf [40]byte
	writeString := func(s string) {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(s)))
		h.Write(buf[:8])
		h.Write([]byte(s))
	}
	binary.LittleEndian.PutUint64(buf[:], uint64(size))
	binary.LittleEndian.PutUint64(buf[8:], uint64(len(files)))
	h.Write(buf[:16])
	for _, m := range files {
		writeString(m.Name)
		var flags byte
		if m.IsDir {
			flags |= 1
		}
		if m.Solid {
			flags |= 2
		}
		if m.UnKnownSize {
			flags |= 4
		}
		buf[0] = flags
		binary.LittleEndian.PutUint64(buf[1:], uint64(m.PackedSize))
		binary.LittleEndian.PutUint64(buf[9:], uint64(m.UnPackedSize))
		binary.LittleEndian.PutUint64(buf[17:], uint64(m.ModificationTime.UnixNano()))
		binary.LittleEndian.PutUint32(buf[25:], uint32(m.Version))
		h.Write(buf[:29])
	}
	f, err := o.OpenFile(path)
	if err != nil {
		return a, "", "", err
	}
	defer f.Close()
	doc, err := documentID(f, h)
	if err != nil {
		return a, "", "", err
	}
	return a, "rar1:" + hex.EncodeToString(h.Sum(nil)), doc, nil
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
