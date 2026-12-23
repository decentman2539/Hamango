// Package scan discovers supported files without opening their archives.
package scan

import (
	"fmt"
	"hamango/internal/archive"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

// MaxWorkers bounds concurrent filesystem metadata calls on large batches.
const MaxWorkers = 16

// Walker reads the current concurrency cap at each metadata batch.
type Walker struct{ Limit func() int }

func FilesInDirectory(root, directory string, previousCount int) ([]File, int, error) {
	return Walker{}.FilesInDirectory(root, directory, previousCount)
}

// FilesInDirectory discovers a subtree and returns paths relative to the library.
func (w Walker) FilesInDirectory(root, directory string, previousCount int) ([]File, int, error) {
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
	var pending [256]fs.DirEntry
	n := 0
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
		files = append(files, File{Relative: filepath.ToSlash(relative)})
		pending[n] = entry
		n++
		if n == len(pending) {
			n = 0
			return w.statBatch(files[len(files)-len(pending):], pending[:])
		}
		return nil
	})
	if err == nil && n > 0 {
		err = w.statBatch(files[len(files)-n:], pending[:n])
	}
	if err != nil {
		return nil, directories, err
	}
	return files, directories, nil
}

// Keep WalkDir order and bound both pending entries and concurrent metadata I/O.
func (w Walker) statBatch(files []File, entries []fs.DirEntry) error {
	// On a 32-thread Unraid share, 16 workers matched the latency of 32
	// with less CPU. Small batches avoid spawning a worker per entry.
	workers := min(MaxWorkers, runtime.GOMAXPROCS(0), max(1, len(entries)/16))
	if w.Limit != nil {
		workers = min(workers, max(1, w.Limit()))
	}
	if workers == 1 {
		return statFiles(files, entries)
	}
	var wg sync.WaitGroup
	var errs [MaxWorkers]error
	for i := 1; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start, end := i*len(files)/workers, (i+1)*len(files)/workers
			errs[i] = statFiles(files[start:end], entries[start:end])
		}()
	}
	end := len(files) / workers
	errs[0] = statFiles(files[:end], entries[:end])
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func statFiles(files []File, entries []fs.DirEntry) error {
	for i, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("扫描期间文件类型发生变化: %s", files[i].Relative)
		}
		files[i].Size = info.Size()
		files[i].Modified = info.ModTime()
		files[i].Stamp = archive.FileVersion(info)
	}
	return nil
}
