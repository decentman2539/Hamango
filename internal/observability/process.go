package observability

import (
	"context"
	"runtime"
	"runtime/metrics"
	"sync"
	"time"
)

type ProcessSample struct {
	At         int64    `json:"at"`
	CPUPercent *float64 `json:"cpuPercent,omitempty"`
	RSSBytes   int64    `json:"rssBytes,omitempty"`
}

type ProcessStats struct {
	UptimeSeconds int64           `json:"uptimeSeconds"`
	HeapBytes     uint64          `json:"heapBytes"`
	Goroutines    int             `json:"goroutines"`
	Samples       []ProcessSample `json:"samples"`
}

type processSampler struct {
	mu      sync.Mutex
	last    time.Time
	cpu     time.Duration
	samples []ProcessSample
}

var processStart = time.Now()
var process processSampler

// Keep five minutes of process data independent of the number of open dashboards.
func TrackProcess(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		cpu, rss := processUsage()
		process.add(time.Now(), cpu, rss)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *processSampler) add(now time.Time, cpu time.Duration, rss int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sample := ProcessSample{At: now.UnixMilli(), RSSBytes: rss}
	if !s.last.IsZero() && now.After(s.last) && s.cpu >= 0 && cpu >= s.cpu {
		percent := 100 * float64(cpu-s.cpu) / float64(now.Sub(s.last))
		sample.CPUPercent = &percent
	}
	s.last, s.cpu = now, cpu
	if len(s.samples) == 31 {
		s.samples = s.samples[:copy(s.samples, s.samples[1:])]
	}
	s.samples = append(s.samples, sample)
}

func (s *processSampler) snapshot() []ProcessSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ProcessSample{}, s.samples...)
}

func CurrentProcess() ProcessStats {
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(heap)
	return ProcessStats{
		UptimeSeconds: int64(time.Since(processStart) / time.Second), HeapBytes: heap[0].Value.Uint64(),
		Goroutines: runtime.NumGoroutine(), Samples: process.snapshot(),
	}
}
