package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/checks"
	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
	"github.com/mitchell-abbott/stewardkit/internal/skills"
	"github.com/mitchell-abbott/stewardkit/internal/sweepreceipt"
)

const (
	workflowPlanConfirmStopFileName = "plan_confirm_stop.json"
	maxWorkflowHookReadBytes        = 256 << 10 // 256 KiB, matching sweepreceipt.maxWorkflowBytes
)

// workflowPlanConfirmStopMarker records the latest lead Stop yield so that
// same-turn `stewardkit workflow confirm` is blocked on Stop-capable harnesses
// until the coordinator actually yields its turn to the user.
type workflowPlanConfirmStopMarker struct {
	BranchKey  string `json:"branch_key"`
	PlanSHA256 string `json:"plan_sha256,omitempty"`
	StoppedAt  string `json:"stopped_at"`
}

// isStewardkitWorkflowTamper unconditionally blocks `stewardkit workflow reset`
// for all agent sessions (zero allow-once bypass; owner-terminal-only).
func isStewardkitWorkflowTamper(parsed parsedStewardkitCmd) (bool, string) {
	if parsed.help || len(parsed.positionals) < 2 {
		return false, ""
	}
	if strings.EqualFold(parsed.positionals[0], "workflow") && strings.EqualFold(parsed.positionals[1], "reset") {
		return true, "resetting branch workflow state via 'stewardkit workflow reset' is forbidden for agent sessions (owner-terminal-only policy)"
	}
	return false, ""
}

// classifyStewardkitWorkflow classifies `stewardkit workflow` commands.
// All workflow subcommands except `reset` (blocked unconditionally by
// isStewardkitWorkflowTamper) operate on the external zero-footprint workflow
// store, so Lead may run them cleanly (matching `spec`).
func classifyStewardkitWorkflow(parsed parsedStewardkitCmd, _ *config.Config, _ GuardOptions) stewardkitClassification {
	var cls stewardkitClassification
	cls.addConditionalTarget(parsed.homeFlag)
	return cls
}

func hasStewardkitRemoveConfigFlag(rawArgs []string) bool {
	removeConfig := false
	for i := 0; i < len(rawArgs); i++ {
		tok := rawArgs[i]
		if tok == "--" {
			break
		}
		lower := strings.ToLower(tok)
		if lower == "--remove-config" {
			removeConfig = true
			continue
		}
		if rawName, val, hasEq := strings.Cut(tok, "="); hasEq && strings.EqualFold(rawName, "--remove-config") {
			removeConfig = parseStewardkitBoolFlagVal(val)
			continue
		}
		if stewardkitValueFlags[tok] || (strings.HasPrefix(tok, "--") && stewardkitValueFlags[lower]) {
			if i+1 < len(rawArgs) {
				i++
			}
		}
	}
	return removeConfig
}

// checkStewardkitInitAntiTamper unconditionally blocks:
//   - `stewardkit uninstall-repo --remove-config` (truthy forms, unless --dry-run or --help);
//   - `stewardkit init` whenever `.stewardkit.toml` ALREADY exists on disk in the
//     resolved target repo root (even with --force/--profile, unless --detect,
//     --dry-run, or --help), using pure-FS os.Lstat (failing closed on existing
//     regular files, symlinks, or non-ENOENT errors).
//
// First-time `stewardkit init` when `.stewardkit.toml` does NOT exist yet is allowed.
func checkStewardkitInitAntiTamper(
	shellCmds []parsedShellCmd,
	resolvedRoot, effectiveCwd, tildeHome string,
	cfg *config.Config,
	event string,
	opts GuardOptions,
) *GuardDecision {
	mode := config.ModeProject
	if cfg != nil && cfg.Mode != "" {
		mode = cfg.Mode
	}
	for _, sc := range shellCmds {
		if sc.bin != "stewardkit" {
			continue
		}
		parsed := parseStewardkitCommand(sc.rawArgs)
		if parsed.help || parsed.dryRun || len(parsed.positionals) == 0 {
			continue
		}
		switch strings.ToLower(parsed.positionals[0]) {
		case "uninstall-repo":
			if hasStewardkitRemoveConfigFlag(sc.rawArgs) {
				return denyGuardDecision(
					mode,
					event,
					"git_hook_bypass",
					fmt.Sprintf(
						"removing %q via 'stewardkit uninstall-repo --remove-config' is forbidden for agent sessions (owner-terminal-only policy; omit '--remove-config' or use read-only '--dry-run')",
						prescreens.RedactSecretsInText(config.ConfigFilename),
					),
				)
			}
			continue
		case "init":
			if parsed.detect {
				continue
			}
		default:
			continue
		}
		repoArg := stewardkitPositionalRepo(parsed, 1)
		targetRoot := resolveStewardkitBaseDir(resolvedRoot, effectiveCwd, repoArg, tildeHome, opts.Platform)
		if strings.TrimSpace(targetRoot) == "" {
			return denyGuardDecision(
				mode,
				event,
				"git_hook_bypass",
				"cannot resolve target repository root before 'stewardkit init'; failing closed under config anti-tamper policy",
			)
		}
		cand := filepath.Join(targetRoot, config.ConfigFilename)
		if _, err := os.Lstat(cand); err == nil {
			return denyGuardDecision(
				mode,
				event,
				"git_hook_bypass",
				fmt.Sprintf("re-initializing existing %q via 'stewardkit init' is forbidden for agent sessions (owner-terminal-only policy; use additive 'stewardkit sync --backfill-config' or read-only '--detect'/'--dry-run')", prescreens.RedactSecretsInText(config.ConfigFilename)),
			)
		} else if !errors.Is(err, os.ErrNotExist) {
			return denyGuardDecision(
				mode,
				event,
				"git_hook_bypass",
				fmt.Sprintf("cannot verify absence of %q before 'stewardkit init' (%s); failing closed under config anti-tamper policy", prescreens.RedactSecretsInText(config.ConfigFilename), prescreens.RedactSecretsInText(err.Error())),
			)
		}
	}
	return nil
}

func resolveWorkflowStoreLocationPureFS(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
) (stateBase string, segments []string, wfDir string, ok bool) {
	if resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return "", nil, "", false
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	storeRepo := resolvedRoot
	if cfg.Mode == config.ModeGlobal {
		if gitRoot := gitutil.FindGitRootPureFS(resolvedRoot); gitRoot != "" {
			storeRepo = gitRoot
		}
	}
	repoDir, err := config.ExternalStateDir(storeRepo, resolveOpts)
	if err != nil || strings.TrimSpace(repoDir) == "" {
		return "", nil, "", false
	}
	// ExternalStateDir returns <stateBase>/stewardkit/repos/<repo-id>.
	repoID := filepath.Base(repoDir)
	if repoID == "" || repoID == "." || repoID == string(os.PathSeparator) {
		return "", nil, "", false
	}
	stateBase = filepath.Dir(filepath.Dir(filepath.Dir(repoDir)))
	segments = []string{"stewardkit", "repos", repoID, "workflow"}
	wfDir = fsutil.JoinPreservingRawSegments(repoDir, []string{"workflow"})
	return stateBase, segments, wfDir, true
}

func readWorkflowStatePureFS(
	resolvedRoot, branch string,
	cfg *config.Config,
	opts GuardOptions,
) (state *sweepreceipt.BranchWorkflowState, found bool, err error) {
	if strings.TrimSpace(branch) == "" || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, false, nil
	}
	branchKey, kerr := sweepreceipt.SpecBranchKey(branch)
	if kerr != nil {
		return nil, false, nil
	}
	stateBase, segments, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok {
		return nil, false, nil
	}
	wfRoot, wfAbs, err := fsutil.OpenVerifiedSegmentsInRoot(stateBase, segments)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer wfRoot.Close()

	fileName := branchKey + ".json"
	fullPath := filepath.Join(wfAbs, fileName)
	raw, rerr := fsutil.ReadRegularUTF8InOpenRoot(wfRoot, fileName, fullPath, maxWorkflowHookReadBytes)
	if rerr != nil {
		if errors.Is(rerr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, rerr
	}
	var st sweepreceipt.BranchWorkflowState
	if jerr := json.Unmarshal([]byte(raw), &st); jerr != nil {
		return nil, false, jerr
	}
	if st.Tasks == nil {
		st.Tasks = []sweepreceipt.WorkflowTask{}
	}
	if st.History == nil {
		st.History = []sweepreceipt.WorkflowTransitionEntry{}
	}
	if verr := sweepreceipt.ValidateBranchWorkflowState(&st); verr != nil {
		return nil, false, verr
	}
	return &st, true, nil
}

func workflowConfirmStopMarkerPath(branchKey string) string {
	return "stop_" + branchKey + "_" + workflowPlanConfirmStopFileName
}

func readWorkflowConfirmStopMarkerPureFS(
	resolvedRoot, branchKey string,
	cfg *config.Config,
	opts GuardOptions,
) (*workflowPlanConfirmStopMarker, bool) {
	stateBase, segments, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok || branchKey == "" {
		return nil, false
	}
	wfRoot, wfAbs, err := fsutil.OpenVerifiedSegmentsInRoot(stateBase, segments)
	if err != nil {
		return nil, false
	}
	defer wfRoot.Close()

	fileName := workflowConfirmStopMarkerPath(branchKey)
	raw, rerr := fsutil.ReadRegularUTF8InOpenRoot(wfRoot, fileName, filepath.Join(wfAbs, fileName), 16<<10)
	if rerr != nil {
		return nil, false
	}
	var m workflowPlanConfirmStopMarker
	if jerr := json.Unmarshal([]byte(raw), &m); jerr != nil {
		return nil, false
	}
	return &m, true
}

// syncWorkflowPlanConfirmStopLatch records that the lead yielded its turn on a
// Stop-capable harness while PlanConfirmPending was active, allowing the next
// turn's `stewardkit workflow confirm` to proceed without same-turn self-confirm.
func syncWorkflowPlanConfirmStopLatch(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	effectiveFormat string,
	leadStopAllowed bool,
) {
	if !leadStopAllowed || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" || wf.PlanConfirmation == "off" {
		return
	}
	if !IsLeadStopCapableFormat(effectiveFormat) {
		return
	}
	_, branch := resolveBranchPureFS(resolvedRoot)
	if branch == "" {
		return
	}
	branchKey, err := sweepreceipt.SpecBranchKey(branch)
	if err != nil {
		return
	}
	state, found, rerr := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if rerr != nil || !found || !state.PlanConfirmPending {
		return
	}
	stateBase, segments, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok {
		return
	}
	resolvedBase, err := fsutil.ValidateDirPathNoSymlinkLeaf(stateBase)
	if err != nil {
		return
	}
	wfRoot, _, err := fsutil.EnsureVerifiedSegmentsInRoot(resolvedBase, segments, 0o700)
	if err != nil {
		return
	}
	defer wfRoot.Close()
	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	marker := workflowPlanConfirmStopMarker{
		BranchKey:  branchKey,
		PlanSHA256: state.PlanSHA256,
		StoppedAt:  now.Format(time.RFC3339Nano),
	}
	payload, merr := prescreens.MarshalJSONNoEscape(marker)
	if merr != nil {
		return
	}
	if len(payload) == 0 || payload[len(payload)-1] != '\n' {
		payload = append(payload, '\n')
	}
	relPath := path.Join(segments[0], segments[1], segments[2], segments[3], workflowConfirmStopMarkerPath(branchKey))
	_ = fsutil.WriteFileAtomicInRoot(resolvedBase, relPath, payload, 0o600)
}

func checkWorkflowConfirmStopLatch(
	shellCmds []parsedShellCmd,
	resolvedRoot string,
	cfg *config.Config,
	event, effectiveFormat string,
	opts GuardOptions,
) *GuardDecision {
	if !IsLeadStopCapableFormat(effectiveFormat) {
		return nil
	}
	if cfg == nil || cfg.Mode == config.ModeExcluded || resolvedRoot == "" {
		return nil
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" || wf.PlanConfirmation == "off" {
		return nil
	}
	for _, sc := range shellCmds {
		if sc.bin != "stewardkit" {
			continue
		}
		parsed := parseStewardkitCommand(sc.rawArgs)
		if parsed.help || parsed.dryRun || len(parsed.positionals) < 2 {
			continue
		}
		if !strings.EqualFold(parsed.positionals[0], "workflow") || !strings.EqualFold(parsed.positionals[1], "confirm") {
			continue
		}
		branch := strings.TrimSpace(extractStewardkitBranchFlag(sc.rawArgs))
		if branch == "" {
			_, branch = resolveBranchPureFS(resolvedRoot)
		}
		if branch == "" {
			continue
		}
		state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
		if err != nil {
			return denyGuardDecision(
				cfg.Mode,
				event,
				"workflow_plan_confirm_pending",
				fmt.Sprintf("unable to inspect workflow state for %q before 'stewardkit workflow confirm' (%s); failing closed", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error())),
			)
		}
		if !found || !state.PlanConfirmPending {
			continue
		}
		branchKey, kerr := sweepreceipt.SpecBranchKey(branch)
		if kerr != nil {
			continue
		}
		if marker, ok := readWorkflowConfirmStopMarkerPureFS(resolvedRoot, branchKey, cfg, opts); ok {
			stoppedAt, sErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(marker.StoppedAt))
			updatedAt, uErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(state.UpdatedAt))
			if sErr == nil && uErr == nil && !stoppedAt.Before(updatedAt) && marker.PlanSHA256 == state.PlanSHA256 {
				continue
			}
		}
		return denyGuardDecision(
			cfg.Mode,
			event,
			"workflow_plan_confirm_pending",
			fmt.Sprintf(
				"same-turn 'stewardkit workflow confirm' blocked on branch %q while plan_confirm_pending=true: present the workflow plan and end your turn (Stop event) so the owner can review before confirming, or have the owner run 'stewardkit workflow confirm --owner-approved' in their terminal",
				prescreens.RedactSecretsInText(branch),
			),
		)
	}
	return nil
}

func extractStewardkitBranchFlag(rawArgs []string) string {
	for i := 0; i < len(rawArgs); i++ {
		tok := rawArgs[i]
		if tok == "--" {
			break
		}
		if strings.EqualFold(tok, "--branch") {
			if i+1 < len(rawArgs) {
				return strings.TrimSpace(rawArgs[i+1])
			}
			return ""
		}
		if rawName, val, hasEq := strings.Cut(tok, "="); hasEq && strings.EqualFold(rawName, "--branch") {
			return strings.TrimSpace(val)
		}
		if stewardkitValueFlags[tok] || (strings.HasPrefix(tok, "--") && stewardkitValueFlags[strings.ToLower(tok)]) {
			if i+1 < len(rawArgs) {
				i++
			}
		}
	}
	return ""
}

func isWorkflowExemptRelPath(rel string, cfg *config.Config, caseInsensitive bool, platform string) bool {
	if cfg == nil || cfg.Mode != config.ModeProject {
		return false
	}
	raw := strings.TrimSpace(rel)
	if raw == "" || strings.ContainsRune(raw, 0) || strings.HasPrefix(raw, "/") ||
		(isWinPlatform(platform) && (strings.HasPrefix(raw, `\`) || (len(raw) >= 2 && raw[1] == ':'))) {
		return false
	}
	cleaned := strings.Trim(strings.TrimPrefix(path.Clean(normalizeConfigRelPath(raw, platform)), "./"), "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	base := path.Base(cleaned)
	if strings.EqualFold(base, config.ConfigFilename) || strings.EqualFold(base, config.LocalConfigFilename) {
		return false
	}
	for _, ex := range cfg.Bar.ExemptReviewFiles {
		if pathMatchesProtectedEntry(cleaned, ex, caseInsensitive, platform) {
			return true
		}
	}
	return false
}

func hasNonExemptWorkflowRepoPaths(insideRepoPaths []string, cfg *config.Config, caseInsensitive bool, platform string) bool {
	for _, rel := range insideRepoPaths {
		if !isWorkflowExemptRelPath(rel, cfg, caseInsensitive, platform) {
			return true
		}
	}
	return false
}

type workflowGitMutationClass struct {
	hasStage       bool
	hasCommit      bool
	hasTreeMutator bool
}

func classifyWorkflowGitMutations(shellCmds []parsedShellCmd) workflowGitMutationClass {
	var out workflowGitMutationClass
	for _, sc := range shellCmds {
		if sc.bin != "git" {
			continue
		}
		if isMutatingGitSubcommand(sc.gitSub, sc.gitArgs) {
			switch strings.ToLower(strings.TrimSpace(sc.gitSub)) {
			case "push", "fetch", "pull", "switch", "checkout", "branch", "tag", "stash", "worktree", "merge", "cherry-pick", "rebase":
				continue
			case "add", "stage":
				out.hasStage = true
			case "commit":
				out.hasCommit = true
			default:
				out.hasTreeMutator = true
			}
		}
	}
	return out
}

func hasFailedInLoopTaskHook(tasks []sweepreceipt.WorkflowTask) bool {
	for _, t := range tasks {
		if t.Slot == sweepreceipt.TaskSlotInLoop && t.Status == sweepreceipt.TaskStatusFailed {
			return true
		}
	}
	return false
}

func joinWorkflowAdvisories(parts ...string) string {
	var out []string
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, "\n")
}

func formatWorkflowOverrideHint(resolvedRoot string) string {
	return formatAllowOnceCmd(resolvedRoot, sweepreceipt.AllowActionWorkflowOverride)
}

func evaluateWorkflowStateForAction(
	resolvedRoot, branch string,
	cfg *config.Config,
	opts GuardOptions,
	isCodingAction bool,
	isCommitAction bool,
	isStageAction bool,
	s10ExemptGitOnly bool,
) (reqAllow *requiredAllowOnce, advisory string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || resolvedRoot == "" {
		return nil, ""
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil, ""
	}
	if !isCodingAction && !isCommitAction && !isStageAction {
		return nil, ""
	}
	if strings.TrimSpace(branch) == "" {
		return evaluateWorkflowStateWithLoaded(resolvedRoot, branch, nil, false, nil, cfg, isCodingAction, isCommitAction, isStageAction, s10ExemptGitOnly)
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	return evaluateWorkflowStateWithLoaded(resolvedRoot, branch, state, found, err, cfg, isCodingAction, isCommitAction, isStageAction, s10ExemptGitOnly)
}

func evaluateWorkflowStateWithLoaded(
	resolvedRoot, branch string,
	state *sweepreceipt.BranchWorkflowState,
	found bool,
	err error,
	cfg *config.Config,
	isCodingAction bool,
	isCommitAction bool,
	isStageAction bool,
	s10ExemptGitOnly bool,
) (reqAllow *requiredAllowOnce, advisory string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || resolvedRoot == "" {
		return nil, ""
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil, ""
	}
	if !isCodingAction && !isCommitAction && !isStageAction {
		return nil, ""
	}

	enforce := wf.StateMachine == "enforce"
	blockOrWarn := func(rule, msg string) (*requiredAllowOnce, string) {
		if enforce {
			return &requiredAllowOnce{
				action: sweepreceipt.AllowActionWorkflowOverride,
				rule:   rule,
				reason: msg + fmt.Sprintf(" (owner-terminal override: '%s')", formatWorkflowOverrideHint(resolvedRoot)),
			}, ""
		}
		return nil, "Workflow advisory (" + rule + "): " + msg
	}

	if strings.TrimSpace(branch) == "" {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowDetachedHead,
			"HEAD is detached; create a feature branch with 'git switch -c <branch>' and run 'stewardkit workflow init --mode detailed|discovery'",
		)
	}
	if err != nil {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowPlanMissing,
			fmt.Sprintf("unable to read branch workflow state for %q (%s)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error())),
		)
	}
	safeBranch := prescreens.RedactSecretsInText(branch)
	if !found {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowPlanMissing,
			fmt.Sprintf("no branch workflow state found for %q; run 'stewardkit workflow init --mode detailed|discovery' first", safeBranch),
		)
	}

	// Defense #3: discovery mode blocks all coding/commit/stage actions until promoted to detailed.
	if state.PlanMode == sweepreceipt.PlanModeDiscovery && (isCodingAction || isCommitAction || isStageAction) {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowDiscoveryMode,
			fmt.Sprintf("branch %q is in plan_mode=discovery; promote via 'stewardkit workflow plan --mode detailed' before editing or committing code", safeBranch),
		)
	}

	// Exhaustive phase enforcement across all canonical phases (failing closed on S0 and unknown phases).
	switch state.Phase {
	case sweepreceipt.WorkflowPhaseS0:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowPlanMissing,
			fmt.Sprintf("branch %q is in S0 (SESSION_INIT); run 'stewardkit workflow init --mode detailed|discovery' before coding or committing", safeBranch),
		)
	case sweepreceipt.WorkflowPhaseS1:
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S1 awaiting owner plan confirmation; run 'stewardkit workflow confirm --owner-approved' and advance to S3/S4 before coding", safeBranch),
			)
		}
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowTransitionDenied,
			fmt.Sprintf("branch %q is still in S1 (WORKFLOW_PLANNING); advance to S3/S4 before coding or committing", safeBranch),
		)
	case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS9:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowTransitionDenied,
			fmt.Sprintf("branch %q is in %s; repo code edits, coding spawns, and mutating git commits are forbidden until advancing out of %s", safeBranch, state.Phase, state.Phase),
		)
	case sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowImplLocked,
			fmt.Sprintf("branch %q is in %s with implementation locked; complete %s and advance to S4 before coding", safeBranch, state.Phase, state.Phase),
		)
	case sweepreceipt.WorkflowPhaseS4:
		if state.ImplementationLocked {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q has implementation_locked=true in phase S4; unlock via S3 or S7A -> (S7B) -> S4 before coding, staging, or committing", safeBranch),
			)
		}
		if isCommitAction && wf.FixVerifyMode == "enforce" && (state.Round >= 2 || hasFailedInLoopTaskHook(state.Tasks)) {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S4 (round=%d) under workflow.fix_verify_mode=enforce; stage explicit fix paths, advance to S5 ('stewardkit workflow advance --to S5'), complete pre-commit fix-verify, and advance S5 -> S6 before committing", safeBranch, state.Round),
			)
		}
	case sweepreceipt.WorkflowPhaseS5:
		if isCodingAction || isCommitAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S5 (FIX_VERIFY); code edits, coding spawns, and commits are forbidden in S5 (only 'git add'/'git stage' before 'stewardkit sweep-stamp --pre-commit --pass fix-verify' is permitted; return S5 -> S4 for further edits or advance S5 -> S6 after clean fix-verify)", safeBranch),
			)
		}
	case sweepreceipt.WorkflowPhaseS6:
		// Checkpoint commit phase allows staging/committing; coding is explicitly blocked.
		if isCodingAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in S6 (CHECKPOINT_COMMIT); coding edits/spawns are forbidden — reopen via S7A -> S4 if fixes are needed", safeBranch),
			)
		}
	case sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS8B:
		if isCodingAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in %s (commit_status=%s); non-exempt coding edits/spawns are forbidden — reopen via S7A -> S4 if fixes are needed", safeBranch, state.Phase, state.CommitStatus),
			)
		}
		if isCommitAction || isStageAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in %s; non-exempt commits are forbidden outside S6 (CHECKPOINT_COMMIT)", safeBranch, state.Phase),
			)
		}
	case sweepreceipt.WorkflowPhaseS10:
		if isCodingAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in S10 (commit_status=%s); non-exempt coding edits/spawns are forbidden — reopen via S7A -> S4 if fixes are needed", safeBranch, state.CommitStatus),
			)
		}
		if (isCommitAction || isStageAction) && !s10ExemptGitOnly {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S10; only Project Mode git add/commit with non-empty bar.exempt_review_files is permitted (native pre-commit enforces exempt-only staged files — reopen via S7A -> S4 if fixes are needed)", safeBranch),
			)
		}
	default:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowTransitionDenied,
			fmt.Sprintf("branch %q is in unsupported workflow phase %q; inspect state via 'stewardkit workflow status'", safeBranch, prescreens.RedactSecretsInText(state.Phase)),
		)
	}

	// Generic ImplementationLocked defense on coding writes/spawns (and commits/staging outside S6, staging-only S5, or exempt-only S10).
	stageAllowedInS5 := isStageAction && !isCommitAction && state.Phase == sweepreceipt.WorkflowPhaseS5
	if state.ImplementationLocked && (isCodingAction || ((isCommitAction || isStageAction) && state.Phase != sweepreceipt.WorkflowPhaseS6 && !stageAllowedInS5 && !(state.Phase == sweepreceipt.WorkflowPhaseS10 && s10ExemptGitOnly))) {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowImplLocked,
			fmt.Sprintf("branch %q has implementation_locked=true in phase %s; unlock via S3 or S7A -> (S7B) -> S4", safeBranch, state.Phase),
		)
	}

	return nil, ""
}

func hasNonExemptStewardkitRepoWriteCmd(
	shellCmds []parsedShellCmd,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive bool,
) (sawStewardkitRepoWrite bool, nonExempt bool) {
	for _, sc := range shellCmds {
		if sc.bin != "stewardkit" {
			continue
		}
		cls := classifyStewardkitCommand(sc, cfg, opts)
		if !cls.repoWriting {
			continue
		}
		sawStewardkitRepoWrite = true
		if len(cls.writeTargets) == 0 {
			return true, true
		}
		for _, target := range cls.writeTargets {
			if !isWorkflowExemptRelPath(target, cfg, caseInsensitive, opts.Platform) {
				return true, true
			}
		}
	}
	return sawStewardkitRepoWrite, false
}

// checkPreToolUseWorkflowGate enforces S0-S10 workflow phase rules on file
// writes and shell commands inside EvaluateGuard.
func checkPreToolUseWorkflowGate(
	insideRepoPaths []string,
	shellCmds []parsedShellCmd,
	hasRepoWriteCmd bool,
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
) (reqs []requiredAllowOnce, advisory string) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, ""
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil, ""
	}
	hasNonExemptPaths := hasNonExemptWorkflowRepoPaths(insideRepoPaths, cfg, caseInsensitive, opts.Platform)
	gitMut := classifyWorkflowGitMutations(shellCmds)
	sawStewardkitRepoWrite, hasNonExemptStewardkitWrite := hasNonExemptStewardkitRepoWriteCmd(shellCmds, cfg, opts, caseInsensitive)
	exemptOnlyFallback := !sawStewardkitRepoWrite && hasRepoWriteCmd && len(insideRepoPaths) > 0 && !hasNonExemptPaths
	isCodingAction := hasNonExemptPaths || hasNonExemptStewardkitWrite || gitMut.hasTreeMutator || (!sawStewardkitRepoWrite && hasRepoWriteCmd && !exemptOnlyFallback)
	if !isCodingAction && !gitMut.hasCommit && !gitMut.hasStage {
		return nil, ""
	}
	s10ExemptGitOnly := cfg.Mode == config.ModeProject && len(cfg.Bar.ExemptReviewFiles) > 0 && !isCodingAction && (gitMut.hasStage || gitMut.hasCommit)

	gitRoot, branch := resolveBranchPureFS(resolvedRoot)
	if gitRoot == "" {
		return nil, ""
	}
	req, adv := evaluateWorkflowStateForAction(resolvedRoot, branch, cfg, opts, isCodingAction, gitMut.hasCommit, gitMut.hasStage, s10ExemptGitOnly)
	if req != nil {
		reqs = append(reqs, *req)
	}
	return reqs, adv
}

// isWorkflowMutatingDomain reports whether domain can mutate repository code,
// tests, prompts, or specialists and therefore must be gated by S0-S10 workflow
// phases. Returns true for all skills.DomainKindStack domains (including
// "testing" and "prompt-engineering"), "debugger", and "specialist-author", and
// false for "git-workflow", "documentation", and read-only domains.
func isWorkflowMutatingDomain(domain string) bool {
	dom := strings.ToLower(strings.TrimSpace(domain))
	if dom == "" {
		return false
	}
	switch dom {
	case "git-workflow", "documentation":
		return false
	case "debugger", "specialist-author":
		return true
	}
	if !skills.IsCanonicalDomain(dom) {
		return false
	}
	return skills.BlueprintForDomain(dom).Kind == skills.DomainKindStack
}

type workflowSpawnGateCache struct {
	resolvedRoot string
	cfg          *config.Config
	opts         GuardOptions
	active       bool
	loaded       bool
	gitRoot      string
	branch       string
	state        *sweepreceipt.BranchWorkflowState
	found        bool
	err          error
}

func newWorkflowSpawnGateCache(resolvedRoot string, cfg *config.Config, opts GuardOptions, nonGitGlobal bool) *workflowSpawnGateCache {
	active := !nonGitGlobal && resolvedRoot != "" && cfg != nil && cfg.Mode != config.ModeExcluded && cfg.EffectiveWorkflow().StateMachine != "off"
	return &workflowSpawnGateCache{
		resolvedRoot: resolvedRoot,
		cfg:          cfg,
		opts:         opts,
		active:       active,
	}
}

func (c *workflowSpawnGateCache) check(boundDomains []string) (req *requiredAllowOnce, advisory string) {
	if c == nil || !c.active {
		return nil, ""
	}
	hasMutatingDomain := false
	for _, dom := range boundDomains {
		if isWorkflowMutatingDomain(dom) {
			hasMutatingDomain = true
			break
		}
	}
	if !hasMutatingDomain {
		return nil, ""
	}
	if !c.loaded {
		c.loaded = true
		c.gitRoot, c.branch = resolveBranchPureFS(c.resolvedRoot)
		if c.gitRoot != "" && strings.TrimSpace(c.branch) != "" {
			c.state, c.found, c.err = readWorkflowStatePureFS(c.resolvedRoot, c.branch, c.cfg, c.opts)
		}
	}
	if c.gitRoot == "" {
		return nil, ""
	}
	return evaluateWorkflowStateWithLoaded(c.resolvedRoot, c.branch, c.state, c.found, c.err, c.cfg, true, false, false, false)
}

// checkPreToolUseWorkflowGateForSpawn enforces S0-S10 phase rules on subagent
// and /swarm launches targeting mutating domains.
func checkPreToolUseWorkflowGateForSpawn(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	nonGitGlobal bool,
	boundDomains []string,
) (req *requiredAllowOnce, advisory string) {
	return newWorkflowSpawnGateCache(resolvedRoot, cfg, opts, nonGitGlobal).check(boundDomains)
}

// checkPreToolUseWorkflowGateForMessage enforces S0-S10 phase rules on
// send_message/SendMessage dispatches targeting mutating domains.
func checkPreToolUseWorkflowGateForMessage(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	nonGitGlobal bool,
	boundDomains []string,
) (req *requiredAllowOnce, advisory string) {
	return newWorkflowSpawnGateCache(resolvedRoot, cfg, opts, nonGitGlobal).check(boundDomains)
}

func allPreLoopTasksClean(tasks []sweepreceipt.WorkflowTask) (bool, string) {
	for _, t := range tasks {
		if t.Slot != sweepreceipt.TaskSlotPreLoop {
			continue
		}
		if t.Status != sweepreceipt.TaskStatusClean {
			return false, fmt.Sprintf("pre_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status))
		}
	}
	return true, ""
}

func allInLoopTasksClean(tasks []sweepreceipt.WorkflowTask, liveTreeHash string) (bool, string) {
	for _, t := range tasks {
		if t.Slot != sweepreceipt.TaskSlotInLoop {
			continue
		}
		if t.Status != sweepreceipt.TaskStatusClean {
			return false, fmt.Sprintf("in_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status))
		}
		if liveTreeHash != "" && strings.TrimSpace(t.BoundTreeHash) != liveTreeHash {
			return false, fmt.Sprintf("in_loop task %q is missing or bound to stale tree hash", prescreens.RedactSecretsInText(t.ID))
		}
	}
	return true, ""
}

func allPostLoopTasksClean(tasks []sweepreceipt.WorkflowTask) (bool, string) {
	for _, t := range tasks {
		if t.Slot != sweepreceipt.TaskSlotPostLoop {
			continue
		}
		if t.Status != sweepreceipt.TaskStatusClean {
			return false, fmt.Sprintf("post_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status))
		}
	}
	return true, ""
}

// resolveWorkflowBaseRefFallback returns the validated workflow state BaseRef
// for branch when state_machine is active, or "" otherwise.
func resolveWorkflowBaseRefFallback(resolvedRoot, branch string, cfg *config.Config, opts GuardOptions) string {
	if cfg == nil || cfg.Mode == config.ModeExcluded || cfg.EffectiveWorkflow().StateMachine == "off" {
		return ""
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.EqualFold(branch, "HEAD") {
		return ""
	}
	wfState, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil || !found || wfState == nil {
		return ""
	}
	cand := strings.TrimSpace(wfState.BaseRef)
	if cand == "" {
		return ""
	}
	if err := sweepreceipt.ValidateWorkflowBaseRef(cand, branch, opts.Platform); err != nil {
		return ""
	}
	return cand
}

func prePushMetaKey(sha, effectiveBase string, caseInsensitive bool) string {
	base := strings.TrimSpace(effectiveBase)
	if caseInsensitive {
		base = strings.ToLower(base)
	}
	return strings.ToLower(strings.TrimSpace(sha)) + "\x00" + base
}

func lookupPrePushBranchMeta(metaBySHA map[string]prePushBranchMeta, sha, effectiveBase string, caseInsensitive bool) (prePushBranchMeta, bool) {
	if len(metaBySHA) == 0 {
		return prePushBranchMeta{}, false
	}
	if meta, ok := metaBySHA[prePushMetaKey(sha, effectiveBase, caseInsensitive)]; ok {
		return meta, true
	}
	meta, ok := metaBySHA[strings.ToLower(strings.TrimSpace(sha))]
	return meta, ok
}

// checkWorkflowDeliveryGate verifies workflow delivery readiness, partitioning
// failures into independent (a) state_machine-owned wfProblems and
// (b) sweep_gate-owned sweepProblems (mirroring checkPrePushWorkflowState).
func checkWorkflowDeliveryGate(
	resolvedRoot, branch, liveTreeHash string,
	zeroChangeExit bool,
	cfg *config.Config,
	opts GuardOptions,
) (wfProblems []string, sweepProblems []string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || cfg.EffectiveWorkflow().StateMachine == "off" {
		return nil, nil
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		_, branch = resolveBranchPureFS(resolvedRoot)
		branch = strings.TrimSpace(branch)
	}
	if branch == "" || strings.EqualFold(branch, "HEAD") {
		return []string{fmt.Sprintf("%s: HEAD is detached or branch cannot be determined; check out a feature branch and run 'stewardkit workflow init'", sweepreceipt.ErrCodeWorkflowDetachedHead)}, nil
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil {
		return []string{fmt.Sprintf("unable to inspect workflow state for %q: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error()))}, nil
	}
	if !found {
		return []string{fmt.Sprintf("%s: no branch workflow exists for %q; run 'stewardkit workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch))}, nil
	}
	safeBranch := prescreens.RedactSecretsInText(branch)
	// (a) state_machine-owned checks (never early-return before (b)).
	if state.PlanMode == sweepreceipt.PlanModeDiscovery {
		wfProblems = append(wfProblems, fmt.Sprintf("workflow branch %q is in plan_mode=discovery; promote to detailed before delivery", safeBranch))
	}
	if state.Phase != sweepreceipt.WorkflowPhaseS10 {
		wfProblems = append(wfProblems, fmt.Sprintf("workflow branch %q is in phase=%s (commit_status=%s); advance to S10 (DELIVERABLE) before delivery", safeBranch, prescreens.RedactSecretsInText(state.Phase), prescreens.RedactSecretsInText(state.CommitStatus)))
	}
	if clean, reason := allPreLoopTasksClean(state.Tasks); !clean {
		wfProblems = append(wfProblems, reason)
	}
	if clean, reason := allInLoopTasksClean(state.Tasks, ""); !clean {
		wfProblems = append(wfProblems, reason)
	}
	if clean, reason := allPostLoopTasksClean(state.Tasks); !clean {
		wfProblems = append(wfProblems, reason)
	}
	// (b) sweep_gate-owned checks (skipped when sweep_gate=off or zeroChangeExit).
	wf := cfg.EffectiveWorkflow()
	if wf.SweepGate != "off" && !zeroChangeExit {
		switch state.CommitStatus {
		case sweepreceipt.CommitStatusSweptClean, sweepreceipt.CommitStatusDeliverable, sweepreceipt.CommitStatusDelivered:
		default:
			sweepProblems = append(sweepProblems, fmt.Sprintf("workflow branch %q is in commit_status=%s (phase=%s); commit_status must be SWEPT_CLEAN, DELIVERABLE, or DELIVERED before delivery", safeBranch, prescreens.RedactSecretsInText(state.CommitStatus), prescreens.RedactSecretsInText(state.Phase)))
		}
		inLoopTreeHash := strings.TrimSpace(liveTreeHash)
		if inLoopTreeHash != "" {
			if strings.TrimSpace(state.BoundNonExemptTreeHash) != inLoopTreeHash {
				sweepProblems = append(sweepProblems, fmt.Sprintf("workflow branch %q bound_non_exempt_tree_hash is missing or does not match live non_exempt_tree_hash", safeBranch))
			}
			for _, t := range state.Tasks {
				if t.Slot == sweepreceipt.TaskSlotInLoop && t.Status == sweepreceipt.TaskStatusClean && strings.TrimSpace(t.BoundTreeHash) != inLoopTreeHash {
					sweepProblems = append(sweepProblems, fmt.Sprintf("in_loop task %q is missing or bound to stale tree hash", prescreens.RedactSecretsInText(t.ID)))
				}
			}
		}
	}
	return wfProblems, sweepProblems
}

// checkPreCommitWorkflowState enforces Defense #9 in the native pre-commit hook
// across all 19 harnesses (including the 6 hookless harnesses) and single-agent mode.
func checkPreCommitWorkflowState(
	ctx context.Context,
	resolvedRepo, gitTop, repoSubpath, defaultBranch string,
	stagedAll []string,
	stagedErr error,
	caseInsensitive, hasHead, isInitialRepoCommit bool,
	cfg *config.Config,
	opts GitHookOptions,
) *checks.CheckResult {
	if isInitialRepoCommit || stagedErr != nil || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil
	}
	if !hasNonExemptStagedFiles(stagedAll, repoSubpath, caseInsensitive, cfg) {
		return nil
	}
	failStatus := checks.StatusFail
	if wf.StateMachine == "advisory" {
		failStatus = checks.StatusWarn
	}

	branch, cbErr := currentBranchOrUnborn(ctx, gitTop)
	if cbErr != nil {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusFail,
			Detail: fmt.Sprintf("unable to resolve current branch: %s", prescreens.SanitizeSubprocessErrorText(cbErr.Error())),
		}
	}
	if branch == "" || branch == "HEAD" {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: "workflow_detached_head: HEAD is detached; create a feature branch with 'git switch -c <branch>' and run 'stewardkit workflow init'",
		}
	}
	normDefault := normalizeDefaultBranchName(defaultBranch, caseInsensitive)
	if normDefault != "" && branchNamesEqual(branch, normDefault, caseInsensitive) {
		return nil
	}

	gOpts := GuardOptions{HomeDir: opts.HomeDir, Config: cfg, Env: opts.Env, Platform: opts.Platform}
	state, found, err := readWorkflowStatePureFS(resolvedRepo, branch, cfg, gOpts)
	if err != nil {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("unable to read branch workflow state for %q: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error())),
		}
	}
	if !found {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: no branch workflow exists for %q; run 'stewardkit workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch)),
		}
	}
	if state.PlanMode == sweepreceipt.PlanModeDiscovery {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: branch %q is in plan_mode=discovery; run 'stewardkit workflow plan --mode detailed' before committing code", sweepreceipt.ErrCodeWorkflowDiscoveryMode, prescreens.RedactSecretsInText(branch)),
		}
	}
	switch state.Phase {
	case sweepreceipt.WorkflowPhaseS0:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: branch %q is in phase S0 (SESSION_INIT); run 'stewardkit workflow init --mode detailed|discovery' before committing code", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch)),
		}
	case sweepreceipt.WorkflowPhaseS1:
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
			return &checks.CheckResult{
				Name:   "workflow_state",
				Status: failStatus,
				Detail: fmt.Sprintf("branch %q is in S1 awaiting plan confirmation; run 'stewardkit workflow confirm --owner-approved'", prescreens.RedactSecretsInText(branch)),
			}
		}
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is still in S1; advance to S4/S6 before committing code", prescreens.RedactSecretsInText(branch)),
		}
	case sweepreceipt.WorkflowPhaseS4:
		if wf.FixVerifyMode == "enforce" && (state.Round >= 2 || hasFailedInLoopTaskHook(state.Tasks)) {
			return &checks.CheckResult{
				Name:   "workflow_state",
				Status: failStatus,
				Detail: fmt.Sprintf("branch %q is in S4 (round=%d) under workflow.fix_verify_mode=enforce; advance S4 -> S5, complete pre-commit fix-verify, and advance S5 -> S6 before committing", prescreens.RedactSecretsInText(branch), state.Round),
			}
		}
	case sweepreceipt.WorkflowPhaseS5:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is in phase S5 (FIX_VERIFY); complete 'stewardkit sweep-stamp --pre-commit --pass fix-verify' and advance S5 -> S6 before committing", prescreens.RedactSecretsInText(branch)),
		}
	case sweepreceipt.WorkflowPhaseS6:
		// Checkpoint commit phase allowed.
	case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B, sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS8B, sweepreceipt.WorkflowPhaseS9, sweepreceipt.WorkflowPhaseS10:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is in phase %s; non-exempt commits are forbidden outside S4 (Round 1) / S6", prescreens.RedactSecretsInText(branch), state.Phase),
		}
	default:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is in unsupported workflow phase %q; non-exempt commits are forbidden outside S4 (Round 1) / S6", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(state.Phase)),
		}
	}
	if state.ImplementationLocked && state.Phase != sweepreceipt.WorkflowPhaseS6 {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q has implementation_locked=true in phase %s; non-exempt commits are forbidden outside S6 (CHECKPOINT_COMMIT)", prescreens.RedactSecretsInText(branch), state.Phase),
		}
	}
	_ = hasHead
	return &checks.CheckResult{
		Name:   "workflow_state",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf("workflow phase=%s commit_status=%s valid for commit", state.Phase, state.CommitStatus),
	}
}

// checkPrePushWorkflowState enforces Defense #9 in the native pre-push hook
// across all 19 harnesses (including the 6 hookless harnesses) and single-agent mode.
func checkPrePushWorkflowState(
	resolvedRepo string,
	cfg *config.Config,
	defaultBranch, diffBase string,
	explicitBaseSet, caseInsensitive, selfRefPush bool,
	metaBySHA map[string]prePushBranchMeta,
	updates []prePushUpdate,
	opts GitHookOptions,
) *checks.CheckResult {
	if cfg == nil || cfg.Mode == config.ModeExcluded || selfRefPush {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Git.PushPolicy), "every-commit") {
		return nil
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil
	}
	var branchUpdates []prePushUpdate
	for _, u := range updates {
		if isPrePushBranchUpdate(u, caseInsensitive) {
			branchUpdates = append(branchUpdates, u)
		}
	}
	if len(branchUpdates) == 0 {
		return nil
	}

	normDefault := ""
	if !explicitBaseSet {
		normDefault = normalizeDefaultBranchName(defaultBranch, caseInsensitive)
	}

	gOpts := GuardOptions{HomeDir: opts.HomeDir, Config: cfg, Env: opts.Env, Platform: opts.Platform}
	var problems []string
	var warnings []string

	addProblem := func(enforce bool, msg string) {
		if enforce {
			problems = append(problems, msg)
		} else {
			warnings = append(warnings, msg)
		}
	}

	type cachedWFState struct {
		state *sweepreceipt.BranchWorkflowState
		found bool
		err   error
	}
	stateCache := make(map[string]cachedWFState, len(branchUpdates))
	skippedDefaultCount := 0
	for _, u := range branchUpdates {
		if isDirectMergeDefaultBranchPush(u, normDefault, explicitBaseSet, caseInsensitive) {
			skippedDefaultCount++
			continue
		}
		branch := ""
		if name, ok := cutRefPrefix(strings.TrimSpace(u.LocalRef), "refs/heads/", caseInsensitive); ok && name != "" && !strings.EqualFold(name, "HEAD") {
			branch = name
		} else {
			branch = bareBranchNameFromRef(strings.TrimSpace(u.RemoteRef), caseInsensitive)
		}
		if branch == "" || strings.EqualFold(branch, "HEAD") {
			addProblem(wf.StateMachine == "enforce", fmt.Sprintf("%s: %s (detached HEAD local ref cannot skip workflow state)", prescreens.RedactSecretsInText(u.RemoteRef), sweepreceipt.ErrCodeWorkflowDetachedHead))
			continue
		}
		cached, ok := stateCache[branch]
		if !ok {
			st, fnd, rerr := readWorkflowStatePureFS(resolvedRepo, branch, cfg, gOpts)
			cached = cachedWFState{state: st, found: fnd, err: rerr}
			stateCache[branch] = cached
		}
		state, found, err := cached.state, cached.found, cached.err
		if err != nil {
			addProblem(wf.StateMachine == "enforce", fmt.Sprintf("%s: unable to read workflow state (%s)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error())))
			continue
		}
		if !found {
			if wf.StateMachine == "enforce" {
				addProblem(true, fmt.Sprintf("%s: %s", prescreens.RedactSecretsInText(branch), sweepreceipt.ErrCodeWorkflowPlanMissing))
			} else if wf.StateMachine == "advisory" {
				addProblem(false, fmt.Sprintf("%s: %s (advisory)", prescreens.RedactSecretsInText(branch), sweepreceipt.ErrCodeWorkflowPlanMissing))
			}
			continue
		}
		effectiveBase := strings.TrimSpace(diffBase)
		if effectiveBase == "" {
			effectiveBase = strings.TrimSpace(defaultBranch)
		}
		if !explicitBaseSet && state != nil {
			if cand := strings.TrimSpace(state.BaseRef); cand != "" && sweepreceipt.ValidateWorkflowBaseRef(cand, branch, opts.Platform) == nil {
				effectiveBase = cand
			}
		}
		meta, _ := lookupPrePushBranchMeta(metaBySHA, u.LocalSHA, effectiveBase, caseInsensitive)

		// (a) state_machine-owned checks (active even on zeroChangeExit or sweep_gate=off).
		enforceSM := wf.StateMachine == "enforce"
		if state.PlanMode == sweepreceipt.PlanModeDiscovery {
			addProblem(enforceSM, fmt.Sprintf("%s: workflow is in plan_mode=discovery; promote to detailed before pushing", prescreens.RedactSecretsInText(branch)))
		}
		switch state.Phase {
		case sweepreceipt.WorkflowPhaseS0:
			addProblem(enforceSM, fmt.Sprintf("%s: workflow is in pre-ready phase S0 (SESSION_INIT)", prescreens.RedactSecretsInText(branch)))
		case sweepreceipt.WorkflowPhaseS1:
			if (!state.PlanConfirmed || state.PlanConfirmPending) && wf.PlanConfirmation != "off" {
				addProblem(enforceSM, fmt.Sprintf("%s: workflow is in S1 awaiting owner plan confirmation", prescreens.RedactSecretsInText(branch)))
			} else {
				addProblem(enforceSM, fmt.Sprintf("%s: workflow is in pre-ready phase S1", prescreens.RedactSecretsInText(branch)))
			}
		case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS4, sweepreceipt.WorkflowPhaseS5, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B:
			addProblem(enforceSM, fmt.Sprintf("%s: workflow is in pre-ready phase %s", prescreens.RedactSecretsInText(branch), state.Phase))
		case sweepreceipt.WorkflowPhaseS6, sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS8B, sweepreceipt.WorkflowPhaseS9, sweepreceipt.WorkflowPhaseS10:
			// Ready / post-checkpoint phases allowed under state_machine part (a).
		default:
			addProblem(enforceSM, fmt.Sprintf("%s: workflow is in unsupported phase %q", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(state.Phase)))
		}
		for _, t := range state.Tasks {
			switch t.Slot {
			case sweepreceipt.TaskSlotPreLoop:
				if t.Status != sweepreceipt.TaskStatusClean {
					addProblem(enforceSM, fmt.Sprintf("%s: pre_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status)))
				}
			case sweepreceipt.TaskSlotInLoop:
				if t.Status != sweepreceipt.TaskStatusClean {
					addProblem(enforceSM, fmt.Sprintf("%s: in_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status)))
				}
			case sweepreceipt.TaskSlotPostLoop:
				if t.Status != sweepreceipt.TaskStatusClean {
					addProblem(enforceSM, fmt.Sprintf("%s: post_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status)))
				}
			}
		}

		// (b) sweep_gate-owned checks (skipped when sweep_gate=off or zeroChangeExit).
		if wf.SweepGate != "off" && !meta.zeroChangeExit {
			enforceSweep := wf.SweepGate == "enforce"
			safeBranch := prescreens.RedactSecretsInText(branch)
			switch state.CommitStatus {
			case sweepreceipt.CommitStatusSweptClean, sweepreceipt.CommitStatusDeliverable, sweepreceipt.CommitStatusDelivered:
			default:
				addProblem(enforceSweep, fmt.Sprintf("%s: workflow commit_status=%s (phase=%s) is not SWEPT_CLEAN/DELIVERABLE", safeBranch, state.CommitStatus, state.Phase))
			}
			for _, t := range state.Tasks {
				if t.Slot != sweepreceipt.TaskSlotInLoop || t.Status != sweepreceipt.TaskStatusClean {
					continue
				}
				safeTaskID := prescreens.RedactSecretsInText(t.ID)
				if meta.nonExemptTreeHash != "" && strings.TrimSpace(t.BoundTreeHash) != meta.nonExemptTreeHash {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q bound_tree_hash is missing or does not match live non_exempt_tree_hash", safeBranch, safeTaskID))
				}
			}
			if meta.nonExemptTreeHash != "" && strings.TrimSpace(state.BoundNonExemptTreeHash) != meta.nonExemptTreeHash {
				addProblem(enforceSweep, fmt.Sprintf("%s: workflow bound_non_exempt_tree_hash is missing or does not match live non_exempt_tree_hash", safeBranch))
			}
		}
	}

	if len(problems) > 0 {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusFail,
			Detail: strings.Join(problems, " | "),
		}
	}
	if len(warnings) > 0 {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusWarn,
			Detail: strings.Join(warnings, " | "),
		}
	}
	if skippedDefaultCount == len(branchUpdates) {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusPass,
			Detail: "default branch push: workflow state check deferred to default_branch_push",
		}
	}
	return &checks.CheckResult{
		Name:   "workflow_state",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf("verified workflow state for %d pushed branch ref(s)", len(branchUpdates)),
	}
}
