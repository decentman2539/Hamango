package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSeriesMetadataScopedAndPersistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := t.TempDir()
	fixture(t, root, "Moon/01.cbz")
	lib, err := Load(root, s.db)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	fixture(t, other, "Moon/02.cbz")
	added, err := lib.AddLibrary("Other", other, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{LibraryID: lib.primaryID, Series: "Moon"}
	age, total := 0, 12
	want := SeriesMetadata{AgeRating: &age, TotalBookCount: &total, ReadingDirection: "rtl", Summary: "A journey", Publisher: "Small Press", Language: "zh", Status: "ONGOING"}
	want.Links = []SeriesLink{{Label: "官网", URL: "https://example.org/series"}}
	submitted := want
	submitted.Genres = []string{" Fantasy ", "fantasy", "", "科幻"}
	want.Genres = []string{"Fantasy", "科幻"}
	submitted.AlternateTitles = []string{" Lunar Atlas ", "", "月球图鉴", "Lunar Atlas"}
	want.AlternateTitles = []string{"Lunar Atlas", "月球图鉴"}
	if err = s.SaveSeriesMetadata(ref, submitted); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	read, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	got, err := read.SeriesMetadata(ref)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	if _, err := s.db.Exec(`CREATE TEMP TRIGGER reject_genre BEFORE INSERT ON series_genres
 WHEN NEW.genre_key='reject' BEGIN SELECT RAISE(ABORT,'simulated genre write failure'); END`); err != nil {
		t.Fatal(err)
	}
	failed := want
	failed.Summary = "Should roll back"
	failed.Genres = []string{"First insert", "Reject"}
	if err := s.SaveSeriesMetadata(ref, failed); err == nil {
		t.Fatal("expected the genre write to fail")
	}
	if got, err := read.SeriesMetadata(ref); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata after rollback: %+v, %v", got, err)
	}
	ctx := context.Background()
	otherRef := SeriesRef{LibraryID: added.ID, Series: "Moon"}
	if err := s.SaveSeriesMetadata(otherRef, SeriesMetadata{Genres: []string{"Mystery"}}); err != nil {
		t.Fatal(err)
	}
	options, err := read.ShelfGenres(ctx, []string{lib.primaryID}, "")
	if err != nil || !reflect.DeepEqual(options, []string{"Fantasy", "科幻"}) {
		t.Fatalf("scoped genres: %v, %v", options, err)
	}
	q := ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, AnyGenres: []string{" FANTASY ", "Mystery"}, Limit: 1}
	volumesByGenre, err := read.Shelf(ctx, q)
	if err != nil || volumesByGenre.Total != 2 || len(volumesByGenre.Items) != 1 {
		t.Fatalf("genre volume page: %+v, %v", volumesByGenre, err)
	}
	q.Offset = 1
	seriesByGenre, err := read.FilteredSeriesPage(ctx, q)
	if err != nil || seriesByGenre.Total != 2 || len(seriesByGenre.Items) != 1 || seriesByGenre.Items[0].LibraryID != max(lib.primaryID, added.ID) {
		t.Fatalf("genre series page: %+v, %v", seriesByGenre, err)
	}
	q.Libraries = []string{lib.primaryID}
	q.Offset = 0
	q.AnyGenres = []string{"Mystery"}
	volumesByGenre, err = read.Shelf(ctx, q)
	if err != nil || volumesByGenre.Total != 0 {
		t.Fatalf("restricted genre page: %+v, %v", volumesByGenre, err)
	}
	otherMetadata, err := read.SeriesMetadata(SeriesRef{LibraryID: added.ID, Series: "Moon"})
	if err != nil || !reflect.DeepEqual(otherMetadata.Genres, []string{"Mystery"}) {
		t.Fatalf("other library genres: %v, %v", otherMetadata.Genres, err)
	}
	for _, library := range []string{lib.primaryID, added.ID} {
		names, err := read.PublisherSuggestions(context.Background(), []string{library}, "Moon", "pRESS")
		if err != nil || (library == lib.primaryID && !reflect.DeepEqual(names, []string{"Small Press"})) || (library == added.ID && len(names) != 0) {
			t.Fatalf("publisher suggestions in library %s: %v, %v", library, names, err)
		}
	}
	names, err := read.PublisherSuggestions(context.Background(), []string{lib.primaryID}, "", "")
	if err != nil || !reflect.DeepEqual(names, []string{"Small Press"}) {
		t.Fatalf("default publisher suggestions: %v, %v", names, err)
	}
	for _, sample := range []struct {
		value   string
		library string
	}{{"0", lib.primaryID}, {"unrated", added.ID}} {
		page, err := read.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, AgeRating: sample.value, Limit: 1})
		if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].LibraryID != sample.library {
			t.Fatalf("age rating %q: %+v, %v", sample.value, page, err)
		}
	}
	statusFilter := ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, SeriesStatuses: []string{"ONGOING", "ENDED", "ONGOING"}, Limit: 1}
	statusPage, err := read.Shelf(context.Background(), statusFilter)
	if err != nil || statusPage.Total != 1 || len(statusPage.Items) != 1 || statusPage.Items[0].LibraryID != lib.primaryID {
		t.Fatalf("status filter: %+v, %v", statusPage, err)
	}
	statusFilter.SeriesStatuses = []string{"ONGOING", "invalid"}
	if _, err := read.FilteredSeriesPage(context.Background(), statusFilter); !errors.Is(err, ErrSeriesStatus) {
		t.Fatalf("invalid status: %v", err)
	}
	filter := ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, Search: "lUNAR aTLAS", Limit: 1}
	volumes, err := read.Shelf(context.Background(), filter)
	if err != nil || volumes.Total != 1 || len(volumes.Items) != 1 || volumes.Items[0].LibraryID != lib.primaryID {
		t.Fatalf("alias volume search: %+v, %v", volumes, err)
	}
	series, err := read.FilteredSeriesPage(context.Background(), filter)
	if err != nil || series.Total != 1 || len(series.Items) != 1 || series.Items[0].LibraryID != lib.primaryID {
		t.Fatalf("alias series search: %+v, %v", series, err)
	}
	for _, tc := range []struct {
		name                string
		scope               []string
		offset, total, rows int
	}{
		{"matching library", []string{lib.primaryID}, 0, 1, 1},
		{"same name outside scope", []string{added.ID}, 0, 0, 0},
		{"past last page", []string{lib.primaryID}, 1, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := read.SeriesPage(context.Background(), tc.scope, "月球图鉴", 1, tc.offset)
			if err != nil || page.Total != tc.total || len(page.Items) != tc.rows {
				t.Fatalf("alias series page: %+v, %v", page, err)
			}
		})
	}
	invalid := want
	invalid.Links = []SeriesLink{{Label: "不支持", URL: "javascript:alert(1)"}}
	if !errors.Is(s.SaveSeriesMetadata(ref, invalid), ErrSeriesLink) {
		t.Fatal("invalid series URL accepted")
	}
	age = -1
	if err := s.SaveSeriesMetadata(ref, want); err == nil {
		t.Fatal("negative rating accepted")
	}
	total = 0
	if err := s.SaveSeriesMetadata(ref, want); err == nil {
		t.Fatal("zero total accepted")
	}
	want.TotalBookCount = nil
	want.AgeRating = nil
	want.AlternateTitles = nil
	want.Links = nil
	want.Genres = nil
	if err := s.SaveSeriesMetadata(ref, want); err != nil {
		t.Fatal(err)
	}
	got, err = read.SeriesMetadata(ref)
	if err != nil || got.AgeRating != nil || got.TotalBookCount != nil || len(got.AlternateTitles) != 0 || len(got.Links) != 0 || len(got.Genres) != 0 {
		t.Fatal(got, err)
	}
	volumes, err = read.Shelf(context.Background(), filter)
	if err != nil || volumes.Total != 0 {
		t.Fatalf("cleared alias search: %+v, %v", volumes, err)
	}
	got, err = read.SeriesMetadata(SeriesRef{LibraryID: added.ID, Series: "Moon"})
	if err != nil || !reflect.DeepEqual(got, SeriesMetadata{Genres: []string{"Mystery"}}) {
		t.Fatal(got, err)
	}
	if err = s.SaveSeriesMetadata(SeriesRef{LibraryID: added.ID, Series: "Absent"}, want); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
