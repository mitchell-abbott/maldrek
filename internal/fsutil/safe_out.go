package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func pathContainsDotGitSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

// WriteFileSafelyForRepo atomically writes data to outPath, rejecting empty,
// NUL-containing, trailing-separator, `.`/`..`, directory, symlink leaf, and
// `.git` control-directory targets. Writes use mode 0644 inside repoRoot and
// 0600 outside repoRoot.
func WriteFileSafelyForRepo(outPath, repoRoot string, data []byte) (string, error) {
	if strings.TrimSpace(outPath) == "" {
		return "", fmt.Errorf("%w: output path must be non-empty", ErrInvalidPath)
	}
	if strings.ContainsRune(outPath, 0) {
		return "", fmt.Errorf("%w: output path must not contain NUL bytes", ErrInvalidPath)
	}
	if strings.HasSuffix(outPath, "/") || (runtime.GOOS == "windows" && strings.HasSuffix(outPath, `\`)) {
		return "", fmt.Errorf("%w: output path must not end with a path separator: %s", ErrInvalidPath, outPath)
	}
	base := filepath.Base(outPath)
	if base == "." || base == ".." {
		return "", fmt.Errorf("%w: output path must reference a regular file, not %q: %s", ErrInvalidPath, base, outPath)
	}
	if isLink, lerr := IsSymlinkOrJunction(outPath); lerr != nil {
		return "", lerr
	} else if isLink {
		return "", fmt.Errorf("%w: refusing to write output through symlink: %s", ErrSymlinkOrJunction, outPath)
	}
	resolvedDir, err := ResolveExistingPrefix(filepath.Dir(outPath))
	if err != nil {
		return "", err
	}
	absOut := filepath.Join(resolvedDir, base)
	if info, lerr := os.Lstat(absOut); lerr == nil {
		if IsInfoSymlinkOrJunction(info) {
			return "", fmt.Errorf("%w: refusing to write output through symlink: %s", ErrSymlinkOrJunction, absOut)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%w: output path must be a regular file: %s", ErrNotRegularFile, absOut)
		}
	} else if !os.IsNotExist(lerr) {
		return "", lerr
	}
	if pathContainsDotGitSegment(outPath) || pathContainsDotGitSegment(absOut) {
		return "", fmt.Errorf("%w: refusing to write inside .git control directory: %s", ErrInvalidPath, outPath)
	}
	perm := os.FileMode(0o600)
	if strings.TrimSpace(repoRoot) != "" {
		if resolvedRepo, rerr := ResolveExistingPrefix(repoRoot); rerr == nil && IsWithinRoot(resolvedRepo, absOut) {
			perm = 0o644
		}
	}
	if err := WriteFileAtomic(absOut, data, perm); err != nil {
		return "", err
	}
	return absOut, nil
}
