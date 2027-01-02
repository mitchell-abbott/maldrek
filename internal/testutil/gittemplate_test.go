package testutil

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCloneGitRepoAndCommitFile(t *testing.T) {
	t.Parallel()

	dst := t.TempDir()
	CloneGitRepo(t, dst, "")

	branch := RunGit(t, dst, "symbolic-ref", "--short", "HEAD")
	if branch != "main" {
		t.Fatalf("default branch = %q, want %q", branch, "main")
	}

	// Ensure sample hooks were removed and deterministic config is present.
	hookEntries, err := os.ReadDir(filepath.Join(dst, ".git", "hooks"))
	if err == nil {
		for _, entry := range hookEntries {
			if strings.HasSuffix(entry.Name(), ".sample") {
				t.Errorf("unexpected sample hook %q in cloned repo", entry.Name())
			}
		}
	}

	if got := RunGit(t, dst, "config", "--local", "commit.gpgsign"); got != "false" {
		t.Errorf("commit.gpgsign = %q, want false", got)
	}
	if got := RunGit(t, dst, "config", "--local", "core.fsmonitor"); got != "false" {
		t.Errorf("core.fsmonitor = %q, want false", got)
	}

	CommitFile(t, dst, "nested/hello.txt", "hello world\n", "initial commit")
	if got := RunGit(t, dst, "rev-list", "--count", "HEAD"); got != "1" {
		t.Fatalf("commit count = %q, want 1", got)
	}
	if got := RunGit(t, dst, "log", "-1", "--format=%s"); got != "initial commit" {
		t.Fatalf("commit message = %q, want %q", got, "initial commit")
	}
}

func TestCloneSeededGitRepoCachesAndIsolates(t *testing.T) {
	t.Parallel()

	var seedCalls atomic.Int32
	cacheKey := "test-seeded-isolation-" + t.Name()
	seedFn := func(t testing.TB, repo string) {
		seedCalls.Add(1)
		CommitFile(t, repo, "seed.txt", "seeded\n", "seed commit")
	}

	const workers = 6
	dirs := make([]string, workers)
	for i := 0; i < workers; i++ {
		dirs[i] = t.TempDir()
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			CloneSeededGitRepo(t, dirs[idx], cacheKey, "main", seedFn)
		}(i)
	}
	wg.Wait()

	if got := seedCalls.Load(); got != 1 {
		t.Fatalf("seedFn called %d times, want 1", got)
	}

	// Mutate the first clone and verify the second clone is isolated.
	if err := os.WriteFile(filepath.Join(dirs[0], "seed.txt"), []byte("mutated\n"), 0o644); err != nil {
		t.Fatalf("mutate clone 0: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dirs[1], "seed.txt"))
	if err != nil {
		t.Fatalf("read clone 1: %v", err)
	}
	if string(data) != "seeded\n" {
		t.Fatalf("clone 1 seed.txt = %q, want %q", string(data), "seeded\n")
	}

	// Verify snapshotted .git/objects files are materialized writable.
	objectsDir := filepath.Join(dirs[1], ".git", "objects")
	checkedObj := false
	err = filepath.WalkDir(objectsDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o200 == 0 {
			return fmt.Errorf("object file %s is not owner-writable (mode %o)", p, info.Mode().Perm())
		}
		checkedObj = true
		return nil
	})
	if err != nil {
		t.Fatalf("object mode check failed: %v", err)
	}
	if !checkedObj {
		t.Fatalf("expected at least one git object file in seeded clone")
	}
}

func TestCloneSeededGitRepoDoesNotPoisonOnFailedSeed(t *testing.T) {
	t.Parallel()

	cacheKey := "test-anti-poison-" + t.Name()
	var attempts atomic.Int32

	// First run aborts inside seedFn via t.Fatal on a subtest-like mock.
	t.Run("failing_seed", func(t *testing.T) {
		// Use a dedicated goroutine + testing.T wrapper pattern: run buildGitTemplate
		// directly inside a child T? We can't construct a failing testing.T without
		// failing the parent test, so simulate abort via panic + recover inside seedFn.
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected panic from failing seedFn")
			}
		}()
		CloneSeededGitRepo(t, t.TempDir(), cacheKey, "main", func(t testing.TB, repo string) {
			attempts.Add(1)
			panic("simulated seed failure")
		})
	})

	dst := t.TempDir()
	CloneSeededGitRepo(t, dst, cacheKey, "main", func(t testing.TB, repo string) {
		attempts.Add(1)
		CommitFile(t, repo, "ok.txt", "ok\n", "recovered")
	})

	if got := attempts.Load(); got != 2 {
		t.Fatalf("seed attempts = %d, want 2", got)
	}
	data, err := os.ReadFile(filepath.Join(dst, "ok.txt"))
	if err != nil {
		t.Fatalf("read recovered ok.txt: %v", err)
	}
	if string(data) != "ok\n" {
		t.Fatalf("ok.txt = %q, want %q", string(data), "ok\n")
	}
}

func TestCloneSeededGitRepoRejectsSymlink(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "target.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(tmpDir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	if _, err := snapshotTemplateDir(tmpDir); err == nil {
		t.Fatalf("expected snapshotTemplateDir to reject symlink")
	}
}

func TestSetBranchPureFS(t *testing.T) {
	t.Parallel()

	t.Run("unborn_repo", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")

		SetBranchPureFS(t, repo, "feat/unborn-switch")
		if got := RunGit(t, repo, "symbolic-ref", "--short", "HEAD"); got != "feat/unborn-switch" {
			t.Fatalf("branch = %q, want feat/unborn-switch", got)
		}
	})

	t.Run("loose_ref", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		origOID := RunGit(t, repo, "rev-parse", "HEAD")

		SetBranchPureFS(t, repo, "feat/nested/loose")
		if got := RunGit(t, repo, "symbolic-ref", "--short", "HEAD"); got != "feat/nested/loose" {
			t.Fatalf("branch = %q, want feat/nested/loose", got)
		}
		if got := RunGit(t, repo, "rev-parse", "HEAD"); got != origOID {
			t.Fatalf("HEAD OID = %q, want %q", got, origOID)
		}
	})

	t.Run("packed_ref", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		origOID := RunGit(t, repo, "rev-parse", "HEAD")
		RunGit(t, repo, "pack-refs", "--all", "--prune")

		SetBranchPureFS(t, repo, "feat/packed")
		if got := RunGit(t, repo, "symbolic-ref", "--short", "HEAD"); got != "feat/packed" {
			t.Fatalf("branch = %q, want feat/packed", got)
		}
		if got := RunGit(t, repo, "rev-parse", "HEAD"); got != origOID {
			t.Fatalf("HEAD OID = %q, want %q", got, origOID)
		}
	})

	t.Run("detached_head", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		origOID := RunGit(t, repo, "rev-parse", "HEAD")
		RunGit(t, repo, "checkout", "--detach", "HEAD")

		SetBranchPureFS(t, repo, "feat/from-detached")
		if got := RunGit(t, repo, "symbolic-ref", "--short", "HEAD"); got != "feat/from-detached" {
			t.Fatalf("branch = %q, want feat/from-detached", got)
		}
		if got := RunGit(t, repo, "rev-parse", "HEAD"); got != origOID {
			t.Fatalf("HEAD OID = %q, want %q", got, origOID)
		}
	})
}

func TestWriteMinimalGitDirPureFS(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	WriteMinimalGitDirPureFS(t, repo, "release/next")

	head, err := os.ReadFile(filepath.Join(repo, ".git", "HEAD"))
	if err != nil {
		t.Fatalf("read HEAD: %v", err)
	}
	if string(head) != "ref: refs/heads/release/next\n" {
		t.Fatalf("HEAD = %q, want ref: refs/heads/release/next\\n", string(head))
	}
	for _, sub := range []string{"refs/heads", "objects"} {
		info, err := os.Stat(filepath.Join(repo, ".git", sub))
		if err != nil || !info.IsDir() {
			t.Errorf("expected directory .git/%s (err=%v)", sub, err)
		}
	}
}

func TestRunGitWithEnvAndStdin(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	CloneGitRepo(t, repo, "main")

	gotAuthor := RunGitWithEnv(t, repo, []string{"GIT_AUTHOR_NAME=Custom Author"}, "var", "GIT_AUTHOR_IDENT")
	if !strings.HasPrefix(gotAuthor, "Custom Author ") {
		t.Fatalf("GIT_AUTHOR_IDENT = %q, want prefix %q", gotAuthor, "Custom Author ")
	}

	const payload = "blob parity payload\n"
	gotOID := RunGitWithStdin(t, repo, payload, "hash-object", "--no-filters", "--stdin")
	wantOID := ComputeGitBlobOIDSHA1([]byte(payload))
	if gotOID != wantOID {
		t.Fatalf("ComputeGitBlobOIDSHA1 = %q, git hash-object = %q", wantOID, gotOID)
	}

	t.Run("cleanGitEnv_isolation_and_poisoned_home_gitconfig", func(t *testing.T) {
		t.Parallel()

		for _, key := range []string{
			"GIT_CONFIG_PARAMETERS",
			"git_config_parameters",
			"GIT_TEMPLATE_DIR",
			"git_template_dir",
		} {
			if !isStrippedGitEnvKey(key) {
				t.Errorf("isStrippedGitEnvKey(%q) = false, want true", key)
			}
		}

		const overrideKV = "GIT_CONFIG_GLOBAL=/custom/override"
		env := cleanGitEnv(overrideKV)
		idxGlobal := -1
		idxNoSys := -1
		idxPrompt := -1
		idxOverride := -1
		for i, kv := range env {
			switch kv {
			case "GIT_CONFIG_GLOBAL=" + os.DevNull:
				idxGlobal = i
			case "GIT_CONFIG_NOSYSTEM=1":
				idxNoSys = i
			case "GIT_TERMINAL_PROMPT=0":
				idxPrompt = i
			case overrideKV:
				idxOverride = i
			}
		}
		if idxGlobal < 0 || idxNoSys < 0 || idxPrompt < 0 {
			t.Fatalf("cleanGitEnv missing required isolation vars: global=%d nosystem=%d prompt=%d", idxGlobal, idxNoSys, idxPrompt)
		}
		if idxOverride <= idxGlobal {
			t.Fatalf("extraEnv override (%d) must appear after default GIT_CONFIG_GLOBAL=%s (%d)", idxOverride, os.DevNull, idxGlobal)
		}

		poisonHome := t.TempDir()
		poisonHooks := filepath.Join(poisonHome, "poison-hooks")
		poisonTpl := filepath.Join(poisonHome, "poison-template")
		poisonTplHooks := filepath.Join(poisonTpl, "hooks")
		if err := os.MkdirAll(poisonHooks, 0o755); err != nil {
			t.Fatalf("mkdir poisonHooks: %v", err)
		}
		if err := os.MkdirAll(poisonTplHooks, 0o755); err != nil {
			t.Fatalf("mkdir poisonTplHooks: %v", err)
		}
		if err := os.WriteFile(filepath.Join(poisonTplHooks, "post-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write poison template hook: %v", err)
		}
		poisonCfgPath := filepath.Join(poisonHome, ".gitconfig")
		poisonCfg := fmt.Sprintf("[user]\n\tname = Poisoned Global\n[core]\n\thooksPath = %s\n[init]\n\ttemplateDir = %s\n", filepath.ToSlash(poisonHooks), filepath.ToSlash(poisonTpl))
		if err := os.WriteFile(poisonCfgPath, []byte(poisonCfg), 0o644); err != nil {
			t.Fatalf("write poison .gitconfig: %v", err)
		}
		xdgDir := filepath.Join(poisonHome, "xdg")
		if err := os.MkdirAll(filepath.Join(xdgDir, "git"), 0o755); err != nil {
			t.Fatalf("mkdir xdg git dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(xdgDir, "git", "config"), []byte(poisonCfg), 0o644); err != nil {
			t.Fatalf("write poison xdg git config: %v", err)
		}

		poisonEnv := []string{
			"HOME=" + poisonHome,
			"USERPROFILE=" + poisonHome,
			"XDG_CONFIG_HOME=" + xdgDir,
			"GIT_CONFIG_PARAMETERS='core.hooksPath=" + filepath.ToSlash(poisonHooks) + "'",
			"GIT_TEMPLATE_DIR=" + poisonTpl,
		}
		emptyDir := t.TempDir()
		stdout, _, err := runGitExec(context.Background(), emptyDir, "", poisonEnv[:3], "config", "--global", "--get", "user.name")
		if err == nil || strings.TrimSpace(stdout) != "" {
			t.Fatalf("poisoned HOME global user.name leaked: stdout=%q err=%v", stdout, err)
		}
		stdout, _, err = runGitExec(context.Background(), emptyDir, "", poisonEnv[:3], "config", "--global", "--get-all", "core.hooksPath")
		if err == nil || strings.TrimSpace(stdout) != "" {
			t.Fatalf("poisoned HOME global core.hooksPath leaked: stdout=%q err=%v", stdout, err)
		}

		initDir := t.TempDir()
		stdout, stderr, err := runGitExec(context.Background(), initDir, "", poisonEnv[:3], "init", "--template=", "-b", "main")
		if err != nil {
			t.Fatalf("git init --template= failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join(initDir, ".git", "hooks", "post-commit")); err == nil {
			t.Fatalf("poison template hook post-commit leaked into initialized repo")
		}

		// Verify explicit extraEnv GIT_CONFIG_GLOBAL override still takes precedence.
		overrideEnv := []string{"GIT_CONFIG_GLOBAL=" + poisonCfgPath}
		if got := RunGitWithEnv(t, initDir, overrideEnv, "config", "--global", "--get", "user.name"); got != "Poisoned Global" {
			t.Fatalf("explicit GIT_CONFIG_GLOBAL override failed: got %q, want %q", got, "Poisoned Global")
		}
	})
}

func TestComputeGitBlobOIDSHA1(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		data string
		want string
	}{
		{"empty", "", "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"},
		{"hello_world", "hello world\n", "3b18e512dba79e4c8300dd08aeb37f8e728b8dad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ComputeGitBlobOIDSHA1([]byte(tc.data)); got != tc.want {
				t.Errorf("ComputeGitBlobOIDSHA1(%q) = %q, want %q", tc.data, got, tc.want)
			}
		})
	}
}

func TestHeadOIDPureFS(t *testing.T) {
	t.Parallel()

	t.Run("loose_ref", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		want := RunGit(t, repo, "rev-parse", "HEAD")
		if got := HeadOIDPureFS(t, repo); got != want {
			t.Fatalf("HeadOIDPureFS(loose) = %q, want %q", got, want)
		}
	})

	t.Run("packed_ref", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		want := RunGit(t, repo, "rev-parse", "HEAD")
		RunGit(t, repo, "pack-refs", "--all", "--prune")
		if got := HeadOIDPureFS(t, repo); got != want {
			t.Fatalf("HeadOIDPureFS(packed) = %q, want %q", got, want)
		}
	})

	t.Run("detached_head", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		want := RunGit(t, repo, "rev-parse", "HEAD")
		RunGit(t, repo, "checkout", "--detach", "HEAD")
		if got := HeadOIDPureFS(t, repo); got != want {
			t.Fatalf("HeadOIDPureFS(detached) = %q, want %q", got, want)
		}
	})

	t.Run("linked_worktree", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		CloneGitRepo(t, repo, "main")
		CommitFile(t, repo, "a.txt", "a\n", "c1")
		wt := filepath.Join(t.TempDir(), "wt")
		RunGit(t, repo, "worktree", "add", "-b", "feat/wt", wt)
		CommitFile(t, wt, "b.txt", "b\n", "c2")
		want := RunGit(t, wt, "rev-parse", "HEAD")
		if got := HeadOIDPureFS(t, wt); got != want {
			t.Fatalf("HeadOIDPureFS(linked worktree) = %q, want %q", got, want)
		}
	})
}

func TestCopyRepoDirCopiesAndIsolates(t *testing.T) {
	t.Parallel()

	src := t.TempDir()
	CloneGitRepo(t, src, "main")
	CommitFile(t, src, "nested/hello.txt", "hello from src\n", "seed")

	dst := t.TempDir()
	CopyRepoDir(t, src, dst)

	if got := HeadOIDPureFS(t, dst); got != HeadOIDPureFS(t, src) {
		t.Fatalf("copied HEAD = %q, want %q", got, HeadOIDPureFS(t, src))
	}

	// Mutate copy and verify source is untouched.
	if err := os.WriteFile(filepath.Join(dst, "nested", "hello.txt"), []byte("mutated\n"), 0o644); err != nil {
		t.Fatalf("mutate dst: %v", err)
	}
	srcData, err := os.ReadFile(filepath.Join(src, "nested", "hello.txt"))
	if err != nil {
		t.Fatalf("read src: %v", err)
	}
	if string(srcData) != "hello from src\n" {
		t.Fatalf("src hello.txt = %q, want %q", string(srcData), "hello from src\n")
	}

	// Verify copied .git/objects files are materialized writable.
	objectsDir := filepath.Join(dst, ".git", "objects")
	checkedObj := false
	err = filepath.WalkDir(objectsDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o200 == 0 {
			return fmt.Errorf("object file %s is not owner-writable (mode %o)", p, info.Mode().Perm())
		}
		checkedObj = true
		return nil
	})
	if err != nil {
		t.Fatalf("object mode check failed: %v", err)
	}
	if !checkedObj {
		t.Fatalf("expected at least one git object file in copied repo")
	}
}
