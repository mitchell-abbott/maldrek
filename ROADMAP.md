# Maldrek Roadmap

Maldrek follows a rolling release model:

- **`main`** tracks the latest stable release (`v3.0.2`).
- **`release/next`** queues reviewed changes for the next upcoming release.

Milestones, sequencing, and scope below reflect our current direction and may evolve based on real-world usage and community feedback.

## Recently Shipped — `v3.0.x`

### Maldrek Rebrand & Seamless `v2 -> v3` Upgrade Path

Renamed `StewardKit` (`stewardkit`) to `Maldrek` (`maldrek`) across the CLI binary, Go module, configuration files, environment variables, bundled skills, and managed rule markers, paired with a self-healing upgrade path covering installers, Homebrew rename continuity, user config/state/hooks, and repository migration via `maldrek sync`.

### Role & Stack Specialist Skills, Model Routing, & Workflow Skill Presets

Expanded specialist skill routing across the full software development lifecycle (including `auditor`, `verifier`, and `release-manager`) with configurable model tier and effort recommendations, personal model mappings (`tier_map`) across providers, tailored lead-agent (`coordinator`) guidance, and named workflow skill presets.

### Design Specs Before Coding

External per-branch design specs (`maldrek spec`) stored outside your working tree, with configurable opt-in/auto triggers (`architect_handoff`) and automatic spec-drift checks during review preparation (`sweep-prep`).

### Config-Driven Workflow State Machine & Real-Scenario Guardrail Audit

Config-driven per-branch workflow tracking (`maldrek workflow`) with `light`, `standard`, and `strict` acting purely as preset bundles backed by explicit config keys, expanded personal/local override allowlists, automatic exemption for gitignored local notes and scratch files, and reduced blocking friction across guardrails and hooks.

### Long-Chat Session Recovery, Post-Task Cleanup (`maldrek clean`), & Non-Blocking Update Notices

Saved session notes stored outside your repo survive when long chats compress earlier messages (**compaction**) across supported AI coding tools (**harnesses**), including automatic reminder injection before responses. Also adds symlink-safe post-task and post-merge cleanup (`maldrek clean`) with advisory `doctor` diagnostics, and cached non-blocking CLI update availability notices.

### Zero-Halt `standard` Defaults & Branch-Scoped `strict` Approvals (`v3.0.2`)

Updated `standard` profile defaults to non-blocking warnings with zero surprise halts (inherited automatically without manual edits), added configurable guard modes (`off`, `advisory`, or `enforce`) for config protection, protected files, and delegating edits to specialist subagents instead of the lead agent, and introduced branch-scoped `strict` protected-file approvals pruned by `maldrek clean`.

## Next — Planned for `v3.1.0`

### README & Documentation Redesign + Astro Starlight Docs Site *(queued on `release/next`)*

Redesigned the front-door `README.md` into a crisp, low-friction guide and moved configuration, CLI, and workflow guides onto a dedicated docs site at [`maldrek.dev`](https://maldrek.dev/) featuring an interactive Config Builder and automated deployment.

### TypeScript & JavaScript Harness Hook Plugins & Modernization *(queued on `release/next`)*

Added zero-dependency TypeScript hook plugin adapters for **OpenCode**, **Pi**, and **Amp** (calling the `maldrek` CLI directly for tool guards and session recovery after long chats compress earlier messages), installed and verified via `maldrek hooks harness`; migrated **Devin Desktop** to canonical ID `devin` (`.devin/hooks.v1.json` and `~/.config/devin/`, keeping legacy `.windsurf/` detection and automatic `windsurf -> devin` migration); standardized **Antigravity** on `AGENTS.md` (retiring `antigravity_file`); and removed archived **Roo Code** and legacy **Gemini CLI** with automatic config cleanup on upgrade. DeepSeek remains explicitly unsupported for native hooks (`cordis.patch.yml` / external plugin model).

### Config Cleanup, Versioned TOML JSON Schemas, & Editor Autocomplete *(queued on `release/next`)*

Removed 6 redundant config keys with silent tolerant loading and automatic-on-upgrade migration, defaulted `merge_strategy` to `squash`, and published major-versioned Draft 2020-12 JSON Schemas hosted on `maldrek.dev` (`.maldrek.toml`, `.maldrek.local.toml`, and user `config.toml`) for live IDE autocomplete and validation (Taplo / Even Better TOML), added automatically on `maldrek init` and backfilled into existing personal/local configs on upgrade and `.maldrek.toml` during plain `maldrek sync`.

### First-Class Iterative Blind Audits *(planned)*

Making multi-lane blind auditing a built-in CLI workflow and bundled skill: automatically splitting code, specs, or documentation into disjoint, small-context lanes inspected by fresh zero-memory auditors (with built-in rubrics for spec conformance, first-time-user docs clarity, security, and performance), carrying forward clean untouched files across passes, and iterating until every lane reaches zero findings.

## Future — Deeper AST Analysis & Language Expansion (`v3.2.0+`)

### Tree-Sitter / AST Parser Evaluation (Preserving Zero-Dependency Builds)

Evaluating vetted native AST parsers (such as `go-tree-sitter`) alongside pure-Go WebAssembly (`wazero`) modules to replace remaining lightweight scanners with true multi-language syntax trees while keeping builds portable.

### Full GDScript Language Support

Promoting GDScript to full language support with parity alongside the existing supported languages.

### Structured Markers & Smarter Static Checks

Replacing fragile text-based checks with explicit machine-readable markers and upgrading lightweight static checks once true multi-language AST parser support lands.

---

For user guides, CLI commands, and full configuration reference, visit the [Maldrek Docs Site](https://maldrek.dev/). For release history, see [CHANGELOG.md](CHANGELOG.md).
