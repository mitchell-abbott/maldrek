---
title: Configuration Reference
description: Complete schema, 4-layer precedence, profile presets, and local override allowlist for .maldrek.toml, .maldrek.local.toml, and user config.toml.
---

Maldrek uses three TOML configuration files plus built-in profile presets — zero hidden fourth config tier. All settings live under `[maldrek]` and `[maldrek.<section>]`.

## Precedence & Operating Modes

```mermaid
flowchart LR
  P["1. Profile preset\n(light / standard / strict)"] --> U["2. User config\n~/.config/maldrek/config.toml"]
  U --> S["3. Shared repo config\n.maldrek.toml"]
  S --> L["4. Local override\n.maldrek.local.toml (gitignored)"]
```

| Layer | File | Scope | Notes |
| --- | --- | --- | --- |
| **Profile preset** | Built-in (`ProfileDefaults`) | Default bundle | Sets baseline enforcement and audit defaults for `light`, `standard`, or `strict`. |
| **User config** | `~/.config/maldrek/config.toml` | Machine-wide | Sets Global Mode defaults and the 64 user-level keys. In Project Mode, only allowlisted personal keys fill unset values. |
| **Shared repo** | `.maldrek.toml` | Committed | Owns the 33 repo-locked keys plus shared team defaults. Rejects personal-only `specialists.tier_map` and `hygiene.allow_agent_allow_once`. |
| **Local override** | `.maldrek.local.toml` | Gitignored | Overrides only the exact 53-key personal/workflow/model allowlist without changing team config. |

**Operating modes** are detected automatically:
- **Project Mode**: A `.maldrek.toml` exists in the repo root (or an ancestor directory).
- **Global Mode**: No `.maldrek.toml` exists — zero repository footprint; never creates repo config or ledger files.
- **Excluded Mode**: The directory matches `projectless.exclude_paths` in user config — Maldrek stays silent.

Inspect effective values and provenance at any time with `maldrek config` (or `maldrek config --json`).

## Starter `.maldrek.toml`

```toml
[maldrek]
schema_version = 1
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

Profiles are preset bundles — every profile-governed key can be overridden explicitly where allowed.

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

`standard` defaults to passing warnings only — zero hard halts and zero prompts.

---

## Schema Reference (All 88 Keys)

### `[maldrek]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `schema_version` | integer `>= 1` | `1` | Config schema version; newer versions warn and ignore unknown keys. |
| `profile` | `"light"` \| `"standard"` \| `"strict"` | `"standard"` | Base preset bundle for workflow, audit, and enforcement defaults. |
| `orchestration_mode` | `"auto"` \| `"subagents"` \| `"single-agent"` | Profile | Delegation mode; `auto` uses subagents when available. |
| `require_specialist_skills` | boolean | Profile | Require matched specialist `SKILL.md` bindings for delegated subagents. |
| `harnesses` | `"all"` \| string[] | `"all"` | Enabled harness IDs (see [Harnesses](../harnesses/)). |
| `antigravity_file` | `"AGENTS.md"` \| `"GEMINI.md"` | `"AGENTS.md"` | Repo rule file managed for Antigravity. |
| `junie_legacy_guidelines` | boolean | `false` | Also sync legacy `.junie/guidelines.md`. |
| `copilot_apply_to` | string | `"**"` | `applyTo:` glob in `.github/instructions/maldrek.instructions.md`. |
| `skills_mode` | `"global"` | `"global"` | Global specialist discovery only; third-party skills are never copied into repos. |
| `recommended_specialist_catalog` | string | `""` | Optional catalog URL suggested by `maldrek doctor` (`""` disables). |

### `[maldrek.git]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `default_branch` | string | `"main"` | Base branch used for diffs, sweeps, and branch protection. |
| `delivery_mode` | `"pull-request"` \| `"direct-merge"` | Profile | Delivery method after a clean sweep. |
| `merge_strategy` | `"no-ff"` \| `"squash"` \| `"ff-only"` | `"no-ff"` | Merge strategy for direct merges and delivery guidance. |
| `push_policy` | `"on-delivery"` \| `"every-commit"` | `"on-delivery"` | Push once at delivery or after every checkpoint/fix commit. |
| `blocked_staged_globs` | string[] | `.env`, `.env.*`, `!.env.example`, `.maldrek.local.toml`, `*.db`, `*.sqlite`, `*.sqlite3`, `*.pem`, `*.key` | Globs blocked from staging/commits (supports `!` negations). |

### `[maldrek.hygiene]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `min_free_disk_gb` | float `>= 0` | `5.0` | Minimum free disk space checked before sweeps (`0` disables). |
| `disk_check_path` | string | `""` | Optional path checked for free space (`""` uses repo root). |
| `max_followups_before_checkin` | integer `>= 0` | Profile | Open follow-ups allowed before an owner check-in (`0` disables). |
| `allow_overnight_loops` | boolean | `false` | Permit extended autonomous fix loops without pausing. |
| `allow_agent_allow_once` | boolean | Profile | Personal/local-only (rejected in shared `.maldrek.toml`). Allows agents to run `hooks allow-once` for non-owner-only actions. |
| `auto_clean_on_delivery` | boolean | `true` | Automatically prune stale state when advancing workflow to `S10`. |
| `receipt_ttl_days` | integer `>= 0` | `14` | Retention window for old sweep receipts (`0` keeps indefinitely). |
| `update_check` | boolean | `true` | Enable cached update check notices in `doctor` and hooks. |
| `update_check_ttl_hours` | integer `>= 0` | `24` | Cache duration for update check results. |
| `config_anti_tamper` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Repo-locked guard protecting config/hook integrity commands. |

### `[maldrek.bar]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `real_cases_only` | boolean | `false` | Require `--real-case` (or `--guard-invariant`) provenance for non-exempt findings. |
| `no_test_figures_in_docs` | boolean | Profile | Flag concrete test counts, timings, or percentages in Markdown files. |
| `require_tests_doc_parity` | boolean | Profile | Enforce 1:1 `docs.tests` inventory parity via `maldrek check-tests`. |
| `security_audit` | boolean | `true` | Legacy toggle for security audits (`false` disables when mode is `"auto"`). |
| `security_audit_mode` | `"auto"` \| `"always"` \| `"off"` | `"auto"` | Controls when the independent security audit pass runs. |
| `security_audit_paths` | string[] | `[]` | Extra repo-relative globs that trigger security audits. |
| `performance_audit` | boolean | `true` | Legacy toggle for performance audits (`false` disables when mode is `"auto"`). |
| `performance_audit_mode` | `"auto"` \| `"always"` \| `"off"` | `"auto"` | Controls when the independent performance audit pass runs. |
| `performance_audit_paths` | string[] | `[]` | Extra repo-relative globs that trigger performance audits. |
| `verifier_audit_mode` | `"auto"` \| `"always"` \| `"off"` | Profile | Controls when the runtime `verifier` pass runs. |
| `verifier_audit_paths` | string[] | `[]` | Extra repo-relative globs that trigger verifier audits. |
| `release_audit_mode` | `"auto"` \| `"always"` \| `"off"` | Profile | Controls when the `release-manager` pass runs. |
| `release_audit_paths` | string[] | `[]` | Extra repo-relative globs that trigger release audits. |
| `protected_files` | string[] | `["docs/intent.md"]` | Repo-relative files requiring explicit approval to edit (empty in Global Mode). |
| `protected_files_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs `protected_files` and `blocked_new_globs` uniformly. |
| `exempt_review_files` | string[] | `["docs/findings.md", "docs/nits"]` | Sweep-exempt ledger/nit paths (cannot exempt config files). |
| `blocked_new_globs` | string[] | `[]` | Relative globs blocking newly created matching files. |

### `[maldrek.docs]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `intent` | relative path | `"docs/intent.md"` | Owner-confirmed product intent document. |
| `how_it_works` | relative path | `"docs/how-it-works.md"` | Technical architecture and internals document. |
| `tests` | relative path | `"docs/tests.md"` | 1:1 test inventory checked by `maldrek check-tests`. |
| `findings` | relative path | `"docs/findings.md"` | Branch findings ledger (`""` disables). |
| `nits_dir` | relative path | `"docs/nits"` | Categorized out-of-bar nits directory (`""` disables). |
| `timezone` | `"local"` \| IANA name | `"local"` | Timestamp timezone for ledgers and nits. |
| `clock_format` | `"12h"` \| `"24h"` | `"12h"` | Clock format for ledger and nit timestamps. |

### `[maldrek.tests]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `roots` | string[] | `["tests"]` | Directories scanned for test files (add `"."` for co-located tests). |
| `check_doc_readers` | boolean | `true` | Flag tests that read Markdown docs to assert behavior. |
| `ignore_globs` | string[] | `[]` | Relative globs excluded from test scanning. |
| `command` | string[] | `[]` | Explicit argv slice executed by `maldrek sweep-prep --run-tests`. |

### `[maldrek.workflow]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `state_machine` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs `S0`–`S10` phase transitions and gates. |
| `plan_confirmation` | `"always"` \| `"auto"` \| `"off"` | Profile | Requires plan confirmation before write phases. |
| `sweep_gate` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs sweep completion receipt verification before push/PR. |
| `independent_triage` | boolean | Profile | Require distinct triage pass on reviewer findings. |
| `fix_verify_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs Round 2+ pre-commit fix-verification triage. |
| `siblings_checked_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs `--siblings-checked` requirement on Round 2+ fix verification. |
| `findings_hygiene_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs findings ledger hygiene gates on completion. |
| `non_convergence_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Warns/blocks after repeated consecutive same-file review rounds. |
| `lead_delegation_mode` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Governs Hard Ban #1 (Lead never edits or mutates git when subagents are active). |
| `triage_architect_trigger` | `"auto"` \| `"off"` | Profile | Escalates structural triage findings to an `architect` spec revision. |
| `multi_lane_partition` | boolean | Profile | Partitions large diffs into disjoint context-window-scaled review lanes. |
| `context_window_tokens` | integer `>= 0` | `0` | Context budget for multi-lane partitioning (`0` = auto default). |

### `[maldrek.specialists]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `tailor_missing` | `"auto"` \| `"prompt"` \| `"off"` | `"auto"` | Action when no repo/installed/cache skill matches a domain. |
| `storage` | `"cache"` \| `"repo"` | `"cache"` | Tailored skill storage (`repo` requires Project Mode; Global Mode always uses `cache`). |
| `repo_dir` | relative path | `".maldrek/specialists"` | Repo-stored specialist directory in Project Mode. |
| `min_match_score` | float `>= 0` | `5.0` | Minimum installed global skill match score before falling back to cache/tailor. |
| `ttl_days` | integer `>= 0` | `30` | External cache freshness TTL in days (`0` disables expiry). |
| `installed_stale_days` | integer `>= 0` | `90` | Age warning threshold for installed global skills. |
| `model_routing` | `"recommended"` \| `"inherit"` | `"recommended"` | Route workers to recommended tier/effort or inherit parent model. |
| `coordinator_model_routing` | `"advisory"` \| `"auto"` \| `"off"` | `"advisory"` | Coordinator self-routing recommendation mode. |
| `tier_map` | table | `{}` | Personal/local-only (rejected in shared `.maldrek.toml`). Per-harness model failover lists by tier or domain; edit with `maldrek user-config set-tier`. |
| `architect_handoff` | `"auto"` \| `"always"` \| `"off"` | Profile | Controls Architect-First Spec Handoff (`maldrek spec`). |
| `require_explicit_model` | `"always"` \| `"with_tier_map"` \| `"off"` | Profile | Require explicit model selection when spawning specialists. |
| `model_floor_enforcement` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Enforce domain minimum model/effort floors (`off` when `model_routing = "inherit"`). |
| `architect_provenance` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Verify `architect` spawn provenance for saved specs. |
| `coordinator_ack_pause` | `"always"` \| `"escalated"` \| `"off"` | Profile | Pause-and-verify behavior when coordinator model differs from recommendation. |
| `subagent_authority_enforcement` | `"enforce"` \| `"advisory"` \| `"off"` | Profile | Enforce write-authority boundaries on delegated specialist spawns. |

### `[maldrek.simplify]`

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `auto_sweep` | boolean | Profile | Run automatic lossless simplification discovery during `maldrek-sweep`. |
| `dedup_prescreen` | boolean | Profile | Run deterministic duplication pre-screen during `sweep-prep` and `check-bar`. |
| `min_lines` | integer `3..200` | `8` | Minimum line threshold for production clone detection. |
| `test_min_lines` | integer `3..200` | `15` | Minimum line threshold for test clone detection. |
| `min_tokens` | integer `10..2000` | `50` | Minimum normalized token threshold for clone detection. |
| `ignore_globs` | string[] | `[]` | Relative globs excluded from simplification analysis. |

### `[maldrek.projectless]`

User-level only (in `~/.config/maldrek/config.toml`).

| Key | Type / Values | Default | Description |
| --- | --- | --- | --- |
| `state_mode` | `"chat"` \| `"external"` | `"chat"` | Keep Global Mode findings/nits in chat or external state dir. |
| `exclude_paths` | string[] | `[]` | Absolute or `~/` directories where Maldrek stays silent. |

---

## Local Repo Overrides (Allowlist)

Gitignored `.maldrek.local.toml` (and Project Mode user-config fallbacks) may override **only** these exact **53 keys**. The remaining **33 project keys** (including `hygiene.config_anti_tamper`, `bar.protected_files`, `bar.blocked_new_globs`, `git.default_branch`, and `[maldrek.tests]`) stay locked to shared `.maldrek.toml`.

| Table | Allowlisted Keys |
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

User config accepts **64 leaf keys** (the 53 keys above plus `schema_version`, `profile`, `git.delivery_mode`, `git.blocked_staged_globs`, `hygiene.config_anti_tamper`, `bar.security_audit_paths`, `bar.performance_audit_paths`, `bar.verifier_audit_paths`, `bar.release_audit_paths`, `projectless.state_mode`, and `projectless.exclude_paths`). Manage it cleanly via `maldrek user-config {init, path, show, backfill, set-tier}` — see [CLI Reference](../cli/).
