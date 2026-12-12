package archive

import (
	"os"
	"strconv"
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
