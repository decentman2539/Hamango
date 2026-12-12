package reader

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"path/filepath"
	"strings"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp"

	"mangagopher/internal/archive"
)

type Covers struct {
	db       *sql.DB
	generate chan struct{}
	previews chan struct{}
}

func NewCovers(db *sql.DB) (*Covers, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS covers (
 book_id TEXT PRIMARY KEY, page INTEGER NOT NULL DEFAULT 1,
 version TEXT NOT NULL DEFAULT '', thumbnail BLOB) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS page_previews (version TEXT UNIQUE NOT NULL, thumbnail BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS cover_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT, book_id TEXT NOT NULL, thumbnail BLOB NOT NULL, UNIQUE(book_id,thumbnail));
 INSERT OR IGNORE INTO cover_candidates(book_id,thumbnail) SELECT book_id,thumbnail FROM covers WHERE version='uploaded';`)
	return &Covers{db: db, generate: make(chan struct{}, 1), previews: make(chan struct{}, 2)}, err
}

func (c *Covers) Select(id string, page, total int) error {
	if page < 1 || page > total {
		return errors.New("封面页码超出范围")
	}
	_, err := c.db.Exec(`INSERT INTO covers(book_id,page) VALUES(?,?) ON CONFLICT(book_id)
 DO UPDATE SET page=excluded.page,thumbnail=NULL,version='' WHERE covers.page<>excluded.page OR covers.version='uploaded'`, id, page)
	return err
}

func (c *Covers) Image(ctx context.Context, id, path, version string, total int) ([]byte, error) {
	version = "cover-4:" + version
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		version = "epub-cover-2:" + version
	}
	_, thumbnail, err := c.cached(ctx, id, version)
	if err != nil || len(thumbnail) > 0 {
		return thumbnail, err
	}
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-c.generate }()
	// Another request may have generated the cover or selected a new page.
	selected, thumbnail, err := c.cached(ctx, id, version)
	if err != nil || len(thumbnail) > 0 {
		return thumbnail, err
	}
	page := selected
	if page > total {
		page = 1
	}
	data, err := renderCover(ctx, path, page)
	if err != nil {
		return nil, err
	}
	_, err = c.db.ExecContext(ctx, `INSERT INTO covers(book_id,page,version,thumbnail) VALUES(?,?,?,?)
 ON CONFLICT(book_id) DO UPDATE SET version=excluded.version,thumbnail=excluded.thumbnail WHERE covers.page=excluded.page AND covers.version<>'uploaded'`, id, selected, version, data)
	return data, err
}

func (c *Covers) cached(ctx context.Context, id, version string) (int, []byte, error) {
	var page int
	var thumbnail []byte
	err := c.db.QueryRowContext(ctx, "SELECT page, CASE WHEN version=? OR version='uploaded' THEN thumbnail END FROM covers WHERE book_id=?", version, id).Scan(&page, &thumbnail)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil, nil
	}
	return page, thumbnail, err
}

func (c *Covers) acquire(ctx context.Context) error {
	select {
	case c.generate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Covers) Preview(ctx context.Context, path string, page int, version string) ([]byte, error) {
	cached := func() []byte {
		if version == "" {
			return nil
		}
		var data []byte
		if c.db.QueryRowContext(ctx, "SELECT thumbnail FROM page_previews WHERE version=?", version).Scan(&data) != nil {
			return nil
		}
		return data
	}
	if hit := cached(); hit != nil {
		return hit, nil
	}
	select {
	case c.previews <- struct{}{}:
		defer func() { <-c.previews }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if hit := cached(); hit != nil {
		return hit, nil
	}
	data, err := renderCover(ctx, path, page)
	if err == nil && version != "" {
		// Bound disk use even when exploring large libraries. A failed cache write need not fail the image.
		_, _ = c.db.ExecContext(ctx, `INSERT OR IGNORE INTO page_previews VALUES(?,?);
 DELETE FROM page_previews WHERE rowid <= (SELECT max(rowid)-2048 FROM page_previews)`, version, data)
	}
	return data, err
}

func renderCover(ctx context.Context, path string, page int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if archive.IsPDF(path) {
		return archive.RenderPDF(ctx, path, page, 320)
	}
	volume, err := archive.Open(path)
	if err != nil {
		return nil, err
	}
	defer volume.Close()
	if page < 1 || page > len(volume.Pages) {
		return nil, errors.New("封面页不存在")
	}
	file := volume.Pages[page-1]
	open := file.Open
	if strings.HasSuffix(file.Name, ".chapter") {
		if volume.EPUBCover != nil {
			open = volume.EPUBCover
		} else {
			// Use a book silhouette when the publication supplies only text.
			cover := image.NewRGBA(image.Rect(0, 0, 212, 300))
			draw.Draw(cover, cover.Bounds(), image.NewUniform(color.RGBA{53, 67, 81, 255}), image.Point{}, draw.Src)
			ink := image.NewUniform(color.RGBA{223, 220, 204, 255})
			for _, rect := range []image.Rectangle{image.Rect(49, 91, 101, 169), image.Rect(106, 91, 158, 169)} {
				draw.Draw(cover, rect, ink, image.Point{}, draw.Src)
			}
			var result bytes.Buffer
			err := jpeg.Encode(&result, cover, nil)
			return result.Bytes(), err
		}
	}
	return renderCoverImage(ctx, open)
}

var ErrInvalidCover = errors.New("无效的封面图片")

func (c *Covers) Upload(ctx context.Context, id string, image []byte) error {
	thumbnail, err := c.UploadThumbnail(ctx, image)
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO cover_candidates(book_id,thumbnail) VALUES(?,?)", id, thumbnail); err != nil {
		return err
	}
	if err := selectUploadedCover(ctx, tx, id, thumbnail); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Covers) UploadThumbnail(ctx context.Context, image []byte) ([]byte, error) {
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-c.generate }()
	thumbnail, err := renderCoverImage(ctx, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(image)), nil
	})
	if err != nil {
		return nil, ErrInvalidCover
	}
	return thumbnail, nil
}

func renderCoverImage(ctx context.Context, open func() (io.ReadCloser, error)) ([]byte, error) {
	stream, err := open()
	if err != nil {
		return nil, err
	}
	buffered := bufio.NewReader(stream)
	header, _ := buffered.Peek(buffered.Size())
	config, format, err := image.DecodeConfig(bytes.NewReader(header))
	reopen := err != nil
	if reopen {
		// Long headers need the complete stream to validate dimensions.
		config, format, err = image.DecodeConfig(buffered)
		stream.Close()
		if err != nil {
			return nil, err
		}
	}
	if config.Width < 1 || config.Height < 1 || int64(config.Width) > 32000000/int64(config.Height) {
		if !reopen {
			stream.Close()
		}
		return nil, errors.New("封面图像尺寸过大")
	}
	var pixels io.Reader = buffered
	if reopen {
		stream, err = open()
		if err != nil {
			return nil, err
		}
		pixels = stream
	}
	source, _, err := image.Decode(pixels)
	stream.Close()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	orientation := 1
	if format == "jpeg" {
		metadata, err := open()
		if err != nil {
			return nil, err
		}
		orientation = archive.JPEGOrientation(metadata)
		metadata.Close()
	}
	bounds := source.Bounds()
	maxWidth, maxHeight := 320.0, 480.0
	if orientation >= 5 && orientation <= 8 {
		maxWidth, maxHeight = maxHeight, maxWidth
	}
	scale := min(1.0, maxWidth/float64(bounds.Dx()), maxHeight/float64(bounds.Dy()))
	width := max(1, int(float64(bounds.Dx())*scale))
	height := max(1, int(float64(bounds.Dy())*scale))
	target := source
	if width != bounds.Dx() || height != bounds.Dy() {
		target = imaging.Resize(source, width, height, imaging.Box)
	}
	var output bytes.Buffer
	err = jpeg.Encode(&output, orientCover(target, orientation), &jpeg.Options{Quality: 85})
	return output.Bytes(), err
}

func (c *Covers) RemoveLibraryCovers(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("DELETE FROM covers WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?); DELETE FROM cover_candidates WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)", id, id)
	return err
}

func (c *Covers) RemoveOfflineCovers(tx *sql.Tx, ids string) error {
	_, err := tx.Exec("DELETE FROM covers WHERE book_id IN (SELECT value FROM json_each(?)); DELETE FROM cover_candidates WHERE book_id IN (SELECT value FROM json_each(?))", ids, ids)
	return err
}
