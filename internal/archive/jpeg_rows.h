// A common 4:4:4 progressive JPEG has ten scans. Give each scan its
// own buffered libjpeg input, sharing a single iMCU row across them.
// The first scan drives output. Once it has written the DC coefficients,
// consume the same row of every later scan before the first IDCT reads it.
#include "jpeg_refine.h"
enum { row_scan_count = 10 };
typedef struct {
    struct jpeg_decompress_struct later[row_scan_count-1];
    scan_order *order;
    refinement *refine[row_scan_count-1];
    JBLOCKARRAY planes[3];
    uintptr_t input;
    JDIMENSION row;
    int plane, created;
} row_scans;

static void free_scans(row_scans *s) {
    for (int i = 0; i < s->created; ++i)
        jpeg_destroy_decompress(&s->later[i]);
}

static jvirt_barray_ptr request_row(j_common_ptr common, int pool, boolean zero,
                                    JDIMENSION width, JDIMENSION rows, JDIMENSION capacity) {
    row_scans *s = common->client_data;
    j_decompress_ptr d = (j_decompress_ptr)common;
    if (!zero || !capacity || pool != JPOOL_IMAGE || s->plane >= 3 ||
        width != (d->image_width + 7)/8 || rows != (d->image_height + 7)/8)
        ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    JBLOCKARRAY *p = &s->planes[s->plane++];
    if (!*p) *p = common->mem->alloc_barray(common, pool, width, 1);
    return (jvirt_barray_ptr)*p;
}

static JBLOCKARRAY access_row(j_common_ptr common, jvirt_barray_ptr plane,
                              JDIMENSION row, JDIMENSION count, boolean write) {
    row_scans *s = common->client_data;
    j_decompress_ptr d = (j_decompress_ptr)common;
    JBLOCKARRAY blocks = (JBLOCKARRAY)plane;
    if (count != 1 || row != s->row) ERREXIT(common, JERR_BAD_VIRTUAL_ACCESS);
    if (write && d->Ss == 0 && d->Ah == 0) {
        memset(blocks[0], 0, sizeof(JBLOCK) * ((d->image_width + 7)/8));
    } else if (!write && blocks == s->planes[0]) {
        if (row % 16 == 0 && !mgJPEGActive(s->input)) jpeg_fail(common);
        int expected = row+1 == d->total_iMCU_rows ? JPEG_SCAN_COMPLETED : JPEG_ROW_COMPLETED;
        for (int i = 0; i < row_scan_count-1; ++i) {
            j_decompress_ptr scan = &s->later[i];
            refinement *r = s->refine[i];
            if (r) {
                int plane = scan->cur_comp_info[0]->component_index;
                if (!refine_row(s->order, r, s->planes[plane][0], scan->MCUs_per_row, 1 << scan->Al))
                    jpeg_fail(common);
            } else if (jpeg_consume_input(scan) != expected) jpeg_fail(common);
        }
    }
    if (!write && blocks == s->planes[2]) ++s->row;
    return blocks;
}

// Only accept the complete interleaved DC and Y/Cr/Cb refinement script.
// A later quantization change, restart interval or unfamiliar scan order
// leaves the original stream intact for the sparse decoder.
static int index_scans(j_decompress_ptr d, JOCTET *data, size_t length,
                       JOCTET **starts, JOCTET **ends) {
    static const int script[][4] = {
        {0, 1, 5, 2}, {2, 1, 63, 1}, {1, 1, 63, 1}, {0, 6, 63, 2},
        {0, 1, 63, 0x21}, {-1, 0, 0, 0x10}, {2, 1, 63, 0x10},
        {1, 1, 63, 0x10}, {0, 1, 63, 0x10}
    };
    JOCTET *p = data, *end = data + length;
    size_t tables = 0;
    for (int i = 0; i < row_scan_count; ++i) {
        starts[i] = p;
        do {
            p = memchr(p, 0xff, end - p);
            if (!p || end - p < 2) return 0;
            p += 2;
        } while (!p[-1]); // entropy-coded FF 00
        ends[i] = p - 2;
        if (i == row_scan_count-1) return p[-1] == JPEG_EOI;
        p -= 2;
        while (end - p >= 4 && p[0] == 0xff && p[1] == 0xc4) {
            int n = (p[2] << 8) + p[3];
            if (n < 2 || end - p < n+2) return 0;
            tables += n+2;
            if (tables > 4096) return 0;
            p += n+2;
        }
        const int *spec = script[i];
        int components = spec[0] == -1 ? 3 : 1;
        int len = 6 + 2*components;
        if (end - p < len+2 || p[0] != 0xff || p[1] != 0xda || p[2] ||
            p[3] != len || p[4] != components) return 0;
        for (int j = 0; j < components; ++j) {
            int index = components == 3 ? j : spec[0];
            if (p[5+2*j] != d->comp_info[index].component_id) return 0;
        }
        p += len+2;
        if (p[-3] != spec[1] || p[-2] != spec[2] || p[-1] != spec[3]) return 0;
    }
    return 0;
}

static void start_row_scan(j_decompress_ptr d, row_scans *s) {
    d->client_data = s;
    s->plane = 0;
    d->buffered_image = TRUE;
    d->do_block_smoothing = FALSE;
    d->mem->request_virt_barray = request_row;
    d->mem->access_virt_barray = access_row;
    if (!jpeg_start_decompress(d) || s->plane != 3) jpeg_fail((j_common_ptr)d);
}

// The first header and tables are common to all scans. Append only the
// intervening Huffman definitions and each scan's own SOS. libjpeg consumes
// this scratch header synchronously, then reads the original entropy bytes.
static int prepare_rows(j_decompress_ptr d, row_scans *s, jpeg_stream *stream,
                        uint64_t size, int64_t *cost, int64_t output_bytes) {
    if (size > (16 << 20) || !size || stream->fills != 1 || d->restart_interval ||
        d->num_components != 3 || d->comps_in_scan != 3 || d->Ss || d->Se ||
        d->Ah || d->Al != 1 || d->jpeg_color_space != JCS_YCbCr) return 0;
    for (int i = 0; i < 3; ++i)
        if (d->cur_comp_info[i] != &d->comp_info[i]) return 0;
    size_t offset = d->src->next_input_byte - stream->buffer;
    if (offset < 14 || offset >= size || offset + d->src->bytes_in_buffer > size ||
        stream->buffer[offset-14] != 0xff || stream->buffer[offset-13] != 0xda ||
        stream->buffer[offset-12] || stream->buffer[offset-11] != 12) return 0;
    int64_t work = size + d->image_width * 256 + (1 << 20) + output_bytes;
    if (work >= *cost) return 0;
    s->input = stream->input;
    if (!mgReserveJPEG(s->input, work)) jpeg_fail((j_common_ptr)d);
    size_t length = size - offset, have = d->src->bytes_in_buffer;
    JOCTET *data = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, length+8);
    memset(data+length, 0, 8);
    memcpy(data, d->src->next_input_byte, have);
    if (have < length && mgReadImage(s->input, data+have, length-have) != length-have)
        jpeg_fail((j_common_ptr)d);
    d->src->next_input_byte = data;
    d->src->bytes_in_buffer = length;
    JOCTET *starts[row_scan_count], *ends[row_scan_count];
    if (!index_scans(d, data, length, starts, ends)) {
        // The compressed copy stays live while the sparse decoder replays
        // it. Reserve its worst case now, so a contended retry never needs
        // to grow a second time after dropping the first grant.
        block_store *store = d->client_data;
        if (store->dense_cost) {
            *cost = store->dense_cost;
            store->remaining = SIZE_MAX;
        }
        *cost += length;
        return 0;
    }
    JOCTET *header = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, offset + 4096);
    size_t used = offset - 14;
    memcpy(header, stream->buffer, used);
    for (int i = 1; i < row_scan_count; ++i) {
        size_t n = starts[i] - ends[i-1];
        if (used + n > offset + 4096) jpeg_fail((j_common_ptr)d);
        memcpy(header + used, ends[i-1], n);
        j_decompress_ptr child = &s->later[s->created++];
        child->err = d->err;
        jpeg_create_decompress(child);
        jpeg_mem_src(child, header, used+n);
        if (jpeg_read_header(child, TRUE) != JPEG_HEADER_OK || child->src->bytes_in_buffer ||
            child->image_width != d->image_width || child->image_height != d->image_height ||
            child->num_components != 3) jpeg_fail((j_common_ptr)d);
        size_t sos = 8 + 2*child->comps_in_scan;
        if (sos > n) jpeg_fail((j_common_ptr)d);
        used += n - sos;
        child->scale_num = 1;
        child->scale_denom = d->scale_denom;
        child->src->next_input_byte = starts[i];
        child->src->bytes_in_buffer = ends[i] - starts[i] + 2;
    }
    // Terminate each independent scan at its original marker boundary.
    for (int i = 0; i < row_scan_count-1; ++i) ends[i][1] = JPEG_EOI;
    d->src->bytes_in_buffer = ends[0] - starts[0] + 2;
    s->order = prepare_order(d);
    start_row_scan(d, s);
    for (int i = 0; i < s->created; ++i) {
        j_decompress_ptr child = &s->later[i];
        start_row_scan(child, s);
        if (child->Ss && child->Ah)
            s->refine[i] = prepare_refinement(child, starts[i+1], ends[i+1]);
    }
    if (!jpeg_start_output(d, 1)) jpeg_fail((j_common_ptr)d);
    return 1;
}
