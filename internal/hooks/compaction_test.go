package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func writeJSONLLines(t *testing.T, path string, lines []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir transcript dir: %v", err)
	}
	var buf bytes.Buffer
	for _, ln := range lines {
		b, err := json.Marshal(ln)
		if err != nil {
			t.Fatalf("marshal jsonl line: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write transcript %s: %v", path, err)
	}
}

func TestCompactionCoordinatorLedgerCRUDMergeReplaceClearAndPerms(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1) +
		"\n[maldrek.workflow]\nstate_machine = \"off\"\nplan_confirmation = \"off\"\n\n[maldrek.specialists]\narchitect_handoff = \"off\"\n"
	repo, home, env := initTestGitRepo(t, strictTOML)
	fixedNow := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	// 1. Initial persist creates 0o600 JSON + MD files outside the repository.
	res1, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:                CompactionRoleCoordinator,
		ConversationID:      "conv-coord-1",
		Goal:                "Implement item 8.3 compaction persistence",
		Phase:               "S4",
		LockedDecisions:     []string{"D1 zero repo footprint", "D2 strict protojson"},
		NegativeConstraints: []string{"No new internal packages"},
		ActiveLanes:         []string{"Slice D testing"},
		Milestones:          []string{"Spec v1 saved"},
		Notes:               []string{"Owner approved docs/intent.md 1.35"},
		HomeDir:             home,
		Env:                 env,
		Now:                 func() time.Time { return fixedNow },
	})
	if err != nil || !res1.OK || res1.Action != "persisted" || res1.Role != CompactionRoleCoordinator {
		t.Fatalf("PersistCompactionTask(1) = (%+v, %v)", res1, err)
	}
	if strings.HasPrefix(filepath.Clean(res1.LedgerPath), filepath.Clean(repo)+string(os.PathSeparator)) {
		t.Fatalf("ledger path %q leaked inside repository %q", res1.LedgerPath, repo)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{res1.LedgerPath, res1.MetadataPath} {
			info, serr := os.Stat(p)
			if serr != nil {
				t.Fatalf("stat %s: %v", p, serr)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("%s perm = %o, want 0600", p, perm)
			}
		}
	}

	// 2. Second persist merges & deduplicates without losing existing fields.
	res2, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		LockedDecisions: []string{"D2 strict protojson", "D8 plugin dedup"},
		ActiveLanes:     []string{"Slice E docs"},
		HomeDir:         home,
		Env:             env,
		Now:             func() time.Time { return fixedNow.Add(time.Minute) },
	})
	if err != nil || !res2.OK || res2.LedgerID != res1.LedgerID {
		t.Fatalf("PersistCompactionTask(2) = (%+v, %v)", res2, err)
	}
	data, err := os.ReadFile(res2.MetadataPath)
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var merged CoordinatorLedgerRecord
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatalf("unmarshal coordinator ledger: %v", err)
	}
	if merged.Goal != "Implement item 8.3 compaction persistence" || merged.Phase != "S4" {
		t.Errorf("merge lost goal/phase: %+v", merged)
	}
	if !slices.Equal(merged.LockedDecisions, []string{"D1 zero repo footprint", "D2 strict protojson", "D8 plugin dedup"}) {
		t.Errorf("unexpected merged LockedDecisions: %v", merged.LockedDecisions)
	}
	if !slices.Equal(merged.ActiveLanes, []string{"Slice D testing", "Slice E docs"}) {
		t.Errorf("unexpected merged ActiveLanes: %v", merged.ActiveLanes)
	}

	// 3. --replace resets omitted slice fields and overwrites supplied ones.
	res3, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		Replace:         true,
		Goal:            "Replaced goal",
		Phase:           "S6",
		LockedDecisions: []string{"Only this decision"},
		HomeDir:         home,
		Env:             env,
		Now:             func() time.Time { return fixedNow.Add(2 * time.Minute) },
	})
	if err != nil || !res3.OK {
		t.Fatalf("PersistCompactionTask(replace) = (%+v, %v)", res3, err)
	}
	dataRep, err := os.ReadFile(res3.MetadataPath)
	if err != nil {
		t.Fatalf("read replaced metadata: %v", err)
	}
	var replaced CoordinatorLedgerRecord
	if err := json.Unmarshal(dataRep, &replaced); err != nil {
		t.Fatalf("unmarshal replaced coordinator ledger: %v", err)
	}
	if replaced.Goal != "Replaced goal" || replaced.Phase != "S6" ||
		!slices.Equal(replaced.LockedDecisions, []string{"Only this decision"}) ||
		len(replaced.ActiveLanes) != 0 || len(replaced.Notes) != 0 {
		t.Errorf("replace mismatch: %+v", replaced)
	}

	// 4. --clear deletes both .json and .md and is idempotent.
	clr, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:    CompactionRoleCoordinator,
		Clear:   true,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return fixedNow.Add(3 * time.Minute) },
	})
	if err != nil || !clr.OK || clr.Action != "cleared" {
		t.Fatalf("PersistCompactionTask(clear) = (%+v, %v)", clr, err)
	}
	for _, p := range []string{clr.LedgerPath, clr.MetadataPath} {
		if _, serr := os.Stat(p); !os.IsNotExist(serr) {
			t.Errorf("expected %s deleted after clear, stat err=%v", p, serr)
		}
	}
}

func TestCompactionSubagentPassivePersistenceAllowDenyAndRequireSkillsFalse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1) +
		"\n[maldrek.workflow]\nstate_machine = \"off\"\nplan_confirmation = \"off\"\n\n[maldrek.specialists]\narchitect_handoff = \"off\"\n"
	repo, home, env := initTestGitRepo(t, strictTOML)
	validBackendSkill := strings.Join([]string{
		"---",
		"name: maldrek-tailored-backend",
		"description: \"Tailored backend specialist for compaction persistence tests.\"",
		"tailored: true",
		"domain: backend",
		"maldrek_version: \"2.0.0\"",
		"stack_manifest_hash: \"0000000000000000000000000000000000000000000000000000000000000000\"",
		"rules_hash: \"0000000000000000000000000000000000000000000000000000000000000000\"",
		"generated_at: \"2026-12-29T00:00:00Z\"",
		"---",
		"",
		"# Backend Specialist",
		"",
		"## Scope & Stack Context",
		"- Go static binary built with standard library idioms across supported operating systems.",
		"- Covers CLI subcommands, repository configuration loading, and deterministic validation helpers.",
		"",
		"## Core Invariants & Architecture Rules",
		"- Maintain explicit error propagation, deterministic output ordering, and root-contained filesystem operations.",
		"- Keep configuration schemas synchronized across shared project settings and local override layers.",
		"",
		"## Domain Failure Modes & Anti-Patterns",
		"- Reject unvalidated relative paths and partial multi-file state mutations on failure.",
		"- Never silently ignore parse errors or rely on nondeterministic map iteration order in output.",
		"",
		"## Security & Performance Pitfalls",
		"- Enforce strict byte caps and redact secrets before serializing structured JSON payloads.",
		"- Compile regular expressions once at package initialization and avoid unbounded reader calls.",
		"",
		"## Testing & Verification Idioms",
		"- Write table-driven unit tests using isolated temporary directories and deterministic clocks.",
		"- Run race-enabled Go tests across all modified packages before delivering any changes.",
		"",
		"## Workflow & Bar Guardrails",
		"- Honor repository intent documents, keep test inventories synchronized, and respect protected file locks.",
		"- Never weaken safety checks or bypass verification gates prior to delivering repository changes.",
		"",
	}, "\n")
	writeTestFile(t, filepath.Join(repo, ".maldrek", "specialists", "backend", "SKILL.md"), validBackendSkill, 0o644)

	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	countSubagentLedgers := func() int {
		entries, rerr := os.ReadDir(storeDir)
		if rerr != nil {
			return 0
		}
		n := 0
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "subagent-") && strings.HasSuffix(e.Name(), ".json") {
				n++
			}
		}
		return n
	}

	// 1. Denied unbound subagent spawn MUST NOT persist any ledger.
	denyPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "parent-conv-1",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-deny",
			"name": "invoke_subagent",
			"args": map[string]any{"TypeName": "research", "Prompt": "Unbound prompt should not persist."},
		},
	})
	decDeny, err := EvaluateGuard(ctx, repo, denyPayload, GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatAntigravity, HomeDir: home, Env: env})
	if err != nil || decDeny.Decision != GuardDecisionDeny || decDeny.Rule != "unbound_subagent_spawn" {
		t.Fatalf("expected deny/unbound_subagent_spawn, got (%+v, %v)", decDeny, err)
	}
	if got := countSubagentLedgers(); got != 0 {
		t.Fatalf("denied spawn persisted %d subagent ledger(s), want 0", got)
	}

	// 2. Bound allowed subagent spawn (len(required) == 0) persists ledger.
	allowPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "parent-conv-1",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-allow-1",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "self",
				"Role":     "Backend Implementer",
				"Model":    "pro",
				"Prompt":   "Read .maldrek/specialists/backend/SKILL.md and cite Loaded skill: backend. Implement slice A cleanly.",
			},
		},
	})
	decAllow, err := EvaluateGuard(ctx, repo, allowPayload, GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatAntigravity, HomeDir: home, Env: env})
	if err != nil || decAllow.Decision != GuardDecisionAllow {
		t.Fatalf("expected allow for bound spawn, got (%+v, %v)", decAllow, err)
	}
	if got := countSubagentLedgers(); got != 1 {
		t.Fatalf("allowed spawn persisted %d subagent ledger(s), want 1", got)
	}

	// 3. Allowed via allow-once (unbound_subagent_spawn grant) also persists ledger.
	allowOnceCfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if _, err := sweepreceipt.GrantAllowOnce(ctx, repo, sweepreceipt.AllowOnceOptions{
		Action:  sweepreceipt.AllowActionAll,
		Reason:  "owner approved for test",
		HomeDir: home,
		Env:     env,
		Config:  allowOnceCfg,
	}); err != nil {
		t.Fatalf("GrantAllowOnce: %v", err)
	}
	aoPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "parent-conv-1",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-allow-once",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "research",
				"Prompt":   "Allow-once authorized research task for compaction persistence test.",
			},
		},
	})
	decAO, err := EvaluateGuard(ctx, repo, aoPayload, GuardOptions{Event: GuardEventPreToolUse, Format: HookFormatAntigravity, HomeDir: home, Env: env})
	if err != nil || decAO.Decision != GuardDecisionAllow {
		t.Fatalf("expected allow-once spawn to succeed, got (%+v, %v)", decAO, err)
	}
	if got := countSubagentLedgers(); got != 2 {
		t.Fatalf("allow-once spawn persisted %d total subagent ledger(s), want 2", got)
	}

	// 4. require_specialist_skills = false STILL persists from units directly.
	unreqCfg := *allowOnceCfg
	unreqCfg.RequireSpecialistSkills = false
	unreqPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "parent-conv-2",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-unreq",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "research",
				"Prompt":   "Task dispatched with require_specialist_skills disabled in local config.",
			},
		},
	})
	decUnreq, err := EvaluateGuard(ctx, repo, unreqPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  &unreqCfg,
		HomeDir: home,
		Env:     env,
	})
	if err != nil || decUnreq.Decision != GuardDecisionAllow {
		t.Fatalf("expected allow with require_specialist_skills=false, got (%+v, %v)", decUnreq, err)
	}
	if got := countSubagentLedgers(); got != 3 {
		t.Fatalf("require_specialist_skills=false spawn persisted %d total subagent ledger(s), want 3", got)
	}
}

func TestCompactionTTLPruningAndSubagentCap(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "compaction-ttl-store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	// Expired subagent (> 7d), fresh subagent (< 7d), expired cursor (> 7d), expired coordinator (> 30d), active coordinator (< 30d).
	expiredSub := SubagentLedgerRecord{
		SchemaVersion: 1,
		LedgerID:      "20261201T000000Z-aaaaaaaaaaaa",
		Role:          CompactionRoleSubagent,
		UpdatedAt:     now.Add(-CompactionDefaultTTL - time.Hour).Format(time.RFC3339Nano),
	}
	freshSub := SubagentLedgerRecord{
		SchemaVersion: 1,
		LedgerID:      "20261228T000000Z-bbbbbbbbbbbb",
		Role:          CompactionRoleSubagent,
		UpdatedAt:     now.Add(-24 * time.Hour).Format(time.RFC3339Nano),
	}
	expiredCur := CompactionCursor{
		SchemaVersion:  1,
		ConversationID: "expired-conv",
		UpdatedAt:      now.Add(-CompactionDefaultTTL - time.Hour).Format(time.RFC3339Nano),
	}
	expiredCoord := CoordinatorLedgerRecord{
		SchemaVersion: 1,
		LedgerID:      "old-branch",
		Role:          CompactionRoleCoordinator,
		UpdatedAt:     now.Add(-CompactionCoordinatorTTL - time.Hour).Format(time.RFC3339Nano),
	}
	activeCoord := CoordinatorLedgerRecord{
		SchemaVersion: 1,
		LedgerID:      "active-branch",
		Role:          CompactionRoleCoordinator,
		UpdatedAt:     now.Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano),
	}

	writeJSON := func(name string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, name), string(b), 0o600)
	}
	writeJSON("subagent-"+expiredSub.LedgerID+".json", expiredSub)
	writeTestFile(t, filepath.Join(dir, "subagent-"+expiredSub.LedgerID+".md"), "# old\n", 0o600)
	writeJSON("subagent-"+freshSub.LedgerID+".json", freshSub)
	writeTestFile(t, filepath.Join(dir, "subagent-"+freshSub.LedgerID+".md"), "# fresh\n", 0o600)
	writeJSON("cursor-expired000000001.json", expiredCur)
	writeJSON("coordinator-old-branch.json", expiredCoord)
	writeTestFile(t, filepath.Join(dir, "coordinator-old-branch.md"), "# old coord\n", 0o600)
	writeJSON("coordinator-active-branch.json", activeCoord)
	writeTestFile(t, filepath.Join(dir, "coordinator-active-branch.md"), "# active coord\n", 0o600)

	pruneCompactionStore(dir, now)

	for _, gone := range []string{
		"subagent-" + expiredSub.LedgerID + ".json",
		"subagent-" + expiredSub.LedgerID + ".md",
		"cursor-expired000000001.json",
		"coordinator-old-branch.json",
		"coordinator-old-branch.md",
	} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("expected expired %s to be pruned (stat err=%v)", gone, err)
		}
	}
	for _, kept := range []string{
		"subagent-" + freshSub.LedgerID + ".json",
		"subagent-" + freshSub.LedgerID + ".md",
		"coordinator-active-branch.json",
		"coordinator-active-branch.md",
	} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("expected active %s to be kept: %v", kept, err)
		}
	}

	// Verify MaxCompactionSubagentEntries (64) cap removes oldest entries.
	capDir := filepath.Join(t.TempDir(), "compaction-cap-store")
	if err := os.MkdirAll(capDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxCompactionSubagentEntries+6; i++ {
		id := fmt.Sprintf("20261229T0000%02dZ-%012x", i%60, i)
		rec := SubagentLedgerRecord{
			SchemaVersion: 1,
			LedgerID:      id,
			Role:          CompactionRoleSubagent,
			UpdatedAt:     now.Add(-time.Duration(MaxCompactionSubagentEntries+6-i) * time.Minute).Format(time.RFC3339Nano),
		}
		b, _ := json.Marshal(rec)
		writeTestFile(t, filepath.Join(capDir, "subagent-"+id+".json"), string(b), 0o600)
		writeTestFile(t, filepath.Join(capDir, "subagent-"+id+".md"), "# cap\n", 0o600)
	}
	pruneCompactionStore(capDir, now)
	entries, err := os.ReadDir(capDir)
	if err != nil {
		t.Fatal(err)
	}
	remainingJSON := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "subagent-") && strings.HasSuffix(e.Name(), ".json") {
			remainingJSON++
		}
	}
	if remainingJSON != MaxCompactionSubagentEntries {
		t.Fatalf("after cap prune remaining subagent JSON = %d, want %d", remainingJSON, MaxCompactionSubagentEntries)
	}
}

func TestCompactionSecretRedactionAcrossAllSurfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	secret := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	res, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		ConversationID:  "conv-secret",
		Goal:            "Protect token " + secret,
		LockedDecisions: []string{"Never leak " + secret},
		Notes:           []string{"Audit saw " + secret},
		HomeDir:         home,
		Env:             env,
		Now:             func() time.Time { return now },
	})
	if err != nil || !res.OK {
		t.Fatalf("PersistCompactionTask(secret): (%+v, %v)", res, err)
	}
	for _, p := range []string{res.MetadataPath, res.LedgerPath} {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s leaked raw secret", p)
		}
		if !strings.Contains(string(raw), "REDACTED") {
			t.Errorf("%s missing REDACTED marker", p)
		}
	}

	// Verify RedactedCopy & MarshalJSON on CompactionCheckResult and FormatAntigravityPreInvocationOutput.
	chk := CompactionCheckResult{
		OK:               true,
		Mode:             config.ModeProject,
		Compacted:        true,
		InjectedMarkdown: "Re-anchor note with " + secret,
		Ledger: &CompactLedgerSummary{
			Present:      true,
			Role:         CompactionRoleCoordinator,
			InlineAnchor: "anchor " + secret,
		},
	}
	jBytes, err := chk.MarshalJSON()
	if err != nil {
		t.Fatalf("CompactionCheckResult.MarshalJSON: %v", err)
	}
	if strings.Contains(string(jBytes), secret) || !strings.Contains(string(jBytes), "REDACTED") {
		t.Errorf("MarshalJSON redaction failed: %s", string(jBytes))
	}
	wire, err := FormatAntigravityPreInvocationOutput(&chk)
	if err != nil {
		t.Fatalf("FormatAntigravityPreInvocationOutput: %v", err)
	}
	if strings.Contains(string(wire), secret) || !strings.Contains(string(wire), "REDACTED") {
		t.Errorf("injectSteps wire redaction failed: %s", string(wire))
	}

	// Verify BuildCompactReminder surfaces redacted Coordinator ledger across native harnesses.
	rem, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		ConversationID: "conv-secret",
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder: %v", err)
	}
	if rem.CompactionLedger == nil || !rem.CompactionLedger.Present {
		t.Fatalf("BuildCompactReminder missing CompactionLedger summary: %+v", rem.CompactionLedger)
	}
	if strings.Contains(rem.ReminderMarkdown, secret) || !strings.Contains(rem.ReminderMarkdown, "### Active Compaction Ledger") {
		t.Errorf("BuildCompactReminder markdown redaction/section failed:\n%s", rem.ReminderMarkdown)
	}
}

func TestCompactionBoundedTailDetectionCoalescingAndIdempotency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	// 1. Bounded 256 KiB tail read on > 1 MiB transcript with malformed JSONL line.
	bigPath := filepath.Join(t.TempDir(), "big-transcript.jsonl")
	var bigBuf bytes.Buffer
	bigPad := strings.Repeat("x", 2048)
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&bigBuf, "{\"step_index\":%d,\"source\":\"USER\",\"type\":\"USER_INPUT\",\"content\":\"%s\"}\n", i, bigPad)
	}
	bigBuf.WriteString("{malformed partial line\n")
	bigBuf.WriteString("{\"step_index\":601,\"source\":\"SYSTEM\",\"type\":\"CHECKPOINT\",\"content\":\"compacted\"}\n")
	bigBuf.WriteString("{\"step_index\":602,\"source\":\"MODEL\",\"type\":\"PLANNER_RESPONSE\",\"input_tokens\":140000,\"cache_read_tokens\":10000}\n")
	bigBuf.WriteString("{\"step_index\":603,\"source\":\"MODEL\",\"type\":\"PLANNER_RESPONSE\",\"input_tokens\":40000,\"cache_read_tokens\":5000}\n")
	if err := os.WriteFile(bigPath, bigBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write big transcript: %v", err)
	}
	if bigBuf.Len() <= 1<<20 {
		t.Fatalf("expected big transcript > 1 MiB, got %d", bigBuf.Len())
	}

	res1, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: bigPath,
		ConversationID: "conv-big-1",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !res1.OK || !res1.Compacted || res1.AlreadyInjected || res1.DetectionSignal != "checkpoint" || res1.DetectedStepIndex != 601 {
		t.Fatalf("CheckCompaction(big CHECKPOINT) = (%+v, %v)", res1, err)
	}
	// Verify strict Antigravity protojson output has zero unknown keys.
	wire1, err := FormatAntigravityPreInvocationOutput(res1)
	if err != nil {
		t.Fatalf("FormatAntigravityPreInvocationOutput: %v", err)
	}
	var parsedWire map[string]any
	if err := json.Unmarshal(wire1, &parsedWire); err != nil {
		t.Fatalf("unmarshal protojson wire: %v (%s)", err, string(wire1))
	}
	if len(parsedWire) != 1 || parsedWire["injectSteps"] == nil {
		t.Fatalf("unexpected top-level protojson keys: %v", parsedWire)
	}
	steps, ok := parsedWire["injectSteps"].([]any)
	if !ok || len(steps) != 1 {
		t.Fatalf("unexpected injectSteps shape: %#v", parsedWire["injectSteps"])
	}
	stepObj, _ := steps[0].(map[string]any)
	sysMsg, _ := stepObj["systemMessage"].(map[string]any)
	if len(stepObj) != 1 || len(sysMsg) != 1 || sysMsg["systemMessage"] == "" {
		t.Fatalf("unexpected nested systemMessage shape: %#v", stepObj)
	}

	// 2. Repeat PreInvocation (including coalesced token drop at step 603 <= 601+4) -> already_injected -> {}.
	res2, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: bigPath,
		ConversationID: "conv-big-1",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now.Add(5 * time.Second) },
	})
	if err != nil || !res2.Compacted || !res2.AlreadyInjected {
		t.Fatalf("CheckCompaction(repeat coalesced) = (%+v, %v), want already_injected", res2, err)
	}
	wire2, err := FormatAntigravityPreInvocationOutput(res2)
	if err != nil || string(wire2) != "{}" {
		t.Fatalf("FormatAntigravityPreInvocationOutput(already_injected) = (%s, %v), want {}", string(wire2), err)
	}

	// 3. Standalone PLANNER_RESPONSE token-drop (>= 100k -> <= 50%) triggers when no CHECKPOINT exists.
	dropPath := filepath.Join(t.TempDir(), "token-drop.jsonl")
	writeJSONLLines(t, dropPath, []map[string]any{
		{"step_index": 1, "source": "USER", "type": "USER_INPUT", "content": "Long session prompt"},
		{"step_index": 20, "source": "MODEL", "type": "PLANNER_RESPONSE", "input_tokens": 100000, "cache_read_tokens": 20000},
		{"step_index": 21, "source": "MODEL", "type": "PLANNER_RESPONSE", "input_tokens": 40000, "cache_read_tokens": 10000},
	})
	dropRes, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: dropPath,
		ConversationID: "conv-drop-1",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !dropRes.Compacted || dropRes.AlreadyInjected || dropRes.DetectionSignal != "token_drop" || dropRes.DetectedStepIndex != 21 {
		t.Fatalf("CheckCompaction(token_drop) = (%+v, %v)", dropRes, err)
	}
}

func TestCompactionSubagentCorrelationTruncationAndUnregisteredEnvelope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	longPrompt := "You are the Testing specialist implementing Slice D for Item 8.3. " +
		strings.Repeat("Keep tests deterministic and isolated with named sentinel dirs. ", 12) +
		"UNIQUE_END_MARKER_83"

	persisted, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleSubagent,
		ConversationID:  "parent-conv-99",
		Domain:          "testing",
		SpecialistSkill: ".maldrek/specialists/testing/SKILL.md",
		WorkerRoleLabel: "Testing Specialist",
		Model:           "pro",
		Prompt:          longPrompt,
		HomeDir:         home,
		Env:             env,
		Now:             func() time.Time { return now },
	})
	if err != nil || !persisted.OK || persisted.Role != CompactionRoleSubagent {
		t.Fatalf("persist subagent ledger: (%+v, %v)", persisted, err)
	}

	// 1. Truncated transcript.jsonl + sibling transcript_full.jsonl exact correlation.
	dirFull := filepath.Join(t.TempDir(), "sub-full")
	truncPath := filepath.Join(dirFull, "transcript.jsonl")
	fullPath := filepath.Join(dirFull, "transcript_full.jsonl")
	truncEnvelope := fmt.Sprintf("[Message] timestamp=2026-12-29T04:00:00Z sender=parent-conv-99 priority=MESSAGE_PRIORITY_HIGH content=%s\n<truncated 400 bytes>\n</SYSTEM_MESSAGE>", longPrompt[:300])
	fullEnvelope := fmt.Sprintf("[Message] timestamp=2026-12-29T04:00:00Z sender=parent-conv-99 priority=MESSAGE_PRIORITY_HIGH content=%s\n</SYSTEM_MESSAGE>", longPrompt)
	writeJSONLLines(t, truncPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "SessionStart hook"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": truncEnvelope, "truncated_fields": []string{"content"}},
		{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	writeJSONLLines(t, fullPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "SessionStart hook"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": fullEnvelope},
		{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})

	subRes1, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: truncPath,
		ConversationID: "sub-conv-full",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !subRes1.Compacted || subRes1.Role != CompactionRoleSubagent || subRes1.Ledger == nil || subRes1.Ledger.LedgerID != persisted.LedgerID {
		t.Fatalf("CheckCompaction(sibling full) = (%+v, %v), want ledger %q", subRes1, err, persisted.LedgerID)
	}
	if !strings.Contains(subRes1.InjectedMarkdown, "## Maldrek Subagent Compaction Re-Anchor") || !strings.Contains(subRes1.InjectedMarkdown, "testing/SKILL.md") {
		t.Errorf("subagent re-anchor missing expected content:\n%s", subRes1.InjectedMarkdown)
	}

	// Verify cursor cached CorrelatedLedgerID fast-path.
	storeDir, err := resolveCompactionStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cur, ok := loadCompactionCursor(storeDir, "sub-conv-full")
	if !ok || cur.CorrelatedRole != CompactionRoleSubagent || cur.CorrelatedLedgerID != persisted.LedgerID {
		t.Fatalf("expected cursor fast-path cache for %q, got (%+v, %v)", persisted.LedgerID, cur, ok)
	}

	// 2. transcript.jsonl-only (no transcript_full.jsonl) correlates via 256 B prefix + sender.
	dirPrefix := filepath.Join(t.TempDir(), "sub-prefix")
	prefixPath := filepath.Join(dirPrefix, "transcript.jsonl")
	writeJSONLLines(t, prefixPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "SessionStart hook"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": truncEnvelope, "truncated_fields": []string{"content"}},
		{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	subRes2, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: prefixPath,
		ConversationID: "sub-conv-prefix",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !subRes2.Compacted || subRes2.Role != CompactionRoleSubagent || subRes2.Ledger == nil || subRes2.Ledger.LedgerID != persisted.LedgerID {
		t.Fatalf("CheckCompaction(prefix+sender) = (%+v, %v), want ledger %q", subRes2, err, persisted.LedgerID)
	}

	// 3. Unregistered subagent envelope NEVER claims Coordinator authority.
	dirUnknown := filepath.Join(t.TempDir(), "sub-unknown")
	unknownPath := filepath.Join(dirUnknown, "transcript.jsonl")
	writeJSONLLines(t, unknownPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=other-parent content=Brand new unregistered subagent prompt.\n</SYSTEM_MESSAGE>"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	unkRes, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: unknownPath,
		ConversationID: "sub-conv-unknown",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !unkRes.Compacted || unkRes.Role != CompactionRoleSubagent || unkRes.Ledger != nil {
		t.Fatalf("CheckCompaction(unregistered subagent) = (%+v, %v)", unkRes, err)
	}
	if !strings.Contains(unkRes.InjectedMarkdown, "Do not claim Coordinator authority") {
		t.Errorf("unregistered subagent markdown missing non-coordinator guardrail:\n%s", unkRes.InjectedMarkdown)
	}
}

func TestCompactionSilentSkipsExcludedNonGitGlobalCorruptSymlinkAndEnvDisable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)

	// 1. Env escape hatch MALDREK_DISABLE_COMPACTION_HOOK=1
	disabledEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		disabledEnv[k] = v
	}
	disabledEnv[EnvDisableCompactionHook] = "1"
	pDisabled, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Goal:    "should skip",
		HomeDir: home,
		Env:     disabledEnv,
	})
	if err != nil || !pDisabled.Skipped || pDisabled.SkipReason != "disabled_by_env" {
		t.Fatalf("PersistCompactionTask(disabled) = (%+v, %v)", pDisabled, err)
	}
	cDisabled, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:  HookFormatAntigravity,
		HomeDir: home,
		Env:     disabledEnv,
	})
	if err != nil || !cDisabled.Skipped || cDisabled.Compacted {
		t.Fatalf("CheckCompaction(disabled) = (%+v, %v)", cDisabled, err)
	}

	// 2. ModeExcluded
	exclDir := filepath.Join(t.TempDir(), "excluded-compaction-repo")
	if err := os.MkdirAll(exclDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exclHome := filepath.Join(t.TempDir(), "excl-home")
	cfgDir := filepath.Join(exclHome, ".config", "maldrek")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(cfgDir, "config.toml"), fmt.Sprintf("[maldrek.projectless]\nexclude_paths = [%q]\n", exclDir), 0o600)
	exclEnv := map[string]string{
		"HOME":            exclHome,
		"USERPROFILE":     exclHome,
		"XDG_CONFIG_HOME": filepath.Join(exclHome, ".config"),
		"APPDATA":         filepath.Join(exclHome, ".config"),
		"LOCALAPPDATA":    filepath.Join(exclHome, ".local"),
		"XDG_CACHE_HOME":  filepath.Join(exclHome, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(exclHome, ".local", "state"),
	}
	cExcl, err := CheckCompaction(ctx, exclDir, nil, CompactionCheckOptions{
		Format:  HookFormatAntigravity,
		HomeDir: exclHome,
		Env:     exclEnv,
	})
	if err != nil || cExcl.Mode != config.ModeExcluded || !cExcl.Skipped {
		t.Fatalf("CheckCompaction(excluded) = (%+v, %v)", cExcl, err)
	}

	// 3. Non-git Global Mode
	nonGitDir := filepath.Join(t.TempDir(), "non-git-global")
	if err := os.MkdirAll(nonGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pGlobal, err := PersistCompactionTask(ctx, nonGitDir, PersistTaskOptions{
		Goal:    "non git",
		HomeDir: home,
		Env:     env,
	})
	if err != nil || !pGlobal.Skipped || pGlobal.SkipReason != "non_git_global" {
		t.Fatalf("PersistCompactionTask(non_git_global) = (%+v, %v)", pGlobal, err)
	}

	// 4. Missing, corrupt, and symlink transcripts fail open with Skipped/Compacted=false.
	cMissing, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: filepath.Join(t.TempDir(), "does-not-exist.jsonl"),
		HomeDir:        home,
		Env:            env,
	})
	if err != nil || !cMissing.Skipped || cMissing.Compacted {
		t.Fatalf("CheckCompaction(missing) = (%+v, %v)", cMissing, err)
	}
	corruptPath := filepath.Join(t.TempDir(), "corrupt.jsonl")
	writeTestFile(t, corruptPath, "{bad json\nnot-json\n", 0o600)
	cCorrupt, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: corruptPath,
		HomeDir:        home,
		Env:            env,
	})
	if err != nil || cCorrupt.Compacted {
		t.Fatalf("CheckCompaction(corrupt) = (%+v, %v)", cCorrupt, err)
	}
	if runtime.GOOS != "windows" {
		linkPath := filepath.Join(t.TempDir(), "link.jsonl")
		if err := os.Symlink(corruptPath, linkPath); err == nil {
			cLink, lerr := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
				Format:         HookFormatAntigravity,
				TranscriptPath: linkPath,
				HomeDir:        home,
				Env:            env,
			})
			if lerr != nil || !cLink.Skipped || cLink.SkipReason != "transcript_non_regular" {
				t.Fatalf("CheckCompaction(symlink) = (%+v, %v)", cLink, lerr)
			}
		}
	}
}

func TestCompactionNativePreCompactReminderAndD8PluginDedup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)

	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Goal:            "Verify native PreCompact ledger injection",
		Phase:           "S7",
		LockedDecisions: []string{"Preserve custom user hooks"},
		HomeDir:         home,
		Env:             env,
	}); err != nil {
		t.Fatalf("PersistCompactionTask: %v", err)
	}

	for _, harness := range NativeCompactionHarnesses() {
		event := GuardEventPreCompact
		if harness == HookFormatGemini {
			event = "PreCompress"
		}
		rem, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
			Event:   event,
			Format:  harness,
			HomeDir: home,
			Env:     env,
		})
		if err != nil {
			t.Fatalf("[%s] BuildCompactReminder: %v", harness, err)
		}
		if rem.CompactionLedger == nil || !rem.CompactionLedger.Present || !strings.Contains(rem.ReminderMarkdown, "Verify native PreCompact ledger injection") {
			t.Errorf("[%s] BuildCompactReminder missing persisted Coordinator ledger: %+v", harness, rem.CompactionLedger)
		}
	}

	// D8: plugin hooks.json present + user hooks.json containing duplicate maldrek-guard & custom user hook.
	pluginHooksPath := filepath.Join(home, ".gemini", "config", "plugins", "maldrek", "hooks.json")
	canonBytes, err := prescreens.MarshalJSONNoEscape(CanonicalAntigravityHooksConfig())
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, pluginHooksPath, string(canonBytes)+"\n", 0o600)

	userHooksPath := filepath.Join(home, ".gemini", "config", "hooks.json")
	userDoc := map[string]any{
		"maldrek-guard":    CanonicalAntigravityHooksConfig()["maldrek-guard"],
		"stewardkit-guard": map[string]any{"Stop": []any{}},
		"my-custom-hook":   map[string]any{"Stop": []any{map[string]any{"command": "echo keep-me"}}},
	}
	userBytes, err := prescreens.MarshalJSONNoEscape(userDoc)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, userHooksPath, string(userBytes)+"\n", 0o600)

	chkBefore, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "antigravity", UserLevel: true, HomeDir: home, Env: env})
	if err != nil || chkBefore.OK || chkBefore.Action != HarnessActionDrifted {
		t.Fatalf("CheckHarnessHooks(D8 duplicate present) = (%+v, %v), want drifted", chkBefore, err)
	}
	dedupDry, _, err := DeduplicateAntigravityUserHooks(home, env, runtime.GOOS, true)
	if err != nil || !dedupDry {
		t.Fatalf("DeduplicateAntigravityUserHooks(dryRun) = (%v, %v), want true", dedupDry, err)
	}
	instRes, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "antigravity", UserLevel: true, HomeDir: home, Env: env})
	if err != nil || !instRes.OK || instRes.Action != HarnessActionUpToDate {
		t.Fatalf("InstallHarnessHooks(D8 plugin present) = (%+v, %v), want up_to_date", instRes, err)
	}
	afterRaw, err := os.ReadFile(userHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterRaw), "maldrek-guard") || strings.Contains(string(afterRaw), "stewardkit-guard") {
		t.Errorf("D8 did not strip maldrek-guard/stewardkit-guard from user hooks.json:\n%s", string(afterRaw))
	}
	if !strings.Contains(string(afterRaw), "my-custom-hook") {
		t.Errorf("D8 dropped custom user hook from user hooks.json:\n%s", string(afterRaw))
	}
	chkAfter, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "antigravity", UserLevel: true, HomeDir: home, Env: env})
	if err != nil || !chkAfter.OK || chkAfter.Action != HarnessActionUpToDate {
		t.Fatalf("CheckHarnessHooks(D8 after dedup) = (%+v, %v), want up_to_date", chkAfter, err)
	}
}
