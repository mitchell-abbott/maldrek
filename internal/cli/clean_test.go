package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/hygiene"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func setupCleanTestRepo(t *testing.T, branch string) (repo, home, stateDir string) {
	t.Helper()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	home = filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(tmp, "repo")
	testutil.CloneGitRepo(t, repo, "main")
	zero := 0.0
	f := false
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		Harnesses:             []string{"claude"},
		RequireTestsDocParity: &f,
		MinFreeDiskGB:         &zero,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	testutil.CommitFile(t, repo, "README.md", "# Test Repo\n", "init config")
	if branch != "" && branch != "main" {
		testutil.RunGit(t, repo, "checkout", "-b", branch)
		testutil.CommitFile(t, repo, "app.go", "package main\n", "feat commit")
	}
	var err error
	stateDir, err = config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	return repo, home, stateDir
}

func seedStaleSweepReceipt(t *testing.T, stateDir, hexChar string, age time.Duration) string {
	t.Helper()
	sweepsDir := filepath.Join(stateDir, "sweeps")
	if err := os.MkdirAll(sweepsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := strings.Repeat(hexChar, 64) + ".json"
	path := filepath.Join(sweepsDir, name)
	payload := `{
  "schema_version": 1,
  "branch": "feat/old-stale",
  "base_ref": "main",
  "head_sha": "0000000000000000000000000000000000000000",
  "created_at": "2020-01-01T00:00:00Z",
  "updated_at": "2020-01-01T00:00:00Z"
}
`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-age)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCleanCommand_JSONTableScopesDryRunAndErrors(t *testing.T) {
	t.Parallel()
	repo, home, stateDir := setupCleanTestRepo(t, "feat/clean-cli")
	staleReceipt := seedStaleSweepReceipt(t, stateDir, "a", 30*24*time.Hour)

	// 1. --dry-run --json reports prunable item without deleting it.
	code, out, errOut := runCLI(t, nil, "clean", repo, "--home", home, "--state", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("clean --dry-run --json exit=%d out=%s err=%s", code, out, errOut)
	}
	var dryRes hygiene.CleanResult
	if err := json.Unmarshal([]byte(out), &dryRes); err != nil {
		t.Fatalf("invalid clean JSON: %v\n%s", err, out)
	}
	if !dryRes.OK || !dryRes.DryRun || !dryRes.State.Enabled || dryRes.Cache.Enabled || dryRes.Temps.Enabled {
		t.Fatalf("unexpected dry-run clean result: %+v", dryRes)
	}
	if dryRes.TotalPruned == 0 || dryRes.State.Pruned == 0 {
		t.Fatalf("expected prunable stale receipt, got %+v", dryRes)
	}
	if _, err := os.Stat(staleReceipt); err != nil {
		t.Fatalf("dry-run deleted stale receipt: %v", err)
	}

	// 2. Human table output on live --state deletes stale receipt.
	code, tableOut, errOut := runCLI(t, nil, "clean", "--repo", repo, "--home", home, "--state")
	if code != 0 {
		t.Fatalf("clean table exit=%d out=%s err=%s", code, tableOut, errOut)
	}
	if !strings.Contains(tableOut, "PASS") || !strings.Contains(tableOut, "state") || !strings.Contains(tableOut, "total") {
		t.Errorf("unexpected clean table output:\n%s", tableOut)
	}
	if _, err := os.Stat(staleReceipt); !os.IsNotExist(err) {
		t.Fatalf("expected stale receipt removed, err=%v", err)
	}

	// 3. Usage error: combining positional [repo] and --repo exits 2.
	code, _, errOut = runCLI(t, nil, "clean", repo, "--repo", repo, "--home", home)
	if code != 2 {
		t.Fatalf("positional + --repo exit=%d, want 2 (err=%s)", code, errOut)
	}

	// 4. --temp-path rejects a non-temp repo file with exit 1.
	code, out, _ = runCLI(t, nil, "clean", repo, "--home", home, "--temp-path", filepath.Join(repo, "README.md"), "--json")
	if code != 1 {
		t.Fatalf("rejected --temp-path exit=%d, want 1 (out=%s)", code, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "README.md")); err != nil {
		t.Fatalf("rejected --temp-path deleted README.md: %v", err)
	}

	// 5. --temp-path removes a valid temp file under os.TempDir().
	tmpFile := filepath.Join(t.TempDir(), "maldrek-cli-temp.tmp")
	if err := os.WriteFile(tmpFile, []byte("scratch"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI(t, nil, "clean", repo, "--home", home, "--temp-path", tmpFile, "--json")
	if code != 0 {
		t.Fatalf("valid --temp-path exit=%d out=%s err=%s", code, out, errOut)
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("expected valid temp file removed, err=%v", err)
	}
}

func TestCleanCommand_ExcludedAndGlobalModes(t *testing.T) {
	t.Parallel()
	tmp := makeTempDirResolved(t)

	// Excluded mode exits 0 with mode=excluded.
	exclHome, exclRepo := cmSetupUserConfigWithExcludedRepo(t, tmp, "excl_clean_repo", nil)
	code, out, errOut := runCLI(t, nil, "clean", exclRepo, "--home", exclHome, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("clean(excluded) exit=%d out=%s err=%s", code, out, errOut)
	}
	var exclRes hygiene.CleanResult
	if err := json.Unmarshal([]byte(out), &exclRes); err != nil {
		t.Fatalf("invalid excluded clean JSON: %v\n%s", err, out)
	}
	if !exclRes.OK || exclRes.Mode != config.ModeExcluded {
		t.Fatalf("unexpected excluded clean result: %+v", exclRes)
	}

	// Global mode exits 0 with mode=global and leaves repo untouched.
	globalHome := filepath.Join(tmp, "global_home")
	if err := os.MkdirAll(globalHome, 0o755); err != nil {
		t.Fatal(err)
	}
	globalRepo := filepath.Join(tmp, "global_repo")
	testutil.WriteMinimalGitDirPureFS(t, globalRepo, "feat/global-clean")
	writeFixtureFile(t, globalRepo, "src.txt", "keep\n")

	code, out, errOut = runCLI(t, nil, "clean", globalRepo, "--home", globalHome, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("clean(global) exit=%d out=%s err=%s", code, out, errOut)
	}
	var globalRes hygiene.CleanResult
	if err := json.Unmarshal([]byte(out), &globalRes); err != nil {
		t.Fatalf("invalid global clean JSON: %v\n%s", err, out)
	}
	if !globalRes.OK || globalRes.Mode != config.ModeGlobal {
		t.Fatalf("unexpected global clean result: %+v", globalRes)
	}
	if _, err := os.Stat(filepath.Join(globalRepo, "src.txt")); err != nil {
		t.Fatalf("global clean touched repo file: %v", err)
	}
}

func TestWorkflowAdvanceS10_DeliveryCleanupFlagsAndConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	seedDeliverableS10 := func(t *testing.T, repo, home, stateDir string) {
		t.Helper()
		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		headSHA := strings.TrimSpace(testutil.RunGit(t, repo, "rev-parse", "HEAD"))
		treeHash, _, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil {
			t.Fatalf("ComputeNonExemptTreeHash: %v", err)
		}
		if _, err := sweepreceipt.RecordPendingReceipt(repo, "main", headSHA, treeHash, false, []string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage}, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatalf("RecordPendingReceipt: %v", err)
		}
		for _, p := range []struct {
			pass    string
			agentID string
		}{
			{sweepreceipt.PassCodeReview, "rev-1"},
			{sweepreceipt.PassTriage, "triage-1"},
		} {
			if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
				BaseRef: "main", Pass: p.pass, AgentID: p.agentID, LoadedSkill: p.pass,
				ModelTier: config.ModelTierStandard, Effort: config.EffortHigh,
				Findings: 0, HomeDir: home, Config: cfg,
			}); err != nil {
				t.Fatalf("StampPass(%s): %v", p.pass, err)
			}
		}
		bkey, err := sweepreceipt.SpecBranchKey("feat/s10-clean")
		if err != nil {
			t.Fatalf("SpecBranchKey: %v", err)
		}
		wfDir := filepath.Join(stateDir, "workflow")
		if err := os.MkdirAll(wfDir, 0o700); err != nil {
			t.Fatal(err)
		}
		nowStr := time.Now().UTC().Format(time.RFC3339Nano)
		st := &sweepreceipt.BranchWorkflowState{
			SchemaVersion:          sweepreceipt.WorkflowSchemaVersion,
			RepoID:                 filepath.Base(stateDir),
			Branch:                 "feat/s10-clean",
			BaseRef:                "main",
			Phase:                  sweepreceipt.WorkflowPhaseS10,
			CommitStatus:           sweepreceipt.CommitStatusDeliverable,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			Round:                  1,
			ImplementationLocked:   true,
			BoundHeadSHA:           headSHA,
			BoundNonExemptTreeHash: treeHash,
			Tasks:                  []sweepreceipt.WorkflowTask{},
			History:                []sweepreceipt.WorkflowTransitionEntry{},
			CreatedAt:              nowStr,
			UpdatedAt:              nowStr,
		}
		data, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wfDir, bkey+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("auto_clean_runs_on_S10", func(t *testing.T) {
		t.Parallel()
		repo, home, stateDir := setupCleanTestRepo(t, "feat/s10-clean")
		stale := seedStaleSweepReceipt(t, stateDir, "b", 30*24*time.Hour)
		seedDeliverableS10(t, repo, home, stateDir)

		code, out, errOut := runCLI(t, nil, "workflow", "advance", repo, "--home", home, "--base", "main", "--to", "S10", "--event", "delivered", "--json")
		if code != 0 {
			t.Fatalf("workflow advance S10 failed (%d): out=%s err=%s", code, out, errOut)
		}
		var res sweepreceipt.WorkflowMutationResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("invalid workflow advance JSON: %v\n%s", err, out)
		}
		if res.Cleanup == nil || !res.Cleanup.Ran || res.Cleanup.PrunedCount == 0 {
			t.Fatalf("expected S10 cleanup to run and prune stale receipt, got %+v", res.Cleanup)
		}
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatalf("expected stale receipt pruned on S10, err=%v", err)
		}
	})

	t.Run("no_clean_flag_skips_S10_cleanup", func(t *testing.T) {
		t.Parallel()
		repo, home, stateDir := setupCleanTestRepo(t, "feat/s10-clean")
		stale := seedStaleSweepReceipt(t, stateDir, "c", 30*24*time.Hour)
		seedDeliverableS10(t, repo, home, stateDir)

		code, out, errOut := runCLI(t, nil, "workflow", "advance", repo, "--home", home, "--base", "main", "--to", "S10", "--event", "delivered", "--no-clean")
		if code != 0 {
			t.Fatalf("workflow advance S10 --no-clean failed (%d): out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "cleanup") || !strings.Contains(out, "disabled_by_flag") {
			t.Errorf("expected cleanup skipped (disabled_by_flag) row in table output:\n%s", out)
		}
		if _, err := os.Stat(stale); err != nil {
			t.Fatalf("--no-clean deleted stale receipt: %v", err)
		}
	})

	t.Run("config_auto_clean_false_skips_S10_cleanup", func(t *testing.T) {
		t.Parallel()
		repo, home, stateDir := setupCleanTestRepo(t, "feat/s10-clean")
		writeFixtureFile(t, repo, config.LocalConfigFilename, "[maldrek.hygiene]\nauto_clean_on_delivery = false\n")
		writeFixtureFile(t, repo, ".git/info/exclude", config.LocalConfigFilename+"\n")
		stale := seedStaleSweepReceipt(t, stateDir, "d", 30*24*time.Hour)
		seedDeliverableS10(t, repo, home, stateDir)

		code, out, errOut := runCLI(t, nil, "workflow", "advance", repo, "--home", home, "--base", "main", "--to", "S10", "--event", "delivered", "--json")
		if code != 0 {
			t.Fatalf("workflow advance S10 (cfg false) failed (%d): out=%s err=%s", code, out, errOut)
		}
		var res sweepreceipt.WorkflowMutationResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("invalid workflow advance JSON: %v\n%s", err, out)
		}
		if res.Cleanup == nil || res.Cleanup.Ran || res.Cleanup.SkippedReason != "disabled_by_config" {
			t.Fatalf("expected cleanup skipped disabled_by_config, got %+v", res.Cleanup)
		}
		if _, err := os.Stat(stale); err != nil {
			t.Fatalf("auto_clean_on_delivery=false deleted stale receipt: %v", err)
		}
	})

	t.Run("active_freeze_skips_all_S10_cleanup", func(t *testing.T) {
		t.Parallel()
		repo, home, stateDir := setupCleanTestRepo(t, "feat/s10-clean")
		stale := seedStaleSweepReceipt(t, stateDir, "f", 30*24*time.Hour)
		seedDeliverableS10(t, repo, home, stateDir)

		// Seed a stale tailored cache entry that must NOT be deleted while frozen.
		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if _, err := sweepreceipt.AcquireFreeze(ctx, repo, sweepreceipt.FreezeOptions{
			BaseRef: "main",
			Reason:  "frozen review in progress",
			HomeDir: home,
			Config:  cfg,
		}); err != nil {
			t.Fatalf("AcquireFreeze: %v", err)
		}
		managedTmpDir := filepath.Join(stateDir, "tmp")
		if err := os.MkdirAll(managedTmpDir, 0o700); err != nil {
			t.Fatal(err)
		}
		managedTmpFile := filepath.Join(managedTmpDir, "orphan.tmp")
		if err := os.WriteFile(managedTmpFile, []byte("keep-while-frozen"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(managedTmpFile, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}

		code, out, errOut := runCLI(t, nil, "workflow", "advance", repo, "--home", home, "--base", "main", "--to", "S10", "--event", "delivered", "--json")
		if code != 0 {
			t.Fatalf("workflow advance S10 (active freeze) failed (%d): out=%s err=%s", code, out, errOut)
		}
		var res sweepreceipt.WorkflowMutationResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("invalid workflow advance JSON: %v\n%s", err, out)
		}
		if res.Cleanup == nil || res.Cleanup.Ran || res.Cleanup.SkippedReason != "active_freeze" || res.Cleanup.PrunedCount != 0 || res.Cleanup.FreedBytes != 0 {
			t.Fatalf("expected cleanup skipped (active_freeze) with zero pruned/freed, got %+v", res.Cleanup)
		}
		if _, err := os.Stat(stale); err != nil {
			t.Fatalf("active freeze deleted stale receipt: %v", err)
		}
		if _, err := os.Stat(managedTmpFile); err != nil {
			t.Fatalf("active freeze deleted managed temp file: %v", err)
		}
	})
}

func TestDoctorCommand_StateDiskUsageAndGitWorktrees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	kit := omcMakeKit(t, tmp)
	home := filepath.Join(tmp, "home")
	omcInstallGlobalAll(t, ctx, kit, home)

	repo := filepath.Join(tmp, "repo")
	testutil.CloneGitRepo(t, repo, "main")
	zero := 0.0
	f := false
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		Harnesses:             []string{"claude"},
		RequireTestsDocParity: &f,
		MinFreeDiskGB:         &zero,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	testutil.CommitFile(t, repo, "README.md", "# Doctor State Disk Usage Test\n", "init")
	stateDir, err := config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}

	seedStaleSweepReceipt(t, stateDir, "e", 30*24*time.Hour)

	parseDoctor := func(t *testing.T, out string) []checks.CheckResult {
		t.Helper()
		var payload struct {
			OK     bool                 `json:"ok"`
			Checks []checks.CheckResult `json:"checks"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("invalid doctor JSON: %v\n%s", err, out)
		}
		if !payload.OK {
			t.Errorf("expected doctor ok=true (advisory WARN only), checks=%+v", payload.Checks)
		}
		return payload.Checks
	}

	// 1. Before clean: state_disk_usage is WARN mentioning prunable item(s), git_worktrees present.
	code, docOut, errOut := runCLI(t, nil, "doctor", repo, "--home", home, "--kit-root", kit, "--min-free-disk-gb", "0", "--json")
	if code != 0 {
		t.Fatalf("doctor before clean exit=%d out=%s err=%s", code, docOut, errOut)
	}
	chks := parseDoctor(t, docOut)
	sdu := omcFindCheck(t, chks, "state_disk_usage")
	if sdu.Status != checks.StatusWarn || !strings.Contains(sdu.Detail, "prunable item(s)") || !strings.Contains(sdu.Detail, "maldrek clean --dry-run") {
		t.Errorf("expected state_disk_usage WARN with prunable hint, got %+v", sdu)
	}
	_ = omcFindCheck(t, chks, "git_worktrees")

	// 2. Clean stale state.
	code, cleanOut, errOut := runCLI(t, nil, "clean", repo, "--home", home, "--state", "--json")
	if code != 0 {
		t.Fatalf("clean exit=%d out=%s err=%s", code, cleanOut, errOut)
	}

	// 3. After clean: state_disk_usage is PASS.
	code, docAfterOut, errOut := runCLI(t, nil, "doctor", repo, "--home", home, "--kit-root", kit, "--min-free-disk-gb", "0", "--json")
	if code != 0 {
		t.Fatalf("doctor after clean exit=%d out=%s err=%s", code, docAfterOut, errOut)
	}
	sduAfter := omcFindCheck(t, parseDoctor(t, docAfterOut), "state_disk_usage")
	if sduAfter.Status != checks.StatusPass {
		t.Errorf("expected state_disk_usage PASS after clean, got %+v", sduAfter)
	}
}
