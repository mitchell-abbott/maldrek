package sweepreceipt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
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
	if got := ComputeRequiredReviewPassesForWorkflow(true, true, true, true, true, true, true); got == nil || len(got) != 0 {
		t.Fatalf("zeroChangeExit=true got %#v, want non-nil empty slice", got)
	}
	wantWithTriage := []string{PassCodeReview, PassSecurityAudit, PassPerformanceAudit, PassRefactoring, PassVerifier, PassReleaseManager, PassTriage}
	if got := ComputeRequiredReviewPassesForWorkflow(false, true, true, true, true, true, true); !slices.Equal(got, wantWithTriage) {
		t.Fatalf("independentTriage=true got %v, want %v", got, wantWithTriage)
	}
	wantNoTriage := []string{PassCodeReview, PassSecurityAudit, PassPerformanceAudit, PassRefactoring, PassVerifier, PassReleaseManager}
	if got := ComputeRequiredReviewPassesForWorkflow(false, true, true, true, true, true, false); !slices.Equal(got, wantNoTriage) {
		t.Fatalf("independentTriage=false got %v, want %v", got, wantNoTriage)
	}
}

func TestWorkflowFullLifecycleAndAllDefenses(t *testing.T) {
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.Specialists.ArchitectHandoff = "auto"

	now := time.Now().UTC().Add(time.Minute)
	nowFn := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	hooksTrue := true
	hooksFalse := false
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
	head := runGit(t, repo, "rev-parse", "HEAD")
	treeHash, _, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
	if err != nil {
		t.Fatalf("ComputeNonExemptTreeHash: %v", err)
	}
	if err := MarkWorkflowTriageFindings(ctx, repo, cfg, curBranch, head, treeHash, 2, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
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

	// S4 -> S5 -> S6 -> S7 -> MarkWorkflowSweptClean -> S8.
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS5}); err != nil {
		t.Fatalf("S4 -> S5: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS6}); err != nil {
		t.Fatalf("S5 -> S6: %v", err)
	}
	if _, err := AdvanceBranchWorkflow(ctx, repo, AdvanceWorkflowOptions{WorkflowOptions: baseOpts, ToPhase: WorkflowPhaseS7}); err != nil {
		t.Fatalf("S6 -> S7: %v", err)
	}
	if err := MarkWorkflowSweptClean(ctx, repo, cfg, curBranch, head, treeHash, config.ResolveOptions{HomeDir: home}, nowFn); err != nil {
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

	// Defense #9: Hookless mode rejects backfilled timestamp preceding HEAD commit timestamp.
	hooklessOpts := baseOpts
	hooklessOpts.SubagentSpawnHooksActive = &hooksFalse
	pastTS := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	hooklessOpts.Now = func() time.Time { return pastTS }
	_, err = RecordWorkflowTask(ctx, repo, RecordTaskOptions{
		WorkflowOptions: hooklessOpts,
		TaskID:          "aud-1",
		Status:          TaskStatusClean,
		AgentID:         "aud-agent-1",
	})
	mustWorkflowErrorCode(t, err, ErrCodeWorkflowSpawnRequired)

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

	// Adding and removing an unconfirmed task in S8B succeeds cleanly.
	if _, err := AddWorkflowTask(ctx, repo, AddTaskOptions{
		WorkflowOptions: baseOpts,
		Task:            WorkflowTask{ID: "tmp-1", Title: "Optional extra check", Slot: TaskSlotInLoop},
	}); err != nil {
		t.Fatalf("AddWorkflowTask: %v", err)
	}
	if _, err := RemoveWorkflowTask(ctx, repo, RemoveTaskOptions{
		WorkflowOptions: baseOpts,
		TaskID:          "tmp-1",
		Reason:          "not needed",
	}); err != nil {
		t.Fatalf("RemoveWorkflowTask(unconfirmed): %v", err)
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
	head := runGit(t, repo, "rev-parse", "HEAD")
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
	head := runGit(t, repo, "rev-parse", "HEAD")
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
