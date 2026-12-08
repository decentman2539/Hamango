package archive

import (
	"crypto/md5"
	"encoding/hex"
	"io"
	"os"
)

// KOReaderDocumentID samples the same 1 KiB windows as KOReader's partialMD5.
func KOReaderDocumentID(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := md5.New()
	// The first two KOReader samples are adjacent. Read them together.
	var sample [2048]byte
	window := sample[:]
	for _, offset := range [...]int64{0, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864, 268435456, 1073741824} {
		n, err := file.ReadAt(window, offset)
		digest.Write(window[:n])
		window = sample[:1024]
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
