package archive

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func chapterFixture(t testing.TB, chapters int, brokenFirst bool) string {
	t.Helper()
	original, err := zip.OpenReader("testdata/chapters.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	name := filepath.Join(t.TempDir(), "test.epub")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, entry := range original.File {
		switch {
		case entry.Name == "OPS/book.opf":
			raw, err := epubXML(entry)
			if err != nil {
				t.Fatal(err)
			}
			w, err := z.Create(entry.Name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(w, strings.Replace(string(raw), `<itemref idref="a"/>`, strings.Repeat(`<itemref idref="a"/>`, chapters-1), 1)); err != nil {
				t.Fatal(err)
			}
		case brokenFirst && entry.Name == "OPS/p/b.xhtml":
			w, err := z.Create(entry.Name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(w, "<html>"); err != nil {
				t.Fatal(err)
			}
		default:
			if err := z.Copy(entry); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestEPUBPageIndependentOfOtherChapters(t *testing.T) {
	name := chapterFixture(t, 3, true)
	stream, kind, err := OpenPage(context.Background(), name, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if kind != "application/json" {
		t.Fatal(kind)
	}
	if _, err := Analyze(name); err == nil {
		t.Fatal("analysis missed malformed first chapter")
	}
}

func BenchmarkOpenEPUBChapter(b *testing.B) {
	name := chapterFixture(b, 100, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stream, _, err := OpenPage(context.Background(), name, 100)
		if err != nil {
			b.Fatal(err)
		}
		if err := stream.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPositionInSecondStyledWord(t *testing.T) {
	name := filepath.Join(t.TempDir(), "styled.epub")
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	err = writer.AddFS(fstest.MapFS{
		"META-INF/container.xml": {Data: []byte("<container><rootfiles><rootfile full-path='book.opf'/></rootfiles></container>")},
		"book.opf":               {Data: []byte("<package><manifest><item id='a' href='chapter.xhtml' media-type='application/xhtml+xml'/></manifest><spine><itemref idref='a'/></spine></package>")},
		"chapter.xhtml":          {Data: []byte("<html><body><p>First</p><p><strong>North</strong> <em>shore</em></p></body></html>")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	page, block, err := DecodeEPUBPosition(name, "/body/DocFragment/body/p[2]/em/text().3")
	if err != nil || page != 1 || block != 1 {
		t.Fatal(page, block, err)
	}
}

func TestMissingEPUBImagePagePreservesOtherPages(t *testing.T) {
	name := filepath.Join(t.TempDir(), "partial.epub")
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	err = writer.AddFS(fstest.MapFS{
		"META-INF/container.xml": {Data: []byte("<container><rootfiles><rootfile full-path='book.opf'/></rootfiles></container>")},
		"book.opf":               {Data: []byte("<package><manifest><item id='a' href='lost.png' media-type='image/png'/><item id='b' href='text.xhtml' media-type='application/xhtml+xml'/></manifest><spine><itemref idref='a'/><itemref idref='b'/></spine></package>")},
		"text.xhtml":             {Data: []byte("<html><body><p>Still readable</p></body></html>")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := Analyze(name)
	if err != nil || info.Pages != 2 || info.MetadataError == nil {
		t.Fatal(info, err)
	}
	if stream, _, err := OpenPage(context.Background(), name, 1); err == nil {
		stream.Close()
		t.Fatal("missing page returned success")
	}
	stream, _, err := OpenPage(context.Background(), name, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	data, err := io.ReadAll(stream)
	if err != nil || !strings.Contains(string(data), "Still readable") {
		t.Fatal(string(data), err)
	}
}

func TestEPUBXMLRejectsInvalidChecksum(t *testing.T) {
	archive, err := zip.OpenReader("testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.Name != "META-INF/container.xml" {
			continue
		}
		file.CRC32 ^= 1
		if _, err := epubXML(file); !errors.Is(err, zip.ErrChecksum) {
			t.Fatalf("expected checksum error, got %v", err)
		}
		return
	}
	t.Fatal("fixture is missing container.xml")
}
