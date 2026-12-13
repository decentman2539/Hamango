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
	"strconv"
	"strings"

	"github.com/disintegration/imaging"

	"mangagopher/internal/archive"
)

type Covers struct {
	db      *sql.DB
	budget  *renderBudget
	reading readingCache
}

func NewCovers(db *sql.DB) (*Covers, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS covers (
 book_id TEXT PRIMARY KEY, page INTEGER NOT NULL DEFAULT 1,
 version TEXT NOT NULL DEFAULT '', thumbnail BLOB) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS page_previews (version TEXT UNIQUE NOT NULL, thumbnail BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS reading_images (version TEXT UNIQUE NOT NULL, image BLOB NOT NULL CHECK(length(image) BETWEEN 1 AND 1048576));
 CREATE TRIGGER IF NOT EXISTS trim_reading_images AFTER INSERT ON reading_images BEGIN
   DELETE FROM reading_images WHERE rowid <= NEW.rowid - 64;
 END;
 CREATE TABLE IF NOT EXISTS cover_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT, book_id TEXT NOT NULL, thumbnail BLOB NOT NULL, UNIQUE(book_id,thumbnail));
 INSERT OR IGNORE INTO cover_candidates(book_id,thumbnail) SELECT book_id,thumbnail FROM covers WHERE version='uploaded';`)
	return &Covers{db: db, budget: newRenderBudget(renderCores())}, err
}

func (c *Covers) Select(id string, page, total int) error {
	if page < 1 || page > total {
		return errors.New("封面页码超出范围")
	}
	_, err := c.db.Exec(`INSERT INTO covers(book_id,page) VALUES(?,?) ON CONFLICT(book_id)
 DO UPDATE SET page=excluded.page,thumbnail=NULL,version='' WHERE covers.page<>excluded.page OR covers.version='uploaded'`, id, page)
	return err
}

func coverVersion(path, version string) string {
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		return "epub-cover-2:" + version
	}
	return "cover-4:" + version
}

func (c *Covers) Image(ctx context.Context, id, path, version string, total int) ([]byte, error) {
	return c.image(ctx, id, path, coverVersion(path, version), total, foreground)
}

// WarmCover checks only metadata during startup, without reading each stored JPEG.
func (c *Covers) WarmCover(ctx context.Context, id, path, version string, total int) error {
	version = coverVersion(path, version)
	var ready bool
	err := c.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM covers WHERE book_id=? AND (version=? OR version='uploaded') AND thumbnail IS NOT NULL)`, id, version).Scan(&ready)
	if err != nil || ready {
		return err
	}
	_, err = c.image(ctx, id, path, version, total, backfill)
	return err
}

func (c *Covers) image(ctx context.Context, id, path, version string, total int, priority renderPriority) ([]byte, error) {
	selected, thumbnail, err := c.cached(ctx, id, version)
	if err != nil || len(thumbnail) > 0 {
		return thumbnail, err
	}
	key := "cover:" + id + ":" + version + ":" + strconv.Itoa(selected)
	return c.budget.run(ctx, key, priority, func() ([]byte, error) {
		selected, thumbnail, err := c.cached(ctx, id, version)
		if err != nil || len(thumbnail) > 0 {
			return thumbnail, err
		}
		page := selected
		if page > total {
			page = 1
		}
		data, err := c.budget.renderCover(ctx, path, page, priority)
		if err != nil {
			return nil, err
		}
		// The worker may have been rendering while the library was removed.
		query := `INSERT INTO covers(book_id,page,version,thumbnail) SELECT ?1,?2,?3,?4`
		if priority == backfill {
			query += ` WHERE EXISTS(SELECT 1 FROM shelf WHERE id=?1)`
		}
		_, err = c.db.ExecContext(ctx, query+`
 ON CONFLICT(book_id) DO UPDATE SET version=excluded.version,thumbnail=excluded.thumbnail WHERE covers.page=excluded.page AND covers.version<>'uploaded'`, id, selected, version, data)
		return data, err
	})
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

func (c *Covers) Preview(ctx context.Context, path string, page int, version string) ([]byte, error) {
	return c.preview(ctx, path, page, version, foreground)
}

// WarmPreview never waits behind a foreground render or transfers the JPEG.
func (c *Covers) WarmPreview(ctx context.Context, path string, page int, version string) error {
	if version == "" {
		return nil
	}
	// Adjacent windows overlap. An index lookup avoids loading cached JPEGs.
	var ready bool
	err := c.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM page_previews WHERE version=?)", version).Scan(&ready)
	if err != nil || ready {
		return err
	}
	_, err = c.preview(ctx, path, page, version, speculative)
	return err
}

func (c *Covers) preview(ctx context.Context, path string, page int, version string, priority renderPriority) ([]byte, error) {
	cached := func() ([]byte, error) {
		if version == "" {
			return nil, nil
		}
		var data []byte
		err := c.db.QueryRowContext(ctx, "SELECT thumbnail FROM page_previews WHERE version=?", version).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return data, err
	}
	if priority == foreground {
		if hit, err := cached(); err != nil || hit != nil {
			return hit, err
		}
	}
	return c.budget.run(ctx, version, priority, func() ([]byte, error) {
		if hit, err := cached(); err != nil || hit != nil {
			return hit, err
		}
		data, err := c.budget.renderCover(ctx, path, page, priority)
		if err == nil && version != "" {
			// A failed cache write need not fail an online image.
			_, _ = c.db.ExecContext(ctx, `INSERT OR IGNORE INTO page_previews VALUES(?,?);
 DELETE FROM page_previews WHERE rowid <= (SELECT max(rowid)-2048 FROM page_previews)`, version, data)
		}
		return data, err
	})
}

func (b *renderBudget) renderCover(ctx context.Context, path string, page int, priority renderPriority) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if archive.IsPDF(path) {
		return archive.RenderPDF(ctx, path, page, 320)
	}
	var volume *archive.Volume
	var err error
	if priority == backfill {
		// One-off scans should not evict the reader's active books.
		volume, err = archive.Open(path)
	} else {
		volume, err = archive.OpenForReading(ctx, path)
	}
	if err != nil {
		return nil, err
	}
	defer volume.Close()
	if page < 1 || page > len(volume.Pages) {
		return nil, errors.New("封面页不存在")
	}
	file := volume.Pages[page-1]
	open, size := file.Open, file.ImageBytes()
	if strings.HasSuffix(file.Name, ".chapter") {
		if volume.EPUBCover != nil {
			open, size = volume.EPUBCover, 0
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
	return b.renderImage(ctx, open, archive.MaxPageJPEGPixels, priority, size)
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
	return c.budget.run(ctx, "", foreground, func() ([]byte, error) {
		thumbnail, err := c.budget.renderImage(ctx, func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(image)), nil
		}, archive.MaxThumbnailPixels, foreground, uint64(len(image)))
		if err != nil {
			return nil, ErrInvalidCover
		}
		return thumbnail, nil
	})
}

// Stop reading abandoned pages between codec fills, including a large
// preallocated ReadFrom for a compressed AVIF or WebP.
type pageInput struct {
	ctx context.Context
	src io.Reader
}

func (r pageInput) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p[:min(len(p), 64<<10)])
}

func (b *renderBudget) renderImage(ctx context.Context, open func() (io.ReadCloser, error), jpegLimit int, priority renderPriority, size uint64) ([]byte, error) {
	reading := priority == readingPage
	stream, err := open()
	if err != nil {
		return nil, err
	}
	buffered := bufio.NewReader(pageInput{ctx, stream})
	config, format, orientation, reopen, err := archive.ImageHeader(buffered)
	if err != nil {
		stream.Close()
		return nil, err
	}
	if reading && format != "jpeg" && (format != "png" || reopen || !supportedStillPNG(buffered)) {
		stream.Close()
		return nil, nil
	}
	limit := archive.MaxThumbnailPixels
	if format == "jpeg" {
		limit = jpegLimit
	}
	if config.Width < 1 || config.Height < 1 || config.Width > limit/config.Height {
		stream.Close()
		return nil, errors.New("封面图像尺寸过大")
	}
	var pixels io.Reader = buffered
	if reopen {
		stream.Close()
		stream, err = open()
		if err != nil {
			return nil, err
		}
		pixels = pageInput{ctx, stream}
	}
	var reserved, retryCost int64
	reserve := func(cost int64) error {
		if reading {
			cost += 24 << 20 // resize buffers and encoded output
		}
		if reserved != 0 {
			if !b.growDecode(reserved, cost) {
				retryCost = cost
				return errDecodeGrowth
			}
		} else if err := b.acquireDecode(ctx, cost); err != nil {
			return err
		}
		reserved = cost
		return nil
	}
	defer func() {
		if reserved != 0 {
			b.releaseDecode(reserved)
		}
	}()
	if format == "avif" || (reading && format == "png") {
		area := int64(config.Width * config.Height)
		cost := area * 6
		if format == "avif" && !reopen && b.decodeBytes > 0 && archive.CompactAVIF(buffered) {
			cost = area * 5 / 2
		}
		if err := reserve(cost); err != nil {
			stream.Close()
			return nil, err
		}
	}
	if format == "jpeg" && orientation == 0 {
		orientation = archive.JPEGOrientation(pixels)
		stream.Close()
		stream, err = open()
		if err != nil {
			return nil, err
		}
		pixels = pageInput{ctx, stream}
	}
	var source image.Image
	var encoded []byte
	w, h := coverSize(config.Width, config.Height, orientation)
	quality := 85
	if reading {
		w, h = readingSize(config.Width, config.Height)
		if w == 0 || (format == "jpeg" && orientation == 0) {
			stream.Close()
			return nil, nil
		}
		quality = 80
	}
	switch format {
	case "avif":
		source, err = archive.DecodeAVIF(pixels, w, h, size, b.avifThreads(priority, config.Width*config.Height))
	case "webp":
		source, err = archive.DecodeWebP(pixels, w, h, size)
	case "jpeg", "png":
		decode := func(r io.Reader, grant func(int64) error) error {
			var err error
			opts := archive.JPEGDecode{Context: ctx, Size: size, Reserve: grant}
			if reading && format == "jpeg" && orientation == 1 {
				encoded, err = archive.TranscodeJPEG(r, config, w, h, quality, opts)
				if err != nil || encoded != nil {
					return err
				}
			}
			source, err = archive.DecodeThumbnail(r, format, config, w, h, opts)
			return err
		}
		err = decode(pixels, reserve)
		if errors.Is(err, errDecodeGrowth) {
			// The failed call has already destroyed its coefficient store.
			// Release before waiting and reopen only after winning the full grant.
			stream.Close()
			b.releaseDecode(reserved)
			reserved = 0
			if err := b.acquireDecode(ctx, retryCost); err != nil {
				return nil, err
			}
			reserved = retryCost
			stream, err = open()
			if err != nil {
				return nil, err
			}
			err = decode(pageInput{ctx, stream}, nil)
		}
	default:
		source, _, err = image.Decode(pixels)
		if err == nil {
			// A GIF's first frame can occupy only part of its logical screen.
			w, h = coverSize(source.Bounds().Dx(), source.Bounds().Dy(), orientation)
		}
	}
	stream.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if encoded != nil {
		return encoded, nil
	}
	bounds := source.Bounds()
	target := source
	if w != bounds.Dx() || h != bounds.Dy() {
		target = imaging.Resize(source, w, h, imaging.Box)
	}
	target = orientCover(target, orientation)
	if reading && format == "png" {
		opacity, ok := target.(interface{ Opaque() bool })
		if !ok || !opacity.Opaque() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			img, ok := target.(*image.NRGBA)
			if !ok {
				img = imaging.Clone(target)
			}
			return archive.EncodeWebP(img)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return archive.EncodeJPEG(target, quality)
}

func coverSize(w, h, orientation int) (int, int) {
	maxWidth, maxHeight := 320.0, 480.0
	if orientation >= 5 && orientation <= 8 {
		maxWidth, maxHeight = maxHeight, maxWidth
	}
	scale := min(1.0, maxWidth/float64(w), maxHeight/float64(h))
	return max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
}

func (c *Covers) RemoveLibraryCovers(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("DELETE FROM covers WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?); DELETE FROM cover_candidates WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)", id, id)
	return err
}

func (c *Covers) RemoveOfflineCovers(tx *sql.Tx, ids string) error {
	_, err := tx.Exec("DELETE FROM covers WHERE book_id IN (SELECT value FROM json_each(?)); DELETE FROM cover_candidates WHERE book_id IN (SELECT value FROM json_each(?))", ids, ids)
	return err
}
