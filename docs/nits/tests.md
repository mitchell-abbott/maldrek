# Tests Nits

Out-of-bar items in the `tests` category (sweep-exempt; addressed strictly on the owner's schedule).

| Status | Issue | Location | Note |
| --- | --- | --- | --- |
| `Open` |  | `internal/cli/wave1_contracts_test.go:898-990` | Distinguish os.Setenv vs t.Setenv labels and inspect FuncLit closures in TestTestHygieneASTContract, plus tighten AST-01/AST-02 wrapper/encoder precision in security_invariants_contract_test.go (feat/wave1-live-bugs-ast-fortress, logged Dec 18, 2026, 6:25 PM CST) |
| `Open` |  | `internal/sweepprep/sweepprep_test.go:4457-4479` | Pass child *testing.T into mutCfg (or construct DefaultConfigForProfile("light") before cases) instead of capturing outer t for t.Fatalf inside parallel child subtests. (feat/wave1-live-bugs-ast-fortress, logged Dec 18, 2026, 10:48 PM CST) |
| `Open` |  | `internal/doctor/doctor_test.go:3582-3685` | Optional local setupGlobalInstall(t, mode) helper in TestCheckGlobalInstallDetectsStaleContentDrift to trim repeated kit/home/InstallGlobal setup across the copy, stale, and symlink subtests. (feat/wave1-live-bugs-ast-fortress, logged Dec 19, 2026, 12:39 AM CST) |
| `Open` |  | `internal/hooks/compact_test.go:2170` | Align synthetic UpgradeCommand fixture string with production 'brew upgrade maldrek'. (feat/item8-8-update-check, logged Dec 30, 2026, 1:36 PM CST) |
