// At 1:8, reconstruct one RGBA pixel per 4:4:4 MCU or four per
// 4:2:0 MCU. Only the two 2x2 chroma transforms need signed AC.
#if defined(__linux__) && defined(__x86_64__) && defined(WITH_SIMD) && BITS_IN_JSAMPLE == 8 && \
    LIBJPEG_TURBO_VERSION_NUMBER >= 2001005 && LIBJPEG_TURBO_VERSION_NUMBER < 3003000
#define JPEG_ROW_PREVIEW
#include <pthread.h>

enum { luma_window = 1536, dc_bits = 11 };
_Static_assert(dc_bits < 16, "DC prefix length fits in four bits");

typedef struct luma_queue {
    pthread_mutex_t lock;
    uint64_t *buffers[2];
    unsigned slot, next, ready;
} luma_queue;

typedef struct {
    ac_scan *codes;
    uint16_t prefix[1 << dc_bits];
} dc_table;

typedef struct row_preview {
    dc_table *dc[3];
    unsigned predictor[3];
    ac_scan *first[2], *last[2];
    const JOCTET *low;
    JSAMPROW odd;
    luma_queue queue;
} row_preview;

static void close_luma_queue(mask_group *job) {
    if (job->queue) pthread_mutex_destroy(&job->queue->lock);
    job->queue = NULL;
}

// Either thread can read the two initial Y bands. The output thread
// only helps when behind the current row and never waits for a lock.
// Only the luma worker takes a buffer, retaining exclusive access to
// it for both refinements until it requests the next one.
static int initial_luma(mask_group *job, uint64_t **take, unsigned limit) {
    luma_queue *q = job->queue;
    if (take) pthread_mutex_lock(&q->lock);
    else if (pthread_mutex_trylock(&q->lock)) return 1;
    unsigned total = job->scans[0]->blocks;
    if (!q->ready && q->next < total && (take || q->next <= limit)) {
        unsigned n = total - q->next;
        if (n > luma_window) n = luma_window;
        uint64_t *p = q->buffers[q->slot];
        memset(p, 0, n * sizeof(*p));
        if (!band_pair(job->scans[0], job->scans[1], n, p)) {
            q->next = total;
            pthread_mutex_unlock(&q->lock);
            return 0;
        }
        q->ready = n;
        q->next += n;
    }
    int ok = 1;
    if (take) {
        ok = q->ready == limit;
        *take = q->buffers[q->slot];
        q->slot ^= 1;
        q->ready = 0;
    }
    pthread_mutex_unlock(&q->lock);
    return ok;
}

// libjpeg-turbo's scalar 2x2 IDCT wraps on out-of-range samples; the
// x86 SIMD kernel saturates them. Header macros alone cannot determine
// which kernel the calling thread will use. Ask the linked decoder once
// with a gray block: DC = +64, Q00 = 128 -> 128 + 1024 before clipping.
static int check_2x2(j_decompress_ptr d, jpeg_failure *failure) {
    static const JOCTET sample[] = {
        0xff, 0xd8, 0xff, 0xdb, 0, 67, 0, 128,
        1,1,1,1,1,1,1, 1,1,1,1,1,1,1,1,
        1,1,1,1,1,1,1,1, 1,1,1,1,1,1,1,1,
        1,1,1,1,1,1,1,1, 1,1,1,1,1,1,1,1,
        1,1,1,1,1,1,1,1, 1,1,1,1,1,1,1,1,
        0xff,0xc0,0,11,8,0,8,0,8,1,1,17,0,
        0xff,0xc4,0,38,0,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,7,
        16,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,
        0xff,0xda,0,8,1,1,0,0,63,0,64,127,0xff,JPEG_EOI
    };
    d->err = jpeg_std_error(&failure->err);
    d->err->error_exit = jpeg_fail;
    if (setjmp(failure->jump)) return 0;
    jpeg_create_decompress(d);
    jpeg_mem_src(d, sample, sizeof(sample));
    if (jpeg_read_header(d, TRUE) != JPEG_HEADER_OK) return 0;
    d->scale_num = 1;
    d->scale_denom = 4;
    if (!jpeg_start_decompress(d) || d->output_width != 2 || d->output_height != 2) return 0;
    JSAMPLE pixels[2][2];
    for (int i = 0; i < 2; ++i) {
        JSAMPROW line = pixels[i];
        if (jpeg_read_scanlines(d, &line, 1) != 1 || line[0] != 255 || line[1] != 255) return 0;
    }
    return jpeg_finish_decompress(d);
}

static int saturating_2x2(void) {
    static _Thread_local int cached;
    if (!__builtin_cpu_supports("avx2") || getenv("JSIMD_FORCENONE") ||
        getenv("JSIMD_FORCESSE2") || getenv("JSIMD_FORCEAVX2") ||
        getenv("JSIMD_FORCEMMX") || getenv("JSIMD_FORCESSE")) return 0;
    if (!cached) {
        jpeg_failure failure;
        struct jpeg_decompress_struct probe = {0};
        cached = check_2x2(&probe, &failure) ? 1 : -1;
        jpeg_destroy_decompress(&probe);
    }
    return cached > 0;
}

// Short prefixes include both the code and the amplitude. Four low
// bits carry their total length; the difference is biased by 2048.
static dc_table *prepare_dc(j_decompress_ptr d, int id) {
    if (id < 0 || id >= NUM_HUFF_TBLS || !d->dc_huff_tbl_ptrs[id]) jpeg_fail((j_common_ptr)d);
    dc_table *t = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*t));
    t->codes = huffman_table(d, d->dc_huff_tbl_ptrs[id]);
    for (unsigned i = 0; i < (1u << dc_bits); ++i) {
        uint64_t bits = (uint64_t)i << (64 - dc_bits);
        unsigned code = huffman_code(t->codes, bits), n = code & 255, len = code >> 8;
        unsigned value = 0;
        if (len && n <= 11 && len+n <= dc_bits) {
            int diff = n ? ac_amplitude(bits << len, n) : 0;
            value = ((diff+2048) << 4) | (len+n);
        }
        t->prefix[i] = value;
    }
    return t;
}

static inline int read_dc(const dc_table *t, const ac_scan *r, unsigned *bit,
                          unsigned *predictor, unsigned low, unsigned shift, JCOEF *out) {
    if (*bit >= r->limit) return 0;
    uint64_t bits = peek_bits(r, *bit);
    unsigned value = t->prefix[bits >> (64-dc_bits)];
    if (__builtin_expect(value != 0, 1)) {
        *predictor += (value >> 4) - 2048;
        *bit += value & 15;
    } else {
        unsigned code = huffman_code(t->codes, bits), n = code & 255, len = code >> 8;
        if (!len || n > 11) return 0;
        if (n) *predictor += ac_amplitude(bits << len, n);
        *bit += len + n;
    }
    // Only double the predictor when the DC refinement supplies bit 0.
    // The running difference always stays in the first scan's units.
    *out = *predictor + (*predictor & -shift) + (low & 1);
    return 1;
}

// Only inspect fields already available after jpeg_calc_output_dimensions.
static int layout_420(j_decompress_ptr d) {
    if (d->comps_in_scan != 3 || d->scale_denom != 8 || d->data_precision != 8 ||
        d->image_width < 1536 || d->max_h_samp_factor != 2 || d->max_v_samp_factor != 2 ||
        d->output_width != (d->image_width+7)/8 || d->output_height != (d->image_height+7)/8) return 0;
    for (int i = 0; i < 3; ++i) {
        jpeg_component_info *c = &d->comp_info[i];
        if (d->cur_comp_info[i] != c || !square_idct(c, i ? 2 : 1)) return 0;
    }
    return 1;
}

// Commit to direct output only after checking the entire layout. From
// here the first DC scan no longer has its original FF stuffing.
static row_preview *preview_dc(j_decompress_ptr d, JOCTET *start, JOCTET *end, const JOCTET *low) {
    row_preview *p = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*p));
    memset(p, 0, sizeof(*p));
    p->low = low;
    for (int i = 0; i < 3; ++i) {
        int id = d->comp_info[i].dc_tbl_no;
        for (int j = 0; j < i; ++j)
            if (id == d->comp_info[j].dc_tbl_no) p->dc[i] = p->dc[j];
        if (!p->dc[i]) p->dc[i] = prepare_dc(d, id);
    }
    ac_scan *r = p->dc[0]->codes;
    r->data = start;
    r->limit = unstuff_bits(start, end-start);
    return p;
}

// All three components use a 1x1 IDCT. The only scan allowed outside
// the independent AC groups is one interleaved bit per DC coefficient.
static row_preview *prepare_444(j_decompress_ptr d, row_scans *s, JOCTET *start, JOCTET *end) {
    if (s->may_defer || d->comps_in_scan != 3 || d->data_precision != 8 ||
        d->image_width < 1536 || d->Al > 1 || d->blocks_in_MCU != 3 ||
        d->MCUs_per_row != d->output_width || d->total_iMCU_rows != d->output_height) return NULL;
    for (int i = 0; i < 3; ++i)
        if (d->cur_comp_info[i] != &d->comp_info[i] || !s->groups[i].count) return NULL;
    const JOCTET *low = NULL;
    for (int i = 0; i < s->created; ++i) {
        if (s->mask_scans & (1u << i)) continue;
        if (low || !s->dc[i]) return NULL;
        low = s->dc[i];
    }
    if (d->Al != (low != NULL)) return NULL;
    return preview_dc(d, start, end, low);
}

static row_preview *prepare_420(j_decompress_ptr d, row_scans *s, JOCTET *start, JOCTET *end) {
    mask_group *y = &s->groups[0];
    int full = !d->Al && s->created == 6 && y->initial == 2 && y->count == 2;
    int paired = d->Al == 1 && s->created == 9 && y->initial == 2 && y->count == 4 &&
                 s->paired[1] && s->paired[2];
    if ((!full && !paired) || d->blocks_in_MCU != 6 || !layout_420(d)) return NULL;
    // Each chroma component has either two complete, disjoint bands
    // or the initial and refinement scans of a single full band.
    ac_scan *first[2] = {0}, *last[2] = {0};
    const JOCTET *low = NULL;
    for (int i = 0; i < s->created; ++i) {
        if (s->dc[i]) low = s->dc[i];
        if (!s->ac[i]) continue;
        j_decompress_ptr scan = &s->later[i];
        int k = scan->cur_comp_info[0]->component_index - 1;
        if (k < 0 || k > 1 || (full && (scan->Ah || scan->Al))) return NULL;
        if (!first[k]) first[k] = s->ac[i];
        else last[k] = s->ac[i];
    }
    if (paired != (low != NULL) || !last[0] || !last[1] || !saturating_2x2()) return NULL;

    row_preview *p = preview_dc(d, start, end, low);
    memcpy(p->first, first, sizeof(first));
    memcpy(p->last, last, sizeof(last));

    // Two 128-byte Y blocks per MCU in each row. The first row needs
    // only 8 bytes of DC values and at most 8 bytes of odd-row pixels
    // per MCU.
    row_plane *plane = &s->planes[0];
    p->odd = (JSAMPROW)plane->blocks[0] + d->MCUs_per_row * 4 * sizeof(JCOEF);
    return p;
}

// The single-row kernel needs no coefficient storage, the double-row
// kernel only its first row. Borrow one unused row until the final join.
static void share_initial_luma(row_preview *p, row_scans *s) {
    mask_group *y = &s->groups[0];
    if (!p->low || s->created != 9 || y->initial != 2 || y->count != 4) return;
    row_plane *plane = &s->planes[0];
    void *storage = plane->blocks[p->odd ? 1 : 0];
    if (y->scans[0]->blocks >= 32768 &&
        plane->width * sizeof(JBLOCK) >= 2 * luma_window * sizeof(uint64_t) &&
        (uintptr_t)storage % _Alignof(uint64_t) == 0 && !pthread_mutex_init(&p->queue.lock, NULL)) {
        p->queue.buffers[0] = storage;
        p->queue.buffers[1] = p->queue.buffers[0] + luma_window;
        y->queue = &p->queue;
    }
}

// Keep Cb and Cr in separate 128-bit lanes throughout the 2x2 IDCT.
__attribute__((target("avx2")))
static inline __m256i chroma_row(const JCOEF *cb, const JCOEF *cr, const uint16_t *qb,
                                const uint16_t *qr, unsigned row) {
    unsigned k = row*8;
    __m256i coeff = _mm256_set_m128i(_mm_loadu_si128((const __m128i *)(cr+k)),
                                     _mm_loadu_si128((const __m128i *)(cb+k)));
    __m256i quant = _mm256_set_m128i(_mm_loadu_si128((const __m128i *)(qr+k)),
                                     _mm_loadu_si128((const __m128i *)(qb+k)));
    return _mm256_mullo_epi16(coeff, quant);
}

__attribute__((target("avx2")))
static inline __m256i chroma_2x2(const JCOEF *cb, const JCOEF *cr,
                                 const uint16_t *qb, const uint16_t *qr) {
    // Each pass uses the DC term and the four odd frequencies.
    // Vertical: round by 2^12 before shifting down by 13.
    __m256i dc = chroma_row(cb, cr, qb, qr, 0);
    __m256i a = chroma_row(cb, cr, qb, qr, 1), b = chroma_row(cb, cr, qb, qr, 3);
    __m256i c = chroma_row(cb, cr, qb, qr, 5), d = chroma_row(cb, cr, qb, qr, 7);
    __m256i p = _mm256_set1_epi32(29692u | ((uint32_t)-10426 << 16));
    __m256i q = _mm256_set1_epi32(6967u | ((uint32_t)-5906 << 16));
    __m256i half = _mm256_set1_epi16(8192);
    __m256i el = _mm256_srai_epi32(_mm256_unpacklo_epi16(half, dc), 1);
    __m256i eh = _mm256_srai_epi32(_mm256_unpackhi_epi16(half, dc), 1);
    __m256i ol = _mm256_add_epi32(_mm256_madd_epi16(_mm256_unpacklo_epi16(a, b), p),
                                  _mm256_madd_epi16(_mm256_unpacklo_epi16(c, d), q));
    __m256i oh = _mm256_add_epi32(_mm256_madd_epi16(_mm256_unpackhi_epi16(a, b), p),
                                  _mm256_madd_epi16(_mm256_unpackhi_epi16(c, d), q));
    __m256i top = _mm256_srai_epi32(_mm256_add_epi32(el, ol), 13);
    __m256i bottom = _mm256_srai_epi32(_mm256_sub_epi32(el, ol), 13);
    __m256i x = _mm256_packs_epi32(top, _mm256_srai_epi32(_mm256_add_epi32(eh, oh), 13));
    __m256i y = _mm256_packs_epi32(bottom, _mm256_srai_epi32(_mm256_sub_epi32(eh, oh), 13));

    // Horizontal: only the odd columns use the saturated 16-bit
    // intermediates. Column zero retains the full 32-bit result.
    __m256i f = _mm256_setr_epi16(0,29692,0,-10426,0,6967,0,-5906, 0,29692,0,-10426,0,6967,0,-5906);
    __m256i pairs = _mm256_hadd_epi32(_mm256_madd_epi16(x, f), _mm256_madd_epi16(y, f));
    __m256i odd = _mm256_hadd_epi32(pairs, pairs);
    __m256i even = _mm256_slli_epi32(_mm256_unpacklo_epi32(top, bottom), 15);
    even = _mm256_add_epi32(even, _mm256_set1_epi32(1 << 19));
    __m256i out = _mm256_unpacklo_epi32(_mm256_add_epi32(even, odd), _mm256_sub_epi32(even, odd));
    out = _mm256_srai_epi32(out, 20);
    return _mm256_min_epi32(_mm256_max_epi32(out, _mm256_set1_epi32(-128)), _mm256_set1_epi32(127));
}

__attribute__((target("avx2")))
static inline __m128i rgba_2x2(__m256i uv, const JCOEF *dc, int scale) {
    // The 1x1 luma IDCT indexes libjpeg's ten-bit range table before
    // color conversion. Wrapping must precede clipping for large Q00.
    __m128i y = _mm_cvtepi16_epi32(_mm_loadl_epi64((const __m128i *)dc));
    y = _mm_mullo_epi32(y, _mm_set1_epi32(scale));
    y = _mm_srai_epi32(_mm_add_epi32(y, _mm_set1_epi32(4096+4)), 3);
    y = _mm_sub_epi32(_mm_and_si128(y, _mm_set1_epi32(1023)), _mm_set1_epi32(384));
    y = _mm_min_epi32(_mm_max_epi32(y, _mm_setzero_si128()), _mm_set1_epi32(255));
    __m128i cb = _mm256_castsi256_si128(uv), cr = _mm256_extracti128_si256(uv, 1);
    __m256i rb = _mm256_mullo_epi32(uv, _mm256_setr_epi32(116130,116130,116130,116130,91881,91881,91881,91881));
    rb = _mm256_srai_epi32(_mm256_add_epi32(rb, _mm256_set1_epi32(32768)), 16);
    __m128i b = _mm256_castsi256_si128(rb), r = _mm256_extracti128_si256(rb, 1);
    __m128i g = _mm_add_epi32(_mm_mullo_epi32(cb, _mm_set1_epi32(-22554)),
                              _mm_mullo_epi32(cr, _mm_set1_epi32(-46802)));
    g = _mm_srai_epi32(_mm_add_epi32(g, _mm_set1_epi32(32768)), 16);
    __m128i rg = _mm_packs_epi32(_mm_add_epi32(y, r), _mm_add_epi32(y, g));
    __m128i ba = _mm_packs_epi32(_mm_add_epi32(y, b), _mm_set1_epi32(255));
    return _mm_shuffle_epi8(_mm_packus_epi16(rg, ba), _mm_setr_epi8(0,4,8,12,1,5,9,13,2,6,10,14,3,7,11,15));
}

// Store sixteen MCUs per JBLOCK without indexing across its boundary.
static inline JCOEF *luma_dc(JBLOCKROW y, unsigned x) {
    return y[x/16] + 4*(x%16);
}

static inline int finish_dc_row(j_decompress_ptr d, row_scans *s, ac_scan *r, unsigned bit) {
    r->bit = bit;
    return bit <= r->limit && (s->row+1 != d->total_iMCU_rows || ac_complete(r));
}

static int read_444(j_decompress_ptr d, row_preview *p, JSAMPROW dst) {
    row_scans *s = d->client_data;
    if (s->row % 16 == 0 && !mgImageActive(s->input)) return 0;
    ac_scan *r = p->dc[0]->codes;
    unsigned bit = r->bit, shift = p->low != NULL;
    unsigned width = d->MCUs_per_row, index = s->row * width * 3;
    int scale[3];
    for (int i = 0; i < 3; ++i) scale[i] = d->comp_info[i].quant_table->quantval[0];
    for (unsigned x = 0; x < width; ++x, index += 3) {
        unsigned low = dc_low(p->low, index, 3);
        int sample[3];
#pragma GCC unroll 3
        for (unsigned i = 0; i < 3; ++i) {
            JCOEF dc;
            if (!read_dc(p->dc[i], r, &bit, &p->predictor[i], low >> (2-i), shift, &dc)) return 0;
            // Like rgba_2x2, fold the rounded value into the ten-bit
            // range table before clipping, even with 16-bit quantizers.
            int value = (dc * scale[i] + 4096 + 4) >> 3;
            sample[i] = clamp_sample((value & 1023) - 384);
        }
        ycbcr_rgba(dst + 4*x, sample);
    }
    if (!finish_dc_row(d, s, r, bit)) return 0;
    mask_group *job = &s->groups[0];
    if (s->parallel && job->queue && !initial_luma(job, NULL, (s->row+1) * width)) return 0;
    ++s->row;
    ++d->output_scanline;
    return 1;
}

__attribute__((target("avx2")))
static int read_420(j_decompress_ptr d, row_preview *p, JSAMPROW dst) {
    if (d->output_scanline++ & 1) {
        memcpy(dst, p->odd, 4*d->output_width);
        return 1;
    }
    row_scans *s = d->client_data;
    if (s->row % 16 == 0 && !mgImageActive(s->input)) return 0;
    JBLOCKROW y = s->planes[0].blocks[0];
    JBLOCKROW cb = s->planes[1].blocks[0], cr = s->planes[2].blocks[0];
    unsigned width = d->MCUs_per_row;
    memset(cb, 0, width * sizeof(JBLOCK));
    memset(cr, 0, width * sizeof(JBLOCK));
    ac_scan *r = p->dc[0]->codes;
    unsigned bit = r->bit;
    unsigned shift = p->low != NULL;
    unsigned index = s->row * width * 6;
    for (unsigned x = 0; x < width; ++x, index += 6) {
        // Interleaved lowest bits include dummy blocks at both edges.
        unsigned low = dc_low(p->low, index, 6);
        JCOEF *dc = luma_dc(y, x);
#pragma GCC unroll 4
        for (unsigned j = 0; j < 4; ++j)
            if (!read_dc(p->dc[0], r, &bit, &p->predictor[0], low >> (5-j), shift, dc+j)) return 0;
        if (!read_dc(p->dc[1], r, &bit, &p->predictor[1], low >> 1, shift, cb[x]) ||
            !read_dc(p->dc[2], r, &bit, &p->predictor[2], low, shift, cr[x])) return 0;
    }
    if (!finish_dc_row(d, s, r, bit)) return 0;

    mask_group *job = &s->groups[0];
    unsigned limit = s->row * 2 * d->comp_info[0].width_in_blocks;
    if (s->parallel && job->queue && !initial_luma(job, NULL, limit)) return 0;
    for (int i = 0; i < 2; ++i) {
        JBLOCKROW row = s->planes[i+1].blocks[0];
        if (p->low) {
            if (!paired_row(p->first[i], p->last[i], row, width)) return 0;
        } else if (!band_blocks(p->first[i], row, width, NULL, NULL) ||
                   !band_blocks(p->last[i], row, width, NULL, NULL)) return 0;
        if (s->parallel && job->queue && !initial_luma(job, NULL, limit)) return 0;
    }
    ++s->row;
    const uint16_t *qb = d->comp_info[1].quant_table->quantval;
    const uint16_t *qr = d->comp_info[2].quant_table->quantval;
    int scale = d->comp_info[0].quant_table->quantval[0];
    for (unsigned x = 0; x < width; ++x) {
        __m256i uv = chroma_2x2(cb[x], cr[x], qb, qr);
        __m128i out = rgba_2x2(uv, luma_dc(y, x), scale);
        if (x*2+1 < d->output_width) {
            _mm_storel_epi64((__m128i *)(dst+x*8), out);
            _mm_storel_epi64((__m128i *)(p->odd+x*8), _mm_srli_si128(out, 8));
        } else {
            _mm_storeu_si32(dst+x*8, out);
            _mm_storeu_si32(p->odd+x*8, _mm_srli_si128(out, 8));
        }
    }
    return 1;
}
#endif
