package main

import (
	"context"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func watchSources(ctx context.Context, ticks <-chan time.Time, sources func() ([]catalog.Source, error), watch func(context.Context, catalog.Source, bool)) {
	type registration struct {
		source catalog.Source
		cancel context.CancelFunc
		done   chan struct{}
	}
	active := map[string]registration{}
	defer func() {
		for _, entry := range active {
			entry.cancel()
			<-entry.done
		}
	}()
	initialized := false
	for ctx.Err() == nil {
		current, err := sources()
		if err != nil {
			obs.Event(ctx, "scan.watch_sources", time.Now(), err)
		} else {
			wanted := make(map[string]catalog.Source, len(current))
			for _, source := range current {
				wanted[source.ID] = source
			}
			for id, entry := range active {
				source, exists := wanted[id]
				select {
				case <-entry.done:
					entry.cancel()
					delete(active, id)
					continue
				default:
				}
				if !exists || source.Path != entry.source.Path || source.Name != entry.source.Name {
					entry.cancel()
					<-entry.done
					delete(active, id)
				}
			}
			for _, source := range current {
				if _, exists := active[source.ID]; exists {
					continue
				}
				watchCtx, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				active[source.ID] = registration{source, cancel, done}
				go func(source catalog.Source, reconcile bool) {
					defer close(done)
					watch(watchCtx, source, reconcile)
				}(source, initialized)
			}
			initialized = true
		}
		select {
		case _, ok := <-ticks:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
