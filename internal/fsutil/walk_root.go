package fsutil

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// RootWalkBudget defines hard resource ceilings for bounded directory walks and
// regular-file reads. Zero or negative caps fail closed.
type RootWalkBudget struct {
	MaxFiles      int
	MaxDirs       int
	MaxEntries    int
	MaxDirDepth   int
	MaxFileBytes  int64
	MaxTotalBytes int64
}

// RootWalkState tracks scan-wide I/O budgets, directory/entry visit counts,
// truncation status, and duplicate load tracking.
type RootWalkState struct {
	Budget          RootWalkBudget
	FileCount       int
	TotalBytes      int64
	VisitedDirs     int
	VisitedEntries  int
	Truncated       bool
	loadedPaths     map[string]bool
	loadedByLower   map[string]bool
	caseInsensitive bool
}

// NewRootWalkState allocates a RootWalkState initialized with budget and
// filesystem case-sensitivity mode.
func NewRootWalkState(budget RootWalkBudget, caseInsensitive bool) *RootWalkState {
	return &RootWalkState{
		Budget:          budget,
		loadedPaths:     make(map[string]bool),
		loadedByLower:   make(map[string]bool),
		caseInsensitive: caseInsensitive,
	}
}

// BudgetExhausted reports whether file-count or total-byte scan budgets have
// been reached, marking Truncated = true when exhausted.
func (s *RootWalkState) BudgetExhausted() bool {
	if s == nil {
		return true
	}
	if s.FileCount >= s.Budget.MaxFiles || s.TotalBytes >= s.Budget.MaxTotalBytes {
		s.Truncated = true
		return true
	}
	return false
}

// IsLoaded reports whether relPath has already been marked loaded (matching
// case-insensitively when configured).
func (s *RootWalkState) IsLoaded(relPath string) bool {
	if s == nil {
		return false
	}
	if s.loadedPaths[relPath] {
		return true
	}
	return s.caseInsensitive && s.loadedByLower[strings.ToLower(relPath)]
}

// MarkLoaded records relPath in exact-path and lowercase alias tables.
func (s *RootWalkState) MarkLoaded(relPath string) {
	if s == nil {
		return
	}
	if s.loadedPaths == nil {
		s.loadedPaths = make(map[string]bool)
	}
	if s.loadedByLower == nil {
		s.loadedByLower = make(map[string]bool)
	}
	s.loadedPaths[relPath] = true
	s.loadedByLower[strings.ToLower(relPath)] = true
}

// BoundedWalkOptions configures WalkRepoBounded traversal behavior.
type BoundedWalkOptions struct {
	// StartRelDir is an optional slash-separated relative prefix prepended to
	// visited relPath values (empty or "." for rootDir).
	StartRelDir string
	// State holds budgets, counters, truncation flag, and loaded-file tracking.
	State *RootWalkState
	// SkipDir is invoked before descending into each directory entry.
	// Returning true prunes that directory without counting it toward MaxDirs.
	SkipDir func(name, relPath string) bool
	// VisitFile is invoked for each non-symlink regular file entry in
	// deterministic lexicographical order within each directory.
	VisitFile func(fullPath, name, relPath string, info os.FileInfo)
}

// WalkRepoBounded traverses rootDir using filepath.WalkDir, skipping symlinks
// and configured skip directories while enforcing depth, directory-count,
// entry-count, file-count, and byte budgets in deterministic sorted order.
func WalkRepoBounded(rootDir string, opts BoundedWalkOptions) {
	state := opts.State
	if rootDir == "" || state == nil || state.BudgetExhausted() {
		return
	}
	cleanRoot := filepath.Clean(rootDir)
	startRel := strings.TrimRight(opts.StartRelDir, "/")
	if startRel == "." {
		startRel = ""
	}

	_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if state.BudgetExhausted() {
			return filepath.SkipAll
		}
		relFS, rerr := filepath.Rel(cleanRoot, path)
		if rerr != nil {
			return nil
		}
		if relFS == "." {
			if state.VisitedDirs >= state.Budget.MaxDirs {
				state.Truncated = true
				return filepath.SkipAll
			}
			state.VisitedDirs++
			return nil
		}
		if state.VisitedEntries >= state.Budget.MaxEntries {
			state.Truncated = true
			return filepath.SkipAll
		}
		state.VisitedEntries++

		if IsDirEntrySymlinkOrJunction(d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		relSlash := filepath.ToSlash(relFS)
		relPath := relSlash
		if startRel != "" {
			relPath = startRel + "/" + relSlash
		}
		name := d.Name()
		depth := strings.Count(relSlash, "/")

		if d.IsDir() {
			if opts.SkipDir != nil && opts.SkipDir(name, relPath) {
				return filepath.SkipDir
			}
			if depth >= state.Budget.MaxDirDepth || state.VisitedDirs >= state.Budget.MaxDirs {
				state.Truncated = true
				return filepath.SkipDir
			}
			state.VisitedDirs++
			return nil
		}

		if depth > state.Budget.MaxDirDepth {
			state.Truncated = true
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
			return nil
		}
		if opts.VisitFile != nil {
			opts.VisitFile(path, name, relPath, info)
		}
		return nil
	})
}

// ReadBudgetedRegularUTF8 reads a non-empty, NUL-free, valid UTF-8 regular file
// while enforcing RootWalkState file-count, per-file byte, and total-byte budgets.
// Returns (content, true, nil) on success, or ("", false, err) when skipped or rejected.
func ReadBudgetedRegularUTF8(path, relPath string, state *RootWalkState) (string, bool, error) {
	if state == nil || state.BudgetExhausted() || state.IsLoaded(relPath) {
		return "", false, nil
	}
	remainingBytes := state.Budget.MaxTotalBytes - state.TotalBytes
	limitBytes := min(state.Budget.MaxFileBytes, remainingBytes)
	if limitBytes <= 0 {
		state.Truncated = true
		return "", false, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", false, err
	}
	if IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", false, nil
	}
	state.MarkLoaded(relPath)
	if info.Size() > limitBytes {
		state.FileCount++
		state.TotalBytes += min(info.Size(), limitBytes)
		state.Truncated = true
		return "", false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	raw, readErr := io.ReadAll(io.LimitReader(f, limitBytes+1))
	state.FileCount++
	charged := int64(len(raw))
	if charged == 0 && info.Size() > 0 {
		charged = min(info.Size(), limitBytes)
	}
	state.TotalBytes += charged

	if int64(len(raw)) > limitBytes {
		state.Truncated = true
		return "", false, nil
	}
	if readErr != nil {
		return "", false, readErr
	}
	if len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", false, nil
	}
	return string(raw), true, nil
}

// defaultSkipDirs is the canonical 23-entry set of build, dependency, cache,
// and VCS directories pruned during repository scans.
var defaultSkipDirs = map[string]bool{
	".git":          true,
	"vendor":        true,
	"node_modules":  true,
	"dist":          true,
	"build":         true,
	"target":        true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	".pytest_cache": true,
	".terraform":    true,
	".next":         true,
	".nuxt":         true,
	".dart_tool":    true,
	".gradle":       true,
	".zig-cache":    true,
	"zig-out":       true,
	"_build":        true,
	"bin":           true,
	"obj":           true,
	"deps":          true,
	"out":           true,
	"coverage":      true,
}

// IsDefaultSkipDir reports whether directory basename name matches the
// canonical 23-entry default skip-directory set case-insensitively.
func IsDefaultSkipDir(name string) bool {
	return defaultSkipDirs[strings.ToLower(name)]
}

// IsDefaultSkipDirExact reports whether directory basename name matches the
// canonical 23-entry default skip-directory set using exact case matching.
func IsDefaultSkipDirExact(name string) bool {
	return defaultSkipDirs[name]
}

// NormalizeLineEndings lazily converts CRLF ("\r\n") and lone CR ("\r") to LF
// ("\n"), performing zero allocations when s contains no '\r'.
func NormalizeLineEndings(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.IndexByte(s, '\r') >= 0 {
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	return s
}
