package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	obs "hamango/internal/observability"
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
	deferred      *member
}

// MetadataDeferred distinguishes a costly solid RAR entry from a missing one.
func (a Analysis) MetadataDeferred() bool { return a.deferred != nil }

// CompleteMetadata resolves a deferred entry on an explicit analysis request.
// The entry holds only the path and its stream position, not an open file.
func (a *Analysis) CompleteMetadata() {
	if a.deferred != nil {
		v := Volume{metadata: a.deferred}
		a.Metadata, a.MetadataError = v.Metadata()
		a.deferred = nil
	}
}

func IsComicZIP(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip", ".cbz":
		return true
	}
	return false
}

func Analyze(path string) (Analysis, error) {
	return IOObserver(nil).Analyze(path)
}

func (o IOObserver) Analyze(path string) (Analysis, error) {
	return o.AnalyzeContext(context.Background(), path)
}

func (o IOObserver) AnalyzeContext(ctx context.Context, path string) (Analysis, error) {
	if IsPDF(path) {
		return analyzePDF(ctx, path)
	}
	if IsComicZIP(path) {
		z, file, err := o.openZIP(path)
		if file != nil {
			defer file.Close()
		}
		return o.analyzeZIP(path, z, file, err)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".rar", ".cbr":
		a, _, err := o.analyzeRAR(ctx, path)
		a.CompleteMetadata()
		return a, err
	}
	volume, err := o.OpenVolume(path)
	if err != nil {
		return Analysis{}, err
	}
	defer volume.Close()
	return volume.analysis(len(volume.Pages)), nil
}

func zipFingerprint(z *zip.Reader, f io.ReaderAt, size int64) (string, string, error) {
	h := sha256.New()
	var buf [32]byte
	writeString := func(s string) {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(s)))
		h.Write(buf[:8])
		h.Write([]byte(s))
	}
	binary.LittleEndian.PutUint64(buf[:], uint64(size))
	binary.LittleEndian.PutUint64(buf[8:], uint64(len(z.File)))
	h.Write(buf[:16])
	writeString(z.Comment)
	for _, m := range z.File {
		writeString(m.Name)
		binary.LittleEndian.PutUint64(buf[:], m.CompressedSize64)
		binary.LittleEndian.PutUint64(buf[8:], m.UncompressedSize64)
		binary.LittleEndian.PutUint32(buf[16:], m.CRC32)
		binary.LittleEndian.PutUint16(buf[20:], m.Method)
		h.Write(buf[:22])
	}
	doc, err := documentID(f, h)
	if err != nil {
		return "", "", err
	}
	return "zip1:" + hex.EncodeToString(h.Sum(nil)), doc, nil
}

// AnalyzeZIPIdentity counts pages and fingerprints the existing directory plus
// KOReader windows in one open. A prefixed key is not a full-file checksum.
// Renamed RARs use the lightweight RAR fingerprint instead of a full read.
func (o IOObserver) AnalyzeZIPIdentity(ctx context.Context, path string, size int64) (Analysis, string, string, error) {
	z, f, err := o.openZIP(path)
	if f != nil {
		defer f.Close()
	}
	if err == errRenamedRAR {
		return o.analyzeRARIdentity(ctx, path, size)
	}
	a, err := o.analyzeZIP(path, z, f, err)
	if err != nil || z == nil {
		return a, "", "", err
	}
	if err := ctx.Err(); err != nil {
		return a, "", "", err
	}
	digest, doc, err := zipFingerprint(z, f, size)
	return a, digest, doc, err
}

// AnalyzeFastIdentity analyzes any supported format and computes a lightweight
// structural + KOReader-sampled identity. PDF parsing may still read the whole file.
func (o IOObserver) AnalyzeFastIdentity(ctx context.Context, path string, size int64) (Analysis, string, string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip", ".cbz":
		return o.AnalyzeZIPIdentity(ctx, path, size)
	case ".rar", ".cbr":
		return o.analyzeRARIdentity(ctx, path, size)
	case ".epub":
		return o.analyzeEPUBIdentity(ctx, path, size)
	case ".pdf":
		return o.analyzePDFIdentity(ctx, path, size)
	default:
		a, err := o.AnalyzeContext(ctx, path)
		return a, "", "", err
	}
}

func (o IOObserver) analyzeEPUBIdentity(ctx context.Context, path string, size int64) (Analysis, string, string, error) {
	z, f, err := o.openZIP(path)
	if err != nil {
		return Analysis{}, "", "", err
	}
	defer f.Close()
	var v Volume
	if err := v.loadEPUB(z.File, 0); err != nil {
		return Analysis{}, "", "", err
	}
	a := v.analysis(len(v.Pages))
	if err := ctx.Err(); err != nil {
		return a, "", "", err
	}
	digest, doc, err := zipFingerprint(z, f, size)
	return a, digest, doc, err
}

func (o IOObserver) analyzePDFIdentity(ctx context.Context, path string, size int64) (Analysis, string, string, error) {
	a, err := analyzePDF(ctx, path)
	if err != nil {
		return a, "", "", err
	}
	if err := ctx.Err(); err != nil {
		return a, "", "", err
	}
	f, err := o.OpenFile(path)
	if err != nil {
		return a, "", "", err
	}
	defer f.Close()
	h := sha256.New()
	var buf [16]byte
	writeString := func(s string) {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(s)))
		h.Write(buf[:8])
		h.Write([]byte(s))
	}
	binary.LittleEndian.PutUint64(buf[:], uint64(size))
	binary.LittleEndian.PutUint64(buf[8:], uint64(a.Pages))
	h.Write(buf[:16])
	writeString(a.Metadata.Title)
	writeString(a.Metadata.Writer)
	var head [4096]byte
	n, err := f.ReadAt(head[:], 0)
	if err != nil && err != io.EOF {
		return a, "", "", err
	}
	h.Write(head[:n])
	const tailSize = 8192
	var tail [tailSize]byte
	tailOffset := max(int64(0), size-tailSize)
	n, err = f.ReadAt(tail[:], tailOffset)
	if err != nil && err != io.EOF {
		return a, "", "", err
	}
	h.Write(tail[:n])
	doc, err := documentID(f, h)
	if err != nil {
		return a, "", "", err
	}
	return a, "pdf1:" + hex.EncodeToString(h.Sum(nil)), doc, nil
}

// AnalyzeZIPBytes uses an entire CBZ/ZIP already read for hashing. Only a
// verified RAR with the wrong extension needs to reopen the original path.
func AnalyzeZIPBytes(path string, data []byte) (Analysis, error) {
	return IOObserver(nil).AnalyzeZIPBytes(path, data)
}

func (o IOObserver) AnalyzeZIPBytes(path string, data []byte) (Analysis, error) {
	r := bytes.NewReader(data)
	z, err := zipDirectory(r, int64(len(data)))
	return o.analyzeZIP(path, z, r, err)
}

func (o IOObserver) analyzeZIP(path string, z *zip.Reader, r io.ReaderAt, err error) (Analysis, error) {
	if err == errRenamedRAR {
		v, err := o.openRAR(path, renamedRAROrder)
		if err != nil {
			return Analysis{}, err
		}
		defer v.Close()
		return v.analysis(len(v.Pages)), nil
	}
	if err != nil {
		return Analysis{}, err
	}
	// Catalog analysis needs the count and ComicInfo, not a sorted page index.
	var volume Volume
	var count int
	volume.visitZIP(z, func(member) { count++ })
	if count == 0 {
		return Analysis{}, noZIPPages(z, r)
	}
	return volume.analysis(count), nil
}

func (v *Volume) analysis(pages int) Analysis {
	info, warning := v.Metadata()
	return Analysis{Pages: pages, Metadata: info, MetadataError: errors.Join(warning, v.pageWarning)}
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

func analyzePDF(ctx context.Context, path string) (Analysis, error) {
	data, err := poppler(ctx, "pdfinfo", "-enc", "UTF-8", path)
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

func RenderPDF(ctx context.Context, path string, page, maxDimension int) (data []byte, err error) {
	start := time.Now()
	defer func() {
		obs.Measure(ctx, "image.pdf", start, err, slog.Int("page", page), slog.Int("max_dimension", maxDimension), slog.Int("output_bytes", len(data)))
	}()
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
	source, err := LookupPage(ctx, path, page)
	if err != nil {
		return nil, "", err
	}
	stream, err := source.Stream()
	return stream, source.Kind, err
}

// PageSource lets a converter check the size and reserve a decompression
// window before opening the entry. Close after all Open calls, or transfer
// ownership to a single Stream.
type PageSource struct {
	member
	volume *Volume
	Kind   string
}

func (s PageSource) Close() error { return s.volume.Close() }

func (s PageSource) Stream() (io.ReadCloser, error) {
	r, err := s.Open()
	if err != nil {
		s.Close()
		return nil, err
	}
	return pageStream{r, s.volume}, nil
}

func LookupPage(ctx context.Context, path string, page int) (PageSource, error) {
	if IsPDF(path) {
		open := openFunc(func() (io.ReadCloser, error) {
			data, err := RenderPDF(ctx, path, page, 2048)
			if err != nil {
				return nil, err
			}
			return io.NopCloser(bytes.NewReader(data)), nil
		})
		return PageSource{member{memberSource: open}, &Volume{}, "image/jpeg"}, nil
	}
	if page < 1 {
		return PageSource{}, ErrPageMissing
	}
	var volume *Volume
	var err error
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		volume, err = IOObserver(nil).openEPUB(path, page)
		page = 1 // openEPUB returned just the selected spine entry.
	} else {
		volume, err = OpenForReading(ctx, path)
	}
	if err != nil {
		return PageSource{}, err
	}
	if page > len(volume.Pages) {
		volume.Close()
		return PageSource{}, ErrPageMissing
	}
	file := volume.Pages[page-1]
	kind := ImageType(file.Name)
	if strings.HasSuffix(file.Name, ".chapter") {
		kind = "application/json"
	}
	return PageSource{file, volume, kind}, nil
}
