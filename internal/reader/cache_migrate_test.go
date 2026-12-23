package reader

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/mattn/go-sqlite3"
	obs "hamango/internal/observability"
)

func migrationCatalog(t *testing.T, schema string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL;" + schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func checkMigrationCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d, err=%v", query, got, want, err)
	}
}

const legacyCovers = `CREATE TABLE covers(book_id TEXT PRIMARY KEY, page INTEGER NOT NULL,
 version TEXT NOT NULL, thumbnail BLOB, card BLOB, first_preview BLOB) WITHOUT ROWID;
 CREATE TABLE page_previews(version TEXT UNIQUE NOT NULL,thumbnail BLOB NOT NULL);
 CREATE TABLE reading_images(version TEXT UNIQUE NOT NULL,image BLOB NOT NULL);`

func TestImageMigrationPreservesChoicesAndImages(t *testing.T) {
	db := migrationCatalog(t, legacyCovers+`
 CREATE TABLE cover_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT, book_id TEXT NOT NULL, thumbnail BLOB NOT NULL, UNIQUE(book_id,thumbnail));
 INSERT INTO cover_candidates VALUES(8,'existing',x'cc'),(9,'existing',x'ff');
 INSERT INTO covers VALUES('existing',1,'uploaded',x'cc',x'aa',NULL),('upload',1,'uploaded',x'dd',NULL,NULL),
 ('pending',4,'',NULL,NULL,NULL),('manual',2,'cover-5:v',x'11',x'22',NULL),
 ('spread',1,'cover-10:v',x'33',x'',x'44'),('portrait',1,'cover-5:v',x'55',NULL,x'');
 CREATE TABLE progress(book_id TEXT PRIMARY KEY,page INTEGER);
 INSERT INTO progress VALUES('manual',7);`)
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkMigrationCount(t, db, "SELECT count(*) FROM sqlite_schema WHERE name IN ('covers','page_previews','reading_images')", 0)
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_candidates", 3)
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_choices WHERE (book_id='existing' AND candidate_id=8) OR (book_id='manual' AND page=2) OR (book_id='pending' AND page=4)", 3)
	checkMigrationCount(t, db, "SELECT count(*) FROM progress WHERE book_id='manual' AND page=7", 1)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_images", 5)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_state WHERE book_id='portrait' AND card IS NULL AND first_preview=0", 1)
	ctx := context.Background()
	if data, err := store.Image(ctx, "upload", "missing.cbz", "v", 2); err != nil || string(data) != "\xdd" {
		t.Fatalf("recovered upload: %x %v", data, err)
	}
	if card, err := store.BookCard(ctx, "manual", "missing.cbz", "v", 2); err != nil || string(card) != "\x22" {
		t.Fatalf("selected page card: %x %v", card, err)
	}
	if card, err := store.BookCard(ctx, "spread", "missing.cbz", "v", 2); err != nil || string(card) != "\x33" {
		t.Fatalf("reused cover: %x %v", card, err)
	}
	if first, err := store.FirstPreview(ctx, "spread", "missing.cbz", "v"); err != nil || string(first) != "\x44" {
		t.Fatalf("uncropped first page: %x %v", first, err)
	}
}

func TestStripUpgradeRechecksBannersAndSpreads(t *testing.T) {
	store := testCovers(t)
	// Old wide covers reused the same JPEG for the card and first preview.
	if _, err := store.cache.Exec(`INSERT INTO cover_state VALUES
 ('wide','cover-5:v',1,1,0,0), ('pending','cover-5:v',1,1,NULL,0),
 ('portrait','cover-5:v',1,1,1,0), ('spread','cover-5:v',1,1,0,1),
 ('strip','cover-6:v',1,1,0,0), ('jacket','cover-6:v',1,1,0,1),
 ('banner','cover-7:v',1,1,0,0), ('cropped','cover-7:v',1,1,1,1),
 ('masked','cover-8:v:body:ads',2,1,1,0),
 ('oldBanner','cover-8:v',1,1,0,0), ('twoBanners','cover-8:v',1,1,NULL,0),
 ('selected','cover-8:v',2,1,0,0), ('normal','cover-7:v',1,1,1,0);
 INSERT INTO cover_images SELECT book_id,0,x'11' FROM cover_state;
 INSERT INTO cover_images VALUES('portrait',1,x'22'),('spread',2,x'33')`); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	stop := obs.Start(&out, "info")
	again, err := NewCovers(store.db)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var event struct {
		Msg, Stage string
		Covers     int
	}
	if err := json.Unmarshal(out.Bytes(), &event); err != nil || event.Msg != "cache.migrate" || event.Stage != "cover-10" || event.Covers != 3 {
		t.Fatalf("expected one summary for the three reused covers: %s", out.String())
	}
	ctx := context.Background()
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_state WHERE book_id='selected' AND version='cover-10:v'", 1)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_state WHERE book_id='masked' AND version LIKE 'cover-10:%'", 0)
	for _, id := range []string{"wide", "pending", "strip", "spread", "jacket", "banner", "cropped", "oldBanner", "twoBanners"} {
		if _, err := again.Image(ctx, id, "missing.cbz", "v", 1); err == nil {
			t.Errorf("%s: stale jacket accepted without checking the source", id)
		}
	}
	for _, id := range []string{"portrait", "normal"} {
		if hit, err := again.WarmCover(ctx, id, "missing.cbz", "v", 1); err != nil || !hit {
			t.Errorf("%s: discarded a known portrait: %v", id, err)
		}
	}
}

func TestImageMigrationRetryAfterPartialCopy(t *testing.T) {
	db := migrationCatalog(t, "")
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := db.Exec(`CREATE TABLE covers(book_id TEXT PRIMARY KEY, page INTEGER NOT NULL,
 version TEXT NOT NULL, thumbnail BLOB) WITHOUT ROWID;
 INSERT INTO covers VALUES('a',1,'uploaded',x'aa');
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
 INSERT INTO covers SELECT printf('b%03d',i),2,'cover-5:v',x'bb' FROM n;
 INSERT INTO cover_choices VALUES('b001',3,NULL);`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.cache.Exec(`CREATE TRIGGER fail_copy BEFORE INSERT ON cover_images
 WHEN NEW.book_id='b100' BEGIN SELECT RAISE(ABORT,'cache write failed'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := migrateImageCache(db, store.cache); err == nil {
		t.Fatal("cache failure did not stop migration")
	}
	checkMigrationCount(t, db, "SELECT count(*) FROM covers", 101)
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_candidates", 0)
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_choices", 1)
	checkMigrationCount(t, store.cache, "SELECT count(*) BETWEEN 1 AND 99 FROM cover_state", 1)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_state WHERE book_id='b100'", 0)
	if _, err := store.cache.Exec("DROP TRIGGER fail_copy"); err != nil {
		t.Fatal(err)
	}
	if err := migrateImageCache(db, store.cache); err != nil {
		t.Fatal(err)
	}
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_choices WHERE book_id='b001' AND page=3", 1)
	checkMigrationCount(t, db, "SELECT count(*) FROM cover_candidates", 1)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_state WHERE card IS NULL AND first_preview IS NULL", 100)
	checkMigrationCount(t, store.cache, "SELECT count(*) FROM cover_images WHERE data=x'bb'", 100)
}

func TestImageMigrationCatalogCompaction(t *testing.T) {
	for _, deny := range []bool{false, true} {
		name := "success"
		if deny {
			name = "denied"
		}
		t.Run(name, func(t *testing.T) {
			db := migrationCatalog(t, legacyCovers+`
 INSERT INTO page_previews VALUES('old',zeroblob(10485760));
 INSERT INTO covers VALUES('custom',1,'uploaded',x'1234',NULL,NULL);
 CREATE TABLE progress(book_id TEXT PRIMARY KEY,page INTEGER);
 INSERT INTO progress VALUES('custom',9);`)
			if deny {
				conn, err := db.Conn(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				err = conn.Raw(func(driver any) error {
					driver.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, _, _, _ string) int {
						// VACUUM attaches a temporary database internally.
						if op == sqlite3.SQLITE_ATTACH {
							return sqlite3.SQLITE_DENY
						}
						return sqlite3.SQLITE_OK
					})
					return nil
				})
				conn.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			store, err := NewCovers(db)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			checkMigrationCount(t, db, "SELECT count(*) FROM progress WHERE book_id='custom' AND page=9", 1)
			checkMigrationCount(t, db, "SELECT count(*) FROM cover_choices c JOIN cover_candidates i ON i.id=c.candidate_id WHERE i.thumbnail=x'1234'", 1)
			checkMigrationCount(t, db, "SELECT count(*) FROM sqlite_schema WHERE name='page_previews'", 0)
			var size int
			if err := db.QueryRow("SELECT page_count*page_size FROM pragma_page_count,pragma_page_size").Scan(&size); err != nil || (size > 8<<20) != deny {
				t.Fatalf("catalog size %d after compaction: %v", size, err)
			}
		})
	}
}
