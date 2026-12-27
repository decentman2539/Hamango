// ITU T.81 Annexes F and G. Sequential and progressive
// scans share bounded Huffman lookups and bit reads. For progressive
// scans index_scans excludes restart markers and checks the progression.
static const uint8_t zigzag[64] = {
     0, 1, 8,16, 9, 2, 3,10,17,24,32,25,18,11, 4, 5,
    12,19,26,33,40,48,41,34,27,20,13, 6, 7,14,21,28,
    35,42,49,56,57,50,43,36,29,22,15,23,30,37,44,51,
    58,59,52,45,38,31,39,46,53,60,61,54,47,55,62,63
};

enum {
    lookup_bits = 10, band_bits = 12, band_entries = 1 << band_bits,
    narrow_bits = 10, narrow_width = 5,
    refine_bits = 9, refine_slots = 4, refine_entries = 1 << (refine_bits + refine_slots),
    band_table_min_bits = 4096*8
};
typedef union {
    struct { uint16_t batch[band_entries], occupied[band_entries]; };
    uint16_t narrow[narrow_width << narrow_bits];
    uint16_t refine[refine_entries];
    uint32_t paired[1 << lookup_bits];
} mask_prefixes;

typedef struct {
    uint16_t codes[1 << lookup_bits];
    unsigned first[17], base[17];
    JHUFF_TBL table;
    JOCTET *data;
    unsigned start, end, blocks;
    unsigned bit, limit, run;
    mask_prefixes *prefixes;
} ac_scan;

static ac_scan *huffman_table(j_decompress_ptr d, const JHUFF_TBL *table) {
    ac_scan *r = d->mem->alloc_large((j_common_ptr)d, JPOOL_IMAGE, sizeof(*r));
    memset(r, 0, sizeof(*r));
    r->table = *table;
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

    return r;
}

static ac_scan *prepare_ac(j_decompress_ptr d, JOCTET *p, JOCTET *end) {
    int id = d->cur_comp_info[0]->ac_tbl_no;
    if (id < 0 || id >= NUM_HUFF_TBLS || !d->ac_huff_tbl_ptrs[id])
        jpeg_fail((j_common_ptr)d);
    ac_scan *r = huffman_table(d, d->ac_huff_tbl_ptrs[id]);
    r->start = d->Ss;
    r->end = d->Se;
    jpeg_component_info *c = d->cur_comp_info[0];
    r->blocks = c->width_in_blocks * c->height_in_blocks;
    r->data = p;
    r->limit = (end-p)*8;
    return r;
}

// index_scans has already checked that every FF is followed by 00.
// Compact only when consuming the scan, off the request path if deferred.
static unsigned unstuff_bits(JOCTET *data, size_t bytes) {
    JOCTET *p = data, *end = data + bytes;
    JOCTET *out = p;
    while (p < end) {
        JOCTET *ff = memchr(p, 0xff, end-p);
        size_t n = ff ? ff-p+1 : end-p;
        if (p != out) memmove(out, p, n);
        out += n;
        if (!ff) break;
        p = ff+2;
    }
    return (out-data)*8;
}

static inline unsigned huffman_code(const ac_scan *r, uint64_t bits) {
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

// AC amplitudes use the complement of the positive value for negatives.
// size is nonzero and bits starts immediately after the Huffman code.
static inline int ac_amplitude(uint64_t bits, unsigned size) {
    int value = bits >> (64-size);
    if (value < (1 << (size-1))) value += 1 - (1 << size);
    return value;
}

static inline unsigned eob_run(uint64_t bits, unsigned n) {
    return (1u << n) + (n ? bits >> (64-n) : 0);
}

// A batch stores bits consumed (5), positions advanced (6)
// and an optional EOB run (5). Count the EOB as requiring one slot:
// after a full block a following EOB belongs to the next block.
// The final amplitude may extend beyond the prefix. Sequential scans
// allow only single-block EOB; longer progressive runs decode singly.
static void band_prefixes(const ac_scan *r, uint16_t *table, uint16_t *occupied, int sequential) {
    unsigned width = sequential ? 63 : r->end - r->start + 1;
    if (occupied && width > 16) width = 16;
    // In a short band (typically 1..5), many prefixes straddle the
    // block boundary. Include the starting offset in the table index
    // so that even those lookups can consume the exact remaining slots.
    // Standalone validation has only the caller's smaller batch table.
    int narrow = !sequential && r->prefixes && width <= narrow_width;
    unsigned depth = narrow ? narrow_bits : band_bits;
    unsigned entries = narrow ? width << depth : band_entries;
    unsigned run_bits = sequential ? 0 : narrow ? 2 : 4;
    for (unsigned i = 0; i < entries; ++i) {
        uint64_t bits = (uint64_t)i << (64-depth);
        unsigned positions = i >> depth, used = 0, mask = 0, eob = 0;
        while (used < depth && positions < width) {
            unsigned entry = huffman_code(r, bits << used);
            unsigned len = entry >> 8, size = entry & 15, zeros = (entry >> 4) & 15;
            if (!len || used + len > depth || size > 10) break;
            if (!size && zeros < 15) {
                if (zeros > run_bits || used + len + zeros > depth) break;
                used += len;
                eob = (1u << zeros) + (zeros ? (bits << used) >> (64-zeros) : 0);
                used += zeros;
                ++positions;
                break;
            }
            if (positions + zeros >= width) break;
            positions += zeros + 1;
            if (occupied && size) mask |= 1u << (positions-1);
            used += len + size;
        }
        if (narrow) {
            // Five positions, three bits each for completed blocks
            // and the next offset, and five for consumed input bits.
            if (positions == width && !eob) eob = 1;
            unsigned next = eob ? 0 : positions;
            r->prefixes->narrow[i] = used ? (mask << 11) | (eob << 8) | (next << 5) | used : 0;
            continue;
        }
        if (occupied) occupied[i] = mask;
        table[i] = (eob << 11) | (positions << 5) | used;
    }
}

typedef struct {
    ac_scan *scan;
    const uint16_t *table;
    unsigned bit, block, offset, width;
} band_cursor;

static inline band_cursor start_band(ac_scan *r, const uint16_t *table) {
    if (r->prefixes) table = r->prefixes->batch;
    return (band_cursor){r, table, r->bit, r->run, 0, r->end - r->start + 1};
}

// Decode one group of symbols. Only full blocks need signed values.
// For a 1x1 IDCT, keep the positions for later refinements, if any.
static inline __attribute__((always_inline))
int band_step(band_cursor *c, JBLOCKROW blocks, uint64_t *masks) {
    ac_scan *r = c->scan;
    if (c->bit >= r->limit) return 0;
    uint64_t bits = peek_bits(r, c->bit);
    unsigned index = bits >> (64-band_bits);
    unsigned batch = 0;
    if (c->table && r->prefixes && c->width <= narrow_width) {
        unsigned key = (c->offset << narrow_bits) | (bits >> (64-narrow_bits));
        unsigned value = r->prefixes->narrow[key];
        if (__builtin_expect(value != 0, 1)) {
            if (masks) masks[c->block] |= (uint64_t)(value >> 11) << r->start;
            c->bit += value & 31;
            c->offset = (value >> 5) & 7;
            c->block += (value >> 8) & 7;
            return 1;
        }
    } else if (c->table) batch = c->table[index];
    unsigned len = batch & 31, count = (batch >> 5) & 63, eob = batch >> 11;
    if (__builtin_expect(batch && c->offset+count <= c->width, 1)) {
        if (masks) {
            masks[c->block] |= (uint64_t)r->prefixes->occupied[index] << (r->start+c->offset);
        } else if (c->width > narrow_width && !eob) {
            // A final band needs only lengths and positions. Reuse the
            // same word for up to two more prefixes within this block.
            // Each batch can end with ten amplitude bits past its prefix.
            _Static_assert(2*(band_bits+10) + band_bits <= 56, "AC lookahead");
#pragma GCC unroll 2
            for (unsigned i = 0; i < 2; ++i) {
                bits <<= batch & 31;
                batch = c->table[bits >> (64-band_bits)];
                unsigned extent = count + ((batch >> 5) & 63);
                if (!batch || c->offset+extent > c->width) break;
                count = extent;
                len += batch & 31;
                eob = batch >> 11;
                if (eob) break;
            }
        }
    } else {
        unsigned entry = huffman_code(r, bits);
        len = entry >> 8;
        unsigned size = entry & 15, zeros = (entry >> 4) & 15;
        if (!len || size > 10) return 0;
        bits <<= len;
        if (!size && zeros < 15) {
            eob = eob_run(bits, zeros);
            len += zeros;
            count = 0;
        } else {
            // A ZRL advances 16 slots but never sets a coefficient.
            count = zeros + 1;
            if (c->offset + count > c->width) return 0;
            len += size;
            eob = 0;
            unsigned k = r->start + c->offset + zeros;
            if (masks && size) masks[c->block] |= UINT64_C(1) << k;
            if (blocks && size) blocks[c->block][zigzag[k]] = ac_amplitude(bits, size);
        }
    }
    c->bit += len;
    c->offset += count;
    unsigned full = c->offset == c->width;
    c->block += eob ? eob : full;
    if (full || eob) c->offset = 0;
    return 1;
}

static inline __attribute__((always_inline))
int finish_band(band_cursor *c, unsigned count, JBLOCKROW blocks, uint64_t *masks) {
    while (c->block < count)
        if (!band_step(c, blocks, masks)) return 0;
    c->scan->bit = c->bit;
    c->scan->run = c->block - count;
    return c->bit <= c->scan->limit;
}

static inline __attribute__((always_inline))
int band_blocks(ac_scan *r, JBLOCKROW blocks, unsigned count,
                const uint16_t *table, uint64_t *masks) {
    band_cursor c = start_band(r, table);
    if (blocks) c.table = NULL; // amplitudes are not in the prefix table
    return finish_band(&c, count, blocks, masks);
}

// Advance independent bands together so the next prefix lookup can
// execute while the other cursor waits for the preceding result.
static inline __attribute__((always_inline))
int band_pair(ac_scan *a, ac_scan *b, unsigned count, uint64_t *masks) {
    band_cursor x = start_band(a, NULL), y = start_band(b, NULL);
    while (x.block < count && y.block < count)
        if (!band_step(&x, NULL, masks) || !band_step(&y, NULL, masks)) return 0;
    return finish_band(&x, count, NULL, masks) && finish_band(&y, count, NULL, masks);
}

static int ac_complete(const ac_scan *r) {
    return !r->run && r->bit <= r->limit && r->limit - r->bit <= 7;
}

static int validate_band(ac_scan *r, uintptr_t input) {
    r->limit = unstuff_bits(r->data, r->limit/8);
    unsigned blocks = r->blocks;
    uint16_t table[band_entries] = {0};
    if (r->limit > band_table_min_bits) band_prefixes(r, table, NULL, 0);
    while (blocks) {
        unsigned count = blocks < 4096 ? blocks : 4096;
        if (!mgImageActive(input) || !band_blocks(r, NULL, count, table, NULL)) return 0;
        blocks -= count;
    }
    return ac_complete(r);
}
