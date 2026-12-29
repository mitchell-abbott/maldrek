package config_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
)

func TestRewriteLegacyTOMLHeaders(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"# Keep this comment",
		"stewardkit.profile = \"strict\"",
		"",
		"[stewardkit.git]",
		"default_branch = \"main\"",
		"blocked_staged_globs = [\".env\", \".stewardkit.local.toml\"]",
		"",
		"[stewardkit.bar]",
		"real_cases_only = true",
		"ratchet_no_growth_globs = [\"internal/**\"]",
		"",
		"[stewardkit.specialists]",
		"storage = \"repo\"",
		"repo_dir = \".stewardkit/specialists\"",
		"",
	}, "\n")

	// rewriteRepoDefaults = false: rewrites headers/dotted keys and strips ratchet, leaves repo_dir/globs alone.
	gotNoDefaults, changed, err := config.RewriteLegacyTOMLHeaders(raw, false)
	if err != nil {
		t.Fatalf("RewriteLegacyTOMLHeaders(false): %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if !strings.Contains(gotNoDefaults, "# Keep this comment") ||
		!strings.Contains(gotNoDefaults, `maldrek.profile = "strict"`) ||
		!strings.Contains(gotNoDefaults, "[maldrek.git]") ||
		!strings.Contains(gotNoDefaults, "[maldrek.bar]") ||
		strings.Contains(gotNoDefaults, "ratchet_no_growth_globs") ||
		!strings.Contains(gotNoDefaults, `repo_dir = ".stewardkit/specialists"`) ||
		!strings.Contains(gotNoDefaults, `".stewardkit.local.toml"`) {
		t.Fatalf("unexpected RewriteLegacyTOMLHeaders(false) output:\n%s", gotNoDefaults)
	}

	// rewriteRepoDefaults = true: also rewrites repo_dir and blocked_staged_globs legacy defaults.
	gotDefaults, changed, err := config.RewriteLegacyTOMLHeaders(raw, true)
	if err != nil {
		t.Fatalf("RewriteLegacyTOMLHeaders(true): %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if !strings.Contains(gotDefaults, `repo_dir = ".maldrek/specialists"`) ||
		!strings.Contains(gotDefaults, `".maldrek.local.toml"`) ||
		strings.Contains(gotDefaults, "ratchet_no_growth_globs") ||
		strings.Contains(gotDefaults, "[stewardkit") {
		t.Fatalf("unexpected RewriteLegacyTOMLHeaders(true) output:\n%s", gotDefaults)
	}

	// Already-migrated TOML reports changed=false.
	gotAgain, changedAgain, err := config.RewriteLegacyTOMLHeaders(gotDefaults, true)
	if err != nil || changedAgain || gotAgain != gotDefaults {
		t.Fatalf("idempotence failed: changed=%v err=%v", changedAgain, err)
	}

	// Invalid TOML fails closed.
	if _, _, err := config.RewriteLegacyTOMLHeaders("[stewardkit\nbroken", false); err == nil {
		t.Fatal("expected error on invalid TOML")
	}
}

func TestLookupEnvFallback(t *testing.T) {
	env := map[string]string{
		"MALDREK_HOME":              "/new",
		"STEWARDKIT_HOME":           "/old",
		"STEWARDKIT_ONLY_LEGACY":    "legacy-val",
		"MALDREK_EMPTY_FALLBACK":    "",
		"STEWARDKIT_EMPTY_FALLBACK": "fallback-val",
	}
	if v, ok := config.LookupEnv("MALDREK_HOME", env); !ok || v != "/new" {
		t.Errorf("LookupEnv(MALDREK_HOME) = (%q, %v), want (/new, true)", v, ok)
	}
	if v, ok := config.LookupEnv("MALDREK_ONLY_LEGACY", env); !ok || v != "legacy-val" {
		t.Errorf("LookupEnv(MALDREK_ONLY_LEGACY) = (%q, %v), want (legacy-val, true)", v, ok)
	}
	if v, ok := config.LookupEnv("MALDREK_EMPTY_FALLBACK", env); !ok || v != "fallback-val" {
		t.Errorf("LookupEnv(MALDREK_EMPTY_FALLBACK) = (%q, %v), want (fallback-val, true)", v, ok)
	}
	if v, ok := config.LookupEnv("MALDREK_MISSING", env); ok || v != "" {
		t.Errorf("LookupEnv(MALDREK_MISSING) = (%q, %v), want (\"\", false)", v, ok)
	}

	t.Setenv("MALDREK_TEST_ENV_KEY", "")
	t.Setenv("STEWARDKIT_TEST_ENV_KEY", "from-legacy")
	if got := config.GetEnv("MALDREK_TEST_ENV_KEY"); got != "from-legacy" {
		t.Errorf("GetEnv fallback = %q, want from-legacy", got)
	}
	t.Setenv("MALDREK_TEST_ENV_KEY", "from-primary")
	if got := config.GetEnv("MALDREK_TEST_ENV_KEY"); got != "from-primary" {
		t.Errorf("GetEnv primary = %q, want from-primary", got)
	}
}

func TestMigrateLegacyUserState(t *testing.T) {
	t.Parallel()

	t.Run("no_legacy_creates_nothing", func(t *testing.T) {
		home := t.TempDir()
		opts := config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "linux"}
		rep, err := config.MigrateLegacyUserState(opts, false)
		if err != nil {
			t.Fatalf("MigrateLegacyUserState: %v", err)
		}
		if rep.UserConfigMigrated || rep.StateDirMigrated {
			t.Fatalf("unexpected migration report: %+v", rep)
		}
		targetCfg, _ := config.UserConfigPath(opts)
		if _, err := os.Stat(filepath.Dir(targetCfg)); !os.IsNotExist(err) {
			t.Fatalf("expected maldrek config dir not created, stat err=%v", err)
		}
		targetState, _ := config.ExternalStateRoot(opts)
		if _, err := os.Stat(targetState); !os.IsNotExist(err) {
			t.Fatalf("expected maldrek state dir not created, stat err=%v", err)
		}
	})

	t.Run("dry_run_and_migrate_config_and_state", func(t *testing.T) {
		home := t.TempDir()
		opts := config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "linux"}
		legacyCfg, err := config.LegacyUserConfigPath(opts)
		if err != nil {
			t.Fatal(err)
		}
		legacyState, err := config.LegacyExternalStateRoot(opts)
		if err != nil {
			t.Fatal(err)
		}
		targetCfg, err := config.UserConfigPath(opts)
		if err != nil {
			t.Fatal(err)
		}
		targetState, err := config.ExternalStateRoot(opts)
		if err != nil {
			t.Fatal(err)
		}

		if err := os.MkdirAll(filepath.Dir(legacyCfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyCfg, []byte("[stewardkit]\nschema_version = 1\nprofile = \"strict\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(legacyState, "repos", "demo"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacyState, "repos", "demo", "state.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Dry run reports without writing.
		dryRep, err := config.MigrateLegacyUserState(opts, true)
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		if !dryRep.UserConfigMigrated || !dryRep.StateDirMigrated {
			t.Fatalf("expected dry run to report both migrations: %+v", dryRep)
		}
		if _, err := os.Stat(targetCfg); !os.IsNotExist(err) {
			t.Fatalf("dry run should not create target config")
		}
		if _, err := os.Stat(targetState); !os.IsNotExist(err) {
			t.Fatalf("dry run should not move state dir")
		}

		// Real migration writes rewritten config and moves state dir.
		rep, err := config.MigrateLegacyUserState(opts, false)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if !rep.UserConfigMigrated || !rep.StateDirMigrated {
			t.Fatalf("expected both migrated: %+v", rep)
		}
		migratedData, err := os.ReadFile(targetCfg)
		if err != nil {
			t.Fatalf("read migrated config: %v", err)
		}
		if !strings.Contains(string(migratedData), "[maldrek]") || strings.Contains(string(migratedData), "[stewardkit]") {
			t.Fatalf("migrated config not rewritten:\n%s", string(migratedData))
		}
		if _, err := os.Stat(filepath.Join(targetState, "repos", "demo", "state.json")); err != nil {
			t.Fatalf("migrated state file missing: %v", err)
		}

		// Re-running does not clobber existing maldrek config.
		if err := os.WriteFile(targetCfg, []byte("[maldrek]\nschema_version = 1\nprofile = \"light\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep2, err := config.MigrateLegacyUserState(opts, false)
		if err != nil {
			t.Fatalf("second migrate: %v", err)
		}
		if rep2.UserConfigMigrated || rep2.StateDirMigrated {
			t.Fatalf("second migrate should be no-op: %+v", rep2)
		}
		after, _ := os.ReadFile(targetCfg)
		if !strings.Contains(string(after), `profile = "light"`) {
			t.Fatalf("second migrate clobbered existing maldrek config")
		}
	})

	t.Run("rejects_symlink_sources", func(t *testing.T) {
		home := t.TempDir()
		opts := config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "linux"}
		legacyCfg, _ := config.LegacyUserConfigPath(opts)
		if err := os.MkdirAll(filepath.Dir(legacyCfg), 0o700); err != nil {
			t.Fatal(err)
		}
		realFile := filepath.Join(home, "real.toml")
		if err := os.WriteFile(realFile, []byte("[stewardkit]\nschema_version = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realFile, legacyCfg); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := config.MigrateLegacyUserState(opts, false); err == nil {
			t.Fatal("expected error migrating symlinked legacy user config")
		}
	})
}

func TestResolveWithSourcesLegacyRepoFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	repo := t.TempDir()
	legacyBody := strings.Join([]string{
		"[stewardkit]",
		"schema_version = 1",
		"profile = \"strict\"",
		"",
		"[stewardkit.bar]",
		"ratchet_no_growth_globs = [\"internal/**\"]",
		"",
		"[stewardkit.specialists]",
		"storage = \"repo\"",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(repo, config.LegacyConfigFilename), []byte(legacyBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, config.LegacyLocalConfigFilename), []byte("[stewardkit]\norchestration_mode = \"single-agent\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".stewardkit", "specialists"), 0o755); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources legacy fallback: %v", err)
	}
	if !res.Config.LegacyConfigActive || res.Config.LegacyConfigPath != config.LegacyConfigFilename {
		t.Errorf("expected LegacyConfigActive=true path=%s, got active=%v path=%q", config.LegacyConfigFilename, res.Config.LegacyConfigActive, res.Config.LegacyConfigPath)
	}
	if !res.Config.LegacySpecialistsActive || res.Config.Specialists.RepoDir != config.LegacySpecialistsRepoDir {
		t.Errorf("expected legacy specialists fallback, got active=%v dir=%q", res.Config.LegacySpecialistsActive, res.Config.Specialists.RepoDir)
	}
	if res.Config.OrchestrationMode != "single-agent" || !slices.Contains(res.Config.LocalOverrides, "orchestration_mode") {
		t.Errorf("expected legacy local override applied, got mode=%q overrides=%v", res.Config.OrchestrationMode, res.Config.LocalOverrides)
	}
	foundWarn := false
	for _, w := range res.Config.ConfigWarnings {
		if strings.Contains(w, "legacy config") && strings.Contains(w, config.LegacyConfigFilename) {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Errorf("expected legacy config migration warning, got %v", res.Config.ConfigWarnings)
	}

	// FindRepoRoot finds legacy .stewardkit.toml from a subdirectory.
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	foundRoot, err := config.FindRepoRoot(sub)
	if err != nil {
		t.Fatalf("FindRepoRoot: %v", err)
	}
	if filepath.Base(foundRoot) != filepath.Base(repo) {
		t.Errorf("FindRepoRoot(%s) = %s, want %s", sub, foundRoot, repo)
	}

	// When .maldrek.toml is added, it takes precedence and LegacyConfigActive is false.
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nschema_version = 1\nprofile = \"light\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resPrimary, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home, DisableLocal: true})
	if err != nil {
		t.Fatalf("ResolveWithSources primary: %v", err)
	}
	if resPrimary.Config.LegacyConfigActive || resPrimary.Config.Profile != "light" {
		t.Errorf("expected primary .maldrek.toml to win, got active=%v profile=%q", resPrimary.Config.LegacyConfigActive, resPrimary.Config.Profile)
	}
}

func TestLegacyF1Fixes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("exempt_review_files_rejects_legacy_configs", func(t *testing.T) {
		for _, bad := range []string{config.LegacyConfigFilename, config.LegacyLocalConfigFilename} {
			cfg, err := config.DefaultConfigForProfile("standard")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Bar.ExemptReviewFiles = []string{bad}
			if err := cfg.Bar.Validate(); err == nil {
				t.Errorf("expected BarConfig.Validate to reject %q", bad)
			} else if !strings.Contains(err.Error(), bad) {
				t.Errorf("expected error naming %q, got %v", bad, err)
			}
		}
	})

	t.Run("explicit_legacy_specialists_repo_dir_sets_active", func(t *testing.T) {
		repo := t.TempDir()
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nschema_version = 1\n[maldrek.specialists]\nstorage = \"repo\"\nrepo_dir = \".stewardkit/specialists\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, ".stewardkit", "specialists"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home, DisableLocal: true})
		if err != nil {
			t.Fatalf("ResolveWithSources: %v", err)
		}
		if !res.Config.LegacySpecialistsActive {
			t.Errorf("expected LegacySpecialistsActive=true for explicit .stewardkit/specialists")
		}
	})

	t.Run("validate_local_and_global_and_backfill_legacy_fallback", func(t *testing.T) {
		repo := t.TempDir()
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, config.LegacyLocalConfigFilename), []byte("[stewardkit]\norchestration_mode = \"single-agent\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		overrides, err := config.ValidateLocalConfig(repo)
		if err != nil {
			t.Fatalf("ValidateLocalConfig legacy: %v", err)
		}
		if !slices.Contains(overrides, "orchestration_mode") {
			t.Errorf("expected orchestration_mode override, got %v", overrides)
		}

		resGlobal, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ResolveWithSources global with legacy local: %v", err)
		}
		if resGlobal.Config.OrchestrationMode != "single-agent" || resGlobal.Sources["orchestration_mode"] != "local" {
			t.Errorf("expected global mode to apply legacy local override, got mode=%q src=%q", resGlobal.Config.OrchestrationMode, resGlobal.Sources["orchestration_mode"])
		}

		legacyRepo := t.TempDir()
		quoted := make([]string, 0, len(config.HistoricalDefaultHarnessSets[0]))
		for _, h := range config.HistoricalDefaultHarnessSets[0] {
			quoted = append(quoted, `"`+h+`"`)
		}
		legacyTOML := "[stewardkit]\nschema_version = 1\nharnesses = [" + strings.Join(quoted, ", ") + "]\n"
		if err := os.WriteFile(filepath.Join(legacyRepo, config.LegacyConfigFilename), []byte(legacyTOML), 0o644); err != nil {
			t.Fatal(err)
		}
		legacyCfg, err := config.Load(ctx, legacyRepo, config.LoadOptions{HomeDir: home, DisableLocal: true})
		if err != nil {
			t.Fatalf("Load legacy repo: %v", err)
		}
		warns := config.CollectHarnessesBackfillWarning(legacyRepo, legacyCfg)
		if len(warns) == 0 || !strings.Contains(warns[0], config.LegacyConfigFilename) {
			t.Errorf("expected backfill warning for legacy config, got %v", warns)
		}
	})

	t.Run("legacy_migration_report_json_emits_empty_warnings_array", func(t *testing.T) {
		var rep config.LegacyMigrationReport
		data, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if !strings.Contains(string(data), `"warnings":[]`) {
			t.Errorf("expected non-omitted empty warnings array, got %s", string(data))
		}
	})
}
