package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func initTestGitRepoForEngines(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = CleanGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "StewardKit Test")
	run("config", "user.email", "test@example.com")
	run("config", "commit.gpgsign", "false")
	return dir
}

func runGitForEnginesTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = CleanGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func writeFileForEnginesTest(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestStagedHelpers(t *testing.T) {
	t.Parallel()

	t.Run("to_repo_rel_and_format_subpath_scope", func(t *testing.T) {
		t.Parallel()
		if got := FormatSubpathScope("", false); got != "." {
			t.Fatalf("FormatSubpathScope empty = %q, want .", got)
		}
		if got := FormatSubpathScope(".", true); got != "." {
			t.Fatalf("FormatSubpathScope dot = %q, want .", got)
		}
		if got := FormatSubpathScope("sub/dir", false); got != ":(literal)sub/dir" {
			t.Fatalf("FormatSubpathScope = %q", got)
		}
		if got := FormatSubpathScope("sub/dir", true); got != ":(icase,literal)sub/dir" {
			t.Fatalf("FormatSubpathScope icase = %q", got)
		}
		if rel, ok := ToRepoRel("sub/a.go", "sub", false); !ok || rel != "a.go" {
			t.Fatalf("ToRepoRel = (%q, %v), want (a.go, true)", rel, ok)
		}
		if rel, ok := ToRepoRel("SUB/a.go", "sub", true); !ok || rel != "a.go" {
			t.Fatalf("ToRepoRel icase = (%q, %v), want (a.go, true)", rel, ok)
		}
		if _, ok := ToRepoRel("other/a.go", "sub", false); ok {
			t.Fatalf("ToRepoRel unexpectedly matched outside subpath")
		}
	})

	t.Run("chunking_and_diff_accumulator", func(t *testing.T) {
		t.Parallel()
		batches := ChunkLiteralPathspecs("/repo", []string{"diff"}, []string{"a/one.go", "b/two.go", "c/three.go"}, false, 60)
		if len(batches) < 2 {
			t.Fatalf("expected multiple batches, got %v", batches)
		}
		args := AppendBoundedExcludePathspecs("/repo", []string{"diff", "--"}, []string{"docs/a.md", "docs/b.md"}, 55)
		if len(args) > 3 {
			t.Fatalf("expected bounded excludes, got %v", args)
		}
		var acc DiffChunkAccumulator
		acc.Append("chunk1")
		acc.Append("chunk2\n")
		acc.Append("")
		acc.Append("chunk3")
		if got := acc.String(); got != "chunk1\nchunk2\nchunk3" {
			t.Fatalf("DiffChunkAccumulator = %q", got)
		}
	})

	t.Run("strip_terminal_controls_multiline_with_split", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			prefix    string
			suffix    string
			wantClean string
			wantSplit int
		}{
			{
				name:      "plain",
				prefix:    "hi ",
				suffix:    "there",
				wantClean: "hi there",
				wantSplit: 3,
			},
			{
				name:      "cross_seam_osc_bel",
				prefix:    "ab\x1b]8;;https://evil",
				suffix:    ".example\x07click",
				wantClean: "abclick",
			},
			{
				name:      "cross_seam_osc_st",
				prefix:    "ab\x1b]8;;https://evil",
				suffix:    ".example\x1b\\click",
				wantClean: "abclick",
			},
			{
				name:      "cross_seam_csi_after_esc",
				prefix:    "ab\x1b",
				suffix:    "[31;1mred",
				wantClean: "abred",
			},
			{
				name:      "cross_seam_crlf",
				prefix:    "line1\r",
				suffix:    "\nline2",
				wantClean: "line1\nline2",
			},
			{
				name:      "utf8_prefix_and_suffix",
				prefix:    "héllo ",
				suffix:    "wörld",
				wantClean: "héllo wörld",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gotClean, gotSplit := StripTerminalControlsMultilineWithSplit(tc.prefix, tc.suffix)
				if gotClean != tc.wantClean {
					t.Errorf("StripTerminalControlsMultilineWithSplit(%q, %q) = %q, want %q",
						tc.prefix, tc.suffix, gotClean, tc.wantClean)
				}
				if gotSplit < 0 || gotSplit > len(gotClean) {
					t.Errorf("splitOffset %d out of bounds for len(clean)=%d", gotSplit, len(gotClean))
				}
				if singlePass := StripTerminalControlsMultiline(tc.prefix + tc.suffix); gotClean != singlePass {
					t.Errorf("clean %q != StripTerminalControlsMultiline(prefix+suffix) %q", gotClean, singlePass)
				}
			})
		}
	})
}

func TestStripTerminalControlsMultilineWithSplitExactOffset(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		prefix    string
		suffix    string
		wantClean string
		wantSplit int
	}{
		{
			name:      "ansi_before_split",
			prefix:    "\x1b[31mred\x1b[0m:",
			suffix:    "tail",
			wantClean: "red:tail",
			wantSplit: len("red:"),
		},
		{
			name:      "ansi_straddling_split",
			prefix:    "ab\x1b[31",
			suffix:    "mred",
			wantClean: "abred",
			wantSplit: len("ab"),
		},
		{
			name:      "osc_st_straddling_split",
			prefix:    "ab\x1b]8;;https://evil",
			suffix:    ".example\x1b\\click",
			wantClean: "abclick",
			wantSplit: len("ab"),
		},
		{
			name:      "no_esc_control_chars_only",
			prefix:    "a\r\nb\x00c",
			suffix:    "d\x07e",
			wantClean: "a\nbcde",
			wantSplit: len("a\nbc"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotClean, gotSplit := StripTerminalControlsMultilineWithSplit(tc.prefix, tc.suffix)
			if gotClean != tc.wantClean || gotSplit != tc.wantSplit {
				t.Errorf("StripTerminalControlsMultilineWithSplit(%q, %q) = (%q, %d), want (%q, %d)",
					tc.prefix, tc.suffix, gotClean, gotSplit, tc.wantClean, tc.wantSplit)
			}
		})
	}
}

func TestPorcelainStatusAndParsers(t *testing.T) {
	t.Parallel()

	t.Run("parse_and_filters_with_rename_and_copy", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			"RM sub/new_name.go",
			"sub/old_name.go",
			" C sub/copied.go",
			"sub/src.go",
			"A  sub/added.go",
			" M sub/worktree_only.go",
			"MM sub/both.go",
			"?? sub/untracked.go",
			"!! sub/ignored.log",
			" M other/outside.go",
			"",
		}, "\x00")

		entries := ParsePorcelainZ(raw)
		if len(entries) != 8 {
			t.Fatalf("ParsePorcelainZ len = %d, want 8 (%+v)", len(entries), entries)
		}
		if !entries[0].IsRenameOrCopy || entries[0].GitPath != "sub/new_name.go" || entries[0].OrigGitPath != "sub/old_name.go" {
			t.Fatalf("entries[0] = %+v", entries[0])
		}
		if !entries[1].IsRenameOrCopy || entries[1].X != ' ' || entries[1].Y != 'C' || entries[1].OrigGitPath != "sub/src.go" {
			t.Fatalf("entries[1] = %+v", entries[1])
		}

		changed := PorcelainChangedPaths(entries, "sub", false)
		wantChanged := []string{"new_name.go", "old_name.go", "copied.go", "src.go", "added.go", "worktree_only.go", "both.go", "untracked.go"}
		if !slices.Equal(changed, wantChanged) {
			t.Fatalf("PorcelainChangedPaths = %v, want %v", changed, wantChanged)
		}

		untracked := PorcelainUntrackedPaths(entries, "sub", false)
		if len(untracked) != 1 || untracked[0].Rel != "untracked.go" || untracked[0].GitPath != "sub/untracked.go" {
			t.Fatalf("PorcelainUntrackedPaths = %+v", untracked)
		}

		dirty := PorcelainDirtyFiles(entries, "sub", false)
		if !slices.Contains(dirty, "new_name.go") || !slices.Contains(dirty, "untracked.go") || !slices.Contains(dirty, "other/outside.go") {
			t.Fatalf("PorcelainDirtyFiles = %v", dirty)
		}

		wtDiv := PorcelainDivergentPaths(entries, "sub", false, PorcelainDivergentWorktree, nil)
		wtRels := make([]string, len(wtDiv))
		for i, p := range wtDiv {
			wtRels[i] = p.Rel
		}
		wantWT := []string{"new_name.go", "copied.go", "worktree_only.go", "both.go"}
		if !slices.Equal(wtRels, wantWT) {
			t.Fatalf("PorcelainDivergentWorktree = %v, want %v", wtRels, wantWT)
		}

		headDiv := PorcelainDivergentPaths(entries, "sub", false, PorcelainDivergentHead, nil)
		headRels := make([]string, len(headDiv))
		for i, p := range headDiv {
			headRels[i] = p.Rel
		}
		wantHead := []string{"new_name.go", "old_name.go", "both.go"}
		if !slices.Equal(headRels, wantHead) {
			t.Fatalf("PorcelainDivergentHead = %v, want %v", headRels, wantHead)
		}

		bothDiv := PorcelainDivergentPaths(entries, "sub", false, PorcelainDivergentStagedAndWorktree, nil)
		bothRels := make([]string, len(bothDiv))
		for i, p := range bothDiv {
			bothRels[i] = p.Rel
		}
		wantBoth := []string{"new_name.go", "old_name.go", "both.go"}
		if !slices.Equal(bothRels, wantBoth) {
			t.Fatalf("PorcelainDivergentStagedAndWorktree = %v, want %v", bothRels, wantBoth)
		}
	})

	t.Run("run_porcelain_status_z_in_git_repo", func(t *testing.T) {
		t.Parallel()
		repo := initTestGitRepoForEngines(t)
		writeFileForEnginesTest(t, repo, "a.txt", []byte("one\n"))
		runGitForEnginesTest(t, repo, "add", "a.txt")
		runGitForEnginesTest(t, repo, "commit", "-m", "init")
		writeFileForEnginesTest(t, repo, "a.txt", []byte("two\n"))
		writeFileForEnginesTest(t, repo, "new.txt", []byte("three\n"))

		raw, err := RunPorcelainStatusZ(context.Background(), repo, ".", "all")
		if err != nil {
			t.Fatalf("RunPorcelainStatusZ: %v", err)
		}
		entries := ParsePorcelainZ(raw)
		if len(entries) != 2 {
			t.Fatalf("expected 2 porcelain entries, got %+v", entries)
		}
	})

	t.Run("dot_repo_subpath_porcelain_helpers", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			"RM new_name.go",
			"old_name.go",
			" M worktree_only.go",
			"MM both.go",
			"?? untracked.go",
			"!! ignored.log",
			"",
		}, "\x00")
		entries := ParsePorcelainZ(raw)

		for _, ci := range []bool{false, true} {
			changed := PorcelainChangedPaths(entries, ".", ci)
			wantChanged := []string{"new_name.go", "old_name.go", "worktree_only.go", "both.go", "untracked.go"}
			if !slices.Equal(changed, wantChanged) {
				t.Errorf("PorcelainChangedPaths(\".\", ci=%v) = %v, want %v", ci, changed, wantChanged)
			}

			untracked := PorcelainUntrackedPaths(entries, ".", ci)
			if len(untracked) != 1 || untracked[0].Rel != "untracked.go" || untracked[0].GitPath != "untracked.go" {
				t.Errorf("PorcelainUntrackedPaths(\".\", ci=%v) = %+v", ci, untracked)
			}

			wtDiv := PorcelainDivergentPaths(entries, ".", ci, PorcelainDivergentWorktree, nil)
			wtRels := make([]string, len(wtDiv))
			for i, p := range wtDiv {
				wtRels[i] = p.Rel
			}
			wantWT := []string{"new_name.go", "worktree_only.go", "both.go"}
			if !slices.Equal(wtRels, wantWT) {
				t.Errorf("PorcelainDivergentPaths(\".\", ci=%v, worktree) = %v, want %v", ci, wtRels, wantWT)
			}

			headDiv := PorcelainDivergentPaths(entries, ".", ci, PorcelainDivergentHead, nil)
			headRels := make([]string, len(headDiv))
			for i, p := range headDiv {
				headRels[i] = p.Rel
			}
			wantHead := []string{"new_name.go", "old_name.go", "both.go"}
			if !slices.Equal(headRels, wantHead) {
				t.Errorf("PorcelainDivergentPaths(\".\", ci=%v, head) = %v, want %v", ci, headRels, wantHead)
			}
		}
	})
}

func TestSynthesizeUntrackedDiff(t *testing.T) {
	t.Parallel()

	if got := EscapeSyntheticDiffPath("a\\b\nc\rd\te"); got != `a\\b\nc\rd\te` {
		t.Fatalf("EscapeSyntheticDiffPath() = %q", got)
	}

	root := t.TempDir()
	writeFileForEnginesTest(t, root, "hello.txt", []byte("line1\nline2\n"))
	writeFileForEnginesTest(t, root, "empty.txt", []byte(""))
	writeFileForEnginesTest(t, root, "bin.dat", []byte{0x01, 0x00, 0x02})
	writeFileForEnginesTest(t, root, "bad_utf8.txt", []byte{'a', 0xff, 'b', '\n'})
	writeFileForEnginesTest(t, root, "big_text.txt", []byte(strings.Repeat("x", 200)))
	writeFileForEnginesTest(t, root, "big_bin.dat", append([]byte{0x00}, []byte(strings.Repeat("y", 200))...))

	hasSymlink := false
	if runtime.GOOS != "windows" {
		if err := os.Symlink("hello.txt", filepath.Join(root, "link.txt")); err == nil {
			hasSymlink = true
		}
	}

	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("os.OpenRoot: %v", err)
	}
	defer rootHandle.Close()

	silentRes := SynthesizeUntrackedDiff(rootHandle, []string{"hello.txt", "empty.txt", "bin.dat", "bad_utf8.txt", "big_text.txt"}, UntrackedDiffOptions{
		MaxFileBytes: 64,
		RequireUTF8:  true,
		GitPaths:     []string{"sub/hello.txt", "sub/empty.txt", "sub/bin.dat", "sub/bad_utf8.txt", "sub/big_text.txt"},
		TransformHeaderPath: func(_, safeGit string) string {
			return safeGit + "#tag"
		},
	})
	if len(silentRes.StatLines) != 0 {
		t.Fatalf("expected no stat lines when EmitDiagnostics=false, got %v", silentRes.StatLines)
	}
	if len(silentRes.AddedRelPaths) != 5 {
		t.Fatalf("AddedRelPaths len = %d, want 5", len(silentRes.AddedRelPaths))
	}
	if !strings.Contains(silentRes.Diff, "+++ b/sub/hello.txt#tag\n@@ -0,0 +1,2 @@\n+line1\n+line2\n") {
		t.Fatalf("unexpected silent diff:\n%s", silentRes.Diff)
	}
	if strings.Contains(silentRes.Diff, "new file mode") || strings.Contains(silentRes.Diff, "bad_utf8") || strings.Contains(silentRes.Diff, "bin.dat") {
		t.Fatalf("silent mode leaked skipped entries:\n%s", silentRes.Diff)
	}

	diagPaths := []string{"hello.txt", "empty.txt", "bin.dat", "bad_utf8.txt", "big_text.txt", "big_bin.dat"}
	if hasSymlink {
		diagPaths = append(diagPaths, "link.txt")
	}
	diagPaths = append(diagPaths, "extra_omitted.txt")
	maxFiles := len(diagPaths) - 1

	diagRes := SynthesizeUntrackedDiff(rootHandle, diagPaths, UntrackedDiffOptions{
		MaxFiles:        maxFiles,
		MaxFileBytes:    64,
		MaxTotalBytes:   1024,
		RequireUTF8:     false,
		EmitDiagnostics: true,
	})
	for _, wantSub := range []string{
		"new file mode 100644\n--- /dev/null\n+++ b/hello.txt\n@@ -0,0 +1,2 @@\n+line1\n+line2\n",
		"diff --git a/empty.txt b/empty.txt\nnew file mode 100644\n--- /dev/null\n+++ b/empty.txt\n",
		"Binary files /dev/null and b/bin.dat differ",
		"Binary files /dev/null and b/big_bin.dat differ",
		"+a\uFFFDb\n",
		"exceeds pre-commit diff byte cap",
		"additional untracked file(s) omitted",
	} {
		if !strings.Contains(diagRes.Diff, wantSub) {
			t.Errorf("diagnostic diff missing %q:\n%s", wantSub, diagRes.Diff)
		}
	}
	if hasSymlink && !strings.Contains(diagRes.Diff, "symlink or non-regular file skipped for safety") {
		t.Errorf("diagnostic diff missing symlink skip notice:\n%s", diagRes.Diff)
	}
}

func TestDoublestarBlockedAndIgnoreGlobs(t *testing.T) {
	t.Parallel()

	t.Run("dir_only_rules", func(t *testing.T) {
		t.Parallel()
		for _, p := range []string{"foo", "a/foo", "a/b/foo"} {
			if MatchesBlockedStagedGlob(p, []string{"foo/"}) {
				t.Errorf("dirOnly foo/ erroneously matched file %q", p)
			}
		}
		for _, p := range []string{"foo/bar", "a/foo/bar", "a/foo/b/c"} {
			if !MatchesBlockedStagedGlob(p, []string{"foo/"}) {
				t.Errorf("dirOnly foo/ failed to match nested file %q", p)
			}
		}
	})

	t.Run("posix_path_match_and_ignore_glob_matcher", func(t *testing.T) {
		t.Parallel()
		posixCases := []struct {
			normRel string
			pattern string
			want    bool
		}{
			{"src/foo/bar.py", "*.py", true},
			{"src/foo/bar.py", "foo/bar.py", true},
			{"src/foo/bar.py", "foo/b?r.py", true},
			{"src/foo/bar.py", "foo/b[a-c]r.py", true},
			{"src/foo/bar.py", "foo/b[!a-c]r.py", false},
			{"src/foo/bar.py", "/src/foo/bar.py", false},
			{"src/foo/bar.py", "foo/bar.py/", true},
			{"a/b", "**", true},
			{"a/b", "**/**", true},
			{"foo", "**/foo", true},
			{"a/b/foo", "**/foo", true},
			{"bar/foo", "foo/**", true},
			{"bar/foo/baz/qux", "foo/**", true},
			{"x/a/y/z/b", "a/**/b", true},
			{"a/b/c", "a/**/b", false},
			{"p/a/q/b/r/c", "a/**/b/**/c", true},
			{"p/a/b/c", "a/**/b/**/c", true},
			{"p/a/q/b/r/d", "a/**/b/**/c", false},
			{"tests/fixtures/deep/sub/test_x.py", "**/fixtures/**/*.py", true},
			{"tests/fixtures/test_x.py", "**/fixtures/**/*.py", true},
			{"tests/fixtures/sub/keep_test.go", "fixtures/*", false},
			{"tests/fixtures/widget.test.ts", "fixtures/*", true},
		}
		for _, tc := range posixCases {
			if got := PosixPathMatch(tc.normRel, tc.pattern); got != tc.want {
				t.Errorf("PosixPathMatch(%q, %q) = %v, want %v", tc.normRel, tc.pattern, got, tc.want)
			}
			m := CompileIgnoreGlobs([]string{tc.pattern})
			if got := m.MatchPosixSuffix(tc.normRel); got != tc.want {
				t.Errorf("MatchPosixSuffix(%q, %q) = %v, want %v", tc.normRel, tc.pattern, got, tc.want)
			}
		}

		for _, glob := range []string{
			"tests//**",
			"tests///**",
			"a/**//**",
			"tests/sub///**",
			"/**",
			"fixtures/*",
			"tests/fixtures/*.py",
			"tests*fixtures/**/",
			"tests*fixtures/**/**",
		} {
			m := CompileIgnoreGlobs([]string{glob})
			for _, dir := range []string{"tests", "tests/sub", "tests/fixtures", "tests/sub/fixtures", "tests/a"} {
				if m.ShouldPruneDir(dir) {
					t.Errorf("glob %q erroneously pruned dir %q", glob, dir)
				}
			}
			if glob == "tests*fixtures/**/" || glob == "tests*fixtures/**/**" {
				if m.Match("tests/sub/fixtures/test_a.py") {
					t.Errorf("glob %q erroneously matched tests/sub/fixtures/test_a.py", glob)
				}
			}
		}

		pruneMatcher := CompileIgnoreGlobs([]string{"**/generated/**", "tests/vendor/*"})
		if !pruneMatcher.ShouldPruneDir("tests/deep/generated") {
			t.Errorf("expected **/generated/** to prune tests/deep/generated")
		}
		if !pruneMatcher.ShouldPruneDir("tests/vendor") {
			t.Errorf("expected tests/vendor/* to prune tests/vendor")
		}
		if pruneMatcher.ShouldPruneDir("tests/unit") {
			t.Errorf("did not expect tests/unit to be pruned")
		}

		ciTrue := true
		ciFalse := false
		if !CompileIgnoreGlobsWithOptions([]string{"TESTS/FIXTURES/*"}, IgnoreGlobOptions{CaseInsensitiveFnmatch: &ciTrue}).Match("tests/fixtures/a.py") {
			t.Errorf("expected case-insensitive fnmatch to match")
		}
		if CompileIgnoreGlobsWithOptions([]string{"TESTS/FIXTURES/*"}, IgnoreGlobOptions{CaseInsensitiveFnmatch: &ciFalse}).Match("tests/fixtures/a.py") {
			t.Errorf("expected case-sensitive fnmatch not to match")
		}
	})

	t.Run("match_audit_path_pattern", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			path string
			pat  string
			ci   bool
			want bool
		}{
			{"internal/billing/ledger.go", "internal/billing/**", false, true},
			{"internal/billing/sub/ledger.go", "internal/billing/**", false, true},
			{"internal/billing", "internal/billing/**", false, true},
			{"custom/OldGuard.go", "custom/oldguard.go", true, true},
			{"custom/OldGuard.go", "custom/oldguard.go", false, false},
			{"docs/bench_notes.md", "docs/bench_*.md", false, true},
			{"docs/sub/bench_notes.md", "docs/bench_*.md", false, false},
			{"db/migrations/001.sql", "*.sql", false, true},
			{"internal/auth/jwt.go", "internal/auth", false, true},
			{"internal/authz/jwt.go", "internal/auth", false, false},
		}
		for _, tc := range cases {
			if got := MatchAuditPathPattern(tc.path, tc.pat, tc.ci); got != tc.want {
				t.Errorf("MatchAuditPathPattern(%q, %q, %v) = %v, want %v", tc.path, tc.pat, tc.ci, got, tc.want)
			}
		}
	})
}
