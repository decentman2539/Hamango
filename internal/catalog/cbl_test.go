package catalog

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"

	"mangagopher/internal/archive"
)

func TestPreviewCBL(t *testing.T) {
	book := func(id string, library string, number string) Book {
		return Book{ID: id, LibraryID: library, Series: "Example", ComicInfo: archive.ComicInfo{Number: number}, Source: id + ".cbz"}
	}
	lib := Library{books: []Book{book("first", testLibrary, "01"), book("hidden", testOtherLibrary, "1"), book("second", testLibrary, "2"), book("copy", testLibrary, "2")}}
	result, err := lib.PreviewCBL(strings.NewReader(`<ReadingList><Name>My list</Name><Books><Book Series="Example" Number="2"/><Book Series="Example" Number="1"/><Book Series="Example" Number="3"/></Books></ReadingList>`), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "My list" || len(result.Entries) != 3 || len(result.Entries[0].Candidates) != 2 || len(result.Entries[1].Candidates) != 1 || result.Entries[1].Candidates[0].ID != "first" || len(result.Entries[2].Candidates) != 0 {
		t.Fatalf("unexpected preview: %+v", result)
	}
	for _, invalid := range []string{`<Books/>`, `<ReadingList><Books>`, `<ReadingList/> <Other/>`} {
		if _, err := lib.PreviewCBL(strings.NewReader(invalid), []string{testLibrary}); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}

func TestPreviewCBLCandidateBudget(t *testing.T) {
	book := Book{ID: "copy", LibraryID: testLibrary, Series: "Example", ComicInfo: archive.ComicInfo{Number: "1"}}
	lib := Library{books: make([]Book, 101)}
	for i := range lib.books {
		lib.books[i] = book
	}
	input := `<ReadingList><Books>` + strings.Repeat(`<Book Series="Example" Number="1"/>`, 100) + `</Books></ReadingList>`
	if _, err := lib.PreviewCBL(strings.NewReader(input), []string{testLibrary}); err == nil {
		t.Fatal("accepted more than 10000 candidate rows")
	}
}

func TestPreviewCBLExactNumbers(t *testing.T) {
	lib := Library{books: []Book{
		{ID: "correct", LibraryID: testLibrary, Series: "Example", ComicInfo: archive.ComicInfo{Number: "9007199254740992"}},
		{ID: "adjacent", LibraryID: testLibrary, Series: "Example", ComicInfo: archive.ComicInfo{Number: "9007199254740993"}},
	}}
	preview, err := lib.PreviewCBL(strings.NewReader(`<ReadingList><Books><Book Series="Example" Number="09007199254740992.00"/></Books></ReadingList>`), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	matches := preview.Entries[0].Candidates
	if len(matches) != 1 || matches[0].ID != "correct" {
		t.Fatalf("unexpected matches: %+v", matches)
	}
}

func TestPreviewCBLFileNameOnly(t *testing.T) {
	lib := Library{books: []Book{
		{ID: "one", LibraryID: testLibrary, Source: "First/Issue.cbz"},
		{ID: "two", LibraryID: testLibrary, Source: "Second/issue.zip"},
		{ID: "hidden", LibraryID: testOtherLibrary, Source: "Private/Issue.cbz"},
	}}
	input := `<ReadingList><Books><Book><FileName>D:\Comics\ISSUE.ZIP</FileName></Book></Books></ReadingList>`
	preview, err := lib.PreviewCBL(strings.NewReader(input), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	candidates := preview.Entries[0].Candidates
	if len(candidates) != 2 || candidates[0].ID != "one" || candidates[1].ID != "two" {
		t.Fatalf("expected two visible same-name candidates, got %+v", candidates)
	}
}

func TestPreviewCBLIncompleteMetadata(t *testing.T) {
	lib := Library{books: []Book{
		{ID: "original", LibraryID: testLibrary, Series: "Example", Source: "Example/Issue.cbz"},
		{ID: "other", LibraryID: testLibrary, Series: "Other", Source: "Other/Issue.cbz"},
	}}
	input := `<ReadingList><Books><Book Series="Example"><FileName>Example/Issue.cbz</FileName></Book><Book Number="1"><FileName>Other/Issue.cbz</FileName></Book></Books></ReadingList>`
	preview, err := lib.PreviewCBL(strings.NewReader(input), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"original", "other"} {
		matches := preview.Entries[i].Candidates
		if len(matches) != 1 || matches[0].ID != want {
			t.Fatalf("entry %d: expected %s, got %+v", i, want, matches)
		}
	}
}

func TestPreviewCBLUTF16(t *testing.T) {
	for _, order := range []interface {
		binary.ByteOrder
		binary.AppendByteOrder
	}{binary.LittleEndian, binary.BigEndian} {
		t.Run(order.String(), func(t *testing.T) {
			xml := `<?xml version="1.0" encoding="UTF-16"?><ReadingList><Name>中文书单 📚</Name><Books><Book Series="系列" Number="1"/></Books></ReadingList>`
			data := order.AppendUint16(nil, 0xfeff)
			for _, unit := range utf16.Encode([]rune(xml)) {
				data = order.AppendUint16(data, unit)
			}
			lib := Library{}
			preview, err := lib.PreviewCBL(bytes.NewReader(data), nil)
			if err != nil || preview.Name != "中文书单 📚" || len(preview.Entries) != 1 || preview.Entries[0].Series != "系列" {
				t.Fatalf("unexpected preview: %+v, %v", preview, err)
			}
		})
	}
}

func TestPreviewCBLPublicationYear(t *testing.T) {
	lib := Library{books: []Book{
		{ID: "old", LibraryID: testLibrary, Series: "Example", Source: "old.cbz", ComicInfo: archive.ComicInfo{Number: "1", ReleaseDate: "1990-01-01"}},
		{ID: "new", LibraryID: testLibrary, Series: "Example", Source: "new.cbz", ComicInfo: archive.ComicInfo{Number: "1", ReleaseDate: "2020-01-01"}},
	}}
	xml := `<ReadingList><Books><Book Series="Example" Number="1" Year="2020"/><Book Series="Example" Number="1" Year="2030"/><Book Series="Example" Number="1" Year="2020"><FileName>old.cbz</FileName></Book></Books></ReadingList>`
	preview, err := lib.PreviewCBL(strings.NewReader(xml), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"new"}, {"old", "new"}, {"old"}} {
		var got []string
		for _, candidate := range preview.Entries[i].Candidates {
			got = append(got, candidate.ID)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("entry %d: got %v, want %v", i, got, want)
		}
	}
}

func TestExportCBL(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	list := ReadList{Name: "中文 & 漫画", Books: []string{"second", "hidden", "offline", "first"}}
	if err := store.Save(&list); err != nil {
		t.Fatal(err)
	}
	lib := Library{books: []Book{
		{ID: "first", LibraryID: testLibrary, Source: "First.cbz"},
		{ID: "second", LibraryID: testLibrary, Series: "Example", Source: "Example/Second.cbz", ComicInfo: archive.ComicInfo{Number: "2", ReleaseDate: "2020-01-01"}},
		{ID: "hidden", LibraryID: testOtherLibrary, Source: "Hidden.cbz"},
		{ID: "copy", LibraryID: testLibrary, Series: "Example", Source: "Other/Second.cbz", ComicInfo: archive.ComicInfo{Number: "2", ReleaseDate: "2020-01-01"}},
		{ID: "case-copy", LibraryID: testLibrary, Series: "Example", Source: "example/Second.cbz", ComicInfo: archive.ComicInfo{Number: "2", ReleaseDate: "2020-01-01"}},
	}, byID: map[string]int{"first": 0, "second": 1, "hidden": 2}}
	data, err := store.ExportCBL(&lib, list.ID, []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := lib.PreviewCBL(bytes.NewReader(data), []string{testLibrary})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Name != list.Name || len(preview.Entries) != 2 || preview.Entries[0].Year != "2020" || preview.Entries[0].FileName != "Example/Second.cbz" || preview.Entries[1].FileName != "First.cbz" {
		t.Fatalf("unexpected export: %+v", preview)
	}
	for i, want := range []string{"second", "first"} {
		candidates := preview.Entries[i].Candidates
		if len(candidates) != 1 || candidates[0].ID != want {
			t.Fatalf("entry %d: %+v", i, candidates)
		}
	}
}

func TestPreviewCBLLargeList(t *testing.T) {
	const count = 2001
	lib := Library{}
	input := `<ReadingList><Books>` + strings.Repeat(`<Book Series="Example" Number="1"/>`, count) + `</Books></ReadingList>`
	preview, err := lib.PreviewCBL(strings.NewReader(input), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Entries) != count {
		t.Fatalf("got %d entries, want %d", len(preview.Entries), count)
	}
}
