<p align="center">
  <img src="assets/logo.svg" width="128" height="128" alt="Maldrek logo" />
</p>

# Maldrek

**One calm, repeatable engineering workflow for every AI coding agent.** Keep branch-first discipline, intent-driven quality checks, and clean review sweeps across all your tools—powered by a single static binary with zero runtime dependencies.

<p align="center">
  <a href="https://mitchell-abbott.github.io/maldrek/"><strong>Read the Docs →</strong></a> ·
  <a href="#10-second-quickstart">Quickstart</a> ·
  <a href="#copy-paste-ai-prompts">AI Prompts</a> ·
  <a href="#workflow-at-a-glance">Profiles</a> ·
  <a href="https://mitchell-abbott.github.io/maldrek/reference/cli/">CLI &amp; Config Reference</a> ·
  <a href="ROADMAP.md">Roadmap</a>
</p>

---

## Why Maldrek

Mixing AI coding tools on the same repo usually means duplicated rules, bloated git history, and inconsistent reviews. Maldrek fixes that without getting in your way:

- **Global skills, thin repo shims.** Install workflow skills once on your machine. Repos stay clean with a tiny managed block that preserves your own rules verbatim—or use Global Mode with zero committed files.
- **Zero-dependency single binary.** One static Go executable handles setup, diff bundling, review receipts, test checks, and hooks—fast, reproducible, and free of runtime setup.
- **Plain-English quality bar.** Separate real bugs, safety gaps, and drifted docs from style nits so reviews stay focused and nitpicks never block merges.
- **Works across 19 harnesses.** Share one workflow across desktop IDEs, terminal agents, and multi-agent setups without rewriting prompts per tool.
- **Flexible by default.** Start gently with `standard` (passing advisories, zero surprise halts), stay lightweight with `light`, or opt into `strict` enforcement when a repo demands it.

## 10-Second Quickstart

**Prerequisite:** `git`. Nothing else required.

```bash
# macOS & Linux (arm64 / amd64, SHA-256 verified)
curl -fsSL https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.sh | sh
```

```powershell
# Windows (x64 / ARM64, SHA-256 verified)
irm https://raw.githubusercontent.com/mitchell-abbott/maldrek/main/install.ps1 | iex
```

Or install with Homebrew or Go:

```bash
brew install mitchell-abbott/tap/maldrek
```

```bash
go install github.com/mitchell-abbott/maldrek/v3/cmd/maldrek@latest
```

Then register global skills once per machine and onboard a repository:

```bash
maldrek install-global
```

```bash
maldrek init --update-gitignore
```

```bash
maldrek doctor
```

For `mise`, `npx skills add`, Claude Code Marketplace, and shell completions, see the [Installation guide](https://mitchell-abbott.github.io/maldrek/getting-started/quickstart/).

## Copy-Paste AI Prompts

Drop any of these straight into your AI coding agent. For Baseline Sweeps and detailed `v2 -> v3` migration steps, see the [AI Prompts guide](https://mitchell-abbott.github.io/maldrek/getting-started/ai-prompts/).

### Global Machine Setup

```text
Install `maldrek` globally on this machine and configure my AI coding harnesses:

1. Detect my OS/architecture and install the static `maldrek` binary (macOS/Linux: `install.sh`, Windows: `install.ps1`, Homebrew: `mitchell-abbott/tap/maldrek`, or `go install github.com/mitchell-abbott/maldrek/v3/cmd/maldrek@latest`).
2. Verify `maldrek --version`.
3. Run `maldrek install-global` to register the plugin, standing rules, all 5 workflow skills, and user-level hooks for detected harnesses.
4. Ask whether I want Global Mode defaults initialized via `maldrek user-config init` (profile, timezone, `state_mode`, `exclude_paths`, and disk floor).
5. Run `maldrek doctor` and summarize detected harnesses and health status.
```

### Onboard a Repository

```text
Onboard this repository onto `maldrek` using the `maldrek-init` skill (on a feature branch for existing repos):

1. Confirm `maldrek --version` is installed and read `maldrek-init`.
2. Run `maldrek init --detect --json` to inspect git state, existing rules, tests, `.gitignore`, and harnesses, then ask me concisely which profile (`light`, `standard`, or `strict`) and doc layout to use if unclear.
3. Run `maldrek init --update-gitignore` (adding `--scaffold-docs` for new repos or `--team --update-gitattributes` for multi-developer teams), preserving existing rules outside the managed block.
4. Populate `docs/intent.md` (tagging inferred items `(Inferred — confirm)`), `docs/how-it-works.md`, and `docs/tests.md` (if test parity is enabled) from real code.
5. Verify with `maldrek config`, `maldrek sync --check`, and `maldrek doctor`, then ask if I want an optional Baseline Sweep on a separate branch.
```

### Upgrade Maldrek

```text
Upgrade my `maldrek` (or legacy `stewardkit`) installation and sync this repository safely on a feature branch:

1. Detect existing `maldrek` / `stewardkit` install channels and upgrade the static binary to the latest release. Verify `maldrek --version`.
2. Run `maldrek install-global` to refresh global skills, rules, and hooks (self-healing legacy user assets automatically).
3. On a feature branch, run `maldrek sync --backfill-harnesses --backfill-config` to migrate config, hooks, CI, pre-commit, and managed rule blocks cleanly.
4. Review any flagged legacy doc/nit/rule references substantively—do not blindly find-and-replace historical notes.
5. Verify `maldrek sync --check`, `maldrek doctor`, and `maldrek check-bar`, then run `maldrek-sweep` before delivering.
```

## Workflow at a Glance

### Five Bundled Skills

| Skill | Purpose |
| --- | --- |
| `maldrek-init` | Onboard a new or existing repository and populate starter intent and architecture docs. |
| `maldrek-orchestrate` | Plan branch-first work, bind matched specialists, check cross-file coherence, and enforce hygiene. |
| `maldrek-sweep` | Run frozen diff-scoped review sweeps, triage, class fixes, fresh re-reviews, delivery, and cleanup. |
| `maldrek-intent-bar` | Apply the 7-item Quality Bar, keep out-of-bar nits separate, and protect owner intent. |
| `maldrek-simplify` | Run lossless deduplication and code simplification sweeps with strict behavior preservation. |

### Four-Step Branch Lifecycle

1. **Branch & plan** — Start a feature branch off the default branch and confirm scope before editing.
2. **Implement & test** — Make focused changes with tests covering the whole behavior class.
3. **Frozen sweep** — Checkpoint locally, run a diff-scoped read-only review plus independent triage, fix kept findings by class, and re-review until clean.
4. **Deliver & clean** — Verify checks pass, open/merge the PR (or merge locally in `direct-merge` mode), and let Maldrek prune temporary sweep state.

### Profiles

| Profile | Best For | Key Behavior |
| --- | --- | --- |
| `light` | Fast solo experiments | Direct merges, single-pass review, minimal starter docs, no findings/nits ceremony. |
| `standard` *(default)* | Everyday team & solo repos | Pull requests, frozen review sweep, categorized nits, passing advisories with zero surprise halts. |
| `strict` | High-rigor & regulated repos | Required specialist delegation, branch-scoped protected-file approvals, enforced workflow gates, and 1:1 test-doc parity. |

### Operating Modes

| Mode | Trigger | Files Added to Repo |
| --- | --- | --- |
| `project` | `.maldrek.toml` exists | `.maldrek.toml` + thin managed rule shims |
| `global` | No `.maldrek.toml`, path not excluded | **None** (zero repo footprint) |
| `excluded` | Matches `projectless.exclude_paths` | **None** (automation stays silent) |

See the full [Configuration Reference](https://mitchell-abbott.github.io/maldrek/reference/configuration/) and [Profiles & Modes](https://mitchell-abbott.github.io/maldrek/getting-started/modes-and-profiles/) pages for every knob and override layer.

## Supported Harnesses (19)

| Harness ID | Name | Harness ID | Name |
| --- | --- | --- | --- |
| `antigravity` | Antigravity | `hermes` | Hermes Agent |
| `claude` | Claude Code | `cursor` | Cursor |
| `codex` | OpenAI Codex | `windsurf` | Windsurf |
| `copilot` | GitHub Copilot | `gemini` | Gemini CLI |
| `junie` | JetBrains Junie | `cline` | Cline |
| `opencode` | OpenCode | `roo` | Roo Code |
| `pi` | Pi Coding Agent | `amp` | Amp |
| `qwen` | Qwen Code | `kiro` | Kiro |
| `deepseek` | DeepSeek Harness | `factory` | Factory Droid |
| `goose` | Goose | | |

**Also works with:** **t3code** (automatically via its underlying provider) and **Odysseus** (all 5 bundled skills follow its 4-heading format). For global paths, repo shim files, and lifecycle hook support, see the [Harnesses Matrix](https://mitchell-abbott.github.io/maldrek/reference/harnesses/).

## Pre-Commit & CI

Generate a hardened, SHA-pinned GitHub Actions workflow in one command:

```bash
maldrek scaffold-ci --with-check-bar
```

Or enable the bundled `language: system` hooks in `.pre-commit-config.yaml`:

```yaml
repos:
  - repo: https://github.com/mitchell-abbott/maldrek
    rev: v3.0.2
    hooks:
      - id: maldrek-sync-check
      - id: maldrek-check-tests
      - id: maldrek-check-bar
      - id: maldrek-doctor
      - id: maldrek-pre-push-guard
```

## Documentation

- **[Maldrek Docs Site](https://mitchell-abbott.github.io/maldrek/)** — Guides, AI prompts, workflows, 19-harness matrix, 38 specialist blueprints, CLI reference, and full configuration reference.
- [docs/how-it-works.md](docs/how-it-works.md) — Maintainer architecture guide (Go packages, marker engine, hooks, and release pipeline).
- [docs/intent.md](docs/intent.md) — Owner-confirmed product decisions.
- [ROADMAP.md](ROADMAP.md) · [CHANGELOG.md](CHANGELOG.md) · [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md)

## Security, Acknowledgments, & License

Releases publish static binaries for macOS, Linux, and Windows (`amd64` / `arm64`) with SHA-256 checksums and GitHub SLSA Build Provenance attestations. See [SECURITY.md](SECURITY.md) to report vulnerabilities.

Thanks to [Odysseus](https://github.com/odysseus-dev/odysseus) for the 4-heading `SKILL.md` convention and [pstack](https://github.com/cursor/plugins/tree/main/pstack) by Lauren Tan (`@poteto`) for inspiring the coordinator playbook and engineering-craft concepts.

Released under the [MIT License](LICENSE).
