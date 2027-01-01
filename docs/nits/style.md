# Style Nits

Optional formatting, naming, and stylistic cleanups outside **The Bar** (sweep-exempt; addressed strictly on the owner's schedule).

| Status | Issue | Location | Note |
| --- | --- | --- | --- |
| `Open` |  | `tools/bump-version/bump.go:53; .github/workflows/release.yml` | Update doc comment on `AllManagedFiles` ("all 7 managed files") to say "core managed files" and optionally scope `LC_ALL=C` around Bash `[[ ... =~ ... ]]` range regexes in `.github/workflows/release.yml`. (chore/release-bump-specialists, logged Dec 17, 2026, 9:30 PM CST) |
| `Open` |  | `internal/cli/skills_tailor_cli_test.go:125` | Optionally rename TestSkillsMissingSubcommandListsAllSix to a count-agnostic name (TestSkillsMissingSubcommandListsAll) now that sync-metadata is included. (feat/deterministic-guardrails, logged Dec 17, 2026, 11:46 PM CST) |
| `Open` |  | `internal/cli/stage5_cli_test.go:76` | Rename TestStage5All16SubcommandsRegistered to reflect the current registered CLI subcommand count (feat/wave1-live-bugs-ast-fortress, logged Dec 18, 2026, 8:35 PM CST) |
| `Open` |  | `internal/hooks/guard.go:1441,1484` | Remove redundant !nonGitGlobal guard in collectRequiredAllowOnceActions (line 1441 already returns nil when nonGitGlobal is true). (feat/default-hooks-install-and-init, logged Dec 20, 2026, 6:23 PM CST) |
| `Open` |  | `internal/checkbar/gates_wave4a.go:33,1206,1209` | Rename maxStagedTestsDocFiles to maxBarMarkdownScanFiles now that it only bounds `docs.intent` directory scans. (fix/pre-v130-security-audit-round2, logged Dec 21, 2026, 11:58 AM CST) |
| `Open` |  | `internal/hooks/harness_install.go:561` | Drop redundant != realHome conjunct after !strings.EqualFold(filepath.Clean(resolvedHome), realHome) in resolveHermesHomeOverride. (feat/item8-2-anti-adversarial-and-bloat-removal, logged Dec 28, 2026, 11:53 AM CST) |
| `Open` |  | `internal/hooks/guard_subagent.go:1796-1804` | Match allowGuardDecision PreToolUse/PostToolUse split in unreachable attachGuardAdvisory fallback. (feat/item8-2-anti-adversarial-and-bloat-removal, logged Dec 28, 2026, 11:53 AM CST) |
| `Open` |  | `internal/skills/validate.go:865` | Optionally use parseATXHeading instead of strings.HasPrefix(trimmed, "# ") for H1 extraction in adversarial_mission_framing. (feat/item8-2-anti-adversarial-and-bloat-removal, logged Dec 28, 2026, 12:45 PM CST) |
| `Open` |  | `site/src/styles/custom.css:593-597` | .cb-btn--primary white text on dark-mode --sl-color-accent (#00897b) computes to 4.32:1 contrast (slightly below 4.5:1 WCAG AA normal text; light mode is 6.61:1); consider dark text on --sl-color-accent-high or #00796b fill in dark mode. (docs/readme-redesign-and-starlight-site, logged Dec 31, 2026, 8:06 PM CST) |
| `Open` |  | `internal/config/auto_migrate.go:391-393` | Remove unreachable currentHeader != nil check inside inline-table branch of stripRetiredKeysTOML (tableKind requires len(section) <= 1 while currentHeader is only set at len(section) == 2). (feat/config-cleanup-and-json-schemas, logged Dec 31, 2026, 11:07 PM CST) |
| `Open` |  | `internal/hooks/legacy_heal_test.go:948` | TestHealLegacyGlobalRulesAll15Harnesses function identifier still says 15 though body asserts 13 global rule targets. (feat/ts-hook-plugins-and-harness-modernization, logged Jan 1, 2027, 12:35 AM CST) |
| `Open` |  | `internal/skills/skills.go:1098` | Update stale DiscoverOptions Go doc comment from 'all 19 harnesses' to 'all 17 harnesses'. (feat/ts-hook-plugins-and-harness-modernization, logged Jan 1, 2027, 12:54 AM CST) |
| `Open` |  | `CHANGELOG.md:23` | Optionally drop commit-specific rules_hash literal from the earlier docs-redesign Unreleased bullet before cutting the next release. (feat/ts-hook-plugins-and-harness-modernization, logged Jan 1, 2027, 12:54 AM CST) |
