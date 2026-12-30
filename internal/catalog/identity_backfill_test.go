package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

// Reopen with pending entries to exercise the exact startup path, without
// generating enough data to trigger a bulk import for each test.
func pendingDigests(t *testing.T, root string) (*Library, []Book) {
	t.Helper()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE volume_identity SET digest='';
		UPDATE archive_analysis SET metadata=json_set(metadata,'$.DocumentID','')`)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	return reopened, lib.List()
}

func TestBackfillReusesHardLinkWithoutSharingBookID(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A.cbz")
	if err := os.Link(filepath.Join(root, "A.cbz"), filepath.Join(root, "B.cbz")); err != nil {
		t.Skip(err)
	}
	lib, original := pendingDigests(t, root)
	if len(original) != 2 || original[0].ID == original[1].ID {
		t.Fatal("hard links need independent identities")
	}
	if original[0].version.Stamp == "" {
		t.Skip("filesystem stamps unavailable")
	}
	var logs bytes.Buffer
	stop := obs.Start(&logs, "debug")
	err := lib.BackfillDigests(context.Background())
	stop()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range original {
		if got, ok := lib.Lookup(b.ID); !ok || got.digest != b.digest || got.documentID != b.documentID {
			t.Fatal("hard link was not restored", b.Source)
		}
	}
	var summary struct {
		Msg     string
		Bytes   int64
		Checked int
	}
	if err := json.NewDecoder(&logs).Decode(&summary); err != nil || summary.Msg != "catalog.digests" || summary.Checked != 2 || summary.Bytes != original[0].Bytes {
		t.Fatal("expected one full read for two volumes", summary, err)
	}
}

func startDigestWorker(t *testing.T, lib *Library) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		lib.RunDigests(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("digester did not exit")
		}
	})
}

func TestRunDigestsIncludesNewLibraryDuringPass(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "Old.cbz")
	lib, _ := pendingDigests(t, root)
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../archive/testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	sparseArchive(t, filepath.Join(other, "New.epub"), data)
	source, _, err := lib.RegisterLibrary(nil, "New", other, false, false)
	if err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	first := true
	lib.AcquireBackgroundRead = func(ctx context.Context) (func(), error) {
		if first {
			first = false
			close(entered)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-resume:
			}
		}
		return func() {}, nil
	}
	startDigestWorker(t, lib)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("startup did not resume the unfinished volume")
	}
	report, err := lib.ScanLibraryWithProgress(context.Background(), source.ID, false, func(scan.Progress) {})
	if err != nil || report.Books != 1 {
		t.Fatal(report, err)
	}
	published := lib.List()
	if len(published) != 2 {
		t.Fatal("missing published volumes")
	}
	for _, b := range published {
		if b.Pages < 1 {
			t.Fatal("missing page count")
		}
		if b.Source == "Old.cbz" && (b.digest != "" || b.documentID != "") {
			t.Fatal("pending volume should wait for digest worker")
		}
		if b.Source == "New.epub" && (!strings.HasPrefix(b.digest, "zip1:") || b.documentID == "") {
			t.Fatalf("large EPUB should use lightweight fingerprint immediately: %+v", b)
		}
	}
	close(resume)
	ready := func(l *Library) bool {
		for _, b := range published {
			if got, ok := l.Lookup(b.ID); !ok || got.digest == "" || got.documentID == "" || got.Added != b.Added {
				return false
			}
		}
		return true
	}
	awaitIndex(t, func() bool { return ready(lib) })
	reopened, err := Open(root, lib.db)
	if err != nil || !ready(reopened) {
		t.Fatal("lost identities after restart", err)
	}
}

func TestRunDigestsCoalescesWakeDuringFailedPass(t *testing.T) {
	root := t.TempDir()
	workFixture(t, root, "A.cbz")
	workFixture(t, root, "B.cbz")
	lib, original := pendingDigests(t, root)
	if _, err := lib.db.Exec(`CREATE TRIGGER reject_a BEFORE INSERT ON volume_identity
		WHEN NEW.source='A.cbz' BEGIN SELECT RAISE(ABORT,'failed'); END`); err != nil {
		t.Fatal(err)
	}
	reads := make(chan struct{}, 4)
	first := true
	lib.AcquireBackgroundRead = func(ctx context.Context) (func(), error) {
		if first {
			first = false
			// New work arrived after the startup snapshot was taken.
			for range 32 {
				lib.wakeDigests()
			}
		}
		return func() {
			select {
			case reads <- struct{}{}:
			case <-ctx.Done():
			}
		}, nil
	}
	startDigestWorker(t, lib)
	// Startup attempts both volumes; the queued pass retries only A.
	awaitIndex(t, func() bool { return len(reads) >= 3 })
	for range 3 {
		<-reads
	}
	select {
	case <-reads:
		t.Fatal("retried a failed file without a notification")
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := lib.db.Exec("DROP TRIGGER reject_a"); err != nil {
		t.Fatal(err)
	}
	lib.wakeDigests()
	awaitIndex(t, func() bool {
		for _, b := range original {
			if got, ok := lib.Lookup(b.ID); !ok || got.digest != b.digest || got.documentID != b.documentID {
				return false
			}
		}
		return true
	})
	if len(reads) != 1 {
		t.Fatal("expected only the missing digest to be read", len(reads))
	}
}

func TestBackfillRechecksAfterWaitingForRead(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A.cbz")
	lib, original := pendingDigests(t, root)
	b := original[0]
	scanned, released := false, false
	lib.AcquireBackgroundRead = func(context.Context) (func(), error) {
		if scanned {
			return func() {}, nil
		}
		scanned = true
		if _, err := lib.DeepScanLibrary(context.Background(), b.LibraryID); err != nil {
			t.Fatal(err)
		}
		// The scan already filled this digest. Any second read will fail.
		if err := os.Remove(b.Path); err != nil {
			t.Fatal(err)
		}
		return func() { released = true }, nil
	}
	if err := lib.BackfillDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, ok := lib.Lookup(b.ID); !released || !ok || got.digest != b.digest || got.documentID != b.documentID {
		t.Fatal("lost the scan's completed version or leaked the read slot")
	}
}

func TestBackfillCanceledReadReleasesBook(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A.cbz")
	lib, original := pendingDigests(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lib.AcquireBackgroundRead = func(wait context.Context) (func(), error) {
		cancel()
		return nil, wait.Err()
	}
	if err := lib.BackfillDigests(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if got, _ := lib.Lookup(original[0].ID); got.digest != "" || got.documentID != "" {
		t.Fatal("published canceled work")
	}
	check, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	release, err := lib.AcquireBackgroundBook(check, original[0].ID)
	if err != nil {
		t.Fatal("leaked background book lock", err)
	}
	release()
}

// A ZIP with a prefix is still readable. Keep the test data sparse.
func sparseArchive(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(data, 4<<20)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBulkStartupBackfillsDocumentAndDigest(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixture(t, root, "known.cbz")
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	known := lib.List()[0]
	fixture(t, root, "new.cbz")
	data, err := os.ReadFile("../archive/testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		sparseArchive(t, filepath.Join(root, fmt.Sprintf("%02d.epub", i)), data)
	}
	startup := func() *Library {
		l, err := Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		report, err := l.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
		if err != nil || report.Books != 18 {
			t.Fatal(report, err)
		}
		t.Log("publish", time.Since(start))
		return l
	}
	lib = startup()
	for _, b := range lib.List() {
		if b.Pages < 1 {
			t.Fatal("missing pages")
		}
		if b.Source == "new.cbz" && (b.digest != "" || b.documentID != "") {
			t.Fatal("small deferred volume should be readable before hashing")
		}
		if strings.HasSuffix(b.Source, ".epub") && (!strings.HasPrefix(b.digest, "zip1:") || b.documentID == "") {
			t.Fatalf("large EPUB should receive lightweight fingerprint without backfill: %s %q", b.Source, b.digest)
		}
	}
	lib = startup()
	for _, b := range lib.List() {
		if b.Source == "new.cbz" && b.digest != "" {
			t.Fatal("pending small volume hashed before backfill")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lib.BackfillDigests(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if err := lib.BackfillDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	check := func(l *Library) {
		t.Helper()
		if _, err := l.DocumentBook(known.documentID, func(string) bool { return true }); err != ErrAmbiguousDocument {
			t.Fatalf("document lookup did not include copy: %v", err)
		}
		for _, b := range l.List() {
			if b.digest == "" {
				t.Fatal("missing digest after backfill")
			}
		}
		if b, ok := l.Lookup(known.ID); !ok || b.Source != known.Source {
			t.Fatal("old ID changed")
		}
	}
	check(lib)
	reopened, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	check(reopened)
}

func TestLegacyDigestBackfillResumesAfterRestart(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "One.cbz")
	fixture(t, root, "Two.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	original, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	books := original.List()
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", books[0].ID); err != nil {
		t.Fatal(err)
	}
	upgraded, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatalf("startup: %+v, %v", report, err)
	}
	missing, ok := upgraded.Lookup(books[0].ID)
	if !ok || missing.digest != "" || missing.Pages == 0 {
		t.Fatal("cached volume unavailable or already hashed")
	}
	// Replacing the file after hashing must not attach the old digest.
	data, err := os.ReadFile(missing.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(missing.Path, append(data, 0), 0600); err != nil {
		t.Fatal(err)
	}
	if err = upgraded.saveBackfilledDigest(context.Background(), missing, archiveIDs{books[0].digest, books[0].documentID}); err == nil {
		t.Fatal("accepted stale digest")
	}
	// Restore the content and refresh to register its new file version.
	if err = os.WriteFile(missing.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = upgraded.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", missing.ID); err != nil {
		t.Fatal(err)
	}
	upgraded, _, err = LoadWithReport(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgraded.BackfillDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatal(report, err)
	}
	for _, b := range books {
		restored, ok := reopened.Lookup(b.ID)
		if !ok || restored.digest != b.digest {
			t.Fatal("lost digest", b.ID)
		}
	}
}

func TestKnownMoveOntoVolumeAwaitingDigest(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Known.cbz")
	fixture(t, root, "Pending.cbz")
	pendingPath := filepath.Join(root, "Pending.cbz")
	// ZIP permits trailing bytes. Distinguish the two archives' full contents.
	file, err := os.OpenFile(pendingPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString("pending"); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	known, pending := lib.List()[0], lib.List()[1]
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", pending.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(known.Path, pending.Path); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	moved, ok := lib.Lookup(known.ID)
	if !ok || moved.Source != pending.Source || moved.digest != known.digest {
		t.Fatal("known content lost its ID during upgrade")
	}
	if _, ok := lib.Lookup(pending.ID); ok {
		t.Fatal("displaced volume still online")
	}
}

func TestLightZIPScanAndMove(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "tiny.cbz")
	data, err := os.ReadFile(filepath.Join(root, "tiny.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "large.cbz")
	sparseArchive(t, src, data)
	var n int64
	lib.Scanner.ObserveIO = func(_ time.Duration, size int) { n += int64(size) }
	check := func(path string) Book {
		t.Helper()
		n = 0
		r, err := lib.Refresh()
		if err != nil || r.Opened != 1 || len(r.Errors) != 0 {
			t.Fatal(r, err)
		}
		if err := lib.BackfillDigests(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Logf("observed %d bytes", n)
		if n <= 0 || n > 128<<10 {
			t.Fatalf("unexpected read volume: %d", n)
		}
		for _, b := range lib.List() {
			if b.Path == path && b.digest != "" && b.Pages == 1 && b.documentID != "" {
				return b
			}
		}
		t.Fatal("missing document")
		return Book{}
	}
	original := check(src)
	dest := filepath.Join(root, "new.cbz")
	if err := os.Rename(src, dest); err != nil {
		t.Fatal(err)
	}
	if got := check(dest); got.ID != original.ID || got.documentID != original.documentID {
		t.Fatal("lost move")
	}
}

func TestLargeZIPMoveFromLegacyChecksum(t *testing.T) {
	for _, stage := range []string{"oneScan", "offline", "upgrade", "upgradeRename"} {
		root := t.TempDir()
		fixture(t, root, "tiny.cbz")
		data, err := os.ReadFile(filepath.Join(root, "tiny.cbz"))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "old.cbz")
		sparseArchive(t, path, data)
		db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		lib, err := Load(root, db)
		if err != nil {
			t.Fatal(err)
		}
		var old Book
		for _, b := range lib.List() {
			if b.Path == path {
				old = b
			}
		}
		var d archiveDigester
		legacy, err := d.identify(context.Background(), path, old.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE volume_identity SET digest=? WHERE id=?", legacy.digest, old.ID); err != nil {
			t.Fatal(err)
		}
		lib, err = Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".tmp"); err != nil {
			t.Fatal(err)
		}
		if stage != "oneScan" {
			if _, err := lib.Refresh(); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasPrefix(stage, "upgrade") {
			// Recreate the old schema after the old book has gone offline.
			if _, err := db.Exec("DROP INDEX legacy_offline; ALTER TABLE volume_identity DROP COLUMN offline_bytes; ALTER TABLE volume_identity DROP COLUMN offline_doc"); err != nil {
				t.Fatal(err)
			}
			lib, err = Open(root, db)
			if err != nil {
				t.Fatal(err)
			}
		}
		if stage != "oneScan" {
			// Missing old volumes (including pre-upgrade unknown-size rows) must
			// not force a full read for unrelated new ZIPs.
			var n int64
			lib.Scanner.ObserveIO = func(_ time.Duration, size int) { n += int64(size) }
			other := filepath.Join(root, "other.cbz")
			sparseArchive(t, other, append(data, 0))
			// Make this independent of filesystem timestamp resolution.
			newer := time.UnixMilli(old.Added).Add(time.Minute)
			if err := os.Chtimes(other, newer, newer); err != nil {
				t.Fatal(err)
			}
			if r, err := lib.Refresh(); err != nil || r.Opened != 1 || len(r.Errors) > 0 || n > 128<<10 {
				t.Fatal("unrelated volume", stage, n, r, err)
			}
		}
		dest := filepath.Join(root, "moved.cbz")
		wantSource := "moved.cbz"
		if stage == "upgrade" {
			// Pre-upgrade offline rows without recorded size still recover on
			// directory moves that keep the filename, without scanning unrelated books.
			if err := os.MkdirAll(filepath.Join(root, "moved"), 0700); err != nil {
				t.Fatal(err)
			}
			dest = filepath.Join(root, "moved", "old.cbz")
			wantSource = "moved/old.cbz"
		}
		if err := os.Rename(path+".tmp", dest); err != nil {
			t.Fatal(err)
		}
		if _, err := lib.Refresh(); err != nil {
			t.Fatal(err)
		}
		if got, ok := lib.Lookup(old.ID); !ok || got.Source != wantSource || got.documentID != legacy.documentID || got.Added != old.Added {
			t.Fatal("lost old reader identity", stage)
		}
	}
}

func TestLargeEPUBAndPDFLightweightIdentityAndMove(t *testing.T) {
	t.Run("epub", func(t *testing.T) {
		root := t.TempDir()
		db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		lib, err := Load(root, db)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile("../archive/testdata/panels.epub")
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(root, "large.epub")
		sparseArchive(t, src, data)
		var n int64
		lib.Scanner.ObserveIO = func(_ time.Duration, size int) { n += int64(size) }
		r, err := lib.Refresh()
		if err != nil || r.Opened != 1 || len(r.Errors) != 0 {
			t.Fatal(r, err)
		}
		if n <= 0 || n > 128<<10 {
			t.Fatalf("large EPUB read too many bytes: %d", n)
		}
		book := lib.List()[0]
		if !strings.HasPrefix(book.digest, "zip1:") || book.documentID == "" {
			t.Fatalf("unexpected EPUB identity: %+v", book)
		}
		dest := filepath.Join(root, "renamed.epub")
		if err := os.Rename(src, dest); err != nil {
			t.Fatal(err)
		}
		n = 0
		if _, err := lib.Refresh(); err != nil {
			t.Fatal(err)
		}
		got, ok := lib.Lookup(book.ID)
		if !ok || got.Source != "renamed.epub" || n > 128<<10 {
			t.Fatalf("EPUB move lost ID or read too much: ok=%v got=%+v bytes=%d", ok, got, n)
		}
	})

	t.Run("pdf", func(t *testing.T) {
		if _, err := exec.LookPath("pdfinfo"); err != nil {
			t.Skip("pdfinfo unavailable")
		}
		root := t.TempDir()
		db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		lib, err := Load(root, db)
		if err != nil {
			t.Fatal(err)
		}
		pdfData, err := os.ReadFile("../archive/testdata/colors.pdf")
		if err != nil {
			t.Fatal(err)
		}
		// Cross the fast-identity threshold with trailing comments. The byte
		// assertions cover Go reads only; pdfinfo may scan the entire file.
		padded := append(append([]byte{}, pdfData...), bytes.Repeat([]byte("\n%pad0123456789abcdef"), 60000)...)
		src := filepath.Join(root, "large.pdf")
		if err := os.WriteFile(src, padded, 0600); err != nil {
			t.Fatal(err)
		}
		var n int64
		lib.Scanner.ObserveIO = func(_ time.Duration, size int) { n += int64(size) }
		r, err := lib.Refresh()
		if err != nil || r.Opened != 1 || len(r.Errors) != 0 {
			t.Fatal(r, err)
		}
		if n <= 0 || n > 128<<10 {
			t.Fatalf("large PDF fingerprint read too many bytes: %d (file=%d)", n, len(padded))
		}
		book := lib.List()[0]
		if !strings.HasPrefix(book.digest, "pdf1:") || book.documentID == "" || book.Pages != 2 {
			t.Fatalf("unexpected PDF identity: %+v", book)
		}
		dest := filepath.Join(root, "moved.pdf")
		if err := os.Rename(src, dest); err != nil {
			t.Fatal(err)
		}
		n = 0
		if _, err := lib.Refresh(); err != nil {
			t.Fatal(err)
		}
		got, ok := lib.Lookup(book.ID)
		if !ok || got.Source != "moved.pdf" || n > 128<<10 {
			t.Fatalf("PDF move lost ID or read too much: ok=%v got=%+v bytes=%d", ok, got, n)
		}
	})
}

func TestUnchangedStartupUsesDeltaFastPath(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "a.cbz")
	dbPath := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := OpenDatabase(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Load(root, db); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.restoredIndex != nil {
		t.Fatal("clean restored catalog retained restoredIndex")
	}
	var revBefore int64
	if err := db.QueryRow("PRAGMA data_version").Scan(&revBefore); err != nil {
		t.Fatal(err)
	}
	report, err := reopened.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
	if err != nil || report.Opened != 0 || report.Books != 1 {
		t.Fatalf("unexpected unchanged startup scan: %+v %v", report, err)
	}
	if !reopened.startupChecked {
		t.Fatal("startupChecked was not marked after startup scan")
	}
}
