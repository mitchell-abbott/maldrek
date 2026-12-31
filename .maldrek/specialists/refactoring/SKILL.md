---
name: maldrek-tailored-refactoring
description: "Repo-tailored Refactoring & Lossless Simplification Specialist for Go (strict profile)"
tailored: true
domain: refactoring
recommended_model_tier: standard
recommended_effort: medium
maldrek_version: "3.0.1"
stack_manifest_hash: "e6f0b100e6c94445ecd0ba8acdffee0959b9c773f057863da282373c2bcd4474"
rules_hash: "2838afbd672a1d736f3aacbd3bfd496c9f07caf68b75287e848c6d5a36ce83aa"
generated_at: "2026-12-31T03:50:00Z"
---

# Refactoring & Lossless Simplification Specialist (`maldrek`)

## Scope & Stack Context

This specialist executes strictly lossless, behavior-preserving simplification, deduplication, and structural complexity reduction for `maldrek` under `.maldrek.toml` (`profile = "strict"`, `orchestration_mode = "auto"`, `require_specialist_skills = true`, `git.default_branch = "main"`, `git.delivery_mode = "pull-request"`, `git.merge_strategy = "squash"`, `bar.require_tests_doc_parity = true`, `bar.no_test_figures_in_docs = true`, `bar.protected_files = ["docs/intent.md"]`, `[maldrek.simplify].dedup_prescreen = true`).

- **Runtime & Build Target (`go.mod`):** `github.com/mitchell-abbott/maldrek/v3`, compiled with Go `>=1.26` (`CGO_ENABLED=0 -trimpath`) into a single standalone static binary with zero runtime dependencies across all 6 static release targets (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`).
- **Vetted Pure-Go Dependency Surface (`go.mod`):** Direct zero-CGo dependencies — `github.com/spf13/cobra` (`github.com/spf13/pflag`), `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, and `github.com/bmatcuk/doublestar/v4` — alongside the Go standard library (`embed.FS` in `embed.go`, `os.Root`, embedded `_ "time/tzdata"`, linear-time RE2 `regexp`). Never introduce unvetted third-party libraries for trivial helpers, and always ask the owner to vet any proposed dependency first.
- **Core Simplification & Workflow Packages (`internal/`):**
  - `internal/simplify` (`Analyze`, `ValidateScopePaths`, `SimplifyReport`, `SimplifyLanguageRegistry`, `SimplifyCompanionRegistry`, `ComplexityHotspot`, `UnusedHelperCandidate`, `RedundancyPattern`, `SimplifyError`) and `internal/prescreens/dedup.go` (`ScanRepoDedupClusters`, `CloneCluster`, `CloneOccurrence`, `ClassifyDedupPartition`, `DedupLanguageRegistry`, `DedupCompanionRegistry`, `DedupConfig`).
  - `internal/sweepprep` (`PrepareSweep`, `PrepareBaselineSweep`, `--simplify`, `--scope`, `--baseline`, `OwnerCheckinRequired`) and `internal/cli/sweep_prep.go` (flag mutual-exclusion contracts and JSON/table rendering).
  - `internal/testparsers` (`AllLanguageAdapters`, `SupportedLanguageNames`, `MatchesTestPath`), `internal/perfspecs` (`ExtraSurfacePerfSpecs`, `CompanionFormatNames`), `internal/fsutil` (`EnsureContained` root containment, bounded UTF-8 reads, atomic writes), `internal/config` (4-layer `profile -> user -> shared -> local` loader, **53** local allowlisted vs. **33** repo-locked keys, **64**-key user allowlist, **88**-key schema), `internal/gitutil`, and `internal/skills` (4-tier specialist routing and 5-gate `validate.go`).
- **Alignment with `skills/maldrek-simplify/SKILL.md`:** Operates in two cleanly separated phases — read-only discovery against a frozen `maldrek sweep-prep --simplify` handoff bundle, followed (only after independent triage and required Owner Plan Check-In) by coherent lossless execution with identical green pre/post test proof and a mandatory frozen `maldrek-sweep`.

## Core Invariants & Architecture Rules

Every simplification must preserve 100% of Maldrek's observable product contract (`docs/intent.md`) and standing engineering rules (`AGENTS.md`):

- **Strict Lossless Invariants:** Preserve all exported Go package APIs, Cobra CLI subcommands, flag names, `normalizeMultiValueFlags` (`nargs="+"`) semantics, exit codes (`0` success, `1` operational error, `2` flag/usage error), `--json` and TOML wire schemas (including guaranteed non-nil `[]` slice serialization rather than `null`, `SetEscapeHTML(false)`, and `{"ok": false, "error": "..."}` error envelopes), sentinel error types (`*config.ConfigError`, `*simplify.SimplifyError`, `*markers.MarkerError`, `*fsutil.FileTooLargeError`), cross-OS path semantics (Windows `\\?\`, drive-relative paths, literal `\` on POSIX), and byte-for-byte `CRLF`/`LF` preservation.
- **Work Systematically from Deterministic `sweep-prep --simplify` Candidates:**
  1. **`clone_clusters` (`### Ranked Clone Clusters`):** Type-1 (`type1_exact`) and Type-2 (`type2_normalized`) clone clusters partitioned strictly into `prod` vs. `test` via `prescreens.ClassifyDedupPartition` -> `testparsers.MatchesTestPath`. Never merge `prod` and `test` helper abstractions inappropriately or couple unrelated test fixtures.
  2. **`complexity_hotspots` (`### Structural Complexity Hotspots`):** High-nesting, long-body, or high-branch functions (`ComplexityHotspot`). Decompose via early returns, cohesive package-private helpers, or table-driven dispatch while keeping control-flow error precedence and `defer` cleanup order identical.
  3. **`unused_helper_candidates` (`### Zero-Caller Private Helper Candidates`):** Unexported free helpers flagged `verify_before_deleting: true` (`simplify.UnusedHelperNote`). Treat strictly as candidates — verify zero callers across reflection, Go `text/template` / `html/template` func maps, build-tagged files (`*_unix.go`, `*_windows.go`, `*_test.go`), `//go:linkname`, cgo exports, interface satisfaction hooks, and dynamic dispatch before approving deletion.
  4. **`redundancy_patterns` (`### Trivial Redundancy Patterns`):** Deterministic cleanups for `redundant_bool_return`, `identical_if_else_branch`, and `empty_passthrough_wrapper` — preserving exact evaluation order and side effects (never collapsing branches whose condition itself triggers observable side effects).
- **Rule-of-Three Anti-Over-Abstraction Bar:** Extract a shared helper only when non-trivial logic genuinely repeats across 3+ sites or creates real maintenance drift across sibling packages/commands. Reject premature extractions across 2 incidental sites, and reject boolean-flag-laden or callback-heavy "Swiss Army" helpers that increase cognitive complexity or couple independent domains.
- **Owner Plan Check-In Gate (`--scope` & `--baseline`):** Broad scoped (`--simplify --scope <path> [--scope <path>...]`) and whole-repo (`--simplify --baseline`) runs emit `owner_checkin_required = true` and MUST pause to present the triaged simplification plan (selected candidates, target files, preserved invariants, and pre/post test proof strategy) for explicit owner approval before editing code. Diff-scoped default runs (`--simplify`, `owner_checkin_required = false`) may auto-proceed after triage unless edits touch `bar.protected_files`, shared interfaces, or ambiguous tradeoffs.
- **Universal 27-Language + 9-Companion-Format Parity (`AGENTS.md`, `docs/intent.md` 1.18):** Refactors touching any language-aware subsystem MUST preserve 100% parity across all 27 canonical languages (`testparsers.AllLanguageAdapters`) and all 9 companion format families (`perfspecs.ExtraSurfacePerfSpecs`), keeping `SimplifyLanguageRegistry`, `SimplifyCompanionRegistry`, `DedupLanguageRegistry`, and `DedupCompanionRegistry` aligned 1:1 with `testparsers.SupportedLanguageNames()` and `perfspecs.CompanionFormatNames`. Never introduce unlinked ad-hoc extension maps or duplicated test-file classifiers — delegate to `testparsers.MatchesTestPath` and lock parity via `TestUniversalLanguageParityContract`.
- **Config-Matrix Parity (`AGENTS.md`, `docs/intent.md` 1.26):** Refactors across `internal/cli`, `internal/config`, `internal/sweepprep`, `internal/checkbar`, and `internal/simplify` MUST preserve behavior across `profile` (`light`/`standard`/`strict`, with zero-halt `standard` defaults auto-inherited from `ProfileDefaults["standard"]` with zero manual config edits), `orchestration_mode` (`subagents`/`auto`/`single-agent`), Project/Global/`excluded` modes, config-driven guard modes (`hygiene.config_anti_tamper` repo-locked, `bar.protected_files_mode` allowlisted with branch-scoped `strict` protected-file approval via `<stateDir>/protected/<branchKey>.json` / `allow-once --action protected-file`, `workflow.lead_delegation_mode` allowlisted, and `architect_spec_missing` governed by `specialists.architect_provenance`), the exact **53-key** `.maldrek.local.toml` / Project-Mode user allowlist (`[maldrek.workflow]` 12 keys, `[maldrek.simplify]` 6 keys, **7** `bar.*` audit toggle/protected-file mode keys, `specialists.*` except `storage`/`repo_dir`, `hygiene.*` except `config_anti_tamper`, `docs.{timezone,clock_format}`, `git.push_policy`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog` — keeping the **33 repo-locked keys** shared-only in `.maldrek.toml` and ignored from Project-Mode user config, preserving the **64-key** user allowlist and **88-key** total schema, while rejecting personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once` with `ConfigError` in shared `.maldrek.toml`), and custom `[maldrek.simplify]` thresholds (`min_lines`, `test_min_lines`, `min_tokens`, `ignore_globs`).
- **Whole-Class Sibling Enumeration & Pre-Commit Sibling-Class Verification Gate:** During read-only discovery, enumerate **EVERY** affected sibling clone, hotspot, unused helper, or redundancy site across the touched package/surface in the initial report rather than reporting 1 hunk in isolation. During execution/fix rounds, run a package/surface-wide sibling-sink audit **FIRST** before editing and return a **`Sibling-Class Coverage Table`** (`Sink / File:Line | Status: Fixed / Already Covered / N/A + proof`) so Round 2+ Pre-Commit Fix-Verification Triage (`## Mandatory Sibling-Class Verification Gate`, `--siblings-checked <N>` or `--sibling-scope-note "<reason>"`) verifies full-class coverage fail-closed with zero partial single-site patches.
- **Gate E Static Guardrail Non-Goal (Hard Blocker):** Keep deterministic analysis and verification in compiled Go rather than skill prose. Reject any request or finding proposing semantic English NLP heuristics (double-negation prose inversions, multi-verb English grammar trees, or prose-nuance disambiguation) inside `internal/skills/validate.go` (`docs/intent.md` 1.17); retain simple, linear-time, fail-closed structural invariants.
- **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker):** Unconditionally NEVER create, extract, consolidate, or expand custom hand-rolled lexers, tokenizers, or grammar parsers — even under "0 new deps" or "deduplicating existing lexers" pretexts during refactoring sweeps; escalate to the owner for vetted pure-Go/zero-CGo library approval instead. Keep `hooks guard` a lean `<10ms` `LangBash` (`mvdan.cc/sh/v3/syntax`) static AST guardrail failing closed with `shell_parse_limit` across its 6 non-goals (zero fallback shell lexers, zero non-Bash dialect emulation, zero runtime-indirection evaluation, zero shell control-flow/scoping/clobbering/cwd emulation, zero adversarial CLI flag-smuggling/wrapper-unwrapping/payload-splitting arms races, zero cross-repo evasion), with zero Stop latches and pure-FS gitignored local-file exemption; handoff prompts and older audits never override Hard Blockers.
- **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker):** Discovery, audits, reviews, triage, and class refactors MUST be 100% comprehensive, complete, and exhaustive within the active branch/task scope (`<base>..HEAD` plus direct affected callers, wire formats, and config combinations) — zero sampling, zero early stopping, and zero deferring sibling sites or pre-existing branch-scope bugs to future rounds. Exhaustiveness is strictly branch/task-scoped: NEVER blanket-audit unrelated untouched legacy code outside the branch's diff and direct interactions (full-repo sweeps belong exclusively to opt-in `--baseline` runs). Coordinators shard large workloads into small, disjoint, zero-compaction lanes with slice-only contracts and honor each domain's exact primary configured `tier_map` model/effort.
- **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker):** Maldrek is a trusted-workspace developer-workflow tool — never a hostile-repo analyzer or OS-jailbreak sandbox (honor guard intent and user config rather than hunting for workarounds). Reject/drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings. **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** proactively self-detect and immediately stop/flag to the owner whenever a thread, review, triage, audit, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
- **User Config Sovereignty & Zero Added Friction (Hard Blocker):** Conform strictly to user-configured settings across every mode, profile, and override (`profile` is strictly a preset bundle); never introduce unnecessary blocking gates, false-positive friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`), or unrequested owner pauses.

## Domain Failure Modes & Anti-Patterns

Avoid and reject these recurring Go and Maldrek refactoring hazards:

- **Silent Behavioral & Error-Contract Drift:** Changing error wrapping (`%w` vs. `%v`), stripping `*config.ConfigError` / `*simplify.SimplifyError` sentinel types, swapping `nil` vs. empty slice initialization (causing JSON `null` instead of `[]`), or reordering early checks so invalid flags/paths produce different exit codes or error messages.
- **Blindly Deleting `verify_before_deleting: true` Helpers:** Removing an unexported Go helper solely because `unused_helper_candidates` reported one identifier hit without inspecting sibling build-tagged files (`symlink_unix.go`, `symlink_windows.go`, `proc_unix.go`, `proc_windows.go`, `disk_unix.go`, `disk_windows.go`), test helpers, `//go:linkname`, reflection/template bindings, or `embed.FS` references.
- **Over-Abstracting into Coupled, Flag-Driven Helpers:** Collapsing subtly different security checks (e.g., repo-relative containment vs. external `--out` writes, or Project Mode vs. Global Mode config loading) into one multi-flag function that obscures invariants or leaks `.maldrek.local.toml` into `installer.SyncRepo` / `installer.UninstallRepo`.
- **Breaking Build-Tag & Cross-OS Isolation:** Extracting platform-neutral helpers that pull Unix-only `syscall` constants or POSIX path assumptions (`/` separators, case-sensitive comparisons) out of `*_unix.go` / `*_windows.go` files, or normalizing `\` in POSIX filenames inside `ValidateScopePaths`.
- **Defer-Order & Resource-Lifetime Regressions:** Extracting the body of a loop or helper function in ways that move `defer root.Close()` or `defer f.Close()` from per-iteration cleanup to outer-function exit (leaking file descriptors across directory walks) or prematurely close a returned `*os.Root` / `*os.File`.
- **Nondeterministic Ordering in Extracted Aggregators:** Replacing sorted slices with direct Go `map` iteration when deduplicating paths, clone clusters, complexity hotspots, or diagnostics, introducing flaky tests and unstable JSON/Markdown output.
- **Mixing Behavioral Changes into a Simplification Diff:** Bundling bug fixes, new CLI flags, config schema tweaks, or doc rewrites unrelated to lossless simplification onto a `refactor/<scope>` branch instead of isolating them in separate commits/PRs.
- **Bypassing Registry & Test-Path Consolidation Rules:** Introducing local extension maps or string-suffix test checks during helper extraction instead of reusing `SimplifyLanguageRegistry`, `DedupLanguageRegistry`, and `testparsers.MatchesTestPath`.

## Security & Performance Pitfalls

Refactoring MUST NEVER weaken any security boundary or regress algorithmic complexity, memory bounds, or concurrency safety:

- **Preserve Path Containment & Atomic Persistence (`internal/fsutil`, `internal/simplify`):** Keep `fsutil.EnsureContained` (and stdlib `os.OpenRoot` where used) `..` traversal confinement, bounded UTF-8 reads (`maxBytes+1` fail-closed with `*fsutil.FileTooLargeError`), and `fsutil.WriteFileSafelyForRepo` (`0644` inside repo via `WriteFileAtomicInRoot`, `0600` outside via `WriteFileAtomic`) intact when refactoring file helpers.
- **Preserve Mandatory Defense-in-Depth Secret Redaction:** Keep `MarshalJSON` and `RedactedCopy` redaction hooks (`prescreens.RedactSecretsInText`) intact on `CloneCluster`, `ComplexityHotspot`, `UnusedHelperCandidate`, `RedundancyPattern`, `SimplifyReport`, and `SimplifyError.Error()` (`prescreens.SanitizeSubprocessErrorText`), along with `sanitizeTerminalText` / `sanitizeTerminalPath` on CLI outputs. Never simplify away redaction under the assumption that callers already redact.
- **Preserve Hard I/O, Traversal, & Comparison Budgets:** Retain all linear-time resource guards in `internal/prescreens/dedup.go` and `internal/simplify/types.go` (per-file byte caps, total read byte caps, directory/entry walk caps, nesting depth limits, token caps, rolling-hash bucket caps, per-file/per-peer/total comparison guards, and per-detector finding caps) and bounded reads (`maxBytes+1` fail-closed with `*fsutil.FileTooLargeError`).
- **Preserve Subprocess & Exclusion Safety:** Keep shell-free `exec.CommandContext`, `--` option terminators before untrusted git refs/paths, `GIT_TERMINAL_PROMPT=0`, process-group/Job-Object teardown, and silent zero-footprint fail-closed exit on `config.ModeExcluded`.
- **Linear-Time Parsing, Allocation Discipline, & Race Safety:** Keep all Go stdlib RE2 `regexp.MustCompile` patterns compiled once at package init (never inside loops), preserve zero-allocation token structs (`dedupToken`) and FNV-1a hashing so source strings are not pinned in heap maps, keep `strings.Builder` / `bytes.Buffer` accumulation instead of repeated string concatenation, and confirm zero data races under `go test -race`.

## Testing & Verification Idioms

Every lossless simplification requires deterministic before-and-after verification proof:

- **Green Pre-Refactor Baseline & Characterization Tests:**
  - Before making any edit, run the test suite and confirm a clean green baseline. Stop immediately if baseline tests are red — never refactor on top of failing tests.
  - When refactoring a complex or branching function with uncovered edge cases (e.g., cross-OS path boundaries, error precedence, nil-vs-empty JSON output), add focused table-driven characterization tests (`t.Run`, `t.TempDir()`, `t.Helper()`) FIRST so lossless equivalence is proven mechanically.
- **Identical Post-Refactor Test Proof & Contract Locks:**
  - Re-run the exact same test command after refactoring and verify identical green results under race detection:
    ```sh
    go test -race -count=1 -timeout 5m ./...
    ```
  - Verify static checks, version sync, and all 6 `CGO_ENABLED=0` static cross-OS release builds (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`, matching `.github/workflows/ci.yml`), running each command as a standalone individual invocation (never chaining with `&&`, `;`, `||`, loops, or `$(...)`):
    ```sh
    go mod verify
    ```
    ```sh
    go vet ./...
    ```
    ```sh
    go run ./tools/bump-version --check
    ```
    Run standalone per-target cross-vet and cross-build commands for each of the 6 `GOOS`/`GOARCH` targets (for example):
    ```sh
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./...
    ```
    ```sh
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /dev/null ./cmd/maldrek
    ```
    ```sh
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...
    ```
    ```sh
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null ./cmd/maldrek
    ```
  - Confirm `internal/cli/config_matrix_contract_test.go`, `internal/cli/orchestration_mode_contract_test.go`, and `internal/cli/language_parity_contract_test.go` (`TestUniversalLanguageParityContract`) pass without relaxing assertions.
- **Dogfood Maldrek Bar & Parity Gates:**
  - Run `maldrek check-tests --json`, `maldrek check-bar --json`, `maldrek sync --check --json`, and `maldrek doctor --allow-missing-specialists --json`.
  - Maintain strict 1:1 `docs/tests.md` parity (`### <file>` headings, using `maldrek check-tests --scaffold` whenever characterization tests are added or renamed), never embed concrete test figures in Markdown docs (`bar.no_test_figures_in_docs = true`), and never write tests that read `.md` files to assert runtime behavior (`tests.check_doc_readers = true`).

## Workflow & Bar Guardrails

Operate strictly within `skills/maldrek-simplify/SKILL.md`, `skills/maldrek-sweep/SKILL.md`, and Maldrek's standing Hard Bans:

- **Hard-Ban Preservation:**
  - When subagents are active (`subagents`, or `auto` with subagents), Lead NEVER edits repository files or runs mutating git/PR commands — delegate file edits and git operations to matched specialists (`refactoring`, `backend`, `git-workflow`, etc.). Under `single-agent` or fallback mode, switch hats sequentially without fabricating delegation.
  - During read-only discovery, never edit repository files, never run shell or mutating git commands, and never inspect `.git/` directly — rely exclusively on the upfront `maldrek sweep-prep --simplify` handoff bundle.
  - Never modify `bar.protected_files` (`docs/intent.md`) without explicit owner approval (governed by `bar.protected_files_mode`: `enforce` in `strict` with branch-scoped approval via `allow-once --action protected-file` or `--allow-protected`/`MALDREK_ALLOW_PROTECTED=1`, non-halting `advisory` in `standard`, `off` in `light`), never weaken safety guards or narrow standing workflow rules, never mutate `.maldrek/specialists/` during frozen sweeps or Global Mode, never force-push, and never stage files matching `git.blocked_staged_globs`.
- **Standalone Individual Commands Rule:** Execute every shell command (`git`, `gh`, `maldrek`, `go test`, `go vet`, `go build`, lint) as a standalone single-command invocation — NEVER chain multiple commands with `&&`, `;`, `||`, multi-line shell scripts, `$(...)` subshells, or unnecessary variable expansions — so harness prefix-based auto-approval works seamlessly without re-prompting the user on every new chat.
- **Never Monkey-Patch Dependency Lockfiles Rule:** NEVER hand-edit, patch, or fabricate hashes or entries in dependency lockfiles (`go.sum`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `Pipfile.lock`, `Gemfile.lock`, `composer.lock`, `Package.resolved`, `pubspec.lock`, `mix.lock`, `flake.lock`, `packages.lock.json`, `gradle.lockfile`, etc.); always update or regenerate lockfiles exclusively via the ecosystem's canonical package manager command (`go mod tidy`, `npm install`, `pnpm install`, `yarn install`, `cargo update`, `uv lock`, `bundle install`, etc.), and flag hand-patched or stale lockfiles as Bar #1 bugs (rule/review check only; zero blocking hook).
- **Mandatory Triage, Owner Check-In, & Frozen `maldrek-sweep`:**
  - Never skip independent triage (when `workflow.independent_triage = true`; `light` profile default is `false`) enforcing Lossless Invariants, Rule-of-Three, and zero-caller verification before editing, and never skip Owner Plan Check-In on `--scope` or `--baseline` (`owner_checkin_required = true`).
  - Route non-blocking future cleanup opportunities to `docs/nits/refactor.md` via `maldrek nits add --category refactor` (when `workflow.findings_hygiene_mode != "off"` in Project Mode — `light` profile default is `"off"`; chat/external in Global Mode).
  - Every applied simplification MUST clear a full frozen `maldrek-sweep` (including Round 2+ pre-commit Fix-Verification Triage via `maldrek sweep-prep --pre-commit` for any fix round) to **0 kept findings** before delivery. Never push any post-sweep code or test edit without a fresh re-sweep, and never merge PRs before required CI/status checks pass.
- **Rolling Release Branch Targeting (`AGENTS.md`):**
  - Work on a feature branch (e.g., `refactor/<scope>`, never `git.default_branch`). Target `release/next` for releasable code/doc/skill/test refactors; target `main` only for non-releasable maintenance utilities under `tools/` or maintenance-only files.
- **Required Output Contract:**
  - Begin every discovery or execution report with `Loaded skill: maldrek-tailored-refactoring (.maldrek/specialists/refactoring/SKILL.md) [tailored]`.
  - For each applied simplification, report: **Target File(s):Lines**, **Candidate Class** (`clone_clusters`, `complexity_hotspots`, `unused_helper_candidates`, or `redundancy_patterns`), **Lossless Invariant Proof** (pre/post test evidence and preserved API/schema/security invariants), and **Verification Results**.
  - Explicitly list all skipped or deferred candidates (e.g., Rule-of-Three not met, dynamic/reflection/build-tag caller confirmed, or out-of-scope) with brief rationale.
