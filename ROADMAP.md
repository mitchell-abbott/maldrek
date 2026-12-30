# Maldrek Roadmap

Maldrek follows a rolling release model:

- **`main`** tracks the latest stable release (`v2.0.0`).
- **`release/next`** queues reviewed changes for the next upcoming release.

Milestones, sequencing, and scope below reflect our current direction and may evolve based on real-world usage and community feedback.

## Upcoming — `v3.0.0` (Maldrek)

### Maldrek Rebrand & Seamless Upgrade Path *(merged to `release/next`)*

Renamed `StewardKit` (`stewardkit`) to `Maldrek` (`maldrek`) across the CLI binary, Go module, configuration files, environment variables, bundled skills, and managed rule markers, paired with a zero-command self-healing upgrade path covering installers, Homebrew rename continuity, user config/state/hooks, and repository migration via `maldrek sync`.

### 38-Domain SDLC Specialists, Model/Effort Tier Routing, & `/swarm` Playbooks *(merged to `release/next`)*

Expanded specialist routing across the full software development lifecycle (including the on-demand `auditor` role) with configurable 4-tier model and 4-level effort recommendations, personal and local multi-vendor `tier_map` overrides, tailored `coordinator` guidance, seven named `/swarm` SDLC presets, and conditional `verifier` and `release-manager` sweep gates.

### Architect-First Spec Handoff *(merged to `release/next`)*

External zero-footprint per-branch 6-section Architect Specs (`maldrek spec`) with configurable `architect_handoff` routing and automatic spec-contract drift checking in `sweep-prep`—helping teams catch boundary and design flaws before implementation begins.

### Config-Driven Workflow State Machine & Low-Friction Guardrail Audit *(merged to `release/next`)*

Deterministic per-branch workflow tracking (`maldrek workflow`) with `light`, `standard`, and `strict` acting purely as preset bundles backed by explicit config keys, expanded personal/local override allowlists, pure-filesystem gitignored local-file exemption, and reduced blocking friction across guardrails and hooks.

### Cross-Harness Compaction Persistence, Post-Task Hygiene (`maldrek clean`), & Non-Blocking Update Detection *(merged to `release/next`)*

External zero-footprint compaction ledgers and Antigravity `PreInvocation` re-anchoring across all supported harnesses, symlink-safe post-task and post-delivery cleanup (`maldrek clean`) with advisory `doctor` diagnostics, and cached non-blocking CLI update availability notices.

## Next — Documentation & Onboarding Experience

### README & Documentation Redesign + Docs Site

A full rework of the front-door `README.md` and reference documentation into a clearer, progressive-disclosure experience—evaluating a dedicated GitHub Pages documentation site so new users can get started quickly while keeping deep references easy to browse.

## Future — Deeper AST Analysis & Language Expansion (`v3.1.0`+)

### Tree-Sitter / AST Parser Evaluation (`CGO_ENABLED` Revisit)

Evaluating vetted native AST parsers (such as `go-tree-sitter`, subject to careful dependency vetting and explicit approval) to replace remaining lightweight scanners with true multi-language syntax trees.

### GDScript Promotion (Language #28)

Promoting GDScript to a full first-class canonical language adapter with full registry parity alongside the existing supported languages.

### Structured Markers & Heuristic Modernization

Replacing remaining English-prose heuristics with deterministic structured markers and revisiting previously hand-rolled detectors once AST parser support is evaluated and lands.

---

For current configuration options and CLI usage, see [docs/configuration.md](docs/configuration.md). For architecture details, see [docs/how-it-works.md](docs/how-it-works.md). For release history, see [CHANGELOG.md](CHANGELOG.md).
