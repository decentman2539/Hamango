package reader

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	obs "hamango/internal/observability"
)

type coverMigration struct {
	covers, selected, uploaded, batches int
	bytes                               int64
}

// Only an uncropped separate card proves the original was portrait.
// A cropped banner may also have produced a portrait card. On masked
// books older versions recorded the resolved page, not the saved choice.
func reusePortraitCovers(cache *sql.DB) error {
	start := time.Now()
	result, err := cache.Exec(`UPDATE cover_state SET version=? || substr(version,length('cover-5:')+1)
 WHERE version GLOB 'cover-[56789]:*'
 AND ((page<>1 AND version NOT LIKE '%:body:%') OR (page=1 AND first_preview=0 AND card>0))`, automaticCoverPrefix)
	var reused int64
	if err == nil {
		reused, err = result.RowsAffected()
	}
	if err != nil || reused > 0 {
		obs.Event(context.Background(), "cache.migrate", start, err, slog.String("stage", "cover-10"), slog.Int64("covers", reused))
	}
	return err
}

// Keep the catalog as the source of truth until the last cache batch commits.
// After a crash, already committed images can be reused without rewriting them.
func migrateImageCache(db, cache *sql.DB) (err error) {
	start := time.Now()
	var legacy bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table'
 AND name IN ('covers','page_previews','reading_images'))`).Scan(&legacy); err != nil || !legacy {
		return err
	}
	var stats coverMigration
	stage := "copy"
	defer func() {
		obs.Event(context.Background(), "cache.migrate", start, err, slog.String("stage", stage),
			slog.Int("covers", stats.covers), slog.Int("selected", stats.selected),
			slog.Int("uploaded", stats.uploaded), slog.Int("batches", stats.batches), slog.Int64("bytes", stats.bytes))
	}()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = stats.copyLegacyCovers(tx, cache); err != nil {
		return err
	}
	// The old rolling caches have no book ID. They refill on demand.
	stage = "retire"
	if _, err = tx.Exec(`DROP TABLE IF EXISTS covers;
 DROP TABLE IF EXISTS page_previews; DROP TABLE IF EXISTS reading_images;`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	compactCatalogAfterMigration(db)
	return nil
}

func (s *coverMigration) copyLegacyCovers(tx *sql.Tx, cache *sql.DB) error {
	var exists, card, first bool
	if err := tx.QueryRow(`SELECT count(*)>0, count(*) FILTER (WHERE name='card')>0,
 count(*) FILTER (WHERE name='first_preview')>0 FROM pragma_table_info('covers')`).Scan(&exists, &card, &first); err != nil || !exists {
		return err
	}
	cardColumn, firstColumn := "NULL", "NULL"
	if card {
		cardColumn = "card"
	}
	if first {
		firstColumn = "first_preview"
	}
	rows, err := tx.Query("SELECT book_id,page,version,thumbnail," + cardColumn + "," + firstColumn + " FROM covers")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := s.copyBatch(tx, cache, rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Stream one legacy row at a time. Bound the cache WAL transaction by both
// book count and payload size, independent of the total size of the library.
func (s *coverMigration) copyBatch(catalog *sql.Tx, cache *sql.DB, rows *sql.Rows) error {
	tx, err := cache.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := tx.Prepare(`INSERT INTO cover_state(book_id,page,version,thumbnail,card,first_preview)
 VALUES(?,?,?,?,?,?) ON CONFLICT(book_id) DO NOTHING`)
	if err != nil {
		return err
	}
	image, err := tx.Prepare("INSERT INTO cover_images(book_id,kind,data) VALUES(?,?,?)")
	if err != nil {
		return err
	}
	var count int
	var size int64
	for n := 0; n < 64 && size < 8<<20 && (n == 0 || rows.Next()); n++ {
		var id, version string
		var page int
		var thumbnail, card, first sql.RawBytes
		if err := rows.Scan(&id, &page, &version, &thumbnail, &card, &first); err != nil {
			return err
		}
		if version == "uploaded" {
			if err := migrateUpload(catalog, id, thumbnail); err != nil {
				return err
			}
			s.uploaded++
			continue
		}
		if page != 1 {
			if _, err := catalog.Exec(`INSERT INTO cover_choices(book_id,page) VALUES(?,?)
 ON CONFLICT(book_id) DO NOTHING`, id, page); err != nil {
				return err
			}
			s.selected++
		}
		if version == "" || len(thumbnail) == 0 {
			continue
		}
		result, err := state.Exec(id, page, version, len(thumbnail), legacyLength(card), legacyLength(first))
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if inserted == 0 {
			continue
		}
		for kind, data := range [...]sql.RawBytes{thumbnail, card, first} {
			if len(data) == 0 {
				continue
			}
			if _, err := image.Exec(id, kind, data); err != nil {
				return err
			}
			size += int64(len(data))
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.batches++
	s.covers += count
	s.bytes += size
	return nil
}

// Older catalogs may have only the selected upload, with no candidate yet.
func migrateUpload(catalog *sql.Tx, id string, thumbnail sql.RawBytes) error {
	if len(thumbnail) == 0 {
		return errors.New("empty uploaded cover")
	}
	if _, err := catalog.Exec(`INSERT INTO cover_candidates(book_id,thumbnail)
 VALUES(?,?) ON CONFLICT(book_id,thumbnail) DO NOTHING`, id, thumbnail); err != nil {
		return err
	}
	_, err := catalog.Exec(`INSERT INTO cover_choices(book_id,page,candidate_id)
 SELECT book_id,1,id FROM cover_candidates WHERE book_id=? AND thumbnail=?
 ON CONFLICT(book_id) DO NOTHING`, id, thumbnail)
	return err
}

func legacyLength(data sql.RawBytes) any {
	if data == nil {
		return nil
	}
	return len(data)
}

// A failed VACUUM only leaves reusable free pages. Do not fail startup or
// keep retrying on every launch after both stores have committed successfully.
func compactCatalogAfterMigration(db *sql.DB) {
	start := time.Now()
	var free, total int64
	err := db.QueryRow(`SELECT freelist_count*page_size, page_count*page_size
 FROM pragma_freelist_count,pragma_page_count,pragma_page_size`).Scan(&free, &total)
	if err == nil && (free < 8<<20 || free*4 < total) {
		return
	}
	stage := "measure"
	if err == nil {
		stage = "vacuum"
		_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE); VACUUM; PRAGMA wal_checkpoint(TRUNCATE)")
	}
	obs.Event(context.Background(), "cache.compact", start, err, slog.String("stage", stage), slog.Int64("free_bytes", free))
}
