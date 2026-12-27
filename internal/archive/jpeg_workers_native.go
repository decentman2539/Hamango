//go:build nativeimages

package archive

/*
#include <stdint.h>
#include <stddef.h>
int mgCheckLuma(void *ptr, uintptr_t input);
int mgProbeJPEG(void *probe, size_t end);
void mgStopProbe(void *probe);
*/
import "C"

import (
	"context"
	"io"
	"runtime/cgo"
	"unsafe"
)

// The read-ahead probe and the luma decoder use the same second slot
// in sequence. The reader owns the budget; archive owns both lifetimes.
// A slot kept for a later resize cannot be returned by the codec.
//
//export mgJPEGSingleThread
func mgJPEGSingleThread(input C.uintptr_t) {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if !in.resize && in.opts.RowThreads != nil {
		in.opts.RowThreads(false)
		in.opts.RowThreads = nil
	}
}

// The decoder owns the scan buffers. Join even after libjpeg unwinds on
// an error, before destroying the C memory pool or returning any pixels.
//
//export mgStartLuma
func mgStartLuma(input C.uintptr_t, ptr unsafe.Pointer) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.RowThreads == nil || in.opts.RowThreads(true) < 2 {
		return 0
	}
	ctx := in.opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, in.stopLuma = context.WithCancel(ctx)
	in.luma = make(chan bool, 1)
	go func() {
		worker := cgo.NewHandle(&thumbnailInput{opts: DecodeOptions{Context: ctx}})
		ok := C.mgCheckLuma(ptr, C.uintptr_t(worker))
		worker.Delete()
		in.luma <- ok != 0
	}()
	return 1
}

//export mgJoinLuma
func mgJoinLuma(input C.uintptr_t, success C.int) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if success == 0 {
		in.stopLuma()
	}
	ok := <-in.luma
	in.stopLuma()
	// The request may have been canceled while waiting for the last
	// batch. Preserve an earlier main-decoder error on the unwind path.
	if success == 0 || mgImageActive(input) == 0 || !ok {
		return 0
	}
	return 1
}

// Called between chunks with no worker running. Once the reader
// takes the second slot back, this decode cannot request it again.
func (in *thumbnailInput) keepReadWorker() bool {
	if in.opts.RowThreads(true) >= 2 {
		return true
	}
	in.opts.RowThreads = nil
	return false
}

//export mgReadPipeline
func mgReadPipeline(input C.uintptr_t, buf *C.uint8_t, size C.size_t, probe unsafe.Pointer) C.size_t {
	r := cgo.Handle(input).Value().(io.Reader)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(size))
	in, ok := r.(*thumbnailInput)
	canShare := ok && in.luma == nil && in.opts.Deferred == nil && in.opts.RowThreads != nil
	if probe != nil && canShare && in.opts.HasReadWorker != nil && in.opts.HasReadWorker() {
		n := in.readPipeline(dst, func(end int) bool {
			return C.mgProbeJPEG(probe, C.size_t(end)) != 0
		}, func() { C.mgStopProbe(probe) })
		if n == len(dst) || in.readErr != nil {
			return C.size_t(n)
		}
		// A page queued during input. The worker has stopped; we can
		// now return its slot and resume reading at the exact offset.
		dst = dst[n:]
		canShare = in.keepReadWorker()
	}
	// Inflating a progressive cover's scan buffer can take tens of
	// milliseconds. Let the smaller covers yield first. A wider
	// reduction still checks for waiting readers at mgStartLuma,
	// even when the codec can now finish the resize in rows.
	const chunk = 2 << 20
	if canShare && !in.wide {
		for len(dst) > chunk {
			n, err := io.ReadFull(in, dst[:chunk])
			dst = dst[n:]
			if err != nil || in.readErr != nil {
				return size - C.size_t(len(dst))
			}
			if !in.keepReadWorker() {
				break
			}
		}
	}
	n, _ := io.ReadFull(r, dst)
	return size - C.size_t(len(dst)-n)
}

// The reader alone advances the ZIP stream. The worker may only read
// dst[:end] and must be gone before C can rewrite or free that buffer.
func (in *thumbnailInput) readPipeline(dst []byte, probe func(int) bool, stop func()) int {
	progress := make(chan int, 1)
	done := make(chan struct{})
	ctx := in.opts.Context
	go func() {
		defer close(done)
		for end := range progress {
			if (ctx != nil && ctx.Err() != nil) || !probe(end) {
				return
			}
		}
	}()
	defer func() {
		stop()
		close(progress)
		<-done
	}()

	const chunk = 512 << 10
	end := 0
	for end < len(dst) {
		n, err := io.ReadFull(in, dst[end:min(end+chunk, len(dst))])
		end += n
		// Drop any stale notification. With only one sender the next
		// send cannot block, even if the worker has already exited.
		select {
		case <-progress:
		default:
		}
		if end == len(dst) || err != nil || in.readErr != nil {
			break
		}
		if !in.wide && !in.opts.HasReadWorker() {
			break
		}
		progress <- end
	}
	return end
}
