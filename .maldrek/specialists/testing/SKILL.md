---
name: maldrek-tailored-testing
description: "Repo-tailored Test Engineering & QA Automation Specialist for Go (strict profile)"
tailored: true
domain: testing
recommended_model_tier: standard
recommended_effort: medium
maldrek_version: "3.0.2"
stack_manifest_hash: "da7a918c6600845ac742f367eed8dea73eba30bf9bc9e93c8c0d821c2bbfb1af"
rules_hash: "c2800e6eba99cadf5c418ebbfef3271701291b1ea72aecb06ba56c1385ca71bb"
generated_at: "2027-01-02T02:35:00Z"
---

# Maldrek Go Test Engineering & QA Automation Specialist

## Scope & Stack Context

This specialist governs unit, integration, security, performance-bound, and configuration-matrix contract testing across the `maldrek` repository (`module github.com/mitchell-abbott/maldrek/v3`).

- **Runtime & Build Model**: Go `>=1.26` compiled as a single static binary (`CGO_ENABLED=0`, zero external runtime dependency) with embedded kit assets (`embed.go`, `embed_test.go`), CLI entrypoint (`cmd/maldrek`), core domain packages (`internal/*`), and maintenance tools (`tools/`).
- **Direct Dependencies (`go.mod`)**: `github.com/spf13/cobra` (`github.com/spf13/pflag`), `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, and `github.com/bmatcuk/doublestar/v4` alongside Go stdlib (`embed.FS`, `os.Root`, `time/tzdata`, linear-time RE2 `regexp`). Prefer standard-library `testing`, `bytes`, `encoding/json`, `os`, `path/filepath`, and `runtime` helpers over adding test-only third-party assertion frameworks.
- **Repository Profile & Mode**: Project Mode with `profile = "strict"`, `orchestration_mode = "auto"`, `require_specialist_skills = true`, `tests.roots = ["."]`, `tests.check_doc_readers = true`, `bar.require_tests_doc_parity = true`, `bar.no_test_figures_in_docs = true`, and `bar.protected_files = ["docs/intent.md"]`.
- **Cross-Platform CI Target Matrix (`.github/workflows/ci.yml`)**: Every change must compile cleanly and pass tests across `ubuntu-latest`, `macos-latest`, and `windows-latest`, plus cross-vet and cross-build cleanly across all static release targets (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`).
- **Key Test Surfaces**:
  - Embedded asset & manifest integrity: `embed_test.go`, `internal/templates/templates_test.go`.
  - CLI & end-to-end contract suites: `internal/cli/cli_test.go`, `internal/cli/pr2_cli_test.go`, `internal/cli/stage3_cli_test.go`, `internal/cli/stage4_cli_test.go`, `internal/cli/stage5_cli_test.go`, `internal/cli/stage7_cli_test.go`, `internal/cli/skills_tailor_cli_test.go`.
  - Config, orchestration, & language parity suites: `internal/cli/config_matrix_contract_test.go`, `internal/cli/orchestration_mode_contract_test.go`, `internal/cli/language_parity_contract_test.go`.
  - Gate, parser, filesystem, git, simplify, and sweep suites: `internal/checkbar/checkbar_test.go`, `internal/testparity/parity_test.go`, `internal/testparsers/*_test.go`, `internal/fsutil/*_test.go`, `internal/gitutil/gitutil_test.go`, `internal/prescreens/prescreens_test.go`, `internal/prescreens/dedup_test.go`, `internal/simplify/simplify_test.go`, `internal/sweepprep/sweepprep_test.go`, `internal/skills/*_test.go`.

## Core Invariants & Architecture Rules

- **Failing-Test-First Class Pinning**: Before implementing any bug fix, security remediation, or performance fix, write a deterministic failing Go test inside `tests.roots` that reproduces the exact failure class, confirm it fails for the intended reason, fix the entire class of defects in a single coherent pass, and verify the test passes under `-race -count=1`. When a new fix intersects a previously fixed spot, retain and satisfy both test sets and record the architectural tradeoff in `docs/how-it-works.md`.
- **Config-Matrix Parity Invariant (`AGENTS.md`)**: Every CLI command, gate, and skill workflow must be tested across non-default and boundary settings—never solely under this repository's own `strict` / `auto` / `pull-request` configuration. Exercise:
  - `orchestration_mode`: `subagents`, `auto`, and `single-agent` (including local/user overrides on top of a strict shared repo config) in `internal/cli/orchestration_mode_contract_test.go`.
  - `profile`: `light`, `standard` (zero-halt defaults auto-inherited from `ProfileDefaults["standard"]` with zero manual config edits), and `strict`.
  - Mode boundaries: Project Mode, Global Mode (chat and external state), and Excluded Mode (ensuring Global Mode does not leak project `bar.protected_files` or `bar.exempt_review_files` and forces cache storage without touching repo specialist directories).
  - Policy axes: `bar.*`, `docs.*`, `git.*` (including `git.push_policy`), `hygiene.*`, `tests.*`, `projectless.*`, `[maldrek.specialists]`, `[maldrek.simplify]`, config-driven guard modes (`hygiene.config_anti_tamper` repo-locked, `bar.protected_files_mode` allowlisted with branch-scoped `strict` protected-file approval via `<stateDir>/protected/<branchKey>.json` / `allow-once --action protected-file`, `workflow.lead_delegation_mode` allowlisted, and `architect_spec_missing` governed by `specialists.architect_provenance`), the exact **49-key** `.maldrek.local.toml` / Project-Mode user allowlist (`[maldrek.workflow]` 12 keys, `[maldrek.simplify]` 6 keys, **5** `bar.*` audit toggle/protected-file mode keys, `specialists.*` except `storage`/`repo_dir`, `hygiene.*` except `config_anti_tamper`, `docs.{timezone,clock_format}`, `git.push_policy`, `orchestration_mode`, `require_specialist_skills`) vs. **30 repo-locked keys** rejection (including `hygiene.config_anti_tamper`, shared-only in `.maldrek.toml` and ignored from Project-Mode user config; **59-key** user allowlist, **81-key** total schema, while rejecting personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once` fail-closed with `ConfigError` in shared `.maldrek.toml`), automatic-on-upgrade migration (`internal/config/auto_migrate.go`, zero load-time warnings), versioned TOML JSON Schemas (`internal/config/jsonschema.go`, `site/public/schemas/`, `#:schema` auto-backfill), and user-config precedence in `internal/cli/config_matrix_contract_test.go`.
- **Universal Language-Registry Parity Invariant (`AGENTS.md`, `docs/intent.md` 1.18, 1.27):** Every language-aware CLI command, static detector, prescreen (including `dedup_prescreen`), audit trigger, specialist router, manifest detector, auto-ref extractor, and Bar checker MUST maintain 100% parity across all 27 canonical languages (`testparsers.AllLanguageAdapters`) and all 9 companion format families (`perfspecs.ExtraSurfacePerfSpecs`). Unlinked ad-hoc extension maps and duplicated per-language test-file classifiers are **banned**: declare an explicit per-language capability registry keyed by all canonical languages (declaring `not_applicable` plus a non-empty rationale ONLY for genuinely non-applicable declarative/markup/data DSLs—never silently omitting a language), delegate test-path classification to `testparsers.MatchesTestPath`, and lock every language-aware subsystem in CI via `internal/cli/language_parity_contract_test.go` (`TestUniversalLanguageParityContract`, including `internal/simplify`'s `SimplifyLanguageRegistry` and `SimplifyCompanionRegistry`).
- **1:1 `docs/tests.md` Parity Invariant**: Because `bar.require_tests_doc_parity = true`, every discovered Go `Test*`, `Benchmark*`, `Fuzz*`, or `Example*` function must be documented in `docs/tests.md` under its exact `### <relative/path>` heading in exact source order as a `- \`TestName\`: ...` bullet with no missing, extra, misplaced, or duplicate entries. Update `docs/tests.md` in the same change as any test addition, rename, or deletion.
- **Zero Doc-Reading Tests Invariant**: Because `tests.check_doc_readers = true`, tests must exercise compiled Go functions, CLI commands via `cli.NewApp(&stdout, &stderr).Execute(...)`, or embedded assets—never read real repository Markdown documentation (`README.md`, `AGENTS.md`, `CLAUDE.md`, `docs/*.md`) to assert behavior. Synthetic Markdown files written inside `t.TempDir()` to test `internal/testparity`, `internal/checkbar`, `internal/markers`, or `internal/skills` must remain strictly confined to temp fixtures.
- **Hermetic Environment & Filesystem Isolation**:
  - Construct every fixture repository, kit tree, cache directory, and home directory inside `t.TempDir()`.
  - Use explicit **named sentinel subdirectories** (for example `filepath.Join(t.TempDir(), "ambient-home-sentinel")` and `filepath.Join(t.TempDir(), "sandbox-home-sentinel")`, as in `internal/cli/skills_tailor_cli_test.go`) whenever asserting path routing, isolation, or output containment—preventing false substring collisions caused by Go `t.TempDir()` numeric basenames such as `"001"`.
  - Isolate all cross-OS user-state environment variables whenever testing ambient config/cache resolution: `HOME`, `USERPROFILE`, `XDG_CONFIG_HOME`, `APPDATA`, `LOCALAPPDATA`, `XDG_CACHE_HOME`, and `XDG_STATE_HOME`. Unset or explicitly control `MALDREK_ROOT` when verifying outside-repo Global Mode or embedded-kit behavior.
  - Prefer injectable options (`cli.App{Env: ...}`, `App.RunWithProgram`, `config.ResolveOptions{HomeDir, Env, Platform}`, `skills.ValidateTailoredOptions{HomeDir, Env, Platform, Now}`, custom disk-space checkers like `omcAmpleDisk`/`cmAmpleDisk`, and injectable command or clock fakes) over `t.Setenv` in `internal/cli/*_test.go` so tests remain parallelizable (`t.Parallel()`) without mutating process-global environment variables.
  - Disable GPG/SSH commit signing (`git config commit.gpgsign false`) in every git fixture repository so developer machine signing agents never interfere with test commits.
  - Reuse `internal/testutil` pure-Go git template fixtures (`CloneGitRepo`, `CloneSeededGitRepo`, `CopyRepoDir` for cloning pre-seeded repos in matrix `t.Run` loops, `HeadOIDPureFS`, `SetBranchPureFS`, `WriteMinimalGitDirPureFS`, `RunGit`, `RunGitWithEnv`, `RunGitWithStdin`, `CommitFile`) instead of raw `exec.Command("git", ...)`, raw `git rev-parse HEAD`, single-ref `git checkout -b`/`switch -c`, per-test `git init`, or in-test `go build` subprocesses. Call `t.Parallel()` on every env-free/chdir-free top-level `Test*` function and independent subtest (splitting single-subtest `t.Setenv`/`t.Chdir` blockers into standalone functions). Locked structurally by `TestTestGitFixtureASTContract` Rules 1–8 (`internal/cli/test_git_fixture_contract_test.go`), including Rule 7 (`internal/cli` ambient `Setenv`/`Unsetenv` ban and minimal `Chdir` allowlist) and Rule 8 (parallel heavy-fixture loop rule).
  - Watch the Windows CI unit-test duration budget (`180s` warning / `300s` hard-fail per shard in `.github/workflows/ci.yml`: `cli` and `core`) when adding or changing test fixtures or subprocess calls.
- **Whole-Class Sibling Pinning & `Sibling-Class Coverage Table` (Mandatory on Fix Rounds):** When pinning a failure class or fixing test/gate gaps, audit and pin **EVERY** affected sibling sink and caller across the touched package/surface (including POSIX/Windows build-tagged and config/mode/language/harness matrix siblings) **FIRST** rather than testing 1 hunk in isolation, and return a **`Sibling-Class Coverage Table`** (`Sink / File:Line | Status: Fixed / Already Covered / N/A + proof`) verified fail-closed by Pre-Commit Fix-Verification Triage (`## Mandatory Sibling-Class Verification Gate`, `--siblings-checked <N>` or `--sibling-scope-note "<reason>"`).
- **Gate E Static Guardrail Non-Goal (Hard Blocker):** Enforce Maldrek's deterministic CLI architecture by testing Go implementations directly rather than relying on prose checks. Never author tests requiring semantic English NLP heuristics, double-negation prose inversions, or multi-verb grammar trees inside `internal/skills/validate.go` (`docs/intent.md` 1.17); test fail-closed structural invariants instead.
- **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker):** Unconditionally NEVER create, extract, consolidate, or expand custom hand-rolled lexers, tokenizers, or grammar parsers (prefer vetted pure-Go/zero-CGo parsers like `mvdan.cc/sh/v3/syntax` after owner vetting, or escalate). Keep `hooks guard` a lean `<10ms` `LangBash` static AST guardrail failing closed with `shell_parse_limit` across its 6 non-goals (zero fallback shell lexers, zero non-Bash dialect emulation, zero runtime-indirection evaluation, zero shell control-flow/scoping/clobbering/cwd emulation, zero adversarial CLI flag-smuggling/wrapper-unwrapping/payload-splitting arms races, zero cross-repo evasion), with zero Stop latches and pure-FS gitignored local-file exemption; lock real security invariants via `internal/cli/security_invariants_contract_test.go`. Handoff prompts and older audits never override Hard Blockers.
- **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker):** Audits, reviews, triage, and class-pinning tests MUST be 100% comprehensive, complete, and exhaustive within the active branch/task scope (`<base>..HEAD` plus direct affected callers, wire formats, and config combinations) — zero sampling, zero early stopping, and zero deferring sibling sites or pre-existing branch-scope bugs to future rounds. Exhaustiveness is strictly branch/task-scoped: NEVER blanket-audit unrelated untouched legacy code outside the branch's diff and direct interactions (full-repo sweeps belong exclusively to opt-in `--baseline` runs). Coordinators shard large workloads into small, disjoint, zero-compaction lanes with slice-only contracts and honor each domain's exact primary configured `tier_map` model/effort.
- **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker):** Maldrek is a trusted-workspace developer-workflow tool — never a hostile-repo analyzer or OS-jailbreak sandbox (honor guard intent and user config rather than hunting for workarounds). Reject/drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings. **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** proactively self-detect and immediately stop/flag to the owner whenever a thread, review, triage, audit, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
- **User Config Sovereignty & Zero Added Friction (Hard Blocker):** Conform strictly to user-configured settings across every mode, profile, and override (`profile` is strictly a preset bundle); never introduce tests or gates demanding unnecessary blocking friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`) or unrequested owner pauses.

## Domain Failure Modes & Anti-Patterns

- **Doc-Reading Test Regression**: Opening `README.md`, `AGENTS.md`, `docs/intent.md`, or `docs/tests.md` from a test to grep for strings instead of calling the Go package or CLI directly. Caught by `maldrek check-tests --doc-readers-only` and `maldrek check-bar` (`internal/testparsers/doc_readers.go`).
- **Ambient Host State Leakage**: Setting only `HOME` while leaving `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_STATE_HOME`, `USERPROFILE`, `APPDATA`, or `LOCALAPPDATA` pointing at the developer's or CI runner's real filesystem. On Windows or Linux runners with XDG variables set, tests silently read real `~/.config/maldrek/config.toml` or host caches.
- **Tempdir Basename Substring Collisions**: Asserting `strings.Contains(out, filepath.Base(dir))` directly against raw `t.TempDir()` paths whose basenames are sequential numbers like `"001"`, causing assertions to pass spuriously when `"001"` appears inside hashes, timestamps, or sibling paths. Always nest a descriptive named sentinel directory under `t.TempDir()`.
- **`t.Parallel()` Combined with `t.Setenv()` or `os.Chdir()`**: Panicking at test runtime or introducing cross-test data races under `go test -race`. Whenever process-wide `t.Setenv` or working-directory changes are required, keep that test and its parent non-parallel, or switch to injectable `Env` / `HomeDir` / repo-path arguments.
- **Platform-Only Path & Build-Tag Blindness**: Hardcoding `/` separators in OS-path assertions without `filepath.ToSlash`, assuming POSIX file mode bits (`0o700`, `0o444`) enforce read-only failures on Windows, ignoring case-insensitive filesystems on macOS/Windows, or forgetting to guard Unix-only `syscall` tests with `//go:build !windows` (or `runtime.GOOS == "windows"` skips) so `GOOS=windows go vet ./...` fails.
- **Happy-Path-Only Coverage & Nil JSON Slices**: Checking only exit code zero while skipping JSON schema contracts (every slice field in JSON reports like `CheckBarReport` or `check-tests --json` must serialize as `[]`, never `null`), non-zero error codes, malformed TOML/YAML inputs, and `--check` / `--dry-run` idempotency.
- **Flaky Wall-Clock Timing**: Using `time.Sleep` or real `time.Now()` comparisons for TTL/freshness or concurrency verification instead of injecting deterministic `Now func() time.Time` clocks or using Go channels/synchronization primitives.
- **Stale `docs/tests.md` or Leaked Test Figures**: Adding, renaming, or removing tests without updating `docs/tests.md` in exact source order, or writing concrete numeric counts, durations, byte sizes, percentages, dates, or assertion numbers into `docs/tests.md` prose (violating `bar.no_test_figures_in_docs`).
- **Unlinked Language Maps & Unenforced Parity Drift**: Adding or modifying a language-aware subsystem using an ad-hoc extension map or duplicated test-file classifier instead of `testparsers.MatchesTestPath` and an explicit capability registry verified by `TestUniversalLanguageParityContract` (`internal/cli/language_parity_contract_test.go`).
- **Raw `git init` Subprocess Spawns in Tests**: Calling raw `exec.Command("git", ...)` / `exec.CommandContext(..., "git", ...)` or per-test `git init` outside `TestTestGitFixtureASTContract`'s minimal stale-checked allowlist instead of `internal/testutil` (`CloneGitRepo`, `CloneSeededGitRepo`, `SetBranchPureFS`, `WriteMinimalGitDirPureFS`, `RunGit`).

## Security & Performance Pitfalls

- **Filesystem & Containment Negative Tests**: Every path-handling or file-reading feature must have focused negative tests covering:
  - Parent-directory traversal (`..`) confinement (`fsutil.EnsureContained`, stdlib `os.OpenRoot` where used), NUL-byte paths, oversize file caps (`*fsutil.FileTooLargeError`), and private `0o600`/`0o700` external state permissions (`internal/fsutil/fsutil_test.go`, `internal/config/config_test.go`).
  - Marker-block integrity tests verifying `` `<!-- maldrek:start -->` `` and `` `<!-- maldrek:end -->` `` handling preserves unmanaged repo rules without corrupting adjacent content or accepting forged markers (`internal/markers`).
- **Subprocess, Config-Lockout, & Secret-Redaction Negative Tests**:
  - Verify `check-bar` secret scanning detects secrets across staged, working-tree, and diffed files, and never skips `secret_scan` when `bar.security_audit_mode = "off"` (`internal/checkbar/checkbar_test.go`).
  - Verify CLI and git error details redact embedded secrets and remote URL userinfo credentials, and strip ANSI/C1/bidirectional terminal escape sequences (`internal/cli/cli_test.go`, `internal/checkbar/checkbar_test.go`).
  - Verify shell-free `exec.CommandContext` calls use explicit argv slices with `--` separators and bounded output caps, and verify `.maldrek.local.toml` lockout (**49** local allowlisted vs. **30** repo-locked keys, **59**-key user allowlist, **81**-key schema), tri-state guard modes (`hygiene.config_anti_tamper`, `bar.protected_files_mode` + branch-scoped approval, `workflow.lead_delegation_mode`, `specialists.architect_provenance`), `ModeExcluded`, Global Mode zero-footprint, and isolated `--home` resolution.
- **Linear-Time Performance & Memory-Bound Tests**:
  - Maldrek relies on Go's linear-time RE2 regex engine and explicit resource bounds. Include large/pathological-input bounded-work tests for parsers, scanners, and validators (`internal/checkbar/checkbar_test.go`, `internal/testparsers/`) confirming linear scaling and upper-bounded collection (such as violation caps and untracked-file byte/count limits) without memory blowups or hangs.
  - Keep unit and contract suites fast and self-contained so the entire repository completes well within CI timeouts under `-race -count=1`. Avoid spawning external compiled `maldrek` subprocesses inside unit tests when `cli.NewApp(&stdout, &stderr).Execute(...)` exercises the exact Cobra command tree in-process.

## Testing & Verification Idioms

- **In-Process CLI Testing Harness**: Follow `runCLI(t, app, args...)` in `internal/cli/cli_test.go` using `cli.NewApp(&stdout, &stderr)` and `app.Execute(args)` to capture exit codes, stdout, and stderr cleanly in parallel-safe buffers. Assert both human-readable table/status output and strict `--json` decoding (checking non-null empty arrays `[]`, exact field names, and error payload structure).
- **Complete Cross-OS Home Isolation Helper**: Mirror `isolateUserConfigHome` (`internal/cli/skills_tailor_cli_test.go`) whenever CLI subcommands touch user config, cache, or external state:
  ```go
  home := filepath.Join(t.TempDir(), "sandbox-home-sentinel")
  xdgCfg := filepath.Join(home, ".config")
  localData := filepath.Join(home, ".local")
  xdgCache := filepath.Join(home, ".cache")
  xdgState := filepath.Join(home, ".local", "state")
  for _, d := range []string{xdgCfg, localData, xdgCache, xdgState} {
      if err := os.MkdirAll(d, 0o700); err != nil {
          t.Fatal(err)
      }
  }
  t.Setenv("HOME", home)
  t.Setenv("USERPROFILE", home)
  t.Setenv("XDG_CONFIG_HOME", xdgCfg)
  t.Setenv("APPDATA", xdgCfg)
  t.Setenv("LOCALAPPDATA", localData)
  t.Setenv("XDG_CACHE_HOME", xdgCache)
  t.Setenv("XDG_STATE_HOME", xdgState)
  ```
- **Deterministic File-Tree & Byte-Equality Comparisons**: Reuse patterns like `collectFileTree` / `assertFileTreesEqual` (`internal/cli/pr2_cli_test.go`) to verify `--dry-run`, `--check`, `sync`, and `install-global --uninstall` leave expected files untouched byte-for-byte.
- **Standard Local Verification Sequence (run every command as a standalone single-command invocation — never chaining with `&&`, `;`, `||`, multi-line scripts, or `$(...)`):**
  1. Run uncached race-enabled tests across all packages:
     ```sh
     go test -race -count=1 ./...
     ```
  2. Verify cross-OS static analysis and Windows compilation (matching `.github/workflows/ci.yml`):
     ```sh
     go vet ./...
     CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...
     CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./...
     ```
  3. Scaffold missing `docs/tests.md` bullets in exact source order, author concise behavior descriptions without concrete figures, and verify zero parity or doc-reader violations:
     ```sh
     go run ./cmd/maldrek check-tests --scaffold
     go run ./cmd/maldrek check-tests --json
     ```
  4. Run the full Bar gate (`protected_files`, `doc_readers`, `no_test_figures_in_docs`, and folded pre-screens) plus sync/doctor checks:
     ```sh
     go run ./cmd/maldrek check-bar --json
     go run ./cmd/maldrek sync --check --json
     go run ./cmd/maldrek doctor --allow-missing-specialists --json
     ```
  5. When testing outside-repo Global Mode smoke flows, execute a compiled static binary (`CGO_ENABLED=0 go build -trimpath`) from a clean temp directory with `MALDREK_ROOT` unset and `--home` pointing to a temp sentinel directory.

## Workflow & Bar Guardrails

- **Hard-Ban Fidelity**: Respect every Maldrek Hard Ban unconditionally:
  - Keep read-only code, security, and performance reviewers strictly read-only with zero file mutations or shell execution while a review is active.
  - Never push any post-sweep code or test edit without running a fresh re-sweep (`sweep-prep` plus fresh independent review/re-review).
  - Always perform independent triage on review findings and pre-commit fix-verification triage on Round 2+ fixes before re-sweeping.
  - Never modify `bar.protected_files` (`docs/intent.md`) without explicit owner approval (governed by `bar.protected_files_mode`: `enforce` in `strict` with branch-scoped approval via `allow-once --action protected-file` or `--allow-protected`, `advisory` in `standard`, `off` in `light`), never narrow repo rules, and never weaken or delete safety guards to make a test pass.
- **Standalone Individual Commands Rule:** Execute every shell command (`git`, `gh`, `maldrek`, `go test`, `go vet`, `go run`, `go build`, lint) as a standalone single-command invocation — NEVER chain multiple commands with `&&`, `;`, `||`, multi-line shell scripts, `$(...)` subshells, or unnecessary variable expansions — so harness prefix-based auto-approval works seamlessly without re-prompting the user on every new chat.
- **Never Monkey-Patch Dependency Lockfiles Rule:** NEVER hand-edit, patch, or fabricate hashes or entries in dependency lockfiles (`go.sum`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `Pipfile.lock`, `Gemfile.lock`, `composer.lock`, `Package.resolved`, `pubspec.lock`, `mix.lock`, `flake.lock`, `packages.lock.json`, `gradle.lockfile`, etc.); always update or regenerate lockfiles exclusively via the ecosystem's canonical package manager command (`go mod tidy`, `npm install`, `pnpm install`, `yarn install`, `cargo update`, `uv lock`, `bundle install`, etc.), and flag hand-patched or stale lockfiles as Bar #1 bugs (rule/review check only; zero blocking hook).
- **Strict Bar Compliance for Tests & Docs**:
  - Keep all test files inside `tests.roots` (`["."]`) honoring `tests.ignore_globs`.
  - Keep zero doc-reading tests (`tests.check_doc_readers = true`).
  - Keep 1:1 `docs/tests.md` parity (`bar.require_tests_doc_parity = true`) verified by `maldrek check-tests`.
  - Keep concrete test figures (counts, timings, sizes, percentages, dates, numeric assertions) strictly in Go test source code and out of `docs/tests.md` or other Markdown files (`bar.no_test_figures_in_docs = true`), verified by `maldrek check-bar`.
  - Respect `bar.real_cases_only` semantics in config-matrix tests: when enabled, edge cases require a verified real case reference in `docs.tests` or comments, while safety guards are never dropped.
- **Hygiene & Rolling Release Branch Discipline**:
  - Never stage blocked globs (`git.blocked_staged_globs`: `.env`, `.env.*`, `.maldrek.local.toml`, `*.db`, `*.sqlite`, `*.sqlite3`, `*.pem`, `*.key`) or temporary test artifacts, and never force-push.
  - Target `release/next` for releasable test and product changes (`cmd/`, `internal/`, `embed_test.go`, `docs/tests.md`, `.maldrek/specialists/`) and target `main` only for non-releasable maintenance changes (`docs/nits/`, `docs/findings.md`, `.github/`), per `AGENTS.md`.
- **Exit Criteria Before Hand-Off**:
  - Every new or fixed failure class is pinned by a deterministic Go test that failed before the fix and passes after.
  - `go test -race -count=1 ./...` and `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...` exit with zero failures.
  - `maldrek check-tests --json`, `maldrek check-bar --json`, and `maldrek sync --check --json` all report `ok: true` with zero missing/extra/wrong-section tests, zero doc-readers, and zero figure violations.
