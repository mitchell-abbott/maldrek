<p align="center">
  <img src="assets/logo.svg" width="128" height="128" alt="Maldrek logo" />
</p>

# Maldrek

**`maldrek` gives AI coding agents across a wide variety of harnesses one consistent engineering workflow—branch-first discipline, adaptive specialist orchestration, an intent-first quality bar, and frozen read-only review sweeps—without bloating your repositories.** Install the workflow skills globally once per machine, pair them with thin `< 3.5 KB` managed repo shims (or run zero-footprint Global Mode with zero committed files), and enforce everything with a single static Go binary (zero runtime dependencies).

[Quickstart](#10-second-quickstart) · [Install Options](#install-options) · [AI Prompts](#ai-prompts-install--upgrade) · [Day-to-Day Workflow](#how-day-to-day-work-feels) · [Profiles](#workflow-profiles) · [Configuration](#configuration-overview-3-files-4-layers) · [Operating Modes](#three-operating-modes) · [Harnesses](#supported-harnesses) · [Recipes](#common-recipes) · [Full Config & CLI Reference](https://github.com/mitchell-abbott/maldrek/blob/main/docs/configuration.md)

## Why `maldrek` (Hybrid Distribution)

Teams mix AI coding harnesses (`Antigravity`, `Claude Code`, `Codex`, `Copilot`, `Junie`, `OpenCode`, `Pi`, `Qwen Code`, `DeepSeek Harness`, `Goose`, `Hermes Agent`, `Cursor`, `Windsurf`, `Gemini CLI`, `Cline`, `Roo Code`, `Amp`, `Kiro`, `Factory Droid`) on the same codebase. Copying specialist skills into repos bloats git history and drifts across tools, while leaving workflow rules in chat lets agents forget them.

- **Global plugin, workflow skills, & user-level hooks (once per machine):** `maldrek install-global` installs the dual-native Antigravity + Claude Code plugin, five portable workflow skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`), and user-level harness lifecycle hooks by default for detected hook-capable harnesses (skipping `not_applicable` harnesses and repo-only `copilot` cleanly; pass `--no-hooks` to opt out). Third-party user specialist skills stay in your home directory and are **never** copied into repositories (`skills_mode = "global"`).
- **On-Demand Hand-Tailored Specialists, 38 SDLC Blueprints, Model/Effort Tier Routing, & `/swarm` Playbooks (zero third-party catalog required):** Works cleanly out of the box with zero external skill packs (`[maldrek.specialists].tailor_missing = "auto"`). Ships **38** canonical embedded blueprints (`15` workflow roles incl. tailored lead `coordinator`, `auditor`, `verifier`, and `release-manager` + `15` stack/craft domains + `8` on-demand non-coding SDLC domains) and **7** named `/swarm` SDLC playbook presets (`discovery`, `design-to-build`, `launch-readiness`, `compliance-review`, `incident-response`, opt-in `arena` multi-approach/multi-model bakeoffs, and `full-sdlc`), resolved in one call via `maldrek skills blueprints [--kind|--presets]` and `maldrek skills match --preset <name> [--domain <slug>...]`. Every specialist carries harness-agnostic 4-tier model × 4-level effort recommendations (`recommended_model_tier`, `recommended_effort`) with anti-weakening minimum floors enforced across `skills validate`, `sweep-verify`, and `hooks guard` (`model_below_floor`), paired with optional personal/local-only multi-vendor `[maldrek.specialists.tier_map.<harness>]` failover lists managed deterministically via `maldrek user-config set-tier` (never committed to shared `.maldrek.toml`). Missing, weak-matched, or stale domains are hand-tailored directly from your repo's live stack manifests, rules, and SHA-256 fingerprints, validated fail-closed across 5 deterministic Go security/depth gates (`maldrek skills {blueprints, tailor-brief, validate, promote, cache, sync-metadata}`), and stored in an external per-repo cache by default (`storage = "cache"`, zero repo footprint)—or opt into version-controlled team consistency via `storage = "repo"` (`.maldrek/specialists`, governed by the `generated_at` body-only hard rule and `missing_hard_blocker` sync across 20 core domains, with deterministic `maldrek skills sync-metadata` syncing version/hashes and backfilling missing tier/effort metadata while preserving `generated_at` and Markdown bodies verbatim).
- **Thin `< 3.5 KB` managed-block repo shims & default hooks:** `maldrek init` writes `.maldrek.toml`, inserts a compact `<!-- maldrek:start --> ... <!-- maldrek:end -->` contract into each enabled harness's rule file—preserving your project-specific rules outside those markers byte-for-byte (including `CRLF`)—and installs native Git hooks (`pre-commit`, `pre-push`, `commit-msg`, preserving any custom existing hooks with a warning) plus repo-level harness lifecycle hooks by default (pass `--no-hooks` to opt out).
- **Code-First deterministic CLI & Universal 27+9 Language Parity:** Any deterministic workflow step or check (diff/reference/pre-commit bundling, baseline subsystem chunking, Tier 2 simplification analysis via `sweep-prep --simplify [repeatable --scope <path> | --baseline]`, Bar gates, diff-scoped static pre-screens for secrets, target-repo Python compatibility, advisory performance, and advisory Type-1/Type-2 code duplication, security- and performance-surface triggers honoring `bar.security_audit` and `bar.performance_audit`, specialist routing, test parity & stub generation, findings ledger updates & inspection, nits logging/resolving/linting/listing/archiving, CI scaffolding, native Git & harness hooks, and read-only onboarding discovery) runs in compiled Go `maldrek` CLI code rather than LLM prose—keeping skill instructions focused on judgment, reasoning, and orchestration for faster, lower-token, reproducible runs. Every language-aware subsystem maintains 100% parity across all **27 canonical languages** (`testparsers.AllLanguageAdapters`) and all **9 companion format families** (`perfspecs.ExtraSurfacePerfSpecs`) via explicit capability registries and single-source-of-truth `testparsers.MatchesTestPath`, locked in CI by `TestUniversalLanguageParityContract`.
- **Architect-First Spec Handoff (`maldrek spec` & `[maldrek.specialists].architect_handoff`):** Before multi-file or boundary-sensitive coding starts, `researcher` → `architect` persists a validated 6-section spec in zero-footprint external per-branch state (`maldrek spec {save,validate,show,clear}`), auto-attached to `sweep-prep` and `hooks compact-reminder` and governed in `hooks guard` by `specialists.architect_provenance` (`architect_spec_missing`: `enforce` in `strict` behind single-use `allow-once --action architect-spec`, passing `advisory` in `standard`, `off` in `light`).
- **Deterministic Per-Branch Workflow State Machine (`maldrek workflow`), Config-Driven Gates, & Asymmetric Sovereignty (`[maldrek.workflow]`):** Enforces an optional zero-footprint external per-branch workflow state machine (`S0`–`S10`, `S7A`/`S7B`/`S8B`) via `maldrek workflow {init,plan,confirm,status,advance,task,reset}` with profile-calibrated config-driven gates (`[maldrek.workflow]` + 5 `[maldrek.specialists]` enforcement keys + `hygiene.config_anti_tamper` + `bar.protected_files_mode`, with zero-halt `standard` defaults inherited automatically), **53-key** `.maldrek.local.toml` overrides (33 repo-locked keys; zero 4th config tier), branch-scoped `strict` protected-file approval, **3-TOML** anti-tamper protection (`enforce` in `strict`, passing `advisory` in `standard`, `off` in `light`), user-defined model/effort override sovereignty via `.domains.<domain>`, and shared canonical external state across linked worktrees and `/swarm share` workers.
- **Two-Tier Deduplication & Automatic Diff-Scoped Lossless Code Simplification (`[maldrek.simplify]` & `maldrek-simplify`):** Advisory Tier 1 `dedup_prescreen` runs pure-Go Type-1/Type-2 duplication detection across `check-bar` and `sweep-prep` (`WARN`-only, skipped in native `pre-commit`/`pre-push` Git hooks, separate production/test thresholds, mandatory secret redaction); Tier 2 promotes diff-scoped simplification to a first-class automatic sweep pass via `[maldrek.simplify].auto_sweep` (`false` in `light`, `true` in `standard`/`strict`), automatically surfacing candidates, guardrails, and 4-tier `refactoring` specialist bindings in `sweep-prep`, while on-demand `maldrek sweep-prep --simplify [repeatable --scope <path> | --baseline]` pairs with the 5th bundled skill (`maldrek-simplify`) under strict zero-behavior-change and Owner Plan Check-In guardrails.

## 10-Second Quickstart

**Prerequisites:** `git` only — `maldrek` ships as a single static Go binary (`CGO_ENABLED=0`) with embedded plugin manifests, standing rules, all 5 workflow skills, logo asset, and IANA timezone data (zero runtime dependencies; no Python required).

```bash
# 1. Install the static CLI binary (SHA-256 verified)
# macOS & Linux (arm64 / amd64):
curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh

# Windows (x64 & ARM64 — PowerShell):
# irm https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.ps1 | iex

# 2. Register workflow skills and user-level hooks globally for auto-detected harnesses (or pass --all / --no-hooks)
maldrek install-global

# 3. Initialize a repo (shims, native Git hooks, repo harness hooks; --no-hooks to opt out) and gitignore .maldrek.local.toml
maldrek init --update-gitignore

# 4. Run full diagnostics (works from any nested subdirectory inside the repo)
maldrek doctor
```

## Install Options

### Zero-Tap Default Installs (Recommended)

Every official release publishes six static, zero-dependency Go binaries (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`) on GitHub Releases with SHA-256 `checksums.txt` and GitHub SLSA Build Provenance attestations. All plugin manifests, `rules/AGENTS.md`, `assets/logo.svg`, and the five workflow skills are embedded directly in the binary via Go `embed.FS`—no local git checkout or external runtime required:

**macOS & Linux (`arm64` / `amd64` — SHA-256 verified):**

```bash
curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh
```

*(Installs into `~/.local/bin` by default; override with `MALDREK_INSTALL_DIR` or `--install-dir`, and pin a release with `MALDREK_VERSION=vX.Y.Z` or `--version`.)*

**Windows (`x64` & `ARM64` / Snapdragon X — SHA-256 verified):**

```powershell
irm https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.ps1 | iex
```

*(Installs into `%LOCALAPPDATA%\Programs\maldrek\bin` and updates User `PATH` by default; override with `MALDREK_INSTALL_DIR` or `-InstallDir`, and pin a release with `MALDREK_VERSION=vX.Y.Z` or `-Version`.)*

**Cross-Platform Developer Tools (`go` / `mise`):**

```bash
# With Go (>= 1.26)
go install github.com/mitchell-abbott/maldrek/v3/cmd/maldrek@latest

# Or with mise
mise use -g github:mitchell-abbott/maldrek
```

**Optional Homebrew Tap (Non-Default):**

If you prefer Homebrew on macOS or Linux, an optional prebuilt static Go binary formula is also maintained:

```bash
brew install mitchell-abbott/tap/maldrek
```

Then register global skills, plugin assets, and user-level harness lifecycle hooks once per machine (`maldrek install-global` auto-detects installed harnesses and configures hooks by default for hook-capable harnesses, skipping `not_applicable` harnesses and repo-only `copilot`; pass `--all` or `--harnesses ...` to select explicitly, or `--no-hooks` to opt out):

```bash
maldrek install-global
```

When running from a standalone installed binary (embedded `KitAssets`), `install-global --mode auto` automatically **copies** assets into your harness directories cleanly, while local source checkouts continue to symlink on macOS/Linux (explicit `--mode symlink` and `--mode copy` are always honored). Running `maldrek install-global --uninstall` removes the global plugin, workflow skills, and managed global rules blocks without modifying harness settings files.

### Built-In Shell Completions

Generate native autocompletion scripts for your shell via Cobra:

```bash
maldrek completion bash        # or: zsh | fish | powershell
```

For example, in `zsh`: `maldrek completion zsh > "${fpath[1]}/_maldrek"`. Run `maldrek completion <shell> --help` for per-shell setup details.

### Skills-Only (`npx skills add`)

Install only the 5 bundled workflow skills globally (`-g` keeps skills in your user directory rather than polluting project repos):

```bash
npx skills add mitchell-abbott/maldrek --all -g
```

> **Skills-only note:** `npx skills add` installs the 5 `SKILL.md` skills only. Pair it with the static `maldrek` binary (`install.sh`, `install.ps1`, `go install`, or `mise`) for managed repo shims (`init` / `sync` / `uninstall-repo`), `doctor`, `check-tests`, `check-bar`, `scaffold-ci`, `sweep-prep`, `sweep-stamp`, `sweep-verify`, `spec`, `workflow`, `clean`, `hooks`, `skills`, `nits`, `findings`, `user-config`, `completion`, and Antigravity's `plugin.json` + `rules/AGENTS.md`.

### Claude Code Native Plugin Marketplace

Install directly inside Claude Code as a user-scoped plugin (skills/plugin only — pair with the `maldrek` CLI for repo shims and checks):

```text
/plugin marketplace add mitchell-abbott/maldrek
/plugin install maldrek@maldrek --scope user
```

> **On-Demand Hand-Tailored Specialists (`[maldrek.specialists]` & `require_specialist_skills`):** By default across all profiles (`tailor_missing = "auto"`, `storage = "cache"`), `maldrek` works out of the box with **zero** third-party skill catalogs—resolving specialists through 4-tier precedence (**validated fresh repo-stored team skill** → **strong user-installed global skill `>= min_match_score`** → **validated fresh external per-repo cache** → **on-demand hand-tailoring** via `maldrek skills tailor-brief` → Specialist Author → `maldrek skills validate`). `maldrek doctor` passes with zero user-installed skills whenever `tailor_missing != "off"`, while `require_specialist_skills = true` (default in `strict`) still strictly bans generic skill-less fallbacks and an `invalid_repo_skill` always pauses for owner review whenever delegating (`subagents`/`auto`). Opt into `storage = "repo"` (`.maldrek/specialists`) for shared version-controlled team specialists (see [.maldrek/specialists/](.maldrek/specialists/) in this repository for live, validated examples; repo specialists follow the `generated_at` body-only hard rule—updating `generated_at` only on creation or Markdown body edits, never on version/frontmatter-only refreshes, with deterministic `maldrek skills sync-metadata` syncing `maldrek_version`, `stack_manifest_hash`, and `rules_hash` while preserving `generated_at` and Markdown bodies verbatim—enforced fail-closed by `specialist_generated_at` and `repo_specialists_fresh`), set `tailor_missing = "prompt"` to approve before binding or `"off"` for legacy warn/pause behavior, or optionally set `recommended_specialist_catalog` (default `""`) to point to any custom third-party skill catalog URL if desired. Under `orchestration_mode = "single-agent"` (including via gitignored `.maldrek.local.toml`), specialist pauses do not apply and `doctor` skips `specialists` cleanly (`PASS`).

## AI Prompts (Install & Upgrade)

Copy and paste these version-agnostic prompts into your AI coding agent to install, onboard, run an on-demand baseline audit, or upgrade `maldrek`:

### Install Maldrek Globally (First-Time Machine Setup)

```text
Install `maldrek` globally on this machine and configure my AI coding harnesses:

1. Detect my OS/architecture and install the static `maldrek` Go binary using the default zero-tap channel (macOS/Linux: `curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh`; Windows x64/ARM64: `irm https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.ps1 | iex`; or `go install github.com/mitchell-abbott/maldrek/v3/cmd/maldrek@latest`, `mise use -g github:mitchell-abbott/maldrek`, or optional `brew install mitchell-abbott/tap/maldrek`).
2. Verify `maldrek --version`.
3. Run `maldrek install-global` to register the global plugin, `rules/AGENTS.md`, and all 5 bundled `maldrek-*` skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`) for all detected harnesses (never copying specialist skills into project repos).
4. Ask whether I also want zero-footprint Global Mode defaults configured via `maldrek user-config init` (profile, timezone, `state_mode`, `exclude_paths`, `--tailor-missing`, and a personal `--min-free-disk-gb` such as `20`–`50` GB—noting the shared `5.0 GB` default is kept low for CI runners); if `hooks guard` is active and `hygiene.config_anti_tamper = "enforce"` (`strict` default; passing `advisory` in `standard`, `off` in `light`), ask me to run `maldrek user-config init` in my own terminal (non-`--dry-run` `user-config {init,backfill,set-tier}` are owner-terminal-only under `"enforce"`; only `--dry-run`, `show`, and `path` remain agent-allowed).
5. Run `maldrek doctor` and report detected harnesses, global install status, and 4-tier specialist status (noting that zero user-installed skills passes cleanly by default via on-demand hand-tailored specialists).
```

### Onboard a Project Repository (New or Existing)

```text
Onboard this repository onto `maldrek` using the `maldrek-init` skill (on a feature branch if this is an existing repo, never directly on the default branch):

1. Confirm `maldrek --version` is installed globally and read `maldrek-init`.
2. Run `maldrek init --detect --json` first for single-call read-only discovery (git context, existing rules, `README.md`, tests, `.gitignore`, installed harnesses, and recommended flags) and ask me concisely which profile (`light`, `standard`, or `strict`), delivery mode, specialist storage (`cache` default external zero-footprint vs. opt-in team `repo` at `.maldrek/specialists`), and doc layout (solo/small single-file docs vs. multi-developer team `--team --update-gitattributes`) to use if not already clear.
3. Run `maldrek init --update-gitignore` (adding `--team --update-gitattributes` for multi-developer teams and `--scaffold-docs` for a new repo) while preserving any existing unmanaged rules outside `<!-- maldrek:start/end -->` byte-for-byte, and remind me I can raise `hygiene.min_free_disk_gb` (e.g., `20–50 GB`) per-repo in gitignored `.maldrek.local.toml` (or omit `min_free_disk_gb` from `.maldrek.toml` to inherit `~/.config/maldrek/config.toml` while CI falls back to `5.0 GB`).
4. Pre-populate the configured `docs.intent` (tagging inferred items `(Inferred — confirm)`), `docs.how_it_works`, and `docs.tests` (if parity is enabled) paths (single file or directory under `--team`) from real code and history—no blank stubs.
5. Verify with `maldrek config`, `maldrek sync --check`, `maldrek doctor`, and (if parity enabled) `maldrek check-tests`, then surface any `(Inferred — confirm)` intent items for my review.
6. Once onboarding checks pass and inferred intent is confirmed on an existing repo, ask whether I want to run an initial **Baseline Sweep** on a separate follow-up branch (e.g., `chore/baseline-sweep`)—noting it uses more tokens and time than diff-scoped PR sweeps—or defer it for later.
```

### Run a Baseline Sweep (On-Demand Repo Audit)

```text
Run an opt-in Baseline Sweep on this repository using `maldrek-sweep` and `docs.intent` (on a dedicated branch such as `chore/baseline-sweep`, separate from onboarding or feature work):

1. Read `.maldrek.toml`, `docs.intent`, and `maldrek-sweep`, and confirm we are on a dedicated branch off `git.default_branch`.
2. Give me a quick token/time heads-up, generate deterministic subsystem chunks via `maldrek sweep-prep --baseline --out <scratchpad>` (excluding `bar.exempt_review_files` and `tests.ignore_globs`, flagging git `120000` symlinks, and pairing each chunk with matched specialists), and ask whether to audit all chunks or scope to specific subsystems first.
3. Run frozen read-only specialist reviews per chunk (passing each chunk's assigned file list and needed greps upfront—never asking shell-less reviewers to inspect `.git/` or run git/grep) strictly against the 7-item Bar and `docs.intent`, followed by independent triage.
4. Present the triaged Bar findings and ask which classes to fix now (with failing tests first, in focused rounds/PRs) versus log as `Open Follow-Up` items (when `docs.findings` is non-empty and `workflow.findings_hygiene_mode != "off"`, which defaults to `"off"` in `light`) or GitHub Issues; record non-Bar polish in `<nits_dir>/<category>.md` (when `docs.nits_dir` is non-empty and `workflow.findings_hygiene_mode != "off"`).
5. For any implemented code/test fixes, verify tests, `maldrek sync --check`, `maldrek doctor`, and (if parity enabled) `maldrek check-tests`, run a fresh diff-scoped re-review (`<default_branch>..HEAD`) until clean (skipping re-review only when 0 code/test lines changed), and deliver per `git.delivery_mode` (never merge before all required CI/status checks pass).
```

### Upgrade Maldrek Globally (Once per Machine)

> **Upgrading from `stewardkit` (`v2.x`)?** `maldrek` handles the rename end-to-end: `install.sh` creates an atomic symlink redirecting `stewardkit` to `maldrek` (and `install.ps1` installs the redirect shim on Windows), `maldrek install-global` self-heals existing `stewardkit` user installations (migrating config, external state, user-level hooks, Antigravity plugin dir/symlinks and `hooks.json` deduplication, bundled `steward-*` skills, legacy global rules across all 15 harnesses, stale tailored caches, and untracked `.git/hooks` shims without clobbering user content), `MALDREK_*` falls back to non-empty `STEWARDKIT_*` environment variables, and `maldrek sync` migrates tracked repository files, `.github/workflows/stewardkit-ci.yml`, `.pre-commit-config.yaml`, repo-level harness hooks, `.git/hooks/*`, and specialist metadata in-place while preserving specialist bodies and `generated_at` timestamps byte-for-byte.

```text
Upgrade my local `maldrek` (or legacy `stewardkit`) installation to the latest version and refresh all global harness assets:

1. Detect every installed `maldrek` AND legacy `stewardkit` channel on this machine (`install.sh` / `~/.local/bin`, `install.ps1`, `go install`, `mise`, optional Homebrew tap, `npx skills add`, and Claude Code `/plugin` `stewardkit@stewardkit`) and upgrade whichever CLI install(s) exist to the latest static Go `maldrek` release binary (reinstalling `npx skills add mitchell-abbott/maldrek --all -g` only if skills-only `npx` was used).
2. Verify `maldrek --version` reflects the new release (and confirm `which maldrek` / `Get-Command maldrek` resolves to the upgraded binary).
3. Run `maldrek install-global` (adding `--with-global-rules` if global harness workflow rules were previously installed on this machine) to refresh the global plugin, `rules/AGENTS.md`, all 5 bundled `maldrek-*` skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`), and user-level harness lifecycle hooks for all detected harnesses—automatically migrating any legacy `stewardkit` user config, external state, user hooks, global rules, Antigravity plugin/symlinks, bundled `steward-*` skills, and stale caches without touching unrelated user skills or config.
4. If Claude Code reports a legacy `stewardkit@stewardkit` marketplace plugin (surfaced by `maldrek doctor`), give me the exact slash commands to run inside Claude Code: `/plugin uninstall stewardkit@stewardkit` (and `/plugin marketplace remove stewardkit` if present), followed by `/plugin marketplace add mitchell-abbott/maldrek` and `/plugin install maldrek@maldrek --scope user`.
5. If `~/.config/maldrek/config.toml` exists on this machine, ask me to run `maldrek user-config backfill` in my own terminal (under `hygiene.config_anti_tamper = "enforce"`, the `strict` default, non-`--dry-run` `user-config {init,backfill,set-tier}` are owner-terminal-only; passing `advisory` in `standard`, `off` in `light`, and `--dry-run`, `show`, `path` remain agent-allowed) to surgically backfill new defaults while preserving custom values, comments, and line endings—and if I use `strict` repos with `specialists.model_routing = "recommended"`, remind me I can configure personal `[maldrek.specialists.tier_map.<harness>]` entries via `maldrek user-config set-tier` (or set `model_routing = "inherit"` in my user/local config).
6. Run `maldrek doctor` and confirm `legacy_migration` reports `PASS` (zero remaining legacy artifacts), reporting the upgraded version, refreshed harnesses, any backfill changes, and any warnings.
```

### Upgrade & Sync a Project Repository

```text
Upgrade and sync this repository to the latest installed `maldrek` version (handles both `v2.x stewardkit -> v3.x maldrek` and `v3.x -> v3.y` upgrades) on a feature branch—never directly on the default branch—following `maldrek-orchestrate` and `maldrek-sweep`:

1. Verify `maldrek --version`, run `maldrek config` (inspecting effective `orchestration_mode`, `workflow.state_machine`, `specialists.storage`, `bar.real_cases_only`, `warnings`, and `--json` `sync_drift`), and create a clean feature branch off `git.default_branch` (delegating git commands to `git-workflow` when subagents are active, or running inline under `orchestration_mode = "single-agent"`).
2. If `workflow.state_machine = "enforce"` (default in `strict`), initialize the branch workflow (`maldrek workflow init --mode detailed`), summarize the concise upgrade plan and confirm with me (`maldrek workflow confirm --owner-approved`), and advance to `S4` (`maldrek workflow advance --to S4`) before running mutating sync commands.
3. Run `maldrek sync --backfill-harnesses --backfill-config` (delegating to the `documentation` specialist when subagents are active—never Lead or `git-workflow`—or running inline in `single-agent`). This automatically migrates `.stewardkit.toml` -> `.maldrek.toml` (and strips removed `ratchet_no_growth_globs`), migrates `.stewardkit.local.toml` -> `.maldrek.local.toml` header-only (preserving override values), moves `.stewardkit/specialists/` -> `.maldrek/specialists/` and syncs specialist metadata (`maldrek_version`, hashes, tier/effort defaults) while preserving bodies and `generated_at`, migrates scaffolded `.github/workflows/stewardkit-ci.yml` -> `.github/workflows/maldrek-ci.yml`, updates `.pre-commit-config.yaml` repo URL/rev/hook IDs (remote and local), upgrades all existing repo-level harness hooks and untracked `.git/hooks/*` shims, cleans legacy `.stewardkit.local.toml` entries from `.gitignore` (in-place replace or dedup-remove when absent on disk) and rewrites `# StewardKit` comments in `.gitattributes`, refreshes all managed `<!-- maldrek:start/end -->` rule blocks (including `.cursor/rules/maldrek.mdc` and Copilot frontmatter), and migrates legacy default `harnesses` lists to `"all"` while preserving custom subsets, unmanaged rules, comments, and `CRLF`.
4. Note that under `hygiene.config_anti_tamper = "enforce"` (`strict` default; passing `advisory` in `standard`, `off` in `light`), `.maldrek.toml`, `.maldrek.local.toml`, and `~/.config/maldrek/config.toml` are agent-immutable under `hooks guard`: if any manual policy adjustment or coexisting legacy config removal is needed, pause and give me the exact owner-terminal edit/command instead of editing TOML directly.
5. If `maldrek sync` or `maldrek doctor` flags Gate D body drift (such as `missing_hard_blocker`, `adversarial_mission_framing`, or `vendor_model_name`) or stale `stewardkit` references inside `.maldrek/specialists/*/SKILL.md` under `specialists.storage = "repo"`, delegate those Markdown body updates (plus updating `generated_at`) strictly to `specialist-author` (verifying with `maldrek skills validate --all-repo`), then re-run `maldrek skills sync-metadata`.
6. Audit docs, nits, findings, and unmanaged rules for surviving legacy references: inspect `docs.intent`, `docs.how_it_works`, `docs.tests`, `docs.findings` (single file or `--team` directory), active files in `docs.nits_dir`, `README.md`, and unmanaged user prose in `AGENTS.md` / harness rule files for any surviving `stewardkit`, `.stewardkit`, or `steward-*` references (also surfaced by `maldrek doctor`). **Do NOT blindly find-and-replace / name-swap `stewardkit` -> `maldrek`**—substantively review each hit: update outdated workflow/CLI/config descriptions accurately for `maldrek`, resolve/prune or archive obsolete `v2` nits and findings that no longer apply, and preserve genuinely historical entries in `CHANGELOG.md` and `archive/` directories.
7. Check any custom non-scaffolded `.github/workflows/*.yml` files for hardcoded `stewardkit` commands or tags, and if `.github/workflows/maldrek-ci.yml` exists, run `maldrek scaffold-ci --check` (refreshing with `maldrek scaffold-ci --force` if drifted and keeping `--allow-missing-specialists` on headless CI `maldrek doctor` steps if using `tailor_missing = "off"` with `require_specialist_skills = true`). If `bar.real_cases_only = true` flags `missing_real_case_provenance`, record provenance on open findings or note it before sweep.
8. Verify `maldrek sync --check`, `maldrek doctor` (confirming `legacy_migration` reports `PASS` with zero remaining legacy doc/nit/unmanaged-rule audit items), `maldrek check-bar`, and (when `bar.require_tests_doc_parity = true`) `maldrek check-tests`, then run the full `maldrek-sweep` and deliver per `git.delivery_mode` (never merging before all required CI/status checks pass).
```

## How Day-to-Day Work Feels

### The 5 Bundled Skills

| Skill | What It Does | Example Prompt |
| --- | --- | --- |
| **`maldrek-init`** | Onboards a new repo (short interview + starter docs) or an existing repo (reads code/history, backfills `docs/intent.md` with `(Inferred — confirm)` tags, preserves existing rules). | *"Run `maldrek-init` on this repo with the `standard` profile."* |
| **`maldrek-orchestrate`** | Plans branch-first work, adapts to subagents or phased single-agent hats, checks cross-file coherence, and enforces disk/secret/anti-loop hygiene. | *"Use `maldrek-orchestrate` to implement webhook retries on a feature branch."* |
| **`maldrek-sweep`** | Runs pre-sweep gates & frozen diff handoffs (`maldrek sweep-prep`), diff-scoped read-only review (with parallel security, performance, and automatic diff-scoped simplification passes whenever enabled by `bar.security_audit`, `bar.performance_audit`, or `simplify.auto_sweep` and triggered), independent triage, all-inclusive class fixes, fresh re-reviews, pre-release all-0s security audit gates, PR/merge delivery, and temp cleanup. | *"Run `maldrek-sweep` on this branch before opening the PR."* |
| **`maldrek-intent-bar`** | Enforces `docs.intent` authority, the 7-item Quality Bar, categorized out-of-bar nits, optional `real_cases_only`, and test/doc parity standards. | *"Triage these review findings against `maldrek-intent-bar`."* |
| **`maldrek-simplify`** | Runs lossless code simplification and deduplication sweeps (`maldrek sweep-prep --simplify [repeatable --scope <path> | --baseline]`, complementing automatic diff-scoped simplification under `simplify.auto_sweep`), routing `refactoring` specialists under strict zero-behavior-change, anti-over-abstraction, and owner plan check-in guardrails before a mandatory frozen `maldrek-sweep`. | *"Use `maldrek-simplify` to deduplicate and simplify this branch diff."* |

### 4-Step Branch Lifecycle

1. **Branch & plan (`maldrek-orchestrate`):** Create a feature branch off `git.default_branch` via plain `git switch --no-track -c <branch> <default_branch>` and check cross-file coherence before editing.
2. **Implement & test:** Delegate to user-level specialists (or switch hats cleanly in single-agent mode) with unit tests covering the full behavior class.
3. **Frozen sweep (`maldrek-sweep`):** Checkpoint-commit via plain `git commit -m "<msg>"` (protected natively by `pre-commit`/`commit-msg` Git hooks and honoring `git.push_policy` — default `"on-delivery"` commits locally during sweeps and pushes once at Step 6 delivery; `"every-commit"` pushes each checkpoint/fix commit), generate the frozen diff handoff with `maldrek sweep-prep`, freeze the working tree, run diff-scoped read-only review (plus parallel read-only **Security Audit**, **Performance Audit**, and automatic diff-scoped **Simplification** passes whenever enabled via `bar.security_audit` / `bar.performance_audit` / `simplify.auto_sweep` and triggered by surface detection, `perf_prescreen` escalation, or diff simplification candidates, reporting `X Critical | X High | X Medium | X Low` for security/performance and logging micro-optimization polish to `docs/nits/performance.md`) and independent triage against The Bar, fix all kept findings in one round (running **Pre-Commit Fix-Verification Triage** on Round 2+ fixes via `maldrek sweep-prep --pre-commit` across sibling callers/detectors and prior rounds' fixed findings in `docs.findings` to ensure nothing resurfaced before re-sweeping), and re-review/re-audit with fresh specialists until clean (`0` kept findings) with zero un-swept post-sweep pushes. Performance Auditing covers per-PR sweeps and on-demand Baseline Sweeps, while Security Auditing also remains the mandatory single-PR pre-release gate requiring a fresh full-release-scope (`<stable_branch>..HEAD`) independent audit returning all 0s (`0 Critical | 0 High | 0 Medium | 0 Low`) after the last fix—converged on at most one single hardening PR before merging (no multi-PR audit-fix loops)—before cutting any release.
4. **Deliver & clean up:** Stamp branch completion via `maldrek findings complete --summary "<summary>"` (which clears non-dropped active branch rows by default while preserving `Dropped` rows verbatim; pass `--keep-active` to opt out), verify `maldrek check-bar` and `maldrek sweep-verify`, push via plain `git push` (protected natively by `maldrek hooks run pre-push` enforcing `no_force_push`, `default_branch_push`, `sweep_receipt`, `check_bar`, `tests_parity`, `workflow_state`, and `findings_hygiene`), open/merge via plain `gh pr create --body-file <scratchpad>` / `gh pr checks` in `pull-request` mode (or plain `git switch`/`git merge`/`git push` in `direct-merge` mode per `git.delivery_mode`/`git.merge_strategy`), and automatically prune stale external state, cache entries, and managed temps on `S10` delivery (`hygiene.auto_clean_on_delivery`, opt out via `--no-clean`) or anytime via `maldrek clean`.

### Baseline Sweeps (On-Demand Repo Audits)

Day-to-day `maldrek-sweep` runs are strictly diff-scoped (`<default_branch>..HEAD` + affected callers/docs) so routine PRs stay fast and cheap. Whenever you want to audit code untouched by recent PRs, you can run an opt-in **Baseline Sweep** at any time on explicit owner request—suggested right after onboarding an existing repository via `maldrek-init`, and equally useful before a major release, after large refactors, on a periodic health-check cadence, or scoped to a specific subsystem—always on a dedicated branch (e.g., `chore/baseline-sweep`) to surface bugs, safety bypasses, wrong docs, or doc-reading tests in untouched files.

Baseline sweeps use `maldrek sweep-prep --baseline [--max-bytes <N>] --out <handoff_file>` to deterministically partition tracked non-exempt files by subsystem (excluding `bar.exempt_review_files` and `tests.ignore_globs`, flagging git `120000` symlinks plus security and performance surfaces when enabled, and pairing each chunk with matched specialist bindings), apply the same 7-item Bar, `docs.intent` authority, and independent triage, and let you choose which Bar classes to fix immediately (with failing-first tests, fresh diff-scoped re-review, and guarded delivery) versus defer as `Open Follow-Up` items (when `docs.findings` is non-empty and `workflow.findings_hygiene_mode != "off"`, which defaults to `"off"` in `light`) or GitHub Issues while logging non-Bar polish in `<nits_dir>/<category>.md` (when `docs.nits_dir` is non-empty and `workflow.findings_hygiene_mode != "off"`). Routine feature branches always remain fast and diff-scoped.

### Deduplication & Lossless Code Simplification (Two-Tier Design)

Maldrek pairs lightweight routine duplication awareness with automatic diff-scoped simplification and on-demand scoped/baseline refactoring sweeps across all **27 canonical languages** and **9 companion format families**:

- **Tier 1 — Advisory `dedup_prescreen` (`[maldrek.simplify]`):** Runs automatically inside `maldrek check-bar` and `maldrek sweep-prep` (enabled by default in `standard`/`strict`, disabled by default in `light`, skippable via `--no-prescreens`, and skipped in native `pre-commit`/`pre-push` Git hooks). Detects Type-1 exact and Type-2 token-normalized clones across diff-vs-diff, same-file, and diff-vs-repo scopes with separate production (`min_lines = 8`) and test (`test_min_lines = 15`) thresholds (`min_tokens = 50`, `ignore_globs = []`) and unconditional secret redaction. Strictly advisory (`WARN`-only—never blocks sweeps or delivery and never escalates `performance_audit_required`).
- **Tier 2 — Automatic Diff-Scoped Simplification (`simplify.auto_sweep`) & On-Demand `maldrek-simplify` / `maldrek sweep-prep --simplify`:** Controlled by `[maldrek.simplify].auto_sweep` (`false` in `light`, `true` in `standard`/`strict`; overridable in the 53-key `.maldrek.local.toml` / Project-Mode user allowlist, and surgically backfilled in project `.maldrek.toml` via `maldrek sync --backfill-config`, while `maldrek user-config init` / `user-config backfill` intentionally omit profile-varying keys so user config does not override `light`/`strict` repo profiles). During standard diff-scoped `maldrek sweep-prep`, when `auto_sweep = true` and candidates are detected across the 4 deterministic detectors (ranked clone clusters, structural complexity hotspots, zero-caller private helper candidates with `verify_before_deleting: true`, and trivial redundancy patterns) or `dedup_prescreen`, `sweep-prep` automatically sets `simplify_enabled = true` and `simplify_required = true`, populates redacted `simplify_triggers` and `simplify_report`, embeds `## Simplification Trigger`, `## Simplification & Deduplication Candidates`, and `## Lossless Simplification Guardrails`, and binds the 4-tier `refactoring` specialist (backed by the embedded `refactoring` blueprint and validated repo showcase at `.maldrek/specialists/refactoring/SKILL.md`). Pass explicit `maldrek sweep-prep --simplify` (branch diff, overriding `auto_sweep = false`), `--simplify --scope <path>` (repeatable, e.g. `--scope pkg/a --scope pkg/b`; explicit repo-relative files/directories), or `--simplify --baseline` (whole-repo) with `maldrek-simplify` for targeted or repo-wide refactoring—enforcing mandatory Owner Plan Check-In before broad `--scope`/`--baseline` edits, strict zero-behavior-change and Rule-of-Three anti-over-abstraction invariants, and a mandatory fresh frozen `maldrek-sweep` before delivery.

### The Bar vs. Categorized Nits

| What **IS** a Finding (The Bar — 7 Items) | What Is **NOT** a Finding (Categorized Nits) |
| --- | --- |
| 1. **Bug** (wrong logic, state, output, or corrupted data) | Wording polish or doc phrasing tweaks |
| 2. **Bad alert** (wrong, misleading, noisy, or high-volume) | Formatting or stylistic preferences |
| 3. **Bypassed safety/security rule** (auth, isolation, halts, caps) | Speculative coverage edges |
| 4. **Incorrect docs** (contradicting code, CLI flags, or `docs.intent`) | Optional internal refactors |
| 5. **Doc-reading test** (test reading repo Markdown instead of app behavior) | Minor DX / ergonomics polish |
| 6. **Tests-doc parity gap** *(when `bar.require_tests_doc_parity = true`)* | *(Logged by category in `<nits_dir>/<category>.md`—never one giant `nits.md`—sweep-exempt and cleaned up only on the owner's schedule.)* |
| 7. **Avoidable manual owner step** (command/edit an agent can automate) | |

## Workflow Profiles

Choose a preset with `maldrek init --profile <light|standard|strict>` (default: `standard`):

- **`light`** — Fast solo repos: direct merges, minimal starter docs (`intent` + `how-it-works` only), streamlined single-pass review without `docs/findings.md` or `docs/nits/` ceremony.
- **`standard` (default)** — Balanced teams: PR delivery, full frozen sweep, categorized nits, `no_test_figures_in_docs`, and opt-in test parity disabled by default.
- **`strict`** — High-rigor / regulated repos: requires subagent delegation and validated specialist bindings (`require_specialist_skills = true`, satisfied out of the box by on-demand hand-tailored specialists or installed/repo-stored skills), PR delivery (override with `--delivery-mode direct-merge` for solo owners), and 1:1 `docs.tests` parity enforced in `doctor`.

| Setting | `light` | `standard` (default) | `strict` |
| --- | --- | --- | --- |
| `orchestration_mode` | `"auto"` | `"auto"` | `"subagents"` |
| `require_specialist_skills` | `false` | `false` | `true` |
| `git.delivery_mode` | `"direct-merge"` | `"pull-request"` | `"pull-request"` |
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

- **Effortless profile switching:** By default, `maldrek init` writes minimal TOML (`config.DumpConfig(cfg, false)`): it always emits `bar.{security,performance,verifier,release}_audit_{mode,paths}`, `specialists.architect_handoff`, and `[maldrek.simplify]` with the profile's `verifier_audit_mode`, `release_audit_mode`, `architect_handoff`, `auto_sweep`, and `dedup_prescreen` defaults (omitting any of those five manually still inherits from `profile`), while omitting the **26** minimal-dump profile-governed keys matching `config.ProfileDefaults[profile]` (`8` core + `hygiene.config_anti_tamper` + `bar.protected_files_mode` + `11` workflow + `5` specialists; `workflow.context_window_tokens = 0` also omitted when `0`) plus default `git.push_policy` (`"on-delivery"`), `bar.security_audit` (`true`), `bar.performance_audit` (`true`), empty `bar.blocked_new_globs`, `specialists.model_routing` (`"recommended"`), and `specialists.coordinator_model_routing` (`"advisory"`). `--full` materializes all 26 omitted profile keys plus `git.push_policy`, `bar.security_audit`, `bar.performance_audit`, `bar.blocked_new_globs`, `specialists.model_routing`, and `specialists.coordinator_model_routing` (personal/local `specialists.tier_map` is never emitted in `.maldrek.toml`). Existing repos and `~/.config/maldrek/config.toml` inherit the zero-halt `standard` defaults automatically on upgrade with zero manual edits. Editing `profile = "strict"` later switches every omitted key automatically; explicitly written keys stay pinned.
- **When to run `maldrek sync`:** Only when changing `harnesses`, `antigravity_file`, `junie_legacy_guidelines`, `copilot_apply_to`, or after upgrading `maldrek`. Changing `profile`, `git.*`, `hygiene.*`, `bar.*`, `docs.*`, `tests.*`, `workflow.*`, `specialists.*`, or `simplify.*` requires **no** `sync` because managed blocks reference `.maldrek.toml` keys generically. In Project Mode, `maldrek config` runs a non-blocking read-only drift check (reporting `sync_drift` in `--json` and a `maldrek sync` reminder in `warnings`, always exiting `0`, skipped in Global/Excluded modes), and `maldrek-orchestrate` / `maldrek-sweep` verify `maldrek sync --check` during pre-flight.

### Usage & Runtime Trade-offs

Maldrek's `standard` and `strict` profiles intentionally spend **more tokens and wall-clock time** than unstructured single-pass prompting. Each delegated subagent opens a fresh context window, and `maldrek-sweep` runs frozen diff-scoped reviews, independent triage, and fresh re-review rounds until `0 kept findings`—typically ~2–5× the usage and latency of a one-shot edit on non-trivial PRs, in exchange for catching real edge-case bugs before merge.

**How to dial usage & speed down:**

- Use `profile = "light"` for prototypes, scripts, or tight token budgets (single-pass review, skipping `docs/findings.md`, `docs/nits/`, and `docs/tests.md` parity).
- Set `orchestration_mode = "single-agent"`—even just personally in gitignored `.maldrek.local.toml` or `~/.config/maldrek/config.toml`—to keep work in one context window via phased hat-switching instead of spawning subagents.
- Reserve `strict` for production-critical or shared repositories where thorough multi-round verification outweighs turnaround time.
- Keep on-demand **Baseline Sweeps** strictly opt-in: auditing a whole repository or subsystem consumes significantly more tokens and wall-clock time than diff-scoped PR sweeps, so scope them by subsystem on medium/large repos and defer lower-priority Bar items to follow-ups or GitHub Issues.

## Configuration Overview (3 Files, 4 Layers)

| File | Scope | Committed? | Purpose |
| --- | --- | --- | --- |
| **`.maldrek.toml`** | Team / CI | **Yes** | Shared policy (`profile`, harnesses, `git`, `bar`, `hygiene`, `docs`, `tests`, `specialists`, `simplify`). |
| **`.maldrek.local.toml`** | Per-repo personal | **No** (gitignored) | **53** personal/workflow/model overrides (33 repo-locked keys stay shared-only; see [`docs/configuration.md`](https://github.com/mitchell-abbott/maldrek/blob/main/docs/configuration.md)). |
| **`~/.config/maldrek/config.toml`** | Per-machine user | **No** (user home) | Personal Project Mode fallbacks (same **53** keys, incl. multi-vendor `tier_map` & `hygiene.allow_agent_allow_once`) + full Global Mode defaults (**64** user-level keys) & `[maldrek.projectless]`. |

**4-Layer Precedence:** `1. Profile defaults` → `2. User config` → `3. Shared .maldrek.toml` → `4. Local .maldrek.local.toml` *(inspect effective values and provenance anytime with `maldrek config [--json]`)*.

```toml
# .maldrek.toml (minimal — profile-matching keys omitted so switching `profile` updates them)
[maldrek]
schema_version = 1
profile = "standard"
harnesses = "all"        # Or an explicit list, e.g. ["claude", "codex"]

[maldrek.git]
default_branch = "main"
merge_strategy = "no-ff"
# push_policy = "on-delivery"  # Default: commit locally during sweeps, push at delivery ("every-commit" pushes each commit)

[maldrek.docs]
timezone = "local"       # Detects TZ / /etc/localtime, falls back to UTC
nits_dir = "docs/nits"   # Set "" to disable categorized nits
```

```toml
# .maldrek.local.toml (gitignored personal override — 53 allowlisted keys)
[maldrek]
orchestration_mode = "single-agent"

[maldrek.git]
push_policy = "on-delivery"       # "on-delivery" (default) or "every-commit" (other git.* keys stay locked)

[maldrek.docs]
timezone = "America/Chicago"

[maldrek.hygiene]
min_free_disk_gb = 50.0           # Personal machine floor (keeps shared 5.0 GB CI-safe)

[maldrek.specialists]
model_routing = "recommended"     # "recommended" (default) or "inherit"
coordinator_model_routing = "advisory"  # "advisory" (default), "auto", or "off"
```

```toml
# ~/.config/maldrek/config.toml (user-level defaults — `maldrek user-config init` & `user-config set-tier`)
[maldrek]
schema_version = 1
profile = "standard"

[maldrek.projectless]
state_mode = "chat"               # "chat" or "external"
exclude_paths = ["~/scratch"]     # Silence Global Mode in throwaway folders
```

> **Tip — Disk Guard Threshold (`hygiene.min_free_disk_gb`):** The committed shared default stays at **`5.0 GB`** so hosted CI runners (such as GitHub Actions, which often have only ~14–25 GB free) never fail `maldrek doctor`. Because `maldrek init` writes `min_free_disk_gb = 5.0` explicitly into `.maldrek.toml` (Layer 3), set a higher personal floor (e.g., `20–50 GB`) per-repo in gitignored `.maldrek.local.toml` (`min_free_disk_gb = 50.0`, Layer 4)—**or** omit `min_free_disk_gb` from `.maldrek.toml` so CI falls back to `5.0 GB` while your workstation inherits `maldrek user-config init --min-free-disk-gb 50` (Layer 2, which also applies automatically in Global Mode).

> **See [`docs/configuration.md`](https://github.com/mitchell-abbott/maldrek/blob/main/docs/configuration.md)** for all 84 shared keys (86 `ConfigDict` project keys/JSON fields including personal/local-only `specialists.tier_map` and `hygiene.allow_agent_allow_once`; 88 total schema keys including `projectless.*`), all 64 user-level keys, all 53 local allowlisted keys, validation rules, opt-in/opt-out gates (`git.push_policy`, `hygiene.allow_agent_allow_once`, `hygiene.config_anti_tamper`, `hygiene.auto_clean_on_delivery`, `hygiene.receipt_ttl_days`, `hygiene.update_check`, `hygiene.update_check_ttl_hours`, `bar.protected_files_mode`, `workflow.lead_delegation_mode`, `specialists.*` incl. `architect_handoff`, `simplify.*`, `real_cases_only`, `security_audit*`, `performance_audit*`, `verifier_audit_*`, `release_audit_*`, `blocked_new_globs`, `nits_dir`, directory docs), all 38 canonical blueprints & 7 `/swarm` presets, the 19-harness lifecycle hook matrix, and the complete CLI & `doctor` reference (including `maldrek clean`, non-blocking conditional `update_available` advisories, and advisory `state_disk_usage` / `git_worktrees` diagnostics).

## Three Operating Modes

| Mode | Trigger | Repo Files Written | Typical Use Case |
| --- | --- | --- | --- |
| **Project Mode** (`project`) | `.maldrek.toml` exists (always wins, even inside `exclude_paths`) | `.maldrek.toml` + managed harness shims | Your own or team-adopted repositories. |
| **Automatic Global Mode** (`global`) | No `.maldrek.toml` and path not excluded | **Zero** | Company, client, or open-source repos where you cannot commit kit files. |
| **Excluded Mode** (`excluded`) | No `.maldrek.toml` and path matches `projectless.exclude_paths` | **Zero** | Throwaway scratch folders where you want workflow automation silent. |

Set up Global Mode once per machine with zero repo footprint:

```bash
maldrek user-config init --profile standard --timezone local --state-mode chat --exclude-path ~/scratch
```

In Global Mode, agents respect the repository's existing rules first, infer the default branch from git (`origin/HEAD` → `main`/`master`), skip git steps in non-git folders, keep `bar.protected_files` and `bar.exempt_review_files` empty so third-party files are never hidden from sweeps or pre-screens, keep findings/nits in chat (or an external `$XDG_STATE_HOME` / `%LOCALAPPDATA%` directory when `state_mode = "external"`), and run `maldrek check-bar` or `maldrek check-tests --doc-readers-only` across all 27 supported languages without needing `docs/tests.md`. At runtime, `maldrek hooks guard` and `maldrek hooks compact-reminder` act as a **silent pass-through** (`{}`) in non-git directories without `.maldrek.toml` (zero workflow noise or subagent blocking during non-coding sessions), while in git repositories without `.maldrek.toml` safety hard bans (`git push --force`, `--no-verify`, active `sweep-prep --freeze`) and `compact-reminder` stay active (with `git.blocked_staged_globs` enforced natively by `pre-commit` / `check-bar`) and physical `unbound_subagent_spawn` enforcement activates strictly when `require_specialist_skills = true` (falling back to profile defaults: `strict = true`, `standard = false`, `light = false`) in `~/.config/maldrek/config.toml` (`projectless.exclude_paths` remains a complete silent no-op).

## Supported Harnesses

### First-Class Harnesses

| Harness ID | Global Plugin / Skills Path | Optional Global Rules (`--with-global-rules`) | Repo Shim File(s) |
| --- | --- | --- | --- |
| `antigravity` | `~/.gemini/config/plugins/maldrek` | — | `AGENTS.md` (or `GEMINI.md`; `24 KB` cap) |
| `claude` | `~/.claude/skills/<skill>` | `~/.claude/CLAUDE.md` | `CLAUDE.md` |
| `codex` | `~/.agents/skills/<skill>` *(+ `~/.codex/skills/<skill>` if `~/.codex` exists)* | `~/.codex/AGENTS.md` | `AGENTS.md` |
| `copilot` | `~/.copilot/skills/<skill>` | — | `.github/copilot-instructions.md` & `.github/instructions/maldrek.instructions.md` |
| `junie` | `~/.junie/skills/<skill>` | `~/.junie/AGENTS.md` | `AGENTS.md` *(+ `.junie/guidelines.md` if enabled)* |
| `opencode` | `~/.config/opencode/skills/<skill>` *(`$XDG_CONFIG_HOME` / `%APPDATA%\opencode`)* | `~/.config/opencode/AGENTS.md` *(XDG / `%APPDATA%`)* | `AGENTS.md` |
| `pi` | `~/.pi/agent/skills/<skill>` | `~/.pi/agent/AGENTS.md` | `AGENTS.md` |
| `qwen` | `~/.qwen/skills/<skill>` | `~/.qwen/QWEN.md` | `AGENTS.md` |
| `deepseek` | `~/.dsh/skills/<skill>` | `~/.dsh/AGENTS.md` | `AGENTS.md` |
| `goose` | `~/.config/goose/skills/<skill>` *(`$XDG_CONFIG_HOME` / `%APPDATA%\Block\goose\config`)* | `~/.config/goose/AGENTS.md` *(XDG / `%APPDATA%`)* | `AGENTS.md` |
| `hermes` | `~/.hermes/skills/<skill>` *(`$HERMES_HOME`)* | `~/.hermes/SOUL.md` *(`$HERMES_HOME`)* | `AGENTS.md` |
| `cursor` | `~/.cursor/skills/<skill>` | — | `AGENTS.md` |
| `windsurf` | `~/.codeium/windsurf/skills/<skill>` *(+ `~/.windsurf/skills/<skill>` if `~/.windsurf` exists)* | `~/.codeium/windsurf/memories/global_rules.md` | `AGENTS.md` |
| `gemini` | `~/.gemini/skills/<skill>` | `~/.gemini/GEMINI.md` | `GEMINI.md` |
| `cline` | `~/.cline/skills/<skill>` | — | `AGENTS.md` |
| `roo` | `~/.roo/skills/<skill>` | `~/.roo/rules/maldrek.md` | `AGENTS.md` |
| `amp` | `~/.config/amp/skills/<skill>` *(`$XDG_CONFIG_HOME` / `%APPDATA%\amp`)* | `~/.config/amp/AGENTS.md` *(XDG / `%APPDATA%`)* | `AGENTS.md` |
| `kiro` | `~/.kiro/skills/<skill>` | `~/.kiro/steering/maldrek.md` | `AGENTS.md` |
| `factory` | `~/.factory/skills/<skill>` | `~/.factory/AGENTS.md` | `AGENTS.md` |

- **Disambiguating `~/.gemini` & `GEMINI.md` deduplication:** Auto-detection distinguishes `antigravity` (`~/.gemini/config` or `~/.gemini/antigravity`) from `gemini` (`~/.gemini/skills`, `~/.gemini/extensions`, `~/.gemini/settings.json`, or `~/.gemini/GEMINI.md`) so a bare `~/.gemini` directory triggers neither. When `antigravity_file = "GEMINI.md"`, `antigravity` and `gemini` share a single deduplicated `GEMINI.md` under Antigravity's `24,000`-byte cap.

- **t3code** ([t3.codes](https://t3.codes)): Works automatically through its configured underlying provider (`Codex`, `Claude Code`, `OpenCode`, `Pi`, `Antigravity`).
- **Odysseus** ([github.com/odysseus-dev/odysseus](https://github.com/odysseus-dev/odysseus)): All 5 `skills/*/SKILL.md` files use Odysseus's 4 standard headings (`When to use`, `Procedure`, `Pitfalls`, `Verification`) for direct import; copy `rules/AGENTS.md` as the system prompt.

## Common Recipes

- **New repository:** `maldrek init --profile standard --scaffold-docs --update-gitignore`, then ask your agent to run `maldrek-init` and verify with `maldrek doctor`.
- **Existing repository:** Branch first, run `maldrek init --detect [--json]` for purely read-only discovery of git context, existing rule files, `.gitignore`, installed harnesses/specialists, universal 27-language test roots, 9 companion UI/game/mobile/desktop/notebook/bundler/container format families (`detected_companion_formats`), and recommended flags, then run `maldrek init` with the confirmed flags (e.g., `--update-gitignore`; existing rules outside markers stay byte-identical; pass `--antigravity-file GEMINI.md` if you already use `GEMINI.md`) and run `maldrek-init` to backfill `docs/intent.md` with `(Inferred — confirm)` tags.
- **Company / OSS repo (zero repo files):** Run `maldrek user-config init` once; inspect mode with `maldrek config` and scan tests across all 27 supported languages with `maldrek check-bar` or `maldrek check-tests --doc-readers-only`.
- **Co-located tests & universal 27-language + 9-companion-format parity:** For co-located test suites (e.g., `src/**/*.test.ts`, `*_test.go`, inline `#[cfg(test)]` Rust modules, `.zig` files), set `tests.roots = ["."]` (build/vendor/VCS dirs like `node_modules`, `target`, `vendor`, `.zig-cache`, `zig-out`, `_build`, `.dart_tool`, `.gradle`, `.terraform`, `bin`, `obj`, and `dist` are skipped automatically). Every language-aware subsystem (`check-tests` / single-source-of-truth `testparsers.MatchesTestPath`, `init --detect`, `perfspecs`, `prescreens`, `simplify`, `skills`, `sweep-prep`, and `check-bar`) maintains 100% parity across all **27 canonical languages** (**Python, JS/TS/TSX, Go, Rust, Java, Kotlin, C#, Swift, PHP, Zig, C/C++, Dart, Gleam, Elixir, Scala, Ruby, Lua, Perl, Bats, PowerShell, R, VB.NET, SQL, COBOL, Terraform/OpenTofu, OPA/Rego, and Helm**) and all **9 companion format families** via explicit capability registries locked in CI by `TestUniversalLanguageParityContract`. For languages outside the 27-language registry (such as Haskell `*Test.hs`/`*Spec.hs`, Clojure `*_test.clj`/`*_test.cljs`/`*_test.cljc`, F# `*Test.fs`/`*Tests.fs`, Erlang `*_SUITE.erl`/`*_tests.erl`, Julia `runtests.jl`/`*_test.jl`, Groovy/Spock `*Test.groovy`/`*Spec.groovy`, or Solidity/Foundry `*.t.sol`), keep `bar.require_tests_doc_parity = false` (otherwise `check-tests` and `doctor` emit an advisory `unsupported_lang` warning).
- **Multi-developer teams (avoiding doc merge conflicts):** Run `maldrek init --team --update-gitignore --update-gitattributes --scaffold-docs` to switch workflow docs to directory layout (`docs/decisions`, `docs/architecture`, `docs/tests`—where `check-tests` scans all contained `.md` files recursively, skipping `README.md` and symlinks), set `docs.findings = ""` (PR-based review tracking) and `git.delivery_mode = "pull-request"`, and add `<nits_dir>/*.md merge=union` to `.gitattributes` so concurrent nit appends auto-merge cleanly. Teams wanting committed sweep logs without conflicts can add `--docs-findings docs/findings` to keep one `<branch-slug>.md` per active branch and delete/archive it after merge.
- **Staging guard allowlists (`git.blocked_staged_globs`):** Supports gitignore-style `!` negation entries evaluated in order (last match wins, matching both repo-relative path and basename). By default, `"!.env.example"` follows `".env.*"` so `.env.example` templates remain committable while `.env`, `.env.local`, `.env.production`, and other secret variants stay blocked.
- **Categorized nits logging, listing, & maintenance (`maldrek nits`):** Run `maldrek nits add --category <cat> --location <loc> --note "<note>"` to append GFM-escaped, timestamped nits to `<nits_dir>/<category>.md` (auto-creating headers, passing `--no-new-nits` during nit-clearing sweeps, and routing cleanly to `chat` or `external` in Global Mode with zero repo writes), `maldrek nits resolve <id>` to mark entries `Resolved` or `Closed` atomically, `maldrek nits lint [--strict]` to verify table integrity, `maldrek nits list [--status all|open|resolved] [--category <cat>] [--include-archive]` to deterministically inspect active and archived nit counts by category, and `maldrek nits archive [--home <dir>]` to move resolved/closed nits into `<nits_dir>/archive/<category>.md` (`maldrek doctor` emits a non-blocking `nits_hygiene` reminder once resolved/closed nits accumulate; all subcommands honor `excluded` and zero-footprint Global `chat`/`external` modes).
- **Deterministic findings ledger (`maldrek findings`):** Run `maldrek findings list [--status all|open|closed|dropped|followup]` (reporting open/closed/dropped/follow-up counts, `followup_checkin_required` against `hygiene.max_followups_before_checkin`, missing-reason `Dropped` alerts, and `missing_real_case_provenance` alerts when `bar.real_cases_only = true`), `findings record [--real-case "<entity> <YYYY-MM-DD> <source>" | --guard-invariant "<ref>"]` (requiring structured date-and-source provenance for non-exempt active findings when `bar.real_cases_only = true` in Project Mode while exempting safety/security and explicit `docs.intent` guard invariants), `findings drop --id <id> --reason "<reason>"`, `findings complete --summary "<summary>" [--merge-commit <sha>] [--keep-active]` (which clears non-dropped active branch rows `Fixed`/`Closed`/`Open Follow-Up` by default while preserving `Dropped` rows verbatim; pass `--keep-active` to opt out—combining `--clear-active` and `--keep-active` fails closed), and `findings archive [--keep-recent <n> | --delete]` to maintain single-file (`docs/findings.md`), per-branch directory (`docs/findings/<branch-slug>.md`), or zero-footprint Global Mode (`chat`/`external`) sweep logs with configured timestamps, GFM pipe/backtick escaping, atomic writes, and guaranteed preservation of `Dropped` rows. Across Project Mode ledgers (both single-file and per-branch), `findings_hygiene` in `check-bar`, `sweep-prep`, and `doctor` fails closed when active non-dropped findings lack `bar.real_cases_only` provenance (when enabled), and in single-file ledgers it also fails closed if a branch stamped `Completed` retains uncleared non-dropped active rows; `maldrek hooks run pre-push` enforces completed, zero-open, cleared-active findings hygiene under `git.push_policy = "on-delivery"` for non-exempt branches.
- **Test-parity stub generation & atomic splicing (`maldrek check-tests --scaffold [--write]`):** Run `maldrek check-tests --scaffold` (optional `--json`) to emit copy-paste-ready `### <file>` Markdown stubs for missing tests in exact source-file order with zero concrete test figures, or pass `--scaffold --write [--prune-extra] [--dry-run]` in Project Mode to splice missing stubs atomically under sorted headings (and optionally prune deleted-test entries) without altering existing descriptions—then refine each placeholder qualitatively and verify 1:1 parity with `maldrek check-tests`.
- **Pre-sweep gates, external sweep receipts & freeze lockfiles, pre-commit triage, simplification sweeps, baseline chunking, & frozen review bundles (`maldrek sweep-prep`, `maldrek sweep-stamp`, & `maldrek sweep-verify`):** Run `maldrek sweep-prep --out <scratchpad>` (supporting `--base <ref>`, `--freeze` / `--unfreeze` to acquire/release the external zero-footprint freeze lockfile while reviews run, `--prev-sha <sha>` for Round 2+ incremental fix diffs, `--pre-commit` for Round 2+ pre-commit fix-verification triage bundling secret-redacted uncommitted tracked/staged/untracked diffs + `## Prior Findings Regression Checklist` + `triage`-first specialist routing, `--simplify [repeatable --scope <path> | --baseline]` for Tier 2 deterministic lossless simplification & deduplication analysis across 4 detectors with `refactoring` + conditional `triage` 4-tier specialist routing, `--arch-spec <path>` / `--no-arch-spec` to override or suppress automatic `## Architect Spec Contract` attachment, `--baseline [--max-bytes <N>]` for deterministic whole-repo subsystem chunking excluding `bar.exempt_review_files` and `tests.ignore_globs` while flagging git `120000` symlinks plus security and performance surfaces and pairing each chunk with matched specialists, `--allow-protected`, `--allow-dirty`, `--ack-non-convergence`, `--force-security-audit`, `--force-performance-audit`, `--force-verifier-audit`, `--force-release-audit` [note `--force-verifier-audit`/`--force-release-audit` conflict with `--baseline`], `--harness <id>`, repeatable `--grep <pattern>`, `--no-auto-refs`, `--no-skills`, `--no-prescreens`, strictly opt-in `--run-tests` with `--test-cmd` / `[maldrek.tests].command` and `--test-timeout`, `--skip-checks`, and `--json`) as the single-call pre-sweep gate: verifies `disk_space`, `repo_sync`, `tests_parity`, `git_hygiene`, folded `check-bar` `protected_files`, `blocked_new_globs`, `no_test_figures_in_docs` (skipping cleanly with `PASS` when `docs.tests` is absent and `bar.require_tests_doc_parity = false`), `specialist_generated_at`, `repo_specialists_fresh` (fail-closed Gate A–E + `stale_version`/`stale_fingerprint` validation across `<repo_dir>/*/SKILL.md`, ignoring 30-day `stale_ttl`, never bypassed by `--allow-protected`), and `intent_propagation` (same-turn propagation check for `docs.intent` -> `README.md` / `docs.how_it_works`), `working_tree`, `branch_target`, and diff-scoped static pre-screens (`secret_scan`, `python_compat`, advisory `perf_prescreen` covering pure-Go Python scope/call analysis for hot-loop/async-blocking checks plus extension-scoped rules across all 27 languages and 9 companion formats, and advisory `dedup_prescreen` running pure-Go Type-1 exact and Type-2 token-normalized diff-vs-diff and diff-vs-repo duplication detection across separate prod `min_lines = 8` and test `test_min_lines = 15` partitions with `min_tokens = 50`, honoring `[maldrek.simplify].dedup_prescreen` and `--no-prescreens`, `WARN`-only and never escalating `performance_audit_required`); redacts any matched secrets from rendered handoff bundles while embedding `## Static Pre-Screens`; auto-detects `security_audit_required`, `performance_audit_required` (across all 27 languages + 9 companion formats and `perf_prescreen` advisory `WARN` escalation, rendering **Audit Focus Areas** checklists across the **8 Performance Audit Domains** and exposing `performance_domains` in diff & `--baseline` `--json`), `verifier_audit_required` (CLI/UI/E2E surfaces or `bar.verifier_audit_paths`), `release_audit_required` (release/packaging surfaces or `bar.release_audit_paths`), and automatic diff-scoped simplification (`simplify_enabled`, `simplify_required`, `simplify_triggers`, `## Simplification Trigger` + candidates + guardrails, and 4-tier `refactoring` specialist binding when `[maldrek.simplify].auto_sweep = true` and diff candidates are detected, with explicit `--simplify` overriding `auto_sweep = false`) while honoring `[maldrek.bar].{security,performance,verifier,release}_audit_{mode,paths}` (opt-out via `maldrek init --no-{security,performance,verifier,release}-audit`; the 6 audit toggle/mode keys are in the 53-key `.maldrek.local.toml` / Project-Mode user `config.toml` allowlist while `*_audit_paths` stay repo-locked; `secret_scan` stays active even when `bar.security_audit = false`) and `[maldrek.simplify].auto_sweep` (`false` in `light`, `true` in `standard`/`strict`); filters `bar.exempt_review_files` with boundary-safe rename handling; detects exempt-only zero-change exits; computes `diff_sha256` alongside `non_exempt_tree_hash`, renders `## Required Review Passes`, and writes a zero-footprint external pending sweep receipt on clean trees (preserving existing valid stamps for the same hash); bundles `(b)` auto-extracted changed-symbol + explicit `--grep` references and mode-aware specialist routing (`orchestration_mode`, `coordinator_recommendation`, and `tier_map` in bundles and `--json`, non-blocking advisory in `single-agent`, delegation qualifier in `auto`); and writes a self-contained Markdown handoff bundle (with `.git/` guardrail banner and dynamic code-fence escaping) for read-only reviewers in Project or Global Mode. Record each completed pass with `maldrek sweep-stamp --pass <code-review|security-audit|performance-audit|refactoring|verifier|release-manager|triage|fix-verify>` (`--agent-id`, `--loaded-skill`, `--model-tier`, `--effort`, `--findings`, `--severity-tally`, `--pre-commit`, `--json`) and confirm fail-closed receipt completeness, minimum-floor `model_tier`/`effort` compliance, and Hard Ban #2/#3 compliance with `maldrek sweep-verify [--base <ref>] [--head <ref>] [--json]`.
- **Physical Hard Ban enforcement & compaction persistence via Git & cross-harness lifecycle hooks (`maldrek hooks`):** Installed automatically by `maldrek install-global` (user-level hooks for detected hook-capable harnesses, automatically deduplicating Antigravity's `~/.gemini/config/hooks.json` against the bundled plugin `hooks.json`) and `maldrek init` (native Git hooks plus repo-level harness hooks; pass `--no-hooks` to opt out). Manage directly via `maldrek hooks install|uninstall|status|run <pre-commit|pre-push|commit-msg>`, `maldrek hooks persist-task`, `maldrek hooks check-compaction`, and `maldrek hooks harness {install, check, list}` across all **13 native shell-command lifecycle-hook harnesses** (plus **6** explicit `not_applicable` harnesses per `docs/intent.md` 1.29), including bundled `hooks.json` (Antigravity `PreToolUse`, `PreInvocation`, `SessionStart`, `Stop`) and `hooks/hooks.json` (Claude Code). `maldrek hooks guard` is a lean `<10ms` trusted-workspace guardrail using `mvdan.cc/sh/v3/syntax` (`LangBash`, failing closed with `shell_parse_limit` on parse errors before `allow-once`) — it enforces Hard Ban #1, force-push, hook-bypass, `protected_files`, `blocked_new_globs`, `active_freeze`, `unbound_subagent_spawn`, and `compact-reminder` compaction recovery (while `git.blocked_staged_globs` is enforced natively by `pre-commit` / `check-bar` on Git's real index) while keeping Stop hooks stateless (`active_freeze` only) and exempting genuine gitignored local files (never `.maldrek.toml`, `.maldrek.local.toml`, `.git`, `bar.protected_files`, or `bar.blocked_new_globs`). Across context compactions, Maldrek passively persists secret-redacted, TTL-pruned subagent task ledgers (`subagent-*`) and Coordinator-to-subagent `send_message`/`SendMessage` follow-ups (`followup-*`) into worktree-unified external per-repo state (`compaction/`) across all **11** subagent-capable hook harnesses, auto-hydrates Coordinator branch ledgers with live workflow, Architect Spec, sweep-pass, `tier_map`, observed-lane, user-turn (`invocationNum == 0`), and Standing Coordinator Invariants state alongside Lead-allowed `maldrek hooks persist-task`, and re-anchors via bounded `4096 B` inline anchors on all **4** native `PreCompact`/`PreCompress` harnesses (`claude`, `gemini`, `qwen`, `factory`) and Antigravity's idempotent `PreInvocation` detector (`maldrek hooks check-compaction`, disabled only via `MALDREK_DISABLE_COMPACTION_HOOK=1`) with zero repo footprint and zero new TOML config keys. Hostile-repo/OS-sandbox theater (non-Bash dialect emulation, runtime indirection, shell scoping/cwd emulation, adversarial flag smuggling, and cross-repo evasion) is explicitly out of scope (`docs/intent.md` 1.28) and belongs to native Git hooks, sandboxes, CI, and human review.
- **Automated static Bar enforcement & pre-screens (`maldrek check-bar`):** Run `maldrek check-bar` (optional `--base <ref>`, `--allow-protected`, `--no-prescreens`, `--home <dir>`, `--json`) to enforce `bar.protected_files` (committed, staged, and working-tree changes), `bar.blocked_new_globs`, universal 27-language `tests.check_doc_readers`, `bar.no_test_figures_in_docs` (skipping cleanly with `PASS` when `docs.tests` is absent and `bar.require_tests_doc_parity = false`), `specialist_generated_at` (enforcing the `generated_at` body-only hard rule on modified existing repo-stored specialists under `storage = "repo"`), `repo_specialists_fresh` (fail-closed Gate A–E + `stale_version`/`stale_fingerprint` validation across `<repo_dir>/*/SKILL.md` under `storage = "repo"`, ignoring 30-day `stale_ttl` and never bypassed by `--allow-protected`), `intent_propagation` (same-turn propagation check when `docs.intent` changes without companion updates to `README.md` or `docs.how_it_works`), `findings_hygiene` (failing closed when active non-dropped findings lack `bar.real_cases_only` provenance in Project Mode when enabled, or in single-file ledgers whenever a branch stamped `Completed` retains uncleared non-dropped active rows), and diff-scoped static pre-screens (`secret_scan` with mandatory redaction, `python_compat` against `[project].requires-python`, advisory `perf_prescreen`, and advisory `dedup_prescreen` for pure-Go Type-1/Type-2 diff-vs-diff & diff-vs-repo duplication detection across prod `min_lines = 8` / test `test_min_lines = 15` and `min_tokens = 50`, honoring `[maldrek.simplify].dedup_prescreen` and `--no-prescreens`, `WARN`-only and never failing `check-bar`) in Project or Global Mode.
- **Zero-trust GitHub Actions CI scaffolding (`maldrek scaffold-ci` & `init --scaffold-ci`):** Run `maldrek scaffold-ci` (with optional `--with-check-bar`, `--base-branch <name>`, `--pin-version <vX.Y.Z|current>`, `--check` for read-only drift detection also surfaced in `doctor`, `--force`, `--dry-run`, `--json`)—or pass `--scaffold-ci` during `maldrek init`—to generate SHA-pinned, least-privilege, `persist-credentials: false`, expression-injection-free `.github/workflows/maldrek-ci.yml` in Project Mode that downloads and SHA-256-verifies the static `maldrek` Go release binary directly from GitHub Releases without clobbering existing customizations.
- **Specialist skill discovery, 38 SDLC blueprints, `/swarm` presets, 4-tier routing, & model/effort tier maps (`maldrek skills` & `maldrek user-config set-tier`):** Run `maldrek skills list` (optional `--harness`, `--include-managed`, `--json`) to inspect user-installed specialist skills across enabled harnesses, `maldrek skills blueprints [--kind role|stack|sdlc] [--presets] [--json]` to browse all **38** canonical SDLC blueprints (`15` roles + `15` stack + `8` on-demand SDLC) with 5-state live repo status or all **7** `/swarm` playbook presets (`discovery`, `design-to-build`, `launch-readiness`, `compliance-review`, `incident-response`, `arena`, `full-sdlc`), `maldrek skills match <query>` to rank specialists, `maldrek skills match --preset <name> [--domain <slug>...] [--harness <id>...]` to resolve an entire `/swarm` crew in one call, or `maldrek skills match --from-diff [--base <ref>] [--cache-dir <dir>] [--harness <id>...]` to classify non-exempt changed files across all 27 supported languages + 9 companion format families and resolve each domain through 4-tier precedence (`repo` > strong `installed >= min_match_score` > fresh `cache` > tailor on demand) alongside `coordinator` self-recommendation and `tier_map`. Configure personal multi-vendor per-harness model failover lists deterministically via `maldrek user-config set-tier --harness <id> (--tier <t> | --domain <slug>) (--model <m>... | --remove)` (and `user-config init --model-routing` / `--coordinator-model-routing`), pass `--no-verifier-audit` / `--no-release-audit` on `init`, `--force-verifier-audit` / `--force-release-audit` / `--harness` on `sweep-prep`, `--model-tier` / `--effort` on `sweep-stamp` (with fail-closed below-floor checks in `sweep-verify` and `hooks guard` `model_below_floor`), and `--harness` on `hooks compact-reminder`. Author, validate, promote, sync metadata, and maintain tailored specialists directly via `maldrek skills tailor-brief --domain <slug>`, `maldrek skills validate <path>` (5 deterministic structural, minimum-floor, stack-grounding, 20-domain Hard-Blocker sync + `adversarial_mission_framing`, and anti-poisoning gates), `maldrek skills promote <domain|path> --to global|repo`, `maldrek skills sync-metadata` (deterministic metadata-only sync of `maldrek_version`, `stack_manifest_hash`, `rules_hash`, missing tier/effort frontmatter backfill, and safe auto-bumping of valid below-floor tier/effort fields up to `DomainMinFloor` across `<repo_dir>/*/SKILL.md` strictly preserving `generated_at` and Markdown bodies), and `maldrek skills cache [list|prune|clear]`—never copying third-party user skills into repositories.
- **Clean uninstall:** `maldrek uninstall-repo --remove-config` strips managed blocks from a repo (preserving user content and deleting kit-only files; non-`--dry-run` `--remove-config` is governed by `hygiene.config_anti_tamper`: owner-terminal-only before `allow-once` in `strict`, passing `advisory` in `standard`, `off` in `light`); `maldrek install-global --uninstall` removes only `maldrek` global assets without touching user skills.
- **No hand-rolled grammar parsers & future-phase embedded WebAssembly architecture:** Maldrek unconditionally forbids creating, extracting, consolidating, or expanding custom hand-rolled lexers, tokenizers, or grammar parsers for complex grammars (even under "0 new deps" or "deduplicating existing lexers" pretexts; handoff prompts and older audit reports never override Hard Blockers)—building its zero-CGo static binary on vetted pure-Go libraries (`pelletier/go-toml/v2`, `spf13/cobra`/`pflag`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, and `github.com/bmatcuk/doublestar/v4`) alongside Go stdlib. Deeper language, shell, and markup AST capabilities purged during post-`v1.3.0` cleanup may return in a future phase **only** via vetted dependencies—including pure-Go WebAssembly (`wazero` + `embed.FS`) modules compiled from vetted Rust/polyglot parser crates while preserving `CGO_ENABLED=0` and zero external runtime dependencies (see [`docs/intent.md`](docs/intent.md) `1.4` & `1.28`, and [`ROADMAP.md`](ROADMAP.md) for the `v2.2.0+` evaluation of vetted native AST parsers such as `go-tree-sitter` / `CGO_ENABLED` revisit alongside pure-Go WebAssembly `wazero`, subject to explicit owner approval).
- **Architect-First Spec Handoff (`maldrek spec` & `[maldrek.specialists].architect_handoff`):** Profile-aware (`"off"` in `light`, `"auto"` in `standard`/`strict`; overridable in the 53-key `.maldrek.local.toml` / Project-Mode user allowlist) **`Researcher → Architect → Conditional Owner Sign-Off → Coders → Frozen Sweep`** workflow. `architect` (`frontier / high`, floor `flagship / high`) authors a 6-section Goldmark-validated Architect Spec (`<= 64 KiB`, with clean `proposed_paths` filtering and generalized multi-root new-package detection) saved in zero-footprint external per-branch state via `maldrek spec {save,validate,show,clear}` (accepting `--agent-id`, recording `author_agent_id`, and checking observed `architect` spawn provenance in `spawn_log.json` against `skills.ResolveEffectiveDomainFloor` (default `flagship / high`, honoring explicit `.domains.architect` overrides and `specialists.model_floor_enforcement`) whenever `specialists.architect_provenance != "off"` (`"enforce"` blocks, `"advisory"` warns; when `orchestration_mode != "single-agent"`, `model_routing != "inherit"`, and `architect_handoff != "off"`), leaving `git status` clean); coders (`systems-cli` & `ai-ml` recalibrated to `standard / medium`) implement disjoint Work Slices and escalate spec deviations to `v2`; `hooks compact-reminder` re-injects the active spec; `hooks guard` governs `architect_spec_missing` via `specialists.architect_provenance` (`enforce` in `strict` overridable via `allow-once --action architect-spec`, passing advisory in `standard`, skipped in `light`); and `sweep-prep` auto-attaches `## Architect Spec Contract` (`--arch-spec` / `--no-arch-spec`) for drift verification during sweeps.
- **5-Layer Physical Hard-Blocker & Real-Scenario Scope Enforcement (`docs/intent.md` `1.30`) & Companion Enforcement Pillar (`1.33`):** Enforce repository Hard Blockers physically across `1.30`'s 5 layers: (1) shared-only `[maldrek.bar].blocked_new_globs` (ordered `!` negations via `doublestar/v4`, locked out of `.maldrek.local.toml` and user `config.toml`, skipped in Global Mode, fail-closed in `excluded`, governed alongside `bar.protected_files` by `bar.protected_files_mode`: `enforce` in `strict` with branch-scoped approval / `--allow-protected` / `MALDREK_ALLOW_PROTECTED=1`, `advisory` in `standard`, `off` in `light`); (2) `PreToolUse` `blocked_new_globs` checks in `maldrek hooks guard` on file-write tools plus `check-bar`, `sweep-prep`, and native `pre-commit`/`pre-push` Git hooks; (3) deterministic `AGENTS.md` `(Hard Blocker)` heading mirroring via `skills.ExtractHardBlockerHeadings` and Gate D `missing_hard_blocker` across all 20 required specialist domains (all 18 repo-tailored domains plus `specialist-author` and `debugger`), failing closed in `repo_specialists_fresh` (including staged `AGENTS.md` via `check-bar --staged`) and transactional `maldrek skills sync-metadata`; (4) compile-time Go AST architectural ratchet in `internal/cli/security_invariants_contract_test.go` locking allowed `internal/` packages and banning unapproved custom lexers/parsers; and (5) mandatory Pre-Write Gate owner check-in in `maldrek-orchestrate` and `rules/AGENTS.md` before spawning write subagents for new packages or Hard-Blocker territory, paired with the unconditional parser ban. **Companion Enforcement Pillar (`docs/intent.md` `1.33`):** deterministic external branch workflow state machine (`maldrek workflow`), 3-TOML agent-immutability anti-tamper, and compile-time Go AST sovereignty invariants (`AST-09`).

### Pre-Commit & Consumer GitHub Actions CI

Generate hardened, SHA-pinned consumer GitHub Actions workflows automatically in any Project Mode repository with `maldrek scaffold-ci` (or `maldrek init --scaffold-ci` during onboarding):

```bash
# Generate .github/workflows/maldrek-ci.yml (add --with-check-bar as needed)
maldrek scaffold-ci --with-check-bar
```

```yaml
# .pre-commit-config.yaml (hooks use `language: system` and invoke the installed `maldrek` binary on PATH)
repos:
  - repo: https://github.com/mitchell-abbott/maldrek
    rev: v3.0.1
    hooks:
      - id: maldrek-sync-check
      - id: maldrek-check-tests
      - id: maldrek-check-bar
      - id: maldrek-doctor
      - id: maldrek-pre-push-guard      # stages: [pre-push] — enforces sweep receipt, check-bar, parity, workflow_state, and findings hygiene on push
```

```yaml
# .github/workflows/maldrek.yml (minimal manual consumer CI example; prefer `maldrek scaffold-ci` for SHA-pinned, SHA-256-verified zero-trust defaults)
name: Maldrek
on: [push, pull_request]
permissions:
  contents: read
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          persist-credentials: false
      - name: Install maldrek static binary (SHA-256 verified)
        shell: bash
        run: |
          curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh -s -- --install-dir "${RUNNER_TEMP}/maldrek-bin"
          echo "${RUNNER_TEMP}/maldrek-bin" >> "$GITHUB_PATH"
      - run: maldrek sync --check --json
      # Pass --allow-missing-specialists on headless CI runners when using `strict` / `require_specialist_skills = true`
      - run: maldrek doctor --allow-missing-specialists --json
```

*(All 20 CLI subcommands support `--json`, plus built-in Cobra `maldrek completion bash|zsh|fish|powershell`; `maldrek clean` deterministically prunes stale external state, tailored cache entries, and managed/explicit temp artifacts; `sync`, `uninstall-repo`, read-only `check-tests` [while `--scaffold --write` resolves user/local config for Project Mode and `projectless.exclude_paths`], and `scaffold-ci` ignore user and local configs so CI stays strictly isolated. See [`docs/configuration.md`](https://github.com/mitchell-abbott/maldrek/blob/main/docs/configuration.md#13-maldrek-scaffold-ci-repo) for CI workflow scaffolding options.)*

## Security Highlights, Documentation, & License

- **Security boundaries & supply chain:** Single static Go binary (`CGO_ENABLED=0 -trimpath`) across 6 platforms (`darwin/{arm64,amd64}`, `linux/{amd64,arm64}`, `windows/{amd64,arm64}`) with SHA-256 `checksums.txt` verification and GitHub SLSA Build Provenance attestations (`gh attestation verify`); repository containment (`fsutil.EnsureContained` and `os.Root` where applicable), CI-isolated shared config reads, configured `disk_check_path` honoring user/shared config directly, strict 7-asset Antigravity copy allowlist (`plugin.json`, `.claude-plugin/`, `rules/`, `skills/`, `assets/logo.svg`, `hooks.json`, `hooks/hooks.json`) from embedded `KitAssets`, linear-time RE2 `regexp`, unconditional secret redaction, and zero code execution during static `check-tests`. See [SECURITY.md](https://github.com/mitchell-abbott/maldrek/blob/main/SECURITY.md).
- **Documentation:**
  - [docs/configuration.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/configuration.md) — Complete key-by-key config reference, 4-layer precedence, opt-in gates, and full CLI / `doctor` reference.
  - [docs/how-it-works.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/how-it-works.md) — Architecture, plugin invariants, marker engine, static parsers, and CI/release design.
  - [docs/intent.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/intent.md) — Owner-confirmed product decisions.
  - [docs/tests.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/tests.md) · [docs/findings.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/findings.md) · [docs/nits/README.md](https://github.com/mitchell-abbott/maldrek/blob/main/docs/nits/README.md) — Self-dogfooded test parity, sweep log, and categorized nits.
  - [CONTRIBUTING.md](https://github.com/mitchell-abbott/maldrek/blob/main/CONTRIBUTING.md) · [SECURITY.md](https://github.com/mitchell-abbott/maldrek/blob/main/SECURITY.md) · [CHANGELOG.md](https://github.com/mitchell-abbott/maldrek/blob/main/CHANGELOG.md)
- **Acknowledgments:** Thanks to [Odysseus](https://github.com/odysseus-dev/odysseus) for the 4-heading `SKILL.md` convention and [pstack](https://github.com/cursor/plugins/tree/main/pstack) by Lauren Tan (`@poteto`) for inspiring the coordinator playbook and engineering-craft concepts (`how`/`why`, `statechart`, proof-by-run verification, terse communication, and diff-scoped comment hygiene).
- **License:** Released under the [MIT License](https://github.com/mitchell-abbott/maldrek/blob/main/LICENSE).
