//go:build !linux

package httpapi

import "os"

// Without a reliable change timestamp, serve the page on revalidation.
func pageFileVersion(os.FileInfo) string { return "" }
