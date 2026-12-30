package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCopyDirBoundedSkipsDirectorySymlinksWithoutDescending(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	dst := t.TempDir()
	outside := t.TempDir()

	if err := os.WriteFile(filepath.Join(src, "ok.txt"), []byte("copied"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "external.txt"), []byte("do-not-copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "symdir")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "external.txt"), filepath.Join(src, "symfile.txt")); err != nil {
		t.Fatal(err)
	}

	skipped, err := copyDirBounded(src, dst, maxLegacyStateCopyBytes, maxLegacyStateCopyFiles)
	if err != nil {
		t.Fatalf("copyDirBounded: %v", err)
	}
	if skipped != 2 {
		t.Errorf("skippedSymlinks = %d, want 2", skipped)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "ok.txt")); err != nil || string(got) != "copied" {
		t.Errorf("ok.txt = (%q, %v), want (copied, nil)", string(got), err)
	}
	for _, absent := range []string{"symdir", "symfile.txt"} {
		if _, err := os.Lstat(filepath.Join(dst, absent)); !os.IsNotExist(err) {
			t.Errorf("%s should not be copied into dst (err=%v)", absent, err)
		}
	}
}
