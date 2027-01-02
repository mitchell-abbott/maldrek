package sweepprep

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/checkbar"
	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/doctor"
	"github.com/mitchell-abbott/maldrek/v3/internal/findings"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/testparsers"
)

const (
	preCommitMaxUntrackedFiles      = 100
	preCommitMaxUntrackedFileBytes  = 256 * 1024
	preCommitMaxUntrackedTotalBytes = 1024 * 1024
)

func normalizeSpecProposedPath(raw string, caseInsensitive bool) string {
	p := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(raw))), "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	if caseInsensitive {
		p = strings.ToLower(p)
	}
	return p
}

func pathCoveredBySpecProposedPaths(relPath string, proposed []string, caseInsensitive bool) bool {
	p := normalizeSpecProposedPath(relPath, caseInsensitive)
	if p == "" {
		return true
	}
	for _, pp := range proposed {
		if p == pp || strings.HasPrefix(p, pp+"/") {
			return true
		}
	}
	return false
}

// collectSpecBoundaryDrift implements the S5 pre-commit boundary-drift check.
// It is active only when workflow.triage_architect_trigger == "auto",
// specialists.architect_handoff != "off", and a branch-store Architect Spec with
// explicit ProposedPaths is present.
func collectSpecBoundaryDrift(
	files []ChangedFile,
	_ string,
	archSpec *ArchitectSpecSummary,
	audit preCommitAuditResult,
	cfg *config.Config,
	caseInsensitive bool,
) []string {
	if cfg == nil {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(cfg.Workflow.TriageArchitectTrigger), "auto") {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Specialists.ArchitectHandoff), "off") {
		return nil
	}
	if archSpec == nil || !archSpec.Present || archSpec.Source != "branch-store" || len(archSpec.ProposedPaths) == 0 {
		return nil
	}

	proposed := make([]string, 0, len(archSpec.ProposedPaths))
	for _, raw := range archSpec.ProposedPaths {
		if norm := normalizeSpecProposedPath(raw, caseInsensitive); norm != "" {
			proposed = append(proposed, norm)
		}
	}
	if len(proposed) == 0 {
		return nil
	}

	contractMatcher := newSpecContractMatcher(cfg, caseInsensitive)
	triggerPaths := make(map[string]string)
	for _, tr := range audit.securityTriggers {
		if norm := normalizeSpecProposedPath(tr.Path, caseInsensitive); norm != "" {
			triggerPaths[norm] = "security trigger"
		}
	}
	for _, tr := range audit.releaseTriggers {
		if norm := normalizeSpecProposedPath(tr.Path, caseInsensitive); norm != "" {
			if _, ok := triggerPaths[norm]; !ok {
				triggerPaths[norm] = "release trigger"
			}
		}
	}

	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, cf := range files {
		norm := normalizeSpecProposedPath(cf.Path, caseInsensitive)
		if norm == "" || testparsers.MatchesTestPath(cf.Path) || seen[norm] {
			continue
		}
		if pathCoveredBySpecProposedPaths(norm, proposed, caseInsensitive) {
			continue
		}
		var reasons []string
		status := strings.ToUpper(strings.TrimSpace(cf.Status))
		switch {
		case status == "A" || status == "??" || status == "?" || status == "ADDED":
			reasons = append(reasons, "new file")
		case strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C"):
			reasons = append(reasons, "renamed/copied file")
		}
		if contractMatcher.matches(cf.Path) || skills.IsCanonicalStackManifestPath(cf.Path, caseInsensitive) {
			reasons = append(reasons, "config/contract/protected boundary")
		}
		if trigLabel, ok := triggerPaths[norm]; ok {
			reasons = append(reasons, trigLabel)
		}
		if len(reasons) == 0 {
			continue
		}
		seen[norm] = true
		safePath := prescreens.RedactSecretsInText(cf.Path)
		out = append(out, fmt.Sprintf("%s (%s outside spec proposed_paths)", safePath, strings.Join(reasons, ", ")))
	}
	sort.Strings(out)
	return out
}

func buildSpecBoundaryDriftCheck(drift []string) checks.CheckResult {
	shown := drift
	extra := ""
	if len(shown) > 5 {
		extra = fmt.Sprintf(" (+%d more)", len(shown)-5)
		shown = shown[:5]
	}
	return checks.CheckResult{
		Name:   "spec_boundary_drift",
		Status: checks.StatusWarn,
		Detail: fmt.Sprintf(
			"%d boundary path(s) outside Architect Spec proposed_paths: %s%s — escalate S5 -> S7B for architect spec revision before S6",
			len(drift),
			strings.Join(shown, "; "),
			extra,
		),
	}
}

var binarySiblingExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
	".pdf": true, ".zip": true, ".tar": true, ".gz": true, ".bz2": true, ".xz": true, ".7z": true,
	".wasm": true, ".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".o": true, ".a": true, ".class": true, ".jar": true, ".pyc": true, ".pyo": true,
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true,
	".mp3": true, ".mp4": true, ".mov": true, ".avi": true, ".sqlite": true, ".db": true,
}

func isBinarySiblingExt(relPath string) bool {
	return binarySiblingExts[strings.ToLower(path.Ext(relPath))]
}

type specContractMatcher struct {
	caseInsensitive bool
	intentRel       string
	ruleCandidates  []string
	protectedGlobs  []string
}

func newSpecContractMatcher(cfg *config.Config, caseInsensitive bool) specContractMatcher {
	ci := caseInsensitive || runtime.GOOS == "windows"
	rawRules := harnesses.AllRepoRuleCandidates()
	rules := make([]string, 0, len(rawRules))
	for _, cand := range rawRules {
		normCand := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(cand))), "./")
		if normCand != "" && normCand != "." {
			if ci {
				normCand = strings.ToLower(normCand)
			}
			rules = append(rules, normCand)
		}
	}
	m := specContractMatcher{
		caseInsensitive: ci,
		ruleCandidates:  rules,
	}
	if cfg != nil {
		if cfg.Mode != config.ModeGlobal {
			if intent := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(cfg.Docs.Intent))), "./"); intent != "" && intent != "." {
				if ci {
					intent = strings.ToLower(intent)
				}
				m.intentRel = intent
			}
		}
		rawProt := prescreens.NormalizeExemptPatterns(cfg.Bar.ProtectedFiles)
		prots := make([]string, 0, len(rawProt))
		for _, prot := range rawProt {
			if ci {
				prot = strings.ToLower(prot)
			}
			prots = append(prots, prot)
		}
		m.protectedGlobs = prots
	}
	return m
}

func (m specContractMatcher) matches(relPath string) bool {
	p := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(relPath))), "./")
	if p == "" || p == "." {
		return false
	}
	if m.caseInsensitive {
		p = strings.ToLower(p)
	}
	if p == config.ConfigFilename || p == config.LegacyConfigFilename {
		return true
	}
	// Any SKILL.md file (covering cfg.Specialists.RepoDir, skills/*/SKILL.md, .maldrek/specialists/*/SKILL.md, .stewardkit/specialists/*/SKILL.md).
	if strings.EqualFold(path.Base(p), "SKILL.md") {
		return true
	}
	for _, normCand := range m.ruleCandidates {
		if p == normCand {
			return true
		}
	}
	if m.intentRel != "" && (p == m.intentRel || strings.HasPrefix(p, m.intentRel+"/")) {
		return true
	}
	for _, prot := range m.protectedGlobs {
		if p == prot || strings.HasPrefix(p, prot+"/") {
			return true
		}
	}
	return false
}

func collectSpecContractDriftPaths(files []ChangedFile, cfg *config.Config, caseInsensitive bool) []string {
	matcher := newSpecContractMatcher(cfg, caseInsensitive)
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, cf := range files {
		if matcher.matches(cf.Path) && !seen[cf.Path] {
			seen[cf.Path] = true
			out = append(out, cf.Path)
		}
		if cf.OldPath != nil && matcher.matches(*cf.OldPath) && !seen[*cf.OldPath] {
			seen[*cf.OldPath] = true
			out = append(out, *cf.OldPath)
		}
	}
	sort.Strings(out)
	return out
}

type trackedFilesStageZCache struct {
	loaded  bool
	entries []lsFileEntry
}

func (c *trackedFilesStageZCache) get(ctx context.Context, gitToplevel, scope, repoSubpath string, caseInsensitive bool) ([]lsFileEntry, error) {
	if c != nil && c.loaded {
		return c.entries, nil
	}
	entries, err := listTrackedFilesStageZ(ctx, gitToplevel, scope, repoSubpath, caseInsensitive)
	if err != nil {
		return nil, err
	}
	if c != nil {
		c.entries = entries
		c.loaded = true
	}
	return entries, nil
}

func listTrackedFilesStageZ(ctx context.Context, gitToplevel, scope, repoSubpath string, caseInsensitive bool) ([]lsFileEntry, error) {
	lsRes, lsErr := gitutil.RunGit(
		ctx,
		gitToplevel,
		"-c", "core.quotepath=false",
		"ls-files",
		"--stage",
		"-z",
		"--",
		scope,
	)
	if lsErr != nil {
		return nil, &SweepPrepError{
			Msg: fmt.Sprintf("unable to enumerate sibling files: %s", gitutil.FormatGitErrDetail(lsErr, lsRes.Stderr)),
			Err: lsErr,
		}
	}
	if lsRes.Stdout == "" {
		return nil, nil
	}
	return parseLsFilesStageZ(lsRes.Stdout, repoSubpath, caseInsensitive), nil
}

func collectPreCommitSiblingSurface(
	ctx context.Context,
	repoRoot, gitToplevel, scope, repoSubpath string,
	reviewableFiles []ChangedFile,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
	cache *trackedFilesStageZCache,
) ([]SiblingSurfaceDir, error) {
	if len(reviewableFiles) == 0 {
		return []SiblingSurfaceDir{}, nil
	}

	touchedByDir := make(map[string][]string)
	touchedSet := make(map[string]bool, len(reviewableFiles))
	for _, cf := range reviewableFiles {
		p := strings.TrimPrefix(path.Clean(cf.Path), "./")
		if p == "" || p == "." {
			continue
		}
		dir := path.Dir(p)
		if dir == "" {
			dir = "."
		}
		if !touchedSet[p] {
			touchedSet[p] = true
			touchedByDir[dir] = append(touchedByDir[dir], p)
		}
	}
	if len(touchedByDir) == 0 {
		return []SiblingSurfaceDir{}, nil
	}

	dirs := make([]string, 0, len(touchedByDir))
	for dir := range touchedByDir {
		sort.Strings(touchedByDir[dir])
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	siblingsByDir := make(map[string][]string, len(dirs))
	tracked, lsErr := cache.get(ctx, gitToplevel, scope, repoSubpath, caseInsensitive)
	if lsErr != nil {
		return nil, lsErr
	}
	if len(tracked) > 0 {
		if _, statErr := os.Stat(repoRoot); statErr != nil {
			return nil, &SweepPrepError{
				Msg: fmt.Sprintf("unable to access repository root %s for sibling enumeration: %v", prescreens.RedactSecretsInText(repoRoot), statErr),
				Err: statErr,
			}
		}
		for _, item := range tracked {
			if item.gitMode == "160000" || item.gitMode == "120000" {
				continue
			}
			relPath := strings.TrimPrefix(path.Clean(item.relPath), "./")
			if relPath == "" || relPath == "." || touchedSet[relPath] {
				continue
			}
			if relPath == ".git" || strings.HasPrefix(relPath, ".git/") || strings.Contains(relPath, "/.git/") {
				continue
			}
			dir := path.Dir(relPath)
			if dir == "" {
				dir = "."
			}
			if _, ok := touchedByDir[dir]; !ok {
				continue
			}
			if prescreens.IsPathExempt(relPath, exemptPatterns) {
				continue
			}
			gitPath := relPath
			if repoSubpath != "" {
				gitPath = path.Join(repoSubpath, relPath)
			}
			if isPathBlocked(relPath, gitPath, blockedMatcher) {
				continue
			}
			if isBinarySiblingExt(relPath) {
				continue
			}
			info, lerr := os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(relPath)))
			if lerr != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
				continue
			}
			siblingsByDir[dir] = append(siblingsByDir[dir], relPath)
		}
	}

	out := make([]SiblingSurfaceDir, 0, len(dirs))
	for _, dir := range dirs {
		sibs := siblingsByDir[dir]
		sort.Strings(sibs)
		if sibs == nil {
			sibs = []string{}
		}
		out = append(out, SiblingSurfaceDir{
			Directory:    dir,
			TouchedFiles: touchedByDir[dir],
			SiblingFiles: sibs,
			Truncated:    false,
		})
	}
	return out, nil
}

func collectBranchSiblingSurface(
	ctx context.Context,
	repoRoot, gitToplevel, scope, repoSubpath string,
	mergeBase *string,
	uncommittedSurface []SiblingSurfaceDir,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
	cache *trackedFilesStageZCache,
) ([]SiblingSurfaceDir, error) {
	if mergeBase == nil || strings.TrimSpace(*mergeBase) == "" {
		return nil, nil
	}
	mb := strings.TrimSpace(*mergeBase)
	res, err := gitutil.RunGit(
		ctx,
		gitToplevel,
		"-c", "core.quotepath=false",
		"diff", "--no-ext-diff", "--no-textconv", "--no-color",
		"--name-only", "-z",
		mb+"..HEAD",
		"--",
		scope,
	)
	if err != nil {
		if ctx.Err() != nil || res.ExitCode < 0 || errors.Is(err, exec.ErrNotFound) || errors.Is(err, gitutil.ErrOutputTooLarge) {
			return nil, &SweepPrepError{
				Msg: fmt.Sprintf("unable to enumerate branch-touched cross-package siblings (%s..HEAD): %s", prescreens.RedactSecretsInText(mb), gitutil.FormatGitErrDetail(err, res.Stderr)),
				Err: err,
			}
		}
		return nil, nil
	}
	uncommittedDirs := make(map[string]bool, len(uncommittedSurface))
	for _, entry := range uncommittedSurface {
		key := entry.Directory
		if caseInsensitive {
			key = strings.ToLower(key)
		}
		uncommittedDirs[key] = true
	}

	var branchFiles []ChangedFile
	seen := make(map[string]bool)
	for _, rawPath := range strings.Split(res.Stdout, "\x00") {
		if rawPath == "" {
			continue
		}
		rel, inside := prescreens.ToRepoRel(rawPath, repoSubpath, caseInsensitive)
		if !inside || rel == "" || rel == "." {
			continue
		}
		rel = strings.TrimPrefix(path.Clean(rel), "./")
		if rel == "" || rel == "." {
			continue
		}
		if prescreens.IsPathExempt(rel, exemptPatterns) {
			continue
		}
		if isPathBlocked(rel, rawPath, blockedMatcher) {
			continue
		}
		dir := path.Dir(rel)
		if dir == "" {
			dir = "."
		}
		dirKey := dir
		if caseInsensitive {
			dirKey = strings.ToLower(dirKey)
		}
		if uncommittedDirs[dirKey] {
			continue
		}
		seenKey := rel
		if caseInsensitive {
			seenKey = strings.ToLower(seenKey)
		}
		if seen[seenKey] {
			continue
		}
		seen[seenKey] = true
		branchFiles = append(branchFiles, ChangedFile{Status: "M", Path: rel})
	}
	if len(branchFiles) == 0 {
		return nil, nil
	}
	return collectPreCommitSiblingSurface(
		ctx,
		repoRoot,
		gitToplevel,
		scope,
		repoSubpath,
		branchFiles,
		exemptPatterns,
		blockedMatcher,
		caseInsensitive,
		cache,
	)
}

func isPathBlocked(rel, gitPath string, matcher *gitutil.BlockedGlobMatcher) bool {
	if matcher == nil {
		return false
	}
	if rel != "" && matcher.Match(rel) {
		return true
	}
	return gitPath != "" && gitPath != rel && matcher.Match(gitPath)
}

func parsePreCommitTrackedNameStatusZ(
	raw string,
	repoSubpath string,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
) (reviewable, exempt []ChangedFile, blockedRel []string, excludedGitPaths []string, trackedReviewableGitPaths map[string]bool, blockedExcludedGitPaths map[string]bool) {
	tokens := strings.Split(raw, "\x00")
	reviewable = make([]ChangedFile, 0)
	exempt = make([]ChangedFile, 0)
	blockedRel = make([]string, 0)
	trackedReviewableGitPaths = make(map[string]bool)
	blockedExcludedGitPaths = make(map[string]bool)
	var exemptGitCandidates []string
	var blockedGitPaths []string
	seenBlockedRel := make(map[string]bool)

	checkBlocked := func(rel string, inside bool, gitPath string) bool {
		relArg := ""
		if inside {
			relArg = rel
		}
		return isPathBlocked(relArg, gitPath, blockedMatcher)
	}

	recordBlocked := func(rel string, inside bool, gitPath string) {
		display := rel
		if !inside || display == "" {
			display = gitPath
		}
		if display != "" && !seenBlockedRel[display] {
			seenBlockedRel[display] = true
			blockedRel = append(blockedRel, display)
		}
		if gitPath != "" {
			blockedGitPaths = append(blockedGitPaths, gitPath)
			blockedExcludedGitPaths[gitPath] = true
		}
	}

	idx := 0
	total := len(tokens)
	for idx < total {
		status := tokens[idx]
		idx++
		if status == "" {
			continue
		}
		if status[0] == 'R' || status[0] == 'C' {
			if idx+1 >= total {
				break
			}
			oldGit := tokens[idx]
			newGit := tokens[idx+1]
			idx += 2
			oldRel, oldInside := prescreens.ToRepoRel(oldGit, repoSubpath, caseInsensitive)
			newRel, newInside := prescreens.ToRepoRel(newGit, repoSubpath, caseInsensitive)

			oldBlocked := checkBlocked(oldRel, oldInside, oldGit)
			newBlocked := checkBlocked(newRel, newInside, newGit)
			if oldBlocked || newBlocked {
				if oldBlocked {
					recordBlocked(oldRel, oldInside, oldGit)
				}
				if newBlocked {
					recordBlocked(newRel, newInside, newGit)
				}
				if oldGit != "" {
					blockedGitPaths = append(blockedGitPaths, oldGit)
					blockedExcludedGitPaths[oldGit] = true
				}
				if newGit != "" {
					blockedGitPaths = append(blockedGitPaths, newGit)
					blockedExcludedGitPaths[newGit] = true
				}
				continue
			}

			isExempt := oldInside && newInside &&
				prescreens.IsPathExempt(oldRel, exemptPatterns) &&
				prescreens.IsPathExempt(newRel, exemptPatterns)
			oldCopy := oldRel
			cf := ChangedFile{Status: status, Path: newRel, OldPath: &oldCopy, Exempt: isExempt}
			if isExempt {
				exempt = append(exempt, cf)
				exemptGitCandidates = append(exemptGitCandidates, oldGit, newGit)
			} else {
				reviewable = append(reviewable, cf)
				trackedReviewableGitPaths[oldGit] = true
				trackedReviewableGitPaths[newGit] = true
			}
		} else {
			if idx >= total {
				break
			}
			gitPath := tokens[idx]
			idx++
			rel, inside := prescreens.ToRepoRel(gitPath, repoSubpath, caseInsensitive)
			if checkBlocked(rel, inside, gitPath) {
				recordBlocked(rel, inside, gitPath)
				continue
			}
			isExempt := inside && prescreens.IsPathExempt(rel, exemptPatterns)
			cf := ChangedFile{Status: status, Path: rel, OldPath: nil, Exempt: isExempt}
			if isExempt {
				exempt = append(exempt, cf)
				exemptGitCandidates = append(exemptGitCandidates, gitPath)
			} else {
				reviewable = append(reviewable, cf)
				trackedReviewableGitPaths[gitPath] = true
			}
		}
	}

	seenExcl := make(map[string]bool)
	for _, p := range blockedGitPaths {
		if p != "" && !seenExcl[p] {
			seenExcl[p] = true
			excludedGitPaths = append(excludedGitPaths, p)
		}
	}
	for _, p := range exemptGitCandidates {
		if p != "" && !trackedReviewableGitPaths[p] && !seenExcl[p] {
			seenExcl[p] = true
			excludedGitPaths = append(excludedGitPaths, p)
		}
	}
	return reviewable, exempt, blockedRel, excludedGitPaths, trackedReviewableGitPaths, blockedExcludedGitPaths
}

// synthesizePreCommitUntrackedDiff safely reads untracked non-exempt, non-blocked
// regular text files inside a single os.Root handle (refusing symlinks, junctions,
// FIFOs, binary files containing NUL bytes, and oversized files) and emits bounded
// unified diffs and stat lines.
func synthesizePreCommitUntrackedDiff(root string, untracked []gitutil.PorcelainPath) ([]string, string) {
	if len(untracked) == 0 {
		return nil, ""
	}
	rootHandle, rootErr := os.OpenRoot(root)
	if rootErr != nil {
		return nil, ""
	}
	defer rootHandle.Close()

	relPaths := make([]string, len(untracked))
	gitPaths := make([]string, len(untracked))
	for i, item := range untracked {
		relPaths[i] = item.Rel
		gitPaths[i] = item.GitPath
	}
	res := gitutil.SynthesizeUntrackedDiff(rootHandle, relPaths, gitutil.UntrackedDiffOptions{
		MaxFiles:        preCommitMaxUntrackedFiles,
		MaxFileBytes:    preCommitMaxUntrackedFileBytes,
		MaxTotalBytes:   preCommitMaxUntrackedTotalBytes,
		GitPaths:        gitPaths,
		RequireUTF8:     false,
		EmitDiagnostics: true,
	})
	return res.StatLines, res.Diff
}

func runPreCommitChecks(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch string,
	effectiveBase string,
	baseResolved bool,
	dirty bool,
	dirtyFiles []string,
	allowProtected bool,
	homeDir string,
	env map[string]string,
	platform string,
	diskUsageFn doctor.DiskUsageFunc,
	resolvedGitIn *checkbar.ResolvedGitInput,
	doctorPre *doctor.GitHygienePreResolved,
) ([]checks.CheckResult, error) {
	results := make([]checks.CheckResult, 0, 12)
	results = append(results, doctor.CheckDiskSpaceWithEnv(repoRoot, cfg, nil, diskUsageFn, env, platform))

	syncDocChecks, err := checkbar.RunRepoSyncAndDocChecks(ctx, repoRoot, cfg, config.LoadOptions{HomeDir: homeDir, Env: env, Platform: platform})
	if err != nil {
		return nil, err
	}
	results = append(results, syncDocChecks...)

	results = append(results, doctor.CheckGitHygieneWithOptions(ctx, repoRoot, cfg, doctorPre))

	var protBaseRef *string
	if baseResolved {
		b := effectiveBase
		protBaseRef = &b
	}
	barChecks, err := runFoldedBarGateChecksWithResolvedGit(ctx, repoRoot, cfg, allowProtected, protBaseRef, resolvedGitIn, homeDir, branch, env, platform)
	if err != nil {
		return nil, err
	}
	results = append(results, barChecks...)

	if dirty {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusPass,
			Detail: fmt.Sprintf("pre-commit mode: %d uncommitted file(s)", len(dirtyFiles)),
		})
	} else {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusPass,
			Detail: "working tree is clean (no uncommitted changes)",
		})
	}

	normalizedBase, normErr := gitutil.NormalizeBaseBranchName(ctx, repoRoot, effectiveBase)
	if normErr != nil || normalizedBase == "" {
		normalizedBase = effectiveBase
	}
	if branch != "HEAD" && (branch == normalizedBase || branch == cfg.Git.DefaultBranch) {
		results = append(results, checks.CheckResult{
			Name:   "branch_target",
			Status: checks.StatusWarn,
			Detail: fmt.Sprintf("currently on base/default branch '%s' \u2014 work on a feature branch", branch),
		})
	} else {
		branchLabel := fmt.Sprintf("feature branch '%s'", branch)
		if branch == "HEAD" {
			branchLabel = "detached HEAD"
		}
		results = append(results, checks.CheckResult{
			Name:   "branch_target",
			Status: checks.StatusPass,
			Detail: fmt.Sprintf("%s against '%s'", branchLabel, effectiveBase),
		})
	}

	return results, nil
}

func buildPreCommitNonConvergenceCheck(warnings []findings.NonConvergenceWarning, ack bool, mode string) *checks.CheckResult {
	if len(warnings) == 0 {
		return nil
	}
	parts := make([]string, 0, len(warnings))
	for _, w := range warnings {
		safeFile := prescreens.RedactSecretsInText(w.File)
		if len(w.Rounds) > 0 {
			parts = append(parts, fmt.Sprintf("%s (R%d-R%d)", safeFile, w.Rounds[0], w.Rounds[len(w.Rounds)-1]))
		} else {
			parts = append(parts, safeFile)
		}
	}
	nc := resolveSweepNonConvergenceCheckWithMode(checks.CheckResult{
		Name:   "non_convergence",
		Status: checks.StatusWarn,
		Detail: fmt.Sprintf("2+ consecutive rounds on same file: %s — pause for owner design check-in", strings.Join(parts, ", ")),
	}, ack, mode)
	return &nc
}

func loadPriorFindingsForPreCommit(
	ctx context.Context,
	root string,
	cfg *config.Config,
	resolvedHome string,
	env map[string]string,
	platform string,
	branch string,
	ackNonConvergence bool,
) (*PreCommitPriorFindings, string, checks.CheckResult, *checks.CheckResult) {
	if cfg.EffectiveFindingsHygieneMode() == "off" && cfg.EffectiveNonConvergenceMode() == "off" {
		pf := &PreCommitPriorFindings{
			Exists:                    false,
			StorageMode:               "disabled",
			FollowupCheckinRequired:   false,
			MissingDropReasons:        []string{},
			MissingRealCaseProvenance: []string{},
			Items:                     []findings.FindingItem{},
		}
		chk := checks.CheckResult{
			Name:   "prior_findings",
			Status: checks.StatusPass,
			Detail: "skipped by workflow.findings_hygiene_mode = off",
		}
		return pf, "", chk, nil
	}

	listOpts := findings.ListOptions{
		StatusFilter: "all",
		HomeDir:      resolvedHome,
		Env:          env,
		Platform:     platform,
	}
	if branch != "" && branch != "HEAD" {
		b := branch
		listOpts.Branch = &b
	}
	listRes, err := findings.ListFindings(ctx, root, listOpts)
	if err != nil {
		safeErr := prescreens.SanitizeSubprocessErrorText(err.Error())
		prior := &PreCommitPriorFindings{
			Exists:                    false,
			StorageMode:               "error",
			FollowupCheckinRequired:   false,
			MissingDropReasons:        []string{},
			MissingRealCaseProvenance: []string{},
			Items:                     []findings.FindingItem{},
		}
		check := checks.CheckResult{
			Name:   "prior_findings",
			Status: checks.StatusFail,
			Detail: safeErr,
		}
		return prior, safeErr, check, nil
	}

	items := make([]findings.FindingItem, len(listRes.Items))
	for i, item := range listRes.Items {
		items[i] = redactFindingItem(item)
	}
	pf := &PreCommitPriorFindings{
		Exists:                    listRes.Exists,
		StorageMode:               listRes.StorageMode,
		File:                      listRes.File,
		OpenCount:                 listRes.OpenCount,
		ClosedCount:               listRes.ClosedCount,
		OpenFollowupCount:         listRes.OpenFollowupCount,
		DroppedCount:              listRes.DroppedCount,
		FollowupCheckinRequired:   listRes.FollowupCheckinRequired,
		MissingDropReasons:        prescreens.RedactStringSlice(listRes.MissingDropReasons),
		MissingRealCaseProvenance: prescreens.RedactStringSlice(listRes.MissingRealCaseProvenance),
		Items:                     items,
	}

	var nonConvCheck *checks.CheckResult
	nonConvMode := cfg.EffectiveNonConvergenceMode()
	if nonConvMode != "off" && listRes.NonConvergenceWarning && len(listRes.NonConvergenceWarnings) > 0 {
		nonConvCheck = buildPreCommitNonConvergenceCheck(listRes.NonConvergenceWarnings, ackNonConvergence, nonConvMode)
	}

	if cfg.EffectiveFindingsHygieneMode() == "off" {
		return pf, "", checks.CheckResult{
			Name:   "prior_findings",
			Status: checks.StatusPass,
			Detail: "skipped by workflow.findings_hygiene_mode = off",
		}, nonConvCheck
	}

	if pf.FollowupCheckinRequired || len(pf.MissingDropReasons) > 0 || len(pf.MissingRealCaseProvenance) > 0 {
		var alerts []string
		if pf.FollowupCheckinRequired {
			alerts = append(alerts, fmt.Sprintf("%d open follow-up(s) exceed check-in limit", pf.OpenFollowupCount))
		}
		if len(pf.MissingDropReasons) > 0 {
			alerts = append(alerts, fmt.Sprintf("missing drop reason(s): %s", strings.Join(pf.MissingDropReasons, ", ")))
		}
		if len(pf.MissingRealCaseProvenance) > 0 {
			alerts = append(alerts, fmt.Sprintf("missing real_cases_only provenance: %s", strings.Join(pf.MissingRealCaseProvenance, ", ")))
		}
		return pf, "", checks.CheckResult{
			Name:   "prior_findings",
			Status: checks.StatusWarn,
			Detail: strings.Join(alerts, "; "),
		}, nonConvCheck
	}

	if !pf.Exists {
		return pf, "", checks.CheckResult{
			Name:   "prior_findings",
			Status: checks.StatusPass,
			Detail: fmt.Sprintf("no prior findings ledger (%s)", pf.StorageMode),
		}, nonConvCheck
	}

	return pf, "", checks.CheckResult{
		Name:   "prior_findings",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf(
			"%d prior finding(s) loaded (%d open, %d follow-up, %d closed, %d dropped)",
			len(pf.Items),
			pf.OpenCount,
			pf.OpenFollowupCount,
			pf.ClosedCount,
			pf.DroppedCount,
		),
	}, nonConvCheck
}

func prioritizeTriageDomain(routing *skills.DiffSkillRouting) {
	if routing == nil || len(routing.Domains) < 2 {
		return
	}
	for i, dom := range routing.Domains {
		if dom.Domain == "triage" {
			if i > 0 {
				triageDom := routing.Domains[i]
				copy(routing.Domains[1:i+1], routing.Domains[0:i])
				routing.Domains[0] = triageDom
			}
			return
		}
	}
}

type preCommitGitState struct {
	hasHead          bool
	headSHA          string
	baseSHA          string
	branch           string
	mergeBase        *string
	porcelainEntries []gitutil.PorcelainEntry
	dirtyFiles       []string
	dirty            bool
}

type preCommitFileSet struct {
	reviewableFiles      []ChangedFile
	exemptFiles          []ChangedFile
	blockedFiles         []string
	excludedGitPaths     []string
	hasTrackedReviewable bool
	stagedDiffGitPaths   []string
	untrackedReviewable  []gitutil.PorcelainPath
}

type preCommitDiffBundle struct {
	rawDiffStat    string
	rawDiffText    string
	zeroChangeExit bool
}

type preCommitAuditResult struct {
	reviewablePaths          []string
	securityAuditEnabled     bool
	performanceAuditEnabled  bool
	securityTriggers         []skills.SecurityTrigger
	securityAuditRequired    bool
	performanceTriggers      []skills.PerformanceTrigger
	performanceAuditRequired bool
	performanceDomains       []string
	verifierAuditEnabled     bool
	verifierAuditRequired    bool
	verifierTriggers         []skills.VerifierTrigger
	releaseAuditEnabled      bool
	releaseAuditRequired     bool
	releaseTriggers          []skills.ReleaseTrigger
	docsClarityAuditEnabled  bool
	docsClarityAuditRequired bool
	docsClarityTriggers      []skills.DocsClarityTrigger
	prescreenFindings        []prescreens.PrescreenFinding
	checkList                []checks.CheckResult
	ok                       bool
	redactedDiffStat         string
	redactedDiffText         string
	diffBytes                int
}

func resolvePreCommitGitState(
	ctx context.Context,
	gitToplevel string,
	scope string,
	repoSubpath string,
	caseInsensitive bool,
	effectiveBase string,
	explicitBaseRef bool,
) (preCommitGitState, error) {
	hasHead := false
	headSHA := ""
	baseSHA := ""
	batchedOK := false
	if oids, ok, batchErr := gitutil.BatchResolveRefs(ctx, gitToplevel, "HEAD", effectiveBase); batchErr == nil && ok && len(oids) == 2 && oidHexRE.MatchString(oids[0]) && oidHexRE.MatchString(oids[1]) {
		hasHead = true
		headSHA = oids[0]
		baseSHA = oids[1]
		batchedOK = true
	}

	if !batchedOK {
		headRes, headErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if headErr != nil && (ctx.Err() != nil || headRes.ExitCode < 0 || errors.Is(headErr, exec.ErrNotFound) || errors.Is(headErr, gitutil.ErrOutputTooLarge)) {
			return preCommitGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to resolve HEAD: %s", gitutil.FormatGitErrDetail(headErr, headRes.Stderr)),
				Err: headErr,
			}
		}
		if headErr == nil {
			candidate := strings.TrimSpace(headRes.Stdout)
			if oidHexRE.MatchString(candidate) {
				hasHead = true
				headSHA = candidate
			}
		}

		baseRes, baseErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", effectiveBase+"^{commit}")
		if baseErr != nil && (ctx.Err() != nil || baseRes.ExitCode < 0 || errors.Is(baseErr, exec.ErrNotFound) || errors.Is(baseErr, gitutil.ErrOutputTooLarge)) {
			return preCommitGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to resolve base ref %s: %s", checkbar.PythonReprString(prescreens.RedactSecretsInText(effectiveBase)), gitutil.FormatGitErrDetail(baseErr, baseRes.Stderr)),
				Err: baseErr,
			}
		}
		if baseErr == nil {
			candidate := strings.TrimSpace(baseRes.Stdout)
			if oidHexRE.MatchString(candidate) {
				baseSHA = candidate
			}
		}
		if baseSHA == "" && explicitBaseRef {
			return preCommitGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("base ref %s could not be resolved; pass --base <ref>", checkbar.PythonReprString(prescreens.RedactSecretsInText(effectiveBase))),
				Err: baseErr,
			}
		}
	}

	branch := "HEAD"
	if b, branchErr := gitutil.CurrentBranch(ctx, gitToplevel); branchErr == nil {
		if trimmed := strings.TrimSpace(b); trimmed != "" {
			branch = trimmed
		}
	} else {
		if ctx.Err() != nil || errors.Is(branchErr, exec.ErrNotFound) || errors.Is(branchErr, gitutil.ErrOutputTooLarge) {
			return preCommitGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to determine current branch: %s", prescreens.RedactSecretsInText(branchErr.Error())),
				Err: branchErr,
			}
		}
		if !gitutil.HasGitDirEnvOverride() {
			if _, pureBranch := gitutil.ResolveCurrentBranchPureFS(gitToplevel); pureBranch != "" {
				branch = pureBranch
			} else {
				symRes, symErr := gitutil.RunGit(ctx, gitToplevel, "symbolic-ref", "--short", "HEAD")
				if symErr != nil && (ctx.Err() != nil || symRes.ExitCode < 0 || errors.Is(symErr, exec.ErrNotFound) || errors.Is(symErr, gitutil.ErrOutputTooLarge)) {
					return preCommitGitState{}, &SweepPrepError{
						Msg: fmt.Sprintf("unable to resolve symbolic HEAD ref: %s", gitutil.FormatGitErrDetail(symErr, symRes.Stderr)),
						Err: symErr,
					}
				}
				if symErr == nil {
					if b := strings.TrimSpace(symRes.Stdout); b != "" {
						branch = b
					}
				}
			}
		} else {
			symRes, symErr := gitutil.RunGit(ctx, gitToplevel, "symbolic-ref", "--short", "HEAD")
			if symErr != nil && (ctx.Err() != nil || symRes.ExitCode < 0 || errors.Is(symErr, exec.ErrNotFound) || errors.Is(symErr, gitutil.ErrOutputTooLarge)) {
				return preCommitGitState{}, &SweepPrepError{
					Msg: fmt.Sprintf("unable to resolve symbolic HEAD ref: %s", gitutil.FormatGitErrDetail(symErr, symRes.Stderr)),
					Err: symErr,
				}
			}
			if symErr == nil {
				if b := strings.TrimSpace(symRes.Stdout); b != "" {
					branch = b
				}
			}
		}
	}

	var mergeBase *string
	if baseSHA != "" && headSHA != "" {
		mbRes, mbErr := gitutil.RunGit(ctx, gitToplevel, "merge-base", baseSHA, headSHA)
		if mbErr != nil && (ctx.Err() != nil || mbRes.ExitCode < 0 || errors.Is(mbErr, exec.ErrNotFound) || errors.Is(mbErr, gitutil.ErrOutputTooLarge)) {
			return preCommitGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to compute merge-base for %s and %s: %s", prescreens.RedactSecretsInText(baseSHA), prescreens.RedactSecretsInText(headSHA), gitutil.FormatGitErrDetail(mbErr, mbRes.Stderr)),
				Err: mbErr,
			}
		}
		if mbErr == nil {
			mbText := strings.TrimSpace(mbRes.Stdout)
			if oidHexRE.MatchString(mbText) {
				mergeBase = &mbText
			}
		}
	}

	statusOut, statusErr := gitutil.RunPorcelainStatusZ(ctx, gitToplevel, scope, "all")
	if statusErr != nil {
		return preCommitGitState{}, &SweepPrepError{Msg: statusErr.Error(), Err: statusErr}
	}
	porcelainEntries := gitutil.ParsePorcelainZ(statusOut)
	dirtyFiles := gitutil.PorcelainDirtyFiles(porcelainEntries, repoSubpath, caseInsensitive)

	return preCommitGitState{
		hasHead:          hasHead,
		headSHA:          headSHA,
		baseSHA:          baseSHA,
		branch:           branch,
		mergeBase:        mergeBase,
		porcelainEntries: porcelainEntries,
		dirtyFiles:       dirtyFiles,
		dirty:            len(dirtyFiles) > 0,
	}, nil
}

func runPreCommitChecksPhase(
	ctx context.Context,
	root string,
	gitToplevel string,
	repoSubpath string,
	caseInsensitive bool,
	cfg *config.Config,
	resolvedHome string,
	gitState preCommitGitState,
	effectiveBase string,
	opts SweepOptions,
	testTimeout int,
) ([]checks.CheckResult, *PreCommitPriorFindings, string, *TestRunResult, error) {
	var (
		checkList []checks.CheckResult
		err       error
	)
	if opts.SkipChecks {
		checkList = []checks.CheckResult{}
	} else {
		diffBase := ""
		if gitState.mergeBase != nil && strings.TrimSpace(*gitState.mergeBase) != "" {
			diffBase = strings.TrimSpace(*gitState.mergeBase)
		} else if gitState.baseSHA != "" {
			diffBase = gitState.baseSHA
		}
		worktreeChanged := gitutil.PorcelainChangedPaths(gitState.porcelainEntries, repoSubpath, caseInsensitive)
		if worktreeChanged == nil {
			worktreeChanged = []string{}
		}
		resolvedGitIn := &checkbar.ResolvedGitInput{
			GitToplevel:          gitToplevel,
			RepoSubpath:          repoSubpath,
			EffectiveBase:        effectiveBase,
			DiffBase:             diffBase,
			HeadSHA:              gitState.headSHA,
			CaseInsensitive:      caseInsensitive,
			LazyCommittedDiff:    true,
			HasWorktreeChanges:   len(gitState.porcelainEntries) > 0,
			WorktreeChangedPaths: worktreeChanged,
		}
		treeCleanKnown := repoSubpath == ""
		doctorPre := &doctor.GitHygienePreResolved{
			Known:          true,
			InGitRepo:      true,
			GitToplevel:    gitToplevel,
			Branch:         gitState.branch,
			TreeCleanKnown: treeCleanKnown,
			TreeClean:      treeCleanKnown && len(gitState.porcelainEntries) == 0,
		}
		checkList, err = runPreCommitChecks(
			ctx,
			root,
			cfg,
			gitState.branch,
			effectiveBase,
			gitState.baseSHA != "",
			gitState.dirty,
			gitState.dirtyFiles,
			opts.AllowProtected,
			resolvedHome,
			opts.Env,
			opts.Platform,
			opts.DiskUsageFn,
			resolvedGitIn,
			doctorPre,
		)
		if err != nil {
			return nil, nil, "", nil, err
		}
	}

	priorFindings, priorFindingsErrNote, priorCheck, nonConvCheck := loadPriorFindingsForPreCommit(
		ctx, root, cfg, resolvedHome, opts.Env, opts.Platform, gitState.branch, opts.AckNonConvergence,
	)
	if !opts.SkipChecks || priorCheck.Status == checks.StatusFail {
		checkList = append(checkList, priorCheck)
	}
	if !opts.SkipChecks && nonConvCheck != nil {
		checkList = append(checkList, *nonConvCheck)
	}

	var testResult *TestRunResult
	if opts.RunTests {
		var testCheck checks.CheckResult
		testResult, testCheck, err = runOptInTests(ctx, root, cfg, opts.TestCmd, testTimeout)
		if err != nil {
			return nil, nil, "", nil, err
		}
		checkList = append(checkList, testCheck)
	}

	return checkList, priorFindings, priorFindingsErrNote, testResult, nil
}

func collectPreCommitChangedFiles(
	ctx context.Context,
	gitToplevel string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
	gitState preCommitGitState,
) (preCommitFileSet, error) {
	// 1. Collect tracked uncommitted changes (HEAD -> working tree, or --cached on unborn HEAD).
	trackedNSArgs := []string{
		"-c", "core.quotepath=false",
		"diff",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		"--name-status",
		"-z",
	}
	if gitState.hasHead {
		trackedNSArgs = append(trackedNSArgs, "HEAD")
	} else {
		trackedNSArgs = append(trackedNSArgs, "--cached")
	}
	trackedNSArgs = append(trackedNSArgs, "--", scope)
	nsRes, nsErr := gitutil.RunGit(ctx, gitToplevel, trackedNSArgs...)
	if nsErr != nil {
		return preCommitFileSet{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to list uncommitted changed files: %s", prescreens.FormatGitErrDetail(nsErr, nsRes.Stderr)),
			Err: nsErr,
		}
	}

	reviewableFiles, exemptFiles, blockedFiles, excludedGitPaths, trackedReviewableGitPaths, blockedExcludedGitPaths := parsePreCommitTrackedNameStatusZ(
		nsRes.Stdout,
		repoSubpath,
		exemptPatterns,
		blockedMatcher,
		caseInsensitive,
	)
	seenBlocked := make(map[string]bool, len(blockedFiles))
	for _, bp := range blockedFiles {
		seenBlocked[bp] = true
	}
	seenExcl := make(map[string]bool, len(excludedGitPaths))
	for _, ep := range excludedGitPaths {
		seenExcl[ep] = true
	}
	hasTrackedReviewable := len(reviewableFiles) > 0

	// Check for staged-only changes reverted in working tree (index != HEAD, worktree == HEAD)
	// and partially staged divergent entries (MM/AM/RM/CM/MD where index != worktree).
	var stagedDiffGitPaths []string
	if gitState.hasHead {
		cachedNSRes, cachedNSErr := gitutil.RunGit(
			ctx,
			gitToplevel,
			"-c", "core.quotepath=false",
			"diff",
			"--cached",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--name-status",
			"-z",
			"HEAD",
			"--",
			scope,
		)
		if cachedNSErr != nil {
			return preCommitFileSet{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to list staged uncommitted changed files: %s", prescreens.FormatGitErrDetail(cachedNSErr, cachedNSRes.Stderr)),
				Err: cachedNSErr,
			}
		}
		if cachedNSRes.Stdout != "" {
			cRev, cEx, cBlocked, cExcluded, cRevGit, cBlockedExcluded := parsePreCommitTrackedNameStatusZ(
				cachedNSRes.Stdout,
				repoSubpath,
				exemptPatterns,
				blockedMatcher,
				caseInsensitive,
			)
			for gp := range cBlockedExcluded {
				blockedExcludedGitPaths[gp] = true
				if gp != "" && !seenExcl[gp] {
					seenExcl[gp] = true
					excludedGitPaths = append(excludedGitPaths, gp)
				}
			}
			var blockedExcludedRel map[string]bool
			if len(blockedExcludedGitPaths) > 0 {
				blockedExcludedRel = make(map[string]bool, len(blockedExcludedGitPaths))
				for gp := range blockedExcludedGitPaths {
					if rel, inside := prescreens.ToRepoRel(gp, repoSubpath, caseInsensitive); inside && rel != "" {
						blockedExcludedRel[rel] = true
					}
					delete(trackedReviewableGitPaths, gp)
				}
			}
			isBlockedCF := func(cf ChangedFile) bool {
				if blockedExcludedGitPaths[cf.Path] || blockedExcludedRel[cf.Path] {
					return true
				}
				if cf.OldPath != nil && (blockedExcludedGitPaths[*cf.OldPath] || blockedExcludedRel[*cf.OldPath]) {
					return true
				}
				return false
			}
			for _, p := range cExcluded {
				if p != "" && !seenExcl[p] && !trackedReviewableGitPaths[p] {
					seenExcl[p] = true
					excludedGitPaths = append(excludedGitPaths, p)
				}
			}
			if len(blockedExcludedGitPaths) > 0 {
				filteredRev := reviewableFiles[:0]
				for _, cf := range reviewableFiles {
					if !isBlockedCF(cf) {
						filteredRev = append(filteredRev, cf)
					}
				}
				reviewableFiles = filteredRev

				filteredEx := exemptFiles[:0]
				for _, cf := range exemptFiles {
					if !isBlockedCF(cf) {
						filteredEx = append(filteredEx, cf)
					}
				}
				exemptFiles = filteredEx
				hasTrackedReviewable = len(trackedReviewableGitPaths) > 0
			}
			divergentEntries := gitutil.PorcelainDivergentPaths(
				gitState.porcelainEntries,
				repoSubpath,
				caseInsensitive,
				gitutil.PorcelainDivergentStagedAndWorktree,
				func(rel, gitPath string, inside bool) bool {
					relArg := ""
					if inside {
						relArg = rel
					}
					return !isPathBlocked(relArg, gitPath, blockedMatcher) && !blockedExcludedGitPaths[gitPath]
				},
			)
			divergentGit := make(map[string]bool, len(divergentEntries))
			for _, d := range divergentEntries {
				divergentGit[d.GitPath] = true
			}
			seenRevPath := make(map[string]bool, len(reviewableFiles))
			for _, cf := range reviewableFiles {
				seenRevPath[cf.Path] = true
			}
			for _, cf := range cRev {
				if isBlockedCF(cf) {
					continue
				}
				if !seenRevPath[cf.Path] {
					seenRevPath[cf.Path] = true
					reviewableFiles = append(reviewableFiles, cf)
				}
			}
			for gp := range cRevGit {
				if blockedExcludedGitPaths[gp] {
					continue
				}
				if !trackedReviewableGitPaths[gp] || divergentGit[gp] {
					stagedDiffGitPaths = append(stagedDiffGitPaths, gp)
				}
			}
			sort.Strings(stagedDiffGitPaths)

			seenExPath := make(map[string]bool, len(exemptFiles))
			for _, cf := range exemptFiles {
				seenExPath[cf.Path] = true
			}
			for _, cf := range cEx {
				if isBlockedCF(cf) {
					continue
				}
				if !seenExPath[cf.Path] {
					seenExPath[cf.Path] = true
					exemptFiles = append(exemptFiles, cf)
				}
			}
			for _, bp := range cBlocked {
				if !seenBlocked[bp] {
					seenBlocked[bp] = true
					blockedFiles = append(blockedFiles, bp)
				}
			}
		}
	}

	// 2. Collect untracked files and classify into blocked / exempt / reviewable.
	untrackedAll := gitutil.PorcelainUntrackedPaths(gitState.porcelainEntries, repoSubpath, caseInsensitive)
	untrackedReviewable := make([]gitutil.PorcelainPath, 0, len(untrackedAll))
	for _, item := range untrackedAll {
		if isPathBlocked(item.Rel, item.GitPath, blockedMatcher) {
			if !seenBlocked[item.Rel] {
				seenBlocked[item.Rel] = true
				blockedFiles = append(blockedFiles, item.Rel)
			}
			continue
		}
		if blockedExcludedGitPaths[item.GitPath] {
			continue
		}
		if prescreens.IsPathExempt(item.Rel, exemptPatterns) {
			exemptFiles = append(exemptFiles, ChangedFile{
				Status:  "??",
				Path:    item.Rel,
				OldPath: nil,
				Exempt:  true,
			})
			continue
		}
		reviewableFiles = append(reviewableFiles, ChangedFile{
			Status:  "??",
			Path:    item.Rel,
			OldPath: nil,
			Exempt:  false,
		})
		untrackedReviewable = append(untrackedReviewable, item)
	}
	sort.Strings(blockedFiles)

	return preCommitFileSet{
		reviewableFiles:      reviewableFiles,
		exemptFiles:          exemptFiles,
		blockedFiles:         blockedFiles,
		excludedGitPaths:     excludedGitPaths,
		hasTrackedReviewable: hasTrackedReviewable,
		stagedDiffGitPaths:   stagedDiffGitPaths,
		untrackedReviewable:  untrackedReviewable,
	}, nil
}

func appendPreCommitDiffText(diffBuilder *strings.Builder, header, body string) {
	if body == "" {
		return
	}
	if diffBuilder.Len() > 0 && !strings.HasSuffix(diffBuilder.String(), "\n") {
		diffBuilder.WriteByte('\n')
	}
	if header != "" {
		diffBuilder.WriteString(header)
	}
	diffBuilder.WriteString(body)
}

func assemblePreCommitDiff(
	ctx context.Context,
	root string,
	gitToplevel string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
	gitState preCommitGitState,
	files preCommitFileSet,
) (preCommitDiffBundle, error) {
	if len(files.reviewableFiles) == 0 {
		return preCommitDiffBundle{zeroChangeExit: true}, nil
	}

	var statParts []string
	var diffBuilder strings.Builder

	if files.hasTrackedReviewable {
		pathspecs := make([]string, 0, 2+len(files.excludedGitPaths))
		pathspecs = append(pathspecs, "--", scope)
		for _, p := range files.excludedGitPaths {
			pathspecs = append(pathspecs, ":(exclude,literal)"+p)
		}

		statArgs := []string{
			"-c", "core.quotepath=false",
			"diff",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--stat",
		}
		diffArgs := []string{
			"-c", "core.quotepath=false",
			"diff",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--src-prefix=a/",
			"--dst-prefix=b/",
		}
		if gitState.hasHead {
			statArgs = append(statArgs, "HEAD")
			diffArgs = append(diffArgs, "HEAD")
		} else {
			statArgs = append(statArgs, "--cached")
			diffArgs = append(diffArgs, "--cached")
		}
		statArgs = append(statArgs, pathspecs...)
		diffArgs = append(diffArgs, pathspecs...)

		statRes, statErr := gitutil.RunGit(ctx, gitToplevel, statArgs...)
		if statErr != nil {
			return preCommitDiffBundle{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to generate pre-commit diff stat: %s", prescreens.FormatGitErrDetail(statErr, statRes.Stderr)),
				Err: statErr,
			}
		}
		if trimmed := strings.TrimRight(statRes.Stdout, "\r\n"); trimmed != "" {
			statParts = append(statParts, trimmed)
		}

		diffRes, diffErr := gitutil.RunGit(ctx, gitToplevel, diffArgs...)
		if diffErr != nil {
			return preCommitDiffBundle{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to generate pre-commit diff: %s", prescreens.FormatGitErrDetail(diffErr, diffRes.Stderr)),
				Err: diffErr,
			}
		}
		if diffRes.Stdout != "" {
			diffBuilder.WriteString(diffRes.Stdout)
		}

		// On unborn HEAD, also include unstaged edits on top of staged files.
		if !gitState.hasHead {
			excludedSet := make(map[string]bool, len(files.excludedGitPaths))
			for _, p := range files.excludedGitPaths {
				excludedSet[p] = true
			}
			divergent := gitutil.PorcelainDivergentPaths(
				gitState.porcelainEntries,
				repoSubpath,
				caseInsensitive,
				gitutil.PorcelainDivergentStagedAndWorktree,
				func(rel, gitPath string, inside bool) bool {
					if !inside || rel == "" || rel == "." {
						return false
					}
					if excludedSet[gitPath] {
						return false
					}
					if isPathBlocked(rel, gitPath, blockedMatcher) {
						return false
					}
					return !prescreens.IsPathExempt(rel, exemptPatterns)
				},
			)
			if len(divergent) > 0 {
				divStatArgs := []string{
					"-c", "core.quotepath=false",
					"diff",
					"--no-ext-diff",
					"--no-textconv",
					"--no-color",
					"--stat",
					"--",
				}
				divArgs := []string{
					"-c", "core.quotepath=false",
					"diff",
					"--no-ext-diff",
					"--no-textconv",
					"--no-color",
					"--src-prefix=a/",
					"--dst-prefix=b/",
					"--",
				}
				for _, d := range divergent {
					divStatArgs = append(divStatArgs, ":(literal)"+d.GitPath)
					divArgs = append(divArgs, ":(literal)"+d.GitPath)
				}
				divStatRes, divStatErr := gitutil.RunGit(ctx, gitToplevel, divStatArgs...)
				if divStatErr != nil {
					return preCommitDiffBundle{}, &SweepPrepError{
						Msg: fmt.Sprintf("unable to generate pre-commit unstaged diff stat on unborn HEAD: %s", prescreens.FormatGitErrDetail(divStatErr, divStatRes.Stderr)),
						Err: divStatErr,
					}
				}
				if trimmed := strings.TrimRight(divStatRes.Stdout, "\r\n"); trimmed != "" {
					statParts = append(statParts, "# Unstaged Working-Tree Diff (index -> worktree)\n"+trimmed)
				}
				divRes, divErr := gitutil.RunGit(ctx, gitToplevel, divArgs...)
				if divErr != nil {
					return preCommitDiffBundle{}, &SweepPrepError{
						Msg: fmt.Sprintf("unable to generate pre-commit unstaged diff on unborn HEAD: %s", prescreens.FormatGitErrDetail(divErr, divRes.Stderr)),
						Err: divErr,
					}
				}
				appendPreCommitDiffText(&diffBuilder, "", divRes.Stdout)
			}
		}
	}

	if len(files.stagedDiffGitPaths) > 0 {
		stStatArgs := []string{
			"-c", "core.quotepath=false",
			"diff",
			"--cached",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--stat",
			"HEAD",
			"--",
		}
		stDiffArgs := []string{
			"-c", "core.quotepath=false",
			"diff",
			"--cached",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--src-prefix=a/",
			"--dst-prefix=b/",
			"HEAD",
			"--",
		}
		for _, gp := range files.stagedDiffGitPaths {
			stStatArgs = append(stStatArgs, ":(literal)"+gp)
			stDiffArgs = append(stDiffArgs, ":(literal)"+gp)
		}
		stStatRes, stStatErr := gitutil.RunGit(ctx, gitToplevel, stStatArgs...)
		if stStatErr != nil {
			return preCommitDiffBundle{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to generate staged pre-commit diff stat: %s", prescreens.FormatGitErrDetail(stStatErr, stStatRes.Stderr)),
				Err: stStatErr,
			}
		}
		if trimmed := strings.TrimRight(stStatRes.Stdout, "\r\n"); trimmed != "" {
			statParts = append(statParts, "# Staged Index Diff (HEAD -> index)\n"+trimmed)
		}
		stDiffRes, stDiffErr := gitutil.RunGit(ctx, gitToplevel, stDiffArgs...)
		if stDiffErr != nil {
			return preCommitDiffBundle{}, &SweepPrepError{
				Msg: fmt.Sprintf("unable to generate staged pre-commit diff: %s", prescreens.FormatGitErrDetail(stDiffErr, stDiffRes.Stderr)),
				Err: stDiffErr,
			}
		}
		appendPreCommitDiffText(&diffBuilder, "# Staged Index Diff (HEAD -> index)\n", stDiffRes.Stdout)
	}

	if len(files.untrackedReviewable) > 0 {
		untrackedStatLines, untrackedDiff := synthesizePreCommitUntrackedDiff(root, files.untrackedReviewable)
		if len(untrackedStatLines) > 0 {
			statParts = append(statParts, strings.Join(untrackedStatLines, "\n"))
		}
		appendPreCommitDiffText(&diffBuilder, "", untrackedDiff)
	}

	return preCommitDiffBundle{
		rawDiffStat: strings.Join(statParts, "\n"),
		rawDiffText: diffBuilder.String(),
	}, nil
}

func runPreCommitPrescreensAndRedaction(
	root string,
	cfg *config.Config,
	repoSubpath string,
	caseInsensitive bool,
	exemptPatterns []string,
	files preCommitFileSet,
	diffBundle preCommitDiffBundle,
	checkList []checks.CheckResult,
	opts SweepOptions,
	includePrescreens bool,
) preCommitAuditResult {
	reviewablePaths := collectReviewablePaths(files.reviewableFiles, exemptPatterns)

	hasReviewable := len(files.reviewableFiles) > 0 && !diffBundle.zeroChangeExit
	auditPaths := reviewablePaths
	auditDiff := diffBundle.rawDiffText
	if !hasReviewable {
		auditPaths = nil
		auditDiff = ""
	}
	auditEval := skills.EvaluateAuditSurfaces(
		auditPaths,
		auditDiff,
		skills.AuditSurfaceOptions{
			RepoSubpath:           repoSubpath,
			IncludeSecurity:       cfg.Bar.EffectiveSecurityAuditEnabled(),
			IncludePerformance:    cfg.Bar.EffectivePerformanceAuditEnabled(),
			IncludeVerifier:       cfg.Bar.EffectiveVerifierAuditEnabled(),
			IncludeRelease:        cfg.Bar.EffectiveReleaseAuditEnabled(),
			IncludeDocsClarity:    cfg.Bar.EffectiveDocsClarityAuditEnabled(),
			CaseInsensitivePaths:  caseInsensitive,
			SecurityAuditMode:     cfg.Bar.EffectiveSecurityAuditMode(),
			PerformanceAuditMode:  cfg.Bar.EffectivePerformanceAuditMode(),
			VerifierAuditMode:     cfg.Bar.EffectiveVerifierAuditMode(),
			ReleaseAuditMode:      cfg.Bar.EffectiveReleaseAuditMode(),
			DocsClarityMode:       cfg.Bar.EffectiveDocsClarityAuditMode(),
			SecurityAuditPaths:    cfg.Bar.SecurityAuditPaths,
			PerformanceAuditPaths: cfg.Bar.PerformanceAuditPaths,
			VerifierAuditPaths:    cfg.Bar.VerifierAuditPaths,
			ReleaseAuditPaths:     cfg.Bar.ReleaseAuditPaths,
			DocsClarityPaths:      cfg.Bar.DocsClarityAuditPaths,
			ForceSecurityAudit:    opts.ForceSecurityAudit && hasReviewable,
			ForcePerformanceAudit: opts.ForcePerformanceAudit && hasReviewable,
			ForceVerifierAudit:    opts.ForceVerifierAudit && hasReviewable,
			ForceReleaseAudit:     opts.ForceReleaseAudit && hasReviewable,
			ForceDocsClarity:      opts.ForceDocsClarityAudit && hasReviewable,
		},
	)
	securityAuditEnabled := auditEval.SecurityAuditEnabled
	performanceAuditEnabled := auditEval.PerformanceAuditEnabled
	securityTriggers := auditEval.SecurityTriggers
	surfacePerfTriggers := auditEval.PerformanceTriggers
	securityAuditRequired := auditEval.SecurityAuditRequired
	verifierAuditEnabled := auditEval.VerifierAuditEnabled
	verifierAuditRequired := auditEval.VerifierAuditRequired
	verifierTriggers := auditEval.VerifierTriggers
	releaseAuditEnabled := auditEval.ReleaseAuditEnabled
	releaseAuditRequired := auditEval.ReleaseAuditRequired
	releaseTriggers := auditEval.ReleaseTriggers
	docsClarityAuditEnabled := auditEval.DocsClarityAuditEnabled
	docsClarityAuditRequired := auditEval.DocsClarityAuditRequired
	docsClarityTriggers := auditEval.DocsClarityTriggers

	// Run static pre-screens on the unredacted diff so secret_scan catches secrets.
	prescreenFindings := []prescreens.PrescreenFinding{}
	perfPrescreenFindings := []prescreens.PrescreenFinding{}
	if !opts.SkipChecks && includePrescreens && !diffBundle.zeroChangeExit {
		psReport := runSweepPrescreens(root, diffBundle.rawDiffText, files.reviewableFiles, repoSubpath, caseInsensitive, exemptPatterns, cfg, performanceAuditEnabled)
		prescreenFindings = psReport.Findings
		perfPrescreenFindings = psReport.PerfFindings
		checkList = append(checkList, psReport.Checks...)
	}

	ok := !checks.HasFailures(checkList)
	performanceTriggers, performanceAuditRequired, performanceDomains := resolvePerformanceTriggersAndDomains(
		performanceAuditEnabled,
		len(files.reviewableFiles) > 0,
		surfacePerfTriggers,
		perfPrescreenFindings,
	)

	// Unconditionally redact matched secrets across stat and diff before symbol extraction & rendering.
	redactedDiffStat := prescreens.RedactSecretsInText(diffBundle.rawDiffStat)
	redactedDiffText := prescreens.RedactSecretsInText(diffBundle.rawDiffText)

	return preCommitAuditResult{
		reviewablePaths:          reviewablePaths,
		securityAuditEnabled:     securityAuditEnabled,
		performanceAuditEnabled:  performanceAuditEnabled,
		securityTriggers:         securityTriggers,
		securityAuditRequired:    securityAuditRequired,
		performanceTriggers:      performanceTriggers,
		performanceAuditRequired: performanceAuditRequired,
		performanceDomains:       performanceDomains,
		verifierAuditEnabled:     verifierAuditEnabled,
		verifierAuditRequired:    verifierAuditRequired,
		verifierTriggers:         verifierTriggers,
		releaseAuditEnabled:      releaseAuditEnabled,
		releaseAuditRequired:     releaseAuditRequired,
		releaseTriggers:          releaseTriggers,
		docsClarityAuditEnabled:  docsClarityAuditEnabled,
		docsClarityAuditRequired: docsClarityAuditRequired,
		docsClarityTriggers:      docsClarityTriggers,
		prescreenFindings:        prescreenFindings,
		checkList:                checkList,
		ok:                       ok,
		redactedDiffStat:         redactedDiffStat,
		redactedDiffText:         redactedDiffText,
		diffBytes:                len(redactedDiffText),
	}
}

func routePreCommitSpecialists(
	ctx context.Context,
	root string,
	cfg *config.Config,
	skillsHome string,
	effectiveBase string,
	filterHarnesses []string,
	priorFindings *PreCommitPriorFindings,
	audit preCommitAuditResult,
	opts SweepOptions,
) (*skills.DiffSkillRouting, *skills.RepoContextPacket, error) {
	liveCtx, ctxErr := skills.InspectRepoContext(ctx, root, cfg, skills.TailorContextOptions{Env: opts.Env, Platform: opts.Platform})
	if ctxErr != nil {
		return nil, nil, ctxErr
	}
	inventory, serr := skills.DiscoverSkills(ctx, skills.DiscoverOptions{
		RepoRoot:       root,
		Harnesses:      filterHarnesses,
		HomeDir:        skillsHome,
		IncludeManaged: false,
		Env:            opts.Env,
		Platform:       opts.Platform,
	})
	if serr != nil {
		return nil, nil, serr
	}
	secFiles := uniqueSecurityTriggerPaths(audit.securityTriggers)
	perfFiles := sortedUniquePerfTriggerPaths(audit.performanceTriggers)
	verFiles := uniqueVerifierTriggerPaths(audit.verifierTriggers)
	relFiles := uniqueReleaseTriggerPaths(audit.releaseTriggers)
	dcFiles := uniqueDocsClarityTriggerPaths(audit.docsClarityTriggers)
	openFindings := 0
	keptSecurityFindings := false
	round := 0
	if priorFindings != nil {
		openFindings = priorFindings.OpenCount
		keptSecurityFindings = findings.HasOpenSecurityFinding(priorFindings.Items)
		if openFindings > 0 {
			round = 2
		}
	}
	routing, merr := skills.MatchSkillsFromPaths(audit.reviewablePaths, inventory, skills.MatchFromPathsOptions{
		SecuritySensitive:    audit.securityAuditRequired,
		SecurityFiles:        secFiles,
		PerformanceSensitive: audit.performanceAuditRequired,
		PerformanceFiles:     perfFiles,
		VerifierSensitive:    audit.verifierAuditRequired,
		VerifierFiles:        verFiles,
		ReleaseSensitive:     audit.releaseAuditRequired,
		ReleaseFiles:         relFiles,
		DocsClaritySensitive: audit.docsClarityAuditRequired,
		DocsClarityFiles:     dcFiles,
		IncludeCodeReview:    skills.Bool(true),
		IncludeGitWorkflow:   cfg.OrchestrationMode != "single-agent",
		IncludeTriage:        shouldIncludeTriage(cfg),
		IncludeCoordinator:   shouldIncludeCoordinator(cfg),
		IncludeDebugger:      openFindings > 0 || !findings.HasActiveLedger(cfg),
		AutoDetectSupporting: true,
		CoordinatorSignals: skills.CoordinatorEscalationSignals{
			SameSpotConflict:      opts.SameSpotConflict,
			Round:                 round,
			OpenFindings:          openFindings,
			SecurityAuditRequired: audit.securityAuditRequired,
			StrictEnforcement:     config.IsStrictEnforcementActive(cfg),
			KeptSecurityFindings:  keptSecurityFindings,
		},
		Harnesses:        filterHarnesses,
		Limit:            3,
		BaseRef:          skills.String(effectiveBase),
		RepoRoot:         root,
		Config:           cfg,
		ContextPacket:    liveCtx,
		CacheDirOverride: opts.CacheDirOverride,
		Now:              opts.Now,
		HomeDir:          skillsHome,
		Env:              opts.Env,
		Platform:         opts.Platform,
	})
	if merr != nil {
		return nil, nil, merr
	}
	prioritizeTriageDomain(&routing)
	return &routing, liveCtx, nil
}

func preparePreCommitSweep(ctx context.Context, repoRoot string, opts SweepOptions) (*SweepPrepReport, error) {
	if opts.PrevSHA != nil {
		return nil, &SweepPrepError{Msg: "cannot combine --pre-commit with --prev-sha"}
	}
	if opts.TestCmd != nil && !opts.RunTests {
		return nil, &SweepPrepError{Msg: "--test-cmd requires --run-tests"}
	}
	testTimeout := defaultTestTimeoutSec
	if opts.TestTimeout != nil {
		testTimeout = *opts.TestTimeout
	}
	if testTimeout <= 0 {
		return nil, &SweepPrepError{Msg: "test_timeout must be a positive integer"}
	}

	autoRefs := opts.AutoRefs == nil || *opts.AutoRefs
	includeSkills := opts.IncludeSkills == nil || *opts.IncludeSkills
	includePrescreens := opts.IncludePrescreens == nil || *opts.IncludePrescreens

	resolvedHome, skillsHome, err := resolveSweepHomeDirs(opts.HomeDir, opts.SkillsHome, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	rootPre, err := resolveSweepRepoRoot(repoRoot, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	cfg, err := loadSweepConfig(ctx, rootPre, resolvedHome, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}

	filterHarnesses, err := skills.ResolveHarnessFilter(opts.Harnesses, len(opts.Harnesses) > 0, opts.Env)
	if err != nil {
		return nil, &SweepPrepError{Msg: err.Error(), Err: err}
	}

	root, gitToplevel, repoSubpath, scope, caseInsensitive, err := resolveRepoAndGitRoot(ctx, rootPre, opts.Env, opts.Platform)
	if err != nil {
		return nil, err
	}
	if cfg.Mode == config.ModeGlobal && repoSubpath != "" {
		root = gitToplevel
		repoSubpath = ""
		scope = "."
	}

	rawBase := cfg.Git.DefaultBranch
	if opts.BaseRef != nil {
		rawBase = *opts.BaseRef
	}
	effectiveBase, err := validateBaseRef(rawBase, "base ref")
	if err != nil {
		return nil, err
	}

	gitState, err := resolvePreCommitGitState(ctx, gitToplevel, scope, repoSubpath, caseInsensitive, effectiveBase, opts.BaseRef != nil)
	if err != nil {
		return nil, err
	}

	checkList, priorFindings, priorFindingsErrNote, testResult, err := runPreCommitChecksPhase(
		ctx,
		root,
		gitToplevel,
		repoSubpath,
		caseInsensitive,
		cfg,
		resolvedHome,
		gitState,
		effectiveBase,
		opts,
		testTimeout,
	)
	if err != nil {
		return nil, err
	}

	// Enforce zero exemptions in Global Mode; honor bar.exempt_review_files in Project Mode.
	var exemptPatterns []string
	if cfg.Mode == config.ModeProject {
		exemptPatterns = prescreens.NormalizeExemptPatterns(cfg.Bar.ExemptReviewFiles)
	}
	blockedMatcher := gitutil.CompileBlockedStagedGlobs(cfg.Git.BlockedStagedGlobs)

	files, err := collectPreCommitChangedFiles(ctx, gitToplevel, scope, repoSubpath, exemptPatterns, blockedMatcher, caseInsensitive, gitState)
	if err != nil {
		return nil, err
	}

	diffBundle, err := assemblePreCommitDiff(ctx, root, gitToplevel, scope, repoSubpath, exemptPatterns, blockedMatcher, caseInsensitive, gitState, files)
	if err != nil {
		return nil, err
	}

	audit := runPreCommitPrescreensAndRedaction(root, cfg, repoSubpath, caseInsensitive, exemptPatterns, files, diffBundle, checkList, opts, includePrescreens)
	diffBundle.rawDiffStat = ""
	diffBundle.rawDiffText = ""

	// Collect bounded working-tree interaction refs (skipping blocked globs and redacting secrets).
	interactionRefs, err := collectInteractionRefsWithFilter(
		ctx,
		gitToplevel,
		"",
		scope,
		repoSubpath,
		exemptPatterns,
		blockedMatcher,
		caseInsensitive,
		audit.redactedDiffText,
		opts.GrepPatterns,
		autoRefs,
	)
	if err != nil {
		return nil, err
	}

	var (
		specialistRouting *skills.DiffSkillRouting
		liveCtx           *skills.RepoContextPacket
	)
	if includeSkills && !diffBundle.zeroChangeExit {
		specialistRouting, liveCtx, err = routePreCommitSpecialists(ctx, root, cfg, skillsHome, effectiveBase, filterHarnesses, priorFindings, audit, opts)
		if err != nil {
			return nil, err
		}
	}

	trackedCache := &trackedFilesStageZCache{}
	siblingSurface, err := collectPreCommitSiblingSurface(
		ctx,
		root,
		gitToplevel,
		scope,
		repoSubpath,
		files.reviewableFiles,
		exemptPatterns,
		blockedMatcher,
		caseInsensitive,
		trackedCache,
	)
	if err != nil {
		return nil, err
	}

	branchSiblingSurface, err := collectBranchSiblingSurface(
		ctx,
		root,
		gitToplevel,
		scope,
		repoSubpath,
		gitState.mergeBase,
		siblingSurface,
		exemptPatterns,
		blockedMatcher,
		caseInsensitive,
		trackedCache,
	)
	if err != nil {
		return nil, err
	}

	archSpec, err := resolveArchitectSpecForSweep(root, cfg.Mode, gitState.branch, resolvedHome, diffBundle.zeroChangeExit, opts)
	if err != nil {
		return nil, err
	}

	var specBoundaryDrift []string
	if !diffBundle.zeroChangeExit {
		specBoundaryDrift = collectSpecBoundaryDrift(files.reviewableFiles, audit.redactedDiffText, archSpec, audit, cfg, caseInsensitive)
		if len(specBoundaryDrift) > 0 {
			audit.checkList = append(audit.checkList, buildSpecBoundaryDriftCheck(specBoundaryDrift))
		}
	}

	bundleMarkdown := renderPreCommitBundle(PreCommitRenderInput{
		Mode:                     cfg.Mode,
		Profile:                  cfg.Profile,
		IndependentTriage:        boolPtr(cfg.Workflow.IndependentTriage),
		Branch:                   gitState.branch,
		BaseRef:                  effectiveBase,
		BaseSHA:                  gitState.baseSHA,
		HeadSHA:                  gitState.headSHA,
		MergeBase:                gitState.mergeBase,
		Dirty:                    gitState.dirty,
		DirtyFiles:               gitState.dirtyFiles,
		Checks:                   audit.checkList,
		SkipChecks:               opts.SkipChecks,
		ReviewableFiles:          files.reviewableFiles,
		ExemptFiles:              files.exemptFiles,
		BlockedFiles:             files.blockedFiles,
		DiffStat:                 audit.redactedDiffStat,
		DiffText:                 audit.redactedDiffText,
		ZeroChangeExit:           diffBundle.zeroChangeExit,
		SecurityAuditEnabled:     audit.securityAuditEnabled,
		SecurityAuditRequired:    audit.securityAuditRequired,
		SecurityTriggers:         audit.securityTriggers,
		PerformanceAuditEnabled:  audit.performanceAuditEnabled,
		PerformanceAuditRequired: audit.performanceAuditRequired,
		PerformanceTriggers:      audit.performanceTriggers,
		VerifierAuditEnabled:     audit.verifierAuditEnabled,
		VerifierAuditRequired:    audit.verifierAuditRequired,
		VerifierTriggers:         audit.verifierTriggers,
		ReleaseAuditEnabled:      audit.releaseAuditEnabled,
		ReleaseAuditRequired:     audit.releaseAuditRequired,
		ReleaseTriggers:          audit.releaseTriggers,
		DocsClarityAuditEnabled:  audit.docsClarityAuditEnabled,
		DocsClarityAuditRequired: audit.docsClarityAuditRequired,
		DocsClarityTriggers:      audit.docsClarityTriggers,
		InteractionRefs:          interactionRefs,
		SpecialistRouting:        specialistRouting,
		LiveRepoContext:          liveCtx,
		TestResult:               testResult,
		PrescreenFindings:        audit.prescreenFindings,
		OrchestrationMode:        cfg.OrchestrationMode,
		FixVerifyMode:            cfg.EffectiveWorkflow().FixVerifyMode,
		SiblingsCheckedMode:      cfg.EffectiveSiblingsCheckedMode(),
		PriorFindings:            priorFindings,
		PriorFindingsError:       priorFindingsErrNote,
		SiblingSurface:           siblingSurface,
		BranchSiblingSurface:     branchSiblingSurface,
		ContractDriftPaths:       collectSpecContractDriftPaths(files.reviewableFiles, cfg, caseInsensitive),
		SpecBoundaryDrift:        specBoundaryDrift,
		ArchitectSpec:            archSpec,
		ConfigWarnings:           cfg.ConfigWarnings,
	}, true)

	var bundlePath *string
	if opts.OutPath != nil {
		written, werr := writeBundleSafely(*opts.OutPath, root, bundleMarkdown, opts.Env, opts.Platform)
		if werr != nil {
			return nil, werr
		}
		bundlePath = &written
	}

	return &SweepPrepReport{
		OK:                       audit.ok,
		Mode:                     cfg.Mode,
		RepoRoot:                 root,
		GitToplevel:              gitToplevel,
		Branch:                   gitState.branch,
		BaseRef:                  effectiveBase,
		BaseSHA:                  gitState.baseSHA,
		HeadSHA:                  gitState.headSHA,
		MergeBase:                gitState.mergeBase,
		RequiredReviewPasses:     []string{},
		Dirty:                    gitState.dirty,
		DirtyFiles:               gitState.dirtyFiles,
		Checks:                   audit.checkList,
		ReviewableFiles:          files.reviewableFiles,
		ExemptFiles:              files.exemptFiles,
		DiffStat:                 audit.redactedDiffStat,
		DiffText:                 audit.redactedDiffText,
		DiffBytes:                audit.diffBytes,
		ZeroChangeExit:           diffBundle.zeroChangeExit,
		BundleMarkdown:           bundleMarkdown,
		BundlePath:               bundlePath,
		PrevSHA:                  nil,
		IncrementalDiffStat:      "",
		IncrementalDiffText:      "",
		IncrementalDiffBytes:     0,
		SecurityAuditEnabled:     audit.securityAuditEnabled,
		SecurityAuditRequired:    audit.securityAuditRequired,
		SecurityTriggers:         audit.securityTriggers,
		PerformanceAuditEnabled:  audit.performanceAuditEnabled,
		PerformanceAuditRequired: audit.performanceAuditRequired,
		PerformanceTriggers:      audit.performanceTriggers,
		PerformanceDomains:       audit.performanceDomains,
		VerifierAuditEnabled:     audit.verifierAuditEnabled,
		VerifierAuditRequired:    audit.verifierAuditRequired,
		VerifierTriggers:         audit.verifierTriggers,
		ReleaseAuditEnabled:      audit.releaseAuditEnabled,
		ReleaseAuditRequired:     audit.releaseAuditRequired,
		ReleaseTriggers:          audit.releaseTriggers,
		DocsClarityAuditEnabled:  audit.docsClarityAuditEnabled,
		DocsClarityAuditRequired: audit.docsClarityAuditRequired,
		DocsClarityTriggers:      audit.docsClarityTriggers,
		InteractionRefs:          interactionRefs,
		SpecialistRouting:        specialistRouting,
		LiveRepoContext:          liveCtx,
		TestResult:               testResult,
		PrescreenFindings:        audit.prescreenFindings,
		OrchestrationMode:        cfg.OrchestrationMode,
		PreCommit:                true,
		PriorFindings:            priorFindings,
		SiblingSurface:           siblingSurface,
		BranchSiblingSurface:     branchSiblingSurface,
		SimplifyTriggers:         []string{},
		SimplifyScopePaths:       []string{},
		ArchitectSpec:            archSpec,
		SpecBoundaryDrift:        specBoundaryDrift,
	}, nil
}
