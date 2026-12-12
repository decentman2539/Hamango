package archive

import (
	"bufio"
	"context"
	"errors"
	_ "golang.org/x/image/webp"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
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
	if IsPDF(path) {
		return pdfPageSizes(ctx, path, count)
	}
	volume, err := OpenForReading(ctx, path)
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
			return slices.Clone(cache.pages), nil
		}
	}
	complete := true
	sizes := make([]PageSize, count)
	buffer := bufio.NewReader(nil)
	for i, page := range volume.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		stream, err := page.Open()
		if err != nil {
			complete = false
			continue
		}
		buffer.Reset(stream)
		size, format, orientation, _, err := ImageHeader(buffer)
		stream.Close()
		if err != nil {
			complete = false
			continue
		}
		if format == "jpeg" && size.Width != size.Height {
			if orientation == 0 {
				stream, err = page.Open()
				if err == nil {
					orientation = JPEGOrientation(stream)
					stream.Close()
				}
				if orientation == 0 {
					complete = false
				}
			}
			if orientation >= 5 {
				size.Width, size.Height = size.Height, size.Width
			}
		}
		sizes[i] = PageSize{Width: float64(size.Width), Height: float64(size.Height)}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cache != nil && complete {
		cache.pages = slices.Clone(sizes)
	}
	return sizes, nil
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
