package hygiene

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
)

type validatedTempTarget struct {
	path  string
	isDir bool
}

func samePath(a, b, platform string) bool {
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if isCaseInsensitivePlatform(platform) {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func isWithinOrEqual(root, target, platform string) bool {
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
	if isCaseInsensitivePlatform(platform) {
		absRoot = strings.ToLower(absRoot)
		absTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel))
}

func resolveHomeForValidation(opts CleanOptions) string {
	if strings.TrimSpace(opts.HomeDir) != "" {
		if abs, err := filepath.Abs(opts.HomeDir); err == nil {
			if real, rerr := filepath.EvalSymlinks(abs); rerr == nil && real != "" {
				return real
			}
			return abs
		}
	}
	if opts.Env != nil {
		if h := strings.TrimSpace(opts.Env["HOME"]); h != "" {
			if abs, err := filepath.Abs(h); err == nil {
				if real, rerr := filepath.EvalSymlinks(abs); rerr == nil && real != "" {
					return real
				}
				return abs
			}
		}
	}
	if runtime.GOOS != "windows" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			if real, rerr := filepath.EvalSymlinks(h); rerr == nil && real != "" {
				return real
			}
			return h
		}
	}
	return ""
}

func validateExplicitTempPaths(
	ctx context.Context,
	resolvedRepo, storeRepo, gitRoot string,
	opts CleanOptions,
) ([]validatedTempTarget, error) {
	if len(opts.TempPaths) == 0 {
		return nil, nil
	}

	homeResolved := resolveHomeForValidation(opts)
	var gitDir, gitCommonDir string
	if gitRoot != "" {
		ctrl := gitutil.ResolveGitControlDirsPureFS(gitRoot)
		gitDir = ctrl.GitDir
		gitCommonDir = ctrl.GitCommonDir
	}

	targets := make([]validatedTempTarget, 0, len(opts.TempPaths))
	for _, raw := range opts.TempPaths {
		if strings.TrimSpace(raw) == "" {
			return nil, newHygieneError("temp path must not be empty")
		}
		if strings.ContainsRune(raw, 0) {
			return nil, newHygieneError("temp path must not contain NUL byte")
		}
		expanded, err := config.ExpandUser(raw)
		if err != nil {
			return nil, wrapHygieneError(err, "invalid temp path %q: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error()))
		}
		absPath, err := filepath.Abs(expanded)
		if err != nil {
			return nil, wrapHygieneError(err, "unable to resolve temp path %q: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error()))
		}
		cleaned := filepath.Clean(absPath)

		if fsutil.IsFilesystemRoot(cleaned) {
			return nil, newHygieneError("refusing to remove filesystem root: %s", prescreens.RedactSecretsInText(raw))
		}
		if homeResolved != "" && samePath(cleaned, homeResolved, opts.Platform) {
			return nil, newHygieneError("refusing to remove home directory: %s", prescreens.RedactSecretsInText(raw))
		}
		if samePath(cleaned, resolvedRepo, opts.Platform) || samePath(cleaned, storeRepo, opts.Platform) {
			return nil, newHygieneError("refusing to remove repository root: %s", prescreens.RedactSecretsInText(raw))
		}
		if gitRoot != "" && samePath(cleaned, gitRoot, opts.Platform) {
			return nil, newHygieneError("refusing to remove git repository root: %s", prescreens.RedactSecretsInText(raw))
		}

		// Also compare parent-resolved path so symlinked ancestors (e.g. /var -> /private/var on macOS)
		// match home/repo/.git accurately without following the leaf itself.
		leafResolved := cleaned
		if parentResolved, pErr := fsutil.ResolveExistingPrefix(filepath.Dir(cleaned)); pErr == nil && parentResolved != "" {
			leafResolved = filepath.Join(parentResolved, filepath.Base(cleaned))
		}
		if homeResolved != "" && samePath(leafResolved, homeResolved, opts.Platform) {
			return nil, newHygieneError("refusing to remove home directory: %s", prescreens.RedactSecretsInText(raw))
		}
		if samePath(leafResolved, resolvedRepo, opts.Platform) || samePath(leafResolved, storeRepo, opts.Platform) {
			return nil, newHygieneError("refusing to remove repository root: %s", prescreens.RedactSecretsInText(raw))
		}
		if gitDir != "" && isWithinOrEqual(gitDir, leafResolved, opts.Platform) {
			return nil, newHygieneError("refusing to remove .git metadata path: %s", prescreens.RedactSecretsInText(raw))
		}
		if gitCommonDir != "" && isWithinOrEqual(gitCommonDir, leafResolved, opts.Platform) {
			return nil, newHygieneError("refusing to remove shared .git metadata path: %s", prescreens.RedactSecretsInText(raw))
		}
		if filepath.Base(leafResolved) == ".git" {
			return nil, newHygieneError("refusing to remove .git path: %s", prescreens.RedactSecretsInText(raw))
		}

		info, lErr := os.Lstat(cleaned)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				// Idempotent no-op for missing temp paths.
				continue
			}
			return nil, wrapHygieneError(lErr, "unable to inspect temp path %q: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(lErr.Error()))
		}
		if fsutil.IsInfoSymlinkOrJunction(info) {
			return nil, newHygieneError("refusing to remove symlink or junction temp path: %s", prescreens.RedactSecretsInText(raw))
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, newHygieneError("refusing to remove non-regular temp path: %s", prescreens.RedactSecretsInText(raw))
		}

		// Reject git-tracked files or directories containing tracked files.
		if gitRoot != "" && isWithinOrEqual(gitRoot, leafResolved, opts.Platform) {
			rel, rErr := filepath.Rel(gitRoot, leafResolved)
			if rErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				relSlash := filepath.ToSlash(rel)
				var res gitutil.RunResult
				var gErr error
				if info.IsDir() {
					res, gErr = gitutil.RunGit(ctx, gitRoot, "ls-files", "--", ":(literal)"+relSlash)
					if gErr == nil && res.ExitCode == 0 && strings.TrimSpace(res.Stdout) != "" {
						return nil, newHygieneError("refusing to remove directory containing git-tracked files: %s", prescreens.RedactSecretsInText(raw))
					}
				} else {
					res, gErr = gitutil.RunGit(ctx, gitRoot, "ls-files", "--error-unmatch", "--", ":(literal)"+relSlash)
					if gErr == nil && res.ExitCode == 0 {
						return nil, newHygieneError("refusing to remove git-tracked file: %s", prescreens.RedactSecretsInText(raw))
					}
				}
			}
		}

		targets = append(targets, validatedTempTarget{path: cleaned, isDir: info.IsDir()})
	}
	return targets, nil
}

func removeValidatedTempPaths(targets []validatedTempTarget, dryRun bool, scope *CleanScopeResult) {
	for _, tgt := range targets {
		if tgt.isDir {
			stats, sErr := fsutil.DirSizeNoFollow(tgt.path, maxCleanDirEntries)
			if sErr != nil && !errors.Is(sErr, os.ErrNotExist) {
				scope.Skipped = append(scope.Skipped, tgt.path+": "+prescreens.RedactSecretsInText(sErr.Error()))
				continue
			}
			if dryRun {
				scope.Removed = append(scope.Removed, tgt.path)
				scope.Pruned++
				scope.FreedBytes += stats.Bytes
				continue
			}
			if rErr := fsutil.RemoveDirNoFollow(tgt.path); rErr != nil {
				scope.Skipped = append(scope.Skipped, tgt.path+": "+prescreens.RedactSecretsInText(rErr.Error()))
				continue
			}
			scope.Removed = append(scope.Removed, tgt.path)
			scope.Pruned++
			scope.FreedBytes += stats.Bytes
			continue
		}

		if dryRun {
			info, err := os.Lstat(tgt.path)
			if err != nil {
				continue
			}
			scope.Removed = append(scope.Removed, tgt.path)
			scope.Pruned++
			scope.FreedBytes += info.Size()
			continue
		}
		freed, removed, rErr := fsutil.RemoveFileNoFollow(tgt.path)
		if rErr != nil {
			scope.Skipped = append(scope.Skipped, tgt.path+": "+prescreens.RedactSecretsInText(rErr.Error()))
			continue
		}
		if !removed {
			continue
		}
		scope.Removed = append(scope.Removed, tgt.path)
		scope.Pruned++
		scope.FreedBytes += freed
	}
}

func cleanManagedTemps(
	stateDir, cacheDir string,
	cacheOpts skills.TailorStoreOptions,
	now time.Time,
	dryRun bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	scanDirs := []string{
		stateDir,
		filepath.Join(stateDir, "sweeps"),
		filepath.Join(stateDir, "specs"),
		filepath.Join(stateDir, "workflow"),
		filepath.Join(stateDir, "compaction"),
	}
	if cacheDir != "" {
		scanDirs = append(scanDirs, cacheDir)
	}

	for _, dir := range scanDirs {
		entries, ok := readDirBounded(dir, warnings)
		if !ok {
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, de := range entries {
			name := de.Name()
			isTmpFile := strings.HasPrefix(name, ".maldrek-tmp-")
			isStageDir := strings.HasPrefix(name, ".maldrek-state-stage-")
			if !isTmpFile && !isStageDir {
				continue
			}
			full := filepath.Join(dir, name)
			info, err := os.Lstat(full)
			if err != nil || fsutil.IsInfoSymlinkOrJunction(info) {
				continue
			}
			if now.Sub(info.ModTime()) < stagingOrphanMinAge {
				continue
			}
			if isTmpFile && info.Mode().IsRegular() {
				removeFileTracked(full, dryRun, scope, warnings)
			} else if isStageDir && info.IsDir() {
				stats, _ := fsutil.DirSizeNoFollow(full, maxCleanDirEntries)
				if dryRun {
					scope.Removed = append(scope.Removed, full)
					scope.Pruned++
					scope.FreedBytes += stats.Bytes
					continue
				}
				if rErr := fsutil.RemoveDirNoFollow(full); rErr != nil {
					msg := full + ": " + prescreens.RedactSecretsInText(rErr.Error())
					*warnings = append(*warnings, msg)
					scope.Skipped = append(scope.Skipped, msg)
					continue
				}
				scope.Removed = append(scope.Removed, full)
				scope.Pruned++
				scope.FreedBytes += stats.Bytes
			}
		}
	}

	// Clean Maldrek-managed temp root <cacheBase>/maldrek/tmp/<repo-id>/.
	cacheBase, bErr := skills.ResolveTailorCacheBase(cacheOpts)
	if bErr != nil || cacheBase == "" {
		return
	}
	repoID := filepath.Base(stateDir)
	if repoID == "" || repoID == "." || repoID == ".." || strings.ContainsAny(repoID, `/\`) {
		return
	}
	managedTmp := filepath.Join(cacheBase, "maldrek", "tmp", repoID)
	info, lErr := os.Lstat(managedTmp)
	if lErr != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		return
	}
	stats, sErr := fsutil.DirSizeNoFollow(managedTmp, maxCleanDirEntries)
	if sErr != nil {
		msg := managedTmp + ": " + prescreens.RedactSecretsInText(sErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return
	}
	if dryRun {
		scope.Removed = append(scope.Removed, managedTmp)
		scope.Pruned++
		scope.FreedBytes += stats.Bytes
		return
	}
	if rErr := fsutil.RemoveDirNoFollow(managedTmp); rErr != nil {
		msg := managedTmp + ": " + prescreens.RedactSecretsInText(rErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return
	}
	scope.Removed = append(scope.Removed, managedTmp)
	scope.Pruned++
	scope.FreedBytes += stats.Bytes
}
