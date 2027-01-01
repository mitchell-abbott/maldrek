package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

// SchemaTarget identifies which Maldrek TOML configuration file a JSON Schema describes.
type SchemaTarget string

const (
	// SchemaTargetProject describes shared repository configuration (.maldrek.toml).
	SchemaTargetProject SchemaTarget = "maldrek"
	// SchemaTargetLocal describes gitignored per-developer overrides (.maldrek.local.toml).
	SchemaTargetLocal SchemaTarget = "maldrek-local"
	// SchemaTargetUser describes user-level defaults (~/.config/maldrek/config.toml).
	SchemaTargetUser SchemaTarget = "user-config"
)

const (
	jsonSchemaDraft202012 = "https://json-schema.org/draft/2020-12/schema"
	jsonSchemaBaseURL     = "https://maldrek.dev/schemas"
)

// JSONSchemaSpec describes a single generated JSON Schema artifact under site/public/schemas/.
type JSONSchemaSpec struct {
	Target    SchemaTarget
	Versioned bool
	RelPath   string
	SchemaID  string
}

// AllJSONSchemaSpecs returns all 6 canonical JSON Schema files (v3 versioned and
// unversioned latest aliases for project, local, and user configs).
func AllJSONSchemaSpecs() []JSONSchemaSpec {
	targets := []SchemaTarget{
		SchemaTargetProject,
		SchemaTargetLocal,
		SchemaTargetUser,
	}
	specs := make([]JSONSchemaSpec, 0, len(targets)*2)
	for _, versioned := range []bool{true, false} {
		for _, target := range targets {
			var relPath, schemaID string
			if versioned {
				relPath = fmt.Sprintf("site/public/schemas/v3/%s.schema.json", target)
				schemaID = fmt.Sprintf("%s/v3/%s.schema.json", jsonSchemaBaseURL, target)
			} else {
				relPath = fmt.Sprintf("site/public/schemas/%s.schema.json", target)
				schemaID = fmt.Sprintf("%s/%s.schema.json", jsonSchemaBaseURL, target)
			}
			specs = append(specs, JSONSchemaSpec{
				Target:    target,
				Versioned: versioned,
				RelPath:   relPath,
				SchemaID:  schemaID,
			})
		}
	}
	return specs
}

type schemaKV struct {
	key string
	val any
}

type orderedSchemaObj struct {
	fields []schemaKV
}

func newSchemaObj(fields ...schemaKV) orderedSchemaObj {
	return orderedSchemaObj{fields: fields}
}

func (o orderedSchemaObj) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, f := range o.fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		keyBytes, err := prescreens.MarshalJSONNoEscape(f.key)
		if err != nil {
			return nil, err
		}
		buf.Write(keyBytes)
		buf.WriteByte(':')
		valBytes, err := marshalSchemaNoEscape(f.val)
		if err != nil {
			return nil, err
		}
		buf.Write(valBytes)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func marshalSchemaNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func formatSchemaJSON(doc orderedSchemaObj) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func filterProps(all []schemaKV, allowed map[string]bool) orderedSchemaObj {
	out := make([]schemaKV, 0, len(allowed))
	for _, kv := range all {
		if allowed[kv.key] {
			out = append(out, kv)
		}
	}
	return orderedSchemaObj{fields: out}
}

func boolProp(title, desc string, def bool) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "boolean"},
		schemaKV{"default", def},
	)
}

func stringProp(title, desc, def string) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "string"},
		schemaKV{"default", def},
	)
}

func nonEmptyStringProp(title, desc, def string) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "string"},
		schemaKV{"minLength", 1},
		schemaKV{"default", def},
	)
}

func enumProp(title, desc string, values []string, def string) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "string"},
		schemaKV{"enum", slices.Clone(values)},
		schemaKV{"default", def},
	)
}

func intProp(title, desc string, minVal, maxVal *int, def int) orderedSchemaObj {
	fields := []schemaKV{
		{"title", title},
		{"description", desc},
		{"type", "integer"},
	}
	if minVal != nil {
		fields = append(fields, schemaKV{"minimum", *minVal})
	}
	if maxVal != nil {
		fields = append(fields, schemaKV{"maximum", *maxVal})
	}
	fields = append(fields, schemaKV{"default", def})
	return orderedSchemaObj{fields: fields}
}

func numProp(title, desc string, minVal float64, def float64) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "number"},
		schemaKV{"minimum", minVal},
		schemaKV{"default", def},
	)
}

func stringArrayProp(title, desc string, minItems int, def []string) orderedSchemaObj {
	itemFields := []schemaKV{
		{"type", "string"},
		{"minLength", 1},
	}
	fields := []schemaKV{
		{"title", title},
		{"description", desc},
		{"type", "array"},
		{"items", orderedSchemaObj{fields: itemFields}},
	}
	if minItems > 0 {
		fields = append(fields, schemaKV{"minItems", minItems})
	}
	fields = append(fields, schemaKV{"default", nonNilStrings(def)})
	return orderedSchemaObj{fields: fields}
}

func intPtr(v int) *int { return &v }

func buildHarnessesProp() orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", "Enabled harnesses"},
		schemaKV{"description", "Choose \"all\" to manage every supported AI coding tool, or provide a list of specific harness IDs."},
		schemaKV{"oneOf", []orderedSchemaObj{
			newSchemaObj(schemaKV{"const", HarnessesAll}),
			newSchemaObj(
				schemaKV{"type", "array"},
				schemaKV{"minItems", 1},
				schemaKV{"uniqueItems", true},
				schemaKV{"items", newSchemaObj(
					schemaKV{"type", "string"},
					schemaKV{"enum", slices.Clone(ValidHarnesses)},
				)},
			),
		}},
		schemaKV{"default", HarnessesAll},
	)
}

func buildTierMapProp() orderedSchemaObj {
	props := make([]schemaKV, 0, len(ValidHarnesses))
	for _, h := range ValidHarnesses {
		props = append(props, schemaKV{h, newSchemaObj(schemaKV{"$ref", "#/$defs/harnessTierMap"})})
	}
	return newSchemaObj(
		schemaKV{"title", "Per-harness model tier map"},
		schemaKV{"description", "Personal or local mapping from model capability tiers and optional specialist domains to ordered model names for each harness."},
		schemaKV{"type", "object"},
		schemaKV{"additionalProperties", false},
		schemaKV{"properties", orderedSchemaObj{fields: props}},
	)
}

func buildTierMapDefs() orderedSchemaObj {
	modelListDef := newSchemaObj(
		schemaKV{"oneOf", []orderedSchemaObj{
			newSchemaObj(
				schemaKV{"type", "string"},
				schemaKV{"minLength", 1},
				schemaKV{"maxLength", MaxTierMapModelRunes},
			),
			newSchemaObj(
				schemaKV{"type", "array"},
				schemaKV{"minItems", 1},
				schemaKV{"maxItems", MaxTierMapModelsPerEntry},
				schemaKV{"uniqueItems", true},
				schemaKV{"items", newSchemaObj(
					schemaKV{"type", "string"},
					schemaKV{"minLength", 1},
					schemaKV{"maxLength", MaxTierMapModelRunes},
				)},
			),
		}},
	)
	harnessTierMapDef := newSchemaObj(
		schemaKV{"type", "object"},
		schemaKV{"additionalProperties", false},
		schemaKV{"properties", newSchemaObj(
			schemaKV{"lightweight", newSchemaObj(schemaKV{"$ref", "#/$defs/modelList"})},
			schemaKV{"standard", newSchemaObj(schemaKV{"$ref", "#/$defs/modelList"})},
			schemaKV{"flagship", newSchemaObj(schemaKV{"$ref", "#/$defs/modelList"})},
			schemaKV{"frontier", newSchemaObj(schemaKV{"$ref", "#/$defs/modelList"})},
			schemaKV{"domains", newSchemaObj(
				schemaKV{"type", "object"},
				schemaKV{"maxProperties", MaxTierMapDomainsPerHarness},
				schemaKV{"propertyNames", newSchemaObj(
					schemaKV{"type", "string"},
					schemaKV{"minLength", 1},
					schemaKV{"maxLength", maxDomainSlugLen},
					schemaKV{"pattern", "^[a-z0-9]+(?:-[a-z0-9]+)*$"},
				)},
				schemaKV{"additionalProperties", newSchemaObj(schemaKV{"$ref", "#/$defs/modelList"})},
			)},
		)},
	)
	return newSchemaObj(
		schemaKV{"harnessTierMap", harnessTierMapDef},
		schemaKV{"modelList", modelListDef},
	)
}

func tableSection(title, desc string, props orderedSchemaObj) orderedSchemaObj {
	return newSchemaObj(
		schemaKV{"title", title},
		schemaKV{"description", desc},
		schemaKV{"type", "object"},
		schemaKV{"additionalProperties", false},
		schemaKV{"properties", props},
	)
}

// GenerateJSONSchema renders a deterministic Draft 2020-12 JSON Schema for the
// specified Maldrek configuration target and URL form (versioned v3 or unversioned).
func GenerateJSONSchema(target SchemaTarget, versioned bool) ([]byte, error) {
	var title, description, schemaID string
	var allowedMaldrek map[string]bool
	var allowedGit, allowedHygiene, allowedBar, allowedDocs, allowedTests map[string]bool
	var allowedWorkflow, allowedSpecialists, allowedSimplify, allowedProjectless map[string]bool
	includeDefs := false

	prefix := jsonSchemaBaseURL
	if versioned {
		prefix = jsonSchemaBaseURL + "/v3"
	}

	switch target {
	case SchemaTargetProject:
		title = "Maldrek Project Configuration"
		description = "Shared repository configuration for .maldrek.toml."
		schemaID = prefix + "/maldrek.schema.json"
		allowedMaldrek = stewardkitKeys
		allowedGit = gitKeys
		allowedHygiene = hygieneKeys
		allowedBar = barKeys
		allowedDocs = docsKeys
		allowedTests = testsKeys
		allowedWorkflow = workflowKeys
		allowedSpecialists = specialistsKeys
		allowedSimplify = simplifyKeys
	case SchemaTargetLocal:
		title = "Maldrek Local Configuration"
		description = "Gitignored per-developer overrides for .maldrek.local.toml."
		schemaID = prefix + "/maldrek-local.schema.json"
		allowedMaldrek = LocalAllowedMaldrekKeys
		allowedGit = LocalAllowedGitKeys
		allowedHygiene = LocalAllowedHygieneKeys
		allowedBar = LocalAllowedBarKeys
		allowedDocs = LocalAllowedDocsKeys
		allowedWorkflow = LocalAllowedWorkflowKeys
		allowedSpecialists = LocalAllowedSpecialistsKeys
		allowedSimplify = LocalAllowedSimplifyKeys
		includeDefs = true
	case SchemaTargetUser:
		title = "Maldrek User Configuration"
		description = "User-level defaults for your Maldrek config.toml file."
		schemaID = prefix + "/user-config.schema.json"
		allowedMaldrek = UserAllowedMaldrekKeys
		allowedGit = UserAllowedGitKeys
		allowedHygiene = UserAllowedHygieneKeys
		allowedBar = UserAllowedBarKeys
		allowedDocs = UserAllowedDocsKeys
		allowedWorkflow = UserAllowedWorkflowKeys
		allowedSpecialists = UserAllowedSpecialistsKeys
		allowedSimplify = UserAllowedSimplifyKeys
		allowedProjectless = UserAllowedProjectlessKeys
		includeDefs = true
	default:
		return nil, newConfigError("unknown schema target %q", prescreens.RedactSecretsInText(string(target)))
	}

	allGitProps := []schemaKV{
		{"default_branch", nonEmptyStringProp(
			"Default branch",
			"Your repository's default branch name (for example, main or master). Maldrek keeps edits on feature branches instead of committing directly to it.",
			"main",
		)},
		{"delivery_mode", enumProp(
			"Delivery mode",
			"How finished work is delivered: open a pull request or merge locally into your default branch.",
			ValidDeliveryModes,
			"pull-request",
		)},
		{"merge_strategy", enumProp(
			"Merge strategy",
			"Merge method to use when combining a feature branch into your default branch.",
			[]string{"squash", "no-ff", "ff-only"},
			"squash",
		)},
		{"push_policy", enumProp(
			"Push policy",
			"Choose whether to commit locally and push once at delivery, or push after every commit.",
			ValidPushPolicies,
			DefaultGitPushPolicy,
		)},
		{"blocked_staged_globs", stringArrayProp(
			"Blocked staged patterns",
			"Glob patterns that Maldrek blocks from being staged (supports leading ! negation, such as !.env.example).",
			0,
			DefaultBlockedStagedGlobs,
		)},
	}

	allHygieneProps := []schemaKV{
		{"min_free_disk_gb", numProp(
			"Minimum free disk space (GB)",
			"Minimum free gigabytes required before running disk-heavy checks. Set to 0 to disable the check.",
			0,
			5.0,
		)},
		{"disk_check_path", stringProp(
			"Disk check path",
			"Optional directory path to measure free disk space against. Leave empty to check your repository drive.",
			"",
		)},
		{"max_followups_before_checkin", intProp(
			"Max follow-ups before check-in",
			"Maximum automated follow-up rounds before pausing to check in with you. Set to 0 for no cap.",
			intPtr(0),
			nil,
			0,
		)},
		{"allow_agent_allow_once", boolProp(
			"Allow agent single-use approvals",
			"Allow an AI assistant to request single-use temporary overrides on non-owner-only checks.",
			true,
		)},
		{"auto_clean_on_delivery", boolProp(
			"Auto-clean on delivery",
			"Automatically remove temporary sweep artifacts after work is delivered.",
			DefaultHygieneAutoCleanOnDelivery,
		)},
		{"receipt_ttl_days", intProp(
			"Receipt retention (days)",
			"Number of days to keep saved sweep verification receipts before cleanup. Set to 0 to keep them indefinitely.",
			intPtr(0),
			nil,
			DefaultHygieneReceiptTTLDays,
		)},
		{"update_check", boolProp(
			"Check for updates",
			"Periodically check for newer Maldrek releases in the background.",
			DefaultHygieneUpdateCheck,
		)},
		{"update_check_ttl_hours", intProp(
			"Update check interval (hours)",
			"Hours to wait between cached update checks. Set to 0 to check on every eligible run.",
			intPtr(0),
			nil,
			DefaultHygieneUpdateCheckTTLHours,
		)},
		{"config_anti_tamper", enumProp(
			"Config protection mode",
			"Controls how Maldrek responds when an AI assistant attempts to modify configuration or hook files directly.",
			ValidWorkflowEnforcementModes,
			DefaultHygieneConfigAntiTamper,
		)},
	}

	allBarProps := []schemaKV{
		{"real_cases_only", boolProp(
			"Real cases only",
			"Require every review finding to cite a real scenario or test case rather than a purely hypothetical issue.",
			false,
		)},
		{"no_test_figures_in_docs", boolProp(
			"No test figures in docs",
			"Flag hardcoded test counts or pass/fail figures written inside Markdown documentation.",
			true,
		)},
		{"require_tests_doc_parity", boolProp(
			"Require tests doc parity",
			"Require every test file to have a matching heading in your tests documentation.",
			false,
		)},
		{"security_audit_mode", enumProp(
			"Security review mode",
			"Run the security review automatically when matching files change, on every sweep, or never.",
			ValidAuditModes,
			DefaultAuditMode,
		)},
		{"security_audit_paths", stringArrayProp(
			"Security review paths",
			"Extra glob patterns that trigger the security review when security_audit_mode is set to auto.",
			0,
			[]string{},
		)},
		{"performance_audit_mode", enumProp(
			"Performance review mode",
			"Run the performance review automatically when matching files change, on every sweep, or never.",
			ValidAuditModes,
			DefaultAuditMode,
		)},
		{"performance_audit_paths", stringArrayProp(
			"Performance review paths",
			"Extra glob patterns that trigger the performance review when performance_audit_mode is set to auto.",
			0,
			[]string{},
		)},
		{"verifier_audit_mode", enumProp(
			"Verification review mode",
			"Run the independent runtime verification check automatically, on every sweep, or never.",
			ValidAuditModes,
			DefaultAuditMode,
		)},
		{"verifier_audit_paths", stringArrayProp(
			"Verification review paths",
			"Extra glob patterns that trigger the verification review when verifier_audit_mode is set to auto.",
			0,
			[]string{},
		)},
		{"release_audit_mode", enumProp(
			"Release readiness review mode",
			"Run the release readiness check automatically, on every sweep, or never.",
			ValidAuditModes,
			DefaultAuditMode,
		)},
		{"release_audit_paths", stringArrayProp(
			"Release readiness review paths",
			"Extra glob patterns that trigger the release readiness review when release_audit_mode is set to auto.",
			0,
			[]string{},
		)},
		{"protected_files", stringArrayProp(
			"Protected files",
			"Repository-relative paths that require explicit approval before editing.",
			0,
			[]string{"docs/intent.md"},
		)},
		{"protected_files_mode", enumProp(
			"Protected files mode",
			"Choose whether edits to protected files or blocked new file patterns are blocked, warned about, or allowed.",
			ValidWorkflowEnforcementModes,
			DefaultBarProtectedFilesMode,
		)},
		{"exempt_review_files", stringArrayProp(
			"Review-exempt files",
			"Paths exempt from code-review checks (for example, findings logs and nits folders). Config files cannot be exempted.",
			0,
			[]string{"docs/findings.md", "docs/nits"},
		)},
		{"blocked_new_globs", stringArrayProp(
			"Blocked new file patterns",
			"Relative glob patterns for new files that require explicit approval before creation (supports leading ! negation).",
			0,
			[]string{},
		)},
	}

	allDocsProps := []schemaKV{
		{"intent", nonEmptyStringProp(
			"Intent path",
			"Relative file or directory path documenting your project's goals and requirements.",
			"docs/intent.md",
		)},
		{"how_it_works", nonEmptyStringProp(
			"How-it-works path",
			"Relative file or directory path explaining how your project works.",
			"docs/how-it-works.md",
		)},
		{"tests", nonEmptyStringProp(
			"Tests documentation path",
			"Relative file or directory path describing your test suite and scenarios.",
			"docs/tests.md",
		)},
		{"findings", stringProp(
			"Findings log path",
			"Relative file or directory path for recording review sweep findings. Set to an empty string (\"\") to disable.",
			"docs/findings.md",
		)},
		{"nits_dir", stringProp(
			"Nits directory path",
			"Relative directory path for storing categorized minor polish notes. Set to an empty string (\"\") to disable.",
			"docs/nits",
		)},
		{"timezone", nonEmptyStringProp(
			"Timezone",
			"Timezone used in generated timestamps: \"local\" or an IANA timezone name (such as America/New_York or UTC).",
			"local",
		)},
		{"clock_format", enumProp(
			"Clock format",
			"Display generated timestamps in 12-hour or 24-hour format.",
			ValidClockFormats,
			"12h",
		)},
	}

	allTestsProps := []schemaKV{
		{"roots", stringArrayProp(
			"Test roots",
			"Relative directory paths where your project's tests live.",
			1,
			[]string{"tests"},
		)},
		{"check_doc_readers", boolProp(
			"Check doc-reading tests",
			"Flag tests that read Markdown documentation files to assert runtime behavior.",
			true,
		)},
		{"ignore_globs", stringArrayProp(
			"Ignored test patterns",
			"Glob patterns excluded from test checks and parity verification.",
			0,
			[]string{},
		)},
		{"command", stringArrayProp(
			"Custom test command",
			"Optional command and arguments run when you opt into running tests during sweep preparation.",
			0,
			[]string{},
		)},
	}

	wfDef := DefaultWorkflowConfig()
	allWorkflowProps := []schemaKV{
		{"state_machine", enumProp(
			"Workflow step tracking",
			"Choose whether Maldrek enforces step-by-step workflow order, warns, or turns step tracking off.",
			ValidWorkflowEnforcementModes,
			wfDef.StateMachine,
		)},
		{"plan_confirmation", enumProp(
			"Plan confirmation",
			"Choose whether to require explicit plan confirmation before editing files.",
			ValidPlanConfirmationModes,
			wfDef.PlanConfirmation,
		)},
		{"sweep_gate", enumProp(
			"Pre-delivery sweep gate",
			"Choose whether pushing or delivering work requires a passing review sweep, emits a warning, or is turned off.",
			ValidWorkflowEnforcementModes,
			wfDef.SweepGate,
		)},
		{"independent_triage", boolProp(
			"Independent triage",
			"Require review findings to be triaged independently before implementing fixes.",
			wfDef.IndependentTriage,
		)},
		{"fix_verify_mode", enumProp(
			"Fix verification mode",
			"Choose whether follow-up fix rounds must pass pre-commit fix verification, warn, or skip the check.",
			ValidWorkflowEnforcementModes,
			wfDef.FixVerifyMode,
		)},
		{"siblings_checked_mode", enumProp(
			"Related-site check mode",
			"Choose whether follow-up fix verification requires confirming that all related code sites were checked.",
			ValidWorkflowEnforcementModes,
			wfDef.SiblingsCheckedMode,
		)},
		{"findings_hygiene_mode", enumProp(
			"Findings hygiene mode",
			"Choose whether Maldrek enforces clean formatting and tracking in your findings log.",
			ValidWorkflowEnforcementModes,
			wfDef.FindingsHygieneMode,
		)},
		{"non_convergence_mode", enumProp(
			"Repeat-round check-in mode",
			"Choose whether repeated fix rounds on the same files pause for a check-in, warn, or continue automatically.",
			ValidWorkflowEnforcementModes,
			wfDef.NonConvergenceMode,
		)},
		{"lead_delegation_mode", enumProp(
			"Lead delegation mode",
			"When using subagents, choose whether direct edits and git mutations by the coordinator are blocked, warned about, or allowed.",
			ValidWorkflowEnforcementModes,
			wfDef.LeadDelegationMode,
		)},
		{"triage_architect_trigger", enumProp(
			"Architecture check during triage",
			"Automatically flag findings that call for a design spec update before coding, or turn this check off.",
			ValidTriageArchitectTriggerModes,
			wfDef.TriageArchitectTrigger,
		)},
		{"multi_lane_partition", boolProp(
			"Multi-lane partitioning",
			"Split large review or audit diffs into smaller parallel lanes based on your context window budget.",
			wfDef.MultiLanePartition,
		)},
		{"context_window_tokens", intProp(
			"Context window tokens",
			"Token budget used when partitioning large reviews into smaller lanes. Set to 0 to use the automatic default (200000).",
			intPtr(0),
			nil,
			0,
		)},
	}

	spDef := DefaultSpecialistsConfig()
	allSpecialistsProps := []schemaKV{
		{"tailor_missing", enumProp(
			"Tailor missing specialists",
			"Choose what happens when no installed specialist matches a task: generate one automatically, prompt you first, or skip.",
			ValidSpecialistsTailorMissing,
			DefaultSpecialistsTailorMissing,
		)},
		{"storage", enumProp(
			"Specialist storage location",
			"Store tailored specialists in your local cache or commit them inside the repository.",
			ValidSpecialistsStorages,
			DefaultSpecialistsStorage,
		)},
		{"repo_dir", nonEmptyStringProp(
			"Repository specialists directory",
			"Relative directory where repository-stored specialist skills are saved when storage is set to \"repo\".",
			DefaultSpecialistsRepoDir,
		)},
		{"min_match_score", numProp(
			"Minimum match score",
			"Minimum score required to reuse an already-installed global specialist before falling back to tailoring.",
			0,
			DefaultSpecialistsMinMatchScore,
		)},
		{"ttl_days", intProp(
			"Cached specialist TTL (days)",
			"Number of days before a cached tailored specialist is considered stale and refreshed. Set to 0 to disable expiry.",
			intPtr(0),
			nil,
			DefaultSpecialistsTTLDays,
		)},
		{"installed_stale_days", intProp(
			"Installed specialist stale threshold (days)",
			"Warn when an installed specialist has not been updated within this many days. Set to 0 to disable.",
			intPtr(0),
			nil,
			DefaultSpecialistsInstalledStaleDays,
		)},
		{"model_routing", enumProp(
			"Subagent model routing",
			"Use recommended tier-based model routing for subagents or inherit the coordinator's current model.",
			ValidModelRoutingModes,
			DefaultSpecialistsModelRouting,
		)},
		{"coordinator_model_routing", enumProp(
			"Coordinator model routing",
			"Choose whether Maldrek advises you on coordinator model changes, switches automatically where supported, or turns routing off.",
			ValidCoordinatorModelRoutingModes,
			DefaultSpecialistsCoordinatorModelRouting,
		)},
		{"tier_map", buildTierMapProp()},
		{"architect_handoff", enumProp(
			"Architect-first handoff",
			"Require an architecture spec before coding on complex changes automatically, always, or never.",
			ValidArchitectHandoffModes,
			spDef.ArchitectHandoff,
		)},
		{"require_explicit_model", enumProp(
			"Require explicit model",
			"Require an explicit model name on subagent launches always, only when a tier map is configured, or never.",
			ValidRequireExplicitModelModes,
			spDef.RequireExplicitModel,
		)},
		{"model_floor_enforcement", enumProp(
			"Model floor enforcement",
			"Choose whether launching a subagent below its recommended capability tier is blocked, warned about, or allowed.",
			ValidWorkflowEnforcementModes,
			spDef.ModelFloorEnforcement,
		)},
		{"architect_provenance", enumProp(
			"Architecture spec provenance",
			"Choose whether Maldrek enforces, warns, or skips checking that complex edits have a saved architecture spec.",
			ValidWorkflowEnforcementModes,
			spDef.ArchitectProvenance,
		)},
		{"coordinator_ack_pause", enumProp(
			"Coordinator model check-in",
			"Pause to confirm your active model and effort always, only on escalated work, or never.",
			ValidCoordinatorAckPauseModes,
			spDef.CoordinatorAckPause,
		)},
		{"subagent_authority_enforcement", enumProp(
			"Subagent authority enforcement",
			"Choose whether subagent role boundaries are enforced, warned about, or turned off.",
			ValidWorkflowEnforcementModes,
			spDef.SubagentAuthorityEnforcement,
		)},
	}

	smDef := DefaultSimplifyConfig("standard")
	allSimplifyProps := []schemaKV{
		{"auto_sweep", boolProp(
			"Automatic simplification pass",
			"Include the lossless code simplification and deduplication pass during every review sweep.",
			smDef.AutoSweep,
		)},
		{"dedup_prescreen", boolProp(
			"Duplicate-code pre-screen",
			"Flag repeated code blocks automatically during sweep preparation.",
			smDef.DedupPrescreen,
		)},
		{"min_lines", intProp(
			"Minimum duplicate lines",
			"Minimum consecutive lines required to report duplicate production code.",
			intPtr(MinSimplifyLines),
			intPtr(MaxSimplifyLines),
			DefaultSimplifyMinLines,
		)},
		{"test_min_lines", intProp(
			"Minimum duplicate test lines",
			"Minimum consecutive lines required to report duplicate test code.",
			intPtr(MinSimplifyLines),
			intPtr(MaxSimplifyLines),
			DefaultSimplifyTestMinLines,
		)},
		{"min_tokens", intProp(
			"Minimum duplicate tokens",
			"Minimum token count required before flagging a repeated block of code.",
			intPtr(MinSimplifyTokens),
			intPtr(MaxSimplifyTokens),
			DefaultSimplifyMinTokens,
		)},
		{"ignore_globs", stringArrayProp(
			"Ignored simplification patterns",
			"Relative glob patterns excluded from simplification and duplicate-code checks.",
			0,
			[]string{},
		)},
	}

	allProjectlessProps := []schemaKV{
		{"state_mode", enumProp(
			"Projectless state mode",
			"When working in a folder without a .maldrek.toml file, keep findings and notes in chat or in an external directory.",
			ValidStateModes,
			"chat",
		)},
		{"exclude_paths", stringArrayProp(
			"Excluded paths",
			"Absolute or ~/ paths where Maldrek stays completely silent when no .maldrek.toml file is present.",
			0,
			[]string{},
		)},
	}

	maldrekProps := make([]schemaKV, 0, len(allowedMaldrek))
	addScalar := func(key string, val any) {
		if allowedMaldrek[key] {
			maldrekProps = append(maldrekProps, schemaKV{key, val})
		}
	}
	addScalar("profile", enumProp(
		"Workflow profile",
		"Preset bundle of default settings (light, standard, or strict). You can override individual keys anytime.",
		ValidProfiles,
		"standard",
	))
	addScalar("orchestration_mode", enumProp(
		"Orchestration mode",
		"Choose whether Maldrek delegates to subagents automatically, always requires subagents, or runs sequentially in a single agent.",
		ValidOrchestrationModes,
		"auto",
	))
	addScalar("require_specialist_skills", boolProp(
		"Require specialist skills",
		"Require delegated subagents to load a matching specialist skill before starting work.",
		false,
	))
	addScalar("harnesses", buildHarnessesProp())
	addScalar("antigravity_file", enumProp(
		"Antigravity rule file",
		"Target filename used when writing managed rules for Antigravity.",
		ValidAntigravityFiles,
		"AGENTS.md",
	))
	addScalar("junie_legacy_guidelines", boolProp(
		"Junie legacy guidelines",
		"Also maintain the legacy guidelines path for older Junie versions.",
		false,
	))
	addScalar("copilot_apply_to", nonEmptyStringProp(
		"Copilot applyTo glob",
		"Glob pattern written into GitHub Copilot instruction frontmatter.",
		"**",
	))

	if len(allowedGit) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"git", tableSection(
			"Git settings",
			"Branch, delivery, merge, push, and staged-file safety settings.",
			filterProps(allGitProps, allowedGit),
		)})
	}
	if len(allowedHygiene) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"hygiene", tableSection(
			"Hygiene settings",
			"Disk checks, cleanup, update checks, and config protection settings.",
			filterProps(allHygieneProps, allowedHygiene),
		)})
	}
	if len(allowedBar) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"bar", tableSection(
			"Review bar settings",
			"Standards that decide which review findings count and which files require approval.",
			filterProps(allBarProps, allowedBar),
		)})
	}
	if len(allowedDocs) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"docs", tableSection(
			"Documentation settings",
			"Paths and timestamp formatting for your project documentation and review logs.",
			filterProps(allDocsProps, allowedDocs),
		)})
	}
	if len(allowedTests) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"tests", tableSection(
			"Test settings",
			"Test directories, doc-reading checks, exclusions, and optional custom test command.",
			filterProps(allTestsProps, allowedTests),
		)})
	}
	if len(allowedWorkflow) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"workflow", tableSection(
			"Workflow settings",
			"Step tracking, triage, fix verification, and review partitioning controls.",
			filterProps(allWorkflowProps, allowedWorkflow),
		)})
	}
	if len(allowedSpecialists) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"specialists", tableSection(
			"Specialist settings",
			"Controls for matching, tailoring, storing, and routing specialist skills and models.",
			filterProps(allSpecialistsProps, allowedSpecialists),
		)})
	}
	if len(allowedSimplify) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"simplify", tableSection(
			"Simplification settings",
			"Thresholds and exclusions for code simplification and duplicate-code checks.",
			filterProps(allSimplifyProps, allowedSimplify),
		)})
	}
	if len(allowedProjectless) > 0 {
		maldrekProps = append(maldrekProps, schemaKV{"projectless", tableSection(
			"Projectless settings",
			"Behavior in folders without a .maldrek.toml file.",
			filterProps(allProjectlessProps, allowedProjectless),
		)})
	}

	rootFields := []schemaKV{
		{"$schema", jsonSchemaDraft202012},
		{"$id", schemaID},
		{"title", title},
		{"description", description},
		{"type", "object"},
		{"additionalProperties", false},
		{"properties", newSchemaObj(
			schemaKV{"maldrek", tableSection(
				"Maldrek configuration",
				"Top-level table holding all Maldrek settings.",
				orderedSchemaObj{fields: maldrekProps},
			)},
		)},
	}
	if includeDefs {
		rootFields = append(rootFields, schemaKV{"$defs", buildTierMapDefs()})
	}

	return formatSchemaJSON(orderedSchemaObj{fields: rootFields})
}
