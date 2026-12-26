//go:build !linux

package archive

import "os"

// Without a reliable change timestamp, serve the page on revalidation.
func FileVersion(os.FileInfo) string { return "" }

func LinkKey(stamp string) string { return stamp }
