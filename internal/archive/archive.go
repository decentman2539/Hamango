// Package archive identifies and orders readable pages inside CBZ files.
package archive

import (
	"archive/zip"
	"errors"
	"io"
	"path"
	"path/filepath"
	"sort"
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
	if strings.HasPrefix(path.Base(name), "._") || strings.Contains("/"+name, "/__MACOSX/") {
		return
	}
	file := member{name, open}
	if ImageType(name) != "" {
		v.Pages = append(v.Pages, file)
	}
	if v.metadata == nil && strings.EqualFold(path.Base(name), "ComicInfo.xml") {
		v.metadata = &file
	}
}

// AnalysisVersion changes when a cached page count, order or archive metadata can change.
const AnalysisVersion = 5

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

func isPageNumber(name string) bool {
	stem := strings.TrimSuffix(name, path.Ext(name))
	_, rest := splitDigits(stem)
	return stem != "" && rest == ""
}

// Compare digit runs by magnitude without converting them to machine integers.
func naturalCompare(a, b string) int {
	originalA, originalB := a, b
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			var left, right string
			left, a = splitDigits(a)
			right, b = splitDigits(b)
			if len(left) != len(right) {
				return len(left) - len(right)
			}
			if cmp := strings.Compare(left, right); cmp != 0 {
				return cmp
			}
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(originalA, originalB)
}

func splitDigits(name string) (digits, rest string) {
	end := 0
	for end < len(name) && name[end] >= '0' && name[end] <= '9' {
		end++
	}
	return strings.TrimLeft(name[:end], "0"), name[end:]
}

func Open(filename string) (*Volume, error) {
	v := new(Volume)
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".cbr", ".rar":
		if err := v.loadRAR(filename); err != nil {
			return nil, err
		}
	case ".epub":
		return openEPUB(filename, 0)
	default:
		z, err := zip.OpenReader(filename)
		if err != nil {
			return nil, err
		}
		v.closer = z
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
		dirA, a := path.Split(a)
		dirB, b := path.Split(b)
		if dirA != dirB {
			return naturalCompare(dirA, dirB) < 0
		}
		if numberA, numberB := isPageNumber(a), isPageNumber(b); numberA != numberB {
			return numberA
		}
		return naturalCompare(a, b) < 0
	})
	return v, nil
}
