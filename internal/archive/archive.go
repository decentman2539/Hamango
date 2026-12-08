// Package archive identifies and orders readable pages inside CBZ files.
package archive

import (
	"archive/zip"
	"errors"
	"path"
	"sort"
	"strconv"
	"strings"
)

type Volume struct {
	*zip.ReadCloser
	Pages []*zip.File
}

// AnalysisVersion changes when a cached page count, order or archive metadata can change.
const AnalysisVersion = 2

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
	z, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	v := &Volume{ReadCloser: z}
	for _, f := range z.File {
		if !f.FileInfo().IsDir() && ImageType(f.Name) != "" {
			v.Pages = append(v.Pages, f)
		}
	}
	if len(v.Pages) == 0 {
		z.Close()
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
