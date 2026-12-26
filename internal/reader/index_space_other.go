//go:build !linux

package reader

import "errors"

// The archive package also disables reliable file stamps on these platforms.
func indexPreviewFreeBytes(string) (uint64, error) { return 0, errors.ErrUnsupported }
