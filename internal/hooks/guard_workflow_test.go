package hooks

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func shellQuotePath(p string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(p), "'", `'\''`) + "'"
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

func TestThreeTOMLAntiTamperAndCommandSplit(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/od2")
	home := t.TempDir()
	env := map[string]string{"HOME": home}

	// Write existing .stewardkit.toml so init-on-existing is tested.
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)
	writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[stewardkit]\norchestration_mode = \"auto\"\n", 0o644)
	userCfgPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("UserConfigPath: %v", err)
	}
	writeTestFile(t, userCfgPath, "[stewardkit]\nprofile = \"strict\"\n", 0o600)

	// Grant allow-once --action all to prove ZERO bypass under config anti-tamper policy.
	cfg := makeWorkflowTestConfig("strict")
	cfg.Workflow.StateMachine = "off"
	_, err = sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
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

	posixOpts := opts
	posixOpts.Platform = "linux"
	winAppData := filepath.Join(home, "AppData", "Roaming")
	winOpts := opts
	winOpts.Platform = "windows"
	winOpts.Env = map[string]string{"HOME": home, "APPDATA": winAppData}
	winUserCfgPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: winOpts.Env, Platform: "windows"})
	if err != nil {
		t.Fatalf("UserConfigPath(windows): %v", err)
	}

	deniedCases := []struct {
		name  string
		tool  string
		input map[string]any
		opts  GuardOptions
	}{
		{"write_shared_toml", "Write", map[string]any{"file_path": filepath.Join(repo, config.ConfigFilename), "content": ""}, opts},
		{"edit_local_toml", "Edit", map[string]any{"file_path": filepath.Join(repo, config.LocalConfigFilename), "old_string": "a", "new_string": "b"}, opts},
		{"write_user_toml", "Write", map[string]any{"file_path": userCfgPath, "content": ""}, opts},
		{"shell_redirect_shared_toml", "Bash", map[string]any{"command": "echo x > .stewardkit.toml"}, opts},
		{"shell_redirect_local_toml", "Bash", map[string]any{"command": "echo x > .stewardkit.local.toml"}, opts},
		{"shell_redirect_user_toml", "Bash", map[string]any{"command": "echo x > ~/.config/stewardkit/config.toml"}, posixOpts},
		{"shell_redirect_user_toml_windows_appdata", "Bash", map[string]any{"command": "echo x > '" + winUserCfgPath + "'"}, winOpts},
		{"user_config_init", "Bash", map[string]any{"command": "stewardkit user-config init"}, opts},
		{"user_config_backfill", "Bash", map[string]any{"command": "stewardkit user-config backfill"}, opts},
		{"user_config_set_tier", "Bash", map[string]any{"command": "stewardkit user-config set-tier --harness claude --tier standard --model claude-sonnet-4"}, opts},
		{"init_existing_toml", "Bash", map[string]any{"command": "stewardkit init --profile light"}, opts},
		{"init_existing_toml_force", "Bash", map[string]any{"command": "stewardkit init --force --profile light"}, opts},
		{"workflow_reset", "Bash", map[string]any{"command": "stewardkit workflow reset --reason bypass"}, opts},
	}

	for _, tc := range deniedCases {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(GuardInput{ToolName: tc.tool, Cwd: repo, AgentType: "backend", ToolInput: tc.input})
			dec, err := EvaluateGuard(ctx, repo, raw, tc.opts)
			if err != nil {
				t.Fatalf("EvaluateGuard error: %v", err)
			}
			if dec.Decision != GuardDecisionDeny || dec.Rule != "git_hook_bypass" {
				t.Fatalf("got decision=%q rule=%q reason=%q, want deny/git_hook_bypass", dec.Decision, dec.Rule, dec.Reason)
			}
			if dec.AllowOnceConsumed {
				t.Fatalf("allow-once token must NEVER be consumed by config anti-tamper denial")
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
	if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[1].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || adv != "" {
		t.Fatalf("enforce/enforce direct-merge (missing workflow) = (reqs=%+v, adv=%q), want [direct_merge_unverified, workflow_delivery_blocked/workflow_plan_missing]", reqs, adv)
	}

	cfg.Workflow.SweepGate = "advisory"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || !strings.Contains(adv, "Direct-merge sweep advisory") {
		t.Fatalf("advisory/enforce direct-merge = (reqs=%+v, adv=%q), want workflow_delivery_blocked + sweep advisory", reqs, adv)
	}

	cfg.Workflow.SweepGate = "off"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || adv != "" {
		t.Fatalf("off/enforce direct-merge = (reqs=%+v, adv=%q), want workflow_delivery_blocked/workflow_plan_missing", reqs, adv)
	}

	cfg.Workflow.StateMachine = "off"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 0 || adv != "" {
		t.Fatalf("off/off direct-merge = (reqs=%+v, adv=%q), want silent pass", reqs, adv)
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
	res := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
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
	res = checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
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
	pushRes := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, map[prePushUpdateKey]prePushBranchMeta{}, updates, opts)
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

func TestGuardInitEmptyTargetRootAndShellConfigTamper(t *testing.T) {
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

func TestGuardAllowAgentAllowOnceAndMixedActionResolution(t *testing.T) {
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

func TestHooksPreCommitAndPrePushWorkflowHardening(t *testing.T) {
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
			res := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, opts)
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
	meta := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updates[0], "feat/k3-local", false): {nonExemptTreeHash: liveTree}}
	pushRes := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, meta, updates, opts)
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
	pushResEmptyTS := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, meta, updates, opts)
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
	pushResBadTS := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, meta, updates, opts)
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
	pushResOK := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, meta, append(updates, updates[0]), opts)
	if pushResOK == nil || pushResOK.Status != checks.StatusPass {
		t.Fatalf("pre-push valid bounds = %+v, want pass", pushResOK)
	}
}

func TestGuardDirectMergeMultiRefAndFailClosed(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	for _, tc := range []struct {
		name     string
		sub      string
		args     []string
		wantDual bool
		wantMsg  string
	}{
		{"merge_two_refs", "merge", []string{"feat/a", "feat/b"}, false, `ref "feat/a"`},
		{"cherry_pick_two_refs", "cherry-pick", []string{"ref1", "ref2"}, false, `ref "ref1"`},
		{"rebase_ref", "rebase", []string{"feat/r"}, false, "direct-merge blocked"},
		{"merge_zero_refs", "merge", []string{"--no-ff"}, true, "missing an explicit source ref"},
		{"merge_head", "merge", []string{"HEAD"}, true, "ambiguous source ref HEAD"},
		{"merge_default_branch", "merge", []string{"main"}, true, "default branch"},
		{"rebase_invalid_ref", "rebase", []string{"--", "-badref"}, true, "invalid source ref"},
		{"rebase_dotdot_ref", "rebase", []string{"bad..ref"}, true, "revspec"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := parsedShellCmd{bin: "git", gitSub: tc.sub, gitArgs: tc.args}
			reqs, _ := checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, cfg, gOpts, false, false)
			if tc.wantDual {
				if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
					t.Fatalf("%s: got %+v, want [direct_merge_unverified, workflow_delivery_blocked]", tc.name, reqs)
				}
				if reqs[0].action != sweepreceipt.AllowActionGitMutate || reqs[1].action != sweepreceipt.AllowActionWorkflowOverride {
					t.Fatalf("%s: actions = (%q, %q), want (%q, %q)", tc.name, reqs[0].action, reqs[1].action, sweepreceipt.AllowActionGitMutate, sweepreceipt.AllowActionWorkflowOverride)
				}
				if !strings.Contains(reqs[0].reason, tc.wantMsg) || !strings.Contains(reqs[1].reason, tc.wantMsg) {
					t.Fatalf("%s: reasons %q / %q missing %q", tc.name, reqs[0].reason, reqs[1].reason, tc.wantMsg)
				}
				return
			}
			if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, tc.wantMsg) || !strings.Contains(reqs[1].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("%s: got %+v, want [direct_merge_unverified(%q), workflow_delivery_blocked(workflow_plan_missing)]", tc.name, reqs, tc.wantMsg)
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

func TestGuardDirectMergeSovereigntyAndRefNormalization(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runGit := func(args ...string) string {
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
		return strings.TrimSpace(string(out))
	}

	// Create feature branch, remote-tracking ref, symref, tag, and origin/HEAD -> main.
	runGit("checkout", "-b", "feat/norm")
	writeTestFile(t, filepath.Join(repo, "norm.go"), "package norm\n", 0o644)
	runGit("add", "norm.go")
	runGit("commit", "-m", "feat: norm")
	normFullSHA := runGit("rev-parse", "HEAD")
	normShortSHA := normFullSHA[:7]
	runGit("update-ref", "refs/remotes/origin/feat/norm", "HEAD")
	runGit("symbolic-ref", "refs/heads/feat/sym", "refs/heads/feat/norm")
	runGit("tag", "v1.0", "HEAD")
	runGit("checkout", "main")
	runGit("update-ref", "refs/remotes/origin/main", "main")
	runGit("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	runGit("symbolic-ref", "refs/heads/sym-main", "refs/heads/main")

	// 1. checkWorkflowDeliveryGate rejects PlanModeDiscovery.
	t.Run("discovery_mode_rejected", func(t *testing.T) {
		cfg := makeWorkflowTestConfig("strict")
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:       "feat/disc",
			BaseRef:      "main",
			Phase:        sweepreceipt.WorkflowPhaseS1,
			CommitStatus: sweepreceipt.CommitStatusUncommitted,
			PlanMode:     sweepreceipt.PlanModeDiscovery,
		})
		ok, detail := checkWorkflowDeliveryGate(repo, "feat/disc", "", cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env})
		if ok || !strings.Contains(detail, "plan_mode=discovery") {
			t.Fatalf("checkWorkflowDeliveryGate(discovery) = (%v, %q), want false with plan_mode=discovery", ok, detail)
		}
	})

	// 2. Full 3x3 sweep_gate x state_machine matrix on checkDirectMergeReceipt.
	t.Run("sovereignty_3x3_matrix", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:       "feat/norm",
			BaseRef:      "main",
			Phase:        sweepreceipt.WorkflowPhaseS4,
			CommitStatus: sweepreceipt.CommitStatusUncommitted,
			PlanMode:     sweepreceipt.PlanModeDetailed,
		})
		sc := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", "feat/norm"}}}
		modes := []string{"off", "advisory", "enforce"}
		for _, sg := range modes {
			for _, sm := range modes {
				t.Run(sg+"_"+sm, func(t *testing.T) {
					cfg := makeWorkflowTestConfig("strict")
					cfg.Workflow.SweepGate = sg
					cfg.Workflow.StateMachine = sm
					reqs, adv := checkDirectMergeReceipt(ctx, sc, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
					hasSweepReq, hasWFReq := false, false
					for _, r := range reqs {
						switch r.rule {
						case "direct_merge_unverified":
							if r.action != sweepreceipt.AllowActionGitMutate {
								t.Fatalf("sweep req action = %q, want %q", r.action, sweepreceipt.AllowActionGitMutate)
							}
							hasSweepReq = true
						case "workflow_delivery_blocked":
							if r.action != sweepreceipt.AllowActionWorkflowOverride {
								t.Fatalf("wf req action = %q, want %q", r.action, sweepreceipt.AllowActionWorkflowOverride)
							}
							hasWFReq = true
						default:
							t.Fatalf("unexpected req: %+v", r)
						}
					}
					if hasSweepReq != (sg == "enforce") {
						t.Fatalf("hasSweepReq=%v want %v (reqs=%+v)", hasSweepReq, sg == "enforce", reqs)
					}
					if hasWFReq != (sm == "enforce") {
						t.Fatalf("hasWFReq=%v want %v (reqs=%+v)", hasWFReq, sm == "enforce", reqs)
					}
					if strings.Contains(adv, "Direct-merge sweep advisory") != (sg == "advisory") {
						t.Fatalf("sweep advisory mismatch: adv=%q sg=%s", adv, sg)
					}
					if strings.Contains(adv, "Direct-merge workflow advisory") != (sm == "advisory") {
						t.Fatalf("workflow advisory mismatch: adv=%q sm=%s", adv, sm)
					}
					if sg == "enforce" && sm == "enforce" {
						gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
						dec, rerr := resolveRequiredAllowOnce(ctx, repo, repo, cfg, GuardEventPreToolUse, GuardInput{ToolName: "Bash"}, gOpts, reqs, "grant")
						if rerr != nil || dec == nil || dec.Decision != GuardDecisionDeny ||
							!strings.Contains(dec.Reason, "workflow_delivery_blocked") ||
							!strings.Contains(dec.Reason, `owner-terminal-only action "workflow-override"`) ||
							!strings.Contains(dec.Reason, "cannot collapse to '--action all'") {
							t.Fatalf("resolveRequiredAllowOnce = (%+v, %v), want workflow-override non-collapse", dec, rerr)
						}
					}
				})
			}
		}
	})

	// 3. Source-ref normalization hits seeded workflow state for all equivalent branch spellings.
	t.Run("source_ref_normalization", func(t *testing.T) {
		cfg := makeWorkflowTestConfig("strict")
		cfg.Workflow.SweepGate = "off"
		cfg.Workflow.StateMachine = "enforce"
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:       "feat/norm",
			BaseRef:      "main",
			Phase:        sweepreceipt.WorkflowPhaseS4,
			CommitStatus: sweepreceipt.CommitStatusUncommitted,
			PlanMode:     sweepreceipt.PlanModeDetailed,
		})
		for _, ref := range []string{"refs/heads/feat/norm", "origin/feat/norm", "refs/remotes/origin/feat/norm", "feat/sym"} {
			sc := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", ref}}}
			reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
			if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, `"feat/norm"`) {
				t.Fatalf("ref=%q (S4) got %+v, want workflow_delivery_blocked for feat/norm", ref, reqs)
			}
		}
		// Advance to DELIVERABLE -> all equivalent spellings pass when sweep_gate=off.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:       "feat/norm",
			BaseRef:      "main",
			Phase:        sweepreceipt.WorkflowPhaseS10,
			CommitStatus: sweepreceipt.CommitStatusDeliverable,
			PlanMode:     sweepreceipt.PlanModeDetailed,
		})
		for _, ref := range []string{"refs/heads/feat/norm", "origin/feat/norm", "refs/remotes/origin/feat/norm", "feat/sym"} {
			sc := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", ref}}}
			reqs, adv := checkDirectMergeReceipt(ctx, sc, repo, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
			if len(reqs) != 0 || adv != "" {
				t.Fatalf("ref=%q (S10) got (reqs=%+v, adv=%q), want allow", ref, reqs, adv)
			}
		}
	})

	// 4. Unverifiable / evasion refs fail closed into BOTH active gates.
	t.Run("evasion_refs_fail_closed", func(t *testing.T) {
		cfgEnf := makeWorkflowTestConfig("strict")
		cfgAdvSweep := makeWorkflowTestConfig("strict")
		cfgAdvSweep.Workflow.SweepGate = "advisory"
		cfgAdvSweep.Workflow.StateMachine = "enforce"
		for _, tc := range []struct {
			name    string
			ref     string
			wantSub string
		}{
			{"revspec", "feat/norm^0", "revspec"},
			{"full_sha", normFullSHA, "raw commit OID"},
			{"short_sha", normShortSHA, "resolved to a commit without a branch ref"},
			{"tag", "v1.0", "non-branch source ref"},
			{"origin_head_main", "origin/HEAD", "default branch"},
			{"symref_main", "sym-main", "default branch"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", tc.ref}}}
				reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfgEnf, GuardOptions{HomeDir: home, Config: cfgEnf, Env: env}, false, false)
				if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
					t.Fatalf("enforce/enforce ref=%q got %+v, want dual rules", tc.ref, reqs)
				}
				if !strings.Contains(reqs[0].reason, tc.wantSub) || !strings.Contains(reqs[1].reason, tc.wantSub) {
					t.Fatalf("enforce/enforce ref=%q reasons missing %q: %+v", tc.ref, tc.wantSub, reqs)
				}
				reqsAdv, adv := checkDirectMergeReceipt(ctx, sc, repo, cfgAdvSweep, GuardOptions{HomeDir: home, Config: cfgAdvSweep, Env: env}, false, false)
				if len(reqsAdv) != 1 || reqsAdv[0].rule != "workflow_delivery_blocked" || reqsAdv[0].action != sweepreceipt.AllowActionWorkflowOverride {
					t.Fatalf("advisory/enforce ref=%q got (reqs=%+v, adv=%q), want workflow_delivery_blocked", tc.ref, reqsAdv, adv)
				}
				if !strings.Contains(adv, "Direct-merge sweep advisory") {
					t.Fatalf("advisory/enforce ref=%q missing sweep advisory: %q", tc.ref, adv)
				}
			})
		}
	})
}

func TestGuardWorkflowStoreSymlinkAndCorruptState(t *testing.T) {
	t.Run("symlinked_workflow_dir", func(t *testing.T) {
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
			if runtime.GOOS == "windows" {
				t.Skipf("symlink privilege unavailable on Windows: %v", err)
			}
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
	})

	t.Run("corrupt_workflow_state", func(t *testing.T) {
		repo := initWorkflowGitRepo(t, "feat/k6-corrupt")
		home := t.TempDir()
		env := map[string]string{"HOME": home}
		cfg := makeWorkflowTestConfig("strict")
		gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

		// Corrupt state (invalid phase) fails closed via ValidateBranchWorkflowState.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/k6-corrupt",
			Phase:         "S99_INVALID",
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
		})
		if _, _, rerr := readWorkflowStatePureFS(repo, "feat/k6-corrupt", cfg, gOpts); rerr == nil {
			t.Fatalf("expected corrupt workflow state error from ValidateBranchWorkflowState")
		}
	})
}

func TestGuardWorkflowDomainsRepoWritesAndConfirmLatch(t *testing.T) {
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

	// K8: chained multi-command confirm and hasChdir fail closed within active workspace.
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

func TestHooksCommitMsgFixVerifyModeSovereignty(t *testing.T) {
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

func TestGuardPerCmdWritesDeliveryPrePushAndLockedS4(t *testing.T) {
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

		// Non-clean pre_loop task fails closed.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "pre1", Title: "Pre", Slot: sweepreceipt.TaskSlotPreLoop, Status: sweepreceipt.TaskStatusPending}},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, cfg, gOpts); ok || !strings.Contains(detail, "pre_loop task") {
			t.Fatalf("pending pre_loop delivery gate = (%v, %q), want fail", ok, detail)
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
		metaLive := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updates[0], "feat/r3b-wf", false): {nonExemptTreeHash: liveTree}}
		metaZero := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updates[0], "feat/r3b-wf", false): {zeroChangeExit: true}}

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
		if res := checkPrePushWorkflowState(ctx, repo, repo, cfgSMOff, "main", false, false, false, metaLive, updates, GitHookOptions{HomeDir: home, Config: cfgSMOff, Env: env}); res != nil {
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
			{"s1_confirmed", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS1, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S1"},
			{"s2", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS2, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S2"},
			{"s3", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS3, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S3"},
			{"s4", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS4, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S4"},
			{"s5", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS5, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S5"},
			{"s7a", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS7A, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S7A"},
			{"s7b", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS7B, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true}, "pre-ready phase S7B"},
			{"pre_loop_pending", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "pr1", Title: "PR1", Slot: sweepreceipt.TaskSlotPreLoop, Status: sweepreceipt.TaskStatusPending}}}, "pre_loop task"},
			{"pre_loop_failed", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "pr2", Title: "PR2", Slot: sweepreceipt.TaskSlotPreLoop, Status: sweepreceipt.TaskStatusFailed}}}, "pre_loop task"},
			{"in_loop_pending", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "i1", Title: "I1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusPending}}}, "in_loop task"},
			{"post_loop_failed", &sweepreceipt.BranchWorkflowState{Branch: "feat/r3b-wf", Phase: sweepreceipt.WorkflowPhaseS10, CommitStatus: sweepreceipt.CommitStatusUncommitted, PlanMode: sweepreceipt.PlanModeDetailed, PlanConfirmed: true, Tasks: []sweepreceipt.WorkflowTask{{ID: "p1", Title: "P1", Slot: sweepreceipt.TaskSlotPostLoop, Status: sweepreceipt.TaskStatusFailed}}}, "post_loop task"},
		} {
			seedWorkflowState(t, repo, home, tc.st)
			for _, m := range []struct {
				label string
				meta  map[prePushUpdateKey]prePushBranchMeta
				opts  GitHookOptions
			}{
				{"sweep_gate_off", metaLive, optsSGOff},
				{"zero_change_exit", metaZero, hOpts},
			} {
				res := checkPrePushWorkflowState(ctx, repo, repo, m.opts.Config, "main", false, false, false, m.meta, updates, m.opts)
				if res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, tc.want) {
					t.Errorf("%s (%s): got %+v, want fail containing %q", tc.name, m.label, res, tc.want)
				}
			}
		}

		// Ready S6/S7/S8/S10 with CommitStatus=UNCOMMITTED and clean tasks pass under sweep_gate=off and zeroChangeExit.
		for _, ph := range []string{sweepreceipt.WorkflowPhaseS6, sweepreceipt.WorkflowPhaseS7, sweepreceipt.WorkflowPhaseS8, sweepreceipt.WorkflowPhaseS10} {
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
			if res := checkPrePushWorkflowState(ctx, repo, repo, cfgSGOff, "main", false, false, false, metaLive, updates, optsSGOff); res == nil || res.Status != checks.StatusPass {
				t.Errorf("ready %s sweep_gate=off = %+v, want pass", ph, res)
			}
			if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaZero, updates, hOpts); res == nil || res.Status != checks.StatusPass {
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
		resWarn := checkPrePushWorkflowState(ctx, repo, repo, cfgAdvEnf, "main", false, false, false, metaLive, updates, optsAdvEnf)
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
		resFail := checkPrePushWorkflowState(ctx, repo, repo, cfgAdvEnf, "main", false, false, false, metaLive, updates, optsAdvEnf)
		if resFail == nil || resFail.Status != checks.StatusFail || !strings.Contains(resFail.Detail, "UNCOMMITTED") {
			t.Errorf("advisory+enforce part (a)+(b) = %+v, want fail/UNCOMMITTED", resFail)
		}
	})
}

func TestGuardDeliveryGateMissingWorkflowAndRunGitFailClosed(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/r5b")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
	hOpts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))

	t.Run("detached_head_and_missing_workflow_fail_closed", func(t *testing.T) {
		if ok, detail := checkWorkflowDeliveryGate(repo, "HEAD", "", cfg, gOpts); ok || !strings.Contains(detail, sweepreceipt.ErrCodeWorkflowDetachedHead) {
			t.Fatalf("checkWorkflowDeliveryGate(HEAD) = (%v, %q), want workflow_detached_head", ok, detail)
		}
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/uninit-alias", "", cfg, gOpts); ok || !strings.Contains(detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
			t.Fatalf("checkWorkflowDeliveryGate(uninit) = (%v, %q), want workflow_plan_missing", ok, detail)
		}

		// Real detached HEAD with empty branch arg.
		detachedRepo := initWorkflowGitRepo(t, "main")
		detSHAOut, derr := exec.Command("git", "-C", detachedRepo, "rev-parse", "HEAD").Output()
		if derr != nil {
			t.Fatalf("rev-parse detachedRepo HEAD: %v", derr)
		}
		if err := exec.Command("git", "-C", detachedRepo, "checkout", "--detach", strings.TrimSpace(string(detSHAOut))).Run(); err != nil {
			t.Fatalf("checkout --detach: %v", err)
		}
		if ok, detail := checkWorkflowDeliveryGate(detachedRepo, "", "", cfg, gOpts); ok || !strings.Contains(detail, sweepreceipt.ErrCodeWorkflowDetachedHead) {
			t.Fatalf("checkWorkflowDeliveryGate(detached repo) = (%v, %q), want workflow_detached_head", ok, detail)
		}

		// state_machine=off preserves U2 early return.
		cfgOff := makeWorkflowTestConfig("strict")
		cfgOff.Workflow.StateMachine = "off"
		if ok, detail := checkWorkflowDeliveryGate(detachedRepo, "", "", cfgOff, GuardOptions{HomeDir: home, Config: cfgOff, Env: env}); !ok || detail != "" {
			t.Fatalf("checkWorkflowDeliveryGate(state_machine=off) = (%v, %q), want (true, \"\")", ok, detail)
		}
	})

	t.Run("resolveDirectMergeSourceBranch_cancelled_ctx_fails_closed", func(t *testing.T) {
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		got, errReason := resolveDirectMergeSourceBranch(cancelCtx, repo, "origin/feat/r5b", "main", false)
		if got != "" || !strings.Contains(errReason, "unable to resolve source ref") {
			t.Fatalf("resolveDirectMergeSourceBranch(cancelled) = (%q, %q), want empty branch + unable to resolve source ref", got, errReason)
		}
	})

	t.Run("checkPrePushWorkflowState_cancelled_ctx_and_unresolvable_ts_fail_closed", func(t *testing.T) {
		liveTree := strings.Repeat("a", 64)
		futureTS := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339Nano)
		nowTS := time.Now().UTC().Format(time.RFC3339Nano)
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r5b",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks: []sweepreceipt.WorkflowTask{{
				ID:            "audit",
				Title:         "Audit",
				Slot:          sweepreceipt.TaskSlotInLoop,
				Status:        sweepreceipt.TaskStatusClean,
				BoundTreeHash: liveTree,
				VerifiedAt:    futureTS,
			}},
			History: []sweepreceipt.WorkflowTransitionEntry{
				{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
			},
		})
		updates := []prePushUpdate{{
			LocalRef:  "refs/heads/feat/r5b",
			LocalSHA:  headSHA,
			RemoteRef: "refs/heads/feat/r5b",
			RemoteSHA: strings.Repeat("0", 40),
		}}
		badUpdates := []prePushUpdate{{
			LocalRef:  "refs/heads/feat/r5b",
			LocalSHA:  strings.Repeat("f", 40),
			RemoteRef: "refs/heads/feat/r5b",
			RemoteSHA: strings.Repeat("0", 40),
		}}
		meta := map[prePushUpdateKey]prePushBranchMeta{
			prePushUpdateKeyFor(updates[0], "feat/r5b", false):    {nonExemptTreeHash: liveTree},
			prePushUpdateKeyFor(badUpdates[0], "feat/r5b", false): {nonExemptTreeHash: liveTree},
		}

		// Cancelled context fails closed immediately on commit timestamp lookup (explicitBaseSet=true skips normalizeDefaultBranchName).
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		resCancel := checkPrePushWorkflowState(cancelCtx, repo, repo, cfg, "main", true, false, false, meta, updates, hOpts)
		if resCancel == nil || resCancel.Status != checks.StatusFail || !strings.Contains(resCancel.Detail, "unable to verify commit timestamp") {
			t.Fatalf("pre-push cancelled ctx = %+v, want fail/unable to verify commit timestamp", resCancel)
		}

		// Unresolvable commit SHA fails closed for clean in_loop task Defense #9.
		resUnres := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, meta, badUpdates, hOpts)
		if resUnres == nil || resUnres.Status != checks.StatusFail || !strings.Contains(resUnres.Detail, "unable to verify commit timestamp") {
			t.Fatalf("pre-push unresolvable commit SHA = %+v, want fail/unable to verify commit timestamp", resUnres)
		}
	})
}

func TestGuardWorkflowGlobalSubdirStoreNormalization(t *testing.T) {
	t.Parallel()
	repo := initWorkflowGitRepo(t, "feat/global-subdir")
	subDir := filepath.Join(repo, "pkg", "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfgGlobal := makeWorkflowTestConfig("strict")
	cfgGlobal.Mode = config.ModeGlobal
	gOpts := GuardOptions{HomeDir: home, Config: cfgGlobal, Env: env}

	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:             "feat/global-subdir",
		Phase:              sweepreceipt.WorkflowPhaseS1,
		CommitStatus:       sweepreceipt.CommitStatusUncommitted,
		PlanMode:           sweepreceipt.PlanModeDetailed,
		PlanSHA256:         "globalsha1",
		PlanConfirmed:      false,
		PlanConfirmPending: true,
	})

	rootBase, rootSegs, rootDir, rootOK := resolveWorkflowStoreLocationPureFS(repo, cfgGlobal, gOpts)
	subBase, subSegs, subDirStore, subOK := resolveWorkflowStoreLocationPureFS(subDir, cfgGlobal, gOpts)
	if !rootOK || !subOK || rootBase != subBase || rootDir != subDirStore || strings.Join(rootSegs, "/") != strings.Join(subSegs, "/") {
		t.Fatalf("subdir store (%v,%q,%v,%q) != root store (%v,%q,%v,%q)", subOK, subBase, subSegs, subDirStore, rootOK, rootBase, rootSegs, rootDir)
	}
	st, found, rerr := readWorkflowStatePureFS(subDir, "feat/global-subdir", cfgGlobal, gOpts)
	if rerr != nil || !found || !st.PlanConfirmPending {
		t.Fatalf("readWorkflowStatePureFS(subDir) = (%+v, found=%v, err=%v), want pending state", st, found, rerr)
	}
	dec := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--owner-approved"}}},
		subDir, subDir, home, false, cfgGlobal, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("confirm from Global Mode subdir = %+v, want deny/workflow_plan_confirm_pending", dec)
	}
}

func TestGuardDirectMergeFromMainWithSweepAndStateMachineEnforce(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runGit := func(args ...string) string {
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
		return strings.TrimSpace(string(out))
	}

	cfg := makeWorkflowTestConfig("strict")
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ModelFloorEnforcement = "off"
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Specialists.CoordinatorAckPause = "off"
	cfg.Bar.SecurityAuditMode = "off"
	cfg.Bar.PerformanceAuditMode = "off"
	cfg.Bar.VerifierAuditMode = "off"
	cfg.Bar.ReleaseAuditMode = "off"
	cfg.Simplify.AutoSweep = false
	cfg.Workflow.SweepGate = "enforce"
	cfg.Workflow.StateMachine = "enforce"

	// Create clean branch with valid sweep receipt + S10 DELIVERABLE workflow state.
	runGit("checkout", "-b", "feat/clean")
	writeTestFile(t, filepath.Join(repo, "clean.go"), "package clean\n", 0o644)
	runGit("add", "clean.go")
	runGit("commit", "-m", "feat: clean")
	cleanSHA := runGit("rev-parse", "HEAD")
	treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", cleanSHA, cfg)
	if err != nil || zeroExit {
		t.Fatalf("ComputeNonExemptTreeHash(feat/clean) = (%q, %v, %v)", treeHash, zeroExit, err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	if _, err := sweepreceipt.RecordPendingReceipt(
		repo, "main", cleanSHA, treeHash, false,
		[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
		cfg, resolveOpts,
	); err != nil {
		t.Fatalf("RecordPendingReceipt: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "main", Pass: sweepreceipt.PassCodeReview, AgentID: "rev-1",
		Findings: 0, SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass code-review: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "main", Pass: sweepreceipt.PassTriage, AgentID: "tri-1",
		Findings: 0, SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass triage: %v", err)
	}
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/clean",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: treeHash,
	})

	// Create unswept branch with no receipt or workflow state.
	runGit("checkout", "main")
	runGit("checkout", "-b", "feat/unswept")
	writeTestFile(t, filepath.Join(repo, "unswept.go"), "package unswept\n", 0o644)
	runGit("add", "unswept.go")
	runGit("commit", "-m", "feat: unswept")
	runGit("checkout", "main")

	gOpts := GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatClaude, HomeDir: home, Config: cfg, Env: env}

	cleanSC := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", "feat/clean"}}}
	if reqs, adv := checkDirectMergeReceipt(ctx, cleanSC, repo, cfg, gOpts, false, false); len(reqs) != 0 || adv != "" {
		t.Fatalf("direct merge feat/clean from main = (reqs=%+v, adv=%q), want allow", reqs, adv)
	}

	unsweptSC := []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", "feat/unswept"}}}
	if reqs, _ := checkDirectMergeReceipt(ctx, unsweptSC, repo, cfg, gOpts, false, false); len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
		t.Fatalf("direct merge feat/unswept from main = %+v, want [direct_merge_unverified, workflow_delivery_blocked]", reqs)
	}

	// Verify via EvaluateGuard using shellQuotePath for Windows CI safety.
	rawClean, _ := json.Marshal(GuardInput{
		ToolName:  "Bash",
		Cwd:       repo,
		AgentType: "git-workflow",
		ToolInput: map[string]any{"command": "git merge --no-ff feat/clean"},
	})
	decClean, err := EvaluateGuard(ctx, repo, rawClean, gOpts)
	if err != nil || decClean.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard git merge feat/clean (cwd=%s) = (%+v, %v), want allow", shellQuotePath(repo), decClean, err)
	}
}

func TestHooksWorkflowStateLocalDefaultBranchParityAndNegativeControls(t *testing.T) {
	ctx := context.Background()
	for _, defBranch := range []string{"main", "origin/main"} {
		t.Run("default_"+strings.ReplaceAll(defBranch, "/", "_"), func(t *testing.T) {
			repo := initWorkflowGitRepo(t, "main")
			home := t.TempDir()
			env := map[string]string{"HOME": home}
			runGit := func(args ...string) string {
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
				return strings.TrimSpace(string(out))
			}

			tomlCfg := "[stewardkit]\nprofile = \"strict\"\n[stewardkit.git]\ndefault_branch = \"" + defBranch + "\"\n[stewardkit.bar]\nrequire_tests_doc_parity = false\n"
			writeTestFile(t, filepath.Join(repo, config.ConfigFilename), tomlCfg, 0o644)
			runGit("add", config.ConfigFilename)
			runGit("commit", "-m", "chore: configure default_branch")
			headSHA := runGit("rev-parse", "HEAD")
			if strings.HasPrefix(defBranch, "origin/") {
				runGit("update-ref", "refs/remotes/"+defBranch, headSHA)
			}
			cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			cfg.RequireSpecialistSkills = false
			cfg.Specialists.RequireExplicitModel = "off"
			cfg.Specialists.ModelFloorEnforcement = "off"
			cfg.Specialists.ArchitectHandoff = "off"
			cfg.Specialists.CoordinatorAckPause = "off"
			opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

			// Site 4: committing on main returns nil from checkPreCommitWorkflowState,
			// remains blocked by default_branch without override, and passes full pre-commit with override.
			if wf := checkPreCommitWorkflowState(ctx, repo, repo, "", defBranch, []string{"internal/a.go"}, nil, false, true, false, cfg, opts); wf != nil {
				t.Fatalf("Site 4 on %s = %+v, want nil", defBranch, wf)
			}
			writeTestFile(t, filepath.Join(repo, "direct.go"), "package direct\n", 0o644)
			runGit("add", "direct.go")
			resBlocked, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || !resBlocked.Blocked {
				t.Fatalf("pre-commit on %s without override: blocked=%v err=%v, want blocked", defBranch, resBlocked.Blocked, err)
			}
			if db := findHookCheck(t, resBlocked.Checks, "default_branch"); db.Status != checks.StatusFail {
				t.Fatalf("pre-commit on %s without override: default_branch = %+v, want FAIL", defBranch, db)
			}
			envAllow := map[string]string{"HOME": home, "STEWARDKIT_ALLOW_DEFAULT_BRANCH": "1"}
			resAllowed, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envAllow, Config: cfg})
			if err != nil || resAllowed.Blocked {
				t.Fatalf("pre-commit on %s with override: blocked=%v err=%v checks=%+v, want PASS", defBranch, resAllowed.Blocked, err, resAllowed.Checks)
			}
			runGit("reset", "HEAD", "direct.go")

			// Site 4 negative: cancelled ctx fails closed (either currentBranchOrUnborn or normalizeDefaultBranchName).
			cancelCtx, cancel := context.WithCancel(ctx)
			cancel()
			if wfCancel := checkPreCommitWorkflowState(cancelCtx, repo, repo, "", defBranch, []string{"internal/a.go"}, nil, false, true, false, cfg, opts); wfCancel == nil || wfCancel.Status != checks.StatusFail || !strings.Contains(wfCancel.Detail, "context canceled") {
				t.Fatalf("Site 4 cancelled ctx = %+v, want FAIL with context canceled", wfCancel)
			}

			// Site 4 negative: detached HEAD still fails closed with workflow_detached_head.
			runGit("checkout", "--detach", headSHA)
			if wfDet := checkPreCommitWorkflowState(ctx, repo, repo, "", defBranch, []string{"internal/a.go"}, nil, false, true, false, cfg, opts); wfDet == nil || wfDet.Status != checks.StatusFail || !strings.Contains(wfDet.Detail, sweepreceipt.ErrCodeWorkflowDetachedHead) {
				t.Fatalf("Site 4 detached HEAD = %+v, want FAIL/%s", wfDet, sweepreceipt.ErrCodeWorkflowDetachedHead)
			}
			runGit("checkout", "main")

			// Site 4 negative: feature branch without workflow state fails with workflow_plan_missing.
			runGit("checkout", "-b", "feat/uninit")
			if wfFeat := checkPreCommitWorkflowState(ctx, repo, repo, "", defBranch, []string{"internal/a.go"}, nil, false, true, false, cfg, opts); wfFeat == nil || wfFeat.Status != checks.StatusFail || !strings.Contains(wfFeat.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("Site 4 uninit feature branch = %+v, want FAIL/%s", wfFeat, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}
			runGit("checkout", "main")

			// Site 3 positive: refs/heads/main and HEAD (on main) skip workflow state lookup.
			for _, localRef := range []string{"refs/heads/main", "HEAD"} {
				wfPass := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{{
					LocalRef: localRef, LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
				}}, opts)
				if wfPass == nil || wfPass.Status != checks.StatusPass || !strings.Contains(wfPass.Detail, "default branch push") {
					t.Fatalf("Site 3 %s on %s = %+v, want PASS/default branch push", localRef, defBranch, wfPass)
				}
			}

			// Site 3 negative controls: feat/unswept:main, detached HEAD:main, raw SHA:main, explicitBaseSet=true.
			runGit("branch", "feat/unswept", headSHA)
			if wf := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/feat/unswept", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, "feat/unswept") {
				t.Fatalf("Site 3 feat/unswept:main = %+v, want FAIL for feat/unswept", wf)
			}
			runGit("checkout", "--detach", headSHA)
			if wf := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "HEAD", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowDetachedHead) {
				t.Fatalf("Site 3 detached HEAD:main = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowDetachedHead)
			}
			runGit("checkout", "main")
			if wf := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: headSHA, LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("Site 3 rawSHA:main = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}
			if wf := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, true, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("Site 3 explicitBaseSet=true main = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}

			// Site 3 multi-ref same-SHA isolation.
			wfMulti := checkPrePushWorkflowState(ctx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{
				{LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40)},
				{LocalRef: "refs/heads/feat/unswept", LocalSHA: headSHA, RemoteRef: "refs/heads/feat/unswept", RemoteSHA: strings.Repeat("0", 40)},
			}, opts)
			if wfMulti == nil || wfMulti.Status != checks.StatusFail || !strings.Contains(wfMulti.Detail, "feat/unswept") {
				t.Fatalf("Site 3 multi-ref same-SHA = %+v, want FAIL for feat/unswept", wfMulti)
			}

			// Site 3 cancelled ctx with explicitBaseSet=false fails closed on normalizeDefaultBranchName.
			if wfCancel := checkPrePushWorkflowState(cancelCtx, repo, repo, cfg, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wfCancel == nil || wfCancel.Status != checks.StatusFail || !strings.Contains(wfCancel.Detail, "unable to normalize default branch") {
				t.Fatalf("Site 3 cancelled ctx = %+v, want FAIL/unable to normalize default branch", wfCancel)
			}

			// Invariant regression: checkPreToolUseWorkflowGate on main STILL denies uninitialized non-exempt writes/commits.
			gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
			reqsWrite, _ := checkPreToolUseWorkflowGate([]string{"internal/app.go"}, nil, false, repo, cfg, gOpts, false, false)
			if len(reqsWrite) != 1 || reqsWrite[0].rule != sweepreceipt.ErrCodeWorkflowPlanMissing {
				t.Fatalf("checkPreToolUseWorkflowGate write on %s = %+v, want %s", defBranch, reqsWrite, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}
			reqsCommit, _ := checkPreToolUseWorkflowGate(nil, []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "x"}}}, false, repo, cfg, gOpts, false, false)
			if len(reqsCommit) != 1 || reqsCommit[0].rule != sweepreceipt.ErrCodeWorkflowPlanMissing {
				t.Fatalf("checkPreToolUseWorkflowGate commit on %s = %+v, want %s", defBranch, reqsCommit, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}
		})
	}
}

func TestGuardDirectMergeAndEveryCommitPRNormalizedDefaultBranch(t *testing.T) {
	ctx := context.Background()
	for _, defBranch := range []string{"origin/main", "refs/heads/main", "refs/remotes/origin/main"} {
		t.Run(strings.NewReplacer("/", "_", "-", "_").Replace(defBranch), func(t *testing.T) {
			repo := initWorkflowGitRepo(t, "main")
			home := t.TempDir()
			env := map[string]string{"HOME": home}
			runGit := func(args ...string) string {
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
				return strings.TrimSpace(string(out))
			}

			mainBase := runGit("rev-parse", "HEAD")
			runGit("update-ref", "refs/remotes/origin/main", mainBase)

			cfg := makeWorkflowTestConfig("strict")
			cfg.Git.DefaultBranch = defBranch
			cfg.RequireSpecialistSkills = false
			cfg.Specialists.RequireExplicitModel = "off"
			cfg.Specialists.ModelFloorEnforcement = "off"
			cfg.Specialists.ArchitectHandoff = "off"
			cfg.Specialists.CoordinatorAckPause = "off"
			cfg.Bar.SecurityAuditMode = "off"
			cfg.Bar.PerformanceAuditMode = "off"
			cfg.Bar.VerifierAuditMode = "off"
			cfg.Bar.ReleaseAuditMode = "off"
			cfg.Simplify.AutoSweep = false
			cfg.Workflow.SweepGate = "enforce"
			cfg.Workflow.StateMachine = "enforce"
			gOpts := GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatClaude, HomeDir: home, Config: cfg, Env: env}

			// Create clean stamped branch + unswept branch.
			runGit("checkout", "-b", "feat/clean")
			writeTestFile(t, filepath.Join(repo, "clean.go"), "package clean\n", 0o644)
			runGit("add", "clean.go")
			runGit("commit", "-m", "feat: clean")
			cleanSHA := runGit("rev-parse", "HEAD")
			treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, defBranch, cleanSHA, cfg)
			if err != nil || zeroExit {
				t.Fatalf("ComputeNonExemptTreeHash(feat/clean) = (%q, %v, %v)", treeHash, zeroExit, err)
			}
			resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
			if _, err := sweepreceipt.RecordPendingReceipt(
				repo, defBranch, cleanSHA, treeHash, false,
				[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
				cfg, resolveOpts,
			); err != nil {
				t.Fatalf("RecordPendingReceipt: %v", err)
			}
			for _, st := range []sweepreceipt.StampOptions{
				{BaseRef: defBranch, Pass: sweepreceipt.PassCodeReview, AgentID: "rev-1", Findings: 0, SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg, Env: env},
				{BaseRef: defBranch, Pass: sweepreceipt.PassTriage, AgentID: "tri-1", Findings: 0, SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg, Env: env},
			} {
				if _, err := sweepreceipt.StampPass(ctx, repo, st); err != nil {
					t.Fatalf("StampPass(%s): %v", st.Pass, err)
				}
			}
			seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
				Branch:                 "feat/clean",
				BaseRef:                defBranch,
				Phase:                  sweepreceipt.WorkflowPhaseS10,
				CommitStatus:           sweepreceipt.CommitStatusDeliverable,
				PlanMode:               sweepreceipt.PlanModeDetailed,
				PlanConfirmed:          true,
				BoundNonExemptTreeHash: treeHash,
			})

			runGit("checkout", "main")
			runGit("checkout", "-b", "feat/unswept")
			writeTestFile(t, filepath.Join(repo, "unswept.go"), "package unswept\n", 0o644)
			runGit("add", "unswept.go")
			runGit("commit", "-m", "feat: unswept")
			runGit("checkout", "main")

			// (1) checkDirectMergeReceipt blocks unswept merge/cherry-pick/rebase, allows feat/clean, rejects self-default aliases.
			for _, sub := range []string{"merge", "cherry-pick", "rebase"} {
				sc := []parsedShellCmd{{bin: "git", gitSub: sub, gitArgs: []string{"feat/unswept"}}}
				reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfg, gOpts, false, false)
				if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
					t.Errorf("%s feat/unswept on %s = %+v, want [direct_merge_unverified, workflow_delivery_blocked]", sub, defBranch, reqs)
				}
			}
			if reqs, adv := checkDirectMergeReceipt(ctx, []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--no-ff", "feat/clean"}}}, repo, cfg, gOpts, false, false); len(reqs) != 0 || adv != "" {
				t.Fatalf("merge feat/clean on %s = (reqs=%+v, adv=%q), want allow", defBranch, reqs, adv)
			}
			for _, selfRef := range []string{"main", "origin/main", "refs/heads/main", "refs/remotes/origin/main"} {
				reqs, _ := checkDirectMergeReceipt(ctx, []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{selfRef}}}, repo, cfg, gOpts, false, false)
				if len(reqs) != 2 || !strings.Contains(reqs[0].reason, "default branch") {
					t.Errorf("self-merge %q on %s = %+v, want default-branch rejection", selfRef, defBranch, reqs)
				}
				// (2) resolveDirectMergeSourceBranch rejects default-branch aliases for live repo (all forms)
				// and empty resolvedRoot (explicit refs/heads/* and refs/remotes/* forms, since bare remote
				// aliases like "origin/main" cannot be distinguished from slash-named branches without git).
				if _, errReason := resolveDirectMergeSourceBranch(ctx, repo, selfRef, defBranch, false); !strings.Contains(errReason, "default branch") {
					t.Errorf("resolveDirectMergeSourceBranch(live, %q, %q) = %q, want default branch rejection", selfRef, defBranch, errReason)
				}
				if selfRef != "origin/main" && defBranch != "origin/main" {
					if _, errReason := resolveDirectMergeSourceBranch(ctx, "", selfRef, defBranch, false); !strings.Contains(errReason, "default branch") {
						t.Errorf("resolveDirectMergeSourceBranch(empty, %q, %q) = %q, want default branch rejection", selfRef, defBranch, errReason)
					}
				}
			}

			// (3) checkEveryCommitPRReceiptWithAdvisory (every-commit) blocks --head main aliases.
			cfgEC := *cfg
			cfgEC.Git.PushPolicy = "every-commit"
			ecOpts := gOpts
			ecOpts.Config = &cfgEC
			for _, headArg := range []string{"main", "refs/heads/main", "owner:main"} {
				sc := []parsedShellCmd{{bin: "gh", rawArgs: []string{"pr", "create", "--base", "release/next", "--head", headArg}}}
				reqs, _ := checkEveryCommitPRReceiptWithAdvisory(ctx, sc, repo, &cfgEC, ecOpts, false)
				if len(reqs) == 0 || !strings.Contains(reqs[0].reason, "default branch") {
					t.Errorf("every-commit gh pr create --head %q on %s = %+v, want default-branch rejection", headArg, defBranch, reqs)
				}
			}

			// (4) Non-merge command and git merge --abort return (nil, "") even with cancelled ctx (zero-subprocess fast path),
			//     while non-abort git merge feat/clean with cancelled ctx fails closed (AST-10).
			cancelCtx, cancel := context.WithCancel(ctx)
			cancel()
			if reqs, adv := checkDirectMergeReceipt(cancelCtx, []parsedShellCmd{{bin: "git", gitSub: "status"}}, repo, cfg, gOpts, false, false); len(reqs) != 0 || adv != "" {
				t.Errorf("non-merge fast path with cancelled ctx = (reqs=%+v, adv=%q), want (nil, \"\")", reqs, adv)
			}
			if reqs, adv := checkDirectMergeReceipt(cancelCtx, []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"--abort"}}}, repo, cfg, gOpts, false, false); len(reqs) != 0 || adv != "" {
				t.Errorf("merge --abort fast path with cancelled ctx = (reqs=%+v, adv=%q), want (nil, \"\")", reqs, adv)
			}
			reqsCancel, _ := checkDirectMergeReceipt(cancelCtx, []parsedShellCmd{{bin: "git", gitSub: "merge", gitArgs: []string{"feat/clean"}}}, repo, cfg, gOpts, false, false)
			if len(reqsCancel) != 2 || !strings.Contains(reqsCancel[0].reason, "unable to normalize default branch") {
				t.Errorf("non-abort merge with cancelled ctx = %+v, want dual fail-closed unable to normalize default branch", reqsCancel)
			}
		})
	}
}

func TestWorkflowS4Round2S5StageVsCommitAndStopLatchDecoupling(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/ba1-ba4")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatCursor, HomeDir: home, Config: cfg, Env: env}
	hOpts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	gitAddCmd := []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"internal/a.go"}}}
	gitStageCmd := []parsedShellCmd{{bin: "git", gitSub: "stage", gitArgs: []string{"internal/a.go"}}}
	gitCommitCmd := []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "fix: x"}}}
	gitChainedCmd := []parsedShellCmd{
		{bin: "git", gitSub: "add", gitArgs: []string{"internal/a.go"}},
		{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "fix: x"}},
	}

	// BA-1: S5 allows standalone git add/stage, denies file write / commit / chained add+commit.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/ba1-ba4",
		Phase:         sweepreceipt.WorkflowPhaseS5,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		Round:         2,
	})
	if reqs, _ := checkPreToolUseWorkflowGate(nil, gitAddCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 0 {
		t.Errorf("S5 standalone git add = %+v, want allow", reqs)
	}
	if reqs, _ := checkPreToolUseWorkflowGate(nil, gitStageCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 0 {
		t.Errorf("S5 standalone git stage = %+v, want allow", reqs)
	}
	if reqs, _ := checkPreToolUseWorkflowGate([]string{"internal/a.go"}, nil, false, repo, cfg, gOpts, false, false); len(reqs) != 1 {
		t.Errorf("S5 file write = %+v, want deny", reqs)
	}
	if reqs, _ := checkPreToolUseWorkflowGate(nil, gitCommitCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 1 {
		t.Errorf("S5 git commit = %+v, want deny", reqs)
	}
	if reqs, _ := checkPreToolUseWorkflowGate(nil, gitChainedCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 1 {
		t.Errorf("S5 chained add+commit = %+v, want deny", reqs)
	}
	if pc := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, hOpts); pc == nil || pc.Status != checks.StatusFail || !strings.Contains(pc.Detail, "phase S5") {
		t.Errorf("pre-commit S5 = %+v, want FAIL phase S5", pc)
	}

	// BA-1: Round 2+ S4 and failed in_loop S4 allow coding + staging, deny commit under fix_verify_mode=enforce.
	for _, tc := range []struct {
		name  string
		round int
		tasks []sweepreceipt.WorkflowTask
	}{
		{"round2_s4", 2, nil},
		{"failed_in_loop_s4", 1, []sweepreceipt.WorkflowTask{{ID: "t1", Title: "T1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusFailed}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
				Branch:        "feat/ba1-ba4",
				Phase:         sweepreceipt.WorkflowPhaseS4,
				CommitStatus:  sweepreceipt.CommitStatusUncommitted,
				PlanMode:      sweepreceipt.PlanModeDetailed,
				PlanConfirmed: true,
				Round:         tc.round,
				Tasks:         tc.tasks,
			})
			if reqs, _ := checkPreToolUseWorkflowGate([]string{"internal/a.go"}, nil, false, repo, cfg, gOpts, false, false); len(reqs) != 0 {
				t.Errorf("%s code edit = %+v, want allow", tc.name, reqs)
			}
			if reqs, _ := checkPreToolUseWorkflowGate(nil, gitAddCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 0 {
				t.Errorf("%s git add = %+v, want allow", tc.name, reqs)
			}
			if reqs, _ := checkPreToolUseWorkflowGate(nil, gitCommitCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 1 {
				t.Errorf("%s git commit = %+v, want deny", tc.name, reqs)
			}
			if pc := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, hOpts); pc == nil || pc.Status != checks.StatusFail || !strings.Contains(pc.Detail, "fix_verify_mode=enforce") {
				t.Errorf("%s pre-commit = %+v, want FAIL fix_verify_mode=enforce", tc.name, pc)
			}
		})
	}

	// BA-1: Round 1 S4 (no failed in_loop) and S6 still pass pre-commit.
	for _, ph := range []string{sweepreceipt.WorkflowPhaseS4, sweepreceipt.WorkflowPhaseS6} {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/ba1-ba4",
			Phase:         ph,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
			Round:         1,
		})
		if pc := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, hOpts); pc == nil || pc.Status != checks.StatusPass {
			t.Errorf("pre-commit Round 1 %s = %+v, want PASS", ph, pc)
		}
	}

	// BA-4: Stop-latch blocks same-turn workflow confirm and writes marker even when allow_agent_allow_once=true.
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:             "feat/ba1-ba4",
		Phase:              sweepreceipt.WorkflowPhaseS1,
		CommitStatus:       sweepreceipt.CommitStatusUncommitted,
		PlanMode:           sweepreceipt.PlanModeDetailed,
		PlanSHA256:         "ba4sha",
		PlanConfirmed:      false,
		PlanConfirmPending: true,
		CreatedAt:          t0.Format(time.RFC3339Nano),
		UpdatedAt:          t0.Format(time.RFC3339Nano),
		History:            []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS1, Event: "init", Timestamp: t0.Format(time.RFC3339Nano)}},
	})
	cfgAllowAO := makeWorkflowTestConfig("strict")
	cfgAllowAO.Hygiene.AllowAgentAllowOnce = true
	cfgAllowAO.Workflow.PlanConfirmation = "always"
	aoOpts := GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatCursor, HomeDir: home, Config: cfgAllowAO, Env: env, Now: func() time.Time { return t0.Add(time.Second) }}
	confirmCmd := []parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--owner-approved"}}}
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, repo, home, false, cfgAllowAO, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("BA-4 allow_agent_allow_once=true confirm before Stop = %+v, want deny/workflow_plan_confirm_pending", dec)
	}
	syncWorkflowPlanConfirmStopLatch(repo, cfgAllowAO, GuardOptions{HomeDir: home, Config: cfgAllowAO, Env: env, Now: func() time.Time { return t0.Add(2 * time.Second) }}, HookFormatCursor, true)
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, repo, home, false, cfgAllowAO, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec != nil {
		t.Fatalf("BA-4 allow_agent_allow_once=true confirm after Stop = %+v, want allow", dec)
	}
	// plan_confirmation = "off" still bypasses Stop-latch.
	cfgPCOff := *cfgAllowAO
	cfgPCOff.Workflow.PlanConfirmation = "off"
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, repo, home, false, &cfgPCOff, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec != nil {
		t.Fatalf("BA-4 plan_confirmation=off confirm = %+v, want allow", dec)
	}
}

func TestPrePushInLoopExemptPostSweepCommitAndNegativeControls(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runGit := func(args ...string) string {
		t.Helper()
		return runTestGit(t, repo, args...)
	}
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n\n[stewardkit.bar]\nexempt_review_files = [\"docs/findings.md\"]\n", 0o644)
	runGit("add", config.ConfigFilename)
	runGit("commit", "-m", "chore: config")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	hOpts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	// Commit C1 (non-exempt) on feat/exempt-push.
	runGit("checkout", "-b", "feat/exempt-push")
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc A() int { return 1 }\n", 0o644)
	runGit("add", "app.go")
	runGit("commit", "-m", "feat: c1")
	c1SHA := runGit("rev-parse", "HEAD")
	c1TSRaw := runGit("log", "-1", "--format=%cI", c1SHA)
	c1TS, err := time.Parse(time.RFC3339, c1TSRaw)
	if err != nil {
		c1TS, err = time.Parse(time.RFC3339Nano, c1TSRaw)
		if err != nil {
			t.Fatal(err)
		}
	}
	treeC1, _, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", c1SHA, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Commit C2 (exempt docs/findings.md only) on top of C1.
	writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n", 0o644)
	runGit("add", "docs/findings.md")
	runGit("commit", "-m", "docs: findings")
	c2SHA := runGit("rev-parse", "HEAD")
	treeC2, _, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", c2SHA, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if treeC1 != treeC2 {
		t.Fatalf("expected identical non-exempt tree hash across exempt commit: %s vs %s", treeC1, treeC2)
	}

	// Create a non-ancestor commit C_OTHER on a side branch.
	runGit("checkout", "-b", "feat/side", "main")
	writeTestFile(t, filepath.Join(repo, "side.go"), "package side\n", 0o644)
	runGit("add", "side.go")
	runGit("commit", "-m", "side")
	sideSHA := runGit("rev-parse", "HEAD")
	runGit("checkout", "feat/exempt-push")

	// Also create C3 with a non-exempt change on top of C2 for negative diff control.
	runGit("checkout", "-b", "feat/non-exempt-after")
	writeTestFile(t, filepath.Join(repo, "extra.go"), "package app\nfunc Extra() int { return 2 }\n", 0o644)
	runGit("add", "extra.go")
	runGit("commit", "-m", "feat: extra")
	c3SHA := runGit("rev-parse", "HEAD")
	runGit("checkout", "feat/exempt-push")

	nowTS := c1TS.UTC().Add(time.Minute).Format(time.RFC3339Nano)
	makeState := func(boundHead, verifiedAt string) *sweepreceipt.BranchWorkflowState {
		return &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/exempt-push",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundHeadSHA:           c2SHA,
			BoundNonExemptTreeHash: treeC2,
			Tasks: []sweepreceipt.WorkflowTask{{
				ID:            "sec-1",
				Title:         "Security",
				Slot:          sweepreceipt.TaskSlotInLoop,
				Status:        sweepreceipt.TaskStatusClean,
				BoundHeadSHA:  boundHead,
				BoundTreeHash: treeC2,
				VerifiedAt:    verifiedAt,
			}},
			History: []sweepreceipt.WorkflowTransitionEntry{
				{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
			},
		}
	}
	updateC2 := []prePushUpdate{{LocalRef: "refs/heads/feat/exempt-push", LocalSHA: c2SHA, RemoteRef: "refs/heads/feat/exempt-push", RemoteSHA: strings.Repeat("0", 40)}}
	metaC2 := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updateC2[0], "feat/exempt-push", false): {nonExemptTreeHash: treeC2}}

	// Positive: C1 bound, C2 pushed with only exempt docs/findings.md diff.
	seedWorkflowState(t, repo, home, makeState(c1SHA, nowTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaC2, updateC2, hOpts); res == nil || res.Status != checks.StatusPass {
		t.Fatalf("positive exempt post-sweep push = %+v, want PASS", res)
	}

	// Negative 1: non-OID bound_head_sha.
	seedWorkflowState(t, repo, home, makeState("not-an-oid", nowTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaC2, updateC2, hOpts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "invalid bound_head_sha") {
		t.Fatalf("non-OID bound_head_sha = %+v, want FAIL invalid bound_head_sha", res)
	}

	// Negative 2: non-ancestor bound_head_sha.
	seedWorkflowState(t, repo, home, makeState(sideSHA, nowTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaC2, updateC2, hOpts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "not an ancestor") {
		t.Fatalf("non-ancestor bound_head_sha = %+v, want FAIL not an ancestor", res)
	}

	// Negative 3: non-exempt diff between C1 and C3.
	updateC3 := []prePushUpdate{{LocalRef: "refs/heads/feat/exempt-push", LocalSHA: c3SHA, RemoteRef: "refs/heads/feat/exempt-push", RemoteSHA: strings.Repeat("0", 40)}}
	metaC3 := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updateC3[0], "feat/exempt-push", false): {nonExemptTreeHash: treeC2}}
	seedWorkflowState(t, repo, home, makeState(c1SHA, nowTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaC3, updateC3, hOpts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "non-exempt path") {
		t.Fatalf("non-exempt diff C1..C3 = %+v, want FAIL non-exempt path", res)
	}

	// Negative 4: Global Mode treats zero paths as exempt.
	globalCfg := *cfg
	globalCfg.Mode = config.ModeGlobal
	globalOpts := GitHookOptions{HomeDir: home, Config: &globalCfg, Env: env}
	seedWorkflowState(t, repo, home, makeState(c1SHA, nowTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, &globalCfg, "main", false, false, false, metaC2, updateC2, globalOpts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "non-exempt path") {
		t.Fatalf("Global Mode diff C1..C2 = %+v, want FAIL non-exempt path", res)
	}

	// Negative 5: backfilled VerifiedAt preceding commit timestamp of C1.
	backfilledTS := c1TS.UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	seedWorkflowState(t, repo, home, makeState(c1SHA, backfilledTS))
	if res := checkPrePushWorkflowState(ctx, repo, repo, cfg, "main", false, false, false, metaC2, updateC2, hOpts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "backfilled stamp") {
		t.Fatalf("backfilled VerifiedAt = %+v, want FAIL backfilled stamp", res)
	}

	// Negative 6: cancelled ctx fails closed.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	seedWorkflowState(t, repo, home, makeState(c1SHA, nowTS))
	if res := checkPrePushWorkflowState(cancelCtx, repo, repo, cfg, "main", false, false, false, metaC2, updateC2, hOpts); res == nil || res.Status != checks.StatusFail {
		t.Fatalf("cancelled ctx = %+v, want FAIL", res)
	}
}

func TestGuardDirectMergeChainedSwitchCheckoutAndTwoArgRebase(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runGit := func(args ...string) string {
		t.Helper()
		return runTestGit(t, repo, args...)
	}
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n", 0o644)
	runGit("add", config.ConfigFilename)
	runGit("commit", "-m", "chore: config")
	mainSHA := runGit("rev-parse", "main")
	runGit("checkout", "-b", "feat/unswept")
	writeTestFile(t, filepath.Join(repo, "feat.go"), "package feat\n", 0o644)
	runGit("add", "feat.go")
	runGit("commit", "-m", "feat: unswept")
	runGit("checkout", "-b", "feat/other")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	// Chained switch/checkout main && merge/cherry-pick/rebase denied from feature branch and detached HEAD.
	for _, fromDetached := range []bool{false, true} {
		if fromDetached {
			runGit("checkout", "--detach", mainSHA)
		} else {
			runGit("checkout", "feat/other")
		}
		for _, sw := range []string{"switch", "checkout"} {
			for _, op := range []string{"merge", "cherry-pick", "rebase"} {
				sc := []parsedShellCmd{
					{bin: "git", gitSub: sw, gitArgs: []string{"main"}},
					{bin: "git", gitSub: op, gitArgs: []string{"feat/unswept"}},
				}
				reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfg, gOpts, false, false)
				if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
					t.Errorf("detached=%v git %s main && git %s feat/unswept = %+v, want dual deny", fromDetached, sw, op, reqs)
				}
			}
		}
	}

	// 2-arg git rebase feat/unswept main denied from both feature branch and detached HEAD.
	for _, fromDetached := range []bool{false, true} {
		if fromDetached {
			runGit("checkout", "--detach", mainSHA)
		} else {
			runGit("checkout", "feat/other")
		}
		sc := []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"feat/unswept", "main"}}}
		reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfg, gOpts, false, false)
		if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
			t.Errorf("detached=%v git rebase feat/unswept main = %+v, want dual deny", fromDetached, reqs)
		}
	}

	// Benign cases allowed even from main or feature branch.
	runGit("checkout", "main")
	for _, tc := range []struct {
		name string
		cmds []parsedShellCmd
	}{
		{"rebase_main_onto_feat", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"main", "feat/unswept"}}}},
		{"switch_create_then_merge", []parsedShellCmd{{bin: "git", gitSub: "switch", gitArgs: []string{"-c", "feat/new", "main"}}, {bin: "git", gitSub: "merge", gitArgs: []string{"feat/unswept"}}}},
		{"checkout_pathspec_then_merge", []parsedShellCmd{{bin: "git", gitSub: "checkout", gitArgs: []string{"main", "--", "README.md"}}, {bin: "git", gitSub: "merge", gitArgs: []string{"feat/unswept"}}}},
	} {
		if tc.name != "rebase_main_onto_feat" {
			runGit("checkout", "feat/other")
		}
		reqs, adv := checkDirectMergeReceipt(ctx, tc.cmds, repo, cfg, gOpts, false, false)
		if len(reqs) != 0 || adv != "" {
			t.Errorf("benign %s = (reqs=%+v, adv=%q), want allow", tc.name, reqs, adv)
		}
	}

	// Prepare a verified feat/clean branch (receipt + S10 DELIVERABLE workflow) for --onto tests.
	runGit("checkout", "-b", "feat/clean", "main")
	writeTestFile(t, filepath.Join(repo, "clean.go"), "package clean\nfunc OK() int { return 1 }\n", 0o644)
	runGit("add", "clean.go")
	runGit("commit", "-m", "feat: clean")
	cleanSHA := runGit("rev-parse", "HEAD")
	cleanTree, _, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", cleanSHA, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sweepreceipt.RecordPendingReceipt(repo, "main", cleanSHA, cleanTree, false, []string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage}, cfg, config.ResolveOptions{HomeDir: home, Env: env}); err != nil {
		t.Fatal(err)
	}
	for _, sp := range []struct {
		pass  string
		skill string
	}{
		{sweepreceipt.PassCodeReview, "code-reviewer"},
		{sweepreceipt.PassTriage, "triage-specialist"},
	} {
		if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
			BaseRef: "main", Pass: sp.pass, AgentID: "agent-" + sp.pass, LoadedSkill: sp.skill, ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0", HomeDir: home, Config: cfg, Env: env,
		}); err != nil {
			t.Fatalf("StampPass(%s): %v", sp.pass, err)
		}
	}
	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/clean",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundHeadSHA:           cleanSHA,
		BoundNonExemptTreeHash: cleanTree,
		History:                []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS}},
	})
	runGit("update-ref", "refs/remotes/origin/main", mainSHA)

	// R13-K3: git switch -- main and git rebase --onto hardening.
	t.Run("switch_double_dash_and_rebase_onto", func(t *testing.T) {
		for _, fromDetached := range []bool{false, true} {
			if fromDetached {
				runGit("checkout", "--detach", mainSHA)
			} else {
				runGit("checkout", "feat/other")
			}
			sc := []parsedShellCmd{
				{bin: "git", gitSub: "switch", gitArgs: []string{"--", "main"}},
				{bin: "git", gitSub: "merge", gitArgs: []string{"feat/unswept"}},
			}
			reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, cfg, gOpts, false, false)
			if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
				t.Errorf("detached=%v git switch -- main && git merge feat/unswept = %+v, want dual deny", fromDetached, reqs)
			}
		}

		for _, tc := range []struct {
			name     string
			checkout string
			cmds     []parsedShellCmd
			wantDeny bool
		}{
			{"onto_unswept_2arg", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "feat/unswept", "origin/main", "main"}}}, true},
			{"onto_eq_unswept_2arg", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto=feat/unswept", "origin/main", "main"}}}, true},
			{"onto_unswept_1arg_on_main", "main", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "feat/unswept", "main"}}}, true},
			{"onto_empty_2arg", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "", "origin/main", "main"}}}, true},
			{"onto_trailing_missing_val", "main", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto"}}}, true},
			{"onto_multi_with_unswept", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "feat/clean", "--onto", "feat/unswept", "origin/main", "main"}}}, true},
			{"onto_clean_2arg_allowed", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "feat/clean", "origin/main", "main"}}}, false},
			{"onto_main_into_feature_allowed", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "rebase", gitArgs: []string{"--onto", "main", "origin/main", "feat/unswept"}}}, false},
			{"checkout_pathspec_still_allowed", "feat/other", []parsedShellCmd{{bin: "git", gitSub: "checkout", gitArgs: []string{"main", "--", "README.md"}}, {bin: "git", gitSub: "merge", gitArgs: []string{"feat/unswept"}}}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runGit("checkout", tc.checkout)
				reqs, adv := checkDirectMergeReceipt(ctx, tc.cmds, repo, cfg, gOpts, false, false)
				if tc.wantDeny && (len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked") {
					t.Errorf("%s = (reqs=%+v, adv=%q), want dual deny", tc.name, reqs, adv)
				}
				if !tc.wantDeny && (len(reqs) != 0 || adv != "") {
					t.Errorf("%s = (reqs=%+v, adv=%q), want allow", tc.name, reqs, adv)
				}
			})
		}
	})
}

func TestWorkflowExemptPathIsolationPOSIXBackslashTraversalAndGlobalMode(t *testing.T) {
	projCfg := makeWorkflowTestConfig("strict")
	projCfg.Mode = config.ModeProject
	projCfg.Bar.ExemptReviewFiles = []string{"docs/nits/"}

	globalCfg := *projCfg
	globalCfg.Mode = config.ModeGlobal
	globalCfg.Bar.ExemptReviewFiles = []string{"docs/nits/"}

	for _, tc := range []struct {
		name            string
		rel             string
		cfg             *config.Config
		caseInsensitive bool
		platform        string
		want            bool
	}{
		{"project_exempt_posix", "docs/nits/style.md", projCfg, false, "linux", true},
		{"posix_backslash_denied", `docs\nits\payload.go`, projCfg, false, "linux", false},
		{"windows_backslash_allowed", `docs\nits\style.md`, projCfg, true, "windows", true},
		{"traversal_single_dotdot", "docs/nits/../evil", projCfg, false, "linux", false},
		{"traversal_nested_dotdot", "docs/nits/sub/../../evil", projCfg, false, "linux", false},
		{"leading_slash_denied", "/docs/nits/style.md", projCfg, false, "linux", false},
		{"windows_drive_denied", `C:\docs\nits\style.md`, projCfg, true, "windows", false},
		{"policy_shared_toml_denied", "docs/nits/.stewardkit.toml", projCfg, false, "linux", false},
		{"policy_local_backslash_denied", `docs/nits/sub\.stewardkit.local.toml`, projCfg, false, "linux", false},
		{"policy_win_trailing_dot_denied", "docs/nits/.stewardkit.toml.", projCfg, true, "windows", false},
		{"global_mode_never_exempt", "docs/nits/style.md", &globalCfg, false, "linux", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isWorkflowExemptRelPath(tc.rel, tc.cfg, tc.caseInsensitive, tc.platform); got != tc.want {
				t.Errorf("isWorkflowExemptRelPath(%q, mode=%s, plat=%s) = %v, want %v", tc.rel, tc.cfg.Mode, tc.platform, got, tc.want)
			}
		})
	}

	// Verify traversal via `stewardkit nits add --nits-dir` is flagged non-exempt by hasNonExemptStewardkitRepoWriteCmd.
	for _, nitsDir := range []string{"docs/nits/../evil", "docs/nits/sub/../../evil"} {
		sc := []parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"nits", "add", "--nits-dir", nitsDir, "--category", "style", "--note", "x"}}}
		saw, nonExempt := hasNonExemptStewardkitRepoWriteCmd(sc, projCfg, GuardOptions{Platform: "linux"}, false)
		if !saw || !nonExempt {
			t.Errorf("hasNonExemptStewardkitRepoWriteCmd(--nits-dir %q) = (saw=%v, nonExempt=%v), want (true, true)", nitsDir, saw, nonExempt)
		}
	}
}

func TestWorkflowS10ExemptOnlyGitMutationsAndTreeMutatorBlocks(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	if canon, cerr := filepath.EvalSymlinks(repo); cerr == nil {
		repo = canon
	}
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runTestGit(t, repo, "checkout", "-b", "feat/s10-git")
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n\n[stewardkit.bar]\nexempt_review_files = [\"docs/findings.md\"]\n", 0o644)
	runTestGit(t, repo, "add", config.ConfigFilename)
	runTestGit(t, repo, "commit", "-m", "chore: config")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
	globalCfg := *cfg
	globalCfg.Mode = config.ModeGlobal
	globalOpts := GuardOptions{HomeDir: home, Config: &globalCfg, Env: env}

	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	seedPhase := func(phase string, locked bool) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:               "feat/s10-git",
			BaseRef:              "main",
			Phase:                phase,
			CommitStatus:         sweepreceipt.CommitStatusDeliverable,
			PlanMode:             sweepreceipt.PlanModeDetailed,
			PlanConfirmed:        true,
			ImplementationLocked: locked,
			History:              []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: phase, Event: "seed", Timestamp: nowTS}},
		})
	}
	seedPhase(sweepreceipt.WorkflowPhaseS10, true)

	// Allowed in Project Mode S10.
	for _, tc := range []struct {
		name string
		cmds []parsedShellCmd
	}{
		{"add_exempt", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--", "docs/findings.md"}}}},
		{"add_literal_exempt", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--", ":(literal)docs/findings.md"}}}},
		{"commit_m", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "docs(findings): done"}}}},
		{"commit_F", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-F", "msg.txt"}}}},
		{"commit_file_eq", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"--file=msg.txt"}}}},
		{"commit_s_m", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-s", "-m", "docs: done"}}}},
		{"commit_exempt_pathspec", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "docs: done", "--", "docs/findings.md"}}}},
		{"chained_add_commit_exempt", []parsedShellCmd{
			{bin: "git", gitSub: "add", gitArgs: []string{"--", "docs/findings.md"}},
			{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "done"}},
		}},
	} {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			reqs, _ := checkPreToolUseWorkflowGate(nil, tc.cmds, false, repo, cfg, gOpts, false, false)
			if len(reqs) != 0 {
				t.Errorf("Project Mode S10 %s = %+v, want allow", tc.name, reqs)
			}
		})
	}

	// Non-commit tree/ref mutators denied in S10 with workflow_impl_locked.
	for _, tc := range []struct {
		sub  string
		args []string
	}{
		{"rm", []string{"internal/a.go"}},
		{"mv", []string{"a.go", "b.go"}},
		{"apply", []string{"patch.diff"}},
		{"am", []string{"patch.mbox"}},
		{"reset", []string{"--hard", "HEAD~1"}},
		{"revert", []string{"HEAD"}},
		{"restore", []string{"internal/a.go"}},
		{"clean", []string{"-fd"}},
		{"update-ref", []string{"refs/heads/feat/s10-git", "HEAD"}},
		{"update-index", []string{"--assume-unchanged", "internal/a.go"}},
		{"symbolic-ref", []string{"HEAD", "refs/heads/main"}},
	} {
		t.Run("tree_mutator_"+tc.sub, func(t *testing.T) {
			reqs, _ := checkPreToolUseWorkflowGate(nil, []parsedShellCmd{{bin: "git", gitSub: tc.sub, gitArgs: tc.args}}, false, repo, cfg, gOpts, false, false)
			if len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowImplLocked {
				t.Errorf("S10 git %s %v = %+v, want deny/%s", tc.sub, tc.args, reqs, sweepreceipt.ErrCodeWorkflowImplLocked)
			}
		})
	}

	// Global Mode S10 denies even docs/findings.md git add and git commit.
	for _, tc := range []struct {
		name string
		cmds []parsedShellCmd
	}{
		{"global_add", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--", "docs/findings.md"}}}},
		{"global_commit", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "done"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqs, _ := checkPreToolUseWorkflowGate(nil, tc.cmds, false, repo, &globalCfg, globalOpts, false, false)
			if len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowTransitionDenied {
				t.Errorf("Global Mode S10 %s = %+v, want deny/%s", tc.name, reqs, sweepreceipt.ErrCodeWorkflowTransitionDenied)
			}
		})
	}

	// Denied Project Mode S10 git add / commit smuggling forms.
	for _, tc := range []struct {
		name string
		cmds []parsedShellCmd
	}{
		{"add_dot", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"."}}}},
		{"add_A", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"-A"}}}},
		{"add_u", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"-u"}}}},
		{"add_p", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"-p"}}}},
		{"add_A_exempt", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"-A", "docs/findings.md"}}}},
		{"add_glob_star", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"docs/*"}}}},
		{"add_pathspec_glob", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{":(glob)docs/**"}}}},
		{"add_non_exempt", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"internal/a.go"}}}},
		{"add_mixed", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--", "docs/findings.md", "internal/a.go"}}}},
		{"add_pathspec_from_file", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--pathspec-from-file=list.txt"}}}},
		{"commit_a_m", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-a", "-m", "x"}}}},
		{"commit_am", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-am", "x"}}}},
		{"commit_amend", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"--amend", "-m", "x"}}}},
		{"commit_p", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-p"}}}},
		{"commit_i_exempt", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-i", "docs/findings.md"}}}},
		{"commit_m_non_exempt", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "x", "internal/a.go"}}}},
		{"commit_m_dot", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "x", "--", "."}}}},
		{"commit_S_non_exempt", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-S", "internal/a.go"}}}},
	} {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			reqs, _ := checkPreToolUseWorkflowGate(nil, tc.cmds, false, repo, cfg, gOpts, false, false)
			if len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowTransitionDenied {
				t.Errorf("Project Mode S10 %s = %+v, want deny/%s", tc.name, reqs, sweepreceipt.ErrCodeWorkflowTransitionDenied)
			}
		})
	}

	// git rm allowed in unlocked S4 and denied in S5 and locked S6.
	rmCmd := []parsedShellCmd{{bin: "git", gitSub: "rm", gitArgs: []string{"internal/a.go"}}}
	seedPhase(sweepreceipt.WorkflowPhaseS4, false)
	if reqs, _ := checkPreToolUseWorkflowGate(nil, rmCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 0 {
		t.Errorf("unlocked S4 git rm = %+v, want allow", reqs)
	}
	for _, ph := range []string{sweepreceipt.WorkflowPhaseS5, sweepreceipt.WorkflowPhaseS6} {
		seedPhase(ph, true)
		if reqs, _ := checkPreToolUseWorkflowGate(nil, rmCmd, false, repo, cfg, gOpts, false, false); len(reqs) != 1 {
			t.Errorf("%s git rm = %+v, want deny", ph, reqs)
		}
	}
}

func TestWorkflowFailClosedS0UnknownPhasesLockedS4AndDeliveryPhase(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "main")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	runTestGit(t, repo, "checkout", "-b", "feat/fail-closed")
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n", 0o644)
	runTestGit(t, repo, "add", config.ConfigFilename)
	runTestGit(t, repo, "commit", "-m", "chore: config")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cfgSGOff := *cfg
	cfgSGOff.Workflow.SweepGate = "off"
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}
	hOpts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}
	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	headSHA := runTestGit(t, repo, "rev-parse", "HEAD")

	// (1) S0 and unknown phase S99 fail closed across evaluateWorkflowStateWithLoaded, pre-commit, and pre-push.
	for _, ph := range []string{sweepreceipt.WorkflowPhaseS0, "S99"} {
		st := &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/fail-closed",
			BaseRef:       "main",
			Phase:         ph,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
			History:       []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: ph, Event: "seed", Timestamp: nowTS}},
		}
		wantRule := sweepreceipt.ErrCodeWorkflowTransitionDenied
		if ph == sweepreceipt.WorkflowPhaseS0 {
			wantRule = sweepreceipt.ErrCodeWorkflowPlanMissing
		}
		for _, tc := range []struct {
			name   string
			coding bool
			commit bool
			stage  bool
		}{
			{"coding", true, false, false},
			{"commit", false, true, false},
			{"stage", false, false, true},
		} {
			req, _ := evaluateWorkflowStateWithLoaded(repo, "feat/fail-closed", st, true, nil, cfg, tc.coding, tc.commit, tc.stage, false)
			if req == nil || req.rule != wantRule {
				t.Errorf("phase=%s %s = %+v, want deny/%s", ph, tc.name, req, wantRule)
			}
		}
		seedWorkflowState(t, repo, home, st)
		if pc := checkPreCommitWorkflowState(ctx, repo, repo, "", "main", []string{"internal/a.go"}, nil, false, true, false, cfg, hOpts); pc == nil || pc.Status != checks.StatusFail {
			t.Errorf("pre-commit phase=%s = %+v, want FAIL", ph, pc)
		}
		updates := []prePushUpdate{{LocalRef: "refs/heads/feat/fail-closed", LocalSHA: headSHA, RemoteRef: "refs/heads/feat/fail-closed", RemoteSHA: strings.Repeat("0", 40)}}
		meta := map[prePushUpdateKey]prePushBranchMeta{prePushUpdateKeyFor(updates[0], "feat/fail-closed", false): {zeroChangeExit: true}}
		if pp := checkPrePushWorkflowState(ctx, repo, repo, &cfgSGOff, "main", false, false, false, meta, updates, GitHookOptions{HomeDir: home, Config: &cfgSGOff, Env: env}); pp == nil || pp.Status != checks.StatusFail {
			t.Errorf("pre-push (sweep_gate=off, zeroChangeExit=true) phase=%s = %+v, want FAIL", ph, pp)
		}
	}

	// (2) S4 with ImplementationLocked=true denies coding, stage, and commit.
	stLockedS4 := &sweepreceipt.BranchWorkflowState{
		Branch:               "feat/fail-closed",
		BaseRef:              "main",
		Phase:                sweepreceipt.WorkflowPhaseS4,
		CommitStatus:         sweepreceipt.CommitStatusUncommitted,
		PlanMode:             sweepreceipt.PlanModeDetailed,
		PlanConfirmed:        true,
		ImplementationLocked: true,
		History:              []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS4, Event: "seed", Timestamp: nowTS}},
	}
	for _, tc := range []struct {
		name   string
		coding bool
		commit bool
		stage  bool
	}{
		{"coding", true, false, false},
		{"commit", false, true, false},
		{"stage", false, false, true},
	} {
		req, _ := evaluateWorkflowStateWithLoaded(repo, "feat/fail-closed", stLockedS4, true, nil, cfg, tc.coding, tc.commit, tc.stage, false)
		if req == nil || req.rule != sweepreceipt.ErrCodeWorkflowImplLocked {
			t.Errorf("locked S4 %s = %+v, want deny/%s", tc.name, req, sweepreceipt.ErrCodeWorkflowImplLocked)
		}
	}

	// (3) checkWorkflowDeliveryGate rejects DELIVERABLE outside S10 and passes on S10.
	for _, ph := range []string{
		sweepreceipt.WorkflowPhaseS0,
		sweepreceipt.WorkflowPhaseS4,
		sweepreceipt.WorkflowPhaseS6,
		sweepreceipt.WorkflowPhaseS8,
		sweepreceipt.WorkflowPhaseS9,
	} {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/fail-closed",
			BaseRef:       "main",
			Phase:         ph,
			CommitStatus:  sweepreceipt.CommitStatusDeliverable,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
			History:       []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: ph, Event: "seed", Timestamp: nowTS}},
		})
		if ok, detail := checkWorkflowDeliveryGate(repo, "feat/fail-closed", "", cfg, gOpts); ok || !strings.Contains(detail, "advance to S10") {
			t.Errorf("checkWorkflowDeliveryGate(phase=%s, DELIVERABLE) = (%v, %q), want fail mentioning advance to S10", ph, ok, detail)
		}
	}
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/fail-closed",
		BaseRef:       "main",
		Phase:         sweepreceipt.WorkflowPhaseS10,
		CommitStatus:  sweepreceipt.CommitStatusDeliverable,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		History:       []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS}},
	})
	if ok, detail := checkWorkflowDeliveryGate(repo, "feat/fail-closed", "", cfg, gOpts); !ok {
		t.Errorf("checkWorkflowDeliveryGate(S10, DELIVERABLE) = (%v, %q), want ok", ok, detail)
	}
}
