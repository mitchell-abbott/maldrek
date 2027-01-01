package hygiene

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

type branchProtection struct {
	inGitRepo          bool
	branchProtectionOK bool
	caseInsensitive    bool
	protected          map[string]bool
	localBranches      map[string]bool
	mergedBranches     map[string]bool
	hasMergedBase      bool
	resolvedBase       string
}

func (bp *branchProtection) norm(branch string) string {
	b := strings.TrimSpace(branch)
	if bp.caseInsensitive {
		return strings.ToLower(b)
	}
	return b
}

func (bp *branchProtection) addProtected(name string) {
	n := bp.norm(name)
	if n == "" || strings.EqualFold(n, "HEAD") {
		return
	}
	bp.protected[n] = true
}

// stripRefPrefixStatic strips standard git ref prefixes (refs/heads/,
// refs/remotes/<remote>/, or origin/) with case-awareness on darwin/windows,
// matching sweepreceipt.normalizeWorkflowDefaultBranch for offline fallback.
func (bp *branchProtection) stripRefPrefixStatic(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ""
	}
	cut := func(s, prefix string) (string, bool) {
		if len(s) < len(prefix) {
			return s, false
		}
		if (bp.caseInsensitive && strings.EqualFold(s[:len(prefix)], prefix)) || s[:len(prefix)] == prefix {
			return s[len(prefix):], true
		}
		return s, false
	}
	if b, ok := cut(trimmed, "refs/heads/"); ok && b != "" {
		return b
	}
	if rem, ok := cut(trimmed, "refs/remotes/"); ok {
		if _, b, hasSlash := strings.Cut(rem, "/"); hasSlash && b != "" {
			return b
		}
	}
	if b, ok := cut(trimmed, "origin/"); ok && b != "" {
		return b
	}
	return trimmed
}

func (bp *branchProtection) protectRef(ctx context.Context, gitRoot, ref string) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return
	}
	bp.addProtected(trimmed)
	if stripped := bp.stripRefPrefixStatic(trimmed); stripped != "" {
		bp.addProtected(stripped)
	}
	if gitRoot != "" {
		if normalized, err := gitutil.NormalizeBaseBranchName(ctx, gitRoot, trimmed); err == nil {
			bp.addProtected(normalized)
			if stripped := bp.stripRefPrefixStatic(normalized); stripped != "" {
				bp.addProtected(stripped)
			}
		}
	}
}

func (bp *branchProtection) isPrunable(branch string) bool {
	if !bp.inGitRepo || !bp.branchProtectionOK {
		return false
	}
	n := bp.norm(branch)
	if n == "" {
		return false
	}
	if bp.protected[n] {
		return false
	}
	if !bp.localBranches[n] {
		return true
	}
	return bp.hasMergedBase && bp.mergedBranches[n]
}

func parseHeadBranchPureFS(gitDir string) (branch string, ok bool) {
	line, readOK := gitutil.ReadBoundedGitPointerLine(gitDir, "HEAD")
	if !readOK {
		return "", false
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", false
	}
	if strings.HasPrefix(trimmed, "ref: ") {
		ref := strings.TrimSpace(strings.TrimPrefix(trimmed, "ref: "))
		if strings.HasPrefix(ref, "refs/heads/") {
			return strings.TrimPrefix(ref, "refs/heads/"), true
		}
		return "", true
	}
	return "", true
}

func isCaseInsensitivePlatform(platform string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p == "" {
		p = runtime.GOOS
	}
	return p == "darwin" || p == "windows" || p == "win32"
}

func buildBranchProtection(
	ctx context.Context,
	gitRoot string,
	cfg *config.Config,
	opts CleanOptions,
	warnings *[]string,
) (*branchProtection, error) {
	bp := &branchProtection{
		inGitRepo:       gitRoot != "",
		caseInsensitive: isCaseInsensitivePlatform(opts.Platform),
		protected:       make(map[string]bool),
		localBranches:   make(map[string]bool),
		mergedBranches:  make(map[string]bool),
	}
	if !bp.inGitRepo {
		if strings.TrimSpace(opts.BaseRef) != "" {
			return nil, newHygieneError("cannot resolve base ref %q outside a git repository", prescreens.RedactSecretsInText(opts.BaseRef))
		}
		return bp, nil
	}

	// Local branches via refs/heads.
	refsRes, err := gitutil.RunGit(ctx, gitRoot, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	refsOK := err == nil && refsRes.ExitCode == 0
	if refsOK {
		for _, line := range strings.Split(refsRes.Stdout, "\n") {
			if n := bp.norm(line); n != "" {
				bp.localBranches[n] = true
			}
		}
	} else {
		detail := fmt.Sprintf("exit %d", refsRes.ExitCode)
		if err != nil {
			detail = prescreens.RedactSecretsInText(err.Error())
		}
		*warnings = append(*warnings, "unable to list local branches: "+detail)
	}

	// Protect current HEAD branch and main worktree HEAD branch.
	headOK := true
	ctrl := gitutil.ResolveGitControlDirsPureFS(gitRoot)
	curResolved := false
	if ctrl.GitDir != "" {
		if curBranch, ok := parseHeadBranchPureFS(ctrl.GitDir); ok {
			curResolved = true
			if n := bp.norm(curBranch); n != "" {
				bp.protected[n] = true
			}
		}
	}
	if !curResolved {
		if cur, curErr := gitutil.CurrentBranch(ctx, gitRoot); curErr == nil {
			if n := bp.norm(cur); n != "" {
				bp.protected[n] = true
			}
		} else {
			headOK = false
			*warnings = append(*warnings, "unable to resolve current HEAD branch: "+prescreens.RedactSecretsInText(curErr.Error()))
		}
	}
	if ctrl.GitCommonDir != "" && ctrl.GitCommonDir != ctrl.GitDir {
		if commonBranch, ok := parseHeadBranchPureFS(ctrl.GitCommonDir); ok {
			if n := bp.norm(commonBranch); n != "" {
				bp.protected[n] = true
			}
		} else {
			headOK = false
			*warnings = append(*warnings, "unable to resolve main worktree HEAD branch")
		}
	}

	// Protect default branch.
	defaultBranch := strings.TrimSpace(cfg.Git.DefaultBranch)
	if cfg.Mode == config.ModeGlobal || defaultBranch == "" {
		if inferred, infErr := gitutil.InferDefaultBranch(ctx, gitRoot); infErr == nil && strings.TrimSpace(inferred) != "" {
			defaultBranch = strings.TrimSpace(inferred)
		}
	}
	if defaultBranch != "" {
		bp.protectRef(ctx, gitRoot, defaultBranch)
	}

	// Protect every linked worktree's checked-out branch.
	wtOK := false
	if worktrees, wtErr := gitutil.ListLinkedWorktreesPureFS(gitRoot); wtErr == nil {
		wtOK = true
		for _, wt := range worktrees {
			if n := bp.norm(wt.Branch); n != "" {
				bp.protected[n] = true
			}
		}
	} else {
		*warnings = append(*warnings, "unable to inspect linked worktrees: "+prescreens.RedactSecretsInText(wtErr.Error()))
	}

	bp.branchProtectionOK = refsOK && headOK && wtOK

	// Resolve merged-branch base ref.
	explicitBase := strings.TrimSpace(opts.BaseRef)
	baseCandidate := explicitBase
	if baseCandidate == "" {
		baseCandidate = defaultBranch
	}
	if baseCandidate != "" {
		if vErr := gitutil.ValidateGitRef(baseCandidate); vErr != nil {
			if explicitBase != "" {
				return nil, wrapHygieneError(vErr, "invalid base ref %q: %s", prescreens.RedactSecretsInText(explicitBase), prescreens.RedactSecretsInText(vErr.Error()))
			}
			*warnings = append(*warnings, "unable to validate default branch ref "+prescreens.RedactSecretsInText(baseCandidate)+": falling back to deleted-branch pruning only")
		} else {
			revRes, revErr := gitutil.RunGit(ctx, gitRoot, "rev-parse", "--verify", "--end-of-options", baseCandidate+"^{commit}")
			if revErr != nil || revRes.ExitCode != 0 {
				if explicitBase != "" {
					return nil, newHygieneError("unable to resolve base ref %q", prescreens.RedactSecretsInText(explicitBase))
				}
				*warnings = append(*warnings, "default branch "+prescreens.RedactSecretsInText(baseCandidate)+" is unresolvable; falling back to deleted-branch pruning only")
			} else {
				bp.hasMergedBase = true
				bp.resolvedBase = baseCandidate
				if baseCandidate != defaultBranch {
					bp.protectRef(ctx, gitRoot, baseCandidate)
				}
				mergedRes, mErr := gitutil.RunGit(ctx, gitRoot, "branch", "--format=%(refname:short)", "--merged", baseCandidate)
				if mErr == nil && mergedRes.ExitCode == 0 {
					for _, line := range strings.Split(mergedRes.Stdout, "\n") {
						if n := bp.norm(line); n != "" {
							bp.mergedBranches[n] = true
						}
					}
				} else if mErr != nil {
					*warnings = append(*warnings, "unable to list merged branches: "+prescreens.RedactSecretsInText(mErr.Error()))
				}
			}
		}
	}

	return bp, nil
}

func dirHasAnyEntry(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		return true
	}
	f, err := os.Open(dir)
	if err != nil {
		return true
	}
	defer f.Close()
	entries, err := f.ReadDir(1)
	if err != nil && !errors.Is(err, io.EOF) {
		return true
	}
	return len(entries) > 0
}

func readRegularMetaJSON[T any](
	full, label string,
	scope *CleanScopeResult,
	warnings *[]string,
) (T, os.FileInfo, bool) {
	var zero T
	info, err := os.Lstat(full)
	if err != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return zero, nil, false
	}
	data, rErr := fsutil.ReadBytesBounded(full, maxStateMetaBytes)
	if rErr != nil {
		msg := "corrupt or unreadable " + label + " " + full + ": " + prescreens.RedactSecretsInText(rErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return zero, info, false
	}
	var out T
	if jErr := json.Unmarshal(data, &out); jErr != nil {
		msg := "corrupt " + label + " JSON " + full + ": " + prescreens.RedactSecretsInText(jErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return zero, info, false
	}
	return out, info, true
}

func cleanStateDir(
	ctx context.Context,
	storeRepo, gitRoot, stateDir string,
	cfg *config.Config,
	opts CleanOptions,
	now time.Time,
	scope *CleanScopeResult,
	warnings *[]string,
) error {
	specsDir := filepath.Join(stateDir, "specs")
	workflowDir := filepath.Join(stateDir, "workflow")
	compactionDir := filepath.Join(stateDir, "compaction")
	protectedDir := filepath.Join(stateDir, "protected")
	auditsDir := filepath.Join(stateDir, "audits")
	sweepsDir := filepath.Join(stateDir, "sweeps")

	if strings.TrimSpace(opts.BaseRef) == "" &&
		!dirHasAnyEntry(specsDir) &&
		!dirHasAnyEntry(workflowDir) &&
		!dirHasAnyEntry(compactionDir) &&
		!dirHasAnyEntry(protectedDir) &&
		!dirHasAnyEntry(auditsDir) &&
		!dirHasAnyEntry(sweepsDir) {
		return nil
	}

	bp, err := buildBranchProtection(ctx, gitRoot, cfg, opts, warnings)
	if err != nil {
		return err
	}

	protectedHashes := make(map[string]bool)

	cleanSpecsDir(specsDir, bp, now, opts.DryRun, scope, warnings)
	cleanWorkflowDir(workflowDir, bp, now, opts.DryRun, protectedHashes, scope, warnings)
	cleanCompactionDir(compactionDir, bp, now, opts.DryRun, scope, warnings)
	cleanProtectedDir(protectedDir, bp, now, opts.DryRun, scope, warnings)
	cleanAuditsDir(auditsDir, bp, now, opts.DryRun, scope, warnings)
	cleanSweepsDir(ctx, storeRepo, sweepsDir, bp, cfg, now, opts.DryRun, protectedHashes, scope, warnings)
	return nil
}

func readDirBounded(dir string, warnings *[]string) ([]os.DirEntry, bool) {
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			*warnings = append(*warnings, "unable to inspect state directory "+dir+": "+prescreens.RedactSecretsInText(err.Error()))
		}
		return nil, false
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir() {
		*warnings = append(*warnings, "skipping non-directory or symlink state path: "+dir)
		return nil, false
	}
	f, err := os.Open(dir)
	if err != nil {
		*warnings = append(*warnings, "unable to open state directory "+dir+": "+prescreens.RedactSecretsInText(err.Error()))
		return nil, false
	}
	defer f.Close()

	entries, err := f.ReadDir(maxCleanDirEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		*warnings = append(*warnings, "unable to read state directory "+dir+": "+prescreens.RedactSecretsInText(err.Error()))
		return nil, false
	}
	if len(entries) > maxCleanDirEntries {
		entries = entries[:maxCleanDirEntries]
		*warnings = append(*warnings, fmt.Sprintf("state directory %s exceeds %d entries; cleanup truncated", dir, maxCleanDirEntries))
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})
	return entries, true
}

func removeFileTracked(path string, dryRun bool, scope *CleanScopeResult, warnings *[]string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		scope.Skipped = append(scope.Skipped, path+": refusing non-regular or symlink file")
		return false
	}
	if dryRun {
		scope.Removed = append(scope.Removed, path)
		scope.Pruned++
		scope.FreedBytes += info.Size()
		return true
	}
	freed, removed, remErr := fsutil.RemoveFileNoFollow(path)
	if remErr != nil {
		msg := path + ": " + prescreens.RedactSecretsInText(remErr.Error())
		*warnings = append(*warnings, msg)
		scope.Skipped = append(scope.Skipped, msg)
		return false
	}
	if !removed {
		return false
	}
	scope.Removed = append(scope.Removed, path)
	scope.Pruned++
	scope.FreedBytes += freed
	return true
}

func maybeReapStaleLock(path string, now time.Time, dryRun bool, scope *CleanScopeResult, warnings *[]string) {
	info, err := os.Lstat(path)
	if err != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return
	}
	if now.Sub(info.ModTime()) < sweepreceipt.AllowOnceLockStaleAge {
		return
	}
	removeFileTracked(path, dryRun, scope, warnings)
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func cleanSpecsDir(
	dir string,
	bp *branchProtection,
	now time.Time,
	dryRun bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if name == "spec.lock" {
			maybeReapStaleLock(full, now, dryRun, scope, warnings)
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		meta, _, ok := readRegularMetaJSON[struct {
			Branch string `json:"branch"`
		}](full, "spec metadata", scope, warnings)
		if !ok {
			continue
		}
		if !bp.isPrunable(meta.Branch) {
			continue
		}
		removeFileTracked(full, dryRun, scope, warnings)
		mdPath := strings.TrimSuffix(full, ".json") + ".md"
		removeFileTracked(mdPath, dryRun, scope, warnings)
	}
}

func cleanProtectedDir(
	dir string,
	bp *branchProtection,
	now time.Time,
	dryRun bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if name == "protected.lock" {
			maybeReapStaleLock(full, now, dryRun, scope, warnings)
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		meta, _, ok := readRegularMetaJSON[struct {
			Branch string `json:"branch"`
		}](full, "protected approval metadata", scope, warnings)
		if !ok {
			continue
		}
		if !bp.isPrunable(meta.Branch) {
			continue
		}
		removeFileTracked(full, dryRun, scope, warnings)
	}
}

func cleanAuditsDir(
	dir string,
	bp *branchProtection,
	now time.Time,
	dryRun bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if name == "audit.lock" {
			maybeReapStaleLock(full, now, dryRun, scope, warnings)
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		meta, _, ok := readRegularMetaJSON[struct {
			Branch string `json:"branch"`
		}](full, "audit session metadata", scope, warnings)
		if !ok {
			continue
		}
		if !bp.isPrunable(meta.Branch) {
			continue
		}
		removeFileTracked(full, dryRun, scope, warnings)
	}
}

func cleanWorkflowDir(
	dir string,
	bp *branchProtection,
	now time.Time,
	dryRun bool,
	protectedHashes map[string]bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if name == "workflow.lock" {
			maybeReapStaleLock(full, now, dryRun, scope, warnings)
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		wf, _, ok := readRegularMetaJSON[struct {
			Branch                 string `json:"branch"`
			BoundNonExemptTreeHash string `json:"bound_non_exempt_tree_hash"`
			Tasks                  []struct {
				BoundTreeHash string `json:"bound_tree_hash"`
			} `json:"tasks"`
		}](full, "workflow metadata", scope, warnings)
		if !ok {
			continue
		}
		if bp.isPrunable(wf.Branch) {
			removeFileTracked(full, dryRun, scope, warnings)
			continue
		}
		if isHex64(wf.BoundNonExemptTreeHash) {
			protectedHashes[strings.ToLower(wf.BoundNonExemptTreeHash)] = true
		}
		for _, t := range wf.Tasks {
			if isHex64(t.BoundTreeHash) {
				protectedHashes[strings.ToLower(t.BoundTreeHash)] = true
			}
		}
	}
}

func parseTimestampFallback(raw string, modTime time.Time) time.Time {
	s := strings.TrimSpace(raw)
	if s != "" {
		if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return ts.UTC()
		}
		if ts, err := time.Parse(time.RFC3339, s); err == nil {
			return ts.UTC()
		}
	}
	return modTime.UTC()
}

func cleanCompactionDir(
	dir string,
	bp *branchProtection,
	now time.Time,
	dryRun bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}

	type timedEntry struct {
		jsonPath string
		mdPath   string
		updated  time.Time
		base     string
	}
	var subagents []timedEntry
	var followups []timedEntry
	var cursors []timedEntry

	subagentCutoff := now.Add(-hooks.CompactionDefaultTTL)
	coordCutoff := now.Add(-hooks.CompactionCoordinatorTTL)

	for _, de := range entries {
		name := de.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		full := filepath.Join(dir, name)
		meta, info, ok := readRegularMetaJSON[struct {
			Branch    string `json:"branch"`
			UpdatedAt string `json:"updated_at"`
			CreatedAt string `json:"created_at"`
		}](full, "compaction metadata", scope, warnings)
		if !ok {
			continue
		}
		tsRaw := meta.UpdatedAt
		if tsRaw == "" {
			tsRaw = meta.CreatedAt
		}
		updated := parseTimestampFallback(tsRaw, info.ModTime())
		base := strings.TrimSuffix(name, ".json")
		mdPath := filepath.Join(dir, base+".md")

		switch {
		case strings.HasPrefix(name, "coordinator-"):
			key := strings.TrimPrefix(base, "coordinator-")
			isDetached := strings.HasPrefix(key, "detached-") || strings.TrimSpace(meta.Branch) == ""
			expired := updated.Before(coordCutoff)
			branchPrunable := !isDetached && bp.isPrunable(meta.Branch)
			if expired || branchPrunable {
				removeFileTracked(full, dryRun, scope, warnings)
				removeFileTracked(mdPath, dryRun, scope, warnings)
			}
		case strings.HasPrefix(name, "subagent-"):
			if updated.Before(subagentCutoff) {
				removeFileTracked(full, dryRun, scope, warnings)
				removeFileTracked(mdPath, dryRun, scope, warnings)
			} else {
				subagents = append(subagents, timedEntry{jsonPath: full, mdPath: mdPath, updated: updated, base: base})
			}
		case strings.HasPrefix(name, "followup-"):
			if updated.Before(subagentCutoff) {
				removeFileTracked(full, dryRun, scope, warnings)
				removeFileTracked(mdPath, dryRun, scope, warnings)
			} else {
				followups = append(followups, timedEntry{jsonPath: full, mdPath: mdPath, updated: updated, base: base})
			}
		case strings.HasPrefix(name, "cursor-"):
			if updated.Before(subagentCutoff) {
				removeFileTracked(full, dryRun, scope, warnings)
			} else {
				cursors = append(cursors, timedEntry{jsonPath: full, updated: updated, base: base})
			}
		}
	}

	evictOldest := func(items []timedEntry, maxKeep int, removeMD bool) {
		if len(items) <= maxKeep {
			return
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].updated.Equal(items[j].updated) {
				return items[i].base < items[j].base
			}
			return items[i].updated.Before(items[j].updated)
		})
		excess := len(items) - maxKeep
		for i := 0; i < excess; i++ {
			removeFileTracked(items[i].jsonPath, dryRun, scope, warnings)
			if removeMD && items[i].mdPath != "" {
				removeFileTracked(items[i].mdPath, dryRun, scope, warnings)
			}
		}
	}
	evictOldest(subagents, hooks.MaxCompactionSubagentEntries, true)
	evictOldest(followups, hooks.MaxCompactionFollowupEntries, true)
	evictOldest(cursors, hooks.MaxCompactionStoreEntries, false)
}

func cleanSweepsDir(
	ctx context.Context,
	storeRepo, dir string,
	bp *branchProtection,
	cfg *config.Config,
	now time.Time,
	dryRun bool,
	protectedHashes map[string]bool,
	scope *CleanScopeResult,
	warnings *[]string,
) {
	entries, ok := readDirBounded(dir, warnings)
	if !ok {
		return
	}

	ttl := time.Duration(cfg.Hygiene.ReceiptTTLDays) * 24 * time.Hour
	headHashChecked := false
	headHashOK := false
	unresolvableBaseWarned := false

	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		switch name {
		case "active_freeze.json", "spawn_log.json":
			continue
		case "allow_once.json":
			tok, _, tokOK := readRegularMetaJSON[struct {
				ExpiresAt string `json:"expires_at"`
			}](full, "allow_once token", scope, warnings)
			if !tokOK {
				continue
			}
			if strings.TrimSpace(tok.ExpiresAt) == "" {
				msg := full + ": corrupt or unparseable allow_once token (missing expires_at)"
				*warnings = append(*warnings, msg)
				scope.Skipped = append(scope.Skipped, msg)
				continue
			}
			exp, pErr := time.Parse(time.RFC3339, strings.TrimSpace(tok.ExpiresAt))
			if pErr != nil {
				exp, pErr = time.Parse(time.RFC3339Nano, strings.TrimSpace(tok.ExpiresAt))
			}
			if pErr != nil {
				msg := full + ": invalid expires_at in allow_once token"
				*warnings = append(*warnings, msg)
				scope.Skipped = append(scope.Skipped, msg)
				continue
			}
			if now.After(exp) {
				removeFileTracked(full, dryRun, scope, warnings)
			}
			continue
		}

		if strings.HasSuffix(name, ".lock") {
			maybeReapStaleLock(full, now, dryRun, scope, warnings)
			continue
		}

		if !strings.HasSuffix(name, ".json") {
			continue
		}
		hash := strings.TrimSuffix(name, ".json")
		if !isHex64(hash) {
			continue
		}
		if cfg.Hygiene.ReceiptTTLDays <= 0 {
			continue
		}
		if protectedHashes[strings.ToLower(hash)] {
			continue
		}

		rec, info, recOK := readRegularMetaJSON[struct {
			UpdatedAt string `json:"updated_at"`
			CreatedAt string `json:"created_at"`
		}](full, "sweep receipt", scope, warnings)
		if !recOK {
			continue
		}
		tsRaw := rec.UpdatedAt
		if tsRaw == "" {
			tsRaw = rec.CreatedAt
		}
		ts := parseTimestampFallback(tsRaw, info.ModTime())
		if now.Sub(ts) <= ttl {
			continue
		}

		if bp.inGitRepo {
			if !bp.hasMergedBase {
				if !unresolvableBaseWarned {
					unresolvableBaseWarned = true
					msg := "base ref is unresolvable; skipping git sweep receipt TTL pruning"
					*warnings = append(*warnings, msg)
					scope.Skipped = append(scope.Skipped, msg)
				}
				continue
			}
			if !headHashChecked {
				headHashChecked = true
				headHash, _, hErr := sweepreceipt.ComputeNonExemptTreeHash(ctx, storeRepo, bp.resolvedBase, "HEAD", cfg)
				if hErr != nil || !isHex64(headHash) {
					detail := "invalid tree hash"
					if hErr != nil {
						detail = prescreens.RedactSecretsInText(hErr.Error())
					}
					msg := "unable to compute live HEAD non-exempt tree hash; skipping git sweep receipt TTL pruning: " + detail
					*warnings = append(*warnings, msg)
					scope.Skipped = append(scope.Skipped, msg)
					continue
				}
				headHashOK = true
				protectedHashes[strings.ToLower(headHash)] = true
			}
			if !headHashOK || protectedHashes[strings.ToLower(hash)] {
				continue
			}
		}

		removeFileTracked(full, dryRun, scope, warnings)
	}
}
