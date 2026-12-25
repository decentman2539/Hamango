package archive

import (
	"bufio"
	"encoding/binary"
	"io"
)

// JPEGProfile retains only ICC APP2 segments. The decoder and resizer operate
// on encoded RGB values, so the output needs the same colour interpretation.
type JPEGProfile struct {
	parts [][]byte
	size  int // profile bytes, excluding marker headers; negative means invalid
}

const iccSignature = "ICC_PROFILE\x00"
const iccHeader = len(iccSignature) + 2 // signature, sequence number, total

func (p *JPEGProfile) readPart(r *bufio.Reader, size int) error {
	if p.size >= 0 && size >= iccHeader {
		header, err := r.Peek(iccHeader)
		if err != nil {
			return err
		}
		if string(header[:len(iccSignature)]) == iccSignature {
			index, count := int(header[iccHeader-2])-1, int(header[iccHeader-1])
			if p.parts == nil {
				p.parts = make([][]byte, count)
			}
			p.size += size - iccHeader
			if count == len(p.parts) && index >= 0 && index < count && p.parts[index] == nil &&
				size > iccHeader && p.size <= 256<<10 {
				part := make([]byte, size)
				p.parts[index] = part
				_, err = io.ReadFull(r, part)
				return err
			}
			p.size = -1
			p.parts = nil
		}
	}
	_, err := r.Discard(size)
	return err
}

// Apply only to newly encoded JPEGs. Do not attach a grayscale or CMYK
// profile to RGB pixels, or forward a partial set of segments.
func (p JPEGProfile) Apply(data []byte) []byte {
	if p.size < 132 || len(data) < 6 {
		return data
	}
	var header [40]byte
	n := 0
	for _, part := range p.parts {
		if part == nil {
			return data
		}
		n += copy(header[n:], part[iccHeader:])
	}
	if int(binary.BigEndian.Uint32(header[:4])) != p.size || string(header[16:20]) != "RGB " || string(header[36:]) != "acsp" {
		return data
	}
	// Keep JFIF first when present (libjpeg); Go's encoder starts with DQT.
	pos := 2
	if data[2] == 0xff && data[3] == 0xe0 {
		pos = 4 + int(binary.BigEndian.Uint16(data[4:6]))
		if pos > len(data) {
			return data
		}
	}
	out := make([]byte, 0, len(data)+p.size+len(p.parts)*(iccHeader+4))
	out = append(out, data[:pos]...)
	for _, part := range p.parts {
		out = append(out, 0xff, 0xe2)
		out = binary.BigEndian.AppendUint16(out, uint16(len(part)+2))
		out = append(out, part...)
	}
	return append(out, data[pos:]...)
}
