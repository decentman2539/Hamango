// Package scan discovers supported files without opening their archives.
package scan

import (
	"fmt"
	"io/fs"
	"mangagopher/internal/archive"
	"os"
	"path/filepath"
	"time"
)

type File struct {
	Relative string
	Size     int64
	Modified time.Time
	Stamp    string
}

func Files(root string) ([]File, int, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, 0, err
	}
	if !info.IsDir() {
		return nil, 0, fmt.Errorf("书库路径不是目录: %s", root)
	}
	var files []File
	directories := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && archive.FilesystemMetadata(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			directories++
			return nil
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
		files = append(files, File{filepath.ToSlash(relative), info.Size(), info.ModTime(), FileVersion(info)})
		return nil
	})
	return files, directories, err
}
