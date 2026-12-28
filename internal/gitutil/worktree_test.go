package gitutil_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
)

func canonicalTestDir(t *testing.T, p string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", p, err)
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
	huge := "gitdir: " + strings.Repeat("a", gitutil.MaxGitPointerFileBytes+100) + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte(huge), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gitutil.ResolveGitControlDirsPureFS(dir); got != (gitutil.GitControlDirs{}) {
		t.Errorf("expected oversized .git pointer to be refused, got %+v", got)
	}
}

func TestResolveGitControlDirsPureFSRelativeStartDir(t *testing.T) {
	base := t.TempDir()
	gitDir := filepath.Join(base, ".git")
	sub := filepath.Join(base, "pkg", "sub")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(sub); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	wantRoot := canonicalTestDir(t, base)
	got := gitutil.ResolveGitControlDirsPureFS(".")
	if got.GitRoot != wantRoot {
		t.Errorf("ResolveGitControlDirsPureFS(\".\") GitRoot = %q, want %q", got.GitRoot, wantRoot)
	}
	if got.GitDir != filepath.Join(wantRoot, ".git") {
		t.Errorf("ResolveGitControlDirsPureFS(\".\") GitDir = %q, want %q", got.GitDir, filepath.Join(wantRoot, ".git"))
	}
}
