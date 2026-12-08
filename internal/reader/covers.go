package reader

import (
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
	"path/filepath"
	"strings"
	"sync"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp"

	"mangagopher/internal/archive"
)

type Covers struct {
	db       *sql.DB
	generate sync.Mutex
}

func NewCovers(db *sql.DB) (*Covers, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS covers (
 book_id TEXT PRIMARY KEY, page INTEGER NOT NULL DEFAULT 1,
 version TEXT NOT NULL DEFAULT '', thumbnail BLOB) WITHOUT ROWID`)
	return &Covers{db: db}, err
}

func (c *Covers) Select(id string, page, total int) error {
	if page < 1 || page > total {
		return errors.New("封面页码超出范围")
	}
	_, err := c.db.Exec(`INSERT INTO covers(book_id,page) VALUES(?,?) ON CONFLICT(book_id)
 DO UPDATE SET page=excluded.page,thumbnail=NULL,version=''`, id, page)
	return err
}

func (c *Covers) Image(id, path, version string, total int) ([]byte, error) {
	version = "oriented-1:" + version
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		version = "epub-cover-2:" + version
	}
	c.generate.Lock()
	defer c.generate.Unlock()
	var selected int
	var storedVersion string
	var thumbnail []byte
	err := c.db.QueryRow("SELECT page,version,thumbnail FROM covers WHERE book_id=?", id).Scan(&selected, &storedVersion, &thumbnail)
	if errors.Is(err, sql.ErrNoRows) {
		selected = 1
	} else if err != nil {
		return nil, err
	}
	if storedVersion == version && len(thumbnail) > 0 {
		return thumbnail, nil
	}
	page := selected
	if page > total {
		page = 1
	}
	data, err := renderCover(path, page)
	if err != nil {
		return nil, err
	}
	_, err = c.db.Exec(`INSERT INTO covers(book_id,page,version,thumbnail) VALUES(?,?,?,?)
 ON CONFLICT(book_id) DO UPDATE SET version=excluded.version,thumbnail=excluded.thumbnail WHERE covers.page=excluded.page`, id, selected, version, data)
	return data, err
}

func (c *Covers) Preview(path string, page int) ([]byte, error) {
	c.generate.Lock()
	defer c.generate.Unlock()
	return renderCover(path, page)
}

func renderCover(path string, page int) ([]byte, error) {
	if archive.IsPDF(path) {
		return archive.RenderPDF(context.Background(), path, page, 320)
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
	stream, err := open()
	if err != nil {
		return nil, err
	}
	config, format, err := image.DecodeConfig(stream)
	stream.Close()
	if err != nil {
		return nil, err
	}
	if config.Width < 1 || config.Height < 1 || int64(config.Width) > 32000000/int64(config.Height) {
		return nil, errors.New("封面图像尺寸过大")
	}
	stream, err = open()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	source, err := imaging.Decode(stream, imaging.AutoOrientation(format == "jpeg"))
	if err != nil {
		return nil, err
	}
	bounds := source.Bounds()
	scale := min(1.0, 320.0/float64(bounds.Dx()), 480.0/float64(bounds.Dy()))
	width := max(1, int(float64(bounds.Dx())*scale))
	height := max(1, int(float64(bounds.Dy())*scale))
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			target.Set(x, y, source.At(bounds.Min.X+x*bounds.Dx()/width, bounds.Min.Y+y*bounds.Dy()/height))
		}
	}
	var output bytes.Buffer
	err = jpeg.Encode(&output, target, &jpeg.Options{Quality: 85})
	return output.Bytes(), err
}
