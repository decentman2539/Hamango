package archive

import "encoding/binary"

// avifBox follows a path of ordinary length-prefixed boxes. Return the
// offset to let the native decoder repair a known broken pixi property.
// Never search compressed image data for metadata signatures.
func avifBox(data []byte, path ...string) (boxes []byte, pos int) {
	boxes = data
	for _, name := range path {
		for {
			if len(boxes) < 8 {
				return nil, 0
			}
			n := int(binary.BigEndian.Uint32(boxes))
			if n < 8 || n > len(boxes) {
				return nil, 0
			}
			if string(boxes[4:8]) == name {
				pos += 8
				boxes = boxes[8:n]
				break
			}
			pos += n
			boxes = boxes[n:]
		}
		if name == "meta" {
			if len(boxes) < 4 {
				return nil, 0
			}
			pos += 4
			boxes = boxes[4:]
		}
	}
	return boxes, pos
}
