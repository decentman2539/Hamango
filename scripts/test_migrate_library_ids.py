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
        self.assertEqual(db.execute("SELECT id FROM library_roots WHERE is_primary").fetchone(), ("A000000000001",))
        self.assertEqual(db.execute("SELECT library_id,allowed FROM library_permissions ORDER BY allowed").fetchall(),
                         [("A000000000001", 0), ("B000000000002", 1)])
        jobs = [r[0] for r in db.execute("SELECT library_id FROM scan_jobs ORDER BY id")]
        self.assertEqual(jobs[:2], ["", "B000000000002"])
        self.assertEqual(jobs[2], jobs[3])
        self.assertEqual(len(jobs[2]), 13)
        books, rev = db.execute("SELECT books,revision FROM collections").fetchone()
        self.assertEqual([json.loads(key)["libraryId"] for key in json.loads(books)], ["B000000000002", "A000000000001"])
        self.assertEqual(rev, 9)
        row = db.execute("INSERT INTO series_artwork_candidates(library_id) VALUES('A000000000001')")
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


if __name__ == "__main__":
    unittest.main()
