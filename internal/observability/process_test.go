package observability

import (
	"testing"
	"time"
)

func TestProcessHistory(t *testing.T) {
	var sampler processSampler
	start := time.Now()
	sampler.add(start, 2*time.Second, 1024)
	sampler.add(start.Add(10*time.Second), 17*time.Second, 2048)
	first := sampler.snapshot()
	if len(first) != 2 || first[0].CPUPercent != nil || first[1].CPUPercent == nil || *first[1].CPUPercent != 150 || first[1].RSSBytes != 2048 {
		t.Fatalf("expected a 1.5-core interval, got %+v", first)
	}
	sampler.add(start.Add(20*time.Second), -1, 0)
	sampler.add(start.Add(30*time.Second), 24*time.Second, 4096)
	afterGap := sampler.snapshot()
	if afterGap[2].CPUPercent != nil || afterGap[3].CPUPercent != nil {
		t.Fatal("missing samples must not be treated as zero CPU")
	}
	for i := 4; i <= 40; i++ {
		sampler.add(start.Add(time.Duration(i)*10*time.Second), time.Duration(24+i)*time.Second, 8192)
	}
	recent := sampler.snapshot()
	if len(recent) != 31 || recent[0].At != start.Add(100*time.Second).UnixMilli() || first[0].RSSBytes != 1024 {
		t.Fatalf("history is unbounded or aliases an earlier response: %+v", recent)
	}
}
