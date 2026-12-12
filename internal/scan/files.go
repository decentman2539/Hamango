// Package scan discovers supported files without opening their archives.
package scan

import (
	"fmt"
	"io/fs"
	"mangagopher/internal/archive"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type File struct {
	Relative string
	Size     int64
	Modified time.Time
	Stamp    string
}

func Files(root string, previousCount int) ([]File, int, error) {
	return FilesInDirectory(root, ".", previousCount)
}

// FilesInDirectory discovers a subtree and returns paths relative to the library.
func FilesInDirectory(root, directory string, previousCount int) ([]File, int, error) {
	relative := filepath.FromSlash(directory)
	if !fs.ValidPath(directory) || !filepath.IsLocal(relative) || filepath.ToSlash(relative) != directory {
		return nil, 0, fmt.Errorf("无效的扫描目录: %q", directory)
	}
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
	start := root
	if directory != "." {
		for _, component := range strings.Split(directory, "/") {
			if archive.FilesystemMetadata(component) {
				return nil, 0, fmt.Errorf("目录属于文件系统元数据: %s", directory)
			}
		}
		start = filepath.Join(root, relative)
		resolved, err := filepath.EvalSymlinks(start)
		if err != nil {
			return nil, 0, err
		}
		if resolved != start {
			return nil, 0, fmt.Errorf("扫描目录经过符号链接: %s", directory)
		}
		info, err := os.Stat(start)
		if err != nil {
			return nil, 0, err
		}
		if !info.IsDir() {
			return nil, 0, fmt.Errorf("扫描路径不是目录: %s", directory)
		}
	}
	// Leave room for the usual incremental scan after a few volumes arrive.
	files := make([]File, 0, previousCount+min(24, previousCount))
	directories := 0
	err = filepath.WalkDir(start, func(path string, entry fs.DirEntry, err error) error {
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
		files = append(files, File{filepath.ToSlash(relative), info.Size(), info.ModTime(), archive.FileVersion(info)})
		return nil
	})
	return files, directories, err
}
