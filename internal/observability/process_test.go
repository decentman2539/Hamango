package observability

import (
	"encoding/json"
	"testing"
	"time"
)

func TestProcessBeforeFirstSample(t *testing.T) {
	data, err := json.Marshal(CurrentProcess())
	if err != nil {
		t.Fatal(err)
	}
	var stats struct {
		Memory  map[string]any
		Samples []ProcessSample
	}
	if err := json.Unmarshal(data, &stats); err != nil {
		t.Fatal(err)
	}
	if len(stats.Memory) != 1 || stats.Memory["source"] != "unavailable" || stats.Samples == nil || len(stats.Samples) != 0 {
		t.Fatalf("expected unavailable memory and empty history before sampling, got %s", data)
	}
}

func TestProcessCPUUsesActualInterval(t *testing.T) {
	var sampler processSampler
	start := time.Now()
	sampler.add(start, time.Second, ProcessMemory{})
	end := start.Add(12500 * time.Millisecond)
	sampler.add(end, time.Second+125*time.Microsecond, ProcessMemory{})
	last := sampler.snapshot().Samples[1]
	if last.At != end.UnixMilli() || last.CPUPercent == nil || *last.CPUPercent != 0.001 {
		t.Fatalf("expected a sub-millisecond CPU delta over 12.5 seconds, got %+v", last)
	}
}

func TestProcessHistory(t *testing.T) {
	var sampler processSampler
	start := time.Now()
	sampler.add(start, 2*time.Second, ProcessMemory{rssBytes: 1024})
	sampler.add(start.Add(10*time.Second), 17*time.Second, ProcessMemory{rssBytes: 2048})
	first := sampler.snapshot().Samples
	if len(first) != 2 || first[0].CPUPercent != nil || first[1].CPUPercent == nil || *first[1].CPUPercent != 150 || first[1].RSSBytes != 2048 {
		t.Fatalf("expected a 1.5-core interval, got %+v", first)
	}
	sampler.add(start.Add(20*time.Second), -1, ProcessMemory{})
	sampler.add(start.Add(30*time.Second), 24*time.Second, ProcessMemory{rssBytes: 4096})
	afterGap := sampler.snapshot().Samples
	if afterGap[2].CPUPercent != nil || afterGap[3].CPUPercent != nil {
		t.Fatal("missing samples must not be treated as zero CPU")
	}
	for i := 4; i <= 40; i++ {
		sampler.add(start.Add(time.Duration(i)*10*time.Second), time.Duration(24+i)*time.Second, ProcessMemory{rssBytes: 8192})
	}
	recent := sampler.snapshot().Samples
	if len(recent) != 31 || recent[0].At != start.Add(100*time.Second).UnixMilli() || first[0].RSSBytes != 1024 {
		t.Fatalf("history is unbounded or aliases an earlier response: %+v", recent)
	}
}
