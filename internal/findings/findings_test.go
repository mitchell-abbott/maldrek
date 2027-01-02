package findings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/nits"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func strPtr(s string) *string { return &s }

func initGitRepo(t *testing.T, repo, branch string) {
	t.Helper()
	testutil.CloneGitRepo(t, repo, "main")
	if err := os.WriteFile(filepath.Join(repo, ".gitkeep"), []byte(""), 0o644); err != nil {
		t.Fatalf("write .gitkeep: %v", err)
	}
	testutil.RunGit(t, repo, "add", ".")
	testutil.RunGit(t, repo, "commit", "-m", "init")
	if branch != "" && branch != "main" {
		testutil.SetBranchPureFS(t, repo, branch)
	}
}

func createSymlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatalf("os.Symlink(%q, %q): %v", target, link, err)
	}
}

func readFileText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", p, err)
	}
	return string(b)
}

func writeUserConfigForTest(t *testing.T, home string, configure func(*config.UserConfigInitOptions)) {
	t.Helper()
	userPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("UserConfigPath: %v", err)
	}
	opts := config.DefaultUserConfigInitOptions()
	opts.Force = true
	if configure != nil {
		configure(&opts)
	}
	if _, err := config.WriteUserConfig(userPath, opts); err != nil {
		t.Fatalf("WriteUserConfig: %v", err)
	}
}

func newTempHome(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return tmp, home
}

func newFindingsTestRepo(t *testing.T, ctx context.Context, parent, name string, opts installer.InitOptions) string {
	t.Helper()
	repo := filepath.Join(parent, name)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, repo, opts); err != nil {
		t.Fatalf("InitRepo(%s): %v", name, err)
	}
	return repo
}

func withSimulatedJunction(t *testing.T, targetPath string, fn func()) {
	t.Helper()
	resolved, err := fsutil.ResolveExistingPrefix(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	origLinkFn := isSymlinkOrJunction
	isSymlinkOrJunction = func(p string) (bool, error) {
		if equalCleanPath(p, resolved) {
			return true, nil
		}
		return origLinkFn(p)
	}
	defer func() { isSymlinkOrJunction = origLinkFn }()
	fn()
}

func replaceFindingsWithSymlink(t *testing.T, repo, outsidePath, outsideContent string) string {
	t.Helper()
	if err := os.WriteFile(outsidePath, []byte(outsideContent), 0o644); err != nil {
		t.Fatal(err)
	}
	findingsFile := filepath.Join(repo, "docs", "findings.md")
	if err := os.Remove(findingsFile); err != nil {
		t.Fatal(err)
	}
	createSymlinkOrSkip(t, outsidePath, findingsFile)
	return findingsFile
}

func newExternalStateHome(t *testing.T, tmp, name string) (string, string) {
	t.Helper()
	symHome := filepath.Join(tmp, name)
	if err := os.MkdirAll(symHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserConfigForTest(t, symHome, func(o *config.UserConfigInitOptions) {
		o.StateMode = "external"
	})
	base, err := config.ExternalStateBase(config.ResolveOptions{HomeDir: symHome})
	if err != nil {
		t.Fatal(err)
	}
	return symHome, base
}

func setupSymlinkedExternalStateAncestor(t *testing.T, tmp, repoName, outsideName, homeName string) (string, string, string) {
	t.Helper()
	repoDir := filepath.Join(tmp, repoName)
	outsideDir := filepath.Join(tmp, outsideName)
	for _, d := range []string{repoDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	symHome, base := newExternalStateHome(t, tmp, homeName)
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	createSymlinkOrSkip(t, outsideDir, filepath.Join(base, "maldrek"))
	return repoDir, outsideDir, symHome
}

func TestFindingsRecordAndDropSingleFilePreservesDroppedAndEscapesGFM(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp, home := newTempHome(t)
	repo := newFindingsTestRepo(t, ctx, tmp, "repo", installer.InitOptions{
		Timezone:     strPtr("America/Chicago"),
		ClockFormat:  strPtr("12h"),
		ScaffoldDocs: false,
	})
	initGitRepo(t, repo, "feat/ledger-cli")

	// 1. Auto-scaffolds docs/findings.md, replaces placeholder row, escapes pipes/backticks/newlines.
	rec1, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID:    "F1|a`b",
		Status:       "Open",
		Summary:      "Handle a|b\r\nand c\\|d safely",
		BranchStatus: "In Review (Round 1)",
		Step:         "Round 1 Review",
		HomeDir:      home,
		Now:          &fixedNow,
	})
	if err != nil {
		t.Fatalf("RecordFinding 1: %v", err)
	}
	if !rec1.CreatedFile || rec1.UpdatedExisting || !rec1.Written || rec1.File != "docs/findings.md" {
		t.Fatalf("unexpected rec1: %+v", rec1)
	}

	findingsPath := filepath.Join(repo, "docs", "findings.md")
	text1 := readFileText(t, findingsPath)
	if strings.Contains(text1, "| \u2014 | \u2014 | None yet |") {
		t.Fatalf("placeholder row not removed:\n%s", text1)
	}
	for _, want := range []string{
		"``F1\\|a`b``",
		"Handle a\\|b and c\\|d safely",
		"In Review (Round 1)",
		"- **Round 1 Review (Dec 11, 2026, 11:13 PM CST):** Handle a|b and c\\|d safely",
	} {
		if !strings.Contains(text1, want) {
			t.Fatalf("expected %q in:\n%s", want, text1)
		}
	}

	// 2. Updating existing finding ID edits row in place rather than duplicating it.
	rec1Update, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F1|a`b",
		Status:    "Resolved (Round 1 Fix)",
		Summary:   "Fixed pipe|handling across parser",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("RecordFinding update: %v", err)
	}
	if !rec1Update.UpdatedExisting {
		t.Fatalf("expected UpdatedExisting=true")
	}
	text2 := readFileText(t, findingsPath)
	if got := strings.Count(text2, "``F1\\|a`b``"); got != 1 {
		t.Fatalf("expected 1 occurrence of ID, got %d:\n%s", got, text2)
	}
	if !strings.Contains(text2, "Resolved (Round 1 Fix)") {
		t.Fatalf("expected updated status in:\n%s", text2)
	}

	// 3. Dropping an existing finding and a new finding preserves both rows with reasons & timestamps.
	rec2, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F2",
		Status:    "Open",
		Summary:   "Hypothetical edge case",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || rec2.UpdatedExisting {
		t.Fatalf("RecordFinding F2: err=%v updated=%v", err, rec2 != nil && rec2.UpdatedExisting)
	}

	droppedExisting, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "F2",
		Reason:    "Outside Bar | no real instance",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("DropFinding F2: %v", err)
	}
	if !droppedExisting.UpdatedExisting || droppedExisting.Status != "Dropped" {
		t.Fatalf("unexpected droppedExisting: %+v", droppedExisting)
	}

	droppedNew, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "F3",
		Reason:    "Style-only nit moved to nits/",
		Summary:   "Naming polish",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("DropFinding F3: %v", err)
	}
	if droppedNew.UpdatedExisting || droppedNew.Status != "Dropped" {
		t.Fatalf("unexpected droppedNew: %+v", droppedNew)
	}

	text3 := readFileText(t, findingsPath)
	wantF2 := "`F2` | Dropped | Hypothetical edge case \u2014 Dropped: Outside Bar \\| no real instance (Dec 11, 2026, 11:13 PM CST)"
	wantF3 := "`F3` | Dropped | Naming polish \u2014 Dropped: Style-only nit moved to nits/ (Dec 11, 2026, 11:13 PM CST)"
	if !strings.Contains(text3, wantF2) {
		t.Fatalf("missing F2 drop row %q in:\n%s", wantF2, text3)
	}
	if !strings.Contains(text3, wantF3) {
		t.Fatalf("missing F3 drop row %q in:\n%s", wantF3, text3)
	}

	// 4. 5-column table layout (`| ID | Triage | Bar | Status | Summary |`) is preserved cleanly.
	fiveColContent := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (CT) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `feat/ledger-cli` | Dec 11, 2026, 9:00 PM CST | Active | Review |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| \u2014 | \u2014 | \u2014 | \u2014 | None yet |\n"
	if err := os.WriteFile(findingsPath, []byte(fiveColContent), 0o644); err != nil {
		t.Fatal(err)
	}

	fiveRec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "R1-1",
		Status:    "Resolved",
		Triage:    "Keep",
		Bar:       "Bug",
		Summary:   "Pinned bug fix",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("RecordFinding 5-col: %v", err)
	}
	if !strings.Contains(readFileText(t, findingsPath), "| `R1-1` | Keep | Bug | Resolved | Pinned bug fix |") {
		t.Fatalf("5-col row missing; rendered=%q", fiveRec.RenderedMarkdown)
	}

	// Updating R1-1 without specifying triage/bar preserves existing triage & bar columns.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "R1-1",
		Status:    "Verified",
		Summary:   "Re-verified fix",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("RecordFinding 5-col update: %v", err)
	}
	if !strings.Contains(readFileText(t, findingsPath), "| `R1-1` | Keep | Bug | Verified | Re-verified fix |") {
		t.Fatalf("5-col triage/bar not preserved:\n%s", readFileText(t, findingsPath))
	}

	// 5. Refuses deletion statuses (including backtick-wrapped) and empty drop reason.
	for _, badStatus := range []string{"delete", "DELETED", "remove", "`removed`"} {
		_, err := RecordFinding(ctx, repo, RecordOptions{
			FindingID: "R1-1",
			Status:    badStatus,
			Summary:   "nope",
			HomeDir:   home,
		})
		var fe *FindingsError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "never deleted") {
			t.Fatalf("expected FindingsError(never deleted) for status %q, got %v", badStatus, err)
		}
	}
	_, err = DropFinding(ctx, repo, DropOptions{
		FindingID: "R1-1",
		Reason:    "   ",
		HomeDir:   home,
	})
	var fe *FindingsError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("expected FindingsError(reason), got %v", err)
	}

	// 6. Control / Unicode line-break / BiDi chars in summary, reason, and step never split rows or inject headings.
	ctrlRec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "R1-CTRL",
		Status:    "Open",
		Summary:   "Alpha\x1c## Injected\x1eBeta\u2028Gamma\u202e\x07",
		Step:      "Step\x1cOne\u202e\x1eCheck",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("ctrl RecordFinding: %v", err)
	}
	for _, bad := range []string{"\x1c", "\x1e", "\u2028", "\u202e", "\x07", "\n"} {
		if strings.Contains(ctrlRec.RenderedMarkdown, bad) {
			t.Fatalf("control char %q leaked into rendered_markdown: %q", bad, ctrlRec.RenderedMarkdown)
		}
	}

	ctrlDrop, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "R1-CTRL-DROP",
		Reason:    "Reason\x1c## Fake\x1eEnd\u202e",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("ctrl DropFinding: %v", err)
	}
	for _, bad := range []string{"\x1c", "\x1e", "\u202e"} {
		if strings.Contains(ctrlDrop.RenderedMarkdown, bad) {
			t.Fatalf("control char %q leaked into drop rendered_markdown: %q", bad, ctrlDrop.RenderedMarkdown)
		}
	}
	ctrlText := readFileText(t, findingsPath)
	if strings.Contains(ctrlText, "\n## Injected") || strings.Contains(ctrlText, "\n## Fake") {
		t.Fatalf("injected heading found in:\n%s", ctrlText)
	}
	if !strings.Contains(ctrlText, "- **Step One Check (") {
		t.Fatalf("sanitized step missing in:\n%s", ctrlText)
	}

	// 7. Linear-time H2 section scanning sanity check (zero ReDoS on long whitespace runs).
	longH2 := "## a" + strings.Repeat(" ", 20_000) + "b"
	start := time.Now()
	secs := findSections([]string{longH2})
	elapsed := time.Since(start)
	if len(secs) != 1 {
		t.Fatalf("findSections did not match longH2: got %+v", secs)
	}
	if elapsed > testutil.LinearBudget(3*time.Second) {
		t.Fatalf("findSections took %v (expected <= %v)", elapsed, testutil.LinearBudget(3*time.Second))
	}
	if emptySecs := findSections([]string{"##    "}); len(emptySecs) != 0 {
		t.Fatalf("findSections must not match whitespace-only heading: got %+v", emptySecs)
	}
}

func TestFindingsCompleteAndArchiveSingleFileWithKeepRecent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Timezone:     strPtr("America/Chicago"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	initGitRepo(t, repo, "feat/alpha")

	t1 := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	// Record a dropped finding first to verify completion & archiving NEVER delete Dropped rows.
	if _, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "D-1",
		Reason:    "Intentional design choice",
		HomeDir:   home,
		Now:       &t1,
	}); err != nil {
		t.Fatalf("DropFinding D-1: %v", err)
	}

	comp1, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/first"),
		MergeCommit: "1111111",
		Summary:     "First branch | pipe",
		HomeDir:     home,
		Now:         &t1,
	})
	if err != nil {
		t.Fatalf("CompleteBranch 1: %v", err)
	}
	if !comp1.Written || comp1.Timestamp != "Dec 10, 2026, 12:00 CST" {
		t.Fatalf("unexpected comp1: %+v", comp1)
	}

	comp2, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/second"),
		MergeCommit: "2222222",
		Summary:     "Second branch",
		HomeDir:     home,
		Now:         &t2,
	})
	if err != nil || !comp2.Written {
		t.Fatalf("CompleteBranch 2: err=%v res=%+v", err, comp2)
	}

	comp3, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/third"),
		MergeCommit: "abcdef1234",
		Summary:     "Third branch",
		HomeDir:     home,
		Now:         &t3,
	})
	if err != nil || !comp3.Written {
		t.Fatalf("CompleteBranch 3: err=%v res=%+v", err, comp3)
	}

	findingsPath := filepath.Join(repo, "docs", "findings.md")
	beforeArch := readFileText(t, findingsPath)
	if !strings.Contains(beforeArch, "## Completed Branches") || !strings.Contains(beforeArch, "Completed (Dec 11, 2026, 23:13 CST)") {
		t.Fatalf("missing Completed Branches content:\n%s", beforeArch)
	}
	// Newest completed branch is prepended first.
	i3 := strings.Index(beforeArch, "`feat/third`")
	i2 := strings.Index(beforeArch, "`feat/second`")
	i1 := strings.Index(beforeArch, "`feat/first`")
	if !(i3 >= 0 && i3 < i2 && i2 < i1) {
		t.Fatalf("unexpected order in Completed Branches: i3=%d i2=%d i1=%d", i3, i2, i1)
	}

	// Dry-run archive with KeepRecent=1 touches nothing.
	dryArch, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		KeepRecent: 1,
		DryRun:     true,
		HomeDir:    home,
	})
	if err != nil {
		t.Fatalf("dry ArchiveFindings: %v", err)
	}
	if dryArch.ArchivedCount != 2 || dryArch.Written {
		t.Fatalf("unexpected dryArch: %+v", dryArch)
	}
	archivePath := filepath.Join(repo, "docs", "findings-archive.md")
	if _, err := os.Stat(archivePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run should not create archive file")
	}

	// Real archive with KeepRecent=1 moves the 2 older rows to docs/findings-archive.md.
	archRes, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		KeepRecent: 1,
		HomeDir:    home,
	})
	if err != nil {
		t.Fatalf("ArchiveFindings: %v", err)
	}
	if archRes.ArchivedCount != 2 || archRes.ArchiveFile != "docs/findings-archive.md" || !archRes.Written {
		t.Fatalf("unexpected archRes: %+v", archRes)
	}

	mainAfter := readFileText(t, findingsPath)
	archiveText := readFileText(t, archivePath)
	if !strings.Contains(mainAfter, "`feat/third`") || strings.Contains(mainAfter, "`feat/second`") || strings.Contains(mainAfter, "`feat/first`") {
		t.Fatalf("unexpected mainAfter:\n%s", mainAfter)
	}
	if !strings.Contains(mainAfter, "`D-1`") || !strings.Contains(mainAfter, "Dropped") {
		t.Fatalf("Dropped finding removed from mainAfter:\n%s", mainAfter)
	}
	if !strings.Contains(archiveText, "`feat/second`") || !strings.Contains(archiveText, "`feat/first`") || !strings.Contains(archiveText, "First branch \\| pipe") {
		t.Fatalf("unexpected archiveText:\n%s", archiveText)
	}

	// Re-completing same row and archiving again deduplicates exact lines in archive.
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/second"),
		MergeCommit: "2222222",
		Summary:     "Second branch",
		HomeDir:     home,
		Now:         &t2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveFindings(ctx, repo, ArchiveOptions{KeepRecent: 0, HomeDir: home}); err != nil {
		t.Fatal(err)
	}
	archiveText2 := readFileText(t, archivePath)
	if got := strings.Count(archiveText2, "`feat/second`"); got != 1 {
		t.Fatalf("expected deduplicated archive count 1, got %d:\n%s", got, archiveText2)
	}

	// Branch switch updates `Started (CT)` instead of reusing prior branch's Started timestamp.
	switchFixture := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (CT) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `feat/branch-a` | Dec 10, 2026, 12:00 CST | Active | Sweep |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Status | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| \u2014 | \u2014 | None yet |\n\n" +
		"## Completed Branches\n\n" +
		"| Branch | Started | Completed | Merge Commit | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| \u2014 | \u2014 | \u2014 | \u2014 | None yet |\n"
	if err := os.WriteFile(findingsPath, []byte(switchFixture), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID:    "SW-1",
		Status:       "Open",
		Summary:      "Switch test",
		Branch:       strPtr("feat/branch-b"),
		BranchStatus: "In Review",
		HomeDir:      home,
		Now:          &t2,
	}); err != nil {
		t.Fatal(err)
	}
	afterSwitch := readFileText(t, findingsPath)
	if !strings.Contains(afterSwitch, "| `feat/branch-b` | Dec 11, 2026, 12:00 CST | In Review | Sweep |") {
		t.Fatalf("branch switch did not update Started:\n%s", afterSwitch)
	}

	// Completing a different branch-c sets Started to `—` (never copies branch-b's Started).
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/branch-c"),
		Summary:     "Completed branch C",
		MergeCommit: "3333333",
		Force:       true,
		HomeDir:     home,
		Now:         &t3,
	}); err != nil {
		t.Fatal(err)
	}
	afterCompC := readFileText(t, findingsPath)
	if !strings.Contains(afterCompC, "| `feat/branch-c` | \u2014 | Completed (Dec 11, 2026, 23:13 CST) | Completed branch C |") {
		t.Fatalf("branch-c overview row wrong:\n%s", afterCompC)
	}
	if !strings.Contains(afterCompC, "| `feat/branch-c` | \u2014 | Dec 11, 2026, 23:13 CST | `3333333` | Completed branch C |") {
		t.Fatalf("branch-c completed row wrong:\n%s", afterCompC)
	}

	// Pre-existing findings-archive.md with mismatched column count reconciles cleanly.
	narrowArchive := "# Archived Completed Branches\n\n" +
		"| Branch | Completed | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| `feat/old` | Dec 9, 2026, 10:00 CST | Prior archived row |\n"
	if err := os.WriteFile(archivePath, []byte(narrowArchive), 0o644); err != nil {
		t.Fatal(err)
	}
	archNarrow, err := ArchiveFindings(ctx, repo, ArchiveOptions{KeepRecent: 0, HomeDir: home})
	if err != nil || archNarrow.ArchivedCount != 1 {
		t.Fatalf("archNarrow failed: err=%v res=%+v", err, archNarrow)
	}
	if !strings.Contains(readFileText(t, archivePath), "| `feat/branch-c` | Dec 11, 2026, 23:13 CST | Completed branch C |") {
		t.Fatalf("reconciled narrow row missing:\n%s", readFileText(t, archivePath))
	}

	// Self-overwrite guard: docs.findings named findings-archive.md fails closed without overwriting.
	selfRepo := filepath.Join(tmp, "self_archive_repo")
	if err := os.MkdirAll(selfRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, selfRepo, installer.InitOptions{
		DocsFindings: strPtr("docs/findings-archive.md"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, selfRepo, "feat/self")
	if _, err := CompleteBranch(ctx, selfRepo, CompleteOptions{
		Branch:  strPtr("feat/self"),
		Summary: "Keep intact",
		HomeDir: home,
		Now:     &t3,
	}); err != nil {
		t.Fatal(err)
	}
	selfFile := filepath.Join(selfRepo, "docs", "findings-archive.md")
	beforeSelf := readFileText(t, selfFile)
	_, err = ArchiveFindings(ctx, selfRepo, ArchiveOptions{KeepRecent: 0, HomeDir: home})
	var fe *FindingsError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "into itself") {
		t.Fatalf("expected FindingsError(into itself), got %v", err)
	}
	if readFileText(t, selfFile) != beforeSelf {
		t.Fatalf("self-archive modified file on error")
	}

	// Linear-time column reconciliation (no O(R * C_src * C_dst) blowup on wide mismatched headers).
	wideSrc := make([]string, 500)
	wideDst := make([]string, 500)
	for i := 0; i < 500; i++ {
		wideSrc[i] = fmt.Sprintf("SrcCol%d", i)
		wideDst[i] = fmt.Sprintf("DstCol%d", i)
	}
	wideRows := make([][]string, 20)
	for r := 0; r < 20; r++ {
		row := make([]string, 500)
		for c := 0; c < 500; c++ {
			row[c] = fmt.Sprintf("v%d_%d", r, c)
		}
		wideRows[r] = row
	}
	tStart := time.Now()
	colMapInfo := buildArchiveColMap(wideSrc, wideDst)
	if colMapInfo.matchedAny {
		t.Fatalf("expected matchedAny=false for disjoint headers")
	}
	for _, wr := range wideRows {
		got := reconcileArchiveRow(wr, wideSrc, wideDst, &colMapInfo)
		if !reflect.DeepEqual(got, wr) {
			t.Fatalf("wide positional reconcile mismatch")
		}
	}
	if !reflect.DeepEqual(reconcileArchiveRow(wideRows[0], wideSrc, wideDst, nil), wideRows[0]) {
		t.Fatalf("direct reconcileArchiveRow mismatch")
	}
	if elapsed := time.Since(tStart); elapsed > testutil.LinearBudget(5*time.Second) {
		t.Fatalf("wide reconciliation took %v (expected <= %v)", elapsed, testutil.LinearBudget(5*time.Second))
	}

	// Positional overflow fallback and semantic/exact mapping invariants preserved.
	if got := reconcileArchiveRow([]string{"a", "b", "c"}, []string{"SrcX", "SrcY", "SrcZ"}, []string{"DstP", "DstQ"}, nil); !reflect.DeepEqual(got, []string{"a", "b; c"}) {
		t.Fatalf("positional overflow got %v", got)
	}
	if got := reconcileArchiveRow(
		[]string{"`feat/x`", "t0", "t1", "`abc1234`", "ok"},
		[]string{"Branch", "Started (CT)", "Completed (CT)", "Merge Commit", "Summary"},
		[]string{"SHA", "Started", "Branch", "Notes"},
		nil,
	); !reflect.DeepEqual(got, []string{"`abc1234`", "t0", "`feat/x`", "ok"}) {
		t.Fatalf("semantic mapping got %v", got)
	}
}

func TestFindingsPerBranchDirectoryLifecycleArchiveAndDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp, home := newTempHome(t)
	// Trailing slash on docs.findings ("docs/findings/") must work identically to "docs/findings".
	repo := newFindingsTestRepo(t, ctx, tmp, "team_repo", installer.InitOptions{
		DocsFindings: strPtr("docs/findings/"),
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: true,
	})
	initGitRepo(t, repo, "feat/billing/retries_v2")

	slug, err := SlugifyBranchName("feat/billing/retries_v2")
	if err != nil || slug != "feat-billing-retries_v2" {
		t.Fatalf("SlugifyBranchName got %q, %v", slug, err)
	}
	for _, bad := range []string{"README", "archive", "   ", "///", strings.Repeat("a", 121)} {
		if _, err := SlugifyBranchName(bad); err == nil {
			t.Fatalf("expected SlugifyBranchName(%q) to fail", bad)
		}
	}

	// 1. Record & drop in per-branch file.
	rec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "B1",
		Status:    "Open",
		Summary:   "Retry backoff off by one",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("RecordFinding per-branch: %v", err)
	}
	if rec.StorageMode != "per_branch_dir" || rec.File != "docs/findings/feat-billing-retries_v2.md" {
		t.Fatalf("unexpected per-branch rec: %+v", rec)
	}
	branchFile := filepath.Join(repo, "docs", "findings", "feat-billing-retries_v2.md")
	if _, err := os.Stat(branchFile); err != nil {
		t.Fatalf("expected branch file to exist: %v", err)
	}

	drp, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "B2",
		Reason:    "Covered by unit test",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || drp.File != rec.File {
		t.Fatalf("DropFinding per-branch: err=%v drp=%+v", err, drp)
	}
	text := readFileText(t, branchFile)
	if !strings.Contains(text, "## Dropped Findings") ||
		!strings.Contains(text, "`B2` | Dropped | Covered by unit test (Dec 12, 2026, 05:13 UTC)") {
		t.Fatalf("unexpected per-branch drop text:\n%s", text)
	}

	// 2. Complete branch updates top status table without removing Dropped Findings.
	comp, err := CompleteBranch(ctx, repo, CompleteOptions{
		Summary:     "All checks green",
		MergeCommit: "deadbeef",
		Force:       true,
		HomeDir:     home,
		Now:         &fixedNow,
	})
	if err != nil || comp.StorageMode != "per_branch_dir" {
		t.Fatalf("CompleteBranch per-branch: err=%v comp=%+v", err, comp)
	}
	textAfterComp := readFileText(t, branchFile)
	for _, want := range []string{"Completed (Dec 12, 2026, 05:13 UTC)", "`deadbeef`", "`B2`"} {
		if !strings.Contains(textAfterComp, want) {
			t.Fatalf("expected %q in:\n%s", want, textAfterComp)
		}
	}

	// 3. Archive moves file atomically into docs/findings/archive/<slug>.md.
	arch, err := ArchiveFindings(ctx, repo, ArchiveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ArchiveFindings per-branch: %v", err)
	}
	if arch.ArchivedCount != 1 || arch.Deleted || arch.ArchiveFile != "docs/findings/archive/feat-billing-retries_v2.md" {
		t.Fatalf("unexpected arch: %+v", arch)
	}
	if _, err := os.Stat(branchFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected source branch file to be moved")
	}
	archivedPath := filepath.Join(repo, "docs", "findings", "archive", "feat-billing-retries_v2.md")
	if _, err := os.Stat(archivedPath); err != nil {
		t.Fatalf("expected archived file to exist: %v", err)
	}

	// 4. Explicit Delete honors DryRun first, then deletes branch file.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "B3",
		Status:    "Resolved",
		Summary:   "Second branch item",
		Branch:    strPtr("chore/cleanup"),
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	cleanupFile := filepath.Join(repo, "docs", "findings", "chore-cleanup.md")
	if _, err := os.Stat(cleanupFile); err != nil {
		t.Fatal(err)
	}

	dryDel, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("chore/cleanup"),
		Delete:  true,
		DryRun:  true,
		HomeDir: home,
	})
	if err != nil || !dryDel.Deleted || dryDel.Written {
		t.Fatalf("unexpected dryDel: err=%v res=%+v", err, dryDel)
	}
	if _, err := os.Stat(cleanupFile); err != nil {
		t.Fatalf("dry-run delete should not remove file")
	}

	realDel, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("chore/cleanup"),
		Delete:  true,
		HomeDir: home,
	})
	if err != nil || !realDel.Deleted || !realDel.Written {
		t.Fatalf("unexpected realDel: err=%v res=%+v", err, realDel)
	}
	if _, err := os.Stat(cleanupFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cleanup file to be deleted")
	}
	// README.md is never touched or targetable.
	if _, err := os.Stat(filepath.Join(repo, "docs", "findings", "README.md")); err != nil {
		t.Fatalf("expected README.md to remain intact: %v", err)
	}
}

func TestFindingsGlobalModesLightProfileDisabledAndSecurityGuards(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp, home := newTempHome(t)

	// 1. Global Mode (chat): zero files written inside repo; returns rendered Markdown.
	chatRepo := filepath.Join(tmp, "global_chat_repo")
	if err := os.MkdirAll(chatRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	chatRec, err := RecordFinding(ctx, chatRepo, RecordOptions{
		FindingID:    "G1",
		Status:       "Open",
		Summary:      "Chat-only finding",
		Triage:       "Keep",
		Bar:          "Bug",
		Branch:       strPtr("feat/chat"),
		BranchStatus: "In Review",
		Step:         "Round 1",
		HomeDir:      home,
		Now:          &fixedNow,
	})
	if err != nil {
		t.Fatalf("chat RecordFinding: %v", err)
	}
	if chatRec.Mode != "global" || chatRec.StateMode != "chat" || chatRec.StorageMode != "chat" || chatRec.Written || chatRec.File != "" {
		t.Fatalf("unexpected chatRec: %+v", chatRec)
	}
	if !strings.Contains(chatRec.RenderedMarkdown, "`G1`") || !strings.Contains(chatRec.RenderedMarkdown, "Branch status: In Review") {
		t.Fatalf("unexpected chat rendered markdown: %q", chatRec.RenderedMarkdown)
	}
	entries, _ := os.ReadDir(chatRepo)
	if len(entries) != 0 {
		t.Fatalf("chat mode wrote files to repo: %v", entries)
	}

	chatDrop, err := DropFinding(ctx, chatRepo, DropOptions{
		FindingID: "G2",
		Reason:    "Out of bar",
		Branch:    strPtr("feat/chat"),
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || chatDrop.Written || !strings.Contains(chatDrop.RenderedMarkdown, "Dropped") {
		t.Fatalf("unexpected chatDrop: err=%v res=%+v", err, chatDrop)
	}

	chatComp, err := CompleteBranch(ctx, chatRepo, CompleteOptions{
		Summary:     "Done in chat",
		Branch:      strPtr("feat/chat"),
		MergeCommit: "1234567",
		HomeDir:     home,
		Now:         &fixedNow,
	})
	if err != nil || chatComp.Written || !strings.Contains(chatComp.RenderedMarkdown, "`1234567`") {
		t.Fatalf("unexpected chatComp: err=%v res=%+v", err, chatComp)
	}

	chatArch, err := ArchiveFindings(ctx, chatRepo, ArchiveOptions{HomeDir: home})
	if err != nil || chatArch.Written {
		t.Fatalf("unexpected chatArch: err=%v res=%+v", err, chatArch)
	}
	entries, _ = os.ReadDir(chatRepo)
	if len(entries) != 0 {
		t.Fatalf("chat mode left files in repo: %v", entries)
	}

	// 2. Global Mode (external): writes strictly inside ExternalStateDir(repo)/findings.md and findings-archive.md.
	extHome := filepath.Join(tmp, "ext_home")
	if err := os.MkdirAll(extHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserConfigForTest(t, extHome, func(o *config.UserConfigInitOptions) {
		o.StateMode = "external"
		o.Timezone = "UTC"
		o.ClockFormat = "24h"
	})
	extRec, err := RecordFinding(ctx, chatRepo, RecordOptions{
		FindingID: "E1",
		Status:    "Open",
		Summary:   "External finding",
		Branch:    strPtr("feat/ext"),
		HomeDir:   extHome,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("external RecordFinding: %v", err)
	}
	if extRec.Mode != "global" || extRec.StateMode != "external" || !extRec.Written {
		t.Fatalf("unexpected extRec: %+v", extRec)
	}
	extDir, err := config.ExternalStateDir(chatRepo, config.ResolveOptions{HomeDir: extHome})
	if err != nil {
		t.Fatal(err)
	}
	expectedExtFile := filepath.Join(extDir, "findings.md")
	if !equalCleanPath(extRec.File, expectedExtFile) {
		t.Fatalf("extRec.File=%q, want %q", extRec.File, expectedExtFile)
	}
	if _, err := os.Stat(expectedExtFile); err != nil {
		t.Fatalf("expected external findings.md to exist: %v", err)
	}
	if _, err := CompleteBranch(ctx, chatRepo, CompleteOptions{
		Summary:     "External done",
		Branch:      strPtr("feat/ext"),
		MergeCommit: "abcdef0",
		Force:       true,
		HomeDir:     extHome,
		Now:         &fixedNow,
	}); err != nil {
		t.Fatalf("external CompleteBranch: %v", err)
	}
	extArch, err := ArchiveFindings(ctx, chatRepo, ArchiveOptions{KeepRecent: 0, HomeDir: extHome})
	if err != nil || extArch.ArchivedCount != 1 || !extArch.Written {
		t.Fatalf("external ArchiveFindings failed: err=%v res=%+v", err, extArch)
	}
	if _, err := os.Stat(filepath.Join(extDir, "findings-archive.md")); err != nil {
		t.Fatalf("expected external findings-archive.md to exist: %v", err)
	}
	if _, err := DropFinding(ctx, chatRepo, DropOptions{
		FindingID: "E-DROP",
		Reason:    "Out of bar external",
		Branch:    strPtr("feat/ext"),
		HomeDir:   extHome,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("external DropFinding: %v", err)
	}
	if runtime.GOOS != "windows" {
		stateBase, err := config.ExternalStateBase(config.ResolveOptions{HomeDir: extHome})
		if err != nil {
			t.Fatalf("ExternalStateBase: %v", err)
		}
		for _, dirPath := range []string{
			stateBase,
			filepath.Join(stateBase, "maldrek"),
			filepath.Join(stateBase, "maldrek", "repos"),
			extDir,
		} {
			info, statErr := os.Stat(dirPath)
			if statErr != nil {
				t.Fatalf("stat external findings dir %s: %v", dirPath, statErr)
			}
			perm := info.Mode().Perm()
			if perm&0o077 != 0 || perm != 0o700 {
				t.Errorf("external findings dir %s perm = %04o, want 0700 (owner-only)", dirPath, perm)
			}
		}
		for _, filePath := range []string{
			expectedExtFile,
			filepath.Join(extDir, "findings-archive.md"),
		} {
			info, statErr := os.Stat(filePath)
			if statErr != nil {
				t.Fatalf("stat external findings file %s: %v", filePath, statErr)
			}
			perm := info.Mode().Perm()
			if perm&0o077 != 0 || perm != 0o600 {
				t.Errorf("external findings file %s perm = %04o, want 0600 (owner-only)", filePath, perm)
			}
		}
	}
	entries, _ = os.ReadDir(chatRepo)
	if len(entries) != 0 {
		t.Fatalf("external mode touched repo dir: %v", entries)
	}

	// 3. Excluded mode fails closed with FindingsError.
	exclHome := filepath.Join(tmp, "excl_home")
	if err := os.MkdirAll(exclHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserConfigForTest(t, exclHome, func(o *config.UserConfigInitOptions) {
		o.ExcludePaths = []string{chatRepo}
	})
	_, err = RecordFinding(ctx, chatRepo, RecordOptions{
		FindingID: "X1",
		Status:    "Open",
		Summary:   "No",
		HomeDir:   exclHome,
	})
	var fe *FindingsError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "excluded") {
		t.Fatalf("expected excluded FindingsError, got %v", err)
	}

	// 4. Light profile with docs.findings enabled works, while disabled docs.findings = "" fails closed.
	lightRepo := filepath.Join(tmp, "light_repo")
	if err := os.MkdirAll(lightRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, lightRepo, installer.InitOptions{
		Profile:      strPtr("light"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	lightRec, err := RecordFinding(ctx, lightRepo, RecordOptions{
		FindingID: "L1",
		Status:    "Open",
		Summary:   "Light profile record",
		Branch:    strPtr("feat/light"),
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || !lightRec.Written {
		t.Fatalf("light profile record failed: err=%v res=%+v", err, lightRec)
	}
	if runtime.GOOS != "windows" {
		projInfo, statErr := os.Stat(filepath.Join(lightRepo, "docs", "findings.md"))
		if statErr != nil {
			t.Fatalf("stat project findings.md: %v", statErr)
		}
		if got := projInfo.Mode().Perm(); got != 0o644 {
			t.Errorf("project findings.md perm = %04o, want 0644", got)
		}
	}

	disabledRepo := filepath.Join(tmp, "disabled_repo")
	if err := os.MkdirAll(disabledRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, disabledRepo, installer.InitOptions{
		Profile:      strPtr("light"),
		DocsFindings: strPtr(""),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = RecordFinding(ctx, disabledRepo, RecordOptions{
		FindingID: "X1",
		Status:    "Open",
		Summary:   "No",
		HomeDir:   home,
	})
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected disabled FindingsError, got %v", err)
	}

	// 5. Security guards: invalid merge-commit SHA, --delete in single-file mode, negative --keep-recent.
	secRepo := filepath.Join(tmp, "sec_repo")
	if err := os.MkdirAll(secRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, secRepo, installer.InitOptions{ScaffoldDocs: true}); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, secRepo, "feat/sec")

	for _, badSHA := range []string{"abc123", "zzzzzzz", "deadbeef;rm -rf /", strings.Repeat("a", 65)} {
		_, err := CompleteBranch(ctx, secRepo, CompleteOptions{
			Summary:     "Done",
			MergeCommit: badSHA,
			HomeDir:     home,
		})
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "merge commit SHA") {
			t.Fatalf("expected merge commit SHA FindingsError for %q, got %v", badSHA, err)
		}
	}

	_, err = ArchiveFindings(ctx, secRepo, ArchiveOptions{Delete: true, HomeDir: home})
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "--delete is not allowed") {
		t.Fatalf("expected --delete FindingsError, got %v", err)
	}

	_, err = ArchiveFindings(ctx, secRepo, ArchiveOptions{KeepRecent: -1, HomeDir: home})
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "--keep-recent") {
		t.Fatalf("expected --keep-recent FindingsError, got %v", err)
	}

	// 6. Windows reserved DOS device stems rejected as branch slug.
	for _, badStem := range []string{"con", "CON", "nul", "prn", "aux", "com1", "com9", "lpt1", "lpt9"} {
		_, err := SlugifyBranchName(badStem)
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "reserved") {
			t.Fatalf("expected reserved FindingsError for %q, got %v", badStem, err)
		}
	}

	// 7. Auto-detected git branch containing Unicode line separator is sanitized.
	origHook := detectGitBranchHook
	detectGitBranchHook = func(_ context.Context, _ string) string {
		return "feat/auto\u2028branch\u202ename"
	}
	defer func() { detectGitBranchHook = origHook }()

	autoComp, err := CompleteBranch(ctx, chatRepo, CompleteOptions{
		Summary: "Sanitized auto branch",
		HomeDir: home,
		Now:     &fixedNow,
	})
	detectGitBranchHook = origHook
	if err != nil {
		t.Fatalf("autoComp failed: %v", err)
	}
	if autoComp.Branch != "feat/auto branchname" || strings.Contains(autoComp.RenderedMarkdown, "\n") {
		t.Fatalf("auto branch not sanitized cleanly: branch=%q md=%q", autoComp.Branch, autoComp.RenderedMarkdown)
	}
}

func TestFindingsSymlinkAndJunctionGuards(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp, home := newTempHome(t)

	// 1. Simulated junction rejection (works on all OSes including Windows without admin).
	juncRepo := newFindingsTestRepo(t, ctx, tmp, "junc_repo", installer.InitOptions{ScaffoldDocs: true})
	var err error
	withSimulatedJunction(t, filepath.Join(juncRepo, "docs", "findings.md"), func() {
		_, err = RecordFinding(ctx, juncRepo, RecordOptions{
			FindingID: "J1",
			Status:    "Open",
			Summary:   "Blocked junction",
			Branch:    strPtr("feat/junc"),
			HomeDir:   home,
			Now:       &fixedNow,
		})
	})
	var ce *config.ConfigError
	if !errors.As(err, &ce) || !errors.Is(err, fsutil.ErrSymlinkOrJunction) {
		t.Fatalf("expected ConfigError wrapping ErrSymlinkOrJunction, got %v", err)
	}

	// 2. Real symlink target in Project Mode rejected with ConfigError.
	secRepo := newFindingsTestRepo(t, ctx, tmp, "sec_repo", installer.InitOptions{ScaffoldDocs: true})
	replaceFindingsWithSymlink(t, secRepo, filepath.Join(tmp, "outside_findings.md"), "# Outside\n")

	_, err = RecordFinding(ctx, secRepo, RecordOptions{
		FindingID: "S1",
		Status:    "Open",
		Summary:   "No escape",
		Branch:    strPtr("feat/sym"),
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if !errors.As(err, &ce) || !strings.Contains(strings.ToLower(err.Error()), "symlink") {
		t.Fatalf("expected ConfigError(symlink), got %v", err)
	}

	// 3. Symlinked intermediate ancestors in Global external state (`maldrek` and `maldrek/repos`) fail closed.
	chatRepo, outsideExt, symHome1 := setupSymlinkedExternalStateAncestor(t, tmp, "global_repo", "outside_ext_findings", "sym_ext_home_1")

	_, err = RecordFinding(ctx, chatRepo, RecordOptions{
		FindingID: "EXT-SYM-1",
		Status:    "Open",
		Summary:   "No escape via maldrek symlink",
		Branch:    strPtr("feat/ext"),
		HomeDir:   symHome1,
		Now:       &fixedNow,
	})
	var fe *FindingsError
	if !errors.As(err, &fe) || !strings.Contains(strings.ToLower(err.Error()), "symlink") {
		t.Fatalf("expected FindingsError(symlink) for maldrek symlink, got %v", err)
	}
	if entries, _ := os.ReadDir(outsideExt); len(entries) != 0 {
		t.Fatalf("symlink escape wrote outside: %v", entries)
	}

	symHome2, base2 := newExternalStateHome(t, tmp, "sym_ext_home_2")
	if err := os.MkdirAll(filepath.Join(base2, "maldrek"), 0o755); err != nil {
		t.Fatal(err)
	}
	createSymlinkOrSkip(t, outsideExt, filepath.Join(base2, "maldrek", "repos"))

	_, err = RecordFinding(ctx, chatRepo, RecordOptions{
		FindingID: "EXT-SYM-2",
		Status:    "Open",
		Summary:   "No escape via repos symlink",
		Branch:    strPtr("feat/ext"),
		HomeDir:   symHome2,
		Now:       &fixedNow,
	})
	if !errors.As(err, &fe) || !strings.Contains(strings.ToLower(err.Error()), "symlink") {
		t.Fatalf("expected FindingsError(symlink) for repos symlink, got %v", err)
	}
	if entries, _ := os.ReadDir(outsideExt); len(entries) != 0 {
		t.Fatalf("symlink escape via repos wrote outside: %v", entries)
	}
}

func TestFindingsFencedCodeTablesAndJSONContract(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp, home := newTempHome(t)
	repo := newFindingsTestRepo(t, ctx, tmp, "fence_repo", installer.InitOptions{
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: false,
	})

	// File containing fenced-code fake sections and fake tables before real sections/tables.
	fencedDoc := "# Findings & Sweep Log\n\n" +
		"```markdown\n" +
		"## Kept Findings\n\n" +
		"| ID | Status | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| `FAKE-1` | Open | Inside backtick fence |\n" +
		"```\n\n" +
		"## Current Branch\n\n" +
		"| Branch | Status | Notes |\n" +
		"| --- | --- | --- |\n" +
		"| `feat/fences` | Active | Checking fences |\n\n" +
		"## Kept Findings\n\n" +
		"~~~markdown\n" +
		"| ID | Status | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| `FAKE-2` | Open | Inside tilde fence |\n" +
		"~~~\n\n" +
		"| ID | Status | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| \u2014 | \u2014 | None yet |\n"

	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(findingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(findingsPath, []byte(fencedDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "REAL-1",
		Status:    "Open",
		Summary:   "Real finding outside fences",
		Branch:    strPtr("feat/fences"),
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("RecordFinding with fences: %v", err)
	}

	after := readFileText(t, findingsPath)
	if !strings.Contains(after, "| `FAKE-1` | Open | Inside backtick fence |") {
		t.Fatalf("fenced backtick example altered:\n%s", after)
	}
	if !strings.Contains(after, "| `FAKE-2` | Open | Inside tilde fence |") {
		t.Fatalf("fenced tilde example altered:\n%s", after)
	}
	if !strings.Contains(after, "| `REAL-1` | Open | Real finding outside fences |") {
		t.Fatalf("real finding not inserted into real table:\n%s", after)
	}
	if strings.Contains(after, "| \u2014 | \u2014 | None yet |") {
		t.Fatalf("placeholder row in real table was not replaced:\n%s", after)
	}

	// Verify exact 18-key JSON payload parity with Python v0.9.0.
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	wantKeys := []string{
		"action",
		"mode",
		"state_mode",
		"storage_mode",
		"file",
		"archive_file",
		"branch",
		"finding_id",
		"status",
		"timestamp",
		"created_file",
		"updated_existing",
		"archived_count",
		"deleted",
		"written",
		"dry_run",
		"rendered_markdown",
		"detail",
	}
	if len(decoded) != len(wantKeys) {
		t.Fatalf("JSON key count = %d, want %d; decoded=%v", len(decoded), len(wantKeys), decoded)
	}
	for _, k := range wantKeys {
		if _, ok := decoded[k]; !ok {
			t.Fatalf("missing JSON key %q in %v", k, decoded)
		}
	}
}

func TestFindingsNoOpAndMissingSectionEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "edge_repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Archive on non-existent findings file is a clean no-op.
	noFileArch, err := ArchiveFindings(ctx, repo, ArchiveOptions{HomeDir: home})
	if err != nil || noFileArch.ArchivedCount != 0 || noFileArch.Written || noFileArch.Detail != "findings file does not exist" {
		t.Fatalf("unexpected noFileArch: err=%v res=%+v", err, noFileArch)
	}

	// 2. CompleteBranch without git branch and without --branch fails closed.
	_, err = CompleteBranch(ctx, repo, CompleteOptions{
		Summary: "Missing branch",
		HomeDir: home,
		Now:     &fixedNow,
	})
	var fe *FindingsError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "pass --branch explicitly") {
		t.Fatalf("expected missing branch FindingsError, got %v", err)
	}

	// 3. Minimal file with no sections: RecordFinding appends `## Kept Findings`,
	// DropFinding appends `## Dropped Findings`, ArchiveFindings reports no Completed Branches.
	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(findingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(findingsPath, []byte("# Minimal Log\n\nJust prose.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	noSecArch, err := ArchiveFindings(ctx, repo, ArchiveOptions{HomeDir: home})
	if err != nil || noSecArch.ArchivedCount != 0 || noSecArch.Detail != "no Completed Branches section to archive" {
		t.Fatalf("unexpected noSecArch: err=%v res=%+v", err, noSecArch)
	}

	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "M1",
		Status:    "Open",
		Summary:   "Appended section item",
		Triage:    "Keep",
		Bar:       "Bug",
		Branch:    strPtr("feat/min"),
		Step:      "Round 1",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("RecordFinding minimal: %v", err)
	}
	if _, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "M2",
		Reason:    "Not in Bar",
		Branch:    strPtr("feat/min"),
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("DropFinding minimal: %v", err)
	}
	minText := readFileText(t, findingsPath)
	for _, want := range []string{"## Kept Findings", "| `M1` | Keep | Bug | Open | Appended section item |", "- **Round 1 (", "`M2`"} {
		if !strings.Contains(minText, want) {
			t.Fatalf("expected %q in minimal doc:\n%s", want, minText)
		}
	}

	// 4. KeepRecent larger than row count is a clean no-op (never panics).
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Summary: "One completed row",
		Branch:  strPtr("feat/min"),
		Force:   true,
		HomeDir: home,
		Now:     &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	keepBigArch, err := ArchiveFindings(ctx, repo, ArchiveOptions{KeepRecent: 5, HomeDir: home})
	if err != nil || keepBigArch.ArchivedCount != 0 || keepBigArch.Written {
		t.Fatalf("unexpected keepBigArch: err=%v res=%+v", err, keepBigArch)
	}

	// 5. Dry-run RecordFinding and DropFinding never modify file on disk.
	beforeDry := readFileText(t, findingsPath)
	dryRec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "DRY-1",
		Status:    "Open",
		Summary:   "Should not persist",
		Branch:    strPtr("feat/min"),
		DryRun:    true,
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || dryRec.Written || !dryRec.DryRun {
		t.Fatalf("unexpected dryRec: err=%v res=%+v", err, dryRec)
	}
	dryDrop, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "DRY-2",
		Reason:    "Should not persist",
		Branch:    strPtr("feat/min"),
		DryRun:    true,
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil || dryDrop.Written || !dryDrop.DryRun {
		t.Fatalf("unexpected dryDrop: err=%v res=%+v", err, dryDrop)
	}
	if readFileText(t, findingsPath) != beforeDry {
		t.Fatalf("dry-run modified findings file")
	}

	// 6. Per-branch dir archive on missing branch file fails closed.
	teamRepo := filepath.Join(tmp, "missing_branch_team_repo")
	if err := os.MkdirAll(teamRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, teamRepo, installer.InitOptions{
		DocsFindings: strPtr("docs/findings"),
		ScaffoldDocs: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = ArchiveFindings(ctx, teamRepo, ArchiveOptions{
		Branch:  strPtr("feat/nonexistent"),
		HomeDir: home,
	})
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing branch file FindingsError, got %v", err)
	}
}

func TestFindingsPerBranchArchiveRefusesSymlinkArchiveDirAndSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 5, 13, 0, 0, time.UTC)

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "per_branch_sym_repo")
	outsideArchive := filepath.Join(tmp, "outside_archive")
	outsideSrc := filepath.Join(tmp, "outside_src.md")
	outsideDst := filepath.Join(tmp, "outside_dst.md")
	for _, dir := range []string{home, repo, outsideArchive} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const outsideSrcContent = "# Outside Source\n\nMust never be archived or deleted.\n"
	const outsideDstContent = "# Outside Target\n\nMust never be overwritten.\n"
	if err := os.WriteFile(outsideSrc, []byte(outsideSrcContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideDst, []byte(outsideDstContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		DocsFindings: strPtr("docs/findings"),
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: true,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}

	// Create a valid per-branch findings file.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "PB-1",
		Status:    "Resolved",
		Summary:   "Contained per-branch finding",
		Branch:    strPtr("feat/sym-archive"),
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("RecordFinding: %v", err)
	}
	branchFile := filepath.Join(repo, "docs", "findings", "feat-sym-archive.md")
	origBranchContent := readFileText(t, branchFile)

	// 1. Refuse symlinked archive/ directory without leaking writes outside containmentRoot.
	archiveDir := filepath.Join(repo, "docs", "findings", "archive")
	createSymlinkOrSkip(t, outsideArchive, archiveDir)

	var ce *config.ConfigError
	_, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("feat/sym-archive"),
		HomeDir: home,
	})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for symlinked archive/, got %v", err)
	}
	if entries, readErr := os.ReadDir(outsideArchive); readErr != nil || len(entries) != 0 {
		t.Fatalf("symlinked archive/ leaked writes outside containmentRoot: err=%v entries=%v", readErr, entries)
	}
	if got := readFileText(t, branchFile); got != origBranchContent {
		t.Fatalf("source branch file modified or removed on symlinked archive/ error")
	}

	// Replace symlinked archive/ with a real directory for subsequent checks.
	if err := os.Remove(archiveDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 2. Refuse symlinked destination file inside archive/ without leaking writes outside containmentRoot.
	symDst := filepath.Join(archiveDir, "feat-sym-archive.md")
	createSymlinkOrSkip(t, outsideDst, symDst)
	_, err = ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("feat/sym-archive"),
		HomeDir: home,
	})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for symlinked archive dst, got %v", err)
	}
	if got := readFileText(t, outsideDst); got != outsideDstContent {
		t.Fatalf("symlinked archive dst overwrote file outside containmentRoot: %q", got)
	}
	if got := readFileText(t, branchFile); got != origBranchContent {
		t.Fatalf("source branch file modified on symlinked archive dst error")
	}
	if err := os.Remove(symDst); err != nil {
		t.Fatal(err)
	}

	// 3. Refuse symlinked source file for both archive and delete without leaking writes or removing target.
	symSrc := filepath.Join(repo, "docs", "findings", "feat-sym-src.md")
	createSymlinkOrSkip(t, outsideSrc, symSrc)

	_, err = ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("feat/sym-src"),
		HomeDir: home,
	})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for symlinked source archive, got %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(archiveDir, "feat-sym-src.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("symlinked source should not create archived file, statErr=%v", statErr)
	}
	if got := readFileText(t, outsideSrc); got != outsideSrcContent {
		t.Fatalf("outside source file altered: %q", got)
	}

	_, err = ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("feat/sym-src"),
		Delete:  true,
		HomeDir: home,
	})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for symlinked source delete, got %v", err)
	}
	if _, statErr := os.Lstat(symSrc); statErr != nil {
		t.Fatalf("symlinked source should not have been removed: %v", statErr)
	}
	if err := removeContainedFile(symSrc, repo); !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected removeContainedFile to refuse symlink with containment error, got %v", err)
	}

	// 4. Positive control: valid contained per-branch archive copies content atomically and removes source.
	arch, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		Branch:  strPtr("feat/sym-archive"),
		HomeDir: home,
	})
	if err != nil {
		t.Fatalf("ArchiveFindings positive control: %v", err)
	}
	if arch.ArchivedCount != 1 || !arch.Written || arch.ArchiveFile != "docs/findings/archive/feat-sym-archive.md" {
		t.Fatalf("unexpected arch result: %+v", arch)
	}
	if _, statErr := os.Lstat(branchFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected source branch file to be removed after archive, statErr=%v", statErr)
	}
	if got := readFileText(t, filepath.Join(archiveDir, "feat-sym-archive.md")); got != origBranchContent {
		t.Fatalf("archived content mismatch:\ngot:\n%s\nwant:\n%s", got, origBranchContent)
	}
}

func TestListFindingsSingleFileParsingAndStatusFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	for _, dir := range []string{home, repo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:      strPtr("standard"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	initGitRepo(t, repo, "feat/list-findings")

	fiveColDoc := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (CT) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `feat/list-findings` | Dec 13, 2026, 2:00 PM CT | Active | Sweep |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"```markdown\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `FAKE-FENCE` | Keep | Bug | Open | Inside fenced block |\n" +
		"```\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `R1-1` | Keep | Bug | Open | Handle a\\|b and c\\|d safely |\n" +
		"| ``R1-2\\|x`y`` | Keep | Security | Fixed in Round 1 (pending re-review) | Pending fresh re-audit |\n" +
		"| `R1-3` | Keep | Bug | Closed (verified by Round 2) | Resolved pipe bug |\n" +
		"| `R1-4` | Keep | Wrong docs | Resolved | Updated README |\n" +
		"| `R1-5` | Follow-up | Bug | Closed (merged in PR #99) | Closed follow-up must count as closed |\n" +
		"| `F-1` | Follow-up | Performance | Open | Track cache invalidation |\n" +
		"| `F-2` | Keep | Bug | Followup (deferred) | Retry jitter follow-up |\n" +
		"| `D-1` | Dropped | \u2014 | Dropped | Out of scope. **Reason:** Out of Bar \u2014 micro-optimization |\n" +
		"| `D-2` | Dropped | \u2014 | Dropped | Hypothetical edge case \u2014 Dropped: no real instance |\n" +
		"| `D-3` | Dropped | \u2014 | Dropped | \u2014 |\n" +
		"| `D-4` | Keep | \u2014 | Dropped | Dropped |\n" +
		"| `D-5` | Dropped | \u2014 | Dropped | Some item. **Reason:** |\n" +
		"| `D-6` | Dropped | \u2014 | Dropped | |\n\n" +
		"## Completed Branches\n\n" +
		"| Branch | Started (CT) | Merged (CT) | Merge Commit | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `feat/old` | Dec 10, 2026 | Dec 11, 2026 | `abcdef1` | Must never be parsed as finding |\n\n" +
		"## Post-Completed Notes\n\n" +
		"| ID | Status | Summary |\n" +
		"| --- | --- | --- |\n" +
		"| `POST-1` | Open | Must be ignored because it follows Completed Branches |\n"

	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(findingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(findingsPath, []byte(fiveColDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default ("") filter normalizes to "all" and parses every active row.
	allRes, err := ListFindings(ctx, repo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings(all): %v", err)
	}
	if allRes.Mode != config.ModeProject || allRes.StorageMode != "single_file" || !allRes.Exists {
		t.Fatalf("unexpected metadata: %+v", allRes)
	}
	if allRes.File != "docs/findings.md" || allRes.Branch != "feat/list-findings" || allRes.StatusFilter != "all" {
		t.Fatalf("unexpected file/branch/filter: %+v", allRes)
	}
	if allRes.TotalCount != 13 || allRes.OpenCount != 1 || allRes.ClosedCount != 4 || allRes.DroppedCount != 6 || allRes.OpenFollowupCount != 2 {
		t.Fatalf("unexpected counts: total=%d open=%d closed=%d dropped=%d followup=%d",
			allRes.TotalCount, allRes.OpenCount, allRes.ClosedCount, allRes.DroppedCount, allRes.OpenFollowupCount)
	}
	if allRes.MaxFollowupsBeforeCheckin != 0 || allRes.FollowupCheckinRequired {
		t.Fatalf("expected standard default max=0 checkin=false, got max=%d checkin=%v", allRes.MaxFollowupsBeforeCheckin, allRes.FollowupCheckinRequired)
	}
	wantMissing := []string{"D-3", "D-4", "D-5", "D-6"}
	if !reflect.DeepEqual(allRes.MissingDropReasons, wantMissing) {
		t.Fatalf("MissingDropReasons = %v, want %v", allRes.MissingDropReasons, wantMissing)
	}
	if len(allRes.Items) != 13 {
		t.Fatalf("len(Items) = %d, want 13", len(allRes.Items))
	}
	if allRes.Items[0].ID != "R1-1" || allRes.Items[0].Summary != "Handle a|b and c|d safely" || allRes.Items[0].Category != "open" {
		t.Fatalf("unescaped pipe / first item mismatch: %+v", allRes.Items[0])
	}
	if allRes.Items[1].ID != "R1-2|x`y" || allRes.Items[1].Category != "closed" {
		t.Fatalf("double-backtick / pipe ID mismatch: %+v", allRes.Items[1])
	}

	// Verify every valid StatusFilter (including mixed case) preserves full counts while filtering Items.
	filterCases := []struct {
		filter  string
		want    string
		wantIDs []string
	}{
		{"all", "all", []string{"R1-1", "R1-2|x`y", "R1-3", "R1-4", "R1-5", "F-1", "F-2", "D-1", "D-2", "D-3", "D-4", "D-5", "D-6"}},
		{"OPEN", "open", []string{"R1-1"}},
		{"Closed", "closed", []string{"R1-2|x`y", "R1-3", "R1-4", "R1-5"}},
		{"dropped", "dropped", []string{"D-1", "D-2", "D-3", "D-4", "D-5", "D-6"}},
		{"FollowUp", "followup", []string{"F-1", "F-2"}},
	}
	for _, tc := range filterCases {
		res, err := ListFindings(ctx, repo, ListOptions{StatusFilter: tc.filter, HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings(%q): %v", tc.filter, err)
		}
		if res.StatusFilter != tc.want {
			t.Fatalf("filter %q normalized to %q, want %q", tc.filter, res.StatusFilter, tc.want)
		}
		if res.TotalCount != 13 || res.OpenCount != 1 || res.ClosedCount != 4 || res.DroppedCount != 6 || res.OpenFollowupCount != 2 {
			t.Fatalf("filter %q mutated aggregate counts: %+v", tc.filter, res)
		}
		gotIDs := make([]string, len(res.Items))
		for i, item := range res.Items {
			gotIDs[i] = item.ID
		}
		if !reflect.DeepEqual(gotIDs, tc.wantIDs) {
			t.Fatalf("filter %q IDs = %v, want %v", tc.filter, gotIDs, tc.wantIDs)
		}
	}

	// Invalid status filter rejected with *FindingsError.
	for _, badFilter := range []string{"pending", "resolved", "follow-up", "bogus"} {
		_, err := ListFindings(ctx, repo, ListOptions{StatusFilter: badFilter, HomeDir: home})
		var fe *FindingsError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "invalid status filter") {
			t.Fatalf("expected invalid status filter FindingsError for %q, got %v", badFilter, err)
		}
	}

	// 4-column table layout (`| ID | Bar | Status | Summary |`) and subsequent `## ` stopping.
	fourColDoc := "# Findings & Sweep Log\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `C4-1` | Bug | Open | Pipe a\\|b in 4-col |\n" +
		"| `C4-2` | Security | Done | Hardened check |\n" +
		"| `C4-3` | \u2014 | Dropped | Out of Bar |\n\n" +
		"## Another Section\n\n" +
		"| ID | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `IGN-1` | Bug | Open | Must not be parsed |\n"
	fourRes := writeAndListFindingsWithCounts(t, ctx, repo, findingsPath, home, "followup", "4-col", fourColDoc, findingsCountExpectation{
		total:   3,
		open:    1,
		closed:  1,
		dropped: 1,
	})
	if len(fourRes.Items) != 0 || fourRes.Items == nil || len(fourRes.MissingDropReasons) != 0 || fourRes.MissingDropReasons == nil {
		t.Fatalf("expected non-nil empty slices, got items=%#v missing=%#v", fourRes.Items, fourRes.MissingDropReasons)
	}

	// Verify JSON encodes empty slices as [] (never null).
	rawJSON, err := json.Marshal(fourRes)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"items":[]`) || !strings.Contains(string(rawJSON), `"missing_drop_reasons":[]`) {
		t.Fatalf("expected non-null empty JSON arrays, got: %s", string(rawJSON))
	}

	// Multiple findings tables under one Active Branch / Kept Findings heading + bare dash status
	// placeholders in Dropped Findings classify cleanly.
	t.Run("MultipleTablesAndDroppedDashPlaceholders", func(t *testing.T) {
		multiDoc := "# Findings & Sweep Log\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"### Round 1\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `M1-1` | Keep | Bug | Closed | Fixed in round 1 |\n\n" +
			"### Round 2\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `M2-1` | Keep | Security | Open | Found in round 2 |\n" +
			"| `M2-2` | Follow-up | Bug | Open | Follow-up from round 2 |\n\n" +
			"## Dropped Findings\n\n" +
			"| ID | Status | Reason |\n" +
			"| --- | --- | --- |\n" +
			"| `DD-1` | - | Out of Bar (hyphen) |\n" +
			"| `DD-2` | -- | Out of Bar (double hyphen) |\n" +
			"| `DD-3` | \u2014 | Out of Bar (em dash) |\n" +
			"| `DD-4` | \u2013 | Out of Bar (en dash) |\n" +
			"| `DD-5` | \u2014 | \u2014 |\n"
		multiRes := writeAndListFindingsWithCounts(t, ctx, repo, findingsPath, home, "all", "multi-table", multiDoc, findingsCountExpectation{
			total:        8,
			open:         1,
			closed:       1,
			openFollowup: 1,
			dropped:      5,
		})
		wantIDs := []string{"M1-1", "M2-1", "M2-2", "DD-1", "DD-2", "DD-3", "DD-4", "DD-5"}
		gotIDs := make([]string, len(multiRes.Items))
		for i, it := range multiRes.Items {
			gotIDs[i] = it.ID
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("multi-table IDs = %v, want %v", gotIDs, wantIDs)
		}
		if !reflect.DeepEqual(multiRes.MissingDropReasons, []string{"DD-5"}) {
			t.Fatalf("MissingDropReasons = %v, want [DD-5]", multiRes.MissingDropReasons)
		}
	})
}

type findingsCountExpectation struct {
	total        int
	open         int
	closed       int
	openFollowup int
	dropped      int
}

func writeAndListFindingsWithCounts(
	t *testing.T,
	ctx context.Context,
	repo, findingsPath, home, statusFilter, label, doc string,
	want findingsCountExpectation,
) *FindingsListResult {
	t.Helper()
	if err := os.WriteFile(findingsPath, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ListFindings(ctx, repo, ListOptions{StatusFilter: statusFilter, HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings %s: %v", label, err)
	}
	if res.TotalCount != want.total || res.OpenCount != want.open || res.ClosedCount != want.closed ||
		res.OpenFollowupCount != want.openFollowup || res.DroppedCount != want.dropped {
		t.Fatalf("unexpected %s counts: %+v", label, res)
	}
	return res
}

func TestListFindingsFollowupCheckinBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	stdRepo := filepath.Join(tmp, "std_repo")
	lightRepo := filepath.Join(tmp, "light_repo")
	for _, dir := range []string{home, stdRepo, lightRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Standard profile defaults to zero-halt max_followups_before_checkin = 0.
	if _, err := installer.InitRepo(ctx, stdRepo, installer.InitOptions{
		Profile:      strPtr("standard"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	stdPath := filepath.Join(stdRepo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(stdPath), 0o755); err != nil {
		t.Fatal(err)
	}

	// Default standard (max_followups_before_checkin == 0): 3 open follow-ups do NOT trigger checkin.
	atMaxDoc := "# Findings\n\n## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `FU-1` | Follow-up | Bug | Open | First |\n" +
		"| `FU-2` | Follow-up | Bug | In progress | Second |\n" +
		"| `FU-3` | Follow-up | Bug | Closed | Already closed |\n"
	aboveMaxDoc := atMaxDoc + "| `FU-4` | Follow-up | Bug | Open | Third triggers checkin |\n"
	if err := os.WriteFile(stdPath, []byte(aboveMaxDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	resDefaultStd, err := ListFindings(ctx, stdRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if resDefaultStd.OpenFollowupCount != 3 || resDefaultStd.MaxFollowupsBeforeCheckin != 0 || resDefaultStd.FollowupCheckinRequired {
		t.Fatalf("default standard boundary: got open_followup=%d max=%d required=%v",
			resDefaultStd.OpenFollowupCount, resDefaultStd.MaxFollowupsBeforeCheckin, resDefaultStd.FollowupCheckinRequired)
	}

	// Explicitly configuring max_followups_before_checkin = 2 via .maldrek.local.toml enforces the boundary.
	if err := os.WriteFile(filepath.Join(stdRepo, config.LocalConfigFilename), []byte("[maldrek.hygiene]\nmax_followups_before_checkin = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Exactly at max (2 <= 2): FollowupCheckinRequired == false.
	if err := os.WriteFile(stdPath, []byte(atMaxDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	resAtMax, err := ListFindings(ctx, stdRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if resAtMax.OpenFollowupCount != 2 || resAtMax.MaxFollowupsBeforeCheckin != 2 || resAtMax.FollowupCheckinRequired {
		t.Fatalf("at max boundary: got open_followup=%d max=%d required=%v",
			resAtMax.OpenFollowupCount, resAtMax.MaxFollowupsBeforeCheckin, resAtMax.FollowupCheckinRequired)
	}

	// Above max (3 > 2): FollowupCheckinRequired == true (even when StatusFilter filters them out of Items).
	if err := os.WriteFile(stdPath, []byte(aboveMaxDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	resAbove, err := ListFindings(ctx, stdRepo, ListOptions{StatusFilter: "closed", HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if resAbove.OpenFollowupCount != 3 || !resAbove.FollowupCheckinRequired {
		t.Fatalf("above max boundary: got open_followup=%d required=%v",
			resAbove.OpenFollowupCount, resAbove.FollowupCheckinRequired)
	}
	if len(resAbove.Items) != 1 || resAbove.Items[0].ID != "FU-3" {
		t.Fatalf("closed filter items mismatch: %+v", resAbove.Items)
	}

	// Light profile: max_followups_before_checkin == 0 disables checkin threshold even with 3 open follow-ups.
	if _, err := installer.InitRepo(ctx, lightRepo, installer.InitOptions{
		Profile:      strPtr("light"),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	lightPath := filepath.Join(lightRepo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(lightPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lightPath, []byte(aboveMaxDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	resZeroMax, err := ListFindings(ctx, lightRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if resZeroMax.OpenFollowupCount != 3 || resZeroMax.MaxFollowupsBeforeCheckin != 0 || resZeroMax.FollowupCheckinRequired {
		t.Fatalf("max==0 boundary: got open_followup=%d max=%d required=%v",
			resZeroMax.OpenFollowupCount, resZeroMax.MaxFollowupsBeforeCheckin, resZeroMax.FollowupCheckinRequired)
	}
}

func TestListFindingsDirModeDisabledMissingAndConfigMatrixModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	tmp, home := newTempHome(t)

	// 1. Per-branch directory mode: reads active branch slug file (both Kept & Dropped sections) and handles missing branch file cleanly.
	dirRepo := newFindingsTestRepo(t, ctx, tmp, "dir_repo", installer.InitOptions{
		DocsFindings: strPtr("docs/findings"),
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: true,
	})
	initGitRepo(t, dirRepo, "feat/billing/list_v1")

	if _, err := RecordFinding(ctx, dirRepo, RecordOptions{
		FindingID: "PB-1",
		Status:    "Open",
		Summary:   "Active per-branch bug",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := DropFinding(ctx, dirRepo, DropOptions{
		FindingID: "PB-2",
		Reason:    "Covered by existing guard",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}

	dirRes, err := ListFindings(ctx, dirRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings dir-mode: %v", err)
	}
	if dirRes.StorageMode != "per_branch_dir" || !dirRes.Exists || dirRes.File != "docs/findings/feat-billing-list_v1.md" || dirRes.Branch != "feat/billing/list_v1" {
		t.Fatalf("unexpected dirRes metadata: %+v", dirRes)
	}
	if dirRes.TotalCount != 2 || dirRes.OpenCount != 1 || dirRes.DroppedCount != 1 || len(dirRes.MissingDropReasons) != 0 {
		t.Fatalf("unexpected dirRes counts: %+v", dirRes)
	}

	// Explicit --branch pointing to an uncreated per-branch file returns Exists=false, empty list, nil error.
	missingDirRes, err := ListFindings(ctx, dirRepo, ListOptions{
		Branch:  strPtr("chore/no-file-yet"),
		HomeDir: home,
	})
	if err != nil {
		t.Fatalf("ListFindings missing dir-mode branch: %v", err)
	}
	if missingDirRes.StorageMode != "per_branch_dir" || missingDirRes.Exists || missingDirRes.File != "docs/findings/chore-no-file-yet.md" || len(missingDirRes.Items) != 0 {
		t.Fatalf("unexpected missingDirRes: %+v", missingDirRes)
	}

	// 2. Light profile with empty docs.findings = "" returns StorageMode="disabled" cleanly.
	disabledRepo := filepath.Join(tmp, "disabled_repo")
	if err := os.MkdirAll(disabledRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, disabledRepo, installer.InitOptions{
		Profile:      strPtr("light"),
		DocsFindings: strPtr(""),
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	disRes, err := ListFindings(ctx, disabledRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings disabled: %v", err)
	}
	if disRes.Mode != config.ModeProject || disRes.StorageMode != "disabled" || disRes.Exists || disRes.FollowupCheckinRequired || len(disRes.Items) != 0 || disRes.Items == nil {
		t.Fatalf("unexpected disRes: %+v", disRes)
	}

	// 3. Missing single-file ledger returns Exists=false, empty list, nil error.
	missingSingleRepo := filepath.Join(tmp, "missing_single_repo")
	if err := os.MkdirAll(missingSingleRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InitRepo(ctx, missingSingleRepo, installer.InitOptions{
		ScaffoldDocs: false,
	}); err != nil {
		t.Fatal(err)
	}
	missRes, err := ListFindings(ctx, missingSingleRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings missing single-file: %v", err)
	}
	if missRes.Mode != config.ModeProject || missRes.StorageMode != "single_file" || missRes.Exists || missRes.File != "docs/findings.md" || len(missRes.Items) != 0 {
		t.Fatalf("unexpected missRes: %+v", missRes)
	}

	// 4. Global Mode (chat): returns empty list and never touches repo.
	globalRepo := filepath.Join(tmp, "global_repo")
	if err := os.MkdirAll(globalRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	chatRes, err := ListFindings(ctx, globalRepo, ListOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings global chat: %v", err)
	}
	if chatRes.Mode != config.ModeGlobal || chatRes.StateMode != "chat" || chatRes.StorageMode != "chat" || chatRes.Exists || len(chatRes.Items) != 0 {
		t.Fatalf("unexpected chatRes: %+v", chatRes)
	}
	if entries, _ := os.ReadDir(globalRepo); len(entries) != 0 {
		t.Fatalf("global chat touched repo: %v", entries)
	}

	// 5. Global Mode (external): missing file => Exists=false; existing external file => parsed cleanly; repo untouched.
	extHome := filepath.Join(tmp, "ext_home")
	if err := os.MkdirAll(extHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserConfigForTest(t, extHome, func(o *config.UserConfigInitOptions) {
		o.StateMode = "external"
		o.Timezone = "UTC"
		o.ClockFormat = "24h"
	})
	extEmpty, err := ListFindings(ctx, globalRepo, ListOptions{HomeDir: extHome})
	if err != nil {
		t.Fatalf("ListFindings external missing: %v", err)
	}
	if extEmpty.Mode != config.ModeGlobal || extEmpty.StateMode != "external" || extEmpty.StorageMode != "single_file" || extEmpty.Exists || len(extEmpty.Items) != 0 {
		t.Fatalf("unexpected extEmpty: %+v", extEmpty)
	}

	if _, err := RecordFinding(ctx, globalRepo, RecordOptions{
		FindingID: "EXT-1",
		Status:    "Open",
		Summary:   "External open item",
		Branch:    strPtr("feat/ext"),
		HomeDir:   extHome,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := DropFinding(ctx, globalRepo, DropOptions{
		FindingID: "EXT-2",
		Reason:    "External drop reason",
		Branch:    strPtr("feat/ext"),
		HomeDir:   extHome,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	extPop, err := ListFindings(ctx, globalRepo, ListOptions{HomeDir: extHome})
	if err != nil {
		t.Fatalf("ListFindings external populated: %v", err)
	}
	if !extPop.Exists || extPop.TotalCount != 2 || extPop.OpenCount != 1 || extPop.DroppedCount != 1 {
		t.Fatalf("unexpected extPop: %+v", extPop)
	}
	if entries, _ := os.ReadDir(globalRepo); len(entries) != 0 {
		t.Fatalf("global external touched repo: %v", entries)
	}

	// 6. Excluded mode: returns excluded metadata, empty items, FollowupCheckinRequired=false, never touches repo.
	exclHome := filepath.Join(tmp, "excl_home")
	if err := os.MkdirAll(exclHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserConfigForTest(t, exclHome, func(o *config.UserConfigInitOptions) {
		o.ExcludePaths = []string{globalRepo}
	})
	exclRes, err := ListFindings(ctx, globalRepo, ListOptions{HomeDir: exclHome})
	if err != nil {
		t.Fatalf("ListFindings excluded: %v", err)
	}
	if exclRes.Mode != config.ModeExcluded || exclRes.StateMode != "excluded" || exclRes.StorageMode != "excluded" || exclRes.Exists || exclRes.FollowupCheckinRequired || len(exclRes.Items) != 0 {
		t.Fatalf("unexpected exclRes: %+v", exclRes)
	}
	if entries, _ := os.ReadDir(globalRepo); len(entries) != 0 {
		t.Fatalf("excluded mode touched repo: %v", entries)
	}
}

func TestListFindingsSymlinkAndJunctionRefusal(t *testing.T) {
	ctx := context.Background()
	tmp, home := newTempHome(t)

	// 1. Simulated junction refusal works on all OSes (including Windows without admin).
	juncRepo := newFindingsTestRepo(t, ctx, tmp, "junc_list_repo", installer.InitOptions{ScaffoldDocs: true})
	var err error
	withSimulatedJunction(t, filepath.Join(juncRepo, "docs", "findings.md"), func() {
		_, err = ListFindings(ctx, juncRepo, ListOptions{HomeDir: home})
	})
	var ce *config.ConfigError
	if !errors.As(err, &ce) || !errors.Is(err, fsutil.ErrSymlinkOrJunction) {
		t.Fatalf("expected ConfigError(ErrSymlinkOrJunction) for junction, got %v", err)
	}

	// 2. Unix symlinked docs/findings.md (both existing target and dangling target) refused in Project Mode.
	symRepo := newFindingsTestRepo(t, ctx, tmp, "sym_list_repo", installer.InitOptions{ScaffoldDocs: true})
	outside := filepath.Join(tmp, "outside_list_findings.md")
	findingsFile := replaceFindingsWithSymlink(
		t,
		symRepo,
		outside,
		"# Outside\n\n## Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `X1` | Open | Secret |\n",
	)

	_, err = ListFindings(ctx, symRepo, ListOptions{HomeDir: home})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for symlinked findings.md, got %v", err)
	}

	// Dangling symlink must also be refused rather than silently treated as Exists=false.
	if err := os.Remove(findingsFile); err != nil {
		t.Fatal(err)
	}
	createSymlinkOrSkip(t, filepath.Join(tmp, "does_not_exist.md"), findingsFile)
	_, err = ListFindings(ctx, symRepo, ListOptions{HomeDir: home})
	if !errors.As(err, &ce) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected ConfigError(containment) for dangling symlink, got %v", err)
	}

	// 3. Global external mode refuses symlinked ancestor directory (`maldrek`) and symlinked leaf `findings.md`.
	extRepo, _, symHomeAncestor := setupSymlinkedExternalStateAncestor(t, tmp, "ext_sym_repo", "outside_ext_dir", "sym_ext_ancestor_home")

	var fe *FindingsError
	_, err = ListFindings(ctx, extRepo, ListOptions{HomeDir: symHomeAncestor})
	if !errors.As(err, &fe) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected FindingsError(containment) for symlinked external ancestor, got %v", err)
	}

	symHomeLeaf, _ := newExternalStateHome(t, tmp, "sym_ext_leaf_home")
	extDir, err := config.ExternalStateDir(extRepo, config.ResolveOptions{HomeDir: symHomeLeaf})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	createSymlinkOrSkip(t, outside, filepath.Join(extDir, "findings.md"))
	_, err = ListFindings(ctx, extRepo, ListOptions{HomeDir: symHomeLeaf})
	if !errors.As(err, &fe) || (!errors.Is(err, fsutil.ErrSymlinkOrJunction) && !errors.Is(err, fsutil.ErrPathEscapesRoot)) {
		t.Fatalf("expected FindingsError(containment) for symlinked external findings.md, got %v", err)
	}
}

func TestListFindingsStatusTaxonomy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp, home := newTempHome(t)
	repo := newFindingsTestRepo(t, ctx, tmp, "status_taxonomy_repo", installer.InitOptions{ScaffoldDocs: true})

	ledgerAllClosed := `# Findings & Sweep Log

## Current Branch Overview

| Branch | Started | Status | Next Gate |
| --- | --- | --- | --- |
| ` + "`feat/status-taxonomy`" + ` | — | Ready | Merge |

## Active Branch Steps & Kept Findings

| ID | Triage | Bar | Status | Summary |
| --- | --- | --- | --- | --- |
| ` + "`F-FIXED`" + ` | Keep | Bug | Fixed | Fixed in Round 1 |
| ` + "`F-FIXED-R2`" + ` | Keep | Bug | Fixed (Round 2) | Fixed in Round 2 with pinning test |
| ` + "`F-VERIFIED`" + ` | Keep | Bug | Verified | Verified clean in Round 2 |
| ` + "`F-VERIFIED-BT`" + ` | Follow-up | Bug | ` + "`Verified (Round 3)`" + ` | Follow-up verified closed |
| ` + "`F-CLOSED`" + ` | Keep | Bug | Closed | Closed item |
| ` + "`F-RESOLVED`" + ` | Keep | Bug | Resolved | Resolved item |
| ` + "`F-DONE`" + ` | Keep | Bug | Done | Done item |
| ` + "`F-DROPPED`" + ` | Dropped | — | Dropped | Out-of-bar — Dropped: non-blocking polish |
`
	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.WriteFile(findingsPath, []byte(ledgerAllClosed), 0o644); err != nil {
		t.Fatalf("write findings.md: %v", err)
	}

	resAll, err := ListFindings(ctx, repo, ListOptions{StatusFilter: "all", HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings(all): %v", err)
	}
	if resAll.TotalCount != 8 || resAll.OpenCount != 0 || resAll.ClosedCount != 7 || resAll.DroppedCount != 1 || resAll.OpenFollowupCount != 0 {
		t.Fatalf("unexpected counts for all-closed/dropped ledger: total=%d open=%d closed=%d dropped=%d followup=%d",
			resAll.TotalCount, resAll.OpenCount, resAll.ClosedCount, resAll.DroppedCount, resAll.OpenFollowupCount)
	}

	resOpenOnly, err := ListFindings(ctx, repo, ListOptions{StatusFilter: "open", HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings(open): %v", err)
	}
	if len(resOpenOnly.Items) != 0 {
		t.Fatalf("expected 0 open items, got %+v", resOpenOnly.Items)
	}

	// Now add an explicit Open row and verify Open vs Fixed/Verified/Closed/Resolved/Done/Dropped taxonomy.
	ledgerWithOpen := ledgerAllClosed + "| `F-OPEN` | Keep | Bug | Open | Still open |\n"
	if err := os.WriteFile(findingsPath, []byte(ledgerWithOpen), 0o644); err != nil {
		t.Fatalf("write findings.md with open: %v", err)
	}

	resMixed, err := ListFindings(ctx, repo, ListOptions{StatusFilter: "all", HomeDir: home})
	if err != nil {
		t.Fatalf("ListFindings(mixed): %v", err)
	}
	if resMixed.TotalCount != 9 || resMixed.OpenCount != 1 || resMixed.ClosedCount != 7 || resMixed.DroppedCount != 1 {
		t.Fatalf("unexpected mixed counts: total=%d open=%d closed=%d dropped=%d",
			resMixed.TotalCount, resMixed.OpenCount, resMixed.ClosedCount, resMixed.DroppedCount)
	}

	gotCat := make(map[string]string, len(resMixed.Items))
	for _, it := range resMixed.Items {
		gotCat[it.ID] = it.Category
	}
	wantCat := map[string]string{
		"F-OPEN":        "open",
		"F-FIXED":       "closed",
		"F-FIXED-R2":    "closed",
		"F-VERIFIED":    "closed",
		"F-VERIFIED-BT": "closed",
		"F-CLOSED":      "closed",
		"F-RESOLVED":    "closed",
		"F-DONE":        "closed",
		"F-DROPPED":     "dropped",
	}
	if !reflect.DeepEqual(gotCat, wantCat) {
		t.Fatalf("category taxonomy mismatch:\ngot:  %v\nwant: %v", gotCat, wantCat)
	}
}

func TestCompleteBranchUpsertAndClearActive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp, home := newTempHome(t)
	t1 := time.Date(2026, 12, 18, 17, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 18, 18, 30, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 18, 19, 45, 0, 0, time.UTC)

	t.Run("upsert_existing_unmerged_row_in_place_across_markers", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			initialMerge string
		}{
			{"em_dash", "\u2014"},
			{"hyphen", "-"},
			{"tbd_upper", "TBD"},
			{"tbd_lower_code", "`tbd`"},
			{"empty", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := newFindingsTestRepo(t, ctx, tmp, "upsert_"+tc.name, installer.InitOptions{ScaffoldDocs: true})
				findingsPath := filepath.Join(repo, "docs", "findings.md")
				initialDoc := fmt.Sprintf(`# Findings & Sweep Log

## Current Branch Overview

| Branch | Started | Status | Next Gate |
| --- | --- | --- | --- |
| `+"`feat/upsert-me`"+` | Dec 18, 2026, 10:00 CST | In progress | Sweep |

## Active Branch Steps & Kept Findings

| ID | Triage | Bar | Status | Summary |
| --- | --- | --- | --- | --- |
| `+"`F-1`"+` | Keep | Bug | Fixed | Fixed bug |

## Completed Branches

| Branch | Started | Completed | Merge Commit | Summary |
| --- | --- | --- | --- | --- |
| `+"`feat/other-new`"+` | Dec 18, 2026, 09:00 CST | Dec 18, 2026, 09:30 CST | `+"`aaaaaaa`"+` | Newer unrelated branch |
| `+"`feat/upsert-me`"+` | Dec 18, 2026, 10:00 CST | Dec 18, 2026, 11:00 CST | %s | Pre-merge stamp |
| `+"`feat/older`"+` | Dec 17, 2026, 08:00 CST | Dec 17, 2026, 09:00 CST | `+"`bbbbbbb`"+` | Older branch |
`, tc.initialMerge)
				if err := os.WriteFile(findingsPath, []byte(initialDoc), 0o644); err != nil {
					t.Fatalf("write findings.md: %v", err)
				}

				res, err := CompleteBranch(ctx, repo, CompleteOptions{
					Branch:      strPtr("feat/upsert-me"),
					MergeCommit: "c0ffee1",
					Summary:     "Merged cleanly via PR #300",
					HomeDir:     home,
					Now:         &t2,
				})
				if err != nil {
					t.Fatalf("CompleteBranch upsert: %v", err)
				}
				if !res.Written || !res.UpdatedExisting {
					t.Fatalf("expected Written=true UpdatedExisting=true, got %+v", res)
				}

				after := readFileText(t, findingsPath)
				// Exactly ONE row for feat/upsert-me in Completed Branches (no duplicate).
				compIdx := strings.Index(after, "## Completed Branches")
				if compIdx < 0 {
					t.Fatalf("missing Completed Branches:\n%s", after)
				}
				compSection := after[compIdx:]
				if count := strings.Count(compSection, "`feat/upsert-me`"); count != 1 {
					t.Fatalf("expected exactly 1 Completed Branches row for feat/upsert-me, got %d:\n%s", count, compSection)
				}
				if !strings.Contains(compSection, "`c0ffee1`") || !strings.Contains(compSection, "Merged cleanly via PR #300") {
					t.Fatalf("expected updated merge commit and summary:\n%s", compSection)
				}
				if !strings.Contains(compSection, "Dec 18, 2026, 10:00 CST") {
					t.Fatalf("expected original Started timestamp preserved:\n%s", compSection)
				}
				// Ordering preserved in-place (feat/other-new stays above feat/upsert-me, feat/older below).
				iOther := strings.Index(compSection, "`feat/other-new`")
				iUpsert := strings.Index(compSection, "`feat/upsert-me`")
				iOlder := strings.Index(compSection, "`feat/older`")
				if !(iOther >= 0 && iOther < iUpsert && iUpsert < iOlder) {
					t.Fatalf("expected in-place update order other < upsert < older, got %d/%d/%d:\n%s", iOther, iUpsert, iOlder, compSection)
				}

				// Completing the same branch AGAIN now that it has a real merge commit prepends a new row.
				res2, err := CompleteBranch(ctx, repo, CompleteOptions{
					Branch:      strPtr("feat/upsert-me"),
					MergeCommit: "deadbeef",
					Summary:     "Second cycle on reused branch",
					HomeDir:     home,
					Now:         &t3,
				})
				if err != nil {
					t.Fatalf("CompleteBranch after merged: %v", err)
				}
				if res2.UpdatedExisting {
					t.Fatalf("expected UpdatedExisting=false when prior row already has a real merge commit, got %+v", res2)
				}
				after2 := readFileText(t, findingsPath)
				compSection2 := after2[strings.Index(after2, "## Completed Branches"):]
				if count := strings.Count(compSection2, "`feat/upsert-me`"); count != 2 {
					t.Fatalf("expected 2 rows after reusing merged branch name, got %d:\n%s", count, compSection2)
				}
			})
		}
	})

	t.Run("clear_active_clears_non_dropped_and_preserves_dropped_single_file", func(t *testing.T) {
		repo := newFindingsTestRepo(t, ctx, tmp, "clear_active_sf", installer.InitOptions{ScaffoldDocs: true})
		findingsPath := filepath.Join(repo, "docs", "findings.md")
		doc := `# Findings & Sweep Log

## Current Branch Overview

| Branch | Started | Status | Next Gate |
| --- | --- | --- | --- |
| ` + "`feat/rollover`" + ` | Dec 18, 2026, 11:00 CST | In progress | Merge |

## Active Branch Steps & Kept Findings

- **Step 1:** Completed sweep.

| ID | Triage | Bar | Status | Summary |
| --- | --- | --- | --- | --- |
| ` + "`R1-1`" + ` | Keep | Bug | Fixed | Fixed in Round 1 |
| ` + "`R1-2`" + ` | Keep | Bug | Verified | Verified in Round 2 |
| ` + "`R1-3`" + ` | Keep | Bug | Closed | Closed item |
| ` + "`R1-4`" + ` | Keep | Bug | Resolved | Resolved item |
| ` + "`R1-5`" + ` | Keep | Bug | Open | Superseded open row |
| ` + "`R1-6`" + ` | Follow-up | Bug | Open | Superseded follow-up row |
| ` + "`D-IN-ACTIVE`" + ` | Dropped | — | Dropped | Keep this drop — Dropped: intentional design choice (Dec 18) |

## Dropped Findings

| ID | Status | Reason |
| --- | --- | --- |
| ` + "`D-SECTION`" + ` | Dropped | Out-of-bar cosmetic nit (Dec 18) |

## Completed Branches

| Branch | Started | Completed | Merge Commit | Summary |
| --- | --- | --- | --- | --- |
| ` + "`feat/rollover`" + ` | Dec 18, 2026, 11:00 CST | Dec 18, 2026, 12:00 CST | — | Pre-merge stamp |
`
		if err := os.WriteFile(findingsPath, []byte(doc), 0o644); err != nil {
			t.Fatalf("write findings.md: %v", err)
		}

		// Dry-run must not mutate the file on disk.
		dryRes, err := CompleteBranch(ctx, repo, CompleteOptions{
			Branch:      strPtr("feat/rollover"),
			MergeCommit: "abc1234",
			Summary:     "Rolled over cleanly",
			ClearActive: true,
			Force:       true,
			DryRun:      true,
			HomeDir:     home,
			Now:         &t2,
		})
		if err != nil || dryRes.Written {
			t.Fatalf("dry-run CompleteBranch(--clear-active): err=%v res=%+v", err, dryRes)
		}
		if got := readFileText(t, findingsPath); got != doc {
			t.Fatalf("dry-run modified findings.md on disk")
		}

		// Real rollover with ClearActive=true.
		res, err := CompleteBranch(ctx, repo, CompleteOptions{
			Branch:      strPtr("feat/rollover"),
			MergeCommit: "abc1234",
			Summary:     "Rolled over cleanly",
			ClearActive: true,
			Force:       true,
			HomeDir:     home,
			Now:         &t2,
		})
		if err != nil || !res.Written || !res.UpdatedExisting {
			t.Fatalf("CompleteBranch(--clear-active): err=%v res=%+v", err, res)
		}
		if !strings.Contains(res.Detail, "cleared 6 active row(s)") {
			t.Fatalf("expected detail to report 6 cleared rows, got %q", res.Detail)
		}

		after := readFileText(t, findingsPath)
		for _, clearedID := range []string{"`R1-1`", "`R1-2`", "`R1-3`", "`R1-4`", "`R1-5`", "`R1-6`"} {
			if strings.Contains(after, clearedID) {
				t.Fatalf("expected non-dropped active row %s to be cleared:\n%s", clearedID, after)
			}
		}
		// Dropped rows and their reasons MUST be preserved verbatim.
		if !strings.Contains(after, "`D-IN-ACTIVE`") || !strings.Contains(after, "intentional design choice") {
			t.Fatalf("expected Dropped row in active table preserved:\n%s", after)
		}
		if !strings.Contains(after, "`D-SECTION`") || !strings.Contains(after, "Out-of-bar cosmetic nit") {
			t.Fatalf("expected Dropped Findings section preserved:\n%s", after)
		}

		listed, err := ListFindings(ctx, repo, ListOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings after clear-active: %v", err)
		}
		if listed.TotalCount != 2 || listed.OpenCount != 0 || listed.ClosedCount != 0 || listed.DroppedCount != 2 {
			t.Fatalf("unexpected counts after clear-active: %+v", listed)
		}
	})

	t.Run("clear_active_all_non_dropped_inserts_placeholder_and_allows_next_record", func(t *testing.T) {
		repo := newFindingsTestRepo(t, ctx, tmp, "clear_active_empty", installer.InitOptions{ScaffoldDocs: true})
		if _, err := RecordFinding(ctx, repo, RecordOptions{
			FindingID: "B-1",
			Status:    "Fixed",
			Summary:   "Fixed item",
			Branch:    strPtr("feat/clean-roll"),
			HomeDir:   home,
			Now:       &t1,
		}); err != nil {
			t.Fatalf("RecordFinding B-1: %v", err)
		}
		if _, err := CompleteBranch(ctx, repo, CompleteOptions{
			Branch:      strPtr("feat/clean-roll"),
			MergeCommit: "1234567",
			Summary:     "Completed clean branch",
			ClearActive: true,
			HomeDir:     home,
			Now:         &t2,
		}); err != nil {
			t.Fatalf("CompleteBranch clean-roll: %v", err)
		}

		listed, err := ListFindings(ctx, repo, ListOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings after clean rollover: %v", err)
		}
		if listed.TotalCount != 0 || listed.OpenCount != 0 {
			t.Fatalf("expected 0 active rows after rollover, got %+v", listed)
		}

		// Subsequent RecordFinding on next branch cleanly replaces placeholder.
		if _, err := RecordFinding(ctx, repo, RecordOptions{
			FindingID: "NEXT-1",
			Status:    "Open",
			Summary:   "Fresh branch finding",
			Branch:    strPtr("feat/next"),
			HomeDir:   home,
			Now:       &t3,
		}); err != nil {
			t.Fatalf("RecordFinding NEXT-1: %v", err)
		}
		listed2, err := ListFindings(ctx, repo, ListOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings after NEXT-1: %v", err)
		}
		if listed2.TotalCount != 1 || listed2.OpenCount != 1 || listed2.Items[0].ID != "NEXT-1" {
			t.Fatalf("unexpected rows after NEXT-1: %+v", listed2)
		}
	})

	t.Run("clear_active_per_branch_dir_preserves_dropped", func(t *testing.T) {
		repo := newFindingsTestRepo(t, ctx, tmp, "clear_active_dir", installer.InitOptions{
			DocsFindings: strPtr("docs/findings"),
			ScaffoldDocs: false,
		})
		if _, err := RecordFinding(ctx, repo, RecordOptions{
			FindingID: "PB-1",
			Status:    "Fixed",
			Summary:   "Per-branch fixed finding",
			Branch:    strPtr("feat/pb"),
			HomeDir:   home,
			Now:       &t1,
		}); err != nil {
			t.Fatalf("RecordFinding PB-1: %v", err)
		}
		if _, err := DropFinding(ctx, repo, DropOptions{
			FindingID: "PB-D1",
			Reason:    "Out of bar",
			Branch:    strPtr("feat/pb"),
			HomeDir:   home,
			Now:       &t1,
		}); err != nil {
			t.Fatalf("DropFinding PB-D1: %v", err)
		}
		res, err := CompleteBranch(ctx, repo, CompleteOptions{
			Branch:      strPtr("feat/pb"),
			MergeCommit: "9999999",
			Summary:     "Done",
			ClearActive: true,
			HomeDir:     home,
			Now:         &t2,
		})
		if err != nil || !res.Written {
			t.Fatalf("CompleteBranch per-branch clear-active: err=%v res=%+v", err, res)
		}
		listed, err := ListFindings(ctx, repo, ListOptions{Branch: strPtr("feat/pb"), HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings per-branch: %v", err)
		}
		if listed.TotalCount != 1 || listed.DroppedCount != 1 || listed.Items[0].ID != "PB-D1" {
			t.Fatalf("expected only PB-D1 preserved in per-branch dir, got %+v", listed)
		}
	})
}

func TestFindingsJSONMarshalingNoEscapeAndNonNilSlices(t *testing.T) {
	t.Parallel()
	tok := "ghp_" + strings.Repeat("F1nd5eCr", 4) + "ABCD"

	zeroList := FindingsListResult{}
	rawZero, err := json.Marshal(zeroList)
	if err != nil {
		t.Fatalf("json.Marshal(zero FindingsListResult): %v", err)
	}
	if !strings.Contains(string(rawZero), `"missing_drop_reasons":[]`) || !strings.Contains(string(rawZero), `"items":[]`) {
		t.Fatalf("expected non-nil empty arrays in FindingsListResult JSON, got: %s", string(rawZero))
	}

	popList := FindingsListResult{
		File:               "docs/<findings>&" + tok + ".md",
		Branch:             "feat/a<b&c>",
		MissingDropReasons: []string{"ID<1>&" + tok},
		Items: []FindingItem{{
			ID:       "F-1",
			Status:   "Fixed",
			Summary:  "a < b && c > d token=" + tok,
			Category: "closed",
		}},
	}
	rawPop, err := popList.MarshalJSON()
	if err != nil {
		t.Fatalf("popList.MarshalJSON(): %v", err)
	}
	sPop := string(rawPop)
	if strings.Contains(sPop, `\u003c`) || strings.Contains(sPop, `\u003e`) || strings.Contains(sPop, `\u0026`) {
		t.Fatalf("FindingsListResult.MarshalJSON HTML-escaped output: %s", sPop)
	}
	if strings.Contains(sPop, tok) {
		t.Fatalf("FindingsListResult.MarshalJSON leaked secret: %s", sPop)
	}

	actionRes := FindingsActionResult{
		Action:           "complete",
		Detail:           "a < b & token=" + tok,
		RenderedMarkdown: "| `a<b` | Fixed | " + tok + " |",
	}
	rawAction, err := actionRes.MarshalJSON()
	if err != nil {
		t.Fatalf("actionRes.MarshalJSON(): %v", err)
	}
	sAction := string(rawAction)
	if strings.Contains(sAction, `\u003c`) || strings.Contains(sAction, `\u0026`) {
		t.Fatalf("FindingsActionResult.MarshalJSON HTML-escaped output: %s", sAction)
	}
	if strings.Contains(sAction, tok) {
		t.Fatalf("FindingsActionResult.MarshalJSON leaked secret: %s", sAction)
	}

	// Nil-receiver RedactedCopy safety, item redaction, and non-mutation.
	var nilAction *FindingsActionResult
	if rc := nilAction.RedactedCopy(); rc != (FindingsActionResult{}) {
		t.Fatalf("(*FindingsActionResult)(nil).RedactedCopy() = %+v, want zero value", rc)
	}
	var nilList *FindingsListResult
	nilListCopy := nilList.RedactedCopy()
	if nilListCopy.MissingDropReasons == nil || nilListCopy.Items == nil {
		t.Fatalf("(*FindingsListResult)(nil).RedactedCopy() returned nil slice: %+v", nilListCopy)
	}

	origMissing := popList.MissingDropReasons[0]
	origSummary := popList.Items[0].Summary
	popCopy := popList.RedactedCopy()
	if strings.Contains(popCopy.File, tok) || strings.Contains(popCopy.MissingDropReasons[0], tok) || strings.Contains(popCopy.Items[0].Summary, tok) {
		t.Fatalf("FindingsListResult.RedactedCopy() leaked secret: %+v", popCopy)
	}
	if popList.MissingDropReasons[0] != origMissing || popList.Items[0].Summary != origSummary {
		t.Fatalf("FindingsListResult.RedactedCopy() mutated receiver")
	}
}

func TestClearActiveBranchRowsLinearTimeManyTables(t *testing.T) {
	t.Parallel()
	const numTables = 2400

	lines := make([]string, 0, numTables*7+32)
	lines = append(lines,
		"# Findings",
		"",
		"## Active Branch",
		"",
	)

	expectedCleared := 0
	expectedKeptDropped := 0
	expectedPlaceholders := 0

	for i := 0; i < numTables; i++ {
		lines = append(lines,
			fmt.Sprintf("### Round %d", i+1),
			"",
			"| ID | Status | Summary |",
			"| --- | --- | --- |",
		)
		switch i % 3 {
		case 0:
			// Mixed: 1 Fixed (cleared) + 1 Dropped (preserved verbatim).
			lines = append(lines,
				fmt.Sprintf("| `F-%04d` | Fixed | Fixed issue %d |", i, i),
				fmt.Sprintf("| `D-%04d` | Dropped | Out-of-bar reason %d |", i, i),
			)
			expectedCleared++
			expectedKeptDropped++
		case 1:
			// All-cleared: 1 Open + 1 Fixed -> replaced with placeholder row.
			lines = append(lines,
				fmt.Sprintf("| `O-%04d` | Open | Open issue %d |", i, i),
				fmt.Sprintf("| `C-%04d` | Fixed | Closed issue %d |", i, i),
			)
			expectedCleared += 2
			expectedPlaceholders++
		case 2:
			// Unmodified: Dropped-only table must stay untouched.
			lines = append(lines,
				fmt.Sprintf("| `U-%04d` | Dropped | Untouched dropped reason %d |", i, i),
			)
			expectedKeptDropped++
		}
		lines = append(lines, "")
	}

	tailLines := []string{
		"## Dropped Findings",
		"",
		"| ID | Status | Reason |",
		"| --- | --- | --- |",
		"| `SEC-DROP` | Dropped | Dedicated dropped section preserved |",
		"",
		"## Completed Branches",
		"",
		"| Branch | Started | Completed | Merge Commit | Summary |",
		"| --- | --- | --- | --- | --- |",
		"| `feat/old` | Jan 1, 2026 | Jan 2, 2026 | `abc1234` | Completed branch untouched |",
	}
	lines = append(lines, tailLines...)

	start := time.Now()
	out, cleared := clearActiveBranchRows(lines)
	elapsed := time.Since(start)

	if cleared != expectedCleared {
		t.Fatalf("clearActiveBranchRows cleared = %d, want %d", cleared, expectedCleared)
	}
	if elapsed > testutil.LinearBudget(2*time.Second) {
		t.Fatalf("clearActiveBranchRows on %d tables took %v (expected linear-time <= %v)", numTables, elapsed, testutil.LinearBudget(2*time.Second))
	}

	rendered := strings.Join(out, "\n")

	// Verify tail sections are completely untouched.
	wantTail := strings.Join(tailLines, "\n")
	if !strings.HasSuffix(rendered, wantTail) {
		t.Fatalf("tail sections (Dropped Findings / Completed Branches) were altered")
	}

	// Verify exact counts and exact content across all 2,400 tables under Active Branch.
	activePart, _, found := strings.Cut(rendered, "## Dropped Findings")
	if !found {
		t.Fatalf("missing ## Dropped Findings boundary in output")
	}
	if strings.Contains(activePart, "| Fixed |") || strings.Contains(activePart, "| Open |") {
		t.Fatalf("found uncleared Fixed/Open row remaining in ## Active Branch")
	}
	if gotPlaceholders := strings.Count(activePart, "| \u2014 | \u2014 | None yet |"); gotPlaceholders != expectedPlaceholders {
		t.Fatalf("placeholder rows = %d, want %d", gotPlaceholders, expectedPlaceholders)
	}
	if gotDropped := strings.Count(activePart, "| Dropped |"); gotDropped != expectedKeptDropped {
		t.Fatalf("preserved Dropped rows = %d, want %d", gotDropped, expectedKeptDropped)
	}

	// Spot-check exact boundary rows (first, middle, last of each category).
	for _, wantRow := range []string{
		"| `D-0000` | Dropped | Out-of-bar reason 0 |",
		"| `U-0002` | Dropped | Untouched dropped reason 2 |",
		"| `D-1200` | Dropped | Out-of-bar reason 1200 |",
		"| `U-1202` | Dropped | Untouched dropped reason 1202 |",
		"| `D-2397` | Dropped | Out-of-bar reason 2397 |",
		"| `U-2399` | Dropped | Untouched dropped reason 2399 |",
	} {
		if !strings.Contains(activePart, wantRow) {
			t.Fatalf("expected preserved Dropped row %q not found in output", wantRow)
		}
	}

	t.Run("many_narrative_findings_sections_without_tables_linear_time", func(t *testing.T) {
		const numSections = 600
		secLines := make([]string, 0, numSections*5+32)
		secLines = append(secLines, "# Findings", "")
		for i := 1; i <= numSections; i++ {
			secLines = append(secLines,
				fmt.Sprintf("## Round %d Findings", i),
				"",
				fmt.Sprintf("Narrative summary for round %d without any Markdown table.", i),
				"",
			)
		}
		secLines = append(secLines,
			"## Final Findings",
			"",
			"| ID | Status | Summary |",
			"| --- | --- | --- |",
			"| `R-FIX` | Fixed | Cleared active finding |",
			"| `R-DROP` | Dropped | Preserved dropped finding |",
			"",
			"## Completed Branches",
			"",
			"| Branch | Started | Completed | Merge Commit | Summary |",
			"| --- | --- | --- | --- | --- |",
			"| `feat/prev` | Jan 1, 2026 | Jan 2, 2026 | `abc1234` | Preserved history |",
		)

		tStart := time.Now()
		gotOut, gotCleared := clearActiveBranchRows(secLines)
		tElapsed := time.Since(tStart)

		if gotCleared != 1 {
			t.Fatalf("clearActiveBranchRows cleared = %d, want 1", gotCleared)
		}
		if tElapsed > testutil.LinearBudget(2*time.Second) {
			t.Fatalf("clearActiveBranchRows on %d narrative findings sections took %v (expected linear-time <= %v)", numSections, tElapsed, testutil.LinearBudget(2*time.Second))
		}
		joined := strings.Join(gotOut, "\n")
		for _, want := range []string{
			"## Round 1 Findings",
			"Narrative summary for round 1 without any Markdown table.",
			fmt.Sprintf("## Round %d Findings", numSections),
			fmt.Sprintf("Narrative summary for round %d without any Markdown table.", numSections),
			"| `R-DROP` | Dropped | Preserved dropped finding |",
			"| `feat/prev` | Jan 1, 2026 | Jan 2, 2026 | `abc1234` | Preserved history |",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected %q to be preserved in output", want)
			}
		}
		if strings.Contains(joined, "| `R-FIX` |") {
			t.Fatalf("expected Fixed row R-FIX to be cleared")
		}
	})

	t.Run("setext_and_nested_headings_not_classified_as_sections", func(t *testing.T) {
		setextLines := []string{
			"# Findings",
			"",
			"## Active Branch",
			"",
			"| ID | Status | Summary |",
			"| --- | --- | --- |",
			"| `F-1` | Fixed | First active finding |",
			"",
			"##nospace",
			"---",
			"",
			"#nospace",
			"===",
			"",
			"- list item",
			"  ## Nested Findings",
			"",
			"> ## Quoted Findings",
			"",
			"| ID | Status | Summary |",
			"| --- | --- | --- |",
			"| `F-2` | Fixed | Still inside Active Branch |",
			"| `D-1` | Dropped | Preserved dropped reason |",
		}

		secs := findSections(setextLines)
		if len(secs) != 1 || secs[0].heading != "Active Branch" || secs[0].endIdx != len(setextLines) {
			t.Fatalf("expected single Active Branch section spanning full doc, got %+v", secs)
		}

		gotOut, gotCleared := clearActiveBranchRows(setextLines)
		if gotCleared != 2 {
			t.Fatalf("clearActiveBranchRows cleared = %d, want 2 (both F-1 and F-2)", gotCleared)
		}
		joined := strings.Join(gotOut, "\n")
		if strings.Contains(joined, "| `F-1` |") || strings.Contains(joined, "| `F-2` |") {
			t.Fatalf("expected both F-1 and F-2 to be cleared, got:\n%s", joined)
		}
		if !strings.Contains(joined, "| `D-1` | Dropped | Preserved dropped reason |") {
			t.Fatalf("expected D-1 to be preserved, got:\n%s", joined)
		}
	})
}

func runGitCmdForFindingsTest(t *testing.T, repo string, args ...string) {
	t.Helper()
	testutil.RunGit(t, repo, args...)
}

func TestFindingsHygieneIntegrityAndNonConvergence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp, home := newTempHome(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	t.Run("StructuralIntegrityAndMalformedRowContinuation", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_struct", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "feat/hygiene")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		doc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/hygiene` | Dec 20, 2026 | In progress | Sweep |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `R1-1` | Keep | Bug | Open | First open bug in `internal/app/foo.go:10` |\n" +
			"| `R1-2` | Keep | Bug | MissingClosingPipe\n" +
			"| `R1-3` | Keep | Bug | Too | Many | Cols |\n" +
			"| `r1-1` | Keep | Bug | Fixed | Case-insensitive duplicate ID after malformed rows |\n" +
			"| `R1-4` | Keep | Bug | BananaStatus | Unrecognized status must be counted and flagged |\n" +
			"| `D-1` | Dropped | — | Dropped | — |\n"
		if err := os.WriteFile(findingsPath, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}

		res, err := ListFindings(ctx, repo, ListOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ListFindings: %v", err)
		}
		// Malformed rows MUST NOT truncate subsequent valid rows (`r1-1`, `R1-4`, `D-1`).
		if res.TotalCount != 4 || res.OpenCount != 2 || res.ClosedCount != 1 || res.DroppedCount != 1 {
			t.Fatalf("unexpected counts after malformed rows: %+v", res)
		}
		if !reflect.DeepEqual(res.DuplicateIDs, []string{"r1-1"}) {
			t.Fatalf("DuplicateIDs = %v, want [r1-1]", res.DuplicateIDs)
		}
		if !reflect.DeepEqual(res.UnknownStatuses, []string{"R1-4: BananaStatus"}) {
			t.Fatalf("UnknownStatuses = %v, want [R1-4: BananaStatus]", res.UnknownStatuses)
		}
		if len(res.MalformedRows) != 2 {
			t.Fatalf("expected 2 MalformedRows, got %v", res.MalformedRows)
		}
		if !reflect.DeepEqual(res.MissingDropReasons, []string{"D-1"}) {
			t.Fatalf("MissingDropReasons = %v, want [D-1]", res.MissingDropReasons)
		}

		// Default standard profile returns advisory WARN (OK=true).
		advRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			RequireZeroOpen: true,
			HomeDir:         home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene(advisory): %v", err)
		}
		if !advRep.OK || advRep.Check.Status != checks.StatusWarn {
			t.Fatalf("expected default standard advisory WARN (ok=true), got ok=%v check=%+v", advRep.OK, advRep.Check)
		}

		// Pinning workflow.findings_hygiene_mode = "enforce" fails closed.
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte("[maldrek.workflow]\nfindings_hygiene_mode = \"enforce\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			RequireZeroOpen: true,
			HomeDir:         home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene: %v", err)
		}
		if rep.OK || rep.Check.Status != checks.StatusFail {
			t.Fatalf("expected hygiene FAIL, got ok=%v check=%+v", rep.OK, rep.Check)
		}
		for _, want := range []string{"open finding", "missing reason", "duplicate finding ID", "unrecognized finding status", "malformed findings table"} {
			if !strings.Contains(rep.Check.Detail, want) {
				t.Fatalf("expected %q in detail: %s", want, rep.Check.Detail)
			}
		}

		// CompleteBranch refuses without Force: true on unresolved integrity blockers.
		_, err = CompleteBranch(ctx, repo, CompleteOptions{
			Summary: "Should fail without force",
			HomeDir: home,
			Now:     &now,
		})
		var fe *FindingsError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("expected FindingsError suggesting --force, got: %v", err)
		}

		// CompleteBranch succeeds when Force: true is supplied.
		if _, err := CompleteBranch(ctx, repo, CompleteOptions{
			Summary: "Forced override",
			Force:   true,
			HomeDir: home,
			Now:     &now,
		}); err != nil {
			t.Fatalf("CompleteBranch(Force=true): %v", err)
		}
	})

	t.Run("MixedActiveBranchesAndCleanRollover", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_mixed", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte("[maldrek.workflow]\nfindings_hygiene_mode = \"enforce\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, repo, "feat/current")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		// 1. Clean rollover (previous branch Completed, 0 active non-dropped findings) -> PASS.
		cleanRollover := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/previous` | — | Completed (Dec 19, 2026) | Merged |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| — | — | — | — | None yet |\n"
		if err := os.WriteFile(findingsPath, []byte(cleanRollover), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{HomeDir: home})
		if err != nil || !rep.OK || rep.Check.Status != checks.StatusPass {
			t.Fatalf("clean rollover expected PASS, got err=%v rep=%+v", err, rep)
		}

		// 2. Different branch still In progress -> FAIL mixed_active_branches.
		mismatchDoc := strings.Replace(cleanRollover, "Completed (Dec 19, 2026)", "In progress", 1)
		if err := os.WriteFile(findingsPath, []byte(mismatchDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, err = CheckFindingsHygiene(ctx, repo, HygieneOptions{HomeDir: home})
		if err != nil || rep.OK || !reflect.DeepEqual(rep.List.MixedActiveBranches, []string{"feat/previous"}) {
			t.Fatalf("expected mixed active branch [feat/previous], got err=%v rep=%+v", err, rep)
		}

		// 3. Multiple distinct branches in Current Branch table -> FAIL.
		multiBranchDoc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/current` | — | In progress | Sweep |\n" +
			"| `feat/other` | — | In progress | Sweep |\n"
		if err := os.WriteFile(findingsPath, []byte(multiBranchDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, err = CheckFindingsHygiene(ctx, repo, HygieneOptions{HomeDir: home})
		if err != nil || rep.OK || !reflect.DeepEqual(rep.List.MixedActiveBranches, []string{"feat/current", "feat/other"}) {
			t.Fatalf("expected multi mixed active branches, got err=%v rep=%+v", err, rep)
		}
	})

	t.Run("DeletedCommittedDroppedVsArchivedAndCompletionStamp", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_dropped_git", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte("[maldrek.workflow]\nfindings_hygiene_mode = \"enforce\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, repo, "main")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		baseDoc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/base` | — | Completed (Dec 19, 2026) | Done |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `D-BASE-1` | Dropped | — | Dropped | Intentional design choice |\n" +
			"| `D-BASE-2` | Dropped | — | Dropped | Out of bar nit |\n\n" +
			"## Completed Branches\n\n" +
			"| Branch | Started | Completed | Merge Commit | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `feat/base` | — | Dec 19, 2026 | `1111111` | Base |\n"
		if err := os.WriteFile(findingsPath, []byte(baseDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", ".")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "commit base dropped findings")
		testutil.SetBranchPureFS(t, repo, "feat/drop-check")

		// Remove D-BASE-2 from active ledger without archiving -> FAIL.
		removedDoc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/drop-check` | — | In progress | Sweep |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `D-BASE-1` | Dropped | — | Dropped | Intentional design choice |\n\n" +
			"## Completed Branches\n\n" +
			"| Branch | Started | Completed | Merge Commit | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `feat/base` | — | Dec 19, 2026 | `1111111` | Base |\n"
		if err := os.WriteFile(findingsPath, []byte(removedDoc), 0o644); err != nil {
			t.Fatal(err)
		}

		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef:          "main",
			RequireCompleted: true,
			HomeDir:          home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene: %v", err)
		}
		if rep.OK || !reflect.DeepEqual(rep.DeletedDroppedIDs, []string{"D-BASE-2"}) || !rep.MissingCompletionStamp {
			t.Fatalf("expected DeletedDroppedIDs=[D-BASE-2] and MissingCompletionStamp=true, got %+v", rep)
		}

		// Archiving D-BASE-2 into docs/findings/archive/old.md + stamping completion -> PASS.
		archDir := filepath.Join(repo, "docs", "findings", "archive")
		if err := os.MkdirAll(archDir, 0o755); err != nil {
			t.Fatal(err)
		}
		archDoc := "## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| `D-BASE-2` | Dropped | Archived out of bar nit |\n"
		if err := os.WriteFile(filepath.Join(archDir, "old.md"), []byte(archDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := CompleteBranch(ctx, repo, CompleteOptions{
			Summary: "Completed feat/drop-check",
			HomeDir: home,
			Now:     &now,
		}); err != nil {
			t.Fatalf("CompleteBranch: %v", err)
		}

		repClean, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef:          "main",
			RequireCompleted: true,
			RequireZeroOpen:  true,
			HomeDir:          home,
		})
		if err != nil || !repClean.OK || repClean.Check.Status != checks.StatusPass || len(repClean.DeletedDroppedIDs) != 0 || repClean.MissingCompletionStamp {
			t.Fatalf("expected clean hygiene PASS after archive + complete, got err=%v rep=%+v", err, repClean)
		}

		// Invalid BaseRef fails closed.
		if _, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef: "--bad-ref",
			HomeDir: home,
		}); err == nil {
			t.Fatal("expected invalid BaseRef to fail closed")
		}
	})

	t.Run("Gate17NonConvergenceConsecutiveAndNegativeCases", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_nonconv", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "feat/nonconv")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		// 3 consecutive rounds (R1, DG-R2, S3-R3) on internal/hooks/guard.go -> WARN.
		// 2 consecutive rounds (R1, DG-R2) on internal/two.go -> WARN (2-round threshold).
		// Single round R1 on internal/single.go -> NO warning.
		// Non-consecutive rounds R1, R3, R5 on internal/gap.go -> NO warning.
		// Dropped round R2 on internal/dropped.go breaks streak -> NO warning.
		doc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/nonconv` | — | In progress | Sweep |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `R1-1` | Keep | Bug | Closed | Fix bug in `internal/hooks/guard.go:100`, `internal/two.go:1`, `internal/single.go:1`, `internal/gap.go:1`, `internal/dropped.go:1` |\n" +
			"| `DG-R2-1` | Keep | Security | Closed | Follow-on fix in internal/hooks/guard.go:250 and internal/two.go:2 |\n" +
			"| `DG-R2-2` | Dropped | — | Dropped | Out-of-bar note on internal/dropped.go:2 |\n" +
			"| `S3-R3-2` | Keep | Performance | Closed | Third round hit on `./internal/hooks/guard.go:400-420`, `internal/gap.go:3`, `internal/dropped.go:3` |\n" +
			"| `R5-1` | Keep | Bug | Closed | Non-consecutive hit on `internal/gap.go:5` |\n"
		if err := os.WriteFile(findingsPath, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}

		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			RequireZeroOpen: true,
			HomeDir:         home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene non-convergence: %v", err)
		}
		if !rep.OK || rep.Check.Status != checks.StatusPass {
			t.Fatalf("expected hygiene PASS alongside non-convergence WARN, got %+v", rep)
		}
		if !rep.List.NonConvergenceWarning || len(rep.List.NonConvergenceWarnings) != 2 {
			t.Fatalf("expected exactly 2 NonConvergenceWarnings, got flag=%v warnings=%+v",
				rep.List.NonConvergenceWarning, rep.List.NonConvergenceWarnings)
		}
		w0 := rep.List.NonConvergenceWarnings[0]
		if w0.File != "internal/hooks/guard.go" ||
			!reflect.DeepEqual(w0.Rounds, []int{1, 2, 3}) ||
			!reflect.DeepEqual(w0.FindingIDs, []string{"R1-1", "DG-R2-1", "S3-R3-2"}) {
			t.Fatalf("unexpected NonConvergenceWarning[0]: %+v", w0)
		}
		w1 := rep.List.NonConvergenceWarnings[1]
		if w1.File != "internal/two.go" ||
			!reflect.DeepEqual(w1.Rounds, []int{1, 2}) ||
			!reflect.DeepEqual(w1.FindingIDs, []string{"R1-1", "DG-R2-1"}) {
			t.Fatalf("unexpected NonConvergenceWarning[1]: %+v", w1)
		}
		if rep.NonConvergenceCheck == nil || rep.NonConvergenceCheck.Status != checks.StatusWarn ||
			!strings.Contains(rep.NonConvergenceCheck.Detail, "2+ consecutive rounds") ||
			!strings.Contains(rep.NonConvergenceCheck.Detail, "internal/hooks/guard.go (R1-R3)") ||
			!strings.Contains(rep.NonConvergenceCheck.Detail, "internal/two.go (R1-R2)") {
			t.Fatalf("unexpected NonConvergenceCheck: %+v", rep.NonConvergenceCheck)
		}
	})

	t.Run("ConfigModesLightExcludedChatExternalAndJSONContracts", func(t *testing.T) {
		t.Parallel()
		// Light profile -> skipped PASS.
		lightRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_light", installer.InitOptions{
			Profile:      strPtr("light"),
			ScaffoldDocs: true,
		})
		if err := os.WriteFile(filepath.Join(lightRepo, "docs", "findings.md"), []byte(
			"## Active Branch Steps & Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `R1-1` | Open | Open in light |\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		lightRep, err := CheckFindingsHygiene(ctx, lightRepo, HygieneOptions{RequireZeroOpen: true, HomeDir: home})
		if err != nil || !lightRep.OK || lightRep.Check.Status != checks.StatusPass || !strings.Contains(lightRep.Check.Detail, "light") {
			t.Fatalf("light mode expected skip PASS, got err=%v rep=%+v", err, lightRep)
		}

		// Disabled findings (docs.findings = "") -> skipped PASS.
		disabledRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_disabled", installer.InitOptions{
			DocsFindings: strPtr(""),
			ScaffoldDocs: false,
		})
		disRep, err := CheckFindingsHygiene(ctx, disabledRepo, HygieneOptions{HomeDir: home})
		if err != nil || !disRep.OK || disRep.Check.Status != checks.StatusPass || !strings.Contains(disRep.Check.Detail, "disabled") {
			t.Fatalf("disabled mode expected skip PASS, got err=%v rep=%+v", err, disRep)
		}

		// Global chat mode -> skipped PASS.
		globalRepo := filepath.Join(tmp, "hygiene_global")
		if err := os.MkdirAll(globalRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		chatRep, err := CheckFindingsHygiene(ctx, globalRepo, HygieneOptions{HomeDir: home})
		if err != nil || !chatRep.OK || chatRep.Check.Status != checks.StatusPass || !strings.Contains(chatRep.Check.Detail, "chat") {
			t.Fatalf("global chat expected skip PASS, got err=%v rep=%+v", err, chatRep)
		}

		// Excluded mode -> skipped PASS.
		exclHome := filepath.Join(tmp, "excl_home")
		if err := os.MkdirAll(exclHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeUserConfigForTest(t, exclHome, func(o *config.UserConfigInitOptions) {
			o.ExcludePaths = []string{globalRepo}
		})
		exclRep, err := CheckFindingsHygiene(ctx, globalRepo, HygieneOptions{HomeDir: exclHome})
		if err != nil || !exclRep.OK || exclRep.Mode != config.ModeExcluded || exclRep.Check.Status != checks.StatusPass {
			t.Fatalf("excluded mode expected skip PASS, got err=%v rep=%+v", err, exclRep)
		}

		// Global external mode -> actively evaluates external ledger!
		extHome := filepath.Join(tmp, "ext_home")
		if err := os.MkdirAll(extHome, 0o755); err != nil {
			t.Fatal(err)
		}
		writeUserConfigForTest(t, extHome, func(o *config.UserConfigInitOptions) {
			o.StateMode = "external"
		})
		if _, err := RecordFinding(ctx, globalRepo, RecordOptions{
			FindingID: "EXT-1",
			Status:    "Open",
			Summary:   "External open finding",
			Branch:    strPtr("feat/ext-h"),
			HomeDir:   extHome,
			Now:       &now,
		}); err != nil {
			t.Fatalf("RecordFinding external: %v", err)
		}
		extAdvRep, err := CheckFindingsHygiene(ctx, globalRepo, HygieneOptions{
			Branch:          "feat/ext-h",
			RequireZeroOpen: true,
			HomeDir:         extHome,
		})
		if err != nil || !extAdvRep.OK || extAdvRep.Check.Status != checks.StatusWarn {
			t.Fatalf("external mode default standard expected advisory WARN, got err=%v rep=%+v", err, extAdvRep)
		}
		extEnfCfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		extEnfCfg.Mode = config.ModeGlobal
		extEnfCfg.Projectless.StateMode = "external"
		extRep, err := CheckFindingsHygiene(ctx, globalRepo, HygieneOptions{
			Branch:          "feat/ext-h",
			RequireZeroOpen: true,
			Config:          extEnfCfg,
			HomeDir:         extHome,
		})
		if err != nil || extRep.OK || extRep.Check.Status != checks.StatusFail {
			t.Fatalf("external mode with open finding (enforce) expected FAIL, got err=%v rep=%+v", err, extRep)
		}

		// Zero-value JSON contracts: non-nil arrays [] (never null), no HTML escaping, secret redaction.
		zeroReportJSON, err := (HygieneReport{}).MarshalJSON()
		if err != nil {
			t.Fatalf("marshal zero HygieneReport: %v", err)
		}
		if !strings.Contains(string(zeroReportJSON), `"deleted_dropped_ids":[]`) {
			t.Fatalf("expected non-null deleted_dropped_ids in zero HygieneReport JSON: %s", string(zeroReportJSON))
		}
		synTok := "ghp" + "_" + strings.Repeat("aB1", 12)
		zeroWarnJSON, err := (NonConvergenceWarning{File: "a<b.go", Detail: "tok " + synTok}).MarshalJSON()
		if err != nil {
			t.Fatalf("marshal NonConvergenceWarning: %v", err)
		}
		ws := string(zeroWarnJSON)
		if !strings.Contains(ws, `"rounds":[]`) || !strings.Contains(ws, `"finding_ids":[]`) ||
			strings.Contains(ws, `\u003c`) || strings.Contains(ws, synTok) {
			t.Fatalf("NonConvergenceWarning JSON contract failed: %s", ws)
		}
	})

	t.Run("DivergedBaseBranchMergeBaseAndColonRefRejection", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_merge_base", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "main")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		commonDoc := "# Findings & Sweep Log\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `D-COMMON-1` | Dropped | — | Dropped | Retained across merge-base |\n"
		if err := os.WriteFile(findingsPath, []byte(commonDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", ".")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "commit common dropped finding")
		mergeBaseSHA := testutil.HeadOIDPureFS(t, repo)

		// Branch off main, keeping D-COMMON-1.
		testutil.SetBranchPureFS(t, repo, "feat/merge-base")
		if err := os.WriteFile(filepath.Join(repo, "feature.txt"), []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", "feature.txt")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "feature commit")

		// Advance main independently with a brand-new Dropped row D-MAIN-ONLY.
		runGitCmdForFindingsTest(t, repo, "checkout", "main")
		divergedMainDoc := commonDoc + "| `D-MAIN-ONLY` | Dropped | — | Dropped | Added later on main |\n"
		if err := os.WriteFile(findingsPath, []byte(divergedMainDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", "docs/findings.md")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "diverge main with new dropped row")
		runGitCmdForFindingsTest(t, repo, "checkout", "feat/merge-base")

		// Using BaseRef="main" resolves merge-base(main, HEAD), so D-MAIN-ONLY MUST NOT falsely fail.
		repMB, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef: "main",
			HomeDir: home,
		})
		if err != nil || !repMB.OK || len(repMB.DeletedDroppedIDs) != 0 {
			t.Fatalf("diverged base branch must not falsely report deleted Dropped rows: err=%v rep=%+v", err, repMB)
		}

		// Pre-resolved DiffBase also passes cleanly.
		repDiffBase, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			DiffBase: mergeBaseSHA,
			HomeDir:  home,
		})
		if err != nil || !repDiffBase.OK || len(repDiffBase.DeletedDroppedIDs) != 0 {
			t.Fatalf("pre-resolved DiffBase expected PASS: err=%v rep=%+v", err, repDiffBase)
		}

		// Colon-injected refs fail closed in both BaseRef and DiffBase.
		if _, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{BaseRef: "main:evil", HomeDir: home}); err == nil {
			t.Fatal("expected BaseRef containing ':' to fail closed")
		}
		if _, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{DiffBase: "HEAD:evil", HomeDir: home}); err == nil {
			t.Fatal("expected DiffBase containing ':' to fail closed")
		}
	})

	t.Run("CanceledContextAndOversizedBlobFailClosed", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_failclosed", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "main")

		// 1. Canceled context fails closed immediately.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := CheckFindingsHygiene(canceledCtx, repo, HygieneOptions{
			BaseRef: "main",
			HomeDir: home,
		}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from CheckFindingsHygiene, got: %v", err)
		}

		// 2. Oversized committed blob (> MaxFindingsFileBytes) fails closed with gitutil.ErrOutputTooLarge.
		findingsPath := filepath.Join(repo, "docs", "findings.md")
		oversized := "# Findings\n" + strings.Repeat("a", int(MaxFindingsFileBytes)+1024)
		if err := os.WriteFile(findingsPath, []byte(oversized), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", "docs/findings.md")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "commit oversized findings blob on main")
		testutil.SetBranchPureFS(t, repo, "feat/small-after-huge")
		if err := os.WriteFile(findingsPath, []byte("# Findings\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef: "main",
			HomeDir: home,
		}); !errors.Is(err, gitutil.ErrOutputTooLarge) {
			t.Fatalf("expected gitutil.ErrOutputTooLarge for >10MiB base blob, got: %v", err)
		}
	})

	t.Run("ArchiveFastPathAndEarlyExit", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_archive_fastpath", installer.InitOptions{
			Profile:      strPtr("standard"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "main")
		findingsPath := filepath.Join(repo, "docs", "findings.md")

		baseDoc := "# Findings & Sweep Log\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `D-KEEP-1` | Dropped | — | Dropped | Kept in active ledger |\n" +
			"| `D-KEEP-2` | Dropped | — | Dropped | Also kept initially |\n"
		if err := os.WriteFile(findingsPath, []byte(baseDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", ".")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "commit base dropped findings")
		testutil.SetBranchPureFS(t, repo, "feat/archive-fast")

		archDir := filepath.Join(repo, "docs", "findings", "archive")
		if err := os.MkdirAll(archDir, 0o755); err != nil {
			t.Fatal(err)
		}
		arch1 := "## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| `D-KEEP-2` | Dropped | Archived in 001 |\n"
		arch2 := "## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| `D-OTHER` | Dropped | Extra archive file |\n"
		if err := os.WriteFile(filepath.Join(archDir, "001.md"), []byte(arch1), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(archDir, "002.md"), []byte(arch2), 0o644); err != nil {
			t.Fatal(err)
		}

		resolvedRepo, err := nits.ResolveExistingRepoRoot(repo)
		if err != nil {
			t.Fatalf("ResolveExistingRepoRoot: %v", err)
		}
		cfg, err := config.Load(ctx, resolvedRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		loadedAll, err := listFindingsResolved(ctx, resolvedRepo, cfg, ListOptions{StatusFilter: "all", HomeDir: home})
		if err != nil {
			t.Fatalf("listFindingsResolved: %v", err)
		}
		deleted, filesRead, err := findDeletedCommittedDroppedIDsInternal(ctx, resolvedRepo, cfg, HygieneOptions{BaseRef: "main"}, loadedAll)
		if err != nil || len(deleted) != 0 || filesRead != 0 {
			t.Fatalf("archive fast path expected 0 deleted and 0 archive files read, got deleted=%v filesRead=%d err=%v", deleted, filesRead, err)
		}

		// Remove D-KEEP-2 from active ledger -> archive scan finds it in 001.md and exits early (1 file read, skipping 002.md).
		trimmedDoc := strings.Replace(baseDoc, "| `D-KEEP-2` | Dropped | — | Dropped | Also kept initially |\n", "", 1)
		if err := os.WriteFile(findingsPath, []byte(trimmedDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		loadedTrimmed, err := listFindingsResolved(ctx, resolvedRepo, cfg, ListOptions{StatusFilter: "all", HomeDir: home})
		if err != nil {
			t.Fatalf("listFindingsResolved trimmed: %v", err)
		}
		deleted2, filesRead2, err := findDeletedCommittedDroppedIDsInternal(ctx, resolvedRepo, cfg, HygieneOptions{BaseRef: "main"}, loadedTrimmed)
		if err != nil || len(deleted2) != 0 || filesRead2 != 1 {
			t.Fatalf("archive early exit expected 0 deleted and 1 archive file read, got deleted=%v filesRead=%d err=%v", deleted2, filesRead2, err)
		}
	})

	t.Run("IsKnownSummaryFileExtCanonicalLanguageParity", func(t *testing.T) {
		t.Parallel()
		// Every extension in all 27 canonical languages and 9 companion format families must be recognized.
		for _, cap := range prescreens.CommentSyntaxLanguageRegistry {
			for _, ext := range cap.AllExtensions() {
				if !IsKnownSummaryFileExt(ext) {
					t.Errorf("canonical language %s ext %q missing from IsKnownSummaryFileExt", cap.Name, ext)
				}
			}
		}
		for _, cap := range prescreens.CommentSyntaxCompanionRegistry {
			for _, ext := range cap.AllExtensions() {
				if !IsKnownSummaryFileExt(ext) {
					t.Errorf("canonical companion %s ext %q missing from IsKnownSummaryFileExt", cap.Name, ext)
				}
			}
		}
		for _, ext := range []string{
			".cob", "COB", ".vb", ".vue", ".svelte", ".astro",
			".tofu", ".rego", ".gleam", ".wgsl", ".qml", ".xaml",
			".ipynb", ".bats", ".gdshader", ".go", ".py", ".md", ".hcl",
		} {
			if !IsKnownSummaryFileExt(ext) {
				t.Errorf("IsKnownSummaryFileExt(%q) = false, want true", ext)
			}
		}
		for _, ext := range []string{"", "   ", ".definitely_unknown_ext"} {
			if IsKnownSummaryFileExt(ext) {
				t.Errorf("IsKnownSummaryFileExt(%q) = true, want false", ext)
			}
		}
	})

	t.Run("RequireClearedActiveAndPostMergeRollover", func(t *testing.T) {
		t.Parallel()
		// 0. Zero-value and nil HygieneReport marshal non-nil UnclearedActiveIDs and redact secrets.
		rawZero, err := json.Marshal(HygieneReport{})
		if err != nil {
			t.Fatalf("json.Marshal(HygieneReport{}): %v", err)
		}
		if !strings.Contains(string(rawZero), `"uncleared_active_ids":[]`) || strings.Contains(string(rawZero), `"uncleared_active_ids":null`) {
			t.Fatalf("HygieneReport{} must serialize non-nil uncleared_active_ids: %s", string(rawZero))
		}
		var nilRep *HygieneReport
		nilCopy := nilRep.RedactedCopy()
		if nilCopy.UnclearedActiveIDs == nil || nilCopy.DeletedDroppedIDs == nil {
			t.Fatalf("(*HygieneReport)(nil).RedactedCopy() returned nil slices: %+v", nilCopy)
		}
		tok := "ghp_" + strings.Repeat("A1b2C3d4", 4) + "WXYZ"
		secRep := HygieneReport{
			UnclearedActiveCount: 1,
			UnclearedActiveIDs:   []string{"F-" + tok + "<tag>"},
		}
		rawSec, err := secRep.MarshalJSON()
		if err != nil {
			t.Fatalf("secRep.MarshalJSON(): %v", err)
		}
		if strings.Contains(string(rawSec), tok) || strings.Contains(string(rawSec), `\u003c`) {
			t.Fatalf("HygieneReport.MarshalJSON leaked secret or HTML-escaped: %s", string(rawSec))
		}

		// 1. single_file: completed branch with Fixed row fails even when RequireClearedActive=false;
		//    RequireClearedActive=true fails on Fixed and Open Follow-Up rows; Dropped-only passes;
		//    post-ClearActive passes both on branch and post-merge rollover on release/next.
		sfRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_single_file_clear", installer.InitOptions{
			Profile:       strPtr("strict"),
			DefaultBranch: strPtr("release/next"),
			ScaffoldDocs:  true,
		})
		initGitRepo(t, sfRepo, "release/next")
		testutil.SetBranchPureFS(t, sfRepo, "feat/hardening")

		sfPath := filepath.Join(sfRepo, "docs", "findings.md")
		writeSingleFile := func(doc string) {
			t.Helper()
			if err := os.WriteFile(sfPath, []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// 1a. Completed branch with uncleared Fixed row -> FAIL even with RequireClearedActive=false.
		writeSingleFile("# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/hardening` | — | Completed | Done |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `F-FIX-1` | Keep | Bug | Fixed | Fixed bug |\n" +
			"| `F-DROP-1` | Dropped | — | Dropped | Intentional design choice |\n\n" +
			"## Completed Branches\n\n" +
			"| Branch | Started | Completed | Merge Commit | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `feat/hardening` | — | Dec 22, 2026 | — | Completed |\n")

		repCompFixed, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef:              "release/next",
			RequireClearedActive: false,
			HomeDir:              home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene(completed+fixed): %v", err)
		}
		if repCompFixed.OK || repCompFixed.Check.Status != checks.StatusFail ||
			repCompFixed.UnclearedActiveCount != 1 || !reflect.DeepEqual(repCompFixed.UnclearedActiveIDs, []string{"F-FIX-1"}) ||
			!strings.Contains(repCompFixed.Check.Detail, "1 uncleared active finding row(s) in completed single-file ledger (open=0, closed=1, followup=0)") {
			t.Fatalf("expected FAIL for completed branch with uncleared Fixed row, got rep=%+v list=%+v", repCompFixed, repCompFixed.List)
		}

		// 1b. In-progress branch with Fixed + Open Follow-Up rows:
		//     - RequireClearedActive=false -> PASS (still in progress)
		//     - RequireClearedActive=true + RequireZeroOpen=true -> FAIL listing closed=1, followup=1
		//     - RequireClearedActive=true + RequireZeroOpen=false -> FAIL listing open=0, closed=1, followup=1
		writeSingleFile("# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n" +
			"| Branch | Started | Status | Next Gate |\n" +
			"| --- | --- | --- | --- |\n" +
			"| `feat/hardening` | — | In progress | Sweep |\n\n" +
			"## Active Branch Steps & Kept Findings\n\n" +
			"| ID | Triage | Bar | Status | Summary |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `F-FIX-1` | Keep | Bug | Fixed | Fixed bug |\n" +
			"| `F-FU-1` | Keep | Bug | Open Follow-Up | Follow up later |\n" +
			"| `F-DROP-1` | Dropped | — | Dropped | Intentional design choice |\n")

		repInProg, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef:              "release/next",
			RequireClearedActive: false,
			HomeDir:              home,
		})
		if err != nil || !repInProg.OK || repInProg.UnclearedActiveCount != 2 {
			t.Fatalf("expected in-progress single_file without RequireClearedActive to PASS with UnclearedActiveCount=2, got err=%v rep=%+v", err, repInProg)
		}

		repReqClearZeroOpen, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef:              "release/next",
			RequireZeroOpen:      true,
			RequireClearedActive: true,
			HomeDir:              home,
		})
		if err != nil || repReqClearZeroOpen.OK ||
			!strings.Contains(repReqClearZeroOpen.Check.Detail, "2 uncleared active finding row(s) in single-file ledger (closed=1, followup=1)") {
			t.Fatalf("expected FAIL for RequireClearedActive+RequireZeroOpen, got err=%v rep=%+v", err, repReqClearZeroOpen)
		}

		repReqClearNoZeroOpen, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef:              "release/next",
			RequireZeroOpen:      false,
			RequireClearedActive: true,
			HomeDir:              home,
		})
		if err != nil || repReqClearNoZeroOpen.OK ||
			!strings.Contains(repReqClearNoZeroOpen.Check.Detail, "2 uncleared active finding row(s) in completed single-file ledger (open=0, closed=1, followup=1)") {
			t.Fatalf("expected FAIL for RequireClearedActive without RequireZeroOpen, got err=%v rep=%+v", err, repReqClearNoZeroOpen)
		}

		// 1c. Dropped-only + ClearActive: true passes on branch AND post-merge rollover on release/next.
		if _, err := CompleteBranch(ctx, sfRepo, CompleteOptions{
			Summary:     "Completed feat/hardening cleanly",
			ClearActive: true,
			HomeDir:     home,
			Now:         &now,
		}); err != nil {
			t.Fatalf("CompleteBranch(ClearActive:true): %v", err)
		}
		repBranchClean, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef:              "release/next",
			RequireZeroOpen:      true,
			RequireCompleted:     true,
			RequireClearedActive: true,
			HomeDir:              home,
		})
		if err != nil || !repBranchClean.OK || repBranchClean.UnclearedActiveCount != 0 || len(repBranchClean.UnclearedActiveIDs) != 0 || repBranchClean.List.DroppedCount != 1 {
			t.Fatalf("expected PASS after ClearActive=true preserving Dropped row, got err=%v rep=%+v", err, repBranchClean)
		}

		// Commit completed cleared ledger, merge to release/next, start a fresh branch -> zero mixed-branch errors!
		runGitCmdForFindingsTest(t, sfRepo, "add", "docs/findings.md")
		runGitCmdForFindingsTest(t, sfRepo, "commit", "-m", "complete feat/hardening")
		runGitCmdForFindingsTest(t, sfRepo, "checkout", "release/next")
		runGitCmdForFindingsTest(t, sfRepo, "merge", "--no-ff", "feat/hardening", "-m", "merge feat/hardening")
		repRolloverBase, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef: "release/next",
			HomeDir: home,
		})
		if err != nil || !repRolloverBase.OK || repRolloverBase.UnclearedActiveCount != 0 {
			t.Fatalf("expected post-merge release/next rollover PASS, got err=%v rep=%+v", err, repRolloverBase)
		}
		testutil.SetBranchPureFS(t, sfRepo, "feat/next-pr")
		repNextBranch, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
			BaseRef: "release/next",
			HomeDir: home,
		})
		if err != nil || !repNextBranch.OK || len(repNextBranch.List.MixedActiveBranches) != 0 {
			t.Fatalf("expected next branch after ClearActive merge to have zero mixed-branch failures, got err=%v rep=%+v", err, repNextBranch)
		}

		// 2. per_branch_dir: passes with Fixed / Open Follow-Up rows even when RequireClearedActive=true.
		pbRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_per_branch_dir", installer.InitOptions{
			Profile:      strPtr("strict"),
			DocsFindings: strPtr("docs/findings"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, pbRepo, "main")
		testutil.SetBranchPureFS(t, pbRepo, "feat/pb-keep")
		pbFile := filepath.Join(pbRepo, "docs", "findings", "feat-pb-keep.md")
		pbDoc := "# Sweep Log: `feat/pb-keep`\n\n" +
			"| Branch | Status | Notes |\n" +
			"| --- | --- | --- |\n" +
			"| `feat/pb-keep` | Completed | Done |\n\n" +
			"## Kept Findings\n\n" +
			"| ID | Status | Summary |\n" +
			"| --- | --- | --- |\n" +
			"| `PB-1` | Fixed | Fixed in branch |\n" +
			"| `PB-2` | Open Follow-Up | Follow up |\n" +
			"| `PB-3` | Dropped | Out of bar nit |\n"
		if err := os.WriteFile(pbFile, []byte(pbDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		repPB, err := CheckFindingsHygiene(ctx, pbRepo, HygieneOptions{
			BaseRef:              "main",
			RequireZeroOpen:      true,
			RequireCompleted:     true,
			RequireClearedActive: true,
			HomeDir:              home,
		})
		if err != nil || !repPB.OK || repPB.UnclearedActiveCount != 0 || len(repPB.UnclearedActiveIDs) != 0 {
			t.Fatalf("per_branch_dir should PASS with Fixed/Follow-Up rows even under RequireClearedActive=true, got err=%v rep=%+v", err, repPB)
		}

		// 3. Global external mode: fails when uncleared active rows exist, passes after ClearActive=true.
		extHome := filepath.Join(tmp, "hygiene_ext_clear_home")
		if err := os.MkdirAll(extHome, 0o755); err != nil {
			t.Fatal(err)
		}
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: extHome})
		if err != nil {
			t.Fatal(err)
		}
		ucOpts := config.DefaultUserConfigInitOptions()
		ucOpts.Profile = "strict"
		ucOpts.StateMode = "external"
		ucOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
			t.Fatal(err)
		}
		extRepo := filepath.Join(tmp, "hygiene_ext_clear_repo")
		if err := os.MkdirAll(extRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, extRepo, "feat/ext-branch")
		if _, err := RecordFinding(ctx, extRepo, RecordOptions{
			FindingID: "EXT-1",
			Status:    "Fixed",
			Summary:   "Fixed external finding",
			HomeDir:   extHome,
			Now:       &now,
		}); err != nil {
			t.Fatalf("RecordFinding external: %v", err)
		}
		repExtFail, err := CheckFindingsHygiene(ctx, extRepo, HygieneOptions{
			RequireZeroOpen:      true,
			RequireClearedActive: true,
			HomeDir:              extHome,
		})
		if err != nil || repExtFail.OK || repExtFail.UnclearedActiveCount != 1 {
			t.Fatalf("expected Global external uncleared active row FAIL, got err=%v rep=%+v", err, repExtFail)
		}
		if _, err := CompleteBranch(ctx, extRepo, CompleteOptions{
			Summary:     "Completed external branch",
			ClearActive: true,
			HomeDir:     extHome,
			Now:         &now,
		}); err != nil {
			t.Fatalf("CompleteBranch external: %v", err)
		}
		repExtPass, err := CheckFindingsHygiene(ctx, extRepo, HygieneOptions{
			RequireZeroOpen:      true,
			RequireCompleted:     true,
			RequireClearedActive: true,
			HomeDir:              extHome,
		})
		if err != nil || !repExtPass.OK || repExtPass.UnclearedActiveCount != 0 {
			t.Fatalf("expected Global external PASS after ClearActive=true, got err=%v rep=%+v", err, repExtPass)
		}

		// 4. light, disabled (docs.findings = ""), Global chat, and excluded skip cleanly with non-nil UnclearedActiveIDs.
		lightRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_clear_light", installer.InitOptions{
			Profile: strPtr("light"),
		})
		disRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_clear_disabled", installer.InitOptions{
			Profile:      strPtr("standard"),
			DocsFindings: strPtr(""),
		})
		chatRepo := filepath.Join(tmp, "hygiene_clear_chat")
		if err := os.MkdirAll(chatRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		exclHome := filepath.Join(tmp, "hygiene_clear_excl_home")
		if err := os.MkdirAll(exclHome, 0o755); err != nil {
			t.Fatal(err)
		}
		exclUCPath, _ := config.UserConfigPath(config.ResolveOptions{HomeDir: exclHome})
		exclOpts := config.DefaultUserConfigInitOptions()
		exclOpts.ExcludePaths = []string{chatRepo}
		exclOpts.Force = true
		if _, err := config.WriteUserConfig(exclUCPath, exclOpts); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name string
			repo string
			home string
		}{
			{"light", lightRepo, home},
			{"disabled", disRepo, home},
			{"global_chat", chatRepo, home},
			{"excluded", chatRepo, exclHome},
		} {
			r, err := CheckFindingsHygiene(ctx, tc.repo, HygieneOptions{
				RequireZeroOpen:      true,
				RequireCompleted:     true,
				RequireClearedActive: true,
				HomeDir:              tc.home,
			})
			if err != nil || !r.OK || r.UnclearedActiveIDs == nil || len(r.UnclearedActiveIDs) != 0 {
				t.Errorf("%s: expected clean skip with non-nil empty UnclearedActiveIDs, got err=%v rep=%+v", tc.name, err, r)
			}
		}
	})

	t.Run("DetachedHeadRequireCompletedFailClosed", func(t *testing.T) {
		t.Parallel()
		repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_detached_head", installer.InitOptions{
			Profile:      strPtr("strict"),
			ScaffoldDocs: true,
		})
		initGitRepo(t, repo, "main")
		testutil.SetBranchPureFS(t, repo, "feat/detach")
		findingsPath := filepath.Join(repo, "docs", "findings.md")
		doc := "# Findings & Sweep Log\n\n" +
			"## Current Branch Overview\n\n| Branch | Status |\n| --- | --- |\n| `feat/detach` | Completed |\n\n" +
			"## Completed Branches\n\n| Branch | Completed | Summary |\n| --- | --- |\n| `feat/detach` | Dec 22, 2026 | Done |\n"
		if err := os.WriteFile(findingsPath, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForFindingsTest(t, repo, "add", "docs/findings.md")
		runGitCmdForFindingsTest(t, repo, "commit", "-m", "commit completed ledger")
		headSHA := testutil.HeadOIDPureFS(t, repo)
		runGitCmdForFindingsTest(t, repo, "checkout", "--detach", headSHA)

		repDetached, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef:          "main",
			RequireCompleted: true,
			HomeDir:          home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene(detached HEAD): %v", err)
		}
		if repDetached.OK || !repDetached.MissingCompletionStamp || repDetached.Check.Status != checks.StatusFail ||
			!strings.Contains(repDetached.Check.Detail, "detached HEAD") {
			t.Fatalf("expected detached HEAD under RequireCompleted to fail closed, got %+v", repDetached)
		}

		// Explicit Branch: "HEAD" also fails closed even when attached to a named branch.
		runGitCmdForFindingsTest(t, repo, "checkout", "feat/detach")
		repHeadLit, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef:          "main",
			Branch:           "HEAD",
			RequireCompleted: true,
			HomeDir:          home,
		})
		if err != nil {
			t.Fatalf("CheckFindingsHygiene(Branch=HEAD): %v", err)
		}
		if repHeadLit.OK || !repHeadLit.MissingCompletionStamp || repHeadLit.Check.Status != checks.StatusFail ||
			!strings.Contains(repHeadLit.Check.Detail, "detached HEAD") {
			t.Fatalf("expected explicit Branch=HEAD under RequireCompleted to fail closed, got %+v", repHeadLit)
		}
	})

	t.Run("InjectedEnvAndPlatformGlobalExternal", func(t *testing.T) {
		t.Parallel()
		extRepo := filepath.Join(tmp, "hygiene_injected_env_repo")
		if err := os.MkdirAll(extRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, extRepo, "feat/env-ext")

		envHome := filepath.Join(tmp, "hygiene_injected_home")
		xdgCfg := filepath.Join(tmp, "hygiene_xdg_config")
		xdgState := filepath.Join(tmp, "hygiene_xdg_state")
		for _, d := range []string{envHome, xdgCfg, xdgState} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		injEnv := map[string]string{
			"HOME":            envHome,
			"XDG_CONFIG_HOME": xdgCfg,
			"XDG_STATE_HOME":  xdgState,
		}
		resolveOpts := config.ResolveOptions{HomeDir: envHome, Env: injEnv, Platform: "linux"}
		ucPath, err := config.UserConfigPath(resolveOpts)
		if err != nil {
			t.Fatal(err)
		}
		ucOpts := config.DefaultUserConfigInitOptions()
		ucOpts.StateMode = "external"
		ucOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
			t.Fatal(err)
		}
		extDir, err := config.ExternalStateDir(extRepo, resolveOpts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			t.Fatal(err)
		}
		extLedger := filepath.Join(extDir, "findings.md")
		if err := os.WriteFile(extLedger, []byte(
			"# Findings & Sweep Log\n\n## Active Branch Steps & Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| `ENV-1` | Open | Open in injected XDG_STATE_HOME |\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}

		resolvedXDGState, err := filepath.EvalSymlinks(xdgState)
		if err != nil {
			resolvedXDGState = xdgState
		}

		// ListFindings with injected Env/Platform must resolve ledger under xdgState.
		listRes, err := ListFindings(ctx, extRepo, ListOptions{
			HomeDir:  envHome,
			Env:      injEnv,
			Platform: "linux",
		})
		if err != nil || !listRes.Exists || listRes.OpenCount != 1 || !strings.HasPrefix(listRes.File, resolvedXDGState) {
			t.Fatalf("ListFindings did not honor injected Env/Platform: err=%v res=%+v", err, listRes)
		}

		// CheckFindingsHygiene with injected Env/Platform must detect the open finding in xdgState
		// (advisory WARN under default standard, FAIL under enforce).
		hygAdvRes, err := CheckFindingsHygiene(ctx, extRepo, HygieneOptions{
			RequireZeroOpen: true,
			HomeDir:         envHome,
			Env:             injEnv,
			Platform:        "linux",
		})
		if err != nil || !hygAdvRes.OK || hygAdvRes.Check.Status != checks.StatusWarn || hygAdvRes.List == nil || !strings.HasPrefix(hygAdvRes.List.File, resolvedXDGState) {
			t.Fatalf("CheckFindingsHygiene(advisory) did not honor injected Env/Platform: err=%v res=%+v", err, hygAdvRes)
		}
		enfCfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		enfCfg.Mode = config.ModeGlobal
		enfCfg.Projectless.StateMode = "external"
		hygRes, err := CheckFindingsHygiene(ctx, extRepo, HygieneOptions{
			RequireZeroOpen: true,
			Config:          enfCfg,
			HomeDir:         envHome,
			Env:             injEnv,
			Platform:        "linux",
		})
		if err != nil || hygRes.OK || hygRes.List == nil || !strings.HasPrefix(hygRes.List.File, resolvedXDGState) {
			t.Fatalf("CheckFindingsHygiene did not honor injected Env/Platform: err=%v res=%+v", err, hygRes)
		}
	})

	t.Run("SingleParseCompletionStampLFAndCRLF", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			eol  string
		}{
			{"LF", "\n"},
			{"CRLF", "\r\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sfRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_eol_sf_"+tc.name, installer.InitOptions{
					Profile:      strPtr("strict"),
					ScaffoldDocs: true,
				})
				sfDoc := strings.Join([]string{
					"# Findings & Sweep Log",
					"",
					"## Current Branch Overview",
					"",
					"| Branch | Status |",
					"| --- | --- |",
					"| `feat/eol` | Completed |",
					"",
					"## Active Branch Steps & Kept Findings",
					"",
					"| ID | Triage | Bar | Status | Summary |",
					"| --- | --- | --- | --- | --- |",
					"| `D-EOL-1` | Dropped | — | Dropped | Intentional |",
					"",
					"## Completed Branches",
					"",
					"| Branch | Completed | Summary |",
					"| --- | --- | --- |",
					"| `feat/eol` | Dec 22, 2026 | Done |",
					"",
				}, tc.eol)
				if err := os.WriteFile(filepath.Join(sfRepo, "docs", "findings.md"), []byte(sfDoc), 0o644); err != nil {
					t.Fatal(err)
				}
				sfRep, err := CheckFindingsHygiene(ctx, sfRepo, HygieneOptions{
					Branch:               "feat/eol",
					RequireZeroOpen:      true,
					RequireCompleted:     true,
					RequireClearedActive: true,
					HomeDir:              home,
				})
				if err != nil || !sfRep.OK || sfRep.MissingCompletionStamp {
					t.Fatalf("single_file %s completion check failed: err=%v rep=%+v", tc.name, err, sfRep)
				}

				pbRepo := newFindingsTestRepo(t, ctx, tmp, "hygiene_eol_pb_"+tc.name, installer.InitOptions{
					Profile:      strPtr("strict"),
					DocsFindings: strPtr("docs/findings"),
					ScaffoldDocs: true,
				})
				pbDoc := strings.Join([]string{
					"# Sweep Log: `feat/eol`",
					"",
					"| Branch | Status |",
					"| --- | --- |",
					"| `feat/eol` | Completed |",
					"",
					"## Kept Findings",
					"",
					"| ID | Status | Summary |",
					"| --- | --- | --- |",
					"| `PB-EOL-1` | Fixed | Done |",
					"",
				}, tc.eol)
				if err := os.WriteFile(filepath.Join(pbRepo, "docs", "findings", "feat-eol.md"), []byte(pbDoc), 0o644); err != nil {
					t.Fatal(err)
				}
				pbRep, err := CheckFindingsHygiene(ctx, pbRepo, HygieneOptions{
					Branch:               "feat/eol",
					RequireZeroOpen:      true,
					RequireCompleted:     true,
					RequireClearedActive: true,
					HomeDir:              home,
				})
				if err != nil || !pbRep.OK || pbRep.MissingCompletionStamp {
					t.Fatalf("per_branch_dir %s completion check failed: err=%v rep=%+v", tc.name, err, pbRep)
				}
			})
		}
	})

}

func TestHasOpenSecurityFindingAndActiveLedger(t *testing.T) {
	t.Parallel()

	t.Run("HasOpenSecurityFinding", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			items []FindingItem
			want  bool
		}{
			{
				name:  "empty",
				items: nil,
				want:  false,
			},
			{
				name: "closed_and_dropped_security_ignored",
				items: []FindingItem{
					{ID: "SEC-1", Bar: "#3", Summary: "security issue", Category: "closed"},
					{ID: "SEC-2", Bar: "safety", Summary: "security bypass", Category: "dropped"},
				},
				want: false,
			},
			{
				name: "open_bar_hash3",
				items: []FindingItem{
					{ID: "R1-1", Bar: "#3", Summary: "path check", Category: "open"},
				},
				want: true,
			},
			{
				name: "open_bar_3_with_delim",
				items: []FindingItem{
					{ID: "R1-1", Bar: "Bar #3: bypass", Summary: "check", Category: "open"},
				},
				want: true,
			},
			{
				name: "open_bar_safety_and_security",
				items: []FindingItem{
					{ID: "R1-1", Bar: "Safety bypass", Summary: "check", Category: "open"},
				},
				want: true,
			},
			{
				name: "followup_bar_security",
				items: []FindingItem{
					{ID: "R1-1", Bar: "Security gate", Summary: "follow up", Category: "followup"},
				},
				want: true,
			},
			{
				name: "open_bar_non_matching_prefix_30",
				items: []FindingItem{
					{ID: "R1-1", Bar: "30", Summary: "unrelated", Category: "open"},
				},
				want: false,
			},
			{
				name: "open_id_sec_dash",
				items: []FindingItem{
					{ID: "SEC-12", Bar: "#1", Summary: "bug", Category: "open"},
				},
				want: true,
			},
			{
				name: "open_id_sec_digit",
				items: []FindingItem{
					{ID: "SEC1", Bar: "#1", Summary: "bug", Category: "open"},
				},
				want: true,
			},
			{
				name: "followup_id_suffix_sec",
				items: []FindingItem{
					{ID: "R2-SEC", Bar: "#1", Summary: "bug", Category: "followup"},
				},
				want: true,
			},
			{
				name: "open_id_non_matching_section",
				items: []FindingItem{
					{ID: "SECTION-1", Bar: "#1", Summary: "bug", Category: "open"},
				},
				want: false,
			},
			{
				name: "open_summary_security",
				items: []FindingItem{
					{ID: "R1-4", Bar: "#1", Summary: "Hardening security boundary", Category: "open"},
				},
				want: true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := HasOpenSecurityFinding(tc.items); got != tc.want {
					t.Errorf("HasOpenSecurityFinding(%+v) = %v, want %v", tc.items, got, tc.want)
				}
			})
		}
	})

	t.Run("HasActiveLedger", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			cfg  *config.Config
			want bool
		}{
			{
				name: "nil_config",
				cfg:  nil,
				want: false,
			},
			{
				name: "project_with_findings",
				cfg: &config.Config{
					Mode: config.ModeProject,
					Docs: config.DocsConfig{Findings: "docs/findings.md"},
				},
				want: true,
			},
			{
				name: "project_empty_findings",
				cfg: &config.Config{
					Mode: config.ModeProject,
					Docs: config.DocsConfig{Findings: "   "},
				},
				want: false,
			},
			{
				name: "global_external",
				cfg: &config.Config{
					Mode:        config.ModeGlobal,
					Projectless: config.ProjectlessConfig{StateMode: "external"},
				},
				want: true,
			},
			{
				name: "global_chat",
				cfg: &config.Config{
					Mode:        config.ModeGlobal,
					Projectless: config.ProjectlessConfig{StateMode: "chat"},
				},
				want: false,
			},
			{
				name: "excluded",
				cfg: &config.Config{
					Mode:        config.ModeExcluded,
					Docs:        config.DocsConfig{Findings: "docs/findings.md"},
					Projectless: config.ProjectlessConfig{StateMode: "external"},
				},
				want: false,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := HasActiveLedger(tc.cfg); got != tc.want {
					t.Errorf("HasActiveLedger(%+v) = %v, want %v", tc.cfg, got, tc.want)
				}
			})
		}
	})
}

func TestFindingsHygieneAndNonConvergenceConfigModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")

	repo := newFindingsTestRepo(t, ctx, tmp, "hygiene_modes", installer.InitOptions{
		Profile:      strPtr("strict"),
		ScaffoldDocs: true,
	})
	content := strings.Join([]string{
		"## Active Branch Steps & Kept Findings",
		"",
		"| ID | Status | Summary |",
		"| --- | --- | --- |",
		"| `R1-1` | Open | Touch `internal/foo.go` |",
		"| `R2-1` | Open | Touch `internal/foo.go` |",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(repo, "docs", "findings.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// Enforce fails closed on RequireZeroOpen.
	enfCfg, err := config.DefaultConfigForProfile("strict")
	if err != nil {
		t.Fatal(err)
	}
	enfRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{RequireZeroOpen: true, HomeDir: home, Config: enfCfg})
	if err != nil || enfRep.OK || enfRep.Check.Status != checks.StatusFail {
		t.Fatalf("enforce mode expected FAIL, got err=%v rep=%+v", err, enfRep)
	}

	// Advisory warns without failing.
	advCfg := *enfCfg
	advCfg.Workflow.FindingsHygieneMode = "advisory"
	advRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{RequireZeroOpen: true, HomeDir: home, Config: &advCfg})
	if err != nil || !advRep.OK || advRep.Check.Status != checks.StatusWarn {
		t.Fatalf("advisory mode expected OK+WARN, got err=%v rep=%+v", err, advRep)
	}

	// Off skips even under strict profile.
	offCfg := *enfCfg
	offCfg.Workflow.FindingsHygieneMode = "off"
	offRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{RequireZeroOpen: true, HomeDir: home, Config: &offCfg})
	if err != nil || !offRep.OK || offRep.Check.Status != checks.StatusPass || !strings.Contains(offRep.Check.Detail, "findings_hygiene_mode = off") {
		t.Fatalf("off mode expected skipped PASS, got err=%v rep=%+v", err, offRep)
	}

	// Non-convergence mode off skips non_convergence check.
	ncOffCfg := *enfCfg
	ncOffCfg.Workflow.NonConvergenceMode = "off"
	ncOffRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{HomeDir: home, Config: &ncOffCfg})
	if err != nil || ncOffRep.NonConvergenceCheck == nil || ncOffRep.NonConvergenceCheck.Status != checks.StatusPass || !strings.Contains(ncOffRep.NonConvergenceCheck.Detail, "non_convergence_mode = off") {
		t.Fatalf("non_convergence_mode=off expected skipped PASS, got err=%v nc=%+v", err, ncOffRep.NonConvergenceCheck)
	}

	// M7-5: findings_hygiene_mode = off with non_convergence_mode = enforce
	// still populates NonConvergenceCheck and List while keeping Check skipped PASS.
	decoupledCfg := *enfCfg
	decoupledCfg.Workflow.FindingsHygieneMode = "off"
	decoupledCfg.Workflow.NonConvergenceMode = "enforce"
	decRep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{RequireZeroOpen: true, HomeDir: home, Config: &decoupledCfg})
	if err != nil {
		t.Fatalf("decoupled CheckFindingsHygiene error: %v", err)
	}
	if !decRep.OK || decRep.Check.Status != checks.StatusPass || !strings.Contains(decRep.Check.Detail, "findings_hygiene_mode = off") {
		t.Fatalf("expected skipped PASS hygiene check, got OK=%v check=%+v", decRep.OK, decRep.Check)
	}
	if decRep.NonConvergenceCheck == nil || decRep.NonConvergenceCheck.Status != checks.StatusWarn {
		t.Fatalf("expected non_convergence WARN when decoupled from hygiene off, got %+v", decRep.NonConvergenceCheck)
	}
	if decRep.List == nil || !decRep.List.NonConvergenceWarning || len(decRep.List.NonConvergenceWarnings) == 0 {
		t.Fatalf("expected populated List.NonConvergenceWarnings, got %+v", decRep.List)
	}
}

func TestCommitModeFindingsMonorepoSubpathInvalidRefTreeAndOversize(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	repo := t.TempDir()
	initGitRepo(t, repo, "main")

	subDir := filepath.Join(repo, "apps", "svc")
	findingsDir := filepath.Join(subDir, "docs")
	if err := os.MkdirAll(findingsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ledger := strings.Join([]string{
		"# Findings",
		"",
		"## Dropped Findings",
		"",
		"| ID | Status | Reason |",
		"| --- | --- | --- |",
		"| `D-1` | Dropped | synthetic |",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(findingsDir, "findings.md"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, cfgErr := config.DefaultConfigForProfile("strict")
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	cfg.Mode = config.ModeProject
	cfg.Docs.Findings = "docs/findings.md"
	cfg.Git.DefaultBranch = "main"
	cfg.Workflow.FindingsHygieneMode = "enforce"

	runGit := func(args ...string) {
		t.Helper()
		testutil.RunGit(t, repo, args...)
	}
	runGit("add", ".")
	runGit("commit", "-m", "add monorepo findings ledger")

	// 1. Monorepo subpath loads committed findings via cat-file blob.
	loaded, err := loadCommitProjectFindings(ctx, subDir, cfg, "HEAD", ListOptions{StatusFilter: "all", Branch: strPtr("main")})
	if err != nil {
		t.Fatalf("monorepo loadCommitProjectFindings error: %v", err)
	}
	if !loaded.result.Exists || loaded.result.DroppedCount != 1 {
		t.Fatalf("expected Exists=true DroppedCount=1 for monorepo subpath, got Exists=%v DroppedCount=%d", loaded.result.Exists, loaded.result.DroppedCount)
	}

	// 2. Directory path (tree object) returns exists=false under cat-file blob (never directory listing).
	if _, exists, err := gitShowBounded(ctx, repo, "apps/svc", "HEAD", "docs"); err != nil || exists {
		t.Fatalf("expected tree object to return ('', false, nil), got exists=%v err=%v", exists, err)
	}

	// 4. Oversized committed file wraps gitutil.ErrOutputTooLarge via wrapFindingsError.
	oversize := strings.Repeat("x", int(MaxFindingsFileBytes)+16)
	if err := os.WriteFile(filepath.Join(findingsDir, "big.md"), []byte(oversize), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "add oversized findings file")

	_, _, overErr := gitShowBounded(ctx, repo, "apps/svc", "HEAD", "docs/big.md")
	if overErr == nil {
		t.Fatalf("expected oversize error from gitShowBounded")
	}
	var fErr *FindingsError
	if !errors.As(overErr, &fErr) {
		t.Errorf("expected *FindingsError wrapper, got %T: %v", overErr, overErr)
	}
	if !errors.Is(overErr, gitutil.ErrOutputTooLarge) {
		t.Errorf("expected wrapped gitutil.ErrOutputTooLarge, got: %v", overErr)
	}

	// 5. Commit archive lookup respects monorepo subpath when resolving dropped IDs.
	archiveDir := filepath.Join(findingsDir, "findings", "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, "archived.md"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "add monorepo archive")
	missing := map[string]bool{"d-1": true}
	readCount, archErr := resolveMissingIDsFromCommitArchives(ctx, repo, "apps/svc", "HEAD", "docs/findings.md", loaded, missing)
	if archErr != nil {
		t.Fatalf("resolveMissingIDsFromCommitArchives error: %v", archErr)
	}
	if readCount != 1 || len(missing) != 0 {
		t.Errorf("expected archive lookup to resolve d-1 (readCount=1, missing=0), got readCount=%d missing=%v", readCount, missing)
	}
	_ = home
}

func TestCheckFindingsHygienePreResolvedGitFastPath(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()

	// 1. Non-git directory returns clean with zero git spawns.
	t.Run("nongit_empty_path", func(t *testing.T) {
		t.Setenv("GIT_DIR", "")
		t.Setenv("GIT_WORK_TREE", "")
		t.Setenv("GIT_CEILING_DIRECTORIES", "")
		t.Setenv("PATH", "")

		repo := t.TempDir()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mode = config.ModeProject
		cfg.Docs.Findings = "docs/findings.md"
		cfg.Git.DefaultBranch = "main"

		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef: "main",
			Config:  cfg,
			HomeDir: home,
		})
		if err != nil || !rep.OK {
			t.Fatalf("non-git CheckFindingsHygiene = (%+v, %v), want OK=true", rep, err)
		}
	})

	// 2. Clean untouched skip vs dirty/touched/unknown fallback.
	repo := t.TempDir()
	ledger := "# Findings\n\n## Active Branch\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| — | — | — | — | — |\n\n## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| D-1 | Dropped | out of bar |\n"
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "findings.md"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo, "feat/pre")

	// Commit removal of D-1 on feat/pre so a real git check would flag D-1 as deleted.
	removedLedger := "# Findings\n\n## Active Branch\n\n| ID | Triage | Bar | Status | Summary |\n| --- | --- | --- | --- | --- |\n| — | — | — | — | — |\n\n## Dropped Findings\n\n| ID | Status | Reason |\n| --- | --- | --- |\n| — | — | — |\n"
	if err := os.WriteFile(filepath.Join(repo, "docs", "findings.md"), []byte(removedLedger), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		testutil.RunGit(t, repo, args...)
	}
	runGit("add", "docs/findings.md")
	runGit("commit", "-m", "drop row D-1")

	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject
	cfg.Docs.Findings = "docs/findings.md"
	cfg.Git.DefaultBranch = "main"
	cfg.Workflow.FindingsHygieneMode = "enforce"

	// Invalid BaseRef still fails closed even when PreResolvedGit says clean+untouched.
	_, err = CheckFindingsHygiene(ctx, repo, HygieneOptions{
		BaseRef: "bad ref!",
		Config:  cfg,
		HomeDir: home,
		PreResolvedGit: &PreResolvedGit{
			GitToplevel:       repo,
			Branch:            "feat/pre",
			TreeClean:         true,
			ChangedPathsKnown: true,
			ChangedPaths:      []string{"other.go"},
		},
	})
	if err == nil {
		t.Fatalf("expected invalid BaseRef to fail closed before PreResolvedGit fast path")
	}

	// Clean + ChangedPathsKnown=true + ledger absent -> skips deleted-dropped check (OK=true).
	repSkip, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
		BaseRef: "main",
		Config:  cfg,
		HomeDir: home,
		PreResolvedGit: &PreResolvedGit{
			GitToplevel:       repo,
			Branch:            "feat/pre",
			TreeClean:         true,
			ChangedPathsKnown: true,
			ChangedPaths:      []string{"other.go"},
		},
	})
	if err != nil || !repSkip.OK {
		t.Fatalf("clean untouched fast path = (%+v, %v), want OK=true", repSkip, err)
	}

	// Clean + ChangedPathsKnown=true + ledger present (case-insensitive) -> runs check and catches D-1.
	repHit, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
		BaseRef: "main",
		Config:  cfg,
		HomeDir: home,
		PreResolvedGit: &PreResolvedGit{
			GitToplevel:       repo,
			Branch:            "feat/pre",
			TreeClean:         true,
			ChangedPathsKnown: true,
			ChangedPaths:      []string{"DOCS/FINDINGS.MD"},
			CaseInsensitive:   true,
		},
	})
	if err != nil || repHit.OK || len(repHit.DeletedDroppedIDs) != 1 || repHit.DeletedDroppedIDs[0] != "D-1" {
		t.Fatalf("touched case-insensitive = (%+v, %v), want deleted D-1", repHit, err)
	}

	// Dirty tree or ChangedPathsKnown=false falls back to git and catches D-1.
	repDirty, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
		BaseRef: "main",
		Config:  cfg,
		HomeDir: home,
		PreResolvedGit: &PreResolvedGit{
			GitToplevel:       repo,
			Branch:            "feat/pre",
			TreeClean:         false,
			ChangedPathsKnown: true,
			ChangedPaths:      []string{"other.go"},
		},
	})
	if err != nil || repDirty.OK || len(repDirty.DeletedDroppedIDs) != 1 {
		t.Fatalf("dirty fallback = (%+v, %v), want deleted D-1", repDirty, err)
	}

	repUnknown, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
		BaseRef: "main",
		Config:  cfg,
		HomeDir: home,
		PreResolvedGit: &PreResolvedGit{
			GitToplevel:       repo,
			Branch:            "feat/pre",
			TreeClean:         true,
			ChangedPathsKnown: false,
		},
	})
	if err != nil || repUnknown.OK || len(repUnknown.DeletedDroppedIDs) != 1 {
		t.Fatalf("ChangedPathsKnown=false fallback = (%+v, %v), want deleted D-1", repUnknown, err)
	}
}

func TestCheckRealCaseProvenance(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		text string
		want string
	}{
		{"iso_date_and_url", "Acme outage 2026-03-14 https://example.com/incident/1", ""},
		{"month_year_and_source_label", "Observed March 2026 source: customer ticket", ""},
		{"abbrev_month_and_issue_hash", "Hit Jan 2025 issue #42", ""},
		{"iso_date_and_cve", "2024-11-02 CVE-2024-12345 mitigation", ""},
		{"iso_date_and_rfc", "2025-07-01 RFC 9110 framing", ""},
		{"iso_date_and_sec", "2025-02-10 SEC audit finding", ""},
		{"iso_date_and_pr_hash", "2026-01-19 pr #512 regression", ""},
		{"missing_both", "hypothetical crash on malformed input", "missing date and source citation"},
		{"missing_date_only", "https://example.com/issue/7", "missing date"},
		{"missing_source_only", "happened on 2026-03-14 in staging", "missing source citation"},
		{"bare_year_not_date", "2026 issue #9", "missing date"},
		{"empty_string", "", "missing date and source citation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckRealCaseProvenance(tc.text); got != tc.want {
				t.Errorf("CheckRealCaseProvenance(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}

	markerCases := []struct {
		name    string
		summary string
		want    bool
	}{
		{"valid_marker", "Enforce boundary \u2014 Guard invariant: docs/intent.md 1.28", true},
		{"valid_marker_lowercase", "guard invariant: bar.protected_files lock", true},
		{"valid_backtick_ref", "Guard invariant: `docs/intent.md 1.4`", true},
		{"placeholder_dash", "Guard invariant: -", false},
		{"placeholder_none", "Guard invariant: none", false},
		{"placeholder_na", "Guard invariant: N/A", false},
		{"placeholder_tbd", "Guard invariant: TBD", false},
		{"placeholder_todo", "Guard invariant: todo", false},
		{"placeholder_empty", "Guard invariant:   ", false},
		{"placeholder_before_emdash", "Guard invariant: none \u2014 real details after", false},
		{"prefix_word_not_matched", "safeguard invariant: docs/intent.md 1.2", false},
		{"second_valid_marker_after_placeholder", "Guard invariant: tbd \u2014 Guard invariant: docs/intent.md 1.17", true},
	}
	for _, tc := range markerCases {
		t.Run("marker_"+tc.name, func(t *testing.T) {
			if got := hasGuardInvariantMarker(tc.summary); got != tc.want {
				t.Errorf("hasGuardInvariantMarker(%q) = %v, want %v", tc.summary, got, tc.want)
			}
		})
	}
}

func TestRecordFindingRealCasesOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)

	tmp, home := newTempHome(t)
	realCasesTrue := true
	repo := newFindingsTestRepo(t, ctx, tmp, "rco_repo", installer.InitOptions{
		Timezone:      strPtr("UTC"),
		ClockFormat:   strPtr("24h"),
		RealCasesOnly: &realCasesTrue,
		ScaffoldDocs:  false,
	})
	initGitRepo(t, repo, "feat/rco-test")
	findingsPath := filepath.Join(repo, "docs", "findings.md")

	// 1. Missing provenance fails closed (including under --dry-run) without creating file.
	for _, dry := range []bool{false, true} {
		_, err := RecordFinding(ctx, repo, RecordOptions{
			FindingID: "F-NO-PROV",
			Status:    "Open",
			Summary:   "Speculative edge case",
			DryRun:    dry,
			HomeDir:   home,
			Now:       &fixedNow,
		})
		var fe *FindingsError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "bar.real_cases_only is enabled") || !strings.Contains(err.Error(), "missing date and source citation") {
			t.Fatalf("dry=%v expected provenance error, got %v", dry, err)
		}
	}
	if _, err := os.Stat(findingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("findings.md must not be created on rejected RecordFinding")
	}

	// 2. Anti-self-prefix bypass: date-only --real-case must fail before " — Real case: " prefix is added.
	_, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-DATE-ONLY",
		Status:    "Open",
		Summary:   "Parser edge case",
		RealCase:  "2026-03-14",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err == nil || !strings.Contains(err.Error(), "missing source citation") {
		t.Fatalf("expected date-only --real-case to fail with missing source citation, got %v", err)
	}

	// 3. Source-only --real-case fails with missing date.
	_, err = RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-SRC-ONLY",
		Status:    "Open",
		Summary:   "Parser edge case",
		RealCase:  "https://example.com/issue/77",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err == nil || !strings.Contains(err.Error(), "missing date") {
		t.Fatalf("expected source-only --real-case to fail with missing date, got %v", err)
	}

	// 4. Mutual exclusion, whitespace-only, and placeholder --guard-invariant rejected.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID:      "F-BOTH",
		Status:         "Open",
		Summary:        "Both flags",
		RealCase:       "Acme 2026-03-14 https://example.com/1",
		GuardInvariant: "docs/intent.md 1.28",
		HomeDir:        home,
		Now:            &fixedNow,
	}); err == nil || !strings.Contains(err.Error(), "cannot combine --real-case with --guard-invariant") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}
	for _, tc := range []struct {
		name string
		opts RecordOptions
		want string
	}{
		{"ws_real_case", RecordOptions{FindingID: "F-WS1", Status: "Open", Summary: "s", RealCase: "   ", HomeDir: home}, "--real-case must not be empty"},
		{"ws_guard_inv", RecordOptions{FindingID: "F-WS2", Status: "Open", Summary: "s", GuardInvariant: "\t ", HomeDir: home}, "--guard-invariant must not be empty"},
		{"placeholder_guard", RecordOptions{FindingID: "F-PH", Status: "Open", Summary: "s", GuardInvariant: "TBD", HomeDir: home}, "placeholders are not allowed"},
	} {
		if _, err := RecordFinding(ctx, repo, tc.opts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want substring %q", tc.name, err, tc.want)
		}
	}

	// 5. Valid --real-case succeeds, appends suffix idempotently, and records RealCase on result.
	rec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-OK",
		Status:    "Open",
		Summary:   "Fix nil dereference",
		RealCase:  "Acme 2026-03-14 https://example.com/inc/42",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("valid --real-case RecordFinding: %v", err)
	}
	if rec.RealCase != "Acme 2026-03-14 https://example.com/inc/42" {
		t.Fatalf("unexpected rec.RealCase: %q", rec.RealCase)
	}
	// Re-record with same --real-case and suffix already in Summary: must not duplicate suffix.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-OK",
		Status:    "Closed",
		Summary:   "Fix nil dereference \u2014 Real case: Acme 2026-03-14 https://example.com/inc/42",
		RealCase:  "Acme 2026-03-14 https://example.com/inc/42",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("idempotent re-record: %v", err)
	}
	if got := strings.Count(readFileText(t, findingsPath), "Real case: Acme 2026-03-14"); got != 1 {
		t.Fatalf("expected 1 Real case suffix, got %d:\n%s", got, readFileText(t, findingsPath))
	}

	// 6. Split provenance across --summary (date) + --real-case (source) passes.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-SPLIT",
		Status:    "Open",
		Summary:   "Observed crash 2026-05-01",
		RealCase:  "https://example.com/issue/99",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("split provenance failed: %v", err)
	}

	// 7. --guard-invariant exempts docs.intent guard findings and appends suffix.
	gRec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID:      "F-GUARD",
		Status:         "Open",
		Summary:        "Enforce parser boundary",
		GuardInvariant: "docs/intent.md 1.28",
		HomeDir:        home,
		Now:            &fixedNow,
	})
	if err != nil {
		t.Fatalf("--guard-invariant RecordFinding: %v", err)
	}
	if gRec.GuardInvariant != "docs/intent.md 1.28" || !strings.Contains(gRec.RenderedMarkdown, "Guard invariant: docs/intent.md 1.28") {
		t.Fatalf("unexpected guard result: %+v", gRec)
	}

	// 8. SEC-ID and Dropped status are exempt even in 3-column schema.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "SEC-1",
		Status:    "Open",
		Summary:   "Security hardening check",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("SEC-1 should be exempt: %v", err)
	}
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-SPEC-DROP",
		Status:    "Dropped",
		Summary:   "Speculative case dropped without provenance",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("Dropped row should be exempt: %v", err)
	}

	// 9. 5-column schema: backtick-wrapped `Bar #3` is exempt and preserved on status-only update.
	fiveCol := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (UTC) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `feat/rco-test` | Dec 30, 2026, 05:00 UTC | Active | Review |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| \u2014 | \u2014 | \u2014 | \u2014 | None yet |\n"
	if err := os.WriteFile(findingsPath, []byte(fiveCol), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-BAR3",
		Status:    "Open",
		Triage:    "Keep",
		Bar:       "`Bar #3`",
		Summary:   "Safety bypass guard",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("backtick `Bar #3` should be exempt: %v", err)
	}
	// Status-only update without re-passing --bar preserves existing `Bar #3`.
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-BAR3",
		Status:    "Closed",
		Summary:   "Fixed safety bypass guard",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("in-place update preserving `Bar #3` failed: %v", err)
	}
	if !strings.Contains(readFileText(t, findingsPath), "| `F-BAR3` | Keep | `Bar #3` | Closed | Fixed safety bypass guard |") {
		t.Fatalf("5-col row not preserved:\n%s", readFileText(t, findingsPath))
	}

	// 10. Secret redaction in error messages and JSON output.
	secret := "ghp_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	_, err = RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-" + secret,
		Status:    "Open",
		Summary:   "No provenance",
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected secret redacted in error, got %v", err)
	}
	secRec, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID: "F-REDACT",
		Status:    "Open",
		Summary:   "2026-03-14 incident",
		RealCase:  "https://example.com/" + secret,
		HomeDir:   home,
		Now:       &fixedNow,
	})
	if err != nil {
		t.Fatalf("secret redaction record: %v", err)
	}
	rawJSON, err := json.Marshal(secRec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), secret) {
		t.Fatalf("secret leaked into JSON: %s", rawJSON)
	}

	// 11. Inactive when bar.real_cases_only = false and in Global Mode (chat & external).
	realCasesFalse := false
	offRepo := newFindingsTestRepo(t, ctx, tmp, "rco_off", installer.InitOptions{
		RealCasesOnly: &realCasesFalse,
		ScaffoldDocs:  false,
	})
	initGitRepo(t, offRepo, "feat/off")
	if _, err := RecordFinding(ctx, offRepo, RecordOptions{
		FindingID: "F-OFF",
		Status:    "Open",
		Summary:   "No provenance needed when disabled",
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("real_cases_only=false should allow missing provenance: %v", err)
	}

	globalRepo := filepath.Join(tmp, "global_rco")
	if err := os.MkdirAll(globalRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, globalRepo, "feat/global")
	for _, sm := range []string{"chat", "external"} {
		gHome := filepath.Join(tmp, "ghome_"+sm)
		writeUserConfigForTest(t, gHome, func(o *config.UserConfigInitOptions) {
			o.StateMode = sm
		})
		resG, err := RecordFinding(ctx, globalRepo, RecordOptions{
			FindingID: "F-G-" + sm,
			Status:    "Open",
			Summary:   "Global mode row without provenance",
			HomeDir:   gHome,
			Now:       &fixedNow,
		})
		if err != nil {
			t.Fatalf("global %s RecordFinding: %v", sm, err)
		}
		if resG.StateMode != sm {
			t.Fatalf("global %s stateMode=%q", sm, resG.StateMode)
		}
	}

	// 12. R1-1 (Spec v2): schema-aware column-persistence alignment across
	// 3-col single-file/per-branch scaffolds, 4-col partial tables, and 2-col degenerate tables.
	t.Run("R1_1_3ColDefaultScaffolds", func(t *testing.T) {
		for _, modeTC := range []struct {
			name        string
			dirMode     bool
			ledgerRel   string
			scaffoldDoc string
		}{
			{
				name:      "single_file",
				dirMode:   false,
				ledgerRel: filepath.Join("docs", "findings.md"),
				scaffoldDoc: "# Findings & Sweep Log\n\n" +
					"## Active Branch Steps & Kept Findings\n\n" +
					"| ID | Status | Summary |\n" +
					"| --- | --- | --- |\n" +
					"| \u2014 | \u2014 | None yet |\n",
			},
			{
				name:      "per_branch_dir",
				dirMode:   true,
				ledgerRel: filepath.Join("docs", "findings", "feat-rco-3col.md"),
				scaffoldDoc: "# Sweep Log: `feat/rco-3col`\n\n" +
					"| Branch | Status | Notes |\n" +
					"| --- | --- | --- |\n" +
					"| `feat/rco-3col` | In progress | Target: `main` |\n\n" +
					"## Kept Findings\n\n" +
					"| ID | Status | Summary |\n" +
					"| --- | --- | --- |\n" +
					"| \u2014 | \u2014 | None yet |\n",
			},
		} {
			t.Run(modeTC.name, func(t *testing.T) {
				initOpts := installer.InitOptions{
					Timezone:      strPtr("UTC"),
					ClockFormat:   strPtr("24h"),
					RealCasesOnly: &realCasesTrue,
					ScaffoldDocs:  false,
				}
				if modeTC.dirMode {
					initOpts.DocsFindings = strPtr("docs/findings")
				}
				sRepo := newFindingsTestRepo(t, ctx, tmp, "rco_3col_"+modeTC.name, initOpts)
				initGitRepo(t, sRepo, "feat/rco-3col")
				sPath := filepath.Join(sRepo, modeTC.ledgerRel)
				if err := os.MkdirAll(filepath.Dir(sPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(sPath, []byte(modeTC.scaffoldDoc), 0o644); err != nil {
					t.Fatal(err)
				}

				// (b) --triage Dropped --status Open must fail closed before write; --status Dropped succeeds.
				if _, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-TRIAGE-DROP",
					Triage:    "Dropped",
					Status:    "Open",
					Summary:   "Unpersisted triage drop",
					HomeDir:   home,
					Now:       &fixedNow,
				}); err == nil || !strings.Contains(err.Error(), "bar.real_cases_only is enabled") {
					t.Fatalf("expected 3-col --triage Dropped --status Open to fail closed, got %v", err)
				}
				if got := readFileText(t, sPath); got != modeTC.scaffoldDoc {
					t.Fatalf("rejected 3-col write mutated ledger:\n%s", got)
				}
				if _, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-STATUS-DROP",
					Status:    "Dropped",
					Summary:   "Speculative dropped via status",
					HomeDir:   home,
					Now:       &fixedNow,
				}); err != nil {
					t.Fatalf("3-col --status Dropped should pass: %v", err)
				}

				// (a) --bar "Bar #3" and backtick-wrapped "`Bar #3`" + --step + DryRun + idempotent re-record.
				dryRes, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-BAR3",
					Status:    "Open",
					Bar:       "Bar #3",
					Summary:   "Guard boundary",
					Step:      "Round 1",
					DryRun:    true,
					HomeDir:   home,
					Now:       &fixedNow,
				})
				if err != nil {
					t.Fatalf("dry-run 3-col Bar #3: %v", err)
				}
				if dryRes.Written || dryRes.GuardInvariant != "" || !strings.Contains(dryRes.RenderedMarkdown, "\u2014 Guard invariant: Bar #3") {
					t.Fatalf("unexpected dry-run 3-col Bar #3 result: %+v", dryRes)
				}

				barRes, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-BAR3",
					Status:    "Open",
					Bar:       "Bar #3",
					Summary:   "Guard boundary",
					Step:      "Round 1",
					HomeDir:   home,
					Now:       &fixedNow,
				})
				if err != nil {
					t.Fatalf("3-col Bar #3: %v", err)
				}
				if barRes.GuardInvariant != "" || !strings.Contains(barRes.RenderedMarkdown, "\u2014 Guard invariant: Bar #3") {
					t.Fatalf("unexpected 3-col Bar #3 result: %+v", barRes)
				}
				content := readFileText(t, sPath)
				if !strings.Contains(content, "- **Round 1 (Dec 30, 2026, 05:00 UTC):** Guard boundary \u2014 Guard invariant: Bar #3") {
					t.Fatalf("expected step bullet with Guard invariant suffix:\n%s", content)
				}

				// Backtick-wrapped `Bar #3` persists cleanly and round-trips.
				if _, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-BT",
					Status:    "Open",
					Bar:       "`Bar #3`",
					Summary:   "Backtick guard boundary",
					HomeDir:   home,
					Now:       &fixedNow,
				}); err != nil {
					t.Fatalf("3-col backtick `Bar #3`: %v", err)
				}

				// Idempotent re-record with Guard invariant already in summary does not duplicate suffix.
				if _, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-BAR3",
					Status:    "Closed",
					Bar:       "Bar #3",
					Summary:   "Guard boundary \u2014 Guard invariant: Bar #3",
					HomeDir:   home,
					Now:       &fixedNow,
				}); err != nil {
					t.Fatalf("idempotent 3-col Bar #3 re-record: %v", err)
				}
				if strings.Count(readFileText(t, sPath), "| `F-3COL-BAR3` | Closed | Guard boundary \u2014 Guard invariant: Bar #3 |") != 1 {
					t.Fatalf("expected exactly one clean non-duplicated 3-col row:\n%s", readFileText(t, sPath))
				}

				// SEC-1 + --bar "Bar #3" does NOT append redundant Guard invariant suffix.
				secRes, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "SEC-1",
					Status:    "Open",
					Bar:       "Bar #3",
					Summary:   "Security check",
					HomeDir:   home,
					Now:       &fixedNow,
				})
				if err != nil {
					t.Fatalf("3-col SEC-1 Bar #3: %v", err)
				}
				if strings.Contains(secRes.RenderedMarkdown, "Guard invariant:") {
					t.Fatalf("SEC-1 must not append redundant Guard invariant suffix: %q", secRes.RenderedMarkdown)
				}

				// (c) --bar "Bar #3" + valid --real-case must NOT double-append Guard invariant.
				rcRes, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-RC",
					Status:    "Open",
					Bar:       "Bar #3",
					Summary:   "Real safety incident",
					RealCase:  "Acme 2026-03-14 https://example.com/inc/7",
					HomeDir:   home,
					Now:       &fixedNow,
				})
				if err != nil {
					t.Fatalf("3-col Bar #3 + real-case: %v", err)
				}
				if !strings.Contains(rcRes.RenderedMarkdown, "\u2014 Real case: Acme 2026-03-14") || strings.Contains(rcRes.RenderedMarkdown, "Guard invariant:") {
					t.Fatalf("expected Real case suffix without double-appending Guard invariant: %q", rcRes.RenderedMarkdown)
				}

				// Pipe inside --bar is escaped cleanly in the persisted row.
				if _, err := RecordFinding(ctx, sRepo, RecordOptions{
					FindingID: "F-3COL-PIPE",
					Status:    "Open",
					Bar:       "Bar #3 | Safety",
					Summary:   "Pipe safety",
					HomeDir:   home,
					Now:       &fixedNow,
				}); err != nil {
					t.Fatalf("3-col pipe in Bar #3: %v", err)
				}
				if !strings.Contains(readFileText(t, sPath), "Bar #3 \\| Safety") {
					t.Fatalf("expected escaped pipe in 3-col row:\n%s", readFileText(t, sPath))
				}

				// Round-trip through ListFindings and CheckFindingsHygiene.
				listed, err := ListFindings(ctx, sRepo, ListOptions{HomeDir: home})
				if err != nil {
					t.Fatalf("ListFindings round-trip: %v", err)
				}
				if len(listed.MissingRealCaseProvenance) != 0 {
					t.Fatalf("expected 0 missing provenance after 3-col round-trip, got %v", listed.MissingRealCaseProvenance)
				}
				hyg, err := CheckFindingsHygiene(ctx, sRepo, HygieneOptions{
					BaseRef: "main",
					HomeDir: home,
				})
				if err != nil || !hyg.OK {
					t.Fatalf("CheckFindingsHygiene round-trip failed: ok=%v err=%v detail=%q", hyg.OK, err, hyg.Check.Detail)
				}
			})
		}

		// When bar.real_cases_only = false, 3-col --bar "Bar #3" MUST NOT mutate Summary.
		off3Repo := newFindingsTestRepo(t, ctx, tmp, "rco_3col_off", installer.InitOptions{
			RealCasesOnly: &realCasesFalse,
			ScaffoldDocs:  false,
		})
		initGitRepo(t, off3Repo, "feat/off-3col")
		off3Path := filepath.Join(off3Repo, "docs", "findings.md")
		if err := os.MkdirAll(filepath.Dir(off3Path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(off3Path, []byte("# Findings\n\n## Kept Findings\n\n| ID | Status | Summary |\n| --- | --- | --- |\n| \u2014 | \u2014 | None yet |\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		offRes, err := RecordFinding(ctx, off3Repo, RecordOptions{
			FindingID: "F-OFF-BAR3",
			Status:    "Open",
			Bar:       "Bar #3",
			Summary:   "Unmutated summary",
			HomeDir:   home,
			Now:       &fixedNow,
		})
		if err != nil {
			t.Fatalf("off 3-col Bar #3: %v", err)
		}
		if strings.Contains(offRes.RenderedMarkdown, "Guard invariant:") {
			t.Fatalf("real_cases_only=false must not mutate Summary: %q", offRes.RenderedMarkdown)
		}
	})

	t.Run("R1_1_4ColPartialTables", func(t *testing.T) {
		// 1. | ID | Bar | Status | Summary | (missing Triage)
		barOnlyRepo := newFindingsTestRepo(t, ctx, tmp, "rco_4col_bar", installer.InitOptions{
			Timezone:      strPtr("UTC"),
			ClockFormat:   strPtr("24h"),
			RealCasesOnly: &realCasesTrue,
			ScaffoldDocs:  false,
		})
		initGitRepo(t, barOnlyRepo, "feat/4col-bar")
		barOnlyPath := filepath.Join(barOnlyRepo, "docs", "findings.md")
		if err := os.MkdirAll(filepath.Dir(barOnlyPath), 0o755); err != nil {
			t.Fatal(err)
		}
		barOnlyDoc := "# Findings\n\n## Kept Findings\n\n| ID | Bar | Status | Summary |\n| --- | --- | --- | --- |\n| \u2014 | \u2014 | \u2014 | None yet |\n"
		if err := os.WriteFile(barOnlyPath, []byte(barOnlyDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordFinding(ctx, barOnlyRepo, RecordOptions{
			FindingID: "F-4BAR-DROP",
			Triage:    "Dropped",
			Status:    "Open",
			Summary:   "No triage column",
			HomeDir:   home,
			Now:       &fixedNow,
		}); err == nil || !strings.Contains(err.Error(), "bar.real_cases_only is enabled") {
			t.Fatalf("expected 4-col Bar-only --triage Dropped --status Open to fail closed, got %v", err)
		}
		b4Res, err := RecordFinding(ctx, barOnlyRepo, RecordOptions{
			FindingID: "F-4BAR-OK",
			Bar:       "Bar #3",
			Status:    "Open",
			Summary:   "Persists in Bar col",
			HomeDir:   home,
			Now:       &fixedNow,
		})
		if err != nil {
			t.Fatalf("4-col Bar-only Bar #3 failed: %v", err)
		}
		if strings.Contains(b4Res.RenderedMarkdown, "Guard invariant:") {
			t.Fatalf("4-col Bar-only should persist Bar directly without summary append: %q", b4Res.RenderedMarkdown)
		}
		if listed, err := ListFindings(ctx, barOnlyRepo, ListOptions{HomeDir: home}); err != nil || len(listed.MissingRealCaseProvenance) != 0 {
			t.Fatalf("4-col Bar-only round-trip: err=%v missing=%v", err, listed.MissingRealCaseProvenance)
		}

		// 2. | ID | Triage | Status | Summary | (missing Bar)
		triageOnlyRepo := newFindingsTestRepo(t, ctx, tmp, "rco_4col_triage", installer.InitOptions{
			Timezone:      strPtr("UTC"),
			ClockFormat:   strPtr("24h"),
			RealCasesOnly: &realCasesTrue,
			ScaffoldDocs:  false,
		})
		initGitRepo(t, triageOnlyRepo, "feat/4col-triage")
		triageOnlyPath := filepath.Join(triageOnlyRepo, "docs", "findings.md")
		if err := os.MkdirAll(filepath.Dir(triageOnlyPath), 0o755); err != nil {
			t.Fatal(err)
		}
		triageOnlyDoc := "# Findings\n\n## Kept Findings\n\n| ID | Triage | Status | Summary |\n| --- | --- | --- | --- |\n| \u2014 | \u2014 | \u2014 | None yet |\n"
		if err := os.WriteFile(triageOnlyPath, []byte(triageOnlyDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := RecordFinding(ctx, triageOnlyRepo, RecordOptions{
			FindingID: "F-4TR-DROP",
			Triage:    "Dropped",
			Status:    "Open",
			Summary:   "Persists Dropped in Triage col",
			HomeDir:   home,
			Now:       &fixedNow,
		}); err != nil {
			t.Fatalf("4-col Triage-only --triage Dropped --status Open should pass: %v", err)
		}
		t4Res, err := RecordFinding(ctx, triageOnlyRepo, RecordOptions{
			FindingID: "F-4TR-BAR3",
			Bar:       "Bar #3",
			Status:    "Open",
			Summary:   "Persists guard in Summary",
			HomeDir:   home,
			Now:       &fixedNow,
		})
		if err != nil {
			t.Fatalf("4-col Triage-only Bar #3 failed: %v", err)
		}
		if !strings.Contains(t4Res.RenderedMarkdown, "\u2014 Guard invariant: Bar #3") {
			t.Fatalf("4-col Triage-only should append Guard invariant suffix: %q", t4Res.RenderedMarkdown)
		}
		if listed, err := ListFindings(ctx, triageOnlyRepo, ListOptions{HomeDir: home}); err != nil || len(listed.MissingRealCaseProvenance) != 0 {
			t.Fatalf("4-col Triage-only round-trip: err=%v missing=%v", err, listed.MissingRealCaseProvenance)
		}
	})

	t.Run("R1_1_2ColDegenerateTable", func(t *testing.T) {
		twoColRepo := newFindingsTestRepo(t, ctx, tmp, "rco_2col", installer.InitOptions{
			Timezone:      strPtr("UTC"),
			ClockFormat:   strPtr("24h"),
			RealCasesOnly: &realCasesTrue,
			ScaffoldDocs:  false,
		})
		initGitRepo(t, twoColRepo, "feat/2col")
		twoColPath := filepath.Join(twoColRepo, "docs", "findings.md")
		if err := os.MkdirAll(filepath.Dir(twoColPath), 0o755); err != nil {
			t.Fatal(err)
		}
		twoColDoc := "# Findings\n\n## Kept Findings\n\n| ID | Status |\n| --- | --- |\n| \u2014 | \u2014 |\n"
		if err := os.WriteFile(twoColPath, []byte(twoColDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			opts RecordOptions
		}{
			{"bar3", RecordOptions{FindingID: "F-2C-BAR3", Bar: "Bar #3", Status: "Open", Summary: "Unpersisted", HomeDir: home, Now: &fixedNow}},
			{"real_case", RecordOptions{FindingID: "F-2C-RC", Status: "Open", Summary: "Acme 2026-03-14 https://example.com/1", RealCase: "Acme 2026-03-14 https://example.com/1", HomeDir: home, Now: &fixedNow}},
			{"guard_inv", RecordOptions{FindingID: "F-2C-GI", Status: "Open", Summary: "Boundary", GuardInvariant: "docs/intent.md 1.28", HomeDir: home, Now: &fixedNow}},
		} {
			if _, err := RecordFinding(ctx, twoColRepo, tc.opts); err == nil || !strings.Contains(err.Error(), "bar.real_cases_only is enabled") {
				t.Fatalf("2-col %s should fail closed before write, got %v", tc.name, err)
			}
		}
		if got := readFileText(t, twoColPath); got != twoColDoc {
			t.Fatalf("rejected 2-col writes mutated ledger:\n%s", got)
		}
		// SEC-1 and --status Dropped still succeed on 2-col table because ID and Status are persisted.
		if _, err := RecordFinding(ctx, twoColRepo, RecordOptions{
			FindingID: "SEC-1",
			Status:    "Open",
			Summary:   "Security ID persisted",
			HomeDir:   home,
			Now:       &fixedNow,
		}); err != nil {
			t.Fatalf("2-col SEC-1 should pass: %v", err)
		}
		if _, err := RecordFinding(ctx, twoColRepo, RecordOptions{
			FindingID: "F-2C-DROP",
			Status:    "Dropped",
			Summary:   "Dropped status persisted",
			HomeDir:   home,
			Now:       &fixedNow,
		}); err != nil {
			t.Fatalf("2-col --status Dropped should pass: %v", err)
		}
	})
}

func TestFindingsHygieneRealCasesOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp, home := newTempHome(t)
	realCasesTrue := true
	repo := newFindingsTestRepo(t, ctx, tmp, "hyg_rco", installer.InitOptions{
		Timezone:      strPtr("UTC"),
		ClockFormat:   strPtr("24h"),
		RealCasesOnly: &realCasesTrue,
		ScaffoldDocs:  false,
	})
	initGitRepo(t, repo, "feat/hyg-rco")

	ledger := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (UTC) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `feat/hyg-rco` | Dec 30, 2026, 05:00 UTC | Active | Review |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `F-MISS` | Keep | Bug | Closed | Missing provenance active row |\n" +
		"| `F-VALID` | Keep | Bug | Open | Valid case \u2014 Real case: Acme 2026-03-14 https://example.com/1 |\n" +
		"| `F-GUARD` | Keep | Bug | Open | Boundary \u2014 Guard invariant: docs/intent.md 1.28 |\n" +
		"| `F-BAR3` | Keep | `Bar #3` | Open | Safety check |\n" +
		"| `SEC-9` | Keep | Security | Open | Security check |\n" +
		"| `F-DROP` | Dropped | Out-of-Bar | Dropped | Hypothetical \u2014 Dropped: not real (Dec 30, 2026, 05:00 UTC) |\n\n" +
		"## Completed Branches\n\n" +
		"| Branch | Started | Completed | Merge Commit | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `feat/old` | \u2014 | Dec 1, 2026, 00:00 UTC | `1111111` | Historical branch without provenance |\n"
	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(findingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(findingsPath, []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. ListFindings computes MissingRealCaseProvenance before StatusFilter.
	listRes, err := ListFindings(ctx, repo, ListOptions{
		StatusFilter: "open",
		HomeDir:      home,
	})
	if err != nil {
		t.Fatalf("ListFindings: %v", err)
	}
	wantMissing := []string{"F-MISS (missing date and source citation)"}
	if !reflect.DeepEqual(listRes.MissingRealCaseProvenance, wantMissing) {
		t.Fatalf("MissingRealCaseProvenance = %v, want %v", listRes.MissingRealCaseProvenance, wantMissing)
	}

	// 2. CheckFindingsHygiene honors workflow.findings_hygiene_mode (enforce / advisory / off).
	baseCfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode       string
		wantOK     bool
		wantStatus string
	}{
		{"enforce", false, checks.StatusFail},
		{"advisory", true, checks.StatusWarn},
		{"off", true, checks.StatusPass},
	} {
		cfgCopy := *baseCfg
		cfgCopy.Workflow.FindingsHygieneMode = tc.mode
		rep, err := CheckFindingsHygiene(ctx, repo, HygieneOptions{
			BaseRef: "main",
			Config:  &cfgCopy,
			HomeDir: home,
		})
		if err != nil {
			t.Fatalf("mode=%s CheckFindingsHygiene: %v", tc.mode, err)
		}
		if rep.OK != tc.wantOK || rep.Check.Status != tc.wantStatus {
			t.Fatalf("mode=%s got OK=%v status=%s detail=%q, want OK=%v status=%s", tc.mode, rep.OK, rep.Check.Status, rep.Check.Detail, tc.wantOK, tc.wantStatus)
		}
		if tc.mode != "off" && !strings.Contains(rep.Check.Detail, "F-MISS") {
			t.Fatalf("mode=%s detail missing F-MISS: %q", tc.mode, rep.Check.Detail)
		}
	}

	// 3. CompleteBranch blocks without --force and succeeds with --force.
	fixedNow := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:  strPtr("feat/hyg-rco"),
		Summary: "Done",
		HomeDir: home,
		Now:     &fixedNow,
	}); err == nil || !strings.Contains(err.Error(), "missing real_cases_only provenance") {
		t.Fatalf("expected CompleteBranch to fail closed without --force, got %v", err)
	}
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:  strPtr("feat/hyg-rco"),
		Summary: "Done",
		Force:   true,
		HomeDir: home,
		Now:     &fixedNow,
	}); err != nil {
		t.Fatalf("CompleteBranch --force failed: %v", err)
	}
}

func TestFindingsMutationsPreserveMalformedTableRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp, home := newTempHome(t)
	repo := newFindingsTestRepo(t, ctx, tmp, "malformed_preserve", installer.InitOptions{
		Timezone:     strPtr("UTC"),
		ClockFormat:  strPtr("24h"),
		ScaffoldDocs: false,
	})
	initGitRepo(t, repo, "feat/malformed")
	fixedNow := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	const (
		malOverviewTop   = "| broken overview unclosed row"
		malActiveBefore  = "| malformed before all rows"
		malActiveMiddle  = "| only | two | cols |"
		malActiveAfter   = "| malformed after all rows"
		malCompletedLine = "| broken completed unclosed row"
	)

	ledger := "# Findings & Sweep Log\n\n" +
		"## Current Branch Overview\n\n" +
		"| Branch | Started (UTC) | Status | Next Gate |\n" +
		"| --- | --- | --- | --- |\n" +
		malOverviewTop + "\n" +
		"| `feat/malformed` | Dec 30, 2026, 09:00 UTC | Active | Review |\n\n" +
		"## Active Branch Steps & Kept Findings\n\n" +
		"| ID | Triage | Bar | Status | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		malActiveBefore + "\n" +
		"| `F-1` | Keep | Bug | Open | First finding |\n" +
		malActiveMiddle + "\n" +
		"| `F-2` | Keep | Bug | Open | Second finding |\n" +
		malActiveAfter + "\n\n" +
		"## Completed Branches\n\n" +
		"| Branch | Started | Completed | Merge Commit | Summary |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		malCompletedLine + "\n" +
		"| `feat/old-1` | \u2014 | Dec 1, 2026, 00:00 UTC | `1111111` | Old branch one |\n" +
		"| `feat/old-2` | \u2014 | Dec 2, 2026, 00:00 UTC | `2222222` | Old branch two |\n"

	findingsPath := filepath.Join(repo, "docs", "findings.md")
	if err := os.MkdirAll(filepath.Dir(findingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(findingsPath, []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}

	assertPreserved := func(step string, linesToCheck []string) {
		t.Helper()
		raw, err := os.ReadFile(findingsPath)
		if err != nil {
			t.Fatalf("%s: read findings.md: %v", step, err)
		}
		text := string(raw)
		for _, want := range linesToCheck {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: malformed line %q was lost:\n%s", step, want, text)
			}
		}
	}

	allMalformed := []string{malOverviewTop, malActiveBefore, malActiveMiddle, malActiveAfter, malCompletedLine}

	// 1. RecordFinding (updates both overview and active tables).
	if _, err := RecordFinding(ctx, repo, RecordOptions{
		FindingID:    "F-3",
		Triage:       "Keep",
		Bar:          "Bug",
		Status:       "Open",
		Summary:      "Third finding",
		Branch:       strPtr("feat/malformed"),
		BranchStatus: "Fixing",
		HomeDir:      home,
		Now:          &fixedNow,
	}); err != nil {
		t.Fatalf("RecordFinding: %v", err)
	}
	assertPreserved("RecordFinding", allMalformed)

	// 2. DropFinding (updates existing row in place and appends a new dropped row).
	if _, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "F-1",
		Reason:    "out of scope",
		Branch:    strPtr("feat/malformed"),
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("DropFinding(in-place): %v", err)
	}
	assertPreserved("DropFinding(in-place)", allMalformed)

	if _, err := DropFinding(ctx, repo, DropOptions{
		FindingID: "F-NEW-DROP",
		Reason:    "hypothetical",
		Summary:   "Appended drop",
		Branch:    strPtr("feat/malformed"),
		HomeDir:   home,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("DropFinding(append): %v", err)
	}
	assertPreserved("DropFinding(append)", allMalformed)

	// 3. CompleteBranch with ClearActive=true (rebuilds active table with remapped raw lines and updates completed table).
	if _, err := CompleteBranch(ctx, repo, CompleteOptions{
		Branch:      strPtr("feat/malformed"),
		Summary:     "Completed branch",
		ClearActive: true,
		Force:       true,
		HomeDir:     home,
		Now:         &fixedNow,
	}); err != nil {
		t.Fatalf("CompleteBranch(--clear-active): %v", err)
	}
	assertPreserved("CompleteBranch(--clear-active)", allMalformed)

	// 4. ArchiveFindings (moves older completed rows to archive and rewrites source completed table).
	if _, err := ArchiveFindings(ctx, repo, ArchiveOptions{
		KeepRecent: 1,
		HomeDir:    home,
		Now:        &fixedNow,
	}); err != nil {
		t.Fatalf("ArchiveFindings: %v", err)
	}
	assertPreserved("ArchiveFindings", allMalformed)
}

func TestFindingsOperationsHonorEnvTildeRepoRoot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	envHome := filepath.Join(tmp, "findings-env-home-sentinel")
	if err := os.MkdirAll(envHome, 0o700); err != nil {
		t.Fatal(err)
	}
	repo := newFindingsTestRepo(t, ctx, envHome, "repo", installer.InitOptions{
		Profile: strPtr("standard"),
	})
	initGitRepo(t, repo, "feat/findings-env-tilde")
	env := map[string]string{
		"HOME":            envHome,
		"USERPROFILE":     envHome,
		"XDG_CONFIG_HOME": filepath.Join(envHome, ".config"),
		"APPDATA":         filepath.Join(envHome, ".config"),
		"LOCALAPPDATA":    filepath.Join(envHome, ".local"),
		"XDG_CACHE_HOME":  filepath.Join(envHome, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(envHome, ".local", "state"),
	}
	fixedNow := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	if _, err := RecordFinding(ctx, "~/repo", RecordOptions{
		FindingID: "F-ENV-1",
		Status:    "Open",
		Summary:   "Hermetic env tilde finding",
		Branch:    strPtr("feat/findings-env-tilde"),
		Env:       env,
		Now:       &fixedNow,
	}); err != nil {
		t.Fatalf("RecordFinding(~/repo) error: %v", err)
	}

	listRes, err := ListFindings(ctx, "~/repo", ListOptions{
		Env: env,
	})
	if err != nil {
		t.Fatalf("ListFindings(~/repo) error: %v", err)
	}
	if listRes.OpenCount == 0 {
		t.Fatalf("expected recorded finding under envHome repo, got %+v", listRes)
	}

	hygieneRes, err := CheckFindingsHygiene(ctx, "~/repo", HygieneOptions{
		Env: env,
	})
	if err != nil {
		t.Fatalf("CheckFindingsHygiene(~/repo) error: %v", err)
	}
	if hygieneRes == nil {
		t.Fatal("expected non-nil HygieneReport")
	}

	// Empty non-nil env fails closed instead of falling back to host HOME.
	if _, err := ListFindings(ctx, "~/repo", ListOptions{Env: map[string]string{}}); err == nil {
		t.Fatal("expected ListFindings to fail closed when explicit env omits HOME")
	}
}
