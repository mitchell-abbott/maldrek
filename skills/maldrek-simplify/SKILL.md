---
name: maldrek-simplify
description: >-
  Executes Tier 2 lossless code simplification and deduplication (automatic in
  maldrek-sweep when simplify.auto_sweep = true, or on-demand via sweep-prep
  --simplify / --scope / --baseline across 27 languages and 9 companion
  formats): read-only refactoring discovery, independent Rule-of-Three triage,
  owner plan check-in, pre/post test proof, and mandatory frozen maldrek-sweep.
---

# Lossless Code Simplification & Deduplication

## When to use

Diff-scoped **Tier 2** lossless simplification and deduplication triggers **automatically** as a first-class pass inside `maldrek-sweep` whenever `[maldrek.simplify].auto_sweep = true` (profile-aware default: `true` in `standard`/`strict`, `false` in `light`; all 6 `[maldrek.simplify]` keys are in the 50-key `.maldrek.local.toml` / Project-Mode user `config.toml` allowlist; profile-aware `auto_sweep`/`dedup_prescreen` backfilled in `.maldrek.toml` via `maldrek sync --backfill-config`, while `maldrek user-config backfill` backfills only the 4 non-profile-varying `[maldrek.simplify]` keys in user `config.toml`). Invoke this skill directly with `maldrek sweep-prep --simplify [--scope <path>... | --baseline]` for on-demand diff-scoped polish (including overriding `auto_sweep = false`), scoped subsystem cleanup (`--scope <path>`), or chunked whole-repo cleanup (`--baseline`). `--scope` and `--baseline` require explicit Owner Plan Check-In (`owner_checkin_required = true`), while diff-scoped runs keep `owner_checkin_required = false`. Never mix feature additions or bug fixes into a dedicated simplification pass. Read `.maldrek.toml` (+ valid user/local overrides) first.
- **Global Mode (no `.maldrek.toml`):** Zero-footprint (never create `.maldrek.toml`, `.maldrek/specialists/`, `docs/findings.md`, or `docs/nits/`), infer default branch (`origin/HEAD` -> `main`/`master`; skip git in non-git dirs), keep findings/nits in chat (or external state dir if `projectless.state_mode = "external"`), and stay silent when `mode = "excluded"`.

Related: `maldrek-sweep`, `maldrek-orchestrate`, `maldrek-intent-bar`, `maldrek-init`, `maldrek-audit`.

## Procedure

Honor all 5 Hard Bans (`rules/AGENTS.md`): when subagents are active (`subagents`, or `auto` with subagents), Lead NEVER edits repo files or runs mutating git/PR commands (delegate to matched specialists); under `single-agent` or `auto` fallback (no subagents), switch hats sequentially without `require_specialist_skills` pauses and never fabricate delegation.

Scale ceremony to `[maldrek].profile`:
- **`light`:** skip independent triage (`workflow.independent_triage = false`) and `docs.findings`/`docs.nits_dir` (`workflow.findings_hygiene_mode = "off"`) by default; keep pre/post test proof, Lossless Invariants, Owner Plan Check-In (`--scope`/`--baseline`), and final diff review before delivery.
- **`standard` (default) / `strict`:** run full read-only discovery, independent triage, `docs.findings`/`docs.nits_dir`, and frozen `maldrek-sweep` before `pull-request` delivery (`standard` defaults to zero halts/prompts with passing warnings only; `strict` enforces `require_specialist_skills` when delegating, `bar.protected_files_mode = "enforce"` with branch-scoped approval, and `maldrek check-tests` parity).

### Pre-Flight: Branch & Deterministic Analysis

1. **Branch first:** work on a feature branch (e.g., `refactor/<scope>`, never `git.default_branch`; delegate git ops to a matched `git-workflow` specialist when subagents are active, inline under `single-agent`/fallback).
2. **Run deterministic analysis:** in standard diff-scoped sweeps, `maldrek sweep-prep` runs this analysis automatically when `simplify.auto_sweep = true` (setting `simplify_enabled = true`, `simplify_required = true`, and `simplify_triggers` whenever candidates exist); for on-demand, scoped, or whole-repo cleanup (or to override `auto_sweep = false`), execute **`maldrek sweep-prep --simplify [--scope <path> [--scope <path>...] | --baseline] [--out <scratchpad>]`** (mutually exclusive with `--pre-commit`; `--scope` requires `--simplify` and cannot combine with `--baseline` or `--prev-sha`; optional `--base`, `--max-bytes` with `--baseline`, `--run-tests`, `--no-skills`, `--json`):
   - Runs 4 pure-Go deterministic detectors across all **27 canonical languages** and **9 companion format families** (honoring `[maldrek.simplify]` thresholds, `ignore_globs`, and `bar.exempt_review_files`):
     1. **Ranked Type-1/Type-2 clone clusters** (`### Ranked Clone Clusters`)
     2. **Structural complexity hotspots** (`### Structural Complexity Hotspots`)
     3. **Zero-caller unexported/private helper candidates** (`### Zero-Caller Private Helper Candidates`, flagged `verify_before_deleting: true`)
     4. **Trivial redundancy patterns** (`### Trivial Redundancy Patterns`: `redundant_bool_return`, `identical_if_else_branch`, `empty_passthrough_wrapper`)
   - Bundles `## Live Repo-Context Packet`, 4-tier `## Recommended Specialist Bindings` (or `## Simplification Specialist Bindings` under `--baseline`) (`refactoring` plus `triage` when delegating and `workflow.independent_triage = true`), `## Tailored Specialist Actions`, `## Lossless Simplification Guardrails`, and the `.git/` guardrail banner.
   - **Pre-discovery `tailor_required_domains` handling (when delegating):** resolve specialists via 4-tier precedence — validated fresh repo-stored team specialist (`storage = "repo"`, Project Mode only) > strong installed global specialist (`>= min_match_score`) > validated fresh external cache (`storage = "cache"`, default; Global Mode always `cache`) > on-demand tailoring (`maldrek skills tailor-brief` -> Specialist Author -> mandatory **`maldrek skills validate --domain <domain> -- <path>`** before binding). Never mutate `.maldrek/specialists/` during frozen sweeps or Global Mode; pause on fail-closed `invalid_repo_skill`, `tailor_missing = "prompt"`, or legacy `tailor_missing = "off"` + `require_specialist_skills = true`.
   - *(Fallback if CLI unavailable: inspect diff or scoped files manually for repeated blocks, deep nesting/long functions, unused private helpers, and trivial boolean/branch/wrapper redundancies, and assemble a read-only handoff bundle with the `.git/` guardrail banner upfront.)*

### 1. Discovery (Read-Only)

1. Keep the working tree frozen while reviewing candidates. Pass the `sweep-prep --simplify` bundle upfront — never ask read-only reviewers to run shell/git/grep commands or inspect `.git/`.
2. When delegating, bind a read-only `refactoring` specialist via 4-tier precedence and require `Loaded skill: <name> (<path>)` (installed) or `Loaded skill: <name> (<path>) [tailored]` (repo/cache). Under `single-agent`/fallback, run a dedicated read-only **Simplification Reviewer** hat (never fabricate delegation).
3. Review deterministic candidates alongside surrounding callers and tests to produce a ranked candidate list citing `file:line`, target files, and why each change simplifies maintenance without changing behavior.
4. **Diff-scoped comment hygiene (`no-comments`) & terse anti-filler (`unslop`) discipline:** During diff-scoped simplification, flag and strip newly added obvious narrating *"what-not-why"* comments and redundant LLM filler while **strictly preserving** meaningful *"why"* / invariant comments and every executable, directive, or proof comment: Go `//go:embed`, `//go:build`, `//go:generate`, `//nolint`; Python `# type: ignore`, `# noqa`, `# pragma`; JS/TS `// @ts-expect-error`, `// eslint-disable`, JSDoc; Rust `///` doctests and `// SAFETY:`; shebangs `#!/...`; `` `<!-- maldrek:start -->` `` / `` `<!-- maldrek:end -->` `` managed markers; and `bar.real_cases_only` proof comments. Route non-blocking style/comment polish to `docs/nits/style.md` via `maldrek nits add --category style` (never expanding the 7-item Bar and never adding English-prose NLP regexes to static validators).
5. **Proactive ecosystem-library recommendations:** Whenever inspecting **any** non-trivial hand-rolled functionality where a well-known, actively maintained ecosystem library exists (e.g., parsers/lexers/serializers/protocols, CLI/flag parsing, retries/rate-limiting, crypto/auth, scheduling/cron, diffing, file watching, validation, templating, terminal formatting, date/time handling), proactively recommend the library (with concise license, CGo/native, runtime, and footprint tradeoffs) rather than keeping fragile custom implementations—while avoiding dependency bloat for tiny trivial helpers and always deferring manifest edits to owner vetting in §3.

### 2. Independent Triage

*(Skipped when `workflow.independent_triage = false`; `light` profile default.)*
1. When delegating, bind a **distinct** `triage` specialist (`Loaded skill: ...` / `[tailored]`); under `single-agent`/fallback, switch to a separate **Triage** hat.
2. Enforce three mandatory gates on every proposed candidate:
   - **Lossless Invariants:** 100% observable behavior preserved — public APIs, CLI flags/exit codes, JSON/TOML wire schemas, error contracts/messages/types, cross-OS path handling, path/root containment, bounds, secret redactors, and `bar.protected_files` locks remain unchanged.
   - **Rule-of-Three:** extract shared helpers only when non-trivial logic genuinely repeats across 3+ sites or creates real maintenance drift — reject premature, 2-site incidental, or boolean-flag-laden abstractions.
   - **Zero-Caller Verification:** before approving deletion of any `verify_before_deleting: true` private helper candidate, verify no reflection, template, build tag, linker/FFI/export directives, interface hook, or dynamic dispatch references it.
3. Drop risky, speculative, or out-of-scope candidates; log non-blocking future cleanup ideas to `docs/nits/refactor.md` via `maldrek nits add --category refactor` and non-blocking comment/style polish to `docs/nits/style.md` via `maldrek nits add --category style` (when `workflow.findings_hygiene_mode != "off"` — `light` profile default is `"off"` — never treating pure comment polish as an 8th Bar item).

### 3. Owner Plan Check-In

- **`--scope <path>` (repeatable) and `--baseline` (`owner_checkin_required = true`):** MUST pause and present the triaged simplification plan (selected candidates, target files, preserved invariants, and pre/post test proof strategy) for explicit owner approval **before** editing code.
- **New dependency vetting (always required):** Recommending or adding any new dependency ALWAYS pauses for explicit owner vetting and approval before editing project manifests (`go.mod`, `package.json`, `pyproject.toml`, etc.) — even during diff-scoped sweeps where `owner_checkin_required = false`.
- **Diff-scoped default (`--simplify` pre-PR polish on an active feature branch, `owner_checkin_required = false`):** May auto-proceed after triage without pausing unless edits add a dependency, touch `bar.protected_files`, alter shared interfaces, or involve ambiguous tradeoffs.

### 4. Pre/Post Test Proof & Coherent Lossless Execution

1. **Green baseline proof (before editing):** run the repository's own test command directly (e.g., `[maldrek.tests].command` or the project's standard test suite) and confirm a clean green baseline. Stop if baseline tests fail — never refactor on top of red tests.
2. **Coherent lossless edits:** perform a whole-round coherence check (`maldrek-orchestrate`), then apply all approved simplifications atomically in one coherent round (delegate to matched specialist(s) with disjoint file ownership when subagents are active; run Implementer hat inline under `single-agent`/fallback). Never mix feature changes or bug fixes into the refactoring diff.
3. **Green post-refactor proof & Bar checks:** re-run the identical repository test command directly after refactoring to prove identical green tests, run **`maldrek check-tests`** (when `bar.require_tests_doc_parity = true`, updating `docs.tests` via `maldrek check-tests --scaffold --write [--prune-extra]` if helper tests changed), and verify **`maldrek check-bar`** passes cleanly.

### 5. Mandatory Frozen `maldrek-sweep` & Delivery

1. Every simplification change MUST clear a full frozen read-only **`maldrek-sweep`** before delivery: checkpoint commit (`git commit`, pushing per `git.push_policy`; delegated when subagents active), `maldrek sweep-prep`, frozen read-only review (plus security, performance, verifier, and release-manager audits if triggered), independent triage (when `workflow.independent_triage = true`), Round 2+ pre-commit Fix-Verification Triage via `maldrek sweep-prep --pre-commit` for any fix round, and fresh re-review until **0 kept findings** and 0 open owner calls.
2. Never push any post-sweep code or test edit without a fresh re-sweep.
3. Deliver per `git.delivery_mode` (`pull-request` / `direct-merge`) after `maldrek check-bar` and `maldrek sweep-verify` pass (protected natively on `git push` by `maldrek hooks run pre-push`; never merge PRs before required `gh pr checks` / CI status checks pass), then automatically prune stale external state, cache entries, and managed temps on `S10` delivery (`hygiene.auto_clean_on_delivery`, opt out via `--no-clean`) or anytime via `maldrek clean`.

## Pitfalls

- **Violating Rule-of-Three or over-abstracting:** extracting 2-site coincidental similarity or adding mode flags/callbacks to force unrelated callers through one helper increases complexity instead of reducing it.
- **Behavior drift or silent guard weakening:** altering public signatures, CLI flags/exit codes, JSON/TOML schemas, error semantics, cross-OS paths, path/root containment/bound/redaction guards, or `bar.protected_files` unapproved breaks lossless equivalence.
- **Blindly deleting zero-caller candidates:** removing `verify_before_deleting: true` private helpers without checking reflection, templates, build tags, linker/FFI/export directives, or dynamic dispatch breaks hidden callers.
- **Skipping Owner Plan Check-In or mixing scopes:** editing under `--scope` or `--baseline` without owner approval, or bundling feature work/bug fixes into a lossless simplification branch.
- **Stripping executable/directive/invariant comments or expanding The Bar:** never delete compiler/linter/doctest/safety directives (`//go:embed`, `//go:build`, `//go:generate`, `//nolint`, `# type: ignore`, `# noqa`, `# pragma`, `// @ts-expect-error`, `// eslint-disable`, JSDoc, `///`, `// SAFETY:`, `#!/...`, managed markers, or `bar.real_cases_only` proof comments) during comment cleanup, and never promote non-blocking comment/style polish (`docs/nits/style.md`) into an 8th Bar item.
- **Skipping test proof, triage, or frozen `maldrek-sweep`:** refactoring on red tests, omitting identical pre/post green test proof, letting Lead directly edit/mutate git under subagents, or delivering/pushing post-sweep edits without clearing a frozen `maldrek-sweep`.
- **Chaining shell commands or hand-patching dependency lockfiles:** run shell commands (`git`, `gh`, `maldrek`, build, test, lint) as standalone single-command invocations (never `&&`, `;`, `||`, multi-line scripts, or `$(...)`). Never hand-edit or patch dependency lockfiles (`go.sum`, `package-lock.json`, `Cargo.lock`, `uv.lock`, etc.) — always regenerate via the canonical package manager.

## Verification

1. Work lives on a feature branch (never `git.default_branch`), and deterministic simplification analysis ran via automatic `maldrek sweep-prep` (`simplify.auto_sweep = true`, `owner_checkin_required = false`) or explicit `maldrek sweep-prep --simplify` (with Owner Plan Check-In approved for `--scope` or `--baseline`).
2. Read-only discovery bound a matched `refactoring` specialist (`Loaded skill: ...` or `[tailored]`) and independent triage (when `workflow.independent_triage = true`) bound a distinct `triage` specialist (or dedicated single-agent hats without fabricating delegation), enforcing Lossless Invariants, Rule-of-Three, zero-caller verification, and directive-safe diff-scoped comment hygiene (routing non-blocking style polish to `docs/nits/style.md`).
3. Identical pre-refactor and post-refactor test runs of the repository's test command are green, `maldrek check-bar` passes, and `maldrek check-tests` passes when `bar.require_tests_doc_parity = true`.
4. The refactored diff cleared a full frozen `maldrek-sweep` with **0 kept findings** (including Round 2+ pre-commit Fix-Verification Triage if fixes occurred), passed `maldrek check-bar`, `maldrek sweep-verify`, native `pre-push` hook enforcement, and required CI checks, and cleaned up ephemeral temps without following symlinks.
