package observability

import (
	"context"
	"database/sql"
	"log/slog"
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

type ProcessMemory struct {
	Source string `json:"source"`
	*ResidentBreakdown
	rssBytes int64 // Only expose the total in the corresponding history sample.
}

type ResidentBreakdown struct {
	AnonymousBytes  int64 `json:"anonymousBytes"`
	ExecutableBytes int64 `json:"executableBytes"`
	MappedBytes     int64 `json:"mappedBytes"`
}

type ProcessStats struct {
	UptimeSeconds int64           `json:"uptimeSeconds"`
	HeapBytes     uint64          `json:"heapBytes"`
	Goroutines    int             `json:"goroutines"`
	Memory        ProcessMemory   `json:"memory"`
	Samples       []ProcessSample `json:"samples"`
}

type processSampler struct {
	mu      sync.Mutex
	last    time.Time
	cpu     time.Duration
	memory  ProcessMemory
	samples []ProcessSample
}

var processStart = time.Now()
var process processSampler

// Keep five minutes of process data independent of the number of open dashboards.
func TrackProcess(ctx context.Context, reads, writes *sql.DB) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	var previous systemSample
	for ticks := 0; ; ticks++ {
		cpu, memory := processUsage()
		now := time.Now()
		process.add(now, cpu, memory)
		if ticks%6 == 0 {
			sample := systemSample{at: now, cpu: cpu, rss: memory.rssBytes, io: systemIO(), reads: reads.Stats(), writes: writes.Stats()}
			if !previous.at.IsZero() {
				sample.log(ctx, previous)
			}
			previous = sample
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type ioCounters struct {
	total, wait, read, written uint64
	hasBytes                   bool
}

type systemSample struct {
	at            time.Time
	cpu           time.Duration
	rss           int64
	io            ioCounters
	reads, writes sql.DBStats
}

// Report deltas over the same interval. Missing or reset counters are unknown.
func (s systemSample) log(ctx context.Context, prev systemSample) {
	stats := CurrentProcess()
	fields := []slog.Attr{slog.Uint64("heap_bytes", stats.HeapBytes), slog.Int("goroutines", stats.Goroutines)}
	if s.rss > 0 {
		fields = append(fields, slog.Int64("rss_bytes", s.rss))
	}
	if prev.cpu >= 0 && s.cpu >= prev.cpu && s.at.After(prev.at) {
		fields = append(fields, slog.Float64("cpu_percent", 100*float64(s.cpu-prev.cpu)/float64(s.at.Sub(prev.at))))
	}
	a, b := prev.io, s.io
	if a.total > 0 && b.total > a.total && b.wait >= a.wait && b.wait-a.wait <= b.total-a.total {
		fields = append(fields, slog.Float64("host_iowait_percent", 100*float64(b.wait-a.wait)/float64(b.total-a.total)))
	}
	if a.hasBytes && b.hasBytes && b.read >= a.read && b.written >= a.written {
		fields = append(fields, slog.Uint64("read_bytes", b.read-a.read), slog.Uint64("write_bytes", b.written-a.written))
	}
	pool := func(prefix string, before, after sql.DBStats) {
		if after.WaitCount >= before.WaitCount && after.WaitDuration >= before.WaitDuration {
			fields = append(fields, slog.Int64(prefix+"_waits", after.WaitCount-before.WaitCount),
				slog.Float64(prefix+"_wait_ms", ms(after.WaitDuration-before.WaitDuration)))
		}
	}
	pool("db_read", prev.reads, s.reads)
	pool("db_write", prev.writes, s.writes)
	Event(ctx, "system.summary", prev.at, nil, fields...)
}

func (s *processSampler) add(now time.Time, cpu time.Duration, memory ProcessMemory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sample := ProcessSample{At: now.UnixMilli(), RSSBytes: memory.rssBytes}
	if !s.last.IsZero() && now.After(s.last) && s.cpu >= 0 && cpu >= s.cpu {
		percent := 100 * float64(cpu-s.cpu) / float64(now.Sub(s.last))
		sample.CPUPercent = &percent
	}
	s.last, s.cpu, s.memory = now, cpu, memory
	if len(s.samples) == 31 {
		s.samples = s.samples[:copy(s.samples, s.samples[1:])]
	}
	s.samples = append(s.samples, sample)
}

func (s *processSampler) snapshot() ProcessStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	memory := s.memory
	if memory.Source == "" {
		memory.Source = "unavailable"
	}
	return ProcessStats{Memory: memory, Samples: append([]ProcessSample{}, s.samples...)}
}

func CurrentProcess() ProcessStats {
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(heap)
	stats := process.snapshot()
	stats.UptimeSeconds = int64(time.Since(processStart) / time.Second)
	stats.HeapBytes = heap[0].Value.Uint64()
	stats.Goroutines = runtime.NumGoroutine()
	return stats
}
