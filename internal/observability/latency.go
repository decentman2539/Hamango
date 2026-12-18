package observability

import (
	"math"
	"math/bits"
	"slices"
	"time"
)

// Only occupied buckets are allocated or written. Nonnegative keys are
// inclusive upper bounds in nanoseconds. The two reserved keys distinguish
// known cancellations from old traffic that had no latency breakdown.
type latencyHistogram map[time.Duration]int

const (
	canceledBucket     time.Duration = -1
	slowCanceledBucket time.Duration = -2
)

func latencyBucket(d time.Duration, result string) time.Duration {
	if result == "canceled" {
		if d >= slow {
			return slowCanceledBucket
		}
		return canceledBucket
	}
	if d <= 0 {
		return 0
	}
	// Eight equal-width buckets per power of two. Rounding up adds at
	// most 12.5%, including at boundaries. Saturate the final bucket.
	shift := max(bits.Len64(uint64(d-1))-4, 0)
	upper := (uint64(d-1)>>shift + 1) << shift
	return time.Duration(min(upper, math.MaxInt64))
}

func (h *latencyHistogram) add(bucket time.Duration, count int) {
	if *h == nil {
		*h = make(latencyHistogram)
	}
	(*h)[bucket] += count
}

// Use the nearest ranks of the combined distribution, never averages of
// per-minute percentiles. The observed maximum can tighten the last bound.
func (h latencyHistogram) percentiles(longest time.Duration) (samples int, p95MS, p99MS float64) {
	keys := make([]time.Duration, 0, len(h))
	for upper, n := range h {
		if upper >= 0 {
			keys = append(keys, upper)
			samples += n
		}
	}
	slices.Sort(keys)
	p95, p99 := samples-samples/20, samples-samples/100
	for _, upper := range keys {
		n := h[upper]
		if p95 > 0 && p95 <= n {
			p95MS = float64(min(upper, longest)) / float64(time.Millisecond)
		}
		if p99 <= n {
			p99MS = float64(min(upper, longest)) / float64(time.Millisecond)
			break
		}
		p95 -= n
		p99 -= n
	}
	return
}
