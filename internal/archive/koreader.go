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
	var sample [1024]byte
	for _, offset := range [...]int64{0, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864, 268435456, 1073741824} {
		n, err := file.ReadAt(sample[:], offset)
		digest.Write(sample[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
