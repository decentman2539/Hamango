package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

type MetadataEdit struct {
	ReleaseDate *string `json:"releaseDate,omitempty"`
	Title       *string `json:"title,omitempty"`
	Writer      *string `json:"writer,omitempty"`
	Penciller   *string `json:"penciller,omitempty"`
	Inker       *string `json:"inker,omitempty"`
	Colorist    *string `json:"colorist,omitempty"`
	Letterer    *string `json:"letterer,omitempty"`
	CoverArtist *string `json:"coverArtist,omitempty"`
	Editor      *string `json:"editor,omitempty"`
	Summary     *string `json:"summary,omitempty"`
	Number      *string `json:"number,omitempty"`
}

func (book *Book) apply(edit MetadataEdit) {
	info := book.ArchiveMetadata
	if book.SourceMetadata != nil {
		book.SourceMetadata.Fields.overlay(&info)
	}
	edit.overlay(&info)
	if strings.TrimSpace(info.Title) == "" {
		name := filepath.Base(book.Source)
		info.Title = strings.TrimSuffix(name, filepath.Ext(name))
	}
	book.ComicInfo = info
	book.Edits = edit
}

func (edit MetadataEdit) overlay(info *archive.ComicInfo) {
	if edit.Title != nil {
		info.Title = *edit.Title
	}
	if edit.Writer != nil {
		info.Writer = *edit.Writer
	}
	if edit.Penciller != nil {
		info.Penciller = *edit.Penciller
	}
	if edit.Inker != nil {
		info.Inker = *edit.Inker
	}
	if edit.Colorist != nil {
		info.Colorist = *edit.Colorist
	}
	if edit.Letterer != nil {
		info.Letterer = *edit.Letterer
	}
	if edit.CoverArtist != nil {
		info.CoverArtist = *edit.CoverArtist
	}
	if edit.Editor != nil {
		info.Editor = *edit.Editor
	}
	if edit.Summary != nil {
		info.Summary = *edit.Summary
	}
	if edit.Number != nil {
		info.Number = *edit.Number
	}
	if edit.ReleaseDate != nil {
		info.ReleaseDate = *edit.ReleaseDate
	}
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
			case "releaseDate":
				edit.ReleaseDate = value
			case "penciller":
				edit.Penciller = value
			case "inker":
				edit.Inker = value
			case "colorist":
				edit.Colorist = value
			case "letterer":
				edit.Letterer = value
			case "coverArtist":
				edit.CoverArtist = value
			case "editor":
				edit.Editor = value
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
	if edit.Title != nil {
		title := strings.TrimSpace(*edit.Title)
		edit.Title = &title
	}
	if edit.ReleaseDate != nil && *edit.ReleaseDate != "" {
		if date, err := time.Parse(time.DateOnly, *edit.ReleaseDate); err != nil || date.Year() < 1 {
			return Book{}, errors.New("发行日期必须是有效的 YYYY-MM-DD 日期")
		}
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
	old := &lib.books[lib.byID[id]]
	if old.Title != book.Title {
		lib.version = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	changed := recommendationFields(old) != recommendationFields(&book)
	lib.bookPayloadBytes += book.Edits.payloadBytes() - old.Edits.payloadBytes()
	*old = book
	if changed {
		lib.booksChanged(id)
	}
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

func (lib *Library) RefreshLibraryMetadata(ctx context.Context, id string) (scan.Report, error) {
	return lib.refreshIndexedBooks(ctx, id, false)
}

func (lib *Library) AnalyzeLibrary(ctx context.Context, id string) (scan.Report, error) {
	return lib.refreshIndexedBooks(ctx, id, true)
}

func (lib *Library) refreshIndexedBooks(ctx context.Context, id string, analyze bool) (scan.Report, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	report := scan.Report{RunID: strconv.FormatInt(time.Now().UnixNano(), 36), Errors: []string{}, OpenReasons: map[string]int{}}
	var sourceID string
	if err := lib.db.QueryRow("SELECT id FROM library_roots WHERE id=?", id).Scan(&sourceID); err != nil {
		return report, err
	}
	reason := "metadata"
	if analyze {
		reason = "analysis"
	}
	var digester archiveDigester
	books := slices.Clone(lib.books)
	for i := range books {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		book := &books[i]
		if book.LibraryID != id {
			continue
		}
		report.Books++
		started := time.Now()
		before, err := os.Stat(book.Path)
		if err == nil {
			report.Opened++
			report.OpenReasons[reason]++
			var digest *archiveDigester
			if analyze {
				digest = &digester
			}
			var result archive.Analysis
			var ids archiveIDs
			result, ids, _, err = lib.analyzeArchive(ctx, lib.Scanner.ObserveIO, book.Path, before.Size(), digest, true)
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			if err == nil && !analyze {
				err = result.MetadataError
			}
			if err == nil {
				after, statErr := os.Stat(book.Path)
				switch {
				case statErr != nil:
					err = statErr
				case !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || archive.FileVersion(before) != archive.FileVersion(after):
					err = errors.New("读取期间文件发生变化")
				default:
					if analyze {
						modified := after.ModTime().UTC()
						book.Pages, book.Bytes = result.Pages, after.Size()
						book.Modified = modified.Format(time.RFC3339Nano)
						book.version = scan.File{Relative: book.Source, Size: after.Size(), Modified: modified, Stamp: archive.FileVersion(after)}
						book.digest, book.documentID = ids.digest, ids.documentID
						book.analysisVersion = archive.AnalysisVersion(book.Path)
					}
					if result.MetadataError != nil {
						book.metadataWarning = result.MetadataError.Error()
						err = result.MetadataError
						break
					}
					name := filepath.Base(book.Source)
					book.ArchiveMetadata = archiveDefaults(result.Metadata, strings.TrimSuffix(name, filepath.Ext(name)))
					book.metadataWarning = ""
					book.apply(book.Edits)
				}
			}
		}
		if err != nil {
			obs.Event(context.Background(), "scan.file_error", started, err, slog.String("run_id", report.RunID), slog.String("library_id", id), slog.String("book_id", book.ID))
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", book.Source, err))
		}
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := lib.recordDiscoveries(books, lib.byID, scanCommit{previous: lib.byID, runID: report.RunID}); err != nil {
		return report, err
	}
	report.ImageIDs = lib.publishBooks(books, lib.byID, false)
	return report, nil
}
