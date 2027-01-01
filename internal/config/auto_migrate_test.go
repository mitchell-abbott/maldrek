package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
)

func TestEnsureSchemaDirective(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		in          string
		url         string
		want        string
		wantChanged bool
	}{
		{
			name:        "prepend_above_comment_lf",
			in:          "# Managed by maldrek\n[maldrek]\nprofile = \"standard\"\n",
			url:         config.SchemaURLProject,
			want:        "#:schema " + config.SchemaURLProject + "\n# Managed by maldrek\n[maldrek]\nprofile = \"standard\"\n",
			wantChanged: true,
		},
		{
			name:        "prepend_above_table_with_blank_line",
			in:          "[maldrek]\nprofile = \"standard\"\n",
			url:         config.SchemaURLProject,
			want:        "#:schema " + config.SchemaURLProject + "\n\n[maldrek]\nprofile = \"standard\"\n",
			wantChanged: true,
		},
		{
			name:        "preserve_bom_and_crlf",
			in:          "\xef\xbb\xbf# Header\r\n[maldrek]\r\nprofile = \"strict\"\r\n",
			url:         config.SchemaURLProject,
			want:        "\xef\xbb\xbf#:schema " + config.SchemaURLProject + "\r\n# Header\r\n[maldrek]\r\nprofile = \"strict\"\r\n",
			wantChanged: true,
		},
		{
			name:        "idempotent_when_matching",
			in:          "#:schema " + config.SchemaURLProject + "\n[maldrek]\nprofile = \"standard\"\n",
			url:         config.SchemaURLProject,
			want:        "#:schema " + config.SchemaURLProject + "\n[maldrek]\nprofile = \"standard\"\n",
			wantChanged: false,
		},
		{
			name:        "replaces_old_maldrek_schema_url",
			in:          "#:schema https://maldrek.dev/schemas/v2/maldrek.schema.json\n[maldrek]\nprofile = \"standard\"\n",
			url:         config.SchemaURLProject,
			want:        "#:schema " + config.SchemaURLProject + "\n[maldrek]\nprofile = \"standard\"\n",
			wantChanged: true,
		},
		{
			name:        "replaces_legacy_stewardkit_schema_url",
			in:          "#:schema https://stewardkit.dev/schemas/v2/maldrek.schema.json\r\n[maldrek]\r\n",
			url:         config.SchemaURLProject,
			want:        "#:schema " + config.SchemaURLProject + "\r\n[maldrek]\r\n",
			wantChanged: true,
		},
		{
			name:        "preserves_custom_non_maldrek_schema",
			in:          "#:schema https://example.com/custom.schema.json\n[maldrek]\nprofile = \"standard\"\n",
			url:         config.SchemaURLProject,
			want:        "#:schema https://example.com/custom.schema.json\n[maldrek]\nprofile = \"standard\"\n",
			wantChanged: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, changed := config.EnsureSchemaDirective(tc.in, tc.url)
			if changed != tc.wantChanged {
				t.Errorf("changed = %v, want %v", changed, tc.wantChanged)
			}
			if got != tc.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestMigrateConfigTOMLRetiredKeysAndAuditModes(t *testing.T) {
	t.Parallel()

	t.Run("project_standalone_crlf_comments_and_audit_absent", func(t *testing.T) {
		t.Parallel()
		in := "\xef\xbb\xbf# Keep header\r\n" +
			"[maldrek]\r\n" +
			"schema_version = 1\r\n" +
			"profile = \"strict\"\r\n" +
			"skills_mode = \"global\"\r\n" +
			"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\r\n" +
			"\r\n" +
			"[maldrek.hygiene]\r\n" +
			"min_free_disk_gb = 8.0\r\n" +
			"allow_overnight_loops = true\r\n" +
			"\r\n" +
			"[maldrek.bar]\r\n" +
			"security_audit = false # keep inline\r\n" +
			"performance_audit = true\r\n"

		res, err := config.MigrateProjectConfigTOML(in, config.ConfigFilename)
		if err != nil {
			t.Fatalf("MigrateProjectConfigTOML: %v", err)
		}
		if res.Action != "updated" {
			t.Fatalf("action = %q, want updated", res.Action)
		}
		wantPrefix := "\xef\xbb\xbf#:schema " + config.SchemaURLProject + "\r\n# Keep header\r\n"
		if !strings.HasPrefix(res.Content, wantPrefix) {
			t.Errorf("missing BOM/CRLF/#:schema prefix:\n%q", res.Content)
		}
		for _, gone := range []string{"schema_version", "skills_mode", "recommended_specialist_catalog", "allow_overnight_loops", "security_audit = false", "performance_audit = true"} {
			if strings.Contains(res.Content, gone) {
				t.Errorf("expected %q to be migrated away:\n%s", gone, res.Content)
			}
		}
		if !strings.Contains(res.Content, `security_audit_mode = "off" # keep inline`+"\r\n") {
			t.Errorf("expected in-place security_audit_mode migration preserving inline comment:\n%q", res.Content)
		}
		if res.Config == nil || res.Config.Bar.SecurityAuditMode != "off" {
			t.Errorf("expected validated SecurityAuditMode=off, got %+v", res.Config)
		}

		// Idempotent second pass.
		res2, err := config.MigrateProjectConfigTOML(res.Content, config.ConfigFilename)
		if err != nil || res2.Action != "unchanged" || res2.Content != res.Content {
			t.Errorf("expected idempotent second run, got action=%q err=%v", res2.Action, err)
		}
	})

	t.Run("bar_audit_false_with_auto_always_off", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			barLines string
			wantMode string
		}{
			{
				name:     "with_auto_rewrites_to_off",
				barLines: "security_audit = false\nsecurity_audit_mode = \"auto\"\n",
				wantMode: "off",
			},
			{
				name:     "with_always_keeps_always",
				barLines: "security_audit = false\nsecurity_audit_mode = \"always\"\n",
				wantMode: "always",
			},
			{
				name:     "with_off_keeps_off",
				barLines: "security_audit = false\nsecurity_audit_mode = \"off\"\n",
				wantMode: "off",
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				in := "[maldrek]\nprofile = \"standard\"\n\n[maldrek.bar]\n" + tc.barLines
				res, err := config.MigrateProjectConfigTOML(in, config.ConfigFilename)
				if err != nil {
					t.Fatalf("MigrateProjectConfigTOML(%s): %v", tc.name, err)
				}
				if res.Config == nil || res.Config.Bar.SecurityAuditMode != tc.wantMode {
					t.Errorf("SecurityAuditMode = %v, want %q\n%s", res.Config, tc.wantMode, res.Content)
				}
				if strings.Contains(res.Content, "security_audit =") {
					t.Errorf("retired bool not stripped:\n%s", res.Content)
				}
			})
		}
	})

	t.Run("local_prunes_empty_hygiene_and_bar_tables", func(t *testing.T) {
		t.Parallel()
		in := "[maldrek]\n" +
			"orchestration_mode = \"single-agent\"\n" +
			"\n" +
			"[maldrek.hygiene]\n" +
			"allow_overnight_loops = true\n" +
			"\n" +
			"[maldrek.bar]\n" +
			"performance_audit = true\n"

		res, err := config.MigrateLocalConfigTOML(in, config.LocalConfigFilename)
		if err != nil {
			t.Fatalf("MigrateLocalConfigTOML: %v", err)
		}
		if res.Action != "updated" {
			t.Fatalf("action = %q, want updated", res.Action)
		}
		if !strings.HasPrefix(res.Content, "#:schema "+config.SchemaURLLocal+"\n") {
			t.Errorf("missing local #:schema directive:\n%s", res.Content)
		}
		if strings.Contains(res.Content, "[maldrek.hygiene]") || strings.Contains(res.Content, "[maldrek.bar]") {
			t.Errorf("expected empty tables to be pruned:\n%s", res.Content)
		}
		res2, err := config.MigrateLocalConfigTOML(res.Content, config.LocalConfigFilename)
		if err != nil || res2.Action != "unchanged" {
			t.Errorf("local migration not idempotent: action=%q err=%v", res2.Action, err)
		}
	})

	t.Run("dotted_and_inline_tables", func(t *testing.T) {
		t.Parallel()
		dotted := "maldrek.schema_version = 1\n" +
			"maldrek.profile = \"standard\"\n" +
			"maldrek.skills_mode = \"global\"\n" +
			"maldrek.bar.security_audit = false\n"
		resDot, err := config.MigrateProjectConfigTOML(dotted, config.ConfigFilename)
		if err != nil {
			t.Fatalf("dotted MigrateProjectConfigTOML: %v", err)
		}
		if resDot.Config == nil || resDot.Config.Bar.SecurityAuditMode != "off" {
			t.Errorf("dotted migration failed: %+v\n%s", resDot.Config, resDot.Content)
		}
		if strings.Contains(resDot.Content, "schema_version") || strings.Contains(resDot.Content, "skills_mode") || strings.Contains(resDot.Content, "security_audit =") {
			t.Errorf("dotted retired keys left behind:\n%s", resDot.Content)
		}

		inline := "[maldrek]\nprofile = \"standard\"\nhygiene = { allow_overnight_loops = true }\nbar = { security_audit = false, performance_audit = true }\n"
		resInline, err := config.MigrateProjectConfigTOML(inline, config.ConfigFilename)
		if err != nil {
			t.Fatalf("inline MigrateProjectConfigTOML: %v", err)
		}
		if !strings.Contains(resInline.Content, "hygiene = {}") {
			t.Errorf("expected empty inline hygiene table to become {}:\n%s", resInline.Content)
		}
		if !strings.Contains(resInline.Content, `bar = { security_audit_mode = "off" }`) {
			t.Errorf("expected inline bar table rewrite:\n%s", resInline.Content)
		}
	})
}

func TestSilentRetiredKeyLoadingAndForwardCompat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	repo := t.TempDir()
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config")}

	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o700); err != nil {
		t.Fatal(err)
	}
	userTOML := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n[maldrek.bar]\nsecurity_audit = false\n"
	if err := os.WriteFile(ucPath, []byte(userTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	sharedTOML := "[maldrek]\nschema_version = 1\nprofile = \"strict\"\nskills_mode = \"global\"\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = false\n[maldrek.bar]\nperformance_audit = true\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(sharedTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	localTOML := "[maldrek]\nschema_version = 1\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n[maldrek.bar]\nperformance_audit = false\n"
	if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatalf("ResolveWithSources with retired keys: %v", err)
	}
	if len(res.Config.ConfigWarnings) != 0 {
		t.Errorf("expected zero load-time warnings for retired keys, got %v", res.Config.ConfigWarnings)
	}
	if res.Config.Bar.SecurityAuditMode != "off" || res.Config.Bar.PerformanceAuditMode != "off" {
		t.Errorf("expected retired false audit bools translated to off, got sec=%q perf=%q",
			res.Config.Bar.SecurityAuditMode, res.Config.Bar.PerformanceAuditMode)
	}

	// Genuine unknown key still fails closed.
	badRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRepo, config.ConfigFilename), []byte("[maldrek]\ntotally_unknown_key = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, badErr := config.Load(ctx, badRepo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux"})
	var cfgErr *config.ConfigError
	if !errors.As(badErr, &cfgErr) {
		t.Fatalf("expected *ConfigError for unknown key, got %v", badErr)
	}

	// schema_version = 2 still activates forward-compat unknown-key warning.
	futRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(futRepo, config.ConfigFilename), []byte("[maldrek]\nschema_version = 2\nprofile = \"standard\"\nfuture_key = 123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	futCfg, err := config.Load(ctx, futRepo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux", DisableUser: true})
	if err != nil {
		t.Fatalf("expected forward-compat load for schema_version=2, got %v", err)
	}
	if len(futCfg.ConfigWarnings) == 0 {
		t.Errorf("expected forward-compat warning for schema_version=2")
	}
}

func TestMigrateUserConfigOnUpgradeAndAutoMigratePersonalConfigs(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	env := map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
	}
	rOpts := config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"}

	// 1. Absent user config returns Action="absent" and never creates a file.
	absRes, err := config.MigrateUserConfigOnUpgrade(rOpts, false)
	if err != nil || absRes.Action != "absent" {
		t.Fatalf("expected absent, got res=%+v err=%v", absRes, err)
	}

	// 2. AutoMigratePersonalConfigs migrates user + local, leaves shared .maldrek.toml untouched.
	ucPath, err := config.UserConfigPath(rOpts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o700); err != nil {
		t.Fatal(err)
	}
	origUser := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\nrecommended_specialist_catalog = \"\"\n[maldrek.hygiene]\nallow_overnight_loops = true\n"
	if err := os.WriteFile(ucPath, []byte(origUser), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	origShared := "[maldrek]\nschema_version = 1\nprofile = \"strict\"\nskills_mode = \"global\"\n"
	sharedPath := filepath.Join(repo, config.ConfigFilename)
	if err := os.WriteFile(sharedPath, []byte(origShared), 0o644); err != nil {
		t.Fatal(err)
	}
	origLocal := "[maldrek]\norchestration_mode = \"single-agent\"\n[maldrek.bar]\nsecurity_audit = false\n"
	localPath := filepath.Join(repo, config.LocalConfigFilename)
	if err := os.WriteFile(localPath, []byte(origLocal), 0o600); err != nil {
		t.Fatal(err)
	}

	config.AutoMigratePersonalConfigs(config.AutoMigrateOptions{
		ResolveOptions: rOpts,
		RepoRoot:       repo,
	})

	// Shared .maldrek.toml must be untouched!
	gotShared, err := os.ReadFile(sharedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotShared) != origShared {
		t.Errorf("AutoMigratePersonalConfigs must never touch .maldrek.toml, got:\n%s", string(gotShared))
	}

	// User config migrated and has #:schema.
	gotUser, err := os.ReadFile(ucPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(gotUser), "#:schema "+config.SchemaURLUser+"\n") || strings.Contains(string(gotUser), "allow_overnight_loops") {
		t.Errorf("user config not migrated properly:\n%s", string(gotUser))
	}

	// Local config migrated and has #:schema.
	gotLocal, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(gotLocal), "#:schema "+config.SchemaURLLocal+"\n") || !strings.Contains(string(gotLocal), `security_audit_mode = "off"`) {
		t.Errorf("local config not migrated properly:\n%s", string(gotLocal))
	}

	// Sentinels written with 0600.
	stateRoot, err := config.ExternalStateRoot(rOpts)
	if err != nil {
		t.Fatal(err)
	}
	userSent := filepath.Join(stateRoot, "config-migrated-v3.json")
	if _, err := os.Stat(userSent); err != nil {
		t.Errorf("expected user sentinel %s: %v", userSent, err)
	}
	stateDir, err := config.ExternalStateDir(repo, rOpts)
	if err != nil {
		t.Fatal(err)
	}
	localSent := filepath.Join(stateDir, "local-config-migrated-v3.json")
	if _, err := os.Stat(localSent); err != nil {
		t.Errorf("expected local sentinel %s: %v", localSent, err)
	}

	// Corrupt sentinel recovers gracefully.
	if err := os.WriteFile(userSent, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	config.AutoMigratePersonalConfigs(config.AutoMigrateOptions{
		ResolveOptions: rOpts,
		RepoRoot:       repo,
	})
	sentBytes, err := os.ReadFile(userSent)
	if err != nil || !strings.Contains(string(sentBytes), `"revision":1`) {
		t.Errorf("expected corrupt sentinel to be rewritten, got %q err=%v", string(sentBytes), err)
	}

	// 3. Symlinked user config is skipped cleanly.
	symHome := t.TempDir()
	symEnv := map[string]string{
		"HOME":            symHome,
		"XDG_CONFIG_HOME": filepath.Join(symHome, ".config"),
		"XDG_STATE_HOME":  filepath.Join(symHome, ".local", "state"),
	}
	symOpts := config.ResolveOptions{HomeDir: symHome, Env: symEnv, Platform: "linux"}
	symUC, err := config.UserConfigPath(symOpts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(symUC), 0o700); err != nil {
		t.Fatal(err)
	}
	realTarget := filepath.Join(t.TempDir(), "dotfiles-config.toml")
	if err := os.WriteFile(realTarget, []byte("[maldrek]\nschema_version = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, symUC); err != nil {
		t.Fatal(err)
	}
	symRes, err := config.MigrateUserConfigOnUpgrade(symOpts, false)
	if err != nil || symRes.Action != "skipped" {
		t.Errorf("expected symlink skip, got res=%+v err=%v", symRes, err)
	}
}
