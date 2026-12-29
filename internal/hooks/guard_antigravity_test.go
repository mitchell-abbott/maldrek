package hooks

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func TestEvaluateStopHookActiveFreezeStateless(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/m1-3-freeze-latch")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	now := time.Now().UTC()

	cfg := makeWorkflowTestConfig("strict")
	cfg.Workflow.StateMachine = "enforce"
	cfg.Workflow.PlanConfirmation = "enforce"

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:             "feat/m1-3-freeze-latch",
		Phase:              sweepreceipt.WorkflowPhaseS1,
		PlanMode:           sweepreceipt.PlanModeDetailed,
		PlanConfirmed:      false,
		PlanConfirmPending: true,
		CommitStatus:       sweepreceipt.CommitStatusUncommitted,
	})

	if _, err := sweepreceipt.AcquireFreeze(ctx, repo, sweepreceipt.FreezeOptions{
		BaseRef: "main",
		Reason:  "frozen for review",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("AcquireFreeze: %v", err)
	}

	dec, err := evaluateStopHook(ctx, repo, cfg, GuardInput{SessionID: "sess-m1-3"}, GuardOptions{
		Event:   GuardEventStop,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}, HookFormatClaude, false)
	if err != nil {
		t.Fatalf("evaluateStopHook: %v", err)
	}
	if dec.Decision != GuardDecisionContinue || dec.Rule != "active_freeze" {
		t.Fatalf("evaluateStopHook = (%+v), want continue/active_freeze", dec)
	}

	wfState, found, err := readWorkflowStatePureFS(repo, "feat/m1-3-freeze-latch", cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env})
	if err != nil || !found || !wfState.PlanConfirmPending {
		t.Fatalf("workflow plan confirm stop latch mutated during active_freeze: state=%+v found=%v err=%v", wfState, found, err)
	}
}

func TestFormatCursorGuardOutputPreToolUseAdditionalContext(t *testing.T) {
	t.Parallel()
	wire, stderr, code, err := formatCursorGuardOutput(GuardDecision{
		Event:             GuardEventPreToolUse,
		Decision:          GuardDecisionAllow,
		AdditionalContext: "advisory context",
	})
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("formatCursorGuardOutput = (%s, %q, %d, %v), want exit 0 no stderr", wire, stderr, code, err)
	}
	got := string(wire)
	if !strings.Contains(got, `"permission":"allow"`) || !strings.Contains(got, `"additional_context":"advisory context"`) {
		t.Fatalf("formatCursorGuardOutput wire = %s, want permission allow + additional_context", got)
	}
}

func TestEvaluateWorkflowStateS6CodingBlockedAndS5StageAllowed(t *testing.T) {
	t.Parallel()
	repo := initWorkflowGitRepo(t, "feat/m1-5-s5-s6")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	cfg.Workflow.StateMachine = "enforce"
	opts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/m1-5-s5-s6",
		Phase:                sweepreceipt.WorkflowPhaseS6,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		ImplementationLocked: false,
		CommitStatus:         sweepreceipt.CommitStatusUncommitted,
	})
	req, adv := evaluateWorkflowStateForAction(repo, "feat/m1-5-s5-s6", cfg, opts, true, false, false, false)
	if req == nil || req.rule != sweepreceipt.ErrCodeWorkflowImplLocked || adv != "" {
		t.Fatalf("S6 coding = (%+v, %q), want %s", req, adv, sweepreceipt.ErrCodeWorkflowImplLocked)
	}

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/m1-5-s5-s6",
		Phase:                sweepreceipt.WorkflowPhaseS5,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		ImplementationLocked: true,
		CommitStatus:         sweepreceipt.CommitStatusUncommitted,
	})
	reqStage, advStage := evaluateWorkflowStateForAction(repo, "feat/m1-5-s5-s6", cfg, opts, false, false, true, false)
	if reqStage != nil || advStage != "" {
		t.Fatalf("S5 stage-only with implementation_locked=true = (%+v, %q), want allow", reqStage, advStage)
	}
	reqCommit, _ := evaluateWorkflowStateForAction(repo, "feat/m1-5-s5-s6", cfg, opts, false, true, true, false)
	if reqCommit == nil || reqCommit.rule != sweepreceipt.ErrCodeWorkflowTransitionDenied {
		t.Fatalf("S5 stage+commit = %+v, want %s", reqCommit, sweepreceipt.ErrCodeWorkflowTransitionDenied)
	}
}

func TestCheckWorkflowDeliveryGateSweepGateModesAndHelpers(t *testing.T) {
	t.Parallel()
	repo := initWorkflowGitRepo(t, "feat/m1-7-delivery")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	liveTree := strings.Repeat("a", 64)
	staleTree := strings.Repeat("b", 64)

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/m1-7-delivery",
		BaseRef:                "release/next",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		BoundNonExemptTreeHash: staleTree,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "sweep-1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: staleTree,
		}},
	})

	// sweep_gate = enforce returns sweepProblems (no wfProblems).
	cfgEnf := makeWorkflowTestConfig("strict")
	cfgEnf.Workflow.StateMachine = "enforce"
	cfgEnf.Workflow.SweepGate = "enforce"
	if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/m1-7-delivery", liveTree, false, cfgEnf, GuardOptions{HomeDir: home, Config: cfgEnf, Env: env}); len(wfProbs) != 0 || len(sweepProbs) == 0 {
		t.Fatalf("sweep_gate=enforce = (wf=%v, sweep=%v), want empty wf and non-empty sweep", wfProbs, sweepProbs)
	}

	// sweep_gate = advisory still reports sweepProblems for caller routing (empty wfProblems).
	cfgAdv := makeWorkflowTestConfig("strict")
	cfgAdv.Workflow.StateMachine = "enforce"
	cfgAdv.Workflow.SweepGate = "advisory"
	if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/m1-7-delivery", liveTree, false, cfgAdv, GuardOptions{HomeDir: home, Config: cfgAdv, Env: env}); len(wfProbs) != 0 || len(sweepProbs) == 0 {
		t.Fatalf("sweep_gate=advisory = (wf=%v, sweep=%v), want empty wf and non-empty sweep", wfProbs, sweepProbs)
	}

	// sweep_gate = off skips tree-hash checks.
	cfgOff := makeWorkflowTestConfig("strict")
	cfgOff.Workflow.StateMachine = "enforce"
	cfgOff.Workflow.SweepGate = "off"
	if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/m1-7-delivery", liveTree, false, cfgOff, GuardOptions{HomeDir: home, Config: cfgOff, Env: env}); len(wfProbs) != 0 || len(sweepProbs) != 0 {
		t.Fatalf("sweep_gate=off = (wf=%v, sweep=%v), want (nil, nil)", wfProbs, sweepProbs)
	}

	// Shared helpers: resolveWorkflowBaseRefFallback, prePushMetaKey, lookupPrePushBranchMeta.
	gotBase := resolveWorkflowBaseRefFallback(repo, "feat/m1-7-delivery", cfgEnf, GuardOptions{HomeDir: home, Config: cfgEnf, Env: env})
	if gotBase != "release/next" {
		t.Fatalf("resolveWorkflowBaseRefFallback = %q, want release/next", gotBase)
	}
	if gotOff := resolveWorkflowBaseRefFallback(repo, "feat/m1-7-delivery", makeWorkflowTestConfig("light"), GuardOptions{HomeDir: home, Env: env}); gotOff != "" {
		t.Fatalf("resolveWorkflowBaseRefFallback(state_machine=off) = %q, want empty", gotOff)
	}
	sha := strings.Repeat("1", 40)
	metaMap := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "release/next", false): {nonExemptTreeHash: liveTree},
		strings.ToLower(sha):                       {nonExemptTreeHash: staleTree},
	}
	if m, ok := lookupPrePushBranchMeta(metaMap, strings.ToUpper(sha), "release/next", false); !ok || m.nonExemptTreeHash != liveTree {
		t.Fatalf("lookupPrePushBranchMeta(composite) = (%+v, %v), want liveTree", m, ok)
	}
	if m, ok := lookupPrePushBranchMeta(metaMap, sha, "other/base", false); !ok || m.nonExemptTreeHash != staleTree {
		t.Fatalf("lookupPrePushBranchMeta(fallback) = (%+v, %v), want staleTree", m, ok)
	}
	ciMetaMap := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "Release/Next", true): {nonExemptTreeHash: liveTree},
	}
	if m, ok := lookupPrePushBranchMeta(ciMetaMap, sha, "release/next", true); !ok || m.nonExemptTreeHash != liveTree {
		t.Fatalf("lookupPrePushBranchMeta(caseInsensitive) = (%+v, %v), want liveTree", m, ok)
	}
	if _, ok := lookupPrePushBranchMeta(ciMetaMap, sha, "Release/Next", false); ok {
		t.Fatalf("lookupPrePushBranchMeta(caseSensitive mismatch) unexpectedly matched case-insensitive key")
	}
}

func TestEvaluateStopHookSubagentEarlyAllowUnderActiveFreeze(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/r1-k21-subagent-stop")
	home := t.TempDir()
	env := map[string]string{
		"HOME":                         home,
		"MALDREK_LEAD_CONVERSATION_ID": "lead-conv-1",
	}
	now := time.Now().UTC()
	cfg := makeWorkflowTestConfig("strict")
	if _, err := sweepreceipt.AcquireFreeze(ctx, repo, sweepreceipt.FreezeOptions{
		BaseRef: "main",
		Reason:  "frozen for review",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("AcquireFreeze: %v", err)
	}

	fullyIdle := true
	cases := []struct {
		name     string
		format   string
		input    GuardInput
		event    string
		wantDec  string
		wantRule string
	}{
		{
			name:   "antigravity_non_lead_worker_allows",
			format: HookFormatAntigravity,
			input: GuardInput{
				ConversationID:    "subagent-conv-2",
				FullyIdle:         &fullyIdle,
				TerminationReason: "NO_TOOL_CALL",
			},
			event:   GuardEventStop,
			wantDec: GuardDecisionAllow,
		},
		{
			name:   "claude_agent_type_allows",
			format: HookFormatClaude,
			input: GuardInput{
				AgentType: "code-review",
				SessionID: "sess-1",
			},
			event:   GuardEventStop,
			wantDec: GuardDecisionAllow,
		},
		{
			name:   "subagent_stop_flag_allows",
			format: HookFormatClaude,
			input: GuardInput{
				isSubagentStop: true,
				SessionID:      "sess-2",
			},
			event:   GuardEventStop,
			wantDec: GuardDecisionAllow,
		},
		{
			name:   "copilot_subagent_stop_event_allows",
			format: HookFormatCopilot,
			input: GuardInput{
				SessionID: "sess-3",
			},
			event:   "subagentStop",
			wantDec: GuardDecisionAllow,
		},
		{
			name:   "antigravity_lead_still_continues_on_freeze",
			format: HookFormatAntigravity,
			input: GuardInput{
				ConversationID:    "lead-conv-1",
				FullyIdle:         &fullyIdle,
				TerminationReason: "NO_TOOL_CALL",
			},
			event:    GuardEventStop,
			wantDec:  GuardDecisionContinue,
			wantRule: "active_freeze",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := evaluateStopHook(ctx, repo, cfg, tc.input, GuardOptions{
				Event:   tc.event,
				HomeDir: home,
				Config:  cfg,
				Env:     env,
				Now:     func() time.Time { return now },
			}, tc.format, false)
			if err != nil {
				t.Fatalf("evaluateStopHook error: %v", err)
			}
			if dec.Decision != tc.wantDec || dec.Rule != tc.wantRule {
				t.Fatalf("evaluateStopHook = (decision=%q, rule=%q), want (%q, %q)", dec.Decision, dec.Rule, tc.wantDec, tc.wantRule)
			}
		})
	}
}

func TestEvaluateStopHookAntigravityUnsetLeadIDAllowsUnderFreeze(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/r2-k2-unset-lead")
	home := t.TempDir()
	envUnset := map[string]string{"HOME": home}
	envLead := map[string]string{"HOME": home, "MALDREK_LEAD_CONVERSATION_ID": "lead-conv-r2k2"}
	now := time.Now().UTC()
	cfg := makeWorkflowTestConfig("strict")

	if _, err := sweepreceipt.AcquireFreeze(ctx, repo, sweepreceipt.FreezeOptions{
		BaseRef: "main",
		Reason:  "frozen for review",
		HomeDir: home,
		Config:  cfg,
		Env:     envUnset,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("AcquireFreeze: %v", err)
	}

	fullyIdle := true
	input := GuardInput{
		ConversationID:    "lead-conv-r2k2",
		FullyIdle:         &fullyIdle,
		TerminationReason: "NO_TOOL_CALL",
	}
	decUnset, err := evaluateStopHook(ctx, repo, cfg, input, GuardOptions{
		Event:   GuardEventStop,
		HomeDir: home,
		Config:  cfg,
		Env:     envUnset,
		Now:     func() time.Time { return now },
	}, HookFormatAntigravity, false)
	if err != nil {
		t.Fatalf("evaluateStopHook (unset lead ID): %v", err)
	}
	if decUnset.Decision != GuardDecisionAllow {
		t.Fatalf("evaluateStopHook (unset lead ID) = %+v, want allow", decUnset)
	}

	decLead, err := evaluateStopHook(ctx, repo, cfg, input, GuardOptions{
		Event:   GuardEventStop,
		HomeDir: home,
		Config:  cfg,
		Env:     envLead,
		Now:     func() time.Time { return now },
	}, HookFormatAntigravity, false)
	if err != nil {
		t.Fatalf("evaluateStopHook (matching lead ID): %v", err)
	}
	if decLead.Decision != GuardDecisionContinue || decLead.Rule != "active_freeze" {
		t.Fatalf("evaluateStopHook (matching lead ID) = %+v, want continue/active_freeze", decLead)
	}
}
