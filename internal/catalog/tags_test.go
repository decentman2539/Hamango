package catalog

import (
	"path/filepath"
	"testing"
)

func TestPersistedTagIntersection(t *testing.T) {
	db := filepath.Join(t.TempDir(), "catalog.sqlite")
	store, err := OpenTags(db)
	if err != nil {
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
	match, err := store.Match([]string{"space", "lunar", "space"})
	if err != nil || len(match) != 1 || !match["a"] {
		t.Fatalf("intersection: %v, %v", match, err)
	}
	if err := store.Replace("a", nil); err != nil {
		t.Fatal(err)
	}
	match, err = store.Match([]string{"space", "lunar"})
	if err != nil || len(match) != 0 {
		t.Fatalf("cleared: %v, %v", match, err)
	}
}
