package archive

import (
	"archive/zip"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// KOReader numbers same-name siblings from one and omits the first index.
type elementStep struct {
	name     string
	children map[string]int
}
type elementTrail []elementStep

func (t *elementTrail) push(name string) error {
	if len(*t) > 128 {
		return errors.New("EPUB 元素嵌套过深")
	}
	if n := len(*t); n > 0 {
		parent := &(*t)[n-1]
		if parent.children == nil {
			parent.children = map[string]int{}
		}
		parent.children[name]++
		if count := parent.children[name]; count > 1 {
			name = fmt.Sprintf("%s[%d]", name, count)
		}
	}
	*t = append(*t, elementStep{name: name})
	return nil
}
func (t elementTrail) path() string {
	var b strings.Builder
	for _, s := range t {
		b.WriteByte('/')
		b.WriteString(s.name)
	}
	return b.String()
}

var fragmentPath = regexp.MustCompile(`^/body/DocFragment(?:\[([1-9][0-9]*)\])?((?:/[a-zA-Z][a-zA-Z0-9_-]*(?:\[[1-9][0-9]*\])?)*)(?:/text\(\)(?:\[[1-9][0-9]*\])?)?(?:\.[0-9]+)?$`)
var fragmentAnchor = regexp.MustCompile(`^#_doc_fragment_([0-9]+)_(.*)$`)
var errEPUBPosition = errors.New("EPUB 阅读位置无效")

// Read only the selected spine document. Fragment numbers include non-linear
// entries, while web pages count only linear entries.
func positionChapter(filename string, page, fragment int) (int, int, []chapterBlock, error) {
	z, err := zip.OpenReader(filename)
	if err != nil {
		return 0, 0, nil, err
	}
	defer z.Close()
	index, document, book, err := readEPUBPackage(z.File)
	if err != nil {
		return 0, 0, nil, err
	}
	manifest := map[string]epubItem{}
	for _, item := range book.Manifest {
		manifest[item.ID] = item
	}
	current, ordinal := 0, 0
	for _, entry := range book.SpineInfo.Entries {
		item, ok := manifest[entry.Ref]
		if !ok {
			continue
		}
		ordinal++
		if entry.Linear == "no" {
			continue
		}
		current++
		if current != page && ordinal != fragment {
			continue
		}
		if item.Media != "application/xhtml+xml" && item.Media != "image/svg+xml" {
			return current, ordinal, nil, nil
		}
		name, err := epubPath(document, item.Href)
		if err != nil {
			return 0, 0, nil, err
		}
		blocks, err := epubBlocks(index[name], item.Media == "image/svg+xml", true, nil)
		return current, ordinal, blocks, err
	}
	return 0, 0, nil, errEPUBPosition
}

func DecodeEPUBPosition(filename, position string) (int, int, error) {
	ordinal := 1
	var target, anchor string
	if match := fragmentPath.FindStringSubmatch(position); match != nil {
		if match[1] != "" {
			n, err := strconv.Atoi(match[1])
			if err != nil {
				return 0, 0, errEPUBPosition
			}
			ordinal = n
		}
		target = strings.ReplaceAll(match[2], "[1]", "")
	} else if match := fragmentAnchor.FindStringSubmatch(position); match != nil {
		n, err := strconv.Atoi(match[1])
		if err != nil {
			return 0, 0, errEPUBPosition
		}
		ordinal = n + 1
		anchor = strings.TrimSpace(match[2])
	} else {
		return 0, 0, errEPUBPosition
	}
	page, _, blocks, err := positionChapter(filename, 0, ordinal)
	if err != nil {
		return 0, 0, err
	}
	if target == "" && anchor == "" {
		return page, 0, nil
	}
	for i, b := range blocks {
		if anchor != "" {
			for _, id := range b.Anchors {
				if id == anchor {
					return page, i, nil
				}
			}
			continue
		}
		for _, path := range b.inlineSources {
			if path == target {
				return page, i, nil
			}
		}
		if b.source == target || strings.HasPrefix(b.source, target+"/") || strings.HasPrefix(target, b.source+"/") {
			return page, i, nil
		}
	}
	return 0, 0, errEPUBPosition
}
func EncodeEPUBPosition(filename string, page, block int) (position string, chapterFraction float64, err error) {
	_, ordinal, blocks, err := positionChapter(filename, page, 0)
	if err != nil {
		return "", 0, err
	}
	base := fmt.Sprintf("/body/DocFragment[%d]", ordinal)
	// Match the web reader when a saved block has disappeared after an edit.
	if block == 0 || block >= len(blocks) {
		return base + ".0", 0, nil
	}
	if block < 0 {
		return "", 0, errEPUBPosition
	}
	return base + blocks[block].source + ".0", float64(block) / float64(len(blocks)), nil
}
