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
	runGit("config", "user.name", "StewardKit Test")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "commit.gpgsign", "false")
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

	// Pre-push: stale/empty BoundTreeHash fails closed.
	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))
	liveTree := "treehash-live-def9"
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:        "feat/hookless",
		Phase:         sweepreceipt.WorkflowPhaseS10,
		CommitStatus:  sweepreceipt.CommitStatusDeliverable,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:     "audit",
			Title:  "Audit",
			Slot:   sweepreceipt.TaskSlotInLoop,
			Status: sweepreceipt.TaskStatusClean,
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
	meta := map[string]prePushBranchMeta{strings.ToLower(headSHA): {nonExemptTreeHash: liveTree}}
	pushRes := checkPrePushWorkflowState(repo, cfg, "main", "main", false, false, false, meta, updates, opts)
	if pushRes == nil || pushRes.Status != checks.StatusFail || !strings.Contains(pushRes.Detail, "bound_tree_hash") {
		t.Fatalf("pre-push missing bound_tree_hash = %+v, want fail/bound_tree_hash", pushRes)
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

	// Pre-push resolves LocalRef before RemoteRef and fails closed on empty BoundTreeHash
	// and empty BoundNonExemptTreeHash (tree-hash-only in_loop checks).
	shaOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(shaOut))
	liveTree := "treehash-live-123"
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
	pushRes := checkPrePushWorkflowState(repo, cfg, "main", "main", false, false, false, meta, updates, opts)
	if pushRes == nil || pushRes.Status != checks.StatusFail {
		t.Fatalf("pre-push empty bounds = %+v, want fail", pushRes)
	}
	if !strings.Contains(pushRes.Detail, "feat/k3-local") ||
		!strings.Contains(pushRes.Detail, "bound_tree_hash") ||
		!strings.Contains(pushRes.Detail, "bound_non_exempt_tree_hash") {
		t.Fatalf("pre-push detail missing expected local-ref / empty-bound diagnostics: %s", pushRes.Detail)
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
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{
			{From: sweepreceipt.WorkflowPhaseS0, To: sweepreceipt.WorkflowPhaseS10, Event: "seed", Timestamp: nowTS},
		},
	})
	pushResOK := checkPrePushWorkflowState(repo, cfg, "main", "main", false, false, false, meta, append(updates, updates[0]), opts)
	if pushResOK == nil || pushResOK.Status != checks.StatusPass {
		t.Fatalf("pre-push valid bounds = %+v, want pass", pushResOK)
	}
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

	// K8: chained multi-command confirm fails closed within active workspace.
	// Chained confirm where the first command targets an unrelated branch without pending confirm
	// and the second targets the pending branch proves there is no early break.
	decChained := checkWorkflowConfirmStopLatch(
		[]parsedShellCmd{
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", "--branch", "feat/clean-other", "--owner-approved"}},
			{bin: "stewardkit", rawArgs: []string{"workflow", "confirm", repo, "--owner-approved"}},
		},
		repo, cfg, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if decChained == nil || decChained.Decision != GuardDecisionDeny || decChained.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("chained workflow confirm = %+v, want deny/workflow_plan_confirm_pending", decChained)
	}
}

func TestHooksCommitMsgFixVerifyModeSovereignty(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/fix-verify-sov")
	home := t.TempDir()
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	writeTestFile(t, msgFile, "fix: sovereign fix verify\n", 0o644)
	env := map[string]string{
		"HOME":                          home,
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
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfgSMOff, GuardOptions{HomeDir: home, Config: cfgSMOff, Env: env}); len(wfProbs) != 0 || len(sweepProbs) != 0 {
			t.Fatalf("state_machine=off delivery gate = (wf=%v, sweep=%v), want (nil, nil)", wfProbs, sweepProbs)
		}

		// Stale/empty BoundNonExemptTreeHash fails closed in sweepProblems when sweep_gate != off.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: staleTree,
		})
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfg, gOpts); len(wfProbs) != 0 || !strings.Contains(strings.Join(sweepProbs, "; "), "bound_non_exempt_tree_hash") {
			t.Fatalf("stale BoundNonExemptTreeHash delivery gate = (wf=%v, sweep=%v), want sweep fail", wfProbs, sweepProbs)
		}

		// Non-clean pre_loop task fails closed in wfProblems.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "pre1", Title: "Pre", Slot: sweepreceipt.TaskSlotPreLoop, Status: sweepreceipt.TaskStatusPending}},
		})
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), "pre_loop task") {
			t.Fatalf("pending pre_loop delivery gate = (wf=%v, sweep=%v), want wf fail", wfProbs, sweepProbs)
		}

		// Non-clean in_loop task fails closed in wfProblems.
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/r3b-wf",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusPending, BoundTreeHash: liveTree}},
		})
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), "in_loop task") {
			t.Fatalf("pending in_loop delivery gate = (wf=%v, sweep=%v), want wf fail", wfProbs, sweepProbs)
		}

		// Non-clean post_loop task fails closed in wfProblems.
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
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), "post_loop task") {
			t.Fatalf("pending post_loop delivery gate = (wf=%v, sweep=%v), want wf fail", wfProbs, sweepProbs)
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
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/r3b-wf", liveTree, false, cfg, gOpts); len(wfProbs) != 0 || len(sweepProbs) != 0 {
			t.Fatalf("clean delivery gate = (wf=%v, sweep=%v), want (nil, nil)", wfProbs, sweepProbs)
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
		shaKey := strings.ToLower(headSHA)
		metaLive := map[string]prePushBranchMeta{shaKey: {nonExemptTreeHash: liveTree}}
		metaZero := map[string]prePushBranchMeta{shaKey: {zeroChangeExit: true}}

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
		if res := checkPrePushWorkflowState(repo, cfgSMOff, "main", "main", false, false, false, metaLive, updates, GitHookOptions{HomeDir: home, Config: cfgSMOff, Env: env}); res != nil {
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
				meta  map[string]prePushBranchMeta
				opts  GitHookOptions
			}{
				{"sweep_gate_off", metaLive, optsSGOff},
				{"zero_change_exit", metaZero, hOpts},
			} {
				res := checkPrePushWorkflowState(repo, m.opts.Config, "main", "main", false, false, false, m.meta, updates, m.opts)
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
			if res := checkPrePushWorkflowState(repo, cfgSGOff, "main", "main", false, false, false, metaLive, updates, optsSGOff); res == nil || res.Status != checks.StatusPass {
				t.Errorf("ready %s sweep_gate=off = %+v, want pass", ph, res)
			}
			if res := checkPrePushWorkflowState(repo, cfg, "main", "main", false, false, false, metaZero, updates, hOpts); res == nil || res.Status != checks.StatusPass {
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
		resWarn := checkPrePushWorkflowState(repo, cfgAdvEnf, "main", "main", false, false, false, metaLive, updates, optsAdvEnf)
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
		resFail := checkPrePushWorkflowState(repo, cfgAdvEnf, "main", "main", false, false, false, metaLive, updates, optsAdvEnf)
		if resFail == nil || resFail.Status != checks.StatusFail || !strings.Contains(resFail.Detail, "UNCOMMITTED") {
			t.Errorf("advisory+enforce part (a)+(b) = %+v, want fail/UNCOMMITTED", resFail)
		}
	})
}

func TestGuardDeliveryGateMissingWorkflowAndRunGitFailClosed(t *testing.T) {
	repo := initWorkflowGitRepo(t, "feat/r5b")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	gOpts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

	t.Run("detached_head_and_missing_workflow_fail_closed", func(t *testing.T) {
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "HEAD", "", false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), sweepreceipt.ErrCodeWorkflowDetachedHead) {
			t.Fatalf("checkWorkflowDeliveryGate(HEAD) = (wf=%v, sweep=%v), want workflow_detached_head", wfProbs, sweepProbs)
		}
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/uninit-alias", "", false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), sweepreceipt.ErrCodeWorkflowPlanMissing) {
			t.Fatalf("checkWorkflowDeliveryGate(uninit) = (wf=%v, sweep=%v), want workflow_plan_missing", wfProbs, sweepProbs)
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
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(detachedRepo, "", "", false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), sweepreceipt.ErrCodeWorkflowDetachedHead) {
			t.Fatalf("checkWorkflowDeliveryGate(detached repo) = (wf=%v, sweep=%v), want workflow_detached_head", wfProbs, sweepProbs)
		}

		// state_machine=off preserves U2 early return.
		cfgOff := makeWorkflowTestConfig("strict")
		cfgOff.Workflow.StateMachine = "off"
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(detachedRepo, "", "", false, cfgOff, GuardOptions{HomeDir: home, Config: cfgOff, Env: env}); len(wfProbs) != 0 || len(sweepProbs) != 0 {
			t.Fatalf("checkWorkflowDeliveryGate(state_machine=off) = (wf=%v, sweep=%v), want (nil, nil)", wfProbs, sweepProbs)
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
		subDir, cfgGlobal, GuardEventPreToolUse, HookFormatCursor, gOpts,
	)
	if dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("confirm from Global Mode subdir = %+v, want deny/workflow_plan_confirm_pending", dec)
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

			// Site 3 positive: refs/heads/main:refs/heads/main skips workflow state lookup.
			wfPass := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts)
			if wfPass == nil || wfPass.Status != checks.StatusPass || !strings.Contains(wfPass.Detail, "default branch push") {
				t.Fatalf("Site 3 refs/heads/main on %s = %+v, want PASS/default branch push", defBranch, wfPass)
			}

			// Site 3 negative controls: feat/unswept:main, HEAD:HEAD, raw SHA:main, explicitBaseSet=true.
			runGit("branch", "feat/unswept", headSHA)
			if wf := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/feat/unswept", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, "feat/unswept") {
				t.Fatalf("Site 3 feat/unswept:main = %+v, want FAIL for feat/unswept", wf)
			}
			if wf := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: "HEAD", LocalSHA: headSHA, RemoteRef: "refs/heads/HEAD", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowDetachedHead) {
				t.Fatalf("Site 3 detached HEAD:HEAD = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowDetachedHead)
			}
			if wf := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, false, false, false, nil, []prePushUpdate{{
				LocalRef: headSHA, LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("Site 3 rawSHA:main = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}
			if wf := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, true, false, false, nil, []prePushUpdate{{
				LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40),
			}}, opts); wf == nil || wf.Status != checks.StatusFail || !strings.Contains(wf.Detail, sweepreceipt.ErrCodeWorkflowPlanMissing) {
				t.Fatalf("Site 3 explicitBaseSet=true main = %+v, want FAIL/%s", wf, sweepreceipt.ErrCodeWorkflowPlanMissing)
			}

			// Site 3 multi-ref same-SHA isolation.
			wfMulti := checkPrePushWorkflowState(repo, cfg, defBranch, defBranch, false, false, false, nil, []prePushUpdate{
				{LocalRef: "refs/heads/main", LocalSHA: headSHA, RemoteRef: "refs/heads/main", RemoteSHA: strings.Repeat("0", 40)},
				{LocalRef: "refs/heads/feat/unswept", LocalSHA: headSHA, RemoteRef: "refs/heads/feat/unswept", RemoteSHA: strings.Repeat("0", 40)},
			}, opts)
			if wfMulti == nil || wfMulti.Status != checks.StatusFail || !strings.Contains(wfMulti.Detail, "feat/unswept") {
				t.Fatalf("Site 3 multi-ref same-SHA = %+v, want FAIL for feat/unswept", wfMulti)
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
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, cfgAllowAO, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("BA-4 allow_agent_allow_once=true confirm before Stop = %+v, want deny/workflow_plan_confirm_pending", dec)
	}
	syncWorkflowPlanConfirmStopLatch(repo, cfgAllowAO, GuardOptions{HomeDir: home, Config: cfgAllowAO, Env: env, Now: func() time.Time { return t0.Add(2 * time.Second) }}, HookFormatCursor, true)
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, cfgAllowAO, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec != nil {
		t.Fatalf("BA-4 allow_agent_allow_once=true confirm after Stop = %+v, want allow", dec)
	}
	// plan_confirmation = "off" still bypasses Stop-latch.
	cfgPCOff := *cfgAllowAO
	cfgPCOff.Workflow.PlanConfirmation = "off"
	if dec := checkWorkflowConfirmStopLatch(confirmCmd, repo, &cfgPCOff, GuardEventPreToolUse, HookFormatCursor, aoOpts); dec != nil {
		t.Fatalf("BA-4 plan_confirmation=off confirm = %+v, want allow", dec)
	}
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

	// Project Mode S10 with empty bar.exempt_review_files denies git add and git commit.
	emptyExemptCfg := *cfg
	emptyExemptCfg.Bar.ExemptReviewFiles = nil
	emptyExemptOpts := GuardOptions{HomeDir: home, Config: &emptyExemptCfg, Env: env}
	for _, tc := range []struct {
		name string
		cmds []parsedShellCmd
	}{
		{"empty_exempt_add", []parsedShellCmd{{bin: "git", gitSub: "add", gitArgs: []string{"--", "docs/findings.md"}}}},
		{"empty_exempt_commit", []parsedShellCmd{{bin: "git", gitSub: "commit", gitArgs: []string{"-m", "done"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqs, _ := checkPreToolUseWorkflowGate(nil, tc.cmds, false, repo, &emptyExemptCfg, emptyExemptOpts, false, false)
			if len(reqs) != 1 || reqs[0].rule != sweepreceipt.ErrCodeWorkflowTransitionDenied {
				t.Errorf("Project Mode S10 empty exempt_review_files %s = %+v, want deny/%s", tc.name, reqs, sweepreceipt.ErrCodeWorkflowTransitionDenied)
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
		meta := map[string]prePushBranchMeta{strings.ToLower(headSHA): {zeroChangeExit: true}}
		if pp := checkPrePushWorkflowState(repo, &cfgSGOff, "main", "main", false, false, false, meta, updates, GitHookOptions{HomeDir: home, Config: &cfgSGOff, Env: env}); pp == nil || pp.Status != checks.StatusFail {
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
		if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/fail-closed", "", false, cfg, gOpts); len(sweepProbs) != 0 || !strings.Contains(strings.Join(wfProbs, "; "), "advance to S10") {
			t.Errorf("checkWorkflowDeliveryGate(phase=%s, DELIVERABLE) = (wf=%v, sweep=%v), want wf fail mentioning advance to S10", ph, wfProbs, sweepProbs)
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
	if wfProbs, sweepProbs := checkWorkflowDeliveryGate(repo, "feat/fail-closed", "", false, cfg, gOpts); len(wfProbs) != 0 || len(sweepProbs) != 0 {
		t.Errorf("checkWorkflowDeliveryGate(S10, DELIVERABLE) = (wf=%v, sweep=%v), want (nil, nil)", wfProbs, sweepProbs)
	}
}

func TestUninstallRepoRemoveConfigAntiTamper(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/uninstall-tamper")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n\n[stewardkit.workflow]\nstate_machine = \"off\"\n", 0o644)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	// Grant allow-once --action all to prove anti-tamper fires pre-allow-once with zero consumption.
	if _, err := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionAll,
		Reason:  "owner test",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	}); err != nil {
		t.Fatalf("GrantAllowOnce: %v", err)
	}

	opts := GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	}
	singleOpts := opts
	singleCfg := *cfg
	singleCfg.OrchestrationMode = "single-agent"
	singleOpts.Config = &singleCfg

	denyCmds := []string{
		"stewardkit uninstall-repo --remove-config",
		"stewardkit uninstall-repo --remove-config=true",
		"stewardkit uninstall-repo --remove-config=1",
		"stewardkit uninstall-repo --remove-config=t",
		"stewardkit uninstall-repo --remove-config=yes",
		"stewardkit uninstall-repo --remove-config=TRUE",
		"stewardkit uninstall-repo --remove-config=false --remove-config",
		"echo ok && stewardkit uninstall-repo --remove-config",
	}
	for _, cmd := range denyCmds {
		for _, modeTC := range []struct {
			name      string
			agentType string
			gOpts     GuardOptions
		}{
			{"subagent", "backend", opts},
			{"single_agent", "", singleOpts},
		} {
			t.Run("deny/"+modeTC.name+"/"+cmd, func(t *testing.T) {
				payload, merr := json.Marshal(GuardInput{
					Cwd:       repo,
					ToolName:  "Bash",
					AgentType: modeTC.agentType,
					ToolInput: map[string]any{"command": cmd},
				})
				if merr != nil {
					t.Fatal(merr)
				}
				dec, gerr := EvaluateGuard(ctx, repo, payload, modeTC.gOpts)
				if gerr != nil {
					t.Fatalf("EvaluateGuard(%q): %v", cmd, gerr)
				}
				if dec.Decision != GuardDecisionDeny || dec.Rule != "git_hook_bypass" {
					t.Fatalf("EvaluateGuard(%q) = %+v, want deny/git_hook_bypass", cmd, dec)
				}
				if dec.AllowOnceConsumed {
					t.Fatalf("EvaluateGuard(%q) unexpectedly consumed allow-once token", cmd)
				}
				if !strings.Contains(dec.Reason, "uninstall-repo --remove-config") {
					t.Errorf("EvaluateGuard(%q) reason missing uninstall-repo --remove-config: %q", cmd, dec.Reason)
				}
			})
		}
	}

	// Non-truthy, dry-run, help, and bare uninstall-repo must NOT hit checkStewardkitInitAntiTamper.
	// Note: under subagent/single-agent with allow-once --action all granted above, bare uninstall-repo
	// and --remove-config=false bypass Hard Ban #1 once anti-tamper lets them through; also test
	// checkStewardkitInitAntiTamper directly for deterministic zero-interference verification.
	allowCmds := [][]string{
		{"uninstall-repo"},
		{"uninstall-repo", "--remove-config=false"},
		{"uninstall-repo", "--remove-config=0"},
		{"uninstall-repo", "--remove-config=f"},
		{"uninstall-repo", "--remove-config=no"},
		{"uninstall-repo", "--remove-config", "--remove-config=false"},
		{"uninstall-repo", "--dry-run", "--remove-config"},
		{"uninstall-repo", "--help", "--remove-config"},
		{"uninstall-repo", "--detect"}, // --detect is scoped to init; bare uninstall-repo passes anti-tamper
		{"uninstall-repo", "--", "--remove-config"},
	}
	for _, args := range allowCmds {
		t.Run("anti_tamper_allow/"+strings.Join(args, "_"), func(t *testing.T) {
			dec := checkStewardkitInitAntiTamper(
				[]parsedShellCmd{{bin: "stewardkit", rawArgs: args}},
				repo, repo, home, cfg, GuardEventPreToolUse, opts,
			)
			if dec != nil {
				t.Fatalf("checkStewardkitInitAntiTamper(%v) = %+v, want nil", args, dec)
			}
		})
	}
	// Verify flag-value spoofing (`--repo --remove-config`) is ignored.
	if hasStewardkitRemoveConfigFlag([]string{"uninstall-repo", "--repo", "--remove-config"}) {
		t.Fatalf("hasStewardkitRemoveConfigFlag must skip value of --repo")
	}
	// Verify init --detect stays bypassed while uninstall-repo --detect --remove-config stays denied.
	if dec := checkStewardkitInitAntiTamper(
		[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"init", "--detect"}}},
		repo, repo, home, cfg, GuardEventPreToolUse, opts,
	); dec != nil {
		t.Fatalf("init --detect = %+v, want nil", dec)
	}
	if dec := checkStewardkitInitAntiTamper(
		[]parsedShellCmd{{bin: "stewardkit", rawArgs: []string{"uninstall-repo", "--detect", "--remove-config"}}},
		repo, repo, home, cfg, GuardEventPreToolUse, opts,
	); dec == nil || dec.Rule != "git_hook_bypass" {
		t.Fatalf("uninstall-repo --detect --remove-config = %+v, want deny/git_hook_bypass", dec)
	}

	// End-to-end EvaluateGuard check: --dry-run, --help, and --remove-config=false/bare never trigger git_hook_bypass.
	for _, cmd := range []string{
		"stewardkit uninstall-repo --dry-run --remove-config",
		"stewardkit uninstall-repo --help --remove-config",
		"stewardkit uninstall-repo --remove-config=false",
		"stewardkit uninstall-repo",
	} {
		t.Run("e2e_not_anti_tamper/"+cmd, func(t *testing.T) {
			payload, merr := json.Marshal(GuardInput{
				Cwd:       repo,
				ToolName:  "Bash",
				AgentType: "backend",
				ToolInput: map[string]any{"command": cmd},
			})
			if merr != nil {
				t.Fatal(merr)
			}
			dec, gerr := EvaluateGuard(ctx, repo, payload, opts)
			if gerr != nil {
				t.Fatalf("EvaluateGuard(%q): %v", cmd, gerr)
			}
			if dec.Decision == GuardDecisionDeny && dec.Rule == "git_hook_bypass" {
				t.Fatalf("EvaluateGuard(%q) unexpectedly denied by git_hook_bypass: %+v", cmd, dec)
			}
		})
	}
	// Verify subagent WriteAuthorityRepo with single-agent allowed for dry-run/--help.
	for _, cmd := range []string{
		"stewardkit uninstall-repo --dry-run --remove-config",
		"stewardkit uninstall-repo --help --remove-config",
	} {
		payload, merr := json.Marshal(GuardInput{
			Cwd:       repo,
			ToolName:  "Bash",
			ToolInput: map[string]any{"command": cmd},
		})
		if merr != nil {
			t.Fatal(merr)
		}
		dec, gerr := EvaluateGuard(ctx, repo, payload, singleOpts)
		if gerr != nil {
			t.Fatalf("EvaluateGuard(single-agent, %q): %v", cmd, gerr)
		}
		if dec.Decision != GuardDecisionAllow {
			t.Fatalf("EvaluateGuard(single-agent, %q) = %+v, want allow", cmd, dec)
		}
	}
}

func TestGuardAdvisoryAndRedactedCopySync(t *testing.T) {
	t.Parallel()

	t.Run("redacted_copy_initializes_hook_output_without_mutating", func(t *testing.T) {
		orig := &GuardDecision{
			OK:                true,
			Mode:              config.ModeProject,
			Event:             GuardEventPreToolUse,
			Decision:          GuardDecisionAllow,
			Reason:            "ok",
			AdditionalContext: "Workflow advisory: stay in S4",
		}
		cp := orig.RedactedCopy()
		if orig.HookSpecificOutput != nil {
			t.Fatalf("RedactedCopy mutated orig.HookSpecificOutput: %+v", orig.HookSpecificOutput)
		}
		if cp.HookSpecificOutput == nil {
			t.Fatalf("expected HookSpecificOutput to be initialized on PreToolUse allow")
		}
		if cp.HookSpecificOutput.HookEventName != GuardEventPreToolUse ||
			cp.HookSpecificOutput.PermissionDecision != GuardDecisionAllow ||
			cp.HookSpecificOutput.PermissionDecisionReason != "ok" ||
			cp.HookSpecificOutput.AdditionalContext != "Workflow advisory: stay in S4" {
			t.Fatalf("unexpected HookSpecificOutput: %+v", cp.HookSpecificOutput)
		}
	})

	t.Run("redacted_copy_updates_existing_hook_output_without_mutating", func(t *testing.T) {
		origOut := &ClaudeHookSpecificOutput{
			HookEventName:      GuardEventPostToolUse,
			PermissionDecision: GuardDecisionAllow,
			AdditionalContext:  "stale",
		}
		orig := &GuardDecision{
			OK:                 true,
			Event:              GuardEventPostToolUse,
			Decision:           GuardDecisionAllow,
			AdditionalContext:  "fresh advisory",
			HookSpecificOutput: origOut,
		}
		cp := orig.RedactedCopy()
		if origOut.AdditionalContext != "stale" {
			t.Fatalf("RedactedCopy mutated orig.HookSpecificOutput.AdditionalContext: %q", origOut.AdditionalContext)
		}
		if cp.HookSpecificOutput == nil || cp.HookSpecificOutput.AdditionalContext != "fresh advisory" {
			t.Fatalf("expected copied HookSpecificOutput.AdditionalContext to match, got %+v", cp.HookSpecificOutput)
		}
	})

	t.Run("attach_guard_advisory_merges_and_ignores_deny", func(t *testing.T) {
		allowDec := &GuardDecision{
			OK:                true,
			Event:             GuardEventPreToolUse,
			Decision:          GuardDecisionAllow,
			AdditionalContext: "first",
		}
		attachGuardAdvisory(allowDec, "second")
		if !strings.Contains(allowDec.AdditionalContext, "first") || !strings.Contains(allowDec.AdditionalContext, "second") {
			t.Fatalf("expected merged AdditionalContext, got %q", allowDec.AdditionalContext)
		}
		if allowDec.HookSpecificOutput == nil || allowDec.HookSpecificOutput.AdditionalContext != allowDec.AdditionalContext {
			t.Fatalf("expected HookSpecificOutput.AdditionalContext synced, got %+v", allowDec.HookSpecificOutput)
		}

		denyDec := &GuardDecision{OK: true, Event: GuardEventPreToolUse, Decision: GuardDecisionDeny}
		attachGuardAdvisory(denyDec, "ignored")
		if denyDec.AdditionalContext != "" || denyDec.HookSpecificOutput != nil {
			t.Fatalf("attachGuardAdvisory must not mutate deny decision: %+v", denyDec)
		}
	})
}

func TestSubagentMessageNonCodingDoesNotFallbackToBackend(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/msg-noncode")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	cfg := makeWorkflowTestConfig("strict")
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.RequireSpecialistSkills = false
	cfg.Workflow.StateMachine = "enforce"
	cfg.Workflow.PlanConfirmation = "enforce"

	// No workflow state exists on branch; a plain status message mentioning zero
	// code/config files must not be misclassified as a "backend" coding dispatch.
	raw, _ := json.Marshal(GuardInput{
		ToolName: "SendMessage",
		Cwd:      repo,
		ToolInput: map[string]any{
			"message": "Thanks, please share a short status update when ready.",
		},
	})
	dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatClaude,
		HomeDir: home,
		Config:  cfg,
		Env:     env,
	})
	if err != nil {
		t.Fatalf("EvaluateGuard: %v", err)
	}
	if dec.Decision != GuardDecisionAllow {
		t.Fatalf("non-coding message got decision=%q rule=%q reason=%q, want allow", dec.Decision, dec.Rule, dec.Reason)
	}
}

func TestEvaluateArchitectSpecBlockOrAdvisoryWithScope(t *testing.T) {
	t.Parallel()
	req, adv := evaluateArchitectSpecBlockOrAdvisoryWithScope(
		"feat/scope-helper", nil, "auto", architectSpecEvalMessage,
		false, false, nil, "/repo",
	)
	if req != nil || adv != "" {
		t.Fatalf("non-multi message = (%+v, %q), want (nil, \"\")", req, adv)
	}

	reqBlock, advBlock := evaluateArchitectSpecBlockOrAdvisoryWithScope(
		"feat/scope-helper", nil, "always", architectSpecEvalMessage,
		false, true, []string{"internal/hooks/guard.go"}, "/repo",
	)
	if reqBlock == nil || reqBlock.rule != "architect_spec_missing" || advBlock != "" {
		t.Fatalf("always code message = (%+v, %q), want architect_spec_missing block", reqBlock, advBlock)
	}
}

func TestSubagentAuthorityEnforcementTriState(t *testing.T) {
	t.Parallel()
	repo := initWorkflowGitRepo(t, "feat/auth-tristate")
	home := t.TempDir()
	env := map[string]string{"HOME": home}

	for _, tc := range []struct {
		mode      string
		wantBlock bool
		wantAdv   bool
	}{
		{"enforce", true, false},
		{"advisory", false, true},
		{"off", false, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cfg := makeWorkflowTestConfig("strict")
			cfg.Specialists.SubagentAuthorityEnforcement = tc.mode
			opts := GuardOptions{HomeDir: home, Config: cfg, Env: env}

			// (a) checkSubagentTypeCompatibility
			req, adv := checkSubagentTypeCompatibility([]string{"plan"}, "backend", cfg)
			if tc.wantBlock && (req == nil || req.rule != "subagent_domain_mismatch") {
				t.Fatalf("type compat enforce got (%+v, %q), want block", req, adv)
			}
			if tc.wantAdv && (req != nil || !strings.HasPrefix(adv, "Subagent authority advisory (subagent_domain_mismatch): ")) {
				t.Fatalf("type compat advisory got (%+v, %q), want advisory", req, adv)
			}
			if !tc.wantBlock && !tc.wantAdv && (req != nil || adv != "") {
				t.Fatalf("type compat off got (%+v, %q), want (nil, \"\")", req, adv)
			}

			// (d) checkSubagentExecutionWriteAuthority
			authReqs, authAdv := checkSubagentExecutionWriteAuthority(
				[]string{"internal/hooks/guard.go"}, nil, false, false, false,
				repo, cfg, GuardInput{AgentType: "research"}, opts, false, false,
			)
			if tc.wantBlock && (len(authReqs) != 1 || authReqs[0].rule != "subagent_write_authority") {
				t.Fatalf("write auth enforce got (%+v, %q), want block", authReqs, authAdv)
			}
			if tc.wantAdv && (len(authReqs) != 0 || !strings.HasPrefix(authAdv, "Subagent authority advisory (subagent_write_authority): ")) {
				t.Fatalf("write auth advisory got (%+v, %q), want advisory", authReqs, authAdv)
			}
			if !tc.wantBlock && !tc.wantAdv && (len(authReqs) != 0 || authAdv != "") {
				t.Fatalf("write auth off got (%+v, %q), want (nil, \"\")", authReqs, authAdv)
			}
		})
	}
}

func TestWorkflowDeliveryGateSovereigntySplit(t *testing.T) {
	ctx := context.Background()
	repo := initWorkflowGitRepo(t, "feat/del-split")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc V() int { return 1 }\n", 0o644)
	runTestGit(t, repo, "add", "app.go")
	runTestGit(t, repo, "commit", "-m", "feat: add app")
	headSHA := strings.TrimSpace(runTestGit(t, repo, "rev-parse", "HEAD"))

	baseCfg := makeWorkflowTestConfig("strict")
	baseCfg.Git.PushPolicy = "every-commit"
	baseCfg.Workflow.StateMachine = "enforce"
	baseCfg.Workflow.SweepGate = "enforce"
	liveTree, zeroChange, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, baseCfg)
	if err != nil || zeroChange {
		t.Fatalf("ComputeNonExemptTreeHash = (%q, %v, %v), want non-empty non-zero tree hash", liveTree, zeroChange, err)
	}
	staleTree := strings.Repeat("d", 64)
	if liveTree == staleTree {
		staleTree = strings.Repeat("e", 64)
	}
	stampCleanFeatureReceipt(t, ctx, repo, home, env, baseCfg, headSHA)

	prCmds := []parsedShellCmd{{bin: "gh", rawArgs: []string{"pr", "create", "--title", "test"}}}
	hasRule := func(reqs []requiredAllowOnce, rule, action string) bool {
		for _, r := range reqs {
			if r.rule == rule && (action == "" || r.action == action) {
				return true
			}
		}
		return false
	}

	// (1) state_machine = "advisory" + sweep_gate = "enforce"
	cfgAdvEnf := makeWorkflowTestConfig("strict")
	cfgAdvEnf.Git.PushPolicy = "every-commit"
	cfgAdvEnf.Workflow.StateMachine = "advisory"
	cfgAdvEnf.Workflow.SweepGate = "enforce"
	optsAdvEnf := GuardOptions{HomeDir: home, Config: cfgAdvEnf, Env: env}

	// (1i) stale BoundNonExemptTreeHash blocks with sweep_receipt_unverified (AllowActionGitMutate).
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
	})
	reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgAdvEnf, optsAdvEnf, false)
	if !hasRule(reqs, "sweep_receipt_unverified", sweepreceipt.AllowActionGitMutate) || hasRule(reqs, "workflow_delivery_blocked", "") || adv != "" {
		t.Fatalf("(1i) got reqs=%+v adv=%q, want sweep_receipt_unverified/AllowActionGitMutate and no adv", reqs, adv)
	}

	// (1ii) stale in_loop BoundTreeHash blocks with sweep_receipt_unverified.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveTree,
		Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: staleTree}},
	})
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgAdvEnf, optsAdvEnf, false)
	if !hasRule(reqs, "sweep_receipt_unverified", sweepreceipt.AllowActionGitMutate) || adv != "" {
		t.Fatalf("(1ii) got reqs=%+v adv=%q, want sweep_receipt_unverified/AllowActionGitMutate", reqs, adv)
	}

	// (1iii) combined phase != S10 + stale BoundNonExemptTreeHash + non-clean CommitStatus
	// emits workflow advisory AND still blocks with sweep_receipt_unverified.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusCommittedUnswept,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
	})
	wfP, swP := checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, false, cfgAdvEnf, optsAdvEnf)
	if len(wfP) == 0 || len(swP) == 0 {
		t.Fatalf("(1iii direct) want both wfProblems and sweepProblems, got wf=%v sweep=%v", wfP, swP)
	}
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgAdvEnf, optsAdvEnf, false)
	if !hasRule(reqs, "sweep_receipt_unverified", sweepreceipt.AllowActionGitMutate) || !strings.Contains(adv, "PR delivery workflow advisory") {
		t.Fatalf("(1iii) got reqs=%+v adv=%q, want sweep_receipt_unverified + workflow advisory", reqs, adv)
	}

	// (2) state_machine = "enforce" + sweep_gate = "advisory"
	cfgEnfAdv := makeWorkflowTestConfig("strict")
	cfgEnfAdv.Git.PushPolicy = "every-commit"
	cfgEnfAdv.Workflow.StateMachine = "enforce"
	cfgEnfAdv.Workflow.SweepGate = "advisory"
	optsEnfAdv := GuardOptions{HomeDir: home, Config: cfgEnfAdv, Env: env}

	// (2i) stale BoundNonExemptTreeHash on S10/DELIVERABLE allows with PR delivery sweep advisory.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusDeliverable,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
	})
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgEnfAdv, optsEnfAdv, false)
	if len(reqs) != 0 || !strings.Contains(adv, "PR delivery sweep advisory") {
		t.Fatalf("(2i) got reqs=%+v adv=%q, want allow + PR delivery sweep advisory", reqs, adv)
	}

	// (2ii) combined phase != S10 + stale BoundNonExemptTreeHash blocks with workflow_delivery_blocked
	// AND emits PR delivery sweep advisory.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
	})
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgEnfAdv, optsEnfAdv, false)
	if !hasRule(reqs, "workflow_delivery_blocked", sweepreceipt.AllowActionWorkflowOverride) || !strings.Contains(adv, "PR delivery sweep advisory") {
		t.Fatalf("(2ii) got reqs=%+v adv=%q, want workflow_delivery_blocked + PR delivery sweep advisory", reqs, adv)
	}

	// (3) state_machine = "enforce" + sweep_gate = "off"
	cfgEnfOff := makeWorkflowTestConfig("strict")
	cfgEnfOff.Git.PushPolicy = "every-commit"
	cfgEnfOff.Workflow.StateMachine = "enforce"
	cfgEnfOff.Workflow.SweepGate = "off"
	optsEnfOff := GuardOptions{HomeDir: home, Config: cfgEnfOff, Env: env}

	// (3i) S10 + non-clean CommitStatus + stale BoundNonExemptTreeHash + stale in_loop BoundTreeHash
	// passes with zero errors and zero advisories.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS10,
		CommitStatus:           sweepreceipt.CommitStatusCommittedUnswept,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
		Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: staleTree}},
	})
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgEnfOff, optsEnfOff, false)
	if len(reqs) != 0 || adv != "" {
		t.Fatalf("(3i) got reqs=%+v adv=%q, want zero errors and zero advisories", reqs, adv)
	}

	// (3ii) phase != S10 still blocks with workflow_delivery_blocked.
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:                 "feat/del-split",
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleTree,
	})
	reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgEnfOff, optsEnfOff, false)
	if !hasRule(reqs, "workflow_delivery_blocked", sweepreceipt.AllowActionWorkflowOverride) || adv != "" {
		t.Fatalf("(3ii) got reqs=%+v adv=%q, want workflow_delivery_blocked and no adv", reqs, adv)
	}

	cfgStrictEnf := makeWorkflowTestConfig("strict")
	cfgStrictEnf.Git.PushPolicy = "every-commit"
	cfgStrictEnf.Workflow.StateMachine = "enforce"
	cfgStrictEnf.Workflow.SweepGate = "enforce"
	optsStrictEnf := GuardOptions{HomeDir: home, Config: cfgStrictEnf, Env: env}

	t.Run("P8_L3_1a_StandardEveryCommitS8SweptClean", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/del-split",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS8,
			CommitStatus:           sweepreceipt.CommitStatusSweptClean,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree}},
		})
		wfP, swP := checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, false, cfgAdvEnf, optsAdvEnf)
		if len(wfP) == 0 || len(swP) != 0 {
			t.Fatalf("direct check got wf=%v sweep=%v, want non-empty wf and empty sweep", wfP, swP)
		}
		reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgAdvEnf, optsAdvEnf, false)
		if len(reqs) != 0 || !strings.Contains(adv, "PR delivery workflow advisory") || strings.Contains(adv, "PR delivery sweep advisory") {
			t.Fatalf("got reqs=%+v adv=%q, want allow + workflow advisory only", reqs, adv)
		}
	})

	t.Run("P8_L3_1b_StrictEveryCommitS8SweptCleanWorkflowOverride", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/del-split",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS8,
			CommitStatus:           sweepreceipt.CommitStatusSweptClean,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: liveTree}},
		})
		reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgStrictEnf, optsStrictEnf, false)
		if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || reqs[0].action != sweepreceipt.AllowActionWorkflowOverride || hasRule(reqs, "sweep_receipt_unverified", "") || adv != "" {
			t.Fatalf("got reqs=%+v adv=%q, want single workflow_delivery_blocked/AllowActionWorkflowOverride", reqs, adv)
		}
		if _, gerr := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
			Action:  sweepreceipt.AllowActionWorkflowOverride,
			Reason:  "test workflow override",
			HomeDir: home,
			Config:  cfgStrictEnf,
			Env:     env,
		}); gerr != nil {
			t.Fatalf("GrantAllowOnce: %v", gerr)
		}
		dec, rerr := resolveRequiredAllowOnce(ctx, repo, repo, cfgStrictEnf, GuardEventPreToolUse, GuardInput{ToolName: "Bash"}, optsStrictEnf, reqs, "grant")
		if rerr != nil || dec == nil || dec.Decision != GuardDecisionAllow || !dec.AllowOnceConsumed {
			t.Fatalf("resolveRequiredAllowOnce = (%+v, %v), want allow with AllowOnceConsumed=true", dec, rerr)
		}
	})

	t.Run("P8_L3_1c_S10CommittedUnsweptBlocksSweepReceiptUnverified", func(t *testing.T) {
		seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/del-split",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusCommittedUnswept,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: liveTree,
		})
		wfP, swP := checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, false, cfgStrictEnf, optsStrictEnf)
		if len(wfP) != 0 || len(swP) != 1 || !strings.Contains(swP[0], "COMMITTED_UNSWEPT") {
			t.Fatalf("direct check got wf=%v sweep=%v, want empty wf and single COMMITTED_UNSWEPT sweep problem", wfP, swP)
		}
		reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, repo, cfgStrictEnf, optsStrictEnf, false)
		if len(reqs) != 1 || reqs[0].rule != "sweep_receipt_unverified" || reqs[0].action != sweepreceipt.AllowActionGitMutate || adv != "" {
			t.Fatalf("got reqs=%+v adv=%q, want single sweep_receipt_unverified/AllowActionGitMutate", reqs, adv)
		}
	})

	exemptRepo := initWorkflowGitRepo(t, "feat/exempt-only")
	exemptHome := t.TempDir()
	exemptEnv := map[string]string{"HOME": exemptHome}
	writeTestFile(t, filepath.Join(exemptRepo, "docs", "findings.md"), "# Findings\n", 0o644)
	runTestGit(t, exemptRepo, "add", "docs/findings.md")
	runTestGit(t, exemptRepo, "commit", "-m", "docs: exempt only")
	exemptOpts := GuardOptions{HomeDir: exemptHome, Config: cfgStrictEnf, Env: exemptEnv}

	t.Run("P8_L3_2a_ZeroChangeExitSkipsSweepProblems", func(t *testing.T) {
		for _, boundHash := range []string{"", staleTree} {
			seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
				Branch:                 "feat/del-split",
				BaseRef:                "main",
				Phase:                  sweepreceipt.WorkflowPhaseS10,
				CommitStatus:           sweepreceipt.CommitStatusUncommitted,
				PlanMode:               sweepreceipt.PlanModeDetailed,
				PlanConfirmed:          true,
				BoundNonExemptTreeHash: boundHash,
				Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: staleTree}},
			})
			wfP, swP := checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, true, cfgStrictEnf, optsStrictEnf)
			if len(wfP) != 0 || len(swP) != 0 {
				t.Fatalf("zeroChangeExit=true boundHash=%q got wf=%v sweep=%v, want (nil, nil)", boundHash, wfP, swP)
			}
			wfP, swP = checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, false, cfgStrictEnf, optsStrictEnf)
			if len(wfP) != 0 || len(swP) == 0 {
				t.Fatalf("zeroChangeExit=false boundHash=%q got wf=%v sweep=%v, want empty wf and non-empty sweep", boundHash, wfP, swP)
			}
		}

		// End-to-end every-commit exempt-only branch (no sweep receipt stamped).
		seedWorkflowState(t, exemptRepo, exemptHome, &sweepreceipt.BranchWorkflowState{
			Branch:                 "feat/exempt-only",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusUncommitted,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: staleTree,
			Tasks:                  []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusClean, BoundTreeHash: staleTree}},
		})
		reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, exemptRepo, cfgStrictEnf, exemptOpts, false)
		if len(reqs) != 0 || adv != "" {
			t.Fatalf("exempt-only got reqs=%+v adv=%q, want allow with no advisory", reqs, adv)
		}

		// Multi-base cache-key isolation: exempt-only base (zeroChangeExit=true) followed by invalid base (zeroChangeExit=false).
		multiCmds := []parsedShellCmd{
			{bin: "gh", rawArgs: []string{"pr", "create", "--base", "main", "--title", "test"}},
			{bin: "gh", rawArgs: []string{"pr", "create", "--base", "HEAD", "--title", "test"}},
		}
		reqs, adv = checkEveryCommitPRReceiptWithAdvisory(ctx, multiCmds, exemptRepo, cfgStrictEnf, exemptOpts, false)
		if !hasRule(reqs, "sweep_receipt_unverified", sweepreceipt.AllowActionGitMutate) {
			t.Fatalf("multi-base got reqs=%+v adv=%q, want sweep_receipt_unverified", reqs, adv)
		}
		foundReason := false
		for _, r := range reqs {
			if r.rule == "sweep_receipt_unverified" && strings.Contains(r.reason, "HEAD") && strings.Contains(r.reason, "UNCOMMITTED") {
				foundReason = true
			}
		}
		if !foundReason {
			t.Fatalf("multi-base sweep_receipt_unverified reason missing base-ref error and UNCOMMITTED status: %+v", reqs)
		}
	})

	t.Run("P8_L3_2b_ZeroChangeExitStillEnforcesStateMachinePartA", func(t *testing.T) {
		unitCases := []struct {
			name string
			st   *sweepreceipt.BranchWorkflowState
			want string
		}{
			{
				name: "phase_s8",
				st: &sweepreceipt.BranchWorkflowState{
					Branch:                 "feat/del-split",
					BaseRef:                "main",
					Phase:                  sweepreceipt.WorkflowPhaseS8,
					CommitStatus:           sweepreceipt.CommitStatusUncommitted,
					PlanMode:               sweepreceipt.PlanModeDetailed,
					PlanConfirmed:          true,
					BoundNonExemptTreeHash: staleTree,
				},
				want: "advance to S10",
			},
			{
				name: "plan_mode_discovery",
				st: &sweepreceipt.BranchWorkflowState{
					Branch:        "feat/del-split",
					BaseRef:       "main",
					Phase:         sweepreceipt.WorkflowPhaseS10,
					CommitStatus:  sweepreceipt.CommitStatusUncommitted,
					PlanMode:      sweepreceipt.PlanModeDiscovery,
					PlanConfirmed: true,
				},
				want: "plan_mode=discovery",
			},
			{
				name: "non_clean_in_loop_task",
				st: &sweepreceipt.BranchWorkflowState{
					Branch:        "feat/del-split",
					BaseRef:       "main",
					Phase:         sweepreceipt.WorkflowPhaseS10,
					CommitStatus:  sweepreceipt.CommitStatusUncommitted,
					PlanMode:      sweepreceipt.PlanModeDetailed,
					PlanConfirmed: true,
					Tasks:         []sweepreceipt.WorkflowTask{{ID: "in-1", Title: "In", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusPending, BoundTreeHash: staleTree}},
				},
				want: "in_loop task",
			},
		}
		for _, tc := range unitCases {
			seedWorkflowState(t, repo, home, tc.st)
			wfP, swP := checkWorkflowDeliveryGate(repo, "feat/del-split", liveTree, true, cfgStrictEnf, optsStrictEnf)
			if len(swP) != 0 || !strings.Contains(strings.Join(wfP, "; "), tc.want) {
				t.Fatalf("%s: got wf=%v sweep=%v, want wf containing %q and empty sweep", tc.name, wfP, swP, tc.want)
			}
		}

		// End-to-end exempt-only branch in S8 still blocks with workflow_delivery_blocked.
		seedWorkflowState(t, exemptRepo, exemptHome, &sweepreceipt.BranchWorkflowState{
			Branch:        "feat/exempt-only",
			BaseRef:       "main",
			Phase:         sweepreceipt.WorkflowPhaseS8,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
		})
		reqs, adv := checkEveryCommitPRReceiptWithAdvisory(ctx, prCmds, exemptRepo, cfgStrictEnf, exemptOpts, false)
		if len(reqs) != 1 || reqs[0].rule != "workflow_delivery_blocked" || reqs[0].action != sweepreceipt.AllowActionWorkflowOverride || hasRule(reqs, "sweep_receipt_unverified", "") || adv != "" {
			t.Fatalf("exempt-only S8 got reqs=%+v adv=%q, want single workflow_delivery_blocked/AllowActionWorkflowOverride", reqs, adv)
		}
	})
}

func TestWorkflowPlanConfirmStopLatchSkippedWhenStateMachineOff(t *testing.T) {
	repo := initWorkflowGitRepo(t, "feat/sm-off-latch")
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	seedWorkflowState(t, repo, home, &sweepreceipt.BranchWorkflowState{
		Branch:             "feat/sm-off-latch",
		BaseRef:            "main",
		Phase:              sweepreceipt.WorkflowPhaseS1,
		CommitStatus:       sweepreceipt.CommitStatusUncommitted,
		PlanMode:           sweepreceipt.PlanModeDetailed,
		PlanSHA256:         strings.Repeat("a", 64),
		PlanConfirmPending: true,
	})
	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	branchKey, err := sweepreceipt.SpecBranchKey("feat/sm-off-latch")
	if err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(wfDir, workflowConfirmStopMarkerPath(branchKey))
	shellCmds := []parsedShellCmd{{
		bin:     "stewardkit",
		rawArgs: []string{"workflow", "confirm", "--branch", "feat/sm-off-latch"},
	}}

	// Negative verification: state_machine="off", plan_confirmation="always", Stop-capable HookFormatCursor.
	cfgOff := makeWorkflowTestConfig("strict")
	cfgOff.Workflow.StateMachine = "off"
	cfgOff.Workflow.PlanConfirmation = "always"
	optsOff := GuardOptions{HomeDir: home, Config: cfgOff, Env: env}
	syncWorkflowPlanConfirmStopLatch(repo, cfgOff, optsOff, HookFormatCursor, true)
	if _, err := os.Lstat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("expected no stop marker when state_machine=off, got stat err=%v", err)
	}
	if dec := checkWorkflowConfirmStopLatch(shellCmds, repo, cfgOff, GuardEventPreToolUse, HookFormatCursor, optsOff); dec != nil {
		t.Fatalf("expected nil decision when state_machine=off, got %+v", dec)
	}

	// Positive control: state_machine="enforce", plan_confirmation="always", Stop-capable HookFormatCursor.
	cfgEnf := makeWorkflowTestConfig("strict")
	cfgEnf.Workflow.StateMachine = "enforce"
	cfgEnf.Workflow.PlanConfirmation = "always"
	optsEnf := GuardOptions{
		HomeDir: home,
		Config:  cfgEnf,
		Env:     env,
		Now:     func() time.Time { return time.Now().UTC().Add(2 * time.Second) },
	}
	if dec := checkWorkflowConfirmStopLatch(shellCmds, repo, cfgEnf, GuardEventPreToolUse, HookFormatCursor, optsEnf); dec == nil || dec.Decision != GuardDecisionDeny || dec.Rule != "workflow_plan_confirm_pending" {
		t.Fatalf("before Stop sync got %+v, want deny/workflow_plan_confirm_pending", dec)
	}
	syncWorkflowPlanConfirmStopLatch(repo, cfgEnf, optsEnf, HookFormatCursor, true)
	if _, err := os.Lstat(markerPath); err != nil {
		t.Fatalf("expected stop marker to be written under state_machine=enforce, got err=%v", err)
	}
	if dec := checkWorkflowConfirmStopLatch(shellCmds, repo, cfgEnf, GuardEventPreToolUse, HookFormatCursor, optsEnf); dec != nil {
		t.Fatalf("after Stop sync expected nil decision, got %+v", dec)
	}
}
