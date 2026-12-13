package main

import (
	"context"
	"testing"
	"time"

	"mangagopher/internal/catalog"
)

func TestWatchSourcesReload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ticks := make(chan time.Time)
	configs := make(chan []catalog.Source, 1)
	configs <- []catalog.Source{{ID: "A000000000001", Path: "/old"}}
	events := make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchSources(ctx, ticks, func() ([]catalog.Source, error) { return <-configs, nil }, func(ctx context.Context, source catalog.Source, reconcile bool) {
			if reconcile {
				events <- "reconcile " + source.Path
			} else {
				events <- source.Path
			}
			<-ctx.Done()
			events <- "stop " + source.Path
		})
	}()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("missing %q", want)
		}
	}
	expect("/old")
	configs <- []catalog.Source{{ID: "A000000000001", Path: "/new"}}
	ticks <- time.Now()
	expect("stop /old")
	expect("reconcile /new")
	configs <- nil
	ticks <- time.Now()
	expect("stop /new")
	cancel()
	<-done
}
