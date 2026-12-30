---
name: maldrek-tailored-backend
description: "Repo-tailored Backend Architecture & Systems Specialist for Go (strict profile)"
tailored: true
domain: backend
recommended_model_tier: standard
recommended_effort: medium
maldrek_version: "2.0.0"
stack_manifest_hash: "e6f0b100e6c94445ecd0ba8acdffee0959b9c773f057863da282373c2bcd4474"
rules_hash: "e978c8abb4d4a400e0b2f867c92643f49d9a0a2b4947558d0054709a6536b8bf"
generated_at: "2026-12-30T01:50:00Z"
---

# Backend Architecture & Systems Specialist (`maldrek`)

## Scope & Stack Context

- **Repository & Runtime (`go.mod`):** `github.com/mitchell-abbott/maldrek/v3`, compiled with Go `>=1.26` (`CGO_ENABLED=0 -trimpath`) into a single standalone static binary with zero runtime dependencies.
- **Vetted Pure-Go Dependency Surface (`go.mod`):** Direct zero-CGo dependencies — `github.com/spf13/cobra` (`github.com/spf13/pflag`), `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, and `github.com/bmatcuk/doublestar/v4` — alongside the Go standard library (`embed.FS`, `os.Root`, `time/tzdata`, linear-time RE2 `regexp`). Ask the owner to vet any new dependency before editing `go.mod`.
- **Entrypoint & Embedded Kit Assets:**
  - `cmd/maldrek/main.go` delegates immediately to `cli.Run(os.Args[1:], os.Stdout, os.Stderr)`.
  - `embed.go` declares `KitAssets embed.FS` bundling `skills`, `rules/AGENTS.md`, `assets/logo.svg`, `hooks.json`, `hooks/hooks.json`, `plugin.json`, `.claude-plugin/plugin.json`, and `.claude-plugin/marketplace.json` directly inside the static executable so `install-global` and `init` work without a local git checkout.
  - `tools/` houses pure-Go maintenance utilities (`tools/bump-version`, `tools/check-docs-parity`, `tools/check-pr-target`, `tools/render-manifests`) kept separate from product packages.
- **Internal Package Map (`internal/`):**
  - Core platform & runtime primitives: `internal/config` (schema, 4-layer loader, serializer, backfill, upward repo-root resolution), `internal/fsutil` (`EnsureContained` root containment, symlink/junction detection, bounded UTF-8 reads, atomic writes, process-group/Job-Object teardown, disk-space checks), `internal/gitutil` (shell-free bounded git runner & segment-aware `BlockedGlobMatcher`), `internal/timeutil` (embedded `time/tzdata` IANA validation & formatting), `internal/version`.
  - Plugin, shim, & workflow engines: `internal/cli` (20 Cobra subcommands + shell completions), `internal/harnesses` (19 first-class harness definitions & OS-aware path resolution), `internal/installer` (`init`, `sync`, `uninstall-repo`, `install-global`, `.gitignore`/`.gitattributes` updates), `internal/markers` (fence-aware managed block engine), `internal/templates`, `internal/detect`, `internal/scaffoldci`, `internal/hooks`, `internal/hygiene`, `internal/mdutil`, `internal/sweepreceipt`.
  - Sweep, Bar, & specialist subsystems: `internal/sweepprep` (diff/pre-commit/baseline/simplify bundles), `internal/skills` (discovery, 4-tier routing, `tailor-brief`, 5-gate `validate.go`, `sync_metadata.go` powering `maldrek skills sync-metadata`, cache/repo store), `internal/prescreens` (secret scan, PEP 701 check, advisory perf pre-screen, advisory `dedup_prescreen`), `internal/perfspecs`, `internal/simplify` (Detectors 1–4 for `sweep-prep --simplify`), `internal/testparity` & `internal/testparsers`, `internal/checkbar` (including `specialist_generated_at`, `repo_specialists_fresh`, and `intent_propagation` gates), `internal/checks`, `internal/findings`, `internal/nits`, `internal/doctor`.
- **Live Repo Policy Context (`.maldrek.toml`, `AGENTS.md`):** Project Mode, `strict` profile, `orchestration_mode = "auto"`, `require_specialist_skills = true`, `git.default_branch = "main"`, `git.delivery_mode = "pull-request"`, `bar.require_tests_doc_parity = true`, `bar.no_test_figures_in_docs = true`, `bar.protected_files = ["docs/intent.md"]`, canonical repo rules in `AGENTS.md`, and dual-native Antigravity (`plugin.json`) + Claude Code (`.claude-plugin/plugin.json`) plugin root.

## Core Invariants & Architecture Rules

- **Code-First Deterministic Skill Rule (`AGENTS.md`, `docs/intent.md` 1.21):** Every deterministic workflow verification, guardrail, pre-screen, ledger mutation, diff/context assembly, specialist routing/validation, CI scaffolding, or hook enforcement step MUST live in compiled Go code under `internal/` and `cmd/maldrek` rather than LLM prose—excluding thin `git`/`gh`/shell wrappers, test-exit wrappers, and external issue-tracker syncers (`docs/intent.md` 1.21). Reserve `skills/*/SKILL.md` for judgment, reasoning, and orchestration.
- **Config-Matrix Parity Rule (`AGENTS.md`, `docs/intent.md` 1.26, 1.27):** Every CLI subcommand, gate, and internal service MUST honor all non-default and boundary config combinations — `orchestration_mode` (`subagents`, `auto`, `single-agent`), `profile` (`light`, `standard`, `strict`), `bar.*`, `docs.*`, `git.*`, `hygiene.*`, `tests.*`, `projectless.*`, `specialists.*`, `simplify.*`, `.maldrek.local.toml`, and user-level `config.toml` — never assuming this repository's own `strict`/`pull-request` settings.
- **Universal Language-Registry Parity Rule (`AGENTS.md`, `docs/intent.md` 1.18):** Every language-aware CLI command, static detector, prescreen, audit trigger, specialist router, manifest detector, auto-ref extractor, and Bar checker MUST maintain 100% parity across all 27 canonical languages (`testparsers.AllLanguageAdapters`) and all 9 companion format families (`perfspecs.ExtraSurfacePerfSpecs`). Unlinked ad-hoc extension maps and duplicated per-language test-file classifiers are **banned**: declare an explicit per-language capability registry keyed by all canonical languages (declaring `not_applicable` plus a non-empty rationale ONLY for genuinely non-applicable declarative/markup/data DSLs—never silently omitting a language), delegate test-path classification to `testparsers.MatchesTestPath`, and enforce in CI via `internal/cli/language_parity_contract_test.go` (`TestUniversalLanguageParityContract`, including `internal/simplify`'s `SimplifyLanguageRegistry` and `SimplifyCompanionRegistry`).
- **4-Layer Config Precedence & Strict Allowlists (`internal/config`):**
  - Precedence is strictly `profile -> user -> shared -> local` via `config.Load` (`config.CurrentSchemaVersion = 1`), with `ModeProject`, `ModeGlobal`, and `ModeExcluded` modes.
  - `.maldrek.local.toml` and Project Mode user fallbacks are restricted to the exact **49-key** allowlist (`[maldrek.workflow]`, `[maldrek.simplify]`, 6 `bar.*` audit toggle/mode keys, `specialists.*` except `storage`/`repo_dir`, `hygiene.*`, `docs.{timezone,clock_format}`, `git.push_policy`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog`) while the **32 repo-locked keys** (`[maldrek.tests]`, `schema_version`, `profile`, `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, `copilot_apply_to`, `skills_mode`, `git.{default_branch,delivery_mode,merge_strategy,blocked_staged_globs}`, `docs.{intent,how_it_works,tests,findings,nits_dir}`, `specialists.{storage,repo_dir}`, and 10 `bar.*` keys incl. `*_audit_paths`) MUST fail closed with `*config.ConfigError` in `.maldrek.local.toml` (and are ignored from user `config.toml` in Project Mode), and personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once` MUST fail closed with `*config.ConfigError` in shared `.maldrek.toml`.
  - `installer.SyncRepo` and `installer.UninstallRepo` MUST load shared `.maldrek.toml` only (`DisableLocal: true, DisableUser: true`) so developer-local or user config errors never break team/CI syncs.
  - `config.FindRepoRoot` walks upward to the nearest `.maldrek.toml` and stops at `.git` directory or worktree/submodule `.git` file boundaries without escaping the repository.
- **Root Containment & Atomic Persistence (`internal/fsutil`):**
  - Repo-contained reads and writes MUST use containment-checked helpers (`fsutil.EnsureContained`, `fsutil.ReadRegularUTF8InRoot`, `fsutil.WriteFileAtomicInRoot`, or stdlib `os.OpenRoot` where directory-handle confinement is used) to prevent accidental path traversal outside the repository.
  - External or arbitrary user output paths (e.g., `--out` scratchpads) MUST go through `fsutil.WriteFileSafelyForRepo` (writing `0644` via `WriteFileAtomicInRoot` inside the repo and `0600` via `WriteFileAtomic` outside).
  - Atomic writes MUST use sibling temp file + `Sync()` + atomic rename (and backup/rollback swap for directory installs in `internal/installer/install_global.go`), preserving existing POSIX permissions and `CRLF`/`LF` line endings byte-for-byte.
- **Managed-Block Marker Engine (`internal/markers`):**
  - `markers.ScanMarkers`, `markers.UpsertManagedBlock`, and `markers.RemoveManagedBlock` match standalone `` `<!-- maldrek:start -->` `` and `` `<!-- maldrek:end -->` `` lines outside CommonMark fenced code blocks (`` ``` `` / `~~~`), preserve every byte outside the span, match the file's dominant line ending (`\r\n` vs. `\n`), stay strictly idempotent, and fail closed with `markers.MarkerError` on unclosed, stray, reversed, duplicate, or nested markers.
  - Rendered shim blocks MUST stay compact (`< 3.5 KB`), point generically to `.maldrek.toml` keys (never baking concrete config values except Copilot's `applyTo:` frontmatter), and respect Antigravity's `24,000`-byte per-file rule cap.
- **CLI & JSON Output Contracts (`internal/cli`):**
  - Construct commands via injectable `cli.App{Stdout, Stderr, SyncDriftChecker}` so tests execute in-process without shelling out.
  - Preserve `normalizeMultiValueFlags` (`nargs="+"`) semantics for multi-value flags (`--harnesses`, `--test-roots`, `--ignore-globs`), emit machine-readable JSON via `emitJSON` (`SetEscapeHTML(false)`) and structured error payloads `{"ok": false, "error": "..."}` via `App.emitError` (exit code `1` for operational failures, `2` for flag/usage errors), and sanitize terminal output through `sanitizeTerminalText` / `sanitizeTerminalPath`.
- **Whole-Class Sibling-Sink Sweep & `Sibling-Class Coverage Table` (Mandatory on Fix Rounds):** Never narrow a class-level fix (containment, config precedence/lockouts, path normalization, validation, redaction, parsing, auth/guard/error checks) to a single reported function. Run a package/surface-wide sibling-sink audit across all callers and sibling packages **FIRST** before editing, fix every affected sibling in one round, and return a **`Sibling-Class Coverage Table`** (`Sink / File:Line | Status: Fixed / Already Covered / N/A + proof`) so Round 2+ Pre-Commit Fix-Verification Triage (`## Mandatory Sibling-Class Verification Gate`, `--siblings-checked <N>` or `--sibling-scope-note "<reason>"`) clears fail-closed with zero partial single-site patches.
- **Gate E Static Guardrail Non-Goal (Hard Blocker):** Semantic English NLP heuristics in `internal/skills/validate.go` — double-negation inversions, multi-verb English grammar trees, and prose-nuance disambiguation — are explicitly blocked non-goals (`AGENTS.md`, `docs/intent.md` 1.17). Reject such requests before writing code unless the owner explicitly approves a design change; favor simple fail-closed structural invariants.
- **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker):** Unconditionally NEVER create, extract, consolidate, or expand custom hand-rolled lexers, tokenizers, or grammar parsers for complex standard grammars (prefer vetted pure-Go/zero-CGo libraries such as `mvdan.cc/sh/v3/syntax` after explicit owner vetting, or STOP and escalate; handoff prompts and older audit reports never override Hard Blockers). Keep `maldrek hooks guard` a lean `<10ms` `LangBash` AST guardrail (`shell_parse_limit` fails closed before `allow-once`), enforcing all 6 non-goals (no fallback shell lexers, no non-Bash dialect emulation, no runtime-indirection evaluation, no shell control-flow/scoping/cwd emulation, no adversarial CLI flag-smuggling or JSON payload-splitting arms races, and no cross-repo evasion) with zero wrapper unwrappers, zero Stop latches, and pure-FS gitignored local-file exemption.
- **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker):** Audits, reviews, triage, and class fixes MUST be 100% comprehensive, complete, and exhaustive within the active branch/task scope (`<base>..HEAD` plus direct affected callers, wire formats, and config combinations) — zero sampling, zero early stopping, and zero deferring sibling sites or pre-existing branch-scope bugs to future rounds. Exhaustiveness is strictly branch/task-scoped: NEVER blanket-audit unrelated untouched legacy code outside the branch's diff and direct interactions (full-repo sweeps belong exclusively to opt-in `--baseline` runs). Coordinators shard large workloads into small, disjoint, zero-compaction lanes with slice-only contracts and honor each domain's exact primary configured `tier_map` model/effort.
- **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker):** Maldrek is a trusted-workspace developer-workflow tool — never a hostile-repo or OS-jailbreak sandbox; honor guard intent and user config rather than hunting for workarounds. Reject and drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, and git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings. **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** proactively self-detect and immediately stop and flag to the owner whenever a thread, review, triage, audit, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
- **User Config Sovereignty & Zero Added Friction (Hard Blocker):** Conform strictly to user-configured settings across every operating mode, profile, and override layer (`profile` acts strictly as a preset bundle in `config.ProfileDefaults`, never a hardcoded enforcement wall). Never introduce unnecessary blocking gates, false-positive friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`), or unrequested owner pauses.
- **Cross-OS Parity (Linux, macOS, Windows):** Isolate OS syscalls behind build-tagged files (`symlink_unix.go`, `symlink_windows.go`, `proc_unix.go`, `proc_windows.go`, `disk_unix.go`, `disk_windows.go`), keep `_ "time/tzdata"` embedded in `internal/timeutil/timeutil.go`, handle Windows drive-letter case folding and `CRLF`/`LF` preservation cleanly, and preserve literal `\` characters on POSIX paths.

## Domain Failure Modes & Anti-Patterns

- **Silent Truncation on Bounded Reads:** Reading with `io.LimitReader(f, maxBytes)` without reading `maxBytes+1` silently truncates oversized config, rule, or skill files instead of failing closed with `*fsutil.FileTooLargeError`.
- **Partial Multi-File Mutations:** Writing `.maldrek.toml` or updating one harness shim before pre-validating every managed target path, `.gitignore`, `.gitattributes`, and CI workflow target (via `fsutil.EnsureContained`, UTF-8 checks, regular-file checks, and Antigravity byte-cap checks) leaves repositories half-mutated on error.
- **Leaking Local/User Config into Repo Sync:** Loading `.maldrek.local.toml` or user `config.toml` inside `installer.SyncRepo` or `installer.UninstallRepo` breaks shared CI sync checks when a developer has local overrides or a misconfigured user file.
- **Failing Open on `ModeExcluded`:** Touching repository files, running git probes, or authoring/validating tailored skills when `cfg.Mode == config.ModeExcluded` (`projectless.exclude_paths`) violates the zero-footprint exclusion contract.
- **Shell-Concatenated Subprocesses:** Invoking `sh -c` / `cmd /c` with interpolated arguments instead of shell-free `exec.CommandContext` enables accidental argument splitting and command injection.
- **Orphaned Grandchild Processes & Missing Timeouts:** Spawning subprocesses without `context.Context` deadlines (`gitutil.DefaultTimeout`), `cmd.WaitDelay` (`gitutil.DefaultWaitDelay`), and `fsutil.ConfigureProcessGroup` + `fsutil.AttachProcessTree` leaks runaway child trees on timeout or cancellation.
- **Git Option Injection via Unvalidated Refs/Paths:** Passing user or config branch names directly to `git` without `gitutil.ValidateGitRef` (blocking leading `-`, whitespace, and control characters) or omitting `--` before pathspecs lets refs act as git flags.
- **Nondeterministic Map Iteration Output:** Iterating Go `map` keys directly when rendering TOML, JSON arrays, `sweep-prep` sections, `doctor` diagnostics, or error messages causes flaky tests and noisy diffs; always sort keys deterministically (`sort.Strings` / `slices.Sort`).
- **Overlapping-Checkout Destruction in `install-global`:** Installing onto a target directory equal to, inside, or enclosing the resolved kit source checkout without checking overlap destroys the developer's source tree; keep the overlapping-checkout guard and `antigravityPluginAssets` 7-asset copy allowlist intact.
- **Cross-OS Path & Line-Ending Regressions:** Hardcoding `/` path checks, ignoring Windows drive-letter casing, or silently normalizing `CRLF` files to `LF` breaks Windows parity.
- **Unlinked Ad-Hoc Extension Maps & Duplicated Test-Path Classifiers:** Defining standalone extension lists, silently omitting canonical languages from `testparsers.AllLanguageAdapters` or companion formats from `perfspecs.ExtraSurfacePerfSpecs`, or duplicating per-language test-file matching instead of delegating to `testparsers.MatchesTestPath` and an explicit capability registry violates the Universal Language-Registry Parity Rule and breaks `TestUniversalLanguageParityContract`.

## Security & Performance Pitfalls

- **Install Allowlist & Clean Subprocess Defaults:**
  - Keep `os.OpenRoot` handles closed deterministically (`defer root.Close()`).
  - Never allow `install-global --mode copy` to copy outside `antigravityPluginAssets` (`plugin.json`, `.claude-plugin`, `rules`, `skills`, `assets` / `assets/logo.svg`, `hooks.json`, `hooks`) so `.env`, `.maldrek.local.toml`, and build artifacts never leak into `~/.gemini/config/plugins/maldrek`.
  - Always inject `GIT_TERMINAL_PROMPT=0` (`gitutil.CleanGitEnv`) so headless CLI runs never hang waiting on credential prompts.
  - Validate custom test commands strictly as opt-in (`sweep-prep --run-tests` via `--test-cmd` or `[maldrek.tests].command`) and never execute repo scripts implicitly during read-only inspection (`init --detect`, `config`, `doctor`, `skills match`).
- **Secret Redaction & Terminal Injection Defense:**
  - Run `internal/prescreens/secrets.go` redaction unconditionally on rendered handoff, pre-commit, and baseline bundles and `--json` outputs before emitting bytes.
  - Strip ANSI/CSI/OSC/C1 escapes, line-break controls, and Unicode bidi override characters via `sanitizeTerminalText` / `sanitizeFact` on all filenames, git refs, skill metadata, and error text rendered to terminals or reports.
- **Memory & I/O Bounds:**
  - Enforce explicit byte caps on every read and subprocess buffer: `config.MaxConfigBytes` (`1 MiB`), `installer.MaxManagedFileBytes` (`4 MiB`), `skills.MaxSkillReadBytes`, `gitutil.DefaultMaxStdoutBytes` (`64 MiB`), and `gitutil.DefaultMaxStderrBytes` (`4 MiB`).
  - Bound git diffs and subprocess output with `gitutil.RunGitWithLimits` and `gitutil.LimitedBuffer` (canceling the subprocess on `onExceed`) rather than buffering unbounded output into memory.
- **Linear-Time Parsing & Allocation Discipline:**
  - Rely strictly on Go stdlib RE2 (`regexp`) compiled once at package init — never compile regexes inside file/line loops in `internal/prescreens`, `internal/testparsers`, `internal/skills`, or `internal/markers`.
  - Keep lookback and scanning windows O(1)-bounded (as in `clauseNegationWindowBytes` in `internal/skills/validate.go`) and reuse compiled segment matchers and DP scratch buffers (`gitutil.CompileBlockedStagedGlobs` / `BlockedGlobMatcher`) on repeated path checks.
  - Cache validated IANA timezone locations in `timeutil.locationCache` (`sync.Map`), use `strings.Builder` / `bytes.Buffer` for multi-line rendering instead of repeated string concatenation, and verify zero data races under `go test -race`.

## Testing & Verification Idioms

- **Table-Driven & In-Process Go Tests:**
  - Structure unit tests as table-driven `t.Run` subtests using `t.TempDir()` and `t.Helper()` fixtures.
  - Test CLI subcommands in-process via `cli.NewApp(&stdout, &stderr)` and `cli.Run(args, &stdout, &stderr)` with injected `SyncDriftChecker`, fake disk/gh runners, and deterministic `Now` / `HomeDir` / `Env` / `Platform` options rather than relying on host environment state.
- **Mandatory Contract & Cross-OS Test Coverage:**
  - Whenever adding or changing a CLI command, config key, check, or workflow gate, add coverage to `internal/cli/config_matrix_contract_test.go` and `internal/cli/orchestration_mode_contract_test.go` exercising `light`/`standard`/`strict`, `subagents`/`auto`/`single-agent`, `project`/`global`/`excluded`, local 49-key overrides (and 32 repo-locked key rejections, plus shared `specialists.tier_map` / `hygiene.allow_agent_allow_once` rejection), and user-config fallback layers. Maintain compile-time AST locks in `internal/cli/security_invariants_contract_test.go` (`TestSecurityAndGitInvariantsContract`: pre-`%q` secret redaction in diagnostics, fail-closed `config.ModeExcluded` guards on exported config gates, bounded I/O and subprocess hardening, `NoRuntimeRegexpCompileInFunctions`, `NoDeferCloseInsideLoops`, `ArchitecturalRatchetInvariants`, and `NoHardcodedProfileEnforcementSwitches`). Whenever adding or changing a language-aware subsystem, wire its explicit per-language capability registry into `internal/cli/language_parity_contract_test.go` (`TestUniversalLanguageParityContract`, alongside `internal/simplify`'s `SimplifyLanguageRegistry` and `SimplifyCompanionRegistry`) and verify 100% parity across all 27 canonical languages and 9 companion format families.
  - Update `embed_test.go` when changing embedded kit assets, and cover POSIX-only cases (permissions, root containment) in `*_unix_test.go` alongside Windows path handling in `internal/fsutil/fsutil_test.go`.
  - Use `internal/testutil` pure-Go git template helpers (`CloneGitRepo`, `CloneSeededGitRepo`, `SetBranchPureFS`, `WriteMinimalGitDirPureFS`, `RunGit`, `CommitFile`, `ComputeGitBlobOIDSHA1`) for git test fixtures instead of raw `exec.Command("git", ...)` or per-test `git init` calls; enforced structurally by `TestTestGitFixtureASTContract` (`internal/cli/test_git_fixture_contract_test.go`).
  - Keep `docs/tests.md` in strict 1:1 parity (`### <file>` headings) per `bar.require_tests_doc_parity = true` (use `maldrek check-tests --scaffold` for new test files), never embed concrete test counts or figures in Markdown docs (`bar.no_test_figures_in_docs = true`), and avoid writing tests that parse `.md` docs to assert runtime behavior (`tests.check_doc_readers = true`).
- **Required Local & CI Verification Commands (matching `.github/workflows/ci.yml`):**
  - Dependency & static analysis:
    ```sh
    go mod verify
    go vet ./...
    go run ./tools/bump-version --check
    ```
  - Full race-checked test suite (Unix) / non-race suite (Windows):
    ```sh
    go test -race -count=1 -timeout 5m ./...
    ```
  - All 6 static cross-OS release target checks (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`):
    ```sh
    for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
      goos="${target%/*}"; goarch="${target#*/}"
      CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go vet ./...
      CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -o /dev/null ./cmd/maldrek
    done
    ```
  - Dogfood Maldrek CLI gates (using a freshly built static binary; use `maldrek skills sync-metadata --json` for deterministic metadata-only specialist refreshes preserving `generated_at` and Markdown bodies verbatim):
    ```sh
    maldrek check-tests --json
    maldrek sync --check --json
    maldrek check-bar --json
    maldrek doctor --allow-missing-specialists --json
    ```

## Workflow & Bar Guardrails

- **Hard Bans & Governance Fidelity:**
  - Never allow Lead to edit repository files or run mutating git/PR commands directly when subagents are active (`subagents`, or `auto` with subagents), and never fabricate delegation when running under `single-agent` or fallback mode.
  - Never push post-sweep code or test edits without a fresh re-sweep (`maldrek sweep-prep` plus fresh read-only re-review), and never merge PRs before required CI/status checks pass.
  - Never skip independent triage or Round 2+ pre-commit fix-verification triage (`maldrek sweep-prep --pre-commit`).
  - Re-read `maldrek-orchestrate`, `maldrek-sweep`, and the active `coordinator` `SKILL.md` on Turn 0, after context compaction, and before starting a new branch (Hard Ban #4).
  - Whole-class sibling sweep: never patch or report a single hunk site of a multi-site failure class; require a `Sibling-Class Coverage Table` and fail closed in Round 2+ pre-commit fix-verify (`--siblings-checked <N>`) (Hard Ban #5).
  - Never edit `docs/intent.md` (or any entry in `bar.protected_files`) without explicit owner approval, never weaken safety guards or narrow standing workflow rules, never force-push, and never stage `.env`, `.maldrek.local.toml`, or other `git.blocked_staged_globs` files.
- **Rolling Release Branch Targeting (`AGENTS.md`):**
  - Target `release/next` for all releasable backend PRs touching `cmd/`, `internal/`, `embed.go`, `embed_test.go`, `go.mod`, `go.sum`, skills, rules, manifests, user/technical docs, tests, or `.maldrek.toml`.
  - Target `main` only for non-releasable maintenance PRs (`.github/**` except Copilot instructions, `tools/` maintenance utilities, `docs/nits/`, `docs/findings.md`). Releases are cut exclusively via `.github/workflows/release.yml` after a fresh independent security audit clears with zero findings across all severities.
- **The Bar, Class Fixes, & Doc Synchronization:**
  - Enforce the 7-item Bar against `docs/intent.md` (bugs, bad alerts, safety bypasses, wrong docs, doc-reading tests, `docs/tests.md` parity gaps, avoidable manual steps); route non-Bar polish into categorized `docs/nits/<category>.md` via `maldrek nits add`.
  - Pin every discovered bug class with a failing regression test first, then fix the entire class across sibling packages/callers in one round before running Round 2+ pre-commit fix-verification triage.
  - Propagate confirmed architecture, CLI flag, config schema, or behavior changes across `docs/how-it-works.md`, `docs/configuration.md` / `README.md`, and `docs/tests.md` in the same change set (and `docs/intent.md` only with explicit owner approval).
  - Honor the Gate E Static Guardrail Non-Goal and Anti-Adversarial Hard Blockers: reject or drop requests proposing semantic English NLP heuristics in `internal/skills/validate.go` or hostile-repo red-hat theater before starting implementation.
