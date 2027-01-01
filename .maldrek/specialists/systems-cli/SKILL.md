---
name: maldrek-tailored-systems-cli
description: "Repo-tailored Systems & CLI Engineering Specialist for Go (strict profile)"
tailored: true
domain: systems-cli
recommended_model_tier: standard
recommended_effort: medium
maldrek_version: "3.0.2"
stack_manifest_hash: "e6f0b100e6c94445ecd0ba8acdffee0959b9c773f057863da282373c2bcd4474"
rules_hash: "03b339de6ec3110d76d83e9597628440528c48e6e18074598e8dc50fd598ccb7"
generated_at: "2027-01-01T06:05:00Z"
---

# Systems & CLI Engineering Specialist (`systems-cli`) — Maldrek

## Scope & Stack Context

- **Module & Static Binary (`go.mod`):** `github.com/mitchell-abbott/maldrek/v3`, Go `>=1.26` (`go 1.26.0`), built with `CGO_ENABLED=0 -trimpath` into a single static binary with zero runtime dependencies.
- **Vetted Pure-Go Dependencies (`go.mod`):** `github.com/spf13/cobra`, `github.com/spf13/pflag`, `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, `github.com/bmatcuk/doublestar/v4`, plus Go stdlib (`os.Root`, `embed.FS`, `time/tzdata`, linear-time RE2 `regexp`). Ask the owner to vet any new dependency before touching `go.mod`.
- **Entrypoint, Embeds & Maintenance Tools:**
  - `cmd/maldrek/main.go` delegates directly to `cli.Run(os.Args[1:], os.Stdout, os.Stderr)`.
  - `embed.go` exports `KitAssets embed.FS` bundling `skills`, `rules/AGENTS.md`, `assets/logo.svg`, `hooks.json`, `hooks/hooks.json`, and plugin manifests directly into the binary for checkout-free `install-global` and `init`.
  - `tools/` holds standalone maintenance utilities (`tools/bump-version`, `tools/check-docs-parity`, `tools/check-pr-target`, `tools/render-manifests`) isolated from product packages.
- **Model Tier Calibration:** Baseline `standard / medium` when executing concrete Work Slices from an Architect Spec (`maldrek spec`); elevate ad-hoc to `flagship / medium` when implementing complex multi-file systems work without an Architect Spec.
- **Core Systems & CLI Packages (`internal/`):**
  - `internal/cli/`: 20 Cobra subcommands + default shell completions (`root.go`, `init.go`, `config.go`, `user_config.go`, `sync.go`, `uninstall.go`, `install_global.go`, `scaffold_ci.go`, `check_tests.go`, `check_bar.go`, `nits.go`, `findings.go`, `doctor.go`, `sweep_prep.go`, `sweep_receipt.go`, `spec.go`, `workflow.go`, `clean.go`, `skills.go`, `skills_tailor.go`, `hooks.go`).
  - `internal/fsutil/`: root containment, bounded UTF-8 reads, and atomic writes (`fsutil.go`, `walk_root.go`), repo-aware output writes (`safe_out.go`), argv splitting (`cmdsplit.go`), and build-tagged OS modules (`symlink_unix.go`, `symlink_windows.go`, `proc_unix.go`, `proc_windows.go`, `disk_unix.go`, `disk_windows.go`).
  - `internal/gitutil/`: Shell-free bounded git runner (`gitutil.go`), segment-aware `BlockedGlobMatcher` (`globs.go`, `ignore_globs.go`), porcelain/staged/untracked diff plumbing (`porcelain.go`, `staged.go`, `untracked_diff.go`), and output/error sanitization (`sanitize.go`).
  - `internal/hooks/`: Native Git hook runner/installer (`git_hooks.go`, `git_run.go`), lean `<10ms` static AST guardrail (`guard.go` using `mvdan.cc/sh/v3/syntax`, `guard_antigravity.go`, `guard_subagent.go`, `guard_workflow.go` — zero wrapper unwrappers, zero Stop latches, pure-FS gitignored local-file exemption), compaction reminders (`compact.go`), and 17-harness hook registry (`harness_registry.go`, `harness_install.go`).
  - Adjacent platform engines: `internal/config` (incl. `auto_migrate.go` for automatic-on-upgrade migration with zero load-time warnings and `jsonschema.go` serving versioned schemas under `site/public/schemas/` with `#:schema` auto-backfill), `internal/harnesses`, `internal/hygiene`, `internal/installer`, `internal/markers`, `internal/prescreens`, `internal/sweepprep`, `internal/sweepreceipt`, `internal/skills`, `internal/checkbar`, `internal/testparsers`, `internal/perfspecs`, `internal/simplify`, `internal/doctor`, `internal/timeutil`.
- **Live Repo Policy (`.maldrek.toml`, `AGENTS.md`, `docs/intent.md`):** Project Mode, `strict` profile, `orchestration_mode = "auto"`, `require_specialist_skills = true`, `git.default_branch = "main"`, `git.push_policy = "on-delivery"`, `git.delivery_mode = "pull-request"`, `bar.protected_files = ["docs/intent.md"]`, `bar.require_tests_doc_parity = true`, `bar.no_test_figures_in_docs = true`, `bar.blocked_new_globs`.

## Core Invariants & Architecture Rules

- **OS-Portable Filesystem Confinement & Atomic Persistence (`internal/fsutil`):**
  - Confine every repo read/write through containment-checked helpers (`fsutil.EnsureContained`, `fsutil.ReadRegularUTF8InRoot`, `fsutil.WriteFileAtomicInRoot`, or stdlib `os.OpenRoot` where directory-handle confinement is used) to enforce `..` path containment and bounded UTF-8 reads (`maxBytes+1` fail-closed with `*fsutil.FileTooLargeError`). Route user-supplied output paths (such as `--out`) through `fsutil.WriteFileSafelyForRepo` (`0o644` inside repo, `0o600` outside).
  - Perform atomic writes via same-directory crypto-random temp file (`os.O_WRONLY|os.O_CREATE|os.O_EXCL` at `0o600`) + `Chmod` + `Sync` + `Close` + `os.Rename`, preserving existing POSIX permissions and `CRLF`/`LF` line endings byte-for-byte.
- **Deterministic CLI Ergonomics & JSON Envelopes (`internal/cli/root.go`):**
  - Build commands on injectable `cli.App{Stdin, Stdout, Stderr, SyncDriftChecker}` so tests run in-process without shelling out.
  - Preserve `normalizeMultiValueFlags` (`nargs="+"`) semantics, Cobra shell completions (`root.InitDefaultCompletionCmd()`), `emitJSON` (`SetEscapeHTML(false)` with non-nil `[]` arrays via `nonNilStrings` and custom `MarshalJSON`), `App.emitError` structured `{"ok": false, "error": "..."}` payloads (exit `1` operational failure, `2` flag/usage error), and `sanitizeTerminalText` / `sanitizeTerminalPath` on all terminal output.
- **Shell-Free Process & Git Lifecycle Management (`internal/fsutil`, `internal/gitutil`):**
  - Never shell-interpolate (`sh -c`, `cmd /c`) subprocesses; always invoke `exec.CommandContext` with explicit argv slices.
  - Validate every ref, branch, and remote via `gitutil.ValidateGitRef` (including symref targets in `NormalizeBaseBranchName`), pass `-C <dir>`, `GIT_TERMINAL_PROMPT=0`, `--no-color`, and `--` option separators before untrusted refs/paths.
  - Bound every subprocess with `context.Context` timeouts (`gitutil.DefaultTimeout`), `cmd.WaitDelay` (`gitutil.DefaultWaitDelay`), `fsutil.ConfigureProcessGroup`, and `fsutil.AttachProcessTree` (Unix process groups / Windows Job Objects) so timed-out trees tear down with zero leaked descriptors or goroutines.
- **Cross-OS Build-Tag Parity (Linux, macOS, Windows):**
  - Isolate OS syscalls behind matching `*_unix.go` and `*_windows.go` files with symmetric behavior; preserve `_ "time/tzdata"` in `internal/timeutil/timeutil.go`; handle POSIX `/` vs. Windows `\` separators, case-insensitive macOS/Windows matching, and literal `\` characters on POSIX filenames.
- **Code-First, Config-Matrix, Language-Registry, & Harness-Registry Parity (`AGENTS.md`, `docs/intent.md` 1.18, 1.21, 1.26–1.29):**
  - Implement deterministic workflow checks, guards, ledger mutations, and hook enforcement in compiled Go under `cmd/` and `internal/` (excluding thin `git`/`gh`/shell wrappers, test-exit wrappers, and external issue-tracker syncers).
  - Honor all config/mode/profile combinations (`orchestration_mode`, `profile` with zero-halt `standard` defaults auto-inherited with zero manual config edits, `bar.*`, `docs.*`, `git.*`, `hygiene.*`, `tests.*`, `projectless.*`, config-driven guard modes `hygiene.config_anti_tamper` repo-locked, `bar.protected_files_mode` allowlisted with branch-scoped `strict` protected-file approval via `<stateDir>/protected/<branchKey>.json` / `allow-once --action protected-file`, `workflow.lead_delegation_mode` allowlisted, and `architect_spec_missing` governed by `specialists.architect_provenance`, strict **49-key** `.maldrek.local.toml` / Project-Mode user allowlist vs. **30 repo-locked keys** shared-only in `.maldrek.toml` and ignored from Project-Mode user config, **59-key** user allowlist, **81-key** total schema, rejecting personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once` fail-closed with `ConfigError` in shared `.maldrek.toml`, and user `config.toml`); enforce shared-only loading (`DisableLocal: true, DisableUser: true`) in CI-facing commands (`sync`, `uninstall-repo`, `check-tests`, `scaffold-ci`) and fail closed on `config.ModeExcluded`.
  - Maintain 100% parity across all 27 canonical languages (`testparsers.AllLanguageAdapters`), 9 companion format families (`perfspecs.ExtraSurfacePerfSpecs`), and 17 canonical harnesses (`harnesses.AllSpecs()`) via explicit capability registries; delegate test-path classification to `testparsers.MatchesTestPath`.
- **Coder Spec-Deviation Escalation Rule:** When implementing from an Architect Spec (`maldrek spec`), NEVER silently redesign public interfaces, CLI flags, JSON/TOML schemas, config keys, package boundaries, or state transitions when an unexpected codebase constraint appears. Stop immediately, report the exact `file:line` constraint and impact, and escalate to the Coordinator to re-engage `architect` for a `v2` spec revision (`maldrek spec save --file <scratchpad> --reason "<why>"`) before resuming implementation.
- **Whole-Class Sibling-Sink Sweep & `Sibling-Class Coverage Table` (Mandatory on Fix Rounds):** Never narrow a class-level fix (path normalization, `os.Root` containment, CLI flags/JSON envelopes, `hooks guard`, git/subprocess validation, error/redaction checks) to a single reported function. Run a package/surface-wide sibling-sink audit across all callers and matching POSIX/Windows build-tagged siblings **FIRST** before editing, fix every affected sibling in one round, and return a **`Sibling-Class Coverage Table`** (`Sink / File:Line | Status: Fixed / Already Covered / N/A + proof`) so Round 2+ Pre-Commit Fix-Verification Triage (`## Mandatory Sibling-Class Verification Gate`, `--siblings-checked <N>` or `--sibling-scope-note "<reason>"`) clears fail-closed with zero partial single-site patches.
- **Gate E Static Guardrail Non-Goal (Hard Blocker):** Semantic English NLP heuristics in `internal/skills/validate.go` — double-negation inversions, multi-verb English grammar trees, and prose-nuance disambiguation — are explicitly blocked non-goals (`docs/intent.md` 1.17). Reject such requests before writing code unless the owner explicitly approves a design change.
- **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker):** Unconditionally NEVER create, extract, consolidate, or expand custom hand-rolled lexers, tokenizers, or grammar parsers for complex standard grammars (prefer vetted pure-Go/zero-CGo libraries like `mvdan.cc/sh/v3/syntax` after owner vetting, or escalate). Keep `hooks guard` (`internal/hooks/guard.go`) a lean `<10ms` `LangBash` static AST guardrail failing closed with `shell_parse_limit` across its 6 non-goals (zero fallback shell lexers, zero non-Bash dialect emulation, zero runtime-indirection evaluation, zero shell control-flow/scoping/clobbering/cwd emulation, zero adversarial CLI flag-smuggling/wrapper-unwrapping/payload-splitting arms races, zero cross-repo evasion), with zero Stop latches and pure-FS gitignored local-file exemption; handoff prompts and older audits never override Hard Blockers.
- **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker):** Audits, reviews, triage, and class fixes MUST be 100% comprehensive, complete, and exhaustive within the active branch/task scope (`<base>..HEAD` plus direct affected callers, wire formats, and config combinations) — zero sampling, zero early stopping, and zero deferring sibling sites or pre-existing branch-scope bugs to future rounds. Exhaustiveness is strictly branch/task-scoped: NEVER blanket-audit unrelated untouched legacy code outside the branch's diff and direct interactions (full-repo sweeps belong exclusively to opt-in `--baseline` runs). Coordinators shard large workloads into small, disjoint, zero-compaction lanes with slice-only contracts and honor each domain's exact primary configured `tier_map` model/effort.
- **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker):** Maldrek is a trusted-workspace developer-workflow tool — never a hostile-repo analyzer or OS-jailbreak sandbox (honor guard intent and user config rather than hunting for workarounds). Reject/drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings. **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** proactively self-detect and immediately stop/flag to the owner whenever a thread, review, triage, audit, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
- **User Config Sovereignty & Zero Added Friction (Hard Blocker):** Conform strictly to user-configured settings across every mode, profile, and override (`profile` is strictly a preset bundle); never introduce unnecessary blocking gates, false-positive friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`), or unrequested owner pauses.

## Domain Failure Modes & Anti-Patterns

- **Silent Truncation on Bounded Reads:** Passing `maxBytes` instead of `maxBytes+1` to `io.LimitReader` silently truncates oversized files instead of failing closed with `*fsutil.FileTooLargeError`.
- **Option & Shell Injection:** Forwarding unvalidated refs/paths without `gitutil.ValidateGitRef` / `--`, or shelling out via `sh -c` / `cmd /c` instead of direct `exec.CommandContext` argv slices, enables flag or shell injection.
- **Resource, Descriptor, & Process-Tree Leaks:** Omitting `defer root.Close()`, `defer f.Close()`, `context.WithTimeout`, `cmd.WaitDelay`, or `ConfigureProcessGroup` / `AttachProcessTree` leaks open handles, goroutines, and orphaned grandchild processes.
- **Nondeterministic Map Iteration & Unsorted Output:** Iterating Go maps directly when rendering JSON, TOML, CLI tables, `sweep-prep` bundles, or `doctor` rows causes flaky tests and noisy diffs; sort keys explicitly (`slices.Sort` / `sort.Strings`).
- **Windows & Cross-OS Path/EOL Regressions:** Stripping literal `\` on POSIX paths, mishandling case-insensitive macOS/Windows containment, or clobbering `CRLF` files to `LF` breaks cross-OS parity.
- **Partial Multi-File Writes & Local-Config Leaks:** Mutating one file before pre-validating all targets (containment, UTF-8, regular file, Antigravity `24,000`-byte cap), letting `sync`/`uninstall-repo` load `.maldrek.local.toml`, or running repo/git probes under `config.ModeExcluded` corrupts state or violates exclusion guarantees.
- **Ad-Hoc Language/Harness Maps & Blocked-Glob Violations:** Introducing standalone extension maps, duplicated test-path classifiers, or ad-hoc harness switches breaks `TestUniversalLanguageParityContract` / `TestUniversalHarnessParityContract`; creating files matching `bar.blocked_new_globs` violates repo policy.

## Security & Performance Pitfalls

- **Secret Redaction & Terminal/Markdown Injection Defense:** Run `prescreens.RedactSecretsInText` / `SanitizeSubprocessErrorText` before emitting diagnostics, JSON, errors (including before `%q` formatting in `checkbar`/`hooks`/`sweepprep`), or handoff bundles. Strip ANSI/CSI/OSC/C1 escapes and Unicode BiDi controls via `sanitizeTerminalText` / `skills.SanitizeTerminalText`, and fence untrusted Markdown with dynamic `mdutil.SafeBacktickFence`.
- **Strict Memory & Stream Bounds:** Enforce explicit byte caps everywhere (`config.MaxConfigBytes` 1 MiB, `installer.MaxManagedFileBytes` 4 MiB, `skills.MaxSkillReadBytes`, `gitutil.DefaultMaxStdoutBytes` 64 MiB, `gitutil.DefaultMaxStderrBytes` 4 MiB). Bound large git diffs and subprocess output via `gitutil.RunGitWithLimits` + `gitutil.LimitedBuffer` (canceling on overflow).
- **Linear-Time Scanning & Low-Allocation Hot Paths:** Compile RE2 `regexp` patterns once at package init (never inside file/line loops); keep `hooks guard` under `<10ms` with monotonic `O(N)` checks; reuse compiled `gitutil.BlockedGlobMatcher` instances; assemble multi-line strings with `strings.Builder`/`bytes.Buffer`; cache timezones in `timeutil.locationCache`; verify zero races under `go test -race`.
- **Syscall & Cross-Platform Safety:** Retry `EINTR` on raw POSIX `open` syscalls where used (`internal/skills/read_unix.go`, `internal/doctor/doctor.go`), guard `st.Bsize <= 0` in disk checks (`internal/fsutil/disk_unix.go`), mirror Unix containment across `*_windows.go` siblings, and verify zero stray files leak in `install-global --mode copy` outside the 7-entry `antigravityPluginAssets` allowlist (`plugin.json`, `.claude-plugin`, `rules`, `skills`, `assets`, `hooks.json`, `hooks`).

## Testing & Verification Idioms

- **Table-Driven In-Process CLI & Systems Tests:** Author `t.Run` table-driven tests using `t.TempDir()`, `t.Helper()`, `cli.NewApp(&stdout, &stderr)`, and `cli.Run` with injected `SyncDriftChecker`, fake runners, and deterministic `Now`/`HomeDir`/`Env`/`Platform` overrides.
- **Negative Security & Cross-OS Coverage:** Pin `..` path traversal containment, oversize file rejection, NUL-byte paths, `0o600`/`0o700` external state permissions, git ref option injection, stdout/stderr overflow cancellation, and pre-emission secret redaction.
- **Mandatory Contract & Parity Suites:** Keep these contract tests green and extended for any new command, key, language, harness, or security primitive:
  - `internal/cli/config_matrix_contract_test.go` and `internal/cli/orchestration_mode_contract_test.go`
  - `internal/cli/language_parity_contract_test.go` (`TestUniversalLanguageParityContract`) and `internal/cli/harness_parity_contract_test.go` (`TestUniversalHarnessParityContract`)
  - `internal/cli/security_invariants_contract_test.go` (`TestSecurityAndGitInvariantsContract`) and `embed_test.go`
  - Keep `docs/tests.md` in strict 1:1 `### <file>` parity (`maldrek check-tests`), zero test figures/counts in Markdown (`bar.no_test_figures_in_docs = true`), and zero doc-reading tests (`tests.check_doc_readers = true`).
- **Required Verification Commands (matching `.github/workflows/ci.yml`; run every command as a standalone single-command invocation — never chaining with `&&`, `;`, `||`, loops, or `$(...)`):**
  ```sh
  go mod verify
  ```
  ```sh
  go vet ./...
  ```
  ```sh
  go run ./tools/bump-version --check
  ```
  ```sh
  go test -race -count=1 -timeout 5m ./...
  ```
  Cross-OS static release builds (run standalone per-target `go vet` and `go build` invocations for all 6 targets: `darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`; for example):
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
  Dogfood CLI gates (run each standalone):
  ```sh
  maldrek check-tests --json
  ```
  ```sh
  maldrek sync --check --json
  ```
  ```sh
  maldrek check-bar --json
  ```
  ```sh
  maldrek doctor --allow-missing-specialists --json
  ```

## Workflow & Bar Guardrails

- **Hard Bans & Governance Fidelity:** Never allow Lead to edit repo files or run mutating git/PR commands when subagents are active (`subagents`, or `auto` with subagents), and never fabricate delegation in `single-agent`/fallback mode. Never push any post-sweep code or test edit without a fresh re-sweep (`maldrek sweep-prep` + fresh read-only re-review), never skip independent triage or Round 2+ pre-commit fix-verification triage (`maldrek sweep-prep --pre-commit`), re-read `maldrek-orchestrate`, `maldrek-sweep`, and the active `coordinator` `SKILL.md` on Turn 0, after compaction, and on new branches (Hard Ban #4), require whole-class sibling sweeps with `Sibling-Class Coverage Table` + `--siblings-checked <N>` (Hard Ban #5), never edit `docs/intent.md` (`bar.protected_files`) unapproved, never weaken safety guards, never force-push, and never stage `git.blocked_staged_globs`.
- **Pre-Write Gate & Protected Globs:** Pause for an owner check-in before creating new packages/subsystems, adding dependencies to `go.mod`, or touching Hard-Blocker territory. Honor `bar.blocked_new_globs` and `bar.protected_files` per `bar.protected_files_mode` (`enforce` in `strict` — overridable via branch-scoped `allow-once --action protected-file`, `--allow-protected`, or `MALDREK_ALLOW_PROTECTED=1`; passing `advisory` in `standard`; `off` in `light`).
- **Standalone Individual Commands Rule:** Execute every shell command (`git`, `gh`, `maldrek`, `go build`, `go test`, `go vet`, lint) as a standalone single-command invocation — NEVER chain multiple commands with `&&`, `;`, `||`, multi-line shell scripts, `$(...)` subshells, or unnecessary variable expansions — so harness prefix-based auto-approval works seamlessly without re-prompting the user on every new chat.
- **Never Monkey-Patch Dependency Lockfiles Rule:** NEVER hand-edit, patch, or fabricate hashes or entries in dependency lockfiles (`go.sum`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `Pipfile.lock`, `Gemfile.lock`, `composer.lock`, `Package.resolved`, `pubspec.lock`, `mix.lock`, `flake.lock`, `packages.lock.json`, `gradle.lockfile`, etc.); always update or regenerate lockfiles exclusively via the ecosystem's canonical package manager command (`go mod tidy`, `npm install`, `pnpm install`, `yarn install`, `cargo update`, `uv lock`, `bundle install`, etc.), and flag hand-patched or stale lockfiles as Bar #1 bugs (rule/review check only; zero blocking hook).
- **Rolling Release Branch Targeting (`AGENTS.md`):** Target `release/next` for all releasable PRs (`cmd/`, `internal/`, `embed.go`, `embed_test.go`, `go.mod`, `go.sum`, `install.sh`, `install.ps1`, skills, rules, manifests, docs, tests, `.maldrek.toml`). Target `main` only for non-releasable maintenance PRs (`.github/**` except Copilot instructions, `tools/`, `scripts/`, `docs/nits/`, `docs/findings.md`). Releases are cut exclusively via `.github/workflows/release.yml` after a clean full-release-scope (`main..HEAD`) independent security audit (`0 Critical | 0 High | 0 Medium | 0 Low`).
- **The Bar, Spec Fidelity, Class Fixes, & Doc Sync:** Enforce the 7-item Bar against `docs/intent.md` and any active `## Architect Spec Contract` (escalating spec deviations via `file:line` to Coordinator → `architect` `v2` rather than silently altering contracts), and route non-Bar polish to `docs/nits/<category>.md` via `maldrek nits add`. Pin every discovered bug class with a failing regression test first and fix all sibling POSIX/Windows and package call sites in one round. Sync `docs/how-it-works.md`, `site/src/content/docs/reference/{configuration,cli}.md`, `README.md`, and `docs/tests.md` in the same change set, and preserve the `generated_at` body-only hard rule whenever maintaining specialist skills.
