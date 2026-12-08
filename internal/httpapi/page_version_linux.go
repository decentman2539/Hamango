package httpapi

import (
	"fmt"
	"os"
	"syscall"
)

// A restored mtime can survive both replacement and in-place edits.
func pageFileVersion(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x-%x", stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec, info.ModTime().UnixNano(), info.Size())
}
