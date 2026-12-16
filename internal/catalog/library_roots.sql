CREATE TABLE IF NOT EXISTS library_roots (
 id TEXT PRIMARY KEY CHECK(length(id)=8 AND id NOT GLOB '*[^0123456789ABCDEFGHJKMNPQRSTVWXYZ]*' AND id GLOB '*[0-9]*' AND id GLOB '*[A-Z]*'),
 name TEXT NOT NULL UNIQUE,
 path TEXT NOT NULL UNIQUE,
 scan_hours INTEGER NOT NULL DEFAULT 0 CHECK(scan_hours IN (0,1,24,168)),
 auto_collections INTEGER NOT NULL DEFAULT 1 CHECK(auto_collections IN (0,1)),
 is_primary INTEGER NOT NULL DEFAULT 0 CHECK(is_primary IN (0,1))
) WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS library_primary ON library_roots(is_primary) WHERE is_primary=1;
