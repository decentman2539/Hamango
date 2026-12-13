package catalog

import (
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

func TestDuplicateBooks(t *testing.T) {
	lib := &Library{books: []Book{
		{ID: "e", digest: "second"}, {ID: "d", digest: "second"},
		{ID: "b", LibraryID: testOtherLibrary, digest: "first"}, {ID: "a", LibraryID: testLibrary, digest: "first"},
		{ID: "c", digest: "unique"}, {ID: "f"}, {ID: "g"},
	}}
	var ids [][]string
	for _, group := range lib.DuplicateBooks() {
		var members []string
		for _, book := range group.Members {
			members = append(members, book.ID)
		}
		ids = append(ids, members)
	}
	if !reflect.DeepEqual(ids, [][]string{{"a", "b"}, {"d", "e"}}) {
		t.Fatalf("groups: %v", ids)
	}
}

func BenchmarkDuplicateBooks50K(b *testing.B) {
	lib := &Library{books: make([]Book, 50_000)}
	for i := range lib.books {
		digest := i
		if i >= 45_000 {
			digest -= 5000
		}
		lib.books[i] = Book{ID: strconv.Itoa(i), digest: strconv.Itoa(digest)}
	}
	if got := len(lib.DuplicateBooks()); got != 5000 {
		b.Fatalf("groups = %d", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lib.DuplicateBooks()
	}
}

func TestDuplicateBooksAfterMetadataEdit(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	fixture(t, root, "first.cbz")
	fixture(t, root, "second.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	groups := lib.DuplicateBooks()
	if len(groups) != 1 || len(groups[0].Members) != 2 {
		t.Fatalf("groups: %+v", groups)
	}
	original := groups[0].Members[0]
	title := "Updated title"
	if _, err := lib.SetMetadata(original.ID, MetadataEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if got := lib.DuplicateBooks()[0].Members[0].Title; got != title {
		t.Fatalf("title = %q", got)
	}
	if groups[0].Members[0] != original {
		t.Fatal("previous snapshot changed")
	}
}
