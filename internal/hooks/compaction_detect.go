package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const compactionCheckpointCoalesceSteps = 4

var subagentSenderRE = regexp.MustCompile(`sender=([^\s]+)`)

type transcriptLine struct {
	StepIndex       int      `json:"step_index"`
	Source          string   `json:"source"`
	Type            string   `json:"type"`
	Content         string   `json:"content"`
	TruncatedFields []string `json:"truncated_fields"`
	InputTokens     int      `json:"input_tokens"`
	CacheReadTokens int      `json:"cache_read_tokens"`
	OutputTokens    int      `json:"output_tokens"`
}

type transcriptCompactionSignals struct {
	checkpointStep  int
	tokenDropStep   int
	prevTotalTokens int
	currTotalTokens int
}

type transcriptInitialPrompt struct {
	prompt             string
	sender             string
	isSubagentEnvelope bool
}

func validateTranscriptRegularFile(path string) (os.FileInfo, string) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, "transcript_unavailable"
	}
	isLink, err := fsutil.IsSymlinkOrJunction(trimmed)
	if err != nil {
		return nil, "transcript_unavailable"
	}
	if isLink {
		return nil, "transcript_non_regular"
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return nil, "transcript_unavailable"
	}
	if !info.Mode().IsRegular() {
		return nil, "transcript_non_regular"
	}
	return info, ""
}

func readTranscriptTailLines(path string, size int64) ([]transcriptLine, string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "transcript_unavailable"
	}
	defer f.Close()

	discardLeadingPartial := false
	if size > MaxCompactionTailBytes {
		if _, serr := f.Seek(size-MaxCompactionTailBytes, io.SeekStart); serr != nil {
			return nil, "transcript_unavailable"
		}
		discardLeadingPartial = true
	}

	buf, err := io.ReadAll(io.LimitReader(f, MaxCompactionTailBytes+1))
	if err != nil {
		return nil, "transcript_unavailable"
	}
	if int64(len(buf)) > MaxCompactionTailBytes {
		buf = buf[:MaxCompactionTailBytes]
	}
	if discardLeadingPartial {
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		} else {
			return nil, ""
		}
	}

	rawLines := bytes.Split(buf, []byte{'\n'})
	nonEmpty := make([][]byte, 0, len(rawLines))
	for _, rl := range rawLines {
		t := bytes.TrimSpace(rl)
		if len(t) > 0 {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) > MaxCompactionTailLines {
		nonEmpty = nonEmpty[len(nonEmpty)-MaxCompactionTailLines:]
	}

	lines := make([]transcriptLine, 0, len(nonEmpty))
	for _, raw := range nonEmpty {
		var entry transcriptLine
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		lines = append(lines, entry)
	}
	return lines, ""
}

func detectCompactionSignals(lines []transcriptLine) transcriptCompactionSignals {
	var sig transcriptCompactionSignals
	allZeroStep := true
	for _, ln := range lines {
		if ln.StepIndex != 0 {
			allZeroStep = false
			break
		}
	}

	prevTotal := 0
	for i, ln := range lines {
		step := ln.StepIndex
		if allZeroStep {
			step = i + 1
		}
		src := strings.ToUpper(strings.TrimSpace(ln.Source))
		typ := strings.ToUpper(strings.TrimSpace(ln.Type))
		if src == "SYSTEM" && typ == "CHECKPOINT" {
			if step > sig.checkpointStep {
				sig.checkpointStep = step
			}
			continue
		}
		if src == "MODEL" && typ == "PLANNER_RESPONSE" {
			total := ln.InputTokens + ln.CacheReadTokens
			if total <= 0 {
				continue
			}
			if prevTotal >= CompactionTokenDropMinPrevTokens &&
				float64(total) <= float64(prevTotal)*CompactionTokenDropMaxRatio {
				if step > sig.tokenDropStep {
					sig.tokenDropStep = step
					sig.prevTotalTokens = prevTotal
					sig.currTotalTokens = total
				}
			}
			prevTotal = total
		}
	}
	return sig
}

func preferredTranscriptHeadPath(transcriptPath string) string {
	dir := filepath.Dir(transcriptPath)
	base := filepath.Base(transcriptPath)
	if !strings.EqualFold(base, "transcript_full.jsonl") {
		sibling := filepath.Join(dir, "transcript_full.jsonl")
		if _, reason := validateTranscriptRegularFile(sibling); reason == "" {
			return sibling
		}
	}
	return transcriptPath
}

func parseSubagentSystemEnvelope(content string) (prompt, sender string, ok bool) {
	if !strings.Contains(content, "[Message]") {
		return "", "", false
	}
	idx := strings.Index(content, "content=")
	if idx < 0 {
		return "", "", false
	}
	if m := subagentSenderRE.FindStringSubmatch(content[:idx]); len(m) == 2 {
		sender = strings.TrimSpace(m[1])
	}
	body := content[idx+len("content="):]
	if endIdx := strings.LastIndex(body, "\n</SYSTEM_MESSAGE>"); endIdx >= 0 {
		body = body[:endIdx]
	} else {
		body = strings.TrimSuffix(body, "</SYSTEM_MESSAGE>")
	}
	return strings.TrimSpace(body), sender, true
}

func readTranscriptInitialPromptFromFile(path string) (transcriptInitialPrompt, bool) {
	f, err := os.Open(path)
	if err != nil {
		return transcriptInitialPrompt{}, false
	}
	defer f.Close()

	buf, err := io.ReadAll(io.LimitReader(f, MaxCompactionHeadBytes+1))
	if err != nil {
		return transcriptInitialPrompt{}, false
	}
	if int64(len(buf)) > MaxCompactionHeadBytes {
		buf = buf[:MaxCompactionHeadBytes]
	}

	rawLines := bytes.Split(buf, []byte{'\n'})
	checked := 0
	for _, rl := range rawLines {
		t := bytes.TrimSpace(rl)
		if len(t) == 0 {
			continue
		}
		checked++
		if checked > MaxCompactionHeadLines {
			break
		}
		var entry transcriptLine
		if json.Unmarshal(t, &entry) != nil {
			continue
		}
		src := strings.ToUpper(strings.TrimSpace(entry.Source))
		typ := strings.ToUpper(strings.TrimSpace(entry.Type))
		if src == "SYSTEM_SDK" {
			continue
		}
		if src == "SYSTEM" && typ == "SYSTEM_MESSAGE" {
			if prompt, sender, ok := parseSubagentSystemEnvelope(entry.Content); ok {
				return transcriptInitialPrompt{
					prompt:             prompt,
					sender:             sender,
					isSubagentEnvelope: true,
				}, true
			}
			continue
		}
		if typ == "USER_INPUT" {
			return transcriptInitialPrompt{
				prompt:             entry.Content,
				sender:             "",
				isSubagentEnvelope: false,
			}, true
		}
		continue
	}
	return transcriptInitialPrompt{}, false
}

func readTranscriptInitialPrompt(transcriptPath string) (transcriptInitialPrompt, bool) {
	headPath := preferredTranscriptHeadPath(transcriptPath)
	if initPrompt, ok := readTranscriptInitialPromptFromFile(headPath); ok {
		return initPrompt, true
	}
	if headPath != transcriptPath {
		return readTranscriptInitialPromptFromFile(transcriptPath)
	}
	return transcriptInitialPrompt{}, false
}

func parseSubagentCreatedTime(rec SubagentLedgerRecord) time.Time {
	t, _ := parseCompactionTimestamp(rec.CreatedAt)
	return t
}

func isBetterSubagentCandidate(cand, best SubagentLedgerRecord, sender string) bool {
	if best.LedgerID == "" {
		return true
	}
	if sender != "" {
		candParentMatch := cand.ParentConversationID == sender
		bestParentMatch := best.ParentConversationID == sender
		if candParentMatch != bestParentMatch {
			return candParentMatch
		}
	}
	candTime := parseSubagentCreatedTime(cand)
	bestTime := parseSubagentCreatedTime(best)
	if !candTime.Equal(bestTime) {
		return candTime.After(bestTime)
	}
	return cand.LedgerID > best.LedgerID
}

func matchSubagentLedgerByPrompt(dir string, initPrompt transcriptInitialPrompt) (SubagentLedgerRecord, string, bool) {
	fullSHA, prefixSHA, prefixLen, _ := hashCompactionPrompt(initPrompt.prompt)
	if fullSHA == "" && prefixLen < CompactionMinPrefixMatchBytes {
		return SubagentLedgerRecord{}, "", false
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return SubagentLedgerRecord{}, "", false
	}
	var subagentEntries []os.DirEntry
	for _, de := range entries {
		name := de.Name()
		if !isSafeCompactionFilename(name) || de.IsDir() || !strings.HasPrefix(name, "subagent-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		dt := de.Type()
		if dt&os.ModeSymlink != 0 || (dt != 0 && !dt.IsRegular()) {
			continue
		}
		subagentEntries = append(subagentEntries, de)
	}
	if len(subagentEntries) > MaxCompactionStoreEntries {
		// os.ReadDir is sorted ascending; keep the newest tail when capping.
		subagentEntries = subagentEntries[len(subagentEntries)-MaxCompactionStoreEntries:]
	}

	var bestExact SubagentLedgerRecord
	var bestExactMD string
	var bestPrefix SubagentLedgerRecord
	var bestPrefixMD string

	for _, de := range subagentEntries {
		name := de.Name()
		jsonPath := filepath.Join(dir, name)
		data, rerr := readRegularCompactionDirEntry(jsonPath, de, MaxCompactionLedgerBytes)
		if rerr != nil {
			continue
		}
		var rec SubagentLedgerRecord
		if json.Unmarshal(data, &rec) != nil || rec.LedgerID == "" {
			continue
		}
		rec = rec.RedactedCopy()
		mdPath := filepath.Join(dir, strings.TrimSuffix(name, ".json")+".md")

		if fullSHA != "" && rec.PromptSHA256 != "" && rec.PromptSHA256 == fullSHA {
			if isBetterSubagentCandidate(rec, bestExact, initPrompt.sender) {
				bestExact = rec
				bestExactMD = mdPath
			}
			continue
		}
		if prefixLen >= CompactionMinPrefixMatchBytes && rec.PromptPrefixSHA256 != "" && rec.PromptPrefixSHA256 == prefixSHA {
			if initPrompt.sender != "" && rec.ParentConversationID != "" && rec.ParentConversationID != initPrompt.sender {
				continue
			}
			if isBetterSubagentCandidate(rec, bestPrefix, initPrompt.sender) {
				bestPrefix = rec
				bestPrefixMD = mdPath
			}
		}
	}

	if bestExact.LedgerID != "" {
		return bestExact, bestExactMD, true
	}
	if bestPrefix.LedgerID != "" {
		return bestPrefix, bestPrefixMD, true
	}
	return SubagentLedgerRecord{}, "", false
}

func correlateSubagentFromTranscript(
	dir, transcriptPath, convID string,
	cur *CompactionCursor,
) (rec SubagentLedgerRecord, mdPath string, matched bool, isSubagentEnvelope bool, initialUserPrompt string) {
	if cur != nil && cur.CorrelatedRole == CompactionRoleSubagent && cur.CorrelatedLedgerID != "" {
		if cached, _, cachedMD, ok := loadSubagentLedgerByID(dir, cur.CorrelatedLedgerID); ok {
			return cached, cachedMD, true, true, ""
		}
	}
	if strings.TrimSpace(transcriptPath) == "" {
		return SubagentLedgerRecord{}, "", false, false, ""
	}
	if _, reason := validateTranscriptRegularFile(transcriptPath); reason != "" {
		return SubagentLedgerRecord{}, "", false, false, ""
	}
	initPrompt, ok := readTranscriptInitialPrompt(transcriptPath)
	if !ok {
		return SubagentLedgerRecord{}, "", false, false, ""
	}
	isSubagentEnvelope = initPrompt.isSubagentEnvelope
	if !isSubagentEnvelope && strings.TrimSpace(initPrompt.prompt) != "" {
		initialUserPrompt = strings.TrimSpace(initPrompt.prompt)
	}
	if initPrompt.prompt == "" {
		return SubagentLedgerRecord{}, "", false, isSubagentEnvelope, initialUserPrompt
	}
	if cand, candMD, found := matchSubagentLedgerByPrompt(dir, initPrompt); found {
		if cur != nil && strings.TrimSpace(convID) != "" {
			cur.CorrelatedRole = CompactionRoleSubagent
			cur.CorrelatedLedgerID = cand.LedgerID
		}
		return cand, candMD, true, true, initialUserPrompt
	}
	return SubagentLedgerRecord{}, "", false, isSubagentEnvelope, initialUserPrompt
}

func newSubagentFollowupLedgerSummary(followup *SubagentFollowupRecord, followupMD string) *CompactLedgerSummary {
	return &CompactLedgerSummary{
		Present:      true,
		Role:         CompactionRoleSubagent,
		LedgerID:     followup.LedgerID,
		LedgerPath:   followupMD,
		UpdatedAt:    followup.UpdatedAt,
		InlineAnchor: renderSubagentFollowupBlock(followup, followupMD, MaxCompactionInlineSubagentBytes),
	}
}

func loadSubagentCompactLedgerSummary(
	storeRepo, transcriptPath, convID string,
	cfg *config.Config,
	resolveOpts config.ResolveOptions,
) (summary *CompactLedgerSummary, isSubagentEnvelope bool) {
	if cfg == nil || cfg.Mode == config.ModeExcluded || isCompactionHookDisabled(resolveOpts.Env) {
		return nil, false
	}
	resolvedStoreRepo, _, branch, ok := resolveCompactionStoreRepo(storeRepo, cfg)
	if !ok {
		return nil, false
	}
	dir, err := resolveCompactionStoreDir(resolvedStoreRepo, resolveOpts)
	if err != nil {
		return nil, false
	}
	var cur CompactionCursor
	trimmedConvID := strings.TrimSpace(convID)
	if trimmedConvID != "" {
		cur, _ = loadCompactionCursor(dir, trimmedConvID)
	}
	coordRec, _, _, hasCoord := loadCoordinatorLedger(dir, compactionBranchKey(branch, trimmedConvID))
	isKnownCoord := cur.CorrelatedRole == CompactionRoleCoordinator ||
		(hasCoord && coordRec.ConversationID != "" && trimmedConvID != "" && trimmedConvID == coordRec.ConversationID)
	followup, _, followupMD, hasFollowup := loadSubagentFollowupByConvID(dir, trimmedConvID)
	var followupPtr *SubagentFollowupRecord
	if hasFollowup && len(followup.Entries) > 0 {
		followupPtr = &followup
	}
	if strings.TrimSpace(transcriptPath) == "" {
		if followupPtr != nil && !isKnownCoord {
			return newSubagentFollowupLedgerSummary(followupPtr, followupMD), true
		}
		return nil, cur.CorrelatedRole == CompactionRoleSubagent
	}
	rec, mdPath, matched, isSubEnv, _ := correlateSubagentFromTranscript(dir, transcriptPath, trimmedConvID, &cur)
	if !matched {
		if followupPtr != nil && (isSubEnv || !isKnownCoord) {
			return newSubagentFollowupLedgerSummary(followupPtr, followupMD), true
		}
		return nil, isSubEnv || cur.CorrelatedRole == CompactionRoleSubagent
	}
	return &CompactLedgerSummary{
		Present:      true,
		Role:         CompactionRoleSubagent,
		LedgerID:     rec.LedgerID,
		LedgerPath:   mdPath,
		Domain:       rec.Domain,
		UpdatedAt:    rec.UpdatedAt,
		InlineAnchor: renderSubagentInlineAnchor(rec, mdPath, followupPtr, followupMD),
	}, true
}

func formatSubagentReanchorMarkdown(
	rec SubagentLedgerRecord,
	mdPath string,
	matched bool,
	followup *SubagentFollowupRecord,
	followupPath string,
) string {
	var b strings.Builder
	b.WriteString("## Maldrek Subagent Compaction Re-Anchor\n\n")
	if matched {
		red := rec.RedactedCopy()
		b.WriteString(renderSubagentInlineAnchor(red, mdPath, followup, followupPath))
		b.WriteString("\n\n")
		b.WriteString("### Mandatory Recovery Steps\n")
		if red.SpecialistSkill != "" {
			fmt.Fprintf(&b, "- Re-read your specialist skill %s and re-cite %s.\n",
				mdutil.FormatInlineCode(red.SpecialistSkill),
				mdutil.FormatInlineCode("Loaded skill: "+red.SpecialistSkill),
			)
		} else {
			b.WriteString("- Re-read your assigned specialist `SKILL.md` and re-cite `Loaded skill:`.\n")
		}
		if mdPath != "" {
			fmt.Fprintf(&b, "- Full persisted task ledger: %s.\n", mdutil.FormatInlineCode(sanitizeCompactSpecInline(mdPath)))
		}
	} else {
		b.WriteString("- Context compaction detected in a subagent conversation (no matching spawn ledger found).\n")
		if followup != nil && len(followup.Entries) > 0 {
			if block := renderSubagentFollowupBlock(followup, followupPath, MaxCompactionInlineSubagentBytes); block != "" {
				b.WriteByte('\n')
				b.WriteString(block)
				b.WriteByte('\n')
			}
		}
		b.WriteString("\n### Mandatory Recovery Steps\n")
		b.WriteString("- Re-read your assigned specialist `SKILL.md` and re-cite `Loaded skill:`.\n")
	}
	b.WriteString("- Stay strictly within your assigned slice/file ownership and obey all Hard Bans.\n")
	b.WriteString("- Do not claim Coordinator authority or mutate git/PRs outside your assigned role.\n")
	return prescreens.RedactSecretsInText(strings.TrimRight(b.String(), "\n"))
}

// CheckCompaction detects post-compaction state from a bounded tail read of
// transcriptPath (CHECKPOINT + token-drop fallback), correlates the active
// Coordinator or Subagent task ledger passively, persists an idempotency cursor,
// and returns bounded secret-redacted re-anchor markdown.
func CheckCompaction(
	ctx context.Context,
	repoRoot string,
	rawStdin []byte,
	opts CompactionCheckOptions,
) (*CompactionCheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	effectiveFormat := strings.ToLower(strings.TrimSpace(opts.Format))
	if isCompactionHookDisabled(opts.Env) {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            config.ModeGlobal,
			Compacted:       false,
			Skipped:         true,
			SkipReason:      "disabled_by_env",
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	var parsedInput GuardInput
	if len(bytes.TrimSpace(rawStdin)) > 0 {
		in, fmtName, perr := parseGuardStdinPayload(rawStdin, opts.Format)
		if perr == nil {
			parsedInput = in
			if effectiveFormat == "" {
				effectiveFormat = fmtName
			}
		} else if effectiveFormat == "" {
			effectiveFormat = HookFormatAntigravity
		}
	}
	if effectiveFormat == "" {
		effectiveFormat = HookFormatAntigravity
	}

	convID := firstNonEmptyString(opts.ConversationID, parsedInput.ConversationID, parsedInput.SessionID)
	transcriptPath := firstNonEmptyString(opts.TranscriptPath, parsedInput.TranscriptPath)

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, resolvedRepo, excluded, err := resolveActiveHookRepoConfig(
		ctx,
		firstNonEmptyString(repoRoot, parsedInput.Cwd, opts.FallbackRepoDir),
		opts.Config,
		resolveOpts,
		true,
	)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            config.ModeExcluded,
			Compacted:       false,
			Skipped:         true,
			SkipReason:      "excluded",
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	storeRepo, _, branch, ok := resolveCompactionStoreRepo(resolvedRepo, cfg)
	if !ok {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            config.ModeGlobal,
			Compacted:       false,
			Skipped:         true,
			SkipReason:      "non_git_global",
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	// Dynamic Coordinator turn evolution on PreInvocation (invocationNum == 0).
	// Zero disk writes when invocationNum > 0 or lastUserInput SHA is unchanged.
	invNum := opts.InvocationNum
	if invNum == nil {
		invNum = parsedInput.InvocationNum
	}
	lastUserInput := firstNonEmptyString(opts.LastUserInput, parsedInput.LastUserInput)
	now := compactionNow(opts.Now)
	if (invNum == nil || *invNum == 0) &&
		strings.TrimSpace(lastUserInput) != "" &&
		strings.TrimSpace(parsedInput.AgentType) == "" &&
		!strings.HasPrefix(strings.TrimSpace(lastUserInput), "[Message]") {
		if dir, derr := resolveCompactionStoreDir(storeRepo, resolveOpts); derr == nil {
			skipTurnCapture := false
			if convID != "" {
				if cur, hasCur := loadCompactionCursor(dir, convID); hasCur && cur.CorrelatedRole == CompactionRoleSubagent {
					skipTurnCapture = true
				}
			}
			if !skipTurnCapture &&
				strings.EqualFold(effectiveFormat, HookFormatAntigravity) &&
				strings.TrimSpace(lookupEnv(opts.Env, "MALDREK_LEAD_CONVERSATION_ID")) != "" &&
				!isAntigravityLeadSession(opts.Env, convID) {
				skipTurnCapture = true
			}
			if !skipTurnCapture {
				branchKey := compactionBranchKey(branch, convID)
				existing, _, _, hasExisting := loadCoordinatorLedger(dir, branchKey)
				if convID != "" {
					if fu, _, _, hasFU := loadSubagentFollowupByConvID(dir, convID); hasFU && len(fu.Entries) > 0 && (!hasExisting || existing.ConversationID != convID) {
						skipTurnCapture = true
					}
				}
				if !skipTurnCapture {
					normInput, _, _ := normalizeCompactionPrompt(lastUserInput)
					inputSHA := sha256Hex(normInput)
					if !hasExisting || (inputSHA != "" && existing.LastUserInputSHA256 != inputSHA) || (convID != "" && existing.ConversationID != convID) {
						_, _ = syncCoordinatorLedgerAtDir(dir, storeRepo, branch, cfg, resolveOpts, CoordinatorSnapshotHints{
							Branch:                branch,
							BaseRef:               opts.BaseRef,
							ConversationID:        convID,
							RefreshConversationID: convID != "",
							LastUserInput:         lastUserInput,
							RecordUserDirective:   inputSHA != "" && (!hasExisting || existing.LastUserInputSHA256 != inputSHA),
							Harnesses:             opts.Harnesses,
							HomeDir:               opts.HomeDir,
							Config:                cfg,
							Env:                   opts.Env,
							Platform:              opts.Platform,
							Now:                   opts.Now,
						}, now, true)
					}
				}
			}
		}
	}

	info, skipReason := validateTranscriptRegularFile(transcriptPath)
	if skipReason != "" {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            cfg.Mode,
			Compacted:       false,
			Skipped:         true,
			SkipReason:      skipReason,
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	lines, readSkip := readTranscriptTailLines(transcriptPath, info.Size())
	if readSkip != "" {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            cfg.Mode,
			Compacted:       false,
			Skipped:         true,
			SkipReason:      readSkip,
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	sig := detectCompactionSignals(lines)
	if sig.checkpointStep == 0 && sig.tokenDropStep == 0 {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            cfg.Mode,
			Compacted:       false,
			DetectionSignal: "none",
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	dir, err := resolveCompactionStoreDir(storeRepo, resolveOpts)
	if err != nil {
		return nil, err
	}
	cur, hasCursor := loadCompactionCursor(dir, convID)
	if !hasCursor {
		cur = CompactionCursor{
			SchemaVersion:  CompactionCursorSchemaVersion,
			ConversationID: convID,
		}
	}

	var (
		signalName   string
		detectedStep int
	)
	if sig.checkpointStep > 0 && sig.checkpointStep > cur.LastCheckpointStep {
		signalName = "checkpoint"
		detectedStep = sig.checkpointStep
	} else if sig.tokenDropStep > 0 &&
		sig.tokenDropStep > cur.LastTokenDropStep &&
		(cur.LastCheckpointStep == 0 || sig.tokenDropStep > cur.LastCheckpointStep+compactionCheckpointCoalesceSteps) &&
		(sig.checkpointStep == 0 || sig.tokenDropStep > sig.checkpointStep+compactionCheckpointCoalesceSteps) {
		signalName = "token_drop"
		detectedStep = sig.tokenDropStep
	} else {
		return &CompactionCheckResult{
			OK:              true,
			Mode:            cfg.Mode,
			Compacted:       true,
			AlreadyInjected: true,
			DetectionSignal: "none",
			EffectiveFormat: effectiveFormat,
		}, nil
	}

	subRec, subMDPath, subMatched, isSubagentEnvelope, initialUserPrompt := correlateSubagentFromTranscript(dir, transcriptPath, convID, &cur)
	followup, _, followupMD, hasFollowup := loadSubagentFollowupByConvID(dir, convID)
	var followupPtr *SubagentFollowupRecord
	if hasFollowup && len(followup.Entries) > 0 {
		followupPtr = &followup
	}
	coordRec, _, _, hasCoord := loadCoordinatorLedger(dir, compactionBranchKey(branch, convID))
	trimmedConvID := strings.TrimSpace(convID)
	isKnownCoord := cur.CorrelatedRole == CompactionRoleCoordinator ||
		(hasCoord && coordRec.ConversationID != "" && trimmedConvID != "" && trimmedConvID == coordRec.ConversationID)
	isSubagent := isSubagentEnvelope ||
		strings.TrimSpace(parsedInput.AgentType) != "" ||
		cur.CorrelatedRole == CompactionRoleSubagent ||
		(followupPtr != nil && !isKnownCoord)
	if !isSubagent && lastUserInput == "" && initialUserPrompt != "" {
		lastUserInput = initialUserPrompt
	}

	var (
		role     string
		ledger   *CompactLedgerSummary
		injected string
	)
	if subMatched {
		role = CompactionRoleSubagent
		ledger = &CompactLedgerSummary{
			Present:      true,
			Role:         CompactionRoleSubagent,
			LedgerID:     subRec.LedgerID,
			LedgerPath:   subMDPath,
			Domain:       subRec.Domain,
			UpdatedAt:    subRec.UpdatedAt,
			InlineAnchor: renderSubagentInlineAnchor(subRec, subMDPath, followupPtr, followupMD),
		}
		injected = formatSubagentReanchorMarkdown(subRec, subMDPath, true, followupPtr, followupMD)
		cur.CorrelatedRole = CompactionRoleSubagent
		cur.CorrelatedLedgerID = subRec.LedgerID
	} else if isSubagent {
		role = CompactionRoleSubagent
		if followupPtr != nil {
			ledger = newSubagentFollowupLedgerSummary(followupPtr, followupMD)
		}
		injected = formatSubagentReanchorMarkdown(SubagentLedgerRecord{}, "", false, followupPtr, followupMD)
		cur.CorrelatedRole = CompactionRoleSubagent
	} else {
		role = CompactionRoleCoordinator
		remCfg := cfg
		if opts.Config == nil && cfg.Mode == config.ModeGlobal {
			remCfg = nil
		}
		rem, rerr := BuildCompactReminder(ctx, storeRepo, CompactReminderOptions{
			Event:          GuardEventPreInvocation,
			BaseRef:        opts.BaseRef,
			HomeDir:        opts.HomeDir,
			Harnesses:      opts.Harnesses,
			Format:         effectiveFormat,
			ConversationID: convID,
			LastUserInput:  lastUserInput,
			Config:         remCfg,
			Env:            opts.Env,
			Platform:       opts.Platform,
		})
		if rerr == nil && rem != nil {
			ledger = rem.CompactionLedger
			injected = rem.ReminderMarkdown
		} else {
			ledger = loadCoordinatorCompactLedgerSummary(storeRepo, branch, convID, cfg, resolveOpts)
			if ledger != nil && ledger.Present {
				injected = "## Maldrek Coordinator Compaction Re-Anchor\n\n### Active Compaction Ledger\n" + ledger.InlineAnchor
			}
		}
		cur.CorrelatedRole = CompactionRoleCoordinator
	}

	injected = prescreens.RedactSecretsInText(injected)

	if signalName == "checkpoint" {
		if sig.checkpointStep > cur.LastCheckpointStep {
			cur.LastCheckpointStep = sig.checkpointStep
		}
		if sig.tokenDropStep > cur.LastTokenDropStep && sig.tokenDropStep <= sig.checkpointStep+compactionCheckpointCoalesceSteps {
			cur.LastTokenDropStep = sig.tokenDropStep
		}
	} else if sig.tokenDropStep > cur.LastTokenDropStep {
		cur.LastTokenDropStep = sig.tokenDropStep
	}
	cur.ConversationID = convID
	cur.LastInjectedAt = now.Format(time.RFC3339Nano)
	_ = saveCompactionCursor(dir, cur, now)

	res := &CompactionCheckResult{
		OK:                true,
		Mode:              cfg.Mode,
		Compacted:         true,
		DetectionSignal:   signalName,
		DetectedStepIndex: detectedStep,
		PrevTotalTokens:   sig.prevTotalTokens,
		CurrTotalTokens:   sig.currTotalTokens,
		Role:              role,
		Ledger:            ledger,
		EffectiveFormat:   effectiveFormat,
		InjectedMarkdown:  injected,
	}
	red := res.RedactedCopy()
	return &red, nil
}
