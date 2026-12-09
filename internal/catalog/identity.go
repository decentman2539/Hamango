package catalog

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
)

const identitySchema = `CREATE TABLE IF NOT EXISTS volume_identity (
 id TEXT PRIMARY KEY, library_id INTEGER NOT NULL, source TEXT NOT NULL, digest TEXT NOT NULL
) WITHOUT ROWID;`

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

type volumePath struct {
	library int64
	source  string
}
type volumeContent struct {
	library int64
	digest  string
}
type identityRecord struct {
	id     string
	path   volumePath
	digest string
}

// Reconcile the complete scan before publishing any path changes. Rows remain
// after a volume disappears, so a later scan can recover its reader state.
func (lib *Library) assignIdentities(books []Book, edits map[string]MetadataEdit, source *Source) error {
	query := "SELECT id,library_id,source,digest FROM volume_identity"
	var args []any
	if source != nil {
		query += " WHERE library_id=?"
		args = append(args, source.ID)
	}
	rows, err := lib.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var records []identityRecord
	type exact struct {
		path   volumePath
		digest string
	}
	same := map[exact][]string{}
	for rows.Next() {
		var r identityRecord
		if err := rows.Scan(&r.id, &r.path.library, &r.path.source, &r.digest); err != nil {
			return err
		}
		records = append(records, r)
		k := exact{r.path, r.digest}
		same[k] = append(same[k], r.id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	ids := make([]string, len(books))
	used := map[string]bool{}

	assign := func(i int, id string) { ids[i] = id; used[id] = true }
	oldContent := map[volumeContent][]string{}
	newContent := map[volumeContent][]int{}
	for i, b := range books {
		path := volumePath{b.LibraryID, b.Source}
		if old, exists := lib.lookup(b.ID); exists {
			if old.digest == "" || old.digest == b.digest {
				assign(i, old.ID)
				continue
			}
		}
		if matches := same[exact{path, b.digest}]; len(matches) == 1 && b.digest != "" {
			assign(i, matches[0])
			continue
		}
		if b.digest != "" {
			k := volumeContent{b.LibraryID, b.digest}
			newContent[k] = append(newContent[k], i)
		}
	}
	for _, r := range records {
		if !used[r.id] && r.digest != "" {
			k := volumeContent{r.path.library, r.digest}
			oldContent[k] = append(oldContent[k], r.id)
		}
	}
	for k, indices := range newContent {
		if old := oldContent[k]; len(old) == 1 && len(indices) == 1 {
			assign(indices[0], old[0])
		}
	}
	for i := range books {
		b := &books[i]
		if ids[i] == "" {
			id := b.ID
			if id == "" || used[id] {
				var bytes [32]byte
				if _, err := rand.Read(bytes[:]); err != nil {
					return err
				}
				id = fmt.Sprintf("%x", bytes)
			}
			assign(i, id)
		}
		b.ID = ids[i]
		if old, ok := lib.lookup(b.ID); ok {
			b.Added = old.Added
		} else {
			b.Added = 0
		}
		b.apply(edits[b.ID])
	}
	return nil
}
