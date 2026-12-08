package archive

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
)

type epubItem struct {
	ID    string `xml:"id,attr"`
	Href  string `xml:"href,attr"`
	Media string `xml:"media-type,attr"`
}
type epubPackage struct {
	Title    string     `xml:"metadata>title"`
	Authors  []string   `xml:"metadata>creator"`
	Summary  string     `xml:"metadata>description"`
	Manifest []epubItem `xml:"manifest>item"`
	Spine    []struct {
		Ref    string `xml:"idref,attr"`
		Linear string `xml:"linear,attr"`
	} `xml:"spine>itemref"`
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
	return io.ReadAll(io.LimitReader(stream, maxSize+1))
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

func epubImageRef(file *zip.File) (string, error) {
	raw, err := epubXML(file)
	if err != nil {
		return "", err
	}
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	var ref string
	body := false
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "body" {
				body = true
			}
			if t.Name.Local == "img" || t.Name.Local == "image" {
				for _, a := range t.Attr {
					if a.Name.Local == "src" || a.Name.Local == "href" {
						if ref != "" {
							return "", errors.New("暂不支持多图排版的 EPUB 页面")
						}
						ref = a.Value
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "body" {
				body = false
			}
		case xml.CharData:
			if body && strings.TrimSpace(string(t)) != "" {
				return "", errors.New("暂不支持含正文的 EPUB 页面")
			}
		}
	}
	return epubPath(file.Name, ref)
}

func (v *Volume) loadEPUB(files []*zip.File) error {
	index := make(map[string]*zip.File, len(files))
	for _, file := range files {
		index[file.Name] = file
	}
	raw, err := epubXML(index["META-INF/container.xml"])
	if err != nil {
		return err
	}
	var container struct {
		Roots []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err = xml.Unmarshal(raw, &container); err != nil {
		return err
	}
	if len(container.Roots) == 0 {
		return errors.New("EPUB 缺少书目入口")
	}
	document := container.Roots[0].Path
	raw, err = epubXML(index[document])
	if err != nil {
		return err
	}
	var book epubPackage
	if err = xml.Unmarshal(raw, &book); err != nil {
		return err
	}
	manifest := make(map[string]epubItem, len(book.Manifest))
	for _, item := range book.Manifest {
		manifest[item.ID] = item
	}
	for _, entry := range book.Spine {
		if entry.Linear == "no" {
			continue
		}
		item := manifest[entry.Ref]
		name, err := epubPath(document, item.Href)
		if err != nil {
			return err
		}
		if item.Media == "application/xhtml+xml" || item.Media == "image/svg+xml" {
			name, err = epubImageRef(index[name])
			if err != nil {
				return err
			}
		}
		file := index[name]
		if file == nil || ImageType(name) == "" {
			return fmt.Errorf("不支持 EPUB 页面 %q", name)
		}
		v.Pages = append(v.Pages, member{name, file.Open})
	}
	if len(v.Pages) == 0 {
		return errors.New("EPUB 没有图像页")
	}
	v.bookInfo = ComicInfo{Title: book.Title, Writer: strings.Join(book.Authors, ", "), Summary: book.Summary}
	return nil
}
