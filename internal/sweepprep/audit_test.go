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
