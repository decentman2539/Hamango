// Progressive AC refinement. The 1x1 IDCT path tracks occupied
// positions only. Larger transforms need signed coefficients; see
// refine_row and paired_row below. Both use jpeg_entropy.h cursors.
// Return the zero count before the next slot, or 64 for an EOB run.
// ZRL uses the sixteenth slot too, but leaves it zero (sign == 0).
static inline int refinement_symbol(const ac_scan *r, unsigned *bit, unsigned *run, int *sign) {
    if (*bit >= r->limit) return -1;
    uint64_t bits = peek_bits(r, *bit);
    unsigned entry = huffman_code(r, bits);
    unsigned len = entry >> 8, size = entry & 15, n = (entry >> 4) & 15;
    if (!len || size > 1) return -1;
    bits <<= len;
    *bit += len;
    if (size) {
        *sign = (bits >> 63) ? 1 : -1;
        ++*bit;
    } else if (n < 15) {
        *run = eob_run(bits, n);
        *bit += n;
        return 64;
    }
    return n;
}

static inline uint64_t skip_slots(uint64_t vacant, unsigned n) {
    // Most short prefixes skip at most four vacancies. Clear those
    // low bits without a data-dependent loop on CPUs without PDEP.
    while (n > 4) {
        vacant &= vacant-1;
        --n;
    }
    vacant &= vacant - (n > 0);
    vacant &= vacant - (n > 1);
    vacant &= vacant - (n > 2);
    vacant &= vacant - (n > 3);
    return vacant;
}

// A run counts vacancies, not slots. Index by nine input bits and
// four vacancies that can be followed by another symbol in this block.
// The last target is always found in the real block, including slot 63.
// Each entry holds the wire length, vacancy rank or EOB run, earlier
// insertions and an EOB flag. A zero entry requires a full lookup.
static void refine_prefixes(ac_scan *r) {
    for (unsigned i = 0; i < refine_entries; ++i) {
        unsigned vacant = i >> refine_bits;
        uint64_t bits = (uint64_t)i << (64-refine_bits);
        unsigned wire = 0, used = 0, rank = 0, add = 0, batch = 0;
        while (used < refine_bits) {
            unsigned entry = huffman_code(r, bits << used);
            unsigned len = entry >> 8, size = entry & 15, zeros = (entry >> 4) & 15;
            if (!len || used + len > refine_bits || size > 1) break;
            if (!size) {
                if (zeros <= 4 && used + len + zeros <= refine_bits) {
                    unsigned run = (1u << zeros) + (zeros ? (bits << (used+len)) >> (64-zeros) : 0);
                    wire += len + zeros;
                    batch = 0x8000 | (add << 9) | (run << 4) | wire;
                }
                break;
            }
            // Each preceding insertion consumed a vacancy too. At most
            // four prior vacancies plus fifteen zeros, and ten wire bits
            // including the final sign (which can lie past the prefix).
            wire += len + 1;
            rank += zeros;
            batch = (add << 9) | (rank << 4) | wire;
            vacant = skip_slots(vacant, zeros);
            if (!vacant) break;
            unsigned target = __builtin_ctz(vacant);
            add |= 1u << target;
            used = wire + target - rank;
            ++rank;
            vacant &= vacant-1;
        }
        r->prefixes->refine[i] = batch;
    }
}

// A 1x1 IDCT never needs AC signs or amplitudes. Keep new positions
// only for following scans, consuming every correction bit either way.
// The next symbol depends only on positions at or above k. Insertions
// below k therefore do not affect this pass's count of correction bits.
typedef struct {
    ac_scan *scan;
    unsigned block, bit, run, k;
} refinement;

static inline __attribute__((always_inline))
unsigned refine_lookup(refinement *c, const uint64_t *masks, unsigned end, int table_known) {
    ac_scan *r = c->scan;
    while (c->run && c->block < end) {
        c->bit += __builtin_popcountll(masks[c->block++]);
        --c->run;
    }
    // At the window boundary there is no symbol to read. Otherwise
    // a zero entry falls back to the bounded single-symbol decoder.
    if (c->block == end) return 0;
    uint64_t old = masks[c->block];
    if ((!table_known && !r->prefixes) || c->bit >= r->limit) return 0;
    // Never look through an insertion at the last slot of the block.
    unsigned flags = ((~old & (UINT64_MAX >> 1)) >> c->k) & ((1u << refine_slots)-1);
    unsigned key = (flags << refine_bits) | (peek_bits(r, c->bit) >> (64-refine_bits));
    return r->prefixes->refine[key];
}

static inline __attribute__((always_inline))
int refine_step(refinement *c, uint64_t *masks, unsigned end, int keep, unsigned batch,
                uint64_t (*skip)(uint64_t, unsigned)) {
    ac_scan *r = c->scan;
    unsigned bit = c->bit, run = c->run, x = c->block, k = c->k;
    if (x < end) {
        uint64_t old = masks[x];
        unsigned rank;
        uint64_t add = 0;
        int sign = 0;
        if (__builtin_expect(batch != 0, 1)) {
            bit += batch & 15;
            rank = (batch >> 4) & 31;
            add = (batch >> 9) & ((1u << refine_slots)-1);
            run = (batch & 0x8000) ? rank : 0;
            sign = 1; // Only a single-symbol ZRL leaves its target vacant.
        } else {
            int n = refinement_symbol(r, &bit, &run, &sign);
            if (n < 0) return 0;
            rank = n;
        }
        if (run) {
            bit += __builtin_popcountll(old >> k);
            if (keep) masks[x] = old | (add << k);
            --run;
            k = 64;
        } else {
            uint64_t slot = skip(~old & (UINT64_MAX << k), rank);
            if (!slot) return 0;
            unsigned target = __builtin_ctzll(slot);
            // Of the slots in [k, target), only the skipped vacancies
            // (including earlier insertions) have no correction bit.
            bit += target - k - rank;
            if (keep) masks[x] = old | (add << k) | ((uint64_t)(sign != 0) << target);
            k = target + 1;
        }
        if (k == 64) {
            ++x;
            k = 1;
        }
    }
    c->block = x;
    c->bit = bit;
    c->run = run;
    c->k = k;
    return 1;
}

static inline int save_refinement(refinement *c) {
    c->scan->bit = c->bit;
    c->scan->run = c->run;
    return c->bit <= c->scan->limit;
}

// A refinement needs all preceding scans of its block, but not those
// of the next block. Interleave the last two passes, never allowing the
// second to read an unfinished block, even during long EOB runs.
static inline __attribute__((always_inline))
int refine_mask_row(ac_scan *a, ac_scan *b, uint64_t *masks, unsigned end,
                    uint64_t (*skip)(uint64_t, unsigned)) {
    refinement left = {a, 0, a->bit, a->run, 1};
    refinement right = {0};
    if (b) right = (refinement){b, 0, b->bit, b->run, 1};
    if (b && a->prefixes && b->prefixes) {
        while (left.block < end) {
            // Start both independent lookups before locating either
            // insertion. Freeze the boundary before advancing the writer.
            unsigned ready = left.block;
            unsigned first = refine_lookup(&left, masks, end, 1);
            unsigned second = refine_lookup(&right, masks, ready, 1);
            if (!refine_step(&left, masks, end, 1, first, skip) ||
                !refine_step(&right, masks, ready, 0, second, skip)) return 0;
        }
    }
    while (left.block < end) {
        unsigned first = refine_lookup(&left, masks, end, 0);
        if (!refine_step(&left, masks, end, 1, first, skip)) return 0;
    }
    if (!save_refinement(&left)) return 0;
    if (!b) return 1;
    while (right.block < end) {
        unsigned second = refine_lookup(&right, masks, end, 0);
        if (!refine_step(&right, masks, end, 0, second, skip)) return 0;
    }
    return save_refinement(&right);
}

#ifdef __x86_64__
#include <immintrin.h>
// Deposit n low zeros followed by ones into the vacant slots.
__attribute__((target("bmi2")))
static inline uint64_t skip_slots_bmi2(uint64_t vacant, unsigned n) {
    return _pdep_u64(UINT64_MAX << n, vacant);
}

__attribute__((target("bmi,bmi2,popcnt")))
static int refine_masks_bmi2(ac_scan *r, ac_scan *next, uint64_t *masks, unsigned width) {
    return refine_mask_row(r, next, masks, width, skip_slots_bmi2);
}
#endif

static int refine_masks(ac_scan *r, ac_scan *next, uint64_t *masks, unsigned width) {
#ifdef __x86_64__
    if (__builtin_cpu_supports("bmi") && __builtin_cpu_supports("bmi2") && __builtin_cpu_supports("popcnt"))
        return refine_masks_bmi2(r, next, masks, width);
#endif
    return refine_mask_row(r, next, masks, width, skip_slots);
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
            int zeros = 64, sign = 0;
            if (!run) {
                zeros = refinement_symbol(r, &bit, &run, &sign);
                if (zeros < 0 || bit > r->limit) return 0;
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
            block[zigzag[target]] = sign * step;
            k = target+1;
        }
        if (run) --run;
    }
    r->bit = bit;
    r->run = run;
    return bit <= r->limit;
}

// Whole-band Al=1 followed by one final refinement. Keep just the
// next nonzero of the first scan, in zigzag order, until its correction
// bit arrives. Unlike the general refine_row path, this writes each
// signed coefficient once and needs no block-to-zigzag mask conversion.
//
// A token holds consumed bits (5), distance (1..16 or 64 for EOB),
// then a biased amplitude (zero for ZRL) or the EOB run length.
enum { ac_bias = 1024, ac_eob = 64 };
static inline unsigned pair_symbol(const ac_scan *r, uint64_t bits, int refine) {
    unsigned entry = huffman_code(r, bits);
    unsigned len = entry >> 8, size = entry & 15, zeros = (entry >> 4) & 15;
    if (!len || size > (refine ? 1u : 10u)) return 0;
    bits <<= len;
    if (!size && zeros < 15)
        return (eob_run(bits, zeros) << 12) | (ac_eob << 5) | (len + zeros);
    int value = size ? ac_amplitude(bits, size) : 0;
    return ((value + ac_bias) << 12) | ((zeros + 1) << 5) | (len + size);
}

static void pair_prefixes(ac_scan *r, int refine) {
    for (unsigned i = 0; i < (1u << lookup_bits); ++i) {
        unsigned token = pair_symbol(r, (uint64_t)i << (64-lookup_bits), refine);
        r->prefixes->paired[i] = (token & 31) <= lookup_bits ? token : 0;
    }
}

typedef struct {
    ac_scan *scan;
    unsigned bit, run, base;
    uint64_t word;
} pair_cursor;

static inline unsigned pair_token(pair_cursor *c, int refine) {
    ac_scan *r = c->scan;
    unsigned bit = c->bit;
    if (bit >= r->limit) return 0;
    uint64_t bits;
    if (refine) {
        // Refinement codes are often only one or two bits. Reuse a
        // word across them, refetching the full lookahead for long codes.
        if (bit - c->base > 64-lookup_bits) {
            c->base = bit & ~7u;
            c->word = peek_bits(r, c->base);
        }
        bits = c->word << (bit - c->base);
    } else bits = peek_bits(r, bit);
    unsigned token = r->prefixes->paired[bits >> (64-lookup_bits)];
    if (!token) token = pair_symbol(r, peek_bits(r, bit), refine);
    c->bit += token & 31;
    return token;
}

static inline int next_nonzero(pair_cursor *c, unsigned *pos, int *value) {
    while (*pos < 63) {
        unsigned token = pair_token(c, 0);
        if (!token) return 0;
        unsigned step = (token >> 5) & 127;
        if (step == ac_eob) {
            c->run = (token >> 12) - 1;
            break;
        }
        *pos += step;
        if (*pos > 63) return 0;
        *value = (int)(token >> 12) - ac_bias;
        if (*value) return 1; // ZRL has no correction bit.
    }
    *pos = ~0u;
    return 1;
}

static int paired_row(ac_scan *first, ac_scan *last, JBLOCKROW blocks, unsigned width) {
    pair_cursor a = {first, first->bit, first->run, 0, 0};
    pair_cursor b = {last, last->bit, last->run, last->bit - 64, 0};
    for (unsigned x = 0; x < width; ++x) {
        JCOEF *block = blocks[x];
        unsigned old = 0, k = 0;
        int value = 0;
        if (a.run) {
            --a.run;
            old = ~0u;
        } else if (!next_nonzero(&a, &old, &value)) return 0;
        do {
            unsigned token = 0, target = ac_eob;
            if (!b.run) {
                token = pair_token(&b, 1);
                if (!token) return 0;
                target = k + ((token >> 5) & 127);
            }
            // Runs count vacant slots. Each old coefficient passed on
            // the way to a new one consumes a bit and moves the target.
            while (old <= target) {
                if (b.bit >= last->limit) return 0;
                int up = (last->data[b.bit/8] >> (7-b.bit%8)) & 1;
                block[zigzag[old]] = 2*value + (value < 0 ? -up : up);
                ++b.bit;
                ++target;
                if (!next_nonzero(&a, &old, &value)) return 0;
            }
            if (target >= 64) {
                if (token & (ac_eob << 5)) b.run = token >> 12;
                if (!b.run) return 0; // Non-EOB exceeded the block.
                --b.run;
                break;
            }
            block[zigzag[target]] = (int)(token >> 12) - ac_bias;
            k = target;
        } while (k < 63);
    }
    first->bit = a.bit;
    first->run = a.run;
    last->bit = b.bit;
    last->run = b.run;
    return a.bit <= first->limit && b.bit <= last->limit;
}
