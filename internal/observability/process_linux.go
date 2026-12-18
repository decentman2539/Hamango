package observability

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func processUsage() (cpu time.Duration, rss int64) {
	var usage syscall.Rusage
	cpu = -1
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) == nil {
		cpu = time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
	}
	// The second field is current resident pages. Rusage.Maxrss is a peak.
	data, _ := os.ReadFile("/proc/self/statm")
	if fields := strings.Fields(string(data)); len(fields) >= 2 {
		pages, err := strconv.ParseInt(fields[1], 10, 64)
		if err == nil {
			rss = pages * int64(os.Getpagesize())
		}
	}
	return cpu, rss
}
