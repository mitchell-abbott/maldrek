package sweepreceipt

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestAuditSessionStatechartAndCarryForward(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	rc := &config.ResolvedConfig{Config: cfg}
	resolveOpts := config.ResolveOptions{HomeDir: home}
	branch := "feat/audit-state"

	// ABSENT -> BuildAuditStatus returns empty sessions, AllConverged=true.
	stAbsent, err := BuildAuditStatus(ctx, repo, branch, "", resolveOpts)
	if err != nil {
		t.Fatalf("BuildAuditStatus(absent): %v", err)
	}
	if !stAbsent.OK || !stAbsent.AllConverged || len(stAbsent.Sessions) != 0 {
		t.Fatalf("absent status = %+v, want OK=true AllConverged=true len=0", stAbsent)
	}

	// ABSENT -> StampAuditLane fails closed directing audit prep.
	if _, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "spec-conformance",
		LaneID:      "lane-1",
		AgentID:     "aud-1",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierFlagship,
		Effort:      config.EffortHigh,
		Findings:    0,
		HomeDir:     home,
	}); err == nil || !strings.Contains(err.Error(), "audit prep") {
		t.Fatalf("StampAuditLane(absent) err = %v, want audit prep guidance", err)
	}

	// Upsert Round 1 with two lanes.
	h1 := ComputeAuditLaneHash(map[string]string{"a.go": "hash-a1"}, "rubric-v1", "spec-v1")
	h2 := ComputeAuditLaneHash(map[string]string{"b.go": "hash-b1"}, "rubric-v1", "spec-v1")
	s1, sPath, err := UpsertAuditSession(ctx, repo, resolveOpts, AuditSession{
		Branch:       branch,
		Rubric:       "spec-conformance",
		RubricKey:    AuditRubricKey("spec-conformance"),
		RubricSHA256: "rubric-v1",
		SpecSHA256:   "spec-v1",
		ScopeMode:    "diff",
		Lanes: []AuditLaneRecord{
			{LaneID: "lane-1", Files: []string{"a.go"}, LaneHash: h1},
			{LaneID: "lane-2", Files: []string{"b.go"}, LaneHash: h2},
		},
	})
	if err != nil {
		t.Fatalf("UpsertAuditSession(r1): %v", err)
	}
	if s1.Round != 1 || s1.Converged {
		t.Fatalf("round1 = (round=%d converged=%v), want (1, false)", s1.Round, s1.Converged)
	}
	if _, err := os.Stat(sPath); err != nil {
		t.Fatalf("expected session file at %s: %v", sPath, err)
	}

	// Stamp lane-1 clean and lane-2 with findings.
	if _, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "spec-conformance",
		LaneID:      "lane-1",
		AgentID:     "aud-1",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierFlagship,
		Effort:      config.EffortHigh,
		Findings:    0,
		HomeDir:     home,
	}); err != nil {
		t.Fatalf("StampAuditLane(lane-1 clean): %v", err)
	}
	testSecret := "ghp" + "_" + "1234567890" + "abcdefghij" + "1234567890" + "abcdef"
	res2, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "spec-conformance",
		LaneID:      "lane-2",
		AgentID:     "aud-2",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierFlagship,
		Effort:      config.EffortHigh,
		Findings:    2,
		Summary:     "leak key=" + testSecret,
		HomeDir:     home,
	})
	if err != nil {
		t.Fatalf("StampAuditLane(lane-2 findings): %v", err)
	}
	if res2.Converged || res2.LaneStatus != AuditLaneStatusFindings || res2.FindingsLanes != 1 {
		t.Fatalf("lane-2 stamp result = %+v, want findings & not converged", res2)
	}

	// Verify secret redaction in persisted summary.
	loaded, _, found, err := LoadAuditSession(repo, branch, "spec-conformance", resolveOpts)
	if err != nil || !found {
		t.Fatalf("LoadAuditSession: found=%v err=%v", found, err)
	}
	if strings.Contains(loaded.Lanes[1].Summary, testSecret) {
		t.Fatalf("summary leaked raw secret token: %q", loaded.Lanes[1].Summary)
	}

	// Re-prep with IDENTICAL hashes keeps round=1 and carries forward lane-1 only.
	sSame, _, err := UpsertAuditSession(ctx, repo, resolveOpts, AuditSession{
		Branch:       branch,
		Rubric:       "spec-conformance",
		RubricKey:    "spec-conformance",
		RubricSHA256: "rubric-v1",
		SpecSHA256:   "spec-v1",
		ScopeMode:    "diff",
		Lanes: []AuditLaneRecord{
			{LaneID: "lane-1", Files: []string{"a.go"}, LaneHash: h1},
			{LaneID: "lane-2", Files: []string{"b.go"}, LaneHash: h2},
		},
	})
	if err != nil {
		t.Fatalf("UpsertAuditSession(same): %v", err)
	}
	if sSame.Round != 1 {
		t.Fatalf("unchanged re-prep incremented round to %d, want 1", sSame.Round)
	}
	if sSame.Lanes[0].Status != AuditLaneStatusCarriedForward || sSame.Lanes[1].Status != AuditLaneStatusPending {
		t.Fatalf("statuses = [%s, %s], want [carried_forward, pending]", sSame.Lanes[0].Status, sSame.Lanes[1].Status)
	}

	// Re-prep Round 2 with lane-index shift: new lane-1 inserted, old lane-1 (h1) shifted to lane-2, b.go fixed (h2b).
	hNew := ComputeAuditLaneHash(map[string]string{"0.go": "hash-0"}, "rubric-v1", "spec-v1")
	h2b := ComputeAuditLaneHash(map[string]string{"b.go": "hash-b2"}, "rubric-v1", "spec-v1")
	s2, _, err := UpsertAuditSession(ctx, repo, resolveOpts, AuditSession{
		Branch:       branch,
		Rubric:       "spec-conformance",
		RubricKey:    "spec-conformance",
		RubricSHA256: "rubric-v1",
		SpecSHA256:   "spec-v1",
		ScopeMode:    "diff",
		Lanes: []AuditLaneRecord{
			{LaneID: "lane-1", Files: []string{"0.go"}, LaneHash: hNew},
			{LaneID: "lane-2", Files: []string{"a.go"}, LaneHash: h1},
			{LaneID: "lane-3", Files: []string{"b.go"}, LaneHash: h2b},
		},
	})
	if err != nil {
		t.Fatalf("UpsertAuditSession(r2): %v", err)
	}
	if s2.Round != 2 {
		t.Fatalf("changed re-prep round = %d, want 2", s2.Round)
	}
	if s2.Lanes[1].Status != AuditLaneStatusCarriedForward || s2.Lanes[1].CarriedFromRound != 1 || s2.Lanes[1].CarriedFromLane != "lane-1" {
		t.Fatalf("shifted lane-2 = %+v, want carried_forward from round 1 lane-1", s2.Lanes[1])
	}
	if s2.Lanes[0].Status != AuditLaneStatusPending || s2.Lanes[2].Status != AuditLaneStatusPending {
		t.Fatalf("new/modified lanes should be pending, got [%s, %s]", s2.Lanes[0].Status, s2.Lanes[2].Status)
	}

	// Stamp remaining two lanes clean -> CONVERGED.
	for _, id := range []string{"lane-1", "lane-3"} {
		res, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
			Branch:      branch,
			Rubric:      "spec-conformance",
			LaneID:      id,
			AgentID:     "aud-r2",
			LoadedSkill: "maldrek-tailored-auditor",
			ModelTier:   config.ModelTierFlagship,
			Effort:      config.EffortHigh,
			Findings:    0,
			HomeDir:     home,
		})
		if err != nil {
			t.Fatalf("StampAuditLane(%s): %v", id, err)
		}
		if id == "lane-3" && !res.Converged {
			t.Fatalf("expected Converged=true after last clean stamp, got %+v", res)
		}
	}

	// Concurrent rubric on same branch is completely isolated.
	hSec := ComputeAuditLaneHash(map[string]string{"sec.go": "hash-s1"}, "rubric-sec", "")
	if _, _, err := UpsertAuditSession(ctx, repo, resolveOpts, AuditSession{
		Branch:       branch,
		Rubric:       "security",
		RubricKey:    "security",
		RubricSHA256: "rubric-sec",
		ScopeMode:    "diff",
		Lanes:        []AuditLaneRecord{{LaneID: "lane-1", Files: []string{"sec.go"}, LaneHash: hSec}},
	}); err != nil {
		t.Fatalf("UpsertAuditSession(security): %v", err)
	}
	list, _, err := ListBranchAuditSessions(repo, branch, resolveOpts)
	if err != nil {
		t.Fatalf("ListBranchAuditSessions: %v", err)
	}
	if len(list) != 2 || list[0].RubricKey != "security" || list[1].RubricKey != "spec-conformance" {
		t.Fatalf("ListBranchAuditSessions got %d items: %+v", len(list), list)
	}

	// Security rubric requires --severity-tally when independent_triage=true.
	if _, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "security",
		LaneID:      "lane-1",
		AgentID:     "aud-sec",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierFlagship,
		Effort:      config.EffortHigh,
		Findings:    0,
		HomeDir:     home,
	}); err == nil || !strings.Contains(err.Error(), "severity-tally") {
		t.Fatalf("expected security severity-tally error, got %v", err)
	}

	// Clear single rubric dry-run vs real clear.
	dryRes, err := ClearAuditSessions(ctx, repo, AuditClearOptions{
		Branch:  branch,
		Rubric:  "security",
		DryRun:  true,
		Mode:    config.ModeProject,
		HomeDir: home,
	})
	if err != nil || dryRes.RemovedCount != 1 {
		t.Fatalf("ClearAuditSessions(dry-run) = (%+v, %v), want RemovedCount=1", dryRes, err)
	}
	clrRes, err := ClearAuditSessions(ctx, repo, AuditClearOptions{
		Branch:  branch,
		Rubric:  "security",
		Mode:    config.ModeProject,
		HomeDir: home,
	})
	if err != nil || clrRes.RemovedCount != 1 {
		t.Fatalf("ClearAuditSessions(real) = (%+v, %v), want RemovedCount=1", clrRes, err)
	}
}

func TestAuditStampFloorSpawnAndModeGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	rc := &config.ResolvedConfig{Config: cfg}
	resolveOpts := config.ResolveOptions{HomeDir: home}
	branch := "feat/audit-floor"

	h1 := ComputeAuditLaneHash(map[string]string{"doc.md": "d1"}, "r1", "")
	if _, _, err := UpsertAuditSession(ctx, repo, resolveOpts, AuditSession{
		Branch:       branch,
		Rubric:       "docs-clarity",
		RubricKey:    "docs-clarity",
		RubricSHA256: "r1",
		ScopeMode:    "docs-clarity",
		Lanes:        []AuditLaneRecord{{LaneID: "lane-1", Files: []string{"doc.md"}, LaneHash: h1}},
	}); err != nil {
		t.Fatalf("UpsertAuditSession: %v", err)
	}

	// Below auditor floor (flagship/high) fails closed under strict.
	if _, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "docs-clarity",
		LaneID:      "lane-1",
		AgentID:     "aud-low",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierStandard,
		Effort:      config.EffortMedium,
		Findings:    0,
		HomeDir:     home,
	}); err == nil || !strings.Contains(err.Error(), "below minimum floor") {
		t.Fatalf("expected auditor floor rejection, got %v", err)
	}

	// Bundled maldrek-audit skill cannot be cited as --loaded-skill.
	if _, err := StampAuditLane(ctx, repo, rc, AuditStampOptions{
		Branch:      branch,
		Rubric:      "docs-clarity",
		LaneID:      "lane-1",
		AgentID:     "aud-1",
		LoadedSkill: "maldrek-audit",
		ModelTier:   config.ModelTierFlagship,
		Effort:      config.EffortHigh,
		Findings:    0,
		HomeDir:     home,
	}); err == nil || !strings.Contains(err.Error(), "bundled workflow skill") {
		t.Fatalf("expected bundled skill rejection for maldrek-audit, got %v", err)
	}

	// User .domains.auditor override authorizes custom model/tier.
	cfgOverride, _ := config.DefaultConfigForProfile("strict")
	cfgOverride.Mode = config.ModeProject
	cfgOverride.Specialists.TierMap = map[string]config.HarnessTierMap{
		"antigravity": {
			Standard: []string{"custom-std"},
			Domains:  map[string][]string{"auditor": {"custom-std"}},
		},
	}
	if err := RecordObservedSpawn(repo, config.ModeProject, ObservedSpawnEntry{
		Timestamp:      time.Now().UTC().Format(time.RFC3339Nano),
		Domain:         "auditor",
		Model:          "custom-std",
		ResolvedTier:   config.ModelTierStandard,
		ResolvedEffort: config.EffortHigh,
		Harness:        "antigravity",
	}, resolveOpts); err != nil {
		t.Fatalf("RecordObservedSpawn: %v", err)
	}
	if _, err := StampAuditLane(ctx, repo, &config.ResolvedConfig{Config: cfgOverride}, AuditStampOptions{
		Branch:      branch,
		Rubric:      "docs-clarity",
		LaneID:      "lane-1",
		AgentID:     "aud-ovr",
		LoadedSkill: "maldrek-tailored-auditor",
		ModelTier:   config.ModelTierStandard,
		Effort:      config.EffortHigh,
		Findings:    0,
		HomeDir:     home,
		Env:         map[string]string{"MALDREK_HARNESS": "antigravity"},
	}); err != nil {
		t.Fatalf("expected .domains.auditor override to authorize stamp, got %v", err)
	}

	// ModeExcluded fails closed on StampAuditLane and succeeds no-op on ClearAuditSessions.
	exclCfg, _ := config.DefaultConfigForProfile("strict")
	exclCfg.Mode = config.ModeExcluded
	if _, err := StampAuditLane(ctx, repo, &config.ResolvedConfig{Config: exclCfg}, AuditStampOptions{
		Branch: branch, Rubric: "docs-clarity", LaneID: "lane-1", HomeDir: home,
	}); err == nil {
		t.Error("expected ModeExcluded error from StampAuditLane")
	}
	if res, err := ClearAuditSessions(ctx, repo, AuditClearOptions{
		Branch: branch, All: true, Mode: config.ModeExcluded, HomeDir: home,
	}); err != nil || !res.OK || res.Mode != config.ModeExcluded {
		t.Fatalf("ClearAuditSessions(ModeExcluded) = (%+v, %v)", res, err)
	}

	// Corrupt JSON fails closed with maldrek audit clear recovery hint.
	auditsDir, err := ResolveAuditStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}
	corruptPath, err := AuditSessionPath(auditsDir, branch, "performance")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptPath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadAuditSession(repo, branch, "performance", resolveOpts); err == nil || !strings.Contains(err.Error(), "maldrek audit clear") {
		t.Fatalf("corrupt JSON err = %v, want recovery hint", err)
	}
}

func TestPassDocsClarityHardBan3AndAlwaysMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	cfg.Bar.DocsClarityAuditMode = "always"
	writeTestFile(t, filepath.Join(repo, "README.md"), "# Demo\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "readme update")

	head := runGit(t, repo, "rev-parse", "HEAD")
	treeHash, zero, err := ComputeNonExemptTreeHash(ctx, repo, "main", head, cfg)
	if err != nil || zero {
		t.Fatalf("ComputeNonExemptTreeHash: hash=%q zero=%v err=%v", treeHash, zero, err)
	}

	// Receipt missing PassDocsClarity must fail closed when mode=always.
	reqMissing := ComputeRequiredReviewPassesForWorkflow(false, false, false, false, false, false, false, true)
	if _, err := RecordPendingReceipt(repo, "main", head, treeHash, false, reqMissing, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatalf("RecordPendingReceipt(missing): %v", err)
	}
	vresMissing, err := VerifyReceipt(ctx, repo, VerifyOptions{BaseRef: "main", HomeDir: home, Config: cfg})
	if err != nil {
		t.Fatalf("VerifyReceipt(missing): %v", err)
	}
	if vresMissing.OK || !strings.Contains(strings.Join(vresMissing.Issues, "; "), "docs-clarity") {
		t.Fatalf("expected missing docs-clarity issue under always mode, got %+v", vresMissing)
	}

	// Add PassDocsClarity and enforce Hard Ban #3 distinct triage vs docs-clarity.
	reqFull := ComputeRequiredReviewPassesForWorkflow(false, false, false, false, false, false, true, true)
	if !slices.Contains(reqFull, PassDocsClarity) {
		t.Fatalf("expected docs-clarity in reqFull, got %v", reqFull)
	}
	if _, err := RecordPendingReceipt(repo, "main", head, treeHash, false, reqFull, cfg, config.ResolveOptions{HomeDir: home}); err != nil {
		t.Fatalf("RecordPendingReceipt(full): %v", err)
	}
	for _, s := range []StampOptions{
		{BaseRef: "main", Pass: PassCodeReview, AgentID: "cr-1", LoadedSkill: "maldrek-tailored-code-review", ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, HomeDir: home, Config: cfg},
		{BaseRef: "main", Pass: PassDocsClarity, AgentID: "shared-agent", LoadedSkill: "maldrek-tailored-auditor", ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, HomeDir: home, Config: cfg},
		{BaseRef: "main", Pass: PassTriage, AgentID: "shared-agent", LoadedSkill: "maldrek-tailored-triage", ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, HomeDir: home, Config: cfg},
	} {
		if _, err := StampPass(ctx, repo, s); err != nil {
			t.Fatalf("StampPass(%s): %v", s.Pass, err)
		}
	}
	vresHB3, err := VerifyReceipt(ctx, repo, VerifyOptions{BaseRef: "main", HomeDir: home, Config: cfg})
	if err != nil {
		t.Fatalf("VerifyReceipt(HB3): %v", err)
	}
	if vresHB3.OK || !strings.Contains(strings.Join(vresHB3.Issues, "; "), "docs-clarity") {
		t.Fatalf("expected Hard Ban #3 conflict between triage and docs-clarity, got %+v", vresHB3)
	}

	// Distinct triage clears VerifyReceipt.
	if _, err := StampPass(ctx, repo, StampOptions{
		BaseRef: "main", Pass: PassTriage, AgentID: "triage-distinct", LoadedSkill: "maldrek-tailored-triage", ModelTier: config.ModelTierFlagship, Effort: config.EffortHigh, HomeDir: home, Config: cfg,
	}); err != nil {
		t.Fatalf("StampPass(triage distinct): %v", err)
	}
	vresOK, err := VerifyReceipt(ctx, repo, VerifyOptions{BaseRef: "main", HomeDir: home, Config: cfg})
	if err != nil {
		t.Fatalf("VerifyReceipt(ok): %v", err)
	}
	if !vresOK.OK {
		t.Fatalf("expected VerifyReceipt OK=true, got %+v", vresOK)
	}
}

func TestAuditGlobalModeSubdirNormalization(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "repo")
	sub := filepath.Join(root, "pkg", "sub")
	home := filepath.Join(tmp, "home")
	testutil.CloneGitRepo(t, root, "main")
	writeTestFile(t, filepath.Join(sub, "f.go"), "package sub\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-m", "init")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeGlobal
	// Verify ClearAuditSessions with ModeGlobal normalizes subdir to enclosing git root.
	res, err := ClearAuditSessions(context.Background(), sub, AuditClearOptions{
		Branch:  "main",
		All:     true,
		Mode:    config.ModeGlobal,
		HomeDir: home,
	})
	if err != nil || !res.OK || res.Mode != config.ModeGlobal {
		t.Fatalf("ClearAuditSessions(global subdir) = (%+v, %v)", res, err)
	}
	// Verify AuditRubricKey custom path produces deterministic slug + hash.
	k1 := AuditRubricKey("/tmp/My Rubric.md")
	k2 := AuditRubricKey("/tmp/My Rubric.md")
	k3 := AuditRubricKey("/other/My Rubric.md")
	if k1 != k2 || k1 == k3 || !strings.HasPrefix(k1, "my-rubric-") {
		t.Fatalf("AuditRubricKey mismatch: k1=%q k2=%q k3=%q", k1, k2, k3)
	}
}
