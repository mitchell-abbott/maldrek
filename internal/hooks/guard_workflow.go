package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/checks"
	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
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

func effectiveWorkflowConfig(cfg *config.Config) config.WorkflowConfig {
	if cfg == nil {
		return config.DefaultWorkflowConfig()
	}
	def := config.DefaultWorkflowConfigForProfile(cfg.Profile)
	w := cfg.Workflow
	if strings.TrimSpace(w.StateMachine) == "" {
		w.StateMachine = def.StateMachine
	}
	if strings.TrimSpace(w.PlanConfirmation) == "" {
		w.PlanConfirmation = def.PlanConfirmation
	}
	if strings.TrimSpace(w.SweepGate) == "" {
		w.SweepGate = def.SweepGate
	}
	if strings.TrimSpace(w.FixVerifyMode) == "" {
		w.FixVerifyMode = def.FixVerifyMode
	}
	if strings.TrimSpace(w.SiblingsCheckedMode) == "" {
		w.SiblingsCheckedMode = def.SiblingsCheckedMode
	}
	if strings.TrimSpace(w.FindingsHygieneMode) == "" {
		w.FindingsHygieneMode = def.FindingsHygieneMode
	}
	if strings.TrimSpace(w.NonConvergenceMode) == "" {
		w.NonConvergenceMode = def.NonConvergenceMode
	}
	if strings.TrimSpace(w.TriageArchitectTrigger) == "" {
		w.TriageArchitectTrigger = def.TriageArchitectTrigger
	}
	return w
}

func effectiveRequireExplicitModel(cfg *config.Config) string {
	if cfg == nil {
		return config.ProfileDefaultsFor("standard").SpecialistsRequireExplicitModel
	}
	if v := strings.ToLower(strings.TrimSpace(cfg.Specialists.RequireExplicitModel)); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(config.ProfileDefaultsFor(cfg.Profile).SpecialistsRequireExplicitModel))
}

func effectiveCoordinatorAckPause(cfg *config.Config) string {
	if cfg == nil {
		return config.ProfileDefaultsFor("standard").SpecialistsCoordinatorAckPause
	}
	if v := strings.ToLower(strings.TrimSpace(cfg.Specialists.CoordinatorAckPause)); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(config.ProfileDefaultsFor(cfg.Profile).SpecialistsCoordinatorAckPause))
}

func effectiveSubagentAuthorityEnforcement(cfg *config.Config) string {
	if cfg == nil {
		return config.ProfileDefaultsFor("standard").SpecialistsSubagentAuthorityEnforcement
	}
	if v := strings.ToLower(strings.TrimSpace(cfg.Specialists.SubagentAuthorityEnforcement)); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(config.ProfileDefaultsFor(cfg.Profile).SpecialistsSubagentAuthorityEnforcement))
}

// isStewardkitWorkflowTamper unconditionally blocks `stewardkit workflow reset`
// for all agent sessions (zero allow-once bypass; owner-terminal-only).
func isStewardkitWorkflowTamper(parsed parsedStewardkitCmd) (bool, string) {
	if parsed.help || len(parsed.positionals) < 2 {
		return false, ""
	}
	if strings.EqualFold(parsed.positionals[0], "workflow") && strings.EqualFold(parsed.positionals[1], "reset") {
		return true, "resetting branch workflow state via 'stewardkit workflow reset' is forbidden for agent sessions (owner-terminal-only under OD-2 anti-tamper policy)"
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

// checkStewardkitInitAntiTamper implements OD-2: unconditionally blocks
// `stewardkit init` whenever `.stewardkit.toml` ALREADY exists on disk in the
// resolved target repo root (even with --force/--profile, unless --detect,
// --dry-run, or --help), using pure-FS os.Lstat (failing closed on existing
// regular files, symlinks, or non-ENOENT errors).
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
		if parsed.help || parsed.dryRun || parsed.detect || len(parsed.positionals) == 0 {
			continue
		}
		if !strings.EqualFold(parsed.positionals[0], "init") {
			continue
		}
		repoArg := stewardkitPositionalRepo(parsed, 1)
		targetRoot := resolveStewardkitBaseDir(resolvedRoot, effectiveCwd, repoArg, tildeHome, opts.Platform)
		if strings.TrimSpace(targetRoot) == "" {
			continue
		}
		cand := filepath.Join(targetRoot, config.ConfigFilename)
		if _, err := os.Lstat(cand); err == nil {
			return denyGuardDecision(
				mode,
				event,
				"git_hook_bypass",
				fmt.Sprintf("re-initializing existing %q via 'stewardkit init' is forbidden for agent sessions (OD-2 anti-tamper policy; use additive 'stewardkit sync --backfill-config' or read-only '--detect'/'--dry-run')", prescreens.RedactSecretsInText(config.ConfigFilename)),
			)
		} else if !errors.Is(err, os.ErrNotExist) {
			return denyGuardDecision(
				mode,
				event,
				"git_hook_bypass",
				fmt.Sprintf("cannot verify absence of %q before 'stewardkit init' (%s); failing closed under OD-2 anti-tamper policy", prescreens.RedactSecretsInText(config.ConfigFilename), prescreens.RedactSecretsInText(err.Error())),
			)
		}
	}
	return nil
}

func resolveWorkflowStoreLocationPureFS(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
) (wfDir, stateBase string, ok bool) {
	if resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return "", "", false
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	dir, err := sweepreceipt.ResolveWorkflowStoreDir(resolvedRoot, resolveOpts)
	if err != nil || strings.TrimSpace(dir) == "" {
		return "", "", false
	}
	base, err := config.ExternalStateDir(resolvedRoot, resolveOpts)
	if err != nil || strings.TrimSpace(base) == "" {
		return dir, "", true
	}
	// ExternalStateDir returns <stateBase>/stewardkit/repos/<repo-id>;
	// walk up 3 segments to obtain stateBase for os.OpenRoot containment.
	stateBase = filepath.Dir(filepath.Dir(filepath.Dir(base)))
	return dir, stateBase, true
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
	wfDir, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok {
		return nil, false, nil
	}
	wfRoot, err := os.OpenRoot(wfDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer wfRoot.Close()

	fileName := branchKey + ".json"
	fullPath := filepath.Join(wfDir, fileName)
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
	wfDir, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok || branchKey == "" {
		return nil, false
	}
	wfRoot, err := os.OpenRoot(wfDir)
	if err != nil {
		return nil, false
	}
	defer wfRoot.Close()

	fileName := workflowConfirmStopMarkerPath(branchKey)
	raw, rerr := fsutil.ReadRegularUTF8InOpenRoot(wfRoot, fileName, filepath.Join(wfDir, fileName), 16<<10)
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
	wfDir, _, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok {
		return
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		return
	}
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
	_ = fsutil.WriteFileAtomicInRoot(wfDir, workflowConfirmStopMarkerPath(branchKey), payload, 0o600)
}

func checkWorkflowConfirmStopLatch(
	shellCmds []parsedShellCmd,
	resolvedRoot string,
	cfg *config.Config,
	event, effectiveFormat string,
	opts GuardOptions,
	nonGitGlobal bool,
) *GuardDecision {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil
	}
	wf := effectiveWorkflowConfig(cfg)
	if wf.PlanConfirmation == "off" || cfg.Hygiene.AllowAgentAllowOnce {
		return nil
	}
	if !IsLeadStopCapableFormat(effectiveFormat) {
		return nil
	}
	hasConfirm := false
	explicitBranch := ""
	for _, sc := range shellCmds {
		if sc.bin != "stewardkit" {
			continue
		}
		parsed := parseStewardkitCommand(sc.rawArgs)
		if parsed.help || parsed.dryRun || len(parsed.positionals) < 2 {
			continue
		}
		if strings.EqualFold(parsed.positionals[0], "workflow") && strings.EqualFold(parsed.positionals[1], "confirm") {
			hasConfirm = true
			if b := extractStewardkitBranchFlag(sc.rawArgs); b != "" {
				explicitBranch = b
			}
			break
		}
	}
	if !hasConfirm {
		return nil
	}
	branch := strings.TrimSpace(explicitBranch)
	if branch == "" {
		_, branch = resolveBranchPureFS(resolvedRoot)
	}
	if branch == "" {
		return nil
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil || !found || !state.PlanConfirmPending {
		return nil
	}
	branchKey, kerr := sweepreceipt.SpecBranchKey(branch)
	if kerr != nil {
		return nil
	}
	if marker, ok := readWorkflowConfirmStopMarkerPureFS(resolvedRoot, branchKey, cfg, opts); ok {
		stoppedAt, sErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(marker.StoppedAt))
		updatedAt, uErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(state.UpdatedAt))
		if sErr == nil && uErr == nil && !stoppedAt.Before(updatedAt) && marker.PlanSHA256 == state.PlanSHA256 {
			return nil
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
	if cfg == nil {
		return false
	}
	norm := normalizeConfigRelPath(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), platform)
	if norm == "" {
		return false
	}
	for _, ex := range cfg.Bar.ExemptReviewFiles {
		if pathMatchesProtectedEntry(norm, ex, caseInsensitive, platform) {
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

func isNonExemptGitMutation(shellCmds []parsedShellCmd) bool {
	for _, sc := range shellCmds {
		if sc.bin != "git" {
			continue
		}
		if isMutatingGitSubcommand(sc.gitSub, sc.gitArgs) {
			switch strings.ToLower(strings.TrimSpace(sc.gitSub)) {
			case "push", "fetch", "pull", "switch", "checkout", "branch", "tag", "stash", "worktree":
				// Branch/push lifecycle commands are governed separately (e.g. sweep_gate / default_branch).
				continue
			case "merge", "cherry-pick", "rebase":
				// Direct-merge onto default branch is gated by checkDirectMergeReceipt.
				continue
			default:
				return true
			}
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
	isMutatingAction bool,
) (reqAllow *requiredAllowOnce, advisory string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || resolvedRoot == "" {
		return nil, ""
	}
	wf := effectiveWorkflowConfig(cfg)
	if wf.StateMachine == "off" {
		return nil, ""
	}
	if !isCodingAction && !isCommitAction && !isMutatingAction {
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

	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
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
			fmt.Sprintf("no branch workflow state found for %q (Defense #11); run 'stewardkit workflow init --mode detailed|discovery' first", safeBranch),
		)
	}

	// Defense #3: discovery mode blocks all coding/commit actions until promoted to detailed.
	if state.PlanMode == sweepreceipt.PlanModeDiscovery && (isCodingAction || isCommitAction) {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowDiscoveryMode,
			fmt.Sprintf("branch %q is in plan_mode=discovery (Defense #3); promote via 'stewardkit workflow plan --mode detailed' before editing or committing code", safeBranch),
		)
	}

	// S1 requires owner confirmation when plan_confirmation != off.
	if state.Phase == sweepreceipt.WorkflowPhaseS1 {
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" && (isCodingAction || isCommitAction) {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S1 awaiting owner plan confirmation; run 'stewardkit workflow confirm --owner-approved' and advance to S3/S4 before coding", safeBranch),
			)
		}
		if isCodingAction || isCommitAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is still in S1 (WORKFLOW_PLANNING); advance to S3/S4 before coding or committing", safeBranch),
			)
		}
	}

	// Defense #7: S2 and S9 deny code edits, coding spawns, and mutating git commits.
	if state.Phase == sweepreceipt.WorkflowPhaseS2 || state.Phase == sweepreceipt.WorkflowPhaseS9 {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowTransitionDenied,
			fmt.Sprintf("branch %q is in %s (Defense #7); repo code edits, coding spawns, and mutating git commits are forbidden until advancing out of %s", safeBranch, state.Phase, state.Phase),
		)
	}

	// Defense #8: S3, S7A, S7B lock implementation until Architect spec / triage unlock S4.
	if state.Phase == sweepreceipt.WorkflowPhaseS3 || state.Phase == sweepreceipt.WorkflowPhaseS7A || state.Phase == sweepreceipt.WorkflowPhaseS7B {
		if isCodingAction || isCommitAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in %s with implementation locked (Defense #8); complete %s and advance to S4 before coding", safeBranch, state.Phase, state.Phase),
			)
		}
	}

	// S7, S8, S8B, S10: non-exempt coding writes/spawns are forbidden (commits only via S6 or exempt S10).
	switch state.Phase {
	case sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS8B, sweepreceipt.WorkflowPhaseS10:
		if isCodingAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in %s (commit_status=%s); non-exempt coding edits/spawns are forbidden — reopen via S7A -> S4 if fixes are needed", safeBranch, state.Phase, state.CommitStatus),
			)
		}
		if isCommitAction && state.Phase != sweepreceipt.WorkflowPhaseS10 {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in %s; non-exempt commits are forbidden outside S6 (CHECKPOINT_COMMIT)", safeBranch, state.Phase),
			)
		}
	}

	// Generic ImplementationLocked defense on coding writes/spawns in any phase except S6 checkpoint commit.
	if state.ImplementationLocked && isCodingAction && state.Phase != sweepreceipt.WorkflowPhaseS4 {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowImplLocked,
			fmt.Sprintf("branch %q has implementation_locked=true in phase %s (Defense #8); unlock via S3 or S7A -> (S7B) -> S4", safeBranch, state.Phase),
		)
	}

	return nil, ""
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
	wf := effectiveWorkflowConfig(cfg)
	if wf.StateMachine == "off" {
		return nil, ""
	}
	hasNonExemptPaths := hasNonExemptWorkflowRepoPaths(insideRepoPaths, cfg, caseInsensitive, opts.Platform)
	hasNonExemptGitCommit := isNonExemptGitMutation(shellCmds)
	isCodingAction := hasNonExemptPaths || (hasRepoWriteCmd && hasNonExemptPaths)
	isMutatingAction := isCodingAction || hasNonExemptGitCommit
	if !isCodingAction && !hasNonExemptGitCommit && !hasRepoWriteCmd {
		return nil, ""
	}
	if !hasNonExemptPaths && !hasNonExemptGitCommit && hasRepoWriteCmd {
		// Repo-writing stewardkit command with only exempt targets (e.g. findings/nits) passes cleanly.
		return nil, ""
	}

	gitRoot, branch := resolveBranchPureFS(resolvedRoot)
	if gitRoot == "" {
		return nil, ""
	}
	req, adv := evaluateWorkflowStateForAction(resolvedRoot, branch, cfg, opts, isCodingAction, hasNonExemptGitCommit, isMutatingAction)
	if req != nil {
		reqs = append(reqs, *req)
	}
	return reqs, adv
}

// checkPreToolUseWorkflowGateForSpawn enforces S0-S10 phase rules on subagent
// and /swarm launches targeting coding domains.
func checkPreToolUseWorkflowGateForSpawn(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	nonGitGlobal bool,
	boundDomains []string,
) (req *requiredAllowOnce, advisory string) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, ""
	}
	wf := effectiveWorkflowConfig(cfg)
	if wf.StateMachine == "off" {
		return nil, ""
	}
	hasCodingDomain := false
	for _, dom := range boundDomains {
		if isArchitectSpecCodingDomain(dom) {
			hasCodingDomain = true
			break
		}
	}
	if !hasCodingDomain {
		return nil, ""
	}
	gitRoot, branch := resolveBranchPureFS(resolvedRoot)
	if gitRoot == "" {
		return nil, ""
	}
	return evaluateWorkflowStateForAction(resolvedRoot, branch, cfg, opts, true, false, true)
}

// checkPreToolUseWorkflowGateForMessage enforces S0-S10 phase rules on
// send_message/SendMessage dispatches targeting coding domains.
func checkPreToolUseWorkflowGateForMessage(
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	nonGitGlobal bool,
	boundDomains []string,
) (req *requiredAllowOnce, advisory string) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, ""
	}
	wf := effectiveWorkflowConfig(cfg)
	if wf.StateMachine == "off" {
		return nil, ""
	}
	hasCodingDomain := false
	for _, dom := range boundDomains {
		if isArchitectSpecCodingDomain(dom) {
			hasCodingDomain = true
			break
		}
	}
	if !hasCodingDomain {
		return nil, ""
	}
	gitRoot, branch := resolveBranchPureFS(resolvedRoot)
	if gitRoot == "" {
		return nil, ""
	}
	return evaluateWorkflowStateForAction(resolvedRoot, branch, cfg, opts, true, false, true)
}

func allInLoopTasksClean(tasks []sweepreceipt.WorkflowTask, liveTreeHash string) (bool, string) {
	for _, t := range tasks {
		if t.Slot != sweepreceipt.TaskSlotInLoop {
			continue
		}
		if t.Status != sweepreceipt.TaskStatusClean {
			return false, fmt.Sprintf("in_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status))
		}
		if liveTreeHash != "" && strings.TrimSpace(t.BoundTreeHash) != "" && strings.TrimSpace(t.BoundTreeHash) != liveTreeHash {
			return false, fmt.Sprintf("in_loop task %q is bound to stale tree hash", prescreens.RedactSecretsInText(t.ID))
		}
	}
	return true, ""
}

// checkWorkflowDeliveryGate verifies DELIVERABLE/DELIVERED and clean in_loop
// tasks when a branch workflow state exists. Used by both checkEveryCommitPRReceipt
// and checkDirectMergeReceipt (Defense #13).
func checkWorkflowDeliveryGate(
	resolvedRoot, branch, liveTreeHash string,
	cfg *config.Config,
	opts GuardOptions,
) (ok bool, detail string) {
	if strings.TrimSpace(branch) == "" {
		_, branch = resolveBranchPureFS(resolvedRoot)
	}
	if strings.TrimSpace(branch) == "" {
		return true, ""
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil {
		return false, fmt.Sprintf("unable to inspect workflow state for %q: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error()))
	}
	if !found {
		return true, ""
	}
	if state.CommitStatus != sweepreceipt.CommitStatusDeliverable && state.CommitStatus != sweepreceipt.CommitStatusDelivered {
		return false, fmt.Sprintf("workflow branch %q is in commit_status=%s (phase=%s); advance to DELIVERABLE (S10) before delivery", prescreens.RedactSecretsInText(branch), state.CommitStatus, state.Phase)
	}
	if clean, reason := allInLoopTasksClean(state.Tasks, liveTreeHash); !clean {
		return false, reason
	}
	return true, ""
}

func isGitMergeAbortOrContinue(args []string) bool {
	for _, tok := range args {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "--abort", "--quit", "--skip", "--continue":
			return true
		}
	}
	return false
}

func extractMergeSourceBranch(args []string) string {
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		if tok == "--" {
			if i+1 < len(args) {
				return strings.TrimSpace(args[i+1])
			}
			return ""
		}
		if strings.HasPrefix(tok, "-") {
			if tok == "-m" || tok == "--message" || tok == "-s" || tok == "--strategy" || tok == "-X" || tok == "--strategy-option" || tok == "-F" || tok == "--file" || tok == "--into-name" {
				i++
			}
			continue
		}
		return tok
	}
	return ""
}

func isDirectMergeOntoDefaultBranch(sc parsedShellCmd, resolvedRoot string, cfg *config.Config, caseInsensitive bool) (isMerge bool, subcmd, sourceBranch string) {
	if sc.bin != "git" || cfg == nil {
		return false, "", ""
	}
	sub := strings.ToLower(strings.TrimSpace(sc.gitSub))
	if sub != "merge" && sub != "cherry-pick" && sub != "rebase" {
		return false, "", ""
	}
	if isGitMergeAbortOrContinue(sc.gitArgs) {
		return false, "", ""
	}
	defaultBranch := strings.TrimSpace(cfg.Git.DefaultBranch)
	if defaultBranch == "" {
		return false, "", ""
	}
	_, curBranch := resolveBranchPureFS(resolvedRoot)
	if curBranch == "" || !branchNamesEqual(curBranch, defaultBranch, caseInsensitive) {
		return false, "", ""
	}
	src := ""
	if sub == "merge" {
		src = extractMergeSourceBranch(sc.gitArgs)
	}
	return true, sub, src
}

// checkDirectMergeReceipt implements Defense #13: gates `git merge`,
// `git cherry-pick`, and `git rebase` onto `git.default_branch` when
// `cfg.Workflow.SweepGate != "off"`.
func checkDirectMergeReceipt(
	ctx context.Context,
	shellCmds []parsedShellCmd,
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
) (reqs []requiredAllowOnce, advisory string) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, ""
	}
	wf := effectiveWorkflowConfig(cfg)
	if wf.SweepGate == "off" {
		return nil, ""
	}
	var (
		hasMerge     bool
		mergeSub     string
		sourceBranch string
	)
	for _, sc := range shellCmds {
		if ok, sub, src := isDirectMergeOntoDefaultBranch(sc, resolvedRoot, cfg, caseInsensitive); ok {
			hasMerge = true
			mergeSub = sub
			if sourceBranch == "" && src != "" {
				sourceBranch = src
			}
		}
	}
	if !hasMerge {
		return nil, ""
	}

	verifyOpts := sweepreceipt.VerifyOptions{
		BaseRef:  cfg.Git.DefaultBranch,
		HomeDir:  opts.HomeDir,
		Config:   cfg,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	if sourceBranch != "" && gitutil.ValidateGitRef(sourceBranch) == nil {
		verifyOpts.HeadRef = sourceBranch
	}
	vRes, err := sweepreceipt.VerifyReceipt(ctx, resolvedRoot, verifyOpts)
	liveTreeHash := ""
	if vRes != nil {
		liveTreeHash = vRes.NonExemptTreeHash
	}

	var problems []string
	if err != nil {
		problems = append(problems, prescreens.RedactSecretsInText(err.Error()))
	} else if vRes == nil || !vRes.OK {
		if vRes != nil && len(vRes.Issues) > 0 {
			problems = append(problems, strings.Join(prescreens.RedactStringSlice(vRes.Issues), "; "))
		} else {
			problems = append(problems, "sweep receipt is missing or unclean")
		}
	}
	if wfOK, wfDetail := checkWorkflowDeliveryGate(resolvedRoot, sourceBranch, liveTreeHash, cfg, opts); !wfOK && wfDetail != "" {
		problems = append(problems, wfDetail)
	}
	if len(problems) == 0 {
		return nil, ""
	}

	detail := strings.Join(problems, " | ")
	if wf.SweepGate == "advisory" {
		return nil, fmt.Sprintf("Direct-merge sweep advisory (git %s onto %s): %s", mergeSub, prescreens.RedactSecretsInText(cfg.Git.DefaultBranch), detail)
	}
	return []requiredAllowOnce{{
		action: sweepreceipt.AllowActionGitMutate,
		rule:   "direct_merge_unverified",
		reason: fmt.Sprintf(
			"direct-merge blocked (git %s onto %s): %s; complete a clean review sweep and advance workflow to DELIVERABLE (S10), or grant a single-use exception via '%s'",
			mergeSub,
			prescreens.RedactSecretsInText(cfg.Git.DefaultBranch),
			detail,
			formatAllowOnceCmd(resolvedRoot, sweepreceipt.AllowActionGitMutate),
		),
	}}, ""
}

// validateWorkflowHistoryMonotonic verifies that workflow transition history
// timestamps never move backward (Defense #9: no backfilled stamps).
func validateWorkflowHistoryMonotonic(history []sweepreceipt.WorkflowTransitionEntry) error {
	var prev time.Time
	for i, e := range history {
		ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(e.Timestamp))
		if err != nil {
			return fmt.Errorf("history[%d] has invalid timestamp %q", i, prescreens.RedactSecretsInText(e.Timestamp))
		}
		if i > 0 && ts.Before(prev) {
			return fmt.Errorf("history[%d] timestamp (%s) precedes history[%d] (%s) (Defense #9: non-monotonic workflow history)", i, e.Timestamp, i-1, history[i-1].Timestamp)
		}
		prev = ts
	}
	return nil
}

// checkPreCommitWorkflowState enforces Defense #9 in the native pre-commit hook
// across all 19 harnesses (including the 6 hookless harnesses) and single-agent mode.
func checkPreCommitWorkflowState(
	ctx context.Context,
	resolvedRepo, gitTop, repoSubpath string,
	stagedAll []string,
	stagedErr error,
	caseInsensitive, hasHead, isInitialRepoCommit bool,
	cfg *config.Config,
	opts GitHookOptions,
) *checks.CheckResult {
	if isInitialRepoCommit || stagedErr != nil || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil
	}
	wf := effectiveWorkflowConfig(cfg)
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

	branch := currentBranchOrUnborn(ctx, gitTop)
	if branch == "" || branch == "HEAD" {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: "workflow_detached_head: HEAD is detached; create a feature branch with 'git switch -c <branch>' and run 'stewardkit workflow init'",
		}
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
			Detail: fmt.Sprintf("%s: no branch workflow exists for %q (Defense #11); run 'stewardkit workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch)),
		}
	}
	if merr := validateWorkflowHistoryMonotonic(state.History); merr != nil {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusFail,
			Detail: merr.Error(),
		}
	}
	if state.PlanMode == sweepreceipt.PlanModeDiscovery {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: branch %q is in plan_mode=discovery (Defense #3); run 'stewardkit workflow plan --mode detailed' before committing code", sweepreceipt.ErrCodeWorkflowDiscoveryMode, prescreens.RedactSecretsInText(branch)),
		}
	}
	switch state.Phase {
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
	case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B, sweepreceipt.WorkflowPhaseS9:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is in phase %s; non-exempt commits are forbidden until advancing to S4/S5/S6", prescreens.RedactSecretsInText(branch), state.Phase),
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
	ctx context.Context,
	resolvedRepo, gitTop string,
	cfg *config.Config,
	caseInsensitive, selfRefPush bool,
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
	wf := effectiveWorkflowConfig(cfg)
	if wf.StateMachine == "off" && wf.SweepGate == "off" {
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

	for _, u := range branchUpdates {
		branch := bareBranchNameFromRef(u.RemoteRef, caseInsensitive)
		if branch == "" || strings.EqualFold(branch, "HEAD") {
			branch = currentBranchOrUnborn(ctx, gitTop)
		}
		meta := metaBySHA[strings.ToLower(u.LocalSHA)]
		state, found, err := readWorkflowStatePureFS(resolvedRepo, branch, cfg, gOpts)
		if err != nil {
			addProblem(wf.StateMachine == "enforce", fmt.Sprintf("%s: unable to read workflow state (%s)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error())))
			continue
		}
		if !found {
			if wf.StateMachine == "enforce" {
				addProblem(true, fmt.Sprintf("%s: %s (Defense #11)", prescreens.RedactSecretsInText(branch), sweepreceipt.ErrCodeWorkflowPlanMissing))
			} else if wf.StateMachine == "advisory" {
				addProblem(false, fmt.Sprintf("%s: %s (advisory)", prescreens.RedactSecretsInText(branch), sweepreceipt.ErrCodeWorkflowPlanMissing))
			}
			continue
		}
		if merr := validateWorkflowHistoryMonotonic(state.History); merr != nil {
			addProblem(true, fmt.Sprintf("%s: %s", prescreens.RedactSecretsInText(branch), merr.Error()))
			continue
		}

		// Read commit timestamp for Defense #9 (no backfilled S8 VerifiedAt timestamps).
		var commitTS time.Time
		if tsRes, tsErr := gitutil.RunGit(ctx, gitTop, "log", "-1", "--format=%cI", u.LocalSHA); tsErr == nil {
			if parsed, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(tsRes.Stdout)); perr == nil {
				commitTS = parsed.UTC()
			} else if parsed, perr := time.Parse(time.RFC3339, strings.TrimSpace(tsRes.Stdout)); perr == nil {
				commitTS = parsed.UTC()
			}
		}

		if wf.SweepGate != "off" && !meta.zeroChangeExit {
			enforceSweep := wf.SweepGate == "enforce"
			switch state.CommitStatus {
			case sweepreceipt.CommitStatusSweptClean, sweepreceipt.CommitStatusDeliverable, sweepreceipt.CommitStatusDelivered:
			default:
				addProblem(enforceSweep, fmt.Sprintf("%s: workflow commit_status=%s (phase=%s) is not SWEPT_CLEAN/DELIVERABLE", prescreens.RedactSecretsInText(branch), state.CommitStatus, state.Phase))
			}
			for _, t := range state.Tasks {
				if t.Slot != sweepreceipt.TaskSlotInLoop {
					continue
				}
				if t.Status != sweepreceipt.TaskStatusClean {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q has status=%q (expected clean)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID), prescreens.RedactSecretsInText(t.Status)))
					continue
				}
				if meta.nonExemptTreeHash != "" && strings.TrimSpace(t.BoundTreeHash) != "" && strings.TrimSpace(t.BoundTreeHash) != meta.nonExemptTreeHash {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q bound_tree_hash does not match live non_exempt_tree_hash (Defense #5)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID)))
					continue
				}
				if !commitTS.IsZero() && strings.TrimSpace(t.VerifiedAt) != "" {
					if vTS, verr := time.Parse(time.RFC3339Nano, strings.TrimSpace(t.VerifiedAt)); verr == nil {
						if vTS.Before(commitTS) {
							addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q verified_at (%s) precedes commit timestamp (%s) (Defense #9: backfilled stamp)", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(t.ID), t.VerifiedAt, commitTS.Format(time.RFC3339Nano)))
						}
					}
				}
			}
			if meta.nonExemptTreeHash != "" && strings.TrimSpace(state.BoundNonExemptTreeHash) != "" && strings.TrimSpace(state.BoundNonExemptTreeHash) != meta.nonExemptTreeHash {
				addProblem(enforceSweep, fmt.Sprintf("%s: workflow bound_non_exempt_tree_hash does not match live non_exempt_tree_hash (Defense #5)", prescreens.RedactSecretsInText(branch)))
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
	return &checks.CheckResult{
		Name:   "workflow_state",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf("verified workflow state for %d pushed branch ref(s)", len(branchUpdates)),
	}
}
