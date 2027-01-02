package sweepprep

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/findings"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/simplify"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func ampleDisk(_ string) (float64, error) {
	return 100.0, nil
}

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return testutil.RunGitWithEnv(t, dir, []string{
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Author",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}, args...)
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func initGitMainAndBranch(t *testing.T, repo, commitMsg, branch string) {
	t.Helper()
	testutil.CloneGitRepo(t, repo, "main")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", commitMsg)
	testutil.SetBranchPureFS(t, repo, branch)
}

func runPreCommitSweep(t *testing.T, repo, home, label string) *SweepPrepReport {
	t.Helper()
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:   true,
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(%s) failed: %v", label, err)
	}
	return rep
}

func initProjectRepo(t *testing.T, baseDir string, mutCfg func(*config.Config)) (home, repo string) {
	t.Helper()
	home = filepath.Join(baseDir, "home")
	repo = filepath.Join(baseDir, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}

	if mutCfg == nil {
		testutil.CloneSeededGitRepo(t, repo, "sweepprep-project-repo-v1", "main", func(seedT testing.TB, seedRepo string) {
			seedCfg, err := config.DefaultConfigForProfile("standard")
			if err != nil {
				seedT.Fatalf("default config: %v", err)
			}
			seedCfg.Bar.RequireTestsDocParity = false
			seedCfg.Hygiene.MinFreeDiskGB = 0
			seedCfg.Git.DefaultBranch = "main"
			if _, err := config.WriteConfig(seedRepo, seedCfg, false); err != nil {
				seedT.Fatalf("write config: %v", err)
			}
			if _, err := installer.SyncRepo(context.Background(), seedRepo, installer.SyncOptions{Config: seedCfg}); err != nil {
				seedT.Fatalf("sync repo: %v", err)
			}

			seedFiles := map[string]string{
				filepath.Join(seedRepo, "src", "app.py"):            "def greet() -> str:\n    return 'hello'\n",
				filepath.Join(seedRepo, "docs", "findings.md"):      "# Findings\n",
				filepath.Join(seedRepo, "docs", "nits", "style.md"): "# Style Nits\n",
			}
			for p, content := range seedFiles {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					seedT.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					seedT.Fatalf("write %s: %v", p, err)
				}
			}

			gitEnv := []string{
				"GIT_AUTHOR_NAME=Test Author",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test Author",
				"GIT_COMMITTER_EMAIL=test@example.com",
			}
			testutil.RunGitWithEnv(seedT, seedRepo, gitEnv, "add", "-A")
			testutil.RunGitWithEnv(seedT, seedRepo, gitEnv, "commit", "-m", "initial commit")
		})
	} else {
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatalf("default config: %v", err)
		}
		cfg.Bar.RequireTestsDocParity = false
		cfg.Hygiene.MinFreeDiskGB = 0
		cfg.Git.DefaultBranch = "main"
		mutCfg(cfg)
		testutil.CloneGitRepo(t, repo, cfg.Git.DefaultBranch)
		if _, err := config.WriteConfig(repo, cfg, false); err != nil {
			t.Fatalf("write config: %v", err)
		}
		if _, err := installer.SyncRepo(context.Background(), repo, installer.SyncOptions{Config: cfg}); err != nil {
			t.Fatalf("sync repo: %v", err)
		}
		seedFiles := map[string]string{
			filepath.Join(repo, "src", "app.py"):            "def greet() -> str:\n    return 'hello'\n",
			filepath.Join(repo, "docs", "findings.md"):      "# Findings\n",
			filepath.Join(repo, "docs", "nits", "style.md"): "# Style Nits\n",
		}
		for p, content := range seedFiles {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatalf("write %s: %v", p, err)
			}
		}
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "initial commit")
	}
	testutil.SetBranchPureFS(t, repo, "feat/work")

	return home, repo
}

func installTestSkills(t *testing.T, home string) {
	t.Helper()
	skillDir := filepath.Join(home, ".claude", "skills")
	specs := [][3]string{
		{"backend-architect", "agency-backend-architect", "Backend software architecture python engineering"},
		{"code-reviewer", "agency-code-reviewer", "Code reviewer review correctness quality"},
		{"appsec-engineer", "agency-appsec-engineer", "Application security audit appsec vulnerability"},
		{"performance-benchmarker", "agency-performance-benchmarker", "Expert performance testing and optimization specialist"},
		{"git-workflow-master", "agency-git-workflow-master", "Git workflow branching commits pull request"},
		{"reality-checker", "agency-reality-checker", "Independent triage evidence verification"},
	}
	for _, s := range specs {
		p := filepath.Join(skillDir, s[0], "SKILL.md")
		writeFile(t, p, "---\nname: "+s[1]+"\ndescription: "+s[2]+"\n---\n\n# "+s[1]+"\n")
	}
}

func findCheck(list []checks.CheckResult, name string) (checks.CheckResult, bool) {
	for _, c := range list {
		if c.Name == name {
			return c, true
		}
	}
	return checks.CheckResult{}, false
}

func assertPreCommitSweepFailsCheck(t *testing.T, repo, home, checkName, desc string) *SweepPrepReport {
	t.Helper()
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:   true,
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(%s) failed: %v", desc, err)
	}
	if rep.OK {
		t.Errorf("expected OK=false for %s", desc)
	}
	if chk, ok := findCheck(rep.Checks, checkName); !ok || chk.Status != checks.StatusFail {
		t.Errorf("expected %s FAIL for %s, got %+v (found=%v)", checkName, desc, chk, ok)
	}
	return rep
}

func TestPrepareSweepProjectHappyPathAndExemptFiltering(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	installTestSkills(t, home)

	writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet_customer() -> str:\n    return 'hello world'\n")
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\n- updated\n")
	writeFile(t, filepath.Join(repo, "docs", "nits", "style.md"), "# Style Nits\n\n- nit\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "update app and exempt docs")

	outPath := filepath.Join(t.TempDir(), "nested", "handoff.md")
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		OutPath:     String(outPath),
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected OK=true, got checks: %+v", rep.Checks)
	}
	if rep.Mode != config.ModeProject {
		t.Errorf("mode = %q, want project", rep.Mode)
	}
	if rep.Branch != "feat/work" {
		t.Errorf("branch = %q, want feat/work", rep.Branch)
	}
	if rep.ZeroChangeExit {
		t.Errorf("expected ZeroChangeExit=false")
	}
	if len(rep.ReviewableFiles) != 1 || rep.ReviewableFiles[0].Path != "src/app.py" {
		t.Errorf("reviewable_files = %+v, want [src/app.py]", rep.ReviewableFiles)
	}
	if len(rep.ExemptFiles) != 2 {
		t.Errorf("exempt_files = %+v, want 2 files", rep.ExemptFiles)
	}
	if strings.Contains(rep.DiffText, "docs/findings.md") || strings.Contains(rep.DiffText, "docs/nits/style.md") {
		t.Errorf("exempt files leaked into diff_text")
	}
	if !strings.Contains(rep.BundleMarkdown, "> Do not attempt to read .git/; the complete frozen diff is provided below.") {
		t.Errorf("missing .git/ guardrail banner in bundle")
	}
	if rep.BundlePath == nil {
		t.Fatalf("expected non-nil bundle_path")
	}
	writtenBytes, err := os.ReadFile(*rep.BundlePath)
	if err != nil {
		t.Fatalf("read written bundle: %v", err)
	}
	if string(writtenBytes) != rep.BundleMarkdown {
		t.Errorf("written bundle content mismatch")
	}

	// Verify auto-extracted symbol interaction ref
	foundAutoSym := false
	for _, ref := range rep.InteractionRefs {
		if ref.Query == "greet_customer" && ref.Source == "auto-symbol" && len(ref.Matches) > 0 {
			foundAutoSym = true
		}
	}
	if !foundAutoSym {
		t.Errorf("expected auto-symbol interaction ref for greet_customer, got %+v", rep.InteractionRefs)
	}

	// Verify exact JSON payload contract (non-null arrays, nullable fields, snake_case)
	payload := rep.ToJSONPayload()
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(rawJSON, &m); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	for _, key := range []string{
		"ok", "mode", "orchestration_mode", "repo", "git_toplevel", "branch",
		"base_ref", "base_sha", "head_sha", "merge_base", "prev_sha", "dirty",
		"dirty_files", "checks", "reviewable_files", "exempt_files", "diff_stat",
		"diff_bytes", "incremental_diff_stat", "incremental_diff_bytes",
		"security_audit_enabled", "security_audit_required", "security_triggers",
		"performance_audit_enabled", "performance_audit_required", "performance_domains",
		"performance_triggers", "interaction_refs", "specialist_routing",
		"test_result", "prescreen_findings", "zero_change_exit", "bundle_path",
	} {
		if _, ok := m[key]; !ok {
			t.Errorf("missing expected JSON key %q", key)
		}
	}
	if m["prev_sha"] != nil {
		t.Errorf("expected prev_sha=null, got %v", m["prev_sha"])
	}
	if m["test_result"] != nil {
		t.Errorf("expected test_result=null, got %v", m["test_result"])
	}
	if _, ok := m["dirty_files"].([]any); !ok {
		t.Errorf("expected dirty_files JSON array, got %T", m["dirty_files"])
	}
	if _, ok := m["prescreen_findings"].([]any); !ok {
		t.Errorf("expected prescreen_findings JSON array, got %T", m["prescreen_findings"])
	}
}

func TestPrepareSweepZeroChangeExit(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\nOnly exempt change\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "exempt only change")

	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if !rep.ZeroChangeExit {
		t.Errorf("expected ZeroChangeExit=true")
	}
	if len(rep.ReviewableFiles) != 0 {
		t.Errorf("expected 0 reviewable files, got %+v", rep.ReviewableFiles)
	}
	if len(rep.ExemptFiles) != 1 || rep.ExemptFiles[0].Path != "docs/findings.md" {
		t.Errorf("expected docs/findings.md in exempt files, got %+v", rep.ExemptFiles)
	}
	if rep.DiffBytes != 0 || rep.DiffText != "" {
		t.Errorf("expected empty diff for zero-change exit")
	}
	if !strings.Contains(rep.BundleMarkdown, "_No non-exempt changes (zero-change exit)._") {
		t.Errorf("missing zero-change exit message in bundle")
	}
	if rep.SpecialistRouting != nil {
		t.Errorf("expected nil specialist_routing on zero-change exit")
	}
}

func TestPrepareSweepDirtyTreeDefaultBranchAndDetachedHead(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "untracked.txt"), "dirty\n")

	// Default diff-scoped sweep-prep fails both working_tree and branch_target on dirty main.
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if rep.OK {
		t.Errorf("expected rep.OK == false on dirty default branch")
	}
	if !rep.Dirty || len(rep.DirtyFiles) != 1 || rep.DirtyFiles[0] != "untracked.txt" {
		t.Errorf("expected dirty untracked.txt, got dirty=%v files=%v", rep.Dirty, rep.DirtyFiles)
	}
	wt, ok := findCheck(rep.Checks, "working_tree")
	if !ok || wt.Status != checks.StatusFail || !strings.Contains(wt.Detail, "--allow-dirty") {
		t.Errorf("expected working_tree FAIL with --allow-dirty hint, got %+v", wt)
	}
	bt, ok := findCheck(rep.Checks, "branch_target")
	if !ok || bt.Status != checks.StatusFail {
		t.Errorf("expected branch_target FAIL on main, got %+v", bt)
	}

	// --baseline on dirty main stays branch_target PASS and working_tree WARN.
	baseRep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep on dirty main failed: %v", err)
	}
	if !baseRep.OK {
		t.Errorf("expected baseline sweep OK on dirty main, checks=%+v", baseRep.Checks)
	}
	if bwt, ok := findCheck(baseRep.Checks, "working_tree"); !ok || bwt.Status != checks.StatusWarn {
		t.Errorf("expected baseline working_tree WARN, got %+v", bwt)
	}
	if bbt, ok := findCheck(baseRep.Checks, "branch_target"); !ok || bbt.Status != checks.StatusPass {
		t.Errorf("expected baseline branch_target PASS on main, got %+v", bbt)
	}

	// --pre-commit on dirty tree keeps working_tree PASS.
	pcRep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		PreCommit:   true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep --pre-commit on dirty tree failed: %v", err)
	}
	if pcWT, ok := findCheck(pcRep.Checks, "working_tree"); !ok || pcWT.Status != checks.StatusPass {
		t.Errorf("expected --pre-commit working_tree PASS, got %+v", pcWT)
	}

	// On a feature branch with dirty tree:
	// - default fails working_tree (FAIL)
	// - AllowDirty: true downgrades working_tree to WARN (rep.OK == true)
	// - Freeze: true + AllowDirty: true still fails closed (--freeze requires clean tree)
	testutil.SetBranchPureFS(t, repo, "feat/dirty-preview")
	repFeatDirty, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep feat dirty failed: %v", err)
	}
	if repFeatDirty.OK {
		t.Errorf("expected repFeatDirty.OK == false without AllowDirty")
	}
	if fwt, ok := findCheck(repFeatDirty.Checks, "working_tree"); !ok || fwt.Status != checks.StatusFail {
		t.Errorf("expected feature dirty working_tree FAIL, got %+v", fwt)
	}

	repAllowDirty, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		AllowDirty:  true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep AllowDirty failed: %v", err)
	}
	if !repAllowDirty.OK {
		t.Errorf("expected repAllowDirty.OK == true on feature branch with AllowDirty, checks=%+v", repAllowDirty.Checks)
	}
	if awt, ok := findCheck(repAllowDirty.Checks, "working_tree"); !ok || awt.Status != checks.StatusWarn || !strings.Contains(awt.Detail, "--allow-dirty") {
		t.Errorf("expected working_tree WARN with --allow-dirty note, got %+v", awt)
	}

	if _, freezeErr := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		AllowDirty:  true,
		Freeze:      true,
	}); freezeErr == nil || !strings.Contains(freezeErr.Error(), "--freeze requires a clean working tree") {
		t.Errorf("expected --freeze + AllowDirty on dirty tree to fail closed, got err=%v", freezeErr)
	}

	// Detached HEAD should pass branch_target.
	_ = os.Remove(filepath.Join(repo, "untracked.txt"))
	headSHA := testutil.HeadOIDPureFS(t, repo)
	runGitTest(t, repo, "checkout", "--detach", headSHA)
	repDetached, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep detached failed: %v", err)
	}
	if !repDetached.OK {
		t.Errorf("expected detached HEAD sweep OK, checks=%+v", repDetached.Checks)
	}
	bt2, ok := findCheck(repDetached.Checks, "branch_target")
	if !ok || bt2.Status != checks.StatusPass || !strings.Contains(bt2.Detail, "detached HEAD") {
		t.Errorf("expected branch_target PASS detached HEAD, got %+v", bt2)
	}
}

func TestPrepareSweepPrevSHAAndGrepValidation(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)

	writeFile(t, filepath.Join(repo, "src", "app.py"), "def first_step() -> str:\n    return 'v1'\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "checkpoint 1")
	prevSHA := testutil.HeadOIDPureFS(t, repo)

	writeFile(t, filepath.Join(repo, "src", "app.py"), "def first_step() -> str:\n    return 'v2'\n\ndef second_step() -> str:\n    return 'fix'\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "checkpoint 2")

	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:      home,
		DiskUsageFn:  ampleDisk,
		PrevSHA:      String(prevSHA),
		GrepPatterns: []string{"second_step", "no_such_needle_xyz"},
		AutoRefs:     Bool(false),
	})
	if err != nil {
		t.Fatalf("PrepareSweep with prev_sha failed: %v", err)
	}
	if rep.PrevSHA == nil || *rep.PrevSHA != prevSHA {
		t.Errorf("prev_sha = %v, want %s", rep.PrevSHA, prevSHA)
	}
	if !strings.Contains(rep.IncrementalDiffText, "second_step") {
		t.Errorf("expected second_step in incremental_diff_text")
	}
	if !strings.Contains(rep.BundleMarkdown, "## Incremental Fix Diff") {
		t.Errorf("missing Incremental Fix Diff heading")
	}
	if len(rep.InteractionRefs) != 2 {
		t.Fatalf("expected 2 grep interaction refs, got %+v", rep.InteractionRefs)
	}
	if rep.InteractionRefs[0].Query != "second_step" || len(rep.InteractionRefs[0].Matches) == 0 {
		t.Errorf("expected match for second_step, got %+v", rep.InteractionRefs[0])
	}
	if rep.InteractionRefs[1].Query != "no_such_needle_xyz" || len(rep.InteractionRefs[1].Matches) != 0 {
		t.Errorf("expected 0 matches for missing needle, got %+v", rep.InteractionRefs[1])
	}

	// Invalid refs and grep patterns rejected
	for _, badBase := range []string{"", "--option", "bad ref", "nonexistent-ref-xyz"} {
		_, err := PrepareSweep(context.Background(), repo, SweepOptions{
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
			BaseRef:     String(badBase),
		})
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) {
			t.Errorf("base=%q: expected SweepPrepError, got %v", badBase, err)
		}
	}
	for _, badGrep := range []string{"   ", "bad\x00pat", "bad\npat"} {
		_, err := PrepareSweep(context.Background(), repo, SweepOptions{
			HomeDir:      home,
			DiskUsageFn:  ampleDisk,
			GrepPatterns: []string{badGrep},
		})
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) {
			t.Errorf("grep=%q: expected SweepPrepError, got %v", badGrep, err)
		}
	}
}

func TestPrepareSweepSecretRedactionAcrossBundleAndJSON(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	// Construct a synthetic high-confidence GitHub token without embedding it as a single literal.
	fakeSecret := "ghp_" + strings.Repeat("A1b2C3d4E", 4)
	writeFile(t, filepath.Join(repo, "src", "creds.py"), "TOKEN_VALUE = '"+fakeSecret+"'\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "commit synthetic secret")

	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:      home,
		DiskUsageFn:  ampleDisk,
		GrepPatterns: []string{"TOKEN_VALUE"},
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if rep.OK {
		t.Errorf("expected OK=false when secret_scan fails")
	}
	secCheck, ok := findCheck(rep.Checks, "secret_scan")
	if !ok || secCheck.Status != checks.StatusFail {
		t.Errorf("expected secret_scan FAIL, got %+v", secCheck)
	}
	if strings.Contains(rep.BundleMarkdown, fakeSecret) {
		t.Fatalf("SECURITY FAILURE: raw secret leaked into BundleMarkdown!")
	}
	if !strings.Contains(rep.BundleMarkdown, "ghp_***REDACTED***") {
		t.Errorf("expected ghp_***REDACTED*** redaction marker in BundleMarkdown")
	}
	payloadBytes, err := json.Marshal(rep.ToJSONPayload())
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	if strings.Contains(string(payloadBytes), fakeSecret) {
		t.Fatalf("SECURITY FAILURE: raw secret leaked into JSON payload!")
	}

	// Even with --no-prescreens, bundle rendering must STILL unconditionally redact secrets!
	repNoPS, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:           home,
		DiskUsageFn:       ampleDisk,
		IncludePrescreens: Bool(false),
	})
	if err != nil {
		t.Fatalf("PrepareSweep no-prescreens failed: %v", err)
	}
	if strings.Contains(repNoPS.BundleMarkdown, fakeSecret) {
		t.Fatalf("SECURITY FAILURE: raw secret leaked into BundleMarkdown when --no-prescreens is set!")
	}

	t.Run("report_fields_redacted_while_prescreens_detect_raw_diff", func(t *testing.T) {
		home2, repo2 := initProjectRepo(t, t.TempDir(), nil)
		writeFile(t, filepath.Join(repo2, "src", "base.py"), "BASE = 1\n")
		runGitTest(t, repo2, "add", "-A")
		runGitTest(t, repo2, "commit", "-m", "base commit on branch")
		prevSHA := testutil.HeadOIDPureFS(t, repo2)

		// Embed synthetic token in both file name (for DiffStat/IncrementalDiffStat) and file body (for DiffText/IncrementalDiffText).
		incSecret := "ghp_" + strings.Repeat("Z9y8X7w6V", 4)
		secretFile := filepath.Join(repo2, "src", "leak_"+incSecret+".py")
		writeFile(t, secretFile, "API_TOKEN = '"+incSecret+"'\n")
		runGitTest(t, repo2, "add", "-A")
		runGitTest(t, repo2, "commit", "-m", "incremental commit with synthetic secret")

		repInc, err := PrepareSweep(context.Background(), repo2, SweepOptions{
			HomeDir:     home2,
			DiskUsageFn: ampleDisk,
			PrevSHA:     String(prevSHA),
		})
		if err != nil {
			t.Fatalf("PrepareSweep with PrevSHA failed: %v", err)
		}
		if repInc.OK {
			t.Errorf("expected OK=false when secret prescreen triggers on raw diff")
		}
		foundSecretFinding := false
		for _, pf := range repInc.PrescreenFindings {
			if pf.Category == "secret" {
				foundSecretFinding = true
				break
			}
		}
		if !foundSecretFinding {
			t.Fatalf("expected prescreens to detect raw secret before redaction; got findings=%+v", repInc.PrescreenFindings)
		}
		if strings.Contains(repInc.DiffText, incSecret) || !strings.Contains(repInc.DiffText, "ghp_***REDACTED***") {
			t.Fatalf("SECURITY FAILURE: repInc.DiffText must be redacted, got %q", repInc.DiffText)
		}
		if strings.Contains(repInc.DiffStat, incSecret) {
			t.Fatalf("SECURITY FAILURE: repInc.DiffStat must be redacted, got %q", repInc.DiffStat)
		}
		if strings.Contains(repInc.IncrementalDiffText, incSecret) || !strings.Contains(repInc.IncrementalDiffText, "ghp_***REDACTED***") {
			t.Fatalf("SECURITY FAILURE: repInc.IncrementalDiffText must be redacted, got %q", repInc.IncrementalDiffText)
		}
		if strings.Contains(repInc.IncrementalDiffStat, incSecret) {
			t.Fatalf("SECURITY FAILURE: repInc.IncrementalDiffStat must be redacted, got %q", repInc.IncrementalDiffStat)
		}
		if repInc.DiffBytes != len(repInc.DiffText) {
			t.Errorf("DiffBytes=%d, want len(redacted DiffText)=%d", repInc.DiffBytes, len(repInc.DiffText))
		}
		if repInc.IncrementalDiffBytes != len(repInc.IncrementalDiffText) {
			t.Errorf("IncrementalDiffBytes=%d, want len(redacted IncrementalDiffText)=%d", repInc.IncrementalDiffBytes, len(repInc.IncrementalDiffText))
		}

		// Exported RenderHandoffBundle must remain unconditionally self-redacting for direct callers.
		directMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:                "project",
			Branch:              "feat/test",
			BaseRef:             "main",
			BaseSHA:             prevSHA,
			HeadSHA:             repInc.HeadSHA,
			PrevSHA:             String(prevSHA),
			DiffStat:            "src/leak_" + incSecret + ".py | 1 +",
			DiffText:            "+TOKEN = '" + incSecret + "'\n",
			IncrementalDiffStat: "src/leak_" + incSecret + ".py | 1 +",
			IncrementalDiffText: "+TOKEN = '" + incSecret + "'\n",
		})
		if strings.Contains(directMD, incSecret) {
			t.Fatalf("SECURITY FAILURE: exported RenderHandoffBundle leaked raw secret!")
		}

		// Defense-in-depth redaction on PrescreenFindings Summary and display Location
		// across RenderHandoffBundle, RenderPreCommitBundle, and ToJSONPayload.
		line := 7
		secFinding := prescreens.PrescreenFinding{
			Category: prescreens.CategoryDedup,
			RuleID:   prescreens.DedupRuleType1Exact,
			Severity: prescreens.SeverityWarn,
			Path:     "src/added_" + incSecret + ".go",
			Line:     &line,
			Summary:  "Type-1 exact duplicate also at src/peer_" + incSecret + ".go:7-20",
			Snippet:  `tok := "` + incSecret + `"`,
		}
		handoffMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:              "project",
			Branch:            "feat/test",
			BaseRef:           "main",
			BaseSHA:           prevSHA,
			HeadSHA:           repInc.HeadSHA,
			PrescreenFindings: []prescreens.PrescreenFinding{secFinding},
		})
		if strings.Contains(handoffMD, incSecret) {
			t.Fatalf("SECURITY FAILURE: RenderHandoffBundle leaked secret in prescreen loc/summary:\n%s", handoffMD)
		}
		preCommitMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:              "project",
			Branch:            "feat/test",
			BaseRef:           "main",
			BaseSHA:           prevSHA,
			HeadSHA:           repInc.HeadSHA,
			PrescreenFindings: []prescreens.PrescreenFinding{secFinding},
		})
		if strings.Contains(preCommitMD, incSecret) {
			t.Fatalf("SECURITY FAILURE: RenderPreCommitBundle leaked secret in prescreen loc/summary:\n%s", preCommitMD)
		}
		payload := (&SweepPrepReport{
			PrescreenFindings: []prescreens.PrescreenFinding{secFinding},
		}).ToJSONPayload()
		if strings.Contains(payload.PrescreenFindings[0].Summary, incSecret) {
			t.Fatalf("SECURITY FAILURE: SweepPrepReport.ToJSONPayload leaked secret in Summary: %q", payload.PrescreenFindings[0].Summary)
		}
	})
}

func TestPrepareSweepAuditTriggersPrescreenEscalationAndToggles(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	installTestSkills(t, home)

	// 1. Neutral diff: neither security nor performance audit required
	writeFile(t, filepath.Join(repo, "src", "math_util.py"), "def add_numbers(a: int, b: int) -> int:\n    return a + b\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "neutral math util")

	cleanRep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep clean failed: %v", err)
	}
	if !cleanRep.SecurityAuditEnabled || cleanRep.SecurityAuditRequired {
		t.Errorf("unexpected security audit state: enabled=%v required=%v", cleanRep.SecurityAuditEnabled, cleanRep.SecurityAuditRequired)
	}
	if !cleanRep.PerformanceAuditEnabled || cleanRep.PerformanceAuditRequired {
		t.Errorf("unexpected perf audit state: enabled=%v required=%v", cleanRep.PerformanceAuditEnabled, cleanRep.PerformanceAuditRequired)
	}

	// 2. perf_prescreen WARN on a neutral path escalates performance_audit_required=true
	writeFile(t, filepath.Join(repo, "src", "plain_helper.py"),
		"import subprocess\n\ndef run_all(items: list[str]) -> None:\n    for item in items:\n        subprocess.check_output(['echo', item])\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add hot loop subprocess call")

	escRep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep escalated failed: %v", err)
	}
	if !escRep.PerformanceAuditRequired {
		t.Fatalf("expected perf_prescreen WARN to escalate PerformanceAuditRequired=true; checks=%+v", escRep.Checks)
	}
	foundPrescreenTrig := false
	for _, tr := range escRep.PerformanceTriggers {
		if tr.Category == "perf_prescreen" && tr.Path == "src/plain_helper.py" {
			foundPrescreenTrig = true
		}
	}
	if !foundPrescreenTrig {
		t.Errorf("expected perf_prescreen PerformanceTrigger on src/plain_helper.py, got %+v", escRep.PerformanceTriggers)
	}
	if len(escRep.PerformanceDomains) == 0 {
		t.Errorf("expected non-empty PerformanceDomains")
	}
	if !strings.Contains(escRep.BundleMarkdown, "**Audit Focus Areas:**") {
		t.Errorf("expected Audit Focus Areas checklist in bundle")
	}
	if escRep.SpecialistRouting == nil {
		t.Fatalf("expected specialist routing")
	}
	foundPerfDomain := false
	for _, d := range escRep.SpecialistRouting.Domains {
		if d.Domain == "performance-audit" && d.Matched && len(d.Matches) > 0 && d.Matches[0].Skill.Name == "agency-performance-benchmarker" {
			foundPerfDomain = true
		}
	}
	if !foundPerfDomain {
		t.Errorf("expected performance-audit domain routed to agency-performance-benchmarker, got %+v", escRep.SpecialistRouting.Domains)
	}

	// 3. Disable both bar.security_audit and bar.performance_audit in .stewardkit.toml
	cfg, err := config.Load(context.Background(), repo, config.LoadOptions{DisableLocal: true, DisableUser: true})
	if err != nil {
		t.Fatalf("load cfg: %v", err)
	}
	cfg.Bar.SecurityAuditMode = "off"
	cfg.Bar.PerformanceAuditMode = "off"
	if _, err := config.WriteConfig(repo, cfg, false); err != nil {
		t.Fatalf("write cfg: %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "disable audit toggles")

	offRep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep toggles off failed: %v", err)
	}
	if offRep.SecurityAuditEnabled || offRep.SecurityAuditRequired {
		t.Errorf("expected security audit disabled")
	}
	if offRep.PerformanceAuditEnabled || offRep.PerformanceAuditRequired {
		t.Errorf("expected performance audit disabled")
	}
	if !strings.Contains(offRep.BundleMarkdown, "**Security Audit Required:** disabled (`bar.security_audit_mode = \"off\"`)") {
		t.Errorf("missing disabled security audit banner")
	}
	if !strings.Contains(offRep.BundleMarkdown, "**Performance Audit Required:** disabled (`bar.performance_audit_mode = \"off\"`)") {
		t.Errorf("missing disabled performance audit banner")
	}

	t.Run("LP1_R1_5_symbol_modifiers_and_control_flow", func(t *testing.T) {
		buildDiff := func(path string, lines ...string) string {
			var b strings.Builder
			b.WriteString("diff --git a/" + path + " b/" + path + "\n--- /dev/null\n+++ b/" + path + "\n@@ -0,0 +1,5 @@\n")
			for _, ln := range lines {
				b.WriteByte('+')
				b.WriteString(ln)
				b.WriteByte('\n')
			}
			return b.String()
		}

		// Positive: Terraform data block, Kotlin/Scala data/case/value classes, PowerShell PascalCase Function/Filter.
		posCases := []struct {
			path string
			line string
			want string
		}{
			{"infra/main.tf", `data "aws_ami" "ubuntu" {`, "ubuntu"},
			{"src/User.kt", `data class AccountRecord(val id: Int)`, "AccountRecord"},
			{"src/Email.kt", `value class EmailAddress(val raw: String)`, "EmailAddress"},
			{"src/Event.scala", `case class AuditEvent(id: Int)`, "AuditEvent"},
			{"src/Check.ps1", `Function Invoke-ArtifactCheck {`, "Invoke-ArtifactCheck"},
			{"src/Check.ps1", `Filter Get-Items {`, "Get-Items"},
		}
		for _, tc := range posCases {
			syms := ExtractChangedSymbols(buildDiff(tc.path, tc.line), 10)
			found := false
			for _, s := range syms {
				if s == tc.want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("ExtractChangedSymbols(%q) = %v, want %q", tc.line, syms, tc.want)
			}
		}

		// Negative: control-flow/statement call sites must NOT be extracted as typed method declarations.
		negLines := []string{
			`if isHelmChartYAMLPath(norm) {`,
			`while hasPending(q) {`,
			`match parseInput(raw) {`,
			`return computeTotal(items) {`,
			`switch selectMode(cfg) {`,
		}
		for _, ln := range negLines {
			if syms := ExtractChangedSymbols(buildDiff("src/flow.go", ln), 10); len(syms) != 0 {
				t.Errorf("ExtractChangedSymbols(%q) = %v, want empty", ln, syms)
			}
		}
	})
}

func TestPrepareSweepOrchestrationModesAndNoSkills(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode       string
		wantSubstr string
	}{
		{"single-agent", "Advisory only (`orchestration_mode = single-agent`)"},
		{"subagents", "**Pause Required:** `require_specialist_skills = true`"},
		{"auto", "**Pause Required (when delegating):** `require_specialist_skills = true`"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
				cfg.OrchestrationMode = tc.mode
				cfg.RequireSpecialistSkills = true
				cfg.Specialists.TailorMissing = "off"
			})
			// No skills installed -> unmatched domains trigger mode-aware pause/advisory rendering
			writeFile(t, filepath.Join(repo, "src", "service.py"), "def process_order() -> int:\n    return 42\n")
			runGitTest(t, repo, "add", "-A")
			runGitTest(t, repo, "commit", "-m", "add service")

			rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
				HomeDir:     home,
				DiskUsageFn: ampleDisk,
			})
			if err != nil {
				t.Fatalf("PrepareSweep (%s) failed: %v", tc.mode, err)
			}
			if rep.OrchestrationMode != tc.mode {
				t.Errorf("orchestration_mode = %q, want %q", rep.OrchestrationMode, tc.mode)
			}
			if !strings.Contains(rep.BundleMarkdown, tc.wantSubstr) {
				t.Errorf("mode %s: bundle missing %q\n---\n%s", tc.mode, tc.wantSubstr, rep.BundleMarkdown)
			}

			// Verify --no-skills omits specialist routing
			repNoSk, err := PrepareSweep(context.Background(), repo, SweepOptions{
				HomeDir:       home,
				DiskUsageFn:   ampleDisk,
				IncludeSkills: Bool(false),
			})
			if err != nil {
				t.Fatalf("PrepareSweep no-skills failed: %v", err)
			}
			if repNoSk.SpecialistRouting != nil {
				t.Errorf("expected nil SpecialistRouting with IncludeSkills=false")
			}
		})
	}
}

func TestPrepareSweepGlobalAndExcludedModes(t *testing.T) {
	t.Parallel()
	// 1. Global mode in a git repo (no .stewardkit.toml)
	base := t.TempDir()
	home := filepath.Join(base, "home")
	repo := filepath.Join(base, "global_repo")
	_ = os.MkdirAll(home, 0o755)
	_ = os.MkdirAll(repo, 0o755)

	testutil.CloneGitRepo(t, repo, "main")
	writeFile(t, filepath.Join(repo, "app.py"), "x = 1\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "init")
	testutil.SetBranchPureFS(t, repo, "feat/global")
	writeFile(t, filepath.Join(repo, "app.py"), "def compute_sum(a, b):\n    return a + b\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "update app")

	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep global mode failed: %v", err)
	}
	if rep.Mode != config.ModeGlobal {
		t.Errorf("mode = %q, want global", rep.Mode)
	}
	if _, err := os.Stat(filepath.Join(repo, config.ConfigFilename)); !os.IsNotExist(err) {
		t.Errorf("global mode must stay zero-footprint (no .stewardkit.toml created)")
	}
	rs, ok := findCheck(rep.Checks, "repo_sync")
	if !ok || rs.Status != checks.StatusPass || !strings.Contains(rs.Detail, "global mode") {
		t.Errorf("expected repo_sync skipped in global mode, got %+v", rs)
	}

	// 2. Non-git folder returns SweepPrepError
	nonGit := filepath.Join(base, "non_git")
	_ = os.MkdirAll(nonGit, 0o755)
	_, err = PrepareSweep(context.Background(), nonGit, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	var spErr *SweepPrepError
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "not a git repository") {
		t.Errorf("expected not a git repository SweepPrepError, got %v", err)
	}

	// 3. Excluded mode returns SweepPrepError
	exclDir := filepath.Join(base, "excluded_repo")
	_ = os.MkdirAll(exclDir, 0o755)
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("UserConfigPath failed: %v", err)
	}
	ucOpts := config.DefaultUserConfigInitOptions()
	ucOpts.ExcludePaths = []string{exclDir}
	ucOpts.Force = true
	if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
		t.Fatalf("WriteUserConfig failed: %v", err)
	}
	_, err = PrepareSweep(context.Background(), exclDir, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "excluded") {
		t.Errorf("expected excluded SweepPrepError, got %v", err)
	}
}

func TestPrepareSweepOptInTestsAndSplitTestCmd(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hi'\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "update")

	// Guard: --test-cmd without --run-tests
	_, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		TestCmd:     String("go version"),
	})
	var spErr *SweepPrepError
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "--test-cmd requires --run-tests") {
		t.Errorf("expected --test-cmd guard error, got %v", err)
	}

	// Guard: --run-tests without configured command
	_, err = PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		RunTests:    true,
	})
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "no test command configured") {
		t.Errorf("expected missing test command error, got %v", err)
	}

	// Passing opt-in test command using `go version` (cross-platform!)
	repPass, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		RunTests:    true,
		TestCmd:     String("go version"),
	})
	if err != nil {
		t.Fatalf("PrepareSweep --run-tests pass failed: %v", err)
	}
	if !repPass.OK || repPass.TestResult == nil || !repPass.TestResult.Passed {
		t.Fatalf("expected passing test result, got ok=%v res=%+v", repPass.OK, repPass.TestResult)
	}
	if !strings.Contains(repPass.BundleMarkdown, "## Verification & Test Run") {
		t.Errorf("missing Verification & Test Run section")
	}

	// Failing opt-in test command (`go tool nonexistent_tool_xyz`)
	repFail, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		RunTests:    true,
		TestCmd:     String("go tool nonexistent_tool_xyz"),
	})
	if err != nil {
		t.Fatalf("PrepareSweep --run-tests fail returned err: %v", err)
	}
	if repFail.OK || repFail.TestResult == nil || repFail.TestResult.Passed {
		t.Errorf("expected failing test result, got ok=%v res=%+v", repFail.OK, repFail.TestResult)
	}
	tcCheck, ok := findCheck(repFail.Checks, "test_suite")
	if !ok || tcCheck.Status != checks.StatusFail {
		t.Errorf("expected test_suite FAIL check, got %+v", tcCheck)
	}

	// splitTestCmd POSIX vs Windows tests
	gotPosix, err := splitTestCmd(`pytest -k "foo bar" 'baz\qux'`, true)
	if err != nil || len(gotPosix) != 4 || gotPosix[2] != "foo bar" || gotPosix[3] != `baz\qux` {
		t.Errorf("splitTestCmd posix = %v, err = %v", gotPosix, err)
	}
	gotWin, err := splitTestCmd(`C:\Python311\python.exe -m pytest "tests\unit tests"`, false)
	if err != nil || len(gotWin) != 4 || gotWin[0] != `C:\Python311\python.exe` || gotWin[3] != `tests\unit tests` {
		t.Errorf("splitTestCmd windows = %v, err = %v", gotWin, err)
	}
	if _, err := splitTestCmd(`pytest "unclosed`, true); err == nil {
		t.Errorf("expected error for unclosed quote")
	}
}

func TestPrepareBaselineSweepMultiChunkOutAndJSON(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	installTestSkills(t, home)

	writeFile(t, filepath.Join(repo, "src", "core", "a.py"), strings.Repeat("a", 120)+"\n")
	writeFile(t, filepath.Join(repo, "src", "core", "b.py"), strings.Repeat("b", 120)+"\n")
	writeFile(t, filepath.Join(repo, "src", "core", "big.py"), strings.Repeat("x", 400)+"\n")
	writeFile(t, filepath.Join(repo, "src", "auth", "token_store.py"), "TOKEN_TTL = 60\n")
	writeFile(t, filepath.Join(repo, "src", "cache", "query_cache.py"), "import re\nPAT = re.compile(r'foo')\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add multi-subsystem files")

	outPath := filepath.Join(t.TempDir(), "baseline.md")
	rep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		MaxBytes:    Int(200),
		OutPath:     String(outPath),
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep failed: %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected OK=true, checks=%+v", rep.Checks)
	}
	if rep.MaxBytes != 200 {
		t.Errorf("max_bytes = %d, want 200", rep.MaxBytes)
	}
	if rep.ExcludedFilesCount < 2 {
		t.Errorf("expected exempt files excluded (>=2), got %d", rep.ExcludedFilesCount)
	}
	if len(rep.Chunks) < 4 {
		t.Errorf("expected multiple subsystem chunks (>=4), got %d: %+v", len(rep.Chunks), rep.Chunks)
	}

	foundOversized := false
	foundPolicy := false
	for _, ch := range rep.Chunks {
		for _, f := range ch.Files {
			if f == "src/core/big.py" && ch.Oversized && len(ch.Files) == 1 {
				foundOversized = true
			}
			if f == ".maldrek.toml" {
				foundPolicy = true
			}
			if f == "docs/findings.md" || f == "docs/nits/style.md" {
				t.Errorf("exempt file %s should not appear in baseline chunks", f)
			}
		}
	}
	if !foundOversized {
		t.Errorf("expected oversized single-file chunk for src/core/big.py")
	}
	if !foundPolicy {
		t.Errorf("expected .maldrek.toml to remain non-exempt in baseline chunks")
	}
	if !rep.SecurityAuditRequired {
		t.Errorf("expected SecurityAuditRequired=true due to src/auth/token_store.py")
	}
	if !rep.PerformanceAuditRequired {
		t.Errorf("expected PerformanceAuditRequired=true due to src/cache/query_cache.py")
	}
	if rep.BundlePath == nil {
		t.Fatalf("expected BundlePath written")
	}
	if _, err := os.Stat(*rep.BundlePath); err != nil {
		t.Fatalf("expected baseline bundle file to exist: %v", err)
	}
	if !strings.Contains(rep.BundleMarkdown, "# Baseline Whole-Repo Sweep Bundle") {
		t.Errorf("missing baseline bundle title")
	}
	if !strings.Contains(rep.BundleMarkdown, "## Chunk Dispatch Plan") {
		t.Errorf("missing Chunk Dispatch Plan section")
	}

	// Verify JSON payload contract
	payload := rep.ToJSONPayload()
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal baseline json: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(rawJSON, &m); err != nil {
		t.Fatalf("unmarshal baseline json: %v", err)
	}
	if m["baseline"] != true {
		t.Errorf("expected baseline=true in JSON")
	}
	if int(m["chunk_count"].(float64)) != len(rep.Chunks) {
		t.Errorf("chunk_count mismatch")
	}
	if _, hasTestRun := m["test_run"]; !hasTestRun {
		t.Errorf("expected test_run key in baseline JSON")
	}

	// Invalid max_bytes rejected
	_, err = PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
		MaxBytes:    Int(0),
	})
	var spErr *SweepPrepError
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "max_bytes") {
		t.Errorf("expected max_bytes SweepPrepError, got %v", err)
	}
}

func TestMarkdownRenderingSafetyAndFences(t *testing.T) {
	t.Parallel()
	// Dynamic backtick fence escaping
	contentWithTicks := "before\n````python\ncode\n````\nafter"
	fenced := mdutil.RenderFencedBlock(contentWithTicks, "diff")
	if !strings.HasPrefix(fenced, "`````diff\n") || !strings.HasSuffix(fenced, "\n`````") {
		t.Errorf("expected 5-backtick fence, got:\n%s", fenced)
	}

	// Inline code with leading/trailing backticks and control chars
	inline := renderInlineCode("`a|b`\n\u202e")
	if !strings.HasPrefix(inline, "`` ") || !strings.HasSuffix(inline, " ``") {
		t.Errorf("expected space-padded double-backtick inline code, got %q", inline)
	}
	if strings.ContainsRune(inline, '\n') || strings.ContainsRune(inline, '\u202e') {
		t.Errorf("control characters leaked into inline code: %q", inline)
	}

	// Pipe escaping with preceding backslashes
	if got := mdutil.EscapeTableCell(`a|b\|c\\|d`); got != `a\|b\\\|c\\\\\|d` {
		t.Errorf("EscapeTableCell = %q, want %q", got, `a\|b\\\|c\\\\\|d`)
	}

	// RenderHandoffBundle direct unit test with triggers & prescreens
	lineNo := 12
	rendered := RenderHandoffBundle(HandoffRenderInput{
		Mode:                     "project",
		Branch:                   "feat/test",
		BaseRef:                  "main",
		BaseSHA:                  strings.Repeat("a", 40),
		HeadSHA:                  strings.Repeat("b", 40),
		SecurityAuditEnabled:     true,
		SecurityAuditRequired:    true,
		SecurityTriggers:         []skills.SecurityTrigger{{Category: "auth_crypto", Path: "auth.go", Reasons: []string{"path matches auth"}}},
		PerformanceAuditEnabled:  true,
		PerformanceAuditRequired: true,
		PerformanceTriggers:      []skills.PerformanceTrigger{{Category: "db_query_hotpath", Path: "db.go", Reasons: []string{"SQL query"}}},
		PrescreenFindings: []prescreens.PrescreenFinding{
			{Category: "perf", RuleID: "perf-01", Severity: "WARN", Path: "db.go", Line: &lineNo, Summary: "hot loop", Snippet: "for x:"},
		},
	})
	for _, want := range []string{
		"# Frozen Review Handoff Bundle",
		"> Do not attempt to read .git/; the complete frozen diff is provided below.",
		"## Security Audit Trigger",
		"## Performance Audit Trigger",
		"**Audit Focus Areas:**",
		"## Static Pre-Screens",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered bundle missing %q", want)
		}
	}
}

func TestPrepareSweepFoldedCheckBarProtectedFiles(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.Bar.ProtectedFiles = []string{"LOCKED.txt"}
		cfg.Bar.ProtectedFilesMode = "enforce"
	})
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "initial\n")
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "initial\n")
	runGitTest(t, repo, "add", "LOCKED.txt")
	runGitTest(t, repo, "commit", "-m", "add locked file on main")
	runGitTest(t, repo, "checkout", "feat/work")
	runGitTest(t, repo, "rebase", "main")
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "modified\n")
	runGitTest(t, repo, "add", "LOCKED.txt")
	runGitTest(t, repo, "commit", "-m", "modify protected file")

	repFail, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep failed: %v", err)
	}
	if repFail.OK {
		t.Errorf("expected OK=false when protected file is modified without AllowProtected")
	}
	pc, ok := findCheck(repFail.Checks, "protected_files")
	if !ok || pc.Status != checks.StatusFail {
		t.Errorf("expected protected_files FAIL, got %+v", pc)
	}

	repAllow, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:        home,
		DiskUsageFn:    ampleDisk,
		AllowProtected: true,
	})
	if err != nil {
		t.Fatalf("PrepareSweep AllowProtected failed: %v", err)
	}
	if !repAllow.OK {
		t.Errorf("expected OK=true with AllowProtected=true, checks=%+v", repAllow.Checks)
	}
	pcAllow, ok := findCheck(repAllow.Checks, "protected_files")
	if !ok || pcAllow.Status != checks.StatusWarn {
		t.Errorf("expected protected_files WARN with AllowProtected, got %+v", pcAllow)
	}

	t.Run("folded_specialist_generated_at_standard_and_precommit", func(t *testing.T) {
		t.Parallel()
		specHome, specRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Specialists.Storage = "repo"
			cfg.Specialists.RepoDir = ".maldrek/specialists"
		})
		baseGenAt := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
		updatedGenAt := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)

		runGitTest(t, specRepo, "checkout", "main")
		writeFile(t, filepath.Join(specRepo, "go.mod"), "module example.com/sweepspec\n\ngo 1.24.0\n\nrequire github.com/spf13/cobra v1.9.1\n")
		writeFile(t, filepath.Join(specRepo, "AGENTS.md"), "# Rules\n- Run go test -race ./...\n")
		if _, err := installer.SyncRepo(context.Background(), specRepo, installer.SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		specCfg, err := config.Load(context.Background(), specRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
		if err != nil {
			t.Fatal(err)
		}
		pkt, err := skills.InspectRepoContext(context.Background(), specRepo, specCfg, skills.TailorContextOptions{})
		if err != nil {
			t.Fatal(err)
		}
		fp := pkt.Fingerprint
		makeSkill := func(ver, genAt string, edited bool) string {
			s := makeValidSweepTailoredSkill("backend", ver, fp.StackManifestHash, fp.RulesHash, genAt)
			if edited {
				s += "\n- Additional backend architecture guidance.\n"
			}
			return s
		}

		writeFile(t, filepath.Join(specRepo, ".maldrek/specialists/backend/SKILL.md"), makeSkill(fp.MaldrekVersion, baseGenAt, false))
		runGitTest(t, specRepo, "add", "-A")
		runGitTest(t, specRepo, "commit", "-m", "add repo specialist on main")
		runGitTest(t, specRepo, "checkout", "feat/work")
		runGitTest(t, specRepo, "rebase", "main")

		// 1. Uncommitted frontmatter-only generated_at bump -> --pre-commit FAILS (even with AllowProtected)
		writeFile(t, filepath.Join(specRepo, ".maldrek/specialists/backend/SKILL.md"), makeSkill(fp.MaldrekVersion, updatedGenAt, false))
		preFail, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:        specHome,
			DiskUsageFn:    ampleDisk,
			PreCommit:      true,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("pre-commit PrepareSweep failed: %v", err)
		}
		if preFail.OK {
			t.Fatalf("pre-commit expected OK=false on frontmatter-only generated_at bump, checks=%+v", preFail.Checks)
		}
		scPreFail, ok := findCheck(preFail.Checks, "specialist_generated_at")
		if !ok || scPreFail.Status != checks.StatusFail {
			t.Errorf("pre-commit expected specialist_generated_at FAIL, got %+v", scPreFail)
		}

		// 2. Commit violating frontmatter-only bump -> standard PrepareSweep FAILS
		runGitTest(t, specRepo, "add", ".maldrek/specialists/backend/SKILL.md")
		runGitTest(t, specRepo, "commit", "-m", "violating generated_at bump")
		stdFail, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:        specHome,
			DiskUsageFn:    ampleDisk,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("standard PrepareSweep failed: %v", err)
		}
		if stdFail.OK {
			t.Fatalf("standard sweep-prep expected OK=false on violating bump, checks=%+v", stdFail.Checks)
		}
		scStdFail, ok := findCheck(stdFail.Checks, "specialist_generated_at")
		if !ok || scStdFail.Status != checks.StatusFail {
			t.Errorf("standard sweep-prep expected specialist_generated_at FAIL, got %+v", scStdFail)
		}

		// 3. Compliant frontmatter-only refresh (keep base generated_at) -> PASS
		fmOnlyRefresh := strings.Replace(
			makeSkill(fp.MaldrekVersion, baseGenAt, false),
			"Repo-tailored backend specialist",
			"Repo-tailored Go backend specialist",
			1,
		)
		writeFile(t, filepath.Join(specRepo, ".maldrek/specialists/backend/SKILL.md"), fmOnlyRefresh)
		runGitTest(t, specRepo, "add", ".maldrek/specialists/backend/SKILL.md")
		runGitTest(t, specRepo, "commit", "-m", "preserve generated_at on frontmatter-only refresh")
		stdPassFM, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:       specHome,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: Bool(false),
		})
		if err != nil {
			t.Fatalf("standard compliant refresh PrepareSweep failed: %v", err)
		}
		scPassFM, ok := findCheck(stdPassFM.Checks, "specialist_generated_at")
		if !stdPassFM.OK || !ok || scPassFM.Status != checks.StatusPass {
			t.Errorf("compliant version-only refresh expected PASS, got ok=%v check=%+v all=%+v", stdPassFM.OK, scPassFM, stdPassFM.Checks)
		}

		// 4. Compliant body edit + valid RFC3339 generated_at -> pre-commit and standard both PASS
		writeFile(t, filepath.Join(specRepo, ".maldrek/specialists/backend/SKILL.md"), makeSkill(fp.MaldrekVersion, updatedGenAt, true))
		prePassBody, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:       specHome,
			DiskUsageFn:   ampleDisk,
			PreCommit:     true,
			IncludeSkills: Bool(false),
		})
		if err != nil {
			t.Fatalf("pre-commit compliant body edit failed: %v", err)
		}
		scPrePass, ok := findCheck(prePassBody.Checks, "specialist_generated_at")
		if !prePassBody.OK || !ok || scPrePass.Status != checks.StatusPass {
			t.Errorf("pre-commit compliant body edit expected PASS, got ok=%v check=%+v all=%+v", prePassBody.OK, scPrePass, prePassBody.Checks)
		}

		runGitTest(t, specRepo, "add", ".maldrek/specialists/backend/SKILL.md")
		runGitTest(t, specRepo, "commit", "-m", "compliant body edit with updated generated_at")
		stdPassBody, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:       specHome,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: Bool(false),
		})
		if err != nil {
			t.Fatalf("standard compliant body edit failed: %v", err)
		}
		scStdPass, ok := findCheck(stdPassBody.Checks, "specialist_generated_at")
		if !stdPassBody.OK || !ok || scStdPass.Status != checks.StatusPass {
			t.Errorf("standard compliant body edit expected PASS, got ok=%v check=%+v all=%+v", stdPassBody.OK, scStdPass, stdPassBody.Checks)
		}

		// 5. Combined protected_files + specialist_generated_at via shared CheckFoldedGitBarGates
		//    in both standard and --pre-commit modes, including AllowProtected non-bypass.
		writeFile(t, filepath.Join(specRepo, "docs/intent.md"), "# Intent\n\nModified protected file.\n")
		writeFile(t, filepath.Join(specRepo, ".maldrek/specialists/backend/SKILL.md"), makeSkill("1.2.3", updatedGenAt, false))
		preBoth, err := PrepareSweep(context.Background(), specRepo, SweepOptions{
			HomeDir:        specHome,
			DiskUsageFn:    ampleDisk,
			PreCommit:      true,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("pre-commit combined folded gates failed: %v", err)
		}
		pcBoth, okProt := findCheck(preBoth.Checks, "protected_files")
		scBoth, okSpec := findCheck(preBoth.Checks, "specialist_generated_at")
		if preBoth.OK || !okProt || pcBoth.Status != checks.StatusWarn || !okSpec || scBoth.Status != checks.StatusFail {
			t.Errorf("combined pre-commit folded gates mismatch: ok=%v prot=%+v spec=%+v", preBoth.OK, pcBoth, scBoth)
		}

		// 6. Monorepo subdirectory folded gates parity (clean + dirty)
		monoBase := t.TempDir()
		monoHome := filepath.Join(monoBase, "home")
		if err := os.MkdirAll(monoHome, 0o755); err != nil {
			t.Fatal(err)
		}
		monoTop := filepath.Join(monoBase, "mono")
		if err := os.MkdirAll(monoTop, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, monoTop, "main")
		monoSub := filepath.Join(monoTop, "packages", "svc")
		monoCfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		monoCfg.Bar.RequireTestsDocParity = false
		monoCfg.Bar.NoTestFiguresInDocs = false
		monoCfg.Tests.CheckDocReaders = false
		monoCfg.Specialists.Storage = "repo"
		monoCfg.Specialists.RepoDir = ".maldrek/specialists"
		if _, err := config.WriteConfig(monoSub, monoCfg, false); err != nil {
			t.Fatal(err)
		}
		if _, err := installer.SyncRepo(context.Background(), monoSub, installer.SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(monoSub, "docs/intent.md"), "# Intent\n")
		writeFile(t, filepath.Join(monoSub, ".maldrek/specialists/backend/SKILL.md"), makeSkill(fp.MaldrekVersion, baseGenAt, false))
		runGitTest(t, monoTop, "add", ".")
		runGitTest(t, monoTop, "commit", "-m", "init mono svc")
		testutil.SetBranchPureFS(t, monoTop, "feat/mono-folded")

		writeFile(t, filepath.Join(monoSub, ".maldrek/specialists/backend/SKILL.md"), makeSkill(fp.MaldrekVersion, updatedGenAt, false))
		monoPreFail, err := PrepareSweep(context.Background(), monoSub, SweepOptions{
			HomeDir:       monoHome,
			DiskUsageFn:   ampleDisk,
			PreCommit:     true,
			IncludeSkills: Bool(false),
		})
		if err != nil {
			t.Fatalf("monorepo pre-commit PrepareSweep failed: %v", err)
		}
		scMonoFail, ok := findCheck(monoPreFail.Checks, "specialist_generated_at")
		if monoPreFail.OK || !ok || scMonoFail.Status != checks.StatusFail {
			t.Errorf("monorepo pre-commit expected specialist_generated_at FAIL, got ok=%v check=%+v", monoPreFail.OK, scMonoFail)
		}
	})

	t.Run("folded_repo_specialists_fresh_and_intent_propagation", func(t *testing.T) {
		t.Parallel()
		fHome, fRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Specialists.Storage = "repo"
			cfg.Specialists.RepoDir = ".maldrek/specialists"
			cfg.Docs.Intent = "docs/intent.md"
			cfg.Docs.HowItWorks = "docs/how-it-works.md"
		})
		runGitTest(t, fRepo, "checkout", "main")
		writeFile(t, filepath.Join(fRepo, "go.mod"), "module example.com/sweepfresh\n\ngo 1.24.0\n\nrequire github.com/spf13/cobra v1.9.1\n")
		writeFile(t, filepath.Join(fRepo, "AGENTS.md"), "# Rules\n- Run go test -race ./...\n")
		writeFile(t, filepath.Join(fRepo, "README.md"), "# Project\nInitial readme.\n")
		writeFile(t, filepath.Join(fRepo, "docs/how-it-works.md"), "# How It Works\nInitial architecture.\n")
		if _, err := installer.SyncRepo(context.Background(), fRepo, installer.SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		fCfg, err := config.Load(context.Background(), fRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
		if err != nil {
			t.Fatal(err)
		}
		pkt, err := skills.InspectRepoContext(context.Background(), fRepo, fCfg, skills.TailorContextOptions{})
		if err != nil {
			t.Fatal(err)
		}
		fp := pkt.Fingerprint
		staleTTLGenAt := time.Now().UTC().Add(-(45 * 24 * time.Hour)).Format(time.RFC3339)

		// Commit stale_ttl (>30d) valid specialist on main -> must PASS (no time bomb!) across standard/pre-commit/baseline/simplify.
		writeFile(t, filepath.Join(fRepo, ".maldrek/specialists/backend/SKILL.md"),
			makeValidSweepTailoredSkill("backend", fp.MaldrekVersion, fp.StackManifestHash, fp.RulesHash, staleTTLGenAt))
		runGitTest(t, fRepo, "add", "-A")
		runGitTest(t, fRepo, "commit", "-m", "add valid stale_ttl repo specialist and docs")
		runGitTest(t, fRepo, "checkout", "feat/work")
		runGitTest(t, fRepo, "rebase", "main")

		writeFile(t, filepath.Join(fRepo, "app.go"), "package main\nfunc main() {}\n")
		runGitTest(t, fRepo, "add", "app.go")
		runGitTest(t, fRepo, "commit", "-m", "add app")

		runMode := func(mode string, allowProtected bool) (bool, []checks.CheckResult, error) {
			if mode == "baseline" {
				r, err := PrepareBaselineSweep(context.Background(), fRepo, BaselineOptions{
					HomeDir:        fHome,
					DiskUsageFn:    ampleDisk,
					AllowProtected: allowProtected,
					IncludeSkills:  Bool(false),
				})
				if err != nil {
					return false, nil, err
				}
				return r.OK, r.Checks, nil
			}
			r, err := PrepareSweep(context.Background(), fRepo, SweepOptions{
				HomeDir:        fHome,
				DiskUsageFn:    ampleDisk,
				PreCommit:      mode == "precommit",
				Simplify:       mode == "simplify",
				AllowProtected: allowProtected,
				IncludeSkills:  Bool(false),
			})
			if err != nil {
				return false, nil, err
			}
			return r.OK, r.Checks, nil
		}

		for _, mode := range []string{"standard", "baseline", "simplify"} {
			okRep, repChecks, err := runMode(mode, false)
			if err != nil {
				t.Fatalf("%s stale_ttl PrepareSweep: %v", mode, err)
			}
			cf, ok := findCheck(repChecks, "repo_specialists_fresh")
			if !okRep || !ok || cf.Status != checks.StatusPass {
				t.Errorf("%s expected repo_specialists_fresh PASS on stale_ttl, got ok=%v check=%+v all=%+v", mode, okRep, cf, repChecks)
			}
		}

		// Stale fingerprint -> FAIL across standard, --pre-commit, --baseline, and --simplify (even with AllowProtected=true).
		writeFile(t, filepath.Join(fRepo, ".maldrek/specialists/backend/SKILL.md"),
			makeValidSweepTailoredSkill("backend", fp.MaldrekVersion, strings.Repeat("f", 64), fp.RulesHash, staleTTLGenAt))
		for _, mode := range []string{"precommit", "standard", "baseline", "simplify"} {
			okRep, repChecks, err := runMode(mode, true)
			if err != nil {
				t.Fatalf("%s stale_fingerprint PrepareSweep: %v", mode, err)
			}
			cf, ok := findCheck(repChecks, "repo_specialists_fresh")
			if okRep || !ok || cf.Status != checks.StatusFail || !strings.Contains(cf.Detail, "maldrek skills sync-metadata") {
				t.Errorf("%s expected repo_specialists_fresh FAIL mentioning sync-metadata, got ok=%v check=%+v", mode, okRep, cf)
			}
		}

		// Restore fresh specialist; test intent_propagation FAIL -> WARN -> PASS in pre-commit and standard.
		writeFile(t, filepath.Join(fRepo, ".maldrek/specialists/backend/SKILL.md"),
			makeValidSweepTailoredSkill("backend", fp.MaldrekVersion, fp.StackManifestHash, fp.RulesHash, staleTTLGenAt))
		writeFile(t, filepath.Join(fRepo, "docs/intent.md"), "# Intent\nUpdated intent alone.\n")
		preIntentFail, err := PrepareSweep(context.Background(), fRepo, SweepOptions{
			HomeDir:        fHome,
			DiskUsageFn:    ampleDisk,
			PreCommit:      true,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("pre-commit intent alone: %v", err)
		}
		ipFail, ok := findCheck(preIntentFail.Checks, "intent_propagation")
		if preIntentFail.OK || !ok || ipFail.Status != checks.StatusFail {
			t.Errorf("intent alone expected FAIL, got ok=%v check=%+v", preIntentFail.OK, ipFail)
		}

		// Update README.md only -> WARN (non-blocking: OK=true with AllowProtected=true once specialist rules_hash is synced for the docs/intent.md edit).
		pktUpdated, err := skills.InspectRepoContext(context.Background(), fRepo, fCfg, skills.TailorContextOptions{})
		if err != nil {
			t.Fatalf("re-inspect repo context after docs/intent.md edit: %v", err)
		}
		writeFile(t, filepath.Join(fRepo, ".maldrek/specialists/backend/SKILL.md"),
			makeValidSweepTailoredSkill("backend", pktUpdated.Fingerprint.MaldrekVersion, pktUpdated.Fingerprint.StackManifestHash, pktUpdated.Fingerprint.RulesHash, staleTTLGenAt))
		writeFile(t, filepath.Join(fRepo, "README.md"), "# Project\nUpdated readme.\n")
		preIntentWarn, err := PrepareSweep(context.Background(), fRepo, SweepOptions{
			HomeDir:        fHome,
			DiskUsageFn:    ampleDisk,
			PreCommit:      true,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("pre-commit intent+README: %v", err)
		}
		ipWarn, ok := findCheck(preIntentWarn.Checks, "intent_propagation")
		if !preIntentWarn.OK || !ok || ipWarn.Status != checks.StatusWarn {
			t.Errorf("intent+README only expected non-blocking WARN, got ok=%v check=%+v all=%+v", preIntentWarn.OK, ipWarn, preIntentWarn.Checks)
		}

		// Update docs/how-it-works.md too -> PASS in standard sweep-prep.
		writeFile(t, filepath.Join(fRepo, "docs/how-it-works.md"), "# How It Works\nUpdated architecture.\n")
		runGitTest(t, fRepo, "add", ".maldrek/specialists/backend/SKILL.md", "docs/intent.md", "README.md", "docs/how-it-works.md")
		runGitTest(t, fRepo, "commit", "-m", "propagate intent to README and how-it-works")
		stdIntentPass, err := PrepareSweep(context.Background(), fRepo, SweepOptions{
			HomeDir:        fHome,
			DiskUsageFn:    ampleDisk,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("standard intent propagated: %v", err)
		}
		ipPass, ok := findCheck(stdIntentPass.Checks, "intent_propagation")
		if !stdIntentPass.OK || !ok || ipPass.Status != checks.StatusPass {
			t.Errorf("intent+both targets expected PASS, got ok=%v check=%+v all=%+v", stdIntentPass.OK, ipPass, stdIntentPass.Checks)
		}
	})

	t.Run("monorepo_untracked_subdir_collapsed_protected_file", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		uHome := filepath.Join(base, "home")
		if err := os.MkdirAll(uHome, 0o755); err != nil {
			t.Fatal(err)
		}
		monoTop := filepath.Join(base, "mono")
		if err := os.MkdirAll(monoTop, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, monoTop, "main")
		// Force core.ignorecase=false so PrepareSweep exercises the ResolvedGitInput fast path
		// with repoSubpath="sub" even on macOS/Windows, where `--untracked-files=normal` collapses
		// the completely untracked subdir as "?? sub/\x00" (dirtyFiles=[], statusOut!="").
		runGitTest(t, monoTop, "config", "core.ignorecase", "false")
		writeFile(t, filepath.Join(monoTop, "README.md"), "# Mono Root\n")
		runGitTest(t, monoTop, "add", "README.md")
		runGitTest(t, monoTop, "commit", "-m", "initial mono root")
		testutil.SetBranchPureFS(t, monoTop, "feat/untracked-sub")

		subDir := filepath.Join(monoTop, "sub")
		subCfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		subCfg.Bar.ProtectedFiles = []string{"docs/intent.md"}
		subCfg.Bar.RequireTestsDocParity = false
		subCfg.Bar.NoTestFiguresInDocs = false
		subCfg.Tests.CheckDocReaders = false
		subCfg.Hygiene.MinFreeDiskGB = 0
		if _, err := config.WriteConfig(subDir, subCfg, false); err != nil {
			t.Fatal(err)
		}
		if _, err := installer.SyncRepo(context.Background(), subDir, installer.SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(subDir, "docs/intent.md"), "# Untracked Protected Intent\n")

		repFail, err := PrepareSweep(context.Background(), subDir, SweepOptions{
			HomeDir:       uHome,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: Bool(false),
		})
		if err != nil {
			t.Fatalf("PrepareSweep(untracked subdir) failed: %v", err)
		}
		pc, ok := findCheck(repFail.Checks, "protected_files")
		if repFail.OK || !ok || pc.Status != checks.StatusFail || !strings.Contains(pc.Detail, "docs/intent.md") {
			t.Errorf("untracked collapsed monorepo subdir must catch protected_files FAIL for docs/intent.md, got ok=%v check=%+v all=%+v",
				repFail.OK, pc, repFail.Checks)
		}

		repAllow, err := PrepareSweep(context.Background(), subDir, SweepOptions{
			HomeDir:        uHome,
			DiskUsageFn:    ampleDisk,
			AllowProtected: true,
			IncludeSkills:  Bool(false),
		})
		if err != nil {
			t.Fatalf("PrepareSweep(untracked subdir allowProtected) failed: %v", err)
		}
		pcAllow, ok := findCheck(repAllow.Checks, "protected_files")
		if !ok || pcAllow.Status != checks.StatusWarn || !strings.Contains(pcAllow.Detail, "docs/intent.md") {
			t.Errorf("untracked collapsed monorepo subdir with AllowProtected expected WARN for docs/intent.md, got check=%+v", pcAllow)
		}
	})
}

func TestPrepareSweepMonorepoBracketedSubdir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	_ = os.MkdirAll(home, 0o755)
	mono := filepath.Join(base, "mono")
	pkgTenant := filepath.Join(mono, "packages", "[tenant]")
	pkgSibling := filepath.Join(mono, "packages", "t")
	_ = os.MkdirAll(pkgTenant, 0o755)
	_ = os.MkdirAll(pkgSibling, 0o755)

	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("default cfg: %v", err)
	}
	cfg.Bar.RequireTestsDocParity = false
	cfg.Hygiene.MinFreeDiskGB = 0
	cfg.Git.DefaultBranch = "main"
	if _, err := config.WriteConfig(pkgTenant, cfg, false); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := installer.SyncRepo(context.Background(), pkgTenant, installer.SyncOptions{Config: cfg}); err != nil {
		t.Fatalf("sync repo: %v", err)
	}
	writeFile(t, filepath.Join(pkgTenant, "service.py"), "TENANT = 1\n")
	writeFile(t, filepath.Join(pkgSibling, "unrelated.py"), "OTHER = 1\n")

	testutil.CloneGitRepo(t, mono, "main")
	runGitTest(t, mono, "add", "-A")
	runGitTest(t, mono, "commit", "-m", "init mono")
	testutil.SetBranchPureFS(t, mono, "feat/bracket")

	writeFile(t, filepath.Join(pkgTenant, "service.py"), "TENANT = 2\n")
	writeFile(t, filepath.Join(pkgSibling, "unrelated.py"), "OTHER = 2\n")
	runGitTest(t, mono, "add", "-A")
	runGitTest(t, mono, "commit", "-m", "update both")

	rep, err := PrepareSweep(context.Background(), pkgTenant, SweepOptions{
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep monorepo failed: %v", err)
	}
	if len(rep.ReviewableFiles) != 1 || rep.ReviewableFiles[0].Path != "service.py" {
		t.Errorf("expected only service.py in reviewable_files, got %+v", rep.ReviewableFiles)
	}
	if strings.Contains(rep.DiffText, "OTHER = 2") {
		t.Errorf("sibling glob-matching directory leaked into bracketed monorepo diff")
	}
}

func TestPrepareBaselineSweepTrackedSymlinkTrigger(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	linkPath := filepath.Join(repo, "src", "link_app.py")
	if err := os.Symlink("app.py", linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "track symlink")

	rep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:       home,
		DiskUsageFn:   ampleDisk,
		IncludeSkills: Bool(false),
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep symlink failed: %v", err)
	}
	if !rep.SecurityAuditRequired {
		t.Errorf("expected tracked git symlink to trigger security_audit_required")
	}
	foundLinkTrig := false
	for _, ch := range rep.Chunks {
		for _, trig := range ch.SecurityTriggers {
			if trig.Category == "filesystem_symlink" && trig.Path == "src/link_app.py" {
				foundLinkTrig = true
			}
		}
	}
	if !foundLinkTrig {
		t.Errorf("expected filesystem_symlink trigger for src/link_app.py")
	}
}

func TestWriteBundleSafelyRejectsTrailingPathSeparator(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	outBase := filepath.Join(t.TempDir(), "nonexistent_dir")
	candidates := []string{outBase + "/"}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, outBase+`\`)
	}
	for _, outPath := range candidates {
		_, err := PrepareSweep(context.Background(), repo, SweepOptions{
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
			OutPath:     String(outPath),
		})
		if err == nil {
			t.Fatalf("PrepareSweep(--out %q) unexpectedly succeeded", outPath)
		}
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) {
			t.Errorf("PrepareSweep(--out %q) expected *SweepPrepError, got %T: %v", outPath, err, err)
		}
		if _, statErr := os.Lstat(outBase); !os.IsNotExist(statErr) {
			t.Errorf("PrepareSweep(--out %q) unexpectedly materialized %s (err=%v)", outPath, outBase, statErr)
		}
	}
}

func TestPosixPathMatchRollingDPParity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		normRel string
		pattern string
		want    bool
	}{
		// Basic wildcards (*, ?, bracket classes) and suffix anchoring
		{"src/foo/bar.py", "*.py", true},
		{"src/foo/bar.py", "bar.py", true},
		{"src/foo/bar.py", "foo/bar.py", true},
		{"src/foo/bar.py", "foo/b?r.py", true},
		{"src/foo/bar.py", "foo/b[a-c]r.py", true},
		{"src/foo/bar.py", "foo/b[!a-c]r.py", false},
		{"src/foo/bar.py", "other/bar.py", false},
		{"bar.py", "foo/bar.py", false},

		// Anchored leading slash & empty patterns fail to match relative paths
		{"src/foo/bar.py", "", false},
		{"src/foo/bar.py", "/", false},
		{"src/foo/bar.py", "/src/foo/bar.py", false},
		{"src/foo/bar.py", "/src/**/bar.py", false},

		// Trailing slashes trimmed
		{"src/foo/bar.py", "foo/bar.py/", true},
		{"src/foo/bar.py", "src/**/bar.py/", true},

		// ** matching zero, one, and many segments (leading, middle, trailing, multiple)
		{"a/b", "**", true},
		{"a/b", "**/**", true},
		{"foo", "**/foo", true},
		{"a/b/foo", "**/foo", true},
		{"bar/foo", "foo/**", true},
		{"bar/foo/baz/qux", "foo/**", true},
		{"x/a/b", "a/**/b", true},
		{"x/a/y/z/b", "a/**/b", true},
		{"a/b/c", "a/**/b", false},
		{"p/a/q/b/r/c", "a/**/b/**/c", true},
		{"p/a/b/c", "a/**/b/**/c", true},
		{"p/a/q/b/r/d", "a/**/b/**/c", false},
		{"tests/fixtures/deep/sub/test_x.py", "**/fixtures/**/*.py", true},
		{"tests/fixtures/test_x.py", "**/fixtures/**/*.py", true},
		{"tests/other/test_x.py", "**/fixtures/**/*.py", false},
		{"a/b/c.txt", "a/**/c.?", false},
		{"a/b/c.x", "a/**/c.?", true},
	}

	caseInsensitiveFnmatch := false
	for _, tc := range cases {
		if got := gitutil.PosixPathMatch(tc.normRel, tc.pattern); got != tc.want {
			t.Errorf("PosixPathMatch(%q, %q) = %v, want %v", tc.normRel, tc.pattern, got, tc.want)
		}
		compiled := gitutil.CompileIgnoreGlobsWithOptions([]string{tc.pattern}, gitutil.IgnoreGlobOptions{
			CaseInsensitiveFnmatch: &caseInsensitiveFnmatch,
		})
		gotCompiled := compiled.MatchPosixSuffix(tc.normRel)
		if gotCompiled != tc.want {
			t.Errorf("compiled MatchPosixSuffix(%q, %q) = %v, want %v", tc.normRel, tc.pattern, gotCompiled, tc.want)
		}
	}
}

func TestBaselineCrossChunkSkillMatchCacheParity(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	freshGenAt := now.Add(-12 * time.Hour).Format(time.RFC3339)

	home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.OrchestrationMode = "subagents"
		cfg.Specialists.TailorMissing = "auto"
		cfg.Specialists.Storage = string(skills.TailoredStorageRepo)
	})
	cacheDir := t.TempDir()
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/baselinecache\n\ngo 1.24.0\n")
	writeFile(t, filepath.Join(repo, "AGENTS.md"), "# Rules\n- Run go test -race ./...\n")
	writeFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\nGo CLI.\n")
	writeFile(t, filepath.Join(home, ".claude", "skills", "code-reviewer", "SKILL.md"),
		"---\nname: agency-code-reviewer\ndescription: Code reviewer review correctness expert\n---\n# Code Reviewer\n")

	cfg, err := config.Load(context.Background(), repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	pkt, err := skills.InspectRepoContext(context.Background(), repo, cfg, skills.TailorContextOptions{})
	if err != nil {
		t.Fatalf("InspectRepoContext: %v", err)
	}
	if _, err := skills.WriteTailoredSkill(skills.TailorStoreOptions{
		RepoRoot:        repo,
		Config:          cfg,
		StorageOverride: string(skills.TailoredStorageRepo),
	}, "backend", makeValidSweepTailoredSkill("backend", pkt.Fingerprint.MaldrekVersion, pkt.Fingerprint.StackManifestHash, pkt.Fingerprint.RulesHash, freshGenAt)); err != nil {
		t.Fatalf("WriteTailoredSkill: %v", err)
	}

	inv, err := skills.DiscoverSkills(context.Background(), skills.DiscoverOptions{
		RepoRoot:       repo,
		HomeDir:        home,
		IncludeManaged: false,
	})
	if err != nil {
		t.Fatalf("DiscoverSkills: %v", err)
	}

	routingCache := skills.NewRoutingCache()
	chunkSets := [][]string{
		{"src/alpha.py", "src/alpha_helper.py"},
		{"src/beta.go", "src/beta_helper.go"},
		{"docs/guide.md", "src/gamma.py"},
	}
	for i, files := range chunkSets {
		baseOpts := skills.MatchFromPathsOptions{
			SecuritySensitive:    i == 0,
			SecurityFiles:        []string{"src/alpha.py"},
			PerformanceSensitive: i == 1,
			PerformanceFiles:     []string{"src/beta.go"},
			IncludeCodeReview:    skills.Bool(true),
			Limit:                3,
			RepoRoot:             repo,
			Config:               cfg,
			ContextPacket:        pkt,
			CacheDirOverride:     cacheDir,
			Now:                  &now,
			HomeDir:              home,
		}
		want, err := skills.MatchSkillsFromPaths(files, inv, baseOpts)
		if err != nil {
			t.Fatalf("uncached MatchSkillsFromPaths chunk %d: %v", i, err)
		}
		cachedOpts := baseOpts
		cachedOpts.Cache = routingCache
		got, err := skills.MatchSkillsFromPaths(files, inv, cachedOpts)
		if err != nil {
			t.Fatalf("cached MatchSkillsFromPaths chunk %d: %v", i, err)
		}
		if len(got.Domains) != len(want.Domains) || len(got.UnmatchedDomains) != len(want.UnmatchedDomains) ||
			len(got.TailorRequiredDomains) != len(want.TailorRequiredDomains) || got.PauseRequired != want.PauseRequired {
			t.Fatalf("chunk %d routing mismatch:\ngot:  %+v\nwant: %+v", i, got, want)
		}
		for d := range want.Domains {
			if got.Domains[d].Domain != want.Domains[d].Domain ||
				got.Domains[d].Source != want.Domains[d].Source ||
				got.Domains[d].Matched != want.Domains[d].Matched ||
				len(got.Domains[d].Matches) != len(want.Domains[d].Matches) {
				t.Errorf("chunk %d domain %d mismatch: got=%+v want=%+v", i, d, got.Domains[d], want.Domains[d])
			}
		}
		for tr := range want.TailorRequiredDomains {
			if got.TailorRequiredDomains[tr].TargetPath != want.TailorRequiredDomains[tr].TargetPath ||
				got.TailorRequiredDomains[tr].Reason != want.TailorRequiredDomains[tr].Reason {
				t.Errorf("chunk %d tailor_required[%d] mismatch: got=%+v want=%+v", i, tr, got.TailorRequiredDomains[tr], want.TailorRequiredDomains[tr])
			}
		}
	}
}

// TestSweepPrepHelperEmitBoundarySecrets is an inert helper re-executed by
// TestRunOptInTestsRedactsSecretsAcross16KiBTailBoundary via os.Args[0] to emit
// deterministic >16 KiB output with secrets straddling the 16 KiB tail boundary.
func TestSweepPrepHelperEmitBoundarySecrets(t *testing.T) {
	t.Parallel()
	const argPrefix = "emit-boundary-mode:"
	var mode string
	for _, a := range flag.Args() {
		if after, ok := strings.CutPrefix(a, argPrefix); ok {
			mode = after
			break
		}
	}
	if mode == "" {
		return
	}
	pat := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	pemHdr := "-----BEGIN " + "PRIVATE KEY-----"
	pemFtr := "-----END " + "PRIVATE KEY-----"
	rsaHdr := "-----BEGIN " + "RSA PRIVATE KEY-----"
	rsaFtr := "-----END " + "RSA PRIVATE KEY-----"
	pgpHdr := "-----BEGIN " + "PGP PRIVATE KEY BLOCK-----"
	pgpFtr := "-----END " + "PGP PRIVATE KEY BLOCK-----"
	pemSecretLine := "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC" + "SecretKeyBody99"
	pgpSecretLine := "lQOYBGPgpBodyMaterial0123456789abcdefghijkLMNOPQRST" + "PgpKeyBody88"
	emailPass := "MySec" + "ret99"
	atPass := "p@ss" + "word123"

	var payload string
	switch mode {
	case "pat":
		// Place the PAT so its prefix ("ghp_" + first 8 chars) falls BEFORE the
		// 16 KiB tail boundary and its trailing 32 chars fall AFTER the boundary.
		prefix := strings.Repeat("A", 8192) + "\ntoken="
		suffix := strings.Repeat("B", maxTestOutputBytes-32)
		payload = prefix + pat + "\n" + suffix
	case "pem":
		// Place the PEM header + early body lines BEFORE the 16 KiB tail boundary
		// and remaining body lines + footer AFTER the boundary.
		prefix := strings.Repeat("P", 6000) + "\n"
		pemBlock := pemHdr + "\n" +
			strings.Repeat(pemSecretLine+"\n", 10) +
			pemFtr + "\n"
		suffix := strings.Repeat("Q", maxTestOutputBytes-256)
		payload = prefix + pemBlock + suffix
	case "pem_evicted_24k":
		// >24 KiB output where a >8 KiB RSA PEM block has its BEGIN header
		// evicted past the 24 KiB tailBuffer ring boundary while raw base64
		// key body lines + footer remain inside the final 16 KiB tail.
		prefix := strings.Repeat("R", 2048) + "\n"
		pemBlock := rsaHdr + "\n" +
			strings.Repeat(pemSecretLine+"\n", 200) + // ~13,400 bytes (> 8 KiB)
			rsaFtr + "\n"
		suffix := strings.Repeat("S", 13_500) + "\nBENIGN_AFTER_EVICTED_PEM\n"
		payload = prefix + pemBlock + suffix
	case "pgp_evicted_24k":
		// Same >24 KiB eviction test with a PGP PRIVATE KEY BLOCK.
		prefix := strings.Repeat("G", 2048) + "\n"
		pgpBlock := pgpHdr + "\n" +
			strings.Repeat(pgpSecretLine+"\n", 200) + // ~12,800 bytes (> 8 KiB)
			pgpFtr + "\n"
		suffix := strings.Repeat("H", 13_500) + "\nBENIGN_AFTER_EVICTED_PGP\n"
		payload = prefix + pgpBlock + suffix
	case "ansi_pem_evicted_24k":
		// ANSI-colored evicted BEGIN PRIVATE KEY header past 24 KiB.
		prefix := strings.Repeat("C", 2048) + "\n"
		ansiHdr := "\x1b[31;1m" + pemHdr + "\x1b[0m"
		pemBlock := ansiHdr + "\n" +
			strings.Repeat(pemSecretLine+"\n", 200) +
			pemFtr + "\n"
		suffix := strings.Repeat("D", 13_500) + "\nBENIGN_AFTER_ANSI_PEM\n"
		payload = prefix + pemBlock + suffix
	case "pem_closed_evicted_24k":
		// Complete PEM block (header + body + footer) fully evicted BEFORE the
		// 24 KiB ring window, followed by >24 KiB of benign output.
		pemBlock := rsaHdr + "\n" +
			strings.Repeat(pemSecretLine+"\n", 4) +
			rsaFtr + "\n"
		benign := strings.Repeat("ok test line passed cleanly\n", 1000) + "BENIGN_AFTER_CLOSED_EVICTED_PEM\n"
		payload = pemBlock + benign
	case "url":
		// Place email-username and '@'-in-password URLs straddling the 16 KiB tail boundary.
		prefix := strings.Repeat("U", 8192) + "\nremote="
		urls := "https://alice@corp.com:" + emailPass + "@github.com/org/repo.git " +
			"https://user:" + atPass + "@github.com/org/repo.git\n"
		suffix := strings.Repeat("V", maxTestOutputBytes-len(urls)+20)
		payload = prefix + urls + suffix
	}
	_, _ = os.Stdout.WriteString(payload)
}

func TestRunOptInTestsRedactsSecretsAcross16KiBTailBoundary(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	seedHome, seedRepo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(seedRepo, "src", "app.py"), "def greet() -> str:\n    return 'boundary'\n")
	runGitTest(t, seedRepo, "add", "-A")
	runGitTest(t, seedRepo, "commit", "-m", "add boundary secret fixture")

	baseCfg, err := config.Load(context.Background(), seedRepo, config.LoadOptions{HomeDir: seedHome})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	pat := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	pemSecretFragment := "SecretKeyBody99"
	emailPass := "MySec" + "ret99"
	atPass := "p@ss" + "word123"

	cases := []struct {
		mode        string
		wantPresent []string
		wantAbsent  []string
	}{
		{
			mode:        "pat",
			wantPresent: []string{"ghp_***REDACTED***"},
			wantAbsent:  []string{pat, "Z9y8X7w6V5"},
		},
		{
			mode:        "pem",
			wantPresent: []string{"***REDACTED PEM KEY MATERIAL***"},
			wantAbsent:  []string{pemSecretFragment, "MIIEvQIBADAN"},
		},
		{
			mode:        "pem_closed_evicted_24k",
			wantPresent: []string{"BENIGN_AFTER_CLOSED_EVICTED_PEM", "ok test line passed cleanly"},
			wantAbsent:  []string{pemSecretFragment, "MIIEvQIBADAN", "***REDACTED PEM KEY MATERIAL***"},
		},
		{
			mode:        "url",
			wantPresent: []string{"***REDACTED***@github.com/org/repo.git"},
			wantAbsent:  []string{"alice@corp.com", emailPass, atPass, "user:p@"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			subTmp := t.TempDir()
			caseHome := filepath.Join(subTmp, "home")
			caseRepo := filepath.Join(subTmp, "repo")
			if err := os.MkdirAll(caseHome, 0o755); err != nil {
				t.Fatalf("mkdir home: %v", err)
			}
			testutil.CopyRepoDir(t, seedRepo, caseRepo)
			cfgCopy := *baseCfg
			cfgCopy.Tests.Command = []string{exe, "-test.run=^TestSweepPrepHelperEmitBoundarySecrets$", "--", "emit-boundary-mode:" + tc.mode}
			if _, err := config.WriteConfig(caseRepo, &cfgCopy, false); err != nil {
				t.Fatalf("WriteConfig: %v", err)
			}
			runGitTest(t, caseRepo, "add", ".maldrek.toml")
			runGitTest(t, caseRepo, "commit", "-m", "configure boundary secret test command")

			rep, err := PrepareSweep(context.Background(), caseRepo, SweepOptions{
				HomeDir:     caseHome,
				DiskUsageFn: ampleDisk,
				RunTests:    true,
			})
			if err != nil {
				t.Fatalf("PrepareSweep(%s) failed: %v", tc.mode, err)
			}
			if rep.TestResult == nil {
				t.Fatalf("expected non-nil TestResult")
			}
			if !rep.TestResult.Truncated {
				t.Fatalf("expected TestResult.Truncated=true for >16 KiB output")
			}
			if len(rep.TestResult.OutputExcerpt) > maxTestOutputBytes {
				t.Fatalf("OutputExcerpt exceeded %d bytes: got %d", maxTestOutputBytes, len(rep.TestResult.OutputExcerpt))
			}
			for _, want := range tc.wantPresent {
				if !strings.Contains(rep.TestResult.OutputExcerpt, want) {
					t.Errorf("OutputExcerpt missing expected substring %q in mode %s", want, tc.mode)
				}
			}

			jsonBytes, err := json.Marshal(rep.ToJSONPayload())
			if err != nil {
				t.Fatalf("json.Marshal(ToJSONPayload): %v", err)
			}
			jsonStr := string(jsonBytes)

			for _, secret := range tc.wantAbsent {
				if strings.Contains(rep.TestResult.OutputExcerpt, secret) {
					t.Errorf("OutputExcerpt leaked forbidden substring %q in mode %s", secret, tc.mode)
				}
				if strings.Contains(rep.BundleMarkdown, secret) {
					t.Errorf("BundleMarkdown leaked forbidden substring %q in mode %s", secret, tc.mode)
				}
				if strings.Contains(jsonStr, secret) {
					t.Errorf("ToJSONPayload JSON leaked forbidden substring %q in mode %s", secret, tc.mode)
				}
			}
		})
	}

	// Verify clean <= 16 KiB output stays byte-identical with truncated=false and
	// tailBuffer retains 4 KiB lookback even on 4096+1 chunk boundary drops.
	clean := []byte("all 12 tests passed\n")
	gotClean, gotTrunc := sanitizeAndTruncateTailUTF8(clean, maxTestOutputBytes, false, false)
	if gotTrunc || gotClean != string(clean) {
		t.Fatalf("clean output altered: got=%q trunc=%v", gotClean, gotTrunc)
	}

	tb := &tailBuffer{
		maxKeep: maxTestOutputBytes + 4096,
	}
	for i := 0; i < 6; i++ {
		tb.writeChunk([]byte(strings.Repeat("x", 4096)))
	}
	tb.writeChunk([]byte("z"))
	snap, streamTrunc, headDropped := tb.snapshot()
	if !streamTrunc || !headDropped {
		t.Fatalf("expected streamTrunc=true and headDropped=true, got %v/%v", streamTrunc, headDropped)
	}
	if len(snap) != maxTestOutputBytes+4096 {
		t.Fatalf("tailBuffer snapshot len=%d want %d", len(snap), maxTestOutputBytes+4096)
	}
}

func TestSweepPrepGitErrDetailRedactsSecretsAndURLUserinfo(t *testing.T) {
	t.Parallel()
	pat := "ghp_" + strings.Repeat("K1l2M3n4P5", 4)
	emailPass := "MySec" + "ret99"
	atPass := "p@ss" + "word123"
	shortPass := "pw12"

	stderrMsg := prescreens.FormatGitErrDetail(
		errors.New("exit status 128"),
		"fatal: unable to access https://alice@corp.com:"+emailPass+"@github.com/org/repo.git "+
			"or https://user:"+atPass+"@github.com/org/repo.git "+
			"or https://u:"+shortPass+"@gitlab.com/a/b.git with "+pat,
	)

	for _, secret := range []string{"alice@corp.com", emailPass, atPass, shortPass, pat} {
		if strings.Contains(stderrMsg, secret) {
			t.Fatalf("prescreens.FormatGitErrDetail leaked secret %q: %q", secret, stderrMsg)
		}
	}
	if strings.Count(stderrMsg, "https://***REDACTED***@github.com/org/repo.git") != 2 ||
		!strings.Contains(stderrMsg, "https://***REDACTED***@gitlab.com/a/b.git") ||
		!strings.Contains(stderrMsg, "ghp_***REDACTED***") {
		t.Fatalf("unexpected redacted prescreens.FormatGitErrDetail output: %q", stderrMsg)
	}

	errMsg := prescreens.FormatGitErrDetail(errors.Join(
		context.DeadlineExceeded,
		errors.New("https://alice@corp.com:"+emailPass+"@github.com/org/repo.git "+pat),
	), "")
	for _, secret := range []string{"alice@corp.com", emailPass, pat} {
		if strings.Contains(errMsg, secret) {
			t.Fatalf("prescreens.FormatGitErrDetail err branch leaked secret %q: %q", secret, errMsg)
		}
	}
}

func TestSanitizeAndTruncateTailUTF8SplitMultiByteBoundaries(t *testing.T) {
	t.Parallel()
	t.Run("split_multibyte_front_and_tail_boundaries", func(t *testing.T) {
		// 4-byte emoji U+1F600 = F0 9F 98 80; 3-byte euro U+20AC = E2 82 AC.
		// Simulate headDropped splitting U+1F600 so only its trailing 3 continuation
		// bytes remain at the front, followed by ASCII + U+20AC + ASCII, and clamp
		// maxBytes right inside the 3-byte U+20AC rune at the tail boundary.
		raw := append([]byte{0x9F, 0x98, 0x80}, []byte("prefix-€-tail")...)
		// After dropping the 3 front continuation bytes, decoded text is "prefix-€-tail" (15 bytes).
		// Last 7 bytes start on the 2nd byte of '€' (0x82, 0xAC, "-tail").
		got, trunc := sanitizeAndTruncateTailUTF8(raw, 7, false, true)
		if !trunc {
			t.Fatalf("expected truncated=true, got false")
		}
		if !utf8.ValidString(got) {
			t.Fatalf("output is not valid UTF-8: %q", got)
		}
		if strings.ContainsRune(got, '\uFFFD') {
			t.Fatalf("unexpected replacement char in split-boundary output: %q", got)
		}
		if got != "-tail" {
			t.Fatalf("got %q, want %q", got, "-tail")
		}

		// Also verify 4-byte rune split at tail boundary across 1, 2, and 3 continuation bytes.
		fourByte := append([]byte{0x98, 0x80}, []byte("abc😀xyz")...)
		for _, maxB := range []int{4, 5, 6} {
			out, wasTrunc := sanitizeAndTruncateTailUTF8(fourByte, maxB, false, true)
			if !wasTrunc || !utf8.ValidString(out) || strings.ContainsRune(out, '\uFFFD') || out != "xyz" {
				t.Fatalf("maxBytes=%d: got (%q, trunc=%v), want (%q, trunc=true) with valid UTF-8", maxB, out, wasTrunc, "xyz")
			}
		}
	})

	t.Run("negative_maxbytes_and_tailbuffer_clamping", func(t *testing.T) {
		got, trunc := sanitizeAndTruncateTailUTF8([]byte("hello"), -42, false, false)
		if got != "" || !trunc {
			t.Fatalf("negative maxBytes: got (%q, %v), want (\"\", true)", got, trunc)
		}
		gotEmpty, truncEmpty := sanitizeAndTruncateTailUTF8(nil, -1, false, false)
		if gotEmpty != "" || truncEmpty {
			t.Fatalf("negative maxBytes on empty input: got (%q, %v), want (\"\", false)", gotEmpty, truncEmpty)
		}

		// Negative bounds clamp to 0 capacity with sticky headDropped.
		tbNeg := &tailBuffer{maxKeep: -5}
		tbNeg.writeChunk([]byte("dropped"))
		snapNeg, _, headDroppedNeg := tbNeg.snapshot()
		if !headDroppedNeg || len(snapNeg) != 0 {
			t.Fatalf("negative bounds tailBuffer: got (%q, headDropped=%v), want (\"\", true)", string(snapNeg), headDroppedNeg)
		}
	})

	t.Run("run_opt_in_tests_sanitizes_command_at_construction", func(t *testing.T) {
		tmp := t.TempDir()
		pat := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
		pass := "Sup3rSecr3t!"
		testCmd := "go version https://alice:" + pass + "@example.com/repo.git " + pat
		cfg := &config.Config{}
		res, chk, err := runOptInTests(context.Background(), tmp, cfg, &testCmd, 30)
		if err != nil {
			t.Fatalf("runOptInTests failed: %v", err)
		}
		joined := strings.Join(res.Command, " ")
		for _, secret := range []string{pat, pass} {
			if strings.Contains(joined, secret) {
				t.Fatalf("TestRunResult.Command leaked secret %q at construction: %v", secret, res.Command)
			}
			if strings.Contains(chk.Detail, secret) {
				t.Fatalf("test_suite CheckResult.Detail leaked secret %q: %q", secret, chk.Detail)
			}
		}
	})

	t.Run("render_precommit_unresolved_vs_unborn_base_sha", func(t *testing.T) {
		mdUnresolved := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:    "project",
			Branch:  "develop",
			BaseRef: "main",
			BaseSHA: "",
			HeadSHA: strings.Repeat("a", 40),
		})
		if !strings.Contains(mdUnresolved, "**Base:** `main` at `(unresolved)`") {
			t.Fatalf("expected (unresolved) base label when HeadSHA is non-empty, got:\n%s", mdUnresolved)
		}

		mdUnborn := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:    "project",
			Branch:  "main",
			BaseRef: "main",
			BaseSHA: "",
			HeadSHA: "",
		})
		if !strings.Contains(mdUnborn, "**Base:** `main` at `(unborn)`") || !strings.Contains(mdUnborn, "**HEAD:** `(unborn)`") {
			t.Fatalf("expected (unborn) base and head labels when HeadSHA is empty, got:\n%s", mdUnborn)
		}
	})
}

func TestPrepareSweepPreCommitDirtyStagedUnstagedUntrackedAndPriorFindings(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home, repo := initProjectRepo(t, tmp, func(cfg *config.Config) {
		cfg.Hygiene.MaxFollowupsBeforeCheckin = 2
	})
	installTestSkills(t, home)

	ledgerDoc := "# Findings & Sweep Log\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `F-001` | Kept | Bug | Closed | Fixed auth bypass in middleware |\n" +
		"| `F-002` | Kept | Bug | Open | Handle nil pointer in parser |\n" +
		"| `F-003` | Follow-up | Bug | Open | Audit remaining retry paths |\n" +
		"| `F-004` | Follow-up | Docs | Open | Document timeout defaults |\n" +
		"| `F-005` | Follow-up | Bug | Open | Add backoff cap check |\n\n" +
		"## Dropped Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `F-006` | Dropped | Nit | Dropped | - |\n"
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), ledgerDoc)
	runGitTest(t, repo, "add", "docs/findings.md")
	runGitTest(t, repo, "commit", "-m", "record round 1 findings")

	// 1. Staged non-exempt file
	writeFile(t, filepath.Join(repo, "src", "staged_fix.py"), "def fix_staged_handler() -> str:\n    return 'fixed'\n")
	runGitTest(t, repo, "add", "src/staged_fix.py")

	// 2. Unstaged tracked non-exempt edit containing a synthetic secret token
	appSecret := "ghp_" + strings.Repeat("Q7w8E9r0T1", 4)
	writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet_updated() -> str:\n    token = '"+appSecret+"'\n    return token\n")

	// 3. Untracked non-exempt regular text file
	writeFile(t, filepath.Join(repo, "src", "new_untracked.py"), "def parse_untracked_widget(x: int) -> int:\n    return x + 1\n")

	// 4. Untracked binary file (NUL bytes)
	if err := os.MkdirAll(filepath.Join(repo, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "assets", "logo.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Untracked blocked-glob file (.env) that MUST be excluded from diff & bundle
	envSecret := "ghp_" + strings.Repeat("M2n3B4v5C6", 4)
	writeFile(t, filepath.Join(repo, ".env"), "ENV_API_TOKEN="+envSecret+"\n")

	// 6. Untracked symlink pointing outside repo (when supported) — MUST never be followed/read
	outsideSecret := "OUTSIDE_SYMLINK_SECRET_MARKER_999"
	outsidePath := filepath.Join(tmp, "outside_secret.txt")
	writeFile(t, outsidePath, outsideSecret+"\n")
	symlinkCreated := os.Symlink(outsidePath, filepath.Join(repo, "src", "escape_link.txt")) == nil

	// 7. Uncommitted exempt file edit (docs/findings.md)
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), ledgerDoc+"\n<!-- working-tree note -->\n")

	outPath := filepath.Join(t.TempDir(), "precommit", "bundle.md")
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:    true,
		HomeDir:      home,
		DiskUsageFn:  ampleDisk,
		OutPath:      String(outPath),
		GrepPatterns: []string{"greet_updated"},
	})
	if err != nil {
		t.Fatalf("PrepareSweep(--pre-commit) failed: %v", err)
	}

	if !rep.PreCommit {
		t.Errorf("expected PreCommit=true")
	}
	if rep.ZeroChangeExit {
		t.Errorf("expected ZeroChangeExit=false")
	}
	// secret_scan must catch appSecret and fail OK.
	if rep.OK {
		t.Errorf("expected OK=false when secret_scan detects secret in unstaged edit")
	}
	if secChk, ok := findCheck(rep.Checks, "secret_scan"); !ok || secChk.Status != checks.StatusFail {
		t.Errorf("expected secret_scan FAIL, got %+v (found=%v)", secChk, ok)
	}
	// working_tree MUST be PASS (never WARN/FAIL) in --pre-commit mode.
	if wtChk, ok := findCheck(rep.Checks, "working_tree"); !ok || wtChk.Status != checks.StatusPass || !strings.Contains(wtChk.Detail, "pre-commit mode:") {
		t.Errorf("expected working_tree PASS in pre-commit mode, got %+v (found=%v)", wtChk, ok)
	}

	// Verify file classification: reviewable vs exempt vs blocked.
	revPaths := make(map[string]bool)
	for _, cf := range rep.ReviewableFiles {
		revPaths[cf.Path] = true
	}
	for _, want := range []string{"src/staged_fix.py", "src/app.py", "src/new_untracked.py", "assets/logo.bin"} {
		if !revPaths[want] {
			t.Errorf("expected %q in ReviewableFiles, got %+v", want, rep.ReviewableFiles)
		}
	}
	if revPaths[".env"] {
		t.Errorf("blocked untracked file .env must not appear in ReviewableFiles")
	}
	if revPaths["docs/findings.md"] {
		t.Errorf("exempt file docs/findings.md must not appear in ReviewableFiles")
	}
	if len(rep.ExemptFiles) != 1 || rep.ExemptFiles[0].Path != "docs/findings.md" {
		t.Errorf("expected ExemptFiles=[docs/findings.md], got %+v", rep.ExemptFiles)
	}

	// Verify synthetic untracked diff, binary placeholder, and symlink safety.
	if !strings.Contains(rep.DiffText, "+++ b/src/new_untracked.py") || !strings.Contains(rep.DiffText, "+def parse_untracked_widget") {
		t.Errorf("expected synthetic untracked diff for src/new_untracked.py, got:\n%s", rep.DiffText)
	}
	if !strings.Contains(rep.DiffText, "Binary files /dev/null and b/assets/logo.bin differ") {
		t.Errorf("expected binary diff placeholder for assets/logo.bin, got:\n%s", rep.DiffText)
	}
	if strings.Contains(rep.DiffText, "docs/findings.md") {
		t.Errorf("exempt docs/findings.md leaked into DiffText")
	}
	if strings.Contains(rep.DiffText, "ENV_API_TOKEN") || strings.Contains(rep.BundleMarkdown, "ENV_API_TOKEN") {
		t.Errorf("blocked .env contents leaked into diff or bundle")
	}
	if !strings.Contains(rep.BundleMarkdown, "### Blocked Files Excluded (1)") {
		t.Errorf("expected Blocked Files Excluded section for .env in bundle")
	}
	if symlinkCreated && (strings.Contains(rep.DiffText, outsideSecret) || strings.Contains(rep.BundleMarkdown, outsideSecret)) {
		t.Errorf("untracked symlink target leaked into diff or bundle")
	}

	// Unconditional secret redaction across report, bundle, and JSON payload.
	payloadJSON, err := json.Marshal(rep.ToJSONPayload())
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	jsonStr := string(payloadJSON)
	for _, secret := range []string{appSecret, "Q7w8E9r0T1", envSecret, "M2n3B4v5C6"} {
		if strings.Contains(rep.DiffText, secret) ||
			strings.Contains(rep.DiffStat, secret) ||
			strings.Contains(rep.BundleMarkdown, secret) ||
			strings.Contains(jsonStr, secret) {
			t.Errorf("raw secret fragment %q leaked in pre-commit output", secret)
		}
	}
	if !strings.Contains(rep.BundleMarkdown, "ghp_***REDACTED***") {
		t.Errorf("expected redacted secret placeholder in bundle")
	}

	// Verify PriorFindings structured summary & Markdown regression checklist.
	if rep.PriorFindings == nil {
		t.Fatalf("expected non-nil PriorFindings")
	}
	if !rep.PriorFindings.Exists || rep.PriorFindings.StorageMode != "single_file" {
		t.Errorf("unexpected PriorFindings metadata: %+v", rep.PriorFindings)
	}
	if rep.PriorFindings.ClosedCount != 1 || rep.PriorFindings.OpenCount != 1 ||
		rep.PriorFindings.OpenFollowupCount != 3 || rep.PriorFindings.DroppedCount != 1 {
		t.Errorf("unexpected PriorFindings counts: %+v", rep.PriorFindings)
	}
	if !rep.PriorFindings.FollowupCheckinRequired {
		t.Errorf("expected FollowupCheckinRequired=true (3 > max 2)")
	}
	if len(rep.PriorFindings.MissingDropReasons) != 1 || rep.PriorFindings.MissingDropReasons[0] != "F-006" {
		t.Errorf("expected MissingDropReasons=[F-006], got %+v", rep.PriorFindings.MissingDropReasons)
	}
	for _, want := range []string{
		"> Do not attempt to read .git/;",
		"## Prior Findings Regression Checklist",
		"`F-001`",
		"Fixed auth bypass in middleware",
		"`F-002`",
		"Handle nil pointer in parser",
		"**Follow-Up Check-In Required:**",
		"**Missing Drop Reasons:**",
		"## Uncommitted Pre-Commit Diff",
		"## Recommended Specialist Bindings",
	} {
		if !strings.Contains(rep.BundleMarkdown, want) {
			t.Errorf("bundle missing expected section/content %q", want)
		}
	}

	// Verify triage specialist is prioritized first in SpecialistRouting.
	if rep.SpecialistRouting == nil || len(rep.SpecialistRouting.Domains) == 0 {
		t.Fatalf("expected non-empty SpecialistRouting")
	}
	if rep.SpecialistRouting.Domains[0].Domain != "triage" {
		t.Errorf("expected triage domain first in pre-commit routing, got %q", rep.SpecialistRouting.Domains[0].Domain)
	}
	if !rep.SpecialistRouting.Domains[0].Matched || rep.SpecialistRouting.Domains[0].Matches[0].Skill.Name != "agency-reality-checker" {
		t.Errorf("expected agency-reality-checker matched for triage, got %+v", rep.SpecialistRouting.Domains[0])
	}

	// Verify --grep interaction ref ran against working tree (and redacted secret).
	foundGrep := false
	for _, ref := range rep.InteractionRefs {
		if ref.Query == "greet_updated" && ref.Source == "grep" && len(ref.Matches) > 0 {
			foundGrep = true
		}
	}
	if !foundGrep {
		t.Errorf("expected working-tree --grep interaction ref for greet_updated, got %+v", rep.InteractionRefs)
	}

	// Verify JSON payload schema includes pre_commit and prior_findings.
	var decoded map[string]any
	if err := json.Unmarshal(payloadJSON, &decoded); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if decoded["pre_commit"] != true {
		t.Errorf("expected JSON pre_commit=true, got %v", decoded["pre_commit"])
	}
	if _, ok := decoded["prior_findings"].(map[string]any); !ok {
		t.Errorf("expected JSON prior_findings object, got %T", decoded["prior_findings"])
	}

	// Verify --out atomic write.
	if rep.BundlePath == nil {
		t.Fatalf("expected non-nil BundlePath")
	}
	diskBytes, err := os.ReadFile(*rep.BundlePath)
	if err != nil {
		t.Fatalf("read written bundle: %v", err)
	}
	if string(diskBytes) != rep.BundleMarkdown {
		t.Errorf("written bundle content mismatch")
	}
}

func TestPrepareSweepPreCommitBlockedStagedSymlinkLedgerAndUnbornHead(t *testing.T) {
	t.Parallel()
	t.Run("blocked_staged_file_fails_git_hygiene_and_never_embeds", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		stagedSecret := "ghp_" + strings.Repeat("S1t2A3g4E5", 4)
		writeFile(t, filepath.Join(repo, ".env"), "STAGED_SECRET="+stagedSecret+"\n")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'ok'\n")
		runGitTest(t, repo, "add", ".env")

		rep := assertPreCommitSweepFailsCheck(t, repo, home, "git_hygiene", "staged blocked .env")
		if strings.Contains(rep.DiffText, "STAGED_SECRET") || strings.Contains(rep.BundleMarkdown, "STAGED_SECRET") ||
			strings.Contains(rep.DiffText, stagedSecret) || strings.Contains(rep.BundleMarkdown, stagedSecret) {
			t.Errorf("staged blocked .env contents leaked into diff or bundle")
		}
	})

	t.Run("symlink_findings_ledger_fails_closed", func(t *testing.T) {
		tmp := t.TempDir()
		home, repo := initProjectRepo(t, tmp, nil)
		outside := filepath.Join(tmp, "external_findings.md")
		writeFile(t, outside, "# External\n")
		ledgerPath := filepath.Join(repo, "docs", "findings.md")
		if err := os.Remove(ledgerPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, ledgerPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}

		rep := assertPreCommitSweepFailsCheck(t, repo, home, "prior_findings", "symlink docs/findings.md ledger")
		if rep.PriorFindings == nil || rep.PriorFindings.StorageMode != "error" {
			t.Errorf("expected PriorFindings.StorageMode=error, got %+v", rep.PriorFindings)
		}
		if !strings.Contains(rep.BundleMarkdown, "## Prior Findings Regression Checklist") ||
			!strings.Contains(rep.BundleMarkdown, "Unable to read active findings ledger") {
			t.Errorf("expected sanitized ledger warning in bundle:\n%s", rep.BundleMarkdown)
		}
	})

	t.Run("unborn_head_fallback", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "unborn")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, repo, "main")
		writeFile(t, filepath.Join(repo, "staged.go"), "package main\n\nfunc HelloStaged() {}\n")
		runGitTest(t, repo, "add", "staged.go")
		// Add divergent unstaged edit on top of staged file (AM on unborn HEAD).
		writeFile(t, filepath.Join(repo, "staged.go"), "package main\n\nfunc HelloStaged() {}\nfunc HelloUnstagedOnUnborn() {}\n")
		writeFile(t, filepath.Join(repo, "untracked.go"), "package main\n\nfunc HelloUntracked() {}\n")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--pre-commit) on unborn HEAD failed: %v", err)
		}
		if rep.HeadSHA != "" {
			t.Errorf("expected empty HeadSHA on unborn HEAD, got %q", rep.HeadSHA)
		}
		if rep.ZeroChangeExit {
			t.Errorf("expected ZeroChangeExit=false on unborn HEAD with staged+untracked files")
		}
		if !strings.Contains(rep.DiffText, "HelloStaged") ||
			!strings.Contains(rep.DiffText, "HelloUnstagedOnUnborn") ||
			!strings.Contains(rep.DiffText, "HelloUntracked") {
			t.Errorf("expected staged, unstaged AM, and untracked diffs on unborn HEAD, got:\n%s", rep.DiffText)
		}
		if !strings.Contains(rep.DiffStat, "# Unstaged Working-Tree Diff (index -> worktree)") ||
			strings.Count(rep.DiffStat, "staged.go") < 2 {
			t.Errorf("expected matching unstaged diff stat alongside staged stat on unborn HEAD AM, got:\n%s", rep.DiffStat)
		}
	})

	t.Run("unreadable_untracked_regular_file_not_reported_as_symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("POSIX 0o000 permission enforcement unavailable on Windows or root")
		}
		_, repo := initProjectRepo(t, t.TempDir(), nil)
		unreadablePath := filepath.Join(repo, "unreadable.txt")
		writeFile(t, unreadablePath, "cannot read me\n")
		if err := os.Chmod(unreadablePath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadablePath, 0o644) })

		statLines, diffText := synthesizePreCommitUntrackedDiff(repo, []gitutil.PorcelainPath{
			{Rel: "unreadable.txt", GitPath: "unreadable.txt"},
		})
		joinedStats := strings.Join(statLines, "\n")
		if strings.Contains(joinedStats, "skipped (symlink or non-regular file)") {
			t.Errorf("unreadable regular file misreported as symlink/non-regular in stat lines: %q", joinedStats)
		}
		if strings.Contains(diffText, "untracked symlink or non-regular file skipped") {
			t.Errorf("unreadable regular file misreported as symlink/non-regular in diff: %q", diffText)
		}
	})
}

func TestPrepareSweepPreCommitCleanTreeExemptOnlyAndPrevSHARejection(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)

	// 1. Clean working tree -> ZeroChangeExit=true, OK=true, working_tree PASS.
	repClean, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:   true,
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep clean pre-commit failed: %v", err)
	}
	if !repClean.OK || !repClean.PreCommit || !repClean.ZeroChangeExit {
		t.Errorf("expected OK=true PreCommit=true ZeroChangeExit=true, got ok=%v pre=%v zero=%v checks=%+v",
			repClean.OK, repClean.PreCommit, repClean.ZeroChangeExit, repClean.Checks)
	}
	if wtChk, ok := findCheck(repClean.Checks, "working_tree"); !ok || wtChk.Status != checks.StatusPass ||
		!strings.Contains(wtChk.Detail, "working tree is clean (no uncommitted changes)") {
		t.Errorf("unexpected clean working_tree check: %+v (found=%v)", wtChk, ok)
	}
	if repClean.PriorFindings == nil || !repClean.PriorFindings.Exists {
		t.Errorf("expected PriorFindings populated even on clean tree, got %+v", repClean.PriorFindings)
	}

	// 2. Reject --pre-commit combined with --prev-sha.
	_, err = PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:   true,
		PrevSHA:     String("HEAD"),
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	var spErr *SweepPrepError
	if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "cannot combine --pre-commit with --prev-sha") {
		t.Fatalf("expected SweepPrepError rejecting --pre-commit + --prev-sha, got: %v", err)
	}

	// 3. Only exempt file dirty -> ZeroChangeExit=true, OK=true.
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\n- exempt only\n")
	repExempt, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:   true,
		HomeDir:     home,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep exempt-only pre-commit failed: %v", err)
	}
	if !repExempt.OK || !repExempt.ZeroChangeExit {
		t.Errorf("expected OK=true ZeroChangeExit=true for exempt-only edits, got ok=%v zero=%v", repExempt.OK, repExempt.ZeroChangeExit)
	}
	if len(repExempt.ExemptFiles) != 1 || repExempt.ExemptFiles[0].Path != "docs/findings.md" {
		t.Errorf("expected ExemptFiles=[docs/findings.md], got %+v", repExempt.ExemptFiles)
	}
	if len(repExempt.ReviewableFiles) != 0 {
		t.Errorf("expected 0 reviewable files, got %+v", repExempt.ReviewableFiles)
	}
}

func TestPrepareSweepPreCommitModesOrchestrationAndLightProfile(t *testing.T) {
	t.Parallel()
	t.Run("single_agent_no_pause_and_triage_hat_note", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(c *config.Config) {
			c.OrchestrationMode = "single-agent"
			c.RequireSpecialistSkills = true
		})
		// Intentionally do NOT install any skills in home.
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'single-agent'\n")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(single-agent) failed: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected OK=true in single-agent mode, checks=%+v", rep.Checks)
		}
		if rep.OrchestrationMode != "single-agent" {
			t.Errorf("OrchestrationMode = %q, want single-agent", rep.OrchestrationMode)
		}
		if rep.SpecialistRouting == nil || rep.SpecialistRouting.PauseRequired {
			t.Errorf("single-agent mode must never require specialist pause: %+v", rep.SpecialistRouting)
		}
		if !strings.Contains(rep.BundleMarkdown, "Single-Agent Triage Hat") {
			t.Errorf("expected Single-Agent Triage Hat note in bundle:\n%s", rep.BundleMarkdown)
		}
		if strings.Contains(rep.BundleMarkdown, "**Pause Required") {
			t.Errorf("single-agent bundle must not emit Pause Required")
		}
	})

	t.Run("subagents_require_specialist_skills_pause", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(c *config.Config) {
			c.OrchestrationMode = "subagents"
			c.RequireSpecialistSkills = true
			c.Specialists.TailorMissing = "off"
		})
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'subagents'\n")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(subagents) failed: %v", err)
		}
		if rep.SpecialistRouting == nil || !rep.SpecialistRouting.PauseRequired {
			t.Fatalf("expected PauseRequired=true in subagents mode with no skills, got %+v", rep.SpecialistRouting)
		}
		if len(rep.SpecialistRouting.Domains) == 0 || rep.SpecialistRouting.Domains[0].Domain != "triage" {
			t.Errorf("expected triage prioritized first, got %+v", rep.SpecialistRouting.Domains)
		}
		if !strings.Contains(rep.BundleMarkdown, "**Pause Required:**") {
			t.Errorf("expected Pause Required callout in subagents bundle")
		}
	})

	t.Run("global_chat_zero_exemptions_and_zero_footprint", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "global_chat_repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n")
		writeFile(t, filepath.Join(repo, "app.py"), "def run() -> int:\n    return 1\n")
		initGitMainAndBranch(t, repo, "init", "feat/global")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\nmodified in global mode\n")

		rep := runPreCommitSweep(t, repo, home, "global chat")
		if !rep.OK || rep.Mode != config.ModeGlobal {
			t.Fatalf("expected OK=true Mode=global, got ok=%v mode=%q checks=%+v", rep.OK, rep.Mode, rep.Checks)
		}
		if len(rep.ExemptFiles) != 0 {
			t.Errorf("Global Mode must have zero exemptions, got ExemptFiles=%+v", rep.ExemptFiles)
		}
		if len(rep.ReviewableFiles) != 1 || rep.ReviewableFiles[0].Path != "docs/findings.md" {
			t.Errorf("expected docs/findings.md in ReviewableFiles in Global Mode, got %+v", rep.ReviewableFiles)
		}
		if rep.PriorFindings == nil || rep.PriorFindings.StorageMode != "chat" || rep.PriorFindings.Exists {
			t.Errorf("expected chat PriorFindings, got %+v", rep.PriorFindings)
		}
		for _, forbidden := range []string{".stewardkit.toml", "AGENTS.md"} {
			if _, statErr := os.Stat(filepath.Join(repo, forbidden)); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("Global Mode violated zero-footprint by creating %s", forbidden)
			}
		}
	})

	t.Run("global_external_reads_external_findings_with_zero_exemptions", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "global_ext_repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		ucOpts := config.DefaultUserConfigInitOptions()
		ucOpts.StateMode = "external"
		ucOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
			t.Fatalf("WriteUserConfig: %v", err)
		}

		testutil.CloneGitRepo(t, repo, "main")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Local doc\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "init")
		testutil.SetBranchPureFS(t, repo, "feat/ext")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Local doc\n\nupdated\n")

		extDir, err := config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ExternalStateDir: %v", err)
		}
		extLedger := "# Findings\n\n## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `F-EXT-1` | Kept | Bug | Closed | External closed regression check |\n"
		writeFile(t, filepath.Join(extDir, "findings.md"), extLedger)

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(global external) failed: %v", err)
		}
		if !rep.OK || rep.Mode != config.ModeGlobal {
			t.Fatalf("expected OK=true Mode=global, got ok=%v mode=%q checks=%+v", rep.OK, rep.Mode, rep.Checks)
		}
		if len(rep.ExemptFiles) != 0 {
			t.Errorf("Global Mode external must have zero exemptions, got %+v", rep.ExemptFiles)
		}
		if rep.PriorFindings == nil || !rep.PriorFindings.Exists || rep.PriorFindings.ClosedCount != 1 {
			t.Errorf("expected external PriorFindings with ClosedCount=1, got %+v", rep.PriorFindings)
		}
		if !strings.Contains(rep.BundleMarkdown, "F-EXT-1") || !strings.Contains(rep.BundleMarkdown, "External closed regression check") {
			t.Errorf("expected external finding F-EXT-1 in bundle checklist")
		}
	})

	t.Run("excluded_mode_fails_closed", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "excluded_repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		ucOpts := config.DefaultUserConfigInitOptions()
		ucOpts.ExcludePaths = []string{repo}
		ucOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
			t.Fatalf("WriteUserConfig: %v", err)
		}

		_, err = PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) || !strings.Contains(spErr.Error(), "excluded") {
			t.Fatalf("expected excluded SweepPrepError, got: %v", err)
		}
	})

	t.Run("light_profile_skips_triage_and_handles_disabled_findings", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "light_repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		installTestSkills(t, home)

		cfg, err := config.DefaultConfigForProfile("light")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(light): %v", err)
		}
		cfg.Hygiene.MinFreeDiskGB = 0
		cfg.Git.DefaultBranch = "main"
		cfg.Docs.Findings = ""
		if _, err := config.WriteConfig(repo, cfg, false); err != nil {
			t.Fatalf("WriteConfig: %v", err)
		}
		if _, err := installer.SyncRepo(context.Background(), repo, installer.SyncOptions{Config: cfg}); err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'v1'\n")
		initGitMainAndBranch(t, repo, "init light", "feat/light")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'v2'\n")

		rep := runPreCommitSweep(t, repo, home, "light")
		if !rep.OK {
			t.Fatalf("expected OK=true in light profile, checks=%+v", rep.Checks)
		}
		if rep.PriorFindings == nil || rep.PriorFindings.StorageMode != "disabled" || rep.PriorFindings.Exists {
			t.Errorf("expected disabled PriorFindings in light profile, got %+v", rep.PriorFindings)
		}
		if rep.SpecialistRouting != nil {
			for _, dom := range rep.SpecialistRouting.Domains {
				if dom.Domain == "triage" {
					t.Errorf("light profile should skip independent triage domain")
				}
			}
		}
		if !strings.Contains(rep.BundleMarkdown, "Independent triage disabled (`workflow.independent_triage = false`): independent triage is skipped by policy") {
			t.Errorf("expected workflow.independent_triage = false note in bundle, got:\n%s", rep.BundleMarkdown)
		}
		if strings.Contains(rep.BundleMarkdown, "Light profile (`profile = light`)") || strings.Contains(rep.BundleMarkdown, "skipped by `light` profile policy") {
			t.Errorf("light bundle must attribute skipped triage to workflow.independent_triage = false, not profile name:\n%s", rep.BundleMarkdown)
		}
	})
}

func TestPrepareSweepPreCommitPartiallyStagedDivergentIndexAndAM(t *testing.T) {
	t.Parallel()
	t.Run("mm_staged_secret_removed_from_worktree", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		stagedSecret := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
		// Stage a secret into src/app.py, then edit the secret out of worktree while keeping worktree != HEAD (MM).
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    token = '"+stagedSecret+"'\n    return token\n")
		runGitTest(t, repo, "add", "src/app.py")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'worktree-without-secret'\n")

		rep := assertPreCommitSweepFailsCheck(t, repo, home, "secret_scan", "MM staged secret in index")
		if !strings.Contains(rep.DiffText, "# Staged Index Diff (HEAD -> index)") {
			t.Errorf("expected Staged Index Diff section in DiffText, got:\n%s", rep.DiffText)
		}
		if !strings.Contains(rep.DiffText, "worktree-without-secret") {
			t.Errorf("expected working-tree edit preserved in DiffText, got:\n%s", rep.DiffText)
		}
		if !strings.Contains(rep.DiffText, "ghp_***REDACTED***") || !strings.Contains(rep.BundleMarkdown, "ghp_***REDACTED***") {
			t.Errorf("expected redacted staged secret in DiffText and BundleMarkdown")
		}
		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("marshal json: %v", err)
		}
		for _, frag := range []string{stagedSecret, "Z9y8X7w6V5"} {
			if strings.Contains(rep.DiffText, frag) ||
				strings.Contains(rep.DiffStat, frag) ||
				strings.Contains(rep.BundleMarkdown, frag) ||
				strings.Contains(string(payloadBytes), frag) {
				t.Errorf("raw staged MM secret fragment %q leaked", frag)
			}
		}
	})

	t.Run("am_staged_new_file_with_unstaged_edit", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		awsSecret := "AKIA" + strings.Repeat("K8J7H6G5", 2)
		writeFile(t, filepath.Join(repo, "src", "new_staged.py"), "AWS_KEY = '"+awsSecret+"'\n")
		runGitTest(t, repo, "add", "src/new_staged.py")
		writeFile(t, filepath.Join(repo, "src", "new_staged.py"), "AWS_KEY = 'clean-worktree-value'\n")

		rep := assertPreCommitSweepFailsCheck(t, repo, home, "secret_scan", "AM staged secret in new file")
		if !strings.Contains(rep.DiffText, "# Staged Index Diff (HEAD -> index)") {
			t.Errorf("expected Staged Index Diff section for AM state, got:\n%s", rep.DiffText)
		}
		if !strings.Contains(rep.DiffText, "AKIA***REDACTED***") {
			t.Errorf("expected redacted AWS key in DiffText, got:\n%s", rep.DiffText)
		}
		if strings.Contains(rep.DiffText, awsSecret) || strings.Contains(rep.BundleMarkdown, awsSecret) {
			t.Errorf("raw staged AM secret leaked into DiffText or BundleMarkdown")
		}
	})
}

func TestPrepareSweepPreCommitFailClosedSecondaryGitErrorsAndUnbornPerBranch(t *testing.T) {
	t.Parallel()
	t.Run("fail_closed_canceled_context", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := PrepareSweep(ctx, repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) {
			t.Fatalf("expected SweepPrepError on canceled context, got %v", err)
		}
	})

	t.Run("fail_closed_corrupted_staged_blob", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		// Stage an edit and create a divergent worktree edit (MM), then remove the staged blob object
		// so `git diff --cached --name-status HEAD` succeeds while `git diff --cached --stat HEAD` fails.
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'staged-blob-to-corrupt'\n")
		runGitTest(t, repo, "add", "src/app.py")
		stagedOID := runGitTest(t, repo, "rev-parse", ":src/app.py")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'worktree-different'\n")

		blobPath := filepath.Join(repo, ".git", "objects", stagedOID[:2], stagedOID[2:])
		if err := os.Chmod(blobPath, 0o644); err != nil {
			t.Fatalf("chmod blob %s: %v", blobPath, err)
		}
		if err := os.Remove(blobPath); err != nil {
			t.Fatalf("remove blob %s: %v", blobPath, err)
		}

		_, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		var spErr *SweepPrepError
		if !errors.As(err, &spErr) {
			t.Fatalf("expected fail-closed SweepPrepError when secondary staged git diff fails, got %v", err)
		}
		if !strings.Contains(spErr.Error(), "staged pre-commit diff") {
			t.Errorf("unexpected error detail: %v", spErr)
		}
	})

	t.Run("unborn_head_per_branch_findings_dir", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "unborn_per_branch")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Hygiene.MinFreeDiskGB = 0
		cfg.Bar.RequireTestsDocParity = false
		cfg.Git.DefaultBranch = "main"
		cfg.Docs.Findings = "docs/findings"
		if _, err := config.WriteConfig(repo, cfg, false); err != nil {
			t.Fatal(err)
		}
		if _, err := installer.SyncRepo(context.Background(), repo, installer.SyncOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, repo, "feat/unborn-ledger")
		writeFile(t, filepath.Join(repo, "src", "init.go"), "package main\n\nfunc Init() {}\n")
		runGitTest(t, repo, "add", "src/init.go")

		// 1. Ledger file absent: OK=true, exists=false, per_branch_dir resolved from symbolic-ref.
		repAbsent, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(unborn per-branch absent) failed: %v", err)
		}
		if !repAbsent.OK {
			t.Fatalf("expected OK=true on unborn HEAD per-branch dir without ledger, checks=%+v", repAbsent.Checks)
		}
		if repAbsent.Branch != "feat/unborn-ledger" {
			t.Errorf("expected Branch=feat/unborn-ledger, got %q", repAbsent.Branch)
		}
		if repAbsent.PriorFindings == nil || repAbsent.PriorFindings.StorageMode != "per_branch_dir" ||
			repAbsent.PriorFindings.Exists || repAbsent.PriorFindings.File != "docs/findings/feat-unborn-ledger.md" {
			t.Errorf("unexpected absent PriorFindings: %+v", repAbsent.PriorFindings)
		}

		// 2. Ledger file present: reads docs/findings/feat-unborn-ledger.md cleanly.
		ledger := "# Findings\n\n## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `UB-1` | Keep | Bug | Open | Unborn branch open finding |\n"
		writeFile(t, filepath.Join(repo, "docs", "findings", "feat-unborn-ledger.md"), ledger)

		repPresent, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:   true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(unborn per-branch present) failed: %v", err)
		}
		if !repPresent.OK {
			t.Fatalf("expected OK=true on unborn HEAD per-branch dir with ledger, checks=%+v", repPresent.Checks)
		}
		if repPresent.PriorFindings == nil || !repPresent.PriorFindings.Exists || repPresent.PriorFindings.OpenCount != 1 {
			t.Errorf("unexpected present PriorFindings: %+v", repPresent.PriorFindings)
		}
		if !strings.Contains(repPresent.BundleMarkdown, "`UB-1`") {
			t.Errorf("expected UB-1 in pre-commit bundle")
		}
	})
}

func TestPrepareSweepPreCommitRenderConfigMatrixAndColonGrepRedaction(t *testing.T) {
	t.Parallel()
	t.Run("render_light_single_agent_and_no_skills_and_zero_change", func(t *testing.T) {
		sr := &skills.DiffSkillRouting{
			OrchestrationMode: "single-agent",
			Domains:           []skills.DomainSkillMatch{},
			UnmatchedDomains:  []string{},
		}
		mdLightSingle := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:              "project",
			Profile:           "light",
			OrchestrationMode: "single-agent",
			Branch:            "feat/test",
			BaseRef:           "main",
			SpecialistRouting: sr,
		})
		if !strings.Contains(mdLightSingle, "Independent triage disabled (`workflow.independent_triage = false`): independent triage is skipped by policy") {
			t.Errorf("expected config-driven skip-triage note for light + single-agent, got:\n%s", mdLightSingle)
		}
		if strings.Contains(mdLightSingle, "Light profile (`profile = light`)") || strings.Contains(mdLightSingle, "skipped by `light` profile policy") {
			t.Errorf("light + single-agent bundle must not attribute skipped triage to profile name, got:\n%s", mdLightSingle)
		}
		if strings.Contains(mdLightSingle, "Single-Agent Triage Hat") {
			t.Errorf("light + single-agent must NOT emit Single-Agent Triage Hat, got:\n%s", mdLightSingle)
		}

		mdNoSkills := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:              "project",
			Profile:           "strict",
			OrchestrationMode: "single-agent",
			Branch:            "feat/test",
			BaseRef:           "main",
			SpecialistRouting: nil,
			ZeroChangeExit:    true,
		})
		if strings.Contains(mdNoSkills, "## Recommended Specialist Bindings") || strings.Contains(mdNoSkills, "Single-Agent Triage Hat") {
			t.Errorf("single-agent with nil SpecialistRouting (--no-skills / ZeroChangeExit) must omit Recommended Specialist Bindings:\n%s", mdNoSkills)
		}

		// End-to-end --no-skills check on single-agent repo.
		home, repo := initProjectRepo(t, t.TempDir(), func(c *config.Config) {
			c.OrchestrationMode = "single-agent"
		})
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'no-skills'\n")
		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:     true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(single-agent, --no-skills) failed: %v", err)
		}
		if strings.Contains(rep.BundleMarkdown, "## Recommended Specialist Bindings") {
			t.Errorf("--no-skills in single-agent mode must omit Recommended Specialist Bindings")
		}
	})

	t.Run("colon_filename_grep_z_filter", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("colon in filename is not supported on Windows")
		}
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		colonSecret := "ghp_" + strings.Repeat("C1o2L3o4N5", 4)
		writeFile(t, filepath.Join(repo, "deploy:prod", ".env"), "COLON_NEEDLE_XYZ="+colonSecret+"\n")
		writeFile(t, filepath.Join(repo, "src", "mod:v1.go"), "package src\n\nconst COLON_NEEDLE_XYZ = \"ok\"\n")
		runGitTest(t, repo, "add", "-f", "deploy:prod/.env", "src/mod:v1.go")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:    true,
			HomeDir:      home,
			DiskUsageFn:  ampleDisk,
			GrepPatterns: []string{"COLON_NEEDLE_XYZ"},
		})
		if err != nil {
			t.Fatalf("PrepareSweep(colon filename grep) failed: %v", err)
		}
		var foundSafe bool
		for _, ref := range rep.InteractionRefs {
			if ref.Query != "COLON_NEEDLE_XYZ" {
				continue
			}
			for _, m := range ref.Matches {
				if strings.Contains(m, "deploy:prod/.env") || strings.Contains(m, colonSecret) {
					t.Errorf("blocked colon-filename leaked into interaction_refs: %q", m)
				}
				if strings.HasPrefix(m, "src/mod:v1.go:3:") {
					foundSafe = true
				}
			}
		}
		if !foundSafe {
			t.Errorf("expected non-blocked colon filename src/mod:v1.go:3: in interaction_refs, got %+v", rep.InteractionRefs)
		}
	})

	t.Run("I7C_8_case_insensitive_contract_drift_matching", func(t *testing.T) {
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		cfg.Mode = config.ModeProject
		files := []ChangedFile{
			{Path: "agents.md", Status: "M"},
			{Path: "DOCS/INTENT.MD", Status: "M"},
			{Path: "custom/skill.md", Status: "M"},
			{Path: "src/app.go", Status: "M"},
		}
		got := collectSpecContractDriftPaths(files, cfg, true)
		want := []string{"DOCS/INTENT.MD", "agents.md", "custom/skill.md"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("collectSpecContractDriftPaths(caseInsensitive=true) = %v, want %v", got, want)
		}
	})

	t.Run("complete_secret_redaction_query_prior_findings_and_check_details", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		grepSecret := "ghp_" + strings.Repeat("G1r2E3p4Q5", 4)
		idSecret := "ghp_" + strings.Repeat("I2d3F4i5N6", 4)
		triageSecret := "ghp_" + strings.Repeat("T3r4I5a6G7", 4)
		barSecret := "ghp_" + strings.Repeat("B4a5R6f7I8", 4)
		statusSecret := "ghp_" + strings.Repeat("S5t6A7t8U9", 4)
		checkSecret := "ghp_" + strings.Repeat("C6h7E8c9K0", 4)

		ledgerDoc := "# Findings\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `" + idSecret + "` | " + triageSecret + " | " + barSecret + " | " + statusSecret + " | Summary note |\n\n" +
			"## Dropped Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `" + idSecret + "` | Dropped | Bug | Dropped | - |\n"
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), ledgerDoc)
		runGitTest(t, repo, "add", "docs/findings.md")
		runGitTest(t, repo, "commit", "-m", "record secret-bearing findings fixture")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'updated'\n")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:    true,
			HomeDir:      home,
			DiskUsageFn:  ampleDisk,
			GrepPatterns: []string{grepSecret},
		})
		if err != nil {
			t.Fatalf("PrepareSweep(secret redaction) failed: %v", err)
		}

		// Also inject a synthetic check detail secret and verify all JSON & Markdown renderers redact it.
		rep.Checks = append(rep.Checks, checks.CheckResult{
			Name:   "synthetic_check",
			Status: checks.StatusWarn,
			Detail: "leaked detail " + checkSecret,
		})
		jsonBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("marshal sweep-prep json: %v", err)
		}
		handoffMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:            "project",
			Branch:          "feat/test",
			BaseRef:         "main",
			BaseSHA:         strings.Repeat("a", 40),
			HeadSHA:         strings.Repeat("b", 40),
			Checks:          rep.Checks,
			InteractionRefs: []InteractionRef{{Query: grepSecret, Source: "grep", Matches: []string{}}},
		})
		preCommitMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:            "project",
			Profile:         "strict",
			Branch:          "feat/test",
			BaseRef:         "main",
			Checks:          rep.Checks,
			InteractionRefs: []InteractionRef{{Query: grepSecret, Source: "grep", Matches: []string{}}},
			PriorFindings: &PreCommitPriorFindings{
				Exists:             true,
				StorageMode:        "single_file",
				MissingDropReasons: []string{idSecret},
				Items: []findings.FindingItem{{
					ID:       idSecret,
					Triage:   triageSecret,
					Bar:      barSecret,
					Status:   statusSecret,
					Summary:  "safe",
					Category: "active",
				}},
			},
		})
		baseRep := &BaselineSweepReport{
			Mode:   "project",
			Branch: "feat/test",
			Checks: rep.Checks,
		}
		baseJSONBytes, err := json.Marshal(baseRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("marshal baseline json: %v", err)
		}
		baseMD := RenderBaselineBundle(BaselineRenderInput{
			Mode:   "project",
			Branch: "feat/test",
			Checks: rep.Checks,
		})

		allOutputs := []struct {
			name string
			body string
		}{
			{"report_bundle", rep.BundleMarkdown},
			{"report_json", string(jsonBytes)},
			{"handoff_md", handoffMD},
			{"precommit_md", preCommitMD},
			{"baseline_json", string(baseJSONBytes)},
			{"baseline_md", baseMD},
		}
		secrets := []string{
			grepSecret, "G1r2E3p4Q5",
			idSecret, "I2d3F4i5N6",
			triageSecret, "T3r4I5a6G7",
			barSecret, "B4a5R6f7I8",
			statusSecret, "S5t6A7t8U9",
			checkSecret, "C6h7E8c9K0",
		}
		for _, out := range allOutputs {
			for _, sec := range secrets {
				if strings.Contains(out.body, sec) {
					t.Errorf("secret %q leaked in %s", sec, out.name)
				}
			}
		}
	})
}

func TestCollectInteractionRefsDisablesCoreFSMonitor(t *testing.T) {
	t.Parallel()
	t.Run("disables_repo_local_core_fsmonitor_on_working_tree_grep", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX shell fsmonitor hook test skipped on Windows")
		}
		tmp := t.TempDir()
		_, repo := initProjectRepo(t, tmp, nil)
		const sym = "uniqueFsmonitorGuardSymbol"
		writeFile(t, filepath.Join(repo, "src", "fsmon.go"), "package src\n\nconst "+sym+" = true\n")
		runGitTest(t, repo, "add", "src/fsmon.go")

		sentinel := filepath.Join(tmp, "fsmonitor_triggered")
		hookPath := filepath.Join(tmp, "fsmonitor_hook.sh")
		hookScript := "#!/bin/sh\necho triggered > \"" + sentinel + "\"\nprintf '\\0'\n"
		if err := os.WriteFile(hookPath, []byte(hookScript), 0o755); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, repo, "config", "--local", "core.fsmonitor", hookPath)

		refs, err := collectInteractionRefsWithFilter(
			context.Background(),
			repo,
			"",
			".",
			"",
			nil,
			nil,
			false,
			"",
			[]string{sym},
			false,
		)
		if err != nil {
			t.Fatalf("collectInteractionRefsWithFilter(working tree) failed: %v", err)
		}
		var found bool
		for _, ref := range refs {
			for _, m := range ref.Matches {
				if strings.HasPrefix(m, "src/fsmon.go:3:") {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("expected src/fsmon.go:3: match from working-tree grep, got %+v", refs)
		}
		if _, statErr := os.Stat(sentinel); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("repo-local core.fsmonitor hook executed during working-tree git grep (statErr=%v)", statErr)
		}
	})
}

func makeValidSweepTailoredSkill(domain, ver, stackHash, rulesHash, genAt string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: maldrek-tailored-" + domain + "\n")
	b.WriteString("description: \"Repo-tailored " + domain + " specialist grounded in Go 1.24 (go.mod), Cobra CLI, and StewardKit Hard Bans\"\n")
	b.WriteString("tailored: true\n")
	b.WriteString("domain: " + domain + "\n")
	b.WriteString("maldrek_version: \"" + ver + "\"\n")
	b.WriteString("stack_manifest_hash: \"" + stackHash + "\"\n")
	b.WriteString("rules_hash: \"" + rulesHash + "\"\n")
	b.WriteString("generated_at: \"" + genAt + "\"\n")
	b.WriteString("---\n\n")
	b.WriteString("## Scope & Stack Context\n\n")
	b.WriteString("- Ground all " + domain + " work in Go 1.24 (`go.mod`), `github.com/spf13/cobra`, `AGENTS.md`, and `docs/intent.md`.\n")
	b.WriteString("- Verify changes with `go test -race ./...` and `go vet ./...` while keeping `CGO_ENABLED=0` static binary portability.\n\n")
	b.WriteString("## Core Invariants & Architecture Rules\n\n")
	b.WriteString("- Enforce fail-closed validation, deterministic sorted outputs, and narrow package boundaries across all " + domain + " paths.\n")
	b.WriteString("- Propagate `context.Context` cancellation and explicit timeouts through every subprocess and I/O operation.\n\n")
	b.WriteString("## Domain Failure Modes & Anti-Patterns\n\n")
	b.WriteString("- Operate strictly read-only during reviews: never edit repository files, never run git commit or push, and never read `.git/` directly.\n")
	b.WriteString("- Avoid partial fixes that leave sibling defect instances unaddressed; eliminate the full failure class in one round.\n\n")
	b.WriteString("## Security & Performance Pitfalls\n\n")
	b.WriteString("- Enforce secret redaction on logs and error text; never embed real credentials (use placeholders like `API_TOKEN=${API_TOKEN}`).\n")
	b.WriteString("- Prevent ReDoS with linear-time RE2 patterns, bound all file reads, and reject symlinks, NTFS junctions, and FIFOs.\n\n")
	b.WriteString("## Testing & Verification Idioms\n\n")
	b.WriteString("- Write hermetic table-driven regression tests covering boundary conditions, `-race`, and negative security paths.\n")
	b.WriteString("- Run `go vet ./...`, `go test -race ./...`, and `maldrek check-tests` to confirm 1:1 `docs/tests.md` parity.\n\n")
	b.WriteString("## Workflow & Bar Guardrails\n\n")
	b.WriteString("- NEVER bypass Hard Bans, never skip independent triage, never force-push, and never weaken safety guards.\n")
	b.WriteString("- Never edit `bar.protected_files` (`docs/intent.md`) without explicit owner approval, and never merge PRs before required CI passes.\n")
	return b.String()
}

func TestPrepareSweepTailoredSpecialistsLiveContextAndOverlay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	freshGenAt := now.Add(-12 * time.Hour).Format(time.RFC3339)

	home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.OrchestrationMode = "subagents"
		cfg.RequireSpecialistSkills = true
		cfg.Specialists.TailorMissing = "auto"
		cfg.Specialists.Storage = string(skills.TailoredStorageRepo)
	})
	cacheDir := t.TempDir()

	// Add Go manifest + repo rules (with a synthetic secret token that must be redacted in Live Repo-Context Packet) on main.
	synthSecret := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/sweepstage4\n\ngo 1.24.0\n\nrequire github.com/spf13/cobra v1.9.1\n")
	writeFile(t, filepath.Join(repo, "AGENTS.md"), "# Rules\n- Always run go test -race ./...\n- Never leak "+synthSecret+"\n")
	writeFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\nReliable Go CLI.\n")
	if _, err := installer.SyncRepo(context.Background(), repo, installer.SyncOptions{}); err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add go manifest and rules")

	cfg, err := config.Load(context.Background(), repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	pkt, err := skills.InspectRepoContext(context.Background(), repo, cfg, skills.TailorContextOptions{})
	if err != nil {
		t.Fatalf("InspectRepoContext: %v", err)
	}

	// Tier 1: valid fresh repo-stored specialist for systems-cli (committed on main so diff stays focused on cmd/app/main.go).
	systemsSkill := makeValidSweepTailoredSkill("systems-cli", pkt.Fingerprint.MaldrekVersion, pkt.Fingerprint.StackManifestHash, pkt.Fingerprint.RulesHash, freshGenAt)
	if _, err := skills.WriteTailoredSkill(skills.TailorStoreOptions{
		RepoRoot:        repo,
		Config:          cfg,
		StorageOverride: string(skills.TailoredStorageRepo),
	}, "systems-cli", systemsSkill); err != nil {
		t.Fatalf("WriteTailoredSkill(repo systems-cli): %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add repo systems-cli specialist")
	runGitTest(t, repo, "checkout", "-B", "feat/work", "main")

	// Tier 2: strong installed global specialist for code-review.
	writeFile(t, filepath.Join(home, ".claude", "skills", "code-reviewer", "SKILL.md"),
		"---\nname: agency-code-reviewer\ndescription: Code reviewer review correctness expert\n---\n# Code Reviewer\n")
	// Tier 3: valid fresh cached specialists for git-workflow, coordinator, and verifier.
	for _, cachedDomain := range []string{"git-workflow", "coordinator", "verifier"} {
		cachedSkill := makeValidSweepTailoredSkill(cachedDomain, pkt.Fingerprint.MaldrekVersion, pkt.Fingerprint.StackManifestHash, pkt.Fingerprint.RulesHash, freshGenAt)
		if _, err := skills.WriteTailoredSkill(skills.TailorStoreOptions{
			RepoRoot:         repo,
			Config:           cfg,
			StorageOverride:  string(skills.TailoredStorageCache),
			CacheDirOverride: cacheDir,
		}, cachedDomain, cachedSkill); err != nil {
			t.Fatalf("WriteTailoredSkill(cache %s): %v", cachedDomain, err)
		}
	}
	// Tier 4: triage remains unmatched -> tailor_required.

	writeFile(t, filepath.Join(repo, "cmd", "app", "main.go"), "package main\nfunc main() {}\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add app")

	// 1. Standard PrepareSweep: verifies Live Repo-Context Packet, Per-Task Overlay, Source column, Tailored Actions, and secret redaction.
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		CacheDirOverride: cacheDir,
		Now:              &now,
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	if rep.LiveRepoContext == nil || rep.SpecialistRouting == nil {
		t.Fatalf("expected LiveRepoContext and SpecialistRouting populated")
	}
	if strings.Contains(rep.BundleMarkdown, synthSecret) {
		t.Fatalf("SECURITY FAILURE: synthetic secret leaked into sweep bundle Markdown")
	}
	for _, want := range []string{
		"## Live Repo-Context Packet",
		"## Per-Task Focus Overlay",
		"## Coordinator Binding & Self-Recommendation",
		"## Recommended Specialist Bindings",
		"## Tailored Specialist Actions",
		"| `systems-cli` | `maldrek-tailored-systems-cli` | `repo` [tailored] |",
		"| `code-review` | `agency-code-reviewer` | `installed` |",
		"| `git-workflow` | `maldrek-tailored-git-workflow` | `cache` [tailored] |",
		"| `triage` | _tailor required_ | `tailor_required` (`unmatched`) |",
		"maldrek skills tailor-brief --domain triage --storage repo",
		"maldrek skills validate --domain triage -- ",
	} {
		if !strings.Contains(rep.BundleMarkdown, want) {
			t.Errorf("bundle missing %q\n---\n%s", want, rep.BundleMarkdown)
		}
	}
	payload := rep.ToJSONPayload()
	if payload.LiveRepoContext == nil || payload.SpecialistRouting == nil {
		t.Fatalf("JSON payload missing live_repo_context or specialist_routing")
	}
	if payload.SpecialistRouting.TailorMissing != "auto" || payload.SpecialistRouting.Storage != "repo" {
		t.Errorf("JSON specialist_routing = %+v", payload.SpecialistRouting)
	}
	if len(payload.SpecialistRouting.TailorRequiredDomains) != 1 || payload.SpecialistRouting.TailorRequiredDomains[0].Domain != "triage" {
		t.Errorf("expected only triage in tailor_required_domains, got %+v", payload.SpecialistRouting.TailorRequiredDomains)
	}

	// 2. --no-skills omits LiveRepoContext and all specialist/context sections.
	repNoSkills, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		IncludeSkills:    Bool(false),
		CacheDirOverride: cacheDir,
		Now:              &now,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(--no-skills): %v", err)
	}
	if repNoSkills.LiveRepoContext != nil || repNoSkills.SpecialistRouting != nil {
		t.Errorf("expected nil LiveRepoContext and SpecialistRouting when IncludeSkills=false")
	}
	for _, forbidden := range []string{"## Live Repo-Context Packet", "## Per-Task Focus Overlay", "## Tailored Specialist Actions"} {
		if strings.Contains(repNoSkills.BundleMarkdown, forbidden) {
			t.Errorf("--no-skills bundle should omit %q", forbidden)
		}
	}

	// 3. --pre-commit mode embeds Live Repo-Context Packet, Per-Task Focus Overlay, and Tailored Specialist Actions.
	writeFile(t, filepath.Join(repo, "cmd", "app", "main.go"), "package main\nfunc main() { println(\"ok\") }\n")
	pcRep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		PreCommit:        true,
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		CacheDirOverride: cacheDir,
		Now:              &now,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(--pre-commit): %v", err)
	}
	if pcRep.LiveRepoContext == nil || pcRep.SpecialistRouting == nil {
		t.Fatalf("pre-commit expected LiveRepoContext and SpecialistRouting")
	}
	for _, want := range []string{"## Live Repo-Context Packet", "## Per-Task Focus Overlay", "## Tailored Specialist Actions"} {
		if !strings.Contains(pcRep.BundleMarkdown, want) {
			t.Errorf("pre-commit bundle missing %q", want)
		}
	}

	// 4. --baseline mode embeds Live Repo-Context Packet and Tailored Specialist Actions + chunk routing cache.
	baseRep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		CacheDirOverride: cacheDir,
		Now:              &now,
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep: %v", err)
	}
	if baseRep.LiveRepoContext == nil || baseRep.ToJSONPayload().LiveRepoContext == nil {
		t.Fatalf("baseline expected LiveRepoContext in report and JSON payload")
	}
	if !strings.Contains(baseRep.BundleMarkdown, "## Live Repo-Context Packet") {
		t.Errorf("baseline bundle missing Live Repo-Context Packet")
	}

	// 5. S4-F2 / S4-F3 / S4-F4 / S4-F5: Markdown injection escaping, shell-quoted validate path,
	//    URL userinfo redaction, and accurate invalid_repo_skill domain attribution.
	t.Run("render_hardening_quoting_escaping_redaction_and_attribution", func(t *testing.T) {
		craftedPkt := &skills.RepoContextPacket{
			Languages: []string{"Go <!-- comment"},
			Runtimes:  []string{"go 1.24 <!-- unclosed"},
			Manifests: []skills.ManifestSummary{{
				Path:      "go.mod",
				Ecosystem: "Go",
				Runtime:   "go 1.24 [evil](https://evil.example)",
				KeyDeps:   []string{"dep<!--comment", "[link](https://evil.example)"},
			}},
			Policy: skills.RepoPolicyCues{
				Mode:              "project",
				Profile:           "standard",
				OrchestrationMode: "subagents",
				DefaultBranch:     "main",
				PushPolicy:        "every-commit",
			},
			Fingerprint: skills.TailorFingerprint{
				MaldrekVersion:    "1.1.0",
				StackManifestHash: strings.Repeat("a", 64),
				RulesHash:         strings.Repeat("b", 64),
			},
		}
		liveLines := strings.Join(renderLiveRepoContextLines(craftedPkt), "\n")
		// Every untrusted runtime/dep must be wrapped inside backticks so `<!--` / `[link](...)` cannot execute as raw Markdown/HTML.
		if !strings.Contains(liveLines, "`go 1.24 <!-- unclosed`") ||
			!strings.Contains(liveLines, "`dep<!--comment`") ||
			!strings.Contains(liveLines, "`[link](https://evil.example)`") ||
			!strings.Contains(liveLines, "push_policy=`every-commit`") {
			t.Errorf("Live Repo-Context Packet did not wrap untrusted fields / include push_policy:\n%s", liveLines)
		}

		mixedSR := &skills.DiffSkillRouting{
			OrchestrationMode:       "subagents",
			RequireSpecialistSkills: false,
			TailorMissing:           "auto",
			Storage:                 "repo",
			PauseRequired:           true,
			UnmatchedDomains:        []string{"backend", "triage"},
			Domains: []skills.DomainSkillMatch{
				{Domain: "backend", Source: "tailor_required", TailorReason: "invalid_repo_skill"},
				{Domain: "triage", Source: "tailor_required", TailorReason: "unmatched"},
			},
			TailorRequiredDomains: []skills.TailorRequiredDomain{{
				Domain:           "backend",
				Reason:           "invalid_repo_skill",
				Storage:          "repo",
				TargetPath:       "/tmp/my repo/$(id)/SKILL.md",
				BriefCommand:     "maldrek skills tailor-brief --domain backend --storage repo",
				ValidationErrors: []string{"poisoned <!-- comment [evil](https://evil.example)"},
			}},
		}
		bindText := strings.Join(renderSpecialistBindingsLines(mixedSR), "\n")
		if strings.Contains(bindText, "tok_secret") {
			t.Errorf("catalog URL userinfo leaked into bindings Markdown:\n%s", bindText)
		}
		if !strings.Contains(bindText, "fail-closed `invalid_repo_skill` detected for domain(s): `backend`") ||
			strings.Contains(bindText, "for domain(s): `backend`, `triage`") ||
			strings.Contains(bindText, "under `require_specialist_skills = true`") {
			t.Errorf("invalid_repo_skill pause message misattributed domains or inaccurately cited require_specialist_skills:\n%s", bindText)
		}
		actText := strings.Join(renderTailoredSpecialistActionsLines(mixedSR), "\n")
		if !strings.Contains(actText, "maldrek skills validate --domain backend -- '/tmp/my repo/$(id)/SKILL.md'") {
			t.Errorf("validate command missing '--domain ... -- <quotedPath>':\n%s", actText)
		}
		if !strings.Contains(actText, "`poisoned <!-- comment [evil](https://evil.example)`") {
			t.Errorf("ValidationErrors not wrapped in inline code:\n%s", actText)
		}

		// S4-F4: Baseline chunk specialist summary redacts single-token URL userinfo in skill names.
		chunkSummary := formatChunkSpecialistsSummary(&skills.DiffSkillRouting{
			Domains: []skills.DomainSkillMatch{{
				Domain:  "backend",
				Matched: true,
				TailoredSkill: &skills.TailoredSkillBinding{
					Name: "https://chunk_secret_tok@example.com/skill",
				},
			}},
		})
		if strings.Contains(chunkSummary, "chunk_secret_tok") {
			t.Errorf("formatChunkSpecialistsSummary leaked URL userinfo: %q", chunkSummary)
		}
	})
}

func TestPrepareSweepDedupPrescreenAdvisoryStandardAndPreCommit(t *testing.T) {
	t.Parallel()

	home, repo := initProjectRepo(t, t.TempDir(), nil)
	baseHelper := `package metrics

func SummarizeBucketCounts(buckets []int, floorVal int, ceilVal int) int {
	total := 0
	for _, count := range buckets {
		if count >= floorVal && count <= ceilVal {
			total += count
		}
	}
	if total > 1000 {
		total = 1000 + (total-1000)/2
	}
	return total
}
`
	writeFile(t, filepath.Join(repo, "pkg", "metrics", "base.go"), baseHelper)
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "pkg", "metrics", "base.go"), baseHelper)
	runGitTest(t, repo, "add", "pkg/metrics/base.go")
	runGitTest(t, repo, "commit", "-m", "add base helper on main")
	runGitTest(t, repo, "checkout", "feat/work")
	runGitTest(t, repo, "merge", "--no-ff", "main", "-m", "sync base helper")

	dupHelper := `package reporting

func AggregateSeriesValues(series []int, minVal int, maxVal int) int {
	sum := 0
	for _, val := range series {
		if val >= minVal && val <= maxVal {
			sum += val
		}
	}
	if sum > 1000 {
		sum = 1000 + (sum-1000)/2
	}
	return sum
}
`
	assertDedupSweep := func(label string, preCommit bool) {
		t.Helper()
		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			PreCommit:     preCommit,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(%s dedup) failed: %v", label, err)
		}
		if !rep.OK {
			t.Fatalf("%s dedup WARN must NOT fail sweep-prep: checks=%+v", label, rep.Checks)
		}
		if rep.PerformanceAuditRequired {
			t.Errorf("%s dedup_prescreen WARN must NOT escalate PerformanceAuditRequired=true: triggers=%+v", label, rep.PerformanceTriggers)
		}
		if chk, ok := findCheck(rep.Checks, "dedup_prescreen"); !ok || chk.Status != checks.StatusWarn {
			t.Errorf("%s expected dedup_prescreen WARN, got %+v (found=%v)", label, chk, ok)
		}
		if !strings.Contains(rep.BundleMarkdown, "## Static Pre-Screens") ||
			!strings.Contains(rep.BundleMarkdown, prescreens.DedupRuleType2Normalized) {
			t.Errorf("%s bundle missing Static Pre-Screens dedup finding:\n%s", label, rep.BundleMarkdown)
		}
	}

	// 1. Pre-commit mode with uncommitted clone: WARN only, OK=true, never escalates performance_audit_required.
	writeFile(t, filepath.Join(repo, "pkg", "reporting", "dup.go"), dupHelper)
	assertDedupSweep("pre-commit", true)

	// 2. Standard committed sweep-prep with committed clone: WARN only, OK=true, no perf escalation.
	runGitTest(t, repo, "add", "pkg/reporting/dup.go")
	runGitTest(t, repo, "commit", "-m", "commit renamed clone")
	assertDedupSweep("standard", false)
}

func TestPrepareSweepSimplifyDiffScopeAndBaseline(t *testing.T) {
	t.Parallel()

	secret := "ghp_" + strings.Repeat("Z9y8X7w6V5", 4)
	tmp := t.TempDir()
	home, repo := initProjectRepo(t, tmp, nil)

	// Install strong refactoring & triage skills in home so routing binds cleanly.
	writeFile(t, filepath.Join(home, ".claude", "skills", "refactor-expert", "SKILL.md"),
		"---\nname: agency-refactoring-expert\ndescription: Refactoring simplification deduplication complexity reduction specialist.\n---\n# Refactoring\n")
	writeFile(t, filepath.Join(home, ".claude", "skills", "triage-expert", "SKILL.md"),
		"---\nname: agency-reality-checker\ndescription: Reality checker evidence verification QA specialist for independent triage.\n---\n# Reality Checker\n")

	baseCode := `package calc

func BaseAggregate(items []int, low, high int) int {
	total := 0
	for _, v := range items {
		if v >= low && v <= high {
			total += v
		}
	}
	if total > 500 {
		total = 500 + (total-500)/2
	}
	return total
}
`
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "pkg", "calc", "base.go"), baseCode)
	runGitTest(t, repo, "add", "pkg/calc/base.go")
	runGitTest(t, repo, "commit", "-m", "add base calc")

	runGitTest(t, repo, "checkout", "feat/work")
	runGitTest(t, repo, "merge", "--no-ff", "main", "-m", "sync main")

	featureCode := `package calc

func FeatureAggregate(nums []int, minV, maxV int) int {
	sum := 0
	for _, n := range nums {
		if n >= minV && n <= maxV {
			sum += n
		}
	}
	if sum > 500 {
		sum = 500 + (sum-500)/2
	}
	return sum
}

func orphanHelperWithSecret() string {
	return "` + secret + `"
}

func deepNest(a int) int {
	if a > 0 {
		if a > 1 {
			if a > 2 {
				if a > 3 {
					if a > 4 {
						return a
					}
				}
			}
		}
	}
	return 0
}

func redundantFlag(x int) bool {
	if x > 0 {
		return true
	}
	return false
}
`
	writeFile(t, filepath.Join(repo, "pkg", "calc", "feature.go"), featureCode)
	runGitTest(t, repo, "add", "pkg/calc/feature.go")
	runGitTest(t, repo, "commit", "-m", "add feature calc")

	// 1. Diff-scoped --simplify (OwnerCheckinRequired = false)
	t.Run("diff_scoped_simplify", func(t *testing.T) {
		t.Parallel()
		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			Simplify:    true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(simplify diff) failed: %v", err)
		}
		if !rep.SimplifyMode || rep.SimplifyScope != simplify.ScopeDiff || rep.OwnerCheckinRequired {
			t.Errorf("unexpected simplify flags: mode=%v scope=%q checkin=%v", rep.SimplifyMode, rep.SimplifyScope, rep.OwnerCheckinRequired)
		}
		if rep.SimplifyReport == nil ||
			len(rep.SimplifyReport.CloneClusters) == 0 ||
			len(rep.SimplifyReport.ComplexityHotspots) == 0 ||
			len(rep.SimplifyReport.UnusedHelperCandidates) == 0 ||
			len(rep.SimplifyReport.RedundancyPatterns) == 0 {
			t.Fatalf("expected findings across all 4 detectors, got %+v", rep.SimplifyReport)
		}
		if rep.SpecialistRouting == nil {
			t.Fatalf("expected non-nil SpecialistRouting for diff-scoped --simplify")
		}
		gotDomains := make(map[string]bool, len(rep.SpecialistRouting.Domains))
		for _, d := range rep.SpecialistRouting.Domains {
			gotDomains[d.Domain] = true
		}
		for _, wantDom := range []string{"refactoring", "triage", "code-review", "systems-cli", "git-workflow"} {
			if !gotDomains[wantDom] {
				t.Errorf("diff-scoped --simplify missing required domain %q; got %+v", wantDom, rep.SpecialistRouting.Domains)
			}
		}
		for _, want := range []string{
			"## Simplification & Deduplication Candidates",
			"## Lossless Simplification Guardrails",
			"### Ranked Clone Clusters",
			"### Structural Complexity Hotspots",
			"### Zero-Caller Private Helper Candidates",
			"### Trivial Redundancy Patterns",
		} {
			if !strings.Contains(rep.BundleMarkdown, want) {
				t.Errorf("diff simplify bundle missing %q", want)
			}
		}
		if strings.Contains(rep.BundleMarkdown, secret) || strings.Contains(rep.BundleMarkdown, "Z9y8X7w6V5") {
			t.Errorf("diff simplify bundle leaked raw secret")
		}
		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(ToJSONPayload): %v", err)
		}
		payloadStr := string(payloadBytes)
		if strings.Contains(payloadStr, secret) || strings.Contains(payloadStr, "Z9y8X7w6V5") {
			t.Errorf("diff simplify JSON payload leaked raw secret")
		}
		for _, wantKey := range []string{`"simplify_mode":true`, `"simplify_scope":"diff"`, `"owner_checkin_required":false`, `"simplify_report":`} {
			if !strings.Contains(payloadStr, wantKey) {
				t.Errorf("diff simplify JSON missing %s", wantKey)
			}
		}
	})

	// 2. Scoped --simplify --scope <paths> (OwnerCheckinRequired = true)
	t.Run("paths_scoped_simplify", func(t *testing.T) {
		t.Parallel()
		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			Simplify:    true,
			ScopePaths:  []string{"pkg/calc"},
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(simplify scope) failed: %v", err)
		}
		if !rep.SimplifyMode || rep.SimplifyScope != simplify.ScopePaths || !rep.OwnerCheckinRequired {
			t.Errorf("unexpected scope simplify metadata: mode=%v scope=%q checkin=%v", rep.SimplifyMode, rep.SimplifyScope, rep.OwnerCheckinRequired)
		}
		for _, want := range []string{
			"# Scoped Simplification & Refactoring Bundle",
			"**Owner Plan Check-In Required**",
			"## Scoped File Inventory",
			"## Simplification & Deduplication Candidates",
			"## Lossless Simplification Guardrails",
		} {
			if !strings.Contains(rep.BundleMarkdown, want) {
				t.Errorf("scoped simplify bundle missing %q", want)
			}
		}
		if strings.Contains(rep.BundleMarkdown, secret) || strings.Contains(rep.BundleMarkdown, "Z9y8X7w6V5") {
			t.Errorf("scoped simplify bundle leaked raw secret")
		}
		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(scope ToJSONPayload): %v", err)
		}
		if !strings.Contains(string(payloadBytes), `"owner_checkin_required":true`) ||
			!strings.Contains(string(payloadBytes), `"simplify_scope":"paths"`) ||
			!strings.Contains(string(payloadBytes), `"pkg/calc"`) {
			t.Errorf("scoped simplify JSON missing expected fields: %s", string(payloadBytes))
		}
		if strings.Contains(string(payloadBytes), secret) {
			t.Errorf("scoped simplify JSON leaked secret")
		}
	})

	// 3. Baseline --simplify --baseline (OwnerCheckinRequired = true)
	t.Run("baseline_simplify", func(t *testing.T) {
		t.Parallel()
		rep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
			Simplify:    true,
			HomeDir:     home,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(simplify) failed: %v", err)
		}
		if !rep.SimplifyMode || rep.SimplifyScope != simplify.ScopeBaseline || !rep.OwnerCheckinRequired {
			t.Errorf("unexpected baseline simplify metadata: mode=%v scope=%q checkin=%v", rep.SimplifyMode, rep.SimplifyScope, rep.OwnerCheckinRequired)
		}
		if rep.SimplifyReport == nil || len(rep.SimplifyReport.ComplexityHotspots) == 0 {
			t.Errorf("expected complexity hotspots in baseline simplify report: %+v", rep.SimplifyReport)
		}
		if rep.SpecialistRouting == nil || len(rep.SpecialistRouting.Domains) < 3 ||
			rep.SpecialistRouting.Domains[0].Domain != "coordinator" ||
			rep.SpecialistRouting.Domains[1].Domain != "refactoring" ||
			rep.SpecialistRouting.Domains[2].Domain != "triage" {
			t.Errorf("expected top-level coordinator+refactoring+triage routing in baseline simplify: %+v", rep.SpecialistRouting)
		}
		// I7B-6: multi-chunk baseline simplify escalates CoordinatorRecommendation (IsBaseline: true).
		if len(rep.Chunks) > 1 {
			if rep.SpecialistRouting.CoordinatorRecommendation == nil || rep.SpecialistRouting.CoordinatorRecommendation.Phase != "escalated" {
				t.Errorf("I7B-6: expected escalated coordinator recommendation for multi-chunk baseline simplify (%d chunks), got %+v", len(rep.Chunks), rep.SpecialistRouting.CoordinatorRecommendation)
			}
		}
		for _, want := range []string{
			"**Owner Plan Check-In Required**",
			"## Simplification & Deduplication Candidates",
			"## Simplification Specialist Bindings",
			"## Lossless Simplification Guardrails",
			"## Chunk Dispatch Plan",
		} {
			if !strings.Contains(rep.BundleMarkdown, want) {
				t.Errorf("baseline simplify bundle missing %q", want)
			}
		}
		if strings.Contains(rep.BundleMarkdown, secret) {
			t.Errorf("baseline simplify bundle leaked secret")
		}
		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(baseline ToJSONPayload): %v", err)
		}
		if !strings.Contains(string(payloadBytes), `"simplify_mode":true`) ||
			!strings.Contains(string(payloadBytes), `"simplify_scope":"baseline"`) ||
			!strings.Contains(string(payloadBytes), `"owner_checkin_required":true`) {
			t.Errorf("baseline simplify JSON missing expected fields: %s", string(payloadBytes))
		}
		guardrails := strings.Join(renderLosslessGuardrailsSection(true), "\n")
		if !strings.Contains(guardrails, "path/root containment") || strings.Contains(guardrails, "os.Root") {
			t.Errorf("renderLosslessGuardrailsSection must use language-agnostic path/root containment without os.Root: %s", guardrails)
		}
	})

	// 4. Fail-closed mutual-exclusion & scope validation errors.
	t.Run("mutual_exclusion_and_bad_scope_fail_closed", func(t *testing.T) {
		t.Parallel()
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{ScopePaths: []string{"pkg/calc"}}); err == nil {
			t.Errorf("--scope without --simplify must fail closed")
		}
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{Simplify: true, PreCommit: true}); err == nil {
			t.Errorf("--simplify with --pre-commit must fail closed")
		}
		if _, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{Simplify: true, ScopePaths: []string{"pkg/calc"}}); err == nil {
			t.Errorf("--baseline with --scope must fail closed")
		}
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{Simplify: true, ScopePaths: []string{"../escape"}, HomeDir: home, DiskUsageFn: ampleDisk}); err == nil {
			t.Errorf("traversal --scope must fail closed")
		}
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{Simplify: true, ScopePaths: []string{"pkg/missing.go"}, HomeDir: home, DiskUsageFn: ampleDisk}); err == nil {
			t.Errorf("nonexistent --scope must fail closed")
		}
	})

	// 5. ModeExcluded fails closed before touching repo/git/scope paths.
	t.Run("mode_excluded_fails_closed", func(t *testing.T) {
		t.Parallel()
		exclHome := t.TempDir()
		exclDir := t.TempDir()
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: exclHome})
		if err != nil {
			t.Fatal(err)
		}
		ucOpts := config.DefaultUserConfigInitOptions()
		ucOpts.ExcludePaths = []string{exclDir}
		ucOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
			t.Fatal(err)
		}
		for _, fn := range []func() error{
			func() error {
				_, e := PrepareSweep(context.Background(), exclDir, SweepOptions{Simplify: true, HomeDir: exclHome})
				return e
			},
			func() error {
				_, e := PrepareSweep(context.Background(), exclDir, SweepOptions{Simplify: true, ScopePaths: []string{"nonexistent"}, HomeDir: exclHome})
				return e
			},
			func() error {
				_, e := PrepareBaselineSweep(context.Background(), exclDir, BaselineOptions{Simplify: true, HomeDir: exclHome})
				return e
			},
		} {
			err := fn()
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "excluded") {
				t.Errorf("ModeExcluded expected excluded error, got %v", err)
			}
		}
	})

	// 6. Round 2 S3-R1-7 & S3-R1-10: Secret redaction in paths/symbols/ScopePaths and safe RenderHandoffBundle SimplifyScope rendering.
	t.Run("secret_in_paths_symbols_and_adversarial_simplify_scope_rendering", func(t *testing.T) {
		t.Parallel()
		secPath := "pkg/secret_" + secret + ".go"
		secSym := "fn_" + secret
		rawSimp := &simplify.SimplifyReport{
			ScopeKind:             simplify.ScopePaths,
			ScopePaths:            []string{secPath},
			ScannedFiles:          []string{secPath},
			ScannedFileCount:      1,
			TotalRepoFilesScanned: 1,
			CloneClusters: []prescreens.CloneCluster{{
				CloneType:  prescreens.CloneType1Exact,
				Partition:  prescreens.PartitionProd,
				TokenCount: 60,
				LineCount:  10,
				Occurrences: []prescreens.CloneOccurrence{
					{Path: secPath, StartLine: 1, EndLine: 10, TokenCount: 60},
					{Path: "pkg/peer_" + secret + ".go", StartLine: 1, EndLine: 10, TokenCount: 60},
				},
				Snippet: `k := "` + secret + `"`,
			}},
			ComplexityHotspots: []simplify.ComplexityHotspot{{
				Path:   secPath,
				Symbol: secSym,
				Reason: "nesting >= 5",
			}},
			UnusedHelperCandidates: []simplify.UnusedHelperCandidate{{
				Path:                 secPath,
				Symbol:               secSym,
				Line:                 2,
				VerifyBeforeDeleting: true,
				Note:                 simplify.UnusedHelperNote,
			}},
			RedundancyPatterns: []simplify.RedundancyPattern{{
				RuleID:  simplify.RuleRedundantBoolReturn,
				Path:    secPath,
				Summary: "redundant",
			}},
		}

		// renderSimplifyScopeBundle must redact ScopePaths, ScannedFiles, candidate loc, and Symbol.
		scopedMD := renderSimplifyScopeBundle(simplifyScopeRenderInput{
			Mode:           "project",
			Branch:         "feat/work",
			HeadSHA:        "abc1234",
			SimplifyReport: rawSimp,
		})
		if strings.Contains(scopedMD, secret) || strings.Contains(scopedMD, "Z9y8X7w6V5") {
			t.Fatalf("renderSimplifyScopeBundle leaked secret in ScopePaths/ScannedFiles/Path/Symbol:\n%s", scopedMD)
		}

		// SweepPrepReport.ToJSONPayload and BaselineSweepReport.ToJSONPayload must redact SimplifyScopePaths.
		swRep := &SweepPrepReport{
			SimplifyMode:         true,
			SimplifyScope:        simplify.ScopePaths,
			SimplifyScopePaths:   []string{secPath},
			OwnerCheckinRequired: true,
			SimplifyReport:       rawSimp,
		}
		if b, err := json.Marshal(swRep.ToJSONPayload()); err != nil {
			t.Fatal(err)
		} else if strings.Contains(string(b), secret) || strings.Contains(string(b), "Z9y8X7w6V5") {
			t.Fatalf("SweepPrepReport.ToJSONPayload leaked secret in SimplifyScopePaths/SimplifyReport: %s", string(b))
		}
		baseRep := &BaselineSweepReport{
			SimplifyMode:         true,
			SimplifyScope:        simplify.ScopeBaseline,
			SimplifyScopePaths:   []string{secPath},
			OwnerCheckinRequired: true,
			SimplifyReport:       rawSimp,
		}
		if b, err := json.Marshal(baseRep.ToJSONPayload()); err != nil {
			t.Fatal(err)
		} else if strings.Contains(string(b), secret) || strings.Contains(string(b), "Z9y8X7w6V5") {
			t.Fatalf("BaselineSweepReport.ToJSONPayload leaked secret in SimplifyScopePaths/SimplifyReport: %s", string(b))
		}

		// S3-R1-10: RenderHandoffBundle with empty SimplifyScope defaults to `simplify_scope = diff` in Owner Check-In notice.
		emptyScopeMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:                 "project",
			Branch:               "feat/work",
			BaseRef:              "main",
			BaseSHA:              "1111111",
			HeadSHA:              "2222222",
			SimplifyMode:         true,
			SimplifyScope:        "",
			OwnerCheckinRequired: true,
		})
		if !strings.Contains(emptyScopeMD, "`simplify_scope = diff`") {
			t.Errorf("RenderHandoffBundle with empty SimplifyScope must render `simplify_scope = diff` in notice:\n%s", emptyScopeMD)
		}
		if strings.Contains(emptyScopeMD, "`simplify_scope = `") {
			t.Errorf("RenderHandoffBundle emitted empty simplify_scope in Owner Check-In notice:\n%s", emptyScopeMD)
		}

		// S3-R1-10: RenderHandoffBundle with adversarial SimplifyScope (backticks, newline, secret) escapes and redacts safely.
		advScope := "paths` )\n# INJECTED_HEADING\n" + secret
		advMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:                 "project",
			Branch:               "feat/work",
			BaseRef:              "main",
			BaseSHA:              "1111111",
			HeadSHA:              "2222222",
			SimplifyMode:         true,
			SimplifyScope:        advScope,
			OwnerCheckinRequired: true,
		})
		if strings.Contains(advMD, secret) || strings.Contains(advMD, "Z9y8X7w6V5") {
			t.Errorf("RenderHandoffBundle leaked secret from SimplifyScope:\n%s", advMD)
		}
		if strings.Contains(advMD, "\n# INJECTED_HEADING") {
			t.Errorf("RenderHandoffBundle allowed newline Markdown heading injection via SimplifyScope:\n%s", advMD)
		}
	})

	// 7. Round 3 S3-R2-3: End-to-end secret-bearing filename redaction across Markdown and JSON
	// for PrepareSweep(Simplify), PrepareSweep(Simplify + ScopePaths), PrepareBaselineSweep(Simplify),
	// and RenderPreCommitBundle with IncludeSkills enabled.
	t.Run("r2_3_secret_paths", func(t *testing.T) {
		t.Parallel()
		secFrag := "K7m8N9p0Q1"
		secTok := "ghp_" + strings.Repeat(secFrag, 4)
		secTmp := t.TempDir()
		secHome, secRepo := initProjectRepo(t, secTmp, nil)

		writeFile(t, filepath.Join(secHome, ".claude", "skills", "refactor-expert", "SKILL.md"),
			"---\nname: agency-refactoring-expert\ndescription: Refactoring simplification deduplication complexity reduction specialist.\n---\n# Refactoring\n")
		writeFile(t, filepath.Join(secHome, ".claude", "skills", "triage-expert", "SKILL.md"),
			"---\nname: agency-reality-checker\ndescription: Reality checker evidence verification QA specialist for independent triage.\n---\n# Reality Checker\n")

		// Use `src/t_<secret>/auth_cache.go` and `src/t_<secret>/peer.go` (single token per path to stay
		// well under Windows MAX_PATH, with `src/` prefix so baselineSubsystemKey emits `src/t_<secret>`)
		// so Subsystem, Files, ReviewableFiles, SecurityTriggers (auth), PerformanceTriggers (cache),
		// SpecialistRouting.Domains[*].Files, PrescreenFindings (dedup), and SimplifyReport all receive
		// the secret-bearing path.
		secDir := "src/t_" + secTok
		secRelPath := secDir + "/auth_cache.go"
		peerRelPath := secDir + "/peer.go"
		dirtyRelPath := "d_" + secTok + ".txt"

		runGitTest(t, secRepo, "checkout", "main")
		writeFile(t, filepath.Join(secRepo, filepath.FromSlash(peerRelPath)), baseCode)
		runGitTest(t, secRepo, "add", peerRelPath)
		runGitTest(t, secRepo, "commit", "-m", "add base peer")

		runGitTest(t, secRepo, "checkout", "feat/work")
		runGitTest(t, secRepo, "merge", "--no-ff", "main", "-m", "sync main")
		writeFile(t, filepath.Join(secRepo, filepath.FromSlash(secRelPath)), baseCode+"\nfunc redundantCheck(x int) bool {\n\tif x > 0 {\n\t\treturn true\n\t}\n\treturn false\n}\n")
		runGitTest(t, secRepo, "add", secRelPath)
		runGitTest(t, secRepo, "commit", "-m", "add secret-named auth cache file")

		// Leave an untracked secret-bearing file so dirty_files is also populated and redacted.
		writeFile(t, filepath.Join(secRepo, dirtyRelPath), "untracked note\n")

		assertNoLeak := func(label, text string) {
			t.Helper()
			if strings.Contains(text, secTok) || strings.Contains(text, secFrag) {
				t.Errorf("%s leaked raw secret-bearing filename token", label)
			}
		}

		// (a) PrepareSweep(Simplify: true, IncludeSkills: true)
		diffRep, err := PrepareSweep(context.Background(), secRepo, SweepOptions{
			Simplify:      true,
			IncludeSkills: Bool(true),
			SkipChecks:    true,
			HomeDir:       secHome,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(simplify diff): %v", err)
		}
		if len(diffRep.ReviewableFiles) == 0 || len(diffRep.SecurityTriggers) == 0 ||
			len(diffRep.PerformanceTriggers) == 0 || len(diffRep.DirtyFiles) == 0 ||
			diffRep.SpecialistRouting == nil || len(diffRep.SpecialistRouting.Domains) == 0 {
			t.Fatalf("expected non-empty reviewable/triggers/dirty/routing surfaces, got rev=%d sec=%d perf=%d dirty=%d routing=%+v",
				len(diffRep.ReviewableFiles), len(diffRep.SecurityTriggers), len(diffRep.PerformanceTriggers), len(diffRep.DirtyFiles), diffRep.SpecialistRouting)
		}
		assertNoLeak("PrepareSweep(Simplify) Markdown", diffRep.BundleMarkdown)
		diffJSON, err := json.Marshal(diffRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(diffRep): %v", err)
		}
		assertNoLeak("PrepareSweep(Simplify) JSON", string(diffJSON))

		// (b) PrepareSweep(Simplify: true, ScopePaths: [secDir], IncludeSkills: true)
		scopeRep, err := PrepareSweep(context.Background(), secRepo, SweepOptions{
			Simplify:      true,
			ScopePaths:    []string{secDir},
			IncludeSkills: Bool(true),
			SkipChecks:    true,
			HomeDir:       secHome,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(simplify scope): %v", err)
		}
		if scopeRep.SpecialistRouting == nil || len(scopeRep.SpecialistRouting.Domains) == 0 || len(scopeRep.DirtyFiles) == 0 {
			t.Fatalf("expected non-empty scope routing and dirty files")
		}
		assertNoLeak("PrepareSweep(Simplify+Scope) Markdown", scopeRep.BundleMarkdown)
		scopeJSON, err := json.Marshal(scopeRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(scopeRep): %v", err)
		}
		assertNoLeak("PrepareSweep(Simplify+Scope) JSON", string(scopeJSON))

		// (c) PrepareBaselineSweep(Simplify: true, IncludeSkills: true)
		baseRep, err := PrepareBaselineSweep(context.Background(), secRepo, BaselineOptions{
			Simplify:      true,
			IncludeSkills: Bool(true),
			SkipChecks:    true,
			HomeDir:       secHome,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(simplify): %v", err)
		}
		if len(baseRep.Chunks) == 0 || baseRep.SpecialistRouting == nil || len(baseRep.DirtyFiles) == 0 {
			t.Fatalf("expected non-empty baseline chunks, routing, and dirty files")
		}
		hasSecretSubsystem := false
		for _, ch := range baseRep.Chunks {
			if strings.Contains(ch.Subsystem, secTok) {
				hasSecretSubsystem = true
				break
			}
		}
		if !hasSecretSubsystem {
			t.Fatalf("expected at least one baseline chunk Subsystem to contain secret token before redaction, got %+v", baseRep.Chunks)
		}
		assertNoLeak("PrepareBaselineSweep(Simplify) Markdown", baseRep.BundleMarkdown)
		baseJSON, err := json.Marshal(baseRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(baseRep): %v", err)
		}
		assertNoLeak("PrepareBaselineSweep(Simplify) JSON", string(baseJSON))

		// (d) RenderPreCommitBundle with secret-bearing BlockedFiles and triggers
		pcMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:                     "project",
			Branch:                   "feat/work",
			BaseRef:                  "main",
			BaseSHA:                  "1111111",
			HeadSHA:                  "2222222",
			SecurityAuditEnabled:     true,
			SecurityAuditRequired:    true,
			SecurityTriggers:         []skills.SecurityTrigger{{Category: "auth_crypto", Path: secRelPath, Reasons: []string{"path " + secRelPath}}},
			PerformanceAuditEnabled:  true,
			PerformanceAuditRequired: true,
			PerformanceTriggers:      []skills.PerformanceTrigger{{Category: "db_query", Path: secRelPath, Reasons: []string{"path " + secRelPath}}},
			ReviewableFiles:          []ChangedFile{{Status: "R100", Path: secRelPath, OldPath: String(peerRelPath)}},
			BlockedFiles:             []string{".env." + secTok},
		})
		assertNoLeak("RenderPreCommitBundle Markdown", pcMD)
	})

	setupAutoSweepCalcRepo := func(t *testing.T, mutCfg func(*config.Config), commitMsg, label string) (string, string, *SweepPrepReport) {
		t.Helper()
		caseHome, caseRepo := initProjectRepo(t, t.TempDir(), mutCfg)
		installTestSkills(t, caseHome)
		writeFile(t, filepath.Join(caseHome, ".claude", "skills", "refactor-expert", "SKILL.md"),
			"---\nname: agency-refactoring-expert\ndescription: Refactoring simplification deduplication complexity reduction specialist.\n---\n# Refactoring\n")

		runGitTest(t, caseRepo, "checkout", "main")
		writeFile(t, filepath.Join(caseRepo, "pkg", "calc", "base.go"), baseCode)
		runGitTest(t, caseRepo, "add", "pkg/calc/base.go")
		runGitTest(t, caseRepo, "commit", "-m", "add base calc")

		runGitTest(t, caseRepo, "checkout", "feat/work")
		runGitTest(t, caseRepo, "merge", "--no-ff", "main", "-m", "sync main")
		cleanFeature := strings.ReplaceAll(featureCode, secret, "clean_token")
		writeFile(t, filepath.Join(caseRepo, "pkg", "calc", "feature.go"), cleanFeature)
		runGitTest(t, caseRepo, "add", "pkg/calc/feature.go")
		runGitTest(t, caseRepo, "commit", "-m", commitMsg)

		rep, err := PrepareSweep(context.Background(), caseRepo, SweepOptions{
			Simplify:    false,
			HomeDir:     caseHome,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(%s) failed: %v", label, err)
		}
		return caseHome, caseRepo, rep
	}

	// 8. Automatic diff-scoped simplification trigger (`simplify.auto_sweep = true`)
	// on a diff containing clones, hotspots, unused helpers, and redundancies.
	t.Run("auto_sweep_triggers_on_diff_candidates", func(t *testing.T) {
		t.Parallel()
		_, _, rep := setupAutoSweepCalcRepo(t, nil, "add feature calc with simplification candidates", "auto_sweep")
		if !rep.OK {
			t.Fatalf("auto_sweep should keep OK=true: checks=%+v", rep.Checks)
		}
		if !rep.SimplifyEnabled || !rep.SimplifyRequired || rep.SimplifyMode || rep.OwnerCheckinRequired {
			t.Errorf("unexpected auto_sweep flags: enabled=%v required=%v mode=%v checkin=%v",
				rep.SimplifyEnabled, rep.SimplifyRequired, rep.SimplifyMode, rep.OwnerCheckinRequired)
		}
		if rep.SimplifyScope != simplify.ScopeDiff {
			t.Errorf("expected SimplifyScope=%q, got %q", simplify.ScopeDiff, rep.SimplifyScope)
		}
		if len(rep.SimplifyTriggers) == 0 || rep.SimplifyReport == nil {
			t.Fatalf("expected non-empty SimplifyTriggers and non-nil SimplifyReport, got triggers=%v report=%v",
				rep.SimplifyTriggers, rep.SimplifyReport)
		}
		joinedTriggers := strings.Join(rep.SimplifyTriggers, ", ")
		for _, wantTrig := range []string{
			"clone_clusters (",
			"complexity_hotspots (",
			"unused_helpers (",
			"redundancy_patterns (",
			"dedup_prescreen (",
		} {
			if !strings.Contains(joinedTriggers, wantTrig) {
				t.Errorf("expected SimplifyTriggers %q to contain %q", joinedTriggers, wantTrig)
			}
		}

		for _, wantMD := range []string{
			"- **Simplification:** **REQUIRED** (triggers:",
			"## Simplification Trigger",
			"## Simplification & Deduplication Candidates",
			"## Lossless Simplification Guardrails",
			"simplification=true",
			"- **Simplification Focus:**",
		} {
			if !strings.Contains(rep.BundleMarkdown, wantMD) {
				t.Errorf("auto_sweep bundle missing %q", wantMD)
			}
		}
		if strings.Contains(rep.BundleMarkdown, "**Owner Plan Check-In Required**") {
			t.Errorf("diff-scoped auto_sweep must not require owner plan check-in")
		}

		if rep.SpecialistRouting == nil {
			t.Fatalf("expected SpecialistRouting to be populated")
		}
		hasCodeReview := false
		hasRefactoring := false
		for _, d := range rep.SpecialistRouting.Domains {
			if d.Domain == "code-review" {
				hasCodeReview = true
			}
			if d.Domain == "refactoring" {
				hasRefactoring = true
			}
		}
		if !hasCodeReview || !hasRefactoring {
			t.Errorf("expected SpecialistRouting to bind both code-review and refactoring, got domains=%+v", rep.SpecialistRouting.Domains)
		}

		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(auto_sweep): %v", err)
		}
		payloadStr := string(payloadBytes)
		for _, wantKey := range []string{
			`"simplify_enabled":true`,
			`"simplify_required":true`,
			`"simplify_triggers":[`,
			`"simplify_scope":"diff"`,
			`"simplify_report":{`,
		} {
			if !strings.Contains(payloadStr, wantKey) {
				t.Errorf("auto_sweep JSON missing %s in %s", wantKey, payloadStr)
			}
		}
		if strings.Contains(payloadStr, `"simplify_mode":true`) {
			t.Errorf("auto_sweep JSON must not set simplify_mode=true")
		}
	})

	// 9. Clean minimal diff with auto_sweep = true produces zero candidates and omits refactoring.
	t.Run("auto_sweep_clean_diff_zero_candidates", func(t *testing.T) {
		t.Parallel()
		cleanHome, cleanRepo := initProjectRepo(t, t.TempDir(), nil)
		installTestSkills(t, cleanHome)
		writeFile(t, filepath.Join(cleanHome, ".claude", "skills", "refactor-expert", "SKILL.md"),
			"---\nname: agency-refactoring-expert\ndescription: Refactoring simplification deduplication complexity reduction specialist.\n---\n# Refactoring\n")

		writeFile(t, filepath.Join(cleanRepo, "pkg", "mathutil", "add.go"),
			"package mathutil\n\nfunc AddNumbers(a, b int) int {\n\treturn a + b\n}\n")
		runGitTest(t, cleanRepo, "add", "pkg/mathutil/add.go")
		runGitTest(t, cleanRepo, "commit", "-m", "add small clean helper")

		rep, err := PrepareSweep(context.Background(), cleanRepo, SweepOptions{
			Simplify:    false,
			HomeDir:     cleanHome,
			DiskUsageFn: ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(clean diff) failed: %v", err)
		}
		if !rep.OK {
			t.Fatalf("clean diff sweep should be OK: checks=%+v", rep.Checks)
		}
		if !rep.SimplifyEnabled || rep.SimplifyRequired || rep.SimplifyMode || rep.SimplifyReport != nil {
			t.Errorf("expected enabled=true required=false mode=false report=nil, got enabled=%v required=%v mode=%v report=%v",
				rep.SimplifyEnabled, rep.SimplifyRequired, rep.SimplifyMode, rep.SimplifyReport)
		}
		if len(rep.SimplifyTriggers) != 0 || rep.SimplifyScope != "" {
			t.Errorf("expected empty triggers and scope, got triggers=%v scope=%q", rep.SimplifyTriggers, rep.SimplifyScope)
		}
		if !strings.Contains(rep.BundleMarkdown, "- **Simplification:** not required (0 diff candidates)") {
			t.Errorf("clean diff bundle missing not-required Simplification summary:\n%s", rep.BundleMarkdown)
		}
		for _, forbidden := range []string{
			"## Simplification Trigger",
			"## Simplification & Deduplication Candidates",
			"## Lossless Simplification Guardrails",
			"- **Simplification Focus:**",
		} {
			if strings.Contains(rep.BundleMarkdown, forbidden) {
				t.Errorf("clean diff bundle must not contain %q", forbidden)
			}
		}
		if rep.SpecialistRouting == nil {
			t.Fatalf("expected SpecialistRouting")
		}
		for _, d := range rep.SpecialistRouting.Domains {
			if d.Domain == "refactoring" {
				t.Errorf("clean diff must not add refactoring domain: %+v", rep.SpecialistRouting.Domains)
			}
		}
		payloadBytes, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(clean diff): %v", err)
		}
		payloadStr := string(payloadBytes)
		if !strings.Contains(payloadStr, `"simplify_enabled":true`) ||
			!strings.Contains(payloadStr, `"simplify_required":false`) ||
			!strings.Contains(payloadStr, `"simplify_triggers":[]`) {
			t.Errorf("unexpected clean diff JSON simplify fields: %s", payloadStr)
		}
		if strings.Contains(payloadStr, `"simplify_report"`) {
			t.Errorf("clean diff JSON must omit simplify_report: %s", payloadStr)
		}
	})

	// 10. light profile (default auto_sweep = false) and explicit auto_sweep = false skip auto-simplify,
	// while explicit --simplify still overrides and runs.
	t.Run("auto_sweep_disabled_light_and_explicit_false_with_flag_override", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			mutCfg func(*config.Config)
		}{
			{
				name: "light_profile_default",
				mutCfg: func(c *config.Config) {
					lightCfg, err := config.DefaultConfigForProfile("light")
					if err != nil {
						t.Fatalf("light default config: %v", err)
					}
					*c = *lightCfg
					c.Bar.RequireTestsDocParity = false
					c.Hygiene.MinFreeDiskGB = 0
					c.Git.DefaultBranch = "main"
				},
			},
			{
				name: "standard_explicit_auto_sweep_false",
				mutCfg: func(c *config.Config) {
					c.Simplify.AutoSweep = false
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				// Normal sweep with auto_sweep disabled must skip simplify entirely.
				caseHome, caseRepo, rep := setupAutoSweepCalcRepo(t, tc.mutCfg, "add feature calc", tc.name)
				if rep.SimplifyEnabled || rep.SimplifyRequired || rep.SimplifyMode || rep.SimplifyReport != nil {
					t.Errorf("%s: expected simplify disabled, got enabled=%v required=%v mode=%v report=%v",
						tc.name, rep.SimplifyEnabled, rep.SimplifyRequired, rep.SimplifyMode, rep.SimplifyReport)
				}
				if len(rep.SimplifyTriggers) != 0 {
					t.Errorf("%s: expected empty SimplifyTriggers, got %v", tc.name, rep.SimplifyTriggers)
				}
				if !strings.Contains(rep.BundleMarkdown, "- **Simplification:** disabled (`simplify.auto_sweep = false`)") {
					t.Errorf("%s: missing disabled Simplification summary line", tc.name)
				}
				if rep.SpecialistRouting != nil {
					for _, d := range rep.SpecialistRouting.Domains {
						if d.Domain == "refactoring" {
							t.Errorf("%s: disabled auto_sweep must not add refactoring domain", tc.name)
						}
					}
				}
				payloadBytes, err := json.Marshal(rep.ToJSONPayload())
				if err != nil {
					t.Fatalf("json.Marshal(%s): %v", tc.name, err)
				}
				if !strings.Contains(string(payloadBytes), `"simplify_enabled":false`) ||
					!strings.Contains(string(payloadBytes), `"simplify_required":false`) ||
					!strings.Contains(string(payloadBytes), `"simplify_triggers":[]`) {
					t.Errorf("%s: unexpected disabled JSON payload: %s", tc.name, string(payloadBytes))
				}

				// Explicit --simplify still overrides auto_sweep = false and runs full analysis.
				overrideRep, err := PrepareSweep(context.Background(), caseRepo, SweepOptions{
					Simplify:    true,
					HomeDir:     caseHome,
					DiskUsageFn: ampleDisk,
				})
				if err != nil {
					t.Fatalf("PrepareSweep(%s --simplify) failed: %v", tc.name, err)
				}
				if !overrideRep.SimplifyEnabled || !overrideRep.SimplifyRequired || !overrideRep.SimplifyMode || overrideRep.SimplifyReport == nil {
					t.Errorf("%s --simplify: expected override to run, got enabled=%v required=%v mode=%v report=%v",
						tc.name, overrideRep.SimplifyEnabled, overrideRep.SimplifyRequired, overrideRep.SimplifyMode, overrideRep.SimplifyReport)
				}
				if len(overrideRep.SimplifyTriggers) == 0 {
					t.Errorf("%s --simplify: expected non-empty SimplifyTriggers", tc.name)
				}
			})
		}
	})

	// 11. Secret redaction across auto-triggered SimplifyTriggers and SimplifyReport in Markdown & JSON.
	t.Run("auto_sweep_secret_redaction_in_triggers_and_report", func(t *testing.T) {
		t.Parallel()
		secFrag := "W3x4Y5z6A7"
		secTok := "ghp_" + strings.Repeat(secFrag, 4)

		// (a) End-to-end auto-triggered sweep on secret-bearing file & snippet.
		secHome, secRepo := initProjectRepo(t, t.TempDir(), nil)
		installTestSkills(t, secHome)
		writeFile(t, filepath.Join(secHome, ".claude", "skills", "refactor-expert", "SKILL.md"),
			"---\nname: agency-refactoring-expert\ndescription: Refactoring simplification deduplication complexity reduction specialist.\n---\n# Refactoring\n")

		secPath := "pkg/sec_" + secTok + "/dup.go"
		writeFile(t, filepath.Join(secRepo, filepath.FromSlash(secPath)),
			"package dup\n\nfunc orphanSecret() string {\n\treturn \""+secTok+"\"\n}\n\nfunc redundantCheck(x int) bool {\n\tif x > 0 {\n\t\treturn true\n\t}\n\treturn false\n}\n")
		runGitTest(t, secRepo, "add", secPath)
		runGitTest(t, secRepo, "commit", "-m", "add secret-bearing auto-simplify fixture")

		autoRep, err := PrepareSweep(context.Background(), secRepo, SweepOptions{
			Simplify:      false,
			IncludeSkills: Bool(true),
			SkipChecks:    true,
			HomeDir:       secHome,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(auto secret): %v", err)
		}
		if !autoRep.SimplifyRequired || autoRep.SimplifyMode || autoRep.SimplifyReport == nil {
			t.Fatalf("expected auto-triggered simplify with report, got required=%v mode=%v report=%v",
				autoRep.SimplifyRequired, autoRep.SimplifyMode, autoRep.SimplifyReport)
		}
		if strings.Contains(autoRep.BundleMarkdown, secTok) || strings.Contains(autoRep.BundleMarkdown, secFrag) {
			t.Errorf("auto-triggered Markdown leaked raw secret")
		}
		autoJSON, err := json.Marshal(autoRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(auto secret): %v", err)
		}
		if strings.Contains(string(autoJSON), secTok) || strings.Contains(string(autoJSON), secFrag) {
			t.Errorf("auto-triggered JSON leaked raw secret: %s", string(autoJSON))
		}
		if !strings.Contains(string(autoJSON), `"simplify_report":{`) {
			t.Errorf("auto-triggered JSON must include redacted simplify_report: %s", string(autoJSON))
		}

		// (b) Direct RenderHandoffBundle + ToJSONPayload redaction & newline neutralization on SimplifyTriggers.
		advTrigger := "clone_clusters (1) " + secTok + "\n# INJECTED_HEADING"
		md := RenderHandoffBundle(HandoffRenderInput{
			Mode:             "project",
			Branch:           "feat/work",
			BaseRef:          "main",
			BaseSHA:          "1111111",
			HeadSHA:          "2222222",
			SimplifyEnabled:  true,
			SimplifyRequired: true,
			SimplifyTriggers: []string{advTrigger},
			SimplifyReport: &simplify.SimplifyReport{
				ScopeKind: simplify.ScopeDiff,
				RedundancyPatterns: []simplify.RedundancyPattern{{
					RuleID:  simplify.RuleRedundantBoolReturn,
					Path:    secPath,
					Summary: "redundant " + secTok,
					Snippet: `s := "` + secTok + `"`,
				}},
			},
		})
		if strings.Contains(md, secTok) || strings.Contains(md, secFrag) {
			t.Errorf("RenderHandoffBundle leaked secret from SimplifyTriggers/SimplifyReport:\n%s", md)
		}
		if strings.Contains(md, "\n# INJECTED_HEADING") {
			t.Errorf("RenderHandoffBundle allowed newline heading injection via SimplifyTriggers:\n%s", md)
		}

		jsonRep := &SweepPrepReport{
			SimplifyEnabled:  true,
			SimplifyRequired: true,
			SimplifyScope:    simplify.ScopeDiff,
			SimplifyTriggers: []string{advTrigger},
			SimplifyReport: &simplify.SimplifyReport{
				ScopeKind: simplify.ScopeDiff,
				RedundancyPatterns: []simplify.RedundancyPattern{{
					RuleID:  simplify.RuleRedundantBoolReturn,
					Path:    secPath,
					Summary: "redundant " + secTok,
					Snippet: `s := "` + secTok + `"`,
				}},
			},
		}
		jb, err := json.Marshal(jsonRep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(direct SimplifyTriggers): %v", err)
		}
		if strings.Contains(string(jb), secTok) || strings.Contains(string(jb), secFrag) {
			t.Errorf("ToJSONPayload leaked secret from SimplifyTriggers/SimplifyReport: %s", string(jb))
		}
	})

	// 12. AS-R1-1 (PERF-2): Fused single-walk parity across all 4 (dedup_prescreen x auto_sweep)
	// combinations, --no-prescreens / --skip-checks, and deletion-only diffs, proving <= 1 read
	// per untouched repo file when both dedup_prescreen and auto_sweep are active.
	t.Run("fused_single_walk_and_toggle_matrix_parity", func(t *testing.T) {
		sharedClone := `package fused

func AggregateMetrics(values []int, low, high int) int {
	total := 0
	for idx, val := range values {
		if val < low {
			continue
		}
		if val > high {
			total += high + idx
		} else {
			total += val + idx
		}
		if total > 1000 {
			return total
		}
	}
	return total
}
`
		untouchedOther := `package fused

func OtherHelper(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}
`
		untouchedTest := `package fused

import "testing"

func TestUntouchedExisting(t *testing.T) {
	if OtherHelper(5, 2) != 3 {
		t.Fatal("unexpected")
	}
}
`
		setupMatrixRepo := func(t *testing.T, dedupPrescreen, autoSweep bool, deletionOnly bool) (string, string) {
			t.Helper()
			caseHome, caseRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
				cfg.Simplify.DedupPrescreen = dedupPrescreen
				cfg.Simplify.AutoSweep = autoSweep
			})
			runGitTest(t, caseRepo, "checkout", "main")
			writeFile(t, filepath.Join(caseRepo, "pkg", "peer.go"), sharedClone)
			writeFile(t, filepath.Join(caseRepo, "pkg", "other1.go"), untouchedOther)
			writeFile(t, filepath.Join(caseRepo, "pkg", "other2.go"), "package fused\n\nfunc Disposable() int { return 42 }\n")
			writeFile(t, filepath.Join(caseRepo, "tests", "existing_test.go"), untouchedTest)
			runGitTest(t, caseRepo, "add", "pkg/peer.go", "pkg/other1.go", "pkg/other2.go", "tests/existing_test.go")
			runGitTest(t, caseRepo, "commit", "-m", "add untouched baseline files")

			runGitTest(t, caseRepo, "checkout", "feat/work")
			runGitTest(t, caseRepo, "merge", "--no-ff", "main", "-m", "sync main")

			if deletionOnly {
				runGitTest(t, caseRepo, "rm", "pkg/other2.go")
				runGitTest(t, caseRepo, "commit", "-m", "delete pkg/other2.go only")
			} else {
				writeFile(t, filepath.Join(caseRepo, "pkg", "changed.go"), strings.ReplaceAll(sharedClone, "AggregateMetrics", "AggregateMetricsCopy"))
				runGitTest(t, caseRepo, "add", "pkg/changed.go")
				runGitTest(t, caseRepo, "commit", "-m", "add duplicated function in pkg/changed.go")
			}
			return caseHome, caseRepo
		}

		findCheck := func(list []checks.CheckResult, name string) (int, checks.CheckResult, bool) {
			for i, c := range list {
				if c.Name == name {
					return i, c, true
				}
			}
			return -1, checks.CheckResult{}, false
		}
		extractDedupFindings := func(all []prescreens.PrescreenFinding) []prescreens.PrescreenFinding {
			out := []prescreens.PrescreenFinding{}
			for _, f := range all {
				if f.Category == prescreens.CategoryDedup {
					out = append(out, f)
				}
			}
			return out
		}

		// (a) (dedup_prescreen=true, auto_sweep=true) -> fused single walk.
		homeTT, repoTT := setupMatrixRepo(t, true, true, false)
		walkRootTT := repoTT
		if resolved, rerr := filepath.EvalSymlinks(repoTT); rerr == nil {
			walkRootTT = resolved
		}
		walkReadsTT := make(map[string]int)
		restoreTT := prescreens.ObserveDedupRepoWalkFileReads(walkRootTT, func(relPath string) {
			walkReadsTT[relPath]++
		})
		repTT, err := PrepareSweep(context.Background(), repoTT, SweepOptions{
			IncludeSkills: Bool(false),
			HomeDir:       homeTT,
			DiskUsageFn:   ampleDisk,
		})
		restoreTT()
		if err != nil {
			t.Fatalf("PrepareSweep(true, true): %v", err)
		}
		for p, cnt := range walkReadsTT {
			if cnt > 1 {
				t.Errorf("fused PrepareSweep read untouched repo file %q %d times (want <= 1)", p, cnt)
			}
		}
		if walkReadsTT["pkg/peer.go"] != 1 {
			t.Errorf("expected pkg/peer.go to be read exactly once during fused walk, got %d (all=%v)", walkReadsTT["pkg/peer.go"], walkReadsTT)
		}
		if walkReadsTT["tests/existing_test.go"] != 0 {
			t.Errorf("expected untouched test file tests/existing_test.go to be skipped (0 reads) for prod-only diff, got %d", walkReadsTT["tests/existing_test.go"])
		}
		perfIdxTT, _, okPerfTT := findCheck(repTT.Checks, "perf_prescreen")
		dedupIdxTT, dedupCheckTT, okDedupTT := findCheck(repTT.Checks, "dedup_prescreen")
		if !okPerfTT || !okDedupTT || dedupIdxTT != perfIdxTT+1 {
			t.Fatalf("expected dedup_prescreen immediately after perf_prescreen; checks=%+v", repTT.Checks)
		}
		if dedupCheckTT.Status != checks.StatusWarn {
			t.Errorf("expected dedup_prescreen WARN in fused run, got %+v", dedupCheckTT)
		}
		fusedDedupFindings := extractDedupFindings(repTT.PrescreenFindings)
		if len(fusedDedupFindings) == 0 {
			t.Fatalf("expected non-empty dedup_prescreen findings in fused run")
		}
		if !repTT.SimplifyRequired || repTT.SimplifyReport == nil || len(repTT.SimplifyReport.CloneClusters) == 0 {
			t.Fatalf("expected fused SimplifyReport with clone clusters, got required=%v report=%+v", repTT.SimplifyRequired, repTT.SimplifyReport)
		}

		// (b) (dedup_prescreen=true, auto_sweep=false) -> standalone ScanDiffDedup parity.
		homeTF, repoTF := setupMatrixRepo(t, true, false, false)
		repTF, err := PrepareSweep(context.Background(), repoTF, SweepOptions{
			IncludeSkills: Bool(false),
			HomeDir:       homeTF,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(true, false): %v", err)
		}
		_, dedupCheckTF, okDedupTF := findCheck(repTF.Checks, "dedup_prescreen")
		if !okDedupTF {
			t.Fatalf("expected dedup_prescreen check in (true, false)")
		}
		if dedupCheckTF != dedupCheckTT {
			t.Errorf("fused dedup_prescreen check mismatch:\nfused:      %+v\nstandalone: %+v", dedupCheckTT, dedupCheckTF)
		}
		standaloneDedupFindings := extractDedupFindings(repTF.PrescreenFindings)
		if !reflect.DeepEqual(fusedDedupFindings, standaloneDedupFindings) {
			t.Errorf("fused dedup_prescreen findings mismatch:\nfused:      %+v\nstandalone: %+v", fusedDedupFindings, standaloneDedupFindings)
		}
		if repTF.SimplifyRequired || repTF.SimplifyReport != nil {
			t.Errorf("(true, false): expected simplify disabled, got required=%v report=%v", repTF.SimplifyRequired, repTF.SimplifyReport)
		}

		// (c) (dedup_prescreen=false, auto_sweep=true) -> standalone simplify parity.
		homeFT, repoFT := setupMatrixRepo(t, false, true, false)
		repFT, err := PrepareSweep(context.Background(), repoFT, SweepOptions{
			IncludeSkills: Bool(false),
			HomeDir:       homeFT,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(false, true): %v", err)
		}
		_, dedupCheckFT, okDedupFT := findCheck(repFT.Checks, "dedup_prescreen")
		if !okDedupFT || dedupCheckFT.Status != checks.StatusPass || !strings.Contains(dedupCheckFT.Detail, "skipped") {
			t.Errorf("(false, true): expected skipped dedup_prescreen check, got %+v", dedupCheckFT)
		}
		if len(extractDedupFindings(repFT.PrescreenFindings)) != 0 {
			t.Errorf("(false, true): expected 0 dedup findings")
		}
		if !repFT.SimplifyRequired || repFT.SimplifyReport == nil {
			t.Fatalf("(false, true): expected SimplifyReport")
		}
		if !reflect.DeepEqual(repTT.SimplifyReport.CloneClusters, repFT.SimplifyReport.CloneClusters) {
			t.Errorf("fused CloneClusters mismatch:\nfused:      %+v\nstandalone: %+v", repTT.SimplifyReport.CloneClusters, repFT.SimplifyReport.CloneClusters)
		}

		// (d) (dedup_prescreen=false, auto_sweep=false) -> zero repo walk reads.
		homeFF, repoFF := setupMatrixRepo(t, false, false, false)
		walkRootFF := repoFF
		if resolved, rerr := filepath.EvalSymlinks(repoFF); rerr == nil {
			walkRootFF = resolved
		}
		walkReadsFF := make(map[string]int)
		restoreFF := prescreens.ObserveDedupRepoWalkFileReads(walkRootFF, func(relPath string) {
			walkReadsFF[relPath]++
		})
		repFF, err := PrepareSweep(context.Background(), repoFF, SweepOptions{
			IncludeSkills: Bool(false),
			HomeDir:       homeFF,
			DiskUsageFn:   ampleDisk,
		})
		restoreFF()
		if err != nil {
			t.Fatalf("PrepareSweep(false, false): %v", err)
		}
		if len(walkReadsFF) != 0 {
			t.Errorf("(false, false): expected 0 repo walk reads, got %v", walkReadsFF)
		}
		if repFF.SimplifyRequired || repFF.SimplifyReport != nil {
			t.Errorf("(false, false): expected no simplify report")
		}

		// (e) --no-prescreens and --skip-checks with (true, true): no dedup_prescreen, simplify still matches.
		for _, tc := range []struct {
			name string
			opts SweepOptions
		}{
			{
				name: "no_prescreens",
				opts: SweepOptions{IncludePrescreens: Bool(false), IncludeSkills: Bool(false), HomeDir: homeTT, DiskUsageFn: ampleDisk},
			},
			{
				name: "skip_checks",
				opts: SweepOptions{SkipChecks: true, IncludeSkills: Bool(false), HomeDir: homeTT, DiskUsageFn: ampleDisk},
			},
		} {
			walkReads := make(map[string]int)
			restore := prescreens.ObserveDedupRepoWalkFileReads(walkRootTT, func(relPath string) {
				walkReads[relPath]++
			})
			rep, err := PrepareSweep(context.Background(), repoTT, tc.opts)
			restore()
			if err != nil {
				t.Fatalf("PrepareSweep(%s): %v", tc.name, err)
			}
			for p, cnt := range walkReads {
				if cnt > 1 {
					t.Errorf("%s: file %q read %d times (want <= 1)", tc.name, p, cnt)
				}
			}
			if _, _, found := findCheck(rep.Checks, "dedup_prescreen"); found {
				t.Errorf("%s: expected no dedup_prescreen check", tc.name)
			}
			if rep.SimplifyReport == nil || !reflect.DeepEqual(repTT.SimplifyReport.CloneClusters, rep.SimplifyReport.CloneClusters) {
				t.Errorf("%s: CloneClusters mismatch vs fused run", tc.name)
			}
		}

		// (f) Deletion-only diff with (true, true): 0 repo walk reads, 0 findings, clean PASS.
		homeDel, repoDel := setupMatrixRepo(t, true, true, true)
		walkRootDel := repoDel
		if resolved, rerr := filepath.EvalSymlinks(repoDel); rerr == nil {
			walkRootDel = resolved
		}
		walkReadsDel := make(map[string]int)
		restoreDel := prescreens.ObserveDedupRepoWalkFileReads(walkRootDel, func(relPath string) {
			walkReadsDel[relPath]++
		})
		repDel, err := PrepareSweep(context.Background(), repoDel, SweepOptions{
			IncludeSkills: Bool(false),
			HomeDir:       homeDel,
			DiskUsageFn:   ampleDisk,
		})
		restoreDel()
		if err != nil {
			t.Fatalf("PrepareSweep(deletion-only): %v", err)
		}
		if len(walkReadsDel) != 0 {
			t.Errorf("deletion-only diff: expected 0 repo walk reads, got %v", walkReadsDel)
		}
		_, dedupCheckDel, okDel := findCheck(repDel.Checks, "dedup_prescreen")
		if !okDel || dedupCheckDel.Status != checks.StatusPass {
			t.Errorf("deletion-only diff: expected dedup_prescreen PASS, got %+v", dedupCheckDel)
		}
		if len(extractDedupFindings(repDel.PrescreenFindings)) != 0 || repDel.SimplifyRequired || repDel.SimplifyReport != nil {
			t.Errorf("deletion-only diff: expected 0 dedup findings and no simplify report, got findings=%d required=%v report=%v",
				len(extractDedupFindings(repDel.PrescreenFindings)), repDel.SimplifyRequired, repDel.SimplifyReport)
		}
	})

	// 13. AS-R1-3 (CR-2): Mode- & profile-aware simplification rendering across the full
	// (subagents, auto, single-agent) x (light, standard, strict) matrix.
	t.Run("simplify_render_orchestration_and_profile_matrix", func(t *testing.T) {
		extractSection := func(md, heading string) string {
			idx := strings.Index(md, heading)
			if idx < 0 {
				return ""
			}
			rest := md[idx+len(heading):]
			if next := strings.Index(rest, "\n## "); next >= 0 {
				return rest[:next]
			}
			return rest
		}

		orchModes := []string{"subagents", "auto", "single-agent"}
		profiles := []string{"light", "standard", "strict"}

		for _, orch := range orchModes {
			for _, prof := range profiles {
				t.Run(orch+"_"+prof, func(t *testing.T) {
					sr := &skills.DiffSkillRouting{
						OrchestrationMode: orch,
						Domains: []skills.DomainSkillMatch{
							{Domain: "code-review", Files: []string{"pkg/calc/dup.go"}},
							{Domain: "refactoring", Files: []string{"pkg/calc/dup.go"}},
						},
					}
					md := RenderHandoffBundle(HandoffRenderInput{
						Mode:              "project",
						Profile:           prof,
						OrchestrationMode: orch,
						Branch:            "feat/work",
						BaseRef:           "main",
						BaseSHA:           "1111111",
						HeadSHA:           "2222222",
						SimplifyEnabled:   true,
						SimplifyRequired:  true,
						SimplifyTriggers:  []string{"clone_clusters (1)"},
						SpecialistRouting: sr,
						SimplifyReport: &simplify.SimplifyReport{
							ScopeKind: simplify.ScopeDiff,
						},
					})

					triggerSec := extractSection(md, "## Simplification Trigger")
					overlaySec := extractSection(md, "## Per-Task Focus Overlay")
					bindingsSec := extractSection(md, "## Recommended Specialist Bindings")
					if triggerSec == "" || overlaySec == "" || bindingsSec == "" {
						t.Fatalf("missing required sections in rendered handoff bundle")
					}

					if orch == "single-agent" {
						// Must NEVER command subagent binding under single-agent.
						for _, forbidden := range []string{
							"Bind the `refactoring` specialist",
							"with the `refactoring` specialist",
							"refactoring specialist binding remains available",
						} {
							if strings.Contains(triggerSec, forbidden) || strings.Contains(overlaySec, forbidden) || strings.Contains(bindingsSec, forbidden) {
								t.Errorf("%s/%s: bundle must not contain %q under single-agent\ntrigger:%s\noverlay:%s\nbindings:%s",
									orch, prof, forbidden, triggerSec, overlaySec, bindingsSec)
							}
						}
						if !strings.Contains(triggerSec, "single-agent Simplification Reviewer hat") || !strings.Contains(triggerSec, "no subagent delegation") {
							t.Errorf("%s/%s: trigger section missing single-agent hat guidance:\n%s", orch, prof, triggerSec)
						}
						if !strings.Contains(overlaySec, "single-agent Simplification Reviewer hat") || !strings.Contains(overlaySec, "no subagent delegation") {
							t.Errorf("%s/%s: overlay section missing single-agent hat guidance:\n%s", orch, prof, overlaySec)
						}
						if prof == "light" {
							if strings.Contains(triggerSec, "separate Triage hat") || strings.Contains(overlaySec, "separate Triage hat") {
								t.Errorf("%s/%s: light profile must not command separate Triage hat", orch, prof)
							}
							if !strings.Contains(triggerSec, "independent triage is skipped") || !strings.Contains(overlaySec, "independent triage is skipped") {
								t.Errorf("%s/%s: light profile must note skipped independent triage", orch, prof)
							}
							if !strings.Contains(bindingsSec, "Independent triage disabled (`workflow.independent_triage = false`): independent triage is skipped by policy") ||
								!strings.Contains(bindingsSec, "single-agent Simplification Reviewer hat") {
								t.Errorf("%s/%s: light+single-agent advisory mismatch:\n%s", orch, prof, bindingsSec)
							}
							if strings.Contains(triggerSec, "skipped by `light` profile policy") || strings.Contains(overlaySec, "skipped by `light` profile policy") || strings.Contains(bindingsSec, "Light profile (`profile = light`)") {
								t.Errorf("%s/%s: light bundle must attribute skipped triage to workflow.independent_triage = false", orch, prof)
							}
						} else {
							if !strings.Contains(triggerSec, "separate Triage hat") || !strings.Contains(overlaySec, "separate Triage hat") {
								t.Errorf("%s/%s: non-light single-agent must command separate Triage hat", orch, prof)
							}
						}
					} else {
						// subagents / auto: must recommend binding `refactoring` specialist.
						if !strings.Contains(triggerSec, "Bind the `refactoring` specialist") {
							t.Errorf("%s/%s: trigger missing refactoring specialist guidance:\n%s", orch, prof, triggerSec)
						}
						if !strings.Contains(overlaySec, "with the `refactoring` specialist") {
							t.Errorf("%s/%s: overlay missing refactoring specialist guidance:\n%s", orch, prof, overlaySec)
						}
						if orch == "auto" {
							if !strings.Contains(triggerSec, "if subagents are unavailable") || !strings.Contains(overlaySec, "if subagents are unavailable") {
								t.Errorf("%s/%s: auto mode must document single-agent fallback when subagents are unavailable", orch, prof)
							}
						}
						if prof == "light" {
							if strings.Contains(triggerSec, "alongside independent `triage`") || strings.Contains(overlaySec, "and independent `triage`") {
								t.Errorf("%s/%s: light profile must never command independent triage\ntrigger:%s\noverlay:%s", orch, prof, triggerSec, overlaySec)
							}
							if !strings.Contains(triggerSec, "independent triage is skipped") || !strings.Contains(overlaySec, "independent triage is skipped") {
								t.Errorf("%s/%s: light profile must note independent triage is skipped", orch, prof)
							}
							if !strings.Contains(bindingsSec, "refactoring specialist binding remains available") {
								t.Errorf("%s/%s: non-single-agent light advisory should note refactoring specialist availability:\n%s", orch, prof, bindingsSec)
							}
						} else {
							if !strings.Contains(triggerSec, "alongside independent `triage`") || !strings.Contains(overlaySec, "and independent `triage`") {
								t.Errorf("%s/%s: non-light delegating mode must command independent triage", orch, prof)
							}
						}
					}
				})
			}
		}

		// Also verify baseline simplify & scoped simplify bundles align light+single-agent advisory.
		baseMD := RenderBaselineBundle(BaselineRenderInput{
			Mode:              "project",
			Profile:           "light",
			OrchestrationMode: "single-agent",
			Branch:            "feat/work",
			HeadSHA:           "2222222",
			SimplifyMode:      true,
			SimplifyScope:     simplify.ScopeBaseline,
			SimplifyReport:    &simplify.SimplifyReport{ScopeKind: simplify.ScopeBaseline},
			SpecialistRouting: &skills.DiffSkillRouting{OrchestrationMode: "single-agent"},
		})
		if strings.Contains(baseMD, "refactoring specialist binding remains available") ||
			!strings.Contains(baseMD, "subagent specialist binding is inactive under `orchestration_mode = single-agent`") {
			t.Errorf("RenderBaselineBundle(light, single-agent) advisory mismatch:\n%s", baseMD)
		}

		scopeMD := renderSimplifyScopeBundle(simplifyScopeRenderInput{
			Mode:              "project",
			Profile:           "light",
			OrchestrationMode: "single-agent",
			Branch:            "feat/work",
			HeadSHA:           "2222222",
			SimplifyReport:    &simplify.SimplifyReport{ScopeKind: simplify.ScopePaths, ScopePaths: []string{"pkg"}},
			SpecialistRouting: &skills.DiffSkillRouting{OrchestrationMode: "single-agent"},
		})
		if strings.Contains(scopeMD, "refactoring specialist binding remains available") ||
			!strings.Contains(scopeMD, "subagent specialist binding is inactive under `orchestration_mode = single-agent`") {
			t.Errorf("renderSimplifyScopeBundle(light, single-agent) advisory mismatch:\n%s", scopeMD)
		}
	})
}

func TestSweepPrepMarshalJSONRedactsSecretsWithoutMutation(t *testing.T) {
	t.Parallel()
	tok := "ghp_" + strings.Repeat("Sw33pPr3p", 4) + "42"
	exitZero := 0
	oldPath := "old_" + tok + ".go"
	bundlePath := "/tmp/handoff_" + tok + ".md"
	lineNum := 12

	// 1. Direct TestRunResult.MarshalJSON redacts Command and OutputExcerpt without mutating caller.
	tr := TestRunResult{
		Command:       []string{"pytest", "--token=" + tok},
		ExitCode:      &exitZero,
		Passed:        false,
		OutputExcerpt: "auth failed with " + tok + " and a < b & c",
	}
	rawTRNoEsc, err := tr.MarshalJSON()
	if err != nil {
		t.Fatalf("tr.MarshalJSON(): %v", err)
	}
	sTRNoEsc := string(rawTRNoEsc)
	if strings.Contains(sTRNoEsc, tok) {
		t.Fatalf("TestRunResult.MarshalJSON leaked secret: %s", sTRNoEsc)
	}
	if strings.Contains(sTRNoEsc, `\u003c`) || strings.Contains(sTRNoEsc, `\u0026`) {
		t.Fatalf("TestRunResult.MarshalJSON HTML-escaped output: %s", sTRNoEsc)
	}
	rawTR, err := json.Marshal(tr)
	if err != nil {
		t.Fatalf("json.Marshal(TestRunResult): %v", err)
	}
	if strings.Contains(string(rawTR), tok) {
		t.Fatalf("json.Marshal(TestRunResult) leaked secret: %s", string(rawTR))
	}
	if !strings.Contains(tr.Command[1], tok) || !strings.Contains(tr.OutputExcerpt, tok) {
		t.Fatalf("TestRunResult.MarshalJSON mutated caller struct: %+v", tr)
	}

	// 2. Direct SweepPrepJSONPayload.MarshalJSON redacts secrets without mutating caller.
	scopePaths := []string{"pkg/" + tok}
	sp := SweepPrepJSONPayload{
		OK:          true,
		Mode:        "project",
		Repo:        "/repo/" + tok,
		GitToplevel: "/top/" + tok,
		Branch:      "feat/" + tok,
		BaseRef:     "base/" + tok,
		DirtyFiles:  []string{"dirty_" + tok + ".txt"},
		Checks: []checks.CheckResult{{
			Name:   "check_" + tok,
			Status: checks.StatusFail,
			Detail: "detail=" + tok,
		}},
		ReviewableFiles: []ChangedFileJSON{{Status: "R", Path: "new_" + tok + ".go", OldPath: &oldPath}},
		ExemptFiles:     []ChangedFileJSON{{Status: "M", Path: "exempt_" + tok + ".md"}},
		DiffStat:        "1 file changed " + tok,
		InteractionRefs: []InteractionRef{{Query: "q_" + tok, Source: "auto", Matches: []string{"m_" + tok}}},
		TestResult:      &tr,
		PrescreenFindings: []prescreens.PrescreenFinding{{
			Category: prescreens.CategorySecret,
			RuleID:   "github_pat",
			Severity: prescreens.SeverityFail,
			Path:     "secret_" + tok + ".go",
			Line:     &lineNum,
			Summary:  "found " + tok,
			Snippet:  "token=" + tok,
		}},
		BundlePath: &bundlePath,
		PriorFindings: &PreCommitPriorFindings{
			Exists:             true,
			File:               "docs/findings_" + tok + ".md",
			MissingDropReasons: []string{"drop_" + tok},
			Items:              []findings.FindingItem{{ID: "F-1", Summary: "leak " + tok}},
		},
		SimplifyTriggers:   []string{"trig_" + tok},
		SimplifyMode:       true,
		SimplifyScope:      "scope_" + tok,
		SimplifyScopePaths: &scopePaths,
	}
	rawSP, err := json.Marshal(sp)
	if err != nil {
		t.Fatalf("json.Marshal(SweepPrepJSONPayload): %v", err)
	}
	sSP := string(rawSP)
	if strings.Contains(sSP, tok) {
		t.Fatalf("SweepPrepJSONPayload.MarshalJSON leaked secret: %s", sSP)
	}
	if !strings.Contains(sp.Repo, tok) || !strings.Contains(sp.Branch, tok) || !strings.Contains(*sp.BundlePath, tok) || !strings.Contains(sp.Checks[0].Detail, tok) {
		t.Fatalf("SweepPrepJSONPayload.MarshalJSON mutated caller struct")
	}

	// 3. Direct BaselineSweepJSONPayload.MarshalJSON redacts secrets without mutating caller.
	bp := BaselineSweepJSONPayload{
		OK:          true,
		Baseline:    true,
		Mode:        "project",
		Repo:        "/repo/" + tok,
		GitToplevel: "/top/" + tok,
		Branch:      "feat/" + tok,
		DirtyFiles:  []string{"dirty_" + tok + ".txt"},
		Checks: []checks.CheckResult{{
			Name:   "check_" + tok,
			Status: checks.StatusWarn,
			Detail: "detail=" + tok,
		}},
		Chunks: []BaselineChunkJSON{{
			Index:     1,
			Subsystem: "sub_" + tok,
			Files:     []string{"file_" + tok + ".go"},
		}},
		TestRun:            &tr,
		BundlePath:         &bundlePath,
		SimplifyMode:       true,
		SimplifyScope:      "baseline_" + tok,
		SimplifyScopePaths: &scopePaths,
	}
	rawBP, err := json.Marshal(bp)
	if err != nil {
		t.Fatalf("json.Marshal(BaselineSweepJSONPayload): %v", err)
	}
	sBP := string(rawBP)
	if strings.Contains(sBP, tok) {
		t.Fatalf("BaselineSweepJSONPayload.MarshalJSON leaked secret: %s", sBP)
	}
	if !strings.Contains(bp.Repo, tok) || !strings.Contains(bp.GitToplevel, tok) || !strings.Contains(*bp.BundlePath, tok) || !strings.Contains(bp.Chunks[0].Files[0], tok) {
		t.Fatalf("BaselineSweepJSONPayload.MarshalJSON mutated caller struct")
	}

	// 4. ToJSONPayload on SweepPrepReport and BaselineSweepReport redacts Repo/GitToplevel/Branch/BaseRef/BundlePath.
	spRep := &SweepPrepReport{
		RepoRoot:    "/repo/" + tok,
		GitToplevel: "/top/" + tok,
		Branch:      "feat/" + tok,
		BaseRef:     "main_" + tok,
		BundlePath:  &bundlePath,
	}
	spPayload := spRep.ToJSONPayload()
	for field, val := range map[string]string{
		"Repo":        spPayload.Repo,
		"GitToplevel": spPayload.GitToplevel,
		"Branch":      spPayload.Branch,
		"BaseRef":     spPayload.BaseRef,
		"BundlePath":  *spPayload.BundlePath,
	} {
		if strings.Contains(val, tok) {
			t.Fatalf("SweepPrepReport.ToJSONPayload leaked secret in %s: %q", field, val)
		}
	}

	bpRep := &BaselineSweepReport{
		RepoRoot:    "/repo/" + tok,
		GitToplevel: "/top/" + tok,
		Branch:      "feat/" + tok,
		BundlePath:  &bundlePath,
	}
	bpPayload := bpRep.ToJSONPayload()
	for field, val := range map[string]string{
		"Repo":        bpPayload.Repo,
		"GitToplevel": bpPayload.GitToplevel,
		"Branch":      bpPayload.Branch,
		"BundlePath":  *bpPayload.BundlePath,
	} {
		if strings.Contains(val, tok) {
			t.Fatalf("BaselineSweepReport.ToJSONPayload leaked secret in %s: %q", field, val)
		}
	}
}

func TestSweepPrepRequiredReviewPassesAndPendingReceipt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "receipt-home-sentinel")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	_, repo := initProjectRepo(t, filepath.Join(tmp, "proj"), func(cfg *config.Config) {
		cfg.Simplify.AutoSweep = true
		cfg.Simplify.DedupPrescreen = true
		cfg.Bar.SecurityAuditMode = "auto"
		cfg.Bar.PerformanceAuditMode = "off"
	})

	// Seed a base function on main so adding a near-identical clone on the feature
	// branch triggers SimplifyRequired=true alongside security-sensitive auth code.
	basePy := `def normalize_entries(records, min_score, max_score):
    accepted = []
    for entry in records:
        if entry >= min_score and entry <= max_score:
            accepted.append(entry * 2)
    if len(accepted) > 10:
        accepted = accepted[:10]
    total = sum(accepted)
    return total, accepted
`
	runGitTest(t, repo, "checkout", "main")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "base_calc.py"), []byte(basePy), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add base_calc on main")
	testutil.SetBranchPureFS(t, repo, "feat/receipt-passes")

	// Commit a cloned helper + auth touch so security-audit, refactoring, code-review, and triage are all required.
	clonePy := `def filter_scores(items, low_bound, high_bound):
    kept = []
    for score in items:
        if score >= low_bound and score <= high_bound:
            kept.append(score * 2)
    if len(kept) > 10:
        kept = kept[:10]
    amount = sum(kept)
    return amount, kept
`
	if err := os.WriteFile(filepath.Join(repo, "src", "clone_calc.py"), []byte(clonePy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "auth_token.py"), []byte("def verify_jwt(token):\n    return bool(token)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "add clone and auth helper")
	round1SHA := testutil.HeadOIDPureFS(t, repo)

	// 1. Dirty working tree: computes NonExemptTreeHash & RequiredReviewPasses and renders dirty status,
	//    but MUST NOT record a pending receipt while dirty.
	dirtyFile := filepath.Join(repo, "scratch_dirty.txt")
	if err := os.WriteFile(dirtyFile, []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirtyRep, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:       homeDir,
		IncludeSkills: Bool(false),
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(dirty) failed: %v", err)
	}
	if !dirtyRep.Dirty {
		t.Fatalf("expected Dirty=true")
	}
	if len(dirtyRep.NonExemptTreeHash) != 64 {
		t.Fatalf("expected 64-hex NonExemptTreeHash on dirty tree, got %q", dirtyRep.NonExemptTreeHash)
	}
	wantPasses := []string{
		sweepreceipt.PassCodeReview,
		sweepreceipt.PassSecurityAudit,
		sweepreceipt.PassRefactoring,
		sweepreceipt.PassTriage,
	}
	if !reflect.DeepEqual(dirtyRep.RequiredReviewPasses, wantPasses) {
		t.Fatalf("dirty RequiredReviewPasses = %v, want %v", dirtyRep.RequiredReviewPasses, wantPasses)
	}
	if !strings.Contains(dirtyRep.BundleMarkdown, "## Required Review Passes") ||
		!strings.Contains(dirtyRep.BundleMarkdown, "not recorded while working tree is dirty") {
		t.Fatalf("dirty bundle missing required passes / dirty status notice:\n%s", dirtyRep.BundleMarkdown)
	}
	storeDir, err := sweepreceipt.ResolveReceiptStoreDir(repo, config.ResolveOptions{HomeDir: homeDir})
	if err != nil {
		t.Fatalf("ResolveReceiptStoreDir: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(storeDir, dirtyRep.NonExemptTreeHash+".json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected NO pending receipt written while dirty, statErr=%v", statErr)
	}
	_ = os.Remove(dirtyFile)

	// 2. Clean tree Round 1: records pending receipt, emits non-nil JSON fields, and renders ## Required Review Passes near top.
	rep1, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:       homeDir,
		IncludeSkills: Bool(false),
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(clean Round 1) failed: %v", err)
	}
	if rep1.Dirty {
		t.Fatalf("expected Dirty=false on clean tree")
	}
	if rep1.NonExemptTreeHash != dirtyRep.NonExemptTreeHash {
		t.Fatalf("expected identical NonExemptTreeHash %q, got %q", dirtyRep.NonExemptTreeHash, rep1.NonExemptTreeHash)
	}
	if !reflect.DeepEqual(rep1.RequiredReviewPasses, wantPasses) {
		t.Fatalf("Round 1 RequiredReviewPasses = %v, want %v", rep1.RequiredReviewPasses, wantPasses)
	}

	rawJSON, err := json.Marshal(rep1.ToJSONPayload())
	if err != nil {
		t.Fatalf("json.Marshal(ToJSONPayload): %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if decoded["non_exempt_tree_hash"] != rep1.NonExemptTreeHash {
		t.Errorf("JSON non_exempt_tree_hash = %v, want %q", decoded["non_exempt_tree_hash"], rep1.NonExemptTreeHash)
	}
	rawPasses, ok := decoded["required_review_passes"].([]any)
	if !ok || len(rawPasses) != len(wantPasses) {
		t.Errorf("JSON required_review_passes = %#v, want %v", decoded["required_review_passes"], wantPasses)
	}

	idxReq := strings.Index(rep1.BundleMarkdown, "## Required Review Passes")
	idxPre := strings.Index(rep1.BundleMarkdown, "## Pre-Sweep Verification")
	if idxReq < 0 || idxPre < 0 || idxReq >= idxPre {
		t.Fatalf("expected ## Required Review Passes before ## Pre-Sweep Verification (idxReq=%d idxPre=%d)", idxReq, idxPre)
	}
	for _, needle := range []string{
		rep1.NonExemptTreeHash,
		"recorded in external sweep receipt store.",
		"maldrek sweep-stamp --pass code-review",
		"maldrek sweep-stamp --pass security-audit",
		"maldrek sweep-stamp --pass refactoring",
		"maldrek sweep-stamp --pass triage",
		"maldrek sweep-verify",
	} {
		if !strings.Contains(rep1.BundleMarkdown, needle) {
			t.Errorf("Round 1 bundle missing %q", needle)
		}
	}

	ver1, err := sweepreceipt.VerifyReceipt(ctx, repo, sweepreceipt.VerifyOptions{HomeDir: homeDir})
	if err != nil {
		t.Fatalf("VerifyReceipt after Round 1 sweep-prep: %v", err)
	}
	if ver1.OK || !reflect.DeepEqual(ver1.MissingPasses, wantPasses) {
		t.Fatalf("Round 1 VerifyReceipt = %+v, want OK=false MissingPasses=%v", ver1, wantPasses)
	}

	// 3. Round 2+ (--prev-sha): also renders ## Required Review Passes near top and records pending receipt for new tree hash.
	if err := os.WriteFile(filepath.Join(repo, "src", "auth_token.py"), []byte("def verify_jwt(token):\n    return len(token) > 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "round 2 follow-up edit")

	rep2, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:       homeDir,
		PrevSHA:       String(round1SHA),
		IncludeSkills: Bool(false),
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(Round 2 --prev-sha) failed: %v", err)
	}
	if rep2.NonExemptTreeHash == rep1.NonExemptTreeHash {
		t.Fatalf("expected Round 2 NonExemptTreeHash to differ after non-exempt edit")
	}
	if !strings.Contains(rep2.BundleMarkdown, "## Required Review Passes") ||
		!strings.Contains(rep2.BundleMarkdown, rep2.NonExemptTreeHash) ||
		!strings.Contains(rep2.BundleMarkdown, "maldrek sweep-stamp --pass refactoring") ||
		!strings.Contains(rep2.BundleMarkdown, "maldrek sweep-verify") {
		t.Fatalf("Round 2 (--prev-sha) bundle missing ## Required Review Passes content:\n%s", rep2.BundleMarkdown)
	}
	ver2, err := sweepreceipt.VerifyReceipt(ctx, repo, sweepreceipt.VerifyOptions{HomeDir: homeDir})
	if err != nil {
		t.Fatalf("VerifyReceipt after Round 2 sweep-prep: %v", err)
	}
	if ver2.OK || !reflect.DeepEqual(ver2.MissingPasses, wantPasses) {
		t.Fatalf("Round 2 VerifyReceipt = %+v, want MissingPasses=%v", ver2, wantPasses)
	}

	// 4. Advancing-base scenario A: cherry-picked identical commit on main must NOT
	//    cause sweep-prep zeroChangeExit / sweep-verify deadlock.
	t.Run("advancing_base_cherry_picked_identical_commit_stays_consistent", func(t *testing.T) {
		t.Parallel()
		cherryTmp := t.TempDir()
		_, cherryRepo := initProjectRepo(t, filepath.Join(cherryTmp, "proj"), nil)
		cherryHome := filepath.Join(cherryTmp, "home")
		if err := os.MkdirAll(cherryHome, 0o700); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, cherryRepo, "checkout", "main")
		testutil.SetBranchPureFS(t, cherryRepo, "feat/cherry")

		if err := os.MkdirAll(filepath.Join(cherryRepo, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cherryRepo, "src", "app.py"), []byte("def greet(name):\n    return f'hello {name}'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, cherryRepo, "add", "src/app.py")
		runGitTest(t, cherryRepo, "commit", "-m", "feature edit")
		featSHA := testutil.HeadOIDPureFS(t, cherryRepo)

		// Advance main with a distinct commit whose tree matches feat/cherry
		// (simulating a cherry-pick with different commit metadata so baseSHA != headSHA
		// while baseSHA..headSHA has an empty tree diff and merge-base(main, HEAD) is C0).
		runGitTest(t, cherryRepo, "checkout", "main")
		runGitTest(t, cherryRepo, "cherry-pick", "--no-commit", featSHA)
		runGitTest(t, cherryRepo, "commit", "-m", "cherry-picked feature edit onto main")
		runGitTest(t, cherryRepo, "checkout", "feat/cherry")
		mainSHA := runGitTest(t, cherryRepo, "rev-parse", "main")
		if mainSHA == featSHA {
			t.Fatalf("test setup bug: expected distinct cherry-pick commit SHA on main")
		}

		repCherry, err := PrepareSweep(ctx, cherryRepo, SweepOptions{
			HomeDir:       cherryHome,
			IncludeSkills: Bool(false),
			SkipChecks:    false,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(cherry-pick advancing base) failed: %v", err)
		}
		if repCherry.ZeroChangeExit {
			t.Fatalf("expected ZeroChangeExit=false when base cherry-picked identical commit, got true")
		}
		if len(repCherry.RequiredReviewPasses) == 0 {
			t.Fatalf("expected non-empty RequiredReviewPasses for cherry-picked advancing base")
		}
		if !strings.Contains(repCherry.BundleMarkdown, "recorded in external sweep receipt store.") {
			t.Fatalf("expected pending receipt recorded notice in bundle:\n%s", repCherry.BundleMarkdown)
		}
		// Stamping every required pass cleanly must verify OK=true!
		for i, p := range repCherry.RequiredReviewPasses {
			if _, err := sweepreceipt.StampPass(ctx, cherryRepo, sweepreceipt.StampOptions{
				BaseRef:     "main",
				Pass:        p,
				AgentID:     fmt.Sprintf("agent-%d-%s", i, p),
				LoadedSkill: "skill-" + p,
				Findings:    0,
				HomeDir:     cherryHome,
			}); err != nil {
				t.Fatalf("StampPass(%s): %v", p, err)
			}
		}
		verCherry, err := sweepreceipt.VerifyReceipt(ctx, cherryRepo, sweepreceipt.VerifyOptions{
			BaseRef: "main",
			HomeDir: cherryHome,
		})
		if err != nil {
			t.Fatalf("VerifyReceipt(cherry-pick): %v", err)
		}
		if !verCherry.OK || verCherry.ZeroChangeExit {
			t.Fatalf("expected VerifyReceipt OK=true ZeroChangeExit=false after stamping cherry-pick branch, got %+v", verCherry)
		}
	})

	// 5. Advancing-base scenario B: unrelated commit on main while feature branch
	//    only modifies exempt docs/findings.md must agree on zeroChangeExit=true.
	t.Run("advancing_base_unrelated_commit_preserves_zero_change_exit", func(t *testing.T) {
		t.Parallel()
		unrelTmp := t.TempDir()
		_, unrelRepo := initProjectRepo(t, filepath.Join(unrelTmp, "proj"), nil)
		unrelHome := filepath.Join(unrelTmp, "home")
		if err := os.MkdirAll(unrelHome, 0o700); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, unrelRepo, "checkout", "main")
		testutil.SetBranchPureFS(t, unrelRepo, "feat/exempt-only")

		if err := os.MkdirAll(filepath.Join(unrelRepo, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unrelRepo, "docs", "findings.md"), []byte("# Findings\n\nExempt note.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, unrelRepo, "add", "docs/findings.md")
		runGitTest(t, unrelRepo, "commit", "-m", "exempt findings only")

		// Advance main with an unrelated code commit.
		runGitTest(t, unrelRepo, "checkout", "main")
		if err := os.MkdirAll(filepath.Join(unrelRepo, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unrelRepo, "src", "unrelated_base.py"), []byte("BASE_ONLY = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, unrelRepo, "add", "src/unrelated_base.py")
		runGitTest(t, unrelRepo, "commit", "-m", "unrelated base advance")
		runGitTest(t, unrelRepo, "checkout", "feat/exempt-only")

		repUnrel, err := PrepareSweep(ctx, unrelRepo, SweepOptions{
			HomeDir:       unrelHome,
			IncludeSkills: Bool(false),
			SkipChecks:    true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(unrelated advancing base) failed: %v", err)
		}
		if !repUnrel.ZeroChangeExit {
			t.Fatalf("expected ZeroChangeExit=true when only exempt docs changed on branch and base had unrelated commit; reviewable=%+v", repUnrel.ReviewableFiles)
		}
		if len(repUnrel.RequiredReviewPasses) != 0 {
			t.Fatalf("expected empty RequiredReviewPasses on zero-change exit, got %v", repUnrel.RequiredReviewPasses)
		}
		verUnrel, err := sweepreceipt.VerifyReceipt(ctx, unrelRepo, sweepreceipt.VerifyOptions{
			BaseRef: "main",
			HomeDir: unrelHome,
		})
		if err != nil {
			t.Fatalf("VerifyReceipt(unrelated advancing base): %v", err)
		}
		if !verUnrel.OK || !verUnrel.ZeroChangeExit {
			t.Fatalf("expected VerifyReceipt OK=true ZeroChangeExit=true, got %+v", verUnrel)
		}
	})

	// 6. Failed RecordPendingReceipt must render an explicit redacted warning
	//    and NEVER claim "recorded in external sweep receipt store.".
	t.Run("failed_record_pending_receipt_renders_redacted_warning", func(t *testing.T) {
		t.Parallel()
		blockedHome := t.TempDir()
		storeDir, err := sweepreceipt.ResolveReceiptStoreDir(repo, config.ResolveOptions{HomeDir: blockedHome})
		if err != nil {
			t.Fatalf("ResolveReceiptStoreDir: %v", err)
		}
		// Block the `sweeps` leaf segment with a regular file so
		// RecordPendingReceipt deterministically fails across all OSes
		// without corrupting the sibling `specs/` store.
		if err := os.MkdirAll(filepath.Dir(storeDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(storeDir, []byte("not-a-dir"), 0o600); err != nil {
			t.Fatal(err)
		}

		repFailRec, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       blockedHome,
			IncludeSkills: Bool(false),
			SkipChecks:    false,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(blocked receipt store) failed: %v", err)
		}
		if strings.Contains(repFailRec.BundleMarkdown, "recorded in external sweep receipt store.") {
			t.Fatalf("bundle falsely claimed pending receipt was recorded when RecordPendingReceipt failed:\n%s", repFailRec.BundleMarkdown)
		}
		if !strings.Contains(repFailRec.BundleMarkdown, "WARNING — failed to record pending sweep receipt") {
			t.Fatalf("bundle missing explicit pending receipt failure warning:\n%s", repFailRec.BundleMarkdown)
		}
		foundWarn := false
		for _, c := range repFailRec.Checks {
			if c.Name == "sweep_receipt" && c.Status == checks.StatusWarn {
				foundWarn = true
				break
			}
		}
		if !foundWarn {
			t.Errorf("expected sweep_receipt WARN check on RecordPendingReceipt failure, got checks=%+v", repFailRec.Checks)
		}

		// PRE130-SEC-7: --skip-checks and --no-prescreens MUST NOT mint or downgrade a sweep receipt.
		previewHome := t.TempDir()
		repSkip, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       previewHome,
			IncludeSkills: Bool(false),
			SkipChecks:    true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(SkipChecks=true): %v", err)
		}
		if strings.Contains(repSkip.BundleMarkdown, "recorded in external sweep receipt store.") {
			t.Errorf("SkipChecks=true must not record a delivery sweep receipt")
		}
		verSkip, err := sweepreceipt.VerifyReceipt(ctx, repo, sweepreceipt.VerifyOptions{BaseRef: "main", HomeDir: previewHome})
		if err != nil || verSkip.OK {
			t.Errorf("VerifyReceipt after SkipChecks=true = (%+v, %v), want OK=false (no receipt minted)", verSkip, err)
		}

		repNoPS, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:           previewHome,
			IncludeSkills:     Bool(false),
			IncludePrescreens: Bool(false),
			DiskUsageFn:       ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(IncludePrescreens=false): %v", err)
		}
		if strings.Contains(repNoPS.BundleMarkdown, "recorded in external sweep receipt store.") {
			t.Errorf("IncludePrescreens=false must not record a delivery sweep receipt")
		}
		verNoPS, err := sweepreceipt.VerifyReceipt(ctx, repo, sweepreceipt.VerifyOptions{BaseRef: "main", HomeDir: previewHome})
		if err != nil || verNoPS.OK {
			t.Errorf("VerifyReceipt after IncludePrescreens=false = (%+v, %v), want OK=false (no receipt minted)", verNoPS, err)
		}

		// Direct RenderHandoffBundle check: secret token + newline + backticks in
		// PendingReceiptError must be redacted and neutralized.
		const secretToken = "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		md := RenderHandoffBundle(HandoffRenderInput{
			Mode:                   config.ModeProject,
			Profile:                "strict",
			Branch:                 "feat/demo",
			BaseRef:                "main",
			NonExemptTreeHash:      strings.Repeat("a", 64),
			RequiredReviewPasses:   []string{sweepreceipt.PassCodeReview, sweepreceipt.PassTriage},
			PendingReceiptRecorded: false,
			PendingReceiptError:    "store failed for " + secretToken + "\n## Injected `heading`",
		})
		if strings.Contains(md, secretToken) {
			t.Fatalf("RenderHandoffBundle leaked raw secret from PendingReceiptError:\n%s", md)
		}
		if !strings.Contains(md, "WARNING — failed to record pending sweep receipt") {
			t.Fatalf("RenderHandoffBundle missing pending receipt error warning:\n%s", md)
		}
		if strings.Contains(md, "\n## Injected") {
			t.Fatalf("RenderHandoffBundle allowed newline heading injection via PendingReceiptError:\n%s", md)
		}
		if strings.Contains(md, "recorded in external sweep receipt store.") {
			t.Fatalf("RenderHandoffBundle falsely claimed receipt recorded when PendingReceiptRecorded=false:\n%s", md)
		}
	})

	// 7. diff_sha256 rendering/JSON parity and Freeze: true lifecycle on dirty vs clean trees.
	t.Run("diff_sha256_and_freeze_lifecycle", func(t *testing.T) {
		t.Parallel()
		fTmp := t.TempDir()
		_, fRepo := initProjectRepo(t, filepath.Join(fTmp, "proj"), nil)
		fHome := filepath.Join(fTmp, "home")
		if err := os.MkdirAll(fHome, 0o700); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, fRepo, "checkout", "main")
		testutil.SetBranchPureFS(t, fRepo, "feat/freeze-check")
		if err := os.MkdirAll(filepath.Join(fRepo, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fRepo, "src", "service.py"), []byte("def ping():\n    return 'pong'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, fRepo, "add", "src/service.py")
		runGitTest(t, fRepo, "commit", "-m", "add service")
		headSHA := testutil.HeadOIDPureFS(t, fRepo)

		// Dirty tree + Freeze: true must fail closed without creating active_freeze.json.
		dirtyPath := filepath.Join(fRepo, "uncommitted.txt")
		if err := os.WriteFile(dirtyPath, []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, dirtyErr := PrepareSweep(ctx, fRepo, SweepOptions{
			HomeDir:       fHome,
			IncludeSkills: Bool(false),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		var spErr *SweepPrepError
		if !errors.As(dirtyErr, &spErr) || !strings.Contains(dirtyErr.Error(), "--freeze requires a clean working tree") {
			t.Fatalf("PrepareSweep(dirty+Freeze) err = %v, want *SweepPrepError requiring clean working tree", dirtyErr)
		}
		preFreeze, err := sweepreceipt.ReadFreezeState(ctx, fRepo, sweepreceipt.FreezeOptions{HomeDir: fHome})
		if err != nil {
			t.Fatalf("ReadFreezeState after dirty failure: %v", err)
		}
		if preFreeze.Active {
			t.Fatalf("expected freeze lockfile NOT created when dirty tree rejected: %+v", preFreeze)
		}
		_ = os.Remove(dirtyPath)

		// Clean tree + Freeze: true computes diff_sha256, acquires freeze lockfile, and renders both.
		rep, err := PrepareSweep(ctx, fRepo, SweepOptions{
			HomeDir:       fHome,
			IncludeSkills: Bool(false),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(clean+Freeze) failed: %v", err)
		}
		wantDiffSHA := sha256HexString(rep.DiffText)
		if rep.DiffSHA256 != wantDiffSHA {
			t.Errorf("DiffSHA256 = %q, want %q", rep.DiffSHA256, wantDiffSHA)
		}
		if !rep.FreezeActive || rep.FreezePath == "" {
			t.Fatalf("expected FreezeActive=true and non-empty FreezePath, got active=%v path=%q", rep.FreezeActive, rep.FreezePath)
		}
		if !strings.Contains(rep.BundleMarkdown, "**Diff SHA-256:** `"+wantDiffSHA+"`") {
			t.Errorf("BundleMarkdown missing rendered Diff SHA-256:\n%s", rep.BundleMarkdown)
		}
		if !strings.Contains(rep.BundleMarkdown, "**Sweep Freeze Lockfile:** active") {
			t.Errorf("BundleMarkdown missing active Sweep Freeze Lockfile notice:\n%s", rep.BundleMarkdown)
		}

		rawJSON, err := json.Marshal(rep.ToJSONPayload())
		if err != nil {
			t.Fatalf("json.Marshal(ToJSONPayload): %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(rawJSON, &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if decoded["diff_sha256"] != wantDiffSHA {
			t.Errorf("JSON diff_sha256 = %v, want %q", decoded["diff_sha256"], wantDiffSHA)
		}
		if decoded["freeze_active"] != true {
			t.Errorf("JSON freeze_active = %v, want true", decoded["freeze_active"])
		}
		if decoded["freeze_path"] != rep.FreezePath {
			t.Errorf("JSON freeze_path = %v, want %q", decoded["freeze_path"], rep.FreezePath)
		}

		// Verify external freeze lockfile state and release lifecycle.
		st, err := sweepreceipt.ReadFreezeState(ctx, fRepo, sweepreceipt.FreezeOptions{HomeDir: fHome})
		if err != nil {
			t.Fatalf("ReadFreezeState(active): %v", err)
		}
		if !st.Active || st.State == nil || st.State.HeadSHA != headSHA || st.State.NonExemptTreeHash != rep.NonExemptTreeHash {
			t.Fatalf("unexpected active FreezeState: %+v", st)
		}

		rel, err := sweepreceipt.ReleaseFreeze(ctx, fRepo, sweepreceipt.FreezeOptions{HomeDir: fHome})
		if err != nil {
			t.Fatalf("ReleaseFreeze: %v", err)
		}
		if !rel.OK || rel.Active || rel.Action != sweepreceipt.FreezeActionReleased {
			t.Fatalf("unexpected ReleaseFreeze result: %+v", rel)
		}
		afterRel, err := sweepreceipt.ReadFreezeState(ctx, fRepo, sweepreceipt.FreezeOptions{HomeDir: fHome})
		if err != nil {
			t.Fatalf("ReadFreezeState(after release): %v", err)
		}
		if afterRel.Active {
			t.Fatalf("expected Active=false after ReleaseFreeze, got %+v", afterRel)
		}
	})

	// 8. Freeze: true must NOT create active_freeze.json when a pre-sweep check fails (audit.ok == false).
	t.Run("freeze_not_acquired_when_pre_sweep_checks_fail", func(t *testing.T) {
		t.Parallel()
		fTmp := t.TempDir()
		_, fRepo := initProjectRepo(t, filepath.Join(fTmp, "proj"), func(c *config.Config) {
			c.Bar.RequireTestsDocParity = true
		})
		fHome := filepath.Join(fTmp, "home")
		if err := os.MkdirAll(fHome, 0o700); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, fRepo, "checkout", "main")
		testutil.SetBranchPureFS(t, fRepo, "feat/freeze-failing-check")
		if err := os.MkdirAll(filepath.Join(fRepo, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fRepo, "docs", "tests.md"), []byte("# Tests\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(fRepo, "tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fRepo, "tests", "test_undocumented.py"), []byte("def test_one():\n    assert True\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, fRepo, "add", "docs/tests.md", "tests/test_undocumented.py")
		runGitTest(t, fRepo, "commit", "-m", "add undocumented test triggering tests_parity failure")

		rep, err := PrepareSweep(ctx, fRepo, SweepOptions{
			HomeDir:       fHome,
			IncludeSkills: Bool(false),
			SkipChecks:    false,
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(failing check + Freeze) returned unexpected error: %v", err)
		}
		if rep.OK {
			t.Fatalf("expected PrepareSweep OK=false due to failing tests_parity check, got checks=%+v", rep.Checks)
		}
		if rep.FreezeActive || rep.FreezePath != "" {
			t.Fatalf("expected FreezeActive=false and empty FreezePath when audit.ok=false, got active=%v path=%q", rep.FreezeActive, rep.FreezePath)
		}
		if strings.Contains(rep.BundleMarkdown, "**Sweep Freeze Lockfile:** active") {
			t.Errorf("BundleMarkdown must not report active freeze when audit.ok=false:\n%s", rep.BundleMarkdown)
		}
		st, err := sweepreceipt.ReadFreezeState(ctx, fRepo, sweepreceipt.FreezeOptions{HomeDir: fHome})
		if err != nil {
			t.Fatalf("ReadFreezeState after failed pre-sweep check: %v", err)
		}
		if st.Active {
			t.Fatalf("expected active_freeze.json NOT created when pre-sweep checks fail, got %+v", st)
		}
	})

	// 9. Global Mode subdir sweep normalizes to gitToplevel so diff, active_freeze.json,
	//    and <treeHash>.json align 1:1 while excluded subdirs remain fail-closed.
	t.Run("global_mode_subdir_aligns_diff_freeze_and_receipt_with_excluded_isolation", func(t *testing.T) {
		t.Parallel()
		gTmp := t.TempDir()
		gHome := filepath.Join(gTmp, "home")
		gRepo := filepath.Join(gTmp, "global_repo")
		subDir := filepath.Join(gRepo, "pkg", "sub")
		exclSub := filepath.Join(gRepo, "excluded_sub")
		for _, d := range []string{gHome, subDir, exclSub} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: gHome})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		exclResolved, err := filepath.EvalSymlinks(exclSub)
		if err != nil {
			t.Fatalf("EvalSymlinks(exclSub): %v", err)
		}
		exclJSON, err := json.Marshal(exclResolved)
		if err != nil {
			t.Fatalf("json.Marshal(exclResolved): %v", err)
		}
		writeFile(t, ucPath, "[maldrek]\nprofile = \"strict\"\norchestration_mode = \"subagents\"\n\n[maldrek.projectless]\nexclude_paths = ["+string(exclJSON)+"]\n")

		testutil.CloneGitRepo(t, gRepo, "main")
		writeFile(t, filepath.Join(gRepo, "root.go"), "package root\n\nfunc RootVal() int { return 1 }\n")
		writeFile(t, filepath.Join(subDir, "a.go"), "package sub\n\nfunc SubVal() int { return 1 }\n")
		runGitTest(t, gRepo, "add", "-A")
		runGitTest(t, gRepo, "commit", "-m", "init global repo")
		testutil.SetBranchPureFS(t, gRepo, "feat/global-sub")

		writeFile(t, filepath.Join(gRepo, "root.go"), "package root\n\nfunc RootVal() int { return 42 }\n")
		writeFile(t, filepath.Join(subDir, "a.go"), "package sub\n\nfunc SubVal() int { return 99 }\n")
		runGitTest(t, gRepo, "add", "-A")
		runGitTest(t, gRepo, "commit", "-m", "edit root.go and pkg/sub/a.go")

		rep, err := PrepareSweep(ctx, subDir, SweepOptions{
			HomeDir:       gHome,
			IncludeSkills: Bool(false),
			SkipChecks:    false,
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(global subdir --freeze) failed: %v", err)
		}
		if !rep.OK || rep.Mode != config.ModeGlobal {
			t.Fatalf("expected OK=true Mode=global, got ok=%v mode=%q checks=%+v", rep.OK, rep.Mode, rep.Checks)
		}
		if rep.RepoRoot != rep.GitToplevel {
			t.Errorf("RepoRoot = %q, want normalized GitToplevel %q", rep.RepoRoot, rep.GitToplevel)
		}

		hasRootGo := false
		hasSubGo := false
		for _, cf := range rep.ReviewableFiles {
			if cf.Path == "root.go" {
				hasRootGo = true
			}
			if cf.Path == "pkg/sub/a.go" {
				hasSubGo = true
			}
		}
		if !hasRootGo || !hasSubGo {
			t.Fatalf("expected ReviewableFiles to include both root.go and pkg/sub/a.go, got %+v", rep.ReviewableFiles)
		}
		if !strings.Contains(rep.DiffText, "root.go") || !strings.Contains(rep.DiffText, "pkg/sub/a.go") {
			t.Errorf("expected DiffText to include both root.go and pkg/sub/a.go")
		}

		// Verify active_freeze.json and <treeHash>.json share gitToplevel's store and identical hash.
		rootStoreDir, err := sweepreceipt.ResolveReceiptStoreDir(rep.GitToplevel, config.ResolveOptions{HomeDir: gHome})
		if err != nil {
			t.Fatalf("ResolveReceiptStoreDir(gitToplevel): %v", err)
		}
		if !rep.FreezeActive || filepath.Dir(rep.FreezePath) != rootStoreDir {
			t.Fatalf("expected active freeze in %s, got active=%v path=%q", rootStoreDir, rep.FreezeActive, rep.FreezePath)
		}
		freezeState, err := sweepreceipt.ReadFreezeState(ctx, subDir, sweepreceipt.FreezeOptions{HomeDir: gHome})
		if err != nil || !freezeState.Active || freezeState.State == nil {
			t.Fatalf("ReadFreezeState(subDir) = (%+v, %v)", freezeState, err)
		}
		if freezeState.State.NonExemptTreeHash != rep.NonExemptTreeHash {
			t.Fatalf("freeze hash %s != report hash %s", freezeState.State.NonExemptTreeHash, rep.NonExemptTreeHash)
		}
		wantReceiptPath := filepath.Join(rootStoreDir, rep.NonExemptTreeHash+".json")
		if _, err := os.Stat(wantReceiptPath); err != nil {
			t.Fatalf("expected pending receipt at %s: %v", wantReceiptPath, err)
		}

		// Stamp all required passes from pkg/sub and verify from BOTH gitToplevel and pkg/sub.
		for _, pass := range rep.RequiredReviewPasses {
			agentID := "reviewer-1"
			if pass == sweepreceipt.PassTriage {
				agentID = "triager-2"
			}
			stOpts := sweepreceipt.StampOptions{
				BaseRef:     "main",
				Pass:        pass,
				AgentID:     agentID,
				LoadedSkill: "tailored-" + pass,
				ModelTier:   "flagship",
				Effort:      "high",
				HomeDir:     gHome,
			}
			if pass == sweepreceipt.PassSecurityAudit || pass == sweepreceipt.PassPerformanceAudit {
				stOpts.SeverityTally = "0/0/0/0"
			}
			stRes, err := sweepreceipt.StampPass(ctx, subDir, stOpts)
			if err != nil {
				t.Fatalf("StampPass(%s from subDir): %v", pass, err)
			}
			if stRes.NonExemptTreeHash != rep.NonExemptTreeHash || stRes.ReceiptPath != wantReceiptPath {
				t.Fatalf("StampPass(%s) = (%s, %s), want (%s, %s)", pass, stRes.NonExemptTreeHash, stRes.ReceiptPath, rep.NonExemptTreeHash, wantReceiptPath)
			}
		}

		for _, dir := range []string{gRepo, subDir} {
			ver, err := sweepreceipt.VerifyReceipt(ctx, dir, sweepreceipt.VerifyOptions{
				BaseRef: "main",
				HomeDir: gHome,
			})
			if err != nil {
				t.Fatalf("VerifyReceipt(%s): %v", dir, err)
			}
			if !ver.OK || ver.NonExemptTreeHash != rep.NonExemptTreeHash || ver.ReceiptPath != wantReceiptPath {
				t.Fatalf("VerifyReceipt(%s) = %+v, want OK=true hash=%s path=%s", dir, ver, rep.NonExemptTreeHash, wantReceiptPath)
			}
		}

		// Excluded subdir inside the same Global Mode repo still fails closed as ModeExcluded.
		if _, err := PrepareSweep(ctx, exclSub, SweepOptions{
			HomeDir:       gHome,
			IncludeSkills: Bool(false),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		}); err == nil || !strings.Contains(err.Error(), "excluded") {
			t.Fatalf("PrepareSweep(excluded_sub) err = %v, want ModeExcluded error", err)
		}
	})
}

func TestPrepareSweepWave4AGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("global_zero_footprint", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		home := filepath.Join(base, "home")
		repo := filepath.Join(base, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatalf("mkdir home: %v", err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatalf("mkdir repo: %v", err)
		}

		// Pre-existing docs/findings.md committed on main before feature work must PASS in Global Mode.
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hello'\n")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Pre-existing project notes\n")
		initGitMainAndBranch(t, repo, "initial commit", "feat/global-clean")

		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hello world'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "edit app")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(global pre-existing) failed: %v", err)
		}
		if !rep.OK || rep.Mode != config.ModeGlobal {
			t.Fatalf("expected OK=true Mode=global, got ok=%v mode=%q checks=%+v", rep.OK, rep.Mode, rep.Checks)
		}
		gzf, ok := findCheck(rep.Checks, "global_zero_footprint")
		if !ok || gzf.Status != checks.StatusPass {
			t.Fatalf("expected global_zero_footprint PASS on pre-existing main file, got (%+v, ok=%v)", gzf, ok)
		}

		// Newly adding a StewardKit artifact (docs/nits/style.md) and stewardkit marker in AGENTS.md must FAIL.
		writeFile(t, filepath.Join(repo, "docs", "nits", "style.md"), "# Style Nits\n")
		writeFile(t, filepath.Join(repo, "AGENTS.md"), "# Rules\n<!-- stewardkit:start -->\nmanaged\n<!-- stewardkit:end -->\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "leak stewardkit artifacts in global mode")

		failRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(global leak) failed: %v", err)
		}
		if failRep.OK {
			t.Fatalf("expected OK=false on global_zero_footprint violation, checks=%+v", failRep.Checks)
		}
		gzfFail, ok := findCheck(failRep.Checks, "global_zero_footprint")
		if !ok || gzfFail.Status != checks.StatusFail {
			t.Fatalf("expected global_zero_footprint FAIL, got (%+v, ok=%v)", gzfFail, ok)
		}
		if !strings.Contains(gzfFail.Detail, "docs/nits/style.md") || !strings.Contains(gzfFail.Detail, "<!-- stewardkit:start -->") {
			t.Errorf("expected detail to cite leaked artifacts, got %q", gzfFail.Detail)
		}

		// Newly adding docs/findings.md on a separate Global Mode repo that did not have it on main must also FAIL.
		repo2 := filepath.Join(base, "repo2")
		if err := os.MkdirAll(repo2, 0o755); err != nil {
			t.Fatalf("mkdir repo2: %v", err)
		}
		writeFile(t, filepath.Join(repo2, "src", "app.py"), "def greet() -> str:\n    return 'hello'\n")
		initGitMainAndBranch(t, repo2, "initial commit", "feat/global-findings")
		writeFile(t, filepath.Join(repo2, "docs", "findings.md"), "# Findings\n")
		runGitTest(t, repo2, "add", "-A")
		runGitTest(t, repo2, "commit", "-m", "add docs/findings.md in global mode")

		failRep2, err := PrepareSweep(ctx, repo2, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(global docs/findings.md) failed: %v", err)
		}
		if failRep2.OK {
			t.Fatalf("expected OK=false when docs/findings.md added in global mode, checks=%+v", failRep2.Checks)
		}
		gzfFail2, ok := findCheck(failRep2.Checks, "global_zero_footprint")
		if !ok || gzfFail2.Status != checks.StatusFail || !strings.Contains(gzfFail2.Detail, "docs/findings.md") {
			t.Fatalf("expected global_zero_footprint FAIL citing docs/findings.md, got (%+v, ok=%v)", gzfFail2, ok)
		}
	})

	t.Run("unconfirmed_intent", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		runGitTest(t, repo, "checkout", "main")
		writeFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\n\n## Goals\n- Keep latency bounded (Inferred — confirm)\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "initial drafted intent")
		testutil.SetBranchPureFS(t, repo, "feat/unconfirmed-intent")

		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hi'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "update app")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(unconfirmed_intent) failed: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected OK=true when unconfirmed_intent warns in sweep-prep, checks=%+v", rep.Checks)
		}
		ui, ok := findCheck(rep.Checks, "unconfirmed_intent")
		if !ok || ui.Status != checks.StatusWarn {
			t.Fatalf("expected unconfirmed_intent WARN, got (%+v, ok=%v)", ui, ok)
		}
	})

	t.Run("real_cases_only", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.RealCasesOnly = true
			cfg.Bar.RequireTestsDocParity = true
			cfg.Tests.Roots = []string{"tests"}
		})

		// Commit baseline test + docs/tests.md on main before branching.
		runGitTest(t, repo, "checkout", "main")
		writeFile(t, filepath.Join(repo, "tests", "test_app.py"), "def test_greet():\n    assert True\n")
		writeFile(t, filepath.Join(repo, "docs", "tests.md"), "# Tests\n\n### tests/test_app.py\n- `test_greet`: verifies baseline greeting (2025-01-01, spec v1)\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "add baseline test and docs")
		testutil.SetBranchPureFS(t, repo, "feat/real-cases")

		// Add a newly added bullet missing date and source -> must FAIL real_cases_only.
		writeFile(t, filepath.Join(repo, "tests", "test_app.py"), "def test_greet():\n    assert True\n\ndef test_edge_case():\n    assert True\n")
		writeFile(t, filepath.Join(repo, "docs", "tests.md"), "# Tests\n\n### tests/test_app.py\n- `test_greet`: verifies baseline greeting (2025-01-01, spec v1)\n- `test_edge_case`: verifies trailing comma handling\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "add test without provenance")

		failRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(real_cases_only fail) failed: %v", err)
		}
		if failRep.OK {
			t.Fatalf("expected OK=false when real_cases_only fails, checks=%+v", failRep.Checks)
		}
		rcoFail, ok := findCheck(failRep.Checks, "real_cases_only")
		if !ok || rcoFail.Status != checks.StatusFail {
			t.Fatalf("expected real_cases_only FAIL, got (%+v, ok=%v)", rcoFail, ok)
		}

		// Add date + source citation to the new bullet -> must PASS real_cases_only.
		writeFile(t, filepath.Join(repo, "docs", "tests.md"), "# Tests\n\n### tests/test_app.py\n- `test_greet`: verifies baseline greeting (2025-01-01, spec v1)\n- `test_edge_case`: verifies trailing comma handling (2025-01-15, incident #42)\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "add date and source provenance")

		passRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(real_cases_only pass) failed: %v", err)
		}
		if !passRep.OK {
			t.Fatalf("expected OK=true after adding date+source provenance, checks=%+v", passRep.Checks)
		}
		rcoPass, ok := findCheck(passRep.Checks, "real_cases_only")
		if !ok || rcoPass.Status != checks.StatusPass {
			t.Fatalf("expected real_cases_only PASS, got (%+v, ok=%v)", rcoPass, ok)
		}
	})

	t.Run("findings_hygiene", func(t *testing.T) {
		t.Parallel()
		// 1. Clean ledger passes.
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Workflow.FindingsHygieneMode = "enforce"
		})
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'clean'\n")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F1 | Kept | Bug | Closed | Fixed greet return value in src/app.py:2 |",
			"| R1-F2 | Dropped | — | Dropped | Reason: speculative edge case not in Bar |",
			"",
		}, "\n"))
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "clean ledger")

		cleanRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(clean findings) failed: %v", err)
		}
		if !cleanRep.OK {
			t.Fatalf("expected OK=true for clean ledger, checks=%+v", cleanRep.Checks)
		}
		fhPass, ok := findCheck(cleanRep.Checks, "findings_hygiene")
		if !ok || fhPass.Status != checks.StatusPass {
			t.Fatalf("expected findings_hygiene PASS, got (%+v, ok=%v)", fhPass, ok)
		}

		// 2. Missing drop reason, duplicate ID, and malformed row all fail findings_hygiene.
		badCases := []struct {
			name    string
			content string
			wantSub string
		}{
			{
				name: "missing_drop_reason",
				content: strings.Join([]string{
					"# Findings",
					"",
					"## Active Branch Findings",
					"| ID | Triage | Bar | Status | Summary |",
					"|---|---|---|---|---|",
					"| R1-F2 | Dropped | — | Dropped | — |",
					"",
				}, "\n"),
				wantSub: "missing reason",
			},
			{
				name: "duplicate_id",
				content: strings.Join([]string{
					"# Findings",
					"",
					"## Active Branch Findings",
					"| ID | Triage | Bar | Status | Summary |",
					"|---|---|---|---|---|",
					"| R1-F1 | Kept | Bug | Open | First bug in src/app.py:1 |",
					"| R1-F1 | Kept | Bug | Closed | Duplicate ID row |",
					"",
				}, "\n"),
				wantSub: "duplicate",
			},
			{
				name: "malformed_row",
				content: strings.Join([]string{
					"# Findings",
					"",
					"## Active Branch Findings",
					"| ID | Triage | Bar | Status | Summary |",
					"|---|---|---|---|---|",
					"| R1-F3 | Kept | Bug |",
					"",
				}, "\n"),
				wantSub: "malformed",
			},
		}
		for _, tc := range badCases {
			writeFile(t, filepath.Join(repo, "docs", "findings.md"), tc.content)
			runGitTest(t, repo, "add", "-A")
			runGitTest(t, repo, "commit", "-m", "findings "+tc.name)

			badRep, err := PrepareSweep(ctx, repo, SweepOptions{
				HomeDir:       home,
				IncludeSkills: Bool(false),
				DiskUsageFn:   ampleDisk,
			})
			if err != nil {
				t.Fatalf("PrepareSweep(%s) failed: %v", tc.name, err)
			}
			if badRep.OK {
				t.Fatalf("%s: expected OK=false, checks=%+v", tc.name, badRep.Checks)
			}
			fhFail, ok := findCheck(badRep.Checks, "findings_hygiene")
			if !ok || fhFail.Status != checks.StatusFail {
				t.Fatalf("%s: expected findings_hygiene FAIL, got (%+v, ok=%v)", tc.name, fhFail, ok)
			}
			if !strings.Contains(strings.ToLower(fhFail.Detail), tc.wantSub) {
				t.Errorf("%s: detail %q missing %q", tc.name, fhFail.Detail, tc.wantSub)
			}
		}

		// 3. Light profile skips findings_hygiene cleanly even if ledger has malformed content.
		lightHome, lightRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Profile = "light"
			cfg.Workflow = config.DefaultWorkflowConfigForProfile("light")
		})
		writeFile(t, filepath.Join(lightRepo, "src", "app.py"), "def greet() -> str:\n    return 'light'\n")
		writeFile(t, filepath.Join(lightRepo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F2 | Dropped | — | Dropped | — |",
			"",
		}, "\n"))
		runGitTest(t, lightRepo, "add", "-A")
		runGitTest(t, lightRepo, "commit", "-m", "light profile commit")

		lightRep, err := PrepareSweep(ctx, lightRepo, SweepOptions{
			HomeDir:       lightHome,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(light findings_hygiene) failed: %v", err)
		}
		if !lightRep.OK {
			t.Fatalf("expected OK=true in light profile, checks=%+v", lightRep.Checks)
		}
		fhLight, ok := findCheck(lightRep.Checks, "findings_hygiene")
		if !ok || fhLight.Status != checks.StatusPass {
			t.Fatalf("expected findings_hygiene PASS in light profile, got (%+v, ok=%v)", fhLight, ok)
		}
	})

	t.Run("non_convergence", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Workflow.NonConvergenceMode = "enforce"
		})
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'round2'\n")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F1 | Kept | Bug | Closed | First bug in src/app.py:2 |",
			"| R2-F1 | Kept | Bug | Open | Second-round regression in src/app.py:2 |",
			"",
		}, "\n"))
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "two consecutive rounds on same file")

		// 1. Default (AckNonConvergence=false): 2 consecutive rounds FAIL sweep-prep and refuse --freeze!
		repFail, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(non_convergence fail) failed: %v", err)
		}
		if repFail.OK {
			t.Fatalf("expected OK=false without --ack-non-convergence, checks=%+v", repFail.Checks)
		}
		if repFail.FreezeActive {
			t.Fatalf("expected FreezeActive=false when non_convergence fails, got FreezePath=%q", repFail.FreezePath)
		}
		freezeState, fErr := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{HomeDir: home})
		if fErr != nil || freezeState.Active {
			t.Fatalf("expected no active freeze lockfile after non_convergence FAIL, got state=%+v err=%v", freezeState, fErr)
		}
		ncFail, ok := findCheck(repFail.Checks, "non_convergence")
		if !ok || ncFail.Status != checks.StatusFail {
			t.Fatalf("expected non_convergence FAIL, got (%+v, ok=%v)", ncFail, ok)
		}
		if !strings.Contains(ncFail.Detail, "src/app.py") || !strings.Contains(ncFail.Detail, "R1-R2") || !strings.Contains(ncFail.Detail, "--ack-non-convergence") {
			t.Errorf("expected non_convergence FAIL detail to cite src/app.py, R1-R2, and --ack-non-convergence, got %q", ncFail.Detail)
		}

		// 2. AckNonConvergence=true: downgrades non_convergence to WARN, returns OK=true, and acquires --freeze!
		repAck, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:           home,
			IncludeSkills:     Bool(false),
			Freeze:            true,
			AckNonConvergence: true,
			DiskUsageFn:       ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(non_convergence ack) failed: %v", err)
		}
		if !repAck.OK || !repAck.FreezeActive {
			t.Fatalf("expected OK=true and FreezeActive=true with AckNonConvergence=true, got ok=%v freeze=%v checks=%+v", repAck.OK, repAck.FreezeActive, repAck.Checks)
		}
		ncAck, ok := findCheck(repAck.Checks, "non_convergence")
		if !ok || ncAck.Status != checks.StatusWarn || !strings.Contains(ncAck.Detail, "acknowledged via --ack-non-convergence") {
			t.Fatalf("expected non_convergence WARN with ack note, got (%+v, ok=%v)", ncAck, ok)
		}
		if _, rErr := sweepreceipt.ReleaseFreeze(ctx, repo, sweepreceipt.FreezeOptions{HomeDir: home}); rErr != nil {
			t.Fatalf("ReleaseFreeze: %v", rErr)
		}

		// 3. --pre-commit mode also enforces fail-closed non_convergence unless AckNonConvergence=true.
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'round2-fix'\n")
		pcFail, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			PreCommit:     true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(pre-commit non_convergence fail) failed: %v", err)
		}
		if pcFail.OK {
			t.Fatalf("expected pre-commit OK=false on 2-round non-convergence without ack, checks=%+v", pcFail.Checks)
		}
		if pcNC, ok := findCheck(pcFail.Checks, "non_convergence"); !ok || pcNC.Status != checks.StatusFail {
			t.Fatalf("expected pre-commit non_convergence FAIL, got (%+v, ok=%v)", pcNC, ok)
		}
		pcAck, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:           home,
			IncludeSkills:     Bool(false),
			PreCommit:         true,
			AckNonConvergence: true,
			DiskUsageFn:       ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(pre-commit non_convergence ack) failed: %v", err)
		}
		if !pcAck.OK {
			t.Fatalf("expected pre-commit OK=true with AckNonConvergence=true, checks=%+v", pcAck.Checks)
		}
		if pcNC, ok := findCheck(pcAck.Checks, "non_convergence"); !ok || pcNC.Status != checks.StatusWarn {
			t.Fatalf("expected pre-commit non_convergence WARN with ack, got (%+v, ok=%v)", pcNC, ok)
		}

		// 4. Light profile skips non_convergence in --pre-commit mode (config-matrix parity).
		lightHome, lightRepo := initProjectRepo(t, t.TempDir(), func(c *config.Config) {
			c.Profile = "light"
			c.Workflow = config.DefaultWorkflowConfigForProfile("light")
		})
		writeFile(t, filepath.Join(lightRepo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F1 | Kept | Bug | Closed | First bug in src/app.py:2 |",
			"| R2-F1 | Kept | Bug | Open | Second-round regression in src/app.py:2 |",
			"",
		}, "\n"))
		runGitTest(t, lightRepo, "add", "-A")
		runGitTest(t, lightRepo, "commit", "-m", "light profile two rounds")
		writeFile(t, filepath.Join(lightRepo, "src", "app.py"), "def greet() -> str:\n    return 'light-fix'\n")
		pcLight, err := PrepareSweep(ctx, lightRepo, SweepOptions{
			HomeDir:       lightHome,
			IncludeSkills: Bool(false),
			PreCommit:     true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(light pre-commit) failed: %v", err)
		}
		if !pcLight.OK {
			t.Fatalf("expected light profile pre-commit OK=true without --ack-non-convergence, checks=%+v", pcLight.Checks)
		}
		if pcNC, ok := findCheck(pcLight.Checks, "non_convergence"); ok {
			t.Errorf("expected light profile pre-commit to skip non_convergence, got %+v", pcNC)
		}
	})

	t.Run("no_test_figures_base_ref", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), nil)

		// Create release/next ahead of main with a markdown doc containing a percentage figure.
		runGitTest(t, repo, "checkout", "-b", "release/next", "main")
		writeFile(t, filepath.Join(repo, "docs", "notes.md"), "# Notes\n\nBenchmark latency improved by 95%.\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "prior release/next doc with percentage")

		// Branch feature work off release/next touching only non-doc code.
		testutil.SetBranchPureFS(t, repo, "feat/on-release-next")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'release-next'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "feature commit on release/next")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			BaseRef:       String("release/next"),
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--base release/next) failed: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected OK=true when diffing against release/next, checks=%+v", rep.Checks)
		}
		fig, ok := findCheck(rep.Checks, "no_test_figures_in_docs")
		if !ok || fig.Status != checks.StatusPass {
			t.Fatalf("expected no_test_figures_in_docs PASS against release/next, got (%+v, ok=%v)", fig, ok)
		}
	})

	t.Run("freeze_skips_lockfile_on_pause_required", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.OrchestrationMode = "subagents"
			cfg.Specialists.TailorMissing = "prompt"
		})
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'pause-check'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "edit app without installed specialists")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			SkillsHome:    home,
			IncludeSkills: Bool(true),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--freeze with pause_required) failed: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected OK=true when only pause_required is set, checks=%+v", rep.Checks)
		}
		if rep.SpecialistRouting == nil || !rep.SpecialistRouting.PauseRequired {
			t.Fatalf("expected SpecialistRouting.PauseRequired=true, got %+v", rep.SpecialistRouting)
		}
		if rep.FreezeActive || rep.FreezePath != "" {
			t.Fatalf("expected --freeze NOT to acquire lockfile when pause_required=true, got active=%v path=%q", rep.FreezeActive, rep.FreezePath)
		}
		freezeState, err := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ReadFreezeState failed: %v", err)
		}
		if freezeState.Active {
			t.Fatalf("expected active_freeze.json not to exist on disk when pause_required=true, got %+v", freezeState)
		}

		// Under single-agent mode, pause_required is false so --freeze acquires the lockfile normally.
		saHome, saRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.OrchestrationMode = "single-agent"
			cfg.Specialists.TailorMissing = "prompt"
		})
		writeFile(t, filepath.Join(saRepo, "src", "app.py"), "def greet() -> str:\n    return 'single-agent-freeze'\n")
		runGitTest(t, saRepo, "add", "-A")
		runGitTest(t, saRepo, "commit", "-m", "edit app in single-agent mode")

		saRep, err := PrepareSweep(ctx, saRepo, SweepOptions{
			HomeDir:       saHome,
			SkillsHome:    saHome,
			IncludeSkills: Bool(true),
			Freeze:        true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--freeze in single-agent) failed: %v", err)
		}
		if !saRep.OK || !saRep.FreezeActive || saRep.FreezePath == "" {
			t.Fatalf("expected single-agent --freeze to acquire lockfile, got ok=%v active=%v path=%q", saRep.OK, saRep.FreezeActive, saRep.FreezePath)
		}
	})

	t.Run("findings_hygiene_uses_resolved_diff_base", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Workflow.FindingsHygieneMode = "enforce"
		})

		// Feature branch edits only src/app.py.
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'feature-only'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "feature app edit")

		// Advance main AFTER feat/work diverged with an unrelated Dropped finding on main.
		// Using resolved merge-base (DiffBase) must NOT falsely flag R0-F1 as deleted on feat/work.
		runGitTest(t, repo, "checkout", "main")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R0-F1 | Dropped | — | Dropped | Reason: unrelated finding added on main after divergence |",
			"",
		}, "\n"))
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "advance main with unrelated dropped finding")
		runGitTest(t, repo, "checkout", "feat/work")

		passRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(diverged main) failed: %v", err)
		}
		if !passRep.OK {
			t.Fatalf("expected OK=true when unrelated Dropped finding was added on main after merge-base, checks=%+v", passRep.Checks)
		}
		fhPass, ok := findCheck(passRep.Checks, "findings_hygiene")
		if !ok || fhPass.Status != checks.StatusPass {
			t.Fatalf("expected findings_hygiene PASS using merge-base DiffBase, got (%+v, ok=%v)", fhPass, ok)
		}

		// Branching off release/next where R1-F9 (Dropped) existed at merge-base and deleting it
		// MUST fail findings_hygiene using resolved DiffBase (even though main never had R1-F9).
		runGitTest(t, repo, "checkout", "-b", "release/next", "main")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F9 | Dropped | — | Dropped | Reason: out of bar nit |",
			"",
		}, "\n"))
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "record dropped finding on release/next")

		testutil.SetBranchPureFS(t, repo, "feat/delete-dropped")
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "delete committed dropped finding from base")

		failRep, err := PrepareSweep(ctx, repo, SweepOptions{
			BaseRef:       String("release/next"),
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(deleted base dropped finding) failed: %v", err)
		}
		if failRep.OK {
			t.Fatalf("expected OK=false when branch deletes a Dropped finding committed at DiffBase, checks=%+v", failRep.Checks)
		}
		fhFail, ok := findCheck(failRep.Checks, "findings_hygiene")
		if !ok || fhFail.Status != checks.StatusFail || !strings.Contains(fhFail.Detail, "R1-F9") {
			t.Fatalf("expected findings_hygiene FAIL citing R1-F9, got (%+v, ok=%v)", fhFail, ok)
		}
	})

	t.Run("home_forwarding_external_global_findings_hygiene", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		customHome := filepath.Join(base, "custom-home")
		repo := filepath.Join(base, "repo")
		if err := os.MkdirAll(customHome, 0o755); err != nil {
			t.Fatalf("mkdir customHome: %v", err)
		}
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatalf("mkdir repo: %v", err)
		}

		// Global Mode repo (no .stewardkit.toml).
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hello'\n")
		initGitMainAndBranch(t, repo, "initial commit", "feat/global-ext-home")
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'hello custom home'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "edit app")

		// Enable projectless.state_mode = "external" under customHome user config.
		userCfgPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: customHome})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		writeFile(t, userCfgPath, "[maldrek.projectless]\nstate_mode = \"external\"\n\n[maldrek.workflow]\nfindings_hygiene_mode = \"enforce\"\n")

		// Write a violating external findings ledger (Dropped row missing reason) under customHome.
		extDir, err := config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: customHome})
		if err != nil {
			t.Fatalf("ExternalStateDir: %v", err)
		}
		writeFile(t, filepath.Join(extDir, "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Findings",
			"| ID | Triage | Bar | Status | Summary |",
			"|---|---|---|---|---|",
			"| R1-F2 | Dropped | — | Dropped | — |",
			"",
		}, "\n"))

		assertFindingsHygieneFailed := func(t *testing.T, label string, okFlag bool, checkList []checks.CheckResult) {
			t.Helper()
			if okFlag {
				t.Fatalf("%s: expected OK=false from customHome external findings ledger, checks=%+v", label, checkList)
			}
			fh, ok := findCheck(checkList, "findings_hygiene")
			if !ok || fh.Status != checks.StatusFail {
				t.Fatalf("%s: expected findings_hygiene FAIL from customHome, got (%+v, ok=%v)", label, fh, ok)
			}
			if !strings.Contains(strings.ToLower(fh.Detail), "missing reason") {
				t.Errorf("%s: expected detail citing missing reason, got %q", label, fh.Detail)
			}
		}

		// 1. PrepareBaselineSweep (--baseline --home <custom_home>)
		baseRep, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
			HomeDir:       customHome,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(--home customHome) failed: %v", err)
		}
		assertFindingsHygieneFailed(t, "PrepareBaselineSweep", baseRep.OK, baseRep.Checks)

		// 2. PrepareSweep with Simplify + ScopePaths (--simplify --scope --home <custom_home>)
		simpRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       customHome,
			Simplify:      true,
			ScopePaths:    []string{"src/app.py"},
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--simplify --scope --home customHome) failed: %v", err)
		}
		assertFindingsHygieneFailed(t, "PrepareSweep(--simplify --scope)", simpRep.OK, simpRep.Checks)

		// 3. Standard diff-scoped PrepareSweep (--home <custom_home>)
		diffRep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       customHome,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--home customHome) failed: %v", err)
		}
		assertFindingsHygieneFailed(t, "PrepareSweep(diff)", diffRep.OK, diffRep.Checks)
	})

	t.Run("gate13_removed_safety_guard_triggers_security_audit", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		runGitTest(t, repo, "checkout", "main")
		writeFile(t, filepath.Join(repo, "pkg", "store.go"), "package store\n\nimport \"os\"\n\nfunc openSafe(dir string) (*os.Root, error) {\n\treturn os.OpenRoot(dir)\n}\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "add OpenRoot guard")
		testutil.SetBranchPureFS(t, repo, "feat/remove-guard")

		writeFile(t, filepath.Join(repo, "pkg", "store.go"), "package store\n\nfunc openSafe(dir string) error {\n\treturn nil\n}\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "remove OpenRoot guard")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(removed guard) failed: %v", err)
		}
		if !rep.OK || !rep.SecurityAuditEnabled || !rep.SecurityAuditRequired {
			t.Fatalf("expected OK=true SecurityAuditRequired=true on removed os.OpenRoot, got ok=%v enabled=%v required=%v triggers=%+v", rep.OK, rep.SecurityAuditEnabled, rep.SecurityAuditRequired, rep.SecurityTriggers)
		}
		foundGuard := false
		for _, tr := range rep.SecurityTriggers {
			if tr.Category == "removed_safety_guard" && tr.Path == "pkg/store.go" {
				foundGuard = true
				break
			}
		}
		if !foundGuard {
			t.Errorf("expected removed_safety_guard trigger for pkg/store.go, got %+v", rep.SecurityTriggers)
		}
		if !containsString(rep.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) {
			t.Errorf("expected security-audit in RequiredReviewPasses, got %v", rep.RequiredReviewPasses)
		}
		if !strings.Contains(rep.BundleMarkdown, "**Security Audit Required:** yes") {
			t.Errorf("expected BundleMarkdown to indicate Security Audit Required: yes")
		}
	})

	t.Run("gate13_configured_audit_paths", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.SecurityAuditPaths = []string{"internal/billing/**"}
			cfg.Bar.PerformanceAuditPaths = []string{"internal/render/*.go"}
		})
		writeFile(t, filepath.Join(repo, "internal", "billing", "ledger.go"), "package billing\n\nfunc Total() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "internal", "render", "frame.go"), "package render\n\nfunc Draw() int { return 2 }\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "touch configured audit paths")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:       home,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(configured audit paths) failed: %v", err)
		}
		if !rep.SecurityAuditRequired || !rep.PerformanceAuditRequired {
			t.Fatalf("expected both security and performance audits required, got sec=%v perf=%v", rep.SecurityAuditRequired, rep.PerformanceAuditRequired)
		}
		if !containsString(rep.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) || !containsString(rep.RequiredReviewPasses, sweepreceipt.PassPerformanceAudit) {
			t.Errorf("expected both audit passes in RequiredReviewPasses, got %v", rep.RequiredReviewPasses)
		}
		secMatch, perfMatch := false, false
		for _, tr := range rep.SecurityTriggers {
			if tr.Category == "configured_audit_path" && tr.Path == "internal/billing/ledger.go" {
				secMatch = true
			}
		}
		for _, tr := range rep.PerformanceTriggers {
			if tr.Category == "configured_audit_path" && tr.Path == "internal/render/frame.go" {
				perfMatch = true
			}
		}
		if !secMatch || !perfMatch {
			t.Errorf("expected configured_audit_path triggers for both files, got sec=%+v perf=%+v", rep.SecurityTriggers, rep.PerformanceTriggers)
		}
	})

	t.Run("gate13_tri_state_modes_always_and_off", func(t *testing.T) {
		t.Parallel()
		// 1. always mode triggers both audits on a neutral file.
		alwaysHome, alwaysRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.SecurityAuditMode = "always"
			cfg.Bar.PerformanceAuditMode = "always"
		})
		writeFile(t, filepath.Join(alwaysRepo, "src", "app.py"), "def greet() -> str:\n    return 'always'\n")
		runGitTest(t, alwaysRepo, "add", "-A")
		runGitTest(t, alwaysRepo, "commit", "-m", "neutral change under always mode")

		alwaysRep, err := PrepareSweep(ctx, alwaysRepo, SweepOptions{
			HomeDir:       alwaysHome,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(always mode) failed: %v", err)
		}
		if !alwaysRep.SecurityAuditRequired || !alwaysRep.PerformanceAuditRequired {
			t.Fatalf("always mode should require both audits, got sec=%v perf=%v", alwaysRep.SecurityAuditRequired, alwaysRep.PerformanceAuditRequired)
		}
		if !containsString(alwaysRep.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) || !containsString(alwaysRep.RequiredReviewPasses, sweepreceipt.PassPerformanceAudit) {
			t.Errorf("always mode missing audit passes in RequiredReviewPasses: %v", alwaysRep.RequiredReviewPasses)
		}

		// 2. off mode disables both audits and prevents perf_prescreen escalation even on sensitive paths.
		offHome, offRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.SecurityAuditMode = "off"
			cfg.Bar.PerformanceAuditMode = "off"
		})
		writeFile(t, filepath.Join(offRepo, "src", "auth", "token.py"), "import re\n\ndef check(items):\n    for x in items:\n        re.compile(x)\n")
		runGitTest(t, offRepo, "add", "-A")
		runGitTest(t, offRepo, "commit", "-m", "sensitive change under off mode")

		offRep, err := PrepareSweep(ctx, offRepo, SweepOptions{
			HomeDir:       offHome,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(off mode) failed: %v", err)
		}
		if offRep.SecurityAuditEnabled || offRep.SecurityAuditRequired || offRep.PerformanceAuditEnabled || offRep.PerformanceAuditRequired {
			t.Fatalf("off mode must disable both audits, got sec=(%v,%v) perf=(%v,%v)", offRep.SecurityAuditEnabled, offRep.SecurityAuditRequired, offRep.PerformanceAuditEnabled, offRep.PerformanceAuditRequired)
		}
		if containsString(offRep.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) || containsString(offRep.RequiredReviewPasses, sweepreceipt.PassPerformanceAudit) {
			t.Errorf("off mode must not include audit passes in RequiredReviewPasses: %v", offRep.RequiredReviewPasses)
		}
	})

	t.Run("gate13_cli_force_flags_override_off_mode_and_benign_diff", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.SecurityAuditMode = "off"
			cfg.Bar.PerformanceAuditMode = "off"
			cfg.OrchestrationMode = "subagents"
		})
		installTestSkills(t, home)
		writeFile(t, filepath.Join(repo, "src", "app.py"), "def greet() -> str:\n    return 'forced'\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "benign edit with forced audits")

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			HomeDir:               home,
			SkillsHome:            home,
			IncludeSkills:         Bool(true),
			ForceSecurityAudit:    true,
			ForcePerformanceAudit: true,
			DiskUsageFn:           ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(forced audits) failed: %v", err)
		}
		if !rep.SecurityAuditEnabled || !rep.SecurityAuditRequired || !rep.PerformanceAuditEnabled || !rep.PerformanceAuditRequired {
			t.Fatalf("force flags must enable and require both audits even when mode=off, got sec=(%v,%v) perf=(%v,%v)", rep.SecurityAuditEnabled, rep.SecurityAuditRequired, rep.PerformanceAuditEnabled, rep.PerformanceAuditRequired)
		}
		if !containsString(rep.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) || !containsString(rep.RequiredReviewPasses, sweepreceipt.PassPerformanceAudit) {
			t.Errorf("forced audits must populate RequiredReviewPasses, got %v", rep.RequiredReviewPasses)
		}
		if rep.SpecialistRouting == nil {
			t.Fatalf("expected SpecialistRouting to be populated")
		}
		hasSecDomain, hasPerfDomain := false, false
		for _, d := range rep.SpecialistRouting.Domains {
			if d.Domain == "security-audit" {
				hasSecDomain = true
			}
			if d.Domain == "performance-audit" {
				hasPerfDomain = true
			}
		}
		if !hasSecDomain || !hasPerfDomain {
			t.Errorf("expected forced audits to bind security-audit and performance-audit domains, got %+v", rep.SpecialistRouting.Domains)
		}
		hasForcedSec := false
		for _, trig := range rep.SecurityTriggers {
			if trig.Category == "forced_by_cli" {
				hasForcedSec = true
			}
		}
		if !hasForcedSec {
			t.Errorf("expected forced_by_cli security trigger on benign diff, got %+v", rep.SecurityTriggers)
		}
	})

	t.Run("c2_option_a_zero_change_exit_wins_and_c5_disabled_wording", func(t *testing.T) {
		t.Parallel()
		// 1. Exempt-only diff (zero_change_exit = true) with ForceSecurityAudit/ForcePerformanceAudit stays zero-change consistently across JSON, Markdown, and VerifySweep.
		zHome, zRepo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Bar.SecurityAuditMode = "off"
			cfg.Bar.PerformanceAuditMode = "off"
			cfg.Bar.RequireTestsDocParity = false
		})
		writeFile(t, filepath.Join(zRepo, "docs", "findings.md"), "# Findings\n\nExempt-only update.\n")
		runGitTest(t, zRepo, "add", "docs/findings.md")
		runGitTest(t, zRepo, "commit", "-m", "exempt-only change")

		zRep, err := PrepareSweep(ctx, zRepo, SweepOptions{
			HomeDir:               zHome,
			SkillsHome:            zHome,
			IncludeSkills:         Bool(true),
			ForceSecurityAudit:    true,
			ForcePerformanceAudit: true,
			DiskUsageFn:           ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(exempt-only forced) failed: %v", err)
		}
		if !zRep.ZeroChangeExit {
			t.Fatalf("expected ZeroChangeExit=true on exempt-only diff")
		}
		if zRep.SecurityAuditRequired || zRep.PerformanceAuditRequired {
			t.Errorf("zero_change_exit=true must not require audits: sec=%v perf=%v", zRep.SecurityAuditRequired, zRep.PerformanceAuditRequired)
		}
		if len(zRep.RequiredReviewPasses) != 0 {
			t.Errorf("zero_change_exit=true must emit empty RequiredReviewPasses, got %v", zRep.RequiredReviewPasses)
		}
		if zRep.SpecialistRouting != nil {
			t.Errorf("zero_change_exit=true must skip SpecialistRouting, got %+v", zRep.SpecialistRouting)
		}
		if !strings.Contains(zRep.BundleMarkdown, "Zero-Change Exit") {
			t.Errorf("expected Zero-Change Exit notice in BundleMarkdown")
		}
		if !strings.Contains(zRep.BundleMarkdown, "**Security Audit Required:** disabled (`bar.security_audit_mode = \"off\"`)") {
			t.Errorf("expected updated disabled security audit banner in BundleMarkdown")
		}
		if !strings.Contains(zRep.BundleMarkdown, "**Performance Audit Required:** disabled (`bar.performance_audit_mode = \"off\"`)") {
			t.Errorf("expected updated disabled performance audit banner in BundleMarkdown")
		}
		vRes, vErr := sweepreceipt.VerifyReceipt(ctx, zRepo, sweepreceipt.VerifyOptions{HomeDir: zHome})
		if vErr != nil || !vRes.OK {
			t.Errorf("VerifyReceipt on exempt-only forced sweep expected OK=true, got res=%+v err=%v", vRes, vErr)
		}

		// 2. Empty pre-commit diff with ForceSecurityAudit/ForcePerformanceAudit honors zero_change_exit = true cleanly.
		pcRep, err := PrepareSweep(ctx, zRepo, SweepOptions{
			HomeDir:               zHome,
			SkillsHome:            zHome,
			IncludeSkills:         Bool(true),
			PreCommit:             true,
			ForceSecurityAudit:    true,
			ForcePerformanceAudit: true,
			DiskUsageFn:           ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(empty pre-commit forced) failed: %v", err)
		}
		if !pcRep.ZeroChangeExit || pcRep.SecurityAuditRequired || pcRep.PerformanceAuditRequired || pcRep.SpecialistRouting != nil {
			t.Errorf("empty pre-commit forced sweep expected zero_change_exit=true, no required audits, nil routing; got zc=%v sec=%v perf=%v routing=%v",
				pcRep.ZeroChangeExit, pcRep.SecurityAuditRequired, pcRep.PerformanceAuditRequired, pcRep.SpecialistRouting)
		}

		// 3. Baseline sweep with 0 tracked chunks does not mark overall audits required even when Force* flags are set.
		bHome := t.TempDir()
		bRepo := filepath.Join(t.TempDir(), "empty_baseline_repo")
		if err := os.MkdirAll(bRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, bRepo, "main")
		runGitTest(t, bRepo, "commit", "--allow-empty", "-m", "empty baseline")
		testutil.SetBranchPureFS(t, bRepo, "feat/empty-baseline")

		bRep, err := PrepareBaselineSweep(ctx, bRepo, BaselineOptions{
			HomeDir:               bHome,
			IncludeSkills:         Bool(false),
			SkipChecks:            true,
			ForceSecurityAudit:    true,
			ForcePerformanceAudit: true,
			DiskUsageFn:           ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(0 chunks forced) failed: %v", err)
		}
		if len(bRep.Chunks) != 0 || bRep.SecurityAuditRequired || bRep.PerformanceAuditRequired {
			t.Errorf("0-chunk baseline expected 0 chunks and no required audits, got chunks=%d sec=%v perf=%v",
				len(bRep.Chunks), bRep.SecurityAuditRequired, bRep.PerformanceAuditRequired)
		}
	})

	t.Run("PRE130B_SEC6_CoreIgnorecaseMonorepoScopeParity", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeClean := filepath.Join(tmp, "home-clean")
		homeDirty := filepath.Join(tmp, "home-dirty")
		for _, d := range []string{homeClean, homeDirty} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}

		mono := filepath.Join(tmp, "mono")
		trackedSub := filepath.Join(mono, "Services", "Api")
		if err := os.MkdirAll(trackedSub, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.CloneGitRepo(t, mono, "main")
		runGitTest(t, mono, "config", "core.ignorecase", "true")

		tomlCfg := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\norchestration_mode = \"subagents\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n\n[maldrek.bar]\nrequire_tests_doc_parity = false\nno_test_figures_in_docs = false\nsecurity_audit_mode = \"auto\"\n"
		mainGo := "package api\n\nfunc Health() string { return \"ok\" }\n"
		writeF := func(p, content string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		writeF(filepath.Join(trackedSub, ".stewardkit.toml"), tomlCfg)
		writeF(filepath.Join(trackedSub, "main.go"), mainGo)
		runGitTest(t, mono, "add", ".")
		runGitTest(t, mono, "commit", "-m", "initial monorepo service")
		testutil.SetBranchPureFS(t, mono, "feat/icase-monorepo")

		// Commit a security-sensitive file with a synthetic secret under Services/Api/auth.go.
		fakeToken := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		authGo := "package api\n\nimport \"crypto/subtle\"\n\nconst leaked = \"" + fakeToken + "\"\n\nfunc VerifyToken(a, b []byte) bool {\n\treturn subtle.ConstantTimeCompare(a, b) == 1\n}\n"
		writeF(filepath.Join(trackedSub, "auth.go"), authGo)
		runGitTest(t, mono, "add", "Services/Api/auth.go")
		runGitTest(t, mono, "commit", "-m", "add auth verification")

		// Create lowercase on-disk subpath services/api while Git index/HEAD retains Services/Api/...
		// cleanly on BOTH case-insensitive (macOS/Windows) and case-sensitive (Linux) filesystems.
		subDir := filepath.Join(mono, "services", "api")
		if _, err := os.Stat(subDir); err == nil {
			if err := os.Rename(filepath.Join(mono, "Services"), filepath.Join(mono, "Services_tmp")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(mono, "Services_tmp"), filepath.Join(mono, "services")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(mono, "services", "Api"), filepath.Join(mono, "services", "Api_tmp")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(mono, "services", "Api_tmp"), subDir); err != nil {
				t.Fatal(err)
			}
		} else {
			writeF(filepath.Join(subDir, ".stewardkit.toml"), tomlCfg)
			writeF(filepath.Join(subDir, "main.go"), mainGo)
			writeF(filepath.Join(subDir, "auth.go"), authGo)
			writeF(filepath.Join(mono, ".git", "info", "exclude"), "/services/\n")
		}

		// 1. Clean PrepareSweep: sees Services/Api/auth.go via :(icase,literal)services/api,
		// triggers security audit + secret prescreen, and mints a receipt requiring security-audit.
		repClean, err := PrepareSweep(ctx, subDir, SweepOptions{
			HomeDir:       homeClean,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(icase clean): %v", err)
		}
		if repClean.Dirty {
			t.Fatalf("PrepareSweep(icase clean) Dirty=true (%v), want false", repClean.DirtyFiles)
		}
		if repClean.ZeroChangeExit {
			t.Fatalf("PrepareSweep(icase clean) ZeroChangeExit=true, want false")
		}
		hasAuthRev := false
		for _, cf := range repClean.ReviewableFiles {
			if cf.Path == "auth.go" {
				hasAuthRev = true
				break
			}
		}
		if !hasAuthRev {
			t.Errorf("PrepareSweep(icase clean) ReviewableFiles = %+v, want auth.go", repClean.ReviewableFiles)
		}
		if strings.TrimSpace(repClean.DiffText) == "" {
			t.Errorf("PrepareSweep(icase clean) DiffText is empty, want non-empty diff for Services/Api/auth.go")
		}
		if !repClean.SecurityAuditRequired {
			t.Errorf("PrepareSweep(icase clean) SecurityAuditRequired = false, want true")
		}
		hasSecretFinding := false
		for _, pf := range repClean.PrescreenFindings {
			if pf.Category == "secret" {
				hasSecretFinding = true
				break
			}
		}
		if !hasSecretFinding {
			t.Errorf("PrepareSweep(icase clean) PrescreenFindings = %+v, want secret_scan finding", repClean.PrescreenFindings)
		}
		if !containsString(repClean.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) {
			t.Errorf("PrepareSweep(icase clean) RequiredReviewPasses = %v, want security-audit", repClean.RequiredReviewPasses)
		}
		verClean, vErr := sweepreceipt.VerifyReceipt(ctx, subDir, sweepreceipt.VerifyOptions{
			BaseRef: "main",
			HomeDir: homeClean,
		})
		if vErr != nil {
			t.Fatalf("VerifyReceipt(icase clean): %v", vErr)
		}
		if !containsString(verClean.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) {
			t.Errorf("minted receipt RequiredReviewPasses = %v, want security-audit", verClean.RequiredReviewPasses)
		}

		// 2. PrepareBaselineSweep: git ls-files --stage -z -- :(icase,literal)services/api discovers tracked files.
		baseRep, err := PrepareBaselineSweep(ctx, subDir, BaselineOptions{
			HomeDir:       homeClean,
			IncludeSkills: Bool(false),
			SkipChecks:    true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(icase): %v", err)
		}
		if baseRep.TotalTrackedFiles < 3 || len(baseRep.Chunks) == 0 {
			t.Errorf("PrepareBaselineSweep(icase) TotalTrackedFiles=%d Chunks=%d, want >=3 files and >=1 chunk", baseRep.TotalTrackedFiles, len(baseRep.Chunks))
		}
		foundBaselineAuth := false
		for _, ch := range baseRep.Chunks {
			if containsString(ch.Files, "auth.go") {
				foundBaselineAuth = true
				break
			}
		}
		if !foundBaselineAuth {
			t.Errorf("PrepareBaselineSweep(icase) chunks did not include auth.go: %+v", baseRep.Chunks)
		}

		// 3. Dirty working-tree modification under Services/Api/main.go:
		// (a) PrepareSweep sees Dirty=true and refuses to mint a receipt;
		// (b) preparePreCommitSweep sees main.go + auth.go and SecurityAuditRequired=true;
		// (c) prepareSimplifyScopeSweep sees Dirty=true.
		writeF(filepath.Join(trackedSub, "main.go"), "package api\n\nfunc Health() string { return \"dirty\" }\n")

		repDirty, err := PrepareSweep(ctx, subDir, SweepOptions{
			HomeDir:       homeDirty,
			IncludeSkills: Bool(false),
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(icase dirty): %v", err)
		}
		if !repDirty.Dirty || !containsString(repDirty.DirtyFiles, "main.go") {
			t.Errorf("PrepareSweep(icase dirty) Dirty=%v DirtyFiles=%v, want true containing main.go", repDirty.Dirty, repDirty.DirtyFiles)
		}
		if strings.Contains(repDirty.BundleMarkdown, "recorded in external sweep receipt store.") {
			t.Errorf("PrepareSweep(icase dirty) must not record pending receipt when dirty")
		}
		verDirty, vdErr := sweepreceipt.VerifyReceipt(ctx, subDir, sweepreceipt.VerifyOptions{
			BaseRef: "main",
			HomeDir: homeDirty,
		})
		if vdErr != nil || verDirty.OK || len(verDirty.RequiredReviewPasses) != 0 {
			t.Errorf("VerifyReceipt(icase dirty) = (%+v, %v), want no receipt minted", verDirty, vdErr)
		}

		// Stage an uncommitted security-sensitive edit to Services/Api/auth.go while leaving
		// Services/Api/main.go unstaged so pre-commit verifies BOTH staged and unstaged :(icase,literal) paths.
		// Use -f because on case-sensitive Linux, /services/ in .git/info/exclude matches Services under core.ignorecase=true.
		writeF(filepath.Join(trackedSub, "auth.go"), authGo+"\nfunc VerifyAdmin(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }\n")
		runGitTest(t, mono, "add", "-f", "Services/Api/auth.go")

		repPC, err := PrepareSweep(ctx, subDir, SweepOptions{
			HomeDir:       homeDirty,
			IncludeSkills: Bool(false),
			PreCommit:     true,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(icase pre-commit): %v", err)
		}
		pcPaths := make([]string, 0, len(repPC.ReviewableFiles))
		for _, cf := range repPC.ReviewableFiles {
			pcPaths = append(pcPaths, cf.Path)
		}
		if !containsString(pcPaths, "main.go") || !containsString(pcPaths, "auth.go") {
			t.Errorf("pre-commit ReviewableFiles = %v, want main.go and auth.go", pcPaths)
		}
		if !repPC.SecurityAuditRequired {
			t.Errorf("pre-commit SecurityAuditRequired = false, want true")
		}

		repSimp, err := PrepareSweep(ctx, subDir, SweepOptions{
			HomeDir:       homeDirty,
			IncludeSkills: Bool(false),
			Simplify:      true,
			ScopePaths:    []string{"auth.go"},
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(icase simplify --scope): %v", err)
		}
		if !repSimp.Dirty || !containsString(repSimp.DirtyFiles, "main.go") {
			t.Errorf("simplify --scope Dirty=%v DirtyFiles=%v, want true containing main.go", repSimp.Dirty, repSimp.DirtyFiles)
		}
	})
}

func TestPrepareSweepVerifierReleaseTierMapAndHarnessFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	home := t.TempDir()
	cacheDir := t.TempDir()

	testutil.CloneGitRepo(t, repo, "main")
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/demo\n\ngo 1.24.0\n")
	writeFile(t, filepath.Join(repo, "docs", "intent.md"), "# Intent\n")
	writeFile(t, filepath.Join(repo, ".stewardkit.toml"), `[maldrek]
schema_version = 1
profile = "strict"
orchestration_mode = "subagents"
harnesses = ["claude", "antigravity"]

[maldrek.bar]
require_tests_doc_parity = false
verifier_audit_mode = "auto"
release_audit_mode = "auto"

[maldrek.hygiene]
min_free_disk_gb = 0

[maldrek.specialists]
tailor_missing = "auto"
storage = "cache"
`)
	// Personal tier_map in local config with two harnesses.
	writeFile(t, filepath.Join(repo, ".stewardkit.local.toml"), `[maldrek.specialists]
model_routing = "recommended"
coordinator_model_routing = "advisory"

[maldrek.specialists.tier_map.antigravity]
lightweight = "Gemini Hydrogen (Low)"
standard = ["Gemini Helium (Medium)", "Claude Sonnet (Medium)"]
flagship = "Gemini Neon (High)"
frontier = "Gemini Carbon (High)"

[maldrek.specialists.tier_map.claude]
lightweight = "haiku"
standard = "sonnet"
flagship = "opus"
`)
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "init")
	testutil.SetBranchPureFS(t, repo, "feat/release-cli")

	// Touch CLI + release surface so both verifier and release-manager trigger.
	writeFile(t, filepath.Join(repo, "cmd", "demo", "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(repo, "CHANGELOG.md"), "## v1.0.0\n- release\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "cli and changelog")

	rep, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		SkipChecks:       true,
		CacheDirOverride: cacheDir,
		Harnesses:        []string{"claude"},
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	if !rep.VerifierAuditEnabled || !rep.VerifierAuditRequired || len(rep.VerifierTriggers) == 0 {
		t.Errorf("expected verifier audit triggered, got enabled=%v req=%v trigs=%+v", rep.VerifierAuditEnabled, rep.VerifierAuditRequired, rep.VerifierTriggers)
	}
	if !rep.ReleaseAuditEnabled || !rep.ReleaseAuditRequired || len(rep.ReleaseTriggers) == 0 {
		t.Errorf("expected release audit triggered, got enabled=%v req=%v trigs=%+v", rep.ReleaseAuditEnabled, rep.ReleaseAuditRequired, rep.ReleaseTriggers)
	}
	if !containsString(rep.RequiredReviewPasses, "verifier") || !containsString(rep.RequiredReviewPasses, "release-manager") {
		t.Errorf("RequiredReviewPasses missing verifier/release-manager: %v", rep.RequiredReviewPasses)
	}
	for _, want := range []string{
		"## Verifier Audit Trigger",
		"## Release Audit Trigger",
		"## Coordinator Binding & Self-Recommendation",
		"### Configured Harness Model Tier Map",
		"| Domain | Matched Specialist | Source | Path | Score / Freshness | Model Tier | Effort |",
		"--pass verifier",
		"--pass release-manager",
		"--model-tier ",
		"--effort ",
		"| `claude` |",
	} {
		if !strings.Contains(rep.BundleMarkdown, want) {
			t.Errorf("bundle missing %q\n---\n%s", want, rep.BundleMarkdown)
		}
	}
	// --harness claude filtered out antigravity from rendered tier_map.
	if strings.Contains(rep.BundleMarkdown, "| `antigravity` |") {
		t.Errorf("expected --harness claude to filter antigravity out of tier_map:\n%s", rep.BundleMarkdown)
	}

	// Invalid harness fails closed.
	if _, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		SkipChecks:       true,
		CacheDirOverride: cacheDir,
		Harnesses:        []string{"not-a-harness"},
	}); err == nil {
		t.Errorf("expected fail-closed error on unknown harness")
	}

	// Zero-change exit has zero verifier/release triggers and empty required_review_passes.
	runGitTest(t, repo, "checkout", "-b", "feat/zero-change", "main")
	zRep, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:            home,
		DiskUsageFn:        ampleDisk,
		SkipChecks:         true,
		ForceVerifierAudit: true,
		ForceReleaseAudit:  true,
		CacheDirOverride:   cacheDir,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(zero-change): %v", err)
	}
	if !zRep.ZeroChangeExit || zRep.VerifierAuditRequired || zRep.ReleaseAuditRequired || len(zRep.RequiredReviewPasses) != 0 || zRep.SpecialistRouting != nil {
		t.Errorf("zero-change exit should have zero triggers, [] passes, and nil routing, got z=%v ver=%v rel=%v passes=%v sr=%v",
			zRep.ZeroChangeExit, zRep.VerifierAuditRequired, zRep.ReleaseAuditRequired, zRep.RequiredReviewPasses, zRep.SpecialistRouting)
	}
}

func TestRenderCoordinatorCitationDynamicBacktickFence(t *testing.T) {
	t.Parallel()

	// Tailored coordinator binding whose name/path contain backticks must use
	// dynamic multi-backtick fences (CommonMark §6.1) instead of breaking out of
	// a fixed single-backtick span.
	srTailored := &skills.DiffSkillRouting{
		CoordinatorRecommendation: &skills.CoordinatorRecommendation{
			Phase:  "routine",
			Tier:   "standard",
			Effort: "medium",
			Reason: "routine orchestration",
			Binding: &skills.DomainSkillMatchJSON{
				Domain:  "coordinator",
				Matched: true,
				Source:  "repo",
				TailoredSkill: &skills.TailoredSkillBinding{
					Name:    "coord`injected`skill",
					Domain:  "coordinator",
					Path:    ".stewardkit/specialists/coord``dir/SKILL.md",
					Storage: "repo",
				},
			},
		},
	}
	tailoredOut := strings.Join(renderCoordinatorRecommendationLines(srTailored, "standard"), "\n")
	wantTailoredCite := "```Loaded skill: coord`injected`skill (.stewardkit/specialists/coord``dir/SKILL.md) [tailored]```"
	if !strings.Contains(tailoredOut, wantTailoredCite) {
		t.Errorf("tailored coordinator citation broke CommonMark inline-code fence:\ngot:\n%s\nwant substring:\n%s", tailoredOut, wantTailoredCite)
	}

	// Installed coordinator binding with backticks in name/path also uses dynamic fence.
	srInstalled := &skills.DiffSkillRouting{
		CoordinatorRecommendation: &skills.CoordinatorRecommendation{
			Phase:  "routine",
			Tier:   "standard",
			Effort: "medium",
			Reason: "routine orchestration",
			Binding: &skills.DomainSkillMatchJSON{
				Domain:  "coordinator",
				Matched: true,
				Source:  "installed",
				Matches: []skills.SkillMatchJSON{
					{
						Name: "inst`coord",
						Path: "/skills/inst`coord/SKILL.md",
					},
				},
			},
		},
	}
	installedOut := strings.Join(renderCoordinatorRecommendationLines(srInstalled, "strict"), "\n")
	wantInstalledCite := "``Loaded skill: inst`coord (/skills/inst`coord/SKILL.md)``"
	if !strings.Contains(installedOut, wantInstalledCite) {
		t.Errorf("installed coordinator citation broke CommonMark inline-code fence:\ngot:\n%s\nwant substring:\n%s", installedOut, wantInstalledCite)
	}
}

func TestSweepPrepRound1OpenFindingsFreezeInlineTierMapAndSingleBaselineHeader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	testutil.CloneGitRepo(t, repo, "main")
	// Write a standard-profile project repo so routine Turn 0 wouldn't escalate without open findings or freeze.
	writeFile(t, filepath.Join(repo, ".gitignore"), ".stewardkit.local.toml\n")
	writeFile(t, filepath.Join(repo, ".stewardkit.toml"), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\norchestration_mode = \"auto\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n\n[maldrek.bar]\nrequire_tests_doc_parity = false\n\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n")
	writeFile(t, filepath.Join(repo, ".stewardkit.local.toml"), "[maldrek.specialists.tier_map.claude]\nlightweight = [\"c-lite\"]\nstandard = [\"c-std\"]\nflagship = [\"c-flag\"]\nfrontier = [\"c-front\"]\n")
	writeFile(t, filepath.Join(repo, "src", "app.go"), "package app\n\nfunc Run() int { return 1 }\n")
	if _, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{}); err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "init")

	testutil.SetBranchPureFS(t, repo, "feat/round1-signals")
	writeFile(t, filepath.Join(repo, "src", "app.go"), "package app\n\nfunc Run() int { return 2 }\n")
	if _, err := findings.RecordFinding(ctx, repo, findings.RecordOptions{
		FindingID: "F-1",
		Status:    "Open",
		Summary:   "Open Round-1 finding",
		Triage:    "Keep",
		Bar:       "Bug",
		HomeDir:   home,
	}); err != nil {
		t.Fatalf("RecordFinding: %v", err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "feat: touch app with open finding")

	// 1. Round 1 (PrevSHA == nil) with open finding + fresh Freeze: true escalates on open findings
	//    but NOT on "active sweep freeze" (I7B-13 OD-4 Option A); re-running while freeze lockfile exists escalates on freeze.
	rep, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		Freeze:           true,
		CacheDirOverride: cacheDir,
		Harnesses:        []string{"claude"},
	})
	if err != nil {
		t.Fatalf("PrepareSweep(round1+freeze): %v", err)
	}
	if !rep.FreezeActive {
		t.Fatalf("expected round1 FreezeActive=true; ok=%v checks=%+v pause=%v", rep.OK, rep.Checks, rep.SpecialistRouting != nil && rep.SpecialistRouting.PauseRequired)
	}
	if rep.SpecialistRouting == nil || rep.SpecialistRouting.CoordinatorRecommendation == nil {
		t.Fatalf("expected non-nil CoordinatorRecommendation")
	}
	rec := rep.SpecialistRouting.CoordinatorRecommendation
	if rec.Phase != "escalated" {
		t.Errorf("CoordinatorRecommendation.Phase = %q, want escalated", rec.Phase)
	}
	if !strings.Contains(rec.Reason, "open findings active") {
		t.Errorf("CoordinatorRecommendation.Reason = %q, want mention of open findings active", rec.Reason)
	}
	if strings.Contains(rec.Reason, "active sweep freeze") {
		t.Errorf("CoordinatorRecommendation.Reason = %q, fresh Round 1 --freeze should NOT report pre-existing active sweep freeze", rec.Reason)
	}
	repFrozen, err := PrepareSweep(ctx, repo, SweepOptions{
		HomeDir:          home,
		DiskUsageFn:      ampleDisk,
		Freeze:           true,
		CacheDirOverride: cacheDir,
		Harnesses:        []string{"claude"},
	})
	if err != nil {
		t.Fatalf("PrepareSweep(pre-existing freeze): %v", err)
	}
	if repFrozen.SpecialistRouting == nil || repFrozen.SpecialistRouting.CoordinatorRecommendation == nil {
		t.Fatalf("expected non-nil CoordinatorRecommendation on pre-existing freeze")
	}
	if !strings.Contains(repFrozen.SpecialistRouting.CoordinatorRecommendation.Reason, "active sweep freeze") {
		t.Errorf("pre-existing freeze Reason = %q, want mention of active sweep freeze", repFrozen.SpecialistRouting.CoordinatorRecommendation.Reason)
	}
	for _, want := range []string{
		"- **Configured Coordinator Models (`tier_map`):** `claude`: `c-flag`",
		"- **Coordinator Action:** State a concise 1-line self-recommendation noting current vs. recommended tier/effort (advisory only; never pause under `specialists.coordinator_ack_pause = off`).",
		"| Domain | Matched Specialist | Source | Path | Score / Freshness | Model Tier | Effort | Min Floor | Resolved Models |",
		"`claude`: `c-flag`",
	} {
		if !strings.Contains(rep.BundleMarkdown, want) {
			t.Errorf("handoff bundle missing %q\n---\n%s", want, rep.BundleMarkdown)
		}
	}

	// 2. Config-driven Coordinator Action (coordinator_ack_pause) + optional tier_map / coordinator tailor hints when absent.
	bareSR := &skills.DiffSkillRouting{
		CoordinatorRecommendation: &skills.CoordinatorRecommendation{
			Phase:  "routine",
			Tier:   "standard",
			Effort: "medium",
			Reason: "routine orchestration",
		},
	}
	strictDefaultText := strings.Join(renderCoordinatorRecommendationLines(bareSR, "strict"), "\n")
	if !strings.Contains(strictDefaultText, "1-line self-recommendation") || !strings.Contains(strictDefaultText, "pause and verify with the user on phase escalation") {
		t.Errorf("strict default (escalated) Coordinator Action mismatch:\n%s", strictDefaultText)
	}
	if !strings.Contains(strictDefaultText, "maldrek user-config set-tier --harness <id> --tier <tier> --model <model>") || !strings.Contains(strictDefaultText, "maldrek skills tailor-brief --domain coordinator") {
		t.Errorf("expected optional tier_map (with valid flag syntax) and coordinator tailor hints when absent:\n%s", strictDefaultText)
	}
	alwaysSR := &skills.DiffSkillRouting{
		CoordinatorAckPause:       "always",
		CoordinatorRecommendation: bareSR.CoordinatorRecommendation,
	}
	alwaysText := strings.Join(renderCoordinatorRecommendationLines(alwaysSR, "light"), "\n")
	if !strings.Contains(alwaysText, "pause and verify with the user") || !strings.Contains(alwaysText, "Turn 0 and phase escalation") {
		t.Errorf("coordinator_ack_pause=always on light profile should pause on Turn 0 and escalation:\n%s", alwaysText)
	}
	stdRoutineText := strings.Join(renderCoordinatorRecommendationLines(bareSR, "standard"), "\n")
	if !strings.Contains(stdRoutineText, "1-line self-recommendation") || !strings.Contains(stdRoutineText, "never pause under `specialists.coordinator_ack_pause = off`") {
		t.Errorf("standard routine Coordinator Action mismatch:\n%s", stdRoutineText)
	}
	lightText := strings.Join(renderCoordinatorRecommendationLines(bareSR, "light"), "\n")
	if !strings.Contains(lightText, "never pause under `specialists.coordinator_ack_pause = off`") {
		t.Errorf("light Coordinator Action mismatch:\n%s", lightText)
	}

	// 3. RenderBaselineBundle renders Coordinator Binding & Tier Map ONCE at top rather than inside every chunk.
	chunkRouting := rep.SpecialistRouting
	baselineMD := RenderBaselineBundle(BaselineRenderInput{
		Mode:              "project",
		Profile:           "strict",
		Branch:            "feat/round1-signals",
		HeadSHA:           rep.HeadSHA,
		TotalTrackedFiles: 2,
		TotalBytes:        200,
		MaxBytes:          100000,
		OrchestrationMode: "auto",
		Chunks: []BaselineChunk{
			{Index: 1, Subsystem: "pkg/a", Files: []string{"pkg/a/a.go"}, TotalBytes: 100, SpecialistRouting: chunkRouting},
			{Index: 2, Subsystem: "pkg/b", Files: []string{"pkg/b/b.go"}, TotalBytes: 100, SpecialistRouting: chunkRouting},
		},
	})
	if count := strings.Count(baselineMD, "Coordinator Binding & Self-Recommendation"); count != 1 {
		t.Errorf("baseline bundle rendered Coordinator Binding %d times, want exactly 1", count)
	}
	if count := strings.Count(baselineMD, "Configured Harness Model Tier Map"); count != 1 {
		t.Errorf("baseline bundle rendered Tier Map %d times, want exactly 1", count)
	}
	if strings.Contains(baselineMD, "#### Coordinator Binding & Self-Recommendation") {
		t.Errorf("baseline bundle must not repeat Coordinator Binding inside subsystem chunks")
	}

	// 4. Frozen bundle includes Whole-Class Sibling Enumeration Mandate in Per-Task Focus Overlay
	//    AND in Required Review Passes even when --no-skills omits Per-Task Focus Overlay.
	if !strings.Contains(rep.BundleMarkdown, "**Whole-Class Sibling Enumeration Mandate:**") {
		t.Errorf("frozen handoff bundle missing Whole-Class Sibling Enumeration Mandate:\n%s", rep.BundleMarkdown)
	}
	noSkillsMD := RenderHandoffBundle(HandoffRenderInput{
		Mode:                 "project",
		Profile:              "strict",
		Branch:               "feat/no-skills-mandate",
		BaseRef:              "main",
		BaseSHA:              rep.BaseSHA,
		HeadSHA:              rep.HeadSHA,
		RequiredReviewPasses: []string{"code-review", "triage"},
		SpecialistRouting:    nil,
	})
	if !strings.Contains(noSkillsMD, "## Required Review Passes") || !strings.Contains(noSkillsMD, "**Whole-Class Sibling Enumeration Mandate:**") {
		t.Errorf("--no-skills frozen handoff bundle missing Whole-Class Sibling Enumeration Mandate in Required Review Passes:\n%s", noSkillsMD)
	}

	// 5. Pre-commit bundle computes bounded SiblingSurface and renders Mandatory Sibling-Class Verification Gate.
	t.Run("pre_commit_sibling_class_verification_gate", func(t *testing.T) {
		t.Parallel()
		preHome, preRepo := initProjectRepo(t, t.TempDir(), nil)
		writeFile(t, filepath.Join(preRepo, "pkg", "a.go"), "package pkg\nfunc A() int { return 1 }\n")
		writeFile(t, filepath.Join(preRepo, "pkg", "sibling.go"), "package pkg\nfunc Sib() int { return 2 }\n")
		writeFile(t, filepath.Join(preRepo, "pkg", "asset.png"), "not-a-text-file")
		runGitTest(t, preRepo, "add", "pkg")
		runGitTest(t, preRepo, "commit", "-m", "add pkg files")
		testutil.SetBranchPureFS(t, preRepo, "feat/sibling-gate")
		writeFile(t, filepath.Join(preRepo, "pkg", "a.go"), "package pkg\nfunc A() int { return 42 }\n")

		preRep, err := PrepareSweep(context.Background(), preRepo, SweepOptions{
			PreCommit:     true,
			IncludeSkills: Bool(false),
			SkipChecks:    true,
			HomeDir:       preHome,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--pre-commit): %v", err)
		}
		for _, want := range []string{
			"## Mandatory Sibling-Class Verification Gate",
			"Sibling-Class Coverage Table",
			"--siblings-checked <N>",
			"`pkg`",
			"`pkg/sibling.go`",
		} {
			if !strings.Contains(preRep.BundleMarkdown, want) {
				t.Errorf("pre-commit bundle missing %q:\n%s", want, preRep.BundleMarkdown)
			}
		}
		if strings.Contains(preRep.BundleMarkdown, "`pkg/asset.png`") {
			t.Errorf("pre-commit sibling surface should exclude binary asset.png:\n%s", preRep.BundleMarkdown)
		}
		if len(preRep.SiblingSurface) != 1 || preRep.SiblingSurface[0].Directory != "pkg" || len(preRep.SiblingSurface[0].SiblingFiles) != 1 || preRep.SiblingSurface[0].SiblingFiles[0] != "pkg/sibling.go" {
			t.Errorf("unexpected SiblingSurface: %+v", preRep.SiblingSurface)
		}
		payload := preRep.ToJSONPayload()
		if len(payload.SiblingSurface) != 1 {
			t.Errorf("expected JSON payload SiblingSurface len=1, got %+v", payload.SiblingSurface)
		}
	})

	t.Run("C1_pre_commit_spec_and_skill_contract_drift_alert", func(t *testing.T) {
		t.Parallel()
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		cfg.Mode = config.ModeProject
		cfg.Docs.Intent = "docs/intent.md"
		cfg.Bar.ProtectedFiles = []string{"policies/security.md"}

		reviewable := []ChangedFile{
			{Status: "M", Path: ".stewardkit.toml"},
			{Status: "M", Path: "docs/intent.md"},
			{Status: "M", Path: "policies/security.md"},
			{Status: "M", Path: "AGENTS.md"},
			{Status: "M", Path: "skills/custom-domain/SKILL.md"},
			{Status: "M", Path: "internal/hooks/guard.go"},
			{Status: "M", Path: "pkg/normal.go"},
		}
		md := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:               "project",
			Profile:            "strict",
			Branch:             "feat/contract-check",
			BaseRef:            "main",
			ReviewableFiles:    reviewable,
			ContractDriftPaths: collectSpecContractDriftPaths(reviewable, cfg, false),
			DiffStat:           " 7 files changed",
			DiffText:           "diff --git a/AGENTS.md b/AGENTS.md\n",
		})
		for _, want := range []string{
			"## Spec & Skill-Contract Drift Alert",
			"`.stewardkit.toml`",
			"`docs/intent.md`",
			"`policies/security.md`",
			"`AGENTS.md`",
			"`skills/custom-domain/SKILL.md`",
			"documented CLI/API contract, guardrail, or workflow rule",
			"MUST return **`FAIL`**",
			"explicit owner approval",
		} {
			if !strings.Contains(md, want) {
				t.Errorf("pre-commit bundle missing %q:\n%s", want, md)
			}
		}
		if alertStart := strings.Index(md, "## Spec & Skill-Contract Drift Alert"); alertStart >= 0 {
			alertSection := md[alertStart:]
			if nextHdr := strings.Index(alertSection[3:], "\n## "); nextHdr >= 0 {
				alertSection = alertSection[:nextHdr+3]
			}
			if strings.Contains(alertSection, "`internal/hooks/guard.go`") {
				t.Errorf("did not expect StewardKit-internal Go path in Spec & Skill-Contract Drift Alert:\n%s", alertSection)
			}
		}

		// Direct unit-test fallback (ContractDriftPaths == nil) still detects .stewardkit.toml, SKILL.md, and harness rule files.
		fallbackMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:    "project",
			Profile: "strict",
			Branch:  "feat/contract-fallback",
			BaseRef: "main",
			ReviewableFiles: []ChangedFile{
				{Status: "M", Path: "CLAUDE.md"},
				{Status: "M", Path: "pkg/normal.go"},
			},
			DiffStat: " 2 files changed",
			DiffText: "diff --git a/CLAUDE.md b/CLAUDE.md\n",
		})
		if !strings.Contains(fallbackMD, "## Spec & Skill-Contract Drift Alert") || !strings.Contains(fallbackMD, "`CLAUDE.md`") {
			t.Errorf("expected fallback contract drift alert for CLAUDE.md:\n%s", fallbackMD)
		}

		nonContractMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:    "project",
			Profile: "strict",
			Branch:  "feat/normal-code",
			BaseRef: "main",
			ReviewableFiles: []ChangedFile{
				{Status: "M", Path: "internal/hooks/guard.go"},
				{Status: "M", Path: "internal/sweepprep/render.go"},
				{Status: "M", Path: "pkg/normal.go"},
			},
			DiffStat: " 3 files changed",
			DiffText: "diff --git a/pkg/normal.go b/pkg/normal.go\n",
		})
		if strings.Contains(nonContractMD, "## Spec & Skill-Contract Drift Alert") {
			t.Errorf("unexpected Spec & Skill-Contract Drift Alert for non-contract paths:\n%s", nonContractMD)
		}
	})

	t.Run("B9_same_spot_conflict_and_kept_security_findings_helpers", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/b9-signals")
		writeFile(t, filepath.Join(repo, "pkg", "worker.go"), "package pkg\nfunc Work() int { return 1 }\n")
		runGitTest(t, repo, "add", "pkg/worker.go")
		runGitTest(t, repo, "commit", "-m", "add worker")

		rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
			SkipChecks:       true,
			SameSpotConflict: true,
			HomeDir:          home,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(SameSpotConflict): %v", err)
		}
		if rep.SpecialistRouting == nil || rep.SpecialistRouting.CoordinatorRecommendation == nil {
			t.Fatalf("expected SpecialistRouting.CoordinatorRecommendation, got %+v", rep.SpecialistRouting)
		}
		if rep.SpecialistRouting.CoordinatorRecommendation.Phase != "escalated" {
			t.Errorf("CoordinatorRecommendation.Phase = %q, want escalated for SameSpotConflict", rep.SpecialistRouting.CoordinatorRecommendation.Phase)
		}

		// End-to-end findings.ListFindings test for hasOpenSecurityFinding against real docs/findings.md ledgers.
		t.Run("hasOpenSecurityFinding_end_to_end_ledger", func(t *testing.T) {
			cases := []struct {
				name   string
				ledger string
				want   bool
			}{
				{
					name:   "open_security_finding_bar_3",
					ledger: "# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| `SEC-1` | Keep | Bar #3 (High) | Open | Missing root confinement |\n",
					want:   true,
				},
				{
					name:   "followup_security_finding",
					ledger: "# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| `F-2` | Keep | Bar #1 | Follow-up | Harden security header validation |\n",
					want:   true,
				},
				{
					name:   "closed_fixed_security_finding",
					ledger: "# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| `SEC-3` | Keep | Bar #3 (High) | Fixed | Resolved security token leak |\n",
					want:   false,
				},
				{
					name:   "dropped_security_finding",
					ledger: "# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| `SEC-4` | Dropped | Bar #3 (High) | Dropped | Hypothetical threat — Dropped: out of trust boundary |\n",
					want:   false,
				},
				{
					name:   "open_non_security_finding",
					ledger: "# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| `F-5` | Keep | Bar #1 | Open | Off-by-one in pagination cursor |\n",
					want:   false,
				},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					fRepo := t.TempDir()
					if err := os.WriteFile(filepath.Join(fRepo, config.ConfigFilename), []byte("[maldrek]\nschema_version = 1\nprofile = \"strict\"\n"), 0o644); err != nil {
						t.Fatalf("write config: %v", err)
					}
					if err := os.MkdirAll(filepath.Join(fRepo, "docs"), 0o755); err != nil {
						t.Fatalf("mkdir docs: %v", err)
					}
					if err := os.WriteFile(filepath.Join(fRepo, "docs", "findings.md"), []byte(tc.ledger), 0o644); err != nil {
						t.Fatalf("write findings.md: %v", err)
					}
					listRes, err := findings.ListFindings(context.Background(), fRepo, findings.ListOptions{HomeDir: t.TempDir()})
					if err != nil {
						t.Fatalf("findings.ListFindings(%s): %v", tc.name, err)
					}
					if len(listRes.Items) == 0 {
						t.Fatalf("findings.ListFindings(%s) parsed 0 items", tc.name)
					}
					if got := findings.HasOpenSecurityFinding(listRes.Items); got != tc.want {
						t.Errorf("findings.HasOpenSecurityFinding(%s, items=%+v) = %v, want %v", tc.name, listRes.Items, got, tc.want)
					}
				})
			}
		})
		if !receiptHasKeptSecurityFindings(&sweepreceipt.SweepReceipt{
			Stamps: []sweepreceipt.PassStamp{{Pass: sweepreceipt.PassSecurityAudit, Findings: 1, SeverityTally: "0/1/0/0"}},
		}) {
			t.Errorf("receiptHasKeptSecurityFindings should return true when security-audit stamp has findings > 0")
		}
		if !receiptHasKeptSecurityFindings(&sweepreceipt.SweepReceipt{
			Stamps: []sweepreceipt.PassStamp{{Pass: sweepreceipt.PassSecurityAudit, Findings: -1, SeverityTally: "0/0/0/0"}},
		}) {
			t.Errorf("receiptHasKeptSecurityFindings should return true when security-audit stamp has negative findings")
		}
		if receiptHasKeptSecurityFindings(&sweepreceipt.SweepReceipt{
			Stamps: []sweepreceipt.PassStamp{{Pass: sweepreceipt.PassSecurityAudit, Findings: 0, SeverityTally: "0/0/0/0"}},
		}) {
			t.Errorf("receiptHasKeptSecurityFindings should return false for clean 0/0/0/0 security-audit stamp")
		}
		if got := inferSweepRound("abc1234", &findings.FindingsListResult{
			NonConvergenceWarnings: []findings.NonConvergenceWarning{{Rounds: []int{1, 2}}},
		}); got != 3 {
			t.Errorf("inferSweepRound(prevSHA, R1-R2) = %d, want 3", got)
		}
		if got := inferSweepRound("abc1234", nil); got != 2 {
			t.Errorf("inferSweepRound(prevSHA, nil) = %d, want 2", got)
		}
		if got := inferSweepRound("abc1234", &findings.FindingsListResult{ClosedCount: 1}); got != 3 {
			t.Errorf("inferSweepRound(prevSHA, ClosedCount=1) = %d, want 3", got)
		}
	})

	t.Run("i7b_14_debugger_routing_team_and_global_chat", func(t *testing.T) {
		t.Parallel()
		hasDebugger := func(sr *skills.DiffSkillRouting) bool {
			if sr == nil {
				return false
			}
			for _, d := range sr.Domains {
				if d.Domain == "debugger" {
					return true
				}
			}
			return false
		}
		makeRepoWithEdit := func(tomlBody string) (string, string, string) {
			r := t.TempDir()
			h := t.TempDir()
			c := t.TempDir()
			testutil.CloneGitRepo(t, r, "main")
			if tomlBody != "" {
				writeFile(t, filepath.Join(r, config.ConfigFilename), tomlBody)
			}
			writeFile(t, filepath.Join(r, "docs", "intent.md"), "# Intent\n")
			writeFile(t, filepath.Join(r, "app.go"), "package app\nfunc One() int { return 1 }\n")
			runGitTest(t, r, "add", "-A")
			runGitTest(t, r, "commit", "-m", "init")
			testutil.SetBranchPureFS(t, r, "feat/i7b14")
			writeFile(t, filepath.Join(r, "app.go"), "package app\nfunc One() int { return 2 }\n")
			runGitTest(t, r, "add", "app.go")
			runGitTest(t, r, "commit", "-m", "round1")
			prev := testutil.HeadOIDPureFS(t, r)
			writeFile(t, filepath.Join(r, "app.go"), "package app\nfunc One() int { return 3 }\n")
			runGitTest(t, r, "add", "app.go")
			runGitTest(t, r, "commit", "-m", "round2")
			return r, h, prev + "::" + c
		}

		for _, tc := range []struct {
			name     string
			tomlBody string
		}{
			{
				name:     "team_empty_findings",
				tomlBody: "[maldrek]\nschema_version = 1\nprofile = \"standard\"\norchestration_mode = \"subagents\"\n[maldrek.docs]\nfindings = \"\"\n[maldrek.bar]\nrequire_tests_doc_parity = false\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n",
			},
			{
				name:     "global_chat",
				tomlBody: "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r, h, pair := makeRepoWithEdit(tc.tomlBody)
				parts := strings.SplitN(pair, "::", 2)
				prev, c := parts[0], parts[1]
				if tc.tomlBody == "" {
					ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: h})
					if err != nil {
						t.Fatal(err)
					}
					ucOpts := config.DefaultUserConfigInitOptions()
					ucOpts.StateMode = "chat"
					orch := "subagents"
					ucOpts.OrchestrationMode = &orch
					ucOpts.MinFreeDiskGB = 0.0
					if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
						t.Fatal(err)
					}
				}
				rep, err := PrepareSweep(ctx, r, SweepOptions{
					HomeDir:          h,
					DiskUsageFn:      ampleDisk,
					SkipChecks:       true,
					PrevSHA:          &prev,
					CacheDirOverride: c,
					Harnesses:        []string{"claude"},
				})
				if err != nil {
					t.Fatalf("PrepareSweep(%s): %v", tc.name, err)
				}
				if !hasDebugger(rep.SpecialistRouting) {
					t.Errorf("I7B-14 (%s): expected debugger domain in PrepareSweep with prevSHA", tc.name)
				}
				writeFile(t, filepath.Join(r, "app.go"), "package app\nfunc One() int { return 4 }\n")
				pcRep, err := PrepareSweep(ctx, r, SweepOptions{
					HomeDir:          h,
					DiskUsageFn:      ampleDisk,
					SkipChecks:       true,
					PreCommit:        true,
					CacheDirOverride: c,
					Harnesses:        []string{"claude"},
				})
				if err != nil {
					t.Fatalf("PreparePreCommitSweep(%s): %v", tc.name, err)
				}
				if !hasDebugger(pcRep.SpecialistRouting) {
					t.Errorf("I7B-14 (%s): expected debugger domain in pre-commit sweep without active findings ledger", tc.name)
				}
			})
		}
	})

	t.Run("C3_user_config_warnings_surfaced_near_tier_map", func(t *testing.T) {
		t.Parallel()
		warnings := []string{
			"user_config_masked: XDG_CONFIG_HOME points to temp dir /tmp/.config with no stewardkit/config.toml",
			"user_config_inaccessible: permission denied reading ~/.config/stewardkit/config.toml",
		}
		sr := &skills.DiffSkillRouting{
			CoordinatorRecommendation: &skills.CoordinatorRecommendation{
				Phase:  "routine",
				Tier:   "standard",
				Effort: "medium",
				Reason: "routine orchestration",
			},
		}

		handoffMD := RenderHandoffBundle(HandoffRenderInput{
			Mode:              "project",
			Profile:           "strict",
			Branch:            "feat/c3",
			BaseRef:           "main",
			SpecialistRouting: sr,
			ConfigWarnings:    warnings,
		})
		for _, want := range []string{
			"> **Warning (User Config):** user_config_masked:",
			"> **Warning (User Config):** user_config_inaccessible:",
		} {
			if !strings.Contains(handoffMD, want) {
				t.Errorf("RenderHandoffBundle missing %q:\n%s", want, handoffMD)
			}
		}

		preCommitMD := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:              "project",
			Profile:           "strict",
			Branch:            "feat/c3",
			BaseRef:           "main",
			SpecialistRouting: nil,
			ConfigWarnings:    warnings,
		})
		if !strings.Contains(preCommitMD, "## User Config Warnings") || !strings.Contains(preCommitMD, "user_config_masked:") {
			t.Errorf("RenderPreCommitBundle(--no-skills) missing User Config Warnings:\n%s", preCommitMD)
		}

		t.Run("baseline_and_simplify_scope_render_warnings", func(t *testing.T) {
			t.Parallel()
			wantWarnings := []string{
				"> **Warning (User Config):** user_config_masked:",
				"> **Warning (User Config):** user_config_inaccessible:",
			}

			baselineWithSkillsMD := RenderBaselineBundle(BaselineRenderInput{
				Mode:              "project",
				Profile:           "strict",
				Branch:            "feat/c3",
				HeadSHA:           "deadbeef",
				Chunks:            []BaselineChunk{{Index: 1, Subsystem: "pkg", Files: []string{"pkg/a.go"}, SpecialistRouting: sr}},
				SpecialistRouting: sr,
				ConfigWarnings:    warnings,
			})
			for _, want := range wantWarnings {
				if !strings.Contains(baselineWithSkillsMD, want) {
					t.Errorf("RenderBaselineBundle(with skills) missing %q:\n%s", want, baselineWithSkillsMD)
				}
			}

			baselineNoSkillsMD := RenderBaselineBundle(BaselineRenderInput{
				Mode:           "project",
				Profile:        "strict",
				Branch:         "feat/c3",
				HeadSHA:        "deadbeef",
				ConfigWarnings: warnings,
			})
			if !strings.Contains(baselineNoSkillsMD, "## User Config Warnings") {
				t.Errorf("RenderBaselineBundle(--no-skills) missing ## User Config Warnings:\n%s", baselineNoSkillsMD)
			}
			for _, want := range wantWarnings {
				if !strings.Contains(baselineNoSkillsMD, want) {
					t.Errorf("RenderBaselineBundle(--no-skills) missing %q:\n%s", want, baselineNoSkillsMD)
				}
			}

			simplifyWithSkillsMD := renderSimplifyScopeBundle(simplifyScopeRenderInput{
				Mode:              "project",
				Profile:           "strict",
				Branch:            "feat/c3",
				HeadSHA:           "deadbeef",
				SpecialistRouting: sr,
				ConfigWarnings:    warnings,
			})
			for _, want := range wantWarnings {
				if !strings.Contains(simplifyWithSkillsMD, want) {
					t.Errorf("renderSimplifyScopeBundle(with skills) missing %q:\n%s", want, simplifyWithSkillsMD)
				}
			}

			simplifyNoSkillsMD := renderSimplifyScopeBundle(simplifyScopeRenderInput{
				Mode:           "project",
				Profile:        "strict",
				Branch:         "feat/c3",
				HeadSHA:        "deadbeef",
				ConfigWarnings: warnings,
			})
			if !strings.Contains(simplifyNoSkillsMD, "## User Config Warnings") {
				t.Errorf("renderSimplifyScopeBundle(--no-skills) missing ## User Config Warnings:\n%s", simplifyNoSkillsMD)
			}
			for _, want := range wantWarnings {
				if !strings.Contains(simplifyNoSkillsMD, want) {
					t.Errorf("renderSimplifyScopeBundle(--no-skills) missing %q:\n%s", want, simplifyNoSkillsMD)
				}
			}
		})

	})

	t.Run("I7E_2_CoordinatorModelRoutingOffSuppressesSelfRecommendation", func(t *testing.T) {
		t.Parallel()
		// 1. Unit: renderCoordinatorRecommendationLines returns nil when CoordinatorModelRouting == "off" even with non-nil recommendation.
		unitSR := &skills.DiffSkillRouting{
			CoordinatorModelRouting: "off",
			CoordinatorRecommendation: &skills.CoordinatorRecommendation{
				Phase:  "escalated",
				Tier:   "frontier",
				Effort: "high",
				Reason: "should be suppressed",
			},
		}
		if lines := renderCoordinatorRecommendationLines(unitSR, "strict"); len(lines) != 0 {
			t.Fatalf("expected nil/empty coordinator recommendation lines when off, got %v", lines)
		}

		// 2. End-to-end PrepareSweep under coordinator_model_routing = "off".
		offRepo := t.TempDir()
		offHome := t.TempDir()
		offCache := t.TempDir()
		testutil.CloneGitRepo(t, offRepo, "main")
		writeFile(t, filepath.Join(offRepo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\norchestration_mode = \"subagents\"\n[maldrek.git]\ndefault_branch = \"main\"\n[maldrek.bar]\nrequire_tests_doc_parity = false\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n[maldrek.specialists]\ncoordinator_model_routing = \"off\"\n")
		writeFile(t, filepath.Join(offRepo, config.LocalConfigFilename), "[maldrek.specialists.tier_map.claude]\nlightweight = [\"c-lite\"]\nstandard = [\"c-std\"]\nflagship = [\"c-flag\"]\nfrontier = [\"c-front\"]\n")
		writeFile(t, filepath.Join(offRepo, "docs", "intent.md"), "# Intent\n")
		writeFile(t, filepath.Join(offRepo, "app.go"), "package app\nfunc One() int { return 1 }\n")
		runGitTest(t, offRepo, "add", "-A")
		runGitTest(t, offRepo, "commit", "-m", "init")
		testutil.SetBranchPureFS(t, offRepo, "feat/i7e2-off")
		writeFile(t, filepath.Join(offRepo, "app.go"), "package app\nfunc One() int { return 2 }\n")
		runGitTest(t, offRepo, "add", "app.go")
		runGitTest(t, offRepo, "commit", "-m", "feat: two")

		offRep, err := PrepareSweep(ctx, offRepo, SweepOptions{
			HomeDir:          offHome,
			DiskUsageFn:      ampleDisk,
			SkipChecks:       true,
			CacheDirOverride: offCache,
			Harnesses:        []string{"claude"},
		})
		if err != nil {
			t.Fatalf("PrepareSweep(off): %v", err)
		}
		if offRep.SpecialistRouting == nil {
			t.Fatalf("expected non-nil SpecialistRouting")
		}
		if offRep.SpecialistRouting.CoordinatorRecommendation != nil {
			t.Errorf("expected nil CoordinatorRecommendation when off, got %+v", offRep.SpecialistRouting.CoordinatorRecommendation)
		}
		if !strings.EqualFold(offRep.SpecialistRouting.CoordinatorModelRouting, "off") {
			t.Errorf("CoordinatorModelRouting = %q, want off", offRep.SpecialistRouting.CoordinatorModelRouting)
		}
		rawJSON, err := json.Marshal(offRep.SpecialistRouting.ToRoutingJSON())
		if err != nil {
			t.Fatalf("marshal ToRoutingJSON: %v", err)
		}
		if strings.Contains(string(rawJSON), `"coordinator_recommendation"`) {
			t.Errorf("ToRoutingJSON should omit coordinator_recommendation when off: %s", string(rawJSON))
		}
		if strings.Contains(offRep.BundleMarkdown, "## Coordinator Binding & Self-Recommendation") {
			t.Errorf("bundle should omit '## Coordinator Binding & Self-Recommendation' when off")
		}
		if !strings.Contains(offRep.BundleMarkdown, "### Configured Harness Model Tier Map") {
			t.Errorf("bundle should preserve '### Configured Harness Model Tier Map' when off")
		}
		if !strings.Contains(offRep.BundleMarkdown, "## Recommended Specialist Bindings") || !strings.Contains(offRep.BundleMarkdown, "| `coordinator` |") {
			t.Errorf("bundle should preserve Recommended Specialist Bindings including coordinator row when off")
		}
	})
}

func TestSweepPrepUserConfigMaskedEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("XDG_CONFIG_HOME masking check is POSIX-only")
	}
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "pkg", "worker.go"), "package pkg\nfunc Work() int { return 1 }\n")
	runGitTest(t, repo, "add", "pkg/worker.go")
	runGitTest(t, repo, "commit", "-m", "add worker")

	maskedXDG := filepath.Join(t.TempDir(), "masked-xdg")
	if err := os.MkdirAll(maskedXDG, 0o755); err != nil {
		t.Fatal(err)
	}
	maskedEnv := map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": maskedXDG,
	}

	noSkills := false
	baseRep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:     home,
		Env:         maskedEnv,
		SkipChecks:  true,
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep(with skills): %v", err)
	}
	if !strings.Contains(baseRep.BundleMarkdown, "> **Warning (User Config):** user_config_masked:") {
		t.Errorf("PrepareBaselineSweep(with skills) missing user_config_masked warning:\n%s", baseRep.BundleMarkdown)
	}

	baseNoSkillsRep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:       home,
		Env:           maskedEnv,
		SkipChecks:    true,
		IncludeSkills: &noSkills,
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep(--no-skills): %v", err)
	}
	if !strings.Contains(baseNoSkillsRep.BundleMarkdown, "## User Config Warnings") ||
		!strings.Contains(baseNoSkillsRep.BundleMarkdown, "> **Warning (User Config):** user_config_masked:") {
		t.Errorf("PrepareBaselineSweep(--no-skills) missing user_config_masked warning:\n%s", baseNoSkillsRep.BundleMarkdown)
	}

	simpRep, err := prepareSimplifyScopeSweep(context.Background(), repo, SweepOptions{
		HomeDir:     home,
		Env:         maskedEnv,
		SkipChecks:  true,
		Simplify:    true,
		ScopePaths:  []string{"pkg/worker.go"},
		DiskUsageFn: ampleDisk,
	})
	if err != nil {
		t.Fatalf("prepareSimplifyScopeSweep(with skills): %v", err)
	}
	if !strings.Contains(simpRep.BundleMarkdown, "> **Warning (User Config):** user_config_masked:") {
		t.Errorf("prepareSimplifyScopeSweep(with skills) missing user_config_masked warning:\n%s", simpRep.BundleMarkdown)
	}

	simpNoSkillsRep, err := prepareSimplifyScopeSweep(context.Background(), repo, SweepOptions{
		HomeDir:       home,
		Env:           maskedEnv,
		SkipChecks:    true,
		Simplify:      true,
		ScopePaths:    []string{"pkg/worker.go"},
		IncludeSkills: &noSkills,
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("prepareSimplifyScopeSweep(--no-skills): %v", err)
	}
	if !strings.Contains(simpNoSkillsRep.BundleMarkdown, "## User Config Warnings") ||
		!strings.Contains(simpNoSkillsRep.BundleMarkdown, "> **Warning (User Config):** user_config_masked:") {
		t.Errorf("prepareSimplifyScopeSweep(--no-skills) missing user_config_masked warning:\n%s", simpNoSkillsRep.BundleMarkdown)
	}
}

func TestRenderCoordinatorModelRoutingActionMatrix(t *testing.T) {
	t.Parallel()

	type tc struct {
		name           string
		routing        string
		ackPause       string
		profile        string
		phase          string
		wantSubstrings []string
		forbid         []string
	}
	cases := []tc{
		{
			name:    "off_light",
			routing: "off",
			profile: "light",
			phase:   "routine",
			forbid:  []string{"- **Coordinator Action:**", "pause and verify"},
		},
		{
			name:    "off_standard_escalated",
			routing: "off",
			profile: "standard",
			phase:   "escalated",
			forbid:  []string{"- **Coordinator Action:**", "pause and verify"},
		},
		{
			name:    "off_strict_escalated",
			routing: "off",
			profile: "strict",
			phase:   "escalated",
			forbid:  []string{"- **Coordinator Action:**", "pause and verify"},
		},
		{
			name:           "auto_light",
			routing:        "auto",
			profile:        "light",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line model/effort note only", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pausing and verifying"},
		},
		{
			name:           "auto_strict_ack_off_overrides_profile",
			routing:        "auto",
			ackPause:       "off",
			profile:        "strict",
			phase:          "escalated",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line model/effort note only", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pausing and verifying"},
		},
		{
			name:           "auto_standard_routine",
			routing:        "auto",
			profile:        "standard",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line model/effort note only", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pausing and verifying"},
		},
		{
			name:           "auto_standard_escalated",
			routing:        "auto",
			profile:        "standard",
			phase:          "escalated",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line model/effort note only", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pausing and verifying"},
		},
		{
			name:           "auto_strict_default_escalated_routine",
			routing:        "auto",
			profile:        "strict",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "Switch your active model/effort losslessly where natively supported", "1-line self-recommendation on routine Turn 0"},
		},
		{
			name:           "auto_light_ack_always_overrides_profile",
			routing:        "auto",
			ackPause:       "always",
			profile:        "light",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "Switch your active model/effort losslessly where natively supported", "Turn 0 or phase escalation", "degrade to **pausing and verifying with the user**"},
		},
		{
			name:           "advisory_light",
			routing:        "advisory",
			profile:        "light",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line self-recommendation", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly"},
		},
		{
			name:           "advisory_strict_ack_off_overrides_profile",
			routing:        "advisory",
			ackPause:       "off",
			profile:        "strict",
			phase:          "escalated",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line self-recommendation", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pause and verify"},
		},
		{
			name:           "advisory_standard_routine",
			routing:        "advisory",
			profile:        "standard",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line self-recommendation", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"Switch your active model/effort losslessly", "pause and verify"},
		},
		{
			name:           "advisory_standard_escalated",
			routing:        "advisory",
			profile:        "standard",
			phase:          "escalated",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line self-recommendation", "never pause under `specialists.coordinator_ack_pause = off`"},
			forbid:         []string{"switch your active model/effort losslessly", "pause and verify"},
		},
		{
			name:           "advisory_strict_default_escalated_routine",
			routing:        "advisory",
			profile:        "strict",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "1-line self-recommendation", "pause and verify with the user on phase escalation"},
			forbid:         []string{"Switch your active model/effort losslessly"},
		},
		{
			name:           "advisory_light_ack_always_overrides_profile",
			routing:        "advisory",
			ackPause:       "always",
			profile:        "light",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "**pause and verify with the user**", "Turn 0 and phase escalation"},
			forbid:         []string{"Switch your active model/effort losslessly"},
		},
		{
			name:           "empty_default_strict_ack_always",
			routing:        "",
			ackPause:       "always",
			profile:        "strict",
			phase:          "routine",
			wantSubstrings: []string{"- **Coordinator Action:**", "**pause and verify with the user**", "Turn 0 and phase escalation"},
			forbid:         []string{"Switch your active model/effort losslessly"},
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sr := &skills.DiffSkillRouting{
				CoordinatorModelRouting: c.routing,
				CoordinatorAckPause:     c.ackPause,
				CoordinatorRecommendation: &skills.CoordinatorRecommendation{
					Phase:  c.phase,
					Tier:   "flagship",
					Effort: "high",
					Reason: "test reason",
				},
			}

			bundles := map[string]string{
				"RenderHandoffBundle": RenderHandoffBundle(HandoffRenderInput{
					Mode:              "project",
					Profile:           c.profile,
					OrchestrationMode: "auto",
					Branch:            "feat/test",
					BaseRef:           "main",
					BaseSHA:           "aaaa1111",
					HeadSHA:           "bbbb2222",
					SpecialistRouting: sr,
				}),
				"RenderBaselineBundle": RenderBaselineBundle(BaselineRenderInput{
					Mode:              "project",
					Profile:           c.profile,
					OrchestrationMode: "auto",
					Branch:            "feat/test",
					HeadSHA:           "bbbb2222",
					Chunks: []BaselineChunk{
						{Index: 1, Subsystem: "pkg/a", Files: []string{"pkg/a/a.go"}, TotalBytes: 10, SpecialistRouting: sr},
					},
				}),
				"RenderPreCommitBundle": RenderPreCommitBundle(PreCommitRenderInput{
					Mode:              "project",
					Profile:           c.profile,
					OrchestrationMode: "auto",
					Branch:            "feat/test",
					BaseRef:           "main",
					BaseSHA:           "aaaa1111",
					HeadSHA:           "bbbb2222",
					SpecialistRouting: sr,
				}),
				"renderSimplifyScopeBundle": renderSimplifyScopeBundle(simplifyScopeRenderInput{
					Mode:              "project",
					Profile:           c.profile,
					OrchestrationMode: "auto",
					Branch:            "feat/test",
					HeadSHA:           "bbbb2222",
					SpecialistRouting: sr,
				}),
			}

			for rendererName, md := range bundles {
				for _, want := range c.wantSubstrings {
					if !strings.Contains(md, want) {
						t.Errorf("%s (%s): missing %q", rendererName, c.name, want)
					}
				}
				for _, bad := range c.forbid {
					if strings.Contains(md, bad) {
						t.Errorf("%s (%s): unexpectedly contained %q", rendererName, c.name, bad)
					}
				}
			}
		})
	}
}

func TestPrepareBaselineSweepSingleVsMultiChunkEscalation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("single_chunk_without_security_trigger_stays_routine", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		cacheDir := t.TempDir()

		testutil.CloneGitRepo(t, repo, "main")
		writeFile(t, filepath.Join(repo, ".gitignore"), ".stewardkit.local.toml\n")
		writeFile(t, filepath.Join(repo, ".stewardkit.toml"), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\norchestration_mode = \"auto\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n\n[maldrek.bar]\nrequire_tests_doc_parity = false\n\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n")
		writeFile(t, filepath.Join(repo, "worker.go"), "package main\n\nfunc Work() int { return 1 }\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "init single chunk")

		rep, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
			HomeDir:          home,
			CacheDirOverride: cacheDir,
			SkipChecks:       true,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(single chunk): %v", err)
		}
		if len(rep.Chunks) != 1 {
			t.Fatalf("len(Chunks) = %d, want 1", len(rep.Chunks))
		}
		sr := rep.Chunks[0].SpecialistRouting
		if sr == nil || sr.CoordinatorRecommendation == nil {
			t.Fatalf("expected non-nil CoordinatorRecommendation on single baseline chunk")
		}
		rec := sr.CoordinatorRecommendation
		if rec.Phase != "routine" {
			t.Errorf("single-chunk baseline Phase = %q, want routine (reason: %q)", rec.Phase, rec.Reason)
		}
		if strings.Contains(rec.Reason, "multi-chunk --baseline sweep") {
			t.Errorf("single-chunk baseline Reason = %q, should not mention multi-chunk --baseline sweep", rec.Reason)
		}
	})

	t.Run("multi_chunk_escalates_with_multi_chunk_reason", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		cacheDir := t.TempDir()

		testutil.CloneGitRepo(t, repo, "main")
		writeFile(t, filepath.Join(repo, ".gitignore"), ".stewardkit.local.toml\n")
		writeFile(t, filepath.Join(repo, ".stewardkit.toml"), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\norchestration_mode = \"auto\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n\n[maldrek.bar]\nrequire_tests_doc_parity = false\n\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n")
		writeFile(t, filepath.Join(repo, "pkg", "alpha", "worker.go"), "package alpha\n\nfunc WorkA() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "pkg", "beta", "worker.go"), "package beta\n\nfunc WorkB() int { return 2 }\n")
		runGitTest(t, repo, "add", "-A")
		runGitTest(t, repo, "commit", "-m", "init multi chunk")

		rep, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
			HomeDir:          home,
			CacheDirOverride: cacheDir,
			SkipChecks:       true,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(multi chunk): %v", err)
		}
		if len(rep.Chunks) < 2 {
			t.Fatalf("len(Chunks) = %d, want >= 2", len(rep.Chunks))
		}
		sr := rep.Chunks[0].SpecialistRouting
		if sr == nil || sr.CoordinatorRecommendation == nil {
			t.Fatalf("expected non-nil CoordinatorRecommendation on multi-chunk baseline")
		}
		rec := sr.CoordinatorRecommendation
		if rec.Phase != "escalated" {
			t.Errorf("multi-chunk baseline Phase = %q, want escalated (reason: %q)", rec.Phase, rec.Reason)
		}
		if !strings.Contains(rec.Reason, "multi-chunk --baseline sweep") {
			t.Errorf("multi-chunk baseline Reason = %q, want mention of multi-chunk --baseline sweep", rec.Reason)
		}
	})

	t.Run("I7F_1_strict_security_sensitive_baseline_simplify_escalation", func(t *testing.T) {
		const secReason = "security-sensitive scope under enforced workflow/model-floor policy or kept security findings"
		const multiReason = "multi-chunk --baseline sweep"

		setupBaselineRepo := func(t *testing.T, profile string, files map[string]string) (string, string, string) {
			t.Helper()
			home := t.TempDir()
			repo := t.TempDir()
			cacheDir := t.TempDir()
			testutil.CloneGitRepo(t, repo, "main")
			tomlBody := fmt.Sprintf("[maldrek]\nschema_version = 1\nprofile = %q\norchestration_mode = \"auto\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n\n[maldrek.bar]\nrequire_tests_doc_parity = false\n\n[maldrek.hygiene]\nmin_free_disk_gb = 0.0\n", profile)
			writeFile(t, filepath.Join(repo, ".stewardkit.toml"), tomlBody)
			for rel, body := range files {
				writeFile(t, filepath.Join(repo, rel), body)
			}
			runGitTest(t, repo, "add", "-A")
			runGitTest(t, repo, "commit", "-m", "init")
			return home, repo, cacheDir
		}

		// 1. Single-chunk strict security-sensitive --baseline --simplify escalates on security reason (NOT multi-chunk).
		home, repo, cacheDir := setupBaselineRepo(t, "strict", map[string]string{
			"auth.go": "package main\n\nfunc VerifyToken(tok string) bool { return tok != \"\" }\n",
		})
		repStrictSingle, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
			HomeDir:          home,
			CacheDirOverride: cacheDir,
			SkipChecks:       true,
			Simplify:         true,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(strict single simplify): %v", err)
		}
		if len(repStrictSingle.Chunks) != 1 {
			t.Fatalf("strict single len(Chunks) = %d, want 1", len(repStrictSingle.Chunks))
		}
		if !repStrictSingle.SecurityAuditRequired {
			t.Fatalf("expected SecurityAuditRequired = true for auth.go")
		}
		topRec := repStrictSingle.SpecialistRouting.CoordinatorRecommendation
		chunkRec := repStrictSingle.Chunks[0].SpecialistRouting.CoordinatorRecommendation
		if topRec == nil || chunkRec == nil {
			t.Fatalf("expected non-nil top and chunk CoordinatorRecommendation")
		}
		if topRec.Phase != "escalated" || chunkRec.Phase != "escalated" {
			t.Errorf("strict single phase mismatch: top=%q chunk=%q, want escalated", topRec.Phase, chunkRec.Phase)
		}
		if !strings.Contains(topRec.Reason, secReason) {
			t.Errorf("strict single top Reason = %q, want %q", topRec.Reason, secReason)
		}
		if strings.Contains(topRec.Reason, multiReason) {
			t.Errorf("strict single top Reason = %q, should not mention %q", topRec.Reason, multiReason)
		}
		if !strings.Contains(repStrictSingle.BundleMarkdown, secReason) {
			t.Errorf("strict single BundleMarkdown missing %q", secReason)
		}

		// 2. Multi-chunk strict security-sensitive --baseline --simplify preserves BOTH security and multi-chunk reasons.
		home2, repo2, cacheDir2 := setupBaselineRepo(t, "strict", map[string]string{
			"pkg/auth/login.go":   "package auth\n\nfunc VerifyLogin(tok string) bool { return tok != \"\" }\n",
			"pkg/plain/worker.go": "package plain\n\nfunc Work() int { return 1 }\n",
		})
		repStrictMulti, err := PrepareBaselineSweep(ctx, repo2, BaselineOptions{
			HomeDir:          home2,
			CacheDirOverride: cacheDir2,
			SkipChecks:       true,
			Simplify:         true,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(strict multi simplify): %v", err)
		}
		if len(repStrictMulti.Chunks) < 2 {
			t.Fatalf("strict multi len(Chunks) = %d, want >= 2", len(repStrictMulti.Chunks))
		}
		multiRec := repStrictMulti.SpecialistRouting.CoordinatorRecommendation
		if multiRec == nil || multiRec.Phase != "escalated" {
			t.Fatalf("strict multi expected escalated CoordinatorRecommendation, got %+v", multiRec)
		}
		if !strings.Contains(multiRec.Reason, secReason) || !strings.Contains(multiRec.Reason, multiReason) {
			t.Errorf("strict multi Reason = %q, want both %q and %q", multiRec.Reason, secReason, multiReason)
		}

		// 3. Single-chunk standard security-sensitive --baseline --simplify stays routine.
		home3, repo3, cacheDir3 := setupBaselineRepo(t, "standard", map[string]string{
			"auth.go": "package main\n\nfunc VerifyToken(tok string) bool { return tok != \"\" }\n",
		})
		repStdSingle, err := PrepareBaselineSweep(ctx, repo3, BaselineOptions{
			HomeDir:          home3,
			CacheDirOverride: cacheDir3,
			SkipChecks:       true,
			Simplify:         true,
			DiskUsageFn:      ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep(standard single simplify): %v", err)
		}
		stdRec := repStdSingle.SpecialistRouting.CoordinatorRecommendation
		if stdRec == nil || stdRec.Phase != "routine" {
			t.Errorf("standard single expected routine CoordinatorRecommendation, got %+v", stdRec)
		}
	})
}

func makeValidArchitectSpecMarkdown(extraBody string) string {
	return `# Architect Spec

## Component & File Map
- ` + "`pkg/feature.go`" + ` — core implementation
- New internal/ packages: None

## Interface & Invariant Contracts
- ` + "`Compute()`" + ` is deterministic and side-effect free.

## Statechart & Failure Modes
- Stateless — N/A; invalid input fails closed with typed error.

## Sibling-Sink Inventory
- Checked all sibling callers in ` + "`pkg/`" + `.

## Hard-Blocker & Trust-Boundary Check
- Gate E Static Guardrail Non-Goal: PASS
- Open Decisions / Unvetted Dependencies: None

## Work Slices & Test Matrix
- Slice 1: ` + "`pkg/feature.go`" + ` + unit tests.
` + extraBody
}

func TestSweepPrepArchitectSpecAttachment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("diff_and_precommit_auto_attach_and_json_payload", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/arch-spec-attach")
		writeFile(t, filepath.Join(repo, "pkg", "feature.go"), "package pkg\nfunc Compute() int { return 1 }\n")
		runGitTest(t, repo, "add", "pkg/feature.go")
		runGitTest(t, repo, "commit", "-m", "add feature")

		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		specV1 := makeValidArchitectSpecMarkdown("")
		if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/arch-spec-attach", specV1, sweepreceipt.SaveSpecOptions{
			Reason:      "initial architecture",
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		}); err != nil {
			t.Fatalf("SaveBranchSpec(v1): %v", err)
		}
		specV2 := makeValidArchitectSpecMarkdown("\n```go\nfunc Compute() int { return 2 }\n```\n")
		saveRes, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/arch-spec-attach", specV2, sweepreceipt.SaveSpecOptions{
			Reason:      "tighten return contract",
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		})
		if err != nil {
			t.Fatalf("SaveBranchSpec(v2): %v", err)
		}

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep: %v", err)
		}
		if rep.ArchitectSpec == nil || !rep.ArchitectSpec.Present {
			t.Fatalf("expected ArchitectSpec present, got %+v", rep.ArchitectSpec)
		}
		if rep.ArchitectSpec.Source != "branch-store" || rep.ArchitectSpec.Revision != 2 || len(rep.ArchitectSpec.Revisions) != 2 {
			t.Errorf("unexpected ArchitectSpec metadata: %+v", rep.ArchitectSpec)
		}
		for _, want := range []string{
			"## Architect Spec Contract",
			"`branch-store`",
			"`v2`",
			saveRes.Metadata.SpecSHA256,
			"tighten return contract",
			"verify implementation against BOTH `docs.intent` and this `## Architect Spec Contract`",
			"````markdown",
			"func Compute() int { return 2 }",
		} {
			if !strings.Contains(rep.BundleMarkdown, want) {
				t.Errorf("diff bundle missing %q:\n%s", want, rep.BundleMarkdown)
			}
		}

		// Verify --json payload exposes architect_spec metadata with non-nil slices and omits raw Content.
		payload := rep.ToJSONPayload()
		rawJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("json.Marshal(payload): %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(rawJSON, &decoded); err != nil {
			t.Fatalf("json.Unmarshal(payload): %v", err)
		}
		archObj, ok := decoded["architect_spec"].(map[string]any)
		if !ok {
			t.Fatalf("expected architect_spec object in JSON payload, got %#v", decoded["architect_spec"])
		}
		if archObj["present"] != true || archObj["source"] != "branch-store" || int(archObj["revision"].(float64)) != 2 {
			t.Errorf("unexpected JSON architect_spec: %#v", archObj)
		}
		if _, hasContent := archObj["content"]; hasContent {
			t.Errorf("architect_spec JSON should not embed raw content field: %#v", archObj)
		}
		if _, ok := archObj["owner_checkin_reasons"].([]any); !ok {
			t.Errorf("owner_checkin_reasons should be non-nil JSON array, got %#v", archObj["owner_checkin_reasons"])
		}
		if revs, ok := archObj["revisions"].([]any); !ok || len(revs) != 2 {
			t.Errorf("revisions should be 2-element JSON array, got %#v", archObj["revisions"])
		}

		// Pre-commit mode also auto-attaches ## Architect Spec Contract cleanly distinct from ## Spec & Skill-Contract Drift Alert.
		writeFile(t, filepath.Join(repo, "pkg", "feature.go"), "package pkg\nfunc Compute() int { return 2 }\n")
		writeFile(t, filepath.Join(repo, "AGENTS.md"), "# Updated Rules\n")
		preRep, err := PrepareSweep(ctx, repo, SweepOptions{
			PreCommit:     true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--pre-commit): %v", err)
		}
		if preRep.ArchitectSpec == nil || !preRep.ArchitectSpec.Present || preRep.ArchitectSpec.Revision != 2 {
			t.Fatalf("expected pre-commit ArchitectSpec v2, got %+v", preRep.ArchitectSpec)
		}
		for _, want := range []string{
			"## Architect Spec Contract",
			"## Spec & Skill-Contract Drift Alert",
			"`v2`",
		} {
			if !strings.Contains(preRep.BundleMarkdown, want) {
				t.Errorf("pre-commit bundle missing %q", want)
			}
		}

		// --no-arch-spec opts out completely on both diff and pre-commit.
		noSpecRep, err := PrepareSweep(ctx, repo, SweepOptions{
			PreCommit:     true,
			NoArchSpec:    true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--no-arch-spec): %v", err)
		}
		if noSpecRep.ArchitectSpec != nil || strings.Contains(noSpecRep.BundleMarkdown, "## Architect Spec Contract") {
			t.Errorf("--no-arch-spec should omit Architect Spec, got spec=%+v", noSpecRep.ArchitectSpec)
		}
	})

	t.Run("arch_spec_flag_override_truncation_redaction_and_errors", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/arch-spec-flag")
		writeFile(t, filepath.Join(repo, "pkg", "a.go"), "package pkg\nfunc A() int { return 1 }\n")
		runGitTest(t, repo, "add", "pkg/a.go")
		runGitTest(t, repo, "commit", "-m", "add a")

		// Mutual exclusion fails closed.
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			ArchSpecPath:  "/tmp/some-spec.md",
			NoArchSpec:    true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); err == nil || !strings.Contains(err.Error(), "cannot combine --arch-spec with --no-arch-spec") {
			t.Errorf("expected mutual exclusion error, got %v", err)
		}

		// Oversized (>64 KiB) --arch-spec fails closed.
		tmpDir := t.TempDir()
		oversizePath := filepath.Join(tmpDir, "oversize.md")
		writeFile(t, oversizePath, strings.Repeat("a", int(sweepreceipt.MaxArchitectSpecBytes)+10))
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			ArchSpecPath:  oversizePath,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); err == nil {
			t.Errorf("expected >64 KiB --arch-spec to fail closed")
		}

		// 24 KiB (<= 64 KiB) spec renders completely inline with zero truncation + secret redaction + dynamic fencing.
		secretToken := "ghp_" + strings.Repeat("A1b2", 9)
		prefix := "# Spec\nSecret: " + secretToken + "\n```bash\necho hi\n```\n"
		longSpec := prefix + strings.Repeat("x", 24*1024-len(prefix)) + "€" + strings.Repeat("y", 200)
		longPath := filepath.Join(tmpDir, "long-spec.md")
		writeFile(t, longPath, longSpec)

		rep, err := PrepareSweep(ctx, repo, SweepOptions{
			ArchSpecPath:  longPath,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(--arch-spec long): %v", err)
		}
		if rep.ArchitectSpec == nil || !rep.ArchitectSpec.Present || rep.ArchitectSpec.Source != "flag" || rep.ArchitectSpec.Truncated {
			t.Fatalf("expected non-truncated flag ArchitectSpec, got %+v", rep.ArchitectSpec)
		}
		if !strings.Contains(rep.ArchitectSpec.Content, "€"+strings.Repeat("y", 200)) {
			t.Errorf("inline ArchitectSpec Content was truncated; missing tail content")
		}
		if !utf8.ValidString(rep.ArchitectSpec.Content) || !utf8.ValidString(rep.BundleMarkdown) {
			t.Errorf("Architect Spec broke UTF-8 validity")
		}
		if strings.Contains(rep.BundleMarkdown, secretToken) || strings.Contains(rep.ArchitectSpec.Content, secretToken) {
			t.Errorf("secret token leaked into Architect Spec bundle")
		}
		if strings.Contains(rep.BundleMarkdown, "truncated to 16 KiB") || !strings.Contains(rep.BundleMarkdown, "````markdown") {
			t.Errorf("expected no truncation notice and dynamic fence in bundle")
		}
	})

	t.Run("skipped_on_zero_change_exit_and_baseline", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/zero-change-spec")

		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/zero-change-spec", makeValidArchitectSpecMarkdown(""), sweepreceipt.SaveSpecOptions{
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		}); err != nil {
			t.Fatalf("SaveBranchSpec: %v", err)
		}

		// Zero-change diff skips Architect Spec completely.
		zeroRep, err := PrepareSweep(ctx, repo, SweepOptions{
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareSweep(zero-change): %v", err)
		}
		if !zeroRep.ZeroChangeExit {
			t.Fatalf("expected ZeroChangeExit=true")
		}
		if zeroRep.ArchitectSpec != nil || strings.Contains(zeroRep.BundleMarkdown, "## Architect Spec Contract") {
			t.Errorf("expected Architect Spec skipped on ZeroChangeExit, got %+v", zeroRep.ArchitectSpec)
		}

		// Baseline sweep skips Architect Spec completely.
		baseRep, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep: %v", err)
		}
		if strings.Contains(baseRep.BundleMarkdown, "## Architect Spec Contract") {
			t.Errorf("expected Architect Spec skipped on --baseline")
		}

		// I7D-3: Library-level guard rejects ArchSpecPath / NoArchSpec combined with ScopePaths.
		var spErr *SweepPrepError
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			Simplify:      true,
			ScopePaths:    []string{"pkg/a.go"},
			ArchSpecPath:  "/tmp/spec.md",
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); !errors.As(err, &spErr) || !strings.Contains(err.Error(), "cannot combine --arch-spec with --scope") {
			t.Errorf("expected *SweepPrepError for ArchSpecPath+ScopePaths, got %v", err)
		}
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			Simplify:      true,
			ScopePaths:    []string{"pkg/a.go"},
			NoArchSpec:    true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); !errors.As(err, &spErr) || !strings.Contains(err.Error(), "cannot combine --no-arch-spec with --scope") {
			t.Errorf("expected *SweepPrepError for NoArchSpec+ScopePaths, got %v", err)
		}
	})

	t.Run("corrupt_and_symlink_branch_spec_store_fails_closed", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/corrupt-spec-store")
		writeFile(t, filepath.Join(repo, "pkg", "x.go"), "package pkg\nfunc X() int { return 1 }\n")
		runGitTest(t, repo, "add", "pkg/x.go")
		runGitTest(t, repo, "commit", "-m", "add x")

		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		saveRes, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/corrupt-spec-store", makeValidArchitectSpecMarkdown(""), sweepreceipt.SaveSpecOptions{
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		})
		if err != nil {
			t.Fatalf("SaveBranchSpec: %v", err)
		}

		// 1. Corrupt metadata JSON must fail closed in both diff and --pre-commit sweeps.
		if err := os.WriteFile(saveRes.MetaPath, []byte("{corrupt-json"), 0o600); err != nil {
			t.Fatalf("corrupt MetaPath: %v", err)
		}
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "corrupt") {
			t.Errorf("PrepareSweep with corrupt spec JSON: expected fail-closed error, got %v", err)
		}

		writeFile(t, filepath.Join(repo, "pkg", "x.go"), "package pkg\nfunc X() int { return 2 }\n")
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			PreCommit:     true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "corrupt") {
			t.Errorf("PrepareSweep(--pre-commit) with corrupt spec JSON: expected fail-closed error, got %v", err)
		}

		if err := os.Remove(saveRes.MetaPath); err != nil {
			t.Fatalf("remove corrupt MetaPath: %v", err)
		}
		if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/corrupt-spec-store", makeValidArchitectSpecMarkdown(""), sweepreceipt.SaveSpecOptions{
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		}); err != nil {
			t.Fatalf("SaveBranchSpec(restore): %v", err)
		}
	})

	t.Run("freeze_not_leaked_on_arch_spec_error", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		testutil.SetBranchPureFS(t, repo, "feat/freeze-no-leak")
		writeFile(t, filepath.Join(repo, "pkg", "z.go"), "package pkg\nfunc Z() int { return 1 }\n")
		runGitTest(t, repo, "add", "pkg/z.go")
		runGitTest(t, repo, "commit", "-m", "add z")

		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}

		// Case A: Freeze: true + symlinked --arch-spec -> fails closed AND leaves no active_freeze.json.
		tmpDir := t.TempDir()
		realTarget := filepath.Join(tmpDir, "real.md")
		writeFile(t, realTarget, makeValidArchitectSpecMarkdown(""))
		linkPath := filepath.Join(tmpDir, "link.md")
		if err := os.Symlink(realTarget, linkPath); err == nil {
			if _, err := PrepareSweep(ctx, repo, SweepOptions{
				Freeze:        true,
				ArchSpecPath:  linkPath,
				SkipChecks:    true,
				IncludeSkills: Bool(false),
				HomeDir:       home,
				DiskUsageFn:   ampleDisk,
			}); err == nil {
				t.Fatalf("expected error for Freeze:true + symlink --arch-spec")
			}
			freezeState, ferr := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{
				HomeDir: home,
				Config:  cfg,
			})
			if ferr != nil {
				t.Fatalf("ReadFreezeState: %v", ferr)
			}
			if freezeState.Active {
				t.Errorf("expected no active freeze lockfile after --arch-spec error, got active=%v path=%s", freezeState.Active, freezeState.FreezePath)
			}
		}

		// Case B: Freeze: true + corrupt external branch spec JSON -> fails closed AND leaves no active_freeze.json.
		saveRes, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/freeze-no-leak", makeValidArchitectSpecMarkdown(""), sweepreceipt.SaveSpecOptions{
			ResolveOpts: config.ResolveOptions{HomeDir: home},
		})
		if err != nil {
			t.Fatalf("SaveBranchSpec: %v", err)
		}
		if err := os.WriteFile(saveRes.MetaPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("corrupt MetaPath: %v", err)
		}
		if _, err := PrepareSweep(ctx, repo, SweepOptions{
			Freeze:        true,
			SkipChecks:    true,
			IncludeSkills: Bool(false),
			HomeDir:       home,
			DiskUsageFn:   ampleDisk,
		}); err == nil {
			t.Fatalf("expected error for Freeze:true + corrupt external branch spec")
		}
		freezeState, ferr := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{
			HomeDir: home,
			Config:  cfg,
		})
		if ferr != nil {
			t.Fatalf("ReadFreezeState: %v", ferr)
		}
		if freezeState.Active {
			t.Errorf("expected no active freeze lockfile after corrupt branch spec error, got active=%v path=%s", freezeState.Active, freezeState.FreezePath)
		}
	})
}

func TestSlice3WorkflowConfigModesAndSpecBoundaryDrift(t *testing.T) {
	t.Parallel()

	t.Run("non_convergence_mode_matrix", func(t *testing.T) {
		t.Parallel()
		warn := checks.CheckResult{Name: "non_convergence", Status: checks.StatusWarn, Detail: "2+ rounds on foo.go"}

		enf := resolveSweepNonConvergenceCheckWithMode(warn, false, "enforce")
		if enf.Status != checks.StatusFail {
			t.Fatalf("enforce unacked should fail, got %+v", enf)
		}
		enfAck := resolveSweepNonConvergenceCheckWithMode(warn, true, "enforce")
		if enfAck.Status != checks.StatusWarn {
			t.Fatalf("enforce acked should warn, got %+v", enfAck)
		}
		adv := resolveSweepNonConvergenceCheckWithMode(warn, false, "advisory")
		if adv.Status != checks.StatusWarn {
			t.Fatalf("advisory should remain warn, got %+v", adv)
		}
		off := resolveSweepNonConvergenceCheckWithMode(warn, false, "off")
		if off.Status != checks.StatusPass {
			t.Fatalf("off should pass, got %+v", off)
		}
	})

	t.Run("independent_triage_and_coordinator_helpers", func(t *testing.T) {
		t.Parallel()
		lightCfg, _ := config.DefaultConfigForProfile("light")
		if shouldIncludeTriage(lightCfg) || shouldIncludeCoordinator(lightCfg) {
			t.Fatalf("default light should omit triage and coordinator")
		}
		lightCfg.OrchestrationMode = "subagents"
		lightCfg.Workflow.IndependentTriage = true
		if !shouldIncludeTriage(lightCfg) || !shouldIncludeCoordinator(lightCfg) {
			t.Fatalf("light with independent_triage=true + subagents should include triage and coordinator")
		}
		lightCfg.OrchestrationMode = "single-agent"
		if shouldIncludeTriage(lightCfg) || shouldIncludeCoordinator(lightCfg) {
			t.Fatalf("single-agent should never delegate triage/coordinator")
		}
	})

	t.Run("spec_boundary_drift_detection_and_rendering", func(t *testing.T) {
		t.Parallel()
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		archSpec := &ArchitectSpecSummary{
			Present:       true,
			Source:        "branch-store",
			ProposedPaths: []string{"internal/allowed/a.go"},
		}
		files := []ChangedFile{
			{Path: "internal/allowed/a.go", Status: "M"},
			{Path: "internal/config/extra.go", Status: "A"},
			{Path: "Cargo.toml", Status: "M"},
			{Path: "internal/other/api_test.go", Status: "A"},
		}
		diffText := strings.Join([]string{
			"diff --git a/Cargo.toml b/Cargo.toml",
			"+++ b/Cargo.toml",
			"+[dependencies]",
			"diff --git a/internal/allowed/a.go b/internal/allowed/a.go",
			"+++ b/internal/allowed/a.go",
			"+func AllowedExported() {}",
		}, "\n")

		drift := collectSpecBoundaryDrift(files, diffText, archSpec, preCommitAuditResult{}, cfg, false)
		if len(drift) != 2 {
			t.Fatalf("expected 2 boundary drift items, got %v", drift)
		}
		if !strings.Contains(drift[0], "Cargo.toml") || !strings.Contains(drift[1], "internal/config/extra.go") {
			t.Fatalf("unexpected boundary drift items: %v", drift)
		}

		// Disabled when triage_architect_trigger == "off".
		offTrig := *cfg
		offTrig.Workflow.TriageArchitectTrigger = "off"
		if got := collectSpecBoundaryDrift(files, diffText, archSpec, preCommitAuditResult{}, &offTrig, false); len(got) != 0 {
			t.Fatalf("expected no drift when triage_architect_trigger=off, got %v", got)
		}

		// Disabled when architect_handoff == "off".
		offArch := *cfg
		offArch.Specialists.ArchitectHandoff = "off"
		if got := collectSpecBoundaryDrift(files, diffText, archSpec, preCommitAuditResult{}, &offArch, false); len(got) != 0 {
			t.Fatalf("expected no drift when architect_handoff=off, got %v", got)
		}

		// Verify rendered pre-commit bundle alert section and non-fail check.
		chk := buildSpecBoundaryDriftCheck(drift)
		if chk.Name != "spec_boundary_drift" || chk.Status != checks.StatusWarn {
			t.Fatalf("unexpected spec_boundary_drift check: %+v", chk)
		}
		md := RenderPreCommitBundle(PreCommitRenderInput{
			Mode:              "project",
			Profile:           "strict",
			Branch:            "feat/test",
			Checks:            []checks.CheckResult{chk},
			SpecBoundaryDrift: drift,
			ReviewableFiles:   files,
		})
		if !strings.Contains(md, "## Spec Boundary Drift Alert (S5 -> S7B)") || !strings.Contains(md, "internal/config/extra.go") {
			t.Fatalf("rendered pre-commit bundle missing spec_boundary_drift alert:\n%s", md)
		}
	})
}

func TestSpecBoundaryDriftUsesCanonicalTestAndManifestRegistries(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.TriageArchitectTrigger = "auto"
	cfg.Specialists.ArchitectHandoff = "auto"

	archSpec := &ArchitectSpecSummary{
		Present:       true,
		Source:        "branch-store",
		ProposedPaths: []string{"src/app.py"},
	}
	files := []ChangedFile{
		{Status: "A", Path: "tests/test_app.py"},
		{Status: "A", Path: "web/app.spec.ts"},
		{Status: "M", Path: "Cargo.toml"},
		{Status: "M", Path: "package.json"},
		{Status: "M", Path: "pyproject.toml"},
		{Status: "M", Path: "go.mod"},
	}
	drift := collectSpecBoundaryDrift(files, "", archSpec, preCommitAuditResult{}, cfg, false)
	joined := strings.Join(drift, "\n")
	if strings.Contains(joined, "test_app.py") || strings.Contains(joined, "app.spec.ts") {
		t.Errorf("expected canonical test files excluded from boundary drift, got:\n%s", joined)
	}
	for _, manifest := range []string{"Cargo.toml", "package.json", "pyproject.toml", "go.mod"} {
		if !strings.Contains(joined, manifest) {
			t.Errorf("expected canonical manifest %q in boundary drift, got:\n%s", manifest, joined)
		}
	}
}

func TestPreCommitSiblingsAndBoundaryDriftNoTruncation(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	_ = home
	// Create 40 sibling files in one dir and 100 across other dirs (>32 per dir and >128 total).
	for i := 0; i < 40; i++ {
		writeFile(t, filepath.Join(repo, "pkg", fmt.Sprintf("sib_%02d.go", i)), "package pkg\n")
	}
	for d := 0; d < 5; d++ {
		for i := 0; i < 20; i++ {
			writeFile(t, filepath.Join(repo, fmt.Sprintf("d%d", d), fmt.Sprintf("f_%02d.go", i)), fmt.Sprintf("package d%d\n", d))
		}
	}
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "add many siblings")

	var touched []ChangedFile
	touched = append(touched, ChangedFile{Status: "M", Path: "pkg/sib_00.go"})
	for d := 0; d < 5; d++ {
		touched = append(touched, ChangedFile{Status: "M", Path: fmt.Sprintf("d%d/f_00.go", d)})
	}

	sibs, err := collectPreCommitSiblingSurface(context.Background(), repo, repo, ".", "", touched, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("collectPreCommitSiblingSurface: %v", err)
	}
	totalSibs := 0
	pkgSibs := 0
	for _, entry := range sibs {
		if entry.Truncated {
			t.Errorf("dir %q unexpectedly truncated", entry.Directory)
		}
		if entry.Directory == "pkg" {
			pkgSibs = len(entry.SiblingFiles)
		}
		totalSibs += len(entry.SiblingFiles)
	}
	if pkgSibs != 39 {
		t.Errorf("pkg sibling count = %d, want 39 (untruncated)", pkgSibs)
	}
	if totalSibs != 39+5*19 {
		t.Errorf("total sibling count = %d, want %d (untruncated)", totalSibs, 39+5*19)
	}

	// >32 boundary drift items must all be emitted without truncation.
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.TriageArchitectTrigger = "auto"
	cfg.Specialists.ArchitectHandoff = "auto"
	archSpec := &ArchitectSpecSummary{Present: true, Source: "branch-store", ProposedPaths: []string{"allowed/a.go"}}
	var driftFiles []ChangedFile
	for i := 0; i < 40; i++ {
		driftFiles = append(driftFiles, ChangedFile{Status: "A", Path: fmt.Sprintf("newpkg/file_%02d.go", i)})
	}
	drift := collectSpecBoundaryDrift(driftFiles, "", archSpec, preCommitAuditResult{}, cfg, false)
	if len(drift) != 40 {
		t.Errorf("spec boundary drift count = %d, want 40 (untruncated)", len(drift))
	}
}

func TestZeroChangeFreezeSkipped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	testutil.SetBranchPureFS(t, repo, "feat/zero-change-no-freeze")
	// Only an exempt doc edit -> ZeroChangeExit == true.
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), "# Findings\n\nNo code change.\n")
	runGitTest(t, repo, "add", "docs/findings.md")
	runGitTest(t, repo, "commit", "-m", "exempt only")

	rep, err := PrepareSweep(ctx, repo, SweepOptions{
		Freeze:        true,
		IncludeSkills: Bool(false),
		HomeDir:       home,
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	if !rep.ZeroChangeExit {
		t.Fatalf("expected ZeroChangeExit=true")
	}
	if rep.FreezeActive {
		t.Fatalf("expected FreezeActive=false when ZeroChangeExit=true")
	}
}

func TestMultiLanePartitionContextWindowScalingAndPrecedence(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.MultiLanePartition = true
	cfg.Workflow.ContextWindowTokens = 128_000

	// default -> config -> env -> cli precedence.
	cfgStd, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	tok, src, err := ResolveEffectiveContextTokens(cfgStd, SweepOptions{Env: map[string]string{}})
	if err != nil || tok != 200_000 || src != "default" {
		t.Fatalf("default = (%d, %q, %v), want (200000, default, nil)", tok, src, err)
	}
	tok, src, err = ResolveEffectiveContextTokens(cfg, SweepOptions{Env: map[string]string{}})
	if err != nil || tok != 128_000 || src != "config" {
		t.Fatalf("config = (%d, %q, %v), want (128000, config, nil)", tok, src, err)
	}
	tok, src, err = ResolveEffectiveContextTokens(cfg, SweepOptions{Env: map[string]string{"MALDREK_CONTEXT_TOKENS": "64000"}})
	if err != nil || tok != 64_000 || src != "env" {
		t.Fatalf("env = (%d, %q, %v), want (64000, env, nil)", tok, src, err)
	}
	tok, src, err = ResolveEffectiveContextTokens(cfg, SweepOptions{ContextTokens: Int(32_000), Env: map[string]string{"MALDREK_CONTEXT_TOKENS": "64000"}})
	if err != nil || tok != 32_000 || src != "cli" {
		t.Fatalf("cli = (%d, %q, %v), want (32000, cli, nil)", tok, src, err)
	}

	// Scaling clamps across 32k/64k/128k/200k/1M and direct --max-bytes override.
	cases := []struct {
		tokens      int
		maxOverride *int
		wantBytes   int
		wantTrigger int
	}{
		{32_000, nil, 16_000, 4},
		{64_000, nil, 32_000, 4},
		{128_000, nil, 64_000, 9},
		{200_000, nil, 100_000, 15},
		{1_000_000, nil, 250_000, 15},
		{200_000, Int(20_000), 20_000, 4},
	}
	for _, tc := range cases {
		gotB, gotT, err := ResolveMultiLaneThresholds(tc.tokens, tc.maxOverride)
		if err != nil || gotB != tc.wantBytes || gotT != tc.wantTrigger {
			t.Errorf("thresholds(%d, %v) = (%d, %d, %v), want (%d, %d, nil)", tc.tokens, tc.maxOverride, gotB, gotT, err, tc.wantBytes, tc.wantTrigger)
		}
	}

	// Opt-out disables activation and keeps lanes non-nil [].
	offCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	offCfg.Workflow.MultiLanePartition = false
	mpOff, err := buildMultiLanePartition(offCfg, SweepOptions{Env: map[string]string{}}, false, "diff --git a/a.go b/a.go\n", 500_000, []ChangedFile{{Status: "M", Path: "a.go"}}, "", false)
	if err != nil || mpOff.Enabled || mpOff.Active || mpOff.Lanes == nil {
		t.Fatalf("opt-out partition = (%+v, %v), want enabled=false active=false non-nil lanes", mpOff, err)
	}

	// Active partition renders Markdown with single-agent guidance.
	diffText := "diff --git a/pkg1/a.go b/pkg1/a.go\n" + strings.Repeat("+a\n", 4000) +
		"diff --git a/pkg2/b.go b/pkg2/b.go\n" + strings.Repeat("+b\n", 4000)
	mpOn, err := buildMultiLanePartition(cfg, SweepOptions{MaxBytes: Int(10_000), Env: map[string]string{}}, false, diffText, len(diffText), []ChangedFile{
		{Status: "M", Path: "pkg1/a.go"},
		{Status: "M", Path: "pkg2/b.go"},
	}, "", false)
	if err != nil || !mpOn.Active || len(mpOn.Lanes) < 2 {
		t.Fatalf("active partition = (%+v, %v), want active with >=2 lanes", mpOn, err)
	}
	md := strings.Join(renderMultiLanePartitionSection(mpOn), "\n")
	if !strings.Contains(md, "## Multi-Lane Review Partition") || !strings.Contains(md, "orchestration_mode = single-agent") {
		t.Errorf("multi-lane markdown missing expected headers/guidance:\n%s", md)
	}
}

func TestUntouchedBranchPackagesAndBranchSiblingSurface(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	files := []ChangedFile{
		{Status: "M", Path: "pkg1/a.go"},
		{Status: "M", Path: "pkg2/b.go"},
	}
	prev := "deadbeef"
	incFiles := []ChangedFile{{Status: "M", Path: "pkg1/a.go"}}
	pkgs := buildUntouchedBranchPackages(files, false, &prev, incFiles, cfg, false, nil, false)
	if len(pkgs) != 1 || pkgs[0].Directory != "pkg2" {
		t.Fatalf("prev-sha untouched packages = %+v, want [pkg2]", pkgs)
	}
	md := strings.Join(renderUntouchedBranchPackagesSection(pkgs), "\n")
	if !strings.Contains(md, "## Untouched Branch Packages (Anti-Tunnel-Focus Surface)") || !strings.Contains(md, "`pkg2`") {
		t.Errorf("untouched packages markdown missing expected content:\n%s", md)
	}

	// non_convergence_mode = "off" suppresses non-convergence trigger when prevSHA is nil.
	cfgOff, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfgOff.Workflow.NonConvergenceMode = "off"
	if got := buildUntouchedBranchPackages(files, false, nil, nil, cfgOff, true, map[string]bool{"pkg1/a.go": true}, false); len(got) != 0 {
		t.Fatalf("expected nil/empty untouched packages when non_convergence_mode=off, got %+v", got)
	}

	// BranchSiblingSurface collects cross-package siblings outside uncommitted dir.
	_, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "pkg1", "a.go"), "package pkg1\n")
	writeFile(t, filepath.Join(repo, "pkg1", "a_sib.go"), "package pkg1\n")
	writeFile(t, filepath.Join(repo, "pkg2", "b.go"), "package pkg2\n")
	writeFile(t, filepath.Join(repo, "pkg2", "b_sib.go"), "package pkg2\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "base pkgs")
	mb := testutil.HeadOIDPureFS(t, repo)

	testutil.SetBranchPureFS(t, repo, "feat/branch-sibs")
	writeFile(t, filepath.Join(repo, "pkg2", "b.go"), "package pkg2\nfunc B() {}\n")
	runGitTest(t, repo, "add", "pkg2/b.go")
	runGitTest(t, repo, "commit", "-m", "modify pkg2")

	uncommitted := []SiblingSurfaceDir{{Directory: "pkg1", TouchedFiles: []string{"pkg1/a.go"}, SiblingFiles: []string{"pkg1/a_sib.go"}}}
	branchSibs, err := collectBranchSiblingSurface(context.Background(), repo, repo, ".", "", &mb, uncommitted, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("collectBranchSiblingSurface: %v", err)
	}
	if len(branchSibs) != 1 || branchSibs[0].Directory != "pkg2" || !slices.Contains(branchSibs[0].SiblingFiles, "pkg2/b_sib.go") {
		t.Fatalf("branchSibs = %+v, want pkg2 with pkg2/b_sib.go", branchSibs)
	}
}

func TestMultiLanePartitionLiveDiffSplittingSubpathSpacesAndTableEscape(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}

	// 1. 2-segment container grouping for multiLaneSubsystemKey (baselineSubsystemKey unchanged).
	if got := multiLaneSubsystemKey("internal/sweepprep/render.go"); got != "internal/sweepprep" {
		t.Errorf("multiLaneSubsystemKey(internal/sweepprep/render.go) = %q, want internal/sweepprep", got)
	}
	if got := multiLaneSubsystemKey("cmd/stewardkit/main.go"); got != "cmd/stewardkit" {
		t.Errorf("multiLaneSubsystemKey(cmd/stewardkit/main.go) = %q, want cmd/stewardkit", got)
	}
	if got := multiLaneSubsystemKey("docs/guide.md"); got != "docs" {
		t.Errorf("multiLaneSubsystemKey(docs/guide.md) = %q, want docs", got)
	}
	if got := baselineSubsystemKey("internal/sweepprep/render.go"); got != "internal" {
		t.Errorf("baselineSubsystemKey must stay unchanged, got %q", got)
	}

	// 2. countDiffBytesByFile handles spaces, quotes, monorepo subpath, and hunk-line spoofing.
	subDiff := strings.Join([]string{
		`diff --git a/sub/pkg/my file.go b/sub/pkg/my file.go`,
		`--- a/sub/pkg/my file.go`,
		`+++ b/sub/pkg/my file.go`,
		`@@ -1,1 +1,2 @@`,
		`+++ b/sub/pkg/spoof.go`,
		`+hello`,
		`diff --git "a/sub/pkg/quoted name.go" "b/sub/pkg/quoted name.go"`,
		`rename from "sub/pkg/old name.go"`,
		`rename to "sub/pkg/quoted name.go"`,
		``,
	}, "\n")
	counts := countDiffBytesByFile(subDiff, "sub", false)
	if counts["pkg/my file.go"] == 0 {
		t.Errorf("expected non-zero bytes for spaced subpath file, got %+v", counts)
	}
	if counts["pkg/quoted name.go"] == 0 {
		t.Errorf("expected non-zero bytes for quoted renamed subpath file, got %+v", counts)
	}
	if counts["pkg/spoof.go"] != 0 {
		t.Errorf("expected added line starting with +++ not to spoof attribution, got %+v", counts)
	}

	// 3. Multi-file bucket exceeding laneMaxBytes splits into <= laneMaxBytes sub-lanes;
	// only single files > laneMaxBytes are marked Oversized: true.
	chunkSmall := strings.Repeat("+x\n", 1500) // ~4500 B each
	chunkHuge := strings.Repeat("+z\n", 4500)  // ~13500 B > 10000 B
	splitDiff := "diff --git a/internal/alpha/a.go b/internal/alpha/a.go\n--- a/internal/alpha/a.go\n+++ b/internal/alpha/a.go\n@@ -1 +1 @@\n" + chunkSmall +
		"diff --git a/internal/alpha/b.go b/internal/alpha/b.go\n--- a/internal/alpha/b.go\n+++ b/internal/alpha/b.go\n@@ -1 +1 @@\n" + chunkSmall +
		"diff --git a/internal/alpha/c.go b/internal/alpha/c.go\n--- a/internal/alpha/c.go\n+++ b/internal/alpha/c.go\n@@ -1 +1 @@\n" + chunkSmall +
		"diff --git a/internal/alpha/huge.go b/internal/alpha/huge.go\n--- a/internal/alpha/huge.go\n+++ b/internal/alpha/huge.go\n@@ -1 +1 @@\n" + chunkHuge
	mp, err := buildMultiLanePartition(cfg, SweepOptions{MaxBytes: Int(10_000), Env: map[string]string{}}, false, splitDiff, len(splitDiff), []ChangedFile{
		{Status: "M", Path: "internal/alpha/a.go"},
		{Status: "M", Path: "internal/alpha/b.go"},
		{Status: "M", Path: "internal/alpha/c.go"},
		{Status: "M", Path: "internal/alpha/huge.go"},
	}, "", false)
	if err != nil {
		t.Fatalf("buildMultiLanePartition: %v", err)
	}
	if !mp.Active || len(mp.Lanes) < 3 {
		t.Fatalf("expected >=3 split lanes, got %+v", mp.Lanes)
	}
	oversizedCount := 0
	for _, lane := range mp.Lanes {
		if lane.Oversized {
			oversizedCount++
			if len(lane.Files) != 1 || lane.Files[0] != "internal/alpha/huge.go" {
				t.Errorf("unexpected oversized lane: %+v", lane)
			}
		} else if lane.DiffBytes > 10_000 {
			t.Errorf("non-oversized lane exceeded laneMaxBytes: %+v", lane)
		}
	}
	if oversizedCount != 1 {
		t.Errorf("oversized lane count = %d, want 1 (%+v)", oversizedCount, mp.Lanes)
	}

	// 4. End-to-end PrepareSweep passes redactedDiffText (non-zero per-lane DiffBytes).
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "internal", "one", "a.go"), "package one\n")
	writeFile(t, filepath.Join(repo, "internal", "two", "b.go"), "package two\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "seed")
	testutil.SetBranchPureFS(t, repo, "feat/live-multilane")
	writeFile(t, filepath.Join(repo, "internal", "one", "a.go"), "package one\nvar A = \""+strings.Repeat("a", 1200)+"\"\n")
	writeFile(t, filepath.Join(repo, "internal", "two", "b.go"), "package two\nvar B = \""+strings.Repeat("b", 1200)+"\"\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "grow")
	noSkills := false
	rep, err := PrepareSweep(context.Background(), repo, SweepOptions{
		HomeDir:       home,
		SkipChecks:    true,
		IncludeSkills: &noSkills,
		MaxBytes:      Int(1000),
		Env:           map[string]string{},
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	if rep.MultiLanePartition == nil || !rep.MultiLanePartition.Active {
		t.Fatalf("expected active MultiLanePartition from live PrepareSweep, got %+v", rep.MultiLanePartition)
	}
	for _, lane := range rep.MultiLanePartition.Lanes {
		if lane.DiffBytes <= 0 {
			t.Errorf("live PrepareSweep lane %d has zero DiffBytes (cleared diffText bug): %+v", lane.Index, lane)
		}
	}

	// 5. Blocked-glob + monorepo subpath filtering in collectBranchSiblingSurface.
	mHome, mRoot := initProjectRepo(t, t.TempDir(), nil)
	_ = mHome
	writeFile(t, filepath.Join(mRoot, "sub", "pkg1", "a.go"), "package pkg1\n")
	writeFile(t, filepath.Join(mRoot, "sub", "pkg2", "b.go"), "package pkg2\n")
	writeFile(t, filepath.Join(mRoot, "sub", "pkg2", "b_sib.go"), "package pkg2\n")
	writeFile(t, filepath.Join(mRoot, "sub", "secret", "s.go"), "package secret\n")
	writeFile(t, filepath.Join(mRoot, "other", "x.go"), "package other\n")
	runGitTest(t, mRoot, "add", ".")
	runGitTest(t, mRoot, "commit", "-m", "mono base")
	mb := testutil.HeadOIDPureFS(t, mRoot)
	testutil.SetBranchPureFS(t, mRoot, "feat/mono-sibs")
	writeFile(t, filepath.Join(mRoot, "sub", "pkg2", "b.go"), "package pkg2\nfunc B() {}\n")
	writeFile(t, filepath.Join(mRoot, "sub", "secret", "s.go"), "package secret\nfunc S() {}\n")
	writeFile(t, filepath.Join(mRoot, "other", "x.go"), "package other\nfunc X() {}\n")
	runGitTest(t, mRoot, "add", ".")
	runGitTest(t, mRoot, "commit", "-m", "mono change")
	blockedMatcher := gitutil.CompileBlockedStagedGlobs([]string{"secret/**"})
	subSibs, err := collectBranchSiblingSurface(context.Background(), filepath.Join(mRoot, "sub"), mRoot, ".", "sub", &mb, nil, nil, blockedMatcher, false, nil)
	if err != nil {
		t.Fatalf("collectBranchSiblingSurface(sub): %v", err)
	}
	if len(subSibs) != 1 || subSibs[0].Directory != "pkg2" {
		t.Fatalf("subSibs = %+v, want only pkg2 (secret and other filtered)", subSibs)
	}

	// 6. Markdown table pipe escaping in both multi-lane and untouched-package renderers.
	pipeMP := &MultiLanePartitionJSON{
		Enabled:             true,
		Active:              true,
		ContextTokens:       200_000,
		ContextTokensSource: "default",
		LaneMaxBytes:        1000,
		LaneFileTrigger:     4,
		Lanes: []ReviewLaneJSON{{
			Index:      1,
			Subsystems: []string{"internal/a|b"},
			Files:      []string{"internal/a|b/f.go"},
			DiffBytes:  500,
		}},
	}
	mpMD := strings.Join(renderMultiLanePartitionSection(pipeMP), "\n")
	if !strings.Contains(mpMD, `\|`) {
		t.Errorf("renderMultiLanePartitionSection did not escape pipe:\n%s", mpMD)
	}
	untMD := strings.Join(renderUntouchedBranchPackagesSection([]UntouchedBranchPackageJSON{{
		Directory: "pkg|one",
		Files:     []string{"pkg|one/a|b.go"},
	}}), "\n")
	if strings.Count(untMD, `\|`) < 2 {
		t.Errorf("renderUntouchedBranchPackagesSection did not escape pipes:\n%s", untMD)
	}
}

func TestSweepPrepSiblingAndGitHelpersFailClosedOnFatalGitError(t *testing.T) {
	t.Parallel()
	_, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "pkg", "a.go"), "package pkg\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "base")

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := collectPreCommitSiblingSurface(cancelCtx, repo, repo, ".", "", []ChangedFile{{Status: "M", Path: "pkg/a.go"}}, nil, nil, false, nil); err == nil {
		t.Errorf("collectPreCommitSiblingSurface expected error on cancelled context")
	}
	if _, err := resolvePreCommitGitState(cancelCtx, repo, ".", "", false, "main", false); err == nil {
		t.Errorf("resolvePreCommitGitState expected error on cancelled context")
	}
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := collectPreCommitSiblingSurface(context.Background(), missingRoot, repo, ".", "", []ChangedFile{{Status: "M", Path: "pkg/a.go"}}, nil, nil, false, nil); err == nil {
		t.Errorf("collectPreCommitSiblingSurface expected error on unreadable root")
	}
}

func TestRenderSpecialistBindingsUsesEffectiveDomainFloor(t *testing.T) {
	t.Parallel()
	sr := &skills.DiffSkillRouting{
		OrchestrationMode:     "subagents",
		ModelFloorEnforcement: "enforce",
		TierMap: map[string]config.HarnessTierMap{
			"claude": {
				Lightweight: []string{"claude-haiku-4"},
				Standard:    []string{"claude-sonnet-4"},
				Flagship:    []string{"claude-opus-4"},
				Domains: map[string][]string{
					"security-audit": {"claude-sonnet-4"},
				},
			},
		},
		Domains: []skills.DomainSkillMatch{
			{
				Domain:               "security-audit",
				Matched:              true,
				RecommendedModelTier: "flagship",
				RecommendedEffort:    "high",
				TierMapModels:        map[string][]string{"claude": {"claude-sonnet-4"}},
			},
		},
	}
	md := strings.Join(renderSpecialistBindingsLines(sr), "\n")
	if !strings.Contains(md, "`standard/high`") {
		t.Fatalf("expected lowered effective domain floor `standard/high` in Min Floor column, got:\n%s", md)
	}
}

func TestPreCommitSpecBoundaryDriftJSONUntruncatedAndRedacted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	_, repo := initProjectRepo(t, home, nil)
	writeFile(t, filepath.Join(repo, "internal", "allowed", "a.go"), "package allowed\nfunc Base() {}\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "base")
	testutil.SetBranchPureFS(t, repo, "feat/boundary-json")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	specMD := makeValidArchitectSpecMarkdown("")
	specMD = strings.Replace(specMD, "internal/pkg/a.go", "internal/allowed/a.go", 1)
	if _, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, "feat/boundary-json", specMD, sweepreceipt.SaveSpecOptions{
		Reason:      "boundary drift json test",
		ResolveOpts: config.ResolveOptions{HomeDir: home},
	}); err != nil {
		t.Fatalf("SaveBranchSpec: %v", err)
	}

	// Stage 6 out-of-spec files (exceeding the 5-item summarized check detail limit)
	// plus a filename carrying a fake secret token to verify redaction.
	secretToken := "ghp_" + "1234567890" + "12345678901234567890123456"
	for _, rel := range []string{
		"internal/extra1/e1.go",
		"internal/extra2/e2.go",
		"internal/extra3/e3.go",
		"internal/extra4/e4.go",
		"internal/extra5/e5.go",
		"internal/extra6/e6_" + secretToken + ".go",
	} {
		writeFile(t, filepath.Join(repo, rel), "package extra\n")
	}
	runGitTest(t, repo, "add", ".")

	rep, err := PrepareSweep(ctx, repo, SweepOptions{
		PreCommit:     true,
		SkipChecks:    true,
		IncludeSkills: Bool(false),
		HomeDir:       home,
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep(PreCommit): %v", err)
	}
	if len(rep.SpecBoundaryDrift) < 6 {
		t.Fatalf("expected >=6 SpecBoundaryDrift entries, got %d: %v", len(rep.SpecBoundaryDrift), rep.SpecBoundaryDrift)
	}

	payload := rep.ToJSONPayload()
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), secretToken) {
		t.Fatalf("spec_boundary_drift JSON leaked secret token:\n%s", string(rawJSON))
	}
	var decoded struct {
		SpecBoundaryDrift []string `json:"spec_boundary_drift"`
		Checks            []struct {
			Name   string `json:"name"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if len(decoded.SpecBoundaryDrift) != len(rep.SpecBoundaryDrift) || len(decoded.SpecBoundaryDrift) < 6 {
		t.Fatalf("expected untruncated spec_boundary_drift array (%d items), got %d: %v", len(rep.SpecBoundaryDrift), len(decoded.SpecBoundaryDrift), decoded.SpecBoundaryDrift)
	}
	foundCheck := false
	for _, chk := range decoded.Checks {
		if chk.Name == "spec_boundary_drift" {
			foundCheck = true
			if !strings.Contains(chk.Detail, "and 1 more") && !strings.Contains(chk.Detail, "more") {
				t.Errorf("expected summarized check detail for >5 boundary drift items, got: %q", chk.Detail)
			}
		}
	}
	if !foundCheck {
		t.Fatalf("expected spec_boundary_drift check in JSON payload")
	}
}

func TestSpecBoundaryDriftUntrackedAndRenamedCopiedFiles(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.TriageArchitectTrigger = "auto"
	cfg.Specialists.ArchitectHandoff = "auto"
	archSpec := &ArchitectSpecSummary{
		Present:       true,
		Source:        "branch-store",
		ProposedPaths: []string{"internal/allowed/dest.go", "internal/allowed/copy.go"},
	}
	oldSrc := "internal/old/src.go"
	files := []ChangedFile{
		{Status: "??", Path: "internal/untracked/new.go"},
		{Status: "R100", Path: "internal/moved/a.go", OldPath: &oldSrc},
		{Status: "R085", Path: "internal/moved/b.go", OldPath: &oldSrc},
		{Status: "C100", Path: "internal/copied/c.go", OldPath: &oldSrc},
		{Status: "??", Path: "internal/untracked/new_test.go"},
		{Status: "R100", Path: "internal/moved/b_test.go", OldPath: &oldSrc},
		{Status: "R100", Path: "internal/allowed/dest.go", OldPath: &oldSrc},
		{Status: "C100", Path: "internal/allowed/copy.go", OldPath: &oldSrc},
	}

	drift := collectSpecBoundaryDrift(files, "", archSpec, preCommitAuditResult{}, cfg, false)
	want := []string{
		"internal/copied/c.go (renamed/copied file outside spec proposed_paths)",
		"internal/moved/a.go (renamed/copied file outside spec proposed_paths)",
		"internal/moved/b.go (renamed/copied file outside spec proposed_paths)",
		"internal/untracked/new.go (new file outside spec proposed_paths)",
	}
	if !slices.Equal(drift, want) {
		t.Fatalf("collectSpecBoundaryDrift mismatch:\ngot:  %v\nwant: %v", drift, want)
	}
}

func TestMultiLanePartitionFileCountTriggerAndSingleLaneInactive(t *testing.T) {
	t.Parallel()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.MultiLanePartition = true
	opts := SweepOptions{MaxBytes: Int(10_000), Env: map[string]string{}}
	_, laneFileTrigger, err := ResolveMultiLaneThresholds(200_000, opts.MaxBytes)
	if err != nil {
		t.Fatalf("ResolveMultiLaneThresholds: %v", err)
	}
	if laneFileTrigger != 4 {
		t.Fatalf("laneFileTrigger = %d, want 4", laneFileTrigger)
	}

	makeSmallDiff := func(paths []string) string {
		var b strings.Builder
		for _, p := range paths {
			fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n+x\n", p, p, p, p)
		}
		return b.String()
	}

	t.Run("file_count_trigger_small_bytes_two_subsystems", func(t *testing.T) {
		t.Parallel()
		paths := []string{
			"internal/alpha/a.go",
			"internal/alpha/b.go",
			"internal/beta/c.go",
			"internal/beta/d.go",
			"internal/gamma/e.go",
		}
		diffText := makeSmallDiff(paths)
		if len(diffText) > 10_000 {
			t.Fatalf("expected small diff <= 10000 bytes, got %d", len(diffText))
		}
		files := make([]ChangedFile, len(paths))
		for i, p := range paths {
			files[i] = ChangedFile{Status: "M", Path: p}
		}
		mp, err := buildMultiLanePartition(cfg, opts, false, diffText, len(diffText), files, "", false)
		if err != nil {
			t.Fatalf("buildMultiLanePartition: %v", err)
		}
		if !mp.Active || len(mp.Lanes) < 2 {
			t.Fatalf("expected Active=true with >=2 lanes, got %+v", mp)
		}
		seen := 0
		for _, lane := range mp.Lanes {
			if lane.Oversized {
				t.Errorf("unexpected Oversized lane: %+v", lane)
			}
			if len(lane.Files) > laneFileTrigger {
				t.Errorf("lane %d has %d files > laneFileTrigger %d: %+v", lane.Index, len(lane.Files), laneFileTrigger, lane)
			}
			if lane.DiffBytes > mp.LaneMaxBytes {
				t.Errorf("lane %d has %d bytes > laneMaxBytes %d: %+v", lane.Index, lane.DiffBytes, mp.LaneMaxBytes, lane)
			}
			seen += len(lane.Files)
		}
		if seen != len(paths) {
			t.Errorf("total partitioned files = %d, want %d", seen, len(paths))
		}
	})

	t.Run("single_bucket_exceeds_file_trigger_splits_non_oversized", func(t *testing.T) {
		t.Parallel()
		paths := []string{
			"internal/alpha/f1.go",
			"internal/alpha/f2.go",
			"internal/alpha/f3.go",
			"internal/alpha/f4.go",
			"internal/alpha/f5.go",
			"internal/alpha/f6.go",
			"internal/beta/g1.go",
		}
		diffText := makeSmallDiff(paths)
		files := make([]ChangedFile, len(paths))
		for i, p := range paths {
			files[i] = ChangedFile{Status: "M", Path: p}
		}
		mp, err := buildMultiLanePartition(cfg, opts, false, diffText, len(diffText), files, "", false)
		if err != nil {
			t.Fatalf("buildMultiLanePartition: %v", err)
		}
		if !mp.Active || len(mp.Lanes) < 2 {
			t.Fatalf("expected Active=true with >=2 lanes, got %+v", mp)
		}
		alphaLanes := 0
		for _, lane := range mp.Lanes {
			if lane.Oversized {
				t.Errorf("unexpected Oversized lane: %+v", lane)
			}
			if len(lane.Files) > laneFileTrigger {
				t.Errorf("lane %d exceeds laneFileTrigger %d: %+v", lane.Index, laneFileTrigger, lane)
			}
			if slices.Contains(lane.Subsystems, "internal/alpha") {
				alphaLanes++
			}
		}
		if alphaLanes < 2 {
			t.Errorf("expected internal/alpha split across >=2 sub-lanes, got %+v", mp.Lanes)
		}
	})

	t.Run("single_oversized_file_stays_active", func(t *testing.T) {
		t.Parallel()
		hugeDiff := "diff --git a/internal/alpha/huge.go b/internal/alpha/huge.go\n--- a/internal/alpha/huge.go\n+++ b/internal/alpha/huge.go\n@@ -1 +1 @@\n" + strings.Repeat("+z\n", 4500)
		mp, err := buildMultiLanePartition(cfg, opts, false, hugeDiff, len(hugeDiff), []ChangedFile{
			{Status: "M", Path: "internal/alpha/huge.go"},
		}, "", false)
		if err != nil {
			t.Fatalf("buildMultiLanePartition: %v", err)
		}
		if !mp.Active || len(mp.Lanes) != 1 || !mp.Lanes[0].Oversized {
			t.Fatalf("expected Active=true with 1 Oversized lane, got %+v", mp)
		}
	})

	t.Run("header_overhead_single_non_oversized_lane_inactive", func(t *testing.T) {
		t.Parallel()
		smallDiff := makeSmallDiff([]string{"internal/alpha/only.go"})
		mp, err := buildMultiLanePartition(cfg, opts, false, smallDiff, 10_500, []ChangedFile{
			{Status: "M", Path: "internal/alpha/only.go"},
		}, "", false)
		if err != nil {
			t.Fatalf("buildMultiLanePartition: %v", err)
		}
		if mp.Active || mp.Lanes == nil || len(mp.Lanes) != 0 {
			t.Fatalf("expected Active=false and empty non-nil Lanes, got %+v", mp)
		}
	})
}

func TestSweepPrepUntouchedPackagesFreezeAndDecoupledHygiene(t *testing.T) {
	t.Parallel()
	t.Run("M7_2_case_insensitive_dir_folding", func(t *testing.T) {
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		files := []ChangedFile{
			{Status: "M", Path: "pkg1/a.go"},
			{Status: "M", Path: "Pkg1/b.go"},
			{Status: "M", Path: "pkg2/c.go"},
		}
		prev := "deadbeef"
		inc := []ChangedFile{{Status: "M", Path: "pkg2/c.go"}}
		pkgs := buildUntouchedBranchPackages(files, false, &prev, inc, cfg, false, nil, true)
		if len(pkgs) != 1 {
			t.Fatalf("expected 1 folded package, got %+v", pkgs)
		}
		if pkgs[0].Directory != "Pkg1" {
			t.Errorf("expected canonical lexicographically smallest casing Pkg1, got %q", pkgs[0].Directory)
		}
		if len(pkgs[0].Files) != 2 {
			t.Errorf("expected 2 merged files in Pkg1, got %+v", pkgs[0].Files)
		}
	})

	t.Run("M7_3_freeze_rejects_skip_checks_and_no_prescreens", func(t *testing.T) {
		repo := t.TempDir()
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{Freeze: true, SkipChecks: true}); err == nil || !strings.Contains(err.Error(), "--skip-checks") {
			t.Fatalf("expected error for Freeze+SkipChecks, got %v", err)
		}
		noPrescreens := false
		if _, err := PrepareSweep(context.Background(), repo, SweepOptions{Freeze: true, IncludePrescreens: &noPrescreens}); err == nil || !strings.Contains(err.Error(), "--no-prescreens") {
			t.Fatalf("expected error for Freeze+IncludePrescreens=false, got %v", err)
		}
	})

	t.Run("M7_4_precommit_render_modes", func(t *testing.T) {
		baseIn := PreCommitRenderInput{
			Mode:            "project",
			Profile:         "standard",
			Branch:          "feat/test",
			BaseRef:         "main",
			ReviewableFiles: []ChangedFile{{Status: "M", Path: "a.go"}},
		}

		// Default (empty -> enforce) includes --siblings-checked and fail-closed rule.
		enfMD := RenderPreCommitBundle(baseIn)
		if !strings.Contains(enfMD, "--siblings-checked <N>") || !strings.Contains(enfMD, "--sibling-scope-note") || !strings.Contains(enfMD, "Fail-Closed Pre-Commit Rejection Rule") {
			t.Errorf("enforce render missing expected sibling flags/rule:\n%s", enfMD)
		}

		// siblings_checked_mode = off omits --siblings-checked and --sibling-scope-note.
		offSib := baseIn
		offSib.SiblingsCheckedMode = "off"
		offSibMD := RenderPreCommitBundle(offSib)
		if strings.Contains(offSibMD, "--siblings-checked <N>") || strings.Contains(offSibMD, "--sibling-scope-note") {
			t.Errorf("siblings_checked_mode=off should omit sibling flags:\n%s", offSibMD)
		}
		if !strings.Contains(offSibMD, "workflow.siblings_checked_mode = off") {
			t.Errorf("siblings_checked_mode=off missing off wording:\n%s", offSibMD)
		}

		// advisory mode renders advisory wording.
		adv := baseIn
		adv.FixVerifyMode = "advisory"
		adv.SiblingsCheckedMode = "advisory"
		advMD := RenderPreCommitBundle(adv)
		if !strings.Contains(advMD, "Advisory Sibling-Class Verification") || !strings.Contains(advMD, "--siblings-checked <N>") {
			t.Errorf("advisory render missing expected wording:\n%s", advMD)
		}

		// fix_verify_mode = off renders off wording.
		offFV := baseIn
		offFV.FixVerifyMode = "off"
		offFVMD := RenderPreCommitBundle(offFV)
		if !strings.Contains(offFVMD, "workflow.fix_verify_mode = off") {
			t.Errorf("fix_verify_mode=off missing off wording:\n%s", offFVMD)
		}
	})

	t.Run("M7_1_and_M7_5_decoupled_precommit_and_exact_nonconv", func(t *testing.T) {
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
			"# Findings",
			"",
			"## Active Branch Steps & Kept Findings",
			"",
			"| ID | Status | Summary |",
			"| --- | --- | --- |",
			"| `R1-1` | Closed | Touch `pkg1/a.go` |",
			"| `R2-1` | Open | Touch `pkg1/a.go` |",
			"| `R2-2` | Dropped | Touch `pkg2/b.go` |",
			"",
		}, "\n"))
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		cfg.Workflow.FindingsHygieneMode = "off"
		cfg.Workflow.NonConvergenceMode = "enforce"
		pf, errNote, pfCheck, ncCheck := loadPriorFindingsForPreCommit(context.Background(), repo, cfg, home, nil, "", "feat/test", false)
		if errNote != "" || pf == nil {
			t.Fatalf("unexpected error loading prior findings: errNote=%q pf=%+v", errNote, pf)
		}
		if pfCheck.Status != checks.StatusPass || !strings.Contains(pfCheck.Detail, "findings_hygiene_mode = off") {
			t.Errorf("expected skipped PASS prior_findings when findings_hygiene_mode=off, got %+v", pfCheck)
		}
		if ncCheck == nil || ncCheck.Status != checks.StatusFail {
			t.Errorf("expected non_convergence FAIL when non_convergence_mode=enforce, got %+v", ncCheck)
		}

		// Verify M7-1 exact normalized matching does not false-match suffix/prefix paths.
		warned := []findings.NonConvergenceWarning{{File: "pkg1/a.go", Rounds: []int{1, 2}}}
		reviewable := []ChangedFile{
			{Status: "M", Path: "a.go"},
			{Status: "M", Path: "pkg1/a.go"},
			{Status: "M", Path: "pkg2/b.go"},
		}
		nonConvFiles := make(map[string]bool)
		warnedPaths := make(map[string]bool, len(warned))
		for _, w := range warned {
			warnedPaths[strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(w.File)), "./")] = true
		}
		for _, cf := range reviewable {
			if warnedPaths[strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(cf.Path)), "./")] {
				nonConvFiles[cf.Path] = true
			}
		}
		if nonConvFiles["a.go"] || !nonConvFiles["pkg1/a.go"] {
			t.Fatalf("exact matching failed: %+v", nonConvFiles)
		}
		untouched := buildUntouchedBranchPackages(reviewable, false, nil, nil, cfg, true, nonConvFiles, false)
		if len(untouched) != 2 || untouched[0].Directory != "." || untouched[1].Directory != "pkg2" {
			t.Fatalf("expected untouched [., pkg2], got %+v", untouched)
		}
	})
}

func TestPreCommitSkipsPriorFindingsWhenBothModesOff(t *testing.T) {
	t.Parallel()
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	// Place a directory at docs/findings.md so any attempt to read the single-file ledger fails closed
	// deterministically on both POSIX and Windows without requiring symlink privileges.
	docsDir := filepath.Join(repo, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(docsDir, "findings.md"))
	if err := os.Mkdir(filepath.Join(docsDir, "findings.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfg.Workflow.FindingsHygieneMode = "off"
	cfg.Workflow.NonConvergenceMode = "off"

	pf, errNote, pfCheck, ncCheck := loadPriorFindingsForPreCommit(context.Background(), repo, cfg, home, nil, "", "feat/test", false)
	if errNote != "" || ncCheck != nil {
		t.Fatalf("expected empty errNote and nil ncCheck when both modes off, got errNote=%q ncCheck=%+v", errNote, ncCheck)
	}
	if pf == nil || pf.Exists || pf.StorageMode != "disabled" || len(pf.Items) != 0 || len(pf.MissingDropReasons) != 0 {
		t.Fatalf("unexpected prior findings struct when both modes off: %+v", pf)
	}
	if pfCheck.Name != "prior_findings" || pfCheck.Status != checks.StatusPass || pfCheck.Detail != "skipped by workflow.findings_hygiene_mode = off" {
		t.Fatalf("unexpected prior_findings check when both modes off: %+v", pfCheck)
	}

	// When non_convergence_mode != "off", ledger reading still runs and evaluates non-convergence.
	if err := os.Remove(filepath.Join(docsDir, "findings.md")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "docs", "findings.md"), strings.Join([]string{
		"# Findings",
		"",
		"## Active Branch Steps & Kept Findings",
		"",
		"| ID | Status | Summary |",
		"| --- | --- | --- |",
		"| `R1-1` | Closed | Touch `pkg1/a.go` |",
		"| `R2-1` | Open | Touch `pkg1/a.go` |",
		"",
	}, "\n"))
	cfg.Workflow.NonConvergenceMode = "enforce"
	pf2, errNote2, pfCheck2, ncCheck2 := loadPriorFindingsForPreCommit(context.Background(), repo, cfg, home, nil, "", "feat/test", false)
	if errNote2 != "" || pf2 == nil {
		t.Fatalf("unexpected error when non_convergence_mode=enforce: errNote=%q pf=%+v", errNote2, pf2)
	}
	if pfCheck2.Status != checks.StatusPass || pfCheck2.Detail != "skipped by workflow.findings_hygiene_mode = off" {
		t.Fatalf("expected skipped PASS prior_findings when findings_hygiene_mode=off, got %+v", pfCheck2)
	}
	if ncCheck2 == nil || ncCheck2.Status != checks.StatusFail {
		t.Fatalf("expected non_convergence FAIL when non_convergence_mode=enforce, got %+v", ncCheck2)
	}
}

func TestBatchedAutoSymbolInteractionRefsParityAndFallback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testutil.CloneGitRepo(t, dir, "main")

	// Regular source file with multiple symbols, >25 lines for symAlpha to test per-symbol cap,
	// and a secret value to verify redaction.
	var alphaLines strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&alphaLines, "func useAlpha_%d() { symAlpha() }\n", i)
	}
	fakeToken := "ghp_" + "123456789012345678901234567890123456"
	alphaLines.WriteString("func useBoth() { symAlpha(); symBeta(); apiKey := \"" + fakeToken + "\" }\n")
	writeFile(t, filepath.Join(dir, "pkg", "a.go"), alphaLines.String())

	// Exempt file and blocked file (must be excluded for auto-symbol).
	writeFile(t, filepath.Join(dir, "docs", "nits", "note.md"), "symAlpha symBeta\n")
	writeFile(t, filepath.Join(dir, ".env"), "SECRET=symAlpha symBeta\n")

	// Colon-containing filename (non-Windows).
	colonFile := ""
	if runtime.GOOS != "windows" {
		colonFile = "pkg/a:b.go"
		writeFile(t, filepath.Join(dir, colonFile), "func useColon() { symBeta() }\n")
	}

	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-m", "init")
	headSHA := testutil.HeadOIDPureFS(t, dir)

	diffText := strings.Join([]string{
		"diff --git a/pkg/a.go b/pkg/a.go",
		"+++ b/pkg/a.go",
		"@@ -1,1 +1,2 @@",
		"+func symBeta() {}",
		"+func symAlpha() {}",
	}, "\n")
	exempt := prescreens.NormalizeExemptPatterns([]string{"docs/nits"})
	blocked := gitutil.CompileBlockedStagedGlobs([]string{".env"})

	refs, err := collectInteractionRefsWithFilter(
		context.Background(),
		dir,
		headSHA,
		".",
		"",
		exempt,
		blocked,
		false,
		diffText,
		nil,
		true,
	)
	if err != nil {
		t.Fatalf("collectInteractionRefsWithFilter: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 auto-symbol refs, got %d: %+v", len(refs), refs)
	}
	if refs[0].Query != "symBeta" || refs[1].Query != "symAlpha" {
		t.Fatalf("expected original symbol order [symBeta, symAlpha], got [%s, %s]", refs[0].Query, refs[1].Query)
	}
	if len(refs[1].Matches) != maxGrepLinesPerQuery || !refs[1].Truncated {
		t.Fatalf("expected symAlpha capped at %d with Truncated=true, got len=%d truncated=%v", maxGrepLinesPerQuery, len(refs[1].Matches), refs[1].Truncated)
	}
	for _, r := range refs {
		for _, m := range r.Matches {
			if strings.Contains(m, "docs/nits/note.md") || strings.Contains(m, ".env:") {
				t.Fatalf("expected exempt/blocked file excluded, got match %q", m)
			}
			if strings.Contains(m, fakeToken) {
				t.Fatalf("expected secret redacted in match %q", m)
			}
		}
	}
	if colonFile != "" {
		foundColon := false
		for _, m := range refs[0].Matches {
			if strings.HasPrefix(m, colonFile+":1:") {
				foundColon = true
			}
		}
		if !foundColon {
			t.Fatalf("expected colon filename match in symBeta refs, got %+v", refs[0].Matches)
		}
	}

	// Verify >4 KiB raw line fallback still finds symbol placed past byte 4096.
	longPrefix := strings.Repeat("x", maxGrepRawLineBytes+128)
	writeFile(t, filepath.Join(dir, "pkg", "long.go"), "func f() { // "+longPrefix+" symBeta() }\n")
	runGitTest(t, dir, "add", "pkg/long.go")
	runGitTest(t, dir, "commit", "-m", "add long line")
	headSHA2 := testutil.HeadOIDPureFS(t, dir)

	refsFallback, err := collectInteractionRefsWithFilter(
		context.Background(),
		dir,
		headSHA2,
		".",
		"",
		exempt,
		blocked,
		false,
		diffText,
		nil,
		true,
	)
	if err != nil {
		t.Fatalf("collectInteractionRefsWithFilter (fallback): %v", err)
	}
	if len(refsFallback) != 2 {
		t.Fatalf("expected 2 refs after >4KiB fallback, got %d: %+v", len(refsFallback), refsFallback)
	}
	foundLong := false
	for _, m := range refsFallback[0].Matches {
		if strings.HasPrefix(m, "pkg/long.go:1:") {
			foundLong = true
		}
	}
	if !foundLong {
		t.Fatalf("expected pkg/long.go match via fallback, got %+v", refsFallback[0].Matches)
	}

	// R1-K8: All symbols saturated triggers early exit with err == nil even when a
	// trailing file contains a >4KiB line.
	t.Run("AllSaturatedEarlyExitIgnoresTrailingLongLine", func(t *testing.T) {
		satDir := t.TempDir()
		testutil.CloneGitRepo(t, satDir, "main")
		var buf strings.Builder
		for i := 0; i < maxGrepLinesPerQuery+5; i++ {
			fmt.Fprintf(&buf, "func sat_%d() { symAlpha(); symBeta() }\n", i)
		}
		writeFile(t, filepath.Join(satDir, "a_sat.go"), buf.String())
		// Trailing file (sorted after a_sat.go) has a >4KiB line.
		writeFile(t, filepath.Join(satDir, "z_long.go"), "func z() { // "+strings.Repeat("y", maxGrepRawLineBytes+256)+" symBeta() }\n")
		runGitTest(t, satDir, "add", ".")
		runGitTest(t, satDir, "commit", "-m", "init sat")
		satHead := testutil.HeadOIDPureFS(t, satDir)

		gitExe, err := gitutil.ResolveGitExecutable()
		if err != nil {
			t.Fatalf("ResolveGitExecutable: %v", err)
		}
		autoQs := []interactionQuerySpec{
			{pattern: "symAlpha", source: "auto-symbol"},
			{pattern: "symBeta", source: "auto-symbol"},
		}
		got, err := collectBatchedAutoSymbolRefs(
			context.Background(), gitExe, cleanGitEnv(), satDir, satHead, ".",
			satHead+":", "", false, blocked, exempt, autoQs, maxInteractionRefBytes,
		)
		if err != nil {
			t.Fatalf("expected early exit err == nil when all symbols saturated before trailing >4KiB line, got %v", err)
		}
		if len(got) != 2 || len(got[0].Matches) != maxGrepLinesPerQuery || !got[0].Truncated || len(got[1].Matches) != maxGrepLinesPerQuery || !got[1].Truncated {
			t.Fatalf("unexpected saturated early-exit refs: %+v", got)
		}
	})

	// R1-K9: A >4KiB line with symAlpha in bytes 0..4096 and symBeta past byte 4096
	// must trigger fallback and preserve BOTH matches.
	t.Run("LongLineWithPartialPrefixMatchTriggersFallback", func(t *testing.T) {
		longDir := t.TempDir()
		testutil.CloneGitRepo(t, longDir, "main")
		pad := strings.Repeat("p", maxGrepRawLineBytes+128)
		writeFile(t, filepath.Join(longDir, "split.go"), "func f() { symAlpha(); // "+pad+" symBeta() }\n")
		runGitTest(t, longDir, "add", ".")
		runGitTest(t, longDir, "commit", "-m", "init split")
		splitHead := testutil.HeadOIDPureFS(t, longDir)

		gitExe, err := gitutil.ResolveGitExecutable()
		if err != nil {
			t.Fatalf("ResolveGitExecutable: %v", err)
		}
		autoQs := []interactionQuerySpec{
			{pattern: "symAlpha", source: "auto-symbol"},
			{pattern: "symBeta", source: "auto-symbol"},
		}
		if _, err := collectBatchedAutoSymbolRefs(
			context.Background(), gitExe, cleanGitEnv(), longDir, splitHead, ".",
			splitHead+":", "", false, blocked, exempt, autoQs, maxInteractionRefBytes,
		); err == nil {
			t.Fatalf("expected overflow fallback error when >4KiB line matched only symAlpha in prefix")
		}

		gotFallback, err := collectInteractionRefsWithFilter(
			context.Background(), longDir, splitHead, ".", "", exempt, blocked, false, diffText, nil, true,
		)
		if err != nil {
			t.Fatalf("collectInteractionRefsWithFilter: %v", err)
		}
		if len(gotFallback) != 2 {
			t.Fatalf("expected both symBeta and symAlpha preserved after fallback, got %+v", gotFallback)
		}
		for _, r := range gotFallback {
			if len(r.Matches) != 1 || !strings.HasPrefix(r.Matches[0], "split.go:1:") {
				t.Fatalf("expected split.go:1 match for %s, got %+v", r.Query, r.Matches)
			}
		}
	})
}

func TestSweepPrepFoldedBatchUnfilteredDiffAndSiblingShare(t *testing.T) {
	t.Parallel()
	// 1. Project Mode unfilteredDiff reuse helper.
	cfgProject, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatalf("DefaultConfigForProfile: %v", err)
	}
	cfgProject.Mode = config.ModeProject
	cfgProject.Docs.Tests = "docs/tests.md"
	cfgProject.Bar.RealCasesOnly = true
	cfgProject.Bar.RequireTestsDocParity = false
	cfgProject.Tests.Roots = []string{"internal"}

	if !canReuseCommittedDiffWithExempt(cfgProject, []ChangedFile{{Path: "docs/nits/perf.md"}}, false) {
		t.Fatal("expected unrelated exempt file in Project Mode to allow unfilteredDiff reuse")
	}
	if canReuseCommittedDiffWithExempt(cfgProject, []ChangedFile{{Path: "docs/tests.md"}}, false) {
		t.Fatal("expected exempt docs.tests file to disable unfilteredDiff reuse")
	}
	if canReuseCommittedDiffWithExempt(cfgProject, []ChangedFile{{Path: "internal/foo_test.go"}}, false) {
		t.Fatal("expected exempt test file under tests.roots to disable unfilteredDiff reuse when real_cases_only && !require_tests_doc_parity")
	}
	cfgProject.Bar.RequireTestsDocParity = true
	if !canReuseCommittedDiffWithExempt(cfgProject, []ChangedFile{{Path: "internal/foo_test.go"}}, false) {
		t.Fatal("expected exempt test file to allow unfilteredDiff reuse when require_tests_doc_parity is true")
	}
	cfgGlobal := *cfgProject
	cfgGlobal.Mode = config.ModeGlobal
	if canReuseCommittedDiffWithExempt(&cfgGlobal, []ChangedFile{{Path: "docs/nits/perf.md"}}, false) {
		t.Fatal("expected Global Mode with exempt files to disable unfilteredDiff reuse")
	}

	// 2. Shared ls-files --stage -z cache across uncommitted and branch sibling surfaces.
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(repo, "pkg1", "a.go"), "package pkg1\n")
	writeFile(t, filepath.Join(repo, "pkg1", "b.go"), "package pkg1\n")
	writeFile(t, filepath.Join(repo, "pkg2", "c.go"), "package pkg2\n")
	writeFile(t, filepath.Join(repo, "pkg2", "d.go"), "package pkg2\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "add pkgs")
	runGitTest(t, repo, "branch", "-f", "main", "HEAD")
	testutil.SetBranchPureFS(t, repo, "feat/batch-share")
	writeFile(t, filepath.Join(repo, "pkg1", "a.go"), "package pkg1\n// branch edit\n")
	runGitTest(t, repo, "add", "pkg1/a.go")
	runGitTest(t, repo, "commit", "-m", "branch edit pkg1")
	mb := strings.TrimSpace(runGitTest(t, repo, "merge-base", "main", "HEAD"))

	cache := &trackedFilesStageZCache{}
	uncommitted, err := collectPreCommitSiblingSurface(
		context.Background(), repo, repo, ".", "",
		[]ChangedFile{{Status: "M", Path: "pkg2/c.go"}},
		nil, nil, false, cache,
	)
	if err != nil {
		t.Fatalf("collectPreCommitSiblingSurface: %v", err)
	}
	if !cache.loaded || len(uncommitted) != 1 || len(uncommitted[0].SiblingFiles) != 1 || uncommitted[0].SiblingFiles[0] != "pkg2/d.go" {
		t.Fatalf("unexpected uncommitted sibling surface: loaded=%v %+v", cache.loaded, uncommitted)
	}
	branchSibs, err := collectBranchSiblingSurface(
		context.Background(), repo, repo, ".", "",
		&mb, uncommitted, nil, nil, false, cache,
	)
	if err != nil {
		t.Fatalf("collectBranchSiblingSurface: %v", err)
	}
	if len(branchSibs) != 1 || len(branchSibs[0].SiblingFiles) != 1 || branchSibs[0].SiblingFiles[0] != "pkg1/b.go" {
		t.Fatalf("unexpected branch sibling surface: %+v", branchSibs)
	}

	// 3. PrepareBaselineSweep runs cleanly with ResolvedGitInput + PreResolvedGit.
	rep, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
		HomeDir:       home,
		SkillsHome:    home,
		DiskUsageFn:   ampleDisk,
		IncludeSkills: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("PrepareBaselineSweep: %v", err)
	}
	if rep == nil || len(rep.Checks) == 0 {
		t.Fatalf("expected non-empty baseline checks, got %+v", rep)
	}
	if _, ok := findCheck(rep.Checks, "protected_files"); !ok {
		t.Fatalf("expected protected_files check from folded batch, got %+v", rep.Checks)
	}
	if _, ok := findCheck(rep.Checks, "git_hygiene"); !ok {
		t.Fatalf("expected git_hygiene check, got %+v", rep.Checks)
	}
	if _, ok := findCheck(rep.Checks, "findings_hygiene"); !ok {
		t.Fatalf("expected findings_hygiene check, got %+v", rep.Checks)
	}

	// 4. R1-K5: PrepareBaselineSweep resolves DiffBase -> protected_files PASS on clean branch,
	// FAIL on committed docs/intent.md edit, and fails closed on nonexistent explicit --base.
	t.Run("BaselineResolvesDiffBaseForProtectedFilesAndExplicitBase", func(t *testing.T) {
		pf, ok := findCheck(rep.Checks, "protected_files")
		if !ok || pf.Status != checks.StatusPass {
			t.Fatalf("expected protected_files PASS on clean baseline, got (%+v, ok=%v)", pf, ok)
		}
		if strings.Contains(pf.Detail, "base ref not found") {
			t.Fatalf("unexpected false base ref not found warning/detail: %q", pf.Detail)
		}

		nonexistent := "refs/heads/does-not-exist-baseline"
		if _, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
			HomeDir:       home,
			SkillsHome:    home,
			BaseRef:       &nonexistent,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		}); err == nil {
			t.Fatal("expected PrepareBaselineSweep to fail closed on nonexistent explicit --base")
		}

		// Verify secret-like nonexistent explicit --base is redacted in error output.
		fakeBaseToken := "ghp_" + "123456789012345678901234567890123456"
		_, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
			HomeDir:       home,
			SkillsHome:    home,
			BaseRef:       &fakeBaseToken,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		})
		if err == nil {
			t.Fatal("expected PrepareBaselineSweep to fail closed on secret-like nonexistent explicit --base")
		}
		if strings.Contains(err.Error(), fakeBaseToken) {
			t.Fatalf("expected secret-like --base redacted in error, got %q", err.Error())
		}

		// Commit edit to protected docs/intent.md on feature branch.
		intentPath := filepath.Join(repo, "docs", "intent.md")
		existing, _ := os.ReadFile(intentPath)
		writeFile(t, intentPath, string(existing)+"\n- unauthorized change\n")
		runGitTest(t, repo, "add", "docs/intent.md")
		runGitTest(t, repo, "commit", "-m", "edit protected intent")

		repFail, err := PrepareBaselineSweep(context.Background(), repo, BaselineOptions{
			HomeDir:       home,
			SkillsHome:    home,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep (protected edit): %v", err)
		}
		pfFail, ok := findCheck(repFail.Checks, "protected_files")
		if !ok || pfFail.Status != checks.StatusWarn {
			t.Fatalf("expected protected_files WARN on committed docs/intent.md edit under standard advisory default, got (%+v, ok=%v)", pfFail, ok)
		}
	})

	// 5. R1-K3: Monorepo subpath clean + .env staged at monorepo root still fails git_hygiene
	// across PrepareSweep, preparePreCommitSweep, and PrepareBaselineSweep.
	t.Run("MonorepoSubpathCleanDetectsRootStagedBlockedGlob", func(t *testing.T) {
		monoHome := t.TempDir()
		monoRoot := t.TempDir()
		testutil.CloneGitRepo(t, monoRoot, "main")

		subDir := filepath.Join(monoRoot, "apps", "web")
		writeFile(t, filepath.Join(monoRoot, "root.txt"), "root\n")
		writeFile(t, filepath.Join(subDir, ".maldrek.toml"), "[maldrek]\nprofile = \"light\"\n\n[maldrek.git]\ndefault_branch = \"main\"\nblocked_staged_globs = [\".env\"]\n\n[maldrek.docs]\nintent = \"docs/intent.md\"\n")
		writeFile(t, filepath.Join(subDir, "docs", "intent.md"), "# Intent\n")
		writeFile(t, filepath.Join(subDir, "app.go"), "package web\n")
		runGitTest(t, monoRoot, "add", ".")
		runGitTest(t, monoRoot, "commit", "-m", "init monorepo")
		testutil.SetBranchPureFS(t, monoRoot, "feat/mono-sub")
		writeFile(t, filepath.Join(subDir, "app.go"), "package web\n// edit\n")
		runGitTest(t, monoRoot, "add", "apps/web/app.go")
		runGitTest(t, monoRoot, "commit", "-m", "sub edit")

		// Stage blocked .env at monorepo root while apps/web/ stays clean.
		writeFile(t, filepath.Join(monoRoot, ".env"), "LOCAL=1\n")
		runGitTest(t, monoRoot, "add", ".env")

		sweepRep, err := PrepareSweep(context.Background(), subDir, SweepOptions{
			HomeDir:       monoHome,
			SkillsHome:    monoHome,
			AllowDirty:    true,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("PrepareSweep (monorepo subpath): %v", err)
		}
		if gh, ok := findCheck(sweepRep.Checks, "git_hygiene"); !ok || gh.Status != checks.StatusFail {
			t.Fatalf("PrepareSweep: expected git_hygiene FAIL for root-staged .env, got (%+v, ok=%v)", gh, ok)
		}

		preRep, err := preparePreCommitSweep(context.Background(), subDir, SweepOptions{
			HomeDir:       monoHome,
			SkillsHome:    monoHome,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("preparePreCommitSweep (monorepo subpath): %v", err)
		}
		if gh, ok := findCheck(preRep.Checks, "git_hygiene"); !ok || gh.Status != checks.StatusFail {
			t.Fatalf("preparePreCommitSweep: expected git_hygiene FAIL for root-staged .env, got (%+v, ok=%v)", gh, ok)
		}

		baseRep, err := PrepareBaselineSweep(context.Background(), subDir, BaselineOptions{
			HomeDir:       monoHome,
			SkillsHome:    monoHome,
			DiskUsageFn:   ampleDisk,
			IncludeSkills: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("PrepareBaselineSweep (monorepo subpath): %v", err)
		}
		if gh, ok := findCheck(baseRep.Checks, "git_hygiene"); !ok || gh.Status != checks.StatusFail {
			t.Fatalf("PrepareBaselineSweep: expected git_hygiene FAIL for root-staged .env, got (%+v, ok=%v)", gh, ok)
		}
	})
}

func TestSweepPrepPreCommitMissingRealCaseProvenance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.Bar.RealCasesOnly = true
		cfg.Workflow.FindingsHygieneMode = "enforce"
	})
	writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc One() int { return 1 }\n")
	writeFile(t, filepath.Join(repo, "docs", "findings.md"),
		"# Findings\n\n## Current Branch Overview\n\n| Branch | Started | Status | Next Gate |\n| --- | --- | --- | --- |\n| `feat/swp-rco` | Dec 30, 2026 | Active | Review |\n\n## Active Branch Steps & Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `F-NOPROV` | Open | Uncited finding row |\n",
	)
	initGitMainAndBranch(t, repo, "init", "feat/swp-rco")
	writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc One() int { return 2 }\n")

	preRep := runPreCommitSweep(t, repo, home, "precommit_missing_prov")
	if preRep.PriorFindings == nil {
		t.Fatalf("expected PriorFindings populated")
	}
	wantMissing := []string{"F-NOPROV (missing date and source citation)"}
	if !reflect.DeepEqual(preRep.PriorFindings.MissingRealCaseProvenance, wantMissing) {
		t.Fatalf("PriorFindings.MissingRealCaseProvenance = %v, want %v", preRep.PriorFindings.MissingRealCaseProvenance, wantMissing)
	}
	pfCheck, ok := findCheck(preRep.Checks, "prior_findings")
	if !ok || pfCheck.Status != checks.StatusWarn || !strings.Contains(pfCheck.Detail, "missing real_cases_only provenance: F-NOPROV") {
		t.Fatalf("unexpected prior_findings check: ok=%v %+v", ok, pfCheck)
	}
	rendered := strings.Join(renderPriorFindingsSection(preRep.PriorFindings, "", false), "\n")
	if !strings.Contains(rendered, "**Missing Real-Case Provenance:**") || !strings.Contains(rendered, "F-NOPROV") {
		t.Fatalf("rendered markdown missing Missing Real-Case Provenance bullet:\n%s", rendered)
	}

	// Diff-scoped PrepareSweep fails findings_hygiene under enforce mode.
	sweepRep, err := PrepareSweep(ctx, repo, SweepOptions{
		AllowDirty:    true,
		IncludeSkills: boolPtr(false),
		HomeDir:       home,
		DiskUsageFn:   ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	hygCheck, ok := findCheck(sweepRep.Checks, "findings_hygiene")
	if !ok || hygCheck.Status != checks.StatusFail || !strings.Contains(hygCheck.Detail, "F-NOPROV") {
		t.Fatalf("expected findings_hygiene FAIL mentioning F-NOPROV, got ok=%v %+v", ok, hygCheck)
	}
}

func TestPreCommitBlockedRenameAndCopyExcludeBothEndpoints(t *testing.T) {
	t.Parallel()
	secretVal := "SUPER_SECRET_BLOCKED_PAYLOAD_987654"
	envContent := "API_KEY=" + secretVal + "\n" +
		"LINE_TWO=value_two_padding_data\n" +
		"LINE_THREE=value_three_padding_data\n" +
		"LINE_FOUR=value_four_padding_data\n"
	matcher := gitutil.CompileBlockedStagedGlobs([]string{".env"})

	t.Run("unit_rename_and_copy_exclude_both_endpoints", func(t *testing.T) {
		t.Parallel()
		raw := "R100\x00.env\x00config.txt\x00C095\x00.env\x00copied.txt\x00"
		rev, _, blockedRel, excl, trackedRev, blockedExcl := parsePreCommitTrackedNameStatusZ(
			raw, "", nil, matcher, false,
		)
		if len(rev) != 0 {
			t.Fatalf("expected 0 reviewable files, got %+v", rev)
		}
		if len(blockedRel) != 1 || blockedRel[0] != ".env" {
			t.Fatalf("expected blockedRel=[.env], got %v", blockedRel)
		}
		for _, want := range []string{".env", "config.txt", "copied.txt"} {
			if !blockedExcl[want] {
				t.Fatalf("expected %q in blockedExcludedGitPaths (%v)", want, blockedExcl)
			}
			if !slices.Contains(excl, want) {
				t.Fatalf("expected %q in excludedGitPaths (%v)", want, excl)
			}
			if trackedRev[want] {
				t.Fatalf("did not expect %q in trackedReviewableGitPaths (%v)", want, trackedRev)
			}
		}
	})

	t.Run("git_mv_blocked_to_nonblocked", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Git.BlockedStagedGlobs = []string{".env"}
		})
		writeFile(t, filepath.Join(repo, ".env"), envContent)
		writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Keep() int { return 1 }\n")
		initGitMainAndBranch(t, repo, "init", "feat/blocked-mv")

		runGitTest(t, repo, "mv", ".env", "config.txt")
		writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Keep() int { return 2 }\n")

		rep := runPreCommitSweep(t, repo, home, "blocked_mv")
		if strings.Contains(rep.BundleMarkdown, secretVal) {
			t.Fatalf("bundle leaked blocked secret payload via rename endpoint:\n%s", rep.BundleMarkdown)
		}
		if !strings.Contains(rep.BundleMarkdown, "Blocked Files Excluded") || !strings.Contains(rep.BundleMarkdown, "`.env`") {
			t.Fatalf("expected .env in Blocked Files Excluded section:\n%s", rep.BundleMarkdown)
		}
		for _, cf := range rep.ReviewableFiles {
			if cf.Path == "config.txt" || cf.Path == ".env" {
				t.Fatalf("unexpected blocked rename endpoint in ReviewableFiles: %+v", rep.ReviewableFiles)
			}
		}
	})

	t.Run("staged_git_mv_with_heavy_worktree_edits", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Git.BlockedStagedGlobs = []string{".env"}
		})
		writeFile(t, filepath.Join(repo, ".env"), envContent)
		writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Keep() int { return 1 }\n")
		initGitMainAndBranch(t, repo, "init", "feat/blocked-mv-edit")

		runGitTest(t, repo, "mv", ".env", "config.txt")
		var heavy strings.Builder
		heavy.WriteString("API_KEY=" + secretVal + "\n")
		for i := 0; i < 40; i++ {
			fmt.Fprintf(&heavy, "EXTRA_LINE_%02d=completely_different_content_%02d\n", i, i)
		}
		writeFile(t, filepath.Join(repo, "config.txt"), heavy.String())
		writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Keep() int { return 2 }\n")

		rep := runPreCommitSweep(t, repo, home, "blocked_mv_heavy_edit")
		if strings.Contains(rep.BundleMarkdown, secretVal) {
			t.Fatalf("bundle leaked blocked secret payload after heavy worktree edit:\n%s", rep.BundleMarkdown)
		}
		for _, cf := range rep.ReviewableFiles {
			if cf.Path == "config.txt" || cf.Path == ".env" {
				t.Fatalf("unexpected blocked rename endpoint in ReviewableFiles: %+v", rep.ReviewableFiles)
			}
		}
	})

	t.Run("unborn_head_excludes_blocked_paired_target_in_divergent_diff", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		testutil.CloneGitRepo(t, repo, "main")
		writeFile(t, filepath.Join(repo, "config.txt"), "INITIAL=clean\n")
		writeFile(t, filepath.Join(repo, "app.go"), "package app\nfunc Keep() int { return 1 }\n")
		runGitTest(t, repo, "add", "config.txt", "app.go")
		// Modify config.txt unstaged so porcelain reports AM (divergent staged+worktree).
		writeFile(t, filepath.Join(repo, "config.txt"), "LEAK="+secretVal+"\n")

		porcelainRes, err := gitutil.RunGit(context.Background(), repo, "-c", "core.quotepath=false", "status", "--porcelain=v1", "-z")
		if err != nil {
			t.Fatalf("git status: %v", err)
		}
		gitState := preCommitGitState{
			hasHead:          false,
			porcelainEntries: gitutil.ParsePorcelainZ(porcelainRes.Stdout),
		}
		files := preCommitFileSet{
			reviewableFiles: []ChangedFile{
				{Status: "A", Path: "app.go"},
			},
			excludedGitPaths:     []string{".env", "config.txt"},
			hasTrackedReviewable: true,
		}
		bundle, err := assemblePreCommitDiff(
			context.Background(), repo, repo, ".", "", nil, matcher, false, gitState, files,
		)
		if err != nil {
			t.Fatalf("assemblePreCommitDiff: %v", err)
		}
		if strings.Contains(bundle.rawDiffText, secretVal) || strings.Contains(bundle.rawDiffStat, "config.txt") {
			t.Fatalf("unborn HEAD divergent diff leaked excluded rename target:\nstat=%s\ndiff=%s", bundle.rawDiffStat, bundle.rawDiffText)
		}
	})

	t.Run("cross_boundary_exempt_to_nonexempt_rename_preserves_diff", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), nil)
		baseNote := "# Note\n\nline one shared content\nline two shared content\nline three shared content\nline four shared content\n"
		editedNote := "# Note\n\nline one shared content\nline two shared content\nline three shared content\nline four shared content\nstaged edit\n"
		writeFile(t, filepath.Join(repo, "docs", "nits", "note.md"), baseNote)
		initGitMainAndBranch(t, repo, "init", "feat/exempt-rename")

		// Stage edit on exempt file, then rename it to a non-exempt file in the worktree
		// with intent-to-add so HEAD->worktree sees the rename while HEAD->index still sees M docs/nits/note.md.
		writeFile(t, filepath.Join(repo, "docs", "nits", "note.md"), editedNote)
		runGitTest(t, repo, "add", "docs/nits/note.md")
		if err := os.Rename(filepath.Join(repo, "docs", "nits", "note.md"), filepath.Join(repo, "app.go")); err != nil {
			t.Fatalf("rename note.md -> app.go: %v", err)
		}
		runGitTest(t, repo, "add", "-N", "app.go")

		rep := runPreCommitSweep(t, repo, home, "exempt_to_nonexempt_rename")
		foundApp := false
		for _, cf := range rep.ReviewableFiles {
			if cf.Path == "app.go" {
				foundApp = true
			}
		}
		if !foundApp {
			t.Fatalf("expected app.go in ReviewableFiles, got %+v", rep.ReviewableFiles)
		}
		if !strings.Contains(rep.DiffText, "rename from docs/nits/note.md") || !strings.Contains(rep.DiffText, "rename to app.go") {
			t.Fatalf("expected HEAD->worktree diff to preserve rename from docs/nits/note.md to app.go, got:\n%s", rep.DiffText)
		}
	})

	t.Run("head_to_worktree_blocked_rename_with_staged_target", func(t *testing.T) {
		t.Parallel()
		home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
			cfg.Git.BlockedStagedGlobs = []string{".env"}
		})
		writeFile(t, filepath.Join(repo, ".env"), envContent)
		initGitMainAndBranch(t, repo, "init", "feat/blocked-wt-rename")

		// Copy .env to config.py, stage config.py, and remove .env in worktree (no other changes).
		writeFile(t, filepath.Join(repo, "config.py"), envContent)
		runGitTest(t, repo, "add", "config.py")
		if err := os.Remove(filepath.Join(repo, ".env")); err != nil {
			t.Fatalf("remove .env: %v", err)
		}

		rep := runPreCommitSweep(t, repo, home, "blocked_wt_rename_staged_target")
		for _, cf := range rep.ReviewableFiles {
			if cf.Path == "config.py" || cf.Path == ".env" {
				t.Fatalf("unexpected blocked rename endpoint in ReviewableFiles: %+v", rep.ReviewableFiles)
			}
		}
		if strings.Contains(rep.BundleMarkdown, secretVal) {
			t.Fatalf("bundle leaked blocked secret payload:\n%s", rep.BundleMarkdown)
		}
		if !rep.ZeroChangeExit {
			t.Fatalf("expected ZeroChangeExit=true when only blocked rename exists, got ReviewableFiles=%+v", rep.ReviewableFiles)
		}
	})

	t.Run("blocked_rename_involving_exempt_path_both_directions", func(t *testing.T) {
		t.Parallel()
		t.Run("head_to_worktree_with_staged_exempt_target", func(t *testing.T) {
			t.Parallel()
			home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
				cfg.Git.BlockedStagedGlobs = []string{".env"}
			})
			writeFile(t, filepath.Join(repo, ".env"), envContent)
			initGitMainAndBranch(t, repo, "init", "feat/blocked-exempt-wt")

			writeFile(t, filepath.Join(repo, "docs", "nits", "leak.md"), envContent)
			runGitTest(t, repo, "add", "docs/nits/leak.md")
			if err := os.Remove(filepath.Join(repo, ".env")); err != nil {
				t.Fatalf("remove .env: %v", err)
			}

			rep := runPreCommitSweep(t, repo, home, "blocked_exempt_wt")
			for _, cf := range rep.ExemptFiles {
				if cf.Path == "docs/nits/leak.md" || cf.Path == ".env" {
					t.Fatalf("unexpected blocked rename endpoint in ExemptFiles: %+v", rep.ExemptFiles)
				}
			}
			for _, cf := range rep.ReviewableFiles {
				if cf.Path == "docs/nits/leak.md" || cf.Path == ".env" {
					t.Fatalf("unexpected blocked rename endpoint in ReviewableFiles: %+v", rep.ReviewableFiles)
				}
			}
			if strings.Contains(rep.BundleMarkdown, secretVal) {
				t.Fatalf("bundle leaked blocked secret payload via exempt target:\n%s", rep.BundleMarkdown)
			}
		})

		t.Run("staged_git_mv_to_exempt_with_heavy_worktree_edit", func(t *testing.T) {
			t.Parallel()
			home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
				cfg.Git.BlockedStagedGlobs = []string{".env"}
			})
			writeFile(t, filepath.Join(repo, ".env"), envContent)
			initGitMainAndBranch(t, repo, "init", "feat/blocked-exempt-mv")

			runGitTest(t, repo, "mv", ".env", "docs/nits/leak.md")
			var heavy strings.Builder
			heavy.WriteString("API_KEY=" + secretVal + "\n")
			for i := 0; i < 40; i++ {
				fmt.Fprintf(&heavy, "EXTRA_LINE_%02d=completely_different_content_%02d\n", i, i)
			}
			writeFile(t, filepath.Join(repo, "docs", "nits", "leak.md"), heavy.String())

			rep := runPreCommitSweep(t, repo, home, "blocked_exempt_mv")
			for _, cf := range rep.ExemptFiles {
				if cf.Path == "docs/nits/leak.md" || cf.Path == ".env" {
					t.Fatalf("unexpected blocked rename endpoint in ExemptFiles: %+v", rep.ExemptFiles)
				}
			}
			for _, cf := range rep.ReviewableFiles {
				if cf.Path == "docs/nits/leak.md" || cf.Path == ".env" {
					t.Fatalf("unexpected blocked rename endpoint in ReviewableFiles: %+v", rep.ReviewableFiles)
				}
			}
			if strings.Contains(rep.BundleMarkdown, secretVal) {
				t.Fatalf("bundle leaked blocked secret payload via staged mv to exempt target:\n%s", rep.BundleMarkdown)
			}
		})
	})
}

func TestArchitectSpecContentTwoPassRedactionAndMultilineSanitization(t *testing.T) {
	t.Parallel()
	secretPrefix := "ghp_"
	secretBody := strings.Repeat("a1B2", 9) // 36 chars -> 40-char PAT
	fullSecret := secretPrefix + secretBody
	splitWithANSIAndBiDi := "Spec note\nToken: " + secretPrefix + "\x1b[31m" + secretBody + "\x1b[0m\nNext line\n"

	// 1. RedactedCopy
	sum := &ArchitectSpecSummary{
		Present: true,
		Source:  "branch-store",
		Content: splitWithANSIAndBiDi,
	}
	rc := sum.RedactedCopy()
	if strings.Contains(rc.Content, fullSecret) || strings.Contains(rc.Content, secretBody) {
		t.Fatalf("RedactedCopy leaked split secret: %q", rc.Content)
	}
	if strings.Contains(rc.Content, "\x1b") {
		t.Fatalf("RedactedCopy leaked ANSI escape sequence: %q", rc.Content)
	}
	if !strings.Contains(rc.Content, "REDACTED") {
		t.Fatalf("expected redaction marker in RedactedCopy content: %q", rc.Content)
	}
	// Verify exact parity with sanitizeArchSpecContent / sweepreceipt.ShowSpecResult.RedactedCopy().
	wantParity := prescreens.RedactSecretsInText(skills.SanitizeMultilineTerminalText(prescreens.RedactSecretsInText(splitWithANSIAndBiDi)))
	if rc.Content != wantParity {
		t.Fatalf("RedactedCopy content = %q, want %q", rc.Content, wantParity)
	}

	// 2. renderArchitectSpecSection
	rendered := strings.Join(renderArchitectSpecSection(sum), "\n")
	if strings.Contains(rendered, fullSecret) || strings.Contains(rendered, secretBody) {
		t.Fatalf("renderArchitectSpecSection leaked secret:\n%s", rendered)
	}
	if strings.Contains(rendered, "\x1b") {
		t.Fatalf("renderArchitectSpecSection leaked ANSI escape sequence:\n%s", rendered)
	}

	// 3. resolveArchitectSpecForSweep (--arch-spec flag)
	home, repo := initProjectRepo(t, t.TempDir(), nil)
	specFile := filepath.Join(t.TempDir(), "spec.md")
	writeFile(t, specFile, splitWithANSIAndBiDi)
	loadedFlag, err := resolveArchitectSpecForSweep(repo, config.ModeProject, "feat/spec-redact", home, false, SweepOptions{
		ArchSpecPath: specFile,
	})
	if err != nil {
		t.Fatalf("resolveArchitectSpecForSweep(--arch-spec): %v", err)
	}
	if loadedFlag == nil || !loadedFlag.Present {
		t.Fatalf("expected Present spec from --arch-spec")
	}
	if strings.Contains(loadedFlag.Content, fullSecret) || strings.Contains(loadedFlag.Content, secretBody) ||
		strings.Contains(loadedFlag.Content, "\x1b") {
		t.Fatalf("resolveArchitectSpecForSweep(--arch-spec) leaked secret/ANSI: %q", loadedFlag.Content)
	}

	// 4. resolveArchitectSpecForSweep (branch-store)
	cfg, err := config.Load(context.Background(), repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	validSpec := makeValidArchitectSpecMarkdown("\n" + splitWithANSIAndBiDi + "\n")
	if _, err := sweepreceipt.SaveBranchSpec(context.Background(), repo, cfg, "feat/spec-redact", validSpec, sweepreceipt.SaveSpecOptions{
		ResolveOpts: config.ResolveOptions{HomeDir: home},
		Reason:      "test redaction",
	}); err != nil {
		t.Fatalf("SaveBranchSpec: %v", err)
	}
	loadedStore, err := resolveArchitectSpecForSweep(repo, config.ModeProject, "feat/spec-redact", home, false, SweepOptions{})
	if err != nil {
		t.Fatalf("resolveArchitectSpecForSweep(branch-store): %v", err)
	}
	if loadedStore == nil || !loadedStore.Present {
		t.Fatalf("expected Present spec from branch-store")
	}
	if strings.Contains(loadedStore.Content, fullSecret) || strings.Contains(loadedStore.Content, secretBody) ||
		strings.Contains(loadedStore.Content, "\x1b") {
		t.Fatalf("resolveArchitectSpecForSweep(branch-store) leaked secret/ANSI: %q", loadedStore.Content)
	}
}

func TestSweepPrepErrorRenderInlineCodeAndWriteBundleSafelyRedaction(t *testing.T) {
	t.Parallel()
	secretPrefix := "ghp_"
	secretBody := strings.Repeat("c3D4", 9) // 36 chars -> 40-char PAT
	fullSecret := secretPrefix + secretBody
	withCtrl := fullSecret + "\x07"

	// 1. SweepPrepError.Error() (including nil receiver)
	var nilErr *SweepPrepError
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil SweepPrepError.Error() = %q, want empty", got)
	}
	secErr := &SweepPrepError{Msg: "failed with token " + fullSecret}
	if got := secErr.Error(); strings.Contains(got, fullSecret) || strings.Contains(got, secretBody) {
		t.Fatalf("SweepPrepError.Error() leaked secret: %q", got)
	}

	// 2. writeBundleSafely error redaction
	repo := t.TempDir()
	_, err := writeBundleSafely(filepath.Join(repo, fullSecret)+"/", repo, "# bundle\n", nil, "")
	if err == nil {
		t.Fatalf("expected writeBundleSafely to fail on trailing slash")
	}
	if strings.Contains(err.Error(), fullSecret) || strings.Contains(err.Error(), secretBody) {
		t.Fatalf("writeBundleSafely error leaked secret: %q", err.Error())
	}

	// 3. renderInlineCode two-pass redaction + control char escaping
	code := renderInlineCode(withCtrl)
	if strings.Contains(code, fullSecret) || strings.Contains(code, secretBody) || strings.ContainsRune(code, '\x07') {
		t.Fatalf("renderInlineCode leaked secret or control char: %q", code)
	}
	if !strings.Contains(code, "REDACTED") {
		t.Fatalf("expected redaction marker in renderInlineCode: %q", code)
	}

	// 4. renderSimplifyScopeBundle inherits redaction for Branch, HeadSHA, and ScannedFiles
	out := renderSimplifyScopeBundle(simplifyScopeRenderInput{
		Mode:    "project",
		Branch:  "feat/" + withCtrl,
		HeadSHA: "abc-" + fullSecret,
		SimplifyReport: &simplify.SimplifyReport{
			ScannedFiles: []string{"pkg/" + fullSecret + ".go"},
		},
	})
	if strings.Contains(out, fullSecret) || strings.Contains(out, secretBody) || strings.ContainsRune(out, '\x07') {
		t.Fatalf("renderSimplifyScopeBundle leaked secret or control char:\n%s", out)
	}
}

func TestPrepareSweepBranchProtectedApprovalAndStandardZeroHalt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Branch-scoped protected approval propagates through PrepareSweep & PreCommit under enforce.
	home, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.Bar.ProtectedFiles = []string{"LOCKED.txt"}
		cfg.Bar.ProtectedFilesMode = "enforce"
	})
	runGitTest(t, repo, "checkout", "main")
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "initial\n")
	runGitTest(t, repo, "add", "LOCKED.txt")
	runGitTest(t, repo, "commit", "-m", "add locked file on main")
	runGitTest(t, repo, "checkout", "feat/work")
	runGitTest(t, repo, "rebase", "main")
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "approved change\n")
	runGitTest(t, repo, "add", "LOCKED.txt")
	runGitTest(t, repo, "commit", "-m", "edit locked file")

	// Unapproved fails under enforce.
	repUnapproved, err := PrepareSweep(ctx, repo, SweepOptions{HomeDir: home, DiskUsageFn: ampleDisk, IncludeSkills: Bool(false)})
	if err != nil {
		t.Fatalf("PrepareSweep(unapproved): %v", err)
	}
	if repUnapproved.OK {
		t.Fatalf("expected OK=false without branch approval")
	}
	pfUn, _ := findCheck(repUnapproved.Checks, "protected_files")
	if pfUn.Status != checks.StatusFail {
		t.Fatalf("expected protected_files FAIL without branch approval, got %+v", pfUn)
	}

	// Grant branch-scoped protected-file approval.
	res, err := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionProtectedFile,
		Reason:  "owner approved branch edit",
		HomeDir: home,
	})
	if err != nil {
		t.Fatalf("GrantAllowOnce: %v", err)
	}
	if !res.BranchScoped || res.Branch != "feat/work" {
		t.Fatalf("expected branch-scoped approval on feat/work, got %+v", res)
	}

	// PrepareSweep passes with StatusPass citing branch + reason.
	repApproved, err := PrepareSweep(ctx, repo, SweepOptions{HomeDir: home, DiskUsageFn: ampleDisk, IncludeSkills: Bool(false)})
	if err != nil {
		t.Fatalf("PrepareSweep(approved): %v", err)
	}
	if !repApproved.OK {
		t.Fatalf("expected OK=true with branch approval, checks=%+v", repApproved.Checks)
	}
	pfApp, _ := findCheck(repApproved.Checks, "protected_files")
	if pfApp.Status != checks.StatusPass || !strings.Contains(pfApp.Detail, "feat/work") {
		t.Fatalf("expected protected_files PASS citing feat/work, got %+v", pfApp)
	}

	// PreCommit also honors the same non-burning branch-scoped approval.
	writeFile(t, filepath.Join(repo, "LOCKED.txt"), "approved change 2\n")
	runGitTest(t, repo, "add", "LOCKED.txt")
	repPre, err := PrepareSweep(ctx, repo, SweepOptions{PreCommit: true, HomeDir: home, DiskUsageFn: ampleDisk, IncludeSkills: Bool(false)})
	if err != nil {
		t.Fatalf("PrepareSweep(pre-commit approved): %v", err)
	}
	pfPre, _ := findCheck(repPre.Checks, "protected_files")
	if pfPre.Status != checks.StatusPass {
		t.Fatalf("expected pre-commit protected_files PASS with branch approval, got %+v", pfPre)
	}

	// 2. Standard profile defaults are zero-halt (non_convergence_mode=advisory, coordinator_ack_pause=off).
	stdHome, stdRepo := initProjectRepo(t, t.TempDir(), nil)
	writeFile(t, filepath.Join(stdRepo, "src", "app.py"), "def greet() -> str:\n    return 'round2'\n")
	writeFile(t, filepath.Join(stdRepo, "docs", "findings.md"), strings.Join([]string{
		"# Findings",
		"",
		"## Active Branch Findings",
		"| ID | Triage | Bar | Status | Summary |",
		"|---|---|---|---|---|",
		"| R1-F1 | Kept | Bug | Closed | First bug in src/app.py:2 |",
		"| R2-F1 | Kept | Bug | Open | Second-round regression in src/app.py:2 |",
		"",
	}, "\n"))
	runGitTest(t, stdRepo, "add", "-A")
	runGitTest(t, stdRepo, "commit", "-m", "standard non-convergence")

	repStd, err := PrepareSweep(ctx, stdRepo, SweepOptions{HomeDir: stdHome, DiskUsageFn: ampleDisk, IncludeSkills: Bool(false)})
	if err != nil {
		t.Fatalf("PrepareSweep(standard): %v", err)
	}
	if !repStd.OK {
		t.Fatalf("expected OK=true under standard zero-halt default, checks=%+v", repStd.Checks)
	}
	ncStd, ok := findCheck(repStd.Checks, "non_convergence")
	if !ok || ncStd.Status != checks.StatusWarn {
		t.Fatalf("expected non_convergence WARN under standard zero-halt default, got (%+v, ok=%v)", ncStd, ok)
	}
}

func TestInitProjectRepoMutCfgNoStaleHarnessFiles(t *testing.T) {
	t.Parallel()
	_, repo := initProjectRepo(t, t.TempDir(), func(cfg *config.Config) {
		cfg.Harnesses = []string{"claude"}
	})
	if _, err := os.Stat(filepath.Join(repo, "CLAUDE.md")); err != nil {
		t.Errorf("expected CLAUDE.md to exist in repo: %v", err)
	}
	for _, forbid := range []string{"AGENTS.md", ".github/copilot-instructions.md", "GEMINI.md"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(forbid))); !os.IsNotExist(err) {
			t.Errorf("expected stale default harness file %s to be absent, got err=%v", forbid, err)
		}
	}
	tree := runGitTest(t, repo, "ls-tree", "-r", "--name-only", "main")
	for _, forbid := range []string{"AGENTS.md", ".github/copilot-instructions.md", "GEMINI.md"} {
		if strings.Contains(tree, forbid) {
			t.Errorf("expected %s absent from main git tree, got:\n%s", forbid, tree)
		}
	}
}

// Serial because it mutates GIT_DIR and GIT_WORK_TREE via t.Setenv.
func TestPreparePreCommitUnbornGitDirEnvOverrideEnv(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	extGitDir := filepath.Join(tmp, "ext-gitdir")
	testutil.CloneGitRepo(t, repo, "main")

	// Prepare an external unborn gitdir pointing to feat/external-gitdir while <repo>/.git/HEAD stays on main.
	extWrap := filepath.Join(tmp, "ext-wrap")
	testutil.CloneGitRepo(t, extWrap, "feat/external-gitdir")
	if err := os.Rename(filepath.Join(extWrap, ".git"), extGitDir); err != nil {
		t.Fatalf("rename external .git dir: %v", err)
	}

	t.Setenv("GIT_DIR", extGitDir)
	t.Setenv("GIT_WORK_TREE", repo)

	st, err := resolvePreCommitGitState(context.Background(), repo, ".", "", false, "main", false)
	if err != nil {
		t.Fatalf("resolvePreCommitGitState: %v", err)
	}
	if st.branch != "feat/external-gitdir" {
		t.Fatalf("resolvePreCommitGitState branch = %q, want %q", st.branch, "feat/external-gitdir")
	}
	if st.hasHead {
		t.Fatalf("expected unborn external GIT_DIR to report hasHead=false, got headSHA=%q", st.headSHA)
	}
}

func TestSweepPrepEnvPropagationAcrossSubflows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	envHome := filepath.Join(tmp, "sweepprep-env-home-sentinel")
	xdgCfg := filepath.Join(envHome, ".config")
	localData := filepath.Join(envHome, ".local")
	xdgCache := filepath.Join(envHome, ".cache")
	xdgState := filepath.Join(envHome, ".local", "state")
	for _, d := range []string{xdgCfg, localData, xdgCache, xdgState} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{
		"HOME":                   envHome,
		"USERPROFILE":            envHome,
		"XDG_CONFIG_HOME":        xdgCfg,
		"APPDATA":                xdgCfg,
		"LOCALAPPDATA":           localData,
		"XDG_CACHE_HOME":         xdgCache,
		"XDG_STATE_HOME":         xdgState,
		"MALDREK_HARNESS":        "codex",
		"MALDREK_CONTEXT_TOKENS": "120000",
	}

	repo := filepath.Join(tmp, "repo")
	testutil.CloneGitRepo(t, repo, "main")
	light := "light"
	single := "single-agent"
	f := false
	zero := 0.0
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:                 &light,
		OrchestrationMode:       &single,
		RequireSpecialistSkills: &f,
		RequireTestsDocParity:   &f,
		MinFreeDiskGB:           &zero,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "a.go"), []byte("package pkg\nfunc A() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "initial")
	testutil.SetBranchPureFS(t, repo, "feat/env-prop")
	if err := os.WriteFile(filepath.Join(repo, "pkg", "a.go"), []byte("package pkg\nfunc A() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "update a")

	// Write a custom spec and custom rubric under envHome referenced via "~/" paths.
	specFile := filepath.Join(envHome, "branch-spec.md")
	if err := os.WriteFile(specFile, []byte("# Branch Spec\n\nHermetic env propagation.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rubricFile := filepath.Join(envHome, "audit-rubric.md")
	if err := os.WriteFile(rubricFile, []byte("# Env Rubric\n\nVerify env propagation.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. PrepareSweep with Freeze, MALDREK_HARNESS, tilde OutPath, and tilde ArchSpecPath.
	diffOut := "~/diff-bundle.md"
	base := "main"
	diffReport, err := PrepareSweep(ctx, repo, SweepOptions{
		BaseRef:      &base,
		OutPath:      &diffOut,
		Freeze:       true,
		ArchSpecPath: "~/branch-spec.md",
		Env:          env,
		DiskUsageFn:  ampleDisk,
	})
	if err != nil {
		t.Fatalf("PrepareSweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(envHome, "diff-bundle.md")); err != nil {
		t.Fatalf("expected diff-bundle.md under envHome: %v", err)
	}
	if diffReport.ArchitectSpec == nil || !strings.Contains(diffReport.ArchitectSpec.Path, envHome) {
		t.Errorf("expected architect spec resolved under envHome, got %+v", diffReport.ArchitectSpec)
	}
	if freeze, ferr := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{Env: env}); ferr != nil || freeze == nil || !freeze.Active {
		t.Fatalf("expected active freeze under env, got freeze=%+v err=%v", freeze, ferr)
	}
	if _, err := sweepreceipt.ReleaseFreeze(ctx, repo, sweepreceipt.FreezeOptions{Env: env}); err != nil {
		t.Fatalf("ReleaseFreeze: %v", err)
	}

	// 2. PrepareBaselineSweep with tilde OutPath and Env.
	baseOut := "~/baseline-bundle.md"
	if _, err := PrepareBaselineSweep(ctx, repo, BaselineOptions{
		OutPath:     &baseOut,
		SkipChecks:  true,
		Env:         env,
		DiskUsageFn: ampleDisk,
	}); err != nil {
		t.Fatalf("PrepareBaselineSweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(envHome, "baseline-bundle.md")); err != nil {
		t.Fatalf("expected baseline-bundle.md under envHome: %v", err)
	}

	// 3. prepareSimplifyScopeSweep with tilde OutPath and Env.
	simpOut := "~/simplify-bundle.md"
	if _, err := prepareSimplifyScopeSweep(ctx, repo, SweepOptions{
		OutPath:     &simpOut,
		SkipChecks:  true,
		Simplify:    true,
		ScopePaths:  []string{"pkg/a.go"},
		Env:         env,
		DiskUsageFn: ampleDisk,
	}); err != nil {
		t.Fatalf("prepareSimplifyScopeSweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(envHome, "simplify-bundle.md")); err != nil {
		t.Fatalf("expected simplify-bundle.md under envHome: %v", err)
	}

	// 4. preparePreCommitSweep with tilde OutPath and Env (dirty working tree edit).
	if err := os.WriteFile(filepath.Join(repo, "pkg", "a.go"), []byte("package pkg\nfunc A() int { return 3 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pcOut := "~/precommit-bundle.md"
	if _, err := preparePreCommitSweep(ctx, repo, SweepOptions{
		BaseRef:     &base,
		OutPath:     &pcOut,
		SkipChecks:  true,
		PreCommit:   true,
		Env:         env,
		DiskUsageFn: ampleDisk,
	}); err != nil {
		t.Fatalf("preparePreCommitSweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(envHome, "precommit-bundle.md")); err != nil {
		t.Fatalf("expected precommit-bundle.md under envHome: %v", err)
	}

	// 5. PrepareAudit with tilde Rubric, tilde OutPath, and MALDREK_CONTEXT_TOKENS from Env.
	auditRes, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    repo,
		Rubric:      "~/audit-rubric.md",
		BaseRef:     "main",
		OutPath:     "~/audit-bundle.md",
		ResolveOpts: config.ResolveOptions{Env: env},
	})
	if err != nil {
		t.Fatalf("PrepareAudit: %v", err)
	}
	if auditRes.SessionPath != "" && !strings.HasPrefix(auditRes.SessionPath, envHome) {
		t.Errorf("PrepareAudit SessionPath = %q, want prefix %q", auditRes.SessionPath, envHome)
	}
	if gotTokens, _, tokErr := ResolveEffectiveContextTokens(nil, SweepOptions{Env: env}); tokErr != nil || gotTokens != 120000 {
		t.Errorf("ResolveEffectiveContextTokens(env) = (%d, %v), want (120000, nil)", gotTokens, tokErr)
	}
	auditBytes, err := os.ReadFile(filepath.Join(envHome, "audit-bundle.md"))
	if err != nil {
		t.Fatalf("expected audit-bundle.md under envHome: %v", err)
	}
	if !strings.Contains(string(auditBytes), "Env Rubric") {
		t.Errorf("expected custom rubric text in audit-bundle.md:\n%s", string(auditBytes))
	}
}

func TestSweepPrepTildeRepoRootAndOptionsHonorInjectedEnv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tmp := t.TempDir()
	envHome := filepath.Join(tmp, "sweepprep-tilde-home-sentinel")
	repo := filepath.Join(envHome, "repo")
	altHome := filepath.Join(envHome, "home")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(altHome, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedEnvHome, err := filepath.EvalSymlinks(envHome)
	if err != nil {
		resolvedEnvHome = envHome
	}
	env := map[string]string{
		"HOME":            resolvedEnvHome,
		"USERPROFILE":     resolvedEnvHome,
		"XDG_CONFIG_HOME": filepath.Join(resolvedEnvHome, ".config"),
		"APPDATA":         filepath.Join(resolvedEnvHome, ".config"),
		"LOCALAPPDATA":    filepath.Join(resolvedEnvHome, ".local"),
		"XDG_CACHE_HOME":  filepath.Join(resolvedEnvHome, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(resolvedEnvHome, ".local", "state"),
	}

	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Bar.RequireTestsDocParity = false
	cfg.Hygiene.MinFreeDiskGB = 0
	cfg.Git.DefaultBranch = "main"
	testutil.CloneGitRepo(t, repo, "main")
	if _, err := config.WriteConfig(repo, cfg, false); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "pkg", "a.go"), "package pkg\nfunc A() int { return 1 }\n")
	runGitTest(t, repo, "add", "-A")
	runGitTest(t, repo, "commit", "-m", "initial")
	testutil.SetBranchPureFS(t, repo, "feat/sp-tilde-env")
	writeFile(t, filepath.Join(repo, "pkg", "a.go"), "package pkg\nfunc A() int { return 2 }\n")
	runGitTest(t, repo, "add", "pkg/a.go")
	runGitTest(t, repo, "commit", "-m", "update a")
	writeFile(t, filepath.Join(resolvedEnvHome, "audit-rubric.md"), "# Env Rubric\n")

	base := "main"
	emptyEnv := map[string]string{}

	// 1. PrepareSweep with ~/repo, HomeDir: "~/home", OutPath: "~/sweep.md".
	sweepOut := "~/sweep.md"
	if _, err := PrepareSweep(ctx, "~/repo", SweepOptions{
		BaseRef:       &base,
		HomeDir:       "~/home",
		OutPath:       &sweepOut,
		SkipChecks:    true,
		IncludeSkills: Bool(false),
		Env:           env,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err != nil {
		t.Fatalf("PrepareSweep(~/repo, env) error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(resolvedEnvHome, "sweep.md")); err != nil {
		t.Fatalf("expected sweep.md under envHome: %v", err)
	}
	if _, err := PrepareSweep(ctx, "~/repo", SweepOptions{
		BaseRef:       &base,
		HomeDir:       "~/home",
		OutPath:       &sweepOut,
		SkipChecks:    true,
		IncludeSkills: Bool(false),
		Env:           emptyEnv,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err == nil {
		t.Fatal("expected PrepareSweep to fail closed on empty explicit Env")
	}

	// 2. PrepareBaselineSweep with ~/repo, HomeDir: "~/home", OutPath: "~/baseline.md".
	baseOut := "~/baseline.md"
	if _, err := PrepareBaselineSweep(ctx, "~/repo", BaselineOptions{
		HomeDir:       "~/home",
		OutPath:       &baseOut,
		SkipChecks:    true,
		IncludeSkills: Bool(false),
		Env:           env,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err != nil {
		t.Fatalf("PrepareBaselineSweep(~/repo, env) error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(resolvedEnvHome, "baseline.md")); err != nil {
		t.Fatalf("expected baseline.md under envHome: %v", err)
	}
	if _, err := PrepareBaselineSweep(ctx, "~/repo", BaselineOptions{
		HomeDir:       "~/home",
		OutPath:       &baseOut,
		SkipChecks:    true,
		IncludeSkills: Bool(false),
		Env:           emptyEnv,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err == nil {
		t.Fatal("expected PrepareBaselineSweep to fail closed on empty explicit Env")
	}

	// 3. prepareSimplifyScopeSweep with ~/repo, HomeDir: "~/home", OutPath: "~/simplify.md".
	simpOut := "~/simplify.md"
	if _, err := prepareSimplifyScopeSweep(ctx, "~/repo", SweepOptions{
		HomeDir:       "~/home",
		OutPath:       &simpOut,
		SkipChecks:    true,
		Simplify:      true,
		ScopePaths:    []string{"pkg/a.go"},
		IncludeSkills: Bool(false),
		Env:           env,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err != nil {
		t.Fatalf("prepareSimplifyScopeSweep(~/repo, env) error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(resolvedEnvHome, "simplify.md")); err != nil {
		t.Fatalf("expected simplify.md under envHome: %v", err)
	}
	if _, err := prepareSimplifyScopeSweep(ctx, "~/repo", SweepOptions{
		HomeDir:       "~/home",
		OutPath:       &simpOut,
		SkipChecks:    true,
		Simplify:      true,
		ScopePaths:    []string{"pkg/a.go"},
		IncludeSkills: Bool(false),
		Env:           emptyEnv,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err == nil {
		t.Fatal("expected prepareSimplifyScopeSweep to fail closed on empty explicit Env")
	}

	// 4. preparePreCommitSweep with ~/repo, HomeDir: "~/home", OutPath: "~/precommit.md".
	writeFile(t, filepath.Join(repo, "pkg", "a.go"), "package pkg\nfunc A() int { return 3 }\n")
	pcOut := "~/precommit.md"
	if _, err := preparePreCommitSweep(ctx, "~/repo", SweepOptions{
		BaseRef:       &base,
		HomeDir:       "~/home",
		OutPath:       &pcOut,
		SkipChecks:    true,
		PreCommit:     true,
		IncludeSkills: Bool(false),
		Env:           env,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err != nil {
		t.Fatalf("preparePreCommitSweep(~/repo, env) error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(resolvedEnvHome, "precommit.md")); err != nil {
		t.Fatalf("expected precommit.md under envHome: %v", err)
	}
	if _, err := preparePreCommitSweep(ctx, "~/repo", SweepOptions{
		BaseRef:       &base,
		HomeDir:       "~/home",
		OutPath:       &pcOut,
		SkipChecks:    true,
		PreCommit:     true,
		IncludeSkills: Bool(false),
		Env:           emptyEnv,
		Platform:      "linux",
		DiskUsageFn:   ampleDisk,
	}); err == nil {
		t.Fatal("expected preparePreCommitSweep to fail closed on empty explicit Env")
	}

	// 5. PrepareAudit with ~/repo, HomeDir: "~/home", Rubric: "~/audit-rubric.md", OutPath: "~/audit.md".
	if _, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    "~/repo",
		Rubric:      "~/audit-rubric.md",
		BaseRef:     "main",
		OutPath:     "~/audit.md",
		ResolveOpts: config.ResolveOptions{HomeDir: "~/home", Env: env, Platform: "linux"},
	}); err != nil {
		t.Fatalf("PrepareAudit(~/repo, env) error: %v", err)
	}
	auditBytes, err := os.ReadFile(filepath.Join(resolvedEnvHome, "audit.md"))
	if err != nil {
		t.Fatalf("expected audit.md under envHome: %v", err)
	}
	if !strings.Contains(string(auditBytes), "Env Rubric") {
		t.Errorf("expected custom rubric in audit.md:\n%s", string(auditBytes))
	}
	if _, err := PrepareAudit(ctx, AuditPrepOptions{
		RepoRoot:    "~/repo",
		Rubric:      "~/audit-rubric.md",
		BaseRef:     "main",
		OutPath:     "~/audit.md",
		ResolveOpts: config.ResolveOptions{HomeDir: "~/home", Env: emptyEnv, Platform: "linux"},
	}); err == nil {
		t.Fatal("expected PrepareAudit to fail closed on empty explicit Env")
	}
}
