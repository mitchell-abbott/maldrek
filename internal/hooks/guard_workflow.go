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

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

const (
	maxWorkflowHookReadBytes = 256 << 10 // 256 KiB, matching sweepreceipt.maxWorkflowBytes
	maxGitignoreReadBytes    = 256 << 10 // 256 KiB per ignore file
)

// isStewardkitWorkflowTamper unconditionally blocks `stewardkit workflow reset`
// for all agent sessions (zero allow-once bypass; owner-terminal-only).
func isStewardkitWorkflowTamper(parsed parsedStewardkitCmd) (bool, string) {
	if parsed.help || len(parsed.positionals) < 2 {
		return false, ""
	}
	if strings.EqualFold(parsed.positionals[0], "workflow") && strings.EqualFold(parsed.positionals[1], "reset") {
		return true, "resetting branch workflow state via 'maldrek workflow reset' is forbidden for agent sessions (owner-terminal-only policy)"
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
		if lower == "-c" || (!strings.Contains(tok, "=") && stewardkitValueFlags[lower]) {
			if i+1 < len(rawArgs) {
				i++
			}
		}
	}
	return removeConfig
}

// checkStewardkitInitAntiTamper unconditionally checks:
//   - `maldrek uninstall-repo --remove-config` (truthy forms, unless --dry-run or --help);
//   - `maldrek init` whenever `.maldrek.toml` ALREADY exists on disk in the
//     resolved target repo root (even with --force/--profile, unless --detect,
//     --dry-run, or --help), using pure-FS os.Lstat (failing closed on existing
//     regular files, symlinks, or non-ENOENT errors).
//
// First-time `maldrek init` when `.maldrek.toml` does NOT exist yet is allowed.
// Behavior is governed by cfg.EffectiveConfigAntiTamper() ("off", "advisory", or "enforce").
func checkStewardkitInitAntiTamper(
	shellCmds []parsedShellCmd,
	resolvedRoot, effectiveCwd, tildeHome string,
	cfg *config.Config,
	event string,
	opts GuardOptions,
) *GuardDecision {
	dec, _ := checkStewardkitInitAntiTamperWithAdvisory(shellCmds, resolvedRoot, effectiveCwd, tildeHome, cfg, event, opts)
	return dec
}

func checkStewardkitInitAntiTamperWithAdvisory(
	shellCmds []parsedShellCmd,
	resolvedRoot, effectiveCwd, tildeHome string,
	cfg *config.Config,
	event string,
	opts GuardOptions,
) (*GuardDecision, string) {
	antiTamperMode := evaluateConfigAntiTamperMode(cfg)
	if antiTamperMode == "off" {
		return nil, ""
	}
	var advisories []string
	blockOrWarn := func(msg string) *GuardDecision {
		return applyConfigAntiTamperOutcome(cfg, event, antiTamperMode, msg, &advisories)
	}
	for _, sc := range shellCmds {
		if !isMaldrekBin(sc.bin) {
			continue
		}
		parsed := parseStewardkitCommand(sc.rawArgs)
		if parsed.help || parsed.dryRun || len(parsed.positionals) == 0 {
			continue
		}
		switch strings.ToLower(parsed.positionals[0]) {
		case "uninstall-repo":
			if hasStewardkitRemoveConfigFlag(sc.rawArgs) {
				if dec := blockOrWarn(fmt.Sprintf(
					"removing %q via 'maldrek uninstall-repo --remove-config' is forbidden for agent sessions (owner-terminal-only policy; omit '--remove-config' or use read-only '--dry-run')",
					prescreens.RedactSecretsInText(config.ConfigFilename),
				)); dec != nil {
					return dec, ""
				}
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
			if dec := blockOrWarn("cannot resolve target repository root before 'maldrek init'; failing closed under config anti-tamper policy"); dec != nil {
				return dec, ""
			}
			continue
		}
		for _, cfgName := range []string{config.ConfigFilename, config.LegacyConfigFilename} {
			cand := filepath.Join(targetRoot, cfgName)
			if _, err := os.Lstat(cand); err == nil {
				if dec := blockOrWarn(fmt.Sprintf("re-initializing existing %q via 'maldrek init' is forbidden for agent sessions (owner-terminal-only policy; use additive 'maldrek sync --backfill-config' or read-only '--detect'/'--dry-run')", prescreens.RedactSecretsInText(cfgName))); dec != nil {
					return dec, ""
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				if dec := blockOrWarn(fmt.Sprintf("cannot verify absence of %q before 'maldrek init' (%s); failing closed under config anti-tamper policy", prescreens.RedactSecretsInText(cfgName), prescreens.RedactSecretsInText(err.Error()))); dec != nil {
					return dec, ""
				}
			}
		}
	}
	return nil, joinWorkflowAdvisories(advisories...)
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
	// ExternalStateDir returns <stateBase>/maldrek/repos/<repo-id>.
	repoID := filepath.Base(repoDir)
	if repoID == "" || repoID == "." || repoID == string(os.PathSeparator) {
		return "", nil, "", false
	}
	stateBase = filepath.Dir(filepath.Dir(filepath.Dir(repoDir)))
	segments = []string{"maldrek", "repos", repoID, "workflow"}
	wfDir = filepath.Join(repoDir, "workflow")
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
	_, _, wfDir, ok := resolveWorkflowStoreLocationPureFS(resolvedRoot, cfg, opts)
	if !ok {
		return nil, false, nil
	}
	fullPath := filepath.Join(wfDir, branchKey+".json")
	raw, rerr := fsutil.ReadRegularUTF8Bounded(fullPath, maxWorkflowHookReadBytes)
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

// parseGitignoreLines converts a .gitignore / .git/info/exclude file into
// ordered glob patterns scoped to dirPrefix ("" for repo root / info/exclude).
func parseGitignoreLines(content, dirPrefix string) []string {
	var out []string
	lines := strings.Split(content, "\n")
	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		// Trim unescaped trailing spaces/tabs per gitignore(5).
		for len(line) > 0 && (line[len(line)-1] == ' ' || line[len(line)-1] == '\t') {
			bs := 0
			for i := len(line) - 2; i >= 0 && line[i] == '\\'; i-- {
				bs++
			}
			if bs%2 == 1 {
				break
			}
			line = line[:len(line)-1]
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		negated := false
		if strings.HasPrefix(line, "!") {
			negated = true
			line = line[1:]
			if line == "" {
				continue
			}
		} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		dirOnly := strings.HasSuffix(line, "/")
		if dirOnly {
			line = strings.TrimRight(line, "/")
			if line == "" {
				continue
			}
		}
		anchored := strings.HasPrefix(line, "/")
		if anchored {
			line = strings.TrimLeft(line, "/")
		} else if strings.Contains(line, "/") {
			anchored = true
		}
		if line == "" {
			continue
		}
		var scoped string
		if dirPrefix == "" {
			if anchored {
				scoped = "/" + line
			} else {
				scoped = "**/" + line
			}
		} else {
			if anchored {
				scoped = dirPrefix + "/" + line
			} else {
				scoped = dirPrefix + "/**/" + line
			}
		}
		pfx := ""
		if negated {
			pfx = "!"
		}
		if dirOnly {
			out = append(out, pfx+scoped+"/**")
		} else {
			out = append(out, pfx+scoped, pfx+scoped+"/**")
		}
	}
	return out
}

func normalizeNonConfigRepoRelPath(rel, platform string) (string, bool) {
	raw := strings.TrimSpace(rel)
	if raw == "" || strings.ContainsRune(raw, 0) || strings.HasPrefix(raw, "/") ||
		(isWinPlatform(platform) && (strings.HasPrefix(raw, `\`) || (len(raw) >= 2 && raw[1] == ':'))) {
		return "", false
	}
	cleaned := strings.Trim(strings.TrimPrefix(path.Clean(normalizeConfigRelPath(raw, platform)), "./"), "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	base := path.Base(cleaned)
	if strings.EqualFold(base, config.ConfigFilename) || strings.EqualFold(base, config.LocalConfigFilename) ||
		strings.EqualFold(base, config.LegacyConfigFilename) || strings.EqualFold(base, config.LegacyLocalConfigFilename) {
		return "", false
	}
	return cleaned, true
}

// gitignoreEvalCache caches compiled globs, info/exclude + root .gitignore,
// per-directory .gitignore lines/matchers, and per-path verdicts for a single
// evaluatePreToolUse request.
type gitignoreEvalCache struct {
	resolvedRoot    string
	gitRoots        guardGitControlRoots
	cfg             *config.Config
	caseInsensitive bool
	platform        string
	blockedMatcher  *gitutil.BlockedGlobMatcher
	baseLoaded      bool
	basePatterns    []string
	dirLoaded       map[string]bool
	dirPatterns     map[string][]string
	dirMatchers     map[string]*gitutil.BlockedGlobMatcher
	pathVerdicts    map[string]bool
}

func newGitignoreEvalCache(
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	cfg *config.Config,
	caseInsensitive bool,
	platform string,
) *gitignoreEvalCache {
	c := &gitignoreEvalCache{
		resolvedRoot:    resolvedRoot,
		gitRoots:        gitRoots,
		cfg:             cfg,
		caseInsensitive: caseInsensitive,
		platform:        platform,
		dirLoaded:       make(map[string]bool),
		dirPatterns:     make(map[string][]string),
		dirMatchers:     make(map[string]*gitutil.BlockedGlobMatcher),
		pathVerdicts:    make(map[string]bool),
	}
	if cfg != nil && cfg.Mode == config.ModeProject && len(cfg.Bar.BlockedNewGlobs) > 0 {
		c.blockedMatcher = gitutil.CompileBlockedStagedGlobs(cfg.Bar.BlockedNewGlobs)
	}
	return c
}

func (c *gitignoreEvalCache) loadBasePatterns() []string {
	if c.baseLoaded {
		return c.basePatterns
	}
	c.baseLoaded = true
	excludeDir := c.gitRoots.GitCommonDir
	if excludeDir == "" {
		excludeDir = c.gitRoots.GitDir
	}
	if excludeDir != "" {
		if content, err := fsutil.ReadRegularUTF8Bounded(filepath.Join(excludeDir, "info", "exclude"), maxGitignoreReadBytes); err == nil {
			c.basePatterns = append(c.basePatterns, parseGitignoreLines(content, "")...)
		}
	}
	if content, err := fsutil.ReadRegularUTF8Bounded(filepath.Join(c.resolvedRoot, ".gitignore"), maxGitignoreReadBytes); err == nil {
		c.basePatterns = append(c.basePatterns, parseGitignoreLines(content, "")...)
	}
	return c.basePatterns
}

func (c *gitignoreEvalCache) loadDirPatterns(prefix string) []string {
	if c.dirLoaded[prefix] {
		return c.dirPatterns[prefix]
	}
	c.dirLoaded[prefix] = true
	giPath := filepath.Join(c.resolvedRoot, filepath.FromSlash(prefix), ".gitignore")
	if content, err := fsutil.ReadRegularUTF8Bounded(giPath, maxGitignoreReadBytes); err == nil {
		c.dirPatterns[prefix] = parseGitignoreLines(content, prefix)
	}
	return c.dirPatterns[prefix]
}

func (c *gitignoreEvalCache) matcherForDir(dir string) *gitutil.BlockedGlobMatcher {
	key := dir
	if key == "" || key == "." || key == "/" {
		key = ""
	}
	if m, ok := c.dirMatchers[key]; ok {
		return m
	}
	var patterns []string
	patterns = append(patterns, c.loadBasePatterns()...)
	if key != "" {
		var prefix string
		for _, seg := range strings.Split(key, "/") {
			if prefix == "" {
				prefix = seg
			} else {
				prefix += "/" + seg
			}
			patterns = append(patterns, c.loadDirPatterns(prefix)...)
		}
	}
	var m *gitutil.BlockedGlobMatcher
	if len(patterns) > 0 {
		m = gitutil.CompileBlockedStagedGlobs(patterns)
	}
	c.dirMatchers[key] = m
	return m
}

func (c *gitignoreEvalCache) isGitignored(rel string) bool {
	if c == nil || c.resolvedRoot == "" {
		return false
	}
	cleaned, ok := normalizeNonConfigRepoRelPath(rel, c.platform)
	if !ok {
		return false
	}
	if verdict, cached := c.pathVerdicts[cleaned]; cached {
		return verdict
	}
	res := false
	defer func() {
		c.pathVerdicts[cleaned] = res
	}()
	// Step 1: Hard non-exempt denylist checked FIRST (never exempt even if gitignored).
	for _, seg := range strings.Split(cleaned, "/") {
		if strings.EqualFold(seg, ".git") {
			return false
		}
	}
	absTarget := filepath.Join(c.resolvedRoot, filepath.FromSlash(cleaned))
	if c.gitRoots.GitDir != "" && fsutil.IsWithinRoot(c.gitRoots.GitDir, absTarget) {
		return false
	}
	if c.gitRoots.GitCommonDir != "" && fsutil.IsWithinRoot(c.gitRoots.GitCommonDir, absTarget) {
		return false
	}
	if c.cfg != nil && c.cfg.Mode == config.ModeProject {
		for _, prot := range c.cfg.Bar.ProtectedFiles {
			if pathMatchesProtectedEntry(cleaned, prot, c.caseInsensitive, c.platform) {
				return false
			}
		}
		if c.blockedMatcher != nil && c.blockedMatcher.Match(cleaned) {
			return false
		}
	}
	// Step 2: Match against cached exclude + root/ancestor .gitignore matcher.
	m := c.matcherForDir(path.Dir(cleaned))
	if m == nil {
		return false
	}
	res = m.Match(cleaned)
	return res
}

// isGitignoredLocalRelPath reports whether repo-relative path rel is ignored by
// local .gitignore files or <gitCommonDir>/info/exclude (falling back to
// <gitDir>/info/exclude) using pure bounded FS reads (zero subprocesses).
// Hard non-exempt targets are NEVER exempt even if ignored.
func isGitignoredLocalRelPath(
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	rel string,
	cfg *config.Config,
	caseInsensitive bool,
	platform string,
) bool {
	if resolvedRoot == "" {
		return false
	}
	return newGitignoreEvalCache(resolvedRoot, gitRoots, cfg, caseInsensitive, platform).isGitignored(rel)
}

func allInsideRepoPathsGitignoredCached(
	insideRepoPaths []string,
	giCache *gitignoreEvalCache,
) bool {
	if len(insideRepoPaths) == 0 || giCache == nil {
		return false
	}
	for _, rel := range insideRepoPaths {
		if !giCache.isGitignored(rel) {
			return false
		}
	}
	return true
}

func pathMatchesExemptEntry(cleaned, ex string, caseInsensitive bool, platform string) bool {
	raw := strings.TrimSpace(ex)
	if isWinPlatform(platform) {
		raw = strings.ReplaceAll(raw, `\`, "/")
	}
	raw = strings.TrimLeft(raw, "/")
	if raw == "" || exemptTraversesToOrAboveRoot(raw) {
		return false
	}
	pat := normalizeConfigRelPath(ex, platform)
	for {
		switch {
		case strings.HasSuffix(pat, "/**"):
			pat = strings.TrimSuffix(pat, "/**")
		case strings.HasSuffix(pat, "/*"):
			pat = strings.TrimSuffix(pat, "/*")
		default:
			goto done
		}
		pat = strings.Trim(pat, "/")
	}
done:
	if pat == "" || pat == "." || pat == ".." || pat == "*" || pat == "**" || strings.HasPrefix(pat, "../") {
		return false
	}
	return pathMatchesProtectedEntry(cleaned, pat, caseInsensitive, platform)
}

func exemptTraversesToOrAboveRoot(slashed string) bool {
	depth := 0
	for _, seg := range strings.Split(slashed, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			depth--
			if depth <= 0 {
				return true
			}
			continue
		}
		depth++
	}
	return false
}

func isWorkflowExemptRelPathCached(
	rel string,
	giCache *gitignoreEvalCache,
) bool {
	if giCache == nil || giCache.cfg == nil || giCache.cfg.Mode == config.ModeExcluded {
		return false
	}
	cleaned, ok := normalizeNonConfigRepoRelPath(rel, giCache.platform)
	if !ok {
		return false
	}
	if giCache.cfg.Mode == config.ModeProject {
		for _, ex := range giCache.cfg.Bar.ExemptReviewFiles {
			if pathMatchesExemptEntry(cleaned, ex, giCache.caseInsensitive, giCache.platform) {
				return true
			}
		}
	}
	return giCache.isGitignored(cleaned)
}

func isWorkflowExemptRelPath(
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	rel string,
	cfg *config.Config,
	caseInsensitive bool,
	platform string,
) bool {
	if cfg == nil || cfg.Mode == config.ModeExcluded {
		return false
	}
	return isWorkflowExemptRelPathCached(rel, newGitignoreEvalCache(resolvedRoot, gitRoots, cfg, caseInsensitive, platform))
}

func hasNonExemptWorkflowRepoPathsCached(
	insideRepoPaths []string,
	giCache *gitignoreEvalCache,
) bool {
	for _, rel := range insideRepoPaths {
		if !isWorkflowExemptRelPathCached(rel, giCache) {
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
			"HEAD is detached; create a feature branch with 'git switch -c <branch>' and run 'maldrek workflow init --mode detailed|discovery'",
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
			fmt.Sprintf("no branch workflow state found for %q; run 'maldrek workflow init --mode detailed|discovery' first", safeBranch),
		)
	}

	// Defense #3: discovery mode blocks all coding/commit/stage actions until promoted to detailed.
	if state.PlanMode == sweepreceipt.PlanModeDiscovery && (isCodingAction || isCommitAction || isStageAction) {
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowDiscoveryMode,
			fmt.Sprintf("branch %q is in plan_mode=discovery; promote via 'maldrek workflow plan --mode detailed' before editing or committing code", safeBranch),
		)
	}

	// Exhaustive phase enforcement across all canonical phases (failing closed on S0 and unknown phases).
	switch state.Phase {
	case sweepreceipt.WorkflowPhaseS0:
		return blockOrWarn(
			sweepreceipt.ErrCodeWorkflowPlanMissing,
			fmt.Sprintf("branch %q is in S0 (SESSION_INIT); run 'maldrek workflow init --mode detailed|discovery' before coding or committing", safeBranch),
		)
	case sweepreceipt.WorkflowPhaseS1:
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S1 awaiting owner plan confirmation; once owner approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable) and advance to S3/S4 before coding", safeBranch),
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
				fmt.Sprintf("branch %q is in S4 (round=%d) under workflow.fix_verify_mode=enforce; stage explicit fix paths, advance to S5 ('maldrek workflow advance --to S5'), complete pre-commit fix-verify, and advance S5 -> S6 before committing", safeBranch, state.Round),
			)
		}
	case sweepreceipt.WorkflowPhaseS5:
		if isCodingAction || isCommitAction {
			return blockOrWarn(
				sweepreceipt.ErrCodeWorkflowTransitionDenied,
				fmt.Sprintf("branch %q is in S5 (FIX_VERIFY); code edits, coding spawns, and commits are forbidden in S5 (only 'git add'/'git stage' before 'maldrek sweep-stamp --pre-commit --pass fix-verify' is permitted; return S5 -> S4 for further edits or advance S5 -> S6 after clean fix-verify)", safeBranch),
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
			fmt.Sprintf("branch %q is in unsupported workflow phase %q; inspect state via 'maldrek workflow status'", safeBranch, prescreens.RedactSecretsInText(state.Phase)),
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

func hasNonExemptStewardkitRepoWriteCmdCached(
	shellCmds []parsedShellCmd,
	giCache *gitignoreEvalCache,
	cfg *config.Config,
	opts GuardOptions,
) (sawStewardkitRepoWrite bool, nonExempt bool) {
	for _, sc := range shellCmds {
		if !isMaldrekBin(sc.bin) {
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
			if !isWorkflowExemptRelPathCached(target, giCache) {
				return true, true
			}
		}
	}
	return sawStewardkitRepoWrite, false
}

func hasNonExemptStewardkitRepoWriteCmd(
	shellCmds []parsedShellCmd,
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive bool,
) (sawStewardkitRepoWrite bool, nonExempt bool) {
	return hasNonExemptStewardkitRepoWriteCmdCached(shellCmds, newGitignoreEvalCache(resolvedRoot, gitRoots, cfg, caseInsensitive, opts.Platform), cfg, opts)
}

// checkPreToolUseWorkflowGate enforces S0-S10 workflow phase rules on file
// writes and shell commands inside EvaluateGuard.
func checkPreToolUseWorkflowGate(
	insideRepoPaths []string,
	shellCmds []parsedShellCmd,
	hasRepoWriteCmd bool,
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
) (reqs []requiredAllowOnce, advisory string) {
	return checkPreToolUseWorkflowGateCached(insideRepoPaths, shellCmds, hasRepoWriteCmd, resolvedRoot, gitRoots, cfg, opts, caseInsensitive, nonGitGlobal, nil)
}

func checkPreToolUseWorkflowGateCached(
	insideRepoPaths []string,
	shellCmds []parsedShellCmd,
	hasRepoWriteCmd bool,
	resolvedRoot string,
	gitRoots guardGitControlRoots,
	cfg *config.Config,
	opts GuardOptions,
	caseInsensitive, nonGitGlobal bool,
	giCache *gitignoreEvalCache,
) (reqs []requiredAllowOnce, advisory string) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return nil, ""
	}
	wf := cfg.EffectiveWorkflow()
	if wf.StateMachine == "off" {
		return nil, ""
	}
	if giCache == nil {
		giCache = newGitignoreEvalCache(resolvedRoot, gitRoots, cfg, caseInsensitive, opts.Platform)
	}
	hasNonExemptPaths := hasNonExemptWorkflowRepoPathsCached(insideRepoPaths, giCache)
	gitMut := classifyWorkflowGitMutations(shellCmds)
	sawStewardkitRepoWrite, hasNonExemptStewardkitWrite := hasNonExemptStewardkitRepoWriteCmdCached(shellCmds, giCache, cfg, opts)
	exemptOnlyFallback := !sawStewardkitRepoWrite && hasRepoWriteCmd && len(insideRepoPaths) > 0 && !hasNonExemptPaths
	isCodingAction := hasNonExemptPaths || hasNonExemptStewardkitWrite || gitMut.hasTreeMutator || (!sawStewardkitRepoWrite && hasRepoWriteCmd && !exemptOnlyFallback)
	if !isCodingAction && !gitMut.hasCommit && !gitMut.hasStage {
		return nil, ""
	}
	s10ExemptGitOnly := cfg.Mode == config.ModeProject && len(cfg.Bar.ExemptReviewFiles) > 0 && !isCodingAction && (gitMut.hasStage || gitMut.hasCommit)

	gitRoot, branch := sweepreceipt.ResolveCurrentBranchPureFS(resolvedRoot)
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
// tests, prompts, or repo-stored specialists and therefore must be gated by
// S0-S10 workflow phases. "specialist-author" is mutating ONLY in Project Mode
// with specialists.storage == "repo"; under storage == "cache" or Global Mode
// it writes exclusively to external cache (zero repo footprint).
func isWorkflowMutatingDomain(domain string, cfg *config.Config) bool {
	dom := strings.ToLower(strings.TrimSpace(domain))
	if dom == "" {
		return false
	}
	switch dom {
	case "git-workflow", "documentation":
		return false
	case "debugger":
		return true
	case "specialist-author":
		return cfg != nil && cfg.Mode == config.ModeProject &&
			strings.EqualFold(strings.TrimSpace(cfg.Specialists.Storage), "repo")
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
		if isWorkflowMutatingDomain(dom, c.cfg) {
			hasMutatingDomain = true
			break
		}
	}
	if !hasMutatingDomain {
		return nil, ""
	}
	if !c.loaded {
		c.loaded = true
		c.gitRoot, c.branch = sweepreceipt.ResolveCurrentBranchPureFS(c.resolvedRoot)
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
		_, branch = sweepreceipt.ResolveCurrentBranchPureFS(resolvedRoot)
		branch = strings.TrimSpace(branch)
	}
	if branch == "" || strings.EqualFold(branch, "HEAD") {
		return []string{fmt.Sprintf("%s: HEAD is detached or branch cannot be determined; check out a feature branch and run 'maldrek workflow init'", sweepreceipt.ErrCodeWorkflowDetachedHead)}, nil
	}
	state, found, err := readWorkflowStatePureFS(resolvedRoot, branch, cfg, opts)
	if err != nil {
		return []string{fmt.Sprintf("unable to inspect workflow state for %q: %s", prescreens.RedactSecretsInText(branch), prescreens.RedactSecretsInText(err.Error()))}, nil
	}
	if !found {
		return []string{fmt.Sprintf("%s: no branch workflow exists for %q; run 'maldrek workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch))}, nil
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
	return checkPreCommitWorkflowStateWithBranch(
		ctx, resolvedRepo, gitTop, repoSubpath, defaultBranch,
		stagedAll, stagedErr, caseInsensitive, hasHead, isInitialRepoCommit,
		"", nil, false,
		cfg, opts,
	)
}

func checkPreCommitWorkflowStateWithBranch(
	ctx context.Context,
	resolvedRepo, gitTop, repoSubpath, defaultBranch string,
	stagedAll []string,
	stagedErr error,
	caseInsensitive, hasHead, isInitialRepoCommit bool,
	preBranch string,
	preBranchErr error,
	branchResolved bool,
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

	var (
		branch string
		cbErr  error
	)
	if branchResolved {
		branch, cbErr = preBranch, preBranchErr
	} else {
		branch, cbErr = currentBranchOrUnborn(ctx, gitTop)
	}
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
			Detail: "workflow_detached_head: HEAD is detached; create a feature branch with 'git switch -c <branch>' and run 'maldrek workflow init'",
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
			Detail: fmt.Sprintf("%s: no branch workflow exists for %q; run 'maldrek workflow init --mode detailed|discovery'", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch)),
		}
	}
	if state.PlanMode == sweepreceipt.PlanModeDiscovery {
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: branch %q is in plan_mode=discovery; run 'maldrek workflow plan --mode detailed' before committing code", sweepreceipt.ErrCodeWorkflowDiscoveryMode, prescreens.RedactSecretsInText(branch)),
		}
	}
	switch state.Phase {
	case sweepreceipt.WorkflowPhaseS0:
		return &checks.CheckResult{
			Name:   "workflow_state",
			Status: failStatus,
			Detail: fmt.Sprintf("%s: branch %q is in phase S0 (SESSION_INIT); run 'maldrek workflow init --mode detailed|discovery' before committing code", sweepreceipt.ErrCodeWorkflowPlanMissing, prescreens.RedactSecretsInText(branch)),
		}
	case sweepreceipt.WorkflowPhaseS1:
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
			return &checks.CheckResult{
				Name:   "workflow_state",
				Status: failStatus,
				Detail: fmt.Sprintf("branch %q is in S1 awaiting plan confirmation; once owner approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable)", prescreens.RedactSecretsInText(branch)),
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
			Detail: fmt.Sprintf("branch %q is in phase S5 (FIX_VERIFY); complete 'maldrek sweep-stamp --pre-commit --pass fix-verify' and advance S5 -> S6 before committing", prescreens.RedactSecretsInText(branch)),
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
