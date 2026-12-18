package observability

import (
	"encoding/json"
	"os"
	"testing"
	"testing/fstest"
	"time"
)

func TestProcessResidentBreakdown(t *testing.T) {
	// Private copies of file pages are anonymous, even on an executable mapping.
	proc := fstest.MapFS{
		"smaps": {Data: []byte(`00001000-00009000 r-xp 00000000 103:04 42  /path with spaces (deleted)
Size:                 32 kB
Rss:                  20 kB
Pss:                  12 kB
Anonymous:             4 kB
Swap:                  8 kB
00009000-0000d000 rw-p 00008000 103:04 42  /path with spaces (deleted)
Rss:                  12 kB
Anonymous:             4 kB
0000d000-00010000 rw-p 00000000 00:00 0   [heap]
Rss:                   8 kB
Anonymous:             8 kB
00010000-00011000 r-xp 00000000 00:00 0   [vdso]
Rss:                   4 kB
Anonymous:             0 kB
`)},
		"smaps_rollup": {Data: []byte("Rss: 80 kB\n")},
		"statm":        {Data: []byte("100 20 15")},
	}
	var sampler processSampler
	sampler.add(time.Now(), 0, readProcessMemory(proc))
	stats := sampler.snapshot()
	want := ResidentBreakdown{AnonymousBytes: 16 << 10, ExecutableBytes: 16 << 10, MappedBytes: 12 << 10}
	if stats.Memory.Source != "smaps" || stats.Memory.ResidentBreakdown == nil || *stats.Memory.ResidentBreakdown != want || stats.Samples[0].RSSBytes != 44<<10 {
		t.Fatalf("wrong resident totals: %+v, %+v", stats, stats.Memory.ResidentBreakdown)
	}
}

func TestProcessMemoryFallbackReplacesPreviousBreakdown(t *testing.T) {
	proc := fstest.MapFS{
		"smaps":        {Data: []byte("00001000-00002000 rw-p 00000000 00:00 0\nRss: 4 kB\nAnonymous: 4 kB\n")},
		"smaps_rollup": {Data: []byte("Rss: 24 kB\nPss: 8 kB\nAnonymous: 12 kB\n")},
		"statm":        {Data: []byte("100 7 2")},
	}
	var sampler processSampler
	start := time.Now()
	check := func(i int, source string, rss int64, fields int) {
		t.Helper()
		sampler.add(start.Add(time.Duration(i)*10*time.Second), 0, readProcessMemory(proc))
		stats := sampler.snapshot()
		data, err := json.Marshal(stats.Memory)
		if err != nil {
			t.Fatal(err)
		}
		var memory map[string]any
		if err := json.Unmarshal(data, &memory); err != nil {
			t.Fatal(err)
		}
		if len(memory) != fields || memory["source"] != source || stats.Samples[i].RSSBytes != rss {
			t.Errorf("expected %s with %d bytes, got %s and %d", source, rss, data, stats.Samples[i].RSSBytes)
		}
	}
	check(0, "smaps", 4096, 4)
	proc["smaps"].Data = append(proc["smaps"].Data, "00002000-00003000 r-xp 00000000 00:00 3\nRss: 4 kB\n"...)
	check(1, "smaps_rollup", 24<<10, 1)
	proc["smaps"].Data = append(proc["smaps"].Data, "Anonymous: 8 kB\n"...)
	check(2, "smaps_rollup", 24<<10, 1)
	delete(proc, "smaps")
	proc["smaps_rollup"].Data = []byte("Rss: 24 MB\n")
	check(3, "statm", 7*int64(os.Getpagesize()), 1)
	proc["statm"].Data = []byte("100 -1 0")
	check(4, "unavailable", 0, 1)
}

func BenchmarkProcessUsage(b *testing.B) {
	_, memory := processUsage()
	b.Logf("source=%s rss=%d", memory.Source, memory.rssBytes)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		processUsage()
	}
}
