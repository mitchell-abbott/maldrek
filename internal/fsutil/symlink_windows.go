//go:build windows

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

const (
	winErrorFileNotFound syscall.Errno = 2
	winErrorPathNotFound syscall.Errno = 3
)

// IsSymlinkOrJunction reports whether path is a symbolic link or Windows NTFS
// directory junction / reparse point.
//
// Returns (false, nil) when path does not exist.
func IsSymlinkOrJunction(path string) (bool, error) {
	if err := validateRawPath(path); err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) ||
			errors.Is(err, winErrorFileNotFound) ||
			errors.Is(err, winErrorPathNotFound) {
			return false, nil
		}
		return false, err
	}
	return IsInfoSymlinkOrJunction(info), nil
}

// IsInfoSymlinkOrJunction reports whether an os.Lstat FileInfo describes a
// symbolic link or Windows NTFS directory junction / reparse point.
func IsInfoSymlinkOrJunction(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if sys, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		return sys.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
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
	if d.IsDir() || d.Type() == 0 || d.Type()&fs.ModeIrregular != 0 {
		info, err := d.Info()
		return err == nil && IsInfoSymlinkOrJunction(info)
	}
	return false
}
