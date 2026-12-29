package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func assertSafeRepoWrite(t *testing.T, label, outPath, repo, content string, wantPOSIXMode os.FileMode) {
	t.Helper()
	written, err := WriteFileSafelyForRepo(outPath, repo, []byte(content))
	if err != nil {
		t.Fatalf("WriteFileSafelyForRepo(%s) failed: %v", label, err)
	}
	got, err := os.ReadFile(written)
	if err != nil || string(got) != content {
		t.Fatalf("unexpected %s content (%v): %q", label, err, string(got))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(written)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != wantPOSIXMode {
			t.Errorf("%s file mode = %o, want %o", label, info.Mode().Perm(), wantPOSIXMode)
		}
	}
}

func TestWriteFileSafelyForRepo(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{repo, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	assertSafeRepoWrite(t, "in-repo", filepath.Join(repo, "nested", "brief.md"), repo, "in-repo content", 0o644)
	assertSafeRepoWrite(t, "external", filepath.Join(outside, "sub", "brief.md"), repo, "external content", 0o600)
	assertSafeRepoWrite(t, "gitignore", filepath.Join(repo, ".gitignore"), repo, "*.tmp\n", 0o644)
	assertSafeRepoWrite(t, "github-ci", filepath.Join(repo, ".github", "ci.yml"), repo, "name: ci\n", 0o644)

	invalidPaths := []string{
		"",
		"   ",
		filepath.Join(outside, "bad\x00file.md"),
		filepath.Join(outside, "dir") + "/",
		filepath.Join(outside, "newdir") + "/.",
		filepath.Join(outside, "newdir") + "/..",
		".",
		"..",
		outside,
	}
	for _, bad := range invalidPaths {
		if _, err := WriteFileSafelyForRepo(bad, repo, []byte("nope")); err == nil {
			t.Errorf("WriteFileSafelyForRepo(%q) succeeded, want error", bad)
		}
	}

	for _, target := range []string{
		filepath.Join(repo, ".git", "hooks", "pre-push"),
		filepath.Join(repo, ".GIT", "hooks", "pre-push"),
		filepath.Join(repo, ".git", "config"),
	} {
		if _, err := WriteFileSafelyForRepo(target, repo, []byte("pwn")); !errors.Is(err, ErrInvalidPath) || !strings.Contains(err.Error(), ".git control directory") {
			t.Errorf("WriteFileSafelyForRepo(%q) err = %v, want ErrInvalidPath mentioning .git control directory", target, err)
		}
	}

	linkTarget := filepath.Join(outside, "real.md")
	if err := os.WriteFile(linkTarget, []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(outside, "link.md")
	if err := os.Symlink(linkTarget, linkPath); err == nil {
		if _, err := WriteFileSafelyForRepo(linkPath, repo, []byte("nope")); !errors.Is(err, ErrSymlinkOrJunction) {
			t.Errorf("WriteFileSafelyForRepo(symlink) err = %v, want ErrSymlinkOrJunction", err)
		}
	}
}
