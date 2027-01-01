// Package hygiene provides deterministic post-task state cleanup, tailored
// cache pruning, orphan/managed temp removal, and external state disk-usage
// inspection for Maldrek.
package hygiene

import (
	"fmt"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	maxCleanDirEntries  = 4096
	stagingOrphanMinAge = time.Hour
	maxStateMetaBytes   = 4 * 1024 * 1024
)

// HygieneError reports a validation or operational failure during cleanup or
// disk-usage inspection.
type HygieneError struct {
	Msg string
	Err error
}

func (e *HygieneError) Error() string {
	return e.Msg
}

func (e *HygieneError) Unwrap() error {
	return e.Err
}

func newHygieneError(format string, args ...any) *HygieneError {
	return &HygieneError{Msg: fmt.Sprintf(format, args...)}
}

func wrapHygieneError(err error, format string, args ...any) *HygieneError {
	return &HygieneError{Msg: fmt.Sprintf(format, args...), Err: err}
}

// CleanOptions configures Clean and InspectStateDiskUsage.
type CleanOptions struct {
	BaseRef          string
	State            bool
	Cache            bool
	Temps            bool
	TempPaths        []string
	DryRun           bool
	HomeDir          string
	CacheDirOverride string
	Config           *config.Config
	Env              map[string]string
	Platform         string
	Now              func() time.Time
}

// CleanScopeResult summarizes deletions and skips for a single cleanup scope
// (state, cache, or temps).
type CleanScopeResult struct {
	Enabled    bool     `json:"enabled"`
	Removed    []string `json:"removed"`
	Pruned     int      `json:"pruned"`
	FreedBytes int64    `json:"freed_bytes"`
	Skipped    []string `json:"skipped"`
}

func newCleanScopeResult(enabled bool) CleanScopeResult {
	return CleanScopeResult{
		Enabled: enabled,
		Removed: []string{},
		Skipped: []string{},
	}
}

// RedactedCopy returns a deep copy of CleanScopeResult with non-nil slices and
// defense-in-depth secret redaction applied to every string field.
func (r CleanScopeResult) RedactedCopy() CleanScopeResult {
	return CleanScopeResult{
		Enabled:    r.Enabled,
		Removed:    prescreens.RedactStringSlice(nonNilStrings(r.Removed)),
		Pruned:     r.Pruned,
		FreedBytes: r.FreedBytes,
		Skipped:    prescreens.RedactStringSlice(nonNilStrings(r.Skipped)),
	}
}

// MarshalJSON serializes CleanScopeResult with SetEscapeHTML(false), non-nil
// slices, and secret redaction.
func (r CleanScopeResult) MarshalJSON() ([]byte, error) {
	type cleanScopeResultAlias CleanScopeResult
	return prescreens.MarshalJSONNoEscape(cleanScopeResultAlias(r.RedactedCopy()))
}

// CleanResult is the structured result returned by Clean.
type CleanResult struct {
	OK                  bool             `json:"ok"`
	Mode                string           `json:"mode"`
	DryRun              bool             `json:"dry_run"`
	RepoRoot            string           `json:"repo"`
	StateDir            string           `json:"state_dir,omitempty"`
	CacheDir            string           `json:"cache_dir,omitempty"`
	SkippedActiveFreeze bool             `json:"skipped_active_freeze"`
	TotalPruned         int              `json:"total_pruned"`
	TotalFreedBytes     int64            `json:"total_freed_bytes"`
	State               CleanScopeResult `json:"state"`
	Cache               CleanScopeResult `json:"cache"`
	Temps               CleanScopeResult `json:"temps"`
	Warnings            []string         `json:"warnings"`
}

// RedactedCopy returns a deep copy of CleanResult with non-nil slices and
// defense-in-depth secret redaction applied to every string field.
func (r *CleanResult) RedactedCopy() CleanResult {
	if r == nil {
		return CleanResult{
			State:    newCleanScopeResult(false),
			Cache:    newCleanScopeResult(false),
			Temps:    newCleanScopeResult(false),
			Warnings: []string{},
		}
	}
	return CleanResult{
		OK:                  r.OK,
		Mode:                prescreens.RedactSecretsInText(r.Mode),
		DryRun:              r.DryRun,
		RepoRoot:            prescreens.RedactSecretsInText(r.RepoRoot),
		StateDir:            prescreens.RedactSecretsInText(r.StateDir),
		CacheDir:            prescreens.RedactSecretsInText(r.CacheDir),
		SkippedActiveFreeze: r.SkippedActiveFreeze,
		TotalPruned:         r.TotalPruned,
		TotalFreedBytes:     r.TotalFreedBytes,
		State:               r.State.RedactedCopy(),
		Cache:               r.Cache.RedactedCopy(),
		Temps:               r.Temps.RedactedCopy(),
		Warnings:            prescreens.RedactStringSlice(nonNilStrings(r.Warnings)),
	}
}

// MarshalJSON serializes CleanResult with SetEscapeHTML(false), non-nil slices,
// and secret redaction.
func (r CleanResult) MarshalJSON() ([]byte, error) {
	type cleanResultAlias CleanResult
	return prescreens.MarshalJSONNoEscape(cleanResultAlias(r.RedactedCopy()))
}

// StateDiskUsageReport summarizes external per-repo state and tailored cache
// byte usage along with a dry-run count/size of prunable items.
type StateDiskUsageReport struct {
	Mode            string   `json:"mode"`
	StateDir        string   `json:"state_dir,omitempty"`
	CacheDir        string   `json:"cache_dir,omitempty"`
	SweepsBytes     int64    `json:"sweeps_bytes"`
	SpecsBytes      int64    `json:"specs_bytes"`
	WorkflowBytes   int64    `json:"workflow_bytes"`
	CompactionBytes int64    `json:"compaction_bytes"`
	ProtectedBytes  int64    `json:"protected_bytes,omitempty"`
	AuditsBytes     int64    `json:"audits_bytes,omitempty"`
	CacheBytes      int64    `json:"cache_bytes"`
	TotalBytes      int64    `json:"total_bytes"`
	PrunableCount   int      `json:"prunable_count"`
	PrunableBytes   int64    `json:"prunable_bytes"`
	Truncated       bool     `json:"truncated,omitempty"`
	Warnings        []string `json:"warnings"`
}

// RedactedCopy returns a deep copy of StateDiskUsageReport with non-nil slices
// and defense-in-depth secret redaction applied to every string field.
func (r *StateDiskUsageReport) RedactedCopy() StateDiskUsageReport {
	if r == nil {
		return StateDiskUsageReport{Warnings: []string{}}
	}
	return StateDiskUsageReport{
		Mode:            prescreens.RedactSecretsInText(r.Mode),
		StateDir:        prescreens.RedactSecretsInText(r.StateDir),
		CacheDir:        prescreens.RedactSecretsInText(r.CacheDir),
		SweepsBytes:     r.SweepsBytes,
		SpecsBytes:      r.SpecsBytes,
		WorkflowBytes:   r.WorkflowBytes,
		CompactionBytes: r.CompactionBytes,
		ProtectedBytes:  r.ProtectedBytes,
		AuditsBytes:     r.AuditsBytes,
		CacheBytes:      r.CacheBytes,
		TotalBytes:      r.TotalBytes,
		PrunableCount:   r.PrunableCount,
		PrunableBytes:   r.PrunableBytes,
		Truncated:       r.Truncated,
		Warnings:        prescreens.RedactStringSlice(nonNilStrings(r.Warnings)),
	}
}

// MarshalJSON serializes StateDiskUsageReport with SetEscapeHTML(false),
// non-nil slices, and secret redaction.
func (r StateDiskUsageReport) MarshalJSON() ([]byte, error) {
	type stateDiskUsageReportAlias StateDiskUsageReport
	return prescreens.MarshalJSONNoEscape(stateDiskUsageReportAlias(r.RedactedCopy()))
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
