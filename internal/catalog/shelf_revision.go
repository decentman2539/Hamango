package catalog

import (
	"fmt"
	"strings"
)

// Track writes in the same transaction as the indexed data, including scans
// and progress updates made by external readers.
func (s *Tags) EnableShelfRevisions() error {
	var schema strings.Builder
	schema.WriteString("CREATE TABLE IF NOT EXISTS shelf_revisions(owner INTEGER PRIMARY KEY, revision INTEGER NOT NULL);")
	schema.WriteString("DROP TRIGGER IF EXISTS shelf_rev_progress_UPDATE;")
	for _, table := range []string{"shelf", "book_tags", "discovery", "progress", "series_covers", "series_metadata", "series_genres", "book_creators", "collections", "readlists"} {
		for _, event := range []string{"INSERT", "DELETE", "UPDATE"} {
			owner, condition := "0", ""
			if table == "progress" {
				owner = "NEW.user_id"
				if event == "DELETE" {
					owner = "OLD.user_id"
				}
				if event == "UPDATE" {
					condition = " WHEN OLD.page != NEW.page OR OLD.read_at != NEW.read_at"
				}
			}
			fmt.Fprintf(&schema, "CREATE TRIGGER IF NOT EXISTS shelf_rev_%s_%s AFTER %s ON %s%s BEGIN INSERT INTO shelf_revisions VALUES(%s,1) ON CONFLICT(owner) DO UPDATE SET revision=revision+1; END;", table, event, event, table, condition, owner)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema.String()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Tags) ShelfRevision(user int64, withProgress bool) (int64, error) {
	var revision int64
	if !withProgress {
		user = 0
	}
	err := s.db.QueryRow("SELECT COALESCE(SUM(revision),0) FROM shelf_revisions WHERE owner IN (0,?)", user).Scan(&revision)
	return revision, err
}
