---
name: maldrek-audit
description: >-
  Executes iterative, lane-sharded blind audits with SHA-256 carry-forward via
  maldrek audit {prep,stamp,status,clear} across built-in rubrics
  (spec-conformance, docs-clarity, security, performance) or a custom rubric
  file until every lane converges with zero findings.
---

# Iterative Blind Audits

## When to use

Use this skill whenever you need a repeatable, blind, lane-sharded audit that converges to **0 kept findings** across one or more focused rubrics—without re-auditing untouched clean lanes on follow-up rounds. Run it for:
- **Architect-spec conformance** (`spec-conformance`) verifying implementation matches the active branch spec.
- **Diff-isolated user-docs clarity** (`docs-clarity`) reviewing changed user-facing docs against plain-English clarity rules without loading source code or code diffs. (Also enforced conditionally inside `maldrek-sweep` via `bar.docs_clarity_audit_mode`, `--force-docs-clarity-audit`, and `sweep-stamp --pass docs-clarity`.)
- **Focused security or performance reviews** (`security`, `performance`) over a branch diff, glob scope, or baseline.
- **Custom rubric audits** (`--rubric <path>`) authored for project-specific standards.

- **Single-agent / fallback:** under `single-agent` or `auto` fallback (no subagents), switch to an isolated blind **Auditor** hat without `require_specialist_skills` pauses and never fabricate delegation.
- **Global Mode (no `.maldrek.toml`):** zero-footprint—store audit state externally under `<stateDir>/audits/` (never create `.maldrek.toml`, `.maldrek/specialists/`, `docs/findings.md`, or `docs/nits/`), infer default branch (`origin/HEAD` -> `main`/`master`; skip git in non-git dirs), and stay silent when `mode = "excluded"`.

Related: `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-init`, `maldrek-simplify`.

## Procedure

Honor all 5 Hard Bans (`rules/AGENTS.md`): when subagents are active (`subagents`, or `auto` with subagents), Lead NEVER edits repo files or runs mutating git/PR commands (delegate to matched specialists). Run every `maldrek` and `git` command standalone (never chain with `&&`, `;`, `||`, multi-line scripts, or `$(...)`).

### 1. Prepare Sharded Lanes

Run:

```bash
maldrek audit prep --rubric <spec-conformance|docs-clarity|security|performance|path> [--base <ref> | --scope <glob>... | --baseline] [--arch-spec <path>] [--context-tokens <N>] [--max-bytes <N>] [--out <scratchpad>]
```

- **Built-in rubrics:** `spec-conformance`, `docs-clarity`, `security`, `performance`, or pass a custom rubric file path via `--rubric <path>`.
- **Diff isolation for `docs-clarity`:** lanes prepared with `docs-clarity` include **only** changed user-facing documentation files and the rubric—never source code, tests, or code diffs—so reviewers read the docs strictly as a reader would.
- **Lane carry-forward:** on re-runs, `maldrek audit prep` compares each lane's SHA-256 content hash against prior stamped receipts under `<stateDir>/audits/`. Untouched clean lanes automatically return `status: "carried_forward"` and do not need to be re-audited.
- **Exhaustive within scope:** every `pending` lane covers its assigned files completely with zero sampling and zero early stopping.

### 2. Dispatch Fresh Blind Auditors

For each `pending` lane (skipping `carried_forward` lanes):

1. When delegating, spawn a **fresh, blind** `auditor` worker (`frontier / high`, floor `flagship / high`, exact primary `tier_map` model from the latest CLI output) with **zero prior-round memory**, strictly read-only (`scratchpad-propose`), and bound via 4-tier specialist precedence (`Loaded skill: <name> (<path>)` or `[tailored]`).
2. Pass only the lane's scratchpad bundle (rubric, owned files, and `--arch-spec` when using `spec-conformance`). Never dump monolithic multi-lane bundles onto a single worker, and never ask read-only auditors to run shell/git/grep commands or inspect `.git/`.
3. Apply the **real-scenario boundary** (Hard Blockers): drop hostile-repo red-hat theater, self-defense bloat, and semantic English NLP heuristics upfront rather than chasing synthetic edge cases.
4. Record the lane's outcome immediately after the auditor finishes:

```bash
maldrek audit stamp --rubric <r> --lane <id> --agent-id <id> --loaded-skill <skill> --model-tier <t> --effort <e> --findings <N> [--severity-tally c/h/m/l] [--summary "<text>"]
```

### 3. Check Status, Triage, & Converge

1. Inspect progress across all lanes:

```bash
maldrek audit status --rubric <r>
```

2. If any lane reports findings:
   - Run **independent triage** (distinct `triage` specialist when delegating and `workflow.independent_triage = true`, or a separate Triage hat under `single-agent`) to verify findings against The Bar (`maldrek-intent-bar`) and drop out-of-bar noise.
   - Fix kept findings by **whole class** (enumerating every sibling site in the touched surface with a `Sibling-Class Coverage Table`). Never patch a single hunk site when sibling sites share the failure class.
   - Re-run `maldrek audit prep` with the same rubric and scope: untouched clean lanes stay `carried_forward`, while modified or previously finding-bearing lanes return `pending` for a fresh blind re-audit.
3. Repeat until `maldrek audit status` reports `converged: true` (**0** pending lanes and **0** finding-bearing lanes).

### 4. Clear State

Once converged (and any code/doc fixes have cleared `maldrek-sweep`), remove the rubric's stored audit ledger:

```bash
maldrek audit clear --rubric <r>
```

`maldrek clean` also prunes stale external audit state automatically.

## Pitfalls

- **Reusing prior-round auditor context:** blind audits lose independence when an auditor reads previous round conclusions or runs inside a warm conversation. Always spawn a fresh worker per `pending` lane.
- **Leaking code into `docs-clarity`:** never attach source files, code diffs, or implementation notes to a `docs-clarity` lane; clarity reviewers must evaluate only changed user-facing docs plus the rubric.
- **Monolithic or sampled lanes:** never merge unrelated lanes into one giant prompt or accept representative sampling. Audit every file in each `pending` lane completely.
- **Patching single sites or chasing out-of-bar theater:** always sweep sibling sites across the touched surface, and immediately stop/drop red-hat theater, self-defense bloat, or English-prose NLP heuristics.
- **Leaving stale state or skipping `maldrek-sweep`:** run `maldrek audit clear` (or `maldrek clean`) after convergence, and never push post-sweep edits without clearing a fresh `maldrek-sweep`.
- **Chaining shell commands or editing locked files:** keep every CLI command standalone, and never edit `bar.protected_files` or hand-patch dependency lockfiles.

## Verification

1. `maldrek audit prep` produced lane-sharded bundles for the chosen rubric (`spec-conformance`, `docs-clarity`, `security`, `performance`, or custom `--rubric <path>`), with `docs-clarity` strictly isolated to changed user-facing docs plus rubric.
2. Every `pending` lane ran with a fresh, blind, read-only `auditor` (`frontier / high`, floor `flagship / high`, exact primary `tier_map` model, `Loaded skill:` cited—or isolated Auditor hat under `single-agent`) and was stamped via `maldrek audit stamp`.
3. Kept findings passed independent triage (when `workflow.independent_triage = true`) and whole-class fixes with a `Sibling-Class Coverage Table`, while untouched clean lanes carried forward automatically on subsequent `maldrek audit prep` runs.
4. `maldrek audit status` reports `converged: true` (`0` pending/findings lanes), `maldrek audit clear` (or `maldrek clean`) cleaned up external audit state, and no code/test edits remain un-swept.
