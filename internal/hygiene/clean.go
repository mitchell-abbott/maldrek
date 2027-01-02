package hygiene

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func resolveNow(opts CleanOptions) time.Time {
	if opts.Now != nil {
		return opts.Now().UTC()
	}
	return time.Now().UTC()
}

func resolveConfig(ctx context.Context, repoRoot string, opts CleanOptions) (*config.Config, error) {
	if opts.Config != nil {
		return opts.Config, nil
	}
	cfg, err := config.Load(ctx, repoRoot, config.LoadOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	})
	if err != nil {
		return nil, wrapHygieneError(err, "unable to load config for %s: %s", prescreens.RedactSecretsInText(repoRoot), prescreens.RedactSecretsInText(err.Error()))
	}
	return cfg, nil
}

func normalizeRepoRootForMode(repoRoot, mode string, env map[string]string, platform string) (resolvedRepo, storeRepo string, err error) {
	expanded, err := config.ExpandUserWithEnv(strings.TrimSpace(repoRoot), env, platform)
	if err != nil {
		return "", "", wrapHygieneError(err, "unable to expand repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	if expanded == "" {
		return "", "", newHygieneError("repository root must not be empty")
	}
	absRepo, err := filepath.Abs(expanded)
	if err != nil {
		return "", "", wrapHygieneError(err, "unable to resolve repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	resolvedRepo = absRepo
	if realRepo, rerr := filepath.EvalSymlinks(absRepo); rerr == nil && realRepo != "" {
		resolvedRepo = realRepo
	}
	storeRepo = resolvedRepo
	if mode == config.ModeGlobal {
		if gitRoot := gitutil.FindGitRootPureFS(resolvedRepo); gitRoot != "" {
			storeRepo = gitRoot
		}
	}
	return resolvedRepo, storeRepo, nil
}

func resolveStoreOpts(opts CleanOptions, storeRepo string, cfg *config.Config) skills.TailorStoreOptions {
	return skills.TailorStoreOptions{
		RepoRoot:         storeRepo,
		Config:           cfg,
		StorageOverride:  string(skills.TailoredStorageCache),
		HomeDir:          opts.HomeDir,
		CacheDirOverride: opts.CacheDirOverride,
		Env:              opts.Env,
		Platform:         opts.Platform,
		DryRun:           opts.DryRun,
		Now:              opts.Now,
	}
}

func configResolveOptions(opts CleanOptions) config.ResolveOptions {
	return config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
}

// Clean deterministically prunes stale external per-repo state, stale/invalid
// tailored cache entries, and orphaned/managed temp artifacts. Never deletes
// repo files, active freeze lockfiles, or protected branch/worktree state.
func Clean(ctx context.Context, repoRoot string, opts CleanOptions) (*CleanResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg, err := resolveConfig(ctx, repoRoot, opts)
	if err != nil {
		return nil, err
	}

	if cfg.Mode == config.ModeExcluded {
		return &CleanResult{
			OK:       true,
			Mode:     config.ModeExcluded,
			DryRun:   opts.DryRun,
			RepoRoot: repoRoot,
			State:    newCleanScopeResult(false),
			Cache:    newCleanScopeResult(false),
			Temps:    newCleanScopeResult(false),
			Warnings: []string{},
		}, nil
	}

	doState := opts.State
	doCache := opts.Cache
	doAutoTemps := opts.Temps
	hasExplicitTemps := len(opts.TempPaths) > 0
	if !doState && !doCache && !doAutoTemps && !hasExplicitTemps {
		doState = true
		doCache = true
		doAutoTemps = true
	}

	resolvedRepo, storeRepo, err := normalizeRepoRootForMode(repoRoot, cfg.Mode, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	resolveOpts := configResolveOptions(opts)
	stateDir, err := config.ExternalStateDir(storeRepo, resolveOpts)
	if err != nil {
		return nil, wrapHygieneError(err, "unable to resolve external state dir: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	cacheOpts := resolveStoreOpts(opts, storeRepo, cfg)
	cacheDir, _, cacheDirErr := skills.ResolveTailoredStoreDir(cacheOpts)
	if cacheDirErr != nil {
		cacheDir = ""
	}

	res := &CleanResult{
		OK:       true,
		Mode:     cfg.Mode,
		DryRun:   opts.DryRun,
		RepoRoot: storeRepo,
		StateDir: stateDir,
		CacheDir: cacheDir,
		State:    newCleanScopeResult(doState),
		Cache:    newCleanScopeResult(doCache),
		Temps:    newCleanScopeResult(doAutoTemps || hasExplicitTemps),
		Warnings: []string{},
	}
	if cacheDirErr != nil {
		res.Warnings = append(res.Warnings, "unable to resolve tailored cache dir: "+prescreens.RedactSecretsInText(cacheDirErr.Error()))
	}

	now := resolveNow(opts)
	gitRoot := gitutil.FindGitRootPureFS(storeRepo)

	// Fail closed: validate ALL explicit temp paths before mutating any state,
	// cache, or temp file.
	validatedTempTargets, err := validateExplicitTempPaths(ctx, resolvedRepo, storeRepo, gitRoot, stateDir, cfg, opts)
	if err != nil {
		return nil, err
	}

	// Inspect active freeze lockfile before mutating sweeps/ or active state.
	freezeRes, freezeErr := sweepreceipt.ReadFreezeState(ctx, storeRepo, sweepreceipt.FreezeOptions{
		HomeDir:  opts.HomeDir,
		Config:   cfg,
		Env:      opts.Env,
		Platform: opts.Platform,
		Now:      opts.Now,
	})
	if freezeErr != nil {
		res.SkippedActiveFreeze = true
		msg := "unable to read sweep freeze lockfile; skipping state cleanup: " + prescreens.RedactSecretsInText(freezeErr.Error())
		res.Warnings = append(res.Warnings, msg)
		if doState {
			res.State.Skipped = append(res.State.Skipped, msg)
		}
	} else if freezeRes != nil && freezeRes.Active {
		res.SkippedActiveFreeze = true
		if doState {
			res.State.Skipped = append(res.State.Skipped, "active sweep freeze detected; skipping state cleanup")
		}
	}

	if doState && !res.SkippedActiveFreeze {
		if err := cleanStateDir(ctx, storeRepo, gitRoot, stateDir, cfg, opts, now, &res.State, &res.Warnings); err != nil {
			return nil, err
		}
	}

	if doCache {
		if cacheDirErr != nil {
			res.Cache.Skipped = append(res.Cache.Skipped, "tailored cache directory could not be resolved")
		} else {
			cleanCacheScope(ctx, storeRepo, cfg, cacheOpts, &res.Cache, &res.Warnings)
		}
	}

	if hasExplicitTemps {
		removeValidatedTempPaths(validatedTempTargets, opts.DryRun, &res.Temps)
	}
	if doAutoTemps {
		cleanManagedTemps(stateDir, cacheDir, cacheOpts, now, opts.DryRun, &res.Temps, &res.Warnings)
	}

	res.TotalPruned = res.State.Pruned + res.Cache.Pruned + res.Temps.Pruned
	res.TotalFreedBytes = res.State.FreedBytes + res.Cache.FreedBytes + res.Temps.FreedBytes
	return res, nil
}

func cleanCacheScope(
	ctx context.Context,
	storeRepo string,
	cfg *config.Config,
	cacheOpts skills.TailorStoreOptions,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	hasEntries, hErr := skills.TailoredStoreHasEntries(cacheOpts)
	if hErr != nil {
		msg := "unable to inspect tailored cache directory; skipping cache cleanup: " + prescreens.RedactSecretsInText(hErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return
	}
	if !hasEntries {
		return
	}
	pkt, err := skills.InspectRepoContext(ctx, storeRepo, cfg, skills.TailorContextOptions{
		Env:      cacheOpts.Env,
		Platform: cacheOpts.Platform,
	})
	if err != nil {
		msg := "unable to compute live tailor fingerprint; skipping cache cleanup: " + prescreens.RedactSecretsInText(err.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return
	}
	res, err := skills.PruneTailoredCache(cacheOpts, pkt.Fingerprint)
	if err != nil {
		msg := "tailored cache prune failed: " + prescreens.RedactSecretsInText(err.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return
	}
	if res == nil {
		return
	}
	if len(res.RemovedPaths) > 0 {
		scope.Removed = append(scope.Removed, res.RemovedPaths...)
	} else {
		scope.Removed = append(scope.Removed, res.RemovedDomains...)
	}
	scope.Pruned += len(res.RemovedDomains)
	scope.FreedBytes += res.FreedBytes
	scope.Skipped = append(scope.Skipped, res.Skipped...)
}

// InspectStateDiskUsage measures external per-repo state subdirectories and the
// tailored cache directory without mutating anything, and computes the exact
// prunable count and byte total via a dry-run Clean(State: true, Cache: true).
func InspectStateDiskUsage(ctx context.Context, repoRoot string, opts CleanOptions) (*StateDiskUsageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg, err := resolveConfig(ctx, repoRoot, opts)
	if err != nil {
		return nil, err
	}
	if cfg.Mode == config.ModeExcluded {
		return &StateDiskUsageReport{
			Mode:     config.ModeExcluded,
			Warnings: []string{},
		}, nil
	}

	_, storeRepo, err := normalizeRepoRootForMode(repoRoot, cfg.Mode, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	resolveOpts := configResolveOptions(opts)
	stateDir, err := config.ExternalStateDir(storeRepo, resolveOpts)
	if err != nil {
		return nil, wrapHygieneError(err, "unable to resolve external state dir: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	cacheOpts := resolveStoreOpts(opts, storeRepo, cfg)
	cacheDir, _, cacheDirErr := skills.ResolveTailoredStoreDir(cacheOpts)
	if cacheDirErr != nil {
		cacheDir = ""
	}

	report := &StateDiskUsageReport{
		Mode:     cfg.Mode,
		StateDir: stateDir,
		CacheDir: cacheDir,
		Warnings: []string{},
	}
	if cacheDirErr != nil {
		report.Warnings = append(report.Warnings, "unable to resolve tailored cache dir: "+prescreens.RedactSecretsInText(cacheDirErr.Error()))
	}

	measureDir := func(path string) int64 {
		if path == "" {
			return 0
		}
		stats, dErr := fsutil.DirSizeNoFollow(path, maxCleanDirEntries)
		if dErr != nil {
			if !os.IsNotExist(dErr) {
				report.Warnings = append(report.Warnings, "unable to measure "+path+": "+prescreens.RedactSecretsInText(dErr.Error()))
			}
			return 0
		}
		if stats.Truncated {
			report.Truncated = true
		}
		return stats.Bytes
	}

	report.SweepsBytes = measureDir(filepath.Join(stateDir, "sweeps"))
	report.SpecsBytes = measureDir(filepath.Join(stateDir, "specs"))
	report.WorkflowBytes = measureDir(filepath.Join(stateDir, "workflow"))
	report.CompactionBytes = measureDir(filepath.Join(stateDir, "compaction"))
	report.ProtectedBytes = measureDir(filepath.Join(stateDir, "protected"))
	report.AuditsBytes = measureDir(filepath.Join(stateDir, "audits"))
	report.CacheBytes = measureDir(cacheDir)
	report.TotalBytes = report.SweepsBytes + report.SpecsBytes + report.WorkflowBytes + report.CompactionBytes + report.ProtectedBytes + report.AuditsBytes + report.CacheBytes

	hasStateEntries := dirHasAnyEntry(filepath.Join(stateDir, "sweeps")) ||
		dirHasAnyEntry(filepath.Join(stateDir, "specs")) ||
		dirHasAnyEntry(filepath.Join(stateDir, "workflow")) ||
		dirHasAnyEntry(filepath.Join(stateDir, "compaction")) ||
		dirHasAnyEntry(filepath.Join(stateDir, "protected")) ||
		dirHasAnyEntry(filepath.Join(stateDir, "audits"))
	hasCacheEntries := cacheDir != "" && dirHasAnyEntry(cacheDir)
	if !hasStateEntries && !hasCacheEntries {
		return report, nil
	}

	dryOpts := opts
	dryOpts.Config = cfg
	dryOpts.State = hasStateEntries
	dryOpts.Cache = hasCacheEntries
	dryOpts.Temps = false
	dryOpts.TempPaths = nil
	dryOpts.DryRun = true
	dryRes, cleanErr := Clean(ctx, repoRoot, dryOpts)
	if cleanErr != nil {
		report.Warnings = append(report.Warnings, "unable to compute prunable totals: "+prescreens.RedactSecretsInText(cleanErr.Error()))
	} else if dryRes != nil {
		report.PrunableCount = dryRes.TotalPruned
		report.PrunableBytes = dryRes.TotalFreedBytes
		report.Warnings = append(report.Warnings, dryRes.Warnings...)
	}

	return report, nil
}
