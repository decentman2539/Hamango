package catalog

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
)

const tagDictionarySchema = `
 CREATE TABLE IF NOT EXISTS tag_aliases (
 alias TEXT PRIMARY KEY, tag TEXT NOT NULL
 ) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS tag_reverse ON tag_aliases(tag,alias);
 CREATE TABLE IF NOT EXISTS tag_dictionary (id INTEGER PRIMARY KEY CHECK(id=1), digest BLOB NOT NULL);
`

const tagAliases = "coalesce((SELECT group_concat(alias, ' · ') FROM tag_aliases WHERE tag=tags.tag),'')"

func aliasKey(tag string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", " "))
}

// The dictionary is supplied separately in qt-rename-web's compact v1 format.
// Index both directions once, without loading the dictionary into the server heap.
func (report *KomgaReport) installTagDictionary(tx *sql.Tx, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	digest := sha256.Sum256(data)
	var current bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM tag_dictionary WHERE digest=?)", digest[:]).Scan(&current); err != nil || current {
		return err
	}
	var dict struct {
		Version    int
		Namespaces map[string]struct {
			Name string
			Tags map[string]string
		}
	}
	if err := json.Unmarshal(data, &dict); err != nil {
		return err
	}
	if dict.Version != 1 || len(dict.Namespaces) == 0 {
		return errors.New("需要 v1 中文标签词典")
	}
	if _, err := tx.Exec("DELETE FROM tag_aliases"); err != nil {
		return err
	}
	insert, err := tx.Prepare("INSERT INTO tag_aliases(alias,tag) VALUES(?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	for key, ns := range dict.Namespaces {
		if strings.TrimSpace(key) == "" || strings.Contains(key, ":") || strings.IndexFunc(ns.Name, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 || len(ns.Tags) == 0 {
			return errors.New("无效的标签分类")
		}
		for raw, value := range ns.Tags {
			if strings.TrimSpace(raw) == "" || strings.TrimSpace(value) == "" {
				return errors.New("无效的标签映射")
			}
			if _, err = insert.Exec(aliasKey(key+":"+raw), ns.Name+":"+strings.TrimSpace(value)); err != nil {
				return err
			}
		}
	}
	if err = report.translateExisting(tx); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO tag_dictionary VALUES(1,?)", digest[:])
	return err
}

func (report *KomgaReport) translateExisting(tx *sql.Tx) error {
	// Finish reading distinct keys before merging memberships into the same table.
	rows, err := tx.Query("SELECT DISTINCT tag FROM book_tags WHERE instr(tag,':')>0")
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var tag string
		if err = rows.Scan(&tag); err != nil {
			return err
		}
		names = append(names, tag)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, tag := range names {
		name, err := mappedTag(tx, tag)
		if err != nil {
			return err
		}
		if name == tag {
			continue
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO book_tags(book_id,tag) SELECT book_id,? FROM book_tags WHERE tag=?", name, tag); err != nil {
			return err
		}
		res, err := tx.Exec("DELETE FROM book_tags WHERE tag=?", tag)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		report.ExistingTagsTranslated += n
	}
	return nil
}

type tagQuery interface{ QueryRow(string, ...any) *sql.Row }

// Resolve only within the supplied namespace. Some EH exports append a note
// after " | ". Keep the entire original string when there is no known key.
func mappedTag(db tagQuery, tag string) (string, error) {
	ns, _, ok := strings.Cut(tag, ":")
	if !ok || strings.IndexFunc(ns, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return tag, nil
	}
	key, _, _ := strings.Cut(tag, " | ")
	var name string
	err := db.QueryRow("SELECT tag FROM tag_aliases WHERE alias=?", aliasKey(key)).Scan(&name)
	if err == sql.ErrNoRows {
		return tag, nil
	}
	return name, err
}

func mappedTags(db tagQuery, input []string) ([]string, error) {
	tags := make([]string, 0, len(input))
	for _, tag := range input {
		name, err := mappedTag(db, strings.TrimSpace(tag))
		if err != nil {
			return nil, err
		}
		tags = append(tags, name)
	}
	return cleanTags(tags), nil
}
