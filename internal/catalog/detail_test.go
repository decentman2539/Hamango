package catalog

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestBookDetailNavigationSnapshot(t *testing.T) {
	s, err := OpenTags(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(shelfSchema + `INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose) VALUES
 ('a','A0000001','S','10','',1,'',0), ('b','A0000001','S','第2卷','',1,'',0),
 ('h','A0000001','S','5','',1,'',1), ('x','B0000002','S','3','',1,'',0),
 ('c','A0000001','S','end','',1,'',0), ('d','A0000001','S','end','',1,'',0);`)
	check := func(id string, position int, prev, next string) {
		t.Helper()
		d, err := s.Detail(Book{ID: id, LibraryID: "A0000001", Series: "S"})
		if err != nil || d.Position != position || d.Previous != prev || d.Next != next {
			t.Fatalf("%s: position %d, prev %q next %q, err %v", id, d.Position, d.Previous, d.Next, err)
		}
	}
	warm := func() {
		t.Helper()
		if err := s.WarmTagIndex(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	check("a", 2, "b", "c")
	warm()
	check("a", 2, "b", "c")
	check("h", 1, "", "")
	check("c", 3, "a", "d")
	exec("UPDATE shelf SET loose=0 WHERE id='h'")
	check("a", 3, "h", "c")
	warm()
	check("a", 3, "h", "c")
	exec("UPDATE shelf SET title='1' WHERE id='c'")
	check("c", 1, "", "b")
	warm()
	check("c", 1, "", "b")
}

func TestInteractiveReadsWhileIndexConnectionBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	reads, err := OpenReadOnlyDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reads.Close()
	s, err := OpenTagsWithReader(path, reads)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec("PRAGMA journal_mode=WAL;" + shelfSchema + `INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES('a','A0000001','S','10','',1,'');`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	done := make(chan error, 1)
	go func() { _, err := s.Detail(Book{ID: "a", LibraryID: "A0000001", Series: "S"}); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("detail waits on background index connection")
	}
}
