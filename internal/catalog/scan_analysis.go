package catalog

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

// One analyzer and digest buffer per scan, shared by streamed and complete walks.
type scanAnalysis struct {
	observe                    archive.IOObserver
	readBytes                  int64
	externalPDFs               int
	ctx                        context.Context
	lib                        *Library
	report                     *scan.Report
	retryFailed, force, scoped bool
	previous                   map[volumePath]int
	restoreID                  string
	excluded                   map[volumePath]string
	invalidZIP                 map[string]scan.File
	digester                   archiveDigester
	digests                    map[string]archiveIDs
	deferred                   int
	skippedMetadata            map[volumePath]bool
}

// Scans and manual reanalysis use the same bounded read. A nil digester
// requests metadata only or indicates that a hard link supplied the IDs.
func (lib *Library) analyzeArchive(ctx context.Context, observe archive.IOObserver, path string, size int64, digester *archiveDigester, completeMetadata bool) (archive.Analysis, archiveIDs, slog.Attr, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return archive.Analysis{}, archiveIDs{}, slog.Attr{}, err
	}
	release, err := lib.acquireBackgroundRead(ctx)
	if err != nil {
		return archive.Analysis{}, archiveIDs{}, slog.Attr{}, err
	}
	defer release()
	if digester != nil {
		digester.observe = observe
	}
	var result archive.Analysis
	var ids archiveIDs
	if digester != nil && fastIdentity(path, size) {
		result, ids.digest, ids.documentID, err = observe.AnalyzeFastIdentity(ctx, path, size)
		if err == nil && completeMetadata {
			result.CompleteMetadata()
		}
	} else if digester != nil && size <= digestBlock && archive.IsComicZIP(path) {
		result, ids, err = digester.analyzeSmallZIP(path, size)
	} else {
		result, err = observe.AnalyzeContext(ctx, path)
	}
	analyze := obs.Elapsed("analyze_ms", started)
	if err == nil && digester != nil && ids.digest == "" {
		ids, err = digester.identify(ctx, path, size)
	}
	return result, ids, analyze, err
}

func (a *scanAnalysis) read(source Source, file scan.File, deferNew bool) (Book, bool) {
	const maxCachedDigests = 4096
	lib, report := a.lib, a.report
	fileStart := time.Now()
	fileRef := func(relative string) slog.Attr {
		hash := sha256.Sum256([]byte(relative))
		return slog.String("file_ref", fmt.Sprintf("%x", hash[:8]))
	}
	addWarning := func(relative string, err error) {
		// Check the download marker even for a cached invalid ZIP. It may
		// disappear independently of the archive's file version.
		if errors.Is(err, zip.ErrFormat) {
			if marker, statErr := os.Lstat(filepath.Join(source.Path, relative) + ".aria2"); statErr == nil && marker.Mode().IsRegular() {
				err = errors.New("ZIP 无法读取，检测到 .aria2 文件，请确认下载完成后重试")
			}
		}
		report.Errors = append(report.Errors, fmt.Sprintf("[%s] %s: %v", source.Name, relative, err))
	}
	reportFileError := func(relative string, err error) {
		obs.Event(context.Background(), "scan.file_error", fileStart, err,
			slog.String("run_id", report.RunID), slog.String("library_id", source.ID), fileRef(relative))
		addWarning(relative, err)
	}
	index, exists := a.previous[volumePath{source.ID, file.Relative}]
	var book Book
	if exists {
		book = lib.books[index]
	}
	id := book.ID
	if a.restoreID != "" && a.excluded[volumePath{source.ID, file.Relative}] == a.restoreID {
		id = a.restoreID
	}
	path := filepath.Join(source.Path, file.Relative)
	file.Modified = file.Modified.UTC()
	previous, wasInvalid := lib.invalidZIP[path]
	unchangedInvalid := wasInvalid && previous == file
	if unchangedInvalid && !a.retryFailed {
		a.invalidZIP[path] = file
		reportFileError(file.Relative, zip.ErrFormat)
		return Book{}, false
	}
	reason := ""
	switch {
	case unchangedInvalid:
		reason = "retry"
	case !exists:
		reason = "unindexed"
	case book.version != file || book.Path != path:
		reason = "changed"
	case book.analysisVersion != archive.AnalysisVersion(path):
		reason = "analyzer"
	case a.force:
		reason = "forced"
	case a.retryFailed && book.metadataWarning != "":
		reason = "retry"
	}
	if reason != "" {
		report.OpenReasons[reason]++
		report.Opened++
		openStart := time.Now()
		cached := a.digests[file.Stamp]
		var digester *archiveDigester
		// A cached RAR identity still needs the bounded metadata path, including
		// RAR archives with a misleading .cbz extension.
		if (cached.digest == "" && (!deferNew || exists || fastIdentity(path, file.Size))) || strings.HasPrefix(cached.digest, "rar1:") {
			digester = &a.digester
		}
		if archive.IsPDF(path) {
			a.externalPDFs++
		}
		before := a.readBytes
		analysis, ids, analyze, err := lib.analyzeArchive(a.ctx, a.observe, path, file.Size, digester, a.force || reason == "retry")
		if a.ctx.Err() != nil {
			return Book{}, false
		}
		if cached.digest != "" {
			ids = cached
		}
		infoAfter, statErr := os.Stat(path)
		unstable := statErr != nil || infoAfter.Size() != file.Size || !infoAfter.ModTime().Equal(file.Modified) || archive.FileVersion(infoAfter) != file.Stamp
		if unstable {
			err = errors.New("分析期间文件发生变化，请重新扫描")
			if statErr != nil {
				err = statErr
			}
		}
		obs.Measure(context.Background(), "scan.archive", openStart, err,
			slog.String("run_id", report.RunID), slog.String("library_id", source.ID), fileRef(file.Relative),
			slog.String("reason", reason), slog.Int("pages", analysis.Pages), slog.Int64("file_bytes", file.Size), slog.Int64("read_bytes", a.readBytes-before),
			slog.Bool("zip_fingerprint", strings.HasPrefix(ids.digest, "zip1:")), slog.Bool("fast_fingerprint", hasFastFingerprint(ids.digest)),
			slog.Bool("metadata_deferred", analysis.MetadataDeferred()), slog.Bool("external_pdf", archive.IsPDF(path)), analyze)
		if err != nil {
			if errors.Is(err, zip.ErrFormat) {
				a.invalidZIP[path] = file
			} else if a.scoped && (unstable || errors.Is(err, fs.ErrPermission) || errors.Is(err, exec.ErrNotFound)) {
				report.RetryPaths = append(report.RetryPaths, file.Relative)
			}
			addWarning(file.Relative, err)
			if exists && (unstable || errors.Is(err, fs.ErrPermission) || errors.Is(err, exec.ErrNotFound)) {
				// Retain the last readable version so the next scan retries analysis.
				return book, true
			}
			return Book{}, false
		}

		// Publish only after verifying this path still refers to the scanned file.
		if ids.digest == "" {
			a.deferred++
		} else if file.Stamp != "" && len(a.digests) < maxCachedDigests {
			a.digests[file.Stamp] = ids
		}
		name := filepath.Base(path)
		title := strings.TrimSuffix(name, filepath.Ext(name))
		series := filepath.Base(filepath.Dir(file.Relative))
		if series == "." {
			series = title
		}
		info, metadataErr := analysis.Metadata, analysis.MetadataError
		if analysis.MetadataDeferred() && a.previous != nil {
			if a.skippedMetadata == nil {
				a.skippedMetadata = make(map[volumePath]bool)
			}
			a.skippedMetadata[volumePath{source.ID, file.Relative}] = true
		}

		book = Book{ArchiveMetadata: archiveDefaults(info, title), LibraryID: source.ID, Source: file.Relative, Bytes: file.Size, Modified: file.Modified.Format(time.RFC3339Nano), ID: id, Series: series, Path: path, Pages: analysis.Pages, digest: ids.digest, documentID: ids.documentID, analysisVersion: archive.AnalysisVersion(path), version: file}
		if metadataErr != nil {
			book.metadataWarning = metadataErr.Error()
		}
	}
	if book.metadataWarning != "" {
		reportFileError(file.Relative, errors.New(book.metadataWarning))
	}
	if reason == "" && book.documentID == "" && book.digest != "" {
		release, err := lib.acquireBackgroundRead(a.ctx)
		if err != nil {
			reportFileError(file.Relative, err)
			return book, true
		}
		hash, err := archive.KOReaderDocumentID(path)
		release()
		if err != nil {
			reportFileError(file.Relative, err)
		} else {
			book.documentID = hash
		}
	}
	return book, true
}

// A deferred ComicInfo entry is not a deletion. Wait until moves have
// been resolved and the compared digests still use the same format.
func (a *scanAnalysis) reuseDeferredMetadata(books []Book) {
	if len(a.skippedMetadata) == 0 {
		return
	}
	for i := range books {
		b := &books[i]
		if !a.skippedMetadata[volumePath{b.LibraryID, b.Source}] {
			continue
		}
		slot, ok := a.lib.byID[b.ID]
		if !ok || a.lib.books[slot].digest != b.digest {
			continue
		}
		old := &a.lib.books[slot]
		info := old.ArchiveMetadata
		// Preserve raw metadata, not an edited title. Generated titles
		// should follow the new filename.
		name := filepath.Base(old.Source)
		if info.Title == strings.TrimSuffix(name, filepath.Ext(name)) {
			info.Title = b.ArchiveMetadata.Title
		}
		b.ArchiveMetadata = info
		b.metadataWarning = old.metadataWarning
		b.apply(b.Edits)
	}
}

// No historical ID is available in a new library. Each published batch is
// independent, including identical copies. A failed batch never becomes visible.
func (a *scanAnalysis) importFresh(source Source, update func(scan.Progress)) error {
	lib, r := a.lib, a.report
	started := time.Now()
	progress := scan.Progress{Phase: "archives", LibraryName: source.Name}
	// Grow batches geometrically, with a time bound between successive
	// archives on slow mounts. Keep commits bounded so WAL writes do not
	// stall concurrent interactive progress or login writes.
	const maxBatch = 512
	last := started
	var books []Book
	publishedPending := 0
	flush := func() error {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		if len(books) == 0 {
			return nil
		}
		if err := lib.recordDiscoveries(books, nil, scanCommit{runID: r.RunID}); err != nil {
			return err
		}
		r.ImageIDs = append(r.ImageIDs, lib.publishDelta(books, nil, nil)...)
		publishedPending = a.deferred
		r.Books += len(books)
		progress.Published = r.Books
		update(progress)
		books = books[:0]
		last = time.Now()
		return nil
	}
	limit := 1
	var batchFailed bool
	count, err := lib.Scanner.WithContext(a.ctx).WalkBatches(source.Path, func(files []scan.File) error {
		progress.Discovered += len(files)
		for _, f := range files {
			if err := a.ctx.Err(); err != nil {
				return err
			}
			update(progress)
			// Hash tiny files while still hot. A large new volume should
			// become readable without a sequential read of the whole file.
			b, ok := a.read(source, f, f.Size >= 1<<20)
			progress.Processed++
			if ok {
				id, err := newVolumeID()
				if err != nil {
					batchFailed = true
					return err
				}
				b.ID = id
				b.apply(MetadataEdit{})
				books = append(books, b)
			}
			if len(books) >= limit || len(books) > 0 && time.Since(last) >= time.Second {
				if err := flush(); err != nil {
					batchFailed = true
					return err
				}
				// Checkpoints at 1, 64, 128, 256, ... then bounded batches.
				limit = min(maxBatch, max(64, 2*r.Books)-r.Books)
				if cap(books) < limit {
					books = make([]Book, 0, limit)
				}
			}
		}
		return nil
	})
	r.Directories = count
	r.WalkFailed = err != nil && !batchFailed && a.ctx.Err() == nil
	if err == nil {
		err = flush()
	}
	obs.Event(context.Background(), "scan.walk", started, err, slog.String("run_id", r.RunID), slog.String("library_id", source.ID), slog.Int("directories", count), slog.Int("files", progress.Discovered), slog.Bool("streaming", true))
	if publishedPending > 0 {
		obs.Event(context.Background(), "scan.deferred", started, nil, slog.String("run_id", r.RunID), slog.String("library_id", source.ID), slog.Int("pending", publishedPending))
		lib.wakeDigests()
	}
	return err
}
