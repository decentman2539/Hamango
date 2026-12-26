import json
import sqlite3
import unittest

from migrate_library_ids import migrate


class LibraryMigration(unittest.TestCase):
    def setUp(self):
        self.db = db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("""
            CREATE TABLE library_roots(id INTEGER PRIMARY KEY, name TEXT, path TEXT, public_id TEXT);
            INSERT INTO library_roots VALUES (1,'first','/a','A000000000001'),(7,'other','/b','B000000000002');
            CREATE TABLE library_id_sequence(last_id INTEGER);
            CREATE TABLE library_permissions(user_id INTEGER, library_id INTEGER NOT NULL, allowed INTEGER);
            INSERT INTO library_permissions VALUES (4,1,0),(4,7,1);
            CREATE TABLE scan_jobs(id INTEGER PRIMARY KEY, library_id INTEGER NOT NULL DEFAULT 0);
            INSERT INTO scan_jobs VALUES (1,0),(2,7),(3,6),(4,6);
            CREATE TABLE collections(id INTEGER PRIMARY KEY, books TEXT, revision INTEGER);
            CREATE TABLE series_artwork_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT, library_id INTEGER NOT NULL);
            INSERT INTO series_artwork_candidates VALUES (55,1);
            DELETE FROM series_artwork_candidates;
        """)
        members = [json.dumps({"libraryId": n, "series": "同名"}) for n in (7, 1)]
        db.execute("INSERT INTO collections VALUES(3,?,9)", (json.dumps(members),))
        db.commit()

    def test_identity_and_scopes(self):
        db = self.db
        migrate(db)
        self.assertEqual(db.execute("SELECT id FROM library_roots WHERE is_primary").fetchone(), ("A0000000",))
        self.assertEqual(db.execute("SELECT library_id,allowed FROM library_permissions ORDER BY allowed").fetchall(),
                         [("A0000000", 0), ("B0000000", 1)])
        jobs = [r[0] for r in db.execute("SELECT library_id FROM scan_jobs ORDER BY id")]
        self.assertEqual(jobs[:2], ["", "B0000000"])
        self.assertEqual(jobs[2], jobs[3])
        self.assertEqual(len(jobs[2]), 8)
        books, rev = db.execute("SELECT books,revision FROM collections").fetchone()
        self.assertEqual([json.loads(key)["libraryId"] for key in json.loads(books)], ["B0000000", "A0000000"])
        self.assertEqual(rev, 9)
        row = db.execute("INSERT INTO series_artwork_candidates(library_id) VALUES('A0000000')")
        self.assertEqual(row.lastrowid, 56)
        self.assertFalse(migrate(db))

    def test_bad_member_rolls_back(self):
        db = self.db
        db.execute("UPDATE collections SET books='invalid'")
        db.commit()
        with self.assertRaises(ValueError):
            migrate(db)
        self.assertEqual(db.execute("SELECT id FROM library_roots ORDER BY id").fetchall(), [(1,), (7,)])
        self.assertEqual(db.execute("SELECT library_id FROM library_permissions ORDER BY allowed").fetchall(), [(1,), (7,)])


class TextLibraryMigration(unittest.TestCase):
    def setUp(self):
        self.db = db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("""
            CREATE TABLE library_roots(id TEXT PRIMARY KEY CHECK(length(id)=13),
                name TEXT, path TEXT, scan_hours INTEGER, is_primary INTEGER) WITHOUT ROWID;
            CREATE UNIQUE INDEX library_primary ON library_roots(is_primary) WHERE is_primary=1;
            INSERT INTO library_roots VALUES ('A123456700002','first','/a',24,1),
                ('A123456700001','other','/b',1,0), ('12345678ABCDE','digits','/c',0,0),
                ('ABCDEFGH00001','letters','/d',168,0);
            CREATE TABLE shelf(id TEXT PRIMARY KEY, library_id TEXT NOT NULL REFERENCES library_roots(id));
            INSERT INTO shelf SELECT name,id FROM library_roots;
            CREATE INDEX shelf_by_kind ON shelf(library_id);
            CREATE TABLE shelf_totals(library_id TEXT PRIMARY KEY, books INTEGER) WITHOUT ROWID;
            INSERT INTO shelf_totals SELECT id,1 FROM library_roots;
            CREATE TRIGGER shelf_total_move AFTER UPDATE OF library_id ON shelf
                BEGIN UPDATE shelf_totals SET books=books-1 WHERE library_id=OLD.library_id; END;
            CREATE TABLE scan_jobs(id INTEGER PRIMARY KEY, library_id TEXT NOT NULL DEFAULT '');
            INSERT INTO scan_jobs VALUES (1,''),(2,'A123456700001'),(3,'A123456700003');
            CREATE TABLE collections(id INTEGER PRIMARY KEY, books TEXT, revision INTEGER);
        """)
        members = [json.dumps({"libraryId": key, "series": "同名"}) for key in ("A123456700003", "A123456700001")]
        db.execute("INSERT INTO collections VALUES(3,?,9)", (json.dumps(members),))
        db.commit()

    def test_shortens_once_without_merging_matching_prefixes(self):
        db = self.db
        self.assertTrue(migrate(db))
        keys = dict(db.execute("SELECT name,id FROM library_roots"))
        self.assertEqual(db.execute("SELECT id FROM library_roots WHERE is_primary").fetchone(), ("A1234567",))
        columns = {row[1] for row in db.execute("PRAGMA table_info(library_roots)")}
        self.assertFalse(columns & {"scan_hours", "scan_schedule"})
        self.assertEqual([json.loads(row[0]) for row in db.execute("SELECT plan FROM scan_schedule")],
                         [{"mode": "weekly", "time": "03:00", "weekdays": [7]}])
        self.assertEqual(dict(db.execute("SELECT id,library_id FROM shelf")), keys)
        self.assertEqual(dict(db.execute("SELECT * FROM shelf_totals")), dict.fromkeys(keys.values(), 1))
        jobs = [row[0] for row in db.execute("SELECT library_id FROM scan_jobs ORDER BY id")]
        self.assertEqual(jobs[:2], ["", keys["other"]])
        ids = {*keys.values(), jobs[2]}
        self.assertEqual(len(ids), 5)
        for key in ids:
            self.assertRegex(key, r"^(?=.*[A-Z])(?=.*[0-9])[0-9A-HJKMNP-TV-Z]{8}$")
        books, revision = db.execute("SELECT books,revision FROM collections").fetchone()
        self.assertEqual([json.loads(key)["libraryId"] for key in json.loads(books)], jobs[:0:-1])
        self.assertEqual(revision, 9)
        self.assertFalse(migrate(db))
        db.execute("UPDATE shelf SET library_id=? WHERE id='other'", (keys["first"],))
        self.assertEqual(db.execute("SELECT books FROM shelf_totals WHERE library_id=?", (keys["other"],)).fetchone(), (0,))

    def test_unknown_active_reference_rolls_back(self):
        db = self.db
        db.execute("UPDATE shelf SET library_id='Z111111111111' WHERE id='other'")
        db.commit()
        with self.assertRaises((sqlite3.Error, ValueError)):
            migrate(db)
        self.assertEqual(db.execute("SELECT id FROM library_roots WHERE is_primary").fetchone(), ("A123456700002",))


if __name__ == "__main__":
    unittest.main()
