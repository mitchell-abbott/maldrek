# Maldrek Roadmap

Maldrek follows a rolling release model:

- **`main`** tracks the latest stable release (`v3.0.2`).
- **`release/next`** queues reviewed changes for the next upcoming release.

Milestones, sequencing, and scope below reflect our current direction and may evolve based on real-world usage and community feedback.

## Recently Shipped — `v3.0.x`

### Maldrek Rebrand & Seamless `v2 -> v3` Upgrade Path

Renamed `StewardKit` (`stewardkit`) to `Maldrek` (`maldrek`) across the CLI binary, Go module, configuration files, environment variables, bundled skills, and managed rule markers, paired with a self-healing upgrade path covering installers, Homebrew rename continuity, user config/state/hooks, and repository migration via `maldrek sync`.

### 38-Domain SDLC Specialists, Model/Effort Tier Routing, & `/swarm` Playbooks

Expanded specialist routing across the full software development lifecycle (including `auditor`, `verifier`, and `release-manager`) with configurable 4-tier model and 4-level effort recommendations, personal and local multi-vendor `tier_map` overrides, tailored `coordinator` guidance, and seven named `/swarm` SDLC presets.

### Architect-First Spec Handoff

External zero-footprint per-branch 6-section Architect Specs (`maldrek spec`) with configurable `architect_handoff` routing and automatic spec-contract drift checking in `sweep-prep`.

### Config-Driven Workflow State Machine & Real-Scenario Guardrail Audit

Deterministic per-branch workflow tracking (`maldrek workflow`) with `light`, `standard`, and `strict` acting purely as preset bundles backed by explicit config keys, expanded personal/local override allowlists, pure-filesystem gitignored local-file exemption, and reduced blocking friction across guardrails and hooks.

### Cross-Harness Compaction Persistence, Post-Task Hygiene (`maldrek clean`), & Non-Blocking Update Detection

External zero-footprint compaction ledgers and Antigravity `PreInvocation` re-anchoring across supported harnesses, symlink-safe post-task and post-delivery cleanup (`maldrek clean`) with advisory `doctor` diagnostics, and cached non-blocking CLI update availability notices.

### Zero-Halt `standard` Defaults & Branch-Scoped `strict` Approvals (`v3.0.2`)

Updated `standard` profile defaults to passing advisories with zero surprise halts (inherited automatically without manual edits), added config-driven tri-state guard modes (`hygiene.config_anti_tamper`, `bar.protected_files_mode`, `workflow.lead_delegation_mode`), and introduced branch-scoped `strict` protected-file approvals pruned by `maldrek clean`.

## Next — Documentation & Onboarding Experience

### README & Documentation Redesign + Astro Starlight Docs Site *(merged to `release/next`)*

Redesigned the front-door `README.md` into a crisp, low-friction guide, decomposed the monolithic configuration and CLI docs into a dedicated Astro Starlight GitHub Pages site (`site/`), slimmed `docs/how-it-works.md` for maintainers, added automated Pages deployment (`.github/workflows/docs.yml`), and updated `tools/check-docs-parity` to validate `site/`.

## Future — Deeper AST Analysis & Language Expansion (`v3.1.0+`)

### Tree-Sitter / AST Parser Evaluation (`CGO_ENABLED` Revisit)

Evaluating vetted native AST parsers (such as `go-tree-sitter`, subject to careful dependency vetting and explicit approval) alongside pure-Go WebAssembly (`wazero`) modules to replace remaining lightweight scanners with true multi-language syntax trees.

### GDScript Promotion (Language #28)

Promoting GDScript to a full first-class canonical language adapter with full registry parity alongside the existing supported languages.

### Structured Markers & Heuristic Modernization

Replacing remaining English-prose heuristics with deterministic structured markers and revisiting previously hand-rolled detectors once AST parser support is evaluated and lands.

---

For user guides, CLI commands, and full configuration reference, visit the [Maldrek Docs Site](https://mitchell-abbott.github.io/maldrek/). For maintainer architecture details, see [docs/how-it-works.md](docs/how-it-works.md). For release history, see [CHANGELOG.md](CHANGELOG.md).
