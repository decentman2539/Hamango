package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	"mangagopher/internal/archive"
)

const identitySchema = `CREATE TABLE IF NOT EXISTS volume_identity (
 id TEXT PRIMARY KEY, library_id INTEGER NOT NULL, source TEXT NOT NULL, digest TEXT NOT NULL
) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS volume_identity_digest ON volume_identity(digest);`

const identityInsert = "INSERT OR REPLACE INTO volume_identity VALUES"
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

// Both halves are reused across the scan. Only one goroutine reads the file.
type archiveDigester struct{ buffer []byte }

func (d *archiveDigester) identify(ctx context.Context, path string) (archiveIDs, error) {
	if err := ctx.Err(); err != nil {
		return archiveIDs{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return archiveIDs{}, err
	}
	defer f.Close()
	return d.identifyStream(ctx, f)
}

func (d *archiveDigester) identifyStream(ctx context.Context, src io.Reader) (archiveIDs, error) {
	f := contextReader{ctx, src}
	if d.buffer == nil {
		d.buffer = make([]byte, 1<<20)
	}
	h := sha256.New()
	var samples archive.KOReaderSamples
	hash := func(p []byte) {
		samples.Add(p)
		h.Write(p)
	}
	const block = 512 << 10
	n, err := io.ReadFull(f, d.buffer[:block])
	if err == nil {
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
		for start := 0; n > 0 && ctx.Err() == nil; {
			chunks <- d.buffer[start : start+n]
			if err != nil {
				break
			}
			start = block - start
			n, err = io.ReadFull(f, d.buffer[start:start+block])
		}
		close(chunks)
		<-done
	} else {
		hash(d.buffer[:n])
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
	library int64
	source  string
}
type volumeContent struct {
	library int64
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

// Reconcile the complete scan before publishing any path changes. Rows remain
// after a volume disappears, so a later scan can recover its reader state.
func (lib *Library) assignIdentities(books []Book, edits map[string]MetadataEdit, source *Source) error {
	// A restored path with the same digest already carries its published ID.
	// Only consult offline volumes if at least one file needs matching.
	for i := range books {
		b := &books[i]
		index, exists := lib.byID[b.ID]
		if !exists || lib.books[index].digest != b.digest {
			return lib.matchVolumeIdentities(books, edits, source, i)
		}
		b.Added = lib.books[index].Added
		b.SourceMetadata = lib.imported[b.ID]
		b.apply(edits[b.ID])
	}
	return nil
}

func (lib *Library) matchVolumeIdentities(books []Book, edits map[string]MetadataEdit, source *Source, firstChanged int) error {
	query := "SELECT id,library_id,source,digest FROM volume_identity"
	var args []any
	var filters []string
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
	if source != nil {
		filters = append(filters, "library_id=?")
		args = append(args, source.ID)
	}
	if len(filters) > 0 {
		query += " WHERE " + strings.Join(filters, " AND ")
	}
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
		if old, exists := lib.byID[b.ID]; exists && lib.books[old].digest == b.digest {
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

// BackfillDigests upgrades cached volumes individually. Hash outside the scan
// lock so that a large file cannot stall a reader or a foreground scan.
func (lib *Library) BackfillDigests(ctx context.Context) error {
	lib.mu.RLock()
	var pending []string
	for i := range lib.books {
		if lib.books[i].digest == "" {
			pending = append(pending, lib.books[i].ID)
		}
	}
	lib.mu.RUnlock()
	var firstErr error
	var digester archiveDigester
	for _, id := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, ok := lib.Lookup(id)
		if !ok || b.digest != "" {
			continue
		}
		ids, err := digester.identify(ctx, b.Path)
		if err == nil {
			err = lib.saveBackfilledDigest(ctx, b, ids.digest)
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", b.Source, err)
		}
	}
	return firstErr
}

func (lib *Library) saveBackfilledDigest(ctx context.Context, b Book, digest string) error {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	current, ok := lib.Lookup(b.ID)
	if !ok || current.digest != "" || b.Path != current.Path || b.version != current.version {
		return nil
	}
	info, err := os.Stat(b.Path)
	if err != nil {
		return err
	}
	if info.Size() != b.version.Size || !info.ModTime().Equal(b.version.Modified) || archive.FileVersion(info) != b.version.Stamp {
		return fmt.Errorf("计算摘要期间文件发生变化")
	}
	if _, err := lib.db.ExecContext(ctx, identityInsert+identityRow, b.ID, b.LibraryID, b.Source, digest); err != nil {
		return err
	}
	lib.mu.Lock()
	lib.books[lib.byID[b.ID]].digest = digest
	lib.duplicates = nil
	lib.mu.Unlock()
	return nil
}
