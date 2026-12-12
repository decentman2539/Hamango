package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func IsPDF(path string) bool { return strings.EqualFold(filepath.Ext(path), ".pdf") }

var bookMediaTypes = map[string]string{
	".cbz":  "application/vnd.comicbook+zip",
	".zip":  "application/zip",
	".cbr":  "application/vnd.comicbook-rar",
	".rar":  "application/vnd.rar",
	".pdf":  "application/pdf",
	".epub": "application/epub+zip",
}

func BookMediaType(path string) string {
	return bookMediaTypes[strings.ToLower(filepath.Ext(path))]
}

func Supported(path string) bool { return BookMediaType(path) != "" }

type Analysis struct {
	Pages         int
	Metadata      ComicInfo
	MetadataError error
}

func Analyze(path string) (Analysis, error) {
	if IsPDF(path) {
		return analyzePDF(path)
	}
	volume, err := Open(path)
	if err != nil {
		return Analysis{}, err
	}
	defer volume.Close()
	info, warning := volume.Metadata()
	return Analysis{len(volume.Pages), info, errors.Join(warning, volume.pageWarning)}, nil
}

var pdfWorkers = make(chan struct{}, 2)

func poppler(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case pdfWorkers <- struct{}{}:
		defer func() { <-pdfWorkers }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(output, limit+1))
	if err != nil || len(data) > limit {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("PDF 页面或资料过大")
	}
	if waitErr != nil {
		return nil, fmt.Errorf("%s: %w", name, waitErr)
	}
	return data, nil
}

func analyzePDF(path string) (Analysis, error) {
	data, err := poppler(context.Background(), "pdfinfo", "-enc", "UTF-8", path)
	if err != nil {
		// pdfinfo reports the same exit status for unreadable and invalid files.
		file, openErr := os.Open(path)
		if openErr != nil {
			return Analysis{}, openErr
		}
		file.Close()
		return Analysis{}, err
	}
	var result Analysis
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch key {
		case "Pages":
			result.Pages, _ = strconv.Atoi(value)
		case "Title":
			result.Metadata.Title = value
		case "Author":
			result.Metadata.Writer = value
		}
	}
	if result.Pages < 1 {
		return Analysis{}, errors.New("PDF 没有可读页面")
	}
	return result, nil
}

func RenderPDF(ctx context.Context, path string, page, maxDimension int) ([]byte, error) {
	if page < 1 || maxDimension < 1 || maxDimension > 2048 {
		return nil, errors.New("无效 PDF 页面参数")
	}
	n := strconv.Itoa(page)
	return poppler(ctx, "pdftoppm", "-f", n, "-l", n, "-singlefile", "-scale-to", strconv.Itoa(maxDimension), "-jpeg", path)
}

type pageStream struct {
	io.ReadCloser
	volume *Volume
}

func (p pageStream) Close() error { return errors.Join(p.ReadCloser.Close(), p.volume.Close()) }

var ErrPageMissing = errors.New("页面不存在")

func OpenPage(ctx context.Context, path string, page int) (io.ReadCloser, string, error) {
	if IsPDF(path) {
		data, err := RenderPDF(ctx, path, page, 2048)
		if err != nil {
			return nil, "", err
		}
		return io.NopCloser(bytes.NewReader(data)), "image/jpeg", nil
	}
	if page < 1 {
		return nil, "", ErrPageMissing
	}
	var volume *Volume
	var err error
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		volume, err = openEPUB(path, page)
		page = 1 // openEPUB returned just the selected spine entry.
	} else {
		volume, err = OpenForReading(ctx, path)
	}
	if err != nil {
		return nil, "", err
	}
	if page > len(volume.Pages) {
		volume.Close()
		return nil, "", ErrPageMissing
	}
	file := volume.Pages[page-1]
	stream, err := file.Open()
	if err != nil {
		volume.Close()
		return nil, "", err
	}
	kind := ImageType(file.Name)
	if strings.HasSuffix(file.Name, ".chapter") {
		kind = "application/json"
	}
	return pageStream{stream, volume}, kind, nil
}
