// Package archive identifies and orders readable pages inside CBZ files.
package archive

import (
	"archive/zip"
	"errors"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type memberSource interface {
	Open() (io.ReadCloser, error)
}

type openFunc func() (io.ReadCloser, error)

func (f openFunc) Open() (io.ReadCloser, error) { return f() }

type member struct {
	Name string
	memberSource
}

// ImageBytes returns the encoded page size without inflating the ZIP entry.
// A zero size also indicates that the archive has no cheap size metadata.
func (m member) ImageBytes() uint64 {
	if f, ok := m.memberSource.(*zip.File); ok {
		return f.UncompressedSize64
	}
	return 0
}

// EmptyZIP distinguishes an actual empty member from an unknown length.
func (m member) EmptyZIP() bool {
	f, ok := m.memberSource.(*zip.File)
	return ok && f.UncompressedSize64 == 0
}

// ErrIncompleteImage is reported only for independently confirmed missing data.
var ErrIncompleteImage = errors.New("incomplete image")

type Volume struct {
	dimensions  *pageDimensions
	bookInfo    ComicInfo
	pageWarning error
	EPUBCover   *member
	closer      io.Closer
	metadata    *member
	Pages       []member
}

func (v *Volume) Close() error {
	if v.closer != nil {
		return v.closer.Close()
	}
	return nil
}

// FilesystemMetadata identifies macOS and Synology sidecars in slash-separated paths.
func FilesystemMetadata(name string) bool {
	if strings.HasPrefix(path.Base(name), "._") {
		return true
	}
	for name != "" {
		var component string
		component, name, _ = strings.Cut(name, "/")
		if component == "__MACOSX" || component == "@eaDir" {
			return true
		}
	}
	return false
}

func (v *Volume) visitMember(name string, source memberSource, page func(member)) {
	name = strings.ReplaceAll(name, `\`, "/")
	if FilesystemMetadata(name) {
		return
	}
	if ImageType(name) != "" {
		page(member{name, source})
		return
	}
	if v.metadata == nil && strings.EqualFold(path.Base(name), "ComicInfo.xml") {
		v.metadata = &member{name, source}
	}
}

func (v *Volume) appendPage(page member) {
	v.Pages = append(v.Pages, page)
}

// AnalysisVersion changes when a cached page count, order or archive metadata can change.
func AnalysisVersion(name string) int {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".rar", ".cbr":
		return 17
	case ".cbz", ".zip":
		return 16
	case ".epub":
		return 12
	default:
		return 10
	}
}

func ImageType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".avif":
		return "image/avif"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg", ".jfif":
		return "image/jpeg"
	default:
		return ""
	}
}

// Existing archives have saved page references (including ads and manual
// covers). Only newly supported, mislabeled downloads have no old page order.
type pageOrder bool

const (
	standardOrder   pageOrder = false
	renamedRAROrder pageOrder = true
)

func (order pageOrder) isPageNumber(name string) bool {
	stem := strings.TrimSuffix(name, path.Ext(name))
	digits, rest := splitDigits(stem)
	if order == renamedRAROrder && digits == "" && len(rest) < len(stem) && strings.TrimLeft(rest, " _-") == "cover" {
		return true
	}
	return stem != "" && rest == ""
}

// Compare digit runs by magnitude without converting them to machine integers.
func naturalCompare(a, b string) int {
	originalA, originalB := a, b
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			var left, right string
			left, a = splitDigits(a)
			right, b = splitDigits(b)
			if len(left) != len(right) {
				return len(left) - len(right)
			}
			if cmp := strings.Compare(left, right); cmp != 0 {
				return cmp
			}
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(originalA, originalB)
}

func splitDigits(name string) (digits, rest string) {
	end := 0
	for end < len(name) && name[end] >= '0' && name[end] <= '9' {
		end++
	}
	return strings.TrimLeft(name[:end], "0"), name[end:]
}

func Open(filename string) (*Volume, error) {
	return IOObserver(nil).OpenVolume(filename)
}

func (o IOObserver) OpenVolume(filename string) (*Volume, error) {
	v := new(Volume)
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".cbr", ".rar":
		return o.openRAR(filename, standardOrder)
	case ".epub":
		return o.openEPUB(filename, 0)
	default:
		z, file, err := o.openZIP(filename)
		if err == errRenamedRAR {
			return o.openRAR(filename, renamedRAROrder)
		}
		if err != nil {
			return nil, err
		}
		v.closer = file
		v.addZIP(z)
		if len(v.Pages) == 0 {
			err := noZIPPages(z, file)
			v.Close()
			return nil, err
		}
	}
	return v.ordered(standardOrder)
}

func (v *Volume) addZIP(z *zip.Reader) {
	v.Pages = make([]member, 0, min(len(z.File), 1024))
	v.visitZIP(z, v.appendPage)
}

func (v *Volume) visitZIP(z *zip.Reader, page func(member)) {
	configureReading(z)
	for _, f := range z.File {
		if f.Mode().IsRegular() {
			v.visitMember(f.Name, f, page)
		}
	}
}

var errNoPages = errors.New("archive contains no readable pages")

func (v *Volume) ordered(rule pageOrder) (*Volume, error) {
	if len(v.Pages) == 0 {
		v.Close()
		return nil, errNoPages
	}
	if !rule.pagesOrdered(v.Pages) {
		keys := make([]pageSortKey, len(v.Pages))
		order := make([]int, len(v.Pages))
		for i, page := range v.Pages {
			keys[i] = rule.pageKey(page.Name)
			order[i] = i
		}
		slices.SortFunc(order, func(i, j int) int {
			if result := comparePageKeys(keys[i], keys[j]); result != 0 {
				return result
			}
			return i - j // Preserve archive order for equivalent names.
		})
		// Apply each permutation cycle in place, marking finished slots as fixed.
		for start := range order {
			if order[start] == start {
				continue
			}
			first := v.Pages[start]
			i := start
			for order[i] != start {
				next := order[i]
				v.Pages[i] = v.Pages[next]
				order[i] = i
				i = next
			}
			v.Pages[i] = first
			order[i] = i
		}
	}
	return v, nil
}

type pageSortKey struct {
	dir, base string
	numbered  bool
}

func (order pageOrder) pageKey(name string) pageSortKey {
	dir, base := path.Split(strings.ToLower(path.Clean(name)))
	return pageSortKey{dir, base, order.isPageNumber(base)}
}

func (order pageOrder) pagesOrdered(pages []member) bool {
	var previous pageSortKey
	for i, page := range pages {
		current := order.pageKey(page.Name)
		if i > 0 && comparePageKeys(previous, current) > 0 {
			return false
		}
		previous = current
	}
	return true
}

func comparePageKeys(left, right pageSortKey) int {
	if left.dir != right.dir {
		return naturalCompare(left.dir, right.dir)
	}
	if left.numbered != right.numbered {
		if left.numbered {
			return -1
		}
		return 1
	}
	return naturalCompare(left.base, right.base)
}
