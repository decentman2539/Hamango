"""Stream selected Komga book records as JSON Lines. Run on the SQLite host."""
import argparse
import json
from pathlib import Path, PurePosixPath
import sqlite3
from urllib.parse import unquote, urlsplit


def file_path(uri):
    parts = urlsplit(uri)
    if parts.scheme != "file" or parts.netloc or parts.query or parts.fragment:
        raise ValueError("expected a local Komga file URI")
    return PurePosixPath(unquote(parts.path, errors="strict"))


def export(db, roots, directories):
    db.execute("BEGIN")
    rows = db.execute("""
        SELECT b.id, l.root, b.url, b.file_size, b.created_date, b.last_modified_date,
               m.last_modified_date, m.release_date, m.summary,
               CASE WHEN m.title_lock OR m.title<>b.name THEN m.title ELSE '' END,
               CASE WHEN m.number_lock THEN m.number ELSE '' END
        FROM book b JOIN library l ON b.library_id=l.id
        JOIN book_metadata m ON m.book_id=b.id WHERE b.deleted_date IS NULL
    """)
    for book, root, url, size, added, updated, edited, release, summary, title, number in rows:
        base = file_path(root)
        if base not in roots:
            continue
        path = file_path(url)
        if directories and not any(path.is_relative_to(d) for d in directories):
            continue
        tags = [r[0] for r in db.execute(
            "SELECT tag FROM book_metadata_tag WHERE book_id=? ORDER BY tag", (book,))]
        authors = {}
        for name, role in db.execute(
                "SELECT name, role FROM book_metadata_author WHERE book_id=? ORDER BY rowid", (book,)):
            authors.setdefault(role.lower(), []).append(name)
        print(json.dumps(dict(
            library=roots[base], source=str(path.relative_to(base)), bytes=size,
            added=added, updated=updated, metadataUpdated=edited, releaseDate=release,
            summary=summary, title=title, number=number, authors=authors, tags=tags,
        ), ensure_ascii=False))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path)
    parser.add_argument("--root", action="append", required=True, metavar="LOCAL_NAME=/komga/root")
    parser.add_argument("--directory", action="append", type=PurePosixPath, default=[])
    args = parser.parse_args()
    roots = {}
    for mapping in args.root:
        name, _, path = mapping.partition("=")
        if not name or not path.startswith("/") or PurePosixPath(path) in roots:
            parser.error("invalid or duplicate root")
        roots[PurePosixPath(path)] = name
    connection = sqlite3.connect(args.database.resolve().as_uri() + "?mode=ro", uri=True)
    try:
        export(connection, roots, args.directory)
    finally:
        connection.close()
