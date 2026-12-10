//go:build !linux

package scan

import "os"

// Without a reliable change timestamp, serve the page on revalidation.
func FileVersion(os.FileInfo) string { return "" }
