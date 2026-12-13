package catalog

import (
	"bufio"
	"database/sql"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode/utf16"
)

var ErrInvalidCBL = errors.New("无效的 ComicRack 书单")

type CBLCandidate struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	LibraryID   string `json:"libraryId"`
	releaseYear string
}

type CBLEntry struct {
	Series     string         `xml:"Series,attr,omitempty" json:"series"`
	Number     string         `xml:"Number,attr,omitempty" json:"number"`
	Year       string         `xml:"Year,attr,omitempty" json:"-"`
	FileName   string         `xml:"FileName" json:"fileName"`
	Candidates []CBLCandidate `xml:"-" json:"candidates"`
}

type CBLPreview struct {
	XMLName xml.Name   `xml:"ReadingList" json:"-"`
	Name    string     `xml:"Name" json:"name"`
	Entries []CBLEntry `xml:"Books>Book" json:"entries"`
}

const (
	maxCBLEntries       = 10_000
	maxCBLCandidateRows = 10_000
)

func cblDecoder(input io.Reader) (*xml.Decoder, error) {
	buffered := bufio.NewReader(input)
	bom, _ := buffered.Peek(2)
	var order binary.ByteOrder
	var encoding string
	switch string(bom) {
	case "\xff\xfe":
		order, encoding = binary.LittleEndian, "utf-16le"
	case "\xfe\xff":
		order, encoding = binary.BigEndian, "utf-16be"
	default:
		return xml.NewDecoder(buffered), nil
	}
	buffered.Discard(2)
	data, err := io.ReadAll(buffered)
	if err != nil || len(data)%2 != 0 {
		return nil, ErrInvalidCBL
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[2*i:])
	}
	decoder := xml.NewDecoder(strings.NewReader(string(utf16.Decode(units))))
	decoder.CharsetReader = func(declared string, decoded io.Reader) (io.Reader, error) {
		if strings.EqualFold(declared, "utf-16") || strings.EqualFold(declared, encoding) {
			return decoded, nil
		}
		return nil, ErrInvalidCBL
	}
	return decoder, nil
}

func (lib *Library) PreviewCBL(input io.Reader, libraries []string) (CBLPreview, error) {
	var preview CBLPreview
	decoder, err := cblDecoder(input)
	if err != nil {
		return CBLPreview{}, err
	}
	if err := decoder.Decode(&preview); err != nil || len(preview.Entries) == 0 {
		return CBLPreview{}, ErrInvalidCBL
	}
	if len(preview.Entries) > maxCBLEntries {
		return CBLPreview{}, errors.New("书单条目超过 10000 条，请将 CBL 拆分后再导入")
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return CBLPreview{}, ErrInvalidCBL
		}
		switch value := token.(type) {
		case xml.Comment:
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return CBLPreview{}, ErrInvalidCBL
			}
		default:
			return CBLPreview{}, ErrInvalidCBL
		}
	}
	type key struct{ series, number string }
	allowed := make(map[string]bool, len(libraries))
	for _, id := range libraries {
		allowed[id] = true
	}
	matches := make(map[key][]CBLCandidate)
	fileMatches := make(map[string][]CBLCandidate)
	for _, entry := range preview.Entries {
		k := key{cblText(entry.Series), cblNumber(entry.Number)}
		if k.series != "" && k.number != "" {
			matches[k] = nil
		} else if strings.TrimSpace(entry.FileName) != "" {
			fileMatches[cblFilename(entry.FileName)] = nil
		}
	}
	for _, book := range lib.List() {
		if !allowed[book.LibraryID] {
			continue
		}
		year, _, _ := strings.Cut(book.ReleaseDate, "-")
		candidate := CBLCandidate{ID: book.ID, Title: book.Title, Source: book.Source, LibraryID: book.LibraryID, releaseYear: year}
		if len(fileMatches) > 0 {
			filename := cblFilename(book.Source)
			if candidates, requested := fileMatches[filename]; requested {
				fileMatches[filename] = append(candidates, candidate)
			}
		}
		series := cblText(book.Series)
		embedded := cblText(book.ArchiveMetadata.SeriesName)
		number := cblNumber(book.Number)
		for index, name := range [2]string{series, embedded} {
			if name == "" || (index == 1 && name == series) {
				continue
			}
			k := key{name, number}
			if candidates, requested := matches[k]; requested {
				matches[k] = append(candidates, candidate)
			}
		}
	}
	remaining := maxCBLCandidateRows
	for i := range preview.Entries {
		entry := &preview.Entries[i]
		entry.Candidates = []CBLCandidate{}
		k := key{cblText(entry.Series), cblNumber(entry.Number)}
		candidates := matches[k]
		if (k.series == "" || k.number == "") && strings.TrimSpace(entry.FileName) != "" {
			candidates = fileMatches[cblFilename(entry.FileName)]
		} else if len(candidates) > 1 && entry.FileName != "" {
			var exact []CBLCandidate
			for _, candidate := range candidates {
				if cblFilename(candidate.Source) == cblFilename(entry.FileName) {
					exact = append(exact, candidate)
				}
			}
			if len(exact) > 0 {
				candidates = exact
			}
		}
		if len(candidates) > 1 && strings.TrimSpace(entry.FileName) != "" {
			filename := strings.ReplaceAll(entry.FileName, `\`, "/")
			if strings.Contains(filename, "/") {
				source := cblSource(filename)
				var exactPath, normalizedPath []CBLCandidate
				for _, candidate := range candidates {
					if candidate.Source == filename {
						exactPath = append(exactPath, candidate)
					}
					if cblSource(candidate.Source) == source {
						normalizedPath = append(normalizedPath, candidate)
					}
				}
				if len(exactPath) > 0 {
					candidates = exactPath
				} else if len(normalizedPath) > 0 {
					candidates = normalizedPath
				}
			}
		}
		if year := strings.TrimSpace(entry.Year); len(candidates) > 1 && year != "" {
			var sameYear []CBLCandidate
			for _, candidate := range candidates {
				if candidate.releaseYear == year {
					sameYear = append(sameYear, candidate)
				}
			}
			if len(sameYear) > 0 {
				candidates = sameYear
			}
		}
		if len(candidates) > remaining {
			return CBLPreview{}, errors.New("书单匹配候选过多，请将 CBL 拆分后再导入")
		}
		remaining -= len(candidates)
		if len(candidates) > 0 {
			entry.Candidates = candidates
		}
	}
	return preview, nil
}

func cblText(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

var cblDecimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)

func cblNumber(value string) string {
	value = cblText(value)
	if !cblDecimal.MatchString(value) {
		return value
	}
	negative := strings.HasPrefix(value, "-")
	whole, fraction, _ := strings.Cut(strings.TrimLeft(value, "+-"), ".")
	whole = strings.TrimLeft(whole, "0")
	fraction = strings.TrimRight(fraction, "0")
	if whole == "" {
		whole = "0"
	}
	if fraction != "" {
		whole += "." + fraction
	}
	if negative && whole != "0" {
		return "-" + whole
	}
	return whole
}

func cblFilename(value string) string { return path.Base(cblSource(value)) }

func cblSource(value string) string {
	value = strings.ReplaceAll(cblText(value), `\`, "/")
	switch strings.ToLower(path.Ext(value)) {
	case ".cbz", ".zip", ".cbr", ".rar", ".pdf", ".epub":
		value = strings.TrimSuffix(value, path.Ext(value))
	}
	return value
}

func (l *ReadLists) ExportCBL(lib *Library, id int64, libraries []string) ([]byte, error) {
	if id < 1 {
		return nil, sql.ErrNoRows
	}
	lists, err := l.matching(id)
	if err != nil {
		return nil, err
	}
	if len(lists) == 0 {
		return nil, sql.ErrNoRows
	}
	allowed := make(map[string]bool, len(libraries))
	for _, library := range libraries {
		allowed[library] = true
	}
	list := lists[0]
	document := CBLPreview{Name: list.Name}
	lib.mu.RLock()
	for _, bookID := range list.Books {
		book, online := lib.lookup(bookID)
		if !online || !allowed[book.LibraryID] {
			continue
		}
		entry := CBLEntry{FileName: book.Source}
		if strings.TrimSpace(book.Number) != "" {
			entry.Series, entry.Number = book.Series, book.Number
			entry.Year, _, _ = strings.Cut(book.ReleaseDate, "-")
		}
		document.Entries = append(document.Entries, entry)
	}
	lib.mu.RUnlock()
	if len(document.Entries) == 0 {
		return nil, sql.ErrNoRows
	}
	body, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}
