package gitutil_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
)

func canonicalTestDir(t *testing.T, p string) string {
	t.Helper()
	resolved, err := fsutil.ResolveDirStrictCycles(p)
	if err != nil {
		t.Fatalf("ResolveDirStrictCycles(%q): %v", p, err)
	}
	return resolved
}

func TestResolveGitControlDirsPureFS_StandardRepo(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "apps", "api")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	wantRoot := canonicalTestDir(t, repo)
	wantGitDir := filepath.Join(wantRoot, ".git")

	for _, start := range []string{repo, sub} {
		got := gitutil.ResolveGitControlDirsPureFS(start)
		if got.GitRoot != wantRoot {
			t.Errorf("start=%q GitRoot = %q, want %q", start, got.GitRoot, wantRoot)
		}
		if got.GitDir != wantGitDir {
			t.Errorf("start=%q GitDir = %q, want %q", start, got.GitDir, wantGitDir)
		}
		if got.GitCommonDir != "" {
			t.Errorf("start=%q GitCommonDir = %q, want empty", start, got.GitCommonDir)
		}
	}
}

func TestResolveGitControlDirsPureFS_LinkedWorktreeAndMonorepoSubproject(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	mainRepo := filepath.Join(base, "main-repo")
	mainGit := filepath.Join(mainRepo, ".git")
	wtGitDir := filepath.Join(mainGit, "worktrees", "swarm-1")
	wtRoot := filepath.Join(base, "wt-swarm-1")
	wtSub := filepath.Join(wtRoot, "packages", "core")

	for _, d := range []string{wtGitDir, wtSub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantWtRoot := canonicalTestDir(t, wtRoot)
	wantWtGit := canonicalTestDir(t, wtGitDir)
	wantCommon := canonicalTestDir(t, mainGit)

	for _, start := range []string{wtRoot, wtSub} {
		got := gitutil.ResolveGitControlDirsPureFS(start)
		if got.GitRoot != wantWtRoot {
			t.Errorf("start=%q GitRoot = %q, want %q", start, got.GitRoot, wantWtRoot)
		}
		if got.GitDir != wantWtGit {
			t.Errorf("start=%q GitDir = %q, want %q", start, got.GitDir, wantWtGit)
		}
		if got.GitCommonDir != wantCommon {
			t.Errorf("start=%q GitCommonDir = %q, want %q", start, got.GitCommonDir, wantCommon)
		}
	}
}

func TestResolveGitControlDirsPureFS_RelativeGitdirPointer(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	mainGit := filepath.Join(base, "repo", ".git")
	wtGitDir := filepath.Join(mainGit, "worktrees", "rel-wt")
	wtRoot := filepath.Join(base, "rel-wt")

	for _, d := range []string{wtGitDir, wtRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: ../repo/.git/worktrees/rel-wt\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
	if got.GitRoot != canonicalTestDir(t, wtRoot) {
		t.Errorf("GitRoot = %q, want %q", got.GitRoot, canonicalTestDir(t, wtRoot))
	}
	if got.GitDir != canonicalTestDir(t, wtGitDir) {
		t.Errorf("GitDir = %q, want %q", got.GitDir, canonicalTestDir(t, wtGitDir))
	}
	if got.GitCommonDir != canonicalTestDir(t, mainGit) {
		t.Errorf("GitCommonDir = %q, want %q", got.GitCommonDir, canonicalTestDir(t, mainGit))
	}
}

func TestResolveGitControlDirsPureFS_SubmoduleHasEmptyCommonDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	modGitDir := filepath.Join(base, "super", ".git", "modules", "sub")
	subRoot := filepath.Join(base, "super", "sub")
	for _, d := range []string{modGitDir, subRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(subRoot, ".git"), []byte("gitdir: ../.git/modules/sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := gitutil.ResolveGitControlDirsPureFS(subRoot)
	if got.GitRoot != canonicalTestDir(t, subRoot) {
		t.Errorf("GitRoot = %q, want %q", got.GitRoot, canonicalTestDir(t, subRoot))
	}
	if got.GitDir != canonicalTestDir(t, modGitDir) {
		t.Errorf("GitDir = %q, want %q", got.GitDir, canonicalTestDir(t, modGitDir))
	}
	if got.GitCommonDir != "" {
		t.Errorf("Submodule GitCommonDir = %q, want empty", got.GitCommonDir)
	}
}

func TestResolveGitControlDirsPureFS_NonGitAndEmpty(t *testing.T) {
	t.Parallel()
	if got := gitutil.ResolveGitControlDirsPureFS(""); got != (gitutil.GitControlDirs{}) {
		t.Errorf("empty startDir returned %+v", got)
	}
	if got := gitutil.ResolveGitControlDirsPureFS(t.TempDir()); got != (gitutil.GitControlDirs{}) {
		t.Errorf("non-git dir returned %+v", got)
	}
	if got := gitutil.ResolveGitControlDirsPureFS(filepath.Join(t.TempDir(), "does-not-exist")); got != (gitutil.GitControlDirs{}) {
		t.Errorf("non-existent dir returned %+v", got)
	}
}

func TestResolveGitControlDirsPureFS_SymlinkAndOversizedRefusal(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}

	t.Run("symlink .git marker refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		realGit := filepath.Join(base, "real.git")
		if err := os.MkdirAll(realGit, 0o755); err != nil {
			t.Fatal(err)
		}
		repo := filepath.Join(base, "repo")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realGit, filepath.Join(repo, ".git")); err != nil {
			t.Fatal(err)
		}
		if got := gitutil.ResolveGitControlDirsPureFS(repo); got != (gitutil.GitControlDirs{}) {
			t.Errorf("expected symlink .git to be refused, got %+v", got)
		}
	})

	t.Run("symlink commondir refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		mainGit := filepath.Join(base, "main", ".git")
		wtGitDir := filepath.Join(mainGit, "worktrees", "wt1")
		wtRoot := filepath.Join(base, "wt1")
		for _, d := range []string{wtGitDir, wtRoot} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		target := filepath.Join(base, "commondir-target")
		if err := os.WriteFile(target, []byte("../..\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(wtGitDir, "commondir")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
		if got.GitCommonDir != "" {
			t.Errorf("expected symlink commondir to be refused, got %q", got.GitCommonDir)
		}
	})

	t.Run("symlink cycle in gitdir refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		loopA := filepath.Join(base, "a")
		loopB := filepath.Join(base, "b")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}
		if got := gitutil.ResolveGitPointerDir(base, "a"); got != "" {
			t.Errorf("expected symlink cycle to return empty, got %q", got)
		}
	})

	t.Run("oversized .git pointer file refused", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		huge := "gitdir: " + strings.Repeat("a", gitutil.MaxGitPointerFileBytes+100) + "\n"
		if err := os.WriteFile(filepath.Join(repo, ".git"), []byte(huge), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := gitutil.ResolveGitControlDirsPureFS(repo); got != (gitutil.GitControlDirs{}) {
			t.Errorf("expected oversized .git pointer to be refused, got %+v", got)
		}
	})
}

func TestReadBoundedGitPointerLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/feat/item8\r\nsecond-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	line, ok := gitutil.ReadBoundedGitPointerLine(dir, "HEAD")
	if !ok || line != "ref: refs/heads/feat/item8" {
		t.Errorf("ReadBoundedGitPointerLine = (%q, %v), want (%q, true)", line, ok, "ref: refs/heads/feat/item8")
	}
	if _, ok := gitutil.ReadBoundedGitPointerLine(dir, "MISSING"); ok {
		t.Error("expected missing file to return ok=false")
	}
	if _, ok := gitutil.ReadBoundedGitPointerLine("", "HEAD"); ok {
		t.Error("expected empty dir to return ok=false")
	}
	if _, ok := gitutil.ReadBoundedGitPointerLine(dir, ""); ok {
		t.Error("expected empty fileName to return ok=false")
	}
}

func runGitWT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestResolveGitControlDirsPureFS_BidirectionalWorktreeAndSpoofRefusal(t *testing.T) {
	t.Parallel()

	t.Run("real git worktree add standard repo", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		mainRepo := filepath.Join(base, "main")
		wtRoot := filepath.Join(base, "wt-real")
		if err := os.MkdirAll(mainRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		runGitWT(t, mainRepo, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(mainRepo, "a.txt"), []byte("hi\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitWT(t, mainRepo, "add", "a.txt")
		runGitWT(t, mainRepo, "commit", "-m", "init")
		runGitWT(t, mainRepo, "worktree", "add", "-b", "feat/wt", wtRoot)

		got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
		wantCommon := canonicalTestDir(t, filepath.Join(mainRepo, ".git"))
		if got.GitCommonDir != wantCommon {
			t.Errorf("GitCommonDir = %q, want %q", got.GitCommonDir, wantCommon)
		}
		if got.GitRoot != canonicalTestDir(t, wtRoot) {
			t.Errorf("GitRoot = %q, want %q", got.GitRoot, canonicalTestDir(t, wtRoot))
		}
	})

	t.Run("real git worktree add bare repo", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		seed := filepath.Join(base, "seed")
		bare := filepath.Join(base, "repo.git")
		wtRoot := filepath.Join(base, "wt-bare")
		if err := os.MkdirAll(seed, 0o755); err != nil {
			t.Fatal(err)
		}
		runGitWT(t, seed, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("hi\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitWT(t, seed, "add", "a.txt")
		runGitWT(t, seed, "commit", "-m", "init")
		runGitWT(t, base, "clone", "--bare", seed, bare)
		runGitWT(t, bare, "worktree", "add", "-b", "feat/bare-wt", wtRoot)

		got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
		wantCommon := canonicalTestDir(t, bare)
		if got.GitCommonDir != wantCommon {
			t.Errorf("bare worktree GitCommonDir = %q, want %q", got.GitCommonDir, wantCommon)
		}
	})

	t.Run("spoofed .git pointing at unrelated worktree refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		victimGit := filepath.Join(base, "victim", ".git")
		victimWtGit := filepath.Join(victimGit, "worktrees", "legit")
		victimWt := filepath.Join(base, "victim-wt")
		attacker := filepath.Join(base, "attacker")
		for _, d := range []string{victimWtGit, victimWt, attacker} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(victimWtGit, "commondir"), []byte("../..\n"), 0o644)
		_ = os.WriteFile(filepath.Join(victimWtGit, "gitdir"), []byte(filepath.Join(victimWt, ".git")+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(attacker, ".git"), []byte("gitdir: "+victimWtGit+"\n"), 0o644)

		got := gitutil.ResolveGitControlDirsPureFS(attacker)
		if got.GitCommonDir != "" {
			t.Errorf("spoofed .git must fail closed with empty GitCommonDir, got %q", got.GitCommonDir)
		}
	})

	t.Run("spoofed commondir outside worktrees dir refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		victimGit := filepath.Join(base, "victim", ".git")
		fakeWtGit := filepath.Join(base, "fake-wt-git")
		wtRoot := filepath.Join(base, "wt-root")
		for _, d := range []string{victimGit, fakeWtGit, wtRoot} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(fakeWtGit, "commondir"), []byte(victimGit+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(fakeWtGit, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+fakeWtGit+"\n"), 0o644)

		got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
		if got.GitCommonDir != "" {
			t.Errorf("commondir outside worktrees/ must fail closed, got %q", got.GitCommonDir)
		}
	})

	t.Run("missing gitdir back-pointer refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		mainGit := filepath.Join(base, "main", ".git")
		wtGitDir := filepath.Join(mainGit, "worktrees", "no-back")
		wtRoot := filepath.Join(base, "wt-no-back")
		for _, d := range []string{wtGitDir, wtRoot} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644)
		_ = os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644)

		got := gitutil.ResolveGitControlDirsPureFS(wtRoot)
		if got.GitCommonDir != "" {
			t.Errorf("missing gitdir back-pointer must fail closed, got %q", got.GitCommonDir)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("symlinked gitdir back-pointer and symlinked GitDir refused", func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			mainGit := filepath.Join(base, "main", ".git")
			wtGitDir := filepath.Join(mainGit, "worktrees", "sym-back")
			wtRoot := filepath.Join(base, "wt-sym-back")
			for _, d := range []string{wtGitDir, wtRoot} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			_ = os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644)
			target := filepath.Join(base, "back-target")
			_ = os.WriteFile(target, []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644)
			if err := os.Symlink(target, filepath.Join(wtGitDir, "gitdir")); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644)
			if got := gitutil.ResolveGitControlDirsPureFS(wtRoot); got.GitCommonDir != "" {
				t.Errorf("symlinked gitdir back-pointer must fail closed, got %q", got.GitCommonDir)
			}

			// Symlinked worktrees/<name> directory refused.
			realDir := filepath.Join(base, "real-wt-meta")
			if err := os.MkdirAll(realDir, 0o755); err != nil {
				t.Fatal(err)
			}
			symWt := filepath.Join(mainGit, "worktrees", "sym-wt")
			wtRoot2 := filepath.Join(base, "wt-sym-dir")
			if err := os.MkdirAll(wtRoot2, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(realDir, symWt); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(realDir, "commondir"), []byte(mainGit+"\n"), 0o644)
			_ = os.WriteFile(filepath.Join(realDir, "gitdir"), []byte(filepath.Join(wtRoot2, ".git")+"\n"), 0o644)
			_ = os.WriteFile(filepath.Join(wtRoot2, ".git"), []byte("gitdir: "+symWt+"\n"), 0o644)
			if got := gitutil.ResolveGitControlDirsPureFS(wtRoot2); got.GitCommonDir != "" || got.GitDir != "" {
				t.Errorf("symlinked GitDir must fail closed, got %+v", got)
			}
		})
	}
}
