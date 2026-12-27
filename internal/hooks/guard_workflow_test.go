package hooks

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/checks"
	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/sweepreceipt"
)

func initWorkflowGitRepo(t *testing.T, branch string) string {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	writeTestFile(t, filepath.Join(repo, "README.md"), "# Test Repo\n", 0o644)
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
	if branch != "" && branch != "main" {
		runGit("checkout", "-b", branch)
	}
	return repo
}

func makeWorkflowTestConfig(profile string) *config.Config {
	cfg, err := config.DefaultConfigForProfile(profile)
	if err != nil {
		panic(err)
	}
	cfg.Mode = config.ModeProject
	cfg.Git.DefaultBranch = "main"
	cfg.Workflow = config.DefaultWorkflowConfigForProfile(profile)
	return cfg
}

func seedWorkflowState(t *testing.T, repo, home string, st *sweepreceipt.BranchWorkflowState) {
	t.Helper()
	resOpts := config.ResolveOptions{HomeDir: home, Env: map[string]string{"HOME": home}}
	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, resOpts)
	if err != nil {
		t.Fatalf("ResolveWorkflowStoreDir: %v", err)
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatalf("mkdir workflow dir: %v", err)
	}
	key, err := sweepreceipt.SpecBranchKey(st.Branch)
	if err != nil {
		t.Fatalf("SpecBranchKey: %v", err)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = sweepreceipt.WorkflowSchemaVersion
	}
	if st.Tasks == nil {
		st.Tasks = []sweepreceipt.WorkflowTask{}
	}
	if st.History == nil {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		st.History = []sweepreceipt.WorkflowTransitionEntry{{
			From:      sweepreceipt.WorkflowPhaseS0,
			To:        st.Phase,
			Event:     "seed",
			Timestamp: now,
		}}
	}
	if st.CreatedAt == "" {
		st.CreatedAt = st.History[0].Timestamp
	}
	if st.UpdatedAt == "" {
		st.UpdatedAt = st.History[len(st.History)-1].Timestamp
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatalf("marshal workflow state: %v", err)
	}
	writeTestFile(t, filepath.Join(wfDir, key+".json"), string(raw)+"\n", 0o600)
}

func TestOD2ThreeTOMLAntiTamperAndCommandSplit(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/od2")
	home := t.TempDir()
	env := map[string]string{"HOME": home}

	// Write existing .stewardkit.toml so init-on-existing is tested.
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)
	writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[stewardkit]\norchestration_mode = \"auto\"\n", 0o644)
	userCfgDir := filepath.Join(home, ".config", "stewardkit")
	writeTestFile(t, filepath.Join(userCfgDir, "config.toml"), "[stewardkit]\nprofile = \"strict\"\n", 0o600)

	// Grant allow-once --action all to prove ZERO bypass under OD-2.
	cfg := makeWorkflowTestConfig("strict")
	cfg.Workflow.StateMachine = "off"
	_, err := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionAll,
		Reason:  "owner test",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("GrantAllowOnce: %v", err)
	}

	opts := GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	}

	deniedCases := []struct {
		name  string
		tool  string
		input map[string]any
	}{
		{"write_shared_toml", "Write", map[string]any{"file_path": filepath.Join(repo, config.ConfigFilename), "content": ""}},
		{"edit_local_toml", "Edit", map[string]any{"file_path": filepath.Join(repo, config.LocalConfigFilename), "old_string": "a", "new_string": "b"}},
		{"write_user_toml", "Write", map[string]any{"file_path": filepath.Join(userCfgDir, "config.toml"), "content": ""}},
		{"shell_redirect_shared_toml", "Bash", map[string]any{"command": "echo x > .stewardkit.toml"}},
		{"shell_redirect_local_toml", "Bash", map[string]any{"command": "echo x > .stewardkit.local.toml"}},
		{"shell_redirect_user_toml", "Bash", map[string]any{"command": "echo x > ~/.config/stewardkit/config.toml"}},
		{"user_config_init", "Bash", map[string]any{"command": "stewardkit user-config init"}},
		{"user_config_backfill", "Bash", map[string]any{"command": "stewardkit user-config backfill"}},
		{"user_config_set_tier", "Bash", map[string]any{"command": "stewardkit user-config set-tier --harness claude --tier standard --model claude-sonnet-4"}},
		{"init_existing_toml", "Bash", map[string]any{"command": "stewardkit init --profile light"}},
		{"init_existing_toml_force", "Bash", map[string]any{"command": "stewardkit init --force --profile light"}},
		{"workflow_reset", "Bash", map[string]any{"command": "stewardkit workflow reset --reason bypass"}},
	}

	for _, tc := range deniedCases {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(GuardInput{ToolName: tc.tool, Cwd: repo, AgentType: "backend", ToolInput: tc.input})
			dec, err := EvaluateGuard(ctx, repo, raw, opts)
			if err != nil {
				t.Fatalf("EvaluateGuard error: %v", err)
			}
			if dec.Decision != GuardDecisionDeny || dec.Rule != "git_hook_bypass" {
				t.Fatalf("got decision=%q rule=%q reason=%q, want deny/git_hook_bypass", dec.Decision, dec.Rule, dec.Reason)
			}
			if dec.AllowOnceConsumed {
				t.Fatalf("allow-once token must NEVER be consumed by OD-2 anti-tamper denial")
			}
		})
	}

	// Explicitly allowed non-destructive / read-only variants.
	freshRepo := initWorkflowGitRepo(t, "feat/fresh-init")
	allowedCases := []struct {
		name string
		root string
		cmd  string
	}{
		{"init_absent_toml", freshRepo, "stewardkit init --profile standard"},
		{"init_detect_existing", repo, "stewardkit init --detect"},
		{"init_dry_run_existing", repo, "stewardkit init --dry-run --profile light"},
		{"sync_backfill_config", repo, "stewardkit sync --backfill-config"},
		{"sync_check", repo, "stewardkit sync --check"},
		{"user_config_show", repo, "stewardkit user-config show"},
		{"user_config_backfill_dry_run", repo, "stewardkit user-config backfill --dry-run"},
		{"user_config_set_tier_dry_run", repo, "stewardkit user-config set-tier --dry-run --harness claude --tier standard --model x"},
	}

	for _, tc := range allowedCases {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			c := makeWorkflowTestConfig("strict")
			c.Workflow.StateMachine = "off"
			raw, _ := json.Marshal(GuardInput{
				ToolName:  "Bash",
				Cwd:       tc.root,
				AgentType: "backend",
				ToolInput: map[string]any{"command": tc.cmd},
			})
			dec, err := EvaluateGuard(ctx, tc.root, raw, GuardOptions{
				Event:   GuardEventPreToolUse,
				Format:  HookFormatClaude,
				HomeDir: home,
				Config:  c,
				Env:     env,
			})
			if err != nil {
				t.Fatalf("EvaluateGuard error: %v", err)
			}
			if dec.Decision != GuardDecisionAllow {
				t.Fatalf("cmd %q got decision=%q rule=%q reason=%q, want allow", tc.cmd, dec.Decision, dec.Rule, dec.Reason)
			}
		})
	}
}

func TestWorkflowStateMachinePreToolUseDefenses(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/wf-gates")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	cfg.Specialists.ArchitectHandoff = "off" // isolate workflow state machine gates from spec gate
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.ModelFloorEnforcement = "off"
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.CoordinatorAckPause = "off"

	evalWrite := func(rel string) *GuardDecision {
		t.Helper()
		raw, _ := json.Marshal(GuardInput{
			ToolName:  "Write",
			Cwd:       repo,
			AgentType: "backend",
			ToolInput: map[string]any{"file_path": filepath.Join(repo, rel), "content": "package a\n"},
		})
		dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  HookFormatClaude,
			HomeDir: home,
			Config:  cfg,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("EvaluateGuard write %s: %v", rel, err)
		}
		return dec
	}

	evalCommit := func() *GuardDecision {
		t.Helper()
		raw, _ := json.Marshal(GuardInput{
			ToolName:  "Bash",
			Cwd:       repo,
			AgentType: "git-workflow",
			ToolInput: map[string]any{"command": "git commit -m test"},
		})
		dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  HookFormatClaude,
			HomeDir: home,
			Config:  cfg,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("EvaluateGuard commit: %v", err)
		}
		return dec
	}

	// Defense #11: missing branch workflow blocks code writes & commits.
	if dec := evalWrite("internal/foo.go"); dec.Decision != GuardDecisionDeny || dec.Rule != sweepreceipt.ErrCodeWorkflowPlanMissing {
		t.Fatalf("missing workflow write = (%q, %q), want deny/%s", dec.Decision, dec.Rule, sweepreceipt.ErrCodeWorkflowPlanMissing)
	}
	if dec := evalCommit(); dec.Decision != GuardDecisionDeny || dec.Rule != sweepreceipt.ErrCodeWorkflowPlanMissing {
		t.Fatalf("missing workflow commit = (%q, %q), want deny/%s", dec.Decision, dec.Rule, sweepreceipt.ErrCodeWorkflowPlanMissing)
	}

	// Defense #3: discovery mode blocks coding writes & commits.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/wf-gates",
		Phase:         sweepreceipt.WorkflowPhaseS1,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDiscovery,
		PlanConfirmed: true,
	})
	if dec := evalWrite("internal/foo.go"); dec.Decision != GuardDecisionDeny || dec.Rule != sweepreceipt.ErrCodeWorkflowDiscoveryMode {
		t.Fatalf("discovery mode write = (%q, %q), want deny/%s", dec.Decision, dec.Rule, sweepreceipt.ErrCodeWorkflowDiscoveryMode)
	}

	// Defense #7: S2 & S9 block coding writes & commits.
	for _, phase := range []string{sweepreceipt.WorkflowPhaseS2, sweepreceipt.WorkflowPhaseS9} {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/wf-gates",
			Phase:         phase,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
		})
		if dec := evalWrite("internal/foo.go"); dec.Decision != GuardDecisionDeny {
			t.Fatalf("phase %s write = %q, want deny", phase, dec.Decision)
		}
		if dec := evalCommit(); dec.Decision != GuardDecisionDeny {
			t.Fatalf("phase %s commit = %q, want deny", phase, dec.Decision)
		}
	}

	// Defense #8: ImplementationLocked blocks coding writes.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/wf-gates",
		Phase:                sweepreceipt.WorkflowPhaseS7A,
		CommitStatus:         sweepreceipt.CommitStatusCommittedUnswept,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		ImplementationLocked: true,
	})
	if dec := evalWrite("internal/foo.go"); dec.Decision != GuardDecisionDeny || dec.Rule != sweepreceipt.ErrCodeWorkflowImplLocked {
		t.Fatalf("S7A locked write = (%q, %q), want deny/%s", dec.Decision, dec.Rule, sweepreceipt.ErrCodeWorkflowImplLocked)
	}

	// S4 unlocked allows coding writes and send_message.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/wf-gates",
		Phase:                sweepreceipt.WorkflowPhaseS4,
		CommitStatus:         sweepreceipt.CommitStatusUncommitted,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		ImplementationLocked: false,
	})
	if dec := evalWrite("internal/foo.go"); dec.Decision != GuardDecisionAllow {
		t.Fatalf("S4 unlocked write = (%q, %q, %q), want allow", dec.Decision, dec.Rule, dec.Reason)
	}

	// send_message blocked in S2, allowed in S4.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/wf-gates",
		Phase:         sweepreceipt.WorkflowPhaseS2,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
	})
	msgRaw, _ := json.Marshal(GuardInput{
		ToolName:  "send_message",
		Cwd:       repo,
		ToolInput: map[string]any{"recipient": "coder-1", "message": "Implement feature in internal/foo.go"},
	})
	msgDec, err := EvaluateGuard(ctx, repo, msgRaw, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("EvaluateGuard send_message: %v", err)
	}
	if msgDec.Decision != GuardDecisionDeny {
		t.Fatalf("S2 send_message = (%q, %q), want deny", msgDec.Decision, msgDec.Rule)
	}

	// state_machine="advisory" allows with advisory context.
	cfgAdv := makeWorkflowTestConfig("standard")
	cfgAdv.Workflow.StateMachine = "advisory"
	cfgAdv.Specialists.ArchitectHandoff = "off"
	cfgAdv.Specialists.ModelFloorEnforcement = "off"
	cfgAdv.Specialists.RequireExplicitModel = "off"
	cfgAdv.Specialists.CoordinatorAckPause = "off"
	rawAdv, _ := json.Marshal(GuardInput{
		ToolName:  "Write",
		Cwd:       repo,
		AgentType: "backend",
		ToolInput: map[string]any{"file_path": filepath.Join(repo, "internal/foo.go"), "content": "package a\n"},
	})
	advDec, err := EvaluateGuard(ctx, repo, rawAdv, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfgAdv,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("EvaluateGuard advisory: %v", err)
	}
	if advDec.Decision != GuardDecisionAllow || !strings.Contains(advDec.AdditionalContext, "Workflow advisory") {
		t.Fatalf("advisory write = (%q, ctx=%q), want allow with Workflow advisory", advDec.Decision, advDec.AdditionalContext)
	}
}

func TestWorkflowPlanConfirmStopLatch(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/stop-latch")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:             "feat/stop-latch",
		Phase:              sweepreceipt.WorkflowPhaseS1,
		CommitStatus:       sweepreceipt.CommitStatusUncommitted,
		PlanMode:           sweepreceipt.PlanModeDetailed,
		PlanSHA256:         "abc123",
		PlanConfirmed:      false,
		PlanConfirmPending: true,
		CreatedAt:          t0.Format(time.RFC3339Nano),
		UpdatedAt:          t0.Format(time.RFC3339Nano),
		History: []sweepreceipt.WorkflowTransitionEntry{{
			From:      sweepreceipt.WorkflowPhaseS0,
			To:        sweepreceipt.WorkflowPhaseS1,
			Event:     "init",
			Timestamp: t0.Format(time.RFC3339Nano),
		}},
	})

	confirmRaw, _ := json.Marshal(GuardInput{
		ToolName:  "Bash",
		Cwd:       repo,
		ToolInput: map[string]any{"command": "stewardkit workflow confirm --owner-approved"},
	})
	// Stop-capable harness (cursor): same-turn confirm MUST be blocked until Stop clears it.
	dec1, err := EvaluateGuard(ctx, repo, confirmRaw, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatCursor,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return t0.Add(time.Second) },
	})
	if err != nil {
		t.Fatalf("EvaluateGuard confirm before Stop: %v", err)
	}
	if dec1.Decision != GuardDecisionDeny || dec1.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("same-turn confirm on Stop-capable harness = (%q, %q), want deny/workflow_plan_confirm_pending", dec1.Decision, dec1.Rule)
	}

	// Non-Stop harness (claude): does not deadlock workflow confirm --owner-approved.
	decNonStop, err := EvaluateGuard(ctx, repo, confirmRaw, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return t0.Add(time.Second) },
	})
	if err != nil || decNonStop.Decision != GuardDecisionAllow {
		t.Fatalf("non-Stop harness confirm = (%+v, %v), want allow", decNonStop, err)
	}

	// Simulate lead Stop yield on Stop-capable harness.
	stopRaw, _ := json.Marshal(GuardInput{Cwd: repo})
	stopDec, err := EvaluateGuard(ctx, repo, stopRaw, GuardOptions{
		Event:   GuardEventStop,
		Format:  HookFormatCursor,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return t0.Add(2 * time.Second) },
	})
	if err != nil || stopDec.Decision != GuardDecisionAllow {
		t.Fatalf("Stop hook = (%+v, %v), want allow", stopDec, err)
	}

	// Next-turn confirm is now allowed!
	dec2, err := EvaluateGuard(ctx, repo, confirmRaw, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatCursor,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return t0.Add(3 * time.Second) },
	})
	if err != nil {
		t.Fatalf("EvaluateGuard confirm after Stop: %v", err)
	}
	if dec2.Decision != GuardDecisionAllow {
		t.Fatalf("post-Stop confirm = (%q, %q, %q), want allow", dec2.Decision, dec2.Rule, dec2.Reason)
	}
}

func TestUserDomainModelOverrideSovereignty(t *testing.T) {
	cfg := makeWorkflowTestConfig("strict")
	cfg.Specialists.TierMap = map[string]config.HarnessTierMap{
		"claude": {
			Lightweight: []string{"claude-haiku-4"},
			Standard:    []string{"claude-sonnet-4"},
			Flagship:    []string{"claude-opus-4"},
			Domains: map[string][]string{
				"security-audit": {"claude-sonnet-4"},
			},
		},
	}

	bound := subagentBoundResolution{
		boundDomain: "security-audit",
		boundSkill:  ".stewardkit/specialists/security-audit/SKILL.md",
		boundTier:   "flagship",
		boundEffort: "high",
	}

	// User-authorized lower model in .domains.security-audit MUST succeed under enforce.
	deny, _, _ := evaluateSingleWorkerModels([]string{"claude-sonnet-4"}, "/repo", "task", "claude", bound, cfg)
	if deny != nil {
		t.Fatalf("user-authorized .domains.security-audit model denied: %+v", deny)
	}

	// Unlisted weaker model MUST STILL fail closed under enforce.
	deny, _, _ = evaluateSingleWorkerModels([]string{"claude-haiku-4"}, "/repo", "task", "claude", bound, cfg)
	if deny == nil || deny.rule != "model_below_floor" {
		t.Fatalf("unlisted weaker model = %+v, want model_below_floor deny", deny)
	}

	// Advisory mode allows even unlisted weaker model with advisory text.
	cfg.Specialists.ModelFloorEnforcement = "advisory"
	deny, adv, _ := evaluateSingleWorkerModels([]string{"claude-haiku-4"}, "/repo", "task", "claude", bound, cfg)
	if deny != nil || !strings.Contains(adv, "advisory") {
		t.Fatalf("advisory mode = (deny=%+v, adv=%q), want allow + advisory", deny, adv)
	}

	// Off mode allows without denial.
	cfg.Specialists.ModelFloorEnforcement = "off"
	deny, _, _ = evaluateSingleWorkerModels([]string{"claude-haiku-4"}, "/repo", "task", "claude", bound, cfg)
	if deny != nil {
		t.Fatalf("off mode = %+v, want nil deny", deny)
	}
}

func TestConfigDrivenArchitectGateInLightProfile(t *testing.T) {
	cfg := makeWorkflowTestConfig("light")
	cfg.Specialists.ArchitectHandoff = "auto"
	active, mode := isArchitectSpecGateActive("/repo", cfg, false)
	if !active || mode != "auto" {
		t.Fatalf("light + architect_handoff=auto = (%v, %q), want (true, auto)", active, mode)
	}
}

func TestCheckDirectMergeReceipt(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")

	sc := parsedShellCmd{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", "feat/x"}}
	reqs, adv := checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 1 || reqs[0].rule != "direct_merge_unverified" || adv != "" {
		t.Fatalf("enforce direct-merge = (reqs=%+v, adv=%q), want direct_merge_unverified", reqs, adv)
	}

	cfg.Workflow.SweepGate = "advisory"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 0 || !strings.Contains(adv, "Direct-merge sweep advisory") {
		t.Fatalf("advisory direct-merge = (reqs=%+v, adv=%q), want advisory", reqs, adv)
	}

	cfg.Workflow.SweepGate = "off"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 0 || adv != "" {
		t.Fatalf("off direct-merge = (reqs=%+v, adv=%q), want silent pass", reqs, adv)
	}
}

func TestGitRunWorkflowStateDefense9(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/hookless")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	// Pre-commit: missing workflow fails under enforce.
	res := checkPreCommitWorkflowState(ctx, repo, repo, "", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
	if res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
		t.Fatalf("pre-commit missing workflow = %+v, want fail/workflow_plan_missing", res)
	}

	// Pre-commit: non-monotonic history fails closed.
	t2 := time.Date(2026, 12, 26, 12, 0, 5, 0, time.UTC)
	t1 := t2.Add(-5 * time.Second)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/hookless",
		Phase:         sweepreceipt.WorkflowPhaseS6,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS1, Event: "init", Timestamp: t2.Format(time.RFC3339Nano)},
			{From: sweepreceipt.WorkflowPhaseS1, To: sweepreceipt.WorkflowPhaseS6, Event: "backfill", Timestamp: t1.Format(time.RFC3339Nano)},
		},
	})
	res = checkPreCommitWorkflowState(ctx, repo, repo, "", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
	if res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "non-monotonic") {
		t.Fatalf("pre-commit non-monotonic = %+v, want fail/non-monotonic", res)
	}

	// Pre-push: backfilled VerifiedAt before commit timestamp fails closed.
	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))
	pastTS := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/hookless",
		Phase:         sweepreceipt.WorkflowPhaseS10,
		CommitStatus:  sweepreceipt.CommitStatusDeliverable,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:         "audit",
			Title:      "Audit",
			Slot:       sweepreceipt.TaskSlotInLoop,
			Status:     sweepreceipt.TaskStatusClean,
			VerifiedAt: pastTS,
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "ok", Timestamp: time.Now().UTC().Format(time.RFC3339Nano)},
		},
	})
	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/hookless",
		LocalSHA:  headSHA,
		RemoteRef: "refs/heads/feat/hookless",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	pushRes := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, map[string]prePushBranchMeta{}, updates, opts)
	if pushRes == nil || pushRes.Status != checks.StatusFail || !strings.Contains(pushRes.Detail, "backfilled stamp") {
		t.Fatalf("pre-push backfilled VerifiedAt = %+v, want fail/backfilled stamp", pushRes)
	}
}

func TestCompactReminderWorkflowStateAndJSON(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/compact-wf")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/compact-wf",
		Phase:         sweepreceipt.WorkflowPhaseS1,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: false,
		Round:         2,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:             "audit",
			Title:          "Audit",
			Slot:           sweepreceipt.TaskSlotInLoop,
			Status:         sweepreceipt.TaskStatusPending,
			OwnerConfirmed: true,
		}},
	})

	res, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:   GuardEventPreCompact,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder: %v", err)
	}
	if res.Workflow == nil || res.Workflow.Phase != sweepreceipt.WorkflowPhaseS1 {
		t.Fatalf("compact workflow = %+v, want phase S1", res.Workflow)
	}
	if len(res.Workflow.LockedTasks) != 1 || !strings.Contains(res.Workflow.LockedTasks[0], "audit") {
		t.Fatalf("compact locked tasks = %v, want audit", res.Workflow.LockedTasks)
	}
	if !strings.Contains(res.ReminderMarkdown, "**Workflow State:**") {
		t.Fatalf("reminder markdown missing Workflow State line:\n%s", res.ReminderMarkdown)
	}
	// Verify JSON uses non-nil array and no HTML escaping.
	var wf CompactWorkflowState
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatalf("marshal empty CompactWorkflowState: %v", err)
	}
	if !strings.Contains(string(raw), `"locked_tasks":[]`) {
		t.Fatalf("expected non-nil empty locked_tasks array, got %s", raw)
	}
}

func TestSliceR2B_InitEmptyTargetRootAndShellConfigTamperK2(t *testing.T) {
	cfg := makeWorkflowTestConfig("strict")
	opts := GuardOptions{HomeDir: t.TempDir(), Config: cfg, Env: map[string]string{}}

	// Empty targetRoot on non-dry-run/non-detect/non-help stewardkit init fails closed.
	dec := checkStewardkitInitAntiTamper(
		[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"init"}}},
		"", "", "", cfg, GuardEventPreToolUse, opts,
	)
	if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "git_hook_bypass" {
		t.Fatalf("empty targetRoot init = %+v, want deny/git_hook_bypass", dec)
	}

	// Shell write commands targeting .stewardkit.toml are collected for anti-tamper.
	for _, bin := range []string{"tee", "cp", "sed", "rm"} {
		st := &shellParseState{}
		collectShellConfigWriteCmdTargets(bin, []string{config.ConfigFilename}, st)
		if len(st.configTamperTargets) != 1 || st.configTamperTargets[0] != config.ConfigFilename {
			t.Errorf("collectShellConfigWriteCmdTargets(%s, %s) = %v, want [%s]", bin, config.ConfigFilename, st.configTamperTargets, config.ConfigFilename)
		}
	}
}

func TestSliceR2B_AllowAgentAllowOnceAndMixedResolveK2CatchA(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/k2-catch-a")
	home := t.TempDir()
	env := map[string]string{"HOME": home}

	// 1. allow_agent_allow_once = false blocks ALL agent hooks allow-once calls.
	cfgOff := makeWorkflowTestConfig("strict")
	cfgOff.Hygiene.AllowAgentAllowOnce = false
	for _, args := range [][]string{
		{"hooks", "allow-once"},
		{"hooks", "allow-once", "--action", "all"},
		{"hooks", "allow-once", "--action", "lead-edit"},
		{"hooks", "allow-once", "--action", "workflow-override"},
	} {
		dec := checkStewardkitAgentAllowOnce(args, repo, cfgOff, GuardEventPreToolUse)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "agent_allow_once_blocked" {
			t.Errorf("allow_agent_allow_once=false args=%v => %+v, want deny/agent_allow_once_blocked", args, dec)
		}
	}

	// 2. allow_agent_allow_once = true permits omitted, all, and non-owner-only actions,
	//    while blocking --action workflow-override and --action=workflow-override.
	cfgOn := makeWorkflowTestConfig("strict")
	cfgOn.Hygiene.AllowAgentAllowOnce = true
	for _, args := range [][]string{
		{"hooks", "allow-once"},
		{"hooks", "allow-once", "--action", "all"},
		{"hooks", "allow-once", "--action", "lead-edit"},
		{"hooks", "allow-once", "--action", "git-mutate"},
		{"hooks", "allow-once", "--action", "protected-file"},
		{"hooks", "allow-once", "--action", "model-inherit"},
		{"hooks", "allow-once", "--action", "architect-spec"},
		{"hooks", "allow-once", "--reason", "--action workflow-override"},
	} {
		if dec := checkStewardkitAgentAllowOnce(args, repo, cfgOn, GuardEventPreToolUse); dec != nil {
			t.Errorf("allow_agent_allow_once=true args=%v => %+v, want allow (nil)", args, dec)
		}
	}
	for _, args := range [][]string{
		{"hooks", "allow-once", "--action", "workflow-override"},
		{"hooks", "allow-once", "--action=workflow-override"},
		{"hooks", "allow-once", "--action", "lead-edit", "--action=workflow-override"},
	} {
		dec := checkStewardkitAgentAllowOnce(args, repo, cfgOn, GuardEventPreToolUse)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "agent_allow_once_blocked" {
			t.Errorf("allow_agent_allow_once=true owner-only args=%v => %+v, want deny/agent_allow_once_blocked", args, dec)
		}
	}

	// 3. Mixed [lead-edit, workflow-override] in resolveRequiredAllowOnce never collapses
	//    to AllowActionAll and never consumes an AllowActionAll token.
	opts := GuardOptions{HomeDir: home, Config: cfgOn, Env: env}
	if _, err := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionAll,
		Reason:  "owner grant all",
		HomeDir: home,
		Config:  cfgOn,
		Env:     env,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(all): %v", err)
	}
	mixed := []requiredAllowOnce{
		{action: sweepreceipt.AllowActionLeadEdit, rule: "lead_edit_blocked", reason: "lead edit"},
		{action: sweepreceipt.AllowActionWorkflowOverride, rule: "workflow_impl_locked", reason: "wf locked"},
	}
	dec, err := resolveRequiredAllowOnce(ctx, repo, repo, cfgOn, GuardEventPreToolUse, GuardInput{ToolName: "Edit"}, opts, mixed, "grant")
	if err != nil || dec == nil || dec.Decision != GuardDecisionDeny {
		t.Fatalf("mixed resolveRequiredAllowOnce = (%+v, %v), want deny", dec, err)
	}
	if !strings.Contains(dec.Reason, "cannot collapse to '--action all'") {
		t.Fatalf("expected non-collapse message, got %q", dec.Reason)
	}

	// 4. Duplicate owner-only rules preserve AllowActionWorkflowOverride (never AllowActionAll).
	sameOwnerOnly := []requiredAllowOnce{
		{action: sweepreceipt.AllowActionWorkflowOverride, rule: "workflow_impl_locked", reason: "wf locked 1"},
		{action: sweepreceipt.AllowActionWorkflowOverride, rule: "workflow_plan_missing", reason: "wf missing 2"},
	}
	dec2, err := resolveRequiredAllowOnce(ctx, repo, repo, cfgOn, GuardEventPreToolUse, GuardInput{ToolName: "Edit"}, opts, sameOwnerOnly, "grant")
	if err != nil || dec2 == nil || dec2.Decision != GuardDecisionDeny {
		t.Fatalf("same owner-only resolveRequiredAllowOnce = (%+v, %v), want deny", dec2, err)
	}
	if !strings.Contains(dec2.Reason, "--action workflow-override") || strings.Contains(dec2.Reason, "--action all") {
		t.Fatalf("expected preserved workflow-override action, got %q", dec2.Reason)
	}
}

func TestSliceR2B_PreCommitAndPrePushHardeningK3(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/k3-local")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	// Pre-commit blocks S7, S8, S8B, S10, and ImplementationLocked outside S6.
	for _, tc := range []struct {
		name   string
		phase  string
		locked bool
	}{
		{"S7", sweepreceipt.WorkflowPhaseS7, false},
		{"S8", sweepreceipt.WorkflowPhaseS8, false},
		{"S8B", sweepreceipt.WorkflowPhaseS8B, false},
		{"S10", sweepreceipt.WorkflowPhaseS10, false},
		{"S4_locked", sweepreceipt.WorkflowPhaseS4, true},
	} {
		t.Run("precommit_"+tc.name, func(t *testing.T) {
			seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
				Branch:               "feat/k3-local",
				Phase:                tc.phase,
				CommitStatus:         sweepreceipt.CommitStatusSweptClean,
				PlanMode:             sweepreceipt.PlanModeDetailed,
				PlanConfirmed:        true,
				ImplementationLocked: tc.locked,
				History: []sweepreceipt.WorkflowTransitionEntry{
					{From: sweepreceipt.WorkflowPhaseS0, To: tc.phase, Event: "seed", Timestamp: nowTS},
				},
			})
			res := checkPreCommitWorkflowState(ctx, repo, repo, "", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
			if res == nil || res.Status != checks.StatusFail {
				t.Fatalf("%s: got %+v, want fail", tc.name, res)
			}
		})
	}

	// Pre-push resolves LocalRef before RemoteRef and fails closed on empty BoundTreeHash,
	// empty BoundNonExemptTreeHash, and empty/malformed VerifiedAt.
	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))
	liveTree := "treehash-live-123"
	futureTS := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/k3-local",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: "",
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "t1",
			Title:         "T1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: "",
			VerifiedAt:    "",
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
		},
	})
	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/k3-local",
		LocalSHA:  headSHA,
		RemoteRef: "refs/heads/feat/k3-remote",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	meta := map[string]prePushBranchMeta{strings.ToLower(headSHA): {nonExemptTreeHash: liveTree}}
	pushRes := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, meta, updates, opts)
	if pushRes == nil || pushRes.Status != checks.StatusFail {
		t.Fatalf("pre-push empty bounds = %+v, want fail", pushRes)
	}
	if !strings.Contains(pushRes.Detail, "feat/k3-local") ||
		!strings.Contains(pushRes.Detail, "bound_tree_hash") ||
		!strings.Contains(pushRes.Detail, "bound_non_exempt_tree_hash") {
		t.Fatalf("pre-push detail missing expected local-ref / empty-bound diagnostics: %s", pushRes.Detail)
	}

	// Empty VerifiedAt with matching BoundTreeHash fails closed.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/k3-local",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveTree,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "t1",
			Title:         "T1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: liveTree,
			VerifiedAt:    "",
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
		},
	})
	pushResEmptyTS := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, meta, updates, opts)
	if pushResEmptyTS == nil || pushResEmptyTS.Status != checks.StatusFail || !strings.Contains(pushResEmptyTS.Detail, "missing verified_at") {
		t.Fatalf("pre-push empty VerifiedAt = %+v, want fail/missing verified_at", pushResEmptyTS)
	}

	// Malformed VerifiedAt also fails closed.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/k3-local",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveTree,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "t1",
			Title:         "T1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: liveTree,
			VerifiedAt:    "not-a-timestamp",
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
		},
	})
	pushResBadTS := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, meta, updates, opts)
	if pushResBadTS == nil || pushResBadTS.Status != checks.StatusFail || !strings.Contains(pushResBadTS.Detail, "invalid verified_at") {
		t.Fatalf("pre-push malformed VerifiedAt = %+v, want fail/invalid verified_at", pushResBadTS)
	}

	// Valid matching bounds pass cleanly (and reuse cache on duplicate ref updates).
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/k3-local",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveTree,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "t1",
			Title:         "T1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: liveTree,
			VerifiedAt:    futureTS,
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
		},
	})
	pushResOK := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, meta, append(updates, updates[0]), opts)
	if pushResOK == nil || pushResOK.Status != checks.StatusPass {
		t.Fatalf("pre-push valid bounds = %+v, want pass", pushResOK)
	}
}

func TestSliceR2B_DirectMergeMultiRefAndFailClosedK5(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	for _, tc := range []struct {
		name    string
		sub     string
		args    []string
		wantMsg string
	}{
		{"merge_two_refs", "merge", []string{"feat/a", "feat/b"}, `ref "feat/a"`},
		{"cherry_pick_two_refs", "cherry-pick", []string{"ref1", "ref2"}, `ref "ref1"`},
		{"rebase_ref", "rebase", []string{"feat/r"}, "direct-merge blocked"},
		{"merge_zero_refs", "merge", []string{"--no-ff"}, "missing an explicit source ref"},
		{"merge_head", "merge", []string{"HEAD"}, "ambiguous source ref HEAD"},
		{"merge_default_branch", "merge", []string{"main"}, "default branch"},
		{"rebase_invalid_ref", "rebase", []string{"--", "-badref"}, "invalid source ref"},
		{"rebase_dotdot_ref", "rebase", []string{"bad..ref"}, "unable to resolve head commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := parsedShellCmd{bin: "git", gitSub: tc.sub, gitArgs: tc.args}
			reqs, _ := checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, gOpts, false, false)
			if len(reqs) != 1 || reqs[0].rule != "direct_merge_unverified" || !strings.Contains(reqs[0].reason, tc.wantMsg) {
				t.Fatalf("%s: got %+v, want direct_merge_unverified containing %q", tc.name, reqs, tc.wantMsg)
			}
			if tc.name == "merge_two_refs" && !strings.Contains(reqs[0].reason, `ref "feat/b"`) {
				t.Fatalf("merge_two_refs did not verify second ref feat/b: %q", reqs[0].reason)
			}
			if tc.name == "cherry_pick_two_refs" && !strings.Contains(reqs[0].reason, `ref "ref2"`) {
				t.Fatalf("cherry_pick_two_refs did not verify second ref ref2: %q", reqs[0].reason)
			}
		})
	}
}

func TestSliceR2B_WorkflowStoreSymlinkAndCorruptStateK6(t *testing.T) {
	repo := initWorkflowGitRepo(t, "feat/k6-sym")
	home := t.TempDir()
	outside := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("ResolveWorkflowStoreDir: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(wfDir), 0o700); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := os.Symlink(outside, wfDir); err != nil {
		t.Fatalf("symlink workflow dir: %v", err)
	}

	if _, found, rerr := readWorkflowStatePureFS(repo, "feat/k6-sym", cfg, gOpts); rerr == nil || found {
		t.Fatalf("readWorkflowStatePureFS symlinked dir = (found=%v, err=%v), want error", found, rerr)
	}
	syncWorkflowPlanConfirmStopLatch(repo, cfg, gOpts, HookFormatCursor, true)
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("ReadDir(outside): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("syncWorkflowPlanConfirmStopLatch wrote %v outside symlink target", entries)
	}

	// Corrupt state (invalid phase) fails closed via ValidateBranchWorkflowState.
	_ = os.Remove(wfDir)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/k6-sym",
		Phase:         "S99_INVALID",
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
	})
	if _, _, rerr := readWorkflowStatePureFS(repo, "feat/k6-sym", cfg, gOpts); rerr == nil {
		t.Fatalf("expected corrupt workflow state error from ValidateBranchWorkflowState")
	}
}

func TestSliceR2B_WorkflowDomainsRepoWritesAndConfirmLatchK7K8(t *testing.T) {
	repo := initWorkflowGitRepo(t, "feat/k7-k8")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)

	// K7: domain classification.
	for _, dom := range []string{"backend", "testing", "prompt-engineering", "debugger", "specialist-author"} {
		if !isWorkflowMutatingDomain(dom) {
			t.Errorf("isWorkflowMutatingDomain(%q) = false, want true", dom)
		}
	}
	for _, dom := range []string{"git-workflow", "documentation", "researcher", "code-review"} {
		if isWorkflowMutatingDomain(dom) {
			t.Errorf("isWorkflowMutatingDomain(%q) = true, want false", dom)
		}
	}

	// Seed locked S3 state.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/k7-k8",
		Phase:                sweepreceipt.WorkflowPhaseS3,
		CommitStatus:         sweepreceipt.CommitStatusUncommitted,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		PlanConfirmPending:   true,
		PlanSHA256:           "sha-k7-k8",
		ImplementationLocked: true,
	})

	// K7: repo-writing stewardkit command with zero insideRepoPaths (sync/hooks/uninstall-repo)
	// is blocked in S3, while exempt-only findings record passes.
	reqsBlocked, _ := checkPreToolUseWorkflowGate(nil, nil, true, repo, cfg, gOpts, false, false)
	if len(reqsBlocked) != 1 || reqsBlocked[0].rule != sweepreceipt.ErrCodeWorkflowImplLocked {
		t.Fatalf("repo-write cmd without paths in S3 = %+v, want workflow_impl_locked", reqsBlocked)
	}
	reqsExempt, _ := checkPreToolUseWorkflowGate([]string{"docs/findings.md"}, nil, true, repo, cfg, gOpts, false, false)
	if len(reqsExempt) != 0 {
		t.Fatalf("exempt-only repo-write cmd in S3 = %+v, want allow", reqsExempt)
	}

	// K7: mutating domains blocked in S3; git-workflow/documentation allowed.
	for _, dom := range []string{"testing", "prompt-engineering", "debugger", "specialist-author"} {
		if req, _ := checkPreToolUseWorkflowGateForSpawn(repo, cfg, gOpts, false, []string{dom}); req == nil {
			t.Errorf("spawn domain %q in S3 = allow, want block", dom)
		}
	}
	for _, dom := range []string{"git-workflow", "documentation"} {
		if req, _ := checkPreToolUseWorkflowGateForSpawn(repo, cfg, gOpts, false, []string{dom}); req != nil {
			t.Errorf("spawn domain %q in S3 = %+v, want allow", dom, req)
		}
	}

	// K8: positional repo from non-git CWD, chained multi-command confirm, and hasChdir fail closed.
	decPos := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--help"}},
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--dry-run"}},
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", repo, "--owner-approved"}},
		},
		"", "", home, false, nil, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if decPos == nil || decPos.Decision != GuardDecisionDeny || decPos.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("positional-repo workflow confirm from non-git CWD = %+v, want deny/workflow_plan_confirm_pending", decPos)
	}
	// Chained confirm where the first command targets an unrelated branch without pending confirm
	// and the second targets the pending branch proves there is no early break.
	decChained := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--branch", "feat/clean-other", "--owner-approved"}},
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", repo, "--owner-approved"}},
		},
		repo, repo, home, false, cfg, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if decChained == nil || decChained.Decision != GuardDecisionDeny || decChained.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("chained workflow confirm = %+v, want deny/workflow_plan_confirm_pending", decChained)
	}
	decChdir := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--owner-approved"}}},
		repo, repo, home, true, cfg, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if decChdir == nil || decChdir.Decision != GuardDecisionDeny || decChdir.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("hasChdir workflow confirm = %+v, want deny/workflow_plan_confirm_pending", decChdir)
	}
}

func TestSliceR2B_GitRunFixVerifyModeSovereigntyU1(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/fix-verify-sov")
	home := t.TempDir()
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	writeTestFile(t, msgFile, "fix: sovereign fix verify\n", 0o644)
	env := map[string]string{
		"HOME":                        home,
		"STEWARDKIT_REQUIRE_FIX_VERIFY": "1",
	}

	// 1. light profile + fix_verify_mode = "enforce" MUST enforce fix_verify_receipt.
	cfgLightEnforce := makeWorkflowTestConfig("light")
	cfgLightEnforce.Workflow.FixVerifyMode = "enforce"
	resEnforce, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{
		HomeDir: home,
		Config:  cfgLightEnforce,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("RunGitHook(light+enforce): %v", err)
	}
	if !resEnforce.Blocked {
		t.Fatalf("light + fix_verify_mode=enforce commit-msg = not blocked, want blocked")
	}

	// 2. strict profile + fix_verify_mode = "off" MUST skip fix_verify_receipt.
	cfgStrictOff := makeWorkflowTestConfig("strict")
	cfgStrictOff.Workflow.FixVerifyMode = "off"
	resOff, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{
		HomeDir: home,
		Config:  cfgStrictOff,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("RunGitHook(strict+off): %v", err)
	}
	if resOff.Blocked {
		t.Fatalf("strict + fix_verify_mode=off commit-msg = blocked (%+v), want pass", resOff.Checks)
	}
}

func TestSliceR3B_PerCmdWritesDeliveryPrePushAndLockedS4(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/r3b-wf")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
	hOpts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)

	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))
	liveTree := strings.Repeat("a", 64)
	staleTree := strings.Repeat("b", 64)
	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	futureTS := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339Nano)
	pastTS := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)

	// 1. R2-K5: per-command non-exempt stewardkit repo-write checks.
	t.Run("R2_K5_PerCommandStewardkitWrites", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:               "feat/r3b-wf",
			Phase:                sweepreceipt.WorkflowPhaseS3,
			CommitStatus:         sweepreceipt.CommitStatusUncommitted,
			PlanMode:             sweepreceipt.PlanModeDetailed,
			PlanConfirmed:        true,
			ImplementationLocked: true,
		})
		for _, tc := range []struct {
			name      string
			cmds      []parsedShellCmd
			inside    []string
			hasRepoWr bool
			wantBlock bool
		}{
			{
				name: "chained_findings_and_sync",
				cmds: []parsedShellCmd{
					{bin: "stewardkit", rawArgs: []string{"findings", "record", "--summary", "x"}},
					{bin: "stewardkit", rawArgs: []string{"sync"}},
				},
				inside:    []string{"docs/findings.md"},
				hasRepoWr: true,
				wantBlock: true,
			},
			{
				name: "skills_promote_with_exempt_home",
				cmds: []parsedShellCmd{
					{bin: "stewardkit", rawArgs: []string{"skills", "promote", "--home", "./docs/findings.md"}},
				},
				inside:    []string{"docs/findings.md"},
				hasRepoWr: true,
				wantBlock: true,
			},
			{
				name: "solo_findings_record",
				cmds: []parsedShellCmd{
					{bin: "stewardkit", rawArgs: []string{"findings", "record", "--summary", "x"}},
				},
				inside:    []string{"docs/findings.md"},
				hasRepoWr: true,
				wantBlock: false,
			},
			{
				name: "solo_nits_add",
				cmds: []parsedShellCmd{
					{bin: "stewardkit", rawArgs: []string{"nits", "add", "--category", "style", "--summary", "x"}},
				},
				inside:    []string{"docs/nits"},
				hasRepoWr: true,
				wantBlock: false,
			},
		} {
			reqs, _ := checkPreToolUseWorkflowGate(tc.inside, tc.cmds, tc.hasRepoWr, repo, cfg, gOpts, false, false)
			if tc.wantBlock && (len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowImplLocked) {
				t.Errorf("%s: got %+v, want workflow_impl_locked", tc.name, reqs)
			}
			if !tc.wantBlock && len(reqs) != 0 {
				t.Errorf("%s: got %+v, want allow", tc.name, reqs)
			}
		}
	})

	// 2. R2-K8: ImplementationLocked enforced even in S4.
	t.Run("R2_K8_LockedS4", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:               "feat/r3b-wf",
			Phase:                sweepreceipt.WorkflowPhaseS4,
			CommitStatus:         sweepreceipt.CommitStatusUncommitted,
			PlanMode:             sweepreceipt.PlanModeDetailed,
			PlanConfirmed:        true,
			ImplementationLocked: true,
		})
		reqs, _ := checkPreToolUseWorkflowGate([]string{"internal/app.go"}, nil, false, repo, cfg, gOpts, false, false)
		if len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowImplLocked {
			t.Fatalf("S4 locked = %+v, want workflow_impl_locked", reqs)
		}

		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:               "feat/r3b-wf",
			Phase:                sweepreceipt.WorkflowPhaseS4,
			CommitStatus:         sweepreceipt.CommitStatusUncommitted,
			PlanMode:             sweepreceipt.PlanModeDetailed,
			PlanConfirmed:        true,
			ImplementationLocked: false,
		})
		reqsOpen, _ := checkPreToolUseWorkflowGate([]string{"internal/app.go"}, nil, false, repo, cfg, gOpts, false, false)
		if len(reqsOpen) != 0 {
			t.Fatalf("S4 unlocked = %+v, want allow", reqsOpen)
		}
	})

	// 3. R2-K7: checkWorkflowDeliveryGate sovereignty & parity.
	t.Run("R2_K7_DeliveryGate", func(t *testing.T) {
		// state_machine=off exits cleanly even with stale S1/UNCOMMITTED state.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/r3b-wf",
			Phase:         sweepreceipt.WorkflowPhaseS1,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: false,
		})
		cfgSMOff := makeWorkflowTestConfig("strict")
		cfgSMOff.Workflow.StateMachine = "off"
		cfgSMOff.Workflow.SweepGate = "enforce"
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfgSMOff, GuardOptions{HomeDir: home, Config: cfgSMOff, Env: env}); !ok {
			t.Fatalf("state_machine=off delivery gate = (%v, %q), want (true, \"\")", ok, detail)
		}

		// Non-monotonic history fails closed.
		t2 := time.Date(2026, 12, 27, 1, 0, 5, 0, time.UTC)
		t1 := t2.Add(-5 * time.Second)
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			History: []sweepreceipt.WorkflowTransitionEntry{
				{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS1, Event: "init", Timestamp: t2.Format(time.RFC3339Nano)},
				{From: sweepreceipt.WorkflowPhaseS1, To: sweepreceipt.WorkflowPhaseS10, Event: "bad", Timestamp: t1.Format(time.RFC3339Nano)},
			},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); ok || !strings.Contains(detail, "non-monotonic") {
			t.Fatalf("non-monotonic delivery gate = (%v, %q), want fail/non-monotonic", ok, detail)
		}

		// Stale/empty BoundNonExemptTreeHash fails closed when sweep_gate != off.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: staleTree,
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); ok || !strings.Contains(detail, "bound_non_exempt_tree_hash") {
			t.Fatalf("stale BoundNonExemptTreeHash delivery gate = (%v, %q), want fail", ok, detail)
		}

		// Non-clean in_loop task fails closed.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusPending, BoundTreeHash: liveTree}},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); ok || !strings.Contains(detail, "in_loop task") {
			t.Fatalf("pending in_loop delivery gate = (%v, %q), want fail", ok, detail)
		}

		// Non-clean post_loop task fails closed.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks: []sweepreceipt.WorkflowTask{
				{ID: "in1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree},
				{ID: "post1", Title: "Post", Slot: sweepreceipt.TaskSlotPostLoop, Status: sweepreceipt.TaskStatusPending},
			},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); ok || !strings.Contains(detail, "post_loop task") {
			t.Fatalf("pending post_loop delivery gate = (%v, %q), want fail", ok, detail)
		}

		// Clean state passes.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks: []sweepreceipt.WorkflowTask{
				{ID: "in1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree},
				{ID: "post1", Title: "Post", Slot: sweepreceipt.TaskSlotPostLoop, Status: sweepreceipt.TaskStatusClean},
			},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); !ok {
			t.Fatalf("clean delivery gate = (%v, %q), want ok", ok, detail)
		}
	})

	// 4. R2-K7: checkPrePushWorkflowState sovereignty split (a) vs (b).
	t.Run("R2_K7_PrePushSovereigntySplit", func(t *testing.T) {
		updates := []prePushUpdate{{
			LocalRef:  "refs/heads/feat/r3b-wf",
			LocalSHA:  headSHA,
			RemoteRef: "refs/heads/feat/r3b-wf",
			RemoteSHA: strings.Repeat("0", 40),
		}}
		metaLive := map[string]prePushBranchMeta{strings.ToLower(headSHA): {nonExemptTreeHash: liveTree}}
		metaZero := map[string]prePushBranchMeta{strings.ToLower(headSHA): {zeroChangeExit: true}}

		// state_machine=off returns nil even with S1/UNCOMMITTED state under sweep_gate=enforce.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/r3b-wf",
			Phase:         sweepreceipt.WorkflowPhaseS1,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: false,
		})
		cfgSMOff := makeWorkflowTestConfig("strict")
		cfgSMOff.Workflow.StateMachine = "off"
		cfgSMOff.Workflow.SweepGate = "enforce"
		if res := checkPrePushWorkflowState(ctx, repo, repo, cfgSMOff, false, false, metaLive, updates, GitHookOptions{HomeDir: home, Config: cfgSMOff, Env: env}); res != nil {
			t.Fatalf("state_machine=off pre-push = %+v, want nil", res)
		}

		// state_machine=enforce + sweep_gate=off (and zeroChangeExit) enforces part (a).
		cfgSGOff := makeWorkflowTestConfig("strict")
		cfgSGOff.Workflow.StateMachine = "enforce"
		cfgSGOff.Workflow.SweepGate = "off"
		optsSGOff := GitHookOptions{HomeDir: home, Config: cfgSGOff, Env: env}

		for _, tc := range []struct {
			name string
			st   *sweepreceipt.BranchWorkflowState
			want string
		}{
			{"discovery", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS4, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDiscovery}, "discovery"},
			{"s1_unconfirmed", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS1, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: false}, "awaiting owner plan confirmation"},
			{"s2", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS2, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S2"},
			{"s3", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS3, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S3"},
			{"s7a", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS7A, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S7A"},
			{"s7b", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS7B, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S7B"},
			{"in_loop_pending", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "i1", Title: "I1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusPending}}}, "in_loop task"},
			{"post_loop_failed", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "p1", Title: "P1", Slot: sweepreceipt.TaskSlotPostLoop, Status: sweepreceipt.TaskStatusFailed}}}, "post_loop task"},
		} {
			seedWorkflowState(t, repo, home, tc.st)
			for _, m := range []struct {
				label string
				meta  map[string]prePushBranchMeta
				opts  GitHookOptions
			}{
				{"sweep_gate_off", metaLive, optsSGOff},
				{"zero_change_exit", metaZero, hOpts},
			} {
				res := checkPrePushWorkflowState(ctx, repo, repo, m.opts.Config, false, false, m.meta, updates, m.opts)
				if res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, tc.want) {
					t.Errorf("%s (%s): got %+v, want fail containing %q", tc.name, m.label, res, tc.want)
				}
			}
		}

		// Ready S4/S6/S8/S10 with CommitStatus=UNCOMMITTED and clean tasks pass under sweep_gate=off and zeroChangeExit.
		for _, ph := range []string{sweepreceipt.WorkflowPhaseS4, sweepreceipt.WorkflowPhaseS6, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS10} {
			seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
				Branch:        "feat/r3b-wf",
				Phase:         ph,
				CommitStatus:  sweepreceipt.CommitStatusUncommitted,
				PlanMode:      sweepreceipt.PlanModeDetailed,
				PlanConfirmed: true,
				Tasks: []sweepreceipt.WorkflowTask{
					{ID: "i1", Title: "I1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean},
					{ID: "p1", Title: "P1", Slot: sweepreceipt.TaskSlotPostLoop, Status: sweepreceipt.TaskStatusClean},
				},
			})
			if res := checkPrePushWorkflowState(ctx, repo, repo, cfgSGOff, false, false, metaLive, updates, optsSGOff); res == nil || res.Status != checks.StatusPass {
				t.Errorf("ready %s sweep_gate=off = %+v, want pass", ph, res)
			}
			if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, metaZero, updates, hOpts); res == nil || res.Status != checks.StatusPass {
				t.Errorf("ready %s zeroChangeExit = %+v, want pass", ph, res)
			}
		}

		// state_machine=advisory + sweep_gate=enforce: warns on part (a) and fails on part (b).
		cfgAdvEnf := makeWorkflowTestConfig("strict")
		cfgAdvEnf.Workflow.StateMachine = "advisory"
		cfgAdvEnf.Workflow.SweepGate = "enforce"
		optsAdvEnf := GitHookOptions{HomeDir: home, Config: cfgAdvEnf, Env: env}
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS2,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks: []sweepreceipt.WorkflowTask{
				{ID: "i1", Title: "I1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree, VerifiedAt: futureTS},
			},
			History: []sweepreceipt.WorkflowTransitionEntry{
				{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS2, Event: "seed", Timestamp: nowTS},
			},
		})
		resWarn := checkPrePushWorkflowState(ctx, repo, repo, cfgAdvEnf, false, false, metaLive, updates, optsAdvEnf)
		if resWarn == nil || resWarn.Status != checks.StatusWarn || !strings.Contains(resWarn.Detail, "pre-ready phase S2") {
			t.Errorf("advisory+enforce part (a) only = %+v, want warn/S2", resWarn)
		}
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS2,
			CommitStatus:           sweepreceipt.CommitStatusUncommitted,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: staleTree,
			Tasks: []sweepreceipt.WorkflowTask{
				{ID: "i1", Title: "I1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree, VerifiedAt: pastTS},
			},
			History: []sweepreceipt.WorkflowTransitionEntry{
				{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS2, Event: "seed", Timestamp: nowTS},
			},
		})
		resFail := checkPrePushWorkflowState(ctx, repo, repo, cfgAdvEnf, false, false, metaLive, updates, optsAdvEnf)
		if resFail == nil || resFail.Status != checks.StatusFail || !strings.Contains(resFail.Detail, "UNCOMMITTED") {
			t.Errorf("advisory+enforce part (a)+(b) = %+v, want fail/UNCOMMITTED", resFail)
		}
	})
}
