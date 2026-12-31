---
title: Languages & Companion Formats
description: All 27 canonical languages and 9 companion format families supported across test discovery, doc-reader checks, routing, and performance audits.
---

Every language-aware command, detector, pre-screen, router, and Bar checker in Maldrek maintains 100% parity across **all 27 canonical languages** and **all 9 companion format families**, locked in CI by an automated universal language-parity contract test.

Test-file classification is centralized in a single shared matcher — zero duplicated ad-hoc extension maps.

---

## Canonical Languages (27)

| Language | Test Extensions | Skills Domain | Doc-Reader Mode | Perf Audit Domains |
| --- | --- | --- | --- | --- |
| Python | `.py` | `backend` | Lexer | `ai_ml_data_pipeline`, `database_cache_search`, `api_network_realtime`, `systems_memory_build` |
| JS/TS/TSX | `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`, `.cts` | `backend` | Lexer | `web_core_web_vitals`, `desktop_ipc_runtime`, `api_network_realtime`, `database_cache_search`, `systems_memory_build` |
| Go | `.go` | `systems-cli` | Lexer | `api_network_realtime`, `database_cache_search`, `systems_memory_build` |
| Rust | `.rs` | `systems-cli` | Lexer | `systems_memory_build`, `desktop_ipc_runtime`, `api_network_realtime`, `game_engine_realtime` |
| Java | `.java` | `backend` | Lexer | `api_network_realtime`, `database_cache_search`, `mobile_ui_runtime`, `systems_memory_build` |
| Kotlin | `.kt` | `mobile` | Lexer | `mobile_ui_runtime`, `api_network_realtime`, `database_cache_search`, `systems_memory_build` |
| C# | `.cs` | `backend` | Lexer | `game_engine_realtime`, `api_network_realtime`, `database_cache_search`, `desktop_ipc_runtime`, `systems_memory_build` |
| Swift | `.swift` | `mobile` | Lexer | `mobile_ui_runtime`, `desktop_ipc_runtime`, `systems_memory_build` |
| PHP | `.php` | `backend` | Lexer | `database_cache_search`, `api_network_realtime`, `web_core_web_vitals`, `systems_memory_build` |
| Zig | `.zig` | `systems-cli` | Lexer | `systems_memory_build`, `game_engine_realtime` |
| C/C++ | `.c`, `.cc`, `.cpp`, `.cxx` | `systems-cli` | Lexer | `systems_memory_build`, `game_engine_realtime` |
| Dart | `.dart` | `mobile` | Lexer | `mobile_ui_runtime`, `web_core_web_vitals`, `desktop_ipc_runtime` |
| Gleam | `.gleam` | `backend` | Lexer | `systems_memory_build`, `api_network_realtime` |
| Elixir | `.exs` | `backend` | Lexer | `systems_memory_build`, `api_network_realtime`, `database_cache_search` |
| Scala | `.scala` | `backend` | Lexer | `api_network_realtime`, `ai_ml_data_pipeline`, `database_cache_search`, `systems_memory_build` |
| Ruby | `.rb` | `backend` | Lexer | `database_cache_search`, `api_network_realtime`, `systems_memory_build` |
| Lua | `.lua` | `backend` | Lexer | `game_engine_realtime`, `systems_memory_build` |
| Perl | `.t` | `backend` | Lexer | `systems_memory_build`, `database_cache_search` |
| Bats | `.bats` | `systems-cli` | Lexer | `systems_memory_build` |
| PowerShell | `.ps1` | `systems-cli` | Lexer | `systems_memory_build`, `api_network_realtime` |
| R | `.r` | `ai-ml` | Lexer | `ai_ml_data_pipeline`, `systems_memory_build` |
| VB.NET | `.vb` | `backend` | Lexer | `api_network_realtime`, `database_cache_search`, `desktop_ipc_runtime`, `systems_memory_build` |
| SQL | `.sql` | `database` | Lexer | `database_cache_search` |
| COBOL | `.cbl`, `.cob`, `.cut` | `backend` | Lexer | `systems_memory_build`, `database_cache_search` |
| Terraform/OpenTofu | `.hcl`, `.json` | `devops` | Lexer | `systems_memory_build`, `api_network_realtime` |
| OPA/Rego | `.rego` | `devops` | `not_applicable` (no runtime FS-read builtins) | `systems_memory_build`, `api_network_realtime` |
| Helm | `.yaml`, `.yml` | `devops` | `not_applicable` (YAML assertion specs have no FS-read API) | `systems_memory_build` |

Rust and Zig support both path-based (`tests/` or `*_test.*`) and in-file content probing (`#[test]` / `test "..."`).

---

## Companion Format Families (9)

Covered by performance audit triggers, static pre-screens, and specialist routing alongside the 27 canonical languages.

| Family | Extensions / Globs | Skills Domain | Perf Audit Domains |
| --- | --- | --- | --- |
| Web Markup & Components | `.html`, `.htm`, `.vue`, `.svelte`, `.astro`, `.mdx`, `.jsx`, `.tsx` | `frontend` | `web_core_web_vitals` |
| Web Stylesheets | `.css`, `.scss`, `.sass`, `.less` | `frontend` | `web_core_web_vitals` |
| GDScript | `.gd` | `game-dev` | `game_engine_realtime` |
| Game Engine & Shaders | `.gdshader`, `.tscn`, `.tres`, `.shader`, `.compute`, `.cginc`, `.hlsl`, `.glsl`, `.wgsl`, `.vert`, `.frag`, `.comp`, `.usf`, `.ush`, `.metal`, `.uproject`, `.uplugin`, `project.godot` | `game-dev` | `game_engine_realtime` |
| Mobile Layout & Apple UI | `.m`, `.mm`, `.storyboard`, `.xib`, `res/layout/**/*.xml` | `mobile` | `mobile_ui_runtime` |
| Desktop UI | `.qml`, `.xaml`, `.ui`, `tauri.conf.json` | `desktop` | `desktop_ipc_runtime` |
| Notebooks | `.ipynb` | `ai-ml` | `ai_ml_data_pipeline` |
| Web & App Bundlers | `webpack.config.*`, `esbuild.config.*`, `rspack.config.*`, `vite.config.*`, `next.config.*`, `nuxt.config.*`, `astro.config.*`, `svelte.config.*`, `remix.config.*`, `rollup.config.*`, `postcss.config.*`, `tailwind.config.*`, `angular.json`, `metro.config.*`, `babel.config.*`, `tsconfig*.json` | `frontend` | `web_core_web_vitals` |
| Containers & Serverless | `Dockerfile*`, `wrangler.toml`, `serverless.yml`, `serverless.yaml` | `devops` | `systems_memory_build`, `api_network_realtime` |

---

## Co-Located `tests.roots` Tips

By default `[maldrek.tests].roots` is `["tests"]`. For languages that place tests next to source files, include your source roots (or `"."`):

```toml
[maldrek.tests]
roots = ["."] # Go (_test.go), Rust (in-file), JS/TS (*.test.*), Zig, Gleam
```

Add generated fixtures or vendored directories to `tests.ignore_globs` to keep `maldrek check-tests` fast and noise-free.

## `unsupported_lang` Advisory

If `maldrek check-tests` encounters recognized test filenames for languages outside the 27 canonical adapters (Haskell `*Test.hs` / `*Spec.hs`, Clojure `*_test.clj*`, F# `*Test.fs`, Erlang `*_SUITE.erl` / `*_tests.erl`, Julia `runtests.jl` / `*_test.jl`, Groovy `*Test.groovy`, Solidity `*.t.sol`, or GDScript `test_*.gd` / `*_test.gd`), it emits an informational `unsupported_lang` advisory without failing parity.
