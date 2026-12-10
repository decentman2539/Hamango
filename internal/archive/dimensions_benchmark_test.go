package archive

import (
	"archive/zip"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Count image bytes delivered by each ZIP entry, including decoder read-ahead.
type measuredPage struct {
	io.Reader
	bytes int
}

func (p *measuredPage) Read(buf []byte) (int, error) {
	n, err := p.Reader.Read(buf)
	p.bytes += n
	return n, err
}

func BenchmarkCBZPageDimensions(b *testing.B) {
	benchmarkPageHeaders(b, zip.Store, "png", func(w io.Writer, img image.Image) error {
		return png.Encode(w, img)
	}, png.DecodeConfig)
}

func BenchmarkCBZDeflatedPageDimensions(b *testing.B) {
	benchmarkPageHeaders(b, zip.Deflate, "png", func(w io.Writer, img image.Image) error {
		return png.Encode(w, img)
	}, png.DecodeConfig)
}

func BenchmarkCBZGIFHeaders(b *testing.B) {
	benchmarkPageHeaders(b, zip.Store, "gif", func(w io.Writer, img image.Image) error {
		return gif.Encode(w, img, &gif.Options{NumColors: 16})
	}, gif.DecodeConfig)
}

// The JPEG decoder reports the encoded dimensions, including when EXIF requests rotation.
func BenchmarkCBZJPEGHeaders(b *testing.B) {
	benchmarkPageHeaders(b, zip.Store, "jpg", func(w io.Writer, img image.Image) error {
		return jpeg.Encode(w, img, nil)
	}, jpeg.DecodeConfig)
}

func benchmarkPageHeaders(b *testing.B, method uint16, ext string, encode func(io.Writer, image.Image) error, decode func(io.Reader) (image.Config, error)) {
	path := filepath.Join(b.TempDir(), "mixed.cbz")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	book := zip.NewWriter(file)
	for page := 8; page >= 1; page-- {
		width, height := 480, 680
		if page == 4 {
			width, height = height, width
		}
		img := image.NewRGBA(image.Rect(0, 0, width, height))
		for y := range height {
			for x := range width {
				img.SetRGBA(x, y, color.RGBA{uint8(x * y), uint8(x + page), uint8(y), 255})
			}
		}
		entry, err := book.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%d.%s", page, ext), Method: method})
		if err != nil {
			b.Fatal(err)
		}
		if err := encode(entry, img); err != nil {
			b.Fatal(err)
		}
	}
	if err := book.Close(); err != nil {
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		volume, err := Open(path)
		if err != nil {
			b.Fatal(err)
		}
		var bytes int
		for j, member := range volume.Pages {
			stream, err := member.Open()
			if err != nil {
				b.Fatal(err)
			}
			reader := measuredPage{Reader: stream}
			config, err := decode(&reader)
			stream.Close()
			if err != nil || member.Name != fmt.Sprintf("%d.%s", j+1, ext) || (config.Width > config.Height) != (j == 3) {
				b.Fatalf("page %d: %s %+v %v", j+1, member.Name, config, err)
			}
			bytes += reader.bytes
		}
		if len(volume.Pages) != 8 {
			b.Fatalf("got %d pages", len(volume.Pages))
		}
		volume.Close()
		b.ReportMetric(float64(bytes), "image-bytes/op")
	}
}
