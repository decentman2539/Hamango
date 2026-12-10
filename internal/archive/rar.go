package archive

import (
	"io"

	"github.com/nwaples/rardecode/v2"
)

func (v *Volume) loadRAR(path string) error {
	dictionary := rardecode.MaxDictionarySize(64 << 20)
	files, err := rardecode.List(path, dictionary)
	if err != nil {
		return err
	}
	for index, file := range files {
		if !file.Mode().IsRegular() {
			continue
		}
		var source memberSource = file
		if file.Solid {
			source = openFunc(func() (io.ReadCloser, error) {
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
