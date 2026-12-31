# Configuration & CLI Reference

Complete reference for `maldrek` configuration files (`.maldrek.toml`, `.maldrek.local.toml`, and user-level `config.toml`), 4-layer precedence across Project, Global, and Excluded modes, opt-in gates, and all CLI subcommands (including built-in Cobra shell completions).

For a quick introduction and install guide, see [README.md](../README.md). For implementation internals, see [docs/how-it-works.md](how-it-works.md).

## Contents

- [1. Configuration Architecture & 4-Layer Precedence](#1-configuration-architecture--4-layer-precedence)
- [2. Shared Repo Config (`.maldrek.toml`)](#2-shared-repo-config-maldrektoml)
- [3. Local Repo Overrides (`.maldrek.local.toml`)](#3-local-repo-overrides-maldreklocaltoml)
- [4. User-Level Config & Automatic Global Mode](#4-user-level-config--automatic-global-mode)
- [5. Opt-In Gates Deep Dive](#5-opt-in-gates-deep-dive)
- [6. Complete CLI Reference](#6-complete-cli-reference)

---

## 1. Configuration Architecture & 4-Layer Precedence

`maldrek` resolves effective configuration through a deterministic 4-layer precedence chain (`profile -> user -> shared -> local`), inspecting each key's origin (`"default"`, `"profile"`, `"user"`, `"shared"`, or `"local"`) via `maldrek config`:

```text
Layer 1: Profile & Schema Defaults        (config.ProfileDefaults[profile] + schema defaults)
    │
    ▼
Layer 2: User-Level Config                (~/.config/maldrek/config.toml)
    │    • Project Mode: fills ONLY omitted keys from the 53-key personal/workflow/model allowlist
    │    • Global Mode:  applies all 64 user-level keys (profile, git, hygiene, bar audit controls, docs, workflow, specialists incl. architect_handoff & tier_map, simplify, projectless)
    ▼
Layer 3: Shared Repo Config               (.maldrek.toml — committed, Project Mode only)
    │    • Team/CI source of truth; wins over Layer 1 and Layer 2 for 51 shared-permitted allowlisted keys (53 local allowlist minus 2 personal/local-only keys) and 33 repo-locked keys (rejects personal/local-only specialists.tier_map and hygiene.allow_agent_allow_once)
    ▼
Layer 4: Local Repo Override              (.maldrek.local.toml — gitignored, 53-key allowlist)
         • Highest precedence for personal/workflow/model preferences; never overrides the 33 repo-locked keys
```

### Operating Mode Matrix

| Mode (`maldrek config`) | When It Activates | Active Layers | Repo Footprint | `external_state_dir` | `maldrek doctor` Behavior |
| --- | --- | --- | --- | --- | --- |
| **`project`** | `.maldrek.toml` exists in the repo root (always wins, even if the repo sits under `projectless.exclude_paths`) | Layer 1 -> Layer 2 (**53** keys) -> Layer 3 -> Layer 4 (**53** keys) | Committed `.maldrek.toml` + managed harness shims | `null` | Runs all 16 base diagnostics (including `repo_sync`, `canonical_rules`, `git_hygiene`, `tests_parity` when enabled, `nits_hygiene` when `docs.nits_dir` is enabled, `findings_hygiene`, and advisory `state_disk_usage` & `git_worktrees`, plus conditional `workflow`, `schema_version`, `config_backfill`, `non_convergence`, `update_available`, and `scaffold_ci_drift`) |
| **`global`** | Existing directory with no `.maldrek.toml` and not matched by `projectless.exclude_paths` | Layer 1 -> Layer 2 (full **64** keys + inferred git default branch) -> Layer 4 (**53** keys, if present) | **Zero** — never creates kit files in the repo | Computed when `state_mode = "external"`, else `null` | Skips `repo_sync`, `canonical_rules`, `tests_parity`, & `nits_hygiene`; checks `findings_hygiene` in `external` mode, reports advisory `state_disk_usage`, `git_worktrees`, & conditional `update_available`, and passes `git_hygiene` on non-git scratch folders |
| **`excluded`** | No `.maldrek.toml` and resolved path matches `projectless.exclude_paths` | Layer 1 -> Layer 2 -> Layer 4 (workflow automation silenced) | **Zero** | `null` | Skips `disk_space`, `specialists`, `repo_sync`, `canonical_rules`, `git_hygiene`, `tests_parity`, `nits_hygiene`, `findings_hygiene`, `state_disk_usage`, & `git_worktrees` |

> **Inspect effective values anytime:** Run `maldrek config` (or `maldrek config --json`) from anywhere inside a repo to see the active `mode`, `git_repo`, `inferred_default_branch`, `resolved_timezone`, `user_overrides`, `local_overrides`, `sync_drift` (`--json`), `warnings`, effective values, and per-key provenance.

---

## 2. Shared Repo Config (`.maldrek.toml`)

`.maldrek.toml` is the committed source of truth for team and CI workflow policy. All settings live under `[maldrek]` and its eight sub-tables (`git`, `hygiene`, `bar`, `docs`, `tests`, `workflow`, `specialists`, `simplify`).

### Workflow Profiles, Minimal vs. `--full` Generation, & Usage Trade-offs

`config.ProfileDefaults[profile]` governs **32 profile defaults** (8 core keys plus `hygiene.allow_agent_allow_once`, `hygiene.config_anti_tamper`, `bar.protected_files_mode`, `bar.verifier_audit_mode`, `bar.release_audit_mode`, `specialists.architect_handoff`, `simplify.auto_sweep`, `simplify.dedup_prescreen`, 11 profile-varying `[maldrek.workflow]` keys including `workflow.lead_delegation_mode`, and all 5 `[maldrek.specialists]` enforcement keys). By default, `maldrek init` writes a **minimal** `.maldrek.toml` (`config.DumpConfig(cfg, false)`) that always emits `bar.{security,performance,verifier,release}_audit_{mode,paths}`, `specialists.architect_handoff`, and `[maldrek.simplify]` explicitly with the profile's `verifier_audit_mode`, `release_audit_mode`, `architect_handoff`, `auto_sweep`, and `dedup_prescreen` defaults, while omitting the **26** minimal-dump profile-governed keys matching `config.ProfileDefaults[profile]` (`8` core + `hygiene.config_anti_tamper` + `bar.protected_files_mode` + `11` workflow + `5` specialists; `workflow.context_window_tokens = 0` also omitted when `0`) plus default `git.push_policy` (`"on-delivery"`), `bar.security_audit` (`true`), `bar.performance_audit` (`true`), empty `bar.blocked_new_globs`, `specialists.model_routing` (`"recommended"`), and `specialists.coordinator_model_routing` (`"advisory"`). Because `DumpConfig(cfg, false)` omits these keys when matching `ProfileDefaults[profile]` and `DefaultUserConfigInitOptions()` leaves their pointers `nil`, existing repos and `~/.config/maldrek/config.toml` **inherit the zero-halt `standard` defaults automatically on upgrade** with zero manual edits and zero false `doctor` `config_backfill` warnings. If `specialists.architect_handoff`, `simplify.auto_sweep`, `simplify.dedup_prescreen`, `bar.verifier_audit_mode`, or `bar.release_audit_mode` is omitted from a manually edited `.maldrek.toml`, it still inherits from `profile` with provenance `"profile"`:

| Setting | `light` | `standard` (default — zero-halt) | `strict` |
| --- | --- | --- | --- |
| `orchestration_mode` | `"auto"` | `"auto"` | `"subagents"` |
| `require_specialist_skills` | `false` | `false` | `true` |
| `git.delivery_mode` | `"direct-merge"` | `"pull-request"` | `"pull-request"` |
| `git.push_policy` | `"on-delivery"` | `"on-delivery"` | `"on-delivery"` |
| `bar.require_tests_doc_parity` | `false` | `false` | `true` |
| `bar.no_test_figures_in_docs` | `false` | `true` | `true` |
| `bar.real_cases_only` | `false` | `false` | `false` |
| `bar.protected_files_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `bar.verifier_audit_mode` | `"off"` | `"auto"` | `"auto"` |
| `bar.release_audit_mode` | `"off"` | `"auto"` | `"auto"` |
| `hygiene.max_followups_before_checkin` | `0` | `0` | `2` |
| `hygiene.allow_overnight_loops` | `false` | `false` | `false` |
| `hygiene.allow_agent_allow_once` | `true` | `true` | `false` |
| `hygiene.config_anti_tamper` | `"off"` | `"advisory"` | `"enforce"` |
| `specialists.architect_handoff` | `"off"` | `"auto"` | `"auto"` |
| `specialists.require_explicit_model` | `"off"` | `"off"` | `"always"` |
| `specialists.model_floor_enforcement` | `"off"` | `"advisory"` | `"enforce"` |
| `specialists.architect_provenance` | `"off"` | `"advisory"` | `"enforce"` |
| `specialists.coordinator_ack_pause` | `"off"` | `"off"` | `"escalated"` |
| `specialists.subagent_authority_enforcement` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.state_machine` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.plan_confirmation` | `"off"` | `"off"` | `"always"` |
| `workflow.sweep_gate` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.independent_triage` | `false` | `true` | `true` |
| `workflow.fix_verify_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.siblings_checked_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.findings_hygiene_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.non_convergence_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.lead_delegation_mode` | `"off"` | `"advisory"` | `"enforce"` |
| `workflow.triage_architect_trigger` | `"off"` | `"auto"` *(WARN-only)* | `"auto"` |
| `workflow.multi_lane_partition` | `false` | `true` | `true` |
| `workflow.context_window_tokens` | `0` | `0` | `0` |
| `simplify.auto_sweep` | `false` | `true` | `true` |
| `simplify.dedup_prescreen` | `false` | `true` | `true` |
| **Relative usage & latency** | Lowest (single-pass) | Moderate (frozen sweep) | Highest (subagents + strict parity) |

Because omitted profile-governed keys inherit dynamically, changing `profile = "standard"` to `profile = "strict"` (or `"light"`) automatically switches all omitted profile defaults on the next command. Any key you write explicitly in `.maldrek.toml` stays pinned even if you switch `profile` later. `git.push_policy` defaults to `"on-delivery"` across all three profiles (omitted in minimal output unless set to `"every-commit"` or `--full`), and `specialists.model_routing` (`"recommended"`) / `specialists.coordinator_model_routing` (`"advisory"`) likewise omit in minimal output when at default so shared configs never shadow personal user preferences. Pass `--full` to `maldrek init` if you prefer to materialize all 26 omitted profile keys plus `git.push_policy`, `bar.security_audit`, `bar.performance_audit`, `bar.blocked_new_globs`, `specialists.model_routing`, and `specialists.coordinator_model_routing` explicitly up front (personal/local `specialists.tier_map` is never emitted in shared `.maldrek.toml`).

> **Usage & runtime trade-offs:** `standard` and `strict` profiles trade higher token usage and wall-clock latency (typically ~2–5× a one-shot edit on non-trivial PRs due to fresh subagent contexts and multi-round frozen review sweeps) for catching real bugs before merge. To reduce usage and turnaround time, choose `profile = "light"` for prototypes or tight token budgets, or set `orchestration_mode = "single-agent"` (personally in gitignored `.maldrek.local.toml` or `~/.config/maldrek/config.toml`) to stay in a single context window via phased hat-switching. On-demand opt-in **Baseline Sweeps** (runnable after onboarding or anytime on owner request) consume more tokens and time than diff-scoped PR sweeps, and can be chunked by subsystem or tuned via `orchestration_mode = "single-agent"`.

### When Do I Need to Run `maldrek sync`?

Synced managed blocks (`<!-- maldrek:start --> ... <!-- maldrek:end -->`) point generically to `.maldrek.toml` keys instead of baking concrete values into Markdown files. The sole exception is GitHub Copilot's YAML `applyTo:` frontmatter in `.github/instructions/maldrek.instructions.md`, which Copilot reads natively from frontmatter.

| Change You Made | Run `maldrek sync`? | Why |
| --- | --- | --- |
| Changed `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, or `copilot_apply_to` | **Yes** | Adds/updates managed harness files or syncs Copilot's `applyTo:` frontmatter. |
| Upgraded `maldrek` to a newer version | **Yes** | Refreshes managed block wording if the template changed. |
| Changed `profile`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog`, `git.*`, `hygiene.*`, `bar.*`, `docs.*`, `tests.*`, `workflow.*`, `specialists.*`, or `simplify.*` | **No** | Managed blocks reference these keys generically; changes take effect immediately. |
| Edited `.maldrek.local.toml` or `~/.config/maldrek/config.toml` | **No** | `sync` reads shared `.maldrek.toml` only (ignoring local and user config layers). |

In Project Mode, `maldrek config` also runs a read-only, non-blocking drift check—reporting any drifted or missing managed instruction files in `sync_drift` (`--json`) and emitting an actionable `maldrek sync` warning in `warnings` (always exiting `0`, skipped in Global/Excluded modes). `maldrek-orchestrate` and `maldrek-sweep` likewise check `maldrek sync --check` during Project Mode pre-flight so stale shims are caught before delivery.

> **Legacy `v2` (`stewardkit`) Compatibility & Migration:**
> - **Environment variables:** Every `MALDREK_*` variable lookup prefers a non-empty `MALDREK_*` value and falls back to the corresponding legacy `STEWARDKIT_*` variable (`config.LookupEnv` / `config.GetEnv`).
> - **User-level self-healing (`maldrek install-global`):** Migrates user config (`~/.config/stewardkit/config.toml` → `~/.config/maldrek/config.toml`, updating `blocked_staged_globs` and stripping `ratchet_no_growth_globs`), external state, user-level hooks, all 15 global-rule harness targets (preserving Roo/Kiro opt-in), Antigravity plugin dirs/symlinks and `hooks.json` deduplication (even when `--no-hooks` is passed), legacy `steward-*` bundled skills, and stale `<cacheBase>/stewardkit/tailored` caches without clobbering existing user files.
> - **Tracked repo migration (`maldrek sync`):** Running `maldrek sync` (also checked read-only by `maldrek sync --check` and `maldrek doctor`'s `legacy_migration` check) migrates `.stewardkit.toml` → `.maldrek.toml` (and rewrites legacy headers/removed `ratchet_no_growth_globs` in-place including inline `bar = { ... }` tables), migrates `.stewardkit.local.toml` → `.maldrek.local.toml` header-only (preserving personal overrides and surfacing coexistence drift/warnings), moves `.stewardkit/specialists/<domain>/SKILL.md` → `.maldrek/specialists/<domain>/SKILL.md` and automatically runs `skills.SyncRepoSpecialistsMetadata` (preserving `generated_at` and Markdown bodies byte-for-byte, surfacing Gate D body drift as a non-fatal warning), migrates scaffolded `.github/workflows/stewardkit-ci.yml` → `.github/workflows/maldrek-ci.yml`, updates `.pre-commit-config.yaml` via `go.yaml.in/yaml/v4` `yaml.Node` AST rewriting, upgrades all 13 repo-level harness hook targets and untracked `.git/hooks/*` shims (honoring `core.hooksPath` in `--check`, `--dry-run`, and live modes), cleans legacy `.stewardkit.local.toml` entries from `.gitignore` (replacing in-place with `.maldrek.local.toml` or removing duplicates when `.stewardkit.local.toml` is absent on disk; keeping `.stewardkit.local.toml` when both local TOMLs coexist) and rewrites `# StewardKit` comments in `.gitattributes`, upgrades legacy renamed instruction/rule/hook artifacts (including v2 default Copilot `description:` and `.cursor/rules/maldrek.mdc` block refreshes), and swaps `<!-- stewardkit:start/end -->` markers to `<!-- maldrek:start/end -->`. Read-only `maldrek doctor` (`legacy_migration`) additionally surfaces surviving `stewardkit`/`.stewardkit`/`steward-*` references in Project Mode docs, active nits, findings, `README.md`, and unmanaged rule prose (skipping `CHANGELOG.md`, `archive/`, and the Maldrek kit source repo) for substantive manual audit—never blind find-and-replace. Legacy `.stewardkit.toml` configs and `.maldrek.local.toml` files with `[stewardkit]` headers continue loading until migrated.

### Complete Annotated `.maldrek.toml` Example

```toml
[maldrek]
schema_version = 1                     # Config schema version (>= 1)
profile = "standard"                   # "light" | "standard" | "strict"
# orchestration_mode = "auto"          # Omitted in minimal output when matching profile
# require_specialist_skills = false    # Omitted in minimal output when matching profile
harnesses = "all"                      # "all" or an explicit list, e.g. ["claude", "codex"]
antigravity_file = "AGENTS.md"         # "AGENTS.md" | "GEMINI.md"
junie_legacy_guidelines = false        # Set true to also manage .junie/guidelines.md
copilot_apply_to = "**"                # Synced into Copilot scoped instructions frontmatter
skills_mode = "global"                 # Always "global" (never copies skills into repos)
recommended_specialist_catalog = ""    # Optional catalog URL ("" disables; legacy URL cleared by --backfill-config)

[maldrek.git]
default_branch = "main"                # Protected default branch
# delivery_mode = "pull-request"       # Omitted in minimal output when matching profile
merge_strategy = "no-ff"               # "no-ff" | "squash" | "ff-only"
# push_policy = "on-delivery"          # "on-delivery" (default; push once at delivery) | "every-commit"
blocked_staged_globs = [
  ".env", ".env.*", "!.env.example", ".maldrek.local.toml",
  "*.db", "*.sqlite", "*.sqlite3", "*.pem", "*.key",
]                                      # Ordered gitignore-style rules (`!` allowlists; last match wins)

[maldrek.hygiene]
min_free_disk_gb = 5.0                 # Finite float >= 0 (0 disables disk check)
disk_check_path = ""                   # "" checks repo root; external paths honored directly
# max_followups_before_checkin = 0     # Omitted in minimal output when matching profile (0 in light/standard, 2 in strict)
# allow_overnight_loops = false        # Omitted in minimal output when matching profile
# config_anti_tamper = "advisory"      # Repo-locked: "off" in light, "advisory" in standard, "enforce" in strict
auto_clean_on_delivery = true          # Auto-run safe best-effort cleanup after S10 DELIVERED (opt-out: false or --no-clean)
receipt_ttl_days = 14                  # Retention days for unreferenced sweeps/*.json receipts (0 disables age expiry)
update_check = true                    # Non-blocking CLI update availability check (opt-out: false or MALDREK_NO_UPDATE_CHECK=1)
update_check_ttl_hours = 24            # Cache TTL in hours for GitHub Releases check (0 disables live checks)

[maldrek.bar]
# real_cases_only = false              # Omitted in minimal output when matching profile
# no_test_figures_in_docs = true       # Omitted in minimal output when matching profile
# require_tests_doc_parity = false     # Omitted in minimal output when matching profile
# security_audit = true                # Omitted in minimal output when true (serialized when false or --full)
security_audit_mode = "auto"           # "auto" | "always" | "off" (tri-state security audit policy)
security_audit_paths = []              # Contained repo-relative globs that always trigger security audit
# performance_audit = true             # Omitted in minimal output when true (serialized when false or --full)
performance_audit_mode = "auto"        # "auto" | "always" | "off" (tri-state performance audit policy)
performance_audit_paths = []           # Contained repo-relative globs that always trigger performance audit
verifier_audit_mode = "auto"           # Profile default: "off" in light, "auto" in standard/strict ("auto" | "always" | "off")
verifier_audit_paths = []              # Contained repo-relative globs that always trigger verifier pass
release_audit_mode = "auto"            # Profile default: "off" in light, "auto" in standard/strict ("auto" | "always" | "off")
release_audit_paths = []               # Contained repo-relative globs that always trigger release-manager pass
# protected_files_mode = "advisory"    # Local & User: "off" in light, "advisory" in standard, "enforce" in strict
protected_files = ["docs/intent.md"]   # Defaults dynamically to [docs.intent]
exempt_review_files = ["docs/findings.md", "docs/nits"]  # Defaults to non-empty findings + nits_dir
# blocked_new_globs = []                 # Shared-only globs blocking newly created files (ordered `!` negations)

[maldrek.docs]
intent = "docs/intent.md"              # Single .md file or relative directory
how_it_works = "docs/how-it-works.md"  # Single .md file or relative directory
tests = "docs/tests.md"                # Single .md file or relative directory (multi-file parity)
findings = "docs/findings.md"          # File, directory, or "" to opt out (PR-only teams)
nits_dir = "docs/nits"                 # Categorized nits dir, or "" to disable
timezone = "local"                     # "local" (TZ / /etc/localtime, fallback UTC) or IANA name
clock_format = "12h"                   # "12h" | "24h"

[maldrek.tests]
roots = ["tests"]                      # Non-empty relative paths ("." allowed for co-located tests)
check_doc_readers = true               # Flag tests across all 27 supported languages reading repo Markdown docs
ignore_globs = []                      # Globs excluded from discovery & doc-reader scans
# command = [".venv/bin/pytest", "-q"] # Opt-in argv array for `sweep-prep --run-tests` (default []; never auto-run)

[maldrek.workflow]
# state_machine = "advisory"           # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# plan_confirmation = "off"            # Profile default: "off" in light/standard, "always" in strict
# sweep_gate = "advisory"              # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# independent_triage = true            # Profile default: false in light, true in standard/strict
# fix_verify_mode = "advisory"         # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# siblings_checked_mode = "advisory"   # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# findings_hygiene_mode = "advisory"   # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# non_convergence_mode = "advisory"    # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# lead_delegation_mode = "advisory"    # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# triage_architect_trigger = "auto"    # Profile default: "off" in light, "auto" in standard/strict (WARN-only in standard)
# multi_lane_partition = true          # Profile default: false in light, true in standard/strict
# context_window_tokens = 0            # Integer >= 0 (0 = auto 200,000; omitted when 0)

[maldrek.specialists]
tailor_missing = "auto"                # "auto" | "prompt" | "off" (on-demand hand-tailored specialists default)
storage = "cache"                      # "cache" | "repo" (Global Mode always forces "cache")
repo_dir = ".maldrek/specialists"   # Relative subdirectory inside repo (cannot target .git)
min_match_score = 5.0                  # Finite float >= 0
ttl_days = 30                          # Integer >= 0
installed_stale_days = 90              # Integer >= 0
architect_handoff = "auto"             # "auto" | "always" | "off" (profile default: "off" in light, "auto" in standard/strict)
# require_explicit_model = "off"            # Profile default: "off" in light/standard, "always" in strict
# model_floor_enforcement = "advisory"      # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# architect_provenance = "advisory"         # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# coordinator_ack_pause = "off"             # Profile default: "off" in light/standard, "escalated" in strict ("always" opt-in)
# subagent_authority_enforcement = "advisory"  # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# model_routing = "recommended"        # "recommended" (default) | "inherit" (omitted by sync --backfill-config)
# coordinator_model_routing = "advisory"  # "advisory" (default) | "auto" | "off" (omitted by sync --backfill-config)
# NOTE: `tier_map` is strictly personal/local-only (user config.toml or .maldrek.local.toml; rejected in .maldrek.toml)

[maldrek.simplify]
auto_sweep = true                      # Profile default: false in light, true in standard/strict
dedup_prescreen = true                 # Profile default: false in light, true in standard/strict
min_lines = 8                          # Integer 3..200 (minimum non-test duplicate block lines)
test_min_lines = 15                    # Integer 3..200 (minimum test duplicate block lines)
min_tokens = 50                        # Integer 10..2000 (minimum duplicate block tokens)
ignore_globs = []                      # Contained repo-relative globs excluded from dedup pre-screen
```

---

### Complete Key-by-Key Reference (All 84 Shared Keys)

*(84 shared `.maldrek.toml` keys; `ConfigDict` exposes 86 project keys/JSON fields including personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once`, and 88 total schema keys including `[maldrek.projectless]`.)*

#### `[maldrek]` (10 keys)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `schema_version` | `int` | `1` (all profiles) | Integer `>= 1` (booleans rejected). Values `> 1` enable forward-compatibility mode: known keys load normally while unknown keys/tables are ignored with advisory warnings in `config` and `doctor`. | Locked to shared (also valid in user config) | `schema_version = 1` |
| `profile` | `str` | `"standard"` (valid: `"light"`, `"standard"`, `"strict"`) | Must be one of `light`, `standard`, `strict`. Governs the 32 profile defaults when those keys are omitted. | Locked to shared (sets Global Mode preset in user config) | `profile = "strict"` |
| `orchestration_mode` | `str` | `auto` / `auto` / `subagents` | Must be `"auto"`, `"subagents"`, or `"single-agent"`. | **Local & User** | `orchestration_mode = "auto"` |
| `require_specialist_skills` | `bool` | `false` / `false` / `true` | Boolean. Every delegated task binds a matched specialist `SKILL.md` resolved via the 4-tier precedence (validated repo-stored, strong installed `>= min_match_score`, or validated cached tailored—loaded on entry and cited, without unrelated-skill stretching or silent generic fallback). When `true` and `orchestration_mode != "single-agent"`, skill-less fallbacks are banned: `tailor_missing = "auto"` tailors & validates on demand without pausing (pausing only on fail-closed `invalid_repo_skill`), `tailor_missing = "prompt"` pauses for owner approval, and `tailor_missing = "off"` pauses on unmatched domains and fails `doctor` `specialists` when zero user-installed or fresh repo specialists exist unless `--allow-missing-specialists` is passed (when `tailor_missing != "off"`, `doctor` `specialists` passes with zero user-installed skills; under `orchestration_mode = "single-agent"`, `doctor` `specialists` skips with `PASS` and `skills`/`sweep-prep` never require pauses). | **Local & User** | `require_specialist_skills = true` |
| `harnesses` | `str \| list[str]` | `"all"` (resolves to all supported IDs: `antigravity`, `claude`, `codex`, `copilot`, `junie`, `opencode`, `pi`, `qwen`, `deepseek`, `goose`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `roo`, `amp`, `kiro`, `factory`) | Accepts `"all"`, `["all"]`, or a non-empty list of valid harness IDs (case-insensitive, deduplicated; cannot mix `"all"` with explicit harness names). *(Hermes Agent reads repo `AGENTS.md` natively, and prioritizes `.hermes.md` / `HERMES.md` or `AGENTS.override.md` if present in a repository.)* | Locked to shared *(triggers `sync`)* | `harnesses = "all"` or `["claude", "codex"]` |
| `antigravity_file` | `str` | `"AGENTS.md"` (all profiles) | Must be `"AGENTS.md"` or `"GEMINI.md"`. Enforces Antigravity's `24,000`-byte cap on the target file (deduplicating with `gemini` under the cap when set to `"GEMINI.md"`). | Locked to shared *(triggers `sync`)* | `antigravity_file = "GEMINI.md"` |
| `junie_legacy_guidelines` | `bool` | `false` (all profiles) | Boolean. When `true` and `junie` is enabled, also manages `.junie/guidelines.md` alongside `AGENTS.md`. | Locked to shared *(triggers `sync`)* | `junie_legacy_guidelines = true` |
| `copilot_apply_to` | `str` | `"**"` (all profiles) | Non-empty trimmed string written into `.github/instructions/maldrek.instructions.md` YAML frontmatter. | Locked to shared *(triggers `sync`)* | `copilot_apply_to = "src/**"` |
| `skills_mode` | `str` | `"global"` (all profiles) | Must be `"global"`; any other value raises `ConfigError` so user specialist skills are never copied into repos. | Locked to shared | `skills_mode = "global"` |
| `recommended_specialist_catalog` | `str` | `""` (all profiles) | String (trimmed). Defaults to `""` (still supported if explicitly configured; the legacy `v1.0.x` default catalog URL is cleared to `""` by `maldrek sync --backfill-config` and `maldrek user-config backfill`, while any other custom URL is preserved). When non-empty and `require_specialist_skills = false`, `doctor` emits an advisory `WARN` if zero specialists are installed (does not bypass `FAIL` when `require_specialist_skills = true`). | **Local & User** | `recommended_specialist_catalog = ""` |

#### `[maldrek.git]` (5 keys — 4 locked to shared in Project Mode; `push_policy` allowlisted locally & in user config)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `default_branch` | `str` | `"main"` (all profiles) | Non-empty string with no whitespace. | Locked to shared (inferred from git in Global Mode) | `default_branch = "develop"` |
| `delivery_mode` | `str` | `direct-merge` / `pull-request` / `pull-request` | Must be `"pull-request"` or `"direct-merge"`. | Locked to shared (allowed in user config for Global Mode) | `delivery_mode = "pull-request"` |
| `merge_strategy` | `str` | `"no-ff"` (all profiles) | Must be `"no-ff"`, `"squash"`, or `"ff-only"`. | Locked to shared | `merge_strategy = "squash"` |
| `push_policy` | `str` | `"on-delivery"` (all profiles) | Must be `"on-delivery"` (default: commit locally during sweeps and push once at Step 6 delivery) or `"every-commit"` (push `origin` on each checkpoint/fix commit when a remote exists). Omitted in minimal `.maldrek.toml` output when `"on-delivery"` (serialized when `"every-commit"` or `--full`), and intentionally left omitted in shared `.maldrek.toml` by `maldrek sync --backfill-config` so personal `~/.config/maldrek/config.toml` preferences are not shadowed under `profile -> user -> shared -> local` precedence. | **Local & User** (allowed in shared `.maldrek.toml`, user `~/.config/maldrek/config.toml` in both Project & Global Mode, and `.maldrek.local.toml`; all other `git.*` keys stay locked) | `push_policy = "on-delivery"` |
| `blocked_staged_globs` | `list[str]` | `[".env", ".env.*", "!.env.example", ".maldrek.local.toml", "*.db", "*.sqlite", "*.sqlite3", "*.pem", "*.key"]` | List of non-empty strings (may be empty `[]`); empty or anchor/dot-only patterns (`"!"`, `"!/"`, `"./"`, `"/"`, `"."`) raise `ConfigError`. Checked by `doctor` against staged `ACMR` files (allowing `git rm`). Supports segment-aware gitignore-style `!` negation allowlist entries evaluated in order (last matching rule wins, preserving duplicate order for re-blocking): `*`/`?`/`[...]` match within a single path segment (never crossing `/`), `**` matches across directory segments (`a/**` matches nested files inside `a/`), leading `/` or `./` anchors to the repo root, unanchored patterns without `/` match the filename (basename) at any depth, and trailing `/` matches files inside matching directories. | Locked to shared (allowed in user config for Global Mode) | `blocked_staged_globs = [".env", ".env.*", "!.env.example", "*.pem"]` |

#### `[maldrek.hygiene]` (9 shared keys + 1 personal/local-only key)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `min_free_disk_gb` | `float` | `5.0` (all profiles — CI-safe default) | Finite number `>= 0` (booleans, negative values, `NaN`, and `Inf` rejected). `0` disables the check. Kept at `5.0` in shared config so hosted CI runners with limited free disk never fail `doctor`; raise personally (e.g., `20–50 GB`) in `.maldrek.local.toml` (overrides an explicit shared value), or omit `min_free_disk_gb` from `.maldrek.toml` so workstations inherit user `config.toml` while CI falls back to `5.0`. | **Local & User** | `min_free_disk_gb = 50.0` *(in local/user config)* |
| `disk_check_path` | `str` | `""` (all profiles — checks repo root) | String (trimmed). Any configured path (repo-relative or external host path) is checked directly in both `doctor` and `sweep-prep`. | **Local & User** | `disk_check_path = "/tmp"` *(in local/user config)* |
| `max_followups_before_checkin` | `int` | `0` / `0` / `2` | Integer `>= 0` (booleans rejected). `0` disables the follow-up check-in cap. | **Local & User** | `max_followups_before_checkin = 2` |
| `allow_overnight_loops` | `bool` | `false` / `false` / `false` | Boolean. When `false`, agents stop at a clean checkpoint rather than running unattended overnight. | **Local & User** | `allow_overnight_loops = false` |
| `allow_agent_allow_once` | `bool` | `true` / `true` / `false` | Strict boolean. Controls whether agents may invoke `maldrek hooks allow-once` inside `PreToolUse` shell calls. When `false`, **all** agent `hooks allow-once` invocations are blocked pre-`allow-once` (`agent_allow_once_blocked`). When `true`, agents may invoke omitted `--action`, `--action all`, and non-owner-only actions (`lead-edit`, `git-mutate`, `protected-file`, `model-inherit`, `architect-spec`), while `--action workflow-override` remains unconditionally owner-terminal-only — and an `--action all` token never satisfies, consumes, or unlocks `workflow-override`. Strictly personal/local-only: rejected in shared `.maldrek.toml` (`ConfigError`) to prevent team-wide guardrail bypasses. | **Personal / Local ONLY** (`.maldrek.local.toml` or user `config.toml`; rejected in `.maldrek.toml`) | `allow_agent_allow_once = true` *(in local/user config)* |
| `config_anti_tamper` | `str` | `off` / `advisory` / `enforce` | Strict tri-state enum (`"enforce" \| "advisory" \| "off"`). Controls 3-TOML anti-tamper protection in `hooks guard` (direct file-write edits and shell write redirects targeting `.maldrek.toml`, `.maldrek.local.toml`, and user `config.toml` plus legacy `.stewardkit*.toml`, non-`--dry-run` `user-config {init,backfill,set-tier}`, `workflow reset`, `uninstall-repo --remove-config`, `init` on existing `.maldrek.toml`, `hooks uninstall`, and `install-global --uninstall`). `"off"` skips; `"advisory"` allows with a brief passing warning (never halts, never suggests `sed`); `"enforce"` denies pre-`allow-once`. | Locked to shared *(allowed in user config for Global Mode only; rejected in `.maldrek.local.toml`)* | `config_anti_tamper = "enforce"` |
| `auto_clean_on_delivery` | `bool` | `true` (all profiles) | Strict boolean. Enables safe, best-effort post-delivery cleanup when `maldrek workflow advance --to S10` commits `DELIVERED` state (opt out via `false` or `--no-clean`). Never blocks or rolls back delivery on transient cleanup warnings. | **Local & User** | `auto_clean_on_delivery = true` |
| `receipt_ttl_days` | `int` | `14` (all profiles) | Integer `>= 0` (booleans and floats rejected). Retention window in days for unreferenced `sweeps/<treeHash>.json` receipts pruned by `maldrek clean`; `0` disables age-based receipt expiry. | **Local & User** | `receipt_ttl_days = 14` |
| `update_check` | `bool` | `true` (all profiles) | Strict boolean. Enables non-blocking GitHub Releases update availability checks (cached at `<ExternalStateBase>/maldrek/update-check.json`). Automatically skipped when `MALDREK_NO_UPDATE_CHECK=1` or `CI` is set, on `dev`/non-SemVer builds (remote draft and prerelease releases are ignored), or when `update_check_ttl_hours = 0`. | **Local & User** | `update_check = true` |
| `update_check_ttl_hours` | `int` | `24` (all profiles) | Integer `>= 0` (booleans and floats rejected). Cache TTL in hours between live GitHub Releases checks (also governs offline `checked_at` backoff); `0` disables live network checks. | **Local & User** | `update_check_ttl_hours = 24` |

#### `[maldrek.bar]` (17 keys — 7 audit/protected toggle/mode keys Local & User allowlisted; 10 keys locked to shared in Project Mode)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `real_cases_only` | `bool` | `false` / `false` / `false` | Boolean. Opt-in real-instance evidence gate for domain edge cases (never cuts safety/intent guards). | Locked to shared | `real_cases_only = true` |
| `no_test_figures_in_docs` | `bool` | `false` / `true` / `true` | Boolean. Keeps concrete test inputs, expected figures, and assertion outputs exclusively in unit tests. | Locked to shared | `no_test_figures_in_docs = true` |
| `require_tests_doc_parity` | `bool` | `false` / `false` / `true` | Boolean. Enables 1:1 `docs.tests` parity enforcement in rules, `--scaffold-docs`, and `doctor` (direct `maldrek check-tests` always runs regardless). | Locked to shared | `require_tests_doc_parity = true` |
| `security_audit` | `bool` | `true` / `true` / `true` | Strict boolean (non-bools raise `ConfigError`). Omitted in minimal `config.DumpConfig` output when `true` (emitted when `false` or `--full`). Setting `false` (or `init --no-security-audit`) harmonizes omitted/`"auto"` `security_audit_mode` to `"off"` (raises `ConfigError` if combined with `security_audit_mode = "always"`), skipping `security_audit_required` surface triggers and `security-audit` routing in `sweep-prep` (diff & `--baseline`) and `skills match --from-diff`, while `secret_scan` remains active across `check-bar`, `sweep-prep`, and native `pre-commit`/`pre-push` Git hooks (unless `--no-prescreens` is passed to `check-bar` or `sweep-prep`; native Git hooks expose no CLI `--no-prescreens` bypass). | **Local & User** | `security_audit = false` |
| `security_audit_mode` | `str` | `"auto"` (all profiles) | Strict tri-state enum: `"auto"` (trigger on detected security surfaces, deleted-line `removed_safety_guard` hits, or `security_audit_paths` matches), `"always"` (require security audit on every non-empty diff; raises `ConfigError` if combined with `security_audit = false`), or `"off"` (disable security-surface triggers while keeping `secret_scan` active; overridable per run via `sweep-prep --force-security-audit`). Surgically backfilled by `maldrek sync --backfill-config` and `maldrek user-config backfill` (preserving legacy `security_audit = false` as `"off"`). | **Local & User** | `security_audit_mode = "always"` |
| `security_audit_paths` | `list[str]` | `[]` (all profiles) | List of trimmed, non-empty, NUL-free, contained repo-relative glob patterns (rejects absolute/anchored/UNC/Windows-drive paths, `..` traversal, and invalid glob syntax with `ConfigError`). Any non-exempt changed file matching a configured glob triggers `security_audit_required = true` (`category = "configured_audit_path"`). Surgically backfilled via `sync --backfill-config` and `user-config backfill`. | Locked to shared (allowed in user config for Global Mode only; never weakens Project Mode) | `security_audit_paths = ["internal/auth/**", "cmd/server.go"]` |
| `performance_audit` | `bool` | `true` / `true` / `true` | Strict boolean (non-bools raise `ConfigError`). Omitted in minimal `config.DumpConfig` output when `true` (emitted when `false` or `--full`). Setting `false` (or `init --no-performance-audit`) harmonizes omitted/`"auto"` `performance_audit_mode` to `"off"` (raises `ConfigError` if combined with `performance_audit_mode = "always"`), skipping `perf_prescreen` (`PASS` skipped across `check-bar` and `sweep-prep`; native `pre-commit`/`pre-push` Git hooks always skip advisory `WARN`-only pre-screens), `skills.DetectPerformanceSurfaces`, and `performance-audit` routing cleanly. | **Local & User** | `performance_audit = false` |
| `performance_audit_mode` | `str` | `"auto"` (all profiles) | Strict tri-state enum: `"auto"` (trigger on detected performance surfaces, `perf_prescreen` advisory `WARN` escalation, or `performance_audit_paths` matches), `"always"` (require performance audit on every non-empty diff; raises `ConfigError` if combined with `performance_audit = false`), or `"off"` (disable performance triggers and `perf_prescreen`; overridable per run via `sweep-prep --force-performance-audit`). Surgically backfilled by `maldrek sync --backfill-config` and `maldrek user-config backfill` (preserving legacy `performance_audit = false` as `"off"`). | **Local & User** | `performance_audit_mode = "always"` |
| `performance_audit_paths` | `list[str]` | `[]` (all profiles) | List of trimmed, non-empty, NUL-free, contained repo-relative glob patterns (same validation as `security_audit_paths`). Any non-exempt changed file matching a configured glob triggers `performance_audit_required = true` (`category = "configured_audit_path"`). Surgically backfilled via `sync --backfill-config` and `user-config backfill`. | Locked to shared (allowed in user config for Global Mode only; never weakens Project Mode) | `performance_audit_paths = ["internal/query/**", "internal/cache/**"]` |
| `verifier_audit_mode` | `str` | `"off"` / `"auto"` / `"auto"` | Profile-aware tri-state enum (`"auto" \| "always" \| "off"`): `"auto"` triggers the shell-allowed, repo-read-only `verifier` pass on CLI/UI/E2E surfaces (`cmd/`, `internal/cli/`, UI components/routes, E2E/smoke surfaces) or `verifier_audit_paths` matches; `"always"` requires `verifier` on every non-empty diff; `"off"` disables automatic verifier triggering (overridable per run via `sweep-prep --force-verifier-audit`, configurable via `init --no-verifier-audit`). Surgically backfilled in project `.maldrek.toml` by `sync --backfill-config` (intentionally omitted by `user-config init` / `user-config backfill` so user config does not override `light`/`strict` repo profiles). | **Local & User** | `verifier_audit_mode = "auto"` |
| `verifier_audit_paths` | `list[str]` | `[]` (all profiles) | List of trimmed, non-empty, NUL-free, contained repo-relative glob patterns (same validation as `security_audit_paths`). Any non-exempt changed file matching a configured glob triggers `verifier_audit_required = true` (`category = "configured_audit_path"`). Surgically backfilled via `sync --backfill-config` and `user-config backfill`. | Locked to shared (allowed in user config for Global Mode only; never weakens Project Mode) | `verifier_audit_paths = ["cmd/**", "web/routes/**"]` |
| `release_audit_mode` | `str` | `"off"` / `"auto"` / `"auto"` | Profile-aware tri-state enum (`"auto" \| "always" \| "off"`): `"auto"` triggers the read-only `release-manager` pass on release/packaging diffs (`.github/workflows/release*.yml`, `CHANGELOG.md`, version files, `install.sh`/`install.ps1`, Homebrew/packaging manifests, `.pre-commit-hooks.yaml`) or `release_audit_paths` matches; `"always"` requires `release-manager` on every non-empty diff; `"off"` disables automatic release-audit triggering (overridable per run via `sweep-prep --force-release-audit`, configurable via `init --no-release-audit`). Surgically backfilled in project `.maldrek.toml` by `sync --backfill-config` (intentionally omitted by `user-config init` / `user-config backfill` so user config does not override `light`/`strict` repo profiles). | **Local & User** | `release_audit_mode = "auto"` |
| `release_audit_paths` | `list[str]` | `[]` (all profiles) | List of trimmed, non-empty, NUL-free, contained repo-relative glob patterns (same validation as `security_audit_paths`). Any non-exempt changed file matching a configured glob triggers `release_audit_required = true` (`category = "configured_audit_path"`). Surgically backfilled via `sync --backfill-config` and `user-config backfill`. | Locked to shared (allowed in user config for Global Mode only; never weakens Project Mode) | `release_audit_paths = ["packaging/**", "Formula/**"]` |
| `protected_files_mode` | `str` | `off` / `advisory` / `enforce` | Strict tri-state enum (`"enforce" \| "advisory" \| "off"`). Governs `bar.protected_files` and `bar.blocked_new_globs` uniformly across all 7 surfaces (`hooks guard` Rules 5/5b, `check-bar`, `sweep-prep`, `pre-commit`/`pre-push` Git hooks, `check-tests --write`, and `spec save` `OwnerCheckinReasons`). `"off"` skips (`PASS`); `"advisory"` allows with warning in `hooks guard` and `WARN` (`ok: true`) in Bar/Git checks; `"enforce"` hard-blocks unless an active branch-scoped approval (`allow-once --action protected-file` / `--action all` on a named branch, yielding `StatusPass` until cleaned by `maldrek clean`), `--allow-protected`, or `MALDREK_ALLOW_PROTECTED=1` is present. | **Local & User** | `protected_files_mode = "enforce"` |
| `protected_files` | `list[str]` | Dynamically defaults to `[docs.intent]` (`["docs/intent.md"]`) in Project Mode; `[]` in Global Mode | List of contained repo-relative paths (may be empty `[]`; rejects `..`, absolute/anchored/UNC paths, and dot-only `.` / `./`). Global Mode defaults to `[]` so third-party files are never flagged as protected. | Locked to shared | `protected_files = ["docs/intent.md", "AGENTS.md"]` |
| `exempt_review_files` | `list[str]` | Dynamically defaults to non-empty `[docs.findings, docs.nits_dir]` (`["docs/findings.md", "docs/nits"]`) in Project Mode; `[]` in Global Mode | List of contained repo-relative paths (same path rules as `protected_files`); rejects `.maldrek.toml` and `.maldrek.local.toml` (case-insensitively at any depth) so policy configs cannot self-exempt. Global Mode defaults to `[]` so third-party files matching Project Mode defaults (such as `docs/findings.md` or files under `docs/nits/`) are never hidden from sweeps or pre-screens. Auto-aligns via `init` or when omitted; update manually if already listed when editing `docs.findings` or `docs.nits_dir`. | Locked to shared | `exempt_review_files = ["docs/findings.md", "docs/nits"]` |
| `blocked_new_globs` | `list[str]` | `[]` (all profiles; skipped in Global Mode) | Shared-only list of contained repo-relative glob patterns evaluated in order with `!` negation allowlists (last match wins) via `doublestar/v4`; rejects control characters, empty or negation-only patterns, absolute/anchored/UNC/Windows-drive paths, `..` traversal, and invalid glob syntax with `ConfigError`. Omitted in minimal `DumpConfig` when empty (serialized when non-empty or `--full`). Governed uniformly alongside `bar.protected_files` by `bar.protected_files_mode` in Project Mode across `maldrek hooks guard`, `check-bar`, `sweep-prep`, and native `pre-commit`/`pre-push` Git hooks; skipped cleanly in Global Mode and fail-closed on `excluded`. Under `enforce`, overridable via branch-scoped `maldrek hooks allow-once --action protected-file`, `--allow-protected`, or `MALDREK_ALLOW_PROTECTED=1`. | Locked to shared *(repo-only; rejected in `.maldrek.local.toml` and user `config.toml`)* | `blocked_new_globs = ["internal/*lexer*/**", "!internal/legacy/ok.go"]` |

#### `[maldrek.docs]` (7 keys)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `intent` | `str` | `"docs/intent.md"` (all profiles) | Contained repo-relative file or directory path (rejects `..`, absolute/anchored/UNC, and `.` / `./`; normalizes `./` and trailing `/`). Directory paths scaffold `<dir>/README.md`. | Locked to shared | `intent = "docs/decisions"` |
| `how_it_works` | `str` | `"docs/how-it-works.md"` (all profiles) | Same relative file-or-directory validation as `docs.intent`. | Locked to shared | `how_it_works = "docs/architecture"` |
| `tests` | `str` | `"docs/tests.md"` (all profiles) | Same relative file-or-directory validation as `docs.intent`. Directory paths scan all contained `.md` files recursively (skipping `README.md` and symlinks). | Locked to shared | `tests = "docs/tests"` |
| `findings` | `str` | `"docs/findings.md"` (all profiles) | Same relative file-or-directory validation, **or `""`** to opt out for PR-only teams (omitted from default `bar.exempt_review_files` and skipped by `--scaffold-docs`). | Locked to shared | `findings = ""` |
| `nits_dir` | `str` | `"docs/nits"` (all profiles) | Contained repo-relative directory path, **or `""`** to disable categorized nits (omitted from default `bar.exempt_review_files` and skipped by `--scaffold-docs`). | Locked to shared | `nits_dir = "docs/nits"` |
| `timezone` | `str` | `"local"` (all profiles) | `"local"` (resolves via `TZ` or `/etc/localtime` zoneinfo, falling back to `"UTC"`) or any valid IANA timezone (resolved via Go `time.LoadLocation` with embedded `time/tzdata`). | **Local & User** | `timezone = "America/Chicago"` |
| `clock_format` | `str` | `"12h"` (all profiles) | Must be `"12h"` or `"24h"`. | **Local & User** | `clock_format = "24h"` |

#### `[maldrek.tests]` (4 keys — locked to shared)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `roots` | `list[str]` | `["tests"]` (all profiles) | **Non-empty** list of contained repo-relative paths. Unlike `docs.*`, **`"."` is explicitly allowed** so multi-language repositories with co-located test files (such as `src/**/*.test.ts`, `*_test.go`, `*.zig`, or `*.tftest.hcl`) can scan from the repo root (`.git`, `node_modules`, `.venv`, `dist`, `build`, `target`, `.terraform`, etc. are skipped automatically). | Locked to shared | `roots = ["."]` or `roots = ["tests", "frontend/src"]` |
| `check_doc_readers` | `bool` | `true` (all profiles) | Boolean. Enables universal 27-language static scanning (25 file-I/O language lexers including Python; declarative DSLs `OPA/Rego` and `Helm` declare `non_file_io_dsl`) for tests that read repository Markdown docs (`README.md`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, `ACCESSIBILITY.md`, `docs/*.md`), skill/instruction files (`skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/instructions/*.md`, `.junie/guidelines.md`, `.cursor/rules/*.mdc`), or sibling test files across all 27 canonical languages via `testparsers.MatchesTestPath` (excluding self-reads and synthetic `testdata`/`fixtures`/`__fixtures__` or temp-dir fixtures). | Locked to shared | `check_doc_readers = true` |
| `ignore_globs` | `list[str]` | `[]` (all profiles) | List of non-empty glob strings (Windows backslashes normalized to `/`). Excluded from both test discovery and doc-reader scanning. | Locked to shared | `ignore_globs = ["tests/fixtures/**"]` |
| `command` | `list[str]` | `[]` (all profiles — omitted from TOML when empty) | TOML array of non-empty, NUL-free argv strings (strings, non-lists, empty/whitespace entries, non-string items, and NUL bytes raise `ConfigError`; exact order and duplicate flags preserved). Strictly opt-in: **never auto-executed** unless `--run-tests` is passed explicitly to `maldrek sweep-prep` (executed directly via shell-free `os/exec`; overridable per-run via `--test-cmd`). | Locked to shared | `command = [".venv/bin/pytest", "-q"]` |

#### `[maldrek.workflow]` (12 keys — all Local & User allowlisted)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `state_machine` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls `S0`–`S10` per-branch workflow phase enforcement. | **Local & User** | `state_machine = "enforce"` |
| `plan_confirmation` | `str` | `off` / `off` / `always` | Must be `"always"`, `"auto"`, or `"off"`. Controls workflow confirmation blocking across `S1`, `S3`, `S7B`, and `SyncWorkflowAfterSpecSave`. Setting `"off"` disables workflow confirmation blocking across `S1`/`S3`/`S7B` while independent file-write gates (`bar.protected_files`, `bar.blocked_new_globs`) continue enforcing per `bar.protected_files_mode`. | **Local & User** | `plan_confirmation = "always"` |
| `sweep_gate` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls `pre-push` and `every-commit` PR sweep-receipt gates. | **Local & User** | `sweep_gate = "enforce"` |
| `independent_triage` | `bool` | `false` / `true` / `true` | Boolean. Enables distinct `triage` pass requirement (Hard Ban #3, `S7A`, and `severity_tally` checks). | **Local & User** | `independent_triage = true` |
| `fix_verify_mode` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls Round 2+ `S5` `fix-verify` receipt enforcement on `git commit`. | **Local & User** | `fix_verify_mode = "enforce"` |
| `siblings_checked_mode` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls `--siblings-checked` attestation enforcement in `VerifyPreCommitFixVerify`. | **Local & User** | `siblings_checked_mode = "enforce"` |
| `findings_hygiene_mode` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls `findings_hygiene` checks in `pre-push` and `findings/hygiene.go`. | **Local & User** | `findings_hygiene_mode = "enforce"` |
| `non_convergence_mode` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls `2+`-round same-file `non_convergence` checks across `doctor`, `check-bar`, and `sweep-prep` (`"off"` skips cleanly in all three; `"advisory"` warns; `"enforce"` keeps non-blocking `WARN` in `doctor`/`check-bar` for CI while `sweep-prep` fails closed unless `--ack-non-convergence` is passed). | **Local & User** | `non_convergence_mode = "enforce"` |
| `lead_delegation_mode` | `str` | `off` / `advisory` / `enforce` | Strict tri-state enum (`"enforce" \| "advisory" \| "off"`). Controls Hard Ban #1 (`hard_ban_1_lead_edit` and `hard_ban_1_lead_git`, Rule 6) in `hooks guard`. `"off"` skips; `"advisory"` allows with a brief passing reminder; `"enforce"` denies behind `allow-once`. | **Local & User** | `lead_delegation_mode = "enforce"` |
| `triage_architect_trigger` | `str` | `off` / `auto` / `auto` | Must be `"auto"` or `"off"`. Controls deterministic `S7A -> S7B` escalation (`security-audit` Critical/High > 0, `architect_handoff = "always"`, `Round >= 2`, `>= 2` distinct failing passes or `triage` `findings >= 5`, failed `in_loop` task with severity/round/always triggers, or explicit `sweep-stamp --pass triage --architect-required`) and `S5` `spec_boundary_drift` escalation to `S7B` (inactive when `architect_handoff = "off"`; `WARN`-only in `standard`). | **Local & User** | `triage_architect_trigger = "auto"` |
| `multi_lane_partition` | `bool` | `false` / `true` / `true` | Boolean. Enables context-window-scaled multi-lane subsystem partitioning in `sweep-prep` on large diff sweeps. | **Local & User** | `multi_lane_partition = true` |
| `context_window_tokens` | `int` | `0` / `0` / `0` | Integer `>= 0` (`0` = auto `200,000`). Scales multi-lane review partition byte and file thresholds in `sweep-prep`. | **Local & User** | `context_window_tokens = 200000` |

#### `[maldrek.specialists]` (14 shared keys + personal/local-only `tier_map`)

New config-driven enforcement keys (replacing hardcoded `profile` switches):

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `require_explicit_model` | `str` | `off` / `off` / `always` | Must be `"always"`, `"with_tier_map"`, or `"off"`. Controls `model_inherit_blocked` on `model`-capable spawn tools and `sweep-stamp`. | **Local & User** | `require_explicit_model = "always"` |
| `model_floor_enforcement` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls floor enforcement across spawns, `sweep-stamp`, `VerifyReceipt`, `verifyArchitectSpawnProvenance`, `skills validate`, and `sync-metadata`. | **Local & User** | `model_floor_enforcement = "enforce"` |
| `architect_provenance` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls observed `architect` spawn provenance verification in `spawn_log.json` on `spec save` and `architect_spec_missing` gating in `hooks guard`. | **Local & User** | `architect_provenance = "enforce"` |
| `coordinator_ack_pause` | `str` | `off` / `off` / `escalated` | Must be `"always"`, `"escalated"`, or `"off"`. Controls coordinator pause-and-verify recommendations independently of `profile` (`profile` sets only the preset default; `hooks guard` Stop hooks remain stateless and check `active_freeze` only). | **Local & User** | `coordinator_ack_pause = "escalated"` |
| `subagent_authority_enforcement` | `str` | `off` / `advisory` / `enforce` | Must be `"enforce"`, `"advisory"`, or `"off"`. Controls execution-time `WriteAuthority` checks (`subagent_write_authority` — read-only (`scratchpad-propose`), `git-workflow` repo-edit/user-config, docs-only/`specialist-author` git/PR/user-config, and Global Mode `specialist-author` boundaries (without per-extension `docs-only` or Project-Mode `specialist-author` path policing)), structural `subagent_type` compatibility checks (`Plan`/`research`/`Explore`, across Project and Global Mode whenever a domain is bound), `git-workflow` content-mutating `maldrek` command checks (across Project/Global Mode when `require_specialist_skills = true` and in Project Mode when `require_specialist_skills = false`), and Project Mode explicit-skill `subagent_domain_mismatch` checks when `require_specialist_skills = false`. | **Local & User** | `subagent_authority_enforcement = "enforce"` |

*(Also note **User-Defined Model/Effort Override Sovereignty:** under `model_floor_enforcement = "enforce"`, any model explicitly listed in agent-immutable `specialists.tier_map.<harness>.domains.<domain>` is unconditionally user-authorized across spawns, `sweep-stamp`, `VerifyReceipt`, and `verifyArchitectSpawnProvenance`, lowering `EffectiveMinTier`/`EffectiveMinEffort` via `skills.ResolveEffectiveDomainFloor` while still failing closed on unlisted weaker models.)*

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `tailor_missing` | `str` | `"auto"` (all profiles) | Must be `"auto"`, `"prompt"`, or `"off"`. Controls how unmatched, weak-matched, stale, or invalid specialist domains are handled (`"auto"` tailors & validates without pausing except on fail-closed `invalid_repo_skill`; `"prompt"` pauses for owner approval; `"off"` restores legacy warn/pause behavior). | **Local & User** | `tailor_missing = "prompt"` |
| `storage` | `str` | `"cache"` (all profiles; Global Mode always forces `"cache"`) | Must be `"cache"` or `"repo"`. Controls where tailored specialists are stored in Project Mode; Global Mode always forces `"cache"` to preserve zero repo footprint. | Locked to shared *(repo-only; rejected in user config and `.maldrek.local.toml`)* | `storage = "cache"` |
| `repo_dir` | `str` | `".maldrek/specialists"` (all profiles) | Non-empty relative subdirectory inside the repo: rejects control characters, absolute/anchored/UNC paths, `:` (Windows drives), `..` traversal segments, `.` / `./`, and targeting `.git` (case-insensitively). | Locked to shared *(repo-only; rejected in user config and `.maldrek.local.toml`)* | `repo_dir = ".maldrek/specialists"` |
| `min_match_score` | `float` | `5.0` (all profiles) | Finite number `>= 0` (booleans, negative values, `NaN`, and `Inf` rejected). Minimum keyword-match score threshold for installed specialist matches. | **Local & User** | `min_match_score = 5.0` |
| `ttl_days` | `int` | `30` (all profiles) | Integer `>= 0` (booleans and negative values rejected). Cache/tailored specialist retention window in days (`0` disables expiry). | **Local & User** | `ttl_days = 30` |
| `installed_stale_days` | `int` | `90` (all profiles) | Integer `>= 0` (booleans and negative values rejected). Staleness warning threshold in days for installed specialist skills (`0` disables staleness checks). | **Local & User** | `installed_stale_days = 90` |
| `model_routing` | `str` | `"recommended"` (all profiles) | Must be `"recommended"` (default: authorizes coordinators to right-size subagents/swarm workers from specialist `recommended_model_tier`/`recommended_effort` and personal/local `tier_map` with graceful fallback and spawn-time `hooks guard` `model_inherit_blocked`/`model_below_floor` protection plus verified spawn-binding `additionalContext`; whenever invoking any subagent or `/swarm` worker, the Lead/coordinator explicitly reports the launched worker's specialist domain/role and model/effort/tier—or `inherit`/`fallback`—in chat to the user) or `"inherit"` (workers inherit coordinator's active model/effort). Intentionally omitted by `maldrek sync --backfill-config` (`BackfillProjectConfigTOML`, mirroring `git.push_policy`) so shared backfill never shadows personal `~/.config/maldrek/config.toml` preferences under `profile -> user -> shared -> local` precedence. | **Local & User** (also optional in shared `.maldrek.toml`) | `model_routing = "recommended"` |
| `coordinator_model_routing` | `str` | `"advisory"` (all profiles) | Must be `"advisory"` (default: whenever `coordinator_model_routing == "advisory"` and the coordinator's active model/effort does not match the recommended tier/effort, pause and verify with the user according to `specialists.coordinator_ack_pause` — default `"escalated"` in `strict`, `"off"` in `light`/`standard`, opt-in `"always"` for Turn 0 + escalation — stating current vs. suggested tier/effort, configured `tier_map` models if set, and why), `"auto"` (opt-in lossless self-switching in harnesses supporting it natively, e.g., Antigravity `/swarm` `model`, degrading cleanly to `"advisory"` elsewhere), or `"off"` (suppresses coordinator self-recommendations). Intentionally omitted by `maldrek sync --backfill-config` (`BackfillProjectConfigTOML`) so shared backfill never shadows personal user config. | **Local & User** (also optional in shared `.maldrek.toml`) | `coordinator_model_routing = "advisory"` |
| `architect_handoff` | `str` | `"off"` / `"auto"` / `"auto"` | Must be `"auto"`, `"always"`, or `"off"`. Profile-aware default via `ProfileDefaults.SpecialistsArchitectHandoff` and `DefaultSpecialistsConfigForProfile(profile)` (`"off"` in `light`, `"auto"` in `standard`/`strict`). Always emitted inside `[maldrek.specialists]` in minimal and `--full` `DumpConfig` output and surgically backfilled (profile-aware) in project `.maldrek.toml` by `maldrek sync --backfill-config` (intentionally omitted by `maldrek user-config init` / `user-config backfill` so user config does not override `light`/`strict` repo profiles). Under `"auto"`, triggers **Architect-First Spec Handoff** (`Researcher → Architect → Conditional Owner Sign-Off → Coders`) on new features / multi-file changes (`>= 2` non-doc code/config files), multi-subsystem changes (`>= 2` stack domains), new exported APIs/CLI subcommands/flags/config keys, hub/schema/config/API/auth/security/stateful files, or Pre-Write Gate / Hard-Blocker territory; skips on `"off"` (`light` default), trivial 1-file bug fixes with zero interface/schema/state/security boundary changes, pure doc/wording edits, or nit-clearing sweeps. | **Local & User** | `architect_handoff = "auto"` |
| `tier_map` *(personal/local-only)* | `table` | `{}` (empty) | Nested per-harness multi-vendor map `[maldrek.specialists.tier_map.<harness>]` keyed strictly by canonical harness IDs from `internal/harnesses`, mapping `{lightweight, standard, flagship, frontier}` and optional `.domains.<slug>` subtables (`<= 64` domains/harness) to `string \| []string` ordered failover lists (`1..8` unique single-line printable strings `<= 128` runes, zero control/BiDi/newline chars). **Strictly forbidden in shared `.maldrek.toml` (`ConfigError`)** to prevent committed vendor model lock-in; write deterministically via `maldrek user-config set-tier`. Resolution order per domain on `<harness>`: `.domains.<domain>` > `<recommended_tier>` > native mapping > `inherit` (local overrides user per-key). | **Local & User ONLY** *(rejected with `ConfigError` in shared `.maldrek.toml`)* | See multi-vendor example below |

> **Canonical 38 embedded domain blueprints, 7 `/swarm` presets, & `generated_at` hard rule:** Maldrek ships **38** built-in canonical domain blueprints—**15** workflow roles (`coordinator`, `code-review`, `security-audit`, `performance-audit`, `triage`, `refactoring`, `verifier`, `release-manager`, `architect`, `specialist-author`, `debugger`, `researcher`, `documentation`, `git-workflow`, `auditor` [strictly on-demand read-only audit role, `frontier / high`, floor `flagship / high`, never auto-routed from code diffs or added to `required_review_passes`]), **15** stack/craft domains (`systems-cli`, `ai-ml`, `api-design`, `desktop`, `data-engineering`, `accessibility`, `observability`, `prompt-engineering`, `backend`, `frontend`, `database`, `mobile`, `game-dev`, `devops`, `testing`), and **8** strictly on-demand / `/swarm` / query-routed non-coding SDLC domains (`product-owner`, `business-analyst`, `compliance-privacy`, `ux-designer`, `project-manager`, `data-analyst`, `devrel-gtm`, `support-ops`, never auto-routed from code diffs or added to `required_review_passes`)—plus **7** named `/swarm` SDLC playbook presets (`discovery`, `design-to-build`, `launch-readiness`, `compliance-review`, `incident-response`, opt-in `arena` multi-approach/multi-model bakeoffs, and `full-sdlc`) and a custom-domain rubric for any valid custom slug. Every specialist carries uniform optional YAML frontmatter keys `recommended_model_tier` (`lightweight | standard | flagship | frontier`) and `recommended_effort` (`low | medium | high | xhigh`) with anti-weakening minimum floors enforced across Gate A, `skills promote`, `sweep-verify`, and `hooks guard`. For repo-stored specialists (`storage = "repo"`), YAML frontmatter `generated_at` strictly tracks **Markdown body updates** (use `maldrek skills sync-metadata` for deterministic metadata-only syncs and missing tier/effort frontmatter backfill preserving `generated_at` and Markdown bodies verbatim), enforced deterministically by `specialist_generated_at` and `repo_specialists_fresh` (including Gate D `missing_hard_blocker` across all 20 required domains — all 18 repo-tailored domains plus `specialist-author` and `debugger` — plus `adversarial_mission_framing` checking).

#### `[maldrek.simplify]` (6 keys — all Local & User allowlisted)

| Key | Type | Default (`light` / `standard` / `strict`) | Validation Rules | Override Scope | Example |
| --- | --- | --- | --- | --- | --- |
| `auto_sweep` | `bool` | `false` / `true` / `true` | Strict boolean (non-bools raise `ConfigError`). Promotes diff-scoped lossless simplification to an automatic pass during `maldrek sweep-prep` (profile-aware default when omitted or backfilled: `false` in `light`, `true` in `standard`/`strict`). When `true` and diff candidates are detected, `sweep-prep` sets `simplify_enabled = true` and `simplify_required = true`, populates redacted `simplify_triggers` and `simplify_report`, embeds `## Simplification Trigger`, `## Simplification & Deduplication Candidates`, and `## Lossless Simplification Guardrails`, and binds the 4-tier `refactoring` specialist (explicit `--simplify` always overrides `auto_sweep = false`). | **Local & User** | `auto_sweep = true` |
| `dedup_prescreen` | `bool` | `false` / `true` / `true` | Strict boolean (non-bools raise `ConfigError`). Enables the advisory `dedup_prescreen` duplicate-code pre-screen; defaults to `false` in `light` and `true` in `standard`/`strict` (profile-aware default when omitted or backfilled). | **Local & User** | `dedup_prescreen = true` |
| `min_lines` | `int` | `8` (all profiles) | Integer in `3..200` (booleans, floats, strings, and out-of-range values raise `ConfigError`). Minimum line threshold for non-test duplicate code blocks. | **Local & User** | `min_lines = 8` |
| `test_min_lines` | `int` | `15` (all profiles) | Integer in `3..200` (booleans, floats, strings, and out-of-range values raise `ConfigError`). Minimum line threshold for test-file duplicate code blocks. | **Local & User** | `test_min_lines = 15` |
| `min_tokens` | `int` | `50` (all profiles) | Integer in `10..2000` (booleans, floats, strings, and out-of-range values raise `ConfigError`). Minimum token threshold for duplicate code blocks. | **Local & User** | `min_tokens = 50` |
| `ignore_globs` | `list[str]` | `[]` (all profiles) | List of trimmed, deduplicated non-empty repo-relative glob strings; rejects control characters (NUL, CR, LF, TAB, ESC, DEL), absolute/anchored/UNC/Windows-drive paths, and `..` traversal segments with `ConfigError`. | **Local & User** | `ignore_globs = ["*.pb.go", "generated/**"]` |

> **Scope, backfill, & language parity for `[maldrek.simplify]`:** All 6 `[maldrek.simplify]` keys belong to the **53-key** `.maldrek.local.toml` / Project-Mode user `config.toml` allowlist (shared `.maldrek.toml` wins over user `config.toml` when set, while `.maldrek.local.toml` overrides personally), and are **fail-closed / silenced** in `excluded` mode (no local overrides loaded, mutating commands fail closed, and `doctor` omits `config_backfill`). Existing repos missing `[maldrek.simplify]` or newly added keys such as `auto_sweep` and `dedup_prescreen` are surfaced by `maldrek doctor` (`config_backfill`) and migrated surgically via `maldrek sync --backfill-config` with profile-aware defaults; existing user configs missing non-profile-varying `[maldrek.simplify]` keys (`min_lines`, `test_min_lines`, `min_tokens`, `ignore_globs`) are surfaced and migrated via `maldrek user-config backfill`, which intentionally omits profile-varying `auto_sweep` and `dedup_prescreen` from user `config.toml` so user config never overrides repo profiles. Diff-scoped simplification runs automatically inside `maldrek sweep-prep` when `auto_sweep = true` (without requiring Owner Plan Check-In), while on-demand scoped/baseline sweeps pair `maldrek sweep-prep --simplify [repeatable --scope <path> | --baseline]` (retaining mandatory Owner Plan Check-In on `--scope`/`--baseline`) with the 5th bundled workflow skill (`skills/maldrek-simplify/SKILL.md`) and 4-tier `refactoring` specialist routing (backed by the embedded `refactoring` blueprint and validated showcase `.maldrek/specialists/refactoring/SKILL.md`). Both Tier 1 `dedup_prescreen` and Tier 2 `--simplify` / `auto_sweep` Detectors 1–4 maintain full 27-language (`testparsers.AllLanguageAdapters`) and 9-companion-format (`perfspecs.CompanionFormatNames`) parity—backed in Tier 2 by `SimplifyLanguageRegistry` and `SimplifyCompanionRegistry` (`internal/simplify/registry.go`, declaring explicit `not_applicable` rationales only for declarative/markup/data DSLs and locked in CI by `TestUniversalLanguageParityContract`).

---

## 3. Local Repo Overrides (`.maldrek.local.toml`)

Place an optional, gitignored `.maldrek.local.toml` beside `.maldrek.toml` for personal or machine-specific preferences without touching shared team policy.

### The 53 Allowlisted Local Keys

*(Zero 4th config tier: `.maldrek.local.toml` and Project-Mode user `config.toml` fallback share this exact 53-key allowlist, while the remaining 33 project keys stay locked to shared `.maldrek.toml`.)*

| Table | Allowed Keys (53 total) |
| --- | --- |
| `[maldrek]` (`3`) | `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog` |
| `[maldrek.git]` (`1`) | `push_policy` |
| `[maldrek.docs]` (`2`) | `timezone`, `clock_format` |
| `[maldrek.hygiene]` (`9`) | `min_free_disk_gb`, `disk_check_path`, `max_followups_before_checkin`, `allow_overnight_loops`, `allow_agent_allow_once` *(personal/local-only; rejected in shared `.maldrek.toml`)*, `auto_clean_on_delivery`, `receipt_ttl_days`, `update_check`, `update_check_ttl_hours` |
| `[maldrek.workflow]` (`12`) | `state_machine`, `plan_confirmation`, `sweep_gate`, `independent_triage`, `fix_verify_mode`, `siblings_checked_mode`, `findings_hygiene_mode`, `non_convergence_mode`, `lead_delegation_mode`, `triage_architect_trigger`, `multi_lane_partition`, `context_window_tokens` |
| `[maldrek.specialists]` (`13`) | `tailor_missing`, `min_match_score`, `ttl_days`, `installed_stale_days`, `model_routing`, `coordinator_model_routing`, `tier_map` *(personal/local-only; rejected in shared `.maldrek.toml`)*, `architect_handoff`, `require_explicit_model`, `model_floor_enforcement`, `architect_provenance`, `coordinator_ack_pause`, `subagent_authority_enforcement` |
| `[maldrek.simplify]` (`6`) | `auto_sweep`, `dedup_prescreen`, `min_lines`, `test_min_lines`, `min_tokens`, `ignore_globs` |
| `[maldrek.bar]` (`7`) | `security_audit`, `security_audit_mode`, `performance_audit`, `performance_audit_mode`, `verifier_audit_mode`, `release_audit_mode`, `protected_files_mode` |

**Locked out of `.maldrek.local.toml` (33 repo-locked keys; raises `ConfigError`):**
- Entire tables: `[maldrek.tests]` (`4` keys: `roots`, `check_doc_readers`, `ignore_globs`, `command`) and user-only `[maldrek.projectless]`.
- Individual keys: `schema_version`, `profile`, `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, `copilot_apply_to`, `skills_mode` (`7`), locked `[maldrek.git]` keys (`default_branch`, `delivery_mode`, `merge_strategy`, `blocked_staged_globs` — `4`), locked `[maldrek.hygiene]` key (`config_anti_tamper` — `1`), locked `[maldrek.bar]` keys (`protected_files`, `exempt_review_files`, `blocked_new_globs`, `require_tests_doc_parity`, `no_test_figures_in_docs`, `real_cases_only`, `security_audit_paths`, `performance_audit_paths`, `verifier_audit_paths`, `release_audit_paths` — `10`), locked `[maldrek.docs]` keys (`intent`, `how_it_works`, `tests`, `findings`, `nits_dir` — `5`), and locked `[maldrek.specialists]` keys (`storage`, `repo_dir` — `2`).

### Git Hygiene, CI Isolation, & Global Mode Behavior

- **Git ignore hygiene:** Run `maldrek init --update-gitignore` to idempotently add `.maldrek.local.toml` to `.gitignore` (or add it to `.git/info/exclude` if you cannot edit `.gitignore`). `.maldrek.local.toml` is also included in `config.DefaultBlockedStagedGlobs` (the default `git.blocked_staged_globs`), so `maldrek doctor` **fails** `git_hygiene` if it is staged or tracked in git and **warns** if it exists on disk without being gitignored.
- **CI isolation (shared config only):** `maldrek sync`, `maldrek uninstall-repo`, `maldrek check-tests`, and `maldrek scaffold-ci` load shared `.maldrek.toml` only (ignoring local and user config layers). Even a broken or locked `.maldrek.local.toml` cannot cause sync drift or break CI parity or workflow scaffolding checks. (`maldrek nits {add,resolve,lint,archive,list}` and `maldrek findings` resolve effective config so `excluded` and Global `chat`/`external` modes—and personal `docs.timezone`/`docs.clock_format` on `nits add` and `findings`—are honored consistently while `docs.nits_dir` and `docs.findings` remain locked to shared `.maldrek.toml` in Project Mode.)
- **Fail-closed validation:** Shared `.maldrek.toml` is validated completely before `.maldrek.local.toml` overrides are merged, so valid local overrides never mask an invalid shared config.
- **Global Mode Layer 4:** Even in a repository without `.maldrek.toml`, placing an untracked `.maldrek.local.toml` (ignored via `.git/info/exclude`) applies Layer 4 overrides on top of user-level defaults.

### Annotated `.maldrek.local.toml` Example

```toml
# Gitignored personal/machine overrides (never commit this file).

[maldrek]
orchestration_mode = "single-agent"     # Override team default on a single-agent harness
recommended_specialist_catalog = ""     # Silence advisory catalog warnings locally

[maldrek.git]
push_policy = "on-delivery"             # "on-delivery" (default) or "every-commit" (other git.* keys stay locked)

[maldrek.docs]
timezone = "America/Chicago"            # Override "local" with an explicit IANA zone
clock_format = "12h"                    # "12h" or "24h"

[maldrek.hygiene]
min_free_disk_gb = 50.0                 # Higher personal disk floor (20–50 GB recommended; shared default stays 5.0 GB for CI)
disk_check_path = "/tmp"                # External host path (trusted in local/user config)
allow_overnight_loops = false

[maldrek.specialists]
model_routing = "recommended"           # "recommended" (default) or "inherit"
coordinator_model_routing = "advisory"  # "advisory" (default), "auto", or "off"

# Optional multi-vendor per-harness tier_map (personal/local ONLY — never in .maldrek.toml)
[maldrek.specialists.tier_map.antigravity]
lightweight = "Gemini Helium (Low)"
standard    = ["Gemini Helium (Medium)", "Claude Sonnet (Medium)"]
flagship    = ["Gemini Neon (High)", "Claude Sonnet (High)"]
frontier    = ["Gemini Neon (High)", "Claude Opus (High)"]

[maldrek.specialists.tier_map.antigravity.domains]
security-audit = ["Claude Opus (High)", "Gemini Neon (High)"]
code-review    = ["Claude Sonnet (High)", "Gemini Neon (High)"]
triage         = ["Claude Opus (High)", "Gemini Neon (High)"]

[maldrek.specialists.tier_map.claude]
lightweight = "haiku"
standard    = "sonnet"
flagship    = "opus"
frontier    = ["fable", "opus"]
```

---

## 4. User-Level Config & Automatic Global Mode

User-level config lets you set personal defaults once per machine and automatically enables **zero-footprint Global Mode** in any repository that does not have `.maldrek.toml` (company repos, client repos, open-source contributions, or scratch folders).

### Cross-OS File & External State Paths

| Platform | User Config Path (`maldrek user-config path`) | External State Base (`state_mode = "external"`) |
| --- | --- | --- |
| **macOS / Linux (default)** | `~/.config/maldrek/config.toml` | `~/.local/state/maldrek/repos/<name>-<12-hex-sha256>` |
| **macOS / Linux (XDG)** | `$XDG_CONFIG_HOME/maldrek/config.toml` *(when absolute)* | `$XDG_STATE_HOME/maldrek/repos/<name>-<12-hex-sha256>` *(when absolute)* |
| **Windows (default)** | `%APPDATA%\maldrek\config.toml` *(when truly absolute; fallback `<home>\AppData\Roaming\maldrek\config.toml`)* | `%LOCALAPPDATA%\maldrek\repos\<name>-<12-hex-sha256>` *(when truly absolute; fallback `<home>\AppData\Local\maldrek\repos\...`)* |

- **Custom `--home` containment:** Passing `--home <dir>` ignores ambient `$XDG_CONFIG_HOME`, `$XDG_STATE_HOME`, `%APPDATA%`, and `%LOCALAPPDATA%` values pointing outside `<dir>` (including escaping or cyclic symlinks). Relative, drive-relative (`C:foo`), and root-relative (`\foo`) Windows env values always fall back safely to `<home>`.
- **Symlink safety & external state permissions:** Reading `config.toml` uses `os.Stat` and `fsutil.ReadRegularUTF8Bounded` (following valid file symlinks for dotfiles repos and treating missing or broken symlink paths as absent, while rejecting cyclic symlinks, directories, and non-directory parent paths with `ConfigError`). Writing via `maldrek user-config init` **always refuses** symlinked targets even with `--force`. In Global Mode (`state_mode = "external"`), `findings` and `nits` create external state directories and files with owner-only `0o700` directory and `0o600` file permissions via `fsutil.EnsureContained` and symlink/junction-safe atomic writes.

### All 64 Allowed User-Level Keys

*(Includes all 53 local-allowlisted keys as Project-Mode user fallbacks plus 11 Global/user-only keys: `schema_version`, `profile`, `git.delivery_mode`, `git.blocked_staged_globs`, `hygiene.config_anti_tamper`, `bar.{security,performance,verifier,release}_audit_paths`, and `projectless.{state_mode,exclude_paths}`.)*

| Table | Key | Type / Default | Scope in Project Mode (`.maldrek.toml` exists) | Scope in Global Mode (no `.maldrek.toml`) |
| --- | --- | --- | --- | --- |
| `[maldrek]` | `orchestration_mode` | `str` (`profile`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek]` | `require_specialist_skills` | `bool` (`profile`) | **Project Mode fallback** (if omitted in shared) | Enforces specialist skills in Global Mode & `doctor` |
| `[maldrek]` | `recommended_specialist_catalog` | `str` (`""`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.git]` | `push_policy` | `str` (`"on-delivery"`) | **Project Mode fallback** (if omitted in shared; `"on-delivery"` or `"every-commit"`) | Active Global default |
| `[maldrek.hygiene]` | `min_free_disk_gb` | `float` (`5.0`) | **Project Mode fallback** (if omitted in shared; recommended `20–50 GB` personal floor while shared stays CI-safe at `5.0 GB`) | Active Global default |
| `[maldrek.hygiene]` | `disk_check_path` | `str` (`""`) | **Project Mode fallback** (if omitted in shared; external paths trusted) | Active Global default (external paths trusted) |
| `[maldrek.hygiene]` | `max_followups_before_checkin` | `int` (`profile`) | **Project Mode fallback** (if omitted in shared) | Active Global follow-up cap |
| `[maldrek.hygiene]` | `allow_overnight_loops` | `bool` (`false`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.hygiene]` | `allow_agent_allow_once` | `bool` (`true` in `light`/`standard`, `false` in `strict`) | **Project Mode personal setting** (personal/local ONLY; local overrides user; rejected in `.maldrek.toml`) | Active Global personal setting |
| `[maldrek.hygiene]` | `config_anti_tamper` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Ignored** (repo-locked in shared `.maldrek.toml`) | Active Global Mode 3-TOML anti-tamper policy |
| `[maldrek.hygiene]` | `auto_clean_on_delivery` | `bool` (`true`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.hygiene]` | `receipt_ttl_days` | `int` (`14`) | **Project Mode fallback** (if omitted in shared; `0` disables age expiry) | Active Global default |
| `[maldrek.hygiene]` | `update_check` | `bool` (`true`) | **Project Mode fallback** (if omitted in shared; `MALDREK_NO_UPDATE_CHECK=1` / `CI` skip) | Active Global default |
| `[maldrek.hygiene]` | `update_check_ttl_hours` | `int` (`24`) | **Project Mode fallback** (if omitted in shared; `0` disables live checks) | Active Global default |
| `[maldrek.docs]` | `timezone` | `str` (`"local"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.docs]` | `clock_format` | `str` (`"12h"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `state_machine` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `plan_confirmation` | `str` (`profile`: `"off"` / `"off"` / `"always"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `sweep_gate` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `independent_triage` | `bool` (`profile`: `false` / `true` / `true`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `fix_verify_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `siblings_checked_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `findings_hygiene_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `non_convergence_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `lead_delegation_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `triage_architect_trigger` | `str` (`profile`: `"off"` / `"auto"` / `"auto"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `multi_lane_partition` | `bool` (`profile`: `false` / `true` / `true`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.workflow]` | `context_window_tokens` | `int` (`0`) | **Project Mode fallback** (if omitted in shared; `0` = auto `200,000`) | Active Global default |
| `[maldrek.specialists]` | `tailor_missing` | `str` (`"auto"`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode missing-specialist tailoring policy (`storage` always forced to `"cache"`) |
| `[maldrek.specialists]` | `min_match_score` | `float` (`5.0`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode minimum specialist match score threshold |
| `[maldrek.specialists]` | `ttl_days` | `int` (`30`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode tailored-specialist cache TTL in days |
| `[maldrek.specialists]` | `installed_stale_days` | `int` (`90`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode installed-specialist staleness threshold in days |
| `[maldrek.specialists]` | `model_routing` | `str` (`"recommended"`) | **Project Mode fallback** (if omitted in shared; `"recommended"` or `"inherit"`) | Active Global default |
| `[maldrek.specialists]` | `coordinator_model_routing` | `str` (`"advisory"`) | **Project Mode fallback** (if omitted in shared; `"advisory"`, `"auto"`, or `"off"`) | Active Global default |
| `[maldrek.specialists]` | `tier_map` | `table` (`{}`) | **Project Mode personal mapping** (personal/local ONLY; local overrides user per-key; written via `user-config set-tier`) | Active Global personal mapping |
| `[maldrek.specialists]` | `architect_handoff` | `str` (`profile`: `"off"` in `light`, `"auto"` in `standard`/`strict`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode Architect-First Spec Handoff policy (`"auto" \| "always" \| "off"`) |
| `[maldrek.specialists]` | `require_explicit_model` | `str` (`profile`: `"off"` / `"off"` / `"always"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.specialists]` | `model_floor_enforcement` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.specialists]` | `architect_provenance` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.specialists]` | `coordinator_ack_pause` | `str` (`profile`: `"off"` / `"off"` / `"escalated"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.specialists]` | `subagent_authority_enforcement` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global default |
| `[maldrek.bar]` | `security_audit` | `bool` (`true`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode security-audit toggle (`secret_scan` stays active) |
| `[maldrek.bar]` | `security_audit_mode` | `str` (`"auto"`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode tri-state security-audit policy (`"auto" \| "always" \| "off"`) |
| `[maldrek.bar]` | `performance_audit` | `bool` (`true`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode performance-audit & `perf_prescreen` toggle |
| `[maldrek.bar]` | `performance_audit_mode` | `str` (`"auto"`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode tri-state performance-audit policy (`"auto" \| "always" \| "off"`) |
| `[maldrek.bar]` | `verifier_audit_mode` | `str` (`profile`: `"off"` in `light`, `"auto"` in `standard`/`strict`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode tri-state verifier-audit policy (`"auto" \| "always" \| "off"`) |
| `[maldrek.bar]` | `release_audit_mode` | `str` (`profile`: `"off"` in `light`, `"auto"` in `standard`/`strict`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode tri-state release-audit policy (`"auto" \| "always" \| "off"`) |
| `[maldrek.bar]` | `protected_files_mode` | `str` (`profile`: `"off"` / `"advisory"` / `"enforce"`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode protected-files / blocked-new-globs policy (`"enforce" \| "advisory" \| "off"`) |
| `[maldrek.simplify]` | `auto_sweep` | `bool` (`profile`: `false` in `light`, `true` in `standard`/`strict`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode automatic diff-scoped simplification toggle |
| `[maldrek.simplify]` | `dedup_prescreen` | `bool` (`profile`: `false` in `light`, `true` in `standard`/`strict`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode advisory dedup pre-screen toggle |
| `[maldrek.simplify]` | `min_lines` | `int` (`8`; range `3..200`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode minimum non-test duplicate block lines |
| `[maldrek.simplify]` | `test_min_lines` | `int` (`15`; range `3..200`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode minimum test duplicate block lines |
| `[maldrek.simplify]` | `min_tokens` | `int` (`50`; range `10..2000`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode minimum duplicate block tokens |
| `[maldrek.simplify]` | `ignore_globs` | `list[str]` (`[]`) | **Project Mode fallback** (if omitted in shared) | Active Global Mode repo-relative globs excluded from dedup pre-screen |
| `[maldrek]` | `schema_version` | `int` (`1`) | Governs user config schema validation | Governs user config schema validation |
| `[maldrek]` | `profile` | `str` (`"standard"`) | Ignored (team shared `profile` always wins) | Selects Global Mode profile defaults |
| `[maldrek.git]` | `delivery_mode` | `str` (`profile`) | Ignored (team shared config wins) | Active Global delivery mode |
| `[maldrek.git]` | `blocked_staged_globs` | `list[str]` (default globs) | Ignored (team shared config wins) | Enforced by `doctor` `git_hygiene` in Global git repos |
| `[maldrek.bar]` | `security_audit_paths` | `list[str]` (`[]`) | **Ignored** (team shared config always wins; never weakens Project Mode) | Active Global Mode repo-relative globs that always trigger security audit |
| `[maldrek.bar]` | `performance_audit_paths` | `list[str]` (`[]`) | **Ignored** (team shared config always wins; never weakens Project Mode) | Active Global Mode repo-relative globs that always trigger performance audit |
| `[maldrek.bar]` | `verifier_audit_paths` | `list[str]` (`[]`) | **Ignored** (team shared config always wins; never weakens Project Mode) | Active Global Mode repo-relative globs that always trigger verifier pass |
| `[maldrek.bar]` | `release_audit_paths` | `list[str]` (`[]`) | **Ignored** (team shared config always wins; never weakens Project Mode) | Active Global Mode repo-relative globs that always trigger release-manager pass |
| `[maldrek.projectless]` | `state_mode` | `"chat"` \| `"external"` (`"chat"`) | Reported in `config`, `external_state_dir = null` | `"chat"` keeps notes in chat; `"external"` computes external per-repo dir |
| `[maldrek.projectless]` | `exclude_paths` | `list[str]` (`[]`) | **Never overrides Project Mode** (`.maldrek.toml` always wins) | Matches dirs (and descendants) into `mode = "excluded"` |

**Repo-only keys rejected in user config:** Placing `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, `copilot_apply_to`, `skills_mode`, repo-only `[maldrek.bar]` keys (`real_cases_only`, `no_test_figures_in_docs`, `require_tests_doc_parity`, `protected_files`, `exempt_review_files`, `blocked_new_globs`), `[maldrek.tests]`, repo-only `[maldrek.specialists]` keys (`storage`, `repo_dir`), `git.default_branch`, `git.merge_strategy`, or shared `docs.*` paths in user `config.toml` raises `ConfigError` on `schema_version <= 1` (and emits advisory warnings on `schema_version > 1`).

### `[maldrek.projectless]` Validation & Behavior

- **`state_mode`:** `"chat"` (default — findings and nits stay in conversation, `external_state_dir` is `null`) or `"external"` (computes a deterministic `<state-base>/maldrek/repos/<sanitized-repo-name>-<12-hex-sha256>` path without creating directories on read).
- **`exclude_paths`:** Every entry must be a truly absolute POSIX/Windows path or start with `~`, `~/`, or `~\` (expanding `~` against `--home` when supplied). Relative paths, Windows drive-relative (`C:foo`), root-relative (`\foo`), NUL bytes, and ambiguous `~user` forms raise `ConfigError`.
- **Project Mode always wins:** If a repository contains `.maldrek.toml`, it always runs in `project` mode even if it lives inside an `exclude_paths` directory.

### Annotated User `config.toml` Example

```toml
# ~/.config/maldrek/config.toml (annotated example; uncommented keys match `maldrek user-config init` defaults, while commented keys are omitted by `user-config init` / `user-config backfill` so user config does not override light/strict repo profiles)

[maldrek]
schema_version = 1
profile = "standard"                   # Default profile for Global Mode repos
# orchestration_mode = "auto"          # Optional Project Mode fallback + Global Mode default (profile default: "auto" in light/standard, "subagents" in strict)
# require_specialist_skills = false    # Optional Project Mode fallback + Global Mode default (profile default: false in light/standard, true in strict)
recommended_specialist_catalog = ""    # Emitted by `user-config init` (empty disables missing-skill catalog hints)

[maldrek.git]
# delivery_mode = "pull-request"       # Optional Global Mode default (profile default: "direct-merge" in light, "pull-request" in standard/strict)
push_policy = "on-delivery"            # Project Mode fallback + Global Mode default ("on-delivery" | "every-commit")
# blocked_staged_globs = [
#   ".env", ".env.*", "!.env.example", ".maldrek.local.toml",
#   "*.db", "*.sqlite", "*.sqlite3", "*.pem", "*.key",
# ]                                    # Optional Global Mode override; ordered gitignore-style rules (`!` allowlists; last match wins)

[maldrek.hygiene]
min_free_disk_gb = 50.0                # Project Mode fallback + Global Mode default (`user-config init` default: 5.0; 20–50 GB recommended on workstations)
# max_followups_before_checkin = 0     # Project Mode fallback + Global Mode default; profile default: 0 in light/standard, 2 in strict
# allow_overnight_loops = false        # Optional Project Mode fallback + Global Mode default
# allow_agent_allow_once = true        # Project Mode fallback + Global Mode default; profile default: true in light/standard, false in strict
# config_anti_tamper = "advisory"      # Global Mode only (repo-locked in Project Mode): "off" in light, "advisory" in standard, "enforce" in strict
auto_clean_on_delivery = true          # Project Mode fallback + Global Mode default (S10 post-delivery cleanup; opt out with --no-clean)
receipt_ttl_days = 14                  # Project Mode fallback + Global Mode default (0 disables receipt TTL pruning)
update_check = true                    # Project Mode fallback + Global Mode default (opt-out: false or MALDREK_NO_UPDATE_CHECK=1)
update_check_ttl_hours = 24            # Project Mode fallback + Global Mode default (0 disables live checks)

[maldrek.bar]
security_audit_mode = "auto"           # Global Mode default ("auto" | "always" | "off")
security_audit_paths = []
performance_audit_mode = "auto"        # Global Mode default ("auto" | "always" | "off")
performance_audit_paths = []
# verifier_audit_mode = "auto"         # Profile default: "off" in light, "auto" in standard/strict
verifier_audit_paths = []
# release_audit_mode = "auto"          # Profile default: "off" in light, "auto" in standard/strict
release_audit_paths = []
# protected_files_mode = "advisory"    # Project Mode fallback + Global Mode default: "off" in light, "advisory" in standard, "enforce" in strict

[maldrek.docs]
timezone = "America/Chicago"           # Project Mode fallback + Global Mode default (`user-config init` default: "local")
clock_format = "12h"

# Profile-varying `[maldrek.workflow]` keys are intentionally omitted by `maldrek user-config init` / `user-config backfill`:
# [maldrek.workflow]
# state_machine = "advisory"           # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# plan_confirmation = "off"            # Profile default: "off" in light/standard, "always" in strict
# sweep_gate = "advisory"              # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# independent_triage = true            # Profile default: false in light, true in standard/strict
# fix_verify_mode = "advisory"         # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# siblings_checked_mode = "advisory"   # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# findings_hygiene_mode = "advisory"   # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# non_convergence_mode = "advisory"    # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# lead_delegation_mode = "advisory"    # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# triage_architect_trigger = "auto"    # Profile default: "off" in light, "auto" in standard/strict
# multi_lane_partition = true          # Profile default: false in light, true in standard/strict
# context_window_tokens = 0            # Optional override (0 = auto 200,000)

[maldrek.specialists]
tailor_missing = "auto"                # Project Mode fallback + Global Mode default ("auto" | "prompt" | "off"; storage always forced to "cache")
min_match_score = 5.0
ttl_days = 30
installed_stale_days = 90
model_routing = "recommended"          # Emitted by `user-config init` ("recommended" | "inherit")
coordinator_model_routing = "advisory" # Emitted by `user-config init` ("advisory" | "auto" | "off")
# Profile-varying keys below are intentionally omitted by `maldrek user-config init` / `user-config backfill` so user config does not override light/strict repo profiles:
# architect_handoff = "auto"           # Project Mode fallback + Global Mode default ("auto" | "always" | "off"; profile default: "off" in light, "auto" in standard/strict)
# require_explicit_model = "off"              # Profile default: "off" in light/standard, "always" in strict
# model_floor_enforcement = "advisory"        # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# architect_provenance = "advisory"           # Profile default: "off" in light, "advisory" in standard, "enforce" in strict
# coordinator_ack_pause = "off"               # Profile default: "off" in light/standard, "escalated" in strict
# subagent_authority_enforcement = "advisory" # Profile default: "off" in light, "advisory" in standard, "enforce" in strict

[maldrek.simplify]
# auto_sweep = true                    # Project Mode fallback + Global Mode default (profile default: false in light, true in standard/strict)
# dedup_prescreen = true               # Project Mode fallback + Global Mode default (profile default: false in light, true in standard/strict)
min_lines = 8
test_min_lines = 15
min_tokens = 50
ignore_globs = []

[maldrek.projectless]
state_mode = "chat"                    # "chat" or "external"
exclude_paths = ["~/scratch", "~/tmp"] # Silence Global Mode in throwaway directories
```

### Concrete Mode Walkthroughs

1. **Project Mode (`~/work/payments-service` has `.maldrek.toml`):**
   - Team sets `profile = "strict"` and omits `docs.timezone`.
   - `maldrek config` reports `mode = "project"`, `profile = "strict"` (`shared`), `bar.require_tests_doc_parity = true` (`profile`), and `docs.timezone = "America/Chicago"` (`user`).
   - Team gates stay intact while your personal timezone flows in cleanly.
2. **Global Mode (`~/oss/upstream-lib` has no `.maldrek.toml`):**
   - `maldrek config` reports `mode = "global"`, `git_repo = true`, `inferred_default_branch = "main"` (from `origin/HEAD` -> `main` -> `master`), `profile = "standard"` (`user`), and `external_state_dir = null` (or the computed path under `~/.local/state/maldrek/repos/...` if `state_mode = "external"`).
   - Agents follow branch-first sweeps, respect existing repo rules, run `maldrek check-bar` or `maldrek check-tests --doc-readers-only` across any of the 27 supported languages, and never create kit files inside `~/oss/upstream-lib`.
3. **Excluded Mode (`~/scratch/quick-script` is under `exclude_paths = ["~/scratch"]` and has no `.maldrek.toml`):**
   - `maldrek config` reports `mode = "excluded"`.
   - Global workflow automation stays silent, and `maldrek doctor` skips `disk_space`, `specialists`, `repo_sync`, `canonical_rules`, `git_hygiene`, `tests_parity`, `nits_hygiene`, `findings_hygiene`, `state_disk_usage`, and `git_worktrees` cleanly (`PASS`).

---

## 5. Opt-In Gates Deep Dive

### `bar.real_cases_only` (Default: `false`)

An anti-bloat, anti-loop evidence gate for domain edge cases.

- **Turn ON (`true`)** for external-world, real-data, or integration-heavy domains where speculative edge cases are practically unbounded: financial/billing/tax engines, ETL pipelines, scrapers, third-party API integrations, or compliance-heavy systems.
- **Leave OFF (`false`, default)** for general-purpose libraries, CLIs, compilers, developer tools, and standard CRUD/web apps where standard boundary tests (empty input, negative numbers, cyclic symlinks, zero-state UI) should not require a historical external citation.
- **Citation rule when `true`:** Every domain edge case in code, tests, or review findings must cite one verified real-world instance—**(1) entity/subject, (2) exact dates, (3) primary or credible source** (filing, exchange notice, vendor spec, news report, or post-mortem). Record it **once**: beside the pinning test in `docs.tests` when `bar.require_tests_doc_parity = true`, or in the pinning test's docstring/comment when `bar.require_tests_doc_parity = false`.
- **Deterministic findings ledger enforcement (`Project Mode`):** When `bar.real_cases_only = true`, `maldrek findings record` requires structured date-and-source provenance for active non-dropped findings (pass `--real-case "<entity> <YYYY-MM-DD> <source>"` or satisfy both in `--summary`; validated before prefixing so a date-only `--real-case` cannot bypass the check), and `findings_hygiene` (`check-bar`, `sweep-prep`, `doctor`, `hooks run pre-commit`, `hooks run pre-push`) flags active non-dropped findings missing provenance via `missing_real_case_provenance` (honoring `workflow.findings_hygiene_mode`). Core safety/security findings (`Bar #3`/`Safety`/`Security`, `SEC`/`SECURITY` IDs) and explicit `docs.intent` guard references (`--guard-invariant "<ref>"`) are structurally exempt, and `Dropped` rows and `## Completed Branches` historical rows are never flagged.
- **Never cuts safety/intent guards:** Core security, auth, isolation, halts, cutoffs, caps, and `docs.intent` invariants are never "hypothetical cases" and are never removed under this gate.

### `docs.nits_dir` (Default: `"docs/nits"`)

Out-of-bar notes (wording polish, style, speculative coverage edges, optional refactors, DX tweaks) are **not** findings and never block merges.

- **Categorized files only:** Log nits in separate per-category files under `<nits_dir>/<category>.md` (for example `style.md`, `wording.md`, `coverage.md`, `refactor.md`, `dx.md`)—**never** one giant `nits.md`.
- **Statuses & schedule:** Mark entries `Open`, `Done`, or `Wontfix`; address them strictly on the owner's schedule.
- **Sweep exemption & disabling:** `docs.nits_dir` is included in default `bar.exempt_review_files`. Set `docs.nits_dir = ""` (or pass `--nits-dir ""` to `init`) to disable it completely. If your `.maldrek.toml` explicitly lists `bar.exempt_review_files` and you manually rename or disable `docs.nits_dir`, update `bar.exempt_review_files` to match.
- **Logging, resolving, linting, listing, & archiving:** Use [`maldrek nits {add, resolve, lint, archive, list}`](#8-maldrek-nits-add-resolve-lint-archive-list) to deterministically append GFM-escaped, timestamped nits with default open-row deduplication (`nits add`, with `--allow-duplicate` or `--no-new-nits` during nit-clearing sweeps), atomically mark entries resolved/closed (`nits resolve`), audit structural table hygiene (`nits lint [--strict]`), inspect active/archived/unlinked nit counts by category (`nits list [--unlinked]`), and move resolved/closed entries into `<nits_dir>/archive/<category>.md` (`nits archive [--category <cat>]`).

### `bar.require_tests_doc_parity` & Directory-or-File Docs

- **Opt-in enforcement:** `false` by default in `light` and `standard` (`init --scaffold-docs` omits `docs.tests` and `doctor` reports `tests_parity` `PASS` as disabled); `true` by default in `strict`. Running `maldrek check-tests` directly **always executes** even when `bar.require_tests_doc_parity = false`.
- **Supported parsers & advisory warning:** `check-tests` statically parses **27 languages** with zero code execution: **Python** (pure-Go static lexer/parser: sync/async `test_*`, `Test*`, `unittest.TestCase` / `IsolatedAsyncioTestCase` subclasses, nested classes, skipping `__test__ = False`), **JS/TS/TSX** (custom lexer for `*.test.{js,jsx,mjs,cjs,ts,tsx,mts,cts}` and `*.spec.{js,jsx,mjs,cjs,ts,tsx,mts,cts}`: `.only`/`.skip`/`.todo`/`.concurrent`/`.fails`/`.each<T>`/`.for<T>`/`.skipIf<T>`/`.runIf<T>`, `describe`-scoped duplicate disambiguation, dynamic loop counts), and **Go, Rust, Java, Kotlin, C#, Swift, PHP, Zig, C/C++, Dart, Gleam, Elixir, Scala, Ruby, Lua, Perl, Bats, PowerShell, R, VB.NET, SQL, COBOL, Terraform/OpenTofu, OPA/Rego, and Helm** (compiled Go parsers in `internal/testparsers` covering Go `Test*`/`Benchmark*`/`Fuzz*`/`Example*`, Rust attributed tests across inline `mod` scopes, JUnit/TestNG Java & Kotlin including `TestCase`/`IT`, xUnit/NUnit/MSTest C#, `XCTestCase` & Swift Testing `@Test`, PHPUnit & Pest PHP, Zig `test` blocks, GoogleTest & Catch2/doctest C/C++ including `_tests` plural filenames, Dart/Flutter `test`/`testWidgets`/`group`, Gleam Gleeunit `pub fn *_test()`, Elixir ExUnit `describe`/`test`, Scala MUnit/ScalaTest/ZIO Test/JUnit, Ruby RSpec/Minitest/Rails/InSpec, Lua busted/LuaUnit, Perl Test::More/Test2 `subtest` & Test::Class, Bats `@test`, PowerShell Pester `Describe`/`Context`/`It`, R `testthat`, VB.NET `*Test.vb`/`*Tests.vb` xUnit/NUnit/MSTest, SQL `*_test.sql`/`test_*.sql` pgTAP `CREATE FUNCTION test_*` & tSQLt `CREATE PROC[EDURE] test*`, COBOL `*_test.{cbl,cob}`/`test_*.{cbl,cob}`/`*.cut` cobolcheck `TESTSUITE`/`TESTCASE`, Terraform/OpenTofu `*.tftest.{hcl,json}`/`*.tofutest.{hcl,json}` HCL2/JSON `run` blocks, OPA/Rego `*_test.rego` Rego v0/v1 complete `test_*` rules, and Helm `*_test.{yaml,yml}` `helm-unittest` `tests:`/`it:` with `suite:` disambiguation). When zero supported-language tests are found alongside unsupported-language test files (such as Haskell `*Test.hs`/`*Spec.hs`, Clojure `*_test.clj`/`*_test.cljs`/`*_test.cljc`, F# `*Test.fs`/`*Tests.fs`, Erlang `*_SUITE.erl`/`*_tests.erl`, Julia `runtests.jl`/`*_test.jl`, Groovy/Spock `*Test.groovy`/`*Spec.groovy`, Solidity/Foundry `*.t.sol`, or GDScript `test_*.gd`/`*_test.gd` until GDScript promotes to Language #28 in `v2.2.0+` — see [`ROADMAP.md`](../ROADMAP.md)), `check-tests` and `doctor` emit an advisory `WARN` (`unsupported_lang`) listing all supported languages and recommending `bar.require_tests_doc_parity = false`.
- **Directory-or-file docs:** `docs.intent`, `docs.how_it_works`, `docs.tests`, and `docs.findings` accept either a single `.md` file or a relative directory (e.g., `docs/tests`). For directory-configured `docs.tests`, `check-tests` recursively scans contained `.md` files (skipping `README.md` and symlinks) and detects cross-file duplicates with file paths and line numbers. Under `--scaffold-docs`, directory-configured doc paths scaffold `<dir>/README.md`.
- **PR-only `docs.findings = ""` opt-out:** Teams tracking review state exclusively in GitHub/GitLab PRs can set `docs.findings = ""` to omit findings from default `bar.exempt_review_files` and skip scaffolding it.

### Multi-Developer Teams (Avoiding Doc Merge Conflicts)

Concurrent feature branches can create merge conflicts on shared single-file workflow logs—especially `docs/findings.md` (every active branch edits the top table), `docs/tests.md` (multiple branches append tests under overlapping sections), and `docs/nits/*.md` (concurrent sweeps append rows at the end of the same category table).

Initialize team repositories with `--team --update-gitattributes`:

```bash
maldrek init --team --update-gitignore --update-gitattributes --scaffold-docs
```

- **`--team` preset:** Sets directory-mode docs (`docs.intent = "docs/decisions"`, `docs.how_it_works = "docs/architecture"`, `docs.tests = "docs/tests"`), disables the shared findings log (`docs.findings = ""` so PRs hold review state), and defaults `git.delivery_mode = "pull-request"` (any individual `--docs-*` or `--delivery-mode` flag still overrides `--team`).
- **`.gitattributes` union merge (`--update-gitattributes`):** Idempotently appends `<nits_dir>/*.md merge=union` to `.gitattributes` so concurrent nit table appends merge automatically (preserving existing custom `merge` / `-merge` / `!merge` / `merge=...` drivers, `CRLF`, and POSIX modes, and skipping cleanly when `nits_dir = ""`).
- **Per-branch findings directory (`--docs-findings docs/findings`):** Teams that want committed sweep logs without conflicts can pass `--team --docs-findings docs/findings` (with `--scaffold-docs` on `standard`/`strict`, scaffolding `docs/findings/README.md` via `templates.RenderFindingsDirReadme`), write one `<branch-slug>.md` per active branch, and delete or archive that file once merged.

---

## 6. Complete CLI Reference

The `maldrek` console entry point (`maldrek --version`) exposes 20 subcommands (plus built-in Cobra `completion`). All 20 subcommands support `--json`, emitting structured JSON on success and `{"ok": false, "error": "..."}` with exit code `1` on errors.

### Upward Repository Discovery

All repo-scoped commands accept an optional repo path defaulting to `.` (`[repo]` positional argument, or `--repo <dir>` on `skills match`, `sweep-stamp`, `sweep-verify`, and `hooks` subcommands):
- **`config`, `sync`, `uninstall-repo`, `check-tests`, `check-bar`, `scaffold-ci`, `doctor`, `sweep-prep`, `sweep-stamp`, `sweep-verify`, `spec`, `workflow`, `clean`, `hooks`, and `skills` (`list [repo]`, `match --repo`)** walk upward from nested subdirectories to the nearest `.maldrek.toml`, stopping at `.git` boundaries (both `.git` directories and worktree/submodule `.git` files) so nested repos never inherit an outer repo's config. Nonexistent typo paths fail closed immediately without walking upward.
- **`init`, `nits`, and `findings`** always target the exact requested directory so nested packages can be initialized and maintained independently.

### 1. `maldrek install-global`

Install or cleanly remove global plugin assets, all 5 bundled workflow skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`), user-level harness lifecycle hooks (installed by default for detected/selected hook-capable harnesses, cleanly skipping `not_applicable` harnesses and repo-only `copilot`, and honoring `--dry-run` read-only without writing while validating existing harness hook configs/scripts fail-closed; pass `--no-hooks` to opt out), and optional global rules across coding harnesses.

| Flag | Default | Description |
| --- | --- | --- |
| `--kit-root <dir>` | auto-discovered | Explicit path to a `maldrek` root (defaults to `MALDREK_ROOT`, verified source checkout, or embedded `KitAssets` compiled into the Go binary via `embed.go`). |
| `--home <dir>` | current home | Override user home directory (sandboxed; ignores out-of-home ambient `$XDG_CONFIG_HOME` / `%APPDATA%` / `$HERMES_HOME` vars). |
| `--harnesses <id ...>` | auto-detected | Explicit harness subset (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `opencode`, `pi`, `qwen`, `deepseek`, `goose`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `roo`, `amp`, `kiro`, `factory`; comma- or space-separated). Mutually exclusive with `--all`. |
| `--all` | `false` | Install across all supported harnesses even in an empty home directory. Mutually exclusive with `--harnesses`. |
| `--mode auto\|symlink\|copy` | `auto` | `auto` uses `copy` on Windows and whenever sourcing from embedded `KitAssets` inside the standalone Go binary, and uses `symlink` with `copy` fallback for local POSIX source checkouts. Explicit `--mode symlink` is honored on POSIX source checkouts and errors with Developer Mode guidance if blocked on Windows. |
| `--with-global-rules` | `false` | Upsert managed workflow blocks into supported global harness rules files (refuses symlinked files). |
| `--no-hooks` | `false` | Skip default user-level harness lifecycle hook installation (by default, user-level hooks are installed for detected/selected hook-capable harnesses, cleanly skipping `not_applicable` harnesses and repo-only `copilot`, preserving dotfiles-symlinked parent directories under `$HOME` and `$HERMES_HOME` via `fsutil.ResolveExistingPrefix` while failing closed on `.git` control-directory targets or leaf symlinks via `fsutil.WriteFileAtomic`, and honoring `--dry-run` read-only while validating existing harness hook configs/scripts fail-closed). When `!uninstall` and Antigravity is targeted with plugin `hooks.json` present, `install-global --no-hooks` still deduplicates `~/.gemini/config/hooks.json` via `hooks.DeduplicateAntigravityUserHooks` so duplicate hooks never fire. |
| `--uninstall` | `false` | Remove only `maldrek` plugin/skills and strip managed blocks from global rules files without modifying harness settings files (deleting empty rules files; skipping symlinks; works without a local kit checkout). |
| `--dry-run` | `false` | Preview actions (including planned user-level hook installs, validating existing harness hook configs/scripts fail-closed) without filesystem writes. |
| `--json` | `false` | Emit structured JSON output. |

### 2. `maldrek init [repo]`

Initialize `.maldrek.toml`, managed harness shims, default native Git hooks (`pre-commit`, `pre-push`, `commit-msg`, when inside a git repo — preserving any custom existing hooks with a warning rather than overwriting) and repo-level harness lifecycle hooks (for explicitly specified `--harnesses` or detected installed hook-capable harnesses when `--harnesses` is omitted/`all`, cleanly skipping `not_applicable` harnesses, honoring `--dry-run` read-only while validating existing harness hook configs/scripts fail-closed, and reporting `hook_actions` alongside non-nil `warnings` surfacing preserved custom Git hooks or global-harness auto-detection warnings in `--json` output; pass `--no-hooks` to opt out), optional `.gitignore`/`.gitattributes` entries, optional starter docs, and optional GitHub Actions CI workflow. Fails closed if `.maldrek.toml` already exists unless `--force` is passed.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--profile light\|standard\|strict` | `standard` | Workflow preset. |
| `--team` | `false` | Team-friendly conflict-free doc preset (`docs/decisions`, `docs/architecture`, `docs/tests`, `docs.findings = ""`, `git.delivery_mode = "pull-request"`; explicit `--docs-*` / `--delivery-mode` flags still override). |
| `--orchestration-mode auto\|subagents\|single-agent` | from profile | Override `orchestration_mode`. |
| `--require-specialist-skills` / `--no-require-specialist-skills` | from profile | Explicitly enable or disable `require_specialist_skills`. |
| `--delivery-mode pull-request\|direct-merge` | from profile | Override `git.delivery_mode`. |
| `--require-tests-doc-parity` / `--no-require-tests-doc-parity` | from profile | Explicitly enable or disable `bar.require_tests_doc_parity`. |
| `--harnesses <id ...>` | `"all"` | Enabled harnesses (`"all"` or comma-/space-separated IDs; cannot mix `"all"` with explicit names). |
| `--antigravity-file AGENTS.md\|GEMINI.md` | `AGENTS.md` | Antigravity repo rule target file. |
| `--junie-legacy-guidelines` | `false` | Also manage `.junie/guidelines.md`. |
| `--copilot-apply-to <glob>` | `**` | `applyTo` YAML frontmatter glob for Copilot scoped instructions. |
| `--recommended-specialist-catalog <url>` | `""` | Optional specialist catalog URL (`""` disables). |
| `--real-cases-only` | from profile | Enable `bar.real_cases_only = true`. |
| `--no-security-audit` | `false` (`bar.security_audit = true`) | Write `bar.security_audit = false` in `.maldrek.toml` to disable automatic security-audit triggers and `security-audit` routing (`secret_scan` stays active). Mutually exclusive with `--detect`. |
| `--no-performance-audit` | `false` (`bar.performance_audit = true`) | Write `bar.performance_audit = false` in `.maldrek.toml` to disable automatic performance-audit triggers, `perf_prescreen`, and `performance-audit` routing. Mutually exclusive with `--detect`. |
| `--no-verifier-audit` | `false` (`bar.verifier_audit_mode = profile`) | Write `bar.verifier_audit_mode = "off"` in `.maldrek.toml` to disable automatic `verifier` triggers and routing. Mutually exclusive with `--detect`. |
| `--no-release-audit` | `false` (`bar.release_audit_mode = profile`) | Write `bar.release_audit_mode = "off"` in `.maldrek.toml` to disable automatic `release-manager` triggers and routing. Mutually exclusive with `--detect`. |
| `--no-architect-handoff` | `false` (`specialists.architect_handoff = profile`) | Write `specialists.architect_handoff = "off"` in `.maldrek.toml` to disable Architect-First Spec Handoff gates, advisories, and workflow triggers. Mutually exclusive with `--detect`. |
| `--no-hooks` | `false` | Skip default native Git hook (`pre-commit`, `pre-push`, `commit-msg`) and repo-level harness lifecycle hook installation (`init` installs both by default while preserving custom Git hooks with a warning, honoring `--dry-run` with fail-closed validation of existing harness hook configs/scripts, and emitting `hook_actions` and non-nil `warnings` in JSON). Mutually exclusive with `--detect`. |
| `--default-branch <name>` | `main` | Protected default branch name. |
| `--merge-strategy no-ff\|squash\|ff-only` | `no-ff` | Post-sweep merge strategy. |
| `--push-policy on-delivery\|every-commit` | `on-delivery` | Set `git.push_policy` (`"on-delivery"` default: commit locally during sweeps and push once at Step 6 delivery; `"every-commit"`: push on each checkpoint/fix commit). Mutually exclusive with `--detect`. |
| `--min-free-disk-gb <float>` | `5.0` | Minimum free disk space in GB (`0` disables). |
| `--disk-check-path <path>` | `""` | Optional repo-relative path for disk checks. |
| `--timezone <tz>` | `local` | `"local"` or valid IANA timezone. |
| `--clock-format 12h\|24h` | `12h` | Timestamp clock format. |
| `--docs-intent <path>` | `docs/intent.md` (`docs/decisions` with `--team`) | Relative path to intent doc file or directory. |
| `--docs-how-it-works <path>` | `docs/how-it-works.md` (`docs/architecture` with `--team`) | Relative path to architecture/decisions doc file or directory. |
| `--docs-tests <path>` | `docs/tests.md` (`docs/tests` with `--team`) | Relative path to tests parity doc file or directory. |
| `--docs-findings <path>` | `docs/findings.md` (`""` with `--team`) | Relative path to findings log file or per-branch directory (`""` disables). |
| `--nits-dir <dir>` | `docs/nits` | Categorized nits directory (`""` disables). |
| `--test-roots <dir ...>` | `tests` | Repo-relative test roots (comma- or space-separated; `"."` allowed). |
| `--scaffold-docs` | `false` | Create missing starter docs without overwriting existing ones (`light`: intent + how-it-works; `standard`/`strict`: adds findings—using per-branch `README.md` when directory-configured—plus nits README when enabled; adds tests doc only when parity is enabled). |
| `--scaffold-ci` | `false` | Also generate hardened, SHA-pinned `.github/workflows/maldrek-ci.yml` (pre-validates branch name and `.github`/`.github/workflows` symlink containment before writing `.maldrek.toml`; overwrites an existing workflow only when `--force` is also passed). |
| `--update-gitignore` | `false` | Idempotently append `.maldrek.local.toml` to `.gitignore` (preserves `CRLF` and POSIX mode; blocks symlinks). |
| `--update-gitattributes` | `false` | Idempotently append `<nits_dir>/*.md merge=union` to `.gitattributes` (preserves existing custom `merge` / `-merge` / `!merge` / `merge=...` drivers, `CRLF`, and POSIX mode; blocks symlinks/non-files/non-UTF-8; skipped when `nits_dir = ""`). |
| `--full` | `false` | Materialize all 26 omitted profile-governed keys (8 core + `hygiene.config_anti_tamper` + `bar.protected_files_mode` + 11 `[maldrek.workflow]` + 5 `[maldrek.specialists]`) plus `workflow.context_window_tokens`, `git.push_policy`, `bar.security_audit`, `bar.performance_audit`, `bar.blocked_new_globs`, `specialists.model_routing`, and `specialists.coordinator_model_routing` explicitly instead of minimal TOML (`bar.{security,performance,verifier,release}_audit_{mode,paths}`, `[maldrek.specialists].architect_handoff`, and `[maldrek.simplify]` are always emitted; personal/local `specialists.tier_map` is never emitted in `.maldrek.toml`). |
| `--force` | `false` | Overwrite an existing `.maldrek.toml`. |
| `--dry-run` | `false` | Preview actions without writing (validates existing harness hook configs/scripts fail-closed unless `--no-hooks` is passed). |
| `--detect` | `false` | Purely read-only Mode B onboarding discovery: inspects git context (default branch, commits, authors, `CODEOWNERS`, workflows, `.gitattributes`), existing config/rule files (with byte sizes and managed-marker status via `fsutil.ReadRegularUTF8Bounded`), docs, `.gitignore`, installed harnesses & specialist count, universal 27-language test roots/languages, and `detected_companion_formats` (9 companion UI/game/mobile/desktop/notebook/bundler/container format families), emitting `recommended_flags` and `recommended_command` with zero writes. Mutually exclusive with all mutating `init` flags (including `--dry-run`). |
| `--home <dir>` | current home | Override user home directory for harness and specialist skill discovery (requires `--detect`). |
| `--json` | `false` | Emit structured JSON output. |

#### Read-Only Discovery JSON Output Fields (`init --detect --json`)

`ok`, `detect` (`true`), `repo`, `is_git_repo`, `default_branch`, `commit_count`, `author_count`, `has_codeowners`, `has_workflows`, `has_gitattributes`, `team_detected`, `has_maldrek_config`, `has_local_config`, `existing_rule_files` (`[{path, bytes, has_managed_markers}]`), `has_readme`, `existing_docs` (`{intent, how_it_works, tests, findings, nits_dir}`), `gitignore_has_local_config`, `installed_harnesses`, `specialist_skill_count`, `detected_test_roots`, `detected_languages`, `detected_companion_formats`, `detected_test_files`, `unsupported_test_files`, `scan_truncated`, `recommended_profile`, `recommended_team`, `recommended_antigravity_file`, `recommended_default_branch`, `recommended_test_roots`, `recommended_flags`, `recommended_command`.

### 3. `maldrek config [repo]`

Inspect effective operating mode (`project` / `global` / `excluded`), git context, projectless state (including `external_state_dir`), resolved timezone, active user/local overrides, schema, managed-instruction drift, and legacy default `harnesses` warnings, `sync_drift` (`--json`), and per-key provenance. In Project Mode, `config` runs a read-only non-blocking drift check—listing drifted or missing managed instruction files in `sync_drift` (`--json`) and adding an actionable `maldrek sync` warning (or sync-check error detail) to `warnings` (in both table and `--json` output)—and emits a non-blocking advisory warning when `.maldrek.toml` pins a legacy default `harnesses` list (suggesting `maldrek sync --backfill-harnesses`), while always exiting `0` (skipped with empty `sync_drift` in `--json` in Global and Excluded modes).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target directory (walks upward to nearest `.maldrek.toml`). |
| `--home <dir>` | current home | Override user home directory for user-config/state resolution. |
| `--json` | `false` | Emit structured JSON payload. |

### 4. `maldrek user-config {init, path, show, backfill, set-tier}`

Manage cross-OS user-level defaults (`~/.config/maldrek/config.toml`).

- **`maldrek user-config init`**:
  - Flags: `--profile light|standard|strict` (default `standard`), `--orchestration-mode auto|subagents|single-agent`, `--require-specialist-skills` / `--no-require-specialist-skills`, `--delivery-mode pull-request|direct-merge`, `--push-policy on-delivery|every-commit` (default `on-delivery` — emits `[maldrek.git]` with `push_policy = "on-delivery"` by default, overridable via `--push-policy`), `--recommended-specialist-catalog <url>` (default `""`), `--timezone local|<IANA>` (default `local`), `--clock-format 12h|24h` (default `12h`), `--min-free-disk-gb <float>` (default `5.0`), `--tailor-missing auto|prompt|off` (default `auto`), `--architect-handoff auto|always|off` (omitted from generated user `config.toml` unless explicitly passed; effective default is profile-aware: `"off"` in `light`, `"auto"` in `standard`/`strict`), `--model-routing recommended|inherit` (default `recommended`), `--coordinator-model-routing advisory|auto|off` (default `advisory`), `--state-mode chat|external` (default `chat`), `--exclude-path <path>` (repeatable), `--home <dir>`, `--force`, `--json`.
  - Fails closed if `config.toml` already exists (unless `--force`) and always refuses symlinked targets.
- **`maldrek user-config path`**: Flags `--home <dir>`, `--json`. Prints the resolved config path (and `exists` in JSON).
- **`maldrek user-config show`**: Flags `--home <dir>`, `--json`. Validates and displays current user-level settings (including `model_routing`, `coordinator_model_routing`, and redacted `tier_map`) and any forward-compat warnings.
- **`maldrek user-config backfill`**: Flags `--home <dir>`, `--dry-run`, `--json`. Surgically backfills missing `[maldrek.git].push_policy = "on-delivery"`, `[maldrek.hygiene]` defaults (`auto_clean_on_delivery`, `receipt_ttl_days`, `update_check`, `update_check_ttl_hours`), Global Mode `[maldrek.bar]` audit controls (`security_audit_mode`, `security_audit_paths`, `performance_audit_mode`, `performance_audit_paths`, `verifier_audit_paths`, `release_audit_paths` — preserving legacy `security_audit = false` / `performance_audit = false` as `"off"`), `[maldrek.specialists]` defaults (`tailor_missing`, `min_match_score`, `ttl_days`, `installed_stale_days`, `model_routing`, `coordinator_model_routing` — placing keys cleanly above any `[maldrek.specialists.tier_map.*]` subtable and never adding repo-only `storage`/`repo_dir` or empty `tier_map` stubs), and non-profile-varying `[maldrek.simplify]` defaults — intentionally omitting the 11 profile-varying `[maldrek.workflow]` keys, `hygiene.config_anti_tamper`, `bar.protected_files_mode`, the 5 profile-varying `[maldrek.specialists]` policy keys (`require_explicit_model`, `model_floor_enforcement`, `architect_provenance`, `coordinator_ack_pause`, `subagent_authority_enforcement`), and the 5 profile-varying audit/handoff/simplify keys (`verifier_audit_mode`, `release_audit_mode`, `architect_handoff`, `auto_sweep`, `dedup_prescreen`) so user config does not override `light`/`strict` repo profiles (the 5 audit/handoff/simplify keys are backfilled in project `.maldrek.toml` by `maldrek sync --backfill-config`, while `[maldrek.workflow]` and the 5 `[maldrek.specialists]` policy keys stay omitted in shared backfill too) — and clears the legacy `v1.0.x` default `recommended_specialist_catalog` URL to `""` (preserving custom values, custom catalog URLs, comments, and `CRLF`; idempotent; validates rewritten TOML before atomic write; fails closed if `config.toml` is missing, symlinked, or uses inline tables).
- **`maldrek user-config set-tier`**: Code-First deterministic writer for personal multi-vendor `[maldrek.specialists.tier_map.<harness>]` tier and `.domains.<slug>` overrides in `~/.config/maldrek/config.toml` (never hand-edit `config.toml` or commit concrete models to `.maldrek.toml`). **Governed by repo-locked `hygiene.config_anti_tamper`:** non-`--dry-run` `user-config {init,backfill,set-tier}` and direct agent writes to `.maldrek.toml`/`.maldrek.local.toml`/user `config.toml` are owner-terminal-only pre-`allow-once` in `strict` (`"enforce"`), emit a passing non-halting warning in `standard` (`"advisory"`), and skip in `light` (`"off"`), while `--dry-run`, `show`, and `path` remain agent-allowed.
  - Flags: `--harness <id>` (required canonical harness ID from `internal/harnesses`), `--tier <lightweight|standard|flagship|frontier>` (mutually exclusive with `--domain`), `--domain <slug>` (valid domain slug for `.domains.<slug>` override; mutually exclusive with `--tier`), `--model <string>` (repeatable via `StringArrayVar` so commas/parens inside model names are never split; `1..8` entries, mutually exclusive with `--remove`), `--remove` (idempotently removes the entry and prunes now-empty `tier_map` subtables, exiting `0` with `action: "unchanged"` when already absent; mutually exclusive with `--model`), `--home <dir>`, `--dry-run`, `--json` (`ok`, `action`, `path`, `harness`, `target`, `models`, `dry_run`). Fails closed on missing `config.toml` (instructs `maldrek user-config init`), inline `tier_map = { ... }` tables, symlinks/junctions, or invalid bounds; preserves comments and `CRLF` via `fsutil.WriteFileAtomic`.

### 5. `maldrek sync [repo]`

Idempotently update managed workflow blocks, Copilot `applyTo:` frontmatter, legacy v2 artifacts (`.stewardkit.toml`, `.stewardkit.local.toml`, `.github/workflows/stewardkit-ci.yml`, `.pre-commit-config.yaml`, `.stewardkit/specialists`, renamed rule/instruction/hook files), all 13 repo-level harness hook targets, untracked `.git/hooks/*` shims (honoring `core.hooksPath` in `--check`, `--dry-run`, and live runs), and repo-stored specialist metadata (`skills.SyncRepoSpecialistsMetadata`, emitting a non-fatal warning on Gate D body drift without rolling back completed migrations) from shared `.maldrek.toml` (ignoring local and user config layers), and check canonical unmanaged rule hygiene across secondary harness instruction files (`canonical_rules`).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target directory (walks upward). |
| `--check` | `false` | Verify zero drift without writing; exits `1` on drift or errors (for CI / pre-commit). Mutually exclusive with `--backfill-harnesses` and `--backfill-config`. |
| `--strict-canonical` | `false` | Promote `canonical_rules` unmanaged-prose duplication violations in secondary harness instruction files (`CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md`, `.junie/guidelines.md`, `.cursor/rules/maldrek.mdc`, etc. — duplicate `##` headings from canonical `AGENTS.md`/`GEMINI.md` or unmanaged prose exceeding 6 non-empty lines / 500 bytes outside managed markers) from advisory `WARN` to `FAIL` (exit `1`). |
| `--backfill-harnesses` | `false` | Surgically migrate a historical or full default `harnesses` list in `.maldrek.toml` to `"all"` before syncing (preserves intentional custom subsets untouched, comments, and `CRLF`; composable with `--backfill-config`; supports `--dry-run`; mutually exclusive with `--check`). |
| `--backfill-config` | `false` | Surgically backfill missing `[maldrek.bar]` audit controls (`security_audit_mode`, `security_audit_paths`, `performance_audit_mode`, `performance_audit_paths`, `verifier_audit_mode`, `verifier_audit_paths`, `release_audit_mode`, `release_audit_paths`, preserving legacy `security_audit = false` / `performance_audit = false` as `"off"`), `[maldrek.hygiene]` defaults (`auto_clean_on_delivery`, `receipt_ttl_days`, `update_check`, `update_check_ttl_hours`), `[maldrek.specialists]` shared defaults, and profile-aware `[maldrek.simplify]` defaults, and clear the legacy default `recommended_specialist_catalog` in `.maldrek.toml` before syncing—intentionally leaving `git.push_policy`, `specialists.model_routing`, and `specialists.coordinator_model_routing` omitted in shared `.maldrek.toml` (`BackfillProjectConfigTOML`) so personal `~/.config/maldrek/config.toml` preferences are never shadowed under `profile -> user -> shared -> local` precedence (composable with `--backfill-harnesses`; preserves comments and `CRLF`; idempotent; validates rewritten TOML before atomic write; fails closed on inline tables; supports `--dry-run`; mutually exclusive with `--check`). |
| `--dry-run` | `false` | Preview planned actions without writing. |
| `--json` | `false` | Emit structured JSON output (`canonical_rules` included alongside `harnesses_backfill*`, `config_backfill*`, and optional redacted `warnings` fields when applicable). |

### 6. `maldrek uninstall-repo [repo]`

Cleanly strip managed blocks from repository harness files while preserving surrounding user content, `CRLF`/`LF` line endings, and POSIX modes; deletes kit-only files (including frontmatter-only Copilot scoped instructions files).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target directory (walks upward). |
| `--remove-config` | `false` | Also delete `.maldrek.toml` (non-`--dry-run` is governed by `hygiene.config_anti_tamper`: owner-terminal-only before `allow-once` in `strict`, passing `advisory` in `standard`, `off` in `light`). |
| `--dry-run` | `false` | Preview planned actions without writing. |
| `--json` | `false` | Emit structured JSON output. |

### 7. `maldrek check-tests [repo]`

Run static test-doc parity and universal 27-language doc-reader checks across all 27 supported languages (Python, JS/TS/TSX, Go, Rust, Java, Kotlin, C#, Swift, PHP, Zig, C/C++, Dart, Gleam, Elixir, Scala, Ruby, Lua, Perl, Bats, PowerShell, R, VB.NET, SQL, COBOL, Terraform/OpenTofu, OPA/Rego, Helm; read-only `check-tests` stays isolated from user and local configs, while `--scaffold --write` resolves user/local config to enforce Project Mode and `projectless.exclude_paths`). Doc-reader scanning flags tests reading repository Markdown docs (`README.md`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, `ACCESSIBILITY.md`, `docs/*.md`), skill/instruction files (`skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/instructions/*.md`, `.junie/guidelines.md`, `.cursor/rules/*.mdc`), or sibling test files across all 27 canonical languages via `testparsers.MatchesTestPath` (excluding self-reads and synthetic `testdata`/`fixtures`/`__fixtures__` or temp-dir fixtures). Always runs when invoked directly, even when `bar.require_tests_doc_parity = false`. Under `--json`, each `doc_readers` entry includes `file`, `test_name`, `line`, `doc_ref`, and `language`.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target directory (walks upward). |
| `--tests-doc <path>` | config or `docs/tests.md` | Override tests doc file or directory path. |
| `--test-roots <dir ...>` | config or `tests` | Override repo-relative test roots (comma- or space-separated). |
| `--ignore-globs <glob ...>` | config or `[]` | Override excluded glob patterns (comma- or space-separated). |
| `--no-doc-reader-check` | `false` | Skip universal 27-language scanning of tests for repo Markdown doc reads. Mutually exclusive with `--doc-readers-only`. |
| `--doc-readers-only` | `false` | Run only the universal 27-language doc-reader scan without requiring `.maldrek.toml` or `docs/tests.md` (ideal for Global Mode). Mutually exclusive with `--no-doc-reader-check` and `--scaffold`. |
| `--scaffold` | `false` | Emit ready-to-paste `docs/tests.md` Markdown stubs (`### <file>` + bullet entries) for missing tests in exact source-file order with zero concrete test figures. Prints raw Markdown to stdout (or `INFO` when no tests are missing) and adds `scaffold_markdown` and `missing_by_file` under `--json`; exits `0` when stubs are generated with zero `parse_errors` and `doc_readers`. Mutually exclusive with `--doc-readers-only`. |
| `--write` | `false` | Atomically splice missing test stubs under sorted `### <file>` headings in single-file `docs.tests` without modifying existing test descriptions (requires `--scaffold`; Project Mode only; resolves user/local config to enforce `projectless.exclude_paths`; refuses directory-mode `docs.tests`, `.git/*`, `.maldrek*.toml`, and `bar.protected_files`; uses `fsutil.EnsureContained` and `fsutil.WriteFileAtomicInRoot` symlink-safe writes). |
| `--prune-extra` | `false` | Also prune stale entries for deleted tests and remove empty pruned `### <file>` sections during `--scaffold --write` (requires `--scaffold --write`). |
| `--dry-run` | `false` | Preview `--scaffold --write` splice and `--prune-extra` changes without modifying `docs.tests` (requires `--scaffold --write`). |
| `--home <dir>` | current home | Override user home directory for user-config / `projectless.exclude_paths` resolution under `--scaffold --write`. |
| `--json` | `false` | Emit structured JSON output (`doc_readers` entries include `language`; `--scaffold` adds `scaffold_markdown` and `missing_by_file`, and `--write` adds the `scaffold_write` object containing splice/prune counts, lists, and rendered Markdown). |

### 8. `maldrek nits {add, resolve, lint, archive, list}`

Deterministically log categorized nits with open-row fingerprint deduplication (`add`), transition a nit row's status to `Resolved` or `Closed` atomically (`resolve`), lint categorized nits tables for structural and hygiene violations (`lint`), inspect and filter categorized nit tables (`list`), or archive resolved/closed nits out of active `<nits_dir>/<category>.md` files (`archive`). All subcommands resolve effective config (`project`, `global`, `excluded`), refuse symlinks/junctions and escaping paths via `fsutil.EnsureContained` containment checks, and operate strictly inside `<external_state_dir>/nits/` (anchored at `config.ExternalStateBase` with owner-only `0o700` directories and `0o600` files) in Global `external` mode. Mutating subcommands (`add`, `resolve`, `archive`) and `lint` fail closed in `excluded` mode and reject `--nits-dir` in Global Mode to preserve zero repo footprint (`resolve` and `archive` also fail closed in Global `chat` mode; `add` returns a rendered Markdown row with zero disk writes in `chat` mode, and `lint` skips cleanly when `workflow.findings_hygiene_mode = "off"` (`light` profile default; `"advisory"` downgrades `FAIL` to `WARN` unless `--strict` is passed), Global `chat`, or disabled `docs.nits_dir = ""`), whereas read-only `list` returns cleanly (`exists = false`) in `excluded`, Global `chat`, disabled (`docs.nits_dir = ""`), or missing-directory states. In Project Mode, `docs.nits_dir` remains locked to shared `.maldrek.toml`.

#### `maldrek nits add [repo]`

Appends a GFM-pipe-escaped, dynamically backticked, timestamped nit row to `<nits_dir>/<category>.md` in Project Mode (creating a 4-column table if the category file is absent, or preserving an existing 3-column table unless `--issue` triggers a 4-column upgrade), deduplicating matching open-row fingerprints by default (returning `deduplicated: true`, `written: false`, and `existing_id` unless `--allow-duplicate` is passed), returns a rendered Markdown row with zero disk writes in Global Mode (`chat`), or writes to `<external_state_dir>/nits/<category>.md` in Global Mode (`external`). Fails closed in `excluded` mode or when `--no-new-nits` is active.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--category <name>` | *(required)* | Nit category filename stem (lowercase `^[a-z0-9][a-z0-9_-]{0,48}$`; rejects reserved `readme`, `archive`, `nits`, and Windows reserved DOS device stems `con`, `prn`, `aux`, `nul`, `com1`–`com9`, `lpt1`–`lpt9`). |
| `--location <loc>` | *(required)* | File or symbol location for the nit (wrapped in dynamic backtick inline code span). |
| `--note <text>` | *(required)* | Concise description of the out-of-bar nit (auto-appends `(<branch>, logged <timestamp>)` or `(logged <timestamp>)` unless provenance is already present). |
| `--status <status>` | `Open` | Valid nit status (`Open`, `Resolved`/`Done`/`Fixed`/`Completed`, or `Closed`/`Wontfix`/`Dropped`). |
| `--issue <ref>` | `""` | Optional GitHub issue link or `#NN` reference (upgrades an existing 3-column table to 4 columns when supplied). |
| `--branch <name>` | auto-detected git branch | Branch name override for the logged provenance suffix. |
| `--nits-dir <dir>` | `[maldrek.docs].nits_dir` | Relative nits directory override in Project Mode (rejected in Global Mode to preserve zero repo footprint). |
| `--no-new-nits` | `false` | Fail closed when adding new nits is forbidden (e.g., during a nit-clearing pass). |
| `--allow-duplicate` | `false` | Bypass open-row fingerprint deduplication and append the nit row even if a matching open nit already exists in the category. |
| `--dry-run` | `false` | Preview without writing files. |
| `--home <dir>` | current home | Override user home directory for user-config/state resolution. |
| `--json` | `false` | Emit structured JSON output (`ok`, `category`, `file`, `status`, `issue`, `location`, `note`, `timestamp`, `rendered_row`, `created_file`, `written`, `dry_run`, `deduplicated`, `existing_id` *(omitted when not deduplicated)*, `mode`, `state_mode`). |

#### `maldrek nits resolve <id> [repo]`

Deterministically marks a matching nit row `Resolved` (default) or `Closed` atomically via `fsutil.WriteFileAtomicInRoot` while preserving surrounding prose, comments, and other table rows verbatim. Matches by explicit `ID` cell (case-insensitive), full 16-hex-char fingerprint, or unambiguous 6–16-char hex fingerprint prefix across all active `<nits_dir>/*.md` files (or a single `--category` when supplied), failing closed on ambiguous or not-found targets, invalid statuses (`Open` or unrecognized strings), invalid issue references, `excluded` mode, Global `chat` mode, or symlinks/junctions. Upgrades a 3-column table to 4 columns automatically when `--issue` is supplied.

| Flag | Default | Description |
| --- | --- | --- |
| `<id>` | *(required positional)* | Explicit nit ID, full 16-hex-char fingerprint, or unambiguous 6–16-char hex fingerprint prefix. |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--category <name>` | `""` | Optional category filename stem to disambiguate or scope lookup to one active `<nits_dir>/<category>.md` file. |
| `--status <Resolved\|Closed>` | `Resolved` | Terminal resolution status (`Resolved` or `Closed`; rejects `Open` or unrecognized statuses fail-closed). |
| `--issue <ref>` | `""` | Optional GitHub `#NN` or issue URL link update (upgrades 3-column tables to 4 columns). |
| `--note <text>` | `""` | Optional resolution note suffix appended to the nit's Note cell. |
| `--nits-dir <dir>` | `[maldrek.docs].nits_dir` | Relative nits directory override in Project Mode (rejected in Global Mode). |
| `--dry-run` | `false` | Preview the resolved row without writing files. |
| `--home <dir>` | current home | Override user home directory for user-config/external-state resolution. |
| `--json` | `false` | Emit structured JSON output (`ok`, `id`, `category`, `file`, `line`, `old_status`, `status`, `issue`, `location`, `note`, `rendered_row`, `written`, `dry_run`, `mode`, `state_mode`). |

#### `maldrek nits lint [repo]`

Audits `<nits_dir>` across Project Mode and Global Mode `external` for structural and hygiene violations via `nits.LintNits` (skips cleanly with `ok: true, skipped: true` when `workflow.findings_hygiene_mode = "off"` — `light` profile default; `"advisory"` downgrades `FAIL` to `WARN` unless `--strict` is passed — Global `chat` mode, or when `docs.nits_dir = ""`; fails closed in `excluded` mode or on symlinks/junctions). Reports `monolithic_nits_file` (`nits.md`, `docs/nits.md`, or `<nits_dir>.md` alongside categorized `<nits_dir>`), `missing_table` (non-empty category file lacking a valid table), `malformed_row` (truncated/non-pipe rows without halting parsing), `unknown_status` (unrecognized status cells), and `duplicate_id` (case-insensitive duplicate explicit IDs across active files) as `FAIL`, and reports `duplicate_open_fingerprint` (two or more open rows sharing a category fingerprint) and `exempt_review_files_drift` (Project Mode `docs.nits_dir` or `docs.findings` missing from `bar.exempt_review_files`) as advisory `WARN` by default or `FAIL` under `--strict`.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--strict` | `false` | Promote advisory hygiene warnings (`duplicate_open_fingerprint`, `exempt_review_files_drift`) from `WARN` to `FAIL` (exit `1`). |
| `--nits-dir <dir>` | `[maldrek.docs].nits_dir` | Relative nits directory override in Project Mode (rejected in Global Mode). |
| `--home <dir>` | current home | Override user home directory for user-config/external-state resolution. |
| `--json` | `false` | Emit structured JSON output (`ok`, `mode`, `state_mode`, `nits_dir`, `strict`, `skipped`, `detail`, `scan` (`files_scanned`, `total_rows`, `open_rows`, `resolved_rows`, `unknown_status_count`, `unknown_rows`, `malformed_rows`, `missing_table_files`, `duplicate_ids`, `duplicate_open_fingerprints`), `issues` (`[{severity, code, file, line, detail}]`)). |

#### `maldrek nits archive [repo]`

Moves `Resolved` / `Done` / `Fixed` / `Completed` and `Closed (by design)` / `Wontfix` / `Dropped` rows from active `<nits_dir>/<category>.md` tables into `<nits_dir>/archive/<category>.md` (deduplicating by issue number or fingerprint while keeping headers, `Open`, and unknown-status rows intact). Fails closed in `excluded` mode and Global `chat` mode (never modifying repo files), rejects `--nits-dir` in Global Mode, and archives inside `<external_state_dir>/nits/` in Global `external` mode.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory. |
| `--category <name>` | `""` | Optional single validated category filename stem to archive without touching other category files. |
| `--nits-dir <dir>` | `[maldrek.docs].nits_dir` | Relative nits directory override in Project Mode (rejected in Global Mode). |
| `--dry-run` | `false` | Preview archive counts without writing files. |
| `--home <dir>` | current home | Override user home directory for user-config and external state resolution. |
| `--json` | `false` | Emit structured JSON output. |

#### `maldrek nits list [repo]`

Deterministically discovers, parses, filters, and counts categorized nits across active `<nits_dir>/<category>.md` tables (and optional `<nits_dir>/archive/*.md` tables when `--include-archive` is passed) with `fsutil.EnsureContained` containment and symlink/junction refusal. Returns cleanly with `exists = false` and zero counts in `excluded` mode, Global `chat` mode, when `docs.nits_dir = ""`, or when the nits directory does not exist yet.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--status all\|open\|resolved` | `all` | Filter returned nit `items` by status (`total_count`, `open_count`, `resolved_count`, `archived_count`, and `by_category` still summarize all scanned rows). |
| `--category <name>` | `""` | Filter nits to a single validated category filename stem (lowercase `^[a-z0-9][a-z0-9_-]{0,48}$`, rejecting reserved stems). |
| `--unlinked` | `false` | Return only open nit items that have no linked GitHub issue number. |
| `--nits-dir <dir>` | `[maldrek.docs].nits_dir` | Contained repo-relative nits directory override. |
| `--include-archive` | `false` | Also include `<nits_dir>/archive/*.md` files. |
| `--home <dir>` | current home | Override user home directory for user-config and external state resolution. |
| `--json` | `false` | Emit structured JSON output (`ok`, `mode`, `state_mode`, `nits_dir`, `exists`, `status_filter`, `category_filter`, `include_archive`, `unlinked_only` *(omitted when false)*, `total_count`, `open_count`, `resolved_count`, `archived_count`, `by_category`, `items` (`[{id?, fingerprint?, category, file, archived, status, is_resolved, issue, location, note}]`)). |

### 9. `maldrek doctor [repo]`

Run full environment, manifest, install, config, sync, git hygiene, test-parity, and nits-hygiene diagnostics.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target directory (walks upward). |
| `--kit-root <dir>` | auto-discovered | Explicit `maldrek` root directory. |
| `--home <dir>` | current home | Override user home directory. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored-specialist cache root directory. |
| `--min-free-disk-gb <float>` (`--min-free-gb`) | config (`5.0`) | Override `hygiene.min_free_disk_gb` threshold (`0` disables). |
| `--allow-missing-specialists` | `false` | Downgrade `specialists` `FAIL` to `WARN` when `require_specialist_skills = true` (for headless CI runners). |
| `--json` | `false` | Emit structured JSON output. |

#### Exit Codes

- **`0`**: All checks returned `PASS` or advisory `WARN`.
- **`1`**: At least one check returned `FAIL` (or a fatal `ConfigError` / invalid path occurred).

#### All 16 Base Diagnostics (+ Conditional `schema_version`, `config_backfill`, `workflow`, `non_convergence`, `update_available`, & `scaffold_ci_drift`)

| # | Check | Status Semantics |
| --- | --- | --- |
| 1 | `runtime` | `PASS` reporting compiled `maldrek` binary version, Go runtime version, and `GOOS/GOARCH` platform. |
| 2 | `disk_space` | `PASS` when disabled (`0`) or free space meets threshold; honors configured `disk_check_path` directly (repo-relative or external host path); `FAIL` when below threshold, invalid override, missing path, or OS/IO error. |
| 3 | `kit_manifests` | Validates `plugin.json`, `.claude-plugin/plugin.json` (with version alignment against `plugin.json`), `.claude-plugin/marketplace.json` (when present or in a source checkout: required `name`, `owner.name`, `metadata.version`, and non-empty `plugins` with version alignment and contained relative `source`), `rules/AGENTS.md` (no frontmatter, `<= 24,000` bytes), and all 5 bundled `skills/*/SKILL.md` workflow skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify` — enforcing strict `{name, description}` frontmatter and the 4 canonical Odysseus H2 headings `## When to use`, `## Procedure`, `## Pitfalls`, `## Verification` once in exact order outside fenced code blocks; `WARN` if kit root not found; `FAIL` on schema/UTF-8/read errors). |
| 4 | `global_install` | Checks per-root completeness and content freshness across all supported harnesses, byte-comparing every installed plugin asset (`plugin.json`, `.claude-plugin/plugin.json`, `rules/AGENTS.md`, `assets/logo.svg`, `hooks.json`, `hooks/hooks.json`, and `skills/<name>/SKILL.md`) against `kitRoot` (`PASS` when complete, byte-identical, and free of broken symlinks; `WARN` when uninstalled, partial, or stale with drifted files listed and `"run 'maldrek install-global' to refresh"`; `FAIL` on broken symlinks). |
| 5 | `specialists` | Checks specialist readiness across all 3 tiers (`installed` user-level skills, Project-only `repo` `fresh`/`stale`/`invalid` counts—never inspected in Global Mode—and external `cache` `fresh`/`stale`/`invalid` counts) plus `tailor_missing`, `architect_handoff`, effective `storage`, and `model_routing`/`coordinator_model_routing`/`tier_map` harness summary reporting. `PASS` (`skipped`) in `excluded` mode or when effective `orchestration_mode = "single-agent"` (including via `.maldrek.local.toml` on a `strict` repo). When `tailor_missing != "off"` (default `"auto"` or `"prompt"`): `PASS` even with zero user-installed skills when all tiers are healthy; advisory `WARN` when any repo or cached tailored specialist is stale or invalid, when any repo specialist is missing `recommended_model_tier`/`recommended_effort` (directing to `maldrek skills sync-metadata`), or when installed global skills exceed `specialists.installed_stale_days` (`> 0`). When `tailor_missing = "off"` (legacy mode): `PASS` when at least one user-installed or fresh repo specialist exists (`WARN` if stale/invalid/aged advisories exist), or when `require_specialist_skills = false` and `recommended_specialist_catalog = ""`; `FAIL` when `require_specialist_skills = true` and zero user-installed or fresh repo specialists exist (downgraded to `WARN` under `--allow-missing-specialists`, suggesting `tailor_missing = 'auto'`, `orchestration_mode = 'single-agent'` in `.maldrek.local.toml`, or `--allow-missing-specialists`); advisory `WARN` with catalog URL when `require_specialist_skills = false` and none found. |
| 6 | `user_config` | Validates user-level `config.toml` (`PASS` when absent—including broken symlinks via `os.Stat`—or valid with mode shown; `FAIL` on malformed TOML, repo-only/unknown keys, invalid values, directories, or cyclic symlinks). |
| 7 | `local_config` | Validates the loaded local override file independently using its exact filename (`.maldrek.local.toml` or `.stewardkit.local.toml`; `PASS` listing active or inactive-valid overrides, or none; `FAIL` on locked keys/tables, unknown keys, invalid values, malformed TOML, or bad symlinks). |
| 8 | `legacy_migration` | Unconditional base check auditing all 13 legacy `stewardkit` (`v2.x`) surfaces via `DoctorOptions.LegacyHooksChecker` and repo inspection (distinguishing `maldrek sync` auto-migration from manual migration): `.stewardkit.toml` plus legacy headers/values in already-renamed `.maldrek.toml`, `.stewardkit/specialists`, `.stewardkit.local.toml` plus legacy headers in already-renamed `.maldrek.local.toml`, `.github/workflows/stewardkit-ci.yml` (reporting custom non-scaffolded workflows in a separate manual-migration bucket rather than `maldrek sync`), `.pre-commit-config.yaml`, renamed artifacts/legacy rule markers across `harnesses.AllRepoRuleCandidates()` plus custom `harnesses.RepoManagedTargets(cfg)` paths/v2 Copilot description/`.cursor/rules/maldrek.mdc` managed-block legacy tokens, deduplicated hook paths across all 13 repo harness hook files, untracked `.git/hooks/*` (formatted as `.git/hooks/<name>`), `.gitignore` (`.stewardkit.local.toml`), `.gitattributes` (legacy StewardKit comment), read-only Project Mode legacy doc/nit/findings/`README.md`/unmanaged-rule audit (`installer.FindLegacyDocReferences`, skipping `archive/`, `CHANGELOG.md`, Global Mode, and Maldrek's own kit source repo, advising substantive manual audit rather than blind name-swapping), user-level artifacts plus Claude Code `stewardkit@stewardkit`, and repo-stored specialist Markdown bodies containing exact legacy tokens (`PASS` when clean; `WARN` with concrete commands or manual-migration guidance for each remaining surface). |
| * | `schema_version` *(conditional)* | Emitted only as an advisory `WARN` when `.maldrek.toml` or user `config.toml` declares `schema_version > 1` with ignored future keys/tables. |
| * | `config_backfill` *(conditional)* | Emitted only as an advisory `WARN` when `.maldrek.toml` (Project Mode) is missing `[maldrek.bar]` audit controls (`security_audit_mode`, `security_audit_paths`, `performance_audit_mode`, `performance_audit_paths`, `verifier_audit_mode`, `verifier_audit_paths`, `release_audit_mode`, `release_audit_paths`), `[maldrek.hygiene]` defaults (`auto_clean_on_delivery`, `receipt_ttl_days`, `update_check`, `update_check_ttl_hours`), `[maldrek.specialists]` (including profile-aware `architect_handoff`), and/or `[maldrek.simplify]` defaults (including missing `[maldrek.simplify].auto_sweep` in upgraded `v1.2.x` configs, while intentionally leaving `git.push_policy`, `specialists.model_routing`, and `specialists.coordinator_model_routing` omitted in shared `.maldrek.toml`) or when a loaded `~/.config/maldrek/config.toml` is missing `[maldrek.git].push_policy`, `[maldrek.hygiene]` defaults (`auto_clean_on_delivery`, `receipt_ttl_days`, `update_check`, `update_check_ttl_hours`), non-profile-varying `[maldrek.bar]` audit controls, non-profile-varying `[maldrek.specialists]` defaults (`tailor_missing`, `min_match_score`, `ttl_days`, `installed_stale_days`, `model_routing`, `coordinator_model_routing`), and/or non-profile-varying `[maldrek.simplify]` defaults (`min_lines`, `test_min_lines`, `min_tokens`, `ignore_globs`) — intentionally omitting the 11 profile-varying `[maldrek.workflow]` keys, `hygiene.config_anti_tamper`, `bar.protected_files_mode`, the 5 profile-varying `[maldrek.specialists]` policy keys (`require_explicit_model`, `model_floor_enforcement`, `architect_provenance`, `coordinator_ack_pause`, `subagent_authority_enforcement`), and the 5 profile-varying audit/handoff/simplify keys (`verifier_audit_mode`, `release_audit_mode`, `architect_handoff`, `auto_sweep`, `dedup_prescreen`) from user `config.toml` — or either config still pins the legacy `recommended_specialist_catalog` default—naming the missing section(s)/key(s) and pointing to `maldrek sync --backfill-config` and/or `maldrek user-config backfill` (omitted once backfilled or in `excluded` mode). |
| 9 | `repo_sync` | `PASS` (`skipped`) in `global` and `excluded` modes; in `project` mode runs `installer.SyncRepo` in check-only mode on shared config (`FAIL` on config error, drift, marker error, symlink, non-UTF-8, or `24,000`-byte cap). |
| 10 | `canonical_rules` | `PASS` (`skipped`) in `global`, `excluded`, or invalid-project-config modes; in `project` mode verifies unmanaged project rules live in one canonical file (`AGENTS.md`, or `GEMINI.md` for Antigravity-only repos) and are not duplicated across secondary harness instruction files (`CLAUDE.md`, `GEMINI.md`, Copilot instructions, `.junie/guidelines.md`, `.cursor/rules/maldrek.mdc`, etc.), emitting advisory `WARN` when any secondary file duplicates a canonical `##` heading or exceeds 6 non-empty lines / 500 bytes of unmanaged prose outside managed markers (`FAIL` on symlinks, escapes, or read errors; promote duplication warnings to `FAIL` via `maldrek sync --check --strict-canonical`). |
| 11 | `git_hygiene` | `PASS` (`skipped`) in `excluded` mode and on non-git folders in `global` mode (`WARN` on non-git in `project` mode). `FAIL` if a `blocked_staged_globs` file is staged (`ACMR`) or `.maldrek.local.toml` is tracked in git; `WARN` if an existing `.maldrek.local.toml` is unignored or the working tree is dirty on `git.default_branch`. |
| 12 | `tests_parity` | `PASS` (`skipped`) in `global`/`excluded` modes or when `bar.require_tests_doc_parity = false`. When enabled in `project` mode: `PASS` on 1:1 parity, `WARN` when tests doc is missing or `unsupported_lang` detected, `FAIL` on symlinks, parity gaps, parse errors, or doc-reader violations. |
| 13 | `nits_hygiene` *(project mode, when `docs.nits_dir` enabled)* | Runs `nits.LintNits` alongside `<nits_dir>` / `<nits_dir>/archive` symlink containment checks: returns `PASS` when `<nits_dir>` does not exist yet (or skipped when `workflow.findings_hygiene_mode = "off"`, the `light` profile default; `"advisory"` downgrades `FAIL` to `WARN` unless `--strict` is passed) or all active files are clean with resolved/closed nit count `< 10` (`NitsArchiveWarnThreshold`); `FAIL` on monolithic nits files (`nits.md`, `docs/nits.md`, `<nits_dir>.md`), non-empty category files missing a valid nits table (`missing_table`), malformed/truncated table rows (`malformed_row`), unrecognized statuses (`unknown_status`), duplicate explicit IDs (`duplicate_id`), symlinks, escapes, non-directory archive paths, or encoding/read errors; advisory `WARN` on duplicate open fingerprints (`duplicate_open_fingerprint`), `exempt_review_files_drift`, or `>= 10` resolved/closed rows (suggesting `maldrek nits archive`). |
| 14 | `findings_hygiene` *(when shared config is valid; Project Mode and Global Mode `external`)* | Validates structural integrity of the active findings ledger across Project Mode (when `docs.findings` is enabled) and Global Mode `external` (`projectless.state_mode = "external"`): checks duplicate IDs, unrecognized statuses, malformed table rows, mixed active branches, missing drop reasons, deleted committed `Dropped` rows, active non-dropped findings missing `bar.real_cases_only` provenance when `bar.real_cases_only = true` in Project Mode, and (in single-file ledgers) fails closed whenever a branch stamped `Completed` retains uncleared non-dropped active rows (`PASS` when clean, skipped when `workflow.findings_hygiene_mode = "off"` — `light` profile default — or in `excluded` / Global `chat` / disabled `docs.findings = ""`, or when ledger does not exist yet; `FAIL` on integrity violations, symlinks, escapes, or read errors). |
| 15 | `state_disk_usage` *(advisory-only)* | Measures external per-repo state subdirectories (`sweeps/`, `specs/`, `workflow/`, `compaction/`, `protected/`) and the tailored cache directory using bounded, symlink-safe pure-FS byte sizing (`fsutil.DirSizeNoFollow`), and when external state or tailored cache is non-empty evaluates prunable totals via dry-run `hygiene.Clean` (`hygiene.InspectStateDiskUsage`, zero git subprocesses when empty). Returns `PASS` when `prunable == 0` (or skipped cleanly in `excluded` mode), and advisory `WARN` when prunable items exist with `"run 'maldrek clean --dry-run'"` hint. Never returns `FAIL`. |
| 16 | `git_worktrees` *(advisory-only)* | Inspects linked git worktrees pure-FS (`gitutil.ListLinkedWorktreesPureFS`, zero git subprocesses) without modifying or deleting worktrees. Returns `PASS` when clean or non-git/excluded, and advisory `WARN` when stale/missing/malformed linked worktrees are detected (suggesting `git worktree list` / `git worktree prune`). Never returns `FAIL`. |
| * | `workflow` *(emitted when shared config is valid and `mode != "excluded"`)* | `PASS` (`skipped`) when `workflow.state_machine = "off"` or non-git; `PASS` when active or absent (`no active branch workflow` or `phase=<P> commit_status=<S> plan_mode=<M>`); `WARN` on detached `HEAD` or live Git drift (`phase=<P> commit_status=<S> drift=<reason>`); `FAIL` on fatal git inspection errors or invalid/corrupt workflow state. |
| * | `non_convergence` *(conditional, emitted after `findings_hygiene` when triggered)* | Honors `workflow.non_convergence_mode` (decoupled from `workflow.findings_hygiene_mode`): skipped/omitted cleanly when `"off"` (`light` default) or when clean, and emits a non-blocking advisory `WARN` on 2+ consecutive review rounds touching the same file under `"advisory"` or `"enforce"` (kept non-blocking in `doctor`/`check-bar` for CI while `sweep-prep` fails closed under `"enforce"` unless `--ack-non-convergence` is passed and warns under `"advisory"`). |
| * | `update_available` *(conditional, advisory-only)* | Runs a non-blocking, cached (`1500ms` timeout / `64 KiB` body cap) GitHub Releases check against `mitchell-abbott/maldrek` when `hygiene.update_check = true`, `hygiene.update_check_ttl_hours > 0`, `MALDREK_NO_UPDATE_CHECK` and `CI` are unset/falsy, and the running binary is a SemVer build (not `dev`/non-SemVer; remote draft/prerelease tags are ignored). **Omitted completely** when up-to-date, offline, skipped, disabled, or `dev`; emits an advisory `WARN` with an install-method-aware upgrade hint only when a newer stable SemVer release is detected. Never returns `FAIL`. |
| * | `scaffold_ci_drift` *(optional, Project Mode when committed `.github/workflows/maldrek-*.yml` or legacy scaffolded `.github/workflows/stewardkit-ci.yml` exist)* | Emits `PASS` when committed `.github/workflows/maldrek-*.yml` workflows match `.maldrek.toml` and a non-blocking advisory `WARN` on drift or when a legacy scaffolded `.github/workflows/stewardkit-ci.yml` remains (`maldrek scaffold-ci --check` / `maldrek sync`; omitted when neither scaffolded workflow exists). |

### 10. `maldrek sweep-prep [repo]`

Run pre-sweep verification gates (including folded `check-bar` `protected_files`, `blocked_new_globs`, `no_test_figures_in_docs`, `specialist_generated_at`, `repo_specialists_fresh`, and `intent_propagation` plus diff-scoped static pre-screens `secret_scan`, `python_compat`, advisory `perf_prescreen`, and advisory `dedup_prescreen`), detect security-sensitive surfaces (`security_audit_required`, honoring `bar.security_audit`, tri-state `bar.security_audit_mode`, `bar.security_audit_paths`, deleted `-` diff-line `removed_safety_guard` scanning, and `--force-security-audit`), performance-sensitive surfaces (`performance_audit_required` via `skills.DetectPerformanceSurfaces`, `bar.performance_audit_paths`, and `perf_prescreen` advisory `WARN` escalation—never `dedup_prescreen`—honoring `bar.performance_audit`, tri-state `bar.performance_audit_mode`, and `--force-performance-audit`), verifier surfaces (`verifier_audit_required`, honoring `bar.verifier_audit_mode`, `bar.verifier_audit_paths`, and `--force-verifier-audit`), release surfaces (`release_audit_required`, honoring `bar.release_audit_mode`, `bar.release_audit_paths`, and `--force-release-audit`), and automatic diff-scoped simplification candidates (`simplify_enabled`, `simplify_required`, `simplify_triggers`, `## Simplification Trigger` + candidates + guardrails, and 4-tier `refactoring` specialist routing whenever `[maldrek.simplify].auto_sweep = true` and candidates are detected, without requiring Owner Plan Check-In; explicit `--simplify` overrides `auto_sweep = false`), compute `non_exempt_tree_hash` and `required_review_passes`, render `## Required Review Passes` near the top of the bundle, and record a zero-footprint external pending sweep receipt on clean trees (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/sweeps/<tree-hash>.json` on POSIX or `%LOCALAPPDATA%\maldrek\repos\<repo-id>\sweeps\<tree-hash>.json` on Windows, respecting `--home` and preserving any existing valid stamps for the same hash while never writing a receipt when dirty), redact any matched secrets across rendered handoff bundles while embedding a `## Static Pre-Screens` summary, bundle `(b)` interaction-surface references alongside embedded `## Live Repo-Context Packet`, `## Per-Task Focus Overlay`, 4-tier `## Recommended Specialist Bindings` (with a `Source` column), and `## Tailored Specialist Actions` (omitted under `--no-skills` or zero-change exit), optionally include a Round 2+ `--prev-sha` incremental diff, a Round 2+ `--pre-commit` fix-verification handoff (uncommitted tracked/staged/untracked diff + `## Prior Findings Regression Checklist` + `triage`-first specialist routing), explicit Tier 2 lossless simplification & deduplication analysis (`--simplify [repeatable --scope <path> | --baseline]` across 4 deterministic detectors with `refactoring` + `triage` 4-tier routing), opt-in `--run-tests` capture, or deterministic whole-repo baseline subsystem chunking (`--baseline [--max-bytes <N>]`), and generate a self-contained Frozen Review Handoff Bundle (or Pre-Commit Fix-Verification / Scoped Simplification & Refactoring / Baseline Whole-Repo Sweep Bundle) Markdown document across Project Mode and zero-footprint Global Mode (excluding `bar.exempt_review_files` via literal pathspecs with boundary-safe rename handling, detecting exempt-only zero-change exits, embedding the explicit `.git/` guardrail banner, and escaping embedded backtick fences dynamically). Fails closed in `excluded` mode, on non-git directories, on nonexistent paths, or (outside `--pre-commit`) on unborn `HEAD`.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (walks upward; scopes diff and `git grep` to package subdir in monorepos). |
| `--base <ref>` | configured `git.default_branch` | Base git ref to diff against (inferred in Global Mode; under `--baseline` and `--pre-commit`, forwarded to folded `protected_files`, `blocked_new_globs`, `specialist_generated_at`, and `intent_propagation` validation; rejects empty, leading-`-`, whitespace, or control-char refs). |
| `--baseline` | `false` | Partition tracked non-exempt files (`git ls-files --stage -z`, excluding `bar.exempt_review_files` and `tests.ignore_globs`, never excluding `.maldrek.toml` / `.maldrek.local.toml`, flagging git `120000` symlinks and working-tree symlinks/junctions without following them) into deterministic byte-budgeted subsystem chunks paired with per-chunk security and performance triggers (honoring `bar.security_audit` and `bar.performance_audit`) and matched specialist bindings. Composes with `--simplify` for whole-repo simplification analysis (`simplify_scope = "baseline"`, `owner_checkin_required = true`) and supports `--base <ref>` (forwarded to folded `protected_files` and `blocked_new_globs` validation); mutually exclusive with `--scope`, `--pre-commit`, `--prev-sha`, `--grep`, `--no-auto-refs`, `--no-prescreens`, `--force-verifier-audit`, `--force-release-audit`, `--arch-spec`, and `--no-arch-spec`. |
| `--max-bytes <int>` | `100000` | Maximum byte budget per `--baseline` chunk or direct unclamped positive integer override for diff-sweep `multi_lane_partition` (derived `tokens / 2` budgets are clamped to `16,000–250,000` B; single files exceeding `--max-bytes` are isolated with `oversized: true`). Mutually exclusive with `--unfreeze`, `--pre-commit`, and `--scope`. |
| `--context-tokens <int>` | `200000` | Effective context-window token budget scaling diff-sweep `multi_lane_partition` thresholds (positive integer; overrides `MALDREK_CONTEXT_TOKENS` and `workflow.context_window_tokens`). Mutually exclusive with `--unfreeze`, `--pre-commit`, `--baseline`, and `--scope`. |
| `--prev-sha <sha>` | none | Prior review checkpoint commit/ref; embeds an exempt-filtered `## Incremental Fix Diff` (`<prev-sha>..HEAD`) alongside the full branch diff for Round 2+ re-reviews. Mutually exclusive with `--baseline`, `--pre-commit`, `--scope`, and `--unfreeze`. |
| `--pre-commit` | `false` | Generate a `# Pre-Commit Fix-Verification Handoff Bundle` for Round 2+ pre-commit fix-verification triage from uncommitted tracked, staged, and bounded untracked regular text files (excluding `bar.exempt_review_files` and `git.blocked_staged_globs`; supports unborn `HEAD`), with unconditional secret redaction, folded Bar gates + static pre-screens, working-tree interaction refs, auto-extracted `## Prior Findings Regression Checklist` (`prior_findings` check), deterministic `## Mandatory Sibling-Class Verification Gate` (listing touched directories and their sibling files alongside the fail-closed rejection rule requiring a complete `Sibling-Class Coverage Table`), `## Spec & Skill-Contract Drift Alert` (triggered when uncommitted changes touch `.maldrek.toml`, `docs.intent`, canonical harness rule files from `harnesses.AllRepoRuleCandidates()`, any `SKILL.md` file, or `bar.protected_files` — requiring `FAIL` if any documented CLI command or skill workflow was disabled or downgraded without explicit owner approval), and `triage`-prioritized specialist routing (`Single-Agent Triage Hat` guidance in `single-agent` mode). Mutually exclusive with `--baseline`, `--prev-sha`, and `--simplify`. |
| `--simplify` | `false` | Explicitly run Maldrek's Tier 2 deterministic multi-language simplification & deduplication analyzer (overriding `simplify.auto_sweep = false` on diff sweeps and powering on-demand scoped/baseline sweeps via the 5th bundled skill `skills/maldrek-simplify/SKILL.md`; maintains full 27-language and 9-companion-format parity across Detectors 1–4 via `SimplifyLanguageRegistry` and `SimplifyCompanionRegistry` in `internal/simplify/registry.go`, declaring explicit `not_applicable` rationales only for declarative/markup/data DSLs and locked in CI by `TestUniversalLanguageParityContract`) across 4 detectors (`clone_clusters`, `complexity_hotspots`, `unused_helper_candidates` with `verify_before_deleting: true` and an explicit dynamic-caller verification note, and `redundancy_patterns`), render `## Simplification & Deduplication Candidates` and `## Lossless Simplification Guardrails`, and route `refactoring` (backed by the embedded `refactoring` blueprint and validated showcase `.maldrek/specialists/refactoring/SKILL.md`) + `triage` specialists through 4-tier precedence (`triage` omitted when `workflow.independent_triage = false` — `light` profile default — or `orchestration_mode = "single-agent"`). Supports 3 scopes: default branch `diff` (`owner_checkin_required = false`), explicit `paths` via `--scope` (`owner_checkin_required = true`), and whole-repo `baseline` via `--simplify --baseline` (`owner_checkin_required = true`). Honors `[maldrek.simplify].*` and `bar.exempt_review_files`, redacts secrets unconditionally across Markdown and JSON, is mutually exclusive with `--pre-commit`, and fails closed in `excluded` mode. |
| `--scope <path>` | none | Repeatable repository-relative file or directory path for scoped simplification analysis (`simplify_scope = "paths"`, `owner_checkin_required = true`). Enforces fail-closed `fsutil.EnsureContained` repository containment (rejecting empty/whitespace, control or invisible Unicode characters, anchored/UNC/drive-relative paths, `..` traversal, symlinks/junctions, non-regular/non-dir targets, and nonexistent paths). Requires `--simplify`; mutually exclusive with `--baseline`, `--prev-sha`, `--freeze`, `--unfreeze`, `--arch-spec`, and `--no-arch-spec`. |
| `--arch-spec <path>` | auto-detect branch store | Explicitly attach an Architect Spec Markdown file under `## Architect Spec Contract` (symlink-safe regular-file read capped at `64 KiB`, NUL/UTF-8 checked, secret-redacted, full inline render up to the `64 KiB` validated cap with zero inline truncation and `mdutil.RenderFencedBlock` dynamic fencing; skipped on `ZeroChangeExit` and `--baseline`). Mutually exclusive with `--no-arch-spec` (exit code `2`), and with `--baseline`, `--unfreeze`, and `--scope` (exit code `1`). |
| `--no-arch-spec` | `false` | Suppress automatic `## Architect Spec Contract` attachment from the external branch spec store. Mutually exclusive with `--arch-spec` (exit code `2`), and with `--baseline`, `--unfreeze`, and `--scope` (exit code `1`). |
| `--allow-protected` | `false` | Downgrade folded `protected_files` and `blocked_new_globs` violations from `FAIL` to advisory `WARN` after explicit owner approval (does not bypass `specialist_generated_at` or `repo_specialists_fresh`). |
| `--allow-dirty` | `false` | Downgrade dirty working-tree check from `FAIL` to `WARN` for diff-scoped preview bundles; never bypasses `--freeze`. |
| `--ack-non-convergence` | `false` | Acknowledge a fail-closed `non_convergence` (`2+` consecutive same-file rounds) check in `sweep-prep` after an explicit owner design check-in, downgrading `non_convergence` from `FAIL` to advisory `WARN` so the sweep can proceed. On the very first `non_convergence` check-in, the coordinator must not seek rubber-stamp approval—diagnose converging vs. oscillating findings and offer early-exit options upfront (boundary clarification + pruning, simpler monotonic invariant/vetted dependency, or a bounded final patch with a hard-stop ceiling). |
| `--force-security-audit` | `false` | Force `security_audit_required = true` (`category = "forced_by_cli"`) and include `security-audit` in `required_review_passes` / specialist routing on any non-empty diff or `--baseline` sweep even when `bar.security_audit_mode = "off"` / `bar.security_audit = false` or no heuristic security surface matched (`zero_change_exit = true` with zero non-exempt changes still exits cleanly with `0` required review passes across JSON, Markdown, and `sweep-verify`). |
| `--force-performance-audit` | `false` | Force `performance_audit_required = true` (`category = "forced_by_cli"`) and include `performance-audit` in `required_review_passes` / specialist routing on any non-empty diff or `--baseline` sweep even when `bar.performance_audit_mode = "off"` / `bar.performance_audit = false` or no heuristic performance surface matched (`zero_change_exit = true` with zero non-exempt changes still exits cleanly with `0` required review passes across JSON, Markdown, and `sweep-verify`). |
| `--force-verifier-audit` | `false` | Force `verifier_audit_required = true` (`category = "forced_by_cli"`) and include `verifier` in `required_review_passes` / specialist routing on any non-empty diff even when `bar.verifier_audit_mode = "off"` or no CLI/UI/E2E surface matched (`zero_change_exit = true` still exits with `0` required review passes; mutually exclusive with `--baseline`). |
| `--force-release-audit` | `false` | Force `release_audit_required = true` (`category = "forced_by_cli"`) and include `release-manager` in `required_review_passes` / specialist routing on any non-empty diff even when `bar.release_audit_mode = "off"` or no release/packaging surface matched (`zero_change_exit = true` still exits with `0` required review passes; mutually exclusive with `--baseline`). |
| `--same-spot-conflict` | `false` | Signal that multiple review passes or findings conflict on the same code spot, escalating coordinator model tier via `CoordinatorEscalationSignals`. |
| `--harness <id>` | `MALDREK_HARNESS` or all configured | Filter rendered `tier_map` entries and installed-skill discovery to specific canonical harness ID(s) (repeatable or comma-separated; fails closed on unknown or blank tokens). |
| `--grep <pattern>` | none | Bundle fixed-string (`git grep -F -e`) repo-wide reference hits for `<pattern>` inside `## Interaction Surface & Repo-Wide References` (repeatable; rejects empty, whitespace, NUL, and newline `\n`/`\r` patterns). Mutually exclusive with `--baseline`. |
| `--no-auto-refs` | `false` | Disable automatic changed-symbol reference lookups (still honors explicit `--grep` patterns). Mutually exclusive with `--baseline`. |
| `--no-skills` | `false` | Skip embedded `## Live Repo-Context Packet`, `## Per-Task Focus Overlay`, 4-tier `## Recommended Specialist Bindings`, and `## Tailored Specialist Actions` in the handoff bundle, omit `live_repo_context`, and set `specialist_routing` to `null` in JSON output. |
| `--no-prescreens` | `false` | Skip only the diff-scoped static pre-screens (`secret_scan`, `python_compat`, advisory `perf_prescreen`, advisory `dedup_prescreen`) while keeping all other pre-sweep checks active; unconditional secret redaction across rendered bundle and JSON text remains active. Mutually exclusive with `--baseline` and `--freeze`. |
| `--run-tests` | `false` | Strictly opt-in execution of `[maldrek.tests].command` (or `--test-cmd`) directly via shell-free `os/exec`, capturing up to the last `16 KiB` of output (with a `4 KiB` lookback window so secrets straddling the tail truncation boundary are redacted via `prescreens.SanitizeSubprocessErrorText`) into `## Verification & Test Run` and appending a `test_suite` check. Never auto-runs without this flag. |
| `--test-cmd <cmd>` | configured `[maldrek.tests].command` | Explicit test command string (parsed via Windows-portable shell-free argv splitting, executed directly via `os/exec`) overriding `[maldrek.tests].command`. Requires `--run-tests`. |
| `--test-timeout <sec>` | `300` | Timeout in seconds for `--run-tests` execution (positive integer). |
| `--out <file>` | none | Atomically write the rendered Frozen Review Handoff Bundle Markdown to `<file>` (rejects empty/whitespace paths, directories, symlink/junction leaves, symlink loops, and any symlink/junction traversed inside the repo; creates missing parent dirs). |
| `--skip-checks` | `false` | Skip the folded pre-sweep Bar gates and diff-scoped static pre-screens (including `secret_scan`, whereas `--no-prescreens` skips only the static pre-screens), leaving `checks: []` (unless `--run-tests` appends `test_suite` or `--pre-commit` fails `prior_findings`, e.g., on a symlinked or unreadable findings ledger) and annotating the bundle; unconditional secret redaction across rendered bundle and JSON text remains active. Mutually exclusive with `--freeze`. |
| `--freeze` | `false` | Acquire the external zero-footprint sweep freeze lockfile (`active_freeze.json` under `$XDG_STATE_HOME/maldrek/repos/<repo-id>/sweeps/` or Windows `%LOCALAPPDATA%`, honoring `--home`) while reviews run so `maldrek hooks guard` physically blocks repo writes and mutating `git` commands until `--unfreeze`. Requires a clean working tree and skips freeze acquisition when any pre-sweep check fails or exit code `3` (`pause_required == true`) triggers so a pause never strands an active lockfile; mutually exclusive with `--unfreeze`, `--pre-commit`, `--baseline`, `--scope`, `--skip-checks`, and `--no-prescreens`. |
| `--unfreeze` | `false` | Release the external sweep freeze lockfile (`active_freeze.json`) for the repository (`action` is `"released"` or `"already_unfrozen"`). Mutually exclusive with `--freeze`, `--pre-commit`, `--baseline`, `--simplify`, `--scope`, `--out`, `--prev-sha`, `--arch-spec`, and `--no-arch-spec`. |
| `--home <dir>` | current home | Override user home directory for user-config and specialist skill resolution. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored-specialist cache base directory across standard, `--pre-commit`, `--simplify`, and `--baseline` modes. |
| `--json` | `false` | Emit structured JSON summary (omits raw `diff_text`, `incremental_diff_text`, and `bundle_markdown`; pass `--out <file>` to write the bundle). |

#### Exit Codes

- **`0`**: All executed pre-sweep checks (including folded Bar gates and opt-in `test_suite`) returned `PASS` or advisory `WARN`, `pause_required` is `false`, and bundle generation succeeded.
- **`1`**: At least one check returned `FAIL`, or a fatal error occurred (`SweepPrepError`, `ConfigError`, `MarkerError`, invalid/excluded/non-git/unborn-HEAD repo (outside `--pre-commit`), unresolvable/invalid `--base` or `--prev-sha`, incompatible `--simplify`/`--scope`/`--baseline`/`--pre-commit`/`--prev-sha`/`--arch-spec`/`--no-arch-spec` flag combinations, fail-closed `--scope` containment/existence errors, invalid `--grep`/`--test-cmd`/`--test-timeout`, missing test command under `--run-tests`, or unsafe/unwritable `--out`).
- **`2`**: CLI usage error (combining `--arch-spec` with `--no-arch-spec`, passing an empty/whitespace `--arch-spec` value, or passing non-positive `--max-bytes` / `--context-tokens`).
- **`3`**: Specialist pause required (`pause_required == true`, including fail-closed `invalid_repo_skill`, under `orchestration_mode != "single-agent"`).

#### Pre-Sweep Checks (Standard Checks Skipped Under `--skip-checks`)

| # | Check | Status Semantics |
| --- | --- | --- |
| 1 | `disk_space` | Free space on `hygiene.disk_check_path` (or repo root) vs. `hygiene.min_free_disk_gb`. |
| 2 | `repo_sync` | Project Mode: runs `installer.SyncRepo` in check-only mode on shared `.maldrek.toml` (ignoring local and user config layers). Global Mode: `PASS` (`skipped`). |
| 3 | `tests_parity` | Project Mode: runs `doctor.CheckTestsParity` (1:1 parity + universal 27-language doc-reader scan) when `bar.require_tests_doc_parity = true`; when `bar.require_tests_doc_parity = false`, still runs the universal 27-language doc-reader scan (`testparity.FindDocReaderTests`; `FAIL` on doc-reader violations or parse errors) whenever `tests.check_doc_readers = true`, skipping cleanly (`PASS`) when `tests.check_doc_readers = false`. Global Mode: runs the same universal 27-language doc-reader scan (`FAIL` on violations/parse errors; `PASS` skipped if `tests.check_doc_readers = false`). |
| 4 | `git_hygiene` | Staged `git.blocked_staged_globs`, tracked/unignored `.maldrek.local.toml`, and dirty default-branch checks. |
| 5 | `protected_files` | Folded `check-bar` gate: governed by `bar.protected_files_mode` (`"off"` -> `PASS`, `"advisory"` -> `WARN`, `"enforce"` -> `PASS` with active branch-scoped approval, `WARN` with `--allow-protected`, `FAIL` otherwise). Project Mode checks committed `merge-base..HEAD` and staged/working-tree changes against `bar.protected_files`. Global Mode: `PASS` (`skipped`). |
| 6 | `blocked_new_globs` | Folded `check-bar` gate: governed by `bar.protected_files_mode` (`"off"` -> `PASS`, `"advisory"` -> `WARN`, `"enforce"` -> `PASS` with active branch-scoped approval, `WARN` with `--allow-protected`, `FAIL` otherwise). Project Mode blocks newly added files (committed `merge-base..HEAD`, staged, untracked, or intent-to-add) matching `bar.blocked_new_globs` with ordered `!` negations via `doublestar/v4`. Global Mode or empty list: `PASS` (`skipped`). |
| 7 | `no_test_figures_in_docs` | Folded `check-bar` gate: Project Mode scans `docs.tests` and diff-added non-exempt `.md` lines for concrete test figures when `bar.no_test_figures_in_docs = true` (`FAIL` on violations; `PASS` skipped if `docs.tests` is absent and `bar.require_tests_doc_parity = false` with no diff-added violations, or `WARN` if absent when parity is enabled). Global Mode: `PASS` (`skipped`). |
| 8 | `specialist_generated_at` | Folded `check-bar` gate: Project Mode with `specialists.storage = "repo"` inspects modified existing `<repo_dir>/<domain>/SKILL.md` files and fails closed (`FAIL`) if `generated_at` changed without a Markdown body edit or if the Markdown body changed without updating `generated_at` (never bypassed by `--allow-protected`). Skips cleanly with `PASS` for newly added or deleted specialists, `storage = "cache"`, Global Mode, or non-git directories. |
| 9 | `repo_specialists_fresh` | Folded `check-bar` gate: Project Mode with `specialists.storage = "repo"` validates all `<repo_dir>/*/SKILL.md` files fail-closed across Gates A–E plus `stale_version` and `stale_fingerprint` (ignoring 30-day `stale_ttl`; never bypassed by `--allow-protected`). Skips cleanly with `PASS` for `storage = "cache"`, Global Mode, or when no repo specialists exist. |
| 10 | `intent_propagation` | Folded `check-bar` gate: Project Mode git repositories verify same-turn propagation when `docs.intent` changes across `<base>..HEAD` or the working tree (supporting both single-file and `--team` directory-mode `docs.intent` / `docs.how_it_works` layouts)—returning `FAIL` if neither existing `README.md` nor `docs.how_it_works` was updated in the same diff, advisory `WARN` if only one of the two existing targets was updated, and `PASS` when all existing targets were updated, neither target exists in the repo, `docs.intent` is unchanged, or in Global Mode / non-git / unborn-`HEAD` repos. |
| 11 | `global_zero_footprint` | Folded `check-bar` gate: Global Mode only (`PASS` skipped in Project Mode). Fails closed (`FAIL`) if any Maldrek repo-footprint artifact (`.maldrek.toml`, `.maldrek/specialists/`, `docs/findings.md`, `docs/nits/`, or managed `<!-- maldrek:start -->` markers) was newly introduced in the repository. |
| 12 | `unconfirmed_intent` | Folded `check-bar` gate: Project Mode scans `docs.intent` for unconfirmed `(Inferred — confirm)` tags, emitting advisory `WARN` in `sweep-prep` (`PASS` when clean or in Global Mode). |
| 13 | `real_cases_only` | Folded `check-bar` gate: active when `bar.real_cases_only = true`, verifying real-case provenance markers in changed tests / `docs.tests` (`FAIL` on missing provenance; `PASS` skipped when disabled). |
| 14 | `findings_hygiene` | Validates active findings ledger structural integrity across Project Mode (when `docs.findings` is enabled) and Global Mode `external` (duplicate IDs, unknown statuses, malformed rows, mixed active branches, missing drop reasons, deleted committed `Dropped` rows, active non-dropped findings missing `bar.real_cases_only` provenance when `bar.real_cases_only = true` in Project Mode, and (in single-file ledgers) uncleared non-dropped active rows on a branch stamped `Completed`; `FAIL` on integrity errors, `PASS` when clean or skipped when `workflow.findings_hygiene_mode = "off"` — `light` profile default — or in Global `chat`, `excluded`, or when disabled). |
| 15 | `non_convergence` *(conditional, emitted after `findings_hygiene` when present)* | Inspects the active findings ledger for 2+ consecutive review rounds modifying the same file and **follows `workflow.non_convergence_mode` (`"enforce"` default in `strict` fails closed with `FAIL`; `"advisory"` default in `standard` warns; `"off"` default in `light` skips cleanly)** in `sweep-prep` to force an owner design check-in before continuing loops (`--ack-non-convergence` downgrades `FAIL` to advisory `WARN` after an owner check-in where the coordinator diagnoses converging vs. oscillating findings and presents early-exit options upfront—(1) clarify threat-model/scope boundary in `docs.intent` + `AGENTS.md` and prune out-of-boundary complexity, (2) simpler monotonic invariant or vetted dependency, or (3) bounded final patch with hard-stop ceiling; `PASS` when clean; `doctor` and `check-bar` also skip cleanly when `"off"` and keep non-blocking `WARN` under `"advisory"`/`"enforce"` for CI, while `findings list` always reports raw `non_convergence_warnings` diagnostically). |
| 16 | `working_tree` | `PASS` when working tree is clean (and always `PASS` in `--pre-commit` mode, reporting uncommitted file count); advisory `WARN` in `--baseline` or when `--allow-dirty` is passed for diff-scoped preview bundles (never bypassing `--freeze`); **`FAIL`** by default in standard diff-scoped mode when uncommitted/untracked paths exist. |
| 17 | `branch_target` | `PASS` on a feature branch or detached `HEAD` (and always `PASS` on any branch under `--baseline` or `--simplify --scope`); **`FAIL`** by default when currently on the base or `git.default_branch` during diff-scoped runs (advisory `WARN` in `--pre-commit`). |
| * | `prior_findings` *(when `--pre-commit`)* | Loads the active findings ledger via `findings.ListFindings` to populate `## Prior Findings Regression Checklist` (`PASS` when loaded cleanly or absent; advisory `WARN` when `followup_checkin_required`, `missing_drop_reasons`, or `missing_real_case_provenance` are triggered; `FAIL` on ledger containment/read errors). |
| 18 | `secret_scan` *(diff-scoped; skipped on zero-change exit, `--no-prescreens`, or `--skip-checks`)* | Static secret/credential pre-screen on non-exempt added diff lines (`FAIL` on PEM private keys, high-confidence provider tokens, or non-placeholder URL credentials with mandatory redaction in terminal, JSON, and rendered handoff bundles; zero inline ignore bypasses; stays active even when `bar.security_audit = false` or `bar.security_audit_mode = "off"`; unconditional secret redaction across rendered bundle and JSON text remains active even when skipped; `PASS` when clean). |
| 19 | `python_compat` *(diff-scoped; skipped on zero-change exit, `--no-prescreens`, or `--skip-checks`)* | Parses `[project].requires-python` from a target Python repository's `pyproject.toml` and statically checks changed `.py` files in pure Go (PEP 701 f-string backslash/same-quote checks for `<3.12`, PEP 695 `type`/generics, PEP 654 `except*`; zero Python runtime required; `FAIL` on syntax incompatibilities; `PASS` when compatible or skipped with no `requires-python` / no changed `.py` files). |
| 20 | `perf_prescreen` *(diff-scoped; skipped on zero-change exit, `--no-prescreens`, or `--skip-checks`)* | Advisory (`WARN`-only, never `FAIL`) static performance pre-screen on non-test/non-doc source diffs flagging nested-quantifier ReDoS regexes, unbounded whole-file reads without nearby size guards, pure-Go Python scope/call analysis for hot-loop calls (`perf_hot_loop_call`) and `async def` blocking I/O (`perf_async_blocking_io`), and extension/glob-scoped rules across all 27 languages + 9 companion formats (`perf_web_render_blocking`, `perf_web_img_dimensions`, `perf_web_layout_thrash`, `perf_mobile_main_thread_block`, `perf_desktop_sync_ipc`, `perf_game_frame_hotspot`, `perf_data_antipattern`, `perf_async_blocking_io`, `perf_lang_antipattern`); escalates `performance_audit_required = true` (`category = "perf_prescreen"`) and resolves active **8 Performance Audit Domains** (`performance_domains` + **Audit Focus Areas** checklist) when findings occur (`PASS` skipped when `bar.performance_audit = false` or `bar.performance_audit_mode = "off"`, unless forced via `--force-performance-audit`, or `PASS` when clean). |
| 21 | `dedup_prescreen` *(diff-scoped; skipped on zero-change exit, `--no-prescreens`, or `--skip-checks`)* | Advisory (`WARN`-only, never `FAIL`; never escalates `performance_audit_required`) pure-Go Type-1 exact (`dedup_type1_exact`) and Type-2 token-normalized (`dedup_type2_normalized`) diff-vs-diff, same-file, and diff-vs-repo duplication detector across separate production (`simplify.min_lines = 8`) and test (`simplify.test_min_lines = 15`) partitions (`simplify.min_tokens = 50`; honors `[maldrek.simplify].dedup_prescreen`, `simplify.ignore_globs`, and `bar.exempt_review_files` with mandatory secret redaction); feeds `simplify_triggers` and escalates `simplify_required = true` when findings occur and `simplify.auto_sweep = true` (`PASS` skipped when `simplify.dedup_prescreen = false`, or `PASS` when clean). |
| * | `test_suite` *(when `--run-tests`)* | `PASS` when the opt-in test command exits `0`; `FAIL` on non-zero exit code or timeout (`--test-timeout`). |

#### JSON Output Fields (`--json`)

- **Diff-scoped / `--pre-commit` / `--simplify [repeatable --scope <path>]` mode:** `ok`, `mode`, `orchestration_mode`, `repo`, `git_toplevel`, `branch`, `base_ref`, `base_sha`, `head_sha`, `merge_base`, `prev_sha`, `non_exempt_tree_hash`, `diff_sha256`, `freeze_active`, `freeze_path` *(omitted when not frozen)*, `required_review_passes` *(non-nil `[]`, listing all required passes such as `code-review`, triggered or CLI-forced `security-audit`/`performance-audit`/`refactoring`/`verifier`/`release-manager`, and `triage` when `workflow.independent_triage = true`; always empty on `zero_change_exit = true` even when `--force-security-audit`, `--force-performance-audit`, `--force-verifier-audit`, or `--force-release-audit` is passed, matching Markdown and `sweep-verify`)*, `dirty`, `dirty_files`, `checks` (`[{name, status, detail}]`), `reviewable_files` (`[{status, path, old_path}]`), `exempt_files` (`[{status, path, old_path}]`), `diff_stat`, `diff_bytes`, `incremental_diff_stat`, `incremental_diff_bytes`, `security_audit_enabled`, `security_audit_required`, `security_triggers` (`[{category, path, reasons}]`), `performance_audit_enabled`, `performance_audit_required`, `performance_domains`, `performance_triggers` (`[{category, path, reasons}]`), `verifier_audit_enabled`, `verifier_audit_required`, `verifier_triggers` (`[{category, path, reasons}]`), `release_audit_enabled`, `release_audit_required`, `release_triggers` (`[{category, path, reasons}]`), `interaction_refs` (`[{query, source, matches, truncated, timed_out}]`), `live_repo_context` *(omitted under `--no-skills` or zero-change exit)*, `specialist_routing` (`{domains, unmatched_domains, require_specialist_skills, recommended_specialist_catalog, pause_required, orchestration_mode, tailor_missing, storage, min_match_score, tailor_required_domains, coordinator_model_routing?, coordinator_recommendation?, tier_map?}` or `null`), `test_result` (`{command, exit_code, passed, timed_out, duration_sec, output_excerpt, truncated}` or `null`), `prescreen_findings` (`[{category, rule_id, severity, path, line, summary, snippet}]`), `zero_change_exit`, `bundle_path`, `spec_boundary_drift`, `branch_sibling_surface`, `multi_lane_partition`, `untouched_branch_packages`, `architect_spec` *(metadata + `present`, `source`, `path`, `branch`, `revision`, `updated_at`, `spec_sha256`, `owner_checkin_required`, `owner_checkin_reasons`, `revisions`, `truncated`, omitted when absent/skipped)*, `simplify_enabled` (`simplify.auto_sweep || --simplify`; always `false` in `--pre-commit`), `simplify_required` (`true` when `--simplify` is set or `auto_sweep = true` detects diff candidates), `simplify_triggers` *(redacted trigger strings, non-nil `[]`)*, plus (when `--pre-commit`) `pre_commit` (`true`), `sibling_surface` (`[{directory, touched_files, sibling_files, truncated?}]`), and `prior_findings` (`{exists, storage_mode, file, open_count, closed_count, open_followup_count, dropped_count, followup_checkin_required, missing_drop_reasons, items}`), and (when `--simplify` or auto-triggered `simplify_required = true`) `simplify_mode` (`true` only for explicit `--simplify`), `simplify_scope` (`"diff" | "paths"`), `simplify_scope_paths` *(explicit `--simplify` only; validated repo-relative paths for `"paths"`, else `[]`)*, `owner_checkin_required` *(explicit `--simplify` only; `false` for `"diff"`, `true` for `"paths"`)*, and `simplify_report` (`{scope_kind, scope_paths, scanned_files, scanned_file_count, total_repo_files_scanned, truncated, clone_clusters, complexity_hotspots, unused_helper_candidates, redundancy_patterns}`, where every `unused_helper_candidates[]` item includes `verify_before_deleting: true` and `note`, all slices serialize as non-nil `[]`, and all snippets/reasons/summaries/notes are redacted unconditionally).
- **Unfreeze mode (`--unfreeze`):** `ok`, `mode`, `active` (`false`), `action` (`"released"` or `"already_unfrozen"`), `freeze_path` *(optional)*, `state` *(omitted when unfrozen)*.
- **Baseline mode (`--baseline [--simplify]`):** `ok`, `baseline` (`true`), `mode`, `orchestration_mode`, `repo`, `git_toplevel`, `branch`, `head_sha`, `dirty`, `dirty_files`, `checks` (`[{name, status, detail}]`), `total_tracked_files`, `excluded_files_count`, `total_bytes`, `max_bytes`, `chunk_count`, `security_audit_enabled`, `security_audit_required`, `performance_audit_enabled`, `performance_audit_required`, `performance_domains`, `live_repo_context` *(omitted under `--no-skills`)*, `chunks` (`[{index, subsystem, files, total_bytes, oversized, security_audit_required, security_triggers, performance_audit_required, performance_triggers, specialist_routing}]`), `test_run` (`{command, exit_code, passed, timed_out, duration_sec, output_excerpt, truncated}` or `null`), `bundle_path`, plus (when `--simplify`) `simplify_mode` (`true`), `simplify_scope` (`"baseline"`), `simplify_scope_paths` (`[]`), `owner_checkin_required` (`true`), `simplify_report`, and top-level `specialist_routing` (`refactoring` + conditional `triage`).

### 11. `maldrek skills {list, blueprints, match, tailor-brief, validate, promote, cache, sync-metadata}`

Discover, inspect blueprints/presets, match, tailor-brief, validate, promote, cache-manage, and metadata-sync specialist skills across enabled harnesses' flat (`<skills_dir>/<skill>/SKILL.md`) and 2-level nested (`<skills_dir>/<category>/<skill>/SKILL.md`) directories as well as Maldrek's external tailored-skill cache and opt-in Project Mode `specialists.repo_dir` store. Discovery excludes hidden directories and managed `maldrek-*` skills by default, deduplicates canonical symlinked `SKILL.md` paths across harnesses, guards against symlinks/junctions, FIFOs, non-regular, and oversized files, surfaces `require_specialist_skills`, `pause_required`, `recommended_specialist_catalog`, and `recommended_model_tier`/`recommended_effort` metadata, and never copies global skills into repositories.

#### `maldrek skills blueprints`

Read-only CLI listing all **38** canonical embedded SDLC blueprints (filterable by `--kind role|stack|sdlc`) with `domain`, `kind`, `role`, `write_authority`, `mission`, `recommended_model_tier`, `recommended_effort`, `min_model_tier`, `min_effort`, and 5-state live repo status (`repo` | `installed` | `cache` | `invalid` | `blueprint_only`), or listing all **7** named `/swarm` SDLC playbook presets (`discovery`, `design-to-build`, `launch-readiness`, `compliance-review`, `incident-response`, `arena`, `full-sdlc`) via `--presets`. Fails closed on `--kind` + `--presets`, unknown `--kind`, nonexistent `--repo`, and `ModeExcluded`, and never reads `.maldrek/specialists/` in Global Mode.

| Flag | Default | Description |
| --- | --- | --- |
| `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--cache-dir <dir>` | OS cache dir | Override external tailored-specialist cache base directory. |
| `--kind role\|stack\|sdlc` | all (`38`) | Filter blueprints by kind (`role`, `stack`, or `sdlc`; mutually exclusive with `--presets`). |
| `--presets` | `false` | List all 7 named `/swarm` SDLC playbook presets with phases and domain crews (mutually exclusive with `--kind`). |
| `--harness <id>` | `MALDREK_HARNESS` or configured | Filter harness floor display / override `MALDREK_HARNESS` (repeatable or comma-separated canonical harness IDs). |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output (non-nil `[]` slices, HTML-unescaped, redacted). |

#### `maldrek skills list [repo]`

List discovered user-level specialist skills across configured (or explicitly selected) harnesses.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml` for harness, `require_specialist_skills`, and catalog settings). |
| `--harness <id>` | configured harnesses | Filter to specific harness ID(s) (repeatable or comma-separated; overrides configured harnesses). |
| `--home <dir>` | current home | Override user home directory (sandboxed; ignores out-of-home ambient env vars). |
| `--include-managed` | `false` | Include `maldrek`'s managed workflow skills (`maldrek-*`). |
| `--json` | `false` | Emit structured JSON inventory. |

#### `maldrek skills match [<query ...> | --from-diff [--base <ref>] | --preset <name> [--domain <slug>...]]`

Deterministically rank installed specialist skills matching a task/domain query, resolve an entire `/swarm` multi-discipline crew via `--preset <name>` and/or repeatable `--domain <slug>`, or automatically infer domains from non-exempt changed files in `<base>..HEAD` plus the working tree via `--from-diff` (always excludes managed `maldrek-*` skills). In `--from-diff` and `--preset`/`--domain` modes, each domain resolves through Maldrek's **4-tier specialist precedence** plus `coordinator` (`role = "lead"`) self-recommendation, `model_tier`/`effort`, `write_authority`, and configured `tier_map` entries (filterable via `--harness` / `MALDREK_HARNESS`). Mutating presets (`design-to-build`, `launch-readiness`, `arena`, `full-sdlc`) automatically append `git-workflow` when `orchestration_mode != "single-agent"` and omit it under `single-agent`.

| Flag | Default | Description |
| --- | --- | --- |
| `query` | *(required unless `--from-diff`, `--preset`, or `--domain`)* | Task or domain query (one or more quoted or unquoted words; mutually exclusive with `--from-diff`, `--preset`, and `--domain`). |
| `--from-diff` | `false` | Infer domains across all 27 supported languages + 9 companion format families (including `coordinator`, `code-review`, `security-audit`, `performance-audit`, `verifier`, `release-manager`, `git-workflow`, `triage`, and supporting roles `architect`/`researcher`/`debugger`/`specialist-author`, while keeping `auditor` and all 8 `sdlc` domains strictly on-demand) from non-exempt changed files in `<base>..HEAD` and the working tree. Mutually exclusive with positional `query`, `--preset`, and `--domain`. |
| `--preset <name>` | none | Resolve a named `/swarm` SDLC playbook preset (`discovery`, `design-to-build`, `launch-readiness`, `compliance-review`, `incident-response`, `arena`, `full-sdlc`) in one call (composable with `--domain` and `--harness`; mutually exclusive with positional `query`, `--from-diff`, and `--base`). |
| `--domain <slug>` | none | Repeatable/comma-separated specialist domain slug(s) (`<= 38`, validated via `ValidateDomainSlug`, rejecting empty/blank tokens; composable with `--preset` and `--harness`; mutually exclusive with positional `query`, `--from-diff`, and `--base`). |
| `--base <ref>` | configured `git.default_branch` | Base git ref for `--from-diff` (inferred in Global Mode; requires `--from-diff`). |
| `--prev-sha <sha>` | none | Previous sweep commit SHA for `--from-diff` (enables `debugger` auto-routing and Round 2+/3+ coordinator escalation via `CoordinatorEscalationSignals`; requires `--from-diff`). |
| `--round <int>` | `0` | Current sweep round number for `--from-diff` (wires `CoordinatorEscalationSignals.Round` for `debugger` auto-routing and coordinator escalation; requires `--from-diff`). |
| `--same-spot-conflict` | `false` | Signal a same-spot conflict resolution for `--from-diff` coordinator escalation (requires `--from-diff`). |
| `--kept-security-findings` | `false` | Signal kept security findings for `--from-diff` coordinator escalation (requires `--from-diff`). |
| `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--limit <int>` | `5` (`3` with `--from-diff` / crew mode) | Maximum number of ranked matches to return per query/domain (must be `>= 1`). |
| `--harness <id>` | `MALDREK_HARNESS` or configured harnesses | Filter installed-skill discovery and rendered `tier_map` entries to specific canonical harness ID(s) (repeatable or comma-separated; fails closed on blank/unknown tokens). |
| `--home <dir>` | current home | Override user home directory. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored-specialist cache base directory when running with `--from-diff` or `--preset`/`--domain`. |
| `--json` | `false` | Emit structured JSON ranked matches, diff-scoped routing, or phased `/swarm` crew payload. |

#### `maldrek skills tailor-brief`

Render a deterministic Specialist Author brief grounded in the repository's live stack manifests, workflow policy/rules context, SHA-256 stack & rules fingerprints, one of Maldrek's **38** embedded canonical domain blueprints (**15** workflow roles: `coordinator`, `code-review`, `security-audit`, `performance-audit`, `triage`, `refactoring`, `verifier`, `release-manager`, `architect`, `specialist-author`, `debugger`, `researcher`, `documentation`, `git-workflow`, `auditor`; **15** stack/craft domains: `systems-cli`, `ai-ml`, `api-design`, `desktop`, `data-engineering`, `accessibility`, `observability`, `prompt-engineering`, `backend`, `frontend`, `database`, `mobile`, `game-dev`, `devops`, `testing`; **8** on-demand SDLC domains: `product-owner`, `business-analyst`, `compliance-privacy`, `ux-designer`, `project-manager`, `data-analyst`, `devrel-gtm`, `support-ops`) or custom-domain rubric, `recommended_model_tier`/`recommended_effort` authoring instructions, the **`generated_at` body-only hard rule**, and optional task/diff focus overlay. Fails closed in `excluded` mode or when requesting `--storage repo` in Global Mode.

| Flag | Default | Description |
| --- | --- | --- |
| `--domain <slug>` | *(required)* | Specialist domain slug (`^[a-z0-9][a-z0-9-]{0,63}$`, rejecting reserved Windows device names and `maldrek-*` managed skill names; e.g., `backend`, `security-audit`, `payments-billing`). |
| `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--base <ref>` | best-effort `git.default_branch` | Base git ref for collecting changed diff files (non-git repos succeed gracefully when omitted; explicit `--base` fails closed if unresolvable). |
| `--file <path>` | none | Explicit changed file path(s) to include in the focus overlay (repeatable or comma-separated; merged and deduplicated with diff files). |
| `--task <text>` | `""` | Optional active task description for the focus overlay. |
| `--storage cache\|repo` | configured `specialists.storage` | Override storage mode (`cache` or `repo`; `repo` requires Project Mode and fails closed in Global Mode). |
| `--home <dir>` | current home | Override user home directory for user-config and external cache path resolution. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored specialist cache base directory. |
| `--out <file>` | stdout | Safely write rendered brief Markdown to `<file>` (refuses empty paths, symlinks/junctions, and unsafe paths) and print a summary table instead of raw Markdown. |
| `--json` | `false` | Emit structured brief metadata, context packet, blueprint, and Markdown as JSON. |

#### `maldrek skills validate [<path>]`

Deterministically validate a single tailored `SKILL.md` file—or batch-validate every specialist in Project Mode repository storage (`--all-repo`) or external cache storage (`--all-cache [--cache-dir <dir>]`) inside `os.Root`—across Maldrek's five validation gates (rejecting symlinks/junctions, FIFOs/non-regular files, `..` hops across symlinks, oversized files, and invalid UTF-8): **(A)** strict YAML frontmatter & metadata via `go.yaml.in/yaml/v4` (`yaml.Node`, zero alias expansion, plus optional `recommended_model_tier`/`recommended_effort` with anti-weakening minimum-floor checks and freshness against live repo fingerprints/TTL when repo context is enabled), **(B)** CommonMark fence-aware required H2 section structure, **(C)** section/body depth & anti-stub placeholder rejection, **(D)** embedded secret rejection, live repository stack-grounding verification, and core-specialist Hard-Blocker synchronization (`missing_hard_blocker` requiring all 20 required specialist domains (all 18 repo-tailored domains plus `specialist-author` and `debugger`) to mirror every `(Hard Blocker)` heading in unmanaged `AGENTS.md` extracted via `skills.ExtractHardBlockerHeadings`, and flagging `adversarial_mission_framing` in frontmatter descriptions or H1 titles), and **(E)** linear-time bounded fail-closed clause-prohibitor anti-weakening / anti-poisoning security checks (covering all 15 `readOnlyWorkflowDomains` while keeping `coordinator` out of `readOnlyWorkflowDomains` and scanning it under universal anti-weakening rules; zero English-prose NLP regexes for `unslop`/`no-comments`). Gate E is a fast, deterministic, linear-time static defense-in-depth guardrail against prompt injection, Hard-Ban or standing-rule weakening, and piped shell payloads—designed to complement human and PR review for repo-stored team specialists rather than act as a full POSIX shell interpreter or semantic NLP firewall; semantic English double-negation inversions and multi-verb English grammar heuristics are **blocked non-goals** handled by human and PR review rather than static NLP expansion (see [`docs/intent.md`](intent.md)). In YAML frontmatter, Gate E2 rejects any HTML comment delimiter (`<!--` or `-->`) outright across both raw frontmatter lines and YAML-decoded frontmatter scalars (`decodedFrontmatterValues`) with `poisoned_comment`, closing YAML-escaped (`\u003c!--`, `\x3c!--`) and cross-slot comment-splitting bypasses, while Gate E3 also scans CR-only (`\r`) decoded frontmatter scalars. In Markdown bodies, benign HTML comments (such as `` `<!-- maldrek:start -->` ``) whose body contains no anti-poisoning directive remain allowed, while Gate E2 scans body `<!-- ... -->` (and unclosed trailing `<!-- ...`) HTML comments fail-closed (`poisoned_comment`, negation disabled) and Gate E3 stitches multiline and comment-only-line body HTML comments across physical lines and wrapped paragraphs. For repo-stored specialists (`storage = "repo"`), `generated_at` body-only update compliance across diffs is additionally enforced deterministically by the `specialist_generated_at` gate in `check-bar`, `sweep-prep`, and native `pre-commit`/`pre-push` Git hooks.

| Flag | Default | Description |
| --- | --- | --- |
| `path` | *(required unless `--all-repo` or `--all-cache`)* | Path to a single tailored `SKILL.md` file to validate (mutually exclusive with `--all-repo` and `--all-cache`). |
| `--domain <slug>` | inferred from frontmatter | Expected specialist domain slug for single-file validation (fails validation on mismatch; mutually exclusive with `--all-repo` / `--all-cache`). |
| `--repo <dir>` | `.` | Repository directory for live stack-grounding, freshness, and batch store discovery (walks upward; fails closed in `excluded` mode unless single-file `--no-repo` is passed). |
| `--no-repo` | `false` | Skip repository stack-grounding and freshness checks in single-file mode (all structural, depth, secret, and anti-poisoning gates remain enforced; mutually exclusive with `--all-repo` / `--all-cache`). |
| `--strict-fingerprint` | `false` | Escalate stale version, fingerprint, or TTL against `--repo` from advisory warning to validation error (exit `1`). |
| `--all-repo` | `false` | Batch-validate all Project Mode repo-stored specialists under `specialists.repo_dir` via root-confined `os.Root` traversal (requires Project Mode; fails closed in `excluded` and Global modes; mutually exclusive with `<path>`, `--all-cache`, `--domain`, `--no-repo`, and `--cache-dir`). |
| `--all-cache` | `false` | Batch-validate all external cached specialists for the target repository via root-confined `os.Root` traversal (fails closed in `excluded` mode; mutually exclusive with `<path>`, `--all-repo`, `--domain`, and `--no-repo`). |
| `--cache-dir <dir>` | OS cache dir | Override external tailored specialist cache base directory (valid only with `--all-cache`). |
| `--home <dir>` | current home | Override user home directory for user-config and external cache resolution. |
| `--json` | `false` | Emit structured single-file or batch validation results as JSON. |

#### `maldrek skills promote <domain|path>`

Validate and promote a tailored specialist skill (selected by domain slug from the tailored store or by explicit `SKILL.md` file path) to user-level global harness skill directories (`--to global`) or Project Mode repository storage (`--to repo`). Runs mandatory fail-closed 5-gate validation before writing, stamps `promoted_from` and `promoted_at` YAML frontmatter provenance, refuses overwriting existing destinations unless `--force` is passed, blocks reserved `maldrek-*` names on global promotion, and fails closed in `excluded` mode or on `--to repo` in Global Mode.

| Flag | Default | Description |
| --- | --- | --- |
| `domain\|path` | *(required)* | Domain slug in the tailored store, or explicit path to a `SKILL.md` file (cannot combine an explicit file path with `--storage`). |
| `--to global\|repo` | `global` | Promotion destination: user-level global harness directories (`global`) or Project Mode `specialists.repo_dir` (`repo`). |
| `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--storage cache\|repo` | configured `specialists.storage` | Source store override (`cache` or `repo`) when promoting by domain slug (rejected with an explicit file path source). |
| `--harness <id>` / `--harnesses <id>` | configured or detected harnesses | Target harness ID(s) for `--to global` (repeatable or comma-separated; `--harnesses` is an alias for `--harness`). |
| `--home <dir>` | current home | Override user home directory for source cache, global promotion paths, and config resolution. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored specialist cache base directory. |
| `--force` | `false` | Overwrite an existing destination `SKILL.md` instead of failing closed. |
| `--dry-run` | `false` | Run validation and plan promotion actions (`would_promote` / `would_overwrite`) without writing files. |
| `--json` | `false` | Emit structured promotion results as JSON. |

#### `maldrek skills cache [list | prune | clear]`

Inspect, prune, or clear cached tailored specialist skills for a repository (defaults to `list` when invoked without a subcommand). All cache subcommands operate strictly on the external cache store (never mutating repository files), skip symlinks safely, and fail closed in `excluded` mode.

- **`list`** *(default)*: Lists cached tailored skills for the repository alongside their freshness classification (`fresh`, `stale_version`, `stale_fingerprint`, `stale_ttl`, `invalid`) and per-state summary counts.
- **`prune`**: Removes stale and invalid cached tailored skills for the repository while keeping `fresh` skills intact.
- **`clear`**: Removes all cached tailored skills for the repository without touching repository files.

| Flag | Default | Description |
| --- | --- | --- |
| `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`; persistent across `list`, `prune`, and `clear`). |
| `--home <dir>` | current home | Override user home directory for user-config and external cache path resolution (persistent across subcommands). |
| `--cache-dir <dir>` | OS cache dir | Override external tailored specialist cache base directory (persistent across subcommands). |
| `--json` | `false` | Emit structured cache results as JSON (persistent across subcommands). |

#### `maldrek skills sync-metadata [repo]`

Deterministically synchronize YAML frontmatter `maldrek_version`, `stack_manifest_hash`, and `rules_hash`—backfilling missing `recommended_model_tier` and `recommended_effort` from canonical embedded blueprints and safely auto-bumping any valid single-line tier/effort strictly below `DomainMinFloor` up to the domain's minimum floor while failing closed on malformed/vendor values and preserving valid above-floor customizations—across Project Mode `<repo_dir>/*/SKILL.md` team specialists in pure Go while strictly preserving `generated_at`, other frontmatter keys, line endings, and Markdown bodies verbatim (and failing closed on Gate D `missing_hard_blocker` across all 20 required specialist domains and `adversarial_mission_framing`). Enforces `os.Root` repository containment and symlink/junction blocking, writes atomically with full byte-snapshot rollback on mid-transaction write failure, and fails closed in `excluded` mode, Global Mode, or when `specialists.storage != "repo"`.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--home <dir>` | current home | Override user home directory for user-config resolution. |
| `--dry-run` | `false` | Preview which specialist files would be updated or unchanged without writing files. |
| `--json` | `false` | Emit structured sync-metadata results as JSON. |

#### Exit Codes

- **`0`**: Discovery, `blueprints` (including `--presets` or `--kind`), matching (including zero skills/matches, zero reviewable diff files, or `--preset`/`--domain` without pause), `tailor-brief` rendering, `validate` with `ok: true` (including non-strict freshness warnings), `promote` (including `--dry-run`), `cache`, or `sync-metadata` (including `--dry-run`) completed cleanly.
- **`1`**: Validation failure in `skills validate` (`ok: false`, with errors reported in table or `--json`), or any configuration, containment, symlink/FIFO/size/UTF-8, flag-combination, Excluded Mode, overwrite-without-`--force`, or skills error (`SkillsError`, `ConfigError`, `MarkerError`, unknown/empty harness ID, missing `--domain`, nonexistent or unresolvable repo/file path, combining `query` with `--from-diff`/`--preset`/`--domain`, combining `--from-diff` with `--preset`/`--domain`, `--base` without `--from-diff`, combining `--kind` with `--presets`, unknown `--kind`/`--preset`, `> 38` `--domain` slugs, empty/whitespace query, invalid `--base`, `--limit < 1`, `--storage repo`, `--to repo`, or `--all-repo` in Global Mode, `sync-metadata` outside Project Mode `storage = "repo"`, or combining `--storage` with an explicit promote file path).
- **`2`**: CLI usage error in `skills validate` on invalid flag/argument combinations (omitting `<path>` without `--all-repo`/`--all-cache`, combining `--all-repo` and `--all-cache`, passing `<path>`, `--domain`, or `--no-repo` alongside `--all-repo`/`--all-cache`, combining `--cache-dir` with `--all-repo`, or passing `--cache-dir` without `--all-cache`).
- **`3`**: `skills match --from-diff` or `skills match --preset` / `--domain` returned `pause_required == true` under `orchestration_mode != "single-agent"` (including fail-closed `invalid_repo_skill`, `tailor_missing = "prompt"`, or legacy `tailor_missing = "off"` with `require_specialist_skills = true`).

#### JSON Output Fields (`--json`)

- **`skills blueprints`**: `ok`, `mode` (`"project"` or `"global"`), `kind_filter?`, `count`, `blueprints` (`[{domain, title, kind, role, write_authority, mission, recommended_model_tier, recommended_effort, recommendation_source?, min_model_tier, min_effort, status, bound_path?, status_reason?}]`), `warnings`.
- **`skills blueprints --presets`**: `ok`, `mode` (`"project"` or `"global"`), `count`, `presets` (`[{name, description, mutating, detect_repo_stacks, phases: [{name, domains}], domains, execution_notes, single_agent_notes?}]`), `warnings`.
- **`skills list`**: `ok`, `count`, `harnesses_scanned`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog`, `warnings`, `skills` (`[{name, dir_name, category, description, recommended_model_tier?, recommended_effort?, path, harnesses, managed}]`).
- **`skills match <query>`**: `ok`, `query`, `matched`, `count`, `limit`, `harnesses_scanned`, `orchestration_mode`, `require_specialist_skills`, `recommended_specialist_catalog`, `warnings`, `matches` (`[{rank, score, matched_tokens, name, dir_name, category, description, recommended_model_tier?, recommended_effort?, path, harnesses}]`).
- **`skills match --from-diff`**: `ok`, `mode` (`"from-diff"`), `base_ref`, `limit`, `files`, `harnesses_scanned`, `warnings`, `domains` (`[{domain, query, files, matched, matches, source?, tailored_skill?, tailor_reason?, role?, write_authority?, recommended_model_tier?, recommended_effort?, recommendation_source?, tier_map_models?}]`, where `tailored_skill` is `{name, domain, path, storage, freshness, recommended_model_tier?, recommended_effort?, maldrek_version?, stack_manifest_hash?, rules_hash?, generated_at?}`), `unmatched_domains`, `require_specialist_skills`, `recommended_specialist_catalog`, `pause_required`, `orchestration_mode`, `tailor_missing`, `storage`, `min_match_score`, `tailor_required_domains` (`[{domain, reason, storage, target_path?, existing_path?, weak_match_name?, weak_match_score?, brief_command, validation_errors?}]`), `coordinator_model_routing?`, `coordinator_recommendation?` (`{tier, effort, phase, reason, binding?, tier_map_models?}`), `tier_map?`.
- **`skills match --preset / --domain`**: `ok`, `mode` (`"preset"` or `"domains"`), `preset?`, `preset_description?`, `mutating?`, `phases` (`[{name, domains}]`), `execution_notes`, `single_agent_notes?`, `detected_stack_domains`, `limit`, `harnesses_scanned`, `warnings`, `coordinator_model_routing?`, `coordinator_recommendation?` (`{tier, effort, phase, reason, binding?, tier_map_models?}`), `domains`, `unmatched_domains`, `require_specialist_skills`, `recommended_specialist_catalog`, `pause_required`, `orchestration_mode`, `tailor_missing`, `storage`, `min_match_score`, `tailor_required_domains`, `tier_map?`.
- **`skills tailor-brief`**: `ok`, `domain`, `kind`, `storage`, `target_path`, `out_path` *(omitted when not written via `--out`)*, `fingerprint`, `context`, `blueprint`, `changed_files`, `task`, `brief_markdown`, `warnings`.
- **`skills validate <path>`**: `ok`, `path`, `domain` *(omitted if unset)*, `meta` (`{name, description, tailored, domain, recommended_model_tier?, recommended_effort?, maldrek_version, stack_manifest_hash, rules_hash, generated_at, promoted_from?, promoted_at?}`), `freshness` *(omitted under `--no-repo`)*, `sections_found`, `errors` (`[{code, section?, message}]`), `warnings` (`[{code, section?, message}]`).
- **`skills validate --all-repo | --all-cache`**: `ok`, `mode`, `storage` (`"repo"` or `"cache"`), `target_dir`, `checked_count`, `passed_count`, `failed_count`, `results` (`[{domain, path, ok, meta, freshness?, sections_found, errors, warnings}]`), `warnings`.
- **`skills promote`**: `ok`, `domain`, `source_path`, `promoted_from`, `target`, `dry_run`, `promoted_at`, `actions` (`[{harness?, target_path, status}]`, where `status` is `"promoted"`, `"would_promote"`, `"overwritten"`, or `"would_overwrite"`).
- **`skills cache [list]`**: `ok`, `cache_dir`, `repo_id`, `skills` (`[{domain, path, storage, meta, freshness, reason?}]`), `warnings`, `counts` (`{fresh, stale_version, stale_fingerprint, stale_ttl, invalid}`).
- **`skills cache {prune, clear}`**: `ok`, `cache_dir`, `removed_domains`, `kept_domains`, `skipped` *(omitted when empty)*.
- **`skills sync-metadata`**: `ok`, `repo`, `dry_run`, `fingerprint`, `updated_files`, `unchanged_files`, `floor_bumps`, `warnings`.

### 12. `maldrek check-bar [repo]`

Run deterministic static Bar enforcement across Project Mode and zero-footprint Global Mode, checking `bar.protected_files`, `bar.blocked_new_globs`, universal 27-language `tests.check_doc_readers`, `bar.no_test_figures_in_docs` (covering both `docs.tests` and diff-added non-exempt `.md` lines), `specialist_generated_at` (for repo-stored specialists under `storage = "repo"`), `repo_specialists_fresh` (fail-closed Gate A–E + `stale_version`/`stale_fingerprint` check across `<repo_dir>/*/SKILL.md` under `storage = "repo"`, ignoring 30-day `stale_ttl`, never bypassed by `--allow-protected`), `intent_propagation` (same-turn propagation check when `docs.intent` changes without companion updates to `README.md` or `docs.how_it_works`), `git_hygiene`, `global_zero_footprint` (Global Mode), `unconfirmed_intent` (advisory `WARN`), `real_cases_only`, `findings_hygiene`, `nits_hygiene`, and diff-scoped static pre-screens (`secret_scan`, `python_compat`, advisory `perf_prescreen`, advisory `dedup_prescreen`, including bounded untracked new files in git repos—or strictly staged index changes when `--staged` is passed). Fails closed in `excluded` mode, on missing or non-directory repository paths, or on invalid/unresolvable explicit `--base` refs.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`; scopes `protected_files`, `blocked_new_globs`, `specialist_generated_at`, `intent_propagation`, and pre-screen diffs to package subdirs in monorepos). |
| `--base <ref>` | configured `git.default_branch` | Base git ref to diff against for `protected_files`, `blocked_new_globs`, `specialist_generated_at`, `intent_propagation`, and static pre-screens (rejects empty, leading-`-`, whitespace, control-char, or unresolvable explicit refs). |
| `--staged` | `false` | Scope diff-based Bar checks and pre-screens strictly to staged index changes (`git diff --cached`) instead of `<base>..HEAD` plus working tree. |
| `--allow-protected` | `false` | Downgrade modified `bar.protected_files` and `bar.blocked_new_globs` violations from `FAIL` to advisory `WARN` after explicit owner approval (does not bypass `specialist_generated_at` or `repo_specialists_fresh`). |
| `--no-prescreens` | `false` | Skip diff-scoped static pre-screens (`secret_scan`, `python_compat`, advisory `perf_prescreen`, advisory `dedup_prescreen`). |
| `--home <dir>` | current home | Override user home directory for user-config resolution. |
| `--json` | `false` | Emit structured JSON output. |

#### Exit Codes

- **`0`**: All executed Bar and static pre-screen checks returned `PASS` or advisory `WARN`.
- **`1`**: At least one check returned `FAIL`, or a fatal error occurred (`CheckBarError`, `ConfigError`, `MarkerError`, excluded/missing/non-directory repo, or invalid/unresolvable explicit `--base`).

#### Automated Bar Checks (17 Ordered Gates)

| # | Check | Status Semantics |
| --- | --- | --- |
| 1 | `protected_files` | Project Mode only (`PASS` skipped in Global Mode or when `bar.protected_files` is empty). Governed by `bar.protected_files_mode` (`"off"` -> `PASS`, `"advisory"` -> `WARN`, `"enforce"` -> `PASS` with active branch-scoped approval, `WARN` with `--allow-protected`, `FAIL` otherwise). Inspects both committed `merge-base..HEAD` diffs (`git diff --name-status -z`, falling back to `<base>..HEAD` on disjoint histories) and staged/working-tree changes (`git status --porcelain -z --untracked-files=all`, or strictly staged `git diff --cached` under `--staged`), catching renames/copies on either side, matching paths according to `git config core.ignorecase`, and preserving literal POSIX backslashes. Returns `WARN` on non-git Project repos or unborn `HEAD`/missing default base ref (working tree still inspected), and `PASS` when clean. |
| 2 | `blocked_new_globs` | Project Mode only (`PASS` skipped in Global Mode or when `bar.blocked_new_globs` is empty). Governed by `bar.protected_files_mode` (`"off"` -> `PASS`, `"advisory"` -> `WARN`, `"enforce"` -> `PASS` with active branch-scoped approval, `WARN` with `--allow-protected`, `FAIL` otherwise). Inspects committed `merge-base..HEAD` additions, staged additions, untracked files, and intent-to-add (`git add -N`) paths (or strictly staged additions under `--staged`; `hooks run pre-push` additionally enforces committed `HEAD` additions via `CheckCommittedHead: true` so uncommitted working-tree deletions cannot mask committed violations) against ordered `!` negation `doublestar/v4` globs, verifying base-tree existence (case-insensitively when `core.ignorecase=true`) so modifying existing files passes while populating `blocked_new_violations`. |
| 3 | `doc_readers` | Runs universal 27-language doc-reader scanning (`testparity.FindDocReaderTests`, honoring `tests.roots` and `tests.ignore_globs`) across both Project and Global modes, flagging tests that read repository Markdown docs (`README.md`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, `ACCESSIBILITY.md`, `docs/*.md`), skill/instruction files (`skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/instructions/*.md`, `.junie/guidelines.md`, `.cursor/rules/*.mdc`), or sibling test files across all 27 canonical languages via `testparsers.MatchesTestPath` (excluding self-reads and synthetic `testdata`/`fixtures`/`__fixtures__` or temp-dir fixtures; `PASS` when disabled via `tests.check_doc_readers = false` or zero violations; `FAIL` on doc-reader violations or parse errors). |
| 4 | `no_test_figures_in_docs` | Project Mode only (`PASS` skipped in Global Mode or when `bar.no_test_figures_in_docs = false`). Enforces symlink containment on `docs.tests` (single file or directory, skipping `README.md` and symlinks) and also scans diff-added lines in non-exempt `.md` files for leaked concrete test figures. Skips cleanly with `PASS` when `docs.tests` does not exist yet and `bar.require_tests_doc_parity = false` (still scanning diff-added non-exempt `.md` files and failing on leaked figures, and emitting `WARN` when `docs.tests` is missing with `bar.require_tests_doc_parity = true`), skips Markdown headings, fenced/inline code, and safe technical tokens (ratios like `1:1`, standards/versions like `UTF-8`/`RFC 3629`/`Python 3.11`/`v1.2`), permits ISO calendar dates (`YYYY-MM-DD`) when `bar.real_cases_only = true` (while currency, percentages, numeric quantities, and decimals remain flagged), and returns `FAIL` on leaked concrete test figures (`currency`, `percentage`, `iso_date`, `quantity_with_unit`, `decimal_number` in `docs.tests`; `currency`, `test_count_figure`, `decimal_percentage` on diff-added non-exempt `.md` lines) or parse/symlink errors (`PASS` when clean). |
| 5 | `specialist_generated_at` | Project Mode with `[maldrek.specialists].storage = "repo"` only. Inspects modified existing `<repo_dir>/<domain>/SKILL.md` files and fails closed (`FAIL`) if YAML frontmatter `generated_at` changed without a Markdown body edit (such as version-only or frontmatter-only metadata refreshes) or if the Markdown body changed without updating `generated_at`. Never bypassed by `--allow-protected`. Skips cleanly with `PASS` for newly added or deleted specialists, `storage = "cache"`, Global Mode, or non-git directories. |
| 6 | `repo_specialists_fresh` | Project Mode with `[maldrek.specialists].storage = "repo"` only. Validates every `<repo_dir>/*/SKILL.md` file fail-closed across Gates A–E (including Gate D `missing_hard_blocker` verifying that all 20 required specialist domains—all 18 repo-tailored domains plus `specialist-author` and `debugger`—mirror every `(Hard Blocker)` heading in unmanaged `AGENTS.md`, reading staged `AGENTS.md` under `--staged`, plus `adversarial_mission_framing`) plus `stale_version` and `stale_fingerprint` (ignoring 30-day `stale_ttl`; never bypassed by `--allow-protected`), populating `repo_specialist_freshness_violations` on failure (run `maldrek skills sync-metadata` for metadata-only fingerprint/version/tier-backfill syncs; body drift requires updating both the specialist Markdown body and `generated_at`). Skips cleanly with `PASS` for `storage = "cache"`, Global Mode, or when no repo specialists exist. |
| 7 | `intent_propagation` | Project Mode git repositories only. Verifies same-turn propagation when `docs.intent` changes across `<base>..HEAD` or the working tree (or staged changes under `--staged`, supporting both single-file and `--team` directory-mode `docs.intent` / `docs.how_it_works` layouts, matching descendant edits inside directory targets while excluding `docs.intent` edits if `docs.how_it_works` encloses it)—returning `FAIL` if neither existing `README.md` nor `docs.how_it_works` was updated in the same diff, advisory `WARN` if only one of the two existing targets was updated, and `PASS` when all existing targets were updated, neither target exists in the repo, `docs.intent` is unchanged, or in Global Mode / non-git / unborn-`HEAD` repos. |
| 8 | `git_hygiene` | Checks staged `git.blocked_staged_globs`, tracked/unignored `.maldrek.local.toml`, and dirty default-branch hygiene (`PASS` when clean or non-git in Global Mode; `FAIL` on staged blocked files or tracked `.maldrek.local.toml`). |
| 9 | `global_zero_footprint` | Global Mode only (`PASS` skipped in Project Mode). Fails closed (`FAIL`) if any Maldrek repo-footprint artifact (`.maldrek.toml`, `.maldrek/specialists/`, `docs/findings.md`, `docs/nits/`, or managed `<!-- maldrek:start -->` markers) was newly written into the repository. |
| 10 | `unconfirmed_intent` | Project Mode only (`PASS` skipped in Global Mode). Scans `docs.intent` for unresolved `(Inferred — confirm)` tags and emits an advisory `WARN` in `check-bar` / `sweep-prep`. |
| 11 | `real_cases_only` | Active when `bar.real_cases_only = true` (`PASS` skipped when disabled). Enforces verified real-case provenance markers in changed test cases and `docs.tests` (`FAIL` when provenance is missing). |
| 12 | `findings_hygiene` | Project Mode when `docs.findings` is enabled and Global Mode `external` (`PASS` skipped when `workflow.findings_hygiene_mode = "off"` — `light` profile default — Global `chat` mode, `excluded`, or when disabled). Validates active findings ledger structural integrity (duplicate IDs, unknown statuses, malformed rows, mixed active branches, missing drop reasons, deleted committed `Dropped` rows, active non-dropped findings missing `bar.real_cases_only` provenance when `bar.real_cases_only = true` in Project Mode, and—in single-file ledgers—failing closed whenever a branch stamped `Completed` retains uncleared non-dropped active rows; `FAIL` on integrity violations; any conditional `non_convergence` diagnostic on 2+ consecutive same-file rounds honors `workflow.non_convergence_mode` — `"off"` skips cleanly in `check-bar`/`doctor`/`sweep-prep`, `"advisory"` warns, and `"enforce"` keeps non-blocking `WARN` in `check-bar`/`doctor` for CI while `sweep-prep` fails closed unless `--ack-non-convergence` is passed, whereas `findings list` always surfaces raw `non_convergence_warnings` diagnostically). |
| 13 | `nits_hygiene` | Project Mode when `docs.nits_dir` is enabled and Global Mode `external` (`PASS` skipped when `workflow.findings_hygiene_mode = "off"` — `light` profile default — Global `chat` mode, or when `docs.nits_dir = ""`; `"advisory"` downgrades `FAIL` to `WARN` unless `--strict` is passed; fails closed in `excluded` mode). Runs `nits.LintNits`: `FAIL` on monolithic nits files (`nits.md`, `docs/nits.md`, `<nits_dir>.md`), non-empty category files missing a table (`missing_table`), malformed/truncated table rows (`malformed_row`), unrecognized statuses (`unknown_status`), duplicate explicit IDs (`duplicate_id`), symlinks/junctions, escapes, or read errors; advisory `WARN` on duplicate open fingerprints (`duplicate_open_fingerprint`) or `exempt_review_files_drift`. |
| 14 | `secret_scan` *(git repos; skipped under `--no-prescreens`)* | Scans non-exempt `merge-base..HEAD`, working-tree, and bounded untracked added lines (or strictly staged changes under `--staged`) for PEM private keys, high-confidence provider tokens, and non-placeholder URL credentials with mandatory redaction (`FAIL` on matches; zero inline ignore bypasses; never exempts `.maldrek*.toml`; stays active even when `bar.security_audit = false` or `bar.security_audit_mode = "off"`; `PASS` when clean). |
| 15 | `python_compat` *(git repos; skipped under `--no-prescreens`)* | Reads `[project].requires-python` from a target Python repository's `pyproject.toml` and statically verifies changed `.py` files in pure Go (PEP 701 `<3.12` f-string backslash/same-quote, PEP 695, and PEP 654 syntax checks; `FAIL` on incompatibilities; `PASS` when compatible or skipped). |
| 16 | `perf_prescreen` *(git repos; skipped under `--no-prescreens`)* | Advisory (`WARN`-only, never `FAIL`) static performance pre-screen on non-test/non-doc source diffs flagging nested-quantifier ReDoS regexes, unbounded whole-file reads without nearby size guards, pure-Go Python scope/call analysis for hot-loop calls (`perf_hot_loop_call`) and `async def` blocking I/O (`perf_async_blocking_io`), and extension/glob-scoped cross-stack rules across all 27 languages + 9 companion formats (`perf_web_render_blocking`, `perf_web_img_dimensions`, `perf_web_layout_thrash`, `perf_mobile_main_thread_block`, `perf_desktop_sync_ipc`, `perf_game_frame_hotspot`, `perf_data_antipattern`, `perf_async_blocking_io`, `perf_lang_antipattern`; `PASS` skipped when `bar.performance_audit = false` or `bar.performance_audit_mode = "off"`, or `PASS` when clean). |
| 17 | `dedup_prescreen` *(git repos; skipped under `--no-prescreens`)* | Advisory (`WARN`-only, never `FAIL`) pure-Go Type-1 exact (`dedup_type1_exact`) and Type-2 token-normalized (`dedup_type2_normalized`) diff-vs-diff, same-file, and diff-vs-repo duplication detector across separate production (`simplify.min_lines = 8`) and test (`simplify.test_min_lines = 15`) partitions (`simplify.min_tokens = 50`; honors `[maldrek.simplify].dedup_prescreen`, `simplify.ignore_globs`, and `bar.exempt_review_files` with mandatory secret redaction; `PASS` skipped when `simplify.dedup_prescreen = false`, or `PASS` when clean). |

#### JSON Output Fields (`--json`)

`ok`, `mode`, `repo`, `base_ref`, `allow_protected`, `checks` (`[{name, status, detail}]`), `protected_violations` (`[path]`), `blocked_new_violations` (`[path]`), `doc_readers` (`[{file, test_name, line, doc_ref, language}]`), `figure_violations` (`[{file, line, match, reason, excerpt}]`), `specialist_generated_at_violations` (`[{file, reason, base_generated_at?, current_generated_at?}]`), `repo_specialist_freshness_violations` (`[{file, domain?, freshness, reason}]`), `prescreen_findings` (`[{category, rule_id, severity, path, line, summary, snippet}]`), `parse_errors`.

### 13. `maldrek scaffold-ci [repo]`

Generate hardened, SHA-pinned, least-privilege, `persist-credentials: false`, expression-injection-free GitHub Actions CI workflows for a Project Mode repository (loads shared `.maldrek.toml` only, ignoring local and user config layers). Enforces Project Mode (never writes in Global or Excluded Mode—fails closed when `.maldrek.toml` is missing), validates the base branch against the strict ASCII allowlist `[A-Za-z0-9._/-]+`, pre-validates `.github`, `.github/workflows`, and workflow target paths against symlinks and non-directory/non-regular-file targets before any I/O, and preserves customized workflow files unless `--force` is passed.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`). |
| `--with-check-bar` | `false` | Include an automated `check-bar --base "origin/${BASE_BRANCH}" --json` step in `.github/workflows/maldrek-ci.yml` (enables `fetch-depth: 0` on checkout and avoids duplicating `--doc-readers-only` when parity is disabled). |
| `--base-branch <name>` | configured `git.default_branch` | Override the base branch used in workflow triggers, concurrency guards, and `check-bar` / `workflow_dispatch` checks (validated strictly before embedding in YAML). |
| `--pin-version <vX.Y.Z\|current>` | none (floating `/releases/latest`) | Pin scaffolded workflow binary downloads to an explicit SHA-256-verified release tag (`vX.Y.Z`) or `current` (resolving to the running `maldrek` CLI version) instead of floating `/releases/latest`. |
| `--check` | `false` | Read-only drift detection comparing committed `.github/workflows/maldrek-*.yml` files against `.maldrek.toml` without writing; exits `1` on drift or containment errors. Mutually exclusive with `--force` and `--dry-run`. |
| `--force` | `false` | Overwrite existing workflow files when rendered content differs (default skips modified files cleanly without clobbering). Mutually exclusive with `--check`. |
| `--dry-run` | `false` | Preview planned workflow actions (`created`, `updated`, `unchanged`, `skipped`) without writing files or creating `.github/workflows`. Mutually exclusive with `--check`. |
| `--json` | `false` | Emit structured JSON output. |

#### Generated Workflow Paths

- **`.github/workflows/maldrek-ci.yml`** *(always generated)*: Uses top-level `permissions: { contents: read }`, SHA-pinned `actions/checkout` (`persist-credentials: false`, plus `fetch-depth: 0` with `--with-check-bar`), a self-contained `Install maldrek binary` step that downloads the static Linux `amd64` Go release archive and `checksums.txt` over TLS 1.2+ and verifies the SHA-256 digest fail-closed before extracting into `${RUNNER_TEMP}/maldrek-bin/maldrek` (zero `uv`/`uvx`/Python/PyPI; optionally pinned via `MALDREK_VERSION`), `timeout-minutes: 10`, concurrency cancellation for non-base refs, and zero `${{ }}` expression interpolation inside `run:` blocks. Runs `sync --check --json`, `doctor --allow-missing-specialists --json`, `check-tests --json` (when `bar.require_tests_doc_parity = true`) or `check-tests --doc-readers-only --json` (when parity is `false`, `tests.check_doc_readers = true`, and `--with-check-bar` is not set), plus env-bound `check-bar --base "origin/${BASE_BRANCH}" --json` when `--with-check-bar` is passed.

#### Exit Codes

- **`0`**: Workflow scaffolding (or `--dry-run` preview) succeeded—including when existing workflows are `unchanged` or `skipped` without `--force`.
- **`1`**: Validation, Project Mode, containment, or I/O error (`ScaffoldCIError`, `ConfigError`, `MarkerError`, missing `.maldrek.toml`, invalid `--base-branch`, or symlinked/invalid `.github` / `.github/workflows` / workflow paths).

#### JSON Output Fields (`--json`)

`ok`, `repo`, `base_branch`, `dry_run`, `force`, `actions` (`[{path, action, byte_size, detail}]`, where `action` is `"created"`, `"updated"`, `"unchanged"`, or `"skipped"`).

### 14. `maldrek findings {record, drop, complete, archive, list}`

Deterministically manage and inspect findings ledger entries across Project single-file (`docs/findings.md`), Project per-branch directory (`docs/findings/<branch-slug>.md`), and zero-footprint Global Mode (`chat` / `external`). Resolves effective configuration for `docs.timezone`, `docs.clock_format`, `hygiene.max_followups_before_checkin`, and Global `state_mode`; mutating subcommands (`record`, `drop`, `complete`, `archive`) fail closed in `excluded` mode or when `docs.findings = ""` in Project Mode, while read-only `list` returns cleanly with `exists = false` in `excluded`, Global `chat`, disabled (`docs.findings = ""`), or missing-file states. Enforces non-deletion of `Dropped` rows with mandatory reasons, linear-time GFM pipe escaping, dynamic backtick spans, symlink/junction containment, `fsutil.ReadRegularUTF8Bounded` reads, owner-only `0o700`/`0o600` permissions for Global `external` state, `git cat-file blob` inspection under `--staged`, and atomic writes.

#### `maldrek findings record [repo]`

Record a new finding row or update an existing finding ID in place (auto-scaffolding the target file if absent and preserving 3- or 5-column layouts). Rejects deletion statuses (`delete`, `deleted`, `remove`, `removed`).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--id <id>` | *(required)* | Unique finding ID. |
| `--status <status>` | *(required)* | Finding status (never deletes rows). |
| `--summary <text>` | *(required)* | Concise finding summary. |
| `--triage <value>` | `""` | Optional triage column value (e.g., `Keep`). |
| `--bar <value>` | `""` | Optional Bar category column value. |
| `--real-case <citation>` | `""` | Optional verified real-case citation (`<entity> <YYYY-MM-DD> <source>`) appended to Summary; required for non-exempt active findings when `bar.real_cases_only = true` in Project Mode unless `--summary` already includes date and source (mutually exclusive with `--guard-invariant`). |
| `--guard-invariant <ref>` | `""` | Optional `docs.intent` or safety guard reference exempting this finding under `bar.real_cases_only = true` (non-empty, non-placeholder; mutually exclusive with `--real-case`). |
| `--branch <name>` | auto-detected git branch | Branch name override (required in per-branch directory mode if not on a branch). |
| `--branch-status <text>` | none | Optional status text to update in the Current Branch table. |
| `--step <heading>` | none | Optional timestamped step bullet heading to insert in the active branch section. |
| `--dry-run` | `false` | Preview without writing files. |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output. |

#### `maldrek findings drop [repo]`

Mark an existing finding `Dropped` in place—or append a new `Dropped` row—with a mandatory non-empty reason and configured timestamp (never deletes rows).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--id <id>` | *(required)* | Finding ID to mark `Dropped`. |
| `--reason <text>` | *(required)* | Mandatory non-empty reason for dropping the finding. |
| `--summary <text>` | `""` | Optional summary override. |
| `--branch <name>` | auto-detected git branch | Branch name override. |
| `--dry-run` | `false` | Preview without writing files. |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output. |

#### `maldrek findings complete [repo]`

Stamp branch completion with the configured timestamp, optional merge commit SHA, and summary—updating the Current Branch status table, in single-file mode upserting any existing unmerged row for the same branch in `## Completed Branches` in place (avoiding duplicate rows when completing a branch before and after merge) or prepending a new row when none exists, and clearing non-dropped active branch finding rows (`Fixed`/`Closed`/`Open Follow-Up`) by default while preserving all `Dropped` rows and their reasons verbatim (pass `--keep-active` to opt out; combining `--clear-active` and `--keep-active` fails closed).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--summary <text>` | *(required)* | Completion summary for the branch. |
| `--branch <name>` | auto-detected git branch | Branch name override (required if not on a branch). |
| `--merge-commit <sha>` | `""` | Optional hexadecimal merge commit SHA (7–64 hex characters). |
| `--clear-active` | `true` | Clear non-dropped active branch finding rows (`Fixed`/`Closed`/`Open Follow-Up`) while preserving all `Dropped` rows and their reasons verbatim (default `true`; mutually exclusive with `--keep-active` — combining both fails closed). |
| `--keep-active` | `false` | Opt out of clearing non-dropped active branch finding rows when stamping completion (mutually exclusive with `--clear-active` — combining both fails closed). |
| `--force` | `false` | Override open-findings, ledger-integrity, and missing `bar.real_cases_only` provenance refusal when stamping branch completion. |
| `--dry-run` | `false` | Preview without writing files. |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output. |

#### `maldrek findings archive [repo]`

In single-file mode, moves completed branch rows older than `--keep-recent` into sibling `findings-archive.md` (writing archive first, deduplicating exact lines, preserving `Dropped` rows, and rejecting `--delete`). In per-branch directory mode, atomically moves `<docs.findings>/<branch-slug>.md` to `<docs.findings>/archive/<branch-slug>.md` (or deletes it when `--delete` is passed; never targets `README.md`). No-op with zero writes in Global Mode (`chat`).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--branch <name>` | auto-detected git branch | Branch name for per-branch findings directory mode. |
| `--delete` | `false` | Delete a per-branch findings file instead of moving to `archive/` (rejected in single-file mode). |
| `--keep-recent <int>` | `0` | Number of newest `Completed Branches` rows to retain in single-file mode (`>= 0`). |
| `--dry-run` | `false` | Preview without writing files. |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output. |

#### `maldrek findings list [repo]`

Read-only deterministic listing, filtering, structural-integrity, and non-convergence hygiene summary of active findings ledger entries (parsing active findings tables before `## Completed Branches`). Classifies `Closed`, `Resolved`, `Done`, `Fixed`, and `Verified` statuses as `closed`, computes `total_count`, `open_count`, `closed_count`, `dropped_count`, and `open_followup_count` across all active rows (before `--status` filters `items`), evaluates `followup_checkin_required` against `hygiene.max_followups_before_checkin`, flags any `Dropped` rows missing a reason in `missing_drop_reasons` (emitted as `WARN` rows in table output), flags active non-dropped non-exempt findings missing structured date-and-source provenance when `bar.real_cases_only = true` in Project Mode in `missing_real_case_provenance` (emitted as `WARN` rows in table output and surfaced in `sweep-prep --pre-commit` `prior_findings`), detects ledger-integrity anomalies (`duplicate_ids`, `unknown_statuses`, `malformed_rows`, `mixed_active_branches`), and flags 2+ consecutive review rounds touching the same file (`non_convergence_warnings`, `non_convergence_warning`; always surfaced as non-blocking `WARN` in `findings list`, while `doctor`, `check-bar`, and `sweep-prep` honor `workflow.non_convergence_mode` — `"off"` skips cleanly, `"advisory"` warns, and `"enforce"` keeps non-blocking `WARN` in `doctor`/`check-bar` for CI while `sweep-prep` fails closed unless `--ack-non-convergence` is passed after an owner check-in). Returns cleanly with `exists = false` in `excluded`, Global `chat`, disabled (`docs.findings = ""`), or missing-ledger states.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Exact target repository directory (no upward walk). |
| `--status all\|open\|closed\|dropped\|followup` | `all` | Filter returned finding `items` by status category (counts and hygiene gates still evaluate all active rows). |
| `--branch <name>` | auto-detected git branch | Branch name override for per-branch findings directory mode. |
| `--home <dir>` | current home | Override user home directory. |
| `--json` | `false` | Emit structured JSON output. |

#### Exit Codes

- **`0`**: Action, read-only `list`, `--dry-run`, or Global `chat` preview succeeded cleanly.
- **`1`**: Validation, configuration, storage, containment, or I/O error (`FindingsError`, `ConfigError`, invalid `--status` filter on `list`, `excluded` mode or disabled `docs.findings = ""` on mutating subcommands, disallowed deletion status, empty `--reason`, invalid `--merge-commit`, `--delete` in single-file mode, negative `--keep-recent`, reserved branch slug, or symlink/junction target).

#### JSON Output Fields (`--json`)

- **Mutating subcommands (`record`, `drop`, `complete`, `archive`):** `ok`, `action` (`"record"`, `"drop"`, `"complete"`, or `"archive"`), `mode`, `state_mode`, `storage_mode` (`"single_file"`, `"per_branch_dir"`, or `"chat"`), `file`, `archive_file`, `branch`, `finding_id`, `status`, `real_case` (omitted when empty), `guard_invariant` (omitted when empty), `timestamp`, `created_file`, `updated_existing`, `archived_count`, `deleted`, `written`, `dry_run`, `rendered_markdown`, `detail`.
- **`findings list`:** `ok`, `mode`, `state_mode`, `storage_mode` (`"single_file"`, `"per_branch_dir"`, `"chat"`, `"disabled"`, or `"excluded"`), `file`, `branch`, `exists`, `status_filter`, `total_count`, `open_count`, `closed_count`, `dropped_count`, `open_followup_count`, `max_followups_before_checkin`, `followup_checkin_required`, `missing_drop_reasons`, `missing_real_case_provenance`, `duplicate_ids`, `unknown_statuses`, `malformed_rows`, `mixed_active_branches`, `non_convergence_warnings`, `non_convergence_warning`, `items` (`[{id, triage, bar, status, summary, category}]`).

### 15. `maldrek sweep-stamp [repo]`

Stamp a completed review, audit, triage, or pre-commit fix-verification pass onto the repository's external, zero-footprint sweep receipt (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/sweeps/<tree-hash>.json` on POSIX or `%LOCALAPPDATA%\maldrek\repos\<repo-id>\sweeps\<tree-hash>.json` on Windows, respecting `--home` and `fsutil.EnsureContained` / `fsutil.WriteFileAtomic` symlink-safe atomic writes). Requires a pending receipt created by `maldrek sweep-prep` for the exact current `non_exempt_tree_hash` (except `--pre-commit --pass fix-verify`, which initializes a minimal receipt if none exists yet). Fails closed in `excluded` mode, on invalid `--pass` or `--severity-tally` formats, on negative `--findings`, on symlinked/oversized receipt stores, or when no pending receipt exists for the live non-exempt diff hash.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`; positional `[repo]` and `--repo` are mutually exclusive). |
| `--home <dir>` | current home | Override user home directory for user-config and external receipt store resolution (ignores out-of-home ambient `$XDG_STATE_HOME` / `%LOCALAPPDATA%`). |
| `--base <ref>` | configured `git.default_branch` | Base git ref to diff against (inferred in Global Mode). |
| `--pass <name>` | *(required)* | Pass to stamp: `code-review`, `security-audit`, `performance-audit`, `refactoring`, `verifier`, `release-manager`, `triage`, or `fix-verify`. |
| `--agent-id <id>` | `""` | Identifier of the agent or hat that executed this pass (required non-empty on both `triage` and every stamped reviewer pass—`code-review`, `security-audit`, `performance-audit`, `refactoring`, `verifier`, `release-manager`—with `triage`'s `agent_id` differing from every reviewer pass under Hard Ban #3 when `workflow.independent_triage = true` and `orchestration_mode != "single-agent"`). |
| `--loaded-skill <name>` | `""` | Specialist skill cited during this pass. Required non-empty and non-`maldrek-*` strictly when `orchestration_mode != "single-agent"` and `require_specialist_skills = true` (falling back to profile defaults: `strict = true`, `standard = false`, `light = false`); advisory otherwise. |
| `--model-tier <tier\|fallback>` | `""` | Model capability tier used for this pass (`lightweight`, `standard`, `flagship`, `frontier`, or `fallback`). `StampPass` immediately enforces `ModelTierMeetsFloor` / `EffortMeetsFloor` and cross-checks observed `spawn_log.json` spawns (failing closed on contradictions). Strictness follows `[maldrek.specialists].{model_floor_enforcement,require_explicit_model}` under `model_routing != "inherit"`: `model_floor_enforcement = "enforce"` rejects explicit below-floor tier/effort (and requires `--fallback-reason` when `require_explicit_model = "always"` with `tier_map` configured on non-`lightweight` `minTier` floors), `"advisory"` warns non-blockingly on below-floor values, and `"off"` skips floor enforcement; omitted flags follow `specialists.require_explicit_model` (`"always"` requires non-empty, `"with_tier_map"` requires when `tier_map` is configured, `"off"` is advisory). |
| `--effort <level\|fallback>` | `""` | Reasoning effort level used for this pass (`low`, `medium`, `high`, `xhigh`, or `fallback`). `StampPass` immediately enforces `EffortMeetsFloor` and cross-checks observed `spawn_log.json` spawns. Strictness follows `[maldrek.specialists].{model_floor_enforcement,require_explicit_model}` under `model_routing != "inherit"`: `model_floor_enforcement = "enforce"` rejects explicit below-floor effort (and requires `--fallback-reason` when `require_explicit_model = "always"` with `tier_map` configured on non-`low` `minEffort` floors), `"advisory"` warns non-blockingly on below-floor values, and `"off"` skips floor enforcement; omitted flags follow `specialists.require_explicit_model` (`"always"` requires non-empty, `"with_tier_map"` requires when `tier_map` is configured, `"off"` is advisory). |
| `--fallback-reason <text>` | `""` | Human-readable reason recorded when `--model-tier fallback` or `--effort fallback` is used when `specialists.model_floor_enforcement = "enforce"` and `specialists.require_explicit_model = "always"` with `tier_map` configured. |
| `--findings <int>` | `0` | Non-negative count of kept findings recorded by this pass (must be `0` to clear `sweep-verify` and delivery). |
| `--architect-required` | `false` | Explicitly flag `S7A -> S7B` architect revision escalation (accepted only on `--pass triage` with `--findings > 0`; persisted on `PassStamp.ArchitectRequired` and `BranchWorkflowState.ArchitectRequired`). |
| `--severity-tally <C/H/M/L>` | `""` | `C/H/M/L` severity tally of four non-negative integers (required `0/0/0/0` on `security-audit` and `performance-audit` when `workflow.independent_triage = true`; any non-zero count fails verification). |
| `--pre-commit` | `false` | Mark this stamp as a Round 2+ pre-commit fix-verification pass (when paired with `--pass fix-verify`, allows creating a minimal receipt before `sweep-prep`). |
| `--siblings-checked <int>` | unset | Count of sibling files/callers inspected for whole-class verification on `--pre-commit --pass fix-verify` (persisted on `PassStamp`). Profile-scaled enforcement in `VerifyPreCommitFixVerify` on `git commit` follows `workflow.siblings_checked_mode`: `"enforce"` fails closed unless `--siblings-checked >= 1`, or `0` paired with a non-empty `--sibling-scope-note`; `"advisory"` emits a warning when omitted; `"off"` skips the check. |
| `--sibling-scope-note <text>` | `""` | Secret-redacted rationale explaining sibling-class scope (required when `--siblings-checked 0` is stamped on `--pre-commit --pass fix-verify` when `workflow.siblings_checked_mode = "enforce"`; persisted on `PassStamp`). |
| `--json` | `false` | Emit structured JSON output with guaranteed non-nil slices and defense-in-depth secret redaction. |

#### Exit Codes

- **`0`**: Pass stamp recorded cleanly.
- **`1`**: Operational, validation, policy, or persistence error (`ReceiptError`, `ConfigError`, `excluded` mode, missing pending receipt, unknown pass, negative `--findings`, invalid `--severity-tally`, or symlink/oversize receipt store error).
- **`2`**: CLI usage error (missing required `--pass`, combining positional `[repo]` with `--repo`, or unknown flag).

#### JSON Output Fields (`--json`)

`ok`, `mode`, `pass`, `head_sha`, `non_exempt_tree_hash`, `receipt_path`, `required_review_passes`, `completed_passes`, `missing_passes`.

### 16. `maldrek sweep-verify [repo]`

Verify fail-closed that the external, zero-footprint sweep receipt for the repository's live `non_exempt_tree_hash` satisfies every required review pass (`code-review`, triggered or `always`-mode `security-audit`/`performance-audit`/`refactoring`/`verifier`/`release-manager`, and `triage` when `workflow.independent_triage = true`), confirms all stamped passes are clean (`findings = 0`, required `0/0/0/0` `--severity-tally` on `security-audit`/`performance-audit` when `workflow.independent_triage = true`, zero non-zero `C/H/M/L` severity counts, and non-empty non-`maldrek-*` `--loaded-skill` when `require_specialist_skills = true` and `orchestration_mode != "single-agent"`), validates stamped `model_tier` and `effort` against each pass's anti-weakening minimum floor (`skills.ResolveEffectiveDomainFloor`, honoring user `specialists.tier_map.<harness>.domains.<domain>` overrides, mapping `fix-verify` to `triage`'s `standard`/`high` floor — enforcing `model_floor_enforcement` (`"enforce"` fails closed in `issues` on explicit below-floor or invalid values, `"advisory"` emits non-blocking `warnings`, `"off"` skips floor checks) and `require_explicit_model` (under `model_routing != "inherit"`: `"always"` fails closed on omitted `model_tier`/`effort`, `"with_tier_map"` fails closed only when `tier_map` is configured, `"off"` stays advisory; and when `model_floor_enforcement = "enforce"` + `require_explicit_model = "always"` with `tier_map` configured, fails closed on `fallback` without `--fallback-reason` on non-`lightweight` `minTier` or non-`low` `minEffort` floors), while emitting non-blocking advisory `warnings` when advisory-omitted or `fallback`), cross-verifies observed `spawn_log.json` spawns against stamped `model_tier`/`effort` claims (failing closed on contradictions), enforces Hard Ban #2 (any non-exempt post-sweep edit changes `non_exempt_tree_hash` and invalidates the receipt while exempt-only ledger/nit commits preserve it), and enforces Hard Ban #3 (non-empty `agent_id` values required on both `triage` and every stamped reviewer pass—`code-review`, `security-audit`, `performance-audit`, `refactoring`, `verifier`, `release-manager`—with `triage`'s `agent_id` differing from every reviewer pass, when `workflow.independent_triage = true` and `orchestration_mode != "single-agent"`). Returns `ok: true` cleanly in `excluded` mode, on Global Mode non-git directories, and on zero-change exits (exempt-only diffs).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward to nearest `.maldrek.toml`; positional `[repo]` and `--repo` are mutually exclusive). |
| `--home <dir>` | current home | Override user home directory for user-config and external receipt store resolution. |
| `--base <ref>` | configured `git.default_branch` | Base git ref to diff against (inferred in Global Mode). |
| `--head <ref>` | `HEAD` | Git commit SHA or ref to verify instead of `HEAD` (used by `maldrek hooks run pre-push` to verify each pushed ref's local commit SHA). |
| `--json` | `false` | Emit structured JSON output with guaranteed non-nil slices and defense-in-depth secret redaction. |

#### Exit Codes

- **`0`**: Verification passed (`ok: true`, including `excluded` mode and zero-change exits).
- **`1`**: Verification failed (`ok: false` — missing receipt, unstamped/failing required passes including `refactoring`, `verifier`, or `release-manager`, non-zero findings or severity tally, explicit below-floor `model_tier`/`effort`, or Hard Ban #3 violation) or fatal store/containment error (symlink/junction or oversized receipt file).
- **`2`**: CLI usage error (combining positional `[repo]` with `--repo` or unknown flag).

#### JSON Output Fields (`--json`)

`ok`, `mode`, `base_ref`, `head_sha`, `non_exempt_tree_hash`, `zero_change_exit`, `receipt_path`, `required_review_passes`, `completed_passes`, `missing_passes`, `failed_passes`, `issues`, `warnings`.

### 17. `maldrek hooks {install, uninstall, status, run, guard, compact-reminder, harness, allow-once}`

Manage and run Maldrek's native zero-dependency Git hooks (`pre-commit`, `pre-push`, `commit-msg`), pure-Go `<10ms` runtime tool-call guard (`PreToolUse`/`PostToolUse`/`Stop`), Hard Ban #4 post-compaction workflow reminder (`PreCompact`/`SessionStart`), 19-harness lifecycle hook registry and installer (`maldrek hooks harness {install, check, list}` across all 13 native shell-command hook harnesses plus 6 explicit `not_applicable` rationales), and single-use time-bounded escape-hatch tokens.

#### `maldrek hooks install [repo]`

Install Maldrek-managed Git hook shims (`pre-commit`, `pre-push`, `commit-msg`, or a subset via `--hooks`) into the repository's resolved hooks directory (honoring `git config core.hooksPath` directly, including relative paths such as `../shared-hooks`, or `git rev-parse --git-path hooks`). Pre-validates all target hooks via `fsutil.ReadRegularUTF8Bounded` before writing atomically (`fsutil.WriteFileAtomic`) and refuses to overwrite existing custom non-Maldrek hooks unless `--force` is passed. Rejects `excluded` mode fail-closed.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--hooks <names>` | all (`pre-commit,pre-push,commit-msg`) | Comma-separated or repeated subset of managed Git hooks to install. |
| `--force` | `false` | Overwrite existing custom non-Maldrek Git hooks. |
| `--home <dir>` | current home | Override user home directory for user-config resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `hooks_dir`, `installed`, `skipped`, `uninstalled`, `warnings`). |

#### `maldrek hooks uninstall [repo]`

Remove **only** Maldrek-managed Git hook shims (identified by `# maldrek-managed-hook:`), leaving custom user hooks intact in `skipped` with warnings. Rejects `excluded` mode fail-closed.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--hooks <names>` | all (`pre-commit,pre-push,commit-msg`) | Comma-separated or repeated subset of managed Git hooks to remove. |
| `--home <dir>` | current home | Override user home directory for user-config resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `hooks_dir`, `installed`, `skipped`, `uninstalled`, `warnings`). |

#### `maldrek hooks status [repo]`

Inspect each managed Git hook (`pre-commit`, `pre-push`, `commit-msg`) and classify it as `installed`, `custom_existing`, or `missing`. Honors `excluded` mode cleanly without touching disk.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--home <dir>` | current home | Override user home directory for user-config resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `hooks_dir`, `entries` `[{name, status, path}]`). |

#### `maldrek hooks run <pre-commit|pre-push|commit-msg> [hook-args...]`

Execute a Maldrek Git hook gate deterministically (returns `ok: true` cleanly in `excluded` mode):

- **`pre-commit`** (9 checks): `default_branch`, `blocked_staged_globs`, `protected_files`, `secret_scan`, `repo_sync`, `check_bar` (invoked in staged-only mode with `StagedOnly: true`, scoping diff-based gates strictly to `git diff --cached`), `tests_parity`, `workflow_state` (enforcing `S0`–`S10` commit legality, blocking `S5` unconditionally and Round 2+ / failed-`in_loop` `S4` under `workflow.fix_verify_mode = "enforce"`), and automatic `fix_verify_receipt` (when non-exempt files are staged and `HEAD`'s sweep receipt records any pass with `Findings > 0` or non-zero `SeverityTally`, OR the workflow is in Round 2+ / failed `in_loop` / `S5`—enforcing `VerifyPreCommitFixVerify` against a non-empty non-exempt staged diff, including Hard Ban #3 distinct-triager validation per `workflow.independent_triage` and `--siblings-checked` / `--sibling-scope-note` sibling coverage per `workflow.siblings_checked_mode`, controlled by `workflow.fix_verify_mode`: `"enforce"` fail-closed unless `MALDREK_SKIP_FIX_VERIFY=1`, `"advisory"` warning unless `MALDREK_REQUIRE_FIX_VERIFY=1`, `"off"` skipped). `default_branch`, `protected_files`, and `check_bar` defer only on a **truly initial zero-commit unborn-`HEAD` commit** (`refs/heads/...` with zero existing commits in the repository), while `blocked_staged_globs`, `secret_scan`, `repo_sync`, and `tests_parity` remain enforced — and `--orphan` branches in repositories that already have commits remain blocked fail-closed.
- **`pre-push`** (7 checks; reads git pre-push refspecs on stdin up to `1 MiB`, supports `PRE_COMMIT_FROM_REF`/`PRE_COMMIT_TO_REF`/`PRE_COMMIT_LOCAL_BRANCH`/`PRE_COMMIT_REMOTE_BRANCH`, and fails closed against `HEAD` on empty stdin): `no_force_push`, `default_branch_push`, `sweep_receipt` (enforces Hard Ban #2 via `sweepreceipt.VerifyReceipt` on each pushed branch ref's `LocalSHA` under default `git.push_policy = "on-delivery"`; deferred under `every-commit`), `check_bar` (auditing the full branch diff with `CheckCommittedHead: true` so uncommitted working-tree reverts or deletions cannot mask committed `HEAD` `blocked_new_globs` violations), `tests_parity`, `workflow_state`, `findings_hygiene` (enforces structural findings hygiene and committed-`Dropped`-row retention alongside completed, zero-open, cleared-active gates under `git.push_policy = "on-delivery"` so merged branches cannot break post-merge `doctor` / `check-bar` on the base branch; on exempt-only `zero_change_exit` branch pushes, structural findings hygiene and committed-`Dropped`-row retention remain enforced while only the strict completed / zero-open / cleared-active gates are waived; skipped cleanly only when `workflow.findings_hygiene_mode = "off"`, `excluded`, Global `chat`, disabled `docs.findings = ""`, or under `every-commit`).
- **`commit-msg`** (3 checks; takes the commit message file path as the first hook arg, bounded at `256 KiB`): `no_conflict_markers`, `no_machine_paths`, `fix_verify_receipt` (enforced when `MALDREK_REQUIRE_FIX_VERIFY=1` and `workflow.fix_verify_mode != "off"`).

| Flag | Default | Description |
| --- | --- | --- |
| `--repo <dir>` | `.` | Target repository directory (walks upward). |
| `--base <ref>` | `MALDREK_BASE_REF` or configured `git.default_branch` | Base git ref to diff and verify sweep receipts against (falls back to `MALDREK_BASE_REF`, then configured `git.default_branch` or inferred in Global Mode). Explicit base refs must resolve to a genuine branch ref under `refs/heads/` or `refs/remotes/`; never weakens `default_branch` / `default_branch_push` protection against `git.default_branch`, and fails closed on revspecs, raw commit OIDs, tags, `HEAD`/`@`, or the current/pushed branch. |
| `--home <dir>` | current home | Override user home directory for user-config and external sweep receipt resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `hook`, `blocked`, `checks`, `summary`). |

#### `maldrek hooks guard [repo]`

Pure-Go `<10ms` runtime tool-call guard evaluating hook JSON payloads on stdin (bounded at `1 MiB`; zero subprocess spawns on the `PreToolUse` fast path) across all **13 native shell-command lifecycle-hook wire formats** (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `qwen`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `kiro`, `factory`, auto-detecting envelope structure and harness-specific event names when `--format` is omitted, with Claude snake_case always winning over mixed Antigravity fields so enforcement cannot be downgraded) using `mvdan.cc/sh/v3/syntax` (`LangBash`) static POSIX/Bash AST parsing (with exact Git long/short flag matching and bounded distinct path resolution via `maxGuardResolvedPaths` and the `2 MiB` cumulative candidate-path byte cap `maxGuardResolvedPathBytes`). **`mvdan.cc/sh/v3/syntax` (`LangBash`) fails closed with `shell_parse_limit` on any parse error or raw NUL byte (zero hand-rolled fallback shell lexer).** Emits each target harness's native wire protocol: Claude-compatible formats (`claude`, `codex`, `junie`, `qwen`, `kiro`, `factory`) emit `GuardDecision` + `hookSpecificOutput` and exit **`2`** on deny (`0` on allow, `1` on operational/parse error); `windsurf` and `hermes` emit native deny/continue JSON with exit **`2`** on block; and `antigravity` (strict protojson `{}` / `{"decision":"deny","reason":"..."}`), `copilot` (`permissionDecision`), `cursor` (`permission`), `gemini` (`decision`), and `cline` (`{"cancel":true,"errorMessage":"..."}`) emit structured wire JSON on exit **`0`** so each host blocks cleanly rather than failing open. Supports `--event Stop` active-freeze continuation reminders and honors `excluded` mode silently.

- **`PreToolUse` ordered rules:** Evaluates (1) `force_push`, (2) `git_hook_bypass` (incl. config-driven 3-TOML anti-tamper per `hygiene.config_anti_tamper` covering `.maldrek.toml`, `.maldrek.local.toml`, user `config.toml`, `user-config {init,backfill,set-tier}`, `workflow reset`, non-`--dry-run` `uninstall-repo --remove-config`, `init` on existing `.maldrek.toml`, `hooks uninstall`, and `install-global --uninstall`; plus `agent_allow_once_blocked` per `hygiene.allow_agent_allow_once`, keeping `--action workflow-override` owner-terminal-only), (3) `active_freeze`, (4) `protected_files` & `bar.blocked_new_globs` on file writes (per `bar.protected_files_mode`; branch-scoped approval returns non-consuming `ALLOW` + brief `additionalContext` when `enforce`), (5) Hard Ban #1 (`hard_ban_1_lead_edit` / `hard_ban_1_lead_git`, governed by `workflow.lead_delegation_mode`) on lead sessions when subagents are active (incl. `every-commit` PR receipt checks on `gh pr {create,ready,merge}`), (6) `unbound_subagent_spawn` when `require_specialist_skills = true`, (7) `invalid_specialist_skill` (Gate A–E), `subagent_domain_mismatch`, and `subagent_write_authority` (per `specialists.subagent_authority_enforcement`; enforces read-only (`scratchpad-propose`), `git-workflow` repo-edit/user-config, docs-only/`specialist-author` git/PR/user-config, and Global Mode `specialist-author` boundaries (without per-extension `docs-only` or Project-Mode `specialist-author` path policing)), and (8) `model_inherit_blocked`, `model_below_floor`, `S0`–`S10` workflow phase gating, and conditional `architect_spec_missing` (governed by `specialists.architect_provenance`; overridable via `allow-once --action architect-spec`; Lead and `architect` may run external-state `maldrek spec *` cleanly). `git.blocked_staged_globs` is enforced natively by `pre-commit` and `check-bar` on Git's real index. Normal `cd subdir && git add ...` flows and genuine gitignored local files are exempted via pure-FS checks (while `.maldrek.toml`, `.maldrek.local.toml`, `.git`, `bar.protected_files`, and `bar.blocked_new_globs` stay guarded). `invalid_target_path` and `shell_parse_limit` (`LangBash` parse errors and raw NUL bytes) run before `allow-once` and are never bypassed by `allow-once --action all`.
- **Non-git & Global Mode runtime scoping:** In non-git directories without `.maldrek.toml`, `hooks guard` acts as a silent `{}` pass-through. In Global Mode git repos, safety hard bans stay active while `unbound_subagent_spawn` activates strictly when `require_specialist_skills = true` in `~/.config/maldrek/config.toml` and `orchestration_mode != "single-agent"`. Paths matching `projectless.exclude_paths` (`excluded` mode) remain a silent no-op.
- **Threat-model boundary (`docs/intent.md` 1.28):** `hooks guard` is a lean `<10ms` static `LangBash` AST defense-in-depth guardrail against ordinary/accidental workflow violations in trusted workspaces — NOT a hostile-repo or OS-jailbreak sandbox. All six non-goals are explicitly out of scope and belong to native Git hooks, OS/harness sandboxing, `os.Root`/sink refusal, CI, and human review: (1) hand-rolled fallback shell lexers, (2) non-Bash dialect emulation (`cmd.exe`, PowerShell, Fish, Zsh-only syntax, `env -S`), (3) symbolic evaluation of runtime indirection or language interpreters, (4) shell control-flow, scoping, or cwd emulation, (5) adversarial CLI flag-smuggling or wrapper-obfuscation arms races, and (6) cross-repository/nested-repository evasion on the same host. On the first `non_convergence` check-in, coordinators diagnose converging vs. oscillating findings and offer early-exit scope pruning rather than rubber-stamp approval.
- **`PostToolUse` & `Stop` checks:** On `PostToolUse` file writes, appends advisory `additionalContext` when edited `docs.tests` leaks concrete test figures, an edited repo specialist fails 5-gate validation, or an edited `.maldrek.toml` fails validation or causes sync drift; on subagent responses when `require_specialist_skills = true`, verifies `Loaded skill:` citation. On `--event Stop`, the hook is **stateless** (`active_freeze.json` continuation reminder only — zero latch files written or cleared; on Antigravity, `Stop` enforces `active_freeze` only when `MALDREK_LEAD_CONVERSATION_ID` matches `conversationId` via `isAntigravityLeadSession`, so Antigravity subagents allow cleanly).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | stdin `cwd` or `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--event <PreToolUse\|PostToolUse\|Stop\|subagentStop\|subagent_stop>` | stdin `hook_event_name` or `PreToolUse` | Hook event name to evaluate (stateless lead `Stop` checks `active_freeze.json` and emits a continuation reminder when active; writes zero latch files). |
| `--format <harness>` | auto-detected (`claude`) | Hook wire format across all 13 supported lifecycle-hook harnesses (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `qwen`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `kiro`, `factory`). Auto-detects stdin payload envelopes when omitted; emits each harness's native wire protocol and exit-code convention (`2` on deny for `claude`/`codex`/`junie`/`qwen`/`kiro`/`factory`/`windsurf`/`hermes`; `0` with structured deny JSON for `antigravity`/`copilot`/`cursor`/`gemini`/`cline`). |
| `--assume-subagents` | `false` | Treat `orchestration_mode = "auto"` as having subagents active (equivalent to `MALDREK_SUBAGENTS_ACTIVE=1`). |
| `--home <dir>` | current home | Override user home directory for user-config, freeze lockfile, and allow-once token resolution. |
| `--json` | `false` | Output guard decision JSON cleanly without stderr summary lines on deny. |

#### `maldrek hooks compact-reminder [repo]`

Build a concise Hard Ban #4 workflow reminder for `PreCompact` or `SessionStart` (Turn 0 `startup`/`resume`/`clear`/`compact` — using empty `""` matchers on `claude` and `factory` and passing `--harness <id>` across all 8 `SessionStart` harnesses; `gemini` and `kiro` `BeforeTool`/`PreToolUse` matchers also include subagent spawn tools) hooks containing live config policy, git branch/HEAD, freeze lockfile state, sweep receipt status (`verified`, `zero_change`, `pending`, `missing`), open findings count, all five Hard Bans plus Standing Guardrails (including mandatory specialist binding when `require_specialist_skills = true`), the whole-class sibling coverage reminder, mandatory `maldrek-orchestrate` / `maldrek-sweep` / `coordinator` `SKILL.md` re-read paths, active `architect_handoff` mode and branch Architect Spec path/revision/`updated_at`/`owner_checkin_required` status (or a concise 1-line hint when absent and `!= "off"`), and live model-routing state (`model_routing`, `coordinator_model_routing`, `coordinator_skill_path`, `coordinator_recommendation`, and `tier_map`, filterable via `--harness` -> `MALDREK_HARNESS` -> explicit `--format` -> unambiguous auto-detected non-Claude stdin format (`antigravity`, `cursor`, `copilot`, `windsurf`, `gemini`, `hermes`, `cline`) -> all configured harnesses). On Turn 0 `SessionStart` events only (never `PreCompact` or sub-invocations), performs a strictly **cache-read-only** check of `<ExternalStateBase>/maldrek/update-check.json` (zero network I/O) and appends a concise upgrade notice if a newer stable SemVer release is already cached (respecting `hygiene.update_check`, `MALDREK_NO_UPDATE_CHECK=1`, and `CI`). When `[repo]`/`--repo` is omitted, extracts piped stdin JSON `cwd` (and fallback `hook_event_name` when `--event` is omitted). Acts as a silent `{}` pass-through in non-git directories without `.maldrek.toml` (zero workflow noise in non-coding sessions), stays active in Global Mode git repositories without `.maldrek.toml`, and honors `excluded` mode cleanly without disk I/O.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | stdin `cwd` or `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--event <PreCompact\|SessionStart>` | stdin `hook_event_name` or `PreCompact` | Compaction/session hook event name. |
| `--format <harness>` | auto-detected (`claude`) | Hook wire format across all 13 supported lifecycle-hook harnesses (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `qwen`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `kiro`, `factory`); `--format antigravity` emits strict protojson `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}` on `SessionStart` (or `{}` cleanly in `excluded` mode or non-git directories without `.maldrek.toml`). |
| `--harness <id>` | `MALDREK_HARNESS`, `--format`, auto-detected non-Claude stdin format, or all configured | Filter rendered `tier_map` entries in the compaction reminder to specific canonical harness ID(s) (repeatable or comma-separated; fails closed on blank/unknown tokens). Fallback order when omitted: `MALDREK_HARNESS` -> explicit `--format` -> unambiguous auto-detected non-Claude stdin format (`antigravity`, `cursor`, `copilot`, `windsurf`, `gemini`, `hermes`, `cline`) -> all configured harnesses. |
| `--base <ref>` | configured `git.default_branch` | Base git ref used to check sweep receipt status. |
| `--home <dir>` | current home | Override user home directory for user-config and external state resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `event`, `profile`, `orchestration_mode`, `push_policy`, `delivery_mode`, `model_routing?`, `coordinator_model_routing?`, `coordinator_skill_path?`, `coordinator_recommendation?`, `tier_map?`, `architect_handoff?`, `architect_spec?`, `workflow?`, `compaction_ledger?`, `update_notice?`, `branch`, `head_sha`, `freeze_active`, `receipt_status`, `open_findings_count`, `required_reads`, `reminder_markdown`, `additionalContext`, and `hookSpecificOutput` `{hookEventName, additionalContext}`). |

#### `maldrek hooks persist-task [repo]`

Persist, update, or clear a Coordinator task ledger (Lead-allowed external state under Hard Ban #1 and `active_freeze`, written atomically at `0o600` under worktree-unified `<ExternalStateDir>/compaction/` with zero repository footprint), or persist a Subagent task ledger directly via CLI flags or piped hook stdin JSON. Coordinator ledgers preserve explicit fields while auto-hydrating live pure-FS workflow, Architect Spec, freeze/receipt/pass status, `tier_map` summary, observed worker lanes, user directives, ad-hoc `send_message` excerpts, and a non-shrinkable Standing Coordinator Invariants footer within a `4096 B` inline anchor (and sync best-effort on `workflow`, `spec {save,clear}`, `sweep-prep`, `sweep-stamp`, and live-HEAD `sweep-verify`). All fields are secret-redacted before persistence; prefix-partitioned TTL pruning cleans expired `subagent-*` (`7d`, `64` cap), `followup-*` (`7d`, `64` cap), `cursor-*` (`7d`, `128` cap), and `coordinator-*` (`30d`) records. Exits `0` on success (including clean skip in `excluded` mode, non-git Global Mode, or when `MALDREK_DISABLE_COMPACTION_HOOK=1`), `1` on operational/validation error, and `2` on invalid CLI flag usage.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--role <coordinator\|subagent>` | `coordinator` | Ledger role (auto-switches to `subagent` when `--prompt` is set or stdin carries a subagent spawn payload). |
| `--branch <name>` | current git branch | Target git branch for Coordinator ledger keying. |
| `--conversation-id <id>` | `""` | Optional conversation identifier recorded on the ledger (used as fallback key when detached/unborn). |
| `--goal <text>` | `""` | High-level branch/task goal (Coordinator ledger). |
| `--phase <S0..S10>` | `""` | Active workflow phase label (Coordinator ledger). |
| `--decision <text>` | `[]` | Repeatable locked owner decision (merged deduplicated unless `--replace`). |
| `--constraint <text>` | `[]` | Repeatable negative constraint / do-not-do rule (merged deduplicated unless `--replace`). |
| `--lane <text>` | `[]` | Repeatable active worker lane summary (merged deduplicated unless `--replace`). |
| `--milestone <text>` | `[]` | Repeatable completed or pending milestone entry (merged deduplicated unless `--replace`). |
| `--note <text>` | `[]` | Repeatable supplemental note (merged deduplicated unless `--replace`). |
| `--replace` | `false` | Replace provided slice fields instead of merging/appending deduplicated entries. |
| `--clear` | `false` | Remove the active Coordinator ledger for the branch (mutually exclusive with `--goal`, `--decision`, `--constraint`, `--lane`, `--milestone`, `--note`, and `--prompt`). |
| `--domain <slug>` | `""` | Specialist domain slug (standalone subagent ledger mode). |
| `--skill <path>` | `""` | Specialist `SKILL.md` path (standalone subagent ledger mode). |
| `--worker-role <label>` | `""` | Human-readable worker role label (standalone subagent ledger mode). |
| `--model <id>` | `""` | Model identifier (standalone subagent ledger mode). |
| `--prompt <text>` | `""` | Assigned subagent task prompt (hashed and redacted; triggers `subagent` role). |
| `--format <harness>` | auto-detected | Optional hook stdin wire format when reading a spawn payload from stdin. |
| `--home <dir>` | current home | Override user home directory for user-config and external compaction store resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `skipped?`, `skip_reason?`, `action`, `role?`, `ledger_id?`, `ledger_path?`, `metadata_path?`, `branch?`, `updated_at?`). |

#### `maldrek hooks check-compaction [repo]`

Detect post-compaction state in Antigravity `PreInvocation` (or inspect manually via `--json`) using bounded tail reads (`<= 256 KiB` / `128` lines) of `transcriptPath` (`CHECKPOINT` and `PLANNER_RESPONSE` token-drop signals coalesced cleanly), evolve the Coordinator ledger dynamically when `invocationNum` is absent or `0` and `lastUserInput` changes (zero disk writes on unchanged SHA-256 or `invocationNum > 0`), passively correlate active Coordinator or Subagent ledgers via bounded head reads (`transcript_full.jsonl` fallback with normalized dual SHA-256 prompt hashing), surface recipient `followup-*` `### Ad-Hoc Follow-Up Directives` on subagent compaction (both matched and unregistered, never falling back to the Coordinator ledger), persist an idempotency cursor so each compaction injects once, and emit strict Antigravity protojson `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}` (or `{}` when uncompacted, already injected, excluded, non-git Global, disabled via `MALDREK_DISABLE_COMPACTION_HOOK=1`, or transcript unavailable). Always exits `0` in `--format antigravity` mode (fail-open on missing/corrupt transcripts; invalid CLI flags still exit `2`).

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | stdin `cwd` or `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--format <harness>` | auto-detected | Wire format; `--format antigravity` emits strict protojson on stdout and always exits `0` (zero unknown keys). |
| `--transcript <path>` | stdin `transcriptPath` | Explicit transcript JSONL path override for compaction detection and passive correlation. |
| `--conversation-id <id>` | stdin `conversationId` | Explicit conversation ID override for idempotency cursor keying. |
| `--base <ref>` | configured `git.default_branch` | Base git ref passed to `BuildCompactReminder` when rendering Coordinator re-anchors. |
| `--harness <id>` | `MALDREK_HARNESS` or configured | Repeatable/comma-separated canonical harness ID filter for `tier_map` entries inside Coordinator re-anchors. |
| `--home <dir>` | current home | Override user home directory for user-config and external compaction store resolution. |
| `--json` | `false` | Emit structured diagnostic JSON (`ok`, `mode`, `compacted`, `already_injected?`, `skipped?`, `skip_reason?`, `detection_signal?`, `detected_step_index?`, `prev_total_tokens?`, `curr_total_tokens?`, `role?`, `ledger?`, `effective_format?`, `injected_markdown?`). |

#### `maldrek hooks harness {install, check, list} [repo]`

Inspect all 19 canonical harnesses' lifecycle-hook capabilities (`list`), or idempotently merge (`install`) / verify (`check`) Maldrek's canonical lifecycle hooks across all **13 native shell-command hook harnesses** (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `qwen`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `kiro`, `factory`) while preserving all existing user settings, comments (via `go.yaml.in/yaml/v4` `yaml.Node` surgical merging for Hermes), and non-Maldrek hook entries verbatim (`# maldrek:managed-hook` sentinel verification for Cline executable scripts). The **6 `not_applicable` harnesses** (`opencode`, `pi`, `deepseek`, `goose`, `roo`, `amp`) fail closed on `install` and `check` with their verified upstream rationale. `install` rejects `excluded` mode fail-closed; `check` returns `action = "excluded"` cleanly in `excluded` mode and exits `1` when hooks are `missing` or `drifted`.

- **`maldrek hooks harness list [--json]`:** Emits the complete 19-harness lifecycle hook capability registry (`ok`, `total`, `supported_count`, `not_applicable_count`, `harnesses` `[{id, display_name, status, wire_format?, config_kind?, repo_path_rel?, user_path_rel?, events, rationale?}]`).

| Flag (`install` / `check`) | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--harness <id>` | `claude` | Target canonical coding harness (`antigravity`, `claude`, `codex`, `copilot`, `junie`, `qwen`, `hermes`, `cursor`, `windsurf`, `gemini`, `cline`, `kiro`, or `factory`; `opencode`, `pi`, `deepseek`, `goose`, `roo`, and `amp` fail closed as `not_applicable` with rationale). |
| `--user` | `false` | Target user-level config (`0700`/`0600`) instead of repo-level (`0755`/`0644`); rejected for repo-only `copilot` unless `--settings <path>` is supplied. Default `--user` hook paths (including via `maldrek install-global`) preserve dotfiles-symlinked parent directories under `$HOME` and `$HERMES_HOME` (e.g., GNU Stow, chezmoi, Nix, or external-volume `~/.gemini`/`~/.claude`/`$HERMES_HOME` links) via `fsutil.ResolveExistingPrefix` (matching `installer.InstallGlobal`), while failing closed on `.git` control-directory targets and leaf symlinks on settings files or Cline hook scripts via `fsutil.WriteFileAtomic`. |
| `--settings <path>` | harness default path | Explicit override path to the target hook config file or Cline hooks directory (rejects `.git` control-directory targets and leaf symlinks via `fsutil.WriteFileAtomic`). |
| `--home <dir>` | current home | Override user home directory for `--user` settings (including `$HERMES_HOME` containment) and user-config resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `harness`, `settings_path`, `action` in `installed\|up_to_date\|drifted\|missing\|excluded`, `events`, `issues`). |

##### 19-Harness Lifecycle Hook & Compaction Capability Matrix (`hooks.HarnessHookRegistry`)

| Harness ID | Status | Wire Format / Kind | Repo Path | User Path (`--user`) | Compaction Strategy | Subagent Ledger | Events / Upstream Rationale |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `antigravity` | `supported` | `antigravity` (`json`) | `.agents/hooks.json` | `~/.gemini/config/hooks.json` *(deduped when plugin `hooks.json` is installed)* | `pre_invocation_detector` | `true` | `PreToolUse`, `PreInvocation`, `SessionStart`, `Stop` *(matches bundled root `hooks.json`)* |
| `claude` | `supported` | `claude` (`json`) | `.claude/settings.json` | `~/.claude/settings.json` | `native_pre_compact` | `true` | `PreToolUse`, `PostToolUse`, `PreCompact`, `SessionStart` *(matches bundled `hooks/hooks.json`)* |
| `codex` | `supported` | `codex` (`json`) | `.codex/hooks.json` | `~/.codex/hooks.json` | `subagent_ledger_only` | `true` | `PreToolUse`, `PostToolUse`, `SessionStart`, `Stop` |
| `copilot` | `supported` | `copilot` (`json`) | `.github/hooks/maldrek.json` | — *(repo-only)* | `subagent_ledger_only` | `true` | `preToolUse`, `postToolUse`, `sessionStart`, `agentStop`, `subagentStop` |
| `junie` | `supported` | `junie` (`json`) | `.junie/config.json` | `~/.junie/config.json` | `subagent_ledger_only` | `true` | `PreToolUse`, `PostToolUse`, `Stop` |
| `opencode` | `not_applicable` | — | — | — | `not_applicable` | `false` | TypeScript/JS plugin API only (`.opencode/plugin/*.ts`); no declarative shell-command hook config. |
| `pi` | `not_applicable` | — | — | — | `not_applicable` | `false` | TypeScript extension API only (`.pi/extensions/*.ts` / `~/.pi/agent/extensions/`); no declarative shell-command hook config. |
| `qwen` | `supported` | `qwen` (`json`) | `.qwen/settings.json` | `~/.qwen/settings.json` | `native_pre_compact` | `true` | `PreToolUse`, `PostToolUse`, `PreCompact`, `SessionStart`, `Stop` |
| `deepseek` | `not_applicable` | — | — | — | `not_applicable` | `false` | Requires `@deepseek-ai/dsh-hooks-claude-code` compatibility bridge (install `--harness claude`) or native Cordis TS plugins. |
| `goose` | `not_applicable` | — | — | — | `not_applicable` | `false` | Hooks live inside extension manifests (`hooks/hooks.json`), not a standalone repo/user settings file. |
| `hermes` | `supported` | `hermes` (`yaml`) | `.hermes/config.yaml` | `~/.hermes/config.yaml` *(`$HERMES_HOME`)* | `subagent_ledger_only` | `true` | `pre_tool_call`, `post_tool_call`, `on_session_start`, `subagent_stop` *(surgical `go.yaml.in/yaml/v4` merge)* |
| `cursor` | `supported` | `cursor` (`json`) | `.cursor/hooks.json` | `~/.cursor/hooks.json` | `rule_only` | `false` | `beforeShellExecution`, `beforeMCPExecution`, `afterFileEdit`, `stop` |
| `windsurf` | `supported` | `windsurf` (`json`) | `.windsurf/hooks.json` | `~/.codeium/windsurf/hooks.json` | `rule_only` | `false` | `pre_run_command`, `pre_write_code`, `post_write_code`, `pre_mcp_tool_use`, `post_cascade_response` |
| `gemini` | `supported` | `gemini` (`json`) | `.gemini/settings.json` | `~/.gemini/settings.json` | `native_pre_compact` | `true` | `BeforeTool`, `AfterTool`, `PreCompress`, `SessionStart` |
| `cline` | `supported` | `cline` (`script`) | `.clinerules/hooks` | `~/Documents/Cline/Hooks` | `subagent_ledger_only` | `true` | `PreToolUse`, `PostToolUse` *(`# maldrek:managed-hook` executable scripts)* |
| `roo` | `not_applicable` | — | — | — | `not_applicable` | `false` | No native upstream `PreToolUse`/`PostToolUse` lifecycle hook system yet (static auto-approval and denied commands only). |
| `amp` | `not_applicable` | — | — | — | `not_applicable` | `false` | Static `amp.permissions` glob rules and TypeScript plugins (`.amp/plugins/*.ts`); no declarative shell-command hook config. |
| `kiro` | `supported` | `kiro` (`json`) | `.kiro/hooks/maldrek.json` | `~/.kiro/hooks/maldrek.json` | `subagent_ledger_only` | `true` | `PreToolUse`, `PostToolUse` |
| `factory` | `supported` | `factory` (`json`) | `.factory/settings.json` | `~/.factory/settings.json` | `native_pre_compact` | `true` | `PreToolUse`, `PostToolUse`, `PreCompact`, `SessionStart`, `Stop` |

#### `maldrek hooks allow-once [repo]`

Grant a single-use, time-bounded escape-hatch token (`allow_once.json`, `0600`) in the external zero-footprint sweep store (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/sweeps/` or Windows `%LOCALAPPDATA%`) for an explicit owner-approved exception. On a named git branch, `--action protected-file` writes a **branch-scoped approval** at `<stateDir>/protected/<branchKey>.json` (no TTL burn, persisting across edits, `check-bar`, `sweep-prep`, and Git hooks until pruned by `maldrek clean`, returning `StatusPass` when `bar.protected_files_mode = "enforce"`), and `--action all` writes **both** `allow_once.json` and the branch-scoped approval; detached `HEAD` and non-git directories fall back to single-use `allow_once.json`. Grant and consume operations are serialized via an exclusive `allow_once.lock` lockfile (`fsutil.EnsureContained` + `fsutil.WriteFileAtomic`, with automatic stale-lock recovery). On its first matching `maldrek hooks guard` check, the token is atomically bound to the call's canonical SHA-256 `CallFingerprint` (incorporating `cwd` and `effectiveCwd` so relative-path edits in another directory cannot replay it) and `consumed_action` (`consumed_call_hash`, `consumed_action`, `consumed_at`, preventing `--action all` cross-action replay) for a short 5-second duplicate-hook grace window so concurrent user-level and repo-level harness hooks firing on the exact same tool call succeed cleanly, while any distinct second call, wrong or mismatched action, or expired/clock-skewed reuse immediately purges the token and denies (tokens without a `CallFingerprint` are deleted immediately on first use, and expired tokens are auto-cleaned). Rejects `excluded` mode fail-closed.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` / `--repo <dir>` | `.` | Target repository directory (walks upward; positional `[repo]` and `--repo` are mutually exclusive). |
| `--action <name>` | `all` | Exception scope: `lead-edit`, `git-mutate`, `protected-file`, `model-inherit`, `architect-spec`, `workflow-override`, or `all`. When `hygiene.allow_agent_allow_once = false` (default in `strict`), **all** agent `hooks allow-once` calls are blocked pre-`allow-once`. When `hygiene.allow_agent_allow_once = true` (default in `light`/`standard` or explicit personal/local override), agents may invoke omitted `--action`, `--action all`, and non-owner-only actions, while `--action workflow-override` remains unconditionally owner-terminal-only — and an `--action all` token never satisfies, consumes, or unlocks `workflow-override`. |
| `--reason <text>` | *(required)* | Mandatory non-empty human-readable reason for the owner-approved exception. |
| `--ttl <duration>` | `10m` | Token time-to-live as a Go duration string (`> 0`, maximum `60m`). |
| `--home <dir>` | current home | Override user home directory for user-config and external store resolution. |
| `--json` | `false` | Emit structured JSON (`ok`, `mode`, `granted`, `consumed`, `token_path`, `branch_scoped?`, `branch?`, `branch_approval_path?`, `token` `{schema_version, action, reason, created_at, expires_at}`). |

#### Hook Environment Overrides

| Environment Variable | Applies To | Behavior |
| --- | --- | --- |
| `MALDREK_BASE_REF` | `hooks run pre-commit`, `hooks run pre-push`, `hooks run commit-msg` | Overrides the diff/receipt base ref (e.g., `release/next` for rolling-release branches) when `--base` is not passed; must resolve to a genuine branch ref under `refs/heads/` or `refs/remotes/`, never weakens `default_branch` / `default_branch_push` checks against `git.default_branch`, and fails closed on revspecs, raw commit OIDs, tags, `HEAD`/`@`, or the current/pushed branch. |
| `MALDREK_ALLOW_DEFAULT_BRANCH` | `hooks run pre-commit`, `hooks run pre-push` | When set to `1`, allows committing directly on `git.default_branch` (`pre-commit`) or pushing directly to `git.default_branch` under `git.delivery_mode = "pull-request"` (`pre-push`). |
| `MALDREK_ALLOW_PROTECTED` | `hooks run pre-commit`, `hooks run pre-push` | When set to `1`, allows staged edits to `bar.protected_files` (`pre-commit`) and downgrades folded `check-bar` `protected_files` violations after explicit owner approval. |
| `MALDREK_REQUIRE_FIX_VERIFY` | `hooks run commit-msg`, `hooks run pre-commit` | When set to `1`, activates `fix_verify_receipt` in `commit-msg` and promotes advisory `pre-commit` warnings to fail-closed when `workflow.fix_verify_mode != "off"`, requiring a clean `--pre-commit --pass fix-verify` stamp (with distinct triager `--agent-id`) before committing Round 2+ fixes (`MALDREK_SKIP_FIX_VERIFY=1` overrides `enforce` mode). |
| `MALDREK_SUBAGENTS_ACTIVE` | `hooks guard` | When set to `1`, treats `orchestration_mode = "auto"` as having subagents active, enforcing Hard Ban #1 (`hard_ban_1_lead_edit` / `hard_ban_1_lead_git`) on lead sessions (equivalent to `--assume-subagents`). |
| `MALDREK_LEAD_CONVERSATION_ID` | `hooks guard`, `hooks compact-reminder`, `hooks check-compaction` | Optional Lead conversation ID used to identify the Lead session for Hard Ban #1 and Antigravity non-lead worker isolation across Antigravity `PreToolUse` (including `send_message` directionality and subagent spawn ledger refresh), `SessionStart`/`PreCompact` (`compact-reminder` — when set and non-matching on Antigravity `SessionStart`, `isNonLeadAntigravitySession` isolates the non-lead worker, suppressing the Coordinator inline anchor and skipping `SyncCoordinatorLedgerSnapshot` / `loadCoordinatorCompactLedgerSummary` while surfacing only the worker's own subagent/follow-up ledger if present; when unset on Antigravity `SessionStart`, passes an empty `ConversationID` and `RefreshConversationID: false` to render the Coordinator inline anchor read-only without seeding or overwriting `CoordinatorLedgerRecord.ConversationID`), `PreInvocation` (turn-capture and compaction re-anchor), and `Stop` hooks. |
| `MALDREK_HARNESS` | `hooks compact-reminder`, `hooks check-compaction`, `sweep-prep`, `skills blueprints`, `skills match`, `sweep-stamp`, `sweep-verify`, `spec save`, `spec validate` | Optional canonical harness ID override filtering rendered `tier_map` entries when `--harness` is omitted, overriding repo-wide `spawn_log.json` harness resolution on `spec save` and `spec validate`, and scoping single-harness `tier_map` model-floor resolution on `sweep-stamp` and `sweep-verify` when no observed spawn harness is recorded. |
| `MALDREK_SKIP_FIX_VERIFY` | `hooks run pre-commit` | When set to `1`, overrides `workflow.fix_verify_mode = "enforce"` automatic `fix_verify_receipt` enforcement on `pre-commit` after explicit owner approval. |
| `MALDREK_DISABLE_COMPACTION_HOOK` | `hooks guard`, `hooks compact-reminder`, `hooks persist-task`, `hooks check-compaction`, `workflow`, `spec`, `sweep-prep`, `sweep-stamp`, `sweep-verify` | When set to `1`, disables compaction ledger persistence, `compact-reminder` ledger hydration, and Antigravity `PreInvocation` compaction detection with zero disk I/O. |

#### Profile-Calibrated Enforcement Matrix (`light` vs. `standard` vs. `strict`)

| Capability / Gate | `light` | `standard` (zero-halt) | `strict` |
| --- | --- | --- | --- |
| `hygiene.allow_agent_allow_once` *(personal/local overridable)* | `true` (agent may invoke `allow-once` except `--action workflow-override`) | `true` (agent may invoke `allow-once` except `--action workflow-override`) | `false` (all agent `allow-once` blocked; owner-terminal-only) |
| `hygiene.config_anti_tamper` *(repo-locked)* | `"off"` (skip) | `"advisory"` (allow + brief passing warning; never halts, never suggests `sed`) | `"enforce"` (deny pre-`allow-once`) |
| `bar.protected_files_mode` *(local/user overridable)* | `"off"` (skip / `PASS`) | `"advisory"` (allow + warning in `hooks guard`; `WARN` `ok: true` in Bar/Git) | `"enforce"` (hard-block unless branch approval `PASS` or `--allow-protected` / `MALDREK_ALLOW_PROTECTED=1`) |
| `workflow.lead_delegation_mode` *(local/user overridable)* | `"off"` (skip) | `"advisory"` (allow + brief passing reminder) | `"enforce"` (deny behind `allow-once`) |
| Coordinator Pause-and-Verify (`specialists.coordinator_ack_pause` preset) | `"off"` (non-blocking 1-line note only) | `"off"` (non-blocking 1-line note only) | `"escalated"` (pause on phase escalation; opt-in `"always"` for Turn 0 + escalation) |
| `model_inherit_blocked` (`specialists.require_explicit_model` preset on `model`-capable tools) | `"off"` (skipped unless `require_explicit_model != "off"`) | `"off"` (skipped unless `require_explicit_model != "off"`) | `"always"` (always blocks even when `tier_map` is unconfigured) |
| `model_below_floor` (`specialists.model_floor_enforcement` preset on explicit models) | `"off"` (skipped unless `model_floor_enforcement != "off"`) | `"advisory"` (non-blocking advisory warning; set `model_floor_enforcement = "enforce"` to block) | `"enforce"` (blocks vs. configured `tier_map` incl. explicit effort floor or below-floor literal tier; user `.domains.<domain>` overrides stay authorized; unmapped concrete models emit non-blocking advisory when `tier_map` is configured; overridable via `allow-once --action all`) |
| `unbound_subagent_spawn` | Skipped unless `require_specialist_skills = true` | Skipped unless `require_specialist_skills = true` | Active (profile default `require_specialist_skills = true`; override via `require_specialist_skills = false`) |
| `architect_spec_missing` (`specialists.architect_handoff` + `specialists.architect_provenance`) | `"off"` (skipped when `architect_handoff = "off"` or `single-agent`) | `"advisory"` (allow + brief passing advisory; `architect_provenance = "advisory"`) | `"enforce"` (blocks multi-file/boundary coding spawns; trivial 1-file fixes advisory; exempts runtime-only `research`/`Explore` for pre-spec exploration; overridable via `allow-once --action architect-spec`) |
| `invalid_specialist_skill` (Gate A–E) | Active when repo/cache/tailored `SKILL.md` referenced | Active | Active |
| `subagent_domain_mismatch` | Cap limits fail closed unconditionally; other checks skipped by default (`require_specialist_skills = false`, `subagent_authority_enforcement = "off"`) | Cap limits fail closed unconditionally; Project Mode explicit-skill mismatches, `git-workflow` mutating commands, and `Plan`/`research`/`Explore` `subagent_type` compatibility emit non-blocking `additionalContext` advisories by default (`subagent_authority_enforcement = "advisory"`; `"enforce"` blocks, `"off"` skips); setting `require_specialist_skills = true` makes `0`/`>= 2` resolved domains fail closed | Cap limits and `0`/`>= 2` resolved domains fail closed unconditionally (`require_specialist_skills = true`); `git-workflow` mutating commands and `Plan`/`research`/`Explore` `subagent_type` compatibility block by default (`subagent_authority_enforcement = "enforce"`; `"advisory"` warns, `"off"` skips) |
| `subagent_write_authority` (`specialists.subagent_authority_enforcement` preset) | `"off"` (skips execution-time `WriteAuthority` enforcement) | `"advisory"` (non-blocking `additionalContext` warnings for read-only (`scratchpad-propose`), `git-workflow` repo-edit/user-config, docs-only/`specialist-author` git/PR/user-config, and Global Mode `specialist-author` boundaries; set `"enforce"` to block, `"off"` to skip) | `"enforce"` (blocks read-only (`scratchpad-propose`), `git-workflow` repo-edit/user-config, docs-only/`specialist-author` git/PR/user-config, and Global Mode `specialist-author` boundaries (without per-extension `docs-only` or Project-Mode `specialist-author` path policing)) |
| Round 2+ `fix_verify_receipt` (`pre-commit`) | `"off"` (skipped) | `"advisory"` (warning; `MALDREK_REQUIRE_FIX_VERIFY=1` to enforce) | `"enforce"` (fail-closed; `MALDREK_SKIP_FIX_VERIFY=1` to skip) |
| `every-commit` PR receipt gate (`gh pr {create,ready,merge}`, `workflow.{sweep_gate,state_machine}` presets) | Skipped (`sweep_gate = "off"`, `state_machine = "off"`) | Advisory on sweep receipt (`sweep_gate = "advisory"`) and workflow delivery (`state_machine = "advisory"`) | Enforces both sweep receipt (`sweep_gate = "enforce"`) and workflow delivery (`state_machine = "enforce"`) |
| Unconditional safety rails (`force_push`, `.git/`, `--no-verify`/`-n`/`core.hooksPath`, `active_freeze`, `secret_scan`, `default_branch`, `shell_parse_limit`) | **ENFORCED** | **ENFORCED** | **ENFORCED** |

#### Exit Codes (`maldrek hooks`)

- **`0`**: Hook install/uninstall/status, hook run (unblocked), `hooks guard` allow (or exit-`0` wire-protocol deny for `antigravity`, `copilot`, `cursor`, `gemini`, and `cline`, which emit structured deny JSON on exit `0` so the host blocks rather than failing open), `compact-reminder`, `harness list`, `harness install`/`check` (up-to-date/excluded), or `allow-once` grant succeeded cleanly.
- **`1`**: Operational, validation, policy, containment, or hook-gate block failure (`hooks run` blocked, `harness check` missing/drifted, `not_applicable` harness on `harness install`/`check`, custom hook conflict without `--force`, `excluded` mode on mutating subcommands, missing `--reason`, invalid `--action`/`--ttl`, or I/O error).
- **`2`**: `hooks guard` explicit policy `deny` (or `Stop` freeze-continuation block) for exit-`2` wire formats (`claude`, `codex`, `junie`, `qwen`, `kiro`, `factory`, `windsurf`, `hermes`) or CLI usage error (combining positional `[repo]` with `--repo`, invalid arguments).

### 18. `maldrek spec {save, validate, show, clear}`

Manage zero-footprint, per-branch **Architect Spec** contracts stored exclusively outside the repository (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/specs/` on POSIX or `%LOCALAPPDATA%\maldrek\repos\<repo-id>\specs\` on Windows, owner-only `0o700` dirs / `0o600` files, `fsutil.EnsureContained` + `fsutil.WriteFileAtomic`, serialized with `spec.lock`). Walks upward to `.maldrek.toml` (stopping at `.git`), works in both Project Mode and Global Mode (`chat` and `external`), and fails closed (exit `1`) on `ModeExcluded` across all four CLI subcommands (`save`, `validate`, `show`, `clear`; library read helpers `sweepreceipt.LoadBranchSpec` / `HasBranchSpec` return absent with zero disk I/O), and on non-git directories or detached `HEAD` whenever `--branch <name>` is omitted (except `spec validate --file <path>`, which validates standalone without a branch and rejects combining `--file` with `--branch` at exit `2`). Permitted for the Coordinator (Lead) and `architect` even under Hard Ban #1 (`lead-edit`) and `active_freeze` (while `hooks guard` catches `--home ./in-repo` tampering).

Every spec is validated deterministically via `internal/mdutil` (Goldmark `ParseGFM`, `Document.Headings()`, and `ExtractInlineCodeSpans` — zero hand-rolled Markdown parsing) for exact ordered 6 H2 sections (`## Component & File Map`, `## Interface & Invariant Contracts`, `## Statechart & Failure Modes`, `## Sibling-Sink Inventory`, `## Hard-Blocker & Trust-Boundary Check`, `## Work Slices & Test Matrix`), non-empty section bodies outside HTML comments, `<= 64 KiB`, NUL-free valid UTF-8, and zero embedded secrets.

- **`maldrek spec save [repo] --file <path> [--branch <name>] [--reason "<why>"] [--agent-id <id>] [--model-tier <tier|fallback>] [--effort <effort|fallback>] [--home <dir>] [--dry-run] [--json]`:** Safely reads `--file` via `fsutil.ReadRegularUTF8Bounded` (requiring a regular file `<= 64 KiB`, NUL-free, valid UTF-8, and rejecting directories), validates all 6 H2 sections and secrets, extracts/normalizes backticked paths in `## Component & File Map` (filtering out pure-numeric dotted tokens, `<tier>/<effort>` pairs, and internal lockfiles via `looksLikeRepoRelativePath`; checking `bar.protected_files` and `bar.blocked_new_globs` only when `bar.protected_files_mode = "enforce"`, new package/subsystem directories across 10 canonical container roots `internal`/`pkg`/`cmd`/`src`/`lib`/`packages`/`crates`/`apps`/`services`/`modules` when that root already exists in the repo, and `Open Decisions / Unvetted Dependencies` to compute `owner_checkin_required` and `owner_checkin_reasons`), validates optional `--model-tier` / `--effort` against the effective `architect` floor resolved via `skills.ResolveEffectiveDomainFloor` (default `flagship / high`, honoring explicit `.domains.architect` overrides and `specialists.model_floor_enforcement`), checks observed `architect` spawn provenance in `spawn_log.json` whenever `specialists.architect_provenance != "off"` (`"enforce"` blocks, `"advisory"` warns; when `orchestration_mode != "single-agent"`, `model_routing != "inherit"`, and `architect_handoff != "off"`) (`v1`: `>= 1` qualifying `architect` entry meeting the effective `architect` floor resolved via `skills.ResolveEffectiveDomainFloor` [default `flagship / high`, honoring explicit `.domains.architect` overrides and `specialists.model_floor_enforcement`]; `v2+`: `>= 1` qualifying `architect` entry with `RFC3339Nano` timestamp after `existing.UpdatedAt`; entries qualify when `model_floor_enforcement = "off"`, matching an explicit `.domains.architect` override, non-`model`-capable with `source = "inherit_exempt"`, mapped on the active harness's `tier_map` at or above the effective `architect` floor, or carrying an unmapped concrete model when `resolved_tier` is absent; when `spawn_log.json` exists or any subagent-spawn-capable Maldrek hook is installed across the 11 supported harnesses, missing provenance may be overridden via single-use `allow-once --action architect-spec` without consuming the token on `--dry-run`; when no subagent-spawn hook is installed and `spawn_log.json` does not exist, hookless fallback requires non-empty `--agent-id` plus non-empty `--reason` on `v2+` and emits a non-blocking warning), persists sanitized `--agent-id` as `author_agent_id`, increments monotonic `revision` (`v1` → `v2` → ..., capping stored `revisions` history at the most recent 32 entries) with `RFC3339Nano` timestamps, redacts secrets, and writes `<slug>-<hash>.{md,json}` atomically via `fsutil.WriteFileAtomic` (`--dry-run` validates and previews without writing).
- **`maldrek spec validate [repo] [--file <path>] [--branch <name>] [--home <dir>] [--json]`:** Read-only validation of an unsaved `--file <path>` or the active saved branch spec (`--file` and `--branch` are mutually exclusive, exit code `2`); exits `1` on validation errors.
- **`maldrek spec show [repo] [--branch <name>] [--meta-only] [--home <dir>] [--json]`:** Prints metadata (including `author_agent_id` when recorded), revision history, and Markdown body (or `--meta-only` / `--json`) of the active branch spec; exits `0` with `exists: false` when absent.
- **`maldrek spec clear [repo] [--branch <name>] [--all] [--home <dir>] [--dry-run] [--json]`:** Removes external spec files for the current/named branch or `--all` for the repo (`--branch` and `--all` are mutually exclusive, exit code `2`) safely via contained regular-file removal (idempotent when already absent).

#### Exit Codes (`maldrek spec`)

- **`0`**: Operation succeeded (including `spec show` when absent and idempotent `spec clear`).
- **`1`**: Operational, validation, policy, provenance, or `ModeExcluded` error.
- **`2`**: CLI usage error (missing `--file`, empty `--file`/`--branch`, combining `--file` and `--branch` on `spec validate`, or combining `--branch` and `--all` on `spec clear`).

#### JSON Output Fields (`--json`)

| Subcommand | Fields |
| --- | --- |
| `save` | `ok`, `mode`, `dry_run`, `branch`, `branch_key`, `spec_path`, `meta_path`, `revision`, `owner_checkin_required`, `owner_checkin_reasons`, `proposed_paths`, `has_open_decisions`, `warnings`, `metadata` |
| `validate` | `ok`, `spec_sha256`, `owner_checkin_required`, `owner_checkin_reasons`, `proposed_paths`, `has_open_decisions`, `errors`, `warnings` |
| `show` | `ok`, `mode`, `exists`, `branch`, `branch_key`, `spec_path`, `meta_path`, `metadata`, `content` |
| `clear` | `ok`, `mode`, `dry_run`, `clear_all`, `branch`, `removed_count`, `removed_paths` |

### 19. `maldrek workflow {init, plan, confirm, status, advance, task, reset}`

Manage the zero-footprint external per-branch **Workflow State Machine** (`S0`–`S10`, `S7A`, `S7B`, `S8B`) stored at `<state-base>/maldrek/repos/<repo-id>/workflow/<branch-key>.json` (canonicalized across linked Git worktrees via `gitutil.ResolveGitControlDirsPureFS`; serialized with `workflow.lock`, `fsutil.EnsureContained`, `0o700`/`0o600`, `fsutil.WriteFileAtomic` (temp+fsync+rename), and secret-redacted `SetEscapeHTML(false)` JSON). Owner-terminal-only `allow-once --action workflow-override` grants locked-task removal overrides when needed.

- **`maldrek workflow init [repo] --mode detailed|discovery [--plan <text> | --plan-file <path>] [--base <ref>] [--branch <name>] [--task <slot:id:domain:title>]... [--dry-run] [--home <dir>] [--json]`:** Creates `S1` state; fails closed (`workflow_already_active`) if active workflow has `PlanConfirmed`, locked/failing tasks, or phase `> S1`.
- **`maldrek workflow plan [repo] --mode detailed|discovery [--plan <text> | --plan-file <path>] [--base <ref>] [--branch <name>] [--dry-run] [--home <dir>] [--json]`:** Updates `S1` plan, promotes `discovery -> detailed`, or retargets the locked base ref in any non-`DELIVERED` phase (`--mode` optional when `--base` is passed).
- **`maldrek workflow confirm [repo] --owner-approved [--note <text>] [--branch <name>] [--home <dir>] [--json]`:** Locks `PlanConfirmed = true` and `OwnerConfirmed = true` on registered tasks (stateless `Stop` hooks check `active_freeze` only).
- **`maldrek workflow status [repo] [--branch <name>] [--base <ref>] [--reconcile] [--home <dir>] [--json]`:** Read-only phase, tasks, `drift_detected`, `next_required_step`, and effective `[maldrek.workflow]` config; `--reconcile` persists live Git drift reconciliation.
- **`maldrek workflow advance [repo] --to <phase> [--event <label>] [--reason <text>] [--architect-required] [--no-clean] [--base <ref>] [--branch <name>] [--dry-run] [--home <dir>] [--json]`:** Executes a guarded transition across the all-edges statechart (`S0`–`S10`, `S7A`, `S7B`, `S8B`; `S9 -> S4` is removed and replaced by `S9 -> S7A`), enforcing deterministic `S7A -> S7B` triggers (`security-audit` Critical/High > 0, `architect_handoff = "always"`, `Round >= 2`, `>= 2` distinct failing passes or `triage` `findings >= 5`, failed `in_loop` task triggers, or `sweep-stamp --pass triage --architect-required`), persisted spec revision sync, `PassTriage` stamp check on `S7 -> S7A -> S4` (when `independent_triage = true && state_machine = "enforce" && sweep_gate != "off"`, and not entering from `S8`/`S9`/`S10`), pure read-only `--dry-run` (zero directory or lockfile creation), and `History` entries recording live `HeadSHA` and `NonExemptTreeHash`. On transition to `S10` (`DELIVERED`), persists the atomic `DELIVERED` state first and then triggers safe, best-effort post-delivery cleanup when `hygiene.auto_clean_on_delivery = true` (opt out via `--no-clean`; cleanup warnings never fail delivery).
- **`maldrek workflow task {add, record, remove} [repo]`:**
  - `add`: `--id <id> --slot pre_loop|in_loop|post_loop --title <text> [--domain <slug>] [--branch <name>] [--home <dir>] [--json]`
  - `record`: `--id <id> --status running|clean|failed [--findings <N>] [--severity-tally <C/H/M/L>] [--agent-id <id>] [--loaded-skill <skill>] [--note <text>] [--base <ref>] [--branch <name>] [--home <dir>] [--json]` *(cross-verifies `SWEPT_CLEAN`, live tree hash, and matching `spawn_log.json` entries — exact `TreeHash` when frozen AND spawn timestamp `>=` latest `S8` entry on hooked multi-agent harnesses — for `in_loop` domain tasks)*
  - `remove`: `--id <id> --reason <text> [--branch <name>] [--home <dir>] [--json]` *(allowed only in `S1` pre-confirm or `S8B` when unconfirmed and clean, unless overridden by owner-terminal `allow-once --action workflow-override`)*
- **`maldrek workflow reset [repo] --reason "<why>" [--branch <name>] [--home <dir>] [--json]`:** Governed by repo-locked `hygiene.config_anti_tamper` (owner-terminal-only before `allow-once` in `strict` `"enforce"`, passing non-halting warning in `standard` `"advisory"`, skipped in `light` `"off"`).

#### Exit Codes (`maldrek workflow`)

- **`0`**: Operation succeeded (including `workflow status` when no workflow exists or `ModeExcluded`).
- **`1`**: Guard/validation/policy/state-transition/containment error.
- **`2`**: CLI usage error (missing required flags, mutually exclusive `--plan`/`--plan-file`, or invalid `--task` format).

### 20. `maldrek clean [repo]`

Deterministically prune stale external per-repo state (`sweeps/`, `specs/`, `workflow/`, `compaction/`, `protected/`), stale/invalid tailored cache entries, and managed or explicit temp artifacts without ever modifying repository files, active sweep freeze lockfiles, or linked git worktrees. Walks upward to `.maldrek.toml` (stopping at `.git`), supports Project Mode and zero-footprint Global Mode, and returns a no-op `ok: true` summary in `excluded` mode. Permitted for Lead and `git-workflow` outside `active_freeze` in `hooks guard`; freeze-blocked during an active sweep freeze (plus defense-in-depth `skipped_active_freeze` in `hygiene.Clean`) while `--dry-run` remains allowed. `InspectStateDiskUsage` reports `protected_bytes` alongside the other external state subdirectories.

| Flag | Default | Description |
| --- | --- | --- |
| `repo` | `.` | Target repository directory (mutually exclusive with `--repo`, exit `2`). |
| `--repo <dir>` | `.` | Explicit target repository directory. |
| `--home <dir>` | current home | Override user home directory. |
| `--cache-dir <dir>` | OS cache dir | Override external tailored-specialist cache root directory. |
| `--base <ref>` | configured/inferred default | Base git ref used when evaluating stale branch state. |
| `--dry-run` | `false` | Report prunable entries and byte totals without deleting anything. |
| `--json` | `false` | Emit structured JSON output (`ok`, `mode`, `dry_run`, `repo`, `state_dir`, `cache_dir`, `skipped_active_freeze`, `state`, `cache`, `temps`, `total_pruned`, `total_freed_bytes`, `warnings`). |
| `--state` | default all | Clean external per-repo state (`sweeps/`, `specs/`, `workflow/`, `compaction/`, `protected/`). |
| `--cache` | default all | Prune stale/invalid tailored cache entries. |
| `--temps` | default all | Clean managed temp artifacts under external state and cache directories. |
| `--temp-path <path>` | none | Repeatable explicit temp path to remove safely (symlink-safe; all explicit paths are validated fail-closed before any mutation occurs). |

When none of `--state`, `--cache`, `--temps`, or `--temp-path` is passed, `maldrek clean` cleans all three scopes (`state`, `cache`, and `temps`).

#### Exit Codes (`maldrek clean`)

- **`0`**: Operation succeeded (including `--dry-run`, `ModeExcluded` no-op, and `skipped_active_freeze` advisory skip).
- **`1`**: Operational, validation, containment, or config error (e.g., invalid explicit `--temp-path`).
- **`2`**: CLI usage error (e.g., combining positional `[repo]` with `--repo`, invalid flags).

### 21. `maldrek completion {bash, zsh, fish, powershell}`

Generate native shell autocompletion scripts directly from Cobra for `bash`, `zsh`, `fish`, or `powershell` (run `maldrek completion <shell> --help` for per-shell installation instructions).
