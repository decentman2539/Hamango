CREATE TABLE IF NOT EXISTS library_roots (
 id TEXT PRIMARY KEY CHECK(length(id)=8 AND id NOT GLOB '*[^0123456789ABCDEFGHJKMNPQRSTVWXYZ]*' AND id GLOB '*[0-9]*' AND id GLOB '*[A-Z]*'),
 name TEXT NOT NULL UNIQUE,
 path TEXT NOT NULL UNIQUE,
 auto_collections INTEGER NOT NULL DEFAULT 0 CHECK(auto_collections IN (0,1)),
 image_search_opt_in INTEGER NOT NULL DEFAULT 0 CHECK(image_search_opt_in IN (0,1)),
 is_primary INTEGER NOT NULL DEFAULT 0 CHECK(is_primary IN (0,1))
) WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS library_primary ON library_roots(is_primary) WHERE is_primary=1;
CREATE TABLE IF NOT EXISTS scan_schedule (
 id INTEGER PRIMARY KEY CHECK(id=1),
 plan TEXT NOT NULL CHECK(json_valid(plan))
);
INSERT INTO scan_schedule(id,plan) VALUES(1,'{"mode":"weekly","time":"03:00","weekdays":[7]}')
 ON CONFLICT(id) DO NOTHING;
