// Package fsutil provides cross-platform filesystem helpers:
// symlink/NTFS-junction detection, root containment checks, bounded regular-file
// UTF-8 reads, atomic file writes, safe repo-aware output writes, and disk space checks.
package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Sentinel errors returned by fsutil helpers.
var (
	ErrInvalidPath       = errors.New("invalid filesystem path")
	ErrSymlinkOrJunction = errors.New("refusing to traverse or modify symlink or junction")
	ErrPathEscapesRoot   = errors.New("path escapes root directory")
	ErrNotRegularFile    = errors.New("not a regular file")
	ErrFileTooLarge      = errors.New("file exceeds maximum allowed size")
	ErrInvalidUTF8       = errors.New("file is not valid UTF-8")
)

// FileTooLargeError is returned when a file exceeds the configured byte limit.
type FileTooLargeError struct {
	Path     string
	MaxBytes int64
}

func (e *FileTooLargeError) Error() string {
	return fmt.Sprintf("%s: %s (limit %d bytes)", ErrFileTooLarge.Error(), e.Path, e.MaxBytes)
}

func (e *FileTooLargeError) Unwrap() error {
	return ErrFileTooLarge
}

func validateRawPath(rawPath string) error {
	if rawPath == "" {
		return fmt.Errorf("%w: empty path", ErrInvalidPath)
	}
	if strings.ContainsRune(rawPath, 0) {
		return fmt.Errorf("%w: path contains NUL byte", ErrInvalidPath)
	}
	return nil
}

// IsFilesystemRoot reports whether path refers to a filesystem root directory
// (e.g. "/" on POSIX or "C:\" on Windows).
func IsFilesystemRoot(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	clean := filepath.Clean(path)
	return filepath.Dir(clean) == clean
}

// IsAnchoredPath reports whether raw is absolute, rooted, drive-relative, or UNC
// on POSIX or Windows.
func IsAnchoredPath(raw string) bool {
	if raw == "" {
		return false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return true
	}
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return true
	}
	return len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z'))
}

// IsWindowsPlatform reports whether platform names Windows ("windows" or "win32",
// case-insensitive after trimming whitespace).
func IsWindowsPlatform(platform string) bool {
	plat := strings.ToLower(strings.TrimSpace(platform))
	return plat == "windows" || plat == "win32"
}

// IsWithinRoot reports whether target is equal to or contained within root.
// Comparisons are case-insensitive on darwin and windows.
func IsWithinRoot(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		absRoot = strings.ToLower(absRoot)
		absTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// ResolveExistingPrefix converts path to an absolute path and resolves symlinks
// on its deepest existing ancestor, re-appending any non-existent suffix.
func ResolveExistingPrefix(path string) (string, error) {
	if err := validateRawPath(path); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail []string
	cur := abs
	for {
		resolved, evalErr := filepath.EvalSymlinks(cur)
		if evalErr == nil {
			if len(tail) > 0 {
				if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
					return "", &os.PathError{
						Op:   "stat",
						Path: abs,
						Err:  fmt.Errorf("%w: ancestor %s is not a directory", ErrInvalidPath, resolved),
					}
				}
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(evalErr, os.ErrNotExist) {
			return "", evalErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// EnsureContained resolves symlinks on the existing prefixes of root and target
// and verifies that target stays within root, rejecting ".." escapes.
func EnsureContained(root, target string) (string, error) {
	if err := validateRawPath(root); err != nil {
		return "", err
	}
	if err := validateRawPath(target); err != nil {
		return "", err
	}
	resolvedRoot, err := ResolveExistingPrefix(root)
	if err != nil {
		return "", err
	}
	candidate := target
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(resolvedRoot, candidate)
	}
	resolvedTarget, err := ResolveExistingPrefix(candidate)
	if err != nil {
		return "", err
	}
	if !IsWithinRoot(resolvedRoot, resolvedTarget) {
		return "", fmt.Errorf("%w: %s (root %s)", ErrPathEscapesRoot, target, root)
	}
	return resolvedTarget, nil
}

// ReadBytesBounded opens path, verifies it is a regular file, and reads at most
// maxBytes bytes. Returns *FileTooLargeError if the file exceeds maxBytes.
func ReadBytesBounded(path string, maxBytes int64) ([]byte, error) {
	if err := validateRawPath(path); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: maxBytes must be positive", ErrInvalidPath)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegularFile, path)
	}
	if info.Size() > maxBytes {
		return nil, &FileTooLargeError{Path: path, MaxBytes: maxBytes}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, &FileTooLargeError{Path: path, MaxBytes: maxBytes}
	}
	return data, nil
}

// ReadRegularUTF8Bounded reads a regular file up to maxBytes bytes and validates
// that its contents are valid UTF-8.
func ReadRegularUTF8Bounded(path string, maxBytes int64) (string, error) {
	data, err := ReadBytesBounded(path, maxBytes)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("%w: %s", ErrInvalidUTF8, path)
	}
	return string(data), nil
}

// ReadRegularUTF8InRoot verifies relPath stays within root and reads it as
// bounded valid UTF-8.
func ReadRegularUTF8InRoot(root, relPath string, maxBytes int64) (string, error) {
	if err := validateRawPath(relPath); err != nil {
		return "", err
	}
	contained, err := EnsureContained(root, relPath)
	if err != nil {
		return "", err
	}
	return ReadRegularUTF8Bounded(contained, maxBytes)
}

// WriteFileAtomic atomically writes data to path via a temp file in the same
// directory, rejecting a symlink or junction leaf target. When perm is 0, an
// existing regular file's permissions are preserved (defaulting to 0o644).
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := validateRawPath(path); err != nil {
		return err
	}
	isLink, err := IsSymlinkOrJunction(path)
	if err != nil {
		return err
	}
	if isLink {
		return fmt.Errorf("%w: %s", ErrSymlinkOrJunction, path)
	}
	if perm == 0 {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
			perm = info.Mode().Perm()
		} else {
			perm = 0o644
		}
	}
	dirPerm := os.FileMode(0o755)
	if perm&0o077 == 0 {
		dirPerm = 0o700
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".maldrek-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WriteFileAtomicInRoot verifies relPath's parent directory stays within root
// and atomically writes data without following a leaf symlink or junction.
func WriteFileAtomicInRoot(root, relPath string, data []byte, perm os.FileMode) error {
	if err := validateRawPath(relPath); err != nil {
		return err
	}
	if strings.HasSuffix(relPath, "/") || (runtime.GOOS == "windows" && strings.HasSuffix(relPath, `\`)) {
		return fmt.Errorf("%w: target path must not end with path separator: %s", ErrInvalidPath, relPath)
	}
	cleanRel := filepath.Clean(relPath)
	base := filepath.Base(cleanRel)
	if cleanRel == "." || cleanRel == ".." || base == "" || base == "." || base == ".." || base == string(os.PathSeparator) || IsFilesystemRoot(cleanRel) {
		return fmt.Errorf("%w: invalid target file path: %s", ErrInvalidPath, relPath)
	}
	containedDir, err := EnsureContained(root, filepath.Dir(cleanRel))
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(containedDir, base), data, perm)
}

// RemoveDirNoFollow removes root (a regular non-symlink directory) and all its
// descendants without following symlinks or NTFS junctions. Nested symlinks or
// junctions are unlinked via os.Remove without descending into their targets.
// Returns nil if root does not exist; ErrSymlinkOrJunction if root is a symlink
// or junction; ErrInvalidPath if root is empty, contains NUL, is a filesystem
// root, or is not a directory.
func RemoveDirNoFollow(root string) error {
	if err := validateRawPath(root); err != nil {
		return err
	}
	if IsFilesystemRoot(root) {
		return fmt.Errorf("%w: refusing to remove filesystem root: %s", ErrInvalidPath, root)
	}
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	isLink, err := IsSymlinkOrJunction(root)
	if err != nil {
		return err
	}
	if isLink {
		return fmt.Errorf("%w: %s", ErrSymlinkOrJunction, root)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: not a directory: %s", ErrInvalidPath, root)
	}

	var dirs []string
	var firstErr error
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			if errors.Is(wErr, os.ErrNotExist) {
				return nil
			}
			if firstErr == nil {
				firstErr = wErr
			}
			return nil
		}
		if p == root {
			dirs = append(dirs, p)
			return nil
		}
		entryIsLink := d.Type()&os.ModeSymlink != 0
		if !entryIsLink {
			if jLink, jErr := IsSymlinkOrJunction(p); jErr != nil {
				if !errors.Is(jErr, os.ErrNotExist) && firstErr == nil {
					firstErr = jErr
				}
				return nil
			} else if jLink {
				entryIsLink = true
			}
		}
		if entryIsLink {
			if remErr := os.Remove(p); remErr != nil && !errors.Is(remErr, os.ErrNotExist) && firstErr == nil {
				firstErr = remErr
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if remErr := os.Remove(p); remErr != nil && !errors.Is(remErr, os.ErrNotExist) && firstErr == nil {
			firstErr = remErr
		}
		return nil
	})
	if walkErr != nil && firstErr == nil {
		firstErr = walkErr
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if remErr := os.Remove(dirs[i]); remErr != nil && !errors.Is(remErr, os.ErrNotExist) && firstErr == nil {
			firstErr = remErr
		}
	}
	return firstErr
}

// DirSizeStats summarizes regular file sizes and counts discovered by DirSizeNoFollow.
type DirSizeStats struct {
	Bytes     int64
	Files     int
	Truncated bool
}

// RemoveFileNoFollow unlinks a single regular file without following symlinks
// or NTFS junctions. Returns (0, false, nil) if path does not exist,
// ErrSymlinkOrJunction if the leaf is a symlink or junction, and ErrInvalidPath
// if path is empty, contains NUL, is a filesystem root, or is a directory.
func RemoveFileNoFollow(path string) (int64, bool, error) {
	if err := validateRawPath(path); err != nil {
		return 0, false, err
	}
	if IsFilesystemRoot(path) {
		return 0, false, fmt.Errorf("%w: refusing to remove filesystem root: %s", ErrInvalidPath, path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if IsInfoSymlinkOrJunction(info) {
		return 0, false, fmt.Errorf("%w: %s", ErrSymlinkOrJunction, path)
	}
	if info.IsDir() {
		return 0, false, fmt.Errorf("%w: path is a directory: %s", ErrInvalidPath, path)
	}
	if !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("%w: %s", ErrNotRegularFile, path)
	}
	size := info.Size()
	if remErr := os.Remove(path); remErr != nil {
		if errors.Is(remErr, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, remErr
	}
	return size, true, nil
}

// DirSizeNoFollow sums regular file byte sizes and file counts under root
// without following symlinks or NTFS junctions. Returns zero DirSizeStats if
// root does not exist, ErrSymlinkOrJunction if root itself is a symlink or
// junction, and sets Truncated=true when maxEntries > 0 limits traversal.
func DirSizeNoFollow(root string, maxEntries int) (DirSizeStats, error) {
	if err := validateRawPath(root); err != nil {
		return DirSizeStats{}, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DirSizeStats{}, nil
		}
		return DirSizeStats{}, err
	}
	if IsInfoSymlinkOrJunction(info) {
		return DirSizeStats{}, fmt.Errorf("%w: %s", ErrSymlinkOrJunction, root)
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() {
			return DirSizeStats{Bytes: info.Size(), Files: 1}, nil
		}
		return DirSizeStats{}, nil
	}

	var stats DirSizeStats
	visited := 0
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			if errors.Is(wErr, os.ErrNotExist) {
				return nil
			}
			return wErr
		}
		if p == root {
			return nil
		}
		if maxEntries > 0 && visited >= maxEntries {
			stats.Truncated = true
			return filepath.SkipAll
		}
		visited++

		entryInfo, lErr := d.Info()
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				return nil
			}
			return nil
		}
		if IsInfoSymlinkOrJunction(entryInfo) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entryInfo.IsDir() {
			return nil
		}
		if entryInfo.Mode().IsRegular() {
			stats.Bytes += entryInfo.Size()
			stats.Files++
		}
		return nil
	})
	if walkErr != nil {
		return stats, walkErr
	}
	return stats, nil
}
