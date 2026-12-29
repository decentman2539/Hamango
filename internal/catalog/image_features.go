package catalog

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"

	"hamango/internal/visual"
)

// The compact section comes first so a query need not page in the entire
// book. All fields are little endian, both sequences are in body order:
//
//	uint32 prefix bytes (excluding this field)
//	for each page: uint32 dense size, uint16 coarse size, coarse bytes
//	for each page: uint32 dense size, dense bytes
//
// A missing page has no payload. Keep its slot so a repair can stream the
// existing records into a new file and still address the original page.
const (
	maxImageFeatures = 64 << 10
	missingImagePage = ^uint32(0)
)

type imageFeatureFile struct {
	prefix, dense []byte
	spill         *os.File
	pages         int
	records       []imageRecord // only when the decoder visits pages out of order
	spilled       int64
}

type imageRecord struct {
	prefix int
	dense  int64
	size   int
}

func (draft *imageFeatureFile) appendPage(dir string, i int, data []byte, missing bool) error {
	if draft.records != nil {
		draft.records[i] = imageRecord{len(draft.prefix), draft.spilled + int64(len(draft.dense)), 4 + len(data)}
	}
	return draft.append(dir, data, missing)
}

func (draft *imageFeatureFile) append(dir string, data []byte, missing bool) error {
	coarse := visual.Coarse(data)
	if len(data) > maxImageFeatures || len(coarse) > 65535 || uint64(len(draft.prefix))+uint64(len(coarse))+6 > 1<<32-1 {
		return ErrImageSearchUnavailable
	}
	// Most pages have similar dimensions. Bound the first-page estimate
	// so a large cover or a very long book cannot reserve the whole file.
	if draft.prefix == nil && draft.pages > 1 {
		n := min(draft.pages, 256)
		draft.prefix = make([]byte, 0, min(1<<20, n*(6+len(coarse))))
		draft.dense = make([]byte, 0, min(2<<20, n*(4+len(data))))
	}
	size := uint32(len(data))
	if missing {
		size = missingImagePage
	}
	draft.prefix = binary.LittleEndian.AppendUint32(draft.prefix, size)
	draft.prefix = binary.LittleEndian.AppendUint16(draft.prefix, uint16(len(coarse)))
	draft.prefix = append(draft.prefix, coarse...)
	draft.dense = binary.LittleEndian.AppendUint32(draft.dense, size)
	draft.dense = append(draft.dense, data...)
	// Ordinary books only write their data once. Bound the larger dense
	// working set for long books without imposing a page-count cutoff.
	if len(draft.dense) < 4<<20 {
		return nil
	}
	if draft.spill == nil {
		f, err := os.CreateTemp(dir, ".writing-")
		if err != nil {
			return err
		}
		draft.spill = f
	}
	_, err := draft.spill.Write(draft.dense)
	draft.spilled += int64(len(draft.dense))
	draft.dense = draft.dense[:0]
	return err
}

func (draft *imageFeatureFile) write(to *os.File) error {
	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(draft.prefix)))
	if _, err := to.Write(header[:]); err != nil {
		return err
	}
	if draft.records != nil {
		return draft.writeOrdered(to)
	}
	if _, err := to.Write(draft.prefix); err != nil {
		return err
	}
	if draft.spill != nil {
		if _, err := draft.spill.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.Copy(to, draft.spill); err != nil {
			return err
		}
	}
	_, err := to.Write(draft.dense)
	return err
}

// Spill boundaries are always between records. Reassemble both sections
// by body position without holding a second copy of the dense features.
func (draft *imageFeatureFile) writeOrdered(to *os.File) error {
	out := bufio.NewWriterSize(to, 128<<10)
	for _, r := range draft.records {
		data := draft.prefix[r.prefix:]
		size := int(binary.LittleEndian.Uint16(data[4:]))
		if _, err := out.Write(data[:6+size]); err != nil {
			return err
		}
	}
	var buf []byte
	for _, r := range draft.records {
		var data []byte
		if r.dense < draft.spilled {
			if buf == nil {
				buf = make([]byte, 4+maxImageFeatures)
			}
			data = buf[:r.size]
			if _, err := draft.spill.ReadAt(data, r.dense); err != nil {
				return err
			}
		} else {
			data = draft.dense[r.dense-draft.spilled:][:r.size]
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
	return out.Flush()
}

func (draft *imageFeatureFile) close() {
	if draft.spill != nil {
		draft.spill.Close()
		os.Remove(draft.spill.Name())
	}
}

func imagePrefixSize(f *os.File, pages int) (int64, error) {
	var header [4]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0, err
	}
	size := int64(binary.LittleEndian.Uint32(header[:]))
	if size < int64(pages)*6 || size > int64(pages)*(6+65535) {
		return 0, ErrImageSearchUnavailable
	}
	return size, nil
}

// The returned bytes are borrowed until the next read from r.
func readImageFeatures(r *bufio.Reader) (data []byte, missing bool, err error) {
	header, err := r.Peek(4)
	if err != nil {
		return nil, false, err
	}
	size := binary.LittleEndian.Uint32(header)
	r.Discard(4)
	switch {
	case size == missingImagePage:
		return nil, true, nil
	case size > maxImageFeatures:
		return nil, false, ErrImageSearchUnavailable
	}
	data, err = r.Peek(int(size))
	if err != nil {
		return nil, false, err
	}
	r.Discard(int(size))
	return data, false, nil
}

type imageSection struct {
	offset         int64
	size, position int
}

// A search worker reuses its buffers and candidate list across books.
type imageSearchReader struct {
	prefix              *bufio.Reader
	limit               io.LimitedReader
	selected            []imageSection
	buf                 []byte
	scanned, candidates int
}

func newImageSearchReader() *imageSearchReader {
	return &imageSearchReader{prefix: bufio.NewReaderSize(nil, 128<<10), buf: make([]byte, 128<<10)}
}

func (r *imageSearchReader) match(ctx context.Context, dir string, c *imageCandidate, admit func([]byte) bool, score func([]byte) int) error {
	f, err := os.Open(filepath.Join(dir, c.filename()))
	if err != nil {
		return err
	}
	defer f.Close()
	prefix, err := imagePrefixSize(f, c.pages)
	if err != nil {
		return err
	}
	r.limit = io.LimitedReader{R: f, N: prefix}
	r.prefix.Reset(&r.limit)
	r.selected = r.selected[:0]
	offset := prefix + 4
	for pos := 1; pos <= c.pages; pos++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, err := r.prefix.Peek(6)
		if err != nil {
			return err
		}
		dense := binary.LittleEndian.Uint32(record)
		size := int(binary.LittleEndian.Uint16(record[4:]))
		if dense == missingImagePage {
			dense = 0
		}
		if dense > maxImageFeatures || (dense == 0) != (size == 0) {
			return ErrImageSearchUnavailable
		}
		r.prefix.Discard(6)
		if size != 0 {
			data, err := r.prefix.Peek(size)
			if err != nil {
				return err
			}
			r.scanned++
			if admit(data) {
				r.selected = append(r.selected, imageSection{offset, int(dense) + 4, pos})
			}
			r.prefix.Discard(size)
		}
		offset += 4 + int64(dense)
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if r.limit.N != 0 || r.prefix.Buffered() != 0 || info.Size() != offset {
		return ErrImageSearchUnavailable
	}

	// Preserve page order. Consecutive accepted pages share one ReadAt;
	// a non-candidate gap never causes a read of its dense features.
	pending := r.selected
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		group := pending[:1]
		start, size := group[0].offset, group[0].size
		for _, next := range pending[1:] {
			if next.offset != start+int64(size) || size+next.size > len(r.buf) {
				break
			}
			group = pending[:len(group)+1]
			size += next.size
		}
		data := r.buf[:size]
		if _, err := f.ReadAt(data, start); err != nil {
			return err
		}
		for _, s := range group {
			if binary.LittleEndian.Uint32(data) != uint32(s.size-4) {
				return ErrImageSearchUnavailable
			}
			r.candidates++
			if points := score(data[4:s.size]); points > c.score {
				c.position, c.score = s.position, points
			}
			data = data[s.size:]
		}
		pending = pending[len(group):]
	}
	return nil
}
