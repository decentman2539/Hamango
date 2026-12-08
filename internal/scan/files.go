// Package scan discovers supported files without opening their archives.
package scan

import (
	"io/fs"
	"mangagopher/internal/archive"
	"path/filepath"
	"time"
)

type File struct {
	Relative string
	Size     int64
	Modified time.Time
}

func Files(root string) ([]File, error) {
	var files []File
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if !archive.Supported(entry.Name()) {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, File{filepath.ToSlash(relative), info.Size(), info.ModTime()})
		return nil
	})
	return files, err
}
