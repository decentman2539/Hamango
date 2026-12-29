package reader

import (
	"context"
	"path/filepath"
	"strings"

	"hamango/internal/archive"
)

func (w *IndexWindow) openVolume(ctx context.Context) error {
	if w.volume == nil {
		v, err := w.c.budget.openVolume(ctx, w.path, backfill)
		if err != nil {
			return err
		}
		w.volume = v
		w.solid = v.SolidReader()
	}
	return nil
}

// SourceOrder returns positions in pages, or nil for normal reading order.
// Keep ordinary ZIP books lazy so cache hits need no directory access.
func (w *IndexWindow) SourceOrder(ctx context.Context, pages []int) []int {
	if w.volume == nil {
		switch strings.ToLower(filepath.Ext(w.path)) {
		case ".rar", ".cbr":
			if w.openVolume(ctx) != nil {
				return nil
			}
		}
	}
	if w.solid == nil {
		return nil
	}
	return w.solid.PageOrder(pages)
}

// A parked stream still owns its dictionary reservation but never blocks
// a decoder. Reclaim under the budget lock before queuing or growing.
func (b *renderBudget) reclaimRAR(extra int64) {
	for s := range b.idleRAR {
		if b.memory.used+extra <= b.memory.limit {
			break
		}
		delete(b.idleRAR, s)
		s.Close()
		b.memory.release(archive.RARDictionary)
	}
}

func (b *renderBudget) takeRAR(s *archive.SolidReader) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.idleRAR[s]
	delete(b.idleRAR, s)
	return ok
}

func (b *renderBudget) parkRAR(ctx context.Context, s *archive.SolidReader, held int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := &b.memory
	if s.Active() && ctx.Err() == nil && q.readers.Len() == 0 && q.previews.Len() == 0 && len(b.idleRAR) < max(1, b.limits.Background) && (q.limit == 0 || q.limit >= archive.RARDictionary) {
		if b.idleRAR == nil {
			b.idleRAR = make(map[*archive.SolidReader]struct{})
		}
		b.idleRAR[s] = struct{}{}
		held -= archive.RARDictionary
	} else {
		s.Close()
	}
	if q.limit != 0 {
		q.release(held)
	}
}
