package catalog

import "slices"

// In an ordered alignment of k pages the r-th match (zero based) must
// fall in [r, len(seq)-k+r] on both sides. A short book can only need
// more matches against a longer peer, shrinking this middle interval.
func shortMinimum(n int) int { return max(4, (2*n+2)/3) }

func editionAnchors(b *indexedBook, e editionEdges) [3][]pagePrint {
	var a [3][]pagePrint
	if k := shortMinimum(b.pages); len(e.whole) >= k {
		r := k / 2
		a[0] = e.whole[r : len(e.whole)-k+r+1]
	}
	// Ten matches total, or six on one end before extending the other.
	// Thus at least one end has five. Avoid covers and closing credits.
	if len(e.head) >= 5 {
		a[1] = e.head[4:]
	}
	if len(e.tail) >= 5 {
		a[2] = e.tail[:len(e.tail)-4]
	}
	return a
}

// A page match must have at least one band with zero or one differing
// bit. Otherwise the distance is at least 2*anchorBands. Interleave cells
// from the 16x16 grid to spread out margins and gutters.
const (
	editionDistance = 42
	anchorBands     = editionDistance/2 + 1
	anchorBits      = len(pagePrint{}) * 8
	anchorBuckets   = 1 << ((anchorBits + anchorBands - 1) / anchorBands)
)

type anchorPage struct {
	print pagePrint
	book  int
}

func (p *anchorPage) keys() [anchorBands]uint16 {
	var keys [anchorBands]uint16
	for bit := range anchorBits {
		keys[bit%anchorBands] |= uint16((p.print[bit/8]>>(bit%8))&1) << (bit / anchorBands)
	}
	return keys
}

type anchorJoin struct {
	books     []*indexedBook
	pairs     map[[2]int]struct{}
	remaining int64
	stale     func() bool
}

// A nil result means the caller must compare all plausible pairs. Bound
// both the number of stored pairs and work on low-entropy fingerprints.
// Never truncate a posting list or make decisions from a partial index.
func editionCandidates(books []*indexedBook, edges []editionEdges, plausiblePairs int64, stale func() bool) [][]int {
	// Allow up to 16 page checks per plausible book pair on average.
	// The set of distinct candidate pairs has its own linear space limit.
	join := anchorJoin{books: books, pairs: make(map[[2]int]struct{}), remaining: plausiblePairs * 16, stale: stale}
	// Pre-size once for the largest of the three independent joins.
	var lengths [3]int
	for i, b := range books {
		for part, pages := range editionAnchors(b, edges[i]) {
			lengths[part] += len(pages)
		}
	}
	n := slices.Max(lengths[:])
	probes := make([]anchorPage, 0, n)
	sorted := make([]anchorPage, n)
	keys := make([][anchorBands]uint16, n)
	for part, count := range lengths {
		if count == 0 {
			continue
		}
		probes = probes[:0]
		for i, b := range books {
			for _, p := range editionAnchors(b, edges[i])[part] {
				probes = append(probes, anchorPage{p, i})
			}
		}
		for i := range probes {
			if i%1024 == 0 && stale() {
				return nil
			}
			keys[i] = probes[i].keys()
		}
		for band := range anchorBands {
			if stale() || !join.band(probes, sorted, keys, band) {
				return nil
			}
		}
	}
	rows := make([][]int, len(books))
	for pair := range join.pairs {
		rows[pair[0]] = append(rows[pair[0]], pair[1])
	}
	for _, row := range rows {
		slices.Sort(row)
	}
	return rows
}

// Counting sort keeps each bucket contiguous. Visit each bucket against
// itself and against just the larger keys differing in exactly one bit.
func (join *anchorJoin) band(probes, sorted []anchorPage, keys [][anchorBands]uint16, band int) bool {
	size := 1 << ((anchorBits-1-band)/anchorBands + 1)
	var off [anchorBuckets + 1]int
	for i := range probes {
		off[keys[i][band]]++
	}
	for i := 1; i <= size; i++ {
		off[i] += off[i-1]
	}
	for i := range probes {
		k := keys[i][band]
		off[k]--
		sorted[off[k]] = probes[i]
	}
	for k := 0; k < size; k++ {
		group := sorted[off[k]:off[k+1]]
		if len(group) == 0 {
			continue
		}
		if !join.compare(group, nil) {
			return false
		}
		for mask := (size - 1) &^ k; mask != 0; mask &= mask - 1 {
			dst := k | (mask & -mask)
			other := sorted[off[dst]:off[dst+1]]
			if len(other) > 0 && !join.compare(group, other) {
				return false
			}
		}
	}
	return true
}

func (join *anchorJoin) compare(group, other []anchorPage) bool {
	for i := range group {
		peers := other
		if peers == nil {
			peers = group[:i]
		}
		join.remaining -= int64(len(peers))
		if join.remaining < 0 || (len(group) > 256 && i%64 == 0 && join.stale()) {
			return false
		}
		for j := range peers {
			if pageDistance(&group[i].print, &peers[j].print) > editionDistance {
				continue
			}
			a, b := group[i].book, peers[j].book
			if a > b {
				a, b = b, a
			}
			if a != b && plausible(join.books[a], join.books[b]) {
				join.pairs[[2]int{a, b}] = struct{}{}
				if len(join.pairs) > 16*len(join.books) {
					return false
				}
			}
		}
	}
	return true
}
