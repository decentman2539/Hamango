// Give each progressive scan its own buffered libjpeg input, sharing
// a single iMCU row across them. Bound the number of decoder contexts.
// The first scan drives output. Once it has written the DC coefficients,
// consume the same row of each scan needed for reconstruction before IDCT.
#include "jpeg_refine.h"
enum { max_row_scans = 16, max_row_tables = 4096, max_row_sos = 8 + 2*3 };
// All pointers in these scans refer to the same allocation. Nothing
// borrows a libjpeg pool or an open archive after the foreground call.
typedef struct {
    int count;
    ac_scan scans[max_row_scans-1];
    JOCTET data[];
} pending_bands;

typedef struct {
    JBLOCKARRAY blocks;
    JDIMENSION width, height;
} row_plane;

// A 1x1 transform uses only DC. Its AC scans depend on one another,
// but not on the DC coefficients or the other components. The worker
// uses bounded windows and never calls libjpeg.
typedef struct {
    unsigned count, initial, done;
    ac_scan *scans[max_row_scans-1];
    struct luma_queue *queue;
} mask_group;

typedef struct {
    struct jpeg_decompress_struct later[max_row_scans-1];
    scan_order *order;
    ac_scan *paired[3];
    ac_scan *ac[max_row_scans-1];
    const JOCTET *dc[max_row_scans-1];
    row_plane planes[3];
    uintptr_t input;
    JDIMENSION row;
    int plane, created;
    int may_defer;
    pending_bands *pending;
    mask_group groups[3];
    unsigned mask_scans;
    int parallel;
} row_scans;

static void free_scans(row_scans *s) {
    while (s->created)
        jpeg_destroy_decompress(&s->later[--s->created]);
}

static jvirt_barray_ptr request_row(j_common_ptr common, int pool, boolean zero,
                                    JDIMENSION width, JDIMENSION rows, JDIMENSION capacity) {
    row_scans *s = common->client_data;
    j_decompress_ptr d = (j_decompress_ptr)common;
    if (!zero || pool != JPOOL_IMAGE || s->plane >= d->num_components)
        ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    jpeg_component_info *c = &d->comp_info[s->plane];
    JDIMENSION h = c->h_samp_factor, v = c->v_samp_factor;
    if (capacity < v || width != (c->width_in_blocks+h-1)/h*h ||
        rows != d->total_iMCU_rows*v) ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    row_plane *p = &s->planes[s->plane++];
    if (!p->blocks) {
        p->width = width;
        p->height = v;
        p->blocks = common->mem->alloc_barray(common, pool, width, v);
    } else if (p->width != width || p->height != v) ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    return (jvirt_barray_ptr)p;
}

// Interleaved DC refinements have exactly one low bit per block in
// MCU order, including dummy blocks. DC uses two's-complement bits,
// unlike the magnitude updates of an AC refinement.
static int interleaved_dc(j_decompress_ptr d) {
    if (d->Ss || !d->Ah || d->comps_in_scan != 3) return 0;
    for (int i = 0; i < 3; ++i)
        if (d->cur_comp_info[i] != &d->comp_info[i]) return 0;
    return 1;
}

// At most six bits, with the shared input padded past its end.
static inline unsigned dc_low(const JOCTET *data, unsigned bit, unsigned count) {
    if (!data) return 0;
    const JOCTET *lo = data + bit/8;
    return (((unsigned)lo[0] << 8) | lo[1]) >> (16 - count - (bit & 7));
}

static void refine_dc(const JOCTET *data, row_plane *p, unsigned row, j_decompress_ptr scan) {
    unsigned h = scan->max_h_samp_factor, v = scan->max_v_samp_factor;
    unsigned low = scan->Al;
    unsigned width = p[1].width, count = h*v + 2;
    unsigned bit = row * width * count;
    for (unsigned x = 0; x < width; ++x) {
        unsigned bits = dc_low(data, bit, count);
        bit += count;
        unsigned k = count;
        for (unsigned y = 0; y < v; ++y)
            for (unsigned i = 0; i < h; ++i)
                p[0].blocks[y][x*h+i][0] |= ((bits >> --k) & 1) << low;
        p[1].blocks[0][x][0] |= ((bits >> 1) & 1) << low;
        p[2].blocks[0][x][0] |= (bits & 1) << low;
    }
}

static JBLOCKARRAY access_row(j_common_ptr common, jvirt_barray_ptr plane,
                              JDIMENSION row, JDIMENSION count, boolean write) {
    row_scans *s = common->client_data;
    j_decompress_ptr d = (j_decompress_ptr)common;
    row_plane *p = (row_plane *)plane;
    if (count != p->height || row != s->row*count) ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    if (write && d->Ss == 0 && d->Ah == 0) {
        for (JDIMENSION y = 0; y < count; ++y)
            memset(p->blocks[y], 0, sizeof(JBLOCK) * p->width);
    } else if (!write && p == s->planes) {
        if (s->row % 16 == 0 && !mgImageActive(s->input)) jpeg_fail(common);
        int expected = s->row+1 == d->total_iMCU_rows ? JPEG_SCAN_COMPLETED : JPEG_ROW_COMPLETED;
        for (int i = 0; i < s->created; ++i) {
            if (s->mask_scans & (1u << i)) continue;
            j_decompress_ptr scan = &s->later[i];
            ac_scan *r = s->ac[i];
            if (s->dc[i]) {
                refine_dc(s->dc[i], s->planes, s->row, scan);
            } else if (r) {
                jpeg_component_info *c = scan->cur_comp_info[0];
                row_plane *ac = &s->planes[c->component_index];
                ac_scan *first = s->paired[c->component_index];
                if (first == r) continue; // Read both from the final scan below.
                // Non-interleaved scans omit dummy blocks at both edges.
                for (JDIMENSION y = 0; y < ac->height && s->row*ac->height+y < c->height_in_blocks; ++y) {
                    JBLOCKROW blocks = ac->blocks[y];
                    unsigned width = c->width_in_blocks;
                    int ok;
                    if (first) ok = paired_row(first, r, blocks, width);
                    else if (scan->Ah) ok = refine_row(s->order, r, blocks, width, 1 << scan->Al);
                    else ok = band_blocks(r, blocks, width, NULL, NULL);
                    if (!ok) jpeg_fail(common);
                }
            } else if (jpeg_consume_input(scan) != expected) jpeg_fail(common);
        }
    }
    if (!write && p == &s->planes[d->num_components-1]) ++s->row;
    return p->blocks;
}

#include "jpeg_preview.h"

static int check_group(mask_group *job, uintptr_t input) {
    enum { window = 2048 };
    uint64_t positions[window];
    unsigned cap = window;
#ifdef JPEG_ROW_PREVIEW
    if (job->queue) cap = luma_window;
#endif
    uint64_t *masks = job->count > job->initial ? positions : NULL;
    unsigned left = job->scans[0]->blocks - job->done;
    while (left) {
        if (!mgImageActive(input)) return 0;
        unsigned n = left < cap ? left : cap;
        if (masks && !job->queue) memset(masks, 0, n * sizeof(*masks));
        // Partial refinements never use this path. check_scan guarantees
        // disjoint initial bands followed by whole-band refinements.
        unsigned j = 0;
#ifdef JPEG_ROW_PREVIEW
        if (job->queue) {
            if (!initial_luma(job, &masks, n)) return 0;
            j = 2;
        } else
#endif
        if (job->initial >= 2) {
            // Specialize the inner loops: a final band never writes masks.
            if (masks) {
                if (!band_pair(job->scans[0], job->scans[1], n, positions)) return 0;
            } else if (!band_pair(job->scans[0], job->scans[1], n, NULL)) return 0;
            j = 2;
        }
        for (; j < job->initial; ++j)
            if (!band_blocks(job->scans[j], NULL, n, NULL, masks)) return 0;
        while (j < job->count) {
            ac_scan *r = job->scans[j++];
            ac_scan *next = j+1 == job->count ? job->scans[j++] : NULL;
            if (!refine_masks(r, next, masks, n)) return 0;
        }
        left -= n;
    }
    for (unsigned j = 0; j < job->count; ++j)
        if (!ac_complete(job->scans[j])) return 0;
    return 1;
}

int mgCheckLuma(void *ptr, uintptr_t input) {
    return check_group(ptr, input);
}

// Track the last transmitted bit of each coefficient. Only complete
// progressions can be replayed independently without block smoothing.
static int check_scan(j_decompress_ptr d, int8_t bits[3][64], const JOCTET *sos) {
    int n = sos[4];
    const JOCTET *params = sos + 5 + 2*n;
    int first = params[0], last = params[1], high = params[2] >> 4, low = params[2] & 15;
    if (first > last || last > 63 || (first ? n != 1 : last != 0) ||
        low > 13 || (high && high != low+1)) return 0;
    for (int i = 0; i < n; ++i) {
        int c = 0;
        while (c < d->num_components && d->comp_info[c].component_id != sos[5+2*i]) ++c;
        if (c == d->num_components || (first && bits[c][0] < 0)) return 0;
        for (int k = first; k <= last; ++k) {
            if (bits[c][k] != (high ? high : -1)) return 0;
            bits[c][k] = low;
        }
    }
    return 1;
}

typedef struct {
    JOCTET *starts[max_row_scans], *ends[max_row_scans], *next;
    int8_t bits[3][64];
    unsigned count;
    size_t tables;
} row_index;

// Return 0 for an unfamiliar layout, -1 for incomplete entropy data.
// During input, stop at the requested SOS (prefix > 0) and retry split
// markers from FF. The final pass continues through the actual EOI.
static int index_scans(j_decompress_ptr d, const JOCTET *first, JOCTET *data,
                       JOCTET *end, row_index *v, unsigned prefix) {
    if (!v->count) {
        memset(v->bits, -1, sizeof(v->bits));
        if (!check_scan(d, v->bits, first)) return 0;
        v->next = v->starts[v->count++] = data;
    }
    JOCTET *p = v->next;
    for (;;) {
        if (v->count != prefix) {
            do {
                p = memchr(p, 0xff, end - p);
                if (!p || end - p < 2) {
                    v->next = p ? p : end;
                    return -1;
                }
                p += 2;
            } while (!p[-1]); // entropy-coded FF 00
            p -= 2;
            v->next = v->ends[v->count-1] = p;
        }
        if (v->count == prefix || p[1] == JPEG_EOI) {
            for (int c = 0; c < d->num_components; ++c)
                for (int k = 0; k < 64; ++k)
                    if (v->bits[c][k]) return 0;
            return v->count;
        }
        if (v->count == max_row_scans) return 0;
        // Only Huffman tables may change. Commit their length with
        // the next SOS, so a short read cannot count the tables twice.
        size_t tables = v->tables;
        while (end - p >= 4 && p[0] == 0xff && p[1] == 0xc4) {
            int n = (p[2] << 8) + p[3];
            if (n < 2) return 0;
            if (end - p < n+2) return prefix ? -1 : 0;
            tables += n+2;
            if (tables > max_row_tables) return 0;
            p += n+2;
        }
        if (end - p < 5 || end - p < p[3]+2) return prefix ? -1 : 0;
        if (p[0] != 0xff || p[1] != 0xda || p[2] ||
            !p[4] || p[4] > d->num_components || p[3] != 6+2*p[4] ||
            !check_scan(d, v->bits, p)) return 0;
        v->tables = tables;
        p += p[3]+2;
        v->next = v->starts[v->count++] = p;
    }
}

// Reuse the first header and all intervening DHTs, replacing the SOS
// each time. The child owns its error boundary and consumes the header
// synchronously. Keep the original bytes untouched until all are parsed.
static void scan_header(j_decompress_ptr d, j_decompress_ptr child, row_index *v, int i,
                        JOCTET *header, size_t capacity, size_t *used) {
    size_t n = v->starts[i] - v->ends[i-1];
    if (*used + n > capacity) jpeg_fail((j_common_ptr)child);
    memcpy(header + *used, v->ends[i-1], n);
    jpeg_create_decompress(child);
    jpeg_mem_src(child, header, *used+n);
    if (jpeg_read_header(child, TRUE) != JPEG_HEADER_OK || child->src->bytes_in_buffer ||
        child->image_width != d->image_width || child->image_height != d->image_height ||
        child->num_components != d->num_components) jpeg_fail((j_common_ptr)child);
    size_t sos = 8 + 2*child->comps_in_scan;
    if (sos > n) jpeg_fail((j_common_ptr)child);
    *used += n - sos;
}

#include "jpeg_pipeline.h"

static void start_row_scan(j_decompress_ptr d, row_scans *s) {
    d->client_data = s;
    s->plane = 0;
    d->buffered_image = TRUE;
    d->do_block_smoothing = FALSE;
    d->mem->request_virt_barray = request_row;
    d->mem->access_virt_barray = access_row;
    if (!jpeg_start_decompress(d) || s->plane != d->num_components) jpeg_fail((j_common_ptr)d);
}

// check_scan ensures no later refinement can depend on this band.
static int full_ac_band(j_decompress_ptr d) {
    return d->Ss && !d->Ah && !d->Al;
}

static int full_ac_refinement(j_decompress_ptr d) {
    return d->Ss == 1 && d->Se == 63 && d->Ah;
}

static int prepare_rows(j_decompress_ptr d, row_scans *s, jpeg_stream *stream,
                        uint64_t size, int64_t *cost, int64_t output_bytes) {
    // jpegBufferSize passes zero for unknown or oversized compressed inputs.
    if (!size || stream->fills > 2 || d->restart_interval ||
        !d->progressive_mode || d->arith_code || sizeof(JCOEF) != 2 ||
        d->Ss || d->Se || d->Ah || d->comps_in_scan < 1 ||
        d->comps_in_scan > d->num_components) return 0;
    if (d->num_components == 1 && d->jpeg_color_space == JCS_GRAYSCALE) {
        if (d->max_h_samp_factor > 2 || d->max_v_samp_factor != 1) return 0;
    } else if (d->num_components == 3 && d->jpeg_color_space == JCS_YCbCr) {
        if (d->max_h_samp_factor > 2 || d->max_v_samp_factor > 2 ||
            d->comp_info[1].h_samp_factor != 1 || d->comp_info[1].v_samp_factor != 1 ||
            d->comp_info[2].h_samp_factor != 1 || d->comp_info[2].v_samp_factor != 1)
            return 0;
    } else return 0;
    size_t offset = d->src->next_input_byte - stream->buffer;
    size_t sos_size = 8 + 2*d->comps_in_scan;
    if (offset < sos_size || offset >= size || offset + d->src->bytes_in_buffer > size) return 0;
    const JOCTET *first = stream->buffer + offset - sos_size;
    if (first[0] != 0xff || first[1] != 0xda || first[2] ||
        first[3] != sos_size-2 || first[4] != d->comps_in_scan) return 0;
    int64_t work = size + d->image_width * 256 + (1 << 20) + output_bytes;
    // Sparse storage can grow beyond its initial estimate. Prefer the
    // predictable row workspace when it beats that full reservation.
    block_store *store = d->client_data;
    if (work >= *cost && work >= store->dense_cost) return 0;
    s->input = stream->input;
    if (!mgReserveJPEG(s->input, work)) jpeg_fail((j_common_ptr)d);
    size_t length = size - offset, have = d->src->bytes_in_buffer;
    int can_mask = d->scale_denom == 8 && compact_blocks(d);
    unsigned partial = 0;
    if (s->may_defer && can_mask && d->comps_in_scan == d->num_components && !d->Al) {
        s->pending = malloc(sizeof(pending_bands) + length + 8);
        if (s->pending) s->pending->count = 0;
    }
    int detached = s->pending != NULL;
    // Gray and 4:4:4 have less work to overlap than subsampled color.
    // A synchronous gray preview can check AC while libjpeg renders DC.
    int share_luma = size >= (1 << 20);
    if (d->num_components == 1)
        share_luma = share_luma && can_mask && !s->may_defer;
    else if (!square_idct(&d->comp_info[1], 1))
        share_luma = size >= 65536;
    int released = output_bytes && can_mask && !detached && !share_luma;
    if (released) mgJPEGSingleThread(s->input);
    JOCTET *data = s->pending ? s->pending->data :
        d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, length+8);
    memset(data+length, 0, 8);
    memcpy(data, d->src->next_input_byte, have);
    row_index index = {0};
#ifdef JPEG_ROW_PREVIEW
    luma_probe probe = {0};
    int large = length >= (4u << 20);
    // With 1x1 transforms on all three components the Y masks can be
    // resumed independently of the 4:2:0 reconstruction kernel.
    if (output_bytes && !s->may_defer && share_luma && large &&
        d->Al <= 1 && ((can_mask && d->comps_in_scan == 3) ||
                       (layout_420(d) && saturating_2x2()))) {
        probe.d = d;
        probe.header = stream->buffer;
        probe.first = first;
        probe.data = probe.cursor = data;
        probe.have = have;
        probe.length = length;
        probe.index = &index;
        atomic_init(&probe.stop, 0);
        size_t got = mgReadPipeline(s->input, data+have, length-have, &probe);
        // No worker may still be reading the compressed input here.
        free(probe.work);
        if (got != length-have) jpeg_fail((j_common_ptr)d);
        if (!probe.indexed) memset(&index, 0, sizeof(index));
    } else
#endif
    if (have < length && mgReadImage(s->input, data+have, length-have) != length-have)
        jpeg_fail((j_common_ptr)d);
    d->src->next_input_byte = data;
    d->src->bytes_in_buffer = length;
    int count = index_scans(d, first, data, data+length, &index, 0);
    JOCTET **starts = index.starts, **ends = index.ends;
    if (count < 0) return -1;
    if (!count) {
        // The compressed copy stays live while the fallback decoder replays
        // it. Reserve its worst case now, so a contended retry never needs
        // to grow a second time after dropping the first grant.
        if (store->dense_cost) {
            *cost = store->dense_cost;
            store->remaining = SIZE_MAX;
        }
        *cost += length;
        return 0;
    }
    size_t used = offset - sos_size;
    size_t capacity = used + max_row_tables + max_row_sos;
    JOCTET *header = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, capacity);
    memcpy(header, stream->buffer, used);
    for (int i = 1; i < count; ++i) {
        j_decompress_ptr child = &s->later[s->created++];
        child->err = d->err;
        scan_header(d, child, &index, i, header, capacity, &used);
        if (!full_ac_band(child)) detached = 0;
        // Partial refinements still need libjpeg's signed coefficients.
        if (child->Ss && child->Ah && !full_ac_refinement(child))
            partial |= 1u << child->cur_comp_info[0]->component_index;
        child->scale_num = 1;
        child->scale_denom = d->scale_denom;
        // Children consume coefficients only. Skip their upsampling and
        // color conversion buffers even for many high-resolution scans.
        child->raw_data_out = TRUE;
        child->src->next_input_byte = starts[i];
        child->src->bytes_in_buffer = ends[i] - starts[i] + 2;
    }
    // Terminate each independent scan at its original marker boundary.
    for (int i = 0; i < count-1; ++i) ends[i][1] = JPEG_EOI;
    d->src->bytes_in_buffer = ends[0] - starts[0] + 2;
    start_row_scan(d, s);
    for (int i = 0; i < s->created; ++i) {
        j_decompress_ptr child = &s->later[i];
        start_row_scan(child, s);
        if (!child->Ss) {
            if (interleaved_dc(child)) {
                JOCTET *p = starts[i+1];
                unsigned bits = unstuff_bits(p, ends[i+1] - p);
                // The fixed bit count lets us validate the entire scan
                // here and address any row directly during reconstruction.
                size_t blocks = (size_t)child->MCUs_per_row * child->total_iMCU_rows *
                                child->blocks_in_MCU;
                if (blocks > bits || bits - blocks > 7) jpeg_fail((j_common_ptr)d);
                s->dc[i] = p;
            }
            continue;
        }
        int comp = child->cur_comp_info[0]->component_index;
        int whole = d->scale_denom == 8 && !(partial & (1u << comp));
        int masks_only = whole && square_idct(&d->comp_info[comp], 1);
        int refine = full_ac_refinement(child);
        // check_scan requires all bits down to zero. Without partial
        // refinements this initial scan has exactly one whole-band partner.
        int pair = whole && !masks_only &&
                   child->Ss == 1 && child->Se == 63 && !child->Ah && child->Al == 1;
        if (!masks_only && !pair && !full_ac_band(child) && !refine) continue;
        if (refine && !masks_only && !s->paired[comp] && !s->order) s->order = prepare_order(d);
        ac_scan *r = prepare_ac(child, starts[i+1], ends[i+1]);
        if (pair) s->paired[comp] = r;
        if (detached) {
            s->pending->scans[s->pending->count++] = *r;
        } else {
            r->limit = unstuff_bits(r->data, r->limit/8);
            // At most one 16 KiB table per AC scan, within the
            // fixed 1 MiB workspace above. Deferred scans never own one.
            if (s->paired[comp] || (masks_only && r->limit > band_table_min_bits)) {
                r->prefixes = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*r->prefixes));
                if (s->paired[comp]) pair_prefixes(r, refine);
                else if (child->Ah) refine_prefixes(r);
                else band_prefixes(r, r->prefixes->batch,
                                   child->Al ? r->prefixes->occupied : NULL, 0);
            }
            if (masks_only) {
                mask_group *job = &s->groups[comp];
                job->scans[job->count++] = r;
                if (!child->Ah) ++job->initial;
                s->mask_scans |= 1u << i;
            } else s->ac[i] = r;
        }
    }
    // Only detached scans have a copy. Synchronous groups still borrow
    // their AC state from the child decoders until the final join.
    if (detached) free_scans(s);
    // For separate DC scans libjpeg latches only the first component's
    // quantizer in the output decoder. No later DQT passed index_scans.
    for (int i = 0; i < d->num_components; ++i) {
        jpeg_component_info *c = &d->comp_info[i];
        if (!c->quant_table) {
            int id = c->quant_tbl_no;
            if (id < 0 || id >= NUM_QUANT_TBLS || !d->quant_tbl_ptrs[id]) jpeg_fail((j_common_ptr)d);
            c->quant_table = d->quant_tbl_ptrs[id];
        }
    }
#ifdef JPEG_ROW_PREVIEW
    if (output_bytes) {
        stream->preview = can_mask ? prepare_444(d, s, starts[0], ends[0])
                                   : prepare_420(d, s, starts[0], ends[0]);
        if (stream->preview && share_luma && (!can_mask || large))
            share_initial_luma(stream->preview, s);
    }
    if (stream->preview || can_mask) resume_luma(&s->groups[0], &probe);
#endif
    if (!stream->preview && !jpeg_start_output(d, 1)) jpeg_fail((j_common_ptr)d);
    if (output_bytes && share_luma && s->groups[0].count) {
        s->parallel = mgStartLuma(s->input, &s->groups[0]);
#ifdef JPEG_ROW_PREVIEW
        if (!s->parallel) close_luma_queue(&s->groups[0]);
#endif
    } else if (output_bytes && !released && (!s->pending || !s->pending->count)) {
        mgJPEGSingleThread(s->input);
    }
    // Check every remaining DC-only component here, including luma
    // when the caller could not grant a second slot.
    for (int i = s->parallel ? 1 : 0; i < d->num_components; ++i) {
        if (s->groups[i].count && !check_group(&s->groups[i], s->input)) jpeg_fail((j_common_ptr)d);
    }
    return 1;
}
