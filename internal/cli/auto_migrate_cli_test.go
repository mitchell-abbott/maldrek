package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/cli"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
)

func TestSyncAutoMigratesProjectAndLocalConfig(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	origProject := "[maldrek]\n" +
		"schema_version = 1\n" +
		"profile = \"standard\"\n" +
		"skills_mode = \"global\"\n" +
		"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n" +
		"harnesses = [\"claude\"]\n" +
		"\n[maldrek.hygiene]\n" +
		"min_free_disk_gb = 0.0\n" +
		"allow_overnight_loops = true\n" +
		"\n[maldrek.bar]\n" +
		"security_audit = false\n" +
		"performance_audit = true\n" +
		"require_tests_doc_parity = false\n"
	origLocal := "[maldrek]\n" +
		"recommended_specialist_catalog = \"\"\n" +
		"\n[maldrek.hygiene]\n" +
		"allow_overnight_loops = true\n" +
		"\n[maldrek.bar]\n" +
		"performance_audit = false\n"

	projPath := filepath.Join(repo, config.ConfigFilename)
	localPath := filepath.Join(repo, config.LocalConfigFilename)
	if err := os.WriteFile(projPath, []byte(origProject), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. --check must NOT mutate either file or fail due to retired keys / missing #:schema.
	_, checkOut, checkErr := runCLI(t, nil, "sync", repo, "--check", "--json")
	if strings.Contains(checkErr, "retired") {
		t.Fatalf("sync --check unexpectedly errored on retired keys: %s", checkErr)
	}
	var checkPayload map[string]any
	if err := json.Unmarshal([]byte(checkOut), &checkPayload); err != nil {
		t.Fatalf("sync --check invalid JSON: %v\n%s", err, checkOut)
	}
	if migs, ok := checkPayload["legacy_migrations"].([]any); ok {
		for _, m := range migs {
			mm := m.(map[string]any)
			if mm["source"] == config.ConfigFilename || mm["source"] == config.LocalConfigFilename {
				t.Errorf("sync --check must not emit config drift for retired keys/schema: %+v", mm)
			}
		}
	}
	if got, _ := os.ReadFile(projPath); string(got) != origProject {
		t.Errorf("sync --check modified .maldrek.toml")
	}
	if got, _ := os.ReadFile(localPath); string(got) != origLocal {
		t.Errorf("sync --check modified .maldrek.local.toml")
	}

	// 2. --dry-run reports would_migrate without writing disk or setting ConfigBackfill.
	code, dryOut, dryErr := runCLI(t, nil, "sync", repo, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("sync --dry-run failed (%d): %s %s", code, dryOut, dryErr)
	}
	var dryPayload map[string]any
	if err := json.Unmarshal([]byte(dryOut), &dryPayload); err != nil {
		t.Fatalf("sync --dry-run invalid JSON: %v\n%s", err, dryOut)
	}
	if _, hasBF := dryPayload["config_backfill"]; hasBF {
		t.Errorf("plain sync --dry-run must not populate config_backfill: %+v", dryPayload["config_backfill"])
	}
	if got, _ := os.ReadFile(projPath); string(got) != origProject {
		t.Errorf("sync --dry-run modified .maldrek.toml")
	}
	if got, _ := os.ReadFile(localPath); string(got) != origLocal {
		t.Errorf("sync --dry-run modified .maldrek.local.toml")
	}

	// 3. Plain live `maldrek sync` migrates both files cleanly.
	code, liveOut, liveErr := runCLI(t, nil, "sync", repo, "--json")
	if code != 0 {
		t.Fatalf("sync failed (%d): %s %s", code, liveOut, liveErr)
	}
	gotProjBytes, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	gotProj := string(gotProjBytes)
	if !strings.HasPrefix(gotProj, "#:schema "+config.SchemaURLProject+"\n") {
		t.Errorf("expected versioned #:schema header on .maldrek.toml, got:\n%s", gotProj)
	}
	for _, gone := range []string{"schema_version", "skills_mode", "recommended_specialist_catalog", "allow_overnight_loops", "security_audit =", "performance_audit ="} {
		if strings.Contains(gotProj, gone) {
			t.Errorf("migrated .maldrek.toml still contains %q:\n%s", gone, gotProj)
		}
	}
	if !strings.Contains(gotProj, `security_audit_mode = "off"`) {
		t.Errorf("expected security_audit = false translated to security_audit_mode = \"off\":\n%s", gotProj)
	}

	gotLocalBytes, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	gotLocal := string(gotLocalBytes)
	if !strings.HasPrefix(gotLocal, "#:schema "+config.SchemaURLLocal+"\n") {
		t.Errorf("expected versioned #:schema header on .maldrek.local.toml, got:\n%s", gotLocal)
	}
	if !strings.Contains(gotLocal, `performance_audit_mode = "off"`) || strings.Contains(gotLocal, "allow_overnight_loops") {
		t.Errorf("unexpected migrated .maldrek.local.toml:\n%s", gotLocal)
	}
}

func TestInstallGlobalAutoMigratesUserConfig(t *testing.T) {
	t.Parallel()

	// 1. Live install-global migrates existing user config.toml.
	home := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o700); err != nil {
		t.Fatal(err)
	}
	origUC := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n"
	if err := os.WriteFile(ucPath, []byte(origUC), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, nil, "install-global", "--home", home, "--mode", "copy", "--harnesses", "claude", "--no-hooks", "--json")
	if code != 0 {
		t.Fatalf("install-global failed (%d): %s %s", code, out, errOut)
	}
	gotUC, err := os.ReadFile(ucPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(gotUC), "#:schema "+config.SchemaURLUser+"\n") || strings.Contains(string(gotUC), "allow_overnight_loops") {
		t.Errorf("install-global did not migrate user config.toml:\n%s", string(gotUC))
	}

	// 2. Absent user config is not created by install-global.
	emptyHome := t.TempDir()
	emptyUC, _ := config.UserConfigPath(config.ResolveOptions{HomeDir: emptyHome})
	code, out, errOut = runCLI(t, nil, "install-global", "--home", emptyHome, "--mode", "copy", "--harnesses", "claude", "--no-hooks", "--json")
	if code != 0 {
		t.Fatalf("install-global (absent uc) failed (%d): %s %s", code, out, errOut)
	}
	if _, err := os.Lstat(emptyUC); !os.IsNotExist(err) {
		t.Errorf("install-global must not create absent user config.toml")
	}

	// 3. --uninstall does not migrate user config.
	uninstHome := t.TempDir()
	uninstUC, _ := config.UserConfigPath(config.ResolveOptions{HomeDir: uninstHome})
	if err := os.MkdirAll(filepath.Dir(uninstUC), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uninstUC, []byte(origUC), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI(t, nil, "install-global", "--home", uninstHome, "--uninstall", "--json")
	if code != 0 {
		t.Fatalf("install-global --uninstall failed (%d): %s %s", code, out, errOut)
	}
	if got, _ := os.ReadFile(uninstUC); string(got) != origUC {
		t.Errorf("install-global --uninstall must not migrate user config.toml")
	}
}

func TestRunWithProgramAutoMigratesPersonalConfigs(t *testing.T) {
	// Not parallel because it toggles MALDREK_NO_AUTO_MIGRATE via t.Setenv.
	home := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o700); err != nil {
		t.Fatal(err)
	}
	origUC := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n"
	if err := os.WriteFile(ucPath, []byte(origUC), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	origProj := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n"
	projPath := filepath.Join(repo, config.ConfigFilename)
	if err := os.WriteFile(projPath, []byte(origProj), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		_ = cli.RunWithProgram("maldrek", args, &stdout, &stderr)
	}

	// Skips when MALDREK_NO_AUTO_MIGRATE=1, hooks, --dry-run, --check.
	t.Setenv("MALDREK_NO_AUTO_MIGRATE", "1")
	run("config", repo, "--home", home, "--json")
	if got, _ := os.ReadFile(ucPath); string(got) != origUC {
		t.Errorf("MALDREK_NO_AUTO_MIGRATE=1 must skip auto-migration")
	}
	t.Setenv("MALDREK_NO_AUTO_MIGRATE", "")
	run("config", repo, "--home", home, "--dry-run")
	run("sync", repo, "--home", home, "--check")
	run("hooks", "status", "--home", home)
	if got, _ := os.ReadFile(ucPath); string(got) != origUC {
		t.Errorf("--dry-run, --check, and hooks must skip auto-migration")
	}

	// Normal command migrates user config.toml while never modifying git-tracked .maldrek.toml.
	run("config", repo, "--home", home, "--json")
	gotUC, err := os.ReadFile(ucPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(gotUC), "#:schema "+config.SchemaURLUser+"\n") || strings.Contains(string(gotUC), "allow_overnight_loops") {
		t.Errorf("normal RunWithProgram command did not migrate user config.toml:\n%s", string(gotUC))
	}
	if gotProj, _ := os.ReadFile(projPath); string(gotProj) != origProj {
		t.Errorf("RunWithProgram must never modify .maldrek.toml:\n%s", string(gotProj))
	}
}

func TestInitDefaultsSquashRejectsRemovedCatalogAndMapsAuditOff(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	// 1. Removed --recommended-specialist-catalog flag fails closed.
	code, _, _ := runCLI(t, nil, "init", repo, "--recommended-specialist-catalog", "https://example.invalid")
	if code == 0 {
		t.Fatalf("expected removed --recommended-specialist-catalog flag to fail")
	}

	// 2. Default merge_strategy is "squash", --no-security-audit and --no-performance-audit map to *_audit_mode = "off".
	code, out, errOut := runCLI(t, nil, "init", repo, "--harnesses", "claude", "--no-hooks", "--no-security-audit", "--no-performance-audit")
	if code != 0 {
		t.Fatalf("init failed (%d): %s %s", code, out, errOut)
	}
	raw, err := os.ReadFile(filepath.Join(repo, config.ConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `merge_strategy = "squash"`) {
		t.Errorf("expected default merge_strategy = \"squash\", got:\n%s", text)
	}
	if !strings.Contains(text, `security_audit_mode = "off"`) || !strings.Contains(text, `performance_audit_mode = "off"`) {
		t.Errorf("expected *_audit_mode = \"off\", got:\n%s", text)
	}
	if strings.Contains(text, "security_audit =") || strings.Contains(text, "performance_audit =") {
		t.Errorf("init must not emit retired bool audit keys:\n%s", text)
	}
}

func TestRunWithProgramAutoMigrateScopeAndSyncParity(t *testing.T) {
	// Not parallel because sync_user_heal_and_local_parity uses t.Setenv.

	origLocal := "[maldrek]\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n"
	origUC := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n"

	writeUserCfg := func(t *testing.T, home, body string) string {
		t.Helper()
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(ucPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ucPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return ucPath
	}

	// 1. Monorepo subproject (.git at parent, .maldrek.toml + .maldrek.local.toml in subdir).
	t.Run("monorepo_subproject", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeUserCfg(t, home, origUC)
		mono := t.TempDir()
		if err := os.MkdirAll(filepath.Join(mono, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(mono, "services", "api")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		localPath := filepath.Join(sub, config.LocalConfigFilename)
		if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		_ = cli.RunWithProgram("maldrek", []string{"config", sub, "--home", home, "--json"}, &stdout, &stderr)
		got, err := os.ReadFile(localPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), "#:schema "+config.SchemaURLLocal+"\n") || strings.Contains(string(got), "allow_overnight_loops") {
			t.Errorf("monorepo subproject .maldrek.local.toml not migrated:\n%s", string(got))
		}
	})

	// 2. Non-git Project Mode dir migrates .maldrek.local.toml.
	t.Run("nongit_project_mode", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeUserCfg(t, home, origUC)
		proj := t.TempDir()
		if err := os.WriteFile(filepath.Join(proj, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		localPath := filepath.Join(proj, config.LocalConfigFilename)
		if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		_ = cli.RunWithProgram("maldrek", []string{"config", proj, "--home", home, "--json"}, &stdout, &stderr)
		got, err := os.ReadFile(localPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), "#:schema "+config.SchemaURLLocal+"\n") || strings.Contains(string(got), "allow_overnight_loops") {
			t.Errorf("non-git Project Mode .maldrek.local.toml not migrated:\n%s", string(got))
		}
	})

	// 3. Global Mode git repo AND ModeExcluded dir with stray .maldrek.local.toml are untouched.
	t.Run("global_mode_and_excluded_untouched", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		excluded := t.TempDir()
		globalRepo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(globalRepo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		ucWithExcl := "[maldrek]\nprofile = \"standard\"\n[maldrek.projectless]\nexclude_paths = [" + `"` + filepath.ToSlash(excluded) + `"` + "]\n"
		writeUserCfg(t, home, ucWithExcl)

		for name, dir := range map[string]string{"global": globalRepo, "excluded": excluded} {
			localPath := filepath.Join(dir, config.LocalConfigFilename)
			if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			_ = cli.RunWithProgram("maldrek", []string{"config", dir, "--home", home, "--json"}, &stdout, &stderr)
			got, err := os.ReadFile(localPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != origLocal {
				t.Errorf("%s dir stray .maldrek.local.toml was unexpectedly modified:\n%s", name, string(got))
			}
			stateDir, err := config.ExternalStateDir(dir, config.ResolveOptions{HomeDir: home})
			if err == nil {
				sentinel := filepath.Join(stateDir, "local-config-migrated-v3.json")
				if _, lerr := os.Lstat(sentinel); !os.IsNotExist(lerr) {
					t.Errorf("%s dir unexpectedly created sentinel %s", name, sentinel)
				}
			}
		}
	})

	// 4. End-to-end sync migrates user config AND reports .maldrek.local.toml in legacy_migrations matching --dry-run.
	t.Run("sync_user_heal_and_local_parity", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		ucPath := writeUserCfg(t, home, origUC)
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\nharnesses = [\"claude\"]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		localPath := filepath.Join(repo, config.LocalConfigFilename)
		if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
			t.Fatal(err)
		}

		// Dry-run reports .maldrek.local.toml without modifying it.
		var dryOut, dryErr bytes.Buffer
		if code := cli.RunWithProgram("maldrek", []string{"sync", repo, "--dry-run", "--json"}, &dryOut, &dryErr); code != 0 {
			t.Fatalf("sync --dry-run failed (%d): %s %s", code, dryOut.String(), dryErr.String())
		}
		var dryPayload map[string]any
		if err := json.Unmarshal(dryOut.Bytes(), &dryPayload); err != nil {
			t.Fatalf("sync --dry-run invalid JSON: %v\n%s", err, dryOut.String())
		}
		findLocalMig := func(payload map[string]any) string {
			migs, _ := payload["legacy_migrations"].([]any)
			for _, m := range migs {
				mm, _ := m.(map[string]any)
				if mm["source"] == config.LocalConfigFilename {
					act, _ := mm["action"].(string)
					return act
				}
			}
			return ""
		}
		if act := findLocalMig(dryPayload); act != "would_migrate" {
			t.Fatalf("sync --dry-run legacy_migrations action for %s = %q, want %q (payload=%v)", config.LocalConfigFilename, act, "would_migrate", dryPayload["legacy_migrations"])
		}
		if got, _ := os.ReadFile(localPath); string(got) != origLocal {
			t.Fatalf("sync --dry-run modified .maldrek.local.toml")
		}

		// Live sync migrates user config AND reports .maldrek.local.toml in legacy_migrations.
		var liveOut, liveErr bytes.Buffer
		if code := cli.RunWithProgram("maldrek", []string{"sync", repo, "--json"}, &liveOut, &liveErr); code != 0 {
			t.Fatalf("sync failed (%d): %s %s", code, liveOut.String(), liveErr.String())
		}
		var livePayload map[string]any
		if err := json.Unmarshal(liveOut.Bytes(), &livePayload); err != nil {
			t.Fatalf("sync invalid JSON: %v\n%s", err, liveOut.String())
		}
		if act := findLocalMig(livePayload); act != "migrated" {
			t.Errorf("sync legacy_migrations action for %s = %q, want %q (payload=%v)", config.LocalConfigFilename, act, "migrated", livePayload["legacy_migrations"])
		}
		gotUC, err := os.ReadFile(ucPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(gotUC), "#:schema "+config.SchemaURLUser+"\n") || strings.Contains(string(gotUC), "allow_overnight_loops") {
			t.Errorf("sync did not auto-migrate user config.toml:\n%s", string(gotUC))
		}
		gotLocal, err := os.ReadFile(localPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(gotLocal), "#:schema "+config.SchemaURLLocal+"\n") || strings.Contains(string(gotLocal), "allow_overnight_loops") {
			t.Errorf("sync did not migrate .maldrek.local.toml:\n%s", string(gotLocal))
		}
	})
}
