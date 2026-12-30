# Security Nits

Out-of-bar items in the `security` category (sweep-exempt; addressed strictly on the owner's schedule).

| Status | Issue | Location | Note |
| --- | --- | --- | --- |
| `Open` |  | `.maldrek/specialists/git-workflow/SKILL.md:12-13` | Optional cleanup of promoted_from/promoted_at cache-ID provenance metadata in .maldrek/specialists/git-workflow/SKILL.md for frontmatter uniformity across committed repo specialists (one-way SHA-256 RepoCacheID prefix, not a secret or path). (chore/repo-tailored-specialists, logged Dec 15, 2026, 8:10 PM CST) |
| `Open` |  | `internal/skills/audit_surfaces.go:1006-1019` | Consider adding `.psm1` (PowerShell script modules) to the `build_release_script` path trigger alongside `.ps1` (hunk-level PowerShell security rules already cover `.psm1`). (feat/v1-2-language-parity-core-and-lock, logged Dec 16, 2026, 5:48 PM CST) |
| `Open` |  | `internal/prescreens/perf.go:1538-1544` | Skip comment-only lines via `StripLeadingComments` before checking `hasBoundedReadGuardMarker(e.text)` in `guardLines`. (feat/v1-2-language-parity-core-and-lock, logged Dec 16, 2026, 6:23 PM CST) |
| `Open` |  | `internal/skills/audit_surfaces.go:291-297` | Consider adding a Go cgo FFI boundary rule for standalone import "C" in LanguageSecuritySpecs alongside unsafe.Pointer. (feat/v1-2-language-parity-core-and-lock, logged Dec 16, 2026, 7:35 PM CST) |
| `Open` |  | `tools/bump-version/bump.go:75,690` | Optionally reuse `skills.ValidateDomainSlug` (64-char cap, Windows DOS device-name blocklist, `maldrek-*` reserved rejection) in `bump.go` (`specialistDomainRe`) for uniform single-source-of-truth validation. (chore/release-bump-specialists, logged Dec 17, 2026, 9:30 PM CST) |
| `Open` |  | `internal/hooks/harness_install.go:798` | Decode .claude/settings.json in `readExistingHarnessJSON` with json.NewDecoder and UseNumber() so large integer values in unrelated user settings survive round-trips losslessly. (feat/wave3-hooks-hard-bans, logged Dec 19, 2026, 5:00 PM CST) |
| `Open` |  | `internal/sweepreceipt/allow_once.go:24` | Keep allowOnceLockTimeout slightly below PreToolUse 10s hook timeout (e.g. 8s or bump hook timeout to 15s) if tuned later so Maldrek emits its own timeout error before harness hook termination (feat/sdlc-specialists-routing-playbooks, logged Dec 24, 2026, 10:27 PM CST) |
| `Open` |  | `internal/sweepreceipt/spec_store.go:315-410` | Optional future hardening: record optional branch or freshness bound on ObservedSpawnEntry so `verifyArchitectSpawnProvenance` v1 architect provenance cannot reuse an older branch's spawn (intentional v1 provenance design). (feat/architect-first-spec-handoff, logged Dec 25, 2026, 2:27 PM CST) |
