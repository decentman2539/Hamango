package archive

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"io"
	"math"
)

const maxICCBytes = 256 << 10

// ColorProfile describes the encoded samples, before alpha compositing.
// Associate it only with the image whose header was read.
type ColorProfile struct {
	icc    []byte
	gamma  uint32    // PNG file gamma, scaled by 100000
	chroma [8]uint32 // PNG white, red, green, blue xy coordinates
}

func iccProfile(data []byte) ColorProfile {
	if len(data) < 132 || len(data) > maxICCBytes || int(binary.BigEndian.Uint32(data)) != len(data) || string(data[36:40]) != "acsp" {
		return ColorProfile{}
	}
	return ColorProfile{icc: data}
}

func (p ColorProfile) space() string {
	if p.icc == nil {
		return ""
	}
	return string(p.icc[16:20])
}

// CICP values for SDR images. Leave unspecified/standard sRGB alone.
// HDR requires tone mapping, not just a different set of primaries.
func cicpProfile(primaries, transfer uint16) (ColorProfile, bool) {
	var p ColorProfile
	switch primaries {
	case 1, 2:
	case 12:
		p.chroma = [8]uint32{31270, 32900, 68000, 32000, 26500, 69000, 15000, 6000} // Display P3
	case 9:
		p.chroma = [8]uint32{31270, 32900, 70800, 29200, 17000, 79700, 13100, 4600} // BT.2020
	default:
		return p, false
	}
	switch transfer {
	case 1, 2, 6, 13, 14, 15:
	case 8:
		p.gamma = 100000
	case 4:
		p.gamma = 45455
	case 5:
		p.gamma = 35714
	default:
		return ColorProfile{}, false
	}
	return p, true
}

// PNGHeader shares the bounded APNG probe with colour collection. Keep
// the original stream intact for the decoder, even on an incomplete probe.
func (p *ColorProfile) PNGHeader(r *bufio.Reader) (*bufio.Reader, bool) {
	header, err := r.Peek(33)
	if err != nil {
		return r, false
	}
	gray := header[25] == 0 || header[25] == 4
	still := CanEncodeWebP || header[25] != 4 && header[25] != 6
	var srgb, hasCICP, seenICC bool
	var cicp ColorProfile
	var icc ColorProfile
	var color ColorProfile
	limit := 64 << 10
	for off := 33; off+8 <= limit; {
		if off+8 > r.Size() {
			r = bufio.NewReaderSize(r, limit)
		}
		header, err = r.Peek(off + 8)
		if err != nil {
			break
		}
		name := string(header[off+4 : off+8])
		switch name {
		case "IDAT":
			switch {
			case hasCICP:
				*p = cicp
			case icc.icc != nil:
				*p = icc
			case !srgb && color.gamma != 0:
				*p = color
			}
			return r, still
		case "acTL", "tRNS":
			still = false
		}
		n := binary.BigEndian.Uint32(header[off:])
		if name == "iCCP" && !seenICC && n <= maxICCBytes+1024 {
			limit += int(n)
		}
		if n > uint32(limit) || off+12+int(n) > limit {
			break
		}
		end := off + 12 + int(n)
		switch name {
		case "iCCP", "sRGB", "gAMA", "cHRM", "cICP":
			if end > r.Size() {
				r = bufio.NewReaderSize(r, limit)
			}
			header, err = r.Peek(end)
			if err != nil {
				return r, false
			}
			chunk := header[off+4 : end-4]
			if crc32.ChecksumIEEE(chunk) != binary.BigEndian.Uint32(header[end-4:]) {
				return r, false
			}
			data := chunk[4:]
			switch name {
			case "iCCP":
				if seenICC {
					return r, false
				}
				seenICC = true
				profile := pngICC(data)
				if gray && profile.space() == "GRAY" || !gray && profile.space() == "RGB " {
					icc = profile
				}
			case "sRGB":
				srgb = len(data) == 1
			case "gAMA":
				if len(data) == 4 {
					color.gamma = binary.BigEndian.Uint32(data)
				}
			case "cHRM":
				if len(data) == 32 {
					for i := range color.chroma {
						color.chroma[i] = binary.BigEndian.Uint32(data[i*4:])
					}
				}
			case "cICP":
				if len(data) == 4 && data[2] == 0 && data[3] == 1 {
					cicp, hasCICP = cicpProfile(uint16(data[0]), uint16(data[1]))
				}
			}
		}
		off = end
	}
	return r, false
}

func pngICC(data []byte) ColorProfile {
	n := bytes.IndexByte(data, 0)
	if n < 1 || n > 79 || n+2 >= len(data) || data[n+1] != 0 {
		return ColorProfile{}
	}
	z, err := zlib.NewReader(bytes.NewReader(data[n+2:]))
	if err != nil {
		return ColorProfile{}
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, maxICCBytes+1))
	if err != nil {
		return ColorProfile{}
	}
	return iccProfile(raw)
}

// PNGChunk is inserted immediately after IHDR. Keep a gray source
// profile only if the PNG encoder will also write gray pixels.
func (p ColorProfile) PNGChunk(img image.Image) []byte {
	_, gray := img.(*image.Gray)
	if gray && !p.Gray() || !gray && p.space() != "RGB " {
		return nil
	}
	var buf bytes.Buffer
	buf.WriteString("\x00\x00\x00\x00iCCPICC\x00\x00")
	w, _ := zlib.NewWriterLevel(&buf, zlib.BestSpeed)
	w.Write(p.icc)
	w.Close()
	data := buf.Bytes()
	binary.BigEndian.PutUint32(data, uint32(len(data)-8))
	return binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data[4:]))
}

// Convert nonstandard PNG gamma on straight, not premultiplied, samples.
func (p ColorProfile) gammaToSRGB(img *image.NRGBA) {
	var lut [256]byte
	for i := range lut {
		v := math.Pow(float64(i)/255, 100000/float64(p.gamma))
		if v <= 0.0031308 {
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		lut[i] = byte(math.Round(v * 255))
	}
	for y := 0; y < img.Rect.Dy(); y++ {
		row := img.Pix[y*img.Stride:][:4*img.Rect.Dx()]
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+1], row[i+2] = lut[row[i]], lut[row[i+1]], lut[row[i+2]]
		}
	}
}

// The ICCP chunk precedes the still image data. The animation decoder
// composites a separate first frame, as the browser does for animated WebP.
func (p *ColorProfile) webPHeader(r *bufio.Reader) *bufio.Reader {
	header, err := r.Peek(38)
	if err != nil || binary.LittleEndian.Uint32(header[16:]) != 10 || string(header[30:34]) != "ICCP" {
		return r
	}
	size := binary.LittleEndian.Uint32(header[34:])
	if size > maxICCBytes || 30+size > binary.LittleEndian.Uint32(header[4:]) {
		return r
	}
	r = bufio.NewReaderSize(r, 38+int(size))
	if data, err := r.Peek(38 + int(size)); err == nil {
		profile := iccProfile(data[38:])
		if profile.space() == "RGB " {
			p.icc = bytes.Clone(profile.icc)
		}
	}
	return r
}

func (p ColorProfile) Gray() bool { return p.space() == "GRAY" }
func (p ColorProfile) CMYK() bool { return p.space() == "CMYK" }

// Preserve RGB profiles on opaque JPEGs. For alpha, transform straight
// RGB before compositing onto the JPEG background or encoding a WebP.
func (p ColorProfile) NeedsConversion(img image.Image, webp bool) bool {
	if p.space() == "RGB " {
		o, ok := img.(interface{ Opaque() bool })
		return webp || !ok || !o.Opaque()
	}
	return p.Gray() || p.chroma[0] != 0 || p.gamma != 0 && p.gamma != 45455
}

// Convert owns the resized pixels. Once converted they are already sRGB;
// attaching the source profile would apply the transfer curve twice.
func (p *ColorProfile) Convert(img *image.NRGBA) bool {
	if p.gamma != 0 && p.chroma[0] == 0 {
		p.gammaToSRGB(img)
	} else if !p.convertICC(img) {
		return false
	}
	*p = ColorProfile{}
	return true
}
