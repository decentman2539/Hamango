// ITU T.81 Annex G. Share bounded Huffman lookups and bit reads between
// full-band AC refinement and validation of full-precision AC scans.
// index_scans excludes restart markers and checks the progression first.
static const uint8_t zigzag[64] = {
     0, 1, 8,16, 9, 2, 3,10,17,24,32,25,18,11, 4, 5,
    12,19,26,33,40,48,41,34,27,20,13, 6, 7,14,21,28,
    35,42,49,56,57,50,43,36,29,22,15,23,30,37,44,51,
    58,59,52,45,38,31,39,46,53,60,61,54,47,55,62,63
};

enum { lookup_bits = 10 };
typedef struct {
    uint16_t codes[1 << lookup_bits];
    unsigned first[17], base[17];
    JHUFF_TBL table;
    JOCTET *data;
    unsigned start, end, blocks;
    unsigned bit, limit, run;
} ac_scan;

static ac_scan *prepare_ac(j_decompress_ptr d, JOCTET *p, JOCTET *end) {
    int id = d->cur_comp_info[0]->ac_tbl_no;
    if (id < 0 || id >= NUM_HUFF_TBLS || !d->ac_huff_tbl_ptrs[id])
        jpeg_fail((j_common_ptr)d);
    ac_scan *r = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*r));
    memset(r, 0, sizeof(*r));
    r->table = *d->ac_huff_tbl_ptrs[id];
    r->start = d->Ss;
    r->end = d->Se;
    jpeg_component_info *c = d->cur_comp_info[0];
    r->blocks = c->width_in_blocks * c->height_in_blocks;
    // Expand only short prefixes. Longer codes share the canonical ranges
    // defined by the DHT instead of requiring a full 16-bit table per scan.
    unsigned code = 0, symbol = 0;
    for (unsigned len = 1; len <= 16; ++len) {
        code *= 2;
        r->first[len] = code;
        r->base[len] = symbol;
        unsigned count = r->table.bits[len];
        if (code+count >= (1u << len) || symbol+count > 256) jpeg_fail((j_common_ptr)d);
        if (len <= lookup_bits) {
            unsigned repeat = 1u << (lookup_bits-len);
            for (unsigned i = 0; i < count; ++i) {
                uint16_t entry = (len << 8) | r->table.huffval[symbol+i];
                for (unsigned j = 0; j < repeat; ++j)
                    r->codes[(code+i)*repeat+j] = entry;
            }
        }
        code += count;
        symbol += count;
    }

    r->data = p;
    r->limit = (end-p)*8;
    return r;
}

// index_scans has already checked that every FF is followed by 00.
// Compact only when consuming the scan, off the request path if deferred.
static void unstuff_ac(ac_scan *r) {
    JOCTET *p = r->data, *end = p + r->limit/8;
    JOCTET *out = p;
    while (p < end) {
        JOCTET *ff = memchr(p, 0xff, end-p);
        size_t n = ff ? ff-p+1 : end-p;
        if (p != out) memmove(out, p, n);
        out += n;
        if (!ff) break;
        p = ff+2;
    }
    r->limit = (out-r->data)*8;
}

static inline unsigned ac_code(const ac_scan *r, uint64_t bits) {
    unsigned entry = r->codes[bits >> (64-lookup_bits)];
    if (entry) return entry;
    for (unsigned len = lookup_bits+1; len <= 16; ++len) {
        unsigned offset = (unsigned)(bits >> (64-len)) - r->first[len];
        if (offset < r->table.bits[len])
            return (len << 8) | r->table.huffval[r->base[len]+offset];
    }
    return 0;
}

// Up to 56 lookahead bits. The last load may include the next marker
// or the padding on the shared buffer. Only consumed bits count.
static inline uint64_t peek_bits(const ac_scan *r, unsigned bit) {
    uint64_t word;
    memcpy(&word, r->data + bit/8, sizeof(word));
#if __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    word = __builtin_bswap64(word);
#endif
    return word << (bit % 8);
}

// For a 1x1 IDCT, AC amplitudes never affect the pixels. With no later
// refinements we only need their lengths. Pack consecutive ordinary
// symbols as (coefficient positions, bits). The last amplitude may extend
// beyond the prefix, but every Huffman code must fit inside it.
enum { band_bits = 12 };
static void band_prefixes(const ac_scan *r, uint16_t *table, unsigned width) {
    for (unsigned i = 0; i < (1u << band_bits); ++i) {
        uint64_t bits = (uint64_t)i << (64-band_bits);
        unsigned positions = 0, used = 0;
        while (used < band_bits) {
            unsigned entry = ac_code(r, bits << used);
            unsigned len = entry >> 8, size = entry & 15, count = 1 + ((entry >> 4) & 15);
            if (!len || used + len > band_bits || !size || size > 10 || positions + count > width) break;
            positions += count;
            used += len + size;
        }
        table[i] = (positions << 8) | used;
    }
}

// A full-precision band is transmitted exactly once. Decode into the
// current row, or validate without writing coefficients for a 1x1 IDCT.
// EOB runs include the current block and may extend into the next row.
static inline int band_blocks(ac_scan *r, JBLOCKROW blocks,
                              unsigned count, const uint16_t *table) {
    unsigned first = r->start, last = r->end;
    unsigned bit = r->bit, run = r->run;
    for (unsigned x = 0; x < count; ++x) {
        if (run) {
            --run;
            continue;
        }
        unsigned k = first;
        while (k <= last) {
            if (bit >= r->limit) return 0;
            uint64_t bits = peek_bits(r, bit);
            if (table) {
                unsigned batch = table[bits >> (64-band_bits)];
                if (batch && k + (batch >> 8) <= last + 1) {
                    k += batch >> 8;
                    bit += batch & 255;
                    continue;
                }
            }
            unsigned entry = ac_code(r, bits);
            unsigned len = entry >> 8, size = entry & 15, n = (entry >> 4) & 15;
            if (!len || size > 10) return 0;
            bits <<= len;
            bit += len;
            if (!size && n < 15) {
                run = (1u << n) + (n ? bits >> (64-n) : 0) - 1;
                bit += n;
                break;
            }
            k += n;
            if (k > last) return 0;
            // ZRL skips 16 zeros. For a nonzero coefficient, extend
            // the JPEG amplitude to a signed value (T.81, F.2.2.1).
            if (blocks && size) {
                int value = bits >> (64-size);
                if (value < (1 << (size-1))) value += 1 - (1 << size);
                blocks[x][zigzag[k]] = value;
            }
            ++k;
            bit += size;
        }
    }
    r->bit = bit;
    r->run = run;
    return bit <= r->limit;
}

static int ac_complete(const ac_scan *r) {
    return !r->run && r->bit <= r->limit && r->limit - r->bit <= 7;
}

static int validate_band(ac_scan *r, uintptr_t input) {
    unstuff_ac(r);
    unsigned blocks = r->blocks;
    uint16_t table[1 << band_bits] = {0};
    if (r->limit > 32768) band_prefixes(r, table, r->end - r->start + 1);
    while (blocks) {
        unsigned count = blocks < 4096 ? blocks : 4096;
        if (!mgImageActive(input) || !band_blocks(r, NULL, count, table)) return 0;
        blocks -= count;
    }
    return ac_complete(r);
}

// Map each byte of the natural-order nonzero mask into zigzag positions.
typedef struct { uint64_t mask[8][256]; } scan_order;

static scan_order *prepare_order(j_decompress_ptr d) {
    scan_order *order = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*order));
    memset(order, 0, sizeof(*order));
    for (int k = 1; k < 64; ++k) {
        unsigned i = zigzag[k];
        order->mask[i/8][1 << (i%8)] = UINT64_C(1) << k;
    }
    for (int i = 0; i < 8; ++i)
        for (int j = 1; j < 256; ++j)
            order->mask[i][j] = order->mask[i][j & (j-1)] | order->mask[i][j & -j];
    return order;
}

static inline uint64_t ordered(const scan_order *order, uint64_t mask) {
    uint64_t bits = 0;
    for (int i = 0; i < 8; ++i)
        bits |= order->mask[i][(mask >> (i*8)) & 255];
    return bits;
}

static int refine_row(const scan_order *order, ac_scan *r, JBLOCKROW blocks, unsigned width, int step) {
    unsigned bit = r->bit, run = r->run;
    for (unsigned x = 0; x < width; ++x) {
        JCOEF *block = blocks[x];
        uint64_t mask = nonzero_ac(block);
        if (run && !mask) {
            --run;
            continue;
        }
        uint64_t old = ordered(order, mask);
        unsigned k = 1;
        while (k < 64) {
            int zeros = 64, value = 0;
            if (!run) {
                if (bit >= r->limit) return 0;
                uint64_t bits = peek_bits(r, bit);
                unsigned entry = ac_code(r, bits);
                unsigned len = entry >> 8, size = entry & 15, n = (entry >> 4) & 15;
                if (!len || size > 1) return 0;
                bits <<= len;
                bit += len;
                if (size) {
                    zeros = n;
                    value = (bits >> 63) ? step : -step;
                    ++bit;
                } else if (n == 15) {
                    zeros = 15; // ZRL leaves the sixteenth position zero too.
                } else {
                    // An EOB run includes this block and has n extra bits.
                    run = (1u << n) + (n ? bits >> (64-n) : 0);
                    bit += n;
                }
                if (bit > r->limit) return 0;
            }
            // Correction bits apply only to coefficients that were
            // already present. Each occupied position before the target
            // moves it one step further. An EOB corrects the whole tail.
            unsigned target = k + zeros;
            while (old) {
                unsigned next = __builtin_ctzll(old);
                if (next > target) break;
                if (bit >= r->limit) return 0;
                JCOEF *v = &block[zigzag[next]];
                int up = (r->data[bit/8] >> (7-bit%8)) & 1;
                *v += up * (*v < 0 ? -step : step);
                ++bit;
                ++target;
                old &= old - 1;
            }
            if (run) break;
            if (target >= 64) return 0;
            block[zigzag[target]] = value;
            k = target+1;
        }
        if (run) --run;
    }
    r->bit = bit;
    r->run = run;
    return bit <= r->limit;
}
