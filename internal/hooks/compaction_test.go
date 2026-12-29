package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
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

	// 3. Partial --replace preserves CreatedAt, omitted scalars, and nil slices,
	// overwrites non-nil slices, and clears a slice on explicit empty []string{}.
	res3, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		Replace:         true,
		Goal:            "Replaced goal",
		Phase:           "S6",
		LockedDecisions: []string{"Only this decision"},
		Notes:           []string{},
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
	if replaced.CreatedAt != merged.CreatedAt {
		t.Errorf("partial replace altered CreatedAt: got %q, want %q", replaced.CreatedAt, merged.CreatedAt)
	}
	if replaced.ConversationID != "conv-coord-1" {
		t.Errorf("partial replace lost omitted ConversationID: got %q", replaced.ConversationID)
	}
	if replaced.Goal != "Replaced goal" || replaced.Phase != "S6" ||
		!slices.Equal(replaced.LockedDecisions, []string{"Only this decision"}) ||
		!slices.Equal(replaced.ActiveLanes, []string{"Slice D testing", "Slice E docs"}) ||
		!slices.Equal(replaced.NegativeConstraints, []string{"No new internal packages"}) ||
		!slices.Equal(replaced.Milestones, []string{"Spec v1 saved"}) ||
		len(replaced.Notes) != 0 {
		t.Errorf("partial replace mismatch: %+v", replaced)
	}

	// 3b. Partial --replace omitting Goal/Phase preserves existing Goal/Phase too.
	res3b, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:        CompactionRoleCoordinator,
		Replace:     true,
		ActiveLanes: []string{"Slice 4 testing"},
		HomeDir:     home,
		Env:         env,
		Now:         func() time.Time { return fixedNow.Add(2*time.Minute + 30*time.Second) },
	})
	if err != nil || !res3b.OK {
		t.Fatalf("PersistCompactionTask(replace lane only) = (%+v, %v)", res3b, err)
	}
	dataRepB, err := os.ReadFile(res3b.MetadataPath)
	if err != nil {
		t.Fatalf("read lane-replaced metadata: %v", err)
	}
	var replacedB CoordinatorLedgerRecord
	if err := json.Unmarshal(dataRepB, &replacedB); err != nil {
		t.Fatalf("unmarshal lane-replaced coordinator ledger: %v", err)
	}
	if replacedB.Goal != "Replaced goal" || replacedB.Phase != "S6" ||
		!slices.Equal(replacedB.LockedDecisions, []string{"Only this decision"}) ||
		!slices.Equal(replacedB.ActiveLanes, []string{"Slice 4 testing"}) {
		t.Errorf("lane-only partial replace mismatch: %+v", replacedB)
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

func TestCompactionReadTranscriptInitialPromptFallbackAndPrelude(t *testing.T) {
	t.Parallel()

	// 1. > 256 KiB unparseable transcript_full.jsonl falls back to sibling transcript.jsonl.
	fallbackDir := filepath.Join(t.TempDir(), "head-fallback")
	compactPath := filepath.Join(fallbackDir, "transcript.jsonl")
	fullPath := filepath.Join(fallbackDir, "transcript_full.jsonl")
	oversizeGarbage := strings.Repeat("{", int(MaxCompactionHeadBytes)+4096) + "\n"
	writeTestFile(t, fullPath, oversizeGarbage, 0o600)
	writeJSONLLines(t, compactPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "hook prelude"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=parent-fb content=Fallback subagent prompt.\n</SYSTEM_MESSAGE>"},
	})
	got, ok := readTranscriptInitialPrompt(compactPath)
	if !ok || !got.isSubagentEnvelope || got.sender != "parent-fb" || got.prompt != "Fallback subagent prompt." {
		t.Fatalf("fallback readTranscriptInitialPrompt = (%+v, %v)", got, ok)
	}

	// 2. Non-[Message] SYSTEM_MESSAGE and prelude lines skip cleanly before Coordinator USER_INPUT.
	coordDir := filepath.Join(t.TempDir(), "head-coord-prelude")
	coordPath := filepath.Join(coordDir, "transcript.jsonl")
	writeJSONLLines(t, coordPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "SessionStart reminder"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "Workspace metadata notice without envelope marker"},
		{"step_index": 2, "source": "MODEL", "type": "TOOL_OUTPUT", "content": "ignored prelude"},
		{"step_index": 3, "source": "USER", "type": "USER_INPUT", "content": "Implement round 2 fixes"},
	})
	gotCoord, ok := readTranscriptInitialPrompt(coordPath)
	if !ok || gotCoord.isSubagentEnvelope || gotCoord.prompt != "Implement round 2 fixes" {
		t.Fatalf("coord prelude readTranscriptInitialPrompt = (%+v, %v)", gotCoord, ok)
	}

	// 3. Non-[Message] SYSTEM_MESSAGE and prelude lines skip cleanly before Subagent [Message].
	subDir := filepath.Join(t.TempDir(), "head-sub-prelude")
	subPath := filepath.Join(subDir, "transcript.jsonl")
	writeJSONLLines(t, subPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "SessionStart reminder"},
		{"step_index": 1, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "Non-message system prelude"},
		{"step_index": 2, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=lead-1 content=Run testing slice.\n</SYSTEM_MESSAGE>"},
	})
	gotSub, ok := readTranscriptInitialPrompt(subPath)
	if !ok || !gotSub.isSubagentEnvelope || gotSub.sender != "lead-1" || gotSub.prompt != "Run testing slice." {
		t.Fatalf("sub prelude readTranscriptInitialPrompt = (%+v, %v)", gotSub, ok)
	}

	// 4. Exhausting > MaxCompactionHeadLines prelude lines returns false.
	exhaustDir := filepath.Join(t.TempDir(), "head-exhaust")
	exhaustPath := filepath.Join(exhaustDir, "transcript.jsonl")
	lines := make([]map[string]any, 0, MaxCompactionHeadLines+2)
	for i := 0; i < MaxCompactionHeadLines+1; i++ {
		lines = append(lines, map[string]any{"step_index": i, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "prelude without message"})
	}
	lines = append(lines, map[string]any{"step_index": MaxCompactionHeadLines + 1, "source": "USER", "type": "USER_INPUT", "content": "Too late"})
	writeJSONLLines(t, exhaustPath, lines)
	if late, lateOK := readTranscriptInitialPrompt(exhaustPath); lateOK {
		t.Fatalf("expected false after exhausting MaxCompactionHeadLines, got (%+v, true)", late)
	}
}

func TestCompactionSubagentIsolationNoCoordinatorFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	now := time.Date(2026, 12, 29, 4, 30, 0, 0, time.UTC)

	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		ConversationID:  "coord-owner",
		Goal:            "SECRET_COORDINATOR_GOAL_ONLY",
		LockedDecisions: []string{"SECRET_COORDINATOR_DECISION"},
		HomeDir:         home,
		Env:             env,
		Now:             func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask: %v", err)
	}

	unregPath := filepath.Join(t.TempDir(), "unreg-sub.jsonl")
	writeJSONLLines(t, unregPath, []map[string]any{
		{"step_index": 0, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=coord-owner content=Unregistered subagent brief.\n</SYSTEM_MESSAGE>"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})

	// 1. BuildCompactReminder with AgentType != "" must NOT fall back to Coordinator ledger.
	remByAgent, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		AgentType:      "testing",
		ConversationID: "sub-agent-type",
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(AgentType): %v", err)
	}
	if remByAgent.CompactionLedger != nil || strings.Contains(remByAgent.ReminderMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("BuildCompactReminder(AgentType) leaked Coordinator ledger: ledger=%+v\n%s", remByAgent.CompactionLedger, remByAgent.ReminderMarkdown)
	}

	// 2. BuildCompactReminder with unregistered subagent envelope transcript must NOT fall back to Coordinator ledger.
	remByEnv, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		TranscriptPath: unregPath,
		ConversationID: "sub-unreg-env",
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(envelope): %v", err)
	}
	if remByEnv.CompactionLedger != nil || strings.Contains(remByEnv.ReminderMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("BuildCompactReminder(envelope) leaked Coordinator ledger: ledger=%+v\n%s", remByEnv.CompactionLedger, remByEnv.ReminderMarkdown)
	}

	// 3. CheckCompaction with AgentType != "" (even on plain USER_INPUT transcript) must NOT fall back to Coordinator ledger.
	plainPath := filepath.Join(t.TempDir(), "agent-type-plain.jsonl")
	writeJSONLLines(t, plainPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Subagent started via AgentType"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	rawStdin, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreInvocation",
		"conversation_id": "sub-agent-check",
		"agent_type":      "backend",
		"transcript_path": plainPath,
		"cwd":             repo,
	})
	chk, err := CheckCompaction(ctx, repo, rawStdin, CompactionCheckOptions{
		Format:         HookFormatClaude,
		TranscriptPath: plainPath,
		ConversationID: "sub-agent-check",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(AgentType): %v", err)
	}
	if chk.Role != CompactionRoleSubagent || chk.Ledger != nil || strings.Contains(chk.InjectedMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("CheckCompaction(AgentType) leaked Coordinator ledger: %+v", chk)
	}
	if !strings.Contains(chk.InjectedMarkdown, "Do not claim Coordinator authority") {
		t.Errorf("expected non-coordinator guardrail in subagent re-anchor:\n%s", chk.InjectedMarkdown)
	}

	// 4. CheckCompaction with unregistered subagent envelope stays isolated.
	chkEnv, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: unregPath,
		ConversationID: "sub-unreg-check",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || chkEnv.Role != CompactionRoleSubagent || chkEnv.Ledger != nil || strings.Contains(chkEnv.InjectedMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("CheckCompaction(envelope) leaked Coordinator ledger: (%+v, %v)", chkEnv, err)
	}

	// 5. BuildCompactReminder with TranscriptPath == "", AgentType == "", ConversationID of a correlated subagent:
	//    (a) WITH followup-* record surfaces the followup directive and never leaks Coordinator ledger.
	storeDir, err := resolveCompactionStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	subWithFU := "sub-cursor-with-followup"
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: subWithFU,
		CorrelatedRole: CompactionRoleSubagent,
	}, now); err != nil {
		t.Fatalf("saveCompactionCursor(with-followup): %v", err)
	}
	if _, _, _, err := writeSubagentFollowupRecord(storeDir, SubagentFollowupRecord{
		RecipientConversationID: subWithFU,
		Entries: []SubagentFollowupEntry{
			{
				Timestamp:            now.UTC().Format(time.RFC3339),
				SenderConversationID: "coord-owner",
				MessageExcerpt:       "SUBAGENT_FOLLOWUP_DIRECTIVE_ONLY",
			},
		},
	}, now); err != nil {
		t.Fatalf("writeSubagentFollowupRecord: %v", err)
	}
	remCursorFU, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatAntigravity,
		ConversationID: subWithFU,
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(cursor+followup): %v", err)
	}
	if remCursorFU.CompactionLedger == nil || remCursorFU.CompactionLedger.Role != CompactionRoleSubagent {
		t.Fatalf("BuildCompactReminder(cursor+followup) expected subagent ledger summary, got %+v", remCursorFU.CompactionLedger)
	}
	if !strings.Contains(remCursorFU.ReminderMarkdown, "SUBAGENT_FOLLOWUP_DIRECTIVE_ONLY") {
		t.Fatalf("BuildCompactReminder(cursor+followup) missing followup directive:\n%s", remCursorFU.ReminderMarkdown)
	}
	if strings.Contains(remCursorFU.ReminderMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("BuildCompactReminder(cursor+followup) leaked Coordinator ledger:\n%s", remCursorFU.ReminderMarkdown)
	}

	//    (b) WITHOUT followup-* record stays isolated and never leaks Coordinator ledger.
	subNoFU := "sub-cursor-no-followup"
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: subNoFU,
		CorrelatedRole: CompactionRoleSubagent,
	}, now); err != nil {
		t.Fatalf("saveCompactionCursor(no-followup): %v", err)
	}
	remCursorNoFU, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatAntigravity,
		ConversationID: subNoFU,
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(cursor no-followup): %v", err)
	}
	if remCursorNoFU.CompactionLedger != nil || strings.Contains(remCursorNoFU.ReminderMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("BuildCompactReminder(cursor no-followup) leaked Coordinator ledger: ledger=%+v\n%s", remCursorNoFU.CompactionLedger, remCursorNoFU.ReminderMarkdown)
	}

	//    (c) NO cursor saved (matching native PreCompact harnesses), WITH followup-* record:
	//        surfaces the followup directive as subagent and never leaks Coordinator ledger.
	subNoCursorFU := "sub-no-cursor-with-followup"
	if _, _, _, err := writeSubagentFollowupRecord(storeDir, SubagentFollowupRecord{
		RecipientConversationID: subNoCursorFU,
		Entries: []SubagentFollowupEntry{
			{
				Timestamp:            now.UTC().Format(time.RFC3339),
				SenderConversationID: "coord-owner",
				MessageExcerpt:       "NO_CURSOR_FOLLOWUP_DIRECTIVE",
			},
		},
	}, now); err != nil {
		t.Fatalf("writeSubagentFollowupRecord(no-cursor): %v", err)
	}
	remNoCursorFU, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		ConversationID: subNoCursorFU,
		HomeDir:        home,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(no-cursor+followup): %v", err)
	}
	if remNoCursorFU.CompactionLedger == nil || remNoCursorFU.CompactionLedger.Role != CompactionRoleSubagent {
		t.Fatalf("BuildCompactReminder(no-cursor+followup) expected subagent ledger summary, got %+v", remNoCursorFU.CompactionLedger)
	}
	if !strings.Contains(remNoCursorFU.ReminderMarkdown, "NO_CURSOR_FOLLOWUP_DIRECTIVE") {
		t.Fatalf("BuildCompactReminder(no-cursor+followup) missing followup directive:\n%s", remNoCursorFU.ReminderMarkdown)
	}
	if strings.Contains(remNoCursorFU.ReminderMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("BuildCompactReminder(no-cursor+followup) leaked Coordinator ledger:\n%s", remNoCursorFU.ReminderMarkdown)
	}

	// 6. CheckCompaction with previously correlated unregistered subagent (cursor role=subagent)
	//    or followup-* record (no cursor) never falls back to Coordinator on compaction.
	plainCompPath := filepath.Join(t.TempDir(), "sub-prev-correlated-plain.jsonl")
	writeJSONLLines(t, plainCompPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Plain transcript line"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkCursorSub, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: plainCompPath,
		ConversationID: subNoFU,
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(prev-correlated subagent): %v", err)
	}
	if chkCursorSub.Role != CompactionRoleSubagent || chkCursorSub.Ledger != nil || strings.Contains(chkCursorSub.InjectedMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("CheckCompaction(prev-correlated subagent) leaked Coordinator ledger: %+v", chkCursorSub)
	}
	chkNoCursorFU, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: plainCompPath,
		ConversationID: subNoCursorFU,
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(no-cursor followup subagent): %v", err)
	}
	if chkNoCursorFU.Role != CompactionRoleSubagent || chkNoCursorFU.Ledger == nil || chkNoCursorFU.Ledger.Role != CompactionRoleSubagent {
		t.Fatalf("CheckCompaction(no-cursor followup subagent) expected subagent ledger, got %+v", chkNoCursorFU)
	}
	if !strings.Contains(chkNoCursorFU.InjectedMarkdown, "NO_CURSOR_FOLLOWUP_DIRECTIVE") || strings.Contains(chkNoCursorFU.InjectedMarkdown, "SECRET_COORDINATOR_GOAL_ONLY") {
		t.Fatalf("CheckCompaction(no-cursor followup subagent) wrong markdown:\n%s", chkNoCursorFU.InjectedMarkdown)
	}
}

func TestCompactionSubagentInlineAnchorLongBacktickFenceBudget(t *testing.T) {
	t.Parallel()
	fenceRun := strings.Repeat("`", 20)
	prompt := "Header " + fenceRun + " nested block " + fenceRun + "\n" + strings.Repeat("detail line for compaction budget ", 160)
	rec := SubagentLedgerRecord{
		LedgerID:        "20261229T040000Z-fence0000000",
		Role:            CompactionRoleSubagent,
		Domain:          "testing",
		WorkerRoleLabel: "Testing Specialist",
		SpecialistSkill: ".maldrek/specialists/testing/SKILL.md",
		Branch:          "feat/item8-3-antigravity-compaction-persistence",
		Model:           "pro",
		PromptExcerpt:   prompt,
	}

	anchor := renderSubagentInlineAnchor(rec, "/tmp/compaction/subagent-fence.md", nil, "")
	if len(anchor) > MaxCompactionInlineSubagentBytes {
		t.Fatalf("inline anchor len = %d, exceeds MaxCompactionInlineSubagentBytes (%d)", len(anchor), MaxCompactionInlineSubagentBytes)
	}
	wantFence := strings.Repeat("`", 21)
	if !strings.Contains(anchor, wantFence+"text\n") {
		t.Fatalf("expected opening %d-backtick fence in anchor:\n%s", len(wantFence), anchor)
	}
	if !strings.HasSuffix(anchor, "\n"+wantFence) {
		t.Fatalf("expected balanced closing %d-backtick fence at end of anchor:\n%s", len(wantFence), anchor)
	}

	reanchor := formatSubagentReanchorMarkdown(rec, "/tmp/compaction/subagent-fence.md", true, nil, "")
	closeIdx := strings.LastIndex(reanchor, "\n"+wantFence+"\n")
	recoveryIdx := strings.Index(reanchor, "### Mandatory Recovery Steps")
	if closeIdx < 0 || recoveryIdx < 0 || recoveryIdx <= closeIdx {
		t.Fatalf("expected ### Mandatory Recovery Steps strictly outside balanced closing fence (closeIdx=%d, recoveryIdx=%d):\n%s", closeIdx, recoveryIdx, reanchor)
	}
}

func TestCompactionStoreErrorsRedactSecrets(t *testing.T) {
	t.Parallel()
	secret := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	base := t.TempDir()

	// 1. ensureCompactionStoreDir fails when parent path is a regular file.
	blockerFile := filepath.Join(base, "blocker-"+secret)
	writeTestFile(t, blockerFile, "x", 0o600)
	errDir := ensureCompactionStoreDir(filepath.Join(blockerFile, "sub"))
	if errDir == nil || strings.Contains(errDir.Error(), secret) || !strings.Contains(errDir.Error(), "REDACTED") {
		t.Fatalf("ensureCompactionStoreDir error did not redact secret: %v", errDir)
	}

	// 2. readRegularCompactionFile redacts secret on missing file (preserving os.ErrNotExist) and oversize file (preserving fsutil.ErrFileTooLarge).
	missingPath := filepath.Join(base, "missing-"+secret+".json")
	_, errMiss := readRegularCompactionFile(missingPath, 1024)
	if errMiss == nil || !errors.Is(errMiss, os.ErrNotExist) {
		t.Fatalf("readRegularCompactionFile(missing) expected os.ErrNotExist, got %v", errMiss)
	}
	if strings.Contains(errMiss.Error(), secret) || !strings.Contains(errMiss.Error(), "REDACTED") {
		t.Fatalf("readRegularCompactionFile(missing) error did not redact secret: %v", errMiss)
	}

	oversizePath := filepath.Join(base, "big-"+secret+".json")
	writeTestFile(t, oversizePath, strings.Repeat("a", 64), 0o600)
	_, errBig := readRegularCompactionFile(oversizePath, 16)
	if errBig == nil || !errors.Is(errBig, fsutil.ErrFileTooLarge) {
		t.Fatalf("readRegularCompactionFile(oversize) expected fsutil.ErrFileTooLarge, got %v", errBig)
	}
	if strings.Contains(errBig.Error(), secret) || !strings.Contains(errBig.Error(), "REDACTED") {
		t.Fatalf("readRegularCompactionFile(oversize) error did not redact secret: %v", errBig)
	}

	// 3. writeCompactionFileAtomic redacts secret on oversize payload and missing parent dir.
	errWriteBig := writeCompactionFileAtomic(missingPath, bytes.Repeat([]byte("b"), int(MaxCompactionLedgerBytes)+1))
	if errWriteBig == nil || !errors.Is(errWriteBig, fsutil.ErrFileTooLarge) {
		t.Fatalf("writeCompactionFileAtomic(oversize) expected fsutil.ErrFileTooLarge, got %v", errWriteBig)
	}
	if strings.Contains(errWriteBig.Error(), secret) || !strings.Contains(errWriteBig.Error(), "REDACTED") {
		t.Fatalf("writeCompactionFileAtomic(oversize) error did not redact secret: %v", errWriteBig)
	}

	errWriteDir := writeCompactionFileAtomic(filepath.Join(blockerFile, "leaf-"+secret+".json"), []byte("{}"))
	if errWriteDir == nil || strings.Contains(errWriteDir.Error(), secret) || !strings.Contains(errWriteDir.Error(), "REDACTED") {
		t.Fatalf("writeCompactionFileAtomic(bad parent) error did not redact secret: %v", errWriteDir)
	}
}

func TestCompactionGlobalModeHotPathZeroGitSubprocess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, "")
	now := time.Date(2026, 12, 29, 4, 45, 0, 0, time.UTC)

	emptyPathEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		emptyPathEnv[k] = v
	}
	emptyPathEnv["PATH"] = ""

	// 1. PersistCompactionTask in Global Mode succeeds with PATH="" (zero git subprocess).
	pRes, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:           CompactionRoleCoordinator,
		ConversationID: "global-zero-git",
		Goal:           "Global Mode hot path without git binary",
		Phase:          "S4",
		HomeDir:        home,
		Env:            emptyPathEnv,
		Now:            func() time.Time { return now },
	})
	if err != nil || !pRes.OK || pRes.Mode != config.ModeGlobal {
		t.Fatalf("PersistCompactionTask(global, PATH='') = (%+v, %v)", pRes, err)
	}

	// 2. Non-compacted CheckCompaction in Global Mode succeeds with PATH="" (zero git subprocess).
	nonCompactPath := filepath.Join(t.TempDir(), "global-non-compact.jsonl")
	writeJSONLLines(t, nonCompactPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Hello Global Mode"},
	})
	cNoComp, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: nonCompactPath,
		ConversationID: "global-zero-git-check",
		HomeDir:        home,
		Env:            emptyPathEnv,
		Now:            func() time.Time { return now },
	})
	if err != nil || !cNoComp.OK || cNoComp.Mode != config.ModeGlobal || cNoComp.Compacted {
		t.Fatalf("CheckCompaction(global non-compacted, PATH='') = (%+v, %v)", cNoComp, err)
	}

	// 3. Compacted Coordinator in Global Mode hydrates BuildCompactReminder when git is available.
	compactPath := filepath.Join(t.TempDir(), "global-compact.jsonl")
	writeJSONLLines(t, compactPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Coordinator Global Mode"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	cComp, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: compactPath,
		ConversationID: "global-compact-hydrated",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return now },
	})
	if err != nil || !cComp.OK || cComp.Mode != config.ModeGlobal || !cComp.Compacted {
		t.Fatalf("CheckCompaction(global compacted) = (%+v, %v)", cComp, err)
	}
	if !strings.Contains(cComp.InjectedMarkdown, "Global Mode hot path without git binary") {
		t.Errorf("compacted Global Mode reminder did not hydrate Coordinator ledger:\n%s", cComp.InjectedMarkdown)
	}

	// 4. SyncCoordinatorLedgerSnapshot succeeds in Global Mode with PATH="" (zero git subprocess).
	inv0 := 0
	snap, err := SyncCoordinatorLedgerSnapshot(ctx, repo, CoordinatorSnapshotHints{
		ConversationID:      "global-zero-git",
		LastUserInput:       "Sync global snapshot without git binary",
		RecordUserDirective: true,
		HomeDir:             home,
		Env:                 emptyPathEnv,
		Now:                 func() time.Time { return now.Add(time.Minute) },
	})
	if err != nil || snap == nil || !snap.Present {
		t.Fatalf("SyncCoordinatorLedgerSnapshot(global, PATH='') = (%+v, %v)", snap, err)
	}

	// 5. PreInvocation invocationNum=0 dynamic turn evolution succeeds with PATH="".
	turnPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreInvocation",
		"conversationId": "global-zero-git",
		"workspacePaths": []string{repo},
		"transcriptPath": nonCompactPath,
		"invocationNum":  inv0,
		"lastUserInput":  "Follow-up global turn directive without git binary",
	})
	cTurn, err := CheckCompaction(ctx, repo, turnPayload, CompactionCheckOptions{
		Format:  HookFormatAntigravity,
		HomeDir: home,
		Env:     emptyPathEnv,
		Now:     func() time.Time { return now.Add(2 * time.Minute) },
	})
	if err != nil || !cTurn.OK || cTurn.Mode != config.ModeGlobal {
		t.Fatalf("CheckCompaction(global invocationNum=0, PATH='') = (%+v, %v)", cTurn, err)
	}

	// 6. EvaluateGuard invoke_subagent + send_message succeed in Global Mode with PATH="".
	cfgGlobal, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("load global config: %v", err)
	}
	cfgGlobal.RequireSpecialistSkills = false
	cfgGlobal.OrchestrationMode = "auto"

	spawnPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "global-zero-git",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-global-spawn",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "research",
				"Prompt":   "Global mode spawn without git binary on PATH.",
			},
		},
	})
	decSpawn, err := EvaluateGuard(ctx, repo, spawnPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfgGlobal,
		HomeDir: home,
		Env:     emptyPathEnv,
		Now:     func() time.Time { return now.Add(3 * time.Minute) },
	})
	if err != nil || decSpawn.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(global invoke_subagent, PATH='') = (%+v, %v)", decSpawn, err)
	}

	msgPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "global-zero-git",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-global-msg",
			"name": "send_message",
			"args": map[string]any{
				"Recipient": "global-sub-conv",
				"Message":   "Global mode ad-hoc directive without git binary on PATH.",
			},
		},
	})
	decMsg, err := EvaluateGuard(ctx, repo, msgPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfgGlobal,
		HomeDir: home,
		Env:     emptyPathEnv,
		Now:     func() time.Time { return now.Add(4 * time.Minute) },
	})
	if err != nil || decMsg.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(global send_message, PATH='') = (%+v, %v)", decMsg, err)
	}
}

func TestCompactionPrunePrefixPartitionAndCursorCap(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "compaction-partition-prune")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

	// Seed 130 cursors (> MaxCompactionStoreEntries=128) + 70 subagents (> MaxCompactionSubagentEntries=64)
	// + 1 fresh coordinator + 1 expired (31d) coordinator + 1 symlink.
	for i := 0; i < 130; i++ {
		name := fmt.Sprintf("cursor-%016x.json", i)
		cur := CompactionCursor{
			SchemaVersion:  CompactionCursorSchemaVersion,
			ConversationID: fmt.Sprintf("cur-%d", i),
			UpdatedAt:      now.Add(-time.Duration(130-i) * time.Minute).Format(time.RFC3339Nano),
		}
		b, _ := json.Marshal(cur)
		writeTestFile(t, filepath.Join(dir, name), string(b), 0o600)
	}
	for i := 0; i < 70; i++ {
		id := fmt.Sprintf("20261229T00%02d%02dZ-%012x", i/60, i%60, i)
		rec := SubagentLedgerRecord{
			SchemaVersion: CompactionLedgerSchemaVersion,
			LedgerID:      id,
			Role:          CompactionRoleSubagent,
			UpdatedAt:     now.Add(-time.Duration(70-i) * time.Minute).Format(time.RFC3339Nano),
		}
		b, _ := json.Marshal(rec)
		writeTestFile(t, filepath.Join(dir, "subagent-"+id+".json"), string(b), 0o600)
		writeTestFile(t, filepath.Join(dir, "subagent-"+id+".md"), "# sub\n", 0o600)
	}
	freshCoord, _ := json.Marshal(CoordinatorLedgerRecord{
		SchemaVersion: CompactionLedgerSchemaVersion,
		LedgerID:      "fresh",
		Role:          CompactionRoleCoordinator,
		UpdatedAt:     now.Add(-24 * time.Hour).Format(time.RFC3339Nano),
	})
	oldCoord, _ := json.Marshal(CoordinatorLedgerRecord{
		SchemaVersion: CompactionLedgerSchemaVersion,
		LedgerID:      "old",
		Role:          CompactionRoleCoordinator,
		UpdatedAt:     now.Add(-31 * 24 * time.Hour).Format(time.RFC3339Nano),
	})
	writeTestFile(t, filepath.Join(dir, "coordinator-fresh.json"), string(freshCoord), 0o600)
	writeTestFile(t, filepath.Join(dir, "coordinator-fresh.md"), "# fresh\n", 0o600)
	writeTestFile(t, filepath.Join(dir, "coordinator-old.json"), string(oldCoord), 0o600)
	writeTestFile(t, filepath.Join(dir, "coordinator-old.md"), "# old\n", 0o600)

	if runtime.GOOS != "windows" {
		target := filepath.Join(t.TempDir(), "outside.json")
		writeTestFile(t, target, "{}", 0o600)
		_ = os.Symlink(target, filepath.Join(dir, "cursor-symlink00000001.json"))
	}

	pruneCompactionStore(dir, now)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var subJSON, curJSON, coordJSON int
	for _, de := range entries {
		name := de.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if name == "cursor-symlink00000001.json" {
			continue
		}
		switch {
		case strings.HasPrefix(name, "subagent-"):
			subJSON++
		case strings.HasPrefix(name, "cursor-"):
			curJSON++
		case strings.HasPrefix(name, "coordinator-"):
			coordJSON++
		}
	}
	if subJSON != MaxCompactionSubagentEntries {
		t.Errorf("remaining subagent JSON = %d, want %d", subJSON, MaxCompactionSubagentEntries)
	}
	if curJSON != MaxCompactionStoreEntries {
		t.Errorf("remaining cursor JSON = %d, want %d", curJSON, MaxCompactionStoreEntries)
	}
	if coordJSON != 1 {
		t.Errorf("remaining coordinator JSON = %d, want 1", coordJSON)
	}
	if _, err := os.Stat(filepath.Join(dir, "coordinator-old.json")); !os.IsNotExist(err) {
		t.Errorf("expected expired coordinator-old.json pruned, err=%v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Lstat(filepath.Join(dir, "cursor-symlink00000001.json")); err != nil {
			t.Errorf("expected symlink entry skipped by pruneCompactionStore, err=%v", err)
		}
	}
}

func TestCompactionSwarmBatchPersistence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	now := time.Date(2026, 12, 29, 4, 50, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.RequireSpecialistSkills = false

	swarmPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "swarm-parent-1",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-swarm-1",
			"name": "swarm",
			"args": map[string]any{
				"action": "add",
				"workers": []map[string]any{
					{"name": "worker-alpha", "brief": "Implement slice alpha with unit tests."},
					{"name": "worker-beta", "brief": "Implement slice beta with integration tests."},
					{"name": "worker-gamma", "brief": "Implement slice gamma with contract tests."},
				},
			},
		},
	})
	dec, err := EvaluateGuard(ctx, repo, swarmPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return now },
	})
	if err != nil || dec.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(swarm batch) = (%+v, %v)", dec, err)
	}

	storeDir, err := resolveCompactionStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, de := range entries {
		if !strings.HasPrefix(de.Name(), "subagent-") || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		count++
		data, rerr := os.ReadFile(filepath.Join(storeDir, de.Name()))
		if rerr != nil {
			t.Fatal(rerr)
		}
		var rec SubagentLedgerRecord
		if uerr := json.Unmarshal(data, &rec); uerr != nil {
			t.Fatal(uerr)
		}
		if rec.Harness != HookFormatAntigravity {
			t.Errorf("ledger %s Harness = %q, want %q", de.Name(), rec.Harness, HookFormatAntigravity)
		}
	}
	if count != 3 {
		t.Fatalf("swarm batch persisted %d subagent ledger(s), want 3", count)
	}
}

func TestCompactionSubagentAutoDetectedHarness(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	now := time.Date(2026, 12, 29, 4, 55, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.RequireSpecialistSkills = false

	payload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "parent-autodetect",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-auto-harness",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "research",
				"Prompt":   "Verify auto-detected harness metadata is saved in subagent ledger.",
			},
		},
	})
	// opts.Format intentionally empty so parseGuardStdinPayload auto-detects antigravity.
	dec, err := EvaluateGuard(ctx, repo, payload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return now },
	})
	if err != nil || dec.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(auto format) = (%+v, %v)", dec, err)
	}

	storeDir, err := resolveCompactionStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, de := range entries {
		if !strings.HasPrefix(de.Name(), "subagent-") || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(storeDir, de.Name()))
		if rerr != nil {
			t.Fatal(rerr)
		}
		var rec SubagentLedgerRecord
		if uerr := json.Unmarshal(data, &rec); uerr != nil {
			t.Fatal(uerr)
		}
		found = true
		if rec.Harness != HookFormatAntigravity {
			t.Errorf("SubagentLedgerRecord.Harness = %q, want auto-detected %q", rec.Harness, HookFormatAntigravity)
		}
	}
	if !found {
		t.Fatal("expected persisted subagent ledger with auto-detected Harness")
	}
}

func makeValidV3TestSpec() string {
	return strings.Join([]string{
		"# Architect Spec v1",
		"",
		"## Component & File Map",
		"- `src/app.go` — main application entrypoint.",
		"",
		"## Interface & Invariant Contracts",
		"- Preserve strict read-only guarantees, non-nil JSON slices, and `SyncCoordinatorLedgerSnapshot` invariants.",
		"",
		"## Statechart & Failure Modes",
		"| State | Event | Next | Guard |",
		"| --- | --- | --- | --- |",
		"| `INIT` | valid input | `DONE` | fail closed on invalid state |",
		"",
		"## Sibling-Sink Inventory",
		"- Primary sink `src/app.go` verified across callers.",
		"",
		"## Hard-Blocker & Trust-Boundary Check",
		"- **Open Decisions / Unvetted Dependencies:** None",
		"",
		"## Work Slices & Test Matrix",
		"| Slice | Files | Verification |",
		"| --- | --- | --- |",
		"| Slice 1 | `src/app.go` | unit and contract verification |",
		"",
	}, "\n")
}

func makeTailoredSkillFixture(domain string) string {
	return strings.Join([]string{
		"---",
		"name: maldrek-tailored-" + domain,
		"description: \"Tailored " + domain + " specialist for compaction v3 tests.\"",
		"tailored: true",
		"domain: " + domain,
		"maldrek_version: \"2.0.0\"",
		"stack_manifest_hash: \"0000000000000000000000000000000000000000000000000000000000000000\"",
		"rules_hash: \"0000000000000000000000000000000000000000000000000000000000000000\"",
		"generated_at: \"2026-12-29T00:00:00Z\"",
		"---",
		"",
		"# " + domain + " Specialist",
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
}

func TestCompactionCoordinatorAutoHydratePreservesExplicitFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1) +
		"\n[maldrek.specialists]\narchitect_handoff = \"auto\"\n"
	repo, home, env := initTestGitRepo(t, strictTOML)
	branch := "feat/v3-hydrate"
	runTestGit(t, repo, "checkout", "-b", branch)

	localTOML := strings.Join([]string{
		"[maldrek.specialists.tier_map.antigravity]",
		`lightweight = ["Gemini Helium (Low)"]`,
		`standard = ["Gemini Helium (Medium)"]`,
		`flagship = ["Gemini Neon (High)"]`,
		`frontier = ["Gemini Neon (XHigh)"]`,
		"",
		"[maldrek.specialists.tier_map.antigravity.domains]",
		`testing = ["Gemini Helium (High)"]`,
		"",
	}, "\n")
	writeTestFile(t, filepath.Join(repo, ".maldrek.local.toml"), localTOML, 0o600)

	now := time.Date(2026, 12, 29, 5, 0, 0, 0, time.UTC)
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	// 1. Seed explicit Coordinator fields (Goal must NOT be clobbered by OriginalRequest).
	persisted, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:                CompactionRoleCoordinator,
		Branch:              branch,
		ConversationID:      "coord-v3-hydrate",
		Goal:                "Explicit owner goal wins",
		Phase:               "S1",
		LockedDecisions:     []string{"D1 zero footprint"},
		NegativeConstraints: []string{"No new packages"},
		ActiveLanes:         []string{"Slice V3-4"},
		Milestones:          []string{"Spec approved"},
		Notes:               []string{"Keep pure-FS hot path"},
		HomeDir:             home,
		Config:              cfg,
		Env:                 env,
		Now:                 func() time.Time { return now },
	})
	if err != nil || !persisted.OK {
		t.Fatalf("PersistCompactionTask: (%+v, %v)", persisted, err)
	}

	// 2. Populate live workflow state, architect spec, freeze, pending sweep receipt, and spawn_log.json.
	if _, err := sweepreceipt.InitBranchWorkflow(ctx, repo, sweepreceipt.InitWorkflowOptions{
		WorkflowOptions: sweepreceipt.WorkflowOptions{Branch: branch, HomeDir: home, Config: cfg, Env: env, Now: func() time.Time { return now }},
		PlanMode:        sweepreceipt.PlanModeDetailed,
		PlanSummary:     "v3 hydrate plan",
	}); err != nil {
		t.Fatalf("InitBranchWorkflow: %v", err)
	}
	if _, err := sweepreceipt.ConfirmBranchWorkflowPlan(ctx, repo, sweepreceipt.ConfirmPlanOptions{
		WorkflowOptions: sweepreceipt.WorkflowOptions{Branch: branch, HomeDir: home, Config: cfg, Env: env, Now: func() time.Time { return now }},
		OwnerApproved:   true,
	}); err != nil {
		t.Fatalf("ConfirmBranchWorkflowPlan: %v", err)
	}
	if _, err := sweepreceipt.AdvanceBranchWorkflow(ctx, repo, sweepreceipt.AdvanceWorkflowOptions{
		WorkflowOptions: sweepreceipt.WorkflowOptions{Branch: branch, HomeDir: home, Config: cfg, Env: env, Now: func() time.Time { return now }},
		ToPhase:         sweepreceipt.WorkflowPhaseS3,
		Event:           "confirm",
	}); err != nil {
		t.Fatalf("AdvanceBranchWorkflow(S3): %v", err)
	}
	if _, err := sweepreceipt.AdvanceBranchWorkflow(ctx, repo, sweepreceipt.AdvanceWorkflowOptions{
		WorkflowOptions: sweepreceipt.WorkflowOptions{Branch: branch, HomeDir: home, Config: cfg, Env: env, Now: func() time.Time { return now }},
		ToPhase:         sweepreceipt.WorkflowPhaseS4,
		Event:           "skip_spec",
	}); err != nil {
		t.Fatalf("AdvanceBranchWorkflow(S4): %v", err)
	}

	hooksOff := false
	specRes, err := sweepreceipt.SaveBranchSpec(ctx, repo, cfg, branch, makeValidV3TestSpec(), sweepreceipt.SaveSpecOptions{
		Reason:                   "initial v1 spec",
		AgentID:                  "arch-1",
		SubagentSpawnHooksActive: &hooksOff,
		ResolveOpts:              resolveOpts,
		Now:                      func() time.Time { return now },
	})
	if err != nil || !specRes.OK {
		t.Fatalf("SaveBranchSpec: (%+v, %v)", specRes, err)
	}

	freezeRes, err := sweepreceipt.AcquireFreeze(ctx, repo, sweepreceipt.FreezeOptions{
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	})
	if err != nil || !freezeRes.Active {
		t.Fatalf("AcquireFreeze: (%+v, %v)", freezeRes, err)
	}

	if err := sweepreceipt.RecordObservedSpawn(repo, cfg.Mode, sweepreceipt.ObservedSpawnEntry{
		Timestamp:      now.Format(time.RFC3339),
		Domain:         "backend",
		Model:          "Gemini Neon (High)",
		ResolvedEffort: "high",
	}, resolveOpts); err != nil {
		t.Fatalf("RecordObservedSpawn: %v", err)
	}

	// 3. Call SyncCoordinatorLedgerSnapshot with PATH="" (zero git subprocesses) and explicit sweep pass hints.
	emptyPathEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		emptyPathEnv[k] = v
	}
	emptyPathEnv["PATH"] = ""
	openFindings := 2
	summary, err := SyncCoordinatorLedgerSnapshot(ctx, repo, CoordinatorSnapshotHints{
		Branch:            branch,
		ConversationID:    "coord-v3-hydrate",
		LastUserInput:     "Auto-captured original request excerpt for v3 hydration",
		ReceiptStatus:     ReceiptStatusPending,
		RequiredPasses:    []string{"code-review", "security-audit", "performance-audit"},
		CompletedPasses:   []string{"code-review"},
		MissingPasses:     []string{"security-audit", "performance-audit"},
		OpenFindingsCount: &openFindings,
		Harnesses:         []string{"antigravity"},
		HomeDir:           home,
		Config:            cfg,
		Env:               emptyPathEnv,
		Now:               func() time.Time { return now.Add(2 * time.Minute) },
	})
	if err != nil || summary == nil || !summary.Present {
		t.Fatalf("SyncCoordinatorLedgerSnapshot(PATH='') = (%+v, %v)", summary, err)
	}

	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}
	rec, _, mdPath, ok := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-v3-hydrate"))
	if !ok {
		t.Fatalf("loadCoordinatorLedger failed")
	}

	// Verify explicit fields preserved verbatim.
	if rec.CreatedAt != now.Format(time.RFC3339Nano) {
		t.Errorf("CreatedAt clobbered: got %q, want %q", rec.CreatedAt, now.Format(time.RFC3339Nano))
	}
	if rec.Goal != "Explicit owner goal wins" {
		t.Errorf("explicit Goal clobbered: got %q", rec.Goal)
	}
	if !slices.Equal(rec.LockedDecisions, []string{"D1 zero footprint"}) ||
		!slices.Equal(rec.NegativeConstraints, []string{"No new packages"}) ||
		!slices.Equal(rec.ActiveLanes, []string{"Slice V3-4"}) ||
		!slices.Equal(rec.Milestones, []string{"Spec approved"}) ||
		!slices.Equal(rec.Notes, []string{"Keep pure-FS hot path"}) {
		t.Errorf("explicit slices were not preserved verbatim: %+v", rec)
	}

	// Verify auto-hydrated live fields.
	if rec.Phase != "S4" || rec.PlanMode != sweepreceipt.PlanModeDetailed || rec.NextRequiredStep == "" {
		t.Errorf("workflow fields not hydrated: phase=%q plan=%q next=%q", rec.Phase, rec.PlanMode, rec.NextRequiredStep)
	}
	if rec.SpecRevision != specRes.Revision || rec.SpecSHA256 != specRes.Metadata.SpecSHA256 || rec.SpecPath == "" {
		t.Errorf("spec fields not hydrated: rev=%d sha=%q path=%q", rec.SpecRevision, rec.SpecSHA256, rec.SpecPath)
	}
	if !rec.FreezeActive || rec.ReceiptStatus != ReceiptStatusPending || rec.OpenFindingsCount != 2 {
		t.Errorf("sweep fields mismatch: freeze=%t receipt=%q open=%d", rec.FreezeActive, rec.ReceiptStatus, rec.OpenFindingsCount)
	}
	if !slices.Equal(rec.RequiredPasses, []string{"code-review", "security-audit", "performance-audit"}) ||
		!slices.Equal(rec.CompletedPasses, []string{"code-review"}) ||
		!slices.Equal(rec.MissingPasses, []string{"security-audit", "performance-audit"}) {
		t.Errorf("pass slices mismatch: req=%v comp=%v miss=%v", rec.RequiredPasses, rec.CompletedPasses, rec.MissingPasses)
	}
	if rec.OriginalRequest != "Auto-captured original request excerpt for v3 hydration" {
		t.Errorf("OriginalRequest not captured: %q", rec.OriginalRequest)
	}
	if len(rec.TierMapSummary) == 0 || !strings.Contains(strings.Join(rec.TierMapSummary, "\n"), "domain:testing=Gemini Helium (High)") {
		t.Errorf("TierMapSummary missing domain override: %v", rec.TierMapSummary)
	}
	if len(rec.ObservedLanes) == 0 || !strings.Contains(rec.ObservedLanes[0], "domain=backend") {
		t.Errorf("ObservedLanes missing spawn_log entry: %v", rec.ObservedLanes)
	}

	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	for _, want := range []string{
		"## Tier Map (Exact Primary Models)",
		"MISSING: security-audit, performance-audit",
		"## Standing Coordinator Invariants & Hard Blockers",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("coordinator ledger markdown missing %q:\n%s", want, md)
		}
	}
}

func TestCompactionCoordinatorInlineAnchorInvariantsSurviveTruncation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)

	decisions := make([]string, 0, 20)
	lanes := make([]string, 0, 20)
	directives := make([]string, 0, 16)
	for i := 0; i < 20; i++ {
		decisions = append(decisions, fmt.Sprintf("Locked decision %02d: %s", i, strings.Repeat("preserve invariant ", 12)))
		lanes = append(lanes, fmt.Sprintf("Active lane %02d: %s", i, strings.Repeat("shard cleanly ", 12)))
	}
	for i := 0; i < 16; i++ {
		directives = append(directives, fmt.Sprintf("[2026-12-29T05:00:%02dZ] User directive %s", i, strings.Repeat("stay exhaustive ", 12)))
	}

	rec := CoordinatorLedgerRecord{
		SchemaVersion:   CompactionLedgerSchemaVersion,
		LedgerID:        "feat-heavy",
		Role:            CompactionRoleCoordinator,
		Branch:          "feat/heavy-anchor",
		Goal:            "Heavy ledger truncation stress test",
		Phase:           "S6",
		Round:           2,
		CommitStatus:    "COMMITTED",
		FreezeActive:    true,
		ReceiptStatus:   ReceiptStatusPending,
		MissingPasses:   []string{"security-audit", "performance-audit"},
		LockedDecisions: decisions,
		ActiveLanes:     lanes,
		UserDirectives:  directives,
	}

	anchor := renderCoordinatorInlineAnchor(rec, "/tmp/compaction/coordinator-feat-heavy.md")
	if len(anchor) > MaxCompactionInlineCoordinatorBytes {
		t.Fatalf("inline anchor len = %d, exceeds MaxCompactionInlineCoordinatorBytes (%d)", len(anchor), MaxCompactionInlineCoordinatorBytes)
	}
	for _, want := range []string{
		"truncated; read ledger path",
		"MISSING: security-audit, performance-audit",
		"### Standing Coordinator Invariants & Hard Blockers",
		"Exhaustive Within Scope",
		"Exact `tier_map` Primary Models",
		"Full Passes & Distinct Triage",
		"Hard Ban #1 & #4",
		"Real-Scenario & Whole-Class Sweep",
	} {
		if !strings.Contains(anchor, want) {
			t.Errorf("inline anchor missing %q:\n%s", want, anchor)
		}
	}

	// Verify full markdown includes all 5 invariants verbatim.
	md := formatCoordinatorLedgerMarkdown(rec)
	if !strings.Contains(md, "## Standing Coordinator Invariants & Hard Blockers") ||
		!strings.Contains(md, "Comprehensive, Complete, & Exhaustive Within Scope") ||
		!strings.Contains(md, "Real-Scenario Scope & Whole-Class Sibling Sweep") {
		t.Errorf("full coordinator markdown missing invariants:\n%s", md)
	}

	// Verify BuildCompactReminder emits Standing Coordinator Invariants even when MALDREK_DISABLE_COMPACTION_HOOK=1.
	disabledEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		disabledEnv[k] = v
	}
	disabledEnv[EnvDisableCompactionHook] = "1"
	rem, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:   GuardEventPreCompact,
		Format:  HookFormatClaude,
		HomeDir: home,
		Env:     disabledEnv,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(disabled): %v", err)
	}
	if !strings.Contains(rem.ReminderMarkdown, "### Standing Coordinator Invariants & Hard Blockers") {
		t.Errorf("disabled BuildCompactReminder missing Standing Coordinator Invariants:\n%s", rem.ReminderMarkdown)
	}
}

func TestCompactionPreInvocationDynamicTurnEvolutionAndZeroWriteFastPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	branch := "feat/v3-turn-evolution"
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 5, 10, 0, 0, time.UTC)

	nonCompactPath := filepath.Join(t.TempDir(), "turn-evo.jsonl")
	writeJSONLLines(t, nonCompactPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Initial turn"},
	})
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}
	jsonPath, _ := coordinatorLedgerPaths(storeDir, compactionBranchKey(branch, "coord-turn"))
	secret := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"

	callPreInv := func(invNum int, input, convID, agentType string, ts time.Time) {
		t.Helper()
		var body map[string]any
		fmtName := HookFormatAntigravity
		if agentType != "" {
			fmtName = HookFormatClaude
			body = map[string]any{
				"hook_event_name": "PreInvocation",
				"session_id":      convID,
				"cwd":             repo,
				"transcript_path": nonCompactPath,
				"invocation_num":  invNum,
				"last_user_input": input,
				"agent_type":      agentType,
			}
		} else {
			body = map[string]any{
				"hookEventName":  "PreInvocation",
				"conversationId": convID,
				"workspacePaths": []string{repo},
				"transcriptPath": nonCompactPath,
				"invocationNum":  invNum,
				"lastUserInput":  input,
			}
		}
		raw, _ := json.Marshal(body)
		res, cerr := CheckCompaction(ctx, repo, raw, CompactionCheckOptions{
			Format:  fmtName,
			HomeDir: home,
			Env:     env,
			Now:     func() time.Time { return ts },
		})
		if cerr != nil || !res.OK {
			t.Fatalf("CheckCompaction(inv=%d) = (%+v, %v)", invNum, res, cerr)
		}
	}

	// 1. invocationNum=0 Turn 1 creates Coordinator ledger, appends UserDirectives, auto-seeds Goal.
	callPreInv(0, "Implement slice V3 with token "+secret, "coord-turn", "", now)
	rec1, _, _, ok := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-turn"))
	if !ok {
		t.Fatalf("expected coordinator ledger created on invocationNum=0")
	}
	if !strings.Contains(rec1.Goal, "Implement slice V3") || strings.Contains(rec1.Goal, secret) {
		t.Errorf("Goal auto-seed/redaction failed: %q", rec1.Goal)
	}
	if len(rec1.UserDirectives) != 1 || !strings.Contains(rec1.UserDirectives[0], "REDACTED") {
		t.Errorf("UserDirectives Turn 1 mismatch: %v", rec1.UserDirectives)
	}
	stat1, err := os.Stat(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	raw1, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Repeat identical lastUserInput on invocationNum=0 -> ZERO disk writes (ModTime & bytes unchanged).
	callPreInv(0, "Implement slice V3 with token "+secret, "coord-turn", "", now.Add(time.Minute))
	stat2, err := os.Stat(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stat2.ModTime().Equal(stat1.ModTime()) || !bytes.Equal(raw1, raw2) {
		t.Fatalf("repeat unchanged lastUserInput wrote to disk")
	}

	// 3. invocationNum=1 with new lastUserInput -> ZERO disk writes.
	callPreInv(1, "Mid-loop input must be ignored", "coord-turn", "", now.Add(2*time.Minute))
	stat3, err := os.Stat(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	raw3, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stat3.ModTime().Equal(stat1.ModTime()) || !bytes.Equal(raw1, raw3) {
		t.Fatalf("invocationNum=1 unexpectedly wrote to disk")
	}

	// 4. Subagent turns (AgentType != "", [Message] prefix, CorrelatedRole == subagent) must NOT update Coordinator ledger.
	callPreInv(0, "Subagent AgentType input", "coord-turn", "testing", now.Add(3*time.Minute))
	callPreInv(0, "[Message] sender=coord content=Subagent envelope input", "coord-turn", "", now.Add(3*time.Minute))
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: "sub-cursor-conv",
		CorrelatedRole: CompactionRoleSubagent,
	}, now); err != nil {
		t.Fatal(err)
	}
	callPreInv(0, "Subagent cursor input", "sub-cursor-conv", "", now.Add(3*time.Minute))
	rawAfterSub, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw1, rawAfterSub) {
		t.Fatalf("subagent PreInvocation unexpectedly mutated Coordinator ledger")
	}

	// 5. Turn 2..18 on invocationNum=0 appends without clobbering Goal and caps at MaxCompactionUserDirectives (16).
	for i := 2; i <= MaxCompactionUserDirectives+2; i++ {
		callPreInv(0, fmt.Sprintf("Turn %02d new directive", i), "coord-turn", "", now.Add(time.Duration(i+3)*time.Minute))
	}
	recCap, _, _, ok := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-turn"))
	if !ok {
		t.Fatal("expected coordinator ledger after multi-turn evolution")
	}
	if len(recCap.UserDirectives) != MaxCompactionUserDirectives {
		t.Errorf("UserDirectives len = %d, want cap %d", len(recCap.UserDirectives), MaxCompactionUserDirectives)
	}
	if !strings.Contains(recCap.Goal, "Implement slice V3") {
		t.Errorf("explicit/seeded Goal was clobbered by later turns: %q", recCap.Goal)
	}
}

func TestCompactionAdhocSendMessageCoordinatorAndSubagentReanchor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	branch := "feat/v3-adhoc-msg"
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 5, 20, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cfg.RequireSpecialistSkills = false
	cfg.OrchestrationMode = "subagents"

	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}

	secret := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	sendMsg := func(toolName, senderConv, agentType, recipient, body string, useCfg *config.Config, useEnv map[string]string, ts time.Time) {
		t.Helper()
		var raw []byte
		fmtName := HookFormatAntigravity
		if agentType != "" {
			fmtName = HookFormatClaude
			raw, _ = json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"session_id":      senderConv,
				"agent_type":      agentType,
				"cwd":             repo,
				"tool_name":       toolName,
				"tool_input": map[string]any{
					"Recipient": recipient,
					"Message":   body,
				},
			})
		} else {
			raw, _ = json.Marshal(map[string]any{
				"hookEventName":  "PreToolUse",
				"conversationId": senderConv,
				"workspacePaths": []string{repo},
				"toolCall": map[string]any{
					"id":   "tc-msg",
					"name": toolName,
					"args": map[string]any{
						"Recipient": recipient,
						"Message":   body,
					},
				},
			})
		}
		dec, gerr := EvaluateGuard(ctx, repo, raw, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  fmtName,
			Config:  useCfg,
			HomeDir: home,
			Env:     useEnv,
			Now:     func() time.Time { return ts },
		})
		if gerr != nil || dec.Decision != GuardDecisionAllow {
			t.Fatalf("EvaluateGuard(%s) = (%+v, %v), want allow", toolName, dec, gerr)
		}
	}

	// 1. Coordinator -> Subagent send_message & SendMessage persist Coordinator AdhocMessages + followup-<hash>.{json,md}.
	sendMsg("send_message", "coord-lead-1", "", "sub-matched-1", "Follow-up directive one with "+secret, cfg, env, now)
	sendMsg("SendMessage", "coord-lead-1", "", "sub-unreg-1", "Unregistered subagent directive two", cfg, env, now.Add(time.Minute))

	coordRec, _, _, hasCoord := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-lead-1"))
	if !hasCoord || len(coordRec.AdhocMessages) != 2 {
		t.Fatalf("expected 2 AdhocMessages on Coordinator ledger, got (%v, %+v)", hasCoord, coordRec.AdhocMessages)
	}
	if strings.Contains(coordRec.AdhocMessages[0], secret) || !strings.Contains(coordRec.AdhocMessages[0], "REDACTED") {
		t.Errorf("Coordinator AdhocMessages failed redaction: %v", coordRec.AdhocMessages)
	}

	fuJSON, fuMD := subagentFollowupPaths(storeDir, "sub-matched-1")
	fuRaw, err := os.ReadFile(fuJSON)
	if err != nil {
		t.Fatalf("read followup JSON: %v", err)
	}
	if strings.Contains(string(fuRaw), secret) || !strings.Contains(string(fuRaw), "REDACTED") {
		t.Errorf("followup JSON leaked secret: %s", string(fuRaw))
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{fuJSON, fuMD} {
			info, serr := os.Stat(p)
			if serr != nil {
				t.Fatalf("stat %s: %v", p, serr)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("%s perm = %o, want 0600", p, info.Mode().Perm())
			}
		}
	}

	// 2. Directionality guards ignore subagent -> Coordinator replies.
	sendMsg("send_message", "sub-reply-agent", "testing", "coord-lead-1", "reply via agentType", cfg, env, now.Add(2*time.Minute))
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: "sub-reply-cursor",
		CorrelatedRole: CompactionRoleSubagent,
	}, now); err != nil {
		t.Fatal(err)
	}
	sendMsg("send_message", "sub-reply-cursor", "", "coord-lead-1", "reply via cursor", cfg, env, now.Add(2*time.Minute))
	sendMsg("send_message", "other-unknown", "", "coord-lead-1", "reply targeting coord ConversationID", cfg, env, now.Add(2*time.Minute))

	leadEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		leadEnv[k] = v
	}
	leadEnv["MALDREK_LEAD_CONVERSATION_ID"] = "coord-lead-1"
	sendMsg("send_message", "impostor-conv", "", "sub-matched-1", "mismatch lead env", cfg, leadEnv, now.Add(2*time.Minute))

	coordAfterReplies, _, _, _ := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-lead-1"))
	if len(coordAfterReplies.AdhocMessages) != 2 {
		t.Fatalf("directionality guard failed: AdhocMessages grew to %d: %v", len(coordAfterReplies.AdhocMessages), coordAfterReplies.AdhocMessages)
	}
	if _, _, _, hasCoordFU := loadSubagentFollowupByConvID(storeDir, "coord-lead-1"); hasCoordFU {
		t.Fatalf("subagent reply created followup ledger for Coordinator conversation ID")
	}

	// 3. single-agent and MALDREK_DISABLE_COMPACTION_HOOK=1 perform zero I/O.
	singleCfg := *cfg
	singleCfg.OrchestrationMode = "single-agent"
	sendMsg("send_message", "coord-lead-1", "", "sub-single", "ignored single-agent", &singleCfg, env, now.Add(3*time.Minute))
	if _, _, _, ok := loadSubagentFollowupByConvID(storeDir, "sub-single"); ok {
		t.Fatalf("single-agent unexpectedly persisted followup ledger")
	}
	disabledEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		disabledEnv[k] = v
	}
	disabledEnv[EnvDisableCompactionHook] = "1"
	sendMsg("send_message", "coord-lead-1", "", "sub-disabled", "ignored disabled env", cfg, disabledEnv, now.Add(3*time.Minute))
	if _, _, _, ok := loadSubagentFollowupByConvID(storeDir, "sub-disabled"); ok {
		t.Fatalf("MALDREK_DISABLE_COMPACTION_HOOK=1 unexpectedly persisted followup ledger")
	}

	// 4. Matched subagent with long initial prompt still receives Ad-Hoc Follow-Up Directives inside <= 4096 B.
	longPrompt := "Long matched subagent brief " + strings.Repeat("context padding line for budget test ", 160)
	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleSubagent,
		ConversationID:  "coord-lead-1",
		Domain:          "testing",
		SpecialistSkill: ".maldrek/specialists/testing/SKILL.md",
		WorkerRoleLabel: "Testing Specialist",
		Model:           "pro",
		Prompt:          longPrompt,
		HomeDir:         home,
		Config:          cfg,
		Env:             env,
		Now:             func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask(subagent): %v", err)
	}
	matchedTx := filepath.Join(t.TempDir(), "matched-sub.jsonl")
	writeJSONLLines(t, matchedTx, []map[string]any{
		{"step_index": 0, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=coord-lead-1 content=" + longPrompt + "\n</SYSTEM_MESSAGE>"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkMatched, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: matchedTx,
		ConversationID: "sub-matched-1",
		HomeDir:        home,
		Config:         cfg,
		Env:            env,
		Now:            func() time.Time { return now.Add(4 * time.Minute) },
	})
	if err != nil || !chkMatched.Compacted || chkMatched.Role != CompactionRoleSubagent || chkMatched.Ledger == nil {
		t.Fatalf("CheckCompaction(matched subagent) = (%+v, %v)", chkMatched, err)
	}
	if len(chkMatched.Ledger.InlineAnchor) > MaxCompactionInlineSubagentBytes {
		t.Fatalf("matched subagent inline anchor len = %d, exceeds %d", len(chkMatched.Ledger.InlineAnchor), MaxCompactionInlineSubagentBytes)
	}
	if !strings.Contains(chkMatched.InjectedMarkdown, "### Ad-Hoc Follow-Up Directives") || !strings.Contains(chkMatched.InjectedMarkdown, "Follow-up directive one") {
		t.Errorf("matched subagent CheckCompaction missing follow-up directive:\n%s", chkMatched.InjectedMarkdown)
	}
	remMatched, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		TranscriptPath: matchedTx,
		ConversationID: "sub-matched-1",
		HomeDir:        home,
		Config:         cfg,
		Env:            env,
	})
	if err != nil || remMatched.CompactionLedger == nil || !strings.Contains(remMatched.CompactionLedger.InlineAnchor, "### Ad-Hoc Follow-Up Directives") {
		t.Fatalf("BuildCompactReminder(matched subagent) missing follow-up directive: (%+v, %v)", remMatched, err)
	}

	// 5. Unregistered subagent receives Ad-Hoc Follow-Up Directives WITHOUT leaking Coordinator ledger (R1-K3).
	unregTx := filepath.Join(t.TempDir(), "unreg-sub-fu.jsonl")
	writeJSONLLines(t, unregTx, []map[string]any{
		{"step_index": 0, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "[Message] sender=coord-lead-1 content=Unregistered brief.\n</SYSTEM_MESSAGE>"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkUnreg, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: unregTx,
		ConversationID: "sub-unreg-1",
		HomeDir:        home,
		Config:         cfg,
		Env:            env,
		Now:            func() time.Time { return now.Add(4 * time.Minute) },
	})
	if err != nil || !chkUnreg.Compacted || chkUnreg.Role != CompactionRoleSubagent {
		t.Fatalf("CheckCompaction(unregistered subagent) = (%+v, %v)", chkUnreg, err)
	}
	if !strings.Contains(chkUnreg.InjectedMarkdown, "### Ad-Hoc Follow-Up Directives") ||
		!strings.Contains(chkUnreg.InjectedMarkdown, "Unregistered subagent directive two") ||
		!strings.Contains(chkUnreg.InjectedMarkdown, "Do not claim Coordinator authority") {
		t.Errorf("unregistered subagent CheckCompaction missing directives/guardrail:\n%s", chkUnreg.InjectedMarkdown)
	}
	remUnreg, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventPreCompact,
		Format:         HookFormatClaude,
		TranscriptPath: unregTx,
		ConversationID: "sub-unreg-1",
		HomeDir:        home,
		Config:         cfg,
		Env:            env,
	})
	if err != nil || remUnreg.CompactionLedger == nil || !strings.Contains(remUnreg.CompactionLedger.InlineAnchor, "Unregistered subagent directive two") {
		t.Fatalf("BuildCompactReminder(unregistered subagent) missing follow-up directive: (%+v, %v)", remUnreg, err)
	}

	// 6. pruneCompactionStore enforces followup-* 7d TTL and 64 cap.
	fuPruneDir := filepath.Join(t.TempDir(), "followup-prune-store")
	if err := os.MkdirAll(fuPruneDir, 0o700); err != nil {
		t.Fatal(err)
	}
	expiredFU, _ := json.Marshal(SubagentFollowupRecord{
		SchemaVersion:           CompactionLedgerSchemaVersion,
		LedgerID:                "expired000000001",
		RecipientConversationID: "expired-sub",
		Entries:                 []SubagentFollowupEntry{},
		UpdatedAt:               now.Add(-CompactionDefaultTTL - time.Hour).Format(time.RFC3339Nano),
	})
	writeTestFile(t, filepath.Join(fuPruneDir, "followup-expired000000001.json"), string(expiredFU), 0o600)
	writeTestFile(t, filepath.Join(fuPruneDir, "followup-expired000000001.md"), "# expired\n", 0o600)
	for i := 0; i < MaxCompactionFollowupEntries+6; i++ {
		key := fmt.Sprintf("%016x", i)
		b, _ := json.Marshal(SubagentFollowupRecord{
			SchemaVersion:           CompactionLedgerSchemaVersion,
			LedgerID:                key,
			RecipientConversationID: fmt.Sprintf("sub-%d", i),
			Entries:                 []SubagentFollowupEntry{},
			UpdatedAt:               now.Add(-time.Duration(MaxCompactionFollowupEntries+6-i) * time.Minute).Format(time.RFC3339Nano),
		})
		writeTestFile(t, filepath.Join(fuPruneDir, "followup-"+key+".json"), string(b), 0o600)
		writeTestFile(t, filepath.Join(fuPruneDir, "followup-"+key+".md"), "# cap\n", 0o600)
	}
	pruneCompactionStore(fuPruneDir, now)
	if _, err := os.Stat(filepath.Join(fuPruneDir, "followup-expired000000001.json")); !os.IsNotExist(err) {
		t.Errorf("expected expired followup JSON pruned, stat err=%v", err)
	}
	fuEntries, err := os.ReadDir(fuPruneDir)
	if err != nil {
		t.Fatal(err)
	}
	fuCount := 0
	for _, e := range fuEntries {
		if strings.HasPrefix(e.Name(), "followup-") && strings.HasSuffix(e.Name(), ".json") {
			fuCount++
		}
	}
	if fuCount != MaxCompactionFollowupEntries {
		t.Fatalf("after prune remaining followup JSON = %d, want %d", fuCount, MaxCompactionFollowupEntries)
	}
}

func TestCompactionObservedLanesDedupEffortAndCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	branch := "feat/v3-lanes"
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 5, 30, 0, 0, time.UTC)

	writeTestFile(t, filepath.Join(repo, ".maldrek", "specialists", "backend", "SKILL.md"), makeTailoredSkillFixture("backend"), 0o644)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cfg.RequireSpecialistSkills = false
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}

	// Seed 30 bare spawn_log.json entries (> MaxCompactionObservedLanes=24).
	for i := 0; i < 30; i++ {
		if err := sweepreceipt.RecordObservedSpawn(repo, cfg.Mode, sweepreceipt.ObservedSpawnEntry{
			Timestamp:      now.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			Domain:         fmt.Sprintf("domain-%02d", i),
			Model:          "Gemini Helium (Medium)",
			ResolvedEffort: "medium",
		}, resolveOpts); err != nil {
			t.Fatalf("RecordObservedSpawn(%d): %v", i, err)
		}
	}

	// Trigger EvaluateGuard spawn that shares timestamp/domain/model with a bare row -> upgrades with ledger=<id> without duplication.
	spawnTS := now.Add(30 * time.Second)
	if err := sweepreceipt.RecordObservedSpawn(repo, cfg.Mode, sweepreceipt.ObservedSpawnEntry{
		Timestamp:      spawnTS.Format(time.RFC3339),
		Domain:         "backend",
		Model:          "pro",
		ResolvedEffort: "high",
	}, resolveOpts); err != nil {
		t.Fatalf("RecordObservedSpawn(backend): %v", err)
	}
	spawnPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "coord-lanes-1",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-lane-1",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "self",
				"Role":     "Backend Implementer",
				"Model":    "pro",
				"Prompt":   "Read .maldrek/specialists/backend/SKILL.md and cite Loaded skill: backend. Implement v3.",
			},
		},
	})
	dec, err := EvaluateGuard(ctx, repo, spawnPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return spawnTS },
	})
	if err != nil || dec.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(spawn) = (%+v, %v)", dec, err)
	}

	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatal(err)
	}
	rec, _, _, ok := loadCoordinatorLedger(storeDir, compactionBranchKey(branch, "coord-lanes-1"))
	if !ok {
		t.Fatal("expected coordinator ledger created after spawn")
	}
	if len(rec.ObservedLanes) != MaxCompactionObservedLanes {
		t.Fatalf("ObservedLanes len = %d, want cap %d", len(rec.ObservedLanes), MaxCompactionObservedLanes)
	}
	backendMatches := 0
	for _, ln := range rec.ObservedLanes {
		if strings.Contains(ln, "domain=backend") && strings.Contains(ln, "model=pro") {
			backendMatches++
			if !strings.Contains(ln, "ledger=") || !strings.Contains(ln, "effort=") || !strings.Contains(ln, "role=self") {
				t.Errorf("upgraded backend lane missing ledger/effort/role: %q", ln)
			}
		}
	}
	if backendMatches != 1 {
		t.Errorf("expected exactly 1 deduplicated upgraded backend lane, got %d in %v", backendMatches, rec.ObservedLanes)
	}

	t.Run("sorts_chronologically_and_retains_newest_over_older_spawn_log", func(t *testing.T) {
		t.Parallel()
		existing := []string{
			"[2026-12-29T04:22:00Z] domain=backend model=Gemini Helium (Medium) effort=medium",
			"[2026-12-29T04:30:00Z] domain=testing model=Gemini Helium (Medium) effort=medium",
			"[2026-12-29T04:35:00Z] domain=documentation model=Gemini Helium (Medium) effort=medium",
			"[2026-12-29T04:41:00Z] domain=backend model=Gemini Helium (Medium) effort=medium role=self ledger=20261229T044100Z-abc123",
		}
		olderBase := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
		spawnEntries := make([]sweepreceipt.ObservedSpawnEntry, 0, 34)
		for i := 0; i < 30; i++ {
			spawnEntries = append(spawnEntries, sweepreceipt.ObservedSpawnEntry{
				Timestamp:      olderBase.Add(time.Duration(i*5) * time.Minute).Format(time.RFC3339),
				Domain:         fmt.Sprintf("older-%02d", i),
				Model:          "Gemini Helium (Low)",
				ResolvedEffort: "low",
			})
		}
		// Matching newer entries (must deduplicate and not push newest entries out).
		spawnEntries = append(spawnEntries,
			sweepreceipt.ObservedSpawnEntry{Timestamp: "2026-12-29T04:22:00Z", Domain: "backend", Model: "Gemini Helium (Medium)", ResolvedEffort: "medium"},
			sweepreceipt.ObservedSpawnEntry{Timestamp: "2026-12-29T04:30:00Z", Domain: "testing", Model: "Gemini Helium (Medium)", ResolvedEffort: "medium"},
			sweepreceipt.ObservedSpawnEntry{Timestamp: "2026-12-29T04:35:00Z", Domain: "documentation", Model: "Gemini Helium (Medium)", ResolvedEffort: "medium"},
			sweepreceipt.ObservedSpawnEntry{Timestamp: "2026-12-29T04:41:00Z", Domain: "backend", Model: "Gemini Helium (Medium)", ResolvedEffort: "medium"},
		)

		got := mergeObservedLanes(existing, nil, spawnEntries, MaxCompactionObservedLanes)
		if len(got) != MaxCompactionObservedLanes {
			t.Fatalf("len(got) = %d, want %d", len(got), MaxCompactionObservedLanes)
		}
		// Assert strictly ascending chronological order.
		var prev time.Time
		for i, ln := range got {
			ts, ok := parseObservedLaneTimestamp(ln)
			if !ok {
				t.Fatalf("entry %d missing parseable timestamp: %q", i, ln)
			}
			if i > 0 && !ts.After(prev) {
				t.Fatalf("entries not strictly ascending at %d: prev=%s curr=%s line=%q", i, prev, ts, ln)
			}
			prev = ts
		}
		// Assert all 4 newest existing entries are retained at the tail (with ledger preserved).
		tail := got[len(got)-len(existing):]
		for i, want := range existing {
			if tail[i] != want {
				t.Errorf("tail[%d] = %q, want %q", i, tail[i], want)
			}
		}
	})
}

func TestCompactionCoordinatorMultiSessionHandoffAndSessionIDFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	branch := "feat/i83-r2-k1-handoff"
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 5, 30, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	branchKey := compactionBranchKey(branch, "coord-1")

	// 1. Seed Coordinator ledger under coord-1 with explicit Goal/LockedDecisions/CreatedAt.
	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:            CompactionRoleCoordinator,
		ConversationID:  "coord-1",
		Goal:            "PRESERVED_GOAL_I83_R2_K1",
		LockedDecisions: []string{"D1 locked"},
		HomeDir:         home,
		Config:          cfg,
		Env:             env,
		Now:             func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask(coord-1): %v", err)
	}
	if _, err := SyncCoordinatorLedgerSnapshot(ctx, repo, CoordinatorSnapshotHints{
		Branch:                branch,
		ConversationID:        "coord-1",
		RefreshConversationID: true,
		LastUserInput:         "initial directive",
		RecordUserDirective:   true,
		HomeDir:               home,
		Config:                cfg,
		Env:                   env,
		Now:                   func() time.Time { return now },
	}); err != nil {
		t.Fatalf("SyncCoordinatorLedgerSnapshot(coord-1): %v", err)
	}
	rec1, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || rec1.ConversationID != "coord-1" {
		t.Fatalf("expected coord-1 ledger, got ok=%t rec=%+v", ok, rec1)
	}
	origCreatedAt := rec1.CreatedAt

	// (a) Unset-env Antigravity SessionStart preserves coord-1 without overwriting ConversationID,
	// while explicit Lead Antigravity SessionStart (MALDREK_LEAD_CONVERSATION_ID=coord-2) refreshes it.
	if _, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "sub-unset",
		HomeDir:        home,
		Env:            env,
	}); err != nil {
		t.Fatalf("BuildCompactReminder(sub-unset unset env): %v", err)
	}
	recUnset, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recUnset.ConversationID != "coord-1" || recUnset.Goal != "PRESERVED_GOAL_I83_R2_K1" || len(recUnset.LockedDecisions) != 1 || recUnset.CreatedAt != origCreatedAt {
		t.Fatalf("unset-env Antigravity SessionStart should preserve coord-1: ok=%t rec=%+v", ok, recUnset)
	}

	leadEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		leadEnv[k] = v
	}
	leadEnv["MALDREK_LEAD_CONVERSATION_ID"] = "coord-2"
	if _, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "coord-2",
		HomeDir:        home,
		Env:            leadEnv,
	}); err != nil {
		t.Fatalf("BuildCompactReminder(coord-2 lead env): %v", err)
	}
	rec2, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || rec2.ConversationID != "coord-2" || rec2.Goal != "PRESERVED_GOAL_I83_R2_K1" || len(rec2.LockedDecisions) != 1 || rec2.CreatedAt != origCreatedAt {
		t.Fatalf("BuildCompactReminder handoff failed: ok=%t rec=%+v", ok, rec2)
	}

	// (b) coord-3 resumes via BuildCompactReminder using SessionID-only fallback.
	if _, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:     GuardEventPreCompact,
		Format:    HookFormatClaude,
		SessionID: "coord-3",
		HomeDir:   home,
		Env:       env,
	}); err != nil {
		t.Fatalf("BuildCompactReminder(SessionID coord-3): %v", err)
	}
	rec3, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || rec3.ConversationID != "coord-3" || rec3.Goal != "PRESERVED_GOAL_I83_R2_K1" || rec3.CreatedAt != origCreatedAt {
		t.Fatalf("BuildCompactReminder SessionID fallback handoff failed: ok=%t rec=%+v", ok, rec3)
	}

	// (c) coord-4 resumes via PreInvocation invocationNum=0 even with unchanged LastUserInput.
	t4 := now.Add(time.Minute)
	invZero := 0
	if _, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		ConversationID: "coord-4",
		InvocationNum:  &invZero,
		LastUserInput:  "initial directive",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return t4 },
	}); err != nil {
		t.Fatalf("CheckCompaction(PreInvocation coord-4): %v", err)
	}
	rec4, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || rec4.ConversationID != "coord-4" || rec4.Goal != "PRESERVED_GOAL_I83_R2_K1" || rec4.CreatedAt != origCreatedAt {
		t.Fatalf("PreInvocation handoff failed: ok=%t rec=%+v", ok, rec4)
	}

	// (d) coord-2 resumes via Coordinator invoke_subagent.
	t5 := now.Add(2 * time.Minute)
	spawnPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "coord-2",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-handoff-spawn",
			"name": "invoke_subagent",
			"args": map[string]any{
				"TypeName": "self",
				"Role":     "Backend Implementer",
				"Model":    "pro",
				"Prompt":   "Read .maldrek/specialists/backend/SKILL.md and cite Loaded skill: backend.",
			},
		},
	})
	decSpawn, err := EvaluateGuard(ctx, repo, spawnPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return t5 },
	})
	if err != nil || decSpawn.Decision != GuardDecisionAllow {
		t.Fatalf("EvaluateGuard(invoke_subagent coord-2) = (%+v, %v)", decSpawn, err)
	}
	rec5, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || rec5.ConversationID != "coord-2" || rec5.Goal != "PRESERVED_GOAL_I83_R2_K1" || rec5.CreatedAt != origCreatedAt {
		t.Fatalf("invoke_subagent handoff failed: ok=%t rec=%+v", ok, rec5)
	}

	// 2. Subagent reply targeting coord-2 AND peer subagent send_message are both skipped.
	replyPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "sub-peer-a",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-reply-skip",
			"name": "send_message",
			"args": map[string]any{
				"Recipient": "coord-2",
				"Message":   "SUBAGENT_REPLY_MUST_SKIP",
			},
		},
	})
	peerPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "sub-peer-a",
		"workspacePaths": []string{repo},
		"toolCall": map[string]any{
			"id":   "tc-peer-skip",
			"name": "send_message",
			"args": map[string]any{
				"Recipient": "sub-peer-b",
				"Message":   "PEER_MSG_MUST_SKIP",
			},
		},
	})
	for _, p := range [][]byte{replyPayload, peerPayload} {
		dec, err := EvaluateGuard(ctx, repo, p, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  HookFormatAntigravity,
			Config:  cfg,
			HomeDir: home,
			Env:     env,
			Now:     func() time.Time { return t5.Add(time.Second) },
		})
		if err != nil || dec.Decision != GuardDecisionAllow {
			t.Fatalf("EvaluateGuard(send_message skip) = (%+v, %v)", dec, err)
		}
	}
	recAfterSkip, _, _, _ := loadCoordinatorLedger(storeDir, branchKey)
	if len(recAfterSkip.AdhocMessages) != 0 {
		t.Fatalf("expected 0 AdhocMessages from subagent/peer messages, got %v", recAfterSkip.AdhocMessages)
	}
	if _, _, _, hasCoordFU := loadSubagentFollowupByConvID(storeDir, "coord-2"); hasCoordFU {
		t.Fatalf("expected no followup-<hash(coord-2)> created by subagent reply")
	}

	// 3. Pre-existing stray followup-<hash(coord-2)> must NOT hijack coord-2 via isKnownCoord.
	if _, _, _, err := writeSubagentFollowupRecord(storeDir, SubagentFollowupRecord{
		RecipientConversationID: "coord-2",
		Branch:                  branch,
		Entries: []SubagentFollowupEntry{
			{
				Timestamp:            t5.UTC().Format(time.RFC3339),
				SenderConversationID: "someone-else",
				MessageExcerpt:       "STRAY_FOLLOWUP_ON_COORD",
			},
		},
	}, t5); err != nil {
		t.Fatalf("writeSubagentFollowupRecord(stray coord-2): %v", err)
	}
	if sum, isSub := loadSubagentCompactLedgerSummary(repo, "", "coord-2", HookFormatAntigravity, cfg, resolveOpts); isSub || sum != nil {
		t.Fatalf("loadSubagentCompactLedgerSummary misclassified coord-2 as subagent: sum=%+v isSub=%t", sum, isSub)
	}
	plainCompPath := filepath.Join(t.TempDir(), "coord-stray-followup.jsonl")
	writeJSONLLines(t, plainCompPath, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "Coordinator resume line"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkCoord, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: plainCompPath,
		ConversationID: "coord-2",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return t5.Add(2 * time.Second) },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(coord-2 with stray followup): %v", err)
	}
	if chkCoord.Role != CompactionRoleCoordinator {
		t.Fatalf("CheckCompaction misclassified coord-2: role=%s", chkCoord.Role)
	}

	// 4. Unregistered subagent carrying followup-* skips PreInvocation turn capture and never overwrites coord-2.
	subFU := "unregistered-sub-fu"
	if _, _, _, err := writeSubagentFollowupRecord(storeDir, SubagentFollowupRecord{
		RecipientConversationID: subFU,
		Branch:                  branch,
		Entries: []SubagentFollowupEntry{
			{
				Timestamp:            t5.UTC().Format(time.RFC3339),
				SenderConversationID: "coord-2",
				MessageExcerpt:       "ASSIGNED_TO_UNREGISTERED_SUB",
			},
		},
	}, t5); err != nil {
		t.Fatalf("writeSubagentFollowupRecord(unregistered sub): %v", err)
	}
	if _, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		ConversationID: subFU,
		InvocationNum:  &invZero,
		LastUserInput:  "SUBAGENT_TURN_MUST_NOT_CAPTURE",
		HomeDir:        home,
		Env:            env,
		Now:            func() time.Time { return t5.Add(3 * time.Second) },
	}); err != nil {
		t.Fatalf("CheckCompaction(unregistered sub PreInvocation): %v", err)
	}
	recFinal, _, _, _ := loadCoordinatorLedger(storeDir, branchKey)
	if recFinal.ConversationID != "coord-2" {
		t.Fatalf("unregistered subagent overwrote Coordinator ConversationID: got %q, want coord-2", recFinal.ConversationID)
	}
	for _, d := range recFinal.UserDirectives {
		if strings.Contains(d, "SUBAGENT_TURN_MUST_NOT_CAPTURE") {
			t.Fatalf("unregistered subagent captured into Coordinator UserDirectives: %q", d)
		}
	}
}

func TestCompactionObservedLanesMultiWordModelAndParallelSameSecond(t *testing.T) {
	t.Parallel()

	// 1. Multi-word models in the same second produce distinct baseKeys.
	lineMed := "[2026-12-29T05:30:00Z] domain=backend model=Gemini Helium (Medium) effort=medium role=Codebase Researcher"
	lineHigh := "[2026-12-29T05:30:00Z] domain=backend model=Gemini Helium (High) effort=high role=Codebase Researcher"
	baseMed, ledMed := observedLaneDedupKey(lineMed)
	baseHigh, ledHigh := observedLaneDedupKey(lineHigh)
	if baseMed == "" || baseHigh == "" || baseMed == baseHigh {
		t.Fatalf("expected distinct non-empty baseKeys, got med=%q high=%q", baseMed, baseHigh)
	}
	if ledMed != "" || ledHigh != "" {
		t.Fatalf("expected empty ledgerIDs on bare lines, got med=%q high=%q", ledMed, ledHigh)
	}

	// 2. Parallel same-second workers with identical model and distinct ledger IDs are both preserved.
	// 3. Bare spawn_log.json row upgrades in place to ledger=<id1> without duplication.
	bareSpawn := []sweepreceipt.ObservedSpawnEntry{
		{
			Timestamp:      "2026-12-29T05:30:00Z",
			Domain:         "backend",
			Model:          "Gemini Helium (Medium)",
			ResolvedEffort: "medium",
		},
		{
			Timestamp:      "2026-12-29T05:30:00Z",
			Domain:         "backend",
			Model:          "Gemini Helium (High)",
			ResolvedEffort: "high",
		},
	}
	incoming := []string{
		"[2026-12-29T05:30:00Z] domain=backend model=Gemini Helium (Medium) effort=medium role=self ledger=20261229T053000Z-aaaa11111111",
		"[2026-12-29T05:30:00Z] domain=backend model=Gemini Helium (Medium) effort=medium role=self ledger=20261229T053000Z-bbbb22222222",
	}
	merged := mergeObservedLanes(nil, incoming, bareSpawn, MaxCompactionObservedLanes)
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged lanes (id1 upgraded + id2 parallel + High distinct), got %d: %v", len(merged), merged)
	}
	var gotID1, gotID2, gotHigh, gotBareMed int
	for _, ln := range merged {
		switch {
		case strings.Contains(ln, "ledger=20261229T053000Z-aaaa11111111"):
			gotID1++
		case strings.Contains(ln, "ledger=20261229T053000Z-bbbb22222222"):
			gotID2++
		case strings.Contains(ln, "model=Gemini Helium (High)"):
			gotHigh++
		case strings.Contains(ln, "model=Gemini Helium (Medium)") && !strings.Contains(ln, "ledger="):
			gotBareMed++
		}
	}
	if gotID1 != 1 || gotID2 != 1 || gotHigh != 1 || gotBareMed != 0 {
		t.Fatalf("unexpected lane counts: id1=%d id2=%d high=%d bareMed=%d in %v", gotID1, gotID2, gotHigh, gotBareMed, merged)
	}
}

func TestCompactionInlineTailBudgetPriorityTruncationAndNoDanglingHeaders(t *testing.T) {
	t.Parallel()

	// 1. renderSubagentFollowupBlock UTF-8 truncation fallback and zero dangling header.
	bigMsg := "Directive-" + strings.Repeat("é", 400) + "-END"
	fu := &SubagentFollowupRecord{
		RecipientConversationID: "sub-budget",
		Branch:                  "feat/i83-r2-k3",
		Entries: []SubagentFollowupEntry{
			{
				Timestamp:            "2026-12-29T05:30:00Z",
				SenderConversationID: "coord-1",
				MessageExcerpt:       bigMsg,
			},
		},
	}
	truncatedBlock := renderSubagentFollowupBlock(fu, "/tmp/compaction/followup.md", 300)
	if truncatedBlock == "" || len(truncatedBlock) > 300 || !utf8.ValidString(truncatedBlock) || !strings.HasSuffix(truncatedBlock, "...") {
		t.Fatalf("expected valid UTF-8 truncated followup block <= 300B ending in '...', got len=%d valid=%t:\n%q",
			len(truncatedBlock), utf8.ValidString(truncatedBlock), truncatedBlock)
	}
	if tiny := renderSubagentFollowupBlock(fu, "/tmp/compaction/followup.md", 20); tiny != "" {
		t.Fatalf("expected empty string when budget cannot fit header + excerpt, got %q", tiny)
	}

	// 2. renderCoordinatorInlineAnchor priority ordering, newest-8 inline cap vs 24 in full .md, and <= 4096B invariants.
	lanes := make([]string, 0, MaxCompactionObservedLanes)
	for i := 0; i < MaxCompactionObservedLanes; i++ {
		lanes = append(lanes, fmt.Sprintf("[2026-12-29T05:%02d:00Z] domain=lane-%02d model=Gemini Helium (Medium) effort=medium", i, i))
	}
	rec := CoordinatorLedgerRecord{
		Goal:          "Inline Priority Check",
		Phase:         "S4",
		Round:         3,
		ObservedLanes: lanes,
		AdhocMessages: []string{"[2026-12-29T05:31:00Z] -> recipient=sub-1: IMPORTANT_ADHOC_MSG"},
		Milestones:    []string{"MILESTONE_CHECKPOINT_ALPHA"},
	}
	anchor := renderCoordinatorInlineAnchor(rec, "/tmp/compaction/coord.md")
	if len(anchor) > MaxCompactionInlineCoordinatorBytes {
		t.Fatalf("anchor len=%d exceeds MaxCompactionInlineCoordinatorBytes (%d)", len(anchor), MaxCompactionInlineCoordinatorBytes)
	}
	idxMile := strings.Index(anchor, "- **Milestones:**")
	idxAdhoc := strings.Index(anchor, "- **Ad-Hoc Subagent Messages:**")
	idxSpawns := strings.Index(anchor, "- **Recent Observed Worker Spawns:**")
	if idxMile < 0 || idxAdhoc < 0 || idxSpawns < 0 || !(idxMile < idxAdhoc && idxAdhoc < idxSpawns) {
		t.Fatalf("expected Milestones < Ad-Hoc < Recent Observed Worker Spawns, got mile=%d adhoc=%d spawns=%d:\n%s",
			idxMile, idxAdhoc, idxSpawns, anchor)
	}
	if strings.Contains(anchor, "domain=lane-00") || !strings.Contains(anchor, fmt.Sprintf("domain=lane-%02d", MaxCompactionObservedLanes-1)) {
		t.Fatalf("expected inline anchor to cap spawns to newest %d:\n%s", maxCoordinatorInlineObservedLanes, anchor)
	}
	if !strings.Contains(anchor, "truncated; read ledger path for full details") {
		t.Fatalf("expected truncation pointer when older spawns are omitted inline:\n%s", anchor)
	}
	for _, want := range []string{
		"Exhaustive Within Scope",
		"Exact `tier_map` Primary Models",
		"Full Passes & Distinct Triage",
		"Hard Ban #1 & #4",
		"Real-Scenario & Whole-Class Sweep",
	} {
		if !strings.Contains(anchor, want) {
			t.Fatalf("anchor missing standing invariant %q:\n%s", want, anchor)
		}
	}

	fullMD := formatCoordinatorLedgerMarkdown(rec)
	if !strings.Contains(fullMD, "domain=lane-00") || !strings.Contains(fullMD, fmt.Sprintf("domain=lane-%02d", MaxCompactionObservedLanes-1)) {
		t.Fatalf("expected full coordinator markdown to retain all %d observed lanes", MaxCompactionObservedLanes)
	}

	// 3. Tight budget must never emit dangling empty "- **<Label>:**" headers.
	tightRec := CoordinatorLedgerRecord{
		Goal:            strings.Repeat("G", 200),
		UserDirectives:  []string{strings.Repeat("D", 1500)},
		LockedDecisions: []string{strings.Repeat("L", 1500)},
		Milestones:      []string{strings.Repeat("M", 1500)},
		Notes:           []string{strings.Repeat("N", 1500)},
	}
	tightAnchor := renderCoordinatorInlineAnchor(tightRec, "/tmp/compaction/tight.md")
	lines := strings.Split(tightAnchor, "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "- **") && strings.HasSuffix(ln, ":**") {
			if i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "  - ") {
				t.Fatalf("dangling empty section header %q in tight anchor:\n%s", ln, tightAnchor)
			}
		}
	}
}

func TestCompactionReadRegularDirEntryAndSinglePrune(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()

	// 1. readRegularCompactionDirEntry: regular file, symlink rejection, and oversize redaction.
	secret := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	regPath := filepath.Join(base, "regular.json")
	writeTestFile(t, regPath, `{"ok":true}`, 0o600)
	bigPath := filepath.Join(base, "big-"+secret+".json")
	writeTestFile(t, bigPath, strings.Repeat("x", 64), 0o600)
	linkPath := filepath.Join(base, "link.json")
	createdLink := false
	if runtime.GOOS != "windows" {
		if err := os.Symlink(regPath, linkPath); err == nil {
			createdLink = true
		}
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("os.ReadDir: %v", err)
	}
	byName := make(map[string]os.DirEntry, len(entries))
	for _, de := range entries {
		byName[de.Name()] = de
	}
	gotBytes, err := readRegularCompactionDirEntry(regPath, byName["regular.json"], 1024)
	if err != nil || string(gotBytes) != `{"ok":true}` {
		t.Fatalf("readRegularCompactionDirEntry(regular) = (%q, %v)", gotBytes, err)
	}
	_, errBig := readRegularCompactionDirEntry(bigPath, byName["big-"+secret+".json"], 16)
	var tooLarge *fsutil.FileTooLargeError
	if !errors.As(errBig, &tooLarge) || strings.Contains(errBig.Error(), secret) || !strings.Contains(errBig.Error(), "REDACTED") {
		t.Fatalf("readRegularCompactionDirEntry(oversize) expected redacted FileTooLargeError, got %v", errBig)
	}
	if createdLink {
		if _, errLink := readRegularCompactionDirEntry(linkPath, byName["link.json"], 1024); !errors.Is(errLink, fsutil.ErrSymlinkOrJunction) {
			t.Fatalf("readRegularCompactionDirEntry(symlink) expected ErrSymlinkOrJunction, got %v", errLink)
		}
	}

	// 2. matchSubagentLedgerByPrompt skips symlinked subagent-*.json and matches regular sibling.
	branch := "feat/i83-r2-k4-prune"
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 5, 45, 0, 0, time.UTC)
	storeDir, err := resolveCompactionStoreDir(repo, config.ResolveOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	prompt := "Match this exact prompt for symlink skip verification in K4."
	fullSHA, prefixSHA, prefixLen, _ := hashCompactionPrompt(prompt)
	_, _, savedSub, err := writeSubagentLedger(storeDir, SubagentLedgerRecord{
		Harness:            HookFormatAntigravity,
		Branch:             branch,
		Domain:             "testing",
		PromptSHA256:       fullSHA,
		PromptPrefixSHA256: prefixSHA,
		PromptPrefixLen:    prefixLen,
		PromptExcerpt:      prompt,
	}, now)
	if err != nil {
		t.Fatalf("writeSubagentLedger: %v", err)
	}
	if runtime.GOOS != "windows" {
		subJSON, _ := subagentLedgerPaths(storeDir, savedSub.LedgerID)
		_ = os.Symlink(subJSON, filepath.Join(storeDir, "subagent-99999999T000000Z-symlink00000.json"))
	}
	matchedRec, _, matched := matchSubagentLedgerByPrompt(storeDir, transcriptInitialPrompt{prompt: prompt})
	if !matched || matchedRec.LedgerID != savedSub.LedgerID {
		t.Fatalf("matchSubagentLedgerByPrompt = (%q, %t), want (%q, true)", matchedRec.LedgerID, matched, savedSub.LedgerID)
	}

	// 3. persistAllowedSubagentMessage updates Coordinator AdhocMessages + recipient followup-* and prunes expired entries.
	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	expiredTime := now.Add(-14 * 24 * time.Hour)
	expiredJSON, expiredMD, _, err := writeSubagentLedger(storeDir, SubagentLedgerRecord{
		Harness:       HookFormatAntigravity,
		Branch:        "feat/i83-r2-k4-prune",
		Domain:        "backend",
		PromptExcerpt: "expired ledger for prune verification",
	}, expiredTime)
	if err != nil {
		t.Fatalf("writeSubagentLedger(expired): %v", err)
	}
	msgPayload := GuardInput{
		ToolName:       "send_message",
		ConversationID: "coord-k4",
		ToolInput: map[string]any{
			"Recipient": "sub-k4",
			"Message":   "SINGLE_PRUNE_FOLLOWUP_K4",
		},
	}
	persistAllowedSubagentMessage(repo, cfg, msgPayload, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return now },
	}, HookFormatAntigravity, false)

	coordRec, _, _, ok := loadCoordinatorLedger(storeDir, compactionBranchKey("feat/i83-r2-k4-prune", "coord-k4"))
	if !ok || len(coordRec.AdhocMessages) != 1 || !strings.Contains(coordRec.AdhocMessages[0], "SINGLE_PRUNE_FOLLOWUP_K4") {
		t.Fatalf("expected AdhocMessages updated with K4 message, got ok=%t rec=%+v", ok, coordRec.AdhocMessages)
	}
	fuRec, _, _, ok := loadSubagentFollowupByConvID(storeDir, "sub-k4")
	if !ok || len(fuRec.Entries) != 1 || !strings.Contains(fuRec.Entries[0].MessageExcerpt, "SINGLE_PRUNE_FOLLOWUP_K4") {
		t.Fatalf("expected sub-k4 followup updated with K4 message, got ok=%t entries=%+v", ok, fuRec.Entries)
	}
	if _, err := os.Stat(expiredJSON); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired json %s pruned, stat err=%v", expiredJSON, err)
	}
	if _, err := os.Stat(expiredMD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired md %s pruned, stat err=%v", expiredMD, err)
	}
}

func TestCompactionNonLeadAntigravityLeadIsolationAndSessionStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	branch := "feat/i83-r3-k1-nonlead-isolation"
	repo, home, baseEnv := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 7, 20, 0, 0, time.UTC)

	cloneEnv := func(extra map[string]string) map[string]string {
		out := make(map[string]string, len(baseEnv)+len(extra))
		for k, v := range baseEnv {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	leadEnv := cloneEnv(map[string]string{"MALDREK_LEAD_CONVERSATION_ID": "coord-lead"})
	legacyEnv := cloneEnv(map[string]string{"STEWARDKIT_LEAD_CONVERSATION_ID": "coord-lead"})

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: leadEnv})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: leadEnv}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	branchKey := compactionBranchKey(branch, "coord-lead")

	// Seed Coordinator ledger pinned to coord-lead.
	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:           CompactionRoleCoordinator,
		ConversationID: "coord-lead",
		Goal:           "COORD_LEAD_ISOLATED_GOAL_I83_R3_K1",
		HomeDir:        home,
		Config:         cfg,
		Env:            leadEnv,
		Now:            func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask(coord-lead): %v", err)
	}

	// (a) Non-lead Antigravity SessionStart under MALDREK_LEAD_CONVERSATION_ID and legacy STEWARDKIT_LEAD_CONVERSATION_ID.
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{name: "MALDREK_LEAD_CONVERSATION_ID", env: leadEnv},
		{name: "STEWARDKIT_LEAD_CONVERSATION_ID", env: legacyEnv},
	} {
		res, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
			Event:          GuardEventSessionStart,
			Format:         HookFormatAntigravity,
			ConversationID: "sub-nonlead",
			HomeDir:        home,
			Env:            tc.env,
		})
		if err != nil {
			t.Fatalf("BuildCompactReminder(%s, sub-nonlead): %v", tc.name, err)
		}
		if res.CompactionLedger != nil {
			t.Fatalf("%s: expected nil CompactionLedger for non-lead Antigravity SessionStart, got %+v", tc.name, res.CompactionLedger)
		}
		rec, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
		if !ok || rec.ConversationID != "coord-lead" {
			t.Fatalf("%s: expected CoordinatorLedgerRecord.ConversationID == coord-lead, got ok=%t rec=%+v", tc.name, ok, rec)
		}
	}

	// Preserve Lead send_message delivery -> AdhocMessages + followup-* for sub-nonlead.
	persistAllowedSubagentMessage(repo, cfg, GuardInput{
		ToolName:       "send_message",
		ConversationID: "coord-lead",
		ToolInput: map[string]any{
			"Recipient": "sub-nonlead",
			"Message":   "LEAD_FOLLOWUP_DIRECTIVE_I83_R3_K1",
		},
	}, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     leadEnv,
		Now:     func() time.Time { return now.Add(5 * time.Second) },
	}, HookFormatAntigravity, false)

	recAfterMsg, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || len(recAfterMsg.AdhocMessages) != 1 || !strings.Contains(recAfterMsg.AdhocMessages[0], "LEAD_FOLLOWUP_DIRECTIVE_I83_R3_K1") {
		t.Fatalf("expected AdhocMessages to record Lead send_message, got ok=%t msgs=%v", ok, recAfterMsg.AdhocMessages)
	}
	fuRec, _, _, hasFU := loadSubagentFollowupByConvID(storeDir, "sub-nonlead")
	if !hasFU || len(fuRec.Entries) != 1 || !strings.Contains(fuRec.Entries[0].MessageExcerpt, "LEAD_FOLLOWUP_DIRECTIVE_I83_R3_K1") {
		t.Fatalf("expected followup-* recorded for sub-nonlead, got hasFU=%t entries=%+v", hasFU, fuRec.Entries)
	}

	// Once followup-* exists, BuildCompactReminder surfaces it without touching CoordinatorLedgerRecord.
	resWithFU, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "sub-nonlead",
		HomeDir:        home,
		Env:            leadEnv,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(sub-nonlead with followup): %v", err)
	}
	if resWithFU.CompactionLedger == nil || resWithFU.CompactionLedger.Role != CompactionRoleSubagent ||
		!strings.Contains(resWithFU.CompactionLedger.InlineAnchor, "LEAD_FOLLOWUP_DIRECTIVE_I83_R3_K1") {
		t.Fatalf("expected subagent followup summary in BuildCompactReminder, got %+v", resWithFU.CompactionLedger)
	}
	if strings.Contains(resWithFU.CompactionLedger.InlineAnchor, "COORD_LEAD_ISOLATED_GOAL_I83_R3_K1") {
		t.Fatalf("non-lead SessionStart leaked Coordinator goal: %q", resWithFU.CompactionLedger.InlineAnchor)
	}
	recAfterFU, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recAfterFU.ConversationID != "coord-lead" {
		t.Fatalf("expected CoordinatorLedgerRecord.ConversationID unchanged after subagent followup reminder, got ok=%t conv=%q", ok, recAfterFU.ConversationID)
	}

	// (b) CheckCompaction on compacted plain-user transcript classifies a fresh non-lead Antigravity caller (zero followup-*, zero subagent-*, zero prior cursor) as subagent.
	plainTranscript := filepath.Join(t.TempDir(), "sub-nonlead-2-plain.jsonl")
	writeJSONLLines(t, plainTranscript, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "plain user prompt without message envelope"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkSub, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: plainTranscript,
		ConversationID: "sub-nonlead-2",
		HomeDir:        home,
		Env:            leadEnv,
		Now:            func() time.Time { return now.Add(10 * time.Second) },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(sub-nonlead-2 plain): %v", err)
	}
	if chkSub.Role != CompactionRoleSubagent {
		t.Fatalf("expected CheckCompaction role=%s for fresh non-lead Antigravity caller, got %s", CompactionRoleSubagent, chkSub.Role)
	}
	if strings.Contains(chkSub.InjectedMarkdown, "COORD_LEAD_ISOLATED_GOAL_I83_R3_K1") {
		t.Fatalf("CheckCompaction leaked Coordinator ledger into non-lead subagent: %q", chkSub.InjectedMarkdown)
	}
	recAfterChk, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recAfterChk.ConversationID != "coord-lead" {
		t.Fatalf("expected CoordinatorLedgerRecord.ConversationID unchanged after CheckCompaction, got ok=%t conv=%q", ok, recAfterChk.ConversationID)
	}
	if cur, hasCur := loadCompactionCursor(storeDir, "sub-nonlead-2"); !hasCur || cur.CorrelatedRole != CompactionRoleSubagent {
		t.Fatalf("expected cursor CorrelatedRole=%s for sub-nonlead-2, got hasCur=%t cur=%+v", CompactionRoleSubagent, hasCur, cur)
	}

	// (c) When MALDREK_LEAD_CONVERSATION_ID and STEWARDKIT_LEAD_CONVERSATION_ID are unset,
	// Antigravity SessionStart renders the Coordinator inline anchor without overwriting ConversationID,
	// and CheckCompaction (compaction / PreInvocation) hands off cleanly to solo-coord.
	unsetEnv := cloneEnv(nil)
	resSolo, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "solo-coord",
		HomeDir:        home,
		Env:            unsetEnv,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(solo-coord unset env): %v", err)
	}
	if resSolo.CompactionLedger == nil || resSolo.CompactionLedger.Role != CompactionRoleCoordinator {
		t.Fatalf("expected Coordinator CompactionLedger when lead env unset, got %+v", resSolo.CompactionLedger)
	}
	recSoloBefore, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recSoloBefore.ConversationID != "coord-lead" {
		t.Fatalf("expected unset-env Antigravity SessionStart to preserve coord-lead, got ok=%t conv=%q", ok, recSoloBefore.ConversationID)
	}

	soloTranscript := filepath.Join(t.TempDir(), "solo-coord-plain.jsonl")
	writeJSONLLines(t, soloTranscript, []map[string]any{
		{"step_index": 0, "source": "USER", "type": "USER_INPUT", "content": "solo coordinator resume"},
		{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"},
	})
	chkSolo, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		TranscriptPath: soloTranscript,
		ConversationID: "solo-coord",
		HomeDir:        home,
		Env:            unsetEnv,
		Now:            func() time.Time { return now.Add(20 * time.Second) },
	})
	if err != nil {
		t.Fatalf("CheckCompaction(solo-coord unset env): %v", err)
	}
	if chkSolo.Role != CompactionRoleCoordinator {
		t.Fatalf("expected CheckCompaction role=%s when lead env unset, got %s", CompactionRoleCoordinator, chkSolo.Role)
	}
	invZero := 0
	if _, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		ConversationID: "solo-coord",
		InvocationNum:  &invZero,
		LastUserInput:  "solo coordinator handoff",
		HomeDir:        home,
		Env:            unsetEnv,
		Now:            func() time.Time { return now.Add(25 * time.Second) },
	}); err != nil {
		t.Fatalf("CheckCompaction(PreInvocation solo-coord unset env): %v", err)
	}
	recSoloAfter, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recSoloAfter.ConversationID != "solo-coord" {
		t.Fatalf("expected PreInvocation handoff to solo-coord when lead env unset, got ok=%t conv=%q", ok, recSoloAfter.ConversationID)
	}
}

func TestAntigravityUnsetEnvSessionStartPreservesConversationID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	branch := "feat/i83-r4-k1-unset-sessionstart"
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.RequireSpecialistSkills = false
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	branchKey := compactionBranchKey(branch, "coord-seed")

	// Seed Coordinator ledger with EMPTY ConversationID.
	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:    CompactionRoleCoordinator,
		Goal:    "EMPTY_CONV_PRESERVED_I83_R4_K1",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask(empty conv): %v", err)
	}
	recEmpty, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recEmpty.ConversationID != "" {
		t.Fatalf("expected empty initial ConversationID, got ok=%t conv=%q", ok, recEmpty.ConversationID)
	}

	// Unset-env Antigravity SessionStart must preserve empty ConversationID while still rendering inline.
	unsetEnv := make(map[string]string, len(env))
	for k, v := range env {
		unsetEnv[k] = v
	}
	resEmpty, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "sub-unset-empty",
		HomeDir:        home,
		Env:            unsetEnv,
	})
	if err != nil {
		t.Fatalf("BuildCompactReminder(sub-unset-empty): %v", err)
	}
	if resEmpty.CompactionLedger == nil || resEmpty.CompactionLedger.Role != CompactionRoleCoordinator {
		t.Fatalf("expected Coordinator inline anchor on unset-env SessionStart, got %+v", resEmpty.CompactionLedger)
	}
	recStillEmpty, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recStillEmpty.ConversationID != "" {
		t.Fatalf("expected unset-env SessionStart to keep ConversationID empty, got ok=%t conv=%q", ok, recStillEmpty.ConversationID)
	}

	// PreCompact non-Antigravity SessionID seeds empty ConversationID.
	if _, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:     GuardEventPreCompact,
		Format:    HookFormatClaude,
		SessionID: "coord-seeded-precompact",
		HomeDir:   home,
		Env:       unsetEnv,
	}); err != nil {
		t.Fatalf("BuildCompactReminder(PreCompact): %v", err)
	}
	recSeeded, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recSeeded.ConversationID != "coord-seeded-precompact" {
		t.Fatalf("expected PreCompact to seed ConversationID, got ok=%t conv=%q", ok, recSeeded.ConversationID)
	}

	// Unset-env Antigravity SessionStart must preserve already-populated ConversationID.
	if _, err := BuildCompactReminder(ctx, repo, CompactReminderOptions{
		Event:          GuardEventSessionStart,
		Format:         HookFormatAntigravity,
		ConversationID: "sub-unset-populated",
		HomeDir:        home,
		Env:            unsetEnv,
	}); err != nil {
		t.Fatalf("BuildCompactReminder(sub-unset-populated): %v", err)
	}
	recPop, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recPop.ConversationID != "coord-seeded-precompact" {
		t.Fatalf("expected unset-env SessionStart to preserve populated ConversationID, got ok=%t conv=%q", ok, recPop.ConversationID)
	}

	// PreInvocation invocationNum=0 refreshes ConversationID.
	invZero := 0
	if _, err := CheckCompaction(ctx, repo, nil, CompactionCheckOptions{
		Format:         HookFormatAntigravity,
		ConversationID: "coord-preinv",
		InvocationNum:  &invZero,
		LastUserInput:  "resume coordinator",
		HomeDir:        home,
		Env:            unsetEnv,
		Now:            func() time.Time { return now.Add(time.Minute) },
	}); err != nil {
		t.Fatalf("CheckCompaction(PreInvocation): %v", err)
	}
	recPreInv, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recPreInv.ConversationID != "coord-preinv" {
		t.Fatalf("expected PreInvocation to refresh ConversationID, got ok=%t conv=%q", ok, recPreInv.ConversationID)
	}

	// Verified invoke_subagent refreshes ConversationID.
	persistAllowedSubagentLedgers(repo, cfg, GuardInput{
		ToolName:       "invoke_subagent",
		ConversationID: "coord-spawn",
		ToolInput:      map[string]any{"Prompt": "run check"},
	}, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     unsetEnv,
		Now:     func() time.Time { return now.Add(2 * time.Minute) },
	}, HookFormatAntigravity, []persistedSubagentUnit{{prompt: "run check", domain: "testing"}}, false)
	recSpawn, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || recSpawn.ConversationID != "coord-spawn" {
		t.Fatalf("expected verified invoke_subagent to refresh ConversationID, got ok=%t conv=%q", ok, recSpawn.ConversationID)
	}
}

func TestPersistAllowedSubagentLedgersUnverifiedCallerKeepsEmptyConversationID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	branch := "feat/i83-r4-k1-unverified-spawn"
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 15, 5, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	branchKey := compactionBranchKey(branch, "")

	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:    CompactionRoleCoordinator,
		Goal:    "UNVERIFIED_SPAWN_EMPTY_CONV",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask: %v", err)
	}
	// Mark sub-cursor as known subagent.
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: "sub-cursor",
		CorrelatedRole: CompactionRoleSubagent,
		UpdatedAt:      now.UTC().Format(time.RFC3339Nano),
	}, now); err != nil {
		t.Fatalf("saveCompactionCursor(sub-cursor): %v", err)
	}

	leadEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		leadEnv[k] = v
	}
	leadEnv["MALDREK_LEAD_CONVERSATION_ID"] = "coord-lead-only"

	cases := []struct {
		name   string
		convID string
		agent  string
		env    map[string]string
		prompt string
	}{
		{name: "non-empty agentType", convID: "sub-agent-type", agent: "research", env: env, prompt: "PROMPT_AGENT_TYPE_CASE"},
		{name: "subagent cursor", convID: "sub-cursor", agent: "", env: env, prompt: "PROMPT_SUB_CURSOR_CASE"},
		{name: "non-lead antigravity", convID: "sub-nonlead-ag", agent: "", env: leadEnv, prompt: "PROMPT_NONLEAD_AG_CASE"},
	}
	for i, tc := range cases {
		persistAllowedSubagentLedgers(repo, cfg, GuardInput{
			ToolName:       "invoke_subagent",
			ConversationID: tc.convID,
			AgentType:      tc.agent,
		}, GuardOptions{
			Event:   GuardEventPreToolUse,
			Format:  HookFormatAntigravity,
			Config:  cfg,
			HomeDir: home,
			Env:     tc.env,
			Now:     func() time.Time { return now.Add(time.Duration(i+1) * time.Second) },
		}, HookFormatAntigravity, []persistedSubagentUnit{{prompt: tc.prompt, domain: "backend"}}, false)

		rec, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
		if !ok || rec.ConversationID != "" {
			t.Fatalf("%s: expected empty ConversationID preserved, got ok=%t conv=%q", tc.name, ok, rec.ConversationID)
		}
		if len(rec.ObservedLanes) != i+1 {
			t.Fatalf("%s: expected ObservedLanes len=%d, got %d (%v)", tc.name, i+1, len(rec.ObservedLanes), rec.ObservedLanes)
		}
		if _, _, matched := matchSubagentLedgerByPrompt(storeDir, transcriptInitialPrompt{prompt: tc.prompt}); !matched {
			t.Fatalf("%s: expected subagent ledger persisted for prompt %q", tc.name, tc.prompt)
		}
	}
}

func TestPersistAllowedSubagentMessageSkipsCoordinatorRecipientCursor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	branch := "feat/i83-r4-k1-recipient-cursor"
	repo, home, env := initTestGitRepo(t, minimalProjectTOML)
	runTestGit(t, repo, "checkout", "-b", branch)
	now := time.Date(2026, 12, 29, 15, 10, 0, 0, time.UTC)

	cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env}
	storeDir, err := resolveCompactionStoreDir(repo, resolveOpts)
	if err != nil {
		t.Fatalf("resolveCompactionStoreDir: %v", err)
	}
	branchKey := compactionBranchKey(branch, "")

	if _, err := PersistCompactionTask(ctx, repo, PersistTaskOptions{
		Role:    CompactionRoleCoordinator,
		Goal:    "RECIPIENT_CURSOR_SKIP_TEST",
		HomeDir: home,
		Config:  cfg,
		Env:     env,
		Now:     func() time.Time { return now },
	}); err != nil {
		t.Fatalf("PersistCompactionTask: %v", err)
	}
	if err := saveCompactionCursor(storeDir, CompactionCursor{
		ConversationID: "coord-recipient",
		CorrelatedRole: CompactionRoleCoordinator,
		UpdatedAt:      now.UTC().Format(time.RFC3339Nano),
	}, now); err != nil {
		t.Fatalf("saveCompactionCursor(coord-recipient): %v", err)
	}

	// Sender has no subagent cursor and empty coordRec.ConversationID, but recipient cursor is Coordinator.
	persistAllowedSubagentMessage(repo, cfg, GuardInput{
		ToolName:       "send_message",
		ConversationID: "unknown-sender-reply",
		ToolInput: map[string]any{
			"Recipient": "coord-recipient",
			"Message":   "SUBAGENT_REPLY_SHOULD_SKIP",
		},
	}, GuardOptions{
		Event:   GuardEventPreToolUse,
		Format:  HookFormatAntigravity,
		Config:  cfg,
		HomeDir: home,
		Env:     env,
		Now:     func() time.Time { return now.Add(time.Second) },
	}, HookFormatAntigravity, false)

	rec, _, _, ok := loadCoordinatorLedger(storeDir, branchKey)
	if !ok || len(rec.AdhocMessages) != 0 {
		t.Fatalf("expected zero AdhocMessages appended when recipient cursor is Coordinator, got ok=%t msgs=%v", ok, rec.AdhocMessages)
	}
	fuJSON, _ := subagentFollowupPaths(storeDir, "coord-recipient")
	if _, statErr := os.Stat(fuJSON); !os.IsNotExist(statErr) {
		t.Fatalf("expected no followup JSON written for Coordinator recipient %s, statErr=%v", fuJSON, statErr)
	}
}

func TestCoordinatorInlineAnchorFullBudgetNoStarvation(t *testing.T) {
	t.Parallel()

	directives := make([]string, 0, MaxCompactionUserDirectives)
	for i := 0; i < MaxCompactionUserDirectives; i++ {
		prefix := fmt.Sprintf("[2026-12-29T15:%02d:00Z] DIR-%02d ", i, i)
		directives = append(directives, prefix+strings.Repeat("D", MaxCompactionUserDirectiveBytes-len(prefix)))
	}
	adhoc := make([]string, 0, MaxCompactionAdhocMessages)
	for i := 0; i < MaxCompactionAdhocMessages; i++ {
		prefix := fmt.Sprintf("[2026-12-29T15:%02d:00Z] -> recipient=sub-%02d: ADHOC-%02d ", i, i, i)
		adhoc = append(adhoc, prefix+strings.Repeat("A", MaxCompactionAdhocMessageBytes-len(prefix)))
	}
	lanes := make([]string, 0, MaxCompactionObservedLanes)
	for i := 0; i < MaxCompactionObservedLanes; i++ {
		lanes = append(lanes, fmt.Sprintf("[2026-12-29T15:%02d:00Z] domain=lane-%02d model=Gemini Helium (Medium) effort=medium", i, i))
	}

	rec := CoordinatorLedgerRecord{
		Goal:           "Full Budget Anti-Starvation",
		Phase:          "S4",
		Round:          5,
		UserDirectives: directives,
		Milestones:     []string{"MILESTONE_SURVIVES_FULL_BUDGET"},
		AdhocMessages:  adhoc,
		ObservedLanes:  lanes,
	}

	anchor := renderCoordinatorInlineAnchor(rec, "/tmp/compaction/full-budget.md")
	if len(anchor) > MaxCompactionInlineCoordinatorBytes {
		t.Fatalf("anchor len=%d exceeds MaxCompactionInlineCoordinatorBytes (%d)", len(anchor), MaxCompactionInlineCoordinatorBytes)
	}
	for _, inv := range []string{
		"Exhaustive Within Scope",
		"Exact `tier_map` Primary Models",
		"Full Passes & Distinct Triage",
		"Hard Ban #1 & #4",
		"Real-Scenario & Whole-Class Sweep",
	} {
		if !strings.Contains(anchor, inv) {
			t.Fatalf("anchor missing standing invariant %q:\n%s", inv, anchor)
		}
	}

	idxDir := strings.Index(anchor, "- **User Directives:**")
	idxMile := strings.Index(anchor, "- **Milestones:**")
	idxAdhoc := strings.Index(anchor, "- **Ad-Hoc Subagent Messages:**")
	idxSpawns := strings.Index(anchor, "- **Recent Observed Worker Spawns:**")
	if idxDir < 0 || idxMile < 0 || idxAdhoc < 0 || idxSpawns < 0 || !(idxDir < idxMile && idxMile < idxAdhoc && idxAdhoc < idxSpawns) {
		t.Fatalf("expected Directives < Milestones < Ad-Hoc < Spawns, got dir=%d mile=%d adhoc=%d spawns=%d:\n%s",
			idxDir, idxMile, idxAdhoc, idxSpawns, anchor)
	}
	if !strings.Contains(anchor, "MILESTONE_SURVIVES_FULL_BUDGET") {
		t.Fatalf("Milestones starved in full-budget anchor:\n%s", anchor)
	}
	for i := 0; i < MaxCompactionUserDirectives; i++ {
		tok := fmt.Sprintf("DIR-%02d ", i)
		if i < MaxCompactionUserDirectives-maxCoordinatorInlineUserDirectives {
			if strings.Contains(anchor, tok) {
				t.Fatalf("expected older directive %q omitted inline:\n%s", tok, anchor)
			}
		} else if !strings.Contains(anchor, tok) {
			t.Fatalf("expected newest directive %q retained inline:\n%s", tok, anchor)
		}
	}
	for i := 0; i < MaxCompactionAdhocMessages; i++ {
		tok := fmt.Sprintf("ADHOC-%02d ", i)
		if i < MaxCompactionAdhocMessages-maxCoordinatorInlineAdhocMessages {
			if strings.Contains(anchor, tok) {
				t.Fatalf("expected older ad-hoc message %q omitted inline:\n%s", tok, anchor)
			}
		} else if !strings.Contains(anchor, tok) {
			t.Fatalf("expected newest ad-hoc message %q retained inline:\n%s", tok, anchor)
		}
	}
	if !strings.Contains(anchor, fmt.Sprintf("domain=lane-%02d", MaxCompactionObservedLanes-1)) {
		t.Fatalf("expected newest spawn lane-%02d present inline:\n%s", MaxCompactionObservedLanes-1, anchor)
	}
	if !strings.Contains(anchor, "truncated; read ledger path for full details") {
		t.Fatalf("expected truncation pointer in full-budget anchor:\n%s", anchor)
	}

	fullMD := formatCoordinatorLedgerMarkdown(rec)
	for i := 0; i < MaxCompactionUserDirectives; i++ {
		if !strings.Contains(fullMD, fmt.Sprintf("DIR-%02d ", i)) {
			t.Fatalf("expected full markdown to retain directive DIR-%02d", i)
		}
	}
	for i := 0; i < MaxCompactionAdhocMessages; i++ {
		if !strings.Contains(fullMD, fmt.Sprintf("ADHOC-%02d ", i)) {
			t.Fatalf("expected full markdown to retain ad-hoc message ADHOC-%02d", i)
		}
	}
	for i := 0; i < MaxCompactionObservedLanes; i++ {
		if !strings.Contains(fullMD, fmt.Sprintf("domain=lane-%02d", i)) {
			t.Fatalf("expected full markdown to retain spawn lane-%02d", i)
		}
	}
}
