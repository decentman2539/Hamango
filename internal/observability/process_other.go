//go:build !linux

package observability

import "time"

// Runtime heap and goroutine metrics remain available without Linux procfs.
func processUsage() (time.Duration, int64) { return -1, 0 }
