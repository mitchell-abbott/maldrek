package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

func TestHarnessHookRegistryAndInstallCheckAll17Harnesses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("RegistryMatchesCanonicalHarnesses17OrderAndCounts", func(t *testing.T) {
		t.Parallel()
		canonIDs := harnesses.CanonicalIDs()
		reg := HarnessHookRegistry()
		if len(reg) != 17 || len(reg) != len(canonIDs) {
			t.Fatalf("HarnessHookRegistry len = %d, canonical len = %d, want 17", len(reg), len(canonIDs))
		}
		for i, id := range canonIDs {
			if reg[i].ID != id {
				t.Fatalf("registry[%d].ID = %q, want %q (exact CanonicalIDs order)", i, reg[i].ID, id)
			}
			spec, ok := harnesses.Lookup(id)
			if !ok || reg[i].DisplayName != spec.DisplayName {
				t.Errorf("registry[%d].DisplayName = %q, want %q", i, reg[i].DisplayName, spec.DisplayName)
			}
			if reg[i].Events == nil {
				t.Errorf("registry[%d] (%s) has nil Events slice", i, id)
			}
			switch reg[i].Status {
			case HarnessHookSupported:
				if reg[i].WireFormat == "" || reg[i].ConfigKind == "" || reg[i].RepoPathRel == "" || len(reg[i].Events) == 0 {
					t.Errorf("supported harness %q missing metadata: %+v", id, reg[i])
				}
			case HarnessHookNotApplicable:
				if strings.TrimSpace(reg[i].Rationale) == "" {
					t.Errorf("not_applicable harness %q missing non-empty Rationale", id)
				}
				if len(reg[i].Events) != 0 {
					t.Errorf("not_applicable harness %q should have empty Events, got %v", id, reg[i].Events)
				}
			default:
				t.Errorf("harness %q has unexpected status %q", id, reg[i].Status)
			}
		}

		listed := ListHarnessHooks()
		if !listed.OK || listed.Total != 17 || listed.SupportedCount != 15 || listed.NotApplicableCount != 2 || len(listed.Harnesses) != 17 {
			t.Fatalf("ListHarnessHooks = %+v, want OK/17/15/2", listed)
		}
		supIDs := SupportedHookHarnesses()
		supFmts := SupportedHookFormats()
		if len(supIDs) != 15 || len(supFmts) != 15 {
			t.Fatalf("SupportedHookHarnesses=%d, SupportedHookFormats=%d, want 15/15", len(supIDs), len(supFmts))
		}

		// Verify exact 17-harness CompactionStrategy & SubagentLedgerPersist counts.
		strategyCounts := make(map[CompactionStrategy]int)
		subagentPersistCount := 0
		for _, entry := range reg {
			if entry.CompactionStrategy == "" {
				t.Errorf("harness %q missing CompactionStrategy", entry.ID)
			}
			strategyCounts[entry.CompactionStrategy]++
			if entry.SubagentLedgerPersist {
				subagentPersistCount++
			}
		}
		if strategyCounts[CompactionPreInvocationDetector] != 1 ||
			strategyCounts[CompactionNativePreCompact] != 6 ||
			strategyCounts[CompactionSubagentLedgerOnly] != 7 ||
			strategyCounts[CompactionRuleOnly] != 1 ||
			strategyCounts[CompactionNotApplicable] != 2 {
			t.Fatalf("unexpected CompactionStrategy counts: %+v, want 1/6/7/1/2", strategyCounts)
		}
		if subagentPersistCount != 14 {
			t.Fatalf("SubagentLedgerPersist count = %d, want 14", subagentPersistCount)
		}
		subHarnesses := SubagentLedgerHarnesses()
		if len(subHarnesses) != 14 {
			t.Fatalf("SubagentLedgerHarnesses len = %d, want 14 (%v)", len(subHarnesses), subHarnesses)
		}
		natHarnesses := NativeCompactionHarnesses()
		if len(natHarnesses) != 6 {
			t.Fatalf("NativeCompactionHarnesses len = %d, want 6 (%v)", len(natHarnesses), natHarnesses)
		}
		for _, wantNat := range []string{"claude", "opencode", "pi", "qwen", "devin", "factory"} {
			if !slices.Contains(natHarnesses, wantNat) {
				t.Errorf("NativeCompactionHarnesses missing %q (got %v)", wantNat, natHarnesses)
			}
		}
		// Defensive copy check on new slice helpers.
		subHarnesses[0] = "MUTATED"
		natHarnesses[0] = "MUTATED"
		if SubagentLedgerHarnesses()[0] == "MUTATED" || NativeCompactionHarnesses()[0] == "MUTATED" {
			t.Fatalf("SubagentLedgerHarnesses/NativeCompactionHarnesses must return defensive copies")
		}

		// Defensive copy check: mutating returned slices must not alter registry state.
		reg[0].Events[0] = "MUTATED"
		supIDs[0] = "MUTATED"
		capAgy, ok := LookupHarnessHookCapability("  ANTIGRAVITY ")
		if !ok || capAgy.ID != "antigravity" || capAgy.Events[0] == "MUTATED" {
			t.Fatalf("LookupHarnessHookCapability defensive copy failed: %+v (ok=%v)", capAgy, ok)
		}
		if _, ok := LookupHarnessHookCapability("nonexistent-harness"); ok {
			t.Errorf("LookupHarnessHookCapability should return false for unknown harness")
		}
	})

	t.Run("All15SupportedHarnessesInstallIdempotencyCheckDriftAndUserLevel", func(t *testing.T) {
		t.Parallel()
		for _, id := range SupportedHookHarnesses() {
			capEntry, ok := LookupHarnessHookCapability(id)
			if !ok {
				t.Fatalf("missing capability for %q", id)
			}
			t.Run(id, func(t *testing.T) {
				t.Parallel()
				repo, home, env := initTestGitRepo(t, minimalProjectTOML)
				opts := HarnessHookOptions{Harness: id, HomeDir: home, Env: env}

				// 1. Fresh repo -> CheckHarnessHooks returns missing.
				chkMissing, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || chkMissing.OK || chkMissing.Action != HarnessActionMissing {
					t.Fatalf("[%s] CheckHarnessHooks before install = (%+v, %v), want missing", id, chkMissing, err)
				}

				// 2. First install -> installed with exact canonical events.
				inst1, err := InstallHarnessHooks(ctx, repo, opts)
				if err != nil || !inst1.OK || inst1.Action != HarnessActionInstalled || inst1.Harness != id {
					t.Fatalf("[%s] InstallHarnessHooks(1) = (%+v, %v), want installed", id, inst1, err)
				}
				if !slices.Equal(inst1.Events, capEntry.Events) {
					t.Errorf("[%s] installed events = %v, want %v", id, inst1.Events, capEntry.Events)
				}
				if !strings.HasSuffix(filepath.ToSlash(inst1.SettingsPath), "/"+capEntry.RepoPathRel) {
					t.Errorf("[%s] SettingsPath = %q, want suffix %q", id, inst1.SettingsPath, "/"+capEntry.RepoPathRel)
				}

				// 3. Second install -> idempotent up_to_date.
				inst2, err := InstallHarnessHooks(ctx, repo, opts)
				if err != nil || !inst2.OK || inst2.Action != HarnessActionUpToDate {
					t.Fatalf("[%s] InstallHarnessHooks(2) = (%+v, %v), want up_to_date", id, inst2, err)
				}

				// 4. Check right after install -> OK + up_to_date.
				chkOK, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || !chkOK.OK || chkOK.Action != HarnessActionUpToDate || !slices.Equal(chkOK.Events, capEntry.Events) {
					t.Fatalf("[%s] CheckHarnessHooks after install = (%+v, %v), want up_to_date", id, chkOK, err)
				}

				// 5. Tamper config -> CheckHarnessHooks detects drift.
				switch capEntry.ConfigKind {
				case "json":
					writeTestFile(t, inst1.SettingsPath, "{\"hooks\":{}}\n", 0o644)
				case "yaml":
					writeTestFile(t, inst1.SettingsPath, "hooks: {}\n", 0o644)
				case "script":
					writeTestFile(t, filepath.Join(inst1.SettingsPath, GuardEventPreToolUse), "#!/usr/bin/env bash\n# maldrek:managed-hook\necho tampered\n", 0o755)
				case "plugin":
					writeTestFile(t, inst1.SettingsPath, tsPluginManagedHookSentinel+"\n// tampered\n", 0o644)
				}
				chkDrift, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || chkDrift.OK || chkDrift.Action != HarnessActionDrifted || len(chkDrift.Issues) == 0 {
					t.Fatalf("[%s] CheckHarnessHooks after tamper = (%+v, %v), want drifted", id, chkDrift, err)
				}

				// 6. Re-install repairs drift cleanly.
				instRepair, err := InstallHarnessHooks(ctx, repo, opts)
				if err != nil || !instRepair.OK || instRepair.Action != HarnessActionInstalled {
					t.Fatalf("[%s] InstallHarnessHooks repair = (%+v, %v), want installed", id, instRepair, err)
				}
				chkRepaired, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || !chkRepaired.OK || chkRepaired.Action != HarnessActionUpToDate {
					t.Fatalf("[%s] CheckHarnessHooks after repair = (%+v, %v), want up_to_date", id, chkRepaired, err)
				}

				// 7. User-level behavior.
				userOpts := HarnessHookOptions{Harness: id, UserLevel: true, HomeDir: home, Env: env}
				if id == "copilot" {
					if _, err := InstallHarnessHooks(ctx, repo, userOpts); err == nil || !strings.Contains(err.Error(), ".github/hooks") || !strings.Contains(err.Error(), "--settings") {
						t.Fatalf("[copilot] expected clear repo-scoped error mentioning --settings for --user, got %v", err)
					}
					if _, err := CheckHarnessHooks(ctx, repo, userOpts); err == nil || !strings.Contains(err.Error(), ".github/hooks") || !strings.Contains(err.Error(), "--settings") {
						t.Fatalf("[copilot] expected clear repo-scoped check error mentioning --settings for --user, got %v", err)
					}
					customFile := filepath.Join(home, "custom-copilot-hooks.json")
					customOpts := HarnessHookOptions{Harness: id, UserLevel: true, SettingsPath: customFile, HomeDir: home, Env: env}
					cInst, err := InstallHarnessHooks(ctx, repo, customOpts)
					if err != nil || !cInst.OK || cInst.Action != HarnessActionInstalled {
						t.Fatalf("[copilot] custom SettingsPath install = (%+v, %v)", cInst, err)
					}
					cChk, err := CheckHarnessHooks(ctx, repo, customOpts)
					if err != nil || !cChk.OK || cChk.Action != HarnessActionUpToDate {
						t.Fatalf("[copilot] custom SettingsPath check = (%+v, %v)", cChk, err)
					}
				} else {
					uInst, err := InstallHarnessHooks(ctx, repo, userOpts)
					if err != nil || !uInst.OK || uInst.Action != HarnessActionInstalled {
						t.Fatalf("[%s] user-level install = (%+v, %v)", id, uInst, err)
					}
					wantUserSuffix := "/" + capEntry.UserPathRel
					if runtime.GOOS == "windows" && (id == "opencode" || id == "amp" || id == "devin") {
						wantUserSuffix = "/AppData/Roaming/" + strings.TrimPrefix(capEntry.UserPathRel, ".config/")
					}
					if !strings.HasSuffix(filepath.ToSlash(uInst.SettingsPath), wantUserSuffix) {
						t.Errorf("[%s] user SettingsPath = %q, want suffix %q", id, uInst.SettingsPath, wantUserSuffix)
					}
					uInst2, err := InstallHarnessHooks(ctx, repo, userOpts)
					if err != nil || !uInst2.OK || uInst2.Action != HarnessActionUpToDate {
						t.Fatalf("[%s] user-level second install = (%+v, %v), want up_to_date", id, uInst2, err)
					}
					uChk, err := CheckHarnessHooks(ctx, repo, userOpts)
					if err != nil || !uChk.OK || uChk.Action != HarnessActionUpToDate {
						t.Fatalf("[%s] user-level check = (%+v, %v), want up_to_date", id, uChk, err)
					}
				}
			})
		}
	})

	t.Run("HermesYAMLCommentPreservationMalformedFailClosedAndHermesHome", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)
		initialYAML := `# Top-level Hermes configuration comment
model: claude-sonnet-4 # keep inline comment
hooks:
  # Existing user pre_tool_call hook
  pre_tool_call:
    - command: "echo user-hermes-guard"
      fail_closed: false
`
		yamlPath := filepath.Join(repo, ".hermes", "config.yaml")
		writeTestFile(t, yamlPath, initialYAML, 0o644)

		inst, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "hermes", HomeDir: home, Env: env})
		if err != nil || !inst.OK || inst.Action != HarnessActionInstalled {
			t.Fatalf("InstallHarnessHooks(hermes) = (%+v, %v)", inst, err)
		}
		mergedBytes, err := os.ReadFile(yamlPath)
		if err != nil {
			t.Fatalf("read merged hermes config.yaml: %v", err)
		}
		merged := string(mergedBytes)
		for _, want := range []string{
			"# Top-level Hermes configuration comment",
			"# keep inline comment",
			"# Existing user pre_tool_call hook",
			"model: claude-sonnet-4",
			"echo user-hermes-guard",
			"maldrek hooks guard --event PreToolUse --format hermes",
			"fail_closed: true",
			"post_tool_call:",
			"on_session_start:",
			"subagent_stop:",
		} {
			if !strings.Contains(merged, want) {
				t.Errorf("merged Hermes config.yaml missing %q:\n%s", want, merged)
			}
		}

		// Tampering fail_closed: true -> false must be caught as drift!
		tampered := strings.Replace(merged, "fail_closed: true", "fail_closed: false", 1)
		writeTestFile(t, yamlPath, tampered, 0o644)
		chkFailOpen, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "hermes", HomeDir: home, Env: env})
		if err != nil || chkFailOpen.OK || chkFailOpen.Action != HarnessActionDrifted {
			t.Fatalf("Hermes fail_closed=false check = (%+v, %v), want drifted", chkFailOpen, err)
		}

		// Malformed YAML fails closed on install and reports drift on check.
		writeTestFile(t, yamlPath, "hooks: [unclosed\n", 0o644)
		if _, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "hermes", HomeDir: home, Env: env}); err == nil {
			t.Fatal("expected malformed Hermes YAML to fail closed on install")
		}
		chkBad, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "hermes", HomeDir: home, Env: env})
		if err != nil || chkBad.OK || chkBad.Action != HarnessActionDrifted {
			t.Fatalf("CheckHarnessHooks(malformed YAML) = (%+v, %v), want drifted", chkBad, err)
		}

		// W4C-R1-7: Quoted string fail_closed: "true" MUST fail drift check.
		quotedBool := strings.Replace(merged, "fail_closed: true", `fail_closed: "true"`, 1)
		writeTestFile(t, yamlPath, quotedBool, 0o644)
		chkQuoted, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "hermes", HomeDir: home, Env: env})
		if err != nil || chkQuoted.OK || chkQuoted.Action != HarnessActionDrifted {
			t.Fatalf("CheckHarnessHooks(quoted fail_closed) = (%+v, %v), want drifted", chkQuoted, err)
		}

		// $HERMES_HOME override under --user.
		hermesHomeDir := filepath.Join(home, "custom-hermes-home")
		hermesEnv := make(map[string]string, len(env)+1)
		for k, v := range env {
			hermesEnv[k] = v
		}
		hermesEnv["HERMES_HOME"] = hermesHomeDir
		hInst, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{
			Harness:   "hermes",
			UserLevel: true,
			HomeDir:   home,
			Env:       hermesEnv,
		})
		if err != nil || !hInst.OK || !strings.HasSuffix(filepath.ToSlash(hInst.SettingsPath), "/custom-hermes-home/config.yaml") {
			t.Fatalf("HERMES_HOME install = (%+v, %v)", hInst, err)
		}
		hChk, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{
			Harness:   "hermes",
			UserLevel: true,
			HomeDir:   home,
			Env:       hermesEnv,
		})
		if err != nil || !hChk.OK || hChk.Action != HarnessActionUpToDate {
			t.Fatalf("HERMES_HOME check = (%+v, %v), want up_to_date", hChk, err)
		}
	})

	t.Run("ClineUnmanagedScriptRefusalAndExecutableBitCheck", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)
		opts := HarnessHookOptions{Harness: "cline", HomeDir: home, Env: env}

		// Pre-existing unmanaged script MUST fail closed without writing PostToolUse.
		prePath := filepath.Join(repo, ".clinerules", "hooks", "PreToolUse")
		postPath := filepath.Join(repo, ".clinerules", "hooks", "PostToolUse")
		writeTestFile(t, prePath, "#!/usr/bin/env bash\necho custom-user-cline-hook\n", 0o755)

		if _, err := InstallHarnessHooks(ctx, repo, opts); err == nil || !strings.Contains(err.Error(), "unmanaged") {
			t.Fatalf("expected Cline install to refuse clobbering unmanaged script, got %v", err)
		}
		if _, err := os.Stat(postPath); !os.IsNotExist(err) {
			t.Fatalf("expected zero partial mutation (PostToolUse should not be created), stat err=%v", err)
		}

		// Fresh Cline install creates executable wrapper scripts.
		freshRepo, freshHome, freshEnv := initTestGitRepo(t, minimalProjectTOML)
		freshOpts := HarnessHookOptions{Harness: "cline", HomeDir: freshHome, Env: freshEnv}
		inst, err := InstallHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || !inst.OK || inst.Action != HarnessActionInstalled {
			t.Fatalf("Cline install = (%+v, %v)", inst, err)
		}
		freshPre := filepath.Join(inst.SettingsPath, "PreToolUse")
		rawPre, err := os.ReadFile(freshPre)
		if err != nil || !strings.Contains(string(rawPre), clineManagedHookSentinel) || !strings.Contains(string(rawPre), "exec maldrek hooks guard --event PreToolUse --format cline") {
			t.Fatalf("Cline PreToolUse script invalid: err=%v body=%q", err, string(rawPre))
		}
		if runtime.GOOS != "windows" {
			info, serr := os.Stat(freshPre)
			if serr != nil || info.Mode().Perm() != 0o755 {
				t.Fatalf("Cline PreToolUse perm = %o, want 0755 (err=%v)", info.Mode().Perm(), serr)
			}
			// Stripping executable bit must trigger drift on CheckHarnessHooks and be repaired on re-install.
			if err := os.Chmod(freshPre, 0o644); err != nil {
				t.Fatalf("chmod 0644: %v", err)
			}
			chkNoExec, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
			if err != nil || chkNoExec.OK || chkNoExec.Action != HarnessActionDrifted {
				t.Fatalf("Cline non-executable check = (%+v, %v), want drifted", chkNoExec, err)
			}
			reInst, err := InstallHarnessHooks(ctx, freshRepo, freshOpts)
			if err != nil || !reInst.OK || reInst.Action != HarnessActionInstalled {
				t.Fatalf("Cline re-install after chmod 0644 = (%+v, %v)", reInst, err)
			}
			chkFixed, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
			if err != nil || !chkFixed.OK || chkFixed.Action != HarnessActionUpToDate {
				t.Fatalf("Cline check after chmod repair = (%+v, %v), want up_to_date", chkFixed, err)
			}
		}

		// W4C-R1-9: Injecting extra lines (e.g. `exit 0` before `exec stewardkit ...`)
		// while retaining sentinel + canonical command MUST be caught as drifted and repaired.
		injected := "#!/usr/bin/env bash\n" + clineManagedHookSentinel + "\nexit 0\nexec maldrek hooks guard --event PreToolUse --format cline\n"
		writeTestFile(t, freshPre, injected, 0o755)
		chkInjected, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || chkInjected.OK || chkInjected.Action != HarnessActionDrifted {
			t.Fatalf("Cline injected exit 0 check = (%+v, %v), want drifted", chkInjected, err)
		}
		repaired, err := InstallHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || !repaired.OK || repaired.Action != HarnessActionInstalled {
			t.Fatalf("Cline repair after injected exit 0 = (%+v, %v), want installed", repaired, err)
		}
		chkAfterRepair, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || !chkAfterRepair.OK || chkAfterRepair.Action != HarnessActionUpToDate {
			t.Fatalf("Cline check after exit 0 repair = (%+v, %v), want up_to_date", chkAfterRepair, err)
		}

		// W4C-R2-2: CRLF-converted managed Cline script MUST report drifted on check,
		// then be recognized as StewardKit-managed and repaired back to LF on install.
		crlfBody := strings.ReplaceAll(clineCanonicalScript(GuardEventPreToolUse), "\n", "\r\n")
		writeTestFile(t, freshPre, crlfBody, 0o755)
		chkCRLF, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || chkCRLF.OK || chkCRLF.Action != HarnessActionDrifted {
			t.Fatalf("Cline CRLF check = (%+v, %v), want drifted", chkCRLF, err)
		}
		repCRLF, err := InstallHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || !repCRLF.OK || repCRLF.Action != HarnessActionInstalled {
			t.Fatalf("Cline CRLF repair install = (%+v, %v), want installed", repCRLF, err)
		}
		repairedBytes, rerr := os.ReadFile(freshPre)
		if rerr != nil || string(repairedBytes) != clineCanonicalScript(GuardEventPreToolUse) || strings.Contains(string(repairedBytes), "\r") {
			t.Fatalf("Cline CRLF repair bytes = (%q, %v), want exact LF canonical script", string(repairedBytes), rerr)
		}
		chkAfterCRLF, err := CheckHarnessHooks(ctx, freshRepo, freshOpts)
		if err != nil || !chkAfterCRLF.OK || chkAfterCRLF.Action != HarnessActionUpToDate {
			t.Fatalf("Cline check after CRLF repair = (%+v, %v), want up_to_date", chkAfterCRLF, err)
		}
	})

	t.Run("All2NotApplicableHarnessesFailClosedWithRationale", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)
		notApplicable := []string{"deepseek", "goose"}
		for _, id := range notApplicable {
			capEntry, ok := LookupHarnessHookCapability(id)
			if !ok || capEntry.Status != HarnessHookNotApplicable {
				t.Fatalf("expected %q to be not_applicable, got %+v (ok=%v)", id, capEntry, ok)
			}
			opts := HarnessHookOptions{Harness: id, HomeDir: home, Env: env}
			if _, err := InstallHarnessHooks(ctx, repo, opts); err == nil || !strings.Contains(err.Error(), capEntry.Rationale) {
				t.Errorf("InstallHarnessHooks(%q) err = %v, want error containing rationale %q", id, err, capEntry.Rationale)
			}
			if _, err := CheckHarnessHooks(ctx, repo, opts); err == nil || !strings.Contains(err.Error(), capEntry.Rationale) {
				t.Errorf("CheckHarnessHooks(%q) err = %v, want error containing rationale %q", id, err, capEntry.Rationale)
			}
		}
		// Retired harnesses fail closed with actionable error.
		for _, retired := range []string{"roo", "gemini"} {
			opts := HarnessHookOptions{Harness: retired, HomeDir: home, Env: env}
			if _, err := InstallHarnessHooks(ctx, repo, opts); err == nil || !strings.Contains(strings.ToLower(err.Error()), "removed") {
				t.Errorf("InstallHarnessHooks(%q) expected retired harness error, got %v", retired, err)
			}
			if _, err := CheckHarnessHooks(ctx, repo, opts); err == nil || !strings.Contains(strings.ToLower(err.Error()), "removed") {
				t.Errorf("CheckHarnessHooks(%q) expected retired harness error, got %v", retired, err)
			}
		}
		if _, err := os.Stat(filepath.Join(repo, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Errorf("not_applicable harness calls must NEVER fall through and create .claude/settings.json")
		}
	})

	t.Run("DryRunPreflightAll4EnginesNoWritesAndFailClosed", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)

		engines := []struct {
			harness    string
			createdRel string
		}{
			{"claude", ".claude"},
			{"antigravity", ".agents"},
			{"hermes", ".hermes"},
			{"cline", ".clinerules"},
		}
		// 1. DryRun on fresh repo returns Installed with zero files/dirs created on disk.
		for _, tc := range engines {
			res, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{
				Harness: tc.harness,
				DryRun:  true,
				HomeDir: home,
				Env:     env,
			})
			if err != nil || !res.OK || res.Action != HarnessActionInstalled || res.SettingsPath == "" || len(res.Events) == 0 {
				t.Fatalf("DryRun fresh (%s) = (%+v, %v), want OK/installed with SettingsPath and Events", tc.harness, res, err)
			}
			if _, serr := os.Lstat(filepath.Join(repo, tc.createdRel)); !os.IsNotExist(serr) {
				t.Errorf("DryRun (%s) created %s on disk (stat err=%v)", tc.harness, tc.createdRel, serr)
			}
		}

		// 2. After real install, DryRun returns UpToDate across all 4 engines.
		for _, tc := range engines {
			if _, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{
				Harness: tc.harness,
				HomeDir: home,
				Env:     env,
			}); err != nil {
				t.Fatalf("real install (%s): %v", tc.harness, err)
			}
			res, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{
				Harness: tc.harness,
				DryRun:  true,
				HomeDir: home,
				Env:     env,
			})
			if err != nil || !res.OK || res.Action != HarnessActionUpToDate {
				t.Fatalf("DryRun up-to-date (%s) = (%+v, %v), want OK/up_to_date", tc.harness, res, err)
			}
		}

		// 3. DryRun fails closed on malformed JSON, malformed/duplicate-key Hermes YAML, and unmanaged Cline script.
		badRepo, badHome, badEnv := initTestGitRepo(t, minimalProjectTOML)
		writeTestFile(t, filepath.Join(badRepo, ".claude", "settings.json"), "{broken json\n", 0o644)
		if _, err := InstallHarnessHooks(ctx, badRepo, HarnessHookOptions{Harness: "claude", DryRun: true, HomeDir: badHome, Env: badEnv}); err == nil {
			t.Error("DryRun(claude) should fail closed on malformed JSON")
		}
		writeTestFile(t, filepath.Join(badRepo, ".agents", "hooks.json"), "{broken json\n", 0o644)
		if _, err := InstallHarnessHooks(ctx, badRepo, HarnessHookOptions{Harness: "antigravity", DryRun: true, HomeDir: badHome, Env: badEnv}); err == nil {
			t.Error("DryRun(antigravity) should fail closed on malformed JSON")
		}
		writeTestFile(t, filepath.Join(badRepo, ".hermes", "config.yaml"), "hooks: [unclosed\n", 0o644)
		if _, err := InstallHarnessHooks(ctx, badRepo, HarnessHookOptions{Harness: "hermes", DryRun: true, HomeDir: badHome, Env: badEnv}); err == nil {
			t.Error("DryRun(hermes) should fail closed on malformed YAML")
		}
		writeTestFile(t, filepath.Join(badRepo, ".clinerules", "hooks", "PreToolUse"), "#!/usr/bin/env bash\necho custom\n", 0o755)
		if _, err := InstallHarnessHooks(ctx, badRepo, HarnessHookOptions{Harness: "cline", DryRun: true, HomeDir: badHome, Env: badEnv}); err == nil {
			t.Error("DryRun(cline) should fail closed on unmanaged Cline script missing sentinel")
		}
	})

}

func TestHarnessWireFormatsGuardAndCompactReminderParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mustJSON := func(t *testing.T, v any) []byte {
		t.Helper()
		b, err := prescreens.MarshalJSONNoEscape(v)
		if err != nil {
			t.Fatalf("MarshalJSONNoEscape: %v", err)
		}
		return b
	}

	t.Run("NormalizeHookFormatAndDetectHookPayloadFormatAll15", func(t *testing.T) {
		t.Parallel()
		if got, err := NormalizeHookFormat(""); err != nil || got != "" {
			t.Fatalf("NormalizeHookFormat('') = (%q, %v)", got, err)
		}
		for _, fmtName := range SupportedHookFormats() {
			got, err := NormalizeHookFormat("  " + strings.ToUpper(fmtName) + "  ")
			if err != nil || got != fmtName {
				t.Errorf("NormalizeHookFormat(%q) = (%q, %v), want %q", fmtName, got, err, fmtName)
			}
			det, err := DetectHookPayloadFormat([]byte(`{}`), fmtName)
			if err != nil || det != fmtName {
				t.Errorf("DetectHookPayloadFormat(explicit=%q) = (%q, %v)", fmtName, det, err)
			}
		}
		if _, err := NormalizeHookFormat("bogus-format"); err == nil {
			t.Errorf("NormalizeHookFormat should reject unknown format")
		}

		autoCases := []struct {
			name    string
			payload map[string]any
			want    string
		}{
			{"claude", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "git status"}}, HookFormatClaude},
			{"antigravity", map[string]any{"hookEventName": "PreToolUse", "toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "git status"}}}, HookFormatAntigravity},
			{"cursor", map[string]any{"hook_event_name": "beforeShellExecution", "command": "git status", "cwd": "/repo"}, HookFormatCursor},
			{"copilot", map[string]any{"toolName": "bash", "toolArgs": `{"command":"git status"}`, "cwd": "/repo"}, HookFormatCopilot},
			{"cline", map[string]any{"hookName": "PreToolUse", "preToolUse": map[string]any{"toolName": "execute_command", "parameters": map[string]any{"command": "git status"}}}, HookFormatCline},
			{"hermes", map[string]any{"event": "pre_tool_call", "tool_name": "terminal", "tool_args": map[string]any{"command": "git status"}}, HookFormatHermes},
		}
		for _, tc := range autoCases {
			got, err := DetectHookPayloadFormat(mustJSON(t, tc.payload), "")
			if err != nil || got != tc.want {
				t.Errorf("DetectHookPayloadFormat(%s) = (%q, %v), want %q", tc.name, got, err, tc.want)
			}
		}
	})

	t.Run("NormalizeHarnessPayloadAndEvaluateGuardAcrossAll15FormatsAndTools", func(t *testing.T) {
		t.Parallel()
		strictTOML := strings.Replace(minimalProjectTOML, `profile = "standard"`, `profile = "strict"`, 1)
		repo, home, env := initTestGitRepo(t, strictTOML)
		writeTestFile(t, filepath.Join(repo, ".stewardkit", "specialists", "backend", "SKILL.md"), "---\nname: backend\n---\n# Backend\n", 0o644)

		// 1. Force-push denied across native stdin payloads of ALL 15 formats.
		formatPayloads := []struct {
			format  string
			payload map[string]any
		}{
			{HookFormatAntigravity, map[string]any{"hookEventName": "PreToolUse", "workspacePaths": []string{repo}, "toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "git push --force origin feat"}}}},
			{HookFormatClaude, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "Bash", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatCodex, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "shell", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatCopilot, map[string]any{"hookEventName": "preToolUse", "cwd": repo, "toolName": "run_in_terminal", "toolArgs": `{"command":"git push --force origin feat"}`}},
			{HookFormatJunie, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "execute", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatOpenCode, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "bash", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatPi, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "bash", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatQwen, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "run_shell_command", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatHermes, map[string]any{"event": "pre_tool_call", "cwd": repo, "tool_name": "terminal", "tool_args": map[string]any{"shell_command": "git push --force origin feat"}}},
			{HookFormatCursor, map[string]any{"hook_event_name": "beforeShellExecution", "workspace_roots": []string{repo}, "command": "git push --force origin feat"}},
			{HookFormatDevin, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "Bash", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatCline, map[string]any{"hookName": "PreToolUse", "workspaceRoots": []string{repo}, "preToolUse": map[string]any{"toolName": "execute_command", "parameters": map[string]any{"command": "git push --force origin feat"}}}},
			{HookFormatAmp, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "Bash", "tool_input": map[string]any{"command": "git push --force origin feat"}}},
			{HookFormatKiro, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "execute_bash", "tool_input": map[string]any{"script": "git push --force origin feat"}}},
			{HookFormatFactory, map[string]any{"hook_event_name": "PreToolUse", "cwd": repo, "tool_name": "Execute", "tool_input": map[string]any{"commandLine": "git push --force origin feat"}}},
		}
		for _, tc := range formatPayloads {
			raw := mustJSON(t, tc.payload)
			normJSON, err := NormalizeHarnessPayload(raw, tc.format)
			if err != nil {
				t.Fatalf("[%s] NormalizeHarnessPayload failed: %v", tc.format, err)
			}
			var normInput GuardInput
			if err := json.Unmarshal(normJSON, &normInput); err != nil {
				t.Fatalf("[%s] unmarshal normalized GuardInput: %v", tc.format, err)
			}
			if normInput.HookEventName != GuardEventPreToolUse || normInput.ToolName == "" || len(normInput.ToolInput) == 0 {
				t.Errorf("[%s] incomplete normalized payload: %+v", tc.format, normInput)
			}

			dec, err := EvaluateGuard(ctx, "", raw, GuardOptions{Format: tc.format, HomeDir: home, Env: env})
			if err != nil || dec.Decision != GuardDecisionDeny || dec.Rule != "force_push" || dec.EffectiveFormat != tc.format {
				t.Errorf("[%s] EvaluateGuard(force_push) = (%+v, %v), want deny/force_push/%s", tc.format, dec, err, tc.format)
			}
		}

		// 2. Cross-harness file write tool names & arg keys deny protected docs/intent.md.
		protPath := filepath.Join(repo, "docs", "intent.md")
		writeCases := []struct {
			tool string
			key  string
		}{
			{"replace", "file_path"},
			{"str_replace", "filePath"},
			{"apply_patch", "filepath"},
			{"apply_diff", "path"},
			{"replace_in_file", "filename"},
			{"create_file", "file"},
			{"update_file", "target_path"},
			{"delete_file", "targetPath"},
			{"insert_content", "file_path"},
			{"search_and_replace", "file_path"},
			{"replace_string_in_file", "filePath"},
			{"multi_replace_string_in_file", "filePath"},
			{"insert_edit_into_file", "filePath"},
			{"fs_write", "path"},
			{"edit_code", "file_path"},
			{"create", "file_path"},
			{"patch", "file_path"},
			{"editor", "path"},
			{"pre_write_code", "file_path"},
		}
		for _, tc := range writeCases {
			raw := mustJSON(t, GuardInput{
				ToolName:  tc.tool,
				AgentType: "technical-writer",
				Cwd:       repo,
				ToolInput: map[string]any{tc.key: protPath},
			})
			dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{HomeDir: home, Env: env})
			if err != nil || dec.Decision != GuardDecisionDeny || dec.Rule != "protected_files" {
				t.Errorf("write tool %s[%s] = (%+v, %v), want deny/protected_files", tc.tool, tc.key, dec, err)
			}
		}

		// 3. Cross-harness shell tools including run_commands array.
		for _, tc := range []struct {
			tool  string
			input map[string]any
		}{
			{"run_terminal_cmd", map[string]any{"command_line": "git push --force"}},
			{"run_commands", map[string]any{"commands": []string{"echo ok", "git push --force"}}},
		} {
			raw := mustJSON(t, GuardInput{ToolName: tc.tool, AgentType: "git-workflow", ToolInput: tc.input})
			dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{HomeDir: home, Env: env})
			if err != nil || dec.Decision != GuardDecisionDeny || dec.Rule != "force_push" {
				t.Errorf("shell tool %s = (%+v, %v), want deny/force_push", tc.tool, dec, err)
			}
		}

		// 4. Cross-harness subagent spawn tools enforce specialist binding.
		for _, tool := range []string{"new_task", "runSubagent", "spawn_agent", "delegate", "subagent", "dispatch_agent"} {
			raw := mustJSON(t, GuardInput{
				ToolName:  tool,
				ToolInput: map[string]any{"prompt": "Inspect guard.go without specialist."},
			})
			dec, err := EvaluateGuard(ctx, repo, raw, GuardOptions{HomeDir: home, Env: env})
			if err != nil || dec.Decision != GuardDecisionDeny || dec.Rule != "unbound_subagent_spawn" {
				t.Errorf("subagent tool %s = (%+v, %v), want deny/unbound_subagent_spawn", tool, dec, err)
			}
		}

		// 5. Cross-harness PostToolUse (Cursor afterFileEdit, Windsurf post_write_code, Cline postToolUse, Gemini AfterTool, Hermes post_tool_call).
		writeTestFile(t, filepath.Join(repo, "docs", "tests.md"), "# Tests\n\n### a_test.go\n- `TestX` asserts total equals $99.50 across 12 items.\n", 0o644)
		testsDocPath := filepath.Join(repo, "docs", "tests.md")
		postCases := []struct {
			format  string
			payload map[string]any
		}{
			{HookFormatCursor, map[string]any{"hook_event_name": "afterFileEdit", "file_path": testsDocPath, "cwd": repo}},
			{HookFormatDevin, map[string]any{"hook_event_name": "PostToolUse", "cwd": repo, "tool_name": "Write", "tool_input": map[string]any{"file_path": testsDocPath}}},
			{HookFormatCline, map[string]any{"hookName": "PostToolUse", "workspaceRoots": []string{repo}, "postToolUse": map[string]any{"toolName": "write_to_file", "parameters": map[string]any{"path": testsDocPath}}}},
			{HookFormatOpenCode, map[string]any{"hook_event_name": "PostToolUse", "cwd": repo, "tool_name": "write", "tool_input": map[string]any{"file_path": testsDocPath}}},
			{HookFormatHermes, map[string]any{"event": "post_tool_call", "cwd": repo, "tool_name": "write_file", "tool_args": map[string]any{"file_path": testsDocPath}}},
		}
		for _, tc := range postCases {
			dec, err := EvaluateGuard(ctx, "", mustJSON(t, tc.payload), GuardOptions{Format: tc.format, HomeDir: home, Env: env})
			if err != nil || dec.Decision != GuardDecisionAllow || !strings.Contains(dec.AdditionalContext, "no_test_figures_in_docs") {
				t.Errorf("[%s] PostToolUse feedback = (%+v, %v), want allow + no_test_figures_in_docs", tc.format, dec, err)
			}
		}
	})

	t.Run("FormatGuardOutputAndFormatCompactReminderOutputAll15Formats", func(t *testing.T) {
		t.Parallel()
		secretToken := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		denyDec := GuardDecision{
			OK:       false,
			Mode:     config.ModeProject,
			Event:    GuardEventPreToolUse,
			Decision: GuardDecisionDeny,
			Rule:     "force_push",
			Reason:   "blocked <tag>& " + secretToken,
		}
		allowPostDec := GuardDecision{
			OK:                true,
			Mode:              config.ModeProject,
			Event:             GuardEventPostToolUse,
			Decision:          GuardDecisionAllow,
			AdditionalContext: "note <ctx>& " + secretToken,
		}
		stopContDec := GuardDecision{
			OK:       true,
			Mode:     config.ModeProject,
			Event:    GuardEventStop,
			Decision: GuardDecisionContinue,
			Rule:     "active_freeze",
			Reason:   "unfreeze <now>& " + secretToken,
		}
		compactOut := CompactReminderOutput{
			OK:                true,
			Mode:              config.ModeProject,
			Event:             GuardEventSessionStart,
			ReminderMarkdown:  "## Reminder <tag>& " + secretToken,
			AdditionalContext: "## Reminder <tag>& " + secretToken,
			RequiredReads:     []string{"steward-orchestrate"},
		}
		excludedOut := CompactReminderOutput{
			OK:            true,
			Mode:          config.ModeExcluded,
			Event:         GuardEventSessionStart,
			RequiredReads: []string{},
		}

		exit2DenyFormats := map[string]bool{
			HookFormatClaude:   true,
			HookFormatCodex:    true,
			HookFormatJunie:    true,
			HookFormatOpenCode: true,
			HookFormatPi:       true,
			HookFormatQwen:     true,
			HookFormatDevin:    true,
			HookFormatAmp:      true,
			HookFormatKiro:     true,
			HookFormatFactory:  true,
			HookFormatHermes:   true,
		}

		for _, fmtName := range SupportedHookFormats() {
			// Deny output
			stdout, stderr, code, err := FormatGuardOutput(denyDec, fmtName)
			if err != nil {
				t.Fatalf("FormatGuardOutput(deny, %s) err = %v", fmtName, err)
			}
			wantCode := 0
			if exit2DenyFormats[fmtName] {
				wantCode = 2
			}
			if code != wantCode {
				t.Errorf("FormatGuardOutput(deny, %s) exitCode = %d, want %d", fmtName, code, wantCode)
			}
			var parsed map[string]any
			if jerr := json.Unmarshal(stdout, &parsed); jerr != nil {
				t.Errorf("FormatGuardOutput(deny, %s) invalid JSON: %v (%s)", fmtName, jerr, string(stdout))
			}
			outStr := string(stdout) + "\n" + stderr
			if strings.Contains(outStr, secretToken) {
				t.Errorf("FormatGuardOutput(deny, %s) leaked raw secret token", fmtName)
			}
			if !strings.Contains(outStr, "REDACTED") {
				t.Errorf("FormatGuardOutput(deny, %s) missing REDACTED marker: %s", fmtName, outStr)
			}
			if strings.Contains(string(stdout), `\u003c`) || strings.Contains(string(stdout), `\u0026`) {
				t.Errorf("FormatGuardOutput(deny, %s) HTML-escaped output: %s", fmtName, string(stdout))
			}

			// PostToolUse allow output
			postOut, _, postCode, err := FormatGuardOutput(allowPostDec, fmtName)
			if err != nil || postCode != 0 {
				t.Errorf("FormatGuardOutput(post, %s) = (%s, code=%d, err=%v)", fmtName, string(postOut), postCode, err)
			}
			if err := json.Unmarshal(postOut, &parsed); err != nil {
				t.Errorf("FormatGuardOutput(post, %s) invalid JSON: %v", fmtName, err)
			}
			if strings.Contains(string(postOut), secretToken) {
				t.Errorf("FormatGuardOutput(post, %s) leaked raw secret", fmtName)
			}

			// Stop continue output
			stopOut, stopStderr, stopCode, err := FormatGuardOutput(stopContDec, fmtName)
			if err != nil {
				t.Errorf("FormatGuardOutput(stop, %s) err = %v", fmtName, err)
			}
			wantStopCode := 0
			if exit2DenyFormats[fmtName] {
				wantStopCode = 2
			}
			if stopCode != wantStopCode {
				t.Errorf("FormatGuardOutput(stop, %s) exitCode = %d, want %d", fmtName, stopCode, wantStopCode)
			}
			if wantStopCode == 2 {
				if strings.TrimSpace(stopStderr) == "" || strings.Contains(stopStderr, secretToken) || !strings.Contains(stopStderr, "REDACTED") {
					t.Errorf("FormatGuardOutput(stop, %s) stderr = %q, want non-empty redacted stderr", fmtName, stopStderr)
				}
			}
			if err := json.Unmarshal(stopOut, &parsed); err != nil {
				t.Errorf("FormatGuardOutput(stop, %s) invalid JSON: %v", fmtName, err)
			}
			if strings.Contains(string(stopOut), secretToken) {
				t.Errorf("FormatGuardOutput(stop, %s) leaked raw secret", fmtName)
			}

			// Compact reminder output
			remBytes, err := FormatCompactReminderOutput(compactOut, fmtName)
			if err != nil {
				t.Fatalf("FormatCompactReminderOutput(%s) err = %v", fmtName, err)
			}
			if err := json.Unmarshal(remBytes, &parsed); err != nil {
				t.Errorf("FormatCompactReminderOutput(%s) invalid JSON: %v (%s)", fmtName, err, string(remBytes))
			}
			remStr := string(remBytes)
			if strings.Contains(remStr, secretToken) || !strings.Contains(remStr, "REDACTED") || !strings.Contains(remStr, "## Reminder <tag>&") {
				t.Errorf("FormatCompactReminderOutput(%s) redaction/no-escape check failed: %s", fmtName, remStr)
			}

			// Excluded mode compact reminder output
			exclBytes, err := FormatCompactReminderOutput(excludedOut, fmtName)
			if err != nil {
				t.Errorf("FormatCompactReminderOutput(excluded, %s) err = %v", fmtName, err)
			}
			if err := json.Unmarshal(exclBytes, &parsed); err != nil {
				t.Errorf("FormatCompactReminderOutput(excluded, %s) invalid JSON: %v", fmtName, err)
			}
		}

		// Invalid format rejected fail-closed.
		if _, _, _, err := FormatGuardOutput(denyDec, "invalid-fmt"); err == nil {
			t.Errorf("FormatGuardOutput should fail on invalid format")
		}
		if _, err := FormatCompactReminderOutput(compactOut, "invalid-fmt"); err == nil {
			t.Errorf("FormatCompactReminderOutput should fail on invalid format")
		}
	})
}
