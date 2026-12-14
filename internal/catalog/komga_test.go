package catalog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testDictionary = `{"version":1,"namespaces":{
 "language":{"name":"语言","tags":{"chinese":"汉语","old english":"古英语"}},
 "other":{"name":"其他","tags":{"chinese":"中式"}}
}}`

func TestKomgaImportAndTags(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "S/One + 1.cbz")
	fixture(t, root, "S/Two.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	title := "本地"
	if _, err = lib.PatchMetadata(book.ID, map[string]*string{"title": &title}); err != nil {
		t.Fatal(err)
	}
	if err = store.Replace(book.ID, []string{"本地"}); err != nil {
		t.Fatal(err)
	}
	row := KomgaBook{Library: "我的书库", Source: book.Source, Bytes: book.Bytes, Added: "2021-01-02 03:04:05.123456", Updated: "2021-05-02 03:04:05", MetadataUpdated: "2021-07-02 03:04:05", Title: "来源", ReleaseDate: "2020-02-29", Authors: map[string][]string{"writer": {"甲", "乙"}}, Tags: []string{"language:CHINESE | note", "语言:汉语", "other:chinese", "unknown:chinese"}}
	encode := func(r KomgaBook) string {
		b, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		return string(b) + "\n"
	}
	run := func(data string, apply bool) KomgaReport {
		t.Helper()
		report, e := ImportKomga(store.db, strings.NewReader(data), []byte(testDictionary), apply)
		if e != nil {
			t.Fatal(e)
		}
		return report
	}
	data := encode(row)
	if r := run(data, false); r.Matched != 1 || r.Changed != 1 {
		t.Fatal(r)
	}
	if r := run(data+data, true); r.Matched != 0 || r.Ambiguous != 2 {
		t.Fatal(r)
	}
	bad := row
	bad.Bytes++
	if r := run(encode(bad), true); r.SizeMismatch != 1 {
		t.Fatal(r)
	}
	if r := run(data, true); r.Changed != 1 || r.TagsAdded != 3 {
		t.Fatal(r)
	}
	if r := run(data, true); r.Changed != 0 || r.TagsAdded != 0 {
		t.Fatal(r)
	}
	if err = os.Rename(filepath.Join(root, book.Source), filepath.Join(root, "S/Moved.cbz")); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := lib.Lookup(book.ID)
	if !ok || got.Title != title || got.Writer != "甲, 乙" || got.ReleaseDate != row.ReleaseDate || got.Modified != book.Modified || got.Added != time.Date(2021, 1, 2, 3, 4, 5, 123456000, time.UTC).UnixMilli() || got.Updated != "2021-05-02T03:04:05Z" || got.MetadataUpdated != "2021-07-02T03:04:05Z" {
		t.Fatalf("restored %+v", got)
	}
	got, err = lib.PatchMetadata(book.ID, map[string]*string{"title": nil})
	if err != nil || got.Title != row.Title {
		t.Fatalf("unlock %+v %v", got, err)
	}
	if err = store.ApplyChanges(book.ID, TagChanges{Remove: []string{"language:chinese"}, Add: []string{"Language:OLD_English"}}); err != nil {
		t.Fatal(err)
	}
	detail, err := store.Detail(got)
	if err != nil || !slices.Equal(detail.Book.Tags, []string{"unknown:chinese", "其他:中式", "本地", "语言:古英语"}) {
		t.Fatalf("%+v %v", detail.Book.Tags, err)
	}
	ctx := context.Background()
	if err = store.Replace(lib.List()[1].ID, []string{"本地"}); err != nil {
		t.Fatal(err)
	}
	popular, err := store.PopularTags(ctx, []string{lib.primaryID}, "S", "", "", 1)
	if err != nil || !popular.HasMore || !slices.Equal(popular.Items, []string{"本地"}) || popular.Counts["本地"] != 2 {
		t.Fatalf("popular %+v %v", popular, err)
	}
	next, err := store.PopularTags(ctx, []string{lib.primaryID}, "S", "", "本地", 2)
	if err != nil || !next.HasMore || !slices.Equal(next.Items, []string{"unknown:chinese", "其他:中式"}) {
		t.Fatalf("popular next %+v %v", next, err)
	}
	if _, err = store.db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('hidden','B0000002','S','H','h',1,'')"); err != nil {
		t.Fatal(err)
	}
	if err = store.Replace("hidden", []string{"language:old english", "language:chinese"}); err != nil {
		t.Fatal(err)
	}
	tags, err := store.ShelfTags(ctx, []string{lib.primaryID}, "S", "LANGUAGE:old_eng", "", 24)
	if err != nil || !slices.Equal(tags.Items, []string{"语言:古英语"}) || tags.Counts["语言:古英语"] != 1 {
		t.Fatalf("tags %+v %v", tags, err)
	}
	query := ShelfFilter{Libraries: []string{lib.primaryID}, Tags: []string{"language:old_english", "语言:古英语"}, Sort: "updated-asc", Limit: 24}
	page, err := store.Shelf(ctx, query)
	if err != nil || page.Total != 1 || page.Items[0].ID != book.ID {
		t.Fatalf("%+v %v", page, err)
	}
	query.ExcludedTags = []string{"other:chinese"}
	series, err := store.FilteredSeriesPage(ctx, query)
	if err != nil || series.Total != 0 {
		t.Fatalf("%+v %v", series, err)
	}
}

func TestKomgaInvalidDateRollsBack(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "One.cbz")
	fixture(t, root, "Two.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	var input strings.Builder
	for i, b := range lib.List() {
		entry := KomgaBook{Library: "我的书库", Source: b.Source, Bytes: b.Bytes, Added: "2021-01-02 03:04:05", Updated: "2022-01-02 03:04:05", MetadataUpdated: "2022-01-02 03:04:05", Tags: []string{"new"}}
		if i == 1 {
			entry.ReleaseDate = "2025-02-29"
		}
		if err = json.NewEncoder(&input).Encode(entry); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = ImportKomga(store.db, strings.NewReader(input.String()), nil, true); err == nil {
		t.Fatal("accepted invalid date")
	}
	var count int
	if err = store.db.QueryRow("SELECT COUNT(*) FROM book_tags").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	// The offline importer may be the first process to open a pre-upgrade catalog.
	downgradeShelfKind(t, store.db)
	valid := strings.ReplaceAll(input.String(), "2025-02-29", "2025-02-28")
	for _, apply := range []bool{false, true} {
		report, err := ImportKomga(store.db, strings.NewReader(valid), nil, apply)
		if err != nil || report.Matched != 2 {
			t.Fatal(report, err)
		}
		if err := store.db.QueryRow("SELECT count(*) FROM pragma_table_info('shelf') WHERE name='loose'").Scan(&count); err != nil || (count == 1) != apply {
			t.Fatal("unexpected migration state", count, err)
		}
	}
	page, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Mixed: true, Limit: 24})
	if err != nil || page.MixedTotals == nil || page.BookTotal != 2 || page.SeriesTotal != 0 {
		t.Fatal(page, err)
	}
}

func TestDictionaryInstalledAfterManualTags(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = Load(t.TempDir(), store.db); err != nil {
		t.Fatal(err)
	}
	if err = store.Replace("existing", []string{"language:chinese", "语言:汉语", "Language:OLD_English", "unsupported:chinese"}); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{false, true} {
		if _, err = ImportKomga(store.db, strings.NewReader(""), []byte(testDictionary), apply); err != nil {
			t.Fatal(err)
		}
		got, err := store.VolumeTags(context.Background(), []string{"existing"})
		if err != nil {
			t.Fatal(err)
		}
		if !apply && len(got["existing"]) != 4 {
			t.Fatal("preview changed tags")
		}
		if apply && !slices.Equal(got["existing"], []string{"unsupported:chinese", "语言:古英语", "语言:汉语"}) {
			t.Fatal(got)
		}
	}
}
