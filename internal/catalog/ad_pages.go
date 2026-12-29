package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"time"

	"hamango/internal/scan"
)

const adSchema = `
 CREATE TABLE IF NOT EXISTS book_ads(
 book_id TEXT PRIMARY KEY, version TEXT NOT NULL, hidden TEXT NOT NULL, last_page INTEGER NOT NULL
 ) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS ad_samples(
 book_id TEXT NOT NULL, page INTEGER NOT NULL, feature BLOB NOT NULL,
 PRIMARY KEY(book_id,page)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS ads_by_feature ON ad_samples(feature);
 CREATE TRIGGER IF NOT EXISTS remove_ad_samples AFTER DELETE ON book_ads
 BEGIN DELETE FROM ad_samples WHERE book_id=OLD.book_id; END;`

var (
	ErrAdPages    = errors.New("页码无效，至少保留一页正文")
	ErrAdConflict = errors.New("文件或广告标记已变化，请刷新后重试")
)

// Immutable, shared by the catalog snapshot and the background matcher.
// Progress, image requests and selected covers always use archive page numbers.
type pageMask struct {
	hidden []int
	key    string
}

func newMask(pages []int, total int) (*pageMask, error) {
	if pages == nil || len(pages) >= total {
		return nil, ErrAdPages
	}
	if len(pages) == 0 {
		return nil, nil
	}
	prev := 0
	for _, p := range pages {
		if p <= prev || p > total {
			return nil, ErrAdPages
		}
		prev = p
	}
	data, _ := json.Marshal(pages)
	hash := sha256.Sum256(data)
	return &pageMask{hidden: slices.Clone(pages), key: hex.EncodeToString(hash[:16])}, nil
}

// hidden[i]-i is the first body position displaced by that insertion.
func (m *pageMask) physical(n int) int {
	if m == nil {
		return n
	}
	return n + sort.Search(len(m.hidden), func(i int) bool { return m.hidden[i]-i > n })
}

func (b Book) AdPages() []int {
	if b.ads == nil {
		return nil
	}
	return slices.Clone(b.ads.hidden)
}

// BodyPages translates a window of visible pages into original file positions.
func (b Book) BodyPages(offset, limit int) ([]int, int) {
	total := b.bodyCount()
	pages := make([]int, 0, min(limit, total))
	for i := offset; i < total && len(pages) < limit; i++ {
		pages = append(pages, b.ads.physical(i+1))
	}
	return pages, total
}

func (b Book) IsAd(n int) bool {
	if b.ads == nil {
		return false
	}
	_, found := slices.BinarySearch(b.ads.hidden, n)
	return found
}

// CoverSource resolves the selected page against the same snapshot as the file version.
func (lib *Library) CoverSource(id string, selected, sample int) (path, version string, total, page int, body []int, stamp string) {
	b, ok := lib.Lookup(id)
	if !ok {
		return "", "", 0, selected, nil, ""
	}
	if sample > 0 {
		body, _ = b.BodyPages(0, sample)
	}
	return b.Path, b.CoverVersion(b.FileVersion()), b.Pages, b.coverPage(selected), body, b.version.Stamp
}

// The automatic choice depends on the visible opening, even if page 1 stays visible.
func (b Book) CoverVersion(version string) string {
	if b.ads != nil {
		return version + ":body:" + b.ads.key
	}
	return version
}

func (b Book) coverPage(selected int) int {
	if selected < 1 || selected > b.Pages {
		selected = 1
	}
	if b.IsAd(selected) {
		return b.ads.physical(1)
	}
	return selected
}

// Use the final physical body page for completion without rewriting progress
// for every account. The alias is a constant owned by each query.
func lastPageSQL(alias string) string {
	return "coalesce((SELECT last_page FROM book_ads WHERE book_id=" + alias + ".id)," + alias + ".pages)"
}

// Load only annotated volumes. Refresh also covers deep scans and returning
// offline books. A new file at the same path must never inherit exclusions.
func restoreAds(tx *sql.Tx, books []Book, byID map[string]int) error {
	rows, err := tx.Query("SELECT book_id,version,hidden FROM book_ads")
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var id, version, raw string
		if err := rows.Scan(&id, &version, &raw); err != nil {
			return err
		}
		i, ok := byID[id]
		if !ok {
			continue
		}
		b := &books[i]
		var pages []int
		if b.FileVersion() != version || json.Unmarshal([]byte(raw), &pages) != nil {
			b.ads = nil
			stale = append(stale, id)
			continue
		}
		if b.ads != nil && slices.Equal(b.ads.hidden, pages) {
			continue
		}
		b.ads, err = newMask(pages, b.Pages)
		if err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range stale {
		if _, err := tx.Exec("DELETE FROM book_ads WHERE book_id=?", id); err != nil {
			return err
		}
	}
	return nil
}

func (lib *Library) SetAdPages(ctx context.Context, id, version string, previous, pages []int) error {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	b, ok := lib.Lookup(id)
	if !ok {
		return sql.ErrNoRows
	}
	if b.FileVersion() != version || !slices.Equal(b.AdPages(), previous) {
		return ErrAdConflict
	}
	if shelfFormat(b.Source) == "epub" {
		return ErrAdPages
	}
	mask, err := newMask(pages, b.Pages)
	if err != nil {
		return err
	}
	if _, err = b.CheckedStamp(); err != nil {
		return ErrAdConflict
	}
	if slices.Equal(previous, pages) {
		return nil
	}
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if mask == nil {
		_, err = tx.ExecContext(ctx, "DELETE FROM book_ads WHERE book_id=?", id)
	} else {
		data, _ := json.Marshal(pages)
		_, err = tx.ExecContext(ctx, `INSERT INTO book_ads VALUES(?,?,?,?) ON CONFLICT(book_id) DO UPDATE SET
    version=excluded.version,hidden=excluded.hidden,last_page=excluded.last_page`, id, version, string(data), mask.physical(b.Pages-len(pages)))
		if err == nil {
			err = updateAdSamples(ctx, tx, b, pages, string(data))
		}
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	lib.mu.Lock()
	book := &lib.books[lib.byID[id]]
	lib.bookPayloadBytes += mask.payloadBytes() - book.ads.payloadBytes()
	book.ads = mask
	lib.version = strconv.FormatInt(time.Now().UnixNano(), 36)
	lib.queueImagePages(scan.PageTask{Scope: scan.Scope{LibraryID: book.LibraryID}, Report: scan.Report{Books: 1, ImageIDs: []string{id}}})
	lib.booksChanged(id)
	lib.mu.Unlock()
	return nil
}

func (m *pageMask) count() int {
	if m == nil {
		return 0
	}
	return len(m.hidden)
}

func (b Book) bodyCount() int { return b.Pages - b.ads.count() }

func (lib *Library) restoreAdPages() error {
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := restoreAds(tx, lib.books, lib.byID); err != nil {
		return err
	}
	return tx.Commit()
}

// Cached windows use the body sequence for their own version. Translate
// them back before looking for physically adjacent pages in another book.
func cachedPagePrints(ctx context.Context, tx *sql.Tx, b Book) (map[int]pagePrint, error) {
	in := recommendationFields(&b)
	rows, err := tx.QueryContext(ctx, "SELECT first_page,features FROM work_prints WHERE book_id=? AND version=?", b.ID, printVersion(&indexedBook{recommendationInput: in}))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]pagePrint{}
	for rows.Next() {
		var first int
		var data sql.RawBytes
		if err := rows.Scan(&first, &data); err != nil {
			return nil, err
		}
		if len(data) != printSize || first < 1 {
			continue
		}
		for i, p := range decodePrint(data) {
			if first+i > in.pages {
				break
			}
			if p != (pagePrint{}) {
				out[b.ads.physical(first+i)] = p
			}
		}
	}
	return out, rows.Err()
}

func updateAdSamples(ctx context.Context, tx *sql.Tx, b Book, pages []int, raw string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM ad_samples WHERE book_id=? AND page NOT IN (SELECT value FROM json_each(?))", b.ID, raw); err != nil {
		return err
	}
	samples, err := cachedPagePrints(ctx, tx, b)
	if err != nil {
		return err
	}
	for _, n := range pages {
		if p, ok := samples[n]; ok {
			if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO ad_samples VALUES(?,?,?)", b.ID, n, p[:]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Suggestions never enter the matcher or become samples until confirmed.
func (s *Tags) AdSuggestions(ctx context.Context, b Book) ([]int, error) {
	tx, err := s.reads.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ad_samples)").Scan(&present); err != nil || !present {
		return nil, err
	}
	samples, err := cachedPagePrints(ctx, tx, b)
	if err != nil || len(samples) < 2 {
		return nil, err
	}
	stmt, err := tx.PrepareContext(ctx, `SELECT EXISTS(SELECT 1 FROM ad_samples a JOIN ad_samples z
 ON z.book_id=a.book_id AND z.page=a.page+1 JOIN shelf ON shelf.id=a.book_id
 WHERE a.feature=? AND z.feature=? AND a.book_id<>?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	var found []int
	for n, p := range samples {
		q, ok := samples[n+1]
		if !ok || distance(p, q) < 28 {
			continue
		}
		var hit bool
		if err := stmt.QueryRowContext(ctx, p[:], q[:], b.ID).Scan(&hit); err != nil {
			return nil, err
		}
		if hit {
			found = append(found, n, n+1)
		}
	}
	slices.Sort(found)
	return slices.Compact(found), nil
}
