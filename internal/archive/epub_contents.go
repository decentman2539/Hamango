package archive

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"
)

type ContentsEntry struct {
	Title    string `json:"title"`
	Page     int    `json:"page"`
	Fragment string `json:"fragment,omitempty"`
}

func EPUBContents(filename string) ([]ContentsEntry, error) {
	z, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	index, document, book, err := readEPUBPackage(z.File)
	if err != nil {
		return nil, err
	}

	var nav, ncx string
	for _, item := range book.Manifest {
		name, err := epubPath(document, item.Href)
		if err != nil {
			continue
		}
		if item.Media == "application/x-dtbncx+xml" && (ncx == "" || book.SpineInfo.TOC == item.ID) {
			ncx = name
		}
		for _, property := range strings.Fields(item.Properties) {
			if property == "nav" {
				nav = name
			}
		}
	}
	pages, count := book.spinePages(document)
	for _, source := range []struct {
		path  string
		links func([]byte, string, map[string]int) ([]ContentsEntry, error)
	}{{nav, navigationLinks}, {ncx, ncxLinks}} {
		if source.path == "" {
			continue
		}
		raw, err := epubXML(index[source.path])
		if err != nil {
			return nil, err
		}
		entries, err := source.links(raw, source.path, pages)
		if err != nil || len(entries) > 0 {
			return entries, err
		}
	}
	var fallback []ContentsEntry
	for page := 1; page <= count; page++ {
		fallback = append(fallback, ContentsEntry{Title: fmt.Sprintf("第 %d 章", page), Page: page})
	}
	return fallback, nil
}

func contentsTarget(document, href string, pages map[string]int) ContentsEntry {
	name, err := epubPath(document, href)
	if err != nil {
		return ContentsEntry{}
	}
	target, _ := url.Parse(href)
	return ContentsEntry{Page: pages[name], Fragment: target.Fragment}
}

func navigationLinks(raw []byte, document string, pages map[string]int) ([]ContentsEntry, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var entries []ContentsEntry
	var title strings.Builder
	var target ContentsEntry
	inContents := false
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		switch node := token.(type) {
		case xml.StartElement:
			if node.Name.Local == "nav" {
				for _, attr := range node.Attr {
					if attr.Name.Local == "type" {
						for _, value := range strings.Fields(attr.Value) {
							if value == "toc" {
								inContents = true
							}
						}
					}
				}
			}
			if inContents && node.Name.Local == "a" {
				title.Reset()
				for _, attr := range node.Attr {
					if attr.Name.Local == "href" {
						target = contentsTarget(document, attr.Value, pages)
					}
				}
			}
		case xml.CharData:
			if target.Page > 0 {
				title.Write(node)
			}
		case xml.EndElement:
			if node.Name.Local == "a" && target.Page > 0 {
				label := strings.Join(strings.Fields(title.String()), " ")
				if label != "" {
					target.Title = label
					entries = append(entries, target)
				}
				target = ContentsEntry{}
			}
			if node.Name.Local == "nav" {
				inContents = false
			}
		}
	}
}

type ncxPoint struct {
	Label   string `xml:"navLabel>text"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Children []ncxPoint `xml:"navPoint"`
}

func ncxLinks(raw []byte, document string, pages map[string]int) ([]ContentsEntry, error) {
	var navigation struct {
		Points []ncxPoint `xml:"navMap>navPoint"`
	}
	if err := xml.Unmarshal(raw, &navigation); err != nil {
		return nil, err
	}
	var entries []ContentsEntry
	var visit func([]ncxPoint)
	visit = func(points []ncxPoint) {
		for _, point := range points {
			target := contentsTarget(document, point.Content.Src, pages)
			title := strings.TrimSpace(point.Label)
			if target.Page > 0 && title != "" {
				target.Title = title
				entries = append(entries, target)
			}
			visit(point.Children)
		}
	}
	visit(navigation.Points)
	return entries, nil
}
