package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func initTestRepo(t *testing.T, defaultBranch string) string {
	t.Helper()
	dir := t.TempDir()
	testutil.CloneSeededGitRepo(t, dir, "gitutil-test-repo", defaultBranch, func(t testing.TB, tpl string) {
		testutil.CommitFile(t, tpl, "README.md", "# Test Repo\n", "initial commit")
	})
	return dir
}

func TestGitRepoHelpersEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dir := initTestRepo(t, "main")

	// RepoRoot from repo root and nested subdirectory
	sub := filepath.Join(dir, "nested", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	rootFromSub, err := RepoRoot(ctx, sub)
	if err != nil {
		t.Fatalf("RepoRoot(sub) failed: %v", err)
	}
	wantRoot, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	gotRootResolved, err := filepath.EvalSymlinks(rootFromSub)
	if err != nil {
		t.Fatal(err)
	}
	if gotRootResolved != wantRoot {
		t.Fatalf("RepoRoot(sub) = %q, want %q", gotRootResolved, wantRoot)
	}

	// Non-git directory returns ErrNotGitRepo
	nonGit := t.TempDir()
	if _, err := RepoRoot(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(nonGit) err = %v, want ErrNotGitRepo", err)
	}
	if _, err := InferDefaultBranch(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("InferDefaultBranch(nonGit) err = %v, want ErrNotGitRepo", err)
	}

	// CurrentBranch & HeadSHA
	branch, err := CurrentBranch(ctx, dir)
	if err != nil || branch != "main" {
		t.Fatalf("CurrentBranch = (%q, %v), want (main, nil)", branch, err)
	}
	baseSHA, err := HeadSHA(ctx, dir)
	if err != nil || len(baseSHA) < 40 {
		t.Fatalf("HeadSHA = (%q, %v), want 40+ char hex SHA", baseSHA, err)
	}

	// InferDefaultBranch -> local main
	inferred, err := InferDefaultBranch(ctx, dir)
	if err != nil || inferred != "main" {
		t.Fatalf("InferDefaultBranch(main) = (%q, %v), want (main, nil)", inferred, err)
	}

	if _, err := RunGit(ctx, dir, "remote", "add", "origin", "https://example.invalid/repo.git"); err != nil {
		t.Fatal(err)
	}

	// Create remote-tracking ref and origin/HEAD symbolic ref to test NormalizeBaseBranchName & InferDefaultBranch
	if _, err := RunGit(ctx, dir, "update-ref", "refs/remotes/origin/release/next", baseSHA); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release/next"); err != nil {
		t.Fatal(err)
	}
	inferred, err = InferDefaultBranch(ctx, dir)
	if err != nil || inferred != "release/next" {
		t.Fatalf("InferDefaultBranch(origin/HEAD) = (%q, %v), want (release/next, nil)", inferred, err)
	}
	norm, err := NormalizeBaseBranchName(ctx, dir, "origin/HEAD")
	if err != nil || norm != "release/next" {
		t.Fatalf("NormalizeBaseBranchName(origin/HEAD) = (%q, %v), want (release/next, nil)", norm, err)
	}
	norm, err = NormalizeBaseBranchName(ctx, dir, "refs/heads/main")
	if err != nil || norm != "main" {
		t.Fatalf("NormalizeBaseBranchName(refs/heads/main) = (%q, %v), want (main, nil)", norm, err)
	}

	// Create feature branch with changes + excluded path
	testutil.SetBranchPureFS(t, dir, "feat/demo")
	if err := os.MkdirAll(filepath.Join(dir, "docs", "nits"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "nits", "style.md"), []byte("# Nits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "findings.md"), []byte("# Findings\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// StagedFiles
	if _, err := RunGit(ctx, dir, "add", "app.go", "docs/nits/style.md", "docs/findings.md"); err != nil {
		t.Fatal(err)
	}
	staged, err := StagedFiles(ctx, dir)
	if err != nil {
		t.Fatalf("StagedFiles failed: %v", err)
	}
	wantStaged := []string{"app.go", "docs/findings.md", "docs/nits/style.md"}
	if !slices.Equal(staged, wantStaged) {
		t.Fatalf("StagedFiles = %v, want %v", staged, wantStaged)
	}

	if _, err := RunGit(ctx, dir, "commit", "-m", "add feature and docs"); err != nil {
		t.Fatal(err)
	}

	// Defense-in-depth: repo-local core.fsmonitor must be overridden to false.
	t.Run("disables repo-local core.fsmonitor", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "fsmonitor-triggered")
		hook := "touch " + sentinel
		if runtime.GOOS == "windows" {
			hook = "cmd /c echo triggered > " + sentinel
		}
		if _, err := RunGit(ctx, dir, "config", "--local", "core.fsmonitor", hook); err != nil {
			t.Fatalf("set core.fsmonitor: %v", err)
		}
		res, err := RunGit(ctx, dir, "config", "--get", "core.fsmonitor")
		if err != nil {
			t.Fatalf("read effective core.fsmonitor: %v", err)
		}
		if got := strings.TrimSpace(res.Stdout); got != "false" {
			t.Fatalf("effective core.fsmonitor = %q, want %q", got, "false")
		}
		if _, err := StagedFiles(ctx, dir); err != nil {
			t.Fatalf("StagedFiles with core.fsmonitor: %v", err)
		}
		if _, statErr := os.Stat(sentinel); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("repo-local core.fsmonitor hook executed (sentinel exists or stat err: %v)", statErr)
		}
	})

	t.Run("ResolveCommitRef and ResolveRepoSubpath", func(t *testing.T) {
		headSHA, err := HeadSHA(ctx, dir)
		if err != nil {
			t.Fatalf("HeadSHA: %v", err)
		}

		// Local branch resolution.
		gotMain, err := ResolveCommitRef(ctx, dir, "main")
		if err != nil || gotMain != baseSHA {
			t.Fatalf("ResolveCommitRef(main) = (%q, %v), want (%q, nil)", gotMain, err, baseSHA)
		}
		gotFeat, err := ResolveCommitRef(ctx, dir, "feat/demo")
		if err != nil || gotFeat != headSHA {
			t.Fatalf("ResolveCommitRef(feat/demo) = (%q, %v), want (%q, nil)", gotFeat, err, headSHA)
		}

		// Local tag resolution (both lightweight and annotated).
		if _, err := RunGit(ctx, dir, "tag", "v1.0.0", baseSHA); err != nil {
			t.Fatalf("git tag lightweight: %v", err)
		}
		if _, err := RunGit(ctx, dir, "tag", "-a", "v1.0.0-ann", "-m", "annotated tag", headSHA); err != nil {
			t.Fatalf("git tag annotated: %v", err)
		}
		if gotTag, err := ResolveCommitRef(ctx, dir, "v1.0.0"); err != nil || gotTag != baseSHA {
			t.Fatalf("ResolveCommitRef(v1.0.0) = (%q, %v), want (%q, nil)", gotTag, err, baseSHA)
		}
		if gotAnn, err := ResolveCommitRef(ctx, dir, "v1.0.0-ann"); err != nil || gotAnn != headSHA {
			t.Fatalf("ResolveCommitRef(v1.0.0-ann) = (%q, %v), want (%q, nil)", gotAnn, err, headSHA)
		}

		// Remote-only fallback to refs/remotes/origin/<ref> when ref has no '/'.
		if _, err := RunGit(ctx, dir, "update-ref", "refs/remotes/origin/remoteonly", baseSHA); err != nil {
			t.Fatalf("update-ref remoteonly: %v", err)
		}
		if gotRemote, err := ResolveCommitRef(ctx, dir, "remoteonly"); err != nil || gotRemote != baseSHA {
			t.Fatalf("ResolveCommitRef(remoteonly fallback) = (%q, %v), want (%q, nil)", gotRemote, err, baseSHA)
		}

		// Missing ref fails cleanly and redacts secrets embedded in ref.
		ghpTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		if _, err := ResolveCommitRef(ctx, dir, "missing-"+ghpTok); err == nil {
			t.Fatal("ResolveCommitRef(missing) unexpectedly succeeded")
		} else if strings.Contains(err.Error(), ghpTok) {
			t.Fatalf("ResolveCommitRef(missing) leaked secret in error: %q", err.Error())
		}

		// Invalid ref returns ErrInvalidRef.
		for _, badRef := range []string{"", "--bad-ref", "has space"} {
			if _, err := ResolveCommitRef(ctx, dir, badRef); !errors.Is(err, ErrInvalidRef) {
				t.Fatalf("ResolveCommitRef(%q) err = %v, want ErrInvalidRef", badRef, err)
			}
		}

		// Canceled context returns context.Canceled immediately.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := ResolveCommitRef(canceledCtx, dir, "main"); !errors.Is(err, context.Canceled) {
			t.Fatalf("ResolveCommitRef(canceledCtx) err = %v, want context.Canceled", err)
		}

		// ResolveRepoSubpath: empty gitToplevel, repo root, nested subdir, and outside path.
		if top, subPath := ResolveRepoSubpath("", wantRoot); top != "" || subPath != "" {
			t.Fatalf("ResolveRepoSubpath(\"\", root) = (%q, %q), want (\"\", \"\")", top, subPath)
		}
		if top, subPath := ResolveRepoSubpath(dir, wantRoot); top != wantRoot || subPath != "" {
			t.Fatalf("ResolveRepoSubpath(root, root) = (%q, %q), want (%q, \"\")", top, subPath, wantRoot)
		}
		wantSub := filepath.Join(wantRoot, "nested", "sub")
		if top, subPath := ResolveRepoSubpath(dir, wantSub); top != wantRoot || subPath != "nested/sub" {
			t.Fatalf("ResolveRepoSubpath(root, nested/sub) = (%q, %q), want (%q, \"nested/sub\")", top, subPath, wantRoot)
		}
		outsideDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if top, subPath := ResolveRepoSubpath(dir, outsideDir); top != wantRoot || subPath != "" {
			t.Fatalf("ResolveRepoSubpath(root, outside) = (%q, %q), want (%q, \"\")", top, subPath, wantRoot)
		}
	})

	t.Run("FindGitRootPureFS", func(t *testing.T) {
		cleanDir := filepath.Clean(dir)
		if got := FindGitRootPureFS(dir); got != cleanDir {
			t.Fatalf("FindGitRootPureFS(git root) = %q, want %q", got, cleanDir)
		}
		if got := FindGitRootPureFS(sub); got != cleanDir {
			t.Fatalf("FindGitRootPureFS(nested subdir) = %q, want %q", got, cleanDir)
		}

		// Worktree/submodule with regular .git file.
		wtDir := filepath.Join(t.TempDir(), "worktree-repo")
		wtSub := filepath.Join(wtDir, "pkg", "deep")
		if err := os.MkdirAll(wtSub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: ../main/.git/worktrees/wt\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cleanWT := filepath.Clean(wtDir)
		if got := FindGitRootPureFS(wtDir); got != cleanWT {
			t.Fatalf("FindGitRootPureFS(worktree root) = %q, want %q", got, cleanWT)
		}
		if got := FindGitRootPureFS(wtSub); got != cleanWT {
			t.Fatalf("FindGitRootPureFS(worktree subdir) = %q, want %q", got, cleanWT)
		}

		// Non-git temp dir, regular file, non-existent path, and empty/whitespace strings return "".
		if got := FindGitRootPureFS(nonGit); got != "" {
			t.Fatalf("FindGitRootPureFS(non-git dir) = %q, want \"\"", got)
		}
		if got := FindGitRootPureFS(filepath.Join(dir, "README.md")); got != "" {
			t.Fatalf("FindGitRootPureFS(regular file) = %q, want \"\"", got)
		}
		if got := FindGitRootPureFS(filepath.Join(nonGit, "does-not-exist")); got != "" {
			t.Fatalf("FindGitRootPureFS(non-existent) = %q, want \"\"", got)
		}
		if got := FindGitRootPureFS(""); got != "" {
			t.Fatalf("FindGitRootPureFS(\"\") = %q, want \"\"", got)
		}
		if got := FindGitRootPureFS("   "); got != "" {
			t.Fatalf("FindGitRootPureFS(\"   \") = %q, want \"\"", got)
		}
	})

}

func TestRunGitWithLimitsOutputTooLarge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dir := initTestRepo(t, "main")
	payload := strings.Repeat("0123456789abcdef", 512) // 8 KiB
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, dir, "add", "big.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, dir, "commit", "-m", "add big file"); err != nil {
		t.Fatal(err)
	}

	// Stdout overflow -> ErrOutputTooLarge
	res, err := RunGitWithLimits(ctx, dir, 64, DefaultMaxStderrBytes, "show", "HEAD:big.txt")
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("RunGitWithLimits(stdout overflow) err = %v, want ErrOutputTooLarge", err)
	}
	if int64(len(res.Stdout)) > 64 {
		t.Fatalf("RunGitWithLimits buffered %d stdout bytes, limit was 64", len(res.Stdout))
	}

	// Stderr overflow -> ErrOutputTooLarge
	res, err = RunGitWithLimits(ctx, dir, DefaultMaxStdoutBytes, 8, "rev-parse", "--verify", "definitely-missing-ref-xyz")
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("RunGitWithLimits(stderr overflow) err = %v, want ErrOutputTooLarge", err)
	}
	if int64(len(res.Stderr)) > 8 {
		t.Fatalf("RunGitWithLimits buffered %d stderr bytes, limit was 8", len(res.Stderr))
	}

	// Negative limits rejected
	if _, err := RunGitWithLimits(ctx, dir, -1, 1024, "status"); err == nil {
		t.Fatal("RunGitWithLimits(maxStdout=-1) unexpectedly succeeded")
	}
	if _, err := RunGitWithLimits(ctx, dir, 1024, -1, "status"); err == nil {
		t.Fatal("RunGitWithLimits(maxStderr=-1) unexpectedly succeeded")
	}

	t.Run("limited_buffer", func(t *testing.T) {
		t.Parallel()

		// 1. Default overflowErr falls back to ErrOutputTooLarge when nil.
		defBuf := NewLimitedBuffer(4, nil, nil)
		if n, err := defBuf.Write([]byte("abcd")); err != nil || n != 4 || defBuf.Exceeded() {
			t.Fatalf("exact-limit Write = (%d, %v), exceeded=%v; want (4, nil), false", n, err, defBuf.Exceeded())
		}
		if n, err := defBuf.Write([]byte("e")); !errors.Is(err, ErrOutputTooLarge) || n != 0 || !defBuf.Exceeded() {
			t.Fatalf("overflow Write = (%d, %v), exceeded=%v; want (0, ErrOutputTooLarge), true", n, err, defBuf.Exceeded())
		}
		if got := defBuf.String(); got != "abcd" {
			t.Fatalf("defBuf.String() = %q, want %q", got, "abcd")
		}

		// 2. Custom sentinel error, partial write up to remaining, and onExceed invoked once outside mutex.
		customErr := errors.New("custom overflow sentinel")
		var exceedCalls atomic.Int32
		var observedInCallback string
		var observedExceeded bool
		var buf *LimitedBuffer
		buf = NewLimitedBuffer(10, customErr, func() {
			exceedCalls.Add(1)
			// Calling String/Exceeded inside onExceed proves the mutex is released before callback execution.
			observedInCallback = buf.String()
			observedExceeded = buf.Exceeded()
		})

		if n, err := buf.Write([]byte("abcdef")); err != nil || n != 6 || buf.Exceeded() {
			t.Fatalf("first Write = (%d, %v), exceeded=%v; want (6, nil), false", n, err, buf.Exceeded())
		}
		if n, err := buf.Write([]byte("0123456789")); !errors.Is(err, customErr) || n != 0 || !buf.Exceeded() {
			t.Fatalf("overflow Write = (%d, %v), exceeded=%v; want (0, customErr), true", n, err, buf.Exceeded())
		}
		if got := buf.String(); got != "abcdef0123" {
			t.Fatalf("buf.String() after partial overflow = %q, want %q", got, "abcdef0123")
		}
		if observedInCallback != "abcdef0123" || !observedExceeded {
			t.Fatalf("onExceed observed (%q, %v), want (%q, true)", observedInCallback, observedExceeded, "abcdef0123")
		}
		// Subsequent writes return customErr without invoking onExceed again or mutating content.
		if n, err := buf.Write([]byte("zzz")); !errors.Is(err, customErr) || n != 0 {
			t.Fatalf("post-exceed Write = (%d, %v), want (0, customErr)", n, err)
		}
		if got := exceedCalls.Load(); got != 1 {
			t.Fatalf("onExceed call count = %d, want 1", got)
		}
		if got := buf.String(); got != "abcdef0123" {
			t.Fatalf("buf.String() after post-exceed write = %q, want %q", got, "abcdef0123")
		}

		// 3. Zero-byte limit permits empty write and overflows on first non-empty write.
		var zeroCalls atomic.Int32
		zeroBuf := NewLimitedBuffer(0, customErr, func() { zeroCalls.Add(1) })
		if n, err := zeroBuf.Write(nil); err != nil || n != 0 || zeroBuf.Exceeded() {
			t.Fatalf("zeroBuf empty Write = (%d, %v), exceeded=%v; want (0, nil), false", n, err, zeroBuf.Exceeded())
		}
		if n, err := zeroBuf.Write([]byte("x")); !errors.Is(err, customErr) || n != 0 || !zeroBuf.Exceeded() {
			t.Fatalf("zeroBuf non-empty Write = (%d, %v), exceeded=%v; want (0, customErr), true", n, err, zeroBuf.Exceeded())
		}
		if zeroBuf.String() != "" || zeroCalls.Load() != 1 {
			t.Fatalf("zeroBuf state = (%q, calls=%d), want (\"\", 1)", zeroBuf.String(), zeroCalls.Load())
		}

		// 4. Concurrent writes and reads remain race-free with exactly one onExceed invocation.
		var raceCalls atomic.Int32
		raceBuf := NewLimitedBuffer(32, customErr, func() { raceCalls.Add(1) })
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 10 {
					_, _ = raceBuf.Write([]byte("12345678"))
					_ = raceBuf.String()
					_ = raceBuf.Exceeded()
				}
			}()
		}
		wg.Wait()
		if !raceBuf.Exceeded() || len(raceBuf.String()) != 32 || raceCalls.Load() != 1 {
			t.Fatalf("concurrent raceBuf state: exceeded=%v len=%d calls=%d; want true, 32, 1",
				raceBuf.Exceeded(), len(raceBuf.String()), raceCalls.Load())
		}
	})
}

func TestInferDefaultBranchIgnoresInvalidOriginHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dir := initTestRepo(t, "master")

	// Craft a malicious option-like symbolic ref target in .git/refs/remotes/origin/HEAD
	originHeadFile := filepath.Join(dir, ".git", "refs", "remotes", "origin", "HEAD")
	if err := os.MkdirAll(filepath.Dir(originHeadFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(originHeadFile, []byte("ref: refs/remotes/origin/-evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := InferDefaultBranch(ctx, dir)
	if err != nil {
		t.Fatalf("InferDefaultBranch(invalid origin/HEAD) failed: %v", err)
	}
	if got != "master" {
		t.Fatalf("InferDefaultBranch(invalid origin/HEAD) = %q, want fallback %q", got, "master")
	}

	t.Run("c1 control char in origin/HEAD falls back cleanly", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			localBranch string
			want        string
		}{
			{name: "local main", localBranch: "main", want: "main"},
			{name: "local master", localBranch: "master", want: "master"},
			{name: "default main fallback", localBranch: "develop", want: "main"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				c1Dir := initTestRepo(t, tc.localBranch)

				originHeadFile := filepath.Join(c1Dir, ".git", "refs", "remotes", "origin", "HEAD")
				if err := os.MkdirAll(filepath.Dir(originHeadFile), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(originHeadFile, []byte("ref: refs/remotes/origin/\u009b31mmain\n"), 0o644); err != nil {
					t.Fatal(err)
				}

				got, err := InferDefaultBranch(ctx, c1Dir)
				if err != nil {
					t.Fatalf("InferDefaultBranch(C1 control origin/HEAD) failed: %v", err)
				}
				if got != tc.want {
					t.Fatalf("InferDefaultBranch(C1 control origin/HEAD) = %q, want fallback %q", got, tc.want)
				}
			})
		}
	})

	t.Run("main precedes master and prefix branches do not falsely match main", func(t *testing.T) {
		t.Parallel()
		bothDir := initTestRepo(t, "master")
		if _, err := RunGit(ctx, bothDir, "branch", "main"); err != nil {
			t.Fatal(err)
		}
		if got, err := InferDefaultBranch(ctx, bothDir); err != nil || got != "main" {
			t.Fatalf("InferDefaultBranch(main+master) = (%q, %v), want (main, nil)", got, err)
		}

		prefixDir := initTestRepo(t, "master")
		if _, err := RunGit(ctx, prefixDir, "branch", "main/feature"); err != nil {
			t.Fatal(err)
		}
		if got, err := InferDefaultBranch(ctx, prefixDir); err != nil || got != "master" {
			t.Fatalf("InferDefaultBranch(main/feature+master) = (%q, %v), want (master, nil)", got, err)
		}
	})
}

func TestRunGitTimeoutAndWaitDelay(t *testing.T) {
	t.Run("timeout and wait delay", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX shell sleep helper test")
		}
		dir := initTestRepo(t, "main")

		// Context timeout aborts a long-running child promptly
		timeoutCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := RunGit(timeoutCtx, dir, "-c", "alias.slow=!sleep 10", "slow")
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RunGit(timeout) err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 4*time.Second {
			t.Fatalf("RunGit(timeout) took %v, expected prompt abort", elapsed)
		}

		// Pipe-inheriting background descendant cannot hang past DefaultWaitDelay
		start = time.Now()
		_, _ = RunGit(context.Background(), dir, "-c", "alias.bgpipe=!sh -c 'sleep 20 &'", "bgpipe")
		elapsed = time.Since(start)
		if elapsed > 6*time.Second {
			t.Fatalf("RunGit(pipe-inheriting background child) hung for %v (WaitDelay should bound it to ~%v)", elapsed, DefaultWaitDelay)
		}
	})

	t.Run("grandchild process group killed on timeout", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX process-group test")
		}
		dir := initTestRepo(t, "main")
		markerDir := t.TempDir()
		readyFile := filepath.Join(markerDir, "ready")
		survivedFile := filepath.Join(markerDir, "survived")
		t.Setenv("STEWARDKIT_TEST_READY", readyFile)
		t.Setenv("STEWARDKIT_TEST_SURVIVED", survivedFile)

		timeoutCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()

		_, err := RunGit(
			timeoutCtx,
			dir,
			"-c",
			`alias.slowgc=!( echo started > "$STEWARDKIT_TEST_READY"; sleep 1; echo survived > "$STEWARDKIT_TEST_SURVIVED" ) & wait`,
			"slowgc",
		)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RunGit(grandchild timeout) err = %v, want context.DeadlineExceeded", err)
		}
		if _, statErr := os.Stat(readyFile); statErr != nil {
			t.Fatalf("grandchild did not start before timeout (ready file err: %v)", statErr)
		}
		time.Sleep(850 * time.Millisecond)
		if _, statErr := os.Stat(survivedFile); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("grandchild process survived timeout and wrote sentinel (stat err: %v)", statErr)
		}
	})
}

func TestInferDefaultBranchMasterFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dir := initTestRepo(t, "master")
	got, err := InferDefaultBranch(ctx, dir)
	if err != nil || got != "master" {
		t.Fatalf("InferDefaultBranch(master) = (%q, %v), want (master, nil)", got, err)
	}
}

func TestValidateGitRefRejectsOptionInjection(t *testing.T) {
	t.Parallel()

	badRefs := []string{
		"",
		"--upload-pack=evil",
		"-main",
		"main branch",
		"main\nHEAD",
		"main\x00",
		"\u009b31mmain",
	}
	for _, ref := range badRefs {
		if err := ValidateGitRef(ref); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("ValidateGitRef(%q) err = %v, want ErrInvalidRef", ref, err)
		}
	}

	if err := ValidateGitRef("release/next"); err != nil {
		t.Errorf("ValidateGitRef(release/next) unexpected error: %v", err)
	}
}

func TestNormalizeBaseBranchNameRejectsInvalidRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("non-existent crafted refs fail closed", func(t *testing.T) {
		t.Parallel()
		dir := initTestRepo(t, "main")

		for _, badRef := range []string{
			"refs/heads/-evil",
			"refs/heads/",
			"refs/remotes/origin/-evil",
			"refs/remotes/origin/",
		} {
			if got, err := NormalizeBaseBranchName(ctx, dir, badRef); !errors.Is(err, ErrInvalidRef) {
				t.Errorf("NormalizeBaseBranchName(%q) = (%q, %v), want ErrInvalidRef", badRef, got, err)
			}
		}
	})

	t.Run("existing option-like local and remote refs fail closed", func(t *testing.T) {
		t.Parallel()
		dir := initTestRepo(t, "main")
		sha, err := HeadSHA(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}

		evilLocal := filepath.Join(dir, ".git", "refs", "heads", "-evil")
		if err := os.WriteFile(evilLocal, []byte(sha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		evilRemote := filepath.Join(dir, ".git", "refs", "remotes", "origin", "-evil")
		if err := os.MkdirAll(filepath.Dir(evilRemote), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(evilRemote, []byte(sha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		originHead := filepath.Join(dir, ".git", "refs", "remotes", "origin", "HEAD")
		if err := os.WriteFile(originHead, []byte("ref: refs/remotes/origin/-evil\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		for _, badRef := range []string{
			"refs/heads/-evil",
			"refs/remotes/origin/-evil",
			"origin/HEAD",
			"refs/remotes/origin/HEAD",
		} {
			if got, err := NormalizeBaseBranchName(ctx, dir, badRef); !errors.Is(err, ErrInvalidRef) {
				t.Errorf("NormalizeBaseBranchName(%q) = (%q, %v), want ErrInvalidRef", badRef, got, err)
			}
		}
	})

	t.Run("c1 control-char symref targets fail closed", func(t *testing.T) {
		t.Parallel()
		dir := initTestRepo(t, "main")
		sha, err := HeadSHA(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}

		remoteDir := filepath.Join(dir, ".git", "refs", "remotes", "origin")
		if err := os.MkdirAll(remoteDir, 0o755); err != nil {
			t.Fatal(err)
		}
		c1Branch := "\u009b31mmain"
		if err := os.WriteFile(filepath.Join(remoteDir, c1Branch), []byte(sha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Direct symref to C1 control-char target
		if err := os.WriteFile(filepath.Join(remoteDir, "HEAD"), []byte("ref: refs/remotes/origin/"+c1Branch+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := NormalizeBaseBranchName(ctx, dir, "origin/HEAD"); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("NormalizeBaseBranchName(origin/HEAD -> C1) = (%q, %v), want ErrInvalidRef", got, err)
		}

		// Two-hop symref chain where hop 2 resolves to C1 control-char target
		if err := os.WriteFile(filepath.Join(remoteDir, "alias"), []byte("ref: refs/remotes/origin/"+c1Branch+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remoteDir, "HEAD"), []byte("ref: refs/remotes/origin/alias\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := NormalizeBaseBranchName(ctx, dir, "origin/HEAD"); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("NormalizeBaseBranchName(origin/HEAD -> alias -> C1) = (%q, %v), want ErrInvalidRef", got, err)
		}
	})
}

func TestCurrentBranchValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Normal branch passes
	dir := initTestRepo(t, "main")
	branch, err := CurrentBranch(ctx, dir)
	if err != nil || branch != "main" {
		t.Fatalf("CurrentBranch(main) = (%q, %v), want (main, nil)", branch, err)
	}

	// Detached HEAD passes and returns "HEAD"
	sha, err := HeadSHA(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, dir, "checkout", "--detach", sha); err != nil {
		t.Fatal(err)
	}
	branch, err = CurrentBranch(ctx, dir)
	if err != nil || branch != "HEAD" {
		t.Fatalf("CurrentBranch(detached) = (%q, %v), want (HEAD, nil)", branch, err)
	}

	// Crafted .git/HEAD pointing to refs/heads/-evil fails closed with ErrInvalidRef
	t.Run("option-like branch name fails closed", func(t *testing.T) {
		t.Parallel()
		evilDir := initTestRepo(t, "main")
		headSHA, err := HeadSHA(ctx, evilDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(evilDir, ".git", "refs", "heads", "-evil"), []byte(headSHA+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(evilDir, ".git", "HEAD"), []byte("ref: refs/heads/-evil\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := CurrentBranch(ctx, evilDir); !errors.Is(err, ErrInvalidRef) {
			t.Fatalf("CurrentBranch(-evil) = (%q, %v), want ErrInvalidRef", got, err)
		}
	})

	// Crafted .git/HEAD pointing to C1 control-char branch fails closed with ErrInvalidRef
	t.Run("c1 control-char branch name fails closed", func(t *testing.T) {
		t.Parallel()
		c1Dir := initTestRepo(t, "main")
		headSHA, err := HeadSHA(ctx, c1Dir)
		if err != nil {
			t.Fatal(err)
		}
		c1Branch := "\u009b31mmain"
		if err := os.WriteFile(filepath.Join(c1Dir, ".git", "refs", "heads", c1Branch), []byte(headSHA+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c1Dir, ".git", "HEAD"), []byte("ref: refs/heads/"+c1Branch+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := CurrentBranch(ctx, c1Dir); !errors.Is(err, ErrInvalidRef) {
			t.Fatalf("CurrentBranch(C1) = (%q, %v), want ErrInvalidRef", got, err)
		}
	})
}

func TestMatchBlockedStagedGlobs(t *testing.T) {
	t.Parallel()

	defaultPatterns := []string{
		".env",
		".env.*",
		"!.env.example",
		".stewardkit.local.toml",
		"*.db",
		"*.sqlite",
		"*.sqlite3",
		"*.pem",
		"*.key",
	}

	paths := []string{
		".env",
		".env.local",
		"sub/.env.prod",
		".env.example",
		"sub/.env.example",
		".stewardkit.local.toml",
		"data/app.db",
		"certs/server.PEM",
		"README.md",
		"src/main.go",
	}

	got := MatchBlockedStagedGlobs(paths, defaultPatterns)
	want := []string{
		".env",
		".env.local",
		"sub/.env.prod",
		".stewardkit.local.toml",
		"data/app.db",
		"certs/server.PEM",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("MatchBlockedStagedGlobs() = %v, want %v", got, want)
	}
}

func TestBlockedStagedGlobEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		path     string
		patterns []string
		want     bool
	}{
		{
			name:     "last match wins re-block after negation",
			path:     ".env.example",
			patterns: []string{".env*", "!.env.example", ".env.example"},
			want:     true,
		},
		{
			name:     "negation unblocks earlier pattern",
			path:     ".env.example",
			patterns: []string{".env*", "!.env.example"},
			want:     false,
		},
		{
			name:     "anchored pattern only matches repo root",
			path:     "sub/secret.txt",
			patterns: []string{"/secret.txt"},
			want:     false,
		},
		{
			name:     "anchored pattern matches root file",
			path:     "secret.txt",
			patterns: []string{"/secret.txt"},
			want:     true,
		},
		{
			name:     "directory-only unanchored rule matches nested file",
			path:     "a/secrets/token.txt",
			patterns: []string{"secrets/"},
			want:     true,
		},
		{
			name:     "directory-only rule does not match file at root with same name",
			path:     "secrets",
			patterns: []string{"secrets/"},
			want:     false,
		},
		{
			name:     "directory-only anchored rule matches inside root dir only",
			path:     "other/secrets/token.txt",
			patterns: []string{"/secrets/"},
			want:     false,
		},
		{
			name:     "directory-only anchored rule matches inside root dir",
			path:     "secrets/nested/token.txt",
			patterns: []string{"/secrets/"},
			want:     true,
		},
		{
			name:     "double star intermediate matches zero or more dirs",
			path:     "a/b/c/foo.key",
			patterns: []string{"a/**/*.key"},
			want:     true,
		},
		{
			name:     "double star intermediate matches zero dirs",
			path:     "a/foo.key",
			patterns: []string{"a/**/*.key"},
			want:     true,
		},
		{
			name:     "character class and negation",
			path:     "secret2.txt",
			patterns: []string{"secret[0-9].txt", "!secret[!2].txt"},
			want:     true,
		},
		{
			name:     "backslash separators normalized",
			path:     `sub\secrets\prod.env`,
			patterns: []string{`secrets\*.env`},
			want:     false, // anchored because of separator
		},
		{
			name:     "backslash anchored match",
			path:     `secrets\prod.env`,
			patterns: []string{`secrets\*.env`},
			want:     true,
		},
		{
			name:     "ReDoS stress pattern completes linearly",
			path:     strings.Repeat("a", 60) + "c",
			patterns: []string{strings.Repeat("*a", 30) + "b"},
			want:     false,
		},
		{
			name:     "leading closing bracket in char class is literal",
			path:     "file].txt",
			patterns: []string{"file[]a].txt"},
			want:     true,
		},
		{
			name:     "negated leading closing bracket in char class",
			path:     "file].txt",
			patterns: []string{"file[!]a].txt"},
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := MatchesBlockedStagedGlob(tc.path, tc.patterns); got != tc.want {
				t.Fatalf("MatchesBlockedStagedGlob(%q, %v) = %v, want %v", tc.path, tc.patterns, got, tc.want)
			}
		})
	}

	t.Run("I7C_6_MatchDir_extensions_and_negation", func(t *testing.T) {
		t.Parallel()
		dirCases := []struct {
			name     string
			dir      string
			patterns []string
			want     bool
		}{
			{"py_glob_matches_dir", "gen", []string{"gen/*.py"}, true},
			{"ts_doublestar_matches_dir", "web/components", []string{"**/*.ts"}, true},
			{"yml_glob_matches_dir", "cfg/prod", []string{"cfg/**/*.yml"}, true},
			{"extensionless_glob_matches_dir", "secrets", []string{"secrets/"}, true},
			{"unrelated_dir_false", "docs", []string{"gen/*.py"}, false},
			{"negation_cancels_py_glob", "gen", []string{"gen/*.py", "!gen/*.py"}, false},
			{"partial_negation_keeps_go_glob_blocked", "internal/testparsers", []string{"internal/testparsers/*.go", "!internal/testparsers/*_test.go"}, true},
			{"char_class_ext_does_not_panic", "src", []string{"src/*.[ch]"}, false},
			{"empty_dir_false", "", []string{"**/*.ts"}, false},
		}
		for _, tc := range dirCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				m := CompileBlockedStagedGlobs(tc.patterns)
				if got := m.MatchDir(tc.dir); got != tc.want {
					t.Fatalf("MatchDir(%q) with %v = %v, want %v", tc.dir, tc.patterns, got, tc.want)
				}
			})
		}
	})
}

func TestBlockedStagedGlobUnclosedBracketStressLinear(t *testing.T) {
	t.Parallel()

	pat := "*" + strings.Repeat("[", 400) + "z"
	paths := make([]string, 0, 20)
	for range 20 {
		paths = append(paths, "dir/"+strings.Repeat("[", 400)+"y")
	}

	start := time.Now()
	got := MatchBlockedStagedGlobs(paths, []string{pat})
	elapsed := time.Since(start)
	if len(got) != 0 {
		t.Fatalf("MatchBlockedStagedGlobs(unclosed bracket stress) = %v, want empty", got)
	}
	if elapsed > testutil.LinearBudget(2*time.Second) {
		t.Fatalf("MatchBlockedStagedGlobs(unclosed bracket stress) took %v, expected <= %v", elapsed, testutil.LinearBudget(2*time.Second))
	}
}

func TestBlockedGlobMatcherReuseParity(t *testing.T) {
	t.Parallel()

	// nil, zero-value, and empty/blank matchers always return false.
	var nilMatcher *BlockedGlobMatcher
	if nilMatcher.Match(".env") {
		t.Fatal("nil BlockedGlobMatcher.Match(.env) = true, want false")
	}
	if (&BlockedGlobMatcher{}).Match(".env") {
		t.Fatal("zero BlockedGlobMatcher.Match(.env) = true, want false")
	}
	for _, emptyPats := range [][]string{nil, {}, {"", "   ", "!", "!   "}} {
		m := CompileBlockedStagedGlobs(emptyPats)
		if m.Match(".env") {
			t.Fatalf("CompileBlockedStagedGlobs(%v).Match(.env) = true, want false", emptyPats)
		}
	}

	patterns := []string{
		".env",
		".env.*",
		"!.env.example",
		`secrets\*.env`,
		"a/**/*.key",
		"build/",
		"/root-only.pem",
		"secret[0-9].txt",
		"!secret[!2].txt",
		"file[]a].txt",
		"!file[!]a].txt",
	}

	cases := []struct {
		path string
		want bool
	}{
		// Varying depths (deep -> shallow -> deep) exercise DP buffer reuse.
		{path: "a/b/c/d/e/prod.key", want: true},
		{path: ".env", want: true},
		{path: ".env.local", want: true},
		{path: "sub/.env.prod", want: true},
		{path: ".env.example", want: false},
		{path: "sub/.env.example", want: false},
		{path: `secrets\prod.env`, want: true},
		{path: `sub\secrets\prod.env`, want: false},
		{path: `a\b\c\deep.KEY`, want: true},
		{path: "a/direct.key", want: true},
		{path: "x/build/output.bin", want: true},
		{path: "build", want: false},
		{path: "root-only.pem", want: true},
		{path: "nested/root-only.pem", want: false},
		{path: "secret2.txt", want: true},
		{path: "secret3.txt", want: false},
		{path: "file].txt", want: true},
		{path: "filea.txt", want: true},
		{path: "filez.txt", want: false},
		{path: "README.md", want: false},
		{path: "", want: false},
		{path: ".", want: false},
	}

	matcher := CompileBlockedStagedGlobs(patterns)
	allPaths := make([]string, 0, len(cases))
	var wantBlocked []string
	for _, tc := range cases {
		allPaths = append(allPaths, tc.path)
		if tc.want {
			wantBlocked = append(wantBlocked, tc.path)
		}
	}

	// Run multiple passes (forward and reverse) on the same matcher instance to
	// verify buffer reuse never leaks state across calls and matches
	// MatchesBlockedStagedGlob identically.
	for pass := range 3 {
		for idx := range cases {
			tc := cases[idx]
			if pass%2 == 1 {
				tc = cases[len(cases)-1-idx]
			}
			got := matcher.Match(tc.path)
			ref := MatchesBlockedStagedGlob(tc.path, patterns)
			if got != tc.want || got != ref {
				t.Fatalf("pass %d path %q: matcher.Match=%v, MatchesBlockedStagedGlob=%v, want=%v",
					pass, tc.path, got, ref, tc.want)
			}
		}
	}

	if gotBatch := MatchBlockedStagedGlobs(allPaths, patterns); !slices.Equal(gotBatch, wantBlocked) {
		t.Fatalf("MatchBlockedStagedGlobs() = %v, want %v", gotBatch, wantBlocked)
	}
}

func TestFormatGitErrDetailSanitizesSecretsURLsAndANSI(t *testing.T) {
	t.Parallel()

	ghpTok := "ghp_" + "1234567890abcdef1234567890abcdef1234"
	fgPAT := "github_pat_" + strings.Repeat("Ab12Cd34Ef", 3)
	pypiTok := "pypi-" + strings.Repeat("Zy98Xw76Vu", 4)
	awsKey := "AKIA" + "IOSFODNN7REALKEY"
	slackTok := "xoxb-" + "1234567890-abcdefghij"
	stripeKey := "sk_live_" + "51AbCdEfGhIjKlMnOpQrStUv"
	aiKey := "sk-proj-" + "AbCdEfGhIjKlMnOpQrStUvWx"
	pemHdr := "-----BEGIN " + "PRIVATE KEY-----"
	pemFtr := "-----END " + "PRIVATE KEY-----"
	pemBody := "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC"

	cases := []struct {
		name         string
		err          error
		stderr       string
		wantExact    string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:      "clean_message_trimmed",
			err:       errors.New("exit status 128"),
			stderr:    "  fatal: not a git repository (or any of the parent directories): .git\n",
			wantExact: "fatal: not a git repository (or any of the parent directories): .git",
		},
		{
			name:   "url_userinfo_with_ghp_token",
			err:    errors.New("exit status 128"),
			stderr: "fatal: could not read from https://user:" + ghpTok + "@github.com/org/repo\n",
			wantContains: []string{
				"https://***REDACTED***@github.com/org/repo",
			},
			wantAbsent: []string{ghpTok, "user:"},
		},
		{
			name:   "ansi_csi_osc_and_cr_overwrite",
			err:    errors.New("exit status 128"),
			stderr: "\x1b[31mfatal:\x1b[0m \x1b]8;;https://evil.example\x07click\x1b]8;;\x07 spoof\rFAKE ok\n",
			wantContains: []string{
				"fatal:", "click", "spoof FAKE", "ok",
			},
			wantAbsent: []string{
				"\x1b", "\r", "evil.example",
			},
		},
		{
			name:   "ansi_embedded_inside_url_credentials",
			err:    errors.New("exit status 128"),
			stderr: "fatal: \x1b[31mhttps://user:\x1b[1m" + ghpTok + "\x1b[0m@github.com/org/repo\x1b[0m",
			wantContains: []string{
				"https://***REDACTED***@github.com/org/repo",
			},
			wantAbsent: []string{ghpTok, "user:", "\x1b"},
		},
		{
			name:   "standalone_secret_tokens_and_pem",
			err:    errors.New("exit status 1"),
			stderr: "tokens: " + ghpTok + " " + fgPAT + " " + pypiTok + " " + awsKey + " " + slackTok + " " + stripeKey + " " + aiKey + "\n" + pemHdr + "\n" + pemBody + "\n" + pemFtr,
			wantContains: []string{
				"ghp_***REDACTED***",
				"github_pat_***REDACTED***",
				"pypi-***REDACTED***",
				"AKIA***REDACTED***",
				"xoxb-***REDACTED***",
				"sk_live_***REDACTED***",
				"sk-proj-***REDACTED***",
				"***REDACTED PEM KEY MATERIAL***",
			},
			wantAbsent: []string{ghpTok, fgPAT, pypiTok, awsKey, slackTok, stripeKey, aiKey, pemBody},
		},
		{
			name:   "ansi_only_stderr_falls_back_to_sanitized_err",
			err:    errors.New("git failed for \x1b[31mhttps://user:" + ghpTok + "@github.com/org/repo\x1b[0m"),
			stderr: "  \x1b[31m\x1b[0m \n",
			wantContains: []string{
				"https://***REDACTED***@github.com/org/repo",
			},
			wantAbsent: []string{ghpTok, "user:", "\x1b"},
		},
		{
			name:      "empty_both",
			err:       nil,
			stderr:    "   \t\n ",
			wantExact: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := FormatGitErrDetail(tc.err, tc.stderr)
			if tc.wantExact != "" || (tc.err == nil && strings.TrimSpace(tc.stderr) == "") {
				if got != tc.wantExact {
					t.Fatalf("FormatGitErrDetail() = %q, want %q", got, tc.wantExact)
				}
				return
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(got, want) {
					t.Errorf("FormatGitErrDetail() = %q, want substring %q", got, want)
				}
			}
			for _, absent := range tc.wantAbsent {
				if strings.Contains(got, absent) {
					t.Errorf("FormatGitErrDetail() leaked %q in %q", absent, got)
				}
			}
		})
	}
}

func TestGitSubprocessErrorsSanitizeStderr(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ghpTok := "ghp_" + "1234567890abcdef1234567890abcdef1234"
	secretURLRef := "https://user:" + ghpTok + "@github.com/org/repo"

	assertSanitizedErr := func(t *testing.T, label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s unexpectedly succeeded", label)
		}
		msg := err.Error()
		if strings.Contains(msg, ghpTok) || strings.Contains(msg, "user:") {
			t.Fatalf("%s error leaked secret/userinfo: %q", label, msg)
		}
		if !strings.Contains(msg, "***REDACTED***") {
			t.Fatalf("%s error missing redaction marker: %q", label, msg)
		}
	}

	// RepoRoot on a non-git directory whose path contains a secret token.
	nonGitSecretDir := filepath.Join(t.TempDir(), "repo-"+ghpTok)
	if mkErr := os.MkdirAll(nonGitSecretDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	_, err := RepoRoot(ctx, nonGitSecretDir)
	if !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(nonGitSecretDir) err = %v, want ErrNotGitRepo", err)
	}
	assertSanitizedErr(t, "RepoRoot", err)

	// wrapGitErr preserves %w error unwrapping while stripping ANSI and redacting secrets.
	baseErr := errors.New("exit status 128")
	wrapped := wrapGitErr("inspect working tree status", baseErr, "\x1b[31mfatal: "+secretURLRef+"\x1b[0m\n")
	if !errors.Is(wrapped, baseErr) {
		t.Fatalf("wrapGitErr did not preserve %%w unwrapping: %v", wrapped)
	}
	if strings.Contains(wrapped.Error(), "\x1b") {
		t.Fatalf("wrapGitErr leaked ANSI escape: %q", wrapped.Error())
	}
	assertSanitizedErr(t, "wrapGitErr", wrapped)

	// ValidateGitRef sanitizes secrets and ANSI in malformed refs.
	badRefErr := ValidateGitRef("-" + ghpTok)
	if !errors.Is(badRefErr, ErrInvalidRef) {
		t.Fatalf("ValidateGitRef(-secret) err = %v, want ErrInvalidRef", badRefErr)
	}
	assertSanitizedErr(t, "ValidateGitRef", badRefErr)
}

func TestSanitizeGitErrTextPlaceholderTokenParity(t *testing.T) {
	t.Parallel()

	// High-entropy tokens whose bodies happen to contain placeholder substrings
	// ("FaKe", "xXxX", "dUmMy", "ExAmPlE") MUST still be redacted by both
	// SanitizeGitErrText and FormatGitErrDetail.
	highEntropyTokens := []struct {
		name   string
		prefix string
		body   string
	}{
		{
			name:   "ghp_with_FaKe",
			prefix: "ghp_",
			body:   "9a8b7c6d5e4fFaKe3g2h1i0j9k8l7m6n5o4p",
		},
		{
			name:   "ghp_with_xXxX",
			prefix: "ghp_",
			body:   "Ab12Cd34Ef56xXxXGh78Ij90Kl12Mn34Op56",
		},
		{
			name:   "github_pat_with_dUmMy",
			prefix: "github_pat_",
			body:   "11A2B3C4D5E6dUmMy7F8G9H0I1J2K3",
		},
		{
			name:   "pypi_with_ExAmPlE",
			prefix: "pypi-",
			body:   "AgEIcHlwaS5vcmcCExAmPlE9k8j7h6g5f4d3s2a1q",
		},
		{
			name:   "stripe_live_with_FaKe",
			prefix: "sk_live_",
			body:   "51AbCdEfFaKeGhIjKlMnOpQr",
		},
		{
			name:   "ai_provider_with_dUmMy",
			prefix: "sk-proj-",
			body:   "9z8y7x6wdUmMy5v4u3t2s1r0q",
		},
	}

	for _, tc := range highEntropyTokens {
		t.Run("redacts_"+tc.name, func(t *testing.T) {
			t.Parallel()
			if IsPlaceholderTokenBody(tc.body) {
				t.Fatalf("IsPlaceholderTokenBody(%q) = true, want false for high-entropy token body", tc.body)
			}
			tok := tc.prefix + tc.body
			raw := "fatal: auth failed for token " + tok + "\n"
			wantMarker := tc.prefix + "***REDACTED***"

			gotSanitized := SanitizeGitErrText(raw)
			if strings.Contains(gotSanitized, tok) || strings.Contains(gotSanitized, tc.body) {
				t.Errorf("SanitizeGitErrText leaked high-entropy token %q in %q", tok, gotSanitized)
			}
			if !strings.Contains(gotSanitized, wantMarker) {
				t.Errorf("SanitizeGitErrText(%q) = %q, want %q", raw, gotSanitized, wantMarker)
			}

			gotDetail := FormatGitErrDetail(errors.New("exit status 128"), raw)
			if strings.Contains(gotDetail, tok) || strings.Contains(gotDetail, tc.body) {
				t.Errorf("FormatGitErrDetail leaked high-entropy token %q in %q", tok, gotDetail)
			}
			if !strings.Contains(gotDetail, wantMarker) {
				t.Errorf("FormatGitErrDetail(%q) = %q, want %q", raw, gotDetail, wantMarker)
			}
		})
	}

	// Genuine low-entropy placeholder tokens MUST remain exempt from redaction.
	placeholders := []struct {
		name  string
		token string
		body  string
	}{
		{
			name:  "ghp_repeated_FAKE",
			token: "ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE",
			body:  "FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE",
		},
		{
			name:  "ghp_your_token_here",
			token: "ghp_your_token_here",
			body:  "your_token_here",
		},
		{
			name:  "github_pat_your_token_here",
			token: "github_pat_your_token_here_placeholder",
			body:  "your_token_here_placeholder",
		},
		{
			name:  "ghp_single_char_repeat",
			token: "ghp_" + strings.Repeat("a", 36),
			body:  strings.Repeat("a", 36),
		},
		{
			name:  "aws_doc_example",
			token: "AKIAIOSFODNN7EXAMPLE",
			body:  "IOSFODNN7EXAMPLE",
		},
	}

	for _, tc := range placeholders {
		t.Run("exempts_"+tc.name, func(t *testing.T) {
			t.Parallel()
			if !IsPlaceholderTokenBody(tc.body) {
				t.Fatalf("IsPlaceholderTokenBody(%q) = false, want true for placeholder body", tc.body)
			}
			raw := "hint: replace " + tc.token + " with a real token"
			if got := SanitizeGitErrText(raw); got != raw {
				t.Errorf("SanitizeGitErrText(%q) = %q, want unchanged placeholder", raw, got)
			}
			if got := FormatGitErrDetail(errors.New("exit status 1"), raw+"\n"); got != raw {
				t.Errorf("FormatGitErrDetail(%q) = %q, want unchanged placeholder", raw, got)
			}
		})
	}

	t.Run("read_only_secret_rule_accessors_defensive_copy", func(t *testing.T) {
		t.Parallel()
		pemHeader := "-----BEGIN " + "RSA PRIVATE KEY-----"
		pemFooter := "-----END " + "RSA PRIVATE KEY-----"
		if !PrivateKeyHeaderRE().MatchString(pemHeader) {
			t.Fatal("PrivateKeyHeaderRE did not match RSA PEM header")
		}
		if !PrivateKeyFooterRE().MatchString(pemFooter) {
			t.Fatal("PrivateKeyFooterRE did not match RSA PEM footer")
		}
		if !URLUserinfoRE().MatchString("https://user:example@example.com/repo.git") {
			t.Fatal("URLUserinfoRE did not match URL with userinfo")
		}
		rules := SecretTokenRules()
		if len(rules) != 7 {
			t.Fatalf("SecretTokenRules() len = %d, want 7", len(rules))
		}
		origRuleID := rules[0].RuleID()
		for i, r := range rules {
			if r.RuleID() == "" || r.Summary() == "" {
				t.Fatalf("rule[%d] missing RuleID or Summary", i)
			}
			if r.RightBoundaryOK("abc", -1) {
				t.Fatalf("rule[%d].RightBoundaryOK rejected negative index failed", i)
			}
		}
		// Mutating returned slice must not mutate shared package state.
		rules[0] = SecretTokenRule{}
		fresh := SecretTokenRules()
		if fresh[0].RuleID() != origRuleID || !fresh[0].HasAnyNeedle("ghp_abc") {
			t.Fatalf("SecretTokenRules() did not return defensive copy: got ruleID=%q", fresh[0].RuleID())
		}
	})
}

func TestStripTerminalControlsSingleLineAndFastPath(t *testing.T) {
	// Single-line control normalization parity: \t, \n, \r, \v, \f, NEL, LS, PS -> ' ',
	// invalid UTF-8 -> U+FFFD, ANSI/C1/OSC/DCS/BiDi stripped.
	in := "a\tb\nc\r\nd\re\vf\fg\x1b[31mK\x1b[0m\x1b]0;title\x07L\xffM"
	wantSingle := "a b c  d e f gKL\ufffdM"
	if got := StripTerminalControlsSingleLine(in); got != wantSingle {
		t.Fatalf("StripTerminalControlsSingleLine() = %q, want %q", got, wantSingle)
	}

	// Multiline preserves LF/TAB and normalizes CRLF -> LF while neutralizing lone CR.
	wantMulti := "a\tb\nc\nd e f gKL\ufffdM"
	if got := StripTerminalControlsMultiline(in); got != wantMulti {
		t.Fatalf("StripTerminalControlsMultiline() = %q, want %q", got, wantMulti)
	}

	// Clean-ASCII zero-allocation fast path.
	cleanSingle := "plain clean ASCII text 0123456789 !@#$%^&*()"
	if got := StripTerminalControlsSingleLine(cleanSingle); got != cleanSingle {
		t.Fatalf("StripTerminalControlsSingleLine(clean) = %q, want %q", got, cleanSingle)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_ = StripTerminalControlsSingleLine(cleanSingle)
	}); allocs != 0 {
		t.Fatalf("StripTerminalControlsSingleLine(clean) allocs = %v, want 0", allocs)
	}

	cleanMulti := "line1\tcol2\nline2\tcol2\n"
	if got := StripTerminalControlsMultiline(cleanMulti); got != cleanMulti {
		t.Fatalf("StripTerminalControlsMultiline(clean) = %q, want %q", got, cleanMulti)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_ = StripTerminalControlsMultiline(cleanMulti)
	}); allocs != 0 {
		t.Fatalf("StripTerminalControlsMultiline(clean) allocs = %v, want 0", allocs)
	}
}

func TestGitRepoHelpersFailClosedOnCancelledCtxAndMissingGit(t *testing.T) {
	dir := initTestRepo(t, "main")

	// 1. Cancelled context must fail closed with context.Canceled (never ErrNotGitRepo, "main", or raw ref).
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := RepoRoot(cancelledCtx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("RepoRoot(cancelled) err = %v, want context.Canceled", err)
	}
	if _, err := InferDefaultBranch(cancelledCtx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("InferDefaultBranch(cancelled) err = %v, want context.Canceled", err)
	}
	if _, err := NormalizeBaseBranchName(cancelledCtx, dir, "main"); !errors.Is(err, context.Canceled) {
		t.Errorf("NormalizeBaseBranchName(cancelled) err = %v, want context.Canceled", err)
	}

	// 2. Missing git executable (PATH="") must fail closed with non-nil error wrapping exec.ErrNotFound (never ErrNotGitRepo, "main", or raw ref).
	t.Setenv("PATH", "")
	ctx := context.Background()

	if _, err := RepoRoot(ctx, dir); err == nil || errors.Is(err, ErrNotGitRepo) {
		t.Errorf("RepoRoot(PATH=\"\") err = %v, want fail-closed exec error (not ErrNotGitRepo)", err)
	}
	if _, err := InferDefaultBranch(ctx, dir); err == nil || errors.Is(err, ErrNotGitRepo) {
		t.Errorf("InferDefaultBranch(PATH=\"\") err = %v, want fail-closed exec error (not ErrNotGitRepo)", err)
	}
	if _, err := NormalizeBaseBranchName(ctx, dir, "main"); err == nil {
		t.Errorf("NormalizeBaseBranchName(PATH=\"\") expected fail-closed error, got nil")
	}
}

func writeFakeGit(t *testing.T, dir string) string {
	t.Helper()
	name := "git"
	content := "#!/bin/sh\necho fake-git-invoked >&2\nexit 99\n"
	mode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		name = "git.cmd"
		content = "@echo fake-git-invoked 1>&2\r\n@exit /b 99\r\n"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveGitExecutableCacheAndPathInvalidation(t *testing.T) {
	// Uses t.Setenv; intentionally NOT parallel.
	realGit, err := ResolveGitExecutable()
	if err != nil {
		t.Fatalf("ResolveGitExecutable(real PATH) failed: %v", err)
	}
	if realGit == "" {
		t.Fatal("ResolveGitExecutable(real PATH) returned empty path")
	}
	// Second call hits cache and returns identical path.
	if again, err := ResolveGitExecutable(); err != nil || again != realGit {
		t.Fatalf("ResolveGitExecutable(cache hit) = (%q, %v), want (%q, nil)", again, err, realGit)
	}

	// PATH invalidation resolves a new executable when PATH changes.
	dirA := t.TempDir()
	fakeA := writeFakeGit(t, dirA)
	t.Setenv("PATH", dirA)
	gotA, err := ResolveGitExecutable()
	if err != nil {
		t.Fatalf("ResolveGitExecutable(dirA) failed: %v", err)
	}
	if filepath.Clean(gotA) != filepath.Clean(fakeA) {
		t.Fatalf("ResolveGitExecutable(dirA) = %q, want %q", gotA, fakeA)
	}

	// PATHEXT invalidation uses a distinct cache key.
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD;.MALDREKTEST")
	gitExeCacheMu.RLock()
	beforeKeyCount := len(gitExeCache)
	gitExeCacheMu.RUnlock()
	gotAExt, err := ResolveGitExecutable()
	if err != nil || filepath.Clean(gotAExt) != filepath.Clean(fakeA) {
		t.Fatalf("ResolveGitExecutable(dirA+PATHEXT) = (%q, %v), want (%q, nil)", gotAExt, err, fakeA)
	}
	gitExeCacheMu.RLock()
	afterKeyCount := len(gitExeCache)
	gitExeCacheMu.RUnlock()
	if afterKeyCount < beforeKeyCount {
		t.Fatalf("cache shrank unexpectedly from %d to %d on single PATHEXT change", beforeKeyCount, afterKeyCount)
	}

	// PATH="" returns exec.ErrNotFound and is never cached.
	t.Setenv("PATH", "")
	if got, err := ResolveGitExecutable(); !errors.Is(err, exec.ErrNotFound) || got != "" {
		t.Fatalf("ResolveGitExecutable(PATH=\"\") = (%q, %v), want (\"\", exec.ErrNotFound)", got, err)
	}
	t.Setenv("PATH", dirA)
	if got, err := ResolveGitExecutable(); err != nil || filepath.Clean(got) != filepath.Clean(fakeA) {
		t.Fatalf("ResolveGitExecutable(restored dirA) = (%q, %v), want (%q, nil)", got, err, fakeA)
	}

	// Cache bounding clears map when reaching maxGitExeCacheEntries.
	dirB := t.TempDir()
	fakeB := writeFakeGit(t, dirB)
	for i := range maxGitExeCacheEntries + 5 {
		t.Setenv("PATHEXT", fmt.Sprintf(".COM;.EXE;.BAT;.CMD;.C%d", i))
		t.Setenv("PATH", dirB)
		if got, err := ResolveGitExecutable(); err != nil || filepath.Clean(got) != filepath.Clean(fakeB) {
			t.Fatalf("ResolveGitExecutable(bound iter %d) = (%q, %v), want (%q, nil)", i, got, err, fakeB)
		}
	}
	gitExeCacheMu.RLock()
	boundedSize := len(gitExeCache)
	gitExeCacheMu.RUnlock()
	if boundedSize > maxGitExeCacheEntries {
		t.Fatalf("gitExeCache size = %d, exceeds maxGitExeCacheEntries (%d)", boundedSize, maxGitExeCacheEntries)
	}

	// Concurrent reads/writes are race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if got, err := ResolveGitExecutable(); err != nil || got == "" {
					t.Errorf("concurrent ResolveGitExecutable() = (%q, %v)", got, err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestRepoRootAndInferDefaultBranchPureFSFastPaths(t *testing.T) {
	// Uses t.Setenv for 0-spawn verification and env override tests; intentionally NOT parallel.
	ctx := context.Background()

	// 1. Standard repo + nested subdir + linked worktree.
	repo := initTestRepo(t, "main")
	sub := filepath.Join(repo, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(t.TempDir(), "wt")
	if res, err := RunGit(ctx, repo, "worktree", "add", "-b", "feat/wt", wtDir); err != nil {
		t.Fatalf("git worktree add failed: %v (%s)", err, res.Stderr)
	}
	bareDir := filepath.Join(t.TempDir(), "bare.git")
	if res, err := RunGit(ctx, t.TempDir(), "init", "--bare", bareDir); err != nil {
		t.Fatalf("git init --bare failed: %v (%s)", err, res.Stderr)
	}
	nonGit := t.TempDir()

	// Write a valid dangling origin/HEAD symref (case-insensitive REF: prefix) in repo.
	originDir := filepath.Join(repo, ".git", "refs", "remotes", "origin")
	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(originDir, "HEAD"), []byte("REF: refs/remotes/origin/release/next\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	wantWT, err := filepath.EvalSymlinks(wtDir)
	if err != nil {
		t.Fatal(err)
	}

	// Verify 0-spawn pure-FS fast paths using a fake git binary that fails with exit 99 if invoked.
	origPATH := os.Getenv("PATH")
	fakeBinDir := t.TempDir()
	writeFakeGit(t, fakeBinDir)
	t.Setenv("PATH", fakeBinDir)

	if _, err := RepoRoot(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(nonGit, 0-spawn) err = %v, want ErrNotGitRepo", err)
	}
	if _, err := InferDefaultBranch(ctx, nonGit); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("InferDefaultBranch(nonGit, 0-spawn) err = %v, want ErrNotGitRepo", err)
	}
	if _, err := RepoRoot(ctx, bareDir); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(bare, 0-spawn) err = %v, want ErrNotGitRepo", err)
	}
	if _, err := InferDefaultBranch(ctx, bareDir); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("InferDefaultBranch(bare, 0-spawn) err = %v, want ErrNotGitRepo", err)
	}
	if got, err := RepoRoot(ctx, sub); err != nil || got != wantRepo {
		t.Fatalf("RepoRoot(sub, 0-spawn) = (%q, %v), want (%q, nil)", got, err, wantRepo)
	}
	if got, err := RepoRoot(ctx, wtDir); err != nil || got != wantWT {
		t.Fatalf("RepoRoot(wtDir, 0-spawn) = (%q, %v), want (%q, nil)", got, err, wantWT)
	}
	// Dangling valid origin/HEAD symref resolves with 0 spawns for both repo and linked worktree.
	if got, err := InferDefaultBranch(ctx, repo); err != nil || got != "release/next" {
		t.Fatalf("InferDefaultBranch(repo dangling origin/HEAD, 0-spawn) = (%q, %v), want (release/next, nil)", got, err)
	}
	if got, err := InferDefaultBranch(ctx, wtDir); err != nil || got != "release/next" {
		t.Fatalf("InferDefaultBranch(wtDir dangling origin/HEAD, 0-spawn) = (%q, %v), want (release/next, nil)", got, err)
	}

	// Symlinked directories resolve through the target path with 0 spawns.
	t.Run("symlinks", func(t *testing.T) {
		subLink := filepath.Join(nonGit, "link-to-sub")
		if err := os.Symlink(sub, subLink); err != nil {
			t.Skipf("os.Symlink(subLink) unavailable: %v", err)
		}
		if got, err := RepoRoot(ctx, subLink); err != nil || got != wantRepo {
			t.Fatalf("RepoRoot(subLink, 0-spawn) = (%q, %v), want (%q, nil)", got, err, wantRepo)
		}
		if got, err := InferDefaultBranch(ctx, subLink); err != nil || got != "release/next" {
			t.Fatalf("InferDefaultBranch(subLink, 0-spawn) = (%q, %v), want (release/next, nil)", got, err)
		}

		extLink := filepath.Join(repo, "link-to-ext")
		if err := os.Symlink(nonGit, extLink); err != nil {
			t.Skipf("os.Symlink(extLink) unavailable: %v", err)
		}
		if _, err := RepoRoot(ctx, extLink); !errors.Is(err, ErrNotGitRepo) {
			t.Fatalf("RepoRoot(extLink, 0-spawn) err = %v, want ErrNotGitRepo", err)
		}
		if _, err := InferDefaultBranch(ctx, extLink); !errors.Is(err, ErrNotGitRepo) {
			t.Fatalf("InferDefaultBranch(extLink, 0-spawn) err = %v, want ErrNotGitRepo", err)
		}
	})

	// Cancelled ctx fails closed before pure-FS or spawn.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := RepoRoot(cancelledCtx, repo); !errors.Is(err, context.Canceled) {
		t.Fatalf("RepoRoot(cancelled) err = %v, want context.Canceled", err)
	}
	if _, err := InferDefaultBranch(cancelledCtx, repo); !errors.Is(err, context.Canceled) {
		t.Fatalf("InferDefaultBranch(cancelled) err = %v, want context.Canceled", err)
	}

	// Restore real PATH for fallback tests (inside .git/, invalid origin/HEAD, GIT_DIR override).
	t.Setenv("PATH", origPATH)

	// Inside .git/ falls back to git and returns ErrNotGitRepo.
	dotGitDir := filepath.Join(repo, ".git")
	if _, err := RepoRoot(ctx, dotGitDir); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RepoRoot(.git) err = %v, want ErrNotGitRepo", err)
	}
	if _, err := InferDefaultBranch(ctx, dotGitDir); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("InferDefaultBranch(.git) err = %v, want ErrNotGitRepo", err)
	}

	// Invalid dot-prefixed origin/HEAD falls back to 1-spawn for-each-ref -> local "main".
	if err := os.WriteFile(filepath.Join(originDir, "HEAD"), []byte("ref: refs/remotes/origin/.hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := InferDefaultBranch(ctx, repo); err != nil || got != "main" {
		t.Fatalf("InferDefaultBranch(.hidden origin/HEAD) = (%q, %v), want (main, nil)", got, err)
	}

	// Env override (GIT_DIR/GIT_WORK_TREE) bypasses pure-FS fast path.
	otherRepo := initTestRepo(t, "master")
	t.Setenv("GIT_DIR", filepath.Join(otherRepo, ".git"))
	t.Setenv("GIT_WORK_TREE", nonGit)
	wantNonGit, err := filepath.EvalSymlinks(nonGit)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := RepoRoot(ctx, nonGit); err != nil {
		t.Fatalf("RepoRoot(nonGit with GIT_DIR override) failed: %v", err)
	} else if gotResolved, _ := filepath.EvalSymlinks(got); gotResolved != wantNonGit {
		t.Fatalf("RepoRoot(nonGit with GIT_DIR override) = %q, want %q", gotResolved, wantNonGit)
	}
	if got, err := InferDefaultBranch(ctx, nonGit); err != nil || got != "master" {
		t.Fatalf("InferDefaultBranch(nonGit with GIT_DIR override) = (%q, %v), want (master, nil)", got, err)
	}
}

func TestListLinkedWorktreesPureFS(t *testing.T) {
	t.Parallel()

	t.Run("non_git_and_no_worktrees_dir", func(t *testing.T) {
		nonGit := t.TempDir()
		entries, err := ListLinkedWorktreesPureFS(nonGit)
		if err != nil || len(entries) != 0 {
			t.Fatalf("nonGit = (%+v, %v), want (nil, nil)", entries, err)
		}

		repo := t.TempDir()
		testutil.WriteMinimalGitDirPureFS(t, repo, "main")
		entries, err = ListLinkedWorktreesPureFS(repo)
		if err != nil || len(entries) != 0 {
			t.Fatalf("no worktrees dir = (%+v, %v), want (nil, nil)", entries, err)
		}
	})

	t.Run("active_missing_locked_malformed_and_symlink", func(t *testing.T) {
		base := t.TempDir()
		repo := filepath.Join(base, "repo")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		testutil.WriteMinimalGitDirPureFS(t, repo, "main")
		wtAdminRoot := filepath.Join(repo, ".git", "worktrees")
		if err := os.MkdirAll(wtAdminRoot, 0o755); err != nil {
			t.Fatal(err)
		}

		// 1. Active worktree with branch + relative gitdir.
		activeWT := filepath.Join(base, "wt-active")
		if err := os.MkdirAll(activeWT, 0o755); err != nil {
			t.Fatal(err)
		}
		activeGitFile := filepath.Join(activeWT, ".git")
		if err := os.WriteFile(activeGitFile, []byte("gitdir: ../repo/.git/worktrees/a-active\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		activeAdmin := filepath.Join(wtAdminRoot, "a-active")
		if err := os.MkdirAll(activeAdmin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(activeAdmin, "gitdir"), []byte(activeGitFile+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(activeAdmin, "HEAD"), []byte("ref: refs/heads/feat/live\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// 2. Missing + locked worktree with detached HEAD.
		missingAdmin := filepath.Join(wtAdminRoot, "b-missing")
		if err := os.MkdirAll(missingAdmin, 0o755); err != nil {
			t.Fatal(err)
		}
		missingWT := filepath.Join(base, "wt-gone")
		if err := os.WriteFile(filepath.Join(missingAdmin, "gitdir"), []byte(filepath.Join(missingWT, ".git")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(missingAdmin, "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(missingAdmin, "locked"), []byte("removable media\nsecond line\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// 3. Malformed worktree (missing gitdir file).
		malformedAdmin := filepath.Join(wtAdminRoot, "c-malformed")
		if err := os.MkdirAll(malformedAdmin, 0o755); err != nil {
			t.Fatal(err)
		}

		// 4. Non-dir file and symlink dir should be skipped.
		if err := os.WriteFile(filepath.Join(wtAdminRoot, "d-file"), []byte("skip"), 0o644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			outside := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(wtAdminRoot, "e-symlink")); err != nil {
				t.Fatal(err)
			}
		}

		entries, err := ListLinkedWorktreesPureFS(repo)
		if err != nil {
			t.Fatalf("ListLinkedWorktreesPureFS failed: %v", err)
		}
		if len(entries) != 3 {
			t.Fatalf("got %d entries, want 3: %+v", len(entries), entries)
		}

		e0 := entries[0]
		if e0.Name != "a-active" || e0.Branch != "feat/live" || e0.Missing || e0.Locked || e0.Malformed {
			t.Fatalf("entry[0] unexpected: %+v", e0)
		}
		if gotResolved, _ := filepath.EvalSymlinks(e0.WorktreeDir); gotResolved == "" {
			t.Fatalf("entry[0].WorktreeDir not resolved: %q", e0.WorktreeDir)
		}

		e1 := entries[1]
		if e1.Name != "b-missing" || e1.Branch != "" || !e1.Missing || !e1.Locked || e1.LockReason != "removable media" || e1.Malformed {
			t.Fatalf("entry[1] unexpected: %+v", e1)
		}

		e2 := entries[2]
		if e2.Name != "c-malformed" || !e2.Malformed {
			t.Fatalf("entry[2] unexpected: %+v", e2)
		}
	})
}

func TestIsGitIgnorecasePureFSAndFallbacks(t *testing.T) {
	// Uses t.Setenv for 0-spawn verification and GIT_CONFIG_* fallback tests; intentionally NOT parallel.
	ctx := context.Background()

	t.Run("parser_cases", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
			wantVal bool
			wantDef bool
		}{
			{"explicit_true", "[core]\n\tignorecase = true\n", true, true},
			{"explicit_false", "[core]\n\tignorecase = false\n", false, true},
			{"last_wins", "[core]\n\tignorecase = true\n\tignorecase = no\n", false, true},
			{"trailing_comment", "[CORE] # header comment\n\tIgnoreCase = On ; inline\n", true, true},
			{"numeric_zero", "[core]\n\tignorecase = 0\n", false, true},
			{"numeric_one", "[core]\n\tignorecase = 1\n", true, true},
			{"bare_key_true", "[core]\n\tignorecase\n", true, true},
			{"bare_key_comment", "[core]\n\tignorecase # bare\n", true, true},
			{"absent_not_definitive", "[core]\n\tfilemode = true\n", false, false},
			{"include_bails", "[core]\n\tignorecase = true\n[include]\n\tpath = extra\n", false, false},
			{"includeif_bails", "[core]\n\tignorecase = true\n[includeIf \"gitdir:foo/\"]\n\tpath = extra\n", false, false},
			{"extensions_bails", "[core]\n\tignorecase = true\n[extensions]\n\tworktreeConfig = true\n", false, false},
			{"malformed_header_bails", "[core\n\tignorecase = true\n", false, false},
			{"continuation_bails", "[core]\n\tignorecase = true\\\n\tfoo\n", false, false},
			{"quoted_val_bails", "[core]\n\tignorecase = \"true\"\n", false, false},
			{"unrecognized_val_bails", "[core]\n\tignorecase = maybe\n", false, false},
			{"other_section_ignored", "[other]\n\tignorecase = true\n[core]\n\tignorecase = false\n", false, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gotVal, gotDef := parseCoreIgnorecasePureFS(tc.content)
				if gotVal != tc.wantVal || gotDef != tc.wantDef {
					t.Fatalf("parseCoreIgnorecasePureFS(%q) = (%v, %v), want (%v, %v)", tc.content, gotVal, gotDef, tc.wantVal, tc.wantDef)
				}
			})
		}
	})

	repo := initTestRepo(t, "main")
	cfgPath := filepath.Join(repo, ".git", "config")
	origCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, append(append([]byte{}, origCfg...), []byte("\n[core]\n\tignorecase = true\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	// Linked worktree inherits commondir config (0 spawns when config.worktree is absent).
	wtDir := filepath.Join(t.TempDir(), "wt-icase")
	if res, err := RunGit(ctx, repo, "worktree", "add", "-b", "feat/icase", wtDir); err != nil {
		t.Fatalf("git worktree add failed: %v (%s)", err, res.Stderr)
	}

	origPATH := os.Getenv("PATH")
	fakeBinDir := t.TempDir()
	writeFakeGit(t, fakeBinDir)
	t.Setenv("PATH", fakeBinDir)

	if !IsGitIgnorecase(ctx, repo) {
		t.Fatalf("IsGitIgnorecase(repo, 0-spawn) = false, want true")
	}
	if !IsGitIgnorecase(ctx, wtDir) {
		t.Fatalf("IsGitIgnorecase(wtDir, 0-spawn) = false, want true")
	}

	// Change to false and verify 0-spawn returns false.
	if err := os.WriteFile(cfgPath, append(append([]byte{}, origCfg...), []byte("\n[core]\n\tignorecase = false\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsGitIgnorecase(ctx, repo) {
		t.Fatalf("IsGitIgnorecase(repo=false, 0-spawn) = true, want false")
	}

	// Restore real PATH for fallback paths.
	t.Setenv("PATH", origPATH)

	// config.worktree overrides commondir config (when extensions.worktreeConfig is enabled).
	if _, err := RunGit(ctx, repo, "config", "extensions.worktreeConfig", "true"); err != nil {
		t.Fatal(err)
	}
	wtCtrl := ResolveGitControlDirsPureFS(wtDir)
	if err := os.WriteFile(filepath.Join(wtCtrl.GitDir, "config.worktree"), []byte("[core]\n\tignorecase = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsGitIgnorecase(ctx, wtDir) {
		t.Fatalf("IsGitIgnorecase(wtDir with config.worktree=true) = false, want true")
	}

	// GIT_CONFIG_* env override bypasses pure-FS scan.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.ignorecase")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	if !IsGitIgnorecase(ctx, repo) {
		t.Fatalf("IsGitIgnorecase(repo with GIT_CONFIG_COUNT override=true) = false, want true")
	}
}

func TestResolveCurrentBranchPureFSAndCurrentBranchFastPath(t *testing.T) {
	// Uses t.Setenv for 0-spawn verification; intentionally NOT parallel.
	ctx := context.Background()

	repo := initTestRepo(t, "main")
	wtDir := filepath.Join(t.TempDir(), "wt-branch")
	if res, err := RunGit(ctx, repo, "worktree", "add", "-b", "feat/wt-branch", wtDir); err != nil {
		t.Fatalf("git worktree add failed: %v (%s)", err, res.Stderr)
	}
	wantRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	wantWT, err := filepath.EvalSymlinks(wtDir)
	if err != nil {
		t.Fatal(err)
	}

	// Packed-refs branch repo.
	packedRepo := initTestRepo(t, "main")
	if _, err := RunGit(ctx, packedRepo, "pack-refs", "--all", "--prune"); err != nil {
		t.Fatal(err)
	}

	// Detached HEAD repo.
	detachedRepo := initTestRepo(t, "main")
	detachedSHA, err := HeadSHA(ctx, detachedRepo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, detachedRepo, "checkout", "--detach", detachedSHA); err != nil {
		t.Fatal(err)
	}

	// Unborn repo.
	unbornRepo := t.TempDir()
	testutil.CloneGitRepo(t, unbornRepo, "feat/unborn")
	wantUnborn, err := filepath.EvalSymlinks(unbornRepo)
	if err != nil {
		t.Fatal(err)
	}

	// Evil/C1 repos.
	evilRepo := initTestRepo(t, "main")
	evilSHA, err := HeadSHA(ctx, evilRepo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilRepo, ".git", "refs", "heads", "-evil"), []byte(evilSHA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilRepo, ".git", "HEAD"), []byte("ref: refs/heads/-evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Reftable sentinel repo.
	reftableRepo := initTestRepo(t, "main")
	if err := os.MkdirAll(filepath.Join(reftableRepo, ".git", "reftable"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantReftable, err := filepath.EvalSymlinks(reftableRepo)
	if err != nil {
		t.Fatal(err)
	}

	// Verify 0-spawn fast paths via fake git.
	origPATH := os.Getenv("PATH")
	fakeBinDir := t.TempDir()
	writeFakeGit(t, fakeBinDir)
	t.Setenv("PATH", fakeBinDir)

	if root, br := ResolveCurrentBranchPureFS(repo); root != wantRepo || br != "main" {
		t.Fatalf("ResolveCurrentBranchPureFS(repo) = (%q, %q), want (%q, main)", root, br, wantRepo)
	}
	if root, br := ResolveCurrentBranchPureFS(wtDir); root != wantWT || br != "feat/wt-branch" {
		t.Fatalf("ResolveCurrentBranchPureFS(wtDir) = (%q, %q), want (%q, feat/wt-branch)", root, br, wantWT)
	}
	if root, br := ResolveCurrentBranchPureFS(unbornRepo); root != wantUnborn || br != "feat/unborn" {
		t.Fatalf("ResolveCurrentBranchPureFS(unborn) = (%q, %q), want (%q, feat/unborn)", root, br, wantUnborn)
	}
	if root, br := ResolveCurrentBranchPureFS(detachedRepo); root == "" || br != "" {
		t.Fatalf("ResolveCurrentBranchPureFS(detached) = (%q, %q), want (root, \"\")", root, br)
	}
	if root, br := ResolveCurrentBranchPureFS(evilRepo); root == "" || br != "" {
		t.Fatalf("ResolveCurrentBranchPureFS(-evil) = (%q, %q), want (root, \"\")", root, br)
	}
	if root, br := ResolveCurrentBranchPureFS(reftableRepo); root != wantReftable || br != "" {
		t.Fatalf("ResolveCurrentBranchPureFS(reftable) = (%q, %q), want (%q, \"\")", root, br, wantReftable)
	}

	if br, err := CurrentBranch(ctx, repo); err != nil || br != "main" {
		t.Fatalf("CurrentBranch(repo, 0-spawn) = (%q, %v), want (main, nil)", br, err)
	}
	if br, err := CurrentBranch(ctx, packedRepo); err != nil || br != "main" {
		t.Fatalf("CurrentBranch(packedRepo, 0-spawn) = (%q, %v), want (main, nil)", br, err)
	}
	if br, err := CurrentBranch(ctx, wtDir); err != nil || br != "feat/wt-branch" {
		t.Fatalf("CurrentBranch(wtDir, 0-spawn) = (%q, %v), want (feat/wt-branch, nil)", br, err)
	}
	if br, err := CurrentBranch(ctx, detachedRepo); err != nil || br != "HEAD" {
		t.Fatalf("CurrentBranch(detached, 0-spawn) = (%q, %v), want (HEAD, nil)", br, err)
	}
	if _, err := CurrentBranch(ctx, evilRepo); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("CurrentBranch(-evil, 0-spawn) err = %v, want ErrInvalidRef", err)
	}

	// Cancelled ctx fails closed.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := CurrentBranch(cancelledCtx, repo); !errors.Is(err, context.Canceled) {
		t.Fatalf("CurrentBranch(cancelled) err = %v, want context.Canceled", err)
	}

	// Missing git fails closed.
	t.Setenv("PATH", "")
	if _, err := CurrentBranch(ctx, repo); err == nil {
		t.Fatalf("CurrentBranch(PATH=\"\") expected fail-closed exec error, got nil")
	}

	// Restore real PATH for unborn and reftable fallback behavior.
	t.Setenv("PATH", origPATH)
	if _, err := CurrentBranch(ctx, unbornRepo); err == nil {
		t.Fatalf("CurrentBranch(unbornRepo) expected error from git rev-parse fallback, got nil")
	}
}

func TestBatchResolveRefsSuccessFallbackAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	repo := initTestRepo(t, "main")
	sha1, err := HeadSHA(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	testutil.SetBranchPureFS(t, repo, "feat/second")
	testutil.CommitFile(t, repo, "second.txt", "two\n", "second commit")
	sha2, err := HeadSHA(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunGit(ctx, repo, "tag", "-a", "v1-ann", "-m", "annotated", sha1); err != nil {
		t.Fatal(err)
	}

	// Empty refs returns (nil, true, nil).
	if got, ok, err := BatchResolveRefs(ctx, repo); err != nil || !ok || got != nil {
		t.Fatalf("BatchResolveRefs(empty) = (%v, %v, %v), want (nil, true, nil)", got, ok, err)
	}

	// 2-ref batch.
	got2, ok, err := BatchResolveRefs(ctx, repo, "main", "feat/second")
	if err != nil || !ok || !slices.Equal(got2, []string{sha1, sha2}) {
		t.Fatalf("BatchResolveRefs(2 refs) = (%v, %v, %v), want ([%s %s], true, nil)", got2, ok, err, sha1, sha2)
	}

	// 3-ref batch including annotated tag peeled to commit.
	got3, ok, err := BatchResolveRefs(ctx, repo, "main", "v1-ann", "HEAD")
	if err != nil || !ok || !slices.Equal(got3, []string{sha1, sha1, sha2}) {
		t.Fatalf("BatchResolveRefs(3 refs) = (%v, %v, %v), want ([%s %s %s], true, nil)", got3, ok, err, sha1, sha1, sha2)
	}

	// Non-fatal miss returns (nil, false, nil).
	if got, ok, err := BatchResolveRefs(ctx, repo, "main", "refs/heads/does-not-exist"); err != nil || ok || got != nil {
		t.Fatalf("BatchResolveRefs(missing) = (%v, %v, %v), want (nil, false, nil)", got, ok, err)
	}

	// Invalid ref fails closed with ErrInvalidRef.
	if _, ok, err := BatchResolveRefs(ctx, repo, "main", "--bad"); !errors.Is(err, ErrInvalidRef) || ok {
		t.Fatalf("BatchResolveRefs(invalid) = (ok=%v, err=%v), want (false, ErrInvalidRef)", ok, err)
	}

	// Cancelled context fails closed.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok, err := BatchResolveRefs(cancelledCtx, repo, "main"); !errors.Is(err, context.Canceled) || ok {
		t.Fatalf("BatchResolveRefs(cancelled) = (ok=%v, err=%v), want (false, context.Canceled)", ok, err)
	}
}

func TestHasGitDirEnvOverrideAndGitCommonDirFallbackEnv(t *testing.T) {
	// Uses t.Setenv; intentionally NOT parallel.
	overrideVars := []string{
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_COMMON_DIR",
		"GIT_CEILING_DIRECTORIES",
	}
	t.Run("env_detection", func(t *testing.T) {
		for _, k := range overrideVars {
			t.Setenv(k, "")
		}
		if HasGitDirEnvOverride() {
			t.Fatalf("HasGitDirEnvOverride() = true with all override vars empty, want false")
		}
		for _, k := range overrideVars {
			t.Run("detects_"+k, func(t *testing.T) {
				t.Setenv(k, "/tmp/override")
				if !HasGitDirEnvOverride() {
					t.Fatalf("HasGitDirEnvOverride() = false with %s set, want true", k)
				}
			})
		}
	})

	// Verify GIT_COMMON_DIR bypasses the pure-FS fast path for both CurrentBranch and RepoRoot.
	ctx := context.Background()
	repo := initTestRepo(t, "main")
	otherRepo := initTestRepo(t, "main")
	nonGit := t.TempDir()

	// Use fake git to prove GIT_COMMON_DIR actually invokes git rather than returning pure-FS result.
	origPATH := os.Getenv("PATH")
	fakeBinDir := t.TempDir()
	writeFakeGit(t, fakeBinDir)
	t.Setenv("PATH", fakeBinDir)
	t.Setenv("GIT_COMMON_DIR", filepath.Join(otherRepo, ".git"))

	if _, err := CurrentBranch(ctx, repo); err == nil || !strings.Contains(err.Error(), "fake-git-invoked") {
		t.Fatalf("CurrentBranch(GIT_COMMON_DIR with fake git) err = %v, want fake-git-invoked fallback", err)
	}
	if _, err := RepoRoot(ctx, nonGit); err == nil || !strings.Contains(err.Error(), "fake-git-invoked") {
		t.Fatalf("RepoRoot(GIT_COMMON_DIR with fake git) err = %v, want fake-git-invoked fallback", err)
	}

	// Restore real git and verify GIT_COMMON_DIR fallback returns real git output.
	t.Setenv("PATH", origPATH)
	t.Setenv("GIT_COMMON_DIR", filepath.Join(otherRepo, ".git"))
	br, err := CurrentBranch(ctx, repo)
	if err != nil {
		t.Fatalf("CurrentBranch(GIT_COMMON_DIR with real git) failed: %v", err)
	}
	if br != "main" {
		t.Fatalf("CurrentBranch(GIT_COMMON_DIR with real git) = %q, want main", br)
	}
}
