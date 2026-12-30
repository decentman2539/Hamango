// Package scan discovers supported files without opening their archives.
package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"hamango/internal/archive"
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

const (
	// MaxWorkers bounds concurrent filesystem metadata calls on large batches.
	MaxWorkers    = 16
	statBatchSize = 256
)

// Walker reads the current concurrency cap at each metadata batch.
type Walker struct {
	ctx       context.Context
	Limit     func() int
	ObserveIO archive.IOObserver
}

// WithContext returns a copy for one walk. Background callers can use the zero value.
func (w Walker) WithContext(ctx context.Context) Walker { w.ctx = ctx; return w }
func (w Walker) err() error {
	if w.ctx == nil {
		return nil
	}
	return w.ctx.Err()
}

func FilesInDirectory(root, directory string, previousCount int) ([]File, int, error) {
	return Walker{}.FilesInDirectory(root, directory, previousCount)
}

func validateScanPath(name string) error {
	local := filepath.FromSlash(name)
	if !fs.ValidPath(name) || !filepath.IsLocal(local) || filepath.ToSlash(local) != name {
		return fmt.Errorf("无效的扫描目录: %q", name)
	}
	for rest := name; rest != ""; {
		component, tail, _ := strings.Cut(rest, "/")
		if archive.FilesystemMetadata(component) {
			return fmt.Errorf("目录属于文件系统元数据: %s", name)
		}
		rest = tail
	}
	return nil
}

func resolveRoot(root string) (string, fs.FileInfo, error) {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Lstat(base)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("书库路径不是目录: %s", base)
	}
	return base, info, nil
}

// FilesInDirectory discovers a subtree and returns paths relative to the library.
func (w Walker) FilesInDirectory(root, directory string, previousCount int) ([]File, int, error) {
	if err := validateScanPath(directory); err != nil {
		return nil, 0, err
	}
	start, info, err := resolveRoot(root)
	if err != nil {
		return nil, 0, err
	}
	if directory != "." {
		start, info, err = statChild(start, directory, nil)
		if errors.Is(err, fs.ErrInvalid) {
			return nil, 0, fmt.Errorf("扫描目录经过符号链接: %s", directory)
		}
		if err != nil {
			return nil, 0, err
		}
		if !info.IsDir() {
			return nil, 0, fmt.Errorf("扫描路径不是目录: %s", directory)
		}
	}
	// Leave room for the usual incremental scan after a few volumes arrive.
	files := make([]File, 0, previousCount+min(24, previousCount))
	return w.walk(start, directory, files, nil)
}

// WalkBatches hands a new library's first file to the caller immediately.
// Subsequent batches borrow the same slice until visit returns. Only fresh
// imports may publish a prefix: reconciliation needs the complete listing.
func (w Walker) WalkBatches(root string, visit func([]File) error) (int, error) {
	if visit == nil {
		return 0, fs.ErrInvalid
	}
	start, _, err := resolveRoot(root)
	if err != nil {
		return 0, err
	}
	_, count, err := w.walk(start, ".", make([]File, 0, statBatchSize), visit)
	return count, err
}

type checkedDir struct {
	info   fs.FileInfo // nil if this parent was already gone
	reused bool
}

func statNoLink(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, fs.ErrInvalid
	}
	return info, err
}

// statChild checks every component below a resolved root without following
// links. For a batch (dirs != nil), a nil FileInfo on success defers the
// leaf lookup to the worker pool. Only defer under parents that the caller
// revalidates at the end; check one-off paths immediately.
func statChild(root, relative string, dirs map[string]checkedDir) (string, fs.FileInfo, error) {
	full := filepath.Join(root, filepath.FromSlash(relative))
	deferLeaf := dirs != nil
	for {
		_, rest, more := strings.Cut(relative, "/")
		if !more {
			if deferLeaf {
				return full, nil, nil
			}
			info, err := statNoLink(full)
			return full, info, err
		}
		relative = rest
		// The validated relative path is already clean. Its native form
		// has the same byte length; take prefixes instead of joining again.
		current := full[:len(full)-len(rest)-1]
		if dir, ok := dirs[current]; ok {
			if !dir.reused {
				dir.reused = true
				dirs[current] = dir
			}
			if dir.info == nil {
				return "", nil, fs.ErrNotExist
			}
			continue
		}
		deferLeaf = false
		info, err := statNoLink(current)
		if err != nil {
			if dirs != nil && errors.Is(err, fs.ErrNotExist) {
				dirs[current] = checkedDir{}
			}
			return "", nil, err
		}
		if dirs != nil && info.IsDir() {
			dirs[current] = checkedDir{info: info}
		}
	}
}

// walk appends a validated subtree. ReadDir supplies the same sibling order
// as WalkDir. Keep the library-relative prefix as we descend so leaves don't
// need an absolute Join followed by a Rel to undo it.
func (w Walker) walk(start, directory string, files []File, batch func([]File) error) ([]File, int, error) {
	var pending [statBatchSize]fs.DirEntry
	n := 0
	limit := len(pending)
	if batch != nil {
		limit = 1
	}
	flush := func() error {
		if n == 0 {
			return nil
		}
		if err := w.statFiles(files[len(files)-n:], pending[:n]); err != nil {
			return err
		}
		n = 0
		if batch != nil {
			if err := batch(files); err != nil {
				return err
			}
			files = files[:0]
			limit = len(pending)
		}
		return nil
	}
	directories := 0
	var visit func(string, string) error
	visit = func(dir, prefix string) error {
		if err := w.err(); err != nil {
			return err
		}
		directories++
		var entries []fs.DirEntry
		var err error
		if w.ObserveIO != nil {
			start := time.Now()
			entries, err = os.ReadDir(dir)
			w.ObserveIO(time.Since(start), 0)
		} else {
			entries, err = os.ReadDir(dir)
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if archive.FilesystemMetadata(name) {
				continue
			}
			if entry.IsDir() {
				if err := visit(filepath.Join(dir, name), prefix+name+"/"); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() || !archive.Supported(name) {
				continue
			}
			files = append(files, File{Relative: prefix + name})
			pending[n] = entry
			n++
			if n == limit {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		return nil
	}
	prefix := ""
	if directory != "." {
		prefix = directory + "/"
	}
	err := visit(start, prefix)
	if err == nil {
		err = flush()
	}
	if err != nil {
		return nil, directories, err
	}
	return files, directories, nil
}

func fileFromInfo(relative string, info fs.FileInfo) File {
	return File{Relative: relative, Size: info.Size(), Modified: info.ModTime(), Stamp: archive.FileVersion(info)}
}

func (w Walker) statFiles(files []File, entries []fs.DirEntry) error {
	return w.statBatch(len(entries), func(i int) error {
		info, err := entries[i].Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("扫描期间文件类型发生变化: %s", files[i].Relative)
		}
		files[i] = fileFromInfo(files[i].Relative, info)
		return nil
	})
}

// Tree walks and event batches share one bound on concurrent metadata I/O.
func (w Walker) statBatch(n int, stat func(int) error) error {
	// On a 32-thread Unraid share, 16 workers matched the latency of 32
	// with less CPU. Small batches avoid spawning a worker per entry.
	workers := min(MaxWorkers, runtime.GOMAXPROCS(0), max(1, n/16))
	if w.Limit != nil {
		workers = min(workers, max(1, w.Limit()))
	}
	// Sample one lookup in eight, including the first in a small batch.
	// Timing every cached stat would add work to the hottest scan path.
	run := func(i int) error {
		for k := i * n / workers; k < (i+1)*n/workers; k++ {
			if err := w.err(); err != nil {
				return err
			}
			if w.ObserveIO != nil && k%8 == 0 {
				start := time.Now()
				if err := stat(k); err != nil {
					return err
				}
				w.ObserveIO(time.Since(start), 0)
			} else if err := stat(k); err != nil {
				return err
			}
		}
		return nil
	}
	if workers == 1 {
		return run(0)
	}
	var wg sync.WaitGroup
	var errs [MaxWorkers]error
	for i := 1; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = run(i)
		}()
	}
	errs[0] = run(0)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
