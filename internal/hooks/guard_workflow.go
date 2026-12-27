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

// checkStewardkitInitAntiTamper unconditionally blocks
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
	if cfg.EffectiveWorkflow().PlanConfirmation == "off" {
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
	resolvedRoot, _, _ string,
	hasChdir bool,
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
	if wf.PlanConfirmation == "off" {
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
		if hasChdir {
			return denyGuardDecision(
				cfg.Mode,
				event,
				"workflow_plan_confirm_pending",
				"cannot safely verify workflow plan-confirmation stop latch when command changes directory (cd/pushd/popd) alongside 'stewardkit workflow confirm'; invoke without cd, or have the owner run 'stewardkit workflow confirm --owner-approved' in their terminal",
			)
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

func isWorkflowPolicyBasename(p string) bool {
	base := p
	if idx := strings.LastIndexAny(p, "/\\"); idx >= 0 {
		base = p[idx+1:]
	}
	return strings.EqualFold(base, config.ConfigFilename) || strings.EqualFold(base, config.LocalConfigFilename)
}

func isWorkflowExemptRelPath(rel string, cfg *config.Config, caseInsensitive bool, platform string) bool {
	if cfg == nil || cfg.Mode != config.ModeProject {
		return false
	}
	raw := strings.TrimSpace(rel)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return false
	}
	winPlat := isWinPlatform(platform)
	if strings.HasPrefix(raw, "/") || (winPlat && (strings.HasPrefix(raw, "\\") || (len(raw) >= 2 && raw[1] == ':'))) {
		return false
	}
	norm := normalizeConfigRelPath(raw, platform)
	if norm == "" {
		return false
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return false
		}
	}
	cleaned := path.Clean(norm)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	if isWorkflowPolicyBasename(cleaned) {
		return false
	}
	if winPlat {
		ntfsNorm := normalizeWinNTFSRelSegments(cleaned)
		for _, seg := range strings.Split(ntfsNorm, "/") {
			if seg == ".." {
				return false
			}
		}
		if isWorkflowPolicyBasename(ntfsNorm) {
			return false
		}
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
	hasStage           bool
	hasNonExemptStage  bool
	hasCommit          bool
	hasNonExemptCommit bool
	hasTreeMutator     bool
}

func isWorkflowExemptGitPathspec(rawPath, resolvedRoot, gitBase, tildeHome string, cfg *config.Config, caseInsensitive bool, platform string) bool {
	p := strings.TrimSpace(rawPath)
	if p == "" || p == "." || p == ".." || p == "/" || p == "\\" {
		return false
	}
	if strings.HasPrefix(p, ":") {
		rest, ok := strings.CutPrefix(p, ":(literal)")
		if !ok {
			return false
		}
		p = strings.TrimSpace(rest)
		if p == "" || p == "." || p == ".." || p == "/" || p == "\\" {
			return false
		}
	}
	if strings.ContainsAny(p, "*?[") {
		return false
	}
	_, rel, inside, unresolvable := resolveTargetNormalizedPath(resolvedRoot, gitBase, p, tildeHome, platform)
	if unresolvable || !inside || rel == "" {
		return false
	}
	return isWorkflowExemptRelPath(rel, cfg, caseInsensitive, platform)
}

func isWorkflowExemptGitAddCmd(sc parsedShellCmd, resolvedRoot string, cfg *config.Config, opts GuardOptions, caseInsensitive bool) bool {
	if cfg == nil || cfg.Mode != config.ModeProject {
		return false
	}
	for i := 0; i < len(sc.gitArgs); i++ {
		tok := strings.TrimSpace(sc.gitArgs[i])
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "--") {
			if tok == "--all" || tok == "--no-ignore-removal" || tok == "--update" ||
				tok == "--patch" || tok == "--interactive" || tok == "--edit" ||
				tok == "--pathspec-from-file" || strings.HasPrefix(tok, "--pathspec-from-file=") {
				return false
			}
			if tok == "--chmod" {
				i++
			}
			continue
		}
		if tok != "-" && strings.HasPrefix(tok, "-") {
			if strings.ContainsAny(tok[1:], "Aupie") {
				return false
			}
			continue
		}
	}
	rawPaths := extractGitAddPaths(sc.gitSub, sc.gitArgs)
	if len(rawPaths) == 0 || len(rawPaths) > maxGuardResolvedPaths {
		return false
	}
	tildeHome := resolveFirstTildeHome(opts)
	resolvedBytes := 0
	gitBase, baseExceeded := resolveGitAddBaseDir(resolvedRoot, resolvedRoot, sc.gitWorkDirs, tildeHome, opts.Platform, &resolvedBytes)
	if baseExceeded {
		return false
	}
	for _, rawPath := range rawPaths {
		if !isWorkflowExemptGitPathspec(rawPath, resolvedRoot, gitBase, tildeHome, cfg, caseInsensitive, opts.Platform) {
			return false
		}
	}
	return true
}

func isWorkflowExemptGitCommitCmd(sc parsedShellCmd, resolvedRoot string, cfg *config.Config, opts GuardOptions, caseInsensitive bool) bool {
	if cfg == nil || cfg.Mode != config.ModeProject {
		return false
	}
	afterDoubleDash := false
	var posPaths []string
	for i := 0; i < len(sc.gitArgs); i++ {
		tok := strings.TrimSpace(sc.gitArgs[i])
		if tok == "" {
			continue
		}
		if !afterDoubleDash && tok == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(tok, "--") {
			if tok == "--all" || tok == "--amend" || tok == "--patch" ||
				tok == "--interactive" || tok == "--include" ||
				tok == "--pathspec-from-file" || strings.HasPrefix(tok, "--pathspec-from-file=") {
				return false
			}
			switch tok {
			case "--message", "--file", "--reuse-message", "--reedit-message",
				"--fixup", "--squash", "--author", "--date",
				"--cleanup", "--template", "--trailer":
				i++
			}
			continue
		}
		if !afterDoubleDash && tok != "-" && strings.HasPrefix(tok, "-") {
		shortLoop:
			for j := 1; j < len(tok); j++ {
				switch tok[j] {
				case 'a', 'i', 'p':
					return false
				case 'm', 'F', 'C', 'c', 't':
					if j == len(tok)-1 {
						i++
					}
					break shortLoop
				case 'S', 'u':
					break shortLoop
				}
			}
			continue
		}
		posPaths = append(posPaths, tok)
	}
	if len(posPaths) == 0 {
		return true
	}
	if len(posPaths) > maxGuardResolvedPaths {
		return false
	}
	tildeHome := resolveFirstTildeHome(opts)
	resolvedBytes := 0
	gitBase, baseExceeded := resolveGitAddBaseDir(resolvedRoot, resolvedRoot, sc.gitWorkDirs, tildeHome, opts.Platform, &resolvedBytes)
	if baseExceeded {
		return false
	}
	for _, rawPath := range posPaths {
		if !isWorkflowExemptGitPathspec(rawPath, resolvedRoot, gitBase, tildeHome, cfg, caseInsensitive, opts.Platform) {
			return false
		}
	}
	return true
}

func classifyWorkflowGitMutations(
	shellCmds []parsedShellCmd,
	resolvedRoot string,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive bool,
) workflowGitMutationClass {
	var out workflowGitMutationClass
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
			case "add", "stage":
				out.hasStage = true
				if !isWorkflowExemptGitAddCmd(sc, resolvedRoot, cfg, opts, caseInsensitive) {
					out.hasNonExemptStage = true
				}
			case "commit":
				out.hasCommit = true
				if !isWorkflowExemptGitCommitCmd(sc, resolvedRoot, cfg, opts, caseInsensitive) {
					out.hasNonExemptCommit = true
				}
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
		// Checkpoint commit phase allows staging/committing; generic ImplementationLocked below blocks coding.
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
				fmt.Sprintf("branch %q is in S10; only Project Mode exempt-only git add/commit for bar.exempt_review_files is permitted (Global Mode, wildcards, -a/--amend, and non-exempt paths are forbidden — reopen via S7A -> S4 if fixes are needed)", safeBranch),
			)
		}
	default:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowTransitionDenied,
			fmt.Sprintf("branch %q is in unsupported workflow phase %q; inspect state via 'stewardkit workflow status'", safeBranch, prescreens.RedactSecretsInText(state.Phase)),
		)
	}

	// Generic ImplementationLocked defense on coding writes/spawns (and commits/staging outside S6 or exempt-only S10).
	if state.ImplementationLocked && (isCodingAction || ((isCommitAction || isStageAction) && state.Phase != sweepreceipt.WorkflowPhaseS6 && !(state.Phase == sweepreceipt.WorkflowPhaseS10 && s10ExemptGitOnly))) {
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
	gitMut := classifyWorkflowGitMutations(shellCmds, resolvedRoot, cfg, opts, caseInsensitive)
	sawStewardkitRepoWrite, hasNonExemptStewardkitWrite := hasNonExemptStewardkitRepoWriteCmd(shellCmds, cfg, opts, caseInsensitive)
	exemptOnlyFallback := !sawStewardkitRepoWrite && hasRepoWriteCmd && len(insideRepoPaths) > 0 && !hasNonExemptPaths
	isCodingAction := hasNonExemptPaths || hasNonExemptStewardkitWrite || gitMut.hasTreeMutator || (!sawStewardkitRepoWrite && hasRepoWriteCmd && !exemptOnlyFallback)
	if !isCodingAction && !gitMut.hasCommit && !gitMut.hasStage {
		return nil, ""
	}
	s10ExemptGitOnly := cfg.Mode == config.ModeProject && !isCodingAction && (gitMut.hasStage || gitMut.hasCommit) && !gitMut.hasNonExemptStage && !gitMut.hasNonExemptCommit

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

// checkWorkflowDeliveryGate verifies DELIVERABLE/DELIVERED, monotonic history,
// tree-hash binding, and clean in_loop/post_loop tasks when a branch workflow
// state exists. Used by both checkEveryCommitPRReceiptWithAdvisory and
// checkDirectMergeReceipt (Defense #13).
func checkWorkflowDeliveryGate(
	resolvedRoot, branch, liveTreeHash string,
	cfg *config.Config,
	opts GuardOptions,
) (ok bool, detail string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || cfg.EffectiveWorkflow().StateMachine == "off" {
		return true, ""
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		_, branch = resolveBranchPureFS(resolvedRoot)
		branch = strings.TrimSpace(branch)
	}
	if branch == "" || strings.EqualFold(branch, "HEAD") {
		return false, fmt.Sprintf("%s: HEAD is detached or branch cannot be determined; check out a feature branch and run 'stewardkit workflow init'", sweepreceipt.ErrCodeWorkflowDetachedHead)
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil {
		return false, fmt.Sprintf("unable to inspect workflow state for %q: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error()))
	}
	if !found {
		return false, fmt.Sprintf("%s: no branch workflow exists for %q; run 'stewardkit workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch))
	}
	if merr := validateWorkflowHistoryMonotonic(state.History); merr != nil {
		return false, fmt.Sprintf("%s: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(merr.Error()))
	}
	if state.PlanMode == sweepreceipt.PlanModeDiscovery {
		return false, fmt.Sprintf("workflow branch %q is in plan_mode=discovery; promote to detailed before delivery", prescreens.RedactSecretsInText(branch))
	}
	if state.Phase != sweepreceipt.WorkflowPhaseS10 {
		return false, fmt.Sprintf("workflow branch %q is in phase=%s (commit_status=%s); advance to S10 (DELIVERABLE) before delivery", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(state.Phase), prescreens.RedactSecretsInText(state.CommitStatus))
	}
	if state.CommitStatus != sweepreceipt.CommitStatusDeliverable && state.CommitStatus != sweepreceipt.CommitStatusDelivered {
		return false, fmt.Sprintf("workflow branch %q is in commit_status=%s (phase=%s); advance to DELIVERABLE (S10) before delivery", prescreens.RedactSecretsInText(branch), state.CommitStatus, state.Phase)
	}
	wf := cfg.EffectiveWorkflow()
	inLoopTreeHash := ""
	if wf.SweepGate != "off" {
		inLoopTreeHash = strings.TrimSpace(liveTreeHash)
		if inLoopTreeHash != "" && strings.TrimSpace(state.BoundNonExemptTreeHash) != inLoopTreeHash {
			return false, fmt.Sprintf("workflow branch %q bound_non_exempt_tree_hash is missing or does not match live non_exempt_tree_hash", prescreens.RedactSecretsInText(branch))
		}
	}
	if clean, reason := allPreLoopTasksClean(state.Tasks); !clean {
		return false, reason
	}
	if clean, reason := allInLoopTasksClean(state.Tasks, inLoopTreeHash); !clean {
		return false, reason
	}
	if clean, reason := allPostLoopTasksClean(state.Tasks); !clean {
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

// extractDirectMergeSourceRefs performs a pure O(N) static argv scan over
// already-parsed mvdan.cc/sh/v3/syntax tokens to extract positional source refs
// and `--onto` target refs for `git merge`, `git cherry-pick`, and `git rebase`
// (zero custom shell lexing).
func extractDirectMergeSourceRefs(sub string, args []string) (posRefs []string, ontoRefs []string) {
	afterDoubleDash := false
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		if tok == "" {
			continue
		}
		if !afterDoubleDash && tok == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(tok, "-") {
			switch sub {
			case "merge":
				if tok == "-m" || tok == "--message" || tok == "-s" || tok == "--strategy" || tok == "-X" || tok == "--strategy-option" || tok == "-F" || tok == "--file" || tok == "--into-name" || tok == "--cleanup" {
					i++
				}
			case "cherry-pick":
				if tok == "-m" || tok == "--mainline" || tok == "-s" || tok == "--strategy" || tok == "-X" || tok == "--strategy-option" || tok == "--cleanup" {
					i++
				}
			case "rebase":
				if tok == "--onto" {
					if i+1 < len(args) {
						i++
						ontoRefs = append(ontoRefs, strings.TrimSpace(args[i]))
					} else {
						ontoRefs = append(ontoRefs, "")
					}
				} else if strings.HasPrefix(tok, "--onto=") {
					ontoRefs = append(ontoRefs, strings.TrimSpace(strings.TrimPrefix(tok, "--onto=")))
				} else if tok == "-s" || tok == "--strategy" || tok == "-X" || tok == "--strategy-option" || tok == "-x" || tok == "--exec" || tok == "--empty" || tok == "--whitespace" || tok == "-C" {
					i++
				}
			}
			continue
		}
		posRefs = append(posRefs, tok)
	}
	return posRefs, ontoRefs
}

func isDirectMergeCandidateCmd(sc parsedShellCmd) (subcmd string, ok bool) {
	if sc.bin != "git" {
		return "", false
	}
	sub := strings.ToLower(strings.TrimSpace(sc.gitSub))
	if sub != "merge" && sub != "cherry-pick" && sub != "rebase" {
		return "", false
	}
	if isGitMergeAbortOrContinue(sc.gitArgs) {
		return "", false
	}
	return sub, true
}

func extractGitSwitchOrCheckoutTargetBranch(sub string, args []string) (target string, ok bool) {
	if sub != "switch" && sub != "checkout" {
		return "", false
	}
	afterDoubleDash := false
	var positionals []string
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		if tok == "" {
			continue
		}
		if !afterDoubleDash && tok == "--" {
			if sub == "checkout" {
				return "", false
			}
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && tok != "-" && strings.HasPrefix(tok, "-") {
			switch sub {
			case "switch":
				if tok == "-c" || tok == "-C" ||
					tok == "--create" || tok == "--force-create" || tok == "--orphan" ||
					strings.HasPrefix(tok, "--create=") || strings.HasPrefix(tok, "--force-create=") || strings.HasPrefix(tok, "--orphan=") ||
					strings.HasPrefix(tok, "-c") || strings.HasPrefix(tok, "-C") {
					return "", false
				}
				if tok == "--conflict" {
					i++
				}
			case "checkout":
				if tok == "-b" || tok == "-B" || tok == "--orphan" ||
					strings.HasPrefix(tok, "--orphan=") ||
					strings.HasPrefix(tok, "-b") || strings.HasPrefix(tok, "-B") {
					return "", false
				}
				if tok == "--conflict" || tok == "-U" || tok == "--unified" || tok == "--inter-hunk-context" || tok == "--pathspec-from-file" {
					i++
				}
			}
			continue
		}
		positionals = append(positionals, tok)
	}
	if len(positionals) != 1 {
		return "", false
	}
	return positionals[0], true
}

func resolveDirectMergeCmdRefs(sc parsedShellCmd, targetsDefault bool, normDefault string, caseInsensitive bool) (isMerge bool, subcmd string, sourceRefs []string) {
	sub, ok := isDirectMergeCandidateCmd(sc)
	if !ok {
		return false, "", nil
	}
	posRefs, ontoRefs := extractDirectMergeSourceRefs(sub, sc.gitArgs)
	if sub == "rebase" && len(posRefs) == 2 {
		if normDefault != "" && branchNamesEqual(bareBranchNameFromRef(posRefs[1], caseInsensitive), normDefault, caseInsensitive) {
			if len(ontoRefs) > 0 {
				return true, sub, ontoRefs
			}
			return true, sub, []string{posRefs[0]}
		}
		return false, "", nil
	}
	if !targetsDefault {
		return false, "", nil
	}
	if sub == "rebase" && len(ontoRefs) > 0 {
		return true, sub, ontoRefs
	}
	return true, sub, posRefs
}

// resolveDirectMergeSourceBranch validates and normalizes a source ref for
// `git merge`, `git cherry-pick`, or `git rebase` onto `git.default_branch`
// (Defense #13). Rejects revspecs, @-aliases, raw OIDs, short SHAs,
// tags, non-branch refs, and self-merges of the default branch.
func resolveDirectMergeSourceBranch(
	ctx context.Context,
	resolvedRoot, rawRef, defaultBranch string,
	caseInsensitive bool,
) (branchName string, errReason string) {
	redactedRef := prescreens.RedactSecretsInText(rawRef)
	if gitutil.ValidateGitRef(rawRef) != nil {
		return "", fmt.Sprintf("has invalid source ref %q", redactedRef)
	}
	if strings.EqualFold(rawRef, "HEAD") {
		return "", "cannot verify ambiguous source ref HEAD"
	}
	if strings.HasPrefix(rawRef, "@") || strings.ContainsAny(rawRef, "~^:") || strings.Contains(rawRef, "@{") || strings.Contains(rawRef, "..") {
		return "", fmt.Sprintf("cannot verify revspec or @-alias source ref %q (pass an explicit branch ref)", redactedRef)
	}
	if oidHexRE.MatchString(rawRef) {
		return "", fmt.Sprintf("cannot verify raw commit OID source ref %q (pass an explicit branch ref)", redactedRef)
	}
	if hasRefPrefix(rawRef, "refs/", caseInsensitive) &&
		!hasRefPrefix(rawRef, "refs/heads/", caseInsensitive) &&
		!hasRefPrefix(rawRef, "refs/remotes/", caseInsensitive) {
		return "", fmt.Sprintf("cannot verify non-branch source ref %q (expected refs/heads/* or refs/remotes/*)", redactedRef)
	}

	branchName = bareBranchNameFromRef(rawRef, caseInsensitive)
	if resolvedRoot != "" {
		if ctx == nil {
			ctx = context.Background()
		}
		formatRunErr := func(runErr error, stderr string) string {
			detail := gitutil.FormatGitErrDetail(runErr, stderr)
			if detail == "" && ctx.Err() != nil {
				detail = prescreens.RedactSecretsInText(ctx.Err().Error())
			}
			return fmt.Sprintf("unable to resolve source ref %q: %s", redactedRef, detail)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Sprintf("unable to resolve source ref %q: %s", redactedRef, prescreens.RedactSecretsInText(ctxErr.Error()))
		}
		symRes, symErr := gitutil.RunGit(ctx, resolvedRoot, "rev-parse", "--symbolic-full-name", "--verify", "--quiet", rawRef)
		if ctx.Err() != nil || (symErr != nil && symRes.ExitCode < 0) {
			return "", formatRunErr(symErr, symRes.Stderr)
		}
		symFull := strings.TrimSpace(symRes.Stdout)
		if symErr == nil && symFull != "" {
			if !strings.HasPrefix(symFull, "refs/heads/") && !strings.HasPrefix(symFull, "refs/remotes/") {
				return "", fmt.Sprintf("cannot verify non-branch source ref %q (resolved to %q; expected refs/heads/* or refs/remotes/*)", redactedRef, prescreens.RedactSecretsInText(symFull))
			}
			normBranch, normErr := gitutil.NormalizeBaseBranchName(ctx, resolvedRoot, rawRef)
			if normErr != nil || strings.TrimSpace(normBranch) == "" || strings.EqualFold(strings.TrimSpace(normBranch), "HEAD") {
				return "", fmt.Sprintf("unable to normalize source branch ref %q", redactedRef)
			}
			branchName = strings.TrimSpace(normBranch)
		} else {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", fmt.Sprintf("unable to resolve source ref %q: %s", redactedRef, prescreens.RedactSecretsInText(ctxErr.Error()))
			}
			commitRes, commitErr := gitutil.RunGit(ctx, resolvedRoot, "rev-parse", "--verify", "--quiet", rawRef+"^{commit}")
			if ctx.Err() != nil || (commitErr != nil && commitRes.ExitCode < 0) {
				return "", formatRunErr(commitErr, commitRes.Stderr)
			}
			if commitErr == nil && oidHexRE.MatchString(strings.TrimSpace(commitRes.Stdout)) {
				return "", fmt.Sprintf("source ref %q resolved to a commit without a branch ref (pass an explicit branch ref)", redactedRef)
			}
		}
	}

	normDefault, normErr := normalizeDefaultBranchName(ctx, resolvedRoot, defaultBranch, caseInsensitive)
	if normErr != nil {
		return "", fmt.Sprintf("unable to normalize default branch %q: %s", prescreens.RedactSecretsInText(defaultBranch), prescreens.SanitizeSubprocessErrorText(normErr.Error()))
	}
	if normDefault != "" && branchNamesEqual(branchName, normDefault, caseInsensitive) {
		return "", fmt.Sprintf("cannot use default branch %q as source ref", prescreens.RedactSecretsInText(defaultBranch))
	}
	return branchName, ""
}

// checkDirectMergeReceipt implements Defense #13: gates `git merge`,
// `git cherry-pick`, and `git rebase` onto `git.default_branch` when
// `workflow.sweep_gate != "off"` or `workflow.state_machine != "off"`,
// routing sweep-receipt and workflow-state issues under their sovereign policies.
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
	wf := cfg.EffectiveWorkflow()
	if wf.SweepGate == "off" && wf.StateMachine == "off" {
		return nil, ""
	}
	defaultBranch := strings.TrimSpace(cfg.Git.DefaultBranch)
	if defaultBranch == "" {
		return nil, ""
	}
	firstCandidateSub := ""
	for _, sc := range shellCmds {
		if sub, ok := isDirectMergeCandidateCmd(sc); ok {
			firstCandidateSub = sub
			break
		}
	}
	if firstCandidateSub == "" {
		return nil, ""
	}
	_, curBranch := resolveBranchPureFS(resolvedRoot)
	type directMergeRef struct {
		rawRef     string
		branchName string
	}
	var (
		hasMerge      bool
		mergeSub      string
		sweepProblems []string
		wfProblems    []string
		refs          []directMergeRef
		seenRefs      = make(map[string]bool)
	)
	recordUnverifiable := func(msg string) {
		if wf.SweepGate != "off" {
			sweepProblems = append(sweepProblems, msg)
		}
		if wf.StateMachine != "off" {
			wfProblems = append(wfProblems, msg)
		}
	}
	normDefault, normErr := normalizeDefaultBranchName(ctx, resolvedRoot, defaultBranch, caseInsensitive)
	if normErr != nil {
		hasMerge = true
		mergeSub = firstCandidateSub
		recordUnverifiable(fmt.Sprintf(
			"git %s onto %s: unable to normalize default branch %q: %s",
			firstCandidateSub,
			prescreens.RedactSecretsInText(defaultBranch),
			prescreens.RedactSecretsInText(defaultBranch),
			prescreens.SanitizeSubprocessErrorText(normErr.Error()),
		))
	} else {
		targetsDefault := curBranch != "" && normDefault != "" && branchNamesEqual(curBranch, normDefault, caseInsensitive)
		for _, sc := range shellCmds {
			if sc.bin == "git" {
				if s := strings.ToLower(strings.TrimSpace(sc.gitSub)); s == "switch" || s == "checkout" {
					if target, ok := extractGitSwitchOrCheckoutTargetBranch(s, sc.gitArgs); ok &&
						normDefault != "" &&
						branchNamesEqual(bareBranchNameFromRef(target, caseInsensitive), normDefault, caseInsensitive) {
						targetsDefault = true
					}
					continue
				}
			}
			ok, sub, cmdRefs := resolveDirectMergeCmdRefs(sc, targetsDefault, normDefault, caseInsensitive)
			if !ok {
				continue
			}
			hasMerge = true
			if mergeSub == "" {
				mergeSub = sub
			}
			if len(cmdRefs) == 0 {
				recordUnverifiable(fmt.Sprintf("git %s onto %s is missing an explicit source ref", sub, prescreens.RedactSecretsInText(defaultBranch)))
				continue
			}
			for _, r := range cmdRefs {
				branchName, errReason := resolveDirectMergeSourceBranch(ctx, resolvedRoot, r, defaultBranch, caseInsensitive)
				if errReason != "" {
					recordUnverifiable(fmt.Sprintf("git %s onto %s %s", sub, prescreens.RedactSecretsInText(defaultBranch), errReason))
					continue
				}
				if !seenRefs[r] {
					seenRefs[r] = true
					refs = append(refs, directMergeRef{rawRef: r, branchName: branchName})
				}
			}
		}
	}
	if !hasMerge {
		return nil, ""
	}

	wfChecked := make(map[string]bool)
	for _, dr := range refs {
		prefix := ""
		if len(refs) > 1 {
			prefix = fmt.Sprintf("ref %q: ", prescreens.RedactSecretsInText(dr.rawRef))
		}
		liveTreeHash := ""
		if wf.SweepGate != "off" {
			verifyOpts := sweepreceipt.VerifyOptions{
				BaseRef:      cfg.Git.DefaultBranch,
				HeadRef:      dr.rawRef,
				TargetBranch: dr.branchName,
				HomeDir:      opts.HomeDir,
				Config:       cfg,
				Env:          opts.Env,
				Platform:     opts.Platform,
			}
			vRes, err := sweepreceipt.VerifyReceipt(ctx, resolvedRoot, verifyOpts)
			if vRes != nil {
				liveTreeHash = vRes.NonExemptTreeHash
			}
			if err != nil {
				sweepProblems = append(sweepProblems, prefix+prescreens.RedactSecretsInText(err.Error()))
			} else if vRes == nil || !vRes.OK {
				if vRes != nil && len(vRes.Issues) > 0 {
					sweepProblems = append(sweepProblems, prefix+strings.Join(prescreens.RedactStringSlice(vRes.Issues), "; "))
				} else {
					sweepProblems = append(sweepProblems, prefix+"sweep receipt is missing or unclean")
				}
			}
		}
		if wf.StateMachine != "off" {
			wfKey := dr.branchName + "\x00" + liveTreeHash
			if !wfChecked[wfKey] {
				wfChecked[wfKey] = true
				if wfOK, wfDetail := checkWorkflowDeliveryGate(resolvedRoot, dr.branchName, liveTreeHash, cfg, opts); !wfOK && wfDetail != "" {
					wfProblems = append(wfProblems, prefix+wfDetail)
				}
			}
		}
	}

	var advisories []string
	if len(sweepProblems) > 0 {
		sweepDetail := strings.Join(sweepProblems, " | ")
		if wf.SweepGate == "advisory" {
			advisories = append(advisories, fmt.Sprintf("Direct-merge sweep advisory (git %s onto %s): %s", mergeSub, prescreens.RedactSecretsInText(cfg.Git.DefaultBranch), sweepDetail))
		} else {
			reqs = append(reqs, requiredAllowOnce{
				action: sweepreceipt.AllowActionGitMutate,
				rule:   "direct_merge_unverified",
				reason: fmt.Sprintf(
					"direct-merge blocked (git %s onto %s): %s; complete a clean review sweep ('stewardkit sweep-prep' + 'stewardkit sweep-stamp') or grant a single-use exception via '%s'",
					mergeSub,
					prescreens.RedactSecretsInText(cfg.Git.DefaultBranch),
					sweepDetail,
					formatAllowOnceCmd(resolvedRoot, sweepreceipt.AllowActionGitMutate),
				),
			})
		}
	}
	if len(wfProblems) > 0 {
		wfDetail := strings.Join(wfProblems, " | ")
		if wf.StateMachine == "advisory" {
			advisories = append(advisories, fmt.Sprintf("Direct-merge workflow advisory (git %s onto %s): %s", mergeSub, prescreens.RedactSecretsInText(cfg.Git.DefaultBranch), wfDetail))
		} else {
			reqs = append(reqs, requiredAllowOnce{
				action: sweepreceipt.AllowActionWorkflowOverride,
				rule:   "workflow_delivery_blocked",
				reason: fmt.Sprintf(
					"direct-merge workflow blocked (git %s onto %s): %s; advance branch workflow to DELIVERABLE (S10) or grant an owner-terminal-only exception via '%s'",
					mergeSub,
					prescreens.RedactSecretsInText(cfg.Git.DefaultBranch),
					wfDetail,
					formatWorkflowOverrideHint(resolvedRoot),
				),
			})
		}
	}
	return reqs, joinWorkflowAdvisories(advisories...)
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
			return fmt.Errorf("history[%d] timestamp (%s) precedes history[%d] (%s) (non-monotonic workflow history)", i, e.Timestamp, i-1, history[i-1].Timestamp)
		}
		prev = ts
	}
	return nil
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
	normDefault, normErr := normalizeDefaultBranchName(ctx, gitTop, defaultBranch, caseInsensitive)
	if normErr != nil {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: checks.StatusFail,
			Detail: fmt.Sprintf("unable to normalize default branch %q: %s", prescreens.RedactSecretsInText(defaultBranch), prescreens.SanitizeSubprocessErrorText(normErr.Error())),
		}
	}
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
	ctx context.Context,
	resolvedRepo, gitTop string,
	cfg *config.Config,
	defaultBranch string,
	explicitBaseSet, caseInsensitive, selfRefPush bool,
	metaByUpdate map[prePushUpdateKey]prePushBranchMeta,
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
		var normErr error
		normDefault, normErr = normalizeDefaultBranchName(ctx, gitTop, defaultBranch, caseInsensitive)
		if normErr != nil {
			return &checks.CheckResult{
				Name:   "workflow_state",
				Status: checks.StatusFail,
				Detail: fmt.Sprintf("unable to normalize default branch %q: %s", prescreens.RedactSecretsInText(defaultBranch), prescreens.SanitizeSubprocessErrorText(normErr.Error())),
			}
		}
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

	_, repoSubpath := gitutil.ResolveRepoSubpath(gitTop, resolvedRepo)
	var exemptPatterns []string
	if cfg.Mode == config.ModeProject {
		exemptPatterns = prescreens.NormalizeExemptPatterns(cfg.Bar.ExemptReviewFiles)
	}
	type cachedCommitTS struct {
		ts        time.Time
		errDetail string
		fatal     bool
		reported  bool
	}
	commitTSCache := make(map[string]cachedCommitTS)
	lookupCommitTS := func(sha string) cachedCommitTS {
		if entry, ok := commitTSCache[sha]; ok {
			return entry
		}
		var entry cachedCommitTS
		if ctx != nil && ctx.Err() != nil {
			entry.errDetail = prescreens.RedactSecretsInText(ctx.Err().Error())
			entry.fatal = true
		} else if tsRes, tsErr := gitutil.RunGit(ctx, gitTop, "log", "-1", "--format=%cI", sha); (ctx != nil && ctx.Err() != nil) || (tsErr != nil && tsRes.ExitCode < 0) {
			entry.errDetail = gitutil.FormatGitErrDetail(tsErr, tsRes.Stderr)
			if entry.errDetail == "" && ctx != nil && ctx.Err() != nil {
				entry.errDetail = prescreens.RedactSecretsInText(ctx.Err().Error())
			}
			entry.fatal = true
		} else if tsErr != nil {
			entry.errDetail = gitutil.FormatGitErrDetail(tsErr, tsRes.Stderr)
		} else {
			rawTS := strings.TrimSpace(tsRes.Stdout)
			if parsed, perr := time.Parse(time.RFC3339Nano, rawTS); perr == nil {
				entry.ts = parsed.UTC()
			} else if parsed, perr := time.Parse(time.RFC3339, rawTS); perr == nil {
				entry.ts = parsed.UTC()
			} else {
				entry.errDetail = fmt.Sprintf("unparseable commit timestamp %q", prescreens.RedactSecretsInText(rawTS))
			}
		}
		commitTSCache[sha] = entry
		return entry
	}

	type cachedWFState struct {
		state *sweepreceipt.BranchWorkflowState
		found bool
		err   error
	}
	stateCache := make(map[string]cachedWFState, len(branchUpdates))
	skippedDefaultCount := 0
	for _, u := range branchUpdates {
		isLocalDefault, localBranch, lbErr := isPrePushLocalDefaultBranch(ctx, gitTop, u, normDefault, explicitBaseSet, caseInsensitive)
		if lbErr != nil {
			addProblem(true, fmt.Sprintf("unable to resolve local branch: %s", prescreens.SanitizeSubprocessErrorText(lbErr.Error())))
			continue
		}
		if isLocalDefault {
			skippedDefaultCount++
			continue
		}
		if localBranch == "" {
			enforceSM := wf.StateMachine == "enforce"
			if isDetachedPrePushLocalRef(u.LocalRef, caseInsensitive) {
				addProblem(enforceSM, fmt.Sprintf("%s: %s (detached HEAD local ref cannot skip workflow state)", prescreens.RedactSecretsInText(u.RemoteRef), sweepreceipt.ErrCodeWorkflowDetachedHead))
			} else {
				addProblem(enforceSM, fmt.Sprintf("%s: %s (non-branch local ref %q cannot skip workflow state)", prescreens.RedactSecretsInText(u.RemoteRef), sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(u.LocalRef)))
			}
			continue
		}
		branch := localBranch
		meta := metaByUpdate[prePushUpdateKeyFor(u, localBranch, caseInsensitive)]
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
		if merr := validateWorkflowHistoryMonotonic(state.History); merr != nil {
			addProblem(true, fmt.Sprintf("%s: %s", prescreens.RedactSecretsInText(branch), merr.Error()))
			continue
		}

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
			safeSHA := prescreens.RedactSecretsInText(u.LocalSHA)
			// Read commit timestamp for Defense #9 (no backfilled S8 VerifiedAt timestamps).
			tipEntry := lookupCommitTS(u.LocalSHA)
			if tipEntry.fatal && !tipEntry.reported {
				tipEntry.reported = true
				commitTSCache[u.LocalSHA] = tipEntry
				addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify commit timestamp for %q: %s", safeBranch, safeSHA, tipEntry.errDetail))
			}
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
					continue
				}
				rawVerified := strings.TrimSpace(t.VerifiedAt)
				if rawVerified == "" {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q is missing verified_at timestamp", safeBranch, safeTaskID))
					continue
				}
				vTS, verr := time.Parse(time.RFC3339Nano, rawVerified)
				if verr != nil {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q has invalid verified_at timestamp", safeBranch, safeTaskID))
					continue
				}
				boundHead := strings.TrimSpace(t.BoundHeadSHA)
				targetSHA := u.LocalSHA
				if boundHead != "" && !strings.EqualFold(boundHead, u.LocalSHA) {
					if !oidHexRE.MatchString(boundHead) {
						addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q has invalid bound_head_sha %q", safeBranch, safeTaskID, prescreens.RedactSecretsInText(boundHead)))
						continue
					}
					if ctx != nil && ctx.Err() != nil {
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify ancestry for in_loop task %q bound_head_sha %q: %s", safeBranch, safeTaskID, prescreens.RedactSecretsInText(boundHead), prescreens.RedactSecretsInText(ctx.Err().Error())))
						continue
					}
					ancRes, ancErr := gitutil.RunGit(ctx, gitTop, "merge-base", "--is-ancestor", boundHead, u.LocalSHA)
					if (ctx != nil && ctx.Err() != nil) || (ancErr != nil && ancRes.ExitCode < 0) {
						detail := gitutil.FormatGitErrDetail(ancErr, ancRes.Stderr)
						if detail == "" && ctx != nil && ctx.Err() != nil {
							detail = prescreens.RedactSecretsInText(ctx.Err().Error())
						}
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify ancestry for in_loop task %q bound_head_sha %q: %s", safeBranch, safeTaskID, prescreens.RedactSecretsInText(boundHead), detail))
						continue
					}
					if ancErr != nil {
						addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q bound_head_sha %q is not an ancestor of pushed commit %q", safeBranch, safeTaskID, prescreens.RedactSecretsInText(boundHead), safeSHA))
						continue
					}
					if ctx != nil && ctx.Err() != nil {
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify diff between %q and %q for in_loop task %q: %s", safeBranch, prescreens.RedactSecretsInText(boundHead), safeSHA, safeTaskID, prescreens.RedactSecretsInText(ctx.Err().Error())))
						continue
					}
					diffRes, diffErr := gitutil.RunGit(ctx, gitTop, "-c", "core.quotepath=false", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--name-only", "--no-renames", "-z", boundHead, u.LocalSHA)
					if (ctx != nil && ctx.Err() != nil) || diffErr != nil {
						detail := gitutil.FormatGitErrDetail(diffErr, diffRes.Stderr)
						if detail == "" && ctx != nil && ctx.Err() != nil {
							detail = prescreens.RedactSecretsInText(ctx.Err().Error())
						}
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify diff between %q and %q for in_loop task %q: %s", safeBranch, prescreens.RedactSecretsInText(boundHead), safeSHA, safeTaskID, detail))
						continue
					}
					nonExemptFound := false
					for _, rawPath := range strings.Split(diffRes.Stdout, "\x00") {
						if rawPath == "" {
							continue
						}
						repoRel, inRepo := rawPath, true
						if repoSubpath != "" {
							repoRel, inRepo = gitutil.ToRepoRel(rawPath, repoSubpath, caseInsensitive)
						}
						if !inRepo {
							continue
						}
						if cfg.Mode != config.ModeProject || !prescreens.IsPathExempt(repoRel, exemptPatterns) {
							addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q bound_head_sha %q differs from pushed commit %q in non-exempt path %q", safeBranch, safeTaskID, prescreens.RedactSecretsInText(boundHead), safeSHA, prescreens.RedactSecretsInText(rawPath)))
							nonExemptFound = true
						}
					}
					if nonExemptFound {
						continue
					}
					targetSHA = boundHead
				}
				targetEntry := lookupCommitTS(targetSHA)
				if targetEntry.ts.IsZero() {
					if !targetEntry.reported {
						targetEntry.reported = true
						commitTSCache[targetSHA] = targetEntry
						detail := targetEntry.errDetail
						if detail == "" {
							detail = "commit timestamp unavailable"
						}
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify commit timestamp for %q against in_loop task %q: %s", safeBranch, prescreens.RedactSecretsInText(targetSHA), safeTaskID, detail))
					}
				} else if vTS.Before(targetEntry.ts) {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q verified_at (%s) precedes commit timestamp (%s) (backfilled stamp)", safeBranch, safeTaskID, rawVerified, targetEntry.ts.Format(time.RFC3339Nano)))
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
