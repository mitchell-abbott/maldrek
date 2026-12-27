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
	reqs, adv := checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[1].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || adv != "" {
		t.Fatalf("enforce/enforce direct-merge (missing workflow) = (reqs=%+v, adv=%q), want [direct_merge_unverified, workflow_delivery_blocked/workflow_plan_missing]", reqs, adv)
	}

	cfg.Workflow.SweepGate = "advisory"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || !strings.Contains(adv, "Direct-merge sweep advisory") {
		t.Fatalf("advisory/enforce direct-merge = (reqs=%+v, adv=%q), want workflow_delivery_blocked + sweep advisory", reqs, adv)
	}

	cfg.Workflow.SweepGate = "off"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
	if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || !strings.Contains(reqs[0].reason, sweepreceipt.ErrCodeWorkflowPlanMissing) || adv != "" {
		t.Fatalf("off/enforce direct-merge = (reqs=%+v, adv=%q), want workflow_delivery_blocked/workflow_plan_missing", reqs, adv)
	}

	cfg.Workflow.StateMachine = "off"
	reqs, adv = checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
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
		dec := checkStewardkitAgentAllowOnce(args, repo, repo, home, cfgOff, GuardEventPreToolUse, GuardOptions{HomeDir: home, Config: cfgOff, Env: env})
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
		if dec := checkStewardkitAgentAllowOnce(args, repo, repo, home, cfgOn, GuardEventPreToolUse, GuardOptions{HomeDir: home, Config: cfgOn, Env: env}); dec != nil {
			t.Errorf("allow_agent_allow_once=true args=%v => %+v, want allow (nil)", args, dec)
		}
	}
	for _, args := range [][]string{
		{"hooks", "allow-once", "--action", "workflow-override"},
		{"hooks", "allow-once", "--action=workflow-override"},
		{"hooks", "allow-once", "--action", "lead-edit", "--action=workflow-override"},
	} {
		dec := checkStewardkitAgentAllowOnce(args, repo, repo, home, cfgOn, GuardEventPreToolUse, GuardOptions{HomeDir: home, Config: cfgOn, Env: env})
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
			reqs, _ := checkDirectMergeReceipt(ctx, []parsedShellCmd{sc}, repo, repo, home, cfg, gOpts, false, false)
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
					reqs, adv := checkDirectMergeReceipt(ctx, sc, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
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
			reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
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
			reqs, adv := checkDirectMergeReceipt(ctx, sc, repo, repo, home, cfg, GuardOptions{HomeDir: home, Config: cfg, Env: env}, false, false)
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
				reqs, _ := checkDirectMergeReceipt(ctx, sc, repo, repo, home, cfgEnf, GuardOptions{HomeDir: home, Config: cfgEnf, Env: env}, false, false)
				if len(reqs) != 2 || reqs[0].rule != "direct_merge_unverified" || reqs[1].rule != "workflow_delivery_blocked" {
					t.Fatalf("enforce/enforce ref=%q got %+v, want dual rules", tc.ref, reqs)
				}
				if !strings.Contains(reqs[0].reason, tc.wantSub) || !strings.Contains(reqs[1].reason, tc.wantSub) {
					t.Fatalf("enforce/enforce ref=%q reasons missing %q: %+v", tc.ref, tc.wantSub, reqs)
				}
				reqsAdv, adv := checkDirectMergeReceipt(ctx, sc, repo, repo, home, cfgAdvSweep, GuardOptions{HomeDir: home, Config: cfgAdvSweep, Env: env}, false, false)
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
	reqsBlocked, _ := checkPreToolUseWorkflowGate(nil, nil, true, repo, repo, home, cfg, gOpts, false, false)
	if len(reqsBlocked) != 1 || reqsBlocked[0].rule != sweepreceipt.ErrCodeWorkflowImplLocked {
		t.Fatalf("repo-write cmd without paths in S3 = %+v, want workflow_impl_locked", reqsBlocked)
	}
	reqsExempt, _ := checkPreToolUseWorkflowGate([]string{"docs/findings.md"}, nil, true, repo, repo, home, cfg, gOpts, false, false)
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
			reqs, _ := checkPreToolUseWorkflowGate(tc.inside, tc.cmds, tc.hasRepoWr, repo, repo, home, cfg, gOpts, false, false)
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
		reqs, _ := checkPreToolUseWorkflowGate([]string{"internal/app.go"}, nil, false, repo, repo, home, cfg, gOpts, false, false)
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
		reqsOpen, _ := checkPreToolUseWorkflowGate([]string{"internal/app.go"}, nil, false, repo, repo, home, cfg, gOpts, false, false)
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
		meta := map[string]prePushBranchMeta{
			strings.ToLower(headSHA): {nonExemptTreeHash: liveTree},
			strings.Repeat("f", 40):  {nonExemptTreeHash: liveTree},
		}

		// Cancelled context fails closed immediately on commit timestamp lookup.
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		updates := []prePushUpdate{{
			LocalRef:  "refs/heads/feat/r5b",
			LocalSHA:  headSHA,
			RemoteRef: "refs/heads/feat/r5b",
			RemoteSHA: strings.Repeat("0", 40),
		}}
		resCancel := checkPrePushWorkflowState(cancelCtx, repo, repo, cfg, false, false, meta, updates, hOpts)
		if resCancel == nil || resCancel.Status != checks.StatusFail || !strings.Contains(resCancel.Detail, "unable to verify commit timestamp") {
			t.Fatalf("pre-push cancelled ctx = %+v, want fail/unable to verify commit timestamp", resCancel)
		}

		// Unresolvable commit SHA fails closed for clean in_loop task Defense #9.
		badUpdates := []prePushUpdate{{
			LocalRef:  "refs/heads/feat/r5b",
			LocalSHA:  strings.Repeat("f", 40),
			RemoteRef: "refs/heads/feat/r5b",
			RemoteSHA: strings.Repeat("0", 40),
		}}
		resUnres := checkPrePushWorkflowState(ctx, repo, repo, cfg, false, false, meta, badUpdates, hOpts)
		if resUnres == nil || resUnres.Status != checks.StatusFail || !strings.Contains(resUnres.Detail, "unable to verify commit timestamp") {
			t.Fatalf("pre-push unresolvable commit SHA = %+v, want fail/unable to verify commit timestamp", resUnres)
		}
	})
}

func TestGuardConfirmStopLatchCaseSensitiveLinux(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()
	lowerRepo := filepath.Join(base, "repo")
	upperRepo := filepath.Join(base, "REPO")
	if err := os.MkdirAll(lowerRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(upperRepo, 0o755); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	env := map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
	}

	// Write valid config with plan_confirmation = "always" on disk at lowerRepo.
	// On case-insensitive host FS (macOS APFS), lowerRepo and upperRepo share the
	// same inode, so we pass a synthetic cfgOff with Platform: "linux" and target
	// the differently-cased path so the OLD strings.EqualFold shortcut would have
	// reused cfgOff and allowed, whereas the fixed case-sensitive check reloads
	// from disk and fails closed with workflow_plan_confirm_pending.
	alwaysTOML := `
[stewardkit]
profile = "strict"
[stewardkit.workflow]
plan_confirmation = "always"
`
	writeTestFile(t, filepath.Join(lowerRepo, ".stewardkit.toml"), alwaysTOML, 0o644)
	writeTestFile(t, filepath.Join(lowerRepo, ".git", "HEAD"), "ref: refs/heads/feat/linux-case\n", 0o644)

	cfgOff, err := config.Load(ctx, lowerRepo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatalf("config.Load(lowerRepo): %v", err)
	}
	cfgOff.Workflow.PlanConfirmation = "off"

	branchKey, err := sweepreceipt.SpecBranchKey("feat/linux-case")
	if err != nil {
		t.Fatalf("SpecBranchKey: %v", err)
	}
	extDir, err := config.ExternalStateDir(lowerRepo, config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	wfPath := filepath.Join(extDir, "workflow", branchKey+".json")
	if err := os.MkdirAll(filepath.Dir(wfPath), 0o755); err != nil {
		t.Fatal(err)
	}
	wfBytes, err := json.Marshal(sweepreceipt.BranchWorkflowState{
		SchemaVersion:      sweepreceipt.WorkflowSchemaVersion,
		Branch:             "feat/linux-case",
		BaseRef:            "main",
		Phase:              sweepreceipt.WorkflowPhaseS2,
		PlanConfirmPending: true,
		PlanSHA256:         strings.Repeat("a", 64),
		UpdatedAt:          time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, wfPath, string(wfBytes), 0o644)

	dec := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", lowerRepo, "--branch", "feat/linux-case"}},
		},
		upperRepo,
		lowerRepo,
		home,
		false,
		cfgOff,
		GuardEventPreToolUse,
		HookFormatCursor,
		GuardOptions{
			Event:    GuardEventPreToolUse,
			HomeDir:  home,
			Env:      env,
			Platform: "linux",
		},
	)
	if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Errorf("Linux case-sensitive confirm = (%+v), want deny/workflow_plan_confirm_pending", dec)
	}
}

func TestGuardWorkflowGlobalSubdirHomeAndLastWinsBranch(t *testing.T) {
	t.Run("global_subdir_normalized_to_git_root", func(t *testing.T) {
		repo := initWorkflowGitRepo(t, "feat/global-subdir")
		subDir := filepath.Join(repo, "pkg", "nested")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		home := t.TempDir()
		env := map[string]string{"HOME": home}
		cfgGlobal, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		cfgGlobal.Mode = config.ModeGlobal
		cfgGlobal.Workflow = config.DefaultWorkflowConfigForProfile("strict")
		gOpts := GuardOptions{HomeDir: home, Config: cfgGlobal, Env: env}

		// Write strict user config so Stop-latch reloads strict policy in Global Mode.
		userCfgPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, userCfgPath, "[stewardkit]\nprofile = \"strict\"\n", 0o600)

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
	})

	t.Run("home_flag_override_and_isolation", func(t *testing.T) {
		repo := initWorkflowGitRepo(t, "feat/home-override")
		ambientHome := t.TempDir()
		altHome := t.TempDir()
		ambientEnv := map[string]string{
			"HOME":            ambientHome,
			"XDG_CONFIG_HOME": filepath.Join(ambientHome, ".config"),
			"XDG_STATE_HOME":  filepath.Join(ambientHome, ".local", "state"),
		}

		// Ambient home is light (plan_confirmation=off); altHome is strict (always).
		ambientUserCfg, err := config.UserConfigPath(config.ResolveOptions{HomeDir: ambientHome, Env: ambientEnv})
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, ambientUserCfg, "[stewardkit]\nprofile = \"light\"\n", 0o600)
		altUserCfg, err := config.UserConfigPath(config.ResolveOptions{HomeDir: altHome, Env: map[string]string{"HOME": altHome}})
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, altUserCfg, "[stewardkit]\nprofile = \"strict\"\n", 0o600)

		t0 := time.Date(2026, 12, 27, 7, 0, 0, 0, time.UTC)
		seedWorkflowState(t, repo, altHome, &sweepreceipt.BranchWorkflowState{
			Branch:             "feat/home-override",
			Phase:              sweepreceipt.WorkflowPhaseS1,
			CommitStatus:       sweepreceipt.CommitStatusUncommitted,
			PlanMode:           sweepreceipt.PlanModeDetailed,
			PlanSHA256:         "altsha",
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

		cfgLight := makeWorkflowTestConfig("light")
		cfgLight.Mode = config.ModeGlobal
		gOpts := GuardOptions{HomeDir: ambientHome, Config: cfgLight, Env: ambientEnv, Now: func() time.Time { return t0.Add(time.Second) }}

		// --home altHome blocks same-turn confirm despite ambient XDG_* pointing at ambientHome.
		dec := checkWorkflowConfirmStopLatch(
			[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--home", altHome, "--owner-approved"}}},
			repo, repo, ambientHome, false, cfgLight, GuardEventPreToolUse, HookFormatCursor, gOpts,
		)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
			t.Fatalf("--home altHome confirm before Stop = %+v, want deny/workflow_plan_confirm_pending", dec)
		}

		// Invalid / NUL --home fails closed.
		decNul := checkWorkflowConfirmStopLatch(
			[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--home", altHome + "\x00bad", "--owner-approved"}}},
			repo, repo, ambientHome, false, cfgLight, GuardEventPreToolUse, HookFormatCursor, gOpts,
		)
		if decNul == nil || decNul.Decision != GuardDecisionDeny || decNul.Rule != "workflow_plan_confirm_pending" {
			t.Fatalf("NUL --home confirm = %+v, want deny/workflow_plan_confirm_pending", decNul)
		}

		// After Stop marker is written under altHome, --home altHome succeeds.
		altStrict := makeWorkflowTestConfig("strict")
		altStrict.Mode = config.ModeGlobal
		syncWorkflowPlanConfirmStopLatch(repo, altStrict, GuardOptions{
			HomeDir: altHome,
			Config:  altStrict,
			Env:     map[string]string{"HOME": altHome},
			Now:     func() time.Time { return t0.Add(2 * time.Second) },
		}, HookFormatCursor, true)
		decAfter := checkWorkflowConfirmStopLatch(
			[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--home", altHome, "--owner-approved"}}},
			repo, repo, ambientHome, false, cfgLight, GuardEventPreToolUse, HookFormatCursor, gOpts,
		)
		if decAfter != nil {
			t.Fatalf("--home altHome confirm after Stop = %+v, want allow (nil)", decAfter)
		}
	})

	t.Run("extract_branch_flag_cobra_last_wins", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{"space_last_wins", []string{"workflow", "confirm", "--branch", "feat/clean", "--branch", "feat/pending"}, "feat/pending"},
			{"equals_last_wins", []string{"workflow", "confirm", "--branch=feat/clean", "--branch=feat/pending"}, "feat/pending"},
			{"ignore_after_double_dash", []string{"workflow", "confirm", "--branch", "feat/pending", "--", "--branch", "feat/clean"}, "feat/pending"},
			{"ignore_after_reason", []string{"workflow", "confirm", "--branch", "feat/pending", "--reason", "--branch feat/clean"}, "feat/pending"},
			{"ignore_separate_reason_token", []string{"workflow", "confirm", "--reason", "--branch", "--branch", "feat/pending"}, "feat/pending"},
		} {
			if got := extractStewardkitBranchFlag(tc.args); got != tc.want {
				t.Errorf("%s: extractStewardkitBranchFlag(%v) = %q, want %q", tc.name, tc.args, got, tc.want)
			}
		}
	})
}

func TestGuardAgentAllowOnceTargetRepoHomeAndChdir(t *testing.T) {
	ctx := context.Background()
	lightRepo := initWorkflowGitRepo(t, "feat/allow-light")
	lightUserRepo := initWorkflowGitRepo(t, "feat/allow-light-user")
	strictRepo := initWorkflowGitRepo(t, "feat/allow-strict")
	brokenRepo := initWorkflowGitRepo(t, "feat/allow-broken")
	excludedRepo := initWorkflowGitRepo(t, "feat/allow-excluded")
	home := t.TempDir()
	strictHome := t.TempDir()
	env := map[string]string{"HOME": home}

	writeTestFile(t, filepath.Join(lightRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"light\"\n", 0o644)
	writeTestFile(t, filepath.Join(lightRepo, config.LocalConfigFilename), "[stewardkit.hygiene]\nallow_agent_allow_once = true\n", 0o644)
	writeTestFile(t, filepath.Join(lightUserRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"light\"\n", 0o644)
	writeTestFile(t, filepath.Join(strictRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)
	writeTestFile(t, filepath.Join(brokenRepo, config.ConfigFilename), "[stewardkit\nbroken = ", 0o644)
	strictUserCfg, err := config.UserConfigPath(config.ResolveOptions{HomeDir: strictHome, Env: map[string]string{"HOME": strictHome}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, strictUserCfg, "[stewardkit]\nprofile = \"strict\"\n[stewardkit.hygiene]\nallow_agent_allow_once = false\n", 0o600)

	cfgLight, err := config.Load(ctx, lightRepo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load(lightRepo): %v", err)
	}
	cfgLight.Hygiene.AllowAgentAllowOnce = true
	cfgExcluded := makeWorkflowTestConfig("light")
	cfgExcluded.Mode = config.ModeExcluded
	cfgExcluded.Hygiene.AllowAgentAllowOnce = true
	optsLight := GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatClaude, HomeDir: home, Config: cfgLight, Env: env}

	// (a) From light CWD (allow_agent_allow_once=true), targeting strict repo/home denies.
	for _, tc := range []struct {
		name string
		root string
		args []string
	}{
		{"flag_repo", lightRepo, []string{"hooks", "allow-once", "--repo", strictRepo, "--action", "git-mutate", "--reason", "x"}},
		{"positional_repo", lightRepo, []string{"hooks", "allow-once", strictRepo, "--action", "git-mutate", "--reason", "x"}},
		{"strict_home", lightUserRepo, []string{"hooks", "allow-once", "--home", strictHome, "--action", "git-mutate", "--reason", "x"}},
	} {
		dec := checkStewardkitAgentAllowOnce(tc.args, tc.root, tc.root, home, cfgLight, GuardEventPreToolUse, optsLight)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "agent_allow_once_blocked" {
			t.Errorf("%s: got %+v, want deny/agent_allow_once_blocked", tc.name, dec)
		}
	}

	// (b) --action workflow-override is denied unconditionally even for ModeExcluded or missing config targets.
	for _, tc := range []struct {
		name string
		root string
		cfg  *config.Config
	}{
		{"mode_excluded", excludedRepo, cfgExcluded},
		{"nil_cfg", "", nil},
	} {
		dec := checkStewardkitAgentAllowOnce(
			[]string{"hooks", "allow-once", "--action", "workflow-override", "--reason", "x"},
			tc.root, tc.root, home, tc.cfg, GuardEventPreToolUse, optsLight,
		)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "agent_allow_once_blocked" {
			t.Errorf("workflow-override %s: got %+v, want deny/agent_allow_once_blocked", tc.name, dec)
		}
	}

	// (c) Unresolvable --home or broken target .stewardkit.toml fails closed.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"nul_home", []string{"hooks", "allow-once", "--home", strictHome + "\x00bad", "--action", "git-mutate", "--reason", "x"}},
		{"broken_target_toml", []string{"hooks", "allow-once", "--repo", brokenRepo, "--action", "git-mutate", "--reason", "x"}},
	} {
		dec := checkStewardkitAgentAllowOnce(tc.args, lightRepo, lightRepo, home, cfgLight, GuardEventPreToolUse, optsLight)
		if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "agent_allow_once_blocked" {
			t.Errorf("%s: got %+v, want deny/agent_allow_once_blocked", tc.name, dec)
		}
	}

	// (d) EvaluateGuard: cd + allow-once denies with shell_parse_limit (non-bypassable by --action all); --help allowed.
	if _, err := sweepreceipt.GrantAllowOnce(ctx, lightRepo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionAll,
		Reason:  "owner grant all",
		HomeDir: home,
		Config:  cfgLight,
		Env:     env,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(all): %v", err)
	}
	cdAllowOnceRaw, _ := json.Marshal(GuardInput{
		ToolName:  "Bash",
		Cwd:       lightRepo,
		AgentType: "backend",
		ToolInput: map[string]any{"command": "cd " + shellQuotePath(strictRepo) + " && stewardkit hooks allow-once --action git-mutate --reason x"},
	})
	decChdir, err := EvaluateGuard(ctx, lightRepo, cdAllowOnceRaw, optsLight)
	if err != nil {
		t.Fatalf("EvaluateGuard cd allow-once: %v", err)
	}
	if decChdir.Decision != GuardDecisionDeny || decChdir.Rule != "shell_parse_limit" || decChdir.AllowOnceConsumed {
		t.Fatalf("cd + allow-once = (%q, %q, consumed=%v), want deny/shell_parse_limit/unconsumed", decChdir.Decision, decChdir.Rule, decChdir.AllowOnceConsumed)
	}

	cdHelpRaw, _ := json.Marshal(GuardInput{
		ToolName:  "Bash",
		Cwd:       lightRepo,
		AgentType: "backend",
		ToolInput: map[string]any{"command": "cd " + shellQuotePath(strictRepo) + " && stewardkit hooks allow-once --help"},
	})
	decHelp, err := EvaluateGuard(ctx, lightRepo, cdHelpRaw, optsLight)
	if err != nil {
		t.Fatalf("EvaluateGuard cd allow-once --help: %v", err)
	}
	if decHelp.Decision != GuardDecisionAllow {
		t.Fatalf("cd + allow-once --help = (%q, %q, %q), want allow", decHelp.Decision, decHelp.Rule, decHelp.Reason)
	}
}

func TestGuardGitCTargetResolutionAndWorkflowChdir(t *testing.T) {
	ctx := context.Background()
	runGitIn := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git -C %s %v failed: %v\n%s", dir, args, err, out)
		}
	}

	home := t.TempDir()
	env := map[string]string{"HOME": home}

	// Main repo on main + linked worktrees feat/s4 and feat/s1 + deliverable branch feat/clean.
	mainWT := initWorkflowGitRepo(t, "main")
	writeTestFile(t, filepath.Join(mainWT, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)
	runGitIn(mainWT, "add", config.ConfigFilename)
	runGitIn(mainWT, "commit", "-m", "chore: add strict config")

	// Create unswept and deliverable branches.
	runGitIn(mainWT, "checkout", "-b", "feat/unswept")
	writeTestFile(t, filepath.Join(mainWT, "unswept.go"), "package u\n", 0o644)
	runGitIn(mainWT, "add", "unswept.go")
	runGitIn(mainWT, "commit", "-m", "feat: unswept")
	runGitIn(mainWT, "checkout", "main")

	runGitIn(mainWT, "checkout", "-b", "feat/clean")
	writeTestFile(t, filepath.Join(mainWT, "clean.go"), "package c\n", 0o644)
	runGitIn(mainWT, "add", "clean.go")
	runGitIn(mainWT, "commit", "-m", "feat: clean")
	runGitIn(mainWT, "checkout", "main")

	wtBase := t.TempDir()
	wtS4 := filepath.Join(wtBase, "wt-s4")
	wtS1 := filepath.Join(wtBase, "wt-s1")
	runGitIn(mainWT, "worktree", "add", "-b", "feat/s4", wtS4, "main")
	runGitIn(mainWT, "worktree", "add", "-b", "feat/s1", wtS1, "main")

	// Seed workflow states: feat/s4 unlocked S4, feat/s1 in S1 unconfirmed, feat/clean S10 deliverable.
	seedWorkflowState(t, mainWT, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/s4",
		Phase:         sweepreceipt.WorkflowPhaseS4,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
	})
	seedWorkflowState(t, mainWT, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/s1",
		Phase:         sweepreceipt.WorkflowPhaseS1,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: false,
	})
	seedWorkflowState(t, mainWT, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/clean",
		Phase:         sweepreceipt.WorkflowPhaseS10,
		CommitStatus:  sweepreceipt.CommitStatusDeliverable,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
	})

	// Secondary light repo (different store), non-git global dir, and broken-config repo.
	lightRepo := initWorkflowGitRepo(t, "feat/light")
	writeTestFile(t, filepath.Join(lightRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"light\"\n", 0o644)
	nonGitDir := t.TempDir()
	brokenRepo := initWorkflowGitRepo(t, "feat/broken")
	writeTestFile(t, filepath.Join(brokenRepo, config.ConfigFilename), "[stewardkit\nbroken = ", 0o644)

	cfgStrict := makeWorkflowTestConfig("strict")
	cfgStrict.Specialists.ArchitectHandoff = "off"
	cfgStrict.RequireSpecialistSkills = false
	cfgStrict.Specialists.ModelFloorEnforcement = "off"
	cfgStrict.Specialists.RequireExplicitModel = "off"
	cfgStrict.Specialists.CoordinatorAckPause = "off"

	cfgLight := makeWorkflowTestConfig("light")
	cfgGlobal := makeWorkflowTestConfig("strict")
	cfgGlobal.Mode = config.ModeGlobal
	cfgGlobal.Workflow.StateMachine = "off"
	cfgGlobal.Workflow.SweepGate = "off"

	evalBash := func(cwd string, cfg *config.Config, agentType, cmd string) *GuardDecision {
		t.Helper()
		raw, _ := json.Marshal(GuardInput{
			ToolName:  "Bash",
			Cwd:       cwd,
			AgentType: agentType,
			ToolInput: map[string]any{"command": cmd},
		})
		dec, err := EvaluateGuard(ctx, cwd, raw, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  HookFormatClaude,
			HomeDir: home,
			Config:  cfg,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("EvaluateGuard(%q in %s): %v", cmd, cwd, err)
		}
		return dec
	}

	// (a) Direct-merge via git -C mainWT merge feat/unswept blocked from linked worktree & nonGitGlobal.
	for _, tc := range []struct {
		name string
		cwd  string
		cfg  *config.Config
	}{
		{"from_linked_worktree", wtS4, cfgStrict},
		{"from_non_git_global", nonGitDir, cfgGlobal},
	} {
		dec := evalBash(tc.cwd, tc.cfg, "git-workflow", "git -C "+shellQuotePath(mainWT)+" merge feat/unswept")
		if dec.Decision != GuardDecisionDeny || (dec.Rule != "direct_merge_unverified" && dec.Rule != "workflow_delivery_blocked") {
			t.Errorf("direct-merge unswept %s = (%q, %q, %q), want deny/direct_merge_unverified|workflow_delivery_blocked", tc.name, dec.Decision, dec.Rule, dec.Reason)
		}
	}
	// Clean deliverable branch passes when target repo sets sweep_gate = "off" (isolates workflow delivery gate).
	cleanMergeRepo := initWorkflowGitRepo(t, "main")
	writeTestFile(t, filepath.Join(cleanMergeRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n[stewardkit.workflow]\nsweep_gate = \"off\"\nstate_machine = \"enforce\"\n", 0o644)
	runGitIn(cleanMergeRepo, "add", config.ConfigFilename)
	runGitIn(cleanMergeRepo, "commit", "-m", "chore: strict workflow sweep_gate off")
	runGitIn(cleanMergeRepo, "checkout", "-b", "feat/clean")
	writeTestFile(t, filepath.Join(cleanMergeRepo, "ok.go"), "package ok\n", 0o644)
	runGitIn(cleanMergeRepo, "add", "ok.go")
	runGitIn(cleanMergeRepo, "commit", "-m", "feat: ok")
	runGitIn(cleanMergeRepo, "checkout", "main")
	seedWorkflowState(t, cleanMergeRepo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/clean",
		Phase:         sweepreceipt.WorkflowPhaseS10,
		CommitStatus:  sweepreceipt.CommitStatusDeliverable,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
	})
	if dec := evalBash(nonGitDir, cfgGlobal, "git-workflow", "git -C "+shellQuotePath(cleanMergeRepo)+" merge feat/clean"); dec.Decision != GuardDecisionAllow {
		t.Fatalf("clean deliverable git -C merge = (%q, %q, %q), want allow", dec.Decision, dec.Rule, dec.Reason)
	}

	// (b) git -C <S1Worktree> commit/rm/mv/reset blocked from S4 worktree, light CWD, and nonGitGlobal.
	for _, mutCmd := range []string{"commit -m x", "rm unswept.go", "mv a b", "reset --hard HEAD"} {
		for _, tc := range []struct {
			name string
			cwd  string
			cfg  *config.Config
		}{
			{"from_s4", wtS4, cfgStrict},
			{"from_light", lightRepo, cfgLight},
			{"from_non_git", nonGitDir, cfgGlobal},
		} {
			dec := evalBash(tc.cwd, tc.cfg, "git-workflow", "git -C "+shellQuotePath(wtS1)+" "+mutCmd)
			if dec.Decision != GuardDecisionDeny || dec.Rule != sweepreceipt.ErrCodeWorkflowTransitionDenied {
				t.Errorf("%s %s = (%q, %q, %q), want deny/%s", mutCmd, tc.name, dec.Decision, dec.Rule, dec.Reason, sweepreceipt.ErrCodeWorkflowTransitionDenied)
			}
		}
	}

	// Linked-worktree workflow-override token succeeds (sameStore=true).
	if _, err := sweepreceipt.GrantAllowOnce(ctx, wtS4, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionWorkflowOverride,
		Reason:  "owner linked worktree override",
		HomeDir: home,
		Config:  cfgStrict,
		Env:     env,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(wtS4): %v", err)
	}
	if dec := evalBash(wtS4, cfgStrict, "git-workflow", "git -C "+shellQuotePath(wtS1)+" commit -m x"); dec.Decision != GuardDecisionAllow || !dec.AllowOnceConsumed {
		t.Fatalf("linked-worktree workflow-override = (%q, %q, consumed=%v), want allow+consumed", dec.Decision, dec.Rule, dec.AllowOnceConsumed)
	}

	// Cross-repo CWD tokens (both git-mutate and workflow-override) CANNOT bypass git -C <otherRepo>.
	otherRepo := initWorkflowGitRepo(t, "feat/other")
	writeTestFile(t, filepath.Join(otherRepo, config.ConfigFilename), "[stewardkit]\nprofile = \"strict\"\n", 0o644)
	seedWorkflowState(t, otherRepo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/other",
		Phase:         sweepreceipt.WorkflowPhaseS1,
		CommitStatus:  sweepreceipt.CommitStatusUncommitted,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: false,
	})
	if _, err := sweepreceipt.GrantAllowOnce(ctx, lightRepo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionWorkflowOverride,
		Reason:  "cwd token must not bypass cross-repo",
		HomeDir: home,
		Config:  cfgLight,
		Env:     env,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(lightRepo workflow-override): %v", err)
	}
	decCross := evalBash(lightRepo, cfgLight, "git-workflow", "git -C "+shellQuotePath(otherRepo)+" commit -m x")
	if decCross.Decision != GuardDecisionDeny || decCross.Rule != sweepreceipt.ErrCodeWorkflowTransitionDenied || decCross.AllowOnceConsumed {
		t.Fatalf("cross-repo git -C commit with CWD token = (%q, %q, consumed=%v, reason=%q), want deny/unconsumed", decCross.Decision, decCross.Rule, decCross.AllowOnceConsumed, decCross.Reason)
	}
	if !strings.Contains(decCross.Reason, "cross-repo") {
		t.Fatalf("cross-repo deny reason missing guidance: %q", decCross.Reason)
	}

	// (c) Nonexistent or broken-config git -C target fails closed.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	for _, tc := range []struct {
		name string
		cmd  string
		want string
	}{
		{"nonexistent_commit", "git -C " + shellQuotePath(missingDir) + " commit -m x", sweepreceipt.ErrCodeWorkflowPlanMissing},
		{"broken_cfg_commit", "git -C " + shellQuotePath(brokenRepo) + " commit -m x", sweepreceipt.ErrCodeWorkflowPlanMissing},
		{"nonexistent_merge", "git -C " + shellQuotePath(missingDir) + " merge feat/x", "direct_merge_unverified"},
		{"broken_cfg_merge", "git -C " + shellQuotePath(brokenRepo) + " merge feat/x", "direct_merge_unverified"},
	} {
		dec := evalBash(wtS4, cfgStrict, "git-workflow", tc.cmd)
		if dec.Decision != GuardDecisionDeny || dec.Rule != tc.want {
			t.Errorf("%s = (%q, %q, %q), want deny/%s", tc.name, dec.Decision, dec.Rule, dec.Reason, tc.want)
		}
	}

	// (d) cd + mutating git / gh pr delivery denies with shell_parse_limit (pre-allow-once).
	for _, cmd := range []string{
		"cd " + shellQuotePath(mainWT) + " && git commit -m x",
		"cd " + shellQuotePath(mainWT) + " && git merge feat/x",
		"cd " + shellQuotePath(mainWT) + " && git switch main",
		"cd " + shellQuotePath(mainWT) + " && gh pr create --base main",
		"cd " + shellQuotePath(mainWT) + " && gh pr merge 1",
	} {
		dec := evalBash(wtS4, cfgStrict, "git-workflow", cmd)
		if dec.Decision != GuardDecisionDeny || dec.Rule != "shell_parse_limit" {
			t.Errorf("hasChdir deny %q = (%q, %q, %q), want deny/shell_parse_limit", cmd, dec.Decision, dec.Rule, dec.Reason)
		}
	}

	// (e) Read-only / abort commands with cd remain allowed.
	for _, cmd := range []string{
		"cd subdir && git status",
		"cd subdir && git merge --abort",
		"cd subdir && gh pr view 1",
		"cd subdir && go test ./...",
	} {
		dec := evalBash(wtS4, cfgStrict, "git-workflow", cmd)
		if dec.Decision != GuardDecisionAllow {
			t.Errorf("hasChdir allow %q = (%q, %q, %q), want allow", cmd, dec.Decision, dec.Rule, dec.Reason)
		}
	}
}
