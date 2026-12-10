package archive

import (
	"context"
	"os/exec"
	"slices"
	"testing"
)

func TestPDFPageSizes(t *testing.T) {
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		t.Skip("pdfinfo unavailable")
	}
	got, err := PageSizes(context.Background(), "testdata/colors.pdf", 2)
	if err != nil || !slices.Equal(got, []PageSize{{90, 120}, {120, 90}}) {
		t.Fatal(got, err)
	}
}

func TestPageSizesUseDisplayedDimensions(t *testing.T) {
	got, err := PageSizes(context.Background(), "../reader/testdata/jpeg-orientation.cbz", 8)
	if err != nil {
		t.Fatal(err)
	}
	for i, size := range got {
		want := PageSize{Width: 80, Height: 40}
		if i >= 4 {
			want.Width, want.Height = want.Height, want.Width
		}
		if size != want {
			t.Fatalf("page %d: got %+v, want %+v", i+1, size, want)
		}
	}
}
