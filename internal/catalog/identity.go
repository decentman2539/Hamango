package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

const identitySchema = `CREATE TABLE IF NOT EXISTS volume_identity (
 id TEXT PRIMARY KEY, library_id TEXT NOT NULL, source TEXT NOT NULL, digest TEXT NOT NULL, offline_bytes INTEGER NOT NULL DEFAULT 0, offline_doc TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS volume_identity_digest ON volume_identity(digest);
 CREATE INDEX IF NOT EXISTS volume_identity_source ON volume_identity(library_id,source);`

const identityInsert = "INSERT OR REPLACE INTO volume_identity(id,library_id,source,digest) VALUES"
const identityRow = "(?,?,?,?)"
const identityBatchSize = 64

var identityBatchSQL = identityInsert + strings.Repeat(identityRow+",", identityBatchSize-1) + identityRow

func (lib *Library) writeScanIdentities(tx *sql.Tx, books []Book) error {
	var args []any
	batch := scanWrite{query: identityBatchSQL}
	for i := range books {
		book := &books[i]
		if old, ok := lib.byID[book.ID]; ok && lib.books[old].digest == book.digest && lib.books[old].Source == book.Source {
			continue
		}
		if args == nil {
			args = make([]any, 0, identityBatchSize*4)
		}
		args = append(args, book.ID, book.LibraryID, book.Source, book.digest)
		if len(args) == cap(args) {
			if _, err := batch.exec(tx, args...); err != nil {
				return err
			}
			args = args[:0]
		}
	}
	if len(args) > 0 {
		rows := len(args) / 4
		query := identityBatchSQL[:len(identityInsert)+rows*(len(identityRow)+1)-1]
		if _, err := tx.Exec(query, args...); err != nil {
			return err
		}
	}
	return nil
}

type archiveIDs struct {
	digest, documentID string
}

// Reuse the two read buffers within a scan. Small volumes need only one.
type archiveDigester struct {
	first, next []byte
	observe     archive.IOObserver
}

const digestBlock = 512 << 10

func fastIdentity(path string, size int64) bool {
	return size > digestBlock && archive.Supported(path)
}

func hasFastFingerprint(digest string) bool {
	return strings.HasPrefix(digest, "zip1:") || strings.HasPrefix(digest, "rar1:") || strings.HasPrefix(digest, "pdf1:")
}

func (d *archiveDigester) buffer(size int64) []byte {
	// Leave room for EOF on small volumes, and grow geometrically.
	need := max(4096, 1+int(min(size, digestBlock-1)))
	if len(d.first) < need {
		d.first = make([]byte, min(digestBlock, max(need, 2*len(d.first))))
	}
	return d.first
}

// The caller rechecks the file version before publishing either result.
func (d *archiveDigester) analyzeSmallZIP(path string, size int64) (archive.Analysis, archiveIDs, error) {
	f, err := d.observe.OpenFile(path)
	if err != nil {
		return archive.Analysis{}, archiveIDs{}, err
	}
	data := d.buffer(size)[:size]
	_, err = io.ReadFull(f, data)
	f.Close()
	if err != nil {
		return archive.Analysis{}, archiveIDs{}, err
	}
	analysis, err := d.observe.AnalyzeZIPBytes(path, data)
	if err != nil {
		return analysis, archiveIDs{}, err
	}
	hash := sha256.Sum256(data)
	var samples archive.KOReaderSamples
	samples.Add(data)
	return analysis, archiveIDs{hex.EncodeToString(hash[:]), samples.DocumentID()}, nil
}

func (d *archiveDigester) identify(ctx context.Context, path string, size int64) (archiveIDs, error) {
	if err := ctx.Err(); err != nil {
		return archiveIDs{}, err
	}
	f, err := d.observe.OpenFile(path)
	if err != nil {
		return archiveIDs{}, err
	}
	defer f.Close()
	return d.identifyStream(ctx, f, size)
}

func (d *archiveDigester) identifyStream(ctx context.Context, src io.Reader, size int64) (archiveIDs, error) {
	f := &contextReader{ctx, src}
	h := sha256.New()
	var samples archive.KOReaderSamples
	hash := func(p []byte) {
		samples.Add(p)
		h.Write(p)
	}
	chunk := d.buffer(size)
	n, err := io.ReadFull(f, chunk)
	if err == nil {
		if d.next == nil {
			d.next = make([]byte, digestBlock)
		}
		// An unbuffered handoff means the previous slice is free for reuse
		// when the next send completes. Join before reusing the scan buffer.
		chunks := make(chan []byte)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for p := range chunks {
				hash(p)
			}
		}()
		for next := d.next; n > 0 && ctx.Err() == nil; {
			chunks <- chunk[:n]
			if err != nil {
				break
			}
			chunk, next = next, chunk
			n, err = io.ReadFull(f, chunk)
		}
		close(chunks)
		<-done
	} else {
		hash(chunk[:n])
	}
	if ctx.Err() != nil {
		return archiveIDs{}, ctx.Err()
	}
	if err != io.EOF && err != io.ErrUnexpectedEOF {
		return archiveIDs{}, err
	}
	return archiveIDs{hex.EncodeToString(h.Sum(nil)), samples.DocumentID()}, nil
}

type volumePath struct {
	library string
	source  string
}
type volumeContent struct {
	library string
	digest  string
}
type identityRecord struct {
	id     string
	path   volumePath
	digest string
}

func newVolumeID() (string, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(key[:]), nil
}

// Before fast fingerprints, large volumes used a full-file SHA. Only a missing
// or replaced legacy volume could have moved. Filter by exact size and KOReader
// document ID when known. A pre-upgrade offline row may have only a path,
// digest and discovery time. A rename normally preserves the original mtime;
// include those candidates and same-name restores even if timestamps changed.
// Only a unique full digest match can actually transfer a reader identity.
func (lib *Library) legacyMoves(ctx context.Context, books []Book, previous map[string]int, observe archive.IOObserver) (map[int]string, error) {
	type hint struct {
		library, document string
		size              int64
	}
	affected := make(map[string]bool)
	for i := range books {
		b := &books[i]
		if hasFastFingerprint(b.digest) {
			if old, ok := lib.byID[b.ID]; !ok || lib.books[old].digest != b.digest {
				affected[b.LibraryID] = true
			}
		}
	}
	if len(affected) == 0 {
		return nil, nil
	}
	retained := make(map[string]bool)
	for i := range books {
		b := &books[i]
		if len(b.digest) == 64 {
			retained[b.ID] = true
		}
	}
	candidates := make(map[hint]bool)
	unknownSizeNames := make(map[volumePath]bool)
	latestDiscovery := make(map[string]int64)
	legacy := make(map[volumeContent]bool)
	for id, i := range previous {
		b := &lib.books[i]
		if affected[b.LibraryID] && !retained[id] && len(b.digest) == 64 && fastIdentity(b.Source, b.Bytes) {
			candidates[hint{b.LibraryID, b.documentID, b.Bytes}] = true
			legacy[volumeContent{b.LibraryID, b.digest}] = true
		}
	}
	for library := range affected {
		rows, err := lib.db.QueryContext(ctx, `SELECT source,digest,offline_bytes,offline_doc,coalesce(d.added,0)
		 FROM volume_identity v LEFT JOIN discovery d ON d.book_id=v.id
		 WHERE library_id=? AND offline_bytes<>0
		 AND NOT EXISTS(SELECT 1 FROM removed_books WHERE book_id=v.id)`, library)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var source, digest, doc string
			var size, added int64
			if err := rows.Scan(&source, &digest, &size, &doc, &added); err != nil {
				rows.Close()
				return nil, err
			}
			if archive.Supported(source) {
				if size > 0 {
					candidates[hint{library: library, document: doc, size: size}] = true
				} else {
					unknownSizeNames[volumePath{library, filepath.Base(source)}] = true
					if added == 0 {
						// No timestamp to exclude a candidate in very old catalogs.
						added = math.MaxInt64
					}
					latestDiscovery[library] = max(latestDiscovery[library], added)
				}
				legacy[volumeContent{library, digest}] = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if len(legacy) == 0 {
		return nil, nil
	}
	upgrade := make(map[int]string)
	d := archiveDigester{observe: observe}
	for i := range books {
		b := &books[i]
		if !hasFastFingerprint(b.digest) {
			continue
		}
		if old, ok := lib.byID[b.ID]; ok && lib.books[old].digest == b.digest {
			continue
		}
		matchedHint := candidates[hint{b.LibraryID, b.documentID, b.Bytes}] ||
			candidates[hint{b.LibraryID, "", b.Bytes}] ||
			unknownSizeNames[volumePath{b.LibraryID, filepath.Base(b.Source)}] ||
			(latestDiscovery[b.LibraryID] > 0 && b.version.Modified.UnixMilli() <= latestDiscovery[b.LibraryID])
		if !matchedHint {
			continue
		}
		release, err := lib.acquireBackgroundRead(ctx)
		if err != nil {
			return nil, err
		}
		ids, err := d.identify(ctx, b.Path, b.Bytes)
		release()
		if err != nil {
			return nil, err
		}
		if _, err := b.CheckedStamp(); err != nil {
			return nil, err
		}
		if legacy[volumeContent{b.LibraryID, ids.digest}] {
			upgrade[i], b.digest = b.digest, ids.digest
		}
	}
	return upgrade, nil
}

// Reconcile the selected scan before publishing any path changes. Rows remain
// after a volume disappears, so a later scan can recover its reader state.
func (lib *Library) assignIdentities(books []Book, edits map[string]MetadataEdit, scope scanCommit) error {
	// A restored path with the same digest already carries its published ID.
	// Only consult offline volumes if at least one file needs matching.
	for i := range books {
		b := &books[i]
		index, exists := lib.byID[b.ID]
		if !exists || lib.books[index].digest != b.digest {
			return lib.matchVolumeIdentities(books, edits, scope, i)
		}
		b.Added = lib.books[index].Added
		b.SourceMetadata = lib.imported[b.ID]
		b.apply(edits[b.ID])
	}
	return nil
}

func (lib *Library) matchVolumeIdentities(books []Book, edits map[string]MetadataEdit, scope scanCommit, firstChanged int) error {
	query := "SELECT id,library_id,source,digest FROM volume_identity"
	var args []any
	// A duplicate elsewhere must not borrow a deliberately removed identity.
	filters := []string{"id NOT IN (SELECT book_id FROM removed_books)"}
	// A small change only needs history for its candidate contents. For a
	// bulk import use one scan instead of building an unbounded IN clause.
	const maxDigests = 64
	digests := make(map[string]bool)
	for i := firstChanged; i < len(books) && len(digests) <= maxDigests; i++ {
		book := &books[i]
		old, ok := lib.byID[book.ID]
		if !ok || lib.books[old].digest != book.digest {
			digests[book.digest] = true
		}
	}
	if len(digests) <= maxDigests {
		for digest := range digests {
			args = append(args, digest)
		}
		filters = append(filters, "digest IN ("+strings.TrimSuffix(strings.Repeat("?,", len(digests)), ",")+")")
	}
	query += " WHERE " + strings.Join(filters, " AND ")
	rows, err := lib.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var records []identityRecord
	type exact struct {
		path   volumePath
		digest string
	}
	same := map[exact][]string{}
	for rows.Next() {
		var r identityRecord
		if err := rows.Scan(&r.id, &r.path.library, &r.path.source, &r.digest); err != nil {
			return err
		}
		// Live volumes outside the scan already own their IDs. A copy
		// inside the scope cannot claim one as an offline move.
		if _, live := lib.byID[r.id]; live {
			if _, selected := scope.previous[r.id]; !selected {
				continue
			}
		}
		records = append(records, r)
		k := exact{r.path, r.digest}
		same[k] = append(same[k], r.id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	ids := make([]string, len(books))
	// Every staged volume reserves an ID. Size the map once so a small
	// change in a large library does not repeatedly grow the map.
	used := make(map[string]bool, len(books))

	assign := func(i int, id string) { ids[i] = id; used[id] = true }
	oldContent := map[volumeContent][]string{}
	newContent := map[volumeContent][]int{}
	for i := range books {
		b := &books[i]
		// New discoveries have no ID. A reserved ID is supplied only when
		// restoring the original path, even if the file was replaced in place.
		if old, exists := lib.byID[b.ID]; b.ID != "" && (!exists || lib.books[old].digest == b.digest) {
			assign(i, b.ID)
			continue
		}
		path := volumePath{b.LibraryID, b.Source}
		if matches := same[exact{path, b.digest}]; len(matches) == 1 && b.digest != "" {
			assign(i, matches[0])
			continue
		}
		if b.digest != "" {
			k := volumeContent{b.LibraryID, b.digest}
			newContent[k] = append(newContent[k], i)
		}
	}
	for _, r := range records {
		if !used[r.id] && r.digest != "" {
			k := volumeContent{r.path.library, r.digest}
			oldContent[k] = append(oldContent[k], r.id)
		}
	}
	for k, indices := range newContent {
		if old := oldContent[k]; len(old) == 1 && len(indices) == 1 {
			assign(indices[0], old[0])
		}
	}
	for i := range books {
		b := &books[i]
		if ids[i] == "" {
			id := b.ID
			if id == "" || used[id] {
				id, err = newVolumeID()
				if err != nil {
					return err
				}
			}
			assign(i, id)
		}
		b.ID = ids[i]
		if old, ok := lib.byID[b.ID]; ok {
			b.Added = lib.books[old].Added
		} else {
			b.Added = 0
		}
		b.SourceMetadata = lib.imported[b.ID]
		b.apply(edits[b.ID])
	}
	return nil
}

// A move can only match another identity in this library. Keep synchronous
// matching if any historical path is offline, replaced or needs reanalysis.
func (lib *Library) canDeferDigests(source Source, files []scan.File, previous map[volumePath]int, count int) (bool, error) {
	var addedBytes int64
	for _, file := range files {
		index, exists := previous[volumePath{source.ID, file.Relative}]
		if !exists {
			addedBytes += file.Size
			continue
		}
		b := &lib.books[index]
		file.Modified = file.Modified.UTC()
		if b.version != file || b.Path != filepath.Join(source.Path, file.Relative) || b.analysisVersion != archive.AnalysisVersion(b.Path) {
			return false, nil
		}
		count--
	}
	if count != 0 || addedBytes < 64<<20 {
		return false, nil
	}
	var offline bool
	err := lib.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM volume_identity v
		WHERE v.library_id=? AND NOT EXISTS(SELECT 1 FROM shelf s WHERE s.id=v.id))`, source.ID).Scan(&offline)
	return !offline, err
}

// The shelf, not the channel, records unfinished work. A wake delivered
// during a pass schedules another snapshot, even if that pass failed.
func (lib *Library) wakeDigests() {
	select {
	case lib.digestWake <- struct{}{}:
	default:
	}
}

// RunDigests is the server's single consumer. Recheck on startup and after
// publication; individual failures wait for the next wake or restart.
func (lib *Library) RunDigests(ctx context.Context) {
	lib.wakeDigests()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-lib.digestWake:
			lib.BackfillDigests(ctx)
		}
	}
}

// Recheck the snapshot after both waits. LinkKey only finds candidates;
// require the full nonempty version and still check the path before saving.
func (lib *Library) pendingDigest(id string) (Book, archiveIDs) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	b, ok := lib.lookup(id)
	if !ok || b.digest != "" {
		return Book{}, archiveIDs{}
	}
	if stamp := b.version.Stamp; stamp != "" {
		for _, other := range lib.links.shared[archive.LinkKey(stamp)] {
			candidate := &lib.books[lib.byID[other]]
			if candidate.version.Stamp == stamp && candidate.digest != "" && candidate.documentID != "" {
				return b, archiveIDs{candidate.digest, candidate.documentID}
			}
		}
	}
	return b, archiveIDs{}
}

// BackfillDigests upgrades cached volumes individually. Hash outside the scan
// lock so that a large file cannot stall a reader or a foreground scan.
func (lib *Library) BackfillDigests(ctx context.Context) (result error) {
	started := time.Now()
	lib.mu.RLock()
	var pending []string
	for i := range lib.books {
		if lib.books[i].digest == "" {
			pending = append(pending, lib.books[i].ID)
		}
	}
	lib.mu.RUnlock()
	var checked, failed int
	var bytes int64
	progress := func(event string, err error) {
		obs.Event(ctx, event, started, err, slog.Int("total", len(pending)), slog.Int("checked", checked),
			slog.Int("failed", failed), slog.Int64("bytes", bytes))
	}
	defer func() {
		// Coalesce the entire backfill into one index refresh. The matcher can
		// keep sampling while the digester is still traversing large files.
		if checked > failed {
			lib.mu.Lock()
			lib.booksChanged("")
			lib.mu.Unlock()
		}
		progress("catalog.digests", result)
	}()
	last := started
	var firstErr error
	digester := archiveDigester{observe: lib.Scanner.ObserveIO}
	for _, id := range pending {
		releaseBook, err := lib.AcquireBackgroundBook(ctx, id)
		if err != nil {
			return err
		}
		releaseRead, err := lib.acquireBackgroundRead(ctx)
		if err != nil {
			releaseBook()
			return err
		}
		fileStart := time.Now()
		b, ids := lib.pendingDigest(id)
		if b.ID != "" && ids.digest == "" {
			if fastIdentity(b.Path, b.Bytes) {
				_, ids.digest, ids.documentID, err = digester.observe.AnalyzeFastIdentity(ctx, b.Path, b.Bytes)
			}
			if err == nil && ids.digest == "" {
				ids, err = digester.identify(ctx, b.Path, b.Bytes)
				if err == nil {
					bytes += b.Bytes
				}
			}
		}
		releaseRead()
		releaseBook()
		if b.ID == "" {
			continue
		}
		if err == nil {
			err = lib.saveBackfilledDigest(ctx, b, ids)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		checked++
		if err != nil {
			failed++
			obs.Event(ctx, "catalog.digest_error", fileStart, err, slog.String("book_id", b.ID), slog.String("library_id", b.LibraryID))
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", b.Source, err)
			}
		}
		if time.Since(last) >= time.Minute {
			progress("catalog.digest_progress", nil)
			last = time.Now()
		}
	}
	return firstErr
}

func (lib *Library) saveBackfilledDigest(ctx context.Context, b Book, ids archiveIDs) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current, ok := lib.Lookup(b.ID)
	if !ok || current.digest != "" || b.Path != current.Path || b.version != current.version {
		return nil
	}
	if _, err := b.CheckedStamp(); err != nil {
		return err
	}
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, identityInsert+identityRow, b.ID, b.LibraryID, b.Source, ids.digest); err != nil {
		return err
	}
	if current.documentID == "" {
		current.documentID = ids.documentID
		if err := cacheAnalysis(tx, &scanWrite{query: analysisWriteSQL}, current); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	lib.mu.Lock()
	book := &lib.books[lib.byID[b.ID]]
	book.digest = ids.digest
	lib.bookPayloadBytes += int64(len(ids.digest))
	if book.documentID == "" {
		book.documentID = ids.documentID
		lib.bookPayloadBytes += int64(len(ids.documentID))
		lib.documents.add(book.documentID, book.ID)
	}
	lib.mu.Unlock()
	return nil
}

// CheckedStamp rejects work on a file replaced since the last completed scan.
// On platforms without a filesystem stamp we still verify size and mtime.
func (b Book) CheckedStamp() (string, error) {
	info, err := os.Stat(b.Path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != b.version.Size || !info.ModTime().Equal(b.version.Modified) || archive.FileVersion(info) != b.version.Stamp {
		return "", fmt.Errorf("书籍文件已变化")
	}
	return b.version.Stamp, nil
}
