package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestIsSymlinkOrJunction(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	regFile := filepath.Join(tmp, "file.txt")
	if err := os.WriteFile(regFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got, err := IsSymlinkOrJunction(regFile); err != nil || got {
		t.Fatalf("regular file: got (%v, %v), want (false, nil)", got, err)
	}
	if got, err := IsSymlinkOrJunction(filepath.Join(tmp, "missing.txt")); err != nil || got {
		t.Fatalf("missing file: got (%v, %v), want (false, nil)", got, err)
	}
	if _, err := IsSymlinkOrJunction(""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("empty path err = %v, want ErrInvalidPath", err)
	}
	if _, err := IsSymlinkOrJunction("bad\x00path"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("NUL path err = %v, want ErrInvalidPath", err)
	}

	link := filepath.Join(tmp, "link.txt")
	if err := os.Symlink(regFile, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if got, err := IsSymlinkOrJunction(link); err != nil || !got {
		t.Fatalf("symlink: got (%v, %v), want (true, nil)", got, err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !IsInfoSymlinkOrJunction(info) {
		t.Fatalf("IsInfoSymlinkOrJunction(symlink) = false, want true")
	}
	if IsInfoSymlinkOrJunction(nil) {
		t.Fatalf("IsInfoSymlinkOrJunction(nil) = true, want false")
	}
}

func TestIsFilesystemRootAndAnchoredAndWindowsPlatform(t *testing.T) {
	t.Parallel()
	if IsFilesystemRoot("") || IsFilesystemRoot("   ") {
		t.Errorf("empty/blank path should not be filesystem root")
	}
	if runtime.GOOS == "windows" {
		if !IsFilesystemRoot(`C:\`) {
			t.Errorf(`IsFilesystemRoot(C:\) = false, want true`)
		}
	} else {
		if !IsFilesystemRoot("/") {
			t.Errorf("IsFilesystemRoot(/) = false, want true")
		}
		if IsFilesystemRoot("/tmp") {
			t.Errorf("IsFilesystemRoot(/tmp) = true, want false")
		}
	}

	for _, anchored := range []string{"/a", `\a`, `C:\a`, `C:foo`, `\\server\share`} {
		if !IsAnchoredPath(anchored) {
			t.Errorf("IsAnchoredPath(%q) = false, want true", anchored)
		}
	}
	for _, rel := range []string{"", "a/b", "./a", "../a"} {
		if IsAnchoredPath(rel) {
			t.Errorf("IsAnchoredPath(%q) = true, want false", rel)
		}
	}

	for _, w := range []string{"windows", "Windows", "win32", " WIN32 "} {
		if !IsWindowsPlatform(w) {
			t.Errorf("IsWindowsPlatform(%q) = false, want true", w)
		}
	}
	for _, nw := range []string{"", "linux", "darwin", "freebsd"} {
		if IsWindowsPlatform(nw) {
			t.Errorf("IsWindowsPlatform(%q) = true, want false", nw)
		}
	}
}

func TestIsWithinRootAndEnsureContained(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	sub := filepath.Join(root, "sub")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{sub, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if !IsWithinRoot(root, root) {
		t.Errorf("root should be within itself")
	}
	if !IsWithinRoot(root, filepath.Join(sub, "a.txt")) {
		t.Errorf("nested file should be within root")
	}
	if IsWithinRoot(root, outside) {
		t.Errorf("outside dir should not be within root")
	}
	if IsWithinRoot(root, root+"-sibling") {
		t.Errorf("prefix sibling should not be within root")
	}
	if IsWithinRoot("", root) || IsWithinRoot(root, "") {
		t.Errorf("empty root/target should return false")
	}

	resolvedRoot, err := ResolveExistingPrefix(root)
	if err != nil {
		t.Fatalf("ResolveExistingPrefix(root) failed: %v", err)
	}
	got, err := EnsureContained(root, "sub/new/file.txt")
	if err != nil {
		t.Fatalf("EnsureContained nested relative failed: %v", err)
	}
	if !IsWithinRoot(resolvedRoot, got) {
		t.Fatalf("EnsureContained result %q not within %q", got, resolvedRoot)
	}

	if _, err := EnsureContained(root, "../outside/secret.txt"); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("EnsureContained escape err = %v, want ErrPathEscapesRoot", err)
	}

	escapeLink := filepath.Join(root, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := EnsureContained(root, filepath.Join(escapeLink, "file.txt")); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("EnsureContained symlink escape err = %v, want ErrPathEscapesRoot", err)
	}

	t.Run("non-directory ancestor rejected", func(t *testing.T) {
		regFile := filepath.Join(root, "notadir")
		if err := os.WriteFile(regFile, []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []string{
			filepath.Join(regFile, "child.txt"),
			filepath.Join(regFile, "nested", "deep.txt"),
		} {
			if _, err := ResolveExistingPrefix(tc); err == nil || errors.Is(err, os.ErrNotExist) {
				t.Errorf("ResolveExistingPrefix(%q) err = %v, want non-ErrNotExist error", tc, err)
			}
		}
		for _, rel := range []string{"notadir/child.txt", "notadir/nested/child.txt"} {
			if _, err := EnsureContained(root, rel); err == nil || errors.Is(err, os.ErrNotExist) {
				t.Errorf("EnsureContained(%q) err = %v, want non-ErrNotExist error", rel, err)
			}
		}
		if _, err := ResolveExistingPrefix(regFile); err != nil {
			t.Errorf("ResolveExistingPrefix(regFile) unexpected err = %v", err)
		}
		if _, err := EnsureContained(root, "notadir"); err != nil {
			t.Errorf("EnsureContained(root, \"notadir\") unexpected err = %v", err)
		}
	})
}

func TestReadBytesAndUTF8BoundedAndInRoot(t *testing.T) {
	tmp := t.TempDir()
	okFile := filepath.Join(tmp, "ok.txt")
	if err := os.WriteFile(okFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	badUTF8 := filepath.Join(tmp, "bad.bin")
	if err := os.WriteFile(badUTF8, []byte{0xff, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}

	data, err := ReadBytesBounded(okFile, 16)
	if err != nil || string(data) != "hello" {
		t.Fatalf("ReadBytesBounded = (%q, %v), want (hello, nil)", string(data), err)
	}
	if _, err := ReadBytesBounded(okFile, 3); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("oversize err = %v, want ErrFileTooLarge", err)
	}
	var tooLarge *FileTooLargeError
	if _, err := ReadBytesBounded(okFile, 3); !errors.As(err, &tooLarge) || tooLarge.MaxBytes != 3 {
		t.Fatalf("expected *FileTooLargeError with MaxBytes=3, got %v", err)
	}
	if _, err := ReadBytesBounded(tmp, 16); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("dir read err = %v, want ErrNotRegularFile", err)
	}
	if _, err := ReadBytesBounded(okFile, 0); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("zero maxBytes err = %v, want ErrInvalidPath", err)
	}

	text, err := ReadRegularUTF8Bounded(okFile, 16)
	if err != nil || text != "hello" {
		t.Fatalf("ReadRegularUTF8Bounded = (%q, %v), want (hello, nil)", text, err)
	}
	if _, err := ReadRegularUTF8Bounded(badUTF8, 16); !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("invalid UTF-8 err = %v, want ErrInvalidUTF8", err)
	}

	inRoot, err := ReadRegularUTF8InRoot(tmp, "ok.txt", 16)
	if err != nil || inRoot != "hello" {
		t.Fatalf("ReadRegularUTF8InRoot = (%q, %v), want (hello, nil)", inRoot, err)
	}
	if _, err := ReadRegularUTF8InRoot(tmp, "../escape.txt", 16); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("ReadRegularUTF8InRoot escape err = %v, want ErrPathEscapesRoot", err)
	}

	// Relative root (e.g. "." and "..") must not double-join relPath.
	subDir := filepath.Join(tmp, "a", "b")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(subDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if got, err := ReadRegularUTF8InRoot("../..", "ok.txt", 16); err != nil || got != "hello" {
		t.Fatalf("ReadRegularUTF8InRoot(relative root ../..) = (%q, %v), want (hello, nil)", got, err)
	}
	if err := WriteFileAtomicInRoot("../..", "rel_out.txt", []byte("rel-ok"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomicInRoot(relative root ../..) failed: %v", err)
	}
	if got, err := ReadRegularUTF8InRoot("../..", "rel_out.txt", 16); err != nil || got != "rel-ok" {
		t.Fatalf("ReadRegularUTF8InRoot(rel_out.txt) = (%q, %v), want (rel-ok, nil)", got, err)
	}
	if err := WriteFileAtomicInRoot(".", "dot_out.txt", []byte("dot-ok"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomicInRoot(relative root .) failed: %v", err)
	}
	if got, err := ReadRegularUTF8InRoot(".", "dot_out.txt", 16); err != nil || got != "dot-ok" {
		t.Fatalf("ReadRegularUTF8InRoot(dot_out.txt) = (%q, %v), want (dot-ok, nil)", got, err)
	}
}

func TestWriteFileAtomicAndInRoot(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	target := filepath.Join(tmp, "nested", "out.txt")
	if err := WriteFileAtomic(target, []byte("first"), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "first" {
		t.Fatalf("unexpected content (%v): %q", err, string(got))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("perm = %o, want 0600", info.Mode().Perm())
		}
	}

	// perm=0 preserves existing regular file mode.
	if err := WriteFileAtomic(target, []byte("second"), 0); err != nil {
		t.Fatalf("WriteFileAtomic preserve perm failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("preserved perm = %o, want 0600", info.Mode().Perm())
		}
	}

	// Reject symlink leaf.
	link := filepath.Join(tmp, "link.txt")
	if err := os.Symlink(target, link); err == nil {
		if err := WriteFileAtomic(link, []byte("nope"), 0o644); !errors.Is(err, ErrSymlinkOrJunction) {
			t.Fatalf("WriteFileAtomic(symlink) err = %v, want ErrSymlinkOrJunction", err)
		}
	}

	// WriteFileAtomicInRoot.
	if err := WriteFileAtomicInRoot(tmp, "sub/a.txt", []byte("root-ok"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomicInRoot failed: %v", err)
	}
	if err := WriteFileAtomicInRoot(tmp, "../escape.txt", []byte("nope"), 0o644); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("WriteFileAtomicInRoot escape err = %v, want ErrPathEscapesRoot", err)
	}
}

func TestFreeDiskGB(t *testing.T) {
	t.Parallel()
	gb, err := FreeDiskGB(t.TempDir())
	if err != nil {
		t.Fatalf("FreeDiskGB failed: %v", err)
	}
	if gb <= 0 {
		t.Fatalf("FreeDiskGB = %v, want > 0", gb)
	}
	if _, err := FreeDiskGB(""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("FreeDiskGB empty err = %v, want ErrInvalidPath", err)
	}
}

func TestSplitCommandLineAndProcessGroup(t *testing.T) {
	t.Parallel()
	argv, err := SplitCommandLine(`git commit -m "hello world"`, true)
	if err != nil {
		t.Fatalf("SplitCommandLine failed: %v", err)
	}
	if len(argv) != 4 || argv[3] != "hello world" {
		t.Fatalf("unexpected argv: %#v", argv)
	}
	if _, err := SplitCommandLine(`echo "unterminated`, true); err == nil {
		t.Fatalf("expected error for unclosed quote")
	}
	if _, err := SplitCommandLine("", true); err == nil {
		t.Fatalf("expected error for empty command")
	}

	cmd := exec.Command("echo", "ok")
	ConfigureProcessGroup(cmd)
	var pt *ProcessTree
	pt.Kill()
	pt.Close()
	if _, err := AttachProcessTree(nil); err != nil {
		t.Fatalf("AttachProcessTree(nil) err = %v, want nil", err)
	}
}

func TestRemoveDirNoFollow(t *testing.T) {
	t.Parallel()
	t.Run("missing_returns_nil", func(t *testing.T) {
		if err := RemoveDirNoFollow(filepath.Join(t.TempDir(), "does-not-exist")); err != nil {
			t.Fatalf("RemoveDirNoFollow(missing) = %v, want nil", err)
		}
	})

	t.Run("invalid_paths_rejected", func(t *testing.T) {
		if err := RemoveDirNoFollow(""); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("empty path err = %v, want ErrInvalidPath", err)
		}
		if err := RemoveDirNoFollow("bad\x00path"); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("NUL path err = %v, want ErrInvalidPath", err)
		}
		rootPath := "/"
		if runtime.GOOS == "windows" {
			rootPath = `C:\`
		}
		if err := RemoveDirNoFollow(rootPath); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("fs root err = %v, want ErrInvalidPath", err)
		}
		regFile := filepath.Join(t.TempDir(), "file.txt")
		if err := os.WriteFile(regFile, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := RemoveDirNoFollow(regFile); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("non-dir err = %v, want ErrInvalidPath", err)
		}
	})

	t.Run("nested_dirs_and_symlinks", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outside, "keep.txt")
		if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(base, "target")
		if err := os.MkdirAll(filepath.Join(target, "a", "b"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "a", "b", "c.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}

		symDir := filepath.Join(target, "symdir")
		brokenSym := filepath.Join(target, "broken")
		symRoot := filepath.Join(base, "symroot")
		if err := os.Symlink(outside, symDir); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks require elevated privileges on Windows: %v", err)
			}
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, "nonexistent"), brokenSym); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, symRoot); err != nil {
			t.Fatal(err)
		}

		if err := RemoveDirNoFollow(symRoot); !errors.Is(err, ErrSymlinkOrJunction) {
			t.Fatalf("symlink root err = %v, want ErrSymlinkOrJunction", err)
		}
		if err := RemoveDirNoFollow(target); err != nil {
			t.Fatalf("RemoveDirNoFollow(target) = %v, want nil", err)
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected target removed, lstat err = %v", err)
		}
		if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "keep" {
			t.Fatalf("outside target modified: data=%q err=%v", string(data), err)
		}
	})
}

func TestRemoveFileNoFollow(t *testing.T) {
	t.Parallel()
	t.Run("missing_returns_false_nil", func(t *testing.T) {
		n, removed, err := RemoveFileNoFollow(filepath.Join(t.TempDir(), "missing.txt"))
		if err != nil || removed || n != 0 {
			t.Fatalf("RemoveFileNoFollow(missing) = (%d, %v, %v), want (0, false, nil)", n, removed, err)
		}
	})

	t.Run("invalid_paths_rejected", func(t *testing.T) {
		if _, _, err := RemoveFileNoFollow(""); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("empty path err = %v, want ErrInvalidPath", err)
		}
		if _, _, err := RemoveFileNoFollow("bad\x00path"); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("NUL path err = %v, want ErrInvalidPath", err)
		}
		rootPath := "/"
		if runtime.GOOS == "windows" {
			rootPath = `C:\`
		}
		if _, _, err := RemoveFileNoFollow(rootPath); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("fs root err = %v, want ErrInvalidPath", err)
		}
		if _, _, err := RemoveFileNoFollow(t.TempDir()); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("directory err = %v, want ErrInvalidPath", err)
		}
	})

	t.Run("regular_file_and_symlink", func(t *testing.T) {
		base := t.TempDir()
		f := filepath.Join(base, "data.bin")
		payload := []byte("0123456789abcdef")
		if err := os.WriteFile(f, payload, 0o600); err != nil {
			t.Fatal(err)
		}

		link := filepath.Join(base, "link.bin")
		if err := os.Symlink(f, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks require elevated privileges on Windows: %v", err)
			}
			t.Fatal(err)
		}
		if _, _, err := RemoveFileNoFollow(link); !errors.Is(err, ErrSymlinkOrJunction) {
			t.Fatalf("symlink err = %v, want ErrSymlinkOrJunction", err)
		}
		if _, err := os.Lstat(f); err != nil {
			t.Fatalf("target should remain after symlink refusal: %v", err)
		}

		n, removed, err := RemoveFileNoFollow(f)
		if err != nil || !removed || n != int64(len(payload)) {
			t.Fatalf("RemoveFileNoFollow(file) = (%d, %v, %v), want (%d, true, nil)", n, removed, err, len(payload))
		}
		if _, err := os.Lstat(f); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected file removed, got %v", err)
		}
	})
}

func TestDirSizeNoFollow(t *testing.T) {
	t.Parallel()
	t.Run("missing_and_invalid", func(t *testing.T) {
		st, err := DirSizeNoFollow(filepath.Join(t.TempDir(), "missing"), 0)
		if err != nil || st != (DirSizeStats{}) {
			t.Fatalf("missing got (%+v, %v), want zero nil", st, err)
		}
		if _, err := DirSizeNoFollow("", 0); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("empty err = %v, want ErrInvalidPath", err)
		}
		if _, err := DirSizeNoFollow("a\x00b", 0); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("NUL err = %v, want ErrInvalidPath", err)
		}
	})

	t.Run("single_file", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "single.txt")
		if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := DirSizeNoFollow(f, 0)
		if err != nil || st.Bytes != 5 || st.Files != 1 || st.Truncated {
			t.Fatalf("single file got (%+v, %v), want {Bytes:5 Files:1 Truncated:false}", st, err)
		}
	})

	t.Run("nested_dirs_symlinks_and_maxEntries", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "big.bin"), make([]byte, 1024), 0o644); err != nil {
			t.Fatal(err)
		}

		root := filepath.Join(base, "root")
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("123"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("4567"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(outside, filepath.Join(root, "symdir")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks require elevated privileges on Windows: %v", err)
			}
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "big.bin"), filepath.Join(root, "symfile")); err != nil {
			t.Fatal(err)
		}
		symRoot := filepath.Join(base, "symroot")
		if err := os.Symlink(root, symRoot); err != nil {
			t.Fatal(err)
		}

		if _, err := DirSizeNoFollow(symRoot, 0); !errors.Is(err, ErrSymlinkOrJunction) {
			t.Fatalf("symlink root err = %v, want ErrSymlinkOrJunction", err)
		}

		st, err := DirSizeNoFollow(root, 0)
		if err != nil || st.Bytes != 7 || st.Files != 2 || st.Truncated {
			t.Fatalf("DirSizeNoFollow(root, 0) = (%+v, %v), want {Bytes:7 Files:2 Truncated:false}", st, err)
		}

		trunc, err := DirSizeNoFollow(root, 1)
		if err != nil || !trunc.Truncated {
			t.Fatalf("DirSizeNoFollow(root, 1) = (%+v, %v), want Truncated=true", trunc, err)
		}
	})
}

type stubDirEntry struct {
	name      string
	typ       fs.FileMode
	info      fs.FileInfo
	err       error
	infoCalls *int
}

func (s stubDirEntry) Name() string      { return s.name }
func (s stubDirEntry) IsDir() bool       { return s.typ.IsDir() }
func (s stubDirEntry) Type() fs.FileMode { return s.typ }
func (s stubDirEntry) Info() (fs.FileInfo, error) {
	if s.infoCalls != nil {
		*s.infoCalls++
	}
	return s.info, s.err
}

type stubFileInfo struct {
	name string
	mode fs.FileMode
}

func (s stubFileInfo) Name() string       { return s.name }
func (s stubFileInfo) Size() int64        { return 0 }
func (s stubFileInfo) Mode() fs.FileMode  { return s.mode }
func (s stubFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubFileInfo) IsDir() bool        { return s.mode.IsDir() }
func (s stubFileInfo) Sys() any           { return nil }

func TestWriteFileAtomicInRootRejectsInRootAndDanglingLeafSymlinks(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "root")
	sub := filepath.Join(root, "sub")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{sub, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	target := filepath.Join(sub, "target.txt")
	if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Reject trailing separator, ".", and "..".
	for _, bad := range []string{"sub/", ".", "..", "sub/.."} {
		if err := WriteFileAtomicInRoot(root, bad, []byte("x"), 0o644); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("WriteFileAtomicInRoot(%q) err = %v, want ErrInvalidPath", bad, err)
		}
	}

	// Reject parent escape.
	if err := WriteFileAtomicInRoot(root, "../escape.txt", []byte("x"), 0o644); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("WriteFileAtomicInRoot(../escape.txt) err = %v, want ErrPathEscapesRoot", err)
	}

	// Succeed for relative and absolute in-root regular paths.
	if err := WriteFileAtomicInRoot(root, "sub/rel.txt", []byte("rel"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomicInRoot(rel) err = %v", err)
	}
	absOK := filepath.Join(sub, "abs.txt")
	if err := WriteFileAtomicInRoot(root, absOK, []byte("abs"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomicInRoot(abs) err = %v", err)
	}
	if data, err := os.ReadFile(absOK); err != nil || string(data) != "abs" {
		t.Fatalf("abs.txt = (%q, %v), want (abs, nil)", string(data), err)
	}

	// Reject symlinked parent escaping root.
	symParent := filepath.Join(root, "symparent")
	if err := os.Symlink(outside, symParent); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if err := WriteFileAtomicInRoot(root, "symparent/out.txt", []byte("x"), 0o644); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("WriteFileAtomicInRoot(symparent/out.txt) err = %v, want ErrPathEscapesRoot", err)
	}

	// Reject in-root leaf symlink without modifying target.
	leafLink := filepath.Join(sub, "link.txt")
	if err := os.Symlink(target, leafLink); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomicInRoot(root, "sub/link.txt", []byte("pwn"), 0o644); !errors.Is(err, ErrSymlinkOrJunction) {
		t.Errorf("WriteFileAtomicInRoot(in-root leaf symlink) err = %v, want ErrSymlinkOrJunction", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
		t.Errorf("target modified: (%q, %v), want (original, nil)", string(got), err)
	}

	// Reject dangling leaf symlink.
	dangling := filepath.Join(sub, "dangling.txt")
	if err := os.Symlink(filepath.Join(sub, "does-not-exist.txt"), dangling); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomicInRoot(root, "sub/dangling.txt", []byte("x"), 0o644); !errors.Is(err, ErrSymlinkOrJunction) {
		t.Errorf("WriteFileAtomicInRoot(dangling leaf symlink) err = %v, want ErrSymlinkOrJunction", err)
	}
}

func TestIsDirEntrySymlinkOrJunction(t *testing.T) {
	t.Parallel()
	if IsDirEntrySymlinkOrJunction(nil) {
		t.Errorf("IsDirEntrySymlinkOrJunction(nil) = true, want false")
	}

	// Stub DirEntry cases run before any privileged os.Symlink skip on Windows.
	wantDirOrIrregularCalls := 0
	if runtime.GOOS == "windows" {
		wantDirOrIrregularCalls = 1
	}
	stubCases := []struct {
		name      string
		typ       fs.FileMode
		infoMode  fs.FileMode
		want      bool
		wantCalls int
	}{
		{name: "regular-zero-type-skips-info", typ: 0, infoMode: os.ModeSymlink, want: false, wantCalls: 0},
		{name: "symlink-type-skips-info", typ: os.ModeSymlink, infoMode: os.ModeSymlink, want: true, wantCalls: 0},
		{name: "dir-type", typ: os.ModeDir, infoMode: os.ModeDir, want: false, wantCalls: wantDirOrIrregularCalls},
		{name: "irregular-type", typ: fs.ModeIrregular, infoMode: fs.ModeIrregular, want: false, wantCalls: wantDirOrIrregularCalls},
	}
	for _, tc := range stubCases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := IsDirEntrySymlinkOrJunction(stubDirEntry{
				name:      tc.name,
				typ:       tc.typ,
				info:      stubFileInfo{name: tc.name, mode: tc.infoMode},
				infoCalls: &calls,
			})
			if got != tc.want {
				t.Errorf("IsDirEntrySymlinkOrJunction(%s) = %v, want %v", tc.name, got, tc.want)
			}
			if calls != tc.wantCalls {
				t.Errorf("IsDirEntrySymlinkOrJunction(%s) Info() calls = %d, want %d", tc.name, calls, tc.wantCalls)
			}
		})
	}

	root := t.TempDir()
	regFile := filepath.Join(root, "reg.txt")
	regDir := filepath.Join(root, "dir")
	if err := os.WriteFile(regFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(regDir, 0o755); err != nil {
		t.Fatal(err)
	}

	symFile := filepath.Join(root, "symfile")
	symDir := filepath.Join(root, "symdir")
	if err := os.Symlink(regFile, symFile); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink(regDir, symDir); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]fs.DirEntry, len(entries))
	for _, e := range entries {
		byName[e.Name()] = e
	}
	if IsDirEntrySymlinkOrJunction(byName["reg.txt"]) {
		t.Errorf("regular file flagged as symlink")
	}
	if IsDirEntrySymlinkOrJunction(byName["dir"]) {
		t.Errorf("regular dir flagged as symlink")
	}
	if !IsDirEntrySymlinkOrJunction(byName["symfile"]) {
		t.Errorf("symlink file not flagged as symlink")
	}
	if !IsDirEntrySymlinkOrJunction(byName["symdir"]) {
		t.Errorf("symlink dir not flagged as symlink")
	}
}
