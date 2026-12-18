package catalog

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPersistedTagIntersection(t *testing.T) {
	db := filepath.Join(t.TempDir(), "catalog.sqlite")
	store, err := OpenTags(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','S','A','a',2,''),('b','A0000001','S','B','b',2,''),('c','A0000001','S','C','c',2,'')"); err != nil {
		t.Fatal(err)
	}
	for id, tags := range map[string][]string{"a": {"space", " lunar ", "space"}, "b": {"space"}, "c": {"lunar"}} {
		if err := store.Replace(id, tags); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	store, err = OpenTags(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	filter := ShelfFilter{Libraries: []string{testLibrary}, Tags: []string{"space", "lunar", "space"}, Limit: 24}
	match, err := store.Shelf(context.Background(), filter)
	if err != nil || match.Total != 1 || len(match.Items) != 1 || match.Items[0].ID != "a" {
		t.Fatalf("intersection: %v, %v", match, err)
	}
	if err := store.Replace("a", nil); err != nil {
		t.Fatal(err)
	}
	match, err = store.Shelf(context.Background(), filter)
	if err != nil || match.Total != 0 || len(match.Items) != 0 {
		t.Fatalf("cleared: %v, %v", match, err)
	}
}
