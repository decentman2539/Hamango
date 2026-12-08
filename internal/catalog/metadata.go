package catalog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"mangagopher/internal/archive"
)

type MetadataEdit struct {
	Title   *string `json:"title,omitempty"`
	Writer  *string `json:"writer,omitempty"`
	Summary *string `json:"summary,omitempty"`
	Number  *string `json:"number,omitempty"`
}

func (book *Book) apply(edit MetadataEdit) {
	info := book.ArchiveMetadata
	if edit.Title != nil {
		info.Title = *edit.Title
	}
	if edit.Writer != nil {
		info.Writer = *edit.Writer
	}
	if edit.Summary != nil {
		info.Summary = *edit.Summary
	}
	if edit.Number != nil {
		info.Number = *edit.Number
	}
	book.ComicInfo = info
	book.Edits = edit
}

func (lib *Library) SetMetadata(id string, edit MetadataEdit) (Book, error) {
	return lib.updateMetadata(id, func(MetadataEdit) (MetadataEdit, error) { return edit, nil })
}

func (lib *Library) PatchMetadata(id string, changes map[string]*string) (Book, error) {
	return lib.updateMetadata(id, func(edit MetadataEdit) (MetadataEdit, error) {
		for field, value := range changes {
			switch field {
			case "title":
				edit.Title = value
			case "number":
				edit.Number = value
			case "writer":
				edit.Writer = value
			case "summary":
				edit.Summary = value
			default:
				return MetadataEdit{}, errors.New("未知元数据字段")
			}
		}
		return edit, nil
	})
}

func (lib *Library) updateMetadata(id string, change func(MetadataEdit) (MetadataEdit, error)) (Book, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	book, ok := lib.Lookup(id)
	if !ok {
		return Book{}, sql.ErrNoRows
	}
	edit, err := change(book.Edits)
	if err != nil {
		return Book{}, err
	}
	if edit.Title != nil && strings.TrimSpace(*edit.Title) == "" {
		return Book{}, errors.New("书名不能为空")
	}
	data, err := json.Marshal(edit)
	if err != nil {
		return Book{}, err
	}
	tx, err := lib.db.Begin()
	if err != nil {
		return Book{}, err
	}
	defer tx.Rollback()
	if edit == (MetadataEdit{}) {
		_, err = tx.Exec("DELETE FROM metadata_edits WHERE book_id=?", id)
	} else {
		_, err = tx.Exec("INSERT INTO metadata_edits(book_id,fields) VALUES(?,?) ON CONFLICT(book_id) DO UPDATE SET fields=excluded.fields", id, string(data))
	}
	if err != nil {
		return Book{}, err
	}
	book.apply(edit)
	if err := indexBook(tx, book); err != nil {
		return Book{}, err
	}
	if err := tx.Commit(); err != nil {
		return Book{}, err
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	lib.books[lib.byID[id]] = book
	return book, nil
}

func (lib *Library) readEdits() (map[string]MetadataEdit, error) {
	rows, err := lib.db.Query("SELECT book_id,fields FROM metadata_edits")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	edits := map[string]MetadataEdit{}
	for rows.Next() {
		var id string
		var fields []byte
		if err := rows.Scan(&id, &fields); err != nil {
			return nil, err
		}
		var edit MetadataEdit
		if err := json.Unmarshal(fields, &edit); err != nil {
			return nil, err
		}
		edits[id] = edit
	}
	return edits, rows.Err()
}

func archiveDefaults(info archive.ComicInfo, title string) archive.ComicInfo {
	if strings.TrimSpace(info.Title) == "" {
		info.Title = title
	}
	return info
}
