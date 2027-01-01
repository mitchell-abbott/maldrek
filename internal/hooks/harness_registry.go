package hooks

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

// HarnessHookStatus indicates whether a canonical coding harness supports
// declarative lifecycle hooks managed by Maldrek.
type HarnessHookStatus string

const (
	// HarnessHookSupported indicates the harness has a native declarative hook
	// surface managed by `maldrek hooks harness {install,check}`.
	HarnessHookSupported HarnessHookStatus = "supported"

	// HarnessHookNotApplicable indicates the harness has no standalone
	// declarative shell-command hook configuration file.
	HarnessHookNotApplicable HarnessHookStatus = "not_applicable"
)

// CompactionStrategy classifies how a canonical coding harness persists and
// re-anchors Coordinator and subagent task invariants across compactions.
type CompactionStrategy string

const (
	CompactionPreInvocationDetector CompactionStrategy = "pre_invocation_detector"
	CompactionNativePreCompact      CompactionStrategy = "native_pre_compact"
	CompactionSubagentLedgerOnly    CompactionStrategy = "subagent_ledger_only"
	CompactionRuleOnly              CompactionStrategy = "rule_only"
	CompactionNotApplicable         CompactionStrategy = "not_applicable"
)

// HarnessHookCapability declares the lifecycle-hook capability metadata for a
// single canonical coding harness from internal/harnesses.
type HarnessHookCapability struct {
	ID                    string             `json:"id"`
	DisplayName           string             `json:"display_name"`
	Status                HarnessHookStatus  `json:"status"`
	WireFormat            string             `json:"wire_format,omitempty"`
	ConfigKind            string             `json:"config_kind,omitempty"`
	RepoPathRel           string             `json:"repo_path_rel,omitempty"`
	UserPathRel           string             `json:"user_path_rel,omitempty"`
	Events                []string           `json:"events"`
	CompactionStrategy    CompactionStrategy `json:"compaction_strategy,omitempty"`
	SubagentLedgerPersist bool               `json:"subagent_ledger_persist"`
	Rationale             string             `json:"rationale,omitempty"`
}

// RedactedCopy returns a deep, non-mutating copy of HarnessHookCapability with
// a guaranteed non-nil Events slice and defense-in-depth secret redaction.
func (c *HarnessHookCapability) RedactedCopy() HarnessHookCapability {
	if c == nil {
		return HarnessHookCapability{
			Events: []string{},
		}
	}
	return HarnessHookCapability{
		ID:                    prescreens.RedactSecretsInText(c.ID),
		DisplayName:           prescreens.RedactSecretsInText(c.DisplayName),
		Status:                HarnessHookStatus(prescreens.RedactSecretsInText(string(c.Status))),
		WireFormat:            prescreens.RedactSecretsInText(c.WireFormat),
		ConfigKind:            prescreens.RedactSecretsInText(c.ConfigKind),
		RepoPathRel:           prescreens.RedactSecretsInText(c.RepoPathRel),
		UserPathRel:           prescreens.RedactSecretsInText(c.UserPathRel),
		Events:                prescreens.RedactStringSlice(c.Events),
		CompactionStrategy:    CompactionStrategy(prescreens.RedactSecretsInText(string(c.CompactionStrategy))),
		SubagentLedgerPersist: c.SubagentLedgerPersist,
		Rationale:             prescreens.RedactSecretsInText(c.Rationale),
	}
}

// MarshalJSON serializes HarnessHookCapability with SetEscapeHTML(false),
// guaranteed non-nil arrays, and defense-in-depth secret redaction.
func (c HarnessHookCapability) MarshalJSON() ([]byte, error) {
	type harnessHookCapabilityAlias HarnessHookCapability
	return prescreens.MarshalJSONNoEscape(harnessHookCapabilityAlias(c.RedactedCopy()))
}

// HarnessHookListResult is returned by ListHarnessHooks.
type HarnessHookListResult struct {
	OK                 bool                    `json:"ok"`
	Total              int                     `json:"total"`
	SupportedCount     int                     `json:"supported_count"`
	NotApplicableCount int                     `json:"not_applicable_count"`
	Harnesses          []HarnessHookCapability `json:"harnesses"`
}

// RedactedCopy returns a deep, non-mutating copy of HarnessHookListResult with
// a guaranteed non-nil Harnesses slice and defense-in-depth secret redaction.
func (r *HarnessHookListResult) RedactedCopy() HarnessHookListResult {
	if r == nil {
		return HarnessHookListResult{
			Harnesses: []HarnessHookCapability{},
		}
	}
	items := make([]HarnessHookCapability, len(r.Harnesses))
	for i := range r.Harnesses {
		items[i] = r.Harnesses[i].RedactedCopy()
	}
	return HarnessHookListResult{
		OK:                 r.OK,
		Total:              r.Total,
		SupportedCount:     r.SupportedCount,
		NotApplicableCount: r.NotApplicableCount,
		Harnesses:          items,
	}
}

// MarshalJSON serializes HarnessHookListResult with SetEscapeHTML(false),
// guaranteed non-nil arrays, and defense-in-depth secret redaction.
func (r HarnessHookListResult) MarshalJSON() ([]byte, error) {
	type harnessHookListResultAlias HarnessHookListResult
	return prescreens.MarshalJSONNoEscape(harnessHookListResultAlias(r.RedactedCopy()))
}

var harnessHookCapabilitiesByID = map[string]HarnessHookCapability{
	"antigravity": {
		ID:                    "antigravity",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatAntigravity,
		ConfigKind:            "json",
		RepoPathRel:           ".agents/hooks.json",
		UserPathRel:           ".gemini/config/hooks.json",
		Events:                []string{"PreToolUse", "PreInvocation", "SessionStart", "Stop"},
		CompactionStrategy:    CompactionPreInvocationDetector,
		SubagentLedgerPersist: true,
	},
	"claude": {
		ID:                    "claude",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatClaude,
		ConfigKind:            "json",
		RepoPathRel:           ".claude/settings.json",
		UserPathRel:           ".claude/settings.json",
		Events:                []string{"PreToolUse", "PostToolUse", "PreCompact", "SessionStart"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
	"codex": {
		ID:                    "codex",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatCodex,
		ConfigKind:            "json",
		RepoPathRel:           ".codex/hooks.json",
		UserPathRel:           ".codex/hooks.json",
		Events:                []string{"PreToolUse", "PostToolUse", "SessionStart", "Stop"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"copilot": {
		ID:                    "copilot",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatCopilot,
		ConfigKind:            "json",
		RepoPathRel:           ".github/hooks/maldrek.json",
		UserPathRel:           "",
		Events:                []string{"preToolUse", "postToolUse", "sessionStart", "agentStop", "subagentStop"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"junie": {
		ID:                    "junie",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatJunie,
		ConfigKind:            "json",
		RepoPathRel:           ".junie/config.json",
		UserPathRel:           ".junie/config.json",
		Events:                []string{"PreToolUse", "PostToolUse", "Stop"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"opencode": {
		ID:                    "opencode",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatOpenCode,
		ConfigKind:            "plugin",
		RepoPathRel:           ".opencode/plugins/maldrek.ts",
		UserPathRel:           ".config/opencode/plugins/maldrek.ts",
		Events:                []string{"tool.execute.before", "tool.execute.after", "experimental.session.compacting", "event"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
	"pi": {
		ID:                    "pi",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatPi,
		ConfigKind:            "plugin",
		RepoPathRel:           ".pi/extensions/maldrek.ts",
		UserPathRel:           ".pi/agent/extensions/maldrek.ts",
		Events:                []string{"tool_call", "session_start", "before_agent_start", "session_before_compact"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
	"qwen": {
		ID:                    "qwen",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatQwen,
		ConfigKind:            "json",
		RepoPathRel:           ".qwen/settings.json",
		UserPathRel:           ".qwen/settings.json",
		Events:                []string{"PreToolUse", "PostToolUse", "PreCompact", "SessionStart", "Stop"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
	"deepseek": {
		ID:                 "deepseek",
		Status:             HarnessHookNotApplicable,
		Events:             []string{},
		CompactionStrategy: CompactionNotApplicable,
		Rationale:          "Cordis plugins are mounted via profile-specific ~/.dsh/profiles/<profile>/cordis.patch.yml (no auto-discovered plugin directory and unverified native tool/compaction event schema), or use @deepseek-ai/dsh-hooks-claude-code (install --harness claude).",
	},
	"goose": {
		ID:                 "goose",
		Status:             HarnessHookNotApplicable,
		Events:             []string{},
		CompactionStrategy: CompactionNotApplicable,
		Rationale:          "Hooks live inside extension manifests (hooks/hooks.json), not a standalone repo/user settings file.",
	},
	"hermes": {
		ID:                    "hermes",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatHermes,
		ConfigKind:            "yaml",
		RepoPathRel:           ".hermes/config.yaml",
		UserPathRel:           ".hermes/config.yaml",
		Events:                []string{"pre_tool_call", "post_tool_call", "on_session_start", "subagent_stop"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"cursor": {
		ID:                 "cursor",
		Status:             HarnessHookSupported,
		WireFormat:         HookFormatCursor,
		ConfigKind:         "json",
		RepoPathRel:        ".cursor/hooks.json",
		UserPathRel:        ".cursor/hooks.json",
		Events:             []string{"beforeShellExecution", "beforeMCPExecution", "afterFileEdit", "stop"},
		CompactionStrategy: CompactionRuleOnly,
	},
	"devin": {
		ID:                    "devin",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatDevin,
		ConfigKind:            "json",
		RepoPathRel:           ".devin/hooks.v1.json",
		UserPathRel:           ".config/devin/hooks.v1.json",
		Events:                []string{"PreToolUse", "PostToolUse", "PreCompact", "SessionStart", "Stop"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
	"cline": {
		ID:                    "cline",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatCline,
		ConfigKind:            "script",
		RepoPathRel:           ".clinerules/hooks",
		UserPathRel:           "Documents/Cline/Hooks",
		Events:                []string{"PreToolUse", "PostToolUse"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"amp": {
		ID:                    "amp",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatAmp,
		ConfigKind:            "plugin",
		RepoPathRel:           ".amp/plugins/maldrek.ts",
		UserPathRel:           ".config/amp/plugins/maldrek.ts",
		Events:                []string{"tool.call", "tool.result", "session.start"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"kiro": {
		ID:                    "kiro",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatKiro,
		ConfigKind:            "json",
		RepoPathRel:           ".kiro/hooks/maldrek.json",
		UserPathRel:           ".kiro/hooks/maldrek.json",
		Events:                []string{"PreToolUse", "PostToolUse"},
		CompactionStrategy:    CompactionSubagentLedgerOnly,
		SubagentLedgerPersist: true,
	},
	"factory": {
		ID:                    "factory",
		Status:                HarnessHookSupported,
		WireFormat:            HookFormatFactory,
		ConfigKind:            "json",
		RepoPathRel:           ".factory/settings.json",
		UserPathRel:           ".factory/settings.json",
		Events:                []string{"PreToolUse", "PostToolUse", "PreCompact", "SessionStart", "Stop"},
		CompactionStrategy:    CompactionNativePreCompact,
		SubagentLedgerPersist: true,
	},
}

var (
	canonicalHarnessHookRegistry []HarnessHookCapability
	canonicalHarnessHookIndex    map[string]HarnessHookCapability
	supportedHookHarnessIDs      []string
	supportedHookFormatNames     []string
	supportedHookFormatSet       map[string]bool
	subagentLedgerHarnessIDs     []string
	nativeCompactionHarnessIDs   []string
)

func init() {
	specs := harnesses.AllSpecs()
	canonicalHarnessHookRegistry = make([]HarnessHookCapability, 0, len(specs))
	canonicalHarnessHookIndex = make(map[string]HarnessHookCapability, len(specs))
	supportedHookHarnessIDs = make([]string, 0, len(specs))
	supportedHookFormatNames = make([]string, 0, len(specs))
	supportedHookFormatSet = make(map[string]bool, len(specs))
	subagentLedgerHarnessIDs = make([]string, 0, len(specs))
	nativeCompactionHarnessIDs = make([]string, 0, len(specs))

	for _, spec := range specs {
		capEntry, ok := harnessHookCapabilitiesByID[spec.ID]
		if !ok {
			panic(fmt.Sprintf("internal/hooks: missing hook capability entry for canonical harness %q", prescreens.RedactSecretsInText(spec.ID)))
		}
		capEntry.ID = spec.ID
		capEntry.DisplayName = spec.DisplayName
		if capEntry.Events == nil {
			capEntry.Events = []string{}
		}
		canonicalHarnessHookRegistry = append(canonicalHarnessHookRegistry, capEntry)
		canonicalHarnessHookIndex[spec.ID] = capEntry
		if capEntry.Status == HarnessHookSupported {
			supportedHookHarnessIDs = append(supportedHookHarnessIDs, spec.ID)
			if capEntry.WireFormat != "" && !supportedHookFormatSet[capEntry.WireFormat] {
				supportedHookFormatSet[capEntry.WireFormat] = true
				supportedHookFormatNames = append(supportedHookFormatNames, capEntry.WireFormat)
			}
		}
		if capEntry.SubagentLedgerPersist {
			subagentLedgerHarnessIDs = append(subagentLedgerHarnessIDs, spec.ID)
		}
		if capEntry.CompactionStrategy == CompactionNativePreCompact {
			nativeCompactionHarnessIDs = append(nativeCompactionHarnessIDs, spec.ID)
		}
	}
}

func cloneHarnessHookCapability(c HarnessHookCapability) HarnessHookCapability {
	if c.Events == nil {
		c.Events = []string{}
	} else {
		c.Events = slices.Clone(c.Events)
	}
	return c
}

// HarnessHookRegistry returns defensive copies of all 17 canonical harness
// hook capability entries in exact harnesses.CanonicalIDs() order.
func HarnessHookRegistry() []HarnessHookCapability {
	out := make([]HarnessHookCapability, len(canonicalHarnessHookRegistry))
	for i, entry := range canonicalHarnessHookRegistry {
		out[i] = cloneHarnessHookCapability(entry)
	}
	return out
}

// LookupHarnessHookCapability returns a defensive copy of the hook capability
// entry for the given harness ID (case-insensitive, trimmed).
func LookupHarnessHookCapability(id string) (HarnessHookCapability, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	entry, ok := canonicalHarnessHookIndex[norm]
	if !ok {
		return HarnessHookCapability{}, false
	}
	return cloneHarnessHookCapability(entry), true
}

// ListHarnessHooks returns a structured summary of all 17 canonical harnesses
// and their lifecycle hook capabilities.
func ListHarnessHooks() HarnessHookListResult {
	entries := HarnessHookRegistry()
	supported := 0
	notApplicable := 0
	for _, e := range entries {
		if e.Status == HarnessHookSupported {
			supported++
		} else {
			notApplicable++
		}
	}
	return HarnessHookListResult{
		OK:                 true,
		Total:              len(entries),
		SupportedCount:     supported,
		NotApplicableCount: notApplicable,
		Harnesses:          entries,
	}
}

// SupportedHookHarnesses returns a defensive copy of the 15 supported
// hook-capable harness IDs in canonical order.
func SupportedHookHarnesses() []string {
	return slices.Clone(supportedHookHarnessIDs)
}

// SupportedHookFormats returns a defensive copy of the 15 supported guard and
// compact-reminder wire format names in canonical order.
func SupportedHookFormats() []string {
	return slices.Clone(supportedHookFormatNames)
}

// SubagentLedgerHarnesses returns a defensive copy of the 14 canonical harness
// IDs that persist passive subagent task ledgers on allowed spawns.
func SubagentLedgerHarnesses() []string {
	return slices.Clone(subagentLedgerHarnessIDs)
}

// NativeCompactionHarnesses returns a defensive copy of the 6 canonical harness
// IDs with native PreCompact/compacting compaction reminder hooks.
func NativeCompactionHarnesses() []string {
	return slices.Clone(nativeCompactionHarnessIDs)
}

var subagentSpawnPreToolEventPriority = []string{
	"PreToolUse",
	"preToolUse",
	"pre_tool_call",
	"tool.execute.before",
	"tool_call",
	"tool.call",
}

// SubagentSpawnPreToolEvent returns the canonical pre-tool hook event name used
// to observe subagent/swarm spawns for capEntry, derived strictly from the
// 17-harness HarnessHookRegistry(). Returns "" for non-subagent-spawn harnesses
// (cursor) and not_applicable harnesses.
func SubagentSpawnPreToolEvent(capEntry HarnessHookCapability) string {
	if capEntry.Status != HarnessHookSupported || len(capEntry.Events) == 0 {
		return ""
	}
	for _, want := range subagentSpawnPreToolEventPriority {
		if slices.Contains(capEntry.Events, want) {
			return want
		}
	}
	return ""
}
