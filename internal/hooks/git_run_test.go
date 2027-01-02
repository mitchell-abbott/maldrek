package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func findHookCheck(t *testing.T, list []checks.CheckResult, name string) checks.CheckResult {
	t.Helper()
	for _, c := range list {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, list)
	return checks.CheckResult{}
}

func stampCleanFeatureReceipt(
	t *testing.T,
	ctx context.Context,
	repo, home string,
	env map[string]string,
	cfg *config.Config,
	headSHA string,
) {
	t.Helper()
	treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
	if err != nil || zeroExit {
		t.Fatalf("ComputeNonExemptTreeHash = (%q, %v, %v)", treeHash, zeroExit, err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	if _, err := sweepreceipt.RecordPendingReceipt(
		repo, "main", headSHA, treeHash, false,
		[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
		cfg, resolveOpts,
	); err != nil {
		t.Fatalf("RecordPendingReceipt: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "main", Pass: sweepreceipt.PassCodeReview, AgentID: "reviewer-1",
		LoadedSkill: "backend", ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0",
		HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass code-review: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "main", Pass: sweepreceipt.PassTriage, AgentID: "triager-2",
		LoadedSkill: "triage", ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0",
		HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass triage: %v", err)
	}
}

func TestHooksGitRunHardeningRegressions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("PrePushEmptyStdinPreCommitEnvDeleteOnlyAndDedup", func(t *testing.T) {
		t.Parallel()
		strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1) +
			"\n[maldrek.workflow]\nstate_machine = \"off\"\n"
		repo, home, env := initTestGitRepo(t, strictTOML)
		baseSHA := testutil.HeadOIDPureFS(t, repo)

		// Empty stdin on default branch blocks direct default-branch push.
		resMainEmpty, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{HomeDir: home, Env: env})
		if err != nil || !resMainEmpty.Blocked {
			t.Fatalf("expected empty-stdin pre-push on main to block, got (%+v, %v)", resMainEmpty, err)
		}
		if c := findHookCheck(t, resMainEmpty.Checks, "default_branch_push"); c.Status != checks.StatusFail {
			t.Errorf("default_branch_push on main empty stdin = %+v, want FAIL", c)
		}

		// Diverging branch for force-push tests.
		testutil.SetBranchPureFS(t, repo, "other-diverge")
		writeTestFile(t, filepath.Join(repo, "diverge.go"), "package main\nfunc diverge() {}\n", 0o644)
		runTestGit(t, repo, "add", "diverge.go")
		runTestGit(t, repo, "commit", "-m", "diverge commit")
		otherSHA := testutil.HeadOIDPureFS(t, repo)

		// Feature branch with un-swept code commit.
		runTestGit(t, repo, "checkout", "-b", "feat/push-hardening", "main")
		writeTestFile(t, filepath.Join(repo, "hardening.go"), "package main\nfunc harden() {}\n", 0o644)
		runTestGit(t, repo, "add", "hardening.go")
		runTestGit(t, repo, "commit", "-m", "add hardening")
		featSHA := testutil.HeadOIDPureFS(t, repo)
		zeroOID := strings.Repeat("0", 40)

		// 1. Empty stdin (both nil and empty reader) fails closed on un-swept HEAD (Hard Ban #2).
		for _, tc := range []struct {
			name  string
			stdin *strings.Reader
		}{
			{name: "nil_stdin", stdin: nil},
			{name: "empty_stdin", stdin: strings.NewReader("")},
		} {
			var r *strings.Reader = tc.stdin
			var res *HookRunResult
			if r == nil {
				res, err = RunGitHook(ctx, repo, "pre-push", nil, nil, GitHookOptions{HomeDir: home, Env: env})
			} else {
				res, err = RunGitHook(ctx, repo, "pre-push", nil, r, GitHookOptions{HomeDir: home, Env: env})
			}
			if err != nil || !res.Blocked {
				t.Fatalf("%s: expected fail-closed block on un-swept HEAD, got (%+v, %v)", tc.name, res, err)
			}
			if c := findHookCheck(t, res.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
				t.Errorf("%s: sweep_receipt = %+v, want FAIL", tc.name, c)
			}
		}

		// 2. PRE_COMMIT_* env vars enforce no_force_push, default_branch_push, and sweep_receipt.
		envForce := testEnv(home)
		envForce["PRE_COMMIT_FROM_REF"] = otherSHA
		envForce["PRE_COMMIT_TO_REF"] = featSHA
		envForce["PRE_COMMIT_REMOTE_BRANCH"] = "refs/heads/feat/push-hardening"
		resPCForce, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{HomeDir: home, Env: envForce})
		if err != nil || !resPCForce.Blocked {
			t.Fatalf("PRE_COMMIT_* force-push expected block, got (%+v, %v)", resPCForce, err)
		}
		if c := findHookCheck(t, resPCForce.Checks, "no_force_push"); c.Status != checks.StatusFail {
			t.Errorf("PRE_COMMIT_* no_force_push = %+v, want FAIL", c)
		}
		if c := findHookCheck(t, resPCForce.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
			t.Errorf("PRE_COMMIT_* un-swept sweep_receipt = %+v, want FAIL", c)
		}

		envDefault := testEnv(home)
		envDefault["PRE_COMMIT_FROM_REF"] = baseSHA
		envDefault["PRE_COMMIT_TO_REF"] = featSHA
		envDefault["PRE_COMMIT_REMOTE_BRANCH"] = "main"
		resPCDefault, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{HomeDir: home, Env: envDefault})
		if err != nil || !resPCDefault.Blocked {
			t.Fatalf("PRE_COMMIT_* default-branch push expected block, got (%+v, %v)", resPCDefault, err)
		}
		if c := findHookCheck(t, resPCDefault.Checks, "default_branch_push"); c.Status != checks.StatusFail {
			t.Errorf("PRE_COMMIT_* default_branch_push = %+v, want FAIL", c)
		}

		// 3. Genuine delete-only and tag-only stdin pass cleanly without a sweep receipt.
		delStdin := "(delete) " + zeroOID + " refs/heads/feat/old " + featSHA + "\n" +
			"refs/tags/v1.0.0 " + featSHA + " refs/tags/v1.0.0 " + zeroOID + "\n"
		resDel, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(delStdin), GitHookOptions{HomeDir: home, Env: env})
		if err != nil || resDel.Blocked || !resDel.OK {
			t.Fatalf("expected genuine delete/tag-only stdin to pass, got (%+v, %v)", resDel, err)
		}
		if c := findHookCheck(t, resDel.Checks, "sweep_receipt"); c.Status != checks.StatusPass {
			t.Errorf("delete/tag-only sweep_receipt = %+v, want PASS", c)
		}

		// 4. Multi-ref push with duplicate LocalSHA fails cleanly for both refs when un-swept.
		dupStdin := "refs/heads/feat/push-hardening " + featSHA + " refs/heads/feat/dup-a " + featSHA + "\n" +
			"refs/heads/feat/push-hardening " + featSHA + " refs/heads/feat/dup-b " + zeroOID + "\n"
		resDupUnswept, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(dupStdin), GitHookOptions{HomeDir: home, Env: env})
		if err != nil || !resDupUnswept.Blocked {
			t.Fatalf("expected un-swept multi-ref push to block, got (%+v, %v)", resDupUnswept, err)
		}
		if c := findHookCheck(t, resDupUnswept.Checks, "no_force_push"); c.Status != checks.StatusPass {
			t.Errorf("no_force_push with LocalSHA==RemoteSHA = %+v, want PASS", c)
		}
		dupSweep := findHookCheck(t, resDupUnswept.Checks, "sweep_receipt")
		if dupSweep.Status != checks.StatusFail || !strings.Contains(dupSweep.Detail, "refs/heads/feat/dup-a") || !strings.Contains(dupSweep.Detail, "refs/heads/feat/dup-b") {
			t.Errorf("expected sweep_receipt failure listing both dup refs, got %+v", dupSweep)
		}

		// 5. Stamp receipt for featSHA; empty stdin, PRE_COMMIT_* (with ref name), and multi-ref dedup push all pass.
		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		stampCleanFeatureReceipt(t, ctx, repo, home, env, cfg, featSHA)

		resEmptyStamped, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{HomeDir: home, Env: env})
		if err != nil || resEmptyStamped.Blocked || !resEmptyStamped.OK {
			t.Fatalf("expected stamped empty-stdin pre-push to pass, got (%+v, %v)", resEmptyStamped, err)
		}

		envPCValid := testEnv(home)
		envPCValid["PRE_COMMIT_FROM_REF"] = zeroOID
		envPCValid["PRE_COMMIT_TO_REF"] = "HEAD"
		envPCValid["PRE_COMMIT_REMOTE_BRANCH"] = "feat/push-hardening"
		resPCValid, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{HomeDir: home, Env: envPCValid})
		if err != nil || resPCValid.Blocked || !resPCValid.OK {
			t.Fatalf("expected stamped PRE_COMMIT_* pre-push to pass, got (%+v, %v)", resPCValid, err)
		}

		resDupStamped, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(dupStdin), GitHookOptions{HomeDir: home, Env: env})
		if err != nil || resDupStamped.Blocked || !resDupStamped.OK {
			t.Fatalf("expected stamped multi-ref dedup pre-push to pass, got (%+v, %v)", resDupStamped, err)
		}
	})

	t.Run("PreCommitSinglePassNoRenamesMoveDetection", func(t *testing.T) {
		t.Parallel()
		codexProjectTOML := strings.Replace(
			strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1),
			`harnesses = ["claude"]`, `harnesses = ["codex"]`, 1,
		)
		repo, home, env := initTestGitRepo(t, codexProjectTOML)

		if _, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{}); err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		runTestGit(t, repo, "add", ".")
		runTestGit(t, repo, "commit", "-m", "sync AGENTS.md")
		testutil.SetBranchPureFS(t, repo, "feat/rename-guard")

		// 1. git mv AGENTS.md AGENTS_moved.md must trigger repo_sync FAIL via --no-renames D+A emission.
		runTestGit(t, repo, "mv", "AGENTS.md", "AGENTS_moved.md")
		resMoveAgents, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
		if err != nil || !resMoveAgents.Blocked {
			t.Fatalf("expected pre-commit to block git mv AGENTS.md, got (%+v, %v)", resMoveAgents, err)
		}
		if c := findHookCheck(t, resMoveAgents.Checks, "repo_sync"); c.Status != checks.StatusFail {
			t.Errorf("repo_sync after git mv AGENTS.md = %+v, want FAIL", c)
		}
		runTestGit(t, repo, "reset", "--hard", "HEAD")

		// 2. git mv docs/intent.md docs/intent_moved.md must trigger protected_files FAIL.
		runTestGit(t, repo, "mv", "docs/intent.md", "docs/intent_moved.md")
		resMoveProtected, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
		if err != nil || !resMoveProtected.Blocked {
			t.Fatalf("expected pre-commit to block git mv docs/intent.md, got (%+v, %v)", resMoveProtected, err)
		}
		if c := findHookCheck(t, resMoveProtected.Checks, "protected_files"); c.Status != checks.StatusFail {
			t.Errorf("protected_files after git mv docs/intent.md = %+v, want FAIL", c)
		}
		runTestGit(t, repo, "reset", "--hard", "HEAD")

		// 3. git mv README.md .env must trigger blocked_staged_globs FAIL (destination is A in --no-renames).
		runTestGit(t, repo, "mv", "README.md", ".env")
		resMoveBlocked, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
		if err != nil || !resMoveBlocked.Blocked {
			t.Fatalf("expected pre-commit to block git mv README.md .env, got (%+v, %v)", resMoveBlocked, err)
		}
		if c := findHookCheck(t, resMoveBlocked.Checks, "blocked_staged_globs"); c.Status != checks.StatusFail {
			t.Errorf("blocked_staged_globs after git mv README.md .env = %+v, want FAIL", c)
		}
	})

	t.Run("CommitMsgFastPathZeroGitAndDelegatedReceiptIntegrity", func(t *testing.T) {
		t.Parallel()

		// 1. Fast path without STEWARDKIT_REQUIRE_FIX_VERIFY=1 performs 0 git spawns:
		// succeeds with PATH="" in a non-git directory (both Project Mode and Global Mode).
		nonGitProject := t.TempDir()
		homeNoGit := t.TempDir()
		writeTestFile(t, filepath.Join(nonGitProject, ".maldrek.toml"), minimalProjectTOML, 0o644)
		msgNoGit := filepath.Join(nonGitProject, "COMMIT_EDITMSG")
		writeTestFile(t, msgNoGit, "feat: zero git fast path\n", 0o644)

		emptyPathEnv := map[string]string{
			"PATH":            "",
			"HOME":            homeNoGit,
			"USERPROFILE":     homeNoGit,
			"XDG_CONFIG_HOME": filepath.Join(homeNoGit, ".config"),
			"XDG_STATE_HOME":  filepath.Join(homeNoGit, ".local", "state"),
			"XDG_CACHE_HOME":  filepath.Join(homeNoGit, ".cache"),
			"LOCALAPPDATA":    filepath.Join(homeNoGit, "AppData", "Local"),
			"APPDATA":         filepath.Join(homeNoGit, "AppData", "Roaming"),
		}
		resFastProject, err := RunGitHook(ctx, nonGitProject, "commit-msg", []string{msgNoGit}, nil, GitHookOptions{
			HomeDir: homeNoGit,
			Env:     emptyPathEnv,
		})
		if err != nil || resFastProject.Blocked || !resFastProject.OK {
			t.Fatalf("project commit-msg fast path with PATH=\"\" in non-git dir failed: (%+v, %v)", resFastProject, err)
		}

		nonGitGlobal := t.TempDir()
		msgGlobal := filepath.Join(nonGitGlobal, "COMMIT_EDITMSG")
		writeTestFile(t, msgGlobal, "chore: global zero git fast path\n", 0o644)
		resFastGlobal, err := RunGitHook(ctx, nonGitGlobal, "commit-msg", []string{msgGlobal}, nil, GitHookOptions{
			HomeDir: homeNoGit,
			Env:     emptyPathEnv,
		})
		if err != nil || resFastGlobal.Blocked || !resFastGlobal.OK {
			t.Fatalf("global commit-msg fast path with PATH=\"\" in non-git dir failed: (%+v, %v)", resFastGlobal, err)
		}

		// Light profile skips git spawns even when STEWARDKIT_REQUIRE_FIX_VERIFY=1.
		nonGitLight := t.TempDir()
		lightTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "light"`, 1)
		writeTestFile(t, filepath.Join(nonGitLight, ".maldrek.toml"), lightTOML, 0o644)
		msgLight := filepath.Join(nonGitLight, "COMMIT_EDITMSG")
		writeTestFile(t, msgLight, "fix: light profile skips fix-verify\n", 0o644)
		lightEnv := make(map[string]string, len(emptyPathEnv)+1)
		for k, v := range emptyPathEnv {
			lightEnv[k] = v
		}
		lightEnv["STEWARDKIT_REQUIRE_FIX_VERIFY"] = "1"
		resFastLight, err := RunGitHook(ctx, nonGitLight, "commit-msg", []string{msgLight}, nil, GitHookOptions{
			HomeDir: homeNoGit,
			Env:     lightEnv,
		})
		if err != nil || resFastLight.Blocked || !resFastLight.OK {
			t.Fatalf("light-profile commit-msg with STEWARDKIT_REQUIRE_FIX_VERIFY=1 failed: (%+v, %v)", resFastLight, err)
		}

		// 2. Delegated receipt integrity under STEWARDKIT_REQUIRE_FIX_VERIFY=1 in a real git repo.
		repo, home, _ := initTestGitRepo(t, minimalProjectTOML)
		testutil.SetBranchPureFS(t, repo, "feat/commit-msg-receipt")
		writeTestFile(t, filepath.Join(repo, "fix.go"), "package main\nfunc fix() {}\n", 0o644)
		runTestGit(t, repo, "add", "fix.go")
		runTestGit(t, repo, "commit", "-m", "round 2 fix")

		msgFile := filepath.Join(repo, ".git", "COMMIT_EDITMSG")
		writeTestFile(t, msgFile, "fix: round 2 class fix\n", 0o644)

		envFix := testEnv(home)
		envFix["STEWARDKIT_REQUIRE_FIX_VERIFY"] = "1"

		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: envFix})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", "", cfg)
		if err != nil || zeroExit {
			t.Fatalf("ComputeNonExemptTreeHash = (%q, %v, %v)", treeHash, zeroExit, err)
		}
		storeDir, err := sweepreceipt.ResolveReceiptStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: envFix})
		if err != nil {
			t.Fatalf("ResolveReceiptStoreDir: %v", err)
		}
		receiptPath := filepath.Join(storeDir, treeHash+".json")

		writeTamperedReceipt := func(rec sweepreceipt.SweepReceipt) {
			t.Helper()
			payload, merr := prescreens.MarshalJSONNoEscape(rec)
			if merr != nil {
				t.Fatalf("marshal tampered receipt: %v", merr)
			}
			writeTestFile(t, receiptPath, string(payload)+"\n", 0o600)
		}

		cleanStamp := sweepreceipt.PassStamp{
			Pass:          sweepreceipt.PassFixVerify,
			AgentID:       "triager-1",
			LoadedSkill:   "triage",
			Findings:      0,
			SeverityTally: "0/0/0/0",
			PreCommit:     true,
			StampedAt:     "2026-12-19T23:00:00Z",
		}

		// 2a. Bad schema_version rejected.
		writeTamperedReceipt(sweepreceipt.SweepReceipt{
			SchemaVersion:     999,
			NonExemptTreeHash: treeHash,
			Stamps:            []sweepreceipt.PassStamp{cleanStamp},
		})
		resBadSchema, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFix})
		if err != nil || !resBadSchema.Blocked {
			t.Fatalf("expected bad schema_version receipt to block, got (%+v, %v)", resBadSchema, err)
		}
		if c := findHookCheck(t, resBadSchema.Checks, "fix_verify_receipt"); c.Status != checks.StatusFail {
			t.Errorf("bad schema_version fix_verify_receipt = %+v, want FAIL", c)
		}

		// 2b. Mismatched non_exempt_tree_hash rejected.
		writeTamperedReceipt(sweepreceipt.SweepReceipt{
			SchemaVersion:     sweepreceipt.CurrentSchemaVersion,
			NonExemptTreeHash: strings.Repeat("a", 64),
			Stamps:            []sweepreceipt.PassStamp{cleanStamp},
		})
		resBadHash, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFix})
		if err != nil || !resBadHash.Blocked {
			t.Fatalf("expected mismatched non_exempt_tree_hash receipt to block, got (%+v, %v)", resBadHash, err)
		}
		if c := findHookCheck(t, resBadHash.Checks, "fix_verify_receipt"); c.Status != checks.StatusFail {
			t.Errorf("mismatched tree hash fix_verify_receipt = %+v, want FAIL", c)
		}

		// 2c. Anonymous agent_id rejected under orchestration_mode=subagents (Hard Ban #3).
		anonStamp := cleanStamp
		anonStamp.AgentID = ""
		writeTamperedReceipt(sweepreceipt.SweepReceipt{
			SchemaVersion:     sweepreceipt.CurrentSchemaVersion,
			NonExemptTreeHash: treeHash,
			Stamps:            []sweepreceipt.PassStamp{anonStamp},
		})
		resAnon, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFix})
		if err != nil || !resAnon.Blocked {
			t.Fatalf("expected anonymous agent_id fix-verify stamp to block under subagents, got (%+v, %v)", resAnon, err)
		}
		if c := findHookCheck(t, resAnon.Checks, "fix_verify_receipt"); c.Status != checks.StatusFail || !strings.Contains(c.Detail, "Hard Ban #3") {
			t.Errorf("anonymous agent_id fix_verify_receipt = %+v, want Hard Ban #3 FAIL", c)
		}

		// 2d. Last-write-wins: earlier clean stamp overridden by later dirty stamp is rejected.
		dirtyStamp := cleanStamp
		dirtyStamp.Findings = 2
		writeTamperedReceipt(sweepreceipt.SweepReceipt{
			SchemaVersion:     sweepreceipt.CurrentSchemaVersion,
			NonExemptTreeHash: treeHash,
			Stamps:            []sweepreceipt.PassStamp{cleanStamp, dirtyStamp},
		})
		resDirtyLast, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFix})
		if err != nil || !resDirtyLast.Blocked {
			t.Fatalf("expected last-write-wins dirty fix-verify stamp to block, got (%+v, %v)", resDirtyLast, err)
		}
		if c := findHookCheck(t, resDirtyLast.Checks, "fix_verify_receipt"); c.Status != checks.StatusFail {
			t.Errorf("last-write-wins dirty fix_verify_receipt = %+v, want FAIL", c)
		}

		// 2e. Genuine clean stamped receipt passes.
		_ = os.Remove(receiptPath)
		writeTestFile(t, filepath.Join(repo, "staged_fix.go"), "package app\nfunc Fix() int { return 1 }\n", 0o644)
		runTestGit(t, repo, "add", "staged_fix.go")
		if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
			BaseRef: "main", Pass: sweepreceipt.PassFixVerify, AgentID: "triager-1",
			LoadedSkill: "triage", Findings: 0, SeverityTally: "0/0/0/0",
			PreCommit: true, HomeDir: home, Config: cfg, Env: envFix,
		}); err != nil {
			t.Fatalf("StampPass fix-verify: %v", err)
		}
		resValid, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFix})
		if err != nil || resValid.Blocked || !resValid.OK {
			t.Fatalf("expected clean attributed fix-verify receipt to pass, got (%+v, %v)", resValid, err)
		}
		if c := findHookCheck(t, resValid.Checks, "fix_verify_receipt"); c.Status != checks.StatusPass {
			t.Errorf("valid fix_verify_receipt = %+v, want PASS", c)
		}
	})

	t.Run("PRE130C_R1_5_IgnorecaseDefaultBranchPreCommitAndPrePush", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)
		runGit := func(args ...string) string {
			t.Helper()
			res, err := gitutil.RunGit(ctx, repo, args...)
			if err != nil {
				t.Fatalf("git %v: %v (stderr: %s)", args, err, res.Stderr)
			}
			return strings.TrimSpace(res.Stdout)
		}

		// Enable core.ignorecase=true and rename default branch main -> MAIN (2-step for case-insensitive FS)
		// while config has default_branch = "main".
		runGit("config", "core.ignorecase", "true")
		runGit("branch", "-m", "main", "main_tmp")
		runGit("branch", "-m", "main_tmp", "MAIN")
		headSHA := testutil.HeadOIDPureFS(t, repo)

		// 1. pre-commit on MAIN must block default_branch under core.ignorecase=true.
		if err := os.WriteFile(filepath.Join(repo, "ok.go"), []byte("package app\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "ok.go")
		pcRes, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{
			HomeDir: home,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-commit on MAIN): %v", err)
		}
		if pcRes.OK || !pcRes.Blocked {
			t.Errorf("pre-commit on MAIN (core.ignorecase=true) = %+v, want blocked", pcRes)
		}
		if c := findHookCheck(t, pcRes.Checks, "default_branch"); c.Status != checks.StatusFail {
			t.Errorf("pre-commit default_branch on MAIN = %+v, want FAIL", c)
		}

		// 2. pre-push targeting refs/heads/MAIN must block default_branch_push under core.ignorecase=true.
		zeroOID := strings.Repeat("0", 40)
		pushMainStdin := strings.NewReader("refs/heads/MAIN " + headSHA + " refs/heads/MAIN " + zeroOID + "\n")
		ppMainRes, err := RunGitHook(ctx, repo, "pre-push", nil, pushMainStdin, GitHookOptions{
			HomeDir: home,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-push to MAIN): %v", err)
		}
		if ppMainRes.OK || !ppMainRes.Blocked {
			t.Errorf("pre-push to refs/heads/MAIN (core.ignorecase=true) = %+v, want blocked", ppMainRes)
		}
		if c := findHookCheck(t, ppMainRes.Checks, "default_branch_push"); c.Status != checks.StatusFail {
			t.Errorf("pre-push default_branch_push to MAIN = %+v, want FAIL", c)
		}

		// 3. Switching to a feature branch feat/ok passes default_branch on pre-commit and default_branch_push on pre-push.
		testutil.SetBranchPureFS(t, repo, "feat/ok")
		pcFeatRes, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{
			HomeDir: home,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-commit on feat/ok): %v", err)
		}
		if c := findHookCheck(t, pcFeatRes.Checks, "default_branch"); c.Status != checks.StatusPass {
			t.Errorf("pre-commit default_branch on feat/ok = %+v, want PASS", c)
		}

		pushFeatStdin := strings.NewReader("refs/heads/feat/ok " + headSHA + " refs/heads/feat/ok " + zeroOID + "\n")
		ppFeatRes, err := RunGitHook(ctx, repo, "pre-push", nil, pushFeatStdin, GitHookOptions{
			HomeDir: home,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-push to feat/ok): %v", err)
		}
		if c := findHookCheck(t, ppFeatRes.Checks, "default_branch_push"); c.Status != checks.StatusPass {
			t.Errorf("pre-push default_branch_push to feat/ok = %+v, want PASS", c)
		}
	})

	t.Run("PRE130C_R2_3_IgnorecaseRefPrefixPrePushGuards", func(t *testing.T) {
		t.Parallel()
		strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1)
		repo, home, baseEnv := initTestGitRepo(t, strictTOML)
		runGit := func(args ...string) string {
			t.Helper()
			res, err := gitutil.RunGit(ctx, repo, args...)
			if err != nil {
				t.Fatalf("git %v: %v (stderr: %s)", args, err, res.Stderr)
			}
			return strings.TrimSpace(res.Stdout)
		}

		runGit("config", "core.ignorecase", "true")
		testutil.SetBranchPureFS(t, repo, "release/next")
		baseSHA := testutil.HeadOIDPureFS(t, repo)
		testutil.SetBranchPureFS(t, repo, "feat/unswept")
		if err := os.WriteFile(filepath.Join(repo, "unswept.go"), []byte("package app\n\nfunc Unswept() int { return 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "unswept.go")
		runGit("commit", "-m", "unswept feature commit")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		zeroOID := strings.Repeat("0", 40)

		// 1. Pushing refs/HEADS/feat/unswept under core.ignorecase=true MUST fail sweep_receipt (Hard Ban #2).
		unsweptStdin := strings.NewReader("refs/heads/feat/unswept " + headSHA + " refs/HEADS/feat/unswept " + zeroOID + "\n")
		resUnswept, err := RunGitHook(ctx, repo, "pre-push", nil, unsweptStdin, GitHookOptions{
			HomeDir: home,
			Env:     baseEnv,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-push refs/HEADS/feat/unswept): %v", err)
		}
		if resUnswept.OK || !resUnswept.Blocked {
			t.Errorf("pre-push refs/HEADS/feat/unswept = %+v, want blocked", resUnswept)
		}
		if c := findHookCheck(t, resUnswept.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
			t.Errorf("sweep_receipt for refs/HEADS/feat/unswept = %+v, want FAIL", c)
		}

		// 2. Pushing refs/HEADS/release/next when STEWARDKIT_BASE_REF=release/next under core.ignorecase=true
		// MUST trigger self-referential base protection on BOTH sweep_receipt and check_bar.
		envBase := make(map[string]string, len(baseEnv)+1)
		for k, v := range baseEnv {
			envBase[k] = v
		}
		envBase["STEWARDKIT_BASE_REF"] = "release/next"
		selfRefStdin := strings.NewReader("refs/heads/release/next " + baseSHA + " refs/HEADS/release/next " + zeroOID + "\n")
		resSelfRef, err := RunGitHook(ctx, repo, "pre-push", nil, selfRefStdin, GitHookOptions{
			HomeDir: home,
			Env:     envBase,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-push self-ref refs/HEADS/release/next): %v", err)
		}
		if resSelfRef.OK || !resSelfRef.Blocked {
			t.Errorf("pre-push self-ref refs/HEADS/release/next = %+v, want blocked", resSelfRef)
		}
		if c := findHookCheck(t, resSelfRef.Checks, "check_bar"); c.Status != checks.StatusFail || !strings.Contains(c.Detail, "cannot match pushed branch ref") {
			t.Errorf("check_bar for self-ref refs/HEADS/release/next = %+v, want FAIL cannot match pushed branch ref", c)
		}
		if c := findHookCheck(t, resSelfRef.Checks, "sweep_receipt"); c.Status != checks.StatusFail || !strings.Contains(c.Detail, "cannot match pushed branch ref") {
			t.Errorf("sweep_receipt for self-ref refs/HEADS/release/next = %+v, want FAIL cannot match pushed branch ref", c)
		}

		// Direct check: refs/REMOTES/origin/release/next base ref vs refs/HEADS/release/next push triggers self-ref when caseInsensitive=true.
		if !isSelfReferentialPrePushBase("", "refs/REMOTES/origin/release/next", prePushUpdate{
			LocalRef:  "refs/HEADS/release/next",
			LocalSHA:  baseSHA,
			RemoteRef: "refs/HEADS/release/next",
			RemoteSHA: zeroOID,
		}, true) {
			t.Errorf("isSelfReferentialPrePushBase(refs/REMOTES/origin/release/next vs refs/HEADS/release/next, icase=true) = false, want true")
		}

		// 3. PRE_COMMIT_REMOTE_BRANCH=REFS/HEADS/main under core.ignorecase=true MUST NOT rewrite to
		// refs/heads/REFS/HEADS/main and MUST fail default_branch_push.
		envPCMain := make(map[string]string, len(baseEnv)+2)
		for k, v := range baseEnv {
			envPCMain[k] = v
		}
		envPCMain["PRE_COMMIT_REMOTE_BRANCH"] = "REFS/HEADS/main"
		envPCMain["PRE_COMMIT_TO_REF"] = headSHA
		resPCMain, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(""), GitHookOptions{
			HomeDir: home,
			Env:     envPCMain,
		})
		if err != nil {
			t.Fatalf("RunGitHook(pre-push PRE_COMMIT_REMOTE_BRANCH=REFS/HEADS/main): %v", err)
		}
		if resPCMain.OK || !resPCMain.Blocked {
			t.Errorf("pre-push PRE_COMMIT_REMOTE_BRANCH=REFS/HEADS/main = %+v, want blocked", resPCMain)
		}
		if c := findHookCheck(t, resPCMain.Checks, "default_branch_push"); c.Status != checks.StatusFail {
			t.Errorf("default_branch_push for PRE_COMMIT_REMOTE_BRANCH=REFS/HEADS/main = %+v, want FAIL", c)
		}
	})
}

func stampCleanFeatureReceiptForBase(
	t *testing.T,
	ctx context.Context,
	repo, home string,
	env map[string]string,
	cfg *config.Config,
	baseRef, headSHA string,
) {
	t.Helper()
	treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, baseRef, headSHA, cfg)
	if err != nil || zeroExit {
		t.Fatalf("ComputeNonExemptTreeHash(%s) = (%q, %v, %v)", baseRef, treeHash, zeroExit, err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	if _, err := sweepreceipt.RecordPendingReceipt(
		repo, baseRef, headSHA, treeHash, false,
		[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
		cfg, resolveOpts,
	); err != nil {
		t.Fatalf("RecordPendingReceipt: %v", err)
	}
	for _, p := range []struct {
		pass, agent, skill string
	}{
		{sweepreceipt.PassCodeReview, "reviewer-1", "backend"},
		{sweepreceipt.PassTriage, "triager-2", "triage"},
	} {
		if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
			BaseRef: baseRef, Pass: p.pass, AgentID: p.agent,
			LoadedSkill: p.skill, ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0",
			HomeDir: home, Config: cfg, Env: env,
		}); err != nil {
			t.Fatalf("StampPass %s: %v", p.pass, err)
		}
	}
}

func TestGitHooksRunRollingReleaseBaseRefOverride(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	strictTOML := strings.Replace(
		strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1),
		`harnesses = ["claude"]`, "harnesses = [\"claude\"]\nrequire_specialist_skills = false", 1,
	) + "\n[maldrek.workflow]\nstate_machine = \"off\"\nsiblings_checked_mode = \"off\"\n\n[maldrek.specialists]\nrequire_explicit_model = \"off\"\n"
	repo, home, baseEnv := initTestGitRepo(t, strictTOML)
	cloneEnv := func(extra map[string]string) map[string]string {
		out := make(map[string]string, len(baseEnv)+len(extra))
		for k, v := range baseEnv {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	// Build rolling-release topology:
	// main -> release/next (already merged docs/intent.md) -> feat/wave (non-protected code change).
	runTestGit(t, repo, "checkout", "-b", "release/next", "main")
	writeTestFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\n\nMerged rolling release update.\n", 0o644)
	runTestGit(t, repo, "add", "docs/intent.md")
	runTestGit(t, repo, "commit", "-m", "merge wave 3 into release/next")

	runTestGit(t, repo, "checkout", "-b", "feat/wave", "release/next")
	writeTestFile(t, filepath.Join(repo, "wave.go"), "package main\nfunc wave() {}\n", 0o644)
	runTestGit(t, repo, "add", "wave.go")

	// 1. pre-commit uses StagedOnly: true (SYS-02): ignores prior-branch committed docs/intent.md
	// AND unstaged working-tree edits to docs/intent.md when only wave.go is staged.
	writeTestFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\n\nUnstaged dirty edit ignored by pre-commit --staged.\n", 0o644)
	resDefaultPre, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: baseEnv})
	if err != nil || resDefaultPre.Blocked || !resDefaultPre.OK {
		t.Fatalf("pre-commit (--staged) with unstaged docs/intent.md expected pass, got (%+v, %v)", resDefaultPre, err)
	}
	if c := findHookCheck(t, resDefaultPre.Checks, "check_bar"); c.Status != checks.StatusPass {
		t.Errorf("pre-commit (--staged) check_bar = %+v, want PASS", c)
	}

	// With STEWARDKIT_BASE_REF=release/next, pre-commit also passes cleanly.
	envRelease := cloneEnv(map[string]string{"STEWARDKIT_BASE_REF": "release/next"})
	resReleasePre, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || resReleasePre.Blocked || !resReleasePre.OK {
		t.Fatalf("pre-commit with STEWARDKIT_BASE_REF=release/next expected pass, got (%+v, %v)", resReleasePre, err)
	}

	// 2. Staging docs/intent.md STILL blocks pre-commit (both protected_files and check_bar).
	writeTestFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\n\nUnapproved edit on feat/wave.\n", 0o644)
	runTestGit(t, repo, "add", "docs/intent.md")
	resUnapprovedIntent, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || !resUnapprovedIntent.Blocked {
		t.Fatalf("pre-commit with staged docs/intent.md under STEWARDKIT_BASE_REF=release/next expected block, got (%+v, %v)", resUnapprovedIntent, err)
	}
	if c := findHookCheck(t, resUnapprovedIntent.Checks, "protected_files"); c.Status != checks.StatusFail {
		t.Errorf("protected_files on new staged docs/intent.md = %+v, want FAIL", c)
	}
	if c := findHookCheck(t, resUnapprovedIntent.Checks, "check_bar"); c.Status != checks.StatusFail || !strings.Contains(c.Detail, "protected_files") {
		t.Errorf("check_bar on new staged docs/intent.md = %+v, want protected_files FAIL", c)
	}
	runTestGit(t, repo, "checkout", "HEAD", "--", "docs/intent.md")

	// Commit wave.go on feat/wave for pre-push and commit-msg checks.
	runTestGit(t, repo, "commit", "-m", "feat: wave change")
	featSHA := testutil.HeadOIDPureFS(t, repo)
	zeroOID := strings.Repeat("0", 40)

	// 3. pre-commit on main with STEWARDKIT_BASE_REF=release/next STILL blocks default_branch.
	runTestGit(t, repo, "checkout", "main")
	resMainBlocked, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || !resMainBlocked.Blocked {
		t.Fatalf("pre-commit on main with STEWARDKIT_BASE_REF=release/next expected block, got (%+v, %v)", resMainBlocked, err)
	}
	if c := findHookCheck(t, resMainBlocked.Checks, "default_branch"); c.Status != checks.StatusFail {
		t.Errorf("default_branch on main with STEWARDKIT_BASE_REF=release/next = %+v, want FAIL", c)
	}
	runTestGit(t, repo, "checkout", "feat/wave")

	// 4. pre-push uses StagedOnly: false (full committed diffBase..HEAD):
	// without STEWARDKIT_BASE_REF, pre-push diffs main..HEAD -> fails check_bar (protected_files).
	pushFeatStdin := "refs/heads/feat/wave " + featSHA + " refs/heads/feat/wave " + zeroOID + "\n"
	resPushDefaultBase, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushFeatStdin), GitHookOptions{HomeDir: home, Env: baseEnv})
	if err != nil || !resPushDefaultBase.Blocked {
		t.Fatalf("pre-push without STEWARDKIT_BASE_REF expected block on main..HEAD, got (%+v, %v)", resPushDefaultBase, err)
	}
	if c := findHookCheck(t, resPushDefaultBase.Checks, "check_bar"); c.Status != checks.StatusFail || !strings.Contains(c.Detail, "protected_files") {
		t.Errorf("pre-push without STEWARDKIT_BASE_REF check_bar = %+v, want protected_files FAIL", c)
	}

	// With STEWARDKIT_BASE_REF=release/next, pre-push verifies sweep receipt stamped for --base release/next
	// AND still blocks direct push to refs/heads/main (default_branch_push).
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: envRelease})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	stampCleanFeatureReceiptForBase(t, ctx, repo, home, envRelease, cfg, "release/next", featSHA)

	resPushOK, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushFeatStdin), GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || resPushOK.Blocked || !resPushOK.OK {
		t.Fatalf("pre-push with STEWARDKIT_BASE_REF=release/next expected pass, got (%+v, %v)", resPushOK, err)
	}
	if c := findHookCheck(t, resPushOK.Checks, "sweep_receipt"); c.Status != checks.StatusPass {
		t.Errorf("pre-push sweep_receipt = %+v, want PASS", c)
	}

	pushMainStdin := "refs/heads/feat/wave " + featSHA + " refs/heads/main " + zeroOID + "\n"
	resPushMain, err := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushMainStdin), GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || !resPushMain.Blocked {
		t.Fatalf("pre-push to refs/heads/main with STEWARDKIT_BASE_REF=release/next expected block, got (%+v, %v)", resPushMain, err)
	}
	if c := findHookCheck(t, resPushMain.Checks, "default_branch_push"); c.Status != checks.StatusFail {
		t.Errorf("default_branch_push with STEWARDKIT_BASE_REF=release/next = %+v, want FAIL", c)
	}

	// Create tag and remote-tracking ref aliases pointing at featSHA for C2/S1 bypass pinning.
	runTestGit(t, repo, "tag", "v-head", featSHA)
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/feat/wave", featSHA)

	// 5. Self-referential branch refs (feat/wave, refs/heads/feat/wave, origin/feat/wave,
	// refs/remotes/origin/feat/wave) fail closed across pre-commit, pre-push, and commit-msg.
	msgFile := filepath.Join(repo, ".git", "COMMIT_EDITMSG")
	writeTestFile(t, msgFile, "fix: round 2 fix on rolling branch\n", 0o644)

	for _, selfRef := range []string{
		"feat/wave",
		"refs/heads/feat/wave",
		"origin/feat/wave",
		"refs/remotes/origin/feat/wave",
	} {
		envSelf := cloneEnv(map[string]string{"STEWARDKIT_BASE_REF": selfRef})
		if res, berr := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envSelf}); berr == nil {
			t.Errorf("pre-commit with self-referential STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", selfRef, res)
		}
		if res, berr := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushFeatStdin), GitHookOptions{HomeDir: home, Env: envSelf}); berr == nil {
			t.Errorf("pre-push with self-referential STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", selfRef, res)
		}
		envSelfFix := cloneEnv(map[string]string{
			"STEWARDKIT_REQUIRE_FIX_VERIFY": "1",
			"STEWARDKIT_BASE_REF":           selfRef,
		})
		if res, berr := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envSelfFix}); berr == nil {
			t.Errorf("commit-msg with self-referential STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", selfRef, res)
		}
	}

	// Cross-branch pre-push (checked out on feat/other, pushing refs/heads/feat/wave while
	// STEWARDKIT_BASE_REF targets feat/wave or origin/feat/wave) fails closed on BOTH sweep_receipt & check_bar.
	runTestGit(t, repo, "checkout", "-b", "feat/other", "release/next")
	for _, pushedSelfRef := range []string{"feat/wave", "origin/feat/wave"} {
		envCrossSelf := cloneEnv(map[string]string{"STEWARDKIT_BASE_REF": pushedSelfRef})
		resCross, cerr := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushFeatStdin), GitHookOptions{HomeDir: home, Env: envCrossSelf})
		if cerr != nil || !resCross.Blocked || resCross.OK {
			t.Fatalf("cross-branch pre-push with STEWARDKIT_BASE_REF=%q expected blocked result, got (%+v, %v)", pushedSelfRef, resCross, cerr)
		}
		if c := findHookCheck(t, resCross.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
			t.Errorf("cross-branch self-ref (%s) sweep_receipt = %+v, want FAIL", pushedSelfRef, c)
		}
		if c := findHookCheck(t, resCross.Checks, "check_bar"); c.Status != checks.StatusFail {
			t.Errorf("cross-branch self-ref (%s) check_bar = %+v, want FAIL", pushedSelfRef, c)
		}
	}
	runTestGit(t, repo, "checkout", "feat/wave")

	// Case-insensitive self-referential match (e.g., macOS APFS / Windows NTFS).
	if !branchNamesEqual("FEAT/WAVE", "feat/wave", true) {
		t.Errorf("branchNamesEqual(FEAT/WAVE, feat/wave, true) = false, want true")
	}
	if !isSelfReferentialPrePushBase("FEAT/WAVE", "origin/FEAT/WAVE", prePushUpdate{
		LocalRef:  "refs/heads/feat/wave",
		RemoteRef: "refs/heads/feat/wave",
	}, true) {
		t.Errorf("isSelfReferentialPrePushBase case-insensitive match = false, want true")
	}
	if _, valErr := validateExplicitBaseBranch(ctx, repo, "feat/wave", true); valErr == nil {
		t.Errorf("validateExplicitBaseBranch(feat/wave, caseInsensitive=true) = nil, want error")
	}

	// 6. commit-msg with STEWARDKIT_REQUIRE_FIX_VERIFY=1 + STEWARDKIT_BASE_REF=release/next verifies fix-verify receipt.
	writeTestFile(t, filepath.Join(repo, "staged_fix.go"), "package app\nfunc RelFix() int { return 1 }\n", 0o644)
	runTestGit(t, repo, "add", "staged_fix.go")
	envFixRelease := cloneEnv(map[string]string{
		"STEWARDKIT_REQUIRE_FIX_VERIFY": "1",
		"STEWARDKIT_BASE_REF":           "release/next",
	})
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "release/next", Pass: sweepreceipt.PassFixVerify, AgentID: "triager-1",
		LoadedSkill: "triage", Findings: 0, SeverityTally: "0/0/0/0",
		PreCommit: true, HomeDir: home, Config: cfg, Env: envFixRelease,
	}); err != nil {
		t.Fatalf("StampPass fix-verify (release/next): %v", err)
	}
	resCommitMsg, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envFixRelease})
	if err != nil || resCommitMsg.Blocked || !resCommitMsg.OK {
		t.Fatalf("commit-msg with STEWARDKIT_BASE_REF=release/next expected pass, got (%+v, %v)", resCommitMsg, err)
	}
	if c := findHookCheck(t, resCommitMsg.Checks, "fix_verify_receipt"); c.Status != checks.StatusPass {
		t.Errorf("commit-msg fix_verify_receipt = %+v, want PASS", c)
	}

	// 7. Fail-closed rejections: HEAD/@ revspecs, raw full/short SHAs, tags, invalid refs, and nonexistent refs.
	for _, badRef := range []string{
		"HEAD",
		"@",
		"-bad",
		"HEAD~0",
		"HEAD^0",
		"@~0",
		"@{0}",
		"HEAD^{commit}",
		"refs/heads/feat/wave~0",
		featSHA,
		featSHA[:7],
		"refs/tags/v-head",
		"refs/heads/nonexistent",
	} {
		envBad := cloneEnv(map[string]string{"STEWARDKIT_BASE_REF": badRef})
		if res, berr := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envBad}); berr == nil {
			t.Errorf("pre-commit with STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", badRef, res)
		}
		if res, berr := RunGitHook(ctx, repo, "pre-push", nil, strings.NewReader(pushFeatStdin), GitHookOptions{HomeDir: home, Env: envBad}); berr == nil {
			t.Errorf("pre-push with STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", badRef, res)
		}
		envBadFix := cloneEnv(map[string]string{
			"STEWARDKIT_REQUIRE_FIX_VERIFY": "1",
			"STEWARDKIT_BASE_REF":           badRef,
		})
		if res, berr := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{HomeDir: home, Env: envBadFix}); berr == nil {
			t.Errorf("commit-msg with STEWARDKIT_BASE_REF=%q succeeded (%+v), want error", badRef, res)
		}
	}

	// 8. Brand-new branch directly at release/next (0 commits ahead, baseSHA == headSHA, distinct branch name)
	// MUST still pass pre-commit with STEWARDKIT_BASE_REF=release/next.
	runTestGit(t, repo, "checkout", "-b", "feat/fresh", "release/next")
	writeTestFile(t, filepath.Join(repo, "fresh.go"), "package main\nfunc fresh() {}\n", 0o644)
	runTestGit(t, repo, "add", "fresh.go")
	resFreshPre, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: envRelease})
	if err != nil || resFreshPre.Blocked || !resFreshPre.OK {
		t.Fatalf("brand-new branch at release/next (baseSHA == headSHA) pre-commit expected pass, got (%+v, %v)", resFreshPre, err)
	}
	runTestGit(t, repo, "reset", "--hard", "HEAD")
	runTestGit(t, repo, "checkout", "feat/wave")

	// 9. Explicit opts.BaseRef overrides STEWARDKIT_BASE_REF.
	envWrongBase := cloneEnv(map[string]string{"STEWARDKIT_BASE_REF": "main"})
	resExplicitOverride, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{
		BaseRef: "release/next",
		HomeDir: home,
		Env:     envWrongBase,
	})
	if err != nil || resExplicitOverride.Blocked || !resExplicitOverride.OK {
		t.Fatalf("opts.BaseRef=release/next overriding STEWARDKIT_BASE_REF=main expected pass, got (%+v, %v)", resExplicitOverride, err)
	}

	// 10. commit-msg fast path without STEWARDKIT_REQUIRE_FIX_VERIFY=1 still performs 0 git spawns
	// (succeeds with PATH="" even when STEWARDKIT_BASE_REF is set).
	envNoGitFast := cloneEnv(map[string]string{
		"PATH":                "",
		"STEWARDKIT_BASE_REF": "HEAD",
	})
	resFastZeroGit, err := RunGitHook(ctx, repo, "commit-msg", []string{msgFile}, nil, GitHookOptions{
		HomeDir: home,
		Env:     envNoGitFast,
	})
	if err != nil || resFastZeroGit.Blocked || !resFastZeroGit.OK {
		t.Fatalf("commit-msg fast path with PATH=\"\" expected pass (0 git spawns), got (%+v, %v)", resFastZeroGit, err)
	}

	// 11. Unborn HEAD (brand-new repo initial commit on default branch with staged docs/intent.md):
	// default_branch and protected_files PASS, while blocked_staged_globs remains enforced.
	t.Run("UnbornHeadInitialCommitAllowsDefaultBranchAndProtectedFiles", func(t *testing.T) {
		unbornRepo := t.TempDir()
		unbornHome := t.TempDir()
		unbornEnv := map[string]string{"HOME": unbornHome, "USERPROFILE": unbornHome}

		testutil.CloneGitRepo(t, unbornRepo, "main")
		writeTestFile(t, filepath.Join(unbornRepo, ".maldrek.toml"), minimalProjectTOML, 0o644)
		writeTestFile(t, filepath.Join(unbornRepo, "docs", "intent.md"), "# Intent\nInitial repo intent.\n", 0o644)
		if _, err := installer.SyncRepo(ctx, unbornRepo, installer.SyncOptions{}); err != nil {
			t.Fatalf("SyncRepo(unbornRepo): %v", err)
		}
		runTestGit(t, unbornRepo, "add", ".maldrek.toml", "docs/intent.md", "CLAUDE.md")

		resUnborn, err := RunGitHook(ctx, unbornRepo, "pre-commit", nil, nil, GitHookOptions{
			HomeDir: unbornHome,
			Env:     unbornEnv,
		})
		if err != nil || resUnborn.Blocked || !resUnborn.OK {
			t.Fatalf("unborn HEAD pre-commit expected pass, got (%+v, %v)", resUnborn, err)
		}
		if c := findHookCheck(t, resUnborn.Checks, "default_branch"); c.Status != checks.StatusPass || !strings.Contains(c.Detail, "unborn HEAD") {
			t.Errorf("unborn HEAD default_branch = %+v, want PASS (unborn HEAD)", c)
		}
		if c := findHookCheck(t, resUnborn.Checks, "protected_files"); c.Status != checks.StatusPass || !strings.Contains(c.Detail, "unborn HEAD") {
			t.Errorf("unborn HEAD protected_files = %+v, want PASS (unborn HEAD)", c)
		}

		// Staging a blocked file (.env) on unborn HEAD must STILL fail blocked_staged_globs.
		writeTestFile(t, filepath.Join(unbornRepo, ".env"), "SECRET=1\n", 0o600)
		runTestGit(t, unbornRepo, "add", "-f", ".env")
		resBlocked, err := RunGitHook(ctx, unbornRepo, "pre-commit", nil, nil, GitHookOptions{
			HomeDir: unbornHome,
			Env:     unbornEnv,
		})
		if err != nil || !resBlocked.Blocked || resBlocked.OK {
			t.Fatalf("unborn HEAD pre-commit with staged .env expected block, got (%+v, %v)", resBlocked, err)
		}
		if c := findHookCheck(t, resBlocked.Checks, "blocked_staged_globs"); c.Status != checks.StatusFail {
			t.Errorf("unborn HEAD blocked_staged_globs = %+v, want FAIL", c)
		}

		// Canceled context fails closed immediately.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if resCancel, cerr := RunGitHook(canceledCtx, unbornRepo, "pre-commit", nil, nil, GitHookOptions{
			HomeDir: unbornHome,
			Env:     unbornEnv,
		}); cerr == nil {
			t.Errorf("canceled context RunGitHook expected error, got (%+v, nil)", resCancel)
		}
	})

	t.Run("PRE130B_SEC4_UTF8SubpathAndSecretScanAndSEC5CommitMsgSymlinkDotDot", func(t *testing.T) {
		// PRE130B-SEC-4a: toRepoRelativePaths handles UTF-8 case-fold byte-length shifts (K U+212A, İ U+0130)
		// without panicking or mis-slicing.
		kelvinSub := "\u212a" // 3 bytes, folds to 'k' (1 byte)
		gotKelvin := toRepoRelativePaths([]string{"k/docs/intent.md", "other/a.go"}, kelvinSub, true)
		if len(gotKelvin) != 1 || gotKelvin[0] != "docs/intent.md" {
			t.Errorf("toRepoRelativePaths(K, caseInsensitive=true) = %v, want [docs/intent.md]", gotKelvin)
		}
		gotKelvinRev := toRepoRelativePaths([]string{"\u212a/docs/intent.md"}, "k", true)
		if len(gotKelvinRev) != 1 || gotKelvinRev[0] != "docs/intent.md" {
			t.Errorf("toRepoRelativePaths(k vs K, caseInsensitive=true) = %v, want [docs/intent.md]", gotKelvinRev)
		}
		dottedISub := "\u0130" // 2 bytes, strings.ToLower produces 3 bytes ('i' + U+0307)
		gotDottedI := toRepoRelativePaths([]string{"\u0130/app.go", "i/app.go"}, dottedISub, true)
		if len(gotDottedI) != 1 || gotDottedI[0] != "app.go" {
			t.Errorf("toRepoRelativePaths(İ, caseInsensitive=true) = %v, want [app.go]", gotDottedI)
		}
		gotASCII := toRepoRelativePaths([]string{"Services/API/app.go", "services/api"}, "services/api", true)
		if len(gotASCII) != 1 || gotASCII[0] != "app.go" {
			t.Errorf("toRepoRelativePaths(Services/API, caseInsensitive=true) = %v, want [app.go]", gotASCII)
		}

		// PRE130B-SEC-4b & PRE130C-SEC-1 sibling: checkPreCommitSecretScan scans the entire staged diff
		// (normalizing in-subpath paths to repo-relative when matched, and still catching out-of-subpath
		// staged secrets in sibling monorepo directories so they are never committed silently).
		monoRepo, _, _ := initTestGitRepo(t, minimalProjectTOML)
		testutil.SetBranchPureFS(t, monoRepo, "feat/sec4-ci-mono")
		runTestGit(t, monoRepo, "config", "core.ignorecase", "true")
		synthTok := "ghp_" + strings.Repeat("aB1cD2eF3gH4", 3)
		writeTestFile(t, filepath.Join(monoRepo, "SERVICES", "API", "secret.go"), "package api\nconst t = \""+synthTok+"\"\n", 0o644)
		runTestGit(t, monoRepo, "add", "SERVICES/API/secret.go")
		resCI, diffCI, okCI := checkPreCommitSecretScan(ctx, monoRepo, "services/api", true)
		if !okCI || !strings.Contains(diffCI, synthTok) {
			t.Errorf("checkPreCommitSecretScan(caseInsensitive=true) diff=(ok=%v len=%d), want ok=true with staged diff text", okCI, len(diffCI))
		}
		if resCI.Status != checks.StatusFail || !strings.Contains(resCI.Detail, "secret.go:2 (github_token)") {
			t.Errorf("checkPreCommitSecretScan(caseInsensitive=true) = %+v, want FAIL normalizing to secret.go:2 (github_token)", resCI)
		}
		resCS, _, okCS := checkPreCommitSecretScan(ctx, monoRepo, "services/api", false)
		if !okCS {
			t.Errorf("checkPreCommitSecretScan(caseInsensitive=false) ok=false, want true")
		}
		if resCS.Status != checks.StatusFail || !strings.Contains(resCS.Detail, "SERVICES/API/secret.go:2 (github_token)") {
			t.Errorf("checkPreCommitSecretScan(caseInsensitive=false) = %+v, want FAIL keeping git-top path SERVICES/API/secret.go:2", resCS)
		}
		runTestGit(t, monoRepo, "reset", "HEAD", "--", "SERVICES/API/secret.go")
		writeTestFile(t, filepath.Join(monoRepo, "other-service", "leak.go"), "package other\nconst k = \""+synthTok+"\"\n", 0o644)
		runTestGit(t, monoRepo, "add", "other-service/leak.go")
		resSibling, _, okSib := checkPreCommitSecretScan(ctx, monoRepo, "services/api", true)
		if !okSib {
			t.Errorf("checkPreCommitSecretScan(out-of-subpath sibling) ok=false, want true")
		}
		if resSibling.Status != checks.StatusFail || !strings.Contains(resSibling.Detail, "other-service/leak.go:2 (github_token)") {
			t.Errorf("checkPreCommitSecretScan(out-of-subpath sibling) = %+v, want FAIL citing other-service/leak.go:2", resSibling)
		}

		// readCommitMsgFileSafe reads valid UTF-8 commit message files and rejects NUL bytes.
		msgRepo := t.TempDir()
		writeTestFile(t, filepath.Join(msgRepo, "COMMIT_EDITMSG"), "feat: safe commit message\n", 0o644)
		gotMsg, err := readCommitMsgFileSafe(msgRepo, "COMMIT_EDITMSG")
		if err != nil || !strings.Contains(gotMsg, "safe commit message") {
			t.Fatalf("readCommitMsgFileSafe(valid) = (%q, %v), want valid message", gotMsg, err)
		}
		if _, err := readCommitMsgFileSafe(msgRepo, "COMMIT_EDITMSG\x00extra"); err == nil {
			t.Errorf("readCommitMsgFileSafe(NUL) succeeded, want error")
		}
	})
}

func TestPreCommitAutoFixVerifyReceiptProfiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	seedFindingsReceipt := func(t *testing.T, repo, home string, env map[string]string, cfg *config.Config, headSHA string) {
		t.Helper()
		treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil || zeroExit {
			t.Fatalf("ComputeNonExemptTreeHash = (%q, %v, %v)", treeHash, zeroExit, err)
		}
		if _, err := sweepreceipt.RecordPendingReceipt(
			repo, "main", headSHA, treeHash, false,
			[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
			cfg, config.ResolveOptions{HomeDir: home, Env: env},
		); err != nil {
			t.Fatalf("RecordPendingReceipt: %v", err)
		}
		if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
			BaseRef: "main", Pass: sweepreceipt.PassCodeReview, AgentID: "rev-1",
			LoadedSkill: "backend", ModelTier: "flagship", Effort: "high",
			Findings: 1, SeverityTally: "0/0/1/0", HomeDir: home, Config: cfg, Env: env,
		}); err != nil {
			t.Fatalf("StampPass code-review (findings=1): %v", err)
		}
	}

	for _, profile := range []string{"light", "standard", "strict"} {
		t.Run(profile, func(t *testing.T) {
			toml := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "`+profile+`"`, 1)
			repo, home, env := initTestGitRepo(t, toml)
			cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			runTestGit(t, repo, "checkout", "-b", "feat/auto-fv-"+profile, "main")
			writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc f() int { return 1 }\n", 0o644)
			runTestGit(t, repo, "add", "app.go")
			runTestGit(t, repo, "commit", "-m", "initial feature commit")
			headSHA := testutil.HeadOIDPureFS(t, repo)

			// R4-F9: before any receipt exists for HEAD, pre-commit skips fix_verify_receipt cleanly.
			writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc f() int { return 2 }\n", 0o644)
			runTestGit(t, repo, "add", "app.go")
			resNoRec, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("RunGitHook(pre-commit without receipt): %v", err)
			}
			for _, c := range resNoRec.Checks {
				if c.Name == "fix_verify_receipt" {
					t.Errorf("expected no fix_verify_receipt when HEAD has no receipt, got %+v", c)
				}
			}

			seedFindingsReceipt(t, repo, home, env, cfg, headSHA)

			res, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("RunGitHook(pre-commit): %v", err)
			}

			switch profile {
			case "light":
				for _, c := range res.Checks {
					if c.Name == "fix_verify_receipt" {
						t.Errorf("light profile should skip fix_verify_receipt, got %+v", c)
					}
				}
			case "standard":
				fv := findHookCheck(t, res.Checks, "fix_verify_receipt")
				if fv.Status != checks.StatusWarn {
					t.Errorf("standard default fix_verify_receipt = %+v, want WARN", fv)
				}
				if res.Blocked {
					t.Errorf("standard advisory WARN should not block pre-commit: %+v", res)
				}
				reqEnv := make(map[string]string, len(env)+1)
				for k, v := range env {
					reqEnv[k] = v
				}
				reqEnv["STEWARDKIT_REQUIRE_FIX_VERIFY"] = "1"
				resReq, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: reqEnv})
				if err != nil || !resReq.Blocked {
					t.Fatalf("standard + STEWARDKIT_REQUIRE_FIX_VERIFY=1 = (%+v, %v), want blocked", resReq, err)
				}
				if fvReq := findHookCheck(t, resReq.Checks, "fix_verify_receipt"); fvReq.Status != checks.StatusFail {
					t.Errorf("standard + STEWARDKIT_REQUIRE_FIX_VERIFY=1 fix_verify_receipt = %+v, want FAIL", fvReq)
				}
			case "strict":
				fv := findHookCheck(t, res.Checks, "fix_verify_receipt")
				if fv.Status != checks.StatusFail || !res.Blocked {
					t.Fatalf("strict auto fix_verify_receipt = (%+v, blocked=%v), want FAIL+blocked", fv, res.Blocked)
				}
				// Explicit owner skip override passes (disable state_machine to isolate fix_verify_receipt).
				skipEnv := make(map[string]string, len(env)+1)
				for k, v := range env {
					skipEnv[k] = v
				}
				skipEnv["STEWARDKIT_SKIP_FIX_VERIFY"] = "1"
				skipCfg := *cfg
				skipCfg.Workflow.StateMachine = "off"
				resSkip, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: skipEnv, Config: &skipCfg})
				if err != nil || resSkip.Blocked {
					t.Fatalf("strict + STEWARDKIT_SKIP_FIX_VERIFY=1 = (%+v, %v), want unblocked", resSkip, err)
				}
				// Stamping clean --pre-commit --pass fix-verify with distinct triager passes.
				fvSibs := 1
				if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
					BaseRef: "main", Pass: sweepreceipt.PassFixVerify, PreCommit: true,
					AgentID: "triager-2", LoadedSkill: "triage", ModelTier: "flagship", Effort: "high",
					Findings: 0, SeverityTally: "0/0/0/0", SiblingsChecked: &fvSibs, HomeDir: home, Config: &skipCfg, Env: env,
				}); err != nil {
					t.Fatalf("StampPass fix-verify: %v", err)
				}
				resClean, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env, Config: &skipCfg})
				if err != nil || resClean.Blocked {
					t.Fatalf("strict after fix-verify stamp = (%+v, %v), want unblocked", resClean, err)
				}
				if fvPass := findHookCheck(t, resClean.Checks, "fix_verify_receipt"); fvPass.Status != checks.StatusPass {
					t.Errorf("strict after fix-verify stamp = %+v, want PASS", fvPass)
				}
			}
		})
	}
}

func TestRunGitHook_PreCommitFixVerifyFailClosedSEC1(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	type seededSEC1Repo struct {
		repo     string
		headSHA  string
		treeHash string
	}
	seedBaseRepo := func(profile string) seededSEC1Repo {
		t.Helper()
		toml := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "`+profile+`"`, 1)
		repo, home, env := initTestGitRepo(t, toml)
		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		runTestGit(t, repo, "checkout", "-b", "feat/sec1-"+profile, "main")
		writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc f() int { return 1 }\n", 0o644)
		runTestGit(t, repo, "add", "app.go")
		runTestGit(t, repo, "commit", "-m", "initial feature commit")
		headSHA := testutil.HeadOIDPureFS(t, repo)

		treeHash, zeroExit, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", headSHA, cfg)
		if err != nil || zeroExit {
			t.Fatalf("ComputeNonExemptTreeHash = (%q, %v, %v)", treeHash, zeroExit, err)
		}

		// Stage a Round 2 edit so pre-commit evaluates fix_verify_receipt.
		writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc f() int { return 2 }\n", 0o644)
		runTestGit(t, repo, "add", "app.go")
		return seededSEC1Repo{repo: repo, headSHA: headSHA, treeHash: treeHash}
	}
	seeded := map[string]seededSEC1Repo{
		"strict":   seedBaseRepo("strict"),
		"standard": seedBaseRepo("standard"),
	}

	setupRepo := func(t *testing.T, profile string) (repo, home string, env map[string]string, cfg *config.Config, headSHA, treeHash, receiptPath string) {
		t.Helper()
		base := seeded[profile]
		subTmp := t.TempDir()
		repo = filepath.Join(subTmp, "repo")
		home = filepath.Join(subTmp, "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("mkdir home: %v", err)
		}
		testutil.CopyRepoDir(t, base.repo, repo)
		env = testEnv(home)
		var err error
		cfg, err = config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		receiptPath, err = sweepreceipt.RecordPendingReceipt(
			repo, "main", base.headSHA, base.treeHash, false,
			[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
			cfg, config.ResolveOptions{HomeDir: home, Env: env},
		)
		if err != nil {
			t.Fatalf("RecordPendingReceipt: %v", err)
		}
		return repo, home, env, cfg, base.headSHA, base.treeHash, receiptPath
	}

	// Negative control: benign absent Round 1 receipt continues to skip fix_verify_receipt cleanly.
	t.Run("benign_absent_round1_receipt_skips_cleanly", func(t *testing.T) {
		t.Parallel()
		repo, home, env, _, _, _, receiptPath := setupRepo(t, "strict")
		if err := os.Remove(receiptPath); err != nil {
			t.Fatalf("remove receipt: %v", err)
		}
		res, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("RunGitHook: %v", err)
		}
		for _, c := range res.Checks {
			if c.Name == "fix_verify_receipt" {
				t.Fatalf("expected no fix_verify_receipt when Round 1 receipt is absent, got %+v", c)
			}
		}
	})

	cases := []struct {
		name       string
		wantDetail string
		tamper     func(t *testing.T, receiptPath, treeHash string)
	}{
		{
			name:       "corrupt_json_receipt",
			wantDetail: "corrupt sweep receipt json",
			tamper: func(t *testing.T, receiptPath, _ string) {
				t.Helper()
				writeTestFile(t, receiptPath, "{corrupt json", 0o600)
			},
		},
		{
			name:       "wrong_schema_version",
			wantDetail: "schema_version 999",
			tamper: func(t *testing.T, receiptPath, treeHash string) {
				t.Helper()
				writeTestFile(t, receiptPath, `{"schema_version":999,"non_exempt_tree_hash":"`+treeHash+`","stamps":[]}`, 0o600)
			},
		},
		{
			name:       "mismatched_non_exempt_tree_hash",
			wantDetail: "tree hash mismatch",
			tamper: func(t *testing.T, receiptPath, _ string) {
				t.Helper()
				writeTestFile(t, receiptPath, `{"schema_version":`+strconv.Itoa(sweepreceipt.CurrentSchemaVersion)+`,"non_exempt_tree_hash":"0000000000000000000000000000000000000000000000000000000000000000","stamps":[]}`, 0o600)
			},
		},
		{
			name:       "oversize_receipt_over_256kib",
			wantDetail: "exceeds maximum allowed size",
			tamper: func(t *testing.T, receiptPath, treeHash string) {
				t.Helper()
				pad := strings.Repeat("a", 260*1024)
				writeTestFile(t, receiptPath, `{"schema_version":`+strconv.Itoa(sweepreceipt.CurrentSchemaVersion)+`,"non_exempt_tree_hash":"`+treeHash+`","base_ref":"`+pad+`","stamps":[]}`, 0o600)
			},
		},
		{
			name:       "symlinked_receipt_file",
			wantDetail: "symlink",
			tamper: func(t *testing.T, receiptPath, _ string) {
				t.Helper()
				target := filepath.Join(t.TempDir(), "outside.json")
				writeTestFile(t, target, `{"schema_version":`+strconv.Itoa(sweepreceipt.CurrentSchemaVersion)+`,"stamps":[]}`, 0o600)
				if err := os.Remove(receiptPath); err != nil {
					t.Fatalf("remove receipt: %v", err)
				}
				if err := os.Symlink(target, receiptPath); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
		},
		{
			name:       "corrupt_spawn_log_json",
			wantDetail: "corrupt observed spawn log json",
			tamper: func(t *testing.T, receiptPath, _ string) {
				t.Helper()
				spawnLogPath := filepath.Join(filepath.Dir(receiptPath), "spawn_log.json")
				writeTestFile(t, spawnLogPath, "{not valid json", 0o600)
			},
		},
		{
			name:       "tampered_negative_findings",
			wantDetail: "missing a --pre-commit fix-verify stamp",
			tamper: func(t *testing.T, receiptPath, treeHash string) {
				t.Helper()
				raw := `{"schema_version":` + strconv.Itoa(sweepreceipt.CurrentSchemaVersion) + `,"non_exempt_tree_hash":"` + treeHash + `","required_review_passes":["code-review"],"stamps":[{"pass":"code-review","agent_id":"rev-1","loaded_skill":"backend","findings":-1,"severity_tally":"0/0/0/0"}]}`
				writeTestFile(t, receiptPath, raw, 0o600)
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// 1. strict -> StatusFail + Blocked (and STEWARDKIT_SKIP_FIX_VERIFY=1 still honors owner skip).
			repo, home, env, _, _, treeHash, receiptPath := setupRepo(t, "strict")
			tc.tamper(t, receiptPath, treeHash)

			resStrict, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: env})
			if err != nil {
				t.Fatalf("strict RunGitHook: %v", err)
			}
			fvStrict := findHookCheck(t, resStrict.Checks, "fix_verify_receipt")
			if fvStrict.Status != checks.StatusFail || !resStrict.Blocked {
				t.Fatalf("strict %s: fix_verify_receipt = (%+v, blocked=%v), want FAIL+blocked", tc.name, fvStrict, resStrict.Blocked)
			}
			if !strings.Contains(strings.ToLower(fvStrict.Detail), tc.wantDetail) {
				t.Fatalf("strict %s: detail = %q, want substring %q", tc.name, fvStrict.Detail, tc.wantDetail)
			}

			skipEnv := make(map[string]string, len(env)+1)
			for k, v := range env {
				skipEnv[k] = v
			}
			skipEnv["STEWARDKIT_SKIP_FIX_VERIFY"] = "1"
			resSkip, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Env: skipEnv})
			if err != nil {
				t.Fatalf("strict skip RunGitHook: %v", err)
			}
			if fvSkip := findHookCheck(t, resSkip.Checks, "fix_verify_receipt"); fvSkip.Status != checks.StatusPass {
				t.Fatalf("strict %s + STEWARDKIT_SKIP_FIX_VERIFY=1: fix_verify_receipt = %+v, want PASS", tc.name, fvSkip)
			}

			// 2. standard -> StatusWarn + !Blocked; standard + STEWARDKIT_REQUIRE_FIX_VERIFY=1 -> StatusFail + Blocked.
			repoStd, homeStd, envStd, _, _, treeHashStd, receiptPathStd := setupRepo(t, "standard")
			tc.tamper(t, receiptPathStd, treeHashStd)

			resStd, err := RunGitHook(ctx, repoStd, "pre-commit", nil, nil, GitHookOptions{HomeDir: homeStd, Env: envStd})
			if err != nil {
				t.Fatalf("standard RunGitHook: %v", err)
			}
			fvStd := findHookCheck(t, resStd.Checks, "fix_verify_receipt")
			if fvStd.Status != checks.StatusWarn || resStd.Blocked {
				t.Fatalf("standard %s: fix_verify_receipt = (%+v, blocked=%v), want WARN+!blocked", tc.name, fvStd, resStd.Blocked)
			}
			if !strings.Contains(strings.ToLower(fvStd.Detail), tc.wantDetail) {
				t.Fatalf("standard %s: detail = %q, want substring %q", tc.name, fvStd.Detail, tc.wantDetail)
			}

			reqEnv := make(map[string]string, len(envStd)+1)
			for k, v := range envStd {
				reqEnv[k] = v
			}
			reqEnv["STEWARDKIT_REQUIRE_FIX_VERIFY"] = "1"
			resReq, err := RunGitHook(ctx, repoStd, "pre-commit", nil, nil, GitHookOptions{HomeDir: homeStd, Env: reqEnv})
			if err != nil {
				t.Fatalf("standard require RunGitHook: %v", err)
			}
			fvReq := findHookCheck(t, resReq.Checks, "fix_verify_receipt")
			if fvReq.Status != checks.StatusFail || !resReq.Blocked {
				t.Fatalf("standard+require %s: fix_verify_receipt = (%+v, blocked=%v), want FAIL+blocked", tc.name, fvReq, resReq.Blocked)
			}
			if !strings.Contains(strings.ToLower(fvReq.Detail), tc.wantDetail) {
				t.Fatalf("standard+require %s: detail = %q, want substring %q", tc.name, fvReq.Detail, tc.wantDetail)
			}
		})
	}
}

func TestMergeBaseExecFailureFailsClosedAndUnrelatedHistoryFallsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	headSHA := testutil.HeadOIDPureFS(t, repo)

	// Cancelled context fails closed immediately.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if got := buildPreCommitPreResolvedGit(cancelCtx, repo, "", "main", headSHA, false); got != nil {
		t.Fatalf("buildPreCommitPreResolvedGit with cancelled ctx = %+v, want nil", got)
	}
	if got := buildCompactPreResolvedGit(cancelCtx, repo, repo, headSHA, "main", cfg); got != nil {
		t.Fatalf("buildCompactPreResolvedGit with cancelled ctx = %+v, want nil", got)
	}

	// Unrelated orphan branch (merge-base exit code 1) preserves baseSHA fallback.
	runTestGit(t, repo, "checkout", "--orphan", "orphan/unrelated")
	writeTestFile(t, filepath.Join(repo, "orphan.txt"), "hello\n", 0o644)
	runTestGit(t, repo, "add", "orphan.txt")
	runTestGit(t, repo, "commit", "-m", "orphan commit")
	orphanSHA := testutil.HeadOIDPureFS(t, repo)
	mainSHA := strings.TrimSpace(runTestGit(t, repo, "rev-parse", "main"))

	preGit := buildPreCommitPreResolvedGit(ctx, repo, "", "main", orphanSHA, false)
	if preGit == nil || preGit.DiffBase != mainSHA {
		t.Fatalf("unrelated history preGit = %+v, want DiffBase=%s", preGit, mainSHA)
	}
	compactGit := buildCompactPreResolvedGit(ctx, repo, repo, orphanSHA, "main", cfg)
	if compactGit == nil || compactGit.DiffBase != mainSHA {
		t.Fatalf("unrelated history compactGit = %+v, want DiffBase=%s", compactGit, mainSHA)
	}
}

func TestPreCommitFixVerifySkipsDirectMergeOnDefaultBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.Workflow.FixVerifyMode = "enforce"

	// Switch to default branch main (direct-merge commit context).
	runTestGit(t, repo, "checkout", "main")
	headSHA := testutil.HeadOIDPureFS(t, repo)

	fv := checkPreCommitFixVerifyReceipt(
		ctx, repo, repo, "", "main", headSHA,
		[]string{"internal/app.go"}, nil,
		false, false, true, false,
		cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: env},
	)
	if fv != nil {
		t.Fatalf("direct-merge pre-commit fix_verify_receipt on main = %+v, want nil (skip)", fv)
	}

	// Explicit base override (explicitBaseSet=true) still enforces validation.
	fvExplicit := checkPreCommitFixVerifyReceipt(
		ctx, repo, repo, "", "main", headSHA,
		[]string{"internal/app.go"}, nil,
		true, false, true, false,
		cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: env},
	)
	if fvExplicit == nil || fvExplicit.Status != checks.StatusFail || !strings.Contains(fvExplicit.Detail, "cannot match current branch") {
		t.Fatalf("explicitBaseSet=true pre-commit on main = %+v, want FAIL/cannot match current branch", fvExplicit)
	}
}

func TestPrePushSweepReceiptAllowsPushingFeatureBranchFromMain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ModelFloorEnforcement = "off"
	cfg.Bar.SecurityAuditMode = "off"
	cfg.Bar.PerformanceAuditMode = "off"
	cfg.Bar.VerifierAuditMode = "off"
	cfg.Bar.ReleaseAuditMode = "off"
	cfg.Simplify.AutoSweep = false
	cfg.Workflow.SweepGate = "enforce"

	// Create clean feature branch with valid receipt.
	testutil.SetBranchPureFS(t, repo, "feat/clean")
	writeTestFile(t, filepath.Join(repo, "clean.go"), "package clean\n", 0o644)
	runTestGit(t, repo, "add", "clean.go")
	runTestGit(t, repo, "commit", "-m", "feat: clean")
	featSHA := testutil.HeadOIDPureFS(t, repo)
	stampCleanFeatureReceipt(t, ctx, repo, home, env, cfg, featSHA)

	// Switch back to main and simulate pushing refs/heads/feat/clean.
	runTestGit(t, repo, "checkout", "main")
	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/clean",
		LocalSHA:  featSHA,
		RemoteRef: "refs/heads/feat/clean",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	res, _ := checkPrePushSweepReceipt(
		ctx, repo, repo, "", cfg, "main", "main", "main",
		false, false, true, updates,
		GitHookOptions{HomeDir: home, Config: cfg, Env: env},
	)
	if res.Status != checks.StatusPass {
		t.Fatalf("pre-push feat/clean from main = %+v, want PASS", res)
	}
}

func TestPrePushLocalDefaultBranchSweepAndFindingsParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	setupRepo := func(t *testing.T, defaultBranch, deliveryMode string, ignoreCase bool) (repo, home string, env map[string]string, baseSHA, tipSHA string, cfg *config.Config) {
		t.Helper()
		tomlText := "[maldrek]\nprofile = \"strict\"\n[maldrek.git]\ndefault_branch = \"" + defaultBranch + "\"\ndelivery_mode = \"" + deliveryMode + "\"\n[maldrek.docs]\nfindings = \"docs/findings.md\"\n"
		repo, home, env = initTestGitRepo(t, tomlText)
		runTestGit(t, repo, "checkout", "main")
		if ignoreCase {
			runTestGit(t, repo, "config", "core.ignorecase", "true")
		}
		writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\n## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| `DROP-1` | Dropped | kept dropped row |\n", 0o644)
		runTestGit(t, repo, "add", "docs/findings.md")
		runTestGit(t, repo, "commit", "-m", "chore: seed findings")
		baseSHA = testutil.HeadOIDPureFS(t, repo)
		if strings.HasPrefix(defaultBranch, "origin/") {
			runTestGit(t, repo, "update-ref", "refs/remotes/"+defaultBranch, baseSHA)
		}
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc V() int { return 2 }\n", 0o644)
		runTestGit(t, repo, "add", "app.go")
		runTestGit(t, repo, "commit", "-m", "feat: advance main")
		tipSHA = testutil.HeadOIDPureFS(t, repo)
		var err error
		cfg, err = config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		cfg.RequireSpecialistSkills = false
		cfg.Specialists.RequireExplicitModel = "off"
		cfg.Specialists.ModelFloorEnforcement = "off"
		cfg.Specialists.ArchitectHandoff = "off"
		cfg.Specialists.CoordinatorAckPause = "off"
		cfg.Bar.RequireTestsDocParity = false
		return repo, home, env, baseSHA, tipSHA, cfg
	}

	stdinFor := func(updates ...prePushUpdate) *strings.Reader {
		var sb strings.Builder
		for _, u := range updates {
			sb.WriteString(u.LocalRef + " " + u.LocalSHA + " " + u.RemoteRef + " " + u.RemoteSHA + "\n")
		}
		return strings.NewReader(sb.String())
	}

	for _, defBranch := range []string{"main", "origin/main"} {
		defBranch := defBranch
		t.Run("default_"+strings.ReplaceAll(defBranch, "/", "_"), func(t *testing.T) {
			t.Parallel()
			// Positive: direct-merge mode allows refs/heads/main:refs/heads/main with zero receipt/workflow.
			repo, home, env, baseSHA, tipSHA, cfg := setupRepo(t, defBranch, "direct-merge", false)
			res, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA,
			}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || res.Blocked {
				t.Fatalf("%s (refs_heads_main): RunGitHook pre-push blocked=%v err=%v checks=%+v, want PASS", defBranch, res.Blocked, err, res.Checks)
			}

			// Positive: pull-request mode WITH STEWARDKIT_ALLOW_DEFAULT_BRANCH=1 passes.
			repoPR, homePR, envPR, basePR, tipPR, cfgPR := setupRepo(t, defBranch, "pull-request", false)
			envAllow := map[string]string{"HOME": homePR, "STEWARDKIT_ALLOW_DEFAULT_BRANCH": "1"}
			resAllow, err := RunGitHook(ctx, repoPR, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipPR, RemoteRef: "refs/heads/main", RemoteSHA: basePR,
			}), GitHookOptions{HomeDir: homePR, Env: envAllow, Config: cfgPR})
			if err != nil || resAllow.Blocked {
				t.Fatalf("%s (PR + ALLOW_DEFAULT_BRANCH): blocked=%v err=%v checks=%+v, want PASS", defBranch, resAllow.Blocked, err, resAllow.Checks)
			}

			// Negative: pull-request mode WITHOUT STEWARDKIT_ALLOW_DEFAULT_BRANCH=1 MUST be blocked by default_branch_push.
			resBlockPR, err := RunGitHook(ctx, repoPR, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipPR, RemoteRef: "refs/heads/main", RemoteSHA: basePR,
			}), GitHookOptions{HomeDir: homePR, Env: envPR, Config: cfgPR})
			if err != nil || !resBlockPR.Blocked {
				t.Fatalf("%s (PR without override): blocked=%v err=%v, want blocked", defBranch, resBlockPR.Blocked, err)
			}
			if db := findHookCheck(t, resBlockPR.Checks, "default_branch_push"); db.Status != checks.StatusFail {
				t.Fatalf("%s (PR without override): default_branch_push = %+v, want FAIL", defBranch, db)
			}

			// Site 2 with workflow.sweep_gate=off (metaBySHA == nil): non-strict passes for main,
			// while structural findings violation (deleted dropped ID) STILL fails.
			cfgSGOff := *cfg
			cfgSGOff.Workflow.SweepGate = "off"
			cfgSGOff.Workflow.FindingsHygieneMode = "enforce"
			fhOK := checkPrePushFindingsHygiene(
				ctx, repo, repo, &cfgSGOff, defBranch, defBranch,
				false, false, false, nil,
				[]prePushUpdate{{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA}},
				GitHookOptions{HomeDir: home, Env: env, Config: &cfgSGOff},
			)
			if fhOK.Status != checks.StatusPass {
				t.Fatalf("%s (sweep_gate=off, main): findings_hygiene = %+v, want PASS", defBranch, fhOK)
			}
			writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n", 0o644)
			runTestGit(t, repo, "add", "docs/findings.md")
			runTestGit(t, repo, "commit", "-m", "chore: drop committed dropped row")
			badFindingsSHA := testutil.HeadOIDPureFS(t, repo)
			badUpdate := prePushUpdate{LocalRef: "refs/heads/main", LocalSHA: badFindingsSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA}
			badMeta := map[string]prePushBranchMeta{
				strings.ToLower(badFindingsSHA): {resolvedDiffBase: baseSHA},
			}
			fhStruct := checkPrePushFindingsHygiene(
				ctx, repo, repo, &cfgSGOff, defBranch, defBranch,
				false, false, false, badMeta,
				[]prePushUpdate{badUpdate},
				GitHookOptions{HomeDir: home, Env: env, Config: &cfgSGOff},
			)
			if fhStruct.Status != checks.StatusFail {
				t.Fatalf("%s (deleted dropped row): findings_hygiene = %+v, want FAIL", defBranch, fhStruct)
			}
			// Reset main back to tipSHA for remaining negative controls.
			runTestGit(t, repo, "reset", "--hard", tipSHA)

			// Create an unswept commit genuinely ahead of diffBase (including when defBranch == "main").
			runTestGit(t, repo, "checkout", "-b", "feat/unswept", tipSHA)
			writeTestFile(t, filepath.Join(repo, "unswept.go"), "package unswept\n", 0o644)
			runTestGit(t, repo, "add", "unswept.go")
			runTestGit(t, repo, "commit", "-m", "feat: unswept")
			featSHA := testutil.HeadOIDPureFS(t, repo)
			runTestGit(t, repo, "checkout", "main")

			// Negative: feat/unswept:refs/heads/main blocked by sweep_receipt, findings_hygiene, workflow_state.
			resFeat, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/feat/unswept", LocalSHA: featSHA, RemoteRef: "refs/heads/main", RemoteSHA: tipSHA,
			}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || !resFeat.Blocked {
				t.Fatalf("%s (feat/unswept:refs/heads/main): want blocked, got blocked=%v err=%v", defBranch, resFeat.Blocked, err)
			}
			for _, name := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
				if c := findHookCheck(t, resFeat.Checks, name); c.Status != checks.StatusFail {
					t.Errorf("%s (feat/unswept:refs/heads/main): %s = %+v, want FAIL", defBranch, name, c)
				}
			}

			// Negative: raw SHA <sha>:refs/heads/main and refs/tags/v1:refs/heads/main blocked.
			runTestGit(t, repo, "tag", "v1", featSHA)
			for _, tc := range []struct {
				name     string
				localRef string
			}{
				{"raw_sha", featSHA},
				{"tag_ref", "refs/tags/v1"},
			} {
				resNeg, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
					LocalRef: tc.localRef, LocalSHA: featSHA, RemoteRef: "refs/heads/main", RemoteSHA: tipSHA,
				}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
				if err != nil || !resNeg.Blocked {
					t.Fatalf("%s (%s): want blocked, got blocked=%v err=%v", defBranch, tc.name, resNeg.Blocked, err)
				}
				for _, name := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
					if c := findHookCheck(t, resNeg.Checks, name); c.Status != checks.StatusFail {
						t.Errorf("%s (%s): %s = %+v, want FAIL", defBranch, tc.name, name, c)
					}
				}
			}

			// Negative: detached HEAD:refs/heads/main blocked.
			runTestGit(t, repo, "checkout", "--detach", featSHA)
			resDet, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "HEAD", LocalSHA: featSHA, RemoteRef: "refs/heads/main", RemoteSHA: tipSHA,
			}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || !resDet.Blocked {
				t.Fatalf("%s (detached HEAD): want blocked, got blocked=%v err=%v", defBranch, resDet.Blocked, err)
			}
			for _, name := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
				if c := findHookCheck(t, resDet.Checks, name); c.Status != checks.StatusFail {
					t.Errorf("%s (detached HEAD): %s = %+v, want FAIL", defBranch, name, c)
				}
			}
			runTestGit(t, repo, "checkout", "main")

			// Negative: explicit STEWARDKIT_BASE_REF=main (explicitBaseSet=true) blocked by self-ref check.
			// Detach HEAD at tipSHA so validateExplicitBaseBranch passes and runPrePushHook exercises isSelfReferentialPrePushBase.
			runTestGit(t, repo, "checkout", "--detach", tipSHA)
			envExplicit := map[string]string{"HOME": home, "STEWARDKIT_BASE_REF": "main"}
			resExp, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA,
			}), GitHookOptions{HomeDir: home, Env: envExplicit, Config: cfg})
			runTestGit(t, repo, "checkout", "main")
			if err != nil {
				t.Fatalf("%s (explicit --base main): unexpected err=%v", defBranch, err)
			}
			if resExp == nil || !resExp.Blocked {
				t.Fatalf("%s (explicit --base main): want blocked, got %+v", defBranch, resExp)
			}
			if c := findHookCheck(t, resExp.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
				t.Errorf("%s (explicit --base main): sweep_receipt = %+v, want FAIL", defBranch, c)
			}
			if c := findHookCheck(t, resExp.Checks, "check_bar"); c.Status != checks.StatusFail {
				t.Errorf("%s (explicit --base main): check_bar = %+v, want FAIL", defBranch, c)
			}
		})
	}

	// Case-insensitive refs/heads/MAIN matches default_branch="main" when core.ignorecase=true.
	t.Run("core_ignorecase_matches_default", func(t *testing.T) {
		t.Parallel()
		repo, home, env, baseSHA, tipSHA, cfg := setupRepo(t, "main", "direct-merge", true)
		res, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
			LocalRef: "refs/heads/MAIN", LocalSHA: tipSHA, RemoteRef: "refs/heads/MAIN", RemoteSHA: baseSHA,
		}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
		if err != nil || res.Blocked {
			t.Fatalf("core.ignorecase refs/heads/MAIN blocked=%v err=%v checks=%+v, want PASS", res.Blocked, err, res.Checks)
		}
	})

	// Multi-ref same-SHA isolation (zero cache poisoning across shared LocalSHA).
	t.Run("multi_ref_same_sha_isolation", func(t *testing.T) {
		t.Parallel()
		repo, home, env, baseSHA, tipSHA, cfg := setupRepo(t, "origin/main", "direct-merge", false)
		runTestGit(t, repo, "branch", "feat/unswept", tipSHA)

		// (a) refs/heads/main @ S + refs/heads/feat/unswept @ S: feat/unswept MUST FAIL all 3 gates.
		resFeat, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(
			prePushUpdate{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA},
			prePushUpdate{LocalRef: "refs/heads/feat/unswept", LocalSHA: tipSHA, RemoteRef: "refs/heads/feat/unswept", RemoteSHA: strings.Repeat("0", 40)},
		), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
		if err != nil || !resFeat.Blocked {
			t.Fatalf("multi-ref main+feat/unswept: want blocked, got blocked=%v err=%v", resFeat.Blocked, err)
		}
		for _, name := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
			if c := findHookCheck(t, resFeat.Checks, name); c.Status != checks.StatusFail {
				t.Errorf("multi-ref main+feat/unswept: %s = %+v, want FAIL", name, c)
			}
		}

		// (b) refs/heads/main @ S + <S>:refs/heads/main @ S: raw SHA MUST FAIL sweep_receipt (no key collision).
		resRaw, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(
			prePushUpdate{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA},
			prePushUpdate{LocalRef: tipSHA, LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA},
		), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
		if err != nil || !resRaw.Blocked {
			t.Fatalf("multi-ref main+<sha>: want blocked, got blocked=%v err=%v", resRaw.Blocked, err)
		}
		if c := findHookCheck(t, resRaw.Checks, "sweep_receipt"); c.Status != checks.StatusFail {
			t.Errorf("multi-ref main+<sha>: sweep_receipt = %+v, want FAIL", c)
		}
	})

	// AST-10 fatal git exec error: cancelled ctx fails closed in Site 1 & Site 2.
	t.Run("cancelled_ctx_fails_closed", func(t *testing.T) {
		t.Parallel()
		repo, home, env, baseSHA, tipSHA, cfg := setupRepo(t, "main", "direct-merge", false)
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		updates := []prePushUpdate{{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA}}
		gOpts := GitHookOptions{HomeDir: home, Env: env, Config: cfg}
		if sr, _ := checkPrePushSweepReceipt(cancelCtx, repo, repo, "", cfg, "main", "main", "main", false, false, true, updates, gOpts); sr.Status != checks.StatusFail {
			t.Errorf("cancelled ctx checkPrePushSweepReceipt = %+v, want FAIL", sr)
		}
		if fh := checkPrePushFindingsHygiene(cancelCtx, repo, repo, cfg, "main", "main", false, false, false, nil, updates, gOpts); fh.Status != checks.StatusFail {
			t.Errorf("cancelled ctx checkPrePushFindingsHygiene = %+v, want FAIL", fh)
		}
	})
}

func TestPrePushDefaultToFeatureBypassAndMultiRefKeyIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	setup := func(t *testing.T, defaultBranch string, ignoreCase bool) (repo, home string, env map[string]string, baseSHA, tipSHA string, cfg *config.Config) {
		t.Helper()
		tomlText := "[maldrek]\nprofile = \"strict\"\n[maldrek.git]\ndefault_branch = \"" + defaultBranch + "\"\ndelivery_mode = \"direct-merge\"\n[maldrek.docs]\nfindings = \"docs/findings.md\"\n"
		repo, home, env = initTestGitRepo(t, tomlText)
		runTestGit(t, repo, "checkout", "main")
		if ignoreCase {
			runTestGit(t, repo, "config", "core.ignorecase", "true")
		}
		writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n", 0o644)
		runTestGit(t, repo, "add", "docs/findings.md")
		runTestGit(t, repo, "commit", "-m", "chore: seed findings")
		baseSHA = testutil.HeadOIDPureFS(t, repo)
		if strings.HasPrefix(defaultBranch, "origin/") {
			runTestGit(t, repo, "update-ref", "refs/remotes/"+defaultBranch, baseSHA)
		}
		writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc V() int { return 2 }\n", 0o644)
		runTestGit(t, repo, "add", "app.go")
		runTestGit(t, repo, "commit", "-m", "feat: advance main")
		tipSHA = testutil.HeadOIDPureFS(t, repo)
		var err error
		cfg, err = config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		cfg.RequireSpecialistSkills = false
		cfg.Specialists.RequireExplicitModel = "off"
		cfg.Specialists.ModelFloorEnforcement = "off"
		cfg.Specialists.ArchitectHandoff = "off"
		cfg.Specialists.CoordinatorAckPause = "off"
		cfg.Bar.RequireTestsDocParity = false
		return repo, home, env, baseSHA, tipSHA, cfg
	}

	stdinFor := func(updates ...prePushUpdate) *strings.Reader {
		var sb strings.Builder
		for _, u := range updates {
			sb.WriteString(u.LocalRef + " " + u.LocalSHA + " " + u.RemoteRef + " " + u.RemoteSHA + "\n")
		}
		return strings.NewReader(sb.String())
	}

	for _, tc := range []struct {
		name       string
		defBranch  string
		ignoreCase bool
	}{
		{"main", "main", false},
		{"origin_main", "origin/main", false},
		{"main_ignorecase", "main", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, home, env, baseSHA, tipSHA, cfg := setup(t, tc.defBranch, tc.ignoreCase)
			zeroSHA := strings.Repeat("0", 40)

			// (4) Legitimate main:main passes under direct-merge.
			resOK, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA,
			}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || resOK.Blocked {
				t.Fatalf("legit main:main blocked=%v err=%v checks=%+v, want PASS", resOK.Blocked, err, resOK.Checks)
			}

			// (1) main:feat/bypass fails closed across all 3 gates.
			resBypass, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(prePushUpdate{
				LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/feat/bypass", RemoteSHA: zeroSHA,
			}), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || !resBypass.Blocked {
				t.Fatalf("main:feat/bypass want blocked, got blocked=%v err=%v", resBypass.Blocked, err)
			}
			for _, checkName := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
				if c := findHookCheck(t, resBypass.Checks, checkName); c.Status != checks.StatusFail {
					t.Errorf("main:feat/bypass %s = %+v, want FAIL", checkName, c)
				}
			}

			// Verify strict findings hygiene when workflow.sweep_gate = "off" (metaBySHA == nil).
			cfgSGOff := *cfg
			cfgSGOff.Workflow.SweepGate = "off"
			cfgSGOff.Workflow.FindingsHygieneMode = "enforce"
			fh := checkPrePushFindingsHygiene(
				ctx, repo, repo, &cfgSGOff, tc.defBranch, tc.defBranch,
				false, tc.ignoreCase, false, nil,
				[]prePushUpdate{{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/feat/bypass", RemoteSHA: zeroSHA}},
				GitHookOptions{HomeDir: home, Env: env, Config: &cfgSGOff},
			)
			if fh.Status != checks.StatusFail {
				t.Errorf("sweep_gate=off main:feat/bypass findings_hygiene = %+v, want FAIL", fh)
			}

			// (2) Multi-ref same-SHA pushes pairing main:main + main:feat/bypass in BOTH orders.
			uMain := prePushUpdate{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA}
			uBypass := prePushUpdate{LocalRef: "refs/heads/main", LocalSHA: tipSHA, RemoteRef: "refs/heads/feat/bypass", RemoteSHA: zeroSHA}
			for _, ord := range []struct {
				label string
				list  []prePushUpdate
			}{
				{"main_first", []prePushUpdate{uMain, uBypass}},
				{"bypass_first", []prePushUpdate{uBypass, uMain}},
			} {
				res, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(ord.list...), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
				if err != nil || !res.Blocked {
					t.Fatalf("multi-ref %s: want blocked, got blocked=%v err=%v", ord.label, res.Blocked, err)
				}
				for _, checkName := range []string{"sweep_receipt", "findings_hygiene", "workflow_state"} {
					if c := findHookCheck(t, res.Checks, checkName); c.Status != checks.StatusFail {
						t.Errorf("multi-ref %s %s = %+v, want FAIL", ord.label, checkName, c)
					}
				}
			}

			// (3) Multi-ref same-SHA main:main + <rawSHA>:main fails closed.
			uRaw := prePushUpdate{LocalRef: tipSHA, LocalSHA: tipSHA, RemoteRef: "refs/heads/main", RemoteSHA: baseSHA}
			resRaw, err := RunGitHook(ctx, repo, "pre-push", nil, stdinFor(uMain, uRaw), GitHookOptions{HomeDir: home, Env: env, Config: cfg})
			if err != nil || !resRaw.Blocked {
				t.Fatalf("multi-ref main+<rawSHA>: want blocked, got blocked=%v err=%v", resRaw.Blocked, err)
			}
			for _, checkName := range []string{"sweep_receipt", "workflow_state"} {
				if c := findHookCheck(t, resRaw.Checks, checkName); c.Status != checks.StatusFail {
					t.Errorf("multi-ref main+<rawSHA> %s = %+v, want FAIL", checkName, c)
				}
			}
		})
	}
}

func TestPrePushPreCommitEnvUnsetLocalBranchFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tomlText := "[maldrek]\nprofile = \"strict\"\n[maldrek.git]\ndefault_branch = \"origin/main\"\ndelivery_mode = \"direct-merge\"\n[maldrek.docs]\nfindings = \"docs/findings.md\"\n"
	repo, home, env := initTestGitRepo(t, tomlText)
	runTestGit(t, repo, "checkout", "main")
	writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n", 0o644)
	runTestGit(t, repo, "add", "docs/findings.md")
	runTestGit(t, repo, "commit", "-m", "chore: seed findings")
	baseSHA := testutil.HeadOIDPureFS(t, repo)
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/main", baseSHA)

	writeTestFile(t, filepath.Join(repo, "main_advance.go"), "package main\n", 0o644)
	runTestGit(t, repo, "add", "main_advance.go")
	runTestGit(t, repo, "commit", "-m", "feat: advance main")
	mainSHA := testutil.HeadOIDPureFS(t, repo)

	runTestGit(t, repo, "checkout", "-b", "feat/unswept", mainSHA)
	writeTestFile(t, filepath.Join(repo, "feat.go"), "package feat\n", 0o644)
	runTestGit(t, repo, "add", "feat.go")
	runTestGit(t, repo, "commit", "-m", "feat: unswept")
	featSHA := testutil.HeadOIDPureFS(t, repo)
	runTestGit(t, repo, "tag", "v1", featSHA)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ModelFloorEnforcement = "off"
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Specialists.CoordinatorAckPause = "off"
	cfg.Bar.RequireTestsDocParity = false

	runWithPreCommitEnv := func(toRef, remoteBranch string) *HookRunResult {
		t.Helper()
		e := map[string]string{
			"HOME":                     home,
			"PRE_COMMIT_REMOTE_BRANCH": remoteBranch,
			"PRE_COMMIT_FROM_REF":      baseSHA,
		}
		if toRef != "" {
			e["PRE_COMMIT_TO_REF"] = toRef
		}
		res, rerr := RunGitHook(ctx, repo, "pre-push", nil, nil, GitHookOptions{HomeDir: home, Env: e, Config: cfg})
		if rerr != nil {
			t.Fatalf("RunGitHook(toRef=%q, remoteBranch=%q): %v", toRef, remoteBranch, rerr)
		}
		return res
	}

	// (1) Positive controls: checked-out main pushing HEAD / mainSHA to main under direct-merge passes.
	runTestGit(t, repo, "checkout", "main")
	for _, toRef := range []string{"HEAD", mainSHA} {
		res := runWithPreCommitEnv(toRef, "main")
		if res.Blocked {
			t.Fatalf("legit main pushing toRef=%q: blocked=%v checks=%+v, want PASS", toRef, res.Blocked, res.Checks)
		}
	}
}

func TestPreCommitFixVerifyTriggeredByWorkflowRoundOrS5(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tomlText := "[maldrek]\nprofile = \"strict\"\n[maldrek.workflow]\nstate_machine = \"enforce\"\nfix_verify_mode = \"enforce\"\n[maldrek.bar]\nrequire_tests_doc_parity = false\n"
	repo, home, env := initTestGitRepo(t, tomlText)
	testutil.SetBranchPureFS(t, repo, "feat/wf-fv")
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc A() int { return 1 }\n", 0o644)
	runTestGit(t, repo, "add", "app.go")
	runTestGit(t, repo, "commit", "-m", "feat: clean base")
	headSHA := testutil.HeadOIDPureFS(t, repo)
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.RequireExplicitModel = "off"
	cfg.Specialists.ModelFloorEnforcement = "off"
	cfg.Bar.SecurityAuditMode = "off"
	cfg.Bar.PerformanceAuditMode = "off"
	cfg.Bar.VerifierAuditMode = "off"
	cfg.Bar.ReleaseAuditMode = "off"
	cfg.Simplify.AutoSweep = false
	// Stamp a 0-finding HEAD receipt so workflow state (not HEAD findings) drives fix-verify.
	stampCleanFeatureReceipt(t, ctx, repo, home, env, cfg, headSHA)

	seedWF := func(round int, phase string, tasks []sweepreceipt.WorkflowTask) {
		t.Helper()
		resOpts := config.ResolveOptions{HomeDir: home, Env: env}
		wfDir, derr := sweepreceipt.ResolveWorkflowStoreDir(repo, resOpts)
		if derr != nil {
			t.Fatal(derr)
		}
		if merr := os.MkdirAll(wfDir, 0o700); merr != nil {
			t.Fatal(merr)
		}
		key, kerr := sweepreceipt.SpecBranchKey("feat/wf-fv")
		if kerr != nil {
			t.Fatal(kerr)
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		st := sweepreceipt.BranchWorkflowState{
			SchemaVersion: sweepreceipt.WorkflowSchemaVersion,
			Branch:        "feat/wf-fv",
			BaseRef:       "main",
			Phase:         phase,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
			Round:         round,
			Tasks:         tasks,
			CreatedAt:     now,
			UpdatedAt:     now,
			History:       []sweepreceipt.WorkflowTransitionEntry{{From: sweepreceipt.WorkflowPhaseS0, To: phase, Event: "seed", Timestamp: now}},
		}
		if st.Tasks == nil {
			st.Tasks = []sweepreceipt.WorkflowTask{}
		}
		raw, merr := json.MarshalIndent(st, "", "  ")
		if merr != nil {
			t.Fatal(merr)
		}
		writeTestFile(t, filepath.Join(wfDir, key+".json"), string(raw)+"\n", 0o600)
	}

	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}
	for _, tc := range []struct {
		name  string
		round int
		phase string
		tasks []sweepreceipt.WorkflowTask
		want  bool
	}{
		{"round1_s4_no_fail", 1, sweepreceipt.WorkflowPhaseS4, nil, false},
		{"round2_s6", 2, sweepreceipt.WorkflowPhaseS6, nil, true},
		{"failed_in_loop_s6", 1, sweepreceipt.WorkflowPhaseS6, []sweepreceipt.WorkflowTask{{ID: "t1", Title: "T1", Slot: sweepreceipt.TaskSlotInLoop, Status: sweepreceipt.TaskStatusFailed}}, true},
		{"phase_s5", 1, sweepreceipt.WorkflowPhaseS5, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedWF(tc.round, tc.phase, tc.tasks)
			fv := checkPreCommitFixVerifyReceipt(
				ctx, repo, repo, "", "main", headSHA,
				[]string{"app.go"}, nil,
				false, false, true, false,
				cfg, opts,
			)
			if tc.want && (fv == nil || fv.Status != checks.StatusFail) {
				t.Errorf("%s: got %+v, want FAIL", tc.name, fv)
			}
			if !tc.want && fv != nil {
				t.Errorf("%s: got %+v, want nil", tc.name, fv)
			}
		})
	}

	// STEWARDKIT_SKIP_FIX_VERIFY=1 still bypasses on Round 2+.
	seedWF(2, sweepreceipt.WorkflowPhaseS6, nil)
	skipEnv := map[string]string{"HOME": home, "STEWARDKIT_SKIP_FIX_VERIFY": "1"}
	fvSkip := checkPreCommitFixVerifyReceipt(
		ctx, repo, repo, "", "main", headSHA,
		[]string{"app.go"}, nil,
		false, false, true, false,
		cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: skipEnv},
	)
	if fvSkip == nil || fvSkip.Status != checks.StatusPass {
		t.Fatalf("STEWARDKIT_SKIP_FIX_VERIFY=1 = %+v, want PASS", fvSkip)
	}
	// fix_verify_mode=off skips unconditionally.
	cfgOff := *cfg
	cfgOff.Workflow.FixVerifyMode = "off"
	if fvOff := checkPreCommitFixVerifyReceipt(
		ctx, repo, repo, "", "main", headSHA,
		[]string{"app.go"}, nil,
		false, false, true, false,
		&cfgOff, GitHookOptions{HomeDir: home, Config: &cfgOff, Env: env},
	); fvOff != nil {
		t.Fatalf("fix_verify_mode=off = %+v, want nil", fvOff)
	}
}

func TestHasNonExemptStagedFilesGlobalModeZeroExempt(t *testing.T) {
	t.Parallel()
	projCfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	projCfg.Mode = config.ModeProject
	projCfg.Bar.ExemptReviewFiles = []string{"docs/nits/"}

	if hasNonExemptStagedFiles([]string{"docs/nits/style.md"}, "", false, projCfg) {
		t.Fatalf("Project Mode docs/nits/style.md should be exempt")
	}

	globalCfg := *projCfg
	globalCfg.Mode = config.ModeGlobal
	globalCfg.Bar.ExemptReviewFiles = []string{"docs/nits/"}
	if !hasNonExemptStagedFiles([]string{"docs/nits/style.md"}, "", false, &globalCfg) {
		t.Fatalf("Global Mode must treat zero staged paths as exempt even when Bar.ExemptReviewFiles is populated")
	}
}

func TestCheckPreCommitFixVerifyReceiptSkipShortCircuitsEarly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	testutil.SetBranchPureFS(t, repo, "feat/skip-fv-early")
	headSHA := testutil.HeadOIDPureFS(t, repo)

	// Corrupt the workflow state JSON so evaluating wfErr would fail without early skip.
	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatal(err)
	}
	branchKey, err := sweepreceipt.SpecBranchKey("feat/skip-fv-early")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, branchKey+".json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}

	skipEnv := map[string]string{"HOME": home, "STEWARDKIT_SKIP_FIX_VERIFY": "1"}
	for _, mode := range []string{"enforce", "advisory"} {
		t.Run(mode, func(t *testing.T) {
			cfg, err := config.DefaultConfigForProfile("strict")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Mode = config.ModeProject
			cfg.Workflow.FixVerifyMode = mode
			cfg.Workflow.StateMachine = "enforce"
			res := checkPreCommitFixVerifyReceipt(
				ctx, repo, repo, "", "main", headSHA,
				[]string{"app.go"}, nil,
				false, false, true, false,
				cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: skipEnv},
			)
			if res == nil || res.Status != checks.StatusPass {
				t.Fatalf("mode=%s STEWARDKIT_SKIP_FIX_VERIFY=1 got %+v, want PASS before wfErr", mode, res)
			}
		})
	}
}

func TestCheckPrePushSweepReceiptAdvisoryAllFailureReturns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	headSHA := testutil.HeadOIDPureFS(t, repo)
	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject
	cfg.Git.PushPolicy = "on-delivery"
	cfg.Workflow.SweepGate = "advisory"
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	// 1. len(updates) == 0 && hasHead
	srEmpty, _ := checkPrePushSweepReceipt(ctx, repo, repo, "", cfg, "main", "main", "main", false, false, true, nil, opts)
	if srEmpty.Status != checks.StatusWarn {
		t.Errorf("advisory empty updates status = %q, want WARN (%s)", srEmpty.Status, srEmpty.Detail)
	}

	// 2. baseErr != nil
	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/adv",
		LocalSHA:  headSHA,
		RemoteRef: "refs/heads/feat/adv",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	srBadBase, _ := checkPrePushSweepReceipt(ctx, repo, repo, "", cfg, "main", "refs/heads/does-not-exist", "does-not-exist", true, false, true, updates, opts)
	if srBadBase.Status != checks.StatusWarn {
		t.Errorf("advisory bad base status = %q, want WARN (%s)", srBadBase.Status, srBadBase.Detail)
	}

	// 3. len(receiptProblems) > 0
	testutil.SetBranchPureFS(t, repo, "feat/adv")
	writeTestFile(t, filepath.Join(repo, "adv.go"), "package main\n", 0o644)
	runTestGit(t, repo, "add", "adv.go")
	runTestGit(t, repo, "commit", "-m", "adv commit")
	newSHA := testutil.HeadOIDPureFS(t, repo)
	advUpdates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/adv",
		LocalSHA:  newSHA,
		RemoteRef: "refs/heads/feat/adv",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	srMissing, _ := checkPrePushSweepReceipt(ctx, repo, repo, "", cfg, "main", "main", "main", false, false, true, advUpdates, opts)
	if srMissing.Status != checks.StatusWarn {
		t.Errorf("advisory missing receipt status = %q, want WARN (%s)", srMissing.Status, srMissing.Detail)
	}
}

func TestCheckPrePushFindingsHygieneLazyMetaWhenSweepGateOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	toml := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1) +
		"\n[maldrek.workflow]\nsweep_gate = \"off\"\nfindings_hygiene_mode = \"enforce\"\n"
	repo, home, env := initTestGitRepo(t, toml)
	testutil.SetBranchPureFS(t, repo, "feat/lazy-meta")

	// Commit only an exempt file so zeroChangeExit is true when computed lazily.
	writeTestFile(t, filepath.Join(repo, "docs", "nits", "note.md"), "# Note\n", 0o644)
	runTestGit(t, repo, "add", "docs/nits/note.md")
	runTestGit(t, repo, "commit", "-m", "exempt nit only")
	exemptSHA := testutil.HeadOIDPureFS(t, repo)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}
	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/lazy-meta",
		LocalSHA:  exemptSHA,
		RemoteRef: "refs/heads/feat/lazy-meta",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	// nil metaBySHA simulates sweep_gate=off; lazy hash sees zero-change-exit and passes.
	fh := checkPrePushFindingsHygiene(ctx, repo, repo, cfg, "main", "main", false, false, false, nil, updates, opts)
	if fh.Status != checks.StatusPass {
		t.Fatalf("lazy meta zero-change-exit got %+v, want PASS", fh)
	}

	// Bad base ref fails closed under enforce and warns under advisory.
	fhBad := checkPrePushFindingsHygiene(ctx, repo, repo, cfg, "main", "refs/heads/no-such-base", true, false, false, nil, updates, opts)
	if fhBad.Status != checks.StatusFail {
		t.Fatalf("lazy meta bad base enforce got %+v, want FAIL", fhBad)
	}
	cfgAdv := *cfg
	cfgAdv.Workflow.FindingsHygieneMode = "advisory"
	fhAdv := checkPrePushFindingsHygiene(ctx, repo, repo, &cfgAdv, "main", "refs/heads/no-such-base", true, false, false, nil, updates, GitHookOptions{HomeDir: home, Config: &cfgAdv, Env: env})
	if fhAdv.Status != checks.StatusWarn {
		t.Fatalf("lazy meta bad base advisory got %+v, want WARN", fhAdv)
	}
}

func TestPrePushWorkflowLockedBaseRefFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	testutil.SetBranchPureFS(t, repo, "release/next")
	writeTestFile(t, filepath.Join(repo, "rel.go"), "package main\n", 0o644)
	runTestGit(t, repo, "add", "rel.go")
	runTestGit(t, repo, "commit", "-m", "release/next commit")

	testutil.SetBranchPureFS(t, repo, "feat/locked-push")
	writeTestFile(t, filepath.Join(repo, "feat.go"), "package main\n", 0o644)
	runTestGit(t, repo, "add", "feat.go")
	runTestGit(t, repo, "commit", "-m", "feature commit")
	featSHA := testutil.HeadOIDPureFS(t, repo)

	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject
	cfg.Git.PushPolicy = "on-delivery"
	cfg.Workflow.StateMachine = "enforce"
	cfg.Workflow.SweepGate = "enforce"
	cfg.Workflow.FindingsHygieneMode = "off"

	// Lock feat/locked-push to release/next.
	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatal(err)
	}
	branchKey, err := sweepreceipt.SpecBranchKey("feat/locked-push")
	if err != nil {
		t.Fatal(err)
	}
	st := &sweepreceipt.BranchWorkflowState{
		SchemaVersion: 1,
		Branch:        "feat/locked-push",
		BaseRef:       "release/next",
		Phase:         sweepreceipt.WorkflowPhaseS8,
		CommitStatus:  sweepreceipt.CommitStatusSweptClean,
		PlanMode:      "detailed",
		Tasks:         []sweepreceipt.WorkflowTask{},
		History:       []sweepreceipt.WorkflowTransitionEntry{},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, branchKey+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Stamp receipt against release/next (NOT main).
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	treeHash, zeroChange, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "release/next", featSHA, cfg)
	if err != nil {
		t.Fatalf("ComputeNonExemptTreeHash(release/next): %v", err)
	}
	if zeroChange {
		t.Fatalf("expected non-exempt changes against release/next")
	}
	if _, err := sweepreceipt.RecordPendingReceipt(
		repo, "release/next", featSHA, treeHash, false,
		[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
		cfg, resolveOpts,
	); err != nil {
		t.Fatalf("RecordPendingReceipt: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "release/next", Pass: sweepreceipt.PassCodeReview, AgentID: "reviewer-1",
		LoadedSkill: "backend", ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0",
		HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass code-review: %v", err)
	}
	if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
		BaseRef: "release/next", Pass: sweepreceipt.PassTriage, AgentID: "triager-2",
		LoadedSkill: "triage", ModelTier: "flagship", Effort: "high", Findings: 0, SeverityTally: "0/0/0/0",
		HomeDir: home, Config: cfg, Env: env,
	}); err != nil {
		t.Fatalf("StampPass triage: %v", err)
	}

	updates := []prePushUpdate{{
		LocalRef:  "refs/heads/feat/locked-push",
		LocalSHA:  featSHA,
		RemoteRef: "refs/heads/feat/locked-push",
		RemoteSHA: strings.Repeat("0", 40),
	}}
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}
	sr, meta := checkPrePushSweepReceipt(ctx, repo, repo, "", cfg, "main", "main", "", false, false, true, updates, opts)
	if sr.Status != checks.StatusPass {
		t.Fatalf("checkPrePushSweepReceipt with locked release/next got %+v, want PASS", sr)
	}
	if _, ok := lookupPrePushBranchMeta(meta, featSHA, "release/next", false); !ok {
		t.Fatalf("expected metaBySHA to contain key for (%s, release/next), got %+v", featSHA, meta)
	}
}

func TestPrePushWorkflowStateBaseRefAndCaseInsensitiveMetaKey(t *testing.T) {
	t.Parallel()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	sha := testutil.HeadOIDPureFS(t, repo)
	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject
	cfg.Git.PushPolicy = "on-delivery"
	cfg.Workflow.StateMachine = "enforce"
	cfg.Workflow.SweepGate = "enforce"
	opts := GitHookOptions{HomeDir: home, Config: cfg, Env: env}

	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeState := func(branch string, st *sweepreceipt.BranchWorkflowState) {
		t.Helper()
		key, kerr := sweepreceipt.SpecBranchKey(branch)
		if kerr != nil {
			t.Fatal(kerr)
		}
		raw, merr := json.Marshal(st)
		if merr != nil {
			t.Fatal(merr)
		}
		if werr := os.WriteFile(filepath.Join(wfDir, key+".json"), raw, 0o600); werr != nil {
			t.Fatal(werr)
		}
	}

	staleHash := strings.Repeat("a", 64)
	liveHash := strings.Repeat("b", 64)

	// (a) defaultBranch="main", diffBase="release/next", explicitBaseSet=true.
	branchA := "feat/explicit-diffbase"
	updatesA := []prePushUpdate{{
		LocalRef: "refs/heads/" + branchA, LocalSHA: sha,
		RemoteRef: "refs/heads/" + branchA, RemoteSHA: strings.Repeat("0", 40),
	}}
	metaA := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "release/next", false): {nonExemptTreeHash: liveHash},
	}

	// (a1) stale BoundNonExemptTreeHash fails closed.
	writeState(branchA, &sweepreceipt.BranchWorkflowState{
		SchemaVersion:          1,
		Branch:                 branchA,
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleHash,
		Tasks:                  []sweepreceipt.WorkflowTask{},
		History:                []sweepreceipt.WorkflowTransitionEntry{},
	})
	if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", true, false, false, metaA, updatesA, opts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "bound_non_exempt_tree_hash") {
		t.Fatalf("(a1) stale BoundNonExemptTreeHash with diffBase=release/next got %+v, want FAIL containing bound_non_exempt_tree_hash", res)
	}

	// (a2) stale in_loop BoundTreeHash fails closed.
	writeState(branchA, &sweepreceipt.BranchWorkflowState{
		SchemaVersion:          1,
		Branch:                 branchA,
		BaseRef:                "main",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveHash,
		Tasks: []sweepreceipt.WorkflowTask{{
			ID:            "t-1",
			Slot:          sweepreceipt.TaskSlotInLoop,
			Status:        sweepreceipt.TaskStatusClean,
			BoundTreeHash: staleHash,
		}},
		History: []sweepreceipt.WorkflowTransitionEntry{},
	})
	if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", true, false, false, metaA, updatesA, opts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "bound_tree_hash") {
		t.Fatalf("(a2) stale in_loop BoundTreeHash with diffBase=release/next got %+v, want FAIL containing bound_tree_hash", res)
	}

	// (a3) zeroChangeExit=true passes cleanly.
	metaZero := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "release/next", false): {zeroChangeExit: true, nonExemptTreeHash: liveHash},
	}
	if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", true, false, false, metaZero, updatesA, opts); res == nil || res.Status != checks.StatusPass {
		t.Fatalf("(a3) zeroChangeExit=true got %+v, want PASS", res)
	}

	// (b) explicitBaseSet=false with invalid state.BaseRef ("HEAD" and self-ref branch).
	branchB := "feat/invalid-stateref"
	updatesB := []prePushUpdate{{
		LocalRef: "refs/heads/" + branchB, LocalSHA: sha,
		RemoteRef: "refs/heads/" + branchB, RemoteSHA: strings.Repeat("0", 40),
	}}
	metaB := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "release/next", false): {nonExemptTreeHash: liveHash},
	}
	// (b1) corrupt persisted BaseRef rejected at load time.
	for _, badBase := range []string{"HEAD", branchB} {
		writeState(branchB, &sweepreceipt.BranchWorkflowState{
			SchemaVersion:          1,
			Branch:                 branchB,
			BaseRef:                badBase,
			Phase:                  sweepreceipt.WorkflowPhaseS8,
			CommitStatus:           sweepreceipt.CommitStatusSweptClean,
			PlanMode:               sweepreceipt.PlanModeDetailed,
			PlanConfirmed:          true,
			BoundNonExemptTreeHash: staleHash,
			Tasks:                  []sweepreceipt.WorkflowTask{},
			History:                []sweepreceipt.WorkflowTransitionEntry{},
		})
		if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", false, false, false, metaB, updatesB, opts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "corrupt branch workflow base_ref") {
			t.Fatalf("(b1) bad state.BaseRef=%q got %+v, want FAIL containing corrupt branch workflow base_ref", badBase, res)
		}
	}
	// (b2) valid persisted state with Branch="" and BaseRef=branchB passes ValidateBranchWorkflowState
	// then fails ValidateWorkflowBaseRef(cand, branchB, opts.Platform) and falls back to diffBase="release/next".
	writeState(branchB, &sweepreceipt.BranchWorkflowState{
		SchemaVersion:          1,
		Branch:                 "",
		BaseRef:                branchB,
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleHash,
		Tasks:                  []sweepreceipt.WorkflowTask{},
		History:                []sweepreceipt.WorkflowTransitionEntry{},
	})
	if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", false, false, false, metaB, updatesB, opts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "bound_non_exempt_tree_hash") {
		t.Fatalf("(b2a) fallback to diffBase=release/next with stale hash got %+v, want FAIL containing bound_non_exempt_tree_hash", res)
	}
	writeState(branchB, &sweepreceipt.BranchWorkflowState{
		SchemaVersion:          1,
		Branch:                 "",
		BaseRef:                branchB,
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: liveHash,
		Tasks:                  []sweepreceipt.WorkflowTask{},
		History:                []sweepreceipt.WorkflowTransitionEntry{},
	})
	if res := checkPrePushWorkflowState(repo, cfg, "main", "release/next", false, false, false, metaB, updatesB, opts); res == nil || res.Status != checks.StatusPass {
		t.Fatalf("(b2b) fallback to diffBase=release/next with live hash got %+v, want PASS", res)
	}

	// (c) caseInsensitive=true matches "Release/Next" against "release/next" and enforces stale tree hash;
	// caseInsensitive=false preserves exact case distinction.
	branchC := "feat/case-meta"
	updatesC := []prePushUpdate{{
		LocalRef: "refs/heads/" + branchC, LocalSHA: sha,
		RemoteRef: "refs/heads/" + branchC, RemoteSHA: strings.Repeat("0", 40),
	}}
	writeState(branchC, &sweepreceipt.BranchWorkflowState{
		SchemaVersion:          1,
		Branch:                 branchC,
		BaseRef:                "release/next",
		Phase:                  sweepreceipt.WorkflowPhaseS8,
		CommitStatus:           sweepreceipt.CommitStatusSweptClean,
		PlanMode:               sweepreceipt.PlanModeDetailed,
		PlanConfirmed:          true,
		BoundNonExemptTreeHash: staleHash,
		Tasks:                  []sweepreceipt.WorkflowTask{},
		History:                []sweepreceipt.WorkflowTransitionEntry{},
	})
	metaCIMixed := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "Release/Next", true): {nonExemptTreeHash: liveHash},
	}
	if res := checkPrePushWorkflowState(repo, cfg, "main", "main", false, true, false, metaCIMixed, updatesC, opts); res == nil || res.Status != checks.StatusFail || !strings.Contains(res.Detail, "bound_non_exempt_tree_hash") {
		t.Fatalf("(c1) caseInsensitive=true mixed-case key should match and fail on stale hash, got %+v", res)
	}
	metaCSMixed := map[string]prePushBranchMeta{
		prePushMetaKey(sha, "Release/Next", false): {nonExemptTreeHash: liveHash},
	}
	if _, ok := lookupPrePushBranchMeta(metaCSMixed, sha, "release/next", false); ok {
		t.Fatalf("(c2) caseInsensitive=false must preserve exact case distinction")
	}
	if _, ok := lookupPrePushBranchMeta(metaCSMixed, sha, "Release/Next", false); !ok {
		t.Fatalf("(c2) caseInsensitive=false must match identical case")
	}
}

func TestPrePushCheckBarUsesWorkflowBaseRefFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tomlText := "[maldrek]\nprofile = \"strict\"\n[maldrek.git]\ndefault_branch = \"main\"\npush_policy = \"on-delivery\"\n[maldrek.bar]\nprotected_files = [\"docs/intent.md\"]\nrequire_tests_doc_parity = false\n[maldrek.workflow]\nstate_machine = \"enforce\"\nsweep_gate = \"off\"\nfindings_hygiene_mode = \"off\"\n"
	repo, home, env := initTestGitRepo(t, tomlText)

	// Seed docs/intent.md on main.
	writeTestFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent v1\n", 0o644)
	runTestGit(t, repo, "add", "docs/intent.md")
	runTestGit(t, repo, "commit", "-m", "chore: seed intent")

	// Branch release/next edits protected docs/intent.md ahead of main.
	testutil.SetBranchPureFS(t, repo, "release/next")
	writeTestFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent v2\n", 0o644)
	runTestGit(t, repo, "add", "docs/intent.md")
	runTestGit(t, repo, "commit", "-m", "docs: update intent on release/next")

	// Branch feat/bar-wf-base branches from release/next and adds a normal file only.
	testutil.SetBranchPureFS(t, repo, "feat/bar-wf-base")
	writeTestFile(t, filepath.Join(repo, "feature.go"), "package main\nfunc Feature() int { return 1 }\n", 0o644)
	runTestGit(t, repo, "add", "feature.go")
	runTestGit(t, repo, "commit", "-m", "feat: add feature")
	featSHA := testutil.HeadOIDPureFS(t, repo)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Specialists.CoordinatorAckPause = "off"
	stdin := func() *strings.Reader {
		return strings.NewReader("refs/heads/feat/bar-wf-base " + featSHA + " refs/heads/feat/bar-wf-base " + strings.Repeat("0", 40) + "\n")
	}

	// (1) Without workflow state, check_bar diffs against main and FAILS on docs/intent.md.
	resNoWF, err := RunGitHook(ctx, repo, "pre-push", nil, stdin(), GitHookOptions{HomeDir: home, Config: cfg, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(no workflow state): %v", err)
	}
	if c := findHookCheck(t, resNoWF.Checks, "check_bar"); c.Status != checks.StatusFail {
		t.Fatalf("without workflow state expected check_bar FAIL against main, got %+v", c)
	}

	// (2) With workflow state locked to release/next, check_bar diffs against release/next and PASSES.
	wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatal(err)
	}
	branchKey, err := sweepreceipt.SpecBranchKey("feat/bar-wf-base")
	if err != nil {
		t.Fatal(err)
	}
	st := &sweepreceipt.BranchWorkflowState{
		SchemaVersion: 1,
		Branch:        "feat/bar-wf-base",
		BaseRef:       "release/next",
		Phase:         sweepreceipt.WorkflowPhaseS8,
		CommitStatus:  sweepreceipt.CommitStatusSweptClean,
		PlanMode:      sweepreceipt.PlanModeDetailed,
		PlanConfirmed: true,
		Tasks:         []sweepreceipt.WorkflowTask{},
		History:       []sweepreceipt.WorkflowTransitionEntry{},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, branchKey+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	resWithWF, err := RunGitHook(ctx, repo, "pre-push", nil, stdin(), GitHookOptions{HomeDir: home, Config: cfg, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(with workflow state): %v", err)
	}
	if c := findHookCheck(t, resWithWF.Checks, "check_bar"); c.Status != checks.StatusPass {
		t.Fatalf("with workflow state base=release/next expected check_bar PASS, got %+v", c)
	}

	// (3) With state_machine=off, check_bar falls back to defaultBranch (main) and FAILS.
	cfgOff := *cfg
	cfgOff.Workflow.StateMachine = "off"
	resSMOff, err := RunGitHook(ctx, repo, "pre-push", nil, stdin(), GitHookOptions{HomeDir: home, Config: &cfgOff, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(state_machine=off): %v", err)
	}
	if c := findHookCheck(t, resSMOff.Checks, "check_bar"); c.Status != checks.StatusFail {
		t.Fatalf("with state_machine=off expected check_bar FAIL against main, got %+v", c)
	}
}

func TestPreCommitAndPrePushDeduplicatedHotPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	testutil.SetBranchPureFS(t, repo, "feat/hotpath-dedup")
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Hot() int { return 1 }\n", 0o644)
	runTestGit(t, repo, "add", "app.go")
	runTestGit(t, repo, "commit", "-m", "feat: base commit")
	headSHA := testutil.HeadOIDPureFS(t, repo)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.Workflow.StateMachine = "enforce"
	cfg.Workflow.FixVerifyMode = "enforce"
	cfg.RequireSpecialistSkills = false
	cfg.Specialists.ArchitectHandoff = "off"
	cfg.Specialists.CoordinatorAckPause = "off"

	// 1. validateExplicitBaseBranchWithBranch normalizes refs/heads/* directly from symFull
	// and rejects self-branch using the pre-resolved branch.
	normMain, err := validateExplicitBaseBranchWithBranch(ctx, repo, "main", false, "feat/hotpath-dedup", nil)
	if err != nil || normMain != "main" {
		t.Fatalf("validateExplicitBaseBranchWithBranch(main, feat/hotpath-dedup) = (%q, %v), want (\"main\", nil)", normMain, err)
	}
	if _, err := validateExplicitBaseBranchWithBranch(ctx, repo, "feat/hotpath-dedup", false, "feat/hotpath-dedup", nil); err == nil || !strings.Contains(err.Error(), "self-referential") {
		t.Fatalf("validateExplicitBaseBranchWithBranch(self) = %v, want self-referential error", err)
	}
	if _, err := validateExplicitBaseBranchWithBranch(ctx, repo, "main", false, "", context.DeadlineExceeded); err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("validateExplicitBaseBranchWithBranch(curBranchErr) = %v, want deadline exceeded error", err)
	}

	// 2. Stage a clean change and verify RunGitHook(pre-commit) runs secret_scan once
	// and keeps check_bar green with SkipSecretScan + pre-resolved staged diff/branch.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Hot() int { return 2 }\n", 0o644)
	runTestGit(t, repo, "add", "app.go")

	seedWF := func(round int, phase string) {
		t.Helper()
		wfDir, err := sweepreceipt.ResolveWorkflowStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(wfDir, 0o700); err != nil {
			t.Fatal(err)
		}
		key, err := sweepreceipt.SpecBranchKey("feat/hotpath-dedup")
		if err != nil {
			t.Fatal(err)
		}
		st := &sweepreceipt.BranchWorkflowState{
			SchemaVersion: 1,
			Branch:        "feat/hotpath-dedup",
			BaseRef:       "main",
			Round:         round,
			Phase:         phase,
			CommitStatus:  sweepreceipt.CommitStatusUncommitted,
			PlanMode:      sweepreceipt.PlanModeDetailed,
			PlanConfirmed: true,
			Tasks:         []sweepreceipt.WorkflowTask{},
			History:       []sweepreceipt.WorkflowTransitionEntry{},
		}
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wfDir, key+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	seedWF(1, sweepreceipt.WorkflowPhaseS4)
	pcRes, err := RunGitHook(ctx, repo, "pre-commit", nil, nil, GitHookOptions{HomeDir: home, Config: cfg, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(pre-commit R1): %v", err)
	}
	secretCount := 0
	for _, c := range pcRes.Checks {
		if c.Name == "secret_scan" {
			secretCount++
			if c.Status != checks.StatusPass {
				t.Errorf("secret_scan = %+v, want PASS", c)
			}
		}
	}
	if secretCount != 1 {
		t.Fatalf("pre-commit emitted %d secret_scan checks, want 1", secretCount)
	}
	if cb := findHookCheck(t, pcRes.Checks, "check_bar"); cb.Status != checks.StatusPass {
		t.Fatalf("pre-commit check_bar = %+v, want PASS", cb)
	}

	// 3. Single-pass checkPreCommitFixVerifyReceiptWithPreResolved skips on R1,
	// fails closed on R2+ and S5 without requiring redundant receipt verification.
	preGit := buildPreCommitPreResolvedGit(ctx, repo, "", "main", headSHA, false)
	if preGit == nil {
		t.Fatal("buildPreCommitPreResolvedGit returned nil")
	}
	seedWF(1, sweepreceipt.WorkflowPhaseS4)
	if fv := checkPreCommitFixVerifyReceiptWithPreResolved(
		ctx, repo, repo, "", "main", headSHA,
		[]string{"app.go"}, nil,
		false, false, true, false,
		preGit, true, "feat/hotpath-dedup", nil, true,
		cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: env},
	); fv != nil {
		t.Fatalf("R1 S4 fix-verify = %+v, want nil", fv)
	}
	for _, tc := range []struct {
		name  string
		round int
		phase string
	}{
		{"round2_s6", 2, sweepreceipt.WorkflowPhaseS6},
		{"phase_s5", 1, sweepreceipt.WorkflowPhaseS5},
	} {
		seedWF(tc.round, tc.phase)
		fv := checkPreCommitFixVerifyReceiptWithPreResolved(
			ctx, repo, repo, "", "main", headSHA,
			[]string{"app.go"}, nil,
			false, false, true, false,
			preGit, true, "feat/hotpath-dedup", nil, true,
			cfg, GitHookOptions{HomeDir: home, Config: cfg, Env: env},
		)
		if fv == nil || fv.Status != checks.StatusFail {
			t.Fatalf("%s fix-verify = %+v, want FAIL", tc.name, fv)
		}
	}

	// 4. Commit and run pre-push with pre-resolved branch + LazyCommittedDiff ResolvedGit.
	seedWF(1, sweepreceipt.WorkflowPhaseS6)
	runTestGit(t, repo, "commit", "-m", "feat: update hotpath")
	tipSHA := testutil.HeadOIDPureFS(t, repo)
	stdin := strings.NewReader("refs/heads/feat/hotpath-dedup " + tipSHA + " refs/heads/feat/hotpath-dedup " + strings.Repeat("0", 40) + "\n")
	ppRes, err := RunGitHook(ctx, repo, "pre-push", nil, stdin, GitHookOptions{HomeDir: home, Config: cfg, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(pre-push): %v", err)
	}
	if cb := findHookCheck(t, ppRes.Checks, "check_bar"); cb.Status != checks.StatusPass {
		t.Fatalf("pre-push check_bar = %+v, want PASS", cb)
	}
	if nfp := findHookCheck(t, ppRes.Checks, "no_force_push"); nfp.Status != checks.StatusPass {
		t.Fatalf("pre-push no_force_push = %+v, want PASS", nfp)
	}

	// 5. headReceiptHasFindingsOrTally with preGit == nil must honor non-default diffBase
	// and fail closed when diffBase is unresolvable even while main exists.
	t.Run("headReceiptHasFindingsOrTally_nil_preGit", func(t *testing.T) {
		runTestGit(t, repo, "checkout", "main")
		testutil.SetBranchPureFS(t, repo, "release/next")
		writeTestFile(t, filepath.Join(repo, "rel.go"), "package app\nfunc Rel() int { return 1 }\n", 0o644)
		runTestGit(t, repo, "add", "rel.go")
		runTestGit(t, repo, "commit", "-m", "chore: release/next base")
		testutil.SetBranchPureFS(t, repo, "feat/rn-nil-pregit")
		writeTestFile(t, filepath.Join(repo, "feat.go"), "package app\nfunc Feat() int { return 1 }\n", 0o644)
		runTestGit(t, repo, "add", "feat.go")
		runTestGit(t, repo, "commit", "-m", "feat: branch off release/next")
		rnHead := testutil.HeadOIDPureFS(t, repo)

		rnHash, rnZero, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "release/next", rnHead, cfg)
		if err != nil || rnZero || rnHash == "" {
			t.Fatalf("ComputeNonExemptTreeHash(release/next) = (%q, %v, %v)", rnHash, rnZero, err)
		}
		mainHash, mainZero, err := sweepreceipt.ComputeNonExemptTreeHash(ctx, repo, "main", rnHead, cfg)
		if err != nil || mainZero || mainHash == "" {
			t.Fatalf("ComputeNonExemptTreeHash(main) = (%q, %v, %v)", mainHash, mainZero, err)
		}
		if rnHash == mainHash {
			t.Fatalf("expected distinct tree hashes for release/next vs main, both %q", rnHash)
		}

		resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
		if _, err := sweepreceipt.RecordPendingReceipt(
			repo, "release/next", rnHead, rnHash, false,
			[]string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
			cfg, resolveOpts,
		); err != nil {
			t.Fatalf("RecordPendingReceipt(release/next): %v", err)
		}
		if _, err := sweepreceipt.StampPass(ctx, repo, sweepreceipt.StampOptions{
			BaseRef: "release/next", Pass: sweepreceipt.PassCodeReview, AgentID: "rev-rn-1",
			LoadedSkill: "systems-cli", ModelTier: "flagship", Effort: "high",
			Findings: 1, SeverityTally: "0/0/1/0", HomeDir: home, Config: cfg, Env: env,
		}); err != nil {
			t.Fatalf("StampPass(release/next): %v", err)
		}

		t.Run("non_default_diffBase", func(t *testing.T) {
			hasFindings, gotHash, gotZero, err := headReceiptHasFindingsOrTally(
				ctx, repo, "release/next", "feat/rn-nil-pregit", nil, cfg,
				GitHookOptions{HomeDir: home, Config: cfg, Env: env},
			)
			if err != nil {
				t.Fatalf("headReceiptHasFindingsOrTally(release/next, nil) unexpected error: %v", err)
			}
			if gotZero {
				t.Fatalf("got zeroChange=true, want false")
			}
			if gotHash != rnHash {
				t.Fatalf("got treeHash=%q, want release/next hash %q (main=%q)", gotHash, rnHash, mainHash)
			}
			if !hasFindings {
				t.Fatalf("got hasFindings=false, want true for stamped release/next receipt")
			}
		})

		t.Run("unresolvable_diffBase_fails_closed", func(t *testing.T) {
			_, _, _, err := headReceiptHasFindingsOrTally(
				ctx, repo, "nonexistent/base-branch", "feat/rn-nil-pregit", nil, cfg,
				GitHookOptions{HomeDir: home, Config: cfg, Env: env},
			)
			if err == nil {
				t.Fatalf("headReceiptHasFindingsOrTally(nonexistent/base-branch, nil) succeeded, want error")
			}
		})
	})
}

func TestPrePushHookFindingsHygieneRealCasesOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tomlCfg := "[maldrek]\nprofile = \"strict\"\n\n" +
		"[maldrek.bar]\nreal_cases_only = true\nrequire_tests_doc_parity = false\n\n" +
		"[maldrek.workflow]\nfindings_hygiene_mode = \"enforce\"\n\n" +
		"[maldrek.git]\ndefault_branch = \"main\"\npush_policy = \"on-delivery\"\n\n" +
		"[maldrek.hygiene]\nmin_free_disk_gb = 0\n\n" +
		"[maldrek.docs]\nintent = \"docs/intent.md\"\nfindings = \"docs/findings.md\"\n"

	repo, home, env := initTestGitRepo(t, tomlCfg)
	baseSHA := testutil.HeadOIDPureFS(t, repo)

	testutil.SetBranchPureFS(t, repo, "feat/pp-rco")
	badLedger := "# Findings\n\n## Current Branch Overview\n\n| Branch | Started | Status | Next Gate |\n| --- | --- | --- | --- |\n| `feat/pp-rco` | Dec 30, 2026 | Active | Review |\n\n## Active Branch Steps & Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `F-BAD` | Open | Uncited active finding |\n"
	writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), badLedger, 0o644)
	runTestGit(t, repo, "add", "docs/findings.md")
	runTestGit(t, repo, "commit", "-m", "add non-compliant ledger")
	badSHA := testutil.HeadOIDPureFS(t, repo)

	pushStdin := func(sha string) *strings.Reader {
		return strings.NewReader("refs/heads/feat/pp-rco " + sha + " refs/heads/feat/pp-rco " + baseSHA + "\n")
	}

	resBad, err := RunGitHook(ctx, repo, "pre-push", nil, pushStdin(badSHA), GitHookOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(bad): %v", err)
	}
	if !resBad.Blocked {
		t.Fatalf("expected pre-push blocked for missing real_cases_only provenance, got %+v", resBad)
	}
	hygBad := findHookCheck(t, resBad.Checks, "findings_hygiene")
	if hygBad.Status != checks.StatusFail || !strings.Contains(hygBad.Detail, "F-BAD") {
		t.Fatalf("expected findings_hygiene FAIL mentioning F-BAD, got %+v", hygBad)
	}

	// Guard invariant exempts the active row and lets findings_hygiene pass.
	goodLedger := "# Findings\n\n## Current Branch Overview\n\n| Branch | Started | Status | Next Gate |\n| --- | --- | --- | --- |\n| `feat/pp-rco` | Dec 30, 2026 | Active | Review |\n\n## Active Branch Steps & Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `F-BAD` | Open | Guard boundary \u2014 Guard invariant: docs/intent.md 1.28 |\n"
	writeTestFile(t, filepath.Join(repo, "docs", "findings.md"), goodLedger, 0o644)
	runTestGit(t, repo, "add", "docs/findings.md")
	runTestGit(t, repo, "commit", "-m", "add guard invariant")
	goodSHA := testutil.HeadOIDPureFS(t, repo)

	resGood, err := RunGitHook(ctx, repo, "pre-push", nil, pushStdin(goodSHA), GitHookOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("RunGitHook(good): %v", err)
	}
	hygGood := findHookCheck(t, resGood.Checks, "findings_hygiene")
	if hygGood.Status != checks.StatusPass {
		t.Fatalf("expected findings_hygiene PASS with Guard invariant, got %+v", hygGood)
	}
}
