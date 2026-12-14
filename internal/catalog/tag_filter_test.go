package catalog

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestTagCompletionAndMixedSearch(t *testing.T) {
	s, err := OpenTags(filepath.Join(t.TempDir(), "search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.db.Exec(shelfSchema + `
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES
 ('a','A0000001','S','第1回 星图','第1回 星图',1,''),
 ('b','A0000001','S','第2回','第2回',1,''),
 ('c','A0000001','T','星图','星图',1,''),
 ('d','B0000002','T','星图','星图',1,'');
 INSERT INTO book_tags VALUES ('a','角色:小巨人'),('a','蓝'),('b','角色:小巨人'),('b','其它:巨大'),('c','蓝'),('d','角色:巨像');
 INSERT INTO tag_aliases VALUES ('character:little giant','角色:小巨人');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	libs := []string{testLibrary}
	first, err := s.PopularTags(ctx, libs, "", "巨", "", 1)
	if err != nil || !slices.Equal(first.Items, []string{"角色:小巨人"}) || first.Counts["角色:小巨人"] != 2 || !first.HasMore || first.Aliases["角色:小巨人"] != "character:little giant" {
		t.Fatalf("%+v %v", first, err)
	}
	next, err := s.PopularTags(ctx, libs, "", "巨", first.Items[0], 1)
	if err != nil || !slices.Equal(next.Items, []string{"其它:巨大"}) || next.HasMore {
		t.Fatalf("%+v %v", next, err)
	}
	en, err := s.PopularTags(ctx, libs, "S", "TLE_GI", "", 24)
	if err != nil || !slices.Equal(en.Items, first.Items) {
		t.Fatalf("%+v %v", en, err)
	}
	invalid, err := s.PopularTags(ctx, libs, "", "巨", "蓝", 24)
	if err != nil || len(invalid.Items) != 0 {
		t.Fatalf("cursor outside search: %+v %v", invalid, err)
	}
	q := ShelfFilter{Libraries: libs, Search: "星图", Tags: []string{"蓝", "角色:小巨人"}, ExcludedTags: []string{"其它:巨大"}, Limit: 24}
	p, err := s.Shelf(ctx, q)
	if err != nil || p.Total != 1 || len(p.Items) != 1 || p.Items[0].ID != "a" {
		t.Fatalf("%+v %v", p, err)
	}
	q.Tags = []string{"其它:巨大"}
	q.ExcludedTags = nil
	series, err := s.FilteredSeriesPage(ctx, q)
	if err != nil || series.Total != 0 {
		t.Fatalf("terms on different volumes: %+v %v", series, err)
	}
}

func TestTagFilterSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.db")
	s, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(shelfSchema + `
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose) VALUES
 ('a','A0000001','S','10','',1,'',0),('b','A0000001','S','2','',1,'',0),
 ('c','A0000001','S','S','',1,'',1),('d','B0000002','S','1','',1,'',0),
 ('e','A0000001','T','9','',1,'',0);
 INSERT INTO book_tags VALUES ('a','A'),('a','B'),('b','A'),('b','B'),('c','A'),('d','secret'),('d','A'),('offline','A');
 INSERT INTO tag_aliases VALUES('artist:x y','A');`)
	ctx := context.Background()
	q := ShelfFilter{Libraries: []string{testLibrary, testLibrary}, Tags: []string{"A", "artist:X_Y", "B"}, Limit: 1}
	check := func(total int, ids ...string) {
		t.Helper()
		p, err := s.Shelf(ctx, q)
		var got []string
		for _, item := range p.Items {
			got = append(got, item.ID)
		}
		if err != nil || p.Total != total || !slices.Equal(got, ids) {
			t.Fatalf("got %+v %v, want %d %v", p, err, total, ids)
		}
	}
	check(2, "b")
	q.Offset = 1
	check(2, "a")
	q.Offset = 2
	check(2)
	q.Offset = 0
	q.Limit = 24
	q.Sort = "title"
	check(2, "a", "b")
	q.Sort = ""
	q.Tags = nil
	q.AnyTags = []string{"B", "A"}
	q.ExcludedTags = []string{"B"}
	check(1, "c")
	q.Series = "S"
	check(0)
	q.Series = ""
	q.AnyTags = nil
	check(2, "c", "e")
	q.ExcludedTags = nil
	q.Tags = []string{"A"}
	check(3, "b", "a", "c")
	popular := func(n int) {
		t.Helper()
		p, e := s.PopularTags(ctx, q.Libraries, "", "", "", 1)
		if e != nil || !slices.Equal(p.Items, []string{"A"}) || p.Counts["A"] != n || !p.HasMore {
			t.Fatalf("popular %+v %v", p, e)
		}
		next, e := s.PopularTags(ctx, q.Libraries, "", "", "A", 1)
		if e != nil || !slices.Equal(next.Items, []string{"B"}) || next.HasMore {
			t.Fatalf("cursor %+v %v", next, e)
		}
		hidden, e := s.PopularTags(ctx, q.Libraries, "", "", "secret", 1)
		if e != nil || len(hidden.Items) != 0 {
			t.Fatalf("hidden cursor %+v %v", hidden, e)
		}
	}
	popular(3)
	exec("BEGIN; DELETE FROM book_tags; DELETE FROM shelf; ROLLBACK")
	check(3, "b", "a", "c")
	exec("UPDATE shelf SET title='20' WHERE id='b'; UPDATE shelf SET library_id='B0000002' WHERE id='c'")
	check(2, "a", "b")
	popular(2)
	if err := s.ApplyChanges("e", TagChanges{Add: []string{"A"}}); err != nil {
		t.Fatal(err)
	}
	check(3, "a", "b", "e")
	exec("DELETE FROM shelf WHERE id='a'; UPDATE book_tags SET tag='C' WHERE book_id='e'")
	check(1, "b")
	exec("UPDATE tag_aliases SET tag='C'")
	p, err := s.ShelfTags(ctx, q.Libraries, "", "artist:x_y", "", 24)
	if err != nil || !slices.Equal(p.Items, []string{"C"}) || p.Counts["C"] != 1 || p.Aliases["C"] != "artist:x y" {
		t.Fatalf("alias %+v %v", p, err)
	}
}

// After warming, a different combination must not count or probe memberships
// again. Renaming the table on this isolated fixture makes such reads fail.
func TestWarmTagQueriesReuseMemberships(t *testing.T) {
	s, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec(shelfSchema + `
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','S','2','',1,'');
 INSERT INTO book_tags VALUES ('a','A'),('a','B');`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	scope := []string{testLibrary}
	if _, err := s.PopularTags(ctx, scope, "", "", "", 24); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("ALTER TABLE book_tags RENAME TO unavailable"); err != nil {
		t.Fatal(err)
	}
	p, err := s.Shelf(ctx, ShelfFilter{Libraries: scope, Tags: []string{"A", "B"}, ExcludedTags: []string{"C"}, Limit: 24})
	if err != nil || p.Total != 1 || len(p.Items) != 1 || p.Items[0].ID != "a" {
		t.Fatalf("warm %+v %v", p, err)
	}
}

func TestTagIndexBackgroundAndReadSort(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	runIndex(t, s, lib, nil)
	awaitIndex(t, func() bool { return s.filter.Load() != nil })
	initial := s.filter.Load()
	if err := s.Replace(a, []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(b, []string{"B"}); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return len(s.filter.Load().postings["B"]) == 2 })
	if len(initial.postings) != 0 {
		t.Fatal("published snapshot mutated")
	}
	prev := s.filter.Load()
	if err := s.Replace(b, []string{"C"}); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return len(s.filter.Load().postings["B"]) == 1 })
	if len(prev.postings["B"]) != 2 {
		t.Fatal("stale reader saw partial changes")
	}
	q := ShelfFilter{Libraries: []string{lib.primaryID}, Tags: []string{"A", "missing"}, Sort: "read-desc", Limit: 24}
	page, err := s.FilteredSeriesPage(context.Background(), q)
	if err != nil || page.Total != 0 {
		t.Fatalf("read order with no matches %+v %v", page, err)
	}
}
