package reader

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/png"
	"testing"
)

func TestCoverCandidates(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for _, n := range []int{20, 30} {
		var imageBytes bytes.Buffer
		if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, n, n))); err != nil {
			t.Fatal(err)
		}
		if err := store.Upload(ctx, "a", imageBytes.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := store.Candidates(ctx, "a")
	if err != nil || len(candidates) != 2 || !candidates[0].Selected {
		t.Fatal(candidates, err)
	}
	if err := store.SelectCandidate(ctx, "a", candidates[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteCandidate(ctx, "a", candidates[1].ID); err != nil {
		t.Fatal(err)
	}
	candidates, err = store.Candidates(ctx, "a")
	if err != nil || len(candidates) != 1 || candidates[0].Selected {
		t.Fatal(candidates, err)
	}
}
