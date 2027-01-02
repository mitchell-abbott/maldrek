package gitutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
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

// LinkedWorktreeEntry describes a linked git worktree discovered under
// <commonDir>/worktrees/ via pure filesystem inspection.
type LinkedWorktreeEntry struct {
	Name        string // basename under <commonDir>/worktrees/
	AdminDir    string // <commonDir>/worktrees/<Name>
	GitDirPath  string // resolved path in gitdir file (<worktree>/.git)
	WorktreeDir string // filepath.Dir(GitDirPath) when ending in ".git"
	Branch      string // short branch name if HEAD is "ref: refs/heads/<branch>"; "" if detached
	Missing     bool   // true if WorktreeDir or GitDirPath does not exist
	Locked      bool   // true if <AdminDir>/locked exists
	LockReason  string // optional first line of <AdminDir>/locked
	Malformed   bool   // true if gitdir is missing, empty, symlink, or invalid
}

// ListLinkedWorktreesPureFS inspects <commonDir>/worktrees/ using pure
// filesystem calls (zero git subprocesses) and returns entries sorted by Name.
// Returns (nil, nil) when repoRoot is not a git repo or has no worktrees dir.
func ListLinkedWorktreesPureFS(repoRoot string) ([]LinkedWorktreeEntry, error) {
	ctrl := ResolveGitControlDirsPureFS(repoRoot)
	commonDir := ctrl.GitCommonDir
	if commonDir == "" {
		commonDir = ctrl.GitDir
	}
	if commonDir == "" {
		return nil, nil
	}

	worktreesDir := filepath.Join(commonDir, "worktrees")
	dirEntries, err := os.ReadDir(worktreesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	sort.Slice(dirEntries, func(i, j int) bool {
		return dirEntries[i].Name() < dirEntries[j].Name()
	})

	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	results := make([]LinkedWorktreeEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		adminDir := filepath.Join(worktreesDir, name)
		dinfo, lErr := os.Lstat(adminDir)
		if lErr != nil {
			continue
		}
		if fsutil.IsInfoSymlinkOrJunction(dinfo) || !dinfo.IsDir() {
			continue
		}

		entry := LinkedWorktreeEntry{
			Name:     name,
			AdminDir: adminDir,
		}

		gitdirFile := filepath.Join(adminDir, "gitdir")
		gdInfo, gdErr := os.Lstat(gitdirFile)
		if gdErr != nil || fsutil.IsInfoSymlinkOrJunction(gdInfo) || !gdInfo.Mode().IsRegular() {
			entry.Malformed = true
		} else if rawGitDir, ok := ReadBoundedGitPointerLine(adminDir, "gitdir"); !ok || rawGitDir == "" || strings.ContainsRune(rawGitDir, 0) {
			entry.Malformed = true
		} else {
			resolvedGitDir := ResolveGitPointerDir(adminDir, rawGitDir)
			if resolvedGitDir == "" {
				entry.Malformed = true
			} else {
				entry.GitDirPath = resolvedGitDir
				base := filepath.Base(resolvedGitDir)
				isDotGit := (caseInsensitive && strings.EqualFold(base, ".git")) || base == ".git"
				if isDotGit {
					entry.WorktreeDir = filepath.Dir(resolvedGitDir)
				} else {
					entry.WorktreeDir = resolvedGitDir
				}
				if _, wtErr := os.Lstat(entry.WorktreeDir); errors.Is(wtErr, os.ErrNotExist) {
					entry.Missing = true
				}
				if _, gpErr := os.Lstat(entry.GitDirPath); errors.Is(gpErr, os.ErrNotExist) {
					entry.Missing = true
				}
			}
		}

		if headLine, ok := ReadBoundedGitPointerLine(adminDir, "HEAD"); ok {
			if branch, isHead := strings.CutPrefix(headLine, "ref: refs/heads/"); isHead {
				entry.Branch = strings.TrimSpace(branch)
			}
		}

		lockedFile := filepath.Join(adminDir, "locked")
		if lockInfo, lockErr := os.Lstat(lockedFile); lockErr == nil {
			entry.Locked = true
			if !fsutil.IsInfoSymlinkOrJunction(lockInfo) && lockInfo.Mode().IsRegular() {
				if reason, ok := ReadBoundedGitPointerLine(adminDir, "locked"); ok {
					entry.LockReason = reason
				}
			}
		}

		results = append(results, entry)
	}
	return results, nil
}

// ResolveCurrentBranchPureFS resolves the enclosing git root and symbolic
// branch name from HEAD using pure filesystem inspection (zero subprocesses).
// It works on committed and unborn named branches and returns (gitRoot, "") on
// detached HEAD, non-branch refs, reftable repos, or invalid branch names.
func ResolveCurrentBranchPureFS(repoRoot string) (gitRoot, branch string) {
	ctrl := ResolveGitControlDirsPureFS(repoRoot)
	if ctrl.GitRoot == "" || ctrl.GitDir == "" {
		return "", ""
	}
	refBase := ctrl.GitCommonDir
	if refBase == "" {
		refBase = ctrl.GitDir
	}
	if _, err := os.Lstat(filepath.Join(refBase, "reftable")); err == nil {
		return ctrl.GitRoot, ""
	}
	line, ok := ReadBoundedGitPointerLine(ctrl.GitDir, "HEAD")
	if !ok {
		return ctrl.GitRoot, ""
	}
	if len(line) >= 4 && strings.EqualFold(line[:4], "ref:") {
		target := strings.TrimSpace(line[4:])
		if branchName, hasPrefix := strings.CutPrefix(target, "refs/heads/"); hasPrefix {
			branchName = strings.TrimSpace(branchName)
			if branchName != "" && branchName != ".invalid" && ValidateGitRef(branchName) == nil {
				return ctrl.GitRoot, branchName
			}
		}
	}
	return ctrl.GitRoot, ""
}
