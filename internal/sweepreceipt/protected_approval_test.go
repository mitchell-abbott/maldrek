package sweepreceipt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestBranchScopedProtectedApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")
	resolveOpts := config.ResolveOptions{HomeDir: home}
	fixedNow := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	// 1. Granting --action protected-file on a named branch writes ONLY branch approval JSON (no allow_once.json).
	gr, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionProtectedFile,
		Reason:  "owner approved intent update",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("GrantAllowOnce(protected-file): %v", err)
	}
	if !gr.BranchScoped || gr.Branch != "feat/demo" || gr.BranchApprovalPath == "" {
		t.Fatalf("expected branch-scoped approval on feat/demo, got %+v", gr)
	}
	if gr.TokenPath != "" {
		t.Errorf("protected-file on named branch must not write single-use TokenPath, got %q", gr.TokenPath)
	}

	// Non-burning across repeated reads.
	for i := 0; i < 3; i++ {
		app, found, rerr := ReadBranchProtectedApproval(repo, cfg.Mode, "feat/demo", resolveOpts)
		if rerr != nil || !found || app == nil {
			t.Fatalf("read %d failed: app=%+v found=%v err=%v", i, app, found, rerr)
		}
		if app.Branch != "feat/demo" || app.Action != AllowActionProtectedFile || app.Reason != "owner approved intent update" {
			t.Errorf("unexpected approval payload: %+v", app)
		}
	}

	// Unapproved sibling branch does not inherit approval.
	if app, found, rerr := ReadBranchProtectedApproval(repo, cfg.Mode, "feat/other", resolveOpts); rerr != nil || found || app != nil {
		t.Errorf("expected no approval for feat/other, got app=%+v found=%v err=%v", app, found, rerr)
	}

	// 2. Granting --action all on a named branch writes BOTH allow_once.json and branch approval.
	grAll, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionAll,
		Reason:  "owner approved all",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("GrantAllowOnce(all): %v", err)
	}
	if !grAll.BranchScoped || grAll.BranchApprovalPath == "" || grAll.TokenPath == "" {
		t.Fatalf("expected both BranchApprovalPath and TokenPath for action=all, got %+v", grAll)
	}

	// 3. Corrupt approval JSON fails closed.
	if err := os.WriteFile(gr.BranchApprovalPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := ReadBranchProtectedApproval(repo, cfg.Mode, "feat/demo", resolveOpts); rerr == nil {
		t.Fatal("expected error reading corrupt branch approval JSON")
	}

	// 4. Detached HEAD falls back to single-use allow_once.json.
	detRepo, detHome, detCfg := initTestRepo(t, "strict", "subagents")
	testutil.RunGit(t, detRepo, "checkout", "--detach", "HEAD")
	detGr, err := GrantAllowOnce(ctx, detRepo, AllowOnceOptions{
		Action:  AllowActionProtectedFile,
		Reason:  "detached override",
		TTL:     5 * time.Minute,
		HomeDir: detHome,
		Config:  detCfg,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("detached GrantAllowOnce: %v", err)
	}
	if detGr.BranchScoped || detGr.TokenPath == "" || detGr.BranchApprovalPath != "" {
		t.Fatalf("expected detached fallback to single-use allow_once.json, got %+v", detGr)
	}

	// 5. ValidateArchitectSpec adds protected paths to OwnerCheckinReasons only when protected_files_mode=enforce.
	specText := strings.Join([]string{
		"# Architect Spec",
		"## Component & File Map",
		"| File | Action | Notes |\n| --- | --- | --- |\n| `docs/intent.md` | Mod | Update intent |",
		"## Interface & Invariant Contracts",
		"### `docs/intent.md`\n**Before:**\n```markdown\nold\n```\n**After:**\n```markdown\nnew\n```",
		"## Statechart & Failure Modes",
		"Stateless doc update. Failure mode: missing Before/After anchor fails validation.",
		"## Sibling-Sink Inventory",
		"Single-site update: `docs/intent.md` only.",
		"## Hard-Blocker & Trust-Boundary Check",
		"- Open Decisions / Unvetted Dependencies: None",
		"## Work Slices & Test Matrix",
		"| Slice | Test |\n| --- | --- |\n| S1 | `TestBranchScopedProtectedApproval` |",
	}, "\n\n") + "\n"

	enfCfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	enfCfg.Mode = config.ModeProject
	enfCfg.Bar.ProtectedFiles = []string{"docs/intent.md"}
	enfCfg.Bar.ProtectedFilesMode = "enforce"
	advCfg := *enfCfg
	advCfg.Bar.ProtectedFilesMode = "advisory"
	offCfg := *enfCfg
	offCfg.Bar.ProtectedFilesMode = "off"

	enfRes, err := ValidateArchitectSpec(repo, enfCfg, specText, ValidateSpecOptions{})
	if err != nil {
		t.Fatalf("enforce ValidateArchitectSpec: %v", err)
	}
	if !enfRes.OK || !enfRes.OwnerCheckinRequired {
		t.Errorf("enforce expected OK=true OwnerCheckinRequired=true, got %+v", enfRes)
	}
	for _, tc := range []struct {
		name string
		cfg  *config.Config
	}{
		{"advisory", &advCfg},
		{"off", &offCfg},
	} {
		res, err := ValidateArchitectSpec(repo, tc.cfg, specText, ValidateSpecOptions{})
		if err != nil {
			t.Fatalf("%s ValidateArchitectSpec: %v", tc.name, err)
		}
		if !res.OK {
			t.Errorf("%s expected OK=true, got %+v", tc.name, res)
		}
		if res.OwnerCheckinRequired {
			t.Errorf("%s expected OwnerCheckinRequired=false, got reasons=%v", tc.name, res.OwnerCheckinReasons)
		}
	}

	// Ensure no stale file left in repo root.
	if _, err := os.Stat(filepath.Join(repo, "allow_once.json")); !os.IsNotExist(err) {
		t.Errorf("allow_once.json must never be written inside repo root")
	}
}
