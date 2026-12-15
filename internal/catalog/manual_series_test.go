package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManualSeriesDuringScan(t *testing.T) {
	tags, lib, root, a, b := recommendationFixture(t)
	c, err := NewCollections(tags.db)
	if err != nil {
		t.Fatal(err)
	}
	row := ReadList{Name: "Two volumes", Books: []string{a, b}}
	lib.scanMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := c.ChangeManualSeries(tags, row, false)
		done <- err
	}()
	select {
	case err := <-done:
		lib.scanMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		lib.scanMu.Unlock()
		<-done
		t.Fatal("editing waits for the entire traversal")
	}
	row = c.manualSnapshot()[0]
	book, _ := lib.Lookup(b)
	if err = os.Remove(filepath.Join(root, book.Source)); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	row.Name = "Renamed"
	if _, err = c.ChangeManualSeries(tags, row, false); err != nil {
		t.Fatalf("must retain the existing offline volume: %v", err)
	}
	if _, err = c.ChangeManualSeries(tags, ReadList{Name: "New", Books: row.Books}, false); !errors.Is(err, ErrInvalidList) {
		t.Fatalf("new offline member: %v", err)
	}
	if rows, err := c.works.All(); err != nil || len(rows) != 1 || len(rows[0].Books) != 2 || rows[0].Name != row.Name {
		t.Fatalf("unexpected stored rows: %+v, %v", rows, err)
	}
}
