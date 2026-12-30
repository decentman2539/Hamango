package archive

import (
	"crypto/md5"
	"encoding/hex"
	"hash"
	"io"
	"os"
)

// The first two KOReader samples are adjacent. Both the random-access
// and sequential paths must use the same windows, including partial tails.
var koWindows = [...]struct{ offset, size int64 }{
	{0, 2048}, {4096, 1024}, {16384, 1024}, {65536, 1024}, {262144, 1024},
	{1048576, 1024}, {4194304, 1024}, {16777216, 1024}, {67108864, 1024},
	{268435456, 1024}, {1073741824, 1024},
}

// KOReaderSamples collects a document ID alongside a full sequential hash.
type KOReaderSamples struct {
	md5    hash.Hash
	offset int64
	next   int
}

func (s *KOReaderSamples) Add(p []byte) {
	end := s.offset + int64(len(p))
	for s.next < len(koWindows) {
		w := koWindows[s.next]
		if w.offset >= end {
			break
		}
		if s.md5 == nil {
			s.md5 = md5.New()
		}
		s.md5.Write(p[max(w.offset-s.offset, 0) : min(w.offset+w.size, end)-s.offset])
		if end < w.offset+w.size {
			break
		}
		s.next++
	}
	s.offset = end
}

func (s *KOReaderSamples) DocumentID() string {
	if s.md5 == nil {
		s.md5 = md5.New()
	}
	return hex.EncodeToString(s.md5.Sum(nil))
}

// KOReaderDocumentID samples the same 1 KiB windows as KOReader's partialMD5.
func KOReaderDocumentID(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return documentID(file, nil)
}

// Include the raw samples in a catalog fingerprint without a second read.
func documentID(file io.ReaderAt, fingerprint hash.Hash) (string, error) {
	digest := md5.New()
	var sample [2048]byte
	for _, w := range koWindows {
		n, err := file.ReadAt(sample[:w.size], w.offset)
		digest.Write(sample[:n])
		if fingerprint != nil {
			fingerprint.Write(sample[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
