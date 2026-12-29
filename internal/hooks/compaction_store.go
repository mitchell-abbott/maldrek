package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	compactionStoreSubdir    = "compaction"
	compactionTruncateMarker = "\n<truncated "
)

type persistedSubagentUnit struct {
	prompt          string
	domain          string
	specialistSkill string
	workerRoleLabel string
	model           string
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
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) || strings.Contains(name, "..") {
		return false
	}
	return true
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
		return wrapHooksError(err, "create compaction store directory %q: %v", prescreens.RedactSecretsInText(dir), err)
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

func readRegularCompactionFile(path string, maxBytes int64) ([]byte, error) {
	if isLink, err := fsutil.IsSymlinkOrJunction(path); err != nil {
		return nil, err
	} else if isLink {
		return nil, fsutil.ErrSymlinkOrJunction
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fsutil.ErrNotRegularFile
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, &fsutil.FileTooLargeError{Path: path, MaxBytes: maxBytes}
	}
	return b, nil
}

func writeCompactionFileAtomic(path string, data []byte) error {
	if isLink, err := fsutil.IsSymlinkOrJunction(path); err == nil && isLink {
		return fsutil.ErrSymlinkOrJunction
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if int64(len(data)) > MaxCompactionLedgerBytes {
		return &fsutil.FileTooLargeError{Path: path, MaxBytes: MaxCompactionLedgerBytes}
	}
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

func loadCompactionCursor(dir, convID string) (CompactionCursor, bool) {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(convID) == "" {
		return CompactionCursor{}, false
	}
	data, err := readRegularCompactionFile(compactionCursorPath(dir, convID), MaxCompactionLedgerBytes)
	if err != nil {
		return CompactionCursor{}, false
	}
	var cur CompactionCursor
	if err := json.Unmarshal(data, &cur); err != nil {
		return CompactionCursor{}, false
	}
	return cur, true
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
	excerpt := red.PromptExcerpt
	fence := mdutil.SafeBacktickFence(excerpt)
	b.WriteString(fence)
	b.WriteString("text\n")
	b.WriteString(excerpt)
	if !strings.HasSuffix(excerpt, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString(fence)
	b.WriteByte('\n')
	return b.String()
}

func formatCoordinatorLedgerMarkdown(rec CoordinatorLedgerRecord) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	b.WriteString("# Maldrek Coordinator Task Ledger\n\n")
	fmt.Fprintf(&b, "- **Branch:** %s | **Phase:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.Branch)),
		mdutil.FormatInlineCode(valueOrDash(red.Phase)))
	fmt.Fprintf(&b, "- **Conversation ID:** %s | **Updated At:** %s\n",
		mdutil.FormatInlineCode(valueOrDash(red.ConversationID)),
		mdutil.FormatInlineCode(red.UpdatedAt))
	if red.Goal != "" {
		fmt.Fprintf(&b, "- **Goal:** %s\n", sanitizeCompactSpecInline(red.Goal))
	}
	writeSection := func(heading string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n", heading)
		for _, item := range items {
			fmt.Fprintf(&b, "- %s\n", sanitizeCompactSpecInline(item))
		}
	}
	writeSection("Locked Owner Decisions", red.LockedDecisions)
	writeSection("Negative Constraints (Do Not Do)", red.NegativeConstraints)
	writeSection("Active Worker Lanes", red.ActiveLanes)
	writeSection("Milestones & Progress", red.Milestones)
	writeSection("Notes", red.Notes)
	return b.String()
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func renderCoordinatorInlineAnchor(rec CoordinatorLedgerRecord, ledgerPath string) string {
	red := rec.RedactedCopy()
	var b strings.Builder
	if ledgerPath != "" {
		fmt.Fprintf(&b, "- **Ledger Path:** %s\n", mdutil.FormatInlineCode(sanitizeCompactSpecInline(ledgerPath)))
	}
	if red.Goal != "" {
		fmt.Fprintf(&b, "- **Goal:** %s\n", sanitizeCompactSpecInline(red.Goal))
	}
	if red.Phase != "" {
		fmt.Fprintf(&b, "- **Phase:** %s\n", mdutil.FormatInlineCode(red.Phase))
	}
	writeBullets := func(label string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "- **%s:**\n", label)
		for _, item := range items {
			line := fmt.Sprintf("  - %s\n", sanitizeCompactSpecInline(item))
			if b.Len()+len(line) > MaxCompactionInlineCoordinatorBytes {
				b.WriteString("  - ...(truncated; read ledger path for full details)\n")
				return
			}
			b.WriteString(line)
		}
	}
	writeBullets("Locked Owner Decisions", red.LockedDecisions)
	writeBullets("Negative Constraints", red.NegativeConstraints)
	writeBullets("Active Worker Lanes", red.ActiveLanes)
	writeBullets("Milestones", red.Milestones)
	writeBullets("Notes", red.Notes)
	out := strings.TrimRight(b.String(), "\n")
	if len(out) > MaxCompactionInlineCoordinatorBytes {
		out = truncateUTF8Bytes(out, MaxCompactionInlineCoordinatorBytes)
	}
	return out
}

func renderSubagentInlineAnchor(rec SubagentLedgerRecord, ledgerPath string) string {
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
	if red.PromptExcerpt != "" {
		b.WriteString("\n### Assigned Task Brief (Excerpt)\n")
		headerLen := b.Len()
		remaining := MaxCompactionInlineSubagentBytes - headerLen - 32
		if remaining > 64 {
			excerpt := truncateUTF8Bytes(red.PromptExcerpt, remaining)
			fence := mdutil.SafeBacktickFence(excerpt)
			b.WriteString(fence)
			b.WriteString("text\n")
			b.WriteString(excerpt)
			if !strings.HasSuffix(excerpt, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(fence)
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
	data, err := readRegularCompactionFile(jsonPath, MaxCompactionLedgerBytes)
	if err != nil {
		return CoordinatorLedgerRecord{}, jsonPath, mdPath, false
	}
	var rec CoordinatorLedgerRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return CoordinatorLedgerRecord{}, jsonPath, mdPath, false
	}
	return rec.RedactedCopy(), jsonPath, mdPath, true
}

func loadSubagentLedgerByID(dir, ledgerID string) (SubagentLedgerRecord, string, string, bool) {
	if !isSafeCompactionFilename(ledgerID) {
		return SubagentLedgerRecord{}, "", "", false
	}
	jsonPath, mdPath := subagentLedgerPaths(dir, ledgerID)
	data, err := readRegularCompactionFile(jsonPath, MaxCompactionLedgerBytes)
	if err != nil {
		return SubagentLedgerRecord{}, jsonPath, mdPath, false
	}
	var rec SubagentLedgerRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return SubagentLedgerRecord{}, jsonPath, mdPath, false
	}
	return rec.RedactedCopy(), jsonPath, mdPath, true
}

func loadCoordinatorCompactLedgerSummary(
	storeRepo, branch, convID string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
) *CompactLedgerSummary {
	if cfg == nil || cfg.Mode == config.ModeExcluded || isCompactionHookDisabled(resolveOpts.Env) {
		return nil
	}
	if cfg.Mode == config.ModeGlobal && gitutil.FindGitRootPureFS(storeRepo) == "" {
		return nil
	}
	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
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

func writeSubagentLedger(
	dir string,
	rec SubagentLedgerRecord,
	now time.Time,
) (jsonPath, mdPath string, saved SubagentLedgerRecord, err error) {
	if err := ensureCompactionStoreDir(dir); err != nil {
		return "", "", SubagentLedgerRecord{}, err
	}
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
	jsonBytes, jerr := saved.MarshalJSON()
	if jerr != nil {
		return "", "", SubagentLedgerRecord{}, jerr
	}
	if err := writeCompactionFileAtomic(jsonPath, append(jsonBytes, '\n')); err != nil {
		return "", "", SubagentLedgerRecord{}, err
	}
	mdBytes := []byte(formatSubagentLedgerMarkdown(saved))
	if err := writeCompactionFileAtomic(mdPath, mdBytes); err != nil {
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
	units []persistedSubagentUnit,
	nonGitGlobal bool,
) {
	if len(units) == 0 || nonGitGlobal || resolvedRoot == "" || cfg == nil || cfg.Mode == config.ModeExcluded {
		return
	}
	if isCompactionHookDisabled(opts.Env) {
		return
	}
	gitRoot, branch := resolveBranchPureFS(resolvedRoot)
	storeRepo := resolvedRoot
	if cfg.Mode == config.ModeGlobal {
		if gitRoot == "" {
			return
		}
		storeRepo = gitRoot
	}
	dir, err := resolveCompactionStoreDir(storeRepo, config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	})
	if err != nil {
		return
	}
	now := compactionNow(opts.Now)
	for _, u := range units {
		if strings.TrimSpace(u.prompt) == "" {
			continue
		}
		fullSHA, prefixSHA, prefixLen, _ := hashCompactionPrompt(u.prompt)
		rec := SubagentLedgerRecord{
			Harness:              strings.TrimSpace(opts.Format),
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
		_, _, _, _ = writeSubagentLedger(dir, rec, now)
	}
}

func parseEntryUpdatedTime(jsonPath string, info os.FileInfo) time.Time {
	if data, err := readRegularCompactionFile(jsonPath, MaxCompactionLedgerBytes); err == nil {
		var meta struct {
			UpdatedAt string `json:"updated_at"`
		}
		if json.Unmarshal(data, &meta) == nil && meta.UpdatedAt != "" {
			if t, terr := time.Parse(time.RFC3339Nano, meta.UpdatedAt); terr == nil {
				return t.UTC()
			}
			if t, terr := time.Parse(time.RFC3339, meta.UpdatedAt); terr == nil {
				return t.UTC()
			}
		}
	}
	if info != nil {
		return info.ModTime().UTC()
	}
	return time.Time{}
}

func pruneCompactionStore(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var jsonEntries []os.DirEntry
	for _, de := range entries {
		name := de.Name()
		if !isSafeCompactionFilename(name) || de.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		jsonEntries = append(jsonEntries, de)
	}
	if len(jsonEntries) > MaxCompactionStoreEntries {
		jsonEntries = jsonEntries[:MaxCompactionStoreEntries]
	}
	type subagentEntry struct {
		base    string
		updated time.Time
	}
	var subagents []subagentEntry
	subagentCutoff := now.Add(-CompactionDefaultTTL)
	coordCutoff := now.Add(-CompactionCoordinatorTTL)

	for _, de := range jsonEntries {
		name := de.Name()
		fullPath := filepath.Join(dir, name)
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		updated := parseEntryUpdatedTime(fullPath, info)
		base := strings.TrimSuffix(name, ".json")
		switch {
		case strings.HasPrefix(name, "subagent-"):
			if !updated.IsZero() && updated.Before(subagentCutoff) {
				_ = os.Remove(fullPath)
				_ = os.Remove(filepath.Join(dir, base+".md"))
			} else {
				subagents = append(subagents, subagentEntry{base: base, updated: updated})
			}
		case strings.HasPrefix(name, "cursor-"):
			if !updated.IsZero() && updated.Before(subagentCutoff) {
				_ = os.Remove(fullPath)
			}
		case strings.HasPrefix(name, "coordinator-"):
			if !updated.IsZero() && updated.Before(coordCutoff) {
				_ = os.Remove(fullPath)
				_ = os.Remove(filepath.Join(dir, base+".md"))
			}
		}
	}

	if len(subagents) > MaxCompactionSubagentEntries {
		sort.Slice(subagents, func(i, j int) bool {
			if subagents[i].updated.Equal(subagents[j].updated) {
				return subagents[i].base < subagents[j].base
			}
			return subagents[i].updated.Before(subagents[j].updated)
		})
		excess := len(subagents) - MaxCompactionSubagentEntries
		for i := 0; i < excess; i++ {
			base := subagents[i].base
			_ = os.Remove(filepath.Join(dir, base+".json"))
			_ = os.Remove(filepath.Join(dir, base+".md"))
		}
	}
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

	effectiveRepoRoot := strings.TrimSpace(repoRoot)
	if opts.Config == nil && effectiveRepoRoot != "" {
		if found, ferr := config.FindRepoRoot(effectiveRepoRoot); ferr == nil && found != "" {
			effectiveRepoRoot = found
		}
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, excluded, err := prepareHookConfig(ctx, effectiveRepoRoot, opts.Config, resolveOpts, false)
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

	resolvedRepo, err := resolveHookRepoRoot(effectiveRepoRoot)
	if err != nil {
		return nil, err
	}
	gitRoot, detectedBranch := resolveBranchPureFS(resolvedRepo)
	if cfg.Mode == config.ModeGlobal && gitRoot == "" {
		return &PersistTaskResult{
			OK:         true,
			Mode:       config.ModeGlobal,
			Skipped:    true,
			SkipReason: "non_git_global",
			Action:     "skipped",
		}, nil
	}
	storeRepo := resolvedRepo
	if cfg.Mode == config.ModeGlobal && gitRoot != "" {
		storeRepo = gitRoot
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
	if role != CompactionRoleCoordinator && role != CompactionRoleSubagent {
		return nil, newHooksError("invalid compaction ledger role %q (expected %q or %q)", prescreens.RedactSecretsInText(role), prescreens.RedactSecretsInText(CompactionRoleCoordinator), prescreens.RedactSecretsInText(CompactionRoleSubagent))
	}

	if role == CompactionRoleSubagent {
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
	if hasExisting && !opts.Replace && existing.CreatedAt != "" {
		createdAt = existing.CreatedAt
	}

	goal := strings.TrimSpace(opts.Goal)
	if goal == "" && hasExisting && !opts.Replace {
		goal = existing.Goal
	}
	phase := strings.TrimSpace(opts.Phase)
	if phase == "" && hasExisting && !opts.Replace {
		phase = existing.Phase
	}
	convID := strings.TrimSpace(opts.ConversationID)
	if convID == "" && hasExisting && !opts.Replace {
		convID = existing.ConversationID
	}

	rec := CoordinatorLedgerRecord{
		SchemaVersion:       CompactionLedgerSchemaVersion,
		LedgerID:            branchKey,
		Role:                CompactionRoleCoordinator,
		Branch:              branch,
		ConversationID:      convID,
		Goal:                prescreens.RedactSecretsInText(goal),
		Phase:               phase,
		LockedDecisions:     mergeDedupSlice(existing.LockedDecisions, opts.LockedDecisions, opts.Replace && opts.LockedDecisions != nil),
		NegativeConstraints: mergeDedupSlice(existing.NegativeConstraints, opts.NegativeConstraints, opts.Replace && opts.NegativeConstraints != nil),
		ActiveLanes:         mergeDedupSlice(existing.ActiveLanes, opts.ActiveLanes, opts.Replace && opts.ActiveLanes != nil),
		Milestones:          mergeDedupSlice(existing.Milestones, opts.Milestones, opts.Replace && opts.Milestones != nil),
		Notes:               mergeDedupSlice(existing.Notes, opts.Notes, opts.Replace && opts.Notes != nil),
		CreatedAt:           createdAt,
		UpdatedAt:           ts,
	}
	if opts.Replace {
		// On --replace, explicitly empty/omitted fields reset when caller did not provide them.
		rec.LockedDecisions = mergeDedupSlice(nil, opts.LockedDecisions, true)
		rec.NegativeConstraints = mergeDedupSlice(nil, opts.NegativeConstraints, true)
		rec.ActiveLanes = mergeDedupSlice(nil, opts.ActiveLanes, true)
		rec.Milestones = mergeDedupSlice(nil, opts.Milestones, true)
		rec.Notes = mergeDedupSlice(nil, opts.Notes, true)
	}
	saved := rec.RedactedCopy()
	jsonBytes, jerr := saved.MarshalJSON()
	if jerr != nil {
		return nil, jerr
	}
	if err := writeCompactionFileAtomic(jsonPath, append(jsonBytes, '\n')); err != nil {
		return nil, err
	}
	if err := writeCompactionFileAtomic(mdPath, []byte(formatCoordinatorLedgerMarkdown(saved))); err != nil {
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
