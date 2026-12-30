package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWalkRepoBounded(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for rel, content := range map[string]string{
		"a.go":           "package a",
		"sub/b.go":       "package b",
		"sub/deep/c.go":  "package c",
		"node_modules/x": "skip me",
		"vendor/y/z.go":  "skip me",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink file should be skipped.
	_ = os.Symlink(filepath.Join(root, "a.go"), filepath.Join(root, "sym.go"))

	state := NewRootWalkState(RootWalkBudget{
		MaxFiles:      10,
		MaxDirs:       10,
		MaxEntries:    50,
		MaxDirDepth:   2,
		MaxFileBytes:  1024,
		MaxTotalBytes: 4096,
	}, false)

	var seen []string
	WalkRepoBounded(root, BoundedWalkOptions{
		State: state,
		SkipDir: func(name, _ string) bool {
			return IsDefaultSkipDir(name)
		},
		VisitFile: func(fullPath, _, relPath string, _ os.FileInfo) {
			content, ok, err := ReadBudgetedRegularUTF8(fullPath, relPath, state)
			if err != nil {
				t.Errorf("ReadBudgetedRegularUTF8(%s) err = %v", relPath, err)
			}
			if ok && content != "" {
				seen = append(seen, relPath)
			}
		},
	})

	want := []string{"a.go", "sub/b.go", "sub/deep/c.go"}
	if !slices.Equal(seen, want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
	if state.Truncated {
		t.Fatalf("unexpected truncation")
	}

	// Enforce depth cap.
	depthState := NewRootWalkState(RootWalkBudget{
		MaxFiles:      10,
		MaxDirs:       10,
		MaxEntries:    50,
		MaxDirDepth:   1,
		MaxFileBytes:  1024,
		MaxTotalBytes: 4096,
	}, false)
	var shallow []string
	WalkRepoBounded(root, BoundedWalkOptions{
		State:   depthState,
		SkipDir: func(name, _ string) bool { return IsDefaultSkipDir(name) },
		VisitFile: func(_, _, relPath string, _ os.FileInfo) {
			shallow = append(shallow, relPath)
		},
	})
	if !slices.Equal(shallow, []string{"a.go", "sub/b.go"}) || !depthState.Truncated {
		t.Fatalf("depth-limited walk = (%v, truncated=%v), want ([a.go sub/b.go], true)", shallow, depthState.Truncated)
	}
}

func TestReadBudgetedRegularUTF8(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	okFile := filepath.Join(root, "ok.txt")
	bigFile := filepath.Join(root, "big.txt")
	binFile := filepath.Join(root, "bin.dat")
	badFile := filepath.Join(root, "bad.txt")
	for p, data := range map[string][]byte{
		okFile:  []byte("hello"),
		bigFile: []byte("0123456789abcdef"),
		binFile: {'a', 0, 'b'},
		badFile: {0xff, 0xfe},
	} {
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	state := NewRootWalkState(RootWalkBudget{
		MaxFiles:      10,
		MaxDirs:       5,
		MaxEntries:    20,
		MaxDirDepth:   2,
		MaxFileBytes:  10,
		MaxTotalBytes: 100,
	}, true)

	got, ok, err := ReadBudgetedRegularUTF8(okFile, "ok.txt", state)
	if err != nil || !ok || got != "hello" {
		t.Fatalf("ok.txt = (%q, %v, %v), want (hello, true, nil)", got, ok, err)
	}
	// Case-insensitive duplicate is skipped.
	if _, ok, _ := ReadBudgetedRegularUTF8(okFile, "OK.TXT", state); ok {
		t.Fatalf("case-insensitive duplicate should be skipped")
	}
	if _, ok, _ := ReadBudgetedRegularUTF8(bigFile, "big.txt", state); ok || !state.Truncated {
		t.Fatalf("big.txt should reject and mark truncated")
	}
	if _, ok, _ := ReadBudgetedRegularUTF8(binFile, "bin.dat", state); ok {
		t.Fatalf("bin.dat with NUL byte should be rejected")
	}
	if _, ok, _ := ReadBudgetedRegularUTF8(badFile, "bad.txt", state); ok {
		t.Fatalf("bad.txt with invalid UTF-8 should be rejected")
	}
}

func TestDefaultSkipDirsAndNormalizeLineEndings(t *testing.T) {
	t.Parallel()
	if !IsDefaultSkipDir("NODE_MODULES") || !IsDefaultSkipDirExact("node_modules") {
		t.Fatalf("expected node_modules to be in defaultSkipDirs")
	}
	if IsDefaultSkipDirExact("NODE_MODULES") {
		t.Fatalf("expected IsDefaultSkipDirExact to be case-sensitive")
	}
	if got := NormalizeLineEndings("a\r\nb\rc\nd"); got != "a\nb\nc\nd" {
		t.Fatalf("NormalizeLineEndings = %q, want %q", got, "a\nb\nc\nd")
	}
	plain := "no cr here\n"
	if got := NormalizeLineEndings(plain); got != plain {
		t.Fatalf("NormalizeLineEndings modified plain string")
	}
}

func TestWalkRepoBoundedExactMaxDirDepthBoundary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{
		"root.go":              "package root",
		"d1/one.go":            "package d1",
		"d1/d2/two.go":         "package d2",
		"d1/d2/d3/too_deep.go": "package d3",
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// With MaxDirDepth=1, root.go (depth 0) and d1/one.go (depth 1) are visited,
	// while d1/d2 (depth 1 dir) is pruned without descending into it.
	state := NewRootWalkState(RootWalkBudget{
		MaxFiles:      20,
		MaxDirs:       20,
		MaxEntries:    50,
		MaxDirDepth:   1,
		MaxFileBytes:  1024,
		MaxTotalBytes: 4096,
	}, false)

	var seen []string
	WalkRepoBounded(root, BoundedWalkOptions{
		State: state,
		VisitFile: func(_, _, relPath string, _ os.FileInfo) {
			seen = append(seen, relPath)
		},
	})
	want := []string{"d1/one.go", "root.go"}
	slices.Sort(seen)
	if !slices.Equal(seen, want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
	if !state.Truncated {
		t.Fatalf("expected Truncated=true when subdir at exact MaxDirDepth is pruned")
	}
	// Verify d1/d2 was pruned directly (never visited as a directory).
	// VisitedDirs should be 2: "." (root) and "d1".
	if state.VisitedDirs != 2 {
		t.Errorf("VisitedDirs = %d, want 2 (root and d1 only)", state.VisitedDirs)
	}
}

func TestWalkRepoBoundedSkipsSymlinkDirsAndFiles(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "real.go"), []byte("package real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("package secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "symdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_ = os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(root, "symfile.go"))

	state := NewRootWalkState(RootWalkBudget{
		MaxFiles:      10,
		MaxDirs:       10,
		MaxEntries:    50,
		MaxDirDepth:   4,
		MaxFileBytes:  1024,
		MaxTotalBytes: 4096,
	}, false)
	var seen []string
	WalkRepoBounded(root, BoundedWalkOptions{
		State: state,
		VisitFile: func(_, _, relPath string, _ os.FileInfo) {
			seen = append(seen, relPath)
		},
	})
	if !slices.Equal(seen, []string{"real.go"}) {
		t.Fatalf("seen = %v, want [real.go] (symlink dir/file must be skipped)", seen)
	}
}
