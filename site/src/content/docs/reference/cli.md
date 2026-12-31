---
title: CLI Reference
description: Complete command, subcommand, and flag reference for the maldrek static binary grouped by workflow stage.
---

Every `maldrek` command discovers the repository root upward from `[repo]` (default `.`) and supports `--json` for structured output (plus `--home` for isolated testing/sandboxes where applicable). Built-in Cobra commands `maldrek help` and `maldrek completion` generate help text and shell completions.

---

## Setup & Sync

### `maldrek install-global`

Install Maldrek's global plugin and workflow skills across detected (or selected) coding harnesses.

| Flag | Purpose |
| --- | --- |
| `--kit-root <dir>` | Optional explicit Maldrek repository root. |
| `--home <dir>` | Override user home directory. |
| `--harnesses <id>` | Target specific harness IDs (repeatable/space-separated). |
| `--all` | Install across all 19 canonical harnesses instead of auto-detected ones. |
| `--mode <mode>` | Install mode (`auto` default: copy from embedded assets or symlink on macOS/Linux with `--kit-root`). |
| `--with-global-rules` | Upsert managed workflow blocks into global harness rules files. |
| `--no-hooks` | Skip installing user-level harness lifecycle hooks. |
| `--uninstall` | Remove Maldrek's global plugin, workflow skills, and managed global rule blocks. |
| `--dry-run`, `--json` | Preview actions or emit JSON. |

### `maldrek init [repo]`

Onboard a repository to Project Mode by creating `.maldrek.toml`, syncing managed harness shims, and installing hooks.

| Flag | Purpose |
| --- | --- |
| `--detect` | Read-only inspection recommending init flags without writing. |
| `--profile <p>` | `light`, `standard`, or `strict`. |
| `--harnesses <id>` | Harness IDs or `all`. |
| `--test-roots <dir>` | One or more test root directories (default auto-detected). |
| `--no-hooks` | Skip installing native Git hooks and repo-level harness hooks. |
| `--home <dir>` | Override user home directory (with `--detect`). |
| `--dry-run`, `--json` | Preview actions or emit JSON. |

### `maldrek config [repo]`

Show effective resolved configuration, operating mode, timezone, overrides, sync drift, and key-by-key provenance (`default`, `user`, `shared`, `local`). Supports `--home` and `--json`.

### `maldrek user-config`

Manage `~/.config/maldrek/config.toml`:

- `maldrek user-config init` — Create user config with `--profile`, `--orchestration-mode`, `--require-specialist-skills` / `--no-require-specialist-skills`, `--delivery-mode`, `--push-policy`, `--recommended-specialist-catalog`, `--timezone`, `--clock-format`, `--min-free-disk-gb`, `--tailor-missing`, `--model-routing`, `--coordinator-model-routing`, `--architect-handoff`, `--state-mode`, `--exclude-path`, `--force`, `--home`, `--json`.
- `maldrek user-config path` — Print resolved path and existence (`--home`, `--json`).
- `maldrek user-config show` — Display validated settings and warnings (`--home`, `--json`).
- `maldrek user-config backfill` — Surgically add missing defaults and migrate legacy catalog URLs (`--dry-run`, `--home`, `--json`).
- `maldrek user-config set-tier` — Set or remove `[maldrek.specialists.tier_map.<harness>]` entries (`--harness`, `--tier` or `--domain`, repeatable `--model` or `--remove`, `--dry-run`, `--home`, `--json`).

```bash
maldrek user-config set-tier --harness claude --tier standard --model claude-sonnet-4-6
```

### `maldrek sync [repo]`

Regenerate managed `<!-- maldrek:start -->` / `<!-- maldrek:end -->` instruction blocks across enabled harnesses.

| Flag | Purpose |
| --- | --- |
| `--check` | Report drift without writing and exit non-zero if out of sync. |
| `--backfill-config` | Add missing default keys to `.maldrek.toml` cleanly. |
| `--backfill-harnesses` | Migrate a legacy default `harnesses` list in `.maldrek.toml` to `"all"` while preserving custom subsets. |
| `--strict-canonical` | Promote secondary harness rule duplication or oversized unmanaged prose from WARN to FAIL. |
| `--dry-run`, `--json` | Preview changes or emit JSON. |

### `maldrek scaffold-ci [repo]`

Generate or verify `.github/workflows/maldrek-*.yml` CI workflows matching `.maldrek.toml`.

| Flag | Purpose |
| --- | --- |
| `--with-check-bar` | Include automated `maldrek check-bar` step (`fetch-depth: 0`). |
| `--base-branch <ref>` | Override base branch trigger/guard (default: `git.default_branch`). |
| `--pin-version <tag>` | Pin downloaded binary to release tag (`vX.Y.Z` or `current`). |
| `--check` | Read-only check verifying committed workflows match config. |
| `--force`, `--json` | Overwrite differing workflow files or emit JSON. |

### `maldrek uninstall-repo [repo]`

Remove Maldrek managed rule blocks from a repository (`--remove-config` also deletes `.maldrek.toml`; supports `--dry-run` and `--json`). To remove native Git hooks, run `maldrek hooks uninstall`.

---

## Review Sweeps & Bar Checks

### `maldrek sweep-prep [repo]`

Run pre-sweep checks, partition diffs into context-scaled review lanes, detect required audit passes, run static pre-screens, and optionally acquire/release the external sweep freeze lock.

| Flag | Purpose |
| --- | --- |
| `--base <ref>` | Base git ref (default: `git.default_branch`). |
| `--baseline` | Partition tracked non-exempt files for a whole-repo baseline sweep. |
| `--pre-commit` | Bundle uncommitted changes for Round 2+ pre-commit fix verification. |
| `--simplify` | Run Tier 2 deterministic simplification & deduplication analysis. |
| `--scope <path>` | Target relative path(s) for simplification (requires `--simplify`; repeatable). |
| `--prev-sha <ref>` | Incremental diff from previous checkpoint commit (`<prev-sha>..HEAD`). |
| `--max-bytes <n>` | Override byte budget per baseline chunk or review lane. |
| `--context-tokens <n>` | Override context window token budget for lane partitioning. |
| `--freeze` / `--unfreeze` | Acquire or release the external sweep freeze lockfile. |
| `--allow-protected` | Downgrade `protected_files` / `blocked_new_globs` from FAIL to WARN after owner approval. |
| `--allow-dirty` | Downgrade dirty working tree from FAIL to WARN for previews. |
| `--ack-non-convergence` | Acknowledge repeated same-file rounds after owner design check-in. |
| `--grep <pattern>` | Bundle fixed-string repo-wide `git grep` results (repeatable). |
| `--no-auto-refs`, `--no-skills`, `--no-prescreens`, `--skip-checks` | Skip corresponding bundle stages. |
| `--run-tests`, `--test-cmd <cmd>`, `--test-timeout <sec>` | Opt-in test execution captured into the handoff bundle. |
| `--force-security-audit`, `--force-performance-audit`, `--force-verifier-audit`, `--force-release-audit` | Force audit passes regardless of `auto` trigger detection. |
| `--out <path>` | Write rendered Markdown review handoff bundle to disk. |

### `maldrek sweep-stamp [repo]`

Stamp a completed review, audit, triage, or fix-verify pass onto the external sweep receipt tied to the current commit SHA and diff scope. Requires `--pass <pass>` (plus key flags `--agent-id`, `--loaded-skill`, `--model-tier`, `--effort`, `--findings`, `--severity-tally`, `--pre-commit`, `--siblings-checked`, `--architect-required`, `--base`, `--repo`, `--home`, `--json`).

### `maldrek sweep-verify [repo]`

Verify that the current commit SHA has a valid, fresh, clean sweep receipt (used before pushing/delivering and by native `pre-push` hooks).

### `maldrek check-bar [repo]`

Run deterministic Bar checks (`protected_files`, `blocked_new_globs`, `no_test_figures_in_docs`, doc-reader check, `specialist_generated_at`, `secret_scan`, and static pre-screens).

### `maldrek check-tests [repo]`

Verify 1:1 `docs.tests` inventory parity across all 27 canonical languages and detect doc-reading tests. Supports `--test-roots`, `--ignore-globs`, `--scaffold`, `--write`, and `--json`.

---

## Findings & Nits

### `maldrek findings`

Deterministically maintain `docs.findings` with configured `docs.timezone` and `docs.clock_format` timestamps:

- `maldrek findings record [repo]` — Record/update a row (`--id`, `--status`, `--summary`, `--triage`, `--bar`, `--real-case` or `--guard-invariant`, `--branch`, `--branch-status`, `--step`, `--dry-run`, `--home`, `--json`).
- `maldrek findings drop [repo]` — Mark a finding `Dropped` with mandatory reason without deleting rows (`--id`, `--reason`, `--summary`, `--branch`, `--dry-run`, `--home`, `--json`).
- `maldrek findings complete [repo]` — Stamp branch completion (`--summary`, `--merge-commit`, `--clear-active` / `--keep-active`, `--force`, `--branch`, `--dry-run`, `--home`, `--json`).
- `maldrek findings archive [repo]` — Archive completed history or per-branch file (`--delete`, `--keep-recent`, `--branch`, `--dry-run`, `--home`, `--json`).
- `maldrek findings list [repo]` — Filter and summarize active entries (`--status all|open|closed|dropped|followup`, `--branch`, `--home`, `--json`).

### `maldrek nits`

Maintain categorized out-of-bar nits under `<nits_dir>/<category>.md`:

- `maldrek nits add [repo]` — Append a GFM-escaped, timestamped nit (`--category`, `--location`, `--note`, `--status`, `--issue`, `--branch`, `--no-new-nits`, `--allow-duplicate`, `--nits-dir`, `--dry-run`, `--home`, `--json`).
- `maldrek nits resolve <id> [repo]` — Mark a nit `Resolved` or `Closed` (`--category`, `--status`, `--issue`, `--note`, `--nits-dir`, `--dry-run`, `--home`, `--json`).
- `maldrek nits lint [repo]` — Check structural integrity, duplicates, and `exempt_review_files` hygiene (`--strict`, `--nits-dir`, `--home`, `--json`).
- `maldrek nits archive [repo]` — Move resolved/closed rows into `<nits_dir>/archive/<category>.md` (`--category`, `--nits-dir`, `--dry-run`, `--home`, `--json`).
- `maldrek nits list [repo]` — List and summarize nits (`--status all|open|resolved`, `--category`, `--include-archive`, `--unlinked`, `--nits-dir`, `--home`, `--json`).

---

## Specs & Workflow State

### `maldrek spec`

Store external zero-footprint per-branch Architect Specs (validated 6-section contracts):

- `maldrek spec save [repo]` — Validate and save a spec version (`--file <path>` required (no stdin), plus `--branch`, `--reason`, `--model-tier`, `--effort`, `--agent-id`, `--dry-run`, `--home`, `--json`).
- `maldrek spec validate [repo]` — Validate spec structure and provenance.
- `maldrek spec show [repo]` — Display the saved spec for the active branch.
- `maldrek spec clear [repo]` — Remove the saved spec for the active branch.

### `maldrek workflow`

Track deterministic per-branch workflow phases (`S0`–`S10`, `S7A`, `S7B`, `S8B`) externally:

- `maldrek workflow init [repo]` — Initialize branch workflow state (`--mode <detailed|discovery>` required, plus `--plan`, `--plan-file`, repeatable `--task`, `--branch`, `--base`, `--dry-run`, `--home`, `--json`).
- `maldrek workflow plan [repo]` — Attach a plan via `--plan` or `--plan-file` (`--mode <detailed|discovery>` required unless `--base <ref>` is provided, plus `--base`, `--branch`, `--dry-run`, `--home`, `--json`).
- `maldrek workflow confirm [repo]` — Confirm the branch plan before write phases (`--owner-approved` required, plus `--note`, `--branch`, `--home`, `--json`).
- `maldrek workflow status [repo]` — Show current phase, tasks, and drift (`--branch`, `--base`, `--reconcile`).
- `maldrek workflow advance [repo]` — Transition to `--to <phase>` (`--event`, `--reason`, `--architect-required`, `--no-clean`, `--base`, `--branch`).
- `maldrek workflow task add [repo]` — Register a task (`--id`, `--slot pre_loop|in_loop|post_loop`, `--title`, `--domain`, `--branch`).
- `maldrek workflow task record [repo]` — Record task result (`--id`, `--status running|clean|failed`, `--findings`, `--severity-tally`, `--agent-id`, `--loaded-skill`, `--note`, `--base`, `--branch`).
- `maldrek workflow task remove [repo]` — Remove a task (`--id`, `--reason`, `--branch`).
- `maldrek workflow reset [repo]` — Reset branch workflow state (`--reason`, `--branch`).

---

## Specialists & Skills

### `maldrek skills`

Discover, match, tailor, validate, and manage specialist `SKILL.md` bindings:

- `maldrek skills list` — Discover installed global specialist skills (`--harness`, `--include-managed`, `--json`).
- `maldrek skills blueprints` — List all 38 canonical specialist blueprints with live 5-state status and 7 `/swarm` presets.
- `maldrek skills match [query...]` — Match skills or route crews via `--from-diff`, `--base`, `--prev-sha`, `--round`, `--same-spot-conflict`, `--kept-security-findings`, `--domain`, `--preset`, `--harness`, `--limit`, `--cache-dir`, `--repo`, `--json`.
- `maldrek skills tailor-brief` — Generate a deterministic Specialist Author brief with exact YAML frontmatter and repo context (`--domain <slug>` required, plus `--storage`, `--base`, `--file`, `--task`, `--out`, `--repo`, `--home`, `--json`).
- `maldrek skills validate` — Run Gates A–E validation against a tailored `SKILL.md` (`<path>` or `--all-repo` / `--all-cache` required, plus `--domain`, `--strict-fingerprint`, `--repo`, `--no-repo`, `--cache-dir`, `--home`, `--json`).
- `maldrek skills promote <domain|path>` — Promote a validated tailored specialist to global harness directories by default (`--to global`) or Project Mode repo storage with `--to repo` (plus `--storage`, `--harness`, `--force`, `--dry-run`, `--repo`, `--home`, `--json`).
- `maldrek skills sync-metadata` — Refresh frontmatter fingerprint metadata (`maldrek_version`, `rules_hash`, `stack_manifest_hash`) without altering `generated_at`.
- `maldrek skills cache list` — Inspect external tailored-specialist cache entries.
- `maldrek skills cache prune` — Remove expired or invalid cache entries.
- `maldrek skills cache clear` — Clear external tailored-specialist cache entries.

---

## Hooks & Hygiene

### `maldrek hooks`

Manage native Git hooks, runtime tool guards, compaction ledgers, and harness hooks:

- `maldrek hooks install [repo]` — Install `pre-commit`, `pre-push`, and `commit-msg` hooks (`--hooks`, `--force`, `--repo`, `--home`, `--json`).
- `maldrek hooks uninstall [repo]` — Uninstall Maldrek-managed Git hooks (`--hooks`, `--repo`, `--home`, `--json`).
- `maldrek hooks status [repo]` — Report installed Git hook status (`--repo`, `--home`, `--json`).
- `maldrek hooks run <pre-commit|pre-push|commit-msg> [hook-args...]` — Execute a native Git hook (`--repo`, `--base`, `--home`, `--json`).
- `maldrek hooks guard [repo]` — Static `LangBash` AST tool guard (`--event`, `--format`, `--repo`, `--home`, `--json`).
- `maldrek hooks compact-reminder [repo]` — Emit post-compaction re-read and ledger reminder.
- `maldrek hooks persist-task [repo]` — Persist coordinator compaction ledger snapshot externally.
- `maldrek hooks check-compaction [repo]` — Detect compaction and check active ledger state.
- `maldrek hooks harness list` — List all 19 canonical harnesses and their lifecycle hook capabilities.
- `maldrek hooks harness install [repo]` — Install declarative harness lifecycle hooks.
- `maldrek hooks harness check [repo]` — Verify harness lifecycle hooks match Maldrek's expected config.
- `maldrek hooks allow-once [repo]` — Grant a single-use or branch-scoped override (`--reason <text>` required, `--action` default `all`, optional `--ttl` default `10m` max `60m`, `--repo`, `--home`, `--json`; e.g., `protected-file`, `architect-spec`, `model-inherit`; `--action workflow-override` is always owner-terminal-only).

### `maldrek doctor [repo]`

Run full health diagnostics across binary version, config layers, sync drift, harnesses, skills, hooks, disk space, and cached update check (`--kit-root`, `--cache-dir`, `--min-free-disk-gb`, `--allow-missing-specialists`, `--home`, `--json`).

### `maldrek clean [repo]`

Prune stale external state, expired cache entries, and orphaned temp artifacts (`--repo`, `--cache-dir`, `--base`, `--state`, `--cache`, `--temps`, repeatable `--temp-path`, `--dry-run`, `--home`, `--json`).
