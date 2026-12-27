//go:build nativeimages

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <setjmp.h>
#include <jpeglib.h>
#include <jerror.h>
#include <png.h>
#include <lcms2.h>
#include "_cgo_export.h"
#include "jpeg_blocks.h"

// Feed libjpeg from the open page, including for ZIP entries using deflate.
enum { jpeg_chunk = 32768 };
typedef struct {
    struct jpeg_source_mgr src;
    uintptr_t input;
    int fills;
    struct sequential_scan *scan;
    struct row_preview *preview;
    cmsHTRANSFORM cmyk;
    JOCTET buffer[2 * jpeg_chunk];
} jpeg_stream;

typedef struct {
    struct jpeg_error_mgr err;
    jmp_buf jump;
} jpeg_failure;

static void jpeg_fail(j_common_ptr d) {
    longjmp(((jpeg_failure *)d->err)->jump, 1);
}

static void jpeg_message(j_common_ptr d, int level) {
    if (level < 0 && (d->err->msg_code == JWRN_HIT_MARKER ||
                      d->err->msg_code == JWRN_HUFF_BAD_CODE ||
                      d->err->msg_code == JWRN_MUST_RESYNC)) jpeg_fail(d);
}
static void noop(j_decompress_ptr d) {}

static boolean jpeg_fill(j_decompress_ptr d) {
    jpeg_stream *s = (jpeg_stream *)d->src;
    // Keep the first two chunks contiguous for progressive header replay.
    // The first SOS can straddle a refill after long metadata segments.
    JOCTET *dst = s->buffer + (s->fills == 1 ? jpeg_chunk : 0);
    s->fills++;
    s->src.bytes_in_buffer = mgReadImage(s->input, dst, jpeg_chunk);
    if (!s->src.bytes_in_buffer) jpeg_fail((j_common_ptr)d);
    s->src.next_input_byte = dst;
    return TRUE;
}

static inline int clamp_sample(int x) {
    return x < 0 ? 0 : (x > 255 ? 255 : x);
}

// Match libjpeg's fixed-point YCbCr rounding after the 1x1 IDCT.
static inline void ycbcr_rgba(JSAMPROW out, const int sample[3]) {
    int y = sample[0], cb = sample[1]-128, cr = sample[2]-128;
    out[0] = clamp_sample(y + ((91881*cr + 32768) >> 16));
    out[1] = clamp_sample(y + ((-22554*cb - 46802*cr + 32768) >> 16));
    out[2] = clamp_sample(y + ((116130*cb + 32768) >> 16));
    out[3] = 255;
}

#include "jpeg_rows.h"

static void jpeg_skip(j_decompress_ptr d, long n) {
    if (n <= 0) return;
    while ((size_t)n > d->src->bytes_in_buffer) {
        n -= d->src->bytes_in_buffer;
        jpeg_fill(d);
    }
    d->src->next_input_byte += n;
    d->src->bytes_in_buffer -= n;
}

#include "jpeg_sequential.h"

static void start_jpeg(j_decompress_ptr d, jpeg_stream *s) {
    jpeg_create_decompress(d);
    s->src.init_source = noop;
    s->src.term_source = noop;
    s->src.fill_input_buffer = jpeg_fill;
    s->src.skip_input_data = jpeg_skip;
    s->src.resync_to_restart = jpeg_resync_to_restart;
    d->src = &s->src;
    jpeg_read_header(d, TRUE);
}

static int read_dimensions(j_decompress_ptr d, uintptr_t input, int *w, int *h) {
    jpeg_failure failure;
    d->err = jpeg_std_error(&failure.err);
    failure.err.error_exit = jpeg_fail;
    failure.err.emit_message = jpeg_message;
    if (setjmp(failure.jump)) return 0;
    jpeg_stream s = {.input = input};
    start_jpeg(d, &s);
    if (d->num_components != 3 || d->data_precision != 8) return 0;
    *w = d->image_width;
    *h = d->image_height;
    return 1;
}

int mgJPEGDimensions(uintptr_t input, int *w, int *h) {
    struct jpeg_decompress_struct d = {0};
    int ok = read_dimensions(&d, input, w, h);
    jpeg_destroy_decompress(&d);
    return ok;
}

static int read_rgba(j_decompress_ptr d, JSAMPROW row) {
    jpeg_stream *stream = (jpeg_stream *)d->src;
#ifdef JPEG_ROW_PREVIEW
    if (stream->preview) {
        row_preview *p = stream->preview;
        return p->odd ? read_420(d, p, row) : read_444(d, p, row);
    }
#endif
    if (stream->scan) return sequential_rgba(d, stream->scan, row);
    if (jpeg_read_scanlines(d, &row, 1) != 1) return 0;
    if (d->out_color_space == JCS_CMYK) {
        if (stream->cmyk) {
            cmsDoTransform(stream->cmyk, row, row, d->output_width);
            for (JDIMENSION x = 0; x < d->output_width; ++x) row[x*4+3] = 255;
            return 1;
        }
        // Assume Adobe's inverted channels even without APP14, as Pillow
        // does. Convert before averaging RGB rows.
        for (JDIMENSION x = 0; x < d->output_width; ++x, row += 4) {
            for (int c = 0; c < 3; ++c)
                row[c] = (row[c] * row[3] + 127) / 255;
            row[3] = 255;
        }
    }
    return 1;
}

// Include pixel centers exactly on either boundary, as in imaging.Box.
typedef struct { int first, last; } span;

static span contributors(int dst, double scale, int size) {
    double center = (dst + 0.5) * scale - 0.5;
    int left = (int)center;
    int right = left + 1;
    if (scale > 2) {
        left -= JPEG_BOX_SAMPLES / 2;
        right += JPEG_BOX_SAMPLES / 2;
        if (left < 0) left = 0;
        if (right >= size) right = size-1;
    } else if (right == size) right--;
    while ((center - left) / scale > 0.5) left++;
    while ((right - center) / scale > 0.5) right--;
    return (span){left, right};
}

static boolean output_full(j_compress_ptr c) {
    longjmp(((jpeg_failure *)c->err)->jump, 2);
}

static int bounded_output(uint64_t limit) {
    return limit && limit <= (4u << 20);
}

static void start_encoder(j_compress_ptr c, int w, int h, int quality,
                          uint8_t **output, unsigned long *length, uint64_t limit) {
    jpeg_create_compress(c);
    // Leave one byte for exact fits. Avoid sizing a buffer from an arbitrary
    // archive entry when the limit dwarfs a normal reading image.
    int bounded = bounded_output(limit);
    if (bounded) {
        *length = limit + 1;
        *output = malloc(*length);
        if (!*output) jpeg_fail((j_common_ptr)c);
    }
    jpeg_mem_dest(c, output, length);
    if (bounded) c->dest->empty_output_buffer = output_full;
    c->image_width = w;
    c->image_height = h;
    c->input_components = 4;
    c->in_color_space = JCS_EXT_RGBA;
    jpeg_set_defaults(c);
    jpeg_set_quality(c, quality, TRUE);
    jpeg_start_compress(c, TRUE);
}

// Average four channels at once. memcpy keeps unaligned pixel reads valid.
static inline void average_pixel(uint8_t *out, const uint8_t *a, const uint8_t *b) {
#ifdef __SSE2__
    int x, y;
    memcpy(&x, a, 4);
    memcpy(&y, b, 4);
    int avg = _mm_cvtsi128_si32(_mm_avg_epu8(_mm_cvtsi32_si128(x), _mm_cvtsi32_si128(y)));
    memcpy(out, &avg, 4);
#else
    for (int i = 0; i < 4; ++i) out[i] = (a[i] + b[i] + 1) >> 1;
#endif
}

// With 1..6 opaque samples, imaging.Box's 255/n weights are all exact
// multiples of 1/4. Round once per axis. For n >= 3, multiplying
// by ceil(65536/n) gives exact integer division: the largest rounded sum
// is 1533 and the error before truncation is less than 1/6.
_Static_assert(JPEG_BOX_SAMPLES == 6, "review box rounding");
static inline void reduce_pixel(uint8_t *out, const uint8_t *p, unsigned n) {
    unsigned inv = (65535u+n)/n;
#ifdef __SSE2__
    __m128i sum = _mm_set1_epi16(n/2);
    for (unsigned j = 0; j < n; ++j) {
        int x;
        memcpy(&x, p+j*4, 4);
        sum = _mm_add_epi16(sum, _mm_unpacklo_epi8(_mm_cvtsi32_si128(x), _mm_setzero_si128()));
    }
    sum = _mm_mulhi_epu16(sum, _mm_set1_epi16(inv));
    int result = _mm_cvtsi128_si32(_mm_packus_epi16(sum, sum));
    memcpy(out, &result, 4);
#else
    for (int i = 0; i < 4; ++i) {
        unsigned sum = n/2;
        for (unsigned j = 0; j < n; ++j) sum += p[j*4+i];
        out[i] = (sum*inv) >> 16;
    }
#endif
}

static void reduce_rows(uint8_t *out, JSAMPROW *rows, unsigned n, int length) {
    unsigned inv = (65535u+n)/n;
    int i = 0;
#ifdef __SSE2__
    __m128i factor = _mm_set1_epi16(inv), zero = _mm_setzero_si128();
    for (; i+16 <= length; i += 16) {
        __m128i lo = _mm_set1_epi16(n/2), hi = lo;
        for (unsigned j = 0; j < n; ++j) {
            __m128i v = _mm_loadu_si128((const __m128i *)(rows[j]+i));
            lo = _mm_add_epi16(lo, _mm_unpacklo_epi8(v, zero));
            hi = _mm_add_epi16(hi, _mm_unpackhi_epi8(v, zero));
        }
        __m128i avg = _mm_packus_epi16(_mm_mulhi_epu16(lo, factor), _mm_mulhi_epu16(hi, factor));
        _mm_storeu_si128((__m128i *)(out+i), avg);
    }
#endif
    for (; i < length; ++i) {
        unsigned sum = n/2;
        for (unsigned j = 0; j < n; ++j) sum += rows[j][i];
        out[i] = (sum*inv) >> 16;
    }
}

// Share the boundary row of adjacent boxes without retaining an IDCT frame.
static int resize_jpeg(j_decompress_ptr d, j_compress_ptr c, uint8_t *pixels, int width, int height) {
    int sw = d->output_width, sh = d->output_height;
    if (sw < width || sh < height || sw > JPEG_BOX_SAMPLES*width || sh > JPEG_BOX_SAMPLES*height) return 0;
    j_common_ptr common = (j_common_ptr)d;
    unsigned capacity = sh > 2*height ? JPEG_BOX_SAMPLES : 2;
    JSAMPARRAY rows = d->mem->alloc_sarray(common, JPOOL_IMAGE, sw * 4, capacity+1);
    JSAMPROW input = rows[capacity];
    span *cols = d->mem->alloc_large(common, JPOOL_IMAGE, width * sizeof(span));
    for (int x = 0; x < width; ++x) cols[x] = contributors(x, (double)sw / width, sw);
    for (int y = 0; y < height; ++y) {
        span ys = contributors(y, (double)sh / height, sh);
        while (d->output_scanline <= ys.last) {
            JSAMPROW out = rows[d->output_scanline % capacity];
            if (!read_rgba(d, input)) return 0;
            for (int x = 0; x < width; ++x) {
                const uint8_t *a = input + cols[x].first * 4;
                unsigned n = cols[x].last - cols[x].first + 1;
                if (n <= 2) average_pixel(out + x*4, a, input + cols[x].last * 4);
                else reduce_pixel(out + x*4, a, n);
            }
        }
        JSAMPROW a = rows[ys.first % capacity], b = rows[ys.last % capacity];
        JSAMPROW dst = c ? input : pixels + (size_t)y * width * 4;
        unsigned n = ys.last - ys.first + 1;
        if (n > 2) {
            JSAMPROW window[JPEG_BOX_SAMPLES];
            if (n > capacity) return 0;
            for (unsigned j = 0; j < n; ++j) window[j] = rows[(ys.first+j) % capacity];
            reduce_rows(dst, window, n, width*4);
        } else if (a == b) {
            if (c) dst = a;
            else memcpy(dst, a, width*4);
        } else {
            int i = 0;
#ifdef __SSE2__
            for (; i+16 <= width*4; i += 16) {
                __m128i x = _mm_loadu_si128((const __m128i *)(a+i));
                __m128i z = _mm_loadu_si128((const __m128i *)(b+i));
                _mm_storeu_si128((__m128i *)(dst+i), _mm_avg_epu8(x, z));
            }
#endif
            for (; i < width*4; ++i) dst[i] = (a[i] + b[i] + 1) >> 1;
        }
        if (c && jpeg_write_scanlines(c, &dst, 1) != 1) return 0;
    }
    return 1;
}

static int read_jpeg(struct jpeg_decompress_struct *d, row_scans *scans,
                     uintptr_t input, uint64_t size, uint8_t *pixels,
                     int w, int h, int width, int height, int denom, int rowsOnly,
                     cmsHTRANSFORM *cmyk, j_compress_ptr c, int quality, uint8_t **output, unsigned long *length, uint64_t limit) {
    jpeg_failure failure;
    d->err = jpeg_std_error(&failure.err);
    failure.err.error_exit = jpeg_fail;
    failure.err.emit_message = jpeg_message;
    switch (setjmp(failure.jump)) {
        case 0: break;
        case 2: return 2;
        default: return 0;
    }
    jpeg_stream s = {.input = input};
    start_jpeg(d, &s);
    if (d->image_width != w || d->image_height != h) return 0;
    d->scale_num = 1;
    d->scale_denom = denom;
    d->out_color_space = d->num_components == 4 ? JCS_CMYK : JCS_EXT_RGBA;
    jpeg_calc_output_dimensions(d);
    int sequential = !jpeg_has_multiple_scans(d);
    int64_t cost = (int64_t)w * h * (d->num_components == 4 ? 8 : 6);
    if (compact_blocks(d)) {
        d->mem->request_virt_barray = request_blocks;
        d->mem->access_virt_barray = access_blocks;
        // At most three 10-byte records per 8x8 block, plus the output
        // and scratch rows. Allow one byte per pixel for normal page sizes.
        if (denom == 8) {
            cost = (int64_t)w * h;
        } else {
            // All components are 1x1 sampled. Each block has 10 fixed
            // bytes and at most 63 signed AC values. Initially allow 16
            // per block across the frame, tracking actual row capacities.
            block_store *store = d->client_data;
            size_t blocks = (size_t)((w + 7) / 8) * ((h + 7) / 8) * d->num_components;
            store->input = input;
            store->remaining = blocks * 16 * sizeof(JCOEF);
            store->dense_cost = blocks * (10 + 63 * sizeof(JCOEF));
            cost = blocks * 10 + store->remaining;
        }
    } else if (sequential) {
        // Sequential JPEG streams only need scanlines, never a full
        // coefficient array. Reserve a row workspace and the output.
        cost = (int64_t)w * 128 + (int64_t)width * height * 4 + (1 << 20);
    }
    int rows = prepare_rows(d, scans, &s, size, &cost, c ? 0 : (int64_t)width * height * 4);
    if (rows <= 0) {
        // A progressive page above the frame limit is safe only when
        // prepare_rows validated its scans and reserved row buffers.
        if (rowsOnly && !sequential) {
            mgJPEGFrameLimit(input);
            return 0;
        }
        // Replaying an unterminated scan cannot recover the missing marker.
        if (rows < 0 || !mgReserveJPEG(input, cost)) return 0;
        jpeg_start_decompress(d);
    }
    if (d->output_components != 4) return 0;
    if (d->out_color_space == JCS_CMYK) s.cmyk = *cmyk = mgCMYKTransform(input);
    if (!c && sequential) {
        mgJPEGSingleThread(input);
        s.scan = prepare_sequential(d);
    }
    // Both codecs share this call's error boundary. No encoded bytes
    // escape until the entire input has been validated.
    if (c) {
        c->err = d->err;
        start_encoder(c, width, height, quality, output, length, limit);
    }
    if (d->output_width != width || d->output_height != height) {
        if (!resize_jpeg(d, c, pixels, width, height)) return 0;
    } else {
        if (c) pixels = d->mem->alloc_sarray((j_common_ptr)d, JPOOL_IMAGE, width * 4, 1)[0];
        while (d->output_scanline < d->output_height) {
            if (!read_rgba(d, pixels)) return 0;
            if (c) {
                if (jpeg_write_scanlines(c, &pixels, 1) != 1) return 0;
            } else {
                pixels += width * 4;
            }
        }
    }
    if (rows) {
        if (scans->row != d->total_iMCU_rows || (!s.preview && !jpeg_finish_output(d))) return 0;
        for (int i = 0; i < scans->created; ++i) {
            if (scans->dc[i] || (scans->mask_scans & (1u << i))) continue;
            ac_scan *r = scans->ac[i];
            if (r) {
                if (!ac_complete(r)) return 0;
            } else if (!jpeg_finish_decompress(&scans->later[i])) return 0;
        }
        // jpeg_finish_decompress releases the shared JPOOL_IMAGE. Join
        // before that call, not just before jpeg_destroy_decompress.
        if (scans->parallel) {
            scans->parallel = 0;
            if (!mgJoinLuma(input, 1)) return 0;
        }
    }
    // The direct readers checked all scans and the final marker without
    // starting libjpeg's output pass. mgJPEG destroys its pool on return.
    if (s.scan || s.preview) return d->output_scanline == d->output_height;
    if (!jpeg_finish_decompress(d)) return 0;
    if (c) jpeg_finish_compress(c);
    return 1;
}

unsigned long mgJPEG(uintptr_t input, uint64_t size, uint8_t *pixels, int w, int h, int width, int height,
                     int denom, int rowsOnly, int quality, uint8_t **output, uint64_t limit, void **pending) {
    struct jpeg_decompress_struct d = {0};
    struct jpeg_compress_struct c = {0};
    block_store store = {0};
    row_scans scans = {.may_defer = pending != NULL};
    d.client_data = &store;
    unsigned long length = 1;
    cmsHTRANSFORM cmyk = NULL;
    int ok = read_jpeg(&d, &scans, input, size, pixels, w, h, width, height, denom, rowsOnly,
                       &cmyk, output ? &c : NULL, quality, output, &length, limit);
    if (scans.parallel) mgJoinLuma(input, 0); // early return or longjmp
#ifdef JPEG_ROW_PREVIEW
    close_luma_queue(&scans.groups[0]);
#endif
    if (cmyk) cmsDeleteTransform(cmyk);
    if (output) {
        // Only the growing destination can have replaced the output pointer.
        if (!ok && *output && !bounded_output(limit)) c.dest->term_destination(&c);
        jpeg_destroy_compress(&c);
    }
    free_scans(&scans);
    free_blocks(&store);
    jpeg_destroy_decompress(&d);
    if (ok == 1 && scans.pending && scans.pending->count)
        *pending = scans.pending;
    else free(scans.pending);
    if (ok == 2) return (unsigned long)limit + 1;
    return ok ? length : 0;
}

int mgCheckJPEG(void *ptr, uintptr_t input) {
    pending_bands *pending = ptr;
    for (int i = 0; i < pending->count; ++i)
        if (!validate_band(&pending->scans[i], input)) return 0;
    return 1;
}

size_t mgBandOverhead(void) { return sizeof(pending_bands) + 8; }

static int write_jpeg(j_compress_ptr c, uint8_t *pixels, int w, int h, int stride,
                      int quality, uint8_t **output, unsigned long *length) {
    jpeg_failure failure;
    c->err = jpeg_std_error(&failure.err);
    failure.err.error_exit = jpeg_fail;
    if (setjmp(failure.jump)) {
        // jpeg_mem_dest may have grown the buffer since it last set *output.
        if (*output) c->dest->term_destination(c);
        return 0;
    }
    start_encoder(c, w, h, quality, output, length, 0);
    while (c->next_scanline < c->image_height) {
        JSAMPROW row = pixels + (size_t)c->next_scanline * stride;
        jpeg_write_scanlines(c, &row, 1);
    }
    jpeg_finish_compress(c);
    return 1;
}

unsigned long mgEncodeJPEG(uint8_t *pixels, int w, int h, int stride, int quality, uint8_t **output) {
    struct jpeg_compress_struct c = {0};
    unsigned long length = 0;
    int ok = write_jpeg(&c, pixels, w, h, stride, quality, output, &length);
    jpeg_destroy_compress(&c);
    return ok ? length : 0;
}

static void png_fail(png_structp p, png_const_charp message) {
    png_longjmp(p, 1);
}

static void silent_png(png_structp p, png_const_charp message) {}

static void png_input(png_structp p, png_bytep bytes, size_t n) {
    uintptr_t input = *(uintptr_t *)png_get_io_ptr(p);
    if (mgReadImage(input, bytes, n) != n) png_error(p, "incomplete image");
}

// Opaque rows sum raw samples. Only transparent pages need premultiplication.
typedef struct {
    uint64_t red, green, blue, alpha;
    int end;
} box;

static int read_png(png_structp p, png_infop info, uintptr_t input, uint8_t *pixels,
                    int w, int h, int width, int height, int interlaced, uint8_t *row, box *sums) {
    if (setjmp(png_jmpbuf(p))) return 0;
    png_set_read_fn(p, &input, png_input);
    png_set_user_limits(p, w, h);
    // Only the five chunks needed for pixels, including PLTE and tRNS.
    // In particular, do not inflate text or color profiles for a thumbnail.
    png_set_keep_unknown_chunks(p, PNG_HANDLE_CHUNK_NEVER, NULL, -1);
    png_read_info(p, info);
    if (png_get_image_width(p, info) != w || png_get_image_height(p, info) != h ||
        png_get_interlace_type(p, info) != interlaced) return 0;
    png_set_expand(p);
    png_set_strip_16(p);
    png_read_update_info(p, info);
    // If the Adler-32 spans IDATs, libpng can discover a bad checksum
    // after the last pixel and downgrade it to a warning. Reject these
    // rows before publishing a thumbnail, without tightening metadata rules.
    png_set_benign_errors(p, 0);
    int channels = png_get_channels(p, info);
    if (channels < 1 || channels > 4 || png_get_rowbytes(p, info) != w * channels) return 0;
    for (int x = 0; x < width; x++)
        sums[x].end = ((int64_t)(x + 1) * w + width / 2) / width;
    // Read compact Adam7 subimages without expanding them to full frames.
    // Partition each pass at exactly the same box boundaries as normal rows.
    const int passes = interlaced ? PNG_INTERLACE_ADAM7_PASSES : 1;
    int check_after = 0;
    for (int pass = 0; pass < passes; pass++) {
        int sy = interlaced ? PNG_PASS_START_ROW(pass) : 0;
        int dy = interlaced ? PNG_PASS_ROW_OFFSET(pass) : 1;
        int start = interlaced ? PNG_PASS_START_COL(pass) : 0;
        int dx = interlaced ? PNG_PASS_COL_OFFSET(pass) : 1;
        if (start >= w) continue;
        int y0 = 0;
        for (int y = 0; y < height; y++) {
            int y1 = ((int64_t)(y + 1) * h + height / 2) / height;
            box *bins = interlaced ? sums + (size_t)y * width : sums;
            for (; sy < y1; sy += dy) {
                if (check_after <= 0) {
                    if (!mgImageActive(input)) return 0;
                    check_after = 256 * 1024;
                }
                check_after -= w;
                png_read_row(p, row, NULL);
                int sx = start;
                const uint8_t *v = row;
                // A row has at most 1,000,000 samples per channel; only
                // the sums across rows and alpha products need 64 bits.
                if (channels == 1) {
                    for (int x = 0; x < width; x++) {
                        uint32_t gray = 0;
                        for (; sx < sums[x].end; sx += dx) gray += *v++;
                        bins[x].red += gray;
                    }
                } else if (channels == 3) {
                    for (int x = 0; x < width; x++) {
                        uint32_t r = 0, g = 0, b = 0;
                        for (; sx < sums[x].end; sx += dx, v += 3) {
                            r += v[0];
                            g += v[1];
                            b += v[2];
                        }
                        bins[x].red += r;
                        bins[x].green += g;
                        bins[x].blue += b;
                    }
                } else {
                    for (int x = 0; x < width; x++) {
                        box *b = &bins[x];
                        for (; sx < sums[x].end; sx += dx, v += channels) {
                            int a = v[channels - 1];
                            b->alpha += a;
                            b->red += v[0] * a;
                            if (channels >= 3) {
                                b->green += v[1] * a;
                                b->blue += v[2] * a;
                            }
                        }
                    }
                }
            }
            if (pass + 1 < passes) continue;
            int x0 = 0;
            for (int x = 0; x < width; x++) {
                box *b = &bins[x];
                uint64_t area = (uint64_t)(sums[x].end - x0) * (y1 - y0);
                uint64_t count = area * (channels % 2 == 0 ? 255 : 1);
                pixels[0] = (b->red + count / 2) / count;
                pixels[1] = channels < 3 ? pixels[0] : (b->green + count / 2) / count;
                pixels[2] = channels < 3 ? pixels[0] : (b->blue + count / 2) / count;
                pixels[3] = channels % 2 == 0 ? (b->alpha + area / 2) / area : 255;
                pixels += 4;
                b->red = b->green = b->blue = b->alpha = 0;
                x0 = sums[x].end;
            }
            y0 = y1;
        }
    }
    png_set_benign_errors(p, 1);
    png_read_end(p, NULL);
    return 1;
}

int mgPNG(uintptr_t input, uint8_t *pixels, int w, int h, int width, int height, int interlaced) {
    png_structp p = png_create_read_struct(PNG_LIBPNG_VER_STRING, NULL, png_fail, silent_png);
    if (!p) return 0;
    png_infop info = png_create_info_struct(p);
    uint8_t *row = malloc((size_t)w * 4);
    box *sums = calloc((size_t)width * (interlaced ? height : 1), sizeof(box));
    int ok = info && row && sums && read_png(p, info, input, pixels, w, h, width, height, interlaced, row, sums);
    free(row);
    free(sums);
    png_destroy_read_struct(&p, &info, NULL);
    return ok;
}
