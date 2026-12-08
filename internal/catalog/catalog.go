// Package catalog indexes the local sample library at startup.
package catalog

import (
	"crypto/sha256"
	"fmt"
	"mangagopher/internal/archive"
	"os"
	"path/filepath"
	"strings"
)

type Book struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Pages int    `json:"pages"`
	Path  string `json:"-"`
}
type Library struct {
	Books []Book
	ByID  map[string]Book
}

func Load(dir string) (*Library, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	lib := &Library{Books: []Book{}, ByID: make(map[string]Book)}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".cbz") {
			continue
		}
		path := filepath.Join(dir, name)
		volume, err := archive.Open(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		book := Book{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(name))), Title: strings.TrimSuffix(name, filepath.Ext(name)), Pages: len(volume.Pages), Path: path}
		volume.Close()
		lib.Books = append(lib.Books, book)
		lib.ByID[book.ID] = book
	}
	return lib, nil
}
