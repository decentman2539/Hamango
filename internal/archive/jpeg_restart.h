// A sequential 4:4:4 JPEG with a restart per MCU row has independent
// predictors and a byte boundary at every row. At 1/8 size each block
// contributes just its DC sample. Still consume every AC code and amplitude.
typedef struct restart_rows {
    ac_scan *dc[3], *ac[3];
    int quant[3];
    ac_scan row;
    size_t capacity;
} restart_rows;

static restart_rows *prepare_restart_rows(j_decompress_ptr d) {
    if (d->scale_denom != 8 || d->progressive_mode || d->arith_code ||
        d->data_precision != 8 || d->jpeg_color_space != JCS_YCbCr ||
        d->num_components != 3 || d->comps_in_scan != 3 ||
        d->max_h_samp_factor != 1 || d->max_v_samp_factor != 1 ||
        d->restart_interval != d->output_width || d->Ss || d->Se != 63 ||
        d->Ah || d->Al) return NULL;
    // Called after jpeg_start_decompress has checked and latched the
    // quantizers and Huffman tables. Each output pixel must be one MCU.
    if (d->output_width != d->MCUs_per_row || d->output_height != d->MCU_rows_in_scan)
        return NULL;
    for (int i = 0; i < 3; ++i)
        if (d->cur_comp_info[i] != &d->comp_info[i]) return NULL;

    j_common_ptr common = (j_common_ptr)d;
    restart_rows *s = d->mem->alloc_large(common, JPOOL_IMAGE, sizeof(*s));
    memset(s, 0, sizeof(*s));
    // 16 code bits + 11 amplitude bits per coefficient, before stuffing.
    // At most 81 bytes per source column plus padding, within the
    // sequential scanline grant (128 per column and 1 MiB of scratch).
    s->capacity = d->output_width * 3 * 64 * 27 / 8;
    s->row.data = d->mem->alloc_large(common, JPOOL_IMAGE, s->capacity + 8);
    for (int i = 0; i < 3; ++i) {
        jpeg_component_info *c = &d->comp_info[i];
        s->quant[i] = c->quant_table->quantval[0];
        s->dc[i] = huffman_table(d, d->dc_huff_tbl_ptrs[c->dc_tbl_no]);
        for (int j = 0; j < i; ++j)
            if (d->comp_info[j].ac_tbl_no == c->ac_tbl_no) s->ac[i] = s->ac[j];
        if (!s->ac[i]) {
            ac_scan *r = huffman_table(d, d->ac_huff_tbl_ptrs[c->ac_tbl_no]);
            r->prefixes = d->mem->alloc_large(common, JPOOL_IMAGE, sizeof(*r->prefixes));
            band_prefixes(r, r->prefixes->batch, NULL, 1);
            s->ac[i] = r;
        }
    }
    return s;
}

static int next_byte(j_decompress_ptr d) {
    if (!d->src->bytes_in_buffer) jpeg_fill(d);
    --d->src->bytes_in_buffer;
    return *d->src->next_input_byte++;
}

// The marker or its fill bytes can straddle any number of input buffers.
// Remove FF 00 stuffing as the row is copied, and pad for peek_bits.
static int read_segment(j_decompress_ptr d, restart_rows *s) {
    struct jpeg_source_mgr *src = d->src;
    size_t used = 0;
    for (;;) {
        if (!src->bytes_in_buffer) jpeg_fill(d);
        const JOCTET *p = src->next_input_byte;
        const JOCTET *ff = memchr(p, 0xff, src->bytes_in_buffer);
        size_t n = ff ? (size_t)(ff-p) : src->bytes_in_buffer;
        if (n > s->capacity-used) return 0;
        memcpy(s->row.data+used, p, n);
        used += n;
        src->next_input_byte += n;
        src->bytes_in_buffer -= n;
        if (!ff) continue;
        next_byte(d);
        int marker = next_byte(d);
        if (marker) {
            while (marker == 0xff) marker = next_byte(d);
            memset(s->row.data+used, 0, 8);
            s->row.limit = used*8;
            return marker;
        }
        if (used == s->capacity) return 0;
        s->row.data[used++] = 0xff;
    }
}

static inline int skip_sequential_ac(const ac_scan *r, const ac_scan *row, unsigned *offset) {
    unsigned bit = *offset, k = 1;
    while (k < 64) {
        if (bit >= row->limit) return 0;
        uint64_t bits = peek_bits(row, bit);
        unsigned batch = r->prefixes->batch[bits >> (64-band_bits)];
        unsigned next = k + ((batch >> 8) & 127);
        if (batch && next < 64) {
            bit += batch & 255;
            k = next;
            if (batch & 0x8000) break;
        } else {
            unsigned entry = huffman_code(r, bits);
            unsigned len = entry >> 8, size = entry & 15, run = (entry >> 4) & 15;
            if (!len || size > 10 || (!size && run && run != 15)) return 0;
            bit += len + size;
            if (!size && !run) break;
            k += run+1;
        }
    }
    *offset = bit;
    return k <= 64 && bit <= row->limit;
}

static inline int clamp_sample(int x) {
    return x < 0 ? 0 : (x > 255 ? 255 : x);
}

static int restart_rgba(j_decompress_ptr d, restart_rows *s, JSAMPROW out) {
    jpeg_stream *stream = (jpeg_stream *)d->src;
    if (d->output_scanline % 16 == 0 && !mgImageActive(stream->input)) return 0;
    int last = d->output_scanline + 1 == d->output_height;
    int marker = read_segment(d, s);
    if (last) {
        while (marker == JPEG_COM || (marker >= JPEG_APP0 && marker <= JPEG_APP0+15)) {
            int n = next_byte(d) << 8;
            n += next_byte(d);
            if (n < 2) return 0;
            jpeg_skip(d, n-2);
            if (next_byte(d) != 0xff) return 0;
            do marker = next_byte(d); while (marker == 0xff);
        }
        if (marker != JPEG_EOI) return 0;
    } else if (marker != JPEG_RST0 + (int)(d->output_scanline % 8)) return 0;

    int dc[3] = {0};
    unsigned bit = 0;
    const ac_scan *row = &s->row;
    for (JDIMENSION x = 0; x < d->output_width; ++x) {
        int sample[3];
        for (int i = 0; i < 3; ++i) {
            if (bit >= row->limit) return 0;
            uint64_t bits = peek_bits(row, bit);
            unsigned entry = huffman_code(s->dc[i], bits);
            unsigned len = entry >> 8, size = entry & 255;
            if (!len || size > 11) return 0;
            if (size) {
                int diff = (bits << len) >> (64-size);
                if (diff < (1 << (size-1))) diff += 1 - (1 << size);
                dc[i] += diff;
            }
            bit += len + size;
            if (!skip_sequential_ac(s->ac[i], row, &bit)) return 0;
            if (dc[i] < -1024 || dc[i] > 1023) return 0;
            sample[i] = clamp_sample(128 + ((dc[i]*s->quant[i]+4) >> 3));
        }
        // Match libjpeg's fixed-point YCbCr rounding after the 1x1 IDCT.
        int y = sample[0], cb = sample[1]-128, cr = sample[2]-128;
        *out++ = clamp_sample(y + ((91881*cr + 32768) >> 16));
        *out++ = clamp_sample(y + ((-22554*cb - 46802*cr + 32768) >> 16));
        *out++ = clamp_sample(y + ((116130*cb + 32768) >> 16));
        *out++ = 255;
    }
    ++d->output_scanline;
    return row->limit - bit <= 7;
}
