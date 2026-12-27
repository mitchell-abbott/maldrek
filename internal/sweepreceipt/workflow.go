package sweepreceipt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
)

const (
	// WorkflowSchemaVersion is the current on-disk BranchWorkflowState JSON schema version.
	WorkflowSchemaVersion = 1

	// Canonical workflow state-machine phases (S0-S10 plus S7A, S7B, S8B).
	WorkflowPhaseS0  = "S0"
	WorkflowPhaseS1  = "S1"
	WorkflowPhaseS2  = "S2"
	WorkflowPhaseS3  = "S3"
	WorkflowPhaseS4  = "S4"
	WorkflowPhaseS5  = "S5"
	WorkflowPhaseS6  = "S6"
	WorkflowPhaseS7  = "S7"
	WorkflowPhaseS7A = "S7A"
	WorkflowPhaseS7B = "S7B"
	WorkflowPhaseS8  = "S8"
	WorkflowPhaseS8B = "S8B"
	WorkflowPhaseS9  = "S9"
	WorkflowPhaseS10 = "S10"

	// Canonical workflow commit statuses.
	CommitStatusUncommitted      = "UNCOMMITTED"
	CommitStatusCommittedUnswept = "COMMITTED_UNSWEPT"
	CommitStatusSweptClean       = "SWEPT_CLEAN"
	CommitStatusDeliverable      = "DELIVERABLE"
	CommitStatusDelivered        = "DELIVERED"

	// Canonical S1 plan modes.
	PlanModeDetailed  = "detailed"
	PlanModeDiscovery = "discovery"

	// Canonical workflow task slots.
	TaskSlotPreLoop  = "pre_loop"
	TaskSlotInLoop   = "in_loop"
	TaskSlotPostLoop = "post_loop"

	// Canonical workflow task statuses.
	TaskStatusPending = "pending"
	TaskStatusRunning = "running"
	TaskStatusClean   = "clean"
	TaskStatusFailed  = "failed"

	// Structured workflow error codes for CLI and hook gating.
	ErrCodeWorkflowPlanMissing       = "workflow_plan_missing"
	ErrCodeWorkflowAlreadyActive     = "workflow_already_active"
	ErrCodeWorkflowTaskLocked        = "workflow_task_locked"
	ErrCodeWorkflowTransitionDenied  = "workflow_transition_denied"
	ErrCodeWorkflowArchitectRequired = "workflow_architect_required"
	ErrCodeWorkflowDiscoveryMode     = "workflow_discovery_mode"
	ErrCodeWorkflowImplLocked        = "workflow_implementation_locked"
	ErrCodeWorkflowNotSweptClean     = "workflow_not_swept_clean"
	ErrCodeWorkflowSpawnRequired     = "workflow_spawn_required"
	ErrCodeWorkflowDetachedHead      = "workflow_detached_head"

	// Storage and field bounds.
	maxWorkflowBytes            int64 = 256 << 10
	MaxWorkflowTasks                  = 64
	MaxWorkflowHistory                = 128
	maxWorkflowPlanSummaryRunes       = 4096
	maxWorkflowTitleRunes             = 256
	maxWorkflowNoteRunes              = 512
	maxWorkflowTaskIDLen              = 64
	maxWorkflowReasonRunes            = 512
)

var (
	// ValidWorkflowPhases lists all canonical phases in statechart order.
	ValidWorkflowPhases = []string{
		WorkflowPhaseS0,
		WorkflowPhaseS1,
		WorkflowPhaseS2,
		WorkflowPhaseS3,
		WorkflowPhaseS4,
		WorkflowPhaseS5,
		WorkflowPhaseS6,
		WorkflowPhaseS7,
		WorkflowPhaseS7A,
		WorkflowPhaseS7B,
		WorkflowPhaseS8,
		WorkflowPhaseS8B,
		WorkflowPhaseS9,
		WorkflowPhaseS10,
	}

	validWorkflowPhaseSet = map[string]bool{
		WorkflowPhaseS0:  true,
		WorkflowPhaseS1:  true,
		WorkflowPhaseS2:  true,
		WorkflowPhaseS3:  true,
		WorkflowPhaseS4:  true,
		WorkflowPhaseS5:  true,
		WorkflowPhaseS6:  true,
		WorkflowPhaseS7:  true,
		WorkflowPhaseS7A: true,
		WorkflowPhaseS7B: true,
		WorkflowPhaseS8:  true,
		WorkflowPhaseS8B: true,
		WorkflowPhaseS9:  true,
		WorkflowPhaseS10: true,
	}

	// ValidWorkflowCommitStatuses lists all canonical commit statuses.
	ValidWorkflowCommitStatuses = []string{
		CommitStatusUncommitted,
		CommitStatusCommittedUnswept,
		CommitStatusSweptClean,
		CommitStatusDeliverable,
		CommitStatusDelivered,
	}

	validWorkflowCommitStatusSet = map[string]bool{
		CommitStatusUncommitted:      true,
		CommitStatusCommittedUnswept: true,
		CommitStatusSweptClean:       true,
		CommitStatusDeliverable:      true,
		CommitStatusDelivered:        true,
	}

	// ValidWorkflowTaskSlots lists all canonical task slots.
	ValidWorkflowTaskSlots = []string{
		TaskSlotPreLoop,
		TaskSlotInLoop,
		TaskSlotPostLoop,
	}

	validWorkflowTaskSlotSet = map[string]bool{
		TaskSlotPreLoop:  true,
		TaskSlotInLoop:   true,
		TaskSlotPostLoop: true,
	}

	// ValidWorkflowTaskStatuses lists all canonical task statuses.
	ValidWorkflowTaskStatuses = []string{
		TaskStatusPending,
		TaskStatusRunning,
		TaskStatusClean,
		TaskStatusFailed,
	}

	validWorkflowTaskStatusSet = map[string]bool{
		TaskStatusPending: true,
		TaskStatusRunning: true,
		TaskStatusClean:   true,
		TaskStatusFailed:  true,
	}

	workflowTaskIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

	workflowPhaseLabels = map[string]string{
		WorkflowPhaseS0:  "SESSION_INIT",
		WorkflowPhaseS1:  "WORKFLOW_PLANNING",
		WorkflowPhaseS2:  "PRE_LOOP_TASKS",
		WorkflowPhaseS3:  "DISCOVERY_AND_ARCHITECT",
		WorkflowPhaseS4:  "IMPLEMENTATION",
		WorkflowPhaseS5:  "PRE_COMMIT_VERIFY",
		WorkflowPhaseS6:  "CHECKPOINT_COMMIT",
		WorkflowPhaseS7:  "FROZEN_SWEEP",
		WorkflowPhaseS7A: "TRIAGE_ARCHITECT_GATE",
		WorkflowPhaseS7B: "ARCHITECT_REVISION",
		WorkflowPhaseS8:  "IN_LOOP_POST_SWEEP_TASKS",
		WorkflowPhaseS8B: "LOOP_BOUNDARY_ADJUSTMENT",
		WorkflowPhaseS9:  "POST_LOOP_TASKS",
		WorkflowPhaseS10: "DELIVERY_AND_CI",
	}

	workflowAllowedTransitions = map[string]map[string]bool{
		WorkflowPhaseS0: {
			WorkflowPhaseS1: true,
		},
		WorkflowPhaseS1: {
			WorkflowPhaseS1: true,
			WorkflowPhaseS2: true,
			WorkflowPhaseS3: true,
			WorkflowPhaseS4: true,
		},
		WorkflowPhaseS2: {
			WorkflowPhaseS1: true,
			WorkflowPhaseS3: true,
			WorkflowPhaseS4: true,
		},
		WorkflowPhaseS3: {
			WorkflowPhaseS4: true,
		},
		WorkflowPhaseS4: {
			WorkflowPhaseS5:  true,
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7B: true,
		},
		WorkflowPhaseS5: {
			WorkflowPhaseS4:  true,
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7B: true,
		},
		WorkflowPhaseS6: {
			WorkflowPhaseS7:  true,
			WorkflowPhaseS8:  true,
			WorkflowPhaseS9:  true,
			WorkflowPhaseS10: true,
		},
		WorkflowPhaseS7: {
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7A: true,
			WorkflowPhaseS8:  true,
			WorkflowPhaseS9:  true,
			WorkflowPhaseS10: true,
		},
		WorkflowPhaseS7A: {
			WorkflowPhaseS4:  true,
			WorkflowPhaseS7B: true,
		},
		WorkflowPhaseS7B: {
			WorkflowPhaseS4: true,
		},
		WorkflowPhaseS8: {
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7A: true,
			WorkflowPhaseS8B: true,
			WorkflowPhaseS9:  true,
			WorkflowPhaseS10: true,
		},
		WorkflowPhaseS8B: {
			WorkflowPhaseS6:  true,
			WorkflowPhaseS8:  true,
			WorkflowPhaseS9:  true,
			WorkflowPhaseS10: true,
		},
		WorkflowPhaseS9: {
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7A: true,
			WorkflowPhaseS10: true,
		},
		WorkflowPhaseS10: {
			WorkflowPhaseS6:  true,
			WorkflowPhaseS7A: true,
			WorkflowPhaseS10: true,
		},
	}

	// Phase rank for Defense #4 (InitBranchWorkflow refuses overwrite above S1).
	workflowPhaseRank = map[string]int{
		WorkflowPhaseS0:  0,
		WorkflowPhaseS1:  1,
		WorkflowPhaseS2:  2,
		WorkflowPhaseS3:  3,
		WorkflowPhaseS4:  4,
		WorkflowPhaseS5:  5,
		WorkflowPhaseS6:  6,
		WorkflowPhaseS7:  7,
		WorkflowPhaseS7A: 7,
		WorkflowPhaseS7B: 7,
		WorkflowPhaseS8:  8,
		WorkflowPhaseS8B: 8,
		WorkflowPhaseS9:  9,
		WorkflowPhaseS10: 10,
	}
)

// WorkflowError carries a stable machine-readable workflow error code.
type WorkflowError struct {
	Code string
	Msg  string
	Err  error
}

func (e *WorkflowError) Error() string {
	if e.Code != "" {
		return e.Code + ": " + e.Msg
	}
	return e.Msg
}

func (e *WorkflowError) Unwrap() error {
	return e.Err
}

func newWorkflowError(code, format string, args ...any) error {
	return &WorkflowError{
		Code: code,
		Msg:  fmt.Sprintf(format, args...),
	}
}

func isWorkflowErrCode(err error, code string) bool {
	var wfErr *WorkflowError
	return errors.As(err, &wfErr) && wfErr.Code == code
}

// WorkflowTask represents a single tracked pre-loop, in-loop, or post-loop task.
type WorkflowTask struct {
	ID                  string `json:"id"`
	Title               string `json:"title"`
	Slot                string `json:"slot"`
	Domain              string `json:"domain,omitempty"`
	OwnerConfirmed      bool   `json:"owner_confirmed"`
	Status              string `json:"status"`
	Findings            int    `json:"findings"`
	SeverityTally       string `json:"severity_tally,omitempty"`
	BoundTreeHash       string `json:"bound_tree_hash,omitempty"`
	BoundHeadSHA        string `json:"bound_head_sha,omitempty"`
	VerifiedAgentID     string `json:"verified_agent_id,omitempty"`
	VerifiedLoadedSkill string `json:"verified_loaded_skill,omitempty"`
	VerifiedAt          string `json:"verified_at,omitempty"`
	Note                string `json:"note,omitempty"`
}

// RedactedCopy returns a non-mutating copy of WorkflowTask with secret redaction
// and inline control sanitization applied to all string fields.
func (t *WorkflowTask) RedactedCopy() WorkflowTask {
	if t == nil {
		return WorkflowTask{}
	}
	return WorkflowTask{
		ID:                  sanitizeSpecInline(t.ID),
		Title:               sanitizeSpecInline(t.Title),
		Slot:                sanitizeSpecInline(t.Slot),
		Domain:              sanitizeSpecInline(t.Domain),
		OwnerConfirmed:      t.OwnerConfirmed,
		Status:              sanitizeSpecInline(t.Status),
		Findings:            t.Findings,
		SeverityTally:       sanitizeSpecInline(t.SeverityTally),
		BoundTreeHash:       sanitizeSpecInline(t.BoundTreeHash),
		BoundHeadSHA:        sanitizeSpecInline(t.BoundHeadSHA),
		VerifiedAgentID:     truncateUTF8Runes(sanitizeSpecInline(t.VerifiedAgentID), maxStampFieldRunes),
		VerifiedLoadedSkill: truncateUTF8Runes(sanitizeSpecInline(t.VerifiedLoadedSkill), maxStampFieldRunes),
		VerifiedAt:          sanitizeSpecInline(t.VerifiedAt),
		Note:                truncateUTF8Runes(sanitizeSpecInline(t.Note), maxWorkflowNoteRunes),
	}
}

type workflowTaskAlias WorkflowTask

// MarshalJSON serializes WorkflowTask using SetEscapeHTML(false) and secret redaction.
func (t WorkflowTask) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(workflowTaskAlias(t.RedactedCopy()))
}

// WorkflowTransitionEntry records a single monotonic state-machine transition.
type WorkflowTransitionEntry struct {
	From              string `json:"from"`
	To                string `json:"to"`
	Event             string `json:"event"`
	Reason            string `json:"reason,omitempty"`
	HeadSHA           string `json:"head_sha,omitempty"`
	NonExemptTreeHash string `json:"non_exempt_tree_hash,omitempty"`
	Timestamp         string `json:"timestamp"`
}

// RedactedCopy returns a non-mutating copy of WorkflowTransitionEntry with
// secret redaction and inline control sanitization applied to all string fields.
func (e *WorkflowTransitionEntry) RedactedCopy() WorkflowTransitionEntry {
	if e == nil {
		return WorkflowTransitionEntry{}
	}
	return WorkflowTransitionEntry{
		From:              sanitizeSpecInline(e.From),
		To:                sanitizeSpecInline(e.To),
		Event:             sanitizeSpecInline(e.Event),
		Reason:            truncateUTF8Runes(sanitizeSpecInline(e.Reason), maxWorkflowReasonRunes),
		HeadSHA:           sanitizeSpecInline(e.HeadSHA),
		NonExemptTreeHash: sanitizeSpecInline(e.NonExemptTreeHash),
		Timestamp:         sanitizeSpecInline(e.Timestamp),
	}
}

type workflowTransitionEntryAlias WorkflowTransitionEntry

// MarshalJSON serializes WorkflowTransitionEntry using SetEscapeHTML(false) and redaction.
func (e WorkflowTransitionEntry) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(workflowTransitionEntryAlias(e.RedactedCopy()))
}

// BranchWorkflowState is the persisted external per-branch workflow state JSON.
type BranchWorkflowState struct {
	SchemaVersion          int                       `json:"schema_version"`
	RepoID                 string                    `json:"repo_id"`
	Branch                 string                    `json:"branch"`
	BaseRef                string                    `json:"base_ref,omitempty"`
	Phase                  string                    `json:"phase"`
	CommitStatus           string                    `json:"commit_status"`
	PlanMode               string                    `json:"plan_mode"`
	PlanSummary            string                    `json:"plan_summary,omitempty"`
	PlanSHA256             string                    `json:"plan_sha256,omitempty"`
	PlanConfirmed          bool                      `json:"plan_confirmed"`
	PlanConfirmPending     bool                      `json:"plan_confirm_pending"`
	Round                  int                       `json:"round"`
	ImplementationLocked   bool                      `json:"implementation_locked"`
	ArchitectRequired      bool                      `json:"architect_required"`
	ArchitectTriggerReason string                    `json:"architect_trigger_reason,omitempty"`
	RequiredSpecRevision   int                       `json:"required_spec_revision"`
	LastSpecRevision       int                       `json:"last_spec_revision"`
	BoundHeadSHA           string                    `json:"bound_head_sha,omitempty"`
	BoundNonExemptTreeHash string                    `json:"bound_non_exempt_tree_hash,omitempty"`
	BoundZeroChangeExit    bool                      `json:"bound_zero_change_exit"`
	Tasks                  []WorkflowTask            `json:"tasks"`
	History                []WorkflowTransitionEntry `json:"history"`
	CreatedAt              string                    `json:"created_at"`
	UpdatedAt              string                    `json:"updated_at"`
}

// RedactedCopy returns a deep, non-mutating copy of BranchWorkflowState with
// guaranteed non-nil slices and secret redaction across all string fields.
func (s *BranchWorkflowState) RedactedCopy() BranchWorkflowState {
	if s == nil {
		return BranchWorkflowState{
			Tasks:   []WorkflowTask{},
			History: []WorkflowTransitionEntry{},
		}
	}
	tasks := make([]WorkflowTask, len(s.Tasks))
	for i := range s.Tasks {
		tasks[i] = s.Tasks[i].RedactedCopy()
	}
	history := make([]WorkflowTransitionEntry, len(s.History))
	for i := range s.History {
		history[i] = s.History[i].RedactedCopy()
	}
	return BranchWorkflowState{
		SchemaVersion:          s.SchemaVersion,
		RepoID:                 sanitizeSpecInline(s.RepoID),
		Branch:                 sanitizeSpecInline(s.Branch),
		BaseRef:                sanitizeSpecInline(s.BaseRef),
		Phase:                  sanitizeSpecInline(s.Phase),
		CommitStatus:           sanitizeSpecInline(s.CommitStatus),
		PlanMode:               sanitizeSpecInline(s.PlanMode),
		PlanSummary:            truncateUTF8Runes(prescreens.RedactSecretsInText(s.PlanSummary), maxWorkflowPlanSummaryRunes),
		PlanSHA256:             sanitizeSpecInline(s.PlanSHA256),
		PlanConfirmed:          s.PlanConfirmed,
		PlanConfirmPending:     s.PlanConfirmPending,
		Round:                  s.Round,
		ImplementationLocked:   s.ImplementationLocked,
		ArchitectRequired:      s.ArchitectRequired,
		ArchitectTriggerReason: truncateUTF8Runes(sanitizeSpecInline(s.ArchitectTriggerReason), maxWorkflowReasonRunes),
		RequiredSpecRevision:   s.RequiredSpecRevision,
		LastSpecRevision:       s.LastSpecRevision,
		BoundHeadSHA:           sanitizeSpecInline(s.BoundHeadSHA),
		BoundNonExemptTreeHash: sanitizeSpecInline(s.BoundNonExemptTreeHash),
		BoundZeroChangeExit:    s.BoundZeroChangeExit,
		Tasks:                  tasks,
		History:                history,
		CreatedAt:              sanitizeSpecInline(s.CreatedAt),
		UpdatedAt:              sanitizeSpecInline(s.UpdatedAt),
	}
}

type branchWorkflowStateWire struct {
	SchemaVersion          int                            `json:"schema_version"`
	RepoID                 string                         `json:"repo_id"`
	Branch                 string                         `json:"branch"`
	BaseRef                string                         `json:"base_ref,omitempty"`
	Phase                  string                         `json:"phase"`
	CommitStatus           string                         `json:"commit_status"`
	PlanMode               string                         `json:"plan_mode"`
	PlanSummary            string                         `json:"plan_summary,omitempty"`
	PlanSHA256             string                         `json:"plan_sha256,omitempty"`
	PlanConfirmed          bool                           `json:"plan_confirmed"`
	PlanConfirmPending     bool                           `json:"plan_confirm_pending"`
	Round                  int                            `json:"round"`
	ImplementationLocked   bool                           `json:"implementation_locked"`
	ArchitectRequired      bool                           `json:"architect_required"`
	ArchitectTriggerReason string                         `json:"architect_trigger_reason,omitempty"`
	RequiredSpecRevision   int                            `json:"required_spec_revision"`
	LastSpecRevision       int                            `json:"last_spec_revision"`
	BoundHeadSHA           string                         `json:"bound_head_sha,omitempty"`
	BoundNonExemptTreeHash string                         `json:"bound_non_exempt_tree_hash,omitempty"`
	BoundZeroChangeExit    bool                           `json:"bound_zero_change_exit"`
	Tasks                  []workflowTaskAlias            `json:"tasks"`
	History                []workflowTransitionEntryAlias `json:"history"`
	CreatedAt              string                         `json:"created_at"`
	UpdatedAt              string                         `json:"updated_at"`
}

func toBranchWorkflowStateWire(s BranchWorkflowState) branchWorkflowStateWire {
	tasks := make([]workflowTaskAlias, len(s.Tasks))
	for i := range s.Tasks {
		tasks[i] = workflowTaskAlias(s.Tasks[i])
	}
	history := make([]workflowTransitionEntryAlias, len(s.History))
	for i := range s.History {
		history[i] = workflowTransitionEntryAlias(s.History[i])
	}
	return branchWorkflowStateWire{
		SchemaVersion:          s.SchemaVersion,
		RepoID:                 s.RepoID,
		Branch:                 s.Branch,
		BaseRef:                s.BaseRef,
		Phase:                  s.Phase,
		CommitStatus:           s.CommitStatus,
		PlanMode:               s.PlanMode,
		PlanSummary:            s.PlanSummary,
		PlanSHA256:             s.PlanSHA256,
		PlanConfirmed:          s.PlanConfirmed,
		PlanConfirmPending:     s.PlanConfirmPending,
		Round:                  s.Round,
		ImplementationLocked:   s.ImplementationLocked,
		ArchitectRequired:      s.ArchitectRequired,
		ArchitectTriggerReason: s.ArchitectTriggerReason,
		RequiredSpecRevision:   s.RequiredSpecRevision,
		LastSpecRevision:       s.LastSpecRevision,
		BoundHeadSHA:           s.BoundHeadSHA,
		BoundNonExemptTreeHash: s.BoundNonExemptTreeHash,
		BoundZeroChangeExit:    s.BoundZeroChangeExit,
		Tasks:                  tasks,
		History:                history,
		CreatedAt:              s.CreatedAt,
		UpdatedAt:              s.UpdatedAt,
	}
}

// MarshalJSON serializes BranchWorkflowState using SetEscapeHTML(false),
// guaranteed non-nil slices, and single-pass secret redaction.
func (s BranchWorkflowState) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(toBranchWorkflowStateWire(s.RedactedCopy()))
}

// PreResolvedWorkflowGit carries already-resolved live Git metadata so callers
// (e.g., hooks compact-reminder) skip redundant git subprocesses.
type PreResolvedWorkflowGit struct {
	HeadSHA           string
	NonExemptTreeHash string
	ZeroChangeExit    bool
	BaseRef           string
}

// WorkflowArchitectTriggerEvidence summarizes active sweep receipt evidence used
// to evaluate deterministic S7A -> S7B Architect escalation triggers and S7A -> S4
// triage stamp presence.
type WorkflowArchitectTriggerEvidence struct {
	ReceiptFound          bool
	HasTriageStamp        bool
	TriageFindings        int
	TriageArchitectFlag   bool
	SecurityCritical      int
	SecurityHigh          int
	DistinctFailingPasses int
	HasNonCleanFindings   bool
}

// WorkflowTransitionContext supplies live git, receipt, and verification context
// to ValidateWorkflowTransition for deterministic all-edges enforcement.
type WorkflowTransitionContext struct {
	Event                  string
	Reason                 string
	ArchitectRequired      bool
	LiveHeadSHA            string
	LiveTreeHash           string
	LiveZeroChangeExit     bool
	LiveHasCommit          bool
	LiveGitDrifted         bool
	ReceiptEvidence        WorkflowArchitectTriggerEvidence
	FixVerifyChecked       bool
	FixVerifyOK            bool
	FixVerifyDetail        string
	DeliveryReceiptChecked bool
	DeliveryReceiptOK      bool
	DeliveryReceiptDetail  string
}

// WorkflowOptions carries shared options for workflow store operations.
type WorkflowOptions struct {
	Branch                   string                  `json:"branch,omitempty"`
	BaseRef                  string                  `json:"base_ref,omitempty"`
	HomeDir                  string                  `json:"home_dir,omitempty"`
	Config                   *config.Config          `json:"-"`
	Env                      map[string]string       `json:"-"`
	Platform                 string                  `json:"-"`
	Now                      func() time.Time        `json:"-"`
	DryRun                   bool                    `json:"dry_run,omitempty"`
	SubagentSpawnHooksActive *bool                   `json:"-"`
	PreResolvedLiveGit       *PreResolvedWorkflowGit `json:"-"`
}

// RedactedCopy returns a non-mutating copy of WorkflowOptions with secret redaction.
func (o *WorkflowOptions) RedactedCopy() WorkflowOptions {
	if o == nil {
		return WorkflowOptions{}
	}
	return WorkflowOptions{
		Branch:                   sanitizeSpecInline(o.Branch),
		BaseRef:                  sanitizeSpecInline(o.BaseRef),
		HomeDir:                  sanitizeSpecInline(o.HomeDir),
		Config:                   o.Config,
		Env:                      o.Env,
		Platform:                 o.Platform,
		Now:                      o.Now,
		DryRun:                   o.DryRun,
		SubagentSpawnHooksActive: o.SubagentSpawnHooksActive,
		PreResolvedLiveGit:       o.PreResolvedLiveGit,
	}
}

// MarshalJSON serializes WorkflowOptions using SetEscapeHTML(false) and secret redaction.
func (o WorkflowOptions) MarshalJSON() ([]byte, error) {
	type workflowOptionsAlias WorkflowOptions
	return prescreens.MarshalJSONNoEscape(workflowOptionsAlias(o.RedactedCopy()))
}

// InitWorkflowOptions configures InitBranchWorkflow.
type InitWorkflowOptions struct {
	WorkflowOptions
	PlanMode    string
	PlanSummary string
	Tasks       []WorkflowTask
}

// SetPlanOptions configures SetBranchWorkflowPlan.
type SetPlanOptions struct {
	WorkflowOptions
	PlanMode    string
	PlanSummary string
}

// ConfirmPlanOptions configures ConfirmBranchWorkflowPlan.
type ConfirmPlanOptions struct {
	WorkflowOptions
	OwnerApproved bool
	Note          string
}

// AdvanceWorkflowOptions configures AdvanceBranchWorkflow.
type AdvanceWorkflowOptions struct {
	WorkflowOptions
	ToPhase                string
	Event                  string
	Reason                 string
	ArchitectRequired      bool
	ArchitectTriggerReason string
}

// AddTaskOptions configures AddWorkflowTask.
type AddTaskOptions struct {
	WorkflowOptions
	Task WorkflowTask
}

// RecordTaskOptions configures RecordWorkflowTask.
type RecordTaskOptions struct {
	WorkflowOptions
	TaskID        string
	Status        string
	Findings      int
	SeverityTally string
	AgentID       string
	LoadedSkill   string
	Note          string
}

// RemoveTaskOptions configures RemoveWorkflowTask.
type RemoveTaskOptions struct {
	WorkflowOptions
	TaskID string
	Reason string
}

// ResetWorkflowOptions configures ResetBranchWorkflow.
type ResetWorkflowOptions struct {
	WorkflowOptions
	Reason string
}

// WorkflowPhaseStatus describes a phase's policy metadata and next required action.
type WorkflowPhaseStatus struct {
	Phase            string   `json:"phase"`
	Label            string   `json:"label"`
	CommitStatus     string   `json:"commit_status"`
	AllowedActions   []string `json:"allowed_actions"`
	ForbiddenActions []string `json:"forbidden_actions"`
	NextRequiredStep string   `json:"next_required_step"`
}

// RedactedCopy returns a deep, non-mutating copy of WorkflowPhaseStatus.
func (p *WorkflowPhaseStatus) RedactedCopy() WorkflowPhaseStatus {
	if p == nil {
		return WorkflowPhaseStatus{
			AllowedActions:   []string{},
			ForbiddenActions: []string{},
		}
	}
	return WorkflowPhaseStatus{
		Phase:            sanitizeSpecInline(p.Phase),
		Label:            sanitizeSpecInline(p.Label),
		CommitStatus:     sanitizeSpecInline(p.CommitStatus),
		AllowedActions:   sanitizeSpecInlineSlice(p.AllowedActions),
		ForbiddenActions: sanitizeSpecInlineSlice(p.ForbiddenActions),
		NextRequiredStep: sanitizeSpecInline(p.NextRequiredStep),
	}
}

// MarshalJSON serializes WorkflowPhaseStatus using SetEscapeHTML(false) and redaction.
func (p WorkflowPhaseStatus) MarshalJSON() ([]byte, error) {
	type workflowPhaseStatusAlias WorkflowPhaseStatus
	return prescreens.MarshalJSONNoEscape(workflowPhaseStatusAlias(p.RedactedCopy()))
}

// WorkflowStatusResult is the structured result returned by ReadBranchWorkflow.
type WorkflowStatusResult struct {
	OK                bool                  `json:"ok"`
	Mode              string                `json:"mode"`
	Exists            bool                  `json:"exists"`
	Branch            string                `json:"branch"`
	BranchKey         string                `json:"branch_key,omitempty"`
	WorkflowPath      string                `json:"workflow_path,omitempty"`
	DriftDetected     bool                  `json:"drift_detected"`
	DriftReason       string                `json:"drift_reason,omitempty"`
	NextRequiredStep  string                `json:"next_required_step"`
	EffectiveWorkflow config.WorkflowConfig `json:"effective_workflow"`
	State             *BranchWorkflowState  `json:"state,omitempty"`
	Warnings          []string              `json:"warnings"`
}

// RedactedCopy returns a deep, non-mutating copy of WorkflowStatusResult.
func (r *WorkflowStatusResult) RedactedCopy() WorkflowStatusResult {
	if r == nil {
		return WorkflowStatusResult{
			Warnings: []string{},
		}
	}
	var stateCopy *BranchWorkflowState
	if r.State != nil {
		sc := r.State.RedactedCopy()
		stateCopy = &sc
	}
	return WorkflowStatusResult{
		OK:                r.OK,
		Mode:              sanitizeSpecInline(r.Mode),
		Exists:            r.Exists,
		Branch:            sanitizeSpecInline(r.Branch),
		BranchKey:         sanitizeSpecInline(r.BranchKey),
		WorkflowPath:      sanitizeSpecInline(r.WorkflowPath),
		DriftDetected:     r.DriftDetected,
		DriftReason:       sanitizeSpecInline(r.DriftReason),
		NextRequiredStep:  sanitizeSpecInline(r.NextRequiredStep),
		EffectiveWorkflow: r.EffectiveWorkflow.RedactedCopy(),
		State:             stateCopy,
		Warnings:          sanitizeSpecInlineSlice(r.Warnings),
	}
}

// MarshalJSON serializes WorkflowStatusResult using SetEscapeHTML(false),
// guaranteed non-nil slices, and single-pass secret redaction.
func (r WorkflowStatusResult) MarshalJSON() ([]byte, error) {
	rc := r.RedactedCopy()
	var stateWire *branchWorkflowStateWire
	if rc.State != nil {
		sw := toBranchWorkflowStateWire(*rc.State)
		stateWire = &sw
	}
	wire := struct {
		OK                bool                     `json:"ok"`
		Mode              string                   `json:"mode"`
		Exists            bool                     `json:"exists"`
		Branch            string                   `json:"branch"`
		BranchKey         string                   `json:"branch_key,omitempty"`
		WorkflowPath      string                   `json:"workflow_path,omitempty"`
		DriftDetected     bool                     `json:"drift_detected"`
		DriftReason       string                   `json:"drift_reason,omitempty"`
		NextRequiredStep  string                   `json:"next_required_step"`
		EffectiveWorkflow config.WorkflowConfig    `json:"effective_workflow"`
		State             *branchWorkflowStateWire `json:"state,omitempty"`
		Warnings          []string                 `json:"warnings"`
	}{
		OK:                rc.OK,
		Mode:              rc.Mode,
		Exists:            rc.Exists,
		Branch:            rc.Branch,
		BranchKey:         rc.BranchKey,
		WorkflowPath:      rc.WorkflowPath,
		DriftDetected:     rc.DriftDetected,
		DriftReason:       rc.DriftReason,
		NextRequiredStep:  rc.NextRequiredStep,
		EffectiveWorkflow: rc.EffectiveWorkflow,
		State:             stateWire,
		Warnings:          rc.Warnings,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// WorkflowMutationResult is the structured result returned by mutating workflow operations.
type WorkflowMutationResult struct {
	OK               bool                 `json:"ok"`
	Mode             string               `json:"mode"`
	DryRun           bool                 `json:"dry_run"`
	Branch           string               `json:"branch"`
	BranchKey        string               `json:"branch_key,omitempty"`
	WorkflowPath     string               `json:"workflow_path,omitempty"`
	DriftDetected    bool                 `json:"drift_detected"`
	DriftReason      string               `json:"drift_reason,omitempty"`
	NextRequiredStep string               `json:"next_required_step"`
	State            *BranchWorkflowState `json:"state,omitempty"`
	Warnings         []string             `json:"warnings"`
}

// RedactedCopy returns a deep, non-mutating copy of WorkflowMutationResult.
func (r *WorkflowMutationResult) RedactedCopy() WorkflowMutationResult {
	if r == nil {
		return WorkflowMutationResult{
			Warnings: []string{},
		}
	}
	var stateCopy *BranchWorkflowState
	if r.State != nil {
		sc := r.State.RedactedCopy()
		stateCopy = &sc
	}
	return WorkflowMutationResult{
		OK:               r.OK,
		Mode:             sanitizeSpecInline(r.Mode),
		DryRun:           r.DryRun,
		Branch:           sanitizeSpecInline(r.Branch),
		BranchKey:        sanitizeSpecInline(r.BranchKey),
		WorkflowPath:     sanitizeSpecInline(r.WorkflowPath),
		DriftDetected:    r.DriftDetected,
		DriftReason:      sanitizeSpecInline(r.DriftReason),
		NextRequiredStep: sanitizeSpecInline(r.NextRequiredStep),
		State:            stateCopy,
		Warnings:         sanitizeSpecInlineSlice(r.Warnings),
	}
}

// MarshalJSON serializes WorkflowMutationResult using SetEscapeHTML(false),
// guaranteed non-nil slices, and single-pass secret redaction.
func (r WorkflowMutationResult) MarshalJSON() ([]byte, error) {
	rc := r.RedactedCopy()
	var stateWire *branchWorkflowStateWire
	if rc.State != nil {
		sw := toBranchWorkflowStateWire(*rc.State)
		stateWire = &sw
	}
	wire := struct {
		OK               bool                     `json:"ok"`
		Mode             string                   `json:"mode"`
		DryRun           bool                     `json:"dry_run"`
		Branch           string                   `json:"branch"`
		BranchKey        string                   `json:"branch_key,omitempty"`
		WorkflowPath     string                   `json:"workflow_path,omitempty"`
		DriftDetected    bool                     `json:"drift_detected"`
		DriftReason      string                   `json:"drift_reason,omitempty"`
		NextRequiredStep string                   `json:"next_required_step"`
		State            *branchWorkflowStateWire `json:"state,omitempty"`
		Warnings         []string                 `json:"warnings"`
	}{
		OK:               rc.OK,
		Mode:             rc.Mode,
		DryRun:           rc.DryRun,
		Branch:           rc.Branch,
		BranchKey:        rc.BranchKey,
		WorkflowPath:     rc.WorkflowPath,
		DriftDetected:    rc.DriftDetected,
		DriftReason:      rc.DriftReason,
		NextRequiredStep: rc.NextRequiredStep,
		State:            stateWire,
		Warnings:         rc.Warnings,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

func cutWorkflowRefPrefix(ref, prefix string, caseInsensitive bool) (string, bool) {
	if len(ref) < len(prefix) {
		return ref, false
	}
	head := ref[:len(prefix)]
	if (caseInsensitive && strings.EqualFold(head, prefix)) || head == prefix {
		return ref[len(prefix):], true
	}
	return ref, false
}

func bareWorkflowBranchName(ref string, caseInsensitive bool) string {
	if b, ok := cutWorkflowRefPrefix(ref, "refs/heads/", caseInsensitive); ok {
		return b
	}
	if rem, ok := cutWorkflowRefPrefix(ref, "refs/remotes/", caseInsensitive); ok {
		if _, b, hasSlash := strings.Cut(rem, "/"); hasSlash {
			return b
		}
	}
	return ref
}

// ValidateWorkflowBaseRef validates a workflow or delivery base ref, rejecting
// invalid git refs, HEAD/@ aliases and revspecs, raw commit OIDs, explicit
// non-branch ref namespaces, and case-aware self-referential matches against
// currentBranch (while preserving empty baseRef and origin/HEAD).
func ValidateWorkflowBaseRef(baseRef, currentBranch, platform string) error {
	b := strings.TrimSpace(baseRef)
	if b == "" {
		return nil
	}
	if err := gitutil.ValidateGitRef(b); err != nil {
		return wrapReceiptError(err, "invalid base_ref: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	if strings.EqualFold(b, "HEAD") || strings.HasPrefix(b, "@") ||
		strings.ContainsAny(b, "~^:") || strings.Contains(b, "@{") || strings.Contains(b, "..") {
		return newReceiptError(
			"invalid base_ref %q: HEAD and @ aliases or revspecs cannot be used as base ref",
			prescreens.RedactSecretsInText(b),
		)
	}
	if oidHexRE.MatchString(b) {
		return newReceiptError(
			"invalid base_ref %q: raw commit OID cannot be used as base ref",
			prescreens.RedactSecretsInText(b),
		)
	}
	goos := strings.ToLower(strings.TrimSpace(platform))
	if goos == "" {
		goos = runtime.GOOS
	}
	caseInsensitive := goos == "darwin" || goos == "windows"
	if _, isRefs := cutWorkflowRefPrefix(b, "refs/", caseInsensitive); isRefs {
		_, isHeads := cutWorkflowRefPrefix(b, "refs/heads/", caseInsensitive)
		_, isRemotes := cutWorkflowRefPrefix(b, "refs/remotes/", caseInsensitive)
		if !isHeads && !isRemotes {
			return newReceiptError(
				"invalid base_ref %q: non-branch ref namespace cannot be used as base ref (expected refs/heads/* or refs/remotes/*)",
				prescreens.RedactSecretsInText(b),
			)
		}
	}
	bareBase := bareWorkflowBranchName(b, caseInsensitive)
	bareCur := bareWorkflowBranchName(strings.TrimSpace(currentBranch), caseInsensitive)
	if bareCur != "" && isDefaultBranchName(bareBase, bareCur, goos) {
		return newReceiptError(
			"invalid base_ref %q: base ref cannot match current branch %q",
			prescreens.RedactSecretsInText(b),
			prescreens.RedactSecretsInText(currentBranch),
		)
	}
	return nil
}

// ValidateWorkflowBaseRefInGit verifies baseRef statically and against live Git
// in gitTop, mirroring internal/hooks/git_run.go validateExplicitBaseBranch:
// resolves symbolic full name (with refs/remotes/origin/<baseRef> fallback for
// bare names), enforces refs/heads/* or refs/remotes/* branch namespaces,
// verifies commit resolvability, normalizes symrefs, and rejects case-aware
// resolution to currentBranch.
func ValidateWorkflowBaseRefInGit(ctx context.Context, gitTop, baseRef, currentBranch, platform string) error {
	return validateWorkflowBaseRefInGit(ctx, gitTop, baseRef, currentBranch, platform, false)
}

func validateWorkflowBaseRefInGit(ctx context.Context, gitTop, baseRef, currentBranch, platform string, skipCurrentBranchAutoDetect bool) error {
	b := strings.TrimSpace(baseRef)
	if b == "" {
		return nil
	}
	if err := ValidateWorkflowBaseRef(b, currentBranch, platform); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	resolvedRef := b
	symRes, symErr := gitutil.RunGit(ctx, gitTop, "rev-parse", "--symbolic-full-name", "--verify", "--quiet", b)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if symRes.ExitCode < 0 || errors.Is(symErr, exec.ErrNotFound) || errors.Is(symErr, gitutil.ErrOutputTooLarge) {
		return wrapReceiptError(
			symErr,
			"invalid base_ref %q: %s",
			prescreens.RedactSecretsInText(b),
			gitutil.FormatGitErrDetail(symErr, symRes.Stderr),
		)
	}
	symFull := strings.TrimSpace(symRes.Stdout)
	if (symErr != nil || symFull == "") && !strings.Contains(b, "/") {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		cand := "refs/remotes/origin/" + b
		if gitutil.ValidateGitRef(cand) == nil {
			fbRes, fbErr := gitutil.RunGit(ctx, gitTop, "rev-parse", "--symbolic-full-name", "--verify", "--quiet", cand)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if fbRes.ExitCode < 0 || errors.Is(fbErr, exec.ErrNotFound) || errors.Is(fbErr, gitutil.ErrOutputTooLarge) {
				return wrapReceiptError(
					fbErr,
					"invalid base_ref %q: %s",
					prescreens.RedactSecretsInText(b),
					gitutil.FormatGitErrDetail(fbErr, fbRes.Stderr),
				)
			}
			fbSym := strings.TrimSpace(fbRes.Stdout)
			if fbErr == nil && fbSym != "" {
				resolvedRef = cand
				symFull = fbSym
				symErr = nil
			}
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if symErr != nil || symFull == "" {
		return newReceiptError(
			"invalid base_ref %q: unable to resolve base ref to a branch ref",
			prescreens.RedactSecretsInText(b),
		)
	}
	if !strings.HasPrefix(symFull, "refs/heads/") && !strings.HasPrefix(symFull, "refs/remotes/") {
		return newReceiptError(
			"invalid base_ref %q: resolved to non-branch ref %q (expected refs/heads/* or refs/remotes/*)",
			prescreens.RedactSecretsInText(b),
			prescreens.RedactSecretsInText(symFull),
		)
	}
	if commitRes, commitErr := gitutil.RunGit(ctx, gitTop, "rev-parse", "--verify", "--quiet", resolvedRef+"^{commit}"); commitErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if commitRes.ExitCode < 0 || errors.Is(commitErr, exec.ErrNotFound) || errors.Is(commitErr, gitutil.ErrOutputTooLarge) {
			return wrapReceiptError(
				commitErr,
				"invalid base_ref %q: %s",
				prescreens.RedactSecretsInText(b),
				gitutil.FormatGitErrDetail(commitErr, commitRes.Stderr),
			)
		}
		return wrapReceiptError(
			commitErr,
			"invalid base_ref %q: %s",
			prescreens.RedactSecretsInText(b),
			gitutil.FormatGitErrDetail(commitErr, commitRes.Stderr),
		)
	}
	normBranch, normErr := gitutil.NormalizeBaseBranchName(ctx, gitTop, resolvedRef)
	normBranch = strings.TrimSpace(normBranch)
	if normErr != nil || normBranch == "" || strings.EqualFold(normBranch, "HEAD") {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return newReceiptError(
			"invalid base_ref %q: unable to normalize base ref to a branch name",
			prescreens.RedactSecretsInText(b),
		)
	}
	cur := strings.TrimSpace(currentBranch)
	if cur == "" && !skipCurrentBranchAutoDetect {
		detected, curErr := gitutil.CurrentBranch(ctx, gitTop)
		if curErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if errors.Is(curErr, exec.ErrNotFound) || errors.Is(curErr, gitutil.ErrOutputTooLarge) {
				return wrapReceiptError(
					curErr,
					"unable to determine current branch for base_ref validation: %s",
					prescreens.RedactSecretsInText(curErr.Error()),
				)
			}
			headRes, headErr := gitutil.RunGit(ctx, gitTop, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
			if headErr != nil {
				if ctx.Err() != nil || headRes.ExitCode < 0 || errors.Is(headErr, exec.ErrNotFound) || errors.Is(headErr, gitutil.ErrOutputTooLarge) {
					return wrapReceiptError(
						headErr,
						"unable to inspect HEAD for base_ref validation: %s",
						prescreens.RedactSecretsInText(headErr.Error()),
					)
				}
				// Unborn HEAD: leave cur empty.
			} else {
				return wrapReceiptError(
					curErr,
					"unable to determine current branch for base_ref validation: %s",
					prescreens.RedactSecretsInText(curErr.Error()),
				)
			}
		} else {
			d := strings.TrimSpace(detected)
			if d != "" && !strings.EqualFold(d, "HEAD") {
				cur = d
			}
		}
	}
	goos := strings.ToLower(strings.TrimSpace(platform))
	if goos == "" {
		goos = runtime.GOOS
	}
	caseInsensitive := goos == "darwin" || goos == "windows"
	bareCur := bareWorkflowBranchName(cur, caseInsensitive)
	if bareCur != "" && !strings.EqualFold(bareCur, "HEAD") && isDefaultBranchName(normBranch, bareCur, goos) {
		return newReceiptError(
			"invalid base_ref %q: base ref resolves to current branch %q",
			prescreens.RedactSecretsInText(b),
			prescreens.RedactSecretsInText(bareCur),
		)
	}
	return nil
}

// ValidateBranchWorkflowState validates schema version, enum fields, and
// structural bounds on a decoded BranchWorkflowState (fail-closed).
func ValidateBranchWorkflowState(state *BranchWorkflowState) error {
	if state == nil {
		return newReceiptError("branch workflow state must not be nil")
	}
	if state.SchemaVersion != WorkflowSchemaVersion {
		return newReceiptError("unsupported branch workflow schema_version %d", state.SchemaVersion)
	}
	if strings.TrimSpace(state.BaseRef) != "" {
		if err := ValidateWorkflowBaseRef(state.BaseRef, state.Branch, ""); err != nil {
			return newReceiptError("corrupt branch workflow base_ref: %s", prescreens.RedactSecretsInText(err.Error()))
		}
	}
	if !validWorkflowPhaseSet[state.Phase] {
		return newReceiptError("corrupt branch workflow phase %q", prescreens.RedactSecretsInText(state.Phase))
	}
	if !validWorkflowCommitStatusSet[state.CommitStatus] {
		return newReceiptError("corrupt branch workflow commit_status %q", prescreens.RedactSecretsInText(state.CommitStatus))
	}
	planMode := strings.ToLower(strings.TrimSpace(state.PlanMode))
	if planMode != PlanModeDetailed && planMode != PlanModeDiscovery {
		return newReceiptError("corrupt branch workflow plan_mode %q", prescreens.RedactSecretsInText(state.PlanMode))
	}
	if state.Round < 0 {
		return newReceiptError("corrupt branch workflow round %d (must be >= 0)", state.Round)
	}
	if state.RequiredSpecRevision < 0 {
		return newReceiptError("corrupt branch workflow required_spec_revision %d (must be >= 0)", state.RequiredSpecRevision)
	}
	if state.LastSpecRevision < 0 {
		return newReceiptError("corrupt branch workflow last_spec_revision %d (must be >= 0)", state.LastSpecRevision)
	}
	if len(state.Tasks) > MaxWorkflowTasks {
		return newReceiptError("corrupt branch workflow task count %d exceeds maximum of %d", len(state.Tasks), MaxWorkflowTasks)
	}
	if len(state.History) > MaxWorkflowHistory {
		return newReceiptError("corrupt branch workflow history count %d exceeds maximum of %d", len(state.History), MaxWorkflowHistory)
	}
	seenIDs := make(map[string]bool, len(state.Tasks))
	for i, t := range state.Tasks {
		id := strings.ToLower(strings.TrimSpace(t.ID))
		if id == "" || !workflowTaskIDRE.MatchString(id) || len(id) > maxWorkflowTaskIDLen {
			return newReceiptError("corrupt branch workflow tasks[%d].id %q", i, sanitizeSpecInline(t.ID))
		}
		if seenIDs[id] {
			return newReceiptError("corrupt branch workflow duplicate task id %q", prescreens.RedactSecretsInText(id))
		}
		seenIDs[id] = true
		if !validWorkflowTaskSlotSet[t.Slot] {
			return newReceiptError("corrupt branch workflow tasks[%d].slot %q", i, prescreens.RedactSecretsInText(t.Slot))
		}
		if !validWorkflowTaskStatusSet[t.Status] {
			return newReceiptError("corrupt branch workflow tasks[%d].status %q", i, prescreens.RedactSecretsInText(t.Status))
		}
		if t.Findings < 0 {
			return newReceiptError("corrupt branch workflow tasks[%d].findings %d (must be >= 0)", i, t.Findings)
		}
		if tally := strings.TrimSpace(t.SeverityTally); tally != "" {
			if _, _, _, _, ok := parseSeverityTally(tally); !ok {
				return newReceiptError("corrupt branch workflow tasks[%d].severity_tally %q", i, prescreens.RedactSecretsInText(t.SeverityTally))
			}
		}
	}
	for i, h := range state.History {
		if !validWorkflowPhaseSet[h.From] {
			return newReceiptError("corrupt branch workflow history[%d].from %q", i, prescreens.RedactSecretsInText(h.From))
		}
		if !validWorkflowPhaseSet[h.To] {
			return newReceiptError("corrupt branch workflow history[%d].to %q", i, prescreens.RedactSecretsInText(h.To))
		}
	}
	return nil
}

func validatePlanMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		mode = PlanModeDetailed
	}
	if mode != PlanModeDetailed && mode != PlanModeDiscovery {
		return "", newReceiptError("invalid plan mode %q (expected %q or %q)", prescreens.RedactSecretsInText(raw), prescreens.RedactSecretsInText(PlanModeDetailed), prescreens.RedactSecretsInText(PlanModeDiscovery))
	}
	return mode, nil
}

func sanitizePlanSummary(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > maxWorkflowPlanSummaryRunes {
		return "", "", newReceiptError("plan summary exceeds maximum length of %d characters", maxWorkflowPlanSummaryRunes)
	}
	redacted := prescreens.RedactSecretsInText(trimmed)
	if redacted == "" {
		return "", "", nil
	}
	sum := sha256.Sum256([]byte(redacted))
	return redacted, hex.EncodeToString(sum[:]), nil
}

func validateWorkflowTaskInput(t WorkflowTask) (WorkflowTask, error) {
	id := strings.ToLower(strings.TrimSpace(t.ID))
	if !workflowTaskIDRE.MatchString(id) || len(id) > maxWorkflowTaskIDLen {
		return WorkflowTask{}, newReceiptError("invalid task id %q (expected lowercase alphanumeric, '.', '_', '-' starting with alphanumeric, max %d chars)", sanitizeSpecInline(t.ID), maxWorkflowTaskIDLen)
	}
	slot := strings.ToLower(strings.TrimSpace(t.Slot))
	if !validWorkflowTaskSlotSet[slot] {
		return WorkflowTask{}, newWorkflowError(ErrCodeWorkflowTransitionDenied, "invalid task slot %q (expected one of %s)", sanitizeSpecInline(t.Slot), strings.Join(ValidWorkflowTaskSlots, ", "))
	}
	title := truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(t.Title)), maxWorkflowTitleRunes)
	if title == "" {
		return WorkflowTask{}, newReceiptError("task %q requires a non-empty title", prescreens.RedactSecretsInText(id))
	}
	domain := strings.ToLower(strings.TrimSpace(t.Domain))
	if domain != "" {
		cleanDomain, derr := config.ValidateDomainSlugSyntax(domain)
		if derr != nil {
			return WorkflowTask{}, wrapReceiptError(derr, "invalid task %q domain: %s", prescreens.RedactSecretsInText(id), prescreens.RedactSecretsInText(derr.Error()))
		}
		domain = cleanDomain
	}
	return WorkflowTask{
		ID:             id,
		Title:          title,
		Slot:           slot,
		Domain:         domain,
		OwnerConfirmed: false,
		Status:         TaskStatusPending,
		Note:           truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(t.Note)), maxWorkflowNoteRunes),
	}, nil
}

func hasPendingSlotTasks(tasks []WorkflowTask, slot string) bool {
	for _, t := range tasks {
		if t.Slot == slot && t.Status != TaskStatusClean {
			return true
		}
	}
	return false
}

func allSlotTasksClean(tasks []WorkflowTask, slot string) bool {
	for _, t := range tasks {
		if t.Slot == slot && t.Status != TaskStatusClean {
			return false
		}
	}
	return true
}

func hasAnySlotTask(tasks []WorkflowTask, slot string) bool {
	for _, t := range tasks {
		if t.Slot == slot {
			return true
		}
	}
	return false
}

func hasFailedInLoopTask(tasks []WorkflowTask) bool {
	for _, t := range tasks {
		if t.Slot == TaskSlotInLoop && t.Status == TaskStatusFailed {
			return true
		}
	}
	return false
}

func allInLoopTasksCleanForTree(tasks []WorkflowTask, treeHash string, hasCommit bool) bool {
	cleanLive := strings.TrimSpace(treeHash)
	for _, t := range tasks {
		if t.Slot != TaskSlotInLoop {
			continue
		}
		if t.Status != TaskStatusClean {
			return false
		}
		if hasCommit && (cleanLive == "" || strings.TrimSpace(t.BoundTreeHash) == "") {
			return false
		}
		if cleanLive != "" && strings.TrimSpace(t.BoundTreeHash) != cleanLive {
			return false
		}
	}
	return true
}

// resetStaleInLoopTasks resets stale in_loop tasks whose BoundTreeHash does not
// match liveTreeHash to pending. Failed tasks stay locked when resetFailed is
// false (Defense #1 across S7A/S7B/S4) and reset only when resetFailed is true
// (S6 -> S7 fresh tree verification).
func resetStaleInLoopTasks(tasks []WorkflowTask, liveTreeHash string, resetFailed bool) {
	cleanLive := strings.TrimSpace(liveTreeHash)
	if cleanLive == "" {
		return
	}
	for i := range tasks {
		t := &tasks[i]
		if t.Slot != TaskSlotInLoop {
			continue
		}
		if t.Status != TaskStatusClean && !(resetFailed && t.Status == TaskStatusFailed) {
			continue
		}
		if strings.TrimSpace(t.BoundTreeHash) == cleanLive {
			continue
		}
		t.Status = TaskStatusPending
		t.Findings = 0
		t.SeverityTally = ""
		t.BoundTreeHash = ""
		t.BoundHeadSHA = ""
		t.VerifiedAgentID = ""
		t.VerifiedLoadedSkill = ""
		t.VerifiedAt = ""
	}
}

func nextMonotonicTimestamp(history []WorkflowTransitionEntry, now time.Time) string {
	ts := now.UTC()
	if len(history) > 0 {
		if prev, ok := parseObservedSpawnTimestamp(history[len(history)-1].Timestamp); ok && !ts.After(prev) {
			ts = prev.Add(time.Nanosecond)
		}
	}
	return ts.Format(time.RFC3339Nano)
}

func appendWorkflowHistory(s *BranchWorkflowState, from, to, event, reason, headSHA, treeHash string, now time.Time) {
	ts := nextMonotonicTimestamp(s.History, now)
	s.History = append(s.History, WorkflowTransitionEntry{
		From:              from,
		To:                to,
		Event:             sanitizeSpecInline(event),
		Reason:            truncateUTF8Runes(sanitizeSpecInline(reason), maxWorkflowReasonRunes),
		HeadSHA:           sanitizeSpecInline(headSHA),
		NonExemptTreeHash: sanitizeSpecInline(treeHash),
		Timestamp:         ts,
	})
	if len(s.History) > MaxWorkflowHistory {
		s.History = s.History[len(s.History)-MaxWorkflowHistory:]
	}
	s.UpdatedAt = ts
}

func resetPostLoopTasks(tasks []WorkflowTask) {
	for i := range tasks {
		if tasks[i].Slot != TaskSlotPostLoop {
			continue
		}
		tasks[i].Status = TaskStatusPending
		tasks[i].Findings = 0
		tasks[i].SeverityTally = ""
		tasks[i].BoundTreeHash = ""
		tasks[i].BoundHeadSHA = ""
		tasks[i].VerifiedAgentID = ""
		tasks[i].VerifiedLoadedSkill = ""
		tasks[i].VerifiedAt = ""
	}
}

// ReconcileBranchWorkflowState checks live Git (headSHA, nonExemptTreeHash,
// zeroChangeExit) against state and mutates state in memory when drift is
// detected. Returns (drifted, reason).
func ReconcileBranchWorkflowState(state *BranchWorkflowState, headSHA, treeHash string, zeroChangeExit bool, now time.Time) (bool, string) {
	if state == nil {
		return false, ""
	}
	cleanHead := strings.TrimSpace(headSHA)
	cleanTree := strings.TrimSpace(treeHash)

	if state.CommitStatus == CommitStatusSweptClean || state.CommitStatus == CommitStatusDeliverable || state.CommitStatus == CommitStatusDelivered {
		treeDrifted := state.BoundNonExemptTreeHash != "" && cleanTree != "" && cleanTree != state.BoundNonExemptTreeHash
		zeroDrifted := state.BoundNonExemptTreeHash != "" && state.BoundZeroChangeExit != zeroChangeExit
		if treeDrifted || zeroDrifted {
			reason := fmt.Sprintf(
				"live non-exempt tree hash drifted (%s -> %s); demoting %s to %s and resetting in_loop/post_loop tasks",
				shortHash(state.BoundNonExemptTreeHash),
				shortHash(cleanTree),
				state.CommitStatus,
				CommitStatusCommittedUnswept,
			)
			from := state.Phase
			state.CommitStatus = CommitStatusCommittedUnswept
			state.Phase = WorkflowPhaseS6
			state.ImplementationLocked = true
			state.BoundHeadSHA = cleanHead
			state.BoundNonExemptTreeHash = cleanTree
			state.BoundZeroChangeExit = zeroChangeExit
			for i := range state.Tasks {
				if state.Tasks[i].Slot == TaskSlotInLoop || state.Tasks[i].Slot == TaskSlotPostLoop {
					state.Tasks[i].Status = TaskStatusPending
					state.Tasks[i].Findings = 0
					state.Tasks[i].SeverityTally = ""
					state.Tasks[i].BoundTreeHash = ""
					state.Tasks[i].BoundHeadSHA = ""
					state.Tasks[i].VerifiedAgentID = ""
					state.Tasks[i].VerifiedLoadedSkill = ""
					state.Tasks[i].VerifiedAt = ""
				}
			}
			appendWorkflowHistory(state, from, WorkflowPhaseS6, "reconcile_drift", reason, cleanHead, cleanTree, now)
			return true, reason
		}
		// HEAD changed via exempt commit (e.g., docs/findings.md) or benign rebase with identical non-exempt tree hash: update headSHA cleanly.
		if cleanHead != "" && state.BoundHeadSHA != "" && cleanHead != state.BoundHeadSHA {
			state.BoundHeadSHA = cleanHead
			state.UpdatedAt = nextMonotonicTimestamp(state.History, now)
		}
		return false, ""
	}

	if state.CommitStatus == CommitStatusCommittedUnswept {
		if (cleanHead != "" && state.BoundHeadSHA != "" && cleanHead != state.BoundHeadSHA) ||
			(cleanTree != "" && state.BoundNonExemptTreeHash != "" && cleanTree != state.BoundNonExemptTreeHash) {
			reason := fmt.Sprintf(
				"live git state moved (%s -> %s); refreshed bound commit/tree metadata",
				shortHash(state.BoundHeadSHA),
				shortHash(cleanHead),
			)
			state.BoundHeadSHA = cleanHead
			state.BoundNonExemptTreeHash = cleanTree
			state.BoundZeroChangeExit = zeroChangeExit
			appendWorkflowHistory(state, state.Phase, state.Phase, "reconcile_head", reason, cleanHead, cleanTree, now)
			return true, reason
		}
	}

	// Defense #14: graceful out-of-band update when still in S0-S5.
	if cleanHead != "" && state.BoundHeadSHA == "" {
		state.BoundHeadSHA = cleanHead
	}
	return false, ""
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "(empty)"
	}
	return h
}

// DescribeWorkflowPhase returns the human-readable policy summary for state.
func DescribeWorkflowPhase(state *BranchWorkflowState, cfg *config.Config) WorkflowPhaseStatus {
	if state == nil {
		return WorkflowPhaseStatus{
			Phase:            WorkflowPhaseS0,
			Label:            workflowPhaseLabels[WorkflowPhaseS0],
			CommitStatus:     CommitStatusUncommitted,
			AllowedActions:   []string{"inspect", "skills match", "git switch -c", "workflow init"},
			ForbiddenActions: []string{"code edits", "coding spawns", "git commit"},
			NextRequiredStep: "Run 'stewardkit workflow init --mode detailed|discovery' on a feature branch.",
		}
	}
	var allowed, forbidden []string
	switch state.Phase {
	case WorkflowPhaseS1:
		allowed = []string{"research", "workflow plan", "workflow task add/remove", "workflow confirm"}
		forbidden = []string{"code edits", "coding spawns", "entering S4 in discovery mode"}
	case WorkflowPhaseS2:
		allowed = []string{"read-only subagents", "workflow task record (pre_loop)"}
		forbidden = []string{"code edits", "coding spawns", "mutating git commits"}
	case WorkflowPhaseS3:
		allowed = []string{"researcher", "architect", "spec validate/save"}
		forbidden = []string{"coding spawns/edits before spec save"}
	case WorkflowPhaseS4:
		allowed = []string{"disjoint coders", "tests", "sweep-prep --pre-commit"}
		forbidden = []string{"delivery without S6->S7", "skipping S5 on Round 2+"}
	case WorkflowPhaseS5:
		allowed = []string{"git add/stage", "sweep-prep --pre-commit", "triage", "sweep-stamp --pass fix-verify --pre-commit"}
		forbidden = []string{"code edits", "coding spawns", "git commit before S6", "post-stamp re-staging before S6"}
	case WorkflowPhaseS6:
		allowed = []string{"git add/commit checkpoint", "feature push (every-commit)"}
		forbidden = []string{"self-declaring ZeroChangeExit", "PR/default-branch merge before S7->S8->S10"}
	case WorkflowPhaseS7:
		allowed = []string{"sweep-prep --freeze", "read-only reviewers", "triage", "sweep-stamp", "sweep-verify"}
		forbidden = []string{"repo edits while frozen", "direct S7->S4 without S7A"}
	case WorkflowPhaseS7A:
		allowed = []string{"triage", "workflow advance --to S4|S7B"}
		forbidden = []string{"coding while implementation_locked=true", "skipping S7B when architect_required"}
	case WorkflowPhaseS7B:
		allowed = []string{"architect", "spec save (v2+)", "workflow confirm (if required)"}
		forbidden = []string{"coding before v2+ spec saved", "Lead self-editing spec"}
	case WorkflowPhaseS8:
		allowed = []string{"read-only audit/verification subagents", "workflow task record (in_loop)"}
		forbidden = []string{"running S8 when not SWEPT_CLEAN", "rubber-stamping stale/unspawned tasks"}
	case WorkflowPhaseS8B:
		allowed = []string{"workflow task add", "workflow task remove (unconfirmed non-failing)", "workflow advance"}
		forbidden = []string{"removing owner_confirmed or failed tasks without workflow-override"}
	case WorkflowPhaseS9:
		allowed = []string{"read-only post_loop tasks", "workflow task record (post_loop)"}
		forbidden = []string{"repo code edits", "coding spawns", "mutating git commits"}
	case WorkflowPhaseS10:
		allowed = []string{"exempt findings commit", "git push", "PR/direct-merge delivery", "CI watch"}
		forbidden = []string{"delivering un-swept tree or stale/failing S8 tasks"}
	default:
		allowed = []string{"inspect"}
		forbidden = []string{}
	}
	return WorkflowPhaseStatus{
		Phase:            state.Phase,
		Label:            workflowPhaseLabels[state.Phase],
		CommitStatus:     state.CommitStatus,
		AllowedActions:   allowed,
		ForbiddenActions: forbidden,
		NextRequiredStep: nextRequiredStepForState(state, cfg),
	}
}

func nextRequiredStepForState(state *BranchWorkflowState, cfg *config.Config) string {
	if state == nil {
		return "Run 'stewardkit workflow init --mode detailed|discovery' on a feature branch."
	}
	wf := cfg.EffectiveWorkflow()
	archHandoff := cfg.EffectiveArchitectHandoff()
	switch state.Phase {
	case WorkflowPhaseS0:
		return "Run 'stewardkit workflow init --mode detailed|discovery'."
	case WorkflowPhaseS1:
		if state.PlanMode == PlanModeDiscovery {
			if hasPendingSlotTasks(state.Tasks, TaskSlotPreLoop) && (state.PlanConfirmed || wf.PlanConfirmation == "off") {
				return "Run 'stewardkit workflow advance --to S2' to execute pre_loop tasks, then promote plan via 'stewardkit workflow plan --mode detailed'."
			}
			if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
				return "Present discovery plan to owner and run 'stewardkit workflow confirm --owner-approved'."
			}
			return "Promote plan via 'stewardkit workflow plan --mode detailed' before entering implementation."
		}
		if !state.PlanConfirmed && wf.PlanConfirmation != "off" {
			return "Present plan to owner and run 'stewardkit workflow confirm --owner-approved'."
		}
		if hasPendingSlotTasks(state.Tasks, TaskSlotPreLoop) {
			return "Run 'stewardkit workflow advance --to S2' to execute pre_loop tasks."
		}
		if archHandoff != "off" {
			return "Run 'stewardkit workflow advance --to S3' for discovery and Architect spec."
		}
		return "Run 'stewardkit workflow advance --to S4' to begin implementation."
	case WorkflowPhaseS2:
		if hasPendingSlotTasks(state.Tasks, TaskSlotPreLoop) {
			return "Complete and record all pending pre_loop tasks via 'stewardkit workflow task record'."
		}
		if state.PlanMode == PlanModeDiscovery {
			return "Return to S1 and promote plan via 'stewardkit workflow plan --mode detailed'."
		}
		if state.PlanMode == PlanModeDetailed && wf.PlanConfirmation != "off" && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return "Present detailed plan to owner and run 'stewardkit workflow confirm --owner-approved'."
		}
		if archHandoff != "off" {
			return "Run 'stewardkit workflow advance --to S3' for discovery and Architect spec."
		}
		return "Run 'stewardkit workflow advance --to S4' to begin implementation."
	case WorkflowPhaseS3:
		if state.PlanConfirmPending && wf.PlanConfirmation != "off" && state.LastSpecRevision > 0 {
			return fmt.Sprintf("Present Architect spec v%d to owner and run 'stewardkit workflow confirm --owner-approved', then 'stewardkit workflow advance --to S4'.", state.LastSpecRevision)
		}
		return "Save Architect spec via 'stewardkit spec save' (or advance to S4 if exempt)."
	case WorkflowPhaseS4:
		if state.ImplementationLocked {
			return "Implementation is locked; complete S7A/S7B or S3 before editing."
		}
		if state.Round >= 2 && wf.FixVerifyMode != "off" {
			return "Run 'stewardkit workflow advance --to S5' for pre-commit fix verification."
		}
		return "Complete changes and run 'stewardkit workflow advance --to S6' before checkpoint commit."
	case WorkflowPhaseS5:
		return "Stage explicit fix paths ('git add -- <paths>'), run 'stewardkit sweep-prep --pre-commit', independent fix-verify triage, and 'stewardkit sweep-stamp --pass fix-verify --pre-commit', then advance to S6."
	case WorkflowPhaseS6:
		if wf.SweepGate == "off" {
			return "Commit checkpoint and advance to S8 (or S9/S10 if no pending tasks) (sweep_gate=off)."
		}
		if state.BoundZeroChangeExit {
			return "Run 'stewardkit sweep-verify' (or advance S6 -> S8/S9/S10) to clear zero-change exit."
		}
		return "Commit checkpoint and run 'stewardkit workflow advance --to S7' for frozen sweep."
	case WorkflowPhaseS7:
		return "Run 'stewardkit sweep-prep --freeze', read-only reviews, triage, 'sweep-stamp', and 'sweep-verify'."
	case WorkflowPhaseS7A:
		if state.ArchitectRequired && archHandoff != "off" && wf.TriageArchitectTrigger == "auto" {
			return "Run 'stewardkit workflow advance --to S7B' for Architect spec revision."
		}
		return "Complete triage and run 'stewardkit workflow advance --to S4' (or --to S7B --architect-required)."
	case WorkflowPhaseS7B:
		if state.PlanConfirmPending && wf.PlanConfirmation != "off" && state.LastSpecRevision > 0 && state.LastSpecRevision >= state.RequiredSpecRevision {
			return fmt.Sprintf("Present Architect spec v%d to owner and run 'stewardkit workflow confirm --owner-approved', then 'stewardkit workflow advance --to S4'.", state.LastSpecRevision)
		}
		if (!state.PlanConfirmPending || wf.PlanConfirmation == "off") && state.LastSpecRevision > 0 && state.LastSpecRevision >= state.RequiredSpecRevision {
			return "Run 'stewardkit workflow advance --to S4' to resume implementation."
		}
		return fmt.Sprintf("Save Architect spec revision >= v%d via 'stewardkit spec save' (and confirm if owner check-in is required).", max(state.RequiredSpecRevision, state.LastSpecRevision+1))
	case WorkflowPhaseS8:
		if hasPendingSlotTasks(state.Tasks, TaskSlotInLoop) {
			return "Run and record all pending in_loop tasks against the live SWEPT_CLEAN tree hash."
		}
		return "Advance to S8B, S9 (if post_loop tasks exist), or S10 for delivery."
	case WorkflowPhaseS8B:
		if hasPendingSlotTasks(state.Tasks, TaskSlotInLoop) {
			return "Run 'stewardkit workflow advance --to S8' for newly added in_loop tasks."
		}
		if hasPendingSlotTasks(state.Tasks, TaskSlotPostLoop) {
			return "Run 'stewardkit workflow advance --to S9' for post_loop tasks."
		}
		return "Run 'stewardkit workflow advance --to S10' to mark tree DELIVERABLE."
	case WorkflowPhaseS9:
		if hasPendingSlotTasks(state.Tasks, TaskSlotPostLoop) {
			return "Complete and record all pending post_loop tasks."
		}
		return "Run 'stewardkit workflow advance --to S10' to mark tree DELIVERABLE."
	case WorkflowPhaseS10:
		if state.CommitStatus == CommitStatusDelivered {
			return "Branch workflow is DELIVERED."
		}
		return "Push and deliver (PR or direct-merge) the DELIVERABLE tree and verify required CI checks."
	default:
		return "Inspect status via 'stewardkit workflow status'."
	}
}

func isWorkflowStateActiveForInitGuard(state *BranchWorkflowState) bool {
	if state == nil {
		return false
	}
	if state.PlanConfirmed || state.ImplementationLocked {
		return true
	}
	if workflowPhaseRank[state.Phase] > workflowPhaseRank[WorkflowPhaseS1] {
		return true
	}
	for _, t := range state.Tasks {
		if t.OwnerConfirmed || t.Status == TaskStatusFailed {
			return true
		}
	}
	return false
}

// isBoundaryArchitectTrigger evaluates the Defense #2 automatic boundary heuristic
// when triage returns to S7A -> S4. Explicit --architect-required always takes precedence.
func isBoundaryArchitectTrigger(reason string) bool {
	lower := strings.ToLower(strings.TrimSpace(reason))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"architect",
		"spec_boundary_drift",
		"boundary drift",
		"schema change",
		"new package",
		"hard blocker",
		"hard-blocker",
		"threat model",
		"security boundary",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// EvaluateDeterministicS7ATrigger evaluates the 5-part deterministic S7A -> S7B
// Architect escalation rules. Returns (false, "") immediately when
// specialists.architect_handoff == "off" or workflow.triage_architect_trigger != "auto".
func EvaluateDeterministicS7ATrigger(
	state *BranchWorkflowState,
	ev WorkflowArchitectTriggerEvidence,
	reason string,
	explicitFlag bool,
	cfg *config.Config,
) (required bool, triggerReason string) {
	wf := cfg.EffectiveWorkflow()
	archHandoff := cfg.EffectiveArchitectHandoff()
	if archHandoff == "off" || wf.TriageArchitectTrigger != "auto" {
		return false, ""
	}
	if state != nil && state.ArchitectRequired {
		r := strings.TrimSpace(state.ArchitectTriggerReason)
		if r == "" {
			r = "persisted architect_required flag"
		}
		return true, r
	}
	if explicitFlag {
		r := strings.TrimSpace(reason)
		if r == "" {
			r = "explicit --architect-required flag"
		}
		return true, r
	}
	if ev.TriageArchitectFlag {
		return true, "triage stamp marked --architect-required"
	}
	if ev.SecurityCritical > 0 || ev.SecurityHigh > 0 {
		return true, fmt.Sprintf("security findings include critical=%d high=%d", ev.SecurityCritical, ev.SecurityHigh)
	}
	hasFindings := ev.HasNonCleanFindings || ev.TriageFindings > 0 || (state != nil && hasFailedInLoopTask(state.Tasks))
	if archHandoff == "always" && hasFindings {
		return true, "specialists.architect_handoff=always with active S7A findings"
	}
	if state != nil && state.Round >= 2 {
		return true, fmt.Sprintf("multi-round rework triggered (round=%d >= 2)", state.Round)
	}
	if ev.DistinctFailingPasses >= 2 {
		return true, fmt.Sprintf("cross-cutting findings across %d distinct review passes", ev.DistinctFailingPasses)
	}
	if ev.TriageFindings >= 5 {
		return true, fmt.Sprintf("triage recorded %d findings (>= 5 threshold)", ev.TriageFindings)
	}
	if isBoundaryArchitectTrigger(reason) {
		return true, fmt.Sprintf("boundary trigger in triage reason: %s", truncateUTF8Runes(sanitizeSpecInline(strings.TrimSpace(reason)), 120))
	}
	return false, ""
}

// ValidateWorkflowTransition validates an S0-S10 / S7A / S7B / S8B transition
// against state invariants, live git/receipt evidence, and effective config,
// without mutating state.
func ValidateWorkflowTransition(
	state *BranchWorkflowState,
	toPhase string,
	cfg *config.Config,
	tctx WorkflowTransitionContext,
) error {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return newReceiptError("workflow transitions are disabled in excluded repository (projectless.exclude_paths)")
	}
	if state == nil {
		return newWorkflowError(ErrCodeWorkflowPlanMissing, "no branch workflow exists; run 'stewardkit workflow init'")
	}
	to := strings.TrimSpace(toPhase)
	if !validWorkflowPhaseSet[to] {
		return newWorkflowError(ErrCodeWorkflowTransitionDenied, "invalid target workflow phase %q (expected one of %s)", sanitizeSpecInline(toPhase), strings.Join(ValidWorkflowPhases, ", "))
	}
	from := state.Phase
	if allowed := workflowAllowedTransitions[from]; allowed == nil || !allowed[to] {
		return newWorkflowError(ErrCodeWorkflowTransitionDenied, "transition %s -> %s is forbidden by the workflow statechart", from, to)
	}

	wf := cfg.EffectiveWorkflow()
	archHandoff := cfg.EffectiveArchitectHandoff()
	planConfirmNeeded := wf.PlanConfirmation != "off"

	switch from + "->" + to {
	case WorkflowPhaseS1 + "->" + WorkflowPhaseS1:
		// Idempotent stay in S1 (e.g., workflow plan update); never unlocks S4.
	case WorkflowPhaseS1 + "->" + WorkflowPhaseS2:
		if planConfirmNeeded && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S2 requires owner plan confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if !hasAnySlotTask(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S2 requires at least one pre_loop task")
		}
	case WorkflowPhaseS1 + "->" + WorkflowPhaseS3:
		if state.PlanMode == PlanModeDiscovery {
			return newWorkflowError(ErrCodeWorkflowDiscoveryMode, "cannot enter S3 from S1 while plan_mode=discovery; run 'stewardkit workflow plan --mode detailed'")
		}
		if planConfirmNeeded && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S3 requires owner plan confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S3 requires all pre_loop tasks to be clean")
		}
		if archHandoff == "off" {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S3 unavailable when specialists.architect_handoff=off")
		}
	case WorkflowPhaseS1 + "->" + WorkflowPhaseS4:
		if state.PlanMode == PlanModeDiscovery {
			return newWorkflowError(ErrCodeWorkflowDiscoveryMode, "cannot enter S4 while plan_mode=discovery; run 'stewardkit workflow plan --mode detailed'")
		}
		if planConfirmNeeded && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S4 requires owner plan confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S1 -> S4 requires all pre_loop tasks to be clean")
		}
		if archHandoff == "always" && state.LastSpecRevision < 1 {
			return newWorkflowError(ErrCodeWorkflowArchitectRequired, "S1 -> S4 requires saved Architect spec (>= v1) when specialists.architect_handoff=always; transition S1 -> S3 and run 'stewardkit spec save'")
		}
	case WorkflowPhaseS2 + "->" + WorkflowPhaseS1:
		// Allowed to return to S1 (e.g. discovery mode after pre_loop tasks).
	case WorkflowPhaseS2 + "->" + WorkflowPhaseS3:
		if !allSlotTasksClean(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S2 -> S3 requires all pre_loop tasks to be clean")
		}
		if state.PlanMode == PlanModeDiscovery {
			return newWorkflowError(ErrCodeWorkflowDiscoveryMode, "cannot enter S3 while plan_mode=discovery; run 'stewardkit workflow plan --mode detailed'")
		}
		if planConfirmNeeded && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S2 -> S3 requires owner plan confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if archHandoff == "off" {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S2 -> S3 unavailable when specialists.architect_handoff=off")
		}
	case WorkflowPhaseS2 + "->" + WorkflowPhaseS4:
		if !allSlotTasksClean(state.Tasks, TaskSlotPreLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S2 -> S4 requires all pre_loop tasks to be clean")
		}
		if state.PlanMode == PlanModeDiscovery {
			return newWorkflowError(ErrCodeWorkflowDiscoveryMode, "cannot enter S4 while plan_mode=discovery; run 'stewardkit workflow plan --mode detailed'")
		}
		if planConfirmNeeded && (!state.PlanConfirmed || state.PlanConfirmPending) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S2 -> S4 requires owner plan confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if archHandoff == "always" && state.LastSpecRevision < 1 {
			return newWorkflowError(ErrCodeWorkflowArchitectRequired, "S2 -> S4 requires saved Architect spec (>= v1) when specialists.architect_handoff=always; transition S2 -> S3 and run 'stewardkit spec save'")
		}
	case WorkflowPhaseS3 + "->" + WorkflowPhaseS4:
		if state.PlanMode == PlanModeDiscovery {
			return newWorkflowError(ErrCodeWorkflowDiscoveryMode, "cannot enter S4 while plan_mode=discovery; run 'stewardkit workflow plan --mode detailed'")
		}
		if state.PlanConfirmPending && planConfirmNeeded {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S3 -> S4 requires owner plan/spec confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if archHandoff == "always" && state.LastSpecRevision < 1 {
			return newWorkflowError(ErrCodeWorkflowArchitectRequired, "S3 -> S4 requires saved Architect spec (>= v1) when specialists.architect_handoff=always; run 'stewardkit spec save'")
		}
	case WorkflowPhaseS4 + "->" + WorkflowPhaseS5:
		if state.ImplementationLocked {
			return newWorkflowError(ErrCodeWorkflowImplLocked, "S4 -> S5 blocked while implementation_locked=true")
		}
	case WorkflowPhaseS4 + "->" + WorkflowPhaseS6:
		if state.ImplementationLocked {
			return newWorkflowError(ErrCodeWorkflowImplLocked, "S4 -> S6 blocked while implementation_locked=true")
		}
		if wf.FixVerifyMode == "enforce" {
			switch {
			case state.Round >= 2:
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S4 -> S6 is forbidden on Round %d when workflow.fix_verify_mode=enforce; transition S4 -> S5 first", state.Round)
			case tctx.ReceiptEvidence.HasNonCleanFindings:
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S4 -> S6 is forbidden with active non-clean receipt findings when workflow.fix_verify_mode=enforce; transition S4 -> S5 first")
			case hasFailedInLoopTask(state.Tasks):
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S4 -> S6 is forbidden with a failed in_loop task when workflow.fix_verify_mode=enforce; transition S4 -> S5 first")
			}
		}
	case WorkflowPhaseS4 + "->" + WorkflowPhaseS7B:
		if archHandoff == "off" {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S4 -> S7B unavailable when specialists.architect_handoff=off")
		}
	case WorkflowPhaseS5 + "->" + WorkflowPhaseS4:
		// Allowed when fix-verify fails; return to S4 for further fixes.
	case WorkflowPhaseS5 + "->" + WorkflowPhaseS6:
		if wf.FixVerifyMode == "enforce" && (!tctx.FixVerifyChecked || !tctx.FixVerifyOK) {
			detail := strings.TrimSpace(tctx.FixVerifyDetail)
			if detail == "" {
				detail = "missing clean --pre-commit fix-verify stamp"
			}
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S5 -> S6 blocked by pre-commit fix-verify gate: %s", sanitizeSpecInline(detail))
		}
	case WorkflowPhaseS5 + "->" + WorkflowPhaseS7B:
		if archHandoff == "off" {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S5 -> S7B unavailable when specialists.architect_handoff=off")
		}
	case WorkflowPhaseS6 + "->" + WorkflowPhaseS10:
		// ZeroChangeExit computed strictly from live Git; skipped when workflow.sweep_gate=off.
		if wf.SweepGate != "off" && !tctx.LiveZeroChangeExit {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S10 requires workflow.sweep_gate=off or live zero-change exit; transition S6 -> S7 for frozen sweep")
		}
		if hasFailedInLoopTask(state.Tasks) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S10 blocked: an in_loop task failed")
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S10 requires all in_loop tasks to be clean for the live tree hash")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S10 requires all post_loop tasks to be clean")
		}
	case WorkflowPhaseS6 + "->" + WorkflowPhaseS8:
		if wf.SweepGate != "off" && !tctx.LiveZeroChangeExit {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S8 requires workflow.sweep_gate=off or live zero-change exit; transition S6 -> S7 for frozen sweep")
		}
	case WorkflowPhaseS6 + "->" + WorkflowPhaseS9:
		if wf.SweepGate != "off" && !tctx.LiveZeroChangeExit {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S9 requires workflow.sweep_gate=off or live zero-change exit; transition S6 -> S7 for frozen sweep")
		}
		if hasFailedInLoopTask(state.Tasks) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S9 blocked: an in_loop task failed")
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S6 -> S9 requires all in_loop tasks to be clean for the live tree hash")
		}
	case WorkflowPhaseS7 + "->" + WorkflowPhaseS6,
		WorkflowPhaseS8 + "->" + WorkflowPhaseS6,
		WorkflowPhaseS8B + "->" + WorkflowPhaseS6,
		WorkflowPhaseS9 + "->" + WorkflowPhaseS6,
		WorkflowPhaseS10 + "->" + WorkflowPhaseS6:
		if !tctx.LiveGitDrifted {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "%s -> S6 requires live git drift; transition %s -> S7A to reopen", from, from)
		}
	case WorkflowPhaseS7 + "->" + WorkflowPhaseS8, WorkflowPhaseS7 + "->" + WorkflowPhaseS9, WorkflowPhaseS7 + "->" + WorkflowPhaseS10:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "cannot leave S7 to %s before sweep-verify confirms SWEPT_CLEAN", to)
		}
		if to == WorkflowPhaseS9 && !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "cannot advance S7 -> S9 while in_loop tasks are pending, failed, or stale")
		}
		if to == WorkflowPhaseS10 {
			if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "cannot advance S7 -> S10 while in_loop tasks are pending, failed, or stale")
			}
			if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
				return newWorkflowError(ErrCodeWorkflowTransitionDenied, "cannot advance S7 -> S10 while post_loop tasks are pending or failed")
			}
		}
	case WorkflowPhaseS7A + "->" + WorkflowPhaseS4:
		// Deterministic S7A -> S7B escalation check.
		if req, trigReason := EvaluateDeterministicS7ATrigger(state, tctx.ReceiptEvidence, tctx.Reason, tctx.ArchitectRequired, cfg); req {
			return newWorkflowError(
				ErrCodeWorkflowArchitectRequired,
				"S7A -> S4 blocked: architect revision is required (%s); transition S7A -> S7B and save updated Architect spec",
				sanitizeSpecInline(trigReason),
			)
		}
		// Require triage stamp when entering S7A from S7 (or unknown origin) under independent_triage=true, state_machine=enforce, and sweep_gate != off.
		if wf.IndependentTriage && wf.StateMachine == "enforce" && wf.SweepGate != "off" {
			origin := ""
			for i := len(state.History) - 1; i >= 0; i-- {
				if state.History[i].To == WorkflowPhaseS7A && state.History[i].From != WorkflowPhaseS7A {
					origin = state.History[i].From
					break
				}
			}
			if origin != WorkflowPhaseS8 && origin != WorkflowPhaseS9 && origin != WorkflowPhaseS10 && !tctx.ReceiptEvidence.HasTriageStamp {
				return newWorkflowError(
					ErrCodeWorkflowTransitionDenied,
					"S7A -> S4 requires a recorded triage stamp on the active sweep receipt under workflow.independent_triage=true; run triage and 'stewardkit sweep-stamp --pass triage'",
				)
			}
		}
	case WorkflowPhaseS7A + "->" + WorkflowPhaseS7B:
		if archHandoff == "off" {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S7A -> S7B unavailable when specialists.architect_handoff=off")
		}
	case WorkflowPhaseS7B + "->" + WorkflowPhaseS4:
		if state.PlanConfirmPending && planConfirmNeeded {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S7B -> S4 requires owner plan/spec confirmation ('stewardkit workflow confirm --owner-approved')")
		}
		if state.RequiredSpecRevision > 0 && state.LastSpecRevision < state.RequiredSpecRevision {
			return newWorkflowError(
				ErrCodeWorkflowArchitectRequired,
				"S7B -> S4 requires Architect spec revision >= v%d (current: v%d); run 'stewardkit spec save'",
				state.RequiredSpecRevision,
				state.LastSpecRevision,
			)
		}
	case WorkflowPhaseS8 + "->" + WorkflowPhaseS8B:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S8 -> S8B requires commit_status=SWEPT_CLEAN (current: %s)", state.CommitStatus)
		}
		if hasFailedInLoopTask(state.Tasks) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8 -> S8B blocked: an in_loop task failed; transition S8 -> S7A")
		}
	case WorkflowPhaseS8 + "->" + WorkflowPhaseS9:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S8 -> S9 requires commit_status=SWEPT_CLEAN (current: %s)", state.CommitStatus)
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8 -> S9 requires all in_loop tasks to be clean for the live tree hash")
		}
	case WorkflowPhaseS8 + "->" + WorkflowPhaseS10:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S8 -> S10 requires commit_status=SWEPT_CLEAN (current: %s)", state.CommitStatus)
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8 -> S10 requires all in_loop tasks to be clean for the live tree hash")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8 -> S10 requires all post_loop tasks to be clean")
		}
	case WorkflowPhaseS8B + "->" + WorkflowPhaseS9:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S8B -> S9 requires commit_status=SWEPT_CLEAN (current: %s)", state.CommitStatus)
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8B -> S9 requires all in_loop tasks to be clean for the live tree hash")
		}
	case WorkflowPhaseS8B + "->" + WorkflowPhaseS10:
		if state.CommitStatus != CommitStatusSweptClean && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S8B -> S10 requires commit_status=SWEPT_CLEAN (current: %s)", state.CommitStatus)
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8B -> S10 requires all in_loop tasks to be clean for the live tree hash")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S8B -> S10 requires all post_loop tasks to be clean")
		}
	case WorkflowPhaseS9 + "->" + WorkflowPhaseS10:
		if state.CommitStatus != CommitStatusSweptClean && state.CommitStatus != CommitStatusDeliverable && wf.SweepGate != "off" {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S9 -> S10 requires commit_status=SWEPT_CLEAN or DELIVERABLE (current: %s)", state.CommitStatus)
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S9 -> S10 requires all post_loop tasks to be clean")
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S9 -> S10 requires all in_loop tasks to be clean for the live tree hash")
		}
	case WorkflowPhaseS10 + "->" + WorkflowPhaseS10:
		if !strings.EqualFold(strings.TrimSpace(tctx.Event), "delivered") {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S10 -> S10 requires event=\"delivered\"")
		}
		if state.CommitStatus != CommitStatusDeliverable {
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S10 -> S10 (delivered) requires commit_status=DELIVERABLE (current: %s)", state.CommitStatus)
		}
		if !allInLoopTasksCleanForTree(state.Tasks, tctx.LiveTreeHash, tctx.LiveHasCommit) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S10 -> S10 (delivered) requires all in_loop tasks to be clean for the live tree hash")
		}
		if !allSlotTasksClean(state.Tasks, TaskSlotPostLoop) {
			return newWorkflowError(ErrCodeWorkflowTransitionDenied, "S10 -> S10 (delivered) requires all post_loop tasks to be clean")
		}
		if wf.SweepGate == "enforce" && !tctx.LiveZeroChangeExit && (!tctx.DeliveryReceiptChecked || !tctx.DeliveryReceiptOK) {
			detail := strings.TrimSpace(tctx.DeliveryReceiptDetail)
			if detail == "" {
				detail = "live sweep receipt verification failed"
			}
			return newWorkflowError(ErrCodeWorkflowNotSweptClean, "S10 -> S10 (delivered) blocked by live sweep receipt gate: %s", sanitizeSpecInline(detail))
		}
	}
	return nil
}

func applyWorkflowTransition(
	state *BranchWorkflowState,
	toPhase, event, reason, headSHA, treeHash string,
	zeroChangeExit, architectRequired bool,
	architectTriggerReason string,
	persistedSpecRev int,
	now time.Time,
	cfg *config.Config,
) {
	from := state.Phase
	wf := cfg.EffectiveWorkflow()
	cleanEvent := strings.TrimSpace(event)
	if cleanEvent == "" {
		cleanEvent = strings.ToLower(from + "_to_" + toPhase)
	}

	switch toPhase {
	case WorkflowPhaseS2, WorkflowPhaseS3:
		if wf.PlanConfirmation == "off" || (toPhase == WorkflowPhaseS3 && from == WorkflowPhaseS2) {
			state.PlanConfirmPending = false
		}
	case WorkflowPhaseS4:
		state.ImplementationLocked = false
		state.ArchitectRequired = false
		state.ArchitectTriggerReason = ""
		if wf.PlanConfirmation == "off" || from == WorkflowPhaseS1 || from == WorkflowPhaseS2 || from == WorkflowPhaseS3 || from == WorkflowPhaseS7B {
			state.PlanConfirmPending = false
		}
		if from == WorkflowPhaseS7A || from == WorkflowPhaseS7B {
			if state.Round < 1 {
				state.Round = 1
			}
			state.Round++
			resetPostLoopTasks(state.Tasks)
		}
		if from != WorkflowPhaseS5 {
			state.CommitStatus = CommitStatusUncommitted
		}
		resetStaleInLoopTasks(state.Tasks, treeHash, false)
	case WorkflowPhaseS6:
		if from == WorkflowPhaseS4 || from == WorkflowPhaseS5 {
			state.ImplementationLocked = true
		}
		state.BoundHeadSHA = headSHA
		state.BoundNonExemptTreeHash = treeHash
		state.BoundZeroChangeExit = zeroChangeExit
		if from == WorkflowPhaseS7 || from == WorkflowPhaseS8 || from == WorkflowPhaseS8B || from == WorkflowPhaseS9 || from == WorkflowPhaseS10 {
			state.CommitStatus = CommitStatusCommittedUnswept
		}
	case WorkflowPhaseS7:
		state.ImplementationLocked = true
		state.CommitStatus = CommitStatusCommittedUnswept
		state.BoundHeadSHA = headSHA
		state.BoundNonExemptTreeHash = treeHash
		state.BoundZeroChangeExit = zeroChangeExit
		// On S6 -> S7, reset stale clean AND failed in_loop tasks from prior trees for fresh S8 verification.
		resetStaleInLoopTasks(state.Tasks, treeHash, true)
		if from == WorkflowPhaseS6 {
			resetPostLoopTasks(state.Tasks)
		}
	case WorkflowPhaseS7A:
		state.ImplementationLocked = true
		state.CommitStatus = CommitStatusCommittedUnswept
		// Reset stale clean in_loop tasks while preserving failed tasks (Defense #1).
		resetStaleInLoopTasks(state.Tasks, treeHash, false)
		if architectRequired || (wf.TriageArchitectTrigger == "auto" && cfg.EffectiveArchitectHandoff() != "off" && isBoundaryArchitectTrigger(reason)) {
			state.ArchitectRequired = true
			if strings.TrimSpace(architectTriggerReason) != "" {
				state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(architectTriggerReason), maxWorkflowReasonRunes)
			} else {
				state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(reason), maxWorkflowReasonRunes)
			}
		}
	case WorkflowPhaseS7B:
		state.ImplementationLocked = true
		state.ArchitectRequired = true
		if strings.TrimSpace(architectTriggerReason) != "" {
			state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(architectTriggerReason), maxWorkflowReasonRunes)
		} else if strings.TrimSpace(reason) != "" {
			state.ArchitectTriggerReason = truncateUTF8Runes(sanitizeSpecInline(reason), maxWorkflowReasonRunes)
		}
		baseRev := max(state.LastSpecRevision, persistedSpecRev)
		nextRev := baseRev + 1
		if nextRev < 1 {
			nextRev = 1
		}
		if state.RequiredSpecRevision < nextRev {
			state.RequiredSpecRevision = nextRev
		}
	case WorkflowPhaseS8, WorkflowPhaseS9:
		state.ImplementationLocked = true
		if from == WorkflowPhaseS6 && (wf.SweepGate == "off" || zeroChangeExit) {
			state.CommitStatus = CommitStatusSweptClean
			state.BoundHeadSHA = headSHA
			state.BoundNonExemptTreeHash = treeHash
			state.BoundZeroChangeExit = zeroChangeExit
			resetStaleInLoopTasks(state.Tasks, treeHash, true)
			resetPostLoopTasks(state.Tasks)
		}
	case WorkflowPhaseS8B:
		state.ImplementationLocked = true
	case WorkflowPhaseS10:
		state.ImplementationLocked = true
		if from == WorkflowPhaseS10 && strings.EqualFold(cleanEvent, "delivered") {
			state.CommitStatus = CommitStatusDelivered
		} else {
			state.CommitStatus = CommitStatusDeliverable
		}
		if headSHA != "" {
			state.BoundHeadSHA = headSHA
		}
		if treeHash != "" {
			state.BoundNonExemptTreeHash = treeHash
			state.BoundZeroChangeExit = zeroChangeExit
		}
	}

	state.Phase = toPhase
	appendWorkflowHistory(state, from, toPhase, cleanEvent, reason, headSHA, treeHash, now)
}
