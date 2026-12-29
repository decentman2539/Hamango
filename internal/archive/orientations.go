package archive

import (
	"bufio"
	"context"
	"errors"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	obs "hamango/internal/observability"
)

type pageDimensions struct {
	busy  chan struct{}
	pages []PageSize // Indexed by original page; zero means not yet confirmed.
}

// PageSize holds the displayed dimensions after applying page rotation.
// A zero value marks a page whose image header could not be read.
type PageSize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// PageSizes returns displayed dimensions in reading order.
func PageSizes(ctx context.Context, path string, count int) ([]PageSize, error) {
	return pageSizes(ctx, path, count, nil, false, nil)
}

// SamplePageSizes reads only the requested headers (ascending, one-based).
// Never publish a partial result as the full spread/scroll layout.
func SamplePageSizes(ctx context.Context, path string, count int, pages []int, background bool) ([]PageSize, error) {
	return samplePageSizes(ctx, path, count, pages, background, nil)
}

// SamplePageSizes borrows an open volume without reopening its directory.
func (v *Volume) SamplePageSizes(ctx context.Context, path string, count int, pages []int) ([]PageSize, error) {
	return samplePageSizes(ctx, path, count, pages, true, v)
}

func samplePageSizes(ctx context.Context, path string, count int, pages []int, background bool, volume *Volume) ([]PageSize, error) {
	if len(pages) == 0 {
		return nil, nil
	}
	selected := make([]int, len(pages))
	for i, page := range pages {
		if page < 1 || page > count || (i > 0 && page <= pages[i-1]) {
			return nil, errors.New("invalid page sample")
		}
		selected[i] = page - 1
	}
	return pageSizes(ctx, path, count, selected, background, volume)
}

func pageSizes(ctx context.Context, path string, count int, selected []int, background bool, volume *Volume) ([]PageSize, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if IsPDF(path) {
		return pdfPageSizes(ctx, path, count, selected)
	}
	if volume == nil {
		var err error
		if background {
			// Warming covers must not evict an active book's directory.
			volume, err = Open(path)
		} else {
			volume, err = OpenForReading(ctx, path)
		}
		if err != nil {
			return nil, err
		}
		defer volume.Close()
	}
	if len(volume.Pages) != count {
		return nil, errors.New("page count changed")
	}
	return volume.sizes(ctx, path, selected)
}

func (v *Volume) sizes(ctx context.Context, path string, selected []int) ([]PageSize, error) {
	cache := v.dimensions
	if cache != nil {
		select {
		case cache.busy <- struct{}{}:
			defer func() { <-cache.busy }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	n := len(v.Pages)
	if selected != nil {
		n = len(selected)
	}
	page := func(j int) int {
		if selected != nil {
			return selected[j]
		}
		return j
	}
	sizes := make([]PageSize, n)
	missing := selected
	if cache != nil && cache.pages != nil {
		// A non-nil empty slice means all requested pages were found.
		missing = []int{}
		for j := range sizes {
			i := page(j)
			sizes[j] = cache.pages[i]
			if sizes[j].Width == 0 {
				missing = append(missing, i)
			}
		}
		obs.Note(ctx, slog.Int("sizes_reused", n-len(missing)))
		if len(missing) == 0 {
			return sizes, nil
		}
	}
	complete := v.readSizes(ctx, path, selected, missing, sizes)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cache != nil && complete {
		if cache.pages == nil {
			cache.pages = make([]PageSize, len(v.Pages))
		}
		for j, size := range sizes {
			cache.pages[page(j)] = size
		}
	}
	return sizes, nil
}

func (v *Volume) readSizes(ctx context.Context, path string, selected, missing []int, sizes []PageSize) bool {
	// Streams (especially solid RARs) can arrive out of reading order.
	// Keep the result compact even for a small window near the last page.
	slot := func(i int) int {
		if selected != nil {
			j, _ := slices.BinarySearch(selected, i)
			return j
		}
		return i
	}
	complete := true
	buffer := bufio.NewReader(nil)
	var unknown []int
	readAll := v.visitSizePages(ctx, path, missing, func(i int, stream io.Reader) {
		buffer.Reset(stream)
		size, format, orientation, _, err := ImageHeader(buffer)
		if err != nil {
			complete = false
			return
		}
		if format == "jpeg" && size.Width != size.Height {
			if orientation == 0 {
				unknown = append(unknown, i)
			}
			if orientation >= 5 {
				size.Width, size.Height = size.Height, size.Width
			}
		}
		sizes[slot(i)] = PageSize{Width: float64(size.Width), Height: float64(size.Height)}
	})
	// Only unusually long or malformed JPEG headers can need another look.
	// Group them to avoid restarting a solid dictionary for each one.
	if len(unknown) > 0 && ctx.Err() == nil {
		rechecked := v.visitSizePages(ctx, path, unknown, func(i int, stream io.Reader) {
			buffer.Reset(stream)
			orientation := JPEGOrientation(buffer)
			if orientation == 0 {
				complete = false
			}
			if orientation >= 5 {
				j := slot(i)
				sizes[j].Width, sizes[j].Height = sizes[j].Height, sizes[j].Width
			}
		})
		complete = complete && rechecked
	}
	return complete && readAll
}

// A nil selection visits every page. Independent entries need no auxiliary
// index, and can still be opened individually after a solid stream failure.
func (v *Volume) visitSizePages(ctx context.Context, path string, selected []int, visit func(int, io.Reader)) bool {
	count := len(v.Pages)
	if selected != nil {
		count = len(selected)
	}
	var pending map[int]int
	if _, ok := v.Pages[0].memberSource.(rarMember); ok {
		for _, page := range v.Pages {
			if page.memberSource.(rarMember).Solid {
				pending = make(map[int]int, count)
				break
			}
		}
	}
	read := func(i int) bool {
		stream, err := v.Pages[i].Open()
		if err != nil {
			return false
		}
		visit(i, stream)
		stream.Close()
		return true
	}
	complete := true
	for j := 0; j < count; j++ {
		if ctx.Err() != nil {
			return false
		}
		i := j
		if selected != nil {
			i = selected[j]
		}
		if pending != nil {
			pending[v.Pages[i].memberSource.(rarMember).index] = i
		} else if !read(i) {
			complete = false
		}
	}
	if pending != nil {
		readSolidRAR(ctx, path, pending, visit)
		for _, i := range pending {
			if ctx.Err() != nil {
				return false
			}
			if v.Pages[i].memberSource.(rarMember).Solid || !read(i) {
				complete = false
			}
		}
	}
	return complete
}

func pdfPageSizes(ctx context.Context, path string, count int, selected []int) ([]PageSize, error) {
	if selected != nil {
		count = selected[len(selected)-1] + 1
	}
	data, err := poppler(ctx, "pdfinfo", "-box", "-f", "1", "-l", strconv.Itoa(count), path)
	if err != nil {
		return nil, err
	}
	turns := make([]bool, count)
	sizes := make([]PageSize, count)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[0] != "Page" {
			continue
		}
		page, err := strconv.Atoi(fields[1])
		if err != nil || page < 1 || page > count {
			continue
		}
		i := page - 1
		switch fields[2] {
		case "rot:":
			angle, _ := strconv.Atoi(fields[3])
			turns[i] = angle%180 != 0
		case "MediaBox:":
			if len(fields) != 7 {
				continue
			}
			var coordinates [4]float64
			for j := range coordinates {
				coordinates[j], err = strconv.ParseFloat(fields[j+3], 64)
				if err != nil {
					return nil, err
				}
			}
			width, height := coordinates[2]-coordinates[0], coordinates[3]-coordinates[1]
			if turns[i] {
				width, height = height, width
			}
			sizes[i] = PageSize{Width: width, Height: height}
		}
	}
	for _, size := range sizes {
		if size.Width <= 0 || size.Height <= 0 {
			return nil, errors.New("missing PDF page size")
		}
	}
	if selected == nil {
		return sizes, nil
	}
	sample := make([]PageSize, len(selected))
	for j, i := range selected {
		sample[j] = sizes[i]
	}
	return sample, nil
}
