package hygiene

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	t.Parallel()
	repo, _, stateDir, _, _, opts := newTestRepo(t)
	now := opts.Now()

	// Create merged branch, active unmerged branch, and linked worktree branch.
	testutil.SetBranchPureFS(t, repo, "feat/merged")
	testutil.CommitFile(t, repo, "merged.txt", "ok\n", "merged commit")
	testutil.RunGit(t, repo, "checkout", "main")
	testutil.RunGit(t, repo, "merge", "--no-ff", "feat/merged", "-m", "merge feat/merged")

	wtDir := filepath.Join(t.TempDir(), "wt-active")
	testutil.RunGit(t, repo, "worktree", "add", "-b", "feat/worktree", wtDir, "main")
	t.Cleanup(func() {
		_, _ = os.Stat(wtDir)
		testutil.RunGit(t, repo, "worktree", "remove", "--force", wtDir)
	})

	testutil.SetBranchPureFS(t, repo, "feat/current")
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

	t.Run("rolling_release_explicit_base_protected", func(t *testing.T) {
		r, _, sd, _, _, baseOpts := newTestRepo(t)
		ts := baseOpts.Now()

		testutil.SetBranchPureFS(t, r, "release/next")
		testutil.CommitFile(t, r, "release.txt", "release\n", "release base commit")
		testutil.SetBranchPureFS(t, r, "feat/merged-into-release")
		testutil.CommitFile(t, r, "mr.txt", "merged\n", "merged into release")
		testutil.RunGit(t, r, "checkout", "release/next")
		testutil.RunGit(t, r, "merge", "--no-ff", "feat/merged-into-release", "-m", "merge into release/next")
		testutil.SetBranchPureFS(t, r, "feat/current")
		testutil.CommitFile(t, r, "wip.txt", "wip\n", "wip on current")

		sdSpecs := filepath.Join(sd, "specs")
		sdWf := filepath.Join(sd, "workflow")
		sdComp := filepath.Join(sd, "compaction")
		tsStr := ts.Format(time.RFC3339)

		releaseFiles := []string{
			filepath.Join(sdSpecs, "release-next.json"),
			filepath.Join(sdSpecs, "release-next.md"),
			filepath.Join(sdWf, "release-next.json"),
			filepath.Join(sdComp, "coordinator-release-next.json"),
			filepath.Join(sdComp, "coordinator-release-next.md"),
		}
		mustWriteFile(t, releaseFiles[0], []byte(`{"branch":"release/next"}`), ts)
		mustWriteFile(t, releaseFiles[1], []byte("# release spec\n"), ts)
		mustWriteFile(t, releaseFiles[2], []byte(`{"branch":"release/next"}`), ts)
		mustWriteFile(t, releaseFiles[3], []byte(fmt.Sprintf(`{"branch":"release/next","updated_at":"%s"}`, tsStr)), ts)
		mustWriteFile(t, releaseFiles[4], []byte("md"), ts)

		mergedFiles := []string{
			filepath.Join(sdSpecs, "merged.json"),
			filepath.Join(sdSpecs, "merged.md"),
			filepath.Join(sdWf, "merged.json"),
			filepath.Join(sdComp, "coordinator-merged.json"),
			filepath.Join(sdComp, "coordinator-merged.md"),
		}
		mustWriteFile(t, mergedFiles[0], []byte(`{"branch":"feat/merged-into-release"}`), ts)
		mustWriteFile(t, mergedFiles[1], []byte("# merged spec\n"), ts)
		mustWriteFile(t, mergedFiles[2], []byte(`{"branch":"feat/merged-into-release"}`), ts)
		mustWriteFile(t, mergedFiles[3], []byte(fmt.Sprintf(`{"branch":"feat/merged-into-release","updated_at":"%s"}`, tsStr)), ts)
		mustWriteFile(t, mergedFiles[4], []byte("md"), ts)

		mustWriteFile(t, filepath.Join(sdSpecs, "current.json"), []byte(`{"branch":"feat/current"}`), ts)
		mustWriteFile(t, filepath.Join(sdSpecs, "main.json"), []byte(`{"branch":"main"}`), ts)

		baseOpts.State = true
		baseOpts.BaseRef = "release/next"
		usage, err := InspectStateDiskUsage(context.Background(), r, baseOpts)
		if err != nil {
			t.Fatalf("InspectStateDiskUsage: %v", err)
		}
		if usage.PrunableCount != 5 {
			t.Fatalf("InspectStateDiskUsage PrunableCount = %d, want 5 (warnings=%v)", usage.PrunableCount, usage.Warnings)
		}

		cleanRes, err := Clean(context.Background(), r, baseOpts)
		if err != nil {
			t.Fatalf("Clean: %v", err)
		}
		if !cleanRes.OK || cleanRes.State.Pruned != 5 {
			t.Fatalf("unexpected Clean result: OK=%v Pruned=%d removed=%v warnings=%v", cleanRes.OK, cleanRes.State.Pruned, cleanRes.State.Removed, cleanRes.Warnings)
		}
		for _, f := range releaseFiles {
			assertExists(t, f, true)
		}
		assertExists(t, filepath.Join(sdSpecs, "main.json"), true)
		assertExists(t, filepath.Join(sdSpecs, "current.json"), true)
		for _, f := range mergedFiles {
			assertExists(t, f, false)
		}
	})

	t.Run("stacked_explicit_base_protected", func(t *testing.T) {
		r, _, sd, _, _, baseOpts := newTestRepo(t)
		ts := baseOpts.Now()

		testutil.SetBranchPureFS(t, r, "feat/part-1")
		testutil.CommitFile(t, r, "p1.txt", "part1\n", "part 1 commit")
		testutil.SetBranchPureFS(t, r, "feat/merged-into-part1")
		testutil.CommitFile(t, r, "mp1.txt", "merged\n", "merged into part 1")
		testutil.RunGit(t, r, "checkout", "feat/part-1")
		testutil.RunGit(t, r, "merge", "--no-ff", "feat/merged-into-part1", "-m", "merge into feat/part-1")
		testutil.SetBranchPureFS(t, r, "feat/part-2")
		testutil.CommitFile(t, r, "p2.txt", "part2\n", "part 2 commit")

		sdSpecs := filepath.Join(sd, "specs")
		sdWf := filepath.Join(sd, "workflow")
		sdComp := filepath.Join(sd, "compaction")
		tsStr := ts.Format(time.RFC3339)

		part1Files := []string{
			filepath.Join(sdSpecs, "part1.json"),
			filepath.Join(sdWf, "part1.json"),
			filepath.Join(sdComp, "coordinator-part1.json"),
		}
		mustWriteFile(t, part1Files[0], []byte(`{"branch":"feat/part-1"}`), ts)
		mustWriteFile(t, part1Files[1], []byte(`{"branch":"feat/part-1"}`), ts)
		mustWriteFile(t, part1Files[2], []byte(fmt.Sprintf(`{"branch":"feat/part-1","updated_at":"%s"}`, tsStr)), ts)

		mergedFiles := []string{
			filepath.Join(sdSpecs, "merged.json"),
			filepath.Join(sdWf, "merged.json"),
			filepath.Join(sdComp, "coordinator-merged.json"),
		}
		mustWriteFile(t, mergedFiles[0], []byte(`{"branch":"feat/merged-into-part1"}`), ts)
		mustWriteFile(t, mergedFiles[1], []byte(`{"branch":"feat/merged-into-part1"}`), ts)
		mustWriteFile(t, mergedFiles[2], []byte(fmt.Sprintf(`{"branch":"feat/merged-into-part1","updated_at":"%s"}`, tsStr)), ts)

		baseOpts.State = true
		baseOpts.BaseRef = "feat/part-1"
		cleanRes, err := Clean(context.Background(), r, baseOpts)
		if err != nil {
			t.Fatalf("Clean: %v", err)
		}
		if !cleanRes.OK {
			t.Fatalf("expected OK, got warnings=%v", cleanRes.Warnings)
		}
		for _, f := range part1Files {
			assertExists(t, f, true)
		}
		for _, f := range mergedFiles {
			assertExists(t, f, false)
		}
	})

	t.Run("qualified_and_remote_tracking_base_and_default_branch_protected", func(t *testing.T) {
		r, _, sd, _, baseCfg, baseOpts := newTestRepo(t)
		ts := baseOpts.Now()
		tsStr := ts.Format(time.RFC3339)

		testutil.SetBranchPureFS(t, r, "release/next")
		testutil.CommitFile(t, r, "release.txt", "release\n", "release commit")
		testutil.RunGit(t, r, "update-ref", "refs/remotes/origin/release/next", "refs/heads/release/next")
		testutil.RunGit(t, r, "update-ref", "refs/remotes/upstream/release/next", "refs/heads/release/next")
		testutil.SetBranchPureFS(t, r, "feat/current")
		testutil.CommitFile(t, r, "wip.txt", "wip\n", "wip commit")

		sdSpecs := filepath.Join(sd, "specs")
		sdWf := filepath.Join(sd, "workflow")
		sdComp := filepath.Join(sd, "compaction")

		for _, baseRef := range []string{
			"refs/heads/release/next",
			"origin/release/next",
			"refs/remotes/origin/release/next",
			"refs/remotes/upstream/release/next",
			"upstream/release/next",
		} {
			relFiles := []string{
				filepath.Join(sdSpecs, "release-next.json"),
				filepath.Join(sdWf, "release-next.json"),
				filepath.Join(sdComp, "coordinator-release-next.json"),
			}
			mustWriteFile(t, relFiles[0], []byte(`{"branch":"release/next"}`), ts)
			mustWriteFile(t, relFiles[1], []byte(`{"branch":"release/next"}`), ts)
			mustWriteFile(t, relFiles[2], []byte(fmt.Sprintf(`{"branch":"release/next","updated_at":"%s"}`, tsStr)), ts)

			curOpts := baseOpts
			curOpts.State = true
			curOpts.BaseRef = baseRef
			cleanRes, err := Clean(context.Background(), r, curOpts)
			if err != nil {
				t.Fatalf("Clean(base=%s): %v", baseRef, err)
			}
			if !cleanRes.OK {
				t.Fatalf("Clean(base=%s) not OK: warnings=%v", baseRef, cleanRes.Warnings)
			}
			for _, f := range relFiles {
				assertExists(t, f, true)
			}
		}

		for _, tc := range []struct {
			defaultBranch string
			platform      string
		}{
			{defaultBranch: "refs/heads/main", platform: "linux"},
			{defaultBranch: "origin/main", platform: "linux"},
			{defaultBranch: "REFS/HEADS/main", platform: "darwin"},
			{defaultBranch: "ORIGIN/main", platform: "darwin"},
		} {
			cfgCopy := *baseCfg
			cfgCopy.Git.DefaultBranch = tc.defaultBranch
			curOpts := baseOpts
			curOpts.Config = &cfgCopy
			curOpts.State = true
			curOpts.BaseRef = "release/next"
			curOpts.Platform = tc.platform

			curStateDir, err := config.ExternalStateDir(r, config.ResolveOptions{
				HomeDir:  curOpts.HomeDir,
				Env:      curOpts.Env,
				Platform: tc.platform,
			})
			if err != nil {
				t.Fatalf("ExternalStateDir(platform=%s): %v", tc.platform, err)
			}
			curSpecs := filepath.Join(curStateDir, "specs")
			curWf := filepath.Join(curStateDir, "workflow")
			curComp := filepath.Join(curStateDir, "compaction")

			mainFiles := []string{
				filepath.Join(curSpecs, "main.json"),
				filepath.Join(curWf, "main.json"),
				filepath.Join(curComp, "coordinator-main.json"),
			}
			mustWriteFile(t, mainFiles[0], []byte(`{"branch":"main"}`), ts)
			mustWriteFile(t, mainFiles[1], []byte(`{"branch":"main"}`), ts)
			mustWriteFile(t, mainFiles[2], []byte(fmt.Sprintf(`{"branch":"main","updated_at":"%s"}`, tsStr)), ts)
			deletedSpec := filepath.Join(curSpecs, "deleted.json")
			mustWriteFile(t, deletedSpec, []byte(`{"branch":"feat/deleted"}`), ts)

			cleanRes, err := Clean(context.Background(), r, curOpts)
			if err != nil {
				t.Fatalf("Clean(default=%s, platform=%s): %v", tc.defaultBranch, tc.platform, err)
			}
			if !cleanRes.OK {
				t.Fatalf("Clean(default=%s, platform=%s) not OK: warnings=%v", tc.defaultBranch, tc.platform, cleanRes.Warnings)
			}
			for _, f := range mainFiles {
				assertExists(t, f, true)
			}
			assertExists(t, deletedSpec, false)
		}
	})
}

func TestCleanCompactionTTLAndCaps(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

	t.Run("monorepo_subproject_preserves_aged_live_head_receipt", func(t *testing.T) {
		mono := t.TempDir()
		home := t.TempDir()
		testutil.CloneGitRepo(t, mono, "main")
		if realMono, err := filepath.EvalSymlinks(mono); err == nil && realMono != "" {
			mono = realMono
		}
		if realHome, err := filepath.EvalSymlinks(home); err == nil && realHome != "" {
			home = realHome
		}

		const subTOML = "[maldrek]\nprofile = \"standard\"\n[maldrek.git]\ndefault_branch = \"main\"\n[maldrek.hygiene]\nreceipt_ttl_days = 14\n"
		testutil.CommitFile(t, mono, "services/api/.maldrek.toml", subTOML, "add api subproject config")
		testutil.SetBranchPureFS(t, mono, "feat/api-change")
		testutil.CommitFile(t, mono, "services/api/app.go", "package api\nfunc Run() int { return 1 }\n", "edit api")
		testutil.CommitFile(t, mono, "services/web/other.go", "package web\nfunc Other() int { return 2 }\n", "edit web")

		apiDir := filepath.Join(mono, "services", "api")
		env := map[string]string{
			"HOME":            home,
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
			"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		}
		subCfg, err := config.Load(context.Background(), apiDir, config.LoadOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("config.Load(apiDir): %v", err)
		}
		if subCfg.Mode != config.ModeProject {
			t.Fatalf("subCfg.Mode = %q, want %q", subCfg.Mode, config.ModeProject)
		}
		subHash, _, err := sweepreceipt.ComputeNonExemptTreeHash(context.Background(), apiDir, "main", "HEAD", subCfg)
		if err != nil {
			t.Fatalf("ComputeNonExemptTreeHash(apiDir): %v", err)
		}
		monoHash, _, err := sweepreceipt.ComputeNonExemptTreeHash(context.Background(), mono, "main", "HEAD", subCfg)
		if err != nil {
			t.Fatalf("ComputeNonExemptTreeHash(mono): %v", err)
		}
		if subHash == monoHash {
			t.Fatalf("expected sub-project hash %q to differ from monorepo root hash %q", subHash, monoHash)
		}

		subStateDir, err := config.ExternalStateDir(apiDir, config.ResolveOptions{HomeDir: home, Env: env})
		if err != nil {
			t.Fatalf("ExternalStateDir(apiDir): %v", err)
		}
		subSweepsDir := filepath.Join(subStateDir, "sweeps")
		agedTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339)
		staleHash := strings.Repeat("e", 64)
		mustWriteFile(t, filepath.Join(subSweepsDir, subHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, agedTS)), now)
		mustWriteFile(t, filepath.Join(subSweepsDir, staleHash+".json"), []byte(fmt.Sprintf(`{"updated_at":"%s"}`, agedTS)), now)

		subOpts := CleanOptions{
			HomeDir: home,
			Config:  subCfg,
			Env:     env,
			Now:     opts.Now,
			State:   true,
		}
		usage, err := InspectStateDiskUsage(context.Background(), apiDir, subOpts)
		if err != nil {
			t.Fatalf("InspectStateDiskUsage(apiDir): %v", err)
		}
		if usage.PrunableCount != 1 {
			t.Fatalf("InspectStateDiskUsage PrunableCount = %d, want 1 (warnings=%v)", usage.PrunableCount, usage.Warnings)
		}

		cleanRes, err := Clean(context.Background(), apiDir, subOpts)
		if err != nil {
			t.Fatalf("Clean(apiDir): %v", err)
		}
		if cleanRes.State.Pruned != 1 {
			t.Fatalf("Clean State.Pruned = %d, want 1 (removed=%v warnings=%v)", cleanRes.State.Pruned, cleanRes.State.Removed, cleanRes.Warnings)
		}
		assertExists(t, filepath.Join(subSweepsDir, subHash+".json"), true)
		assertExists(t, filepath.Join(subSweepsDir, staleHash+".json"), false)
	})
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

	// Commit a non-config regular file so tracked-file rejections exercise git ls-files.
	trackedFile := filepath.Join(repo, "tracked.txt")
	testutil.CommitFile(t, repo, "tracked.txt", "keep\n", "add tracked file")

	// Explicit untracked temp file & missing path (idempotent).
	untracked := filepath.Join(repo, "tmp-untracked.txt")
	mustWriteFile(t, untracked, []byte("temp"), now)
	missing := filepath.Join(repo, "does-not-exist.tmp")

	// Symlink temp path must be rejected before any deletion.
	realOutside := filepath.Join(t.TempDir(), "outside.txt")
	mustWriteFile(t, realOutside, []byte("keep"), now)
	symPath := filepath.Join(repo, "sym.tmp")
	symlinkErr := os.Symlink(realOutside, symPath)
	if symlinkErr != nil && runtime.GOOS != "windows" {
		t.Fatalf("symlink: %v", symlinkErr)
	}

	userCfgPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: opts.Env})
	if err != nil {
		t.Fatalf("UserConfigPath: %v", err)
	}
	userCfgDir := filepath.Dir(userCfgPath)
	relUserCfgDir, err := filepath.Rel(home, userCfgDir)
	if err != nil || relUserCfgDir == "." || relUserCfgDir == ".." || strings.HasPrefix(relUserCfgDir, ".."+string(filepath.Separator)) || filepath.IsAbs(relUserCfgDir) {
		t.Fatalf("expected user config dir %q to stay within home %q (rel=%q, err=%v)", userCfgDir, home, relUserCfgDir, err)
	}
	tildeUserCfgDir := "~/" + filepath.ToSlash(relUserCfgDir)

	rejectCases := []struct {
		name        string
		path        string
		errContains string
	}{
		{"empty", "", ""},
		{"nul", "foo\x00bar", ""},
		{"fs_root", string(filepath.Separator), ""},
		{"home", home, ""},
		{"home_ancestor", filepath.Dir(home), ""},
		{"tilde_home", "~", ""},
		{"tilde_user_config_dir", tildeUserCfgDir, "protected config"},
		{"repo_root", repo, ""},
		{"repo_ancestor", filepath.Dir(repo), ""},
		{"state_dir", stateDir, ""},
		{"state_dir_inside", filepath.Join(stateDir, "sweeps", "active_freeze.json"), ""},
		{"dot_git", filepath.Join(repo, ".git"), ""},
		{"dot_git_inside", filepath.Join(repo, ".git", "HEAD"), ""},
		{"tracked_file", trackedFile, "git-tracked file"},
		{"local_config", filepath.Join(repo, ".maldrek.local.toml"), ""},
		{"legacy_config", filepath.Join(repo, ".stewardkit.toml"), ""},
		{"legacy_local_config", filepath.Join(repo, ".stewardkit.local.toml"), ""},
		{"symlink", symPath, ""},
	}
	for _, tc := range rejectCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if tc.name == "symlink" && symlinkErr != nil && runtime.GOOS == "windows" {
				t.Skipf("symlink creation requires elevated privilege on Windows: %v", symlinkErr)
			}
			badOpts := opts
			badOpts.TempPaths = []string{tc.path, untracked}
			_, err := Clean(context.Background(), repo, badOpts)
			if err == nil {
				t.Fatalf("expected error for temp path %q", tc.path)
			}
			if tc.errContains != "" && !strings.Contains(err.Error(), tc.errContains) {
				t.Fatalf("error for %q = %q, want substring %q", tc.path, err.Error(), tc.errContains)
			}
			// Fail-closed: untracked sibling must NOT have been removed.
			assertExists(t, untracked, true)
		})
	}

	// K3: Windows USERPROFILE protection even when opts.HomeDir differs.
	t.Run("reject_windows_userprofile", func(t *testing.T) {
		winProfile := t.TempDir()
		winOpts := opts
		winOpts.Platform = "windows"
		winOpts.Env = map[string]string{
			"HOME":        home,
			"USERPROFILE": winProfile,
		}
		winOpts.TempPaths = []string{winProfile, untracked}
		if _, err := Clean(context.Background(), repo, winOpts); err == nil {
			t.Fatalf("expected error rejecting USERPROFILE %q", winProfile)
		}
		assertExists(t, untracked, true)
	})

	// K4: Case-insensitive .GIT and mixed-case tracked file rejection on darwin/windows.
	for _, plat := range []string{"darwin", "windows"} {
		t.Run("reject_dot_git_upper_"+plat, func(t *testing.T) {
			ciOpts := opts
			ciOpts.Platform = plat
			ciOpts.TempPaths = []string{filepath.Join(repo, ".GIT"), untracked}
			_, err := Clean(context.Background(), repo, ciOpts)
			if err == nil || !strings.Contains(err.Error(), ".git") {
				t.Fatalf("expected error containing %q rejecting .GIT on %s, got %v", ".git", plat, err)
			}
			assertExists(t, untracked, true)
		})
		t.Run("reject_tracked_case_mismatch_"+plat, func(t *testing.T) {
			upperTracked := filepath.Join(repo, "TRACKED.TXT")
			if _, lstatErr := os.Lstat(upperTracked); os.IsNotExist(lstatErr) {
				// On case-sensitive filesystems (e.g. Linux), create an untracked uppercase file
				// so os.Lstat succeeds and Clean exercises git ls-files :(literal,icase).
				mustWriteFile(t, upperTracked, []byte("case-mismatch\n"), now)
				defer func() { _ = os.Remove(upperTracked) }()
			}
			ciOpts := opts
			ciOpts.Platform = plat
			ciOpts.TempPaths = []string{upperTracked, untracked}
			_, err := Clean(context.Background(), repo, ciOpts)
			if err == nil || !strings.Contains(err.Error(), "git-tracked file") {
				t.Fatalf("expected error containing %q rejecting TRACKED.TXT on %s, got %v", "git-tracked file", plat, err)
			}
			assertExists(t, trackedFile, true)
			assertExists(t, untracked, true)
		})
	}

	// K4: Fail-closed when git ls-files cannot execute (PATH="").
	t.Run("reject_ls_files_failure_fail_closed", func(t *testing.T) {
		t.Setenv("PATH", "")
		untrackedDir := filepath.Join(repo, "untracked-dir")
		mustWriteFile(t, filepath.Join(untrackedDir, "a.tmp"), []byte("tmp"), now)

		for _, target := range []string{untracked, untrackedDir} {
			badOpts := opts
			badOpts.TempPaths = []string{target}
			if _, err := Clean(context.Background(), repo, badOpts); err == nil {
				t.Fatalf("expected fail-closed error when git ls-files fails for %q", target)
			}
			assertExists(t, target, true)
		}
	})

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
	t.Parallel()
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
	t.Parallel()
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

func TestCleanStateFailClosedProtectionAndCorruptMetadata(t *testing.T) {
	t.Run("corrupt_metadata_all_5_types_preserved_and_warned", func(t *testing.T) {
		t.Parallel()
		repo, _, stateDir, _, _, opts := newTestRepo(t)
		now := opts.Now()
		oldTime := now.Add(-40 * 24 * time.Hour)

		specCorrupt := filepath.Join(stateDir, "specs", "corrupt.json")
		wfCorrupt := filepath.Join(stateDir, "workflow", "corrupt.json")
		compCorrupt := filepath.Join(stateDir, "compaction", "subagent-corrupt.json")
		compCorruptMD := filepath.Join(stateDir, "compaction", "subagent-corrupt.md")
		allowCorrupt := filepath.Join(stateDir, "sweeps", "allow_once.json")
		receiptCorrupt := filepath.Join(stateDir, "sweeps", strings.Repeat("f", 64)+".json")

		mustWriteFile(t, specCorrupt, []byte(`{bad`), oldTime)
		mustWriteFile(t, wfCorrupt, []byte(`{bad`), oldTime)
		mustWriteFile(t, compCorrupt, []byte(`{bad`), oldTime)
		mustWriteFile(t, compCorruptMD, []byte(`keep`), oldTime)
		mustWriteFile(t, allowCorrupt, []byte(`{bad`), oldTime)
		mustWriteFile(t, receiptCorrupt, []byte(`{bad`), oldTime)

		opts.State = true
		res, err := Clean(context.Background(), repo, opts)
		if err != nil {
			t.Fatalf("Clean: %v", err)
		}
		for _, p := range []string{specCorrupt, wfCorrupt, compCorrupt, compCorruptMD, allowCorrupt, receiptCorrupt} {
			assertExists(t, p, true)
		}
		if len(res.State.Skipped) < 5 || len(res.Warnings) < 5 {
			t.Fatalf("expected >=5 skipped & warnings for all 5 corrupt metadata types, got skipped=%v warnings=%v", res.State.Skipped, res.Warnings)
		}
	})

	t.Run("linked_worktree_protects_main_worktree_head", func(t *testing.T) {
		t.Parallel()
		repo, _, _, _, _, opts := newTestRepo(t)
		now := opts.Now()

		// Main worktree checks out a non-default feature branch.
		testutil.SetBranchPureFS(t, repo, "feat/main-wt")
		testutil.CommitFile(t, repo, "main-wt.txt", "ok\n", "main wt")

		// Linked worktree on a separate branch.
		wtDir := filepath.Join(t.TempDir(), "wt-second")
		testutil.RunGit(t, repo, "worktree", "add", "-b", "feat/linked-wt", wtDir, "main")
		t.Cleanup(func() {
			testutil.RunGit(t, repo, "worktree", "remove", "--force", wtDir)
		})

		wtOpts := opts
		wtOpts.State = true
		wtStateDir, err := config.ExternalStateDir(wtDir, config.ResolveOptions{HomeDir: opts.HomeDir, Env: opts.Env})
		if err != nil {
			t.Fatalf("ExternalStateDir(wtDir): %v", err)
		}
		mainWTSpec := filepath.Join(wtStateDir, "specs", "main-wt.json")
		deletedSpec := filepath.Join(wtStateDir, "specs", "deleted.json")
		mustWriteFile(t, mainWTSpec, []byte(`{"branch":"feat/main-wt"}`), now)
		mustWriteFile(t, deletedSpec, []byte(`{"branch":"feat/deleted"}`), now)

		if _, err := Clean(context.Background(), wtDir, wtOpts); err != nil {
			t.Fatalf("Clean from linked worktree: %v", err)
		}
		assertExists(t, mainWTSpec, true)
		assertExists(t, deletedSpec, false)
	})

	t.Run("unresolvable_base_skips_receipt_ttl_but_reaps_locks_and_allow_once", func(t *testing.T) {
		t.Parallel()
		repo, _, stateDir, _, cfg, opts := newTestRepo(t)
		now := opts.Now()

		// Point default_branch to a non-existent ref so hasMergedBase == false.
		badCfg := *cfg
		badCfg.Git.DefaultBranch = "nonexistent-base-branch"
		runOpts := opts
		runOpts.Config = &badCfg
		runOpts.State = true

		oldReceipt := filepath.Join(stateDir, "sweeps", strings.Repeat("9", 64)+".json")
		staleLock := filepath.Join(stateDir, "sweeps", "spawn_log.lock")
		expiredAllow := filepath.Join(stateDir, "sweeps", "allow_once.json")
		mustWriteFile(t, oldReceipt, []byte(fmt.Sprintf(`{"updated_at":"%s"}`, now.Add(-30*24*time.Hour).Format(time.RFC3339))), now)
		mustWriteFile(t, staleLock, []byte("lock"), now.Add(-sweepreceipt.AllowOnceLockStaleAge-time.Second))
		mustWriteFile(t, expiredAllow, []byte(fmt.Sprintf(`{"expires_at":"%s"}`, now.Add(-time.Minute).Format(time.RFC3339))), now)

		res, err := Clean(context.Background(), repo, runOpts)
		if err != nil {
			t.Fatalf("Clean: %v", err)
		}
		assertExists(t, oldReceipt, true)
		assertExists(t, staleLock, false)
		assertExists(t, expiredAllow, false)
		if len(res.Warnings) == 0 || len(res.State.Skipped) == 0 {
			t.Fatalf("expected warning & skip for unresolvable base receipt protection, got skipped=%v warnings=%v", res.State.Skipped, res.Warnings)
		}
	})

	t.Run("failed_for_each_ref_disables_branch_pruning", func(t *testing.T) {
		repo, _, stateDir, _, _, opts := newTestRepo(t)
		now := opts.Now()
		deletedSpec := filepath.Join(stateDir, "specs", "deleted.json")
		mustWriteFile(t, deletedSpec, []byte(`{"branch":"feat/deleted"}`), now)

		t.Setenv("PATH", "")
		opts.State = true
		res, err := Clean(context.Background(), repo, opts)
		if err != nil {
			t.Fatalf("Clean with PATH empty: %v", err)
		}
		assertExists(t, deletedSpec, true)
		if len(res.Warnings) == 0 {
			t.Fatalf("expected warning when for-each-ref fails")
		}
	})
}

func TestCleanEmptyStateAndCacheFastPaths(t *testing.T) {
	repo, _, _, _, _, opts := newTestRepo(t)
	t.Setenv("PATH", "")

	// Empty state + empty cache: InspectStateDiskUsage and Clean perform zero git spawns.
	report, err := InspectStateDiskUsage(context.Background(), repo, opts)
	if err != nil {
		t.Fatalf("InspectStateDiskUsage empty: %v", err)
	}
	if report.TotalBytes != 0 || report.PrunableCount != 0 || len(report.Warnings) != 0 {
		t.Fatalf("expected clean empty report with zero warnings, got %+v", report)
	}

	cleanOpts := opts
	cleanOpts.State = true
	cleanOpts.Cache = true
	res, err := Clean(context.Background(), repo, cleanOpts)
	if err != nil {
		t.Fatalf("Clean empty state+cache: %v", err)
	}
	if res.TotalPruned != 0 || len(res.Warnings) != 0 {
		t.Fatalf("expected clean empty result with zero warnings, got %+v", res)
	}

	// Explicit invalid --base still fails closed even when state is empty.
	badBaseOpts := opts
	badBaseOpts.State = true
	badBaseOpts.BaseRef = "nonexistent-ref"
	if _, err := Clean(context.Background(), repo, badBaseOpts); err == nil {
		t.Fatalf("expected explicit invalid --base to fail closed on empty state")
	}
}

func TestCleanExplicitTempPathsProtectsBarProtectedFiles(t *testing.T) {
	t.Parallel()
	repo, _, _, _, cfg, opts := newTestRepo(t)
	now := opts.Now()
	cfg.Bar.ProtectedFiles = []string{"./docs/intent.md", "secrets-dir/"}

	protectedFile := filepath.Join(repo, "docs", "intent.md")
	protectedDirChild := filepath.Join(repo, "secrets-dir", "notes.txt")
	untrackedTemp := filepath.Join(repo, "scratch.tmp")
	mustWriteFile(t, protectedFile, []byte("# Intent\n"), now)
	mustWriteFile(t, protectedDirChild, []byte("keep\n"), now)
	mustWriteFile(t, untrackedTemp, []byte("remove-me\n"), now)

	// Project Mode rejects protected file, its ancestor dir, and child inside protected dir.
	for _, target := range []string{
		protectedFile,
		filepath.Join(repo, "docs"),
		filepath.Join(repo, "secrets-dir"),
		protectedDirChild,
	} {
		o := opts
		o.TempPaths = []string{target}
		if _, err := Clean(context.Background(), repo, o); err == nil || !strings.Contains(err.Error(), "bar.protected_files") {
			t.Errorf("Clean(--temp-path %s) err = %v, want bar.protected_files refusal", target, err)
		}
	}
	assertExists(t, protectedFile, true)
	assertExists(t, protectedDirChild, true)

	// Non-protected untracked temp path still succeeds.
	okOpts := opts
	okOpts.TempPaths = []string{untrackedTemp}
	res, err := Clean(context.Background(), repo, okOpts)
	if err != nil {
		t.Fatalf("Clean(untrackedTemp) err = %v", err)
	}
	if res.Temps.Pruned != 1 {
		t.Errorf("Temps.Pruned = %d, want 1", res.Temps.Pruned)
	}
	assertExists(t, untrackedTemp, false)

	// Global Mode leaves non-protected temp cleanup unaffected even if Bar.ProtectedFiles is populated.
	globalRepo := t.TempDir()
	globalFile := filepath.Join(globalRepo, "docs", "intent.md")
	mustWriteFile(t, globalFile, []byte("global\n"), now)
	globalCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	globalCfg.Mode = config.ModeGlobal
	globalCfg.Bar.ProtectedFiles = []string{"docs/intent.md"}
	globalOpts := opts
	globalOpts.Config = globalCfg
	globalOpts.TempPaths = []string{globalFile}
	if _, err := Clean(context.Background(), globalRepo, globalOpts); err != nil {
		t.Fatalf("Global Mode Clean err = %v, want nil", err)
	}
	assertExists(t, globalFile, false)
}

func TestCleanAuditsDirAndDiskUsage(t *testing.T) {
	t.Parallel()
	repo, home, stateDir, _, _, opts := newTestRepo(t)
	now := opts.Now()

	// Create merged branch and current branch.
	testutil.SetBranchPureFS(t, repo, "feat/merged-audit")
	testutil.CommitFile(t, repo, "merged-audit.txt", "ok\n", "merged commit")
	testutil.RunGit(t, repo, "checkout", "main")
	testutil.RunGit(t, repo, "merge", "--no-ff", "feat/merged-audit", "-m", "merge feat/merged-audit")
	testutil.SetBranchPureFS(t, repo, "feat/current-audit")
	testutil.CommitFile(t, repo, "cur-audit.txt", "wip\n", "wip")

	auditsDir := filepath.Join(stateDir, "audits")
	deletedPath := filepath.Join(auditsDir, "deleted--security.json")
	mergedPath := filepath.Join(auditsDir, "merged--docs-clarity.json")
	currentPath := filepath.Join(auditsDir, "current--security.json")
	mainPath := filepath.Join(auditsDir, "main--performance.json")
	corruptPath := filepath.Join(auditsDir, "corrupt--security.json")
	lockPath := filepath.Join(auditsDir, "audit.lock")

	deletedBytes := []byte(`{"branch":"feat/deleted-audit","rubric_key":"security"}`)
	mergedBytes := []byte(`{"branch":"feat/merged-audit","rubric_key":"docs-clarity"}`)
	currentBytes := []byte(`{"branch":"feat/current-audit","rubric_key":"security"}`)
	mainBytes := []byte(`{"branch":"main","rubric_key":"performance"}`)
	corruptBytes := []byte(`{not json`)
	lockBytes := []byte(`stale`)

	mustWriteFile(t, deletedPath, deletedBytes, now)
	mustWriteFile(t, mergedPath, mergedBytes, now)
	mustWriteFile(t, currentPath, currentBytes, now)
	mustWriteFile(t, mainPath, mainBytes, now)
	mustWriteFile(t, corruptPath, corruptBytes, now)
	mustWriteFile(t, lockPath, lockBytes, now.Add(-sweepreceipt.AllowOnceLockStaleAge-time.Minute))

	wantAuditsBytes := int64(len(deletedBytes) + len(mergedBytes) + len(currentBytes) + len(mainBytes) + len(corruptBytes) + len(lockBytes))

	usageOpts := opts
	usageOpts.State = true
	usage, err := InspectStateDiskUsage(context.Background(), repo, usageOpts)
	if err != nil {
		t.Fatalf("InspectStateDiskUsage: %v", err)
	}
	if usage.AuditsBytes != wantAuditsBytes {
		t.Fatalf("AuditsBytes = %d, want %d", usage.AuditsBytes, wantAuditsBytes)
	}
	if usage.TotalBytes < wantAuditsBytes {
		t.Fatalf("TotalBytes = %d, want >= %d", usage.TotalBytes, wantAuditsBytes)
	}
	if usage.PrunableCount != 3 {
		t.Fatalf("PrunableCount = %d, want 3 (warnings=%v)", usage.PrunableCount, usage.Warnings)
	}

	// Active freeze must skip audits/ cleanup.
	if _, err := sweepreceipt.AcquireFreeze(context.Background(), repo, sweepreceipt.FreezeOptions{
		BaseRef: "main", Reason: "freeze check", HomeDir: home, Env: opts.Env, Now: opts.Now,
	}); err != nil {
		t.Fatalf("AcquireFreeze: %v", err)
	}
	frozenOpts := opts
	frozenOpts.State = true
	frozenRes, err := Clean(context.Background(), repo, frozenOpts)
	if err != nil {
		t.Fatalf("Clean(frozen): %v", err)
	}
	if !frozenRes.SkippedActiveFreeze || frozenRes.State.Pruned != 0 {
		t.Fatalf("expected freeze to skip audits cleanup, got %+v", frozenRes)
	}
	assertExists(t, deletedPath, true)

	if _, err := sweepreceipt.ReleaseFreeze(context.Background(), repo, sweepreceipt.FreezeOptions{
		HomeDir: home, Env: opts.Env, Now: opts.Now,
	}); err != nil {
		t.Fatalf("ReleaseFreeze: %v", err)
	}

	// Dry-run leaves files untouched.
	dryOpts := opts
	dryOpts.State = true
	dryOpts.DryRun = true
	dryRes, err := Clean(context.Background(), repo, dryOpts)
	if err != nil {
		t.Fatalf("Clean(dry-run): %v", err)
	}
	if dryRes.State.Pruned != 3 {
		t.Fatalf("dry-run State.Pruned = %d, want 3", dryRes.State.Pruned)
	}
	assertExists(t, deletedPath, true)

	// Real clean removes deleted, merged, and stale lock only.
	cleanOpts := opts
	cleanOpts.State = true
	cleanRes, err := Clean(context.Background(), repo, cleanOpts)
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if cleanRes.State.Pruned != 3 {
		t.Fatalf("State.Pruned = %d, want 3 (removed=%v warnings=%v)", cleanRes.State.Pruned, cleanRes.State.Removed, cleanRes.Warnings)
	}
	assertExists(t, deletedPath, false)
	assertExists(t, mergedPath, false)
	assertExists(t, lockPath, false)
	assertExists(t, currentPath, true)
	assertExists(t, mainPath, true)
	assertExists(t, corruptPath, true)
	if len(cleanRes.State.Skipped) == 0 || len(cleanRes.Warnings) == 0 {
		t.Errorf("expected corrupt audit metadata warning/skip, got skipped=%v warnings=%v", cleanRes.State.Skipped, cleanRes.Warnings)
	}
}

func TestHygieneCleanAndTempTildeExpansionHonorInjectedEnv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tmp := t.TempDir()
	envHome := filepath.Join(tmp, "hygiene-tilde-home-sentinel")
	repo := filepath.Join(envHome, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedEnvHome, err := filepath.EvalSymlinks(envHome)
	if err != nil {
		resolvedEnvHome = envHome
	}
	tmpFile := filepath.Join(resolvedEnvHome, "tmp-file")
	now := time.Now().UTC()
	mustWriteFile(t, tmpFile, []byte("temp"), now.Add(-time.Hour))

	env := map[string]string{
		"HOME":            resolvedEnvHome,
		"USERPROFILE":     resolvedEnvHome,
		"XDG_CONFIG_HOME": filepath.Join(resolvedEnvHome, ".config"),
		"APPDATA":         filepath.Join(resolvedEnvHome, ".config"),
		"LOCALAPPDATA":    filepath.Join(resolvedEnvHome, ".local"),
		"XDG_CACHE_HOME":  filepath.Join(resolvedEnvHome, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(resolvedEnvHome, ".local", "state"),
	}
	emptyEnv := map[string]string{}

	testutil.CloneGitRepo(t, repo, "main")
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.WriteConfig(repo, cfg, false); err != nil {
		t.Fatal(err)
	}

	// InspectStateDiskUsage honors opts.Env/Platform for ~/repo.
	if _, err := InspectStateDiskUsage(ctx, "~/repo", CleanOptions{
		State:    true,
		Env:      env,
		Platform: "linux",
	}); err != nil {
		t.Fatalf("InspectStateDiskUsage(~/repo, env) error: %v", err)
	}
	if _, err := InspectStateDiskUsage(ctx, "~/repo", CleanOptions{
		State:    true,
		Env:      emptyEnv,
		Platform: "linux",
	}); err == nil {
		t.Fatal("expected InspectStateDiskUsage to fail closed on empty explicit Env")
	}

	// expandTempPathUser honors opts.Env/Platform and fails closed without host os.UserHomeDir fallback.
	expanded, err := expandTempPathUser("~/tmp", CleanOptions{
		Env:      env,
		Platform: "linux",
	})
	if err != nil {
		t.Fatalf("expandTempPathUser(~/tmp, env) error: %v", err)
	}
	wantExpanded := filepath.Join(resolvedEnvHome, "tmp")
	if expanded != wantExpanded {
		t.Fatalf("expandTempPathUser = %q, want %q", expanded, wantExpanded)
	}
	if _, err := expandTempPathUser("~/tmp", CleanOptions{
		Env:      emptyEnv,
		Platform: "linux",
	}); err == nil {
		t.Fatal("expected expandTempPathUser to fail closed on empty explicit Env")
	}

	// Clean honors opts.Env/Platform for both ~/repo and TempPaths.
	cleanRes, err := Clean(ctx, "~/repo", CleanOptions{
		TempPaths: []string{"~/tmp-file"},
		Env:       env,
		Platform:  "linux",
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Clean(~/repo, ~/tmp-file, env) error: %v", err)
	}
	if cleanRes == nil {
		t.Fatal("expected non-nil CleanResult")
	}
	if _, statErr := os.Stat(tmpFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected tmpFile %q to be removed by Clean, stat err=%v", tmpFile, statErr)
	}
	if _, err := Clean(ctx, "~/repo", CleanOptions{
		TempPaths: []string{"~/tmp-file"},
		Env:       emptyEnv,
		Platform:  "linux",
		Now:       func() time.Time { return now },
	}); err == nil {
		t.Fatal("expected Clean to fail closed on empty explicit Env")
	}
	if _, err := Clean(ctx, repo, CleanOptions{
		TempPaths: []string{"~/tmp-file"},
		Env:       emptyEnv,
		Platform:  "linux",
		Now:       func() time.Time { return now },
	}); err == nil {
		t.Fatal("expected Clean to fail closed when TempPaths has tilde and explicit Env omits home vars")
	}
}
