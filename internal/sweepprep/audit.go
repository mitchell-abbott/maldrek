package sweepprep

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

const (
	// MaxAuditRubricBytes bounds custom rubric files to 64 KiB.
	MaxAuditRubricBytes = 64 * 1024
	// MaxAuditFileReadBytes bounds individual file reads when hashing or embedding
	// files in blind audit bundles.
	MaxAuditFileReadBytes = 2 * 1024 * 1024
)

var builtInRubricOrder = []string{
	"spec-conformance",
	"docs-clarity",
	"security",
	"performance",
}

var builtInRubricTexts = map[string]string{
	"spec-conformance": strings.TrimSpace(`
# Spec Conformance Audit Rubric

Audit the assigned files strictly against the active Architect Spec contract, repository intent (` + "`docs.intent`" + `), and standing Hard Blockers.

## Evaluation Checklist
1. **Contract & Interface Fidelity:** Every exported symbol, CLI flag, config key, TOML/JSON schema field, and default value matches the spec verbatim.
2. **Trust-Boundary & Safety Invariants:** Required containment checks, bounded reads, secret redaction, and fail-closed errors are enforced without regressions.
3. **Scope Discipline:** No silent redesigns, unapproved new packages/dependencies, or unrequested behavioral changes outside the spec.
4. **Hard-Blocker Compliance:** Zero hand-rolled grammar parsers, zero NLP prose heuristics, zero red-hat theater/self-defense bloat, and full registry parity.
5. **Evidence:** Cite exact ` + "`file:line`" + ` locations for every gap or drift item. Drop hypothetical or out-of-scope nits.
`),
	"docs-clarity": strings.TrimSpace(`
# Blind Documentation Clarity Audit Rubric

Read the included user-facing documentation files strictly as a **first-time user** with zero knowledge of internal implementation details.

## Evaluation Checklist
1. **Plain English & Brevity:** Flag jargon-heavy sentences, circular phrasing ("controls X", "governs Y"), filler, or bloated paragraphs that bury the point.
2. **First-Mention Term Definitions:** Every product-specific term (**harness**, **Bar**, **nits**, **sweep**, **triage**, **compaction**, **freeze**) is defined plainly on first mention.
3. **Zero Internal Leaks:** Flag any leaked internal Go file paths, struct/test/library names, internal phase codes, raw enum slugs, or maintainer jargon.
4. **Verbatim-Runnable Examples:** Commands, flags, and TOML/YAML snippets are complete, accurate, and clearly distinguished across macOS, Linux, and Windows where relevant.
5. **Scannable Structure:** Headings, bullets, and tables stay concise and easy to scan without walls of text.
6. **Reader-First Voice:** Address readers directly as "you"/"your" and flag internal maintainer voice such as prose "owner" (outside literal flags like ` + "`--owner-approved`" + ` or role names like ` + "`product-owner`" + `).
`),
	"security": strings.TrimSpace(`
# Security Audit Rubric (Real Developer-Workflow Threats)

Audit the assigned files strictly for real developer-workflow security defects.

## Evaluation Checklist
1. **Injection & Command Safety:** Shell-free subprocess invocations (` + "`exec.CommandContext`" + ` argv slices), option separators (` + "`--`" + `), and ref/path validation.
2. **Path Containment & Bounded Reads:** Proper root containment (` + "`..`" + ` traversal rejection), symlink/junction checks where appropriate, and explicit byte caps (` + "`maxBytes+1`" + ` fail-closed).
3. **Secret Redaction & Output Safety:** Secrets redacted before emitting errors, JSON, logs, or Markdown bundles; terminal ANSI/BiDi sanitization on untrusted output.
4. **Permission & State Safety:** External state directories/files use restrictive permissions (` + "`0o700`" + `/` + "`0o600`" + `) and atomic writes.
5. **Anti-Adversarial Boundary:** Reject hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs, trojan ` + "`PATH`" + `, untrusted git config, UNC/ADS fuzzing, flag-smuggling arms races).
`),
	"performance": strings.TrimSpace(`
# Performance Audit Rubric

Audit the assigned files for real algorithmic, I/O, allocation, and rendering bottlenecks.

## Evaluation Checklist
1. **Algorithmic Complexity:** Flag quadratic or exponential loops over unbounded inputs, repeated full scans inside loops, and non-linear regex backtracking.
2. **Bounded I/O & Streaming:** Verify file reads, subprocess stdout/stderr, and diff captures are strictly bounded with explicit timeouts and clean teardown.
3. **Hot-Path Allocations:** Flag regex compilation inside loops, unnecessary full-file buffering, repeated disk/git calls per file, and avoidable allocations in hot paths.
4. **Concurrency & Leaks:** Verify contexts, file handles, temp files, and subprocesses are closed/canceled with zero goroutine or descriptor leaks.
5. **Web / Asset Hygiene (when applicable):** Flag render-blocking scripts, unoptimized large assets, or layout shifts on user-facing web surfaces.
`),
}

// BuiltInAuditRubrics returns the canonical ordered list of built-in rubric names.
func BuiltInAuditRubrics() []string {
	out := make([]string, len(builtInRubricOrder))
	copy(out, builtInRubricOrder)
	return out
}

func builtInAuditRubricText(name string) (string, bool) {
	txt, ok := builtInRubricTexts[strings.ToLower(strings.TrimSpace(name))]
	return txt, ok
}

// ReadRubricBounded resolves either a built-in rubric name or a custom rubric file path.
// Custom rubric files reject symlinks/junctions, non-regular files, files > 64 KiB,
// NUL bytes, and invalid UTF-8. Matched secrets are redacted BEFORE hashing or returning.
func ReadRubricBounded(repoRoot, rubricArg string) (rubricName, rubricKey, rubricText, rubricSHA256 string, isBuiltIn bool, err error) {
	return readRubricBoundedWithEnv(repoRoot, rubricArg, nil, "")
}

func readRubricBoundedWithEnv(repoRoot, rubricArg string, env map[string]string, platform string) (rubricName, rubricKey, rubricText, rubricSHA256 string, isBuiltIn bool, err error) {
	trimmed := strings.TrimSpace(rubricArg)
	if trimmed == "" {
		return "", "", "", "", false, &SweepPrepError{Msg: "--rubric is required (built-in: spec-conformance, docs-clarity, security, performance, or a file path)"}
	}
	lower := strings.ToLower(trimmed)
	if text, ok := builtInRubricTexts[lower]; ok {
		return lower, lower, text, sha256HexString(text), true, nil
	}

	expanded, expErr := config.ExpandUserWithEnv(trimmed, env, platform)
	if expErr != nil {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("unable to resolve --rubric path %s: %s", prescreens.RedactSecretsInText(trimmed), prescreens.RedactSecretsInText(expErr.Error())),
			Err: expErr,
		}
	}
	fullPath := expanded
	if !filepath.IsAbs(fullPath) && strings.TrimSpace(repoRoot) != "" {
		fullPath = filepath.Join(repoRoot, fullPath)
	}
	fullPath = filepath.Clean(fullPath)

	info, lerr := os.Lstat(fullPath)
	if lerr != nil {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("unable to stat rubric file %s: %s", prescreens.RedactSecretsInText(trimmed), prescreens.RedactSecretsInText(lerr.Error())),
			Err: lerr,
		}
	}
	if fsutil.IsInfoSymlinkOrJunction(info) {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s must not be a symlink or junction", prescreens.RedactSecretsInText(trimmed)),
		}
	}
	if !info.Mode().IsRegular() {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s must be a regular file", prescreens.RedactSecretsInText(trimmed)),
		}
	}
	if info.Size() > MaxAuditRubricBytes {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s exceeds maximum size of %d bytes", prescreens.RedactSecretsInText(trimmed), MaxAuditRubricBytes),
		}
	}

	f, oerr := os.Open(fullPath)
	if oerr != nil {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("unable to open rubric file %s: %s", prescreens.RedactSecretsInText(trimmed), prescreens.RedactSecretsInText(oerr.Error())),
			Err: oerr,
		}
	}
	defer f.Close()

	raw, rerr := io.ReadAll(io.LimitReader(f, MaxAuditRubricBytes+1))
	if rerr != nil {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("unable to read rubric file %s: %s", prescreens.RedactSecretsInText(trimmed), prescreens.RedactSecretsInText(rerr.Error())),
			Err: rerr,
		}
	}
	if len(raw) > MaxAuditRubricBytes {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s exceeds maximum size of %d bytes", prescreens.RedactSecretsInText(trimmed), MaxAuditRubricBytes),
		}
	}
	for _, b := range raw {
		if b == 0 {
			return "", "", "", "", false, &SweepPrepError{
				Msg: fmt.Sprintf("rubric file %s contains NUL bytes (binary files are not allowed)", prescreens.RedactSecretsInText(trimmed)),
			}
		}
	}
	if !utf8.Valid(raw) {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s is not valid UTF-8", prescreens.RedactSecretsInText(trimmed)),
		}
	}

	redacted := prescreens.RedactSecretsInText(strings.TrimSpace(string(raw)))
	if redacted == "" {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("rubric file %s is empty", prescreens.RedactSecretsInText(trimmed)),
		}
	}
	name := filepath.Base(fullPath)
	key := sweepreceipt.AuditRubricKey(trimmed)
	return name, key, redacted, sha256HexString(redacted), false, nil
}

// AuditPrepOptions configures PrepareAudit.
type AuditPrepOptions struct {
	RepoRoot      string
	Rubric        string
	BaseRef       string
	ScopeGlobs    []string
	Baseline      bool
	Branch        string
	ArchSpecPath  string
	ContextTokens int
	MaxBytes      int
	OutPath       string
	ResolveOpts   config.ResolveOptions
}

// AuditPrepResult captures the persisted iterative blind-audit session state,
// lane counts, and rendered blind-audit bundle Markdown.
type AuditPrepResult struct {
	OK                  bool                           `json:"ok"`
	Mode                string                         `json:"mode"`
	RepoRoot            string                         `json:"repo_root,omitempty"`
	Branch              string                         `json:"branch,omitempty"`
	BaseRef             string                         `json:"base_ref,omitempty"`
	HeadSHA             string                         `json:"head_sha,omitempty"`
	Rubric              string                         `json:"rubric,omitempty"`
	RubricKey           string                         `json:"rubric_key,omitempty"`
	RubricSHA256        string                         `json:"rubric_sha256,omitempty"`
	SpecSHA256          string                         `json:"spec_sha256,omitempty"`
	ScopeMode           string                         `json:"scope_mode,omitempty"`
	ScopePatterns       []string                       `json:"scope_patterns"`
	Round               int                            `json:"round"`
	Converged           bool                           `json:"converged"`
	SessionPath         string                         `json:"session_path,omitempty"`
	TotalLanes          int                            `json:"total_lanes"`
	PendingLanes        int                            `json:"pending_lanes"`
	CarriedForwardLanes int                            `json:"carried_forward_lanes"`
	CleanLanes          int                            `json:"clean_lanes"`
	FindingsLanes       int                            `json:"findings_lanes"`
	Lanes               []sweepreceipt.AuditLaneRecord `json:"lanes"`
	BundlePath          string                         `json:"bundle_path,omitempty"`
	BundleMarkdown      string                         `json:"bundle_markdown,omitempty"`
}

// MarshalJSON serializes AuditPrepResult using SetEscapeHTML(false), non-nil
// slices, and defense-in-depth secret redaction.
func (r AuditPrepResult) MarshalJSON() ([]byte, error) {
	type alias AuditPrepResult
	lanes := make([]sweepreceipt.AuditLaneRecord, len(r.Lanes))
	for i := range r.Lanes {
		lanes[i] = r.Lanes[i].RedactedCopy()
	}
	return prescreens.MarshalJSONNoEscape(alias{
		OK:                  r.OK,
		Mode:                prescreens.RedactSecretsInText(r.Mode),
		RepoRoot:            prescreens.RedactSecretsInText(r.RepoRoot),
		Branch:              prescreens.RedactSecretsInText(r.Branch),
		BaseRef:             prescreens.RedactSecretsInText(r.BaseRef),
		HeadSHA:             prescreens.RedactSecretsInText(r.HeadSHA),
		Rubric:              prescreens.RedactSecretsInText(r.Rubric),
		RubricKey:           prescreens.RedactSecretsInText(r.RubricKey),
		RubricSHA256:        prescreens.RedactSecretsInText(r.RubricSHA256),
		SpecSHA256:          prescreens.RedactSecretsInText(r.SpecSHA256),
		ScopeMode:           prescreens.RedactSecretsInText(r.ScopeMode),
		ScopePatterns:       prescreens.RedactStringSlice(r.ScopePatterns),
		Round:               r.Round,
		Converged:           r.Converged,
		SessionPath:         prescreens.RedactSecretsInText(r.SessionPath),
		TotalLanes:          r.TotalLanes,
		PendingLanes:        r.PendingLanes,
		CarriedForwardLanes: r.CarriedForwardLanes,
		CleanLanes:          r.CleanLanes,
		FindingsLanes:       r.FindingsLanes,
		Lanes:               lanes,
		BundlePath:          prescreens.RedactSecretsInText(r.BundlePath),
		BundleMarkdown:      prescreens.RedactSecretsInText(r.BundleMarkdown),
	})
}

func docsClaritySiblingBundlePath(outPath string) string {
	trimmed := strings.TrimSpace(outPath)
	if trimmed == "" {
		return ""
	}
	ext := filepath.Ext(trimmed)
	if ext == "" {
		return trimmed + ".docs-clarity.md"
	}
	stem := strings.TrimSuffix(trimmed, ext)
	return stem + ".docs-clarity" + ext
}

func normalizeSafeAuditRelPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || fsutil.IsAnchoredPath(trimmed) {
		return "", false
	}
	slashed := strings.ReplaceAll(trimmed, `\`, "/")
	norm := strings.TrimPrefix(path.Clean(slashed), "./")
	if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "../") || fsutil.IsAnchoredPath(norm) {
		return "", false
	}
	lower := strings.ToLower(norm)
	if lower == ".git" || strings.HasPrefix(lower, ".git/") || strings.Contains(lower, "/.git/") || strings.HasSuffix(lower, "/.git") {
		return "", false
	}
	return norm, true
}

func docsClarityFenceLang(relPath string) string {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".html", ".htm", ".astro":
		return "html"
	case ".txt":
		return "text"
	case ".rst":
		return "rst"
	case ".adoc":
		return "asciidoc"
	default:
		return "markdown"
	}
}

func readSafeAuditFile(root, relPath string) (string, bool) {
	norm, ok := normalizeSafeAuditRelPath(relPath)
	if !ok {
		return "", false
	}
	joinedPath := filepath.Join(root, filepath.FromSlash(norm))
	info, err := os.Lstat(joinedPath)
	if err != nil || fsutil.IsInfoSymlinkOrJunction(info) || !info.Mode().IsRegular() {
		return "", false
	}
	if info.Size() > MaxAuditFileReadBytes {
		return "", false
	}
	containedPath, err := fsutil.EnsureContained(root, filepath.FromSlash(norm))
	if err != nil {
		return "", false
	}
	f, err := os.Open(containedPath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxAuditFileReadBytes+1))
	if err != nil || len(raw) > MaxAuditFileReadBytes {
		return "", false
	}
	for _, b := range raw {
		if b == 0 {
			return "", false
		}
	}
	if !utf8.Valid(raw) {
		return "", false
	}
	return prescreens.RedactSecretsInText(string(raw)), true
}

// RenderDocsClarityBlindBundle renders a strictly diff-isolated blind bundle
// for `docs-clarity` audits. By signature and invariant, it accepts ONLY the
// repository root, the changed user-facing doc paths, and the `docs-clarity`
// rubric text — structurally excluding all Go source files, code diffs,
// Architect Specs, and static prescreens.
func RenderDocsClarityBlindBundle(repoRoot string, docPaths []string, rubricText string) string {
	seen := make(map[string]bool, len(docPaths))
	sortedDocs := make([]string, 0, len(docPaths))
	for _, raw := range docPaths {
		norm, ok := normalizeSafeAuditRelPath(raw)
		if !ok || seen[norm] {
			continue
		}
		seen[norm] = true
		sortedDocs = append(sortedDocs, norm)
	}
	sort.Strings(sortedDocs)

	safeRubric := prescreens.RedactSecretsInText(strings.TrimSpace(rubricText))
	lines := []string{
		"# Blind Documentation Clarity Audit Bundle",
		"",
		"> Do not attempt to read .git/; review only the user-facing documentation files included below.",
		"",
		"## Audit Rubric",
		"",
		safeRubric,
		"",
		fmt.Sprintf("## User-Facing Documentation Files (%d)", len(sortedDocs)),
	}
	if len(sortedDocs) == 0 {
		lines = append(lines, "", "_No changed user-facing documentation files._")
	} else {
		for _, relPath := range sortedDocs {
			lines = append(lines, "", fmt.Sprintf("### %s", renderInlineCode(relPath)), "")
			content, ok := readSafeAuditFile(repoRoot, relPath)
			if !ok {
				lines = append(lines, "_File omitted (unreadable, missing, binary, symlink, or exceeds size cap)._")
				continue
			}
			lines = append(lines, mdutil.RenderFencedBlock(content, docsClarityFenceLang(relPath)))
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func formatAuditLaneStampCommand(rubricKey, laneID string) string {
	audTier, audEffort := skills.DefaultModelRecommendation("auditor")
	cmd := fmt.Sprintf(
		"maldrek audit stamp --rubric %s --lane %s --agent-id <agent-id> --loaded-skill <skill> --model-tier %s --effort %s --findings 0",
		skills.ShellQuotePOSIXArg(rubricKey),
		skills.ShellQuotePOSIXArg(laneID),
		audTier,
		audEffort,
	)
	if rubricKey == "security" || rubricKey == "performance" {
		cmd += " --severity-tally 0/0/0/0"
	}
	return cmd
}

// RenderDocsClarityAuditBundle renders a carry-forward-aware blind bundle for
// `maldrek audit prep --rubric docs-clarity`. Its signature structurally
// excludes Architect Specs, git diffs, and static prescreens, and embeds full
// redacted documentation contents ONLY for non-carried-forward (`pending` /
// `findings`) lanes.
func RenderDocsClarityAuditBundle(repoRoot string, res *AuditPrepResult, rubricText string) string {
	if res == nil {
		return ""
	}
	lines := []string{
		"# Blind Documentation Clarity Audit Bundle",
		"",
		"> Do not attempt to read .git/; review only the user-facing documentation files included below.",
		"",
		fmt.Sprintf("- **Mode:** %s", renderInlineCode(res.Mode)),
		fmt.Sprintf("- **Branch:** %s", renderInlineCode(res.Branch)),
		fmt.Sprintf("- **Rubric:** %s (%s)", renderInlineCode(res.Rubric), renderInlineCode(res.RubricKey)),
		fmt.Sprintf("- **Rubric SHA-256:** %s", renderInlineCode(res.RubricSHA256)),
		fmt.Sprintf("- **Scope Mode:** %s", renderInlineCode(res.ScopeMode)),
		fmt.Sprintf("- **Round:** %d", res.Round),
		fmt.Sprintf("- **Converged:** %s", yesNoLabel(res.Converged)),
		fmt.Sprintf("- **Lanes:** %d total | %d pending | %d carried_forward | %d clean | %d findings",
			res.TotalLanes, res.PendingLanes, res.CarriedForwardLanes, res.CleanLanes, res.FindingsLanes),
	}
	if strings.TrimSpace(res.SessionPath) != "" {
		lines = append(lines, fmt.Sprintf("- **Session Path:** %s", renderInlineCode(res.SessionPath)))
	}

	lines = append(lines, "", "## Audit Rubric", "", prescreens.RedactSecretsInText(strings.TrimSpace(rubricText)))
	lines = append(lines, "", "## Lane Dispatch Plan", "")
	if len(res.Lanes) == 0 {
		lines = append(lines, "_No files matched this audit scope._")
		lines = append(lines, "")
		return strings.Join(lines, "\n")
	}

	lines = append(lines,
		"| Lane | Status | Subsystems | Files | Bytes | Lane Hash | Stamp Command |",
		"| --- | --- | --- | ---: | ---: | --- | --- |",
	)
	for _, l := range res.Lanes {
		shortHash := l.LaneHash
		if len(shortHash) > 12 {
			shortHash = shortHash[:12]
		}
		stampCell := "-"
		if l.Status == sweepreceipt.AuditLaneStatusPending || l.Status == sweepreceipt.AuditLaneStatusFindings {
			stampCell = mdutil.EscapeTableCell(renderInlineCode(formatAuditLaneStampCommand(res.RubricKey, l.LaneID)))
		}
		lines = append(lines, fmt.Sprintf(
			"| %s | %s | %s | %d | %d | %s | %s |",
			mdutil.EscapeTableCell(renderInlineCode(l.LaneID)),
			mdutil.EscapeTableCell(renderInlineCode(l.Status)),
			mdutil.EscapeTableCell(renderInlineCodeList(l.Subsystems)),
			len(l.Files),
			l.TotalBytes,
			mdutil.EscapeTableCell(renderInlineCode(shortHash)),
			stampCell,
		))
	}

	for _, l := range res.Lanes {
		if l.Status != sweepreceipt.AuditLaneStatusPending && l.Status != sweepreceipt.AuditLaneStatusFindings {
			continue
		}
		lines = append(lines, "", fmt.Sprintf("### %s (%s)", renderInlineCode(l.LaneID), renderInlineCode(l.Status)))
		for _, rawFile := range l.Files {
			relPath, ok := normalizeSafeAuditRelPath(rawFile)
			if !ok {
				continue
			}
			lines = append(lines, "", fmt.Sprintf("#### %s", renderInlineCode(relPath)), "")
			content, readOK := readSafeAuditFile(repoRoot, relPath)
			if !readOK {
				lines = append(lines, "_File omitted (unreadable, missing, binary, symlink, or exceeds size cap)._")
				continue
			}
			lines = append(lines, mdutil.RenderFencedBlock(content, docsClarityFenceLang(relPath)))
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// RenderAuditBundle renders the Markdown dispatch bundle for a prepared
// iterative blind-audit session.
func RenderAuditBundle(res *AuditPrepResult, rubricText, specMarkdown string) string {
	if res == nil {
		return ""
	}
	lines := []string{
		"# Iterative Blind Audit Bundle",
		"",
		"> Do not attempt to read .git/; review only the assigned lane files and rubric provided below.",
		"",
		fmt.Sprintf("- **Mode:** %s", renderInlineCode(res.Mode)),
		fmt.Sprintf("- **Branch:** %s", renderInlineCode(res.Branch)),
		fmt.Sprintf("- **Rubric:** %s (%s)", renderInlineCode(res.Rubric), renderInlineCode(res.RubricKey)),
		fmt.Sprintf("- **Rubric SHA-256:** %s", renderInlineCode(res.RubricSHA256)),
		fmt.Sprintf("- **Scope Mode:** %s", renderInlineCode(res.ScopeMode)),
		fmt.Sprintf("- **Round:** %d", res.Round),
		fmt.Sprintf("- **Converged:** %s", yesNoLabel(res.Converged)),
		fmt.Sprintf("- **Lanes:** %d total | %d pending | %d carried_forward | %d clean | %d findings",
			res.TotalLanes, res.PendingLanes, res.CarriedForwardLanes, res.CleanLanes, res.FindingsLanes),
	}
	if strings.TrimSpace(res.BaseRef) != "" {
		lines = append(lines, fmt.Sprintf("- **Base:** %s", renderInlineCode(res.BaseRef)))
	}
	if strings.TrimSpace(res.HeadSHA) != "" {
		lines = append(lines, fmt.Sprintf("- **HEAD:** %s", renderInlineCode(res.HeadSHA)))
	}
	if strings.TrimSpace(res.SpecSHA256) != "" {
		lines = append(lines, fmt.Sprintf("- **Spec SHA-256:** %s", renderInlineCode(res.SpecSHA256)))
	}
	if strings.TrimSpace(res.SessionPath) != "" {
		lines = append(lines, fmt.Sprintf("- **Session Path:** %s", renderInlineCode(res.SessionPath)))
	}

	lines = append(lines, "", "## Audit Rubric", "", prescreens.RedactSecretsInText(strings.TrimSpace(rubricText)))

	if strings.TrimSpace(specMarkdown) != "" {
		lines = append(lines, "", "## Architect Spec Contract", "", mdutil.RenderFencedBlock(prescreens.RedactSecretsInText(specMarkdown), "markdown"))
	}

	lines = append(lines, "", "## Lane Dispatch Plan", "")
	if len(res.Lanes) == 0 {
		lines = append(lines, "_No files matched this audit scope._")
	} else {
		lines = append(lines,
			"| Lane | Status | Subsystems | Files | Bytes | Lane Hash | Stamp Command |",
			"| --- | --- | --- | ---: | ---: | --- | --- |",
		)
		for _, l := range res.Lanes {
			shortHash := l.LaneHash
			if len(shortHash) > 12 {
				shortHash = shortHash[:12]
			}
			stampCell := "-"
			if l.Status == sweepreceipt.AuditLaneStatusPending || l.Status == sweepreceipt.AuditLaneStatusFindings {
				stampCell = mdutil.EscapeTableCell(renderInlineCode(formatAuditLaneStampCommand(res.RubricKey, l.LaneID)))
			}
			lines = append(lines, fmt.Sprintf(
				"| %s | %s | %s | %d | %d | %s | %s |",
				mdutil.EscapeTableCell(renderInlineCode(l.LaneID)),
				mdutil.EscapeTableCell(renderInlineCode(l.Status)),
				mdutil.EscapeTableCell(renderInlineCodeList(l.Subsystems)),
				len(l.Files),
				l.TotalBytes,
				mdutil.EscapeTableCell(renderInlineCode(shortHash)),
				stampCell,
			))
		}
		for _, l := range res.Lanes {
			if l.Status == sweepreceipt.AuditLaneStatusCarriedForward {
				continue
			}
			lines = append(lines, "", fmt.Sprintf("### %s (%s)", renderInlineCode(l.LaneID), renderInlineCode(l.Status)))
			for _, f := range l.Files {
				lines = append(lines, fmt.Sprintf("- %s", renderInlineCode(prescreens.RedactSecretsInText(f))))
			}
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func collectAuditCandidateFiles(
	ctx context.Context,
	root, gitToplevel, scope, repoSubpath string,
	effectiveBase string,
	scopeMode string,
	isDocsClarity bool,
	scopeGlobs []string,
	exemptPatterns []string,
	customDocGlobs []string,
	caseInsensitive bool,
) ([]string, error) {
	var rawPaths []string
	switch scopeMode {
	case "baseline", "scope":
		entries, err := listTrackedFilesStageZ(ctx, gitToplevel, scope, repoSubpath, caseInsensitive)
		if err != nil {
			return nil, err
		}
		for _, item := range entries {
			if item.gitMode == "160000" || item.gitMode == "120000" {
				continue
			}
			rawPaths = append(rawPaths, item.relPath)
		}
	default:
		mbRes, mbErr := gitutil.RunGit(ctx, gitToplevel, "merge-base", effectiveBase, "HEAD")
		diffBase := effectiveBase
		if mbErr == nil && strings.TrimSpace(mbRes.Stdout) != "" {
			diffBase = strings.TrimSpace(mbRes.Stdout)
		}
		res, err := gitutil.RunGit(
			ctx,
			gitToplevel,
			"-c", "core.quotepath=false",
			"diff", "--no-ext-diff", "--no-textconv", "--no-color",
			"--name-only", "-z",
			diffBase+"..HEAD",
			"--",
			scope,
		)
		if err != nil {
			return nil, &SweepPrepError{
				Msg: fmt.Sprintf("unable to collect changed files for audit (%s..HEAD): %s",
					prescreens.RedactSecretsInText(diffBase),
					gitutil.FormatGitErrDetail(err, res.Stderr)),
				Err: err,
			}
		}
		for _, raw := range strings.Split(res.Stdout, "\x00") {
			if raw == "" {
				continue
			}
			rel, inside := prescreens.ToRepoRel(raw, repoSubpath, caseInsensitive)
			if inside && rel != "" {
				rawPaths = append(rawPaths, rel)
			}
		}
	}

	seen := make(map[string]bool, len(rawPaths))
	out := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		rel, ok := normalizeSafeAuditRelPath(raw)
		if !ok {
			continue
		}
		if !isDocsClarity && prescreens.IsPathExempt(rel, exemptPatterns) {
			continue
		}
		if scopeMode == "scope" {
			matched := false
			for _, pat := range scopeGlobs {
				if gitutil.MatchAuditPathPattern(rel, pat, caseInsensitive) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if isDocsClarity && !skills.IsUserFacingDocPath(rel, customDocGlobs, caseInsensitive) {
			continue
		}
		key := rel
		if caseInsensitive {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, rel)
	}
	sort.Strings(out)
	return out, nil
}

func packAuditLanes(
	root string,
	files []string,
	laneMaxBytes int,
	rubricSHA256 string,
	specSHA256 string,
) []sweepreceipt.AuditLaneRecord {
	if len(files) == 0 {
		return []sweepreceipt.AuditLaneRecord{}
	}
	type fileMeta struct {
		relPath   string
		subsystem string
		size      int
		hash      string
	}
	bySub := make(map[string][]fileMeta)
	for _, rel := range files {
		content, ok := readSafeAuditFile(root, rel)
		if !ok {
			continue
		}
		fm := fileMeta{
			relPath:   rel,
			subsystem: multiLaneSubsystemKey(rel),
			size:      len(content),
			hash:      sha256HexString(content),
		}
		bySub[fm.subsystem] = append(bySub[fm.subsystem], fm)
	}
	subs := make([]string, 0, len(bySub))
	for s := range bySub {
		sort.Slice(bySub[s], func(i, j int) bool { return bySub[s][i].relPath < bySub[s][j].relPath })
		subs = append(subs, s)
	}
	sort.Strings(subs)

	var lanes []sweepreceipt.AuditLaneRecord
	var curFiles []string
	curSubs := make(map[string]bool)
	curHashes := make(map[string]string)
	curBytes := 0
	curOversized := false

	flush := func() {
		if len(curFiles) == 0 {
			return
		}
		slices.Sort(curFiles)
		subList := make([]string, 0, len(curSubs))
		for s := range curSubs {
			subList = append(subList, s)
		}
		sort.Strings(subList)
		lanes = append(lanes, sweepreceipt.AuditLaneRecord{
			LaneID:     fmt.Sprintf("lane-%02d", len(lanes)+1),
			Subsystems: subList,
			Files:      curFiles,
			TotalBytes: curBytes,
			Oversized:  curOversized,
			LaneHash:   sweepreceipt.ComputeAuditLaneHash(curHashes, rubricSHA256, specSHA256),
			Status:     sweepreceipt.AuditLaneStatusPending,
		})
		curFiles = nil
		curSubs = make(map[string]bool)
		curHashes = make(map[string]string)
		curBytes = 0
		curOversized = false
	}

	for _, sub := range subs {
		for _, fm := range bySub[sub] {
			if fm.size > laneMaxBytes {
				flush()
				singleHashes := map[string]string{fm.relPath: fm.hash}
				lanes = append(lanes, sweepreceipt.AuditLaneRecord{
					LaneID:     fmt.Sprintf("lane-%02d", len(lanes)+1),
					Subsystems: []string{fm.subsystem},
					Files:      []string{fm.relPath},
					TotalBytes: fm.size,
					Oversized:  true,
					LaneHash:   sweepreceipt.ComputeAuditLaneHash(singleHashes, rubricSHA256, specSHA256),
					Status:     sweepreceipt.AuditLaneStatusPending,
				})
				continue
			}
			if curBytes > 0 && curBytes+fm.size > laneMaxBytes {
				flush()
			}
			curFiles = append(curFiles, fm.relPath)
			curSubs[fm.subsystem] = true
			curHashes[fm.relPath] = fm.hash
			curBytes += fm.size
		}
	}
	flush()
	if lanes == nil {
		return []sweepreceipt.AuditLaneRecord{}
	}
	return lanes
}

// PrepareAudit executes an iterative blind-audit preparation pass: resolves
// rubric and scope, packs deterministic disjoint lanes with SHA-256 hashes,
// upserts the persistent audit session for carry-forward tracking, and renders
// (and optionally writes) the blind audit bundle.
func PrepareAudit(ctx context.Context, opts AuditPrepOptions) (*AuditPrepResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseSet := strings.TrimSpace(opts.BaseRef) != ""
	scopeSet := len(opts.ScopeGlobs) > 0
	modesSet := 0
	if baseSet {
		modesSet++
	}
	if scopeSet {
		modesSet++
	}
	if opts.Baseline {
		modesSet++
	}
	if modesSet > 1 {
		return nil, &SweepPrepError{Msg: "cannot combine --base, --scope, and --baseline (mutually exclusive)"}
	}

	root, err := resolveSweepRepoRoot(opts.RepoRoot, opts.ResolveOpts.Env, opts.ResolveOpts.Platform)
	if err != nil {
		return nil, err
	}
	resolvedHome, err := resolveOptionalHomeDir(opts.ResolveOpts.HomeDir, opts.ResolveOpts.Env, opts.ResolveOpts.Platform)
	if err != nil {
		return nil, err
	}
	resolvedCfg, err := config.ResolveWithSources(ctx, root, config.LoadOptions{
		HomeDir:  resolvedHome,
		Env:      opts.ResolveOpts.Env,
		Platform: opts.ResolveOpts.Platform,
	})
	if err != nil {
		return nil, err
	}
	cfg := resolvedCfg.Config
	if cfg.Mode == config.ModeExcluded {
		return &AuditPrepResult{
			OK:            true,
			Mode:          config.ModeExcluded,
			ScopePatterns: []string{},
			Lanes:         []sweepreceipt.AuditLaneRecord{},
		}, nil
	}

	rubricName, rubricKey, rubricText, rubricSHA256, _, err := readRubricBoundedWithEnv(root, opts.Rubric, opts.ResolveOpts.Env, opts.ResolveOpts.Platform)
	if err != nil {
		return nil, err
	}

	gitToplevel, topErr := gitutil.RepoRoot(ctx, root)
	if topErr != nil {
		return nil, &SweepPrepError{
			Msg: fmt.Sprintf("unable to locate git repository root: %s", prescreens.RedactSecretsInText(topErr.Error())),
			Err: topErr,
		}
	}
	if realTop, rerr := filepath.EvalSymlinks(gitToplevel); rerr == nil {
		gitToplevel = realTop
	}
	repoSubpath := ""
	if rel, rerr := filepath.Rel(gitToplevel, root); rerr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		repoSubpath = filepath.ToSlash(rel)
	}
	scope := "."
	if repoSubpath != "" {
		scope = repoSubpath
	}
	caseInsensitive := gitutil.IsGitIgnorecase(ctx, gitToplevel)

	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		if !gitutil.HasGitDirEnvOverride() {
			_, branch = gitutil.ResolveCurrentBranchPureFS(gitToplevel)
		}
		if branch == "" {
			brRes, brErr := gitutil.RunGit(ctx, gitToplevel, "symbolic-ref", "--short", "HEAD")
			if brErr != nil || strings.TrimSpace(brRes.Stdout) == "" {
				return nil, &SweepPrepError{
					Msg: "detached HEAD detected; pass --branch <name> to specify a branch explicitly",
					Err: brErr,
				}
			}
			branch = strings.TrimSpace(brRes.Stdout)
		}
	}
	if err := sweepreceipt.ValidateBranchName(branch); err != nil {
		return nil, &SweepPrepError{
			Msg: prescreens.RedactSecretsInText(err.Error()),
			Err: err,
		}
	}
	headSHA := ""
	if h, hErr := gitutil.HeadSHA(ctx, gitToplevel); hErr == nil {
		headSHA = h
	}
	effectiveBase := strings.TrimSpace(opts.BaseRef)
	if effectiveBase == "" {
		effectiveBase = cfg.Git.DefaultBranch
	}
	if effectiveBase == "" {
		effectiveBase = "main"
	}
	effectiveBase, err = validateBaseRef(effectiveBase, "base")
	if err != nil {
		return nil, err
	}

	isDocsClarity := rubricKey == "docs-clarity"
	scopeMode := "diff"
	scopePatterns := []string{}
	switch {
	case opts.Baseline:
		scopeMode = "baseline"
	case scopeSet:
		scopeMode = "scope"
		scopePatterns = append(scopePatterns, opts.ScopeGlobs...)
	case isDocsClarity:
		scopeMode = "docs-clarity"
	}

	exemptPatterns := prescreens.NormalizeExemptPatterns(cfg.Bar.ExemptReviewFiles)
	candidates, err := collectAuditCandidateFiles(
		ctx,
		root,
		gitToplevel,
		scope,
		repoSubpath,
		effectiveBase,
		scopeMode,
		isDocsClarity,
		scopePatterns,
		exemptPatterns,
		cfg.Bar.DocsClarityAuditPaths,
		caseInsensitive,
	)
	if err != nil {
		return nil, err
	}

	var (
		specSHA256   string
		specMarkdown string
	)
	if rubricKey == "spec-conformance" {
		archSpec, sErr := resolveArchitectSpecForSweep(root, cfg.Mode, branch, resolvedHome, false, SweepOptions{
			ArchSpecPath: opts.ArchSpecPath,
			Env:          opts.ResolveOpts.Env,
			Platform:     opts.ResolveOpts.Platform,
		})
		if sErr != nil {
			return nil, sErr
		}
		if archSpec != nil && archSpec.Present {
			specSHA256 = archSpec.SpecSHA256
			specMarkdown = archSpec.Content
		}
	}

	var ctxTokPtr, maxBytesPtr *int
	if opts.ContextTokens > 0 {
		ctxTokPtr = Int(opts.ContextTokens)
	}
	if opts.MaxBytes > 0 {
		maxBytesPtr = Int(opts.MaxBytes)
	}
	tokens, _, err := ResolveEffectiveContextTokens(cfg, SweepOptions{ContextTokens: ctxTokPtr, Env: opts.ResolveOpts.Env, Platform: opts.ResolveOpts.Platform})
	if err != nil {
		return nil, err
	}
	laneMaxBytes, _, err := ResolveMultiLaneThresholds(tokens, maxBytesPtr)
	if err != nil {
		return nil, err
	}

	lanes := packAuditLanes(root, candidates, laneMaxBytes, rubricSHA256, specSHA256)

	resolveOpts := opts.ResolveOpts
	if resolveOpts.HomeDir == "" {
		resolveOpts.HomeDir = resolvedHome
	}
	session, sessionPath, err := sweepreceipt.UpsertAuditSession(ctx, root, cfg.Mode, resolveOpts, sweepreceipt.AuditSession{
		Branch:        branch,
		BaseRef:       effectiveBase,
		HeadSHA:       headSHA,
		Rubric:        rubricName,
		RubricKey:     rubricKey,
		RubricSHA256:  rubricSHA256,
		SpecSHA256:    specSHA256,
		ScopeMode:     scopeMode,
		ScopePatterns: scopePatterns,
		Lanes:         lanes,
	})
	if err != nil {
		return nil, &SweepPrepError{
			Msg: fmt.Sprintf("unable to persist audit session: %s", prescreens.RedactSecretsInText(err.Error())),
			Err: err,
		}
	}

	pending, carried, clean, findingsCount, _ := sweepreceipt.CountAuditLaneStatuses(session.Lanes)

	res := &AuditPrepResult{
		OK:                  true,
		Mode:                cfg.Mode,
		RepoRoot:            root,
		Branch:              session.Branch,
		BaseRef:             session.BaseRef,
		HeadSHA:             session.HeadSHA,
		Rubric:              session.Rubric,
		RubricKey:           session.RubricKey,
		RubricSHA256:        session.RubricSHA256,
		SpecSHA256:          session.SpecSHA256,
		ScopeMode:           session.ScopeMode,
		ScopePatterns:       session.ScopePatterns,
		Round:               session.Round,
		Converged:           session.Converged,
		SessionPath:         sessionPath,
		TotalLanes:          len(session.Lanes),
		PendingLanes:        pending,
		CarriedForwardLanes: carried,
		CleanLanes:          clean,
		FindingsLanes:       findingsCount,
		Lanes:               session.Lanes,
	}

	if isDocsClarity {
		res.BundleMarkdown = RenderDocsClarityAuditBundle(root, res, rubricText)
	} else {
		res.BundleMarkdown = RenderAuditBundle(res, rubricText, specMarkdown)
	}

	if strings.TrimSpace(opts.OutPath) != "" {
		written, werr := writeBundleSafely(opts.OutPath, root, res.BundleMarkdown, opts.ResolveOpts.Env, opts.ResolveOpts.Platform)
		if werr != nil {
			return nil, werr
		}
		res.BundlePath = written
	}

	return res, nil
}
