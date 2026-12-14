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
	rows, err := c.catalogReads.QueryContext(ctx, `SELECT a.id,coalesce(c.candidate_id=a.id,0)
 FROM cover_candidates a LEFT JOIN cover_choices c ON c.book_id=a.book_id WHERE a.book_id=? ORDER BY a.id DESC`, book)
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
	err := c.catalogReads.QueryRowContext(ctx, "SELECT thumbnail FROM cover_candidates WHERE book_id=? AND id=?", book, id).Scan(&image)
	return image, err
}

const chooseUpload = `INSERT INTO cover_choices(book_id,page,candidate_id) SELECT book_id,1,id FROM cover_candidates
 WHERE book_id=? AND `
const replaceChoice = ` ON CONFLICT(book_id) DO UPDATE SET page=1,candidate_id=excluded.candidate_id`

func (c *Covers) SelectCandidate(ctx context.Context, book string, id int64) error {
	result, err := c.db.ExecContext(ctx, chooseUpload+"id=?"+replaceChoice, book, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (c *Covers) DeleteCandidate(ctx context.Context, book string, id int64) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "DELETE FROM cover_candidates WHERE book_id=? AND id=? RETURNING id", book, id).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM cover_choices WHERE book_id=? AND candidate_id=?", book, id); err != nil {
		return err
	}
	return tx.Commit()
}
