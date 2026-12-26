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
