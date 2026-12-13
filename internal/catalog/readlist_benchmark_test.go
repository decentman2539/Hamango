package catalog

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkReadListSummaries(b *testing.B) {
	for _, listCount := range []int{1, 1000} {
		b.Run(fmt.Sprintf("%d-lists", listCount), func(b *testing.B) {
			db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog"))
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			lists, err := NewReadLists(db)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := db.Exec(shelfSchema); err != nil {
				b.Fatal(err)
			}
			var books []string
			for i := 0; i < 64; i++ {
				id := fmt.Sprint(i)
				books = append(books, id)
				if _, err := db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES (?,?,'','','',1,'')", id, []string{testLibrary, testOtherLibrary}[i%2]); err != nil {
					b.Fatal(err)
				}
			}
			raw, err := json.Marshal(books)
			if err != nil {
				b.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			for i := 1; i <= listCount; i++ {
				if _, err := tx.Exec("INSERT INTO readlists(id,revision,name,books) VALUES (?,1,?,?)", i, fmt.Sprintf("List %04d", i), string(raw)); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			for _, query := range []struct {
				name string
				id   int64
				rows int
			}{{"detail", int64(listCount), 1}, {"directory", 0, listCount}} {
				b.Run(query.name, func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						rows, err := lists.Summaries(query.id, false, []string{testLibrary})
						if err != nil || len(rows) != query.rows || rows[0].Count != 32 {
							b.Fatal(len(rows), err)
						}
					}
				})
			}
		})
	}
}

func benchmarkMemberFixture(b *testing.B) (*ReadLists, int64) {
	b.Helper()
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	lists, err := NewReadLists(db)
	if err != nil {
		b.Fatal(err)
	}
	if _, err = db.Exec(shelfSchema + `WITH RECURSIVE nums(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n<50000
	) INSERT INTO shelf(id,library_id,series,title,search,pages,modified) SELECT CAST(n AS TEXT),CASE n%2 WHEN 0 THEN 'A000000000001' ELSE 'B000000000002' END,'','','',1,'' FROM nums`); err != nil {
		b.Fatal(err)
	}
	list := ReadList{Name: "Ordered"}
	for i := 128; i > 0; i-- {
		list.Books = append(list.Books, fmt.Sprint(i))
	}
	if err := lists.Save(&list); err != nil {
		b.Fatal(err)
	}
	return lists, list.ID
}

func BenchmarkReadListReading(b *testing.B) {
	lists, id := benchmarkMemberFixture(b)
	if _, err := lists.db.Exec(`CREATE TABLE progress(user_id INTEGER,book_id TEXT,page INTEGER,read_at INTEGER, PRIMARY KEY(user_id,book_id));
 UPDATE shelf SET pages=3 WHERE id IN ('125','126','128');
 INSERT INTO progress VALUES(7,'126',2,2),(7,'125',2,3),(7,'128',1,1);
 DELETE FROM shelf WHERE id='128';`); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entry, err := lists.Reading(id, 7, []string{testLibrary})
		if err != nil || entry.BookID != "126" || entry.Page != 2 {
			b.Fatal(entry, err)
		}
	}
}

func BenchmarkReadListMemberPage(b *testing.B) {
	lists, id := benchmarkMemberFixture(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ids, err := lists.MemberIDs(id, 24, false, []string{testLibrary})
		if err != nil || len(ids) != 24 {
			b.Fatal(ids, err)
		}
		for pos, id := range ids {
			if id != fmt.Sprint(80-2*pos) {
				b.Fatalf("unexpected member at %d: %s", pos, id)
			}
		}
	}
}

func BenchmarkLongReadListMove(b *testing.B) {
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		b.Fatal(err)
	}
	list := ReadList{Name: "Ordered"}
	for i := range 10000 {
		list.Books = append(list.Books, fmt.Sprintf("%064x", i))
	}
	if err := lists.Save(&list); err != nil {
		b.Fatal(err)
	}
	book := list.Books[5000]
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		action := "up"
		if i%2 == 1 {
			action = "down"
		}
		if err := lists.ChangeMember(list.ID, list.Revision+int64(i), book, action); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRepeatAppendToLongReadList(b *testing.B) {
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		b.Fatal(err)
	}
	list := ReadList{Name: "Repeated selection"}
	for i := range 10000 {
		list.Books = append(list.Books, fmt.Sprintf("%064x", i))
	}
	if err := lists.Save(&list); err != nil {
		b.Fatal(err)
	}
	selection := list.Books[5000:5001]
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if added, err := lists.AppendBooks(list.ID, list.Revision, selection); err != nil || added != 0 {
			b.Fatal(added, err)
		}
	}
}
