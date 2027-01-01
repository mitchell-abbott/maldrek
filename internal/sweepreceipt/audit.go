package sweepreceipt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	AuditSessionSchemaVersion           = 1
	AuditLaneStatusPending              = "pending"
	AuditLaneStatusClean                = "clean"
	AuditLaneStatusCarriedForward       = "carried_forward"
	AuditLaneStatusFindings             = "findings"
	maxAuditSessionBytes          int64 = 512 << 10 // 512 KiB
	maxAuditSummaryRunes                = 1024
	maxAuditLanes                       = 128
	auditLockFileName                   = "audit.lock"
	maxRubricSlugLen                    = 32
)

var canonicalCustomRubricKeyRE = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*-[0-9a-f]{12}$`)

var builtInAuditRubrics = map[string]bool{
	"spec-conformance": true,
	"docs-clarity":     true,
	"security":         true,
	"performance":      true,
}

// AuditLaneRecord tracks the deterministic hash, carry-forward lineage, and
// stamp verdict for a single disjoint blind-audit lane.
type AuditLaneRecord struct {
	LaneID           string   `json:"lane_id"`
	Subsystems       []string `json:"subsystems"`
	Files            []string `json:"files"`
	TotalBytes       int      `json:"total_bytes"`
	Oversized        bool     `json:"oversized"`
	LaneHash         string   `json:"lane_hash"`
	Status           string   `json:"status"`
	CarriedFromRound int      `json:"carried_from_round,omitempty"`
	CarriedFromLane  string   `json:"carried_from_lane,omitempty"`
	AgentID          string   `json:"agent_id,omitempty"`
	LoadedSkill      string   `json:"loaded_skill,omitempty"`
	ModelTier        string   `json:"model_tier,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	FallbackReason   string   `json:"fallback_reason,omitempty"`
	Findings         int      `json:"findings"`
	SeverityTally    string   `json:"severity_tally,omitempty"`
	Summary          string   `json:"summary,omitempty"`
	StampedAt        string   `json:"stamped_at,omitempty"`
}

// RedactedCopy returns a deep, non-mutating copy with non-nil slices and
// defense-in-depth secret redaction across all string fields.
func (l *AuditLaneRecord) RedactedCopy() AuditLaneRecord {
	if l == nil {
		return AuditLaneRecord{
			Subsystems: []string{},
			Files:      []string{},
		}
	}
	return AuditLaneRecord{
		LaneID:           prescreens.RedactSecretsInText(l.LaneID),
		Subsystems:       prescreens.RedactStringSlice(l.Subsystems),
		Files:            prescreens.RedactStringSlice(l.Files),
		TotalBytes:       l.TotalBytes,
		Oversized:        l.Oversized,
		LaneHash:         prescreens.RedactSecretsInText(l.LaneHash),
		Status:           prescreens.RedactSecretsInText(l.Status),
		CarriedFromRound: l.CarriedFromRound,
		CarriedFromLane:  prescreens.RedactSecretsInText(l.CarriedFromLane),
		AgentID:          prescreens.RedactSecretsInText(l.AgentID),
		LoadedSkill:      prescreens.RedactSecretsInText(l.LoadedSkill),
		ModelTier:        prescreens.RedactSecretsInText(l.ModelTier),
		Effort:           prescreens.RedactSecretsInText(l.Effort),
		FallbackReason:   prescreens.RedactSecretsInText(l.FallbackReason),
		Findings:         l.Findings,
		SeverityTally:    prescreens.RedactSecretsInText(l.SeverityTally),
		Summary:          prescreens.RedactSecretsInText(l.Summary),
		StampedAt:        prescreens.RedactSecretsInText(l.StampedAt),
	}
}

type auditLaneRecordAlias AuditLaneRecord

// MarshalJSON serializes AuditLaneRecord using SetEscapeHTML(false), non-nil
// slices, and secret redaction.
func (l AuditLaneRecord) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(auditLaneRecordAlias(l.RedactedCopy()))
}

// AuditCleanVerdict records the clean verdict keyed by LaneHash for SHA-256
// carry-forward across subsequent audit rounds and lane-index shifts.
type AuditCleanVerdict struct {
	Round         int    `json:"round"`
	LaneID        string `json:"lane_id"`
	AgentID       string `json:"agent_id,omitempty"`
	LoadedSkill   string `json:"loaded_skill,omitempty"`
	ModelTier     string `json:"model_tier,omitempty"`
	Effort        string `json:"effort,omitempty"`
	SeverityTally string `json:"severity_tally,omitempty"`
	StampedAt     string `json:"stamped_at"`
}

// RedactedCopy returns a non-mutating copy with secret redaction applied.
func (v AuditCleanVerdict) RedactedCopy() AuditCleanVerdict {
	return AuditCleanVerdict{
		Round:         v.Round,
		LaneID:        prescreens.RedactSecretsInText(v.LaneID),
		AgentID:       prescreens.RedactSecretsInText(v.AgentID),
		LoadedSkill:   prescreens.RedactSecretsInText(v.LoadedSkill),
		ModelTier:     prescreens.RedactSecretsInText(v.ModelTier),
		Effort:        prescreens.RedactSecretsInText(v.Effort),
		SeverityTally: prescreens.RedactSecretsInText(v.SeverityTally),
		StampedAt:     prescreens.RedactSecretsInText(v.StampedAt),
	}
}

// AuditSession persists an iterative blind-audit session per branch and rubric
// under `<stateDir>/audits/<branchKey>--<rubricKey>.json`.
type AuditSession struct {
	SchemaVersion int                          `json:"schema_version"`
	RepoID        string                       `json:"repo_id"`
	Branch        string                       `json:"branch"`
	BaseRef       string                       `json:"base_ref,omitempty"`
	HeadSHA       string                       `json:"head_sha,omitempty"`
	Rubric        string                       `json:"rubric"`
	RubricKey     string                       `json:"rubric_key"`
	RubricSHA256  string                       `json:"rubric_sha256"`
	SpecSHA256    string                       `json:"spec_sha256,omitempty"`
	ScopeMode     string                       `json:"scope_mode"` // diff | scope | baseline | docs-clarity
	ScopePatterns []string                     `json:"scope_patterns"`
	Round         int                          `json:"round"`
	Converged     bool                         `json:"converged"`
	Lanes         []AuditLaneRecord            `json:"lanes"`
	CleanHashes   map[string]AuditCleanVerdict `json:"clean_hashes,omitempty"`
	CreatedAt     string                       `json:"created_at"`
	UpdatedAt     string                       `json:"updated_at"`
}

// RedactedCopy returns a deep, non-mutating copy with non-nil slices and
// defense-in-depth secret redaction across all string fields.
func (s *AuditSession) RedactedCopy() AuditSession {
	if s == nil {
		return AuditSession{
			ScopePatterns: []string{},
			Lanes:         []AuditLaneRecord{},
		}
	}
	lanes := make([]AuditLaneRecord, len(s.Lanes))
	for i := range s.Lanes {
		lanes[i] = s.Lanes[i].RedactedCopy()
	}
	var cleanHashes map[string]AuditCleanVerdict
	if len(s.CleanHashes) > 0 {
		cleanHashes = make(map[string]AuditCleanVerdict, len(s.CleanHashes))
		for k, v := range s.CleanHashes {
			cleanHashes[prescreens.RedactSecretsInText(k)] = v.RedactedCopy()
		}
	}
	return AuditSession{
		SchemaVersion: s.SchemaVersion,
		RepoID:        prescreens.RedactSecretsInText(s.RepoID),
		Branch:        prescreens.RedactSecretsInText(s.Branch),
		BaseRef:       prescreens.RedactSecretsInText(s.BaseRef),
		HeadSHA:       prescreens.RedactSecretsInText(s.HeadSHA),
		Rubric:        prescreens.RedactSecretsInText(s.Rubric),
		RubricKey:     prescreens.RedactSecretsInText(s.RubricKey),
		RubricSHA256:  prescreens.RedactSecretsInText(s.RubricSHA256),
		SpecSHA256:    prescreens.RedactSecretsInText(s.SpecSHA256),
		ScopeMode:     prescreens.RedactSecretsInText(s.ScopeMode),
		ScopePatterns: prescreens.RedactStringSlice(s.ScopePatterns),
		Round:         s.Round,
		Converged:     s.Converged,
		Lanes:         lanes,
		CleanHashes:   cleanHashes,
		CreatedAt:     prescreens.RedactSecretsInText(s.CreatedAt),
		UpdatedAt:     prescreens.RedactSecretsInText(s.UpdatedAt),
	}
}

// MarshalJSON serializes AuditSession using SetEscapeHTML(false), non-nil
// slices, and single-pass secret redaction.
func (s AuditSession) MarshalJSON() ([]byte, error) {
	rc := s.RedactedCopy()
	lanes := make([]auditLaneRecordAlias, len(rc.Lanes))
	for i := range rc.Lanes {
		lanes[i] = auditLaneRecordAlias(rc.Lanes[i])
	}
	wire := struct {
		SchemaVersion int                          `json:"schema_version"`
		RepoID        string                       `json:"repo_id"`
		Branch        string                       `json:"branch"`
		BaseRef       string                       `json:"base_ref,omitempty"`
		HeadSHA       string                       `json:"head_sha,omitempty"`
		Rubric        string                       `json:"rubric"`
		RubricKey     string                       `json:"rubric_key"`
		RubricSHA256  string                       `json:"rubric_sha256"`
		SpecSHA256    string                       `json:"spec_sha256,omitempty"`
		ScopeMode     string                       `json:"scope_mode"`
		ScopePatterns []string                     `json:"scope_patterns"`
		Round         int                          `json:"round"`
		Converged     bool                         `json:"converged"`
		Lanes         []auditLaneRecordAlias       `json:"lanes"`
		CleanHashes   map[string]AuditCleanVerdict `json:"clean_hashes,omitempty"`
		CreatedAt     string                       `json:"created_at"`
		UpdatedAt     string                       `json:"updated_at"`
	}{
		SchemaVersion: rc.SchemaVersion,
		RepoID:        rc.RepoID,
		Branch:        rc.Branch,
		BaseRef:       rc.BaseRef,
		HeadSHA:       rc.HeadSHA,
		Rubric:        rc.Rubric,
		RubricKey:     rc.RubricKey,
		RubricSHA256:  rc.RubricSHA256,
		SpecSHA256:    rc.SpecSHA256,
		ScopeMode:     rc.ScopeMode,
		ScopePatterns: rc.ScopePatterns,
		Round:         rc.Round,
		Converged:     rc.Converged,
		Lanes:         lanes,
		CleanHashes:   rc.CleanHashes,
		CreatedAt:     rc.CreatedAt,
		UpdatedAt:     rc.UpdatedAt,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// AuditStampOptions configures StampAuditLane.
type AuditStampOptions struct {
	Branch         string            `json:"branch"`
	Rubric         string            `json:"rubric"`
	RubricKey      string            `json:"rubric_key,omitempty"`
	LaneID         string            `json:"lane_id"`
	AgentID        string            `json:"agent_id,omitempty"`
	LoadedSkill    string            `json:"loaded_skill,omitempty"`
	ModelTier      string            `json:"model_tier,omitempty"`
	Effort         string            `json:"effort,omitempty"`
	FallbackReason string            `json:"fallback_reason,omitempty"`
	Findings       int               `json:"findings"`
	SeverityTally  string            `json:"severity_tally,omitempty"`
	Summary        string            `json:"summary,omitempty"`
	HomeDir        string            `json:"home_dir,omitempty"`
	Env            map[string]string `json:"-"`
	Platform       string            `json:"-"`
	Now            func() time.Time  `json:"-"`
}

// AuditStampResult is the structured result returned by StampAuditLane.
type AuditStampResult struct {
	OK            bool     `json:"ok"`
	Mode          string   `json:"mode"`
	Branch        string   `json:"branch"`
	Rubric        string   `json:"rubric"`
	RubricKey     string   `json:"rubric_key"`
	Round         int      `json:"round"`
	LaneID        string   `json:"lane_id"`
	LaneStatus    string   `json:"lane_status"`
	Converged     bool     `json:"converged"`
	PendingLanes  int      `json:"pending_lanes"`
	FindingsLanes int      `json:"findings_lanes"`
	SessionPath   string   `json:"session_path"`
	Warnings      []string `json:"warnings"`
}

// MarshalJSON serializes AuditStampResult using SetEscapeHTML(false), non-nil
// slices, and secret redaction.
func (r AuditStampResult) MarshalJSON() ([]byte, error) {
	type auditStampResultAlias AuditStampResult
	return prescreens.MarshalJSONNoEscape(auditStampResultAlias{
		OK:            r.OK,
		Mode:          prescreens.RedactSecretsInText(r.Mode),
		Branch:        prescreens.RedactSecretsInText(r.Branch),
		Rubric:        prescreens.RedactSecretsInText(r.Rubric),
		RubricKey:     prescreens.RedactSecretsInText(r.RubricKey),
		Round:         r.Round,
		LaneID:        prescreens.RedactSecretsInText(r.LaneID),
		LaneStatus:    prescreens.RedactSecretsInText(r.LaneStatus),
		Converged:     r.Converged,
		PendingLanes:  r.PendingLanes,
		FindingsLanes: r.FindingsLanes,
		SessionPath:   prescreens.RedactSecretsInText(r.SessionPath),
		Warnings:      prescreens.RedactStringSlice(r.Warnings),
	})
}

// AuditStatusSessionSummary summarizes a single persisted audit session.
type AuditStatusSessionSummary struct {
	Rubric              string            `json:"rubric"`
	RubricKey           string            `json:"rubric_key"`
	RubricSHA256        string            `json:"rubric_sha256"`
	SpecSHA256          string            `json:"spec_sha256,omitempty"`
	ScopeMode           string            `json:"scope_mode"`
	Round               int               `json:"round"`
	Converged           bool              `json:"converged"`
	TotalLanes          int               `json:"total_lanes"`
	PendingLanes        int               `json:"pending_lanes"`
	CarriedForwardLanes int               `json:"carried_forward_lanes"`
	CleanLanes          int               `json:"clean_lanes"`
	FindingsLanes       int               `json:"findings_lanes"`
	RemainingLaneIDs    []string          `json:"remaining_lane_ids"`
	Lanes               []AuditLaneRecord `json:"lanes"`
	SessionPath         string            `json:"session_path"`
	UpdatedAt           string            `json:"updated_at"`
}

// MarshalJSON serializes AuditStatusSessionSummary using SetEscapeHTML(false),
// non-nil slices, and secret redaction.
func (s AuditStatusSessionSummary) MarshalJSON() ([]byte, error) {
	lanes := make([]auditLaneRecordAlias, len(s.Lanes))
	for i := range s.Lanes {
		lanes[i] = auditLaneRecordAlias(s.Lanes[i].RedactedCopy())
	}
	wire := struct {
		Rubric              string                 `json:"rubric"`
		RubricKey           string                 `json:"rubric_key"`
		RubricSHA256        string                 `json:"rubric_sha256"`
		SpecSHA256          string                 `json:"spec_sha256,omitempty"`
		ScopeMode           string                 `json:"scope_mode"`
		Round               int                    `json:"round"`
		Converged           bool                   `json:"converged"`
		TotalLanes          int                    `json:"total_lanes"`
		PendingLanes        int                    `json:"pending_lanes"`
		CarriedForwardLanes int                    `json:"carried_forward_lanes"`
		CleanLanes          int                    `json:"clean_lanes"`
		FindingsLanes       int                    `json:"findings_lanes"`
		RemainingLaneIDs    []string               `json:"remaining_lane_ids"`
		Lanes               []auditLaneRecordAlias `json:"lanes"`
		SessionPath         string                 `json:"session_path"`
		UpdatedAt           string                 `json:"updated_at"`
	}{
		Rubric:              prescreens.RedactSecretsInText(s.Rubric),
		RubricKey:           prescreens.RedactSecretsInText(s.RubricKey),
		RubricSHA256:        prescreens.RedactSecretsInText(s.RubricSHA256),
		SpecSHA256:          prescreens.RedactSecretsInText(s.SpecSHA256),
		ScopeMode:           prescreens.RedactSecretsInText(s.ScopeMode),
		Round:               s.Round,
		Converged:           s.Converged,
		TotalLanes:          s.TotalLanes,
		PendingLanes:        s.PendingLanes,
		CarriedForwardLanes: s.CarriedForwardLanes,
		CleanLanes:          s.CleanLanes,
		FindingsLanes:       s.FindingsLanes,
		RemainingLaneIDs:    prescreens.RedactStringSlice(s.RemainingLaneIDs),
		Lanes:               lanes,
		SessionPath:         prescreens.RedactSecretsInText(s.SessionPath),
		UpdatedAt:           prescreens.RedactSecretsInText(s.UpdatedAt),
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// AuditStatusResult is the structured result returned by BuildAuditStatus.
type AuditStatusResult struct {
	OK           bool                        `json:"ok"`
	Mode         string                      `json:"mode"`
	Branch       string                      `json:"branch"`
	AllConverged bool                        `json:"all_converged"`
	Sessions     []AuditStatusSessionSummary `json:"sessions"`
}

// MarshalJSON serializes AuditStatusResult using SetEscapeHTML(false), non-nil
// slices, and secret redaction.
func (r AuditStatusResult) MarshalJSON() ([]byte, error) {
	sessions := r.Sessions
	if sessions == nil {
		sessions = []AuditStatusSessionSummary{}
	}
	wire := struct {
		OK           bool                        `json:"ok"`
		Mode         string                      `json:"mode"`
		Branch       string                      `json:"branch"`
		AllConverged bool                        `json:"all_converged"`
		Sessions     []AuditStatusSessionSummary `json:"sessions"`
	}{
		OK:           r.OK,
		Mode:         prescreens.RedactSecretsInText(r.Mode),
		Branch:       prescreens.RedactSecretsInText(r.Branch),
		AllConverged: r.AllConverged,
		Sessions:     sessions,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// AuditClearOptions configures ClearAuditSessions.
type AuditClearOptions struct {
	Branch    string            `json:"branch"`
	Rubric    string            `json:"rubric,omitempty"`
	RubricKey string            `json:"rubric_key,omitempty"`
	All       bool              `json:"all,omitempty"`
	DryRun    bool              `json:"dry_run,omitempty"`
	Mode      string            `json:"mode,omitempty"`
	HomeDir   string            `json:"home_dir,omitempty"`
	Env       map[string]string `json:"-"`
	Platform  string            `json:"-"`
}

// AuditClearResult is the structured result returned by ClearAuditSessions.
type AuditClearResult struct {
	OK           bool     `json:"ok"`
	Mode         string   `json:"mode"`
	DryRun       bool     `json:"dry_run"`
	RemovedCount int      `json:"removed_count"`
	RemovedPaths []string `json:"removed_paths"`
}

// MarshalJSON serializes AuditClearResult using SetEscapeHTML(false), non-nil
// slices, and secret redaction.
func (r AuditClearResult) MarshalJSON() ([]byte, error) {
	type auditClearResultAlias AuditClearResult
	return prescreens.MarshalJSONNoEscape(auditClearResultAlias{
		OK:           r.OK,
		Mode:         prescreens.RedactSecretsInText(r.Mode),
		DryRun:       r.DryRun,
		RemovedCount: r.RemovedCount,
		RemovedPaths: prescreens.RedactStringSlice(r.RemovedPaths),
	})
}

// AuditRubricKey returns a deterministic filesystem-safe key for a built-in
// rubric name or a custom rubric file path.
func AuditRubricKey(rubricNameOrPath string) string {
	trimmed := strings.TrimSpace(rubricNameOrPath)
	lower := strings.ToLower(trimmed)
	if builtInAuditRubrics[lower] {
		return lower
	}
	if len(trimmed) <= maxRubricSlugLen+1+12 && canonicalCustomRubricKeyRE.MatchString(trimmed) {
		return trimmed
	}

	base := filepath.Base(strings.ReplaceAll(trimmed, `\`, "/"))
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	var slug strings.Builder
	slug.Grow(maxRubricSlugLen)
	prevDash := false
	for i := 0; i < len(base) && slug.Len() < maxRubricSlugLen; i++ {
		c := base[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			slug.WriteByte(c)
			prevDash = false
		} else if slug.Len() > 0 && !prevDash {
			slug.WriteByte('-')
			prevDash = true
		}
	}
	cleanSlug := strings.Trim(slug.String(), "-")
	if cleanSlug == "" {
		cleanSlug = "custom"
	}

	sum := sha256.Sum256([]byte(trimmed))
	return cleanSlug + "-" + hex.EncodeToString(sum[:])[:12]
}

// ComputeAuditLaneHash computes the deterministic SHA-256 hash binding a lane's
// sorted file paths and file hashes to the rubric and optional architect spec.
func ComputeAuditLaneHash(fileHashes map[string]string, rubricSHA256, specSHA256 string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("maldrek-audit-lane-v1\nrubric=" + strings.TrimSpace(rubricSHA256) + "\nspec=" + strings.TrimSpace(specSHA256) + "\n"))
	keys := make([]string, 0, len(fileHashes))
	for k := range fileHashes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, relPath := range keys {
		_, _ = h.Write([]byte(relPath + "\x00" + fileHashes[relPath] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func requiresAuditSeverityTally(rubricKey string, cfg *config.Config) bool {
	if rubricKey != "security" && rubricKey != "performance" {
		return false
	}
	if cfg == nil {
		return true
	}
	return cfg.Workflow.IndependentTriage
}

// CountAuditLaneStatuses tallies pending, carried_forward, clean, and findings
// lane counts and returns a non-nil slice of remaining (pending/findings) lane IDs.
func CountAuditLaneStatuses(lanes []AuditLaneRecord) (pending, carried, clean, findings int, remaining []string) {
	remaining = []string{}
	for _, l := range lanes {
		switch l.Status {
		case AuditLaneStatusClean:
			clean++
		case AuditLaneStatusCarriedForward:
			carried++
		case AuditLaneStatusFindings:
			findings++
			remaining = append(remaining, l.LaneID)
		default:
			pending++
			remaining = append(remaining, l.LaneID)
		}
	}
	return pending, carried, clean, findings, remaining
}

func computeAuditConverged(lanes []AuditLaneRecord) bool {
	for _, l := range lanes {
		if l.Findings != 0 {
			return false
		}
		if l.Status != AuditLaneStatusClean && l.Status != AuditLaneStatusCarriedForward {
			return false
		}
	}
	return true
}

// StampAuditLane validates and persists a single lane verdict in an existing
// audit session under audit.lock, enforcing the auditor model/effort floor,
// loaded_skill rules, observed spawn cross-verification, and severity tally
// requirements for security/performance rubrics.
func StampAuditLane(ctx context.Context, repoRoot string, cfg *config.ResolvedConfig, opts AuditStampOptions) (*AuditStampResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var rawCfg *config.Config
	if cfg != nil {
		rawCfg = cfg.Config
	}
	if rawCfg != nil && rawCfg.Mode == config.ModeExcluded {
		return nil, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	mode := config.ModeGlobal
	if rawCfg != nil && rawCfg.Mode != "" {
		mode = rawCfg.Mode
	}

	rubric := strings.TrimSpace(opts.Rubric)
	rubricKey := strings.TrimSpace(opts.RubricKey)
	if rubricKey == "" {
		if rubric == "" {
			return nil, newReceiptError("--rubric is required")
		}
		rubricKey = AuditRubricKey(rubric)
	}
	if err := validateRubricKey(rubricKey); err != nil {
		return nil, err
	}
	laneID := strings.TrimSpace(opts.LaneID)
	if laneID == "" {
		return nil, newReceiptError("--lane is required")
	}
	if opts.Findings < 0 {
		return nil, newReceiptError("findings count must be >= 0 (got %d)", opts.Findings)
	}
	summary := strings.TrimSpace(opts.Summary)
	if utf8.RuneCountInString(summary) > maxAuditSummaryRunes {
		return nil, newReceiptError("--summary exceeds maximum length of %d characters", maxAuditSummaryRunes)
	}
	summary = prescreens.RedactSecretsInText(summary)

	tally := strings.TrimSpace(opts.SeverityTally)
	if tally != "" {
		if _, _, _, _, ok := parseSeverityTally(tally); !ok {
			return nil, newReceiptError(
				"invalid severity_tally %q (expected C/H/M/L non-negative integers like 0/0/0/0)",
				prescreens.RedactSecretsInText(tally),
			)
		}
	} else if requiresAuditSeverityTally(rubricKey, rawCfg) {
		return nil, newReceiptError(
			"audit rubric %s requires a non-empty --severity-tally (e.g., 0/0/0/0) under workflow.independent_triage=true",
			rubricKey,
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
	if skillErr := evaluateStampLoadedSkill("auditor", PassStamp{Pass: "auditor", LoadedSkill: loadedSkill}, rawCfg); skillErr != "" {
		return nil, newReceiptError("%s", skillErr)
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return nil, err
	}
	auditsDir := auditStoreDir(loc)
	sessionPath, err := AuditSessionPath(auditsDir, opts.Branch, rubricKey)
	if err != nil {
		return nil, err
	}

	observedSpawns, err := loadObservedSpawnsFromStore(loc)
	if err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	nowStr := now.Format(time.RFC3339)

	passHarness := resolvePassHarness("auditor", "", time.Time{}, now, true, observedSpawns, opts.Env)
	stampCandidate := PassStamp{
		Pass:           "auditor",
		ModelTier:      modelTier,
		Effort:         effort,
		FallbackReason: fallbackReason,
	}
	floorIssues, floorWarnings := evaluateStampModelFloor("auditor", stampCandidate, passHarness, rawCfg)
	if len(floorIssues) > 0 {
		return nil, newReceiptError("%s", strings.Join(floorIssues, "; "))
	}
	if spawnIssues := evaluateObservedSpawnMatch("auditor", stampCandidate, "", time.Time{}, now, true, observedSpawns, opts.Env, rawCfg); len(spawnIssues) > 0 {
		return nil, newReceiptError("%s", strings.Join(spawnIssues, "; "))
	}

	unlock, err := acquireLockAt(ctx, auditsDir, auditLockFileName, "audit store lock", nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	session, found, err := readAuditSessionFile(sessionPath, rubricKey)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newReceiptError(
			"no audit session found for branch %q rubric %q; run 'maldrek audit prep --rubric %s' first",
			prescreens.RedactSecretsInText(opts.Branch),
			prescreens.RedactSecretsInText(rubricKey),
			prescreens.RedactSecretsInText(rubricKey),
		)
	}

	laneIdx := -1
	for i := range session.Lanes {
		if session.Lanes[i].LaneID == laneID {
			laneIdx = i
			break
		}
	}
	if laneIdx < 0 {
		return nil, newReceiptError(
			"unknown audit lane %q in session %s (rubric %q)",
			prescreens.RedactSecretsInText(laneID),
			prescreens.RedactSecretsInText(sessionPath),
			prescreens.RedactSecretsInText(rubricKey),
		)
	}

	if session.CleanHashes == nil {
		session.CleanHashes = make(map[string]AuditCleanVerdict)
	}
	badFmt, nonZeroTally := hasNonZeroSeverityTally(tally)
	isClean := opts.Findings == 0 && !badFmt && !nonZeroTally

	lane := &session.Lanes[laneIdx]
	lane.CarriedFromRound = 0
	lane.CarriedFromLane = ""
	lane.AgentID = agentID
	lane.LoadedSkill = loadedSkill
	lane.ModelTier = modelTier
	lane.Effort = effort
	lane.FallbackReason = fallbackReason
	lane.Findings = opts.Findings
	lane.SeverityTally = tally
	lane.Summary = summary
	lane.StampedAt = nowStr

	if isClean {
		lane.Status = AuditLaneStatusClean
		session.CleanHashes[lane.LaneHash] = AuditCleanVerdict{
			Round:         session.Round,
			LaneID:        lane.LaneID,
			AgentID:       agentID,
			LoadedSkill:   loadedSkill,
			ModelTier:     modelTier,
			Effort:        effort,
			SeverityTally: tally,
			StampedAt:     nowStr,
		}
	} else {
		lane.Status = AuditLaneStatusFindings
		delete(session.CleanHashes, lane.LaneHash)
	}

	session.Converged = computeAuditConverged(session.Lanes)
	session.UpdatedAt = nowStr

	if err := writeAuditSessionFile(sessionPath, session); err != nil {
		return nil, err
	}

	pending, _, _, findings, _ := CountAuditLaneStatuses(session.Lanes)
	if floorWarnings == nil {
		floorWarnings = []string{}
	}
	return &AuditStampResult{
		OK:            true,
		Mode:          mode,
		Branch:        session.Branch,
		Rubric:        session.Rubric,
		RubricKey:     session.RubricKey,
		Round:         session.Round,
		LaneID:        lane.LaneID,
		LaneStatus:    lane.Status,
		Converged:     session.Converged,
		PendingLanes:  pending,
		FindingsLanes: findings,
		SessionPath:   sessionPath,
		Warnings:      floorWarnings,
	}, nil
}

// BuildAuditStatus builds the structured status summary for a single rubric
// (when rubricKey is non-empty) or all active audit sessions on branch.
func BuildAuditStatus(ctx context.Context, repoRoot, mode, branch, rubricKey string, resolveOpts config.ResolveOptions) (*AuditStatusResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if mode == config.ModeExcluded {
		return &AuditStatusResult{
			OK:           true,
			Mode:         config.ModeExcluded,
			Branch:       branch,
			AllConverged: true,
			Sessions:     []AuditStatusSessionSummary{},
		}, nil
	}
	var sessions []*AuditSession
	var paths []string
	var err error
	trimmedRubric := strings.TrimSpace(rubricKey)
	if trimmedRubric != "" {
		normKey := AuditRubricKey(trimmedRubric)
		s, p, found, lerr := LoadAuditSession(repoRoot, mode, branch, normKey, resolveOpts)
		if lerr != nil {
			return nil, lerr
		}
		if found && s != nil {
			sessions = []*AuditSession{s}
			paths = []string{p}
		}
	} else {
		sessions, paths, err = ListBranchAuditSessions(repoRoot, mode, branch, resolveOpts)
		if err != nil {
			return nil, err
		}
	}

	summaries := make([]AuditStatusSessionSummary, 0, len(sessions))
	allConverged := true
	for i, s := range sessions {
		pending, carried, clean, findings, remaining := CountAuditLaneStatuses(s.Lanes)
		if !s.Converged {
			allConverged = false
		}
		lanes := s.Lanes
		if lanes == nil {
			lanes = []AuditLaneRecord{}
		}
		p := ""
		if i < len(paths) {
			p = paths[i]
		}
		summaries = append(summaries, AuditStatusSessionSummary{
			Rubric:              s.Rubric,
			RubricKey:           s.RubricKey,
			RubricSHA256:        s.RubricSHA256,
			SpecSHA256:          s.SpecSHA256,
			ScopeMode:           s.ScopeMode,
			Round:               s.Round,
			Converged:           s.Converged,
			TotalLanes:          len(lanes),
			PendingLanes:        pending,
			CarriedForwardLanes: carried,
			CleanLanes:          clean,
			FindingsLanes:       findings,
			RemainingLaneIDs:    remaining,
			Lanes:               lanes,
			SessionPath:         p,
			UpdatedAt:           s.UpdatedAt,
		})
	}

	return &AuditStatusResult{
		OK:           true,
		Mode:         mode,
		Branch:       branch,
		AllConverged: allConverged,
		Sessions:     summaries,
	}, nil
}
