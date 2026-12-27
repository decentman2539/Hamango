// Give each progressive scan its own buffered libjpeg input, sharing
// a single iMCU row across them. Bound the number of decoder contexts.
// The first scan drives output. Once it has written the DC coefficients,
// consume the same row of each scan needed for reconstruction before IDCT.
#include "jpeg_scans.h"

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

// Read-ahead and final verification must agree on which prefix table
// describes a scan. Only a later refinement needs occupied positions.
static void prepare_mask_table(ac_scan *r, j_decompress_ptr scan) {
    if (scan->Ah) refine_prefixes(r);
    else band_prefixes(r, r->prefixes->batch, scan->Al ? r->prefixes->occupied : NULL, 0);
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

// Decide once how this scan will be consumed: deferred validation,
// a mask group, signed row coefficients, or libjpeg (the default).
static void prepare_row_ac(j_decompress_ptr d, row_scans *s, const row_index *index,
                           int i, unsigned partial, int detached) {
    j_decompress_ptr child = &s->later[i];
    int comp = child->cur_comp_info[0]->component_index;
    int whole = d->scale_denom == 8 && !(partial & (1u << comp));
    int masks_only = whole && square_idct(&d->comp_info[comp], 1);
    int refine = full_ac_refinement(child);
    // check_scan requires all bits down to zero. Without partial
    // refinements this initial scan has exactly one whole-band partner.
    int pair = whole && !masks_only &&
               child->Ss == 1 && child->Se == 63 && !child->Ah && child->Al == 1;
    if (!masks_only && !pair && !full_ac_band(child) && !refine) return;
    if (refine && !masks_only && !s->paired[comp] && !s->order) s->order = prepare_order(d);
    ac_scan *r = prepare_ac(child, index->starts[i+1], index->ends[i+1]);
    if (pair) s->paired[comp] = r;
    if (detached) {
        s->pending->scans[s->pending->count++] = *r;
        return;
    }
    r->limit = unstuff_bits(r->data, r->limit/8);
    // At most one 16 KiB table per AC scan within the row workspace.
    if (s->paired[comp] || (masks_only && r->limit > band_table_min_bits)) {
        r->prefixes = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*r->prefixes));
        if (s->paired[comp]) pair_prefixes(r, refine);
        else prepare_mask_table(r, child);
    }
    if (masks_only) {
        mask_group *job = &s->groups[comp];
        job->scans[job->count++] = r;
        if (!child->Ah) ++job->initial;
        s->mask_scans |= 1u << i;
    } else s->ac[i] = r;
}

// Read all child headers before overwriting any marker. A partial
// refinement anywhere rules out mask-only decoding for that component.
static void start_row_scans(j_decompress_ptr d, row_scans *s, jpeg_stream *stream,
                            const JOCTET *first, row_index *index) {
    int count = index->count;
    JOCTET **starts = index->starts, **ends = index->ends;
    int detached = s->pending != NULL;
    unsigned partial = 0;
    size_t used = first - stream->buffer;
    size_t capacity = used + max_row_tables + max_row_sos;
    JOCTET *header = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, capacity);
    memcpy(header, stream->buffer, used);
    for (int i = 1; i < count; ++i) {
        j_decompress_ptr child = &s->later[s->created++];
        child->err = d->err;
        scan_header(d, child, index, i, header, capacity, &used);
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
        prepare_row_ac(d, s, index, i, partial, detached);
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
}

static int share_luma_scan(j_decompress_ptr d, uint64_t size, int can_mask, int may_defer) {
    // Gray and 4:4:4 have less work to overlap than subsampled color.
    // A synchronous gray preview can check AC while libjpeg renders DC.
    if (d->num_components == 1) return can_mask && !may_defer && size >= (1 << 20);
    return size >= (square_idct(&d->comp_info[1], 1) ? 1 << 20 : 64 << 10);
}

// Start a worker only after the final layout and all scan states
// are known. Ungranted groups are checked by the calling thread.
static void start_row_output(j_decompress_ptr d, row_scans *s, jpeg_stream *stream,
                             int share_luma, int release_unused) {
    if (!stream->preview && !jpeg_start_output(d, 1)) jpeg_fail((j_common_ptr)d);
    if (share_luma && s->groups[0].count) {
        s->parallel = mgStartLuma(s->input, &s->groups[0]);
#ifdef JPEG_ROW_PREVIEW
        if (!s->parallel) close_luma_queue(&s->groups[0]);
#endif
    } else if (release_unused && (!s->pending || !s->pending->count)) {
        mgJPEGSingleThread(s->input);
    }
    // Check every remaining DC-only component here, including luma
    // when the caller could not grant a second slot.
    for (int i = s->parallel ? 1 : 0; i < d->num_components; ++i) {
        if (s->groups[i].count && !check_group(&s->groups[i], s->input)) jpeg_fail((j_common_ptr)d);
    }
}

// 1: row decoding is committed. 0: replay with the full-frame budget.
// -1: truncated entropy data; do not try to decode the frame again.
static int prepare_rows(j_decompress_ptr d, row_scans *s, jpeg_stream *stream,
                        uint64_t size, int64_t *cost, int64_t output_bytes) {
    const JOCTET *first = row_header(d, stream, size);
    if (!first) return 0;
    int64_t work = size + d->image_width * 256 + (1 << 20) + output_bytes;
    // Sparse storage can grow beyond its initial estimate. Prefer the
    // predictable row workspace when it beats that full reservation.
    block_store *store = d->client_data;
    if (work >= *cost && work >= store->dense_cost) return 0;
    s->input = stream->input;
    if (!mgReserveJPEG(s->input, work)) jpeg_fail((j_common_ptr)d);
    size_t length = size - (d->src->next_input_byte - stream->buffer);
    size_t have = d->src->bytes_in_buffer;
    int can_mask = d->scale_denom == 8 && compact_blocks(d);
    if (s->may_defer && can_mask && d->comps_in_scan == d->num_components && !d->Al) {
        s->pending = malloc(sizeof(pending_bands) + length + 8);
        if (s->pending) s->pending->count = 0;
    }
    int share_luma = output_bytes && share_luma_scan(d, size, can_mask, s->may_defer);
    int released = output_bytes && can_mask && !s->pending && !share_luma;
    if (released) mgJPEGSingleThread(s->input);
    JOCTET *data = s->pending ? s->pending->data :
        d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, length+8);
    memset(data+length, 0, 8);
    memcpy(data, d->src->next_input_byte, have);
    row_index index = {0};
#ifdef JPEG_ROW_PREVIEW
    luma_probe probe = {
        .d = d, .header = stream->buffer, .first = first, .index = &index,
        .data = data, .have = have, .length = length
    };
    int large = length >= (4u << 20);
    // With 1x1 transforms on all three components the Y masks can be
    // resumed independently of the 4:2:0 reconstruction kernel.
    if (share_luma && !s->may_defer && large &&
        d->Al <= 1 && ((can_mask && d->comps_in_scan == 3) ||
                       (layout_420(d) && saturating_2x2()))) {
        read_with_probe(&probe, s->input);
    } else
#endif
    if (have < length && mgReadImage(s->input, data+have, length-have) != length-have)
        jpeg_fail((j_common_ptr)d);
    d->src->next_input_byte = data;
    d->src->bytes_in_buffer = length;
    int count = index_scans(d, first, data, data+length, &index, 0);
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
    start_row_scans(d, s, stream, first, &index);
#ifdef JPEG_ROW_PREVIEW
    if (output_bytes) {
        stream->preview = can_mask ? prepare_444(d, s, index.starts[0], index.ends[0])
                                   : prepare_420(d, s, index.starts[0], index.ends[0]);
        if (stream->preview && share_luma && (!can_mask || large))
            share_initial_luma(stream->preview, s);
    }
    if (stream->preview || can_mask) resume_luma(&s->groups[0], &probe);
#endif
    start_row_output(d, s, stream, share_luma, output_bytes && !released);
    return 1;
}

static int finish_rows(j_decompress_ptr d, row_scans *scans, const jpeg_stream *stream) {
    if (scans->row != d->total_iMCU_rows || (!stream->preview && !jpeg_finish_output(d))) return 0;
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
        if (!mgJoinLuma(scans->input, 1)) return 0;
    }
    return 1;
}
