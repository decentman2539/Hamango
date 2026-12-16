package catalog

import (
	"context"
	"errors"
	"time"
)

// Called under lib.mu. With a subscriber, a manual edit can be queued by
// volume. A scan (or an edit before subscription) needs snapshot comparison.
func (lib *Library) booksChanged(id string) {
	if id == "" || lib.onBooksChanged == nil {
		lib.bookRevision++
	}
	if lib.onBooksChanged != nil {
		lib.onBooksChanged(id)
	}
}

// RunIndexes owns the server's single subscription. A buffered wake
// signal coalesces bursts; the actual work is tracked by revision and ID.
func (s *Tags) RunIndexes(ctx context.Context, lib *Library, report func(error)) {
	idx := &s.recommendations
	wake := make(chan struct{}, 1)
	lib.mu.Lock()
	idx.work.Lock()
	idx.wake = wake
	// Reserve the first build while loading tags. A request arriving during
	// this read should join it instead of starting a second full table read.
	reserved := idx.library == nil && idx.building == nil
	if reserved {
		idx.building = make(chan struct{})
	}
	lib.onBooksChanged = func(id string) { idx.enqueue(id, false) }
	idx.work.Unlock()
	lib.mu.Unlock()
	defer func() {
		lib.mu.Lock()
		idx.work.Lock()
		lib.onBooksChanged = nil
		idx.wake = nil
		idx.work.Unlock()
		lib.mu.Unlock()
	}()
	const coalesce = 25 * time.Millisecond
	retry := time.Second
	for {
		// Both indexes follow the same scan and metadata change notifications.
		// Keep retries independent: a failure must not prevent the other refresh.
		tagErr := s.WarmTagIndex(ctx)
		if reserved {
			idx.work.Lock()
			close(idx.building)
			idx.building = nil
			idx.work.Unlock()
			reserved = false
		}
		err := errors.Join(tagErr, s.WarmRecommendations(ctx, lib))
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if report != nil {
				report(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
			retry = min(30*time.Second, retry*2)
			continue
		}
		retry = time.Second
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(coalesce):
		}
	}
}

// WarmRecommendations also handles requests before the startup scan finishes.
func (s *Tags) WarmRecommendations(ctx context.Context, lib *Library) error {
	return s.ensureRecommendations(ctx, lib, recommendationInput{})
}

func (s *Tags) ensureRecommendations(ctx context.Context, lib *Library, source recommendationInput) error {
	idx := &s.recommendations
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		lib.mu.RLock()
		rev := lib.bookRevision
		source.excludeWork = lib.excludedFromWorks[source.library]
		lib.mu.RUnlock()
		idx.work.Lock()
		if idx.library == lib {
			if idx.revision == rev && idx.building == nil && len(idx.dirty) == 0 {
				idx.work.Unlock()
				return nil
			}
			// While the background worker catches up, unrelated reads can use
			// the previous snapshot. Wait for an edited source or a new book.
			_, pending := idx.dirty[source.id]
			_, loading := idx.loading[source.id]
			if source.id != "" && idx.wake != nil && !pending && !loading {
				idx.mu.RLock()
				b := idx.books[source.id]
				idx.mu.RUnlock()
				if b != nil && b.recommendationInput == source {
					idx.work.Unlock()
					return nil
				}
			}
		}
		if done := idx.building; done != nil {
			idx.work.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-done:
				continue
			}
		}
		idx.building = make(chan struct{})
		reset := idx.library != lib
		dirty := idx.dirty
		idx.loading = dirty
		idx.dirty = nil
		idx.work.Unlock()

		revision, err := s.buildRecommendations(ctx, lib, reset, dirty)
		idx.work.Lock()
		if err == nil {
			idx.library = lib
			idx.revision = revision
		} else if len(dirty) > 0 {
			if idx.dirty == nil {
				idx.dirty = dirty
			} else {
				for id, tags := range dirty {
					idx.dirty[id] = idx.dirty[id] || tags
				}
			}
		}
		idx.loading = nil
		close(idx.building)
		idx.building = nil
		idx.work.Unlock()
		if err != nil {
			return err
		}
		if source.id == "" {
			return nil
		}
	}
}
