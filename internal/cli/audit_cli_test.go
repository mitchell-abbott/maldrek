package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestAuditCLI_LifecycleCarryForwardAndExitCodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		OrchestrationMode:     omcStrPtr("single-agent"),
		RequireTestsDocParity: omcBoolPtr(false),
		MinFreeDiskGB:         omcFloatPtr(0.0),
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	writeFixtureFile(t, repo, "pkg/alpha.go", "package pkg\nfunc Alpha() int { return 1 }\n")
	writeFixtureFile(t, repo, "README.md", "# Demo\n\nInitial docs.\n")
	cmInitGitRepo(t, repo, "main", true)
	testutil.SetBranchPureFS(t, repo, "feat/audit-cli")
	writeFixtureFile(t, repo, "pkg/alpha.go", "package pkg\nfunc Alpha() int { return 2 }\n")
	writeFixtureFile(t, repo, "README.md", "# Demo\n\nUpdated user docs.\n")
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "update alpha and readme")

	// Usage errors -> exit 2
	usageCases := [][]string{
		{"audit", "prep", repo, "--home", home, "--json"},
		{"audit", "prep", repo, "--rubric", "security", "--base", "main", "--baseline", "--home", home, "--json"},
		{"audit", "prep", repo, "--rubric", "security", "--context-tokens", "0", "--home", home, "--json"},
		{"audit", "stamp", repo, "--rubric", "security", "--home", home, "--json"},
		{"audit", "clear", repo, "--home", home, "--json"},
		{"audit", "clear", repo, "--rubric", "security", "--all", "--home", home, "--json"},
	}
	for _, args := range usageCases {
		code, out, _ := runCLI(t, nil, args...)
		if code != 2 || !strings.Contains(out, `"ok": false`) {
			t.Errorf("args=%v got code=%d out=%s, want exit 2 with ok=false", args, code, out)
		}
	}

	// Operational error: stamp before prep -> exit 1
	code, out, _ := runCLI(t, nil, "audit", "stamp", repo, "--rubric", "security", "--lane", "lane-01", "--severity-tally", "0/0/0/0", "--home", home, "--json")
	if code != 1 || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("stamp before prep: code=%d out=%s, want exit 1", code, out)
	}

	// Prep Round 1 (security)
	bundlePath := filepath.Join(tmp, "sec-bundle.md")
	code, prepOut, errOut := runCLI(t, nil, "audit", "prep", repo, "--rubric", "security", "--base", "main", "--out", bundlePath, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit prep failed (%d): out=%s err=%s", code, prepOut, errOut)
	}
	var prep1 struct {
		OK            bool   `json:"ok"`
		Mode          string `json:"mode"`
		Branch        string `json:"branch"`
		RubricKey     string `json:"rubric_key"`
		Round         int    `json:"round"`
		Converged     bool   `json:"converged"`
		TotalLanes    int    `json:"total_lanes"`
		PendingLanes  int    `json:"pending_lanes"`
		ContextTokens int    `json:"context_tokens"`
		LaneMaxBytes  int    `json:"lane_max_bytes"`
		BundlePath    string `json:"bundle_path"`
		Lanes         []struct {
			LaneID string `json:"lane_id"`
			Status string `json:"status"`
		} `json:"lanes"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(prepOut), &prep1); err != nil {
		t.Fatalf("invalid prep JSON: %v\n%s", err, prepOut)
	}
	if !prep1.OK || prep1.Mode != config.ModeProject || prep1.Branch != "feat/audit-cli" ||
		prep1.RubricKey != "security" || prep1.Round != 1 || prep1.Converged ||
		prep1.TotalLanes < 1 || prep1.PendingLanes != prep1.TotalLanes ||
		prep1.ContextTokens <= 0 || prep1.LaneMaxBytes <= 0 ||
		prep1.BundlePath == "" || prep1.Warnings == nil {
		t.Fatalf("unexpected prep1 payload: %+v", prep1)
	}

	// Stamp all lanes clean
	for _, l := range prep1.Lanes {
		code, sOut, sErr := runCLI(t, nil,
			"audit", "stamp", repo,
			"--rubric", "security",
			"--lane", l.LaneID,
			"--agent-id", "auditor-1",
			"--loaded-skill", "maldrek-tailored-security-audit",
			"--model-tier", "standard",
			"--effort", "medium",
			"--findings", "0",
			"--severity-tally", "0/0/0/0",
			"--summary", "clean lane",
			"--home", home,
			"--json",
		)
		if code != 0 {
			t.Fatalf("audit stamp(%s) failed (%d): %s %s", l.LaneID, code, sOut, sErr)
		}
	}

	// Status should report all_converged=true
	code, stOut, stErr := runCLI(t, nil, "audit", "status", repo, "--rubric", "security", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit status failed (%d): %s %s", code, stOut, stErr)
	}
	var status1 struct {
		OK           bool `json:"ok"`
		AllConverged bool `json:"all_converged"`
		Sessions     []struct {
			RubricKey string `json:"rubric_key"`
			Converged bool   `json:"converged"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(stOut), &status1); err != nil {
		t.Fatalf("invalid status JSON: %v", err)
	}
	if !status1.OK || !status1.AllConverged || len(status1.Sessions) != 1 || !status1.Sessions[0].Converged {
		t.Fatalf("unexpected status1: %+v", status1)
	}

	// Re-prep Round 2 with unchanged files -> carried_forward + converged (round stays 1 until inputs change)
	code, prep2Out, prep2Err := runCLI(t, nil, "audit", "prep", repo, "--rubric", "security", "--base", "main", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit prep round 2 failed (%d): %s %s", code, prep2Out, prep2Err)
	}
	var prep2 struct {
		Round               int  `json:"round"`
		Converged           bool `json:"converged"`
		PendingLanes        int  `json:"pending_lanes"`
		CarriedForwardLanes int  `json:"carried_forward_lanes"`
		TotalLanes          int  `json:"total_lanes"`
	}
	if err := json.Unmarshal([]byte(prep2Out), &prep2); err != nil {
		t.Fatalf("invalid prep2 JSON: %v", err)
	}
	if prep2.Round != 1 || !prep2.Converged || prep2.PendingLanes != 0 || prep2.CarriedForwardLanes != prep2.TotalLanes {
		t.Fatalf("unexpected round 2 carry-forward: %+v", prep2)
	}

	// Docs-clarity blind bundle structurally excludes Go source code
	dcBundle := filepath.Join(tmp, "docs-clarity-bundle.md")
	code, dcOut, dcErr := runCLI(t, nil, "audit", "prep", repo, "--rubric", "docs-clarity", "--out", dcBundle, "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit prep docs-clarity failed (%d): %s %s", code, dcOut, dcErr)
	}
	dcBytes, err := os.ReadFile(dcBundle)
	if err != nil {
		t.Fatalf("read docs-clarity bundle: %v", err)
	}
	dcText := string(dcBytes)
	if !strings.Contains(dcText, "Updated user docs.") || strings.Contains(dcText, "func Alpha()") {
		t.Fatalf("docs-clarity blind bundle leaked code or missed docs:\n%s", dcText)
	}

	// Clear --dry-run preserves sessions, real clear removes them
	code, dryOut, dryErr := runCLI(t, nil, "audit", "clear", repo, "--all", "--dry-run", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit clear --dry-run failed (%d): %s %s", code, dryOut, dryErr)
	}
	if !strings.Contains(dryOut, `"dry_run": true`) || !strings.Contains(dryOut, `"removed_count": 2`) {
		t.Fatalf("unexpected dry-run clear output: %s", dryOut)
	}
	code, clrOut, clrErr := runCLI(t, nil, "audit", "clear", repo, "--all", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("audit clear failed (%d): %s %s", code, clrOut, clrErr)
	}
	if !strings.Contains(clrOut, `"removed_count": 2`) {
		t.Fatalf("unexpected clear output: %s", clrOut)
	}

	t.Run("strict_profile_generated_stamp_command_roundtrip", func(t *testing.T) {
		strictTmp := makeTempDirResolved(t)
		strictHome := filepath.Join(strictTmp, "home")
		strictRepo := filepath.Join(strictTmp, "repo")
		if err := os.MkdirAll(strictHome, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := installer.InitRepo(ctx, strictRepo, installer.InitOptions{
			Profile:               omcStrPtr("strict"),
			OrchestrationMode:     omcStrPtr("auto"),
			RequireTestsDocParity: omcBoolPtr(false),
			MinFreeDiskGB:         omcFloatPtr(0.0),
		}); err != nil {
			t.Fatalf("InitRepo(strict): %v", err)
		}
		writeFixtureFile(t, strictRepo, "README.md", "# Strict Demo\n\nInitial docs.\n")
		cmInitGitRepo(t, strictRepo, "main", true)
		testutil.SetBranchPureFS(t, strictRepo, "feat/strict-stamp-roundtrip")
		writeFixtureFile(t, strictRepo, "README.md", "# Strict Demo\n\nUpdated docs.\n")
		runGitFixture(t, strictRepo, "add", "-A")
		runGitFixture(t, strictRepo, "commit", "-m", "update readme")

		strictBundle := filepath.Join(strictTmp, "docs-clarity-strict.md")
		code, pOut, pErr := runCLI(t, nil, "audit", "prep", strictRepo, "--rubric", "docs-clarity", "--out", strictBundle, "--home", strictHome, "--json")
		if code != 0 {
			t.Fatalf("strict audit prep failed (%d): out=%s err=%s", code, pOut, pErr)
		}
		var strictPrep struct {
			Lanes []struct {
				LaneID string `json:"lane_id"`
			} `json:"lanes"`
		}
		if err := json.Unmarshal([]byte(pOut), &strictPrep); err != nil || len(strictPrep.Lanes) == 0 {
			t.Fatalf("unexpected strict prep JSON (%v): %s", err, pOut)
		}
		bBytes, err := os.ReadFile(strictBundle)
		if err != nil {
			t.Fatalf("read strict bundle: %v", err)
		}
		if !strings.Contains(string(bBytes), "--model-tier frontier --effort high") {
			t.Fatalf("expected strict docs-clarity bundle to contain '--model-tier frontier --effort high', got:\n%s", string(bBytes))
		}

		// Omitting --model-tier / --effort must fail closed under strict profile.
		code, failOut, _ := runCLI(t, nil,
			"audit", "stamp", strictRepo,
			"--rubric", "docs-clarity",
			"--lane", strictPrep.Lanes[0].LaneID,
			"--agent-id", "auditor-1",
			"--loaded-skill", "maldrek-tailored-auditor",
			"--findings", "0",
			"--home", strictHome,
			"--json",
		)
		if code == 0 || !strings.Contains(failOut, "--model-tier") || !strings.Contains(failOut, "--effort") {
			t.Fatalf("expected strict audit stamp without model/effort to fail closed, got code=%d out=%s", code, failOut)
		}

		// Supplying --model-tier frontier --effort high (matching generated command) succeeds.
		code, okOut, okErr := runCLI(t, nil,
			"audit", "stamp", strictRepo,
			"--rubric", "docs-clarity",
			"--lane", strictPrep.Lanes[0].LaneID,
			"--agent-id", "auditor-1",
			"--loaded-skill", "maldrek-tailored-auditor",
			"--model-tier", "frontier",
			"--effort", "high",
			"--findings", "0",
			"--home", strictHome,
			"--json",
		)
		if code != 0 || !strings.Contains(okOut, `"ok": true`) {
			t.Fatalf("expected strict audit stamp with frontier/high to succeed, got code=%d out=%s err=%s", code, okOut, okErr)
		}
	})

	t.Run("rejects_removed_harness_and_cache_dir_flags", func(t *testing.T) {
		cases := []struct {
			name        string
			args        []string
			wantMessage string
		}{
			{
				name:        "harness_claude",
				args:        []string{"audit", "prep", repo, "--rubric", "security", "--harness", "claude", "--home", home, "--json"},
				wantMessage: "unknown flag: --harness",
			},
			{
				name:        "harness_roo",
				args:        []string{"audit", "prep", repo, "--rubric", "security", "--harness", "roo", "--home", home, "--json"},
				wantMessage: "unknown flag: --harness",
			},
			{
				name:        "cache_dir",
				args:        []string{"audit", "prep", repo, "--rubric", "security", "--cache-dir", "/tmp/cache", "--home", home, "--json"},
				wantMessage: "unknown flag: --cache-dir",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				code, out, errOut := runCLI(t, nil, tc.args...)
				if code != 2 {
					t.Fatalf("args=%v got code=%d out=%s err=%s, want exit 2", tc.args, code, out, errOut)
				}
				combined := out + "\n" + errOut
				if !strings.Contains(combined, tc.wantMessage) {
					t.Fatalf("args=%v expected %q in output, got out=%s err=%s", tc.args, tc.wantMessage, out, errOut)
				}
			})
		}
	})
}

func TestSweepPrepForceDocsClarityAndReceiptVerify(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		OrchestrationMode:     omcStrPtr("single-agent"),
		RequireTestsDocParity: omcBoolPtr(false),
		MinFreeDiskGB:         omcFloatPtr(0.0),
	}); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, repo, "src/app.go", "package src\nfunc Run() int { return 1 }\n")
	cmInitGitRepo(t, repo, "main", true)
	testutil.SetBranchPureFS(t, repo, "feat/force-dc")
	writeFixtureFile(t, repo, "src/app.go", "package src\nfunc Run() int { return 2 }\n")
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "code change")

	// --baseline rejects --force-docs-clarity-audit
	code, bOut, _ := runCLI(t, nil, "sweep-prep", "--baseline", "--force-docs-clarity-audit", "--json", repo)
	if code != 1 || !strings.Contains(bOut, "cannot combine --baseline with --force-docs-clarity-audit") {
		t.Fatalf("baseline conflict failed: code=%d out=%s", code, bOut)
	}

	// --force-docs-clarity-audit requires docs-clarity pass in sweep-prep
	code, spOut, spErr := runCLI(t, nil, "sweep-prep", repo, "--force-docs-clarity-audit", "--home", home, "--json")
	if code != 0 {
		t.Fatalf("sweep-prep failed (%d): %s %s", code, spOut, spErr)
	}
	if !strings.Contains(spOut, `"docs_clarity_audit_required": true`) || !strings.Contains(spOut, `"docs-clarity"`) {
		t.Fatalf("sweep-prep missing forced docs-clarity pass:\n%s", spOut)
	}

	// Stamp code-review + docs-clarity + triage and verify
	for _, pass := range []string{"code-review", "docs-clarity", "triage"} {
		args := []string{
			"sweep-stamp", repo,
			"--pass", pass,
			"--agent-id", "agent-" + pass,
			"--findings", "0",
			"--home", home,
			"--json",
		}
		code, sOut, sErr := runCLI(t, nil, args...)
		if code != 0 {
			t.Fatalf("sweep-stamp(%s) failed (%d): %s %s", pass, code, sOut, sErr)
		}
	}
	code, vOut, vErr := runCLI(t, nil, "sweep-verify", repo, "--home", home, "--json")
	if code != 0 || !strings.Contains(vOut, `"ok": true`) {
		t.Fatalf("sweep-verify failed (%d): out=%s err=%s", code, vOut, vErr)
	}
}

func TestAuditCLI_GlobalAndExcludedModesAndDocsClarityMatrix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)

	// 1. Excluded mode returns ok=true exit 0 for prep/status/clear and exit 1 for stamp
	homeExcl, exclRepo := cmSetupUserConfigWithExcludedRepo(t, tmp, "excl_audit", nil)
	for _, args := range [][]string{
		{"audit", "prep", exclRepo, "--rubric", "security", "--home", homeExcl, "--json"},
		{"audit", "status", exclRepo, "--home", homeExcl, "--json"},
		{"audit", "clear", exclRepo, "--all", "--home", homeExcl, "--json"},
	} {
		code, out, errOut := runCLI(t, nil, args...)
		if code != 0 || !strings.Contains(out, `"mode": "excluded"`) {
			t.Errorf("excluded %v: code=%d out=%s err=%s", args, code, out, errOut)
		}
	}
	code, stOut, _ := runCLI(t, nil, "audit", "stamp", exclRepo, "--rubric", "security", "--lane", "lane-01", "--branch", "feat/x", "--severity-tally", "0/0/0/0", "--home", homeExcl, "--json")
	if code != 1 {
		t.Errorf("excluded audit stamp expected exit 1, got %d out=%s", code, stOut)
	}

	// 2. Global mode (--home, no .maldrek.toml) stays zero-footprint
	globalHome := filepath.Join(tmp, "global_home")
	if err := os.MkdirAll(globalHome, 0o755); err != nil {
		t.Fatal(err)
	}
	globalRepo := filepath.Join(tmp, "global_repo")
	writeFixtureFile(t, globalRepo, "README.md", "# Global Demo\n")
	cmInitGitRepo(t, globalRepo, "main", true)
	testutil.SetBranchPureFS(t, globalRepo, "feat/global-audit")
	writeFixtureFile(t, globalRepo, "README.md", "# Global Demo\nUpdated.\n")
	runGitFixture(t, globalRepo, "add", "-A")
	runGitFixture(t, globalRepo, "commit", "-m", "update readme")

	code, gOut, gErr := runCLI(t, nil, "audit", "prep", globalRepo, "--rubric", "docs-clarity", "--home", globalHome, "--json")
	if code != 0 || !strings.Contains(gOut, `"mode": "global"`) {
		t.Fatalf("global audit prep failed (%d): %s %s", code, gOut, gErr)
	}
	if _, err := os.Stat(filepath.Join(globalRepo, config.ConfigFilename)); !os.IsNotExist(err) {
		t.Errorf("global audit prep created .maldrek.toml in repo")
	}

	// 3. Config matrix for bar.docs_clarity_audit_mode across light/standard/strict + orchestration_mode
	for _, prof := range []string{"light", "standard", "strict"} {
		for _, orch := range []string{"single-agent", "auto", "subagents"} {
			pRepo := filepath.Join(tmp, "dc_"+prof+"_"+strings.ReplaceAll(orch, "-", "_"))
			if _, err := installer.InitRepo(ctx, pRepo, installer.InitOptions{
				Profile:               omcStrPtr(prof),
				OrchestrationMode:     omcStrPtr(orch),
				RequireTestsDocParity: omcBoolPtr(false),
				MinFreeDiskGB:         omcFloatPtr(0.0),
			}); err != nil {
				t.Fatalf("InitRepo(%s/%s): %v", prof, orch, err)
			}
			writeFixtureFile(t, pRepo, config.LocalConfigFilename, "[maldrek.bar]\ndocs_clarity_audit_mode = \"always\"\n")
			pCfg := cmRunConfigJSON(t, prof+"/"+orch, pRepo, globalHome)
			if pCfg.Config.Bar.EffectiveDocsClarityAuditMode() != "always" {
				t.Errorf("%s/%s: expected docs_clarity_audit_mode=always, got %q", prof, orch, pCfg.Config.Bar.EffectiveDocsClarityAuditMode())
			}
		}
	}
}

func TestAuditCLI_CustomRubricRoundTripAndGlobalSubdir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := makeTempDirResolved(t)

	// 1. Custom rubric round-trip: prep -> copy-pasted stamp/status/clear using returned rubric_key (T-1)
	projHome := filepath.Join(tmp, "proj_home")
	projRepo := filepath.Join(tmp, "proj_repo")
	if err := os.MkdirAll(projHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, projRepo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		OrchestrationMode:     omcStrPtr("single-agent"),
		RequireTestsDocParity: omcBoolPtr(false),
		MinFreeDiskGB:         omcFloatPtr(0.0),
	}); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, projRepo, "docs/custom.md", "# Custom Rubric\nVerify clarity.\n")
	writeFixtureFile(t, projRepo, "pkg/item.go", "package pkg\nfunc Item() int { return 1 }\n")
	cmInitGitRepo(t, projRepo, "main", true)
	testutil.SetBranchPureFS(t, projRepo, "feat/custom-rubric")
	writeFixtureFile(t, projRepo, "pkg/item.go", "package pkg\nfunc Item() int { return 2 }\n")
	runGitFixture(t, projRepo, "add", "-A")
	runGitFixture(t, projRepo, "commit", "-m", "update item")

	code, prepOut, prepErr := runCLI(t, nil, "audit", "prep", projRepo, "--rubric", "docs/custom.md", "--home", projHome, "--json")
	if code != 0 {
		t.Fatalf("custom rubric prep failed (%d): %s %s", code, prepOut, prepErr)
	}
	var customPrep struct {
		RubricKey string `json:"rubric_key"`
		Lanes     []struct {
			LaneID string `json:"lane_id"`
		} `json:"lanes"`
	}
	if err := json.Unmarshal([]byte(prepOut), &customPrep); err != nil {
		t.Fatalf("invalid custom prep JSON: %v", err)
	}
	if customPrep.RubricKey == "" || len(customPrep.Lanes) == 0 {
		t.Fatalf("unexpected customPrep: %+v", customPrep)
	}

	code, stOut, stErr := runCLI(t, nil, "audit", "stamp", projRepo, "--rubric", customPrep.RubricKey, "--lane", customPrep.Lanes[0].LaneID, "--agent-id", "a1", "--findings", "0", "--home", projHome, "--json")
	if code != 0 {
		t.Fatalf("custom rubric stamp with rubric_key failed (%d): %s %s", code, stOut, stErr)
	}
	code, statusOut, statusErr := runCLI(t, nil, "audit", "status", projRepo, "--rubric", customPrep.RubricKey, "--home", projHome, "--json")
	if code != 0 || !strings.Contains(statusOut, `"all_converged": true`) || !strings.Contains(statusOut, customPrep.RubricKey) {
		t.Fatalf("custom rubric status with rubric_key failed (%d): %s %s", code, statusOut, statusErr)
	}
	code, clrOut, clrErr := runCLI(t, nil, "audit", "clear", projRepo, "--rubric", customPrep.RubricKey, "--home", projHome, "--json")
	if code != 0 || !strings.Contains(clrOut, `"removed_count": 1`) {
		t.Fatalf("custom rubric clear with rubric_key failed (%d): %s %s", code, clrOut, clrErr)
	}

	// 2. Global Mode subdirectory normalization across prep -> status -> stamp -> clear (T-2)
	globalHome := filepath.Join(tmp, "global_sub_home")
	if err := os.MkdirAll(globalHome, 0o755); err != nil {
		t.Fatal(err)
	}
	globalRepo := filepath.Join(tmp, "global_sub_repo")
	writeFixtureFile(t, globalRepo, "README.md", "# Root\nInitial.\n")
	writeFixtureFile(t, globalRepo, "sub/pkg/a.go", "package pkg\nfunc A() {}\n")
	cmInitGitRepo(t, globalRepo, "main", true)
	testutil.SetBranchPureFS(t, globalRepo, "feat/global-subdir")
	writeFixtureFile(t, globalRepo, "README.md", "# Root\nUpdated.\n")
	writeFixtureFile(t, globalRepo, "sub/pkg/a.go", "package pkg\nfunc A2() {}\n")
	runGitFixture(t, globalRepo, "add", "-A")
	runGitFixture(t, globalRepo, "commit", "-m", "update root and sub")

	subdir := filepath.Join(globalRepo, "sub")
	code, gPrepOut, gPrepErr := runCLI(t, nil, "audit", "prep", subdir, "--rubric", "security", "--home", globalHome, "--json")
	if code != 0 {
		t.Fatalf("global subdir prep failed (%d): %s %s", code, gPrepOut, gPrepErr)
	}
	var gPrep struct {
		Lanes []struct {
			LaneID string `json:"lane_id"`
		} `json:"lanes"`
	}
	if err := json.Unmarshal([]byte(gPrepOut), &gPrep); err != nil || len(gPrep.Lanes) == 0 {
		t.Fatalf("unexpected global subdir prep JSON (%v): %s", err, gPrepOut)
	}
	code, gStOut, gStErr := runCLI(t, nil, "audit", "status", globalRepo, "--rubric", "security", "--home", globalHome, "--json")
	if code != 0 || !strings.Contains(gStOut, `"rubric_key": "security"`) {
		t.Fatalf("global root status missed subdir session (%d): %s %s", code, gStOut, gStErr)
	}
	code, gStampOut, gStampErr := runCLI(t, nil, "audit", "stamp", globalRepo, "--rubric", "security", "--lane", gPrep.Lanes[0].LaneID, "--agent-id", "a1", "--findings", "0", "--severity-tally", "0/0/0/0", "--home", globalHome, "--json")
	if code != 0 {
		t.Fatalf("global root stamp failed (%d): %s %s", code, gStampOut, gStampErr)
	}
	code, gClrOut, gClrErr := runCLI(t, nil, "audit", "clear", subdir, "--rubric", "security", "--home", globalHome, "--json")
	if code != 0 || !strings.Contains(gClrOut, `"removed_count": 1`) {
		t.Fatalf("global subdir clear failed (%d): %s %s", code, gClrOut, gClrErr)
	}

	// 3. docs-clarity --baseline excludes Go source code (T-3)
	dcBundle := filepath.Join(tmp, "dc-baseline-bundle.md")
	code, dcOut, dcErr := runCLI(t, nil, "audit", "prep", projRepo, "--rubric", "docs-clarity", "--baseline", "--out", dcBundle, "--home", projHome, "--json")
	if code != 0 {
		t.Fatalf("docs-clarity --baseline failed (%d): %s %s", code, dcOut, dcErr)
	}
	dcBytes, err := os.ReadFile(dcBundle)
	if err != nil {
		t.Fatalf("read dc-baseline bundle: %v", err)
	}
	if strings.Contains(string(dcBytes), "pkg/item.go") || strings.Contains(string(dcBytes), "func Item()") {
		t.Fatalf("docs-clarity --baseline leaked Go code:\n%s", string(dcBytes))
	}

	// 4. Detached HEAD fails without --branch and succeeds with --branch (T-5)
	runGitFixture(t, projRepo, "checkout", "--detach", "HEAD")
	code, dhOut, _ := runCLI(t, nil, "audit", "prep", projRepo, "--rubric", "docs-clarity", "--baseline", "--home", projHome, "--json")
	if code != 1 || !strings.Contains(dhOut, "detached HEAD detected; pass --branch <name> to specify a branch explicitly") {
		t.Fatalf("detached HEAD prep expected exit 1 with message, got %d out=%s", code, dhOut)
	}
	code, dhOKOut, dhOKErr := runCLI(t, nil, "audit", "prep", projRepo, "--rubric", "docs-clarity", "--baseline", "--branch", "feat/detached-ok", "--home", projHome, "--json")
	if code != 0 || !strings.Contains(dhOKOut, `"branch": "feat/detached-ok"`) {
		t.Fatalf("detached HEAD prep with --branch failed (%d): %s %s", code, dhOKOut, dhOKErr)
	}
}

func TestAuditCLI_HermeticEnvContextTokensAndTildeRubricOut(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := makeTempDirResolved(t)
	envHome := filepath.Join(tmp, "audit-env-home-sentinel")
	env := isolatedCLIEnv(t, envHome)
	env["MALDREK_CONTEXT_TOKENS"] = "120000"

	repo := filepath.Join(tmp, "repo")
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               omcStrPtr("standard"),
		OrchestrationMode:     omcStrPtr("single-agent"),
		RequireTestsDocParity: omcBoolPtr(false),
		MinFreeDiskGB:         omcFloatPtr(0.0),
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	writeFixtureFile(t, repo, "pkg/item.go", "package pkg\nfunc Item() int { return 1 }\n")
	cmInitGitRepo(t, repo, "main", true)
	testutil.SetBranchPureFS(t, repo, "feat/audit-env")
	writeFixtureFile(t, repo, "pkg/item.go", "package pkg\nfunc Item() int { return 2 }\n")
	runGitFixture(t, repo, "add", "-A")
	runGitFixture(t, repo, "commit", "-m", "update item")

	// Write custom rubric under injected envHome and reference via tilde paths without --home.
	rubricPath := filepath.Join(envHome, "custom-rubric.md")
	if err := os.WriteFile(rubricPath, []byte("# Custom Env Rubric\n\nCheck item behavior.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, prepOut, prepErr := runCLIWithEnv(t, nil, env, "audit", "prep", repo, "--rubric", "~/custom-rubric.md", "--base", "main", "--out", "~/audit-bundle.md", "--json")
	if code != 0 {
		t.Fatalf("audit prep with injected env exit=%d out=%s err=%s", code, prepOut, prepErr)
	}
	var prep struct {
		OK            bool   `json:"ok"`
		ContextTokens int    `json:"context_tokens"`
		BundlePath    string `json:"bundle_path"`
		SessionPath   string `json:"session_path"`
	}
	if err := json.Unmarshal([]byte(prepOut), &prep); err != nil {
		t.Fatalf("invalid audit prep JSON: %v\n%s", err, prepOut)
	}
	if !prep.OK {
		t.Fatalf("expected ok=true, got %+v", prep)
	}
	if prep.ContextTokens != 120000 {
		t.Errorf("context_tokens = %d, want 120000 from injected MALDREK_CONTEXT_TOKENS", prep.ContextTokens)
	}
	bundlePath := filepath.Join(envHome, "audit-bundle.md")
	bundleBytes, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("expected bundle written at %s: %v", bundlePath, err)
	}
	if !strings.Contains(string(bundleBytes), "Custom Env Rubric") {
		t.Errorf("expected custom rubric content in bundle:\n%s", string(bundleBytes))
	}
	if prep.SessionPath != "" && !strings.HasPrefix(prep.SessionPath, envHome) {
		t.Errorf("expected session_path under envHome %q, got %q", envHome, prep.SessionPath)
	}
	stateDir, err := config.ExternalStateDir(repo, config.ResolveOptions{Env: env})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	if !strings.HasPrefix(stateDir, envHome) {
		t.Fatalf("expected stateDir under envHome %q, got %q", envHome, stateDir)
	}
}
