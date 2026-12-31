// Package config implements loading, strict validation, provenance resolution,
// and canonical TOML serialization for Maldrek's configuration files
// (.maldrek.toml, .maldrek.local.toml, and user-level config.toml).
package config

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/timeutil"
)

const (
	// ConfigFilename is the shared per-repository configuration file.
	ConfigFilename = ".maldrek.toml"
	// LocalConfigFilename is the gitignored per-developer local override file.
	LocalConfigFilename = ".maldrek.local.toml"
	// UserConfigFilename is the user-level configuration filename.
	UserConfigFilename = "config.toml"
	// CurrentSchemaVersion is the current supported configuration schema version.
	CurrentSchemaVersion = 1
	// MaxConfigBytes caps configuration file reads to prevent unbounded memory use.
	MaxConfigBytes int64 = 1 << 20 // 1 MiB
	// HarnessesAll is the sentinel string enabling all supported harnesses.
	HarnessesAll = "all"
	// DefaultSpecialistCatalog is the default recommended specialist skills catalog URL.
	DefaultSpecialistCatalog = ""
	// LegacyDefaultSpecialistCatalog is the v1.0.x default specialist skills catalog URL,
	// migrated to "" by `stewardkit sync --backfill-config` and `stewardkit user-config backfill`.
	LegacyDefaultSpecialistCatalog = "https://github.com/msitarzewski/agency-agents"

	// Default [stewardkit.git] settings.
	DefaultGitPushPolicy = "on-delivery"

	// Default [maldrek.hygiene] settings.
	DefaultHygieneAutoCleanOnDelivery = true
	DefaultHygieneReceiptTTLDays      = 14
	DefaultHygieneUpdateCheck         = true
	DefaultHygieneUpdateCheckTTLHours = 24
	DefaultHygieneConfigAntiTamper    = "advisory"

	// Default [stewardkit.bar] audit mode settings.
	DefaultAuditMode             = "auto"
	DefaultBarProtectedFilesMode = "advisory"

	// Default [stewardkit.specialists] settings.
	DefaultSpecialistsTailorMissing      = "auto"
	DefaultSpecialistsStorage            = "cache"
	DefaultSpecialistsRepoDir            = ".maldrek/specialists"
	DefaultSpecialistsMinMatchScore      = 5.0
	DefaultSpecialistsTTLDays            = 30
	DefaultSpecialistsInstalledStaleDays = 90
	DefaultSpecialistsArchitectHandoff   = "auto"

	// Default [stewardkit.simplify] settings and validation bounds.
	DefaultSimplifyMinLines     = 8
	DefaultSimplifyTestMinLines = 15
	DefaultSimplifyMinTokens    = 50
	MinSimplifyLines            = 3
	MaxSimplifyLines            = 200
	MinSimplifyTokens           = 10
	MaxSimplifyTokens           = 2000
)

// Mode values for resolved configuration.
const (
	ModeProject  = "project"
	ModeGlobal   = "global"
	ModeExcluded = "excluded"
)

// Valid enum values matching StewardKit v0.9.0.
var (
	ValidProfiles                    = []string{"light", "standard", "strict"}
	ValidOrchestrationModes          = []string{"auto", "subagents", "single-agent"}
	ValidDeliveryModes               = []string{"pull-request", "direct-merge"}
	ValidMergeStrategies             = []string{"no-ff", "squash", "ff-only"}
	ValidPushPolicies                = []string{"on-delivery", "every-commit"}
	ValidClockFormats                = []string{"12h", "24h"}
	ValidSkillsModes                 = []string{"global"}
	ValidAntigravityFiles            = []string{"AGENTS.md", "GEMINI.md"}
	ValidStateModes                  = []string{"chat", "external"}
	ValidModes                       = []string{ModeProject, ModeGlobal, ModeExcluded}
	ValidSpecialistsTailorMissing    = []string{"auto", "prompt", "off"}
	ValidSpecialistsStorages         = []string{"cache", "repo"}
	ValidAuditModes                  = []string{"auto", "always", "off"}
	ValidArchitectHandoffModes       = []string{"auto", "always", "off"}
	ValidWorkflowEnforcementModes    = []string{"enforce", "advisory", "off"}
	ValidPlanConfirmationModes       = []string{"always", "auto", "off"}
	ValidTriageArchitectTriggerModes = []string{"auto", "off"}
	ValidRequireExplicitModelModes   = []string{"always", "with_tier_map", "off"}
	ValidCoordinatorAckPauseModes    = []string{"always", "escalated", "off"}

	ValidHarnesses = []string{
		"antigravity",
		"claude",
		"codex",
		"copilot",
		"junie",
		"opencode",
		"pi",
		"qwen",
		"deepseek",
		"goose",
		"hermes",
		"cursor",
		"windsurf",
		"gemini",
		"cline",
		"roo",
		"amp",
		"kiro",
		"factory",
	}

	HistoricalDefaultHarnessSets = [][]string{
		{"antigravity", "claude", "codex", "copilot", "junie"},
		{
			"antigravity", "claude", "codex", "copilot", "junie",
			"opencode", "pi", "qwen", "deepseek", "goose",
		},
		{
			"antigravity", "claude", "codex", "copilot", "junie",
			"opencode", "pi", "qwen", "deepseek", "goose", "hermes",
		},
	}

	DefaultBlockedStagedGlobs = []string{
		".env",
		".env.*",
		"!.env.example",
		LocalConfigFilename,
		"*.db",
		"*.sqlite",
		"*.sqlite3",
		"*.pem",
		"*.key",
	}
)

// Key schema and allowlist sets.
var (
	rootKeys = toSet("maldrek")

	stewardkitKeys = toSet(
		"schema_version",
		"profile",
		"orchestration_mode",
		"require_specialist_skills",
		"harnesses",
		"antigravity_file",
		"junie_legacy_guidelines",
		"copilot_apply_to",
		"skills_mode",
		"recommended_specialist_catalog",
		"git",
		"hygiene",
		"bar",
		"docs",
		"tests",
		"workflow",
		"specialists",
		"simplify",
	)
	gitKeys = toSet(
		"default_branch",
		"delivery_mode",
		"merge_strategy",
		"push_policy",
		"blocked_staged_globs",
	)
	hygieneKeys = toSet(
		"min_free_disk_gb",
		"disk_check_path",
		"max_followups_before_checkin",
		"allow_overnight_loops",
		"auto_clean_on_delivery",
		"receipt_ttl_days",
		"update_check",
		"update_check_ttl_hours",
		"config_anti_tamper",
	)
	workflowKeys = toSet(
		"state_machine",
		"plan_confirmation",
		"sweep_gate",
		"independent_triage",
		"fix_verify_mode",
		"siblings_checked_mode",
		"findings_hygiene_mode",
		"non_convergence_mode",
		"lead_delegation_mode",
		"triage_architect_trigger",
		"multi_lane_partition",
		"context_window_tokens",
	)
	barKeys = toSet(
		"real_cases_only",
		"no_test_figures_in_docs",
		"require_tests_doc_parity",
		"security_audit",
		"security_audit_mode",
		"security_audit_paths",
		"performance_audit",
		"performance_audit_mode",
		"performance_audit_paths",
		"verifier_audit_mode",
		"verifier_audit_paths",
		"release_audit_mode",
		"release_audit_paths",
		"protected_files",
		"protected_files_mode",
		"exempt_review_files",
		"blocked_new_globs",
	)
	docsKeys = toSet(
		"intent",
		"how_it_works",
		"tests",
		"findings",
		"nits_dir",
		"timezone",
		"clock_format",
	)
	testsKeys = toSet(
		"roots",
		"check_doc_readers",
		"ignore_globs",
		"command",
	)
	specialistsKeys = toSet(
		"tailor_missing",
		"storage",
		"repo_dir",
		"min_match_score",
		"ttl_days",
		"installed_stale_days",
		"model_routing",
		"coordinator_model_routing",
		"architect_handoff",
		"require_explicit_model",
		"model_floor_enforcement",
		"architect_provenance",
		"coordinator_ack_pause",
		"subagent_authority_enforcement",
	)
	simplifyKeys = toSet(
		"auto_sweep",
		"dedup_prescreen",
		"min_lines",
		"test_min_lines",
		"min_tokens",
		"ignore_globs",
	)

	// Exact 53-key allowlist for .maldrek.local.toml and Project Mode user fallbacks:
	//   - maldrek (3): orchestration_mode, require_specialist_skills, recommended_specialist_catalog
	//   - git (1): push_policy
	//   - docs (2): timezone, clock_format
	//   - hygiene (9): min_free_disk_gb, disk_check_path, max_followups_before_checkin, allow_overnight_loops, allow_agent_allow_once, auto_clean_on_delivery, receipt_ttl_days, update_check, update_check_ttl_hours
	//   - workflow (12): all workflow.* keys (including lead_delegation_mode)
	//   - specialists (13): all specialists.* keys except storage, repo_dir (tier_map stays personal/local-only)
	//   - simplify (6): all simplify.* keys
	//   - bar (7): security_audit, security_audit_mode, performance_audit, performance_audit_mode, verifier_audit_mode, release_audit_mode, protected_files_mode
	// All remaining 33 project keys (including hygiene.config_anti_tamper) are locked to shared .maldrek.toml.
	LocalAllowedMaldrekKeys = toSet(
		"orchestration_mode",
		"require_specialist_skills",
		"recommended_specialist_catalog",
	)
	LocalAllowedTables      = toSet("git", "docs", "hygiene", "workflow", "specialists", "simplify", "bar")
	LocalAllowedGitKeys     = toSet("push_policy")
	LocalAllowedDocsKeys    = toSet("timezone", "clock_format")
	LocalAllowedHygieneKeys = toSet(
		"min_free_disk_gb",
		"disk_check_path",
		"max_followups_before_checkin",
		"allow_overnight_loops",
		"allow_agent_allow_once",
		"auto_clean_on_delivery",
		"receipt_ttl_days",
		"update_check",
		"update_check_ttl_hours",
	)
	LocalAllowedWorkflowKeys = toSet(
		"state_machine",
		"plan_confirmation",
		"sweep_gate",
		"independent_triage",
		"fix_verify_mode",
		"siblings_checked_mode",
		"findings_hygiene_mode",
		"non_convergence_mode",
		"lead_delegation_mode",
		"triage_architect_trigger",
		"multi_lane_partition",
		"context_window_tokens",
	)
	LocalAllowedSpecialistsKeys = toSet(
		"tailor_missing",
		"min_match_score",
		"ttl_days",
		"installed_stale_days",
		"model_routing",
		"coordinator_model_routing",
		"tier_map",
		"architect_handoff",
		"require_explicit_model",
		"model_floor_enforcement",
		"architect_provenance",
		"coordinator_ack_pause",
		"subagent_authority_enforcement",
	)
	LocalAllowedSimplifyKeys = toSet(
		"auto_sweep",
		"dedup_prescreen",
		"min_lines",
		"test_min_lines",
		"min_tokens",
		"ignore_globs",
	)
	LocalAllowedBarKeys = toSet(
		"security_audit",
		"security_audit_mode",
		"performance_audit",
		"performance_audit_mode",
		"verifier_audit_mode",
		"release_audit_mode",
		"protected_files_mode",
	)
	localLockedTables          = toSet("tests")
	localLockedStewardkitKeys  = setDiff(stewardkitKeys, LocalAllowedMaldrekKeys, LocalAllowedTables, localLockedTables)
	localLockedGitKeys         = setDiff(gitKeys, LocalAllowedGitKeys)
	localLockedDocsKeys        = setDiff(docsKeys, LocalAllowedDocsKeys)
	localLockedHygieneKeys     = setDiff(hygieneKeys, LocalAllowedHygieneKeys)
	localHygieneAllKeys        = setUnion(hygieneKeys, LocalAllowedHygieneKeys)
	localLockedWorkflowKeys    = setDiff(workflowKeys, LocalAllowedWorkflowKeys)
	localLockedSpecialistsKeys = setDiff(specialistsKeys, LocalAllowedSpecialistsKeys)
	localSpecialistsAllKeys    = setUnion(specialistsKeys, LocalAllowedSpecialistsKeys)
	localLockedSimplifyKeys    = setDiff(simplifyKeys, LocalAllowedSimplifyKeys)
	localLockedBarKeys         = setDiff(barKeys, LocalAllowedBarKeys)

	// User config (~/.config/maldrek/config.toml) allowed keys (64 leaf keys).
	UserAllowedMaldrekKeys = toSet(
		"schema_version",
		"profile",
		"orchestration_mode",
		"require_specialist_skills",
		"recommended_specialist_catalog",
		"git",
		"hygiene",
		"bar",
		"docs",
		"workflow",
		"specialists",
		"simplify",
		"projectless",
	)
	UserAllowedGitKeys     = toSet("delivery_mode", "push_policy", "blocked_staged_globs")
	UserAllowedHygieneKeys = toSet("min_free_disk_gb", "disk_check_path", "max_followups_before_checkin", "allow_overnight_loops", "allow_agent_allow_once", "auto_clean_on_delivery", "receipt_ttl_days", "update_check", "update_check_ttl_hours", "config_anti_tamper")
	UserAllowedBarKeys     = toSet(
		"security_audit",
		"security_audit_mode",
		"security_audit_paths",
		"performance_audit",
		"performance_audit_mode",
		"performance_audit_paths",
		"verifier_audit_mode",
		"verifier_audit_paths",
		"release_audit_mode",
		"release_audit_paths",
		"protected_files_mode",
	)
	UserAllowedDocsKeys     = toSet("timezone", "clock_format")
	UserAllowedWorkflowKeys = toSet(
		"state_machine",
		"plan_confirmation",
		"sweep_gate",
		"independent_triage",
		"fix_verify_mode",
		"siblings_checked_mode",
		"findings_hygiene_mode",
		"non_convergence_mode",
		"lead_delegation_mode",
		"triage_architect_trigger",
		"multi_lane_partition",
		"context_window_tokens",
	)
	UserAllowedSpecialistsKeys = toSet(
		"tailor_missing",
		"min_match_score",
		"ttl_days",
		"installed_stale_days",
		"model_routing",
		"coordinator_model_routing",
		"tier_map",
		"architect_handoff",
		"require_explicit_model",
		"model_floor_enforcement",
		"architect_provenance",
		"coordinator_ack_pause",
		"subagent_authority_enforcement",
	)
	UserAllowedSimplifyKeys    = toSet("auto_sweep", "dedup_prescreen", "min_lines", "test_min_lines", "min_tokens", "ignore_globs")
	UserAllowedProjectlessKeys = toSet("state_mode", "exclude_paths")

	userRepoOnlyStewardkitKeys  = setDiff(stewardkitKeys, UserAllowedMaldrekKeys)
	userRepoOnlyGitKeys         = setDiff(gitKeys, UserAllowedGitKeys)
	userRepoOnlyBarKeys         = setDiff(barKeys, UserAllowedBarKeys)
	userRepoOnlyDocsKeys        = setDiff(docsKeys, UserAllowedDocsKeys)
	userRepoOnlyWorkflowKeys    = setDiff(workflowKeys, UserAllowedWorkflowKeys)
	userRepoOnlySpecialistsKeys = setDiff(specialistsKeys, UserAllowedSpecialistsKeys)
	userRepoOnlySimplifyKeys    = setDiff(simplifyKeys, UserAllowedSimplifyKeys)

	nonExemptConfigNames = toSet(
		strings.ToLower(ConfigFilename),
		strings.ToLower(LocalConfigFilename),
		strings.ToLower(LegacyConfigFilename),
		strings.ToLower(LegacyLocalConfigFilename),
	)
)

// ProfilePreset holds the profile-governed default values for light, standard, or strict.
type ProfilePreset struct {
	OrchestrationMode                       string
	RequireSpecialistSkills                 bool
	GitDeliveryMode                         string
	BarRequireTestsDocParity                bool
	BarNoTestFiguresInDocs                  bool
	BarRealCasesOnly                        bool
	BarVerifierAuditMode                    string
	BarReleaseAuditMode                     string
	BarProtectedFilesMode                   string
	HygieneMaxFollowupsCheckin              int
	HygieneAllowOvernightLoops              bool
	HygieneAllowAgentAllowOnce              bool
	HygieneConfigAntiTamper                 string
	WorkflowStateMachine                    string
	WorkflowPlanConfirmation                string
	WorkflowSweepGate                       string
	WorkflowIndependentTriage               bool
	WorkflowFixVerifyMode                   string
	WorkflowSiblingsCheckedMode             string
	WorkflowFindingsHygieneMode             string
	WorkflowNonConvergenceMode              string
	WorkflowLeadDelegationMode              string
	WorkflowTriageArchitectTrigger          string
	WorkflowMultiLanePartition              bool
	SpecialistsArchitectHandoff             string
	SpecialistsRequireExplicitModel         string
	SpecialistsModelFloorEnforcement        string
	SpecialistsArchitectProvenance          string
	SpecialistsCoordinatorAckPause          string
	SpecialistsSubagentAuthorityEnforcement string
	SimplifyAutoSweep                       bool
	SimplifyDedupPrescreen                  bool
}

// ProfileDefaults maps each profile name to its canonical defaults.
var ProfileDefaults = map[string]ProfilePreset{
	"light": {
		OrchestrationMode:                       "auto",
		RequireSpecialistSkills:                 false,
		GitDeliveryMode:                         "direct-merge",
		BarRequireTestsDocParity:                false,
		BarNoTestFiguresInDocs:                  false,
		BarRealCasesOnly:                        false,
		BarVerifierAuditMode:                    "off",
		BarReleaseAuditMode:                     "off",
		BarProtectedFilesMode:                   "off",
		HygieneMaxFollowupsCheckin:              0,
		HygieneAllowOvernightLoops:              false,
		HygieneAllowAgentAllowOnce:              true,
		HygieneConfigAntiTamper:                 "off",
		WorkflowStateMachine:                    "off",
		WorkflowPlanConfirmation:                "off",
		WorkflowSweepGate:                       "off",
		WorkflowIndependentTriage:               false,
		WorkflowFixVerifyMode:                   "off",
		WorkflowSiblingsCheckedMode:             "off",
		WorkflowFindingsHygieneMode:             "off",
		WorkflowNonConvergenceMode:              "off",
		WorkflowLeadDelegationMode:              "off",
		WorkflowTriageArchitectTrigger:          "off",
		WorkflowMultiLanePartition:              false,
		SpecialistsArchitectHandoff:             "off",
		SpecialistsRequireExplicitModel:         "off",
		SpecialistsModelFloorEnforcement:        "off",
		SpecialistsArchitectProvenance:          "off",
		SpecialistsCoordinatorAckPause:          "off",
		SpecialistsSubagentAuthorityEnforcement: "off",
		SimplifyAutoSweep:                       false,
		SimplifyDedupPrescreen:                  false,
	},
	"standard": {
		OrchestrationMode:                       "auto",
		RequireSpecialistSkills:                 false,
		GitDeliveryMode:                         "pull-request",
		BarRequireTestsDocParity:                false,
		BarNoTestFiguresInDocs:                  true,
		BarRealCasesOnly:                        false,
		BarVerifierAuditMode:                    DefaultAuditMode,
		BarReleaseAuditMode:                     DefaultAuditMode,
		BarProtectedFilesMode:                   "advisory",
		HygieneMaxFollowupsCheckin:              0,
		HygieneAllowOvernightLoops:              false,
		HygieneAllowAgentAllowOnce:              true,
		HygieneConfigAntiTamper:                 "advisory",
		WorkflowStateMachine:                    "advisory",
		WorkflowPlanConfirmation:                "off",
		WorkflowSweepGate:                       "advisory",
		WorkflowIndependentTriage:               true,
		WorkflowFixVerifyMode:                   "advisory",
		WorkflowSiblingsCheckedMode:             "advisory",
		WorkflowFindingsHygieneMode:             "advisory",
		WorkflowNonConvergenceMode:              "advisory",
		WorkflowLeadDelegationMode:              "advisory",
		WorkflowTriageArchitectTrigger:          "auto",
		WorkflowMultiLanePartition:              true,
		SpecialistsArchitectHandoff:             DefaultSpecialistsArchitectHandoff,
		SpecialistsRequireExplicitModel:         "off",
		SpecialistsModelFloorEnforcement:        "advisory",
		SpecialistsArchitectProvenance:          "advisory",
		SpecialistsCoordinatorAckPause:          "off",
		SpecialistsSubagentAuthorityEnforcement: "advisory",
		SimplifyAutoSweep:                       true,
		SimplifyDedupPrescreen:                  true,
	},
	"strict": {
		OrchestrationMode:                       "subagents",
		RequireSpecialistSkills:                 true,
		GitDeliveryMode:                         "pull-request",
		BarRequireTestsDocParity:                true,
		BarNoTestFiguresInDocs:                  true,
		BarRealCasesOnly:                        false,
		BarVerifierAuditMode:                    DefaultAuditMode,
		BarReleaseAuditMode:                     DefaultAuditMode,
		BarProtectedFilesMode:                   "enforce",
		HygieneMaxFollowupsCheckin:              2,
		HygieneAllowOvernightLoops:              false,
		HygieneAllowAgentAllowOnce:              false,
		HygieneConfigAntiTamper:                 "enforce",
		WorkflowStateMachine:                    "enforce",
		WorkflowPlanConfirmation:                "always",
		WorkflowSweepGate:                       "enforce",
		WorkflowIndependentTriage:               true,
		WorkflowFixVerifyMode:                   "enforce",
		WorkflowSiblingsCheckedMode:             "enforce",
		WorkflowFindingsHygieneMode:             "enforce",
		WorkflowNonConvergenceMode:              "enforce",
		WorkflowLeadDelegationMode:              "enforce",
		WorkflowTriageArchitectTrigger:          "auto",
		WorkflowMultiLanePartition:              true,
		SpecialistsArchitectHandoff:             DefaultSpecialistsArchitectHandoff,
		SpecialistsRequireExplicitModel:         "always",
		SpecialistsModelFloorEnforcement:        "enforce",
		SpecialistsArchitectProvenance:          "enforce",
		SpecialistsCoordinatorAckPause:          "escalated",
		SpecialistsSubagentAuthorityEnforcement: "enforce",
		SimplifyAutoSweep:                       true,
		SimplifyDedupPrescreen:                  true,
	},
}

// ProfileDefaultsFor returns the canonical ProfilePreset for profile,
// falling back to "standard" when profile is unknown.
func ProfileDefaultsFor(profile string) ProfilePreset {
	if pdef, ok := ProfileDefaults[profile]; ok {
		return pdef
	}
	return ProfileDefaults["standard"]
}

func effectiveNormalizedProfile(c *Config) string {
	if c == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(c.Profile))
}

func effectiveNormalizedField(explicit, profileFallback, nilFallback string, c *Config) string {
	if c == nil {
		return nilFallback
	}
	if v := strings.ToLower(strings.TrimSpace(explicit)); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(profileFallback))
}

// EffectiveWorkflow returns a normalized WorkflowConfig falling back to
// ProfileDefaultsFor(profile) for blank fields (and "standard" when c is nil).
func (c *Config) EffectiveWorkflow() WorkflowConfig {
	if c == nil {
		return DefaultWorkflowConfig()
	}
	def := DefaultWorkflowConfigForProfile(effectiveNormalizedProfile(c))
	w := c.Workflow
	pick := func(raw, fallback string) string {
		if v := strings.ToLower(strings.TrimSpace(raw)); v != "" {
			return v
		}
		return fallback
	}
	w.StateMachine = pick(w.StateMachine, def.StateMachine)
	w.PlanConfirmation = pick(w.PlanConfirmation, def.PlanConfirmation)
	w.SweepGate = pick(w.SweepGate, def.SweepGate)
	w.FixVerifyMode = pick(w.FixVerifyMode, def.FixVerifyMode)
	w.SiblingsCheckedMode = pick(w.SiblingsCheckedMode, def.SiblingsCheckedMode)
	w.FindingsHygieneMode = pick(w.FindingsHygieneMode, def.FindingsHygieneMode)
	w.NonConvergenceMode = pick(w.NonConvergenceMode, def.NonConvergenceMode)
	w.LeadDelegationMode = pick(w.LeadDelegationMode, def.LeadDelegationMode)
	w.TriageArchitectTrigger = pick(w.TriageArchitectTrigger, def.TriageArchitectTrigger)
	return w
}

// EffectiveConfigAntiTamper returns the normalized hygiene.config_anti_tamper,
// falling back to "enforce" when c or c.Profile is blank.
func (c *Config) EffectiveConfigAntiTamper() string {
	if c == nil {
		return "enforce"
	}
	if v := strings.ToLower(strings.TrimSpace(c.Hygiene.ConfigAntiTamper)); v != "" {
		return v
	}
	p := effectiveNormalizedProfile(c)
	if p == "" {
		return "enforce"
	}
	return ProfileDefaultsFor(p).HygieneConfigAntiTamper
}

// EffectiveProtectedFilesMode returns the normalized bar.protected_files_mode,
// falling back to "enforce" when c or c.Profile is blank.
func (c *Config) EffectiveProtectedFilesMode() string {
	if c == nil {
		return "enforce"
	}
	if v := strings.ToLower(strings.TrimSpace(c.Bar.ProtectedFilesMode)); v != "" {
		return v
	}
	p := effectiveNormalizedProfile(c)
	if p == "" {
		return "enforce"
	}
	return ProfileDefaultsFor(p).BarProtectedFilesMode
}

// EffectiveFindingsHygieneMode returns the normalized workflow.findings_hygiene_mode,
// falling back to "enforce" when c or c.Profile is blank.
func (c *Config) EffectiveFindingsHygieneMode() string {
	if c == nil {
		return "enforce"
	}
	if v := strings.ToLower(strings.TrimSpace(c.Workflow.FindingsHygieneMode)); v != "" {
		return v
	}
	p := effectiveNormalizedProfile(c)
	if p == "" {
		return "enforce"
	}
	return ProfileDefaultsFor(p).WorkflowFindingsHygieneMode
}

// EffectiveNonConvergenceMode returns the normalized workflow.non_convergence_mode,
// falling back to "enforce" when c or c.Profile is blank.
func (c *Config) EffectiveNonConvergenceMode() string {
	if c == nil {
		return "enforce"
	}
	if v := strings.ToLower(strings.TrimSpace(c.Workflow.NonConvergenceMode)); v != "" {
		return v
	}
	p := effectiveNormalizedProfile(c)
	if p == "" {
		return "enforce"
	}
	return ProfileDefaultsFor(p).WorkflowNonConvergenceMode
}

// EffectiveArchitectHandoff returns the normalized specialists.architect_handoff,
// falling back to DefaultSpecialistsArchitectHandoff when c is nil.
func (c *Config) EffectiveArchitectHandoff() string {
	if c == nil {
		return DefaultSpecialistsArchitectHandoff
	}
	return effectiveNormalizedField(
		c.Specialists.ArchitectHandoff,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).SpecialistsArchitectHandoff,
		DefaultSpecialistsArchitectHandoff,
		c,
	)
}

// EffectiveRequireExplicitModel returns the normalized specialists.require_explicit_model,
// falling back to "always" when c is nil.
func (c *Config) EffectiveRequireExplicitModel() string {
	if c == nil {
		return "always"
	}
	return effectiveNormalizedField(
		c.Specialists.RequireExplicitModel,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).SpecialistsRequireExplicitModel,
		"always",
		c,
	)
}

// EffectiveModelFloorEnforcement returns the normalized specialists.model_floor_enforcement,
// returning "off" when specialists.model_routing is "inherit" and "enforce" when c or c.Profile is blank.
func (c *Config) EffectiveModelFloorEnforcement() string {
	if c == nil {
		return "enforce"
	}
	if strings.EqualFold(strings.TrimSpace(c.Specialists.ModelRouting), "inherit") {
		return "off"
	}
	if v := strings.ToLower(strings.TrimSpace(c.Specialists.ModelFloorEnforcement)); v != "" {
		return v
	}
	p := effectiveNormalizedProfile(c)
	if p == "" {
		return "enforce"
	}
	return ProfileDefaultsFor(p).SpecialistsModelFloorEnforcement
}

// EffectiveCoordinatorAckPause returns the normalized specialists.coordinator_ack_pause,
// falling back to the "standard" profile default when c is nil.
func (c *Config) EffectiveCoordinatorAckPause() string {
	if c == nil {
		return ProfileDefaultsFor("standard").SpecialistsCoordinatorAckPause
	}
	return effectiveNormalizedField(
		c.Specialists.CoordinatorAckPause,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).SpecialistsCoordinatorAckPause,
		ProfileDefaultsFor("standard").SpecialistsCoordinatorAckPause,
		c,
	)
}

// EffectiveSubagentAuthorityEnforcement returns the normalized specialists.subagent_authority_enforcement,
// falling back to the "standard" profile default when c is nil.
func (c *Config) EffectiveSubagentAuthorityEnforcement() string {
	if c == nil {
		return ProfileDefaultsFor("standard").SpecialistsSubagentAuthorityEnforcement
	}
	return effectiveNormalizedField(
		c.Specialists.SubagentAuthorityEnforcement,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).SpecialistsSubagentAuthorityEnforcement,
		ProfileDefaultsFor("standard").SpecialistsSubagentAuthorityEnforcement,
		c,
	)
}

// EffectiveSiblingsCheckedMode returns the normalized workflow.siblings_checked_mode,
// falling back to "enforce" when c is nil.
func (c *Config) EffectiveSiblingsCheckedMode() string {
	if c == nil {
		return "enforce"
	}
	return effectiveNormalizedField(
		c.Workflow.SiblingsCheckedMode,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).WorkflowSiblingsCheckedMode,
		"enforce",
		c,
	)
}

// EffectiveArchitectProvenance returns the normalized specialists.architect_provenance,
// falling back to "enforce" when c is nil.
func (c *Config) EffectiveArchitectProvenance() string {
	if c == nil {
		return "enforce"
	}
	return effectiveNormalizedField(
		c.Specialists.ArchitectProvenance,
		ProfileDefaultsFor(effectiveNormalizedProfile(c)).SpecialistsArchitectProvenance,
		"enforce",
		c,
	)
}

// EffectiveMultiLanePartition reports whether context-window-scaled multi-lane
// review partitioning is enabled (defaults to true when c is nil).
func (c *Config) EffectiveMultiLanePartition() bool {
	if c == nil {
		return true
	}
	return c.Workflow.MultiLanePartition
}

// EffectiveContextWindowTokens returns the configured context window token
// budget for multi-lane partitioning (0 = auto 200000; returns 0 when c is nil or negative).
func (c *Config) EffectiveContextWindowTokens() int {
	if c == nil || c.Workflow.ContextWindowTokens < 0 {
		return 0
	}
	return c.Workflow.ContextWindowTokens
}

// IsStrictEnforcementActive reports whether strict workflow or model-floor
// enforcement is active for cfg (config-driven replacement for profile == "strict").
func IsStrictEnforcementActive(cfg *Config) bool {
	return cfg != nil && (cfg.EffectiveWorkflow().StateMachine == "enforce" || cfg.EffectiveModelFloorEnforcement() == "enforce")
}

func validateEnumField(val *string, field, defaultVal string, valid []string) error {
	if *val == "" && defaultVal != "" {
		*val = defaultVal
	}
	if !slices.Contains(valid, *val) {
		return newConfigError(
			"%s must be one of %s (got %q)",
			field,
			strings.Join(valid, ", "),
			prescreens.RedactSecretsInText(*val),
		)
	}
	return nil
}

// ConfigError represents a configuration loading, validation, or serialization failure.
type ConfigError struct {
	Msg string
	Err error
}

func (e *ConfigError) Error() string {
	return e.Msg
}

func (e *ConfigError) Unwrap() error {
	return e.Err
}

func newConfigError(format string, args ...any) error {
	return &ConfigError{Msg: prescreens.RedactSecretsInText(fmt.Sprintf(format, args...))}
}

func wrapConfigError(err error, format string, args ...any) error {
	return &ConfigError{Msg: prescreens.RedactSecretsInText(fmt.Sprintf(format, args...)), Err: err}
}

// GitConfig represents [stewardkit.git].
type GitConfig struct {
	DefaultBranch      string   `json:"default_branch"`
	DeliveryMode       string   `json:"delivery_mode"`
	MergeStrategy      string   `json:"merge_strategy"`
	PushPolicy         string   `json:"push_policy"`
	BlockedStagedGlobs []string `json:"blocked_staged_globs"`
}

// DefaultGitConfig returns a fresh GitConfig with standard defaults.
func DefaultGitConfig() GitConfig {
	return GitConfig{
		DefaultBranch:      "main",
		DeliveryMode:       "pull-request",
		MergeStrategy:      "no-ff",
		PushPolicy:         DefaultGitPushPolicy,
		BlockedStagedGlobs: slices.Clone(DefaultBlockedStagedGlobs),
	}
}

// Validate normalizes and validates GitConfig in place.
func (g *GitConfig) Validate() error {
	for _, r := range g.DefaultBranch {
		if unicode.IsControl(r) {
			return newConfigError("git.default_branch must not contain control characters (got %q)", prescreens.RedactSecretsInText(g.DefaultBranch))
		}
	}
	branch, err := validateNonEmptyStr(g.DefaultBranch, "git.default_branch")
	if err != nil {
		return err
	}
	if err := gitutil.ValidateGitRef(branch); err != nil {
		return wrapConfigError(err, "git.default_branch: %v", err)
	}
	g.DefaultBranch = branch

	if err := firstError(
		validateEnumField(&g.DeliveryMode, "git.delivery_mode", "", ValidDeliveryModes),
		validateEnumField(&g.MergeStrategy, "git.merge_strategy", "", ValidMergeStrategies),
		validateEnumField(&g.PushPolicy, "git.push_policy", "", ValidPushPolicies),
	); err != nil {
		return err
	}

	cleaned, err := validateStringSlice(g.BlockedStagedGlobs, "git.blocked_staged_globs", true, false, false, false)
	if err != nil {
		return err
	}
	for i, entry := range cleaned {
		negated, _, _, segs := gitutil.NormalizeBlockedStagedGlobPattern(entry)
		if len(segs) == 0 {
			if negated {
				return newConfigError("git.blocked_staged_globs[%d] negation pattern must not be empty", i)
			}
			return newConfigError("git.blocked_staged_globs[%d] pattern must not be empty", i)
		}
	}
	g.BlockedStagedGlobs = cleaned
	return nil
}

// HygieneConfig represents [stewardkit.hygiene].
type HygieneConfig struct {
	MinFreeDiskGB             float64 `json:"min_free_disk_gb"`
	DiskCheckPath             string  `json:"disk_check_path"`
	MaxFollowupsBeforeCheckin int     `json:"max_followups_before_checkin"`
	AllowOvernightLoops       bool    `json:"allow_overnight_loops"`
	AllowAgentAllowOnce       bool    `toml:"allow_agent_allow_once" json:"allow_agent_allow_once"`
	AutoCleanOnDelivery       bool    `toml:"auto_clean_on_delivery" json:"auto_clean_on_delivery"`
	ReceiptTTLDays            int     `toml:"receipt_ttl_days" json:"receipt_ttl_days"`
	UpdateCheck               bool    `toml:"update_check" json:"update_check"`
	UpdateCheckTTLHours       int     `toml:"update_check_ttl_hours" json:"update_check_ttl_hours"`
	ConfigAntiTamper          string  `toml:"config_anti_tamper" json:"config_anti_tamper"`
}

// DefaultHygieneConfig returns a HygieneConfig with standard defaults.
func DefaultHygieneConfig() HygieneConfig {
	return HygieneConfig{
		MinFreeDiskGB:             5.0,
		DiskCheckPath:             "",
		MaxFollowupsBeforeCheckin: 0,
		AllowOvernightLoops:       false,
		AllowAgentAllowOnce:       true,
		AutoCleanOnDelivery:       DefaultHygieneAutoCleanOnDelivery,
		ReceiptTTLDays:            DefaultHygieneReceiptTTLDays,
		UpdateCheck:               DefaultHygieneUpdateCheck,
		UpdateCheckTTLHours:       DefaultHygieneUpdateCheckTTLHours,
		ConfigAntiTamper:          DefaultHygieneConfigAntiTamper,
	}
}

// Validate normalizes and validates HygieneConfig in place.
func (h *HygieneConfig) Validate() error {
	if math.IsNaN(h.MinFreeDiskGB) || math.IsInf(h.MinFreeDiskGB, 0) || h.MinFreeDiskGB < 0 {
		return newConfigError("hygiene.min_free_disk_gb must be a finite number >= 0 (got %v)", h.MinFreeDiskGB)
	}
	h.DiskCheckPath = strings.TrimSpace(h.DiskCheckPath)
	if h.MaxFollowupsBeforeCheckin < 0 {
		return newConfigError("hygiene.max_followups_before_checkin must be >= 0 (got %d)", h.MaxFollowupsBeforeCheckin)
	}
	if h.ReceiptTTLDays < 0 {
		return newConfigError("hygiene.receipt_ttl_days must be >= 0 (got %d)", h.ReceiptTTLDays)
	}
	if h.UpdateCheckTTLHours < 0 {
		return newConfigError("hygiene.update_check_ttl_hours must be >= 0 (got %d)", h.UpdateCheckTTLHours)
	}
	if err := validateEnumField(&h.ConfigAntiTamper, "hygiene.config_anti_tamper", DefaultHygieneConfigAntiTamper, ValidWorkflowEnforcementModes); err != nil {
		return err
	}
	return nil
}

// BarConfig represents [stewardkit.bar].
type BarConfig struct {
	RealCasesOnly         bool     `json:"real_cases_only"`
	NoTestFiguresInDocs   bool     `json:"no_test_figures_in_docs"`
	RequireTestsDocParity bool     `json:"require_tests_doc_parity"`
	SecurityAudit         bool     `json:"security_audit"`
	SecurityAuditMode     string   `json:"security_audit_mode"`
	SecurityAuditPaths    []string `json:"security_audit_paths"`
	PerformanceAudit      bool     `json:"performance_audit"`
	PerformanceAuditMode  string   `json:"performance_audit_mode"`
	PerformanceAuditPaths []string `json:"performance_audit_paths"`
	VerifierAuditMode     string   `json:"verifier_audit_mode"`
	VerifierAuditPaths    []string `json:"verifier_audit_paths"`
	ReleaseAuditMode      string   `json:"release_audit_mode"`
	ReleaseAuditPaths     []string `json:"release_audit_paths"`
	ProtectedFiles        []string `json:"protected_files"`
	ProtectedFilesMode    string   `toml:"protected_files_mode" json:"protected_files_mode"`
	ExemptReviewFiles     []string `json:"exempt_review_files"`
	BlockedNewGlobs       []string `json:"blocked_new_globs"`
}

// DefaultBarConfig returns a BarConfig with standard Project Mode defaults.
func DefaultBarConfig() BarConfig {
	return BarConfig{
		RealCasesOnly:         false,
		NoTestFiguresInDocs:   true,
		RequireTestsDocParity: false,
		SecurityAudit:         true,
		SecurityAuditMode:     DefaultAuditMode,
		SecurityAuditPaths:    []string{},
		PerformanceAudit:      true,
		PerformanceAuditMode:  DefaultAuditMode,
		PerformanceAuditPaths: []string{},
		VerifierAuditMode:     DefaultAuditMode,
		VerifierAuditPaths:    []string{},
		ReleaseAuditMode:      DefaultAuditMode,
		ReleaseAuditPaths:     []string{},
		ProtectedFiles:        []string{"docs/intent.md"},
		ProtectedFilesMode:    DefaultBarProtectedFilesMode,
		ExemptReviewFiles:     []string{"docs/findings.md", "docs/nits"},
		BlockedNewGlobs:       []string{},
	}
}

// DefaultGlobalBarConfig returns a BarConfig with Global Mode defaults (CFG-4:
// empty protected_files and exempt_review_files).
func DefaultGlobalBarConfig() BarConfig {
	return BarConfig{
		RealCasesOnly:         false,
		NoTestFiguresInDocs:   true,
		RequireTestsDocParity: false,
		SecurityAudit:         true,
		SecurityAuditMode:     DefaultAuditMode,
		SecurityAuditPaths:    []string{},
		PerformanceAudit:      true,
		PerformanceAuditMode:  DefaultAuditMode,
		PerformanceAuditPaths: []string{},
		VerifierAuditMode:     DefaultAuditMode,
		VerifierAuditPaths:    []string{},
		ReleaseAuditMode:      DefaultAuditMode,
		ReleaseAuditPaths:     []string{},
		ProtectedFiles:        []string{},
		ProtectedFilesMode:    DefaultBarProtectedFilesMode,
		ExemptReviewFiles:     []string{},
		BlockedNewGlobs:       []string{},
	}
}

// EffectiveVerifierAuditMode returns the normalized tri-state verifier audit
// mode ("auto", "always", or "off").
func (b BarConfig) EffectiveVerifierAuditMode() string {
	mode := strings.ToLower(strings.TrimSpace(b.VerifierAuditMode))
	if mode == "" {
		return DefaultAuditMode
	}
	return mode
}

// EffectiveVerifierAuditEnabled reports whether verifier audit evaluation is enabled.
func (b BarConfig) EffectiveVerifierAuditEnabled() bool {
	return b.EffectiveVerifierAuditMode() != "off"
}

// EffectiveReleaseAuditMode returns the normalized tri-state release-manager
// audit mode ("auto", "always", or "off").
func (b BarConfig) EffectiveReleaseAuditMode() string {
	mode := strings.ToLower(strings.TrimSpace(b.ReleaseAuditMode))
	if mode == "" {
		return DefaultAuditMode
	}
	return mode
}

// EffectiveReleaseAuditEnabled reports whether release-manager audit evaluation is enabled.
func (b BarConfig) EffectiveReleaseAuditEnabled() bool {
	return b.EffectiveReleaseAuditMode() != "off"
}

// EffectiveSecurityAuditMode returns the harmonized tri-state security audit
// mode ("auto", "always", or "off"), honoring legacy bar.security_audit = false
// when bar.security_audit_mode is omitted or "auto".
func (b BarConfig) EffectiveSecurityAuditMode() string {
	mode := strings.ToLower(strings.TrimSpace(b.SecurityAuditMode))
	if mode == "" {
		mode = DefaultAuditMode
	}
	if mode == "off" || (mode == "auto" && !b.SecurityAudit) {
		return "off"
	}
	return mode
}

// EffectiveSecurityAuditEnabled reports whether security audit evaluation is enabled.
func (b BarConfig) EffectiveSecurityAuditEnabled() bool {
	return b.EffectiveSecurityAuditMode() != "off"
}

// EffectivePerformanceAuditMode returns the harmonized tri-state performance
// audit mode ("auto", "always", or "off"), honoring legacy
// bar.performance_audit = false when bar.performance_audit_mode is omitted or "auto".
func (b BarConfig) EffectivePerformanceAuditMode() string {
	mode := strings.ToLower(strings.TrimSpace(b.PerformanceAuditMode))
	if mode == "" {
		mode = DefaultAuditMode
	}
	if mode == "off" || (mode == "auto" && !b.PerformanceAudit) {
		return "off"
	}
	return mode
}

// EffectivePerformanceAuditEnabled reports whether performance audit evaluation is enabled.
func (b BarConfig) EffectivePerformanceAuditEnabled() bool {
	return b.EffectivePerformanceAuditMode() != "off"
}

func validateAuditModeField(raw, fieldName string) (string, error) {
	val := raw
	if err := validateEnumField(&val, fieldName, DefaultAuditMode, ValidAuditModes); err != nil {
		return "", err
	}
	return val, nil
}

func validateAuditPathGlobs(values []string, fieldName string) ([]string, error) {
	cleaned, err := validateStringSlice(values, fieldName, true, true, false, true)
	if err != nil {
		return nil, err
	}
	for i, entry := range cleaned {
		for _, r := range entry {
			if unicode.IsControl(r) {
				return nil, newConfigError(
					"%s[%d] must not contain control characters (got %q)",
					fieldName,
					i,
					prescreens.RedactSecretsInText(entry),
				)
			}
		}
		for _, seg := range strings.Split(entry, "/") {
			if seg == "**" {
				continue
			}
			if _, perr := path.Match(seg, ""); perr != nil {
				return nil, newConfigError(
					"%s[%d] contains invalid glob pattern (got %q): %v",
					fieldName,
					i,
					prescreens.RedactSecretsInText(entry),
					perr,
				)
			}
		}
	}
	return cleaned, nil
}

func validateBarGlobList(key string, globs []string) ([]string, error) {
	cleaned := make([]string, 0, len(globs))
	for i, item := range globs {
		safeItem := prescreens.RedactSecretsInText(item)
		for _, r := range item {
			if unicode.IsControl(r) {
				return nil, newConfigError(
					"%s[%d] must not contain control characters (got %q)",
					key,
					i,
					safeItem,
				)
			}
		}
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, newConfigError("%s[%d] must be a non-empty string", key, i)
		}
		negated := strings.HasPrefix(trimmed, "!")
		rawPat := trimmed
		if negated {
			rawPat = trimmed[1:]
		}
		trimmedRawPat := strings.TrimSpace(rawPat)
		if trimmedRawPat == "" {
			return nil, newConfigError("%s[%d] negation pattern must not be empty", key, i)
		}
		if fsutil.IsAnchoredPath(rawPat) || fsutil.IsAnchoredPath(trimmedRawPat) {
			return nil, newConfigError(
				"%s[%d] must be a relative glob pattern inside the repo (got %q)",
				key,
				i,
				safeItem,
			)
		}
		norm := strings.ReplaceAll(rawPat, `\`, "/")
		if strings.HasPrefix(norm, "/") {
			return nil, newConfigError(
				"%s[%d] must be a relative glob pattern inside the repo (got %q)",
				key,
				i,
				safeItem,
			)
		}
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return nil, newConfigError(
					"%s[%d] must not contain '..' traversal segments (got %q)",
					key,
					i,
					safeItem,
				)
			}
		}
		_, _, _, segs := gitutil.NormalizeBlockedStagedGlobPattern(trimmed)
		if len(segs) == 0 {
			if negated {
				return nil, newConfigError("%s[%d] negation pattern must not be empty", key, i)
			}
			return nil, newConfigError("%s[%d] pattern must not be empty", key, i)
		}
		if !doublestar.ValidatePattern(norm) {
			return nil, newConfigError(
				"%s[%d] contains invalid glob pattern (got %q)",
				key,
				i,
				safeItem,
			)
		}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned, nil
}

// Validate normalizes and validates BarConfig in place.
func (b *BarConfig) Validate() error {
	secMode, err := validateAuditModeField(b.SecurityAuditMode, "bar.security_audit_mode")
	if err != nil {
		return err
	}
	perfMode, err := validateAuditModeField(b.PerformanceAuditMode, "bar.performance_audit_mode")
	if err != nil {
		return err
	}
	if !b.SecurityAudit && secMode == "always" {
		return newConfigError(
			`bar.security_audit = false conflicts with bar.security_audit_mode = "always" (set bar.security_audit = true or omit it when using "always")`,
		)
	}
	if !b.PerformanceAudit && perfMode == "always" {
		return newConfigError(
			`bar.performance_audit = false conflicts with bar.performance_audit_mode = "always" (set bar.performance_audit = true or omit it when using "always")`,
		)
	}
	if !b.SecurityAudit && secMode == "auto" {
		secMode = "off"
	}
	if !b.PerformanceAudit && perfMode == "auto" {
		perfMode = "off"
	}
	secPaths, err := validateAuditPathGlobs(b.SecurityAuditPaths, "bar.security_audit_paths")
	if err != nil {
		return err
	}
	perfPaths, err := validateAuditPathGlobs(b.PerformanceAuditPaths, "bar.performance_audit_paths")
	if err != nil {
		return err
	}
	verMode, err := validateAuditModeField(b.VerifierAuditMode, "bar.verifier_audit_mode")
	if err != nil {
		return err
	}
	verPaths, err := validateAuditPathGlobs(b.VerifierAuditPaths, "bar.verifier_audit_paths")
	if err != nil {
		return err
	}
	relMode, err := validateAuditModeField(b.ReleaseAuditMode, "bar.release_audit_mode")
	if err != nil {
		return err
	}
	relPaths, err := validateAuditPathGlobs(b.ReleaseAuditPaths, "bar.release_audit_paths")
	if err != nil {
		return err
	}
	protected, err := validateStringSlice(b.ProtectedFiles, "bar.protected_files", true, true, false, true)
	if err != nil {
		return err
	}
	if err := validateEnumField(&b.ProtectedFilesMode, "bar.protected_files_mode", DefaultBarProtectedFilesMode, ValidWorkflowEnforcementModes); err != nil {
		return err
	}
	exempt, err := validateStringSlice(b.ExemptReviewFiles, "bar.exempt_review_files", true, true, false, true)
	if err != nil {
		return err
	}
	for _, entry := range exempt {
		norm := strings.TrimRight(entry, "/")
		base := strings.ToLower(path.Base(norm))
		if nonExemptConfigNames[base] {
			return newConfigError(
				"bar.exempt_review_files cannot exempt '%s', '%s', '%s', or '%s' (got %q)",
				ConfigFilename,
				LocalConfigFilename,
				LegacyConfigFilename,
				LegacyLocalConfigFilename,
				prescreens.RedactSecretsInText(entry),
			)
		}
	}
	blockedNew, err := validateBarGlobList("bar.blocked_new_globs", b.BlockedNewGlobs)
	if err != nil {
		return err
	}
	b.SecurityAuditMode = secMode
	b.PerformanceAuditMode = perfMode
	b.SecurityAuditPaths = secPaths
	b.PerformanceAuditPaths = perfPaths
	b.VerifierAuditMode = verMode
	b.VerifierAuditPaths = verPaths
	b.ReleaseAuditMode = relMode
	b.ReleaseAuditPaths = relPaths
	b.ProtectedFiles = protected
	b.ExemptReviewFiles = exempt
	b.BlockedNewGlobs = blockedNew
	return nil
}

// DocsConfig represents [stewardkit.docs].
type DocsConfig struct {
	Intent      string `json:"intent"`
	HowItWorks  string `json:"how_it_works"`
	Tests       string `json:"tests"`
	Findings    string `json:"findings"`
	NitsDir     string `json:"nits_dir"`
	Timezone    string `json:"timezone"`
	ClockFormat string `json:"clock_format"`
}

// DefaultDocsConfig returns a DocsConfig with standard defaults.
func DefaultDocsConfig() DocsConfig {
	return DocsConfig{
		Intent:      "docs/intent.md",
		HowItWorks:  "docs/how-it-works.md",
		Tests:       "docs/tests.md",
		Findings:    "docs/findings.md",
		NitsDir:     "docs/nits",
		Timezone:    "local",
		ClockFormat: "12h",
	}
}

// Validate normalizes and validates DocsConfig in place.
func (d *DocsConfig) Validate() error {
	var err error
	if d.Intent, err = ValidateRelPath(d.Intent, "docs.intent", false); err != nil {
		return err
	}
	if d.HowItWorks, err = ValidateRelPath(d.HowItWorks, "docs.how_it_works", false); err != nil {
		return err
	}
	if d.Tests, err = ValidateRelPath(d.Tests, "docs.tests", false); err != nil {
		return err
	}
	if strings.TrimSpace(d.Findings) == "" {
		d.Findings = ""
	} else {
		if d.Findings, err = ValidateRelPath(d.Findings, "docs.findings", false); err != nil {
			return err
		}
	}
	if strings.TrimSpace(d.NitsDir) == "" {
		d.NitsDir = ""
	} else {
		if d.NitsDir, err = ValidateRelPath(d.NitsDir, "docs.nits_dir", false); err != nil {
			return err
		}
	}
	tz, err := validateTimezoneValue(d.Timezone)
	if err != nil {
		return err
	}
	d.Timezone = tz
	if err := validateEnumField(&d.ClockFormat, "docs.clock_format", "", ValidClockFormats); err != nil {
		return err
	}
	return nil
}

// TestsConfig represents [stewardkit.tests].
type TestsConfig struct {
	Roots           []string `json:"roots"`
	CheckDocReaders bool     `json:"check_doc_readers"`
	IgnoreGlobs     []string `json:"ignore_globs"`
	Command         []string `json:"command"`
}

// DefaultTestsConfig returns a TestsConfig with standard defaults.
func DefaultTestsConfig() TestsConfig {
	return TestsConfig{
		Roots:           []string{"tests"},
		CheckDocReaders: true,
		IgnoreGlobs:     []string{},
		Command:         []string{},
	}
}

// Validate normalizes and validates TestsConfig in place.
func (t *TestsConfig) Validate() error {
	roots, err := validateStringSlice(t.Roots, "tests.roots", false, true, true, true)
	if err != nil {
		return err
	}
	ignore, err := validateStringSlice(t.IgnoreGlobs, "tests.ignore_globs", true, false, false, true)
	if err != nil {
		return err
	}
	cmd := make([]string, 0, len(t.Command))
	for i, item := range t.Command {
		if strings.TrimSpace(item) == "" {
			return newConfigError("tests.command[%d] must be a non-empty string", i)
		}
		if strings.ContainsRune(item, 0) {
			return newConfigError("tests.command[%d] must not contain NUL bytes", i)
		}
		cmd = append(cmd, item)
	}
	t.Roots = roots
	t.IgnoreGlobs = ignore
	t.Command = cmd
	return nil
}

// WorkflowConfig represents [stewardkit.workflow].
type WorkflowConfig struct {
	StateMachine           string `json:"state_machine"`
	PlanConfirmation       string `json:"plan_confirmation"`
	SweepGate              string `json:"sweep_gate"`
	IndependentTriage      bool   `json:"independent_triage"`
	FixVerifyMode          string `json:"fix_verify_mode"`
	SiblingsCheckedMode    string `json:"siblings_checked_mode"`
	FindingsHygieneMode    string `json:"findings_hygiene_mode"`
	NonConvergenceMode     string `json:"non_convergence_mode"`
	LeadDelegationMode     string `json:"lead_delegation_mode"`
	TriageArchitectTrigger string `json:"triage_architect_trigger"`
	MultiLanePartition     bool   `json:"multi_lane_partition"`
	ContextWindowTokens    int    `json:"context_window_tokens"`
}

// DefaultWorkflowConfigForProfile returns a WorkflowConfig initialized from
// ProfileDefaultsFor(profile).
func DefaultWorkflowConfigForProfile(profile string) WorkflowConfig {
	pdef := ProfileDefaultsFor(profile)
	return WorkflowConfig{
		StateMachine:           pdef.WorkflowStateMachine,
		PlanConfirmation:       pdef.WorkflowPlanConfirmation,
		SweepGate:              pdef.WorkflowSweepGate,
		IndependentTriage:      pdef.WorkflowIndependentTriage,
		FixVerifyMode:          pdef.WorkflowFixVerifyMode,
		SiblingsCheckedMode:    pdef.WorkflowSiblingsCheckedMode,
		FindingsHygieneMode:    pdef.WorkflowFindingsHygieneMode,
		NonConvergenceMode:     pdef.WorkflowNonConvergenceMode,
		LeadDelegationMode:     pdef.WorkflowLeadDelegationMode,
		TriageArchitectTrigger: pdef.WorkflowTriageArchitectTrigger,
		MultiLanePartition:     pdef.WorkflowMultiLanePartition,
		ContextWindowTokens:    0,
	}
}

// DefaultWorkflowConfig returns a WorkflowConfig with standard defaults.
func DefaultWorkflowConfig() WorkflowConfig {
	return DefaultWorkflowConfigForProfile("standard")
}

// RedactedCopy returns a copy of WorkflowConfig with defense-in-depth secret redaction.
func (w WorkflowConfig) RedactedCopy() WorkflowConfig {
	return WorkflowConfig{
		StateMachine:           prescreens.RedactSecretsInText(w.StateMachine),
		PlanConfirmation:       prescreens.RedactSecretsInText(w.PlanConfirmation),
		SweepGate:              prescreens.RedactSecretsInText(w.SweepGate),
		IndependentTriage:      w.IndependentTriage,
		FixVerifyMode:          prescreens.RedactSecretsInText(w.FixVerifyMode),
		SiblingsCheckedMode:    prescreens.RedactSecretsInText(w.SiblingsCheckedMode),
		FindingsHygieneMode:    prescreens.RedactSecretsInText(w.FindingsHygieneMode),
		NonConvergenceMode:     prescreens.RedactSecretsInText(w.NonConvergenceMode),
		LeadDelegationMode:     prescreens.RedactSecretsInText(w.LeadDelegationMode),
		TriageArchitectTrigger: prescreens.RedactSecretsInText(w.TriageArchitectTrigger),
		MultiLanePartition:     w.MultiLanePartition,
		ContextWindowTokens:    w.ContextWindowTokens,
	}
}

// Validate normalizes and validates WorkflowConfig in place.
func (w *WorkflowConfig) Validate() error {
	def := DefaultWorkflowConfig()
	if err := firstError(
		validateEnumField(&w.StateMachine, "workflow.state_machine", def.StateMachine, ValidWorkflowEnforcementModes),
		validateEnumField(&w.PlanConfirmation, "workflow.plan_confirmation", def.PlanConfirmation, ValidPlanConfirmationModes),
		validateEnumField(&w.SweepGate, "workflow.sweep_gate", def.SweepGate, ValidWorkflowEnforcementModes),
		validateEnumField(&w.FixVerifyMode, "workflow.fix_verify_mode", def.FixVerifyMode, ValidWorkflowEnforcementModes),
		validateEnumField(&w.SiblingsCheckedMode, "workflow.siblings_checked_mode", def.SiblingsCheckedMode, ValidWorkflowEnforcementModes),
		validateEnumField(&w.FindingsHygieneMode, "workflow.findings_hygiene_mode", def.FindingsHygieneMode, ValidWorkflowEnforcementModes),
		validateEnumField(&w.NonConvergenceMode, "workflow.non_convergence_mode", def.NonConvergenceMode, ValidWorkflowEnforcementModes),
		validateEnumField(&w.LeadDelegationMode, "workflow.lead_delegation_mode", def.LeadDelegationMode, ValidWorkflowEnforcementModes),
		validateEnumField(&w.TriageArchitectTrigger, "workflow.triage_architect_trigger", def.TriageArchitectTrigger, ValidTriageArchitectTriggerModes),
	); err != nil {
		return err
	}
	if w.ContextWindowTokens < 0 {
		return newConfigError("workflow.context_window_tokens must be >= 0 (0 = auto 200000)")
	}
	return nil
}

// SpecialistsConfig represents [stewardkit.specialists].
type SpecialistsConfig struct {
	TailorMissing                string                    `json:"tailor_missing"`
	Storage                      string                    `json:"storage"`
	RepoDir                      string                    `json:"repo_dir"`
	MinMatchScore                float64                   `json:"min_match_score"`
	TTLDays                      int                       `json:"ttl_days"`
	InstalledStaleDays           int                       `json:"installed_stale_days"`
	ModelRouting                 string                    `json:"model_routing"`
	CoordinatorModelRouting      string                    `json:"coordinator_model_routing"`
	TierMap                      map[string]HarnessTierMap `json:"tier_map,omitempty"`
	ArchitectHandoff             string                    `json:"architect_handoff"`
	RequireExplicitModel         string                    `json:"require_explicit_model"`
	ModelFloorEnforcement        string                    `json:"model_floor_enforcement"`
	ArchitectProvenance          string                    `json:"architect_provenance"`
	CoordinatorAckPause          string                    `json:"coordinator_ack_pause"`
	SubagentAuthorityEnforcement string                    `json:"subagent_authority_enforcement"`
}

// DefaultSpecialistsConfigForProfile returns a SpecialistsConfig with
// profile-appropriate defaults (profile-governed fields derive from ProfileDefaultsFor(profile)).
func DefaultSpecialistsConfigForProfile(profile string) SpecialistsConfig {
	pdef := ProfileDefaultsFor(profile)
	return SpecialistsConfig{
		TailorMissing:                DefaultSpecialistsTailorMissing,
		Storage:                      DefaultSpecialistsStorage,
		RepoDir:                      DefaultSpecialistsRepoDir,
		MinMatchScore:                DefaultSpecialistsMinMatchScore,
		TTLDays:                      DefaultSpecialistsTTLDays,
		InstalledStaleDays:           DefaultSpecialistsInstalledStaleDays,
		ModelRouting:                 DefaultSpecialistsModelRouting,
		CoordinatorModelRouting:      DefaultSpecialistsCoordinatorModelRouting,
		ArchitectHandoff:             pdef.SpecialistsArchitectHandoff,
		RequireExplicitModel:         pdef.SpecialistsRequireExplicitModel,
		ModelFloorEnforcement:        pdef.SpecialistsModelFloorEnforcement,
		ArchitectProvenance:          pdef.SpecialistsArchitectProvenance,
		CoordinatorAckPause:          pdef.SpecialistsCoordinatorAckPause,
		SubagentAuthorityEnforcement: pdef.SpecialistsSubagentAuthorityEnforcement,
	}
}

// DefaultSpecialistsConfig returns a SpecialistsConfig with standard defaults.
func DefaultSpecialistsConfig() SpecialistsConfig {
	return DefaultSpecialistsConfigForProfile("standard")
}

// Clone returns a deep copy of SpecialistsConfig.
func (s SpecialistsConfig) Clone() SpecialistsConfig {
	out := s
	out.TierMap = CloneTierMap(s.TierMap)
	return out
}

// RedactedCopy returns a deep copy of SpecialistsConfig with defense-in-depth
// secret redaction applied to all string fields and TierMap entries.
func (s SpecialistsConfig) RedactedCopy() SpecialistsConfig {
	return SpecialistsConfig{
		TailorMissing:                prescreens.RedactSecretsInText(s.TailorMissing),
		Storage:                      prescreens.RedactSecretsInText(s.Storage),
		RepoDir:                      prescreens.RedactSecretsInText(s.RepoDir),
		MinMatchScore:                s.MinMatchScore,
		TTLDays:                      s.TTLDays,
		InstalledStaleDays:           s.InstalledStaleDays,
		ModelRouting:                 prescreens.RedactSecretsInText(s.ModelRouting),
		CoordinatorModelRouting:      prescreens.RedactSecretsInText(s.CoordinatorModelRouting),
		TierMap:                      RedactedTierMap(s.TierMap),
		ArchitectHandoff:             prescreens.RedactSecretsInText(s.ArchitectHandoff),
		RequireExplicitModel:         prescreens.RedactSecretsInText(s.RequireExplicitModel),
		ModelFloorEnforcement:        prescreens.RedactSecretsInText(s.ModelFloorEnforcement),
		ArchitectProvenance:          prescreens.RedactSecretsInText(s.ArchitectProvenance),
		CoordinatorAckPause:          prescreens.RedactSecretsInText(s.CoordinatorAckPause),
		SubagentAuthorityEnforcement: prescreens.RedactSecretsInText(s.SubagentAuthorityEnforcement),
	}
}

// Equal reports deep semantic equality between two SpecialistsConfig values.
func (s SpecialistsConfig) Equal(other SpecialistsConfig) bool {
	return s.TailorMissing == other.TailorMissing &&
		s.Storage == other.Storage &&
		s.RepoDir == other.RepoDir &&
		s.MinMatchScore == other.MinMatchScore &&
		s.TTLDays == other.TTLDays &&
		s.InstalledStaleDays == other.InstalledStaleDays &&
		s.ModelRouting == other.ModelRouting &&
		s.CoordinatorModelRouting == other.CoordinatorModelRouting &&
		s.ArchitectHandoff == other.ArchitectHandoff &&
		s.RequireExplicitModel == other.RequireExplicitModel &&
		s.ModelFloorEnforcement == other.ModelFloorEnforcement &&
		s.ArchitectProvenance == other.ArchitectProvenance &&
		s.CoordinatorAckPause == other.CoordinatorAckPause &&
		s.SubagentAuthorityEnforcement == other.SubagentAuthorityEnforcement &&
		EqualTierMaps(s.TierMap, other.TierMap)
}

// Validate normalizes and validates SpecialistsConfig in place.
func (s *SpecialistsConfig) Validate() error {
	if err := firstError(
		validateEnumField(&s.TailorMissing, "specialists.tailor_missing", "", ValidSpecialistsTailorMissing),
		validateEnumField(&s.Storage, "specialists.storage", "", ValidSpecialistsStorages),
	); err != nil {
		return err
	}
	cleanedDir, err := validateSpecialistsRepoDir(s.RepoDir)
	if err != nil {
		return err
	}
	s.RepoDir = cleanedDir

	if math.IsNaN(s.MinMatchScore) || math.IsInf(s.MinMatchScore, 0) || s.MinMatchScore < 0 {
		return newConfigError("specialists.min_match_score must be a finite number >= 0 (got %v)", s.MinMatchScore)
	}
	if s.TTLDays < 0 {
		return newConfigError("specialists.ttl_days must be >= 0 (got %d)", s.TTLDays)
	}
	if s.InstalledStaleDays < 0 {
		return newConfigError("specialists.installed_stale_days must be >= 0 (got %d)", s.InstalledStaleDays)
	}
	def := DefaultSpecialistsConfig()
	if err := firstError(
		validateEnumField(&s.ModelRouting, "specialists.model_routing", DefaultSpecialistsModelRouting, ValidModelRoutingModes),
		validateEnumField(&s.CoordinatorModelRouting, "specialists.coordinator_model_routing", DefaultSpecialistsCoordinatorModelRouting, ValidCoordinatorModelRoutingModes),
		validateEnumField(&s.ArchitectHandoff, "specialists.architect_handoff", DefaultSpecialistsArchitectHandoff, ValidArchitectHandoffModes),
		validateEnumField(&s.RequireExplicitModel, "specialists.require_explicit_model", def.RequireExplicitModel, ValidRequireExplicitModelModes),
		validateEnumField(&s.ModelFloorEnforcement, "specialists.model_floor_enforcement", def.ModelFloorEnforcement, ValidWorkflowEnforcementModes),
		validateEnumField(&s.ArchitectProvenance, "specialists.architect_provenance", def.ArchitectProvenance, ValidWorkflowEnforcementModes),
		validateEnumField(&s.CoordinatorAckPause, "specialists.coordinator_ack_pause", def.CoordinatorAckPause, ValidCoordinatorAckPauseModes),
		validateEnumField(&s.SubagentAuthorityEnforcement, "specialists.subagent_authority_enforcement", def.SubagentAuthorityEnforcement, ValidWorkflowEnforcementModes),
	); err != nil {
		return err
	}
	cleanedTierMap, err := ValidateTierMap(s.TierMap)
	if err != nil {
		return err
	}
	s.TierMap = cleanedTierMap
	return nil
}

func validateSpecialistsRepoDir(value string) (string, error) {
	safeValue := prescreens.RedactSecretsInText(value)
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", newConfigError("specialists.repo_dir must be a non-empty relative path inside the repo")
	}
	cleaned, err := ValidateRelPath(trimmed, "specialists.repo_dir", false)
	if err != nil {
		return "", err
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if strings.EqualFold(seg, ".git") {
			return "", newConfigError("specialists.repo_dir must not target .git metadata (got %q)", safeValue)
		}
	}
	return cleaned, nil
}

// SimplifyConfig represents [stewardkit.simplify].
type SimplifyConfig struct {
	AutoSweep      bool     `json:"auto_sweep"`
	DedupPrescreen bool     `json:"dedup_prescreen"`
	MinLines       int      `json:"min_lines"`
	TestMinLines   int      `json:"test_min_lines"`
	MinTokens      int      `json:"min_tokens"`
	IgnoreGlobs    []string `json:"ignore_globs"`
}

// DefaultSimplifyConfig returns a SimplifyConfig with profile-appropriate defaults.
// AutoSweep and DedupPrescreen derive from ProfileDefaults[profile] with "standard" fallback.
func DefaultSimplifyConfig(profile string) SimplifyConfig {
	pdef, ok := ProfileDefaults[profile]
	if !ok {
		pdef = ProfileDefaults["standard"]
	}
	return SimplifyConfig{
		AutoSweep:      pdef.SimplifyAutoSweep,
		DedupPrescreen: pdef.SimplifyDedupPrescreen,
		MinLines:       DefaultSimplifyMinLines,
		TestMinLines:   DefaultSimplifyTestMinLines,
		MinTokens:      DefaultSimplifyMinTokens,
		IgnoreGlobs:    []string{},
	}
}

// Validate normalizes and validates SimplifyConfig in place.
func (s *SimplifyConfig) Validate() error {
	if s.MinLines < MinSimplifyLines || s.MinLines > MaxSimplifyLines {
		return newConfigError(
			"simplify.min_lines must be between %d and %d (got %d)",
			MinSimplifyLines, MaxSimplifyLines, s.MinLines,
		)
	}
	if s.TestMinLines < MinSimplifyLines || s.TestMinLines > MaxSimplifyLines {
		return newConfigError(
			"simplify.test_min_lines must be between %d and %d (got %d)",
			MinSimplifyLines, MaxSimplifyLines, s.TestMinLines,
		)
	}
	if s.MinTokens < MinSimplifyTokens || s.MinTokens > MaxSimplifyTokens {
		return newConfigError(
			"simplify.min_tokens must be between %d and %d (got %d)",
			MinSimplifyTokens, MaxSimplifyTokens, s.MinTokens,
		)
	}
	ignore, err := validateSimplifyIgnoreGlobs(s.IgnoreGlobs)
	if err != nil {
		return err
	}
	s.IgnoreGlobs = ignore
	return nil
}

func validateSimplifyIgnoreGlobs(values []string) ([]string, error) {
	cleaned := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for i, item := range values {
		safeItem := prescreens.RedactSecretsInText(item)
		for _, r := range item {
			if unicode.IsControl(r) {
				return nil, newConfigError("simplify.ignore_globs[%d] must not contain control characters (got %q)", i, safeItem)
			}
		}
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, newConfigError("simplify.ignore_globs[%d] must be a non-empty string", i)
		}
		if fsutil.IsAnchoredPath(trimmed) {
			return nil, newConfigError("simplify.ignore_globs[%d] must be a relative glob pattern inside the repo (got %q)", i, safeItem)
		}
		norm := strings.ReplaceAll(trimmed, `\`, "/")
		if strings.HasPrefix(norm, "/") {
			return nil, newConfigError("simplify.ignore_globs[%d] must be a relative glob pattern inside the repo (got %q)", i, safeItem)
		}
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return nil, newConfigError("simplify.ignore_globs[%d] must not contain '..' traversal segments (got %q)", i, safeItem)
			}
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned, nil
}

// ProjectlessConfig represents [stewardkit.projectless] in user-level config.toml.
type ProjectlessConfig struct {
	StateMode    string   `json:"state_mode"`
	ExcludePaths []string `json:"exclude_paths"`
}

// DefaultProjectlessConfig returns a ProjectlessConfig with standard defaults.
func DefaultProjectlessConfig() ProjectlessConfig {
	return ProjectlessConfig{
		StateMode:    "chat",
		ExcludePaths: []string{},
	}
}

// Validate normalizes and validates ProjectlessConfig in place.
func (p *ProjectlessConfig) Validate() error {
	if err := validateEnumField(&p.StateMode, "projectless.state_mode", "", ValidStateModes); err != nil {
		return err
	}
	cleaned := make([]string, 0, len(p.ExcludePaths))
	seen := make(map[string]bool, len(p.ExcludePaths))
	for i, item := range p.ExcludePaths {
		if strings.TrimSpace(item) == "" {
			return newConfigError("projectless.exclude_paths[%d] must be a non-empty string", i)
		}
		if strings.ContainsRune(item, 0) {
			return newConfigError("projectless.exclude_paths[%d] must not contain NUL bytes", i)
		}
		entry := strings.TrimSpace(item)
		if !IsValidExcludePath(entry) {
			return newConfigError(
				"projectless.exclude_paths[%d] must be an absolute path or start with '~' / '~/' (got %q)",
				i,
				prescreens.RedactSecretsInText(entry),
			)
		}
		if !seen[entry] {
			seen[entry] = true
			cleaned = append(cleaned, entry)
		}
	}
	p.ExcludePaths = cleaned
	return nil
}

// Config is the validated effective workflow configuration across Project,
// Global, and Excluded modes.
type Config struct {
	SchemaVersion                int
	Profile                      string
	OrchestrationMode            string
	RequireSpecialistSkills      bool
	Harnesses                    []string
	AntigravityFile              string
	JunieLegacyGuidelines        bool
	CopilotApplyTo               string
	SkillsMode                   string
	RecommendedSpecialistCatalog string
	Git                          GitConfig
	Hygiene                      HygieneConfig
	Bar                          BarConfig
	Docs                         DocsConfig
	Tests                        TestsConfig
	Workflow                     WorkflowConfig
	Specialists                  SpecialistsConfig
	Simplify                     SimplifyConfig
	LocalOverrides               []string
	ConfigWarnings               []string
	Mode                         string
	Projectless                  ProjectlessConfig
	UserConfigPath               string
	UserOverrides                []string
	LegacyConfigActive           bool
	LegacyConfigPath             string
	LocalConfigPath              string
	LegacySpecialistsActive      bool
}

// ConfigDict is the JSON-serializable nested view of Config matching Python's config_to_dict.
type ConfigDict struct {
	SchemaVersion                int               `json:"schema_version"`
	Profile                      string            `json:"profile"`
	OrchestrationMode            string            `json:"orchestration_mode"`
	RequireSpecialistSkills      bool              `json:"require_specialist_skills"`
	Harnesses                    []string          `json:"harnesses"`
	AntigravityFile              string            `json:"antigravity_file"`
	JunieLegacyGuidelines        bool              `json:"junie_legacy_guidelines"`
	CopilotApplyTo               string            `json:"copilot_apply_to"`
	SkillsMode                   string            `json:"skills_mode"`
	RecommendedSpecialistCatalog string            `json:"recommended_specialist_catalog"`
	Git                          GitConfig         `json:"git"`
	Hygiene                      HygieneConfig     `json:"hygiene"`
	Bar                          BarConfig         `json:"bar"`
	Docs                         DocsConfig        `json:"docs"`
	Tests                        TestsConfig       `json:"tests"`
	Workflow                     WorkflowConfig    `json:"workflow"`
	Specialists                  SpecialistsConfig `json:"specialists"`
	Simplify                     SimplifyConfig    `json:"simplify"`
}

// RedactedCopy returns a deep-copied ConfigDict with guaranteed non-nil slices
// (`[]`, never `null`) and mandatory defense-in-depth secret redaction across
// every string and string-slice field without mutating the receiver.
func (d *ConfigDict) RedactedCopy() ConfigDict {
	if d == nil {
		return ConfigDict{
			Harnesses: []string{},
			Git: GitConfig{
				BlockedStagedGlobs: []string{},
			},
			Bar: BarConfig{
				SecurityAuditPaths:    []string{},
				PerformanceAuditPaths: []string{},
				VerifierAuditPaths:    []string{},
				ReleaseAuditPaths:     []string{},
				ProtectedFiles:        []string{},
				ExemptReviewFiles:     []string{},
				BlockedNewGlobs:       []string{},
			},
			Tests: TestsConfig{
				Roots:       []string{},
				IgnoreGlobs: []string{},
				Command:     []string{},
			},
			Simplify: SimplifyConfig{
				IgnoreGlobs: []string{},
			},
		}
	}
	return ConfigDict{
		SchemaVersion:                d.SchemaVersion,
		Profile:                      prescreens.RedactSecretsInText(d.Profile),
		OrchestrationMode:            prescreens.RedactSecretsInText(d.OrchestrationMode),
		RequireSpecialistSkills:      d.RequireSpecialistSkills,
		Harnesses:                    prescreens.RedactStringSlice(d.Harnesses),
		AntigravityFile:              prescreens.RedactSecretsInText(d.AntigravityFile),
		JunieLegacyGuidelines:        d.JunieLegacyGuidelines,
		CopilotApplyTo:               prescreens.RedactSecretsInText(d.CopilotApplyTo),
		SkillsMode:                   prescreens.RedactSecretsInText(d.SkillsMode),
		RecommendedSpecialistCatalog: prescreens.RedactSecretsInText(d.RecommendedSpecialistCatalog),
		Git: GitConfig{
			DefaultBranch:      prescreens.RedactSecretsInText(d.Git.DefaultBranch),
			DeliveryMode:       prescreens.RedactSecretsInText(d.Git.DeliveryMode),
			MergeStrategy:      prescreens.RedactSecretsInText(d.Git.MergeStrategy),
			PushPolicy:         prescreens.RedactSecretsInText(d.Git.PushPolicy),
			BlockedStagedGlobs: prescreens.RedactStringSlice(d.Git.BlockedStagedGlobs),
		},
		Hygiene: HygieneConfig{
			MinFreeDiskGB:             d.Hygiene.MinFreeDiskGB,
			DiskCheckPath:             prescreens.RedactSecretsInText(d.Hygiene.DiskCheckPath),
			MaxFollowupsBeforeCheckin: d.Hygiene.MaxFollowupsBeforeCheckin,
			AllowOvernightLoops:       d.Hygiene.AllowOvernightLoops,
			AllowAgentAllowOnce:       d.Hygiene.AllowAgentAllowOnce,
			AutoCleanOnDelivery:       d.Hygiene.AutoCleanOnDelivery,
			ReceiptTTLDays:            d.Hygiene.ReceiptTTLDays,
			UpdateCheck:               d.Hygiene.UpdateCheck,
			UpdateCheckTTLHours:       d.Hygiene.UpdateCheckTTLHours,
			ConfigAntiTamper:          prescreens.RedactSecretsInText(d.Hygiene.ConfigAntiTamper),
		},
		Bar: BarConfig{
			RealCasesOnly:         d.Bar.RealCasesOnly,
			NoTestFiguresInDocs:   d.Bar.NoTestFiguresInDocs,
			RequireTestsDocParity: d.Bar.RequireTestsDocParity,
			SecurityAudit:         d.Bar.SecurityAudit,
			SecurityAuditMode:     prescreens.RedactSecretsInText(d.Bar.SecurityAuditMode),
			SecurityAuditPaths:    prescreens.RedactStringSlice(d.Bar.SecurityAuditPaths),
			PerformanceAudit:      d.Bar.PerformanceAudit,
			PerformanceAuditMode:  prescreens.RedactSecretsInText(d.Bar.PerformanceAuditMode),
			PerformanceAuditPaths: prescreens.RedactStringSlice(d.Bar.PerformanceAuditPaths),
			VerifierAuditMode:     prescreens.RedactSecretsInText(d.Bar.VerifierAuditMode),
			VerifierAuditPaths:    prescreens.RedactStringSlice(d.Bar.VerifierAuditPaths),
			ReleaseAuditMode:      prescreens.RedactSecretsInText(d.Bar.ReleaseAuditMode),
			ReleaseAuditPaths:     prescreens.RedactStringSlice(d.Bar.ReleaseAuditPaths),
			ProtectedFiles:        prescreens.RedactStringSlice(d.Bar.ProtectedFiles),
			ProtectedFilesMode:    prescreens.RedactSecretsInText(d.Bar.ProtectedFilesMode),
			ExemptReviewFiles:     prescreens.RedactStringSlice(d.Bar.ExemptReviewFiles),
			BlockedNewGlobs:       prescreens.RedactStringSlice(d.Bar.BlockedNewGlobs),
		},
		Docs: DocsConfig{
			Intent:      prescreens.RedactSecretsInText(d.Docs.Intent),
			HowItWorks:  prescreens.RedactSecretsInText(d.Docs.HowItWorks),
			Tests:       prescreens.RedactSecretsInText(d.Docs.Tests),
			Findings:    prescreens.RedactSecretsInText(d.Docs.Findings),
			NitsDir:     prescreens.RedactSecretsInText(d.Docs.NitsDir),
			Timezone:    prescreens.RedactSecretsInText(d.Docs.Timezone),
			ClockFormat: prescreens.RedactSecretsInText(d.Docs.ClockFormat),
		},
		Tests: TestsConfig{
			Roots:           prescreens.RedactStringSlice(d.Tests.Roots),
			CheckDocReaders: d.Tests.CheckDocReaders,
			IgnoreGlobs:     prescreens.RedactStringSlice(d.Tests.IgnoreGlobs),
			Command:         prescreens.RedactStringSlice(d.Tests.Command),
		},
		Workflow:    d.Workflow.RedactedCopy(),
		Specialists: d.Specialists.RedactedCopy(),
		Simplify: SimplifyConfig{
			AutoSweep:      d.Simplify.AutoSweep,
			DedupPrescreen: d.Simplify.DedupPrescreen,
			MinLines:       d.Simplify.MinLines,
			TestMinLines:   d.Simplify.TestMinLines,
			MinTokens:      d.Simplify.MinTokens,
			IgnoreGlobs:    prescreens.RedactStringSlice(d.Simplify.IgnoreGlobs),
		},
	}
}

// MarshalJSON serializes ConfigDict with SetEscapeHTML(false), guaranteed
// non-nil slices (`[]`, never `null`), and non-mutating defense-in-depth
// secret redaction across every nested section.
func (d ConfigDict) MarshalJSON() ([]byte, error) {
	type configDictAlias ConfigDict
	return prescreens.MarshalJSONNoEscape(configDictAlias(d.RedactedCopy()))
}

// ToDict converts Config into its JSON-serializable nested structure with non-nil slices.
func (c *Config) ToDict() ConfigDict {
	return ConfigDict{
		SchemaVersion:                c.SchemaVersion,
		Profile:                      c.Profile,
		OrchestrationMode:            c.OrchestrationMode,
		RequireSpecialistSkills:      c.RequireSpecialistSkills,
		Harnesses:                    nonNilStrings(c.Harnesses),
		AntigravityFile:              c.AntigravityFile,
		JunieLegacyGuidelines:        c.JunieLegacyGuidelines,
		CopilotApplyTo:               c.CopilotApplyTo,
		SkillsMode:                   c.SkillsMode,
		RecommendedSpecialistCatalog: c.RecommendedSpecialistCatalog,
		Git: GitConfig{
			DefaultBranch:      c.Git.DefaultBranch,
			DeliveryMode:       c.Git.DeliveryMode,
			MergeStrategy:      c.Git.MergeStrategy,
			PushPolicy:         c.Git.PushPolicy,
			BlockedStagedGlobs: nonNilStrings(c.Git.BlockedStagedGlobs),
		},
		Hygiene: c.Hygiene,
		Bar: BarConfig{
			RealCasesOnly:         c.Bar.RealCasesOnly,
			NoTestFiguresInDocs:   c.Bar.NoTestFiguresInDocs,
			RequireTestsDocParity: c.Bar.RequireTestsDocParity,
			SecurityAudit:         c.Bar.SecurityAudit,
			SecurityAuditMode:     c.Bar.SecurityAuditMode,
			SecurityAuditPaths:    nonNilStrings(c.Bar.SecurityAuditPaths),
			PerformanceAudit:      c.Bar.PerformanceAudit,
			PerformanceAuditMode:  c.Bar.PerformanceAuditMode,
			PerformanceAuditPaths: nonNilStrings(c.Bar.PerformanceAuditPaths),
			VerifierAuditMode:     c.Bar.VerifierAuditMode,
			VerifierAuditPaths:    nonNilStrings(c.Bar.VerifierAuditPaths),
			ReleaseAuditMode:      c.Bar.ReleaseAuditMode,
			ReleaseAuditPaths:     nonNilStrings(c.Bar.ReleaseAuditPaths),
			ProtectedFiles:        nonNilStrings(c.Bar.ProtectedFiles),
			ProtectedFilesMode:    c.Bar.ProtectedFilesMode,
			ExemptReviewFiles:     nonNilStrings(c.Bar.ExemptReviewFiles),
			BlockedNewGlobs:       nonNilStrings(c.Bar.BlockedNewGlobs),
		},
		Docs: c.Docs,
		Tests: TestsConfig{
			Roots:           nonNilStrings(c.Tests.Roots),
			CheckDocReaders: c.Tests.CheckDocReaders,
			IgnoreGlobs:     nonNilStrings(c.Tests.IgnoreGlobs),
			Command:         nonNilStrings(c.Tests.Command),
		},
		Workflow:    c.Workflow.RedactedCopy(),
		Specialists: c.Specialists.RedactedCopy(),
		Simplify: SimplifyConfig{
			AutoSweep:      c.Simplify.AutoSweep,
			DedupPrescreen: c.Simplify.DedupPrescreen,
			MinLines:       c.Simplify.MinLines,
			TestMinLines:   c.Simplify.TestMinLines,
			MinTokens:      c.Simplify.MinTokens,
			IgnoreGlobs:    nonNilStrings(c.Simplify.IgnoreGlobs),
		},
	}
}

// KeyValue represents a single flattened config entry in deterministic display order.
type KeyValue struct {
	Key   string
	Value any
}

// FlatItems returns all ConfigDict settings in the canonical StewardKit display order.
func (d ConfigDict) FlatItems() []KeyValue {
	return []KeyValue{
		{"schema_version", d.SchemaVersion},
		{"profile", d.Profile},
		{"orchestration_mode", d.OrchestrationMode},
		{"require_specialist_skills", d.RequireSpecialistSkills},
		{"harnesses", d.Harnesses},
		{"antigravity_file", d.AntigravityFile},
		{"junie_legacy_guidelines", d.JunieLegacyGuidelines},
		{"copilot_apply_to", d.CopilotApplyTo},
		{"skills_mode", d.SkillsMode},
		{"recommended_specialist_catalog", d.RecommendedSpecialistCatalog},
		{"git.default_branch", d.Git.DefaultBranch},
		{"git.delivery_mode", d.Git.DeliveryMode},
		{"git.merge_strategy", d.Git.MergeStrategy},
		{"git.push_policy", d.Git.PushPolicy},
		{"git.blocked_staged_globs", d.Git.BlockedStagedGlobs},
		{"hygiene.min_free_disk_gb", d.Hygiene.MinFreeDiskGB},
		{"hygiene.disk_check_path", d.Hygiene.DiskCheckPath},
		{"hygiene.max_followups_before_checkin", d.Hygiene.MaxFollowupsBeforeCheckin},
		{"hygiene.allow_overnight_loops", d.Hygiene.AllowOvernightLoops},
		{"hygiene.allow_agent_allow_once", d.Hygiene.AllowAgentAllowOnce},
		{"hygiene.auto_clean_on_delivery", d.Hygiene.AutoCleanOnDelivery},
		{"hygiene.receipt_ttl_days", d.Hygiene.ReceiptTTLDays},
		{"hygiene.update_check", d.Hygiene.UpdateCheck},
		{"hygiene.update_check_ttl_hours", d.Hygiene.UpdateCheckTTLHours},
		{"hygiene.config_anti_tamper", d.Hygiene.ConfigAntiTamper},
		{"bar.real_cases_only", d.Bar.RealCasesOnly},
		{"bar.no_test_figures_in_docs", d.Bar.NoTestFiguresInDocs},
		{"bar.require_tests_doc_parity", d.Bar.RequireTestsDocParity},
		{"bar.security_audit", d.Bar.SecurityAudit},
		{"bar.security_audit_mode", d.Bar.SecurityAuditMode},
		{"bar.security_audit_paths", d.Bar.SecurityAuditPaths},
		{"bar.performance_audit", d.Bar.PerformanceAudit},
		{"bar.performance_audit_mode", d.Bar.PerformanceAuditMode},
		{"bar.performance_audit_paths", d.Bar.PerformanceAuditPaths},
		{"bar.verifier_audit_mode", d.Bar.VerifierAuditMode},
		{"bar.verifier_audit_paths", d.Bar.VerifierAuditPaths},
		{"bar.release_audit_mode", d.Bar.ReleaseAuditMode},
		{"bar.release_audit_paths", d.Bar.ReleaseAuditPaths},
		{"bar.protected_files", d.Bar.ProtectedFiles},
		{"bar.protected_files_mode", d.Bar.ProtectedFilesMode},
		{"bar.exempt_review_files", d.Bar.ExemptReviewFiles},
		{"bar.blocked_new_globs", d.Bar.BlockedNewGlobs},
		{"docs.intent", d.Docs.Intent},
		{"docs.how_it_works", d.Docs.HowItWorks},
		{"docs.tests", d.Docs.Tests},
		{"docs.findings", d.Docs.Findings},
		{"docs.nits_dir", d.Docs.NitsDir},
		{"docs.timezone", d.Docs.Timezone},
		{"docs.clock_format", d.Docs.ClockFormat},
		{"tests.roots", d.Tests.Roots},
		{"tests.check_doc_readers", d.Tests.CheckDocReaders},
		{"tests.ignore_globs", d.Tests.IgnoreGlobs},
		{"tests.command", d.Tests.Command},
		{"workflow.state_machine", d.Workflow.StateMachine},
		{"workflow.plan_confirmation", d.Workflow.PlanConfirmation},
		{"workflow.sweep_gate", d.Workflow.SweepGate},
		{"workflow.independent_triage", d.Workflow.IndependentTriage},
		{"workflow.fix_verify_mode", d.Workflow.FixVerifyMode},
		{"workflow.siblings_checked_mode", d.Workflow.SiblingsCheckedMode},
		{"workflow.findings_hygiene_mode", d.Workflow.FindingsHygieneMode},
		{"workflow.non_convergence_mode", d.Workflow.NonConvergenceMode},
		{"workflow.lead_delegation_mode", d.Workflow.LeadDelegationMode},
		{"workflow.triage_architect_trigger", d.Workflow.TriageArchitectTrigger},
		{"workflow.multi_lane_partition", d.Workflow.MultiLanePartition},
		{"workflow.context_window_tokens", d.Workflow.ContextWindowTokens},
		{"specialists.tailor_missing", d.Specialists.TailorMissing},
		{"specialists.storage", d.Specialists.Storage},
		{"specialists.repo_dir", d.Specialists.RepoDir},
		{"specialists.min_match_score", d.Specialists.MinMatchScore},
		{"specialists.ttl_days", d.Specialists.TTLDays},
		{"specialists.installed_stale_days", d.Specialists.InstalledStaleDays},
		{"specialists.model_routing", d.Specialists.ModelRouting},
		{"specialists.coordinator_model_routing", d.Specialists.CoordinatorModelRouting},
		{"specialists.tier_map", d.Specialists.TierMap},
		{"specialists.architect_handoff", d.Specialists.ArchitectHandoff},
		{"specialists.require_explicit_model", d.Specialists.RequireExplicitModel},
		{"specialists.model_floor_enforcement", d.Specialists.ModelFloorEnforcement},
		{"specialists.architect_provenance", d.Specialists.ArchitectProvenance},
		{"specialists.coordinator_ack_pause", d.Specialists.CoordinatorAckPause},
		{"specialists.subagent_authority_enforcement", d.Specialists.SubagentAuthorityEnforcement},
		{"simplify.auto_sweep", d.Simplify.AutoSweep},
		{"simplify.dedup_prescreen", d.Simplify.DedupPrescreen},
		{"simplify.min_lines", d.Simplify.MinLines},
		{"simplify.test_min_lines", d.Simplify.TestMinLines},
		{"simplify.min_tokens", d.Simplify.MinTokens},
		{"simplify.ignore_globs", d.Simplify.IgnoreGlobs},
	}
}

// DefaultConfigForProfile returns a validated Config initialized with ProfileDefaults[profile].
func DefaultConfigForProfile(profile string) (*Config, error) {
	if _, err := validateProfileValue(profile); err != nil {
		return nil, err
	}
	pdef := ProfileDefaults[profile]
	gitCfg := DefaultGitConfig()
	gitCfg.DeliveryMode = pdef.GitDeliveryMode

	hygCfg := DefaultHygieneConfig()
	hygCfg.MaxFollowupsBeforeCheckin = pdef.HygieneMaxFollowupsCheckin
	hygCfg.AllowOvernightLoops = pdef.HygieneAllowOvernightLoops
	hygCfg.AllowAgentAllowOnce = pdef.HygieneAllowAgentAllowOnce
	hygCfg.ConfigAntiTamper = pdef.HygieneConfigAntiTamper

	barCfg := DefaultBarConfig()
	barCfg.RealCasesOnly = pdef.BarRealCasesOnly
	barCfg.NoTestFiguresInDocs = pdef.BarNoTestFiguresInDocs
	barCfg.RequireTestsDocParity = pdef.BarRequireTestsDocParity
	barCfg.VerifierAuditMode = pdef.BarVerifierAuditMode
	barCfg.ReleaseAuditMode = pdef.BarReleaseAuditMode
	barCfg.ProtectedFilesMode = pdef.BarProtectedFilesMode

	cfg := &Config{
		SchemaVersion:                CurrentSchemaVersion,
		Profile:                      profile,
		OrchestrationMode:            pdef.OrchestrationMode,
		RequireSpecialistSkills:      pdef.RequireSpecialistSkills,
		Harnesses:                    slices.Clone(ValidHarnesses),
		AntigravityFile:              "AGENTS.md",
		JunieLegacyGuidelines:        false,
		CopilotApplyTo:               "**",
		SkillsMode:                   "global",
		RecommendedSpecialistCatalog: DefaultSpecialistCatalog,
		Git:                          gitCfg,
		Hygiene:                      hygCfg,
		Bar:                          barCfg,
		Docs:                         DefaultDocsConfig(),
		Tests:                        DefaultTestsConfig(),
		Workflow:                     DefaultWorkflowConfigForProfile(profile),
		Specialists:                  DefaultSpecialistsConfigForProfile(profile),
		Simplify:                     DefaultSimplifyConfig(profile),
		LocalOverrides:               []string{},
		ConfigWarnings:               []string{},
		Mode:                         ModeProject,
		Projectless:                  DefaultProjectlessConfig(),
		UserConfigPath:               "",
		UserOverrides:                []string{},
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate normalizes and validates every field in Config.
func (c *Config) Validate() error {
	if c.SchemaVersion < 1 {
		return newConfigError("schema_version must be an integer >= 1 (got %d)", c.SchemaVersion)
	}
	if _, err := validateProfileValue(c.Profile); err != nil {
		return err
	}
	if err := validateEnumField(&c.OrchestrationMode, "orchestration_mode", "", ValidOrchestrationModes); err != nil {
		return err
	}
	harnesses, err := normalizeHarnessesSlice(c.Harnesses)
	if err != nil {
		return err
	}
	c.Harnesses = harnesses

	if err := validateEnumField(&c.AntigravityFile, "antigravity_file", "", ValidAntigravityFiles); err != nil {
		return err
	}
	if c.CopilotApplyTo, err = validateNonEmptyStr(c.CopilotApplyTo, "copilot_apply_to"); err != nil {
		return err
	}
	if !slices.Contains(ValidSkillsModes, c.SkillsMode) {
		return newConfigError(
			"skills_mode must be 'global' (user specialist skills are never copied into repos; got %q)",
			prescreens.RedactSecretsInText(c.SkillsMode),
		)
	}
	c.RecommendedSpecialistCatalog = strings.TrimSpace(c.RecommendedSpecialistCatalog)

	if err := c.Git.Validate(); err != nil {
		return err
	}
	if err := c.Hygiene.Validate(); err != nil {
		return err
	}
	if err := c.Bar.Validate(); err != nil {
		return err
	}
	if err := c.Docs.Validate(); err != nil {
		return err
	}
	if err := c.Tests.Validate(); err != nil {
		return err
	}
	if err := c.Workflow.Validate(); err != nil {
		return err
	}
	if err := c.Specialists.Validate(); err != nil {
		return err
	}
	if err := c.Simplify.Validate(); err != nil {
		return err
	}
	if c.LocalOverrides, err = validateStringSlice(c.LocalOverrides, "local_overrides", true, false, false, true); err != nil {
		return err
	}
	if c.ConfigWarnings, err = validateStringSlice(c.ConfigWarnings, "config_warnings", true, false, false, true); err != nil {
		return err
	}
	if err := validateEnumField(&c.Mode, "mode", "", ValidModes); err != nil {
		return err
	}
	if err := c.Projectless.Validate(); err != nil {
		return err
	}
	if c.UserOverrides, err = validateStringSlice(c.UserOverrides, "user_overrides", true, false, false, true); err != nil {
		return err
	}
	return nil
}

// UserConfig represents validated user-level defaults loaded from config.toml.
type UserConfig struct {
	Path           string
	SchemaVersion  int
	WK             map[string]any
	Git            map[string]any
	Hygiene        map[string]any
	Bar            map[string]any
	Docs           map[string]any
	Workflow       map[string]any
	Specialists    map[string]any
	Simplify       map[string]any
	ProjectlessRaw map[string]any
	Projectless    ProjectlessConfig
	Warnings       []string
}

// ToMap returns the nested JSON-serializable map matching Python's UserConfigData.to_dict().
func (u *UserConfig) ToMap() map[string]any {
	out := make(map[string]any)
	for _, key := range []string{
		"schema_version",
		"profile",
		"orchestration_mode",
		"require_specialist_skills",
		"recommended_specialist_catalog",
	} {
		if v, ok := u.WK[key]; ok {
			out[key] = v
		}
	}
	if len(u.Git) > 0 {
		m := make(map[string]any, len(u.Git))
		for k, v := range u.Git {
			if sl, ok := v.([]string); ok {
				m[k] = nonNilStrings(sl)
			} else {
				m[k] = v
			}
		}
		out["git"] = m
	}
	if len(u.Hygiene) > 0 {
		m := make(map[string]any, len(u.Hygiene))
		for k, v := range u.Hygiene {
			m[k] = v
		}
		out["hygiene"] = m
	}
	if len(u.Bar) > 0 {
		m := make(map[string]any, len(u.Bar))
		for k, v := range u.Bar {
			m[k] = v
		}
		out["bar"] = m
	}
	if len(u.Docs) > 0 {
		m := make(map[string]any, len(u.Docs))
		for k, v := range u.Docs {
			m[k] = v
		}
		out["docs"] = m
	}
	if len(u.Workflow) > 0 {
		m := make(map[string]any, len(u.Workflow))
		for k, v := range u.Workflow {
			m[k] = v
		}
		out["workflow"] = m
	}
	if len(u.Specialists) > 0 {
		m := make(map[string]any, len(u.Specialists))
		for k, v := range u.Specialists {
			if tm, ok := v.(map[string]HarnessTierMap); ok {
				m[k] = CloneTierMap(tm)
			} else {
				m[k] = v
			}
		}
		out["specialists"] = m
	}
	if len(u.Simplify) > 0 {
		m := make(map[string]any, len(u.Simplify))
		for k, v := range u.Simplify {
			if sl, ok := v.([]string); ok {
				m[k] = nonNilStrings(sl)
			} else {
				m[k] = v
			}
		}
		out["simplify"] = m
	}
	if len(u.ProjectlessRaw) > 0 {
		m := make(map[string]any, len(u.ProjectlessRaw))
		for k, v := range u.ProjectlessRaw {
			if sl, ok := v.([]string); ok {
				m[k] = nonNilStrings(sl)
			} else {
				m[k] = v
			}
		}
		out["projectless"] = m
	}
	return out
}

func redactAnyValue(v any) any {
	switch val := v.(type) {
	case string:
		return prescreens.RedactSecretsInText(val)
	case *string:
		return prescreens.RedactStringPtr(val)
	case []string:
		return prescreens.RedactStringSlice(val)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = redactAnyValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[prescreens.RedactSecretsInText(k)] = redactAnyValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(val))
		for k, item := range val {
			out[prescreens.RedactSecretsInText(k)] = prescreens.RedactSecretsInText(item)
		}
		return out
	case map[string]HarnessTierMap:
		return RedactedTierMap(val)
	case HarnessTierMap:
		return val.RedactedCopy()
	default:
		return v
	}
}

// RedactedToMap returns a deep-copied, defense-in-depth secret-redacted version
// of ToMap without mutating the receiver.
func (u *UserConfig) RedactedToMap() map[string]any {
	if u == nil {
		return map[string]any{}
	}
	raw := u.ToMap()
	out, _ := redactAnyValue(raw).(map[string]any)
	if out == nil {
		return map[string]any{}
	}
	return out
}

// FlatItems returns user config entries in deterministic canonical order for table display.
func (u *UserConfig) FlatItems() []KeyValue {
	var items []KeyValue
	for _, key := range []string{
		"schema_version",
		"profile",
		"orchestration_mode",
		"require_specialist_skills",
		"recommended_specialist_catalog",
	} {
		if v, ok := u.WK[key]; ok {
			items = append(items, KeyValue{Key: key, Value: v})
		}
	}
	for _, key := range []string{"delivery_mode", "push_policy", "blocked_staged_globs"} {
		if v, ok := u.Git[key]; ok {
			items = append(items, KeyValue{Key: "git." + key, Value: v})
		}
	}
	for _, key := range []string{
		"min_free_disk_gb",
		"disk_check_path",
		"max_followups_before_checkin",
		"allow_overnight_loops",
		"allow_agent_allow_once",
		"auto_clean_on_delivery",
		"receipt_ttl_days",
		"update_check",
		"update_check_ttl_hours",
		"config_anti_tamper",
	} {
		if v, ok := u.Hygiene[key]; ok {
			items = append(items, KeyValue{Key: "hygiene." + key, Value: v})
		}
	}
	for _, key := range []string{
		"security_audit",
		"security_audit_mode",
		"security_audit_paths",
		"performance_audit",
		"performance_audit_mode",
		"performance_audit_paths",
		"verifier_audit_mode",
		"verifier_audit_paths",
		"release_audit_mode",
		"release_audit_paths",
		"protected_files_mode",
	} {
		if v, ok := u.Bar[key]; ok {
			items = append(items, KeyValue{Key: "bar." + key, Value: v})
		}
	}
	for _, key := range []string{"timezone", "clock_format"} {
		if v, ok := u.Docs[key]; ok {
			items = append(items, KeyValue{Key: "docs." + key, Value: v})
		}
	}
	for _, key := range []string{
		"state_machine",
		"plan_confirmation",
		"sweep_gate",
		"independent_triage",
		"fix_verify_mode",
		"siblings_checked_mode",
		"findings_hygiene_mode",
		"non_convergence_mode",
		"lead_delegation_mode",
		"triage_architect_trigger",
		"multi_lane_partition",
		"context_window_tokens",
	} {
		if v, ok := u.Workflow[key]; ok {
			items = append(items, KeyValue{Key: "workflow." + key, Value: v})
		}
	}
	for _, key := range []string{
		"tailor_missing",
		"min_match_score",
		"ttl_days",
		"installed_stale_days",
		"architect_handoff",
		"require_explicit_model",
		"model_floor_enforcement",
		"architect_provenance",
		"coordinator_ack_pause",
		"subagent_authority_enforcement",
		"model_routing",
		"coordinator_model_routing",
		"tier_map",
	} {
		if v, ok := u.Specialists[key]; ok {
			items = append(items, KeyValue{Key: "specialists." + key, Value: v})
		}
	}
	for _, key := range []string{"auto_sweep", "dedup_prescreen", "min_lines", "test_min_lines", "min_tokens", "ignore_globs"} {
		if v, ok := u.Simplify[key]; ok {
			items = append(items, KeyValue{Key: "simplify." + key, Value: v})
		}
	}
	for _, key := range []string{"state_mode", "exclude_paths"} {
		if v, ok := u.ProjectlessRaw[key]; ok {
			items = append(items, KeyValue{Key: "projectless." + key, Value: v})
		}
	}
	return items
}

// GitContext holds cached git repository detection results from DetectGitContext.
type GitContext struct {
	IsGitRepo             bool
	InferredDefaultBranch string
}

// ResolvedConfig pairs an effective validated Config with its per-key provenance map.
// GitContext is populated when git context was already detected during resolution
// (Global and Excluded modes) and is nil in Project Mode where git detection is deferred.
type ResolvedConfig struct {
	Config     *Config
	Sources    map[string]string
	GitContext *GitContext `json:"-"`
}

// ValidateRelPath validates that value is a non-empty, normalized relative POSIX path
// staying inside the repository without traversal (".."), control characters, or anchors.
func ValidateRelPath(value, fieldName string, allowDot bool) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", newConfigError("%s must be a non-empty relative path string", fieldName)
	}
	safeValue := prescreens.RedactSecretsInText(value)
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", newConfigError("%s must not contain newline or NUL control characters (got %q)", fieldName, safeValue)
	}
	trimmed := strings.TrimSpace(value)
	if fsutil.IsAnchoredPath(trimmed) {
		return "", newConfigError("%s must be a relative path inside the repo (got %q)", fieldName, safeValue)
	}
	cleaned := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.HasPrefix(cleaned, "/") {
		return "", newConfigError("%s must be a relative path inside the repo (got %q)", fieldName, safeValue)
	}
	rawParts := strings.Split(cleaned, "/")
	parts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", newConfigError("%s must be a relative path inside the repo (got %q)", fieldName, safeValue)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		if allowDot {
			return ".", nil
		}
		return "", newConfigError("%s must point to a path inside the repo, not the repository root (got %q)", fieldName, safeValue)
	}
	return strings.Join(parts, "/"), nil
}

// IsLegacyDefaultHarnesses reports whether a raw TOML harnesses value is an explicit
// list matching a historical or current full default set of harnesses.
func IsLegacyDefaultHarnesses(raw any) bool {
	if raw == nil {
		return false
	}
	if _, isStr := raw.(string); isStr {
		return false
	}
	var items []string
	switch v := raw.(type) {
	case []string:
		items = v
	case []any:
		if len(v) == 0 {
			return false
		}
		items = make([]string, 0, len(v))
		for _, elem := range v {
			s, ok := elem.(string)
			if !ok {
				return false
			}
			items = append(items, s)
		}
	default:
		return false
	}
	if len(items) == 0 {
		return false
	}
	normSet := make(map[string]bool, len(items))
	for _, item := range items {
		normSet[strings.ToLower(strings.TrimSpace(item))] = true
	}
	if len(normSet) == 1 && normSet[HarnessesAll] {
		return false
	}
	for _, hist := range HistoricalDefaultHarnessSets {
		if setsEqual(normSet, hist) {
			return true
		}
	}
	return setsEqual(normSet, ValidHarnesses)
}

func validateProfileValue(profile string) (string, error) {
	val := profile
	if err := validateEnumField(&val, "profile", "", ValidProfiles); err != nil {
		return "", err
	}
	return val, nil
}

func validateTimezoneValue(tz string) (string, error) {
	cleaned, err := validateNonEmptyStr(tz, "docs.timezone")
	if err != nil {
		return "", err
	}
	if err := timeutil.ValidateTimezone(cleaned); err != nil {
		return "", wrapConfigError(err, "docs.timezone must be 'local' or a valid IANA timezone (got %q)", prescreens.RedactSecretsInText(tz))
	}
	return cleaned, nil
}

func validateNonEmptyStr(value, fieldName string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", newConfigError("%s must be a non-empty string", fieldName)
	}
	return trimmed, nil
}

func validateStringSlice(
	values []string,
	fieldName string,
	allowEmpty bool,
	relPaths bool,
	allowDot bool,
	dedupe bool,
) ([]string, error) {
	if !allowEmpty && len(values) == 0 {
		return nil, newConfigError("%s must be a non-empty list", fieldName)
	}
	cleaned := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for i, item := range values {
		var entry string
		var err error
		if relPaths {
			entry, err = ValidateRelPath(item, fmt.Sprintf("%s[%d]", fieldName, i), allowDot)
		} else {
			entry, err = validateNonEmptyStr(item, fmt.Sprintf("%s[%d]", fieldName, i))
		}
		if err != nil {
			return nil, err
		}
		if !dedupe {
			cleaned = append(cleaned, entry)
		} else if !seen[entry] {
			seen[entry] = true
			cleaned = append(cleaned, entry)
		}
	}
	return cleaned, nil
}

func normalizeHarnessesSlice(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, newConfigError("harnesses must be 'all' or a non-empty list of harness names")
	}
	hasAll := false
	allAreAll := true
	lowered := make([]string, len(raw))
	for i, h := range raw {
		name := strings.ToLower(strings.TrimSpace(h))
		lowered[i] = name
		if name == HarnessesAll {
			hasAll = true
		} else {
			allAreAll = false
		}
	}
	if hasAll {
		if allAreAll {
			return slices.Clone(ValidHarnesses), nil
		}
		return nil, newConfigError(
			"harnesses cannot mix 'all' with explicit harness names; use 'all' or a list of specific harnesses",
		)
	}
	normalized := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for i, name := range lowered {
		if !slices.Contains(ValidHarnesses, name) {
			return nil, newConfigError(
				"unknown harness %q; allowed values: %s",
				prescreens.RedactSecretsInText(raw[i]),
				strings.Join(ValidHarnesses, ", "),
			)
		}
		if !seen[name] {
			seen[name] = true
			normalized = append(normalized, name)
		}
	}
	if len(normalized) == len(ValidHarnesses) {
		return slices.Clone(ValidHarnesses), nil
	}
	return normalized, nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	out := make([]string, len(s))
	copy(out, s)
	return out
}

func toSet(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, item := range items {
		m[item] = true
	}
	return m
}

func setDiff(base map[string]bool, subtract ...map[string]bool) map[string]bool {
	out := make(map[string]bool, len(base))
	for k := range base {
		excluded := false
		for _, sub := range subtract {
			if sub[k] {
				excluded = true
				break
			}
		}
		if !excluded {
			out[k] = true
		}
	}
	return out
}

func setUnion(sets ...map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for _, s := range sets {
		for k, v := range s {
			if v {
				out[k] = true
			}
		}
	}
	return out
}

func setsEqual(a map[string]bool, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, item := range b {
		if !a[item] {
			return false
		}
	}
	return true
}
