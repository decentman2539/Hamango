package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/reader"
)

// Different titles in these tests represent distinct files. The generic
// one-page archive is otherwise byte-identical across the whole fixture.
func workFixture(t *testing.T, root, name string) {
	t.Helper()
	archiveFixture(t, root, name, name)
}

func recommendationFixture(t *testing.T) (*Tags, *Library, string, string, string) {
	t.Helper()
	store, err := OpenTags(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err = reader.New(store.db); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	workFixture(t, root, "Forest.cbz")
	workFixture(t, root, "Moon.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := lib.UpdateLibrary(lib.primaryID, LibraryPatch{AutoCollections: &enabled}); err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	return store, lib, root, books[0].ID, books[1].ID
}

func awaitIndex(t *testing.T, ready func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !ready() {
		if time.Now().After(until) {
			t.Fatal("background index did not converge")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func runIndex(t *testing.T, s *Tags, lib *Library, report func(error)) {
	t.Helper()
	if report == nil {
		report = func(err error) { t.Errorf("refresh: %v", err) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.RunIndexes(ctx, lib, report)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("worker did not exit")
		}
	})
}

func TestRecommendationRequestDuringTagWarmup(t *testing.T) {
	s, lib, _, _, _ := recommendationFixture(t)
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := s.db.Stats().WaitCount
	runIndex(t, s, lib, nil)
	awaitIndex(t, func() bool { return s.db.Stats().WaitCount > waits })
	// A cancelled request must join the in-flight warmup without queuing a
	// competing read of the tag table or interrupting the background job.
	waits = s.db.Stats().WaitCount
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = s.WarmRecommendations(ctx, lib)
	if err != context.DeadlineExceeded || s.db.Stats().WaitCount != waits {
		t.Errorf("cold request queued an independent query: %v, waits=%d", err, s.db.Stats().WaitCount-waits)
	}
	conn.Close()
	awaitIndex(t, func() bool {
		idx := &s.recommendations
		idx.work.Lock()
		defer idx.work.Unlock()
		return idx.library == lib && idx.building == nil
	})
}

func TestRecommendationStartupTagSnapshot(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprint("changed=", change), func(t *testing.T) {
			s, lib, _, a, b := recommendationFixture(t)
			ctx := context.Background()
			for _, id := range []string{a, b} {
				if err := s.Replace(id, []string{"团队:Sky"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.WarmTagIndex(ctx); err != nil {
				t.Fatal(err)
			}
			if change {
				if err := s.Replace(b, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				// With a current snapshot no second read of the tag table is needed.
				if _, err := s.db.Exec("ALTER TABLE book_tags RENAME TO unavailable"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.WarmRecommendations(ctx, lib); err != nil {
				t.Fatal(err)
			}
			got, err := s.recommendations.rank(ctx, a, func(string) bool { return true }, 8)
			if err != nil || change && len(got) != 0 || !change && (len(got) != 1 || got[0].id != b || got[0].reason != "creator") {
				t.Fatalf("startup recommendations: %v, %v", got, err)
			}
		})
	}
}

func TestRecommendationBackgroundRefresh(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	// Editing two of ten books exercises incremental updates. Later removal
	// rebuilds the slots while preserving the other records.
	for i := range 8 {
		title := fmt.Sprintf("Island %d", i)
		metadataBook(t, filepath.Join(root, title+".cbz"), title, "")
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	runIndex(t, s, lib, nil)
	// Inspect the published index directly, never invoking the request path.
	idx := &s.recommendations
	match := func(reason string) bool {
		got, err := idx.rank(context.Background(), a, func(string) bool { return true }, 8)
		if err != nil {
			return false
		}
		if reason == "" {
			return len(got) == 0
		}
		return len(got) == 1 && got[0].id == b && got[0].reason == reason
	}
	awaitIndex(t, func() bool { return match("") })
	for _, id := range []string{a, b} {
		if err := s.Replace(id, []string{"女性:A", "男性:B"}); err != nil {
			t.Fatal(err)
		}
	}
	awaitIndex(t, func() bool { return match("tags") })
	title := "Forest 2"
	if _, err := lib.PatchMetadata(b, map[string]*string{"title": &title}); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return match("series") })
	if err := os.Remove(filepath.Join(root, "Moon.cbz")); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return match("") })
	// Distinct contents: identical archives may be reconciled as a rename.
	metadataBook(t, filepath.Join(root, "Forest 3.cbz"), "Forest 3", "")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool {
		got, err := idx.rank(context.Background(), a, func(string) bool { return true }, 8)
		return err == nil && len(got) == 1 && got[0].id != b && got[0].reason == "series"
	})
}

func TestRecommendationSourceChangedByScan(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	// Pause at the coalescing window so the request always arrives before
	// the worker starts. A rescan can change the title without changing IDs.
	s.recommendations.wake = make(chan struct{}, 1)
	metadataBook(t, filepath.Join(root, "Forest.cbz"), "Moon 2", "")
	if _, err := lib.RefreshLibraryMetadata(context.Background(), lib.primaryID); err != nil {
		t.Fatal(err)
	}
	items, err := s.Recommendations(ctx, lib, a, 1, func(string) bool { return true }, 8)
	if err != nil || len(items) != 1 || items[0].ID != b || items[0].Reason != "series" {
		t.Fatalf("stale source after rescan: %v, %v", items, err)
	}
}

// Occupy the one SQLite connection so a refresh cannot finish. A query with
// no matches needs no progress lookup and must still see the published index.
func TestRecommendationRefreshDoesNotBlockReaders(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	runIndex(t, s, lib, nil)
	idx := &s.recommendations
	awaitIndex(t, func() bool {
		_, err := idx.rank(context.Background(), a, func(string) bool { return true }, 8)
		return err == nil
	})
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := s.db.Stats().WaitCount
	idx.invalidate(b)
	awaitIndex(t, func() bool { return s.db.Stats().WaitCount > waits })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		items, err := s.Recommendations(ctx, lib, a, 1, func(string) bool { return true }, 8)
		if len(items) != 0 {
			err = fmt.Errorf("unexpected match during refresh: %v", items)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("query blocked behind background build")
	}
	// A second edit while the first batch is pending must not be cleared.
	if _, err := conn.ExecContext(ctx, "INSERT INTO book_tags VALUES(?, '团队:Sky'),(?, '团队:Sky')", a, b); err != nil {
		t.Fatal(err)
	}
	idx.invalidate(a)
	conn.Close()
	awaitIndex(t, func() bool {
		got, err := idx.rank(context.Background(), a, func(string) bool { return true }, 8)
		return err == nil && len(got) == 1 && got[0].id == b && got[0].reason == "creator"
	})
}

func TestRecommendationRetryPreservesPublishedIndex(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	for _, id := range []string{a, b} {
		if err := s.Replace(id, []string{"团队:Sky"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(b, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("ALTER TABLE book_tags RENAME TO unavailable"); err != nil {
		t.Fatal(err)
	}
	failed := make(chan struct{}, 1)
	runIndex(t, s, lib, func(error) {
		select {
		case failed <- struct{}{}:
		default:
		}
	})
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("missing refresh error")
	}
	count := func() int {
		matches, err := s.recommendations.rank(context.Background(), a, func(string) bool { return true }, 8)
		if err != nil {
			t.Fatal(err)
		}
		return len(matches)
	}
	if count() != 1 {
		t.Fatal("failed build replaced the published results")
	}
	if _, err := s.db.Exec("ALTER TABLE unavailable RENAME TO book_tags"); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return count() == 0 })
}
