package gitutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

// ReadBoundedGitPointerLine opens dir via os.OpenRoot, verifies fileName is a
// regular non-symlink/non-junction file, reads up to MaxGitPointerFileBytes as
// valid UTF-8, and returns the trimmed first line.
func ReadBoundedGitPointerLine(dir, fileName string) (string, bool) {
	if dir == "" || fileName == "" {
		return "", false
	}
	rootHandle, err := os.OpenRoot(dir)
	if err != nil {
		return "", false
	}
	defer rootHandle.Close()

	info, err := rootHandle.Lstat(fileName)
	if err != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return "", false
	}
	content, err := fsutil.ReadRegularUTF8InOpenRoot(rootHandle, fileName, filepath.Join(dir, fileName), MaxGitPointerFileBytes)
	if err != nil {
		return "", false
	}
	line, _, _ := strings.Cut(content, "\n")
	return strings.TrimSpace(strings.TrimSuffix(line, "\r")), true
}

// ResolveGitPointerDir resolves a relative or absolute gitdir/commondir pointer
// target against baseDir, refusing NUL bytes and symlink loops.
func ResolveGitPointerDir(baseDir, rawTarget string) string {
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return ""
	}
	joined := trimmed
	if !filepath.IsAbs(joined) && !fsutil.IsAnchoredPath(joined) {
		joined = fsutil.JoinPreservingRaw(baseDir, joined)
	}
	if resolved, err := fsutil.ResolvePathStrictCycles(joined); err == nil && resolved != "" {
		return resolved
	} else if errors.Is(err, fsutil.ErrSymlinkLoop) {
		return ""
	}
	return filepath.Clean(joined)
}

func sameCleanGitPath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func resolveVerifiedGitDir(baseDir, rawTarget string) string {
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return ""
	}
	joined := trimmed
	if !filepath.IsAbs(joined) && !fsutil.IsAnchoredPath(joined) {
		joined = fsutil.JoinPreservingRaw(baseDir, joined)
	}
	stripped := fsutil.StripTrailingDirMarkers(joined)
	info, err := os.Lstat(stripped)
	if err != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		return ""
	}
	resolved, err := fsutil.ResolveDirStrictCycles(joined)
	if err != nil || resolved == "" {
		return ""
	}
	rinfo, rerr := os.Lstat(resolved)
	if rerr != nil || fsutil.IsInfoSymlinkOrJunction(rinfo) || !rinfo.IsDir() {
		return ""
	}
	return resolved
}

func verifyLinkedWorktreeCommonDir(rootDir, gitDir, commonDir string) bool {
	if rootDir == "" || gitDir == "" || commonDir == "" {
		return false
	}
	commonRoot, err := fsutil.OpenVerifiedDirRoot(commonDir)
	if err != nil {
		return false
	}
	defer commonRoot.Close()

	wtParentRoot, err := fsutil.OpenVerifiedChildRoot(commonRoot, "worktrees")
	if err != nil {
		return false
	}
	defer wtParentRoot.Close()

	worktreesDir := filepath.Join(commonDir, "worktrees")
	if !fsutil.IsWithinRoot(worktreesDir, gitDir) || sameCleanGitPath(worktreesDir, gitDir) {
		return false
	}
	rel, err := filepath.Rel(worktreesDir, gitDir)
	if err != nil || rel == "" || rel == "." {
		return false
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	curRoot := wtParentRoot
	var opened []*os.Root
	defer func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}()
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		next, oerr := fsutil.OpenVerifiedChildRoot(curRoot, seg)
		if oerr != nil {
			return false
		}
		opened = append(opened, next)
		curRoot = next
	}

	backLine, ok := ReadBoundedGitPointerLine(gitDir, "gitdir")
	if !ok || backLine == "" || strings.ContainsRune(backLine, 0) {
		return false
	}
	joinedBack := backLine
	if !filepath.IsAbs(joinedBack) && !fsutil.IsAnchoredPath(joinedBack) {
		joinedBack = fsutil.JoinPreservingRaw(gitDir, backLine)
	}
	binfo, berr := os.Lstat(fsutil.StripTrailingDirMarkers(joinedBack))
	if berr != nil || fsutil.IsInfoSymlinkOrJunction(binfo) || !binfo.Mode().IsRegular() {
		return false
	}
	backResolved := ResolveGitPointerDir(gitDir, backLine)
	if backResolved == "" {
		return false
	}
	return sameCleanGitPath(backResolved, filepath.Join(rootDir, ".git"))
}

func resolveGitControlDirsAtRoot(rootDir string) (GitControlDirs, bool) {
	rootHandle, err := os.OpenRoot(rootDir)
	if err != nil {
		return GitControlDirs{}, false
	}
	info, err := rootHandle.Lstat(".git")
	_ = rootHandle.Close()
	if err != nil {
		return GitControlDirs{}, false
	}
	// Refuse symlink/junction .git markers fail-closed.
	if fsutil.IsInfoSymlinkOrJunction(info) {
		return GitControlDirs{}, true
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
		dirs.GitDir = resolveVerifiedGitDir(rootDir, line[7:])
	default:
		// Refuse non-regular/non-dir .git entries (FIFOs, sockets, devices).
		return GitControlDirs{}, true
	}

	if dirs.GitDir != "" {
		if commonLine, ok := ReadBoundedGitPointerLine(dirs.GitDir, "commondir"); ok && commonLine != "" {
			candCommon := resolveVerifiedGitDir(dirs.GitDir, commonLine)
			if candCommon != "" && verifyLinkedWorktreeCommonDir(rootDir, dirs.GitDir, candCommon) {
				dirs.GitCommonDir = candCommon
			}
		}
	}
	return dirs, true
}

// ResolveGitControlDirsPureFS walks upward from startDir to locate the nearest
// enclosing .git directory or regular gitdir pointer file using os.OpenRoot and
// zero subprocesses. Linked worktrees populate GitCommonDir via commondir;
// standard repos and submodules (no commondir) leave GitCommonDir empty.
//
// Symlink/junction .git markers, symlink cycles, non-regular entries, and
// non-git directories return a zero GitControlDirs value.
func ResolveGitControlDirsPureFS(startDir string) GitControlDirs {
	if strings.TrimSpace(startDir) == "" {
		return GitControlDirs{}
	}
	resolved, err := fsutil.ResolveDirStrictCycles(startDir)
	if err != nil || resolved == "" {
		return GitControlDirs{}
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
