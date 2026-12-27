// Index progressive scans before any in-place changes to the input.
// The read-ahead worker and final decoder use the same progression
// checks and replay identical Huffman tables into child decoders.
enum { max_row_scans = 16, max_row_tables = 4096, max_row_sos = 8 + 2*3 };

// Return the first SOS only when it is safe to try the row decoder.
// A NULL result leaves the stream untouched for full-frame decoding.
static const JOCTET *row_header(j_decompress_ptr d, const jpeg_stream *stream, uint64_t size) {
    // jpegBufferSize passes zero for unknown or oversized compressed inputs.
    if (!size || stream->fills > 2 || d->restart_interval ||
        !d->progressive_mode || d->arith_code || sizeof(JCOEF) != 2 ||
        d->Ss || d->Se || d->Ah || d->comps_in_scan < 1 ||
        d->comps_in_scan > d->num_components) return NULL;
    if (d->num_components == 1 && d->jpeg_color_space == JCS_GRAYSCALE) {
        if (d->max_h_samp_factor > 2 || d->max_v_samp_factor != 1) return NULL;
    } else if (d->num_components == 3 && d->jpeg_color_space == JCS_YCbCr) {
        if (d->max_h_samp_factor > 2 || d->max_v_samp_factor > 2 ||
            d->comp_info[1].h_samp_factor != 1 || d->comp_info[1].v_samp_factor != 1 ||
            d->comp_info[2].h_samp_factor != 1 || d->comp_info[2].v_samp_factor != 1)
            return NULL;
    } else return NULL;
    size_t offset = d->src->next_input_byte - stream->buffer;
    size_t sos_size = 8 + 2*d->comps_in_scan;
    if (offset < sos_size || offset >= size || offset + d->src->bytes_in_buffer > size) return NULL;
    const JOCTET *first = stream->buffer + offset - sos_size;
    if (first[0] != 0xff || first[1] != 0xda || first[2] ||
        first[3] != sos_size-2 || first[4] != d->comps_in_scan) return NULL;
    return first;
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
