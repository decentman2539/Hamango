package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNumericPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"10.png", "4.AVIF", "3.JFIF", "notes.txt", "part2/@eaDir/page.jpg/SYNOPHOTO_THUMB_M.jpg", "__MACOSX/sub/cover.jpg", "part2/._page2.jpg", "./2.GIF", "1.WeBP", "part10/page1.jpg", "PART2/Page9.jpg", "part2/page10.jpg", "part2/page2.jpg", "part2/page1.jpg", `part2\3.png`, `part2\._ignored.png`, `__MACOSX\part2\extra.jpg`} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, name)
	}
	link := &zip.FileHeader{Name: "0.png"}
	link.SetMode(os.ModeSymlink | 0777)
	w, err := z.CreateHeader(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "1.WeBP"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	book, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if len(book.Pages) != 11 {
		t.Fatal(len(book.Pages))
	}
	for i, want := range []string{"1.WeBP", "./2.GIF", "3.JFIF", "4.AVIF", "10.png", "part2/3.png", "part2/page1.jpg", "part2/page2.jpg", "PART2/Page9.jpg", "part2/page10.jpg", "part10/page1.jpg"} {
		if book.Pages[i].Name != want {
			t.Errorf("page %d: %s", i+1, book.Pages[i].Name)
		}
	}
}

func TestRARVolume(t *testing.T) {
	volume, err := Open("testdata/colors.cbr")
	if err != nil {
		t.Fatal(err)
	}
	defer volume.Close()
	if len(volume.Pages) != 2 || volume.Pages[0].Name != "2.png" {
		t.Fatal(volume.Pages)
	}
	info, err := volume.Metadata()
	if err != nil || info.Title != "Ink Study" {
		t.Fatal(info, err)
	}
}

func TestEPUBSpineAndMetadata(t *testing.T) {
	volume, err := Open("testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer volume.Close()
	if len(volume.Pages) != 2 || volume.Pages[0].Name != "OPS/z.png" || volume.Pages[1].Name != "OPS/a.png" {
		t.Fatal(volume.Pages)
	}
	info, err := volume.Metadata()
	if err != nil || info.Title != "Panel Study" || info.Writer != "Fixture" {
		t.Fatal(info, err)
	}
}

func TestEPUBReleaseDate(t *testing.T) {
	analysis, err := Analyze("testdata/dated-chapters.epub")
	if err != nil || analysis.Metadata.ReleaseDate != "2024-02-29" {
		t.Fatalf("release date: %q, %v", analysis.Metadata.ReleaseDate, err)
	}
}

func TestEPUBTextChapter(t *testing.T) {
	stream, kind, err := OpenPage(context.Background(), "testdata/chapters.epub", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	raw, err := io.ReadAll(stream)
	if err != nil || kind != "application/json" || !strings.Contains(string(raw), "data:image/png;base64,") {
		t.Fatal(kind, err)
	}
	var blocks []chapterBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		t.Fatal(err)
	}
	for _, block := range blocks {
		text := block.Text
		for _, run := range block.Runs {
			text += run.Text
		}
		if text == "Beyond the moon the sky cleared." {
			return
		}
	}
	t.Fatal("chapter paragraph missing")
}

func TestEPUBContentsFollowNavigationLabels(t *testing.T) {
	entries, err := EPUBContents("testdata/chapters.epub")
	if err != nil || len(entries) != 2 || entries[0].Title != "Opening" || entries[0].Page != 1 || entries[1].Title != "Crossing at night" || entries[1].Page != 2 {
		t.Fatal(entries, err)
	}
}

func TestEPUBNestedNCX(t *testing.T) {
	data := []byte(`<ncx><navMap><navPoint><navLabel><text>Start</text></navLabel><content src="p/a.xhtml"/><navPoint><navLabel><text>Later</text></navLabel><content src="p/b.xhtml#scene"/></navPoint></navPoint></navMap></ncx>`)
	entries, err := ncxLinks(data, "OPS/toc.ncx", map[string]int{"OPS/p/a.xhtml": 2, "OPS/p/b.xhtml": 5})
	if err != nil || len(entries) != 2 || entries[0].Page != 2 || entries[1] != (ContentsEntry{"Later", 5, "scene"}) {
		t.Fatal(entries, err)
	}
}

func TestKOReaderDocumentID(t *testing.T) {
	got, err := KOReaderDocumentID("testdata/chapters.epub")
	if err != nil || got != "ef01237629bced6d06246efbbb755b07" {
		t.Fatal(got, err)
	}
}

func TestKOReaderSamplingBoundaries(t *testing.T) {
	data := make([]byte, 5121)
	for i := range data {
		data[i] = byte(i/1024 + i%127)
	}
	file := filepath.Join(t.TempDir(), "sample")
	for _, size := range []int{0, 1023, 1024, 1025, 2047, 2048, 2049, 4096, 4097, 5120, 5121} {
		if err := os.WriteFile(file, data[:size], 0600); err != nil {
			t.Fatal(err)
		}
		digest := md5.New()
		digest.Write(data[:min(size, 2048)])
		if size > 4096 {
			digest.Write(data[4096:min(size, 5120)])
		}
		got, err := KOReaderDocumentID(file)
		if err != nil || got != fmt.Sprintf("%x", digest.Sum(nil)) {
			t.Fatalf("size %d: %s, %v", size, got, err)
		}
		var streamed KOReaderSamples
		for start := 0; start < size; start += 333 {
			streamed.Add(data[start:min(start+333, size)])
		}
		if streamed.DocumentID() != got {
			t.Fatalf("sample split across reads at size %d", size)
		}
	}
}

func TestKOReaderEPUBParagraph(t *testing.T) {
	const file = "testdata/chapters.epub"
	for _, test := range []struct {
		path        string
		page, block int
	}{
		{"/body/DocFragment/body/img.0", 1, 0},
		{"/body/DocFragment[2]/body/p[2]/text().3", 2, 3},
		{"/body/DocFragment[2]/body/p[1]/em/text().0", 2, 1},
		{"/body/DocFragment[2].0", 2, 0},
	} {
		page, block, err := DecodeEPUBPosition(file, test.path)
		if err != nil || page != test.page || block != test.block {
			t.Fatalf("%s: %d/%d %v", test.path, page, block, err)
		}
		s, fraction, err := EncodeEPUBPosition(file, page, block)
		if err != nil {
			t.Fatal(err)
		}
		if want := float64(test.block) / 4; fraction != want {
			t.Fatalf("block %d: fraction %g, want %g", test.block, fraction, want)
		}
		p, b, err := DecodeEPUBPosition(file, s)
		if err != nil || p != page || b != block {
			t.Fatal(s, p, b, err)
		}
	}
	for _, s := range []string{"/body/DocFragment[0].0", "/body/DocFragment[99].0", "/body/DocFragment[2]/body/p[99]/text().0"} {
		if _, _, err := DecodeEPUBPosition(file, s); err == nil {
			t.Fatal(s)
		}
	}
}

func TestEPUBSyncSkipsNonLinearPageWithoutRenumberingDeviceFragments(t *testing.T) {
	z, err := zip.OpenReader("testdata/chapters.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	file := filepath.Join(t.TempDir(), "extra.epub")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	out := zip.NewWriter(f)
	for _, entry := range z.File {
		if entry.Name != "OPS/book.opf" {
			if err := out.Copy(entry); err != nil {
				t.Fatal(err)
			}
			continue
		}
		raw, err := epubXML(entry)
		if err != nil {
			t.Fatal(err)
		}
		w, err := out.Create(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.WriteString(w, strings.Replace(string(raw), "<spine>", "<spine><itemref idref=\"contents\" linear=\"no\"/>", 1))
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := DecodeEPUBPosition(file, "/body/DocFragment.0"); err == nil {
		t.Fatal("nonlinear entry mapped to web page")
	}
	pos, _, err := EncodeEPUBPosition(file, 2, 3)
	if err != nil || pos != "/body/DocFragment[3]/body/p[2].0" {
		t.Fatal(pos, err)
	}
	page, block, err := DecodeEPUBPosition(file, pos)
	if err != nil || page != 2 || block != 3 {
		t.Fatal(page, block, err)
	}
}

func parseChapter(t *testing.T, markup string) []chapterBlock {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.Create("chapter.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(w, markup); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := epubBlocks(files.File[0], false, true, nil)
	if err != nil {
		t.Fatal(blocks, err)
	}
	return blocks
}

func TestChapterDefinitions(t *testing.T) {
	blocks := parseChapter(t, "<html><body><dl><dt>月海</dt><dd id='sea'>月面暗区</dd></dl><p>下一段</p></body></html>")
	if len(blocks) != 3 || blocks[0].Text != "月海" || blocks[1].Text != "月面暗区" || blocks[2].Text != "下一段" || !reflect.DeepEqual(blocks[1].Anchors, []string{"sea"}) {
		t.Fatal(blocks)
	}
}

func TestChapterKeepsTypesetSpaces(t *testing.T) {
	blocks := parseChapter(t, "<html><body>\n<p> 　山月<br/>　潮声&nbsp; </p>\n<p id='pause'>&#160;</p>\n</body></html>")
	if len(blocks) != 2 {
		t.Fatalf("blocks: %+v", blocks)
	}
	want := []textRun{{Text: "　山月"}, {Break: true}, {Text: "　潮声\u00a0"}}
	if !reflect.DeepEqual(blocks[0].Runs, want) || blocks[1].Text != "\u00a0" || blocks[1].source == "" {
		t.Fatalf("%+v", blocks)
	}
}

func TestChapterEmphasis(t *testing.T) {
	blocks := parseChapter(t, "<html><body><p>读 <strong>这<em>里</em><br/><br/>下一行</strong> 。</p><p><a href='#note'>普通</a></p></body></html>")
	if len(blocks) != 2 {
		t.Fatal(blocks)
	}
	want := []textRun{{Text: "读 "}, {Text: "这", Bold: true}, {Text: "里", Bold: true, Italic: true}, {Break: true}, {Break: true}, {Text: "下一行", Bold: true}, {Text: " 。"}}
	if !reflect.DeepEqual(blocks[0].Runs, want) || !reflect.DeepEqual(blocks[1].Runs, []textRun{{Text: "普通", Fragment: "note", Link: 1}}) {
		t.Fatal(blocks)
	}
}

func TestCrossChapterFootnotes(t *testing.T) {
	for _, tc := range []struct {
		page, target int
		fragment     string
	}{{1, 2, "note"}, {2, 1, "top"}} {
		stream, _, err := OpenPage(context.Background(), "testdata/footnotes.epub", tc.page)
		if err != nil {
			t.Fatal(err)
		}
		var blocks []chapterBlock
		err = json.NewDecoder(stream).Decode(&blocks)
		stream.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(blocks) == 0 || len(blocks[len(blocks)-1].Runs) != 1 {
			t.Fatalf("missing footnote on page %d", tc.page)
		}
		link := blocks[len(blocks)-1].Runs[0]
		if link.Page != tc.target || link.Fragment != tc.fragment {
			t.Fatal(link)
		}
	}
}

func TestLinkedImagePage(t *testing.T) {
	const file = "testdata/image-footnote.epub"
	volume, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer volume.Close()
	if volume.Pages[0].Name != "OPS/z.png" {
		t.Fatal(volume.Pages[0].Name)
	}
	stream, kind, err := OpenPage(context.Background(), file, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var blocks []chapterBlock
	if err := json.NewDecoder(stream).Decode(&blocks); err != nil {
		t.Fatal(err)
	}
	if kind != "application/json" || len(blocks) != 1 || blocks[0].Page != 2 || blocks[0].Fragment != "note" || !strings.HasPrefix(blocks[0].Image, "data:image/png;") {
		t.Fatal(kind, len(blocks))
	}
}

func TestEPUBEmptyNavigationUsesNCX(t *testing.T) {
	entries, err := EPUBContents("testdata/dual-contents.epub")
	if err != nil || len(entries) != 1 || entries[0] != (ContentsEntry{"Lighthouse", 2, "scene two"}) {
		t.Fatal(entries, err)
	}
}

func TestChapterWithMissingIllustration(t *testing.T) {
	blocks := parseChapter(t, "<html><body><p>Before</p><img id='panel' src='lost.png' alt='Moon'/><p>After</p></body></html>")
	stream, err := chapterPage(blocks, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var result []chapterBlock
	if err := json.NewDecoder(stream).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result) != 3 || result[1].Kind != "missing-image" || result[1].Image != "" || result[1].Text != "Moon" || len(result[1].Anchors) == 0 {
		t.Fatalf("missing illustration lost its position or description: %+v", result)
	}
	if _, err := chapterPage(blocks[1:2], nil); err == nil {
		t.Fatal("chapter with no readable content should report an error")
	}
}

func TestRARWithCBZExtension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	data, err := os.ReadFile("testdata/colors.cbr")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	a, err := Analyze(path)
	if err != nil || a.Pages != 2 || a.Metadata.Title != "Ink Study" {
		t.Fatal(a, err)
	}
	for _, open := range []func(string) (*Volume, error){Open, func(path string) (*Volume, error) { return OpenForReading(context.Background(), path) }} {
		v, err := open(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Pages) != 2 || v.Pages[0].Name != "2.png" {
			t.Fatal(v.Pages)
		}
		r, err := v.Pages[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, r); err != nil || n == 0 {
			t.Fatal(n, err)
		}
		r.Close()
		v.Close()
	}
}

func TestZeroCoverBeforeNumericPages(t *testing.T) {
	v := new(Volume)
	for _, n := range []string{"10.png", "1.png", "00_cover.png", "2.png"} {
		v.appendPage(member{Name: n})
	}
	if _, err := v.ordered(renamedRAROrder); err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"00_cover.png", "1.png", "2.png", "10.png"} {
		if v.Pages[i].Name != n {
			t.Fatal(i, v.Pages[i].Name)
		}
	}
	if _, err := v.ordered(standardOrder); err != nil || v.Pages[0].Name != "1.png" {
		t.Fatal("legacy page references changed", err)
	}
}
