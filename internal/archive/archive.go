// Package archive identifies and orders readable pages inside CBZ files.
package archive

import (
	"archive/zip"
	"errors"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type member struct {
	Name string
	Open func() (io.ReadCloser, error)
}
type Volume struct {
	bookInfo  ComicInfo
	EPUBCover func() (io.ReadCloser, error)
	closer    io.Closer
	metadata  *member
	Pages     []member
}

func (v *Volume) Close() error {
	if v.closer != nil {
		return v.closer.Close()
	}
	return nil
}
func (v *Volume) add(name string, open func() (io.ReadCloser, error)) {
	file := member{name, open}
	if ImageType(name) != "" {
		v.Pages = append(v.Pages, file)
	}
	if v.metadata == nil && strings.EqualFold(path.Base(name), "ComicInfo.xml") {
		v.metadata = &file
	}
}

// AnalysisVersion changes when a cached page count, order or archive metadata can change.
const AnalysisVersion = 3

func ImageType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	default:
		return ""
	}
}

func pageNumber(name string) (uint64, error) {
	base := path.Base(name)
	return strconv.ParseUint(strings.TrimSuffix(base, path.Ext(base)), 10, 64)
}

func Open(filename string) (*Volume, error) {
	v := new(Volume)
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".cbr", ".rar":
		if err := v.loadRAR(filename); err != nil {
			return nil, err
		}
	default:
		z, err := zip.OpenReader(filename)
		if err != nil {
			return nil, err
		}
		v.closer = z
		if strings.EqualFold(filepath.Ext(filename), ".epub") {
			if err := v.loadEPUB(z.File); err != nil {
				v.Close()
				return nil, err
			}
			return v, nil
		}
		for _, f := range z.File {
			if !f.FileInfo().IsDir() {
				v.add(f.Name, f.Open)
			}
		}
	}
	if len(v.Pages) == 0 {
		v.Close()
		return nil, errors.New("archive contains no readable pages")
	}
	sort.SliceStable(v.Pages, func(i, j int) bool {
		a, b := v.Pages[i].Name, v.Pages[j].Name
		x, ex := pageNumber(a)
		y, ey := pageNumber(b)
		if ex == nil && ey == nil && x != y {
			return x < y
		}
		if (ex == nil) != (ey == nil) {
			return ex == nil
		}
		return a < b
	})
	return v, nil
}
