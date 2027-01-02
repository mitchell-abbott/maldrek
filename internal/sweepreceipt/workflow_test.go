package sweepreceipt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func mustWorkflowErrorCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected WorkflowError code %q, got nil", wantCode)
	}
	var wfErr *WorkflowError
	if !errors.As(err, &wfErr) {
		t.Fatalf("expected *WorkflowError code %q, got %T: %v", wantCode, err, err)
	}
	if wfErr.Code != wantCode {
		t.Fatalf("WorkflowError.Code = %q, want %q (err=%v)", wfErr.Code, wantCode, err)
	}
}

func TestAllowActionWorkflowOverrideRegistered(t *testing.T) {
	t.Parallel()
	if !slices.Contains(ValidAllowActions, AllowActionWorkflowOverride) {
		t.Fatalf("ValidAllowActions missing %q: %v", AllowActionWorkflowOverride, ValidAllowActions)
	}
	if !IsOwnerTerminalOnlyAllowAction(AllowActionWorkflowOverride) {
		t.Fatalf("IsOwnerTerminalOnlyAllowAction(%q) = false, want true", AllowActionWorkflowOverride)
	}
	if IsOwnerTerminalOnlyAllowAction(AllowActionLeadEdit) {
		t.Fatalf("IsOwnerTerminalOnlyAllowAction(%q) = true, want false", AllowActionLeadEdit)
	}
}

func TestComputeRequiredReviewPassesForWorkflow(t *testing.T) {
	t.Parallel()
	if got := ComputeRequiredReviewPassesForWorkflow(true, true, true, true, true, true, true, true); got == nil || len(got) != 0 {
		t.Fatalf("zeroChangeExit=true got %#v, want non-nil empty slice", got)
	}
	wantWithTriage := []string{PassCodeReview, PassSecurityAudit, PassPerformanceAudit, PassRefactoring, PassVerifier, PassReleaseManager, PassDocsClarity, PassTriage}
	if got := ComputeRequiredReviewPassesForWorkflow(false, true, true, true, true, true, true, true); !slices.Equal(got, wantWithTriage) {
		t.Fatalf("independentTriage=true got %v, want %v", got, wantWithTriage)
	}
	wantNoTriage := []string{PassCodeReview, PassSecurityAudit, PassPerformanceAudit, PassRefactoring, PassVerifier, PassReleaseManager, PassDocsClarity}
	if got := ComputeRequiredReviewPassesForWorkflow(false, true, true, true, true, true, true, false); !slices.Equal(got, wantNoTriage) {
		t.Fatalf("independentTriage=false got %v, want %v", got, wantNoTriage)
	}
}

func TestWorkflowFullLifecycleAndAllDefenses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.Specialists.ArchitectHandoff = "auto"

	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	hooksTrue := true
	baseOpts := WorkflowOptions{
		BaseRef:                  "main",
		HomeDir:                  home,
		Config:                   cfg,
		Now:                      nowFn,
		SubagentSpawnHooksActive: &hooksTrue,
	}

	// Defense #11 / initial missing state.
	st, err := ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil {
		t.Fatalf("ReadBranchWorkflow(missing): %v", err)
	}
	if st.Exists || !st.OK {
		t.Fatalf("ReadBranchWorkflow(missing) = %+v, want OK=true Exists=false", st)
	}

	// Create a feature branch commit so live Git hash exists.
	writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 1 }\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "feat: initial")

	// Defense #3: Init in discovery mode; verify S4 transition is blocked until promoted to detailed.
	initRes, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: baseOpts,
		PlanMode:        PlanModeDiscovery,
		PlanSummary:     "Explore options before detailed design",
		Tasks: []WorkflowTask{
			{ID: "pre-1", Title: "Baseline inventory", Slot: TaskSlotPreLoop, Domain: "researcher"},
			{ID: "aud-1", Title: "Blind conformance audit", Slot: TaskSlotInLoop, Domain: "auditor"},
			{ID: "post-1", Title: "Final release summary", Slot: TaskSlotPostLoop, Domain: "documentation"},
		},
	})
	if err != nil {
		t.Fatalf("InitBranchWorkflow(discovery): %v", err)
	}
	if initRes.State.Phase != WorkflowPhaseS1 || initRes.State.PlanMode != PlanModeDiscovery || initRes.State.PlanConfirmed {
		t.Fatalf("unexpected init state: %+v", initRes.State)
	}
	if !initRes.State.PlanConfirmPending {
		t.Fatalf("expected PlanConfirmPending=true under strict plan_confirmation=always")
	}

	// Confirm plan locks owner_confirmed on all registered tasks.
	confRes, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{
		WorkflowOptions: baseOpts,
		OwnerApproved:   true,
		Note:            "approved discovery plan",
	})
	if err != nil {
		t.Fatalf("ConfirmBranchWorkflowPlan: %v", err)
	}
	if !confRes.State.PlanConfirmed || confRes.State.PlanConfirmPending {
		t.Fatalf("expected PlanConfirmed=true PlanConfirmPending=false, got %+v", confRes.State)
	}
	for _, tk := range confRes.State.Tasks {
		if !tk.OwnerConfirmed {
			t.Fatalf("expected task %q OwnerConfirmed=true", tk.ID)
		}
	}

	// Defense #4: Re-initializing active confirmed workflow fails closed.
	_, err = InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: baseOpts,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "wipe attempt",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowAlreadyActive)

	// Defense #3: Entering S4 directly while plan_mode=discovery fails closed.
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS4,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowDiscoveryMode)

	// S1 -> S2 -> record pre_loop -> promote to detailed -> confirm -> S3.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS2,
	}); err != nil {
		t.Fatalf("S1 -> S2: %v", err)
	}
	if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "pre-1",
		Status:          TaskStatusClean,
		AgentID:         "res-1",
	}); err != nil {
		t.Fatalf("record pre-1: %v", err)
	}
	planRes, err := SetBranchWorkflowPlan(ctx, repo, SetPlanOptions{
		WorkflowOptions: baseOpts,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "Detailed implementation plan",
	})
	if err != nil {
		t.Fatalf("SetBranchWorkflowPlan(detailed): %v", err)
	}
	if !planRes.State.PlanConfirmPending {
		t.Fatalf("expected PlanConfirmPending=true after plan update under plan_confirmation=always")
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{
		WorkflowOptions: baseOpts,
		OwnerApproved:   true,
	}); err != nil {
		t.Fatalf("confirm detailed plan: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS3,
	}); err != nil {
		t.Fatalf("S2 -> S3: %v", err)
	}

	// SyncWorkflowAfterSpecSave advances S3 -> S4 when !OwnerCheckinRequired.
	curBranch, _, err := resolveWorkflowBranch(ctx, repo, "")
	if err != nil {
		t.Fatalf("resolveWorkflowBranch: %v", err)
	}
	if err := SyncWorkflowAfterSpecSave(ctx, repo, cfg, curBranch, 1, false, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
		t.Fatalf("SyncWorkflowAfterSpecSave: %v", err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS4 || st.State.LastSpecRevision != 1 {
		t.Fatalf("expected S4 with LastSpecRevision=1 after spec save, got %+v (err=%v)", st.State, err)
	}

	// S4 -> S6 (Round 1 allowed) locks implementation (Defense #8).
	advS6, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS6,
	})
	if err != nil {
		t.Fatalf("S4 -> S6: %v", err)
	}
	if !advS6.State.ImplementationLocked {
		t.Fatalf("expected ImplementationLocked=true on entering S6")
	}

	// Defense #10: S6 -> S10 zero-change exit fails closed when live non-exempt diff is non-empty.
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS10,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// S6 -> S7 (cannot jump directly S7 -> S8 before SWEPT_CLEAN).
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS7,
	}); err != nil {
		t.Fatalf("S6 -> S7: %v", err)
	}
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS8,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowNotSweptClean)

	// Direct S7 -> S4 without S7A is forbidden (Defense #8).
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS4,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// Triage findings -> S7A -> Defense #2 blocks S7A -> S4 when architect_required or boundary reason.
	head := testutil.HeadOIDPureFS(t, repo)
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
	if err != nil {
		t.Fatalf("ComputeNonExemptTreeHash: %v", err)
	}
	if err := MarkWorkflowTriageFindings(ctx, repo, cfg, curBranch, "main", head, treeHash, 2, false, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
		t.Fatalf("MarkWorkflowTriageFindings: %v", err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS7A || !st.State.ImplementationLocked {
		t.Fatalf("expected S7A locked, got %+v (err=%v)", st.State, err)
	}
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions:   baseOpts,
		ToPhase:           WorkflowPhaseS4,
		ArchitectRequired: true,
		Reason:            "spec_boundary_drift detected",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowArchitectRequired)

	// S7A -> S7B requires spec v2 before S7B -> S4.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS7B,
		Reason:          "needs v2 spec",
	}); err != nil {
		t.Fatalf("S7A -> S7B: %v", err)
	}
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS4,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowArchitectRequired)

	// Saving spec v2 unlocks S7B -> S4 and increments Round to 2.
	if err := SyncWorkflowAfterSpecSave(ctx, repo, cfg, curBranch, 2, false, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
		t.Fatalf("SyncWorkflowAfterSpecSave(v2): %v", err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS4 || st.State.Round != 2 || st.State.ImplementationLocked {
		t.Fatalf("expected S4 Round=2 unlocked, got %+v (err=%v)", st.State, err)
	}

	// Round 2: skipping S5 under fix_verify_mode=enforce fails closed.
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: baseOpts,
		ToPhase:         WorkflowPhaseS6,
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// S4 -> S5 -> S6 (requires live clean --pre-commit fix-verify stamp under fix_verify_mode=enforce) -> S7 -> MarkWorkflowSweptClean -> S8.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS5}); err != nil {
		t.Fatalf("S4 -> S5: %v", err)
	}
	// T2: S5 -> S6 without clean --pre-commit fix-verify stamp fails closed under fix_verify_mode=enforce.
	_, err = AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS6})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// Record matching fix-verify spawn + clean pre-commit stamp; S5 -> S6 now succeeds.
	fvSpawnTS := now.Add(time.Second).UTC().Format(time.RFC3339Nano)
	if err := RecordObservedSpawn(repo, cfg.Mode, ObservedSpawnEntry{
		Timestamp:      fvSpawnTS,
		Domain:         PassTriage,
		LoadedSkill:    "triage",
		Model:          "Medium",
		ResolvedTier:   config.ModelTierStandard,
		ResolvedEffort: config.EffortHigh,
	}, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatalf("RecordObservedSpawn(fix-verify): %v", err)
	}
	writeTestFile(t, filepath.Join(repo, "staged_fix.go"), "package app\nfunc StagedFix() int { return 1 }\n")
	runGit(t, repo, "add", "staged_fix.go")
	sibs := 1
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef:         "main",
		Pass:            PassFixVerify,
		AgentID:         "fv-agent-1",
		LoadedSkill:     "triage",
		ModelTier:       config.ModelTierStandard,
		Effort:          config.EffortHigh,
		PreCommit:       true,
		SiblingsChecked: &sibs,
		HomeDir:         home,
		Config:          cfg,
	}); err != nil {
		t.Fatalf("StampPass(fix-verify): %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatalf("S5 -> S6: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatalf("S6 -> S7: %v", err)
	}
	if err := MarkWorkflowSweptClean(ctx, repo, cfg, curBranch, "main", head, treeHash, false, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
		t.Fatalf("MarkWorkflowSweptClean: %v", err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS8 || st.State.CommitStatus != CommitStatusSweptClean {
		t.Fatalf("expected S8 SWEPT_CLEAN, got %+v (err=%v)", st.State, err)
	}

	// Defense #6: Recording in_loop task without fresh observed spawn fails closed.
	_, err = RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "aud-1",
		Status:          TaskStatusClean,
		AgentID:         "aud-agent-1",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)

	// Record fresh auditor spawn after commit timestamp; now recording aud-1 clean succeeds.
	// Use a timestamp safely after now (which is after HEAD commit timestamp).
	spawnTS := now.Add(2 * time.Second).UTC().Format(time.RFC3339Nano)
	if err := RecordObservedSpawn(repo, cfg.Mode, ObservedSpawnEntry{
		Timestamp:   spawnTS,
		TreeHash:    treeHash,
		Domain:      "auditor",
		LoadedSkill: "auditor",
	}, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatalf("RecordObservedSpawn: %v", err)
	}
	if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "aud-1",
		Status:          TaskStatusClean,
		AgentID:         "aud-agent-1",
		SeverityTally:   "0/0/0/0",
	}); err != nil {
		t.Fatalf("record aud-1 clean: %v", err)
	}

	// S8 -> S8B -> Defense #1 blocks removing owner_confirmed task without workflow-override.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS8B}); err != nil {
		t.Fatalf("S8 -> S8B: %v", err)
	}
	_, err = RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "aud-1",
		Reason:          "try dropping locked task",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTaskLocked)

	// Adding a pending unconfirmed task in S8B cannot be removed without workflow-override.
	if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{
		WorkflowOptions: baseOpts,
		Task:            WorkflowTask{ID: "tmp-1", Title: "Optional extra check", Slot: TaskSlotInLoop},
	}); err != nil {
		t.Fatalf("AddWorkflowTask: %v", err)
	}
	_, err = RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "tmp-1",
		Reason:          "not needed",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTaskLocked)

	// Granting allow-once --action workflow-override unlocks removal of tmp-1 in S8B.
	if _, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionWorkflowOverride,
		Reason:  "owner waived tmp-1",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(tmp-1): %v", err)
	}
	if _, err := RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "tmp-1",
		Reason:          "not needed",
	}); err != nil {
		t.Fatalf("RemoveWorkflowTask(tmp-1 with override): %v", err)
	}

	// Granting allow-once --action workflow-override unlocks removal of a locked task.
	if _, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionWorkflowOverride,
		Reason:  "owner waived task",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(workflow-override): %v", err)
	}
	if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{
		WorkflowOptions: baseOpts,
		Task:            WorkflowTask{ID: "opt-1", Title: "Second audit", Slot: TaskSlotInLoop},
	}); err != nil {
		t.Fatalf("AddWorkflowTask(opt-1): %v", err)
	}
	// Mark opt-1 confirmed via plan confirm, then remove with granted override.
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{
		WorkflowOptions: baseOpts,
		OwnerApproved:   true,
	}); err != nil {
		t.Fatalf("confirm opt-1: %v", err)
	}
	if _, err := RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "opt-1",
		Reason:          "owner approved removal",
	}); err != nil {
		t.Fatalf("RemoveWorkflowTask(locked with override): %v", err)
	}

	// S8B -> S9 -> record post-1 -> S10 -> DELIVERED.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS9}); err != nil {
		t.Fatalf("S8B -> S9: %v", err)
	}
	if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "post-1",
		Status:          TaskStatusClean,
	}); err != nil {
		t.Fatalf("record post-1: %v", err)
	}
	s10Res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS10})
	if err != nil {
		t.Fatalf("S9 -> S10: %v", err)
	}
	if s10Res.State.CommitStatus != CommitStatusDeliverable {
		t.Fatalf("expected DELIVERABLE at S10, got %s", s10Res.State.CommitStatus)
	}

	// Defense #5: Making a new non-exempt commit auto-demotes DELIVERABLE -> COMMITTED_UNSWEPT and resets in_loop tasks.
	writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 2 }\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "feat: post-sweep edit")
	drifted, err := ReadBranchWorkflow(ctx, repo, baseOpts, true)
	if err != nil {
		t.Fatalf("ReadBranchWorkflow(reconcile): %v", err)
	}
	if !drifted.DriftDetected || drifted.State.CommitStatus != CommitStatusCommittedUnswept || drifted.State.Phase != WorkflowPhaseS6 {
		t.Fatalf("expected drift auto-demotion to S6/COMMITTED_UNSWEPT, got %+v", drifted)
	}
	for _, tk := range drifted.State.Tasks {
		if tk.ID == "aud-1" && tk.Status != TaskStatusPending {
			t.Fatalf("expected in_loop task aud-1 reset to pending on drift, got %+v", tk)
		}
	}

	// Monotonic History timestamps check.
	for i := 1; i < len(drifted.State.History); i++ {
		prev, ok1 := parseObservedSpawnTimestamp(drifted.State.History[i-1].Timestamp)
		curr, ok2 := parseObservedSpawnTimestamp(drifted.State.History[i].Timestamp)
		if !ok1 || !ok2 || curr.Before(prev) {
			t.Fatalf("history timestamps not monotonic at %d: %q -> %q", i, drifted.State.History[i-1].Timestamp, drifted.State.History[i].Timestamp)
		}
	}

	// Reset removes state cleanly.
	if _, err := ResetBranchWorkflow(ctx, repo, ResetWorkflowOptions{
		WorkflowOptions: baseOpts,
		Reason:          "test cleanup",
	}); err != nil {
		t.Fatalf("ResetBranchWorkflow: %v", err)
	}
	afterReset, err := ReadBranchWorkflow(ctx, repo, baseOpts, false)
	if err != nil || afterReset.Exists {
		t.Fatalf("expected Exists=false after reset, got %+v (err=%v)", afterReset, err)
	}
}

func TestWorkflowEdgeCasesModeExcludedDetachedAndJSONRedaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")

	// ModeExcluded zero-I/O short-circuit.
	exclCfg := *cfg
	exclCfg.Mode = config.ModeExcluded
	exclHome := t.TempDir()
	st, err := ReadBranchWorkflow(ctx, repo, WorkflowOptions{HomeDir: exclHome, Config: &exclCfg}, true)
	if err != nil || !st.OK || st.Exists || st.Mode != config.ModeExcluded {
		t.Fatalf("ModeExcluded ReadBranchWorkflow = (%+v, %v)", st, err)
	}
	if _, err := os.Stat(filepath.Join(exclHome, ".local")); !os.IsNotExist(err) {
		t.Fatalf("expected zero disk I/O in ModeExcluded, stat err=%v", err)
	}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: WorkflowOptions{HomeDir: exclHome, Config: &exclCfg}}); err == nil {
		t.Fatalf("expected InitBranchWorkflow to fail closed in ModeExcluded")
	}

	// Detached HEAD returns ErrCodeWorkflowDetachedHead.
	head := testutil.HeadOIDPureFS(t, repo)
	runGit(t, repo, "checkout", "--detach", head)
	_, err = InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: WorkflowOptions{HomeDir: home, Config: cfg},
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowDetachedHead)

	// JSON serialization uses SetEscapeHTML(false), non-nil slices, and redacts secrets.
	fakeSecret := "ghp_" + "123456789012345678901234567890123456"
	rawState := BranchWorkflowState{
		SchemaVersion: WorkflowSchemaVersion,
		Branch:        "feat/test",
		Phase:         WorkflowPhaseS1,
		CommitStatus:  CommitStatusUncommitted,
		PlanMode:      PlanModeDetailed,
		PlanSummary:   "check <tag> & token " + fakeSecret,
	}
	data, err := prescreens.MarshalJSONNoEscape(rawState)
	if err != nil {
		t.Fatalf("prescreens.MarshalJSONNoEscape(BranchWorkflowState): %v", err)
	}
	if bytes.Contains(data, []byte(fakeSecret)) {
		t.Fatalf("secret leaked in marshaled BranchWorkflowState: %s", data)
	}
	if bytes.Contains(data, []byte(`\u003c`)) || bytes.Contains(data, []byte(`\u0026`)) {
		t.Fatalf("HTML escaping unexpectedly present in JSON: %s", data)
	}
	if !bytes.Contains(data, []byte(`"tasks":[]`)) || !bytes.Contains(data, []byte(`"history":[]`)) {
		t.Fatalf("expected non-nil empty JSON arrays, got: %s", data)
	}
}

func TestConfigDrivenModelOverrideSovereignty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.Specialists.ModelFloorEnforcement = "enforce"
	cfg.Specialists.TierMap = map[string]config.HarnessTierMap{
		"antigravity": {
			Lightweight: []string{"Small (Low)"},
			Standard:    []string{"Medium (Medium)"},
			Flagship:    []string{"Large (High)"},
			Domains: map[string][]string{
				"security-audit": {"Small (Low)"},
				"architect":      {"Medium (Medium)"},
			},
		},
	}

	writeTestFile(t, filepath.Join(repo, "src", "sec.go"), "package src\nfunc S() int { return 1 }\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add sec")
	head := testutil.HeadOIDPureFS(t, repo)
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
	if err != nil {
		t.Fatalf("ComputeNonExemptTreeHash: %v", err)
	}
	if _, err := RecordPendingReceipt(repo, "main", head, treeHash, false, []string{PassCodeReview, PassSecurityAudit, PassTriage}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatalf("RecordPendingReceipt: %v", err)
	}

	// User explicitly mapped security-audit -> Small (Low) (lightweight/low), so stamping lightweight/low succeeds!
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassSecurityAudit, AgentID: "sec-1", LoadedSkill: "security-audit",
		ModelTier: config.ModelTierLightweight, Effort: config.EffortLow,
		SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg,
	}); err != nil {
		t.Fatalf("user-authorized security-audit lightweight/low should succeed, got: %v", err)
	}

	// Unlisted domain (code-review -> standard/high) still fails closed on lightweight/low under enforce!
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassCodeReview, AgentID: "rev-1", LoadedSkill: "code-review",
		ModelTier: config.ModelTierLightweight, Effort: config.EffortLow,
		HomeDir: home, Config: cfg,
	}); err == nil || !strings.Contains(err.Error(), "below minimum floor") {
		t.Fatalf("unauthorized code-review lightweight/low should fail closed, got: %v", err)
	}

	// ValidateArchitectSpec honors user override for architect (Medium/Medium) while rejecting lightweight.
	specMD := validArchitectSpecMarkdown("", "")
	resOK, err := ValidateArchitectSpec(repo, cfg, specMD, ValidateSpecOptions{ModelTier: config.ModelTierStandard, Effort: config.EffortMedium})
	if err != nil || !resOK.OK {
		t.Fatalf("ValidateArchitectSpec(user-authorized standard/medium) = (%+v, %v), want OK", resOK, err)
	}
	resLow, err := ValidateArchitectSpec(repo, cfg, specMD, ValidateSpecOptions{ModelTier: config.ModelTierLightweight, Effort: config.EffortLow})
	if err != nil || resLow.OK {
		t.Fatalf("ValidateArchitectSpec(unauthorized lightweight/low) = (%+v, %v), want !OK", resLow, err)
	}

	// Advisory mode warns without failing.
	advCfg := *cfg
	advCfg.Specialists.ModelFloorEnforcement = "advisory"
	advCfg.Specialists.TierMap = nil
	resAdv, err := ValidateArchitectSpec(repo, &advCfg, specMD, ValidateSpecOptions{ModelTier: config.ModelTierLightweight, Effort: config.EffortLow})
	if err != nil || !resAdv.OK || len(resAdv.Warnings) == 0 {
		t.Fatalf("ValidateArchitectSpec(advisory) = (%+v, %v), want OK with warning", resAdv, err)
	}

	// Architect provenance advisory mode returns warning instead of failing when spawn_log.json has no architect spawn.
	provAdvCfg := *cfg
	provAdvCfg.Specialists.ArchitectProvenance = "advisory"
	provAdvCfg.Specialists.ArchitectHandoff = "auto"
	saveRes, err := SaveBranchSpec(ctx, repo, &provAdvCfg, "feat/adv-prov", specMD, SaveSpecOptions{
		ModelTier:   config.ModelTierStandard,
		Effort:      config.EffortMedium,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("SaveBranchSpec(architect_provenance=advisory) should warn not fail: %v", err)
	}
	foundAdvisory := false
	for _, w := range saveRes.Warnings {
		if strings.Contains(w, "advisory architect provenance") {
			foundAdvisory = true
		}
	}
	if !foundAdvisory {
		t.Fatalf("expected advisory architect provenance warning, got: %v", saveRes.Warnings)
	}
}

func TestWorkflowTaskResetPlanConfirmLockingAndPreResolvedGit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	resolveOpts := config.ResolveOptions{HomeDir: home}
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	baseOpts := WorkflowOptions{
		BaseRef: "main",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	}

	// K4: InitBranchWorkflow rejects default branch (including case-insensitive on darwin/windows).
	mainOpts := baseOpts
	mainOpts.Branch = "main"
	_, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: mainOpts, PlanMode: PlanModeDetailed})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
	macMainOpts := baseOpts
	macMainOpts.Branch = "MAIN"
	macMainOpts.Platform = "darwin"
	_, err = InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: macMainOpts, PlanMode: PlanModeDetailed})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// K9: DryRun on InitBranchWorkflow creates zero workflow/ directory or workflow.lock.
	dryHome := t.TempDir()
	dryOpts := WorkflowOptions{BaseRef: "main", HomeDir: dryHome, Config: cfg, Now: nowFn, DryRun: true, Branch: "feat/dry"}
	wfDir, err := ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: dryHome})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: dryOpts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatalf("InitBranchWorkflow(DryRun): %v", err)
	}
	if _, statErr := os.Stat(wfDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected zero workflow dir after DryRun init, stat err=%v", statErr)
	}

	// D4: Seed persisted v2 spec before InitBranchWorkflow.
	cfgNoProv := *cfg
	cfgNoProv.Specialists.ArchitectProvenance = "off"
	specMD := validArchitectSpecMarkdown("", "")
	if _, err := SaveBranchSpec(ctx, repo, &cfgNoProv, "feat/r2", specMD, SaveSpecOptions{
		ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, ResolveOpts: resolveOpts,
	}); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	if _, err := SaveBranchSpec(ctx, repo, &cfgNoProv, "feat/r2", specMD, SaveSpecOptions{
		ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, ResolveOpts: resolveOpts,
	}); err != nil {
		t.Fatalf("save v2: %v", err)
	}

	// Initialize real workflow on feat/r2; verify D4 seeded LastSpecRevision=2.
	testutil.SetBranchPureFS(t, repo, "feat/r2")
	r2Opts := baseOpts
	r2Opts.Branch = "feat/r2"
	initRes, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: r2Opts,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "Round 2 test",
		Tasks:           []WorkflowTask{{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop, Domain: "auditor"}},
	})
	if err != nil {
		t.Fatalf("InitBranchWorkflow(feat/r2): %v", err)
	}
	if initRes.State.LastSpecRevision != 2 {
		t.Fatalf("expected seeded LastSpecRevision=2, got %d", initRes.State.LastSpecRevision)
	}

	// K9: Remaining mutating ops with DryRun=true never create workflow.lock.
	lockPath := filepath.Join(wfDir, workflowLockFileName)
	dryR2 := r2Opts
	dryR2.DryRun = true
	if _, err := SetBranchWorkflowPlan(ctx, repo, SetPlanOptions{WorkflowOptions: dryR2, PlanMode: PlanModeDetailed, PlanSummary: "dry plan"}); err != nil {
		t.Fatalf("SetBranchWorkflowPlan(DryRun): %v", err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: dryR2, OwnerApproved: true}); err != nil {
		t.Fatalf("ConfirmBranchWorkflowPlan(DryRun): %v", err)
	}
	if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: dryR2, Task: WorkflowTask{ID: "tmp-dry", Title: "Dry task", Slot: TaskSlotPostLoop}}); err != nil {
		t.Fatalf("AddWorkflowTask(DryRun): %v", err)
	}
	_, recDryErr := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: dryR2, TaskID: "aud-1", Status: TaskStatusRunning})
	mustWorkflowErrorCode(t, recDryErr, ErrCodeWorkflowTransitionDenied)
	if _, err := RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{WorkflowOptions: dryR2, TaskID: "aud-1", Reason: "dry remove"}); err != nil {
		t.Fatalf("RemoveWorkflowTask(DryRun): %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: dryR2, ToPhase: WorkflowPhaseS1}); err != nil {
		t.Fatalf("AdvanceBranchWorkflow(DryRun): %v", err)
	}
	if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected no workflow.lock after DryRun mutations, stat err=%v", statErr)
	}

	// S1 discovery and detailed prompts explicitly clarify agent-runnable confirm.
	s1Discovery := &BranchWorkflowState{Phase: WorkflowPhaseS1, PlanMode: PlanModeDiscovery, PlanConfirmed: false}
	wantS1DiscPrompt := "Present discovery plan to user; once the user approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable — do not ask the user to run it)."
	if got := nextRequiredStepForState(s1Discovery, cfg); got != wantS1DiscPrompt {
		t.Fatalf("S1 discovery nextRequiredStepForState = %q, want %q", got, wantS1DiscPrompt)
	}
	s1Detailed := &BranchWorkflowState{Phase: WorkflowPhaseS1, PlanMode: PlanModeDetailed, PlanConfirmed: false}
	wantS1DetPrompt := "Present plan to user; once the user approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable — do not ask the user to run it)."
	if got := nextRequiredStepForState(s1Detailed, cfg); got != wantS1DetPrompt {
		t.Fatalf("S1 detailed nextRequiredStepForState = %q, want %q", got, wantS1DetPrompt)
	}

	// Catch B: S3/S7B PlanConfirmPending + plan_confirmation=off + nextRequiredStepForState.
	s3Pending := &BranchWorkflowState{Phase: WorkflowPhaseS3, PlanMode: PlanModeDetailed, PlanConfirmPending: true, LastSpecRevision: 2}
	if err := ValidateWorkflowTransition(s3Pending, WorkflowPhaseS4, cfg, WorkflowTransitionContext{}); err == nil {
		t.Fatalf("expected S3 -> S4 denied when PlanConfirmPending under plan_confirmation=always")
	}
	wantS3Prompt := "Present Architect spec v2 to user; once the user approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable — do not ask the user to run it), then 'maldrek workflow advance --to S4'."
	if got := nextRequiredStepForState(s3Pending, cfg); got != wantS3Prompt {
		t.Fatalf("S3 nextRequiredStepForState = %q, want %q", got, wantS3Prompt)
	}
	cfgPlanOff := *cfg
	cfgPlanOff.Workflow.PlanConfirmation = "off"
	if err := ValidateWorkflowTransition(s3Pending, WorkflowPhaseS4, &cfgPlanOff, WorkflowTransitionContext{}); err != nil {
		t.Fatalf("expected S3 -> S4 allowed when plan_confirmation=off, got %v", err)
	}

	s7bPending := &BranchWorkflowState{Phase: WorkflowPhaseS7B, PlanMode: PlanModeDetailed, PlanConfirmPending: true, LastSpecRevision: 3, RequiredSpecRevision: 3}
	if err := ValidateWorkflowTransition(s7bPending, WorkflowPhaseS4, cfg, WorkflowTransitionContext{}); err == nil {
		t.Fatalf("expected S7B -> S4 denied when PlanConfirmPending under plan_confirmation=always")
	}
	wantS7BPrompt := "Present Architect spec v3 to user; once the user approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable — do not ask the user to run it), then 'maldrek workflow advance --to S4'."
	if got := nextRequiredStepForState(s7bPending, cfg); got != wantS7BPrompt {
		t.Fatalf("S7B nextRequiredStepForState = %q, want %q", got, wantS7BPrompt)
	}
	if err := ValidateWorkflowTransition(s7bPending, WorkflowPhaseS4, &cfgPlanOff, WorkflowTransitionContext{}); err != nil {
		t.Fatalf("expected S7B -> S4 allowed when plan_confirmation=off, got %v", err)
	}
	if got := nextRequiredStepForState(s7bPending, &cfgPlanOff); got != "Run 'maldrek workflow advance --to S4' to resume implementation." {
		t.Fatalf("S7B nextRequiredStepForState(off) = %q", got)
	}

	// Catch B: SyncWorkflowAfterSpecSave auto-advances when plan_confirmation=off even with ownerCheckinRequired=true.
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: r2Opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: r2Opts, ToPhase: WorkflowPhaseS3}); err != nil {
		t.Fatal(err)
	}
	if err := SyncWorkflowAfterSpecSave(ctx, repo, &cfgPlanOff, "feat/r2", 3, true, resolveOpts, nowFn); err != nil {
		t.Fatalf("SyncWorkflowAfterSpecSave(plan_confirmation=off): %v", err)
	}
	st, err := ReadBranchWorkflow(ctx, repo, r2Opts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS4 || st.State.PlanConfirmPending {
		t.Fatalf("expected auto-advance S3 -> S4 when plan_confirmation=off, got %+v (err=%v)", st.State, err)
	}

	// K3: MarkWorkflowSweptClean routes S7 -> S8 when in_loop task BoundTreeHash is stale.
	writeTestFile(t, filepath.Join(repo, "src", "k3.go"), "package src\nfunc K3() int { return 1 }\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "feat: k3")
	head := testutil.HeadOIDPureFS(t, repo)
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
	if err != nil {
		t.Fatal(err)
	}
	k3State := &BranchWorkflowState{
		SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS7, CommitStatus: CommitStatusCommittedUnswept, PlanMode: PlanModeDetailed,
		Tasks: []WorkflowTask{{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: "old-tree"}},
	}
	resetStaleInLoopTasks(k3State.Tasks, treeHash, false)
	if k3State.Tasks[0].Status != TaskStatusPending {
		t.Fatalf("expected stale clean task reset to pending, got %+v", k3State.Tasks[0])
	}
	// Defense #1: failed task stays locked when resetFailed=false (S7A/S4) and resets when resetFailed=true (S6->S7).
	k3State.Tasks[0].Status = TaskStatusFailed
	k3State.Tasks[0].BoundTreeHash = "old-tree"
	resetStaleInLoopTasks(k3State.Tasks, treeHash, false)
	if k3State.Tasks[0].Status != TaskStatusFailed {
		t.Fatalf("expected failed task locked on resetFailed=false, got %+v", k3State.Tasks[0])
	}
	resetStaleInLoopTasks(k3State.Tasks, treeHash, true)
	if k3State.Tasks[0].Status != TaskStatusPending {
		t.Fatalf("expected stale failed task reset on resetFailed=true, got %+v", k3State.Tasks[0])
	}
	// MarkWorkflowSweptClean with stale clean task must route S7 -> S8, not S10.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: r2Opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: r2Opts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatal(err)
	}
	if err := MarkWorkflowSweptClean(ctx, repo, cfg, "feat/r2", "main", head, treeHash, false, resolveOpts, nowFn); err != nil {
		t.Fatal(err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, r2Opts, false)
	if err != nil || st.State.Phase != WorkflowPhaseS8 {
		t.Fatalf("expected S7 -> S8 when in_loop task is not clean for live tree, got %+v (err=%v)", st.State, err)
	}

	// K11: ReadBranchWorkflow honors PreResolvedLiveGit.
	preOpts := r2Opts
	preOpts.PreResolvedLiveGit = &PreResolvedWorkflowGit{HeadSHA: head, NonExemptTreeHash: treeHash, ZeroChangeExit: false, BaseRef: "main"}
	stPre, err := ReadBranchWorkflow(ctx, repo, preOpts, false)
	if err != nil || !stPre.Exists || stPre.State.Phase != WorkflowPhaseS8 {
		t.Fatalf("ReadBranchWorkflow(PreResolvedLiveGit) = (%+v, %v)", stPre, err)
	}

	// K6: ValidateBranchWorkflowState rejects corrupt enum/bounds/duplicate task IDs.
	badStates := []*BranchWorkflowState{
		nil,
		{SchemaVersion: 99, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed},
		{SchemaVersion: WorkflowSchemaVersion, Phase: "S99", CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: "BAD", PlanMode: PlanModeDetailed},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: "bogus"},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed, Round: -1},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed, Tasks: []WorkflowTask{
			{ID: "dup-1", Slot: TaskSlotInLoop, Status: TaskStatusPending},
			{ID: "dup-1", Slot: TaskSlotInLoop, Status: TaskStatusPending},
		}},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed, Tasks: []WorkflowTask{
			{ID: "t1", Slot: TaskSlotInLoop, Status: TaskStatusPending, SeverityTally: "bad"},
		}},
		{SchemaVersion: WorkflowSchemaVersion, Phase: WorkflowPhaseS1, CommitStatus: CommitStatusUncommitted, PlanMode: PlanModeDetailed, History: []WorkflowTransitionEntry{
			{From: "S0", To: "S99"},
		}},
	}
	for i, bs := range badStates {
		if err := ValidateBranchWorkflowState(bs); err == nil {
			t.Errorf("ValidateBranchWorkflowState(badStates[%d]) = nil, want error", i)
		}
	}
}

func TestWorkflowTriageArchitectTriggersAndTransitionGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, cfg := initTestRepo(t, "strict", "subagents")

	// D1: 5-part deterministic EvaluateDeterministicS7ATrigger.
	stR1 := &BranchWorkflowState{Phase: WorkflowPhaseS7A, Round: 1, PlanMode: PlanModeDetailed}
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{SecurityHigh: 1}, "minor tweak", false, cfg); !req {
		t.Fatalf("D1a: expected security High>0 to trigger architect revision")
	}
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{SecurityCritical: 1}, "minor tweak", false, cfg); !req {
		t.Fatalf("D1a: expected security Critical>0 to trigger architect revision")
	}
	cfgAlways := *cfg
	cfgAlways.Specialists.ArchitectHandoff = "always"
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{HasNonCleanFindings: true}, "minor tweak", false, &cfgAlways); !req {
		t.Fatalf("D1b: expected architect_handoff=always with findings to trigger")
	}
	stR2 := &BranchWorkflowState{Phase: WorkflowPhaseS7A, Round: 2, PlanMode: PlanModeDetailed}
	if req, _ := EvaluateDeterministicS7ATrigger(stR2, WorkflowArchitectTriggerEvidence{}, "minor tweak", false, cfg); !req {
		t.Fatalf("D1c: expected Round>=2 to trigger")
	}
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{DistinctFailingPasses: 2}, "minor tweak", false, cfg); !req {
		t.Fatalf("D1d: expected DistinctFailingPasses>=2 to trigger")
	}
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{TriageFindings: 5}, "minor tweak", false, cfg); !req {
		t.Fatalf("D1d: expected TriageFindings>=5 to trigger")
	}
	if req, _ := EvaluateDeterministicS7ATrigger(stR1, WorkflowArchitectTriggerEvidence{TriageArchitectFlag: true}, "minor tweak", false, cfg); !req {
		t.Fatalf("D2: expected TriageArchitectFlag to trigger")
	}
	cfgTrigOff := *cfg
	cfgTrigOff.Workflow.TriageArchitectTrigger = "off"
	if req, _ := EvaluateDeterministicS7ATrigger(stR2, WorkflowArchitectTriggerEvidence{SecurityCritical: 2}, "spec_boundary_drift", true, &cfgTrigOff); req {
		t.Fatalf("expected triage_architect_trigger=off to suppress trigger")
	}
	cfgArchOff := *cfg
	cfgArchOff.Specialists.ArchitectHandoff = "off"
	if req, _ := EvaluateDeterministicS7ATrigger(stR2, WorkflowArchitectTriggerEvidence{SecurityCritical: 2}, "spec_boundary_drift", true, &cfgArchOff); req {
		t.Fatalf("expected architect_handoff=off to suppress trigger")
	}

	// D5: S7A -> S4 from S7 requires PassTriage stamp under independent_triage=true & state_machine=enforce.
	stFromS7 := &BranchWorkflowState{
		Phase: WorkflowPhaseS7A, Round: 1, PlanMode: PlanModeDetailed,
		History: []WorkflowTransitionEntry{{From: WorkflowPhaseS7, To: WorkflowPhaseS7A}},
	}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stFromS7, WorkflowPhaseS4, cfg, WorkflowTransitionContext{}), ErrCodeWorkflowTransitionDenied)
	if err := ValidateWorkflowTransition(stFromS7, WorkflowPhaseS4, cfg, WorkflowTransitionContext{
		ReceiptEvidence: WorkflowArchitectTriggerEvidence{HasTriageStamp: true},
	}); err != nil {
		t.Fatalf("D5: expected S7A -> S4 allowed with HasTriageStamp=true, got %v", err)
	}
	// S8/S10 reopen exempt from PassTriage stamp.
	stFromS8 := &BranchWorkflowState{
		Phase: WorkflowPhaseS7A, Round: 1, PlanMode: PlanModeDetailed,
		History: []WorkflowTransitionEntry{{From: WorkflowPhaseS8, To: WorkflowPhaseS7A}},
	}
	if err := ValidateWorkflowTransition(stFromS8, WorkflowPhaseS4, cfg, WorkflowTransitionContext{}); err != nil {
		t.Fatalf("D5: expected S8 reopen exempt from triage stamp, got %v", err)
	}

	// T1: S9 -> S4 deleted; S9 -> S7A allowed and locks S4.
	stS9 := &BranchWorkflowState{Phase: WorkflowPhaseS9, CommitStatus: CommitStatusSweptClean, PlanMode: PlanModeDetailed}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS9, WorkflowPhaseS4, cfg, WorkflowTransitionContext{}), ErrCodeWorkflowTransitionDenied)
	if err := ValidateWorkflowTransition(stS9, WorkflowPhaseS7A, cfg, WorkflowTransitionContext{}); err != nil {
		t.Fatalf("T1: expected S9 -> S7A allowed, got %v", err)
	}

	// T2: S4 -> S6 blocked on Round 1 with non-clean findings; S5 -> S6 blocked without FixVerifyOK.
	stS4 := &BranchWorkflowState{Phase: WorkflowPhaseS4, Round: 1, PlanMode: PlanModeDetailed}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS4, WorkflowPhaseS6, cfg, WorkflowTransitionContext{
		ReceiptEvidence: WorkflowArchitectTriggerEvidence{HasNonCleanFindings: true},
	}), ErrCodeWorkflowTransitionDenied)
	stS5 := &BranchWorkflowState{Phase: WorkflowPhaseS5, Round: 2, PlanMode: PlanModeDetailed}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS5, WorkflowPhaseS6, cfg, WorkflowTransitionContext{
		FixVerifyChecked: true, FixVerifyOK: false, FixVerifyDetail: "missing stamp",
	}), ErrCodeWorkflowTransitionDenied)
	if err := ValidateWorkflowTransition(stS5, WorkflowPhaseS6, cfg, WorkflowTransitionContext{
		FixVerifyChecked: true, FixVerifyOK: true,
	}); err != nil {
		t.Fatalf("T2: expected S5 -> S6 allowed with FixVerifyOK=true, got %v", err)
	}

	// T3: S6 -> S10 blocked with pending/failed in_loop or post_loop tasks even on zero-change exit.
	stS6Pending := &BranchWorkflowState{
		Phase: WorkflowPhaseS6, PlanMode: PlanModeDetailed,
		Tasks: []WorkflowTask{{ID: "aud-1", Slot: TaskSlotInLoop, Status: TaskStatusPending}},
	}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS6Pending, WorkflowPhaseS10, cfg, WorkflowTransitionContext{
		LiveZeroChangeExit: true,
	}), ErrCodeWorkflowTransitionDenied)

	// T4: Manual S7/S8/S9/S10 -> S6 blocked without LiveGitDrifted.
	for _, ph := range []string{WorkflowPhaseS7, WorkflowPhaseS8, WorkflowPhaseS9, WorkflowPhaseS10} {
		stPh := &BranchWorkflowState{Phase: ph, CommitStatus: CommitStatusSweptClean, PlanMode: PlanModeDetailed}
		mustWorkflowErrorCode(t, ValidateWorkflowTransition(stPh, WorkflowPhaseS6, cfg, WorkflowTransitionContext{LiveGitDrifted: false}), ErrCodeWorkflowTransitionDenied)
	}

	// T5: S8 -> S8B requires SWEPT_CLEAN; S10 -> S10 (delivered) requires DELIVERABLE + live VerifyReceipt.
	stS8Unswept := &BranchWorkflowState{Phase: WorkflowPhaseS8, CommitStatus: CommitStatusCommittedUnswept, PlanMode: PlanModeDetailed}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS8Unswept, WorkflowPhaseS8B, cfg, WorkflowTransitionContext{}), ErrCodeWorkflowNotSweptClean)
	stS10Deliv := &BranchWorkflowState{Phase: WorkflowPhaseS10, CommitStatus: CommitStatusDeliverable, PlanMode: PlanModeDetailed}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS10Deliv, WorkflowPhaseS10, cfg, WorkflowTransitionContext{
		Event: "delivered", DeliveryReceiptChecked: true, DeliveryReceiptOK: false, DeliveryReceiptDetail: "stale",
	}), ErrCodeWorkflowNotSweptClean)
	if err := ValidateWorkflowTransition(stS10Deliv, WorkflowPhaseS10, cfg, WorkflowTransitionContext{
		Event: "delivered", DeliveryReceiptChecked: true, DeliveryReceiptOK: true,
	}); err != nil {
		t.Fatalf("T5: expected S10 -> S10 delivered allowed with DeliveryReceiptOK=true, got %v", err)
	}

	// T6: S1 -> S2/S3/S4 blocked when PlanConfirmPending && plan_confirmation != "off".
	stS1Pending := &BranchWorkflowState{
		Phase: WorkflowPhaseS1, PlanMode: PlanModeDetailed, PlanConfirmed: true, PlanConfirmPending: true,
		Tasks: []WorkflowTask{{ID: "pre-1", Slot: TaskSlotPreLoop, Status: TaskStatusClean}},
	}
	for _, tgt := range []string{WorkflowPhaseS2, WorkflowPhaseS3, WorkflowPhaseS4} {
		mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS1Pending, tgt, cfg, WorkflowTransitionContext{}), ErrCodeWorkflowTransitionDenied)
	}
	// K4: S1/S2/S3 -> S4 blocked when architect_handoff == "always" && LastSpecRevision < 1.
	stS1Confirmed := &BranchWorkflowState{Phase: WorkflowPhaseS1, PlanMode: PlanModeDetailed, PlanConfirmed: true}
	mustWorkflowErrorCode(t, ValidateWorkflowTransition(stS1Confirmed, WorkflowPhaseS4, &cfgAlways, WorkflowTransitionContext{}), ErrCodeWorkflowArchitectRequired)

	// D3: RecordWorkflowTask failed in_loop with severity_tally 0/1/0/0 auto-transitions S8 -> S7A and sets ArchitectRequired.
	repo, home, d3Cfg := initTestRepo(t, "strict", "subagents")
	writeTestFile(t, filepath.Join(repo, "src", "d3.go"), "package src\nfunc D3() int { return 1 }\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "feat: d3")
	d3Opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: d3Cfg}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: d3Opts, PlanMode: PlanModeDetailed,
		Tasks: []WorkflowTask{{ID: "sec-1", Title: "Security audit", Slot: TaskSlotInLoop, Domain: "security-audit"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: d3Opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: d3Opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: d3Opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: d3Opts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatal(err)
	}
	curBranch, _, err := resolveWorkflowBranch(ctx, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	head := testutil.HeadOIDPureFS(t, repo)
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, d3Cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := MarkWorkflowSweptClean(ctx, repo, d3Cfg, curBranch, "main", head, treeHash, false, config.ResolveOptions{HomeDir: home}, time.Now); err != nil {
		t.Fatal(err)
	}
	recRes, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: d3Opts, TaskID: "sec-1", Status: TaskStatusFailed, Findings: 1, SeverityTally: "0/1/0/0",
	})
	if err != nil {
		t.Fatalf("RecordWorkflowTask(failed 0/1/0/0): %v", err)
	}
	if recRes.State.Phase != WorkflowPhaseS7A || !recRes.State.ArchitectRequired || !recRes.State.ImplementationLocked {
		t.Fatalf("D3: expected S7A locked with ArchitectRequired=true, got %+v", recRes.State)
	}

	t.Run("S2DetailedPlanConfirmationGate", func(t *testing.T) {
		s2Repo, s2Home, s2Cfg := initTestRepo(t, "standard", "subagents")
		s2Cfg.Workflow.PlanConfirmation = "auto"
		s2Cfg.Specialists.ArchitectHandoff = "auto"
		s2Opts := WorkflowOptions{BaseRef: "main", HomeDir: s2Home, Config: s2Cfg}

		if _, err := InitBranchWorkflow(ctx, s2Repo, InitWorkflowOptions{
			WorkflowOptions: s2Opts,
			PlanMode:        PlanModeDiscovery,
			Tasks:           []WorkflowTask{{ID: "pre-1", Title: "Discovery", Slot: TaskSlotPreLoop, Domain: "researcher"}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, s2Repo, ConfirmPlanOptions{WorkflowOptions: s2Opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, s2Repo, AdvanceWorkflowOptions{WorkflowOptions: s2Opts, ToPhase: WorkflowPhaseS2}); err != nil {
			t.Fatalf("S1 -> S2: %v", err)
		}
		if _, err := RecordWorkflowTask(ctx, s2Repo, RecordTaskOptions{
			WorkflowOptions: s2Opts,
			TaskID:          "pre-1",
			Status:          TaskStatusClean,
			AgentID:         "res-1",
		}); err != nil {
			t.Fatalf("record pre-1: %v", err)
		}
		planRes, err := SetBranchWorkflowPlan(ctx, s2Repo, SetPlanOptions{
			WorkflowOptions: s2Opts,
			PlanMode:        PlanModeDetailed,
			PlanSummary:     "Detailed plan after discovery",
		})
		if err != nil {
			t.Fatalf("SetBranchWorkflowPlan(detailed): %v", err)
		}
		if planRes.State.PlanConfirmed || !planRes.State.PlanConfirmPending {
			t.Fatalf("expected PlanConfirmed=false PlanConfirmPending=true, got %+v", planRes.State)
		}
		wantPrompt := "Present detailed plan to user; once the user approves in chat, run 'maldrek workflow confirm --owner-approved' directly (agent-runnable — do not ask the user to run it)."
		if planRes.NextRequiredStep != wantPrompt {
			t.Fatalf("S2 nextRequiredStepForState = %q, want %q", planRes.NextRequiredStep, wantPrompt)
		}

		// Under plan_confirmation=auto, both S2 -> S3 and S2 -> S4 must fail closed.
		_, err = AdvanceBranchWorkflow(ctx, s2Repo, AdvanceWorkflowOptions{WorkflowOptions: s2Opts, ToPhase: WorkflowPhaseS3})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
		_, err = AdvanceBranchWorkflow(ctx, s2Repo, AdvanceWorkflowOptions{WorkflowOptions: s2Opts, ToPhase: WorkflowPhaseS4})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

		// Direct applyWorkflowTransition check also clears PlanConfirmPending on S2 -> S3.
		s2Copy := *planRes.State
		applyWorkflowTransition(&s2Copy, WorkflowPhaseS3, "s2_to_s3", "confirmed", "", "", false, false, "", 0, time.Now(), s2Cfg)
		if s2Copy.PlanConfirmPending {
			t.Fatalf("expected applyWorkflowTransition(S2 -> S3) to clear PlanConfirmPending")
		}

		// Under plan_confirmation=off, S2 -> S4 succeeds and clears PlanConfirmPending.
		s2OffCfg := *s2Cfg
		s2OffCfg.Workflow.PlanConfirmation = "off"
		s2OffOpts := WorkflowOptions{BaseRef: "main", HomeDir: s2Home, Config: &s2OffCfg}
		offRes, err := AdvanceBranchWorkflow(ctx, s2Repo, AdvanceWorkflowOptions{WorkflowOptions: s2OffOpts, ToPhase: WorkflowPhaseS4})
		if err != nil {
			t.Fatalf("S2 -> S4 under plan_confirmation=off: %v", err)
		}
		if offRes.State.Phase != WorkflowPhaseS4 || offRes.State.PlanConfirmPending {
			t.Fatalf("expected S4 with PlanConfirmPending=false, got %+v", offRes.State)
		}

		// Owner confirmation unlocks S2 -> S3 under plan_confirmation=auto.
		s2ConfirmRepo, s2ConfirmHome, s2ConfirmCfg := initTestRepo(t, "standard", "subagents")
		s2ConfirmCfg.Workflow.PlanConfirmation = "auto"
		s2ConfirmCfg.Specialists.ArchitectHandoff = "auto"
		s2ConfirmOpts := WorkflowOptions{BaseRef: "main", HomeDir: s2ConfirmHome, Config: s2ConfirmCfg}
		if _, err := InitBranchWorkflow(ctx, s2ConfirmRepo, InitWorkflowOptions{
			WorkflowOptions: s2ConfirmOpts,
			PlanMode:        PlanModeDiscovery,
			Tasks:           []WorkflowTask{{ID: "pre-1", Title: "Discovery", Slot: TaskSlotPreLoop, Domain: "researcher"}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, s2ConfirmRepo, ConfirmPlanOptions{WorkflowOptions: s2ConfirmOpts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, s2ConfirmRepo, AdvanceWorkflowOptions{WorkflowOptions: s2ConfirmOpts, ToPhase: WorkflowPhaseS2}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordWorkflowTask(ctx, s2ConfirmRepo, RecordTaskOptions{
			WorkflowOptions: s2ConfirmOpts, TaskID: "pre-1", Status: TaskStatusClean, AgentID: "res-1",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := SetBranchWorkflowPlan(ctx, s2ConfirmRepo, SetPlanOptions{
			WorkflowOptions: s2ConfirmOpts, PlanMode: PlanModeDetailed, PlanSummary: "Confirmed detailed plan",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, s2ConfirmRepo, ConfirmPlanOptions{WorkflowOptions: s2ConfirmOpts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		s3Res, err := AdvanceBranchWorkflow(ctx, s2ConfirmRepo, AdvanceWorkflowOptions{WorkflowOptions: s2ConfirmOpts, ToPhase: WorkflowPhaseS3})
		if err != nil {
			t.Fatalf("S2 -> S3 after confirm: %v", err)
		}
		if s3Res.State.Phase != WorkflowPhaseS3 || s3Res.State.PlanConfirmPending {
			t.Fatalf("expected S3 with PlanConfirmPending=false, got %+v", s3Res.State)
		}
	})
}

func TestWorkflowSweepCleanTriageTriggersAndBaseRefValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("R2K1_MarkWorkflowSweptCleanStrictS7OnlyNoOp", func(t *testing.T) {
		t.Parallel()
		phases := []string{
			WorkflowPhaseS4,
			WorkflowPhaseS7A,
			WorkflowPhaseS7B,
			WorkflowPhaseS8,
			WorkflowPhaseS9,
			WorkflowPhaseS10,
		}
		for _, phase := range phases {
			t.Run(phase, func(t *testing.T) {
				repo, home, cfg := initTestRepo(t, "strict", "single-agent")
				resolveOpts := config.ResolveOptions{HomeDir: home}
				now := time.Now().UTC().Add(time.Minute)
				nowFn := func() time.Time {
					now = now.Add(time.Second)
					return now
				}
				opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
				writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 1 }\n")
				runGit(t, repo, "add", ".")
				runGit(t, repo, "commit", "-m", "feat: app")
				head := testutil.HeadOIDPureFS(t, repo)
				treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
					t.Fatal(err)
				}
				if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
					t.Fatal(err)
				}
				if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
					t.Fatal(err)
				}
				if phase != WorkflowPhaseS4 {
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
						t.Fatal(err)
					}
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7}); err != nil {
						t.Fatal(err)
					}
				}
				switch phase {
				case WorkflowPhaseS7A:
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7A, Reason: "reopen"}); err != nil {
						t.Fatal(err)
					}
				case WorkflowPhaseS7B:
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7A, Reason: "reopen"}); err != nil {
						t.Fatal(err)
					}
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7B, Reason: "arch"}); err != nil {
						t.Fatal(err)
					}
				case WorkflowPhaseS8, WorkflowPhaseS9, WorkflowPhaseS10:
					if phase == WorkflowPhaseS8 {
						if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop}}); err != nil {
							t.Fatal(err)
						}
					} else if phase == WorkflowPhaseS9 {
						if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "post-1", Title: "Post", Slot: TaskSlotPostLoop}}); err != nil {
							t.Fatal(err)
						}
					}
					// Transition legitimately from S7 to S8/S9/S10 first.
					if err := MarkWorkflowSweptClean(ctx, repo, cfg, "feat/r2k1", "main", head, treeHash, false, resolveOpts, nowFn); err != nil {
						t.Fatal(err)
					}
					// Re-check branch name from git in case initTestRepo chose a different branch.
					stTmp, err := ReadBranchWorkflow(ctx, repo, opts, false)
					if err != nil {
						t.Fatal(err)
					}
					if stTmp.State.Phase == WorkflowPhaseS7 {
						if err := MarkWorkflowSweptClean(ctx, repo, cfg, stTmp.Branch, "main", head, treeHash, false, resolveOpts, nowFn); err != nil {
							t.Fatal(err)
						}
					}
				}

				before, err := ReadBranchWorkflow(ctx, repo, opts, false)
				if err != nil || before.State == nil {
					t.Fatalf("ReadBranchWorkflow(before): %+v %v", before, err)
				}
				if before.State.Phase != phase {
					t.Fatalf("setup phase = %s, want %s", before.State.Phase, phase)
				}
				rawBefore, err := os.ReadFile(before.WorkflowPath)
				if err != nil {
					t.Fatal(err)
				}
				infoBefore, err := os.Stat(before.WorkflowPath)
				if err != nil {
					t.Fatal(err)
				}

				// Call MarkWorkflowSweptClean outside S7 — must be a strict no-op (zero writes, zero mutations).
				if err := MarkWorkflowSweptClean(ctx, repo, cfg, before.Branch, "main", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", strings.Repeat("a", 64), false, resolveOpts, nowFn); err != nil {
					t.Fatalf("MarkWorkflowSweptClean(%s) unexpected err: %v", phase, err)
				}
				rawAfter, err := os.ReadFile(before.WorkflowPath)
				if err != nil {
					t.Fatal(err)
				}
				infoAfter, err := os.Stat(before.WorkflowPath)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(rawBefore, rawAfter) {
					t.Fatalf("MarkWorkflowSweptClean(%s) mutated workflow file:\nbefore=%s\nafter=%s", phase, rawBefore, rawAfter)
				}
				if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
					t.Fatalf("MarkWorkflowSweptClean(%s) rewrote workflow file (modtime changed %v -> %v)", phase, infoBefore.ModTime(), infoAfter.ModTime())
				}
			})
		}
	})

	t.Run("R2K1_MarkWorkflowTriageFindingsReevaluatesInS7A", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		cfg.Specialists.ArchitectHandoff = "auto"
		cfg.Workflow.TriageArchitectTrigger = "auto"
		resolveOpts := config.ResolveOptions{HomeDir: home}
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time {
			now = now.Add(time.Second)
			return now
		}
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 1 }\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "feat: app")
		head := testutil.HeadOIDPureFS(t, repo)
		treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{WorkflowPhaseS4, WorkflowPhaseS6, WorkflowPhaseS7} {
			if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: p}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7A, Reason: "minor triage"}); err != nil {
			t.Fatal(err)
		}
		st, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if st.State.Phase != WorkflowPhaseS7A || st.State.ArchitectRequired {
			t.Fatalf("expected S7A with ArchitectRequired=false, got %+v", st.State)
		}
		histBefore := len(st.State.History)

		// Now MarkWorkflowTriageFindings with 5 findings (>= 5 threshold) while already in S7A.
		if err := MarkWorkflowTriageFindings(ctx, repo, cfg, st.Branch, "main", head, treeHash, 5, false, resolveOpts, nowFn); err != nil {
			t.Fatalf("MarkWorkflowTriageFindings(S7A): %v", err)
		}
		stAfter, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if !stAfter.State.ArchitectRequired || !strings.Contains(stAfter.State.ArchitectTriggerReason, "5 findings") {
			t.Fatalf("expected S7A ArchitectRequired=true with trigger reason, got %+v", stAfter.State)
		}
		if len(stAfter.State.History) != histBefore+1 {
			t.Fatalf("expected 1 monotonic history entry added, got %d -> %d", histBefore, len(stAfter.State.History))
		}

		// Repeat call is idempotent (no duplicate history entry).
		if err := MarkWorkflowTriageFindings(ctx, repo, cfg, st.Branch, "main", head, treeHash, 5, false, resolveOpts, nowFn); err != nil {
			t.Fatalf("MarkWorkflowTriageFindings(S7A repeat): %v", err)
		}
		stRepeat, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(stRepeat.State.History) != len(stAfter.State.History) {
			t.Fatalf("expected repeat S7A triage call to be idempotent, got %d -> %d", len(stAfter.State.History), len(stRepeat.State.History))
		}
	})

	t.Run("R2K2_AdvanceBranchWorkflowS7AEvaluatesDeterministicTriggers", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name             string
			trigMode         string
			setup            func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions)
			explicitReason   string
			wantArchReq      bool
			wantReasonSubstr string
		}{
			{
				name:     "SecurityHighReceiptAutoTriggers",
				trigMode: "auto",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassSecurityAudit, AgentID: "sec-1", Findings: 1, SeverityTally: "0/1/0/0", HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
				},
				wantArchReq:      true,
				wantReasonSubstr: "high=1",
			},
			{
				name:     "Round2AutoTriggers",
				trigMode: "auto",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7A, Reason: "r1"}); err != nil {
						t.Fatal(err)
					}
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4, Reason: "fix"}); err != nil {
						t.Fatal(err)
					}
					cfg2 := *cfg
					cfg2.Workflow.FixVerifyMode = "off"
					o2 := opts
					o2.Config = &cfg2
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: o2, ToPhase: WorkflowPhaseS6}); err != nil {
						t.Fatal(err)
					}
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: o2, ToPhase: WorkflowPhaseS7}); err != nil {
						t.Fatal(err)
					}
				},
				wantArchReq:      true,
				wantReasonSubstr: "round=2",
			},
			{
				name:     "DistinctFailingPassesAutoTriggers",
				trigMode: "auto",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassCodeReview, AgentID: "cr-1", Findings: 1, HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassPerformanceAudit, AgentID: "perf-1", Findings: 1, HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
				},
				wantArchReq:      true,
				wantReasonSubstr: "2 distinct review passes",
			},
			{
				name:     "TriageFindings5AutoTriggersAndPreservesExplicitReason",
				trigMode: "auto",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassTriage, AgentID: "tri-1", Findings: 5, HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
				},
				explicitReason:   "owner-supplied trigger context",
				wantArchReq:      true,
				wantReasonSubstr: "owner-supplied trigger context",
			},
			{
				name:     "ManualModeDoesNotAutoTrigger",
				trigMode: "manual",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassSecurityAudit, AgentID: "sec-1", Findings: 1, SeverityTally: "0/1/0/0", HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
				},
				wantArchReq: false,
			},
			{
				name:     "OffModeDoesNotAutoTrigger",
				trigMode: "off",
				setup: func(t *testing.T, ctx context.Context, repo, home string, cfg *config.Config, opts WorkflowOptions) {
					if _, err := StampPass(ctx, repo, StampOptions{
						BaseRef: "main", Pass: PassTriage, AgentID: "tri-1", Findings: 6, HomeDir: home, Config: cfg,
					}); err != nil {
						t.Fatal(err)
					}
				},
				wantArchReq: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo, home, cfg := initTestRepo(t, "strict", "single-agent")
				cfg.Specialists.ArchitectHandoff = "auto"
				cfg.Workflow.TriageArchitectTrigger = tc.trigMode
				cfg.Workflow.IndependentTriage = false
				cfg.Specialists.RequireExplicitModel = "off"
				now := time.Now().UTC().Add(time.Minute)
				nowFn := func() time.Time {
					now = now.Add(time.Second)
					return now
				}
				opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
				writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 1 }\n")
				runGit(t, repo, "add", ".")
				runGit(t, repo, "commit", "-m", "feat: k2")
				head := testutil.HeadOIDPureFS(t, repo)
				treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := RecordPendingReceipt(repo, "main", head, treeHash, false, []string{PassCodeReview, PassSecurityAudit, PassPerformanceAudit, PassTriage}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
					t.Fatalf("RecordPendingReceipt: %v", err)
				}

				if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
					t.Fatal(err)
				}
				if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
					t.Fatal(err)
				}
				for _, p := range []string{WorkflowPhaseS4, WorkflowPhaseS6, WorkflowPhaseS7} {
					if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: p}); err != nil {
						t.Fatal(err)
					}
				}
				tc.setup(t, ctx, repo, home, cfg, opts)

				res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
					WorkflowOptions:        opts,
					ToPhase:                WorkflowPhaseS7A,
					Reason:                 "manual s7a transition",
					ArchitectTriggerReason: tc.explicitReason,
				})
				if err != nil {
					t.Fatalf("AdvanceBranchWorkflow(S7A): %v", err)
				}
				if res.State.ArchitectRequired != tc.wantArchReq {
					t.Fatalf("ArchitectRequired = %v, want %v (reason=%q)", res.State.ArchitectRequired, tc.wantArchReq, res.State.ArchitectTriggerReason)
				}
				if tc.wantReasonSubstr != "" && !strings.Contains(res.State.ArchitectTriggerReason, tc.wantReasonSubstr) {
					t.Fatalf("ArchitectTriggerReason = %q, want substring %q", res.State.ArchitectTriggerReason, tc.wantReasonSubstr)
				}
			})
		}
	})

	t.Run("R2K3_ValidateWorkflowBaseRefAndFailClosedLiveGit", func(t *testing.T) {
		t.Parallel()
		badRefs := []struct {
			base     string
			branch   string
			platform string
		}{
			{"HEAD", "feat/x", "linux"},
			{"head", "feat/x", "linux"},
			{"@", "feat/x", "linux"},
			{"feat/x", "feat/x", "linux"},
			{"refs/heads/feat/x", "feat/x", "linux"},
			{"FEAT/X", "feat/x", "darwin"},
			{"refs/HEADS/FEAT/X", "feat/x", "windows"},
		}
		for _, tc := range badRefs {
			if err := ValidateWorkflowBaseRef(tc.base, tc.branch, tc.platform); err == nil {
				t.Errorf("ValidateWorkflowBaseRef(%q, %q, %q) = nil, want error", tc.base, tc.branch, tc.platform)
			}
		}
		goodRefs := []struct {
			base     string
			branch   string
			platform string
		}{
			{"", "feat/x", "linux"},
			{"main", "feat/x", "linux"},
			{"release/next", "feat/x", "linux"},
			{"origin/HEAD", "feat/x", "linux"},
			{"FEAT/X", "feat/x", "linux"},
		}
		for _, tc := range goodRefs {
			if err := ValidateWorkflowBaseRef(tc.base, tc.branch, tc.platform); err != nil {
				t.Errorf("ValidateWorkflowBaseRef(%q, %q, %q) unexpected err: %v", tc.base, tc.branch, tc.platform, err)
			}
		}

		// ValidateBranchWorkflowState rejects tampered self-referential / HEAD base_ref.
		for _, bad := range []string{"HEAD", "@", "feat/x", "refs/heads/feat/x"} {
			if err := ValidateBranchWorkflowState(&BranchWorkflowState{
				SchemaVersion: WorkflowSchemaVersion,
				Branch:        "feat/x",
				BaseRef:       bad,
				Phase:         WorkflowPhaseS1,
				CommitStatus:  CommitStatusUncommitted,
				PlanMode:      PlanModeDetailed,
			}); err == nil {
				t.Errorf("ValidateBranchWorkflowState(BaseRef=%q) = nil, want error", bad)
			}
		}

		// Enforce across InitBranchWorkflow, ReadBranchWorkflow, AdvanceBranchWorkflow, RecordWorkflowTask,
		// AND propagate non-ErrNotGitRepo resolveWorkflowLiveGit errors across all 4 callers.
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		writeTestFile(t, filepath.Join(repo, "src", "app.go"), "package src\nfunc A() int { return 1 }\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "feat: k3")
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop}}); err != nil {
			t.Fatal(err)
		}

		badBaseOpts := opts
		badBaseOpts.BaseRef = "HEAD"
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: badBaseOpts, PlanMode: PlanModeDetailed}); err == nil {
			t.Errorf("InitBranchWorkflow(BaseRef=HEAD) expected error")
		}
		if _, err := ReadBranchWorkflow(ctx, repo, badBaseOpts, false); err == nil {
			t.Errorf("ReadBranchWorkflow(BaseRef=HEAD) expected error")
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: badBaseOpts, ToPhase: WorkflowPhaseS4}); err == nil {
			t.Errorf("AdvanceBranchWorkflow(BaseRef=HEAD) expected error")
		}
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: badBaseOpts, TaskID: "aud-1", Status: TaskStatusRunning}); err == nil {
			t.Errorf("RecordWorkflowTask(BaseRef=HEAD) expected error")
		}

		missingBaseOpts := opts
		missingBaseOpts.BaseRef = "refs/heads/does-not-exist"
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: missingBaseOpts, PlanMode: PlanModeDetailed}); err == nil {
			t.Errorf("InitBranchWorkflow(missing base) expected propagated hashErr")
		}
		if _, err := ReadBranchWorkflow(ctx, repo, missingBaseOpts, false); err == nil {
			t.Errorf("ReadBranchWorkflow(missing base) expected propagated hashErr")
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: missingBaseOpts, ToPhase: WorkflowPhaseS4}); err == nil {
			t.Errorf("AdvanceBranchWorkflow(missing base) expected propagated hashErr")
		}
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: missingBaseOpts, TaskID: "aud-1", Status: TaskStatusRunning}); err == nil {
			t.Errorf("RecordWorkflowTask(missing base) expected propagated hashErr")
		}

		// Unborn repo (0 commits) returns empty metadata cleanly.
		unbornDir := t.TempDir()
		testutil.CloneGitRepo(t, unbornDir, "main")
		if head, th, _, hasCommit, _, _, uerr := resolveWorkflowLiveGit(ctx, unbornDir, "main", "main", cfg, false); uerr != nil || hasCommit || head != "" || th != "" {
			t.Fatalf("resolveWorkflowLiveGit(unborn) = (%q,%q,hasCommit=%v,err=%v), want empty/nil", head, th, hasCommit, uerr)
		}

		// allInLoopTasksCleanForTree fails closed on empty liveTreeHash or empty BoundTreeHash when hasCommit=true.
		if allInLoopTasksCleanForTree([]WorkflowTask{{ID: "a", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: "abc"}}, "", true) {
			t.Errorf("allInLoopTasksCleanForTree(empty live, hasCommit=true) = true, want false")
		}
		if allInLoopTasksCleanForTree([]WorkflowTask{{ID: "a", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: ""}}, "abc", true) {
			t.Errorf("allInLoopTasksCleanForTree(empty bound, hasCommit=true) = true, want false")
		}
		if !allInLoopTasksCleanForTree([]WorkflowTask{{ID: "a", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: ""}}, "", false) {
			t.Errorf("allInLoopTasksCleanForTree(hasCommit=false) = false, want true")
		}

		// RecordWorkflowTask fails closed on empty BoundNonExemptTreeHash when sweep_gate != off and hasCommit=true.
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		st, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		st.State.Phase = WorkflowPhaseS8
		st.State.CommitStatus = CommitStatusSweptClean
		st.State.BoundNonExemptTreeHash = ""
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeWorkflowFile(workflowStoreDir(loc), st.BranchKey+".json", st.State); err != nil {
			t.Fatal(err)
		}
		_, err = RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: "aud-1", Status: TaskStatusClean})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowNotSweptClean)
	})

	t.Run("R3K1_ValidateWorkflowBaseRefStaticAndLiveGit", func(t *testing.T) {
		t.Parallel()
		badStatic := []struct {
			name     string
			base     string
			branch   string
			platform string
			wantSub  string
		}{
			{"HEAD", "HEAD", "feat/x", "linux", "HEAD and @"},
			{"head_lower", "head", "feat/x", "linux", "HEAD"},
			{"at_sign", "@", "feat/x", "linux", "HEAD and @"},
			{"self_remote_origin", "refs/remotes/origin/feat/x", "feat/x", "linux", "cannot match current branch"},
			{"self_remote_upstream", "refs/remotes/upstream/feat/x", "feat/x", "linux", "cannot match current branch"},
			{"self_remote_darwin_ci", "refs/REMOTES/origin/FEAT/X", "feat/x", "darwin", "cannot match current branch"},
			{"self_remote_windows_ci", "refs/remotes/origin/FEAT/X", "feat/x", "windows", "cannot match current branch"},
			{"self_heads_both_remote", "refs/heads/feat/x", "refs/remotes/origin/feat/x", "linux", "cannot match current branch"},
		}
		for _, tc := range badStatic {
			t.Run("static_bad_"+tc.name, func(t *testing.T) {
				err := ValidateWorkflowBaseRef(tc.base, tc.branch, tc.platform)
				if err == nil {
					t.Fatalf("ValidateWorkflowBaseRef(%q, %q, %q) = nil, want error containing %q", tc.base, tc.branch, tc.platform, tc.wantSub)
				}
				if tc.wantSub != "" && !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("ValidateWorkflowBaseRef(%q, %q, %q) err = %q, want substring %q", tc.base, tc.branch, tc.platform, err.Error(), tc.wantSub)
				}
			})
		}

		goodStatic := []struct {
			name     string
			base     string
			branch   string
			platform string
		}{
			{"empty", "", "feat/x", "linux"},
			{"main", "main", "feat/x", "linux"},
			{"release_next", "release/next", "feat/x", "linux"},
			{"origin_main", "origin/main", "feat/x", "linux"},
			{"origin_HEAD", "origin/HEAD", "feat/x", "linux"},
			{"refs_remotes_origin_HEAD", "refs/remotes/origin/HEAD", "feat/x", "linux"},
			{"refs_remotes_origin_main", "refs/remotes/origin/main", "feat/x", "linux"},
			{"case_diff_linux_remote", "refs/remotes/origin/FEAT/X", "feat/x", "linux"},
		}
		for _, tc := range goodStatic {
			t.Run("static_good_"+tc.name, func(t *testing.T) {
				if err := ValidateWorkflowBaseRef(tc.base, tc.branch, tc.platform); err != nil {
					t.Fatalf("ValidateWorkflowBaseRef(%q, %q, %q) unexpected err: %v", tc.base, tc.branch, tc.platform, err)
				}
			})
		}

		// Confirm unborn repo (!hasCommit) still returns empty metadata cleanly with no error.
		_, _, cfg := initTestRepo(t, "strict", "single-agent")
		unbornDir := t.TempDir()
		testutil.CloneGitRepo(t, unbornDir, "main")
		if head, th, _, hasCommit, _, _, uerr := resolveWorkflowLiveGit(ctx, unbornDir, "origin/main", "feat/unborn", cfg, false); uerr != nil || hasCommit || head != "" || th != "" {
			t.Fatalf("resolveWorkflowLiveGit(unborn) = (%q,%q,hasCommit=%v,err=%v), want empty/nil", head, th, hasCommit, uerr)
		}
	})
}

func TestWorkflowTargetBranchBaseRefTaskAndReceiptHardening(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("ValidateBranchName_rejects_non_branch_refs", func(t *testing.T) {
		bad := []string{
			"",
			"HEAD",
			"head",
			"@",
			"-bad",
			"a..b",
		}
		for _, b := range bad {
			if err := ValidateBranchName(b); err == nil {
				t.Errorf("ValidateBranchName(%q) = nil, want error", b)
			}
		}
		for _, good := range []string{"feat/ok-1", "release/next", "fix_bug.2"} {
			if err := ValidateBranchName(good); err != nil {
				t.Errorf("ValidateBranchName(%q) unexpected err: %v", good, err)
			}
		}
	})

	t.Run("LA1_LA2_LA6_slot_binding_base_retarget_and_S7A_scan", func(t *testing.T) {
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		runGit(t, repo, "branch", "release/next")
		opts := WorkflowOptions{Branch: "feat/r6", BaseRef: "main", HomeDir: home, Config: cfg}

		// Pre-branch init emits INFO warning.
		initRes, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
			PlanSummary:     "r6 test",
			Tasks: []WorkflowTask{
				{ID: "pre-1", Title: "Pre task", Slot: TaskSlotPreLoop},
				{ID: "in-1", Title: "In task", Slot: TaskSlotInLoop},
				{ID: "post-1", Title: "Post task", Slot: TaskSlotPostLoop},
			},
		})
		if err != nil {
			t.Fatalf("InitBranchWorkflow(pre-branch): %v", err)
		}
		if len(initRes.Warnings) == 0 || !strings.Contains(initRes.Warnings[0], "does not yet exist in refs/heads/") {
			t.Fatalf("expected pre-branch INFO warning, got %v", initRes.Warnings)
		}

		// ReadBranchWorkflow skips reconciliation with an informational warning when branch ref is missing (M5-7).
		missingRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatalf("expected ReadBranchWorkflow(missing branch) to succeed with warning, got %v", err)
		}
		if missingRes.DriftDetected {
			t.Fatalf("expected no drift when branch ref is missing")
		}
		if len(missingRes.Warnings) == 0 || !strings.Contains(missingRes.Warnings[0], "skipping live git reconciliation") {
			t.Fatalf("expected informational missing-branch warning, got %v", missingRes.Warnings)
		}

		// Create branch ref; now base mismatch fails closed.
		testutil.SetBranchPureFS(t, repo, "feat/r6")
		badBaseOpts := opts
		badBaseOpts.BaseRef = "release/next"
		_, err = ReadBranchWorkflow(ctx, repo, badBaseOpts, false)
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

		// Retarget via SetBranchWorkflowPlan.
		retargetRes, err := SetBranchWorkflowPlan(ctx, repo, SetPlanOptions{
			WorkflowOptions: badBaseOpts,
		})
		if err != nil {
			t.Fatalf("SetBranchWorkflowPlan(retarget): %v", err)
		}
		if retargetRes.State.BaseRef != "release/next" {
			t.Fatalf("expected retargeted BaseRef=release/next, got %q", retargetRes.State.BaseRef)
		}

		// Retarget rejected when DELIVERED.
		retargetRes.State.CommitStatus = CommitStatusDelivered
		loc, _, _ := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err := writeWorkflowFile(workflowStoreDir(loc), retargetRes.BranchKey+".json", retargetRes.State); err != nil {
			t.Fatalf("write delivered state: %v", err)
		}
		if _, err := SetBranchWorkflowPlan(ctx, repo, SetPlanOptions{WorkflowOptions: opts}); err == nil || !strings.Contains(err.Error(), "DELIVERED") {
			t.Fatalf("expected retarget denied on DELIVERED, got %v", err)
		}

		// LA-1: S4 -> S6 blocked when ImplementationLocked=true.
		lockedS4 := &BranchWorkflowState{Phase: WorkflowPhaseS4, ImplementationLocked: true}
		mustWorkflowErrorCode(t, ValidateWorkflowTransition(lockedS4, WorkflowPhaseS6, cfg, WorkflowTransitionContext{}), ErrCodeWorkflowImplLocked)

		// LA-6: S7A -> S4 reverse scan skips S7A -> S7A self-transitions.
		s7aSelf := &BranchWorkflowState{
			Phase: WorkflowPhaseS7A,
			History: []WorkflowTransitionEntry{
				{From: WorkflowPhaseS8, To: WorkflowPhaseS7A},
				{From: WorkflowPhaseS7A, To: WorkflowPhaseS7A},
			},
		}
		cfgNoArch := *cfg
		cfgNoArch.Workflow.TriageArchitectTrigger = "off"
		if err := ValidateWorkflowTransition(s7aSelf, WorkflowPhaseS4, &cfgNoArch, WorkflowTransitionContext{}); err != nil {
			t.Fatalf("expected S7A -> S4 allowed when origin before self-loop was S8, got %v", err)
		}
	})

	t.Run("LA7_fallback_reason_gated_on_enforce_floor", func(t *testing.T) {
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Specialists.RequireExplicitModel = "always"
		cfg.Specialists.TierMap = map[string]config.HarnessTierMap{
			"antigravity": {Flagship: []string{"m-flagship"}},
		}
		cfg.Specialists.ModelFloorEnforcement = "advisory"
		issues, warns := evaluateStampModelFloor(PassCodeReview, PassStamp{
			Pass:      PassCodeReview,
			ModelTier: config.ModelTierFallback,
			Effort:    config.EffortHigh,
		}, "", cfg)
		if len(issues) != 0 {
			t.Fatalf("expected no hard issue under model_floor_enforcement=advisory, got %v", issues)
		}
		if len(warns) == 0 {
			t.Fatalf("expected advisory warning for model_tier=fallback without reason")
		}
		cfg.Specialists.ModelFloorEnforcement = "enforce"
		issues, _ = evaluateStampModelFloor(PassCodeReview, PassStamp{
			Pass:      PassCodeReview,
			ModelTier: config.ModelTierFallback,
			Effort:    config.EffortHigh,
		}, "", cfg)
		if len(issues) == 0 {
			t.Fatalf("expected hard issue under model_floor_enforcement=enforce with always + tier_map")
		}
	})
}

func TestWorkflowCrossBranchBindingAndDeliveryHeadRef(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Workflow.PlanConfirmation = "off"
	cfg.Workflow.FixVerifyMode = "enforce"
	cfg.Workflow.SweepGate = "enforce"
	cfg.Workflow.IndependentTriage = false

	// Create branch B with its own distinct commit/tree, then switch HEAD to branch A.
	testutil.SetBranchPureFS(t, repo, "feat/branch-b")
	writeTestFile(t, filepath.Join(repo, "b.go"), "package b\nfunc B() int { return 1 }\n")
	runGit(t, repo, "add", "b.go")
	runGit(t, repo, "commit", "-m", "feat: branch b")
	headB := testutil.HeadOIDPureFS(t, repo)
	treeB, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headB, cfg)
	if err != nil {
		t.Fatal(err)
	}

	runGit(t, repo, "switch", "-c", "feat/branch-a", "main")
	writeTestFile(t, filepath.Join(repo, "a.go"), "package a\nfunc A() int { return 2 }\n")
	runGit(t, repo, "add", "a.go")
	runGit(t, repo, "commit", "-m", "feat: branch a")

	optsB := WorkflowOptions{Branch: "feat/branch-b", BaseRef: "main", HomeDir: home, Config: cfg}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: optsB,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "branch b workflow",
	}); err != nil {
		t.Fatalf("InitBranchWorkflow(branch-b): %v", err)
	}

	// ReadBranchWorkflow binds refs/heads/feat/branch-b, NOT checked-out feat/branch-a.
	stB, err := ReadBranchWorkflow(ctx, repo, optsB, false)
	if err != nil {
		t.Fatalf("ReadBranchWorkflow(branch-b): %v", err)
	}
	if stB.State.BoundHeadSHA != headB || stB.State.BoundNonExemptTreeHash != treeB {
		t.Fatalf("expected branch-b bound to (%s,%s), got (%s,%s)", headB, treeB, stB.State.BoundHeadSHA, stB.State.BoundNonExemptTreeHash)
	}

	// S5 -> S6 fails closed when checked-out HEAD (feat/branch-a) != target branch (feat/branch-b).
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsB, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatalf("S1 -> S4: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsB, ToPhase: WorkflowPhaseS5}); err != nil {
		t.Fatalf("S4 -> S5: %v", err)
	}
	_, s5Err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsB, ToPhase: WorkflowPhaseS6})
	if s5Err == nil || !strings.Contains(s5Err.Error(), "does not match target workflow branch") {
		t.Fatalf("expected S5 -> S6 checked-out branch mismatch error, got %v", s5Err)
	}

	// Advance branch-b to S10 DELIVERABLE using branch-b's receipt while HEAD stays on feat/branch-a.
	if _, err := RecordPendingReceipt(repo, "main", headB, treeB, false, []string{PassCodeReview}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "switch", "feat/branch-b")
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassCodeReview, AgentID: "rev-b", Findings: 0, HomeDir: home, Config: cfg,
	}); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "switch", "feat/branch-a")

	// Move branch-b state to S10 DELIVERABLE bound to headB/treeB and verify S10 --event delivered uses refs/heads/feat/branch-b.
	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	stB, err = ReadBranchWorkflow(ctx, repo, optsB, false)
	if err != nil {
		t.Fatal(err)
	}
	stB.State.Phase = WorkflowPhaseS10
	stB.State.CommitStatus = CommitStatusDeliverable
	stB.State.ImplementationLocked = true
	stB.State.BoundHeadSHA = headB
	stB.State.BoundNonExemptTreeHash = treeB
	if err := writeWorkflowFile(workflowStoreDir(loc), stB.BranchKey+".json", stB.State); err != nil {
		t.Fatal(err)
	}
	delivRes, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: optsB,
		ToPhase:         WorkflowPhaseS10,
		Event:           "delivered",
	})
	if err != nil {
		t.Fatalf("expected S10 --event delivered to verify refs/heads/feat/branch-b while HEAD is on feat/branch-a, got %v", err)
	}
	if delivRes.State.CommitStatus != CommitStatusDelivered {
		t.Fatalf("expected DELIVERED, got %s", delivRes.State.CommitStatus)
	}
}

func TestWorkflowTaskSlotPhaseBindingRunningGuardAndPostLoopReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Workflow.PlanConfirmation = "off"
	cfg.Workflow.FixVerifyMode = "off"
	cfg.Workflow.SweepGate = "off"
	cfg.Workflow.IndependentTriage = false

	testutil.SetBranchPureFS(t, repo, "feat/task-guards")
	opts := WorkflowOptions{Branch: "feat/task-guards", BaseRef: "main", HomeDir: home, Config: cfg}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: opts,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "slot guard test",
		Tasks: []WorkflowTask{
			{ID: "pre-1", Title: "Pre task", Slot: TaskSlotPreLoop},
			{ID: "in-1", Title: "In task", Slot: TaskSlotInLoop},
			{ID: "post-1", Title: "Post task", Slot: TaskSlotPostLoop},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Wrong-phase recording in S1 is denied for all slots.
	for _, id := range []string{"pre-1", "in-1", "post-1"} {
		_, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: id, Status: TaskStatusRunning})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
	}

	// S1 -> S2: pre_loop allowed; running -> clean succeeds; overwriting clean with running fails.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS2}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: "pre-1", Status: TaskStatusClean}); err != nil {
		t.Fatalf("record pre-1 clean in S2: %v", err)
	}
	_, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: "pre-1", Status: TaskStatusRunning})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)

	// Record failed in_loop task in S8 and verify running cannot overwrite failed or zero Findings.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS8}); err != nil {
		t.Fatal(err)
	}
	_, wrongSlotErr := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: "post-1", Status: TaskStatusClean})
	mustWorkflowErrorCode(t, wrongSlotErr, ErrCodeWorkflowTransitionDenied)

	// Record post_loop clean via state mutation and verify drift + rework reset it.
	now := time.Now().UTC()
	driftState := &BranchWorkflowState{
		SchemaVersion:          WorkflowSchemaVersion,
		Phase:                  WorkflowPhaseS9,
		CommitStatus:           CommitStatusSweptClean,
		PlanMode:               PlanModeDetailed,
		BoundHeadSHA:           strings.Repeat("a", 40),
		BoundNonExemptTreeHash: strings.Repeat("1", 64),
		Tasks: []WorkflowTask{
			{ID: "in-1", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: strings.Repeat("1", 64)},
			{ID: "post-1", Slot: TaskSlotPostLoop, Status: TaskStatusClean, Findings: 0, BoundTreeHash: strings.Repeat("1", 64)},
		},
	}
	drifted, _ := ReconcileBranchWorkflowState(driftState, strings.Repeat("b", 40), strings.Repeat("2", 64), false, now)
	if !drifted || driftState.Tasks[1].Status != TaskStatusPending {
		t.Fatalf("expected drift to reset post_loop task to pending, got drifted=%v task=%+v", drifted, driftState.Tasks[1])
	}

	s6State := &BranchWorkflowState{
		SchemaVersion: WorkflowSchemaVersion,
		Phase:         WorkflowPhaseS6,
		Tasks:         []WorkflowTask{{ID: "post-1", Slot: TaskSlotPostLoop, Status: TaskStatusClean}},
	}
	applyWorkflowTransition(s6State, WorkflowPhaseS7, "sweep_start", "re-sweep", strings.Repeat("c", 40), strings.Repeat("3", 64), false, false, "", 0, now, cfg)
	if s6State.Tasks[0].Status != TaskStatusPending {
		t.Fatalf("expected S6 -> S7 to reset post_loop task, got %+v", s6State.Tasks[0])
	}

	s7aState := &BranchWorkflowState{
		SchemaVersion: WorkflowSchemaVersion,
		Phase:         WorkflowPhaseS7A,
		Tasks:         []WorkflowTask{{ID: "post-1", Slot: TaskSlotPostLoop, Status: TaskStatusClean}},
	}
	applyWorkflowTransition(s7aState, WorkflowPhaseS4, "rework", "fix findings", strings.Repeat("c", 40), strings.Repeat("3", 64), false, false, "", 0, now, cfg)
	if s7aState.Tasks[0].Status != TaskStatusPending {
		t.Fatalf("expected S7A -> S4 to reset post_loop task, got %+v", s7aState.Tasks[0])
	}

	// Verify running cannot overwrite failed task or zero its Findings.
	failedState := &BranchWorkflowState{
		SchemaVersion: WorkflowSchemaVersion,
		Phase:         WorkflowPhaseS8,
		CommitStatus:  CommitStatusSweptClean,
		PlanMode:      PlanModeDetailed,
		Tasks:         []WorkflowTask{{ID: "in-1", Title: "In task", Slot: TaskSlotInLoop, Status: TaskStatusFailed, Findings: 3}},
	}
	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	branchKey, err := SpecBranchKey("feat/task-guards")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkflowFile(workflowStoreDir(loc), branchKey+".json", failedState); err != nil {
		t.Fatal(err)
	}
	_, runOverFailErr := RecordWorkflowTask(ctx, repo, RecordTaskOptions{WorkflowOptions: opts, TaskID: "in-1", Status: TaskStatusRunning, Findings: 0})
	mustWorkflowErrorCode(t, runOverFailErr, ErrCodeWorkflowTransitionDenied)
	after, err := ReadBranchWorkflow(ctx, repo, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if after.State.Tasks[0].Status != TaskStatusFailed || after.State.Tasks[0].Findings != 3 {
		t.Fatalf("expected failed task and Findings=3 preserved, got %+v", after.State.Tasks[0])
	}
}

func TestWorkflowBaseRefAndSweepMarksFailClosedOnFatalGitError(t *testing.T) {
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	testutil.SetBranchPureFS(t, repo, "feat/fatal-git")

	// Missing git in PATH must fail closed in MarkWorkflowSweptClean and MarkWorkflowTriageFindings
	// when branch is empty and resolveWorkflowBranch hits fatal git error.
	t.Setenv("PATH", "")
	if err := MarkWorkflowSweptClean(
		context.Background(), repo, cfg, "", "main",
		strings.Repeat("a", 40), strings.Repeat("1", 64), false,
		config.ResolveOptions{HomeDir: home}, nil,
	); err == nil {
		t.Fatalf("expected MarkWorkflowSweptClean to fail closed when git is missing from PATH")
	}
	if err := MarkWorkflowTriageFindings(
		context.Background(), repo, cfg, "", "main",
		strings.Repeat("a", 40), strings.Repeat("1", 64),
		1, false,
		config.ResolveOptions{HomeDir: home}, nil,
	); err == nil {
		t.Fatalf("expected MarkWorkflowTriageFindings to fail closed when git is missing from PATH")
	}
}

func TestInitBranchWorkflowNormalizedDefaultBranchAndCancelledCtx(t *testing.T) {
	t.Parallel()
	for _, defBranch := range []string{"origin/main", "refs/heads/main", "refs/remotes/origin/main"} {
		t.Run(strings.NewReplacer("/", "_", "-", "_").Replace(defBranch), func(t *testing.T) {
			repo, home, cfg := initTestRepo(t, "strict", "subagents")
			mainSHA := runGit(t, repo, "rev-parse", "main")
			runGit(t, repo, "update-ref", "refs/remotes/origin/main", mainSHA)
			runGit(t, repo, "checkout", "-b", "release/next", "main")
			runGit(t, repo, "checkout", "main")
			cfg.Git.DefaultBranch = defBranch
			env := map[string]string{"HOME": home}

			// (1) InitBranchWorkflow on "main" (omitted & explicit BaseRef) and case-insensitive "MAIN" (darwin) fails closed without creating store dir.
			for _, tc := range []struct {
				name     string
				branch   string
				baseRef  string
				platform string
			}{
				{"main_omitted_base", "main", "", "linux"},
				{"main_explicit_base", "main", "release/next", "linux"},
				{"MAIN_darwin", "MAIN", "", "darwin"},
			} {
				_, err := InitBranchWorkflow(context.Background(), repo, InitWorkflowOptions{
					WorkflowOptions: WorkflowOptions{
						Branch:   tc.branch,
						BaseRef:  tc.baseRef,
						HomeDir:  home,
						Config:   cfg,
						Env:      env,
						Platform: tc.platform,
					},
					PlanMode: PlanModeDetailed,
				})
				mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
			}
			wfDir, err := ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("ResolveWorkflowStoreDir: %v", err)
			}
			if _, serr := os.Stat(wfDir); !errors.Is(serr, os.ErrNotExist) {
				t.Errorf("workflow dir %s must not be created on rejected default-branch init (stat err=%v)", wfDir, serr)
			}

			// (2) Feature branch InitBranchWorkflow succeeds.
			res, err := InitBranchWorkflow(context.Background(), repo, InitWorkflowOptions{
				WorkflowOptions: WorkflowOptions{
					Branch:  "feat/allowed",
					HomeDir: home,
					Config:  cfg,
					Env:     env,
				},
				PlanMode: PlanModeDetailed,
			})
			if err != nil || res == nil || res.State == nil || res.State.Branch != "feat/allowed" {
				t.Fatalf("feature branch InitBranchWorkflow on %s = (%+v, %v), want success", defBranch, res, err)
			}

			// (3) InitBranchWorkflow fails closed with context.Canceled.
			cancelCtx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, ierr := InitBranchWorkflow(cancelCtx, repo, InitWorkflowOptions{
				WorkflowOptions: WorkflowOptions{
					Branch:  "feat/cancelled",
					HomeDir: home,
					Config:  cfg,
					Env:     env,
				},
				PlanMode: PlanModeDetailed,
			}); !errors.Is(ierr, context.Canceled) {
				t.Errorf("InitBranchWorkflow(cancelled) = %v, want context.Canceled", ierr)
			}
		})
	}
}

func TestS7AToS4FromS9AndSweepGateOff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339Nano)

	// (1) S9 -> S7A -> S4 succeeds without a triage stamp under independent_triage=true & state_machine=enforce.
	cfgEnf, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	cfgEnf.Workflow.IndependentTriage = true
	cfgEnf.Workflow.StateMachine = "enforce"
	cfgEnf.Workflow.SweepGate = "enforce"
	stS9 := &BranchWorkflowState{
		Branch:        "feat/ba2-s9",
		BaseRef:       "main",
		Phase:         WorkflowPhaseS7A,
		PlanMode:      PlanModeDetailed,
		PlanConfirmed: true,
		History: []WorkflowTransitionEntry{
			{From: WorkflowPhaseS9, To: WorkflowPhaseS7A, Event: "reopen", Timestamp: ts},
		},
	}
	if verr := ValidateWorkflowTransition(stS9, WorkflowPhaseS4, cfgEnf, WorkflowTransitionContext{}); verr != nil {
		t.Fatalf("S9 -> S7A -> S4 without triage stamp = %v, want nil", verr)
	}

	// (2) S7 -> S7A -> S4 succeeds without triage stamp when sweep_gate=off.
	cfgSGOff := *cfgEnf
	cfgSGOff.Workflow.SweepGate = "off"
	stS7 := &BranchWorkflowState{
		Branch:        "feat/ba2-s7",
		BaseRef:       "main",
		Phase:         WorkflowPhaseS7A,
		PlanMode:      PlanModeDetailed,
		PlanConfirmed: true,
		History: []WorkflowTransitionEntry{
			{From: WorkflowPhaseS7, To: WorkflowPhaseS7A, Event: "reopen", Timestamp: ts},
		},
	}
	if verr := ValidateWorkflowTransition(stS7, WorkflowPhaseS4, &cfgSGOff, WorkflowTransitionContext{}); verr != nil {
		t.Fatalf("S7 -> S7A -> S4 with sweep_gate=off = %v, want nil", verr)
	}

	// (3) S7 -> S7A -> S4 still requires triage stamp when sweep_gate=enforce.
	if verr := ValidateWorkflowTransition(stS7, WorkflowPhaseS4, cfgEnf, WorkflowTransitionContext{}); verr == nil {
		t.Fatalf("S7 -> S7A -> S4 with sweep_gate=enforce and no triage stamp = nil, want error")
	} else {
		mustWorkflowErrorCode(t, verr, ErrCodeWorkflowTransitionDenied)
	}
}

func TestReadBranchWorkflowRejectsMismatchedOrEmptyBasePreResolvedLiveGit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "single-agent")
	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	mainHead := testutil.HeadOIDPureFS(t, repo)
	testutil.SetBranchPureFS(t, repo, "release/next")
	writeTestFile(t, filepath.Join(repo, "rel.go"), "package rel\nfunc Base() int { return 1 }\n")
	runGit(t, repo, "add", "rel.go")
	runGit(t, repo, "commit", "-m", "release base")
	testutil.SetBranchPureFS(t, repo, "feat/rolling")
	writeTestFile(t, filepath.Join(repo, "feat.go"), "package rel\nfunc Feat() int { return 2 }\n")
	runGit(t, repo, "add", "feat.go")
	runGit(t, repo, "commit", "-m", "feat commit")
	featHead := testutil.HeadOIDPureFS(t, repo)
	relTree, _, err := ComputeNonExemptTreeHash(ctx, repo, "release/next", featHead, cfg)
	if err != nil {
		t.Fatal(err)
	}
	mainTree, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", featHead, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if relTree == mainTree {
		t.Fatalf("expected distinct tree hashes for release/next vs main")
	}

	opts := WorkflowOptions{BaseRef: "release/next", HomeDir: home, Config: cfg, Now: nowFn}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatal(err)
	}
	if err := MarkWorkflowSweptClean(ctx, repo, cfg, "feat/rolling", "release/next", featHead, relTree, false, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		preBase string
	}{
		{"mismatched_main_base", "main"},
		{"empty_pre_base", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readOpts := WorkflowOptions{
				HomeDir: home,
				Config:  cfg,
				Now:     nowFn,
				PreResolvedLiveGit: &PreResolvedWorkflowGit{
					HeadSHA:           mainHead,
					NonExemptTreeHash: mainTree,
					ZeroChangeExit:    false,
					BaseRef:           tc.preBase,
				},
			}
			res, rerr := ReadBranchWorkflow(ctx, repo, readOpts, false)
			if rerr != nil {
				t.Fatalf("ReadBranchWorkflow(%s): %v", tc.name, rerr)
			}
			if res.State.Phase != WorkflowPhaseS10 || res.State.CommitStatus != CommitStatusDeliverable {
				t.Fatalf("%s: expected S10 DELIVERABLE without false drift, got phase=%s status=%s warnings=%v", tc.name, res.State.Phase, res.State.CommitStatus, res.Warnings)
			}
			if len(res.Warnings) != 0 {
				t.Fatalf("%s: unexpected drift warnings: %v", tc.name, res.Warnings)
			}
		})
	}
}

func TestZeroChangeExitWorkflowProgressionAndMarkWorkflowSweptClean(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	resolveFor := func(home string) config.ResolveOptions { return config.ResolveOptions{HomeDir: home} }

	t.Run("s6_zero_change_exit_with_in_loop_routes_s8_and_resets_stale", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time { now = now.Add(time.Second); return now }
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		head := testutil.HeadOIDPureFS(t, repo)
		treeHash, zeroExit, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
		if err != nil || !zeroExit {
			t.Fatalf("expected zeroChangeExit=true, got %v err=%v", zeroExit, err)
		}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop}}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
			t.Fatal(err)
		}
		// Seed a stale failed state on aud-1 directly to verify reset on S6 zeroChangeExit.
		st0, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		st0.State.Tasks[0].Status = TaskStatusFailed
		st0.State.Tasks[0].BoundTreeHash = strings.Repeat("a", 64)
		raw, err := json.MarshalIndent(st0.State, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(st0.WorkflowPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		// zeroChangeExit=false in S6 remains a strict no-op.
		if err := MarkWorkflowSweptClean(ctx, repo, cfg, st0.Branch, "main", head, treeHash, false, resolveFor(home), nowFn); err != nil {
			t.Fatal(err)
		}
		afterNoOp, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil || afterNoOp.State.Phase != WorkflowPhaseS6 {
			t.Fatalf("expected S6 no-op for zeroChangeExit=false, got %+v err=%v", afterNoOp, err)
		}
		// zeroChangeExit=true in S6 resets stale in_loop task and transitions S6 -> S8.
		if err := MarkWorkflowSweptClean(ctx, repo, cfg, st0.Branch, "main", head, treeHash, true, resolveFor(home), nowFn); err != nil {
			t.Fatal(err)
		}
		after, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if after.State.Phase != WorkflowPhaseS8 || !after.State.BoundZeroChangeExit || after.State.CommitStatus != CommitStatusSweptClean {
			t.Fatalf("expected S8 SWEPT_CLEAN BoundZeroChangeExit=true, got %+v", after.State)
		}
		if after.State.Tasks[0].Status != TaskStatusPending || after.State.Tasks[0].BoundTreeHash != "" {
			t.Fatalf("expected stale in_loop task reset to pending, got %+v", after.State.Tasks[0])
		}
		if len(after.Warnings) != 0 {
			t.Fatalf("unexpected drift warnings after zeroChangeExit S6->S8: %v", after.Warnings)
		}
	})

	t.Run("s6_zero_change_exit_with_post_loop_routes_s9", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time { now = now.Add(time.Second); return now }
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		head := testutil.HeadOIDPureFS(t, repo)
		treeHash, zeroExit, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
		if err != nil || !zeroExit {
			t.Fatalf("expected zeroChangeExit=true, got %v err=%v", zeroExit, err)
		}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "post-1", Title: "Post", Slot: TaskSlotPostLoop}}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
			t.Fatal(err)
		}
		st0, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := MarkWorkflowSweptClean(ctx, repo, cfg, st0.Branch, "main", head, treeHash, true, resolveFor(home), nowFn); err != nil {
			t.Fatal(err)
		}
		after, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil || after.State.Phase != WorkflowPhaseS9 || !after.State.BoundZeroChangeExit {
			t.Fatalf("expected S9 BoundZeroChangeExit=true, got %+v err=%v", after.State, err)
		}
	})

	t.Run("s7_zero_change_exit_preserves_bound_flag_without_drift", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time { now = now.Add(time.Second); return now }
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		head := testutil.HeadOIDPureFS(t, repo)
		treeHash, zeroExit, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
		if err != nil || !zeroExit {
			t.Fatalf("expected zeroChangeExit=true, got %v err=%v", zeroExit, err)
		}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS7}); err != nil {
			t.Fatal(err)
		}
		st0, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := MarkWorkflowSweptClean(ctx, repo, cfg, st0.Branch, "main", head, treeHash, true, resolveFor(home), nowFn); err != nil {
			t.Fatal(err)
		}
		after, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if after.State.Phase != WorkflowPhaseS10 || !after.State.BoundZeroChangeExit || len(after.Warnings) != 0 {
			t.Fatalf("expected S10 BoundZeroChangeExit=true with zero drift warnings, got %+v warnings=%v", after.State, after.Warnings)
		}
	})

	t.Run("advance_s6_to_s9_zero_change_exit_and_sweep_gate_off", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			sweepGate   string
			nonExempt   bool
			wantAdvance bool
		}{
			{"zero_change_exit", "enforce", false, true},
			{"sweep_gate_off", "off", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo, home, cfg := initTestRepo(t, "strict", "single-agent")
				cfg.Workflow.SweepGate = tc.sweepGate
				now := time.Now().UTC().Add(time.Minute)
				nowFn := func() time.Time { now = now.Add(time.Second); return now }
				opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
				if tc.nonExempt {
					writeTestFile(t, filepath.Join(repo, "mod.go"), "package mod\nfunc M() int { return 1 }\n")
					runGit(t, repo, "add", "mod.go")
					runGit(t, repo, "commit", "-m", "feat: mod")
				}
				if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
					t.Fatal(err)
				}
				if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
					t.Fatal(err)
				}
				if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "post-1", Title: "Post", Slot: TaskSlotPostLoop}}); err != nil {
					t.Fatal(err)
				}
				if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
					t.Fatal(err)
				}
				if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
					t.Fatal(err)
				}
				// Seed stale post_loop task metadata to verify reset on S6 -> S9.
				st0, err := ReadBranchWorkflow(ctx, repo, opts, false)
				if err != nil {
					t.Fatal(err)
				}
				st0.State.Tasks[0].Status = TaskStatusClean
				st0.State.Tasks[0].BoundTreeHash = strings.Repeat("c", 64)
				raw, err := json.MarshalIndent(st0.State, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(st0.WorkflowPath, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				adv, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS9})
				if err != nil {
					t.Fatalf("AdvanceBranchWorkflow S6 -> S9 (%s): %v", tc.name, err)
				}
				if adv.State.Phase != WorkflowPhaseS9 || adv.State.CommitStatus != CommitStatusSweptClean {
					t.Fatalf("expected S9 SWEPT_CLEAN, got %+v", adv.State)
				}
				if adv.State.Tasks[0].Status != TaskStatusPending || adv.State.Tasks[0].BoundTreeHash != "" {
					t.Fatalf("expected stale post_loop task reset to pending, got %+v", adv.State.Tasks[0])
				}
			})
		}
	})

	t.Run("advance_s6_to_s9_rejections", func(t *testing.T) {
		t.Parallel()
		// (1) Non-exempt diff with sweep_gate != off rejected.
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time { now = now.Add(time.Second); return now }
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		writeTestFile(t, filepath.Join(repo, "nonexempt.go"), "package ne\nfunc N() int { return 1 }\n")
		runGit(t, repo, "add", "nonexempt.go")
		runGit(t, repo, "commit", "-m", "feat: ne")
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS9}); err == nil {
			t.Fatalf("expected S6 -> S9 rejected on non-exempt diff with sweep_gate=enforce")
		} else {
			mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
		}

		// (2) Pending or failed in_loop task rejected even under ZeroChangeExit.
		for _, status := range []string{TaskStatusPending, TaskStatusFailed} {
			st := &BranchWorkflowState{
				Branch:        "feat/s6-s9-rej",
				Phase:         WorkflowPhaseS6,
				CommitStatus:  CommitStatusCommittedUnswept,
				PlanMode:      PlanModeDetailed,
				PlanConfirmed: true,
				Tasks: []WorkflowTask{{
					ID:     "aud-1",
					Title:  "Audit",
					Slot:   TaskSlotInLoop,
					Status: status,
				}},
			}
			if verr := ValidateWorkflowTransition(st, WorkflowPhaseS9, cfg, WorkflowTransitionContext{
				LiveZeroChangeExit: true,
				LiveHasCommit:      true,
				LiveTreeHash:       strings.Repeat("d", 64),
			}); verr == nil {
				t.Fatalf("expected S6 -> S9 rejected with in_loop status=%s", status)
			} else {
				mustWorkflowErrorCode(t, verr, ErrCodeWorkflowTransitionDenied)
			}
		}
	})

	t.Run("advance_s6_to_s8_zero_change_exit", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "single-agent")
		now := time.Now().UTC().Add(time.Minute)
		nowFn := func() time.Time { now = now.Add(time.Second); return now }
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop}}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
			t.Fatal(err)
		}
		if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
			t.Fatal(err)
		}
		adv, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS8})
		if err != nil {
			t.Fatalf("AdvanceBranchWorkflow S6 -> S8 (zeroChangeExit): %v", err)
		}
		if adv.State.Phase != WorkflowPhaseS8 || adv.State.CommitStatus != CommitStatusSweptClean || !adv.State.BoundZeroChangeExit {
			t.Fatalf("expected S8 SWEPT_CLEAN BoundZeroChangeExit=true, got %+v", adv.State)
		}
	})
}

func TestWorkflowS6ToS8UnderSweepGateOffResetsStaleTasksAndBindsClean(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "single-agent")
	cfg.Workflow.SweepGate = "off"
	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time { now = now.Add(time.Second); return now }
	opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}

	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc One() int { return 1 }\n")
	runGit(t, repo, "add", "app.go")
	runGit(t, repo, "commit", "-m", "feat: one")

	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{WorkflowOptions: opts, Task: WorkflowTask{ID: "aud-1", Title: "Audit", Slot: TaskSlotInLoop}}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	st0, err := ReadBranchWorkflow(ctx, repo, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	st0.State.CommitStatus = CommitStatusCommittedUnswept
	st0.State.Tasks[0].Status = TaskStatusFailed
	st0.State.Tasks[0].BoundTreeHash = strings.Repeat("b", 64)
	raw, err := json.MarshalIndent(st0.State, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st0.WorkflowPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	advRes, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS8})
	if err != nil {
		t.Fatalf("S6 -> S8 under sweep_gate=off: %v", err)
	}
	if advRes.State.CommitStatus != CommitStatusSweptClean || advRes.State.BoundNonExemptTreeHash == "" {
		t.Fatalf("expected SWEPT_CLEAN with bound tree hash, got %+v", advRes.State)
	}
	if advRes.State.Tasks[0].Status != TaskStatusPending || advRes.State.Tasks[0].BoundTreeHash != "" {
		t.Fatalf("expected stale failed in_loop task reset, got %+v", advRes.State.Tasks[0])
	}

	// Subsequent non-exempt commit must trigger drift demotion back to S6.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc One() int { return 2 }\n")
	runGit(t, repo, "add", "app.go")
	runGit(t, repo, "commit", "-m", "feat: two")
	drifted, err := ReadBranchWorkflow(ctx, repo, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	if drifted.State.Phase != WorkflowPhaseS6 || drifted.State.CommitStatus != CommitStatusCommittedUnswept {
		t.Fatalf("expected drift demotion to S6/COMMITTED_UNSWEPT, got %+v warnings=%v", drifted.State, drifted.Warnings)
	}
}

func TestWorkflowS8BToS6DriftReconciliationAndPersistence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	stNoDrift := &BranchWorkflowState{
		Branch:        "feat/s8b",
		Phase:         WorkflowPhaseS8B,
		CommitStatus:  CommitStatusSweptClean,
		PlanMode:      PlanModeDetailed,
		PlanConfirmed: true,
	}
	if verr := ValidateWorkflowTransition(stNoDrift, WorkflowPhaseS6, cfg, WorkflowTransitionContext{LiveGitDrifted: false}); verr == nil {
		t.Fatalf("expected S8B -> S6 without drift to fail closed")
	} else {
		mustWorkflowErrorCode(t, verr, ErrCodeWorkflowTransitionDenied)
	}
	if verr := ValidateWorkflowTransition(stNoDrift, WorkflowPhaseS6, cfg, WorkflowTransitionContext{LiveGitDrifted: true}); verr != nil {
		t.Fatalf("expected S8B -> S6 with drift to succeed, got %v", verr)
	}

	repo, home, rCfg := initTestRepo(t, "strict", "single-agent")
	rCfg.Workflow.SweepGate = "off"
	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time { now = now.Add(time.Second); return now }
	opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: rCfg, Now: nowFn}
	writeTestFile(t, filepath.Join(repo, "mod.go"), "package mod\nfunc V() int { return 1 }\n")
	runGit(t, repo, "add", "mod.go")
	runGit(t, repo, "commit", "-m", "feat: v1")
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS8}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS8B}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(repo, "mod.go"), "package mod\nfunc V() int { return 2 }\n")
	runGit(t, repo, "add", "mod.go")
	runGit(t, repo, "commit", "-m", "feat: drift")
	adv, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6, Reason: "drift"})
	if err != nil {
		t.Fatalf("AdvanceBranchWorkflow S8B -> S6 on live drift: %v", err)
	}
	if adv.State.Phase != WorkflowPhaseS6 || adv.State.CommitStatus != CommitStatusCommittedUnswept {
		t.Fatalf("expected persisted S6/COMMITTED_UNSWEPT, got %+v", adv.State)
	}
}

func TestWorkflowS6ToS10UnderSweepGateOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// (1) Live AdvanceBranchWorkflow S6 -> S10 succeeds when sweep_gate=off with non-empty diff and no pending tasks.
	repo, home, cfg := initTestRepo(t, "strict", "single-agent")
	cfg.Workflow.SweepGate = "off"
	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time { now = now.Add(time.Second); return now }
	opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, Now: nowFn}
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc S6ToS10() int { return 1 }\n")
	runGit(t, repo, "add", "app.go")
	runGit(t, repo, "commit", "-m", "feat: s6-s10")
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatal(err)
	}
	adv, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: opts, ToPhase: WorkflowPhaseS10})
	if err != nil {
		t.Fatalf("S6 -> S10 under sweep_gate=off: %v", err)
	}
	if adv.State.Phase != WorkflowPhaseS10 || adv.State.CommitStatus != CommitStatusDeliverable || !adv.State.ImplementationLocked {
		t.Fatalf("expected S10 DELIVERABLE locked, got %+v", adv.State)
	}

	// (2) ValidateWorkflowTransition still denies S6 -> S10 when sweep_gate=enforce and non-empty diff.
	cfgEnf := *cfg
	cfgEnf.Workflow.SweepGate = "enforce"
	baseState := &BranchWorkflowState{
		Branch:        "feat/s6-s10",
		Phase:         WorkflowPhaseS6,
		CommitStatus:  CommitStatusCommittedUnswept,
		PlanMode:      PlanModeDetailed,
		PlanConfirmed: true,
	}
	liveHash := strings.Repeat("a", 64)
	if verr := ValidateWorkflowTransition(baseState, WorkflowPhaseS10, &cfgEnf, WorkflowTransitionContext{
		LiveZeroChangeExit: false,
		LiveHasCommit:      true,
		LiveTreeHash:       liveHash,
	}); verr == nil {
		t.Fatalf("expected S6 -> S10 denied under sweep_gate=enforce with non-empty diff")
	} else {
		mustWorkflowErrorCode(t, verr, ErrCodeWorkflowTransitionDenied)
	}

	// (3) Under sweep_gate=off, S6 -> S10 still denies pending/failed/stale in_loop and pending/failed post_loop tasks.
	for _, tc := range []struct {
		name  string
		tasks []WorkflowTask
	}{
		{"in_loop_pending", []WorkflowTask{{ID: "i1", Title: "I1", Slot: TaskSlotInLoop, Status: TaskStatusPending}}},
		{"in_loop_failed", []WorkflowTask{{ID: "i1", Title: "I1", Slot: TaskSlotInLoop, Status: TaskStatusFailed}}},
		{"in_loop_stale_tree", []WorkflowTask{{ID: "i1", Title: "I1", Slot: TaskSlotInLoop, Status: TaskStatusClean, BoundTreeHash: strings.Repeat("b", 64)}}},
		{"post_loop_pending", []WorkflowTask{{ID: "p1", Title: "P1", Slot: TaskSlotPostLoop, Status: TaskStatusPending}}},
		{"post_loop_failed", []WorkflowTask{{ID: "p1", Title: "P1", Slot: TaskSlotPostLoop, Status: TaskStatusFailed}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := *baseState
			st.Tasks = tc.tasks
			if verr := ValidateWorkflowTransition(&st, WorkflowPhaseS10, cfg, WorkflowTransitionContext{
				LiveZeroChangeExit: false,
				LiveHasCommit:      true,
				LiveTreeHash:       liveHash,
			}); verr == nil {
				t.Fatalf("expected S6 -> S10 denied for %s under sweep_gate=off", tc.name)
			} else {
				mustWorkflowErrorCode(t, verr, ErrCodeWorkflowTransitionDenied)
			}
		})
	}
}

func TestWorkflowAutomaticSyncNoOpWhenStateMachineOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	resolveOpts := config.ResolveOptions{HomeDir: home}
	opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}

	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
		t.Fatal(err)
	}
	stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	// Persist a stale S7 state bound to base_ref="main".
	stRes.State.Phase = WorkflowPhaseS7
	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(stRes.WorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(stRes.WorkflowPath)
	if err != nil {
		t.Fatal(err)
	}

	// Switch to workflow.state_machine = "off" via both explicit cfg and nil cfg loaded from .maldrek.local.toml.
	offCfg := *cfg
	offCfg.Workflow.StateMachine = "off"
	writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek.workflow]\nstate_machine = \"off\"\n")
	headSHA := testutil.HeadOIDPureFS(t, repo)

	for _, tc := range []struct {
		name string
		cfg  *config.Config
	}{
		{"explicit_cfg_off", &offCfg},
		{"nil_cfg_loaded_from_local_toml", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := SyncWorkflowAfterSpecSave(ctx, repo, tc.cfg, stRes.Branch, 9, false, resolveOpts, nil); err != nil {
				t.Fatalf("SyncWorkflowAfterSpecSave err = %v, want nil", err)
			}
			if err := MarkWorkflowSweptClean(ctx, repo, tc.cfg, stRes.Branch, "release/next", headSHA, strings.Repeat("a", 64), false, resolveOpts, nil); err != nil {
				t.Fatalf("MarkWorkflowSweptClean(mismatched base) err = %v, want nil", err)
			}
			if err := MarkWorkflowTriageFindings(ctx, repo, tc.cfg, stRes.Branch, "release/next", headSHA, strings.Repeat("a", 64), 2, true, resolveOpts, nil); err != nil {
				t.Fatalf("MarkWorkflowTriageFindings(mismatched base) err = %v, want nil", err)
			}
		})
	}

	afterBytes, err := os.ReadFile(stRes.WorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(stRes.WorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(beforeBytes) {
		t.Fatalf("stale workflow file was mutated under state_machine=off:\nbefore=%s\nafter=%s", beforeBytes, afterBytes)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("stale workflow file modtime changed: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
}

func TestDescribeWorkflowPhaseS8BAccuracy(t *testing.T) {
	t.Parallel()
	status := DescribeWorkflowPhase(&BranchWorkflowState{Phase: WorkflowPhaseS8B}, nil)
	wantAllowed := "workflow task remove (unconfirmed clean)"
	wantForbidden := "removing owner_confirmed or non-clean tasks without workflow-override"
	if !slices.Contains(status.AllowedActions, wantAllowed) {
		t.Errorf("DescribeWorkflowPhase(S8B).AllowedActions = %v, want %q", status.AllowedActions, wantAllowed)
	}
	if !slices.Contains(status.ForbiddenActions, wantForbidden) {
		t.Errorf("DescribeWorkflowPhase(S8B).ForbiddenActions = %v, want %q", status.ForbiddenActions, wantForbidden)
	}
}

func TestRecordWorkflowTaskS8UnfrozenSpawnFreshness(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	setupS8 := func(t *testing.T, s8TS time.Time, includeS8Entry bool) (repo, home string, cfg *config.Config, treeHash string, opts WorkflowOptions) {
		t.Helper()
		repo, home, cfg = initTestRepo(t, "strict", "subagents")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
		runGit(t, repo, "add", "app.go")
		runGit(t, repo, "commit", "-m", "feat: s8")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		var err error
		treeHash, _, err = ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatal(err)
		}
		hooksTrue := true
		opts = WorkflowOptions{
			BaseRef:                  "main",
			HomeDir:                  home,
			Config:                   cfg,
			SubagentSpawnHooksActive: &hooksTrue,
		}
		tasks := []WorkflowTask{
			{ID: "aud-1", Title: "Audit 1", Slot: TaskSlotInLoop, Domain: "auditor"},
			{ID: "aud-2", Title: "Audit 2", Slot: TaskSlotInLoop, Domain: "auditor"},
		}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
			Tasks:           tasks,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{WorkflowOptions: opts, OwnerApproved: true}); err != nil {
			t.Fatal(err)
		}
		stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		stRes.State.Phase = WorkflowPhaseS8
		stRes.State.CommitStatus = CommitStatusSweptClean
		stRes.State.BoundHeadSHA = headSHA
		stRes.State.BoundNonExemptTreeHash = treeHash
		stRes.State.ImplementationLocked = true
		if includeS8Entry {
			stRes.State.History = append(stRes.State.History, WorkflowTransitionEntry{
				From:      WorkflowPhaseS7,
				To:        WorkflowPhaseS8,
				Event:     "sweep_verify_ok",
				Timestamp: s8TS.Format(time.RFC3339Nano),
			})
		} else {
			// Leave only a self-transition (or no -> S8 entry at all).
			stRes.State.History = []WorkflowTransitionEntry{{
				From:      WorkflowPhaseS1,
				To:        WorkflowPhaseS1,
				Event:     "init",
				Timestamp: s8TS.Format(time.RFC3339Nano),
			}}
		}
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
			t.Fatal(err)
		}
		return repo, home, cfg, treeHash, opts
	}

	s8Time := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)

	t.Run("stale_pre_s8_unfrozen_spawn_rejected", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, opts := setupS8(t, s8Time, true)
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: s8Time.Add(-time.Second).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  "",
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		_, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: opts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)
	})

	t.Run("fresh_post_s8_unfrozen_spawn_survives_s8_self_transitions", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, opts := setupS8(t, s8Time, true)
		workerSpawnTS := s8Time.Add(500 * time.Millisecond)
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: workerSpawnTS.Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  "",
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		// Sibling task records running & clean AFTER workerSpawnTS, appending S8 -> S8 self-transitions.
		afterOpts := opts
		afterOpts.Now = func() time.Time { return s8Time.Add(5 * time.Second) }
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: afterOpts,
			TaskID:          "aud-2",
			Status:          TaskStatusRunning,
			AgentID:         "aud-agent-2",
		}); err != nil {
			t.Fatalf("record aud-2 running: %v", err)
		}
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: afterOpts,
			TaskID:          "aud-2",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-2",
			SeverityTally:   "0/0/0/0",
		}); err != nil {
			t.Fatalf("record aud-2 clean: %v", err)
		}
		// Parallel aud-1 spawned right after S7->S8 (before S8->S8 self-transitions) must still pass.
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: afterOpts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		}); err != nil {
			t.Fatalf("parallel aud-1 clean failed after S8->S8 self-transitions: %v", err)
		}
	})

	t.Run("missing_malformed_timestamp_or_absent_s8_history_fails_closed", func(t *testing.T) {
		t.Parallel()
		// (a) Spawn with missing/malformed timestamp persisted directly in spawn_log.json.
		repoA, homeA, cfgA, _, optsA := setupS8(t, s8Time, true)
		locA, _, err := resolveStoreLocationForMode(repoA, cfgA.Mode, config.ResolveOptions{HomeDir: homeA})
		if err != nil {
			t.Fatal(err)
		}
		rawBadLog, err := json.Marshal(observedSpawnLog{
			SchemaVersion: CurrentSchemaVersion,
			Entries: []ObservedSpawnEntry{
				{Timestamp: "", Domain: "auditor", TreeHash: ""},
				{Timestamp: "not-a-timestamp", Domain: "auditor", TreeHash: ""},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writeRawJSONToStore(locA, spawnLogFileName, "observed spawn log", rawBadLog); err != nil {
			t.Fatal(err)
		}
		_, err = RecordWorkflowTask(ctx, repoA, RecordTaskOptions{
			WorkflowOptions: optsA,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)

		// (b) Workflow in S8 missing non-self -> S8 history entry.
		repoB, homeB, cfgB, _, optsB := setupS8(t, s8Time, false)
		if err := RecordObservedSpawns(repoB, cfgB.Mode, []ObservedSpawnEntry{{
			Timestamp: s8Time.Add(time.Minute).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  "",
		}}, config.ResolveOptions{HomeDir: homeB}); err != nil {
			t.Fatal(err)
		}
		_, err = RecordWorkflowTask(ctx, repoB, RecordTaskOptions{
			WorkflowOptions: optsB,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)
	})

	t.Run("frozen_spawn_exact_tree_hash_match_and_mismatch", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, treeHash, opts := setupS8(t, s8Time, true)
		// Mismatched TreeHash rejected even with fresh timestamp.
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: s8Time.Add(time.Second).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  strings.Repeat("0", 64),
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		_, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: opts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)

		// Exact matching TreeHash accepted.
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: s8Time.Add(2 * time.Second).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  treeHash,
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: opts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		}); err != nil {
			t.Fatalf("frozen matching TreeHash unexpectedly rejected: %v", err)
		}
	})
}

func TestWorkflowLifecycleDriftTaskAndHintRegressions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("M5-1_pre_s8_spawn_with_matching_treehash_rejected", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
		runGit(t, repo, "add", "app.go")
		runGit(t, repo, "commit", "-m", "feat: m5-1")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatal(err)
		}
		hooksTrue := true
		opts := WorkflowOptions{
			BaseRef:                  "main",
			HomeDir:                  home,
			Config:                   cfg,
			SubagentSpawnHooksActive: &hooksTrue,
		}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
			Tasks:           []WorkflowTask{{ID: "aud-1", Title: "Audit 1", Slot: TaskSlotInLoop, Domain: "auditor"}},
		}); err != nil {
			t.Fatal(err)
		}
		s8TS := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		stRes.State.Phase = WorkflowPhaseS8
		stRes.State.CommitStatus = CommitStatusSweptClean
		stRes.State.BoundHeadSHA = headSHA
		stRes.State.BoundNonExemptTreeHash = treeHash
		stRes.State.ImplementationLocked = true
		stRes.State.History = append(stRes.State.History, WorkflowTransitionEntry{
			From:      WorkflowPhaseS7,
			To:        WorkflowPhaseS8,
			Event:     "sweep_verify_ok",
			Timestamp: s8TS.Format(time.RFC3339Nano),
		})
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
			t.Fatal(err)
		}

		// Pre-S8 spawn with exact matching TreeHash must be rejected.
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: s8TS.Add(-10 * time.Second).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  treeHash,
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		_, err = RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: opts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		})
		mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)

		// Post-S8 spawn with exact matching TreeHash must succeed.
		if err := RecordObservedSpawns(repo, cfg.Mode, []ObservedSpawnEntry{{
			Timestamp: s8TS.Add(10 * time.Second).Format(time.RFC3339Nano),
			Domain:    "auditor",
			TreeHash:  treeHash,
		}}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordWorkflowTask(ctx, repo, RecordTaskOptions{
			WorkflowOptions: opts,
			TaskID:          "aud-1",
			Status:          TaskStatusClean,
			AgentID:         "aud-agent-1",
			SeverityTally:   "0/0/0/0",
		}); err != nil {
			t.Fatalf("post-S8 matching TreeHash spawn unexpectedly rejected: %v", err)
		}
	})

	t.Run("M5-2_same_head_zero_change_exit_no_drift_and_delivered_transition", func(t *testing.T) {
		t.Parallel()
		_, _, cfg := initTestRepo(t, "strict", "subagents")
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		boundHead := strings.Repeat("a", 40)
		boundTree := strings.Repeat("b", 64)
		zeroTree := strings.Repeat("c", 64)

		for _, tc := range []struct {
			name   string
			phase  string
			status string
		}{
			{name: "s10_deliverable", phase: WorkflowPhaseS10, status: CommitStatusDeliverable},
			{name: "s10_delivered", phase: WorkflowPhaseS10, status: CommitStatusDelivered},
		} {
			st := &BranchWorkflowState{
				Phase:                  tc.phase,
				CommitStatus:           tc.status,
				BoundHeadSHA:           boundHead,
				BoundNonExemptTreeHash: boundTree,
				BoundZeroChangeExit:    false,
				Tasks: []WorkflowTask{{
					ID:            "aud-1",
					Title:         "Audit 1",
					Slot:          TaskSlotInLoop,
					Status:        TaskStatusClean,
					BoundTreeHash: boundTree,
				}},
			}
			drifted, reason := ReconcileBranchWorkflowState(st, boundHead, zeroTree, true, now)
			if drifted {
				t.Fatalf("%s: expected no drift for same-head zeroChangeExit, got: %s", tc.name, reason)
			}
			if st.CommitStatus != tc.status {
				t.Fatalf("%s: commit_status changed %s -> %s", tc.name, tc.status, st.CommitStatus)
			}
		}

		// S10 -> S10 (delivered) uses BoundNonExemptTreeHash when LiveZeroChangeExit && LiveHeadSHA == BoundHeadSHA.
		st := &BranchWorkflowState{
			Phase:                  WorkflowPhaseS10,
			CommitStatus:           CommitStatusDeliverable,
			BoundHeadSHA:           boundHead,
			BoundNonExemptTreeHash: boundTree,
			BoundZeroChangeExit:    false,
			Tasks: []WorkflowTask{{
				ID:            "aud-1",
				Title:         "Audit 1",
				Slot:          TaskSlotInLoop,
				Status:        TaskStatusClean,
				BoundTreeHash: boundTree,
			}},
		}
		err := ValidateWorkflowTransition(st, WorkflowPhaseS10, cfg, WorkflowTransitionContext{
			Event:              "delivered",
			LiveHeadSHA:        boundHead,
			LiveTreeHash:       zeroTree,
			LiveZeroChangeExit: true,
			LiveHasCommit:      true,
		})
		if err != nil {
			t.Fatalf("S10->S10 (delivered) with same-head zeroChangeExit unexpectedly failed: %v", err)
		}
	})

	t.Run("M5-3_add_workflow_task_phase_slot_guards", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{WorkflowOptions: opts, PlanMode: PlanModeDetailed}); err != nil {
			t.Fatal(err)
		}
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		setPhase := func(phase, status string) {
			t.Helper()
			stRes, rerr := ReadBranchWorkflow(ctx, repo, opts, false)
			if rerr != nil {
				t.Fatal(rerr)
			}
			stRes.State.Phase = phase
			stRes.State.CommitStatus = status
			if werr := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); werr != nil {
				t.Fatal(werr)
			}
		}

		cases := []struct {
			name   string
			phase  string
			status string
			slot   string
			id     string
		}{
			{name: "delivered_rejects_any", phase: WorkflowPhaseS10, status: CommitStatusDelivered, slot: TaskSlotPostLoop, id: "t-del"},
			{name: "pre_loop_outside_s1_s2", phase: WorkflowPhaseS4, status: CommitStatusUncommitted, slot: TaskSlotPreLoop, id: "t-pre-s4"},
			{name: "in_loop_in_s9", phase: WorkflowPhaseS9, status: CommitStatusSweptClean, slot: TaskSlotInLoop, id: "t-in-s9"},
			{name: "in_loop_in_s10", phase: WorkflowPhaseS10, status: CommitStatusDeliverable, slot: TaskSlotInLoop, id: "t-in-s10"},
			{name: "post_loop_in_s10", phase: WorkflowPhaseS10, status: CommitStatusDeliverable, slot: TaskSlotPostLoop, id: "t-post-s10"},
		}
		for _, tc := range cases {
			setPhase(tc.phase, tc.status)
			_, err := AddWorkflowTask(ctx, repo, AddTaskOptions{
				WorkflowOptions: opts,
				Task:            WorkflowTask{ID: tc.id, Title: tc.name, Slot: tc.slot},
			})
			mustWorkflowErrorCode(t, err, ErrCodeWorkflowTransitionDenied)
		}
	})

	t.Run("M5-4_s7b_to_s4_round_increment_only_from_s7a_origin", func(t *testing.T) {
		t.Parallel()
		_, _, cfg := initTestRepo(t, "strict", "subagents")
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

		stNonS7A := &BranchWorkflowState{
			Phase: WorkflowPhaseS7B,
			Round: 1,
			Tasks: []WorkflowTask{{ID: "p-1", Title: "Post 1", Slot: TaskSlotPostLoop, Status: TaskStatusClean}},
			History: []WorkflowTransitionEntry{
				{From: WorkflowPhaseS3, To: WorkflowPhaseS7B, Event: "spec_rev"},
			},
		}
		applyWorkflowTransition(stNonS7A, WorkflowPhaseS4, "spec_saved", "non-s7a origin", "", "", false, false, "", 2, now, cfg)
		if stNonS7A.Round != 1 {
			t.Fatalf("expected Round to stay 1 for non-S7A S7B origin, got %d", stNonS7A.Round)
		}
		if stNonS7A.Tasks[0].Status != TaskStatusClean {
			t.Fatalf("expected post_loop task to stay clean for non-S7A S7B origin, got %s", stNonS7A.Tasks[0].Status)
		}

		stFromS7A := &BranchWorkflowState{
			Phase: WorkflowPhaseS7B,
			Round: 1,
			Tasks: []WorkflowTask{{ID: "p-1", Title: "Post 1", Slot: TaskSlotPostLoop, Status: TaskStatusClean}},
			History: []WorkflowTransitionEntry{
				{From: WorkflowPhaseS7A, To: WorkflowPhaseS7B, Event: "triage_architect"},
				{From: WorkflowPhaseS7B, To: WorkflowPhaseS7B, Event: "self"},
			},
		}
		applyWorkflowTransition(stFromS7A, WorkflowPhaseS4, "spec_saved", "s7a origin", "", "", false, false, "", 2, now, cfg)
		if stFromS7A.Round != 2 {
			t.Fatalf("expected Round to increment to 2 for S7A S7B origin, got %d", stFromS7A.Round)
		}
		if stFromS7A.Tasks[0].Status != TaskStatusPending {
			t.Fatalf("expected post_loop task to reset to pending for S7A S7B origin, got %s", stFromS7A.Tasks[0].Status)
		}
	})

	t.Run("M5-5_mark_workflow_swept_clean_resets_stale_in_loop_and_changed_tree_post_loop", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
		runGit(t, repo, "add", "app.go")
		runGit(t, repo, "commit", "-m", "feat: m5-5")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		newTree, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatal(err)
		}
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
			Tasks: []WorkflowTask{
				{ID: "aud-1", Title: "Audit 1", Slot: TaskSlotInLoop, Domain: "auditor"},
				{ID: "post-1", Title: "Post 1", Slot: TaskSlotPostLoop},
			},
		}); err != nil {
			t.Fatal(err)
		}
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		stRes.State.Phase = WorkflowPhaseS7
		stRes.State.CommitStatus = CommitStatusCommittedUnswept
		stRes.State.BoundHeadSHA = headSHA
		stRes.State.BoundNonExemptTreeHash = strings.Repeat("d", 64)
		stRes.State.Tasks[0].Status = TaskStatusFailed
		stRes.State.Tasks[0].BoundTreeHash = strings.Repeat("d", 64)
		stRes.State.Tasks[1].Status = TaskStatusClean
		stRes.State.Tasks[1].BoundTreeHash = strings.Repeat("d", 64)
		if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
			t.Fatal(err)
		}
		if err := MarkWorkflowSweptClean(ctx, repo, cfg, stRes.Branch, "main", headSHA, newTree, false, config.ResolveOptions{HomeDir: home}, time.Now); err != nil {
			t.Fatal(err)
		}
		after, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		if after.State.Tasks[0].Status != TaskStatusPending {
			t.Fatalf("expected stale failed in_loop task to reset to pending, got %s", after.State.Tasks[0].Status)
		}
		if after.State.Tasks[1].Status != TaskStatusPending {
			t.Fatalf("expected post_loop task to reset on changed tree hash, got %s", after.State.Tasks[1].Status)
		}
	})

	t.Run("M5-6_set_plan_same_base_same_tree_is_noop", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
		runGit(t, repo, "add", "app.go")
		runGit(t, repo, "commit", "-m", "feat: m5-6")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatal(err)
		}
		opts := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
			Tasks:           []WorkflowTask{{ID: "aud-1", Title: "Audit 1", Slot: TaskSlotInLoop, Domain: "auditor"}},
		}); err != nil {
			t.Fatal(err)
		}
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
		if err != nil {
			t.Fatal(err)
		}
		stRes.State.Phase = WorkflowPhaseS10
		stRes.State.CommitStatus = CommitStatusDeliverable
		stRes.State.BoundHeadSHA = headSHA
		stRes.State.BoundNonExemptTreeHash = treeHash
		stRes.State.BoundZeroChangeExit = false
		stRes.State.Tasks[0].Status = TaskStatusClean
		stRes.State.Tasks[0].BoundTreeHash = treeHash
		histBefore := len(stRes.State.History)
		if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
			t.Fatal(err)
		}

		res, err := SetBranchWorkflowPlan(ctx, repo, SetPlanOptions{
			WorkflowOptions: opts,
		})
		if err != nil {
			t.Fatalf("same-base retarget failed: %v", err)
		}
		if res.State.Phase != WorkflowPhaseS10 || res.State.CommitStatus != CommitStatusDeliverable {
			t.Fatalf("expected S10/DELIVERABLE preserved, got %s/%s", res.State.Phase, res.State.CommitStatus)
		}
		if res.State.Tasks[0].Status != TaskStatusClean {
			t.Fatalf("expected task status clean preserved, got %s", res.State.Tasks[0].Status)
		}
		if len(res.State.History) != histBefore {
			t.Fatalf("expected no base_retargeted history entry, got %d -> %d", histBefore, len(res.State.History))
		}
	})

	t.Run("M5-7_read_branch_workflow_missing_branch_skips_reconcile_with_warning", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
		runGit(t, repo, "add", "app.go")
		runGit(t, repo, "commit", "-m", "feat: m5-7")
		opts := WorkflowOptions{BaseRef: "main", Branch: "feat/ghost-branch", HomeDir: home, Config: cfg}
		if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
			WorkflowOptions: opts,
			PlanMode:        PlanModeDetailed,
		}); err != nil {
			t.Fatal(err)
		}
		res, err := ReadBranchWorkflow(ctx, repo, opts, true)
		if err != nil {
			t.Fatalf("expected missing branch read to succeed with warning, got: %v", err)
		}
		if res.DriftDetected {
			t.Fatalf("expected no drift when branch is missing")
		}
		if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "skipping live git reconciliation") {
			t.Fatalf("expected informational missing-branch warning, got: %v", res.Warnings)
		}
	})

	t.Run("M8-3_next_required_step_state_machine_off_and_s3_messages", func(t *testing.T) {
		t.Parallel()
		_, _, cfgOff := initTestRepo(t, "strict", "subagents")
		cfgOff.Workflow.StateMachine = "off"
		gotOff := nextRequiredStepForState(&BranchWorkflowState{Phase: WorkflowPhaseS3}, cfgOff)
		if gotOff != "Workflow state machine is disabled (workflow.state_machine = off)." {
			t.Fatalf("unexpected state_machine=off message: %q", gotOff)
		}

		_, _, cfgAuto := initTestRepo(t, "strict", "subagents")
		cfgAuto.Specialists.ArchitectHandoff = "auto"
		gotSaved := nextRequiredStepForState(&BranchWorkflowState{
			Phase:              WorkflowPhaseS3,
			LastSpecRevision:   2,
			PlanConfirmPending: false,
		}, cfgAuto)
		wantSaved := "Architect spec v2 is saved; run 'maldrek workflow advance --to S4' to begin implementation."
		if gotSaved != wantSaved {
			t.Fatalf("expected %q, got %q", wantSaved, gotSaved)
		}

		_, _, cfgAlways := initTestRepo(t, "strict", "subagents")
		cfgAlways.Specialists.ArchitectHandoff = "always"
		gotAlways := nextRequiredStepForState(&BranchWorkflowState{
			Phase:            WorkflowPhaseS3,
			LastSpecRevision: 0,
		}, cfgAlways)
		if strings.Contains(gotAlways, "if exempt") {
			t.Fatalf("expected exempt suffix omitted when architect_handoff=always, got %q", gotAlways)
		}
		if gotAlways != "Save Architect spec via 'maldrek spec save'." {
			t.Fatalf("unexpected always S3 message: %q", gotAlways)
		}
	})
}

func TestReadBranchWorkflowPersistsExemptBoundHeadSHARefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "single-agent")
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Run() int { return 1 }\n")
	runGit(t, repo, "add", "app.go")
	runGit(t, repo, "commit", "-m", "feat: initial")
	initialHEAD := testutil.HeadOIDPureFS(t, repo)
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", initialHEAD, cfg)
	if err != nil {
		t.Fatal(err)
	}

	opts := WorkflowOptions{
		BaseRef: "main",
		HomeDir: home,
		Config:  cfg,
	}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: opts,
		PlanMode:        PlanModeDetailed,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmBranchWorkflowPlan(ctx, repo, ConfirmPlanOptions{
		WorkflowOptions: opts,
		OwnerApproved:   true,
	}); err != nil {
		t.Fatal(err)
	}
	stRes, err := ReadBranchWorkflow(ctx, repo, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	stRes.State.Phase = WorkflowPhaseS8
	stRes.State.CommitStatus = CommitStatusSweptClean
	stRes.State.BoundHeadSHA = initialHEAD
	stRes.State.BoundNonExemptTreeHash = treeHash
	stRes.State.ImplementationLocked = true
	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkflowFile(workflowStoreDir(loc), stRes.BranchKey+".json", stRes.State); err != nil {
		t.Fatal(err)
	}

	// Commit an exempt docs/findings.md change so HEAD advances while non-exempt tree hash stays identical.
	writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\nExempt update.\n")
	runGit(t, repo, "add", "docs/findings.md")
	runGit(t, repo, "commit", "-m", "docs: exempt findings update")
	exemptHEAD := testutil.HeadOIDPureFS(t, repo)
	if exemptHEAD == initialHEAD {
		t.Fatalf("expected exempt commit to advance HEAD beyond %s", initialHEAD)
	}

	// (b) DryRun=true refreshes in-memory response but MUST NOT persist updated BoundHeadSHA on disk.
	dryOpts := opts
	dryOpts.DryRun = true
	dryRes, err := ReadBranchWorkflow(ctx, repo, dryOpts, true)
	if err != nil {
		t.Fatalf("ReadBranchWorkflow(DryRun=true): %v", err)
	}
	if dryRes.DriftDetected || len(dryRes.Warnings) != 0 {
		t.Fatalf("expected no drift/warnings on exempt commit, got drifted=%v warnings=%v", dryRes.DriftDetected, dryRes.Warnings)
	}
	if dryRes.State.BoundHeadSHA != exemptHEAD {
		t.Fatalf("DryRun returned BoundHeadSHA=%s, want %s", dryRes.State.BoundHeadSHA, exemptHEAD)
	}
	readDiskBoundHead := func(t *testing.T) string {
		t.Helper()
		raw, rerr := os.ReadFile(stRes.WorkflowPath)
		if rerr != nil {
			t.Fatalf("read workflow file: %v", rerr)
		}
		var diskState BranchWorkflowState
		if uerr := json.Unmarshal(raw, &diskState); uerr != nil {
			t.Fatalf("unmarshal workflow file: %v", uerr)
		}
		return diskState.BoundHeadSHA
	}
	if got := readDiskBoundHead(t); got != initialHEAD {
		t.Fatalf("DryRun=true unexpectedly persisted BoundHeadSHA=%s (want %s)", got, initialHEAD)
	}

	// (a) reconcile=true, DryRun=false persists updated BoundHeadSHA on disk with DriftDetected=false and zero warnings.
	liveRes, err := ReadBranchWorkflow(ctx, repo, opts, true)
	if err != nil {
		t.Fatalf("ReadBranchWorkflow(reconcile=true): %v", err)
	}
	if liveRes.DriftDetected || len(liveRes.Warnings) != 0 {
		t.Fatalf("expected no drift/warnings on exempt commit, got drifted=%v warnings=%v", liveRes.DriftDetected, liveRes.Warnings)
	}
	if liveRes.State.BoundHeadSHA != exemptHEAD {
		t.Fatalf("live ReadBranchWorkflow returned BoundHeadSHA=%s, want %s", liveRes.State.BoundHeadSHA, exemptHEAD)
	}
	if got := readDiskBoundHead(t); got != exemptHEAD {
		t.Fatalf("expected persisted BoundHeadSHA=%s on disk, got %s", exemptHEAD, got)
	}
}

func TestAdvanceBranchWorkflowPreResolvedGitReuse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Workflow.PlanConfirmation = "off"
	cfg.Workflow.FixVerifyMode = "enforce"
	cfg.Workflow.SweepGate = "enforce"
	cfg.Workflow.IndependentTriage = false

	testutil.SetBranchPureFS(t, repo, "feat/preresolved-reuse")
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc V() int { return 1 }\n")
	runGit(t, repo, "add", "app.go")
	runGit(t, repo, "commit", "-m", "feat: initial")

	// Resolve live git once and confirm preGit carries NonExemptTreeHash and ZeroChangeExit.
	headSHA, treeHash, zce, hasCommit, missing, preGit, err := resolveWorkflowLiveGit(ctx, repo, "main", "feat/preresolved-reuse", cfg, false)
	if err != nil {
		t.Fatalf("resolveWorkflowLiveGit: %v", err)
	}
	if !hasCommit || missing || preGit == nil || preGit.HeadSHA != headSHA || preGit.NonExemptTreeHash != treeHash || preGit.ZeroChangeExit != zce {
		t.Fatalf("unexpected resolveWorkflowLiveGit preGit: head=%q hash=%q zce=%v preGit=%+v", headSHA, treeHash, zce, preGit)
	}

	// Stage a fix and stamp pre-commit fix-verify against HEAD.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc V() int { return 2 }\n")
	runGit(t, repo, "add", "app.go")
	siblings := 1
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassFixVerify, AgentID: "fv-1", Findings: 0,
		PreCommit: true, SiblingsChecked: &siblings, HomeDir: home, Config: cfg,
	}); err != nil {
		t.Fatalf("StampPass(fix-verify): %v", err)
	}

	// Init with explicit Branch omitted -> S5->S6 skips CurrentBranch and reuses preGit.
	optsImplicit := WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg}
	if _, err := InitBranchWorkflow(ctx, repo, InitWorkflowOptions{
		WorkflowOptions: optsImplicit,
		PlanMode:        PlanModeDetailed,
		PlanSummary:     "reuse test",
	}); err != nil {
		t.Fatalf("InitBranchWorkflow: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsImplicit, ToPhase: WorkflowPhaseS4}); err != nil {
		t.Fatalf("S1->S4: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsImplicit, ToPhase: WorkflowPhaseS5}); err != nil {
		t.Fatalf("S4->S5: %v", err)
	}
	s6Res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsImplicit, ToPhase: WorkflowPhaseS6})
	if err != nil || s6Res.State.Phase != WorkflowPhaseS6 {
		t.Fatalf("S5->S6 (implicit branch) = (%+v, %v), want S6", s6Res, err)
	}

	// Explicit --branch mismatch check is preserved when opts.Branch != "".
	runGit(t, repo, "reset", "--hard", headSHA)
	runGit(t, repo, "switch", "-c", "feat/other-branch", "main")
	optsExplicitMismatch := WorkflowOptions{Branch: "feat/preresolved-reuse", BaseRef: "main", HomeDir: home, Config: cfg}
	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	st, err := ReadBranchWorkflow(ctx, repo, optsExplicitMismatch, false)
	if err != nil {
		t.Fatal(err)
	}
	st.State.Phase = WorkflowPhaseS5
	st.State.CommitStatus = CommitStatusUncommitted
	if err := writeWorkflowFile(workflowStoreDir(loc), st.BranchKey+".json", st.State); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: optsExplicitMismatch, ToPhase: WorkflowPhaseS6}); err == nil || !strings.Contains(err.Error(), "does not match target workflow branch") {
		t.Fatalf("expected explicit branch mismatch error on S5->S6, got %v", err)
	}

	// S10 delivered reuses preGit cleanly.
	if _, err := RecordPendingReceipt(repo, "main", headSHA, treeHash, false, []string{PassCodeReview}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "switch", "feat/preresolved-reuse")
	runGit(t, repo, "reset", "--hard", headSHA)
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassCodeReview, AgentID: "rev-1", Findings: 0, HomeDir: home, Config: cfg,
	}); err != nil {
		t.Fatalf("StampPass(code-review): %v", err)
	}
	st, err = ReadBranchWorkflow(ctx, repo, optsExplicitMismatch, false)
	if err != nil {
		t.Fatal(err)
	}
	st.State.Phase = WorkflowPhaseS10
	st.State.CommitStatus = CommitStatusDeliverable
	st.State.ImplementationLocked = true
	st.State.BoundHeadSHA = headSHA
	st.State.BoundNonExemptTreeHash = treeHash
	if err := writeWorkflowFile(workflowStoreDir(loc), st.BranchKey+".json", st.State); err != nil {
		t.Fatal(err)
	}
	delivRes, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
		WorkflowOptions: optsExplicitMismatch,
		ToPhase:         WorkflowPhaseS10,
		Event:           "delivered",
	})
	if err != nil || delivRes.State.CommitStatus != CommitStatusDelivered {
		t.Fatalf("S10 delivered = (%+v, %v), want DELIVERED", delivRes, err)
	}
}

func TestWorkflowDeliveryCleanupSummaryAndHooks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	setupDeliverable := func(t *testing.T, autoClean bool) (string, string, *config.Config, storeLocation, string) {
		t.Helper()
		repo, home, cfg := initTestRepo(t, "strict", "subagents")
		cfg.Hygiene.AutoCleanOnDelivery = autoClean
		cfg.Workflow.SweepGate = "off"
		writeTestFile(t, filepath.Join(repo, "src", "clean.go"), "package src\nfunc C() int { return 1 }\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "feat: clean")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RecordPendingReceipt(repo, "main", headSHA, treeHash, false, []string{PassCodeReview}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatal(err)
		}
		if _, err := StampPass(ctx, repo, StampOptions{
			BaseRef: "main", Pass: PassCodeReview, AgentID: "rev-1", LoadedSkill: "code-review",
			ModelTier: config.ModelTierStandard, Effort: config.EffortHigh,
			Findings: 0, HomeDir: home, Config: cfg,
		}); err != nil {
			t.Fatal(err)
		}
		loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		curBranch := runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD")
		bkey, err := SpecBranchKey(curBranch)
		if err != nil {
			t.Fatal(err)
		}
		nowStr := time.Now().UTC().Format(time.RFC3339Nano)
		st := &BranchWorkflowState{
			SchemaVersion:          WorkflowSchemaVersion,
			RepoID:                 loc.repoID,
			Branch:                 curBranch,
			BaseRef:                "main",
			Phase:                  WorkflowPhaseS10,
			CommitStatus:           CommitStatusDeliverable,
			PlanMode:               PlanModeDetailed,
			PlanConfirmed:          true,
			Round:                  1,
			ImplementationLocked:   true,
			BoundHeadSHA:           headSHA,
			BoundNonExemptTreeHash: treeHash,
			Tasks:                  []WorkflowTask{},
			History:                []WorkflowTransitionEntry{},
			CreatedAt:              nowStr,
			UpdatedAt:              nowStr,
		}
		if err := writeWorkflowFile(workflowStoreDir(loc), bkey+".json", st); err != nil {
			t.Fatal(err)
		}
		return repo, home, cfg, loc, curBranch
	}

	t.Run("dry_run_skips_cleaner", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, true)
		called := false
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg, DryRun: true},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				called = true
				return &WorkflowCleanupSummary{Ran: true}, nil
			},
		})
		if err != nil {
			t.Fatalf("AdvanceBranchWorkflow: %v", err)
		}
		if called || res.Cleanup == nil || res.Cleanup.Ran || res.Cleanup.SkippedReason != "dry_run" {
			t.Fatalf("unexpected dry_run cleanup: called=%v cleanup=%+v", called, res.Cleanup)
		}
	})

	t.Run("no_clean_flag_skips_cleaner", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, true)
		called := false
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			NoClean:         true,
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				called = true
				return &WorkflowCleanupSummary{Ran: true}, nil
			},
		})
		if err != nil {
			t.Fatalf("AdvanceBranchWorkflow: %v", err)
		}
		if called || res.Cleanup == nil || res.Cleanup.Ran || res.Cleanup.SkippedReason != "disabled_by_flag" {
			t.Fatalf("unexpected no_clean cleanup: called=%v cleanup=%+v", called, res.Cleanup)
		}
	})

	t.Run("config_disabled_skips_cleaner", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, false)
		called := false
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				called = true
				return &WorkflowCleanupSummary{Ran: true}, nil
			},
		})
		if err != nil {
			t.Fatalf("AdvanceBranchWorkflow: %v", err)
		}
		if called || res.Cleanup == nil || res.Cleanup.Ran || res.Cleanup.SkippedReason != "disabled_by_config" {
			t.Fatalf("unexpected disabled_by_config cleanup: called=%v cleanup=%+v", called, res.Cleanup)
		}
	})

	t.Run("cleaner_error_does_not_fail_delivery_and_redacts_secrets", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, true)
		fakeTok := "ghp_" + "123456789012345678901234567890123456"
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				return nil, errors.New("cleanup boom " + fakeTok)
			},
		})
		if err != nil || !res.OK || res.State.CommitStatus != CommitStatusDelivered {
			t.Fatalf("delivery must succeed on cleaner error: (%+v, %v)", res, err)
		}
		raw, merr := json.Marshal(res)
		if merr != nil {
			t.Fatal(merr)
		}
		if bytes.Contains(raw, []byte(fakeTok)) {
			t.Fatalf("secret leaked in WorkflowMutationResult JSON: %s", raw)
		}
		if res.Cleanup == nil || res.Cleanup.Ran || len(res.Cleanup.Warnings) != 1 || len(res.Warnings) != 1 {
			t.Fatalf("expected warning recorded on cleanup & result: cleanup=%+v warnings=%v", res.Cleanup, res.Warnings)
		}
	})

	t.Run("cleaner_success_populates_summary", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, true)
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				return &WorkflowCleanupSummary{
					Ran:         true,
					PrunedCount: 3,
					FreedBytes:  2048,
					Warnings:    []string{"one minor warning"},
				}, nil
			},
		})
		if err != nil || !res.OK || res.Cleanup == nil || !res.Cleanup.Ran || res.Cleanup.PrunedCount != 3 || res.Cleanup.FreedBytes != 2048 {
			t.Fatalf("unexpected success cleanup: res=%+v err=%v", res, err)
		}
		if !slices.Contains(res.Warnings, "one minor warning") {
			t.Fatalf("expected cleaner warning merged into res.Warnings, got %v", res.Warnings)
		}
	})

	if AllowOnceLockStaleAge != 15*time.Second {
		t.Fatalf("AllowOnceLockStaleAge = %v, want 15s", AllowOnceLockStaleAge)
	}

	t.Run("delivery_cleaner_concurrent_lock_survives_return", func(t *testing.T) {
		t.Parallel()
		repo, home, cfg, _, _ := setupDeliverable(t, true)
		stateDir, err := config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ExternalStateDir: %v", err)
		}
		lockPath := filepath.Join(stateDir, "workflow", workflowLockFileName)
		sentinel := []byte("concurrent-holder")
		res, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{
			WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
			ToPhase:         WorkflowPhaseS10,
			Event:           "delivered",
			DeliveryCleaner: func(context.Context, string, *config.Config, string) (*WorkflowCleanupSummary, error) {
				if werr := os.WriteFile(lockPath, sentinel, 0o600); werr != nil {
					t.Fatalf("simulate concurrent lockfile creation: %v", werr)
				}
				return &WorkflowCleanupSummary{Ran: true}, nil
			},
		})
		if err != nil || !res.OK {
			t.Fatalf("AdvanceBranchWorkflow: res=%+v err=%v", res, err)
		}
		got, rerr := os.ReadFile(lockPath)
		if rerr != nil {
			t.Fatalf("expected concurrent workflow.lock to survive AdvanceBranchWorkflow returning: %v", rerr)
		}
		if !bytes.Equal(got, sentinel) {
			t.Fatalf("workflow.lock content = %q, want %q", got, sentinel)
		}
	})

	t.Run("delivery_cleaner_receives_canonical_store_repo", func(t *testing.T) {
		t.Parallel()
		t.Run("global_mode_subdir_receives_git_root", func(t *testing.T) {
			t.Parallel()
			repo, home, cfg := initTestRepo(t, "strict", "subagents")
			cfg.Mode = config.ModeGlobal
			cfg.Hygiene.AutoCleanOnDelivery = true
			cfg.Workflow.SweepGate = "off"
			if realRepo, err := filepath.EvalSymlinks(repo); err == nil && realRepo != "" {
				repo = realRepo
			}
			subDir := filepath.Join(repo, "sub", "dir")
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(repo, "src", "global.go"), "package src\nfunc G() int { return 1 }\n")
			runGit(t, repo, "add", ".")
			runGit(t, repo, "commit", "-m", "feat: global subdir")
			headSHA := testutil.HeadOIDPureFS(t, repo)
			treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
			if err != nil {
				t.Fatal(err)
			}
			loc, _, err := resolveStoreLocationForMode(subDir, cfg.Mode, config.ResolveOptions{HomeDir: home})
			if err != nil {
				t.Fatal(err)
			}
			curBranch := runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD")
			bkey, err := SpecBranchKey(curBranch)
			if err != nil {
				t.Fatal(err)
			}
			nowStr := time.Now().UTC().Format(time.RFC3339Nano)
			st := &BranchWorkflowState{
				SchemaVersion:          WorkflowSchemaVersion,
				RepoID:                 loc.repoID,
				Branch:                 curBranch,
				BaseRef:                "main",
				Phase:                  WorkflowPhaseS10,
				CommitStatus:           CommitStatusDeliverable,
				PlanMode:               PlanModeDetailed,
				PlanConfirmed:          true,
				Round:                  1,
				ImplementationLocked:   true,
				BoundHeadSHA:           headSHA,
				BoundNonExemptTreeHash: treeHash,
				Tasks:                  []WorkflowTask{},
				History:                []WorkflowTransitionEntry{},
				CreatedAt:              nowStr,
				UpdatedAt:              nowStr,
			}
			if err := writeWorkflowFile(workflowStoreDir(loc), bkey+".json", st); err != nil {
				t.Fatal(err)
			}

			var gotRepo string
			res, err := AdvanceBranchWorkflow(ctx, subDir, AdvanceWorkflowOptions{
				WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
				ToPhase:         WorkflowPhaseS10,
				Event:           "delivered",
				DeliveryCleaner: func(_ context.Context, cleanRepo string, _ *config.Config, _ string) (*WorkflowCleanupSummary, error) {
					gotRepo = cleanRepo
					return &WorkflowCleanupSummary{Ran: true}, nil
				},
			})
			if err != nil || !res.OK {
				t.Fatalf("AdvanceBranchWorkflow(global subdir): res=%+v err=%v", res, err)
			}
			if gotRepo != repo {
				t.Fatalf("DeliveryCleaner received %q, want canonical git root %q", gotRepo, repo)
			}
		})

		t.Run("project_mode_monorepo_subproject_receives_subproject_root", func(t *testing.T) {
			t.Parallel()
			repo, home, cfg := initTestRepo(t, "strict", "subagents")
			cfg.Mode = config.ModeProject
			cfg.Hygiene.AutoCleanOnDelivery = true
			cfg.Workflow.SweepGate = "off"
			if realRepo, err := filepath.EvalSymlinks(repo); err == nil && realRepo != "" {
				repo = realRepo
			}
			apiDir := filepath.Join(repo, "services", "api")
			writeTestFile(t, filepath.Join(apiDir, ".maldrek.toml"), "[maldrek]\nprofile = \"strict\"\n[maldrek.git]\ndefault_branch = \"main\"\n")
			writeTestFile(t, filepath.Join(apiDir, "app.go"), "package api\nfunc A() int { return 1 }\n")
			runGit(t, repo, "add", ".")
			runGit(t, repo, "commit", "-m", "feat: api subproject")
			headSHA := testutil.HeadOIDPureFS(t, repo)
			treeHash, _, err := ComputeNonExemptTreeHash(ctx, apiDir, "main", headSHA, cfg)
			if err != nil {
				t.Fatal(err)
			}
			loc, _, err := resolveStoreLocationForMode(apiDir, cfg.Mode, config.ResolveOptions{HomeDir: home})
			if err != nil {
				t.Fatal(err)
			}
			curBranch := runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD")
			bkey, err := SpecBranchKey(curBranch)
			if err != nil {
				t.Fatal(err)
			}
			nowStr := time.Now().UTC().Format(time.RFC3339Nano)
			st := &BranchWorkflowState{
				SchemaVersion:          WorkflowSchemaVersion,
				RepoID:                 loc.repoID,
				Branch:                 curBranch,
				BaseRef:                "main",
				Phase:                  WorkflowPhaseS10,
				CommitStatus:           CommitStatusDeliverable,
				PlanMode:               PlanModeDetailed,
				PlanConfirmed:          true,
				Round:                  1,
				ImplementationLocked:   true,
				BoundHeadSHA:           headSHA,
				BoundNonExemptTreeHash: treeHash,
				Tasks:                  []WorkflowTask{},
				History:                []WorkflowTransitionEntry{},
				CreatedAt:              nowStr,
				UpdatedAt:              nowStr,
			}
			if err := writeWorkflowFile(workflowStoreDir(loc), bkey+".json", st); err != nil {
				t.Fatal(err)
			}

			var gotRepo string
			res, err := AdvanceBranchWorkflow(ctx, apiDir, AdvanceWorkflowOptions{
				WorkflowOptions: WorkflowOptions{BaseRef: "main", HomeDir: home, Config: cfg},
				ToPhase:         WorkflowPhaseS10,
				Event:           "delivered",
				DeliveryCleaner: func(_ context.Context, cleanRepo string, _ *config.Config, _ string) (*WorkflowCleanupSummary, error) {
					gotRepo = cleanRepo
					return &WorkflowCleanupSummary{Ran: true}, nil
				},
			})
			if err != nil || !res.OK {
				t.Fatalf("AdvanceBranchWorkflow(monorepo subproject): res=%+v err=%v", res, err)
			}
			if gotRepo != apiDir {
				t.Fatalf("DeliveryCleaner received %q, want sub-project root %q", gotRepo, apiDir)
			}
		})
	})
}

func TestAcquireLockAtUnlockIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lockPath := filepath.Join(dir, workflowLockFileName)

	unlock1, err := acquireLockAt(context.Background(), dir, workflowLockFileName, "test lock", time.Now)
	if err != nil {
		t.Fatalf("acquireLockAt(1): %v", err)
	}
	unlock1()

	unlock2, err := acquireLockAt(context.Background(), dir, workflowLockFileName, "test lock", time.Now)
	if err != nil {
		t.Fatalf("acquireLockAt(2): %v", err)
	}
	defer unlock2()

	// Second call to unlock1 must be a no-op and leave holder 2's lockfile intact.
	unlock1()
	if _, serr := os.Stat(lockPath); serr != nil {
		t.Fatalf("second unlock1() removed holder 2's lockfile: %v", serr)
	}
}
