---
title: Harnesses Reference
description: Support matrix for all 19 canonical AI coding harnesses covering global paths, repo shims, native hooks, compaction strategies, and SessionStart support.
---

Maldrek maintains 100% parity across all **19 canonical harnesses** declared in `internal/harnesses/harnesses.go` and verified against `internal/hooks/harness_registry.go` by `TestUniversalHarnessParityContract`.

Inspect live hook capability metadata at any time with `maldrek hooks harness list` (or `--json`).

## Canonical Harness Matrix (19)

| ID | Display Name | Global Install Path | Repo Shim Path | Native Hooks | SessionStart | Compaction Strategy |
| --- | --- | --- | --- | --- | --- | --- |
| `antigravity` | Antigravity | `~/.gemini/config/plugins/maldrek` (skills: `~/.gemini/config/skills`) | `AGENTS.md` (or `GEMINI.md` via `antigravity_file`) | Yes (`.agents/hooks.json`, `~/.gemini/config/hooks.json`) | Yes (`SessionStart`) | `pre_invocation_detector` |
| `claude` | Claude Code | `~/.claude/skills` | `CLAUDE.md` | Yes (`.claude/settings.json`) | Yes (`SessionStart`) | `native_pre_compact` |
| `codex` | OpenAI Codex | `~/.agents/skills` (alt: `~/.codex/skills`) | `AGENTS.md` | Yes (`.codex/hooks.json`) | Yes (`SessionStart`) | `subagent_ledger_only` |
| `copilot` | GitHub Copilot | `~/.copilot/skills` | `.github/copilot-instructions.md`, `.github/instructions/maldrek.instructions.md` | Yes (`.github/hooks/maldrek.json`, repo-only) | Yes (`sessionStart`) | `subagent_ledger_only` |
| `junie` | JetBrains Junie | `~/.junie/skills` | `AGENTS.md` (+ optional `.junie/guidelines.md`) | Yes (`.junie/config.json`) | No | `subagent_ledger_only` |
| `opencode` | OpenCode | `~/.config/opencode/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%`) | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `pi` | Pi Coding Agent | `~/.pi/agent/skills` | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `qwen` | Qwen Code | `~/.qwen/skills` | `AGENTS.md` | Yes (`.qwen/settings.json`) | Yes (`SessionStart`) | `native_pre_compact` |
| `deepseek` | DeepSeek Harness | `~/.dsh/skills` | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `goose` | Goose | `~/.config/goose/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%\Block\goose\config`) | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `hermes` | Hermes Agent | `~/.hermes/skills` (`$HERMES_HOME`) | `AGENTS.md` | Yes (`.hermes/config.yaml`) | Yes (`on_session_start`) | `subagent_ledger_only` |
| `cursor` | Cursor | `~/.cursor/skills` | `AGENTS.md` (extra recognized: `.cursor/rules/maldrek.mdc`) | Yes (`.cursor/hooks.json`) | No | `rule_only` |
| `windsurf` | Windsurf | `~/.codeium/windsurf/skills` (alt: `~/.windsurf/skills`) | `AGENTS.md` | Yes (`.windsurf/hooks.json`, `~/.codeium/windsurf/hooks.json`) | No | `rule_only` |
| `gemini` | Gemini CLI | `~/.gemini/skills` | `GEMINI.md` | Yes (`.gemini/settings.json`) | Yes (`SessionStart`) | `native_pre_compact` |
| `cline` | Cline | `~/.cline/skills` | `AGENTS.md` | Yes (`.clinerules/hooks`, `Documents/Cline/Hooks`) | No | `subagent_ledger_only` |
| `roo` | Roo Code | `~/.roo/skills` | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `amp` | Amp | `~/.config/amp/skills` (`$XDG_CONFIG_HOME` / `%APPDATA%`) | `AGENTS.md` | `not_applicable` | No | `not_applicable` |
| `kiro` | Kiro | `~/.kiro/skills` | `AGENTS.md` | Yes (`.kiro/hooks/maldrek.json`) | No | `subagent_ledger_only` |
| `factory` | Factory Droid | `~/.factory/skills` | `AGENTS.md` | Yes (`.factory/settings.json`) | Yes (`SessionStart`) | `native_pre_compact` |

## Why 6 Harnesses Are `not_applicable` for Native Hooks

| Harness | Upstream Rationale |
| --- | --- |
| `opencode` | TypeScript/JS plugin API only (`.opencode/plugin/*.ts`); no declarative shell-command hook config. |
| `pi` | TypeScript extension API only (`.pi/extensions/*.ts` / `~/.pi/agent/extensions/`); no declarative shell-command hook config. |
| `deepseek` | Requires `@deepseek-ai/dsh-hooks-claude-code` compatibility bridge (`install --harness claude`) or native Cordis TS plugins. |
| `goose` | Hooks live inside extension manifests (`hooks/hooks.json`), not a standalone repo/user settings file. |
| `roo` | No native upstream `PreToolUse`/`PostToolUse` lifecycle hook system yet (static auto-approval and denied commands only). |
| `amp` | Static `amp.permissions` glob rules and TypeScript plugins (`.amp/plugins/*.ts`); no declarative shell-command hook config. |

All 6 still receive full rule sync, skill discovery, native Git hooks (`maldrek hooks install`), and CLI workflow/sweep commands.

## Environment-Aware Path Resolution

- **XDG / AppData**: `opencode`, `goose`, and `amp` honor `$XDG_CONFIG_HOME` on macOS/Linux and `%APPDATA%` on Windows (falling back to `~/.config/<id>`).
- **`HERMES_HOME`**: `hermes` honors `$HERMES_HOME` when absolute (falling back to `~/.hermes`).
- **Rule-file cap**: Antigravity enforces a per-file rule limit (`24,000` bytes). Managed shim blocks stay compact and reference `.maldrek.toml` generically instead of baking concrete values.

## Companion Tools (`t3code` & `Odysseus`)

- **t3code**: Works seamlessly via standard repo shims (`AGENTS.md`) and installed global skills without needing a separate harness ID.
- **Odysseus**: Maldrek's five bundled workflow skills (`maldrek-init`, `maldrek-orchestrate`, `maldrek-sweep`, `maldrek-intent-bar`, `maldrek-simplify`) follow Odysseus's four H2 headings (`When to use`, `Procedure`, `Pitfalls`, `Verification`) with minimal `name` / `description` frontmatter for clean cross-harness loading.
