package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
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
	if cfg.EffectiveWorkflow().PlanConfirmation == "off" || cfg.Hygiene.AllowAgentAllowOnce {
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

func resolveStewardkitGuardHomeFlag(rawHome, resolvedRoot, effectiveCwd, tildeHome, platform string) (string, bool) {
	trimmed := strings.TrimSpace(rawHome)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", false
	}
	expanded, err := expandGuardUserPath(trimmed, tildeHome)
	if err != nil || strings.TrimSpace(expanded) == "" || strings.ContainsRune(expanded, 0) {
		return "", false
	}
	if !filepath.IsAbs(expanded) && !fsutil.IsAnchoredPath(expanded) {
		base := effectiveCwd
		if strings.TrimSpace(base) == "" {
			base = resolvedRoot
		}
		if strings.TrimSpace(base) == "" {
			return "", false
		}
		if isWinPlatform(platform) {
			expanded = fsutil.JoinPreservingRaw(base, expanded)
		} else {
			expanded = fsutil.JoinPreservingRawSegments(base, fsutil.SplitRawSegmentsOS(expanded))
		}
	}
	canon := canonicalizePathForPlatform(expanded, platform)
	if strings.TrimSpace(canon) == "" {
		return "", false
	}
	return canon, true
}

func withGuardHomeOverride(opts GuardOptions, resolvedHome string) GuardOptions {
	out := opts
	out.HomeDir = resolvedHome
	out.Config = nil
	if opts.Env != nil {
		envCopy := make(map[string]string, len(opts.Env))
		for k, v := range opts.Env {
			switch strings.ToUpper(k) {
			case "XDG_CONFIG_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA":
				trimmed := strings.TrimSpace(v)
				if trimmed == "" {
					continue
				}
				cand := canonicalizePathForPlatform(trimmed, opts.Platform)
				if cand != "" && fsutil.IsWithinRoot(resolvedHome, cand) {
					envCopy[k] = v
				}
			default:
				envCopy[k] = v
			}
		}
		out.Env = envCopy
	}
	return out
}

func checkWorkflowConfirmStopLatch(
	shellCmds []parsedShellCmd,
	resolvedRoot, effectiveCwd, tildeHome string,
	hasChdir bool,
	cfg *config.Config,
	event, effectiveFormat string,
	opts GuardOptions,
) *GuardDecision {
	if !IsLeadStopCapableFormat(effectiveFormat) {
		return nil
	}
	fallbackMode := config.ModeProject
	if cfg != nil && cfg.Mode != "" {
		fallbackMode = cfg.Mode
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
				fallbackMode,
				event,
				"workflow_plan_confirm_pending",
				"cannot safely verify workflow plan-confirmation stop latch when command changes directory (cd/pushd/popd) alongside 'stewardkit workflow confirm'; invoke with an explicit positional repo path without cd, or have the owner run 'stewardkit workflow confirm --owner-approved' in their terminal",
			)
		}
		repoArg := stewardkitPositionalRepo(parsed, 2)
		targetRoot := resolveStewardkitBaseDir(resolvedRoot, effectiveCwd, repoArg, tildeHome, opts.Platform)
		if strings.TrimSpace(targetRoot) == "" {
			return denyGuardDecision(
				fallbackMode,
				event,
				"workflow_plan_confirm_pending",
				"cannot resolve target repository root for 'stewardkit workflow confirm'; failing closed while verifying workflow plan-confirmation stop latch",
			)
		}
		targetOpts := opts
		homeOverride := false
		if strings.TrimSpace(parsed.homeFlag) != "" {
			resolvedHome, ok := resolveStewardkitGuardHomeFlag(parsed.homeFlag, resolvedRoot, effectiveCwd, tildeHome, opts.Platform)
			if !ok {
				return denyGuardDecision(
					fallbackMode,
					event,
					"workflow_plan_confirm_pending",
					"cannot resolve --home directory for 'stewardkit workflow confirm'; failing closed while verifying workflow plan-confirmation stop latch",
				)
			}
			targetOpts = withGuardHomeOverride(opts, resolvedHome)
			homeOverride = true
		}
		targetCfg := cfg
		ca := filepath.Clean(targetRoot)
		cb := filepath.Clean(resolvedRoot)
		sameRoot := resolvedRoot != "" && (ca == cb || (isCaseInsensitivePlatform(opts.Platform) && strings.EqualFold(ca, cb)))
		if targetCfg == nil || !sameRoot || homeOverride {
			loaded, lerr := config.Load(context.Background(), targetRoot, config.LoadOptions{
				HomeDir:  targetOpts.HomeDir,
				Env:      targetOpts.Env,
				Platform: targetOpts.Platform,
			})
			if lerr != nil {
				return denyGuardDecision(
					fallbackMode,
					event,
					"workflow_plan_confirm_pending",
					fmt.Sprintf("unable to load config for 'stewardkit workflow confirm' target (%s); failing closed", prescreens.RedactSecretsInText(lerr.Error())),
				)
			}
			targetCfg = loaded
		}
		targetOpts.Config = targetCfg
		if targetCfg == nil || targetCfg.Mode == config.ModeExcluded {
			continue
		}
		wf := targetCfg.EffectiveWorkflow()
		if wf.PlanConfirmation == "off" || targetCfg.Hygiene.AllowAgentAllowOnce {
			continue
		}
		branch := strings.TrimSpace(extractStewardkitBranchFlag(sc.rawArgs))
		if branch == "" {
			_, branch = resolveBranchPureFS(targetRoot)
		}
		if branch == "" {
			continue
		}
		state, found, err := readWorkflowStatePureFS(targetRoot, branch, targetCfg, targetOpts)
		if err != nil {
			return denyGuardDecision(
				targetCfg.Mode,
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
		if marker, ok := readWorkflowConfirmStopMarkerPureFS(targetRoot, branchKey, targetCfg, targetOpts); ok {
			stoppedAt, sErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(marker.StoppedAt))
			updatedAt, uErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(state.UpdatedAt))
			if sErr == nil && uErr == nil && !stoppedAt.Before(updatedAt) && marker.PlanSHA256 == state.PlanSHA256 {
				continue
			}
		}
		return denyGuardDecision(
			targetCfg.Mode,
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
	branch := ""
	for i := 0; i < len(rawArgs); i++ {
		tok := rawArgs[i]
		if tok == "--" {
			break
		}
		if strings.EqualFold(tok, "--branch") {
			if i+1 < len(rawArgs) {
				branch = strings.TrimSpace(rawArgs[i+1])
				i++
			} else {
				branch = ""
			}
			continue
		}
		if rawName, val, hasEq := strings.Cut(tok, "="); hasEq && strings.EqualFold(rawName, "--branch") {
			branch = strings.TrimSpace(val)
			continue
		}
		if stewardkitValueFlags[tok] || (strings.HasPrefix(tok, "--") && stewardkitValueFlags[strings.ToLower(tok)]) {
			if i+1 < len(rawArgs) {
				i++
			}
		}
	}
	return branch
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

type resolvedGitTarget struct {
	root         string
	cfg          *config.Config
	opts         GuardOptions
	nonGitGlobal bool
	sameStore    bool
	unresolvable bool
	errDetail    string
}

func resolveGitCommandTarget(
	resolvedRoot, effectiveCwd string,
	workDirs []string,
	tildeHome string,
	cfg *config.Config,
	opts GuardOptions,
	nonGitGlobal bool,
) resolvedGitTarget {
	if !hasNonEmptyWorkDir(workDirs) {
		return resolvedGitTarget{
			root:         resolvedRoot,
			cfg:          cfg,
			opts:         opts,
			nonGitGlobal: nonGitGlobal,
			sameStore:    true,
		}
	}
	resolvedBytes := 0
	gitBase, exceeded := resolveGitAddBaseDir(resolvedRoot, effectiveCwd, workDirs, tildeHome, opts.Platform, &resolvedBytes)
	if exceeded || strings.TrimSpace(gitBase) == "" || strings.ContainsRune(gitBase, 0) {
		return resolvedGitTarget{
			unresolvable: true,
			errDetail:    "cannot resolve 'git -C' target directory",
		}
	}
	simWinPath := isWinPlatform(opts.Platform) && runtime.GOOS != "windows" && fsutil.IsAnchoredPath(gitBase) && !filepath.IsAbs(gitBase)
	if !simWinPath {
		resolvedBase, rerr := fsutil.ResolveDirStrictCycles(gitBase)
		if rerr != nil {
			return resolvedGitTarget{
				unresolvable: true,
				errDetail:    fmt.Sprintf("cannot resolve 'git -C' target directory %q", prescreens.RedactSecretsInText(gitBase)),
			}
		}
		info, serr := os.Stat(resolvedBase)
		if serr != nil || !info.IsDir() {
			return resolvedGitTarget{
				unresolvable: true,
				errDetail:    fmt.Sprintf("cannot resolve 'git -C' target directory %q", prescreens.RedactSecretsInText(gitBase)),
			}
		}
		gitBase = resolvedBase
	}
	targetRoot := gitBase
	if !simWinPath {
		if found, ferr := config.FindRepoRoot(gitBase); ferr == nil && found != "" {
			targetRoot = found
		}
	}
	ca := filepath.Clean(targetRoot)
	cb := filepath.Clean(resolvedRoot)
	sameRoot := !nonGitGlobal && resolvedRoot != "" && (ca == cb || (isCaseInsensitivePlatform(opts.Platform) && strings.EqualFold(ca, cb)))
	targetCfg := cfg
	if !sameRoot || targetCfg == nil {
		loaded, lerr := config.Load(context.Background(), targetRoot, config.LoadOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		})
		if lerr != nil {
			return resolvedGitTarget{
				unresolvable: true,
				errDetail:    fmt.Sprintf("unable to load config for 'git -C' target (%s)", prescreens.RedactSecretsInText(lerr.Error())),
			}
		}
		targetCfg = loaded
	}
	targetNonGit := false
	if targetCfg != nil && targetCfg.Mode == config.ModeGlobal {
		gitRoot := ""
		if !simWinPath {
			gitRoot = gitutil.FindGitRootPureFS(targetRoot)
		}
		if gitRoot == "" {
			targetNonGit = true
		} else {
			targetRoot = gitRoot
		}
	}
	sameStore := sameRoot
	if !sameStore && !nonGitGlobal && !targetNonGit && resolvedRoot != "" && targetRoot != "" {
		resolveOpts := config.ResolveOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		}
		cwdRepo := resolvedRoot
		if cfg != nil && cfg.Mode == config.ModeGlobal {
			if gitRoot := gitutil.FindGitRootPureFS(resolvedRoot); gitRoot != "" {
				cwdRepo = gitRoot
			}
		}
		cwdStore, cerr := config.ExternalStateDir(cwdRepo, resolveOpts)
		tgtStore, terr := config.ExternalStateDir(targetRoot, resolveOpts)
		if cerr == nil && terr == nil && cwdStore != "" && tgtStore != "" {
			sa := filepath.Clean(cwdStore)
			sb := filepath.Clean(tgtStore)
			sameStore = sa == sb || (isCaseInsensitivePlatform(opts.Platform) && strings.EqualFold(sa, sb))
		}
	}
	targetOpts := opts
	targetOpts.Config = targetCfg
	return resolvedGitTarget{
		root:         targetRoot,
		cfg:          targetCfg,
		opts:         targetOpts,
		nonGitGlobal: targetNonGit,
		sameStore:    sameStore,
	}
}

func isNonExemptGitMutationCmd(sc parsedShellCmd) bool {
	if sc.bin != "git" || !isMutatingGitSubcommand(sc.gitSub, sc.gitArgs) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(sc.gitSub)) {
	case "push", "fetch", "pull", "switch", "checkout", "branch", "tag", "stash", "worktree":
		// Branch/push lifecycle commands are governed separately (e.g. sweep_gate / default_branch).
		return false
	case "merge", "cherry-pick", "rebase":
		// Direct-merge onto default branch is gated by checkDirectMergeReceipt.
		return false
	default:
		return true
	}
}

func hasWorkflowChdirSensitiveCmd(cmds []parsedShellCmd) bool {
	for _, sc := range cmds {
		switch sc.bin {
		case "stewardkit":
			parsed := parseStewardkitCommand(sc.rawArgs)
			if !parsed.help && len(parsed.positionals) >= 2 &&
				strings.EqualFold(parsed.positionals[0], "hooks") &&
				strings.EqualFold(parsed.positionals[1], "allow-once") {
				return true
			}
		case "git":
			sub := strings.ToLower(strings.TrimSpace(sc.gitSub))
			if (sub == "merge" || sub == "cherry-pick" || sub == "rebase") && !isGitMergeAbortOrContinue(sc.gitArgs) {
				return true
			}
			if sub == "checkout" || sub == "switch" {
				return true
			}
			if isNonExemptGitMutationCmd(sc) {
				return true
			}
		case "gh":
			if isDelivery, _, _, _ := parseEveryCommitPRDeliveryCommand(sc.rawArgs); isDelivery {
				return true
			}
			if isMutatingGhPRCommand(sc.rawArgs) {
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
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil, ""
	}
	if !isCodingAction && !isCommitAction && !isMutatingAction {
		return nil, ""
	}
	if strings.TrimSpace(branch) == "" {
		return evaluateWorkflowStateWithLoaded(resolvedRoot, branch, nil, false, nil, cfg, isCodingAction, isCommitAction, isMutatingAction)
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	return evaluateWorkflowStateWithLoaded(resolvedRoot, branch, state, found, err, cfg, isCodingAction, isCommitAction, isMutatingAction)
}

func evaluateWorkflowStateWithLoaded(
	resolvedRoot, branch string,
	state *sweepreceipt.BranchWorkflowState,
	found bool,
	err error,
	cfg *config.Config,
	isCodingAction bool,
	isCommitAction bool,
	isMutatingAction bool,
) (reqAllow *requiredAllowOnce, advisory string) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || resolvedRoot == "" {
		return nil, ""
	}
	wf := cfg.EffectiveWorkflow()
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

	// Defense #3: discovery mode blocks all coding/commit actions until promoted to detailed.
	if state.PlanMode == sweepreceipt.PlanModeDiscovery && (isCodingAction || isCommitAction) {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowDiscoveryMode,
			fmt.Sprintf("branch %q is in plan_mode=discovery; promote via 'stewardkit workflow plan --mode detailed' before editing or committing code", safeBranch),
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
			fmt.Sprintf("branch %q is in %s; repo code edits, coding spawns, and mutating git commits are forbidden until advancing out of %s", safeBranch, state.Phase, state.Phase),
		)
	}

	// Defense #8: S3, S7A, S7B lock implementation until Architect spec / triage unlock S4.
	if state.Phase == sweepreceipt.WorkflowPhaseS3 || state.Phase == sweepreceipt.WorkflowPhaseS7A || state.Phase == sweepreceipt.WorkflowPhaseS7B {
		if isCodingAction || isCommitAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowImplLocked,
				fmt.Sprintf("branch %q is in %s with implementation locked; complete %s and advance to S4 before coding", safeBranch, state.Phase, state.Phase),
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
	if state.ImplementationLocked && isCodingAction {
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
	resolvedRoot, effectiveCwd, tildeHome string,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
) (reqs []requiredAllowOnce, advisory string) {
	var advisories []string

	// Part A: CWD / resolvedRoot checks (non-`-C` git mutations, file writes, stewardkit writes).
	if !nonGitGlobal && resolvedRoot != "" && cfg != nil && cfg.Mode != config.ModeExcluded && cfg.EffectiveWorkflow().StateMachine != "off" {
		hasNonExemptPaths := hasNonExemptWorkflowRepoPaths(insideRepoPaths, cfg, caseInsensitive, opts.Platform)
		hasNonExemptGitCommit := false
		for _, sc := range shellCmds {
			if isNonExemptGitMutationCmd(sc) && !hasNonEmptyWorkDir(sc.gitWorkDirs) {
				hasNonExemptGitCommit = true
				break
			}
		}
		sawStewardkitRepoWrite, hasNonExemptStewardkitWrite := hasNonExemptStewardkitRepoWriteCmd(shellCmds, cfg, opts, caseInsensitive)
		exemptOnlyFallback := !sawStewardkitRepoWrite && hasRepoWriteCmd && len(insideRepoPaths) > 0 && !hasNonExemptPaths
		isCodingAction := hasNonExemptPaths || hasNonExemptStewardkitWrite || (!sawStewardkitRepoWrite && hasRepoWriteCmd && !exemptOnlyFallback)
		isMutatingAction := isCodingAction || hasNonExemptGitCommit
		if isMutatingAction {
			gitRoot, branch := resolveBranchPureFS(resolvedRoot)
			if gitRoot != "" {
				req, adv := evaluateWorkflowStateForAction(resolvedRoot, branch, cfg, opts, isCodingAction, hasNonExemptGitCommit, isMutatingAction)
				if req != nil {
					reqs = append(reqs, *req)
				}
				if adv != "" {
					advisories = append(advisories, adv)
				}
			}
		}
	}

	// Part B: `git -C` targets (active even from nonGitGlobal or light CWD).
	seenTargets := make(map[string]bool)
	for _, sc := range shellCmds {
		if !isNonExemptGitMutationCmd(sc) || !hasNonEmptyWorkDir(sc.gitWorkDirs) {
			continue
		}
		tgt := resolveGitCommandTarget(resolvedRoot, effectiveCwd, sc.gitWorkDirs, tildeHome, cfg, opts, nonGitGlobal)
		if tgt.unresolvable {
			reqs = append(reqs, requiredAllowOnce{
				action: "",
				rule:   sweepreceipt.ErrCodeWorkflowPlanMissing,
				reason: fmt.Sprintf("unable to verify workflow state for 'git -C' %s (%s); pass a valid repository path or run from inside the target repository", prescreens.RedactSecretsInText(sc.gitSub), tgt.errDetail),
			})
			continue
		}
		if tgt.nonGitGlobal || tgt.root == "" || tgt.cfg == nil || tgt.cfg.Mode == config.ModeExcluded || tgt.cfg.EffectiveWorkflow().StateMachine == "off" {
			continue
		}
		tgtKey := filepath.Clean(tgt.root)
		if caseInsensitive {
			tgtKey = strings.ToLower(tgtKey)
		}
		if seenTargets[tgtKey] {
			continue
		}
		seenTargets[tgtKey] = true
		gitRoot, branch := resolveBranchPureFS(tgt.root)
		if gitRoot == "" {
			continue
		}
		req, adv := evaluateWorkflowStateForAction(tgt.root, branch, tgt.cfg, tgt.opts, false, true, true)
		if req != nil {
			if !tgt.sameStore {
				req.action = ""
				req.reason += " (cross-repo 'git -C' cannot consume a cwd allow-once token; run from the target repository)"
			}
			reqs = append(reqs, *req)
		}
		if adv != "" {
			advisories = append(advisories, adv)
		}
	}

	return reqs, joinWorkflowAdvisories(advisories...)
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
	return evaluateWorkflowStateWithLoaded(c.resolvedRoot, c.branch, c.state, c.found, c.err, c.cfg, true, false, true)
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
// already-parsed mvdan.cc/sh/v3/syntax tokens to extract all positional source
// refs for `git merge`, `git cherry-pick`, and `git rebase` (zero custom shell lexing).
func extractDirectMergeSourceRefs(sub string, args []string) []string {
	var refs []string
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
				if tok == "--onto" || tok == "-s" || tok == "--strategy" || tok == "-X" || tok == "--strategy-option" || tok == "-x" || tok == "--exec" || tok == "--empty" || tok == "--whitespace" || tok == "-C" {
					i++
				}
			}
			continue
		}
		refs = append(refs, tok)
	}
	return refs
}

func isDirectMergeOntoDefaultBranch(sc parsedShellCmd, resolvedRoot string, cfg *config.Config, caseInsensitive bool) (isMerge bool, subcmd string, sourceRefs []string) {
	if sc.bin != "git" || cfg == nil {
		return false, "", nil
	}
	sub := strings.ToLower(strings.TrimSpace(sc.gitSub))
	if sub != "merge" && sub != "cherry-pick" && sub != "rebase" {
		return false, "", nil
	}
	if isGitMergeAbortOrContinue(sc.gitArgs) {
		return false, "", nil
	}
	defaultBranch := strings.TrimSpace(cfg.Git.DefaultBranch)
	if defaultBranch == "" {
		return false, "", nil
	}
	_, curBranch := resolveBranchPureFS(resolvedRoot)
	if curBranch == "" || !branchNamesEqual(curBranch, defaultBranch, caseInsensitive) {
		return false, "", nil
	}
	return true, sub, extractDirectMergeSourceRefs(sub, sc.gitArgs)
}

// resolveDirectMergeSourceBranch validates and normalizes a source ref for
// `git merge`, `git cherry-pick`, or `git rebase` onto `git.default_branch`
// (Defense #13 / R3-K2). Rejects revspecs, @-aliases, raw OIDs, short SHAs,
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

	if branchNamesEqual(branchName, defaultBranch, caseInsensitive) {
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
	resolvedRoot, effectiveCwd, tildeHome string,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
) (reqs []requiredAllowOnce, advisory string) {
	type directMergeRef struct {
		rawRef     string
		branchName string
	}
	type directMergeGroup struct {
		tgt           resolvedGitTarget
		defaultBranch string
		mergeSub      string
		sweepProblems []string
		wfProblems    []string
		refs          []directMergeRef
		seenRefs      map[string]bool
	}
	var groups []*directMergeGroup
	groupIdx := make(map[string]int)

	for _, sc := range shellCmds {
		if sc.bin != "git" {
			continue
		}
		sub := strings.ToLower(strings.TrimSpace(sc.gitSub))
		if sub != "merge" && sub != "cherry-pick" && sub != "rebase" {
			continue
		}
		if isGitMergeAbortOrContinue(sc.gitArgs) {
			continue
		}
		tgt := resolveGitCommandTarget(resolvedRoot, effectiveCwd, sc.gitWorkDirs, tildeHome, cfg, opts, nonGitGlobal)
		if tgt.unresolvable {
			reqs = append(reqs, requiredAllowOnce{
				action: "",
				rule:   "direct_merge_unverified",
				reason: fmt.Sprintf("direct-merge blocked (git %s): %s; pass a valid git repository path to 'git -C' or run from inside the target repository", sub, tgt.errDetail),
			})
			continue
		}
		if tgt.nonGitGlobal || tgt.root == "" || tgt.cfg == nil || tgt.cfg.Mode == config.ModeExcluded {
			continue
		}
		wf := tgt.cfg.EffectiveWorkflow()
		if wf.SweepGate == "off" && wf.StateMachine == "off" {
			continue
		}
		ok, mergeSub, cmdRefs := isDirectMergeOntoDefaultBranch(sc, tgt.root, tgt.cfg, caseInsensitive)
		if !ok {
			continue
		}
		defaultBranch := strings.TrimSpace(tgt.cfg.Git.DefaultBranch)
		gKey := filepath.Clean(tgt.root)
		if caseInsensitive {
			gKey = strings.ToLower(gKey)
		}
		idx, exists := groupIdx[gKey]
		if !exists {
			idx = len(groups)
			groupIdx[gKey] = idx
			groups = append(groups, &directMergeGroup{
				tgt:           tgt,
				defaultBranch: defaultBranch,
				mergeSub:      mergeSub,
				seenRefs:      make(map[string]bool),
			})
		}
		g := groups[idx]
		if g.mergeSub == "" {
			g.mergeSub = mergeSub
		}
		recordUnverifiable := func(msg string) {
			if wf.SweepGate != "off" {
				g.sweepProblems = append(g.sweepProblems, msg)
			}
			if wf.StateMachine != "off" {
				g.wfProblems = append(g.wfProblems, msg)
			}
		}
		if len(cmdRefs) == 0 {
			recordUnverifiable(fmt.Sprintf("git %s onto %s is missing an explicit source ref", mergeSub, prescreens.RedactSecretsInText(defaultBranch)))
			continue
		}
		for _, r := range cmdRefs {
			branchName, errReason := resolveDirectMergeSourceBranch(ctx, tgt.root, r, defaultBranch, caseInsensitive)
			if errReason != "" {
				recordUnverifiable(fmt.Sprintf("git %s onto %s %s", mergeSub, prescreens.RedactSecretsInText(defaultBranch), errReason))
				continue
			}
			if !g.seenRefs[r] {
				g.seenRefs[r] = true
				g.refs = append(g.refs, directMergeRef{rawRef: r, branchName: branchName})
			}
		}
	}
	if len(groups) == 0 {
		return reqs, ""
	}

	var advisories []string
	for _, g := range groups {
		wf := g.tgt.cfg.EffectiveWorkflow()
		wfChecked := make(map[string]bool)
		for _, dr := range g.refs {
			prefix := ""
			if len(g.refs) > 1 {
				prefix = fmt.Sprintf("ref %q: ", prescreens.RedactSecretsInText(dr.rawRef))
			}
			liveTreeHash := ""
			if wf.SweepGate != "off" {
				verifyOpts := sweepreceipt.VerifyOptions{
					BaseRef:  g.tgt.cfg.Git.DefaultBranch,
					HeadRef:  dr.rawRef,
					HomeDir:  g.tgt.opts.HomeDir,
					Config:   g.tgt.cfg,
					Env:      g.tgt.opts.Env,
					Platform: g.tgt.opts.Platform,
				}
				vRes, err := sweepreceipt.VerifyReceipt(ctx, g.tgt.root, verifyOpts)
				if vRes != nil {
					liveTreeHash = vRes.NonExemptTreeHash
				}
				if err != nil {
					g.sweepProblems = append(g.sweepProblems, prefix+prescreens.RedactSecretsInText(err.Error()))
				} else if vRes == nil || !vRes.OK {
					if vRes != nil && len(vRes.Issues) > 0 {
						g.sweepProblems = append(g.sweepProblems, prefix+strings.Join(prescreens.RedactStringSlice(vRes.Issues), "; "))
					} else {
						g.sweepProblems = append(g.sweepProblems, prefix+"sweep receipt is missing or unclean")
					}
				}
			}
			if wf.StateMachine != "off" {
				wfKey := dr.branchName + "\x00" + liveTreeHash
				if !wfChecked[wfKey] {
					wfChecked[wfKey] = true
					if wfOK, wfDetail := checkWorkflowDeliveryGate(g.tgt.root, dr.branchName, liveTreeHash, g.tgt.cfg, g.tgt.opts); !wfOK && wfDetail != "" {
						g.wfProblems = append(g.wfProblems, prefix+wfDetail)
					}
				}
			}
		}

		if len(g.sweepProblems) > 0 {
			sweepDetail := strings.Join(g.sweepProblems, " | ")
			if wf.SweepGate == "advisory" {
				advisories = append(advisories, fmt.Sprintf("Direct-merge sweep advisory (git %s onto %s): %s", g.mergeSub, prescreens.RedactSecretsInText(g.tgt.cfg.Git.DefaultBranch), sweepDetail))
			} else {
				action := sweepreceipt.AllowActionGitMutate
				hint := fmt.Sprintf("complete a clean review sweep ('stewardkit sweep-prep' + 'stewardkit sweep-stamp') or grant a single-use exception via '%s'", formatAllowOnceCmd(g.tgt.root, sweepreceipt.AllowActionGitMutate))
				if !g.tgt.sameStore {
					action = ""
					hint = fmt.Sprintf("complete a clean review sweep in target repository %q or run from inside that repository (cross-repo 'git -C' cannot consume a cwd allow-once token)", prescreens.RedactSecretsInText(g.tgt.root))
				}
				reqs = append(reqs, requiredAllowOnce{
					action: action,
					rule:   "direct_merge_unverified",
					reason: fmt.Sprintf(
						"direct-merge blocked (git %s onto %s): %s; %s",
						g.mergeSub,
						prescreens.RedactSecretsInText(g.tgt.cfg.Git.DefaultBranch),
						sweepDetail,
						hint,
					),
				})
			}
		}
		if len(g.wfProblems) > 0 {
			wfDetail := strings.Join(g.wfProblems, " | ")
			if wf.StateMachine == "advisory" {
				advisories = append(advisories, fmt.Sprintf("Direct-merge workflow advisory (git %s onto %s): %s", g.mergeSub, prescreens.RedactSecretsInText(g.tgt.cfg.Git.DefaultBranch), wfDetail))
			} else {
				action := sweepreceipt.AllowActionWorkflowOverride
				hint := fmt.Sprintf("advance branch workflow to DELIVERABLE (S10) or grant an owner-terminal-only exception via '%s'", formatWorkflowOverrideHint(g.tgt.root))
				if !g.tgt.sameStore {
					action = ""
					hint = fmt.Sprintf("advance branch workflow to DELIVERABLE (S10) in target repository %q or run from inside that repository (cross-repo 'git -C' cannot consume a cwd allow-once token)", prescreens.RedactSecretsInText(g.tgt.root))
				}
				reqs = append(reqs, requiredAllowOnce{
					action: action,
					rule:   "workflow_delivery_blocked",
					reason: fmt.Sprintf(
						"direct-merge workflow blocked (git %s onto %s): %s; %s",
						g.mergeSub,
						prescreens.RedactSecretsInText(g.tgt.cfg.Git.DefaultBranch),
						wfDetail,
						hint,
					),
				})
			}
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
	case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B, sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS8B, sweepreceipt.WorkflowPhaseS9, sweepreceipt.WorkflowPhaseS10:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("branch %q is in phase %s; non-exempt commits are forbidden outside S4/S5/S6", prescreens.RedactSecretsInText(branch), state.Phase),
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
	for _, u := range branchUpdates {
		branch := bareBranchNameFromRef(u.LocalRef, caseInsensitive)
		if branch == "" || strings.EqualFold(branch, "HEAD") {
			var cbErr error
			branch, cbErr = currentBranchOrUnborn(ctx, gitTop)
			if cbErr != nil {
				addProblem(true, fmt.Sprintf("unable to resolve current branch: %s", prescreens.SanitizeSubprocessErrorText(cbErr.Error())))
				continue
			}
		}
		if branch == "" || strings.EqualFold(branch, "HEAD") {
			branch = bareBranchNameFromRef(u.RemoteRef, caseInsensitive)
		}
		meta := metaBySHA[strings.ToLower(u.LocalSHA)]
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
		case sweepreceipt.WorkflowPhaseS1:
			if (!state.PlanConfirmed || state.PlanConfirmPending) && wf.PlanConfirmation != "off" {
				addProblem(enforceSM, fmt.Sprintf("%s: workflow is in S1 awaiting owner plan confirmation", prescreens.RedactSecretsInText(branch)))
			}
		case sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS3, sweepreceipt.WorkflowPhaseS7A, sweepreceipt.WorkflowPhaseS7B:
			addProblem(enforceSM, fmt.Sprintf("%s: workflow is in pre-ready phase %s", prescreens.RedactSecretsInText(branch), state.Phase))
		}
		for _, t := range state.Tasks {
			switch t.Slot {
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
			var commitTS time.Time
			var commitTSErr string
			reportedCommitTSErr := false
			if ctx != nil && ctx.Err() != nil {
				commitTSErr = prescreens.RedactSecretsInText(ctx.Err().Error())
				addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify commit timestamp for %q: %s", safeBranch, safeSHA, commitTSErr))
				reportedCommitTSErr = true
			} else if tsRes, tsErr := gitutil.RunGit(ctx, gitTop, "log", "-1", "--format=%cI", u.LocalSHA); (ctx != nil && ctx.Err() != nil) || (tsErr != nil && tsRes.ExitCode < 0) {
				commitTSErr = gitutil.FormatGitErrDetail(tsErr, tsRes.Stderr)
				if commitTSErr == "" && ctx != nil && ctx.Err() != nil {
					commitTSErr = prescreens.RedactSecretsInText(ctx.Err().Error())
				}
				addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify commit timestamp for %q: %s", safeBranch, safeSHA, commitTSErr))
				reportedCommitTSErr = true
			} else if tsErr != nil {
				commitTSErr = gitutil.FormatGitErrDetail(tsErr, tsRes.Stderr)
			} else {
				rawTS := strings.TrimSpace(tsRes.Stdout)
				if parsed, perr := time.Parse(time.RFC3339Nano, rawTS); perr == nil {
					commitTS = parsed.UTC()
				} else if parsed, perr := time.Parse(time.RFC3339, rawTS); perr == nil {
					commitTS = parsed.UTC()
				} else {
					commitTSErr = fmt.Sprintf("unparseable commit timestamp %q", prescreens.RedactSecretsInText(rawTS))
				}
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
				} else if vTS, verr := time.Parse(time.RFC3339Nano, rawVerified); verr != nil {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q has invalid verified_at timestamp", safeBranch, safeTaskID))
				} else if commitTS.IsZero() {
					if !reportedCommitTSErr {
						reportedCommitTSErr = true
						detail := commitTSErr
						if detail == "" {
							detail = "commit timestamp unavailable"
						}
						addProblem(enforceSweep, fmt.Sprintf("%s: unable to verify commit timestamp for %q against in_loop task %q: %s", safeBranch, safeSHA, safeTaskID, detail))
					}
				} else if vTS.Before(commitTS) {
					addProblem(enforceSweep, fmt.Sprintf("%s: in_loop task %q verified_at (%s) precedes commit timestamp (%s) (backfilled stamp)", safeBranch, safeTaskID, rawVerified, commitTS.Format(time.RFC3339Nano)))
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
	return &checks.CheckResult{
		Name:   "workflow_state",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf("verified workflow state for %d pushed branch ref(s)", len(branchUpdates)),
	}
}
