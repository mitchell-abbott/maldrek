---
title: Specialist Skill Blueprints & Workflow Presets
description: Browse Maldrek's built-in specialist skill blueprints and workflow skill presets—from code review and security to stack roles—tailored to your codebase.
---

Maldrek inspects your repository's stack, dependencies, and rules to generate **repo-tailored specialist skills** grounded in your actual codebase rather than generic prompts (see [Specialist Skills & Multi-Agent Teams](../../guides/specialist-skills-and-teams/)). Run `maldrek skills blueprints` to see where each specialist skill comes from right now: committed in your repo (`REPO`), reused from your home folder (`INSTALLED`), stored in Maldrek's external cache (`CACHE`), flagged for a fix (`INVALID`), or ready to generate from its built-in blueprint (`BLUEPRINT`).

**Reading these tables:**
- **Write Access** — Read-only skills inspect files and report findings or plans without editing your repo; other skills edit docs only or edit repository files directly.
- **Recommended Tier / Effort** — Suggested model tier (`lightweight`, `standard`, `flagship`, `frontier`) and reasoning effort (`low`, `medium`, `high`, `xhigh`). Map tiers to your own preferred models with `tier_map` — see [Model & Effort Routing](../../guides/model-and-effort-routing/).
- **Min** — Minimum tier and effort Maldrek expects for that role so critical tasks aren't downgraded.

---

## Core Workflow Roles

| Domain | What it does | Write Access | Recommended Tier / Effort (Min) |
| --- | --- | --- | --- |
| `coordinator` | Plans work, delegates focused tasks, checks progress, and keeps handoffs coherent. | Lead coordinator · Read-only | `standard` / `medium` (min: `standard` / `medium`) |
| `code-review` | Checks diffs for bugs, edge cases, drifted docs, and the same bug repeated in similar code paths. | Read-only | `flagship` / `high` (min: `standard` / `medium`) |
| `security-audit` | Reviews real-world security risks, access checks, and secret handling. | Read-only | `frontier` / `high` (min: `flagship` / `high`) |
| `performance-audit` | Spots slow paths, blocking I/O, extra allocations, and scaling bottlenecks. | Read-only | `flagship` / `high` (min: `standard` / `medium`) |
| `triage` | Verifies raw review findings against project intent and filters out noise. | Read-only | `flagship` / `high` (min: `standard` / `high`) |
| `refactoring` | Simplifies and deduplicates code without changing behavior. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `verifier` | Runs real commands and smoke checks to verify changes work end to end. | Read-only | `standard` / `high` (min: `standard` / `medium`) |
| `release-manager` | Checks changelogs, packaging, versioning, and release readiness. | Read-only | `standard` / `medium` (min: `standard` / `medium`) |
| `architect` | Designs changes and writes a clear spec before coding starts. | Read-only | `frontier` / `high` (min: `flagship` / `high`) |
| `specialist-author` | Generates and updates repo-tailored specialist skill files. | Edits repo files | `flagship` / `high` (min: `standard` / `high`) |
| `debugger` | Diagnoses root causes of failing tests, crashes, or regressions. | Edits repo files | `flagship` / `high` (min: `standard` / `medium`) |
| `researcher` | Reads the codebase, callers, and dependencies to gather facts upfront. | Read-only | `standard` / `medium` (min: `lightweight` / `low`) |
| `documentation` | Keeps guides, reference pages, changelogs, and README accurate. | Edits docs only | `lightweight` / `medium` (min: `lightweight` / `low`) |
| `git-workflow` | Handles branches, commits, pushes, PRs, and cleanup cleanly. | Edits repo files | `lightweight` / `low` (min: `lightweight` / `low`) |
| `auditor` | Runs broad systems and conformance audits when requested. | Read-only | `frontier` / `high` (min: `flagship` / `high`) |

---

## Engineering & Stack Specialist Skills

| Domain | What it does | Write Access | Recommended Tier / Effort (Min) |
| --- | --- | --- | --- |
| `systems-cli` | Go, Rust, Zig, C/C++, shells, and CLI tools. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `ai-ml` | ML training/inference, notebooks, R, and LLM integrations. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `api-design` | REST, GraphQL, gRPC, and CLI request/response schemas. | Edits repo files | `flagship` / `medium` (min: `lightweight` / `low`) |
| `desktop` | Electron, Tauri, Qt/QML, XAML, and IPC layers. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `data-engineering` | Data pipelines, ETL jobs, streaming, and warehousing. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `accessibility` | WCAG compliance, semantic HTML, keyboard, and screen readers. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `observability` | Logs, metrics, tracing, alerts, and SLOs. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `prompt-engineering` | Agent skills, prompts, and injection resilience. | Edits repo files | `flagship` / `high` (min: `standard` / `medium`) |
| `backend` | Services, concurrency, persistence, and server APIs. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `frontend` | Web UI, frameworks, styling, and browser performance. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `database` | Schemas, migrations, indexing, and SQL queries. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `mobile` | iOS, Android, Kotlin, Swift, and Dart/Flutter apps. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `game-dev` | Game engines, frame loops, shaders, and GDScript. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `devops` | CI/CD, containers, Terraform, Rego, and Helm charts. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |
| `testing` | Unit, contract, integration, and end-to-end tests. | Edits repo files | `standard` / `medium` (min: `lightweight` / `low`) |

---

## On-Demand Specialist Skills

Strictly on-demand via `--domain`, `--preset`, or keyword matching (`maldrek skills match <query>`) — never auto-triggered on routine diffs.

| Domain | What it does | Write Access | Recommended Tier / Effort (Min) |
| --- | --- | --- | --- |
| `product-owner` | Clarifies scope, user outcomes, acceptance criteria, and tradeoffs. | Read-only | `flagship` / `high` (min: `standard` / `medium`) |
| `business-analyst` | Models domain rules, edge cases, and business workflows. | Read-only | `flagship` / `high` (min: `standard` / `medium`) |
| `compliance-privacy` | Reviews privacy, licensing, data handling, and regulatory concerns. | Read-only | `flagship` / `high` (min: `standard` / `high`) |
| `ux-designer` | Plans user flows, layout hierarchy, and interaction clarity. | Read-only | `flagship` / `medium` (min: `standard` / `medium`) |
| `project-manager` | Breaks larger work into milestones, dependencies, and delivery risks. | Read-only | `standard` / `medium` (min: `lightweight` / `low`) |
| `data-analyst` | Designs metrics, queries, experiments, and product analysis. | Read-only | `standard` / `medium` (min: `lightweight` / `low`) |
| `devrel-gtm` | Shapes launch notes, migration guides, and developer-facing messaging. | Edits docs only | `standard` / `medium` (min: `lightweight` / `low`) |
| `support-ops` | Writes runbooks, rollback steps, and troubleshooting guides. | Edits docs only | `standard` / `medium` (min: `lightweight` / `low`) |

---

## Workflow Skill Presets

Pre-built bundles of specialist skills for multi-phase tasks—runs across subagents or sequentially in single-agent mode.

Invoke any preset with `maldrek skills match --preset <name>` (composable with `--domain <stack>`).

| Preset | Scope | Phases & Domains |
| --- | --- | --- |
| `discovery` | Read-only | Explores a new feature or problem before coding begins. Phase 1: `coordinator`, `product-owner`, `business-analyst`, `ux-designer`, `researcher`, `architect`. |
| `design-to-build` | Edits files | Takes an idea from UX and architecture through tested implementation. Phase 1: `coordinator`, `product-owner`, `ux-designer`, `architect` → Phase 2: `accessibility`, `testing`, `verifier`. |
| `launch-readiness` | Edits files | Checks release packaging, compliance, docs, and runbooks before shipping. Phase 1: `coordinator`, `release-manager`, `verifier`, `compliance-privacy` → Phase 2: `devrel-gtm`, `support-ops`, `documentation`, `data-analyst`. |
| `compliance-review` | Read-only | Audits privacy, licensing, security, and business rules without editing files. Phase 1: `coordinator`, `compliance-privacy`, `security-audit`, `business-analyst`, `triage`. |
| `incident-response` | Read-only | Investigates production issues read-only before patching. Phase 1: `coordinator`, `debugger`, `observability`, `support-ops` → Phase 2: `verifier`, `triage`. |
| `arena` | Edits files · auto-adds matching stack specialist skills | Opt-in comparison of competing implementations on separate working copies (`coordinator`, `architect`, then `verifier`, `triage`); keeps only the winning approach. |
| `audit` | Read-only | Runs repeatable multi-lane audits in fresh sessions (without prior chat context) with independent triage (`coordinator`, `auditor`, `triage`). Pair with `maldrek audit` to carry unchanged clean lanes forward across rounds. |
| `full-sdlc` | Edits files · auto-adds matching stack specialist skills | End-to-end software development lifecycle workflow: Discovery → Architecture & Governance → Build → Pre-Merge Review → Launch & Ops. |

Presets that edit files automatically include `git-workflow` when delegating to subagents. In single-agent mode, Maldrek runs each phase one at a time in the same session.
