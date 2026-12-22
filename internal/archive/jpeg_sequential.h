// One output sample per block: DC determines the pixel. Consume the
// entire AC stream, carrying predictors and partial bytes across rows.
enum { sequential_window = 32768, max_mcu_bits = 3 * 64 * (16 + 11) };

typedef struct sequential_scan {
    ac_scan *dc[3], *ac[3];
    int quant[3], predictor[3];
    ac_scan bits;
    unsigned remaining, next_rst;
    int marker;
    unsigned neutral_bits;
    uint64_t neutral;
} sequential_scan;

// A monochrome page may still have Cb and Cr blocks. Derive their
// combined zero-difference + EOB prefix from the actual four tables.
// Longer codes and nonempty blocks go through the regular decoder.
static void neutral_prefix(sequential_scan *s) {
    const ac_scan *codes[] = {s->dc[1], s->ac[1], s->dc[2], s->ac[2]};
    unsigned bits = 0;
    uint64_t prefix = 0;
    for (int i = 0; i < 4; ++i) {
        const ac_scan *r = codes[i];
        const uint8_t *zero = memchr(r->table.huffval, 0, r->base[16] + r->table.bits[16]);
        if (!zero) return;
        unsigned index = zero - r->table.huffval;
        unsigned len = 1;
        while (len <= 16 && index >= r->base[len] + r->table.bits[len]) ++len;
        if (len > 16 || bits + len > 56) return;
        prefix = (prefix << len) | (r->first[len] + index - r->base[len]);
        bits += len;
    }
    s->neutral = prefix;
    s->neutral_bits = bits;
}

static sequential_scan *prepare_sequential(j_decompress_ptr d) {
    if (d->scale_denom != 8 || d->progressive_mode || d->arith_code ||
        d->data_precision != 8 || d->comps_in_scan != d->num_components ||
        d->max_h_samp_factor != 1 || d->max_v_samp_factor != 1 ||
        d->Ss || d->Se != 63 || d->Ah || d->Al) return NULL;
    if (!(d->num_components == 1 && d->jpeg_color_space == JCS_GRAYSCALE) &&
        !(d->num_components == 3 && d->jpeg_color_space == JCS_YCbCr)) return NULL;
    // Called after jpeg_start_decompress has checked and latched the
    // quantizers and Huffman tables. Each output pixel must be one MCU.
    if (d->output_width != d->MCUs_per_row || d->output_height != d->MCU_rows_in_scan)
        return NULL;
    for (int i = 0; i < d->num_components; ++i)
        if (d->cur_comp_info[i] != &d->comp_info[i]) return NULL;

    j_common_ptr common = (j_common_ptr)d;
    sequential_scan *s = d->mem->alloc_large(common, JPOOL_IMAGE, sizeof(*s));
    memset(s, 0, sizeof(*s));
    s->remaining = d->restart_interval ? d->restart_interval : UINT32_MAX;
    s->bits.data = d->mem->alloc_large(common, JPOOL_IMAGE, sequential_window + 8);
    for (int i = 0; i < d->num_components; ++i) {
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
    if (d->num_components == 3) neutral_prefix(s);
    return s;
}

static int next_byte(j_decompress_ptr d) {
    if (!d->src->bytes_in_buffer) jpeg_fill(d);
    --d->src->bytes_in_buffer;
    return *d->src->next_input_byte++;
}

// Refill only between MCUs. Slide the unread suffix, retaining any
// partial byte. FF 00 stuffing and markers can straddle source fills.
static void fill_sequential(j_decompress_ptr d, sequential_scan *s) {
    struct jpeg_source_mgr *src = d->src;
    ac_scan *r = &s->bits;
    size_t used = (r->limit >> 3) - (r->bit >> 3);
    memmove(r->data, r->data + (r->bit >> 3), used);
    r->bit &= 7;
    while (used < sequential_window) {
        if (!src->bytes_in_buffer) jpeg_fill(d);
        const JOCTET *p = src->next_input_byte;
        size_t n = src->bytes_in_buffer;
        if (n > sequential_window-used) n = sequential_window-used;
        const JOCTET *ff = memchr(p, 0xff, n);
        if (ff) n = ff-p;
        memcpy(r->data+used, p, n);
        used += n;
        src->next_input_byte += n;
        src->bytes_in_buffer -= n;
        if (!ff) continue;
        next_byte(d);
        int marker = next_byte(d);
        if (marker) {
            while (marker == 0xff) marker = next_byte(d);
            if (!marker) jpeg_fail((j_common_ptr)d);
            s->marker = marker;
            break;
        }
        r->data[used++] = 0xff;
    }
    memset(r->data+used, 0, 8);
    r->limit = used*8;
}

static int end_segment(j_decompress_ptr d, sequential_scan *s) {
    ac_scan *r = &s->bits;
    if (r->limit - r->bit > 7) return 0;
    if (!s->marker) fill_sequential(d, s);
    return r->limit - r->bit <= 7 ? s->marker : 0;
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

static int sequential_rgba(j_decompress_ptr d, sequential_scan *s, JSAMPROW out) {
    jpeg_stream *stream = (jpeg_stream *)d->src;
    if (d->output_scanline % 16 == 0 && !mgImageActive(stream->input)) return 0;
    ac_scan *row = &s->bits;
    for (JDIMENSION x = 0; x < d->output_width; ++x) {
        if (!s->remaining) {
            if (end_segment(d, s) != JPEG_RST0 + (int)(s->next_rst++ % 8)) return 0;
            s->marker = 0;
            row->bit = row->limit = 0;
            s->remaining = d->restart_interval;
            memset(s->predictor, 0, sizeof(s->predictor));
        }
        --s->remaining;
        if (!s->marker && row->limit - row->bit < max_mcu_bits)
            fill_sequential(d, s);
        unsigned bit = row->bit;
        int sample[3];
        int gray = d->num_components == 1;
        for (int i = 0; i < d->num_components; ++i) {
            if (bit >= row->limit) return 0;
            uint64_t bits = peek_bits(row, bit);
            unsigned entry = huffman_code(s->dc[i], bits);
            unsigned len = entry >> 8, size = entry & 255;
            if (!len || size > 11) return 0;
            if (size) {
                int diff = (bits << len) >> (64-size);
                if (diff < (1 << (size-1))) diff += 1 - (1 << size);
                s->predictor[i] += diff;
            }
            bit += len + size;
            if (!skip_sequential_ac(s->ac[i], row, &bit)) return 0;
            if (s->predictor[i] < -1024 || s->predictor[i] > 1023) return 0;
            sample[i] = clamp_sample(128 + ((s->predictor[i]*s->quant[i]+4) >> 3));
            unsigned n = s->neutral_bits;
            if (i == 0 && n && !s->predictor[1] && !s->predictor[2] &&
                row->limit - bit >= n && peek_bits(row, bit) >> (64-n) == s->neutral) {
                bit += n;
                gray = 1;
                break;
            }
        }
        row->bit = bit;
        if (gray) {
            memset(out, sample[0], 3);
            out[3] = 255;
            out += 4;
            continue;
        }
        // Match libjpeg's fixed-point YCbCr rounding after the 1x1 IDCT.
        int y = sample[0], cb = sample[1]-128, cr = sample[2]-128;
        *out++ = clamp_sample(y + ((91881*cr + 32768) >> 16));
        *out++ = clamp_sample(y + ((-22554*cb - 46802*cr + 32768) >> 16));
        *out++ = clamp_sample(y + ((116130*cb + 32768) >> 16));
        *out++ = 255;
    }
    if (++d->output_scanline == d->output_height) {
        int marker = end_segment(d, s);
        while (marker == JPEG_COM || (marker >= JPEG_APP0 && marker <= JPEG_APP0+15)) {
            int n = next_byte(d) << 8;
            n += next_byte(d);
            if (n < 2) return 0;
            jpeg_skip(d, n-2);
            if (next_byte(d) != 0xff) return 0;
            do marker = next_byte(d); while (marker == 0xff);
        }
        if (marker != JPEG_EOI) return 0;
    }
    return 1;
}
