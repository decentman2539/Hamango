package archive

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func analysisZIP(t testing.TB, entries func(*zip.Writer)) string {
	t.Helper()
	filename := filepath.Join(t.TempDir(), "book.cbz")
	file, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	entries(z)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestAnalyzeZIP(t *testing.T) {
	for _, tc := range []struct {
		name, xml string
		warning   bool
	}{
		{"first", "<ComicInfo><Title>First</Title></ComicInfo>", false},
		{"broken", "<ComicInfo>", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filename := analysisZIP(t, func(z *zip.Writer) {
				for _, entry := range []struct{ name, data string }{
					{"__MACOSX/ComicInfo.xml", "bad"},
					{`part\COMICINFO.xml`, tc.xml},
					{"ComicInfo.xml", "<ComicInfo><Title>Later</Title></ComicInfo>"},
					{"10.jpg", ""}, {"2.PNG", ""}, {"2.PNG", ""},
					{"notes.txt", ""}, {"@eaDir/cover.jpg", ""}, {"._1.jpg", ""},
				} {
					w, err := z.Create(entry.name)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(w, entry.data); err != nil {
						t.Fatal(err)
					}
				}
			})
			got, err := Analyze(filename)
			if err != nil || got.Pages != 3 || (got.MetadataError != nil) != tc.warning || (!tc.warning && got.Metadata.Title != "First") {
				t.Fatalf("Analyze = %+v, %v", got, err)
			}
			data, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filename); err != nil {
				t.Fatal(err)
			}
			buffered, err := AnalyzeZIPBytes(filename, data)
			if err != nil || buffered.Pages != got.Pages || buffered.Metadata != got.Metadata || (buffered.MetadataError != nil) != tc.warning {
				t.Fatalf("buffered analysis reopened the file or changed metadata: %+v, %v", buffered, err)
			}
		})
	}
	t.Run("no pages", func(t *testing.T) {
		filename := analysisZIP(t, func(z *zip.Writer) {
			link := &zip.FileHeader{Name: "cover.jpg"}
			link.SetMode(os.ModeSymlink | 0777)
			if _, err := z.CreateHeader(link); err != nil {
				t.Fatal(err)
			}
		})
		if _, err := Analyze(filename); err == nil || err.Error() != "archive contains no readable pages" {
			t.Fatalf("Analyze = %v", err)
		}
	})
}

func analysisPages(t testing.TB, prefix string, pages, stride int) string {
	return analysisZIP(t, func(z *zip.Writer) {
		for i := range pages {
			name := fmt.Sprintf("%s%d.jpg", prefix, i*stride%pages+1)
			if _, err := z.CreateHeader(&zip.FileHeader{Name: name}); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestAnalyzeZIPDoesNotAllocateSortKeys(t *testing.T) {
	// Case folding for natural order allocates a copy of each mixed-case
	// name. Counting identical pages should not incur that per-page cost.
	const pages = 2000
	allocs := func(prefix string) float64 {
		filename := analysisPages(t, prefix, pages, 733)
		return testing.AllocsPerRun(3, func() {
			got, err := Analyze(filename)
			if err != nil || got.Pages != pages {
				t.Fatalf("Analyze = %+v, %v", got, err)
			}
		})
	}
	lower, mixed := allocs("chapter/page"), allocs("Chapter/Page")
	if mixed-lower > pages/10 {
		t.Fatalf("mixed-case names added %.0f allocations for %d pages", mixed-lower, pages)
	}
}

func BenchmarkAnalyzeZIP(b *testing.B) {
	if filename := os.Getenv("HAMANGO_BENCH_BOOK"); filename != "" {
		benchmarkAnalysis(b, filename, 0)
		return
	}
	const pages = 5000
	for _, stride := range []int{1, 733} {
		b.Run(fmt.Sprintf("stride%d", stride), func(b *testing.B) {
			benchmarkAnalysis(b, analysisPages(b, "Chapter/Page", pages, stride), pages)
		})
	}
}

func benchmarkAnalysis(b *testing.B, filename string, want int) {
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got, err := Analyze(filename)
		if err != nil || got.Pages == 0 || (want != 0 && got.Pages != want) {
			b.Fatalf("pages = %d, error = %v", got.Pages, err)
		}
	}
}
