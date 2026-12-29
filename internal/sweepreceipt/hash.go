package sweepreceipt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/checkbar"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const emptyGitTreeOID = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

type diffRawEntry struct {
	path   string
	status string
	mode   string
	oid    string
}

// ComputeStagedNonExemptTreeHash computes a deterministic 64-hex SHA-256 digest
// of all non-exempt staged changes (`git diff --cached --raw --no-abbrev --no-renames -z`)
// relative to HEAD (or git's empty tree OID when HEAD is unborn), filtering out
// cfg.Bar.ExemptReviewFiles and respecting monorepo repoSubpath.
func ComputeStagedNonExemptTreeHash(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
) (treeHash string, zeroChangeExit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", false, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	expandedRepo, err := config.ExpandUser(repoRoot)
	if err != nil {
		return "", false, wrapReceiptError(err, "unable to expand repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	absRepo, err := filepath.Abs(expandedRepo)
	if err != nil {
		return "", false, wrapReceiptError(err, "unable to resolve repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	resolvedRepo := absRepo
	if realRepo, rerr := filepath.EvalSymlinks(absRepo); rerr == nil {
		resolvedRepo = realRepo
	}

	gitToplevel, err := gitutil.RepoRoot(ctx, resolvedRepo)
	if err != nil {
		return "", false, err
	}
	_, repoSubpath := gitutil.ResolveRepoSubpath(gitToplevel, resolvedRepo)
	if cfg != nil && cfg.Mode == config.ModeGlobal {
		repoSubpath = ""
	}
	caseInsensitive := false
	if repoSubpath != "" {
		caseInsensitive = checkbar.IsGitIgnorecase(ctx, gitToplevel)
	}

	return computeStagedNonExemptTreeHashFromGit(ctx, gitToplevel, repoSubpath, "", caseInsensitive, cfg)
}

func computeStagedNonExemptTreeHashFromGit(
	ctx context.Context,
	gitToplevel, repoSubpath, knownHeadSHA string,
	caseInsensitive bool,
	cfg *config.Config,
) (treeHash string, zeroChangeExit bool, err error) {
	baseTarget := "HEAD"
	if !oidHexRE.MatchString(strings.TrimSpace(knownHeadSHA)) {
		headRes, headErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if headErr != nil || !oidHexRE.MatchString(strings.TrimSpace(headRes.Stdout)) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", false, ctxErr
			}
			if headRes.ExitCode < 0 || errors.Is(headErr, exec.ErrNotFound) || errors.Is(headErr, gitutil.ErrOutputTooLarge) {
				return "", false, wrapReceiptError(
					headErr,
					"unable to probe HEAD commit: %s",
					gitutil.FormatGitErrDetail(headErr, headRes.Stderr),
				)
			}
			baseTarget = emptyGitTreeOID
		}
	}

	diffArgs := []string{
		"-c", "core.quotepath=false",
		"diff",
		"--cached",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		"--raw",
		"--no-abbrev",
		"--no-renames",
		"-z",
		baseTarget,
	}
	if repoSubpath != "" {
		if caseInsensitive {
			diffArgs = append(diffArgs, "--", ":(icase,literal)"+repoSubpath)
		} else {
			diffArgs = append(diffArgs, "--", ":(literal)"+repoSubpath)
		}
	}
	diffRes, diffErr := gitutil.RunGit(ctx, gitToplevel, diffArgs...)
	if diffErr != nil {
		return "", false, wrapReceiptError(
			diffErr,
			"unable to list staged files against %q: %s",
			prescreens.RedactSecretsInText(baseTarget),
			gitutil.FormatGitErrDetail(diffErr, diffRes.Stderr),
		)
	}

	hash, zero := hashNonExemptDiffRaw(diffRes.Stdout, repoSubpath, caseInsensitive, cfg)
	return hash, zero, nil
}

// ComputeNonExemptTreeHash computes a deterministic 64-hex SHA-256 digest of
// all non-exempt changed files between merge-base(baseRef, headSHA) (falling
// back to baseSHA when histories have no common ancestor) and headSHA using a
// single `git diff --raw --no-abbrev --no-renames -z` invocation. Exempt files
// matching cfg.Bar.ExemptReviewFiles are excluded while preserving POSIX
// literal backslashes and never exempting .maldrek.toml or
// .maldrek.local.toml.
//
// When zero non-exempt files changed, returns the canonical empty SHA-256
// digest and zeroChangeExit=true.
func ComputeNonExemptTreeHash(
	ctx context.Context,
	repoRoot, baseRef, headSHA string,
	cfg *config.Config,
) (treeHash string, zeroChangeExit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", false, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	_, _, hash, zero, err := computeLiveGitHash(ctx, repoRoot, baseRef, headSHA, cfg)
	if err != nil {
		return "", false, err
	}
	return hash, zero, nil
}

// ComputeNonExemptTreeHashWithGit computes the deterministic non-exempt tree
// hash using caller-supplied PreResolvedGit metadata to avoid redundant git
// rev-parse, merge-base, and core.ignorecase subprocess spawns. When pre is
// nil, it delegates to ComputeNonExemptTreeHash(ctx, repoRoot, "", "", cfg).
func ComputeNonExemptTreeHashWithGit(
	ctx context.Context,
	repoRoot string,
	pre *PreResolvedGit,
	cfg *config.Config,
) (treeHash string, zeroChangeExit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", false, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if pre == nil {
		return ComputeNonExemptTreeHash(ctx, repoRoot, "", "", cfg)
	}
	_, _, hash, zero, err := computePreResolvedGitHash(ctx, pre, "", cfg)
	if err != nil {
		return "", false, err
	}
	return hash, zero, nil
}

func validatePreResolvedGit(pre *PreResolvedGit, fallbackBaseRef string) (gitToplevel, repoSubpath, baseRef, diffBase, headSHA string, caseInsensitive bool, err error) {
	if pre == nil {
		return "", "", "", "", "", false, newReceiptError("pre-resolved git metadata must not be nil")
	}
	gitToplevel = strings.TrimSpace(pre.GitToplevel)
	if gitToplevel == "" {
		return "", "", "", "", "", false, newReceiptError("pre-resolved git_toplevel must be non-empty")
	}
	baseRef = strings.TrimSpace(pre.BaseRef)
	if baseRef == "" {
		baseRef = strings.TrimSpace(fallbackBaseRef)
	}
	if baseRef == "" {
		return "", "", "", "", "", false, newReceiptError("invalid pre-resolved base ref: must be non-empty")
	}
	diffBase = strings.TrimSpace(pre.DiffBase)
	headSHA = strings.TrimSpace(pre.HeadSHA)
	if diffBase == "" || headSHA == "" {
		return "", "", "", "", "", false, newReceiptError("pre-resolved diff_base and head_sha must be non-empty")
	}
	repoSubpath = strings.TrimSpace(pre.RepoSubpath)
	if repoSubpath != "" {
		repoSubpath = path.Clean(repoSubpath)
		if repoSubpath == "." {
			repoSubpath = ""
		}
	}
	return gitToplevel, repoSubpath, baseRef, diffBase, headSHA, pre.CaseInsensitive, nil
}

func computePreResolvedGitHash(
	ctx context.Context,
	pre *PreResolvedGit,
	fallbackBaseRef string,
	cfg *config.Config,
) (resolvedBaseRef, resolvedHeadSHA, treeHash string, zeroChangeExit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", "", "", false, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := ctx.Err(); err != nil {
		return "", "", "", false, err
	}

	gitToplevel, repoSubpath, effectiveBase, diffBase, headSHA, caseInsensitive, err := validatePreResolvedGit(pre, fallbackBaseRef)
	if err != nil {
		return "", "", "", false, err
	}
	if cfg != nil && cfg.Mode == config.ModeGlobal {
		repoSubpath = ""
	}
	if strings.TrimSpace(pre.NonExemptTreeHash) != "" {
		preHash := pre.NonExemptTreeHash
		if err := validateTreeHash(preHash); err != nil {
			return "", "", "", false, err
		}
		wantZero := preHash == emptySHA256Hex
		if pre.ZeroChangeExit != wantZero {
			return "", "", "", false, newReceiptError(
				"pre-resolved zero_change_exit (%v) does not match non_exempt_tree_hash (%s)",
				pre.ZeroChangeExit,
				preHash,
			)
		}
		return effectiveBase, headSHA, preHash, pre.ZeroChangeExit, nil
	}

	return computeNonExemptTreeHashFromGit(ctx, gitToplevel, repoSubpath, effectiveBase, diffBase, headSHA, caseInsensitive, cfg)
}

type resolvedLiveGit struct {
	gitToplevel     string
	repoSubpath     string
	effectiveBase   string
	diffBase        string
	headSHA         string
	caseInsensitive bool
}

func nonEmptyTrimmedLines(s string) []string {
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func computeLiveGitHash(
	ctx context.Context,
	repoRoot, baseRef, headSHA string,
	cfg *config.Config,
) (resolvedBaseRef, resolvedHeadSHA, treeHash string, zeroChangeExit bool, err error) {
	resolvedBaseRef, resolvedHeadSHA, treeHash, zeroChangeExit, _, err = computeLiveGitHashWithMeta(ctx, repoRoot, baseRef, headSHA, cfg)
	return resolvedBaseRef, resolvedHeadSHA, treeHash, zeroChangeExit, err
}

func computeLiveGitHashWithMeta(
	ctx context.Context,
	repoRoot, baseRef, headSHA string,
	cfg *config.Config,
) (resolvedBaseRef, resolvedHeadSHA, treeHash string, zeroChangeExit bool, live *resolvedLiveGit, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return "", "", "", false, nil, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if err := ctx.Err(); err != nil {
		return "", "", "", false, nil, err
	}

	expandedRepo, err := config.ExpandUser(repoRoot)
	if err != nil {
		return "", "", "", false, nil, wrapReceiptError(err, "unable to expand repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	absRepo, err := filepath.Abs(expandedRepo)
	if err != nil {
		return "", "", "", false, nil, wrapReceiptError(err, "unable to resolve repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	resolvedRepo := absRepo
	if realRepo, rerr := filepath.EvalSymlinks(absRepo); rerr == nil {
		resolvedRepo = realRepo
	}

	effectiveBase := strings.TrimSpace(baseRef)
	if effectiveBase == "" && cfg != nil {
		effectiveBase = strings.TrimSpace(cfg.Git.DefaultBranch)
	}
	if effectiveBase != "" {
		if err := gitutil.ValidateGitRef(effectiveBase); err != nil {
			return "", "", "", false, nil, wrapReceiptError(err, "invalid base ref: %s", prescreens.RedactSecretsInText(err.Error()))
		}
	}

	headRef := strings.TrimSpace(headSHA)
	if headRef == "" {
		headRef = "HEAD"
	} else if err := gitutil.ValidateGitRef(headRef); err != nil {
		return "", "", "", false, nil, wrapReceiptError(err, "invalid head ref: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	var (
		gitToplevel string
		baseSHA     string
		batchedOK   bool
	)
	if effectiveBase != "" {
		batchRes, batchErr := gitutil.RunGit(ctx, resolvedRepo, "rev-parse", "--show-toplevel", headRef+"^{commit}", effectiveBase+"^{commit}")
		if batchErr == nil {
			lines := nonEmptyTrimmedLines(batchRes.Stdout)
			if len(lines) == 3 && oidHexRE.MatchString(lines[1]) && oidHexRE.MatchString(lines[2]) {
				gitToplevel = lines[0]
				resolvedHeadSHA = lines[1]
				baseSHA = lines[2]
				batchedOK = true
			}
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", "", false, nil, ctxErr
		}
	}

	if !batchedOK {
		gitToplevel, err = gitutil.RepoRoot(ctx, resolvedRepo)
		if err != nil {
			return "", "", "", false, nil, err
		}
		if effectiveBase == "" {
			inferred, inferErr := gitutil.InferDefaultBranch(ctx, gitToplevel)
			if inferErr != nil {
				return "", "", "", false, nil, wrapReceiptError(inferErr, "unable to infer default branch: %s", prescreens.RedactSecretsInText(inferErr.Error()))
			}
			effectiveBase = inferred
			if err := gitutil.ValidateGitRef(effectiveBase); err != nil {
				return "", "", "", false, nil, wrapReceiptError(err, "invalid base ref: %s", prescreens.RedactSecretsInText(err.Error()))
			}
		}

		headRes, headErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", headRef+"^{commit}")
		if headErr != nil {
			return "", "", "", false, nil, wrapReceiptError(
				headErr,
				"unable to resolve head commit %q: %s",
				prescreens.RedactSecretsInText(headRef),
				gitutil.FormatGitErrDetail(headErr, headRes.Stderr),
			)
		}
		resolvedHeadSHA = strings.TrimSpace(headRes.Stdout)
		if !oidHexRE.MatchString(resolvedHeadSHA) {
			return "", "", "", false, nil, newReceiptError("unexpected head commit OID for %q", prescreens.RedactSecretsInText(headRef))
		}

		baseSHA, err = resolveCommitRef(ctx, gitToplevel, effectiveBase)
		if err != nil {
			return "", "", "", false, nil, err
		}
	}

	_, repoSubpath := gitutil.ResolveRepoSubpath(gitToplevel, resolvedRepo)
	if cfg != nil && cfg.Mode == config.ModeGlobal {
		repoSubpath = ""
	}
	caseInsensitive := false
	if repoSubpath != "" {
		caseInsensitive = checkbar.IsGitIgnorecase(ctx, gitToplevel)
	}

	resolvedBaseRef, resolvedHeadSHA, treeHash, zeroChangeExit, err = computeNonExemptTreeHashFromGitWithRange(
		ctx, gitToplevel, repoSubpath, effectiveBase, baseSHA, resolvedHeadSHA, "...", caseInsensitive, cfg,
	)
	if err != nil {
		return "", "", "", false, nil, err
	}
	live = &resolvedLiveGit{
		gitToplevel:     gitToplevel,
		repoSubpath:     repoSubpath,
		effectiveBase:   effectiveBase,
		diffBase:        baseSHA,
		headSHA:         resolvedHeadSHA,
		caseInsensitive: caseInsensitive,
	}
	return resolvedBaseRef, resolvedHeadSHA, treeHash, zeroChangeExit, live, nil
}

func computeNonExemptTreeHashFromGit(
	ctx context.Context,
	gitToplevel, repoSubpath, effectiveBase, diffBase, resolvedHeadSHA string,
	caseInsensitive bool,
	cfg *config.Config,
) (resolvedBaseRef, headSHAOut, treeHash string, zeroChangeExit bool, err error) {
	return computeNonExemptTreeHashFromGitWithRange(
		ctx, gitToplevel, repoSubpath, effectiveBase, diffBase, resolvedHeadSHA, "..", caseInsensitive, cfg,
	)
}

func computeNonExemptTreeHashFromGitWithRange(
	ctx context.Context,
	gitToplevel, repoSubpath, effectiveBase, diffBase, resolvedHeadSHA, rangeOp string,
	caseInsensitive bool,
	cfg *config.Config,
) (resolvedBaseRef, headSHAOut, treeHash string, zeroChangeExit bool, err error) {
	runDiff := func(op string) (gitutil.RunResult, error) {
		diffArgs := []string{
			"-c", "core.quotepath=false",
			"diff",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--raw",
			"--no-abbrev",
			"--no-renames",
			"-z",
			diffBase + op + resolvedHeadSHA,
		}
		if repoSubpath != "" {
			if caseInsensitive {
				diffArgs = append(diffArgs, "--", ":(icase,literal)"+repoSubpath)
			} else {
				diffArgs = append(diffArgs, "--", ":(literal)"+repoSubpath)
			}
		}
		return gitutil.RunGit(ctx, gitToplevel, diffArgs...)
	}

	diffRes, diffErr := runDiff(rangeOp)
	if diffErr != nil && rangeOp == "..." && ctx.Err() == nil &&
		diffRes.ExitCode > 0 && !errors.Is(diffErr, exec.ErrNotFound) && !errors.Is(diffErr, gitutil.ErrOutputTooLarge) {
		rangeOp = ".."
		diffRes, diffErr = runDiff(rangeOp)
	}
	if diffErr != nil {
		return "", "", "", false, wrapReceiptError(
			diffErr,
			"unable to list changed files for %q%s%q: %s",
			prescreens.RedactSecretsInText(diffBase),
			rangeOp,
			prescreens.RedactSecretsInText(resolvedHeadSHA),
			gitutil.FormatGitErrDetail(diffErr, diffRes.Stderr),
		)
	}

	hash, zero := hashNonExemptDiffRaw(diffRes.Stdout, repoSubpath, caseInsensitive, cfg)
	return effectiveBase, resolvedHeadSHA, hash, zero, nil
}

func hashNonExemptDiffRaw(rawStdout, repoSubpath string, caseInsensitive bool, cfg *config.Config) (treeHash string, zeroChangeExit bool) {
	normExempt := buildExemptPatterns(cfg)
	rawEntries := parseDiffRawZ(rawStdout)
	nonExempt := make([]diffRawEntry, 0, len(rawEntries))
	for _, ent := range rawEntries {
		relPath, inside := prescreens.ToRepoRel(ent.path, repoSubpath, caseInsensitive)
		if !inside || relPath == "" || relPath == "." {
			continue
		}
		if len(normExempt) > 0 && prescreens.IsPathExempt(relPath, normExempt) {
			continue
		}
		nonExempt = append(nonExempt, diffRawEntry{
			path:   relPath,
			status: ent.status,
			mode:   ent.mode,
			oid:    ent.oid,
		})
	}

	if len(nonExempt) == 0 {
		return emptySHA256Hex, true
	}

	sort.Slice(nonExempt, func(i, j int) bool {
		if nonExempt[i].path != nonExempt[j].path {
			return nonExempt[i].path < nonExempt[j].path
		}
		if nonExempt[i].status != nonExempt[j].status {
			return nonExempt[i].status < nonExempt[j].status
		}
		if nonExempt[i].mode != nonExempt[j].mode {
			return nonExempt[i].mode < nonExempt[j].mode
		}
		return nonExempt[i].oid < nonExempt[j].oid
	})

	h := sha256.New()
	for _, ch := range nonExempt {
		_, _ = h.Write([]byte(ch.path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ch.status))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ch.mode))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ch.oid))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), false
}

func resolveCommitRef(ctx context.Context, gitToplevel, ref string) (string, error) {
	sha, err := gitutil.ResolveCommitRef(ctx, gitToplevel, ref)
	if err != nil {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
		}
		return "", wrapReceiptError(
			err,
			"unable to resolve base ref %q: %s",
			prescreens.RedactSecretsInText(ref),
			prescreens.SanitizeSubprocessErrorText(err.Error()),
		)
	}
	return sha, nil
}

func buildExemptPatterns(cfg *config.Config) []string {
	if cfg == nil || cfg.Mode == config.ModeGlobal || cfg.Mode == config.ModeExcluded {
		return nil
	}
	return prescreens.NormalizeExemptPatterns(cfg.Bar.ExemptReviewFiles)
}

// parseDiffRawZ parses NUL-delimited `git diff --raw --no-abbrev --no-renames -z`
// records (`:<src-mode> <dst-mode> <src-oid> <dst-oid> <status>\x00<path>\x00`)
// in strictly O(N) linear time, supporting 40-hex SHA-1 and 64-hex SHA-256 OIDs,
// A/M/D/T statuses, mode changes, symlinks (120000), submodules (160000), and
// arbitrary filenames containing spaces, newlines, or literal backslashes.
// Deletions (`status == "D"` or `dstMode == "000000"`) emit empty mode and oid
// so the hashed representation `path\0status\0mode\0oid\n` stays canonical.
func parseDiffRawZ(raw string) []diffRawEntry {
	if raw == "" {
		return nil
	}
	var out []diffRawEntry
	pos := 0
	n := len(raw)
	for pos < n {
		if raw[pos] == 0 {
			pos++
			continue
		}
		nul1 := strings.IndexByte(raw[pos:], 0)
		if nul1 < 0 {
			break
		}
		header := raw[pos : pos+nul1]
		pos += nul1 + 1

		if pos >= n {
			break
		}
		nul2 := strings.IndexByte(raw[pos:], 0)
		var filePath string
		if nul2 < 0 {
			filePath = raw[pos:]
			pos = n
		} else {
			filePath = raw[pos : pos+nul2]
			pos += nul2 + 1
		}

		if !strings.HasPrefix(header, ":") {
			continue
		}
		fields := strings.Fields(header[1:])
		if len(fields) < 5 {
			continue
		}
		dstMode := fields[1]
		dstOID := fields[3]
		status := fields[4]

		// Defensive handling if a rename/copy status ever appears despite --no-renames:
		// git diff --raw -z emits <src-path>\x00<dst-path>\x00.
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if pos >= n {
				break
			}
			nul3 := strings.IndexByte(raw[pos:], 0)
			if nul3 < 0 {
				filePath = raw[pos:]
				pos = n
			} else {
				filePath = raw[pos : pos+nul3]
				pos += nul3 + 1
			}
		}

		if filePath == "" {
			continue
		}
		mode := dstMode
		oid := dstOID
		if status == "D" || dstMode == "000000" {
			mode = ""
			oid = ""
		} else {
			if !oidHexRE.MatchString(oid) {
				continue
			}
			oid = strings.ToLower(oid)
		}

		out = append(out, diffRawEntry{
			path:   filePath,
			status: status,
			mode:   mode,
			oid:    oid,
		})
	}
	return out
}
