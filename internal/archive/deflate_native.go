//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -lz
#include <stdlib.h>
#include <zlib.h>

typedef struct {
    z_stream z;
    unsigned char buf[32768];
} page_stream;

static page_stream *newStream(void) {
    page_stream *s = calloc(1, sizeof(page_stream));
    if (!s) return NULL;
    if (inflateInit2(&s->z, -MAX_WBITS) != Z_OK) {
        free(s);
        return NULL;
    }
    return s;
}

// Never retain the borrowed Go output pointer between calls.
static int readStream(page_stream *s, unsigned char *dst, unsigned int size) {
    s->z.next_out = dst;
    s->z.avail_out = size;
    int status = inflate(&s->z, Z_NO_FLUSH);
    s->z.next_out = NULL;
    return status;
}
*/
import "C"

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"io"
	"unsafe"
)

func configureReading(z *zip.Reader) {
	z.RegisterDecompressor(zip.Deflate, inflatePage)
}

// archive/zip supplies a bounded compressed stream and validates size and CRC.
type inflater struct {
	src           io.Reader
	state         *C.page_stream
	inputErr, err error
}

func inflatePage(src io.Reader) io.ReadCloser {
	state := C.newStream()
	if state == nil {
		return flate.NewReader(src)
	}
	return &inflater{src: src, state: state}
}

func (r *inflater) Read(dst []byte) (int, error) {
	if len(dst) == 0 || r.err != nil {
		return 0, r.err
	}
	s := r.state
	size := min(len(dst), 1<<30)
	for {
		if s.z.avail_in == 0 && r.inputErr == nil {
			buf := unsafe.Slice((*byte)(unsafe.Pointer(&s.buf[0])), len(s.buf))
			// Most dimension probes stop here. Avoid fetching a full chunk.
			if s.z.total_in == 0 && size <= 4096 {
				buf = buf[:4096]
			}
			n, err := r.src.Read(buf)
			r.inputErr = err
			s.z.next_in = &s.buf[0]
			s.z.avail_in = C.uInt(n)
			if n == 0 && err == nil {
				return 0, nil
			}
		}
		status := C.readStream(s, (*C.uchar)(&dst[0]), C.uint(size))
		n := size - int(s.z.avail_out)
		switch status {
		case C.Z_STREAM_END:
			r.err = io.EOF
		case C.Z_OK:
			if n == 0 {
				continue
			}
		case C.Z_BUF_ERROR:
			r.err = r.inputErr
			if r.err == nil || r.err == io.EOF {
				r.err = io.ErrUnexpectedEOF
			}
		case C.Z_MEM_ERROR:
			r.err = errors.New("insufficient memory for ZIP decompression")
		default:
			r.err = flate.CorruptInputError(s.z.total_in)
		}
		return n, r.err
	}
}

func (r *inflater) Close() error {
	if r.state != nil {
		C.inflateEnd(&r.state.z)
		C.free(unsafe.Pointer(r.state))
		r.state = nil
		r.err = io.ErrClosedPipe
	}
	return nil
}
