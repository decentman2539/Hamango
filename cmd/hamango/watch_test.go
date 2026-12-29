package main

import (
	"context"
	"testing"
	"time"

	"hamango/internal/catalog"
)

func TestWatchSourcesReload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	active := watchSet{}
	events := make(chan string, 8)
	watch := func(ctx context.Context, w *libraryWatch) {
		source := w.source
		events <- source.Path
		<-ctx.Done()
		events <- "stop " + source.Path
	}
	active.sync(ctx, []catalog.Source{{ID: "A0000001", Path: "/old"}}, watch)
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
	current := active["A0000001"]
	active.sync(ctx, []catalog.Source{{ID: "A0000001", Path: "/old", Name: "Renamed"}}, watch)
	if active["A0000001"] != current || current.source.Name != "Renamed" {
		cancel()
		t.Fatal("renaming a library discarded its subscription or kept its stale name")
	}
	active.sync(ctx, []catalog.Source{{ID: "A0000001", Path: "/new"}}, watch)
	expect("stop /old")
	expect("/new")
	active.sync(ctx, nil, watch)
	expect("stop /new")
	cancel()
	if len(active) != 0 {
		t.Fatal("stale registration")
	}
}
