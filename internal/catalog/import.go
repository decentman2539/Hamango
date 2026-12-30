package catalog

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

var ErrInvalidImport = errors.New("无法读取卷册文件")

func (lib *Library) ImportVolume(ctx context.Context, library string, name string, body io.Reader) (Book, error) {
	return lib.importVolume(ctx, SeriesRef{LibraryID: library}, name, body)
}

var ErrImportSeriesDirectory = errors.New("系列没有唯一的独立目录，请从书库导入")

func (lib *Library) ImportSeriesVolume(ctx context.Context, ref SeriesRef, name string, body io.Reader) (Book, error) {
	if ref.Series == "" {
		return Book{}, ErrInvalidImport
	}
	return lib.importVolume(ctx, ref, name, body)
}

var ErrImportDestinationName = errors.New("目标文件名无效")

func serverDestinationName(source, stem string) (string, error) {
	if stem == "" {
		return filepath.Base(source), nil
	}
	name := stem + filepath.Ext(source)
	if stem == "." || stem == ".." || strings.ContainsAny(stem, "/\\\x00") || archive.FilesystemMetadata(name) {
		return "", ErrImportDestinationName
	}
	return name, nil
}

func (lib *Library) CopyServerVolume(ctx context.Context, ref SeriesRef, source, stem string) (Book, error) {
	if ref.Series == "" || !filepath.IsAbs(source) || !archive.Supported(source) {
		return Book{}, ErrInvalidImport
	}
	info, err := os.Stat(source)
	if err != nil || !info.Mode().IsRegular() {
		return Book{}, ErrInvalidImport
	}
	name, err := serverDestinationName(source, stem)
	if err != nil {
		return Book{}, err
	}
	file, err := os.Open(source)
	if err != nil {
		return Book{}, ErrInvalidImport
	}
	defer file.Close()
	return lib.ImportSeriesVolume(ctx, ref, name, file)
}

func (lib *Library) MoveServerVolume(ctx context.Context, ref SeriesRef, path, stem string) (Book, error) {
	path, info, err := inspectServerVolume(ref, path)
	if err != nil {
		return Book{}, err
	}
	name, err := serverDestinationName(path, stem)
	if err != nil {
		return Book{}, err
	}
	book, target, err := lib.publishServerMove(ctx, ref, path, name, info, "", "")
	if !errors.Is(err, syscall.EXDEV) {
		return book, err
	}
	stage, err := stageCrossFilesystemMove(ctx, path, target)
	if err != nil {
		return Book{}, err
	}
	defer os.Remove(stage)
	book, _, err = lib.publishServerMove(ctx, ref, path, name, info, stage, target)
	return book, err
}

var ErrHardlinkFilesystem = errors.New("硬链接要求源文件和目标系列位于同一文件系统")

func (lib *Library) LinkServerVolume(ctx context.Context, ref SeriesRef, path, stem string) (Book, error) {
	path, info, err := inspectServerVolume(ref, path)
	if err != nil {
		return Book{}, err
	}
	name, err := serverDestinationName(path, stem)
	if err != nil {
		return Book{}, err
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	source, directory, err := lib.importDestination(ctx, ref)
	if err != nil {
		return Book{}, err
	}
	if !unchangedServerVolume(path, info) {
		return Book{}, ErrInvalidImport
	}
	target := filepath.Join(directory, name)
	if err := os.Link(path, target); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return Book{}, ErrHardlinkFilesystem
		}
		return Book{}, err
	}
	book, err := lib.scanImportedVolume([]Source{source}, target, "")
	if err != nil {
		return Book{}, errors.Join(err, os.Remove(target))
	}
	return book, nil
}

func inspectServerVolume(ref SeriesRef, path string) (string, os.FileInfo, error) {
	if ref.Series == "" || !filepath.IsAbs(path) || !archive.Supported(path) || archive.FilesystemMetadata(filepath.Base(path)) {
		return "", nil, ErrInvalidImport
	}
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, ErrInvalidImport
	}
	analysis, err := archive.Analyze(path)
	if err != nil || analysis.Pages == 0 {
		return "", nil, ErrInvalidImport
	}
	return path, info, nil
}

func unchangedServerVolume(path string, before os.FileInfo) bool {
	current, err := os.Lstat(path)
	return err == nil && os.SameFile(before, current) && before.Size() == current.Size() && before.ModTime().Equal(current.ModTime())
}

func (lib *Library) publishServerMove(ctx context.Context, ref SeriesRef, path, name string, info os.FileInfo, stage, stagedTarget string) (Book, string, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Book{}, "", err
	}
	source, directory, err := lib.importDestination(ctx, ref)
	if err != nil {
		return Book{}, "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Book{}, "", err
	}
	sources, err := lib.Sources()
	if err != nil {
		return Book{}, "", err
	}
	scanSources := []Source{source}
	for _, other := range sources {
		if other.ID == source.ID {
			continue
		}
		root, err := filepath.EvalSymlinks(other.Path)
		if containsLibraryPath(other.Path, path) || (err == nil && containsLibraryPath(root, resolved)) {
			scanSources = append(scanSources, other)
			break
		}
	}
	if !unchangedServerVolume(path, info) {
		return Book{}, "", ErrInvalidImport
	}
	target := filepath.Join(directory, name)
	if stage != "" {
		if target != stagedTarget {
			return Book{}, "", ErrImportSeriesDirectory
		}
		book, err := lib.finishCrossFilesystemMove(scanSources, path, target, stage)
		return book, "", err
	}
	if err := os.Link(path, target); err != nil {
		return Book{}, target, err
	}
	if err := os.Remove(path); err != nil {
		return Book{}, "", errors.Join(err, os.Remove(target))
	}
	book, err := lib.scanImportedVolume(scanSources, target, path)
	if err == nil {
		return book, "", nil
	}
	// Keep the destination if the original name cannot be restored.
	if restoreErr := os.Link(target, path); restoreErr != nil {
		return Book{}, "", errors.Join(err, restoreErr)
	}
	return Book{}, "", errors.Join(err, os.Remove(target))
}

func stageCrossFilesystemMove(ctx context.Context, path, target string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return stageImport(ctx, target, file)
}

func stageImport(ctx context.Context, target string, body io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	stage, err := os.CreateTemp(filepath.Dir(target), "._import-*"+filepath.Ext(target))
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(stage, contextReader{ctx, body})
	if copyErr == nil {
		copyErr = ctx.Err()
	}
	if copyErr == nil {
		copyErr = stage.Sync()
	}
	if err := errors.Join(copyErr, stage.Close()); err != nil {
		return "", errors.Join(err, os.Remove(stage.Name()))
	}
	analysis, err := archive.Analyze(stage.Name())
	if err != nil || analysis.Pages == 0 {
		return "", errors.Join(ErrInvalidImport, os.Remove(stage.Name()))
	}
	return stage.Name(), nil
}

type contextReader struct {
	ctx  context.Context
	body io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.body.Read(p)
}

// finishCrossFilesystemMove requires scanMu.
func (lib *Library) finishCrossFilesystemMove(sources []Source, path, target, stage string) (Book, error) {
	backup, err := os.CreateTemp(filepath.Dir(path), "._move-*"+filepath.Ext(path))
	if err != nil {
		return Book{}, err
	}
	backupPath := backup.Name()
	if err := backup.Close(); err != nil {
		return Book{}, errors.Join(err, os.Remove(backupPath))
	}
	if err := os.Link(stage, target); err != nil {
		return Book{}, errors.Join(err, os.Remove(backupPath))
	}
	if err := os.Rename(path, backupPath); err != nil {
		return Book{}, errors.Join(err, os.Remove(backupPath), os.Remove(target))
	}
	book, err := lib.scanImportedVolume(sources, target, path)
	if err != nil {
		if restoreErr := os.Link(backupPath, path); restoreErr != nil {
			return Book{}, errors.Join(err, restoreErr)
		}
		return Book{}, errors.Join(err, os.Remove(backupPath), os.Remove(target))
	}
	if err := os.Remove(backupPath); err != nil {
		obs.Event(context.Background(), "import.cleanup", time.Now(), err)
	}
	return book, nil
}

func (lib *Library) importVolume(ctx context.Context, ref SeriesRef, name string, body io.Reader) (Book, error) {
	if archive.FilesystemMetadata(name) || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00") || !archive.Supported(name) {
		return Book{}, ErrInvalidImport
	}
	lib.scanMu.Lock()
	source, directory, err := lib.importDestination(ctx, ref)
	lib.scanMu.Unlock()
	if err != nil {
		return Book{}, err
	}
	target := filepath.Join(directory, name)
	if _, err := os.Lstat(target); err == nil {
		return Book{}, os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return Book{}, err
	}
	stage, err := stageImport(ctx, target, body)
	if err != nil {
		return Book{}, err
	}
	defer os.Remove(stage)
	if err := ctx.Err(); err != nil {
		return Book{}, err
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	current, destination, err := lib.importDestination(ctx, ref)
	if err != nil {
		return Book{}, err
	}
	if current.Path != source.Path || destination != directory {
		return Book{}, ErrImportSeriesDirectory
	}
	source = current
	if err := os.Link(stage, target); err != nil {
		return Book{}, err
	}
	if err := os.Remove(stage); err != nil {
		return Book{}, errors.Join(err, os.Remove(target))
	}
	book, err := lib.scanImportedVolume([]Source{source}, target, "")
	if err != nil {
		return Book{}, errors.Join(err, os.Remove(target))
	}
	return book, nil
}

// scanImportedVolume requires scanMu.
func (lib *Library) scanImportedVolume(sources []Source, target, removed string) (Book, error) {
	var imported Book
	validate := func(books []Book) error {
		for _, book := range books {
			if removed != "" && book.Path == removed {
				return errors.New("扫描未移除源卷册")
			}
			if book.LibraryID == sources[0].ID && book.Path == target {
				imported = book
			}
		}
		if imported.ID == "" {
			return sql.ErrNoRows
		}
		return nil
	}
	if _, err := lib.refresh(context.Background(), sources, false, false, true, &scanTarget{validate: validate}, nil); err != nil {
		return Book{}, err
	}
	book, _ := lib.lookup(imported.ID)
	return book, nil
}

// importDestination requires scanMu while inspecting the current series.
func (lib *Library) importDestination(ctx context.Context, ref SeriesRef) (Source, string, error) {
	library := ref.LibraryID
	var source Source
	source.ID = library
	if err := lib.db.QueryRowContext(ctx, "SELECT name,path FROM library_roots WHERE id=?", library).Scan(&source.Name, &source.Path); err != nil {
		return Source{}, "", err
	}
	directory := source.Path
	if ref.Series != "" {
		relative := ""
		for _, book := range lib.books {
			if book.LibraryID != library || book.Series != ref.Series {
				continue
			}
			parent := filepath.Dir(filepath.FromSlash(book.Source))
			if parent == "." || (relative != "" && relative != parent) {
				return Source{}, "", ErrImportSeriesDirectory
			}
			relative = parent
		}
		if relative == "" {
			return Source{}, "", sql.ErrNoRows
		}
		root, err := filepath.EvalSymlinks(source.Path)
		if err != nil {
			return Source{}, "", err
		}
		directory = filepath.Join(source.Path, relative)
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil || resolved != filepath.Join(root, relative) {
			return Source{}, "", ErrImportSeriesDirectory
		}
	}
	return source, directory, nil
}
