---
title: AI Coding Tools (Harnesses)
description: Supported AI coding tools—Claude Code, Cursor, Codex, GitHub Copilot, and more—with AGENTS.md paths, native hooks, and compaction recovery.
---

Maldrek's CLI and config refer to each AI coding tool as a **harness**. Run `maldrek hooks harness list` (or `--json`) to inspect live hook support on your machine.

**How to read this table:**
- **Native hooks** — Lifecycle hook files Maldrek can install automatically so your rules run before edits, commands, or pushes.
- **Startup context** — Events (`SessionStart` / `sessionStart` / `on_session_start`) that automatically load active branch reminders when a session starts.
- **Compaction recovery** — How Maldrek preserves your branch goal and task summary when a long chat gets shortened (see [Hooks & Session Recovery](../../guides/hooks-and-session-recovery/)):
  - *Auto-saves before chat compacts* — Saves and re-injects your task summary automatically before the chat compacts.
  - *Auto-recovers before next tool call* — Checks before tool calls whether compaction happened and restores your saved summary.
  - *Saves delegated subagent tasks only* — Keeps delegated subagent tasks saved outside your repo across compaction.
  - *Re-reads state via rule file only* — Relies on standing instructions in your repo rule file to re-read saved state.
  - *None (CLI on demand)* — Run `maldrek hooks compact-reminder` manually anytime you want the reminder printed.

## Supported AI Coding Tools

| Harness | Paths (Global / Repo) | Native Hooks & Startup Context | Compaction Recovery |
| --- | --- | --- | --- |
| [**Antigravity**](https://antigravity.google) (`antigravity`) | Global: `~/.gemini/config/plugins/maldrek` (skills: `~/.gemini/config/skills`) · Repo: `AGENTS.md` (or `GEMINI.md` via `antigravity_file`) | Native hooks (`.agents/hooks.json`, `~/.gemini/config/hooks.json`) · `SessionStart` | Auto-recovers before next tool call |
| [**Claude Code**](https://code.claude.com) (`claude`) | Global: `~/.claude/skills` · Repo: `CLAUDE.md` | Native hooks (`.claude/settings.json`) · `SessionStart` | Auto-saves before chat compacts |
| [**OpenAI Codex**](https://openai.com/codex/) (`codex`) | Global: `~/.agents/skills` (alt: `~/.codex/skills`) · Repo: `AGENTS.md` | Native hooks (`.codex/hooks.json`) · `SessionStart` | Saves delegated subagent tasks only |
| [**GitHub Copilot**](https://github.com/features/copilot) (`copilot`) | Global: `~/.copilot/skills` · Repo: `.github/copilot-instructions.md`, `.github/instructions/maldrek.instructions.md` | Native hooks (`.github/hooks/maldrek.json`, repo-only) · `sessionStart` | Saves delegated subagent tasks only |
| [**JetBrains Junie**](https://www.jetbrains.com/junie/) (`junie`) | Global: `~/.junie/skills` · Repo: `AGENTS.md` (+ optional `.junie/guidelines.md`) | Native hooks (`.junie/config.json`) | Saves delegated subagent tasks only |
| [**OpenCode**](https://opencode.ai) (`opencode`) | Global: `~/.config/opencode/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%`) · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Pi Coding Agent**](https://pi.dev) (`pi`) | Global: `~/.pi/agent/skills` · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Qwen Code**](https://qwenlm.github.io/qwen-code-docs/) (`qwen`) | Global: `~/.qwen/skills` · Repo: `AGENTS.md` | Native hooks (`.qwen/settings.json`) · `SessionStart` | Auto-saves before chat compacts |
| [**DeepSeek Harness**](https://deepseek.com/en/harness/) (`deepseek`) | Global: `~/.dsh/skills` · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Goose**](https://goose-docs.ai) (`goose`) | Global: `~/.config/goose/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%\Block\goose\config`) · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Hermes Agent**](https://hermes-agent.nousresearch.com/) (`hermes`) | Global: `~/.hermes/skills` (`$HERMES_HOME`) · Repo: `AGENTS.md` | Native hooks (`.hermes/config.yaml`) · `on_session_start` | Saves delegated subagent tasks only |
| [**Cursor**](https://cursor.com) (`cursor`) | Global: `~/.cursor/skills` · Repo: `AGENTS.md` (extra: `.cursor/rules/maldrek.mdc`) | Native hooks (`.cursor/hooks.json`) | Re-reads state via rule file only |
| [**Devin Desktop**](https://devin.ai) (formerly Windsurf · `windsurf`) | Global: `~/.codeium/windsurf/skills` (alt: `~/.windsurf/skills`) · Repo: `AGENTS.md` | Native hooks (`.windsurf/hooks.json`, `~/.codeium/windsurf/hooks.json`) | Re-reads state via rule file only |
| [**Gemini CLI**](https://geminicli.com) (`gemini` · legacy) | Global: `~/.gemini/skills` · Repo: `GEMINI.md` | Native hooks (`.gemini/settings.json`) · `SessionStart` | Auto-saves before chat compacts |
| [**Cline**](https://cline.bot) (`cline`) | Global: `~/.cline/skills` · Repo: `AGENTS.md` | Native hooks (`.clinerules/hooks`, `Documents/Cline/Hooks`) | Saves delegated subagent tasks only |
| [**Roo Code**](https://github.com/RooCodeInc/Roo-Code) (`roo` · archived) | Global: `~/.roo/skills` · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Amp**](https://ampcode.com) (`amp`) | Global: `~/.config/amp/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%`) · Repo: `AGENTS.md` | None (CLI on demand) | None (CLI on demand) |
| [**Kiro**](https://kiro.dev) (`kiro`) | Global: `~/.kiro/skills` · Repo: `AGENTS.md` | Native hooks (`.kiro/hooks/maldrek.json`) | Saves delegated subagent tasks only |
| [**Factory Droid**](https://factory.ai) (`factory`) | Global: `~/.factory/skills` · Repo: `AGENTS.md` | Native hooks (`.factory/settings.json`) · `SessionStart` | Auto-saves before chat compacts |

## Tools Without Native Hooks

| Harness | Why Native Hooks Aren't Used |
| --- | --- |
| `opencode` | Uses TypeScript/JS plugins (`.opencode/plugin/*.ts`) instead of a JSON/YAML hook config file. |
| `pi` | Uses TypeScript extensions (`.pi/extensions/*.ts` / `~/.pi/agent/extensions/`) instead of a JSON/YAML hook config file. |
| `deepseek` | Requires the `@deepseek-ai/dsh-hooks-claude-code` compatibility bridge (`maldrek hooks harness install --harness claude`) or native Cordis TS plugins. |
| `goose` | Keeps hooks inside extension manifests (`hooks/hooks.json`) instead of a standalone repo or user settings file. |
| `roo` | Archived project; did not offer native before-tool/after-tool hooks (only static auto-approval and denied-command lists). |
| `amp` | Uses static `amp.permissions` rules and TypeScript plugins (`.amp/plugins/*.ts`) instead of a JSON/YAML hook config file. |

These harnesses still receive full rule sync, skill discovery, native Git hooks (`maldrek hooks install`), and CLI workflow/review commands.

## Custom Paths & Environment Variables

- **XDG / AppData**: `opencode`, `goose`, and `amp` honor `$XDG_CONFIG_HOME` on macOS/Linux and `%APPDATA%` on Windows (falling back to `~/.config/<id>`).
- **`HERMES_HOME`**: `hermes` honors `$HERMES_HOME` when absolute (falling back to `~/.hermes`).
- **Rule-file cap**: Antigravity enforces a per-file rule limit (`24,000` bytes). Managed rule blocks stay compact and reference `.maldrek.toml` generically instead of baking concrete values.

## Companion Tools (`t3code` & `Odysseus`)

These tools work cleanly alongside Maldrek using standard instruction files and bundled skills without needing their own harness ID:

- [**t3code**](https://t3.codes): Works seamlessly via standard repo instruction files (`AGENTS.md`) and installed global skills.
- [**Odysseus**](https://odysseus-dev.github.io/odysseus/): Maldrek's bundled workflow skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`) follow Odysseus's heading format (`When to use`, `Procedure`, `Pitfalls`, `Verification`) with minimal `name` / `description` frontmatter for clean cross-harness loading.
