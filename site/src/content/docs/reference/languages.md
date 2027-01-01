---
title: Languages & Formats
description: Supported programming languages, config files, and infrastructure formats for Maldrek test checks, specialist skill routing, and performance reviews.
---

Maldrek applies consistent test discovery, specialist skill routing, and performance checks across the languages and formats below.

**How to read these tables:**
- **Test File Extensions** — Extensions Maldrek recognizes when scanning for test files and checking your test index doc (`docs.tests`, default `docs/tests.md`).
- **Default Specialist Skill** — Built-in skill matched automatically when files of that type change (see [Specialist Skill Blueprints & Workflow Presets](../skill-blueprints/)).
- **Doc-Reading Test Check** — **Code-checked** languages inspect parsed code syntax (skipping comments and strings) to catch fake tests that assert on Markdown docs instead of testing real behavior.
- **Performance Review Focus** — Areas Maldrek highlights automatically when files of that type change during a review sweep.

---

## Supported Languages

| Language | Test File Extensions | Default Skill & Doc-Test Check | Performance Review Focus |
| --- | --- | --- | --- |
| Python | `.py` | `backend` · Code-checked | AI/ML & Data Pipelines, Database & Cache, API & Network, Systems, Memory & Build |
| JS/TS/TSX | `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`, `.cts` | `backend` · Code-checked | Web Performance, Desktop & IPC, API & Network, Database & Cache, Systems, Memory & Build |
| Go | `.go` | `systems-cli` · Code-checked | API & Network, Database & Cache, Systems, Memory & Build |
| Rust | `.rs` | `systems-cli` · Code-checked | Systems, Memory & Build, Desktop & IPC, API & Network, Game Engine & Realtime |
| Java | `.java` | `backend` · Code-checked | API & Network, Database & Cache, Mobile UI & Runtime, Systems, Memory & Build |
| Kotlin | `.kt` | `mobile` · Code-checked | Mobile UI & Runtime, API & Network, Database & Cache, Systems, Memory & Build |
| C# | `.cs` | `backend` · Code-checked | Game Engine & Realtime, API & Network, Database & Cache, Desktop & IPC, Systems, Memory & Build |
| Swift | `.swift` | `mobile` · Code-checked | Mobile UI & Runtime, Desktop & IPC, Systems, Memory & Build |
| PHP | `.php` | `backend` · Code-checked | Database & Cache, API & Network, Web Performance, Systems, Memory & Build |
| Zig | `.zig` | `systems-cli` · Code-checked | Systems, Memory & Build, Game Engine & Realtime |
| C/C++ | `.c`, `.cc`, `.cpp`, `.cxx` | `systems-cli` · Code-checked | Systems, Memory & Build, Game Engine & Realtime |
| Dart | `.dart` | `mobile` · Code-checked | Mobile UI & Runtime, Web Performance, Desktop & IPC |
| Gleam | `.gleam` | `backend` · Code-checked | Systems, Memory & Build, API & Network |
| Elixir | `.exs` | `backend` · Code-checked | Systems, Memory & Build, API & Network, Database & Cache |
| Scala | `.scala` | `backend` · Code-checked | API & Network, AI/ML & Data Pipelines, Database & Cache, Systems, Memory & Build |
| Ruby | `.rb` | `backend` · Code-checked | Database & Cache, API & Network, Systems, Memory & Build |
| Lua | `.lua` | `backend` · Code-checked | Game Engine & Realtime, Systems, Memory & Build |
| Perl | `.t` | `backend` · Code-checked | Systems, Memory & Build, Database & Cache |
| Bats | `.bats` | `systems-cli` · Code-checked | Systems, Memory & Build |
| PowerShell | `.ps1` | `systems-cli` · Code-checked | Systems, Memory & Build, API & Network |
| R | `.r` | `ai-ml` · Code-checked | AI/ML & Data Pipelines, Systems, Memory & Build |
| VB.NET | `.vb` | `backend` · Code-checked | API & Network, Database & Cache, Desktop & IPC, Systems, Memory & Build |
| SQL | `.sql` | `database` · Code-checked | Database & Cache |
| COBOL | `.cbl`, `.cob`, `.cut` | `backend` · Code-checked | Systems, Memory & Build, Database & Cache |
| Terraform/OpenTofu | `.hcl`, `.json` | `devops` · Code-checked | Systems, Memory & Build, API & Network |
| OPA/Rego | `.rego` | `devops` · N/A (cannot read local files at runtime) | Systems, Memory & Build, API & Network |
| Helm | `.yaml`, `.yml` | `devops` · N/A (YAML assertions cannot read files) | Systems, Memory & Build |

For **Rust** and **Zig**, Maldrek finds both standalone test files (`tests/` or `*_test.*`) and unit tests written inline inside source files (`#[test]` / `test "..."`).

---

## Config, Infrastructure & Markup Formats

Also checked to trigger performance reviews, static checks, and specialist skill routing alongside the languages above.

| Family | File Extensions / Patterns | Default Specialist Skill | Performance Review Focus |
| --- | --- | --- | --- |
| Web Markup & Components | `.html`, `.htm`, `.vue`, `.svelte`, `.astro`, `.mdx`, `.jsx`, `.tsx` | `frontend` | Web Performance |
| Web Stylesheets | `.css`, `.scss`, `.sass`, `.less` | `frontend` | Web Performance |
| GDScript | `.gd` | `game-dev` | Game Engine & Realtime |
| Game Engine & Shaders | `.gdshader`, `.tscn`, `.tres`, `.shader`, `.compute`, `.cginc`, `.hlsl`, `.glsl`, `.wgsl`, `.vert`, `.frag`, `.comp`, `.usf`, `.ush`, `.metal`, `.uproject`, `.uplugin`, `project.godot` | `game-dev` | Game Engine & Realtime |
| Mobile Layout & Apple UI | `.m`, `.mm`, `.storyboard`, `.xib`, `res/layout/**/*.xml` | `mobile` | Mobile UI & Runtime |
| Desktop UI | `.qml`, `.xaml`, `.ui`, `tauri.conf.json` | `desktop` | Desktop & IPC |
| Notebooks | `.ipynb` | `ai-ml` | AI/ML & Data Pipelines |
| Web & App Bundlers | `webpack.config.*`, `esbuild.config.*`, `rspack.config.*`, `vite.config.*`, `next.config.*`, `nuxt.config.*`, `astro.config.*`, `svelte.config.*`, `remix.config.*`, `rollup.config.*`, `postcss.config.*`, `tailwind.config.*`, `angular.json`, `metro.config.*`, `babel.config.*`, `tsconfig*.json` | `frontend` | Web Performance |
| Containers & Serverless | `Dockerfile*`, `wrangler.toml`, `serverless.yml`, `serverless.yaml` | `devops` | Systems, Memory & Build, API & Network |

`.jsx` and `.tsx` appear in both tables because they are scanned both as JS/TS test files and as web UI components for rendering performance.

## Performance Review Focus Areas

- **API & Network** — Timeouts, retries, connection reuse, and blocking external calls.
- **Database & Cache** — N+1 queries, missing indexes, unbounded reads, and inefficient cache access.
- **Systems, Memory & Build** — Unbounded reads, hot-loop allocations, concurrency, and build-layer waste.
- **Web Performance** — Layout thrashing, render-blocking assets, image dimensions, and Core Web Vitals.
- **Desktop & IPC** — Blocking renderer/UI calls and unvirtualized large lists.
- **Mobile UI & Runtime** — Main-thread blocking I/O, heavy layouts, and lifecycle leaks.
- **AI/ML & Data Pipelines** — Row-by-row dataframe loops, full-dataset collects, and unbatched model calls.
- **Game Engine & Realtime** — Per-frame scene scans, synchronous asset loading, and GC churn.

---

## Co-Located Tests

By default `[maldrek.tests].roots` is `["tests"]`. For languages that place tests next to source files, include your source roots (or `"."`):

```toml
[maldrek.tests]
roots = ["."] # Go (_test.go), Rust (in-file), JS/TS (*.test.*), Zig, Gleam
```

Add generated fixtures or vendored directories to `tests.ignore_globs` to keep `maldrek check-tests` fast and noise-free.

## Using Other Languages

If `maldrek check-tests` spots recognized test files in languages outside the list above (such as Haskell `*Test.hs` / `*Spec.hs`, Clojure `*_test.clj*`, F# `*Test.fs`, Erlang `*_SUITE.erl` / `*_tests.erl`, Julia `runtests.jl` / `*_test.jl`, Groovy `*Test.groovy`, Solidity `*.t.sol`, or GDScript `test_*.gd` / `*_test.gd`), it prints a friendly informational note instead of failing your checks.
