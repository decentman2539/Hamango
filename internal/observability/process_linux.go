package observability

import (
	"bufio"
	"bytes"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func systemIO() ioCounters { return readSystemIO(os.DirFS("/proc")) }

func readSystemIO(proc fs.FS) ioCounters {
	var counters ioCounters
	if data, err := fs.ReadFile(proc, "self/io"); err == nil {
		var read, written bool
		for _, line := range strings.Split(string(data), "\n") {
			key, value, _ := strings.Cut(line, ":")
			switch key {
			case "read_bytes":
				counters.read, err = strconv.ParseUint(strings.TrimSpace(value), 10, 64)
				read = err == nil
			case "write_bytes":
				counters.written, err = strconv.ParseUint(strings.TrimSpace(value), 10, 64)
				written = err == nil
			}
		}
		counters.hasBytes = read && written
	}
	f, err := proc.Open("stat")
	if err != nil {
		return counters
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	fields := strings.Fields(line)
	if err != nil || len(fields) < 9 || fields[0] != "cpu" {
		return counters
	}
	// guest and guest_nice are already included in user and nice.
	var total uint64
	for i, value := range fields[1:9] {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil || math.MaxUint64-total < n {
			return counters
		}
		total += n
		if i == 4 {
			counters.wait = n
		}
	}
	counters.total = total
	return counters
}

func processUsage() (time.Duration, ProcessMemory) {
	memory := readProcessMemory(os.DirFS("/proc/self"))
	// Read CPU time next to the sample timestamp, after the procfs walk.
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) == nil {
		return time.Duration(usage.Utime.Nano() + usage.Stime.Nano()), memory
	}
	return -1, memory
}

func readProcessMemory(proc fs.FS) ProcessMemory {
	if f, err := proc.Open("smaps"); err == nil {
		memory := readMappings(bufio.NewScanner(f))
		f.Close()
		if memory.rssBytes > 0 {
			return memory
		}
	}
	if data, err := fs.ReadFile(proc, "smaps_rollup"); err == nil {
		for _, line := range bytes.Split(data, []byte("\n")) {
			if value, ok := bytes.CutPrefix(line, []byte("Rss:")); ok {
				if rss := procBytes(value); rss > 0 {
					return ProcessMemory{Source: "smaps_rollup", rssBytes: rss}
				}
			}
		}
	}
	// The second field is current resident pages. Rusage.Maxrss is a peak.
	data, err := fs.ReadFile(proc, "statm")
	if fields := strings.Fields(string(data)); err == nil && len(fields) >= 2 {
		pages, err := strconv.ParseInt(fields[1], 10, 64)
		pageSize := int64(os.Getpagesize())
		if err == nil && pages > 0 && pages <= math.MaxInt64/pageSize {
			return ProcessMemory{Source: "statm", rssBytes: pages * pageSize}
		}
	}
	return ProcessMemory{}
}

// Linux reports smaps sizes in KiB. Use -1 to distinguish invalid data from zero.
func procBytes(value []byte) int64 {
	number, ok := bytes.CutSuffix(value, []byte(" kB"))
	if !ok {
		return -1
	}
	kb, err := strconv.ParseUint(string(bytes.TrimSpace(number)), 10, 53)
	if err != nil {
		return -1
	}
	return int64(kb << 10)
}

// Stream one mapping at a time. A private copy of a file page is already
// counted in Anonymous, so only the remainder can be executable or mapped.
func readMappings(lines *bufio.Scanner) ProcessMemory {
	var parts ResidentBreakdown
	var total, rss int64
	var executable, inMapping bool
	for lines.Scan() {
		line := lines.Bytes()
		switch {
		case bytes.HasPrefix(line, []byte("Rss:")):
			if !inMapping || rss >= 0 {
				return ProcessMemory{}
			}
			rss = procBytes(line[len("Rss:"):])
		case bytes.HasPrefix(line, []byte("Anonymous:")):
			anonymous := procBytes(line[len("Anonymous:"):])
			if !inMapping || anonymous < 0 || anonymous > rss || rss > math.MaxInt64-total {
				return ProcessMemory{}
			}
			total += rss
			parts.AnonymousBytes += anonymous
			if executable {
				parts.ExecutableBytes += rss - anonymous
			} else {
				parts.MappedBytes += rss - anonymous
			}
			inMapping = false
		default:
			first, _, _ := bytes.Cut(line, []byte(" "))
			if !bytes.Contains(first, []byte("-")) {
				continue
			}
			fields := bytes.Fields(line)
			if inMapping || len(fields) < 5 || len(fields[1]) != 4 {
				return ProcessMemory{}
			}
			// An executable region with no inode (e.g. vDSO) isn't a file.
			executable = fields[1][2] == 'x' && string(fields[4]) != "0"
			inMapping, rss = true, -1
		}
	}
	if lines.Err() != nil || inMapping || total == 0 {
		return ProcessMemory{}
	}
	return ProcessMemory{Source: "smaps", ResidentBreakdown: &parts, rssBytes: total}
}
