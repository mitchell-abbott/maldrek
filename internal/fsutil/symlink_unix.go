//go:build !windows

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// IsSymlinkOrJunction reports whether path is a symbolic link.
//
// Returns (false, nil) when path does not exist or an intermediate component is
// not a directory.
func IsSymlinkOrJunction(path string) (bool, error) {
	if err := validateRawPath(path); err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	return IsInfoSymlinkOrJunction(info), nil
}

// IsInfoSymlinkOrJunction reports whether an os.Lstat FileInfo describes a
// symbolic link.
func IsInfoSymlinkOrJunction(info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}

// IsDirEntrySymlinkOrJunction reports whether an fs.DirEntry describes a
// symbolic link (or Windows NTFS directory junction / reparse point) without
// following it.
func IsDirEntrySymlinkOrJunction(d fs.DirEntry) bool {
	if d == nil {
		return false
	}
	if d.Type()&os.ModeSymlink != 0 {
		return true
	}
	if d.Type() == 0 {
		info, err := d.Info()
		return err == nil && IsInfoSymlinkOrJunction(info)
	}
	return false
}
