package archive

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"time"
)

type epubItem struct {
	Properties string `xml:"properties,attr"`
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	Media      string `xml:"media-type,attr"`
}
type epubPackage struct {
	Meta []struct {
		Name    string `xml:"name,attr"`
		Content string `xml:"content,attr"`
	} `xml:"metadata>meta"`
	Title     string     `xml:"metadata>title"`
	Authors   []string   `xml:"metadata>creator"`
	Summary   string     `xml:"metadata>description"`
	Date      string     `xml:"metadata>date"`
	Manifest  []epubItem `xml:"manifest>item"`
	SpineInfo struct {
		TOC     string `xml:"toc,attr"`
		Entries []struct {
			Ref    string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

func epubXML(file *zip.File) ([]byte, error) {
	if file == nil {
		return nil, errors.New("EPUB 缺少文档")
	}
	const maxSize = 4 << 20
	if file.UncompressedSize64 > maxSize {
		return nil, errors.New("EPUB 文档过大")
	}
	stream, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	// Read past the declared size to let the ZIP reader check the checksum.
	data := make([]byte, int(file.UncompressedSize64)+1)
	for n := 0; n < len(data); {
		read, err := stream.Read(data[n:])
		n += read
		if err == io.EOF && n == len(data)-1 {
			return data[:n], nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, zip.ErrFormat
}

func epubPath(document, href string) (string, error) {
	u, err := url.Parse(href)
	if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(u.Path, "/") || u.Path == "" {
		return "", errors.New("EPUB 资源位置无效")
	}
	name := path.Join(path.Dir(document), u.Path)
	if name == ".." || strings.HasPrefix(name, "../") {
		return "", errors.New("EPUB 资源超出归档")
	}
	return name, nil
}

func (book *epubPackage) manifestPaths(document string) map[string]string {
	paths := make(map[string]string)
	for _, item := range book.Manifest {
		name, err := epubPath(document, item.Href)
		if err == nil {
			paths[item.ID] = name
		}
	}
	return paths
}

func (book *epubPackage) spinePages(paths map[string]string) (map[string]int, int) {
	pages := make(map[string]int)
	count := 0
	for _, entry := range book.SpineInfo.Entries {
		if entry.Linear == "no" {
			continue
		}
		count++
		if name := paths[entry.Ref]; name != "" {
			pages[name] = count
		}
	}
	return pages, count
}

type textRun struct {
	Link     int    `json:"link,omitempty"`
	Page     int    `json:"page,omitempty"`
	Fragment string `json:"fragment,omitempty"`
	Break    bool   `json:"break,omitempty"`
	Text     string `json:"text,omitempty"`
	Bold     bool   `json:"bold,omitempty"`
	Italic   bool   `json:"italic,omitempty"`
}

type chapterBlock struct {
	Page          int       `json:"page,omitempty"`
	Fragment      string    `json:"fragment,omitempty"`
	Runs          []textRun `json:"runs,omitempty"`
	source        string
	inlineSources []string
	Anchors       []string `json:"anchors,omitempty"`
	Kind          string   `json:"kind"`
	Text          string   `json:"text,omitempty"`
	Image         string   `json:"image,omitempty"`
}

// XML formatting whitespace may be trimmed at block boundaries. Typesetting spaces carry content.
const xmlWhitespace = " \t\r\n"

func xhtmlDecoder(raw []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Entity = xml.HTMLEntity
	return dec
}

func epubBlocks(file *zip.File, svg bool, track bool, pages map[string]int) ([]chapterBlock, error) {
	raw, err := epubXML(file)
	if err != nil {
		return nil, err
	}
	dec := xhtmlDecoder(raw)
	var blocks []chapterBlock
	var trail elementTrail
	var source string
	var inlineSources []string
	var content strings.Builder
	var anchors []string
	kind := "p"
	var runs []textRun
	var bold, italic int
	var fragment string
	var linkPage, link, nextLink int
	finishRun := func() {
		if content.Len() == 0 {
			return
		}
		runs = append(runs, textRun{Link: link, Page: linkPage, Fragment: fragment, Text: content.String(), Bold: bold > 0, Italic: italic > 0})
		content.Reset()
	}
	flush := func() {
		finishRun()
		for len(runs) > 0 {
			runs[0].Text = strings.TrimLeft(runs[0].Text, xmlWhitespace)
			if runs[0].Break || runs[0].Text != "" {
				break
			}
			runs = runs[1:]
		}
		for len(runs) > 0 {
			last := len(runs) - 1
			runs[last].Text = strings.TrimRight(runs[last].Text, xmlWhitespace)
			if runs[last].Break || runs[last].Text != "" {
				break
			}
			runs = runs[:last]
		}
		if len(runs) > 0 {
			block := chapterBlock{source: source, inlineSources: inlineSources, Kind: kind, Anchors: anchors}
			if len(runs) == 1 && runs[0].Page == 0 && runs[0].Fragment == "" && !runs[0].Break && !runs[0].Bold && !runs[0].Italic {
				block.Text = runs[0].Text
			} else {
				block.Runs = runs
			}
			blocks = append(blocks, block)
			anchors = nil
		}
		runs = nil
		source = ""
		inlineSources = nil
	}
	body := svg
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "body" {
				body = true
			}
			if !body {
				continue
			}
			switch t.Name.Local {
			case "a":
				finishRun()
				nextLink++
				link = nextLink
				fragment, linkPage = "", 0
				for _, attr := range t.Attr {
					if attr.Name.Local != "href" {
						continue
					}
					u, err := url.Parse(attr.Value)
					if err != nil {
						continue
					}
					dest, pathErr := epubPath(file.Name, attr.Value)
					if strings.HasPrefix(attr.Value, "#") || (pathErr == nil && dest == file.Name) {
						fragment = u.Fragment
					} else if pathErr == nil && pages[dest] > 0 {
						linkPage, fragment = pages[dest], u.Fragment
					}
				}
			case "strong", "b":
				finishRun()
				bold++
			case "em", "i":
				finishRun()
				italic++
			case "br":
				finishRun()
				runs = append(runs, textRun{Link: link, Page: linkPage, Fragment: fragment, Break: true})
				if track && source == "" {
					source = trail.path()
				}
			case "script", "style", "iframe", "object":
				if err := dec.Skip(); err != nil {
					return nil, err
				}
				continue
			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "li", "dt", "dd", "blockquote", "img", "image":
				flush()
			}
			if track {
				if err := trail.push(t.Name.Local); err != nil {
					return nil, err
				}
			}
			for _, attr := range t.Attr {
				if attr.Name.Local == "id" || (t.Name.Local == "a" && attr.Name.Local == "name") {
					anchors = append(anchors, attr.Value)
				}
			}
			switch t.Name.Local {

			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "li", "dt", "dd", "blockquote":
				kind = t.Name.Local
			case "img", "image":
				block := chapterBlock{source: trail.path(), Kind: "image", Anchors: anchors, Page: linkPage, Fragment: fragment}
				anchors = nil
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "src", "href":
						block.Image, err = epubPath(file.Name, a.Value)
					case "alt":
						block.Text = a.Value
					}
				}
				if err == nil && ImageType(block.Image) != "" {
					blocks = append(blocks, block)
				} else if block.Text != "" {
					blocks = append(blocks, chapterBlock{source: block.source, Anchors: block.Anchors, Kind: "p", Text: block.Text})
				}
			}
		case xml.EndElement:
			if !body {
				continue
			}
			switch t.Name.Local {
			case "a":
				finishRun()
				fragment, linkPage, link = "", 0, 0
			case "strong", "b":
				finishRun()
				bold--
			case "em", "i":
				finishRun()
				italic--
			}
			if body && track && len(trail) > 0 {
				trail = trail[:len(trail)-1]
			}
			switch t.Name.Local {
			case "body":
				flush()
				body = false
			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "li", "dt", "dd", "blockquote":
				flush()
				kind = "p"
			}
		case xml.CharData:
			if body {
				if track && len(bytes.Trim(t, xmlWhitespace)) > 0 {
					path := trail.path()
					if source == "" {
						source = path
					} else if path != source && (len(inlineSources) == 0 || inlineSources[len(inlineSources)-1] != path) {
						inlineSources = append(inlineSources, path)
					}
				}
				content.Write(t)
			}
		}
	}
	flush()
	return blocks, nil
}

// Encode only the requested chapter, with raster illustrations from this archive.
func chapterPage(blocks []chapterBlock, index map[string]*zip.File) (io.ReadCloser, error) {
	result := append([]chapterBlock{}, blocks...)
	remaining := int64(16 << 20)
	missing := 0
	for i, block := range result {
		if block.Image == "" {
			continue
		}
		file := index[block.Image]
		if file == nil {
			result[i].Kind = "missing-image"
			result[i].Image = ""
			missing++
			continue
		}
		if file.UncompressedSize64 > uint64(remaining) {
			return nil, errors.New("EPUB 章节插图过大")
		}
		stream, err := file.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(stream, remaining+1))
		stream.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return nil, errors.New("EPUB 章节插图过大")
		}
		result[i].Image = "data:" + ImageType(block.Image) + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	if missing > 0 && missing == len(result) {
		return nil, errors.New("EPUB 章节插图缺失")
	}
	raw, err := json.Marshal(result)
	return io.NopCloser(bytes.NewReader(raw)), err
}

func readEPUBPackage(files []*zip.File) (map[string]*zip.File, string, epubPackage, error) {
	var book epubPackage
	index := make(map[string]*zip.File, len(files))
	for _, file := range files {
		index[file.Name] = file
	}
	raw, err := epubXML(index["META-INF/container.xml"])
	if err != nil {
		return nil, "", book, err
	}
	var container struct {
		Roots []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err = xml.Unmarshal(raw, &container); err != nil {
		return nil, "", book, err
	}
	if len(container.Roots) == 0 {
		return nil, "", book, errors.New("EPUB 缺少书目入口")
	}
	document := container.Roots[0].Path
	raw, err = epubXML(index[document])
	if err != nil {
		return nil, "", book, err
	}
	if err = xml.Unmarshal(raw, &book); err != nil {
		return nil, "", book, err
	}
	return index, document, book, nil
}

// A zero page requests full validation and metadata during catalog analysis.
func (o IOObserver) openEPUB(filename string, page int) (*Volume, error) {
	z, file, err := o.openZIP(filename)
	if err != nil {
		return nil, err
	}
	v := &Volume{closer: file}
	if err := v.loadEPUB(z.File, page); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
}

func (v *Volume) loadEPUB(files []*zip.File, page int) error {
	index, document, book, err := readEPUBPackage(files)
	if err != nil {
		return err
	}
	type resolvedItem struct {
		name, media string
		err         error
	}
	manifest := make(map[string]resolvedItem, len(book.Manifest))
	paths := make(map[string]string, len(book.Manifest))
	setCover := func(name string) {
		if index[name] != nil && ImageType(name) != "" {
			v.EPUBCover = &member{name, index[name]}
		}
	}
	for _, item := range book.Manifest {
		name, err := epubPath(document, item.Href)
		manifest[item.ID] = resolvedItem{name, item.Media, err}
		if err == nil {
			paths[item.ID] = name
		}
		for _, property := range strings.Fields(item.Properties) {
			if property == "cover-image" {
				setCover(name)
			}
		}
	}
	if v.EPUBCover == nil {
		for _, meta := range book.Meta {
			if meta.Name == "cover" {
				setCover(manifest[meta.Content].name)
			}
		}
	}
	pages, _ := book.spinePages(paths)
	ordinal := 0
	missingImages := 0
	for _, entry := range book.SpineInfo.Entries {
		if entry.Linear == "no" {
			continue
		}
		ordinal++
		if page > 0 && ordinal != page {
			continue
		}
		item, exists := manifest[entry.Ref]
		if !exists {
			return errors.New("EPUB 资源位置无效")
		}
		if item.err != nil {
			return item.err
		}
		name := item.name
		if item.media == "application/xhtml+xml" || item.media == "image/svg+xml" {
			blocks, err := epubBlocks(index[name], item.media == "image/svg+xml", false, pages)
			if err != nil {
				return err
			}
			if len(blocks) == 1 && blocks[0].Kind == "image" && (page == 0 || (blocks[0].Page == 0 && blocks[0].Fragment == "")) {
				name = blocks[0].Image
			} else {
				v.Pages = append(v.Pages, member{name + ".chapter", openFunc(func() (io.ReadCloser, error) { return chapterPage(blocks, index) })})
				continue
			}
		}
		file := index[name]
		if file == nil && ImageType(name) != "" {
			err := fmt.Errorf("EPUB 第 %d 页缺少图片 %q", ordinal, name)
			if page != 0 {
				return err
			}
			if v.pageWarning == nil {
				v.pageWarning = err
			}
			missingImages++
			v.Pages = append(v.Pages, member{name, openFunc(func() (io.ReadCloser, error) { return nil, err })})
			continue
		}
		if file == nil || ImageType(name) == "" {
			return fmt.Errorf("不支持 EPUB 页面 %q", name)
		}
		v.Pages = append(v.Pages, member{name, file})
	}
	if missingImages > 0 && missingImages == len(v.Pages) {
		return v.pageWarning
	}
	if len(v.Pages) == 0 {
		if page > 0 {
			return ErrPageMissing
		}
		return errors.New("EPUB 没有可读页面")
	}
	v.bookInfo = ComicInfo{Title: book.Title, Writer: strings.Join(book.Authors, ", "), Summary: book.Summary, ReleaseDate: epubReleaseDate(book.Date)}
	return nil
}

func epubReleaseDate(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.DateOnly, time.RFC3339, "2006-01-02T15:04:05"} {
		if date, err := time.Parse(layout, raw); err == nil && date.Year() >= 1 {
			return date.Format(time.DateOnly)
		}
	}
	return ""
}
