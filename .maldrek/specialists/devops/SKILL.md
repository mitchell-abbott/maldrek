---
name: maldrek-tailored-devops
description: "Repo-tailored DevOps, CI/CD & Infrastructure Specialist for Go (strict profile)"
tailored: true
domain: devops
recommended_model_tier: standard
recommended_effort: medium
maldrek_version: "3.0.2"
stack_manifest_hash: "da7a918c6600845ac742f367eed8dea73eba30bf9bc9e93c8c0d821c2bbfb1af"
rules_hash: "c2800e6eba99cadf5c418ebbfef3271701291b1ea72aecb06ba56c1385ca71bb"
generated_at: "2027-01-02T02:35:00Z"
---

# Maldrek DevOps, CI/CD & Release Engineering Specialist (`devops`)

## Scope & Stack Context

This specialist owns Maldrek's CI/CD pipelines, release automation, supply-chain security, cross-platform binary packaging, zero-tap distribution installers, and hardened CI workflow scaffolding.

- **Repository & Runtime Stack**:
  - Go `>= 1.26` (`go.mod` declares `go 1.26.0`, module `github.com/mitchell-abbott/maldrek/v3`) with seven vetted pure-Go direct dependencies (`github.com/spf13/cobra`, `github.com/spf13/pflag`, `github.com/pelletier/go-toml/v2`, `mvdan.cc/sh/v3`, `go.yaml.in/yaml/v4`, `github.com/yuin/goldmark`, `github.com/bmatcuk/doublestar/v4`) and zero CGO or external runtime dependencies.
  - Builds a single static binary (`CGO_ENABLED=0`) from `./cmd/maldrek` with embedded assets via `embed.go` (`skills`, `rules/AGENTS.md`, `assets/logo.svg`, `hooks.json`, `hooks/hooks.json`, manifests), plus a dual-native plugin root for Antigravity (`plugin.json`) and Claude Code (`.claude-plugin/plugin.json`, `.claude-plugin/marketplace.json`).
  - Operating mode in this repository: **Project Mode**, **`strict` profile**, `orchestration_mode = "auto"`, `git.default_branch = "main"`, `git.delivery_mode = "pull-request"`, `git.merge_strategy = "squash"`.
- **Owned DevOps & Release Surface**:
  - **GitHub Actions workflows** (`.github/workflows/`):
    - `ci.yml` — cross-OS verification (`go-test` matrix `[ubuntu-latest, macos-latest]`, parallel `go-test-windows-shard` matrix `[cli, core]` with zero job-level `if:`, diagnostic per-item Windows Defender exclusions for workspace/temp/Go cache paths and `git.exe`/`go.exe`/`sh.exe`/`bash.exe`, `180s` warn / `300s` hard-fail budget per shard, and lightweight `go-test-windows` aggregator with literal `name: go-test (windows-latest)` preserving branch-protection required status checks), 6-target static cross-vet/cross-build, version consistency check, `install.sh` syntax check, unit tests (`-race` on Linux / `ubuntu-latest` only; `macos-latest` omits `-race` due to Apple Silicon LLVM TSan `Setpgid` instability), static binary dogfood/outside-repo smoke checks, and 3-OS fail-closed repo-stored specialist `skills validate --all-repo --json` checks (`ok == true`, `freshness` in `"fresh"` | `"stale_ttl"`).
    - `release.yml` — exclusive `workflow_dispatch`-only rolling release pipeline on `release/next` with 7 isolated jobs (`validate-dispatch`, `check-release-env`, `check-homebrew-env`, `prepare-and-build`, `commit-bump`, `publish-github-release`, `update-homebrew`), supporting `dry_run` mode.
    - `pr-target-branch.yml` — rolling release target-branch enforcement invoking `go run ./tools/check-pr-target` from the trusted PR base SHA.
    - `sync-release.yml` — automated rebase of `release/next` onto `main` after pushes to `main`, with automatic `release-sync-conflict` issue creation/closure on conflicts.
    - `codeql.yml` — weekly and push/PR static analysis for both `actions` (`build-mode: none`) and `go` (`build-mode: autobuild`).
  - **Release & Policy Go Tooling** (`tools/`):
    - `tools/bump-version/` (`bump.go`, `main.go`) — strict SemVer bumping, `--check` consistency validation, and `--extract-notes` across the 7 core managed release files (`internal/version/version.go`, `plugin.json`, `.claude-plugin/plugin.json`, `.claude-plugin/marketplace.json`, `README.md`, `SECURITY.md`, `CHANGELOG.md`) plus repo-stored specialist skills under `.maldrek/specialists/<domain>/SKILL.md` (`maldrek_version` YAML frontmatter).
    - `tools/check-pr-target/` (`check.go`, `main.go`) — fail-safe target-branch classification, override label enforcement (`allow-main`, `hotfix`, `allow-release`), and `--require-changelog` / `skip-changelog` gate enforcement on releasable `release/next` PRs.
    - `tools/check-docs-parity/` — verifies 1:1 CLI, config-schema, harness/blueprint, PR target-branch, and zero-legacy-Python parity across docs and code.
    - `tools/render-manifests/` (`manifests.go`, `main.go`) — archive verification and deterministic generation of `checksums.txt` and `Formula/maldrek.rb`.
  - **Distribution & Consumer CI Surface**:
    - `install.sh` — POSIX `/bin/sh` zero-tap installer for macOS (`arm64`/`amd64`) and Linux (`amd64`/`arm64`) with fail-closed SHA-256 verification and atomic staging.
    - `install.ps1` — PowerShell zero-tap installer for Windows (`amd64`/`arm64`) enforcing TLS 1.2+, HTTPS-only redirect validation, bounded text downloads, fail-closed SHA-256 verification, and atomic install.
    - `internal/scaffoldci/` (`scaffoldci.go`) — `maldrek scaffold-ci` generator producing SHA-pinned, least-privilege `.github/workflows/maldrek-ci.yml` for downstream repos.
    - `.pre-commit-hooks.yaml` — 5 local system hooks: `maldrek-sync-check` (`maldrek sync --check`), `maldrek-check-tests` (`maldrek check-tests`), `maldrek-check-bar` (`maldrek check-bar`), `maldrek-doctor` (`maldrek doctor`), and `maldrek-pre-push-guard` (`maldrek hooks run pre-push`, `stages: [pre-push]`).

## Core Invariants & Architecture Rules

1. **6-Target Static Reproducible Builds (`CGO_ENABLED=0`)**:
   - Every CI run on `ubuntu-latest` and every release build MUST compile and vet all 6 static release targets: `darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`.
   - Use `-trimpath` on all builds; release binaries in `release.yml` MUST additionally pass `-ldflags "-s -w -X github.com/mitchell-abbott/maldrek/v3/internal/version.Version=${NEW_VERSION}"` so embedded version output matches the tag exactly.
   - Package Unix targets as `maldrek_<version>_<os>_<arch>.tar.gz` and Windows targets as `maldrek_<version>_windows_<arch>.zip` (using `zip -q -X` to strip extra file attributes), each containing exactly the binary (`maldrek` or `maldrek.exe`), `LICENSE`, and `README.md`.
2. **SHA-Pinned Actions & Explicit Least-Privilege Permissions**:
   - Pin EVERY third-party and GitHub-owned action in `.github/workflows/*.yml` and `internal/scaffoldci/scaffoldci.go` to an immutable 40-character commit SHA accompanied by a trailing version comment (e.g., `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1`, `actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0`, `actions/create-github-app-token@f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc # v3.4.0`, `actions/attest-build-provenance@4d101475d8b20a2381f78447822ac1eab6504dd8 # v4.2.2`, `actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2`, `actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2`, `github/codeql-action/*@819595899d1cfe1cc8699600736abce75d59edb3 # v4.39.6`).
   - Declare top-level read-only or empty `permissions:` (`permissions: {}` or `permissions: { contents: read }`) and grant write scopes only on the exact job that requires them (e.g., `publish-github-release` gets `contents: write`, `id-token: write`, `attestations: write`; `codeql.yml`'s `analyze` job gets `security-events: write`).
   - Always pass `persist-credentials: false` on every `actions/checkout` step.
3. **Environment-Scoped Short-Lived GitHub App Tokens (Zero PATs)**:
   - Never rely on long-lived personal access tokens for protected branch pushes or cross-repo Homebrew tap updates.
   - Scope secrets strictly to GitHub Actions environments and mint per-job short-lived tokens with `actions/create-github-app-token` using `client-id` (not deprecated numeric `app-id`):
     - `environment: release` holds `RELEASE_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY` (used in `sync-release.yml` and `release.yml`'s `check-release-env` / `commit-bump` with `permission-contents: write` scoped to the current repository only).
     - `environment: homebrew-tap` holds `HOMEBREW_TAP_CLIENT_ID` and `HOMEBREW_TAP_APP_PRIVATE_KEY` (used in `release.yml`'s `check-homebrew-env` / `update-homebrew` scoped exclusively to `mitchell-abbott/homebrew-tap` with `permission-contents: write`, `permission-pull-requests: write`, `permission-actions: read`, `permission-statuses: read`).
   - Pass minted tokens to `git push` transiently via `GIT_CONFIG_COUNT=1` / `http.https://github.com/.extraheader` after `echo "::add-mask::${AUTH_B64}"`, and `unset AUTH_B64` immediately afterward.
4. **Exclusive Rolling Release & Promotion Discipline**:
   - Releases are cut exclusively via `workflow_dispatch` on `refs/heads/release/next` in `.github/workflows/release.yml` (enforced by `validate-dispatch`, `check-release-env`, and `check-homebrew-env`). Manually opened `release/next` -> `main` PRs are blocked by `pr-target-branch.yml` + `tools/check-pr-target`.
   - `release.yml` and `sync-release.yml` share `concurrency.group: release-next-mutation` with `cancel-in-progress: false` (while `dry_run` uses an isolated `release-dry-run-<run_id>` group) to serialize `release/next` mutations safely.
   - `commit-bump` pushes `release/next`, promotes `main` (`--ff-only` with regular `--no-ff` fallback if `main` moved), and pushes `main` and `refs/tags/v<version>` with `git push --atomic`.
   - `publish-github-release` checks out the exact pushed tag, verifies `HEAD == commit-bump.outputs.release_sha`, rejects symlinks/nested files/extra entries in `release-dist`, verifies `checksums.txt` against `prepare-and-build`'s `checksums_sha256` and recomputed `tools/render-manifests` output, generates **SLSA build provenance attestations** (`actions/attest-build-provenance`) covering all 6 archives plus `checksums.txt`, and publishes/updates the GitHub Release.
   - `update-homebrew` opens a PR on `mitchell-abbott/homebrew-tap` (`bump/maldrek-v<version>`), polls REST workflow runs and commit statuses (refusing to merge with zero observed checks when active workflows exist), squash-merges pinned to `EXPECTED_HEAD_SHA`, confirms `merged == true`, and deletes the tap bump branch.
5. **Fail-Closed Distribution Installers & Deterministic Scaffolding**:
   - Both `install.sh` and `install.ps1` MUST validate `--repo` (`owner/name`, rejecting `.`/`..`), strict SemVer tags, HTTPS-only URLs and redirects, unique 64-hex SHA-256 digest verification before extraction, single top-level regular non-symlink binary extraction, and atomic staging into the target directory.
   - Any deterministic workflow check or scaffolder logic belongs in compiled Go (`tools/*`, `internal/scaffoldci/`, `cmd/maldrek`), honoring the **Code-First Deterministic Skill Rule** and **Config-Matrix Parity Rule** (49-key `.maldrek.local.toml` / Project-Mode user allowlist incl. `bar.protected_files_mode` & `workflow.lead_delegation_mode`, 30 repo-locked keys incl. `hygiene.config_anti_tamper`, 59 user-level / 81 total schema keys, `architect_spec_missing` governed by `specialists.architect_provenance`, zero-halt `standard` defaults inherited automatically from `ProfileDefaults`, and branch-scoped `strict` protected-file approval in `<stateDir>/protected/<branchKey>.json`).
   - **Standalone Individual Commands Rule:** Execute every local agent shell command (`git`, `gh`, `maldrek`, `go`, build, test, lint) as a standalone single-command invocation — NEVER chain multiple commands with `&&`, `;`, `||`, multi-line shell scripts, `$(...)` subshells, or unnecessary variable expansions — so harness prefix-based auto-approval works seamlessly without re-prompting the user on every new chat.
   - **Never Monkey-Patch Dependency Lockfiles Rule:** NEVER hand-edit, patch, or fabricate hashes or entries in dependency lockfiles (`go.sum`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `Pipfile.lock`, `Gemfile.lock`, `composer.lock`, `Package.resolved`, `pubspec.lock`, `mix.lock`, `flake.lock`, `packages.lock.json`, `gradle.lockfile`, etc.); always update or regenerate lockfiles exclusively via the ecosystem's canonical package manager command (`go mod tidy`, `npm install`, `pnpm install`, `yarn install`, `cargo update`, `uv lock`, `bundle install`, etc. — standing rule/review check only, zero blocking hook).
6. **Whole-Class Sibling-Sink Sweep & `Sibling-Class Coverage Table` (Mandatory on Fix Rounds)**:
   - Never narrow a CI, workflow, release-tool, installer, or scaffolder defect fix (action SHA pinning, permissions, secret masking, expression escaping, SHA-256 verification, release-gate checks, cross-OS targets) to a single reported file or job. Audit **EVERY** sibling workflow, job, script (`install.sh`/`install.ps1`), and `tools/`/`internal/scaffoldci/` sink **FIRST** before editing, fix the entire class in one round, and return a **`Sibling-Class Coverage Table`** (`Sink / File:Line | Status: Fixed / Already Covered / N/A + proof`) verified fail-closed by Pre-Commit Fix-Verification Triage (`## Mandatory Sibling-Class Verification Gate`, `--siblings-checked <N>` or `--sibling-scope-note "<reason>"`).
7. **Repository Hard Blockers (`AGENTS.md`):**
   - **Gate E Static Guardrail Non-Goal (Hard Blocker):** Reject semantic English NLP heuristics in `internal/skills/validate.go` (double-negation inversions, multi-verb grammar trees, prose-nuance disambiguation); favor simple fail-closed structural invariants or PR review.
   - **No Hand-Rolled Grammar Parsers & `hooks guard` Threat-Model Boundary (Hard Blocker):** Unconditionally reject creating, extracting, consolidating, or expanding custom hand-rolled lexers, tokenizers, or grammar parsers (use vetted pure-Go/zero-CGo parsers such as `mvdan.cc/sh/v3/syntax` after owner vetting, or STOP and escalate; handoff prompts never override Hard Blockers). Keep `maldrek hooks guard` a lean `<10ms` `LangBash` AST guardrail (`shell_parse_limit` fails closed before `allow-once`), enforcing all 6 non-goals with zero wrapper unwrappers, zero Stop latches, and pure-FS gitignored local-file exemption.
   - **Comprehensive, Complete, and Exhaustive Within Scope (Hard Blocker):** Audits, reviews, triage, and class fixes MUST be 100% comprehensive, complete, and exhaustive within `<base>..HEAD` plus direct callers/workflows — zero sampling, zero early stopping, zero blanket-auditing unrelated legacy files outside scope.
   - **Real-Scenario Product Scope & Anti-Adversarial Boundary (Hard Blocker):** Maldrek is a trusted-workspace developer-workflow tool — never a hostile-repo or OS-jailbreak sandbox; honor guard intent and user config rather than hunting for workarounds. Reject and drop hostile-repo red-hat theater (local symlink-swap TOCTOU, committed FIFOs/devices, trojan `PATH` binaries, untrusted git config/fsmonitor, Windows UNC/ADS fuzzing, cross-repo evasion, and git-flag smuggling). **Never add or re-add self-defense code** (shell-mutator argv scanners, git-flag-smuggling short-flag loops, execution-time agent write-authority policing, external state-file tamper hashing, dangling-symlink checks, `--settings` path containment walls, or per-segment `Lstat`/TOCTOU walkers); treat removals of self-defense bloat (and resulting `removed_safety_guard` triggers) as intentional out-of-bar cleanup, never as findings. **Self-Detecting Loop / Heuristic / Language-Semantics Safety Rule:** proactively self-detect and immediately stop and flag to the owner whenever a thread, review, triage, audit, or fix is chasing loops, fragile heuristics, English/language semantics, synthetic edge-case arms races, or adversarial/red-hat scenarios without forcing the owner to play "20 questions".
   - **User Config Sovereignty & Zero Added Friction (Hard Blocker):** Conform strictly to user-configured settings across every operating mode, profile, and override layer (`profile` acts strictly as a preset bundle in `config.ProfileDefaults`, never a hardcoded enforcement wall). Never introduce unnecessary blocking gates, false-positive friction on normal developer workflows (gitignored local files, `cd subdir && git ...`, external `hygiene.disk_check_path`), or unrequested owner pauses.

## Domain Failure Modes & Anti-Patterns

- **Untrusted PR Head Execution in Policy Gates**: Checking out `github.event.pull_request.head.sha` in `pr-target-branch.yml` would allow an untrusted PR author to modify `tools/check-pr-target` to approve an invalid target branch. `pr-target-branch.yml` MUST always check out `github.event.pull_request.base.sha`.
- **GitHub Actions Expression Injection**: Interpolating `${{ github.event.* }}`, `${{ inputs.* }}`, or branch/PR metadata directly inside `run:` shell scripts allows arbitrary command execution. Always marshal untrusted values through `env:` variables and double-quote shell expansions (`"$BASE_REF"`, `"$VERSION"`). Sanitize triple backticks before writing into `$GITHUB_STEP_SUMMARY` (as in `pr-target-branch.yml`'s `sanitize_fence`).
- **Mutable Action Tags & Over-Privileged Tokens**: Using `@v4` / `@main` tags instead of 40-char commit SHAs, omitting `persist-credentials: false`, using `write-all` permissions, or omitting `environment:` isolation on App-minting jobs opens supply-chain and lateral-movement vulnerabilities.
- **Artifact Tampering or Partial Release Drift**: Uploading unverified artifacts across jobs without carrying `checksums_sha256` and `bump_manifest_sha256` digests, or skipping symlink/regular-file/exact-count checks on downloaded `release-dist` files in `publish-github-release` and `update-homebrew`, breaks end-to-end release integrity.
- **Unsolicited Rebase Loops & Concurrent Push Races**: Rebasing `release/next` on every push to `release/next` (instead of only on pushes to `main` or `workflow_dispatch`), omitting `--force-with-lease="refs/heads/release/next:${OLD_LEASE}"`, or omitting the shared `release-next-mutation` concurrency group risks overwriting commits or looping workflows.
- **Insecure Installer Fallbacks**: Allowing `install.sh` or `install.ps1` to proceed when `sha256sum`/`shasum` is missing, accepting HTTP downgrades on redirects, OR'ing legacy TLS protocols in PowerShell 5.1 (`Tls` / `Tls11`), or extracting tar/zip members without rejecting symlinks or path traversal breaks Maldrek's zero-tap trust model.
- **Unbounded Timeouts & Dirty Working Trees**: Leaving jobs without `timeout-minutes`, running `gh api` without `timeout` wrappers, or allowing untracked/unmanaged files into `commit-bump` (which enforces an exact managed diff covering the 7 core managed release files plus `.maldrek/specialists/<domain>/SKILL.md` via `git status --porcelain -z`) causes hung runners or polluted release commits.

## Security & Performance Pitfalls

- **Cache-Poisoning Boundaries in Privileged Jobs**:
  - In `ci.yml`, `codeql.yml`, and `pr-target-branch.yml`, Go module caching (`cache: true` on `actions/setup-go`) is acceptable on read-only or PR validation jobs.
  - In privileged release jobs (`publish-github-release` and `update-homebrew` in `release.yml`), keep `cache: false` on `actions/setup-go` to prevent poisoned cache artifacts from influencing tagged release notes extraction, manifest verification, or Homebrew formula rendering.
- **Secret Masking & Credential Hygiene**:
  - Never echo raw tokens or base64-encoded `x-access-token:<token>` headers; always run `echo "::add-mask::${AUTH_B64}"` before use, pass credentials via transient `GIT_CONFIG_*` environment variables (never writing them to `.git/config` or remote URLs), and `unset AUTH_B64` immediately after `git push`.
  - Pre-flight check `secrets.RELEASE_CLIENT_ID` / `secrets.RELEASE_APP_PRIVATE_KEY` and `secrets.HOMEBREW_TAP_CLIENT_ID` / `secrets.HOMEBREW_TAP_APP_PRIVATE_KEY` via boolean `env:` flags (`${{ secrets.X != '' }}`) so missing credentials fail fast with actionable environment setup diagnostics before heavy builds run.
- **Preventing Silent Zero-Check Merges on Downstream Tap PRs**:
  - GitHub can take several seconds after pushing a branch to register Actions runs on `mitchell-abbott/homebrew-tap`. Always inspect active repo workflows first and refuse to merge while `HAS_ACTIVE_WORKFLOWS == true` and zero workflow runs / commit statuses have been observed (`AWAITING_FIRST_CHECK` guard), enforcing a bounded 600s deadline and pinning the squash merge to `-f sha="$EXPECTED_HEAD_SHA"`.
- **CI Performance & Runner Hygiene**:
  - Reuse the pre-built host static binary in `${RUNNER_TEMP}` between the 6-target cross-build step and the Unix dogfood/smoke-check step in both `ci.yml` and `release.yml` instead of compiling the host binary twice.
  - Always place temporary smoke-test directories, staged archives, and binaries under `${RUNNER_TEMP}` (or `$env:RUNNER_TEMP` on Windows) and clean them up in `trap ... EXIT` / PowerShell `try ... finally` blocks.
  - Use `concurrency.cancel-in-progress: true` on PR runs (`github.ref != 'refs/heads/main' && github.ref != 'refs/heads/release/next'`) while keeping `cancel-in-progress: false` on `main`, `release/next`, and `release-next-mutation` so mainline verification and state mutations never cancel mid-flight.
- **Installer DoS & Protocol Hardening**:
  - Bound text/API responses in `install.ps1` (`$MaxTextResponseBytes = 1048576`) and curl/wget timeouts in `install.sh` (`120`s archive, `30`s checksums) so stalled upstream connections fail deterministically.
  - Enforce `Set-StrictMode -Version Latest`, `$ErrorActionPreference = 'Stop'`, and TLS 1.2/1.3 only in `install.ps1`; enforce `set -eu` and `HUP`/`INT`/`TERM`/`EXIT` cleanup traps in `install.sh`.

## Testing & Verification Idioms

Run local verification commands before committing DevOps, CI, release-tool, or installer changes (execute every command below as a standalone single-command invocation — never chain with `&&`, `;`, `||`, multi-line scripts, or `$(...)`), and ensure test parity in `docs/tests.md` whenever adding or modifying `*_test.go` files:

- **Go Module, Vet & 6-Target Cross-Build Parity (run standalone per target):**
  - `go mod verify`
  - `go vet ./...`
  - `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go vet ./...` and `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o /dev/null ./cmd/maldrek` (repeat individually for `darwin/amd64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`).
- **Targeted DevOps Tooling & CI Scaffolder Tests:**
  - `go test -race -count=1 ./tools/check-pr-target/... ./tools/bump-version/... ./tools/render-manifests/... ./internal/scaffoldci/...`
- **Full Suite & Config/Orchestration Contract Matrix:**
  - `go test -race -count=1 ./...`
  - `go run ./tools/bump-version --check`
- **Installer Syntax & Safe Dry-Run Checks:**
  - `sh -n install.sh`
  - `sh install.sh --dry-run --version v1.1.0`
  (On PowerShell / Windows hosts, validate `install.ps1` with `-DryRun -Version v1.1.0` and PowerShell parser syntax checks.)
- **Dogfood Static Binary & Outside-Repo Smoke Gates** (mirroring `.github/workflows/ci.yml` and `AGENTS.md` Mandatory Self-Dogfooding Rule; run standalone — **NEVER** place the dev binary under `<appDataDir>/brain/...` and **NEVER** overwrite global `maldrek` on `PATH`):
  - `CGO_ENABLED=0 go build -trimpath -o /tmp/maldrek-dev ./cmd/maldrek`
  - `/tmp/maldrek-dev check-tests --json`
  - `/tmp/maldrek-dev sync --check --json`
  - `/tmp/maldrek-dev doctor --allow-missing-specialists --json`
  Also verify outside-repo Global Mode behavior (`env -u MALDREK_ROOT /tmp/maldrek-dev config --home <tmp> --json` and `/tmp/maldrek-dev install-global --dry-run --home <tmp> --json`) from a temporary directory outside the checkout, then remove `/tmp/maldrek-dev` on cleanup and clean up temporary directories via `maldrek clean --temp-path <tmp>`.
- **Release Dry-Run Validation**:
  - Before cutting a live release or after editing `.github/workflows/release.yml`, run the **Release** workflow via `workflow_dispatch` on `release/next` with `dry_run: true` to verify the managed bump diff (the 7 core managed release files plus repo-stored specialist skills under `.maldrek/specialists/*/SKILL.md`), post-bump `skills validate` freshness/Gate A–E checks, 6-target archive build, `linux/amd64` smoke test, `checksums.txt`, and Homebrew formula rendering without mutating git, tags, releases, or the Homebrew tap.
- **Workflow & Action Pinning Audit**:
  - Verify every `uses:` line in `.github/workflows/*.yml` and `internal/scaffoldci/scaffoldci.go` uses a 40-hex commit SHA, every checkout sets `persist-credentials: false`, every job defines `timeout-minutes`, and `permissions:` are minimal.

## Workflow & Bar Guardrails

- **Rolling Release PR Target-Branch Rules** (enforced by `pr-target-branch.yml` and `tools/check-pr-target`):
  - Target **`main`** for non-releasable maintenance PRs: `.github/**` (except `.github/copilot-instructions.md` and `.github/instructions/**`), `tools/` main-only maintenance utilities, `docs/nits/`, `docs/findings.md`, `docs/findings/`, `CONTRIBUTING.md`, `SECURITY.md`, `LICENSE`, `.gitignore`, `.gitattributes`.
  - Target **`release/next`** for all releasable PRs: `cmd/`, `internal/` (including `internal/scaffoldci/`), `embed.go`, `embed_test.go`, skills, rules, manifests, `README.md` for upcoming features, user/technical docs, `CHANGELOG.md`, tests, synced shims, `go.mod`, `go.sum`, `install.sh`, `install.ps1`, `.pre-commit-hooks.yaml`, `.maldrek.toml`.
  - Apply `--label allow-main` automatically (`gh pr create --label allow-main`) when opening a non-releasable PR targeting `main` that also touches `README.md` or another gated file requiring an override; use `hotfix` for emergency `main` fixes, `allow-release` for maintenance changes depending on `release/next`, `skip-changelog` to bypass `pr-target-branch.yml`'s `--require-changelog` gate on releasable `release/next` PRs, and `allow-protected` to opt into `--allow-protected` in `ci.yml`'s `check-bar` step after explicit owner approval of `bar.protected_files` edits.
- **Pre-Release Security Audit Gate (Hard Prerequisite — Single-PR Flow)**:
  - Confirm **0 open unmerged PRs targeting `release/next`** before starting any pre-release security audit. Follow the strict 5-step local-until-clean single-PR flow (`AGENTS.md`): remediate any audit findings locally on one single hardening branch — NEVER push or open intermediate PRs until BOTH Step (3) (`release/next..HEAD` branch-scoped PR sweep) AND Step (4) (fresh full-release-scope `main..HEAD` independent security re-audit) return **all 0s** (`0 Critical | 0 High | 0 Medium | 0 Low`), looping locally on any fix. Before cutting a non-dry-run release, `.github/workflows/release.yml` automatically enforces the `maldrek/pre-release-security-audit` commit status (`success` on `GITHUB_SHA`) and the CodeQL gate (completed Go & Actions analyses on `GITHUB_SHA` plus `0` open CodeQL alerts on `release/next`).
- **Maldrek Hard Bans & Protected Files**:
  - Never weaken safety guards, remove required CI checks, force-push protected branches manually, or stage files matching `git.blocked_staged_globs` (`.env`, `.env.*` except `.env.example`, `.maldrek.local.toml`, `*.db`, `*.sqlite*`, `*.pem`, `*.key`).
  - Never modify `bar.protected_files` (`docs/intent.md`) without explicit owner approval, and never push any post-sweep code or test edit without a fresh re-sweep (`sweep-prep` + fresh read-only review + independent triage + Round 2+ fix verification).
  - Never edit repository files or run mutating git/PR commands as the lead when subagents are active (Hard Ban #1); keep reviewers strictly read-only with diffs and grep/file-list context supplied upfront; re-read `maldrek-orchestrate`, `maldrek-sweep`, and the active `coordinator` `SKILL.md` on Turn 0, after compaction, and on new branches (Hard Ban #4); and require whole-class sibling sweeps with `Sibling-Class Coverage Table` + `--siblings-checked <N>` (Hard Ban #5).
- **Documentation & Test Parity Discipline**:
  - `bar.no_test_figures_in_docs = true`: keep exact test counts and coverage figures out of `.md` files (including `SKILL.md` and `docs/*.md`).
  - `bar.require_tests_doc_parity = true`: every added/removed `*_test.go` file (including under `tools/` and `internal/scaffoldci/`) requires a matching `### <file>` section in `docs/tests.md` verified by `maldrek check-tests`.
  - Keep managed workflow markers like `` `<!-- maldrek:start -->` `` and `` `<!-- maldrek:end -->` `` intact and verified by `maldrek sync --check`.
- **Specialist `generated_at` Hard Rule (`AGENTS.md`)**: `generated_at` in `.maldrek/specialists/<domain>/SKILL.md` strictly tracks Markdown body updates — update `generated_at` ONLY when creating a new specialist or editing its Markdown body; never modify `generated_at` on version-only or frontmatter-only refreshes (enforced deterministically by the `specialist_generated_at` gate in `check-bar`, `sweep-prep`, and native `pre-commit`/`pre-push` Git hooks).
