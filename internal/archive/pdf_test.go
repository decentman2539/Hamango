package archive

import (
	"context"
	"image/jpeg"
	"os/exec"
	"testing"
)

func TestPDFPages(t *testing.T) {
	for _, tool := range []string{"pdfinfo", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	const path = "testdata/colors.pdf"
	result, err := Analyze(path)
	if err != nil || result.Pages != 2 || result.Metadata.Title != "Color Study" || result.Metadata.Writer != "Fixture" {
		t.Fatal(result, err)
	}
	data, kind, err := OpenPage(context.Background(), path, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	img, err := jpeg.Decode(data)
	if err != nil || kind != "image/jpeg" {
		t.Fatal(kind, err)
	}
	r, _, b, _ := img.At(10, 10).RGBA()
	if b <= r {
		t.Fatal("expected blue second page")
	}
}
