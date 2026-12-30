package catalog

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"hamango/internal/reader"
	"hamango/internal/scan"
)

func TestFirstIncrementalIncludesCheckpoints(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	var reads atomic.Int32
	startImageSearch(t, lib, t.TempDir(), testWorkPages(func(context.Context, Book, int) ([]byte, error) {
		reads.Add(1)
		return workImage(4, 6, false), nil
	}))
	fixture(t, root, "01.cbz")
	fixture(t, root, "02.cbz")
	report, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
	if err != nil || report.Books != 2 || len(report.ImageIDs) != 2 || report.ImageIDs[0] == report.ImageIDs[1] {
		t.Fatal("lost first-scan pages", report, err)
	}
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(func(string) bool { return true }).Indexed == 2 })
	if reads.Load() != 2 {
		t.Fatal("duplicate page reads across checkpoints", reads.Load())
	}
}

func TestActivationWithoutTaskStorage(t *testing.T) {
	_, lib, _, _, _ := recommendationFixture(t)
	jobs, err := scan.NewJobs(lib.db, lib.db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(t.TempDir(), jobs)
	if _, err := lib.db.Exec("CREATE TRIGGER fail_job BEFORE INSERT ON scan_jobs BEGIN SELECT RAISE(FAIL,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	select {
	case <-lib.imageSearch.wake:
		lib.buildImageIndex(context.Background(), testWorkPages(func(context.Context, Book, int) ([]byte, error) {
			return workImage(36, 6, false), nil
		}))
	default:
		t.Fatal("committed activation did not schedule page processing")
	}
	if status := lib.ImageSearchStatus(func(string) bool { return true }); status.Indexed != 2 {
		t.Fatal(status)
	}
}

func TestMatchDuringIndex(t *testing.T) {
	s, lib, _, _, _ := recommendationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}, 2), make(chan struct{})
	lib.BackgroundLimit = func() int { return 2 }
	raw := workImage(56, 9, false)
	stop := startImageSearch(t, lib, t.TempDir(), testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		entered <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-resume:
			return raw, nil
		}
	}))
	defer stop()
	setImageLibrary(t, lib, lib.primaryID, true)
	for range 2 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	count := make(chan string, 2)
	done := make(chan error, 1)
	go func() {
		done <- s.matchWorks(ctx, lib, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
			count <- b.ID
			return raw, nil
		}), &workCache{})
	}()
	select {
	case id := <-count:
		t.Error("duplicate read during search:", id)
	case <-time.After(60 * time.Millisecond):
	}
	close(resume)
	if err := <-done; err != nil || len(count) > 0 {
		t.Fatal("matcher did not reuse published prints", err, len(count))
	}
}

func TestScanIncludesPages(t *testing.T) {
	_, lib, root, _, _ := recommendationFixture(t)
	jobs, err := scan.NewJobs(lib.db, lib.db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(t.TempDir(), jobs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	gate := make(chan struct{})
	opened := make(chan string, 10)
	raw := workImage(36, 6, false)
	go func() {
		defer close(done)
		lib.RunImageSearch(ctx, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
			opened <- b.Source
			if b.Source == "added.cbz" {
				select {
				case <-gate:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return raw, nil
		}))
	}()
	defer func() { cancel(); jobs.Wait(); <-done }()
	workFixture(t, root, "not-yet-listed.cbz")
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(func(string) bool { return true }).Indexed == 3 })
	workFixture(t, root, "added.cbz")
	scope := scan.Scope{LibraryID: lib.primaryID}
	id, err := jobs.StartChanges(scope, scan.ChangeJob{Scheduled: true, Run: func(ctx context.Context, update func(scan.Progress)) (scan.Report, error) {
		return lib.ScanChanges(ctx, lib.primaryID, update, []string{"added.cbz"})
	}})
	if err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return len(opened) == 4 })
	jobs.Wait()
	st, err := jobs.Status(ctx, id)
	if err != nil || st.State != "running" || st.Progress == nil || st.Progress.Total != 1 || st.Progress.Phase != "imageIndex" {
		t.Fatal("scan finished before its own page work", st, err)
	}
	workFixture(t, root, "next.cbz")
	next, err := jobs.Start(scope, false)
	if err != nil {
		t.Fatal(err)
	}
	jobs.Wait()
	latest, err := jobs.Status(ctx, 0)
	if err != nil || latest.ID != next || latest.ScanRunning || latest.Running[next] == nil || latest.Running[next].Phase != "waitingPages" || latest.Running[id] == nil || len(lib.List()) != 5 {
		t.Fatal("next book should be visible before its page pass", latest, err)
	}
	close(gate)
	awaitIndex(t, func() bool { st, err := jobs.Status(ctx, next); return err == nil && st.State == "done" })
	h, n, err := jobs.History(ctx, scan.HistoryWindow{})
	if err != nil || n != 3 || h[0].ID != next || h[1].ID != id || h[1].Report.Opened != 1 || h[1].Report.Pages != 1 || h[0].Report.Indexed != 1 || h[2].Kind != scan.Full || h[2].Report.Opened != 1 || h[2].LibraryID != lib.primaryID || len(opened) != 5 {
		t.Fatal("missing or split scan results", h, err)
	}
	// Simulate a missing cache file without touching the source archive.
	b := lib.List()[0]
	if err := os.Remove(filepath.Join(lib.imageSearch.dir, newImageEntry(&b).name)); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []scan.Kind{scan.Scan, scan.Full, scan.Full} {
		scope.Kind = kind
		scanID, err := jobs.Start(scope, false)
		if err != nil {
			t.Fatal(err)
		}
		jobs.Wait()
		awaitIndex(t, func() bool { st, err := jobs.Status(ctx, scanID); return err == nil && st.State == "done" })
		if (kind == scan.Scan && len(opened) != 5) || (kind == scan.Full && len(opened) != 6) {
			t.Fatal("wrong repair scope", kind, len(opened))
		}
	}
}

func TestPageReservationReleased(t *testing.T) {
	for _, reason := range []string{"remove", "disable", "stop", "failed scan"} {
		t.Run(reason, func(t *testing.T) {
			_, lib, root, id, _ := recommendationFixture(t)
			setImageLibrary(t, lib, lib.primaryID, true)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if reason == "failed scan" {
				jobs, err := scan.NewJobs(lib.db, lib.db, lib.ScanLibraryWithProgress)
				if err != nil {
					t.Fatal(err)
				}
				lib.ConfigureImageSearch(t.TempDir(), jobs)
				workFixture(t, root, "added.cbz")
				_, err = jobs.StartChanges(scan.Scope{LibraryID: lib.primaryID}, scan.ChangeJob{Scheduled: true, Run: func(ctx context.Context, update func(scan.Progress)) (scan.Report, error) {
					r, err := lib.ScanChanges(ctx, lib.primaryID, update, []string{"added.cbz"})
					if err != nil || len(r.ImageIDs) != 1 {
						t.Error(r, err)
						return r, os.ErrInvalid
					}
					id = r.ImageIDs[0]
					return r, os.ErrInvalid
				}})
				if err != nil {
					t.Fatal(err)
				}
				jobs.Wait()
			} else {
				lib.ConfigureImageSearch(t.TempDir(), nil)
				lib.mu.Lock()
				wait := lib.pageWait(id)
				lib.mu.Unlock()
				if wait == nil {
					t.Fatal("missing planned page pass")
				}
				switch reason {
				case "remove":
					if err := lib.RemoveBook(ctx, id); err != nil {
						t.Fatal(err)
					}
				case "disable":
					setImageLibrary(t, lib, lib.primaryID, false)
				case "stop":
					stop, cancel := context.WithCancel(ctx)
					cancel()
					lib.RunImageSearch(stop, nil)
				}
				select {
				case <-wait:
				default:
					t.Fatal("background consumer still blocked")
				}
			}
			release, err := lib.AcquireBackgroundBook(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			release()
		})
	}
}

func TestBackgroundWaitCancellation(t *testing.T) {
	var lib Library
	hold, err := lib.AcquireBackgroundBook(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	free, err := lib.AcquireBackgroundBook(ctx, "b")
	if err != nil {
		t.Fatal("unrelated volume was blocked", err)
	}
	free()
	wait, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := lib.AcquireBackgroundBook(wait, "a"); done <- err }()
	stop()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("blocked after cancel")
	}
}

func sampleBooks(t testing.TB, n, pages int) (*Tags, *Library, *reader.Covers, workPreview) {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("Orbit %03d.cbz", i)))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for p := 0; p < pages; p++ {
			w, err := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%d.jpg", p+1), Method: zip.Store})
			if err != nil {
				t.Fatal(err)
			}
			im := image.NewGray(image.Rect(0, 0, 960, 1440))
			for k := range im.Pix {
				im.Pix[k] = byte(k/41 + (k%960)/7 + p*37 + i*29)
			}
			if err := jpeg.Encode(w, im, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenTags(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err = reader.New(s.db); err != nil {
		t.Fatal(err)
	}
	lib, err := Load(dir, s.db)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err = lib.UpdateLibrary(lib.primaryID, LibraryPatch{AutoCollections: &yes}); err != nil {
		t.Fatal(err)
	}
	c, err := reader.NewCovers(s.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.BindCoverSource(lib.CoverSource)
	lib.BackgroundLimit = c.BackgroundLimit
	if err = s.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	return s, lib, c, func(b Book, stamp string) WorkPreviews {
		return c.IndexPreviews(b.ID, b.Path, b.CoverVersion(b.FileVersion()), stamp)
	}
}

func TestMatchBeforeIndex(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		s, lib, c, preview := sampleBooks(t, 2, 4)
		lib.ConfigureImageSearch(t.TempDir(), nil)
		if enabled {
			setImageLibrary(t, lib, lib.primaryID, true)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var samples atomic.Int32
		done := make(chan error, 1)
		go func() {
			done <- s.matchWorks(ctx, lib, func(b Book, stamp string) WorkPreviews {
				samples.Add(1)
				return preview(b, stamp)
			}, &workCache{})
		}()
		if enabled {
			select {
			case err := <-done:
				t.Fatal("matcher read ahead of the page pass", err)
			case <-time.After(40 * time.Millisecond):
			}
			<-lib.imageSearch.wake
			lib.buildImageIndex(ctx, preview)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if (samples.Load() == 0) != enabled {
			t.Fatal("unexpected independent sampling", enabled, samples.Load())
		}
		if enabled {
			for _, b := range lib.List() {
				ready, err := c.WarmCover(ctx, b.ID, b.Path, b.FileVersion(), b.Pages)
				if !ready || err != nil {
					t.Fatal("page pass did not produce a ready cover", err)
				}
			}
		}
		stats, err := c.CacheStats(ctx)
		if err != nil || stats.Previews.Count != 8 {
			t.Fatal("unexpected shared previews", enabled, stats.Previews.Count, err)
		}
	}
}

type sampledWindow struct {
	*reader.IndexWindow
	seen *[]int
}

func (w sampledWindow) DecodePage(ctx context.Context, page int, decode func([]byte, image.Image) error) error {
	*w.seen = append(*w.seen, page)
	return w.IndexWindow.DecodePage(ctx, page, decode)
}

func TestMatchRetainsOnlySampledPages(t *testing.T) {
	s, lib, c, preview := sampleBooks(t, 1, 12)
	ctx := context.Background()
	var seen []int
	sample := func(b Book, stamp string) WorkPreviews {
		return sampledWindow{preview(b, stamp).(*reader.IndexWindow), &seen}
	}
	if err := s.matchWorks(ctx, lib, sample, &workCache{}); err != nil {
		t.Fatal(err)
	}
	stats, err := c.CacheStats(ctx)
	if err != nil || !slices.Equal(seen, []int{1, 2, 3, 4, 5}) || stats.Previews.Count != 5 {
		t.Fatal("expected one opening window only", seen, stats.Previews, err)
	}
	// Even after clearing previews, persisted fingerprints must be enough.
	if err := c.ClearCache(ctx, "previews", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.matchWorks(ctx, lib, func(b Book, stamp string) WorkPreviews {
		t.Error("reopened a book with persisted fingerprints")
		return preview(b, stamp)
	}, &workCache{}); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkMatchedImport(b *testing.B) {
	for range b.N {
		b.StopTimer()
		s, lib, c, preview := sampleBooks(b, 24, 12)
		lib.ConfigureImageSearch(b.TempDir(), nil)
		setImageLibrary(b, lib, lib.primaryID, true)
		<-lib.imageSearch.wake
		ctx := context.Background()
		b.StartTimer()
		matched := make(chan error, 1)
		go func() { matched <- s.matchWorks(ctx, lib, preview, &workCache{}) }()
		warmed := make(chan struct{})
		go func() {
			defer close(warmed)
			c.WarmBatch(ctx, <-lib.FileChanges(), lib.AcquireBackgroundBook)
		}()
		lib.buildImageIndex(ctx, preview)
		if err := <-matched; err != nil {
			b.Fatal(err)
		}
		<-warmed
		b.StopTimer()
		stats, err := c.CacheStats(ctx)
		if err != nil || stats.Previews.Count != 288 || lib.ImageSearchStatus(func(string) bool { return true }).Indexed != 24 {
			b.Fatal(stats, err)
		}
		b.ReportMetric(288*float64(b.N)/b.Elapsed().Seconds(), "pages/s")
	}
}

func TestCancelPageWorkAndRescan(t *testing.T) {
	_, lib, _, _, _ := recommendationFixture(t)
	jobs, err := scan.NewJobs(lib.db, lib.db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(t.TempDir(), jobs)
	setImageLibrary(t, lib, lib.primaryID, true)
	jobs.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, err := jobs.Status(ctx, 0)
	if err != nil || first == nil || first.Progress == nil || first.Progress.Phase != "waitingPages" {
		t.Fatal(first, err)
	}
	next, err := jobs.Start(scan.Scope{Kind: scan.Full}, false)
	if err != nil {
		t.Fatal(err)
	}
	jobs.Wait()
	if err := jobs.Cancel(next); err != nil {
		t.Fatal(err)
	}
	status, err := jobs.Status(ctx, next)
	if err != nil || status.State != "canceled" {
		t.Fatal(status, err)
	}
	ready := make(chan struct{}, 4)
	retry := make(chan struct{})
	raw := workImage(36, 6, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		lib.RunImageSearch(ctx, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
			select {
			case <-retry:
				return raw, nil
			default:
			}
			ready <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}))
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("no page read")
	}
	if err := jobs.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { s, e := jobs.Status(ctx, first.ID); return e == nil && s.State == "canceled" })
	lib.mu.RLock()
	waiting := len(lib.imageSearch.libraries[lib.primaryID].planned)
	lib.mu.RUnlock()
	if waiting != 0 {
		t.Fatal("stranded reservations", waiting)
	}
	if s := lib.ImageSearchStatus(func(string) bool { return true }); s.Indexed != 0 || s.Failed != 0 {
		t.Fatal(s)
	}

	close(retry)
	id, err := jobs.Start(scan.Scope{Kind: scan.Full}, true)
	if err != nil {
		t.Fatal(err)
	}
	jobs.Wait()
	awaitIndex(t, func() bool { s, e := jobs.Status(ctx, id); return e == nil && s.State == "done" })
	if s := lib.ImageSearchStatus(func(string) bool { return true }); s.Indexed != 2 || s.Failed != 0 {
		t.Fatal(s)
	}
}
