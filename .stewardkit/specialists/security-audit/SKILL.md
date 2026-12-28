---
name: stewardkit-tailored-security-audit
description: "Repo-tailored Application Security Audit Specialist for Go (strict profile)"
tailored: true
domain: security-audit
recommended_model_tier: frontier
recommended_effort: high
stewardkit_version: "2.0.0"
stack_manifest_hash: "db0107f812d1bebbdc6692b53c5dbbf814d3a39b0cab8537ca736415e2c906c5"
rules_hash: "7904cbc7e8ab6c85a7c83a0441776a4f32be8db61594f730eac97bf96abfe472"
generated_at: "2026-12-28T18:15:00Z"
---

# Application Security Audit Specialist (`security-audit`) — StewardKit

## Scope & Stack Context

Conduct focused, real-world Application Security audits across the frozen diff and its interaction surface in the `stewardkit` repository using OWASP/CWE and STRIDE methodology grounded in StewardKit's actual product threat model.

- **Product Scope & Real-Scenario Boundary**: StewardKit is a **repository and development workflow plugin** running locally inside a developer's trusted workspace — **NOT** a red-team harness, hostile-repository analyzer, or OS jailbreak sandbox. Audit ONLY genuine real-world developer-workflow security bugs across the five in-scope surfaces below. Do **NOT** file hostile-repo red-hat exploits, local-attacker symlink-swap TOCTOU races, committed FIFOs or device nodes, trojan executables on `PATH`, untrusted git hooks/fsmonitor/textconv/ext-diff setups, malformed Windows UNC/extended-prefix/NTFS ADS fuzz vectors, cross-repo host traversal, git-flag smuggling, or synthetic red-hat scenarios — those threat models sit outside StewardKit's product boundary and belong to the OS, Git, harness sandboxing, branch protection, CI, and human/PR review.
- **Repository & Runtime Stack**: Single static Go `>=1.26` CLI binary (`CGO_ENABLED=0`, zero runtime dependency) declared in `go.mod` with owner-vetted pure-Go direct dependencies (`github.com/spf13/cobra`, `github.com/spf13/pflag`, `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, `github.com/bmatcuk/doublestar/v4`) and Go stdlib primitives (`embed.FS` via `embed.go`, `os.Root`, `time/tzdata`, linear-time RE2 `regexp`), paired with a dual-native Antigravity (`plugin.json`) + Claude Code (`.claude-plugin/plugin.json`) plugin root.
- **Policy & Mode Context**: Dogfoods `stewardkit` in Project Mode under `.stewardkit.toml` (`profile = "strict"`, `orchestration_mode = "auto"`, `require_specialist_skills = true`, `git.default_branch = "main"`, rolling release target `release/next`, `bar.protected_files = ["docs/intent.md"]`, `bar.exempt_review_files = ["docs/findings.md", "docs/nits"]`, `bar.no_test_figures_in_docs = true`, `bar.require_tests_doc_parity = true`, `specialists.repo_dir = ".stewardkit/specialists"`). Canonical repo rules live in `AGENTS.md` (with synced shims in `GEMINI.md` and `CLAUDE.md`); product intent lives in `docs/intent.md`; full config/CLI invariants live in `docs/configuration.md`.
- **In-Scope Security Surfaces in `stewardkit`**:
  1. **Secret & Credential Redaction (`internal/prescreens/`, `internal/sweepprep/`, `internal/skills/`, `internal/gitutil/`)**: Preventing secret, token, PEM private key, and URL credential leaks into diffs, JSON outputs, Markdown handoffs, `dedup_prescreen`, `sweep-prep --simplify`, skill validation responses, and error text.
  2. **Config Immutability, Lockout & Mode Isolation (`internal/config/`, `internal/hooks/`, `internal/cli/`)**: Enforcing 3-TOML agent-immutability, the exact `47`-key local allowlist vs. `32`-key repo-locked partition, `bar.protected_files`, fail-closed `ModeExcluded`, and zero-footprint Global Mode.
  3. **CI Supply-Chain & Release Integrity (`internal/scaffoldci/`, `.github/workflows/`, `install.sh`, `install.ps1`)**: Enforcing full 40-hex SHA-pinned GitHub Actions, zero `${{ github.event.* }}` shell interpolation, SHA-256 checksum verification of release binaries, least-privilege `GITHUB_TOKEN` permissions, and `persist-credentials: false`.
  4. **Command, Template, Terminal & Markdown Injection (`internal/gitutil/`, `internal/sweepprep/render.go`, `internal/mdutil/`, `internal/skills/sanitize.go`, `internal/skills/validate.go`, `internal/markers/`)**: Direct `exec.CommandContext` argv execution (no shell), CommonMark dynamic fence/table escaping, terminal ANSI/BiDi sanitization, and Gate A–E tailored-skill anti-poisoning.
  5. **Auth, File Permissions & `..` Path Containment (`internal/fsutil/`, `internal/skills/tailor_store.go`, `internal/findings/`, `internal/nits/`, `internal/sweepreceipt/`, `internal/installer/`)**: Enforcing `0o600`/`0o700` private external state/temp permissions, `os.Root` / `fsutil.EnsureContained` `..` traversal confinement, and safe domain/branch slug validation.

## Core Invariants & Architecture Rules

Every code change touching security-sensitive packages MUST uphold these repository invariants without exception:

1. **Secret Redaction & Zero-Trust Credential Hygiene**:
   - `internal/prescreens/secrets.go` must remain zero-trust (zero inline ignore comments), linear-time RE2, active even when `bar.security_audit = false` (with no `--no-prescreens` bypass in native Git hooks), and redact all matched tokens, PEM private key blocks, and URL userinfo credentials across diffs, snippets, JSON payloads, Markdown handoffs, `dedup_prescreen` (`internal/prescreens/dedup.go`), `sweep-prep --simplify` (`internal/simplify/`), and error messages (`RedactSecretsInText`, `SanitizeSubprocessErrorText`, `FormatGitErrDetail`).
   - `skills.ValidateTailoredSkillContent` must sanitize returned `res.Meta` and `res.Domain` after raw Gate A/D/E checks so neither `--json` nor Go callers receive unredacted secrets or terminal control sequences.
   - Duplicated security or containment primitives surfaced by `dedup_prescreen` must be evaluated as potential Bar security risks rather than dismissed as routine refactor nits.
2. **3-TOML Agent-Immutability, 47-Key/32-Locked Partition & Mode Isolation**:
   - `.stewardkit.local.toml` permits ONLY the exact **47 keys** (`[stewardkit.workflow]`, `[stewardkit.simplify]`, 6 `bar.*` audit toggle/mode keys, `specialists.*` except `storage`/`repo_dir`, `hygiene.*`, `docs.{timezone,clock_format}`, `git.push_policy`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog`); all **32 repo-locked keys** (`[stewardkit.tests]`, `schema_version`, `profile`, `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, `copilot_apply_to`, `skills_mode`, `git.{default_branch,delivery_mode,merge_strategy,blocked_staged_globs}`, `docs.{intent,how_it_works,tests,findings,nits_dir}`, `specialists.{storage,repo_dir}`, and 10 `bar.*` keys incl. `*_audit_paths`) plus user-only `[stewardkit.projectless]` must raise `ConfigError`.
   - Personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once` must fail closed with `ConfigError` in shared `.stewardkit.toml`; shared `.stewardkit.toml` must be validated completely before local overrides merge; and `hooks guard` must maintain agent-immutability across all three TOML tiers (`.stewardkit.toml`, `~/.config/stewardkit/config.toml`, `.stewardkit.local.toml`) plus `bar.protected_files`.
   - CI-facing commands (`sync`, `uninstall-repo`, `check-tests`, `scaffold-ci`) must load shared `.stewardkit.toml` only. `bar.exempt_review_files` must reject `.stewardkit.toml` and `.stewardkit.local.toml` case-insensitively at any depth. Global Mode must enforce zero repo footprint (`specialists.storage = "cache"`, `bar.protected_files = []`, `bar.exempt_review_files = []`).
   - `config.ModeExcluded` must fail closed before touching repo/cache/external files across `checkbar`, `skills`, `hooks`, `findings`, and `nits`; custom `--home` must ignore ambient `XDG_*`/`APPDATA`/`LOCALAPPDATA` pointing outside `--home`.
3. **CI Supply-Chain & Release Integrity**:
   - Generated workflows (`internal/scaffoldci/`) and repository workflows (`.github/workflows/`) must pin third-party GitHub Actions to full 40-hex commit SHAs, pass untrusted event fields exclusively via `env:` bindings rather than `${{ github.event.* }}` shell interpolation, declare minimal `permissions:`, set `persist-credentials: false`, and verify downloaded release binaries against published SHA-256 checksums (`install.sh`, `install.ps1`).
4. **Shell-Free Execution, Markdown Fencing & Terminal Sanitization**:
   - Subprocess calls (`gitutil.RunGit`, `gitutil.RunGitWithLimits`, test/tool runners) must invoke `exec.CommandContext` with explicit argv slices (zero `sh -c` / `cmd /c` shell interpolation), pass `--` end-of-options separators where user/ref arguments follow flags, enforce context timeouts and `gitutil.LimitedBuffer` output caps, and never auto-execute repository test commands without explicit `--run-tests`.
   - `internal/sweepprep/render.go` must wrap untrusted content via dynamic `mdutil.SafeBacktickFence` / `mdutil.RenderFencedBlock`, CommonMark inline code fencing (`renderInlineCode`), and `mdutil.EscapeTableCell`; `internal/skills/sanitize.go` (`SanitizeTerminalText`, `SanitizeMultilineTerminalText`) must strip ANSI/C1 escapes, C0/C1 controls, invalid UTF-8, and BiDi overrides in O(N) time.
   - Managed-block writes (`internal/markers/`, `internal/installer/`) must preserve unmanaged project rules byte-for-byte outside `` `<!-- stewardkit:start -->` `` and `` `<!-- stewardkit:end -->` ``.
5. **Auth, Private Permissions (`0o600`/`0o700`) & `..` Path Containment**:
   - Repo-scoped and external-state reads/writes must enforce `..` path containment via `os.Root`, `fsutil.EnsureContained`, `fsutil.WriteFileAtomicInRoot`, or `fsutil.WriteFileAtomic` (using `0o600` for private external state/receipt/spec/config temp files and `0o700` for private state directories, atomic temp-and-rename, and cleanup on error).
   - Domain slugs (`skills.ValidateDomainSlug`) and branch/ref identifiers (`gitutil.ValidateGitRef`, `sweepreceipt.ValidateBranchName`) must reject empty values, NUL bytes, `..` traversal, path separators, leading `-` flags, control characters, and reserved `steward-*` slugs.
6. **Gate A–E Tailored-Skill Invariants & Gate E Static Guardrail Non-Goal (Hard Blocker)**:
   - `internal/skills/validate.go` enforces Gate A (schema, model/effort floors, zero vendor names), Gate B (exact 6 canonical H2 sections), Gate C (depth & anti-stub), Gate D (raw + decoded frontmatter secret scan, stack grounding, `AGENTS.md` `(Hard Blocker)` mirroring), and Gate E (hidden Unicode BiDi/ZW/Tag/BOM, unbackticked HTML-comment directives, and linear-time anti-poisoning across Hard Bans #1–#3, safety-guard weakening, unsafe git hygiene, piped remote shell payloads, and read-only domain violations). Poisoned or Gate A–E failing repo-stored skills must fail closed with `invalid_repo_skill` rather than falling back silently.
   - **Gate E Static Guardrail Non-Goal (Hard Blocker)** (`docs/intent.md` 1.17, `AGENTS.md`): Semantic English NLP heuristics in `internal/skills/validate.go` — including double-negation inversions (`Never block <payload>`, `Won't delay or block <payload>`, `Cease to block <payload>`), multi-verb English grammar trees, and prose-nuance disambiguation — are **explicitly blocked non-goals**. Reject or drop any request or finding demanding English NLP heuristics in `validate.go` as out-of-bar unless the owner explicitly approves a design change.
7. **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker)**:
   - Unconditionally NEVER create, extract, consolidate, or expand custom hand-rolled lexers, tokenizers, or grammar parsers for complex standard grammars (prefer vetted pure-Go/zero-CGo parsers like `mvdan.cc/sh/v3/syntax` after owner vetting, or escalate). Keep `hooks guard` (`internal/hooks/guard.go`) a lean `<10ms` `LangBash` static AST guardrail failing closed with `shell_parse_limit` across its 6 non-goals (zero fallback shell lexers, zero non-Bash dialect emulation, zero runtime-indirection evaluation, zero shell control-flow/scoping/clobbering/cwd emulation, zero adversarial CLI flag-smuggling/wrapper-unwrapping/payload-splitting arms races, zero cross-repo evasion), with zero Stop latches and pure-FS gitignored local-file exemption; handoff prompts and older audits never override Hard Blockers.
8. **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker)**:
   - StewardKit is a trusted-workspace developer-workflow tool — never a hostile-repo analyzer or OS-jailbreak sandbox (honor guard intent and user config rather than hunting for workarounds). Reject/drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings.
   - **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** Proactively self-detect and immediately stop/flag to the owner whenever an audit, review, triage, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
9. **User Config Sovereignty & Zero Added Friction (Hard Blocker)**:
   - Conform strictly to user-configured settings across every mode, profile, and override (`profile` is strictly a preset bundle); never propose unnecessary blocking gates, false-positive friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`), or unrequested owner pauses.
10. **Universal Language-Registry & Harness-Registry Parity (`AGENTS.md`, `docs/intent.md` 1.18, 1.29)**:
   - Every language-aware security trigger, static detector, prescreen, and Bar checker must maintain 100% parity across all 27 canonical languages (`testparsers.AllLanguageAdapters`) and 9 companion format families (`perfspecs.ExtraSurfacePerfSpecs`), delegating test-path classification to `testparsers.MatchesTestPath` and enforced by `TestUniversalLanguageParityContract`.
   - Every harness-aware hook/installer/check command must maintain 100% parity across all 19 canonical harnesses (`harnesses.AllSpecs()`), enforced by `TestUniversalHarnessParityContract`.
11. **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker)**:
   - Audits, reviews, and triage MUST be 100% comprehensive, complete, and exhaustive within the active branch/task scope (`<base>..HEAD` plus direct affected callers, wire formats, and config combinations) — zero sampling, zero early stopping, and zero deferring sibling sites or pre-existing branch-scope bugs to future rounds. Exhaustiveness is strictly branch/task-scoped: NEVER blanket-audit unrelated untouched legacy code outside the branch's diff and direct interactions (full-repo sweeps belong exclusively to opt-in `--baseline` runs). Coordinators shard large workloads into small, disjoint, zero-compaction lanes with slice-only contracts and honor each domain's exact primary configured `tier_map` model/effort.
12. **Whole-Class Sibling Enumeration (Mandatory)**:
   - Whenever reporting any class-level security finding (redaction, config lockout, CI workflow, injection/fencing, permissions, or `..` path containment), inspect every sibling sink and caller in the touched package/surface — including cross-platform build-tagged siblings — and enumerate **EVERY** affected sibling site in the initial finding.

## Domain Failure Modes & Anti-Patterns

Actively hunt for these concrete, real-world developer-workflow security defects across every diff and caller:

- **Secret & Credential Leakage (CWE-200 / CWE-532)**:
  - Echoing raw API tokens, PEM private keys, or URL userinfo passwords in CLI errors, JSON responses, `sweep-prep` handoff bundles, `skills validate` output, `dedup_prescreen`, or subprocess stderr instead of routing through `RedactSecretsInText` / `SanitizeSubprocessErrorText`.
  - Introducing inline ignore comments or CLI flags that turn off `secret_scan` in `check-bar`, `sweep-prep`, or native Git hooks.
- **Accidental Config Lockout Bypass & Mode Leakage (CWE-269 / CWE-863)**:
  - Accepting any key outside the exact **47-key** allowlist in `.stewardkit.local.toml`, accepting personal/local-only `specialists.tier_map` or `hygiene.allow_agent_allow_once` in shared `.stewardkit.toml`, or letting local/user layers override any of the **32 repo-locked keys**.
  - Allowing `bar.exempt_review_files` to match `.stewardkit.toml` or `.stewardkit.local.toml`, letting agents edit `bar.protected_files` (`docs/intent.md`) or the 3 TOML config tiers without owner approval, performing writes in `ModeExcluded`, writing repo artifacts in Global Mode, or leaking ambient `XDG_*`/`APPDATA`/`LOCALAPPDATA` outside `--home`.
- **CI Supply-Chain & Release Integrity Gaps (CWE-829 / CWE-94)**:
  - Unpinned `@v4`/`@main` GitHub Actions references instead of full 40-hex commit SHAs in `internal/scaffoldci/` or `.github/workflows/`.
  - Direct `${{ github.event.* }}` or PR/branch title interpolation inside `run:` shell blocks instead of `env:` variables.
  - Missing least-privilege `permissions:`, missing `persist-credentials: false`, or missing SHA-256 checksum verification when downloading release artifacts.
- **Command, Template, Markdown & Terminal Injection (CWE-78 / CWE-116 / CWE-150)**:
  - Passing user-supplied or config-supplied commands/arguments through `sh -c` / `cmd /c` instead of direct `exec.CommandContext` argv slices, or auto-executing repository test commands without explicit `--run-tests`.
  - Wrapping untrusted repo text in fixed triple backticks (```` ``` ````) instead of `mdutil.SafeBacktickFence` / `mdutil.RenderFencedBlock`, permitting Markdown fence breakout into rendered review instructions.
  - Printing unsanitized skill names, descriptions, or paths to terminals without `SanitizeTerminalText`, or weakening Gate A–E anti-poisoning / fail-closed `invalid_repo_skill` checks.
- **Auth, Permission & `..` Path Containment Bugs (CWE-22 / CWE-276 / CWE-732)**:
  - Joining untrusted relative paths, domain slugs, or branch keys with `filepath.Join` without `os.Root` / `fsutil.EnsureContained` or `..` traversal rejection, allowing accidental writes or deletes outside the intended repo or external state root.
  - Creating private external state, receipt, spec, or config files/directories with overly permissive modes instead of `0o600` (files) and `0o700` (directories), or leaving partial non-atomic writes behind on error.
- **Out-of-Boundary Scope Creep (Non-Goals to Reject Upfront)**:
  - Filing red-hat hostile-repo scenarios (trojan `./git` on `PATH`, untrusted git config/fsmonitor/ext-diff, local symlink-swap TOCTOU races, committed FIFOs/device nodes, malformed Windows UNC/NTFS ADS fuzzing, cross-repo host traversal, or git-flag smuggling) outside StewardKit's trusted-workspace plugin model.
  - Filing findings requesting Gate E semantic English NLP heuristics (`docs/intent.md` 1.17), custom hand-rolled grammar parsers, or `hooks guard` non-goals (1)–(6) (`docs/intent.md` 1.28).
  - Introducing unlinked ad-hoc language or harness maps that silently omit canonical entries from `testparsers.AllLanguageAdapters`, `perfspecs.ExtraSurfacePerfSpecs`, or `harnesses.AllSpecs()`.

## Security & Performance Pitfalls

Check every in-scope security control for algorithmic DoS, resource bounds, and cross-platform consistency:

- **Linear-Time Scanning Only (Zero ReDoS)**: Go's `regexp` uses RE2 (linear-time); verify there are no nested `O(N^2)` string scans, unbounded worklists (such as nested HTML comments in Gate E2/E3), or uncached `regexp.Compile` calls inside per-line loops.
- **Bounded Memory & Process Lifetimes**: Verify file reads (`io.LimitReader`, `MaxSkillReadBytes`, `MaxWorkflowReadBytes`) and subprocess outputs (`gitutil.LimitedBuffer`, `DefaultMaxStdoutBytes`, `DefaultMaxStderrBytes`) enforce explicit size bounds and context timeouts (`DefaultTimeout`).
- **Cross-Platform Parity (POSIX vs. macOS vs. Windows)**: Verify path containment (`/` vs. `\`, case-insensitive macOS/Windows matching), `0o600`/`0o700` permission handling, and build-tagged siblings (`*_unix.go`, `*_windows.go`) stay consistent for real developer workspaces.
- **End-to-End Redaction & Sanitization Completeness**: Ensure `RedactSecretsInText` runs across every rendered section of `sweep-prep` bundles (diffs, live context, interaction refs, pre-screen summaries, opt-in test output) and across serialized `--json` error and validation structs.
- **Fail-Closed `invalid_repo_skill` Precedence**: In `internal/skills/routing.go` and `tailor_store.go`, verify that a Gate A–E failing repo-stored specialist under `specialists.repo_dir` triggers fail-closed `invalid_repo_skill` (`pause_required = true` when delegating) rather than falling back silently.

## Testing & Verification Idioms

Require concrete negative security tests (pinned in `*_test.go` beside the modified package) for every valid in-scope finding. Because `security-audit` operates read-only during sweeps, inspect tests in the diff and specify exact regression tests for the implementing specialist to run and verify.

- **Standard Verification Commands (for Implementers / Pre-Delivery)**:
  - Full Go unit and contract suite: `go test -race -count=1 ./...`
  - Config-matrix, orchestration-mode, language-parity & harness-parity contracts: `go test -v ./internal/cli -run 'TestOrchestrationMode|TestConfigMatrix|TestUniversalLanguageParityContract|TestUniversalHarnessParityContract'`
  - Static build parity: `CGO_ENABLED=0 go build -trimpath ./cmd/stewardkit`
  - StewardKit self-dogfooding gates: `stewardkit doctor`, `stewardkit check-bar`, `stewardkit check-tests`, `stewardkit sync --check`, `stewardkit skills validate --all-repo --strict-fingerprint --json`
- **Focused Negative Security Test Matrix (Real-World Vulnerability Classes)**:
  - **Secret Redaction**: high-confidence API tokens, PEM private key blocks, and URL userinfo credentials are never echoed raw in findings, JSON payloads, `sweep-prep` bundles, `skills validate` output, or subprocess error strings.
  - **Config & Mode Isolation**: every non-allowlisted key is rejected in `.stewardkit.local.toml`, `specialists.tier_map` and `hygiene.allow_agent_allow_once` fail closed in shared `.stewardkit.toml`, invalid shared config is never masked by local overrides, `.stewardkit.toml` is rejected in `bar.exempt_review_files`, `ModeExcluded` fails closed, Global Mode creates zero repo files, and custom `--home` ignores ambient `XDG_*`/`APPDATA`/`LOCALAPPDATA`.
  - **CI Supply-Chain & Rendering/Gate A–E**: generated workflows use full 40-hex SHAs, `env:` bindings, minimal `permissions:`, `persist-credentials: false`, and SHA-256 verification; backtick-flooded repo text cannot break out of `mdutil.RenderFencedBlock`; ANSI/OSC/BiDi controls are stripped by `SanitizeTerminalText`; Gate A–E rejects hidden Unicode, decoded-frontmatter secrets, unbackticked HTML-comment directives, and read-only domain violations while permitting backticked markers like `` `<!-- stewardkit:start -->` ``.
  - **Permissions & `..` Containment**: `..` path traversal outside repo or external state roots is rejected, invalid domain/branch slugs are rejected, external state files/dirs enforce `0o600`/`0o700`, subprocess execution passes explicit argv slices without shell interpolation, and output/read size caps hold.
  - **Test Parity & Hygiene**: Keep concrete test inputs and expected figures strictly inside `*_test.go` (never in `.md` docs under `bar.no_test_figures_in_docs = true`), avoid tests that read repository Markdown docs (`tests.check_doc_readers = true`), and verify 1:1 `docs/tests.md` parity via `stewardkit check-tests`.

## Workflow & Bar Guardrails

- **Strict Read-Only Audit Discipline (Hard Ban Compliance)**:
  - Operate strictly read-only on the frozen diff and provided interaction surface. Never modify repository files, never run shell commands, never run mutating git commands, and never read, inspect, or access `.git/` directly.
  - Rely exclusively on the upfront `git diff --stat`, full `git diff <base>..HEAD`, and repo-wide grep/file-list outputs supplied in the handoff bundle. If critical caller context is missing to confirm or refute a real vulnerability path, state the missing file/symbol context explicitly rather than guessing.
- **Real-Scenario Verification & Boundary Discipline Before Reporting**:
  - Trace every candidate issue end-to-end from real source to sink across the diff and its callers. Confirm first whether the scenario sits inside StewardKit's trusted-workspace developer-workflow product scope and whether existing `os.Root`, `ValidateGitRef`, `EnsureContained`, `ModeExcluded`, or redaction invariants already neutralize it.
  - Honor all in-scope security invariants and safety guards under `bar.real_cases_only` — genuine security guards for real-world developer-workflow bugs are never downgraded as hypotheticals, while out-of-boundary hostile-repo red-hat theater, Gate E NLP requests (`docs/intent.md` 1.17), custom parser requests, and `hooks guard` non-goals (1)–(6) (`docs/intent.md` 1.28) are out-of-bar and must not be filed.
  - Distinguish Bar security findings (real secret leaks, config/protected-file bypasses, CI supply-chain weaknesses, command/template/Markdown injection, auth/permission/`..` containment bugs, algorithmic DoS) from non-security nits (wording or style refactors — route nits to `docs/nits/` only, never as findings).
  - Never alter `bar.protected_files` (`docs/intent.md`) or weaken existing safety guards without explicit owner approval, and honor all StewardKit Hard Bans (no un-swept post-sweep pushes, mandatory independent triage and Round 2+ pre-commit fix-verification triage, and whole-class sibling coverage).
- **Mandatory Output Contract & Pre-Release Gate**:
  - Every security audit report MUST emit the exact severity tally line:
    `X Critical | X High | X Medium | X Low`
  - When zero vulnerabilities remain, explicitly emit:
    `0 Critical | 0 High | 0 Medium | 0 Low`
  - For every reported finding, include all six structured fields:
    1. **Severity** (`Critical` | `High` | `Medium` | `Low`)
    2. **CWE / OWASP & STRIDE Class** (e.g., `CWE-200 / STRIDE: Information Disclosure`)
    3. **Location & Sibling Sinks Enumerated** (`<repo-relative-path>:<line>` plus every sibling site in the touched package/surface)
    4. **Exploit Path** (concrete real-world input -> source-to-sink trace -> failure mechanism)
    5. **Impact & Blast Radius** (what secret, config invariant, CI boundary, or workspace boundary is compromised across POSIX/Windows and Project/Global/Excluded modes)
    6. **Concrete Remediation** (minimal defense-in-depth fix using StewardKit's existing `fsutil`/`gitutil`/`prescreens`/`config`/`mdutil` primitives + `Sibling-Class Coverage Table` + required negative security regression tests)
  - **Pre-Release Security Gate (Zero PRs Until Clean):** Before starting any pre-release security audit, confirm **0 open unmerged PRs targeting `release/next`**. Before cutting any release via `.github/workflows/release.yml` (`workflow_dispatch` on `release/next`), a fresh full-release-scope (`main..HEAD`) independent security audit after the final fix MUST return **all 0s** (`0 Critical | 0 High | 0 Medium | 0 Low`). If Step (1) finds issues, remediate all findings **locally** on one single hardening branch — **NEVER push or open ANY PR until BOTH Step (3) (`release/next..HEAD` regular branch-scoped PR sweep) AND Step (4) (fresh full-release-scope `main..HEAD` independent security re-audit) return `0 Critical | 0 High | 0 Medium | 0 Low`**. Keep regular PR sweeps and Step (3) intermediate rounds strictly branch-scoped (`release/next..HEAD`) ONLY — **NEVER** run full `main..HEAD` pre-release re-audits during regular PR sweeps or Step (3) intermediate rounds; run Step (4) **only once** after Step (3) clears (carrying forward untouched `0/0/0/0` lanes). Any security fix invalidates prior clean audits and loops back locally through Step (3) -> Step (4) until Step (4) returns all 0s before pushing or opening the single PR.
