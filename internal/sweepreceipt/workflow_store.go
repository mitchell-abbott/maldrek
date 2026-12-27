package sweepreceipt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
)

const workflowLockFileName = "workflow.lock"

// ResolveWorkflowStoreDir computes the external, zero-footprint per-branch
// workflow store directory for repoRoot (`<stateBase>/stewardkit/repos/<repo-id>/workflow`).
// Never creates directories on disk.
func ResolveWorkflowStoreDir(repoRoot string, resolveOpts config.ResolveOptions) (string, error) {
	loc, err := resolveStoreLocation(repoRoot, resolveOpts)
	if err != nil {
		return "", err
	}
	return workflowStoreDir(loc), nil
}

func workflowStoreDir(loc storeLocation) string {
	return fsutil.JoinPreservingRawSegments(filepath.Dir(loc.storeDir), []string{"workflow"})
}

func workflowStoreSegments(loc storeLocation) []string {
	return []string{"stewardkit", "repos", loc.repoID, "workflow"}
}

func openWorkflowStore(loc storeLocation) (wfRoot *os.Root, wfAbs string, exists bool, err error) {
	root, abs, openErr := fsutil.OpenVerifiedSegmentsInRoot(loc.stateBase, workflowStoreSegments(loc))
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, workflowStoreDir(loc), false, nil
		}
		return nil, workflowStoreDir(loc), false, wrapReceiptError(
			openErr,
			"unable to open workflow store: %s",
			prescreens.RedactSecretsInText(openErr.Error()),
		)
	}
	return root, abs, true, nil
}

func ensureWorkflowStore(loc storeLocation) (wfRoot *os.Root, wfAbs string, resolvedBase string, err error) {
	resolvedBase, err = fsutil.ValidateDirPathNoSymlinkLeaf(loc.stateBase)
	if err != nil {
		return nil, "", "", wrapReceiptError(
			err,
			"invalid workflow state directory %q: %s",
			prescreens.RedactSecretsInText(loc.stateBase),
			prescreens.RedactSecretsInText(err.Error()),
		)
	}
	wfRoot, wfAbs, err = fsutil.EnsureVerifiedSegmentsInRoot(
		resolvedBase,
		workflowStoreSegments(loc),
		receiptStoreDirPerm,
	)
	if err != nil {
		return nil, "", "", wrapReceiptError(
			err,
			"unable to prepare workflow store: %s",
			prescreens.RedactSecretsInText(err.Error()),
		)
	}
	return wfRoot, wfAbs, resolvedBase, nil
}

func readWorkflowInOpenRoot(wfRoot *os.Root, fileName, fullPath string) (*BranchWorkflowState, bool, error) {
	rawText, readErr := fsutil.ReadRegularUTF8InOpenRoot(wfRoot, fileName, fullPath, maxWorkflowBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, wrapReceiptError(
			readErr,
			"unable to read branch workflow %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
		)
	}
	var state BranchWorkflowState
	if jerr := json.Unmarshal([]byte(rawText), &state); jerr != nil {
		return nil, false, wrapReceiptError(
			jerr,
			"corrupt branch workflow JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if verr := ValidateBranchWorkflowState(&state); verr != nil {
		return nil, false, wrapReceiptError(
			verr,
			"%s at %s",
			prescreens.RedactSecretsInText(verr.Error()),
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	if state.Tasks == nil {
		state.Tasks = []WorkflowTask{}
	}
	if state.History == nil {
		state.History = []WorkflowTransitionEntry{}
	}
	return &state, true, nil
}

func writeWorkflowInRoot(resolvedBase string, loc storeLocation, fileName string, state *BranchWorkflowState) error {
	if state == nil {
		return newReceiptError("workflow state must not be nil")
	}
	if state.Tasks == nil {
		state.Tasks = []WorkflowTask{}
	}
	if state.History == nil {
		state.History = []WorkflowTransitionEntry{}
	}
	payload, merr := prescreens.MarshalJSONNoEscape(state)
	if merr != nil {
		return wrapReceiptError(merr, "unable to encode branch workflow JSON: %s", prescreens.RedactSecretsInText(merr.Error()))
	}
	if len(payload) == 0 || payload[len(payload)-1] != '\n' {
		payload = append(payload, '\n')
	}
	if int64(len(payload)) > maxWorkflowBytes {
		return newReceiptError(
			"branch workflow JSON exceeds maximum size of %d bytes (got %d bytes)",
			maxWorkflowBytes,
			len(payload),
		)
	}
	relPath := path.Join("stewardkit", "repos", loc.repoID, "workflow", fileName)
	if werr := fsutil.WriteFileAtomicInRoot(resolvedBase, relPath, payload, receiptStoreFilePerm); werr != nil {
		return wrapReceiptError(werr, "unable to persist branch workflow: %s", prescreens.RedactSecretsInText(werr.Error()))
	}
	return nil
}

func resolveWorkflowBranch(ctx context.Context, storeRepo, explicitBranch string) (branch string, branchKey string, err error) {
	b := strings.TrimSpace(explicitBranch)
	if b != "" {
		key, kerr := SpecBranchKey(b)
		if kerr != nil {
			return "", "", kerr
		}
		return b, key, nil
	}
	symRes, symErr := gitutil.RunGit(ctx, storeRepo, "symbolic-ref", "--quiet", "--short", "HEAD")
	if symErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", ctxErr
		}
		if symRes.ExitCode < 0 || errors.Is(symErr, exec.ErrNotFound) || errors.Is(symErr, gitutil.ErrOutputTooLarge) {
			return "", "", wrapReceiptError(symErr, "unable to resolve current branch: %s", gitutil.FormatGitErrDetail(symErr, symRes.Stderr))
		}
		// Distinguish detached HEAD from non-git directory.
		revRes, revErr := gitutil.RunGit(ctx, storeRepo, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", ctxErr
		}
		if revRes.ExitCode < 0 || errors.Is(revErr, exec.ErrNotFound) || errors.Is(revErr, gitutil.ErrOutputTooLarge) {
			return "", "", wrapReceiptError(revErr, "unable to resolve HEAD commit: %s", gitutil.FormatGitErrDetail(revErr, revRes.Stderr))
		}
		if revErr == nil {
			return "", "", newWorkflowError(
				ErrCodeWorkflowDetachedHead,
				"HEAD is detached; create a feature branch with 'git switch -c <branch>' before using branch workflow state",
			)
		}
		return "", "", wrapReceiptError(symErr, "unable to resolve current branch: %s", gitutil.FormatGitErrDetail(symErr, symRes.Stderr))
	}
	b = strings.TrimSpace(symRes.Stdout)
	key, kerr := SpecBranchKey(b)
	if kerr != nil {
		return "", "", kerr
	}
	return b, key, nil
}

func loadWorkflowArchitectTriggerEvidence(loc storeLocation, treeHash string) WorkflowArchitectTriggerEvidence {
	cleanTree := strings.TrimSpace(treeHash)
	if cleanTree == "" || validateTreeHash(cleanTree) != nil {
		return WorkflowArchitectTriggerEvidence{}
	}
	rec, _, found, err := readReceiptFromStore(loc, cleanTree)
	if err != nil || !found || rec == nil {
		return WorkflowArchitectTriggerEvidence{}
	}
	ev := WorkflowArchitectTriggerEvidence{ReceiptFound: true}
	failingReviewPasses := make(map[string]bool)
	for _, st := range rec.Stamps {
		badFmt, nonZero := hasNonZeroSeverityTally(st.SeverityTally)
		c, h, _, _, parsedTally := parseSeverityTally(strings.TrimSpace(st.SeverityTally))
		isNonClean := st.Findings > 0 || badFmt || nonZero
		if st.Pass == PassTriage {
			ev.HasTriageStamp = true
			if st.Findings > ev.TriageFindings {
				ev.TriageFindings = st.Findings
			}
			if st.ArchitectRequired {
				ev.TriageArchitectFlag = true
			}
		}
		if st.Pass == PassSecurityAudit && parsedTally {
			ev.SecurityCritical += c
			ev.SecurityHigh += h
		}
		if isNonClean {
			ev.HasNonCleanFindings = true
			if slices.Contains(reviewerPasses, st.Pass) {
				failingReviewPasses[st.Pass] = true
			}
		}
	}
	ev.DistinctFailingPasses = len(failingReviewPasses)
	return ev
}

func assertWorkflowBaseRefMatches(ctx context.Context, storeRepo, storedBase, overrideBase, platform string) error {
	sb := strings.TrimSpace(storedBase)
	ob := strings.TrimSpace(overrideBase)
	if sb == "" || ob == "" {
		return nil
	}
	normStored, err := gitutil.NormalizeBaseBranchName(ctx, storeRepo, sb)
	if err != nil || strings.TrimSpace(normStored) == "" {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return newWorkflowError(
			ErrCodeWorkflowTransitionDenied,
			"unable to normalize locked workflow base ref %q",
			prescreens.RedactSecretsInText(sb),
		)
	}
	normOverride, err := gitutil.NormalizeBaseBranchName(ctx, storeRepo, ob)
	if err != nil || strings.TrimSpace(normOverride) == "" {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return newWorkflowError(
			ErrCodeWorkflowTransitionDenied,
			"unable to normalize base ref %q",
			prescreens.RedactSecretsInText(ob),
		)
	}
	if !isDefaultBranchName(normOverride, normStored, platform) {
		return newWorkflowError(
			ErrCodeWorkflowTransitionDenied,
			"base ref %q does not match locked workflow base ref %q; run 'stewardkit workflow plan --base %s' to retarget",
			prescreens.RedactSecretsInText(ob),
			prescreens.RedactSecretsInText(sb),
			prescreens.RedactSecretsInText(ob),
		)
	}
	return nil
}

func resolveWorkflowLiveGit(
	ctx context.Context,
	storeRepo, baseRef, targetBranch, platform string,
	cfg *config.Config,
	needCommitTS bool,
	allowMissingBranch bool,
) (headSHA, treeHash string, zeroChangeExit bool, commitTS time.Time, hasCommit bool, branchMissing bool, err error) {
	branchRef := "refs/heads/" + strings.TrimSpace(targetBranch) + "^{commit}"
	headRes, headErr := gitutil.RunGit(ctx, storeRepo, "rev-parse", "--verify", "--quiet", branchRef)
	if headErr != nil || !oidHexRE.MatchString(strings.TrimSpace(headRes.Stdout)) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", false, time.Time{}, false, false, ctxErr
		}
		if headRes.ExitCode < 0 || errors.Is(headErr, exec.ErrNotFound) || errors.Is(headErr, gitutil.ErrOutputTooLarge) {
			return "", "", false, time.Time{}, false, false, wrapReceiptError(
				headErr,
				"unable to resolve target branch %q: %s",
				sanitizeSpecInline(targetBranch),
				gitutil.FormatGitErrDetail(headErr, headRes.Stderr),
			)
		}
		if allowMissingBranch {
			return "", "", false, time.Time{}, false, true, nil
		}
		// Allow unborn repos (no HEAD^{commit}); otherwise fail closed when target branch ref is missing.
		probeRes, probeErr := gitutil.RunGit(ctx, storeRepo, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", false, time.Time{}, false, false, ctxErr
		}
		if probeRes.ExitCode < 0 || errors.Is(probeErr, exec.ErrNotFound) || errors.Is(probeErr, gitutil.ErrOutputTooLarge) {
			return "", "", false, time.Time{}, false, false, wrapReceiptError(
				probeErr,
				"unable to probe HEAD commit: %s",
				gitutil.FormatGitErrDetail(probeErr, probeRes.Stderr),
			)
		}
		if probeErr != nil || !oidHexRE.MatchString(strings.TrimSpace(probeRes.Stdout)) {
			return "", "", false, time.Time{}, false, true, nil
		}
		return "", "", false, time.Time{}, false, true, newWorkflowError(
			ErrCodeWorkflowTransitionDenied,
			"target branch %q does not exist in refs/heads/",
			sanitizeSpecInline(targetBranch),
		)
	}
	hasCommit = true
	headSHA = strings.TrimSpace(headRes.Stdout)

	if strings.TrimSpace(baseRef) != "" {
		if verr := ValidateWorkflowBaseRefInGit(ctx, storeRepo, baseRef, targetBranch, platform); verr != nil {
			return headSHA, "", false, time.Time{}, hasCommit, false, verr
		}
	}

	// Only probe commit timestamp when recording an in_loop domain task.
	if needCommitTS {
		// Use git log (never porcelain git show) to read commit timestamp; fail closed on error.
		tsRes, tsErr := gitutil.RunGit(ctx, storeRepo, "log", "-1", "--format=%cI", headSHA)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return headSHA, "", false, time.Time{}, hasCommit, false, ctxErr
		}
		if tsErr != nil || tsRes.ExitCode < 0 || errors.Is(tsErr, exec.ErrNotFound) || errors.Is(tsErr, gitutil.ErrOutputTooLarge) {
			return headSHA, "", false, time.Time{}, hasCommit, false, wrapReceiptError(
				tsErr,
				"unable to verify commit timestamp for %q: %s",
				prescreens.RedactSecretsInText(shortHash(headSHA)),
				gitutil.FormatGitErrDetail(tsErr, tsRes.Stderr),
			)
		}
		parsed, ok := parseObservedSpawnTimestamp(strings.TrimSpace(tsRes.Stdout))
		if !ok {
			return headSHA, "", false, time.Time{}, hasCommit, false, newReceiptError(
				"unable to verify commit timestamp for %q: empty or unparseable timestamp",
				prescreens.RedactSecretsInText(shortHash(headSHA)),
			)
		}
		commitTS = parsed.UTC()
	}

	_, resolvedHead, th, zce, hashErr := computeLiveGitHash(ctx, storeRepo, baseRef, headSHA, cfg)
	if hashErr != nil {
		if errors.Is(hashErr, gitutil.ErrNotGitRepo) {
			return headSHA, "", false, commitTS, hasCommit, false, nil
		}
		return headSHA, "", false, commitTS, hasCommit, false, hashErr
	}
	return resolvedHead, th, zce, commitTS, hasCommit, false, nil
}

func workflowStorePeekState(loc storeLocation, fileName string) (*BranchWorkflowState, string, bool, error) {
	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil {
		return nil, "", false, err
	}
	fullPath := filepath.Join(wfAbs, fileName)
	if !exists {
		return nil, fullPath, false, nil
	}
	defer wfRoot.Close()
	state, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if readErr != nil {
		return nil, fullPath, false, readErr
	}
	return state, fullPath, found, nil
}

func isDefaultBranchName(branch, defaultBranch, platform string) bool {
	b := strings.TrimSpace(branch)
	d := strings.TrimSpace(defaultBranch)
	if b == "" || d == "" {
		return false
	}
	goos := strings.ToLower(strings.TrimSpace(platform))
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "darwin" || goos == "windows" {
		return strings.EqualFold(b, d)
	}
	return b == d
}

func prepareWorkflowContext(
	ctx context.Context,
	repoRoot string,
	opts WorkflowOptions,
	skipGitContext bool,
) (outCtx context.Context, cfg *config.Config, excluded bool, loc storeLocation, storeRepo string, resolveOpts config.ResolveOptions, nowFn func() time.Time, err error) {
	resolveOpts = config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	outCtx, cfg, excluded, err = prepareReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, skipGitContext)
	if err != nil || excluded {
		return outCtx, cfg, excluded, storeLocation{}, "", resolveOpts, opts.Now, err
	}
	nowFn = opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	loc, storeRepo, err = resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	return outCtx, cfg, false, loc, storeRepo, resolveOpts, nowFn, err
}

func lockWorkflowStore(
	ctx context.Context,
	loc storeLocation,
	nowFn func() time.Time,
) (wfRoot *os.Root, wfAbs string, resolvedBase string, unlock func(), err error) {
	wfRoot, wfAbs, resolvedBase, err = ensureWorkflowStore(loc)
	if err != nil {
		return nil, "", "", nil, err
	}
	rawUnlock, lerr := acquireStoreLockWithOptions(
		ctx,
		wfRoot,
		wfAbs,
		workflowLockFileName,
		"branch workflow lock",
		nowFn,
		allowOnceLockTimeout,
		func(err error) bool { return isTransientWindowsLockErr(runtime.GOOS, err) },
	)
	if lerr != nil {
		_ = wfRoot.Close()
		return nil, "", "", nil, lerr
	}
	return wfRoot, wfAbs, resolvedBase, func() {
		rawUnlock()
		_ = wfRoot.Close()
	}, nil
}

// normalizeWorkflowDefaultBranch resolves defaultBranch to its bare branch name
// via gitutil.NormalizeBaseBranchName, falling back to bareWorkflowBranchName
// strictly on non-fatal gitutil.ErrInvalidRef or empty normalization result.
// AST-10 fail-closed contract: ctx.Err(), exec.ErrNotFound,
// gitutil.ErrOutputTooLarge, and any non-ErrInvalidRef error return ("", err).
func normalizeWorkflowDefaultBranch(ctx context.Context, storeRepo, defaultBranch, platform string) (string, error) {
	trimmed := strings.TrimSpace(defaultBranch)
	if trimmed == "" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	goos := strings.ToLower(strings.TrimSpace(platform))
	if goos == "" {
		goos = runtime.GOOS
	}
	caseInsensitive := goos == "darwin" || goos == "windows"
	if strings.TrimSpace(storeRepo) == "" {
		return bareWorkflowBranchName(trimmed, caseInsensitive), nil
	}
	norm, err := gitutil.NormalizeBaseBranchName(ctx, storeRepo, trimmed)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, gitutil.ErrOutputTooLarge) || !errors.Is(err, gitutil.ErrInvalidRef) {
			return "", err
		}
		return bareWorkflowBranchName(trimmed, caseInsensitive), nil
	}
	if trimmedNorm := strings.TrimSpace(norm); trimmedNorm != "" {
		return trimmedNorm, nil
	}
	return bareWorkflowBranchName(trimmed, caseInsensitive), nil
}

// InitBranchWorkflow initializes a new per-branch workflow in S1.
// Defense #4: refuses to overwrite an active confirmed, locked, failing, or >S1 workflow.
func InitBranchWorkflow(ctx context.Context, repoRoot string, opts InitWorkflowOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot initialize workflow in excluded repository (projectless.exclude_paths)")
	}
	planMode, err := validatePlanMode(opts.PlanMode)
	if err != nil {
		return nil, err
	}
	planSummary, planSHA, err := sanitizePlanSummary(opts.PlanSummary)
	if err != nil {
		return nil, err
	}
	tasks := make([]WorkflowTask, 0, len(opts.Tasks))
	seenIDs := make(map[string]bool, len(opts.Tasks))
	for _, rawTask := range opts.Tasks {
		t, terr := validateWorkflowTaskInput(rawTask)
		if terr != nil {
			return nil, terr
		}
		if seenIDs[t.ID] {
			return nil, newReceiptError("duplicate workflow task id %q", prescreens.RedactSecretsInText(t.ID))
		}
		seenIDs[t.ID] = true
		tasks = append(tasks, t)
	}
	if len(tasks) > MaxWorkflowTasks {
		return nil, newReceiptError("workflow task count %d exceeds maximum of %d", len(tasks), MaxWorkflowTasks)
	}

	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	if cfg != nil && strings.TrimSpace(cfg.Git.DefaultBranch) != "" {
		normDefault, normErr := normalizeWorkflowDefaultBranch(ctx, storeRepo, cfg.Git.DefaultBranch, opts.Platform)
		if normErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, wrapReceiptError(
				normErr,
				"unable to normalize default branch %q: %s",
				prescreens.RedactSecretsInText(cfg.Git.DefaultBranch),
				prescreens.SanitizeSubprocessErrorText(normErr.Error()),
			)
		}
		if isDefaultBranchName(branch, normDefault, opts.Platform) {
			return nil, newWorkflowError(
				ErrCodeWorkflowTransitionDenied,
				"cannot initialize branch workflow on default branch %q; switch to a feature branch first",
				sanitizeSpecInline(branch),
			)
		}
	}
	fileName := branchKey + ".json"

	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" && cfg != nil {
		baseRef = strings.TrimSpace(cfg.Git.DefaultBranch)
	}
	if baseRef != "" {
		if verr := ValidateWorkflowBaseRef(baseRef, branch, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	headSHA, treeHash, zeroChangeExit, _, _, branchMissing, err := resolveWorkflowLiveGit(ctx, storeRepo, baseRef, branch, opts.Platform, cfg, false, true)
	if err != nil {
		return nil, err
	}
	initWarnings := []string{}
	if branchMissing {
		initWarnings = append(initWarnings, fmt.Sprintf("branch %q does not yet exist in refs/heads/; live git verification will bind once created", sanitizeSpecInline(branch)))
	}

	// Seed LastSpecRevision from persisted branch Architect spec metadata.
	var lastSpecRev int
	if meta, metaFound, metaErr := readBranchSpecMetaFromLoc(loc, branch); metaErr == nil && metaFound && meta != nil && meta.Revision > 0 {
		lastSpecRev = meta.Revision
	}

	now := nowFn().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	wf := cfg.EffectiveWorkflow()
	newState := &BranchWorkflowState{
		SchemaVersion:          WorkflowSchemaVersion,
		RepoID:                 loc.repoID,
		Branch:                 branch,
		BaseRef:                baseRef,
		Phase:                  WorkflowPhaseS1,
		CommitStatus:           CommitStatusUncommitted,
		PlanMode:               planMode,
		PlanSummary:            planSummary,
		PlanSHA256:             planSHA,
		PlanConfirmed:          wf.PlanConfirmation == "off",
		PlanConfirmPending:     wf.PlanConfirmation != "off",
		Round:                  1,
		LastSpecRevision:       lastSpecRev,
		BoundHeadSHA:           headSHA,
		BoundNonExemptTreeHash: treeHash,
		BoundZeroChangeExit:    zeroChangeExit,
		Tasks:                  tasks,
		History: []WorkflowTransitionEntry{
			{
				From:              WorkflowPhaseS0,
				To:                WorkflowPhaseS1,
				Event:             "init",
				Reason:            "initialized branch workflow in mode=" + planMode,
				HeadSHA:           headSHA,
				NonExemptTreeHash: treeHash,
				Timestamp:         nowStr,
			},
		},
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
	}

	if opts.DryRun {
		wfRoot, wfAbs, exists, openErr := openWorkflowStore(loc)
		if openErr != nil {
			return nil, openErr
		}
		if exists {
			defer wfRoot.Close()
			existing, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, filepath.Join(wfAbs, fileName))
			if readErr != nil {
				return nil, readErr
			}
			if found && isWorkflowStateActiveForInitGuard(existing) {
				return nil, newWorkflowError(ErrCodeWorkflowAlreadyActive, "refusing to overwrite active branch workflow in phase %s; owner must run 'stewardkit workflow reset' in terminal", existing.Phase)
			}
		}
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     filepath.Join(wfAbs, fileName),
			NextRequiredStep: nextRequiredStepForState(newState, cfg),
			State:            newState,
			Warnings:         initWarnings,
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	existing, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if readErr != nil {
		return nil, readErr
	}
	if found && isWorkflowStateActiveForInitGuard(existing) {
		return nil, newWorkflowError(ErrCodeWorkflowAlreadyActive, "refusing to overwrite active branch workflow in phase %s; owner must run 'stewardkit workflow reset' in terminal", existing.Phase)
	}
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, newState); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(newState, cfg),
		State:            newState,
		Warnings:         initWarnings,
	}, nil
}

// SetBranchWorkflowPlan updates the S1 plan summary, promotes discovery -> detailed,
// and/or retargets the locked base_ref (non-DELIVERED phases only).
func SetBranchWorkflowPlan(ctx context.Context, repoRoot string, opts SetPlanOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot update workflow plan in excluded repository (projectless.exclude_paths)")
	}
	retargetBase := strings.TrimSpace(opts.BaseRef)
	rawPlanMode := strings.TrimSpace(opts.PlanMode)
	if retargetBase == "" || rawPlanMode != "" {
		if _, err := validatePlanMode(opts.PlanMode); err != nil {
			return nil, err
		}
	}
	planSummary, planSHA, err := sanitizePlanSummary(opts.PlanSummary)
	if err != nil {
		return nil, err
	}
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	var (
		retargetHeadSHA string
		retargetTree    string
		retargetZero    bool
	)
	if retargetBase != "" {
		if verr := ValidateWorkflowBaseRefInGit(ctx, storeRepo, retargetBase, branch, opts.Platform); verr != nil {
			return nil, verr
		}
		var gitErr error
		retargetHeadSHA, retargetTree, retargetZero, _, _, _, gitErr = resolveWorkflowLiveGit(ctx, storeRepo, retargetBase, branch, opts.Platform, cfg, false, true)
		if gitErr != nil {
			return nil, gitErr
		}
	}

	mutate := func(state *BranchWorkflowState) error {
		now := nowFn().UTC()
		if retargetBase != "" {
			if state.CommitStatus == CommitStatusDelivered {
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "cannot retarget base ref after workflow is DELIVERED")
			}
			prevBase := state.BaseRef
			state.BaseRef = retargetBase
			state.BoundHeadSHA = retargetHeadSHA
			state.BoundNonExemptTreeHash = retargetTree
			state.BoundZeroChangeExit = retargetZero
			from := state.Phase
			if state.CommitStatus == CommitStatusSweptClean || state.CommitStatus == CommitStatusDeliverable {
				state.CommitStatus = CommitStatusCommittedUnswept
				state.Phase = WorkflowPhaseS6
				state.ImplementationLocked = true
			}
			for i := range state.Tasks {
				if state.Tasks[i].Slot == TaskSlotInLoop || state.Tasks[i].Slot == TaskSlotPostLoop {
					state.Tasks[i].Status = TaskStatusPending
					state.Tasks[i].Findings = 0
					state.Tasks[i].SeverityTally = ""
					state.Tasks[i].BoundTreeHash = ""
					state.Tasks[i].BoundHeadSHA = ""
					state.Tasks[i].VerifiedAgentID = ""
					state.Tasks[i].VerifiedLoadedSkill = ""
					state.Tasks[i].VerifiedAt = ""
				}
			}
			appendWorkflowHistory(
				state,
				from,
				state.Phase,
				"base_retargeted",
				fmt.Sprintf("base_ref retargeted (%s -> %s)", prevBase, retargetBase),
				retargetHeadSHA,
				retargetTree,
				now,
			)
		}

		if retargetBase != "" && rawPlanMode == "" && planSummary == "" {
			return nil
		}

		if state.Phase != WorkflowPhaseS1 && state.Phase != WorkflowPhaseS2 {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "workflow plan can only be updated in S1 or S2 (current phase: %s)", state.Phase)
		}
		planMode := state.PlanMode
		if rawPlanMode != "" {
			var perr error
			planMode, perr = validatePlanMode(rawPlanMode)
			if perr != nil {
				return perr
			}
		} else if retargetBase == "" {
			planMode = PlanModeDetailed
		}
		if state.Phase == WorkflowPhaseS2 && planMode == PlanModeDetailed && !allSlotTasksClean(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "cannot finalize detailed plan in S2 while pre_loop tasks are pending")
		}
		wf := cfg.EffectiveWorkflow()
		prevMode := state.PlanMode
		state.PlanMode = planMode
		if planSummary != "" {
			state.PlanSummary = planSummary
			state.PlanSHA256 = planSHA
		}
		if prevMode != planMode || planSummary != "" {
			if wf.PlanConfirmation == "always" {
				state.PlanConfirmed = false
				state.PlanConfirmPending = true
			} else if wf.PlanConfirmation == "auto" && prevMode == PlanModeDiscovery && planMode == PlanModeDetailed {
				state.PlanConfirmed = false
				state.PlanConfirmPending = true
			}
		}
		appendWorkflowHistory(state, state.Phase, state.Phase, "plan_updated", "plan_mode="+planMode, state.BoundHeadSHA, state.BoundNonExemptTreeHash, now)
		return nil
	}

	if opts.DryRun {
		state, fullPath, found, rerr := workflowStorePeekState(loc, fileName)
		if rerr != nil {
			return nil, rerr
		}
		if !found {
			return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
		}
		if merr := mutate(state); merr != nil {
			return nil, merr
		}
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     fullPath,
			NextRequiredStep: nextRequiredStepForState(state, cfg),
			State:            state,
			Warnings:         []string{},
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}
	if merr := mutate(state); merr != nil {
		return nil, merr
	}
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         []string{},
	}, nil
}

// ConfirmBranchWorkflowPlan locks owner approval on the branch plan and its
// registered tasks, clearing plan_confirm_pending.
func ConfirmBranchWorkflowPlan(ctx context.Context, repoRoot string, opts ConfirmPlanOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot confirm workflow plan in excluded repository (projectless.exclude_paths)")
	}
	if !opts.OwnerApproved {
		return nil, newWorkflowError(ErrCodeWorkflowTransitionDenied, "workflow confirm requires --owner-approved")
	}
	note := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(opts.Note)), maxWorkflowNoteRunes)
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	applyConfirm := func(state *BranchWorkflowState) {
		state.PlanConfirmed = true
		state.PlanConfirmPending = false
		for i := range state.Tasks {
			state.Tasks[i].OwnerConfirmed = true
		}
		reason := "owner confirmed workflow plan"
		if note != "" {
			reason += ": " + note
		}
		appendWorkflowHistory(state, state.Phase, state.Phase, "plan_confirmed", reason, state.BoundHeadSHA, state.BoundNonExemptTreeHash, nowFn())
	}

	if opts.DryRun {
		state, fullPath, found, rerr := workflowStorePeekState(loc, fileName)
		if rerr != nil {
			return nil, rerr
		}
		if !found {
			return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
		}
		applyConfirm(state)
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     fullPath,
			NextRequiredStep: nextRequiredStepForState(state, cfg),
			State:            state,
			Warnings:         []string{},
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}
	applyConfirm(state)
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         []string{},
	}, nil
}

// ReadBranchWorkflow loads the active branch workflow state and optionally
// persists live Git drift reconciliation when reconcile == true.
// Returns Exists=false with zero disk I/O when mode == config.ModeExcluded.
func ReadBranchWorkflow(ctx context.Context, repoRoot string, opts WorkflowOptions, reconcile bool) (*WorkflowStatusResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &WorkflowStatusResult{
			OK:                true,
			Mode:              config.ModeExcluded,
			Exists:            false,
			Branch:            opts.Branch,
			EffectiveWorkflow: config.DefaultWorkflowConfig(),
			Warnings:          []string{},
		}, nil
	}
	wfCfg := cfg.EffectiveWorkflow()
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil {
		return nil, err
	}
	fullPath := filepath.Join(wfAbs, fileName)
	if !exists {
		return &WorkflowStatusResult{
			OK:                true,
			Mode:              cfg.Mode,
			Exists:            false,
			Branch:            branch,
			BranchKey:         branchKey,
			WorkflowPath:      fullPath,
			NextRequiredStep:  nextRequiredStepForState(nil, cfg),
			EffectiveWorkflow: wfCfg,
			Warnings:          []string{},
		}, nil
	}
	defer wfRoot.Close()

	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return &WorkflowStatusResult{
			OK:                true,
			Mode:              cfg.Mode,
			Exists:            false,
			Branch:            branch,
			BranchKey:         branchKey,
			WorkflowPath:      fullPath,
			NextRequiredStep:  nextRequiredStepForState(nil, cfg),
			EffectiveWorkflow: wfCfg,
			Warnings:          []string{},
		}, nil
	}

	overrideBase := strings.TrimSpace(opts.BaseRef)
	if overrideBase != "" && state.BaseRef != "" {
		if verr := assertWorkflowBaseRefMatches(ctx, storeRepo, state.BaseRef, overrideBase, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	baseRef := overrideBase
	if baseRef == "" {
		baseRef = state.BaseRef
	}
	if baseRef != "" {
		if verr := ValidateWorkflowBaseRef(baseRef, branch, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	var (
		headSHA        string
		treeHash       string
		zeroChangeExit bool
	)
	canReusePreResolved := false
	if opts.PreResolvedLiveGit != nil {
		if baseRef == "" {
			canReusePreResolved = true
		} else {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if preBase := strings.TrimSpace(opts.PreResolvedLiveGit.BaseRef); preBase != "" {
				if merr := assertWorkflowBaseRefMatches(ctx, storeRepo, baseRef, preBase, opts.Platform); merr == nil {
					canReusePreResolved = true
				} else if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
		}
	}
	if canReusePreResolved {
		headSHA = strings.TrimSpace(opts.PreResolvedLiveGit.HeadSHA)
		treeHash = strings.TrimSpace(opts.PreResolvedLiveGit.NonExemptTreeHash)
		zeroChangeExit = opts.PreResolvedLiveGit.ZeroChangeExit
	} else {
		var gitErr error
		headSHA, treeHash, zeroChangeExit, _, _, _, gitErr = resolveWorkflowLiveGit(ctx, storeRepo, baseRef, branch, opts.Platform, cfg, false, false)
		if gitErr != nil {
			return nil, gitErr
		}
	}
	drifted, driftReason := ReconcileBranchWorkflowState(state, headSHA, treeHash, zeroChangeExit, nowFn())
	if drifted && reconcile && !opts.DryRun {
		wfRoot.Close()
		lRoot, lAbs, resolvedBase, unlock, lerr := lockWorkflowStore(ctx, loc, nowFn)
		if lerr != nil {
			return nil, lerr
		}
		defer unlock()
		lPath := filepath.Join(lAbs, fileName)
		fresh, lFound, rerr := readWorkflowInOpenRoot(lRoot, fileName, lPath)
		if rerr != nil {
			return nil, rerr
		}
		if lFound {
			drifted, driftReason = ReconcileBranchWorkflowState(fresh, headSHA, treeHash, zeroChangeExit, nowFn())
			if drifted {
				if werr := writeWorkflowInRoot(resolvedBase, loc, fileName, fresh); werr != nil {
					return nil, werr
				}
			}
			state = fresh
		}
	}

	warnings := []string{}
	if drifted {
		warnings = append(warnings, driftReason)
	}
	return &WorkflowStatusResult{
		OK:                true,
		Mode:              cfg.Mode,
		Exists:            true,
		Branch:            branch,
		BranchKey:         branchKey,
		WorkflowPath:      fullPath,
		DriftDetected:     drifted,
		DriftReason:       driftReason,
		NextRequiredStep:  nextRequiredStepForState(state, cfg),
		EffectiveWorkflow: wfCfg,
		State:             state,
		Warnings:          warnings,
	}, nil
}

// AdvanceBranchWorkflow executes a guarded state transition after reconciling
// live Git state and recording a monotonic transition entry.
func AdvanceBranchWorkflow(ctx context.Context, repoRoot string, opts AdvanceWorkflowOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot advance workflow in excluded repository (projectless.exclude_paths)")
	}
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"
	toPhase := strings.TrimSpace(opts.ToPhase)
	wf := cfg.EffectiveWorkflow()

	// Peek workflow state and resolve git/receipt/spec/verification checks pre-lock.
	peekState, peekPath, peekFound, peekErr := workflowStorePeekState(loc, fileName)
	if peekErr != nil {
		return nil, peekErr
	}
	if !peekFound {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}

	overrideBase := strings.TrimSpace(opts.BaseRef)
	if overrideBase != "" && peekState.BaseRef != "" {
		if verr := assertWorkflowBaseRefMatches(ctx, storeRepo, peekState.BaseRef, overrideBase, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	baseRef := overrideBase
	if baseRef == "" {
		baseRef = peekState.BaseRef
	}
	if baseRef != "" {
		if verr := ValidateWorkflowBaseRef(baseRef, branch, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	headSHA, treeHash, zeroChangeExit, _, hasCommit, _, gitErr := resolveWorkflowLiveGit(ctx, storeRepo, baseRef, branch, opts.Platform, cfg, false, false)
	if gitErr != nil {
		return nil, gitErr
	}
	receiptEv := loadWorkflowArchitectTriggerEvidence(loc, treeHash)

	var persistedSpecRev int
	if toPhase == WorkflowPhaseS7B {
		if meta, metaFound, metaErr := readBranchSpecMetaFromLoc(loc, branch); metaErr == nil && metaFound && meta != nil && meta.Revision > 0 {
			persistedSpecRev = meta.Revision
		}
	}

	var (
		fixVerifyChecked bool
		fixVerifyOK      bool
		fixVerifyDetail  string
	)
	if toPhase == WorkflowPhaseS6 && peekState.Phase == WorkflowPhaseS5 && wf.FixVerifyMode == "enforce" {
		curBranch, curErr := gitutil.CurrentBranch(ctx, storeRepo)
		if curErr != nil || !isDefaultBranchName(curBranch, branch, opts.Platform) {
			fixVerifyChecked = true
			fixVerifyOK = false
			fixVerifyDetail = fmt.Sprintf("checked-out branch %q does not match target workflow branch %q", sanitizeSpecInline(curBranch), sanitizeSpecInline(branch))
		} else {
			ok, detail, verr := VerifyPreCommitFixVerify(ctx, repoRoot, VerifyOptions{
				BaseRef:      baseRef,
				TargetBranch: branch,
				HomeDir:      opts.HomeDir,
				Config:       cfg,
				Env:          opts.Env,
				Platform:     opts.Platform,
			})
			fixVerifyChecked = true
			if verr != nil {
				fixVerifyOK = false
				fixVerifyDetail = prescreens.RedactSecretsInText(verr.Error())
			} else {
				fixVerifyOK = ok
				fixVerifyDetail = detail
			}
		}
	}

	var (
		deliveryReceiptChecked bool
		deliveryReceiptOK      bool
		deliveryReceiptDetail  string
	)
	if toPhase == WorkflowPhaseS10 && strings.EqualFold(strings.TrimSpace(opts.Event), "delivered") && wf.SweepGate == "enforce" && !zeroChangeExit {
		vres, verr := VerifyReceipt(ctx, repoRoot, VerifyOptions{
			BaseRef:      baseRef,
			HeadRef:      "refs/heads/" + branch,
			TargetBranch: branch,
			HomeDir:      opts.HomeDir,
			Config:       cfg,
			Env:          opts.Env,
			Platform:     opts.Platform,
		})
		deliveryReceiptChecked = true
		if verr != nil {
			deliveryReceiptOK = false
			deliveryReceiptDetail = prescreens.RedactSecretsInText(verr.Error())
		} else if vres == nil || !vres.OK {
			deliveryReceiptOK = false
			if vres != nil && len(vres.Issues) > 0 {
				deliveryReceiptDetail = strings.Join(vres.Issues, "; ")
			} else {
				deliveryReceiptDetail = "sweep receipt verification failed"
			}
		} else {
			deliveryReceiptOK = true
		}
	}

	applyAdvance := func(state *BranchWorkflowState) (drifted bool, driftReason string, handledDriftToS6 bool, err error) {
		now := nowFn().UTC()
		prevPhase := state.Phase
		drifted, driftReason = ReconcileBranchWorkflowState(state, headSHA, treeHash, zeroChangeExit, now)

		// Drift reconciliation edge case: if S7/S8/S8B/S9/S10 already auto-demoted to S6, persist cleanly.
		if toPhase == WorkflowPhaseS6 && drifted && state.Phase == WorkflowPhaseS6 &&
			(prevPhase == WorkflowPhaseS7 || prevPhase == WorkflowPhaseS8 || prevPhase == WorkflowPhaseS8B || prevPhase == WorkflowPhaseS9 || prevPhase == WorkflowPhaseS10) {
			return drifted, driftReason, true, nil
		}

		tctx := WorkflowTransitionContext{
			Event:                  opts.Event,
			Reason:                 opts.Reason,
			ArchitectRequired:      opts.ArchitectRequired,
			LiveHeadSHA:            headSHA,
			LiveTreeHash:           treeHash,
			LiveZeroChangeExit:     zeroChangeExit,
			LiveHasCommit:          hasCommit,
			LiveGitDrifted:         drifted,
			ReceiptEvidence:        receiptEv,
			FixVerifyChecked:       fixVerifyChecked,
			FixVerifyOK:            fixVerifyOK,
			FixVerifyDetail:        fixVerifyDetail,
			DeliveryReceiptChecked: deliveryReceiptChecked,
			DeliveryReceiptOK:      deliveryReceiptOK,
			DeliveryReceiptDetail:  deliveryReceiptDetail,
		}
		if err := ValidateWorkflowTransition(state, toPhase, cfg, tctx); err != nil {
			return drifted, driftReason, false, err
		}
		archReq := opts.ArchitectRequired
		archTrigReason := opts.ArchitectTriggerReason
		if toPhase == WorkflowPhaseS7A {
			if evalReq, evalReason := EvaluateDeterministicS7ATrigger(state, receiptEv, opts.Reason, opts.ArchitectRequired, cfg); evalReq {
				archReq = true
				if strings.TrimSpace(archTrigReason) == "" {
					archTrigReason = evalReason
				}
			}
		}
		applyWorkflowTransition(state, toPhase, opts.Event, opts.Reason, headSHA, treeHash, zeroChangeExit, archReq, archTrigReason, persistedSpecRev, now, cfg)
		return drifted, driftReason, false, nil
	}

	if opts.DryRun {
		drifted, driftReason, _, aerr := applyAdvance(peekState)
		if aerr != nil {
			return nil, aerr
		}
		warnings := []string{}
		if drifted {
			warnings = append(warnings, driftReason)
		}
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     peekPath,
			DriftDetected:    drifted,
			DriftReason:      driftReason,
			NextRequiredStep: nextRequiredStepForState(peekState, cfg),
			State:            peekState,
			Warnings:         warnings,
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}

	drifted, driftReason, _, aerr := applyAdvance(state)
	if aerr != nil {
		if drifted {
			_ = writeWorkflowInRoot(resolvedBase, loc, fileName, state)
		}
		return nil, aerr
	}
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	warnings := []string{}
	if drifted {
		warnings = append(warnings, driftReason)
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		DriftDetected:    drifted,
		DriftReason:      driftReason,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         warnings,
	}, nil
}

// AddWorkflowTask appends a new tracked task in pre_loop, in_loop, or post_loop.
func AddWorkflowTask(ctx context.Context, repoRoot string, opts AddTaskOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot add workflow task in excluded repository (projectless.exclude_paths)")
	}
	task, err := validateWorkflowTaskInput(opts.Task)
	if err != nil {
		return nil, err
	}
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	applyAdd := func(state *BranchWorkflowState) error {
		if len(state.Tasks) >= MaxWorkflowTasks {
			return newReceiptError("workflow task count already at maximum of %d", MaxWorkflowTasks)
		}
		for _, existing := range state.Tasks {
			if existing.ID == task.ID {
				return newReceiptError("workflow task id %q already exists", prescreens.RedactSecretsInText(task.ID))
			}
		}
		state.Tasks = append(state.Tasks, task)
		appendWorkflowHistory(state, state.Phase, state.Phase, "task_added", task.Slot+":"+task.ID, state.BoundHeadSHA, state.BoundNonExemptTreeHash, nowFn())
		return nil
	}

	if opts.DryRun {
		state, fullPath, found, rerr := workflowStorePeekState(loc, fileName)
		if rerr != nil {
			return nil, rerr
		}
		if !found {
			return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
		}
		if aerr := applyAdd(state); aerr != nil {
			return nil, aerr
		}
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     fullPath,
			NextRequiredStep: nextRequiredStepForState(state, cfg),
			State:            state,
			Warnings:         []string{},
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}
	if aerr := applyAdd(state); aerr != nil {
		return nil, aerr
	}
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         []string{},
	}, nil
}

// RecordWorkflowTask records a task outcome (clean or failed).
// Defense #6: for in_loop domain tasks, verifies SWEPT_CLEAN (or sweep_gate=off),
// live tree hash, --agent-id, and fresh domain spawn after HEAD commit timestamp
// on hooked harnesses (ordered timestamp + tree hash in single-agent/hookless mode).
func RecordWorkflowTask(ctx context.Context, repoRoot string, opts RecordTaskOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot record workflow task in excluded repository (projectless.exclude_paths)")
	}
	taskID := strings.ToLower(strings.TrimSpace(opts.TaskID))
	status := strings.ToLower(strings.TrimSpace(opts.Status))
	if status != TaskStatusClean && status != TaskStatusFailed && status != TaskStatusRunning {
		return nil, newReceiptError("invalid task status %q (expected %q, %q, or %q)", sanitizeSpecInline(opts.Status), prescreens.RedactSecretsInText(TaskStatusClean), prescreens.RedactSecretsInText(TaskStatusFailed), prescreens.RedactSecretsInText(TaskStatusRunning))
	}
	if opts.Findings < 0 {
		return nil, newReceiptError("task findings count must be >= 0 (got %d)", opts.Findings)
	}
	tally := strings.TrimSpace(opts.SeverityTally)
	if tally != "" {
		if _, _, _, _, ok := parseSeverityTally(tally); !ok {
			return nil, newReceiptError("invalid severity_tally %q (expected C/H/M/L non-negative integers like 0/0/0/0)", prescreens.RedactSecretsInText(tally))
		}
	}
	if status == TaskStatusClean && opts.Findings > 0 {
		return nil, newReceiptError("cannot record task %q as clean with %d finding(s); record as failed", prescreens.RedactSecretsInText(taskID), opts.Findings)
	}
	if status == TaskStatusClean && tally != "" {
		if badFmt, nonZero := hasNonZeroSeverityTally(tally); badFmt || nonZero {
			return nil, newReceiptError("cannot record task %q as clean with non-zero severity_tally %q", prescreens.RedactSecretsInText(taskID), prescreens.RedactSecretsInText(tally))
		}
	}

	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	// Peek workflow state and resolve live git pre-lock; only probe commitTS for in_loop domain tasks.
	peekState, peekPath, peekFound, peekErr := workflowStorePeekState(loc, fileName)
	if peekErr != nil {
		return nil, peekErr
	}
	if !peekFound {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}
	needCommitTS := false
	for i := range peekState.Tasks {
		if peekState.Tasks[i].ID == taskID {
			needCommitTS = peekState.Tasks[i].Slot == TaskSlotInLoop && peekState.Tasks[i].Domain != ""
			break
		}
	}
	overrideBase := strings.TrimSpace(opts.BaseRef)
	if overrideBase != "" && peekState.BaseRef != "" {
		if verr := assertWorkflowBaseRefMatches(ctx, storeRepo, peekState.BaseRef, overrideBase, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	baseRef := overrideBase
	if baseRef == "" {
		baseRef = peekState.BaseRef
	}
	if baseRef != "" {
		if verr := ValidateWorkflowBaseRef(baseRef, branch, opts.Platform); verr != nil {
			return nil, verr
		}
	}
	headSHA, treeHash, zeroChangeExit, commitTS, hasCommit, _, gitErr := resolveWorkflowLiveGit(ctx, storeRepo, baseRef, branch, opts.Platform, cfg, needCommitTS, false)
	if gitErr != nil {
		return nil, gitErr
	}

	applyRecord := func(state *BranchWorkflowState) (drifted bool, driftReason string, warnings []string, err error) {
		idx := -1
		for i := range state.Tasks {
			if state.Tasks[i].ID == taskID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return false, "", nil, newReceiptError("workflow task %q not found", prescreens.RedactSecretsInText(taskID))
		}
		now := nowFn().UTC()
		drifted, driftReason = ReconcileBranchWorkflowState(state, headSHA, treeHash, zeroChangeExit, now)

		wf := cfg.EffectiveWorkflow()
		task := &state.Tasks[idx]
		agentID := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(opts.AgentID)), maxStampFieldRunes)
		loadedSkill := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(opts.LoadedSkill)), maxStampFieldRunes)
		note := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(opts.Note)), maxWorkflowNoteRunes)

		warnings = []string{}
		if drifted {
			warnings = append(warnings, driftReason)
		}

		expectedPhase := WorkflowPhaseS2
		switch task.Slot {
		case TaskSlotInLoop:
			expectedPhase = WorkflowPhaseS8
		case TaskSlotPostLoop:
			expectedPhase = WorkflowPhaseS9
		}
		if state.Phase != expectedPhase {
			return drifted, driftReason, warnings, newWorkflowError(
				ErrCodeWorkflowTransitionDenied,
				"task %q (slot %s) can only be recorded in phase %s (current phase: %s)",
				prescreens.RedactSecretsInText(task.ID),
				task.Slot,
				expectedPhase,
				state.Phase,
			)
		}
		if status == TaskStatusRunning && (task.Status == TaskStatusClean || task.Status == TaskStatusFailed) {
			return drifted, driftReason, warnings, newWorkflowError(
				ErrCodeWorkflowTransitionDenied,
				"cannot overwrite terminal task %q status %s with running",
				prescreens.RedactSecretsInText(task.ID),
				task.Status,
			)
		}

		if task.Slot == TaskSlotInLoop && (status == TaskStatusClean || status == TaskStatusFailed) {
			if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
				return drifted, driftReason, warnings, newWorkflowError(ErrCodeWorkflowNotSweptClean, "in_loop task %q requires commit_status=SWEPT_CLEAN (current: %s)", prescreens.RedactSecretsInText(task.ID), state.CommitStatus)
			}
			if hasCommit {
				if strings.TrimSpace(treeHash) == "" {
					return drifted, driftReason, warnings, newWorkflowError(ErrCodeWorkflowNotSweptClean, "in_loop task %q requires non-empty live tree hash", prescreens.RedactSecretsInText(task.ID))
				}
				if wf.SweepGate != "off" && strings.TrimSpace(state.BoundNonExemptTreeHash) == "" {
					return drifted, driftReason, warnings, newWorkflowError(ErrCodeWorkflowNotSweptClean, "in_loop task %q requires non-empty bound non-exempt tree hash", prescreens.RedactSecretsInText(task.ID))
				}
				if state.BoundNonExemptTreeHash != "" && state.BoundNonExemptTreeHash != treeHash {
					return drifted, driftReason, warnings, newWorkflowError(ErrCodeWorkflowNotSweptClean, "in_loop task %q tree hash %s does not match live tree hash %s", prescreens.RedactSecretsInText(task.ID), shortHash(state.BoundNonExemptTreeHash), shortHash(treeHash))
				}
			}
			if task.Domain != "" && status == TaskStatusClean {
				if agentID == "" && strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode)) != "single-agent" {
					return drifted, driftReason, warnings, newWorkflowError(ErrCodeWorkflowSpawnRequired, "in_loop domain task %q requires --agent-id", prescreens.RedactSecretsInText(task.ID))
				}
				hooksActive := true
				if opts.SubagentSpawnHooksActive != nil {
					hooksActive = *opts.SubagentSpawnHooksActive
				}
				singleAgent := strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode)) == "single-agent"
				if !singleAgent && hooksActive {
					entries, spawnLogErr := loadObservedSpawnsFromStore(loc)
					if spawnLogErr != nil {
						return drifted, driftReason, warnings, spawnLogErr
					}
					foundFresh := false
					for i := len(entries) - 1; i >= 0; i-- {
						ent := entries[i]
						if strings.ToLower(strings.TrimSpace(ent.Domain)) != task.Domain {
							continue
						}
						entTS, ok := parseObservedSpawnTimestamp(ent.Timestamp)
						if !ok {
							continue
						}
						if !commitTS.IsZero() && entTS.Before(commitTS) {
							continue
						}
						if ent.TreeHash != "" && treeHash != "" && ent.TreeHash != treeHash {
							continue
						}
						foundFresh = true
						break
					}
					if !foundFresh {
						return drifted, driftReason, warnings, newWorkflowError(
							ErrCodeWorkflowSpawnRequired,
							"in_loop task %q requires a fresh observed %q spawn in spawn_log.json after HEAD commit timestamp",
							prescreens.RedactSecretsInText(task.ID),
							prescreens.RedactSecretsInText(task.Domain),
						)
					}
				} else if !commitTS.IsZero() && now.Before(commitTS) {
					return drifted, driftReason, warnings, newWorkflowError(
						ErrCodeWorkflowSpawnRequired,
						"in_loop task %q verified_at timestamp (%s) precedes HEAD commit timestamp (%s)",
						prescreens.RedactSecretsInText(task.ID),
						now.Format(time.RFC3339),
						commitTS.Format(time.RFC3339),
					)
				}
			}
		}

		task.Status = status
		if status != TaskStatusRunning {
			task.Findings = opts.Findings
		}
		task.SeverityTally = tally
		task.BoundTreeHash = treeHash
		task.BoundHeadSHA = headSHA
		task.VerifiedAgentID = agentID
		task.VerifiedLoadedSkill = loadedSkill
		task.VerifiedAt = now.Format(time.RFC3339Nano)
		if note != "" {
			task.Note = note
		}

		if task.Slot == TaskSlotInLoop && status == TaskStatusFailed {
			// Failure on an in_loop task locks implementation and forces S7A triage gate (Defense #8).
			c, h, _, _, _ := parseSeverityTally(tally)
			failEv := WorkflowArchitectTriggerEvidence{
				SecurityCritical:    c,
				SecurityHigh:        h,
				HasNonCleanFindings: true,
			}
			req, trigReason := EvaluateDeterministicS7ATrigger(state, failEv, note, false, cfg)
			state.ImplementationLocked = true
			state.CommitStatus = CommitStatusCommittedUnswept
			if req {
				state.ArchitectRequired = true
				state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(trigReason), maxWorkflowReasonRunes)
			}
			appendWorkflowHistory(state, state.Phase, WorkflowPhaseS7A, "in_loop_task_failed", fmt.Sprintf("task %s failed (%d findings)", task.ID, opts.Findings), headSHA, treeHash, now)
			state.Phase = WorkflowPhaseS7A
		} else {
			appendWorkflowHistory(state, state.Phase, state.Phase, "task_"+status, fmt.Sprintf("%s:%s", task.Slot, task.ID), headSHA, treeHash, now)
		}
		return drifted, driftReason, warnings, nil
	}

	if opts.DryRun {
		drifted, driftReason, warnings, rerr := applyRecord(peekState)
		if rerr != nil {
			return nil, rerr
		}
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     peekPath,
			DriftDetected:    drifted,
			DriftReason:      driftReason,
			NextRequiredStep: nextRequiredStepForState(peekState, cfg),
			State:            peekState,
			Warnings:         warnings,
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}
	drifted, driftReason, warnings, rerr := applyRecord(state)
	if rerr != nil {
		if drifted && state.Phase == WorkflowPhaseS6 {
			_ = writeWorkflowInRoot(resolvedBase, loc, fileName, state)
		}
		return nil, rerr
	}
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		DriftDetected:    drifted,
		DriftReason:      driftReason,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         warnings,
	}, nil
}

// RemoveWorkflowTask removes a task ONLY in S1 (pre-confirm) or S8B when
// !OwnerConfirmed && Status != TaskFailed (Defense #1). Locked removals fail
// closed with workflow_task_locked unless overridden via owner-terminal
// allow-once --action workflow-override.
func RemoveWorkflowTask(ctx context.Context, repoRoot string, opts RemoveTaskOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot remove workflow task in excluded repository (projectless.exclude_paths)")
	}
	taskID := strings.ToLower(strings.TrimSpace(opts.TaskID))
	reason := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(opts.Reason)), maxWorkflowReasonRunes)
	if reason == "" {
		return nil, newReceiptError("workflow task removal requires a non-empty --reason")
	}
	if utf8.RuneCountInString(reason) > maxWorkflowReasonRunes {
		return nil, newReceiptError("workflow task removal reason exceeds maximum length")
	}
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	if opts.DryRun {
		state, fullPath, found, rerr := workflowStorePeekState(loc, fileName)
		if rerr != nil {
			return nil, rerr
		}
		if !found {
			return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
		}
		idx := -1
		for i := range state.Tasks {
			if state.Tasks[i].ID == taskID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, newReceiptError("workflow task %q not found", prescreens.RedactSecretsInText(taskID))
		}
		task := state.Tasks[idx]
		locked := task.OwnerConfirmed ||
			(state.Phase == WorkflowPhaseS1 && task.Status == TaskStatusFailed) ||
			(state.Phase == WorkflowPhaseS8B && task.Status != TaskStatusClean) ||
			(state.Phase != WorkflowPhaseS1 && state.Phase != WorkflowPhaseS8B)
		warnings := []string{}
		if locked {
			valid, peekErr := peekAllowOnceValid(ctx, loc, AllowActionWorkflowOverride, nowFn)
			if peekErr != nil {
				return nil, peekErr
			}
			if !valid {
				return nil, newWorkflowError(
					ErrCodeWorkflowTaskLocked,
					"task %q is locked (phase=%s, owner_confirmed=%v, status=%s); owner must grant 'stewardkit hooks allow-once --action workflow-override --reason \"<why>\"' in terminal",
					prescreens.RedactSecretsInText(task.ID),
					state.Phase,
					task.OwnerConfirmed,
					task.Status,
				)
			}
			warnings = append(warnings, "workflow-override allow-once matched (dry-run; token not consumed)")
		}
		state.Tasks = append(state.Tasks[:idx], state.Tasks[idx+1:]...)
		appendWorkflowHistory(state, state.Phase, state.Phase, "task_removed", task.ID+": "+reason, state.BoundHeadSHA, state.BoundNonExemptTreeHash, nowFn())
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           true,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     fullPath,
			NextRequiredStep: nextRequiredStepForState(state, cfg),
			State:            state,
			Warnings:         warnings,
		}, nil
	}

	wfRoot, wfAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	fullPath := filepath.Join(wfAbs, fileName)
	state, found, err := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists for %q; run 'stewardkit workflow init'", sanitizeSpecInline(branch))
	}

	idx := -1
	for i := range state.Tasks {
		if state.Tasks[i].ID == taskID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, newReceiptError("workflow task %q not found", prescreens.RedactSecretsInText(taskID))
	}
	task := state.Tasks[idx]

	locked := task.OwnerConfirmed ||
		(state.Phase == WorkflowPhaseS1 && task.Status == TaskStatusFailed) ||
		(state.Phase == WorkflowPhaseS8B && task.Status != TaskStatusClean) ||
		(state.Phase != WorkflowPhaseS1 && state.Phase != WorkflowPhaseS8B)
	warnings := []string{}
	if locked {
		allowRes, allowErr := ConsumeAllowOnce(ctx, repoRoot, AllowActionWorkflowOverride, AllowOnceOptions{
			HomeDir:  opts.HomeDir,
			Config:   cfg,
			Env:      opts.Env,
			Platform: opts.Platform,
			Now:      opts.Now,
		})
		if allowErr != nil {
			return nil, allowErr
		}
		if allowRes == nil || !allowRes.Consumed {
			return nil, newWorkflowError(
				ErrCodeWorkflowTaskLocked,
				"task %q is locked (phase=%s, owner_confirmed=%v, status=%s); owner must grant 'stewardkit hooks allow-once --action workflow-override --reason \"<why>\"' in terminal",
				prescreens.RedactSecretsInText(task.ID),
				state.Phase,
				task.OwnerConfirmed,
				task.Status,
			)
		}
		warnings = append(warnings, "removed locked workflow task via owner-granted allow-once (workflow-override)")
	}

	state.Tasks = append(state.Tasks[:idx], state.Tasks[idx+1:]...)
	appendWorkflowHistory(state, state.Phase, state.Phase, "task_removed", task.ID+": "+reason, state.BoundHeadSHA, state.BoundNonExemptTreeHash, nowFn())
	if err := writeWorkflowInRoot(resolvedBase, loc, fileName, state); err != nil {
		return nil, err
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           false,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
		State:            state,
		Warnings:         warnings,
	}, nil
}

// ResetBranchWorkflow removes the external branch workflow state file.
// Owner-terminal-only (blocked unconditionally for agents in hooks guard).
func ResetBranchWorkflow(ctx context.Context, repoRoot string, opts ResetWorkflowOptions) (*WorkflowMutationResult, error) {
	ctx, cfg, excluded, loc, storeRepo, _, nowFn, err := prepareWorkflowContext(ctx, repoRoot, opts.WorkflowOptions, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return nil, newReceiptError("cannot reset workflow in excluded repository (projectless.exclude_paths)")
	}
	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		return nil, newReceiptError("workflow reset requires a non-empty --reason")
	}
	branch, branchKey, err := resolveWorkflowBranch(ctx, storeRepo, opts.Branch)
	if err != nil {
		return nil, err
	}
	fileName := branchKey + ".json"

	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil {
		return nil, err
	}
	fullPath := filepath.Join(wfAbs, fileName)
	if !exists {
		return &WorkflowMutationResult{
			OK:               true,
			Mode:             cfg.Mode,
			DryRun:           opts.DryRun,
			Branch:           branch,
			BranchKey:        branchKey,
			WorkflowPath:     fullPath,
			NextRequiredStep: nextRequiredStepForState(nil, cfg),
			Warnings:         []string{},
		}, nil
	}
	defer wfRoot.Close()

	if !opts.DryRun {
		unlock, lerr := acquireStoreLockWithOptions(
			ctx,
			wfRoot,
			wfAbs,
			workflowLockFileName,
			"branch workflow lock",
			nowFn,
			allowOnceLockTimeout,
			func(err error) bool { return isTransientWindowsLockErr(runtime.GOOS, err) },
		)
		if lerr != nil {
			return nil, lerr
		}
		defer unlock()
		if _, rmErr := removeRegularFileInOpenRoot(wfRoot, fileName, fullPath, "branch workflow"); rmErr != nil {
			return nil, rmErr
		}
	}
	return &WorkflowMutationResult{
		OK:               true,
		Mode:             cfg.Mode,
		DryRun:           opts.DryRun,
		Branch:           branch,
		BranchKey:        branchKey,
		WorkflowPath:     fullPath,
		NextRequiredStep: nextRequiredStepForState(nil, cfg),
		Warnings:         []string{},
	}, nil
}

// SyncWorkflowAfterSpecSave updates an existing branch workflow after `spec save`
// completes (sets LastSpecRevision and advances S3/S7B -> S4 when owner check-in
// is not required and revision satisfies RequiredSpecRevision). No-op if no
// workflow exists for branch or mode == ModeExcluded.
func SyncWorkflowAfterSpecSave(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch string,
	revision int,
	ownerCheckinRequired bool,
	opts config.ResolveOptions,
	nowFn func() time.Time,
) error {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return nil
	}
	mode := config.ModeGlobal
	if cfg != nil && cfg.Mode != "" {
		mode = cfg.Mode
	}
	branchKey, err := SpecBranchKey(branch)
	if err != nil {
		return nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, opts)
	if err != nil {
		return err
	}
	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil || !exists {
		return err
	}
	fileName := branchKey + ".json"
	fullPath := filepath.Join(wfAbs, fileName)
	_, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, fullPath)
	_ = wfRoot.Close()
	if readErr != nil || !found {
		return readErr
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	lRoot, lAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return err
	}
	defer unlock()

	state, found, err := readWorkflowInOpenRoot(lRoot, fileName, filepath.Join(lAbs, fileName))
	if err != nil || !found {
		return err
	}
	if revision > state.LastSpecRevision {
		state.LastSpecRevision = revision
	}
	now := nowFn().UTC()
	wf := cfg.EffectiveWorkflow()
	needOwnerCheckin := ownerCheckinRequired && wf.PlanConfirmation != "off"
	if (state.Phase == WorkflowPhaseS3 || state.Phase == WorkflowPhaseS7B) &&
		state.PlanMode == PlanModeDetailed &&
		!needOwnerCheckin &&
		(state.RequiredSpecRevision == 0 || state.LastSpecRevision >= state.RequiredSpecRevision) {
		applyWorkflowTransition(
			state,
			WorkflowPhaseS4,
			"spec_saved",
			fmt.Sprintf("architect spec v%d saved", revision),
			state.BoundHeadSHA,
			state.BoundNonExemptTreeHash,
			state.BoundZeroChangeExit,
			false,
			"",
			revision,
			now,
			cfg,
		)
	} else if needOwnerCheckin && (state.Phase == WorkflowPhaseS3 || state.Phase == WorkflowPhaseS7B) {
		state.PlanConfirmPending = true
		appendWorkflowHistory(state, state.Phase, state.Phase, "spec_saved_checkin_required", fmt.Sprintf("architect spec v%d requires owner check-in", revision), state.BoundHeadSHA, state.BoundNonExemptTreeHash, now)
	} else {
		if wf.PlanConfirmation == "off" && (state.Phase == WorkflowPhaseS3 || state.Phase == WorkflowPhaseS7B) {
			state.PlanConfirmPending = false
		}
		appendWorkflowHistory(state, state.Phase, state.Phase, "spec_saved", fmt.Sprintf("architect spec v%d saved", revision), state.BoundHeadSHA, state.BoundNonExemptTreeHash, now)
	}
	return writeWorkflowInRoot(resolvedBase, loc, fileName, state)
}

// MarkWorkflowSweptClean transitions an active branch workflow in S7 (or S6
// when zeroChangeExit is true) to S8 (or S9/S10 if no pending in_loop/post_loop
// tasks exist) after sweep-verify clears with OK=true. No-op when absent or
// ModeExcluded.
func MarkWorkflowSweptClean(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch, baseRef, headSHA, treeHash string,
	zeroChangeExit bool,
	opts config.ResolveOptions,
	nowFn func() time.Time,
) error {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return nil
	}
	mode := config.ModeGlobal
	if cfg != nil && cfg.Mode != "" {
		mode = cfg.Mode
	}
	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, mode, opts)
	if err != nil {
		return err
	}
	if strings.TrimSpace(branch) == "" {
		b, _, berr := resolveWorkflowBranch(ctx, storeRepo, "")
		if berr != nil {
			if isWorkflowErrCode(berr, ErrCodeWorkflowDetachedHead) {
				return nil
			}
			if ctx.Err() != nil || errors.Is(berr, exec.ErrNotFound) || errors.Is(berr, gitutil.ErrOutputTooLarge) || gitutil.FindGitRootPureFS(storeRepo) != "" {
				return berr
			}
			return nil
		}
		branch = b
	}
	branchKey, err := SpecBranchKey(branch)
	if err != nil {
		return nil
	}
	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil || !exists {
		return err
	}
	phaseEligible := func(phase string) bool {
		return phase == WorkflowPhaseS7 || (zeroChangeExit && phase == WorkflowPhaseS6)
	}
	fileName := branchKey + ".json"
	peekState, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, filepath.Join(wfAbs, fileName))
	_ = wfRoot.Close()
	if readErr != nil || !found || !phaseEligible(peekState.Phase) {
		return readErr
	}
	if strings.TrimSpace(baseRef) != "" && peekState.BaseRef != "" {
		if verr := assertWorkflowBaseRefMatches(ctx, storeRepo, peekState.BaseRef, baseRef, opts.Platform); verr != nil {
			return verr
		}
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	lRoot, lAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return err
	}
	defer unlock()

	state, found, err := readWorkflowInOpenRoot(lRoot, fileName, filepath.Join(lAbs, fileName))
	if err != nil || !found {
		return err
	}
	if !phaseEligible(state.Phase) {
		return nil
	}
	now := nowFn().UTC()
	if state.Phase == WorkflowPhaseS6 && zeroChangeExit {
		resetStaleInLoopTasks(state.Tasks, treeHash, true)
		resetPostLoopTasks(state.Tasks)
	}
	state.CommitStatus = CommitStatusSweptClean
	state.BoundHeadSHA = headSHA
	state.BoundNonExemptTreeHash = treeHash
	state.BoundZeroChangeExit = zeroChangeExit
	state.ImplementationLocked = true

	target := WorkflowPhaseS8
	if allInLoopTasksCleanForTree(state.Tasks, treeHash, true) {
		if hasPendingSlotTasks(state.Tasks, TaskSlotPostLoop) {
			target = WorkflowPhaseS9
		} else {
			target = WorkflowPhaseS10
		}
	}
	applyWorkflowTransition(state, target, "sweep_verify_ok", "sweep-verify cleared cleanly", headSHA, treeHash, zeroChangeExit, false, "", 0, now, cfg)
	return writeWorkflowInRoot(resolvedBase, loc, fileName, state)
}

// MarkWorkflowTriageFindings transitions an active branch workflow in S7 to S7A,
// evaluates deterministic S7A -> S7B Architect triggers, and locks
// implementation when triage records >0 findings. No-op when absent or ModeExcluded.
func MarkWorkflowTriageFindings(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch, baseRef, headSHA, treeHash string,
	findings int,
	architectRequired bool,
	opts config.ResolveOptions,
	nowFn func() time.Time,
) error {
	if findings <= 0 || (cfg != nil && cfg.Mode == config.ModeExcluded) {
		return nil
	}
	mode := config.ModeGlobal
	if cfg != nil && cfg.Mode != "" {
		mode = cfg.Mode
	}
	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, mode, opts)
	if err != nil {
		return err
	}
	if strings.TrimSpace(branch) == "" {
		b, _, berr := resolveWorkflowBranch(ctx, storeRepo, "")
		if berr != nil {
			if isWorkflowErrCode(berr, ErrCodeWorkflowDetachedHead) {
				return nil
			}
			if ctx.Err() != nil || errors.Is(berr, exec.ErrNotFound) || errors.Is(berr, gitutil.ErrOutputTooLarge) || gitutil.FindGitRootPureFS(storeRepo) != "" {
				return berr
			}
			return nil
		}
		branch = b
	}
	branchKey, err := SpecBranchKey(branch)
	if err != nil {
		return nil
	}
	wfRoot, wfAbs, exists, err := openWorkflowStore(loc)
	if err != nil || !exists {
		return err
	}
	fileName := branchKey + ".json"
	peekState, found, readErr := readWorkflowInOpenRoot(wfRoot, fileName, filepath.Join(wfAbs, fileName))
	_ = wfRoot.Close()
	if readErr != nil || !found || (peekState.Phase != WorkflowPhaseS7 && peekState.Phase != WorkflowPhaseS7A) {
		return readErr
	}
	if strings.TrimSpace(baseRef) != "" && peekState.BaseRef != "" {
		if verr := assertWorkflowBaseRefMatches(ctx, storeRepo, peekState.BaseRef, baseRef, opts.Platform); verr != nil {
			return verr
		}
	}
	ev := loadWorkflowArchitectTriggerEvidence(loc, treeHash)
	if findings > ev.TriageFindings {
		ev.TriageFindings = findings
	}
	ev.HasNonCleanFindings = true
	if architectRequired {
		ev.TriageArchitectFlag = true
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	lRoot, lAbs, resolvedBase, unlock, err := lockWorkflowStore(ctx, loc, nowFn)
	if err != nil {
		return err
	}
	defer unlock()

	state, found, err := readWorkflowInOpenRoot(lRoot, fileName, filepath.Join(lAbs, fileName))
	if err != nil || !found {
		return err
	}
	reason := fmt.Sprintf("triage recorded %d finding(s)", findings)
	switch state.Phase {
	case WorkflowPhaseS7:
		req, trigReason := EvaluateDeterministicS7ATrigger(state, ev, reason, architectRequired, cfg)
		applyWorkflowTransition(
			state,
			WorkflowPhaseS7A,
			"triage_findings",
			reason,
			headSHA,
			treeHash,
			false,
			req,
			trigReason,
			0,
			nowFn().UTC(),
			cfg,
		)
		return writeWorkflowInRoot(resolvedBase, loc, fileName, state)
	case WorkflowPhaseS7A:
		req, trigReason := EvaluateDeterministicS7ATrigger(state, ev, reason, architectRequired, cfg)
		if !req {
			return nil
		}
		newlyTriggered := !state.ArchitectRequired
		if newlyTriggered || (strings.TrimSpace(state.ArchitectTriggerReason) == "" && strings.TrimSpace(trigReason) != "") {
			state.ArchitectRequired = true
			if strings.TrimSpace(trigReason) != "" && (newlyTriggered || strings.TrimSpace(state.ArchitectTriggerReason) == "") {
				state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(trigReason), maxWorkflowReasonRunes)
			}
			appendWorkflowHistory(state, WorkflowPhaseS7A, WorkflowPhaseS7A, "triage_findings", reason, headSHA, treeHash, nowFn().UTC())
			return writeWorkflowInRoot(resolvedBase, loc, fileName, state)
		}
		return nil
	}
	return nil
}
