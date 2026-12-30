package hygiene

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func normalizeCandidatePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, rErr := fsutil.ResolveExistingPrefix(abs); rErr == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func resolvePreferredTildeHome(opts CleanOptions) string {
	if h := strings.TrimSpace(opts.HomeDir); h != "" {
		return h
	}
	if opts.Env != nil {
		if h := strings.TrimSpace(opts.Env["HOME"]); h != "" {
			return h
		}
		if h := strings.TrimSpace(opts.Env["USERPROFILE"]); h != "" {
			return h
		}
		if drive, path := strings.TrimSpace(opts.Env["HOMEDRIVE"]), strings.TrimSpace(opts.Env["HOMEPATH"]); drive != "" && path != "" {
			return drive + path
		}
	}
	if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	return ""
}

func expandTempPathUser(raw string, opts CleanOptions) (string, error) {
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home := resolvePreferredTildeHome(opts); home != "" {
			if raw == "~" {
				return home, nil
			}
			return filepath.Join(home, raw[2:]), nil
		}
	}
	return config.ExpandUser(raw)
}

func appendUniquePath(dst []string, seen map[string]bool, p string) []string {
	if p == "" {
		return dst
	}
	cleaned := filepath.Clean(p)
	if seen[cleaned] {
		return dst
	}
	seen[cleaned] = true
	return append(dst, cleaned)
}

func resolveProtectedHomes(opts CleanOptions) []string {
	var rawHomes []string
	if h := strings.TrimSpace(opts.HomeDir); h != "" {
		rawHomes = append(rawHomes, h)
	}
	if opts.Env != nil {
		if h := strings.TrimSpace(opts.Env["HOME"]); h != "" {
			rawHomes = append(rawHomes, h)
		}
		if h := strings.TrimSpace(opts.Env["USERPROFILE"]); h != "" {
			rawHomes = append(rawHomes, h)
		}
		if drive, path := strings.TrimSpace(opts.Env["HOMEDRIVE"]), strings.TrimSpace(opts.Env["HOMEPATH"]); drive != "" && path != "" {
			rawHomes = append(rawHomes, drive+path)
		}
	}
	if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
		rawHomes = append(rawHomes, strings.TrimSpace(h))
	}

	seen := make(map[string]bool, len(rawHomes)*2)
	var out []string
	for _, h := range rawHomes {
		if abs, err := filepath.Abs(h); err == nil {
			out = appendUniquePath(out, seen, abs)
		} else {
			out = appendUniquePath(out, seen, h)
		}
		out = appendUniquePath(out, seen, normalizeCandidatePath(h))
	}
	return out
}

func isDotGitBase(p, platform string) bool {
	base := filepath.Base(p)
	if isCaseInsensitivePlatform(platform) {
		return strings.EqualFold(base, ".git")
	}
	return base == ".git"
}

func relativePathWithin(root, target, platform string) (string, bool) {
	if root == "" || target == "" {
		return "", false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", false
	}
	cmpRoot := absRoot
	cmpTarget := absTarget
	if isCaseInsensitivePlatform(platform) {
		cmpRoot = strings.ToLower(absRoot)
		cmpTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(cmpRoot, cmpTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if !isCaseInsensitivePlatform(platform) {
		return filepath.ToSlash(rel), true
	}
	// Preserve original casing from absTarget for the trailing components matched by rel.
	relParts := strings.Split(filepath.ToSlash(rel), "/")
	targetParts := strings.Split(filepath.ToSlash(filepath.Clean(absTarget)), "/")
	if len(relParts) <= len(targetParts) {
		return strings.Join(targetParts[len(targetParts)-len(relParts):], "/"), true
	}
	return filepath.ToSlash(rel), true
}

func collectProtectedConfigPaths(resolvedRepo, storeRepo, gitRoot string, opts CleanOptions) []string {
	seen := make(map[string]bool)
	var out []string
	addPair := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			out = appendUniquePath(out, seen, abs)
		} else {
			out = appendUniquePath(out, seen, p)
		}
		out = appendUniquePath(out, seen, normalizeCandidatePath(p))
	}

	resolveSets := []config.ResolveOptions{
		configResolveOptions(opts),
		{Platform: opts.Platform},
	}
	for _, ro := range resolveSets {
		if p, err := config.UserConfigPath(ro); err == nil {
			addPair(p)
		}
		if p, err := config.LegacyUserConfigPath(ro); err == nil {
			addPair(p)
		}
	}

	repoConfigNames := []string{
		config.ConfigFilename,
		config.LocalConfigFilename,
		config.LegacyConfigFilename,
		config.LegacyLocalConfigFilename,
	}
	for _, root := range []string{resolvedRepo, storeRepo, gitRoot} {
		if strings.TrimSpace(root) == "" {
			continue
		}
		for _, name := range repoConfigNames {
			addPair(filepath.Join(root, name))
		}
	}
	return out
}

func collectProtectedBarPaths(resolvedRepo, storeRepo, gitRoot string, cfg *config.Config) []string {
	if cfg == nil || cfg.Mode != config.ModeProject || len(cfg.Bar.ProtectedFiles) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, raw := range cfg.Bar.ProtectedFiles {
		norm := strings.TrimSpace(raw)
		for strings.HasPrefix(norm, "./") {
			norm = strings.TrimPrefix(norm, "./")
		}
		norm = strings.TrimRight(norm, "/")
		if norm == "" || fsutil.IsAnchoredPath(norm) {
			continue
		}
		hasDotDot := false
		for _, seg := range strings.Split(filepath.ToSlash(norm), "/") {
			if seg == ".." {
				hasDotDot = true
				break
			}
		}
		if hasDotDot {
			continue
		}
		relFS := filepath.FromSlash(norm)
		for _, root := range []string{resolvedRepo, storeRepo, gitRoot} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			joined := filepath.Join(root, relFS)
			if abs, err := filepath.Abs(joined); err == nil {
				out = appendUniquePath(out, seen, abs)
			} else {
				out = appendUniquePath(out, seen, joined)
			}
			out = appendUniquePath(out, seen, normalizeCandidatePath(joined))
		}
	}
	return out
}

func validateExplicitTempPaths(
	ctx context.Context,
	resolvedRepo, storeRepo, gitRoot, stateDir string,
	cfg *config.Config,
	opts CleanOptions,
) ([]validatedTempTarget, error) {
	if len(opts.TempPaths) == 0 {
		return nil, nil
	}

	protectedHomes := resolveProtectedHomes(opts)

	seenRoots := make(map[string]bool)
	var protectedRoots []string
	for _, r := range []string{resolvedRepo, storeRepo, gitRoot} {
		if strings.TrimSpace(r) == "" {
			continue
		}
		protectedRoots = appendUniquePath(protectedRoots, seenRoots, r)
		protectedRoots = appendUniquePath(protectedRoots, seenRoots, normalizeCandidatePath(r))
	}

	seenGit := make(map[string]bool)
	var protectedGitDirs []string
	if gitRoot != "" {
		ctrl := gitutil.ResolveGitControlDirsPureFS(gitRoot)
		protectedGitDirs = appendUniquePath(protectedGitDirs, seenGit, normalizeCandidatePath(ctrl.GitDir))
		protectedGitDirs = appendUniquePath(protectedGitDirs, seenGit, normalizeCandidatePath(ctrl.GitCommonDir))
	}

	seenState := make(map[string]bool)
	var protectedStateDirs []string
	if strings.TrimSpace(stateDir) != "" {
		protectedStateDirs = appendUniquePath(protectedStateDirs, seenState, stateDir)
		protectedStateDirs = appendUniquePath(protectedStateDirs, seenState, normalizeCandidatePath(stateDir))
	}

	protectedConfigs := collectProtectedConfigPaths(resolvedRepo, storeRepo, gitRoot, opts)
	protectedBarPaths := collectProtectedBarPaths(resolvedRepo, storeRepo, gitRoot, cfg)

	checkCandidate := func(cand, raw string) error {
		if fsutil.IsFilesystemRoot(cand) {
			return newHygieneError("refusing to remove filesystem root: %s", prescreens.RedactSecretsInText(raw))
		}
		for _, h := range protectedHomes {
			if isWithinOrEqual(cand, h, opts.Platform) {
				return newHygieneError("refusing to remove home directory or ancestor: %s", prescreens.RedactSecretsInText(raw))
			}
		}
		for _, r := range protectedRoots {
			if isWithinOrEqual(cand, r, opts.Platform) {
				return newHygieneError("refusing to remove repository root or ancestor: %s", prescreens.RedactSecretsInText(raw))
			}
		}
		for _, g := range protectedGitDirs {
			if isWithinOrEqual(g, cand, opts.Platform) || isWithinOrEqual(cand, g, opts.Platform) {
				return newHygieneError("refusing to remove .git metadata path or ancestor: %s", prescreens.RedactSecretsInText(raw))
			}
		}
		if isDotGitBase(cand, opts.Platform) {
			return newHygieneError("refusing to remove .git path: %s", prescreens.RedactSecretsInText(raw))
		}
		for _, s := range protectedStateDirs {
			if isWithinOrEqual(cand, s, opts.Platform) || isWithinOrEqual(s, cand, opts.Platform) {
				return newHygieneError("refusing to remove external state directory or path inside state directory: %s", prescreens.RedactSecretsInText(raw))
			}
		}
		for _, cfgPath := range protectedConfigs {
			if isWithinOrEqual(cand, cfgPath, opts.Platform) {
				return newHygieneError("refusing to remove protected config file or ancestor directory: %s", prescreens.RedactSecretsInText(raw))
			}
		}
		for _, protPath := range protectedBarPaths {
			if isWithinOrEqual(cand, protPath, opts.Platform) || isWithinOrEqual(protPath, cand, opts.Platform) {
				return newHygieneError("refusing to remove protected file or ancestor directory (bar.protected_files): %s", prescreens.RedactSecretsInText(raw))
			}
		}
		return nil
	}

	targets := make([]validatedTempTarget, 0, len(opts.TempPaths))
	for _, raw := range opts.TempPaths {
		if strings.TrimSpace(raw) == "" {
			return nil, newHygieneError("temp path must not be empty")
		}
		if strings.ContainsRune(raw, 0) {
			return nil, newHygieneError("temp path must not contain NUL byte")
		}
		expanded, err := expandTempPathUser(raw, opts)
		if err != nil {
			return nil, wrapHygieneError(err, "invalid temp path %q: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error()))
		}
		absPath, err := filepath.Abs(expanded)
		if err != nil {
			return nil, wrapHygieneError(err, "unable to resolve temp path %q: %s", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(err.Error()))
		}
		cleaned := filepath.Clean(absPath)

		// Also compare parent-resolved path so symlinked ancestors (e.g. /var -> /private/var on macOS)
		// match home/repo/.git/state/config accurately without following the leaf itself.
		leafResolved := cleaned
		if parentResolved, pErr := fsutil.ResolveExistingPrefix(filepath.Dir(cleaned)); pErr == nil && parentResolved != "" {
			leafResolved = filepath.Join(parentResolved, filepath.Base(cleaned))
		}

		if err := checkCandidate(cleaned, raw); err != nil {
			return nil, err
		}
		if leafResolved != cleaned {
			if err := checkCandidate(leafResolved, raw); err != nil {
				return nil, err
			}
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
		if gitRoot != "" {
			if relSlash, inside := relativePathWithin(gitRoot, leafResolved, opts.Platform); inside {
				specPrefix := ":(literal)"
				if isCaseInsensitivePlatform(opts.Platform) {
					specPrefix = ":(literal,icase)"
				}
				if info.IsDir() {
					res, gErr := gitutil.RunGit(ctx, gitRoot, "ls-files", "--", specPrefix+relSlash)
					if gErr != nil || res.ExitCode != 0 {
						return nil, wrapHygieneError(gErr, "unable to verify git tracking status for temp directory %q (exit %d)", prescreens.RedactSecretsInText(raw), res.ExitCode)
					}
					if strings.TrimSpace(res.Stdout) != "" {
						return nil, newHygieneError("refusing to remove directory containing git-tracked files: %s", prescreens.RedactSecretsInText(raw))
					}
				} else {
					res, gErr := gitutil.RunGit(ctx, gitRoot, "ls-files", "--error-unmatch", "--", specPrefix+relSlash)
					if gErr == nil && res.ExitCode == 0 {
						return nil, newHygieneError("refusing to remove git-tracked file: %s", prescreens.RedactSecretsInText(raw))
					}
					if res.ExitCode != 1 {
						return nil, wrapHygieneError(gErr, "unable to verify git tracking status for temp file %q (exit %d)", prescreens.RedactSecretsInText(raw), res.ExitCode)
					}
				}
			}
		}

		targets = append(targets, validatedTempTarget{path: cleaned, isDir: info.IsDir()})
	}
	return targets, nil
}

func removeDirTracked(path string, dryRun bool, scope *CleanScopeResult, warnings *[]string) bool {
	stats, sErr := fsutil.DirSizeNoFollow(path, maxCleanDirEntries)
	if sErr != nil && !errors.Is(sErr, os.ErrNotExist) {
		msg := path + ": " + prescreens.RedactSecretsInText(sErr.Error())
		if warnings != nil {
			*warnings = append(*warnings, msg)
		}
		scope.Skipped = append(scope.Skipped, msg)
		return false
	}
	if dryRun {
		scope.Removed = append(scope.Removed, path)
		scope.Pruned++
		scope.FreedBytes += stats.Bytes
		return true
	}
	if rErr := fsutil.RemoveDirNoFollow(path); rErr != nil {
		msg := path + ": " + prescreens.RedactSecretsInText(rErr.Error())
		if warnings != nil {
			*warnings = append(*warnings, msg)
		}
		scope.Skipped = append(scope.Skipped, msg)
		return false
	}
	scope.Removed = append(scope.Removed, path)
	scope.Pruned++
	scope.FreedBytes += stats.Bytes
	return true
}

func removeValidatedTempPaths(targets []validatedTempTarget, dryRun bool, scope *CleanScopeResult) {
	for _, tgt := range targets {
		if tgt.isDir {
			removeDirTracked(tgt.path, dryRun, scope, nil)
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
				removeDirTracked(full, dryRun, scope, warnings)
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
	removeDirTracked(managedTmp, dryRun, scope, warnings)
}
