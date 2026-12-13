package archive

import (
	"io"

	"github.com/nwaples/rardecode/v2"
)

const rarDictionary = 64 << 20

type rarMember struct {
	memberSource
	size   uint64
	window int64
}

// PreviewBytes includes the dictionary needed before the first pixel can be
// read. Keep ImageBytes ZIP-only so RAR originals still bypass transcoding.
func (m member) PreviewBytes() (size uint64, window int64) {
	if f, ok := m.memberSource.(rarMember); ok {
		return f.size, f.window
	}
	return m.ImageBytes(), 0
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
		source := rarMember{memberSource: file, window: rarDictionary}
		if !file.UnKnownSize && file.UnPackedSize > 0 {
			source.size = uint64(file.UnPackedSize)
			// rardecode bounds a fresh dictionary by the unpacked length
			// with a 256 KiB floor. Solid entries replay earlier files.
			if !file.Solid {
				source.window = min(rarDictionary, max(256<<10, file.UnPackedSize))
			}
		}
		if file.Solid {
			source.memberSource = openFunc(func() (io.ReadCloser, error) {
				stream, err := rardecode.OpenReader(path, dictionary)
				if err != nil {
					return nil, err
				}
				for i := 0; i <= index; i++ {
					if _, err = stream.Next(); err != nil {
						stream.Close()
						return nil, err
					}
				}
				return stream, nil
			})
		}
		v.add(file.Name, source)
	}
	return nil
}
