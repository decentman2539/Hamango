//go:build nativeimages

package archive

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"slices"
	"testing"
)

func TestProgressiveBandLength(t *testing.T) {
	// The first luminance AC band omits dummy blocks. The interleaved
	// DC refinement includes them, even at a partially filled edge.
	ac := []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1}
	dc := []byte{0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0x10}
	for _, tc := range []struct {
		name, sampling string
		sos            []byte
	}{
		{"AC420", "420", ac}, {"AC422", "422", ac},
		{"DC420", "420", dc}, {"DC444", "444", dc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile("testdata/rows-" + tc.sampling + ".jpg")
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			start := bytes.Index(data, tc.sos)
			if start < 0 {
				t.Fatal("missing scan")
			}
			end := start + bytes.Index(data[start:], []byte{0xff, 0xc4})
			if end < start+len(tc.sos)+2 {
				t.Fatal("short scan")
			}
			// Remove a whole entropy byte (FF 00 in the DC420 case)
			// or insert one, retaining all subsequent scans and EOI.
			last := end - 1
			if data[last-1] == 0xff {
				last--
			}
			for _, bad := range [][]byte{
				slices.Delete(bytes.Clone(data), last, end),
				slices.Insert(bytes.Clone(data), end, 0),
			} {
				opts := DecodeOptions{Size: uint64(len(bad))}
				got, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, cfg.Width/8, cfg.Height/8, opts)
				if err == nil || got != nil {
					t.Errorf("accepted scan size change of %+d byte(s)", len(bad)-len(data))
				}
			}
		})
	}
}

func TestProgressiveBandDamage(t *testing.T) {
	data, err := os.ReadFile("testdata/bands-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	check := func(input []byte, damage string) {
		t.Helper()
		for _, scale := range []int{8, 4} {
			opts := DecodeOptions{Size: uint64(len(input))}
			out, err := TranscodeJPEG(bytes.NewReader(input), cfg, cfg.Width/scale, cfg.Height/scale, 85, opts)
			if damage == "" {
				if err != nil || len(out) == 0 {
					t.Fatalf("rejected exact EOB runs at 1/%d: %v", scale, err)
				}
			} else if out != nil || err == nil {
				t.Errorf("accepted %s at 1/%d", damage, scale)
			}
		}
	}
	// Cut each AC scan independently, retaining all subsequent markers.
	scans := bytes.Split(data, []byte{0xff, 0xc4})
	for i := len(scans) - 6; i < len(scans); i++ {
		s := scans[i]
		scans[i] = append(bytes.Clone(s[:len(s)/2]), s[len(s)-2:]...)
		check(bytes.Join(scans, []byte{0xff, 0xc4}), "truncated AC scan")
		scans[i] = s
	}
	// Replace the final AC table and scan with two EOB runs. Codes 0
	// and 10 cover 32767 + 3413 = 201 * 180 blocks, with four pad bits.
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	header := append(bytes.Clone(data[:last]), 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	header = append(header, make([]byte, 14)...)
	header = append(header, 0xe0, 0xb0, 0xff, 0xda, 0, 8, 1, 1, 0, 6, 63, 0)
	valid := append(bytes.Clone(header), 0x7f, 0xff, 0, 0x55, 0x5f, 0xff, 0xd9)
	check(valid, "")
	for _, damage := range []string{"excess run", "trailing byte", "invalid code", "oversubscribed table", "invalid magnitude", "excess zeros"} {
		bad := bytes.Clone(valid)
		switch damage {
		case "excess run":
			bad[len(header)+4] += 0x10
		case "trailing byte":
			bad = append(bad[:len(bad)-2], 0, 0xff, 0xd9)
		case "invalid code":
			bad[len(header)] = 0xc0
		case "oversubscribed table":
			bad[last+5], bad[last+6] = 2, 0
		case "invalid magnitude":
			bad[last+21] = 0x0b
		case "excess zeros":
			bad[last+21], bad[len(header)] = 0xf0, 0 // four ZRLs exceed 58 positions
		}
		check(bad, damage)
	}
	// First and last runs cover three blocks (01). The intervening
	// two-block runs (00) straddle even-sized validation windows.
	header[last+21] = 0x10
	runs := append(bytes.Clone(header), make([]byte, 4522)...)
	runs[len(header)] = 0x40
	runs = append(runs, 0x7f, 0xff, 0xd9) // 3 + 18087*2 + 3 blocks
	check(runs, "")
	runs[len(runs)-4] = 0x01
	check(runs, "one excess block in the last short run")

	// Huffman 0 + sign fills a slot; 1000 ends a block. Repeating
	// 58 coefficients and an EOB fills one block and leaves one empty.
	// A lookup starting near slot 63 can see both blocks at once.
	header[last+6], header[last+8] = 0, 1
	header[last+21], header[last+22] = 1, 0
	pair := append(bytes.Repeat([]byte{0x55}, 14), 0x58)
	dense := append(bytes.Clone(header), bytes.Repeat(pair, 36180/2)...)
	dense = append(dense, 0xff, 0xd9)
	check(dense, "")
	dense[len(dense)-3] = 0x55
	check(dense, "unterminated second block")

	// Four 12-bit codes with 10 amplitude bits each. Code 1 advances
	// 16 positions, code 0 advances 10. Only three code prefixes fit
	// in a single lookahead: the fourth must come from a fresh word.
	clear(header[last+5 : last+21])
	header[last+16] = 2
	header[last+21], header[last+22] = 0x9a, 0xfa
	block := []byte{0, 0x18, 0, 0, 0x60, 0, 1, 0x80, 0, 2, 0}
	long := append(bytes.Clone(header), bytes.Repeat(block, 36180)...)
	long = append(long, 0xff, 0xd9)
	check(long, "")
	long[len(long)-4] |= 4 // code 1 would consume 64 slots in a 58-slot band
	check(long, "fourth prefix outside the lookahead")
}

func TestProgressiveNarrowBandBoundary(t *testing.T) {
	// Five 0+100 coefficients fill the first block. The next 1000 ends
	// the empty second block, even when a prefix starts partway through.
	checkProgressiveBandPair(t, 1, 5, 3, []byte{0x44, 0x44, 0x48}, 5)
}

func TestProgressiveWideBandBoundary(t *testing.T) {
	// 01 sets one coefficient; 1000 ends a block. The first six
	// coefficients fit a 12-bit prefix. The next prefix sets two more
	// before EOB. The second EOB must stay with the empty second block.
	t.Run("end in second prefix", func(t *testing.T) {
		checkProgressiveBandPair(t, 6, 63, 1, []byte{0x55, 0x55, 0x88}, 8)
	})
	t.Run("full block", func(t *testing.T) {
		// All 58 positions are set. The only EOB belongs to block two.
		pair := append(bytes.Repeat([]byte{0x55}, 14), 0x58)
		checkProgressiveBandPair(t, 6, 63, 1, pair, 58)
	})
}

func checkProgressiveBandPair(t *testing.T, first, last, size byte, pair []byte, occupied int) {
	t.Helper()
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	replaceScan := func(start, end, precision byte, table, entropy []byte) {
		t.Helper()
		sos := []byte{0xff, 0xda, 0, 8, 1, 1, 0, start, end, precision}
		at := bytes.Index(data, sos)
		if at < 23 || !bytes.Equal(data[at-23:at-19], []byte{0xff, 0xc4, 0, 21}) {
			t.Fatal("unexpected scan layout")
		}
		scan := append(table, sos...)
		scan = append(scan, entropy...)
		data = slices.Replace(data, at-23, at+len(sos)+5, scan...)
	}
	initial := []byte{0xff, 0xc4, 0, 21, 0x10, 1, 0, 0, 1}
	initial = append(initial, make([]byte, 12)...)
	replaceScan(first, last, 2, append(initial, size, 0), bytes.Repeat(pair, blocks/2))
	// An all-zero code and one zero bit end two blocks. Pick the code
	// length so the correction bits for the pair end on a byte boundary.
	codeBits := 8 - (occupied+1)%8
	pairBytes := (codeBits + 1 + occupied) / 8
	for _, precision := range []byte{0x21, 0x10} {
		table := append([]byte{0xff, 0xc4, 0, 20, 0x10}, make([]byte, 16)...)
		table[4+codeBits] = 1
		replaceScan(1, 63, precision, append(table, 0x10), make([]byte, pairBytes*(blocks/2)))
	}
	decode := func(size int) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, cfg.Width/8, cfg.Height/8, DecodeOptions{Size: uint64(size)})
	}
	want, err := decode(0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(len(data))
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("changed band boundary: %v", err)
	}
	data = slices.Delete(data, len(data)-4, len(data)-3)
	if got, err := decode(len(data)); err == nil || got != nil {
		t.Fatal("accepted missing correction bits")
	}
}

func TestProgressiveRefinementBlockBoundary(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// All earlier AC scans transmit zeros. Replace the final refinement:
	// 0 = new coefficient, 10 = EOB, 11000000 = ZRL. Every first block
	// fills exactly 63 slots (16 zeros, then 47 positive coefficients).
	// The EOB in the last byte belongs to the next, empty block.
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	if last < 0 {
		t.Fatal("missing refinement table")
	}
	header := []byte{0xff, 0xc4, 0, 22, 0x10, 1, 1, 0, 0, 0, 0, 0, 1}
	header = append(header, make([]byte, 8)...)
	header = append(header, 1, 0, 0xf0, 0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x10)
	pair := append([]byte{0xc0}, bytes.Repeat([]byte{0x55}, 11)...)
	pair = append(pair, 0x56)
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	data = append(data[:last], header...)
	data = append(data, bytes.Repeat(pair, blocks/2)...)
	data = append(data, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func(src []byte) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(src), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(src))})
	}
	got, err := decode(data)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("changed block boundary: %v", err)
	}
	data[len(data)-3] = 0x55 // replace the final EOB with one more coefficient
	if img, err := decode(data); err == nil || img != nil {
		t.Fatal("accepted unterminated final block")
	}
}

func TestProgressiveRefinementRunCorrections(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The first refinement creates eight coefficients per block:
	// 0 + sign, repeated eight times, then 10000000 for EOB.
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	first := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x21})
	if first < 23 || blocks != 32767+14421 {
		t.Fatal("unexpected refinement layout")
	}
	header := bytes.Clone(data[:first+10])
	table := header[first-23 : first]
	table[6], table[12], table[21], table[22] = 0, 1, 1, 0
	input := append(header, bytes.Repeat([]byte{0x55, 0x55, 0x80}, blocks)...)
	// Preserve the DC and chroma scans. The last refinement's EOB
	// runs can only consume a correction byte once the preceding
	// refinement has completed the corresponding block.
	input = append(input, data[first+15:len(data)-4]...)
	input = append(input, make([]byte, 32767)...)
	input = append(input, 0x61, 0x54)
	input = append(input, make([]byte, 14421)...)
	input[len(input)-1] = 3 // two padding bits
	input = append(input, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func(p []byte) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(p), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(p))})
	}
	got, err := decode(input)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("rejected valid correction bytes: %v", err)
	}
	bad := slices.Delete(input, len(input)-4, len(input)-3)
	if got, err := decode(bad); got != nil || err == nil {
		t.Fatal("accepted a missing correction byte")
	}
}

func TestProgressiveRefinementDistantSlots(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	first := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x21})
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	if first < 23 || last < first+15 || last+33 > len(data) {
		t.Fatal("unexpected refinement layout")
	}
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	// 0 = next vacancy, 10 = seventh vacancy, 1100 = ZRL, 1101 = EOB.
	// Four pairs of 01 101 set slots 1, 8, 9, 16, 17, 24, 25 and 32.
	// The ZRL skips slots 33..48 without creating a ninth coefficient
	// to correct in the next scan. Two 28-bit blocks fit in seven bytes.
	header := []byte{0xff, 0xc4, 0, 23, 0x10, 1, 1, 0, 2}
	header = append(header, make([]byte, 12)...)
	header = append(header, 1, 0x61, 0xf0, 0)
	input := append(bytes.Clone(data[:first-23]), header...)
	input = append(input, data[first:first+10]...)
	input = append(input, bytes.Repeat([]byte{0x6b, 0x5a, 0xdc, 0xd6, 0xb5, 0xad, 0xcd}, blocks/2)...)
	input = append(input, data[first+15:last]...)
	// Each ZRL (0) skips 16 vacancies, consuming 5, 3 and 0
	// correction bits respectively. 1000 + sign fills slot 63.
	table := bytes.Clone(data[last : last+23])
	table[6], table[8], table[21], table[22] = 0, 1, 0xf0, 0x61
	finalSymbol := len(input) + 22
	input = append(input, table...)
	input = append(input, data[last+23:last+33]...)
	input = append(input, bytes.Repeat([]byte{0x7d, 0xd1}, blocks)...)
	input = append(input, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func() (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(input))})
	}
	got, err := decode()
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("rejected valid slot sequence: %v", err)
	}
	input[finalSymbol] = 0x71 // eighth vacancy would be slot 64
	if got, err := decode(); got != nil || err == nil {
		t.Fatal("accepted insertion past the last slot")
	}
}

func TestProgressiveRefinementDamage(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Initial AC scans and their refinements all contain the same two
	// EOB runs. Preserve later scans, including the DC refinement.
	for _, scan := range [][]byte{
		{1, 0, 1, 5, 2}, {3, 1, 1, 63, 1}, {2, 1, 1, 63, 1}, {1, 0, 6, 63, 2},
		{1, 0, 1, 63, 0x21}, {3, 1, 1, 63, 0x10}, {2, 1, 1, 63, 0x10}, {1, 0, 1, 63, 0x10},
	} {
		start := bytes.Index(data, append([]byte{0xff, 0xda, 0, 8, 1}, scan...))
		if start < 0 || data[start+13] != 0x61 {
			t.Fatal("missing fixture scan")
		}
		for _, damage := range []string{"excess run", "missing bits", "invalid code", "extra byte"} {
			bad := bytes.Clone(data)
			switch damage {
			case "excess run":
				bad[start+13]++
			case "missing bits":
				bad = append(bad[:start+14], bad[start+15:]...)
			case "invalid code":
				bad[start+10] = 0xc0 // 11 has no corresponding symbol.
			case "extra byte":
				bad = slices.Insert(bad, start+15, 0)
			}
			opts := DecodeOptions{Size: uint64(len(bad))}
			for _, scale := range []int{8, 2} {
				if scale != 8 && scan[4] < 16 {
					continue // Larger IDCTs use libjpeg for the initial AC scans.
				}
				if got, err := TranscodeJPEG(bytes.NewReader(bad), cfg, cfg.Width/scale, cfg.Height/scale, 80, opts); got != nil || err == nil {
					t.Errorf("accepted %s in scan %x at 1/%d", damage, scan, scale)
				}
			}
		}
	}
}
