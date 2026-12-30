package findings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/nits"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const maxFindingsArchiveFiles = 512

// PreResolvedGit carries pre-resolved git metadata into CheckFindingsHygiene
// so callers that already inspected the repo can skip redundant git spawns.
type PreResolvedGit struct {
	GitToplevel       string
	RepoSubpath       string
	Branch            string
	TreeClean         bool
	ChangedPathsKnown bool
	ChangedPaths      []string // committed changed paths for diffBase..HEAD
	CaseInsensitive   bool
}

// HygieneOptions configures CheckFindingsHygiene.
type HygieneOptions struct {
	BaseRef              string
	DiffBase             string
	StagedOnly           bool
	CommitRef            string
	Branch               string
	RequireCompleted     bool
	RequireZeroOpen      bool
	RequireClearedActive bool
	HomeDir              string
	Config               *config.Config
	Env                  map[string]string
	Platform             string
	PreResolvedGit       *PreResolvedGit
}

// HygieneReport is the structured result returned by CheckFindingsHygiene.
type HygieneReport struct {
	OK                     bool                `json:"ok"`
	Mode                   string              `json:"mode"`
	Check                  checks.CheckResult  `json:"check"`
	NonConvergenceCheck    *checks.CheckResult `json:"non_convergence_check,omitempty"`
	List                   *FindingsListResult `json:"list,omitempty"`
	DeletedDroppedIDs      []string            `json:"deleted_dropped_ids"`
	MissingCompletionStamp bool                `json:"missing_completion_stamp"`
	UnclearedActiveCount   int                 `json:"uncleared_active_count"`
	UnclearedActiveIDs     []string            `json:"uncleared_active_ids"`
}

func redactCheckResult(c checks.CheckResult) checks.CheckResult {
	return checks.CheckResult{
		Name:   prescreens.RedactSecretsInText(c.Name),
		Status: prescreens.RedactSecretsInText(c.Status),
		Detail: prescreens.RedactSecretsInText(c.Detail),
	}
}

// RedactedCopy returns a deep, non-mutating copy of HygieneReport with
// guaranteed non-nil slices and defense-in-depth secret redaction.
func (r *HygieneReport) RedactedCopy() HygieneReport {
	if r == nil {
		return HygieneReport{
			DeletedDroppedIDs:  []string{},
			UnclearedActiveIDs: []string{},
		}
	}
	out := HygieneReport{
		OK:                     r.OK,
		Mode:                   prescreens.RedactSecretsInText(r.Mode),
		Check:                  redactCheckResult(r.Check),
		DeletedDroppedIDs:      prescreens.RedactStringSlice(r.DeletedDroppedIDs),
		MissingCompletionStamp: r.MissingCompletionStamp,
		UnclearedActiveCount:   r.UnclearedActiveCount,
		UnclearedActiveIDs:     prescreens.RedactStringSlice(r.UnclearedActiveIDs),
	}
	if r.NonConvergenceCheck != nil {
		nc := redactCheckResult(*r.NonConvergenceCheck)
		out.NonConvergenceCheck = &nc
	}
	if r.List != nil {
		lc := r.List.RedactedCopy()
		out.List = &lc
	}
	return out
}

// MarshalJSON guarantees non-nil slice serialization ([] instead of null),
// defense-in-depth secret redaction, and SetEscapeHTML(false).
func (r HygieneReport) MarshalJSON() ([]byte, error) {
	type alias HygieneReport
	return prescreens.MarshalJSONNoEscape(alias(r.RedactedCopy()))
}

func newSkippedHygieneReport(mode, detail string) *HygieneReport {
	return &HygieneReport{
		OK:   true,
		Mode: mode,
		Check: checks.CheckResult{
			Name:   "findings_hygiene",
			Status: checks.StatusPass,
			Detail: detail,
		},
		DeletedDroppedIDs:  []string{},
		UnclearedActiveIDs: []string{},
	}
}

// CheckFindingsHygiene evaluates GATE-01 (findings ledger structural integrity,
// dropped-row retention, branch scoping, and optional completion/zero-open gates)
// and GATE-17 (2+ consecutive round same-file non-convergence warning).
func CheckFindingsHygiene(ctx context.Context, repoRoot string, opts HygieneOptions) (*HygieneReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	root, err := nits.ResolveExistingRepoRoot(repoRoot)
	if err != nil {
		return nil, err
	}

	cfg := opts.Config
	if cfg == nil {
		resolved, loadErr := config.ResolveWithSources(ctx, root, config.LoadOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		})
		if loadErr != nil {
			return nil, loadErr
		}
		cfg = resolved.Config
	}

	if cfg.Mode == config.ModeExcluded {
		return newSkippedHygieneReport(config.ModeExcluded, "excluded by user config"), nil
	}
	hygieneMode := cfg.EffectiveFindingsHygieneMode()
	nonConvMode := cfg.EffectiveNonConvergenceMode()
	hygieneSkipDetail := "skipped by workflow.findings_hygiene_mode = off"
	if strings.EqualFold(strings.TrimSpace(cfg.Profile), "light") {
		hygieneSkipDetail = "skipped by workflow.findings_hygiene_mode = off (light profile default)"
	}
	if hygieneMode == "off" && nonConvMode == "off" {
		return newSkippedHygieneReport(cfg.Mode, hygieneSkipDetail), nil
	}
	if cfg.Mode == config.ModeProject && strings.TrimSpace(cfg.Docs.Findings) == "" {
		return newSkippedHygieneReport(cfg.Mode, "findings disabled"), nil
	}
	if cfg.Mode == config.ModeGlobal && cfg.Projectless.StateMode != "external" {
		return newSkippedHygieneReport(cfg.Mode, "global chat mode"), nil
	}

	commitRef := strings.TrimSpace(opts.CommitRef)
	if opts.StagedOnly && commitRef != "" {
		return nil, newFindingsError("cannot combine StagedOnly and CommitRef in CheckFindingsHygiene")
	}
	if commitRef != "" {
		if err := validateCompareGitRef(commitRef, "commit ref"); err != nil {
			return nil, err
		}
	}

	listOpts := ListOptions{
		StatusFilter: "all",
		HomeDir:      opts.HomeDir,
		Env:          opts.Env,
		Platform:     opts.Platform,
	}
	if trimmedBranch := strings.TrimSpace(opts.Branch); trimmedBranch != "" {
		if strings.EqualFold(trimmedBranch, "HEAD") {
			empty := ""
			listOpts.Branch = &empty
		} else {
			listOpts.Branch = &trimmedBranch
		}
	} else if opts.PreResolvedGit != nil && strings.TrimSpace(opts.PreResolvedGit.Branch) != "" {
		preBranch := strings.TrimSpace(opts.PreResolvedGit.Branch)
		if strings.EqualFold(preBranch, "HEAD") {
			empty := ""
			listOpts.Branch = &empty
		} else {
			listOpts.Branch = &preBranch
		}
	}

	var loaded *loadedFindingsList
	if commitRef != "" && cfg.Mode == config.ModeProject {
		loaded, err = loadCommitProjectFindings(ctx, root, cfg, commitRef, listOpts)
	} else {
		loaded, err = listFindingsResolved(ctx, root, cfg, listOpts)
	}
	if err != nil {
		return nil, err
	}
	list := loaded.result
	if hygieneMode == "off" {
		nonConvCheck := buildNonConvergenceCheckWithConfig(list, cfg)
		rep := newSkippedHygieneReport(cfg.Mode, hygieneSkipDetail)
		rep.NonConvergenceCheck = &nonConvCheck
		rep.List = list
		return rep, nil
	}
	targetBranch := list.Branch

	deletedDroppedIDs, _, err := findDeletedCommittedDroppedIDsInternal(ctx, root, cfg, opts, loaded)
	if err != nil {
		return nil, err
	}

	detachedHead := targetBranch == "" || strings.EqualFold(targetBranch, "HEAD")
	hasCompletionStamp := false
	if list.Exists && !detachedHead && (opts.RequireCompleted || list.StorageMode == "single_file") {
		hasCompletionStamp = hasBranchCompletionStampFromParsed(loaded.lines, loaded.fenced, loaded.sections, list.StorageMode, targetBranch)
	}
	branchCompleted := list.Exists && list.StorageMode == "single_file" && !detachedHead && hasCompletionStamp
	missingCompletion := opts.RequireCompleted && list.Exists && (detachedHead || !hasCompletionStamp)

	unclearedCap := list.TotalCount - list.DroppedCount
	if unclearedCap < 0 {
		unclearedCap = 0
	}
	unclearedActiveIDs := make([]string, 0, unclearedCap)
	if list.Exists && list.StorageMode == "single_file" {
		for _, item := range list.Items {
			if item.Category != "dropped" {
				unclearedActiveIDs = append(unclearedActiveIDs, item.ID)
			}
		}
	}

	hygieneCheck, ok := buildFindingsHygieneCheck(list, opts, targetBranch, deletedDroppedIDs, missingCompletion, branchCompleted)
	if hygieneMode == "advisory" && !ok {
		hygieneCheck.Status = checks.StatusWarn
		hygieneCheck.Detail += " (advisory under workflow.findings_hygiene_mode = advisory)"
		ok = true
	}
	nonConvCheck := buildNonConvergenceCheckWithConfig(list, cfg)

	return &HygieneReport{
		OK:                     ok,
		Mode:                   cfg.Mode,
		Check:                  hygieneCheck,
		NonConvergenceCheck:    &nonConvCheck,
		List:                   list,
		DeletedDroppedIDs:      deletedDroppedIDs,
		MissingCompletionStamp: missingCompletion,
		UnclearedActiveCount:   len(unclearedActiveIDs),
		UnclearedActiveIDs:     unclearedActiveIDs,
	}, nil
}

func buildFindingsHygieneCheck(
	list *FindingsListResult,
	opts HygieneOptions,
	targetBranch string,
	deletedDroppedIDs []string,
	missingCompletion bool,
	branchCompleted bool,
) (checks.CheckResult, bool) {
	var failReasons []string
	if opts.RequireZeroOpen && list.OpenCount > 0 {
		failReasons = append(failReasons, fmt.Sprintf("%d open finding(s)", list.OpenCount))
	}
	if len(list.MissingDropReasons) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("dropped findings missing reason: %s", strings.Join(list.MissingDropReasons, ", ")))
	}
	if len(list.MissingRealCaseProvenance) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("active findings missing real_cases_only provenance: %s", strings.Join(list.MissingRealCaseProvenance, ", ")))
	}
	if len(list.DuplicateIDs) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("duplicate finding ID(s): %s", strings.Join(list.DuplicateIDs, ", ")))
	}
	if len(list.UnknownStatuses) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("unrecognized finding status(es): %s", strings.Join(list.UnknownStatuses, ", ")))
	}
	if len(list.MalformedRows) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("malformed findings table row(s): %s", strings.Join(list.MalformedRows, "; ")))
	}
	if len(list.MixedActiveBranches) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("mixed active branch(es) in Current Branch table: %s", strings.Join(list.MixedActiveBranches, ", ")))
	}
	if len(deletedDroppedIDs) > 0 {
		failReasons = append(failReasons, fmt.Sprintf("deleted committed Dropped finding(s): %s", strings.Join(deletedDroppedIDs, ", ")))
	}
	if missingCompletion {
		if targetBranch == "" || strings.EqualFold(targetBranch, "HEAD") {
			failReasons = append(failReasons, "cannot verify completion stamp: unable to determine target branch (detached HEAD)")
		} else {
			failReasons = append(failReasons, fmt.Sprintf("missing completion stamp for branch %s", targetBranch))
		}
	}
	if list.Exists && list.StorageMode == "single_file" && (opts.RequireClearedActive || branchCompleted) {
		if opts.RequireZeroOpen {
			if remaining := list.ClosedCount + list.OpenFollowupCount; remaining > 0 {
				failReasons = append(failReasons, fmt.Sprintf(
					"%d uncleared active finding row(s) in single-file ledger (closed=%d, followup=%d); run 'maldrek findings complete --summary \"...\"' to clear active rows while preserving Dropped rows",
					remaining, list.ClosedCount, list.OpenFollowupCount,
				))
			}
		} else {
			if unclearedCount := list.OpenCount + list.ClosedCount + list.OpenFollowupCount; unclearedCount > 0 {
				failReasons = append(failReasons, fmt.Sprintf(
					"%d uncleared active finding row(s) in completed single-file ledger (open=%d, closed=%d, followup=%d); run 'maldrek findings complete --summary \"...\"' to clear active rows while preserving Dropped rows",
					unclearedCount, list.OpenCount, list.ClosedCount, list.OpenFollowupCount,
				))
			}
		}
	}

	if len(failReasons) > 0 {
		return checks.CheckResult{
			Name:   "findings_hygiene",
			Status: checks.StatusFail,
			Detail: strings.Join(failReasons, "; "),
		}, false
	}

	if list.FollowupCheckinRequired {
		return checks.CheckResult{
			Name:   "findings_hygiene",
			Status: checks.StatusWarn,
			Detail: fmt.Sprintf(
				"open_followup_count=%d exceeds max_followups_before_checkin=%d (owner check-in required)",
				list.OpenFollowupCount,
				list.MaxFollowupsBeforeCheckin,
			),
		}, true
	}

	if !list.Exists {
		return checks.CheckResult{
			Name:   "findings_hygiene",
			Status: checks.StatusPass,
			Detail: "findings ledger not yet created",
		}, true
	}

	return checks.CheckResult{
		Name:   "findings_hygiene",
		Status: checks.StatusPass,
		Detail: fmt.Sprintf(
			"findings ledger clean (total=%d open=%d closed=%d dropped=%d followup=%d)",
			list.TotalCount, list.OpenCount, list.ClosedCount, list.DroppedCount, list.OpenFollowupCount,
		),
	}, true
}

func buildNonConvergenceCheckWithConfig(list *FindingsListResult, cfg *config.Config) checks.CheckResult {
	if cfg.EffectiveNonConvergenceMode() == "off" {
		return checks.CheckResult{
			Name:   "non_convergence",
			Status: checks.StatusPass,
			Detail: "skipped by workflow.non_convergence_mode = off",
		}
	}
	if !list.NonConvergenceWarning || len(list.NonConvergenceWarnings) == 0 {
		return checks.CheckResult{
			Name:   "non_convergence",
			Status: checks.StatusPass,
			Detail: "no 2-round same-file non-convergence detected",
		}
	}
	parts := make([]string, 0, len(list.NonConvergenceWarnings))
	for _, w := range list.NonConvergenceWarnings {
		if len(w.Rounds) > 0 {
			parts = append(parts, fmt.Sprintf("%s (R%d-R%d)", w.File, w.Rounds[0], w.Rounds[len(w.Rounds)-1]))
		} else {
			parts = append(parts, w.File)
		}
	}
	return checks.CheckResult{
		Name:   "non_convergence",
		Status: checks.StatusWarn,
		Detail: fmt.Sprintf("2+ consecutive rounds on same file: %s — pause for owner design check-in", strings.Join(parts, ", ")),
	}
}

func hasCompletedBranchesRow(lines []string, fenced []bool, sections []mdSection, targetBranch string) bool {
	compSec := findSectionByKeywords(sections, []string{"completed branches"})
	if compSec == nil {
		return false
	}
	table := findTableInRangeWithMask(lines, fenced, compSec.startIdx+1, compSec.endIdx)
	if table == nil {
		return false
	}
	bCol := colIndex(table.headerCells, []string{"branch"})
	if bCol < 0 {
		return false
	}
	for _, row := range table.rows {
		if !isPlaceholderRow(row) && normalizeIDCell(row[bCol]) == targetBranch {
			return true
		}
	}
	return false
}

func hasPerBranchCompletedRow(lines []string, fenced []bool, sections []mdSection, targetBranch string) bool {
	table := findActiveBranchTableWithMask(lines, fenced, sections, "per_branch_dir")
	if table == nil {
		return false
	}
	bCol := colIndex(table.headerCells, []string{"branch"})
	sCol := colIndex(table.headerCells, []string{"status"})
	if bCol < 0 || sCol < 0 {
		return false
	}
	for _, row := range table.rows {
		if isPlaceholderRow(row) || normalizeIDCell(row[bCol]) != targetBranch {
			continue
		}
		if hasStatusPrefix(normalizeTokenForMatch(cleanFindingCell(row[sCol])), "completed") {
			return true
		}
	}
	return false
}

func hasBranchCompletionStampFromParsed(lines []string, fenced []bool, sections []mdSection, storageMode, targetBranch string) bool {
	if hasCompletedBranchesRow(lines, fenced, sections, targetBranch) {
		return true
	}
	return storageMode == "per_branch_dir" && hasPerBranchCompletedRow(lines, fenced, sections, targetBranch)
}

func validateCompareGitRef(ref, label string) error {
	if err := gitutil.ValidateGitRef(ref); err != nil {
		return newFindingsError("invalid %s %q: %v", label, prescreens.RedactSecretsInText(ref), err)
	}
	if strings.Contains(ref, ":") {
		return newFindingsError("invalid %s %q: must not contain ':'", label, prescreens.RedactSecretsInText(ref))
	}
	return nil
}

func resolveFindingsGitSubpath(ctx context.Context, root string) string {
	resolvedRoot := filepath.Clean(root)
	if abs, err := filepath.Abs(root); err == nil {
		resolvedRoot = filepath.Clean(abs)
	}
	if eval, err := filepath.EvalSymlinks(resolvedRoot); err == nil && eval != "" {
		resolvedRoot = filepath.Clean(eval)
	}
	top, err := gitutil.RepoRoot(ctx, resolvedRoot)
	if err != nil {
		return ""
	}
	_, subpath := gitutil.ResolveRepoSubpath(top, resolvedRoot)
	return subpath
}

func gitShowBounded(ctx context.Context, repoRoot, repoSubpath, ref, relPosix string) (string, bool, error) {
	cleanRel := strings.Trim(path.Clean(strings.ReplaceAll(relPosix, "\\", "/")), "/")
	if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
		return "", false, nil
	}
	gitPath := cleanRel
	if repoSubpath != "" {
		gitPath = path.Join(repoSubpath, cleanRel)
	}
	res, err := gitutil.RunGitWithLimits(ctx, repoRoot, MaxFindingsFileBytes, gitutil.DefaultMaxStderrBytes, "cat-file", "blob", ref+":"+gitPath)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", false, ctxErr
	}
	if err != nil {
		if errors.Is(err, gitutil.ErrOutputTooLarge) {
			return "", false, wrapFindingsError(
				err,
				"committed findings file %s exceeds maximum size of %d bytes",
				prescreens.RedactSecretsInText(cleanRel),
				MaxFindingsFileBytes,
			)
		}
		// Non-zero exit from git cat-file blob means the path does not exist as a blob in ref.
		return "", false, nil
	}
	if !utf8.ValidString(res.Stdout) {
		return "", false, wrapFindingsError(
			fsutil.ErrInvalidUTF8,
			"committed findings file is not valid UTF-8: %s",
			prescreens.RedactSecretsInText(cleanRel),
		)
	}
	return res.Stdout, true, nil
}

func loadCommitProjectFindings(
	ctx context.Context,
	root string,
	cfg *config.Config,
	commitRef string,
	opts ListOptions,
) (*loadedFindingsList, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normFilter, err := normalizeListStatusFilter(opts.StatusFilter)
	if err != nil {
		return nil, err
	}
	maxFollowups := cfg.Hygiene.MaxFollowupsBeforeCheckin

	var rawBranch string
	if opts.Branch == nil {
		rawBranch = detectGitBranch(ctx, root)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	} else {
		rawBranch = *opts.Branch
	}
	effectiveBranch, err := sanitizeFindingsInput(rawBranch, "branch", false)
	if err != nil {
		return nil, err
	}

	relFindings, err := config.ValidateRelPath(cfg.Docs.Findings, "docs.findings", false)
	if err != nil {
		return nil, err
	}

	storageMode := "per_branch_dir"
	fileLabel := relFindings
	if strings.HasSuffix(strings.ToLower(relFindings), ".md") {
		storageMode = "single_file"
	} else {
		if effectiveBranch == "" || strings.EqualFold(effectiveBranch, "HEAD") {
			return nil, newFindingsError(
				"unable to determine active branch for per-branch findings directory; pass --branch explicitly",
			)
		}
		slug, slugErr := SlugifyBranchName(effectiveBranch)
		if slugErr != nil {
			return nil, slugErr
		}
		if strings.EqualFold(slug+".md", "readme.md") {
			return nil, newFindingsError("refusing to target README.md as a branch findings file")
		}
		fileLabel = path.Join(relFindings, slug+".md")
	}

	repoSubpath := resolveFindingsGitSubpath(ctx, root)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	blobText, exists, err := gitShowBounded(ctx, root, repoSubpath, commitRef, fileLabel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return &loadedFindingsList{
			result: newEmptyListResult(
				config.ModeProject, "", storageMode, fileLabel, effectiveBranch, normFilter, maxFollowups,
			),
			relFindingsPath: relFindings,
		}, nil
	}

	res, lines, fenced, sections := buildFindingsListResultWithParsed(
		blobText, config.ModeProject, "", storageMode, fileLabel, effectiveBranch, normFilter, maxFollowups, cfg.Mode == config.ModeProject && cfg.Bar.RealCasesOnly,
	)
	return &loadedFindingsList{
		result:          res,
		lines:           lines,
		fenced:          fenced,
		sections:        sections,
		relFindingsPath: relFindings,
	}, nil
}

func findDeletedCommittedDroppedIDsInternal(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	opts HygieneOptions,
	loaded *loadedFindingsList,
) ([]string, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if cfg.Mode != config.ModeProject || loaded == nil || loaded.result == nil {
		return []string{}, 0, nil
	}

	diffBase := strings.TrimSpace(opts.DiffBase)
	baseRef := strings.TrimSpace(opts.BaseRef)
	if diffBase != "" {
		if err := validateCompareGitRef(diffBase, "diff base"); err != nil {
			return nil, 0, err
		}
	} else {
		if baseRef == "" {
			baseRef = strings.TrimSpace(cfg.Git.DefaultBranch)
		}
		if baseRef == "" {
			return []string{}, 0, nil
		}
		if err := validateCompareGitRef(baseRef, "base ref"); err != nil {
			return nil, 0, err
		}
	}

	ledgerRelPosix := loaded.result.File
	if ledgerRelPosix == "" {
		ledgerRelPosix = loaded.relFindingsPath
	}
	if ledgerRelPosix == "" {
		return []string{}, 0, nil
	}

	if opts.PreResolvedGit == nil &&
		os.Getenv("GIT_DIR") == "" &&
		os.Getenv("GIT_WORK_TREE") == "" &&
		os.Getenv("GIT_CEILING_DIRECTORIES") == "" &&
		gitutil.FindGitRootPureFS(repoRoot) == "" {
		return []string{}, 0, nil
	}
	if opts.PreResolvedGit != nil &&
		opts.PreResolvedGit.TreeClean &&
		opts.PreResolvedGit.ChangedPathsKnown &&
		strings.TrimSpace(opts.CommitRef) == "" &&
		!changedPathsContainLedger(opts.PreResolvedGit.ChangedPaths, opts.PreResolvedGit.RepoSubpath, ledgerRelPosix, opts.PreResolvedGit.CaseInsensitive) {
		return []string{}, 0, nil
	}

	compareRef := diffBase
	if compareRef == "" {
		targetRef := "HEAD"
		if trimmedCommit := strings.TrimSpace(opts.CommitRef); trimmedCommit != "" {
			targetRef = trimmedCommit
		}
		mbRes, mbErr := gitutil.RunGit(ctx, repoRoot, "merge-base", baseRef, targetRef)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		if mbErr == nil {
			if mb := strings.TrimSpace(mbRes.Stdout); mb != "" && validateCompareGitRef(mb, "merge-base") == nil {
				compareRef = mb
			}
		}
		if compareRef == "" {
			compareRef = baseRef
		}
	}

	var repoSubpath string
	if opts.PreResolvedGit != nil && opts.PreResolvedGit.GitToplevel != "" {
		repoSubpath = opts.PreResolvedGit.RepoSubpath
	} else {
		repoSubpath = resolveFindingsGitSubpath(ctx, repoRoot)
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	baseText, exists, err := gitShowBounded(ctx, repoRoot, repoSubpath, compareRef, ledgerRelPosix)
	if err != nil {
		return nil, 0, err
	}
	if !exists {
		return []string{}, 0, nil
	}

	baseParsed := parseActiveFindingsLines(mdutil.SplitLFLines(baseText))
	var baseDropped []string
	baseSeen := make(map[string]bool)
	for _, item := range baseParsed.items {
		if item.Category != "dropped" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(item.ID))
		if key != "" && !baseSeen[key] {
			baseSeen[key] = true
			baseDropped = append(baseDropped, item.ID)
		}
	}
	if len(baseDropped) == 0 {
		return []string{}, 0, nil
	}

	surviving := make(map[string]bool, len(loaded.result.Items))
	if loaded.result.Exists {
		for _, item := range loaded.result.Items {
			key := strings.ToLower(strings.TrimSpace(item.ID))
			if key != "" {
				surviving[key] = true
			}
		}
	}

	missingKeys := make(map[string]bool)
	for _, id := range baseDropped {
		key := strings.ToLower(strings.TrimSpace(id))
		if key != "" && !surviving[key] {
			missingKeys[key] = true
		}
	}
	if len(missingKeys) == 0 {
		return []string{}, 0, nil
	}

	var archiveFilesRead int
	if trimmedCommit := strings.TrimSpace(opts.CommitRef); trimmedCommit != "" {
		archiveFilesRead, err = resolveMissingIDsFromCommitArchives(ctx, repoRoot, repoSubpath, trimmedCommit, ledgerRelPosix, loaded, missingKeys)
		if err != nil {
			return nil, 0, err
		}
	} else {
		archiveFilesRead = resolveMissingIDsFromArchives(repoRoot, loaded, missingKeys)
	}

	deleted := make([]string, 0, len(missingKeys))
	for _, id := range baseDropped {
		key := strings.ToLower(strings.TrimSpace(id))
		if missingKeys[key] {
			deleted = append(deleted, id)
		}
	}
	return deleted, archiveFilesRead, nil
}

func changedPathsContainLedger(changedPaths []string, repoSubpath, ledgerRelPosix string, caseInsensitive bool) bool {
	norm := func(p string) string {
		clean := strings.Trim(path.Clean(strings.ReplaceAll(p, "\\", "/")), "/")
		if caseInsensitive {
			clean = strings.ToLower(clean)
		}
		return clean
	}
	targetRel := norm(ledgerRelPosix)
	targetWithSub := ""
	if strings.TrimSpace(repoSubpath) != "" {
		targetWithSub = norm(path.Join(repoSubpath, ledgerRelPosix))
	}
	for _, cp := range changedPaths {
		ncp := norm(cp)
		if ncp == targetRel || (targetWithSub != "" && ncp == targetWithSub) {
			return true
		}
	}
	return false
}

func resolveMissingFindingIDsFromMarkdown(text string, missing map[string]bool) {
	doc := mdutil.ParseGFM(text, mdutil.ParseOptions{})
	lines := doc.Lines
	fenced := doc.FencedCodeLineMask()
	for _, table := range findFindingsTablesInRangeWithMask(lines, fenced, 0, len(lines)) {
		items, _ := parseTableItemsWithDiagnostics(table, false)
		for _, item := range items {
			key := strings.ToLower(strings.TrimSpace(item.ID))
			if key != "" {
				delete(missing, key)
				if len(missing) == 0 {
					return
				}
			}
		}
	}
}

func resolveMissingIDsFromCommitArchives(
	ctx context.Context,
	repoRoot, repoSubpath, commitRef, ledgerRelPosix string,
	loaded *loadedFindingsList,
	missing map[string]bool,
) (int, error) {
	if loaded == nil || len(missing) == 0 {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	var singleArchivePosix string
	var archiveDirPosix string
	if loaded.result != nil && loaded.result.StorageMode == "per_branch_dir" {
		dirBase := loaded.relFindingsPath
		if dirBase == "" {
			dirBase = path.Dir(ledgerRelPosix)
		}
		archiveDirPosix = path.Join(dirBase, "archive")
	} else {
		parentRel := path.Dir(ledgerRelPosix)
		if parentRel == "." || parentRel == "" {
			singleArchivePosix = "findings-archive.md"
			archiveDirPosix = "findings/archive"
		} else {
			singleArchivePosix = path.Join(parentRel, "findings-archive.md")
			archiveDirPosix = path.Join(parentRel, "findings", "archive")
		}
	}

	filesRead := 0
	if singleArchivePosix != "" {
		text, exists, err := gitShowBounded(ctx, repoRoot, repoSubpath, commitRef, singleArchivePosix)
		if err != nil {
			return filesRead, err
		}
		if exists {
			filesRead++
			resolveMissingFindingIDsFromMarkdown(text, missing)
			if len(missing) == 0 {
				return filesRead, nil
			}
		}
	}

	if archiveDirPosix != "" {
		gitArchiveDir := archiveDirPosix
		if repoSubpath != "" {
			gitArchiveDir = path.Join(repoSubpath, archiveDirPosix)
		}
		lsRes, lsErr := gitutil.RunGit(ctx, repoRoot, "ls-tree", "--name-only", commitRef+":"+gitArchiveDir)
		if lsErr == nil {
			for _, name := range strings.Split(lsRes.Stdout, "\n") {
				if len(missing) == 0 || filesRead >= maxFindingsArchiveFiles {
					break
				}
				name = strings.TrimSpace(name)
				if name == "" || !strings.HasSuffix(strings.ToLower(name), ".md") {
					continue
				}
				text, exists, err := gitShowBounded(ctx, repoRoot, repoSubpath, commitRef, path.Join(archiveDirPosix, name))
				if err != nil {
					return filesRead, err
				}
				if exists {
					filesRead++
					resolveMissingFindingIDsFromMarkdown(text, missing)
				}
			}
		}
	}
	return filesRead, nil
}

func resolveMissingIDsFromArchives(repoRoot string, loaded *loadedFindingsList, missing map[string]bool) int {
	if loaded == nil || loaded.absFindingsPath == "" || len(missing) == 0 {
		return 0
	}

	var singleArchivePath string
	var archiveDirs []string
	if loaded.result != nil && loaded.result.StorageMode == "per_branch_dir" {
		archiveDirs = append(archiveDirs, filepath.Join(loaded.absFindingsPath, "archive"))
	} else {
		parent := filepath.Dir(loaded.absFindingsPath)
		singleArchivePath = filepath.Join(parent, "findings-archive.md")
		archiveDirs = append(archiveDirs, filepath.Join(parent, "findings", "archive"))
	}

	filesRead := 0
	if singleArchivePath != "" {
		if resolveArchiveSingleFileMissingIDs(repoRoot, singleArchivePath, missing) {
			filesRead++
		}
		if len(missing) == 0 {
			return filesRead
		}
	}
	for _, dir := range archiveDirs {
		filesRead += resolveArchiveDirMissingIDs(repoRoot, dir, missing)
		if len(missing) == 0 {
			return filesRead
		}
	}
	return filesRead
}

func resolveArchiveSingleFileMissingIDs(repoRoot, archivePath string, missing map[string]bool) bool {
	contained, err := fsutil.EnsureContained(repoRoot, archivePath)
	if err != nil {
		return false
	}
	info, err := os.Stat(contained)
	if err != nil || info.IsDir() {
		return false
	}
	text, err := fsutil.ReadRegularUTF8Bounded(contained, MaxFindingsFileBytes)
	if err != nil {
		return false
	}
	resolveMissingFindingIDsFromMarkdown(text, missing)
	return true
}

func resolveArchiveDirMissingIDs(repoRoot, archiveDir string, missing map[string]bool) int {
	contained, err := fsutil.EnsureContained(repoRoot, archiveDir)
	if err != nil {
		return 0
	}
	info, err := os.Stat(contained)
	if err != nil || !info.IsDir() {
		return 0
	}
	entries, err := os.ReadDir(contained)
	if err != nil {
		return 0
	}
	readCount := 0
	for _, entry := range entries {
		if len(missing) == 0 || readCount >= maxFindingsArchiveFiles {
			break
		}
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		text, readErr := fsutil.ReadRegularUTF8Bounded(filepath.Join(contained, name), MaxFindingsFileBytes)
		if readErr != nil {
			continue
		}
		readCount++
		resolveMissingFindingIDsFromMarkdown(text, missing)
	}
	return readCount
}
