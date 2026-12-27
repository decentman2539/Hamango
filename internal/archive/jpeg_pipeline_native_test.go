//go:build nativeimages

package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"slices"
	"testing"
	"testing/iotest"
	"time"
)

type jpegScanTail struct {
	ready <-chan struct{}
	err   error
}

func (tail jpegScanTail) Read(p []byte) (int, error) {
	select {
	case <-tail.ready:
	case <-time.After(3 * time.Second):
		return 0, errors.New("JPEG worker never saw the first scan chunk")
	}
	if tail.err == context.Canceled {
		return 0, tail.err
	}
	clear(p)
	return len(p), tail.err // ZIP may return a checksum error with the last bytes.
}

func TestJPEGReadPipeline(t *testing.T) {
	// The tail waits for the worker. The worker stays busy until stop,
	// so further notifications must not hold up the ZIP reader.
	const part = 512 << 10
	first := bytes.Repeat([]byte{0xa5}, part)
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		ready, stop, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
		dst := make([]byte, 3*part+17)
		if fail == zip.ErrChecksum {
			dst = dst[:2*part]
		}
		in := &thumbnailInput{
			Reader: io.MultiReader(bytes.NewReader(first), io.LimitReader(jpegScanTail{ready, fail}, int64(len(dst)-part))),
			wide:   true,
			opts:   DecodeOptions{Size: uint64(len(dst))},
		}
		n := in.readPipeline(dst, func(end int) bool {
			if end != part || !bytes.Equal(dst[:end], first) {
				t.Errorf("published incomplete JPEG input at %d", end)
			}
			close(ready)
			<-stop
			close(joined)
			return false
		}, func() { close(stop) })
		select {
		case <-joined:
		default:
			t.Fatal("released JPEG scan buffer before joining its worker")
		}
		want := len(dst)
		if fail == context.Canceled {
			want = part
		}
		if err := in.result(n == len(dst)); n != want || !errors.Is(err, fail) {
			t.Fatalf("read %d, %v; want %d, %v", n, err, want, fail)
		}
	}
}

func TestJPEGReadPipelineReclaimsWorker(t *testing.T) {
	// Simulate a reader arriving after the first notification. The
	// verifier is still using the published prefix when the reader queues.
	const part = 512 << 10
	ready, stop, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
	dst := make([]byte, 5<<20)
	in := &thumbnailInput{Reader: io.MultiReader(bytes.NewReader(dst[:part]), jpegScanTail{ready, nil})}
	in.opts.HasReadWorker = func() bool { return in.readBytes <= part }
	n := in.readPipeline(dst, func(int) bool {
		close(ready)
		<-stop
		close(joined)
		return false
	}, func() { close(stop) })
	if n <= part || n > 2<<20 || in.readBytes != uint64(n) {
		t.Fatalf("read %d bytes before yielding a busy JPEG worker", n)
	}
	select {
	case <-joined:
	default:
		t.Fatal("reclaimed a slot still checking JPEG scans")
	}
}

func TestProgressiveCoverYieldsDuringRead(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Padding after EOI is part of the ZIP entry. A complete image at
	// the start must not hide a short read or checksum error in the tail.
	data = append(data, make([]byte, 5<<20)...)
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		src := bytes.NewReader(data)
		var input io.Reader = src
		if fail != nil {
			input = io.MultiReader(io.LimitReader(src, 3<<20), iotest.ErrReader(fail))
		}
		yielded := false
		opts := DecodeOptions{Size: uint64(len(data)), RowThreads: func(parallel bool) int {
			if yielded {
				t.Error("requested a worker after yielding it")
			}
			if parallel && src.Len() > 0 && src.Len() < len(data) {
				yielded = true
			}
			return 1
		}}
		opts.HasReadWorker = func() bool { return src.Len() > len(data)-(1<<20) }
		got, err := DecodeThumbnail(input, "jpeg", cfg, w, h, opts)
		if !yielded {
			t.Fatal("a waiting reader could not take the idle worker during a large ZIP read")
		}
		if fail != nil {
			if got != nil || !errors.Is(err, fail) {
				t.Fatalf("expected %v without pixels, got %v", fail, err)
			}
		} else if err != nil || src.Len() != 0 || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("cover after yielding: %d unread bytes, %v", src.Len(), err)
		}
	}
	// Wider reductions used to need the second slot for the caller's
	// resize. Let the smaller cover yield first, but still renegotiate
	// before starting luma when the wide box is now handled in rows.
	src := bytes.NewReader(data)
	checked := false
	opts := DecodeOptions{Size: uint64(len(data)), JPEGBox: true, RowThreads: func(parallel bool) int {
		if src.Len() != 0 {
			t.Error("renegotiated a slot before reading the whole wide cover")
		}
		if parallel {
			checked = true
		}
		return 1
	}}
	opts.HasReadWorker = func() bool { return false }
	got, err := DecodeThumbnail(src, "jpeg", cfg, 67, 59, opts)
	if err != nil || !checked || got.Bounds().Size() != image.Pt(67, 59) {
		t.Fatalf("wide cover did not check for a waiting reader before luma: %v", err)
	}
	// A slot available during input can still be reclaimed before luma.
	opts.HasReadWorker = func() bool { return true }
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		src.Reset(data)
		checked = false
		var input io.Reader = src
		if fail == context.Canceled {
			input = io.LimitReader(src, 3<<20)
		}
		if fail != nil {
			input = io.MultiReader(input, iotest.ErrReader(fail))
		}
		img, err := DecodeThumbnail(input, "jpeg", cfg, 67, 59, opts)
		if fail != nil {
			if img != nil || !errors.Is(err, fail) {
				t.Fatalf("wide cover lost %v: %v", fail, err)
			}
		} else if err != nil || !checked || !bytes.Equal(img.(*image.RGBA).Pix, got.(*image.RGBA).Pix) {
			t.Fatalf("wide cover changed after sharing the read: %v", err)
		}
	}
}

func TestSubsampledProgressiveWorkers(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	// Preserve the scan headers and EOI. Either thread can be the one
	// decoding an initial luma band when it encounters a short input.
	var damaged [][]byte
	for _, band := range [][2]byte{{1, 5}, {6, 63}} {
		start := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, band[0], band[1], 2})
		if start < 0 {
			t.Fatal("missing initial luma band")
		}
		n := bytes.Index(data[start:], []byte{0xff, 0xc4})
		if n < 32 {
			t.Fatal("short initial luma band")
		}
		damaged = append(damaged, slices.Delete(bytes.Clone(data), start+n-16, start+n))
	}
	checkProgressiveWorkers(t, data, true, damaged...)

	// Exercise the range table for 1x1 luma and the intermediate
	// rounding and saturation of the two chroma 2x2 transforms.
	for _, id := range []byte{0, 1} {
		start := bytes.Index(data, []byte{0xff, 0xdb, 0, 67, id})
		if start < 0 || start+69 > len(data) {
			t.Fatal("missing quantization table")
		}
		for i := start + 5; i < start+69; i++ {
			data[i] = 255
		}
		checkProgressiveWorkers(t, data, true)
	}
}

func TestSubsampledProgressiveBands(t *testing.T) {
	// A full DC scan, then two disjoint bands per component. Both image
	// edges fall halfway through the last reduced MCU.
	const w, h = 1655, 1527
	const mcus = ((w + 15) / 16) * ((h + 15) / 16)
	data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	data = append(data, bytes.Repeat([]byte{32}, 64)...)
	data = append(data, 0xff, 0xc2, 0, 17, 8, h>>8, h&255, w>>8, w&255, 3, 1, 0x22, 0, 2, 0x11, 0, 3, 0x11, 0)
	data = append(data, 0xff, 0xc4, 0, 20, 0, 1)
	data = append(data, make([]byte, 15)...)
	data = append(data, 1, 0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0)
	// A one-bit DC amplitude: +1 in each block of the first MCU,
	// -1 in each block of the second. Predictors return to zero.
	data = append(data, bytes.Repeat([]byte{0x55, 0x50, 0}, mcus/2)...)
	data = append(data, 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	data = append(data, make([]byte, 14)...)
	data = append(data, 1, 0)
	var ends []int
	for _, component := range []byte{2, 3, 1} {
		blocks := mcus
		if component == 1 {
			// Non-interleaved AC scans omit the padded Y blocks.
			blocks = ((w + 7) / 8) * ((h + 7) / 8)
		}
		// Transmit the high band first. 0010 = -1, EOB; 0110 = +1, EOB.
		for _, band := range [][3]byte{{6, 63, 0x22}, {1, 5, 0x66}} {
			data = append(data, 0xff, 0xda, 0, 8, 1, component, 0, band[0], band[1], 0)
			data = append(data, bytes.Repeat([]byte{band[2]}, blocks/2)...)
			if blocks%2 != 0 {
				data = append(data, band[2]|0x0f)
			}
			if component == 2 {
				ends = append(ends, len(data))
			}
		}
	}
	data = append(data, 0xff, 0xd9)
	var damaged [][]byte
	for _, end := range ends {
		damaged = append(damaged, slices.Delete(bytes.Clone(data), end-8, end))
	}
	checkProgressiveWorkers(t, data, true, damaged...)
}

func TestProgressiveChromaPair(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := TranscodeJPEG(bytes.NewReader(data), cfg, w, h, 85, DecodeOptions{})
	if err != nil || len(want) == 0 {
		t.Fatalf("full-frame reference: %v", err)
	}
	transcode := func(src []byte) ([]byte, error) {
		return TranscodeJPEG(bytes.NewReader(src), cfg, w, h, 85, DecodeOptions{Size: uint64(len(src))})
	}
	if got, err := transcode(data); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("changed subsampled chroma: %v", err)
	}
	var flat []byte
	var tails []int
	offset := 0
	// The initial and final AC scans are separated by other components
	// and a DC refinement. Preserve all markers and damage only one scan.
	for _, component := range []byte{2, 3} {
		for _, bits := range []byte{1, 0x10} {
			start := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, component, 1, 1, 63, bits})
			if start < 0 {
				t.Fatal("missing chroma scan")
			}
			length := bytes.Index(data[start:], []byte{0xff, 0xc4})
			if length < 20 {
				t.Fatal("missing next table")
			}
			end := start + length
			if component == 3 {
				// Replace both Cr scans with one EOB run per scan.
				// Code 0, 13 extra bits: 8192 + 999 = 101 * 91 blocks.
				table := bytes.LastIndex(data[:start], []byte{0xff, 0xc4})
				if table < offset {
					t.Fatal("missing Cr table")
				}
				flat = append(flat, data[offset:table]...)
				flat = append(flat, 0xff, 0xc4, 0, 20, 0x11, 1)
				flat = append(flat, make([]byte, 15)...)
				flat = append(flat, 0xd0)
				flat = append(flat, data[start:start+10]...)
				flat = append(flat, 0x0f, 0x9f)
				tails = append(tails, len(flat)-1)
				offset = end
			}
			for _, bad := range [][]byte{
				slices.Delete(bytes.Clone(data), end-8, end),
				slices.Insert(bytes.Clone(data), end, 0),
				slices.Insert(bytes.Clone(data), end, 0xff, 0),
			} {
				if got, err := transcode(bad); got != nil || err == nil {
					t.Errorf("accepted chroma %d Ah/Al %02x with %+d bytes", component, bits, len(bad)-len(data))
				}
			}
		}
	}
	flat = append(flat, data[offset:]...)
	want, err = TranscodeJPEG(bytes.NewReader(flat), cfg, w, h, 85, DecodeOptions{})
	if err != nil || len(want) == 0 {
		t.Fatalf("long EOB reference: %v", err)
	}
	if got, err := transcode(flat); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("changed long EOB output: %v", err)
	}
	for _, tail := range tails {
		for _, last := range []byte{0x9b, 0xa3} { // one block short or long
			bad := bytes.Clone(flat)
			bad[tail] = last
			if got, err := transcode(bad); got != nil || err == nil {
				t.Errorf("accepted incorrect EOB length at byte %d: %02x", tail, last)
			}
		}
	}
}

func TestProgressiveCoverWorkers444(t *testing.T) {
	checkProgressiveWorkers(t, progressiveBands(2816, 5), false)
}

func TestProgressiveGrayCoverWorkers(t *testing.T) {
	// Keep each entry between 1 and 2 MiB so the sole negotiation
	// comes from the scan group rather than a partial ZIP read.
	t.Run("full", func(t *testing.T) { checkProgressiveWorkers(t, progressiveBands(2240, 3), false) })
	t.Run("refined", func(t *testing.T) { checkProgressiveWorkers(t, progressiveBands(1920, 6), false) })
}

// Use sides divisible by 64 so the scans end on whole bytes.
// Gray has three or six scans, 4:4:4 has five, seven or ten.
// Six and ten add one DC and two Y refinements.
func progressiveBands(side, scans int) []byte {
	gray := scans == 3 || scans == 6
	var dcLow, yLow byte
	if scans == 6 || scans == 10 {
		dcLow, yLow = 1, 2
	}
	blocks := side * side / 64
	data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	data = append(data, bytes.Repeat([]byte{1}, 64)...)
	data[7] = 16 // Make a single DC refinement bit visible after rounding.
	hi, lo := byte(side>>8), byte(side)
	frame := []byte{1, 17, 0, 2, 17, 0, 3, 17, 0}
	dc := []byte{1, 0, 2, 0, 3, 0}
	ac := []byte{2, 3, 1}
	lowBits := []byte{0x54, 0x69, 0x9a}
	if gray {
		frame, dc, ac, lowBits = frame[:3], dc[:2], ac[2:], lowBits[:1]
	}
	n := byte(len(ac))
	data = append(data, 0xff, 0xc2, 0, 8+3*n, 8, hi, lo, hi, lo, n)
	data = append(data, frame...)
	data = append(data, 0xff, 0xc4, 0, 20, 0, 1)
	data = append(data, make([]byte, 16)...)
	appendDC := func(bits byte) {
		data = append(data, 0xff, 0xda, 0, 6+2*n, n)
		data = append(data, dc...)
		data = append(data, 0, 0, bits)
	}
	appendDC(dcLow)
	data = append(data, make([]byte, int(n)*blocks/8)...)
	// AC: 0 followed by 1 encodes +1, 10 is EOB.
	data = append(data, 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	data = append(data, make([]byte, 14)...)
	data = append(data, 1, 0)
	splitChroma := scans != 5
	for _, comp := range ac {
		end := byte(63)
		if comp == 1 || splitChroma {
			end = 5
		}
		var low byte
		if comp == 1 {
			low = yLow
		}
		data = append(data, 0xff, 0xda, 0, 8, 1, comp, 0, 1, end, low)
		data = append(data, bytes.Repeat([]byte{0xaa}, blocks/4)...)
		if comp != 1 && splitChroma {
			data = append(data, 0xff, 0xda, 0, 8, 1, comp, 0, 6, 63, 0)
			data = append(data, bytes.Repeat([]byte{0xaa}, blocks/4)...)
		}
	}
	data = append(data, 0xff, 0xda, 0, 8, 1, 1, 0, 6, 63, yLow)
	data = append(data, bytes.Repeat([]byte{0x55}, blocks*58/4)...)
	if dcLow != 0 {
		appendDC(0x10)
		data = append(data, bytes.Repeat(lowBits, blocks/8)...)
		// EOB (10) plus 58 correction bits per block: two blocks in 15 bytes.
		pair := [15]byte{0: 0x80, 7: 0x08}
		for _, bits := range []byte{0x21, 0x10} {
			data = append(data, 0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, bits)
			data = append(data, bytes.Repeat(pair[:], blocks/2)...)
		}
	}
	return append(data, 0xff, 0xd9)
}

func TestProgressiveCoverRead444(t *testing.T) {
	// Exercise the input pipeline before checking the remaining entropy.
	t.Run("full", func(t *testing.T) { checkCoverRead444(t, 4352, 7) })
	t.Run("refined", func(t *testing.T) { checkCoverRead444(t, 3072, 10) })
}

func checkCoverRead444(t *testing.T, side, scans int) {
	data := progressiveBands(side, scans)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	decode := func(b []byte, opts DecodeOptions) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(b), "jpeg", cfg, side/8, side/8, opts)
	}
	want, err := decode(data, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ends := []int{len(data) - 2}
	if scans == 10 {
		for _, bits := range []byte{0x21, 0x10} {
			ends = append(ends, bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, bits}))
		}
	}
	dcEnd := bytes.LastIndex(data, []byte{0xff, 0xc4})
	shortDC := slices.Delete(bytes.Clone(data), dcEnd-1, dcEnd)
	extraDC := slices.Insert(bytes.Clone(data), dcEnd, 0)
	for _, slots := range []int{1, 2} {
		shared := false
		opts := DecodeOptions{
			Size: uint64(len(data)),
			HasReadWorker: func() bool {
				shared = true
				return true
			},
			RowThreads: func(bool) int { return slots },
		}
		got, err := decode(data, opts)
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("%d worker(s) after input: inconsistent cover, error %v", slots, err)
		}
		for _, end := range ends {
			bad := slices.Delete(bytes.Clone(data), end-1, end)
			opts.Size = uint64(len(bad))
			if img, err := decode(bad, opts); err == nil || img != nil {
				t.Fatalf("%d worker(s): accepted short scan at byte %d", slots, end)
			}
		}
		// Builds with the input pipeline decode the interleaved DC
		// directly. libjpeg alone can discard whole bytes before a DHT.
		if shared {
			for _, b := range [][]byte{shortDC, extraDC} {
				opts.Size = uint64(len(b))
				if img, err := decode(b, opts); err == nil || img != nil {
					t.Errorf("%d worker(s): accepted DC scan length change %+d", slots, len(b)-len(data))
				}
			}
		}
	}
}

func checkProgressiveWorkers(t *testing.T, data []byte, preview bool, damaged ...[]byte) {
	t.Helper()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Leave the directory and EOI intact. Damage a scan on each side
	// of the join: the last luminance band and the first DC scan.
	first := bytes.Index(data, []byte{0xff, 0xda})
	if first < 0 {
		t.Fatal("missing first scan")
	}
	end := bytes.Index(data[first:], []byte{0xff, 0xc4})
	if end < 16 {
		t.Fatal("short DC scan")
	}
	shortDC := slices.Delete(bytes.Clone(data), first+end-16, first+end)
	shortAC := append(bytes.Clone(data[:len(data)-10]), 0xff, 0xd9)
	damaged = append(damaged, shortAC, shortDC)
	for _, slots := range []int{1, 2} {
		calls := 0
		var pending *JPEGCheck
		opts := DecodeOptions{Size: uint64(len(data)), RowThreads: func(parallel bool) int {
			if parallel {
				calls++
				return slots
			}
			return 1
		}}
		if preview {
			opts.Deferred = &pending
		}
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		if err != nil || calls != 1 || pending != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("%d worker(s): negotiation %d, pending %v, error %v", slots, calls, pending != nil, err)
		}
		for _, bad := range damaged {
			calls = 0
			opts.Size = uint64(len(bad))
			if img, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, w, h, opts); calls != 1 || err == nil || img != nil || pending != nil {
				t.Fatalf("%d worker(s): damaged scan (%d bytes), negotiation %d, error %v", slots, len(bad), calls, err)
			}
		}
		opts.Size = uint64(len(data))
		src := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
		if img, err := DecodeThumbnail(src, "jpeg", cfg, w, h, opts); !errors.Is(err, zip.ErrChecksum) || img != nil || pending != nil {
			t.Fatalf("%d worker(s): lost trailing checksum error: %v", slots, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		opts.Context = ctx
		opts.RowThreads = func(bool) int { cancel(); return slots }
		img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		cancel()
		if !errors.Is(err, context.Canceled) || img != nil || pending != nil {
			t.Fatalf("%d worker(s): lost cancellation: %v", slots, err)
		}
	}
}

func TestJPEGPreviewWorkers(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		knownSize, syncOnly, deferred bool
		early                         bool
		releases                      int
	}{
		{name: "blocks-420-sequential.jpg", knownSize: true, releases: 1},
		{name: "refine-444.jpg", knownSize: true, early: true, releases: 1},
		{name: "refine-444.jpg"}, // full-frame fallback
		{name: "bands-444.jpg", knownSize: true, deferred: true},
		{name: "bands-444.jpg", knownSize: true, syncOnly: true, early: true, releases: 1},
	} {
		data, err := os.ReadFile("testdata/" + tc.name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		releases := 0
		input := bytes.NewReader(data)
		var check *JPEGCheck
		opts := DecodeOptions{RowThreads: func(parallel bool) int {
			if parallel {
				t.Error("JPEG asked for an extra worker")
			}
			if tc.early && input.Len() == 0 {
				t.Errorf("%s: held the second worker while reading the entire synchronous preview", tc.name)
			}
			releases++
			return 1
		}}
		if !tc.syncOnly {
			opts.Deferred = &check
		}
		if tc.knownSize {
			opts.Size = uint64(len(data))
		}
		_, err = DecodeThumbnail(input, "jpeg", cfg, cfg.Width/8, cfg.Height/8, opts)
		if check != nil {
			check.Close()
		}
		if err != nil || (check != nil) != tc.deferred || releases != tc.releases {
			t.Errorf("%+v: released %d, pending %t: %v", tc, releases, check != nil, err)
		}
	}
}
