package archive

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// A restored mtime can survive both replacement and in-place edits.
func FileVersion(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	// Six hexadecimal integers of up to 16 digits, plus signs and separators.
	var buffer [112]byte
	version := strconv.AppendUint(buffer[:0], uint64(stat.Dev), 16)
	version = strconv.AppendUint(append(version, '-'), uint64(stat.Ino), 16)
	for _, field := range [...]int64{int64(stat.Ctim.Sec), int64(stat.Ctim.Nsec), info.ModTime().UnixNano(), info.Size()} {
		version = strconv.AppendInt(append(version, '-'), field, 16)
	}
	return string(version)
}

// LinkKey groups paths to recheck, never to reuse cached data. Link creation
// changes ctime, but leaves the device and inode at the start of the stamp.
func LinkKey(stamp string) string {
	_, rest, _ := strings.Cut(stamp, "-")
	if i := strings.IndexByte(rest, '-'); i >= 0 {
		return stamp[:len(stamp)-len(rest)+i]
	}
	return stamp
}
