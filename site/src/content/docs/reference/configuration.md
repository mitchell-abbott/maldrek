---
title: Configuration Reference
description: Full TOML settings reference for .maldrek.toml, .maldrek.local.toml, and user config.toml—covering layers, profile presets, and local overrides.
---

Maldrek uses TOML configuration files plus built-in profile presets — no hidden extra config layer. All settings live under `[maldrek]` and `[maldrek.<section>]`.

> **Tip:** Want to assemble a minimal config interactively? Use the [Config Builder](../config-builder/) to generate and copy a `.maldrek.toml`, `.maldrek.local.toml`, or user `config.toml`.

> **Key Terms**
> - **Review sweep** — Maldrek's pre-merge review pass (code review plus triggered security, performance, verification, or release checks) run on your branch before you push or open a PR.
> - **Review receipt** — A record stored outside your repo confirming that every required review pass cleared on the current commit.
> - **Triage** — A separate pass that verifies raw review findings against your project's intent doc and Quality Bar, separating must-fix bugs from non-blocking polish (`nits`).
> - **Hook guards** — Fast checks run by Git hooks and supported AI coding tools that catch accidental rule violations before edits, commits, or pushes go through.
> - **Coordinator** — Your main AI assistant session when subagents are active, responsible for planning, delegating tasks to specialist skills, and orchestrating reviews.

## Config Layers & Modes

Settings resolve from top to bottom — **later layers override earlier ones**:

```mermaid
flowchart TD
    P["1. Profile Preset (light / standard / strict)"] --> U["2. User Config (~/.config/maldrek/config.toml)"]
    U --> S["3. Shared Repo Config (.maldrek.toml)"]
    S --> L["4. Local Override (.maldrek.local.toml, gitignored)"]
```

| Layer | File | Scope | Notes |
| --- | --- | --- | --- |
| **Profile preset** | Built-in | Default bundle | Sets baseline enforcement and audit defaults for `light`, `standard`, or `strict`. |
| **User config** | `~/.config/maldrek/config.toml` | Machine-wide | Sets Global Mode defaults and personal keys (`%APPDATA%\maldrek\config.toml` on Windows; run `maldrek user-config path` to locate). In Project Mode, only overridable local keys fill unset values. |
| **Shared repo** | `.maldrek.toml` | Committed | Owns team-wide keys that local overrides cannot weaken, plus shared team defaults. Rejects personal-only `specialists.tier_map` and `hygiene.allow_agent_allow_once`. |
| **Local override** | `.maldrek.local.toml` | Gitignored | Overrides only overridable local personal, workflow, and model keys without changing team config. |

**Operating modes** are detected automatically:
- **Project Mode**: A `.maldrek.toml` exists in the repo root (or an ancestor directory).
- **Global Mode**: No `.maldrek.toml` exists — zero files added to your repository, and no tracking files like `docs/findings.md` or `docs/nits/` created inside it.
- **Excluded Mode**: The directory matches `projectless.exclude_paths` in user config — Maldrek stays silent.

Inspect your active settings and where each value comes from at any time with `maldrek config` (or `maldrek config --json`).

## Starter `.maldrek.toml`

Prefer a visual editor? Customize options and copy or download your file directly in the [Config Builder](../config-builder/).

```toml
[maldrek]
profile = "standard"
orchestration_mode = "auto"
harnesses = "all"

[maldrek.git]
default_branch = "main"
delivery_mode = "pull-request"
merge_strategy = "no-ff"
push_policy = "on-delivery"

[maldrek.docs]
timezone = "local"
clock_format = "12h"

[maldrek.tests]
roots = ["tests"]
check_doc_readers = true
```

## Profile Presets

Profiles are preset bundles — any setting you set explicitly overrides the preset:
- **`light`** — Minimal guardrails, direct merges, and fast single-pass feedback for quick prototypes and solo experiments.
- **`standard`** *(default)* — Pull requests, pre-merge review sweeps, and passing warnings only (zero hard halts or surprise prompts).
- **`strict`** — Enforces workflow gates, delegating tasks to specialist skills, branch-scoped protected-file approvals, and test-doc parity.

**Mode legend:** `"off"` disables the check · `"advisory"` prints a warning without stopping you · `"enforce"` blocks the action until resolved or approved.

| Setting | `light` | `standard` | `strict` |
| --- | --- | --- | --- |
| `orchestration_mode` | `"auto"` | `"auto"` | `"subagents"` |
| `require_specialist_skills` | `false` | `false` | `true` |
| `git.delivery_mode` | `"direct-merge"` | `"pull-request"` | `"pull-request"` |
| `bar.require_tests_doc_parity` | `false` | `false` | `true` |
| `bar.no_test_figures_in_docs` | `false` | `true` | `true` |
| `bar.verifier_audit_mode` | `"off"` | `"auto"` | `"auto"` |
| `bar.release_audit_mode` | `"off"` | `"auto"` | `"auto"` |
| `bar.protected_files_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `hygiene.max_followups_before_checkin` | `0` | `0` | `2` |
| `hygiene.allow_agent_allow_once` | `true` | `true` | `false` |
| `hygiene.config_anti_tamper` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.state_machine` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.plan_confirmation` | `"off"` | `"off"` | `"always"` |
| `workflow.sweep_gate` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.independent_triage` | `false` | `true` | `true` |
| `workflow.fix_verify_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.siblings_checked_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.findings_hygiene_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.non_convergence_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.lead_delegation_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.triage_architect_trigger` | `"off"` | `"auto"` | `"auto"` |
| `workflow.multi_lane_partition` | `false` | `true` | `true` |
| `specialists.architect_handoff` | `"off"` | `"auto"` | `"auto"` |
| `specialists.require_explicit_model` | `"off"` | `"off"` | `"always"` |
| `specialists.model_floor_enforcement` | `"off"` | `"advisory"` | `"enforce"` |
| `specialists.architect_provenance` | `"off"` | `"advisory"` | `"enforce"` |
| `specialists.coordinator_ack_pause` | `"off"` | `"off"` | `"escalated"` |
| `specialists.subagent_authority_enforcement` | `"off"` | `"advisory"` | `"enforce"` |
| `simplify.auto_sweep` | `false` | `true` | `true` |
| `simplify.dedup_prescreen` | `false` | `true` | `true` |

---

## All Settings

### `[maldrek]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `schema_version` | integer `>= 1` | `1` | Optional config format version (defaults to `1`). When higher than a CLI binary supports, older binaries warn and ignore unknown keys instead of erroring. |
| `profile` | `"light"` \| `"standard"` \| `"strict"` | `"standard"` | Starting preset (`light`, `standard`, or `strict`) that fills in default values for workflow, review, specialist, and safety settings; any key you set explicitly overrides it. |
| `orchestration_mode` | `"auto"` \| `"subagents"` \| `"single-agent"` | Profile | Tells Maldrek and your AI assistant whether to delegate to subagents (`subagents`), run everything in one session (`single-agent`), or choose automatically (`auto`). Hooks and review receipts skip multi-agent checks in `single-agent` mode. |
| `require_specialist_skills` | boolean | Profile | When `true` (outside `single-agent` mode), hook guards block launching subagents unless they load a matching specialist skill, and review receipts require skill names. Turn off to allow generic subagents. |
| `harnesses` | `"all"` \| string[] | `"all"` | AI coding tools enabled for this repo (for example `["claude", "cursor"]` or `"all"` — see [AI Coding Tools (Harnesses)](../ai-coding-tools/)). `maldrek init`, `sync`, `doctor`, and skill matching use this list to decide which instruction files to manage and which tool skill folders to scan. |
| `antigravity_file` | `"AGENTS.md"` \| `"GEMINI.md"` | `"AGENTS.md"` | Repo rules file (`AGENTS.md` or `GEMINI.md`) that Antigravity reads and `maldrek init`/`sync` manages. |
| `junie_legacy_guidelines` | boolean | `false` | When `true`, `maldrek init`/`sync` also manages JetBrains Junie's older `.junie/guidelines.md` file alongside `AGENTS.md`. Leave `false` unless your team still relies on it. |
| `copilot_apply_to` | string | `"**"` | File glob written into the `applyTo:` header of `.github/instructions/maldrek.instructions.md`. Narrow it if you only want Copilot to apply Maldrek instructions to specific paths. |
| `skills_mode` | `"global"` | `"global"` | Keeps bundled workflow skills installed in your home/user config folder instead of copying third-party skills into the repo (`"global"` is the only accepted value). |
| `recommended_specialist_catalog` | string | `""` | Optional catalog URL printed as a suggestion by `maldrek doctor`, `skills match`, and `sweep-prep` when no matching specialist skill is found. It is informational only and does not install anything. |

### `[maldrek.git]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `default_branch` | string | `"main"` | Main branch name (for example `main`). Used as the diff base for reviews, checks, and CI templates, and blocks direct commits or pushes to that branch. |
| `delivery_mode` | `"pull-request"` \| `"direct-merge"` | Profile | How finished branches land (`pull-request` or `direct-merge`). Hook guards block direct merges when set to `pull-request`, and workflow skills follow the selected flow at delivery. |
| `merge_strategy` | `"no-ff"` \| `"squash"` \| `"ff-only"` | `"no-ff"` | Preferred merge style (`no-ff` keeps a merge commit, `squash` combines commits into one, `ff-only` merges without a merge commit). Validated on load and followed at delivery; hooks do not rewrite merge commands. |
| `push_policy` | `"on-delivery"` \| `"every-commit"` | `"on-delivery"` | Push once at delivery after a clean review sweep (`on-delivery`) or after each work or fix commit (`every-commit`). Pre-push sweep and findings checks defer to delivery under `every-commit`. |
| `blocked_staged_globs` | string[] | `.env`, `.env.*`, `!.env.example`, `.maldrek.local.toml`, `*.db`, `*.sqlite`, `*.sqlite3`, `*.pem`, `*.key` | File globs that `doctor`, `sweep-prep`, and Git hooks block from being staged or committed (supports `!` exceptions like `!.env.example`). Prevents accidental commits of secrets, databases, or local overrides. |

### `[maldrek.hygiene]`

Controls disk checks, cleanup, update notices, and safeguards that keep long agent sessions from drifting or editing your config unapproved.

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `min_free_disk_gb` | float `>= 0` | `5.0` | Minimum free disk space in gigabytes before `maldrek doctor` and pre-review checks warn or fail (`0` disables). |
| `disk_check_path` | string | `""` | Directory inspected when checking free disk space (empty checks the repository's drive). |
| `max_followups_before_checkin` | integer `>= 0` | Profile | Maximum open follow-up items (deferred tasks logged during reviews) allowed before `maldrek findings list` flags them and your AI assistant pauses to check in with you (`0` disables). |
| `allow_overnight_loops` | boolean | `false` | Tells your AI assistant whether it may keep running unattended multi-round review-and-fix loops. When `false`, it stops at a clean checkpoint and asks you first. |
| `allow_agent_allow_once` | boolean | Profile | Personal/local-only (rejected in shared `.maldrek.toml`). Controls whether an AI agent can run `maldrek hooks allow-once` itself to issue a single-use bypass for a blocked hook guardrail; workflow-override approvals (`--action workflow-override`) always require your own terminal. |
| `auto_clean_on_delivery` | boolean | `true` | When `true`, finishing delivery automatically removes temporary branch state and finished review artifacts (unless `--no-clean` is passed). |
| `receipt_ttl_days` | integer `>= 0` | `14` | Days to keep old review receipts and temporary external state before `maldrek clean` removes them (`0` disables age-based cleanup). |
| `update_check` | boolean | `true` | Enables periodic checks for newer Maldrek CLI releases in `doctor` and hooks. Turn off in offline or air-gapped environments. |
| `update_check_ttl_hours` | integer `>= 0` | `24` | Hours to cache the latest update-check result before checking again (`0` disables automatic update checks). |
| `config_anti_tamper` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Team-wide hook guard that prevents **AI agents** from editing `.maldrek.toml`, `.maldrek.local.toml`, or user config or running config/hook-reset commands (`enforce` blocks them, `advisory` warns, `off` disables the check). Your own terminal and editor stay unrestricted. |

### `[maldrek.bar]`

Defines what counts as a merge-blocking issue during review sweeps, which optional review passes run, and which files stay protected or excluded from reviews.

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `real_cases_only` | boolean | `false` | For data-heavy or external-API repos (finance, tax, ETL, scrapers): requires new entries in `docs.tests` (or new test files) and active non-safety findings in `maldrek findings record` / `check-bar` to cite a real-world dated source (`--real-case "<entity> <YYYY-MM-DD> <source>"`), and tells reviewers to drop hypothetical edge cases. Leave `false` for typical apps, CLIs, and libraries; core safety guards and intent references are exempt. |
| `no_test_figures_in_docs` | boolean | Profile | Scans changed Markdown docs (skipping exempt files, `CHANGELOG.md`, and code blocks) and flags hardcoded test counts, timings, or coverage percentages so docs don't go stale every time tests change. |
| `require_tests_doc_parity` | boolean | Profile | Makes `check-tests`, `check-bar`, `doctor`, and Git hooks verify that every test file matches an entry in `docs.tests`. |
| `security_audit` | boolean | `true` | Deprecated backward-compatibility toggle for the security review pass. Prefer `security_audit_mode` in new configs: `security_audit = false` turns `"auto"` off and causes a config error if paired with `security_audit_mode = "always"` in the same file (remove this key when switching to `"always"`). |
| `security_audit_mode` | `"auto"` \| `"always"` \| `"off"` | `"auto"` | When the independent security review pass runs: `always` (also required on review receipts), `auto` (when security-sensitive files change), or `off`. |
| `security_audit_paths` | string[] | `[]` | Extra repo-relative file globs that trigger a security review pass when `security_audit_mode = "auto"` (for example auth, billing, or migration folders). |
| `performance_audit` | boolean | `true` | Deprecated backward-compatibility toggle for the performance review pass and static performance checks. Prefer `performance_audit_mode` in new configs: `performance_audit = false` turns `"auto"` off and causes a config error if paired with `performance_audit_mode = "always"` in the same file (remove this key when switching to `"always"`). |
| `performance_audit_mode` | `"auto"` \| `"always"` \| `"off"` | `"auto"` | When the independent performance review pass runs: `always` (also required on review receipts), `auto` (when hot-path files change or static checks flag issues), or `off`. |
| `performance_audit_paths` | string[] | `[]` | Extra repo-relative file globs that trigger a performance review pass when `performance_audit_mode = "auto"` (for example query builders, parsers, or workers). |
| `verifier_audit_mode` | `"auto"` \| `"always"` \| `"off"` | Profile | When the runtime verification pass runs (running real commands/smoke checks against your changes): `always`, `auto` (for CLI/UI/interactive changes), or `off`. |
| `verifier_audit_paths` | string[] | `[]` | Extra repo-relative file globs that trigger the runtime verification pass when `verifier_audit_mode = "auto"`. |
| `release_audit_mode` | `"auto"` \| `"always"` \| `"off"` | Profile | When the release-readiness pass runs (checking changelogs, packaging, and release gates): `always`, `auto` (when release or packaging files change), or `off`. |
| `release_audit_paths` | string[] | `[]` | Extra repo-relative file globs that trigger the release-readiness pass when `release_audit_mode = "auto"`. |
| `protected_files` | string[] | `["docs/intent.md"]` | Repo-relative paths (default `["docs/intent.md"]`) that agents and commits cannot modify without explicit approval when `protected_files_mode = "enforce"` (approve on a branch with `maldrek hooks allow-once --action protected-file`). Empty in Global Mode. |
| `protected_files_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | What happens when editing `protected_files` or creating files matching `blocked_new_globs`: `enforce` blocks until you approve on that branch, `advisory` warns, and `off` disables the check. |
| `exempt_review_files` | string[] | `["docs/findings.md", "docs/nits"]` | Files and directories (default `["docs/findings.md", "docs/nits"]`) excluded from review diffs, post-review change detection, and test-count doc checks so bookkeeping updates never trigger another review sweep (cannot exempt config files). |
| `blocked_new_globs` | string[] | `[]` | Relative globs that prevent agents from creating brand-new matching files in Project Mode (subject to `protected_files_mode`), useful for blocking stray configs or unwanted top-level folders. |

### `[maldrek.docs]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `intent` | file or directory | `"docs/intent.md"` | Markdown file or directory for your project's product decisions (for example `docs/intent.md` or `docs/decisions`). Created by `maldrek init --scaffold-docs`, checked by `check-bar` for unconfirmed placeholders, and read when generating repo-tailored specialist skills. |
| `how_it_works` | file or directory | `"docs/how-it-works.md"` | Markdown file or directory for your architecture docs (for example `docs/how-it-works.md` or `docs/architecture`). Created by `maldrek init --scaffold-docs` and checked by `check-bar` when verifying docs stay in sync with intent changes. |
| `tests` | file or directory | `"docs/tests.md"` | Markdown file or directory used as your test index doc (for example `docs/tests.md` or `docs/tests`). `check-tests`, `check-bar`, `doctor`, and Git hooks keep test files in sync with this test index doc, catch hardcoded test counts/timings, and verify dated real-world citations when `real_cases_only` is enabled. |
| `findings` | file or directory | `"docs/findings.md"` | Markdown file or directory for per-branch findings logs (for example `docs/findings.md` or `docs/findings`). Written by `maldrek findings`; leave empty (`""`) to disable repo findings files. |
| `nits_dir` | directory | `"docs/nits"` | Directory where non-blocking polish items are saved by category (default `docs/nits`). Managed by `maldrek nits`; leave empty (`""`) to disable. |
| `timezone` | `"local"` \| IANA name | `"local"` | Time zone (`"local"` follows your machine's clock, or pass an IANA zone like `"America/Chicago"`) used for timestamps written by `maldrek findings` and `maldrek nits`. |
| `clock_format` | `"12h"` \| `"24h"` | `"12h"` | Clock style (`"12h"` or `"24h"`) used for timestamps written by `maldrek findings` and `maldrek nits`. |

### `[maldrek.tests]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `roots` | string[] | `["tests"]` | Directories containing your test files (default `["tests"]`; add `"."` for co-located tests). Scanned by `check-tests`, `check-bar`, `doctor`, `sweep-prep`, and Git hooks. |
| `check_doc_readers` | boolean | `true` | Scans test files under `tests.roots` and fails `check-tests`, `check-bar`, `doctor`, and Git hooks if a test reads repo Markdown docs to assert prose instead of testing real behavior. |
| `ignore_globs` | string[] | `[]` | Relative globs excluded from test scanning and doc-reading test checks under `tests.roots` (useful for fixtures, snapshots, or vendored test files). |
| `command` | string[] | `[]` | Optional test command as an argument list (for example `["go", "test", "./..."]`, not a shell string) executed directly by `maldrek sweep-prep --run-tests` and recorded when generating repo-tailored specialist skills. Leave empty to run tests separately. |

### `[maldrek.workflow]`

Controls how strictly Maldrek tracks branch steps, plan approvals, follow-up fix checks, and large-diff splitting.

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `state_machine` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Tracks each branch step by step from planning through coding, review, and delivery in an external state file. `enforce` blocks out-of-order edits, commits, or pushes; `advisory` warns; `off` disables step tracking. |
| `plan_confirmation` | `"always"` \| `"auto"` \| `"off"` | Profile | When `state_machine` is active, controls whether you must approve the branch plan (`maldrek workflow confirm --owner-approved`) before code edits or commits begin: `always` always pauses until confirmed, `auto` asks on larger or structural plans, and `off` skips the approval pause. |
| `sweep_gate` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Checks before pushing (under `push_policy = "on-delivery"`) that your current commit has a clean, up-to-date review receipt. `enforce` blocks unreviewed pushes, `advisory` warns, and `off` skips the check. |
| `independent_triage` | boolean | Profile | When `true` (outside `single-agent` mode), requires a separate triager to evaluate raw review findings before a review receipt can be marked clean, preventing reviewers from grading their own reports. |
| `fix_verify_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | On follow-up fix rounds (Round 2+ or after a failed review), requires a pre-commit check confirming staged fixes address the reported issues. `enforce` blocks commits until recorded, `advisory` warns, and `off` skips it. |
| `siblings_checked_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Prevents half-fixes during follow-up bug-fix rounds by requiring the AI to check similar code sites for the same bug and record the count with `--siblings-checked <N>` (plus `--sibling-scope-note` when `0`). `enforce` rejects fix-verification records (`maldrek sweep-stamp` / pre-commit verification) missing those flags, `advisory` warns, and `off` skips it. |
| `findings_hygiene_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Checks your findings log (`docs.findings`) before reviews and pushes (under `on-delivery`) for open follow-ups past your check-in limit, dropped items missing a reason, or missing real-case notes when `real_cases_only` is on. `enforce` blocks, `advisory` warns, `off` skips. |
| `non_convergence_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Watches your findings log for repeated review rounds hitting the same files without settling down. `enforce` pauses `sweep-prep` until acknowledged so you can simplify or change approach, `advisory` warns, and `off` hides it. |
| `lead_delegation_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | When specialist subagents are active, stops the coordinator from directly editing repo files (gitignored local files stay allowed) or running mutating git/PR commands so work goes through matched specialist skills. `enforce` blocks, `advisory` warns, and `off` lets the coordinator edit freely. |
| `triage_architect_trigger` | `"auto"` \| `"off"` | Profile | When `auto` (and `architect_handoff` is not `off`), flags a branch to bring the `architect` role back in for a revised design spec if edits or triage findings cross structural boundaries. `off` disables automatic re-planning flags. |
| `multi_lane_partition` | boolean | Profile | When `true`, `sweep-prep` splits large diffs into smaller subsystem review lanes so each reviewer only inspects the files it owns instead of one oversized diff. |
| `context_window_tokens` | integer `>= 0` | `0` | Token budget `sweep-prep` uses to decide when a diff is large enough to split into multiple review lanes (`0` defaults to `200000`; overridden by `MALDREK_CONTEXT_TOKENS`). Lower values split sooner. |

### `[maldrek.specialists]`

Controls how Maldrek matches or builds repo-tailored specialist skills, where they are stored, and how models and reasoning effort are chosen — see [Model & Effort Routing](../../guides/model-and-effort-routing/) for a walkthrough.

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `tailor_missing` | `"auto"` \| `"prompt"` \| `"off"` | `"auto"` | What happens when no existing specialist skill matches a task: `auto` generates a repo-tailored specialist skill right away, `prompt` asks you first, and `off` skips generating new specialist skills (pausing if `require_specialist_skills` is on). |
| `storage` | `"cache"` \| `"repo"` | `"cache"` | Where newly generated specialist skills are saved: `cache` keeps them outside your repo in your user cache folder (no repo files added), while `repo` saves them inside your repository so your team can commit and share them (Global Mode always uses `cache`). |
| `repo_dir` | relative path | `".maldrek/specialists"` | Repo-relative folder where shared team specialist skills are stored when `storage = "repo"` (default `.maldrek/specialists`). |
| `min_match_score` | float `>= 0` | `5.0` | Minimum relevance score an installed global specialist skill must hit to be reused instead of generating a repo-tailored one. Matching awards points for overlapping languages, frameworks, and keywords — raise it (for example `7.0`–`10.0`) to prefer fresh repo-tailored specialist skills, or lower it (for example `2.0`–`3.0`) to reuse global ones more often. |
| `ttl_days` | integer `>= 0` | `30` | Days a cached repo-tailored specialist skill stays fresh before Maldrek treats it as stale and suggests refreshing it (`0` disables expiration). |
| `installed_stale_days` | integer `>= 0` | `90` | Makes `maldrek doctor` warn when a globally installed specialist skill is older than this many days (`0` disables the warning). |
| `model_routing` | `"recommended"` \| `"inherit"` | `"recommended"` | `recommended` suggests and checks model tiers (lightweight through frontier) and reasoning effort floors for each specialist role using your `tier_map` (see [Model & Effort Routing](../../guides/model-and-effort-routing/)); `inherit` uses your active session model and disables explicit-model and floor checks. |
| `coordinator_model_routing` | `"advisory"` \| `"auto"` \| `"off"` | `"advisory"` | Whether the coordinator recommends a model tier for itself as work moves between routine and high-stakes phases: `advisory` prints a note, `auto` switches where supported (or pauses on escalation), and `off` disables it. |
| `tier_map` | table | `{}` | Personal/local-only (rejected in shared `.maldrek.toml`). Maps tiers (`lightweight`, `standard`, `flagship`, `frontier`) and optional per-domain overrides to exact model names in your tool; edit with `maldrek user-config set-tier`. |
| `architect_handoff` | `"auto"` \| `"always"` \| `"off"` | Profile | Whether multi-file or structural changes start with a design spec saved via `maldrek spec` before coders edit code: `auto` triggers on multi-file/boundary work, `always` requires a spec on every code/config change, and `off` skips it. |
| `require_explicit_model` | `"always"` \| `"with_tier_map"` \| `"off"` | Profile | Whether launching a subagent or recording a completed review pass (`maldrek sweep-stamp`) must name a model explicitly instead of inheriting (ignored in `single-agent` mode or when `model_routing = "inherit"`): `always`, `with_tier_map` (only when you configured a `tier_map`), or `off`. |
| `model_floor_enforcement` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Checks that a subagent's chosen model and reasoning effort meet the minimum tier for its role when `model_routing = "recommended"`: `enforce` blocks launches below the floor, `advisory` warns, and `off` skips it. |
| `architect_provenance` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Checks that a branch design spec is actually saved (and written by an architect session) before coding subagents launch on work covered by `architect_handoff`: `enforce` blocks launching coding subagents until a spec is saved or approved once, `advisory` warns, and `off` skips it. |
| `coordinator_ack_pause` | `"always"` \| `"escalated"` \| `"off"` | Profile | Controls when the coordinator pauses to ask you if its active model differs from the suggested tier: `always` pauses on start and escalation, `escalated` pauses only on higher-stakes escalations (such as security-sensitive work or repeated fix rounds), and `off` prints a 1-line note without pausing. |
| `subagent_authority_enforcement` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Checks that each subagent's role matches its assigned specialist skill (for example blocking read-only helpers from taking write roles or blocking docs/git skills from editing code): `enforce` blocks mismatches, `advisory` warns, and `off` skips it. |

### `[maldrek.simplify]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `auto_sweep` | boolean | Profile | When `true`, every review sweep automatically scans changed files for duplicated code and behavior-preserving cleanup opportunities. Set `false` to run simplification only when you pass `maldrek sweep-prep --simplify`. |
| `dedup_prescreen` | boolean | Profile | When `true`, runs a fast static duplicate-code scan over your diff during `check-bar` and `sweep-prep` to flag repeated blocks early. |
| `min_lines` | integer `3..200` | `8` | Minimum number of lines a repeated code block in production files must have before it gets flagged as a duplicate (`3`–`200`, default `8`). Lower catches smaller repeats; higher reduces noise. |
| `test_min_lines` | integer `3..200` | `15` | Minimum number of lines a repeated block in test files must have before it gets flagged (`3`–`200`, default `15`), usually higher than `min_lines` because tests repeat setup code. |
| `min_tokens` | integer `10..2000` | `50` | Minimum number of source-code tokens (identifiers, keywords, operators — not LLM tokens) a repeated block must contain before it gets reported (`10`–`2000`, default `50`), filtering out short boilerplate lines. |
| `ignore_globs` | string[] | `[]` | Relative globs (such as generated files or fixtures) excluded from duplicate-code and simplification scans. |

### `[maldrek.projectless]`

Applies only in Global Mode (repositories without a `.maldrek.toml`) and is configured in `~/.config/maldrek/config.toml`.

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `state_mode` | `"chat"` \| `"external"` | `"chat"` | Where findings and nits live in repos without `.maldrek.toml`: `chat` keeps them in conversation with zero files written, while `external` saves them in Maldrek's external state folder and includes them in `pre-push` checks. |
| `exclude_paths` | string[] | `[]` | Directories (absolute or `~/...`) where Maldrek turns itself off completely so hooks, checks, and reminders stay silent. |

---

## Local Repo Overrides

Gitignored `.maldrek.local.toml` (and Project Mode user-config fallbacks) may override **only** these personal, workflow, and model preferences so each developer can adjust comfort settings locally without weakening shared team rules. Team-wide keys (such as `hygiene.config_anti_tamper`, `bar.protected_files`, `bar.blocked_new_globs`, `git.default_branch`, and `[maldrek.tests]`) stay in shared `.maldrek.toml`.

| Table | Overridable Keys |
| --- | --- |
| `[maldrek]` | `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog` |
| `[maldrek.git]` | `git.push_policy` |
| `[maldrek.docs]` | `docs.timezone`, `docs.clock_format` |
| `[maldrek.hygiene]` | `hygiene.min_free_disk_gb`, `hygiene.disk_check_path`, `hygiene.max_followups_before_checkin`, `hygiene.allow_overnight_loops`, `hygiene.allow_agent_allow_once`, `hygiene.auto_clean_on_delivery`, `hygiene.receipt_ttl_days`, `hygiene.update_check`, `hygiene.update_check_ttl_hours` |
| `[maldrek.workflow]` | `workflow.state_machine`, `workflow.plan_confirmation`, `workflow.sweep_gate`, `workflow.independent_triage`, `workflow.fix_verify_mode`, `workflow.siblings_checked_mode`, `workflow.findings_hygiene_mode`, `workflow.non_convergence_mode`, `workflow.lead_delegation_mode`, `workflow.triage_architect_trigger`, `workflow.multi_lane_partition`, `workflow.context_window_tokens` |
| `[maldrek.specialists]` | `specialists.tailor_missing`, `specialists.min_match_score`, `specialists.ttl_days`, `specialists.installed_stale_days`, `specialists.model_routing`, `specialists.coordinator_model_routing`, `specialists.tier_map`, `specialists.architect_handoff`, `specialists.require_explicit_model`, `specialists.model_floor_enforcement`, `specialists.architect_provenance`, `specialists.coordinator_ack_pause`, `specialists.subagent_authority_enforcement` |
| `[maldrek.simplify]` | `simplify.auto_sweep`, `simplify.dedup_prescreen`, `simplify.min_lines`, `simplify.test_min_lines`, `simplify.min_tokens`, `simplify.ignore_globs` |
| `[maldrek.bar]` | `bar.security_audit`, `bar.security_audit_mode`, `bar.performance_audit`, `bar.performance_audit_mode`, `bar.verifier_audit_mode`, `bar.release_audit_mode`, `bar.protected_files_mode` |

## User Config (`~/.config/maldrek/config.toml`)

Your machine-wide user config (`%APPDATA%\maldrek\config.toml` on Windows; run `maldrek user-config path` to locate) accepts the keys allowed in local overrides above plus personal defaults for repos without `.maldrek.toml`: `schema_version`, `profile`, `git.delivery_mode`, `git.blocked_staged_globs`, `hygiene.config_anti_tamper`, `bar.security_audit_paths`, `bar.performance_audit_paths`, `bar.verifier_audit_paths`, `bar.release_audit_paths`, `projectless.state_mode`, and `projectless.exclude_paths`. Manage it cleanly via `maldrek user-config {init, path, show, backfill, set-tier}` — see [CLI Reference](../cli/).
