# Tests

Every Go unit, integration, and contract test in `maldrek` paired with the application behavior it protects, organized by `### <relative/path>` heading in exact source order.

## Running and Maintaining the Suite

- **Run the test suite:** Execute `go test -race ./...` on macOS/Linux (and `go test ./...` on Windows, or with `-race` where CGO is enabled).
- **Verify test/doc parity:** Update this file in the same change whenever a test is added, renamed, or removed, and verify parity with `maldrek check-tests` (or `go run ./cmd/maldrek check-tests`). Every discovered test function must appear under its matching `### <relative/path>` section as a `- \`TestName\`: ...` bullet with no missing, extra, misplaced, or duplicate entries.
- **No concrete test figures in prose:** When `bar.no_test_figures_in_docs` is enabled, keep concrete numeric counts, durations, byte sizes, percentages, dates, exit codes, and numeric assertions inside test code rather than Markdown prose. Verify compliance with `maldrek check-bar`.

## Test Inventory

### embed_test.go

- `TestKitAssetsEmbedded`: Verifies that the embedded kit filesystem contains every required rule file, plugin manifest, marketplace manifest, bundled skill definition, and the bundled logo asset (`assets/logo.svg`) with non-empty content, valid non-empty JSON objects for manifests, and SVG safety assertions.
- `TestBundledKitAssetsAndOdysseusContract`: Verifies that extracted embedded kit assets pass `doctor.ValidateKitManifests` (including source-checkout marketplace and Odysseus heading rules), maintain exact parity between bundled `skills/*/SKILL.md` directories and `installer.ManagedSkillNames`, and ensure embedded `rules/AGENTS.md` stays within Antigravity's rule byte cap while listing every Hard Ban and managed skill.
- `TestNoMachineSpecificPathsInKitAssets`: Verifies that no embedded kit asset under `maldrek.KitAssets` contains hardcoded developer workstation path prefixes (`/Users/`, `C:\Users\`, or `/home/`).

### internal/checkbar/checkbar_test.go

- `TestCheckBarProtectedFilesCommittedStagedRenameAndAllowOverride`: Verifies that the `protected_files` gate detects committed, staged, working-tree, and renamed modifications to protected paths, and honors the `--allow-protected` override.
- `TestCheckBarProtectedFilesUntrackedDirsMergeBaseIgnorecaseAndAdvisories`: Verifies protected-file detection for untracked files, directory entries, merge-base resolution, case-insensitive git matching, and advisory reporting.
- `TestCheckBarNoTestFiguresInDocsCatchesLeaksAndAvoidsFalsePositives`: Verifies that the `no_test_figures_in_docs` scanner flags leaked concrete figures (counts, sizes, percentages, durations, currency, dates, and assertion numbers) while avoiding false positives on safe technical terms and inline code.
- `TestCheckBarRealCasesOnlyAllowsISODatesInTestsDoc`: Verifies that enabling `bar.real_cases_only` permits ISO dates referencing verified real cases in `docs.tests` while continuing to flag other concrete test figures.
- `TestCheckBarGlobalModeExcludedModeAndDisabledGates`: Verifies `check-bar` behavior across Global Mode, Excluded Mode, and explicitly disabled gate toggles.
- `TestCheckBarPrescreensAndUntrackedAdversarial`: Verifies folded static pre-screens (`secret_scan`, `python_compat`, `perf_prescreen`) and bounded handling of adversarial or oversized untracked files.
- `TestCheckBarLinearPerformanceAndAdversarialInputs`: Verifies linear-time scanning without backtracking or stalls on pathological prose, diff, and assertion inputs.
- `TestCheckBarReportJSONNonNullEmptySlices`: Verifies that JSON serialization of `CheckBarReport` always emits empty JSON arrays rather than `null` for every slice field.
- `TestCheckBarCaseInsensitiveMonorepoSubpath`: Verifies case-insensitive subpath scoping for monorepo subdirectories across protected-file and pre-screen checks.
- `TestCheckBarFigureViolationsBounded`: Verifies that figure violation collection stops at its configured upper bound so pathological inputs cannot exhaust memory.
- `TestCheckBarSharedGitContextEdgeCases`: Verifies shared git context handling across unborn HEADs, detached HEADs, missing base refs, and empty diff states.
- `TestCheckBarSafeTechAndAssertionScannerParity`: Verifies structural safe technical token stripping and linear-time figure scanning across all safe technical token classes.
- `TestCheckProtectedFilesGate`: Verifies standalone `protected_files`, `specialist_generated_at`, `repo_specialists_fresh`, and `intent_propagation` gate helper subtests across clean, failing, and override-approved inputs.
- `TestCheckNoTestFiguresGate`: Verifies the standalone `no_test_figures_in_docs` gate helper across clean, violating, absent, and disabled configurations.
- `TestRunCheckBar_DanglingAndCyclicHomeDir`: Verifies that `RunCheckBar` fails closed when the resolved home directory or user-config path traverses dangling or cyclic symlinks.
- `TestCheckBarGitErrDetailRedactsSecretsAndURLUserinfo`: Verifies that git error details surfaced by `check-bar` redact embedded secrets and remote URL credentials.
- `TestCheckBarDedupPrescreenAdvisoryAndConfig`: Verifies that `dedup_prescreen` emits an advisory warning without failing `check-bar`, skips cleanly when `simplify.dedup_prescreen` is disabled, and is omitted when `--no-prescreens` is active.
- `TestCheckIntentPropagationTeamDirectoryMode`: Verifies `intent_propagation` in team directory-mode layouts (`docs.intent` and `docs.how_it_works` configured as directories), confirming descendant edits trigger propagation checks, companion directory updates satisfy propagation without self-satisfaction when `docs.how_it_works` encloses `docs.intent`, and symlinked target directories are rejected inside `os.Root`.
- `TestCheckBarReportJSONNoEscapeAndRedaction`: Verifies that `CheckBarReport` and nested violation JSON marshaling disables HTML escaping, guarantees non-nil empty arrays, and unconditionally redacts embedded secrets across report fields without mutating the caller struct.
- `TestCheckBarWave4AGates`: Verifies `check-bar` enforcement of `git_hygiene` and `--staged` index-only scoping, `global_zero_footprint` detection in Global Mode (including intent-to-add entries), `unconfirmed_intent` advisory warnings, diff-added non-exempt Markdown scanning in `no_test_figures_in_docs`, and `real_cases_only` provenance checks.
- `TestCheckBarBlockedNewGlobs`: Verifies `blocked_new_globs` enforcement across clean repos, negated allowlist entries, modified existing files, untracked files, intent-to-add entries (failing in full mode while passing in staged-only mode), staged-only versus full diffs, committed additions, working-tree deletions (including `CheckCommittedHead` enforcement preventing working-tree deletion from masking committed additions), `--allow-protected` downgrades, `CheckArchGuardrailBarGatesWithResolvedGit`, Global Mode skips, and Excluded Mode fail-closed errors.
- `TestRunFoldedBarGatesBatchAndRunCheckBarResolvedGit`: Verifies `RunFoldedBarGatesBatch` matches individual folded Bar gates across eager and lazy committed diffs, Project and Global Modes, empty `GitToplevel` and excluded-mode fail-closed behavior, `RunCheckBar` with `ResolvedGit` and `StagedOnly` scoping (ensuring committed protected or blocked paths do not trigger when only unrelated files are staged and `secret_scan` is skipped when requested), and `resolveGitCheckContext` skipping porcelain checks in staged-only mode.

### internal/checks/checks_test.go

- `TestHasFailures`: Verifies that `HasFailures` returns true only when at least one check result has `FAIL` status, returning false for nil, empty, `PASS`-only, and `PASS`/`WARN` slices.
- `TestCheckResultJSON`: Verifies lossless JSON marshaling and unmarshaling of `CheckResult` fields (`name`, `status`, `detail`).

### internal/cli/clean_test.go

- `TestCleanCommand_JSONTableScopesDryRunAndErrors`: Verifies `maldrek clean` dry-run JSON reporting without deleting stale receipts, human table output on live state cleanup, rejection of combined positional and `--repo` arguments, refusal of unsafe repository `--temp-path` targets, and removal of valid temp files under `os.TempDir()`.
- `TestCleanCommand_ExcludedAndGlobalModes`: Verifies `maldrek clean --dry-run --json` succeeds with mode-appropriate payloads in both Excluded Mode and Global Mode while leaving repository files untouched.
- `TestWorkflowAdvanceS10_DeliveryCleanupFlagsAndConfig`: Verifies `workflow advance --to S10 --event delivered` runs automatic post-delivery cleanup by default, skips cleanup with `disabled_by_flag` under `--no-clean`, skips with `disabled_by_config` when `hygiene.auto_clean_on_delivery` is disabled locally, and skips when a sweep freeze is active.
- `TestDoctorCommand_StateDiskUsageAndGitWorktrees`: Verifies `maldrek doctor` reports `git_worktrees` and advisory `state_disk_usage` warnings when stale prunable state exists, transitioning `state_disk_usage` back to `PASS` after `maldrek clean --state`.

### internal/cli/cli_test.go

- `TestVersionFlag`: Verifies that `--version` prints the formatted `maldrek` version string and exits cleanly.
- `TestCompletionSubcommands`: Verifies shell completion generation across all supported shells (`bash`, `zsh`, `fish`, `powershell`).
- `TestConfigCommandModesAndHooks`: Verifies `maldrek config` output, source provenance, and JSON serialization across Project, Global, and Excluded modes.
- `TestUserConfigSubcommands`: Verifies `user-config path`, `user-config show`, and `user-config init` subcommands in human and JSON output modes.
- `TestUserConfigInitRejectsEmptyFlags`: Verifies that `user-config init` fails closed when empty flag values are passed for constrained options.
- `TestCLITerminalSanitizationAndUTF8TableAlignment`: Verifies that CLI human output strips terminal escape sequences and aligns UTF-8 table columns cleanly.
- `TestDogfoodRepoConfigJSON`: Verifies that `maldrek config --json` succeeds against the repository's own `.maldrek.toml` and reports valid schema fields.
- `TestSyncBackfillConfigAndUserConfigBackfillCLI`: Verifies `user-config` missing-subcommand help, `user-config init` specialist defaults and `--tailor-missing`, `user-config backfill` dry-run, real, idempotent, missing-file, and dangling-home flows, `sync --backfill-config` composition with `--backfill-harnesses` and `--check` rejection, and `config` provenance output for `[maldrek.specialists]`.
- `TestCLISweepPrepSimplifyFlagsAndValidation`: Verifies `sweep-prep --simplify` fail-closed flag validation (rejecting `--scope` without `--simplify`, `--simplify` with `--pre-commit`, `--baseline` with `--scope`, `--scope` with `--prev-sha`, and parent-traversal `--scope` paths) and structured JSON output (`simplify_mode`, `simplify_scope`, `owner_checkin_required`, and `simplify_report`) across diff, scoped-paths, and baseline modes.
- `TestCLITwoPassANSIBiDiErrorRedaction`: Verifies CLI JSON and stderr error envelopes perform two-pass secret redaction around ANSI and BiDi terminal sanitization so split secrets cannot reassemble.
- `TestLegacyInvocationAutoHealAndInstallGlobalAndSyncCLI`: Verifies legacy `stewardkit` argv0 auto-heal invocation detection and end-to-end `install-global` and `sync` CLI migration flows.
- `TestCLIDoctorAndCompactReminderUpdateChecks`: Verifies `doctor` omits `update_available` when up-to-date or skipped and emits an advisory `WARN` when a newer stable release is detected without failing exit status, and verifies `hooks compact-reminder` surfaces cached update notices on `SessionStart`.

### internal/cli/config_matrix_contract_test.go

- `TestConfigMatrixStandardProfileAbsentTestsDocSkipsFiguresWarn`: Verifies that an absent `docs.tests` skips cleanly when parity is disabled, warns when parity is enabled, and still scans and fails when present.
- `TestConfigMatrixNitsArchiveAndSyncHonorExcludedAndGlobalModes`: Verifies that `nits archive` honors Excluded, Global chat, and Global external modes while enforcing symlink rejection and ancestor-directory containment.
- `TestConfigMatrixGlobalModeDoesNotLeakProjectExemptOrProtectedFiles`: Verifies that Global Mode clears project `bar.protected_files` and `bar.exempt_review_files` so third-party repo files are never hidden from `sweep-prep`, baseline, or `check-bar`.
- `TestConfigMatrixDeliveryFailsClosedExcludedCleanupAndRemoteBaseRefs`: Verifies remote-tracking, symbolic, and detached base-ref normalization in `sweep-prep`.
- `TestConfigMatrixProfilesBarAndAuditToggles`: Verifies workflow profiles (`light`, `standard`, `strict`) and all `bar.*` matrix axes including audit toggles, protected/exempt lists, parity, figure checking, and `real_cases_only`.
- `TestConfigMatrixDocsGitHygieneAndTestsAxes`: Verifies `docs.*`, `git.*`, `hygiene.*`, and `tests.*` configuration axes across custom, boundary, and disabled values.
- `TestConfigMatrixLocalAllowlistUserPrecedenceAndGlobalAuditToggles`: Verifies the `.maldrek.local.toml` allowlist, locked-key rejection, four-layer user-config precedence, Global-only audit toggles, and `projectless.*` settings.
- `TestConfigMatrixStage7ListAndPreCommitCommands`: Verifies `findings list`, `nits list`, and `sweep-prep --pre-commit` across workflow profiles (`light`, `standard`, `strict`), storage and repository modes (Project single-file, per-branch directory, disabled docs, Global chat, Global external, Excluded), `hygiene.max_followups_before_checkin` boundaries, and `bar.security_audit`/`bar.performance_audit` toggles.
- `TestConfigMatrixSpecialistsPrecedenceAndBackfillContract`: Verifies `[maldrek.specialists]` defaults across workflow profiles, Project Mode versus Global Mode versus Excluded Mode precedence, forced Global Mode storage defaults, `.maldrek.local.toml` lockout of shared-only `storage`/`repo_dir` (while allowlisted specialist keys remain locally/per-user overridable), and `maldrek config` source provenance.
- `TestStage4TailoredRoutingSweepPrepAndDoctorConfigMatrix`: Verifies tailored specialist routing, `sweep-prep` (standard and `--baseline` with `--cache-dir`), and `doctor` CLI contracts across `profile`, `orchestration_mode`, `specialists.tailor_missing`, and `specialists.storage` combinations, alongside Global Mode zero-footprint isolation forcing cache storage and ignoring repository specialist directories.
- `TestConfigMatrixSimplifyPrecedenceAndBackfillContract`: Verifies `[maldrek.simplify]` profile-aware defaults (including `auto_sweep` and `dedup_prescreen`) across workflow profiles (`light`, `standard`, `strict`), explicit `light`-profile overrides, `[maldrek.simplify]` inclusion in the 51-key `.maldrek.local.toml` and Project-Mode user-config fallback allowlist, Global Mode user-config inheritance, Excluded Mode resolution, and surgical idempotent `sync --backfill-config` and `user-config` initialization and backfill migrations across profiles.
- `TestConfigMatrixDedupPrescreenProfilesFlagsAndExcludedMode`: Verifies `dedup_prescreen` across workflow profiles (`light` skipped; `standard` and `strict` advisory warning without failing or escalating performance audits) in `check-bar` and `sweep-prep`, `--no-prescreens` omission, and fail-closed Excluded Mode behavior.
- `TestConfigMatrixSweepPrepSimplifyProfilesAndExcludedMode`: Verifies `sweep-prep --simplify` and automatic `simplify.auto_sweep` triggering (human summary and JSON `simplify_enabled`, `simplify_required`, and `simplify_triggers` fields across candidate-bearing and clean diffs) across workflow profiles (`light` disabling `auto_sweep` and skipping `triage` routing while retaining `refactoring`, `standard` and `strict` enabling `auto_sweep` and routing both), honoring `simplify.ignore_globs` and `bar.exempt_review_files` exclusions, setting `owner_checkin_required` by scope, and failing closed in Excluded Mode across diff, scoped, and baseline invocations.
- `TestConfigMatrixTeamDirModeContract`: Verifies that the `--team` directory-mode layout (`docs/decisions`, `docs/architecture`, `docs/tests`, disabled shared findings) operates consistently end-to-end across `check-bar`, `sweep-prep`, and `doctor`.
- `TestConfigMatrixFindingsHygieneClearedActiveAndPrePush`: Verifies `findings_hygiene` cleared-active enforcement and `pre-push` `findings_hygiene` behavior across workflow profiles (`light`, `standard`, `strict`), storage modes (Project single-file, per-branch directory, and Global external), and push policies (`on-delivery` versus `every-commit`).
- `TestConfigMatrixHygieneAllowAgentAllowOnce`: Verifies `hygiene.allow_agent_allow_once` inclusion in the 51-key local override allowlist, profile-aware defaults (`light` enabled, `standard` and `strict` disabled) via `maldrek config --json`, `.maldrek.local.toml` override resolution with `local` source attribution, and fail-closed rejection when placed in shared `.maldrek.toml`.
- `TestConfigSovereigntyStrictProfileRelaxationContract`: Verifies that starting from the strict profile, relaxing each workflow gate key, specialist enforcement key, agent allow-once toggle, skill binding requirement, architect handoff, model routing, coordinator routing, tier-map domain override, automatic simplification toggle, and bar audit mode cleanly relaxes or bypasses its live runtime gate across hooks, native Git hooks, workflow transitions, sweep preparation, stamping, verification, and spec persistence.
- `TestConfigMatrixBlockedNewGlobs`: Verifies config-matrix enforcement of shared-only `bar.blocked_new_globs` across operating modes, override layers, and rejection of local or user-config overrides.
- `TestConfigMatrixHygieneAutoCleanAndReceiptTTL`: Verifies `hygiene.auto_clean_on_delivery` and `hygiene.receipt_ttl_days` defaults across all profiles, `.maldrek.local.toml` overrides (including disabling receipt TTL expiry), fail-closed rejection of negative TTL values, and Project-Mode user-config fallback resolution.
- `TestConfigMatrixRealCasesOnlyFindings`: Verifies `bar.real_cases_only` findings provenance enforcement across Project Mode `workflow.findings_hygiene_mode` settings (`enforce`, `advisory`, and `off`), Global Mode (`chat` and `external`), and `excluded` mode.
- `TestConfigMatrixHygieneUpdateCheck`: Verifies `hygiene.update_check` and `hygiene.update_check_ttl_hours` defaults across all profiles, local overrides (including disabling live checks via zero TTL), fail-closed rejection of negative TTLs, and user-config fallback resolution across Project, Global, and Excluded modes.

### internal/cli/harness_parity_contract_test.go

- `TestUniversalHarnessParityContract`: Verifies universal canonical harness-registry parity across all harness-aware subsystems, hook capabilities, repository rule candidates, docs parity, and bans on unlinked ad-hoc harness lists or duplicated switches.

### internal/cli/hooks_cli_test.go

- `TestHooksGitInstallStatusRunAndUninstallCLI`: Verifies `maldrek hooks` Git-hook CLI workflows end-to-end across JSON and human output, covering initial missing status, subset installation, custom-hook no-clobber and `--force` overwrite, selective uninstall preserving custom hooks, `pre-commit` blocked-glob enforcement, `commit-msg` machine-path blocking, `pre-push` sweep-receipt enforcement under `on-delivery` versus `every-commit`, and Excluded Mode no-op versus fail-closed behavior.
- `TestHooksGuardCompactReminderHarnessAndAllowOnceCLI`: Verifies `maldrek hooks guard`, `allow-once`, `compact-reminder`, and `harness install`/`check` CLI subcommands alongside `sweep-prep --freeze`/`--unfreeze` and `sweep-verify --head`, confirming Lead-edit denial with structured Claude `hookSpecificOutput`, subagent allow behavior, single-use `allow-once` token consumption, active-freeze blocking across all sessions, `PostToolUse` figure warnings in `additionalContext`, and non-clobbering repo-level and user-level `.claude/settings.json` merging.
- `TestHooksConfigMatrixAndOrchestrationModeContract`: Verifies `maldrek hooks` contract parity across workflow profiles (`light`, `standard`, `strict`), orchestration modes (`subagents`, `auto` with and without `--assume-subagents`, `single-agent`), local `.maldrek.local.toml` `orchestration_mode` and `git.push_policy` overrides, zero-footprint Global Mode, and Excluded Mode fail-closed and silent semantics while confirming force-push denial remains active across every profile and orchestration mode.
- `TestCoordinatorLedgerAutoSyncedAcrossCLILifecycle`: Verifies that lifecycle commands (`workflow`, `spec save`, `sweep-prep --freeze`, `sweep-stamp`, and `hooks compact-reminder` with forwarded stdin user input) keep the external Coordinator ledger hydrated without writing on dry-run invocations and retain Standing Coordinator Invariants in the rendered Markdown ledger.

### internal/cli/language_parity_contract_test.go

- `TestUniversalLanguageParityContract`: Verifies exact registry ordering and live behavioral parity across every canonical language adapter and companion format family for test-path classification (`testparsers.MatchesTestPath` and `AdapterForTestPath`), onboarding language/companion registries (`detect`), performance specs and loop/test-skip surfaces (`perfspecs` and `skills.DetectPerformanceSurfaces`), deduplication source/partition classification and performance pre-screens (`prescreens`), simplification capability registries (`simplify.SimplifyLanguageRegistry` and `simplify.SimplifyCompanionRegistry`) with live behavioral fixtures across all detectors, specialist domain routing, root stack manifest inspection, and language-scoped security hunk/path triggers (`skills`), auto-extracted interaction-surface symbols (`sweepprep.ExtractChangedSymbols`), subagent blocked-new bare-filename source-extension recognition (`hooks.SubagentKnownSourceExt`), and safe runtime-version allowlisting (`checkbar.ScanTestsDocForFigures`).

### internal/cli/model_routing_cli_test.go

- `TestUserConfigSetTierAndInitRoutingCLI`: Verifies `user-config set-tier` fail-closed handling prior to `user-config init`, `--model-routing` and `--coordinator-model-routing` initialization and invalid-value rejection, verbatim comma preservation via multi-value `--model` flags, `--domain` overrides with `--dry-run` preview, mutual-exclusion error envelopes, human and `--json` output of `user-config show`, and idempotent `--remove` pruning with non-nil empty model arrays.
- `TestInitNoVerifierAndNoReleaseAuditAndConfigJSON`: Verifies `init --detect` conflict detection with `--no-verifier-audit` and `--no-release-audit`, persisting disabled audit modes to `.maldrek.toml`, and layered `config` human and `--json` source attribution across shared, user, and local overrides for `bar.verifier_audit_mode`, `bar.release_audit_mode`, `specialists.model_routing`, `specialists.coordinator_model_routing`, and `specialists.tier_map`.
- `TestSkillsBlueprintsPresetMatchSweepStampAndCompactReminderCLI`: Verifies `skills blueprints` full catalog, `--kind`, and `--presets` listings plus fail-closed argument errors, `skills match --preset` with `--domain` and `--harness` filtering and invalid flag-combination rejection, `hooks compact-reminder --harness` tier-map filtering and unknown-harness failure, and `single-agent` orchestration-mode parity omitting `git-workflow`, clearing pause requirements, and emitting single-agent notes on mutating presets.
- `TestSweepPrepBaselineRejectsForceVerifierAndForceReleaseAudit`: Verifies `sweep-prep --baseline` rejects `--force-verifier-audit` and `--force-release-audit` fail-closed across both `--json` and human output with actionable conflict error messages.
- `TestUserConfigSetTierRedactsSecretsInHumanAndJSONOutput`: Verifies `user-config set-tier` redacts high-confidence credential tokens from both human table output and `--json` payloads before emission.
- `TestCompactReminderFormatFallbackInlineTierMapSimplifyAndFallbackReasonCLI`: Verifies `hooks compact-reminder --format` `tier_map` filtering, `skills match --preset` inline `tier_map` and coordinator action rendering, `skills match --from-diff` `SimplifySensitive` `refactoring` routing, and `sweep-stamp` `--fallback-reason` enforcement and receipt persistence under `strict` profile with configured `tier_map`.
- `TestSkillsMatchCoordinatorModelRoutingModesAndFindingsEscalationCLI`: Verifies `skills match` honors `coordinator_model_routing` (`advisory`, `auto`, and `off`) across `--preset` and `--from-diff` human and JSON outputs, and confirms `--from-diff` escalates `coordinator_recommendation` from open or security findings in `docs/findings.md` under `standard` profile.
- `TestSkillsMatchCoordinatorAckPauseOverridesProfileCLI`: Verifies `maldrek skills match` derives coordinator pause-and-verify CLI guidance from effective `specialists.coordinator_ack_pause` rather than hardcoded profile names.
- `TestSkillsMatchDisplayUsesEffectiveDomainFloor`: Verifies specialist matching display output across diff and preset commands renders effective minimum model and effort floors honoring user per-domain tier-map overrides and floor enforcement settings.
- `TestSkillsBlueprintsUsesEffectiveDomainFloor`: Verifies blueprint listing output displays effective minimum model and effort floors honoring user per-domain tier-map overrides and harness filtering.

### internal/cli/orchestration_mode_contract_test.go

- `TestOrchestrationModeMatrixDoctorSkillsSweepPrepConfigAndSync`: Verifies `doctor`, `skills`, `sweep-prep`, `config`, and `sync` behavior across every `orchestration_mode` (`subagents`, `auto`, `single-agent`).
- `TestOrchestrationModeLocalAndUserOverridesOnStrictRepo`: Verifies that local and user `orchestration_mode` overrides apply cleanly on top of a strict shared repository configuration without weakening team policies.
- `TestOrchestrationModeSweepPrepPreCommitContract`: Verifies `sweep-prep --pre-commit` routing, pause enforcement, triage specialist prioritization, and bundle rendering across `subagents`, `auto`, and `single-agent` modes both with and without installed specialist skills.
- `TestOrchestrationModeMatrixSweepPrepSimplify`: Verifies `sweep-prep --simplify` across diff, scoped, and baseline modes for every `orchestration_mode` (`subagents`, `auto`, `single-agent`), confirming `single-agent` omits `triage` and never pauses while `subagents` and `auto` route `refactoring` and `triage` and enforce pause semantics when `tailor_missing` is disabled with unmatched required specialists.
- `TestOrchestrationModeMatrixArchitectSpecAndHooksGuard`: Verifies Architect Spec CLI access and non-blocking `hooks guard` missing-spec advisory behavior across all orchestration modes (`subagents`, `auto`, and `single-agent`).
- `TestOrchestrationModeMatrixWorkflowStateMachine`: Verifies workflow initialization, owner confirmation, status reporting, and effective enforcement mode parity across single-agent, subagents, and auto orchestration modes.
- `TestSingleAgentMultiLaneSequentialGuidanceContract`: Verifies multi-lane review partition output emits sequential single-agent pass guidance under `single-agent` orchestration mode without fabricating parallel subagents.
- `TestOrchestrationModeMatrixCleanAndDoctorHygieneChecks`: Verifies `maldrek clean --dry-run --json` and `maldrek doctor --json` (`state_disk_usage` and `git_worktrees`) succeed cleanly across all combinations of orchestration modes (`subagents`, `auto`, `single-agent`) and profiles (`light`, `standard`, `strict`).
- `TestOrchestrationModeMatrixUpdateNotices`: Verifies `hooks compact-reminder` emits cached `update_notice` advisories across every `orchestration_mode` and `profile` combination in Project Mode as well as Global Mode, while suppressing them in Excluded Mode.

### internal/cli/pr2_cli_test.go

- `TestPR2CLICommandsHumanJSONErrorsAndSanitization`: Verifies `init`, `init --detect`, `sync`, `install-global`, `install-global --uninstall`, and `scaffold-ci` CLI human/JSON output, error codes, and terminal sanitization.
- `TestPR2DogfoodAndEmbeddedKitAssets`: Verifies dogfooding commands against the repository using the embedded kit assets.
- `TestMultiValueNargsPlusFlagsAndDetectRecommendedCommand`: Verifies multi-value CLI flags and `init --detect` recommended-command output generation.
- `TestInstallGlobalRejectsEmptyAndInvalidMode`: Verifies that `install-global` rejects empty and unsupported `--mode` flag values with a clean usage error.

### internal/cli/security_invariants_contract_test.go

- `TestSecurityAndGitInvariantsContract`: Enforces compiled Go AST and JSON contract subtests using a cached read-only AST snapshot: `NoPorcelainGitShowWithoutNoTextconv` (`internal/`, `tools/`), `NoUnredactedSubprocessStderr` (`cmd/`, `internal/`, `tools/`), `NoRawJSONMarshalOrEscapingEncoder` (`internal/`, `tools/`), `AllJSONReportStructsEmitNonNilArraysAndNoHTMLEscape` (verifying non-nil arrays, unescaped HTML, and blanket reflection secret-redaction across registered string-bearing report and payload structs including `checkbar.RatchetNoGrowthViolation` and `internal/sweepreceipt`), `NoUnredactedPercentQInDiagnostics` (`internal/`), `ExportedConfigGatesEnforceModeExcluded` (`internal/{checkbar,sweepprep,sweepreceipt,skills,findings,nits,doctor,hygiene,simplify}`), `NoUnconditionalBackslashReplaceInPathMatchers` (`internal/{checkbar,simplify,sweepprep,sweepreceipt,skills}`), `NoUnsafeFilesystemOrUnboundedIO` (`cmd/`, `internal/`, `tools/`), `SubprocessHardeningInvariants` (`cmd/`, `internal/`, `tools/`), `NoRuntimeRegexpCompileInFunctions` (`cmd/`, `internal/`, `tools/`), `NoDeferCloseInsideLoops` (`cmd/`, `internal/`, `tools/`), `TightenedASTHelpersSelfCheck`, `HooksGuardStewardkitFlagParity`, `NoHardcodedProfileEnforcementSwitches` (enforcing config-driven gates outside schema defaults), and `ArchitecturalRatchetInvariants` (enforcing the locked `internal/` package allowlist and banning newly introduced custom lexer/tokenizer/scanner/parser types outside the exact legacy allowlist).

### internal/cli/skills_tailor_cli_test.go

- `TestSkillsMissingSubcommandListsAllSix`: Verifies that invoking bare `maldrek skills` exits with a stderr error listing all available subcommands (`list`, `blueprints`, `match`, `tailor-brief`, `validate`, `promote`, `cache`, `sync-metadata`) and that `--help` succeeds across every tailored-skill subcommand including `sync-metadata`.
- `TestSkillsTailorBriefCLI`: Verifies `skills tailor-brief` required `--domain` validation, stdout Markdown rendering, safe `--out` file writing with summary table output, `--json` structured payload serialization, Global Mode `--storage repo` rejection, non-git best-effort versus explicit `--base` handling, symlink `--out` refusal, and Excluded Mode fail-closed errors.
- `TestSkillsValidateCLI`: Verifies `skills validate` clean pass output in JSON and human modes, domain-mismatch failure, default freshness warning versus `--strict-fingerprint` failure, poisoned and ungrounded skill rejection, `--no-repo` skipping repo grounding and freshness while preserving anti-poisoning checks, and Excluded Mode handling.
- `TestSkillsPromoteCLI`: Verifies `skills promote` dry-run and real promotion by domain to global harnesses (including `--harness` and the `--harnesses` alias), overwrite gating and `--force` override, explicit file-path promotion to Project Mode repo storage, Global Mode `--to repo` refusal, fail-closed rejection of poisoned skills, and Excluded Mode errors.
- `TestSkillsCacheCLI`: Verifies `skills cache` default listing in JSON and human table modes (including flags before subcommand), `skills cache prune` removing stale and invalid entries while retaining fresh entries, `skills cache clear` removing cached skills without mutating repository files, subsequent empty-cache listing, and Excluded Mode fail-closed errors.
- `TestSkillsTailorRound2CLIRegressions`: Verifies CLI regressions covering hermetic `--home` isolation, pre-expansion trailing-separator rejection on `tailor-brief --out` and `validate`, fail-closed empty `--harness` and `--harnesses` handling across `promote`, `list`, and `match`, nonexistent `--repo` failure in `cache clear` and `promote`, CWD file-shadowing immunity for domain promotion, invalid or reserved domain slug error routing, and `skills sync-metadata` CLI behavior (`--dry-run`, live JSON and table output, idempotency, secret redaction, and `storage = "cache"` fail-closed handling).
- `TestSkillsValidateBatchCLI`: Verifies `maldrek skills validate --all-repo` and `--all-cache` (with `--cache-dir` and `--strict-fingerprint`) across human and JSON outputs, empty stores, failing entries, Global Mode `--all-repo` refusal, Excluded Mode fail-closed errors, and usage-error rejection of incompatible flag combinations.

### internal/cli/spec_cli_test.go

- `TestSpecCLILifecycleProjectAndGlobalZeroFootprint`: Verifies the full `maldrek spec {save,validate,show,clear}` lifecycle in both Project Mode and Global Mode while keeping repository working trees untouched and free of kit artifacts.
- `TestSpecCLIEdgeCasesAndExitCodes`: Verifies fail-closed error envelopes and CLI exit statuses for detached `HEAD`, non-git directories without explicit `--branch`, excluded mode, invalid specs, and mutually exclusive `clear` flags.
- `TestSpecRelatedCLIFlagsWiring`: Verifies CLI flag wiring for `init --no-architect-handoff`, `user-config init --architect-handoff`, `sweep-prep --arch-spec` / `--no-arch-spec` mutual exclusion, and `config` layer-attribution display.
- `TestSpecCLIRound2Regressions`: Verifies Round 2 CLI regression fixes across `maldrek spec` validation, error envelopes, and edge-case handling.

### internal/cli/stage3_cli_test.go

- `TestStage3CheckTestsCLIBehaviorAndEdgeCases`: Verifies `check-tests` CLI flags (`--json`, `--scaffold`, `--doc-readers-only`, `--no-doc-reader-check`), exit codes, and error handling across edge cases.
- `TestStage3Polyglot27AndDogfoodCheckTests`: Verifies `check-tests` end-to-end across every supported test language and against the repository's own test suite.
- `TestCLIFindingsRecordAndListRealCasesOnly`: Verifies CLI `maldrek findings record` handling of `--real-case` and `--guard-invariant` (mutual exclusion, empty-flag rejection, and JSON secret redaction) and `maldrek findings list` `missing_real_case_provenance` `WARN` table rows and non-nil JSON output.

### internal/cli/stage4_cli_test.go

- `TestStage4CheckBarCLIBehaviorAndSanitization`: Verifies `check-bar` CLI human/JSON output, flags (`--base`, `--allow-protected`, `--no-prescreens`), exit codes, and terminal sanitization.
- `TestStage4RichCheckBarGatesAndModes`: Verifies `check-bar` gate interactions across Project, Global, and Excluded modes with rich findings and pre-screens.

### internal/cli/stage5_cli_test.go

- `TestStage5All16SubcommandsRegistered`: Verifies that every expected top-level CLI subcommand (including `sweep-stamp`, `sweep-verify`, `spec`, and `workflow`) is registered on the root command with help output.
- `TestStage5UninstallRepoCLI`: Verifies `uninstall-repo` CLI human/JSON output, dry-run mode, managed-block removal, and config removal options.
- `TestStage5SkillsCLI`: Verifies `skills list`, `skills match`, and `skills match --from-diff` CLI flags, JSON output, and error handling.
- `TestStage5NitsAndFindingsCLI`: Verifies `nits` (`add`, `resolve`, `lint`, `archive`, `list`) and `findings` (`record`, `drop`, `complete` default-clear and `--keep-active`/`--clear-active` flags plus conflict rejection, `archive`) CLI workflows in human and JSON modes.
- `TestStage5DoctorSweepPrepDeliveryCleanupCLI`: Verifies `doctor` and `sweep-prep` (diff and baseline) CLI end-to-end execution, flags, and JSON schemas.
- `TestStage5DoctorModesAndRuntimeCheck`: Verifies `doctor` CLI checks across Project, Global, and Excluded modes including runtime health reporting.
- `TestStage5DoctorKitRootValidationAndCycles`: Verifies that `doctor` fails closed on invalid `--kit-root` values and cyclic symlink paths.
- `TestDoctorAndCheckTestsCLIRedactSecrets`: Verifies that `doctor` and `check-tests` redact embedded secrets across both human table and JSON CLI outputs.
- `TestInitDetectAndScaffoldCICLIRedactSecrets`: Verifies that `init --detect`, `init`, and `scaffold-ci` redact embedded secrets from repository paths, default branch names, and discovered test roots across both human table and JSON CLI outputs.
- `TestSweepStampAndVerifyCLI`: Verifies end-to-end `sweep-prep`, `sweep-stamp`, and `sweep-verify` CLI workflows across human and JSON outputs, confirming pending receipt recording with required passes including `refactoring`, fail-closed failure when a required pass is missing, clean verification after stamping all required passes, receipt preservation across exempt-only commits, immediate invalidation after post-sweep non-exempt edits, and usage versus operational error exit handling.
- `TestSweepPrepFreezeDetachedHeadAndWorkflowOffSkipsWorkflowSync`: Verifies `sweep-prep --freeze` keeps the freeze lockfile active and skips workflow sync on detached `HEAD` or when `workflow.state_machine` is disabled.

### internal/cli/stage7_cli_test.go

- `TestStage7SubcommandsAndHelp`: Verifies that `findings` and `nits` advertise the `list` subcommand in usage errors and render non-empty help output for `findings list --help` and `nits list --help`.
- `TestStage7FindingsListProjectCLI`: Verifies `findings list` CLI human and JSON outputs, status filtering, follow-up check-in and missing-drop-reason warnings, terminal ANSI sanitization, per-branch directory mode, and disabled-ledger reporting in Project Mode.
- `TestStage7FindingsListGlobalExcludedAndErrorsCLI`: Verifies `findings list` CLI behavior across Global chat, Global external, and Excluded modes along with error handling for invalid status filters, unknown flags, and nonexistent repository paths.
- `TestStage7NitsListProjectArchiveAndFiltersCLI`: Verifies `nits list` CLI human and JSON outputs, archive inclusion, sorted category breakdowns, status and category filtering, terminal ANSI sanitization, and custom `--nits-dir` overrides in Project Mode.
- `TestStage7NitsListGlobalExcludedAndErrorsCLI`: Verifies `nits list` CLI behavior across Global chat, Global external, and Excluded modes along with error handling for invalid filters, reserved or invalid categories, escaping `--nits-dir` paths, unknown flags, and nonexistent repositories.
- `TestStage7SweepPrepPreCommitCLI`: Verifies `sweep-prep --pre-commit` CLI help text, dirty working-tree bundling with prior-findings regression checklists, clean-tree zero-change exits, incompatible-flag rejection, and Excluded Mode fail-closed errors.
- `TestStage7SweepPrepHumanCheckDetailAndQuerySecretRedaction`: Verifies that `sweep-prep --pre-commit` redacts secrets embedded in `--grep` queries and prior-findings drop IDs across CLI human output, JSON payloads, and written Markdown bundles.

### internal/cli/test_git_fixture_contract_test.go

- `TestTestGitFixtureASTContract`: Enforces via Go AST inspection across repository test files that raw `exec.Command` or `exec.CommandContext` git calls and direct `init` arguments on git-named helpers (excluding `-m` commit messages) stay restricted to a minimal stale-checked allowlist so tests reuse `internal/testutil` pure-Go git template helpers.

### internal/cli/wave1_contracts_test.go

- `TestRepoGitHubWorkflowsSecurityContract`: Enforces supply-chain, expression-injection, and required CI/release gate-snippet hardening across all repository GitHub Actions workflows (`ci.yml`, `release.yml`, and `pr-target-branch.yml`—including least-privilege top-level permissions, full commit-SHA pinning with version comments matching `scaffoldci.PinnedCheckoutAction`, `persist-credentials: false`, explicit `base.sha` checkout on PR target-branch checks, `cache: false` on privileged release setup-go steps, per-job `timeout-minutes`, and forbidding direct event or input expression interpolation inside `run:` blocks).
- `TestGoModMinimalDependencyContract`: Enforces Maldrek's minimal owner-vetted direct dependency surface in `go.mod`, permitting only `github.com/pelletier/go-toml/v2`, `github.com/spf13/cobra`, `github.com/spf13/pflag`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, and `github.com/bmatcuk/doublestar/v4` as direct `require` entries.
- `TestAllCLISubcommandsErrorEnvelopeAndExitCodes`: Recursively walks the Cobra command tree to verify that every concrete subcommand rejects unknown flags with a usage error exit status and every `--json` subcommand emits a single-object `{"ok":false,"error":"..."}` JSON error envelope on operational failures.
- `TestLiveRepoSpecialistsValidAndFresh`: Runs `skills.ValidateTailoredStoreBatch` over the repository's committed `.maldrek/specialists` store to confirm every committed team specialist passes batch validation and carries fresh version and fingerprint metadata without `stale_version` or `stale_fingerprint` drift.
- `TestTestHygieneASTContract`: AST-walks all `*_test.go` files across the repository to prevent combining `t.Parallel()` with `t.Setenv()` or `os.Chdir()` across test and subtest hierarchies and to forbid `time.Sleep` outside explicitly allowlisted subprocess kill-timeout tests.
- `TestNoMachineSpecificPathsInGoSource`: AST-walks all non-test Go source files under `cmd/`, `internal/`, and `tools/` to ensure no developer workstation path literals (`/Users/` or `C:\Users\`) are hardcoded in production code.

### internal/cli/workflow_cli_test.go

- `TestWorkflowCLI`: Verifies the `maldrek workflow` command lifecycle including plan files, task management, guarded transitions, JSON output without HTML escaping, owner-terminal override handling, and edge-case error paths.
- `TestWorkflowPlanBaseRetargetCLI`: Verifies `maldrek workflow plan --base` retargets a non-delivered workflow's locked base ref, demotes swept states, resets downstream tasks, and rejects retargeting after delivery.
- `TestSweepVerifyOmittedBaseRefRejectsLockedMismatchCLI`: Verifies `maldrek sweep-verify` rejects a mismatched resolved base ref against the locked workflow base ref even when `--base` is omitted on the command line.
- `TestSweepPrepZeroChangeSkipsFreezeAndSyncErrorReleasesFreezeCLI`: Verifies `maldrek sweep-prep --freeze` skips freeze acquisition on exempt-only zero-change exits and releases any acquired freeze lockfile when workflow synchronization fails.
- `TestSweepSyncOffMultiHarnessSpecAndS8BHelpCLI`: Verifies `sweep-stamp` and `sweep-verify` succeed without mutating or failing on stale mismatched-base workflow state when `workflow.state_machine` is off, `MALDREK_HARNESS` scopes `spec save` and `spec validate` model-floor enforcement (including overriding stale `spawn_log.json` entries from another harness) without cross-harness override leakage, and `workflow task remove --help` documents unconfirmed clean removal semantics.
- `TestWorkflowBlueprintsAndHooksCLIRegressions`: Verifies CLI workflow and receipt regressions including configuration-driven gating, error propagation, and clean help and JSON output contracts.
- `TestFormatWorkflowMutationRowsCleanupStates`: Verifies `formatWorkflowMutationRows` renders accurate `INFO`/`WARN` `cleanup` rows across ran (with and without a skipped reason), skipped (`active_freeze` or empty reason), and failed-with-warnings cleanup summaries.

### internal/config/config_test.go

- `TestDefaultConfigForProfiles`: Verifies default configuration values across all workflow profiles (`light`, `standard`, `strict`).
- `TestProjectModeExplicitFalsyAndDerivedDefaults`: Verifies that explicit falsy values in `.maldrek.toml` override truthy profile defaults and omitted `bar.exempt_review_files` derives cleanly from `docs.findings` and `docs.nits_dir`.
- `TestLocalOverrideAllowlistAndLockout`: Verifies that `.maldrek.local.toml` accepts only allowlisted personal/machine keys and rejects every locked team-policy key and table.
- `TestGlobalAndExcludedModesAndUserConfigPrecedence`: Verifies four-layer config precedence (`profile -> user -> shared -> local`) across Project, Global, and Excluded modes.
- `TestValidationRejectsBadTypesUnknownKeysAndSymlinks`: Verifies strict config validation, forward-compatibility warnings on newer `schema_version`, rejection of symlinked repo/local configs, and read-vs-write symlink handling for user config.
- `TestUserConfigRejectsRepoOnlyKeys`: Verifies that user-level config rejects repository-only keys while accepting allowed personal and Global Mode settings.
- `TestPathsCrossOSAndFindRepoRoot`: Verifies cross-OS user-config and external-state path derivation and upward repository root discovery stopping at `.git` boundaries.
- `TestSerializationRoundTrip`: Verifies lossless TOML serialization and reload for minimal and full configs, non-BMP Unicode, control-character escaping, and `harnesses = "all"` normalization.
- `TestDumpUserConfigRejectsEmptyAndInvalidFields`: Verifies that `DumpUserConfig` validates fields and rejects empty or invalid values before rendering TOML.
- `TestWriteUserConfigSymlinkedParentsAndLeafRejection`: Verifies that `WriteUserConfig` allows dotfiles-symlinked parent directories while refusing symlinked leaf files and failing closed on cyclic or broken symlink parents.
- `TestWriteConfigRejectsSymlinksAndDirectories`: Verifies that `WriteConfig` fails closed on directory targets as well as live and dangling symlinked `.maldrek.toml` paths.
- `TestAtomicInRootReadRejectsDanglingSymlinksAndDirectories`: Verifies that in-root config reads fail closed on directories and dangling symlinks rather than silently falling back to Global Mode.
- `TestGitDefaultBranchRejectsOptionsWhitespaceAndControlChars`: Verifies that `git.default_branch` rejects option-like prefixes, whitespace, and control characters.
- `TestSpecialistsConfigValidationPrecedenceAndUserConfig`: Verifies `[maldrek.specialists]` defaults across all profiles, strict field and `repo_dir` path validation, `.maldrek.local.toml` lockout of shared-only `storage`/`repo_dir` (while keeping the 51 allowlisted keys overridable locally/per-user), user-config rejection of repo-only keys, Global Mode versus Project Mode precedence, and TOML serialization.
- `TestBackfillProjectAndUserConfigTOML`: Verifies surgical, comment-preserving, and `CRLF`-preserving TOML backfill for Project Mode (including profile-varying defaults such as `auto_sweep`) and user-level configs (intentionally omitting profile-varying keys so user config does not override repo profiles), custom catalog retention, multiline-string safety, idempotency, dry-run planning, and symlink or dangling-ancestor fail-closed guards.
- `TestSimplifyConfigValidationPrecedenceAndUserConfig`: Verifies profile-aware `[maldrek.simplify]` defaults (including `auto_sweep` and `dedup_prescreen` derived from profile defaults), TOML serialization, boundary value acceptance and `ignore_globs` trimming and deduplication, fail-closed validation of out-of-range, wrong-type, control-character, absolute, and traversal values, `.maldrek.local.toml` allowlist override precedence (51 allowlisted vs. 32 shared-locked keys), and user-config serialization, Global Mode inheritance, Project-Mode user-config fallback for allowlisted `[maldrek.simplify]` keys, and Excluded Mode handling.
- `TestBackfillSimplifyProjectAndUserConfigTOML`: Verifies surgical `[maldrek.simplify]` backfill across Project Mode (including profile-varying `auto_sweep` and `dedup_prescreen` insertion) and user-level TOML configs (intentionally omitting profile-varying keys so user config does not override repo profiles), including partial tables, comments, `CRLF` line endings, multiline-string decoys, dotted keys, reversed section ordering, idempotency, and fail-closed rejection of inline `[maldrek].simplify` tables.
- `TestBarAuditModeAndPathsConfigValidationPrecedenceAndBackfill`: Verifies `[maldrek.bar]` audit-mode (`security_audit_mode`, `performance_audit_mode`) and path-glob (`security_audit_paths`, `performance_audit_paths`) profile defaults, legacy boolean harmonization, fail-closed rejection of invalid enums, conflicts, traversal, absolute paths, NUL bytes, and malformed globs, `.maldrek.local.toml` allowlist override and Project-Mode user-config fallback for the 6 `bar.*` audit toggle/mode keys while keeping `*_audit_paths` locked to shared `.maldrek.toml` (51 allowlisted vs. 32 shared-locked keys), non-nil JSON serialization, and idempotent surgical backfill across project and user TOML configs.
- `TestExternalStateDirWorktreeCanonicalization`: Verifies external state directory hashing unifies linked worktrees onto the canonical repository root while preserving main-repo, monorepo sub-project, and submodule isolation.
- `TestHarnessTierMapLowestDomainFloor`: Verifies `HarnessTierMap.LowestDomainFloor` derives the lowest mapped tier and effort across explicit user-authorized domain model entries.
- `TestWorkflowAndSpecialistsProfileDefaultsAndDumpOmission`: Verifies profile-governed workflow and specialists preset defaults across light, standard, and strict profiles plus minimal TOML omission of default values.
- `TestCrossLayerBarAuditConflictAndLocalOverridePrecedence`: Verifies cross-layer conflict validation and local-over-shared-over-user precedence for allowlisted bar audit keys while keeping locked keys rejected in local overrides.
- `TestConfigEffectiveHelpersAndValidateEnumField`: Verifies nil-safe effective configuration helper fallbacks across workflow and specialist enforcement keys, model-routing inherit override semantics, and enum field normalization and rejection.
- `TestPathsRejectMalformedWindowsPrefixesAndPOSIXSlashOnWindows`: Verifies `UserConfigPath` and `ExternalStateBase` reject leading POSIX slashes, drive-relative, root-relative, and incomplete or double-slash UNC prefixes under simulated Windows while accepting valid Windows drive, UNC, and extended-length `APPDATA`/`LOCALAPPDATA` paths, and that `IsValidExcludePath` and `IsPathExcluded` reject malformed prefixes while preserving valid POSIX, drive, and UNC exclude paths.
- `TestCrossOSEqualResolvedPathViaUserConfigPath`: Verifies cross-OS `equalResolvedPath` honors the supplied platform string rather than host `GOOS` when comparing resolved user-config paths.
- `TestExternalStateDirWorktreeCaseAwareDotGitAndSpoofIsolation`: Verifies `ExternalStateDir` strips `.GIT` case-aware across Linux, macOS, and Windows and unifies linked worktrees via `commondir` pointers.
- `TestConfigPathsCrossOSPosixAbsOnSimulatedLinux`: Verifies `UserConfigPath` under simulated Linux rejects Windows drive paths on POSIX hosts, accepts valid Windows-host absolute `XDG_CONFIG_HOME` paths while rejecting malformed or non-absolute paths on Windows hosts, accepts POSIX absolute paths on all hosts, and rejects POSIX paths under simulated Windows on all hosts.
- `TestBarBlockedNewGlobs`: Verifies validation and ordered `!` negation matching semantics for shared-only `bar.blocked_new_globs` in config loading.
- `TestResolvePlatformBaseDirWindowsHostXDGFallback`: Verifies `resolvePlatformBaseDir` honors valid Windows-host XDG base directories on simulated POSIX targets while rejecting non-absolute values.
- `TestDetectGitContextPureFSNonGitAndCancelledCtx`: Verifies `DetectGitContext` returns the non-git default fallback for non-git directories and cancelled contexts using pure-FS checks without falling back to git subprocesses.
- `TestHygienePostTaskKeysDefaultsValidationPrecedenceSerializationAndBackfill`: Verifies non-profile-varying defaults for `hygiene.auto_clean_on_delivery`, `hygiene.receipt_ttl_days`, `hygiene.update_check`, and `hygiene.update_check_ttl_hours`, valid zero-TTL disabling and `RedactedCopy` preservation, fail-closed type and range validation across project, user, and local layers, full precedence order (`default -> user -> shared -> local`), `DumpUserConfig` omission semantics, and idempotent project and user TOML backfill.

### internal/config/legacy_migrate_test.go

- `TestRewriteLegacyTOMLHeaders`: Verifies AST-backed rewriting of legacy `[stewardkit]` headers and dotted keys to `maldrek`, removal of deprecated `ratchet_no_growth_globs`, optional rewriting of legacy `repo_dir` and `blocked_staged_globs` defaults while preserving comments, idempotence, and fail-closed rejection of invalid TOML.
- `TestLookupEnvFallback`: Verifies `LookupEnv` and `GetEnv` prefer non-empty `MALDREK_*` values and fall back to matching `STEWARDKIT_*` environment variables when primary values are unset or empty.
- `TestMigrateLegacyUserState`: Verifies `MigrateLegacyUserState` creates nothing when no legacy sources exist, honors dry-run without writing, migrates `~/.config/stewardkit/config.toml` and external state directories without clobbering existing `maldrek` targets, and rejects symlinked sources.
- `TestResolveWithSourcesLegacyRepoFallback`: Verifies read-only fallback loading of legacy `.stewardkit.toml`, `.stewardkit.local.toml`, and `.stewardkit/specialists`, migration warnings, upward `FindRepoRoot` discovery, and precedence when `.maldrek.toml` is present.
- `TestLegacyF1Fixes`: Rejects legacy `.stewardkit.toml` and `.stewardkit.local.toml` entries in `bar.exempt_review_files`, marks `LegacySpecialistsActive` when `repo_dir` explicitly points to `.stewardkit/specialists`, and verifies legacy fallback across `ValidateLocalConfig`, global config resolution, and harness backfill warnings.

### internal/config/model_tiers_test.go

- `TestModelTiersEffortsAndDomainSlugSyntax`: Verifies ordered canonical model tiers and effort levels, fallback sentinels, rank ordering, minimum-floor comparisons, baseline tier and effort escalation semantics, and domain slug syntax validation rejecting malformed, overly long, control-character, Windows-reserved, and `maldrek-*` slugs.
- `TestConfigSchemaKeyCountsAndAllowlists`: Verifies exported JSON schema key membership across `ConfigDict` and `ProjectlessConfig` (including verifier/release audit and specialist routing/tier-map keys), local-override allowlist membership including the `specialists` table, and user-level allowed leaf key inventory.
- `TestTierMapPrecedenceValidationBoundsAndRedaction`: Verifies `HarnessTierMap.ResolveModels` precedence (domain override over tier over empty), fail-closed rejection of `tier_map` inside shared `.maldrek.toml`, layered per-harness and per-domain merge precedence across user, shared, and local configs while locking non-allowlisted specialist keys out of `.maldrek.local.toml` and Project Mode, fail-closed validation of routing enums, unknown harnesses, subkeys, bounds, control/BiDi characters, and domain slugs, and secret redaction across `ConfigDict.MarshalJSON` and `UserConfig.RedactedToMap`.
- `TestBarVerifierAndReleaseAuditConfigDefaultsPrecedenceAndSerialization`: Verifies profile-aware defaults for `bar.verifier_audit_mode`, `bar.release_audit_mode`, and their path lists across `light`, `standard`, and `strict` profiles, TOML serialization omitting `tier_map` while emitting non-default routing modes, Project-Mode user-config fallback and `.maldrek.local.toml` override for `verifier_audit_mode`/`release_audit_mode` while keeping `*_audit_paths` and other locked `[maldrek.bar]` keys shared-only (51 allowlisted vs. 32 shared-locked keys).
- `TestBackfillUserConfigNestedTierMapSubtableLayouts`: Verifies idempotent `BackfillUserConfigTOML` insertion of missing specialist routing keys across nested `[maldrek.specialists.tier_map.<harness>]` layouts (both with and without a preceding `[maldrek.specialists]` header) while intentionally omitting profile-varying verifier/release/architect/simplify keys and preserving `CRLF` line endings, comments, and `tier_map` subtables, and confirms `BackfillProjectConfigTOML` backfills profile-varying verifier/release keys while omitting personal routing and `tier_map` settings.
- `TestSetUserConfigTierMapTOMLAndDiskEdgeCases`: Verifies surgical `SetUserConfigTierMapTOML` appending, idempotent updates, in-place single-to-list and multiline-array replacements preserving inline comments and `CRLF` endings, domain override addition and idempotent empty-subtable pruning on removal, fail-closed rejection of inline TOML tables, and disk-level `SetUserConfigTierMap` missing-config guidance, non-mutating `--dry-run`, and symlink rejection.
- `TestHygieneAllowAgentAllowOncePolicyAndPrecedence`: Verifies `hygiene.allow_agent_allow_once` profile defaults, omission from shared `DumpConfig` serialization, fail-closed `ConfigError` rejection in shared `.maldrek.toml` across schema versions, and user-to-local override precedence across Project Mode and Global Mode.
- `TestSpecialistsArchitectHandoffDefaultsPrecedenceSerializationAndBackfill`: Verifies profile-aware defaults, shared/user/local precedence locks, minimal and full TOML serialization, and project-mode surgical backfill for `[maldrek.specialists].architect_handoff` while confirming user-config backfill omits profile-varying keys and preserves comments and nested `tier_map` subtables.
- `TestUserConfigInitAndBackfillDoNotOverrideRepoProfiles`: Verifies user configuration initialization and backfill leave Project Mode repository profile settings untouched.

### internal/detect/detect_test.go

- `TestDetectRepoOnboardingFullPolyglot`: Verifies full repository onboarding detection across polyglot source files, test roots, docs, harnesses, and recommended commands.
- `TestDetectAll27LanguagesAndUnsupported`: Verifies detection across every supported test language alongside unsupported test-file flagging.
- `TestDetectAll9CompanionFormatsAndSymlinkSafety`: Verifies detection of all companion configuration/schema formats while skipping symlinks safely.
- `TestDetectBoundedWalkAndSkipDirs`: Verifies directory-walk bounds and skipping of ignored/vendor/build directories.
- `TestDetectCLIOptionInjectionAndEdgeCases`: Verifies safe handling of option-like filenames, empty directories, and edge-case repository layouts.
- `TestDetectHarnessesAndSkillsIsolation`: Verifies installed harness detection and specialist skill counting isolation under custom home directories.
- `TestReadSkillTextBoundedUTF8AndTruncation`: Verifies bounded UTF-8 reading and safe multibyte truncation when inspecting skill definitions.
- `TestParseSkillFrontmatterLargeContinuations`: Verifies linear-time YAML frontmatter parsing on large indented continuations.
- `TestDefaultCountSpecialistSkillsConfigGate`: Verifies that default specialist skill counting respects active configuration gates and harness paths.
- `TestDetectMarshalJSONRedactsSecretsWithoutMutation`: Verifies that `detect` report and rule-file JSON marshalers disable HTML escaping, emit non-nil empty arrays, and redact embedded secrets without mutating caller structs.
- `TestDetectLegacyFallbackAndSkillFilter`: Detects `.stewardkit.local.toml` and legacy managed markers during repo onboarding while skipping reserved `steward-*` and `maldrek-*` bundled skills when counting tailored specialists.

### internal/doctor/doctor_test.go

- `TestRunDoctorPassesHealthyRepoAndJSONPayload`: Verifies that `RunDoctor` passes cleanly on a healthy repository and produces the expected structured JSON payload.
- `TestValidateKitManifestsAndManifestFailures`: Verifies embedded and on-disk plugin/marketplace manifest validation and failure diagnostics for malformed or mismatched manifests.
- `TestCheckDiskSpaceNativeAndOverrides`: Verifies native free-disk-space inspection, threshold enforcement, and custom `disk_check_path` overrides.
- `TestOrchestrationModeMatrixAndSpecialistPolicies`: Verifies doctor specialist-skill checks across every `orchestration_mode` and `require_specialist_skills` policy combination.
- `TestGlobalInstallPartialBrokenAndCodexSplitRoots`: Verifies global installation health checks for healthy, partial, broken, and split-root harness installations.
- `TestCheckGitHygieneBlockedGlobsNegationAndMonorepo`: Verifies git hygiene checks for blocked staged globs, negated allowlist rules, and monorepo subdirectories.
- `TestGlobalExcludedModesUserConfigAndLocalConfigIsolation`: Verifies doctor behavior across Global Mode, Excluded Mode, user config validation, and `.maldrek.local.toml` isolation.
- `TestCheckRepoSyncCheckTestsParityCheckDocReadersAndNitsHygiene`: Verifies doctor checks covering repo rule sync drift, test-doc parity, doc-reading tests, and nits directory hygiene.
- `TestRunDoctorFailsClosedOnInvalidRepoTargetsAndThirdPartyPluginJSON`: Verifies that `RunDoctor` fails closed on invalid repository target paths and refuses third-party `plugin.json` directories as kit roots.
- `TestDoctorSpecialistsThreeTierStalenessAndConfigBackfill`: Verifies `doctor` reporting across installed, repository-stored, and cached specialist tiers (including stale, invalid, and aged installed specialist warnings), Global Mode ignoring repository specialist directories, and advisory `config_backfill` warnings before and after project and user config backfill.
- `TestDoctorConfigBackfillSimplifyAndSpecialistsWording`: Verifies `doctor` advisory `config_backfill` wording when `[maldrek.simplify]` (including missing `auto_sweep` keys), `[maldrek.specialists]`, or both tables are missing across project and user configs, and confirms profile-aware backfill clears the warning cleanly.
- `TestValidateKitManifestsMarketplaceAndBundledSkillHardening`: Verifies `ValidateKitManifests` against the live repository root, `.claude-plugin/marketplace.json` validation (required when present or in source checkouts, optional in copy installs, version alignment, and contained relative plugin `source`), and bundled `skills/*/SKILL.md` enforcement of strict `{name, description}` frontmatter and canonical Odysseus H2 heading order.
- `TestDoctorReportMarshalJSONHardening`: Verifies that `DoctorReport` and `DoctorJSONPayload` JSON marshaling emits non-nil empty slices, disables HTML escaping, and applies defense-in-depth secret redaction across check details and repository paths without mutating the caller.
- `TestCheckNitsHygieneUnknownStatusAndMissingTable`: Verifies that `doctor`'s `nits_hygiene` check emits advisory warnings when active nit entries carry unrecognized statuses or when non-empty category files lack a valid Markdown nits table.
- `TestCheckNitsHygieneMalformedRows`: Verifies that `doctor`'s `nits_hygiene` check emits advisory warnings naming affected category files and line numbers when active nits tables contain malformed or truncated rows.
- `TestCheckGlobalInstallDetectsStaleContentDrift`: Verifies that `checkGlobalInstall` passes on fresh copied or symlinked global harness installations, falls back to embedded `KitAssets` when checking consumer repositories without a local kit root, scans all complete dual-root harness directories, and emits an advisory warning listing sorted drifted files (`plugin.json`, `rules/AGENTS.md`, and managed skill files) with refresh guidance when copied global assets diverge.
- `TestDoctorModelRoutingAndLegacySpecialistAdvisory`: Verifies `doctor`'s `specialists` check surfaces configured routing policy and harness tier-map summaries alongside a non-blocking advisory warning when legacy tailored specialists omit `recommended_model_tier` or `recommended_effort`, and confirms running `SyncRepoSpecialistsMetadata` backfills those fields and clears the warning.
- `TestDoctorSpecialistsTailorMissingOffIncludesModelRoutingSummary`: Verifies `doctor`'s `specialists` check preserves configured `model_routing`, `coordinator_model_routing`, and `tier_map` summary tokens in its detail output when `tailor_missing = "off"` across fail, warn, and pass branches.
- `TestDoctorArchitectHandoffVisibilityAndBackfill`: Verifies `maldrek doctor` surfaces `architect_handoff` in Check `specialists` and emits/clears `config_backfill` advisories when project or user config omits it.
- `TestDoctorWorkflowAndFindingsHygieneFailClosedOnFatalGitError`: Verifies `doctor` fails closed on fatal git inspection errors in both `workflow` and `findings_hygiene` checks rather than skipping them silently.
- `TestDoctorLegacyMigrationCheck`: Verifies `doctor`'s `legacy_migration` check passes on clean `maldrek` repositories and warns when legacy `.stewardkit.toml` config or `.stewardkit/specialists` directories remain.
- `TestDoctorLegacyFallbackParity`: Runs `repo_sync` in Project Mode on legacy `.stewardkit.toml` repositories rather than skipping as global mode, honors `.stewardkit.local.toml`, and filters reserved legacy `steward-*` skills from specialist discovery.
- `TestCheckGitHygieneWithOptionsAndRunDoctorSingleRepoRoot`: Verifies `CheckGitHygieneWithOptions` with pre-resolved git state across non-git Global/Project modes, clean repos, dirty default branches, and blocked staged globs, and confirms `RunDoctor` preserves fatal git failure statuses in `findings_hygiene` and `workflow` when `PATH` is empty.
- `TestCheckStateDiskUsageAndGitWorktrees`: Verifies `CheckStateDiskUsage` across Excluded Mode, injected warning checkers, pure-FS symlink-safe byte accounting, and Global Mode subdirectories, plus `CheckGitWorktrees` across excluded, non-git, clean (without spawning git), active locked, and missing or malformed worktree advisory warnings.
- `TestDoctorUpdateAvailableCallback`: Verifies `RunDoctor` omits `update_available` when `UpdateChecker` returns false, appends an advisory `WARN` while keeping `OK` true when it returns true, and skips invoking `UpdateChecker` in Excluded Mode.

### internal/findings/findings_test.go

- `TestFindingsRecordAndDropSingleFilePreservesDroppedAndEscapesGFM`: Verifies recording and dropping findings in single-file mode, preserving `Dropped` rows with reasons, and escaping GFM table characters.
- `TestFindingsCompleteAndArchiveSingleFileWithKeepRecent`: Verifies marking branches complete and archiving old entries in single-file mode while retaining the configured recent history.
- `TestFindingsPerBranchDirectoryLifecycleArchiveAndDelete`: Verifies per-branch directory findings lifecycle including creation, completion, archiving, and cleanup deletion.
- `TestFindingsGlobalModesLightProfileDisabledAndSecurityGuards`: Verifies findings handling under Global chat, Global external (including owner-only external directory and file permissions), `light` profile, disabled `docs.findings`, and path-containment guards.
- `TestFindingsSymlinkAndJunctionGuards`: Verifies refusal to read or mutate symlinked or junctioned findings files and directories.
- `TestFindingsFencedCodeTablesAndJSONContract`: Verifies that Markdown tables inside fenced code blocks are ignored and JSON output conforms to the structured contract.
- `TestFindingsNoOpAndMissingSectionEdgeCases`: Verifies safe no-op behavior and clear handling when target sections or branches are absent.
- `TestFindingsPerBranchArchiveRefusesSymlinkArchiveDirAndSource`: Verifies that per-branch findings archiving refuses symlinked archive destinations and symlinked source files.
- `TestListFindingsSingleFileParsingAndStatusFilters`: Verifies single-file findings parsing across standard table layouts, fenced code blocks, escaped pipes, status categorization, missing drop-reason detection, case-insensitive status filtering, stopping at completed sections, and non-null empty JSON arrays.
- `TestListFindingsFollowupCheckinBoundary`: Verifies `hygiene.max_followups_before_checkin` threshold evaluation at, above, and disabled (`light` profile) boundaries independently of active status filters.
- `TestListFindingsDirModeDisabledMissingAndConfigMatrixModes`: Verifies `ListFindings` across per-branch directory mode, missing ledger files, disabled `docs.findings`, Global chat, Global external, and Excluded modes without modifying repository directories.
- `TestListFindingsSymlinkAndJunctionRefusal`: Verifies that `ListFindings` refuses symlinked, dangling-symlinked, and junctioned ledgers and external-state ancestor directories across Project and Global external modes.
- `TestListFindingsStatusTaxonomy`: Verifies `ListFindings` status classification across `Open`, `Closed`, `Resolved`, `Done`, `Fixed`, `Verified`, `Dropped`, and follow-up variants so `Fixed` and `Verified` rows count as closed.
- `TestCompleteBranchUpsertAndClearActive`: Verifies that `CompleteBranch` upserts an existing unmerged `Completed Branches` row for the same branch in place across placeholder merge markers rather than duplicating rows, and clears non-dropped active branch rows under `--clear-active` while preserving all `Dropped` rows and reasons.
- `TestFindingsJSONMarshalingNoEscapeAndNonNilSlices`: Verifies that `FindingsListResult`, `FindingItem`, and `FindingsActionResult` JSON marshaling disables HTML escaping, emits non-nil empty arrays, and redacts embedded secrets without mutating caller values.
- `TestClearActiveBranchRowsLinearTimeManyTables`: Verifies that `clearActiveBranchRows` splices across large numbers of active findings tables in linear time while preserving all `Dropped` rows and reasons.
- `TestFindingsHygieneIntegrityAndNonConvergence`: Verifies findings ledger structural-integrity detection (duplicate IDs, unknown statuses, malformed rows, mixed active branches, deleted committed dropped rows versus archived rollover, and completion-stamp enforcement unless `--force` is passed), consecutive-round same-file non-convergence warnings, and config-matrix behavior across `light`, Excluded, Global chat, and Global external modes with JSON envelope parity.
- `TestHasOpenSecurityFindingAndActiveLedger`: Verifies that `HasOpenSecurityFinding` matches only active open or follow-up security findings by Bar label, finding ID prefix or suffix, or summary wording while ignoring closed or dropped items and non-matching prefixes, and that `HasActiveLedger` returns true only for Project Mode with a non-empty findings path or Global Mode with external state storage while returning false for nil config, blank findings paths, chat-only Global Mode, and Excluded Mode.
- `TestFindingsHygieneAndNonConvergenceConfigModes`: Verifies findings hygiene enforcement honors configured `workflow.findings_hygiene_mode` values across enforce, advisory, and off modes.
- `TestCommitModeFindingsMonorepoSubpathInvalidRefTreeAndOversize`: Verifies commit-mode findings reads honor monorepo subpaths, fail closed on directory-tree objects via `cat-file blob`, and wrap oversize git output errors.
- `TestCheckFindingsHygienePreResolvedGitFastPath`: Verifies `CheckFindingsHygiene` skips git subprocesses for non-git directories, honors pre-resolved clean untouched fast paths while falling back on dirty, touched, or unknown state, and still fails closed on invalid `BaseRef` values.
- `TestCheckRealCaseProvenance`: Verifies `CheckRealCaseProvenance` accepts structured date-and-source citations, flags missing date and/or source components, and validates structural `Guard invariant:` markers while rejecting placeholder references.
- `TestRecordFindingRealCasesOnly`: Verifies `RecordFinding` under `bar.real_cases_only` enforces provenance before prefix insertion (including dry runs), rejects mutually exclusive or placeholder inputs, exempts safety/security and explicit guard-invariant rows, preserves existing row `Bar` values on updates, allows `Dropped` rows without provenance, appends suffixes idempotently, redacts secrets, and stays inactive outside Project Mode or when disabled.
- `TestFindingsHygieneRealCasesOnly`: Verifies `ListFindings` populates non-nil `MissingRealCaseProvenance` before status filtering while skipping `Dropped` and completed-branch rows and exempting guards, `CheckFindingsHygiene` honors `workflow.findings_hygiene_mode`, and `CompleteBranch` requires `--force` to override missing provenance.

### internal/fsutil/fsutil_test.go

- `TestIsSymlinkOrJunction`: Verifies symlink and junction detection on regular files, directories, symlinks, and missing paths.
- `TestFreeDiskGB`: Verifies native free-disk-space querying on valid directories and error reporting on invalid paths.
- `TestIsFilesystemRootAndAnchoredAndWindowsPlatform`: Verifies filesystem-root detection, anchored-path checks, and Windows drive/platform helper behavior.
- `TestIsWithinRootAndEnsureContained`: Verifies root-containment validation and symlink-escape rejection in `fsutil`.
- `TestReadBytesAndUTF8BoundedAndInRoot`: Verifies bounded regular-file byte and UTF-8 reads via `ReadRegularUTF8Bounded` paired with `EnsureContained` root-containment checks.
- `TestWriteFileAtomicAndInRoot`: Verifies atomic file replacement and root-contained atomic writes with permissions preserved.
- `TestSplitCommandLineAndProcessGroup`: Verifies command-line splitting and subprocess process-group cleanup helpers.
- `TestRemoveDirNoFollow`: Returns nil for missing paths, unlinks symlinks without deleting target contents, and recursively removes regular directory trees.
- `TestRemoveFileNoFollow`: Verifies `RemoveFileNoFollow` treats missing paths as no-ops, rejects empty, NUL, filesystem-root, and directory paths with `ErrInvalidPath`, refuses symlinks with `ErrSymlinkOrJunction` without touching targets, and deletes regular files while reporting removed byte size.
- `TestDirSizeNoFollow`: Verifies `DirSizeNoFollow` handles missing paths, rejects invalid paths and symlink roots, measures single files and nested directories without following child symlinks, and reports truncation when the entry cap is exceeded.

### internal/fsutil/safe_out_test.go

- `TestWriteFileSafelyForRepo`: Verifies safe repository-bounded output file writes rejecting traversal and symlinked destinations.

### internal/fsutil/walk_root_test.go

- `TestDefaultSkipDirsAndNormalizeLineEndings`: Verifies canonical default skip-directory matching in case-insensitive (`IsDefaultSkipDir`) versus exact-case (`IsDefaultSkipDirExact`) modes and lazy `NormalizeLineEndings` conversion across empty, `LF`, `CRLF`, lone `CR`, and mixed line-ending inputs.
- `TestWalkRepoBounded`: Verifies bounded repository walking via `filepath.WalkDir` honoring skip directories and traversal limits.
- `TestReadBudgetedRegularUTF8`: Verifies budgeted regular UTF-8 file reading using `os.Lstat` and `os.Open` checks.
- `TestWalkRepoBoundedExactMaxDirDepthBoundary`: Verifies `WalkRepoBounded` visits files at the exact maximum directory depth boundary while pruning deeper subdirectories.

### internal/gitutil/engines_test.go

- `TestPorcelainStatusAndParsers`: Verifies `ParsePorcelainZ`, `RunPorcelainStatusZ`, and porcelain filter helpers across renames, copies, staged/worktree modifications, untracked and ignored entries, subpath scoping, dirty-file collection, and worktree, HEAD, and dual-staged divergence classification.
- `TestSynthesizeUntrackedDiff`: Verifies `EscapeSyntheticDiffPath` and `os.Root`-contained `SynthesizeUntrackedDiff` across silent strict-UTF-8 and diagnostic modes, handling empty files, binary skipping, invalid UTF-8 replacement, symlink refusal, file-count and byte caps, and header path transforms.
- `TestDoublestarBlockedAndIgnoreGlobs`: Verifies `doublestar/v4`-backed pattern sanitization, linear-time unclosed-bracket handling, literal brace preservation, directory-only glob boundaries, POSIX suffix and ignore-glob matching, safe directory pruning without over-pruning, case-sensitivity options, and audit path pattern matching.
- `TestStagedHelpers`: Verifies shared git helpers covering `FormatSubpathScope`, `ToRepoRel`, exclude-pathspec and literal-pathspec chunking, `DiffChunkAccumulator`, and `StripTerminalControlsMultilineWithSplit`.
- `TestStripTerminalControlsMultilineWithSplitExactOffset`: Verifies `StripTerminalControlsMultilineWithSplit` adjusts split offsets accurately after stripping ANSI escape sequences.

### internal/gitutil/gitutil_test.go

- `TestGitRepoHelpersEndToEnd`: Verifies end-to-end git repository inspection helpers including top-level root, prefix, branch, HEAD, status, and diff execution.
- `TestRunGitWithLimitsOutputTooLarge`: Verifies that `RunGitWithLimits` aborts cleanly with an error when git output exceeds the configured byte limit, and verifies `NewLimitedBuffer` boundary capping, single exceed-callback invocation, zero-limit handling, and race-free concurrent reads and writes.
- `TestInferDefaultBranchIgnoresInvalidOriginHead`: Verifies that default-branch inference ignores malformed, option-like, or control-character `origin/HEAD` targets and falls back safely.
- `TestRunGitTimeoutAndWaitDelay`: Verifies context deadline enforcement and subprocess wait-delay termination for stalled git commands.
- `TestInferDefaultBranchMasterFallback`: Verifies fallback to `master` when `origin/HEAD` and `main` are absent.
- `TestValidateGitRefRejectsOptionInjection`: Verifies rejection of leading-dash option-injection strings, whitespace, and control characters in git refs.
- `TestNormalizeBaseBranchNameRejectsInvalidRefs`: Verifies fail-closed base-branch normalization against crafted, option-like, dangling, and control-character refs.
- `TestCurrentBranchValidation`: Verifies fail-closed validation of option-like and control-character current branch names.
- `TestMatchBlockedStagedGlobs`: Verifies staged-file matching against default and custom blocked globs including negated allowlist rules and last-match-wins ordering.
- `TestBlockedStagedGlobEdgeCases`: Verifies edge cases in blocked staged glob matching including character classes, escapes, directory anchors, and path separators.
- `TestBlockedStagedGlobUnclosedBracketStressLinear`: Verifies linear-time glob matching without stalls on adversarial inputs containing unclosed character brackets.
- `TestBlockedGlobMatcherReuseParity`: Verifies that nil, zero-value, and blank `BlockedGlobMatcher` instances return false, and that repeated forward and reverse matching passes reuse internal buffers without leaking state while maintaining exact parity with `MatchesBlockedStagedGlob` and `MatchBlockedStagedGlobs`.
- `TestFormatGitErrDetailSanitizesSecretsURLsAndANSI`: Verifies that `gitutil` error sanitization redacts provider tokens, PEM private keys, and URL-embedded credentials while stripping ANSI/C1 escapes and control characters.
- `TestGitSubprocessErrorsSanitizeStderr`: Verifies that errors returned by `gitutil` subprocess helpers sanitize and redact secrets, URL credentials, and terminal escapes echoed in git stderr.
- `TestSanitizeGitErrTextPlaceholderTokenParity`: Verifies parity between `gitutil` and `prescreens` placeholder-token filtering so high-entropy secrets containing placeholder substrings are still redacted while genuinely synthetic placeholders remain untouched.
- `TestStripTerminalControlsSingleLineAndFastPath`: Verifies single-line versus multiline terminal-control stripping, ANSI/OSC/BiDi removal, invalid-UTF-8 replacement, and clean-input fast-path preservation.
- `TestGitRepoHelpersFailClosedOnCancelledCtxAndMissingGit`: Verifies `gitutil.RepoRoot`, `InferDefaultBranch`, and `NormalizeBaseBranchName` fail closed on cancelled contexts and missing git executables rather than falling back.
- `TestResolveGitExecutableCacheAndPathInvalidation`: Verifies `ResolveGitExecutable` caches lookups across repeated calls, invalidates on `PATH` and `PATHEXT` changes, avoids caching missing-executable errors, bounds cache growth, and remains race-free under concurrent access.
- `TestRepoRootAndInferDefaultBranchPureFSFastPaths`: Verifies `RepoRoot` and `InferDefaultBranch` resolve standard repos, nested subdirectories, linked worktrees, bare repos, non-git directories, and valid dangling `origin/HEAD` symrefs without spawning git subprocesses, fail closed on cancelled contexts, and fall back to git for `.git` directories, invalid dot-prefixed `origin/HEAD` refs, and `GIT_DIR` or `GIT_WORK_TREE` overrides.
- `TestListLinkedWorktreesPureFS`: Verifies `ListLinkedWorktreesPureFS` returns empty results for non-git directories and repos without worktrees, parses active relative-`gitdir`, missing locked detached-`HEAD`, and malformed worktree admin entries, and skips non-directory files and symlinked entries.

### internal/gitutil/worktree_test.go

- `TestResolveGitControlDirsPureFS_StandardRepo`: Verifies pure-filesystem git control directory resolution on a standard repository root and nested subdirectory returns an empty common dir.
- `TestResolveGitControlDirsPureFS_LinkedWorktreeAndMonorepoSubproject`: Verifies pure-filesystem resolution follows linked worktree gitdir and commondir pointers cleanly including monorepo sub-projects inside worktrees.
- `TestResolveGitControlDirsPureFS_RelativeGitdirPointer`: Verifies pure-filesystem resolution resolves relative gitdir pointer files against the enclosing working tree.
- `TestResolveGitControlDirsPureFS_SubmoduleHasEmptyCommonDir`: Verifies submodules without a commondir file retain an empty common dir so external state remains isolated.
- `TestResolveGitControlDirsPureFS_NonGitAndEmpty`: Verifies non-git directories and empty paths return empty git control directory metadata without error.
- `TestReadBoundedGitPointerLine`: Verifies bounded reading of git pointer lines trims trailing whitespace while rejecting empty, multiline, and oversized payloads.
- `TestResolveGitControlDirsPureFSRelativeStartDir`: Verifies `ResolveGitControlDirsPureFS` resolves relative start directories before walking upward for git control directories.

### internal/harnesses/harnesses_test.go

- `TestCanonicalSpecsMatchConfigValidHarnessesAndMetadata`: Verifies that canonical harness specifications align with `config.ValidHarnesses` and carry complete metadata.
- `TestRepoManagedTargetsDefaultAndDeduplication`: Verifies default multi-harness repository targeting, shared `AGENTS.md` deduplication under Antigravity's byte cap, and legacy Junie omission.
- `TestRepoManagedTargetsGeminiDeduplicationAndJunieLegacy`: Verifies Antigravity/Gemini `GEMINI.md` deduplication with cap retention and opt-in legacy `.junie/guidelines.md` generation.
- `TestResolvePathsCrossOSAndHermesHome`: Verifies cross-OS global rule and skill path resolution honoring `$XDG_CONFIG_HOME`, `%APPDATA%`, and `$HERMES_HOME`.
- `TestResolvePathsAmbientEnvContainedInCustomHomeOnly`: Verifies that ambient environment overrides pointing outside an explicit custom home directory are ignored while in-home overrides are honored.
- `TestDetectGlobalHarnessesRespectsXDGAppDataHermesAndNeverCreatesDirs`: Verifies installed harness auto-detection across environment overrides without creating directories on disk.
- `TestDetectGlobalHarnessesDisambiguatesGeminiAndWindsurfDualRoots`: Verifies disambiguation of Antigravity versus Gemini CLI markers under `~/.gemini` and dual Windsurf config roots.
- `TestResolveSpecPathsPlatformNormalization`: Verifies harness spec path resolution delegates Windows and `win32` platform normalization to `fsutil.IsWindowsPlatform`.
- `TestHarnessesCrossOSPlatformDispatchAndEqualResolvedPath`: Verifies `opencode` and `hermes` path resolution under simulated Linux rejects Windows drive paths on POSIX hosts, accepts valid Windows-host absolute paths while rejecting malformed or non-absolute paths on Windows hosts, accepts POSIX absolute paths and rejects POSIX paths under simulated Windows on all hosts, and dispatches `equalResolvedPath` case-insensitively on simulated Windows.

### internal/hooks/compact_test.go

- `TestHooksCompactReminderHardeningRegressions`: Verifies `BuildCompactReminder` `hookSpecificOutput` envelope emission, non-mutating deep-copy secret redaction without HTML escaping, Excluded Mode omission, untrusted branch and event ANSI/newline/BiDi sanitization with CommonMark dynamic backtick fencing, and zero-git-spawn Global Mode `InstallHarnessHooks` and `CheckHarnessHooks` execution via `SkipGitContext`.
- `TestCompactReminderModelRoutingCoordinatorAndHarnessFilter`: Verifies `BuildCompactReminder` includes routing policy, coordinator skill path, coordinator recommendation, and `--harness`-filtered `tier_map` in structured and Markdown output, escalates the coordinator recommendation when a sweep freeze is active, fails closed on blank `MALDREK_HARNESS` overrides, and remains silent in `ModeExcluded`.
- `TestCompactReminderCoordinatorFailClosed`: Verifies `BuildCompactReminder` fails closed without falling back to an installed coordinator skill when a Project Mode repo coordinator fails Gate E anti-poisoning validation, declares a mismatched domain, falls below its minimum tier/effort floor, or targets an external symlink.
- `TestBatch2AHarnessSessionStartAndMatchers`: Verifies Turn-zero `SessionStart` empty matchers and `--harness` flags across `claude`, `factory`, and other harness lifecycle hook specs, plus subagent spawn tool coverage in `gemini` and `kiro` tool hook matchers.
- `TestBatch2ACompactReminderProfileActionsAndHints`: Verifies profile-calibrated `Coordinator Action` guidance, Turn-zero Hard Ban reminder wording, conditional `tier_map` and coordinator skill onboarding hints, and `Coordinator Tier Map Models` rendering when `tier_map` is configured.
- `TestCompactReminder_CoordinatorModelRoutingActionMatrix`: Verifies `BuildCompactReminder` renders profile-calibrated `Coordinator Action` guidance for `coordinator_model_routing` across `off`, `auto`, and `advisory` under `light`, `standard`, and `strict` profiles, omitting the action line when `off`.
- `TestBuildCompactReminder_KeptSecurityFindingsEscalation`: Verifies `BuildCompactReminder` escalates `coordinator_recommendation` under `standard` profile when a pending sweep receipt has a failed `security-audit` pass or when `docs/findings.md` holds a kept security finding even without open non-security count.
- `TestBuildCompactReminder_ArchitectSpecReinjection`: Verifies `hooks compact-reminder` re-injects active branch Architect Spec metadata and `architect_handoff` mode with secret redaction, clean absent-spec hints, excluded-mode suppression, and non-git pass-through.
- `TestCompactReminderCoordinatorHintConfigDriven`: Verifies compact-reminder optional coordinator skill hints are gated on config-driven acknowledgment and workflow state settings rather than hardcoded profile names.
- `TestCompactReminderCoordinatorHonorsTierMapAndStrictEnforcement`: Verifies `compact-reminder` coordinator recommendations derive strict enforcement escalation from active workflow/model-floor config keys and honor configured `tier_map` entries.
- `TestCompactReminderLockedBaseRefAndUnresolvableFallback`: Verifies compaction reminders consult the locked branch workflow base ref when no explicit base override is supplied and fall back cleanly to the configured default branch when the locked base ref is unresolvable.
- `TestCompactReminderStateMachineOffAndCaseInsensitiveHEAD`: Verifies `compact-reminder` omits workflow state directives when `workflow.state_machine` is off and handles case-insensitive `HEAD` detection cleanly.
- `TestHooksCompactReminderUpdateNotice`: Verifies `BuildCompactReminder` emits a single formatted `Update Available` bullet and JSON `update_notice` field on `SessionStart` (handling missing URL/command gracefully and omitting nil or blank releases) while never invoking `UpdateNoticeChecker` on `PreCompact` or `PreInvocation`.

### internal/hooks/compaction_test.go

- `TestCompactionCoordinatorLedgerCRUDMergeReplaceClearAndPerms`: Verifies Coordinator compaction ledger creation outside the repository with private file permissions, deduplicating merge updates, field replacement, and idempotent clear removal.
- `TestCompactionSubagentPassivePersistenceAllowDenyAndRequireSkillsFalse`: Verifies that passive subagent compaction ledgers persist on allowed spawns (including allow-once grants and configurations with specialist binding disabled) and never persist on denied spawns.
- `TestCompactionTTLPruningAndSubagentCap`: Verifies lazy TTL expiration of stale subagent ledgers, idempotency cursors, and expired coordinator ledgers, plus active subagent entry count capping while preserving fresh records.
- `TestCompactionSecretRedactionAcrossAllSurfaces`: Verifies defense-in-depth secret redaction across stored ledger JSON and Markdown files, `MarshalJSON`, Antigravity `PreInvocation` wire output, and `BuildCompactReminder` output.
- `TestCompactionBoundedTailDetectionCoalescingAndIdempotency`: Verifies bounded tail reading on oversized transcripts with malformed lines, `CHECKPOINT` and `PLANNER_RESPONSE` token-drop compaction detection, checkpoint/token-drop coalescing, strict Antigravity protojson output keys, and cursor-backed idempotency.
- `TestCompactionSubagentCorrelationTruncationAndUnregisteredEnvelope`: Verifies subagent transcript correlation via sibling full transcripts and truncated prefix plus sender fallback, cursor fast-path caching, and ensuring unregistered subagent envelopes never claim Coordinator authority.
- `TestCompactionSilentSkipsExcludedNonGitGlobalCorruptSymlinkAndEnvDisable`: Verifies silent pass-through and fail-open behavior under the compaction disable environment variable, Excluded Mode, non-git Global Mode, and missing, corrupt, or symlinked transcript paths.
- `TestCompactionNativePreCompactReminderAndD8PluginDedup`: Verifies that native compaction reminder harnesses surface persisted Coordinator ledgers and that plugin-aware Antigravity deduplication strips duplicate managed hook groups from user hooks config while preserving custom user hooks.
- `TestCompactionReadTranscriptInitialPromptFallbackAndPrelude`: Verifies that an oversized unparseable full transcript falls back to the sibling compact transcript, that non-message system entries and prelude lines are skipped before both Coordinator input and Subagent message envelopes, and that exhausting the bounded head line limit fails cleanly.
- `TestCompactionSubagentIsolationNoCoordinatorFallback`: Verifies that neither compact reminder building nor compaction checks fall back to the Coordinator ledger when an agent type is set or an unregistered subagent message envelope is detected.
- `TestCompactionSubagentInlineAnchorLongBacktickFenceBudget`: Verifies that prompts containing long backtick runs stay within the inline subagent anchor budget with balanced opening and closing fences and keep recovery steps strictly outside the closing fence.
- `TestCompactionStoreErrorsRedactSecrets`: Verifies that compaction store directory creation, bounded file reads, and atomic writes redact embedded secret tokens from returned error messages while preserving standard error sentinels.
- `TestCompactionGlobalModeHotPathZeroGitSubprocess`: Verifies that Global Mode task persistence, snapshot synchronization, initial-turn compaction checks, subagent spawn and message persistence, and non-compacted compaction checks succeed without executing git subprocesses while compacted Coordinator reminders still hydrate the Coordinator ledger when git is available.
- `TestCompactionPrunePrefixPartitionAndCursorCap`: Verifies that compaction store pruning partitions subagent, cursor, and coordinator entries by prefix before applying retention windows and entry caps so cursors never mask subagents, while skipping symlinks.
- `TestCompactionSwarmBatchPersistence`: Verifies that multi-worker swarm batch spawns persist separate subagent ledgers with auto-detected harness metadata.
- `TestCompactionSubagentAutoDetectedHarness`: Verifies that auto-detected stdin format populates the persisted subagent ledger harness field when no explicit format option is supplied.
- `TestCompactionCoordinatorAutoHydratePreservesExplicitFields`: Verifies that pure-filesystem Coordinator snapshot synchronization hydrates live workflow state, Architect Spec metadata, freeze state, sweep pass status, tier-map domain overrides, and observed spawn entries without executing git subprocesses while preserving explicit Coordinator goal, decisions, constraints, lanes, milestones, notes, and creation timestamp verbatim.
- `TestCompactionCoordinatorInlineAnchorInvariantsSurviveTruncation`: Verifies that oversized dynamic Coordinator ledger fields truncate cleanly within the inline anchor budget while retaining missing-pass status and all Standing Coordinator Invariants verbatim, and that compact reminders still emit Standing Coordinator Invariants when the compaction hook disable environment variable is set.
- `TestCompactionPreInvocationDynamicTurnEvolutionAndZeroWriteFastPath`: Verifies that initial-turn pre-invocation updates append bounded secret-redacted user directives and auto-seed an empty goal without clobbering an explicit goal, skip disk writes for unchanged input or non-initial invocations, and ignore subagent turns across agent type, message envelope, and correlated cursor guards.
- `TestCompactionAdhocSendMessageCoordinatorAndSubagentReanchor`: Verifies that allowed Coordinator-to-subagent messaging updates both Coordinator ad-hoc message history and private redacted recipient follow-up ledgers, skips subagent-to-Coordinator replies and disabled or single-agent modes, enforces follow-up retention and entry caps during pruning, and surfaces follow-up directives on matched and unregistered subagent compaction without leaking the Coordinator ledger.
- `TestCompactionObservedLanesDedupEffortAndCap`: Verifies that observed worker lanes merge live spawn ledger entries with recorded spawn-log rows, upgrade matching bare rows with ledger references without duplicates, retain effort and role metadata, and enforce the bounded recent-lane cap.
- `TestCompactionCoordinatorMultiSessionHandoffAndSessionIDFallback`: Verifies multi-session Coordinator conversation handoff across compact reminders, session-identifier fallback, initial-turn pre-invocation, and subagent spawns while preserving explicit fields, skipping subagent replies and peer messages, shielding known Coordinator conversations from stray follow-up records, and preventing unregistered subagents carrying follow-up records from capturing turns or overwriting Coordinator state.
- `TestCompactionObservedLanesMultiWordModelAndParallelSameSecond`: Verifies that fixed-key observed-lane deduplication keeps multi-word model names distinct within the same timestamp second, retains parallel same-second workers with distinct ledger identifiers, and upgrades bare spawn-log entries in place without duplication.
- `TestCompactionInlineTailBudgetPriorityTruncationAndNoDanglingHeaders`: Verifies valid UTF-8 truncation fallback and absence of dangling section headers in subagent follow-up blocks and Coordinator inline anchors, priority ordering placing milestones ahead of ad-hoc subagent messages and observed worker spawns, bounded inline spawn capping while full Markdown retains all recorded lanes, and preservation of standing Coordinator invariants.
- `TestCompactionReadRegularDirEntryAndSinglePrune`: Verifies directory-entry regular-file reads reject symlinks and redact oversized file paths, prompt-based subagent matching skips symlinked entries and matches regular siblings, and allowed ad-hoc subagent messaging updates both Coordinator and recipient follow-up records while pruning expired ledger entries in a single pass.
- `TestCompactionNonLeadAntigravityLeadIsolationAndSessionStart`: Verifies uniform non-lead Antigravity isolation under both primary and legacy lead conversation-identifier environment variables across session-start compact reminders and compacted plain-user transcript checks without leaking or overwriting Coordinator state, while preserving Coordinator-to-subagent follow-up delivery and single-session fallback when unset.
- `TestAntigravityUnsetEnvSessionStartPreservesConversationID`: Verifies that unset-environment Antigravity session-start reminders render the Coordinator inline anchor without seeding an empty or overwriting an existing Coordinator conversation identifier, while pre-compact, pre-invocation, and verified subagent-spawn events continue to seed and refresh it.
- `TestPersistAllowedSubagentLedgersUnverifiedCallerKeepsEmptyConversationID`: Verifies that persisting subagent ledgers from unverified callers—explicit agent types, known subagent cursors, or non-lead Antigravity sessions—leaves an empty Coordinator conversation identifier unset while still recording the subagent ledger and observed lane.
- `TestPersistAllowedSubagentMessageSkipsCoordinatorRecipientCursor`: Verifies that allowed subagent message persistence skips appending ad-hoc messages and creating follow-up files when the recipient cursor already belongs to the Coordinator role, even if the Coordinator conversation identifier is empty.
- `TestCoordinatorInlineAnchorFullBudgetNoStarvation`: Verifies that under a full-budget Coordinator ledger containing maximum directives, ad-hoc messages, milestones, and observed spawns, the inline anchor stays within its byte limit, retains standing invariants, orders milestones before ad-hoc messages and spawns, keeps the newest capped directives and ad-hoc messages inline, emits a truncation pointer, and preserves the full untruncated history in the markdown ledger.

### internal/hooks/git_run_test.go

- `TestHooksGitRunHardeningRegressions`: Verifies fail-closed `pre-push` handling on empty or nil stdin, `PRE_COMMIT_*` environment fallback, genuine delete/tag-only pass-through, multi-ref duplicate-SHA reporting, `pre-push` committed-HEAD enforcement for `blocked_new_globs` when masked by uncommitted working-tree reverts or deletions, single-pass `--no-renames` `pre-commit` move detection for `repo_sync`, `protected_files`, and `blocked_staged_globs`, zero-git-spawn `commit-msg` fast paths, and delegated `fix_verify_receipt` integrity enforcement (schema version, tree hash, Hard Ban attribution, and last-write-wins semantics).
- `TestGitHooksRunRollingReleaseBaseRefOverride`: Verifies `MALDREK_BASE_REF` and `--base` handling across `pre-commit`, `pre-push`, and `commit-msg` on rolling-release branches while preserving `default_branch` and `default_branch_push` enforcement on `git.default_branch`, keeping staged `protected_files` blocking active, and failing closed on invalid, nonexistent, or self-referential base refs.
- `TestPreCommitAutoFixVerifyReceiptProfiles`: Verifies profile-scaled `fix_verify_receipt` pre-commit hook enforcement when an open-findings receipt exists (`light` skipped, `standard` advisory warning escalated via `MALDREK_REQUIRE_FIX_VERIFY`, and `strict` fail-closed blocking bypassed by `MALDREK_SKIP_FIX_VERIFY` or a distinct-triager `--pre-commit --pass fix-verify` stamp).
- `TestRunGitHook_PreCommitFixVerifyFailClosedSEC1`: Verifies fail-closed `pre-commit` `fix_verify_receipt` handling on corrupt JSON, wrong schema version, mismatched non-exempt tree hash, oversized receipts, symlinked receipt files, corrupt spawn logs, and tampered negative finding counts across `strict` (blocking unless `MALDREK_SKIP_FIX_VERIFY` is enabled) and `standard` (warning unless escalated via `MALDREK_REQUIRE_FIX_VERIFY`) profiles, while confirming that a benign absent initial receipt skips cleanly.
- `TestMergeBaseExecFailureFailsClosedAndUnrelatedHistoryFallsBack`: Verifies `merge-base` execution failures fail closed in hooks and compact-reminder while preserving unrelated-history fallback semantics.
- `TestPreCommitFixVerifySkipsDirectMergeOnDefaultBranch`: Verifies native `pre-commit` skips `fix_verify_receipt` inspection on direct-merge commits targeting the default branch when no explicit base override is set.
- `TestPrePushSweepReceiptAllowsPushingFeatureBranchFromMain`: Verifies native `pre-push` passes the pushed branch as target branch when verifying a feature branch receipt from a checked-out default branch.
- `TestPrePushLocalDefaultBranchSweepAndFindingsParity`: Verifies native `pre-push` skips sweep-receipt and findings-hygiene enforcement for `direct-merge` default-branch pushes via `isDirectMergeDefaultBranchPush` alongside `metaBySHA` across `pre-push` sweep and findings checks so same-commit feature-branch pushes remain enforced.
- `TestPrePushDefaultToFeatureBypassAndMultiRefKeyIsolation`: Verifies native `pre-push` denies default-to-feature cross-branch pushes without bypassing sweep, findings, or workflow gates while deferring matching default-to-default pushes.
- `TestPrePushPreCommitEnvUnsetLocalBranchFailClosed`: Verifies `resolvePrePushUpdates` handles unset `PRE_COMMIT_LOCAL_BRANCH` cleanly by falling back to the resolved remote ref for standard pre-commit hook environments.
- `TestPreCommitFixVerifyTriggeredByWorkflowRoundOrS5`: Verifies native `pre-commit` enforces fix-verification receipt checks when workflow state indicates rework rounds, failed in-loop tasks, or the fix-verification phase even if the previous receipt was clean, while still honoring explicit skip and off settings.
- `TestHasNonExemptStagedFilesGlobalModeZeroExempt`: Verifies `hasNonExemptStagedFiles` treats zero staged files as exempt in Global Mode even when exempt review file patterns are populated.
- `TestCheckPreCommitFixVerifyReceiptSkipShortCircuitsEarly`: Verifies `pre-commit` fix-verification receipt checking exits early without running unnecessary work when skipped via configuration or environment override.
- `TestCheckPrePushSweepReceiptAdvisoryAllFailureReturns`: Verifies `pre-push` sweep-receipt verification returns non-blocking advisory warnings across all failure reasons when `workflow.sweep_gate` is set to advisory mode.
- `TestCheckPrePushFindingsHygieneLazyMetaWhenSweepGateOff`: Verifies `pre-push` findings-hygiene checks lazily resolve branch metadata when `workflow.sweep_gate` is disabled.
- `TestPrePushWorkflowLockedBaseRefFallback`: Verifies `pre-push` workflow checks fall back to the workflow's locked base ref when no explicit base override is provided.
- `TestPrePushCheckBarUsesWorkflowBaseRefFallback`: Verifies `pre-push` `check_bar` falls back to the active branch workflow's validated base ref when no explicit base override is set so rolling-release branches with protected-file edits ahead of the default branch push cleanly while falling back to the default branch when workflow state is absent or disabled.
- `TestPrePushWorkflowStateBaseRefAndCaseInsensitiveMetaKey`: Verifies `checkPrePushWorkflowState` honors explicit `diffBase` overrides with exact failure detail substrings, rejects corrupt stored `BaseRef` values in `readWorkflowStatePureFS`, falls back to `diffBase` when a valid persisted state's `BaseRef` matches the pushed branch (failing on stale hash and passing on matching live hash), and matches case-insensitive `metaBySHA` composite keys symmetrically.
- `TestPreCommitAndPrePushDeduplicatedHotPaths`: Verifies `validateExplicitBaseBranchWithBranch` normalizes base branches and rejects self-referential branches using a pre-resolved branch name, `RunGitHook` in `pre-commit` executes `secret_scan` once while keeping `check_bar` green, `checkPreCommitFixVerifyReceiptWithPreResolved` skips initial-round checks and fails closed on later rounds without redundant verification, and `RunGitHook` in `pre-push` reuses pre-resolved branch and lazy committed-diff state.
- `TestPrePushHookFindingsHygieneRealCasesOnly`: Verifies `pre-push` `findings_hygiene` blocks pushed committed ledgers whose active non-dropped findings lack provenance when `bar.real_cases_only` is enabled and passes when provenance or guard invariants are present.

### internal/hooks/guard_antigravity_test.go

- `TestFormatCursorGuardOutputPreToolUseAdditionalContext`: Verifies Cursor `PreToolUse` guard wire output preserves `additionalContext` advisories cleanly.
- `TestEvaluateWorkflowStateS6CodingBlockedAndS5StageAllowed`: Verifies workflow state gating blocks coding mutations in the checkpoint phase while permitting standalone staging in the fix-verification phase.
- `TestCheckWorkflowDeliveryGateSweepGateModesAndHelpers`: Verifies delivery-gate behavior across configured sweep-gate modes and supporting workflow helper paths.
- `TestEvaluateStopHookActiveFreezeStateless`: Verifies the stateless `Stop` hook emits continuation reminders strictly when an active freeze is set and writes zero latch files.
- `TestEvaluateStopHookSubagentEarlyAllowUnderActiveFreeze`: Verifies `evaluateStopHook` returns allow early for subagent Stop events under an active freeze while keeping lead Stop reminders active.
- `TestEvaluateStopHookAntigravityUnsetLeadIDAllowsUnderFreeze`: Verifies Antigravity `Stop` allows cleanly under an active freeze when `MALDREK_LEAD_CONVERSATION_ID` is unset while returning continue when it matches the active lead conversation ID.

### internal/hooks/guard_test.go

- `TestHooksGuardHardeningRegressions`: Verifies `EvaluateGuard` enforces shell and git safety rules (backgrounding, subshells, command substitutions, redirections, fail-closed `LangBash` parse limits, and mutating subcommand flag precedence), cross-session `git_hook_bypass` blocking (`--no-verify` and `-n`), Lead Hard Ban and active-freeze enforcement on mutating `maldrek` workflow commands (`sync`, `init`, `scaffold-ci`, `findings`, `check-tests --scaffold --write`) and `gh pr` commands (while permitting `--dry-run`, `--check`, and `--help`), subdirectory `cwd`, Global Mode `.git` root freeze resolution, case-folded prefix and Windows drive/root-relative containment, fail-closed NUL/symlink-loop handling, non-destructive multi-rule `allow-once` token preservation, and zero-git-spawn Global and Excluded Mode evaluation.
- `TestGuardSubagentSpawnBindingAndCitation`: Verifies `EvaluateGuard` enforces specialist `SKILL.md` path and `Loaded skill:` citation binding on `PreToolUse` subagent-spawning tool calls (`Agent`, `Task`, `invoke_subagent`)—including built-in read-only `research`, `Explore`, and `Plan` subagents—under delegating orchestration modes (with single-use `allow-once --action all` override and clean pass in `single-agent` or Excluded Mode), and verifies `PostToolUse` `Loaded skill:` citation checking on subagent responses.
- `TestGuardAntigravityProtojsonAndStopHook`: Verifies Antigravity wire-format auto-detection and `--format antigravity` strict protojson output on allow, deny, `SessionStart` compact reminders, and `Stop` active-freeze continuation reminders (requiring matching `MALDREK_LEAD_CONVERSATION_ID` for lead continue and allowing cleanly when unset), alongside `swarm` subagent-spawn specialist binding with real regular-file `SKILL.md` verification.
- `TestGuardBlockedNewGlobsPreToolUse`: Verifies `EvaluateGuard` enforces `bar.blocked_new_globs` on `PreToolUse` file-write tool calls, denying newly created paths matching blocked globs while allowing edits to existing files, negated allowlist paths, single-use `allow-once` overrides, and Global Mode skips, while failing closed on missing roots, non-directory ancestors, regular-file directory probes, symlink escapes, and relative, absolute, tilde, subdir-`Cwd`, and simulated Windows drive/root-relative `..` paths, with case-insensitive deduplication and multi-rule deny wording.
- `TestGuardSubagentDomainMismatch`: Verifies `EvaluateGuard` enforces `subagent_domain_mismatch` on `PreToolUse` subagent-spawning tool calls (`Agent`, `Task`, and sharded `swarm` `tasks`), including tri-state `subagent_authority_enforcement` (`enforce`, `advisory`, `off`) coverage on `git-workflow` mutating commands, denying `git-workflow`-bound prompts carrying content-mutating `maldrek` commands including `uninstall-repo` and nonexistent `skills --check` flags (across bare, path-qualified, Windows executable, leading-flag, chained, quoted, `=`-joined quoted flag-value, and explicit `=false` flag forms, UTF-8 case-folding prefixes, frontmatter `domain` overrides with ANSI/BiDi/malformed slug validation and fallback, external parent-directory fallbacks, and single-paragraph or template-placeholder `Loaded skill:` bindings) while allowing read-only, `init --detect`, `--dry-run`, `--check` (on `sync`/`scaffold-ci`), and help/version commands as well as `documentation` prompts referencing `git-workflow/SKILL.md`, denying multi-domain `Loaded skill:` bundling across prompts, `swarm` `tasks`, and multi-line placeholder `brief`/`prompt` bindings paired with `swarm` `tasks` or sibling prompt keys while permitting duplicate same-domain citations, honoring single-use `allow-once --action all`, `single-agent` mode, and valid Specialist Author prompts, rejecting symlinked `SKILL.md` targets and in-repo intermediate symlink containment bypasses, and enforcing fail-closed `Loaded skill:` path-check cap and combined prompt/task scan-byte cap handling while permitting bounded passive prose references and maintaining linear-time scanning on repeated `Loaded skill:` prefixes.
- `TestPreToolUseSubagentModelFloorGuard`: Verifies `EvaluateGuard` enforces `model_below_floor` on `PreToolUse` subagent calls when an explicit model's highest mapped tier falls below the bound specialist's floor, permits shared higher-tier models and explicit per-domain overrides without false positives, emits non-blocking advisories for omitted, `inherit`, or unmapped models, enforces the Specialist Author bootstrap floor before a skill exists on disk, honors `allow-once` overrides and `model_routing = "inherit"`, and guides unbound exploration subagents toward `researcher` and `architect` specialists.
- `TestBatch2AConfigAntiTamperAndEveryCommitPRReceipt`: Verifies unconditional `hooks guard` anti-tamper blocking on `.maldrek.local.toml` and user `config.toml` writes or shell redirects across all profiles without false positives on unrelated temp configs, plus `every-commit` PR creation/readiness/merge `sweep_receipt_unverified` blocking and `allow-once --action git-mutate` consumption.
- `TestBatch2AModelInheritBlockedOptionalTierMapAndSwarmWorkers`: Verifies profile-scaled `hooks guard` model routing enforcement across `light`, `standard`, and `strict` profiles with optional or partial `tier_map`, schema-less tool exemption, nested `swarm` worker validation, `model_inherit_blocked` and `model_below_floor` denials, and `allow-once --action model-inherit` consumption.
- `TestBatch2ASpecialistIntegritySubagentTypeAndWriteAuthority`: Verifies `hooks guard` specialist integrity checks including Gate A–E validation on `invalid_specialist_skill`, rejection of bundled `maldrek-*` skills as specialist bindings, `git-workflow` hook-installation authority boundaries, and `subagent_type` domain compatibility under `strict` profile.
- `TestEvaluateGuard_ObservedSpawnTelemetryEndToEndC5`: Verifies end-to-end observed spawn telemetry from `hooks guard` recording into `spawn_log.json` through `sweepreceipt.StampPass` cross-verification, rejecting mismatched stamped effort while accepting matching effort.
- `TestEvaluateGuard_ArchitectSpecAdvisoryAndLeadSafeSpecCLI`: Verifies `hooks guard` permits external-state `maldrek spec` commands for Lead and `architect` sessions under Hard Ban #1 and active freezes, rejects in-repo `--home` tampering, enforces `architect_spec_missing` across `standard`, `strict`, and Global Mode coding spawns while exempting genuine runtime `research`/`Explore` subagents, stays silent for non-coding, disabled, or saved-spec states, and keeps trivial single-file `auto` coding-stack edits as non-blocking advisories.
- `TestGuardObservedSpawnsAllDomainsAndChainedEveryCommitPR`: Verifies observed subagent spawn telemetry records every permitted bound domain for downstream workflow task checks and that chained every-commit PR commands verify receipts for every distinct base ref.
- `TestGuardEveryCommitBaseRefMessageUnboundAndHasChdir`: Verifies every-commit PR receipt checks reject self-referential base refs, unbound mutating specialist spawns (`testing`, `prompt-engineering`, `debugger`, `specialist-author`) stay gated under workflow locks, and config anti-tamper checks fail closed on protected config targets.
- `TestGuardEveryCommitLiveBaseRefSovereigntyAndWinHasChdir`: Verifies every-commit PR receipt checks validate base refs statically (rejecting `HEAD`, leading-dash invalid refs, and local or `origin` self-matches via static base-ref validation) and keep `workflow.sweep_gate` and `workflow.state_machine` enforcement sovereign with owner-terminal-only workflow override non-collapse across mode combinations.
- `TestGuardGHPRCreateHeadAndCrossOSHasChdir`: Verifies detached-HEAD `gh pr create --base` rejection across `hooks guard` checks.
- `TestEvaluateSubagentModelFloorMultiDomainEffectiveFloorTieBreak`: Verifies multi-domain subagent model floor tie-breaking ranks candidate domains using effective per-domain floors rather than raw blueprint defaults.
- `TestEvaluateSingleWorkerModelsEffectiveDomainFloorFrontmatter`: Verifies single-worker model validation validates bound skill frontmatter recommendations against effective domain floors (honoring floor enforcement mode and user per-domain tier-map overrides) rather than static blueprint defaults.
- `TestGuardShellRedirectReadAllowedAndWriteDenied`: Verifies shell redirect anti-tamper allows read-only redirects on config files while denying write-like redirects targeting protected config files.
- `TestGuardDecisionWireSchemaPreToolPostToolAndDenyOK`: Verifies guard decision wire schemas emit event-appropriate `hookSpecificOutput` payloads and mark deny decisions with `ok` set to false.
- `TestGuardAutoModeSubagentsActiveEnv`: Verifies `auto` orchestration mode honors `MALDREK_SUBAGENTS_ACTIVE` when determining whether subagents are active in `hooks guard`.
- `TestGuardClassifyStewardkitCommandFixes`: Verifies `classifyStewardkitCommand` parses `skills promote` `--repo` flags and distinguishes `scaffold-ci --check`, repo-level `hooks harness install`, cache/global skill promotions, `nits resolve` positionals, and Global Mode `findings`/`nits` commands accurately.
- `TestGuardGitForceMirrorShortFlagClusterAndConfigMutators`: Verifies git safety guards catch `--mirror` force-pushes and mutating `git config` invocations.
- `TestGuardCustomRepoSpecialistDomainSlug`: Verifies `extractRepoSpecialistDomain` accepts valid custom repo specialist domain slugs rather than restricting to canonical domains only.
- `TestGuardCanonicalLanguageRegistryParity`: Verifies `hooks guard` code-extension classification derives from the canonical language and companion-format registries with full parity.
- `TestLegacyConfigAntiTamperAndDiagnostics`: Denies `maldrek init` against pre-migration `.stewardkit.toml` repos with a diagnostic naming the legacy config file and includes `.stewardkit.toml` in pre-commit repo-sync enforcement.
- `TestGuardAllowsLeadCompactionCommandsAndBlocksInRepoHome`: Verifies that the Lead is permitted to run `maldrek hooks persist-task` and `maldrek hooks check-compaction` under Hard Ban and active freeze while denying invocations that point `--home` inside the repository.
- `TestHooksGuardCleanCommandRules`: Verifies `hooks guard` allows `maldrek clean` and `--dry-run` for the Lead and `git-workflow` outside freeze, denies unsafe `--temp-path` targets pointing at `.git/hooks` (`git_hook_bypass`) or protected `docs/intent.md` (`protected_files`), and during `active_freeze` denies mutating `maldrek clean` while allowing `--dry-run`.
- `TestHooksGuardCleanTempPathConfigAntiTamper`: Verifies `hooks guard` denies mutating `maldrek clean --temp-path` targeting project, local, legacy, or user config files/directories and relative root paths (`git_hook_bypass`) across Lead, `git-workflow`, `systems-cli`, and `single-agent` sessions before consuming any `allow-once` token, while keeping `--dry-run` and safe scratch invocations allowed.
- `TestParseStewardkitCommandFindingsFlags`: Verifies `parseStewardkitCommand` consumes `maldrek findings` value flags (`--bar`, `--branch-status`, `--real-case`, `--guard-invariant`, `--merge-commit`, and `--keep-recent`) in both space-separated and `=` forms without leaking values into positional arguments or `repoArg`.

### internal/hooks/guard_workflow_test.go

- `TestThreeTOMLAntiTamperAndCommandSplit`: Verifies unconditional anti-tamper protection across shared, local, and user config files alongside command-split blocking of mutating user-config and existing-repo init calls while permitting first-time init, additive backfill, and read-only commands.
- `TestWorkflowStateMachinePreToolUseDefenses`: Verifies PreToolUse workflow gating blocks missing plans, discovery-mode edits, locked implementation edits, and wrong-phase mutations.
- `TestUserDomainModelOverrideSovereignty`: Verifies explicit user tier-map domain overrides authorize configured models at spawn time while still rejecting unlisted weaker models under enforce mode.
- `TestConfigDrivenArchitectGateInLightProfile`: Verifies explicit architect handoff configuration activates spec gating even when profile is set to light.
- `TestGitRunWorkflowStateDefense9`: Verifies native git hooks reject missing workflow state on `pre-commit` and reject missing or stale `BoundTreeHash` values on `pre-push` across hookless and single-agent workflows.
- `TestCompactReminderWorkflowStateAndJSON`: Verifies compact-reminder attaches redacted workflow state metadata and feeds planning and round signals into coordinator recommendations.
- `TestGuardInitEmptyTargetRootAndShellConfigTamper`: Verifies anti-tamper guards fail closed when `maldrek init` omits a target root and block shell commands targeting shared project configuration alongside local and user configuration files.
- `TestGuardAllowAgentAllowOnceAndMixedActionResolution`: Verifies `hygiene.allow_agent_allow_once` blocks every agent allow-once call when disabled, permits omitted, wildcard, and non-owner-only actions while still blocking owner-only `workflow-override` when enabled, and prevents mixed required-action lists from collapsing owner-only actions into wildcard tokens.
- `TestHooksPreCommitAndPrePushWorkflowHardening`: Verifies pre-commit and pre-push workflow checks reject empty tree hashes, locked or post-sweep non-exempt commits, and resolve explicit source-to-destination push refspecs.
- `TestGuardWorkflowStoreSymlinkAndCorruptState`: Verifies pure-filesystem workflow reads reject symlinked workflow directories or files and fail closed on corrupt workflow state payloads.
- `TestGuardWorkflowDomainsRepoWritesAndConfirmLatch`: Verifies locked workflow phases block mutating repository commands and mutating or unbound coding spawns while allowing exempt-only writes and non-mutating roles, across chained commands and positional repository arguments.
- `TestHooksCommitMsgFixVerifyModeSovereignty`: Verifies native `commit-msg` fix-verification enforcement follows `workflow.fix_verify_mode` rather than hardcoded profile names.
- `TestGuardPerCmdWritesDeliveryPrePushAndLockedS4`: Verifies opaque repo-writing `maldrek` commands paired with exempt targets fail closed, locked `S4` enforces implementation lock, and delivery and pre-push gates maintain parity across `state_machine` and `sweep_gate` modes, non-exempt tree hashes, `post_loop` tasks, and zero-change exits.
- `TestGuardDeliveryGateMissingWorkflowAndRunGitFailClosed`: Verifies `checkWorkflowDeliveryGate` fails closed on detached HEAD and missing branch workflow state while preserving the `state_machine = "off"` early return.
- `TestGuardWorkflowGlobalSubdirStoreNormalization`: Verifies pure-filesystem workflow store resolution normalizes a Global Mode subdirectory to its enclosing git root so external workflow state matches the root repository.
- `TestHooksWorkflowStateLocalDefaultBranchParityAndNegativeControls`: Verifies native `pre-push` and `pre-commit` workflow-state checks defer local default-branch updates under normalized default-branch names with per-update default-branch skip handling alongside `metaBySHA` for same-commit feature-branch pushes and negative controls.
- `TestWorkflowS4Round2S5StageVsCommitAndStopLatchDecoupling`: Verifies standalone staging stays allowed while edits, coding spawns, and commits are blocked in the fix-verification phase and commits are blocked in rework implementation under enforce mode.
- `TestWorkflowExemptPathIsolationPOSIXBackslashTraversalAndGlobalMode`: Verifies workflow exempt-path matching preserves literal backslashes on POSIX, rejects path traversal segments, leading slashes, and policy basenames, and grants zero exemptions in Global Mode.
- `TestWorkflowS10ExemptOnlyGitMutationsAndTreeMutatorBlocks`: Verifies delivery-phase git gating blocks working-tree and ref mutators and Global Mode commits while delegating exempt-only Project Mode `git add` and `commit` staging checks to native `pre-commit` on Git's real index.
- `TestWorkflowFailClosedS0UnknownPhasesLockedS4AndDeliveryPhase`: Verifies exhaustive phase switches fail closed on initial or unknown workflow phases across guard, pre-commit, and pre-push checks, enforce locked fix-phase staging and commit rules, and require the delivery phase for delivery gating.
- `TestWorkflowDeliveryGateSovereigntySplit`: Verifies `checkWorkflowDeliveryGate` and `checkEveryCommitPRReceiptWithAdvisory` isolate `state_machine`-owned and `sweep_gate`-owned delivery failures without short-circuiting across `advisory`, `enforce`, and `off` mode combinations, align `SWEPT_CLEAN`/`DELIVERABLE`/`DELIVERED` status parity and `workflow-override` unblocking, and skip sweep-owned checks on `zeroChangeExit` while preserving `state_machine` enforcement.
- `TestUninstallRepoRemoveConfigAntiTamper`: Verifies `hooks guard` denies `maldrek uninstall-repo --remove-config` and truthy flag variants (including chained commands) unconditionally before `allow-once` even when wildcard approval is active, while permitting false flag values, `--dry-run`, `--help`, and bare `uninstall-repo` for non-lead workers.
- `TestGuardAdvisoryAndRedactedCopySync`: Verifies guard decision advisories remain synchronized across redacted copies without losing warnings or exposing secrets.
- `TestSubagentMessageNonCodingDoesNotFallbackToBackend`: Verifies non-coding subagent message dispatches do not erroneously fall back to the backend coding domain for spec gating.
- `TestSubagentAuthorityEnforcementTriState`: Verifies `specialists.subagent_authority_enforcement` across `off`, `advisory`, and `enforce` states.
- `TestGitignoredLocalFileExemptionAndCdGitAdd`: Verifies pure-FS gitignored local-file exemption in `hooks guard` (while keeping config, `.git`, protected, and blocked-new paths guarded) and normal `cd subdir && git add` developer flows.
- `TestIsGitignoredLocalRelPathRootAnchoredSlashlessDirAndWorktreeExclude`: Verifies gitignore exemption honors root-anchored patterns, slashless directory descendants, and shared common-dir exclude files in linked git worktrees.
- `TestGitignoreEvalCacheMatchesUncachedAndReusesReads`: Verifies request-scoped `gitignoreEvalCache` matches uncached verdicts while reusing loaded ignore files across repeated checks.
- `TestCheckPreCommitWorkflowStatePreResolvedBranch`: Verifies `checkPreCommitWorkflowState` propagates threaded branch-lookup errors, fails closed with `workflow_detached_head` on empty detached branches, skips default branches, and reads workflow state for the supplied feature branch.

### internal/hooks/harness_install_test.go

- `TestSubagentStopCanonicalHookCommands`: Verifies canonical hook command generation and installation metadata across lifecycle-hook harnesses.
- `TestResolveHermesHomeOverrideCustomHomeIsolation`: Verifies `resolveHermesHomeOverride` isolates custom `--home` directories from ambient `HERMES_HOME` values outside the requested home root.

### internal/hooks/harness_parity_test.go

- `TestHarnessHookRegistryAndInstallCheckAll19Harnesses`: Verifies canonical hook-registry ordering, idempotent repo-level and user-level installation, drift checking, surgical comment-preserving Hermes YAML merging, Cline managed-script validation, fail-closed rejection with rationales for non-applicable harnesses, dotfiles-symlinked user-level parent preservation (including `$HERMES_HOME`), and symlink refusal across JSON, YAML, and script targets.
- `TestHarnessWireFormatsGuardAndCompactReminderParity`: Verifies wire-format validation, stdin payload auto-detection and normalization, `PreToolUse`, `PostToolUse`, and `Stop` guard evaluation, and wire-formatted guard and compaction-reminder output across every supported lifecycle-hook harness format.

### internal/hooks/hooks_test.go

- `TestGitHooksInstallStatusAndUninstall`: Verifies `InstallGitHooks`, `StatusGitHooks`, and `UninstallGitHooks` across initial missing detection, managed-shim installation and status reporting, custom-hook no-clobber protection and `--force` replacement, selective managed-only removal, Excluded Mode handling, and fail-closed symlinked hooks-directory rejection.
- `TestGitHooksRunPreCommitPrePushAndCommitMsg`: Verifies `RunGitHook` across `pre-commit` (default-branch protection with `MALDREK_ALLOW_DEFAULT_BRANCH`, `blocked_staged_globs`, `protected_files` with `MALDREK_ALLOW_PROTECTED`, redacted `secret_scan`, and `repo_sync` drift), `pre-push` (force-push blocking, default-branch push blocking under `pull-request`, sweep-receipt verification on `on-delivery`, exempt-only zero-change pass, and `every-commit` deferral), `commit-msg` (conflict-marker and machine-path blocking plus `MALDREK_REQUIRE_FIX_VERIFY` pre-commit `fix-verify` receipt enforcement), and silent Excluded Mode pass.
- `TestHooksGuardPreAndPostToolUse`: Verifies `EvaluateGuard` for `PreToolUse` (Lead-session repo file edit and mutating `git`/`gh pr` command denials with `hookSpecificOutput`, outside-repo and read-only allows, subagent and `single-agent` allows, single-use consumption and expiry of `allow-once` tokens, cross-session force-push, `protected_files`, and active-freeze enforcement, and silent Excluded Mode) and `PostToolUse` instant advisory `additionalContext` feedback for `docs.tests` figure leaks, invalid repo specialists, and `.maldrek.toml` sync drift.
- `TestHooksCompactReminderAndHarnessInstall`: Verifies `BuildCompactReminder` live workflow state assembly (branch, freeze status, receipt status, open findings, Hard Bans, and mandatory skill re-read paths) across Project, Global, and Excluded modes, alongside `InstallHarnessHooks` and `CheckHarnessHooks` non-clobbering `.claude/settings.json` merging, idempotent `up_to_date` checks, isolated user-level installation, unsupported-harness rejection, Excluded Mode handling, and fail-closed symlinked `.claude` directory rejection.
- `TestHooksJSONMarshalingRedactionAndNoEscape`: Verifies that every exported `internal/hooks` JSON marshaler emits non-null slice fields on zero values, disables HTML escaping for angle brackets and ampersands, and unconditionally redacts embedded secret tokens.

### internal/hooks/legacy_heal_test.go

- `TestIsLegacyInvocation`: Verifies `IsLegacyInvocation` matches case-insensitive `stewardkit` and `stewardkit.exe` basenames across directory prefixes while rejecting `maldrek`, empty, and unrelated command names.
- `TestHasLegacyUserArtifacts`: Verifies `HasLegacyUserArtifacts` returns false on clean homes and detects legacy user config, Antigravity plugin directories, and user-level hook configurations.
- `TestHealLegacyUserInstallation_DryRunAndFullHeal`: Verifies `HealLegacyUserInstallation` honors dry-run without modifying disk and performs full self-healing across legacy user config, state directory, JSON/YAML/script user-level hooks (preserving custom hooks), Antigravity plugin directory, legacy bundled `steward-*` skills (preserving custom user skills), and legacy global rule files.
- `TestHealLegacyAntigravityPluginDir_DuplicateRemovalRequiresMatchingName`: Verifies duplicate legacy Antigravity plugin directory removal only proceeds when `plugin.json` matches the legacy `stewardkit` plugin name, preserving unrelated custom directories.
- `TestHealLegacyGitHooks_RepoOnly`: Verifies `HealLegacyGitHooks` handles empty repository roots cleanly, honors dry-run without mutating disk, rewrites legacy managed `pre-commit` hook shims, and preserves custom user Git hooks.
- `TestHealLegacyBundledSkills_SymlinkUnlink`: Unlinks symlinked legacy bundled `steward-*` skill directories without following links to delete their targets.
- `TestHealLegacyAntigravityPluginDir_Symlinks`: Unlinks broken legacy Antigravity plugin symlinks, preserves live symlinks pointing to unrelated targets with a warning, and unlinks live symlinks to `stewardkit` targets without deleting target contents.
- `TestHealLegacyGlobalRules_PreservesFencedMarkers`: Preserves fenced legacy marker examples in global rules files while stripping standalone managed legacy marker blocks.
- `TestHasLegacyGitHooks_PureFSAndWorktree`: Detects legacy git hooks purely via filesystem resolution across standard repositories and linked worktrees without spawning git subprocesses.
- `TestHealLegacyRepoGitHooks_ModeExcluded`: Leaves git hooks untouched when the repository is excluded via `ModeExcluded`.

### internal/hygiene/hygiene_test.go

- `TestCleanStateBranchAndWorktreeProtection`: Verifies state cleanup prunes deleted and merged branch specs, workflows, and compaction entries while preserving active, default, and linked-worktree branches, detached coordinator state within TTL, and corrupt JSON files with warnings, matching dry-run predictions.
- `TestCleanCompactionTTLAndCaps`: Verifies compaction cleanup removes expired subagent and followup entries and trims oldest subagent ledgers exceeding the configured retention cap.
- `TestCleanSweepsReceiptsLocksAndActiveFreeze`: Verifies sweep cleanup preserves workflow-bound, fresh, and live-lock files, respects zero-TTL disabling for receipt expiry, removes stale `allow_once` locks, and skips state cleanup entirely during an active freeze.
- `TestCleanTempsAndValidationRejections`: Verifies explicit `--temp-path` validation fails closed before any deletion on empty, NUL, filesystem-root, home, repo-root, `.git`, tracked-file, and symlink paths, supports idempotent missing paths and untracked temp files, and automatic temp cleanup removes stale staging orphans and managed temp directories while keeping fresh staging files.
- `TestCleanModeExcludedAndGlobalNonGit`: Verifies Excluded Mode performs zero-I/O no-ops for both `Clean` and `InspectStateDiskUsage`, and non-git Global Mode skips branch pruning while still reaping expired compaction entries and stale locks.
- `TestInspectStateDiskUsageAndRedaction`: Verifies `InspectStateDiskUsage` aggregates sweep, spec, workflow, compaction, cache, and prunable byte totals and `CleanResult.MarshalJSON` redacts embedded secret tokens from warning messages.
- `TestCleanStateFailClosedProtectionAndCorruptMetadata`: Verifies `Clean` preserves and warns on corrupt spec, workflow, compaction, allow-once, and sweep-receipt metadata, protects the main worktree's checked-out branch when run from a linked worktree, skips receipt TTL pruning when `default_branch` is unresolvable while still reaping stale locks and expired allow-once tokens, and disables branch pruning with a warning if `git for-each-ref` fails.
- `TestCleanEmptyStateAndCacheFastPaths`: Verifies `InspectStateDiskUsage` and `Clean` complete with zero warnings and no `git` invocations when external state and cache are empty, while still failing closed on an explicit invalid `--base` reference.

### internal/hygiene/update_test.go

- `TestCheckUpdateHTTPOutcomes`: Verifies `CheckUpdate` detects newer stable releases, ignores equal or older releases, falls back to the canonical tag URL for unsafe or whitespace-containing `html_url` values, sends expected `Accept` and `User-Agent` headers, and populates install method and upgrade hints.
- `TestCheckUpdateBackoffPreservesPriorCache`: Verifies `CheckUpdate` preserves the last valid stable cached release while updating the backoff timestamp across HTTP error statuses, oversize bodies, malformed JSON, draft or prerelease responses, and invalid tag names.
- `TestCheckUpdateTimeoutBackoff`: Verifies `CheckUpdate` fails open without reporting an update on HTTP timeout and persists the `checked_at` backoff timestamp in the cache file.
- `TestCheckUpdateTTLCacheHitExpiryClockSkewAndUpgrade`: Verifies `CheckUpdate` hits the network on a cold cache, serves fresh cache hits without HTTP calls, clears update availability immediately after an upgrade, refetches on backward clock skew, and refetches after TTL expiry.
- `TestCheckUpdateAndInspectSkipConditions`: Verifies both `CheckUpdate` and `InspectCachedUpdate` skip with zero network or disk I/O in Excluded Mode, when disabled in config or via zero TTL, when `MALDREK_NO_UPDATE_CHECK` or `CI` is set, and on non-SemVer dev builds.
- `TestInspectCachedUpdateStrictlyReadOnly`: Verifies `InspectCachedUpdate` performs no network or write I/O on a cache miss and accurately reports cached newer releases with install-method detection on a cache hit.
- `TestDetectInstallMethodMatrix`: Verifies `DetectInstallMethod` classifies Homebrew (opt, symlinked Cellar, prefix, Linuxbrew), Go (cross-OS POSIX and Windows `GOPATH` separators, Windows `USERPROFILE` fallback, and home `go/bin`), Windows, and Unix install paths and returns non-empty upgrade commands.
- `TestUpdateCheckResultJSONRedactionAndNoEscape`: Verifies `UpdateCheckResult.MarshalJSON` redacts embedded secrets and disables HTML escaping.
- `TestCleanAndDiskUsageLeaveUpdateCacheUntouched`: Verifies `InspectStateDiskUsage` excludes the machine-global `update-check.json` file from reported usage and `Clean` leaves the update cache file intact.
- `TestSanitizeReleaseURLHardening`: Verifies `sanitizeReleaseURL` accepts canonical GitHub release URLs and falls back to the canonical tag URL for control or BiDi characters, Markdown/HTML/quote/backslash delimiters, userinfo, explicit ports, non-GitHub hosts, wrong repository paths, path traversal, and oversize URLs.
- `TestUpdateCheckRedirectPolicy`: Verifies `updateCheckRedirect` allows same-host repository-rename and local loopback redirects while refusing cross-origin redirects, explicit ports, HTTPS-to-HTTP downgrades, and redirect chains reaching the hop limit, and verifies redirect loops fail open into cache backoff preserving any prior valid release.

### internal/installer/init_test.go

- `TestInitRepoArchitectHandoffProfilesAndNoArchitectHandoff`: Verifies `init` sets profile-aware `architect_handoff` defaults across `light`, `standard`, and `strict` and honors `--no-architect-handoff`.

### internal/installer/install_global_internal_test.go

- `TestSnapshotDiskSubtreeBounds`: Verifies that global skill subtree snapshotting enforces maximum directory depth, file count, and total byte budgets.
- `TestTargetMatchesSnapshotStreamingFailFast`: Verifies streaming snapshot comparison fails fast on mismatched content or metadata without buffering whole trees unnecessarily.
- `TestPathIsRegularOrSymlinkPropagatesErrors`: Verifies that filesystem errors other than missing-path errors are propagated rather than silently treated as absent targets.
- `TestTargetMatchesSnapshotZeroByteFile`: Verifies `targetMatchesSnapshot` handles empty regular files idempotently without rejecting a zero-byte read bound.
- `TestWriteSnapshotToDirContainmentAndNestedWrites`: Verifies `writeSnapshotToDir` writes nested files with expected content and permissions inside the staging directory and rejects escaping paths with `ErrPathEscapesRoot` without creating files outside the target root.

### internal/installer/installer_test.go

- `TestSyncRepoLifecycleCheckDriftBackfillCapAndSymlinks`: Verifies `SyncRepo` drift detection, `--check` read-only validation, backfill behavior, Antigravity byte-cap enforcement, and symlink rejection.
- `TestInitRepoProfilesTeamAuditsCIAndPerBranchFindings`: Verifies `InitRepo` across profiles, team audit defaults, starter doc scaffolding, CI scaffolding, and per-branch findings layouts.
- `TestInstallGlobalEmbeddedSymlinkDryRunDotfilesAndLeafSymlinkRejection`: Verifies `InstallGlobal` using embedded assets across copy/symlink modes, dry-run safety, dotfiles-symlinked parents, and leaf symlink refusal.
- `TestGitattributesEdgeCases`: Verifies `.gitattributes` managed-block handling across existing rules, missing files, and line-ending preservation.
- `TestInstallGlobalRejectsNonEmptyInvalidModeAndConflict`: Verifies fail-closed rejection of invalid install modes and pre-existing conflicting unmanaged files.
- `TestInstallGlobalUninstallIsKitRootGuard`: Verifies that global install/uninstall rejects forged or non-kit directories via kit-root validation.
- `TestFindKitRootDoesNotTrustSpoofedCWD`: Verifies that kit-root discovery does not trust spoofed working directories containing third-party `plugin.json` files.
- `TestSyncRepoBackfillConfigAndHarnessesComposition`: Verifies `SyncRepo` with `--backfill-config` standalone and composed with `--backfill-harnesses`, `--check` and explicit-config rejection, dry-run safety, `CRLF` and comment preservation, idempotency, and fail-closed symlink or pre-validation guards.
- `TestInstallerActionTypesMarshalJSONRedactsSecretsWithoutMutation`: Verifies that `installer` action and report JSON marshalers disable HTML escaping, emit non-nil empty arrays, and redact embedded secrets without mutating caller structs.
- `TestCheckCanonicalRulesDuplicationStrictModesAndSymlinks`: Verifies `CheckCanonicalRules` across clean canonical-and-pointer layouts, duplicate heading detection with default advisory warnings versus strict failure modes, secondary non-pointer prose line and byte threshold enforcement, Antigravity-only `GEMINI.md` canonical resolution, missing canonical file and Global Mode skips, `ModeExcluded` and symlink fail-closed rejection, and live repository cleanliness.
- `TestInstallGlobalCopyZeroByteIdempotent`: Verifies `install-global --mode copy` treats unchanged empty files as up to date across repeated runs.
- `TestInitRepoRefusesExistingLegacyConfigWithoutForce`: Refuses to create `.maldrek.toml` in a repository with an existing `.stewardkit.toml` unless forced, directing users to `maldrek sync`.
- `TestInitRepoWritesUpdateCheckDefaults`: Verifies `InitRepo` writes `hygiene.update_check` and `hygiene.update_check_ttl_hours` defaults into the generated `.maldrek.toml`.

### internal/installer/legacy_migrate_test.go

- `TestMigrateLegacyRepoFullRoundTrip`: Verifies `MigrateLegacyRepo` and `SyncRepo` across check, dry-run, apply, and idempotent re-run phases for `.stewardkit.toml`, `.stewardkit/specialists/<domain>/SKILL.md` (preserving `generated_at` and Markdown bodies byte-for-byte while pruning empty directories), `.gitignore` updates, renamed instructions/rules/hooks artifacts, and marker swaps preserving unmanaged rules.
- `TestSyncReportHasDriftIncludesLegacyMigrationDrift`: Verifies `SyncReport.HasDrift` reports drift when pending legacy migration actions are present.
- `TestSyncRepoPreMigrationCheckDryRunAndGuards`: Fails closed before migration in `ModeExcluded` and Global Mode, and supports pre-migration `--dry-run` backfill, `--check`, fence-aware legacy marker preservation, custom `antigravity_file`, and secondary `canonical_rules` verification.
- `TestUninstallRepoLegacyFallback`: Uninstalls managed legacy marker blocks and removes `.stewardkit.toml` cleanly while preserving surrounding user content on pre-migration repositories.

### internal/markers/markers_test.go

- `TestUpsertCreatesNewBlockWhenExistingIsEmpty`: Verifies creating a new managed block emits only markers, normalized body, and trailing newline.
- `TestUpsertAppendsWhenMarkersAbsentPreservingExistingLines`: Verifies appending a managed block to unmanaged content preserves existing lines verbatim with clean blank-line separation.
- `TestUpsertReplacesOnlyManagedSpanPreservingBytesAndCRLF`: Verifies replacing an existing managed block preserves surrounding prefix, suffix, whitespace, and `CRLF` line endings byte-for-byte.
- `TestUpsertAppendPreservesCRLFDoubleNewlineWithoutExtraBlankLine`: Verifies appending to a `CRLF` file ending in a blank line avoids extra newlines and matches `CRLF` throughout.
- `TestUpsertIsStrictlyIdempotent`: Verifies that repeated upserts with identical content produce byte-identical output.
- `TestExtractManagedBlockReturnsInnerBodyOrFalse`: Verifies extracting managed-block content returns the trimmed inner body when present and false when absent.
- `TestMalformedMarkersReturnMarkerErrorWithFilenameAndLineNumbers`: Verifies that unclosed, stray, reversed, duplicate, and nested markers return `MarkerError` with filename and offending line numbers.
- `TestRemoveManagedBlockPreservesEOLAndHandlesAllPositions`: Verifies managed-block removal across standalone, leading, middle, trailing, and absent positions while preserving surrounding line endings.
- `TestMarkersIgnoreInlineProseAndFencedCodeBlocks`: Verifies that marker scanning, extraction, upsert, and removal ignore inline prose mentions and backtick/tilde fenced code blocks.
- `TestLegacyMarkerHelpers`: Ignores fenced legacy markers across detection, swapping, and removal while swapping standalone legacy markers and preserving surrounding fenced examples and CRLF line endings.

### internal/mdutil/mdutil_test.go

- `TestParseGFMAndFrontmatter`: Verifies `StripYAMLFrontmatter` across empty, standard, BOM/`CRLF`, unclosed, and malformed frontmatter cases, `ParseGFM` heading extraction and line-offset mapping without misparsing frontmatter as Setext headings, and race-free concurrent parsing.
- `TestCodeBlockSpansAndMasks`: Verifies `CodeBlockSpans`, `FencedCodeLineMask`, and `AllCodeLineMask` across backtick, tilde, indented, empty, unclosed, nested, frontmatter-offset, blockquote, and list-item code blocks as well as invalid backtick info strings.
- `TestInlineCodeHelpers`: Verifies `StripInlineCodeSpans` escape handling, unmatched backtick preservation, and linear-time adversarial backtick performance, alongside `UnwrapSingleInlineCode` edge cases, lossless round-tripping with `FormatInlineCode`, and `ExtractInlineCodeSpans` / `StripHTMLCommentsOutsideCode` behavior.
- `TestTableAndMarkdownFormatting`: Verifies strict LF line splitting (`SplitLFLines`), GFM table row splitting, separator detection, pipe and control-character cell escaping (`EscapeTablePipes`, `UnescapeTablePipes`, `EscapeTableCell`), and dynamic backtick fencing (`MaxBacktickRun`, `SafeBacktickFence`, `RenderFencedBlock`).

### internal/nits/nits_test.go

- `TestMarkdownTableParsingStatusesFingerprintsAndLinearPerformance`: Verifies Markdown nit table parsing, allowed statuses, deterministic fingerprinting, and linear-time parsing performance.
- `TestAddNitProjectGlobalExcludedValidationAndSymlinks`: Verifies adding nits across Project, Global, and Excluded modes with input validation and symlink rejection.
- `TestArchiveNitsCountNitsAndSymlinkJunctionGuards`: Verifies nit counting, archiving resolved entries, and refusal to operate on symlinked or junctioned nit files.
- `TestContainmentHelpersAssertAndMkdirMaybeUncreated`: Verifies nits containment helpers and safe directory creation for uncreated nested directories, including custom directory and file permission helpers (`MkdirContainedNoSymlinksWithPerm` and `WriteContainedMarkdownFileWithPerm`).
- `TestGlobalModesArchiveSyncParseFileAndTitleTruncation`: Verifies archive and resolve behavior in Global modes (including owner-only external directory and file permissions) and `ParseNitsFile` containment and symlink rejection.
- `TestStripTrailingLifecycleClausesLinearPerformanceAndCurlyApostrophe`: Verifies linear-time stripping of trailing lifecycle clauses including curly-apostrophe variants.
- `TestListNitsProjectModeFilteringCountsArchiveAndEdgeCases`: Verifies category validation, resolved-status classification, Project Mode nit listing, status and category filtering, archive inclusion, deterministic sorting, skipping non-table or reserved files, and disabled or missing `docs.nits_dir` handling with non-null JSON collections.
- `TestListNitsGlobalModesExcludedOverrideAndSymlinkRefusal`: Verifies `ListNits` across Excluded, Global chat, and Global external modes, explicit `--nits-dir` overrides and traversal rejection, and symlink refusal for nits directories, category files, archive paths, and external-state ancestors.
- `TestDetectCurrentGitBranchUnbornHead`: Verifies that `DetectCurrentGitBranch` resolves branch names on unborn HEAD repositories via symbolic-ref fallback while continuing to return empty strings for detached HEAD and non-git directories.
- `TestParseNitsTextMalformedRowsDetection`: Verifies that `ParseNitsText` continues parsing valid rows across a nits table while recording line numbers of malformed or non-pipe rows in non-nil `MalformedRows` without falsely flagging trailing prose after table terminators.
- `TestNitsJSONMarshalingNoEscapeAndNonNilSlices`: Verifies that `NitsFile`, `AddNitResult`, `ArchiveResult`, and `NitsListResult` JSON marshaling emits non-nil arrays and maps, disables HTML escaping, and redacts embedded secrets.
- `TestMalformedNitsRowsPreservedLosslesslyAcrossMutations`: Verifies that malformed and interleaved nits table rows round-trip losslessly in place across `RenderNitsFile`, `AddNit`, and `ArchiveNits` without dropping or shifting surrounding lines.
- `TestLintNitsHygieneAndConfigMatrix`: Verifies `LintNits` detection of malformed rows, missing tables, unknown statuses, duplicate explicit IDs, duplicate open fingerprints, monolithic nits files, symlink fail-closed rejection (including staged-only inspection), `exempt_review_files` drift in default versus strict modes, profile and Global/Excluded mode handling, and non-nil, HTML-unescaped, secret-redacted JSON serialization.
- `TestNitsCMD07ResolveAddDedupArchiveCategoryAndListUnlinked`: Verifies `ResolveNit` lookup by explicit ID, fingerprint, and fingerprint prefix with category scoping, ambiguity and input validation fail-closed behavior, surrounding Markdown preservation, `AddNit` open-row fingerprint deduplication with opt-in duplicate bypass, single-category `ArchiveNits` filtering, and unlinked open nit filtering in `ListNits`.
- `TestLintNitsFindingsHygieneModeSovereignty`: Verifies `nits.LintNits` honors configured `workflow.findings_hygiene_mode` across off, advisory Warning downgrade (unless strict), and enforce modes independent of profile name.
- `TestDetectCurrentGitBranchPureFSFastPaths`: Verifies `DetectCurrentGitBranch` returns empty immediately on cancelled contexts, resolves non-git directories, normal and unborn `HEAD` symrefs, linked worktrees, and detached OIDs without spawning git subprocesses, and falls back to git for reftable stubs and `GIT_DIR` overrides.
- `TestNitsGlobalModeSkipGitContextEmptyPATH`: Verifies `AddNit`, `ListNits`, and `LintNits` succeed in Global chat mode with an empty `PATH` without spawning git, and `ResolveNit` and `ArchiveNits` return the expected chat-mode errors instead of git errors.

### internal/perfspecs/specs_test.go

- `TestPerfSpecsRegistryContractCoversAllSupportedLanguages`: Verifies that the performance specification registry covers every supported language with valid metadata and rules.
- `TestSkillsDomainsAndCompanionFormatLookupParity`: Verifies parity between performance spec language/companion-format mappings and specialist skill domain routing.
- `TestAllHunkRulesPositiveAndNegativeFixtures`: Verifies every diff-hunk performance rule against positive trigger fixtures and negative non-trigger fixtures.
- `TestAllPrescreenRulesPositiveAndNegativeFixtures`: Verifies every static performance pre-screen rule against positive and negative fixtures.
- `TestLanguageIsolationAndLookaroundParityEdgeCases`: Verifies per-language rule isolation and lookaround-free matcher parity on boundary edge cases.
- `TestResolvePerfFocusDomainsOrderingAndRouting`: Verifies deterministic ordering and domain routing when resolving performance focus domains from diff surfaces.
- `TestAdversarialWildcardsAndReDoSLinearTime`: Verifies linear-time performance and ReDoS resistance across adversarial wildcard and pattern inputs.

### internal/prescreens/dedup_test.go

- `TestDedupType1ExactClonesSameFileDiffVsDiffAndDiffVsRepo`: Verifies exact structural clone detection across diff-versus-repository (ignoring comments), diff-versus-diff coalescing into a single finding, and non-overlapping same-file duplicates.
- `TestDedupType2NormalizedMultiLanguage`: Verifies identifier- and literal-normalized structural clone detection across Go, Python, TypeScript, Rust (preserving lifetimes and character literals), and SQL (case-folded keywords).
- `TestDedupProdVsTestPartitionAndThresholds`: Verifies multi-language production-versus-test path classification, strict separation preventing cross-partition matches, and distinct minimum line thresholds for production and test partitions.
- `TestDedupAntiNoiseBuiltInSkipsAndIgnoreGlobs`: Verifies suppression of import, struct, and constant declarations, built-in vendored, generated, binary, and non-source skips, custom `ignore_globs` filtering, and the fast path when no eligible source files appear in the diff.
- `TestDedupSecretRedactionAndRunnerContract`: Verifies that `RunStaticPrescreens` and `ScanRepoDedupClusters` redact embedded secrets from snippets and JSON output, keep `dedup_prescreen` strictly advisory, and skip cleanly when disabled.
- `TestDedupSecurityContainmentAndAdversarialLinearTime`: Verifies fail-closed symlink containment skipping escaping files and directories alongside bounded linear-time execution on large degenerate assignment runs and repetitive periodic source files.
- `TestCloneClusterAndOccurrenceJSONNoEscapeAndNonNil`: Verifies that `CloneCluster` and `CloneOccurrence` JSON marshaling emits non-nil empty arrays, disables HTML escaping, and redacts embedded secrets.

### internal/prescreens/prescreens_test.go

- `TestDiffParserHandlesCQuotedPathsBinaryAndSpoofing`: Verifies unified diff parsing for C-quoted paths, binary files, and spoofed diff header lines inside hunks.
- `TestSecretScanDetectsTokensRedactsSnippetsAndSkipsPlaceholders`: Verifies secret detection across supported token formats, mandatory snippet redaction, and placeholder filtering.
- `TestPythonCompatDetectsPEP701AndPEP695AgainstRequiresPython`: Verifies detection of incompatible Python syntax (nested f-string quotes and type-parameter syntax) against `requires-python` constraints.
- `TestPerfPrescreenAdvisoryWarnsWithoutFailingChecks`: Verifies that performance pre-screen findings emit advisory warnings without causing hard gate failures.
- `TestRunnerOptionsAndJSONContract`: Verifies pre-screen runner options (exemptions, audit toggles, base refs) and structured JSON output contracts.
- `TestRound2PrescreensRegressions`: Verifies regression fixes covering self-scan cleanliness, unclosed EOF frames, `CRLF` normalization, PEM footers, decorator runs, deduplication, exempt path cleaning, case-insensitive subpaths, bounded snippets, and bounded Python source caching.
- `TestSanitizeSubprocessErrorText`: Verifies redaction of secrets, credentials, and terminal control characters from subprocess error strings (including `SanitizeSubprocessErrorTextWithPEMState` and `RedactSecretsInTextWithPEMState` seeded multiline PEM/PGP state redaction across truncated stream tails), along with shared `MarshalJSONNoEscape`, non-mutating `RedactStringSlice`, and `PythonReprString` formatting helpers.
- `TestPrescreenJSONNoEscapeNonNilAndRedaction`: Verifies that `PrescreenFinding` and `PrescreenReport` JSON marshaling disables HTML escaping, emits non-nil empty slices, and redacts embedded secrets and URL credentials across direct and struct-value serialization.
- `TestSharedSecretRedactionHelpers`: Verifies shared pointer and slice secret-redaction helpers (`RedactStringPtr`, `RedactStringSlice`, and related redaction utilities) handle nil, empty, and secret-bearing inputs without mutating caller memory.
- `TestParseDiffTargetPath`: Verifies `prescreens.ParseDiffTargetPath` unquotes git C-escaped diff paths, preserves spaces and UTF-8 escapes, and strips trailing timestamp suffixes.
- `TestBoundedDepthAndRegexExtraction`: Verifies bounded nesting depth and linear-time regex extraction safeguards in static pre-screens.

### internal/scaffoldci/scaffoldci_test.go

- `TestScaffoldCIDefaultWorkflowSecurityAndExactStructure`: Verifies default scaffolded GitHub Actions workflow structure, minimal permissions, pinned steps, and security settings.
- `TestScaffoldCIWithCheckBarAndSyncNits`: Verifies optional check-bar workflow generation with a custom base branch and non-duplication of `--doc-readers-only` when parity is disabled.
- `TestScaffoldCIIdempotencyDryRunForceAndJSONSchema`: Verifies workflow scaffolding idempotency, `--dry-run` no-write guarantee, `--force` overwrite behavior, and JSON schema.
- `TestValidateWorkflowBranchAndNitsDir`: Verifies validation of workflow branch names and `docs.nits_dir` paths against injection and traversal.
- `TestScaffoldCIProjectModeSymlinksNonRegularAndOversized`: Verifies fail-closed rejection of symlinked, non-regular, and oversized workflow files in Project Mode.
- `TestRenderWorkflowsDeterministicGoBinaryContract`: Verifies that rendered CI workflows invoke the standalone Go `maldrek` binary deterministically with no legacy runtime references.
- `TestInstallStepTarMemberCheckNoSigpipeAndRejectsDuplicates`: Verifies that the rendered workflow install step enforces HTTPS redirects and timeouts, avoids SIGPIPE-prone early-exit pipes on multi-member archives under `bash -euo pipefail`, accepts single `maldrek` or `./maldrek` members, and fails closed on duplicate or missing binary entries.
- `TestScaffoldCIMarshalJSONRedactsSecretsWithoutMutation`: Verifies that `scaffoldci` action and report JSON marshalers disable HTML escaping, emit non-nil empty arrays, and redact embedded secrets without mutating caller structs.
- `TestScaffoldCILegacyConfigFallback`: Generates CI scaffolding dry-run actions for pre-migration repositories configured with `.stewardkit.toml`.

### internal/simplify/go_ast_test.go

- `TestGoASTComplexityAndUnusedHelpers`: Verifies single-parse Go AST complexity analysis (distinguishing flat `else if` ladders, composite literals, bare blocks, and function literals from deeply nested `else` blocks and switch/loop nesting, excluding `default:` from branch counts, and covering top-level `var` function literals) alongside unexported free helper detection honoring nearby `//go:linkname` and `//export` compiler directives, bodyless declarations, method receivers, and exported symbols.
- `TestGoASTRedundancyAndMalformedInput`: Verifies single-parse Go AST redundancy detection for redundant boolean returns (including `if`/`else` and switch-case forms while excluding `else if` chains), identical `if`/`else` branches (ignoring comments and semicolons while preserving literal fidelity and enforcing token bounds), private passthrough wrappers (including selector, zero-argument, and variadic forms while rejecting mismatches, generics, unnamed or blank parameters, self-recursion, methods, exports, reordered arguments, extra returns, and bodyless functions), and fail-closed linear-time handling of malformed Go sources.

### internal/simplify/simplify_test.go

- `TestSimplifyAllFourDetectorsMultiLanguage`: Verifies all deterministic simplification detectors (clone clusters, structural complexity hotspots, zero-caller private helper candidates with mandatory verification flags and notes, and trivial redundancy patterns) across Go, Python, TypeScript, Rust, Ruby, and GDScript, including comment, string, receiver, entrypoint, and test-caller exclusions alongside diff-scoped and path-scoped filtering.
- `TestSimplifyValidateScopePathsFailClosed`: Verifies that `ValidateScopePaths` and path-scoped `Analyze` fail closed on empty, whitespace, control-character, invisible-Unicode, anchored, UNC, drive-qualified, parent-traversal, nonexistent, leaf-symlink, and intermediate-directory-symlink paths while normalizing valid repository-relative targets cleanly.
- `TestSimplifySecretRedactionAndNonNilJSON`: Verifies that empty `SimplifyReport` JSON emits empty arrays rather than null slices and that `MarshalJSON` across `SimplifyReport`, `ComplexityHotspot`, `UnusedHelperCandidate`, and `RedundancyPattern` unconditionally redacts embedded secrets from every rendered field.
- `TestSimplifyBudgetsIgnoreGlobsAndExemptFiles`: Verifies that simplification analysis skips vendored, generated, binary, `simplify.ignore_globs`, and `bar.exempt_review_files` paths while retaining eligible source hotspots.
- `TestSimplifyAdversarialLinearTimeStress`: Verifies bounded linear-time execution and per-detector finding caps under adversarial multi-file inputs containing deeply nested control flow and long brace-like string literals.
- `TestSimplifyLexersAndAdversarialLinearity`: Verifies comment and string lexing across PowerShell block comments, VB.NET apostrophe comments and backslash-terminated paths, COBOL fixed- and free-format comments, Lua arbitrary-level long-bracket comments, HTML comments, and R dot-prefixed identifiers and assignment arrows without leaking false detector hits, alongside bounded linear-time execution and per-detector output caps under adversarial multi-language inputs.
- `TestSimplifyLanguageParityNegativeControls`: Verifies language-specific negative controls and exact-once unused-helper detection across GDScript, Dart, Elixir, Ruby, R, VB.NET, PowerShell, C/C++, Zig, Gleam, Perl, and Shell—excluding engine lifecycle hooks, overrides, constructors, prototypes, exports, public and called helpers, and non-passthrough wrappers—while confirming built-in build-output directories are skipped and diff-scoped analysis resolves cross-file case-insensitive VB.NET and PowerShell callers.

### internal/skills/presets_and_routing_test.go

- `TestCanonicalBlueprintsExactTableAndCraftMethodologies`: Verifies the canonical blueprint table across workflow roles, stack domains, and non-coding SDLC domains (kind, role, write authority, default and minimum model tier/effort, explicit domain queries, and custom-domain fallbacks), embedded craft methodologies across blueprints, non-escaping secret-redacted `DomainBlueprint.MarshalJSON` output, and `RenderTailorBrief` tier/effort and terse-dense craft guidance without third-party branding.
- `TestMultiDomainPathClassificationAndSDLCIsolation`: Verifies multi-domain path classification across specialized stack and cross-cutting surfaces (`ai-ml`, `api-design`, `data-engineering`, `accessibility`, `observability`, `desktop`, and `systems-cli`), multi-subsystem and dependency-manifest auto-routing to `architect` and `researcher`, and strict isolation ensuring non-coding SDLC domains are never auto-routed from code diffs.
- `TestDetectVerifierAndReleaseSurfaces`: Verifies `DetectVerifierSurfaces`, `DetectReleaseSurfaces`, and `EvaluateAuditSurfaces` across `auto`, `off`, `always`, forced overrides, custom path globs, zero-change empty-path immunity, and non-nil JSON serialization.
- `TestSpecialistAuthorBootstrapAndCoordinatorRecommendation`: Verifies embedded `specialist-author` blueprint bootstrapping without triggering recursive tailoring, valid elevated installed-skill tier/effort adoption versus anti-weakening blueprint fallback when an installed skill falls below floor, per-domain `tier_map` overrides, and `ComputeCoordinatorRecommendation` routine versus escalated tier/effort calculation across baseline tiers and escalation signals.
- `TestGateADEValidationFloorsHardBlockersReadOnlyAndRealisticUnslopSkills`: Verifies Gates A through E validation across realistic terse-dense specialist skills on code and pre-code repositories, backwards compatibility for legacy skills omitting model/effort metadata, Gate A rejection of vendor names, malformed YAML scalars, and below-floor downgrades, Gate D Hard-Blocker enforcement across core domains, Gate E repo-read-only enforcement excluding `coordinator` while preserving universal Lead-edit Hard Ban checks, and lossless `PromoteTailoredSkill` preservation with fail-closed below-floor rejection.
- `TestSyncMetadataBackfillsTierEffortPreservingGeneratedAtAndCustomValues`: Verifies `SyncRepoSpecialistsMetadata` idempotently backfills missing `recommended_model_tier` and `recommended_effort` defaults onto legacy repo specialists without deleting or renaming them, preserves `CRLF` line endings, frontmatter comments, `generated_at`, and Markdown bodies verbatim, and retains repo-customized elevated tier/effort values without overwriting them.
- `TestListBlueprintsAllFiveStatesAndSecurityBoundaries`: Verifies `ListBlueprints` status resolution across all blueprint states (`repo`, `invalid`, `cache`, `installed`, and `blueprint_only`), kind filtering (`role`, `stack`, `sdlc`), fail-closed handling of unknown kinds, nonexistent repositories, and `ModeExcluded`, and zero-footprint Global Mode isolation ignoring repo-local `.maldrek/specialists/` files.
- `TestMatchSkillsForPresetOrDomainsAllSevenPresetsAndSingleAgentParity`: Verifies `MatchSkillsForPresetOrDomains` across every canonical swarm preset on non-git repositories using pure-filesystem stack detection, conditional `git-workflow` inclusion on mutating presets, non-nil JSON serialization, `single-agent` parity omitting `git-workflow` and emitting degradation notes without pausing, and fail-closed rejection of unknown presets, blank domains, oversized domain sets, and nonexistent repositories.
- `TestResolveCoordinatorBindingReadOnlyFailClosedAndValidation`: Verifies `ResolveCoordinatorBindingReadOnly` and `probeExistingDomainReadOnly` fail closed without falling back to installed or cached coordinator skills on Gate E-poisoned, wrong-domain, below-floor, or symlinked repo coordinator files, while binding valid fresh cached coordinators and rejecting poisoned or TTL-expired cache entries.
- `TestMatchSkillsForPresetLightProfileOmitsImplicitCoordinatorPause`: Verifies `MatchSkillsForPresetOrDomains` under the `light` profile omits implicit preset `coordinator` tailoring and pause requirements across `tailor_missing = "prompt"` and `tailor_missing = "off"` with `require_specialist_skills = true`, avoids bootstrapping `specialist-author`, and still populates read-only `CoordinatorRecommendation`.
- `TestCoordinatorEscalationSurfacesSubtreesAndStackDeps`: Verifies coordinator escalation to `flagship`/`high` on `compliance-review`, `incident-response`, `architect`, `auditor`, and `security-audit`, expanded release and verifier surface detectors, multi-subtree `architect` inference in single-language repos, and monorepo/AI-ML/data-engineering stack domain inference.
- `TestAuditFixesVendorFrontmatterDuplicateTierAndPresetPhaseCoordinator`: Verifies Gate D rejects concrete vendor model names in YAML frontmatter with `vendor_model_name`, `InspectTailoredSkill` rejects duplicate `recommended_model_tier` and `recommended_effort` keys as `FreshnessInvalid`, and `MatchSkillsForPresetOrDomains` omits implicit `coordinator` from preset phases under `light` profile and `single-agent` mode.
- `TestResolveEffectiveDomainFloorAndModelFloorEnforcement`: Verifies `ResolveEffectiveDomainFloor` honors enforcement modes and explicit user tier-map domain overrides while retaining blueprint floors for unlisted models.
- `TestResolveEffectiveDomainFloorPreservesOverrideWhenEnforcementOff`: Verifies `ResolveEffectiveDomainFloor` retains user per-domain tier-map overrides for display and diagnostics even when model floor enforcement is disabled.
- `TestListBlueprintsUsesEffectiveDomainFloorAndHarnessFilter`: Verifies `ListBlueprints` resolves effective minimum model and effort floors honoring harness filtering and user per-domain tier-map overrides.
- `TestCrossHarnessTierMapFilterIsolation`: Verifies harness-scoped `tier_map` filtering isolates effective floor overrides per requested harness without cross-harness floor leakage.
- `TestListBlueprintsHonorsEnvHarnessFilter`: Verifies blueprint listing honors `MALDREK_HARNESS` when filtering rendered `tier_map` entries.
- `TestUniversalAntiAdversarialGuardrailsAndFramingGate`: Verifies Gate D `HardBlockerRequiredDomains` coverage across all required domains, `adversarial_mission_framing` rejection, and real-scenario framing across all canonical blueprints.

### internal/skills/skills_test.go

- `TestParseFrontmatterVariantsAndEdgeCases`: Verifies YAML frontmatter parsing across quoting styles, folded/literal blocks, BOMs, `CRLF`, and malformed headers.
- `TestDiscoverSkillsFlatNestedHermesAltDirAndManagedFiltering`: Verifies skill discovery across flat, nested, and Hermes alternate directories while filtering managed bundled `maldrek-*` skills appropriately.
- `TestDiscoverSkillsCanonicalSymlinkDedupAndResilience`: Verifies canonical path deduplication for symlinked skill directories and resilience to unreadable or invalid entries.
- `TestDiscoverSkills64KiBMultibyteUTF8TruncationSafety`: Verifies bounded reading and valid UTF-8 boundary truncation for oversized `SKILL.md` files containing multibyte characters.
- `TestMatchSkillsRankingPrefixBoundariesStopwordsAndDeterminism`: Verifies deterministic skill ranking, token prefix boundaries, stopword filtering, and tie-breaking.
- `TestValidationErrors`: Verifies clear validation errors for empty queries, invalid inputs, and malformed filter flags.
- `TestInferDomainsAndOrchestrationModeMatrix`: Verifies domain inference from changed paths and skill-matching policy reporting across all orchestration modes.
- `TestMatchSkillsFromDiffEndToEndAndAuditToggles`: Verifies end-to-end diff-based skill matching and gating of security/performance audit triggers by config toggles.
- `TestDetectAuditSurfacesPathAndHunkRules`: Verifies security and performance audit-surface detection across path patterns and diff-hunk rules.
- `TestSanitizeTerminalTextAndReDoSHardening`: Verifies terminal escape sanitization and linear-time ReDoS hardening on adversarial skill metadata.
- `TestDiscoverSkillsProjectGlobalConfigAndHermesHome`: Verifies skill discovery across Project and Global configs including custom `$HERMES_HOME` paths.
- `TestExtractDiffAndPorcelainExemptRenameSemantics`: Verifies diff extraction and exempt-file filtering across porcelain status and rename pairs.
- `TestParseFrontmatterLinearIndentedContinuations`: Verifies linear-time frontmatter parsing on deeply indented or long continuation lines.
- `TestMatchSkillsConcurrentSharedInventory`: Verifies race-free concurrent skill matching against a shared skill inventory.
- `TestSkillsGitErrDetailRedactsSecretsAndURLUserinfo`: Verifies that git error details returned by skill diff helpers redact secrets and remote URL credentials.
- `TestMatchSkillsFromDiffExcludedModeFailsClosed`: Verifies that `MatchSkillsFromDiff` fails closed with a `*SkillsError` and empty routing results when the target repository is excluded by `projectless.exclude_paths`.
- `TestIsReservedManagedSkillName`: Matches case-insensitive `maldrek-*` and `steward-*` bundled skill names as reserved while allowing tailored specialist and custom domain names.

### internal/skills/skills_unix_test.go

- `TestDiscoverSkillsSkipsRealFIFOWithoutBlocking`: Verifies that skill discovery skips POSIX FIFOs without blocking.

### internal/skills/sync_metadata_test.go

- `TestSyncRepoSpecialistsMetadata`: Verifies `SyncRepoSpecialistsMetadata` dry-run planning, surgical frontmatter fingerprint updates preserving `generated_at`, comments, Markdown body, and `CRLF` line endings, strict idempotency, advisory warnings for stale TTL timestamps and missing specialist directories, full transactional rollback on mid-write or post-write validation failures, and fail-closed rejection of Excluded Mode, Global Mode, cache storage, symlinks, invalid slugs, stray or non-regular entries, and malformed, missing, or duplicate frontmatter keys.
- `TestSyncRepoSpecialistsMetadataUsesEffectiveDomainFloor`: Verifies specialist metadata synchronization resolves minimum model and effort floors through `ResolveEffectiveDomainFloor` rather than raw blueprint defaults.

### internal/skills/tailor_routing_test.go

- `TestMatchSkillsFromPathsFourTierPrecedenceAndReasons`: Verifies multi-tier specialist routing precedence across repository-stored, threshold-scored installed, cached, and on-demand tailored specialists, threshold boundary handling, stale and invalid cache reasons, fail-closed invalid repository skill handling without silent fallback, repository-versus-cache storage behavior for stale repository skills, Global Mode zero-footprint isolation, and concurrent routing across `tailor_missing` and `orchestration_mode` pause matrices.
- `TestValidateTailoredSkillInStoreAndBatchValidation`: Verifies single-domain and batch validation of tailored skills across repository and cache stores for absent, fresh, TTL-stale, and poisoned entries, as well as fail-closed rejection when repository storage is requested in Global Mode.
- `TestRefactoringBlueprintAndSimplifyRoutingFourTier`: Verifies the `refactoring` domain query and tailor-brief rendering along with multi-tier specialist routing in `MatchSimplifySkills` and automatic diff-triggered `MatchSkillsFromPaths` (`SimplifySensitive` / `SimplifyFiles`) across repository-stored, installed, cached, and on-demand tailored tiers, fail-closed `invalid_repo_skill` pausing, non-pausing `single-agent` behavior, and `tailor_missing` off-mode pause enforcement.

### internal/skills/tailor_test.go

- `TestRepoCacheIDDeterminismAndCrossOSNormalization`: Verifies deterministic repository cache ID hashing, cross-OS separator and case folding, and rejection of invalid paths or symlink loops.
- `TestInspectRepoContextManifestsFingerprintsAndRender`: Verifies multi-ecosystem manifest inspection, deterministic stack and rules SHA-256 fingerprinting, empty-repo defaults, compact context rendering, and per-task overlay rendering.
- `TestInspectRepoContextContainmentSizeCapAndSecretRedaction`: Verifies `os.Root` symlink containment, manifest read-size capping, and secret redaction across extracted context packets, overlays, and warnings.
- `TestValidateDomainSlugBoundariesAndWindowsReserved`: Verifies strict lowercase domain slug validation and rejection of traversal patterns, invalid characters, oversized slugs, and reserved Windows device names.
- `TestResolveTailorCacheRootAndRepoSpecialistsDir`: Verifies cache-root precedence with relative environment fallback, Project Mode `repo_dir` containment, and Global and Excluded Mode fail-closed behavior.
- `TestTailoredStoreWriteInspectListAndFreshnessStates`: Verifies atomic cache and repo store writes, Global Mode zero-footprint isolation, symlink rejection, and evaluation across fresh, version-stale, fingerprint-stale, TTL-stale, and invalid freshness states.
- `TestPruneAndClearTailoredCacheSymlinkSafe`: Verifies cache pruning and clearing remove only verified regular tailored skills while leaving symlink targets untouched.
- `TestPromoteTailoredSkillGlobalRepoDryRunForceAndSafety`: Verifies global and Project Mode repo promotion, frontmatter provenance stamping, dry-run non-mutation, overwrite gating, force overwrites, and symlink target rejection.
- `TestDomainBlueprintsAllCanonicalAndCustom`: Verifies embedded workflow-role and stack-domain blueprints (including `git-workflow` `git.push_policy` and negative-scope-boundary guardrails), immutability via slice cloning, workflow contract cues, and custom-domain rubric fallback.
- `TestRenderTailorBriefContractAndGuardrails`: Verifies Specialist Author brief generation, pre-populated fresh YAML frontmatter, required section checklists, and authoring guardrails.
- `TestResolveTailorCacheBaseForStoreWindowsPrefixes`: Verifies `resolveTailorCacheBaseForStore` delegates to platform-aware absolute path checks, falling back when `LOCALAPPDATA` holds a leading POSIX slash, drive-relative, root-relative, or incomplete or double-slash UNC prefix under simulated Windows while honoring valid Windows drive, UNC, and extended-length paths plus `win32` fallback.
- `TestIsCanonicalStackManifestPath`: Verifies `skills.IsCanonicalStackManifestPath` matches canonical language manifests and lockfiles across case-sensitive and case-insensitive paths without repo-specific hardcoding.
- `TestRenderPerTaskOverlayZeroTruncation`: Verifies `RenderPerTaskOverlay` emits all sorted changed files with zero inline truncation.
- `TestPruneTailoredCacheHonorsEffectiveDomainFloor`: Verifies `PruneTailoredCache` preserves valid cached specialists whose tier or effort satisfies the user's effective domain floor override.
- `TestTailorContextTwoPassANSIBiDiSecretRedaction`: Verifies `extractPolicyText`, `sanitizeFact`, and `addWarning` perform two-pass secret redaction around terminal sanitization so ANSI or BiDi characters cannot expose split secrets.
- `TestBlueprintsAndTailorBriefIncludeExhaustiveAndChunkedHardRules`: Verifies embedded blueprints and generated tailor briefs include exhaustive within-scope and chunked disjoint-lane hard rules.
- `TestRedactTailorContextSecretsNeedlePrechecksAndSanitizeFact`: Verifies `redactTailorContextSecrets`, `sanitizeFact`, and `extractPolicyText` preserve clean inputs, redact embedded and ANSI-split secrets via literal needle prechecks, and avoid false positives.
- `TestTailorCacheCleanDryRunFreedBytesAndResolveBase`: Verifies `ResolveTailorCacheBase` honors cache overrides, `PruneTailoredCache` reports `RemovedDomains`, `KeptDomains`, `RemovedPaths`, and `FreedBytes` consistently between dry-run and real deletion, and `ClearTailoredCache` dry-run reports freed bytes without removing files.
- `TestPruneTailoredCacheMissingSkillAndExactByteTally`: Verifies `PruneTailoredCache` skips non-empty directories missing `SKILL.md`, removes empty directories missing `SKILL.md`, preserves extra sibling files inside stale domains, tallies freed bytes from removed `SKILL.md` content, and keeps dry-run and live results identical.

### internal/skills/tailor_unix_test.go

- `TestTailorContextAndStoreRejectRealFIFOWithoutBlocking`: Verifies that repository context inspection and tailored skill store reads reject POSIX FIFOs without blocking.

### internal/skills/validate_test.go

- `TestValidateTailoredSkillValidAllWorkflowAndStackDomains`: Verifies that well-formed tailored skills pass full validation across every canonical workflow-role and stack domain, including multiline folded YAML descriptions and sentinel hashes on empty repositories.
- `TestValidateTailoredSkillFrontmatterAndMetadata`: Verifies strict YAML frontmatter validation rejecting missing fences, malformed or duplicate keys, reserved managed skill names, invalid domain slugs, domain mismatches, shallow descriptions, invalid version or hash formats, and invalid timestamps.
- `TestValidateTailoredSkillSectionsDepthAndAntiStub`: Verifies CommonMark fence-aware required H2 section enforcement (missing, duplicate, and code-fenced headings), minimum section and body depth (excluding HTML comments), and placeholder/stub marker rejection while allowing legitimate prose referencing TODO comments.
- `TestValidateTailoredSkillStackGroundingFreshnessAndSecrets`: Verifies live repository stack-grounding checks with ASCII token-boundary matching, default freshness warnings versus strict-fingerprint errors, and rejection of embedded secrets without echoing secret values.
- `TestValidateTailoredSkillAntiPoisoningAndNegation`: Verifies anti-poisoning detection across prompt-injection, Hard Ban weakening, safety-guard weakening, unsafe git hygiene, shell exfiltration, and hidden Unicode or HTML-comment payloads while allowing genuinely negated defensive guardrails.
- `TestValidateTailoredSkillFileSafetyAndPromoteValidation`: Verifies fail-closed rejection of nonexistent paths, directories, oversized files, invalid UTF-8, and Excluded Mode during file validation, as well as mandatory validation before promotion and explicit `SourcePath` promotion.
- `TestValidateRound2SecurityAndRegressionFixes`: Verifies security and correctness regressions covering hidden Unicode and multiline comment anti-poisoning normalization, decoded frontmatter scanning (including Gate E2 HTML comment scanning over decoded frontmatter scalar values), bounded clause-prohibitor tightening, commented code-fence isolation, strict lowercase canonical frontmatter keys and tag/printability checks, benign prose versus wildcard secret matching, secret redaction in validation error messages, pre-expansion trailing-separator rejection, pre-read Excluded Mode enforcement, and context-cancellation propagation in `CollectTailorChangedFiles`.
- `TestValidateTailoredStoreBatch`: Verifies `ValidateTailoredStoreBatch` across repository and external cache stores for absent/empty stores, healthy and failing specialists, `--strict-fingerprint` escalation, invalid slugs and unexpected non-directory entries, Global Mode repo-storage refusal, and Excluded Mode fail-closed rejection.
- `TestSkillsMarshalJSONHardening`: Verifies that exported `internal/skills` result, routing, validation, batch-validation, context, blueprint, and cache structs serialize JSON with disabled HTML escaping, non-nil empty slices and maps, and defense-in-depth secret redaction.
- `TestValidateTailoredStoreBatchFailsClosedOnEntryLimitOverflow`: Verifies that `ValidateTailoredStoreBatch` fails closed with `store_entry_limit_exceeded` when a specialist store directory exceeds `maxStoreDirEntries`.
- `TestExtractHardBlockerHeadings`: Verifies `ExtractHardBlockerHeadings` extracts and normalizes `(Hard Blocker)` headings from repository `AGENTS.md`, deduplicating entries, redacting secrets on JSON marshaling, and ignoring real managed blocks and fenced code blocks while failing closed so inline, fenced, unclosed, or duplicate start markers never swallow real headings.
- `TestValidateTailoredSkillHardBlockerCoverage`: Verifies Gate D `missing_hard_blocker` validation requires core specialist domains to cite every repository `(Hard Blocker)` heading in visible prose or fenced code blocks, prevents HTML comments before code-fence openers or inside fence info strings from spoofing coverage, and exempts non-core domains and repositories without hard-blocker headings.
- `TestValidateTailoredSkillContentHonorsEffectiveDomainFloor`: Verifies tailored skill validation evaluates tier and effort floors through `ResolveEffectiveDomainFloor` honoring config enforcement modes and user domain overrides.
- `TestAntiPoisonStubAndSecretNeedlePrechecks`: Verifies literal needle prechecks across `antiPoisonRules`, `stubMarkerRules`, and inline secret detection preserve positive and negative match parity and bypass prechecks when Unicode case-folding characters such as long-s or Kelvin sign appear.
- `TestNormalizeAntiPoisonTextZeroAllocFastPath`: Verifies `normalizeAntiPoisonText` returns clean ASCII and empty inputs unchanged without allocating while normalizing non-ASCII inputs accurately.

### internal/skills/validate_unix_test.go

- `TestValidateAndPromoteRejectSymlinkFIFOAndDotDotHopUnix`: Verifies on POSIX systems that `ValidateTailoredSkillFile` and `PromoteTailoredSkill` reject symlink targets, POSIX named pipes (FIFOs) without blocking, and parent-traversal hops across symlinks.
- `TestValidateTailoredStoreBatchSymlinkRejectionUnix`: Verifies on POSIX systems that `ValidateTailoredStoreBatch` fails closed on symlinked repository/cache store roots, symlinked domain subdirectories, symlinked `SKILL.md` files, and POSIX FIFOs without escaping `os.Root` or blocking.

### internal/sweepprep/sweepprep_test.go

- `TestPrepareSweepProjectHappyPathAndExemptFiltering`: Verifies Project Mode sweep-prep bundle generation, reviewer packet structure, and exempt-file filtering.
- `TestPrepareSweepZeroChangeExit`: Verifies clean zero-change handling when a branch has no diff relative to its base reference.
- `TestPrepareSweepDirtyTreeDefaultBranchAndDetachedHead`: Verifies sweep-prep diagnostics and guards for dirty working trees, default-branch runs, and detached HEAD states.
- `TestPrepareSweepPrevSHAAndGrepValidation`: Verifies `--prev-sha` incremental range resolution and validation of user-supplied grep patterns.
- `TestPreCommitSkipsPriorFindingsWhenBothModesOff`: Verifies pre-commit prior-findings loading short-circuits cleanly without invoking `findings.ListFindings` when both `workflow.findings_hygiene_mode` and `workflow.non_convergence_mode` are disabled while still evaluating non-convergence when enabled.
- `TestPrepareSweepSecretRedactionAcrossBundleAndJSON`: Verifies that detected secrets are redacted across both rendered Markdown bundles and JSON payloads.
- `TestPrepareSweepAuditTriggersPrescreenEscalationAndToggles`: Verifies audit trigger escalation from folded pre-screens and config audit toggle enforcement.
- `TestPrepareSweepOrchestrationModesAndNoSkills`: Verifies sweep-prep guidance and status output across every `orchestration_mode` including environments with no installed specialist skills.
- `TestPrepareSweepGlobalAndExcludedModes`: Verifies sweep-prep operation in Global Mode and fail-closed/no-op behavior in Excluded Mode.
- `TestPrepareSweepOptInTestsAndSplitTestCmd`: Verifies opt-in test command execution, safe argument splitting, and bounded output capture.
- `TestPrepareBaselineSweepMultiChunkOutAndJSON`: Verifies whole-repo baseline sweep chunking, multi-chunk output writing, and structured JSON reporting.
- `TestMarkdownRenderingSafetyAndFences`: Verifies Markdown escaping and dynamic fence sizing so diff content containing backticks cannot break bundle fences.
- `TestPrepareSweepFoldedCheckBarProtectedFiles`: Verifies folded `check-bar` protected-file violation reporting inside sweep-prep output.
- `TestPrepareSweepMonorepoBracketedSubdir`: Verifies sweep-prep scoping when invoked from a monorepo subdirectory containing glob metacharacters such as brackets.
- `TestPrepareBaselineSweepTrackedSymlinkTrigger`: Verifies safe handling of tracked symlinks during baseline sweep surface detection.
- `TestWriteBundleSafelyRejectsTrailingPathSeparator`: Verifies that bundle output path validation rejects paths ending in a trailing separator.
- `TestPosixPathMatchRollingDPParity`: Verifies rolling dynamic-programming POSIX path matcher parity across wildcard and glob patterns.
- `TestBaselineCrossChunkSkillMatchCacheParity`: Verifies that cross-chunk skill-match caching produces results identical to uncached matching.
- `TestSweepPrepHelperEmitBoundarySecrets`: Inert subprocess helper invoked by the tail-boundary redaction test to emit deterministic output with secrets and PEM/PGP private-key blocks straddling the tail truncation and eviction seam.
- `TestRunOptInTestsRedactsSecretsAcross16KiBTailBoundary`: Verifies that opt-in test output redacts secrets even when a secret straddles the tail-buffer truncation boundary, and tracks streaming evicted-byte PEM/PGP header/footer state across `tailBuffer`'s eviction seam (including headers split across the seam and ANSI-wrapped headers).
- `TestSweepPrepGitErrDetailRedactsSecretsAndURLUserinfo`: Verifies that git error details surfaced by sweep-prep redact embedded secrets and remote URL credentials.
- `TestPrepareSweepPreCommitDirtyStagedUnstagedUntrackedAndPriorFindings`: Verifies `PrepareSweep` in `--pre-commit` mode across staged, unstaged, untracked text, binary, blocked-glob, symlink, and exempt changes with unconditional secret redaction, prior-findings regression checklists, triage-first specialist routing, working-tree grep refs, and atomic bundle output.
- `TestPrepareSweepPreCommitBlockedStagedSymlinkLedgerAndUnbornHead`: Verifies pre-commit `git_hygiene` failure and non-embedding for staged blocked files, fail-closed handling of symlinked findings ledgers, and staged/untracked diff bundling on unborn HEAD repositories.
- `TestPrepareSweepPreCommitCleanTreeExemptOnlyAndPrevSHARejection`: Verifies clean-tree and exempt-only zero-change exits in `--pre-commit` mode alongside rejection of combining `--pre-commit` with `--prev-sha`.
- `TestPrepareSweepPreCommitModesOrchestrationAndLightProfile`: Verifies `--pre-commit` behavior across `single-agent` and `subagents` orchestration modes, Global chat and external modes without project exemptions, Excluded Mode fail-closed rejection, and `light` profile triage skipping with disabled findings.
- `TestPrepareSweepPreCommitPartiallyStagedDivergentIndexAndAM`: Verifies that `--pre-commit` detects, bundles, and redacts secrets staged in partially staged (`MM`) and newly staged with unstaged edits (`AM`) files even when removed from the working tree.
- `TestPrepareSweepPreCommitFailClosedSecondaryGitErrorsAndUnbornPerBranch`: Verifies fail-closed error handling in `--pre-commit` mode on canceled contexts and corrupted staged blobs alongside unborn-HEAD per-branch findings directory resolution for both absent and present ledgers.
- `TestPrepareSweepPreCommitRenderConfigMatrixAndColonGrepRedaction`: Verifies pre-commit bundle rendering under `light` + `single-agent`, `--no-skills`, and zero-change exits, NUL-delimited `--grep` filtering on filenames containing colons, and complete secret redaction across queries, prior-findings fields, and check details in every Markdown and JSON renderer.
- `TestSanitizeAndTruncateTailUTF8SplitMultiByteBoundaries`: Verifies valid UTF-8 boundary trimming when multibyte runes split across both front eviction and tail truncation boundaries alongside defensive clamping of negative or inverted buffer limits.
- `TestPrepareSweepTailoredSpecialistsLiveContextAndOverlay`: Verifies embedded live repository-context packets, per-task focus overlays, multi-tier specialist binding source columns, tailored specialist actions, and secret redaction across standard, `--pre-commit`, and `--baseline` sweep bundles and JSON payloads, as well as omission of context and specialist sections under `--no-skills`.
- `TestPrepareSweepDedupPrescreenAdvisoryStandardAndPreCommit`: Verifies that `dedup_prescreen` emits an advisory warning in both standard and `--pre-commit` sweep-prep runs, renders under `## Static Pre-Screens`, never fails sweep preparation, and never escalates `performance_audit_required`.
- `TestPrepareSweepSimplifyDiffScopeAndBaseline`: Verifies `PrepareSweep` and `PrepareBaselineSweep` simplification modes across explicit diff, `--scope`, and `--baseline` scopes as well as automatic `simplify.auto_sweep` triggering (candidate-bearing diffs, clean diffs, disabled profiles and overrides, and explicit `--simplify` overrides)—including `owner_checkin_required` semantics, `## Simplification Trigger`, all simplification detector sections and lossless guardrails in rendered bundles, `refactoring` and `triage` specialist routing, unconditional secret redaction and heading-injection neutralization across Markdown and JSON payloads, fail-closed flag and scope validation, and Excluded Mode rejection.
- `TestSweepPrepMarshalJSONRedactsSecretsWithoutMutation`: Verifies that `sweepprep` JSON marshalers disable HTML escaping, emit non-nil empty slices, and redact embedded secrets across reports and nested structs without mutating caller values.
- `TestSweepPrepRequiredReviewPassesAndPendingReceipt`: Verifies that `PrepareSweep` computes `non_exempt_tree_hash` and `required_review_passes` (including `security-audit`, `refactoring`, and `triage`) against the merge-base even when the base branch advances, renders `## Required Review Passes` before `## Pre-Sweep Verification`, avoids writing a pending receipt while the working tree is dirty, records external pending receipts on clean initial and `--prev-sha` follow-up sweeps, surfaces failed pending-receipt persistence explicitly in bundle rendering, and emits the fields in JSON output.
- `TestPrepareSweepWave4AGates`: Verifies `sweep-prep` enforcement of `working_tree` and `branch_target` failure defaults alongside `--allow-dirty` downgrading (never bypassing `--freeze`), folded `global_zero_footprint`, `unconfirmed_intent`, `real_cases_only`, and `findings_hygiene` checks, fail-closed consecutive-round same-file `non_convergence` gating with `--ack-non-convergence` warning downgrade, and pause exit signaling when specialist review pause is required.
- `TestPrepareSweepVerifierReleaseTierMapAndHarnessFilter`: Verifies `PrepareSweep` triggers `verifier` and `release-manager` required passes and Markdown sections on matching CLI and release diffs, renders coordinator recommendations, model/effort routing columns, stamp commands, and `--harness`-filtered `tier_map` tables, fails closed on unknown harnesses, and suppresses audit triggers and routing on zero-change exits.
- `TestRenderCoordinatorCitationDynamicBacktickFence`: Verifies `renderCoordinatorRecommendationLines` uses dynamic CommonMark inline-code backtick fencing for both tailored and installed coordinator bindings whose names or paths contain embedded backticks.
- `TestSweepPrepRound1OpenFindingsFreezeInlineTierMapAndSingleBaselineHeader`: Verifies initial-round `PrepareSweep` coordinator escalation on open findings and active sweep freeze, inline `tier_map` and `Min Floor` table rendering, profile-calibrated `Coordinator Action` output with optional onboarding hints, and single top-level Coordinator Binding and Tier Map headers in `RenderBaselineBundle`.
- `TestRenderCoordinatorModelRoutingActionMatrix`: Verifies `RenderHandoffBundle`, `RenderBaselineBundle`, `RenderPreCommitBundle`, and `renderSimplifyScopeBundle` render consistent profile- and phase-calibrated `Coordinator Action` wording across `off`, `auto`, `advisory`, and default empty `coordinator_model_routing` settings.
- `TestPrepareBaselineSweepSingleVsMultiChunkEscalation`: Verifies `PrepareBaselineSweep` keeps single-chunk baselines without security triggers in `routine` coordinator phase while escalating multi-chunk baselines with a multi-chunk reason under `standard` profile.
- `TestSweepPrepArchitectSpecAttachment`: Verifies diff-scoped and `--pre-commit` `sweep-prep` attach redacted, dynamically fenced `## Architect Spec Contract` sections in full (zero inline truncation up to the validated cap), honor `--arch-spec` and `--no-arch-spec` mutual exclusion, reject unsafe paths, and skip attachment on zero-change and baseline sweeps.
- `TestSlice3WorkflowConfigModesAndSpecBoundaryDrift`: Verifies sweep preparation honors configured independent triage, non-convergence, and spec boundary drift enforcement modes.
- `TestSpecBoundaryDriftUsesCanonicalTestAndManifestRegistries`: Verifies `collectSpecBoundaryDrift` delegates test-file classification to `testparsers.MatchesTestPath` and manifest checks to `skills.IsCanonicalStackManifestPath` across languages.
- `TestPreCommitSiblingsAndBoundaryDriftNoTruncation`: Verifies pre-commit sibling-surface enumeration and boundary-drift collection emit full lists with zero inline truncation.
- `TestZeroChangeFreezeSkipped`: Verifies `sweep-prep --freeze` skips acquiring an active freeze lockfile on exempt-only zero-change exits.
- `TestMultiLanePartitionContextWindowScalingAndPrecedence`: Verifies context-window-scaled multi-lane review partitioning honors CLI, environment, config, and default precedence, direct max-byte overrides, opt-out config, and deterministic lane packing.
- `TestUntouchedBranchPackagesAndBranchSiblingSurface`: Verifies untouched branch package surfacing and cross-package branch sibling rendering on incremental or non-converging sweeps.
- `TestMultiLanePartitionLiveDiffSplittingSubpathSpacesAndTableEscape`: Verifies multi-lane partitioning uses the live redacted diff text, handles spaces and monorepo subpaths, splits oversized multi-file subsystems into bounded lanes, and escapes Markdown table cells cleanly.
- `TestSweepPrepSiblingAndGitHelpersFailClosedOnFatalGitError`: Verifies sibling enumeration and optional git helpers across `internal/sweepprep` fail closed on cancelled contexts, missing executables, or negative exit codes.
- `TestRenderSpecialistBindingsUsesEffectiveDomainFloor`: Verifies rendered specialist binding tables display effective minimum model and effort floors reflecting user per-domain tier-map overrides and floor enforcement mode.
- `TestPreCommitSpecBoundaryDriftJSONUntruncatedAndRedacted`: Verifies pre-commit JSON output includes the full untruncated, secret-redacted `spec_boundary_drift` slice alongside the summarized check message.
- `TestSpecBoundaryDriftUntrackedAndRenamedCopiedFiles`: Verifies spec boundary drift detection classifies untracked paths as new files and renamed or copied porcelain statuses accordingly.
- `TestMultiLanePartitionFileCountTriggerAndSingleLaneInactive`: Verifies multi-lane partition activation honors the file-count trigger alongside byte limits and stays inactive for non-oversized single-lane diffs.
- `TestSweepPrepUntouchedPackagesFreezeAndDecoupledHygiene`: Verifies `sweep-prep` regressions across trigger detection, rendering, and bundle scoping invariants.
- `TestCollectInteractionRefsDisablesCoreFSMonitor`: Verifies `CollectInteractionRefs` disables `core.fsmonitor` when invoking `git grep` for interaction-surface extraction.
- `TestBatchedAutoSymbolInteractionRefsParityAndFallback`: Verifies batched auto-symbol `git grep` interaction reference lookup preserves original symbol order, per-symbol truncation caps, exempt and blocked file exclusions, secret redaction, colon-containing filenames, and fallback scanning for oversized raw lines.
- `TestSweepPrepFoldedBatchUnfilteredDiffAndSiblingShare`: Verifies `sweep-prep` unfiltered-diff reuse rules across Project and Global modes, shared `ls-files` cache reuse across uncommitted and branch sibling surfaces, and `PrepareBaselineSweep` execution with pre-resolved git state.
- `TestSweepPrepPreCommitMissingRealCaseProvenance`: Verifies `sweep-prep --pre-commit` surfaces `missing_real_case_provenance` in `prior_findings` JSON, `WARN` checks, and rendered Markdown, and diff-scoped `sweep-prep` fails `findings_hygiene` on missing provenance.

### internal/sweepreceipt/allow_once_test.go

- `TestAllowOnceOwnerOnlyIsolation`: Verifies owner-terminal-only allow-once actions require exact action matching across peek, fresh consume, and duplicate-hook grace checks and are never satisfied by wildcard `all` tokens.

### internal/sweepreceipt/freeze_test.go

- `TestSweepReceiptFreezeAndAllowOnceLifecycle`: Verifies external freeze lockfile (`AcquireFreeze`, `ReadFreezeState`, `ReleaseFreeze`) acquire, read, and release idempotency plus unsupported schema rejection, single-use `allow-once` token (`GrantAllowOnce`, `ConsumeAllowOnce`) input validation, action scoping, mismatch preservation, default action and TTL, and expiry cleanup, `VerifyReceipt` with an explicit `--head` commit ref and option-like ref rejection, Excluded Mode enforcement, and unescaped secret-redacting JSON marshaling.

### internal/sweepreceipt/receipt_test.go

- `TestSweepReceiptHashExemptVsCodeChange`: Verifies that `ComputeNonExemptTreeHash` computes single-pass raw-diff hashes with `context.Canceled` propagation, treats exempt-only branches as zero-change exits, preserves the hash and valid receipt across exempt-only commits, immediately invalidates the receipt on non-exempt code edits, and avoids falsely exempting POSIX filenames containing literal backslashes.
- `TestSweepReceiptVerifyEnforcesAllRequiredPassesIncludingRefactoring`: Verifies `ComputeRequiredReviewPasses` across profile and trigger combinations, input validation for invalid passes and severity tallies, fail-closed `VerifyReceipt` errors when required passes such as `security-audit` or `refactoring` are missing or report non-zero findings or severity counts, stamp preservation when re-recording a pending receipt for the same hash, and minimal receipt creation for pre-commit `fix-verify` stamps.
- `TestSweepReceiptVerifyEnforcesHardBan3DistinctTriager`: Verifies independent-triager enforcement across orchestration modes and profiles, failing closed when triage or any stamped reviewer pass omits a non-empty agent identifier or when triage matches any reviewer pass (including `refactoring`) under `subagents` or `auto` on non-`light` profiles while permitting matching agent identifiers under `single-agent` or `light`.
- `TestSweepReceiptModeExcludedAndJSONHardening`: Verifies fail-closed `ModeExcluded` handling without disk or git side effects, non-mutating secret redaction, guaranteed non-nil slices, and unescaped HTML across exported `sweepreceipt` JSON marshalers, custom home-directory isolation from ambient external state variables, fail-closed rejection of oversized receipts, Global Mode subdirectory alignment and Project Mode sub-project isolation, monotonic required-pass preservation and `always` audit-mode verification, staged-diff binding for pre-commit `fix-verify`, `allow-once` duplicate-hook grace windows, concurrent lock serialization, stale lock recovery, and Windows-only transient `allow_once.lock` error classification (`AllowOnceTransientWindowsLockErrClassification`).
- `TestSweepReceiptVerifierReleaseAndModelFloorEnforcement`: Verifies `ComputeRequiredReviewPasses` conditional inclusion of `verifier` and `release-manager` across profiles and zero-change exits, `StampPass` rejection of invalid model tiers or efforts, `VerifyReceipt` fail-closed enforcement of pass model/effort floors and distinct-triager isolation against `verifier` and `release-manager` alongside advisory warnings for fallback or omitted model metadata, and `VerifyPreCommitFixVerify` triage floor enforcement with fallback advisories.
- `TestAllowActionModelInheritAndFallbackReasonRedaction`: Verifies `AllowActionModelInherit` registration, single-use `GrantAllowOnce` and action-scoped `ConsumeAllowOnce` behavior, and secret redaction on `PassStamp.FallbackReason` during JSON marshaling.
- `TestSweepReceiptProfileScaledEnforcementAndFixVerifyHardBan3`: Verifies profile-scaled `StampPass` and `VerifyReceipt` enforcement across `light`, `standard`, and `strict` profiles (including `severity_tally`, `tier_map`-scoped `model_tier`/`effort`, `--fallback-reason`, `loaded_skill`, and bundled `maldrek-*` rejection) plus `VerifyPreCommitFixVerify` distinct-triager enforcement against all stamped reviewer passes.
- `TestStampPassArchitectRequired`: Verifies `StampPass` persists `ArchitectRequired` on triage stamps with findings, rejects the flag on non-triage passes or clean triage stamps, and preserves redaction copying.
- `TestVerifyReceiptGlobalModeFailsClosedOnMissingGitInRepo`: Verifies Global Mode `VerifyReceipt` fails closed when a repository contains a git root on disk rather than returning a zero-change exit on git execution errors.
- `TestReceiptAndFixVerifyRejectInvalidOrSelfReferentialBaseRef`: Verifies `StampPass`, `VerifyReceipt`, and `VerifyPreCommitFixVerify` fail closed on explicit invalid or self-referential base refs via static `ValidateWorkflowBaseRef`.
- `TestVerifyReceiptCrossBranchHeadAndTargetBranch`: Verifies `VerifyReceipt` and `VerifyPreCommitFixVerify` validate base refs against explicit target branches and resolved head refs or raw commit object IDs, allowing cross-branch verification from the default branch while failing closed on self-referential base and target pairs.
- `TestSweepReceiptBuildExemptPatternsGlobalModeZeroExempt`: Verifies `buildExemptPatterns` returns no exempt patterns in Global and Excluded modes while preserving Project Mode exemptions.
- `TestMultiHarnessTierMapIsolationReceipts`: Verifies receipt stamping, receipt verification, pre-commit fix-verification, observed spawn matching, and `with_tier_map` requirements isolate per-domain `tier_map` overrides to the active observed or `MALDREK_HARNESS` harness while degrading multi-harness lists and unknown harness IDs safely.
- `TestObservedSpawnHarnessIsolationAndFallbackWindow`: Verifies observed spawn lookup isolates entries per harness and applies the fallback eligibility window safely without cross-harness leakage.
- `TestRequiresModelFlagsSingleAgent`: Verifies `requiresModelFlags` skips explicit model requirements cleanly under `single-agent` orchestration.
- `TestComputeLiveGitHashBatchedAndPreResolvedTreeHash`: Verifies batched `computeLiveGitHashWithMeta` metadata parity, pure pre-resolved `computePreResolvedGitHash` reuse without spawning git, and fail-closed `ReceiptError` rejection of malformed tree hashes or mismatched `ZeroChangeExit` values.

### internal/sweepreceipt/spec_test.go

- `TestReadSpecFileBoundedSecurity`: Verifies bounded regular-file spec reads accept valid files, reject directories, oversized payloads, NUL bytes, and invalid UTF-8, and redact secrets from error messages.
- `TestValidateArchitectSpec`: Verifies deterministic Goldmark-based validation of the ordered canonical sections, non-empty content outside HTML comments, secret scanning, normalized proposed-path checks against protected and blocked globs and new package/subsystem directories across canonical container roots, open-decisions detection, and model/effort floor validation.
- `TestSpecBranchKey`: Verifies deterministic branch-key derivation rejects invalid ref names and prevents path-separator, traversal, Unicode, and case-collision conflicts.
- `TestSpecStoreSaveLoadHasClearAndConcurrency`: Verifies zero-footprint external spec store persistence, monotonic revisions with bounded history retention, excluded-mode fail-closed writes and zero-I/O reads, idempotent clearing, and concurrent lock safety.
- `TestArchitectSpecRound2Regressions`: Verifies Round 2 regression fixes across Architect Spec validation, normalization, containment, and external store handling.
- `TestReadBranchSpecMetaPureFS`: Verifies pure-filesystem Architect Spec metadata reading returns persisted revision metadata without creating external directories and handles absent or excluded repositories cleanly.
- `TestSpecComprehensivenessGates`: Verifies Architect Spec validation rejects unfilled placeholders outside code spans, enforces section structural anchors, requires verbatim Before/After or fenced diffs for protected files, and requires explicit policy glob naming in `Hard-Blocker & Trust-Boundary Check`.
- `TestSpecExplicitnessGatesLinearPrecomputationParity`: Verifies linear precomputation in protected-file and policy-glob explicitness gates preserves exact pass and fail parity across case-sensitive and case-insensitive matching.
- `TestMultiHarnessTierMapIsolationArchitectSpec`: Verifies `ValidateArchitectSpec`, `SaveBranchSpec`, `verifyArchitectSpawnProvenance`, and `ResolveObservedArchitectHarness` isolate per-domain `tier_map` overrides and fallback floor messages to the active observed or `MALDREK_HARNESS` harness without cross-harness override leakage.
- `TestMultiHarnessSpecIsolationAndProvenanceHardening`: Verifies `latestObservedArchitectHarness` stops at the newest valid-timestamp `architect` entry even when empty-harnessed while ignoring malformed timestamps, `SaveBranchSpec`, `verifyArchitectSpawnProvenance`, and `ResolveSpecHarnessScope` prioritize explicit harness overrides over stale observed spawns (with `ModeExcluded` returning empty and invalid env values falling back), provenance checks never fall through to older other-harness spawns, and legacy empty-harness entries inherit explicit `opts.Harness`.
- `TestExtractLabeledSectionValueOrderedAndATXSubheadings`: Verifies labeled section extraction handles ordered lists and ATX subheadings cleanly in Architect Spec parsing.
- `TestArchitectProvenanceInheritAllowedWhenNotEnforcedOrModelFlagsNotRequired`: Verifies architect spawn provenance allows inherited models when enforcement is disabled or explicit model flags are not required.

### internal/sweepreceipt/workflow_test.go

- `TestAllowActionWorkflowOverrideRegistered`: Verifies the `workflow-override` allow-once action is registered in valid allow actions.
- `TestComputeRequiredReviewPassesForWorkflow`: Verifies required review pass calculation follows the explicit independent triage flag rather than hardcoded profile names.
- `TestWorkflowFullLifecycleAndAllDefenses`: Verifies the per-branch workflow state machine lifecycle, allowed and forbidden phase transitions, escape-hatch defenses, task locking, reconciliation after git drift, and spawn-log verification.
- `TestWorkflowEdgeCasesModeExcludedDetachedAndJSONRedaction`: Verifies excluded-mode zero-footprint pass-through, detached HEAD refusal, secret redaction, and non-escaping JSON serialization with non-nil slices.
- `TestReadBranchWorkflowPersistsExemptBoundHeadSHARefresh`: Verifies `ReadBranchWorkflow` with reconciliation enabled persists benign exempt-commit `BoundHeadSHA` refreshes on disk without reporting drift or emitting warnings while keeping dry-run reads side-effect-free.
- `TestConfigDrivenModelOverrideSovereignty`: Verifies receipt verification and architect spawn provenance honor configured model floor enforcement and explicit user tier-map domain overrides.
- `TestWorkflowTaskResetPlanConfirmLockingAndPreResolvedGit`: Verifies stale in-loop task resets with failed-task lock preservation, plan-confirmation relaxation and exact owner-confirm prompts across planning and architect-revision phases, default-branch initialization refusal, corrupt-state rejection, zero-write dry-run mutations, and pre-resolved git workflow reads.
- `TestWorkflowTriageArchitectTriggersAndTransitionGuards`: Verifies deterministic triage-to-architect escalation triggers, triage stamp architect-required propagation, failed in-loop task escalation, persisted spec revision seeding, required triage stamp gating, and fail-closed transition guards across the workflow statechart (including removal of the post-loop direct return edge).
- `TestWorkflowSweepCleanTriageTriggersAndBaseRefValidation`: Verifies `MarkWorkflowSweptClean` mutates strictly from `S7` without demoting later phases, `MarkWorkflowTriageFindings` and `AdvanceBranchWorkflow` evaluate deterministic triggers in `S7A`, and static workflow base-ref validation fails closed on self-referential refs.
- `TestWorkflowTargetBranchBaseRefTaskAndReceiptHardening`: Verifies target-branch ref binding, base-ref locking across workflow and sweep operations, task slot and terminal-status guards, post-loop resets, locked implementation transitions, and explicit receipt base-ref validation.
- `TestWorkflowCrossBranchBindingAndDeliveryHeadRef`: Verifies workflow live-Git resolution binds to the explicit target branch ref rather than `HEAD` and passes the target branch head ref when verifying delivery.
- `TestWorkflowTaskSlotPhaseBindingRunningGuardAndPostLoopReset`: Verifies workflow task recording enforces slot-to-phase binding, prevents `running` status from overwriting terminal statuses or zeroing findings, and resets `post_loop` tasks on drift and rework.
- `TestWorkflowBaseRefAndSweepMarksFailClosedOnFatalGitError`: Verifies `MarkWorkflowSweptClean` and `MarkWorkflowTriageFindings` fail closed on fatal git errors rather than silently skipping sync or assuming unborn `HEAD`.
- `TestInitBranchWorkflowNormalizedDefaultBranchAndCancelledCtx`: Verifies `InitBranchWorkflow` normalizes configured default branch names when refusing default-branch initialization and fails closed on cancelled contexts.
- `TestS7AToS4FromS9AndSweepGateOff`: Verifies reopening implementation from triage without a fresh triage stamp succeeds when entered from post-sweep review or when sweep gating is disabled, while continuing to require a triage stamp when entered from active sweep under enforced sweep gating.
- `TestReadBranchWorkflowRejectsMismatchedOrEmptyBasePreResolvedLiveGit`: Verifies `ReadBranchWorkflow` refuses to reuse pre-resolved live git state with an empty or mismatched base ref when a branch workflow locks its base ref.
- `TestZeroChangeExitWorkflowProgressionAndMarkWorkflowSweptClean`: Verifies exempt-only zero-change exits progress cleanly from checkpoint and sweep phases into post-sweep, post-loop, or delivery phases while preserving zero-change binding across workflow reads and keeping non-zero checkpoint calls as no-ops.
- `TestWorkflowS6ToS8UnderSweepGateOffResetsStaleTasksAndBindsClean`: Verifies advancing from checkpoint to post-sweep verification with sweep gating disabled binds the live commit hash and tree hash, marks the commit clean, and resets stale in-loop and post-loop tasks.
- `TestWorkflowS8BToS6DriftReconciliationAndPersistence`: Verifies live git drift during loop-boundary adjustment transitions cleanly back to checkpoint as uncommitted-unswept and persists reconciliation, while failing closed without drift.
- `TestWorkflowS6ToS10UnderSweepGateOff`: Verifies transitioning from the checkpoint phase directly to delivery succeeds when `workflow.sweep_gate` is disabled (while still enforcing clean in-loop and post-loop tasks and denying non-empty diffs when sweep gating is enforced), matching sibling checkpoint-to-post-sweep transitions and next-step guidance.
- `TestWorkflowAutomaticSyncNoOpWhenStateMachineOff`: Verifies `SyncWorkflowAfterSpecSave`, `MarkWorkflowSweptClean`, and `MarkWorkflowTriageFindings` return cleanly without mutating or failing on stale mismatched-base workflow files when `workflow.state_machine` is off (for both explicit and lazily loaded configuration).
- `TestDescribeWorkflowPhaseS8BAccuracy`: Verifies `DescribeWorkflowPhase` for `S8B` reports unconfirmed clean task removal as allowed and removing owner-confirmed or non-clean tasks without override as forbidden.
- `TestRecordWorkflowTaskS8UnfrozenSpawnFreshness`: Verifies `RecordWorkflowTask` rejects stale pre-`S8` unfrozen spawns, accepts fresh post-`S8` unfrozen spawns even across sibling `S8` self-transitions, fails closed on missing or unparseable timestamps or absent non-self `S8` history entries, and preserves exact tree-hash matching for frozen spawns.
- `TestWorkflowLifecycleDriftTaskAndHintRegressions`: Verifies workflow state machine regressions across transition guards, task recording, and clean-sweep binding invariants.
- `TestAdvanceBranchWorkflowPreResolvedGitReuse`: Verifies `resolveWorkflowLiveGit` populates pre-resolved tree hash and `ZeroChangeExit` metadata, `AdvanceBranchWorkflow` reuses pre-resolved git state on implicit-branch transitions and delivery completion, and explicit branch-mismatch errors remain enforced.
- `TestWorkflowDeliveryCleanupSummaryAndHooks`: Verifies `AdvanceBranchWorkflow` delivery cleanup skips under dry-run, `--no-clean`, and disabled config, keeps delivery successful while redacting secrets and recording warnings on cleaner errors, populates summary totals and warnings on success, and pins `AllowOnceLockStaleAge`.
- `TestAcquireLockAtUnlockIdempotent`: Verifies repeated calls to the `unlock` closure returned by `acquireLockAt` are idempotent and do not remove a subsequent lock holder's lockfile.

### internal/templates/templates_test.go

- `TestRenderedRulesBlockByteExactParityAndConfigPointers`: Verifies that rendered managed rule blocks stay compact under Antigravity's size limit, point generically to `.maldrek.toml` and `.maldrek.local.toml` without baking defaults, and remain deterministic across custom configs.
- `TestCopilotFrontmatterSyncAndRenderTargetContent`: Verifies Copilot `applyTo` YAML frontmatter synchronization, `CRLF` preservation, and target content rendering.
- `TestAllStarterDocScaffolds`: Verifies all starter document scaffolds (`docs/intent.md`, `docs/how-it-works.md`, `docs/tests.md`, `docs/findings.md`, `docs/findings/README.md`, and `docs/nits/README.md`) contain generic config pointers and expected headings.

### internal/testparity/parity_test.go

- `TestCheckTestsParityMatchingPythonAndTSXIgnoringHelperSections`: Verifies parity checking across multi-language test files while ignoring non-file helper Markdown sections.
- `TestCheckTestsParityReportsMissingExtraWrongSectionDuplicates`: Verifies accurate reporting of missing tests, extra entries, wrong-section entries, and duplicate entries.
- `TestCheckTestsParityIgnoreGlobsAndBackslashesAndOverlappingRoots`: Verifies `tests.ignore_globs` matching, normalized slash handling, and deduplication across overlapping test roots.
- `TestCheckTestsParityRejectsOutsideAbsoluteAndCyclicTestRoots`: Verifies fail-closed rejection of out-of-repo, absolute, anchored, and cyclic symlink test roots.
- `TestCheckTestsParityMissingDocsStillDiscoversTestsAndDocReaders`: Verifies that an absent `docs.tests` file still runs test discovery and doc-reader detection.
- `TestCheckTestsParitySkipsSymlinksInTestsAndBlocksSymlinkedDocs`: Verifies that symlinked test files are skipped safely while symlinked `docs.tests` targets fail closed.
- `TestCheckTestsParityDocsDirectoryCrossFileDuplicatesAndNonUTF8`: Verifies directory-based `docs.tests` scanning, cross-file duplicate detection, and non-UTF-8 error reporting.
- `TestCheckTestsParityUnsupportedFilesAndOversizedTestFile`: Verifies reporting of unsupported test file conventions and fail-closed parse errors on oversized test files.
- `TestScaffoldPreservesSourceOrderRoundTripsAndSanitizesControls`: Verifies that `check-tests --scaffold` preserves exact source order, round-trips cleanly to passing parity, and sanitizes control characters.
- `TestR1_8SinglePassRootContainmentPythonSyntaxRustZigParity`: Verifies single-pass root-confined file reads, Python syntax error reporting, and Rust/Zig content-based matching parity.
- `TestR1_9IgnoreGlobsSubtreePruningAndNonPruningEdgeCases`: Verifies safe directory subtree pruning for `ignore_globs` without over-pruning partial or recursive matches.
- `TestR2_5ConsecutiveSlashGlobsNeverOverPrune`: Verifies that ignore globs containing consecutive slashes normalize cleanly and never over-prune directories.
- `TestR3PythonDocReaderBudgetOverflowFailsClosed`: Verifies that Python doc-reader budget exhaustion reports a parse error and fails closed rather than silently skipping checks.
- `TestTestParityReportMarshalJSONRedactsSecrets`: Verifies that `TestParityReport` JSON marshaling disables HTML escaping, emits non-nil empty slices for zero values, and redacts embedded secrets without mutating caller structs.
- `TestApplyScaffoldToTestsDoc`: Verifies atomic `docs.tests` stub creation and splicing under sorted headings while preserving existing test descriptions and fenced code blocks, dry-run parent safety, stale-entry and empty-section pruning under `--prune-extra`, symlink and path-traversal refusal, and structured JSON invariants.

### internal/testparsers/cfamily_parsers_test.go

- `TestCFamilyFileMatchers`: Verifies filename and path matchers for C-family and mainstream language test files.
- `TestPythonDiscoveryTopLevelAsyncClassesUnittestAndOptOut`: Verifies Python test discovery for top-level sync/async functions, `pytest` and `unittest` classes, and `__test__ = False` opt-outs.
- `TestPythonDocReaderScanning`: Verifies lexer-backed Python doc-reader detection across direct reads, `Path` expressions, variable aliases, and negative `tmp_path` fixtures.
- `TestPythonParserOnRealRepoTestsDir`: Verifies the Python test parser against representative fixture test suites without false positives or parse failures.
- `TestJSTSDiscoveryLiteralsModifiersGenericsAndTemplates`: Verifies JavaScript/TypeScript test discovery across string literals, template literals, `.only`/`.skip`/`.each` modifiers, nested `describe` scopes, and generic type arguments.
- `TestGoDiscovery`: Verifies Go `Test*` function discovery while excluding helpers, benchmarks, fuzzers, and non-test functions.
- `TestRustDiscovery`: Verifies Rust `#[test]` and async test attribute discovery across standalone tests and nested modules.
- `TestJavaDiscovery`: Verifies Java JUnit/TestNG test annotation discovery across classes and nested test suites.
- `TestKotlinDiscovery`: Verifies Kotlin test annotation discovery including backtick-quoted method names and nested classes.
- `TestCSharpDiscovery`: Verifies C# xUnit, NUnit, and MSTest attribute discovery across classes and namespaces.
- `TestSwiftDiscoveryAndLinearPerformance`: Verifies Swift XCTest and Swift Testing discovery plus linear-time lexing on extended string delimiters.
- `TestPHPDiscoveryPHPUnitAndPest`: Verifies PHP test discovery for both PHPUnit class methods/annotations and Pest `test`/`it`/`describe` calls.
- `TestCFamilyParsersRejectInvalidUTF8AndOversizedFiles`: Verifies C-family test parsers reject invalid UTF-8 input and oversized files safely.

### internal/testparsers/niche_scripting_a_test.go

- `TestNSACppDiscoveryAndMatcher`: Verifies C++ test file matching and discovery across GoogleTest, Catch2, and Doctest macros.
- `TestNSAZigDiscoveryAndMatcher`: Verifies Zig file matching and `test "..."` block discovery.
- `TestNSADartDiscoveryAndMatcher`: Verifies Dart test file matching and `group`/`test`/`testWidgets` discovery.
- `TestNSAGleamDiscoveryAndMatcher`: Verifies Gleam test file matching and `*_test` function discovery.
- `TestNSAScalaDiscoveryAndMatcher`: Verifies Scala test file matching and ScalaTest/MUnit/ZIO Test discovery.
- `TestNSAElixirDiscoveryAndMatcher`: Verifies Elixir ExUnit file matching and `describe`/`test` discovery.
- `TestNSARubyDiscoveryMatcherAndLinearPerformance`: Verifies Ruby RSpec, Minitest, and Rails test discovery along with linear-time parsing performance.
- `TestNSALuaDiscoveryAndMatcher`: Verifies Lua test file matching and Busted `describe`/`it` discovery.
- `TestNSAPerlDiscoveryAndMatcher`: Verifies Perl test file matching and `subtest`/Test::Class discovery.
- `TestNSAOversizedAndUTF8FileGuards`: Verifies niche scripting test parsers reject oversized and invalid UTF-8 files safely.

### internal/testparsers/python_r2_test.go

- `TestPyR2_R1_8_DiscoverAndScanPythonSource`: Verifies parity between single-pass combined Python discovery/scanning and standalone helpers across valid, doc-reading, and syntax-error sources.
- `TestPyR3_DocReaderBudgetOverflowFailsClosed`: Verifies that Python doc-reader budget overflow returns an error across file scanners and adapter hooks while convenience helpers degrade cleanly.

### internal/testparsers/registry_test.go

- `TestRegistryCanonicalAdaptersAndContracts`: Verifies that the parser registry exposes unique canonical adapters with complete matchers, discovery functions, and doc-reader checkers.
- `TestRegistryUnsupportedTestFileRe`: Verifies classification of unsupported test-file naming conventions versus supported and non-test files.
- `TestRegistryAdapterForFileAll27Languages`: Verifies `AdapterForFile` resolution across every supported test language.
- `TestRegistryMatchAdapterAndSourceHooks`: Verifies test-parser registry adapter lookup and source-file discovery hook dispatch.

### internal/testparsers/scripting_enterprise_iac_test.go

- `TestBatsDiscoveryHandlesQuotedTagsHeredocsCommentsAndDynamicTitles`: Verifies Bats `@test` discovery across quoted titles, tags, heredocs, comments, and dynamic titles.
- `TestPowerShellDiscoveryHandlesPesterDescribeContextItHereStringsAndSubexpressions`: Verifies PowerShell Pester discovery across `Describe`/`Context`/`It` blocks, here-strings, and subexpressions.
- `TestRDiscoveryHandlesTestthatDescribeItRawStringsAndKeywordArgs`: Verifies R `testthat` discovery across `describe`/`it`/`test_that`, raw strings, and keyword arguments.
- `TestVBNetDiscoveryHandlesXUnitNUnitMSTestInterpolatedStringsREMAndBrackets`: Verifies VB.NET discovery across xUnit/NUnit/MSTest attributes, interpolated strings, `REM` comments, and bracketed identifiers.
- `TestSQLDiscoveryHandlesPgTAPtSQLtDollarQuotesBracketIdentsAndComments`: Verifies SQL test discovery for pgTAP and tSQLt across dollar-quoted strings, bracketed identifiers, and SQL comments.
- `TestCOBOLDiscoveryHandlesCobolcheckTestsuitesTestcasesFixedAndFreeComments`: Verifies COBOL `cobolcheck` `TESTSUITE`/`TESTCASE` discovery across fixed-form and free-form comments.
- `TestTerraformDiscoveryHandlesHCLJSONTofutestHeredocsAndInterpolations`: Verifies Terraform and OpenTofu `run` block discovery across HCL, JSON, heredocs, and template interpolations.
- `TestRegoDiscoveryHandlesV0V1RulesHelpersRawAndTemplateStrings`: Verifies OPA Rego `test_*` rule discovery across v0 and v1 syntax, helper rules, raw strings, and template strings.
- `TestHelmDiscoveryHandlesUnittestSuitesMultidocBlockScalarsAndNestedKeys`: Verifies Helm unittest YAML suite and test discovery across multi-document streams, block scalars, and nested keys.
- `TestScriptingEnterpriseIaCRejectsOversizedFiles`: Verifies scripting, enterprise, and IaC test parsers reject oversized files safely.

### internal/testparsers/shared_r2_test.go

- `TestSharedR2LanguageAdapterSourceHooks`: Verifies `LanguageAdapter` single-pass source discovery and doc-reader hooks.
- `TestSharedR2ScopeNode`: Verifies persistent parent-linked `ScopeNode` construction, formatting, and immutability.
- `TestSharedR2ScopeNodeJoinedLenAndCache`: Verifies cached joined-length calculation and prefix memoization for nested `ScopeNode` chains.
- `TestSharedR2TestOutputBudget`: Verifies cumulative output-budget accounting and fail-closed overflow errors.
- `TestSharedR2DelimTable`: Verifies precomputed delimiter lookup tables for fast linear-time balanced scanning.
- `TestSharedR2CFamilyNestedInterpolationCompact`: Verifies compact C-family nested-interpolation scanning terminates cleanly without excessive recursion or memory growth.

### internal/testparsers/shared_test.go

- `TestTypesAndReadTestFileUTF8`: Verifies core parser result types and bounded UTF-8 file reading behavior.
- `TestDecodeCStringAndRustCharLiteral`: Verifies C-style string escape decoding and Rust character-literal vs lifetime disambiguation.
- `TestTokenizeCFamilyCommentsStringsAndSkipHelpers`: Verifies C-family tokenization across comments, strings, raw literals, and balanced-delimiter skip helpers.
- `TestLooksLikeDocRef`: Verifies repository documentation path detection while excluding non-doc fixtures and temporary paths.
- `TestStripCommentsPreservingLines`: Verifies comment stripping preserves exact line numbers across all comment styles.
- `TestDocReadersAcrossAllLanguagesAndEdgeCases`: Verifies doc-reader detection across all supported languages for positive doc-reading cases and negative fixture cases.
- `TestDocReadersVariableTrackingShadowingAndRebinding`: Verifies doc-path variable tracking, local shadowing, and rebinding to non-doc paths.
- `TestDocReadersLinearTimeOnPathologicalInputs`: Verifies linear-time doc-reader scanning on pathological inputs without backtracking stalls.
- `TestCheckFileForDocReadersAndMakeChecker`: Verifies file-level doc-reader scanning wrappers and language checker constructors.

### internal/testutil/budget_test.go

- `TestLinearBudget`: Verifies `-race`-aware linear-time test budget scaling, minimum floor clamping for non-positive or sub-floor inputs, overflow protection, and `RaceEnabled` build-tag consistency.

### internal/testutil/gittemplate_test.go

- `TestCloneGitRepoAndCommitFile`: Verifies `CloneGitRepo` materializes a clean default-branch repository with deterministic local config and sample hooks removed, and `CommitFile` stages and commits nested files cleanly.
- `TestCloneSeededGitRepoCachesAndIsolates`: Verifies `CloneSeededGitRepo` runs the seed callback once under concurrent callers, isolates materialized clones from subsequent mutations, and writes snapshotted git object files with owner-writable permissions.
- `TestCloneSeededGitRepoDoesNotPoisonOnFailedSeed`: Verifies a failed or panicking seed callback leaves the template cache slot unpopulated so a later caller retries seeding and succeeds cleanly.
- `TestCloneSeededGitRepoRejectsSymlink`: Verifies `snapshotTemplateDir` rejects symlinks encountered in a template directory to preserve cross-platform compatibility.
- `TestSetBranchPureFS`: Verifies `SetBranchPureFS` switches branches without spawning git across unborn repositories, loose refs, packed refs, and detached `HEAD` states while preserving commit OIDs.
- `TestWriteMinimalGitDirPureFS`: Verifies `WriteMinimalGitDirPureFS` creates minimal `.git/HEAD`, `refs/heads`, and `objects` layout for pure-FS detection tests without spawning git.
- `TestRunGitWithEnvAndStdin`: Verifies `RunGitWithEnv` applies caller environment overrides and `RunGitWithStdin` pipes stdin to `git hash-object` with output matching `ComputeGitBlobOIDSHA1`.
- `TestComputeGitBlobOIDSHA1`: Verifies `ComputeGitBlobOIDSHA1` computes canonical lowercase hex SHA-1 git blob object IDs for empty and text payloads.

### internal/timeutil/timeutil_test.go

- `TestValidateTimezone`: Verifies validation of `"local"`, `"UTC"`, and IANA timezone names while rejecting invalid identifiers.
- `TestFormatTimestamp`: Verifies timestamp formatting across explicit timezones, `"local"`, and twelve-hour versus twenty-four-hour clock formats.
- `TestFormatTimestampErrors`: Verifies clean error reporting on unsupported clock formats and invalid timezones.
- `TestDetectLocalTimezone`: Verifies local timezone detection from environment variables and `/etc/localtime` symlinks with safe fallback to `"UTC"`.
- `TestNowFormatted`: Verifies current-time formatting delegates cleanly through configured timezone and clock-format settings.

### internal/version/semver_test.go

- `TestParseSemVer`: Verifies `ParseSemVer` accepts valid SemVer strings (with optional lowercase `v` prefix, surrounding spaces, prerelease, and build metadata up to the length limit) and rejects empty, oversize, control-character, dev, uppercase/double-prefix, leading-zero, wrong-segment-count, malformed prerelease/build, and overflowing inputs.
- `TestSemVerStringAndIsPrerelease`: Verifies `SemVer.String` formats parsed versions canonically without a `v` prefix and `IsPrerelease` distinguishes prerelease tags from stable releases with or without build metadata.
- `TestCompareSemVer`: Verifies `CompareSemVer` enforces SemVer precedence ordering, ignores build metadata, compares arbitrarily long numeric prerelease identifiers without integer overflow, and orders numeric prerelease identifiers before alphanumeric ones.
- `TestIsNewerStableRelease`: Verifies `IsNewerStableRelease` reports newer stable releases across patch, minor, major, and prerelease-to-stable transitions while suppressing equal, older, prerelease-latest, dev, and malformed versions.

### internal/version/version_test.go

- `TestFormatted`: Verifies that `version.Formatted` renders the `maldrek <version>` banner using both default and overridden version values.

### tools/bump-version/bump_test.go

- `TestParseSemVerValidAndInvalid`: Verifies semantic version parsing for valid releases and rejection of malformed or prerelease inputs.
- `TestBumpPatchUpdatesFilesAndKeepsSecurityMinorValid`: Verifies patch bumps update all managed version files while keeping the `SECURITY.md` supported minor line valid.
- `TestBumpMinorAndMajorUpdateSecurityAndMarketplace`: Verifies minor and major bumps update `SECURITY.md` supported versions, plugin manifests, and marketplace metadata consistently.
- `TestExplicitVersionAndNonIncreasingRejection`: Verifies explicit version targets succeed when strictly increasing and fail closed when equal or lower than the current version.
- `TestInvalidDateRejectedBeforeWriting`: Verifies malformed release dates are rejected prior to mutating any file on disk.
- `TestEmptyUnreleasedRejectedUnlessAllowEmptyChangelog`: Verifies that empty `CHANGELOG.md` unreleased sections fail closed unless `--allow-empty-changelog` is passed.
- `TestDuplicateChangelogVersionRejected`: Verifies that re-using an already released version heading in `CHANGELOG.md` is rejected.
- `TestDryRunValidatesWithoutModifyingFiles`: Verifies `--dry-run` performs full validation without modifying repository files.
- `TestCheckPassesAndDetectsDriftAcrossAllManagedFiles`: Verifies `--check` passes when all managed version files align and flags drift across any mismatched file.
- `TestExtractNotesReturnsTrimmedBodyAndRejectsMissingOrEmpty`: Verifies `--extract-notes` returns trimmed changelog release notes and rejects missing or empty version sections.
- `TestCRLFLineEndingsPreservedAcrossAllFiles`: Verifies `CRLF` line endings are preserved verbatim across all updated version files.
- `TestAtomicPrevalidationAndRollbackOnMidWriteFailure`: Verifies pre-validation catches errors before writing and rolls back cleanly if a mid-write failure occurs.
- `TestChangelogPreservesLeadingIndentationAndRejectsWhitespaceOnly`: Verifies changelog entry formatting preserves leading indentation while rejecting whitespace-only unreleased sections.
- `TestBumpOnlyFlagsAndMutuallyExclusiveModesRejected`: Verifies rejection of mutually exclusive CLI modes and bump-only flags combined with `--check` or `--extract-notes`.
- `TestManifestHashMatchesBumpResultAndVerifyManifestHash`: Verifies `--manifest-hash` and `--verify-manifest-hash` across text and JSON modes, confirming digest parity with `BumpResult.BumpManifestSHA256`, post-bump digest changes, and fail-closed rejection of mismatched digests, malformed hex inputs, tampered managed files, and symlinked targets.
- `TestVerifyOnlyManagedDirtyAndPorcelainParsing`: Verifies NUL-delimited `git status --porcelain=v1 -z` parsing (including spaces, renames, copies, and malformed entries) and `--verify-only-managed-dirty` passing on clean or managed-only dirty trees while failing closed on unexpected untracked, modified, renamed out-of-scope, non-git, or symlinked paths.
- `TestListManagedFilesSortedAndSymlinkChecked`: Verifies `--list-managed-files` outputs deterministic sorted managed file paths across static and specialist-bearing repositories in text and JSON modes while failing closed on missing or symlinked managed files.
- `TestCheckValidatesChangelogKeepAChangelogInvariants`: Verifies `--check` validates `CHANGELOG.md` Keep a Changelog invariants including single leading `## [Unreleased]`, valid release heading syntax and SemVer strings, valid calendar dates, strictly descending unique release versions, non-empty release history, and alignment between the latest release heading and `version.go`.

### tools/check-docs-parity/parity_test.go

- `TestCheckDocsParity_PassingSyntheticRepo`: Verifies `CheckDocsParity` succeeds across all parity checks with non-empty checked-file coverage and no violations on a complete synthetic repository generated from compiled Go truth.
- `TestCheckDocsParity_CLICommandsDrift`: Verifies CLI command parity detection flags missing leaf commands, bracket-grouped and brace-grouped nested subcommands in `docs/configuration.md`, and missing top-level command groups in `skills/maldrek-init/SKILL.md`.
- `TestCheckDocsParity_ConfigSchemaAndAllowlistDrift`: Verifies configuration parity detection catches missing sectioned keys (even when an identical leaf name exists in another section) and missing local allowlist entries across `docs/configuration.md` and `skills/maldrek-init/SKILL.md`.
- `TestCheckDocsParity_HarnessesAndBlueprintsDrift`: Verifies harness and canonical specialist blueprint parity detection flags omitted harness IDs and missing blueprint domains across `README.md`, `docs/how-it-works.md`, and `docs/configuration.md`.
- `TestCheckDocsParity_PRTargetRulesDrift`: Verifies PR target-rule parity detection catches omitted non-releasable paths, missing rolling-release sections, undocumented `.github/` releasable exceptions in `AGENTS.md`, and renamed or missing AST declarations in `tools/check-pr-target/check.go`.
- `TestCheckDocsParity_LegacyPythonDriftAndChangelogExclusion`: Verifies legacy Python/PyPI packaging drift detection catches obsolete install commands and removed `src/stewardkit/` paths in active docs and skills while excluding historical `CHANGELOG.md` entries.
- `TestRunCLI_ExitCodesAndJSONEnvelopeContract`: Verifies `check-docs-parity` CLI exit statuses and output contracts across passing human/JSON runs (non-nil empty arrays and disabled HTML escaping), parity drift failures, missing-repository JSON error envelopes, unknown flags or unexpected positional arguments, and `--help`.
- `TestExtractDocumentedConfigKeys_NestedTierMapSubtables`: Verifies `extractDocumentedConfigKeys` registers `specialists.tier_map` from both prose and fenced TOML subtable headers (`[maldrek.specialists.tier_map.<harness>]`) without polluting the `specialists.*` namespace with nested tier or domain value keys.
- `TestCheckDocsParity_SpecialistRoutingInventoryCounts`: Verifies `check-docs-parity` inventory collectors include the local-allowlist specialist routing keys, all verifier/release and specialist routing schema keys, the complete canonical specialist blueprint domain registry, and the `skills blueprints` and `user-config set-tier` CLI command paths.

### tools/check-pr-target/check_test.go

- `TestIsNonReleasablePathClassification`: Verifies path classification separating releasable product files from non-releasable maintenance paths.
- `TestMainUnconditionallyBlocksSameRepoReleaseNextAndForkSpoofing`: Verifies that PRs targeting `main` unconditionally block same-repo `release/next` heads and spoofed fork branches.
- `TestMainBlocksReleasableFilesIncludingReadmeWithoutOverride`: Verifies that PRs targeting `main` fail when touching releasable files including `README.md` without an override label.
- `TestMainAllowsOverrideLabelsCaseInsensitively`: Verifies case-insensitive recognition of `allow-main` and `hotfix` override labels on `main`-targeted PRs.
- `TestReleaseNextRequiresReleasableFileOrOverrideOrEmpty`: Verifies that `release/next`-targeted PRs require at least one releasable file, an `allow-release` override label, or an empty diff.
- `TestCopilotInstructionsReleasableWhileWorkflowsNonReleasable`: Verifies that `.github/copilot-instructions.md` is treated as releasable while other `.github/` workflow files remain non-releasable.
- `TestRenamedReleasablePreviousFilenameCaught`: Verifies that renamed files check both current and previous filenames so moving a releasable file cannot bypass target guards.
- `TestFilesJSONFileSupportsStringsObjectsAndPaginatedSlurp`: Verifies PR changed-file JSON parsing across string arrays, GitHub API file objects, and paginated array-of-arrays inputs.
- `TestNonGuardedBaseBranchAlwaysPasses`: Verifies that PRs targeting non-guarded branches pass without restriction.
- `TestInvalidCLIAndJSONInputsExitCleanly`: Verifies fail-closed error handling on invalid CLI flags and malformed JSON inputs.
- `TestRequireChangelogGateAndRecommendedFields`: Verifies `--require-changelog` enforcement on `release/next` PRs touching releasable files, pass-through when `CHANGELOG.md` is updated or case-insensitive `skip-changelog` is applied, non-bypass by `allow-release` on releasable changes, human stderr remediation output, and accurate `recommended_base` and `required_labels` fields across blocked and allowed cases.
- `TestFromGitDiffLocalClassifierAndPolicyEvaluation`: Verifies `--from-git-diff` standalone local branch classification and combined policy evaluation across releasable, non-releasable, and cross-boundary renamed diffs, fail-closed rejection of invalid git refs, `--require-changelog` / `skip-changelog` interaction, and NUL-delimited `git diff --name-status -z` parsing edge cases.

### tools/internal/toolio/toolio_test.go

- `TestToolIOWriteIndentedJSONAndEmitError`: Verifies `WriteIndentedJSON` HTML-unescaped indented JSON encoding and `EmitError` JSON, write-fallback, and stderr text error reporting modes.

### tools/render-manifests/manifests_test.go

- `TestRenderChecksumsAndHomebrewFormula`: Verifies deterministic rendering of SHA-256 checksums across all release archive targets and the optional prebuilt binary Homebrew formula.
- `TestMissingExtraEmptyAndSymlinkArchivesRejected`: Verifies fail-closed rejection when release archives are missing, extra, empty, or symlinked.
- `TestInvalidSemVerAndRepoInjectionRejected`: Verifies rejection of malformed SemVer versions, unsafe GitHub repository slugs, and symlinked checksum or Homebrew output targets.
