package archive

import (
	"bufio"
	"context"
	"errors"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"slices"
	"strconv"
	"strings"
)

type pageDimensions struct {
	busy  chan struct{}
	pages []PageSize
}

// PageSize holds the displayed dimensions after applying page rotation.
// A zero value marks a page whose image header could not be read.
type PageSize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// PageSizes returns displayed dimensions in reading order.
func PageSizes(ctx context.Context, path string, count int) ([]PageSize, error) {
	return pageSizes(ctx, path, count, nil, false)
}

// SamplePageSizes reads only the requested headers (ascending, one-based).
// Never publish a partial result as the full spread/scroll layout.
func SamplePageSizes(ctx context.Context, path string, count int, pages []int, background bool) ([]PageSize, error) {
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
	sizes, err := pageSizes(ctx, path, count, selected, background)
	if err != nil {
		return nil, err
	}
	sample := make([]PageSize, len(selected))
	for i, idx := range selected {
		sample[i] = sizes[idx]
	}
	return sample, nil
}

func pageSizes(ctx context.Context, path string, count int, selected []int, background bool) ([]PageSize, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := count
	if selected != nil {
		n = selected[len(selected)-1] + 1
	}
	if IsPDF(path) {
		return pdfPageSizes(ctx, path, n)
	}
	var volume *Volume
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
	if len(volume.Pages) != count {
		return nil, errors.New("page count changed")
	}
	cache := volume.dimensions
	if cache != nil {
		select {
		case cache.busy <- struct{}{}:
			defer func() { <-cache.busy }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if cache.pages != nil {
			return slices.Clone(cache.pages[:n]), nil
		}
	}
	complete := true
	sizes := make([]PageSize, n)
	buffer := bufio.NewReader(nil)
	var unknown []int
	readAll := volume.visitSizePages(ctx, path, selected, func(i int, stream io.Reader) {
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
		sizes[i] = PageSize{Width: float64(size.Width), Height: float64(size.Height)}
	})
	// Only unusually long or malformed JPEG headers can need another look.
	// Group them to avoid restarting a solid dictionary for each one.
	if len(unknown) > 0 && ctx.Err() == nil {
		rechecked := volume.visitSizePages(ctx, path, unknown, func(i int, stream io.Reader) {
			buffer.Reset(stream)
			orientation := JPEGOrientation(buffer)
			if orientation == 0 {
				complete = false
			}
			if orientation >= 5 {
				sizes[i].Width, sizes[i].Height = sizes[i].Height, sizes[i].Width
			}
		})
		complete = complete && rechecked
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cache != nil && complete && readAll && (selected == nil || len(selected) == count) {
		cache.pages = slices.Clone(sizes)
	}
	return sizes, nil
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

func pdfPageSizes(ctx context.Context, path string, count int) ([]PageSize, error) {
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
	return sizes, nil
}
