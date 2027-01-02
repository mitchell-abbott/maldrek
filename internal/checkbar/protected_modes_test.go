package checkbar

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestCheckBarProtectedFilesAndBlockedNewGlobsModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	env := map[string]string{"HOME": home, "XDG_STATE_HOME": home + "/state"}

	repo := t.TempDir()
	initGitRepoTest(t, repo, "main")
	writeFileTest(t, repo, "docs/intent.md", "v1\n")
	writeFileTest(t, repo, "docs/tests.md", "# Tests\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "initial")
	testutil.SetBranchPureFS(t, repo, "feat/protected-modes")

	// Modify protected file and add a blocked new glob file.
	writeFileTest(t, repo, "docs/intent.md", "v2\n")
	writeFileTest(t, repo, "legacy/new_file.go", "package legacy\n")
	runGitTest(t, repo, "add", "docs/intent.md", "legacy/new_file.go")
	runGitTest(t, repo, "commit", "-m", "touch protected and blocked")

	writeModeConfig := func(mode string) {
		t.Helper()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Git.DefaultBranch = "main"
		cfg.Docs.Tests = "docs/tests.md"
		cfg.Bar.ProtectedFiles = []string{"docs/intent.md"}
		cfg.Bar.BlockedNewGlobs = []string{"legacy/**"}
		cfg.Bar.ProtectedFilesMode = mode
		cfg.Bar.RequireTestsDocParity = false
		cfg.Tests.CheckDocReaders = false
		if _, err := config.WriteConfig(repo, cfg, true); err != nil {
			t.Fatal(err)
		}
	}

	// 1. off -> both PASS
	writeModeConfig("off")
	offRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("off RunCheckBar: %v", err)
	}
	if !offRep.OK || findCheck(t, offRep.Checks, "protected_files").Status != checks.StatusPass || findCheck(t, offRep.Checks, "blocked_new_globs").Status != checks.StatusPass {
		t.Errorf("off mode expected OK=true and PASS/PASS, got ok=%v checks=%+v", offRep.OK, offRep.Checks)
	}

	// 2. advisory -> both WARN, ok=true
	writeModeConfig("advisory")
	advRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("advisory RunCheckBar: %v", err)
	}
	if !advRep.OK || findCheck(t, advRep.Checks, "protected_files").Status != checks.StatusWarn || findCheck(t, advRep.Checks, "blocked_new_globs").Status != checks.StatusWarn {
		t.Errorf("advisory mode expected OK=true and WARN/WARN, got ok=%v checks=%+v", advRep.OK, advRep.Checks)
	}

	// 3. enforce -> FAIL by default, WARN with AllowProtected, PASS with branch approval, FAIL on corrupt JSON
	writeModeConfig("enforce")
	enfRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("enforce RunCheckBar: %v", err)
	}
	if enfRep.OK || findCheck(t, enfRep.Checks, "protected_files").Status != checks.StatusFail || findCheck(t, enfRep.Checks, "blocked_new_globs").Status != checks.StatusFail {
		t.Errorf("enforce mode expected OK=false and FAIL/FAIL, got ok=%v checks=%+v", enfRep.OK, enfRep.Checks)
	}

	warnRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, AllowProtected: true, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("enforce allow-protected RunCheckBar: %v", err)
	}
	if !warnRep.OK || findCheck(t, warnRep.Checks, "protected_files").Status != checks.StatusWarn || findCheck(t, warnRep.Checks, "blocked_new_globs").Status != checks.StatusWarn {
		t.Errorf("enforce allow-protected expected OK=true and WARN/WARN, got ok=%v checks=%+v", warnRep.OK, warnRep.Checks)
	}

	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	approvalPath, _, err := sweepreceipt.GrantBranchProtectedApproval(
		repo, config.ModeProject, "feat/protected-modes", sweepreceipt.AllowActionProtectedFile,
		"owner approved", resolveOpts, func() time.Time { return time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC) },
	)
	if err != nil {
		t.Fatalf("GrantBranchProtectedApproval: %v", err)
	}
	appRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("enforce branch-approved RunCheckBar: %v", err)
	}
	if !appRep.OK || findCheck(t, appRep.Checks, "protected_files").Status != checks.StatusPass || findCheck(t, appRep.Checks, "blocked_new_globs").Status != checks.StatusPass {
		t.Errorf("enforce branch-approved expected OK=true and PASS/PASS, got ok=%v checks=%+v", appRep.OK, appRep.Checks)
	}

	// Corrupt approval JSON fails closed.
	if err := os.WriteFile(approvalPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptRep, err := RunCheckBar(ctx, repo, Options{HomeDir: home, Env: env, IncludePrescreens: Bool(false)})
	if err != nil {
		t.Fatalf("corrupt approval RunCheckBar: %v", err)
	}
	if corruptRep.OK || findCheck(t, corruptRep.Checks, "protected_files").Status != checks.StatusFail || findCheck(t, corruptRep.Checks, "blocked_new_globs").Status != checks.StatusFail {
		t.Errorf("corrupt approval expected OK=false and FAIL/FAIL, got ok=%v checks=%+v", corruptRep.OK, corruptRep.Checks)
	}
}
