package reader

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/disintegration/imaging"
	xdraw "golang.org/x/image/draw"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

func (c *Covers) Select(id string, page, total int) error {
	if page == 1 && total > 0 {
		_, err := c.db.Exec("DELETE FROM cover_choices WHERE book_id=?", id)
		return err
	}
	return c.SelectPage(id, page, total)
}

// SelectPage always pins the physical page, including the first one.
func (c *Covers) SelectPage(id string, page, total int) error {
	if page < 1 || page > total {
		return errors.New("封面页码超出范围")
	}
	_, err := c.db.Exec(`INSERT INTO cover_choices(book_id,page) VALUES(?,?) ON CONFLICT(book_id)
 DO UPDATE SET page=excluded.page,candidate_id=NULL`, id, page)
	return err
}

func coverVersion(path, version string) string {
	if strings.EqualFold(filepath.Ext(path), ".epub") {
		return "epub-cover-4:" + version
	}
	return "cover-12:" + version
}

// Series artwork is independent of any one volume. Cache it by content.
func (c *Covers) ArtworkCard(ctx context.Context, cover []byte) []byte {
	card, _ := c.cardImage(ctx, cover, foreground)
	if len(card) == 0 {
		return cover
	}
	return card
}

func (c *Covers) cardImage(ctx context.Context, cover []byte, priority renderPriority) ([]byte, error) {
	if len(cover) < 8<<10 {
		return []byte{}, nil
	}
	digest := sha256.Sum256(cover)
	key := "card:" + string(digest[:])
	if hit, ok := c.cards.get(key); ok {
		obs.Note(ctx, slog.String("card_cache", "hit"))
		return hit, nil
	}
	obs.Note(ctx, slog.String("card_cache", "miss"))
	started := time.Now()
	data, err := c.budget.run(ctx, key, priority, func() ([]byte, error) {
		if hit, ok := c.cards.get(key); ok {
			return hit, nil
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(cover))
		if err != nil || cfg.Width > 320 || cfg.Height > 480 || cfg.Width <= 224 || cfg.Height <= 336 {
			return []byte{}, nil
		}
		// Keep enough pixels for object-fit: cover, including wide artwork.
		w, h := max(224, 336*cfg.Width/cfg.Height), max(336, 224*cfg.Height/cfg.Width)
		const reserve = 2 << 20
		if err := c.budget.acquireDecode(ctx, priority, reserve); err != nil {
			return nil, err
		}
		defer c.budget.releaseDecode(reserve)
		var profile archive.ColorProfile
		opts := archive.DecodeOptions{Size: uint64(len(cover)), Profile: &profile}
		opts.JPEGOrientation(bytes.NewReader(cover))
		data, err := archive.TranscodeJPEG(bytes.NewReader(cover), cfg, w, h, 82, opts)
		if err == nil && data == nil {
			src, err := jpeg.Decode(bytes.NewReader(cover))
			if err != nil {
				return nil, err
			}
			target := image.NewRGBA(image.Rect(0, 0, w, h))
			xdraw.ApproxBiLinear.Scale(target, target.Bounds(), src, src.Bounds(), draw.Src, nil)
			data, err = archive.EncodeJPEG(target, 82)
			if err != nil {
				return nil, err
			}
		}
		if err != nil {
			obs.Event(ctx, "image.card_fallback", started, err)
		}
		data = profile.JPEG(data)
		if err != nil || len(data) >= len(cover) {
			data = []byte{}
		}
		return data, nil
	})
	obs.Measure(ctx, "image.card", started, err, slog.Int("input_bytes", len(cover)), slog.Int("output_bytes", len(data)))
	if err == nil && priority == foreground {
		c.cards.put(key, data)
	}
	return data, err
}

// Backfill jobs have no HTTP request ID. Identify the actual source page,
// which may differ from the chosen cover after skipping ads or long strips.
type warmPageKey struct{}
type warmPage struct {
	book string
	page int
}

func noteCache(ctx context.Context, hit bool) {
	state := "miss"
	if hit {
		state = "hit"
	}
	obs.Note(ctx, slog.String("cache", state))
}

// For an automatic front cover, firstPreview receives the uncropped page
// from the same decode. A nil destination requests an ordinary thumbnail.
func (b *renderBudget) renderThumbnail(ctx context.Context, path string, page int, priority renderPriority, firstPreview *[]byte) ([]byte, error) {
	return b.thumbnail(ctx, path, page, priority, thumbnailOptions{firstPreview: firstPreview}, nil, previewHooks{})
}

type thumbnailOptions struct {
	pixels       *image.Image // Optional uncropped, resized page for a simultaneous index pass.
	firstPreview *[]byte
	strip        bool
	index        bool
	transcode    bool
}

type previewHooks struct {
	rowThreads    func(parallel bool) int
	hasReadWorker func() bool
	verify        func([]byte, *archive.JPEGCheck) error
}

func (b *renderBudget) thumbnail(ctx context.Context, path string, page int, priority renderPriority, thumb thumbnailOptions, window *IndexWindow, hooks previewHooks) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if archive.IsPDF(path) {
		var ordinary []byte
		if thumb.firstPreview == nil && !thumb.strip {
			data, err := b.renderPDF(ctx, path, page, 320, priority)
			if err != nil || !thumb.index {
				return data, err
			}
			// Keep the exact ordinary PDF raster and avoid a second Poppler
			// pass except on long pages. Width may round up by one pixel.
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Height+2 < 3*cfg.Width {
				return data, err
			}
			ordinary = data
		}
		// Rasterize enough pixels for both panels, then use the same rule as archives.
		size := 640
		if thumb.strip || thumb.index {
			size = stripMaxHeight
		}
		data, err := b.renderPDF(ctx, path, page, size, priority)
		if err != nil {
			return nil, err
		}
		if ordinary != nil {
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Height < 3*cfg.Width {
				return ordinary, err
			}
		}
		return b.withDecode(ctx, priority, uint64(len(data)), 0, func(opts archive.DecodeOptions) ([]byte, error) {
			return b.decodeImage(func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(data)), nil
			}, archive.MaxThumbnailPixels, priority, opts, thumb)
		})
	}
	var volume *archive.Volume
	var err error
	if window != nil {
		err = window.openVolume(ctx)
		volume = window.volume
	} else {
		volume, err = b.openVolume(ctx, path, priority)
	}
	if err != nil {
		return nil, err
	}
	if window == nil {
		defer volume.Close()
	}
	if page < 1 || page > len(volume.Pages) {
		return nil, errors.New("封面页不存在")
	}
	file := volume.Pages[page-1]
	if strings.HasSuffix(file.Name, ".chapter") {
		thumb = thumbnailOptions{}
		if volume.EPUBCover != nil {
			file = *volume.EPUBCover
		} else {
			// Use a book silhouette when the publication supplies only text.
			cover := image.NewRGBA(image.Rect(0, 0, 212, 300))
			draw.Draw(cover, cover.Bounds(), image.NewUniform(color.RGBA{53, 67, 81, 255}), image.Point{}, draw.Src)
			ink := image.NewUniform(color.RGBA{223, 220, 204, 255})
			for _, rect := range []image.Rectangle{image.Rect(49, 91, 101, 169), image.Rect(106, 91, 158, 169)} {
				draw.Draw(cover, rect, ink, image.Point{}, draw.Src)
			}
			var result bytes.Buffer
			err := jpeg.Encode(&result, cover, nil)
			return result.Bytes(), err
		}
	}
	size, memory := file.PreviewBytes()
	if window != nil && file.EmptyZIP() {
		return nil, archive.ErrIncompleteImage
	}
	if priority == backfill {
		id := cacheBook(ctx)
		if window != nil {
			id = window.id
		}
		ctx = context.WithValue(ctx, warmPageKey{}, warmPage{id, page})
	}
	var solid *archive.SolidReader
	source := file.Open
	if window != nil && window.solid != nil {
		solid = window.solid
		memory = archive.RARDictionary
		source = func() (io.ReadCloser, error) { return solid.Open(ctx, page) }
	}
	open := func() (io.ReadCloser, error) {
		return b.openPageStream(ctx, source, priority)
	}
	data, err := b.withArchiveDecode(ctx, priority, size, memory, solid, func(opts archive.DecodeOptions) ([]byte, error) {
		var check *archive.JPEGCheck
		opts.RowThreads = hooks.rowThreads
		opts.HasReadWorker = hooks.hasReadWorker
		if hooks.verify != nil {
			opts.Deferred = &check
		}
		data, err := b.decodeImage(open, archive.MaxScaledPagePixels, priority, opts, thumb)
		if check == nil {
			return data, err
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			check.Close()
			return nil, err
		}
		// Keep the original reservation until validation finishes or
		// ownership has transferred to the bounded background queue.
		if err := hooks.verify(data, check); err != nil {
			return nil, err
		}
		return data, nil
	})
	if err == nil || window == nil || ctx.Err() != nil || file.ImageBytes() == 0 || size > archive.MaxEncodedImageBytes ||
		errors.Is(err, archive.ErrFullFrameLimit) || errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) {
		return data, err
	}
	// A codec can stop before ZIP verifies the checksum. A truncated
	// DEFLATE stream can also fail before reaching the CRC. Independently
	// verify only the failed bounded ZIP entry while its volume is open.
	src, openErr := open()
	if openErr != nil {
		return nil, err
	}
	defer src.Close()
	input := bufio.NewReader(io.LimitReader(pageInput{ctx, src}, int64(size)+1))
	header, _ := input.Peek(2)
	isJPEG := bytes.Equal(header, []byte{0xff, 0xd8})
	var end jpegEndMarker
	var dst io.Writer = io.Discard
	if isJPEG {
		dst = &end
	}
	n, check := io.Copy(dst, input)
	var corrupt flate.CorruptInputError
	switch {
	case errors.Is(check, zip.ErrChecksum), errors.Is(check, zip.ErrFormat):
		return nil, check
	case errors.Is(check, io.ErrUnexpectedEOF), errors.As(check, &corrupt):
		return nil, errors.Join(zip.ErrFormat, check)
	case check == nil && uint64(n) == size && isJPEG && !end.found:
		return nil, archive.ErrIncompleteImage
	}
	return nil, err
}

// A complete embedded thumbnail can precede a truncated primary image.
// An end marker only counts if no later scan starts, even across reads.
type jpegEndMarker struct {
	ff, found bool
}

func (m *jpegEndMarker) Write(p []byte) (int, error) {
	for _, b := range p {
		if m.ff {
			switch b {
			case 0xda:
				m.found = false
			case 0xd9:
				m.found = true
			}
		}
		m.ff = b == 0xff
	}
	return len(p), nil
}

var ErrInvalidCover = errors.New("无效的封面图片")

func (c *Covers) Upload(ctx context.Context, id string, image []byte) error {
	thumbnail, err := c.UploadThumbnail(ctx, image)
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO cover_candidates(book_id,thumbnail) VALUES(?,?)", id, thumbnail); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, chooseUpload+"thumbnail=?"+replaceChoice, id, thumbnail); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Covers) UploadThumbnail(ctx context.Context, image []byte) ([]byte, error) {
	return c.budget.run(ctx, "", foreground, func() ([]byte, error) {
		thumbnail, err := c.budget.renderImage(ctx, func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(image)), nil
		}, archive.MaxThumbnailPixels, foreground, uint64(len(image)), 0)
		if err != nil {
			return nil, ErrInvalidCover
		}
		return thumbnail, nil
	})
}

// Stop reading abandoned pages between codec fills, including a large
// preallocated ReadFrom for a compressed AVIF or WebP.
type pageInput struct {
	ctx context.Context
	src io.Reader
}

func (r pageInput) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p[:min(len(p), 64<<10)])
}

func (b *renderBudget) renderImage(ctx context.Context, open func() (io.ReadCloser, error), scaledLimit int, priority renderPriority, size uint64, window int64) ([]byte, error) {
	return b.withDecode(ctx, priority, size, window, func(opts archive.DecodeOptions) ([]byte, error) {
		return b.decodeImage(open, scaledLimit, priority, opts, thumbnailOptions{})
	})
}

func (b *renderBudget) withDecode(ctx context.Context, priority renderPriority, size uint64, window int64, decode func(archive.DecodeOptions) ([]byte, error)) ([]byte, error) {
	return b.withArchiveDecode(ctx, priority, size, window, nil, decode)
}

func (b *renderBudget) withArchiveDecode(ctx context.Context, priority renderPriority, size uint64, window int64, solid *archive.SolidReader, decode func(archive.DecodeOptions) ([]byte, error)) ([]byte, error) {
	opts := archive.DecodeOptions{Context: ctx, Size: size}
	retained := solid != nil && b.takeRAR(solid)
	if b.memory.limit == 0 {
		if solid != nil {
			defer b.parkRAR(ctx, solid, window)
		}
		// Without a container budget, serialize only large lossless WebP.
		// The codec requests this slot after identifying the actual frame.
		var acquired bool
		opts.LargeWebP = func() error {
			b.mu.Lock()
			defer b.mu.Unlock()
			err := b.largeWebP.acquire(ctx, &b.mu, priority, 1)
			acquired = err == nil
			return err
		}
		defer func() {
			if acquired {
				b.mu.Lock()
				b.largeWebP.release(1)
				b.mu.Unlock()
			}
		}()
		return decode(opts)
	}

	// Acquire the archive window before opening a RAR stream. A codec can
	// discover larger requirements after reading headers or coefficients.
	// Never wait while retaining a partial grant and an open decoder.
	var held, retry int64
	opts.LargeWebP = func() error {
		// The general queue allows an oversized job to run alone. Do not
		// use that exception for VP8L history, even for a tiny output.
		if held == 0 || held > b.memory.limit {
			return archive.ErrFullFrameLimit
		}
		return ctx.Err()
	}
	defer func() {
		if held != 0 && solid != nil {
			b.parkRAR(ctx, solid, held)
		} else if held != 0 {
			b.releaseDecode(held)
		}
	}()
	opts.Reserve = func(cost int64) error {
		cost += window
		if priority == readingPage {
			cost += 24 << 20 // resize buffers and encoded output
		}
		if cost <= held {
			return nil
		}
		if held == 0 {
			if err := b.acquireDecode(ctx, priority, cost); err != nil {
				return err
			}
		} else if !b.growDecode(held, cost) {
			retry = cost
			return errDecodeGrowth
		}
		held = cost
		return nil
	}
	for next := window; ; next = retry {
		if next > 0 && !retained {
			if err := b.acquireDecode(ctx, priority, next); err != nil {
				return nil, err
			}
		}
		held = next
		data, err := decode(opts)
		if !errors.Is(err, errDecodeGrowth) {
			return data, err
		}
		if solid != nil {
			solid.Close()
			retained = false
		}
		b.releaseDecode(held)
		held = 0
	}
}

func (b *renderBudget) decodeImage(open func() (io.ReadCloser, error), scaledLimit int, priority renderPriority, opts archive.DecodeOptions, thumb thumbnailOptions) (data []byte, err error) {
	ctx, size := opts.Context, opts.Size
	started := time.Now()
	var config image.Config
	var format string
	var decode, encode time.Duration
	stage := "open"
	defer func() { codecResult(ctx, started, err, format, stage, config, size, len(data), decode, encode) }()
	reading := priority == readingPage
	stream, err := open()
	if err != nil {
		return nil, err
	}
	buffered := bufio.NewReader(pageInput{ctx, stream})
	stage = "header"
	var profile archive.ColorProfile
	opts.Profile = &profile
	config, format, orientation, reopen, err := opts.ImageHeader(buffered)
	if err != nil {
		stream.Close()
		return nil, err
	}
	if reading && format != "jpeg" && (format != "png" || reopen) {
		stream.Close()
		return nil, nil
	}
	limit := archive.MaxThumbnailPixels
	if scaledLimit > archive.MaxThumbnailPixels {
		switch format {
		case "jpeg", "png":
			limit = archive.MaxScanlinePixels
		case "avif":
			limit = archive.MaxScaledAVIFPixels
		case "webp":
			limit = scaledLimit
		}
	}
	if config.Width < 1 || config.Height < 1 || config.Width > limit/config.Height {
		stream.Close()
		return nil, archive.ErrFullFrameLimit
	}
	var pixels io.Reader = buffered
	if reopen {
		stream.Close()
		stream, err = open()
		if err != nil {
			return nil, err
		}
		pixels = pageInput{ctx, stream}
	}
	if format == "png" {
		var still bool
		pixels, still = profile.PNGHeader(bufio.NewReader(pixels))
		if reading && !still {
			stage = "png_original"
			stream.Close()
			return nil, nil
		}
	}
	// JPEG and PNG reserve inside the codec once the decode path is known.
	// The other decoders may keep an entire frame and the encoded input.
	if opts.Reserve != nil && format != "jpeg" && format != "png" {
		area := int64(config.Width * config.Height)
		cost := area * 6
		if format == "avif" && !reopen && archive.CompactAVIF(buffered) {
			cost = area * 5 / 2
		}
		if format == "avif" || format == "webp" {
			input := size
			if input == 0 {
				input = archive.MaxEncodedImageBytes
			}
			cost += int64(min(input, archive.MaxEncodedImageBytes))
		}
		if err := opts.Reserve(cost); err != nil {
			stream.Close()
			return nil, err
		}
	}
	if format == "jpeg" && orientation == 0 {
		orientation = opts.JPEGOrientation(pixels)
		stream.Close()
		stream, err = open()
		if err != nil {
			return nil, err
		}
		pixels = pageInput{ctx, stream}
	}
	var source image.Image
	var encoded []byte
	w, h, layout := thumb.size(config.Width, config.Height, orientation)
	quality := 85
	if reading {
		w, h = readingSize(config.Width, config.Height)
		if w == 0 || (format == "jpeg" && orientation == 0) {
			stream.Close()
			return nil, nil
		}
		quality = 80
	}
	stage = "decode"
	decodeStart := time.Now()
	switch format {
	case "avif":
		threads := b.avifThreads(priority, config.Width*config.Height, opts.RowThreads)
		source, err = opts.DecodeAVIF(pixels, w, h, threads)
	case "webp":
		source, err = archive.DecodeWebP(pixels, w, h, opts)
	case "jpeg", "png":
		if (reading || thumb.transcode) && format == "jpeg" && orientation == 1 && !profile.Gray() {
			if reading && size >= minReadingBytes {
				opts.MaxJPEGBytes = readingByteLimit(size)
			}
			stage = "transcode"
			encoded, err = archive.TranscodeJPEG(pixels, config, w, h, quality, opts)
			if errors.Is(err, archive.ErrJPEGOutputLimit) {
				decode = time.Since(decodeStart)
				stage = "transcode_limit"
				stream.Close()
				return nil, ctx.Err()
			}
		}
		if err == nil && encoded == nil {
			stage = "decode"
			opts.JPEGBox = true // use the same box filter as the resize below
			source, err = archive.DecodeThumbnail(pixels, format, config, w, h, opts)
		}
	default:
		source, _, err = image.Decode(pixels)
		if err == nil {
			// A GIF's first frame can occupy only part of its logical screen.
			w, h, layout = thumb.size(source.Bounds().Dx(), source.Bounds().Dy(), orientation)
		}
	}
	decode = time.Since(decodeStart)
	stream.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if encoded != nil {
		return profile.JPEG(encoded), nil
	}
	stage = "resize"
	bounds := source.Bounds()
	target := source
	if w != bounds.Dx() || h != bounds.Dy() {
		target = imaging.Resize(source, w, h, imaging.Box)
	}
	target = orientCover(target, orientation)
	if profile.NeedsConversion(target, reading && format == "png" && size >= largeReadingBytes && archive.CanEncodeWebP) {
		img := straightPixels(target, false)
		if profile.Convert(img) {
			target = img
		} else if reading {
			stage = "color_original"
			return nil, ctx.Err()
		}
	}
	if thumb.strip && !thumb.index {
		target = stripThumbnail(target)
	}
	firstPreview := thumb.firstPreview
	if firstPreview != nil {
		*firstPreview = []byte{}
	}
	if thumb.pixels != nil {
		*thumb.pixels = target
	}
	if layout != singlePage {
		front := layout.frontPanel(target)
		full := target
		if target.Bounds().Dx() > 320 {
			full = imaging.Resize(target, 320, 0, imaging.Box)
		}
		if thumb.pixels != nil {
			*thumb.pixels = full
		}
		if front.Empty() {
			target = full
		} else {
			stage = "encode_preview"
			*firstPreview, err = archive.EncodeJPEG(full, quality)
			*firstPreview = profile.JPEG(*firstPreview)
			if err != nil {
				return nil, err
			}
			target = imaging.Crop(target, front)
			if front.Dx() > 320 {
				target = imaging.Resize(target, 320, 0, imaging.Box)
			}
		}
	}
	if reading && format == "png" {
		opacity, ok := target.(interface{ Opaque() bool })
		opaque := ok && opacity.Opaque()
		if !opaque || (archive.CanEncodeWebP && size >= largeReadingBytes) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			img := straightPixels(target, opaque)
			stage = "encode_webp"
			start := time.Now()
			data, err = archive.EncodeWebP(img)
			encode = time.Since(start)
			return data, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stage = "encode_jpeg"
	start := time.Now()
	data, err = archive.EncodeJPEG(target, quality)
	data = profile.JPEG(data)
	encode = time.Since(start)
	return data, err
}

// Borrow straight-alpha pixels read-only. Premultiplied RGBA has the same
// layout only when opaque; otherwise convert it before sampling or encoding.
func straightPixels(src image.Image, opaque bool) *image.NRGBA {
	switch img := src.(type) {
	case *image.NRGBA:
		return img
	case *image.RGBA:
		if opaque {
			return &image.NRGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}
		}
	}
	return imaging.Clone(src)
}

func codecResult(ctx context.Context, started time.Time, err error, format, stage string, cfg image.Config, size uint64, output int, decode, encode time.Duration) {
	if errors.Is(err, errDecodeGrowth) || errors.Is(err, errBusy) {
		return
	}
	decoded := slog.Int64("decode_us", decode.Microseconds())
	encoded := slog.Int64("encode_us", encode.Microseconds())
	obs.Note(ctx, obs.Elapsed("codec_ms", started), slog.String("format", format), decoded, encoded)
	var book, page slog.Attr
	if src, ok := ctx.Value(warmPageKey{}).(warmPage); ok {
		book = slog.String("book_id", src.book)
		page = slog.Int("page", src.page)
	}
	obs.Measure(ctx, "image.codec", started, err,
		book, page, slog.String("stage", stage), slog.String("format", format), slog.Int("width", cfg.Width), slog.Int("height", cfg.Height),
		slog.Uint64("input_bytes", size), slog.Int("output_bytes", output), decoded, encoded)
}

func (thumb thumbnailOptions) size(w, h, orientation int) (int, int, coverLayout) {
	rotated := orientation >= 5 && orientation <= 8
	if rotated {
		w, h = h, w
	}
	layout := singlePage
	maxWidth, maxHeight := 320.0, 480.0
	if (thumb.strip || thumb.index) && h >= 3*w {
		maxWidth, maxHeight = stripMaxWidth, stripMaxHeight
	}
	if thumb.firstPreview != nil && w*5 >= h*6 && w <= 3*h {
		if w*5 <= h*9 {
			layout, maxWidth = spreadCover, 640
		} else {
			// Keep enough detail to find fold lines and fill a portrait card.
			layout, maxWidth = jacketCover, 3*480
		}
	}
	if (thumb.index || thumb.transcode) && h >= 3*w {
		// Multiply before dividing: a rounded scale can turn an exact
		// 3:1 strip into a regular page or shorten a 480px preview.
		width, height := float64(w), float64(h)
		w = max(1, int(min(width, maxWidth, width*maxHeight/height)))
		h = max(1, int(min(height, maxHeight, height*maxWidth/width)))
	} else {
		scale := min(1.0, maxWidth/float64(w), maxHeight/float64(h))
		w, h = max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	}
	if rotated {
		return h, w, layout
	}
	return w, h, layout
}
