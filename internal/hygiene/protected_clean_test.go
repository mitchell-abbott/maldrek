package hygiene

import (
	"context"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestCleanProtectedDirAndDiskUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, _, _, cfg, opts := newTestRepo(t)
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: opts.Env}

	// Create active branch and record approvals for active, default (main), and deleted branch.
	testutil.RunGit(t, repo, "checkout", "-b", "feat/active")
	activePath, _, err := sweepreceipt.GrantBranchProtectedApproval(repo, cfg.Mode, "feat/active", sweepreceipt.AllowActionProtectedFile, "active", resolveOpts, opts.Now)
	if err != nil {
		t.Fatal(err)
	}
	mainPath, _, err := sweepreceipt.GrantBranchProtectedApproval(repo, cfg.Mode, "main", sweepreceipt.AllowActionProtectedFile, "default", resolveOpts, opts.Now)
	if err != nil {
		t.Fatal(err)
	}
	deletedPath, _, err := sweepreceipt.GrantBranchProtectedApproval(repo, cfg.Mode, "feat/deleted", sweepreceipt.AllowActionProtectedFile, "deleted", resolveOpts, opts.Now)
	if err != nil {
		t.Fatal(err)
	}

	// InspectStateDiskUsage counts ProtectedBytes.
	usage, err := InspectStateDiskUsage(ctx, repo, opts)
	if err != nil {
		t.Fatalf("InspectStateDiskUsage: %v", err)
	}
	if usage.ProtectedBytes <= 0 {
		t.Errorf("expected ProtectedBytes > 0, got %d", usage.ProtectedBytes)
	}

	// Cleaning prunes deleted branch approval while keeping active and default branch approvals.
	cleanOpts := opts
	cleanOpts.State = true
	res, err := Clean(ctx, repo, cleanOpts)
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected Clean OK=true, got %+v", res)
	}
	assertExists(t, deletedPath, false)
	assertExists(t, activePath, true)
	assertExists(t, mainPath, true)
}
