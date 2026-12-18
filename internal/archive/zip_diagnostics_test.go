package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func TestZIPNoPageDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []string
		want    string
	}{
		{"video", []string{"movie.WEBM"}, "压缩包仅含视频，没有漫画页"},
		{"video metadata", []string{"clips/", "clips/one.mp4", "clips/two.mov", "ComicInfo.xml", "metadata.json", "README.txt", "Thumbs.db", "__MACOSX/._movie.mp4"}, "压缩包仅含视频，没有漫画页"},
		{"unknown", []string{"movie.mp4", "content.bin"}, "archive contains no readable pages"},
		{"nested", []string{"movie.mp4", "chapter.zip"}, "archive contains no readable pages"},
		{"metadata", []string{"ComicInfo.xml", "README.txt"}, "archive contains no readable pages"},
		{"empty", nil, "archive contains no readable pages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filename := analysisZIP(t, func(z *zip.Writer) {
				for _, name := range tc.entries {
					if _, err := z.Create(name); err != nil {
						t.Fatal(err)
					}
				}
			})
			assertZIPDiagnostic(t, filename, tc.want)
		})
	}
}

func assertZIPDiagnostic(t *testing.T, filename, want string) {
	t.Helper()
	if _, err := Analyze(filename); err == nil || err.Error() != want {
		t.Errorf("Analyze error = %v, want %q", err, want)
	}
	for name, open := range map[string]func() (*Volume, error){
		"Open":           func() (*Volume, error) { return Open(filename) },
		"OpenForReading": func() (*Volume, error) { return OpenForReading(context.Background(), filename) },
	} {
		v, err := open()
		if v != nil {
			v.Close()
		}
		if err == nil || err.Error() != want {
			t.Errorf("%s error = %v, want %q", name, err, want)
		}
	}
}

func TestZIPDirectoryMismatchDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"signature", func(data []byte) { data[0] = 0 }},
		{"filename", func(data []byte) { copy(data[30:], "cover.jpg") }},
		{"method", func(data []byte) { binary.LittleEndian.PutUint16(data[8:10], zip.Store) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filename := analysisZIP(t, func(z *zip.Writer) {
				if _, err := z.Create("movie.mp4"); err != nil {
					t.Fatal(err)
				}
			})
			data, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(data)
			if err := os.WriteFile(filename, data, 0600); err != nil {
				t.Fatal(err)
			}
			assertZIPDiagnostic(t, filename, "ZIP 目录与文件头不一致，请检查归档")
		})
	}
}

func TestZIPVideoDiagnosticDoesNotInflate(t *testing.T) {
	filename := analysisZIP(t, func(z *zip.Writer) {
		w, err := z.CreateRaw(&zip.FileHeader{Name: "movie.webm", Method: zip.Deflate, CompressedSize64: 3, UncompressedSize64: 1 << 40})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("bad")); err != nil {
			t.Fatal(err)
		}
	})
	assertZIPDiagnostic(t, filename, "压缩包仅含视频，没有漫画页")
}

func TestZIPVideoWithComicPage(t *testing.T) {
	filename := analysisZIP(t, func(z *zip.Writer) {
		for _, name := range []string{"movie.mp4", "cover.jpg"} {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, "page payload"); err != nil {
				t.Fatal(err)
			}
		}
	})
	if got, err := Analyze(filename); err != nil || got.Pages != 1 {
		t.Fatalf("Analyze = %+v, %v", got, err)
	}
	v, err := OpenForReading(context.Background(), filename)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	r, err := v.Pages[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(data, []byte("page payload")) {
		t.Fatalf("page = %q, %v", data, err)
	}
}

func TestZIPVideoDiagnosticConservative(t *testing.T) {
	for _, special := range []bool{false, true} {
		filename := analysisZIP(t, func(z *zip.Writer) {
			if _, err := z.Create("movie.mp4"); err != nil {
				t.Fatal(err)
			}
			header := &zip.FileHeader{Name: "supplement.mp4"}
			if special {
				header.SetMode(os.ModeSymlink | 0777)
			} else {
				header.Name = strings.Repeat("v", 10) + ".unknown"
			}
			if _, err := z.CreateHeader(header); err != nil {
				t.Fatal(err)
			}
		})
		assertZIPDiagnostic(t, filename, "archive contains no readable pages")
	}
}

func TestZIPVideoDiagnosticBudgetAndPrefix(t *testing.T) {
	t.Run("entry budget", func(t *testing.T) {
		filename := analysisZIP(t, func(z *zip.Writer) {
			for i := range 257 {
				if _, err := z.Create(fmt.Sprintf("%d.mp4", i)); err != nil {
					t.Fatal(err)
				}
			}
		})
		assertZIPDiagnostic(t, filename, "archive contains no readable pages")
	})
	t.Run("prefix", func(t *testing.T) {
		filename := analysisZIP(t, func(z *zip.Writer) {
			if _, err := z.Create("movie.mp4"); err != nil {
				t.Fatal(err)
			}
		})
		data, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, append([]byte("archive prefix"), data...), 0600); err != nil {
			t.Fatal(err)
		}
		assertZIPDiagnostic(t, filename, "archive contains no readable pages")
	})
}

func BenchmarkZIPNoPageDiagnostics(b *testing.B) {
	for _, count := range []int{1, 13, 256} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			filename := analysisZIP(b, func(z *zip.Writer) {
				for i := range count {
					if _, err := z.Create(fmt.Sprintf("%d.mp4", i)); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := Analyze(filename); err == nil || err.Error() != "压缩包仅含视频，没有漫画页" {
					b.Fatal(err)
				}
			}
		})
	}
}
