package archive

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
)

type jpegParts struct {
	parts [][]byte
	size  int // profile bytes, excluding marker headers; negative means invalid
}

const iccSignature = "ICC_PROFILE\x00"
const iccHeader = len(iccSignature) + 2 // signature, sequence number, total

func (p *jpegParts) readPart(r *bufio.Reader, size int) error {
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
				size > iccHeader && p.size <= maxICCBytes {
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

func (p jpegParts) complete() ColorProfile {
	if p.size < 132 {
		return ColorProfile{}
	}
	for i, part := range p.parts {
		if part == nil {
			return ColorProfile{}
		}
		p.parts[i] = part[iccHeader:]
	}
	data := p.parts[0]
	if len(p.parts) > 1 {
		data = bytes.Join(p.parts, nil)
	}
	return iccProfile(data)
}

// JPEG attaches only RGB data to newly encoded RGB pixels. Reassemble
// before splitting so the input and output containers can differ.
func (p ColorProfile) JPEG(data []byte) []byte {
	if p.space() != "RGB " || len(data) < 6 {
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

	const chunk = 65535 - 2 - iccHeader
	count := (len(p.icc) + chunk - 1) / chunk
	out := make([]byte, 0, len(data)+len(p.icc)+count*(iccHeader+4))
	out = append(out, data[:pos]...)
	for i := 0; i < count; i++ {
		part := p.icc[i*chunk : min((i+1)*chunk, len(p.icc))]
		out = append(out, 0xff, 0xe2)
		out = binary.BigEndian.AppendUint16(out, uint16(len(part)+iccHeader+2))
		out = append(out, iccSignature...)
		out = append(out, byte(i+1), byte(count))
		out = append(out, part...)
	}
	return append(out, data[pos:]...)
}
