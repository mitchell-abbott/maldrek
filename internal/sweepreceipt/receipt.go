package sweepreceipt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/harnesses"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
	"github.com/mitchell-abbott/stewardkit/internal/skills"
)

func normalizeRequiredPasses(passes []string, zeroChangeExit bool) ([]string, error) {
	if zeroChangeExit {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(passes))
	out := make([]string, 0, len(passes))
	for _, raw := range passes {
		p := strings.TrimSpace(raw)
		if !validPasses[p] {
			return nil, newReceiptError(
				"invalid review pass %q (expected one of %s)",
				prescreens.RedactSecretsInText(raw),
				strings.Join(canonicalPassOrder, ", "),
			)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func parseSeverityTally(raw string) (c, h, m, l int, ok bool) {
	if !severityTallyRE.MatchString(raw) {
		return 0, 0, 0, 0, false
	}
	parts := strings.Split(raw, "/")
	if len(parts) != 4 {
		return 0, 0, 0, 0, false
	}
	vals := make([]int, 4)
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0, 0, 0, 0, false
		}
		vals[i] = n
	}
	return vals[0], vals[1], vals[2], vals[3], true
}

func hasNonZeroSeverityTally(raw string) (badFormat bool, nonZero bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, false
	}
	c, h, m, l, ok := parseSeverityTally(trimmed)
	if !ok {
		return true, false
	}
	return false, (c != 0 || h != 0 || m != 0 || l != 0)
}

func passFloorDomain(pass string) string {
	if pass == PassFixVerify {
		return PassTriage
	}
	return pass
}

func validateStampModelTier(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" || norm == config.ModelTierFallback || config.IsValidModelTier(norm) {
		return norm, nil
	}
	return "", newReceiptError(
		"invalid model_tier %q (expected one of %s, %s)",
		prescreens.RedactSecretsInText(raw),
		strings.Join(config.ValidModelTiers, ", "),
		config.ModelTierFallback,
	)
}

func validateStampEffort(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" || norm == config.EffortFallback || config.IsValidEffortLevel(norm) {
		return norm, nil
	}
	return "", newReceiptError(
		"invalid effort %q (expected one of %s, %s)",
		prescreens.RedactSecretsInText(raw),
		strings.Join(config.ValidEffortLevels, ", "),
		config.EffortFallback,
	)
}

func requiresSeverityTallyForPass(pass string, cfg *config.Config) bool {
	if pass != PassSecurityAudit && pass != PassPerformanceAudit {
		return false
	}
	if cfg == nil {
		return true
	}
	return cfg.Workflow.IndependentTriage
}

func resolveActiveHarnessScope(observedHarness string, env map[string]string) string {
	if h := strings.ToLower(strings.TrimSpace(observedHarness)); h != "" {
		return h
	}
	var raw string
	if env != nil {
		raw = env["STEWARDKIT_HARNESS"]
	} else {
		raw = os.Getenv("STEWARDKIT_HARNESS")
	}
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || strings.Contains(trimmed, ",") {
		return ""
	}
	if _, ok := harnesses.Lookup(trimmed); ok {
		return trimmed
	}
	return ""
}

func resolvePassHarness(pass, treeHash string, recCreatedAt, refTime time.Time, useFallbackWindow bool, entries []ObservedSpawnEntry, env map[string]string) string {
	explicitHarness := resolveActiveHarnessScope("", env)
	if explicitHarness != "" {
		return explicitHarness
	}
	if obs, ok := findMatchingObservedSpawn(pass, treeHash, recCreatedAt, refTime, useFallbackWindow, "", entries); ok {
		return resolveActiveHarnessScope(obs.Harness, env)
	}
	return ""
}

func requiresModelFlags(cfg *config.Config, harness string) (require bool, hasTierMap bool, reqMode string) {
	reqMode = cfg.EffectiveRequireExplicitModel()
	modelRouting := config.DefaultSpecialistsModelRouting
	if cfg != nil {
		if mr := strings.ToLower(strings.TrimSpace(cfg.Specialists.ModelRouting)); mr != "" {
			modelRouting = mr
		}
		if normHarness := strings.ToLower(strings.TrimSpace(harness)); normHarness != "" {
			hm, ok := cfg.Specialists.TierMap[normHarness]
			hasTierMap = ok && !hm.IsEmpty()
		} else {
			for _, hm := range cfg.Specialists.TierMap {
				if !hm.IsEmpty() {
					hasTierMap = true
					break
				}
			}
		}
	}
	if (cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.OrchestrationMode), "single-agent")) || modelRouting == "inherit" || reqMode == "off" {
		return false, hasTierMap, reqMode
	}
	require = reqMode == "always" || (reqMode == "with_tier_map" && hasTierMap)
	return require, hasTierMap, reqMode
}

func requiresLoadedSkill(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode)) == "single-agent" {
		return false
	}
	return cfg.RequireSpecialistSkills
}

func isBundledStewardSkillRef(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return false
	}
	if strings.HasPrefix(norm, "steward-") {
		return true
	}
	for _, seg := range strings.FieldsFunc(norm, func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.HasPrefix(seg, "steward-") {
			return true
		}
	}
	return false
}

func evaluateStampLoadedSkill(pass string, st PassStamp, cfg *config.Config) string {
	if !requiresLoadedSkill(cfg) {
		return ""
	}
	loaded := strings.TrimSpace(st.LoadedSkill)
	if loaded == "" {
		profile := strings.ToLower(strings.TrimSpace(cfg.Profile))
		if profile == "" {
			profile = "standard"
		}
		return fmt.Sprintf(
			"pass %s requires a non-empty --loaded-skill specialist reference when require_specialist_skills=true (profile=%s, orchestration_mode=%s)",
			pass,
			profile,
			cfg.OrchestrationMode,
		)
	}
	if isBundledStewardSkillRef(loaded) {
		return fmt.Sprintf(
			"pass %s cannot cite bundled workflow skill %q as --loaded-skill; bind a matched specialist SKILL.md instead",
			pass,
			prescreens.RedactSecretsInText(loaded),
		)
	}
	return ""
}

func evaluateStampModelFloor(pass string, st PassStamp, harness string, cfg *config.Config) (issues []string, warnings []string) {
	effFloor := skills.ResolveEffectiveDomainFloor(passFloorDomain(pass), harness, cfg)
	minTier, minEffort := effFloor.EffectiveMinTier, effFloor.EffectiveMinEffort
	tier := strings.ToLower(strings.TrimSpace(st.ModelTier))
	effort := strings.ToLower(strings.TrimSpace(st.Effort))
	fallbackReason := strings.TrimSpace(st.FallbackReason)
	requireFlags, hasTierMap, reqMode := requiresModelFlags(cfg, harness)
	enforceFloor := effFloor.EnforcementMode == "enforce"
	advisoryFloor := effFloor.EnforcementMode == "advisory"

	var tierAdvisory, effortAdvisory string
	switch {
	case tier == "":
		if requireFlags {
			issues = append(issues, fmt.Sprintf(
				"pass %s is missing required --model-tier (minimum floor: %s) under require_explicit_model=%s",
				pass,
				minTier,
				reqMode,
			))
		} else {
			tierAdvisory = "omitted model_tier"
		}
	case tier == config.ModelTierFallback:
		if enforceFloor && requireFlags && reqMode == "always" && hasTierMap && minTier != config.ModelTierLightweight && fallbackReason == "" {
			issues = append(issues, fmt.Sprintf(
				"pass %s stamped model_tier=fallback without --fallback-reason while tier_map is configured (minimum floor: %s)",
				pass,
				minTier,
			))
		} else {
			tierAdvisory = "model_tier=fallback"
		}
	case !config.IsValidModelTier(tier):
		issues = append(issues, fmt.Sprintf(
			"pass %s has invalid model_tier %q (expected one of %s, %s)",
			pass,
			prescreens.RedactSecretsInText(st.ModelTier),
			strings.Join(config.ValidModelTiers, ", "),
			config.ModelTierFallback,
		))
	case !config.ModelTierMeetsFloor(tier, minTier):
		safeTier := prescreens.RedactSecretsInText(tier)
		safeMinTier := prescreens.RedactSecretsInText(minTier)
		msg := fmt.Sprintf(
			"pass %s stamped model_tier %q below minimum floor %q; re-run pass at >= %s/%s and re-stamp",
			pass,
			safeTier,
			safeMinTier,
			minTier,
			minEffort,
		)
		if enforceFloor {
			issues = append(issues, msg)
		} else if advisoryFloor {
			warnings = append(warnings, msg)
		}
	}

	switch {
	case effort == "":
		if requireFlags {
			issues = append(issues, fmt.Sprintf(
				"pass %s is missing required --effort (minimum floor: %s) under require_explicit_model=%s",
				pass,
				minEffort,
				reqMode,
			))
		} else {
			effortAdvisory = "omitted effort"
		}
	case effort == config.EffortFallback:
		if enforceFloor && requireFlags && reqMode == "always" && hasTierMap && minEffort != config.EffortLow && fallbackReason == "" {
			issues = append(issues, fmt.Sprintf(
				"pass %s stamped effort=fallback without --fallback-reason while tier_map is configured (minimum floor: %s)",
				pass,
				minEffort,
			))
		} else {
			effortAdvisory = "effort=fallback"
		}
	case !config.IsValidEffortLevel(effort):
		issues = append(issues, fmt.Sprintf(
			"pass %s has invalid effort %q (expected one of %s, %s)",
			pass,
			prescreens.RedactSecretsInText(st.Effort),
			strings.Join(config.ValidEffortLevels, ", "),
			config.EffortFallback,
		))
	case !config.EffortMeetsFloor(effort, minEffort):
		safeEffort := prescreens.RedactSecretsInText(effort)
		safeMinEffort := prescreens.RedactSecretsInText(minEffort)
		msg := fmt.Sprintf(
			"pass %s stamped effort %q below minimum floor %q; re-run pass at >= %s/%s and re-stamp",
			pass,
			safeEffort,
			safeMinEffort,
			minTier,
			minEffort,
		)
		if enforceFloor {
			issues = append(issues, msg)
		} else if advisoryFloor {
			warnings = append(warnings, msg)
		}
	}

	switch {
	case tierAdvisory != "" && effortAdvisory != "":
		warnings = append(warnings, fmt.Sprintf("pass %s %s and %s (minimum floor: %s/%s)", pass, tierAdvisory, effortAdvisory, minTier, minEffort))
	case tierAdvisory != "":
		warnings = append(warnings, fmt.Sprintf("pass %s %s (minimum floor: %s)", pass, tierAdvisory, minTier))
	case effortAdvisory != "":
		warnings = append(warnings, fmt.Sprintf("pass %s %s (minimum floor: %s)", pass, effortAdvisory, minEffort))
	}

	return issues, warnings
}

func isBiDiControlRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200E || r == 0x200F || r == 0x061C
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if len(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func validateSiblingScopeNote(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return "", newReceiptError("--sibling-scope-note must be a single line")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || isBiDiControlRune(r) {
			return "", newReceiptError("--sibling-scope-note must not contain control or BiDi characters")
		}
	}
	if utf8.RuneCountInString(trimmed) > maxSiblingScopeNoteRunes {
		return "", newReceiptError("--sibling-scope-note exceeds maximum length of %d characters", maxSiblingScopeNoteRunes)
	}
	return trimmed, nil
}

func evaluateStampSiblingAttestation(st PassStamp, cfg *config.Config) (issue string, warning string) {
	if st.SiblingsChecked != nil && *st.SiblingsChecked < 0 {
		return fmt.Sprintf("pre-commit fix-verify has invalid siblings_checked %d (must be >= 0)", *st.SiblingsChecked), ""
	}
	mode := cfg.EffectiveSiblingsCheckedMode()
	if mode == "off" {
		return "", ""
	}
	var msg string
	switch {
	case st.SiblingsChecked == nil:
		msg = "pre-commit fix-verify requires --siblings-checked <N> proving whole-class sibling coverage across the touched package/surface"
	case *st.SiblingsChecked == 0 && strings.TrimSpace(st.SiblingScopeNote) == "":
		msg = "pre-commit fix-verify with --siblings-checked 0 requires --sibling-scope-note \"<reason>\" confirming no sibling sites exist"
	}
	if msg == "" {
		return "", ""
	}
	if mode == "enforce" {
		return msg, ""
	}
	return "", msg
}

func stampIsClean(s PassStamp, harness string, cfg *config.Config) bool {
	if s.Findings != 0 {
		return false
	}
	if requiresSeverityTallyForPass(s.Pass, cfg) && strings.TrimSpace(s.SeverityTally) == "" {
		return false
	}
	badFmt, nonZero := hasNonZeroSeverityTally(s.SeverityTally)
	if badFmt || nonZero {
		return false
	}
	if evaluateStampLoadedSkill(s.Pass, s, cfg) != "" {
		return false
	}
	floorIssues, _ := evaluateStampModelFloor(s.Pass, s, harness, cfg)
	if len(floorIssues) != 0 {
		return false
	}
	if s.Pass == PassFixVerify && s.PreCommit {
		if siblingIssue, _ := evaluateStampSiblingAttestation(s, cfg); siblingIssue != "" {
			return false
		}
	}
	return true
}

func loadEffectiveConfig(
	ctx context.Context,
	repoRoot string,
	provided *config.Config,
	resolveOpts config.ResolveOptions,
	skipGitContext bool,
) (*config.Config, error) {
	if provided != nil {
		return provided, nil
	}
	cfg, err := config.Load(ctx, repoRoot, config.LoadOptions{
		SkipGitContext: skipGitContext,
		HomeDir:        resolveOpts.HomeDir,
		Env:            resolveOpts.Env,
		Platform:       resolveOpts.Platform,
	})
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func prepareReceiptConfig(
	ctx context.Context,
	repoRoot string,
	provided *config.Config,
	resolveOpts config.ResolveOptions,
	skipGitContext bool,
) (context.Context, *config.Config, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if provided != nil && provided.Mode == config.ModeExcluded {
		return ctx, provided, true, nil
	}
	if err := ctx.Err(); err != nil {
		return ctx, nil, false, err
	}
	cfg, err := loadEffectiveConfig(ctx, repoRoot, provided, resolveOpts, skipGitContext)
	if err != nil {
		return ctx, nil, false, err
	}
	if cfg.Mode == config.ModeExcluded {
		return ctx, cfg, true, nil
	}
	return ctx, cfg, false, nil
}

func prepareMutatingReceiptConfig(
	ctx context.Context,
	repoRoot string,
	provided *config.Config,
	resolveOpts config.ResolveOptions,
	skipGitContext bool,
) (context.Context, *config.Config, error) {
	ctx, cfg, excluded, err := prepareReceiptConfig(ctx, repoRoot, provided, resolveOpts, skipGitContext)
	if err != nil {
		return ctx, nil, err
	}
	if excluded {
		return ctx, nil, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	return ctx, cfg, nil
}

// RecordPendingReceipt writes or updates `<storeDir>/<treeHash>.json` atomically
// inside the external sweep receipt store, preserving any existing valid stamps
// when a receipt for the exact same NonExemptTreeHash already exists.
func RecordPendingReceipt(
	repoRoot, baseRef, headSHA, treeHash string,
	zeroChangeExit bool,
	requiredPasses []string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
) (string, error) {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := validateTreeHash(treeHash); err != nil {
		return "", err
	}
	baseRef = strings.TrimSpace(baseRef)
	if baseRef != "" {
		if err := gitutil.ValidateGitRef(baseRef); err != nil {
			return "", wrapReceiptError(err, "invalid base_ref: %s", prescreens.RedactSecretsInText(err.Error()))
		}
	}
	headSHA = strings.TrimSpace(headSHA)
	if headSHA != "" {
		if err := gitutil.ValidateGitRef(headSHA); err != nil {
			return "", wrapReceiptError(err, "invalid head_sha: %s", prescreens.RedactSecretsInText(err.Error()))
		}
	}
	cleanRequired, err := normalizeRequiredPasses(requiredPasses, zeroChangeExit)
	if err != nil {
		return "", err
	}

	mode := ""
	if cfg != nil {
		mode = cfg.Mode
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return "", err
	}

	existing, _, found, err := readReceiptFromStore(loc, treeHash)
	if err != nil {
		return "", err
	}

	profile := ""
	orchMode := ""
	if cfg != nil {
		profile = cfg.Profile
		orchMode = cfg.OrchestrationMode
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	var rec *SweepReceipt
	if found && existing != nil && existing.NonExemptTreeHash == treeHash {
		rec = existing
		rec.RepoID = loc.repoID
		if baseRef != "" {
			rec.BaseRef = baseRef
		}
		if headSHA != "" {
			rec.HeadSHA = headSHA
		}
		if profile != "" {
			rec.Profile = profile
		}
		if orchMode != "" {
			rec.OrchestrationMode = orchMode
		}
		rec.RequiredReviewPasses = unionRequiredPasses(existing.RequiredReviewPasses, cleanRequired)
		if rec.Stamps == nil {
			rec.Stamps = []PassStamp{}
		}
		if strings.TrimSpace(rec.CreatedAt) == "" {
			rec.CreatedAt = nowStr
		}
		rec.UpdatedAt = nowStr
	} else {
		rec = &SweepReceipt{
			SchemaVersion:        CurrentSchemaVersion,
			RepoID:               loc.repoID,
			BaseRef:              baseRef,
			HeadSHA:              headSHA,
			NonExemptTreeHash:    treeHash,
			Profile:              profile,
			OrchestrationMode:    orchMode,
			RequiredReviewPasses: cleanRequired,
			Stamps:               []PassStamp{},
			CreatedAt:            nowStr,
			UpdatedAt:            nowStr,
		}
	}

	return writeReceiptToStore(loc, treeHash, rec)
}

// StampPass records or updates a review, audit, triage, or fix-verify pass
// stamp against the live non-exempt diff hash for repoRoot.
func StampPass(ctx context.Context, repoRoot string, opts StampOptions) (*StampResult, error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, err := prepareMutatingReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, false)
	if err != nil {
		return nil, err
	}

	pass := strings.TrimSpace(opts.Pass)
	if !validPasses[pass] {
		return nil, newReceiptError(
			"invalid pass %q (must be one of %s)",
			prescreens.RedactSecretsInText(opts.Pass),
			strings.Join(canonicalPassOrder, ", "),
		)
	}
	if opts.Findings < 0 {
		return nil, newReceiptError("findings count must be >= 0 (got %d)", opts.Findings)
	}
	if opts.ArchitectRequired {
		if pass != PassTriage {
			return nil, newReceiptError("--architect-required is only valid for --pass triage (got --pass %s)", pass)
		}
		if opts.Findings <= 0 {
			return nil, newReceiptError("--architect-required requires --findings > 0 (got %d)", opts.Findings)
		}
	}
	if opts.SiblingsChecked != nil || strings.TrimSpace(opts.SiblingScopeNote) != "" {
		if pass != PassFixVerify {
			return nil, newReceiptError("--siblings-checked and --sibling-scope-note are only valid for --pass fix-verify (got --pass %s)", pass)
		}
	}
	if opts.SiblingsChecked != nil && *opts.SiblingsChecked < 0 {
		return nil, newReceiptError("--siblings-checked must be >= 0 (got %d)", *opts.SiblingsChecked)
	}
	siblingScopeNote, err := validateSiblingScopeNote(opts.SiblingScopeNote)
	if err != nil {
		return nil, err
	}
	var siblingsChecked *int
	if pass == PassFixVerify && opts.SiblingsChecked != nil {
		v := *opts.SiblingsChecked
		siblingsChecked = &v
	}
	tally := strings.TrimSpace(opts.SeverityTally)
	if tally != "" {
		if _, _, _, _, ok := parseSeverityTally(tally); !ok {
			return nil, newReceiptError(
				"invalid severity_tally %q (expected C/H/M/L non-negative integers like 0/0/0/0)",
				prescreens.RedactSecretsInText(tally),
			)
		}
	} else if requiresSeverityTallyForPass(pass, cfg) {
		return nil, newReceiptError(
			"pass %s requires a non-empty --severity-tally (e.g., 0/0/0/0) under workflow.independent_triage=true",
			pass,
		)
	}
	modelTier, err := validateStampModelTier(opts.ModelTier)
	if err != nil {
		return nil, err
	}
	effort, err := validateStampEffort(opts.Effort)
	if err != nil {
		return nil, err
	}
	fallbackReason := strings.TrimSpace(opts.FallbackReason)
	if utf8.RuneCountInString(fallbackReason) > maxStampFieldRunes {
		return nil, newReceiptError("--fallback-reason exceeds maximum length of %d characters", maxStampFieldRunes)
	}
	agentID := strings.TrimSpace(opts.AgentID)
	if utf8.RuneCountInString(agentID) > maxStampFieldRunes {
		return nil, newReceiptError("--agent-id exceeds maximum length of %d characters", maxStampFieldRunes)
	}
	loadedSkill := strings.TrimSpace(opts.LoadedSkill)
	if utf8.RuneCountInString(loadedSkill) > maxStampFieldRunes {
		return nil, newReceiptError("--loaded-skill exceeds maximum length of %d characters", maxStampFieldRunes)
	}
	if skillErr := evaluateStampLoadedSkill(pass, PassStamp{Pass: pass, LoadedSkill: loadedSkill}, cfg); skillErr != "" {
		return nil, newReceiptError("%s", skillErr)
	}

	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(opts.BaseRef) != "" {
		if verr := ValidateWorkflowBaseRef(opts.BaseRef, "", opts.Platform); verr != nil {
			return nil, verr
		}
	}

	resolvedBase, resolvedHead, treeHash, _, err := computeLiveGitHash(ctx, storeRepo, opts.BaseRef, "", cfg)
	if err != nil {
		return nil, err
	}

	rec, _, found, err := readReceiptFromStore(loc, treeHash)
	if err != nil {
		return nil, err
	}
	recCreatedAt := receiptCreatedAt(rec)

	observedSpawns, err := loadObservedSpawnsFromStore(loc)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	useFallbackWindow := pass == PassFixVerify || (rec != nil && len(rec.RequiredReviewPasses) == 0)
	passHarness := resolvePassHarness(pass, treeHash, recCreatedAt, now, useFallbackWindow, observedSpawns, opts.Env)
	stampCandidate := PassStamp{
		Pass:           pass,
		ModelTier:      modelTier,
		Effort:         effort,
		FallbackReason: fallbackReason,
	}
	if floorIssues, _ := evaluateStampModelFloor(pass, stampCandidate, passHarness, cfg); len(floorIssues) > 0 {
		return nil, newReceiptError("%s", strings.Join(floorIssues, "; "))
	}
	if spawnIssues := evaluateObservedSpawnMatch(pass, stampCandidate, treeHash, recCreatedAt, now, useFallbackWindow, observedSpawns, opts.Env, cfg); len(spawnIssues) > 0 {
		return nil, newReceiptError("%s", strings.Join(spawnIssues, "; "))
	}

	if !found {
		if opts.PreCommit && pass == PassFixVerify {
			rec = &SweepReceipt{
				SchemaVersion:        CurrentSchemaVersion,
				RepoID:               loc.repoID,
				BaseRef:              resolvedBase,
				HeadSHA:              resolvedHead,
				NonExemptTreeHash:    treeHash,
				Profile:              cfg.Profile,
				OrchestrationMode:    cfg.OrchestrationMode,
				RequiredReviewPasses: []string{},
				Stamps:               []PassStamp{},
				CreatedAt:            nowStr,
				UpdatedAt:            nowStr,
			}
		} else {
			return nil, newReceiptError(
				"no pending sweep receipt found for current non-exempt diff (%s); run 'stewardkit sweep-prep' first",
				treeHash[:12],
			)
		}
	}

	var stagedTreeHash string
	if opts.PreCommit && pass == PassFixVerify {
		sh, zeroStaged, serr := ComputeStagedNonExemptTreeHash(ctx, storeRepo, cfg)
		if serr != nil {
			return nil, serr
		}
		if zeroStaged || strings.TrimSpace(sh) == "" || sh == emptySHA256Hex {
			return nil, newReceiptError(
				"no non-exempt staged changes found for --pre-commit --pass fix-verify; stage explicit fix paths with 'git add -- <paths>' before running 'stewardkit sweep-stamp --pre-commit --pass fix-verify'",
			)
		}
		stagedTreeHash = sh
	}

	newStamp := PassStamp{
		Pass:              pass,
		AgentID:           agentID,
		LoadedSkill:       loadedSkill,
		ModelTier:         modelTier,
		Effort:            effort,
		FallbackReason:    fallbackReason,
		Findings:          opts.Findings,
		SeverityTally:     tally,
		PreCommit:         opts.PreCommit,
		StagedTreeHash:    stagedTreeHash,
		SiblingsChecked:   siblingsChecked,
		SiblingScopeNote:  siblingScopeNote,
		ArchitectRequired: opts.ArchitectRequired,
		StampedAt:         nowStr,
	}

	replaced := false
	for i := range rec.Stamps {
		if rec.Stamps[i].Pass == pass {
			rec.Stamps[i] = newStamp
			replaced = true
			break
		}
	}
	if !replaced {
		rec.Stamps = append(rec.Stamps, newStamp)
	}
	rec.HeadSHA = resolvedHead
	if rec.BaseRef == "" {
		rec.BaseRef = resolvedBase
	}
	rec.UpdatedAt = nowStr

	receiptPath, err := writeReceiptToStore(loc, treeHash, rec)
	if err != nil {
		return nil, err
	}

	stampsByPass := make(map[string]PassStamp, len(rec.Stamps))
	for _, s := range rec.Stamps {
		stampsByPass[s.Pass] = s
	}

	completed := make([]string, 0, len(rec.RequiredReviewPasses)+1)
	missing := make([]string, 0, len(rec.RequiredReviewPasses))
	reqSet := make(map[string]bool, len(rec.RequiredReviewPasses))
	for _, reqPass := range rec.RequiredReviewPasses {
		reqSet[reqPass] = true
		reqRefTime := now
		if st, ok := stampsByPass[reqPass]; ok {
			if ts, okTS := parseObservedSpawnTimestamp(st.StampedAt); okTS {
				reqRefTime = ts
			}
		}
		reqUseFallback := reqPass == PassFixVerify || len(rec.RequiredReviewPasses) == 0
		reqHarness := resolvePassHarness(reqPass, treeHash, recCreatedAt, reqRefTime, reqUseFallback, observedSpawns, opts.Env)
		if st, ok := stampsByPass[reqPass]; ok && stampIsClean(st, reqHarness, cfg) {
			completed = append(completed, reqPass)
		} else {
			missing = append(missing, reqPass)
		}
	}
	if !reqSet[pass] && stampIsClean(newStamp, passHarness, cfg) {
		completed = append(completed, pass)
	}

	return &StampResult{
		OK:                   true,
		Mode:                 cfg.Mode,
		Pass:                 pass,
		HeadSHA:              resolvedHead,
		NonExemptTreeHash:    treeHash,
		ReceiptPath:          receiptPath,
		RequiredReviewPasses: slices.Clone(rec.RequiredReviewPasses),
		CompletedPasses:      completed,
		MissingPasses:        missing,
	}, nil
}

// VerifyReceipt validates that the live non-exempt diff hash for repoRoot has
// a valid external sweep receipt with every required review pass stamped clean
// (0 findings, zero non-zero severity counts) and Hard Ban #3 satisfied.
func VerifyReceipt(ctx context.Context, repoRoot string, opts VerifyOptions) (*VerifyResult, error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, excluded, err := prepareReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &VerifyResult{
			OK:                   true,
			Mode:                 config.ModeExcluded,
			RequiredReviewPasses: []string{},
			CompletedPasses:      []string{},
			MissingPasses:        []string{},
			FailedPasses:         []string{},
			Issues:               []string{},
			Warnings:             []string{},
		}, nil
	}

	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(opts.BaseRef) != "" {
		targetBranch := strings.TrimSpace(opts.TargetBranch)
		if targetBranch == "" {
			targetBranch = strings.TrimSpace(opts.HeadRef)
		}
		if verr := ValidateWorkflowBaseRef(opts.BaseRef, targetBranch, opts.Platform); verr != nil {
			return nil, verr
		}
	}

	var (
		resolvedBase   string
		resolvedHead   string
		treeHash       string
		zeroChangeExit bool
	)
	if opts.PreResolvedGit != nil {
		resolvedBase, resolvedHead, treeHash, zeroChangeExit, err = computePreResolvedGitHash(ctx, opts.PreResolvedGit, opts.BaseRef, cfg)
	} else {
		resolvedBase, resolvedHead, treeHash, zeroChangeExit, err = computeLiveGitHash(ctx, storeRepo, opts.BaseRef, opts.HeadRef, cfg)
	}
	if err != nil {
		if errors.Is(err, gitutil.ErrNotGitRepo) && cfg.Mode == config.ModeGlobal && gitutil.FindGitRootPureFS(storeRepo) == "" {
			return &VerifyResult{
				OK:                   true,
				Mode:                 config.ModeGlobal,
				ZeroChangeExit:       true,
				RequiredReviewPasses: []string{},
				CompletedPasses:      []string{},
				MissingPasses:        []string{},
				FailedPasses:         []string{},
				Issues:               []string{},
				Warnings:             []string{},
			}, nil
		}
		return nil, err
	}

	if zeroChangeExit {
		return &VerifyResult{
			OK:                   true,
			Mode:                 cfg.Mode,
			BaseRef:              resolvedBase,
			HeadSHA:              resolvedHead,
			NonExemptTreeHash:    treeHash,
			ZeroChangeExit:       true,
			RequiredReviewPasses: []string{},
			CompletedPasses:      []string{},
			MissingPasses:        []string{},
			FailedPasses:         []string{},
			Issues:               []string{},
			Warnings:             []string{},
		}, nil
	}

	rec, receiptPath, found, err := readReceiptFromStore(loc, treeHash)
	if err != nil {
		return nil, err
	}
	observedSpawns, err := loadObservedSpawnsFromStore(loc)
	if err != nil {
		return nil, err
	}
	if !found {
		return &VerifyResult{
			OK:                   false,
			Mode:                 cfg.Mode,
			BaseRef:              resolvedBase,
			HeadSHA:              resolvedHead,
			NonExemptTreeHash:    treeHash,
			ZeroChangeExit:       false,
			ReceiptPath:          receiptPath,
			RequiredReviewPasses: []string{},
			CompletedPasses:      []string{},
			MissingPasses:        []string{},
			FailedPasses:         []string{},
			Issues: []string{
				fmt.Sprintf(
					"no sweep receipt found for current non-exempt diff (%s); run 'stewardkit sweep-prep' and stamp all required review passes via 'stewardkit sweep-stamp'",
					treeHash[:12],
				),
			},
			Warnings: []string{},
		}, nil
	}

	issues := []string{}
	warnings := []string{}
	required := slices.Clone(rec.RequiredReviewPasses)
	if len(required) == 0 {
		issues = append(issues, "sweep receipt has no required review passes; run 'stewardkit sweep-prep' and stamp all required passes via 'stewardkit sweep-stamp'")
	} else {
		if !slices.Contains(required, PassCodeReview) {
			issues = append(issues, "sweep receipt is missing required 'code-review' pass; re-run 'stewardkit sweep-prep'")
		}
		if cfg.Workflow.IndependentTriage && !slices.Contains(required, PassTriage) {
			issues = append(issues, "sweep receipt is missing required 'triage' pass for workflow.independent_triage=true; re-run 'stewardkit sweep-prep'")
		}
		if cfg.Bar.EffectiveSecurityAuditMode() == "always" && !slices.Contains(required, PassSecurityAudit) {
			issues = append(issues, "sweep receipt is missing required 'security-audit' pass for bar.security_audit_mode=always; re-run 'stewardkit sweep-prep'")
		}
		if cfg.Bar.EffectivePerformanceAuditMode() == "always" && !slices.Contains(required, PassPerformanceAudit) {
			issues = append(issues, "sweep receipt is missing required 'performance-audit' pass for bar.performance_audit_mode=always; re-run 'stewardkit sweep-prep'")
		}
		if cfg.Bar.EffectiveVerifierAuditMode() == "always" && !slices.Contains(required, PassVerifier) {
			issues = append(issues, "sweep receipt is missing required 'verifier' pass for bar.verifier_audit_mode=always; re-run 'stewardkit sweep-prep'")
		}
		if cfg.Bar.EffectiveReleaseAuditMode() == "always" && !slices.Contains(required, PassReleaseManager) {
			issues = append(issues, "sweep receipt is missing required 'release-manager' pass for bar.release_audit_mode=always; re-run 'stewardkit sweep-prep'")
		}
	}

	stampsByPass := make(map[string]PassStamp, len(rec.Stamps))
	for _, st := range rec.Stamps {
		if !validPasses[st.Pass] {
			issues = append(issues, fmt.Sprintf("sweep receipt contains unknown pass stamp %q", prescreens.RedactSecretsInText(st.Pass)))
			continue
		}
		stampsByPass[st.Pass] = st
	}

	missingSet := make(map[string]bool)
	failedSet := make(map[string]bool)
	recCreated := receiptCreatedAt(rec)

	for _, reqPass := range required {
		if !validPasses[reqPass] {
			failedSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("sweep receipt lists unknown required pass %q", prescreens.RedactSecretsInText(reqPass)))
			continue
		}
		st, ok := stampsByPass[reqPass]
		if !ok {
			missingSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("missing required pass %q; complete it and run 'stewardkit sweep-stamp --pass %s'", prescreens.RedactSecretsInText(reqPass), reqPass))
			continue
		}
		if st.Findings != 0 {
			failedSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("required pass %s recorded %d finding(s); fix findings and re-stamp cleanly", reqPass, st.Findings))
		}
		if requiresSeverityTallyForPass(reqPass, cfg) && strings.TrimSpace(st.SeverityTally) == "" {
			failedSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("required pass %s is missing required severity_tally (expected 0/0/0/0) under workflow.independent_triage=true", reqPass))
		}
		badFmt, nonZero := hasNonZeroSeverityTally(st.SeverityTally)
		if badFmt {
			failedSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("required pass %s has invalid severity_tally %q (expected 0/0/0/0)", reqPass, prescreens.RedactSecretsInText(st.SeverityTally)))
		} else if nonZero {
			failedSet[reqPass] = true
			issues = append(issues, fmt.Sprintf("required pass %s has non-zero severity_tally %q (must be 0/0/0/0)", reqPass, prescreens.RedactSecretsInText(st.SeverityTally)))
		}
		if skillIssue := evaluateStampLoadedSkill(reqPass, st, cfg); skillIssue != "" {
			failedSet[reqPass] = true
			issues = append(issues, skillIssue)
		}
		refTime := time.Now().UTC()
		if ts, okTS := parseObservedSpawnTimestamp(st.StampedAt); okTS {
			refTime = ts
		}
		useFallbackWindow := reqPass == PassFixVerify || (rec != nil && len(rec.RequiredReviewPasses) == 0)
		passHarness := resolvePassHarness(reqPass, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env)
		floorIssues, floorWarnings := evaluateStampModelFloor(reqPass, st, passHarness, cfg)
		if len(floorIssues) > 0 {
			failedSet[reqPass] = true
			issues = append(issues, floorIssues...)
		}
		if len(floorWarnings) > 0 {
			warnings = append(warnings, floorWarnings...)
		}
		if spawnIssues := evaluateObservedSpawnMatch(reqPass, st, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env, cfg); len(spawnIssues) > 0 {
			failedSet[reqPass] = true
			issues = append(issues, spawnIssues...)
		}
	}

	// Also enforce model/effort minimum floor and observed spawn parity on any
	// non-required stamped pass (such as fix-verify mapped to triage's
	// standard/high floor) so explicit post-compaction downgrades fail closed
	// consistently.
	for _, passName := range canonicalPassOrder {
		if slices.Contains(required, passName) {
			continue
		}
		st, ok := stampsByPass[passName]
		if !ok {
			continue
		}
		refTime := time.Now().UTC()
		if ts, okTS := parseObservedSpawnTimestamp(st.StampedAt); okTS {
			refTime = ts
		}
		useFallbackWindow := passName == PassFixVerify || (rec != nil && len(rec.RequiredReviewPasses) == 0)
		passHarness := resolvePassHarness(passName, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env)
		floorIssues, floorWarnings := evaluateStampModelFloor(passName, st, passHarness, cfg)
		if len(floorIssues) > 0 {
			failedSet[passName] = true
			issues = append(issues, floorIssues...)
		}
		if len(floorWarnings) > 0 {
			warnings = append(warnings, floorWarnings...)
		}
		if spawnIssues := evaluateObservedSpawnMatch(passName, st, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env, cfg); len(spawnIssues) > 0 {
			failedSet[passName] = true
			issues = append(issues, spawnIssues...)
		}
	}

	// Hard Ban #3: distinct independent triager required when subagents may be
	// active (orchestration_mode != "single-agent") and workflow.independent_triage=true.
	enforceHardBan3 := strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode)) != "single-agent" &&
		cfg.Workflow.IndependentTriage &&
		slices.Contains(required, PassTriage)
	if enforceHardBan3 {
		triageStamp, hasTriage := stampsByPass[PassTriage]
		triageAgent := ""
		if hasTriage {
			triageAgent = strings.TrimSpace(triageStamp.AgentID)
			if triageAgent == "" {
				failedSet[PassTriage] = true
				issues = append(issues, fmt.Sprintf("Hard Ban #3 violation: triage pass requires a non-empty agent_id under orchestration_mode=%s", cfg.OrchestrationMode))
			}
		}
		for _, revPass := range reviewerPasses {
			revStamp, hasRev := stampsByPass[revPass]
			if !hasRev {
				continue
			}
			revAgent := strings.TrimSpace(revStamp.AgentID)
			if revAgent == "" {
				failedSet[revPass] = true
				issues = append(issues, fmt.Sprintf(
					"Hard Ban #3 violation: %s pass requires a non-empty agent_id under orchestration_mode=%s",
					revPass,
					cfg.OrchestrationMode,
				))
				continue
			}
			if hasTriage && triageAgent != "" && revAgent == triageAgent {
				failedSet[PassTriage] = true
				issues = append(issues, fmt.Sprintf(
					"Hard Ban #3 violation: triage agent_id %q must differ from %s reviewer agent_id under orchestration_mode=%s",
					prescreens.RedactSecretsInText(triageAgent),
					revPass,
					cfg.OrchestrationMode,
				))
			}
		}
	}

	completed := make([]string, 0, len(required))
	missing := make([]string, 0, len(missingSet))
	failed := make([]string, 0, len(failedSet))
	for _, reqPass := range required {
		switch {
		case missingSet[reqPass]:
			missing = append(missing, reqPass)
		case failedSet[reqPass]:
			failed = append(failed, reqPass)
		default:
			completed = append(completed, reqPass)
		}
	}

	for _, passName := range canonicalPassOrder {
		if failedSet[passName] && !slices.Contains(required, passName) {
			failed = append(failed, passName)
		}
	}

	return &VerifyResult{
		OK:                   len(issues) == 0 && len(missing) == 0 && len(failed) == 0,
		Mode:                 cfg.Mode,
		BaseRef:              resolvedBase,
		HeadSHA:              resolvedHead,
		NonExemptTreeHash:    treeHash,
		ZeroChangeExit:       false,
		ReceiptPath:          receiptPath,
		RequiredReviewPasses: required,
		CompletedPasses:      completed,
		MissingPasses:        missing,
		FailedPasses:         failed,
		Issues:               issues,
		Warnings:             warnings,
	}, nil
}

// VerifyPreCommitFixVerify validates that the current non-exempt diff hash for
// repoRoot has a valid external sweep receipt containing a clean, attributed
// `--pre-commit` fix-verify pass stamp using last-write-wins semantics.
// Enforces schema_version and non_exempt_tree_hash integrity via the canonical
// receipt store reader, verifies stampIsClean, and enforces Hard Ban #3
// non-empty agent_id when orchestration_mode != "single-agent". Honors
// config.ModeExcluded with zero I/O.
func VerifyPreCommitFixVerify(ctx context.Context, repoRoot string, opts VerifyOptions) (verified bool, detail string, err error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, excluded, err := prepareReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, false)
	if err != nil {
		return false, "", err
	}
	if excluded {
		return false, "excluded by user config (projectless.exclude_paths)", nil
	}

	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	if err != nil {
		return false, "", err
	}

	if strings.TrimSpace(opts.BaseRef) != "" {
		targetBranch := strings.TrimSpace(opts.TargetBranch)
		if targetBranch == "" {
			targetBranch = strings.TrimSpace(opts.HeadRef)
		}
		if verr := ValidateWorkflowBaseRef(opts.BaseRef, targetBranch, opts.Platform); verr != nil {
			return false, "", verr
		}
	}

	var treeHash string
	if opts.PreResolvedGit != nil {
		_, _, treeHash, _, err = computePreResolvedGitHash(ctx, opts.PreResolvedGit, opts.BaseRef, cfg)
	} else {
		_, _, treeHash, _, err = computeLiveGitHash(ctx, storeRepo, opts.BaseRef, opts.HeadRef, cfg)
	}
	if err != nil {
		return false, "", err
	}

	rec, _, found, err := readReceiptFromStore(loc, treeHash)
	if err != nil {
		return false, "", err
	}
	if !found {
		return false, fmt.Sprintf(
			"no --pre-commit fix-verify stamp found for current tree (%s); run 'stewardkit sweep-stamp --pass fix-verify --pre-commit'",
			treeHash[:12],
		), nil
	}

	var (
		latestStamp PassStamp
		hasFixStamp bool
	)
	for _, st := range rec.Stamps {
		if st.Pass == PassFixVerify {
			latestStamp = st
			hasFixStamp = true
		}
	}
	if !hasFixStamp || !latestStamp.PreCommit {
		return false, fmt.Sprintf(
			"sweep receipt (%s) is missing a --pre-commit fix-verify stamp; run 'stewardkit sweep-stamp --pass fix-verify --pre-commit'",
			treeHash[:12],
		), nil
	}

	observedSpawns, err := loadObservedSpawnsFromStore(loc)
	if err != nil {
		return false, "", err
	}
	recCreated := receiptCreatedAt(rec)
	refTime := time.Now().UTC()
	if ts, okTS := parseObservedSpawnTimestamp(latestStamp.StampedAt); okTS {
		refTime = ts
	}
	useFallbackWindow := true
	fixHarness := resolvePassHarness(PassFixVerify, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env)
	if spawnIssues := evaluateObservedSpawnMatch(PassFixVerify, latestStamp, treeHash, recCreated, refTime, useFallbackWindow, observedSpawns, opts.Env, cfg); len(spawnIssues) > 0 {
		return false, strings.Join(spawnIssues, "; "), nil
	}

	if !stampIsClean(latestStamp, fixHarness, cfg) {
		if latestStamp.Findings != 0 {
			return false, fmt.Sprintf(
				"pre-commit fix-verify stamp recorded %d finding(s); resolve before committing",
				latestStamp.Findings,
			), nil
		}
		badFmt, nonZero := hasNonZeroSeverityTally(latestStamp.SeverityTally)
		if badFmt {
			return false, fmt.Sprintf(
				"pre-commit fix-verify stamp has invalid severity_tally %q (expected 0/0/0/0)",
				prescreens.RedactSecretsInText(latestStamp.SeverityTally),
			), nil
		}
		if nonZero {
			return false, fmt.Sprintf(
				"pre-commit fix-verify stamp recorded non-zero severity_tally %q (must be 0/0/0/0)",
				prescreens.RedactSecretsInText(latestStamp.SeverityTally),
			), nil
		}
		if skillIssue := evaluateStampLoadedSkill(PassFixVerify, latestStamp, cfg); skillIssue != "" {
			return false, skillIssue, nil
		}
		floorIssues, _ := evaluateStampModelFloor(PassFixVerify, latestStamp, fixHarness, cfg)
		if len(floorIssues) > 0 {
			return false, strings.Join(floorIssues, "; "), nil
		}
		if siblingIssue, _ := evaluateStampSiblingAttestation(latestStamp, cfg); siblingIssue != "" {
			return false, siblingIssue, nil
		}
	}

	_, floorWarnings := evaluateStampModelFloor(PassFixVerify, latestStamp, fixHarness, cfg)
	siblingIssue, siblingWarning := evaluateStampSiblingAttestation(latestStamp, cfg)
	if siblingIssue != "" {
		return false, siblingIssue, nil
	}
	advisories := append([]string(nil), floorWarnings...)
	if siblingWarning != "" {
		advisories = append(advisories, siblingWarning)
	}

	if strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode)) != "single-agent" {
		fixAgent := strings.TrimSpace(latestStamp.AgentID)
		if fixAgent == "" {
			return false, fmt.Sprintf(
				"Hard Ban #3 violation: pre-commit fix-verify pass requires a non-empty agent_id under orchestration_mode=%s",
				cfg.OrchestrationMode,
			), nil
		}
		if cfg.Workflow.IndependentTriage {
			for _, st := range rec.Stamps {
				if !slices.Contains(reviewerPasses, st.Pass) {
					continue
				}
				if strings.TrimSpace(st.AgentID) == fixAgent {
					return false, fmt.Sprintf(
						"Hard Ban #3 violation: pre-commit fix-verify agent_id %q must differ from %s reviewer agent_id under orchestration_mode=%s",
						prescreens.RedactSecretsInText(fixAgent),
						st.Pass,
						cfg.OrchestrationMode,
					), nil
				}
			}
		}
	}

	var liveStagedHash string
	var liveZeroStaged bool
	if opts.PreResolvedGit != nil {
		gitToplevel, repoSubpath, _, _, _, caseInsensitive, verr := validatePreResolvedGit(opts.PreResolvedGit, opts.BaseRef)
		if verr != nil {
			return false, "", verr
		}
		if cfg.Mode == config.ModeGlobal {
			repoSubpath = ""
		}
		liveStagedHash, liveZeroStaged, err = computeStagedNonExemptTreeHashFromGit(ctx, gitToplevel, repoSubpath, caseInsensitive, cfg)
	} else {
		liveStagedHash, liveZeroStaged, err = ComputeStagedNonExemptTreeHash(ctx, storeRepo, cfg)
	}
	if err != nil {
		return false, "", err
	}
	stampedHash := strings.TrimSpace(latestStamp.StagedTreeHash)
	if !sha256HexRE.MatchString(stampedHash) || stampedHash == emptySHA256Hex {
		return false, fmt.Sprintf(
			"pre-commit fix-verify stamp (%s) is missing, invalid, or bound to an empty staged diff; stage explicit fix paths with 'git add -- <paths>' and re-run 'stewardkit sweep-stamp --pass fix-verify --pre-commit'",
			treeHash[:12],
		), nil
	}
	if liveZeroStaged || liveStagedHash == emptySHA256Hex {
		return false, fmt.Sprintf(
			"no non-exempt staged changes found for pre-commit fix-verify (%s); stage explicit fix paths with 'git add -- <paths>' before committing or advancing S5 -> S6",
			treeHash[:12],
		), nil
	}
	if stampedHash != liveStagedHash {
		return false, fmt.Sprintf(
			"staged changes (%s) no longer match pre-commit fix-verify stamp (%s); re-verify fixes and re-run 'stewardkit sweep-stamp --pass fix-verify --pre-commit'",
			liveStagedHash[:12],
			stampedHash[:12],
		), nil
	}

	if len(advisories) > 0 {
		return true, fmt.Sprintf("verified pre-commit fix-verify stamp (%s); advisory: %s", treeHash[:12], strings.Join(advisories, "; ")), nil
	}
	return true, fmt.Sprintf("verified pre-commit fix-verify stamp (%s)", treeHash[:12]), nil
}

func unionRequiredPasses(existing, incoming []string) []string {
	seen := make(map[string]bool, len(existing)+len(incoming))
	for _, p := range existing {
		if validPasses[p] && p != PassFixVerify {
			seen[p] = true
		}
	}
	for _, p := range incoming {
		if validPasses[p] && p != PassFixVerify {
			seen[p] = true
		}
	}
	out := make([]string, 0, len(seen))
	for _, p := range canonicalPassOrder {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out
}

func firstResolveOpts(opts []config.ResolveOptions) config.ResolveOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return config.ResolveOptions{}
}

// ReadReceipt loads an existing sweep receipt for treeHash from the external
// sweeps state directory without mutating disk. Returns (nil, false, nil) when
// no receipt exists for treeHash.
func ReadReceipt(repoRoot, mode, treeHash string, opts ...config.ResolveOptions) (*SweepReceipt, bool, error) {
	if mode == config.ModeExcluded {
		return nil, false, nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return nil, false, err
	}
	rec, _, found, err := readReceiptFromStore(loc, treeHash)
	if err != nil || !found {
		return nil, false, err
	}
	return rec, true, nil
}

func loadObservedSpawnsFromStore(loc storeLocation) ([]ObservedSpawnEntry, error) {
	entries, _, err := loadObservedSpawnsFromStoreWithPresence(loc)
	return entries, err
}

func loadObservedSpawnsFromStoreWithPresence(loc storeLocation) ([]ObservedSpawnEntry, bool, error) {
	rawText, fullPath, found, err := readFileFromStore(loc, spawnLogFileName, "observed spawn log")
	if err != nil {
		return nil, false, err
	}
	if !found {
		return []ObservedSpawnEntry{}, false, nil
	}
	var doc observedSpawnLog
	if jerr := json.Unmarshal([]byte(rawText), &doc); jerr != nil {
		return nil, true, wrapReceiptError(
			jerr,
			"corrupt observed spawn log JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if doc.SchemaVersion != CurrentSchemaVersion {
		return nil, true, newReceiptError(
			"unsupported observed spawn log schema_version %d at %s",
			doc.SchemaVersion,
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	if doc.Entries == nil {
		return []ObservedSpawnEntry{}, true, nil
	}
	return doc.Entries, true, nil
}

// RecordObservedSpawn appends a permitted subagent/swarm spawn entry to the
// bounded (<= 64 entries), os.Root-contained external `spawn_log.json` under
// the repository's sweeps state directory, serialized via `spawn_log.lock`.
// Fails closed on config.ModeExcluded.
func RecordObservedSpawn(repoRoot, mode string, entry ObservedSpawnEntry, opts ...config.ResolveOptions) error {
	return RecordObservedSpawns(repoRoot, mode, []ObservedSpawnEntry{entry}, opts...)
}

// RecordObservedSpawns batch-appends permitted subagent/swarm spawn entries to
// the bounded (<= 64 entries), os.Root-contained external `spawn_log.json`
// under a single `spawn_log.lock` acquisition, read, and atomic write.
// Returns nil immediately with zero disk I/O when newEntries is empty.
// Fails closed on config.ModeExcluded.
func RecordObservedSpawns(repoRoot, mode string, newEntries []ObservedSpawnEntry, opts ...config.ResolveOptions) error {
	if mode == config.ModeExcluded {
		return newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if len(newEntries) == 0 {
		return nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return err
	}
	unlock, err := acquireStoreLock(context.Background(), loc, spawnLogLockFileName, "observed spawn log lock", time.Now)
	if err != nil {
		return err
	}
	defer unlock()

	entries, err := loadObservedSpawnsFromStore(loc)
	if err != nil {
		return err
	}
	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	for _, entry := range newEntries {
		redacted := entry.RedactedCopy()
		var modelCapable *bool
		if redacted.ModelCapable != nil {
			v := *redacted.ModelCapable
			modelCapable = &v
		}
		norm := ObservedSpawnEntry{
			Timestamp:      truncateUTF8Runes(strings.TrimSpace(redacted.Timestamp), maxTelemetryFieldRunes),
			TreeHash:       truncateUTF8Runes(strings.TrimSpace(redacted.TreeHash), maxTelemetryFieldRunes),
			Domain:         truncateUTF8Runes(strings.ToLower(strings.TrimSpace(redacted.Domain)), maxTelemetryFieldRunes),
			LoadedSkill:    truncateUTF8Runes(strings.TrimSpace(redacted.LoadedSkill), maxTelemetryFieldRunes),
			Model:          truncateUTF8Runes(strings.TrimSpace(redacted.Model), maxTelemetryFieldRunes),
			ResolvedTier:   truncateUTF8Runes(strings.ToLower(strings.TrimSpace(redacted.ResolvedTier)), maxTelemetryFieldRunes),
			ResolvedEffort: truncateUTF8Runes(strings.ToLower(strings.TrimSpace(redacted.ResolvedEffort)), maxTelemetryFieldRunes),
			Harness:        truncateUTF8Runes(strings.ToLower(strings.TrimSpace(redacted.Harness)), maxTelemetryFieldRunes),
			ModelCapable:   modelCapable,
			Source:         truncateUTF8Runes(strings.ToLower(strings.TrimSpace(redacted.Source)), maxTelemetryFieldRunes),
		}
		if norm.Timestamp == "" {
			norm.Timestamp = nowTS
		}
		entries = append(entries, norm)
	}
	if len(entries) > maxObservedSpawns {
		entries = entries[len(entries)-maxObservedSpawns:]
	}

	prefix := fmt.Sprintf(`{"schema_version":%d,"entries":[`, CurrentSchemaVersion)
	const suffix = "]}\n"
	encoded := make([][]byte, len(entries))
	totalBytes := len(prefix) + len(suffix)
	for i := range entries {
		raw, merr := prescreens.MarshalJSONNoEscape(observedSpawnEntryAlias(entries[i].RedactedCopy()))
		if merr != nil {
			return wrapReceiptError(merr, "unable to encode observed spawn log JSON: %s", prescreens.RedactSecretsInText(merr.Error()))
		}
		encoded[i] = raw
		totalBytes += len(raw)
		if i > 0 {
			totalBytes++
		}
	}

	start := 0
	for start < len(encoded) && int64(totalBytes) > maxReceiptBytes {
		totalBytes -= len(encoded[start])
		if start+1 < len(encoded) {
			totalBytes-- // comma separating encoded[start] from encoded[start+1]
		}
		start++
	}

	var buf bytes.Buffer
	buf.Grow(totalBytes)
	buf.WriteString(prefix)
	for i := start; i < len(encoded); i++ {
		if i > start {
			buf.WriteByte(',')
		}
		buf.Write(encoded[i])
	}
	buf.WriteString(suffix)
	_, err = writeRawJSONToStore(loc, spawnLogFileName, "observed spawn log", buf.Bytes())
	return err
}

// LoadObservedSpawns reads all recorded observed spawn entries from the
// external `spawn_log.json` under the repository's sweeps state directory.
// Returns an empty slice with zero disk I/O when mode == config.ModeExcluded
// or when no log file exists yet.
func LoadObservedSpawns(repoRoot, mode string, opts ...config.ResolveOptions) ([]ObservedSpawnEntry, error) {
	if mode == config.ModeExcluded {
		return []ObservedSpawnEntry{}, nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return nil, err
	}
	return loadObservedSpawnsFromStore(loc)
}

const observedSpawnFallbackWindow = 15 * time.Minute
const observedSpawnFutureDriftTolerance = time.Minute

func parseObservedSpawnTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

func receiptCreatedAt(rec *SweepReceipt) time.Time {
	if rec == nil {
		return time.Time{}
	}
	if ts, ok := parseObservedSpawnTimestamp(rec.CreatedAt); ok {
		return ts
	}
	if len(rec.Stamps) == 0 {
		if ts, ok := parseObservedSpawnTimestamp(rec.UpdatedAt); ok {
			return ts
		}
	}
	return time.Time{}
}

func observedSpawnFallbackEligible(entry ObservedSpawnEntry, recCreatedAt, refTime time.Time, useFallbackWindow bool) bool {
	ts, ok := parseObservedSpawnTimestamp(entry.Timestamp)
	if !ok {
		return false
	}
	if refTime.IsZero() {
		refTime = time.Now().UTC()
	}
	if useFallbackWindow || recCreatedAt.IsZero() {
		if ts.After(refTime.Add(observedSpawnFutureDriftTolerance)) {
			return false
		}
		return refTime.Sub(ts) <= observedSpawnFallbackWindow
	}
	return !ts.Before(recCreatedAt)
}

func observedSpawnMatchesPass(entry ObservedSpawnEntry, pass string) bool {
	dom := strings.ToLower(strings.TrimSpace(entry.Domain))
	if dom == "" {
		return false
	}
	return dom == pass || dom == passFloorDomain(pass)
}

func observedSpawnMatchesHarness(entry ObservedSpawnEntry, activeHarness string) bool {
	if activeHarness == "" {
		return true
	}
	normEntryHarness := strings.ToLower(strings.TrimSpace(entry.Harness))
	return normEntryHarness == "" || normEntryHarness == activeHarness
}

func findMatchingObservedSpawn(pass, treeHash string, recCreatedAt, refTime time.Time, useFallbackWindow bool, activeHarness string, entries []ObservedSpawnEntry) (ObservedSpawnEntry, bool) {
	if len(entries) == 0 {
		return ObservedSpawnEntry{}, false
	}
	normHarness := strings.ToLower(strings.TrimSpace(activeHarness))
	// Pre-commit fix-verify has no frozen tree hash; require TreeHash == "" so
	// Round 1 frozen triage entries never cross-contaminate Round 2 fix-verify.
	if pass != PassFixVerify && treeHash != "" {
		for i := len(entries) - 1; i >= 0; i-- {
			if strings.TrimSpace(entries[i].TreeHash) == treeHash &&
				observedSpawnMatchesPass(entries[i], pass) &&
				observedSpawnMatchesHarness(entries[i], normHarness) {
				return entries[i], true
			}
		}
	}
	// Fallback: newest active-sweep entry with empty TreeHash within the receipt
	// lifetime (or within observedSpawnFallbackWindow relative to refTime when
	// unfrozen, forbidding >1m future drift).
	if refTime.IsZero() {
		refTime = time.Now().UTC()
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if strings.TrimSpace(entries[i].TreeHash) == "" &&
			observedSpawnMatchesPass(entries[i], pass) &&
			observedSpawnMatchesHarness(entries[i], normHarness) &&
			observedSpawnFallbackEligible(entries[i], recCreatedAt, refTime, useFallbackWindow) {
			return entries[i], true
		}
	}
	return ObservedSpawnEntry{}, false
}

func observedModelMatchesConfiguredTier(model, harness, obsTier, stampTier, pass string, cfg *config.Config) bool {
	if cfg == nil || len(cfg.Specialists.TierMap) == 0 {
		return false
	}
	want := strings.TrimSpace(model)
	if want == "" || !config.IsValidModelTier(obsTier) || !config.IsValidModelTier(stampTier) {
		return false
	}
	floorDomain := passFloorDomain(pass)
	effFloor := skills.ResolveEffectiveDomainFloor(floorDomain, harness, cfg)
	minTier := effFloor.EffectiveMinTier
	// Never allow a below-floor observed spawn or an upward concrete tier spoof
	// (stampTier > obsTier) to bypass cross-verification via shared tier_map or
	// .domains.<pass> entries.
	if !config.ModelTierMeetsFloor(obsTier, minTier) || config.ModelTierRank(stampTier) > config.ModelTierRank(obsTier) {
		return false
	}
	tierMeetsFloor := config.ModelTierMeetsFloor(stampTier, minTier)
	checkHarnessMap := func(hm config.HarnessTierMap) bool {
		inAnyTier := false
		for _, tier := range config.ValidModelTiers {
			for _, candidate := range hm.TierModels(tier) {
				if strings.EqualFold(strings.TrimSpace(candidate), want) {
					inAnyTier = true
					if tier == stampTier {
						return true
					}
				}
			}
		}
		if !inAnyTier && tierMeetsFloor {
			for _, candidate := range hm.Domains[pass] {
				if strings.EqualFold(strings.TrimSpace(candidate), want) {
					return true
				}
			}
			if floorDomain != pass {
				for _, candidate := range hm.Domains[floorDomain] {
					if strings.EqualFold(strings.TrimSpace(candidate), want) {
						return true
					}
				}
			}
		}
		return false
	}
	normHarness := strings.ToLower(strings.TrimSpace(harness))
	if normHarness != "" {
		hm, ok := cfg.Specialists.TierMap[normHarness]
		if !ok || hm.IsEmpty() {
			return false
		}
		return checkHarnessMap(hm)
	}
	for _, hm := range cfg.Specialists.TierMap {
		if hm.IsEmpty() {
			continue
		}
		if checkHarnessMap(hm) {
			return true
		}
	}
	return false
}

func evaluateObservedSpawnMatch(pass string, st PassStamp, treeHash string, recCreatedAt, refTime time.Time, useFallbackWindow bool, entries []ObservedSpawnEntry, env map[string]string, cfg *config.Config) []string {
	if cfg != nil && (strings.EqualFold(strings.TrimSpace(cfg.OrchestrationMode), "single-agent") ||
		strings.EqualFold(strings.TrimSpace(cfg.Specialists.ModelRouting), "inherit")) {
		return nil
	}
	explicitHarness := resolveActiveHarnessScope("", env)
	obs, ok := findMatchingObservedSpawn(pass, treeHash, recCreatedAt, refTime, useFallbackWindow, explicitHarness, entries)
	if !ok {
		return nil
	}
	safeObsModel := prescreens.RedactSecretsInText(strings.TrimSpace(obs.Model))
	if safeObsModel == "" {
		safeObsModel = "(unknown)"
	}
	obsTier := strings.ToLower(strings.TrimSpace(obs.ResolvedTier))
	obsEffort := strings.ToLower(strings.TrimSpace(obs.ResolvedEffort))
	stampTier := strings.ToLower(strings.TrimSpace(st.ModelTier))
	stampEffort := strings.ToLower(strings.TrimSpace(st.Effort))

	obsHarness := explicitHarness
	if obsHarness == "" {
		obsHarness = resolveActiveHarnessScope(obs.Harness, env)
	}
	effFloor := skills.ResolveEffectiveDomainFloor(passFloorDomain(pass), obsHarness, cfg)
	minTier, minEffort := effFloor.EffectiveMinTier, effFloor.EffectiveMinEffort
	if effFloor.EnforcementMode == "off" {
		return nil
	}
	userAuthModel := effFloor.IsAuthorizedModel(obs.Model)
	formatBelowFloorHint := func() string {
		if userAuthModel {
			return fmt.Sprintf("re-stamp matching user-authorized model %q", safeObsModel)
		}
		return fmt.Sprintf(
			`re-run pass at >= %s/%s or stamp --model-tier fallback --effort fallback --fallback-reason "<reason>"`,
			minTier,
			minEffort,
		)
	}

	var issues []string
	if obsTier != "" && config.IsValidModelTier(obsTier) && config.IsValidModelTier(stampTier) && stampTier != obsTier &&
		!observedModelMatchesConfiguredTier(obs.Model, obsHarness, obsTier, stampTier, pass, cfg) {
		tierHint := fmt.Sprintf("re-stamp with --model-tier %s", obsTier)
		if !config.ModelTierMeetsFloor(obsTier, minTier) {
			tierHint = formatBelowFloorHint()
		}
		issues = append(issues, fmt.Sprintf(
			"pass %s stamped --model-tier %q contradicts observed spawn model %q (resolved tier %q); %s",
			pass,
			prescreens.RedactSecretsInText(stampTier),
			safeObsModel,
			prescreens.RedactSecretsInText(obsTier),
			tierHint,
		))
	}
	if obsEffort != "" && config.IsValidEffortLevel(obsEffort) && config.IsValidEffortLevel(stampEffort) && stampEffort != obsEffort {
		effortHint := fmt.Sprintf("re-stamp with --effort %s", obsEffort)
		if !config.EffortMeetsFloor(obsEffort, minEffort) {
			effortHint = formatBelowFloorHint()
		}
		issues = append(issues, fmt.Sprintf(
			"pass %s stamped --effort %q contradicts observed spawn model %q (resolved effort %q); %s",
			pass,
			prescreens.RedactSecretsInText(stampEffort),
			safeObsModel,
			prescreens.RedactSecretsInText(obsEffort),
			effortHint,
		))
	}
	return issues
}

// WriteCoordinatorAckPending atomically persists the external
// `coordinator_ack_pending.json` pause-and-verify latch inside the sweeps
// state directory with zero repo footprint. Fails closed on config.ModeExcluded.
func WriteCoordinatorAckPending(repoRoot, mode string, pending CoordinatorAckPending, opts ...config.ResolveOptions) error {
	if mode == config.ModeExcluded {
		return newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return err
	}
	pending = pending.RedactedCopy()
	pending.SchemaVersion = CurrentSchemaVersion
	pending.SessionID = truncateUTF8Runes(strings.TrimSpace(pending.SessionID), maxTelemetryFieldRunes)
	pending.Format = truncateUTF8Runes(strings.ToLower(strings.TrimSpace(pending.Format)), maxTelemetryFieldRunes)
	pending.Event = truncateUTF8Runes(strings.TrimSpace(pending.Event), maxTelemetryFieldRunes)
	pending.Phase = truncateUTF8Runes(strings.TrimSpace(pending.Phase), maxTelemetryFieldRunes)
	pending.Tier = truncateUTF8Runes(strings.TrimSpace(pending.Tier), maxTelemetryFieldRunes)
	pending.Effort = truncateUTF8Runes(strings.TrimSpace(pending.Effort), maxTelemetryFieldRunes)
	pending.Reason = truncateUTF8Runes(strings.TrimSpace(pending.Reason), maxTelemetryFieldRunes)
	pending.CreatedAt = truncateUTF8Runes(strings.TrimSpace(pending.CreatedAt), maxTelemetryFieldRunes)
	if pending.CreatedAt == "" {
		pending.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err = writeJSONToStore(loc, coordinatorAckFileName, "coordinator ack pending latch", pending)
	return err
}

// ReadCoordinatorAckPending reads the external `coordinator_ack_pending.json`
// pause-and-verify latch. Returns (nil, false, nil) with zero disk I/O when
// mode == config.ModeExcluded, or when absent or expired beyond
// DefaultCoordinatorAckTTL (2 minutes).
func ReadCoordinatorAckPending(repoRoot, mode string, now time.Time, opts ...config.ResolveOptions) (*CoordinatorAckPending, bool, error) {
	if mode == config.ModeExcluded {
		return nil, false, nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return nil, false, err
	}
	rawText, fullPath, found, err := readFileFromStore(loc, coordinatorAckFileName, "coordinator ack pending latch")
	if err != nil || !found {
		return nil, false, err
	}
	var pending CoordinatorAckPending
	if jerr := json.Unmarshal([]byte(rawText), &pending); jerr != nil {
		return nil, false, wrapReceiptError(
			jerr,
			"corrupt coordinator ack pending latch JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if pending.SchemaVersion != CurrentSchemaVersion {
		return nil, false, newReceiptError(
			"unsupported coordinator ack pending latch schema_version %d at %s",
			pending.SchemaVersion,
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	createdAt, perr := time.Parse(time.RFC3339, strings.TrimSpace(pending.CreatedAt))
	if perr != nil {
		return nil, false, wrapReceiptError(
			perr,
			"invalid created_at timestamp in coordinator ack pending latch at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(perr.Error()),
		)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if now.Sub(createdAt) > DefaultCoordinatorAckTTL {
		return nil, false, nil
	}
	cp := pending.RedactedCopy()
	return &cp, true, nil
}

// ClearCoordinatorAckPending removes the external `coordinator_ack_pending.json`
// latch from the verified os.Root sweeps state directory (idempotent when absent).
// Fails closed on config.ModeExcluded.
func ClearCoordinatorAckPending(repoRoot, mode string, opts ...config.ResolveOptions) error {
	if mode == config.ModeExcluded {
		return newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, firstResolveOpts(opts))
	if err != nil {
		return err
	}
	_, _, err = removeRegularFileFromStore(loc, coordinatorAckFileName, "coordinator ack pending latch")
	return err
}
