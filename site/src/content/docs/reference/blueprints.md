---
title: Specialist Blueprints & Presets
description: All 38 canonical specialist domains (15 workflow roles, 15 stack & craft, 8 on-demand SDLC) plus the 7 /swarm playbook presets.
---

Maldrek ships **38 canonical specialist blueprints** (`internal/skills/blueprints.go`, `blueprints_extended.go`) and **7 `/swarm` playbook presets** (`internal/skills/presets.go`). Run `maldrek skills blueprints` to inspect live 5-state resolution status (`repo`, `installed`, `cache`, `invalid`, `blueprint_only`) in your repository.

Model tiers are resolved to concrete models via your personal `specialists.tier_map` (see [Configuration](../configuration/)).

---

## Workflow Roles (15)

| Domain | Role | Write Authority | Recommended Tier / Effort | Floor Tier / Effort |
| --- | --- | --- | --- | --- |
| `coordinator` | `lead` | `scratchpad-propose` | `standard` / `medium` | `standard` / `medium` |
| `code-review` | `delegate` | `scratchpad-propose` | `flagship` / `high` | `standard` / `medium` |
| `security-audit` | `delegate` | `scratchpad-propose` | `frontier` / `high` | `flagship` / `high` |
| `performance-audit` | `delegate` | `scratchpad-propose` | `flagship` / `high` | `standard` / `medium` |
| `triage` | `delegate` | `scratchpad-propose` | `flagship` / `high` | `standard` / `high` |
| `refactoring` | `delegate` | `repo` | `standard` / `medium` | `lightweight` / `low` |
| `verifier` | `delegate` | `scratchpad-propose` | `standard` / `high` | `standard` / `medium` |
| `release-manager` | `delegate` | `scratchpad-propose` | `standard` / `medium` | `standard` / `medium` |
| `architect` | `delegate` | `scratchpad-propose` | `frontier` / `high` | `flagship` / `high` |
| `specialist-author` | `delegate` | `repo` | `flagship` / `high` | `standard` / `high` |
| `debugger` | `delegate` | `repo` | `flagship` / `high` | `standard` / `medium` |
| `researcher` | `delegate` | `scratchpad-propose` | `standard` / `medium` | `lightweight` / `low` |
| `documentation` | `delegate` | `docs-only` | `lightweight` / `medium` | `lightweight` / `low` |
| `git-workflow` | `delegate` | `repo` | `lightweight` / `low` | `lightweight` / `low` |
| `auditor` | `delegate` | `scratchpad-propose` | `frontier` / `high` | `flagship` / `high` |

---

## Stack & Craft Domains (15)

| Domain | Write Authority | Recommended Tier / Effort | Floor Tier / Effort | Focus |
| --- | --- | --- | --- | --- |
| `systems-cli` | `repo` | `standard` / `medium` | `lightweight` / `low` | Go, Rust, Zig, C/C++, shells, CLIs |
| `ai-ml` | `repo` | `standard` / `medium` | `lightweight` / `low` | ML training/inference, notebooks, R, LLM calls |
| `api-design` | `repo` | `flagship` / `medium` | `lightweight` / `low` | REST/GraphQL/gRPC/CLI wire schemas |
| `desktop` | `repo` | `standard` / `medium` | `lightweight` / `low` | Electron, Tauri, Qt/QML, XAML, IPC |
| `data-engineering` | `repo` | `standard` / `medium` | `lightweight` / `low` | Pipelines, ETL, streaming, warehousing |
| `accessibility` | `repo` | `standard` / `medium` | `lightweight` / `low` | WCAG, semantics, keyboard & screen readers |
| `observability` | `repo` | `standard` / `medium` | `lightweight` / `low` | Logs, metrics, traces, alerts, SLOs |
| `prompt-engineering` | `repo` | `flagship` / `high` | `standard` / `medium` | Agent skills, prompts, injection resilience |
| `backend` | `repo` | `standard` / `medium` | `lightweight` / `low` | Services, concurrency, persistence, APIs |
| `frontend` | `repo` | `standard` / `medium` | `lightweight` / `low` | Web UI, frameworks, styling, Core Web Vitals |
| `database` | `repo` | `standard` / `medium` | `lightweight` / `low` | Schemas, migrations, indexing, SQL |
| `mobile` | `repo` | `standard` / `medium` | `lightweight` / `low` | iOS, Android, Kotlin, Swift, Dart/Flutter |
| `game-dev` | `repo` | `standard` / `medium` | `lightweight` / `low` | Engines, frame loops, shaders, GDScript |
| `devops` | `repo` | `standard` / `medium` | `lightweight` / `low` | CI/CD, containers, Terraform, Rego, Helm |
| `testing` | `repo` | `standard` / `medium` | `lightweight` / `low` | Deterministic unit/contract/E2E tests |

---

## On-Demand SDLC Domains (8)

Strictly on-demand via `--domain`, `--preset`, or query routing — never auto-triggered on routine diffs.

| Domain | Write Authority | Recommended Tier / Effort | Floor Tier / Effort |
| --- | --- | --- | --- |
| `product-owner` | `scratchpad-propose` | `flagship` / `high` | `standard` / `medium` |
| `business-analyst` | `scratchpad-propose` | `flagship` / `high` | `standard` / `medium` |
| `compliance-privacy` | `scratchpad-propose` | `flagship` / `high` | `standard` / `high` |
| `ux-designer` | `scratchpad-propose` | `flagship` / `medium` | `standard` / `medium` |
| `project-manager` | `scratchpad-propose` | `standard` / `medium` | `lightweight` / `low` |
| `data-analyst` | `scratchpad-propose` | `standard` / `medium` | `lightweight` / `low` |
| `devrel-gtm` | `docs-only` | `standard` / `medium` | `lightweight` / `low` |
| `support-ops` | `docs-only` | `standard` / `medium` | `lightweight` / `low` |

---

## `/swarm` Playbook Presets (7)

Invoke any preset with `maldrek skills match --preset <name>` (composable with `--domain <stack>`).

| Preset | Mutating | Detects Repo Stacks | Phases & Core Domains |
| --- | --- | --- | --- |
| `discovery` | No | No | Phase 1: `coordinator`, `product-owner`, `business-analyst`, `ux-designer`, `researcher`, `architect` |
| `design-to-build` | Yes | No | Phase 1: `coordinator`, `product-owner`, `ux-designer`, `architect` → Phase 2: `accessibility`, `testing`, `verifier` |
| `launch-readiness` | Yes | No | Phase 1: `coordinator`, `release-manager`, `verifier`, `compliance-privacy` → Phase 2: `devrel-gtm`, `support-ops`, `documentation`, `data-analyst` |
| `compliance-review` | No | No | Phase 1: `coordinator`, `compliance-privacy`, `security-audit`, `business-analyst`, `triage` |
| `incident-response` | No | No | Phase 1: `coordinator`, `debugger`, `observability`, `support-ops` → Phase 2: `verifier`, `triage` |
| `arena` | Yes | Yes | Opt-in bakeoff: Phase 1 (`coordinator`, `architect`) → Phase 2 (`verifier`, `triage`); lands only winner |
| `full-sdlc` | Yes | Yes | 5-phase crew: Discovery → Architecture & Governance → Build → Frozen Sweep → Launch & Ops |

Mutating presets automatically append `git-workflow` when delegating (`orchestration_mode != "single-agent"`). Under `single-agent`, phases run sequentially without fabricating parallel delegation.
