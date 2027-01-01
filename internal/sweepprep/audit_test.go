package sweepprep

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func validTestSpec(marker string) string {
	return "# Architect Spec\n\n" + marker + "\n\n" +
		"## Component & File Map\n- `pkg/a/a.go`\n\n" +
		"## Interface & Invariant Contracts\n- `PrepareAudit` preserves invariants.\n\n" +
		"## Statechart & Failure Modes\nStateless test fixture; fails closed on invalid rubric.\n\n" +
		"## Sibling-Sink Inventory\nNone — single-site test fixture.\n\n" +
		"## Hard-Blocker & Trust-Boundary Check\n- Pass: no hand-rolled parsers.\n\n" +
		"## Work Slices & Test Matrix\n- `Slice 1`: `TestPrepareAuditCarryForwardAndSpecV2Invalidation`.\n"
}

func TestReadRubricBoundedBuiltInsAndValidation(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()

	// All 4 built-in rubrics resolve deterministically.
	wantBuiltIns := []string{"spec-conformance", "docs-clarity", "security", "performance"}
	if got := BuiltInAuditRubrics(); !slices.Equal(got, wantBuiltIns) {
		t.Fatalf("BuiltInAuditRubrics() = %v, want %v", got, wantBuiltIns)
	}
	for _, name := range wantBuiltIns {
		rName, rKey, rText, rSHA, isBuiltIn, err := ReadRubricBounded(repo, name)
		if err != nil {
			t.Fatalf("ReadRubricBounded(%q) error: %v", name, err)
		}
		if !isBuiltIn || rName != name || rKey != name || rText == "" || len(rSHA) != 64 {
			t.Fatalf("ReadRubricBounded(%q) unexpected result: name=%q key=%q builtin=%v sha=%q len(text)=%d", name, rName, rKey, isBuiltIn, rSHA, len(rText))
		}
		if name == "docs-clarity" && !strings.Contains(rText, "Reader-First Voice") {
			t.Fatalf("docs-clarity rubric missing Reader-First Voice checklist item: %s", rText)
		}
	}

	// Empty rubric fails closed.
	if _, _, _, _, _, err := ReadRubricBounded(repo, "   "); err == nil {
		t.Fatal("expected error for empty rubric")
	}

	// Missing custom rubric fails closed.
	if _, _, _, _, _, err := ReadRubricBounded(repo, "missing-rubric.md"); err == nil {
		t.Fatal("expected error for missing rubric file")
	}

	// Oversize (> 64 KiB) custom rubric fails closed.
	oversize := filepath.Join(repo, "oversize.md")
	writeFile(t, oversize, strings.Repeat("x", MaxAuditRubricBytes+1))
	if _, _, _, _, _, err := ReadRubricBounded(repo, oversize); err == nil {
		t.Fatal("expected error for oversize rubric file")
	}

	// NUL byte binary rubric fails closed.
	nulFile := filepath.Join(repo, "binary.md")
	if err := os.WriteFile(nulFile, append([]byte("hello "), 0x00, 'w'), 0o644); err != nil {
		t.Fatalf("write binary rubric: %v", err)
	}
	if _, _, _, _, _, err := ReadRubricBounded(repo, nulFile); err == nil {
		t.Fatal("expected error for rubric containing NUL byte")
	}

	// Symlink rubric fails closed (skip on platforms without symlink privilege).
	if runtime.GOOS != "windows" {
		target := filepath.Join(repo, "real-rubric.md")
		writeFile(t, target, "# Custom Rubric\nCheck clarity.")
		link := filepath.Join(repo, "link-rubric.md")
		if err := os.Symlink(target, link); err == nil {
			if _, _, _, _, _, err := ReadRubricBounded(repo, link); err == nil {
				t.Fatal("expected error for symlink rubric file")
			}
		}
	}

	// Secret redaction happens BEFORE hashing or returning custom rubric text.
	fakeToken := "ghp" + "_" + "1234567890" + "1234567890" + "1234567890" + "123456"
	secretRubric := filepath.Join(repo, "secret-rubric.md")
	writeFile(t, secretRubric, "# Custom Rubric\nToken: "+fakeToken+"\n")
	rName, rKey, rText, rSHA, isBuiltIn, err := ReadRubricBounded(repo, secretRubric)
	if err != nil {
		t.Fatalf("ReadRubricBounded(secretRubric) unexpected error: %v", err)
	}
	if isBuiltIn || rName != "secret-rubric.md" || rKey == "" {
		t.Fatalf("unexpected metadata: name=%q key=%q builtin=%v", rName, rKey, isBuiltIn)
	}
	if strings.Contains(rText, fakeToken) {
		t.Fatalf("expected secret token to be redacted in rubric text, got: %s", rText)
	}
	if wantSHA := sha256HexString(rText); rSHA != wantSHA {
		t.Fatalf("expected rubric SHA-256 to match redacted text (%s), got %s", wantSHA, rSHA)
	}
}

func TestPrepareAuditDocsClarityStrictBlindIsolation(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()

	// Seed baseline commit on main.
	writeFile(t, filepath.Join(repo, "README.md"), "# Demo\nInitial readme.\n")
	writeFile(t, filepath.Join(repo, "internal", "app", "logic.go"), "package app\nfunc Old() {}\n")
	initGitMainAndBranch(t, repo, "initial", "feat/docs-clarity-blind")

	// Resolve config for SaveBranchSpec / StampAuditLane helpers.
	resolvedCfg, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources: %v", err)
	}

	// Save an Architect Spec so we can verify docs-clarity never includes it.
	if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, resolvedCfg.Config, "feat/docs-clarity-blind", validTestSpec("SECRET_SPEC_MARKER_XYZ"), sweepreceipt.SaveSpecOptions{
		Reason:      "v1 spec",
		AgentID:     "arch-1",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err != nil {
		t.Fatalf("SaveBranchSpec: %v", err)
	}

	// Modify BOTH a Go source file AND a user-facing doc file.
	writeFile(t, filepath.Join(repo, "internal", "app", "logic.go"), "package app\nfunc SecretImplMarkerXYZ() {}\n")
	writeFile(t, filepath.Join(repo, "README.md"), "# Demo\nA clear user-facing explanation.\n")
	writeFile(t, filepath.Join(repo, "site", "src", "content", "docs", "guides", "intro.md"), "# Intro Guide\nStep by step.\n")
	runGitTest(t, repo, "add", "--", "internal/app/logic.go", "README.md", "site/src/content/docs/guides/intro.md")
	runGitTest(t, repo, "commit", "-m", "update docs and code")

	outPath := filepath.Join(t.TempDir(), "docs-clarity.md")
	res, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		OutPath:     outPath,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit(docs-clarity) failed: %v", err)
	}
	if res.ScopeMode != "docs-clarity" {
		t.Fatalf("expected scope_mode=docs-clarity, got %q", res.ScopeMode)
	}
	if res.SpecSHA256 != "" {
		t.Fatalf("expected empty spec_sha256 for docs-clarity blind bundle, got %q", res.SpecSHA256)
	}
	if !strings.Contains(res.BundleMarkdown, "README.md") || !strings.Contains(res.BundleMarkdown, "site/src/content/docs/guides/intro.md") {
		t.Fatalf("expected user-facing docs in blind bundle, got:\n%s", res.BundleMarkdown)
	}
	for _, forbidden := range []string{"internal/app/logic.go", "SecretImplMarkerXYZ", "SECRET_SPEC_MARKER_XYZ", "diff --git"} {
		if strings.Contains(res.BundleMarkdown, forbidden) {
			t.Fatalf("blind docs-clarity bundle leaked forbidden content %q:\n%s", forbidden, res.BundleMarkdown)
		}
	}
	if !strings.Contains(res.BundleMarkdown, "--model-tier frontier --effort high") {
		t.Fatalf("expected docs-clarity blind bundle stamp command to include '--model-tier frontier --effort high', got:\n%s", res.BundleMarkdown)
	}
	if res.BundlePath == "" {
		t.Fatal("expected BundlePath to be set when OutPath is provided")
	}
}

func TestPrepareAuditCarryForwardAndSpecV2Invalidation(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()

	writeFile(t, filepath.Join(repo, "pkg", "a", "a.go"), "package a\n"+strings.Repeat("// a line\n", 40))
	writeFile(t, filepath.Join(repo, "pkg", "b", "b.go"), "package b\n"+strings.Repeat("// b line\n", 40))
	initGitMainAndBranch(t, repo, "initial", "feat/audit-carry")

	resolvedCfg, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources: %v", err)
	}

	// Save spec v1.
	if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, resolvedCfg.Config, "feat/audit-carry", validTestSpec("Initial contract v1."), sweepreceipt.SaveSpecOptions{
		Reason:      "v1",
		AgentID:     "arch-1",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err != nil {
		t.Fatalf("SaveBranchSpec v1: %v", err)
	}

	// Small max-bytes forces each package into its own deterministic lane.
	r1, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "spec-conformance",
		Baseline:    true,
		MaxBytes:    250,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit r1: %v", err)
	}
	if r1.TotalLanes < 2 {
		t.Fatalf("expected >= 2 lanes, got %d", r1.TotalLanes)
	}

	// Stamp pkg/b lane clean so its hash is recorded in CleanHashes.
	var laneB string
	for _, l := range r1.Lanes {
		if slices.Contains(l.Files, "pkg/b/b.go") {
			laneB = l.LaneID
			break
		}
	}
	if laneB == "" {
		t.Fatalf("could not find lane containing pkg/b/b.go in %+v", r1.Lanes)
	}
	if _, err := sweepreceipt.StampAuditLane(ctx, repo, resolvedCfg, sweepreceipt.AuditStampOptions{
		Branch:      "feat/audit-carry",
		Rubric:      "spec-conformance",
		RubricKey:   "spec-conformance",
		LaneID:      laneB,
		AgentID:     "auditor-1",
		LoadedSkill: "auditor",
		Findings:    0,
		HomeDir:     home,
	}); err != nil {
		t.Fatalf("StampAuditLane: %v", err)
	}

	// Add pkg/a0/a0.go to shift lane indices! pkg/b/b.go lane must stay carried_forward.
	writeFile(t, filepath.Join(repo, "pkg", "a0", "a0.go"), "package a0\n"+strings.Repeat("// new\n", 40))
	runGitTest(t, repo, "add", "--", "pkg/a0/a0.go")
	runGitTest(t, repo, "commit", "-m", "add a0 shifting lane indexes")

	r2, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "spec-conformance",
		Baseline:    true,
		MaxBytes:    250,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit r2: %v", err)
	}
	if r2.CarriedForwardLanes != 1 {
		t.Fatalf("expected 1 carried_forward lane across index shift, got %d (lanes=%+v)", r2.CarriedForwardLanes, r2.Lanes)
	}
	foundCarriedB := false
	for _, l := range r2.Lanes {
		if slices.Contains(l.Files, "pkg/b/b.go") && l.Status == sweepreceipt.AuditLaneStatusCarriedForward {
			foundCarriedB = true
		}
	}
	if !foundCarriedB {
		t.Fatalf("expected pkg/b/b.go lane to be carried_forward, got %+v", r2.Lanes)
	}

	// Saving Architect Spec v2 invalidates ALL spec-conformance lanes (0 carried_forward).
	if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, resolvedCfg.Config, "feat/audit-carry", validTestSpec("Updated contract v2."), sweepreceipt.SaveSpecOptions{
		Reason:      "v2 bump",
		AgentID:     "arch-1",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err != nil {
		t.Fatalf("SaveBranchSpec v2: %v", err)
	}
	r3, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "spec-conformance",
		Baseline:    true,
		MaxBytes:    250,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit r3: %v", err)
	}
	if r3.CarriedForwardLanes != 0 {
		t.Fatalf("expected spec v2 to invalidate all carried_forward lanes, got %d", r3.CarriedForwardLanes)
	}
	if r3.SpecSHA256 == r1.SpecSHA256 {
		t.Fatalf("expected spec_sha256 to change on spec v2 (%s)", r3.SpecSHA256)
	}
	if !strings.Contains(r3.BundleMarkdown, "--model-tier frontier --effort high") {
		t.Fatalf("expected spec-conformance audit bundle stamp command to include '--model-tier frontier --effort high', got:\n%s", r3.BundleMarkdown)
	}
	for _, rubric := range []string{"security", "performance"} {
		t.Run("stamp_command_"+rubric, func(t *testing.T) {
			bundle := RenderAuditBundle(&AuditPrepResult{
				Mode:         config.ModeProject,
				Branch:       "feat/audit-carry",
				Rubric:       rubric,
				RubricKey:    rubric,
				RubricSHA256: "abc",
				ScopeMode:    "diff",
				Round:        1,
				TotalLanes:   1,
				PendingLanes: 1,
				Lanes: []sweepreceipt.AuditLaneRecord{
					{
						LaneID:     "lane-01",
						Status:     sweepreceipt.AuditLaneStatusPending,
						Subsystems: []string{"pkg/a"},
						Files:      []string{"pkg/a/a.go"},
						LaneHash:   "deadbeef12345678",
					},
				},
			}, "# Rubric", "")
			want := "--model-tier frontier --effort high --findings 0 --severity-tally 0/0/0/0"
			if !strings.Contains(bundle, want) {
				t.Fatalf("expected %s bundle stamp command to contain %q, got:\n%s", rubric, want, bundle)
			}
		})
	}
}

func TestPrepareAuditMutualExclusionAndExcludedMode(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc main() {}\n")
	initGitMainAndBranch(t, repo, "initial", "feat/mutex")

	if _, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "security",
		BaseRef:     "main",
		Baseline:    true,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err == nil {
		t.Fatal("expected error when combining --base and --baseline")
	}
	if _, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "security",
		ScopeGlobs:  []string{"*.go"},
		Baseline:    true,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err == nil {
		t.Fatal("expected error when combining --scope and --baseline")
	}
}

func TestPrepareSweepDocsClaritySiblingBundleForceAndLightProfile(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()

	writeFile(t, filepath.Join(repo, "README.md"), "# Demo\nOld.\n")
	writeFile(t, filepath.Join(repo, "pkg", "calc.go"), "package pkg\nfunc Add(a, b int) int { return a + b }\n")
	initGitMainAndBranch(t, repo, "initial", "feat/dc-sweep")

	// Modify both a user-facing doc and a Go file.
	writeFile(t, filepath.Join(repo, "README.md"), "# Demo\nPlain English user guide.\n")
	writeFile(t, filepath.Join(repo, "pkg", "calc.go"), "package pkg\nfunc Add(a, b int) int { return a + b }\nfunc Sub(a, b int) int { return a - b }\n")
	runGitTest(t, repo, "add", "--", "README.md", "pkg/calc.go")
	runGitTest(t, repo, "commit", "-m", "update readme and calc")

	outPath := filepath.Join(t.TempDir(), "sweep_r1.md")
	rep, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		OutPath:     String(outPath),
		SkipChecks:  true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if !rep.DocsClarityAuditRequired {
		t.Fatalf("expected docs_clarity_audit_required=true, got false (triggers=%+v)", rep.DocsClarityTriggers)
	}
	if !slices.Contains(rep.RequiredReviewPasses, sweepreceipt.PassDocsClarity) {
		t.Fatalf("expected %q in required_review_passes, got %v", sweepreceipt.PassDocsClarity, rep.RequiredReviewPasses)
	}
	wantSibling := strings.TrimSuffix(*rep.BundlePath, ".md") + ".docs-clarity.md"
	if rep.DocsClarityBundlePath != wantSibling {
		t.Fatalf("DocsClarityBundlePath = %q, want %q", rep.DocsClarityBundlePath, wantSibling)
	}
	sibBytes, err := os.ReadFile(wantSibling)
	if err != nil {
		t.Fatalf("expected sibling blind bundle at %s: %v", wantSibling, err)
	}
	sibText := string(sibBytes)
	if !strings.Contains(sibText, "Plain English user guide.") {
		t.Fatalf("sibling blind bundle missing updated README content:\n%s", sibText)
	}
	if bytes.Contains(sibBytes, []byte("func Sub(")) || bytes.Contains(sibBytes, []byte("diff --git")) {
		t.Fatalf("sibling blind bundle leaked Go code or diff:\n%s", sibText)
	}
	if !strings.Contains(rep.BundleMarkdown, "## Docs Clarity Audit Trigger") {
		t.Fatalf("expected Docs Clarity Audit Trigger section in handoff bundle")
	}

	// Verify code-only diff with --force-docs-clarity-audit triggers the pass.
	_, codeRepo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(codeRepo, "pkg", "calc.go"), "package pkg\nfunc One() int { return 1 }\n")
	initGitMainAndBranch(t, codeRepo, "initial", "feat/force-dc")
	writeFile(t, filepath.Join(codeRepo, "pkg", "calc.go"), "package pkg\nfunc One() int { return 2 }\n")
	runGitTest(t, codeRepo, "add", "--", "pkg/calc.go")
	runGitTest(t, codeRepo, "commit", "-m", "code only")

	repNoForce, err := PrepareSweep(ctx, codeRepo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		SkipChecks:  true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep code-only failed: %v", err)
	}
	if repNoForce.DocsClarityAuditRequired {
		t.Fatal("did not expect docs_clarity_audit_required on code-only diff without force flag")
	}
	repForce, err := PrepareSweep(ctx, codeRepo, SweepOptions{
		HomeDir:               home,
		DiskUsageFn:           ampleDisk,
		SkipChecks:            true,
		ForceDocsClarityAudit: true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep forced failed: %v", err)
	}
	if !repForce.DocsClarityAuditRequired || !slices.Contains(repForce.RequiredReviewPasses, sweepreceipt.PassDocsClarity) {
		t.Fatalf("expected forced docs-clarity pass, got req=%v passes=%v", repForce.DocsClarityAuditRequired, repForce.RequiredReviewPasses)
	}

	// Verify light profile defaults docs_clarity_audit_mode = "off".
	lightHome, lightRepo := initProjectRepo(t, t.TempDir(), func(c *config.Config) {
		c.Profile = "light"
		c.Bar.DocsClarityAuditMode = config.ProfileDefaultsFor("light").BarDocsClarityAuditMode
	})
	writeFile(t, filepath.Join(lightRepo, "README.md"), "# Light\nOld.\n")
	initGitMainAndBranch(t, lightRepo, "initial", "feat/light-dc")
	writeFile(t, filepath.Join(lightRepo, "README.md"), "# Light\nUpdated.\n")
	runGitTest(t, lightRepo, "add", "--", "README.md")
	runGitTest(t, lightRepo, "commit", "-m", "update readme")

	repLight, err := PrepareSweep(ctx, lightRepo, SweepOptions{
		HomeDir:     lightHome,
		DiskUsageFn: ampleDisk,
		SkipChecks:  true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep light failed: %v", err)
	}
	if repLight.DocsClarityAuditEnabled || repLight.DocsClarityAuditRequired {
		t.Fatalf("expected light profile to default docs_clarity_audit_mode=off, got enabled=%v required=%v", repLight.DocsClarityAuditEnabled, repLight.DocsClarityAuditRequired)
	}
}

func TestPrepareAuditDocsClarityBaselineAndScopeCarryForward(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()

	writeFile(t, filepath.Join(repo, "README.md"), "# Demo\nREADME_CONTENT_V1.\n")
	writeFile(t, filepath.Join(repo, "site", "src", "content", "docs", "guides", "start.md"), "# Start\nSTART_CONTENT_V1.\n")
	writeFile(t, filepath.Join(repo, "internal", "app", "secret.go"), "package app\nfunc SecretCodeMarker() {}\n")
	writeFile(t, filepath.Join(repo, "docs", "internal.md"), "# Internal\nINTERNAL_DOC_MARKER.\n")
	initGitMainAndBranch(t, repo, "initial", "feat/dc-baseline")

	resolvedCfg, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources: %v", err)
	}
	if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, resolvedCfg.Config, "feat/dc-baseline", validTestSpec("SPEC_LEAK_MARKER"), sweepreceipt.SaveSpecOptions{
		Reason:      "v1",
		AgentID:     "arch-1",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err != nil {
		t.Fatalf("SaveBranchSpec: %v", err)
	}

	// --baseline must still enforce IsUserFacingDocPath and exclude Go/internal docs.
	rBase, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		Baseline:    true,
		MaxBytes:    1,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit(docs-clarity, --baseline): %v", err)
	}
	if rBase.ScopeMode != "baseline" {
		t.Fatalf("ScopeMode = %q, want baseline", rBase.ScopeMode)
	}
	if rBase.TotalLanes != 2 {
		t.Fatalf("expected 2 user-facing doc lanes, got %d (%+v)", rBase.TotalLanes, rBase.Lanes)
	}
	for _, forbidden := range []string{"internal/app/secret.go", "SecretCodeMarker", "docs/internal.md", "INTERNAL_DOC_MARKER", "SPEC_LEAK_MARKER", "diff --git"} {
		if strings.Contains(rBase.BundleMarkdown, forbidden) {
			t.Fatalf("docs-clarity --baseline leaked %q:\n%s", forbidden, rBase.BundleMarkdown)
		}
	}

	// --scope "**/*" must also exclude Go/internal docs.
	rScope, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		ScopeGlobs:  []string{"**/*"},
		MaxBytes:    1,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit(docs-clarity, --scope): %v", err)
	}
	if rScope.ScopeMode != "scope" || rScope.TotalLanes != 2 {
		t.Fatalf("unexpected docs-clarity --scope result: mode=%q lanes=%d", rScope.ScopeMode, rScope.TotalLanes)
	}
	for _, forbidden := range []string{"internal/app/secret.go", "SecretCodeMarker", "docs/internal.md", "INTERNAL_DOC_MARKER", "SPEC_LEAK_MARKER"} {
		if strings.Contains(rScope.BundleMarkdown, forbidden) {
			t.Fatalf("docs-clarity --scope leaked %q:\n%s", forbidden, rScope.BundleMarkdown)
		}
	}

	// Stamp README.md lane clean, edit start.md, re-prep Round 2 -> carried_forward lane omits doc content.
	var readmeLane string
	for _, l := range rBase.Lanes {
		if slices.Contains(l.Files, "README.md") {
			readmeLane = l.LaneID
			break
		}
	}
	if readmeLane == "" {
		t.Fatalf("could not find README.md lane in %+v", rBase.Lanes)
	}
	if _, err := sweepreceipt.StampAuditLane(ctx, repo, resolvedCfg, sweepreceipt.AuditStampOptions{
		Branch:      "feat/dc-baseline",
		Rubric:      "docs-clarity",
		RubricKey:   "docs-clarity",
		LaneID:      readmeLane,
		AgentID:     "auditor-1",
		LoadedSkill: "auditor",
		Findings:    0,
		HomeDir:     home,
	}); err != nil {
		t.Fatalf("StampAuditLane: %v", err)
	}
	writeFile(t, filepath.Join(repo, "site", "src", "content", "docs", "guides", "start.md"), "# Start\nSTART_CONTENT_V2.\n")
	runGitTest(t, repo, "add", "--", "site/src/content/docs/guides/start.md")
	runGitTest(t, repo, "commit", "-m", "update start guide")

	r2, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		Baseline:    true,
		MaxBytes:    1,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit r2: %v", err)
	}
	if r2.CarriedForwardLanes != 1 || r2.PendingLanes != 1 {
		t.Fatalf("expected 1 carried_forward and 1 pending, got carried=%d pending=%d", r2.CarriedForwardLanes, r2.PendingLanes)
	}
	if strings.Contains(r2.BundleMarkdown, "README_CONTENT_V1.") {
		t.Fatalf("expected carried_forward lane doc content to be omitted in Round 2 bundle:\n%s", r2.BundleMarkdown)
	}
	if !strings.Contains(r2.BundleMarkdown, "carried_forward") || !strings.Contains(r2.BundleMarkdown, "START_CONTENT_V2.") {
		t.Fatalf("expected carried_forward row and pending lane doc content in Round 2 bundle:\n%s", r2.BundleMarkdown)
	}
	for _, forbidden := range []string{"**Base:**", "**HEAD:**", "**Spec SHA-256:**", "SPEC_LEAK_MARKER"} {
		if strings.Contains(r2.BundleMarkdown, forbidden) {
			t.Fatalf("blind docs-clarity bundle leaked forbidden metadata %q:\n%s", forbidden, r2.BundleMarkdown)
		}
	}
}

func TestPrepareAuditDetachedHEADAndInvalidBranch(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	ctx := context.Background()

	writeFile(t, filepath.Join(repo, "README.md"), "# Detached\n")
	initGitMainAndBranch(t, repo, "initial", "feat/detached")
	runGitTest(t, repo, "checkout", "--detach", "HEAD")

	_, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		Baseline:    true,
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err == nil || !strings.Contains(err.Error(), "detached HEAD detected; pass --branch <name> to specify a branch explicitly") {
		t.Fatalf("detached HEAD err = %v, want exact detached HEAD message", err)
	}

	// Explicit valid --branch succeeds on detached HEAD.
	res, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		Baseline:    true,
		Branch:      "feat/explicit",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	})
	if err != nil {
		t.Fatalf("PrepareAudit with explicit --branch failed: %v", err)
	}
	if res.Branch != "feat/explicit" {
		t.Fatalf("res.Branch = %q, want feat/explicit", res.Branch)
	}

	// Invalid --branch fails validation.
	if _, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "docs-clarity",
		Baseline:    true,
		Branch:      "../bad",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err == nil {
		t.Fatal("expected error for invalid --branch")
	}
}

func TestAuditPathContainmentAndGitMetadataRejection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()

	writeFile(t, filepath.Join(root, "README.md"), "SAFE_DOC_CONTENT")
	writeFile(t, filepath.Join(root, ".git", "config"), "GIT_CONFIG_SECRET")
	writeFile(t, filepath.Join(root, "sub", ".git", "HEAD"), "SUB_GIT_HEAD_SECRET")
	writeFile(t, filepath.Join(outside, "escape.md"), "OUTSIDE_SECRET")

	rejected := []string{
		"",
		"../escape.md",
		"/etc/passwd",
		`C:\Windows\win.ini`,
		".git/config",
		".GIT/config",
		`sub\.git\HEAD`,
		"sub/.git",
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(outside, "escape.md"), filepath.Join(root, "leaf-link.md")); err == nil {
			rejected = append(rejected, "leaf-link.md")
		}
		if err := os.Symlink(outside, filepath.Join(root, "parent-link")); err == nil {
			rejected = append(rejected, "parent-link/escape.md")
		}
	}

	for _, rel := range rejected {
		if content, ok := readSafeAuditFile(root, rel); ok {
			t.Errorf("readSafeAuditFile(%q) succeeded with %q, want reject", rel, content)
		}
	}

	content, ok := readSafeAuditFile(root, "README.md")
	if !ok || content != "SAFE_DOC_CONTENT" {
		t.Fatalf("readSafeAuditFile(README.md) = (%q, %v), want (SAFE_DOC_CONTENT, true)", content, ok)
	}

	bundle := RenderDocsClarityBlindBundle(root, append([]string{"README.md"}, rejected...), "# Rubric")
	if !strings.Contains(bundle, "SAFE_DOC_CONTENT") {
		t.Fatalf("expected README.md in blind bundle:\n%s", bundle)
	}
	for _, forbidden := range []string{"GIT_CONFIG_SECRET", "SUB_GIT_HEAD_SECRET", "OUTSIDE_SECRET", "/etc/passwd", ".git/config", `sub\.git\HEAD`, "win.ini"} {
		if strings.Contains(bundle, forbidden) {
			t.Errorf("RenderDocsClarityBlindBundle leaked %q:\n%s", forbidden, bundle)
		}
	}
}
