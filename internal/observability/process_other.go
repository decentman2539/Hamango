//go:build !linux

package observability

import "time"

// Runtime heap and goroutine metrics remain available without Linux procfs.
func processUsage() (time.Duration, ProcessMemory) { return -1, ProcessMemory{} }
func systemIO() ioCounters                         { return ioCounters{} }
