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
	if _, err = lib.AddLibrary("Other", other); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{LibraryID: 1, Series: "Moon"}
	age, total := 0, 12
	want := SeriesMetadata{AgeRating: &age, TotalBookCount: &total, ReadingDirection: "rtl", Summary: "A journey", Publisher: "Small Press", Language: "zh", Status: "ONGOING"}
	want.Links = []SeriesLink{{Label: "官网", URL: "https://example.org/series"}}
	submitted := want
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
	for _, library := range []int64{1, 2} {
		names, err := read.PublisherSuggestions(context.Background(), []int64{library}, "Moon", "pRESS")
		if err != nil || (library == 1 && !reflect.DeepEqual(names, []string{"Small Press"})) || (library == 2 && len(names) != 0) {
			t.Fatalf("publisher suggestions in library %d: %v, %v", library, names, err)
		}
	}
	names, err := read.PublisherSuggestions(context.Background(), []int64{1}, "", "")
	if err != nil || !reflect.DeepEqual(names, []string{"Small Press"}) {
		t.Fatalf("default publisher suggestions: %v, %v", names, err)
	}
	for _, sample := range []struct {
		value   string
		library int64
	}{{"0", 1}, {"unrated", 2}} {
		page, err := read.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []int64{1, 2}, AgeRating: sample.value, Limit: 1})
		if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].LibraryID != sample.library {
			t.Fatalf("age rating %q: %+v, %v", sample.value, page, err)
		}
	}
	statusFilter := ShelfFilter{Libraries: []int64{1, 2}, SeriesStatuses: []string{"ONGOING", "ENDED", "ONGOING"}, Limit: 1}
	statusPage, err := read.Shelf(context.Background(), statusFilter)
	if err != nil || statusPage.Total != 1 || len(statusPage.Items) != 1 || statusPage.Items[0].LibraryID != 1 {
		t.Fatalf("status filter: %+v, %v", statusPage, err)
	}
	statusFilter.SeriesStatuses = []string{"ONGOING", "invalid"}
	if _, err := read.FilteredSeriesPage(context.Background(), statusFilter); !errors.Is(err, ErrSeriesStatus) {
		t.Fatalf("invalid status: %v", err)
	}
	filter := ShelfFilter{Libraries: []int64{1, 2}, Search: "lUNAR aTLAS", Limit: 1}
	volumes, err := read.Shelf(context.Background(), filter)
	if err != nil || volumes.Total != 1 || len(volumes.Items) != 1 || volumes.Items[0].LibraryID != 1 {
		t.Fatalf("alias volume search: %+v, %v", volumes, err)
	}
	series, err := read.FilteredSeriesPage(context.Background(), filter)
	if err != nil || series.Total != 1 || len(series.Items) != 1 || series.Items[0].LibraryID != 1 {
		t.Fatalf("alias series search: %+v, %v", series, err)
	}
	for _, tc := range []struct {
		name                string
		scope               []int64
		offset, total, rows int
	}{
		{"matching library", []int64{1}, 0, 1, 1},
		{"same name outside scope", []int64{2}, 0, 0, 0},
		{"past last page", []int64{1}, 1, 1, 0},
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
	if err := s.SaveSeriesMetadata(ref, want); err != nil {
		t.Fatal(err)
	}
	got, err = read.SeriesMetadata(ref)
	if err != nil || got.AgeRating != nil || got.TotalBookCount != nil || len(got.AlternateTitles) != 0 || len(got.Links) != 0 {
		t.Fatal(got, err)
	}
	volumes, err = read.Shelf(context.Background(), filter)
	if err != nil || volumes.Total != 0 {
		t.Fatalf("cleared alias search: %+v, %v", volumes, err)
	}
	got, err = read.SeriesMetadata(SeriesRef{LibraryID: 2, Series: "Moon"})
	if err != nil || !reflect.DeepEqual(got, SeriesMetadata{}) {
		t.Fatal(got, err)
	}
	if err = s.SaveSeriesMetadata(SeriesRef{LibraryID: 2, Series: "Absent"}, want); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
