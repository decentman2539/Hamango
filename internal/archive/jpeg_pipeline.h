// Check complete windows of Y AC while the reader is still inflating
// the last scan. Only the reader writes the compressed buffer, and only
// the prefix it has published is visible to this worker.
#ifdef JPEG_ROW_PREVIEW
#include <stdatomic.h>

enum { probe_bytes = 32768, probe_blocks = 512 };

typedef struct {
    ac_scan scan;
    mask_prefixes codes;
    JOCTET *next, *end;
    unsigned base;
    JOCTET bytes[probe_bytes+8];
} probe_source;

typedef struct {
    probe_source sources[4];
    JOCTET header[2*jpeg_chunk + max_row_tables + max_row_sos];
    struct jpeg_decompress_struct child;
    jpeg_failure failure;
} probe_work;

// Released before the normal child decoders and row buffers are allocated.
_Static_assert(sizeof(probe_work) <= 320*1024, "probe fits row workspace");

typedef struct {
    JOCTET *start;
    unsigned bit, run, blocks, ss, se;
    JHUFF_TBL table;
} probe_mark;

typedef struct {
    j_decompress_ptr d;
    const JOCTET *header, *first;
    JOCTET *data, *cursor;
    size_t have, length;
    row_index *index;
    int indexed;
    unsigned count, done;
    probe_mark marks[4];
    probe_work *work;
    atomic_int stop;
} luma_probe;

void mgStopProbe(void *ptr) {
    luma_probe *p = ptr;
    atomic_store(&p->stop, 1);
}

// Use a private decoder and error boundary: a failed probe must never
// longjmp across threads. Replay even non-Y headers for their DHTs.
static int probe_headers(luma_probe *p) {
    probe_work *w = p->work;
    j_decompress_ptr c = &w->child;
    c->err = jpeg_std_error(&w->failure.err);
    c->err->emit_message = jpeg_message;
    c->err->error_exit = jpeg_fail;
    if (setjmp(w->failure.jump)) return 0;
    size_t used = p->first - p->header;
    memcpy(w->header, p->header, used);
    unsigned total = p->d->Al ? 4 : 2;
    for (unsigned i = 1; i < p->index->count; ++i) {
        if (atomic_load(&p->stop)) return 0;
        scan_header(p->d, c, p->index, i, w->header, sizeof(w->header), &used);
        if (c->Ss && !c->cur_comp_info[0]->component_index) {
            unsigned k = p->count;
            if (k >= total || (k+1 == total) != (i+1 == p->index->count)) return 0;
            if (k < 2) {
                if (c->Ah || c->Al != (total == 4 ? 2 : 0)) return 0;
            } else if (c->Ss != 1 || c->Se != 63 ||
                       c->Ah != 4-(int)k || c->Al != 3-(int)k) return 0;
            probe_source *s = &w->sources[k];
            s->next = p->index->starts[i];
            s->end = p->index->ends[i]; // NULL for the open last scan
            ac_scan *r = &s->scan;
            *r = *prepare_ac(c, s->next, s->next);
            if (!r->blocks || (k && r->blocks != p->marks[0].blocks)) return 0;
            r->data = s->bytes;
            r->prefixes = &s->codes;
            prepare_mask_table(r, c);
            p->marks[k] = (probe_mark){s->next, 0, 0, r->blocks, r->start, r->end, r->table};
            ++p->count;
        }
        jpeg_destroy_decompress(c);
    }
    return p->count == total;
}

// Remove FF stuffing into a private window: libjpeg may still need the
// original bytes. Leave an isolated FF for the next publication.
static void probe_fill(probe_source *s, JOCTET *end) {
    ac_scan *r = &s->scan;
    if (s->end) end = s->end;
    if (r->limit - r->bit > probe_bytes*4 || s->next == end) return;
    unsigned move = r->bit / 8, have = r->limit / 8 - move;
    if (move && have) memmove(s->bytes, s->bytes+move, have);
    r->bit -= move*8;
    s->base += move*8;
    while (s->next < end && have < probe_bytes) {
        size_t n = end - s->next;
        if (n > probe_bytes-have) n = probe_bytes-have;
        JOCTET *ff = memchr(s->next, 0xff, n);
        if (ff) n = ff - s->next;
        memcpy(s->bytes+have, s->next, n);
        s->next += n;
        have += n;
        if (ff) {
            if (end-ff < 2 || ff[1]) break;
            s->bytes[have++] = 0xff;
            s->next += 2;
        }
    }
    memset(s->bytes+have, 0, 8);
    r->limit = have*8;
}

int mgProbeJPEG(void *ptr, size_t published) {
    luma_probe *p = ptr;
    if (atomic_load(&p->stop) || published > p->length-p->have) return 0;
    JOCTET *end = p->data + p->have + published;
    if (!p->indexed) {
        int target = p->d->Al ? 10 : 7;
        int count = -1;
        while (count < 0 && p->cursor < end) {
            if (atomic_load(&p->stop)) return 0;
            size_t n = end - p->cursor;
            p->cursor += n > (64<<10) ? (64<<10) : n;
            count = index_scans(p->d, p->first, p->data, p->cursor, p->index, target);
        }
        if (count < 0) return 1;
        if (count != target) return 0;
        p->indexed = 1;
        p->work = calloc(1, sizeof(*p->work));
        if (!p->work) return 0;
        if (!probe_headers(p)) {
            jpeg_destroy_decompress(&p->work->child);
            return 0;
        }
    }
    probe_source *src = p->work->sources;
    uint64_t mask[probe_blocks];
    while (!atomic_load(&p->stop) && p->done + probe_blocks < src[0].scan.blocks) {
        for (unsigned j = 0; j < p->count; ++j) probe_fill(&src[j], end);
        int ok;
        if (p->count == 4) {
            memset(mask, 0, sizeof(mask));
            ok = band_pair(&src[0].scan, &src[1].scan, probe_blocks, mask) &&
                 refine_masks(&src[2].scan, &src[3].scan, mask, probe_blocks);
        } else ok = band_pair(&src[0].scan, &src[1].scan, probe_blocks, NULL);
        // Commit all scans together. Require real lookahead bytes, even
        // for the last lookup, and leave final validation to check_group.
        for (unsigned j = 0; j < p->count; ++j)
            if (src[j].scan.bit + 64 > src[j].scan.limit) ok = 0;
        if (!ok) {
            for (unsigned j = 0; j < p->count; ++j) {
                src[j].scan.bit = p->marks[j].bit - src[j].base;
                src[j].scan.run = p->marks[j].run;
            }
            return end - src[p->count-1].next < 2;
        }
        for (unsigned j = 0; j < p->count; ++j) {
            p->marks[j].bit = src[j].base + src[j].scan.bit;
            p->marks[j].run = src[j].scan.run;
        }
        p->done += probe_blocks;
    }
    return 0;
}

// mgReadPipeline joins the probe before returning. Only a complete
// header index and committed marks may survive into the final decoder.
static void read_with_probe(luma_probe *p, uintptr_t input) {
    p->cursor = p->data;
    atomic_init(&p->stop, 0);
    size_t remaining = p->length - p->have;
    size_t got = mgReadPipeline(input, p->data + p->have, remaining, p);
    free(p->work);
    if (got != remaining) jpeg_fail((j_common_ptr)p->d);
    if (!p->indexed) memset(p->index, 0, sizeof(*p->index));
}

// The final layout and entropy lengths are known only after the read.
// If any scan differs, validate the whole group from the beginning.
static void resume_luma(mask_group *y, const luma_probe *p) {
    if (!p->done || p->count != y->count || y->initial != 2) return;
    for (unsigned j = 0; j < p->count; ++j) {
        const probe_mark *m = &p->marks[j];
        ac_scan *r = y->scans[j];
        if (!r->prefixes || r->data != m->start || m->blocks != r->blocks ||
            m->ss != r->start || m->se != r->end || m->bit > r->limit ||
            memcmp(r->table.bits+1, m->table.bits+1, 16) ||
            memcmp(r->table.huffval, m->table.huffval, r->base[16]+r->table.bits[16])) return;
    }
    for (unsigned j = 0; j < p->count; ++j) {
        y->scans[j]->bit = p->marks[j].bit;
        y->scans[j]->run = p->marks[j].run;
    }
    y->done = p->done;
    if (y->queue) y->queue->next = p->done;
}
#else
// The Go bridge is compiled on all native platforms.
int mgProbeJPEG(void *ptr, size_t published) { return 0; }
void mgStopProbe(void *ptr) {}
#endif
