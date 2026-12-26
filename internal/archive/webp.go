package archive

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"

	"golang.org/x/image/draw"
	"golang.org/x/image/riff"
	"golang.org/x/image/webp"
)

var errWebPAnimation = errors.New("invalid WebP animation")

// DecodeWebP renders a still or the first displayed frame. Original pages
// bypass this path so browsers keep the animation.
func DecodeWebP(r io.Reader, width, height int, opts DecodeOptions) (image.Image, error) {
	size := opts.Size
	if width < 1 || height < 1 || width > MaxThumbnailPixels/height {
		return nil, errors.New("invalid WebP size")
	}
	if size > MaxEncodedImageBytes {
		return nil, errors.New("encoded image too large")
	}
	br := bufio.NewReader(r)
	header, err := br.Peek(21)
	if err != nil {
		return nil, err
	}
	length := uint64(binary.LittleEndian.Uint32(header[4:])) + 8
	if length > MaxEncodedImageBytes || (size != 0 && length > size) {
		return nil, errors.New("invalid WebP length")
	}
	switch string(header[12:16]) {
	case "VP8 ", "VP8L":
		return decodeWebPStill(br, width, height, opts)
	case "VP8X":
	default:
		return nil, errors.New("invalid WebP header")
	}
	header, err = br.Peek(30)
	if err != nil {
		return nil, err
	}
	canvas := image.Pt(webpUint24(header[24:])+1, webpUint24(header[27:])+1)
	if string(header[:4]) != "RIFF" || string(header[8:12]) != "WEBP" || binary.LittleEndian.Uint32(header[16:]) != 10 {
		return nil, errors.New("invalid WebP header")
	}
	if header[20]&2 == 0 {
		if opts.Profile != nil && header[20]&0x20 != 0 {
			br = opts.Profile.webPHeader(br)
		}
		data, err := readEncodedImage(br, size)
		if err != nil {
			return nil, err
		}
		if uint64(len(data)) < length || !webPFrameMatches(data, canvas) {
			return nil, errors.New("invalid WebP frame dimensions")
		}
		return decodeWebPFrame(data, width, height, opts)
	}
	if canvas.X > MaxThumbnailPixels/canvas.Y {
		return nil, errWebPAnimation
	}
	input := &io.LimitedReader{R: br, N: MaxEncodedImageBytes + 1}
	data, rect, err := firstWebPFrame(input, canvas)
	if err != nil {
		return nil, err
	}
	// Do not retain or decode the remaining frames. Read through EOF for ZIP
	// integrity, including checksums reported on the read after the last byte.
	if _, err = io.Copy(io.Discard, input); err != nil {
		return nil, err
	}
	n := uint64(MaxEncodedImageBytes + 1 - input.N)
	if input.N == 0 || n < length || size != 0 && n != size {
		return nil, errors.New("encoded image size mismatch")
	}
	if rect.Size() == canvas {
		return decodeWebPFrame(data, width, height, DecodeOptions{})
	}

	// Frame coordinates are relative to the canvas, not to the thumbnail.
	// Scale both edges and composite the first frame on transparent pixels.
	scale := func(x, target, source int) int { return int(int64(x) * int64(target) / int64(source)) }
	dst := image.Rect(scale(rect.Min.X, width, canvas.X), scale(rect.Min.Y, height, canvas.Y),
		scale(rect.Max.X, width, canvas.X), scale(rect.Max.Y, height, canvas.Y))
	dst.Max.X = max(dst.Min.X+1, dst.Max.X)
	dst.Max.Y = max(dst.Min.Y+1, dst.Max.Y)
	frame, err := decodeWebPFrame(data, dst.Dx(), dst.Dy(), DecodeOptions{})
	if err != nil {
		return nil, err
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(out, dst, frame, frame.Bounds(), draw.Src, nil)
	return out, nil
}

func webpUint24(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }

// ANMF contains a 16-byte rectangle and a WebP bitstream without its RIFF
// wrapper. Keep only this frame, with room for a new static header.
func firstWebPFrame(r io.Reader, canvas image.Point) ([]byte, image.Rectangle, error) {
	_, chunks, err := riff.NewReader(r)
	if err != nil {
		return nil, image.Rectangle{}, err
	}
	var anim bool
	for {
		tag, n, p, err := chunks.Next()
		if err == io.EOF {
			return nil, image.Rectangle{}, errWebPAnimation
		}
		if err != nil {
			return nil, image.Rectangle{}, err
		}
		switch string(tag[:]) {
		case "ANIM":
			if anim || n != 6 {
				return nil, image.Rectangle{}, errWebPAnimation
			}
			anim = true
		case "ANMF":
			if !anim || n < 24 || n > MaxEncodedImageBytes {
				return nil, image.Rectangle{}, errWebPAnimation
			}
			var h [16]byte
			if _, err := io.ReadFull(p, h[:]); err != nil {
				return nil, image.Rectangle{}, err
			}
			origin := image.Pt(webpUint24(h[:])*2, webpUint24(h[3:])*2)
			dims := image.Pt(webpUint24(h[6:])+1, webpUint24(h[9:])+1)
			rect := image.Rectangle{Min: origin, Max: origin.Add(dims)}
			if !rect.In(image.Rectangle{Max: canvas}) {
				return nil, rect, errWebPAnimation
			}
			data := make([]byte, 30+int(n)-16)
			if _, err := io.ReadFull(p, data[30:]); err != nil {
				return nil, rect, err
			}
			still, err := wrapWebPFrame(data, dims, h[6:12])
			return still, rect, err
		}
	}
}

func wrapWebPFrame(data []byte, dims image.Point, encodedDims []byte) ([]byte, error) {
	pixels := data[30:]
	alpha := string(pixels[:4]) == "ALPH"
	if alpha {
		n := uint64(binary.LittleEndian.Uint32(pixels[4:]))
		padded := 8 + n + n%2
		if padded+8 > uint64(len(pixels)) {
			return nil, errWebPAnimation
		}
		pixels = pixels[padded:]
	}
	if string(pixels[:4]) != "VP8 " && (alpha || string(pixels[:4]) != "VP8L") {
		return nil, errWebPAnimation
	}
	if alpha {
		copy(data[12:], "VP8X\x0a\x00\x00\x00\x10")
		copy(data[24:], encodedDims)
	} else {
		data = data[18:]
	}
	copy(data, "RIFF\x00\x00\x00\x00WEBP")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	if !webPFrameMatches(data, dims) {
		return nil, errWebPAnimation
	}
	return data, nil
}

// DecodeConfig stops at VP8X. Check the encoded frame without that canvas
// header before the portable decoder allocates pixels for a still or ANMF.
func webPFrameMatches(data []byte, dims image.Point) bool {
	src := bytes.NewReader(data)
	_, chunks, err := riff.NewReader(src)
	if err != nil {
		return false
	}
	for {
		tag, _, _, err := chunks.Next()
		if err != nil {
			return false
		}
		if string(tag[:]) == "VP8 " || string(tag[:]) == "VP8L" {
			// Next consumed the eight-byte chunk header, not its payload.
			pixels := data[len(data)-src.Len()-8:]
			cfg, err := webp.DecodeConfig(io.MultiReader(bytes.NewReader(data[:12]), bytes.NewReader(pixels)))
			return err == nil && image.Pt(cfg.Width, cfg.Height) == dims
		}
	}
}
