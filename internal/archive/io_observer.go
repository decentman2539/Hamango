package archive

import (
	"io"
	"io/fs"
	"os"
	"time"
)

// IOObserver receives elapsed time inside filesystem calls only. Zero
// bytes denotes a metadata operation. A nil observer leaves files unwrapped.
type IOObserver func(elapsed time.Duration, bytes int)

type sourceFile interface {
	fs.File
	io.ReaderAt
}

type observedFile struct {
	*os.File
	observe IOObserver
}

func (o IOObserver) OpenFile(path string) (sourceFile, error) {
	var start time.Time
	if o != nil {
		start = time.Now()
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return f, nil
	}
	o(time.Since(start), 0)
	return &observedFile{f, o}, nil
}

// Open implements the same filesystem contract as rardecode's default,
// including absolute paths, seeking and opening subsequent volumes.
func (o IOObserver) Open(path string) (fs.File, error) {
	return o.OpenFile(path)
}

func (f *observedFile) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := f.File.Read(p)
	if n > 0 {
		f.observe(time.Since(start), n)
	}
	return n, err
}

func (f *observedFile) ReadAt(p []byte, off int64) (int, error) {
	start := time.Now()
	n, err := f.File.ReadAt(p, off)
	if n > 0 {
		f.observe(time.Since(start), n)
	}
	return n, err
}
