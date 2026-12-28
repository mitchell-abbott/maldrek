package gitutil

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
)

// MaxGitPointerFileBytes caps reads of .git pointer, commondir, and HEAD files
// so pure-FS git control-dir resolution never buffers unbounded content.
const MaxGitPointerFileBytes = 4096

// GitControlDirs holds the resolved working-tree root and git metadata
// directories discovered via pure filesystem inspection (zero subprocesses).
type GitControlDirs struct {
	// GitRoot is the canonical enclosing working-tree root containing the .git marker.
	GitRoot string
	// GitDir is the resolved git directory (the .git directory itself or linked worktree/submodule gitdir).
	GitDir string
	// GitCommonDir is the resolved shared git directory when a commondir file exists; "" otherwise.
	GitCommonDir string
}

// ReadBoundedGitPointerLine reads fileName inside dir up to
// MaxGitPointerFileBytes as valid UTF-8 and returns the trimmed first line.
func ReadBoundedGitPointerLine(dir, fileName string) (string, bool) {
	if dir == "" || fileName == "" {
		return "", false
	}
	target := filepath.Join(dir, fileName)
	content, err := fsutil.ReadRegularUTF8Bounded(target, MaxGitPointerFileBytes)
	if err != nil {
		return "", false
	}
	line, _, _ := strings.Cut(content, "\n")
	return strings.TrimSpace(strings.TrimSuffix(line, "\r")), true
}

// ResolveGitPointerDir resolves a relative or absolute gitdir/commondir pointer
// target against baseDir.
func ResolveGitPointerDir(baseDir, rawTarget string) string {
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return ""
	}
	joined := trimmed
	if !filepath.IsAbs(joined) && !fsutil.IsAnchoredPath(joined) {
		joined = filepath.Join(baseDir, joined)
	}
	if resolved, err := filepath.EvalSymlinks(joined); err == nil && resolved != "" {
		return resolved
	}
	return filepath.Clean(joined)
}

func resolveExistingGitDir(baseDir, rawTarget string) string {
	cand := ResolveGitPointerDir(baseDir, rawTarget)
	if cand == "" {
		return ""
	}
	info, err := os.Stat(cand)
	if err != nil || !info.IsDir() {
		return ""
	}
	return cand
}

func resolveGitControlDirsAtRoot(rootDir string) (GitControlDirs, bool) {
	info, err := os.Lstat(filepath.Join(rootDir, ".git"))
	if err != nil {
		return GitControlDirs{}, false
	}
	dirs := GitControlDirs{GitRoot: rootDir}
	switch {
	case info.IsDir():
		dirs.GitDir = filepath.Join(rootDir, ".git")
	case info.Mode().IsRegular():
		line, ok := ReadBoundedGitPointerLine(rootDir, ".git")
		if !ok || len(line) < 7 || !strings.EqualFold(line[:7], "gitdir:") {
			return GitControlDirs{}, true
		}
		dirs.GitDir = resolveExistingGitDir(rootDir, line[7:])
	default:
		return GitControlDirs{}, true
	}

	if dirs.GitDir != "" {
		if commonLine, ok := ReadBoundedGitPointerLine(dirs.GitDir, "commondir"); ok && commonLine != "" {
			dirs.GitCommonDir = resolveExistingGitDir(dirs.GitDir, commonLine)
		}
	}
	return dirs, true
}

// ResolveGitControlDirsPureFS walks upward from startDir to locate the nearest
// enclosing .git directory or regular gitdir pointer file with zero
// subprocesses. Linked worktrees populate GitCommonDir via commondir; standard
// repos and submodules (no commondir) leave GitCommonDir empty.
func ResolveGitControlDirsPureFS(startDir string) GitControlDirs {
	if strings.TrimSpace(startDir) == "" {
		return GitControlDirs{}
	}
	absStart, err := filepath.Abs(startDir)
	if err != nil {
		absStart = filepath.Clean(startDir)
	}
	resolved, err := fsutil.ResolveExistingPrefix(absStart)
	if err != nil {
		resolved = filepath.Clean(absStart)
	}
	cur := resolved
	for {
		if dirs, found := resolveGitControlDirsAtRoot(cur); found {
			return dirs
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return GitControlDirs{}
		}
		cur = parent
	}
}
