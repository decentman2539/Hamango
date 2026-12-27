// A 1x1 inverse DCT only uses the DC coefficient. Progressive Huffman
// refinement still needs the positions of nonzero AC coefficients to know
// when to consume correction bits. Let libjpeg decode every scan into a
// window of ordinary blocks. Larger IDCTs also need the signed AC values,
// which we pack per row instead of storing 63 coefficients in every block.
#ifdef __SSE2__
#include <emmintrin.h>
#endif

// At 1/8 scale a subsampled JPEG can use a 1x1 IDCT for luminance but
// a 2x2 IDCT for chroma. Check the transform chosen for each component.
static int square_idct(const jpeg_component_info *c, int size) {
#if JPEG_LIB_VERSION >= 70
    return c->DCT_h_scaled_size == size && c->DCT_v_scaled_size == size;
#else
    return c->DCT_scaled_size == size;
#endif
}

static int compact_blocks(j_decompress_ptr d) {
    if (!d->progressive_mode || d->arith_code ||
        d->max_h_samp_factor != 1 || d->max_v_samp_factor != 1 ||
        d->num_components > 3 || sizeof(JCOEF) != 2) return 0;
    if (d->scale_denom != 8) return 1;
    for (int i = 0; i < d->num_components; ++i)
        if (!square_idct(&d->comp_info[i], 1)) return 0;
    return 1;
}

typedef struct {
    JBLOCKARRAY window;
    JCOEF *dc;
    uint64_t *ac;
    size_t *row_used;
    JCOEF *values;
    JDIMENSION width, rows, capacity, previous;
    int save_dc, save_ac;
} block_plane;

typedef struct {
    block_plane planes[3];
    int count;
    uintptr_t input;
    size_t remaining;
    int64_t dense_cost;
} block_store;

// The libjpeg pool owns the coefficient windows and masks. Release our
// sparse row storage even after a decode error or an interrupted scan.
static void free_blocks(block_store *store) {
    for (int i = 0; i < store->count; ++i) {
        block_plane *p = &store->planes[i];
        free(p->values);
        free(p->row_used);
    }
}

static jvirt_barray_ptr request_blocks(j_common_ptr d, int pool, boolean zero,
                                      JDIMENSION width, JDIMENSION rows, JDIMENSION capacity) {
    block_store *store = d->client_data;
    if (!zero || !width || !rows || !capacity || pool != JPOOL_IMAGE || store->count >= 3)
        ERREXIT(d, JERR_BAD_VIRTUAL_ACCESS);
    block_plane *p = &store->planes[store->count++];
    *p = (block_plane){.width = width, .rows = rows, .capacity = capacity};
    p->window = d->mem->alloc_barray(d, pool, width, capacity);
    size_t n = (size_t)width * rows;
    p->dc = d->mem->alloc_large(d, pool, n * sizeof(*p->dc));
    p->ac = d->mem->alloc_large(d, pool, n * sizeof(*p->ac));
    memset(p->dc, 0, n * sizeof(*p->dc));
    memset(p->ac, 0, n * sizeof(*p->ac));
    if (((j_decompress_ptr)d)->scale_denom != 8) {
        p->row_used = calloc(rows, sizeof(*p->row_used));
        if (!p->row_used) ERREXIT1(d, JERR_OUT_OF_MEMORY, 0);
        // Give every row a stable address, touching only its packed prefix.
        // Reallocating thousands of growing rows fragments the C heap.
        p->values = malloc(n * 63 * sizeof(JCOEF));
        if (!p->values) ERREXIT1(d, JERR_OUT_OF_MEMORY, 0);
    }
    return (jvirt_barray_ptr)p;
}

static uint64_t nonzero_ac(const JCOEF *block) {
    uint64_t mask = 0;
#ifdef __SSE2__
    for (int i = 0; i < 64; i += 16) {
        __m128i a = _mm_loadu_si128((const __m128i *)(block + i));
        __m128i b = _mm_loadu_si128((const __m128i *)(block + i + 8));
        __m128i zeros = _mm_cmpeq_epi8(_mm_packs_epi16(a, b), _mm_setzero_si128());
        mask |= (uint64_t)(uint16_t)~_mm_movemask_epi8(zeros) << i;
    }
#else
    for (int i = 1; i < 64; ++i) mask |= (uint64_t)(block[i] != 0) << i;
#endif
    return mask & ~UINT64_C(1);
}

static void pack_row(j_common_ptr d, block_plane *p, JBLOCKROW blocks, uint64_t *masks) {
    size_t *used = &p->row_used[p->previous];
    size_t n = 0;
    for (JDIMENSION x = 0; x < p->width; ++x) {
        masks[x] = nonzero_ac(blocks[x]);
        n += __builtin_popcountll(masks[x]);
    }
    if (n > *used) {
        block_store *store = d->client_data;
        size_t growth = (n - *used) * sizeof(JCOEF);
        if (growth > store->remaining) {
            // Ask before growing past the sparse grant. The caller may
            // release this grant and retry once with the full reservation.
            if (!mgReserveJPEG(store->input, store->dense_cost))
                ERREXIT1(d, JERR_OUT_OF_MEMORY, 0);
            store->remaining = SIZE_MAX;
        }
        store->remaining -= growth;
        *used = n;
    }
    JCOEF *dest = p->values + (size_t)p->previous * p->width * 63;
    for (JDIMENSION x = 0; x < p->width; ++x) {
        for (uint64_t bits = masks[x]; bits; bits &= bits - 1)
            *dest++ = blocks[x][__builtin_ctzll(bits)];
    }
}

static JBLOCKARRAY access_blocks(j_common_ptr common, jvirt_barray_ptr plane,
                                 JDIMENSION row, JDIMENSION count, boolean write) {
    j_decompress_ptr d = (j_decompress_ptr)common;
    block_plane *p = (block_plane *)plane;
    if (!count || count > p->capacity || count > p->rows || row > p->rows - count ||
        (write && count != 1)) ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);

    // The last row may belong to a different scan from the incoming row.
    size_t prev = (size_t)p->previous * p->width;
    JBLOCKROW blocks = p->window[0];
    if (p->save_dc) {
        for (JDIMENSION x = 0; x < p->width; ++x) p->dc[prev+x] = blocks[x][0];
    }
    if (p->save_ac && p->row_used) {
        pack_row(common, p, blocks, p->ac + prev);
    } else if (p->save_ac) {
        for (JDIMENSION x = 0; x < p->width; ++x) p->ac[prev+x] |= nonzero_ac(blocks[x]);
    }
    p->previous = row;
    p->save_dc = write && d->Ss == 0;
    p->save_ac = write && d->Ss != 0 && (p->row_used || d->Al > 0);
    for (JDIMENSION y = 0; y < count; ++y) {
        size_t start = (size_t)(row + y) * p->width;
        blocks = p->window[y];
        memset(blocks, 0, p->width * sizeof(JBLOCK));
        if (!write || (p->save_dc && d->Ah)) {
            for (JDIMENSION x = 0; x < p->width; ++x) blocks[x][0] = p->dc[start+x];
        }
        if (p->row_used && (!write || p->save_ac)) {
            const JCOEF *src = p->values + start * 63;
            for (JDIMENSION x = 0; x < p->width; ++x) {
                for (uint64_t bits = p->ac[start+x]; bits; bits &= bits - 1)
                    blocks[x][__builtin_ctzll(bits)] = *src++;
            }
        } else if (write && !p->save_dc && d->Ah) {
            // Existing nonzeros consume one bit each, irrespective of sign
            // or magnitude. No AC value contributes to the output pixel.
            for (JDIMENSION x = 0; x < p->width; ++x) {
                uint64_t bits = p->ac[start+x];
                for (; bits; bits &= bits - 1) blocks[x][__builtin_ctzll(bits)] = 1;
            }
        }
    }
    return p->window;
}
