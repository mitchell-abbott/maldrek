package hygiene

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func mustWriteFile(t *testing.T, path string, data []byte, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
	}
}

func assertExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Lstat(path)
	got := err == nil
	if got != want {
		t.Errorf("exists(%s) = %v, want %v (err=%v)", path, got, want, err)
	}
}

func newTestRepo(t *testing.T) (repo, home, stateDir, cacheDir string, cfg *config.Config, opts CleanOptions) {
	t.Helper()
	repo = t.TempDir()
	home = t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")

	realRepo, err := filepath.EvalSymlinks(repo)
	if err == nil && realRepo != "" {
		repo = realRepo
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err == nil && realHome != "" {
		home = realHome
	}

	mustWriteFile(t, filepath.Join(repo, ".maldrek.toml"), []byte("[maldrek]\nprofile = \"standard\"\n[maldrek.git]\ndefault_branch = \"main\"\n[maldrek.hygiene]\nreceipt_ttl_days = 14\n"), time.Time{})
	testutil.CommitFile(t, repo, ".maldrek.toml", "[maldrek]\nprofile = \"standard\"\n[maldrek.git]\ndefault_branch = \"main\"\n[maldrek.hygiene]\nreceipt_ttl_days = 14\n", "add config")

	env := map[string]string{
		"HOME":            home,
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
	}
	cfg, err = config.Load(context.Background(), repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	stateDir, err = config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	cacheDir, _, err = skills.ResolveTailoredStoreDir(skills.TailorStoreOptions{
		RepoRoot:        repo,
		Config:          cfg,
		StorageOverride: string(skills.TailoredStorageCache),
		HomeDir:         home,
		Env:             env,
	})
	if err != nil {
		t.Fatalf("ResolveTailoredStoreDir: %v", err)
	}

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	opts = CleanOptions{
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return fixedNow },
	}
	return repo, home, stateDir, cacheDir, cfg, opts
}

func TestCleanStateBranchAndWorktreeProtection(t *testing.T) {
	repo, _, stateDir, _, _, opts := newTestRepo(t)
	now := opts.Now()

	// Create merged branch, active unmerged branch, and linked worktree branch.
	testutil.RunGit(t, repo, "checkout", "-b", "feat/merged")
	testutil.CommitFile(t, repo, "merged.txt", "ok\n", "merged commit")
	testutil.RunGit(t, repo, "checkout", "main")
	testutil.RunGit(t, repo, "merge", "--no-ff", "feat/merged", "-m", "merge feat/merged")

	wtDir := filepath.Join(t.TempDir(), "wt-active")
	testutil.RunGit(t, repo, "worktree", "add", "-b", "feat/worktree", wtDir, "main")
	t.Cleanup(func() {
		_, _ = os.Stat(wtDir)
		testutil.RunGit(t, repo, "worktree", "remove", "--force", wtDir)
	})

	testutil.RunGit(t, repo, "checkout", "-b", "feat/current")
	testutil.CommitFile(t, repo, "cur.txt", "wip\n", "wip")

	// Seed specs, workflow, and compaction entries.
	specsDir := filepath.Join(stateDir, "specs")
	mustWriteFile(t, filepath.Join(specsDir, "deleted.json"), []byte(`{"branch":"feat/deleted"}`), now)
	mustWriteFile(t, filepath.Join(specsDir, "deleted.md"), []byte("# deleted spec\n"), now)
	mustWriteFile(t, filepath.Join(specsDir, "merged.json"), []byte(`{"branch":"feat/merged"}`), now)
	mustWriteFile(t, filepath.Join(specsDir, "merged.md"), []byte("# merged spec\n"), now)
	mustWriteFile(t, filepath.Join(specsDir, "current.json"), []byte(`{"branch":"feat/current"}`), now)
	mustWriteFile(t, filepath.Join(specsDir, "main.json"), []byte(`{"branch":"main"}`), now)
	mustWriteFile(t, filepath.Join(specsDir, "wt.json"), []byte(`{"branch":"feat/worktree"}`), now)
	mustWriteFile(t, filepath.Join(specsDir, "corrupt.json"), []byte(`{not json`), now)

	wfDir := filepath.Join(stateDir, "workflow")
	protectedHash := strings.Repeat("a", 64)
	taskProtectedHash := strings.Repeat("b", 64)
	mustWriteFile(t, filepath.Join(wfDir, "deleted.json"), []byte(`{"branch":"feat/deleted"}`), now)
	mustWriteFile(t, filepath.Join(wfDir, "current.json"), []byte(fmt.Sprintf(`{"branch":"feat/current","bound_non_exempt_tree_hash":"%s","tasks":[{"bound_tree_hash":"%s"}]}`, protectedHash, taskProtectedHash)), now)

	compDir := filepath.Join(stateDir, "compaction")
	mustWriteFile(t, filepath.Join(compDir, "coordinator-deleted.json"), []byte(fmt.Sprintf(`{"branch":"feat/deleted","updated_at":"%s"}`, now.Format(time.RFC3339))), now)
	mustWriteFile(t, filepath.Join(compDir, "coordinator-deleted.md"), []byte("md"), now)
	mustWriteFile(t, filepath.Join(compDir, "coordinator-detached-abc.json"), []byte(fmt.Sprintf(`{"branch":"","updated_at":"%s"}`, now.Add(-10*24*time.Hour).Format(time.RFC3339))), now)
	mustWriteFile(t, filepath.Join(compDir, "coordinator-detached-old.json"), []byte(fmt.Sprintf(`{"branch":"","updated_at":"%s"}`, now.Add(-hooks.CompactionCoordinatorTTL-time.Hour).Format(time.RFC3339))), now)

	// Dry-run first: nothing removed on disk, counts populated.
	dryOpts := opts
	dryOpts.State = true
	dryOpts.DryRun = true
	dryRes, err := Clean(context.Background(), repo, dryOpts)
	if err != nil {
		t.Fatalf("Clean dry-run: %v", err)
	}
	if !dryRes.OK || !dryRes.DryRun || dryRes.State.Pruned == 0 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	assertExists(t, filepath.Join(specsDir, "deleted.json"), true)

	// Real clean.
	realOpts := opts
	realOpts.State = true
	res, err := Clean(context.Background(), repo, realOpts)
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if res.State.Pruned != dryRes.State.Pruned {
		t.Errorf("pruned = %d, dry-run predicted %d", res.State.Pruned, dryRes.State.Pruned)
	}

	assertExists(t, filepath.Join(specsDir, "deleted.json"), false)
	assertExists(t, filepath.Join(specsDir, "deleted.md"), false)
	assertExists(t, filepath.Join(specsDir, "merged.json"), false)
	assertExists(t, filepath.Join(specsDir, "merged.md"), false)
	assertExists(t, filepath.Join(specsDir, "current.json"), true)
	assertExists(t, filepath.Join(specsDir, "main.json"), true)
	assertExists(t, filepath.Join(specsDir, "wt.json"), true)
	assertExists(t, filepath.Join(specsDir, "corrupt.json"), true)

	assertExists(t, filepath.Join(wfDir, "deleted.json"), false)
	assertExists(t, filepath.Join(wfDir, "current.json"), true)

	assertExists(t, filepath.Join(compDir, "coordinator-deleted.json"), false)
	assertExists(t, filepath.Join(compDir, "coordinator-deleted.md"), false)
	assertExists(t, filepath.Join(compDir, "coordinator-detached-abc.json"), true)
	assertExists(t, filepath.Join(compDir, "coordinator-detached-old.json"), false)

	if len(res.State.Skipped) == 0 || len(res.Warnings) == 0 {
		t.Errorf("expected corrupt JSON warning/skip, got skipped=%v warnings=%v", res.State.Skipped, res.Warnings)
	}
}

func TestCleanCompactionTTLAndCaps(t *testing.T) {
	repo, _, stateDir, _, _, opts := newTestRepo(t)
	now := opts.Now()
	compDir := filepath.Join(stateDir, "compaction")

	// Expired subagent & followup.
	oldTime := now.Add(-hooks.CompactionDefaultTTL - time.Hour).Format(time.RFC3339)
	mustWriteFile(t, filepath.Join(compDir, "subagent-expired.json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, oldTime)), now)
	mustWriteFile(t, filepath.Join(compDir, "subagent-expired.md"), []byte("old"), now)
	mustWriteFile(t, filepath.Join(compDir, "followup-expired.json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, oldTime)), now)

	// Exceed MaxCompactionSubagentEntries by 3.
	for i := 0; i < hooks.MaxCompactionSubagentEntries+3; i++ {
		ts := now.Add(-time.Duration(hooks.MaxCompactionSubagentEntries+3-i) * time.Minute).Format(time.RFC3339)
		base := fmt.Sprintf("subagent-%03d", i)
		mustWriteFile(t, filepath.Join(compDir, base+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, ts)), now)
		mustWriteFile(t, filepath.Join(compDir, base+".md"), []byte("md"), now)
	}

	opts.State = true
	res, err := Clean(context.Background(), repo, opts)
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected OK")
	}

	assertExists(t, filepath.Join(compDir, "subagent-expired.json"), false)
	assertExists(t, filepath.Join(compDir, "subagent-expired.md"), false)
	assertExists(t, filepath.Join(compDir, "followup-expired.json"), false)
	assertExists(t, filepath.Join(compDir, "subagent-000.json"), false)
	assertExists(t, filepath.Join(compDir, "subagent-002.json"), false)
	assertExists(t, filepath.Join(compDir, "subagent-003.json"), true)
	assertExists(t, filepath.Join(compDir, fmt.Sprintf("subagent-%03d.json", hooks.MaxCompactionSubagentEntries+2)), true)
}

func TestCleanSweepsReceiptsLocksAndActiveFreeze(t *testing.T) {
	repo, _, stateDir, _, cfg, opts := newTestRepo(t)
	now := opts.Now()
	sweepsDir := filepath.Join(stateDir, "sweeps")
	wfDir := filepath.Join(stateDir, "workflow")

	wfProtectedHash := strings.Repeat("1", 64)
	oldUnprotectedHash := strings.Repeat("2", 64)
	freshHash := strings.Repeat("3", 64)

	mustWriteFile(t, filepath.Join(wfDir, "main.json"), []byte(fmt.Sprintf(`{"branch":"main","bound_non_exempt_tree_hash":"%s"}`, wfProtectedHash)), now)

	oldTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339)
	freshTS := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)
	mustWriteFile(t, filepath.Join(sweepsDir, wfProtectedHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, oldTS)), now)
	mustWriteFile(t, filepath.Join(sweepsDir, oldUnprotectedHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, oldTS)), now)
	mustWriteFile(t, filepath.Join(sweepsDir, freshHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, freshTS)), now)

	mustWriteFile(t, filepath.Join(sweepsDir, "spawn_log.json"), []byte(`[]`), now)
	mustWriteFile(t, filepath.Join(sweepsDir, "allow_once.json"), []byte(fmt.Sprintf(`{"expires_at":"%s"}`, now.Add(5*time.Minute).Format(time.RFC3339))), now)
	mustWriteFile(t, filepath.Join(sweepsDir, "allow_once.lock"), []byte("lock"), now.Add(-sweepreceipt.AllowOnceLockStaleAge-time.Second))
	mustWriteFile(t, filepath.Join(sweepsDir, "spawn_log.lock"), []byte("lock"), now.Add(-time.Second))

	// ReceiptTTLDays == 0 disables receipt age expiry.
	zeroCfg := *cfg
	zeroCfg.Hygiene.ReceiptTTLDays = 0
	zeroOpts := opts
	zeroOpts.Config = &zeroCfg
	zeroOpts.State = true
	if _, err := Clean(context.Background(), repo, zeroOpts); err != nil {
		t.Fatalf("Clean (ttl=0): %v", err)
	}
	assertExists(t, filepath.Join(sweepsDir, oldUnprotectedHash+".json"), true)
	assertExists(t, filepath.Join(sweepsDir, "allow_once.lock"), false)
	assertExists(t, filepath.Join(sweepsDir, "spawn_log.lock"), true)

	// Re-run with TTL=14 days.
	ttlOpts := opts
	ttlOpts.State = true
	if _, err := Clean(context.Background(), repo, ttlOpts); err != nil {
		t.Fatalf("Clean (ttl=14): %v", err)
	}
	assertExists(t, filepath.Join(sweepsDir, oldUnprotectedHash+".json"), false)
	assertExists(t, filepath.Join(sweepsDir, wfProtectedHash+".json"), true)
	assertExists(t, filepath.Join(sweepsDir, freshHash+".json"), true)
	assertExists(t, filepath.Join(sweepsDir, "spawn_log.json"), true)
	assertExists(t, filepath.Join(sweepsDir, "allow_once.json"), true)

	// Active freeze skips state cleanup entirely.
	mustWriteFile(t, filepath.Join(sweepsDir, oldUnprotectedHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, oldTS)), now)
	freezePayload := fmt.Sprintf(`{"schema_version":%d,"repo_root":%q,"branch":"main","head_sha":"%s","non_exempt_tree_hash":"%s","frozen_at":"%s"}`,
		sweepreceipt.CurrentSchemaVersion, repo, strings.Repeat("c", 40), strings.Repeat("d", 64), now.Format(time.RFC3339))
	mustWriteFile(t, filepath.Join(sweepsDir, "active_freeze.json"), []byte(freezePayload), now)

	freezeRes, err := Clean(context.Background(), repo, ttlOpts)
	if err != nil {
		t.Fatalf("Clean (frozen): %v", err)
	}
	if !freezeRes.SkippedActiveFreeze {
		t.Errorf("expected SkippedActiveFreeze=true")
	}
	assertExists(t, filepath.Join(sweepsDir, "active_freeze.json"), true)
	assertExists(t, filepath.Join(sweepsDir, oldUnprotectedHash+".json"), true)
}

func TestCleanTempsAndValidationRejections(t *testing.T) {
	repo, home, stateDir, cacheDir, _, opts := newTestRepo(t)
	now := opts.Now()

	// Seed staging orphans (>1h removed, <1h kept) and managed temp root.
	oldTmp := filepath.Join(stateDir, "sweeps", ".maldrek-tmp-old")
	freshTmp := filepath.Join(stateDir, "sweeps", ".maldrek-tmp-fresh")
	oldStage := filepath.Join(stateDir, ".maldrek-state-stage-old")
	mustWriteFile(t, oldTmp, []byte("old-tmp"), now.Add(-2*time.Hour))
	mustWriteFile(t, freshTmp, []byte("fresh-tmp"), now.Add(-10*time.Minute))
	mustWriteFile(t, filepath.Join(oldStage, "f.txt"), []byte("stage"), now.Add(-2*time.Hour))
	if err := os.Chtimes(oldStage, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("chtimes oldStage: %v", err)
	}

	cacheBase, err := skills.ResolveTailorCacheBase(skills.TailorStoreOptions{RepoRoot: repo, HomeDir: home, Env: opts.Env})
	if err != nil {
		t.Fatalf("ResolveTailorCacheBase: %v", err)
	}
	managedTmp := filepath.Join(cacheBase, "maldrek", "tmp", filepath.Base(stateDir))
	mustWriteFile(t, filepath.Join(managedTmp, "bundle.diff"), []byte("diff data"), now)

	// Explicit untracked temp file & missing path (idempotent).
	untracked := filepath.Join(repo, "tmp-untracked.txt")
	mustWriteFile(t, untracked, []byte("temp"), now)
	missing := filepath.Join(repo, "does-not-exist.tmp")

	// Symlink temp path must be rejected before any deletion.
	realOutside := filepath.Join(t.TempDir(), "outside.txt")
	mustWriteFile(t, realOutside, []byte("keep"), now)
	symPath := filepath.Join(repo, "sym.tmp")
	if err := os.Symlink(realOutside, symPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	rejectCases := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"nul", "foo\x00bar"},
		{"fs_root", string(filepath.Separator)},
		{"home", home},
		{"repo_root", repo},
		{"dot_git", filepath.Join(repo, ".git")},
		{"dot_git_inside", filepath.Join(repo, ".git", "HEAD")},
		{"tracked_file", filepath.Join(repo, ".maldrek.toml")},
		{"symlink", symPath},
	}
	for _, tc := range rejectCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			badOpts := opts
			badOpts.TempPaths = []string{tc.path, untracked}
			if _, err := Clean(context.Background(), repo, badOpts); err == nil {
				t.Fatalf("expected error for temp path %q", tc.path)
			}
			// Fail-closed: untracked sibling must NOT have been removed.
			assertExists(t, untracked, true)
		})
	}

	// Valid explicit temp path + idempotent missing path (no auto state/cache/managed temps).
	explicitOpts := opts
	explicitOpts.TempPaths = []string{untracked, missing}
	expRes, err := Clean(context.Background(), repo, explicitOpts)
	if err != nil {
		t.Fatalf("Clean explicit temp paths: %v", err)
	}
	if !expRes.Temps.Enabled || expRes.State.Enabled || expRes.Cache.Enabled {
		t.Errorf("unexpected scopes enabled: state=%v cache=%v temps=%v", expRes.State.Enabled, expRes.Cache.Enabled, expRes.Temps.Enabled)
	}
	assertExists(t, untracked, false)
	assertExists(t, oldTmp, true)
	assertExists(t, managedTmp, true)

	// Automatic temp cleanup.
	autoOpts := opts
	autoOpts.Temps = true
	if _, err := Clean(context.Background(), repo, autoOpts); err != nil {
		t.Fatalf("Clean auto temps: %v", err)
	}
	assertExists(t, oldTmp, false)
	assertExists(t, freshTmp, true)
	assertExists(t, oldStage, false)
	assertExists(t, managedTmp, false)
	_ = cacheDir
}

func TestCleanModeExcludedAndGlobalNonGit(t *testing.T) {
	// Excluded mode: strict zero-I/O no-op.
	exRepo := t.TempDir()
	exCfg := &config.Config{Mode: config.ModeExcluded}
	exRes, err := Clean(context.Background(), exRepo, CleanOptions{Config: exCfg})
	if err != nil {
		t.Fatalf("Clean excluded: %v", err)
	}
	if !exRes.OK || exRes.Mode != config.ModeExcluded || exRes.TotalPruned != 0 {
		t.Fatalf("unexpected excluded result: %+v", exRes)
	}
	usageEx, err := InspectStateDiskUsage(context.Background(), exRepo, CleanOptions{Config: exCfg})
	if err != nil {
		t.Fatalf("InspectStateDiskUsage excluded: %v", err)
	}
	if usageEx.Mode != config.ModeExcluded || usageEx.TotalBytes != 0 {
		t.Fatalf("unexpected excluded usage: %+v", usageEx)
	}

	// Non-git Global Mode: skips branch pruning, still reaps expired compaction & stale locks.
	nonGit := t.TempDir()
	home := t.TempDir()
	env := map[string]string{
		"HOME":            home,
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
	}
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	stateDir, err := config.ExternalStateDir(nonGit, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("ExternalStateDir: %v", err)
	}
	oldSub := filepath.Join(stateDir, "compaction", "subagent-old.json")
	staleLock := filepath.Join(stateDir, "sweeps", "spawn_log.lock")
	mustWriteFile(t, oldSub, []byte(fmt.Sprintf(`{"updated_at":"%s"}`, now.Add(-hooks.CompactionDefaultTTL-time.Hour).Format(time.RFC3339))), now)
	mustWriteFile(t, staleLock, []byte("lock"), now.Add(-time.Minute))

	res, err := Clean(context.Background(), nonGit, CleanOptions{
		State:   true,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Clean non-git global: %v", err)
	}
	if res.Mode != config.ModeGlobal {
		t.Errorf("mode = %q, want %q", res.Mode, config.ModeGlobal)
	}
	assertExists(t, oldSub, false)
	assertExists(t, staleLock, false)
}

func TestInspectStateDiskUsageAndRedaction(t *testing.T) {
	repo, _, stateDir, cacheDir, _, opts := newTestRepo(t)
	now := opts.Now()

	mustWriteFile(t, filepath.Join(stateDir, "sweeps", strings.Repeat("e", 64)+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, now.Add(-30*24*time.Hour).Format(time.RFC3339))), now)
	mustWriteFile(t, filepath.Join(stateDir, "specs", "s.json"), []byte(`{"branch":"main"}`), now)
	mustWriteFile(t, filepath.Join(stateDir, "workflow", "w.json"), []byte(`{"branch":"main"}`), now)
	mustWriteFile(t, filepath.Join(stateDir, "compaction", "c.json"), []byte(`{}`), now)
	mustWriteFile(t, filepath.Join(cacheDir, "invalid-domain", "SKILL.md"), []byte("invalid skill"), now)

	report, err := InspectStateDiskUsage(context.Background(), repo, opts)
	if err != nil {
		t.Fatalf("InspectStateDiskUsage: %v", err)
	}
	if report.TotalBytes <= 0 || report.SweepsBytes <= 0 || report.SpecsBytes <= 0 || report.WorkflowBytes <= 0 || report.CompactionBytes <= 0 || report.CacheBytes <= 0 {
		t.Fatalf("expected positive byte totals: %+v", report)
	}
	if report.PrunableCount == 0 || report.PrunableBytes == 0 {
		t.Fatalf("expected prunable items > 0: %+v", report)
	}

	// Verify secret redaction in MarshalJSON.
	fakeToken := "ghp_" + "123456789012345678901234567890123456"
	secretRes := CleanResult{
		OK:       true,
		Mode:     "project",
		Warnings: []string{"token=" + fakeToken},
	}
	raw, err := json.Marshal(secretRes)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if strings.Contains(string(raw), fakeToken) {
		t.Errorf("MarshalJSON leaked secret: %s", string(raw))
	}
}
