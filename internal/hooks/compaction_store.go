package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

const (
	compactionStoreSubdir              = "compaction"
	compactionTruncateMarker           = "\n<truncated "
	maxCoordinatorInlineUserDirectives = 4   // newest 4 directives inline; full 16 preserved in .md/.json ledger
	maxCoordinatorInlineAdhocMessages  = 4   // newest 4 ad-hoc messages inline; full 16 preserved in .md/.json ledger
	maxCoordinatorInlineObservedLanes  = 8   // newest 8 spawns inline; full 24 preserved in .md/.json ledger
	maxCoordinatorInlineItemBytes      = 180 // bounded inline bullet excerpt for directives/ad-hoc; full 512B/300B preserved in .md/.json
)

type persistedSubagentUnit struct {
	prompt          string
	domain          string
	specialistSkill string
	workerRoleLabel string
	model           string
	effort          string
}

func isCompactionHookDisabled(env map[string]string) bool {
	return strings.TrimSpace(lookupEnv(env, EnvDisableCompactionHook)) == "1"
}

func compactionNow(nowFn func() time.Time) time.Time {
	if nowFn != nil {
		return nowFn().UTC()
	}
	return time.Now().UTC()
}

func isSafeCompactionFilename(name string) bool {
	return name != "" && name != "." && !strings.ContainsAny(name, `/\`) && !strings.ContainsRune(name, 0) && !strings.Contains(name, "..")
}

func resolveActiveHookRepoConfig(
	ctx context.Context,
	rawRepoRoot string,
	provided *config.Config,
	resolveOpts config.ResolveOptions,
	skipGitContext bool,
) (outCtx context.Context, cfg *config.Config, resolvedRepo string, excluded bool, err error) {
	effectiveRepoRoot := strings.TrimSpace(rawRepoRoot)
	if provided == nil && effectiveRepoRoot != "" {
		if found, ferr := config.FindRepoRootWithEnv(effectiveRepoRoot, resolveOpts.Env, resolveOpts.Platform); ferr == nil && found != "" {
			effectiveRepoRoot = found
		}
	}
	outCtx, cfg, excluded, err = prepareHookConfig(ctx, effectiveRepoRoot, provided, resolveOpts, skipGitContext)
	if err != nil || excluded {
		return outCtx, cfg, effectiveRepoRoot, excluded, err
	}
	resolvedRepo, err = resolveHookRepoRoot(effectiveRepoRoot, resolveOpts.Env, resolveOpts.Platform)
	if err != nil {
		return outCtx, cfg, "", false, err
	}
	return outCtx, cfg, resolvedRepo, false, nil
}

func resolveCompactionStoreRepo(resolvedRepo string, cfg *config.Config) (storeRepo, gitRoot, branch string, ok bool) {
	gitRoot, branch = sweepreceipt.ResolveCurrentBranchPureFS(resolvedRepo)
	if cfg != nil && cfg.Mode == config.ModeGlobal && gitRoot == "" {
		return "", "", "", false
	}
	storeRepo = resolvedRepo
	if cfg != nil && cfg.Mode == config.ModeGlobal && gitRoot != "" {
		storeRepo = gitRoot
	}
	return storeRepo, gitRoot, branch, true
}

func resolveCompactionStoreDir(storeRepo string, resolveOpts config.ResolveOptions) (string, error) {
	extDir, err := config.ExternalStateDir(storeRepo, resolveOpts)
	if err != nil {
		return "", err
	}
	return filepath.Join(extDir, compactionStoreSubdir), nil
}

func ensureCompactionStoreDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return newHooksError("compaction store directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrapHooksError(err, "create compaction store directory %q: %s", prescreens.RedactSecretsInText(dir), prescreens.RedactSecretsInText(err.Error()))
	}
	return nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func compactionSlug(raw string, maxLen int) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastDash := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlphaNum {
			b.WriteByte(c)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if maxLen > 0 && b.Len() >= maxLen {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func compactionBranchKey(branch, convID string) string {
	trimmedBranch := strings.TrimSpace(branch)
	if trimmedBranch != "" && !strings.EqualFold(trimmedBranch, "HEAD") {
		slug := compactionSlug(trimmedBranch, 32)
		if slug == "" {
			slug = "branch"
		}
		return slug + "-" + sha256Hex(trimmedBranch)[:12]
	}
	trimmedConv := strings.TrimSpace(convID)
	if trimmedConv != "" {
		return "detached-" + sha256Hex(trimmedConv)[:12]
	}
	return "default"
}

func compactionCursorKey(convID string) string {
	return sha256Hex(strings.TrimSpace(convID))[:16]
}

func compactionCursorPath(dir, convID string) string {
	return filepath.Join(dir, "cursor-"+compactionCursorKey(convID)+".json")
}

func coordinatorLedgerPaths(dir, branchKey string) (jsonPath, mdPath string) {
	return filepath.Join(dir, "coordinator-"+branchKey+".json"),
		filepath.Join(dir, "coordinator-"+branchKey+".md")
}

func subagentLedgerPaths(dir, ledgerID string) (jsonPath, mdPath string) {
	return filepath.Join(dir, "subagent-"+ledgerID+".json"),
		filepath.Join(dir, "subagent-"+ledgerID+".md")
}

func subagentFollowupPaths(dir, convID string) (jsonPath, mdPath string) {
	key := compactionCursorKey(convID)
	return filepath.Join(dir, "followup-"+key+".json"),
		filepath.Join(dir, "followup-"+key+".md")
}

// truncateUTF8Bytes returns a valid UTF-8 prefix of s of at most maxBytes bytes.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		return ""
	}
	return s[:cut]
}

// normalizeCompactionPrompt normalizes line endings, splits before any
// transcript truncation marker, and collapses whitespace runs.
func normalizeCompactionPrompt(raw string) (normalized, prefix string, truncated bool) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if idx := strings.Index(s, compactionTruncateMarker); idx >= 0 {
		s = s[:idx]
		truncated = true
	}
	normalized = strings.Join(strings.Fields(s), " ")
	prefix = truncateUTF8Bytes(normalized, CompactionPromptPrefixBytes)
	return normalized, prefix, truncated
}

// hashCompactionPrompt computes full and bounded-prefix SHA-256 hashes over
// the normalized prompt text. fullSHA is empty when the input was truncated.
func hashCompactionPrompt(raw string) (fullSHA, prefixSHA string, prefixLen int, truncated bool) {
	normalized, prefix, trunc := normalizeCompactionPrompt(raw)
	truncated = trunc
	if !trunc && normalized != "" {
		fullSHA = sha256Hex(normalized)
	}
	if prefix != "" {
		prefixSHA = sha256Hex(prefix)
		prefixLen = len(prefix)
	}
	return fullSHA, prefixSHA, prefixLen, truncated
}

func redactCompactionFileError(err error) error {
	if err == nil {
		return nil
	}
	var tooLarge *fsutil.FileTooLargeError
	if errors.As(err, &tooLarge) {
		return &fsutil.FileTooLargeError{
			Path:     prescreens.RedactSecretsInText(tooLarge.Path),
			MaxBytes: tooLarge.MaxBytes,
		}
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return &os.PathError{
			Op:   pathErr.Op,
			Path: prescreens.RedactSecretsInText(pathErr.Path),
			Err:  pathErr.Err,
		}
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return &os.LinkError{
			Op:  linkErr.Op,
			Old: prescreens.RedactSecretsInText(linkErr.Old),
			New: prescreens.RedactSecretsInText(linkErr.New),
			Err: linkErr.Err,
		}
	}
	return wrapHooksError(err, "%s", prescreens.RedactSecretsInText(err.Error()))
}

func readRegularCompactionFile(path string, maxBytes int64) ([]byte, error) {
	if isLink, err := fsutil.IsSymlinkOrJunction(path); err != nil {
		return nil, redactCompactionFileError(err)
	} else if isLink {
		return nil, fsutil.ErrSymlinkOrJunction
	}
	b, err := fsutil.ReadBytesBounded(path, maxBytes)
	if err != nil {
		return nil, redactCompactionFileError(err)
	}
	return b, nil
}

func writeCompactionFileAtomic(path string, data []byte) error {
	if isLink, err := fsutil.IsSymlinkOrJunction(path); err == nil && isLink {
		return fsutil.ErrSymlinkOrJunction
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return redactCompactionFileError(err)
	}
	if int64(len(data)) > MaxCompactionLedgerBytes {
		return &fsutil.FileTooLargeError{Path: prescreens.RedactSecretsInText(path), MaxBytes: MaxCompactionLedgerBytes}
	}
	if err := fsutil.WriteFileAtomic(path, data, 0o600); err != nil {
		return redactCompactionFileError(err)
	}
	return nil
}

func readRegularCompactionDirEntry(path string, de os.DirEntry, maxBytes int64) ([]byte, error) {
	if de != nil {
		dt := de.Type()
		if dt&os.ModeSymlink != 0 {
			return nil, fsutil.ErrSymlinkOrJunction
		}
		if dt.IsRegular() {
			b, err := fsutil.ReadBytesBounded(path, maxBytes)
			if err != nil {
				return nil, redactCompactionFileError(err)
			}
			return b, nil
		}
		if dt != 0 {
			return nil, newHooksError("compaction entry %q is not a regular file", prescreens.RedactSecretsInText(path))
		}
	}
	return readRegularCompactionFile(path, maxBytes)
}

func readCompactionJSON[T any](path string) (T, bool) {
	var zero T
	data, err := readRegularCompactionFile(path, MaxCompactionLedgerBytes)
	if err != nil {
		return zero, false
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return zero, false
	}
	return v, true
}

func writeCompactionLedgerPair(jsonPath, mdPath string, marshaler json.Marshaler, md string) error {
	jsonBytes, err := marshaler.MarshalJSON()
	if err != nil {
		return err
	}
	if err := writeCompactionFileAtomic(jsonPath, append(jsonBytes, '\n')); err != nil {
		return err
	}
	return writeCompactionFileAtomic(mdPath, []byte(md))
}

func parseCompactionTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func loadCompactionCursor(dir, convID string) (CompactionCursor, bool) {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(convID) == "" {
		return CompactionCursor{}, false
	}
	return readCompactionJSON[CompactionCursor](compactionCursorPath(dir, convID))
}

func saveCompactionCursor(dir string, cur CompactionCursor, now time.Time) error {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(cur.ConversationID) == "" {
		return nil
	}
	if err := ensureCompactionStoreDir(dir); err != nil {
		return err
	}
	cur.SchemaVersion = CompactionCursorSchemaVersion
	cur.UpdatedAt = now.UTC().Format(time.RFC3339Nano)
	data, err := cur.MarshalJSON()
	if err != nil {
		return err
	}
	if err := writeCompactionFileAtomic(compactionCursorPath(dir, cur.ConversationID), append(data, '\n')); err != nil {
		return err
	}
	pruneCompactionStore(dir, now)
	return nil
}

func formatSubagentLedgerMarkdown(rec SubagentLedgerRecord) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	b.WriteString("# Maldrek Subagent Task Ledger\n\n")
	fmt.Fprintf(&b, "- **Ledger ID:** %s\n", mdutil.FormatInlineCode(red.LedgerID))
	fmt.Fprintf(&b, "- **Domain:** %s | **Role Label:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.Domain)),
		mdutil.FormatInlineCode(valueOrDash(red.WorkerRoleLabel)))
	fmt.Fprintf(&b, "- **Specialist Skill:** %s\n", mdutil.FormatInlineCode(valueOrDash(red.SpecialistSkill)))
	fmt.Fprintf(&b, "- **Model:** %s | **Harness:** %s | **Tool:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.Model)),
		mdutil.FormatInlineCode(valueOrDash(red.Harness)),
		mdutil.FormatInlineCode(valueOrDash(red.ToolName)))
	fmt.Fprintf(&b, "- **Parent Conversation:** %s | **Branch:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.ParentConversationID)),
		mdutil.FormatInlineCode(valueOrDash(red.Branch)))
	fmt.Fprintf(&b, "- **Created At:** %s | **Prompt SHA-256:** %s\n\n",
		mdutil.FormatInlineCode(red.CreatedAt),
		mdutil.FormatInlineCode(valueOrDash(red.PromptSHA256)))
	b.WriteString("## Assigned Task Brief (Bounded Excerpt)\n\n")
	b.WriteString(mdutil.RenderFencedBlock(red.PromptExcerpt, "text"))
	b.WriteByte('\n')
	return b.String()
}

func formatStandingCoordinatorInvariantsMarkdown() string {
	return "## Standing Coordinator Invariants & Hard Blockers\n" +
		"1. **Comprehensive, Complete, & Exhaustive Within Scope:** Zero sampling, zero early stopping; shard large audits/reviews/coding passes into disjoint zero-compaction lanes with slice-only contracts.\n" +
		"2. **Exact `tier_map` Primary Model Adherence:** Read `SKILL.md` path, tier, effort, and configured `tier_map` strictly from fresh CLI output (honoring `.domains.<domain>` overrides first; never arbitrarily upgrade or downgrade below floor).\n" +
		"3. **Full Audit/Review Pass & Distinct Triage Discipline:** Run EVERY required pass (check `Missing Passes` above) fresh on Round 1 and Round 2+ code/test fix rounds; independent distinct `triage`; Round 2+ pre-commit `fix-verify` with `--siblings-checked`.\n" +
		"4. **Hard Ban #1 & #4:** Lead never edits repo files or mutates git when subagents are active; immediately re-read `maldrek-orchestrate`, `maldrek-sweep`, active `coordinator` `SKILL.md`, and this ledger, and run `maldrek hooks compact-reminder`.\n" +
		"5. **Real-Scenario Scope & Whole-Class Sibling Sweep:** Zero hostile-repo red-hat theater or self-defense bloat; enumerate every sibling sink in fix briefs (`Sibling-Class Coverage Table`).\n"
}

func formatStandingCoordinatorInlineChecklist() string {
	return "### Standing Coordinator Invariants & Hard Blockers\n" +
		"- **Exhaustive Within Scope:** Zero sampling/early stopping; shard large work into disjoint lanes.\n" +
		"- **Exact `tier_map` Primary Models:** Use fresh CLI output (honor `.domains.<domain>` first; never arbitrarily upgrade/downgrade).\n" +
		"- **Full Passes & Distinct Triage:** Run every required/missing pass fresh on R1 & R2+; distinct `triage`; R2+ `fix-verify` with `--siblings-checked`.\n" +
		"- **Hard Ban #1 & #4:** Lead never edits/mutates git with subagents; re-read `maldrek-orchestrate`, `maldrek-sweep`, active `coordinator` `SKILL.md`, and this ledger.\n" +
		"- **Real-Scenario & Whole-Class Sweep:** No red-hat theater/self-defense bloat; include `Sibling-Class Coverage Table`."
}

func formatCoordinatorLedgerMarkdown(rec CoordinatorLedgerRecord) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	b.WriteString("# Maldrek Coordinator Task Ledger\n\n")
	fmt.Fprintf(&b, "- **Branch:** %s | **Base Ref:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.Branch)),
		mdutil.FormatInlineCode(valueOrDash(red.BaseRef)))
	fmt.Fprintf(&b, "- **Phase:** %s | **Round:** %d | **Plan Mode:** %s | **Commit Status:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.Phase)),
		red.Round,
		mdutil.FormatInlineCode(valueOrDash(red.PlanMode)),
		mdutil.FormatInlineCode(valueOrDash(red.CommitStatus)))
	fmt.Fprintf(&b, "- **Conversation ID:** %s | **Updated At:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.ConversationID)),
		mdutil.FormatInlineCode(red.UpdatedAt))
	if red.Goal != "" {
		fmt.Fprintf(&b, "- **Goal:** %s\n", sanitizeCompactSpecInline(red.Goal))
	}
	if red.OriginalRequest != "" {
		fmt.Fprintf(&b, "- **Original Request:** %s\n", sanitizeCompactSpecInline(red.OriginalRequest))
	}
	if red.NextRequiredStep != "" {
		fmt.Fprintf(&b, "- **Next Required Step:** %s\n", sanitizeCompactSpecInline(red.NextRequiredStep))
	}
	if red.SpecRevision > 0 {
		fmt.Fprintf(&b, "- **Architect Spec:** v%d | SHA-256 %s | %s\n",
			red.SpecRevision,
			mdutil.FormatInlineCode(valueOrDash(truncateUTF8Bytes(red.SpecSHA256, 12))),
			mdutil.FormatInlineCode(valueOrDash(red.SpecPath)))
	}
	missingText := "none"
	if len(red.MissingPasses) > 0 {
		missingText = "MISSING: " + strings.Join(red.MissingPasses, ", ")
	}
	fmt.Fprintf(&b, "- **Sweep State:** freeze=%t | receipt=%s | open_findings=%d | required=%s | completed=%s | %s\n",
		red.FreezeActive,
		mdutil.FormatInlineCode(valueOrDash(red.ReceiptStatus)),
		red.OpenFindingsCount,
		mdutil.FormatInlineCode(joinOrDash(red.RequiredPasses)),
		mdutil.FormatInlineCode(joinOrDash(red.CompletedPasses)),
		mdutil.FormatInlineCode(missingText))

	writeSection := func(heading string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n", heading)
		for _, item := range items {
			fmt.Fprintf(&b, "- %s\n", sanitizeCompactSpecInline(item))
		}
	}
	writeSection("Tier Map (Exact Primary Models)", red.TierMapSummary)
	writeSection("User Directives & Evolution", red.UserDirectives)
	writeSection("Locked Owner Decisions", red.LockedDecisions)
	writeSection("Negative Constraints (Do Not Do)", red.NegativeConstraints)
	writeSection("Workflow Tasks", red.WorkflowTasks)
	writeSection("Active Worker Lanes", red.ActiveLanes)
	writeSection("Observed Worker Spawns (Recent)", red.ObservedLanes)
	writeSection("Ad-Hoc Subagent Messages", red.AdhocMessages)
	writeSection("Milestones & Progress", red.Milestones)
	writeSection("Notes", red.Notes)
	b.WriteByte('\n')
	b.WriteString(formatStandingCoordinatorInvariantsMarkdown())
	return b.String()
}

func joinOrDash(items []string) string {
	if len(items) == 0 {
		return "-"
	}
	return strings.Join(items, ", ")
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func renderCoordinatorInlineAnchor(rec CoordinatorLedgerRecord, ledgerPath string) string {
	red := rec.RedactedCopy()
	footer := formatStandingCoordinatorInlineChecklist()
	bodyBudget := MaxCompactionInlineCoordinatorBytes - len(footer) - 2
	if bodyBudget < 256 {
		bodyBudget = MaxCompactionInlineCoordinatorBytes
	}

	var b strings.Builder
	appendLine := func(line string) bool {
		if b.Len()+len(line) > bodyBudget {
			return false
		}
		b.WriteString(line)
		return true
	}

	if ledgerPath != "" {
		appendLine(fmt.Sprintf("- **Ledger Path:** %s\n", mdutil.FormatInlineCode(sanitizeCompactSpecInline(ledgerPath))))
	}
	if red.Goal != "" {
		appendLine(fmt.Sprintf("- **Goal:** %s\n", sanitizeCompactSpecInline(red.Goal)))
	}
	if red.Phase != "" || red.Round > 0 || red.CommitStatus != "" {
		appendLine(fmt.Sprintf("- **Phase:** %s | **Round:** %d | **Commit:** %s\n",
			mdutil.FormatInlineCode(valueOrDash(red.Phase)),
			red.Round,
			mdutil.FormatInlineCode(valueOrDash(red.CommitStatus))))
	}
	if red.NextRequiredStep != "" {
		appendLine(fmt.Sprintf("- **Next:** %s\n", sanitizeCompactSpecInline(red.NextRequiredStep)))
	}
	if red.SpecRevision > 0 {
		appendLine(fmt.Sprintf("- **Architect Spec:** v%d (%s)\n",
			red.SpecRevision,
			mdutil.FormatInlineCode(valueOrDash(red.SpecPath))))
	}
	if len(red.MissingPasses) > 0 {
		appendLine(fmt.Sprintf("- **Sweep:** freeze=%t | receipt=%s | open_findings=%d | MISSING: %s\n",
			red.FreezeActive,
			mdutil.FormatInlineCode(valueOrDash(red.ReceiptStatus)),
			red.OpenFindingsCount,
			strings.Join(red.MissingPasses, ", ")))
	} else if red.ReceiptStatus != "" || red.FreezeActive || red.OpenFindingsCount > 0 {
		appendLine(fmt.Sprintf("- **Sweep:** freeze=%t | receipt=%s | open_findings=%d\n",
			red.FreezeActive,
			mdutil.FormatInlineCode(valueOrDash(red.ReceiptStatus)),
			red.OpenFindingsCount))
	}

	truncated := false
	omittedInlineExcerpt := false
	formatBulletText := func(raw string, maxItemBytes int) string {
		s := sanitizeCompactSpecInline(raw)
		if maxItemBytes > 3 && len(s) > maxItemBytes {
			omittedInlineExcerpt = true
			return truncateUTF8Bytes(s, maxItemBytes-3) + "..."
		}
		return s
	}
	writeBullets := func(label string, items []string, newestTail bool, maxItemBytes int) {
		if len(items) == 0 || truncated {
			return
		}
		header := fmt.Sprintf("- **%s:**\n", label)
		rem := bodyBudget - b.Len() - len(header)
		if rem <= 0 {
			truncated = true
			return
		}
		if newestTail {
			// Single O(K) backwards linear scan preserving chronological display.
			chosen := make([]string, 0, len(items))
			used := 0
			for i := len(items) - 1; i >= 0; i-- {
				line := fmt.Sprintf("  - %s\n", formatBulletText(items[i], maxItemBytes))
				if used+len(line) > rem {
					break
				}
				chosen = append(chosen, line)
				used += len(line)
			}
			if len(chosen) == 0 {
				const prefix = "  - "
				const suffix = "...\n"
				avail := rem - len(prefix) - len(suffix)
				if avail <= 0 {
					truncated = true
					return
				}
				trunc := truncateUTF8Bytes(sanitizeCompactSpecInline(items[len(items)-1]), avail)
				if trunc == "" {
					truncated = true
					return
				}
				b.WriteString(header)
				b.WriteString(prefix)
				b.WriteString(trunc)
				b.WriteString(suffix)
				truncated = true
				return
			}
			if len(chosen) < len(items) {
				truncated = true
			}
			b.WriteString(header)
			for i := len(chosen) - 1; i >= 0; i-- {
				b.WriteString(chosen[i])
			}
			return
		}
		firstLine := fmt.Sprintf("  - %s\n", formatBulletText(items[0], maxItemBytes))
		if len(firstLine) > rem {
			truncated = true
			return
		}
		b.WriteString(header)
		b.WriteString(firstLine)
		for _, item := range items[1:] {
			line := fmt.Sprintf("  - %s\n", formatBulletText(item, maxItemBytes))
			if !appendLine(line) {
				truncated = true
				return
			}
		}
	}

	omittedOlderDirectives := len(red.UserDirectives) > maxCoordinatorInlineUserDirectives
	inlineUserDirectives := capNewestSlice(red.UserDirectives, maxCoordinatorInlineUserDirectives)
	omittedOlderAdhoc := len(red.AdhocMessages) > maxCoordinatorInlineAdhocMessages
	inlineAdhocMessages := capNewestSlice(red.AdhocMessages, maxCoordinatorInlineAdhocMessages)
	omittedOlderSpawns := len(red.ObservedLanes) > maxCoordinatorInlineObservedLanes
	inlineObservedLanes := capNewestSlice(red.ObservedLanes, maxCoordinatorInlineObservedLanes)

	writeBullets("User Directives", inlineUserDirectives, true, maxCoordinatorInlineItemBytes)
	writeBullets("Locked Owner Decisions", red.LockedDecisions, false, 0)
	writeBullets("Negative Constraints", red.NegativeConstraints, false, 0)
	writeBullets("Workflow Tasks", red.WorkflowTasks, false, 0)
	writeBullets("Active Worker Lanes", red.ActiveLanes, false, 0)
	writeBullets("Milestones", red.Milestones, false, 0)
	writeBullets("Ad-Hoc Subagent Messages", inlineAdhocMessages, true, maxCoordinatorInlineItemBytes)
	writeBullets("Recent Observed Worker Spawns", inlineObservedLanes, true, 0)
	writeBullets("Notes", red.Notes, false, 0)

	if truncated || omittedOlderDirectives || omittedOlderAdhoc || omittedOlderSpawns || omittedInlineExcerpt {
		marker := "  - ...(truncated; read ledger path for full details)\n"
		if b.Len()+len(marker) <= bodyBudget {
			b.WriteString(marker)
		} else if bodyBudget > len(marker) {
			head := truncateUTF8Bytes(b.String(), bodyBudget-len(marker))
			b.Reset()
			b.WriteString(head)
			if !strings.HasSuffix(head, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(marker)
		}
	}

	body := strings.TrimRight(b.String(), "\n")
	if body == "" {
		return truncateUTF8Bytes(footer, MaxCompactionInlineCoordinatorBytes)
	}
	out := body + "\n\n" + footer
	if len(out) > MaxCompactionInlineCoordinatorBytes {
		maxBody := MaxCompactionInlineCoordinatorBytes - len(footer) - 2
		if maxBody <= 0 {
			return truncateUTF8Bytes(footer, MaxCompactionInlineCoordinatorBytes)
		}
		body = truncateUTF8Bytes(body, maxBody)
		out = strings.TrimRight(body, "\n") + "\n\n" + footer
	}
	return out
}

func formatSubagentFollowupMarkdown(rec SubagentFollowupRecord) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	b.WriteString("# Maldrek Subagent Ad-Hoc Follow-Up Directives\n\n")
	fmt.Fprintf(&b, "- **Recipient Conversation:** %s | **Branch:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.RecipientConversationID)),
		mdutil.FormatInlineCode(valueOrDash(red.Branch)))
	fmt.Fprintf(&b, "- **Updated At:** %s\n\n", mdutil.FormatInlineCode(red.UpdatedAt))
	for _, entry := range red.Entries {
		fmt.Fprintf(&b, "- [%s] (from %s): %s\n",
			mdutil.FormatInlineCode(valueOrDash(entry.Timestamp)),
			mdutil.FormatInlineCode(valueOrDash(entry.SenderConversationID)),
			sanitizeCompactSpecInline(entry.MessageExcerpt))
	}
	return b.String()
}

func renderSubagentFollowupBlock(followup *SubagentFollowupRecord, followupPath string, maxBytes int) string {
	if followup == nil || len(followup.Entries) == 0 || maxBytes <= 0 {
		return ""
	}
	red := followup.RedactedCopy()
	var hb strings.Builder
	hb.WriteString("### Ad-Hoc Follow-Up Directives\n")
	if followupPath != "" {
		fmt.Fprintf(&hb, "- **Follow-Up Path:** %s\n", mdutil.FormatInlineCode(sanitizeCompactSpecInline(followupPath)))
	}
	header := hb.String()
	rem := maxBytes - len(header)
	if rem <= 0 {
		return ""
	}
	formatTS := func(raw string) string {
		if len(raw) > 20 {
			return truncateUTF8Bytes(raw, 19) + "Z"
		}
		return valueOrDash(raw)
	}
	chosen := make([]string, 0, len(red.Entries))
	used := 0
	for i := len(red.Entries) - 1; i >= 0; i-- {
		entry := red.Entries[i]
		line := fmt.Sprintf("- [%s] %s\n",
			formatTS(entry.Timestamp),
			sanitizeCompactSpecInline(entry.MessageExcerpt))
		if used+len(line) > rem {
			break
		}
		chosen = append(chosen, line)
		used += len(line)
	}
	if len(chosen) == 0 {
		newest := red.Entries[len(red.Entries)-1]
		prefix := fmt.Sprintf("- [%s] ", formatTS(newest.Timestamp))
		const suffix = "...\n"
		avail := rem - len(prefix) - len(suffix)
		if avail <= 0 {
			return ""
		}
		trunc := truncateUTF8Bytes(sanitizeCompactSpecInline(newest.MessageExcerpt), avail)
		if trunc == "" {
			return ""
		}
		return strings.TrimRight(header+prefix+trunc+suffix, "\n")
	}
	var b strings.Builder
	b.WriteString(header)
	for i := len(chosen) - 1; i >= 0; i-- {
		b.WriteString(chosen[i])
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderSubagentInlineAnchor(rec SubagentLedgerRecord, ledgerPath string, followup *SubagentFollowupRecord, followupPath string) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	if ledgerPath != "" {
		fmt.Fprintf(&b, "- **Ledger Path:** %s\n", mdutil.FormatInlineCode(sanitizeCompactSpecInline(ledgerPath)))
	}
	if red.Domain != "" || red.WorkerRoleLabel != "" {
		fmt.Fprintf(&b, "- **Domain:** %s | **Role Label:** %s\n",
			mdutil.FormatInlineCode(valueOrDash(red.Domain)),
			mdutil.FormatInlineCode(valueOrDash(red.WorkerRoleLabel)))
	}
	if red.SpecialistSkill != "" {
		fmt.Fprintf(&b, "- **Specialist Skill:** %s\n", mdutil.FormatInlineCode(red.SpecialistSkill))
	}
	if red.Branch != "" || red.Model != "" {
		fmt.Fprintf(&b, "- **Branch:** %s | **Model:** %s\n",
			mdutil.FormatInlineCode(valueOrDash(red.Branch)),
			mdutil.FormatInlineCode(valueOrDash(red.Model)))
	}
	followupBlock := ""
	if followup != nil && len(followup.Entries) > 0 {
		followupBudget := 1200
		if rem := MaxCompactionInlineSubagentBytes - b.Len() - 2; rem < followupBudget {
			followupBudget = rem
		}
		followupBlock = renderSubagentFollowupBlock(followup, followupPath, followupBudget)
	}
	if followupBlock != "" {
		b.WriteByte('\n')
		b.WriteString(followupBlock)
		b.WriteByte('\n')
	}
	if red.PromptExcerpt != "" {
		const sectionHeader = "\n### Assigned Task Brief (Excerpt)\n"
		const lang = "text"
		avail := MaxCompactionInlineSubagentBytes - b.Len() - len(sectionHeader)
		if avail > 64 {
			excerpt := truncateUTF8Bytes(red.PromptExcerpt, avail)
			for {
				fence := mdutil.SafeBacktickFence(excerpt)
				trailingNL := 0
				if !strings.HasSuffix(excerpt, "\n") {
					trailingNL = 1
				}
				overhead := 2*len(fence) + len(lang) + 1 + trailingNL
				maxExcerpt := avail - overhead
				if maxExcerpt <= 0 {
					excerpt = ""
					break
				}
				if len(excerpt) <= maxExcerpt {
					break
				}
				excerpt = truncateUTF8Bytes(excerpt, maxExcerpt)
			}
			if excerpt != "" {
				b.WriteString(sectionHeader)
				b.WriteString(mdutil.RenderFencedBlock(excerpt, lang))
			}
		}
	}
	out := strings.TrimRight(b.String(), "\n")
	if len(out) > MaxCompactionInlineSubagentBytes {
		out = truncateUTF8Bytes(out, MaxCompactionInlineSubagentBytes)
	}
	return out
}

func mergeDedupSlice(existing, incoming []string, replace bool) []string {
	var base []string
	if !replace {
		base = existing
	}
	seen := make(map[string]bool, len(base)+len(incoming))
	out := make([]string, 0, len(base)+len(incoming))
	add := func(raw string) {
		trimmed := strings.TrimSpace(prescreens.RedactSecretsInText(raw))
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	for _, s := range base {
		add(s)
	}
	for _, s := range incoming {
		add(s)
	}
	return out
}

func loadCoordinatorLedger(dir, branchKey string) (CoordinatorLedgerRecord, string, string, bool) {
	jsonPath, mdPath := coordinatorLedgerPaths(dir, branchKey)
	rec, ok := readCompactionJSON[CoordinatorLedgerRecord](jsonPath)
	if !ok {
		return CoordinatorLedgerRecord{}, jsonPath, mdPath, false
	}
	return rec.RedactedCopy(), jsonPath, mdPath, true
}

func loadSubagentLedgerByID(dir, ledgerID string) (SubagentLedgerRecord, string, string, bool) {
	if !isSafeCompactionFilename(ledgerID) {
		return SubagentLedgerRecord{}, "", "", false
	}
	jsonPath, mdPath := subagentLedgerPaths(dir, ledgerID)
	rec, ok := readCompactionJSON[SubagentLedgerRecord](jsonPath)
	if !ok {
		return SubagentLedgerRecord{}, jsonPath, mdPath, false
	}
	return rec.RedactedCopy(), jsonPath, mdPath, true
}

func loadSubagentFollowupByConvID(dir, convID string) (SubagentFollowupRecord, string, string, bool) {
	trimmed := strings.TrimSpace(convID)
	if strings.TrimSpace(dir) == "" || trimmed == "" {
		return SubagentFollowupRecord{}, "", "", false
	}
	jsonPath, mdPath := subagentFollowupPaths(dir, trimmed)
	rec, ok := readCompactionJSON[SubagentFollowupRecord](jsonPath)
	if !ok {
		return SubagentFollowupRecord{}, jsonPath, mdPath, false
	}
	return rec.RedactedCopy(), jsonPath, mdPath, true
}

func writeSubagentFollowupFiles(
	dir string,
	rec SubagentFollowupRecord,
	now time.Time,
) (jsonPath, mdPath string, saved SubagentFollowupRecord, err error) {
	convID := strings.TrimSpace(rec.RecipientConversationID)
	key := compactionCursorKey(convID)
	jsonPath, mdPath = subagentFollowupPaths(dir, convID)
	ts := now.UTC().Format(time.RFC3339Nano)
	rec.SchemaVersion = CompactionLedgerSchemaVersion
	rec.LedgerID = key
	if rec.CreatedAt == "" {
		rec.CreatedAt = ts
	}
	rec.UpdatedAt = ts
	if len(rec.Entries) > MaxCompactionFollowupMessages {
		rec.Entries = rec.Entries[len(rec.Entries)-MaxCompactionFollowupMessages:]
	}
	saved = rec.RedactedCopy()
	if err := writeCompactionLedgerPair(jsonPath, mdPath, &saved, formatSubagentFollowupMarkdown(saved)); err != nil {
		return "", "", SubagentFollowupRecord{}, err
	}
	return jsonPath, mdPath, saved, nil
}

func writeSubagentFollowupRecord(
	dir string,
	rec SubagentFollowupRecord,
	now time.Time,
) (jsonPath, mdPath string, saved SubagentFollowupRecord, err error) {
	if err := ensureCompactionStoreDir(dir); err != nil {
		return "", "", SubagentFollowupRecord{}, err
	}
	jsonPath, mdPath, saved, err = writeSubagentFollowupFiles(dir, rec, now)
	if err != nil {
		return "", "", SubagentFollowupRecord{}, err
	}
	pruneCompactionStore(dir, now)
	return jsonPath, mdPath, saved, nil
}

func capNewestSlice(items []string, maxKeep int) []string {
	if maxKeep <= 0 || len(items) <= maxKeep {
		return items
	}
	return items[len(items)-maxKeep:]
}

func observedLaneDedupKey(line string) (baseKey, ledgerID string) {
	// Expected prefix: "[YYYY-MM-DDTHH:MM:SSZ] domain=<d> model=<m> ..."
	tsSec := ""
	rest := line
	if strings.HasPrefix(line, "[") {
		if end := strings.IndexByte(line, ']'); end > 1 {
			tsRaw := line[1:end]
			if len(tsRaw) >= 19 {
				tsSec = tsRaw[:19]
			} else {
				tsSec = tsRaw
			}
			rest = strings.TrimSpace(line[end+1:])
		}
	}
	var domain, model, currentKey string
	for _, tok := range strings.Fields(rest) {
		if k, v, ok := strings.Cut(tok, "="); ok {
			switch k {
			case "domain":
				currentKey = k
				domain = v
				continue
			case "model":
				currentKey = k
				model = v
				continue
			case "effort", "role":
				currentKey = k
				continue
			case "ledger":
				currentKey = k
				ledgerID = v
				continue
			}
		}
		switch currentKey {
		case "domain":
			domain += " " + tok
		case "model":
			model += " " + tok
		case "ledger":
			ledgerID += " " + tok
		}
	}
	if domain != "" || model != "" {
		baseKey = tsSec + "|" + domain + "|" + model
	}
	return baseKey, ledgerID
}

func formatObservedSpawnEntryLine(e sweepreceipt.ObservedSpawnEntry) string {
	ts := strings.TrimSpace(e.Timestamp)
	if len(ts) >= 19 {
		ts = ts[:19] + "Z"
	} else if ts == "" {
		ts = "-"
	}
	return sanitizeCompactSpecInline(fmt.Sprintf("[%s] domain=%s model=%s effort=%s",
		ts,
		valueOrDash(strings.TrimSpace(e.Domain)),
		valueOrDash(strings.TrimSpace(e.Model)),
		valueOrDash(strings.TrimSpace(e.ResolvedEffort)),
	))
}

func formatPersistedUnitLaneLine(u persistedSubagentUnit, ledgerID string, now time.Time) string {
	ts := now.UTC().Format("2006-01-02T15:04:05Z")
	line := fmt.Sprintf("[%s] domain=%s model=%s effort=%s role=%s",
		ts,
		valueOrDash(strings.TrimSpace(u.domain)),
		valueOrDash(strings.TrimSpace(u.model)),
		valueOrDash(strings.TrimSpace(u.effort)),
		valueOrDash(strings.TrimSpace(u.workerRoleLabel)),
	)
	if strings.TrimSpace(ledgerID) != "" {
		line += " ledger=" + strings.TrimSpace(ledgerID)
	}
	return sanitizeCompactSpecInline(line)
}

func parseObservedLaneTimestamp(line string) (time.Time, bool) {
	if !strings.HasPrefix(line, "[") {
		return time.Time{}, false
	}
	end := strings.IndexByte(line, ']')
	if end <= 1 {
		return time.Time{}, false
	}
	return parseCompactionTimestamp(line[1:end])
}

func mergeObservedLanes(existing, incoming []string, spawnEntries []sweepreceipt.ObservedSpawnEntry, maxKeep int) []string {
	type laneItem struct {
		line  string
		ts    time.Time
		hasTS bool
	}
	capHint := len(existing) + len(incoming) + len(spawnEntries)
	seenLedger := make(map[string]bool, capHint)
	bareIndexByBase := make(map[string]int, capHint)
	hasBase := make(map[string]bool, capHint)
	seenExact := make(map[string]bool, capHint)
	out := make([]laneItem, 0, capHint)

	add := func(raw string) {
		trimmed := sanitizeCompactSpecInline(strings.TrimSpace(raw))
		if trimmed == "" {
			return
		}
		baseKey, ledgerID := observedLaneDedupKey(trimmed)
		if ledgerID != "" {
			if seenLedger[ledgerID] {
				return
			}
			seenLedger[ledgerID] = true
			ts, hasTS := parseObservedLaneTimestamp(trimmed)
			if baseKey != "" {
				hasBase[baseKey] = true
				if idx, hasBare := bareIndexByBase[baseKey]; hasBare {
					out[idx] = laneItem{line: trimmed, ts: ts, hasTS: hasTS}
					delete(bareIndexByBase, baseKey)
					return
				}
			}
			out = append(out, laneItem{line: trimmed, ts: ts, hasTS: hasTS})
			return
		}
		if baseKey != "" {
			if hasBase[baseKey] {
				return
			}
			hasBase[baseKey] = true
			ts, hasTS := parseObservedLaneTimestamp(trimmed)
			bareIndexByBase[baseKey] = len(out)
			out = append(out, laneItem{line: trimmed, ts: ts, hasTS: hasTS})
			return
		}
		if seenExact[trimmed] {
			return
		}
		seenExact[trimmed] = true
		ts, hasTS := parseObservedLaneTimestamp(trimmed)
		out = append(out, laneItem{line: trimmed, ts: ts, hasTS: hasTS})
	}
	for _, s := range existing {
		add(s)
	}
	for _, e := range spawnEntries {
		if strings.TrimSpace(e.Domain) == "" {
			continue
		}
		add(formatObservedSpawnEntryLine(e))
	}
	for _, s := range incoming {
		add(s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].hasTS != out[j].hasTS {
			return !out[i].hasTS
		}
		if out[i].hasTS && out[j].hasTS {
			return out[i].ts.Before(out[j].ts)
		}
		return false
	})
	res := make([]string, len(out))
	for i, it := range out {
		res[i] = it.line
	}
	return capNewestSlice(res, maxKeep)
}

func formatTierMapSummaryLines(cfg *config.Config, filterHarnesses []string) []string {
	if cfg == nil || len(cfg.Specialists.TierMap) == 0 {
		return []string{}
	}
	filtered := skills.FilterTierMapForHarnesses(cfg.Specialists.TierMap, filterHarnesses)
	if len(filtered) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(filtered))
	for _, h := range harnesses.CanonicalIDs() {
		ht, ok := filtered[h]
		if !ok {
			continue
		}
		parts := make([]string, 0, len(config.ValidModelTiers)+len(ht.Domains))
		for _, tier := range config.ValidModelTiers {
			if models := ht.TierModels(tier); len(models) > 0 {
				parts = append(parts, tier+"="+strings.Join(models, "->"))
			}
		}
		if len(ht.Domains) > 0 {
			doms := make([]string, 0, len(ht.Domains))
			for dom := range ht.Domains {
				doms = append(doms, dom)
			}
			sort.Strings(doms)
			for _, dom := range doms {
				if models := ht.Domains[dom]; len(models) > 0 {
					parts = append(parts, "domain:"+dom+"="+strings.Join(models, "->"))
				}
			}
		}
		if len(parts) == 0 {
			continue
		}
		out = append(out, sanitizeCompactSpecInline(h+": "+strings.Join(parts, ", ")))
		if len(out) >= MaxCompactionTierMapSummaryEntries {
			break
		}
	}
	return out
}

func hydrateCoordinatorRecordPureFS(
	storeRepo, branch string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
	hints CoordinatorSnapshotHints,
	existing CoordinatorLedgerRecord,
	hasExisting bool,
	now time.Time,
) CoordinatorLedgerRecord {
	rec := existing.RedactedCopy()
	ts := now.UTC().Format(time.RFC3339Nano)
	if !hasExisting || rec.CreatedAt == "" {
		rec.CreatedAt = ts
	}
	rec.UpdatedAt = ts
	rec.SchemaVersion = CompactionLedgerSchemaVersion
	rec.Role = CompactionRoleCoordinator
	if strings.TrimSpace(branch) != "" {
		rec.Branch = strings.TrimSpace(branch)
	}
	if cid := strings.TrimSpace(hints.ConversationID); cid != "" && (rec.ConversationID == "" || hints.RefreshConversationID) {
		rec.ConversationID = cid
	}

	rawUserInput := strings.TrimSpace(hints.LastUserInput)
	if rawUserInput != "" {
		normInput, _, _ := normalizeCompactionPrompt(rawUserInput)
		inputSHA := sha256Hex(normInput)
		excerpt := truncateUTF8Bytes(sanitizeCompactSpecInline(rawUserInput), MaxCompactionOriginalRequestBytes)
		if rec.OriginalRequest == "" && excerpt != "" {
			rec.OriginalRequest = excerpt
		}
		if hints.RecordUserDirective && inputSHA != "" && rec.LastUserInputSHA256 != inputSHA {
			rec.LastUserInputSHA256 = inputSHA
			dirExcerpt := truncateUTF8Bytes(sanitizeCompactSpecInline(rawUserInput), MaxCompactionUserDirectiveBytes)
			if dirExcerpt != "" {
				entry := fmt.Sprintf("[%s] %s", now.UTC().Format("2006-01-02T15:04:05Z"), dirExcerpt)
				rec.UserDirectives = capNewestSlice(mergeDedupSlice(rec.UserDirectives, []string{entry}, false), MaxCompactionUserDirectives)
			}
		}
	}
	if rec.Goal == "" && rec.OriginalRequest != "" {
		rec.Goal = truncateUTF8Bytes(rec.OriginalRequest, 256)
	}

	// 1. Pure-FS Workflow State
	wfBoundTreeHash := ""
	guardOpts := GuardOptions{
		HomeDir:  resolveOpts.HomeDir,
		Config:   cfg,
		Env:      resolveOpts.Env,
		Platform: resolveOpts.Platform,
		Now:      hints.Now,
	}
	if strings.TrimSpace(rec.Branch) != "" && !strings.EqualFold(rec.Branch, "HEAD") && cfg != nil && cfg.EffectiveWorkflow().StateMachine != "off" {
		if wfState, wfFound, wfErr := readWorkflowStatePureFS(storeRepo, rec.Branch, cfg, guardOpts); wfErr == nil && wfFound && wfState != nil {
			rec.Phase = wfState.Phase
			rec.Round = wfState.Round
			rec.PlanMode = wfState.PlanMode
			rec.CommitStatus = wfState.CommitStatus
			rec.BaseRef = firstNonEmptyString(hints.BaseRef, wfState.BaseRef, cfg.Git.DefaultBranch, rec.BaseRef)
			rec.NextRequiredStep = sweepreceipt.DescribeWorkflowPhase(wfState, cfg).NextRequiredStep
			wfBoundTreeHash = strings.TrimSpace(wfState.BoundNonExemptTreeHash)
			tasks := make([]string, 0, len(wfState.Tasks))
			for _, tk := range wfState.Tasks {
				tasks = append(tasks, tk.ID+":"+tk.Status)
				if len(tasks) >= MaxCompactionWorkflowTasks {
					break
				}
			}
			rec.WorkflowTasks = tasks
		} else {
			rec.Round = 0
			rec.PlanMode = ""
			rec.CommitStatus = ""
			rec.NextRequiredStep = ""
			rec.WorkflowTasks = []string{}
			if rec.BaseRef == "" {
				rec.BaseRef = firstNonEmptyString(hints.BaseRef, cfg.Git.DefaultBranch)
			}
		}
	} else {
		rec.Round = 0
		rec.PlanMode = ""
		rec.CommitStatus = ""
		rec.NextRequiredStep = ""
		rec.WorkflowTasks = []string{}
		if cfg != nil && rec.BaseRef == "" {
			rec.BaseRef = firstNonEmptyString(hints.BaseRef, cfg.Git.DefaultBranch)
		}
	}

	// 2. Pure-FS Architect Spec metadata
	if cfg != nil && strings.TrimSpace(rec.Branch) != "" && !strings.EqualFold(rec.Branch, "HEAD") {
		if meta, found, serr := sweepreceipt.ReadBranchSpecMeta(storeRepo, cfg.Mode, rec.Branch, resolveOpts); serr == nil && found && meta != nil {
			rec.SpecRevision = meta.Revision
			rec.SpecSHA256 = meta.SpecSHA256
			if specDir, derr := sweepreceipt.ResolveSpecStoreDir(storeRepo, resolveOpts); derr == nil {
				if key, kerr := sweepreceipt.SpecBranchKey(rec.Branch); kerr == nil {
					rec.SpecPath = filepath.Join(specDir, key+".md")
				}
			}
		} else {
			rec.SpecRevision = 0
			rec.SpecSHA256 = ""
			rec.SpecPath = ""
		}
	} else {
		rec.SpecRevision = 0
		rec.SpecSHA256 = ""
		rec.SpecPath = ""
	}

	// 3. Pure-FS Freeze state
	freezeTreeHash := ""
	if hints.FreezeActive != nil {
		rec.FreezeActive = *hints.FreezeActive
	} else if cfg != nil {
		if fRes, ferr := sweepreceipt.ReadFreezeState(context.Background(), storeRepo, sweepreceipt.FreezeOptions{
			HomeDir:  resolveOpts.HomeDir,
			Config:   cfg,
			Env:      resolveOpts.Env,
			Platform: resolveOpts.Platform,
			Now:      hints.Now,
		}); ferr == nil && fRes != nil {
			rec.FreezeActive = fRes.Active
			if fRes.State != nil {
				freezeTreeHash = strings.TrimSpace(fRes.State.NonExemptTreeHash)
			}
		}
	}

	// 4. Pure-FS Sweep receipt & pass tracking
	if hints.CompletedPasses != nil || hints.MissingPasses != nil {
		if hints.RequiredPasses != nil {
			rec.RequiredPasses = slices.Clone(hints.RequiredPasses)
		}
		if hints.CompletedPasses != nil {
			rec.CompletedPasses = slices.Clone(hints.CompletedPasses)
		}
		if hints.MissingPasses != nil {
			rec.MissingPasses = slices.Clone(hints.MissingPasses)
		}
		if strings.TrimSpace(hints.ReceiptStatus) != "" {
			rec.ReceiptStatus = strings.TrimSpace(hints.ReceiptStatus)
		}
	} else {
		candidateTreeHash := firstNonEmptyString(hints.NonExemptTreeHash, freezeTreeHash, wfBoundTreeHash)
		if candidateTreeHash != "" && cfg != nil {
			if sr, found, rerr := sweepreceipt.ReadReceipt(storeRepo, cfg.Mode, candidateTreeHash, resolveOpts); rerr == nil && found && sr != nil {
				req := slices.Clone(sr.RequiredReviewPasses)
				completedSet := make(map[string]bool, len(sr.Stamps))
				for _, st := range sr.Stamps {
					tally := strings.TrimSpace(st.SeverityTally)
					if st.Findings == 0 && (tally == "" || tally == "0/0/0/0") {
						completedSet[st.Pass] = true
					}
				}
				completed := make([]string, 0, len(completedSet))
				missing := make([]string, 0, len(req))
				for _, p := range req {
					if completedSet[p] {
						completed = append(completed, p)
					} else {
						missing = append(missing, p)
					}
				}
				rec.RequiredPasses = req
				rec.CompletedPasses = completed
				rec.MissingPasses = missing
				if strings.TrimSpace(hints.ReceiptStatus) != "" {
					rec.ReceiptStatus = strings.TrimSpace(hints.ReceiptStatus)
				} else if len(req) == 0 {
					rec.ReceiptStatus = ReceiptStatusZeroChange
				} else if len(missing) == 0 {
					rec.ReceiptStatus = ReceiptStatusVerified
				} else {
					rec.ReceiptStatus = ReceiptStatusPending
				}
			} else {
				if hints.RequiredPasses != nil {
					rec.RequiredPasses = slices.Clone(hints.RequiredPasses)
				} else {
					rec.RequiredPasses = []string{}
				}
				rec.CompletedPasses = []string{}
				rec.MissingPasses = []string{}
				if strings.TrimSpace(hints.ReceiptStatus) != "" {
					rec.ReceiptStatus = strings.TrimSpace(hints.ReceiptStatus)
				} else {
					rec.ReceiptStatus = ReceiptStatusMissing
				}
			}
		} else if strings.TrimSpace(hints.ReceiptStatus) != "" {
			rec.ReceiptStatus = strings.TrimSpace(hints.ReceiptStatus)
		} else if rec.ReceiptStatus == "" {
			rec.ReceiptStatus = ReceiptStatusMissing
		}
	}

	// 5. Open Findings Count (never call findings.ListFindings on hot paths)
	if hints.OpenFindingsCount != nil {
		rec.OpenFindingsCount = *hints.OpenFindingsCount
	}

	// 6. Observed Worker Lanes (pure-FS spawn_log.json + appended lanes)
	var spawnEntries []sweepreceipt.ObservedSpawnEntry
	if cfg != nil {
		if loaded, serr := sweepreceipt.LoadObservedSpawns(storeRepo, cfg.Mode, resolveOpts); serr == nil {
			spawnEntries = loaded
		}
	}
	rec.ObservedLanes = mergeObservedLanes(rec.ObservedLanes, hints.AppendedLanes, spawnEntries, MaxCompactionObservedLanes)

	// 7. Ad-hoc Coordinator -> Subagent messages
	if len(hints.AppendedAdhocMessages) > 0 {
		rec.AdhocMessages = capNewestSlice(mergeDedupSlice(rec.AdhocMessages, hints.AppendedAdhocMessages, false), MaxCompactionAdhocMessages)
	}

	// 8. Exact live tier_map summary
	var filterHarnesses []string
	if len(hints.Harnesses) > 0 {
		if fh, herr := skills.ResolveHarnessFilter(hints.Harnesses, true, resolveOpts.Env); herr == nil {
			filterHarnesses = fh
		}
	}
	rec.TierMapSummary = formatTierMapSummaryLines(cfg, filterHarnesses)

	return rec.RedactedCopy()
}

func syncCoordinatorLedgerAtDir(
	dir, storeRepo, branch string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
	hints CoordinatorSnapshotHints,
	now time.Time,
	prune bool,
) (*CompactLedgerSummary, error) {
	if err := ensureCompactionStoreDir(dir); err != nil {
		return nil, err
	}
	branchKey := compactionBranchKey(branch, hints.ConversationID)
	jsonPath, mdPath := coordinatorLedgerPaths(dir, branchKey)
	existing, _, _, hasExisting := loadCoordinatorLedger(dir, branchKey)
	rec := hydrateCoordinatorRecordPureFS(storeRepo, branch, cfg, resolveOpts, hints, existing, hasExisting, now)
	rec.LedgerID = branchKey
	saved := rec.RedactedCopy()
	if err := writeCompactionLedgerPair(jsonPath, mdPath, &saved, formatCoordinatorLedgerMarkdown(saved)); err != nil {
		return nil, err
	}
	if prune {
		pruneCompactionStore(dir, now)
	}
	return &CompactLedgerSummary{
		Present:      true,
		Role:         CompactionRoleCoordinator,
		LedgerID:     saved.LedgerID,
		LedgerPath:   mdPath,
		UpdatedAt:    saved.UpdatedAt,
		InlineAnchor: renderCoordinatorInlineAnchor(saved, mdPath),
	}, nil
}

// SyncCoordinatorLedgerSnapshot performs a pure-FS passive refresh of the
// active branch's Coordinator compaction ledger without clobbering explicit
// Coordinator fields and with zero git subprocesses on hot paths.
func SyncCoordinatorLedgerSnapshot(
	ctx context.Context,
	repoRoot string,
	hints CoordinatorSnapshotHints,
) (*CompactLedgerSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if isCompactionHookDisabled(hints.Env) {
		return nil, nil
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  hints.HomeDir,
		Env:      hints.Env,
		Platform: hints.Platform,
	}
	_, cfg, resolvedRepo, excluded, err := resolveActiveHookRepoConfig(ctx, repoRoot, hints.Config, resolveOpts, true)
	if err != nil || excluded {
		return nil, err
	}
	storeRepo, _, detectedBranch, ok := resolveCompactionStoreRepo(resolvedRepo, cfg)
	if !ok {
		return nil, nil
	}
	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
	if err != nil {
		return nil, err
	}
	branch := firstNonEmptyString(hints.Branch, detectedBranch)
	return syncCoordinatorLedgerAtDir(dir, storeRepo, branch, cfg, resolveOpts, hints, compactionNow(hints.Now), true)
}

// isNonLeadAntigravitySession reports whether the caller is a non-lead
// Antigravity session when MALDREK_LEAD_CONVERSATION_ID (or legacy
// STEWARDKIT_LEAD_CONVERSATION_ID via lookupEnv) is configured. When the env
// var is unset/empty or format is not Antigravity, it returns false so
// single-session and non-Antigravity workflows remain zero-friction.
func isNonLeadAntigravitySession(format string, env map[string]string, convID string) bool {
	return strings.EqualFold(strings.TrimSpace(format), HookFormatAntigravity) &&
		strings.TrimSpace(lookupEnv(env, "MALDREK_LEAD_CONVERSATION_ID")) != "" &&
		!isAntigravityLeadSession(env, convID)
}

// isVerifiedCoordinatorCaller reports whether a hook caller is eligible to act
// as the Coordinator for dynamic ledger mutations (turn capture, ad-hoc
// send_message recording, and ConversationID handoff refresh).
func isVerifiedCoordinatorCaller(dir, convID, agentType, effectiveFormat string, env map[string]string) bool {
	if strings.TrimSpace(agentType) != "" {
		return false
	}
	trimmedConvID := strings.TrimSpace(convID)
	if isNonLeadAntigravitySession(effectiveFormat, env, trimmedConvID) {
		return false
	}
	if trimmedConvID == "" {
		return true
	}
	cur, hasCur := loadCompactionCursor(dir, trimmedConvID)
	return !hasCur || cur.CorrelatedRole != CompactionRoleSubagent
}

func persistAllowedSubagentMessage(
	resolvedRoot string,
	cfg *config.Config,
	input GuardInput,
	opts GuardOptions,
	effectiveFormat string,
	nonGitGlobal bool,
) {
	if nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return
	}
	if isCompactionHookDisabled(opts.Env) {
		return
	}
	if strings.EqualFold(strings.TrimSpace(cfg.OrchestrationMode), "single-agent") {
		return
	}
	recipient := ""
	if lps := extractLabeledStringFields(input.ToolInput, subagentMessageRecipientKeys); len(lps) > 0 {
		recipient = strings.TrimSpace(lps[0].text)
	}
	message := ""
	if lps := extractLabeledStringFields(input.ToolInput, subagentMessageBodyKeys); len(lps) > 0 {
		message = strings.TrimSpace(lps[0].text)
	}
	if message == "" {
		return
	}

	storeRepo, _, branch, ok := resolveCompactionStoreRepo(resolvedRoot, cfg)
	if !ok {
		return
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
	if err != nil {
		return
	}

	senderConvID := strings.TrimSpace(firstNonEmptyString(input.ConversationID, input.SessionID))
	// Directionality guard: skip subagent-to-Coordinator replies.
	if !isVerifiedCoordinatorCaller(dir, senderConvID, input.AgentType, effectiveFormat, opts.Env) {
		return
	}
	if recipient != "" {
		if recipCur, hasRecipCur := loadCompactionCursor(dir, recipient); hasRecipCur && recipCur.CorrelatedRole == CompactionRoleCoordinator {
			return
		}
	}
	branchKey := compactionBranchKey(branch, senderConvID)
	coordRec, _, _, hasCoord := loadCoordinatorLedger(dir, branchKey)
	if hasCoord && coordRec.ConversationID != "" &&
		((recipient != "" && recipient == coordRec.ConversationID) ||
			(senderConvID != "" && senderConvID != coordRec.ConversationID)) {
		return
	}

	now := compactionNow(opts.Now)
	ts := now.UTC().Format("2006-01-02T15:04:05Z")
	safeRecipient := "-"
	if recipient != "" {
		safeRecipient = sanitizeCompactSpecInline(recipient)
	}
	coordExcerpt := truncateUTF8Bytes(sanitizeCompactSpecInline(message), MaxCompactionAdhocMessageBytes)
	coordLine := fmt.Sprintf("[%s] -> recipient=%s: %s", ts, safeRecipient, coordExcerpt)
	_, _ = syncCoordinatorLedgerAtDir(dir, storeRepo, branch, cfg, resolveOpts, CoordinatorSnapshotHints{
		Branch:                branch,
		ConversationID:        senderConvID,
		AppendedAdhocMessages: []string{coordLine},
		HomeDir:               opts.HomeDir,
		Config:                cfg,
		Env:                   opts.Env,
		Platform:              opts.Platform,
		Now:                   opts.Now,
	}, now, false)

	if recipient != "" {
		existingFU, _, _, hasFU := loadSubagentFollowupByConvID(dir, recipient)
		if !hasFU {
			existingFU = SubagentFollowupRecord{
				RecipientConversationID: recipient,
				Branch:                  branch,
				Entries:                 []SubagentFollowupEntry{},
			}
		}
		if existingFU.Branch == "" {
			existingFU.Branch = branch
		}
		existingFU.Entries = append(existingFU.Entries, SubagentFollowupEntry{
			Timestamp:            now.UTC().Format(time.RFC3339Nano),
			SenderConversationID: senderConvID,
			MessageExcerpt:       truncateUTF8Bytes(prescreens.RedactSecretsInText(message), MaxCompactionFollowupMessageBytes),
		})
		if ensureCompactionStoreDir(dir) == nil {
			_, _, _, _ = writeSubagentFollowupFiles(dir, existingFU, now)
		}
	}
	pruneCompactionStore(dir, now)
}

func loadCoordinatorCompactLedgerSummary(
	storeRepo, branch, convID string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
) *CompactLedgerSummary {
	if cfg == nil || cfg.Mode == config.ModeExcluded || isCompactionHookDisabled(resolveOpts.Env) {
		return nil
	}
	resolvedStoreRepo, _, _, ok := resolveCompactionStoreRepo(storeRepo, cfg)
	if !ok {
		return nil
	}
	dir, err := resolveCompactionStoreDir(resolvedStoreRepo, resolveOpts)
	if err != nil {
		return nil
	}
	branchKey := compactionBranchKey(branch, convID)
	rec, _, mdPath, ok := loadCoordinatorLedger(dir, branchKey)
	if !ok {
		return nil
	}
	return &CompactLedgerSummary{
		Present:      true,
		Role:         CompactionRoleCoordinator,
		LedgerID:     rec.LedgerID,
		LedgerPath:   mdPath,
		UpdatedAt:    rec.UpdatedAt,
		InlineAnchor: renderCoordinatorInlineAnchor(rec, mdPath),
	}
}

func writeSubagentLedgerFiles(
	dir string,
	rec SubagentLedgerRecord,
	now time.Time,
) (jsonPath, mdPath string, saved SubagentLedgerRecord, err error) {
	ts := now.UTC().Format(time.RFC3339Nano)
	compactTS := now.UTC().Format("20060102T150405Z")
	idSource := rec.PromptSHA256
	if idSource == "" {
		idSource = rec.PromptPrefixSHA256
	}
	if len(idSource) < 12 {
		idSource = sha256Hex(rec.PromptExcerpt + ts)
	}
	ledgerID := fmt.Sprintf("%s-%s", compactTS, idSource[:12])
	rec.SchemaVersion = CompactionLedgerSchemaVersion
	rec.Role = CompactionRoleSubagent
	rec.LedgerID = ledgerID
	rec.PromptExcerpt = truncateUTF8Bytes(prescreens.RedactSecretsInText(rec.PromptExcerpt), MaxCompactionPromptExcerptBytes)
	rec.CreatedAt = ts
	rec.UpdatedAt = ts
	saved = rec.RedactedCopy()

	jsonPath, mdPath = subagentLedgerPaths(dir, ledgerID)
	if err := writeCompactionLedgerPair(jsonPath, mdPath, &saved, formatSubagentLedgerMarkdown(saved)); err != nil {
		return "", "", SubagentLedgerRecord{}, err
	}
	return jsonPath, mdPath, saved, nil
}

func writeSubagentLedger(
	dir string,
	rec SubagentLedgerRecord,
	now time.Time,
) (jsonPath, mdPath string, saved SubagentLedgerRecord, err error) {
	if err := ensureCompactionStoreDir(dir); err != nil {
		return "", "", SubagentLedgerRecord{}, err
	}
	jsonPath, mdPath, saved, err = writeSubagentLedgerFiles(dir, rec, now)
	if err != nil {
		return "", "", SubagentLedgerRecord{}, err
	}
	pruneCompactionStore(dir, now)
	return jsonPath, mdPath, saved, nil
}

func persistAllowedSubagentLedgers(
	resolvedRoot string,
	cfg *config.Config,
	input GuardInput,
	opts GuardOptions,
	effectiveFormat string,
	units []persistedSubagentUnit,
	nonGitGlobal bool,
) {
	if len(units) == 0 || nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return
	}
	if isCompactionHookDisabled(opts.Env) {
		return
	}
	hasPrompt := false
	for _, u := range units {
		if strings.TrimSpace(u.prompt) != "" {
			hasPrompt = true
			break
		}
	}
	if !hasPrompt {
		return
	}
	storeRepo, _, branch, ok := resolveCompactionStoreRepo(resolvedRoot, cfg)
	if !ok {
		return
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
	if err != nil {
		return
	}
	if err := ensureCompactionStoreDir(dir); err != nil {
		return
	}
	harness := firstNonEmptyString(effectiveFormat, opts.Format)
	now := compactionNow(opts.Now)
	wroteAny := false
	var appendedLanes []string
	for _, u := range units {
		if strings.TrimSpace(u.prompt) == "" {
			continue
		}
		fullSHA, prefixSHA, prefixLen, _ := hashCompactionPrompt(u.prompt)
		rec := SubagentLedgerRecord{
			Harness:              harness,
			ToolName:             strings.TrimSpace(input.ToolName),
			ToolCallID:           strings.TrimSpace(input.ToolCallID),
			ParentConversationID: strings.TrimSpace(input.ConversationID),
			Branch:               branch,
			Domain:               strings.TrimSpace(u.domain),
			SpecialistSkill:      strings.TrimSpace(u.specialistSkill),
			WorkerRoleLabel:      strings.TrimSpace(u.workerRoleLabel),
			Model:                strings.TrimSpace(u.model),
			PromptSHA256:         fullSHA,
			PromptPrefixSHA256:   prefixSHA,
			PromptPrefixLen:      prefixLen,
			PromptExcerpt:        u.prompt,
		}
		if _, _, saved, werr := writeSubagentLedgerFiles(dir, rec, now); werr == nil {
			wroteAny = true
			appendedLanes = append(appendedLanes, formatPersistedUnitLaneLine(u, saved.LedgerID, now))
		}
	}
	if wroteAny {
		senderConvID := strings.TrimSpace(firstNonEmptyString(input.ConversationID, input.SessionID))
		refreshConvID := senderConvID != "" && isVerifiedCoordinatorCaller(dir, senderConvID, input.AgentType, effectiveFormat, opts.Env)
		coordConvID := ""
		if refreshConvID {
			coordConvID = senderConvID
		}
		_, _ = syncCoordinatorLedgerAtDir(dir, storeRepo, branch, cfg, resolveOpts, CoordinatorSnapshotHints{
			Branch:                branch,
			ConversationID:        coordConvID,
			RefreshConversationID: refreshConvID,
			AppendedLanes:         appendedLanes,
			HomeDir:               opts.HomeDir,
			Config:                cfg,
			Env:                   opts.Env,
			Platform:              opts.Platform,
			Now:                   opts.Now,
		}, now, true)
	}
}

func parseEntryUpdatedTime(jsonPath string, de os.DirEntry) time.Time {
	if data, err := readRegularCompactionDirEntry(jsonPath, de, MaxCompactionLedgerBytes); err == nil {
		var meta struct {
			UpdatedAt string `json:"updated_at"`
		}
		if json.Unmarshal(data, &meta) == nil && meta.UpdatedAt != "" {
			if t, ok := parseCompactionTimestamp(meta.UpdatedAt); ok {
				return t
			}
		}
	}
	if de != nil {
		if info, ierr := de.Info(); ierr == nil && info != nil {
			return info.ModTime().UTC()
		}
	}
	return time.Time{}
}

func pruneCompactionStore(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type timedEntry struct {
		base    string
		updated time.Time
	}
	var subagents []timedEntry
	var followups []timedEntry
	var cursors []timedEntry
	subagentCutoff := now.Add(-CompactionDefaultTTL)
	coordCutoff := now.Add(-CompactionCoordinatorTTL)

	for _, de := range entries {
		name := de.Name()
		if !isSafeCompactionFilename(name) || de.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		dt := de.Type()
		if dt&os.ModeSymlink != 0 || (dt != 0 && !dt.IsRegular()) {
			continue
		}
		fullPath := filepath.Join(dir, name)
		updated := parseEntryUpdatedTime(fullPath, de)
		base := strings.TrimSuffix(name, ".json")
		switch {
		case strings.HasPrefix(name, "subagent-"):
			if !updated.IsZero() && updated.Before(subagentCutoff) {
				_ = os.Remove(fullPath)
				_ = os.Remove(filepath.Join(dir, base+".md"))
			} else {
				subagents = append(subagents, timedEntry{base: base, updated: updated})
			}
		case strings.HasPrefix(name, "followup-"):
			if !updated.IsZero() && updated.Before(subagentCutoff) {
				_ = os.Remove(fullPath)
				_ = os.Remove(filepath.Join(dir, base+".md"))
			} else {
				followups = append(followups, timedEntry{base: base, updated: updated})
			}
		case strings.HasPrefix(name, "cursor-"):
			if !updated.IsZero() && updated.Before(subagentCutoff) {
				_ = os.Remove(fullPath)
			} else {
				cursors = append(cursors, timedEntry{base: base, updated: updated})
			}
		case strings.HasPrefix(name, "coordinator-"):
			if !updated.IsZero() && updated.Before(coordCutoff) {
				_ = os.Remove(fullPath)
				_ = os.Remove(filepath.Join(dir, base+".md"))
			}
		}
	}

	evictOldest := func(items []timedEntry, maxKeep int, removeMD bool) {
		if len(items) <= maxKeep {
			return
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].updated.Equal(items[j].updated) {
				return items[i].base < items[j].base
			}
			return items[i].updated.Before(items[j].updated)
		})
		excess := len(items) - maxKeep
		for i := 0; i < excess; i++ {
			base := items[i].base
			_ = os.Remove(filepath.Join(dir, base+".json"))
			if removeMD {
				_ = os.Remove(filepath.Join(dir, base+".md"))
			}
		}
	}
	evictOldest(subagents, MaxCompactionSubagentEntries, true)
	evictOldest(followups, MaxCompactionFollowupEntries, true)
	evictOldest(cursors, MaxCompactionStoreEntries, false)
}

// PersistCompactionTask persists or updates a Coordinator task ledger (or
// standalone Subagent task ledger) inside worktree-unified external per-repo
// state. Honors ModeExcluded, non-git Global Mode, and MALDREK_DISABLE_COMPACTION_HOOK=1.
func PersistCompactionTask(
	ctx context.Context,
	repoRoot string,
	opts PersistTaskOptions,
) (*PersistTaskResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if isCompactionHookDisabled(opts.Env) {
		return &PersistTaskResult{
			OK:         true,
			Mode:       config.ModeGlobal,
			Skipped:    true,
			SkipReason: "disabled_by_env",
			Action:     "skipped",
		}, nil
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	_, cfg, resolvedRepo, excluded, err := resolveActiveHookRepoConfig(ctx, repoRoot, opts.Config, resolveOpts, true)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &PersistTaskResult{
			OK:         true,
			Mode:       config.ModeExcluded,
			Skipped:    true,
			SkipReason: "excluded",
			Action:     "skipped",
		}, nil
	}

	storeRepo, _, detectedBranch, ok := resolveCompactionStoreRepo(resolvedRepo, cfg)
	if !ok {
		return &PersistTaskResult{
			OK:         true,
			Mode:       config.ModeGlobal,
			Skipped:    true,
			SkipReason: "non_git_global",
			Action:     "skipped",
		}, nil
	}
	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
	if err != nil {
		return nil, err
	}

	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = detectedBranch
	}
	now := compactionNow(opts.Now)

	role := strings.ToLower(strings.TrimSpace(opts.Role))
	if role == "" {
		if strings.TrimSpace(opts.Prompt) != "" {
			role = CompactionRoleSubagent
		} else {
			role = CompactionRoleCoordinator
		}
	}
	switch role {
	case CompactionRoleSubagent:
		return persistSubagentTask(dir, branch, cfg, opts, now)
	case CompactionRoleCoordinator:
		return persistCoordinatorTask(dir, storeRepo, branch, cfg, resolveOpts, opts, now)
	default:
		return nil, newHooksError("invalid compaction ledger role %q (expected %q or %q)", prescreens.RedactSecretsInText(role), prescreens.RedactSecretsInText(CompactionRoleCoordinator), prescreens.RedactSecretsInText(CompactionRoleSubagent))
	}
}

func persistSubagentTask(
	dir, branch string,
	cfg *config.Config,
	opts PersistTaskOptions,
	now time.Time,
) (*PersistTaskResult, error) {
	if opts.Clear {
		return nil, newHooksError("--clear is only supported for role %q", prescreens.RedactSecretsInText(CompactionRoleCoordinator))
	}
	prompt := strings.TrimSpace(opts.Prompt)
	toolName := strings.TrimSpace(opts.ToolName)
	toolCallID := strings.TrimSpace(opts.ToolCallID)
	convID := strings.TrimSpace(opts.ConversationID)
	harness := strings.TrimSpace(opts.Format)
	if opts.Harness != "" {
		harness = strings.TrimSpace(opts.Harness)
	}
	if prompt == "" && len(opts.RawStdin) > 0 {
		if input, effFmt, perr := parseGuardStdinPayload(opts.RawStdin, opts.Format); perr == nil {
			if harness == "" {
				harness = effFmt
			}
			if toolName == "" {
				toolName = strings.TrimSpace(input.ToolName)
			}
			if toolCallID == "" {
				toolCallID = strings.TrimSpace(input.ToolCallID)
			}
			if convID == "" {
				convID = strings.TrimSpace(input.ConversationID)
			}
			if lps := extractLabeledStringFields(input.ToolInput, subagentPromptKeys); len(lps) > 0 {
				parts := make([]string, 0, len(lps))
				for _, lp := range lps {
					parts = append(parts, lp.text)
				}
				prompt = strings.Join(parts, "\n\n")
			}
		}
	}
	if prompt == "" {
		return nil, newHooksError("subagent compaction ledger requires non-empty --prompt (or subagent spawn stdin)")
	}
	fullSHA, prefixSHA, prefixLen, _ := hashCompactionPrompt(prompt)
	jsonPath, mdPath, saved, werr := writeSubagentLedger(dir, SubagentLedgerRecord{
		Harness:              harness,
		ToolName:             toolName,
		ToolCallID:           toolCallID,
		ParentConversationID: convID,
		Branch:               branch,
		Domain:               strings.TrimSpace(opts.Domain),
		SpecialistSkill:      strings.TrimSpace(opts.SpecialistSkill),
		WorkerRoleLabel:      strings.TrimSpace(opts.WorkerRoleLabel),
		Model:                strings.TrimSpace(opts.Model),
		PromptSHA256:         fullSHA,
		PromptPrefixSHA256:   prefixSHA,
		PromptPrefixLen:      prefixLen,
		PromptExcerpt:        prompt,
	}, now)
	if werr != nil {
		return nil, werr
	}
	return &PersistTaskResult{
		OK:           true,
		Mode:         cfg.Mode,
		Action:       "persisted",
		Role:         CompactionRoleSubagent,
		LedgerID:     saved.LedgerID,
		LedgerPath:   mdPath,
		MetadataPath: jsonPath,
		Branch:       saved.Branch,
		UpdatedAt:    saved.UpdatedAt,
	}, nil
}

func persistCoordinatorTask(
	dir, storeRepo, branch string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
	opts PersistTaskOptions,
	now time.Time,
) (*PersistTaskResult, error) {
	branchKey := compactionBranchKey(branch, opts.ConversationID)
	jsonPath, mdPath := coordinatorLedgerPaths(dir, branchKey)
	if opts.Clear {
		_ = os.Remove(jsonPath)
		_ = os.Remove(mdPath)
		return &PersistTaskResult{
			OK:           true,
			Mode:         cfg.Mode,
			Action:       "cleared",
			Role:         CompactionRoleCoordinator,
			LedgerID:     branchKey,
			LedgerPath:   mdPath,
			MetadataPath: jsonPath,
			Branch:       branch,
			UpdatedAt:    now.Format(time.RFC3339Nano),
		}, nil
	}

	if err := ensureCompactionStoreDir(dir); err != nil {
		return nil, err
	}
	existing, _, _, hasExisting := loadCoordinatorLedger(dir, branchKey)
	ts := now.Format(time.RFC3339Nano)
	createdAt := ts
	if hasExisting && existing.CreatedAt != "" {
		createdAt = existing.CreatedAt
	}

	goal := strings.TrimSpace(opts.Goal)
	if goal == "" && hasExisting {
		goal = existing.Goal
	}
	phase := strings.TrimSpace(opts.Phase)
	if phase == "" && hasExisting {
		phase = existing.Phase
	}
	convID := strings.TrimSpace(opts.ConversationID)
	if convID == "" && hasExisting {
		convID = existing.ConversationID
	}

	rec := existing.RedactedCopy()
	rec.SchemaVersion = CompactionLedgerSchemaVersion
	rec.LedgerID = branchKey
	rec.Role = CompactionRoleCoordinator
	rec.Branch = branch
	rec.ConversationID = convID
	rec.Goal = prescreens.RedactSecretsInText(goal)
	rec.Phase = phase
	rec.LockedDecisions = mergeDedupSlice(existing.LockedDecisions, opts.LockedDecisions, opts.Replace && opts.LockedDecisions != nil)
	rec.NegativeConstraints = mergeDedupSlice(existing.NegativeConstraints, opts.NegativeConstraints, opts.Replace && opts.NegativeConstraints != nil)
	rec.ActiveLanes = mergeDedupSlice(existing.ActiveLanes, opts.ActiveLanes, opts.Replace && opts.ActiveLanes != nil)
	rec.Milestones = mergeDedupSlice(existing.Milestones, opts.Milestones, opts.Replace && opts.Milestones != nil)
	rec.Notes = mergeDedupSlice(existing.Notes, opts.Notes, opts.Replace && opts.Notes != nil)
	rec.CreatedAt = createdAt
	rec.UpdatedAt = ts

	saved := hydrateCoordinatorRecordPureFS(storeRepo, branch, cfg, resolveOpts, CoordinatorSnapshotHints{
		Branch:                branch,
		ConversationID:        convID,
		RefreshConversationID: strings.TrimSpace(opts.ConversationID) != "",
		HomeDir:               resolveOpts.HomeDir,
		Config:                cfg,
		Env:                   resolveOpts.Env,
		Platform:              resolveOpts.Platform,
		Now:                   opts.Now,
	}, rec, true, now)
	saved.LedgerID = branchKey
	saved = saved.RedactedCopy()
	if err := writeCompactionLedgerPair(jsonPath, mdPath, &saved, formatCoordinatorLedgerMarkdown(saved)); err != nil {
		return nil, err
	}
	pruneCompactionStore(dir, now)
	return &PersistTaskResult{
		OK:           true,
		Mode:         cfg.Mode,
		Action:       "persisted",
		Role:         CompactionRoleCoordinator,
		LedgerID:     saved.LedgerID,
		LedgerPath:   mdPath,
		MetadataPath: jsonPath,
		Branch:       saved.Branch,
		UpdatedAt:    saved.UpdatedAt,
	}, nil
}
