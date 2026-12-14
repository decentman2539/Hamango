package reader

import (
	"context"
	"database/sql"
)

type CoverCandidate struct {
	ID       int64 `json:"id"`
	Selected bool  `json:"selected"`
}

func (c *Covers) Candidates(ctx context.Context, book string) ([]CoverCandidate, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT a.id,coalesce(c.version='uploaded' AND c.thumbnail=a.thumbnail,0)
 FROM cover_candidates a LEFT JOIN covers c ON c.book_id=a.book_id WHERE a.book_id=? ORDER BY a.id DESC`, book)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []CoverCandidate{}
	for rows.Next() {
		var candidate CoverCandidate
		if err := rows.Scan(&candidate.ID, &candidate.Selected); err != nil {
			return nil, err
		}
		results = append(results, candidate)
	}
	return results, rows.Err()
}

func (c *Covers) CandidateImage(ctx context.Context, book string, id int64) ([]byte, error) {
	var image []byte
	err := c.db.QueryRowContext(ctx, "SELECT thumbnail FROM cover_candidates WHERE book_id=? AND id=?", book, id).Scan(&image)
	return image, err
}

func selectUploadedCover(ctx context.Context, tx *sql.Tx, book string, image []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO covers(book_id,page,version,thumbnail) VALUES(?,1,'uploaded',?)
 ON CONFLICT(book_id) DO UPDATE SET page=1,version=excluded.version,thumbnail=excluded.thumbnail,card=NULL,first_preview=NULL`, book, image)
	return err
}

func (c *Covers) SelectCandidate(ctx context.Context, book string, id int64) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var image []byte
	if err := tx.QueryRowContext(ctx, "SELECT thumbnail FROM cover_candidates WHERE book_id=? AND id=?", book, id).Scan(&image); err != nil {
		return err
	}
	if err := selectUploadedCover(ctx, tx, book, image); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Covers) DeleteCandidate(ctx context.Context, book string, id int64) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var image []byte
	if err := tx.QueryRowContext(ctx, "DELETE FROM cover_candidates WHERE book_id=? AND id=? RETURNING thumbnail", book, id).Scan(&image); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM covers WHERE book_id=? AND version='uploaded' AND thumbnail=?", book, image); err != nil {
		return err
	}
	return tx.Commit()
}
