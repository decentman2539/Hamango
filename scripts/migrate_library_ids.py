"""Offline, one-time conversion of an integer catalog. Stop the server and back up first."""

import argparse
import json
from pathlib import Path
import re
import secrets
import sqlite3


def new_id():
    while True:
        key = "".join(secrets.choice("0123456789ABCDEFGHJKMNPQRSTVWXYZ") for _ in range(13))
        if not key.isalpha() and not key.isdigit():
            return key


def rebuild(db, table, schema):
    # Keep the exact columns, constraints, triggers and indexes of this catalog.
    objects = db.execute(
        "SELECT sql FROM sqlite_master WHERE tbl_name=? AND type IN ('index','trigger') AND sql IS NOT NULL",
        (table,),
    ).fetchall()
    updated, count = re.subn(r"\blibrary_id INTEGER\b", "library_id TEXT", schema, flags=re.I)
    if count != 1:
        raise ValueError(f"unexpected library_id definition in {table}")
    if table == "scan_jobs":
        updated = updated.replace("library_id TEXT NOT NULL DEFAULT 0", "library_id TEXT NOT NULL DEFAULT ''")
    columns = [row[1] for row in db.execute(f'PRAGMA table_info("{table}")')]
    expressions = ['library_key(library_id)' if c == "library_id" else f'"{c}"' for c in columns]
    sequence = None
    if "AUTOINCREMENT" in schema.upper():
        sequence = db.execute("SELECT seq FROM sqlite_sequence WHERE name=?", (table,)).fetchone()
    db.execute(f'ALTER TABLE "{table}" RENAME TO old_library_data')
    db.execute(updated)
    db.execute(f'INSERT INTO "{table}" SELECT {",".join(expressions)} FROM old_library_data')
    db.execute("DROP TABLE old_library_data")
    if sequence:
        db.execute("UPDATE sqlite_sequence SET seq=? WHERE name=?", (sequence[0], table))
    for (sql,) in objects:
        db.execute(sql)


def migrate(db):
    columns = {row[1]: row[2] for row in db.execute("PRAGMA table_info(library_roots)")}
    if columns.get("id") == "TEXT" and "is_primary" in columns:
        return False
    if columns.get("id") != "INTEGER":
        raise ValueError("expected a MangaGopher catalog with integer library IDs")
    db.execute("PRAGMA legacy_alter_table=ON")
    with db:
        db.execute("BEGIN IMMEDIATE")
        tables = dict(db.execute("SELECT name,sql FROM sqlite_master WHERE type='table'"))
        hours = "scan_hours" if "scan_hours" in columns else "0"
        public = "public_id" if "public_id" in columns else "NULL"
        roots = db.execute(f"SELECT id,name,path,{hours},{public} FROM library_roots").fetchall()
        keys = {row[0]: row[4] or new_id() for row in roots}
        if 1 not in keys:
            raise ValueError("missing primary library")
        db.execute("DROP TABLE library_roots")
        schema = Path(__file__).resolve().parents[1] / "internal/catalog/library_roots.sql"
        for statement in schema.read_text().strip().split(";"):
            if statement.strip():
                db.execute(statement)
        db.executemany("INSERT INTO library_roots(id,name,path,scan_hours,is_primary) VALUES(?,?,?,?,?)",
                       ((keys[n], name, path, interval, n == 1) for n, name, path, interval, _ in roots))
        db.execute("DROP TABLE IF EXISTS library_id_sequence")

        # Only scan history and stale collection entries may refer to removed libraries.
        removed = {}

        def historical_key(n):
            if n in keys:
                return keys[n]
            if not isinstance(n, int) or n <= 0:
                raise ValueError("invalid library reference")
            if n not in removed:
                removed[n] = new_id()
            return removed[n]

        for name, sql in tables.items():
            if not sql or not re.search(r"\blibrary_id INTEGER\b", sql, re.I):
                continue
            if name == "scan_jobs":
                db.create_function("library_key", 1, lambda n: "" if n == 0 else historical_key(n))
            else:
                db.create_function("library_key", 1, keys.__getitem__)
            rebuild(db, name, sql)

        if "collections" in tables:
            for row_id, books in db.execute("SELECT id,books FROM collections").fetchall():
                members = []
                for entry in json.loads(books):
                    member = json.loads(entry)
                    member["libraryId"] = historical_key(member["libraryId"])
                    members.append(json.dumps(member, ensure_ascii=False, separators=(",", ":")))
                db.execute("UPDATE collections SET books=? WHERE id=?", (json.dumps(members), row_id))
        if db.execute("PRAGMA quick_check").fetchall() != [("ok",)] or db.execute("PRAGMA foreign_key_check").fetchone():
            raise ValueError("catalog integrity check failed")
    return True


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path)
    args = parser.parse_args()
    connection = sqlite3.connect(args.database.resolve().as_uri() + "?mode=rw", uri=True)
    try:
        print("Migrated" if migrate(connection) else "Already migrated")
    finally:
        connection.close()
