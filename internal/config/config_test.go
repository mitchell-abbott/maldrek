package config_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func intPtr(i int) *int       { return &i }

func TestDefaultConfigForProfiles(t *testing.T) {
	t.Parallel()

	cases := []struct {
		profile      string
		orch         string
		reqSpec      bool
		delivery     string
		parity       bool
		noTestFigs   bool
		maxFollowups int
	}{
		{"light", "auto", false, "direct-merge", false, false, 0},
		{"standard", "auto", false, "pull-request", false, true, 0},
		{"strict", "subagents", true, "pull-request", true, true, 2},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.profile, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.DefaultConfigForProfile(tc.profile)
			if err != nil {
				t.Fatalf("DefaultConfigForProfile(%q) failed: %v", tc.profile, err)
			}
			if cfg.OrchestrationMode != tc.orch {
				t.Errorf("OrchestrationMode = %q, want %q", cfg.OrchestrationMode, tc.orch)
			}
			if cfg.RequireSpecialistSkills != tc.reqSpec {
				t.Errorf("RequireSpecialistSkills = %v, want %v", cfg.RequireSpecialistSkills, tc.reqSpec)
			}
			if cfg.Git.DeliveryMode != tc.delivery {
				t.Errorf("Git.DeliveryMode = %q, want %q", cfg.Git.DeliveryMode, tc.delivery)
			}
			if cfg.Git.MergeStrategy != "squash" {
				t.Errorf("Git.MergeStrategy = %q, want squash", cfg.Git.MergeStrategy)
			}
			if cfg.Git.PushPolicy != config.DefaultGitPushPolicy {
				t.Errorf("Git.PushPolicy = %q, want %q", cfg.Git.PushPolicy, config.DefaultGitPushPolicy)
			}
			if cfg.Bar.RequireTestsDocParity != tc.parity {
				t.Errorf("Bar.RequireTestsDocParity = %v, want %v", cfg.Bar.RequireTestsDocParity, tc.parity)
			}
			if cfg.Bar.NoTestFiguresInDocs != tc.noTestFigs {
				t.Errorf("Bar.NoTestFiguresInDocs = %v, want %v", cfg.Bar.NoTestFiguresInDocs, tc.noTestFigs)
			}
			if cfg.Hygiene.MaxFollowupsBeforeCheckin != tc.maxFollowups {
				t.Errorf("MaxFollowupsBeforeCheckin = %d, want %d", cfg.Hygiene.MaxFollowupsBeforeCheckin, tc.maxFollowups)
			}
			if cfg.Bar.SecurityAuditMode != config.DefaultAuditMode {
				t.Errorf("Bar.SecurityAuditMode = %q, want %q", cfg.Bar.SecurityAuditMode, config.DefaultAuditMode)
			}
			if cfg.Bar.PerformanceAuditMode != config.DefaultAuditMode {
				t.Errorf("Bar.PerformanceAuditMode = %q, want %q", cfg.Bar.PerformanceAuditMode, config.DefaultAuditMode)
			}
		})
	}

	if _, err := config.DefaultConfigForProfile("unknown"); err == nil {
		t.Fatal("expected error for unknown profile")
	}
}

func TestProjectModeExplicitFalsyAndDerivedDefaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	home := t.TempDir()

	tomlContent := `
[maldrek]
profile = "strict"
harnesses = ["claude", "codex"]

[maldrek.hygiene]
min_free_disk_gb = 0

[maldrek.bar]
security_audit = false
performance_audit = false
protected_files = []

[maldrek.docs]
intent = "docs/decisions"
findings = ""
nits_dir = ""

[maldrek.tests]
roots = ["."]
check_doc_readers = false
command = ["go", "test", "./..."]
`
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(tomlContent), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources failed: %v", err)
	}
	cfg := res.Config
	if cfg.Mode != config.ModeProject {
		t.Fatalf("Mode = %q, want %q", cfg.Mode, config.ModeProject)
	}
	if cfg.Hygiene.MinFreeDiskGB != 0 {
		t.Errorf("MinFreeDiskGB = %v, want 0", cfg.Hygiene.MinFreeDiskGB)
	}
	if res.Sources["hygiene.min_free_disk_gb"] != "shared" {
		t.Errorf("source(min_free_disk_gb) = %q, want shared", res.Sources["hygiene.min_free_disk_gb"])
	}
	if cfg.Bar.SecurityAuditMode != "off" || cfg.Bar.PerformanceAuditMode != "off" {
		t.Errorf("expected retired false security/performance audit to translate to off, got sec=%q perf=%q", cfg.Bar.SecurityAuditMode, cfg.Bar.PerformanceAuditMode)
	}
	if len(cfg.ConfigWarnings) != 0 {
		t.Errorf("expected zero load-time warnings for retired keys, got %v", cfg.ConfigWarnings)
	}
	if len(cfg.Bar.ProtectedFiles) != 0 {
		t.Errorf("expected explicit empty protected_files, got %v", cfg.Bar.ProtectedFiles)
	}
	if res.Sources["bar.protected_files"] != "shared" {
		t.Errorf("source(bar.protected_files) = %q, want shared", res.Sources["bar.protected_files"])
	}
	// When docs.findings and docs.nits_dir are both "", default exempt_review_files is empty.
	if len(cfg.Bar.ExemptReviewFiles) != 0 {
		t.Errorf("expected derived empty exempt_review_files, got %v", cfg.Bar.ExemptReviewFiles)
	}
	if res.Sources["bar.exempt_review_files"] != "default" {
		t.Errorf("source(bar.exempt_review_files) = %q, want default", res.Sources["bar.exempt_review_files"])
	}
	if cfg.Docs.Findings != "" || cfg.Docs.NitsDir != "" {
		t.Errorf("expected empty findings/nits_dir, got %q / %q", cfg.Docs.Findings, cfg.Docs.NitsDir)
	}
	if !slices.Equal(cfg.Tests.Roots, []string{"."}) {
		t.Errorf("Tests.Roots = %v, want [\".\"]", cfg.Tests.Roots)
	}
	if cfg.Tests.CheckDocReaders {
		t.Errorf("Tests.CheckDocReaders = true, want false")
	}
	if !slices.Equal(cfg.Tests.Command, []string{"go", "test", "./..."}) {
		t.Errorf("Tests.Command = %v", cfg.Tests.Command)
	}
}

func TestLocalOverrideAllowlistAndLockout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("all 8 allowlisted keys accepted", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()

		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		localTOML := `
[maldrek]
orchestration_mode = "single-agent"
recommended_specialist_catalog = ""

[maldrek.git]
push_policy = "every-commit"

[maldrek.docs]
timezone = "UTC"
clock_format = "24h"

[maldrek.hygiene]
min_free_disk_gb = 12
disk_check_path = "/tmp"
allow_overnight_loops = true
`
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localTOML), 0o644); err != nil {
			t.Fatal(err)
		}

		res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ResolveWithSources failed: %v", err)
		}
		cfg := res.Config
		wantApplied := []string{
			"orchestration_mode",
			"git.push_policy",
			"docs.timezone",
			"docs.clock_format",
			"hygiene.min_free_disk_gb",
			"hygiene.disk_check_path",
		}
		if !slices.Equal(cfg.LocalOverrides, wantApplied) {
			t.Fatalf("LocalOverrides = %v, want %v", cfg.LocalOverrides, wantApplied)
		}
		for _, key := range wantApplied {
			if res.Sources[key] != "local" {
				t.Errorf("Sources[%q] = %q, want local", key, res.Sources[key])
			}
		}
		if cfg.OrchestrationMode != "single-agent" {
			t.Errorf("unexpected maldrek local override: %q", cfg.OrchestrationMode)
		}
		if cfg.Git.PushPolicy != "every-commit" {
			t.Errorf("Git.PushPolicy = %q, want every-commit", cfg.Git.PushPolicy)
		}
		if cfg.Docs.Timezone != "UTC" || cfg.Docs.ClockFormat != "24h" {
			t.Errorf("unexpected docs local overrides: %q / %q", cfg.Docs.Timezone, cfg.Docs.ClockFormat)
		}
		if cfg.Hygiene.MinFreeDiskGB != 12.0 || cfg.Hygiene.DiskCheckPath != "/tmp" {
			t.Errorf("unexpected hygiene local overrides: %+v", cfg.Hygiene)
		}
		if len(cfg.ConfigWarnings) != 0 {
			t.Errorf("expected zero warnings for retired local keys, got %v", cfg.ConfigWarnings)
		}
	})

	lockedCases := []struct {
		name      string
		localTOML string
		wantErr   string
	}{
		{
			name:      "rejects profile",
			localTOML: "[maldrek]\nprofile = \"light\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects git.default_branch",
			localTOML: "[maldrek.git]\ndefault_branch = \"develop\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects git.delivery_mode",
			localTOML: "[maldrek.git]\ndelivery_mode = \"direct-merge\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects git.merge_strategy",
			localTOML: "[maldrek.git]\nmerge_strategy = \"squash\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects git.blocked_staged_globs",
			localTOML: "[maldrek.git]\nblocked_staged_globs = []\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects unknown git key",
			localTOML: "[maldrek.git]\nbogus_git_key = true\n",
			wantErr:   "unknown [maldrek.git] key",
		},
		{
			name:      "rejects invalid git.push_policy",
			localTOML: "[maldrek.git]\npush_policy = \"never\"\n",
			wantErr:   "git.push_policy must be one of",
		},
		{
			name:      "rejects tests table",
			localTOML: "[maldrek.tests]\ncheck_doc_readers = false\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects docs.intent",
			localTOML: "[maldrek.docs]\nintent = \"README.md\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects bar.protected_files",
			localTOML: "[maldrek.bar]\nprotected_files = []\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects bar.security_audit_paths",
			localTOML: "[maldrek.bar]\nsecurity_audit_paths = [\"cmd/**\"]\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects specialists.storage",
			localTOML: "[maldrek.specialists]\nstorage = \"repo\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects specialists.repo_dir",
			localTOML: "[maldrek.specialists]\nrepo_dir = \".custom\"\n",
			wantErr:   "locked to shared",
		},
		{
			name:      "rejects unknown key",
			localTOML: "[maldrek]\nbogus_key = true\n",
			wantErr:   "unknown [maldrek] key",
		},
	}

	for _, tc := range lockedCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(tc.localTOML), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("expected *ConfigError, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestGlobalAndExcludedModesAndUserConfigPrecedence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	excludedDir := filepath.Join(home, "scratch-excl")
	globalRepo := filepath.Join(home, "work", "global-repo")
	projectRepo := filepath.Join(home, "work", "project-repo")
	for _, d := range []string{excludedDir, globalRepo, projectRepo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	opts := config.DefaultUserConfigInitOptions()
	opts.Profile = "light"
	opts.OrchestrationMode = strPtr("single-agent")
	opts.RequireSpecialistSkills = boolPtr(true)
	opts.DeliveryMode = strPtr("pull-request")
	opts.SecurityAuditMode = strPtr("off")
	opts.PerformanceAuditMode = strPtr("off")
	opts.Timezone = "America/New_York"
	opts.ClockFormat = "24h"
	opts.MinFreeDiskGB = 8.5
	opts.StateMode = "external"
	opts.ExcludePaths = []string{"~/scratch-excl"}
	if _, err := config.WriteUserConfig(ucPath, opts); err != nil {
		t.Fatalf("WriteUserConfig failed: %v", err)
	}

	// 1. Global Mode: receives full user config overrides + empty protected/exempt files (CFG-4).
	gRes, err := config.ResolveWithSources(ctx, globalRepo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("Global mode load failed: %v", err)
	}
	gCfg := gRes.Config
	if gCfg.Mode != config.ModeGlobal {
		t.Fatalf("Mode = %q, want global", gCfg.Mode)
	}
	if gCfg.Profile != "light" || gCfg.OrchestrationMode != "single-agent" || !gCfg.RequireSpecialistSkills {
		t.Errorf("unexpected global config: profile=%q orch=%q req=%v", gCfg.Profile, gCfg.OrchestrationMode, gCfg.RequireSpecialistSkills)
	}
	if gCfg.Bar.SecurityAuditMode != "off" || gCfg.Bar.PerformanceAuditMode != "off" {
		t.Errorf("expected Global Mode bar.security_audit_mode/performance_audit_mode from user config = off, got %q / %q", gCfg.Bar.SecurityAuditMode, gCfg.Bar.PerformanceAuditMode)
	}
	if len(gCfg.Bar.ProtectedFiles) != 0 || len(gCfg.Bar.ExemptReviewFiles) != 0 {
		t.Errorf("CFG-4 violation: Global Mode BarConfig must default ProtectedFiles/ExemptReviewFiles to [], got %v / %v",
			gCfg.Bar.ProtectedFiles, gCfg.Bar.ExemptReviewFiles)
	}
	if gCfg.Projectless.StateMode != "external" {
		t.Errorf("StateMode = %q, want external", gCfg.Projectless.StateMode)
	}
	if gRes.GitContext == nil || gRes.GitContext.IsGitRepo || gRes.GitContext.InferredDefaultBranch != "main" {
		t.Errorf("Global Mode GitContext = %+v, want &{IsGitRepo:false InferredDefaultBranch:main}", gRes.GitContext)
	}

	// 2. Excluded Mode: directory under projectless.exclude_paths.
	eRes, err := config.ResolveWithSources(ctx, excludedDir, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("Excluded mode load failed: %v", err)
	}
	if eRes.Config.Mode != config.ModeExcluded {
		t.Fatalf("Mode = %q, want excluded", eRes.Config.Mode)
	}
	if eRes.GitContext == nil || eRes.GitContext.IsGitRepo || eRes.GitContext.InferredDefaultBranch != "main" {
		t.Errorf("Excluded Mode GitContext = %+v, want &{IsGitRepo:false InferredDefaultBranch:main}", eRes.GitContext)
	}

	t.Run("ModeExcluded ignores invalid, symlinked, and locked local config", func(t *testing.T) {
		t.Parallel()
		// 2a. Invalid TOML in .maldrek.local.toml must never be parsed in Excluded Mode.
		invalidDir := filepath.Join(excludedDir, "invalid-local")
		if err := os.MkdirAll(invalidDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(invalidDir, config.LocalConfigFilename), []byte("this is = [broken toml\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		resInvalid, err := config.ResolveWithSources(ctx, invalidDir, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Excluded mode with invalid local config failed: %v", err)
		}
		if resInvalid.Config.Mode != config.ModeExcluded || len(resInvalid.Config.LocalOverrides) != 0 {
			t.Errorf("invalid local in excluded dir: mode=%q localOverrides=%v, want excluded and empty",
				resInvalid.Config.Mode, resInvalid.Config.LocalOverrides)
		}

		// 2b. Symlinked .maldrek.local.toml pointing outside must not trigger symlink error.
		symDir := filepath.Join(excludedDir, "symlink-local")
		if err := os.MkdirAll(symDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideLocal := filepath.Join(t.TempDir(), "outside.toml")
		if err := os.WriteFile(outsideLocal, []byte("[maldrek]\norchestration_mode = \"subagents\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideLocal, filepath.Join(symDir, config.LocalConfigFilename)); err == nil {
			resSym, err := config.ResolveWithSources(ctx, symDir, config.LoadOptions{HomeDir: home})
			if err != nil {
				t.Fatalf("Excluded mode with symlinked local config failed: %v", err)
			}
			if resSym.Config.Mode != config.ModeExcluded || len(resSym.Config.LocalOverrides) != 0 {
				t.Errorf("symlinked local in excluded dir: mode=%q localOverrides=%v, want excluded and empty",
					resSym.Config.Mode, resSym.Config.LocalOverrides)
			}
		}

		// 2c. Unreadable (chmod 0000) .maldrek.local.toml must not fail when excluded.
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			lockedDir := filepath.Join(excludedDir, "locked-local")
			if err := os.MkdirAll(lockedDir, 0o755); err != nil {
				t.Fatal(err)
			}
			lockedFile := filepath.Join(lockedDir, config.LocalConfigFilename)
			if err := os.WriteFile(lockedFile, []byte("[maldrek]\norchestration_mode = \"subagents\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(lockedFile, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(lockedFile, 0o644) })

			resLocked, err := config.ResolveWithSources(ctx, lockedDir, config.LoadOptions{HomeDir: home})
			if err != nil {
				t.Fatalf("Excluded mode with unreadable local config failed: %v", err)
			}
			if resLocked.Config.Mode != config.ModeExcluded || len(resLocked.Config.LocalOverrides) != 0 {
				t.Errorf("locked local in excluded dir: mode=%q localOverrides=%v, want excluded and empty",
					resLocked.Config.Mode, resLocked.Config.LocalOverrides)
			}
		}
	})

	t.Run("SkipGitContext and ModeExcluded skip DetectGitContext", func(t *testing.T) {
		t.Parallel()
		makeGitRepoWithOriginTrunk := func(dir string) {
			t.Helper()
			for _, sub := range []string{
				filepath.Join(dir, ".git", "objects"),
				filepath.Join(dir, ".git", "refs", "heads"),
				filepath.Join(dir, ".git", "refs", "remotes", "origin"),
			} {
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/trunk\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "remotes", "origin", "HEAD"), []byte("ref: refs/remotes/origin/trunk\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		gitGlobalRepo := filepath.Join(home, "work", "global-git-repo")
		gitExcludedRepo := filepath.Join(excludedDir, "excluded-git-repo")
		makeGitRepoWithOriginTrunk(gitGlobalRepo)
		makeGitRepoWithOriginTrunk(gitExcludedRepo)

		// Sanity-check: without SkipGitContext, Global Mode resolves the git repo's
		// origin/HEAD ("trunk") when git is available on PATH.
		baselineRes, err := config.ResolveWithSources(ctx, gitGlobalRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Global baseline load failed: %v", err)
		}
		if _, lookErr := exec.LookPath("git"); lookErr == nil {
			if !baselineRes.GitContext.IsGitRepo || baselineRes.Config.Git.DefaultBranch != "trunk" {
				t.Fatalf("baseline Global Mode = (IsGitRepo=%v, DefaultBranch=%q), want (true, %q)",
					baselineRes.GitContext.IsGitRepo, baselineRes.Config.Git.DefaultBranch, "trunk")
			}
		}

		// SkipGitContext: true in Global Mode skips DetectGitContext and succeeds even with empty PATH.
		noPathEnv := map[string]string{"PATH": ""}
		skipRes, err := config.ResolveWithSources(ctx, gitGlobalRepo, config.LoadOptions{
			HomeDir:        home,
			Env:            noPathEnv,
			SkipGitContext: true,
		})
		if err != nil {
			t.Fatalf("Global mode with SkipGitContext failed: %v", err)
		}
		if skipRes.Config.Mode != config.ModeGlobal {
			t.Errorf("SkipGitContext Mode = %q, want %q", skipRes.Config.Mode, config.ModeGlobal)
		}
		if skipRes.Config.Git.DefaultBranch != "main" {
			t.Errorf("SkipGitContext DefaultBranch = %q, want %q", skipRes.Config.Git.DefaultBranch, "main")
		}
		if skipRes.GitContext == nil || skipRes.GitContext.IsGitRepo || skipRes.GitContext.InferredDefaultBranch != "main" {
			t.Errorf("SkipGitContext GitContext = %+v, want &{IsGitRepo:false InferredDefaultBranch:main}", skipRes.GitContext)
		}

		skipCfg, err := config.Load(ctx, gitGlobalRepo, config.LoadOptions{
			HomeDir:        home,
			Env:            noPathEnv,
			SkipGitContext: true,
		})
		if err != nil {
			t.Fatalf("config.Load with SkipGitContext failed: %v", err)
		}
		if skipCfg.Mode != config.ModeGlobal || skipCfg.Git.DefaultBranch != "main" {
			t.Errorf("config.Load SkipGitContext = (mode=%q, default_branch=%q), want (global, main)",
				skipCfg.Mode, skipCfg.Git.DefaultBranch)
		}

		// ModeExcluded always skips DetectGitContext even when SkipGitContext is false and PATH is empty.
		exclRes, err := config.ResolveWithSources(ctx, gitExcludedRepo, config.LoadOptions{
			HomeDir: home,
			Env:     noPathEnv,
		})
		if err != nil {
			t.Fatalf("Excluded mode on git repo failed: %v", err)
		}
		if exclRes.Config.Mode != config.ModeExcluded {
			t.Errorf("Excluded git repo Mode = %q, want %q", exclRes.Config.Mode, config.ModeExcluded)
		}
		if exclRes.Config.Git.DefaultBranch != "main" {
			t.Errorf("Excluded git repo DefaultBranch = %q, want %q", exclRes.Config.Git.DefaultBranch, "main")
		}
		if exclRes.GitContext == nil || exclRes.GitContext.IsGitRepo || exclRes.GitContext.InferredDefaultBranch != "main" {
			t.Errorf("Excluded git repo GitContext = %+v, want &{IsGitRepo:false InferredDefaultBranch:main}", exclRes.GitContext)
		}

		exclCfg, err := config.Load(ctx, gitExcludedRepo, config.LoadOptions{
			HomeDir: home,
			Env:     noPathEnv,
		})
		if err != nil {
			t.Fatalf("config.Load on excluded git repo failed: %v", err)
		}
		if exclCfg.Mode != config.ModeExcluded || exclCfg.Git.DefaultBranch != "main" {
			t.Errorf("config.Load ModeExcluded = (mode=%q, default_branch=%q), want (excluded, main)",
				exclCfg.Mode, exclCfg.Git.DefaultBranch)
		}
	})

	// 3. Project Mode: user config NEVER weakens profile, require_specialist_skills, bar.security_audit, bar.performance_audit,
	//    and only fills the 7 allowlisted keys where omitted in shared .maldrek.toml.
	projectTOML := `
[maldrek]
profile = "strict"
`
	if err := os.WriteFile(filepath.Join(projectRepo, config.ConfigFilename), []byte(projectTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	pRes, err := config.ResolveWithSources(ctx, projectRepo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("Project mode load failed: %v", err)
	}
	pCfg := pRes.Config
	if pCfg.Mode != config.ModeProject {
		t.Fatalf("Mode = %q, want project", pCfg.Mode)
	}
	if pRes.GitContext != nil {
		t.Errorf("Project Mode GitContext = %+v, want nil (deferred)", pRes.GitContext)
	}
	if pCfg.Profile != "strict" {
		t.Errorf("Profile = %q, want strict (user config must not weaken Project Mode)", pCfg.Profile)
	}
	// OD-1: Project Mode user fallback mirrors the 50-key local allowlist (including bar.security_audit_mode / bar.performance_audit_mode).
	if pCfg.Bar.SecurityAuditMode != "off" || pCfg.Bar.PerformanceAuditMode != "off" {
		t.Errorf("expected OD-1 user fallback for bar.security_audit_mode/bar.performance_audit_mode when omitted in shared")
	}
	if pRes.Sources["bar.security_audit_mode"] != "user" || pRes.Sources["bar.performance_audit_mode"] != "user" {
		t.Errorf("expected user provenance for bar.security_audit_mode/performance_audit_mode, got %q / %q",
			pRes.Sources["bar.security_audit_mode"], pRes.Sources["bar.performance_audit_mode"])
	}
	// 7 allowlisted keys omitted in shared fall back to user config:
	if pCfg.OrchestrationMode != "single-agent" || pRes.Sources["orchestration_mode"] != "user" {
		t.Errorf("orchestration_mode = %q (%q), want single-agent (user)", pCfg.OrchestrationMode, pRes.Sources["orchestration_mode"])
	}
	if pCfg.Docs.Timezone != "America/New_York" || pCfg.Docs.ClockFormat != "24h" {
		t.Errorf("docs user fallback failed: tz=%q cf=%q", pCfg.Docs.Timezone, pCfg.Docs.ClockFormat)
	}
	if pCfg.Hygiene.MinFreeDiskGB != 8.5 || pRes.Sources["hygiene.min_free_disk_gb"] != "user" {
		t.Errorf("min_free_disk_gb = %v (%q), want 8.5 (user)", pCfg.Hygiene.MinFreeDiskGB, pRes.Sources["hygiene.min_free_disk_gb"])
	}
	// Local override supersedes user override and removes key from UserOverrides.
	localTOML := "[maldrek.docs]\ntimezone = \"UTC\"\n"
	if err := os.WriteFile(filepath.Join(projectRepo, config.LocalConfigFilename), []byte(localTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	pRes2, err := config.ResolveWithSources(ctx, projectRepo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("Project+Local load failed: %v", err)
	}
	if pRes2.Config.Docs.Timezone != "UTC" || pRes2.Sources["docs.timezone"] != "local" {
		t.Errorf("local override did not beat user config: tz=%q src=%q", pRes2.Config.Docs.Timezone, pRes2.Sources["docs.timezone"])
	}
	if slices.Contains(pRes2.Config.UserOverrides, "docs.timezone") {
		t.Errorf("docs.timezone should be removed from UserOverrides when overridden locally: %v", pRes2.Config.UserOverrides)
	}

	t.Run("push_policy 4-layer precedence and invalid rejection", func(t *testing.T) {
		t.Parallel()
		ppHome := t.TempDir()
		ppGlobal := filepath.Join(ppHome, "global-pp")
		ppProj := filepath.Join(ppHome, "proj-pp")
		for _, d := range []string{ppGlobal, ppProj} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		ppUCPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: ppHome})
		if err != nil {
			t.Fatal(err)
		}
		ppOpts := config.DefaultUserConfigInitOptions()
		ppOpts.DeliveryMode = strPtr("direct-merge")
		ppOpts.PushPolicy = strPtr("every-commit")
		ppOpts.BlockedStagedGlobs = []string{".env", "*.custom-secret"}
		ppOpts.HasBlockedStagedGlobs = true
		if _, err := config.WriteUserConfig(ppUCPath, ppOpts); err != nil {
			t.Fatalf("WriteUserConfig(push_policy) failed: %v", err)
		}

		// Global Mode: applies user git.push_policy with source="user"
		gPP, err := config.ResolveWithSources(ctx, ppGlobal, config.LoadOptions{HomeDir: ppHome})
		if err != nil {
			t.Fatalf("Global mode push_policy load failed: %v", err)
		}
		if gPP.Config.Git.PushPolicy != "every-commit" || gPP.Sources["git.push_policy"] != "user" {
			t.Errorf("Global git.push_policy = %q (%q), want every-commit (user)", gPP.Config.Git.PushPolicy, gPP.Sources["git.push_policy"])
		}
		if !slices.Contains(gPP.Config.UserOverrides, "git.push_policy") {
			t.Errorf("Global UserOverrides missing git.push_policy: %v", gPP.Config.UserOverrides)
		}

		// Layer 2 (Project Mode): user git.push_policy applies as fallback when omitted in shared,
		// while user git.delivery_mode and git.blocked_staged_globs remain ignored!
		if err := os.WriteFile(filepath.Join(ppProj, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pLayer2, err := config.ResolveWithSources(ctx, ppProj, config.LoadOptions{HomeDir: ppHome})
		if err != nil {
			t.Fatalf("Project Layer 2 load failed: %v", err)
		}
		if pLayer2.Config.Git.PushPolicy != "every-commit" || pLayer2.Sources["git.push_policy"] != "user" {
			t.Errorf("Layer 2 git.push_policy = %q (%q), want every-commit (user)", pLayer2.Config.Git.PushPolicy, pLayer2.Sources["git.push_policy"])
		}
		if !slices.Contains(pLayer2.Config.UserOverrides, "git.push_policy") {
			t.Errorf("Layer 2 UserOverrides missing git.push_policy: %v", pLayer2.Config.UserOverrides)
		}
		if pLayer2.Config.Git.DeliveryMode != "pull-request" || pLayer2.Sources["git.delivery_mode"] != "profile" {
			t.Errorf("Project Mode must ignore user git.delivery_mode: got %q (%q), want pull-request (profile)",
				pLayer2.Config.Git.DeliveryMode, pLayer2.Sources["git.delivery_mode"])
		}
		if slices.Contains(pLayer2.Config.Git.BlockedStagedGlobs, "*.custom-secret") || pLayer2.Sources["git.blocked_staged_globs"] != "default" {
			t.Errorf("Project Mode must ignore user git.blocked_staged_globs: got %v (%q)",
				pLayer2.Config.Git.BlockedStagedGlobs, pLayer2.Sources["git.blocked_staged_globs"])
		}

		// Layer 3 (Project Mode): shared .maldrek.toml overrides user
		sharedTOML := "[maldrek]\nprofile = \"strict\"\n\n[maldrek.git]\npush_policy = \"on-delivery\"\n"
		if err := os.WriteFile(filepath.Join(ppProj, config.ConfigFilename), []byte(sharedTOML), 0o644); err != nil {
			t.Fatal(err)
		}
		pLayer3, err := config.ResolveWithSources(ctx, ppProj, config.LoadOptions{HomeDir: ppHome})
		if err != nil {
			t.Fatalf("Project Layer 3 load failed: %v", err)
		}
		if pLayer3.Config.Git.PushPolicy != "on-delivery" || pLayer3.Sources["git.push_policy"] != "shared" {
			t.Errorf("Layer 3 git.push_policy = %q (%q), want on-delivery (shared)", pLayer3.Config.Git.PushPolicy, pLayer3.Sources["git.push_policy"])
		}
		if slices.Contains(pLayer3.Config.UserOverrides, "git.push_policy") {
			t.Errorf("Layer 3 UserOverrides should not contain git.push_policy when shared sets it: %v", pLayer3.Config.UserOverrides)
		}

		// Layer 4 (Project Mode): .maldrek.local.toml overrides shared
		if err := os.WriteFile(filepath.Join(ppProj, config.LocalConfigFilename), []byte("[maldrek.git]\npush_policy = \"every-commit\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pLayer4, err := config.ResolveWithSources(ctx, ppProj, config.LoadOptions{HomeDir: ppHome})
		if err != nil {
			t.Fatalf("Project Layer 4 load failed: %v", err)
		}
		if pLayer4.Config.Git.PushPolicy != "every-commit" || pLayer4.Sources["git.push_policy"] != "local" {
			t.Errorf("Layer 4 git.push_policy = %q (%q), want every-commit (local)", pLayer4.Config.Git.PushPolicy, pLayer4.Sources["git.push_policy"])
		}

		// Invalid git.push_policy fails closed with *ConfigError in shared and user configs
		badSharedRepo := t.TempDir()
		if err := os.WriteFile(filepath.Join(badSharedRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n\n[maldrek.git]\npush_policy = \"bogus\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(ctx, badSharedRepo, config.LoadOptions{HomeDir: t.TempDir()}); err == nil {
			t.Errorf("expected error for invalid shared git.push_policy")
		} else {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Errorf("expected *ConfigError for invalid shared git.push_policy, got %T: %v", err, err)
			}
		}

		badUserHome := t.TempDir()
		badUCPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: badUserHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(badUCPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badUCPath, []byte("[maldrek.git]\npush_policy = \"bogus\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: badUserHome}); err == nil {
			t.Errorf("expected error for invalid user git.push_policy")
		} else {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Errorf("expected *ConfigError for invalid user git.push_policy, got %T: %v", err, err)
			}
		}
	})

	t.Run("R5_SEC_2_UserAndProjectConfigErrorsRedactSecrets", func(t *testing.T) {
		secretTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		assertRedactedCfgErr := func(label string, err error) {
			t.Helper()
			if err == nil {
				t.Fatalf("R5-SEC-2 %s: expected *ConfigError, got nil", label)
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("R5-SEC-2 %s: expected *ConfigError, got %T (%v)", label, err, err)
			}
			if strings.Contains(err.Error(), secretTok) {
				t.Fatalf("R5-SEC-2 %s: error leaked raw secret token: %q", label, err.Error())
			}
		}

		// 1. User config path is a directory containing secret.
		dirHome := filepath.Join(t.TempDir(), "u-"+secretTok)
		ucDirPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: dirHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(ucDirPath, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: dirHome})
		assertRedactedCfgErr("user_config_dir", err)

		// 2. Invalid TOML under secret-containing user config path.
		badUserHome := filepath.Join(t.TempDir(), "badu-"+secretTok)
		badUCPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: badUserHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(badUCPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badUCPath, []byte("[maldrek\nbroken = true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: badUserHome})
		assertRedactedCfgErr("user_config_invalid_toml", err)

		// 3. Invalid TOML under secret-containing project config path via ResolveWithSources.
		badProj := filepath.Join(t.TempDir(), "proj-"+secretTok)
		if err := os.MkdirAll(badProj, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(badProj, config.ConfigFilename), []byte("[maldrek\nbroken = true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = config.ResolveWithSources(ctx, badProj, config.LoadOptions{HomeDir: t.TempDir()})
		assertRedactedCfgErr("project_config_invalid_toml", err)

		// 4. Cyclic/broken symlink user config on POSIX.
		if runtime.GOOS != "windows" {
			cycHome := filepath.Join(t.TempDir(), "cyc-"+secretTok)
			cycUCPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: cycHome})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(cycUCPath), 0o755); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(filepath.Dir(cycUCPath), "other-"+secretTok)
			if err := os.Symlink(other, cycUCPath); err != nil {
				t.Skipf("os.Symlink unavailable: %v", err)
			}
			if err := os.Symlink(cycUCPath, other); err != nil {
				t.Fatal(err)
			}
			_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: cycHome})
			assertRedactedCfgErr("user_config_cyclic_symlink", err)
		}
	})
}

type namedStringCase struct {
	name  string
	value string
}

func runParallelNamedCases(t *testing.T, cases []namedStringCase, fn func(t *testing.T, value string)) {
	t.Helper()
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fn(t, tc.value)
		})
	}
}

func assertConfigLoadFails(t *testing.T, ctx context.Context, body string) error {
	t.Helper()
	repo := t.TempDir()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
	if err == nil {
		t.Fatalf("expected validation error for:\n%s", body)
	}
	return err
}

func TestValidationRejectsBadTypesUnknownKeysAndSymlinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	runParallelNamedCases(t, []namedStringCase{
		{"unknown top-level key", "extra = 1\n[maldrek]\nprofile = \"standard\"\n"},
		{"unknown stewardkit key", "[maldrek]\nunknown_key = true\n"},
		{"unknown bar key", "[maldrek]\n[maldrek.bar]\nfoo = 1\n"},
		{"min_free_disk_gb bool", "[maldrek]\n[maldrek.hygiene]\nmin_free_disk_gb = true\n"},
		{"min_free_disk_gb string", "[maldrek]\n[maldrek.hygiene]\nmin_free_disk_gb = \"5\"\n"},
		{"min_free_disk_gb negative", "[maldrek]\n[maldrek.hygiene]\nmin_free_disk_gb = -1\n"},
		{"min_free_disk_gb nan", "[maldrek]\n[maldrek.hygiene]\nmin_free_disk_gb = nan\n"},
		{"min_free_disk_gb inf", "[maldrek]\n[maldrek.hygiene]\nmin_free_disk_gb = inf\n"},
		{"exempt config file", "[maldrek]\n[maldrek.bar]\nexempt_review_files = [\".maldrek.toml\"]\n"},
		{"exempt local config file", "[maldrek]\n[maldrek.bar]\nexempt_review_files = [\".maldrek.local.toml\"]\n"},
		{"docs path traversal", "[maldrek]\n[maldrek.docs]\nintent = \"../secret.md\"\n"},
		{"docs absolute path", "[maldrek]\n[maldrek.docs]\nintent = \"/etc/passwd\"\n"},
		{"invalid timezone", "[maldrek]\n[maldrek.docs]\ntimezone = \"Mars/Olympus\"\n"},
		{"mixed all harnesses", "[maldrek]\nharnesses = [\"all\", \"claude\"]\n"},
		{"schema_version zero", "[maldrek]\nschema_version = 0\n"},
	}, func(t *testing.T, body string) {
		assertConfigLoadFails(t, ctx, body)
	})

	t.Run("forward compat newer schema_version warns instead of failing", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()
		body := "future_root = 1\n[maldrek]\nschema_version = 2\nfuture_key = \"ok\"\n"
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("expected newer schema_version to succeed with warnings, got %v", err)
		}
		if len(cfg.ConfigWarnings) < 3 {
			t.Errorf("expected at least 3 forward-compat warnings, got %v", cfg.ConfigWarnings)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("symlinked .maldrek.toml and .maldrek.local.toml rejected", func(t *testing.T) {
			t.Parallel()
			outside := t.TempDir()
			realCfg := filepath.Join(outside, "real.toml")
			if err := os.WriteFile(realCfg, []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			repo1 := t.TempDir()
			home := t.TempDir()
			if err := os.Symlink(realCfg, filepath.Join(repo1, config.ConfigFilename)); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Load(ctx, repo1, config.LoadOptions{HomeDir: home}); err == nil {
				t.Fatal("expected symlinked .maldrek.toml to be rejected")
			}

			repo2 := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo2, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			realLocal := filepath.Join(outside, "local.toml")
			if err := os.WriteFile(realLocal, []byte("[maldrek]\norchestration_mode = \"single-agent\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(realLocal, filepath.Join(repo2, config.LocalConfigFilename)); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Load(ctx, repo2, config.LoadOptions{HomeDir: home}); err == nil {
				t.Fatal("expected symlinked .maldrek.local.toml to be rejected")
			}
		})

		t.Run("symlinked user config allowed on load but refused on write", func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			dotfiles := t.TempDir()
			realUC := filepath.Join(dotfiles, "config.toml")
			if err := os.WriteFile(realUC, []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(realUC, ucPath); err != nil {
				t.Fatal(err)
			}
			uc, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: home})
			if err != nil || uc == nil {
				t.Fatalf("expected symlinked user config to load cleanly, got uc=%v err=%v", uc, err)
			}
			if uc.WK["profile"] != "strict" {
				t.Errorf("profile = %v, want strict", uc.WK["profile"])
			}
			opts := config.DefaultUserConfigInitOptions()
			opts.Force = true
			if _, err := config.WriteUserConfig(ucPath, opts); err == nil {
				t.Fatal("expected WriteUserConfig to refuse overwriting symlinked user config even with Force=true")
			}
		})
	}
}

func TestUserConfigRejectsRepoOnlyKeys(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ucPath, []byte("[maldrek]\nharnesses = [\"claude\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: home})
	if err == nil || !strings.Contains(err.Error(), "repo-only") {
		t.Fatalf("expected repo-only error, got %v", err)
	}
}

func TestPathsCrossOSAndFindRepoRoot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	// POSIX XDG_CONFIG_HOME
	xdgDir := filepath.Join(home, "custom-xdg")
	p, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"XDG_CONFIG_HOME": xdgDir},
		Platform: "linux",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdgDir, "maldrek", config.UserConfigFilename); p != want {
		t.Errorf("POSIX XDG path = %q, want %q", p, want)
	}

	// Windows APPDATA valid vs drive-relative rejected
	wp, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"APPDATA": `C:\Users\dev\AppData\Roaming`},
		Platform: "windows",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(filepath.ToSlash(wp), "maldrek/config.toml") || !strings.Contains(wp, `C:\Users\dev`) {
		t.Errorf("unexpected Windows APPDATA path: %q", wp)
	}

	wpRel, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"APPDATA": `C:relative`},
		Platform: "windows",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.ToSlash(wpRel), "AppData/Roaming/maldrek/config.toml") {
		t.Errorf("expected fallback when APPDATA is drive-relative, got %q", wpRel)
	}

	// FindRepoRoot stops at .git and finds ancestor .maldrek.toml
	outer := t.TempDir()
	if err := os.WriteFile(filepath.Join(outer, config.ConfigFilename), []byte("[maldrek]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(outer, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	found, err := config.FindRepoRoot(nested)
	if err != nil {
		t.Fatal(err)
	}
	outerReal, _ := filepath.EvalSymlinks(outer)
	if found != outerReal {
		t.Errorf("FindRepoRoot(nested) = %q, want %q", found, outerReal)
	}

	// Inner git repo without .maldrek.toml must NOT escape to outer .maldrek.toml
	innerGit := filepath.Join(outer, "inner-git")
	if err := os.MkdirAll(filepath.Join(innerGit, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	innerSub := filepath.Join(innerGit, "pkg")
	if err := os.MkdirAll(innerSub, 0o755); err != nil {
		t.Fatal(err)
	}
	foundInner, err := config.FindRepoRoot(innerSub)
	if err != nil {
		t.Fatal(err)
	}
	innerSubReal, _ := filepath.EvalSymlinks(innerSub)
	if foundInner != innerSubReal {
		t.Errorf("FindRepoRoot(innerSub) = %q, want %q (must stop at .git boundary)", foundInner, innerSubReal)
	}

	t.Run("ResolveOptionalHomeDir", func(t *testing.T) {
		gotEmpty, err := config.ResolveOptionalHomeDir("")
		if err != nil || gotEmpty != "" {
			t.Fatalf("ResolveOptionalHomeDir(\"\") = (%q, %v), want (\"\", nil)", gotEmpty, err)
		}

		wantHome, err := fsutil.ResolveExistingPrefix(home)
		if err != nil {
			t.Fatal(err)
		}
		gotHome, err := config.ResolveOptionalHomeDir(home)
		if err != nil {
			t.Fatalf("ResolveOptionalHomeDir(home) unexpected error: %v", err)
		}
		if gotHome != wantHome {
			t.Errorf("ResolveOptionalHomeDir(home) = %q, want %q", gotHome, wantHome)
		}

		if runtime.GOOS != "windows" {
			cycA := filepath.Join(home, "opt_cyc_a")
			cycB := filepath.Join(home, "opt_cyc_b")
			if err := os.Symlink(cycB, cycA); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(cycA, cycB); err != nil {
				t.Fatal(err)
			}
			_, err := config.ResolveOptionalHomeDir(cycA)
			if err == nil {
				t.Fatal("ResolveOptionalHomeDir(cycle) succeeded, want wrapped error")
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Errorf("ResolveOptionalHomeDir(cycle) error = %T, want *config.ConfigError", err)
			}
		}
	})
}

func TestSerializationRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, full := range []bool{false, true} {
		repo := t.TempDir()
		home := t.TempDir()
		orig, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatal(err)
		}
		orig.Tests.Command = []string{"go", "test", "-race", "./..."}
		orig.Bar.SecurityAuditMode = "off"

		written, err := config.WriteConfig(repo, orig, full)
		if err != nil {
			t.Fatalf("WriteConfig(full=%v) failed: %v", full, err)
		}
		loaded, err := config.Load(ctx, written, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Load after WriteConfig(full=%v) failed: %v", full, err)
		}
		if loaded.Profile != orig.Profile ||
			loaded.Bar.SecurityAuditMode != orig.Bar.SecurityAuditMode ||
			loaded.Git.PushPolicy != orig.Git.PushPolicy ||
			loaded.Git.MergeStrategy != "squash" ||
			!slices.Equal(loaded.Tests.Command, orig.Tests.Command) {
			t.Errorf("round-trip mismatch (full=%v): got %+v", full, loaded)
		}
		rawBytes, err := os.ReadFile(written)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(rawBytes), "#:schema "+config.SchemaURLProject+"\n") {
			t.Errorf("DumpConfig(full=%v) missing #:schema directive on line 1:\n%s", full, string(rawBytes))
		}
		hasPushPolicyLine := strings.Contains(string(rawBytes), "push_policy = ")
		if full && !hasPushPolicyLine {
			t.Errorf("DumpConfig(full=true) should emit push_policy when default")
		}
		if !full && hasPushPolicyLine {
			t.Errorf("DumpConfig(full=false) should omit push_policy when default on-delivery:\n%s", string(rawBytes))
		}
	}

	// Minimal DumpConfig emits push_policy when non-default ("every-commit")
	nonDefCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	nonDefCfg.Git.PushPolicy = "every-commit"
	nonDefTOML, err := config.DumpConfig(nonDefCfg, false)
	if err != nil {
		t.Fatalf("DumpConfig(every-commit, full=false) failed: %v", err)
	}
	if !strings.Contains(nonDefTOML, `push_policy = "every-commit"`) {
		t.Errorf("DumpConfig(full=false) should emit non-default push_policy:\n%s", nonDefTOML)
	}

	// User config round-trip
	home := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	opts := config.DefaultUserConfigInitOptions()
	opts.Profile = "strict"
	opts.OrchestrationMode = strPtr("subagents")
	opts.RequireSpecialistSkills = boolPtr(true)
	opts.DeliveryMode = strPtr("pull-request")
	opts.PushPolicy = strPtr("every-commit")
	opts.BlockedStagedGlobs = []string{".env", "*.secret"}
	opts.HasBlockedStagedGlobs = true
	opts.MinFreeDiskGB = 10.5
	opts.DiskCheckPath = "/var/tmp"
	opts.MaxFollowupsBeforeCheckin = intPtr(3)
	opts.SecurityAuditMode = strPtr("auto")
	opts.PerformanceAuditMode = strPtr("off")
	opts.Timezone = "Europe/London"
	opts.ClockFormat = "24h"
	opts.StateMode = "external"
	opts.ExcludePaths = []string{"~/tmp", "/opt/scratch"}

	if _, err := config.WriteUserConfig(ucPath, opts); err != nil {
		t.Fatalf("WriteUserConfig failed: %v", err)
	}
	// Without Force, second write fails closed.
	if _, err := config.WriteUserConfig(ucPath, opts); err == nil {
		t.Fatal("expected second WriteUserConfig without Force to fail")
	}
	uc, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: home})
	if err != nil || uc == nil {
		t.Fatalf("LoadUserConfig failed: uc=%v err=%v", uc, err)
	}
	if uc.WK["profile"] != "strict" || uc.Git["push_policy"] != "every-commit" || uc.Docs["timezone"] != "Europe/London" || uc.Bar["performance_audit_mode"] != "off" {
		t.Errorf("user config round-trip mismatch: %+v", uc.ToMap())
	}
	if !slices.Equal(uc.Projectless.ExcludePaths, []string{"~/tmp", "/opt/scratch"}) {
		t.Errorf("ExcludePaths = %v", uc.Projectless.ExcludePaths)
	}
}

func TestDumpUserConfigRejectsEmptyAndInvalidFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mutate func(*config.UserConfigInitOptions)
	}{
		{"empty profile", func(o *config.UserConfigInitOptions) { o.Profile = "" }},
		{"empty timezone", func(o *config.UserConfigInitOptions) { o.Timezone = "" }},
		{"empty clock_format", func(o *config.UserConfigInitOptions) { o.ClockFormat = "" }},
		{"empty state_mode", func(o *config.UserConfigInitOptions) { o.StateMode = "" }},
		{"invalid push_policy", func(o *config.UserConfigInitOptions) { o.PushPolicy = strPtr("invalid") }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := config.DefaultUserConfigInitOptions()
			tc.mutate(&opts)
			_, err := config.DumpUserConfig(opts)
			if err == nil {
				t.Fatalf("DumpUserConfig(%s): expected error, got nil", tc.name)
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("DumpUserConfig(%s): expected *ConfigError, got %T: %v", tc.name, err, err)
			}
		})
	}
}

func TestWriteUserConfigSymlinkedParentsAndLeafRejection(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlink parent test requires POSIX symlinks")
	}

	t.Run("succeeds through dotfiles-symlinked .config with uncreated stewardkit child", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dotfilesCfg := filepath.Join(t.TempDir(), "dotfiles-config")
		if err := os.MkdirAll(dotfilesCfg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesCfg, filepath.Join(home, ".config")); err != nil {
			t.Fatal(err)
		}

		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		opts := config.DefaultUserConfigInitOptions()
		opts.Profile = "strict"
		written, err := config.WriteUserConfig(ucPath, opts)
		if err != nil {
			t.Fatalf("WriteUserConfig through symlinked ~/.config failed: %v", err)
		}
		if written != ucPath {
			t.Errorf("written = %q, want %q", written, ucPath)
		}
		uc, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: home})
		if err != nil || uc == nil || uc.WK["profile"] != "strict" {
			t.Fatalf("LoadUserConfig after dotfiles write failed: uc=%v err=%v", uc, err)
		}
	})

	t.Run("succeeds with XDG_CONFIG_HOME under symlinked parent dir", func(t *testing.T) {
		t.Parallel()
		realParent := t.TempDir()
		linkParent := filepath.Join(t.TempDir(), "xdg-link")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatal(err)
		}
		xdgDir := filepath.Join(linkParent, "new-xdg")
		ucPath, err := config.UserConfigPath(config.ResolveOptions{
			HomeDir:  t.TempDir(),
			Env:      map[string]string{"XDG_CONFIG_HOME": xdgDir},
			Platform: "linux",
		})
		if err != nil {
			t.Fatal(err)
		}
		opts := config.DefaultUserConfigInitOptions()
		if _, err := config.WriteUserConfig(ucPath, opts); err != nil {
			t.Fatalf("WriteUserConfig with symlinked XDG parent failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(realParent, "new-xdg", "maldrek", config.UserConfigFilename)); err != nil {
			t.Fatalf("expected config.toml under real XDG target: %v", err)
		}
	})

	t.Run("fails closed on cyclic and broken symlink parents", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		loopA := filepath.Join(home, "loop_a")
		loopB := filepath.Join(home, "loop_b")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, filepath.Join(home, ".config")); err != nil {
			t.Fatal(err)
		}

		opts := config.DefaultUserConfigInitOptions()
		cyclicTarget := filepath.Join(home, ".config", "maldrek", config.UserConfigFilename)
		if _, err := config.WriteUserConfig(cyclicTarget, opts); err == nil {
			t.Fatal("expected WriteUserConfig to fail on cyclic symlink parent")
		}

		brokenHome := t.TempDir()
		if err := os.Symlink(filepath.Join(brokenHome, "does-not-exist"), filepath.Join(brokenHome, ".config")); err != nil {
			t.Fatal(err)
		}
		brokenTarget := filepath.Join(brokenHome, ".config", "maldrek", config.UserConfigFilename)
		if _, err := config.WriteUserConfig(brokenTarget, opts); err == nil {
			t.Fatal("expected WriteUserConfig to fail on broken symlink parent")
		}
	})
}

func TestWriteConfigRejectsSymlinksAndDirectories(t *testing.T) {
	t.Parallel()

	t.Run("rejects directory target", func(t *testing.T) {
		t.Parallel()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, config.ConfigFilename), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err = config.WriteConfig(repo, cfg, false)
		if err == nil {
			t.Fatal("expected WriteConfig to fail when .maldrek.toml is a directory")
		}
		var cfgErr *config.ConfigError
		if !errors.As(err, &cfgErr) {
			t.Fatalf("expected *ConfigError, got %T: %v", err, err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("rejects symlinked and dangling .maldrek.toml", func(t *testing.T) {
			t.Parallel()
			cfg, err := config.DefaultConfigForProfile("standard")
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "outside.toml")
			if err := os.WriteFile(outside, []byte("original"), 0o644); err != nil {
				t.Fatal(err)
			}
			repo1 := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(repo1, config.ConfigFilename)); err != nil {
				t.Fatal(err)
			}
			if _, err := config.WriteConfig(repo1, cfg, false); err == nil {
				t.Fatal("expected WriteConfig to fail on symlinked .maldrek.toml")
			}
			got, _ := os.ReadFile(outside)
			if string(got) != "original" {
				t.Fatalf("outside file was modified through symlink: %q", string(got))
			}

			repo2 := t.TempDir()
			if err := os.Symlink(filepath.Join(t.TempDir(), "missing.toml"), filepath.Join(repo2, config.ConfigFilename)); err != nil {
				t.Fatal(err)
			}
			if _, err := config.WriteConfig(repo2, cfg, false); err == nil {
				t.Fatal("expected WriteConfig to fail on dangling symlink .maldrek.toml")
			}
		})
	}
}

func TestAtomicInRootReadRejectsDanglingSymlinksAndDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("directory local config fails closed", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, config.LocalConfigFilename), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err == nil {
			t.Fatal("expected directory .maldrek.local.toml to fail closed")
		}
		var cfgErr *config.ConfigError
		if !errors.As(err, &cfgErr) {
			t.Fatalf("expected *ConfigError, got %T: %v", err, err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("dangling symlink config does not fall back to global mode", func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			home := t.TempDir()
			if err := os.Symlink(filepath.Join(t.TempDir(), "missing.toml"), filepath.Join(repo, config.ConfigFilename)); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
			if err == nil {
				t.Fatal("expected dangling symlink .maldrek.toml to fail closed instead of falling back to global mode")
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("expected *ConfigError, got %T: %v", err, err)
			}
		})

		t.Run("dangling symlink local config fails closed", func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(t.TempDir(), "missing.local.toml"), filepath.Join(repo, config.LocalConfigFilename)); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
			if err == nil {
				t.Fatal("expected dangling symlink .maldrek.local.toml to fail closed")
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("expected *ConfigError, got %T: %v", err, err)
			}
		})
	}
}

func TestGitDefaultBranchRejectsOptionsWhitespaceAndControlChars(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	runParallelNamedCases(t, []namedStringCase{
		{"option flag", "--output=/tmp/pwn"},
		{"short flag", "-u"},
		{"nul byte", "main\x00"},
		{"ansi escape", "\x1b[31mmain"},
		{"newline", "main\n"},
		{"carriage return", "main\r"},
		{"c1 control", "\u009b31mmain"},
		{"del char", "main\x7f"},
		{"ascii space", "main branch"},
		{"unicode nbsp", "main\u00a0branch"},
	}, func(t *testing.T, branch string) {
		g := config.DefaultGitConfig()
		g.DefaultBranch = branch
		err := g.Validate()
		if err == nil {
			t.Fatalf("GitConfig.Validate(%q): expected error, got nil", branch)
		}
		var cfgErr *config.ConfigError
		if !errors.As(err, &cfgErr) {
			t.Fatalf("GitConfig.Validate(%q): expected *ConfigError, got %T: %v", branch, err, err)
		}

		// Also verify loading via .maldrek.toml fails closed with *ConfigError.
		escaped := strings.NewReplacer(
			`\`, `\\`,
			`"`, `\"`,
			"\x00", `\u0000`,
			"\x1b", `\u001b`,
			"\n", `\n`,
			"\r", `\r`,
			"\x7f", `\u007f`,
		).Replace(branch)
		body := "[maldrek]\n[maldrek.git]\ndefault_branch = \"" + escaped + "\"\n"
		loadErr := assertConfigLoadFails(t, ctx, body)
		if !errors.As(loadErr, &cfgErr) {
			t.Fatalf("config.Load(default_branch=%q): expected *ConfigError, got %T: %v", branch, loadErr, loadErr)
		}
	})
}

func TestSpecialistsConfigValidationPrecedenceAndUserConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Profile-aware [maldrek.specialists] defaults across all profiles.
	for _, prof := range config.ValidProfiles {
		cfg, err := config.DefaultConfigForProfile(prof)
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(%q): %v", prof, err)
		}
		wantSpec := config.DefaultSpecialistsConfigForProfile(prof)
		if !cfg.Specialists.Equal(wantSpec) {
			t.Errorf("profile %q Specialists = %+v, want %+v", prof, cfg.Specialists, wantSpec)
		}
		dumped, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(%q): %v", prof, err)
		}
		wantHandoffLine := fmt.Sprintf(`architect_handoff = %q`, wantSpec.ArchitectHandoff)
		if !strings.Contains(dumped, "[maldrek.specialists]\n") ||
			!strings.Contains(dumped, `tailor_missing = "auto"`) ||
			!strings.Contains(dumped, `storage = "cache"`) ||
			!strings.Contains(dumped, `repo_dir = ".maldrek/specialists"`) ||
			!strings.Contains(dumped, `min_match_score = 5.0`) ||
			!strings.Contains(dumped, `ttl_days = 30`) ||
			!strings.Contains(dumped, `installed_stale_days = 90`) ||
			!strings.Contains(dumped, wantHandoffLine) {
			t.Errorf("DumpConfig(%q) missing expected specialists fields:\n%s", prof, dumped)
		}
	}

	// 2. Valid Project Mode overrides including Windows backslash normalization and integer min_match_score.
	validRepo := t.TempDir()
	validTOML := `
[maldrek]
profile = "standard"

[maldrek.specialists]
tailor_missing = "prompt"
storage = "repo"
repo_dir = '  .maldrek\team-specialists\  '
min_match_score = 7
ttl_days = 0
installed_stale_days = 0
`
	if err := os.WriteFile(filepath.Join(validRepo, config.ConfigFilename), []byte(validTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	resValid, err := config.ResolveWithSources(ctx, validRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
	if err != nil {
		t.Fatalf("ResolveWithSources(valid specialists): %v", err)
	}
	gotSpec := resValid.Config.Specialists
	if gotSpec.TailorMissing != "prompt" ||
		gotSpec.Storage != "repo" ||
		gotSpec.RepoDir != ".maldrek/team-specialists" ||
		gotSpec.MinMatchScore != 7.0 ||
		gotSpec.TTLDays != 0 ||
		gotSpec.InstalledStaleDays != 0 {
		t.Errorf("unexpected SpecialistsConfig: %+v", gotSpec)
	}
	for _, k := range []string{
		"specialists.tailor_missing",
		"specialists.storage",
		"specialists.repo_dir",
		"specialists.min_match_score",
		"specialists.ttl_days",
		"specialists.installed_stale_days",
	} {
		if resValid.Sources[k] != "shared" {
			t.Errorf("Sources[%q] = %q, want shared", k, resValid.Sources[k])
		}
	}

	// 3. Invalid Project Mode [maldrek.specialists] values all fail closed with *ConfigError.
	badCases := []struct {
		name string
		toml string
	}{
		{"unknown key", "[maldrek]\n[maldrek.specialists]\nunknown = true\n"},
		{"non-table", "[maldrek]\nspecialists = \"auto\"\n"},
		{"tailor_missing invalid enum", "[maldrek]\n[maldrek.specialists]\ntailor_missing = \"always\"\n"},
		{"tailor_missing non-string", "[maldrek]\n[maldrek.specialists]\ntailor_missing = true\n"},
		{"storage invalid enum", "[maldrek]\n[maldrek.specialists]\nstorage = \"global\"\n"},
		{"storage non-string", "[maldrek]\n[maldrek.specialists]\nstorage = 1\n"},
		{"repo_dir empty", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"\"\n"},
		{"repo_dir whitespace", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"   \"\n"},
		{"repo_dir posix abs", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"/etc/specialists\"\n"},
		{"repo_dir windows drive abs", "[maldrek]\n[maldrek.specialists]\nrepo_dir = 'C:\\specialists'\n"},
		{"repo_dir windows drive rel", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"C:specialists\"\n"},
		{"repo_dir unc", "[maldrek]\n[maldrek.specialists]\nrepo_dir = '\\\\server\\share\\spec'\n"},
		{"repo_dir dotdot", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"../outside\"\n"},
		{"repo_dir nested dotdot", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"a/../b\"\n"},
		{"repo_dir dot", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \".\"\n"},
		{"repo_dir dot slash", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"./\"\n"},
		{"repo_dir .git", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \".git\"\n"},
		{"repo_dir .git subdir", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \".git/hooks\"\n"},
		{"repo_dir .GIT case", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \".GIT/specialists\"\n"},
		{"repo_dir NUL", "[maldrek]\n[maldrek.specialists]\nrepo_dir = \"spec\\u0000dir\"\n"},
		{"repo_dir non-string", "[maldrek]\n[maldrek.specialists]\nrepo_dir = 42\n"},
		{"min_match_score negative", "[maldrek]\n[maldrek.specialists]\nmin_match_score = -0.5\n"},
		{"min_match_score nan", "[maldrek]\n[maldrek.specialists]\nmin_match_score = nan\n"},
		{"min_match_score inf", "[maldrek]\n[maldrek.specialists]\nmin_match_score = inf\n"},
		{"min_match_score bool", "[maldrek]\n[maldrek.specialists]\nmin_match_score = true\n"},
		{"min_match_score string", "[maldrek]\n[maldrek.specialists]\nmin_match_score = \"5.0\"\n"},
		{"ttl_days negative", "[maldrek]\n[maldrek.specialists]\nttl_days = -1\n"},
		{"ttl_days float", "[maldrek]\n[maldrek.specialists]\nttl_days = 1.5\n"},
		{"ttl_days bool", "[maldrek]\n[maldrek.specialists]\nttl_days = false\n"},
		{"installed_stale_days negative", "[maldrek]\n[maldrek.specialists]\ninstalled_stale_days = -1\n"},
		{"installed_stale_days float", "[maldrek]\n[maldrek.specialists]\ninstalled_stale_days = 2.5\n"},
		{"installed_stale_days string", "[maldrek]\n[maldrek.specialists]\ninstalled_stale_days = \"90\"\n"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if err := os.WriteFile(filepath.Join(d, config.ConfigFilename), []byte(tc.toml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, d, config.LoadOptions{DisableLocal: true, DisableUser: true})
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("%s: expected *ConfigError, got %T: %v", tc.name, err, err)
			}
		})
	}

	// 4. OD-1: .maldrek.local.toml locks out storage/repo_dir and allows tailor_missing.
	localLockRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(localLockRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localLockRepo, config.LocalConfigFilename), []byte("[maldrek.specialists]\nstorage = \"repo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(ctx, localLockRepo, config.LoadOptions{DisableUser: true}); err == nil || !strings.Contains(err.Error(), "locked to shared") {
		t.Fatalf("expected [maldrek.specialists].storage in local config to be locked out, got: %v", err)
	}
	if err := os.WriteFile(filepath.Join(localLockRepo, config.LocalConfigFilename), []byte("[maldrek.specialists]\ntailor_missing = \"off\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := config.Load(ctx, localLockRepo, config.LoadOptions{DisableUser: true}); err != nil || got.Specialists.TailorMissing != "off" {
		t.Fatalf("expected OD-1 local override tailor_missing = off to succeed, got cfg=%+v err=%v", got, err)
	}

	// 5. User config rejects repo-only storage/repo_dir, applies 4 allowed keys in Global Mode,
	//    and NEVER overrides or weakens Project Mode [maldrek.specialists].
	for _, repoOnlyKey := range []string{`storage = "repo"`, `repo_dir = ".custom/spec"`} {
		badHome := t.TempDir()
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: badHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "[maldrek]\nprofile = \"standard\"\n\n[maldrek.specialists]\n" + repoOnlyKey + "\n"
		if err := os.WriteFile(ucPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: badHome}); err == nil || !strings.Contains(err.Error(), "repo-only") {
			t.Errorf("user config with %s: expected repo-only error, got %v", repoOnlyKey, err)
		}
	}

	userHome := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: userHome})
	if err != nil {
		t.Fatal(err)
	}
	tmOff := "off"
	minScore := 8.5
	ttl := 14
	stale := 45
	ucOpts := config.DefaultUserConfigInitOptions()
	ucOpts.SpecialistsTailorMissing = &tmOff
	ucOpts.SpecialistsMinMatchScore = &minScore
	ucOpts.SpecialistsTTLDays = &ttl
	ucOpts.SpecialistsInstalledStaleDays = &stale
	ucTOML, err := config.DumpUserConfig(ucOpts)
	if err != nil {
		t.Fatalf("DumpUserConfig: %v", err)
	}
	if strings.Contains(ucTOML, "storage =") || strings.Contains(ucTOML, "repo_dir =") {
		t.Errorf("DumpUserConfig must never emit repo-only storage/repo_dir:\n%s", ucTOML)
	}
	if !strings.Contains(ucTOML, "[maldrek.specialists]\n") || !strings.HasPrefix(ucTOML, "#:schema "+config.SchemaURLUser+"\n") {
		t.Errorf("DumpUserConfig missing [maldrek.specialists] or #:schema directive:\n%s", ucTOML)
	}
	if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
		t.Fatalf("WriteUserConfig: %v", err)
	}

	// Global Mode picks up the 4 user keys and forces storage="cache", repo_dir=".maldrek/specialists".
	globalRepo := t.TempDir()
	gRes, err := config.ResolveWithSources(ctx, globalRepo, config.LoadOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("ResolveWithSources(global): %v", err)
	}
	if gRes.Config.Mode != config.ModeGlobal {
		t.Fatalf("Mode = %q, want global", gRes.Config.Mode)
	}
	if gRes.Config.Specialists.TailorMissing != "off" ||
		gRes.Config.Specialists.MinMatchScore != 8.5 ||
		gRes.Config.Specialists.TTLDays != 14 ||
		gRes.Config.Specialists.InstalledStaleDays != 45 ||
		gRes.Config.Specialists.Storage != config.DefaultSpecialistsStorage ||
		gRes.Config.Specialists.RepoDir != config.DefaultSpecialistsRepoDir {
		t.Errorf("Global Mode Specialists mismatch: %+v", gRes.Config.Specialists)
	}
	if gRes.Sources["specialists.tailor_missing"] != "user" ||
		gRes.Sources["specialists.min_match_score"] != "user" ||
		gRes.Sources["specialists.ttl_days"] != "user" ||
		gRes.Sources["specialists.installed_stale_days"] != "user" ||
		gRes.Sources["specialists.storage"] != "default" ||
		gRes.Sources["specialists.repo_dir"] != "default" {
		t.Errorf("Global Mode Specialists sources mismatch: %+v", gRes.Sources)
	}

	// Project Mode (with [maldrek.specialists] omitted) MUST ignore user config's [maldrek.specialists]!
	projRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(projRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pRes, err := config.ResolveWithSources(ctx, projRepo, config.LoadOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("ResolveWithSources(project): %v", err)
	}
	// OD-1: Project Mode (with [maldrek.specialists] omitted) falls back to user config's 12 allowlisted specialists keys.
	if pRes.Config.Specialists.TailorMissing != "off" ||
		pRes.Config.Specialists.MinMatchScore != 8.5 ||
		pRes.Config.Specialists.TTLDays != 14 ||
		pRes.Config.Specialists.InstalledStaleDays != 45 {
		t.Errorf("Project Mode Specialists OD-1 fallback mismatch: got %+v", pRes.Config.Specialists)
	}
	if pRes.Sources["specialists.tailor_missing"] != "user" ||
		pRes.Sources["specialists.min_match_score"] != "user" ||
		pRes.Sources["specialists.ttl_days"] != "user" ||
		pRes.Sources["specialists.installed_stale_days"] != "user" {
		t.Errorf("Project Mode Specialists sources expected user (OD-1): %+v", pRes.Sources)
	}

	t.Run("repo_dir rejects nested .git segments", func(t *testing.T) {
		invalidDirs := []struct {
			name string
			dir  string
		}{
			{"nested .git", "sub/.git/hooks"},
			{"nested .GIT upper", "a/b/.GIT/c"},
		}
		for _, tc := range invalidDirs {
			cfg, err := config.DefaultConfigForProfile("standard")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Specialists.RepoDir = tc.dir
			if err := cfg.Validate(); err == nil {
				t.Errorf("%s (%q): expected validation error, got nil", tc.name, tc.dir)
			}
		}

		validDirs := []struct {
			raw  string
			want string
		}{
			{".maldrek/specialists", ".maldrek/specialists"},
			{"team_v1.2/skills", "team_v1.2/skills"},
			{"console/auxiliary/community", "console/auxiliary/community"},
		}
		for _, tc := range validDirs {
			cfg, err := config.DefaultConfigForProfile("standard")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Specialists.RepoDir = tc.raw
			if err := cfg.Validate(); err != nil {
				t.Errorf("valid repo_dir %q unexpectedly failed: %v", tc.raw, err)
			} else if cfg.Specialists.RepoDir != tc.want {
				t.Errorf("repo_dir %q normalized to %q, want %q", tc.raw, cfg.Specialists.RepoDir, tc.want)
			}
		}
	})
}

func TestBackfillProjectAndUserConfigTOML(t *testing.T) {
	t.Parallel()

	// 1. Project backfill: CRLF, comments, commented-out legacy catalog, active legacy catalog with inline comment, missing table.
	legacyProj := "# Header comment\r\n" +
		"[maldrek]\r\n" +
		"schema_version = 1\r\n" +
		"profile = \"strict\"\r\n" +
		"# recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\r\n" +
		"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\" # keep inline\r\n" +
		"\r\n" +
		"[maldrek.docs]\r\n" +
		"intent = \"docs/intent.md\"\r\n"

	res, err := config.BackfillProjectConfigTOML(legacyProj, config.ConfigFilename)
	if err != nil {
		t.Fatalf("BackfillProjectConfigTOML(legacy): %v", err)
	}
	if res.Action != "updated" || len(res.Changes) != 7 {
		t.Fatalf("unexpected backfill result: action=%q changes=%v", res.Action, res.Changes)
	}
	if !strings.Contains(res.Content, "# Header comment\r\n") ||
		!strings.Contains(res.Content, "# recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\r\n") ||
		strings.Contains(res.Content, "\r\nrecommended_specialist_catalog = ") ||
		!strings.Contains(res.Content, "\r\n[maldrek.hygiene]\r\nauto_clean_on_delivery = true\r\nreceipt_ttl_days = 14\r\nupdate_check = true\r\nupdate_check_ttl_hours = 24\r\n") ||
		!strings.Contains(res.Content, "\r\n[maldrek.bar]\r\nsecurity_audit_mode = \"auto\"\r\nsecurity_audit_paths = []\r\nperformance_audit_mode = \"auto\"\r\nperformance_audit_paths = []\r\n") ||
		!strings.Contains(res.Content, "\r\n[maldrek.specialists]\r\ntailor_missing = \"auto\"\r\nstorage = \"cache\"\r\nrepo_dir = \".maldrek/specialists\"\r\nmin_match_score = 5.0\r\nttl_days = 30\r\ninstalled_stale_days = 90\r\narchitect_handoff = \"auto\"\r\n") ||
		!strings.Contains(res.Content, "\r\n[maldrek.simplify]\r\nauto_sweep = true\r\ndedup_prescreen = true\r\nmin_lines = 8\r\ntest_min_lines = 15\r\nmin_tokens = 50\r\nignore_globs = []\r\n") ||
		strings.Contains(res.Content, "[maldrek.workflow]") ||
		strings.Contains(res.Content, "require_explicit_model") {
		t.Errorf("CRLF/comments/bar/specialists/simplify backfill output unexpected:\n%q", res.Content)
	}
	if res.Config == nil || !res.Config.Specialists.Equal(config.DefaultSpecialistsConfigForProfile("strict")) || !res.Config.Simplify.AutoSweep || !res.Config.Simplify.DedupPrescreen || res.Config.Simplify.MinLines != config.DefaultSimplifyMinLines {
		t.Errorf("validated Config mismatch: %+v", res.Config)
	}

	// Idempotent second run
	res2, err := config.BackfillProjectConfigTOML(res.Content, config.ConfigFilename)
	if err != nil {
		t.Fatalf("second BackfillProjectConfigTOML: %v", err)
	}
	if res2.Action != "unchanged" || len(res2.Changes) != 0 || res2.Content != res.Content {
		t.Errorf("expected idempotent unchanged result, got action=%q changes=%v", res2.Action, res2.Changes)
	}

	// 2. Partial [maldrek.specialists] table + custom catalog URL + comments + multiline string decoy.
	partialProj := "[maldrek]\n" +
		"profile = \"standard\"\n" +
		"recommended_specialist_catalog = \"https://example.com/custom-catalog\"\n" +
		"copilot_apply_to = \"\"\"\n" +
		"[maldrek.specialists]\n" +
		"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n" +
		"\"\"\"\n" +
		"\n" +
		"[maldrek.specialists]\n" +
		"# Keep this comment\n" +
		"tailor_missing = \"prompt\" # custom mode\n" +
		"storage = \"repo\"\n" +
		"\n" +
		"# Next table comment\n" +
		"[maldrek.tests]\n" +
		"roots = [\"tests\"]\n"

	resPartial, err := config.BackfillProjectConfigTOML(partialProj, config.ConfigFilename)
	if err != nil {
		t.Fatalf("BackfillProjectConfigTOML(partial): %v", err)
	}
	if resPartial.Action != "updated" {
		t.Fatalf("partial action = %q, want updated", resPartial.Action)
	}
	if strings.Contains(resPartial.Content, `recommended_specialist_catalog = "https://example.com/custom-catalog"`) {
		t.Errorf("retired catalog key should have been stripped:\n%s", resPartial.Content)
	}
	if !strings.Contains(resPartial.Content, "tailor_missing = \"prompt\" # custom mode\nstorage = \"repo\"\nrepo_dir = \".maldrek/specialists\"\nmin_match_score = 5.0\nttl_days = 30\ninstalled_stale_days = 90\narchitect_handoff = \"auto\"\n\n# Next table comment\n[maldrek.tests]\n") {
		t.Errorf("partial table insertion did not preserve layout/comments:\n%s", resPartial.Content)
	}
	if !strings.Contains(resPartial.Content, "recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n\"\"\"") {
		t.Errorf("multiline string content was wrongly modified:\n%s", resPartial.Content)
	}

	// 3. Inline specialists table fails closed clearly.
	inlineProj := "[maldrek]\nprofile = \"standard\"\nspecialists = { tailor_missing = \"off\" }\n"
	if _, err := config.BackfillProjectConfigTOML(inlineProj, config.ConfigFilename); err == nil || !strings.Contains(err.Error(), "inline") {
		t.Errorf("expected inline table backfill error, got: %v", err)
	}

	// 4. User config backfill: never inserts repo-only storage/repo_dir, preserves custom catalog & comments & CRLF.
	legacyUser := "# Personal config\r\n" +
		"[maldrek]\r\n" +
		"schema_version = 1\r\n" +
		"profile = \"standard\"\r\n" +
		"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\r\n" +
		"\r\n" +
		"[maldrek.docs]\r\n" +
		"timezone = \"UTC\"\r\n"
	uRes, err := config.BackfillUserConfigTOML(legacyUser, config.UserConfigFilename)
	if err != nil {
		t.Fatalf("BackfillUserConfigTOML(legacy): %v", err)
	}
	if uRes.Action != "updated" {
		t.Fatalf("user backfill action = %q, want updated", uRes.Action)
	}
	if strings.Contains(uRes.Content, "storage =") || strings.Contains(uRes.Content, "repo_dir =") {
		t.Errorf("user config backfill inserted repo-only keys:\n%s", uRes.Content)
	}
	if strings.Contains(uRes.Content, "recommended_specialist_catalog =") ||
		!strings.Contains(uRes.Content, "\r\n[maldrek.git]\r\npush_policy = \"on-delivery\"\r\n") ||
		!strings.Contains(uRes.Content, "\r\n[maldrek.specialists]\r\ntailor_missing = \"auto\"\r\nmin_match_score = 5.0\r\nttl_days = 30\r\ninstalled_stale_days = 90\r\n") {
		t.Errorf("unexpected user backfill content:\n%q", uRes.Content)
	}

	// 5. On-disk BackfillUserConfig: missing file, dry-run, real write, idempotent, symlink & dangling-XDG fail-closed.
	home := t.TempDir()
	if _, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: home}, false); err == nil || !strings.Contains(err.Error(), "user-config init") {
		t.Errorf("expected missing user config error suggesting user-config init, got: %v", err)
	}

	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ucPath, []byte(legacyUser), 0o644); err != nil {
		t.Fatal(err)
	}
	dryRes, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: home}, true)
	if err != nil {
		t.Fatalf("BackfillUserConfig(dry-run): %v", err)
	}
	if dryRes.Action != "would-update" || !dryRes.DryRun || len(dryRes.Changes) == 0 {
		t.Errorf("unexpected dry-run result: %+v", dryRes)
	}
	onDiskAfterDry, _ := os.ReadFile(ucPath)
	if string(onDiskAfterDry) != legacyUser {
		t.Errorf("dry-run modified disk file")
	}

	realRes, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: home}, false)
	if err != nil {
		t.Fatalf("BackfillUserConfig(real): %v", err)
	}
	if realRes.Action != "updated" || realRes.DryRun {
		t.Errorf("unexpected real result: %+v", realRes)
	}
	idemRes, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: home}, false)
	if err != nil {
		t.Fatalf("BackfillUserConfig(idempotent): %v", err)
	}
	if idemRes.Action != "unchanged" || len(idemRes.Changes) != 0 {
		t.Errorf("unexpected idempotent result: %+v", idemRes)
	}

	if runtime.GOOS != "windows" {
		// Symlinked user config file fails closed.
		symHome := t.TempDir()
		symUC, err := config.UserConfigPath(config.ResolveOptions{HomeDir: symHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(symUC), 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.toml")
		if err := os.WriteFile(outside, []byte(legacyUser), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, symUC); err != nil {
			t.Fatal(err)
		}
		if _, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: symHome}, false); err == nil || !strings.Contains(err.Error(), "symlinked") {
			t.Errorf("expected symlinked user config backfill to fail closed, got: %v", err)
		}

		// Dangling XDG ancestor fails closed.
		xdgTmp := t.TempDir()
		dangling := filepath.Join(xdgTmp, "dangling")
		if err := os.Symlink(filepath.Join(xdgTmp, "missing"), dangling); err != nil {
			t.Fatal(err)
		}
		badXDG := dangling + string(os.PathSeparator) + ".."
		if _, err := config.BackfillUserConfig(config.ResolveOptions{
			HomeDir: xdgTmp,
			Env:     map[string]string{"XDG_CONFIG_HOME": badXDG},
		}, false); err == nil {
			t.Errorf("expected dangling XDG_CONFIG_HOME backfill to fail closed")
		}
	}

	t.Run("CODE-2 schema_version 2 subtables dotted and quoted keys", func(t *testing.T) {
		// 1. schema_version = 2 with dotted key in [maldrek] AND [maldrek.specialists.extra] subtable.
		dottedPlusSub := "[maldrek]\n" +
			"schema_version = 2\n" +
			"profile = \"standard\"\n" +
			"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n" +
			"specialists.tailor_missing = \"prompt\"\n" +
			"\n" +
			"[maldrek.specialists.extra]\n" +
			"future_flag = true\n"
		resSub1, err := config.BackfillProjectConfigTOML(dottedPlusSub, config.ConfigFilename)
		if err != nil {
			t.Fatalf("schema_version=2 dotted+subtable failed: %v", err)
		}
		if resSub1.Action != "updated" ||
			!strings.Contains(resSub1.Content, "specialists.tailor_missing = \"prompt\"\nspecialists.storage = \"cache\"\n") ||
			!strings.Contains(resSub1.Content, "[maldrek.specialists.extra]\nfuture_flag = true\n") ||
			resSub1.Config.Specialists.TailorMissing != "prompt" {
			t.Errorf("unexpected dotted+subtable output:\n%s", resSub1.Content)
		}

		// 2. schema_version = 2 with [maldrek.specialists.extra] subtable alone (no [maldrek.specialists] header).
		subOnly := "[maldrek]\n" +
			"schema_version = 2\n" +
			"profile = \"standard\"\n" +
			"\n" +
			"[maldrek.specialists.extra]\n" +
			"future_flag = true\n"
		resSub2, err := config.BackfillProjectConfigTOML(subOnly, config.ConfigFilename)
		if err != nil {
			t.Fatalf("schema_version=2 subtable-only failed: %v", err)
		}
		if resSub2.Action != "updated" ||
			!strings.Contains(resSub2.Content, "[maldrek.specialists]\ntailor_missing = \"auto\"\n") ||
			!strings.Contains(resSub2.Content, "[maldrek.specialists.extra]\nfuture_flag = true\n") {
			t.Errorf("unexpected subtable-only output:\n%s", resSub2.Content)
		}

		// 3. Quoted keys (unescaped, escaped, literal) and quoted table header ["maldrek"."specialists"].
		quoted := "[maldrek]\n" +
			"profile = \"standard\"\n" +
			"\"recommended_specialist_\\u0063atalog\" = \"https://github.com/msitarzewski/agency-agents\"\n" +
			"\n" +
			"[\"maldrek\".\"specialists\"]\n" +
			"'tailor_missing' = \"off\"\n"
		resQuoted, err := config.BackfillProjectConfigTOML(quoted, config.ConfigFilename)
		if err != nil {
			t.Fatalf("quoted keys backfill failed: %v", err)
		}
		if resQuoted.Action != "updated" ||
			resQuoted.Config.Specialists.TailorMissing != "off" ||
			resQuoted.Config.Specialists.Storage != "cache" {
			t.Errorf("unexpected quoted keys result: cfg=%+v\n%s", resQuoted.Config, resQuoted.Content)
		}

		// 4. Root dotted key + legacy catalog AFTER specialists table (single-scan offset check).
		specBeforeCat := "[maldrek.specialists]\n" +
			"tailor_missing = \"prompt\"\n" +
			"\n" +
			"[maldrek]\n" +
			"profile = \"standard\"\n" +
			"recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n"
		resBefore, err := config.BackfillProjectConfigTOML(specBeforeCat, config.ConfigFilename)
		if err != nil {
			t.Fatalf("specialists-before-catalog failed: %v", err)
		}
		if resBefore.Action != "updated" ||
			resBefore.Config.Specialists.TailorMissing != "prompt" ||
			resBefore.Config.Specialists.TTLDays != 30 {
			t.Errorf("unexpected specialists-before-catalog result: cfg=%+v\n%s", resBefore.Config, resBefore.Content)
		}

		// 5. Root-level dotted key maldrek.specialists.tailor_missing.
		rootDotted := "maldrek.profile = \"standard\"\n" +
			"maldrek.specialists.tailor_missing = \"prompt\"\n"
		resRootDot, err := config.BackfillProjectConfigTOML(rootDotted, config.ConfigFilename)
		if err != nil {
			t.Fatalf("root dotted key backfill failed: %v", err)
		}
		if resRootDot.Action != "updated" ||
			!strings.Contains(resRootDot.Content, "maldrek.specialists.storage = \"cache\"\n") ||
			resRootDot.Config.Specialists.TailorMissing != "prompt" {
			t.Errorf("unexpected root dotted output:\n%s", resRootDot.Content)
		}
	})

	t.Run("SEC-03 dotfiles symlinked parent permission preservation and leaf refusal", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission bits and symlinks")
		}
		dotHome := t.TempDir()
		realDotDir := filepath.Join(t.TempDir(), "dotfiles-stewardkit")
		if err := os.MkdirAll(realDotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: dotHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Dir(ucPath)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDotDir, filepath.Dir(ucPath)); err != nil {
			t.Fatal(err)
		}
		realFile := filepath.Join(realDotDir, config.UserConfigFilename)
		if err := os.WriteFile(realFile, []byte("[maldrek]\nprofile = \"standard\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		resDot, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: dotHome}, false)
		if err != nil {
			t.Fatalf("BackfillUserConfig(dotfiles parent): %v", err)
		}
		if resDot.Action != "updated" {
			t.Errorf("action = %q, want updated", resDot.Action)
		}
		info, err := os.Stat(realFile)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %o, want 0600 preserved", info.Mode().Perm())
		}

		// WriteUserConfig with Force=true through dotfiles symlinked parent also succeeds and preserves os.Root containment.
		writeOpts := config.DefaultUserConfigInitOptions()
		writeOpts.Force = true
		if _, err := config.WriteUserConfig(ucPath, writeOpts); err != nil {
			t.Fatalf("WriteUserConfig(dotfiles parent force): %v", err)
		}

		// Leaf symlink refusal inside dotfiles dir.
		outside := filepath.Join(t.TempDir(), "outside.toml")
		if err := os.WriteFile(outside, []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(realFile); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, realFile); err != nil {
			t.Fatal(err)
		}
		if _, err := config.BackfillUserConfig(config.ResolveOptions{HomeDir: dotHome}, false); err == nil || !strings.Contains(err.Error(), "symlinked") {
			t.Errorf("BackfillUserConfig(leaf symlink in dotfiles dir): got %v, want symlinked error", err)
		}
	})

	t.Run("PERF-1 PERF-2 deep headers and many quoted keys linear time", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("[maldrek]\nschema_version = 2\nprofile = \"standard\"\n")
		b.WriteString("recommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n\n")
		// Deep 50-segment foreign header with 1,000 unescaped quoted keys.
		segs := make([]string, 50)
		for i := range segs {
			segs[i] = fmt.Sprintf("s%d", i)
		}
		b.WriteString("[")
		b.WriteString(strings.Join(segs, "."))
		b.WriteString("]\n")
		for i := 0; i < 1000; i++ {
			fmt.Fprintf(&b, "\"quoted_key_%04d\" = %d\n", i, i)
		}

		resPerf, err := config.BackfillProjectConfigTOML(b.String(), config.ConfigFilename)
		if err != nil {
			t.Fatalf("deep header + quoted keys backfill failed: %v", err)
		}
		if resPerf.Action != "updated" || !strings.HasPrefix(resPerf.Content, "#:schema "+config.SchemaURLProject) {
			t.Errorf("unexpected perf backfill result: action=%q", resPerf.Action)
		}
	})

	t.Run("user_git_push_policy_backfill_and_project_omission", func(t *testing.T) {
		// 1. User config missing [maldrek.git] appends [maldrek.git] with push_policy = "on-delivery".
		noGitUser := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n\n" +
			"[maldrek.hygiene]\nauto_clean_on_delivery = true\nreceipt_ttl_days = 14\nupdate_check = true\nupdate_check_ttl_hours = 24\n\n" +
			"[maldrek.bar]\nsecurity_audit_mode = \"auto\"\nsecurity_audit_paths = []\nperformance_audit_mode = \"auto\"\nperformance_audit_paths = []\nverifier_audit_mode = \"auto\"\nverifier_audit_paths = []\nrelease_audit_mode = \"auto\"\nrelease_audit_paths = []\ndocs_clarity_audit_mode = \"auto\"\ndocs_clarity_audit_paths = []\n\n" +
			"[maldrek.workflow]\nstate_machine = \"advisory\"\nplan_confirmation = \"auto\"\nsweep_gate = \"enforce\"\nindependent_triage = true\nfix_verify_mode = \"advisory\"\nsiblings_checked_mode = \"advisory\"\nfindings_hygiene_mode = \"enforce\"\nnon_convergence_mode = \"enforce\"\ntriage_architect_trigger = \"auto\"\n\n" +
			"[maldrek.specialists]\ntailor_missing = \"auto\"\nmin_match_score = 5.0\nttl_days = 30\ninstalled_stale_days = 90\nmodel_routing = \"recommended\"\ncoordinator_model_routing = \"advisory\"\narchitect_handoff = \"auto\"\nrequire_explicit_model = \"with_tier_map\"\nmodel_floor_enforcement = \"advisory\"\narchitect_provenance = \"advisory\"\ncoordinator_ack_pause = \"escalated\"\nsubagent_authority_enforcement = \"advisory\"\n\n" +
			"[maldrek.simplify]\nauto_sweep = true\ndedup_prescreen = true\nmin_lines = 8\ntest_min_lines = 15\nmin_tokens = 50\nignore_globs = []\n"
		resMissing, err := config.BackfillUserConfigTOML(noGitUser, config.UserConfigFilename)
		if err != nil {
			t.Fatalf("BackfillUserConfigTOML(missing git): %v", err)
		}
		wantGitChanges := []string{
			"removed retired key schema_version",
			"set #:schema " + config.SchemaURLUser,
			"added [maldrek.git] section with defaults",
		}
		if resMissing.Action != "updated" || !slices.Equal(resMissing.Changes, wantGitChanges) {
			t.Fatalf("missing git unexpected result: action=%q changes=%v, want %v", resMissing.Action, resMissing.Changes, wantGitChanges)
		}
		if !strings.Contains(resMissing.Content, "\n[maldrek.git]\npush_policy = \"on-delivery\"\n") {
			t.Errorf("missing git unexpected content:\n%s", resMissing.Content)
		}
		resMissing2, err := config.BackfillUserConfigTOML(resMissing.Content, config.UserConfigFilename)
		if err != nil || resMissing2.Action != "unchanged" || len(resMissing2.Changes) != 0 || resMissing2.Content != resMissing.Content {
			t.Errorf("missing git second run not idempotent: res=%+v err=%v", resMissing2, err)
		}

		// 2. Existing [maldrek.git] table preserves delivery_mode, blocked_staged_globs, comments, and CRLF.
		existingGitUser := "# User git settings\r\n" +
			"[maldrek]\r\nschema_version = 1\r\nprofile = \"standard\"\r\n\r\n" +
			"[maldrek.git]\r\n" +
			"# Keep delivery preference\r\n" +
			"delivery_mode = \"direct-merge\" # personal default\r\n" +
			"blocked_staged_globs = [\".env\", \"*.key\"]\r\n\r\n" +
			"[maldrek.hygiene]\r\nauto_clean_on_delivery = true\r\nreceipt_ttl_days = 14\r\nupdate_check = true\r\nupdate_check_ttl_hours = 24\r\n\r\n" +
			"[maldrek.workflow]\r\nstate_machine = \"advisory\"\r\nplan_confirmation = \"auto\"\r\nsweep_gate = \"enforce\"\r\nindependent_triage = true\r\nfix_verify_mode = \"advisory\"\r\nsiblings_checked_mode = \"advisory\"\r\nfindings_hygiene_mode = \"enforce\"\r\nnon_convergence_mode = \"enforce\"\r\ntriage_architect_trigger = \"auto\"\r\n\r\n" +
			"[maldrek.specialists]\r\ntailor_missing = \"auto\"\r\nmin_match_score = 5.0\r\nttl_days = 30\r\ninstalled_stale_days = 90\r\nmodel_routing = \"recommended\"\r\ncoordinator_model_routing = \"advisory\"\r\narchitect_handoff = \"auto\"\r\nrequire_explicit_model = \"with_tier_map\"\r\nmodel_floor_enforcement = \"advisory\"\r\narchitect_provenance = \"advisory\"\r\ncoordinator_ack_pause = \"escalated\"\r\nsubagent_authority_enforcement = \"advisory\"\r\n\r\n" +
			"[maldrek.bar]\r\nsecurity_audit_mode = \"auto\"\r\nsecurity_audit_paths = []\r\nperformance_audit_mode = \"auto\"\r\nperformance_audit_paths = []\r\nverifier_audit_mode = \"auto\"\r\nverifier_audit_paths = []\r\nrelease_audit_mode = \"auto\"\r\nrelease_audit_paths = []\r\ndocs_clarity_audit_mode = \"auto\"\r\ndocs_clarity_audit_paths = []\r\n\r\n" +
			"[maldrek.simplify]\r\nauto_sweep = true\r\ndedup_prescreen = true\r\nmin_lines = 8\r\ntest_min_lines = 15\r\nmin_tokens = 50\r\nignore_globs = []\r\n"
		resExisting, err := config.BackfillUserConfigTOML(existingGitUser, config.UserConfigFilename)
		if err != nil {
			t.Fatalf("BackfillUserConfigTOML(existing git): %v", err)
		}
		wantExistingChanges := []string{
			"removed retired key schema_version",
			"set #:schema " + config.SchemaURLUser,
			`added git.push_policy = "on-delivery"`,
		}
		if resExisting.Action != "updated" || !slices.Equal(resExisting.Changes, wantExistingChanges) {
			t.Fatalf("existing git unexpected result: action=%q changes=%v, want %v", resExisting.Action, resExisting.Changes, wantExistingChanges)
		}
		wantExistingSlice := "# Keep delivery preference\r\n" +
			"delivery_mode = \"direct-merge\" # personal default\r\n" +
			"blocked_staged_globs = [\".env\", \"*.key\"]\r\n" +
			"push_policy = \"on-delivery\"\r\n\r\n" +
			"[maldrek.hygiene]\r\n"
		if !strings.Contains(resExisting.Content, wantExistingSlice) {
			t.Errorf("existing git surgical insert did not preserve comments/keys/CRLF:\n%q", resExisting.Content)
		}
		resExisting2, err := config.BackfillUserConfigTOML(resExisting.Content, config.UserConfigFilename)
		if err != nil || resExisting2.Action != "unchanged" || resExisting2.Content != resExisting.Content {
			t.Errorf("existing git second run not idempotent: res=%+v err=%v", resExisting2, err)
		}

		// 3. Custom push_policy = "every-commit" is preserved untouched.
		customPPUser := strings.Replace(existingGitUser, "blocked_staged_globs = [\".env\", \"*.key\"]\r\n", "blocked_staged_globs = [\".env\", \"*.key\"]\r\npush_policy = \"every-commit\"\r\n", 1)
		resCustom, err := config.BackfillUserConfigTOML(customPPUser, config.UserConfigFilename)
		if err != nil {
			t.Fatalf("BackfillUserConfigTOML(custom push_policy): %v", err)
		}
		wantCustomChanges := []string{
			"removed retired key schema_version",
			"set #:schema " + config.SchemaURLUser,
		}
		if resCustom.Action != "updated" || !slices.Equal(resCustom.Changes, wantCustomChanges) || !strings.Contains(resCustom.Content, `push_policy = "every-commit"`) {
			t.Errorf("custom push_policy should remain untouched: action=%q changes=%v, want %v", resCustom.Action, resCustom.Changes, wantCustomChanges)
		}

		// 4. Dotted key git.delivery_mode inside [maldrek] inserts dotted git.push_policy; inline git table fails closed.
		dottedGitUser := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\ngit.delivery_mode = \"direct-merge\"\n\n" +
			"[maldrek.bar]\nsecurity_audit_mode = \"auto\"\nsecurity_audit_paths = []\nperformance_audit_mode = \"auto\"\nperformance_audit_paths = []\nverifier_audit_mode = \"auto\"\nverifier_audit_paths = []\nrelease_audit_mode = \"auto\"\nrelease_audit_paths = []\ndocs_clarity_audit_mode = \"auto\"\ndocs_clarity_audit_paths = []\n\n" +
			"[maldrek.specialists]\ntailor_missing = \"auto\"\nmin_match_score = 5.0\nttl_days = 30\ninstalled_stale_days = 90\nmodel_routing = \"recommended\"\ncoordinator_model_routing = \"advisory\"\narchitect_handoff = \"auto\"\n\n" +
			"[maldrek.simplify]\nauto_sweep = true\ndedup_prescreen = true\nmin_lines = 8\ntest_min_lines = 15\nmin_tokens = 50\nignore_globs = []\n"
		resDotted, err := config.BackfillUserConfigTOML(dottedGitUser, config.UserConfigFilename)
		if err != nil {
			t.Fatalf("BackfillUserConfigTOML(dotted git): %v", err)
		}
		if resDotted.Action != "updated" || !strings.Contains(resDotted.Content, "git.delivery_mode = \"direct-merge\"\ngit.push_policy = \"on-delivery\"\n") {
			t.Errorf("dotted git unexpected output:\n%s", resDotted.Content)
		}
		inlineGitUser := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\ngit = { delivery_mode = \"direct-merge\" }\n"
		if _, err := config.BackfillUserConfigTOML(inlineGitUser, config.UserConfigFilename); err == nil || !strings.Contains(err.Error(), "inline") {
			t.Errorf("expected inline git table backfill error, got: %v", err)
		}

		// 5. Fresh DumpUserConfig(DefaultUserConfigInitOptions()) emits [maldrek.git] push_policy = "on-delivery"
		//    and immediately returns unchanged on BackfillUserConfigTOML.
		freshUser, err := config.DumpUserConfig(config.DefaultUserConfigInitOptions())
		if err != nil {
			t.Fatalf("DumpUserConfig(defaults): %v", err)
		}
		if !strings.Contains(freshUser, "[maldrek.git]\npush_policy = \"on-delivery\"\n") {
			t.Errorf("DumpUserConfig(defaults) missing [maldrek.git] push_policy:\n%s", freshUser)
		}
		resFresh, err := config.BackfillUserConfigTOML(freshUser, config.UserConfigFilename)
		if err != nil || resFresh.Action != "unchanged" || len(resFresh.Changes) != 0 {
			t.Errorf("fresh DumpUserConfig should immediately pass backfill unchanged: res=%+v err=%v", resFresh, err)
		}

		// 6. BackfillProjectConfigTOML MUST NOT backfill git.push_policy into shared .maldrek.toml
		//    (writing it into shared config would shadow personal ~/.config/maldrek/config.toml preferences).
		projWithGit := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n\n[maldrek.git]\ndefault_branch = \"main\"\n"
		resProj, err := config.BackfillProjectConfigTOML(projWithGit, config.ConfigFilename)
		if err != nil {
			t.Fatalf("BackfillProjectConfigTOML(with git): %v", err)
		}
		if strings.Contains(resProj.Content, "push_policy") {
			t.Errorf("BackfillProjectConfigTOML must NOT write push_policy into shared .maldrek.toml:\n%s", resProj.Content)
		}
	})

	t.Run("unstable_ast_harnesses_arrays_and_catalog_string_variants", func(t *testing.T) {
		// 1. Multiline harnesses array with '#' comments (including ']' in comments) preserves layout & trailing comment.
		multilineHarnesses := "# Top comment\r\n" +
			"[maldrek]\r\n" +
			"profile = \"standard\"\r\n" +
			"harnesses = [\r\n" +
			"  # comment with ] decoy\r\n" +
			"  \"claude\", # inline ]\r\n" +
			"  \"codex\",\r\n" +
			"] # keep trailing\r\n" +
			"\r\n" +
			"[maldrek.docs]\r\n" +
			"intent = \"docs/intent.md\"\r\n"
		gotMulti, err := config.ReplaceTOMLHarnessesWithAll(multilineHarnesses)
		if err != nil {
			t.Fatalf("ReplaceTOMLHarnessesWithAll(multiline): %v", err)
		}
		if !strings.Contains(gotMulti, "harnesses = \"all\" # keep trailing\r\n") || !strings.Contains(gotMulti, "# Top comment\r\n") {
			t.Errorf("multiline harnesses rewrite unexpected:\n%q", gotMulti)
		}

		// 2. Root-level dotted maldrek.harnesses and quoted key.
		rootHarnesses := "maldrek.profile = \"standard\"\nmaldrek.\"harnesses\" = [\"claude\", \"codex\"] # keep\n"
		gotRoot, err := config.ReplaceTOMLHarnessesWithAll(rootHarnesses)
		if err != nil {
			t.Fatalf("ReplaceTOMLHarnessesWithAll(root dotted): %v", err)
		}
		if !strings.Contains(gotRoot, "maldrek.\"harnesses\" = \"all\" # keep\n") {
			t.Errorf("root dotted harnesses rewrite unexpected:\n%q", gotRoot)
		}

		// 3. Inline stewardkit table fails closed.
		if _, err := config.ReplaceTOMLHarnessesWithAll("stewardkit = { harnesses = [\"claude\"] }\n"); err == nil || !strings.Contains(err.Error(), "inline") {
			t.Errorf("expected inline table error from ReplaceTOMLHarnessesWithAll, got: %v", err)
		}

		// 4. Literal, multiline basic, and multiline literal retired recommended_specialist_catalog strings are stripped.
		legacyCat := "https://github.com/msitarzewski/agency-agents"
		catalogVariants := []struct {
			name string
			val  string
		}{
			{"literal", "'" + legacyCat + "'"},
			{"multiline_basic", "\"\"\"\n" + legacyCat + "\"\"\""},
			{"multiline_literal", "'''\n" + legacyCat + "'''"},
		}
		for _, tc := range catalogVariants {
			in := "[maldrek]\nprofile = \"standard\"\nrecommended_specialist_catalog = " + tc.val + " # keep\n"
			res, err := config.BackfillProjectConfigTOML(in, config.ConfigFilename)
			if err != nil {
				t.Fatalf("BackfillProjectConfigTOML(%s): %v", tc.name, err)
			}
			if strings.Contains(res.Content, "recommended_specialist_catalog =") {
				t.Errorf("%s catalog variant not stripped:\n%s", tc.name, res.Content)
			}
		}
	})
}

func TestSimplifyConfigValidationPrecedenceAndUserConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Profile-aware [maldrek.simplify] defaults across light, standard, and strict.
	for _, prof := range config.ValidProfiles {
		cfg, err := config.DefaultConfigForProfile(prof)
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(%q): %v", prof, err)
		}
		wantAutoSweep := prof != "light"
		wantDedup := prof != "light"
		if cfg.Simplify.AutoSweep != wantAutoSweep ||
			cfg.Simplify.DedupPrescreen != wantDedup ||
			cfg.Simplify.MinLines != config.DefaultSimplifyMinLines ||
			cfg.Simplify.TestMinLines != config.DefaultSimplifyTestMinLines ||
			cfg.Simplify.MinTokens != config.DefaultSimplifyMinTokens ||
			cfg.Simplify.IgnoreGlobs == nil || len(cfg.Simplify.IgnoreGlobs) != 0 {
			t.Errorf("profile %q Simplify = %+v, want auto_sweep=%v dedup=%v defaults", prof, cfg.Simplify, wantAutoSweep, wantDedup)
		}

		dict := cfg.ToDict()
		if dict.Simplify.AutoSweep != wantAutoSweep || dict.Simplify.DedupPrescreen != wantDedup || dict.Simplify.IgnoreGlobs == nil {
			t.Errorf("profile %q ToDict().Simplify = %+v", prof, dict.Simplify)
		}
		flatKeys := make(map[string]bool)
		for _, kv := range dict.FlatItems() {
			flatKeys[kv.Key] = true
		}
		for _, wantKey := range []string{
			"simplify.auto_sweep",
			"simplify.dedup_prescreen",
			"simplify.min_lines",
			"simplify.test_min_lines",
			"simplify.min_tokens",
			"simplify.ignore_globs",
		} {
			if !flatKeys[wantKey] {
				t.Errorf("profile %q FlatItems() missing %q", prof, wantKey)
			}
		}

		dumped, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(%q): %v", prof, err)
		}
		wantSimpTop := fmt.Sprintf("[maldrek.simplify]\nauto_sweep = %t\ndedup_prescreen = %t\n", wantAutoSweep, wantDedup)
		specIdx := strings.Index(dumped, "[maldrek.specialists]\n")
		simpIdx := strings.Index(dumped, wantSimpTop)
		if specIdx < 0 || simpIdx <= specIdx ||
			!strings.Contains(dumped, "min_lines = 8\n") ||
			!strings.Contains(dumped, "test_min_lines = 15\n") ||
			!strings.Contains(dumped, "min_tokens = 50\n") ||
			!strings.Contains(dumped, "ignore_globs = []\n") {
			t.Errorf("DumpConfig(%q) missing or misordered [maldrek.simplify]:\n%s", prof, dumped)
		}
	}

	// DefaultSimplifyConfig falls back to "standard" for unknown profile names.
	t.Run("default_simplify_unknown_profile_fallback", func(t *testing.T) {
		def := config.DefaultSimplifyConfig("unknown-profile")
		std := config.DefaultSimplifyConfig("standard")
		if def.AutoSweep != std.AutoSweep || def.DedupPrescreen != std.DedupPrescreen || !def.AutoSweep || !def.DedupPrescreen {
			t.Errorf("DefaultSimplifyConfig(unknown) = %+v, want standard %+v", def, std)
		}
	})

	// 2. Profile inheritance: light omits [maldrek.simplify] -> false (source=profile);
	//    light explicitly sets auto_sweep/dedup_prescreen = true -> true (source=shared);
	//    strict explicitly sets auto_sweep = false -> false (source=shared).
	lightOmitRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(lightOmitRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"light\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resLightOmit, err := config.ResolveWithSources(ctx, lightOmitRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
	if err != nil {
		t.Fatalf("ResolveWithSources(light omit): %v", err)
	}
	if resLightOmit.Config.Simplify.AutoSweep || resLightOmit.Sources["simplify.auto_sweep"] != "profile" ||
		resLightOmit.Config.Simplify.DedupPrescreen || resLightOmit.Sources["simplify.dedup_prescreen"] != "profile" {
		t.Errorf("light omitted simplify: auto_sweep=%v(%q) dedup=%v(%q), want false(profile)",
			resLightOmit.Config.Simplify.AutoSweep, resLightOmit.Sources["simplify.auto_sweep"],
			resLightOmit.Config.Simplify.DedupPrescreen, resLightOmit.Sources["simplify.dedup_prescreen"])
	}

	lightExplicitRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(lightExplicitRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"light\"\n\n[maldrek.simplify]\nauto_sweep = true\ndedup_prescreen = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resLightExplicit, err := config.ResolveWithSources(ctx, lightExplicitRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
	if err != nil {
		t.Fatalf("ResolveWithSources(light explicit): %v", err)
	}
	if !resLightExplicit.Config.Simplify.AutoSweep || resLightExplicit.Sources["simplify.auto_sweep"] != "shared" ||
		!resLightExplicit.Config.Simplify.DedupPrescreen || resLightExplicit.Sources["simplify.dedup_prescreen"] != "shared" {
		t.Errorf("light explicit simplify: auto_sweep=%v(%q) dedup=%v(%q), want true(shared)",
			resLightExplicit.Config.Simplify.AutoSweep, resLightExplicit.Sources["simplify.auto_sweep"],
			resLightExplicit.Config.Simplify.DedupPrescreen, resLightExplicit.Sources["simplify.dedup_prescreen"])
	}

	t.Run("strict_explicit_auto_sweep_false", func(t *testing.T) {
		strictExplicitRepo := t.TempDir()
		if err := os.WriteFile(filepath.Join(strictExplicitRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n\n[maldrek.simplify]\nauto_sweep = false\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		resStrict, err := config.ResolveWithSources(ctx, strictExplicitRepo, config.LoadOptions{DisableLocal: true, DisableUser: true})
		if err != nil {
			t.Fatalf("ResolveWithSources(strict explicit auto_sweep=false): %v", err)
		}
		if resStrict.Config.Simplify.AutoSweep || resStrict.Sources["simplify.auto_sweep"] != "shared" {
			t.Errorf("strict explicit auto_sweep: val=%v src=%q, want false/shared",
				resStrict.Config.Simplify.AutoSweep, resStrict.Sources["simplify.auto_sweep"])
		}
		if !resStrict.Config.Simplify.DedupPrescreen || resStrict.Sources["simplify.dedup_prescreen"] != "profile" {
			t.Errorf("strict omitted dedup_prescreen: val=%v src=%q, want true/profile",
				resStrict.Config.Simplify.DedupPrescreen, resStrict.Sources["simplify.dedup_prescreen"])
		}
	})

	// 3. Valid boundary overrides (min/max bounds and ignore_globs trimming/dedup).
	for _, tc := range []struct {
		name         string
		minLines     int
		testMinLines int
		minTokens    int
	}{
		{"lower_bounds", config.MinSimplifyLines, config.MinSimplifyLines, config.MinSimplifyTokens},
		{"upper_bounds", config.MaxSimplifyLines, config.MaxSimplifyLines, config.MaxSimplifyTokens},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			body := fmt.Sprintf(`[maldrek]
profile = "standard"

[maldrek.simplify]
auto_sweep = false
dedup_prescreen = false
min_lines = %d
test_min_lines = %d
min_tokens = %d
ignore_globs = ["  *.pb.go  ", "vendor/**", "*.pb.go"]
`, tc.minLines, tc.testMinLines, tc.minTokens)
			if err := os.WriteFile(filepath.Join(d, config.ConfigFilename), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := config.ResolveWithSources(ctx, d, config.LoadOptions{DisableLocal: true, DisableUser: true})
			if err != nil {
				t.Fatalf("ResolveWithSources(%s): %v", tc.name, err)
			}
			got := res.Config.Simplify
			if got.AutoSweep ||
				got.DedupPrescreen ||
				got.MinLines != tc.minLines ||
				got.TestMinLines != tc.testMinLines ||
				got.MinTokens != tc.minTokens ||
				!slices.Equal(got.IgnoreGlobs, []string{"*.pb.go", "vendor/**"}) {
				t.Errorf("%s: got Simplify=%+v", tc.name, got)
			}
			for _, k := range []string{
				"simplify.auto_sweep",
				"simplify.dedup_prescreen",
				"simplify.min_lines",
				"simplify.test_min_lines",
				"simplify.min_tokens",
				"simplify.ignore_globs",
			} {
				if res.Sources[k] != "shared" {
					t.Errorf("%s: Sources[%q] = %q, want shared", tc.name, k, res.Sources[k])
				}
			}
		})
	}

	// 4. Invalid Project Mode [maldrek.simplify] values all fail closed with *ConfigError.
	badCases := []struct {
		name string
		toml string
	}{
		{"unknown key", "[maldrek]\n[maldrek.simplify]\nunknown = true\n"},
		{"non-table", "[maldrek]\nsimplify = true\n"},
		{"auto_sweep string", "[maldrek]\n[maldrek.simplify]\nauto_sweep = \"true\"\n"},
		{"auto_sweep int", "[maldrek]\n[maldrek.simplify]\nauto_sweep = 1\n"},
		{"dedup_prescreen string", "[maldrek]\n[maldrek.simplify]\ndedup_prescreen = \"true\"\n"},
		{"dedup_prescreen int", "[maldrek]\n[maldrek.simplify]\ndedup_prescreen = 1\n"},
		{"min_lines below min", "[maldrek]\n[maldrek.simplify]\nmin_lines = 2\n"},
		{"min_lines zero", "[maldrek]\n[maldrek.simplify]\nmin_lines = 0\n"},
		{"min_lines negative", "[maldrek]\n[maldrek.simplify]\nmin_lines = -1\n"},
		{"min_lines above max", "[maldrek]\n[maldrek.simplify]\nmin_lines = 201\n"},
		{"min_lines float", "[maldrek]\n[maldrek.simplify]\nmin_lines = 8.5\n"},
		{"min_lines string", "[maldrek]\n[maldrek.simplify]\nmin_lines = \"8\"\n"},
		{"min_lines bool", "[maldrek]\n[maldrek.simplify]\nmin_lines = true\n"},
		{"test_min_lines below min", "[maldrek]\n[maldrek.simplify]\ntest_min_lines = 2\n"},
		{"test_min_lines above max", "[maldrek]\n[maldrek.simplify]\ntest_min_lines = 201\n"},
		{"test_min_lines float", "[maldrek]\n[maldrek.simplify]\ntest_min_lines = 15.5\n"},
		{"test_min_lines string", "[maldrek]\n[maldrek.simplify]\ntest_min_lines = \"15\"\n"},
		{"min_tokens below min", "[maldrek]\n[maldrek.simplify]\nmin_tokens = 9\n"},
		{"min_tokens zero", "[maldrek]\n[maldrek.simplify]\nmin_tokens = 0\n"},
		{"min_tokens above max", "[maldrek]\n[maldrek.simplify]\nmin_tokens = 2001\n"},
		{"min_tokens float", "[maldrek]\n[maldrek.simplify]\nmin_tokens = 50.5\n"},
		{"min_tokens string", "[maldrek]\n[maldrek.simplify]\nmin_tokens = \"50\"\n"},
		{"ignore_globs non-list", "[maldrek]\n[maldrek.simplify]\nignore_globs = \"*.pb.go\"\n"},
		{"ignore_globs non-string elem", "[maldrek]\n[maldrek.simplify]\nignore_globs = [42]\n"},
		{"ignore_globs empty elem", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"\"]\n"},
		{"ignore_globs whitespace elem", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"   \"]\n"},
		{"ignore_globs NUL", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\u0000.go\"]\n"},
		{"ignore_globs LF", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\n.go\"]\n"},
		{"ignore_globs CR", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\r.go\"]\n"},
		{"ignore_globs TAB", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\t.go\"]\n"},
		{"ignore_globs ESC", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\u001b.go\"]\n"},
		{"ignore_globs DEL", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"gen\\u007f.go\"]\n"},
		{"ignore_globs posix abs", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"/etc/*\"]\n"},
		{"ignore_globs windows drive abs", "[maldrek]\n[maldrek.simplify]\nignore_globs = ['C:\\gen\\*']\n"},
		{"ignore_globs windows drive rel", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"C:gen/*\"]\n"},
		{"ignore_globs unc", "[maldrek]\n[maldrek.simplify]\nignore_globs = ['\\\\server\\share\\*']\n"},
		{"ignore_globs dotdot", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"../outside/*\"]\n"},
		{"ignore_globs nested dotdot", "[maldrek]\n[maldrek.simplify]\nignore_globs = [\"a/../b/*\"]\n"},
		{"ignore_globs backslash dotdot", "[maldrek]\n[maldrek.simplify]\nignore_globs = ['a\\..\\b\\*']\n"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if err := os.WriteFile(filepath.Join(d, config.ConfigFilename), []byte(tc.toml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, d, config.LoadOptions{DisableLocal: true, DisableUser: true})
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("%s: expected *ConfigError, got %T: %v", tc.name, err, err)
			}
		})
	}

	// 5. .maldrek.local.toml MUST lock out [maldrek.simplify] (including auto_sweep).
	t.Run("local_config_locks_out_simplify_auto_sweep", func(t *testing.T) {
		for _, localBody := range []string{
			"[maldrek.simplify]\ndedup_prescreen = false\n",
			"[maldrek.simplify]\nauto_sweep = false\n",
		} {
			localLockRepo := t.TempDir()
			if err := os.WriteFile(filepath.Join(localLockRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(localLockRepo, config.LocalConfigFilename), []byte(localBody), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(ctx, localLockRepo, config.LoadOptions{DisableUser: true})
			if err != nil {
				t.Fatalf("expected OD-1 [maldrek.simplify] in local config (%q) to be allowed, got: %v", localBody, err)
			}
		}
	})

	// 6. User config: profile-aware DumpUserConfig, Global Mode inheritance, Project Mode isolation, and ModeExcluded.
	lightUCOpts := config.DefaultUserConfigInitOptions()
	lightUCOpts.Profile = "light"
	lightUCTOML, err := config.DumpUserConfig(lightUCOpts)
	if err != nil {
		t.Fatalf("DumpUserConfig(light): %v", err)
	}
	if !strings.Contains(lightUCTOML, "[maldrek.simplify]\nmin_lines = 8\ntest_min_lines = 15\nmin_tokens = 50\nignore_globs = []\n") ||
		strings.Contains(lightUCTOML, "auto_sweep") ||
		strings.Contains(lightUCTOML, "dedup_prescreen") {
		t.Errorf("DumpUserConfig(light) unexpected simplify section (profile-varying auto_sweep/dedup_prescreen must be omitted):\n%s", lightUCTOML)
	}

	userHome := t.TempDir()
	exclRepo := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: userHome})
	if err != nil {
		t.Fatal(err)
	}
	autoSweepOff := false
	dedupOff := false
	minL := 12
	testMinL := 25
	minT := 80
	ucOpts := config.DefaultUserConfigInitOptions()
	ucOpts.SimplifyAutoSweep = &autoSweepOff
	ucOpts.SimplifyDedupPrescreen = &dedupOff
	ucOpts.SimplifyMinLines = &minL
	ucOpts.SimplifyTestMinLines = &testMinL
	ucOpts.SimplifyMinTokens = &minT
	ucOpts.SimplifyIgnoreGlobs = []string{"*.pb.go", "generated/**"}
	ucOpts.HasSimplifyIgnoreGlobs = true
	ucOpts.ExcludePaths = []string{exclRepo}
	if _, err := config.WriteUserConfig(ucPath, ucOpts); err != nil {
		t.Fatalf("WriteUserConfig: %v", err)
	}

	// Verify UserConfig.ToMap() and FlatItems() expose simplify keys.
	ucLoaded, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("LoadUserConfig: %v", err)
	}
	ucMap := ucLoaded.ToMap()
	if _, ok := ucMap["simplify"].(map[string]any); !ok {
		t.Errorf("UserConfig.ToMap() missing simplify map: %+v", ucMap)
	}
	ucFlat := make(map[string]bool)
	for _, kv := range ucLoaded.FlatItems() {
		ucFlat[kv.Key] = true
	}
	if !ucFlat["simplify.auto_sweep"] || !ucFlat["simplify.dedup_prescreen"] || !ucFlat["simplify.min_lines"] || !ucFlat["simplify.ignore_globs"] {
		t.Errorf("UserConfig.FlatItems() missing simplify keys: %+v", ucFlat)
	}

	// Global Mode inherits all 6 user [maldrek.simplify] keys.
	globalRepo := t.TempDir()
	gRes, err := config.ResolveWithSources(ctx, globalRepo, config.LoadOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("ResolveWithSources(global): %v", err)
	}
	if gRes.Config.Mode != config.ModeGlobal ||
		gRes.Config.Simplify.AutoSweep ||
		gRes.Config.Simplify.DedupPrescreen ||
		gRes.Config.Simplify.MinLines != 12 ||
		gRes.Config.Simplify.TestMinLines != 25 ||
		gRes.Config.Simplify.MinTokens != 80 ||
		!slices.Equal(gRes.Config.Simplify.IgnoreGlobs, []string{"*.pb.go", "generated/**"}) {
		t.Errorf("Global Mode Simplify mismatch: %+v", gRes.Config.Simplify)
	}
	for _, k := range []string{
		"simplify.auto_sweep",
		"simplify.dedup_prescreen",
		"simplify.min_lines",
		"simplify.test_min_lines",
		"simplify.min_tokens",
		"simplify.ignore_globs",
	} {
		if gRes.Sources[k] != "user" {
			t.Errorf("Global Mode Sources[%q] = %q, want user", k, gRes.Sources[k])
		}
		if !slices.Contains(gRes.Config.UserOverrides, k) {
			t.Errorf("Global Mode UserOverrides missing %q: %v", k, gRes.Config.UserOverrides)
		}
	}

	// OD-1: Project Mode (with [maldrek.simplify] omitted) falls back to user config's [maldrek.simplify] (exact 45-key mirror).
	projRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(projRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pRes, err := config.ResolveWithSources(ctx, projRepo, config.LoadOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("ResolveWithSources(project): %v", err)
	}
	if pRes.Config.Simplify.AutoSweep ||
		pRes.Config.Simplify.DedupPrescreen ||
		pRes.Config.Simplify.MinLines != 12 ||
		pRes.Config.Simplify.TestMinLines != 25 ||
		pRes.Config.Simplify.MinTokens != 80 ||
		!slices.Equal(pRes.Config.Simplify.IgnoreGlobs, []string{"*.pb.go", "generated/**"}) {
		t.Errorf("Project Mode Simplify OD-1 fallback mismatch: got %+v", pRes.Config.Simplify)
	}
	if pRes.Sources["simplify.auto_sweep"] != "user" ||
		pRes.Sources["simplify.dedup_prescreen"] != "user" ||
		pRes.Sources["simplify.min_lines"] != "user" ||
		pRes.Sources["simplify.test_min_lines"] != "user" ||
		pRes.Sources["simplify.min_tokens"] != "user" ||
		pRes.Sources["simplify.ignore_globs"] != "user" {
		t.Errorf("Project Mode Simplify sources expected user (OD-1): %+v", pRes.Sources)
	}

	// Excluded Mode resolves cleanly without loading local overrides.
	exclRes, err := config.ResolveWithSources(ctx, exclRepo, config.LoadOptions{HomeDir: userHome})
	if err != nil {
		t.Fatalf("ResolveWithSources(excluded): %v", err)
	}
	if exclRes.Config.Mode != config.ModeExcluded {
		t.Errorf("excluded Mode = %q, want %q", exclRes.Config.Mode, config.ModeExcluded)
	}

	// Invalid user config [maldrek.simplify] fails closed with *ConfigError.
	for _, badBody := range []string{
		"[maldrek]\nprofile = \"standard\"\n\n[maldrek.simplify]\nmin_lines = 1\n",
		"[maldrek]\nprofile = \"standard\"\n\n[maldrek.simplify]\nauto_sweep = \"yes\"\n",
	} {
		badUserHome := t.TempDir()
		badUCPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: badUserHome})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(badUCPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badUCPath, []byte(badBody), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: badUserHome})
		var badUCErr *config.ConfigError
		if !errors.As(err, &badUCErr) {
			t.Errorf("invalid user [maldrek.simplify] (%q) expected *ConfigError, got: %v", badBody, err)
		}
	}
}

func TestBackfillSimplifyProjectAndUserConfigTOML(t *testing.T) {
	t.Parallel()

	// 1. Profile-aware backfill across light, standard, strict, and omitted profile (both project & user).
	profileCases := []struct {
		name      string
		profileLn string
		wantDedup bool
	}{
		{"light", "profile = \"light\"\n", false},
		{"standard", "profile = \"standard\"\n", true},
		{"strict", "profile = \"strict\"\n", true},
		{"omitted_defaults_standard", "", true},
	}
	for _, tc := range profileCases {
		profileName := tc.name
		if profileName == "omitted_defaults_standard" {
			profileName = "standard"
		}
		wfDef := config.DefaultWorkflowConfigForProfile(profileName)
		wfBlock := fmt.Sprintf(
			"\n[maldrek.workflow]\nstate_machine = %q\nplan_confirmation = %q\nsweep_gate = %q\nindependent_triage = %t\nfix_verify_mode = %q\nsiblings_checked_mode = %q\nfindings_hygiene_mode = %q\nnon_convergence_mode = %q\ntriage_architect_trigger = %q\n",
			wfDef.StateMachine, wfDef.PlanConfirmation, wfDef.SweepGate, wfDef.IndependentTriage,
			wfDef.FixVerifyMode, wfDef.SiblingsCheckedMode, wfDef.FindingsHygieneMode, wfDef.NonConvergenceMode, wfDef.TriageArchitectTrigger,
		)
		specDef := config.DefaultSpecialistsConfigForProfile(profileName)
		specExtra := fmt.Sprintf(
			"require_explicit_model = %q\nmodel_floor_enforcement = %q\narchitect_provenance = %q\ncoordinator_ack_pause = %q\nsubagent_authority_enforcement = %q\n",
			specDef.RequireExplicitModel, specDef.ModelFloorEnforcement, specDef.ArchitectProvenance, specDef.CoordinatorAckPause, specDef.SubagentAuthorityEnforcement,
		)
		t.Run("project_"+tc.name, func(t *testing.T) {
			in := "[maldrek]\nschema_version = 1\n" + tc.profileLn +
				"\n[maldrek.hygiene]\nauto_clean_on_delivery = true\nreceipt_ttl_days = 14\nupdate_check = true\nupdate_check_ttl_hours = 24\n" +
				"\n[maldrek.bar]\nsecurity_audit_mode = \"auto\"\nsecurity_audit_paths = []\nperformance_audit_mode = \"auto\"\nperformance_audit_paths = []\nverifier_audit_mode = \"auto\"\nverifier_audit_paths = []\nrelease_audit_mode = \"auto\"\nrelease_audit_paths = []\ndocs_clarity_audit_mode = \"auto\"\ndocs_clarity_audit_paths = []\n" +
				"\n[maldrek.specialists]\ntailor_missing = \"auto\"\nstorage = \"cache\"\nrepo_dir = \".maldrek/specialists\"\nmin_match_score = 5.0\nttl_days = 30\ninstalled_stale_days = 90\narchitect_handoff = \"auto\"\n"
			res, err := config.BackfillProjectConfigTOML(in, config.ConfigFilename)
			if err != nil {
				t.Fatalf("BackfillProjectConfigTOML(%s): %v", tc.name, err)
			}
			wantChanges := []string{
				"removed retired key schema_version",
				"set #:schema " + config.SchemaURLProject,
				"added [maldrek.simplify] section with defaults",
			}
			if res.Action != "updated" || !slices.Equal(res.Changes, wantChanges) {
				t.Fatalf("unexpected changes for %s: action=%q changes=%v, want %v", tc.name, res.Action, res.Changes, wantChanges)
			}
			wantLines := fmt.Sprintf("auto_sweep = %t\ndedup_prescreen = %t\n", tc.wantDedup, tc.wantDedup)
			if !strings.Contains(res.Content, "[maldrek.simplify]\n"+wantLines+"min_lines = 8\ntest_min_lines = 15\nmin_tokens = 50\nignore_globs = []\n") {
				t.Errorf("%s: unexpected content:\n%s", tc.name, res.Content)
			}
			if res.Config == nil || res.Config.Simplify.AutoSweep != tc.wantDedup || res.Config.Simplify.DedupPrescreen != tc.wantDedup {
				t.Errorf("%s: validated Simplify=(auto_sweep=%v, dedup=%v), want %v", tc.name, res.Config.Simplify.AutoSweep, res.Config.Simplify.DedupPrescreen, tc.wantDedup)
			}
			// Idempotent second run
			res2, err := config.BackfillProjectConfigTOML(res.Content, config.ConfigFilename)
			if err != nil || res2.Action != "unchanged" || len(res2.Changes) != 0 || res2.Content != res.Content {
				t.Errorf("%s: second run not idempotent: res=%+v err=%v", tc.name, res2, err)
			}
		})

		t.Run("user_"+tc.name, func(t *testing.T) {
			in := "[maldrek]\nschema_version = 1\n" + tc.profileLn +
				"\n[maldrek.git]\npush_policy = \"on-delivery\"\n" +
				"\n[maldrek.hygiene]\nauto_clean_on_delivery = true\nreceipt_ttl_days = 14\nupdate_check = true\nupdate_check_ttl_hours = 24\n" +
				"\n[maldrek.bar]\nsecurity_audit_mode = \"auto\"\nsecurity_audit_paths = []\nperformance_audit_mode = \"auto\"\nperformance_audit_paths = []\nverifier_audit_mode = \"auto\"\nverifier_audit_paths = []\nrelease_audit_mode = \"auto\"\nrelease_audit_paths = []\ndocs_clarity_audit_mode = \"auto\"\ndocs_clarity_audit_paths = []\n" +
				wfBlock +
				"\n[maldrek.specialists]\ntailor_missing = \"auto\"\nmin_match_score = 5.0\nttl_days = 30\ninstalled_stale_days = 90\nmodel_routing = \"recommended\"\ncoordinator_model_routing = \"advisory\"\narchitect_handoff = \"auto\"\n" + specExtra
			res, err := config.BackfillUserConfigTOML(in, config.UserConfigFilename)
			if err != nil {
				t.Fatalf("BackfillUserConfigTOML(%s): %v", tc.name, err)
			}
			wantUserChanges := []string{
				"removed retired key schema_version",
				"set #:schema " + config.SchemaURLUser,
				"added [maldrek.simplify] section with defaults",
			}
			if res.Action != "updated" || !slices.Equal(res.Changes, wantUserChanges) {
				t.Fatalf("unexpected user changes for %s: action=%q changes=%v, want %v", tc.name, res.Action, res.Changes, wantUserChanges)
			}
			if !strings.Contains(res.Content, "[maldrek.simplify]\nmin_lines = 8\ntest_min_lines = 15\nmin_tokens = 50\nignore_globs = []\n") ||
				strings.Contains(res.Content, "auto_sweep =") ||
				strings.Contains(res.Content, "dedup_prescreen =") {
				t.Errorf("%s: unexpected user content (profile-varying auto_sweep/dedup_prescreen must not be backfilled):\n%s", tc.name, res.Content)
			}
			res2, err := config.BackfillUserConfigTOML(res.Content, config.UserConfigFilename)
			if err != nil || res2.Action != "unchanged" || len(res2.Changes) != 0 || res2.Content != res.Content {
				t.Errorf("%s: user second run not idempotent: res=%+v err=%v", tc.name, res2, err)
			}
		})
	}

	// 2. Partial [maldrek.simplify] table with comments, CRLF, and multiline string decoy.
	t.Run("partial_table_crlf_comments_and_decoy", func(t *testing.T) {
		in := "# Top comment\r\n" +
			"[maldrek]\r\n" +
			"profile = \"light\"\r\n" +
			"copilot_apply_to = \"\"\"\r\n" +
			"[maldrek.simplify]\r\n" +
			"min_lines = 99\r\n" +
			"\"\"\"\r\n" +
			"\r\n" +
			"[maldrek.hygiene]\r\n" +
			"auto_clean_on_delivery = true\r\n" +
			"receipt_ttl_days = 14\r\n" +
			"update_check = true\r\n" +
			"update_check_ttl_hours = 24\r\n" +
			"\r\n" +
			"[maldrek.bar]\r\n" +
			"security_audit_mode = \"auto\"\r\n" +
			"security_audit_paths = []\r\n" +
			"performance_audit_mode = \"auto\"\r\n" +
			"performance_audit_paths = []\r\n" +
			"verifier_audit_mode = \"off\"\r\n" +
			"verifier_audit_paths = []\r\n" +
			"release_audit_mode = \"off\"\r\n" +
			"release_audit_paths = []\r\n" +
			"docs_clarity_audit_mode = \"off\"\r\n" +
			"docs_clarity_audit_paths = []\r\n" +
			"\r\n" +
			"[maldrek.simplify]\r\n" +
			"# Keep custom thresholds\r\n" +
			"min_lines = 12 # custom\r\n" +
			"ignore_globs = [\"vendor/**\"]\r\n" +
			"\r\n" +
			"[maldrek.specialists]\r\n" +
			"tailor_missing = \"auto\"\r\n" +
			"storage = \"cache\"\r\n" +
			"repo_dir = \".maldrek/specialists\"\r\n" +
			"min_match_score = 5.0\r\n" +
			"ttl_days = 30\r\n" +
			"installed_stale_days = 90\r\n" +
			"architect_handoff = \"off\"\r\n"

		res, err := config.BackfillProjectConfigTOML(in, config.ConfigFilename)
		if err != nil {
			t.Fatalf("BackfillProjectConfigTOML(partial simplify): %v", err)
		}
		if res.Action != "updated" || len(res.Changes) != 5 {
			t.Fatalf("unexpected partial changes: action=%q changes=%v", res.Action, res.Changes)
		}
		if !strings.Contains(res.Content, "min_lines = 12 # custom\r\nignore_globs = [\"vendor/**\"]\r\nauto_sweep = false\r\ndedup_prescreen = false\r\ntest_min_lines = 15\r\nmin_tokens = 50\r\n\r\n[maldrek.specialists]\r\n") {
			t.Errorf("partial simplify insertion did not preserve CRLF/comments/layout:\n%q", res.Content)
		}
		if res.Config.Simplify.MinLines != 12 || res.Config.Simplify.AutoSweep || res.Config.Simplify.DedupPrescreen || !slices.Equal(res.Config.Simplify.IgnoreGlobs, []string{"vendor/**"}) {
			t.Errorf("partial simplify validated config mismatch: %+v", res.Config.Simplify)
		}
	})

	// 2b. Surgical backfill of ONLY missing auto_sweep into an existing v1.2 [maldrek.simplify]
	//     table for BOTH project .maldrek.toml and user config.toml across light/standard/strict.
	t.Run("surgical_auto_sweep_into_existing_simplify_table", func(t *testing.T) {
		assertSurgicalAutoSweep := func(
			t *testing.T,
			label string,
			in string,
			wantAutoSweep bool,
			wantSubstrings []string,
			backfill func(string, string) (*config.BackfillResult, error),
			filename string,
		) *config.BackfillResult {
			t.Helper()
			res, err := backfill(in, filename)
			if err != nil {
				t.Fatalf("%s backfill failed: %v", label, err)
			}
			wantChange := fmt.Sprintf("added simplify.auto_sweep = %t", wantAutoSweep)
			if res.Action != "updated" || !slices.Equal(res.Changes, []string{wantChange}) {
				t.Fatalf("%s: action=%q changes=%v, want [%q]", label, res.Action, res.Changes, wantChange)
			}
			for _, sub := range wantSubstrings {
				if !strings.Contains(res.Content, sub) {
					t.Errorf("%s surgical insert did not preserve comments/values/EOL (missing %q):\n%q", label, sub, res.Content)
				}
			}
			res2, err := backfill(res.Content, filename)
			if err != nil || res2.Action != "unchanged" || len(res2.Changes) != 0 || res2.Content != res.Content {
				t.Errorf("%s second run not idempotent: res=%+v err=%v", label, res2, err)
			}
			return res
		}

		for _, tc := range []struct {
			profile       string
			wantAutoSweep bool
			eol           string
		}{
			{"light", false, "\n"},
			{"standard", true, "\r\n"},
			{"strict", true, "\n"},
		} {
			t.Run("project_"+tc.profile, func(t *testing.T) {
				eol := tc.eol
				in := strings.Join([]string{
					"#:schema " + config.SchemaURLProject,
					"# Existing project config",
					"[maldrek]",
					`profile = "` + tc.profile + `"`,
					"",
					"[maldrek.hygiene]",
					"auto_clean_on_delivery = true",
					"receipt_ttl_days = 14",
					"update_check = true",
					"update_check_ttl_hours = 24",
					"",
					"[maldrek.bar]",
					`security_audit_mode = "auto"`,
					`security_audit_paths = []`,
					`performance_audit_mode = "auto"`,
					`performance_audit_paths = []`,
					`verifier_audit_mode = "auto"`,
					`verifier_audit_paths = []`,
					`release_audit_mode = "auto"`,
					`release_audit_paths = []`,
					`docs_clarity_audit_mode = "auto"`,
					`docs_clarity_audit_paths = []`,
					"",
					"[maldrek.specialists]",
					`tailor_missing = "auto"`,
					`storage = "cache"`,
					`repo_dir = ".maldrek/specialists"`,
					"min_match_score = 5.0",
					"ttl_days = 30",
					"installed_stale_days = 90",
					`architect_handoff = "auto"`,
					"",
					"[maldrek.simplify]",
					"# Existing simplify comment",
					"dedup_prescreen = true",
					"min_lines = 10 # custom threshold",
					"test_min_lines = 20",
					"min_tokens = 60",
					`ignore_globs = ["*.pb.go"]`,
				}, eol) + eol

				wantTail := `ignore_globs = ["*.pb.go"]` + eol + fmt.Sprintf("auto_sweep = %t", tc.wantAutoSweep) + eol
				res := assertSurgicalAutoSweep(
					t,
					"project "+tc.profile,
					in,
					tc.wantAutoSweep,
					[]string{
						"# Existing simplify comment" + eol,
						"min_lines = 10 # custom threshold" + eol,
						wantTail,
					},
					config.BackfillProjectConfigTOML,
					config.ConfigFilename,
				)
				if res.Config == nil ||
					res.Config.Simplify.AutoSweep != tc.wantAutoSweep ||
					!res.Config.Simplify.DedupPrescreen ||
					res.Config.Simplify.MinLines != 10 ||
					res.Config.Simplify.TestMinLines != 20 ||
					res.Config.Simplify.MinTokens != 60 {
					t.Errorf("project %s validated Simplify mismatch: %+v", tc.profile, res.Config.Simplify)
				}
			})

			t.Run("user_"+tc.profile, func(t *testing.T) {
				eol := tc.eol
				wfDef := config.DefaultWorkflowConfigForProfile(tc.profile)
				specDef := config.DefaultSpecialistsConfigForProfile(tc.profile)
				in := strings.Join([]string{
					"# Existing user config",
					"[maldrek]",
					"schema_version = 1",
					`profile = "` + tc.profile + `"`,
					"",
					"[maldrek.git]",
					`push_policy = "on-delivery"`,
					"",
					"[maldrek.hygiene]",
					"auto_clean_on_delivery = true",
					"receipt_ttl_days = 14",
					"update_check = true",
					"update_check_ttl_hours = 24",
					"",
					"[maldrek.bar]",
					`security_audit_mode = "auto"`,
					`security_audit_paths = []`,
					`performance_audit_mode = "auto"`,
					`performance_audit_paths = []`,
					`verifier_audit_paths = []`,
					`release_audit_paths = []`,
					`docs_clarity_audit_paths = []`,
					"",
					"[maldrek.workflow]",
					fmt.Sprintf("state_machine = %q", wfDef.StateMachine),
					fmt.Sprintf("plan_confirmation = %q", wfDef.PlanConfirmation),
					fmt.Sprintf("sweep_gate = %q", wfDef.SweepGate),
					fmt.Sprintf("independent_triage = %t", wfDef.IndependentTriage),
					fmt.Sprintf("fix_verify_mode = %q", wfDef.FixVerifyMode),
					fmt.Sprintf("siblings_checked_mode = %q", wfDef.SiblingsCheckedMode),
					fmt.Sprintf("findings_hygiene_mode = %q", wfDef.FindingsHygieneMode),
					fmt.Sprintf("non_convergence_mode = %q", wfDef.NonConvergenceMode),
					fmt.Sprintf("triage_architect_trigger = %q", wfDef.TriageArchitectTrigger),
					"",
					"[maldrek.specialists]",
					`tailor_missing = "auto"`,
					"min_match_score = 5.0",
					"ttl_days = 30",
					"installed_stale_days = 90",
					`model_routing = "recommended"`,
					`coordinator_model_routing = "advisory"`,
					fmt.Sprintf("require_explicit_model = %q", specDef.RequireExplicitModel),
					fmt.Sprintf("model_floor_enforcement = %q", specDef.ModelFloorEnforcement),
					fmt.Sprintf("architect_provenance = %q", specDef.ArchitectProvenance),
					fmt.Sprintf("coordinator_ack_pause = %q", specDef.CoordinatorAckPause),
					fmt.Sprintf("subagent_authority_enforcement = %q", specDef.SubagentAuthorityEnforcement),
					"",
					"[maldrek.simplify]",
					"# Existing user simplify comment",
					"dedup_prescreen = false",
					"min_lines = 11",
					"test_min_lines = 18",
					"min_tokens = 55",
					`ignore_globs = ["vendor/**"]`,
				}, eol) + eol

				// User config backfill must NOT stamp profile-varying auto_sweep (or verifier/release/architect_handoff).
				res, err := config.BackfillUserConfigTOML(in, config.UserConfigFilename)
				if err != nil {
					t.Fatalf("user %s backfill failed: %v", tc.profile, err)
				}
				wantUserMig := []string{
					"removed retired key schema_version",
					"set #:schema " + config.SchemaURLUser,
				}
				if res.Action != "updated" || !slices.Equal(res.Changes, wantUserMig) {
					t.Errorf("user %s backfill must leave omitted profile-varying keys untouched: action=%q changes=%v, want %v", tc.profile, res.Action, res.Changes, wantUserMig)
				}
			})
		}
	})

	// 3. Dotted keys in [maldrek] and at root.
	t.Run("dotted_keys_in_wk_and_root", func(t *testing.T) {
		inWK := "[maldrek]\nprofile = \"light\"\nsimplify.min_lines = 10\n"
		resWK, err := config.BackfillProjectConfigTOML(inWK, config.ConfigFilename)
		if err != nil {
			t.Fatalf("BackfillProjectConfigTOML(dotted in wk): %v", err)
		}
		if !strings.Contains(resWK.Content, "simplify.min_lines = 10\nsimplify.auto_sweep = false\nsimplify.dedup_prescreen = false\nsimplify.test_min_lines = 15\nsimplify.min_tokens = 50\nsimplify.ignore_globs = []\n") {
			t.Errorf("unexpected dotted-in-wk output:\n%s", resWK.Content)
		}

		inRoot := "maldrek.profile = \"standard\"\nmaldrek.simplify.min_lines = 11\n"
		resRoot, err := config.BackfillProjectConfigTOML(inRoot, config.ConfigFilename)
		if err != nil {
			t.Fatalf("BackfillProjectConfigTOML(root dotted): %v", err)
		}
		if !strings.Contains(resRoot.Content, "maldrek.simplify.min_lines = 11\nmaldrek.simplify.auto_sweep = true\nmaldrek.simplify.dedup_prescreen = true\n") ||
			resRoot.Config.Simplify.MinLines != 11 {
			t.Errorf("unexpected root dotted output:\n%s", resRoot.Content)
		}
	})

	// 4. Inline [maldrek].simplify table fails closed with actionable *ConfigError.
	t.Run("inline_table_fails_closed", func(t *testing.T) {
		in := "[maldrek]\nprofile = \"standard\"\nsimplify = { min_lines = 10 }\n"
		_, err := config.BackfillProjectConfigTOML(in, config.ConfigFilename)
		var cfgErr *config.ConfigError
		if !errors.As(err, &cfgErr) || !strings.Contains(err.Error(), "inline") || !strings.Contains(err.Error(), "simplify") {
			t.Errorf("expected inline simplify *ConfigError, got: %v", err)
		}
	})

	// 5. Reversed ordering: [maldrek.simplify] before [maldrek.specialists] before [maldrek] legacy catalog.
	t.Run("simplify_before_specialists_before_catalog", func(t *testing.T) {
		in := "[maldrek.simplify]\nmin_lines = 9\n\n[maldrek.specialists]\ntailor_missing = \"prompt\"\n\n[maldrek]\nprofile = \"strict\"\nrecommended_specialist_catalog = \"https://github.com/msitarzewski/agency-agents\"\n"
		res, err := config.BackfillProjectConfigTOML(in, config.ConfigFilename)
		if err != nil {
			t.Fatalf("reversed order backfill failed: %v", err)
		}
		if res.Action != "updated" ||
			res.Config.Specialists.TailorMissing != "prompt" ||
			res.Config.Specialists.TTLDays != 30 ||
			res.Config.Simplify.MinLines != 9 ||
			!res.Config.Simplify.AutoSweep ||
			!res.Config.Simplify.DedupPrescreen ||
			res.Config.Simplify.MinTokens != 50 {
			t.Errorf("unexpected reversed order result: cfg=%+v\n%s", res.Config, res.Content)
		}
		res2, err := config.BackfillProjectConfigTOML(res.Content, config.ConfigFilename)
		if err != nil || res2.Action != "unchanged" {
			t.Errorf("reversed order second run not idempotent: res=%+v err=%v", res2, err)
		}
	})
}

func TestBarAuditModeAndPathsConfigValidationPrecedenceAndBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	writeTestFile := func(t *testing.T, p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	t.Run("defaults_and_harmonization", func(t *testing.T) {
		t.Parallel()
		for _, prof := range config.ValidProfiles {
			cfg, err := config.DefaultConfigForProfile(prof)
			if err != nil {
				t.Fatalf("DefaultConfigForProfile(%q): %v", prof, err)
			}
			if cfg.Bar.SecurityAuditMode != config.DefaultAuditMode ||
				cfg.Bar.PerformanceAuditMode != config.DefaultAuditMode ||
				cfg.Bar.SecurityAuditPaths == nil || len(cfg.Bar.SecurityAuditPaths) != 0 ||
				cfg.Bar.PerformanceAuditPaths == nil || len(cfg.Bar.PerformanceAuditPaths) != 0 {
				t.Errorf("profile %q unexpected bar audit defaults: %+v", prof, cfg.Bar)
			}
			if cfg.Bar.EffectiveSecurityAuditMode() != "auto" || !cfg.Bar.EffectiveSecurityAuditEnabled() {
				t.Errorf("profile %q expected effective security mode auto", prof)
			}
			if cfg.Bar.EffectivePerformanceAuditMode() != "auto" || !cfg.Bar.EffectivePerformanceAuditEnabled() {
				t.Errorf("profile %q expected effective performance mode auto", prof)
			}
		}

		// Explicit mode = "off" / "always" works directly.
		b2 := config.DefaultBarConfig()
		b2.SecurityAuditMode = "off"
		b2.PerformanceAuditMode = "always"
		if b2.EffectiveSecurityAuditMode() != "off" || b2.EffectiveSecurityAuditEnabled() {
			t.Errorf("security_audit_mode=off should disable security audit")
		}
		if b2.EffectivePerformanceAuditMode() != "always" || !b2.EffectivePerformanceAuditEnabled() {
			t.Errorf("performance_audit_mode=always should enable performance audit")
		}

		// Legacy TOML with security_audit = false and omitted security_audit_mode loads silently as "off".
		legacyRepo := t.TempDir()
		legacyHome := t.TempDir()
		writeTestFile(t, filepath.Join(legacyRepo, config.ConfigFilename),
			"[maldrek]\nschema_version = 1\nprofile = \"standard\"\n\n[maldrek.bar]\nsecurity_audit = false\nperformance_audit = false\n",
		)
		loadedLegacy, err := config.Load(ctx, legacyRepo, config.LoadOptions{HomeDir: legacyHome})
		if err != nil {
			t.Fatalf("Load(legacy bool=false): %v", err)
		}
		if loadedLegacy.Bar.SecurityAuditMode != "off" || loadedLegacy.Bar.EffectiveSecurityAuditMode() != "off" ||
			loadedLegacy.Bar.PerformanceAuditMode != "off" || loadedLegacy.Bar.EffectivePerformanceAuditMode() != "off" {
			t.Errorf("legacy Load expected harmonized off modes, got %+v", loadedLegacy.Bar)
		}
	})

	t.Run("validation_rejects_invalid_enums_conflicts_and_bad_globs", func(t *testing.T) {
		t.Parallel()
		badCases := []struct {
			name    string
			barTOML string
			wantSub string
		}{
			{
				name:    "invalid_security_audit_mode",
				barTOML: "security_audit_mode = \"strict\"\n",
				wantSub: "bar.security_audit_mode",
			},
			{
				name:    "empty_security_audit_mode",
				barTOML: "security_audit_mode = \"\"\n",
				wantSub: "bar.security_audit_mode",
			},
			{
				name:    "invalid_performance_audit_mode",
				barTOML: "performance_audit_mode = \"never\"\n",
				wantSub: "bar.performance_audit_mode",
			},
			{
				name:    "security_paths_traversal",
				barTOML: "security_audit_paths = [\"../secrets/**\"]\n",
				wantSub: "bar.security_audit_paths",
			},
			{
				name:    "security_paths_absolute",
				barTOML: "security_audit_paths = [\"/etc/passwd\"]\n",
				wantSub: "bar.security_audit_paths",
			},
			{
				name:    "performance_paths_bad_glob",
				barTOML: "performance_audit_paths = [\"internal/[unclosed\"]\n",
				wantSub: "invalid glob pattern",
			},
			{
				name:    "performance_paths_nul",
				barTOML: "performance_audit_paths = [\"a\\u0000b\"]\n",
				wantSub: "NUL",
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo := t.TempDir()
				home := t.TempDir()
				writeTestFile(t, filepath.Join(repo, config.ConfigFilename),
					"[maldrek]\nschema_version = 1\nprofile = \"standard\"\n\n[maldrek.bar]\n"+tc.barTOML,
				)
				_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
				var cfgErr *config.ConfigError
				if !errors.As(err, &cfgErr) {
					t.Fatalf("expected *ConfigError, got %T (%v)", err, err)
				}
				if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
					t.Errorf("error %q missing %q", err.Error(), tc.wantSub)
				}
			})
		}
	})

	t.Run("local_override_lockout_and_global_only_user_config", func(t *testing.T) {
		t.Parallel()
		// 1. OD-1: audit mode toggles are locally overridable; audit path globs stay locked to shared.
		for _, line := range []string{
			`security_audit_mode = "off"`,
			`performance_audit_mode = "off"`,
		} {
			repo := t.TempDir()
			home := t.TempDir()
			writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n")
			writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek.bar]\n"+line+"\n")
			if _, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home}); err != nil {
				t.Errorf(".maldrek.local.toml should allow [maldrek.bar] %s (OD-1), got %v", line, err)
			}
		}
		for _, line := range []string{
			`security_audit_paths = ["internal/auth/**"]`,
			`performance_audit_paths = ["internal/query/**"]`,
		} {
			repo := t.TempDir()
			home := t.TempDir()
			writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n")
			writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek.bar]\n"+line+"\n")
			if _, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home}); err == nil {
				t.Errorf(".maldrek.local.toml should reject [maldrek.bar] %s", line)
			}
		}

		// 2. User config applies in Global Mode, NEVER in Project Mode.
		home := t.TempDir()
		userTOML := strings.Join([]string{
			"[maldrek]",
			"schema_version = 1",
			`profile = "standard"`,
			"",
			"[maldrek.bar]",
			`security_audit_mode = "always"`,
			`security_audit_paths = ["internal/auth/**", "cmd/server.go"]`,
			`performance_audit_mode = "off"`,
			`performance_audit_paths = ["internal/cache/**"]`,
			"",
		}, "\n")
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		writeTestFile(t, ucPath, userTOML)

		globalRepo := t.TempDir()
		gRes, err := config.ResolveWithSources(ctx, globalRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Global Mode load failed: %v", err)
		}
		if gRes.Config.Bar.SecurityAuditMode != "always" ||
			gRes.Config.Bar.PerformanceAuditMode != "off" ||
			!slices.Equal(gRes.Config.Bar.SecurityAuditPaths, []string{"internal/auth/**", "cmd/server.go"}) ||
			!slices.Equal(gRes.Config.Bar.PerformanceAuditPaths, []string{"internal/cache/**"}) {
			t.Errorf("Global Mode did not inherit user bar audit keys: %+v", gRes.Config.Bar)
		}
		for _, k := range []string{"bar.security_audit_mode", "bar.security_audit_paths", "bar.performance_audit_mode", "bar.performance_audit_paths"} {
			if gRes.Sources[k] != "user" {
				t.Errorf("Global Mode source[%q] = %q, want user", k, gRes.Sources[k])
			}
		}

		projectRepo := t.TempDir()
		writeTestFile(t, filepath.Join(projectRepo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n")
		pRes, err := config.ResolveWithSources(ctx, projectRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Project Mode load failed: %v", err)
		}
		if pRes.Config.Bar.SecurityAuditMode != "always" ||
			pRes.Config.Bar.PerformanceAuditMode != "off" ||
			len(pRes.Config.Bar.SecurityAuditPaths) != 0 ||
			len(pRes.Config.Bar.PerformanceAuditPaths) != 0 {
			t.Errorf("Project Mode OD-1 bar fallback mismatch (modes fall back, paths stay shared-locked), got: %+v", pRes.Config.Bar)
		}

		// Verify JSON serialization produces non-nil [] slices and ToDict/FlatItems include all 4 keys.
		rawJSON, err := json.Marshal(pRes.Config.ToDict())
		if err != nil {
			t.Fatalf("json.Marshal(ToDict): %v", err)
		}
		if !strings.Contains(string(rawJSON), `"security_audit_paths":[]`) || !strings.Contains(string(rawJSON), `"performance_audit_paths":[]`) {
			t.Errorf("expected non-nil empty JSON arrays for audit paths, got: %s", string(rawJSON))
		}
	})

	t.Run("backfill_and_roundtrip_legacy_bool_preservation", func(t *testing.T) {
		t.Parallel()
		// Legacy project config with security_audit = false backfills security_audit_mode = "off"
		// and performance_audit_mode = "auto", preserving existing keys and staying idempotent.
		legacy := strings.Join([]string{
			"[maldrek]",
			"schema_version = 1",
			`profile = "standard"`,
			"",
			"[maldrek.bar]",
			"security_audit = false",
			`protected_files = ["docs/intent.md"]`,
			"",
		}, "\n")
		res, err := config.BackfillProjectConfigTOML(legacy, config.ConfigFilename)
		if err != nil {
			t.Fatalf("BackfillProjectConfigTOML(legacy bar): %v", err)
		}
		if res.Action != "updated" {
			t.Fatalf("expected updated, got %q", res.Action)
		}
		if res.Config.Bar.SecurityAuditMode != "off" ||
			res.Config.Bar.PerformanceAuditMode != "auto" ||
			res.Config.Bar.EffectiveSecurityAuditMode() != "off" ||
			res.Config.Bar.EffectivePerformanceAuditMode() != "auto" {
			t.Errorf("unexpected backfilled bar config: %+v", res.Config.Bar)
		}
		res2, err := config.BackfillProjectConfigTOML(res.Content, config.ConfigFilename)
		if err != nil || res2.Action != "unchanged" {
			t.Errorf("second backfill not idempotent: res=%+v err=%v", res2, err)
		}

		// Fresh DumpConfig(full=true) immediately passes BackfillProjectConfigTOML unchanged.
		freshCfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		freshCfg.Bar.SecurityAuditMode = "always"
		freshCfg.Bar.SecurityAuditPaths = []string{"internal/auth/**"}
		freshCfg.Bar.PerformanceAuditPaths = []string{"internal/perf/*.go"}
		dumped, err := config.DumpConfig(freshCfg, true)
		if err != nil {
			t.Fatalf("DumpConfig: %v", err)
		}
		resFresh, err := config.BackfillProjectConfigTOML(dumped, config.ConfigFilename)
		if err != nil || resFresh.Action != "unchanged" {
			t.Errorf("fresh DumpConfig(full=true) should pass backfill unchanged: res=%+v err=%v\n%s", resFresh, err, dumped)
		}

		// User config backfill adds bar audit keys and respects legacy performance_audit = false.
		legacyUser := strings.Join([]string{
			"[maldrek]",
			"schema_version = 1",
			`profile = "standard"`,
			"",
			"[maldrek.bar]",
			"performance_audit = false",
			"",
		}, "\n")
		uRes, err := config.BackfillUserConfigTOML(legacyUser, config.UserConfigFilename)
		if err != nil {
			t.Fatalf("BackfillUserConfigTOML(legacy bar): %v", err)
		}
		if uRes.Action != "updated" || !strings.Contains(uRes.Content, `performance_audit_mode = "off"`) || !strings.Contains(uRes.Content, `security_audit_mode = "auto"`) {
			t.Errorf("unexpected user bar backfill:\n%s", uRes.Content)
		}
		uRes2, err := config.BackfillUserConfigTOML(uRes.Content, config.UserConfigFilename)
		if err != nil || uRes2.Action != "unchanged" {
			t.Errorf("second user backfill not idempotent: res=%+v err=%v", uRes2, err)
		}
	})
}

func TestBarBlockedNewGlobs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	writeTestFile := func(t *testing.T, p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	t.Run("valid_globs_and_ordered_negations", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()
		tomlContent := strings.Join([]string{
			"[maldrek]",
			"schema_version = 1",
			`profile = "strict"`,
			"",
			"[maldrek.bar]",
			`blocked_new_globs = [" legacy/** ", "!legacy/allowed.go", "docs/generated/", "src/[a-z]*.txt"]`,
			"",
		}, "\n")
		writeTestFile(t, filepath.Join(repo, config.ConfigFilename), tomlContent)

		res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ResolveWithSources failed: %v", err)
		}
		wantBlocked := []string{"legacy/**", "!legacy/allowed.go", "docs/generated/", "src/[a-z]*.txt"}
		if !slices.Equal(res.Config.Bar.BlockedNewGlobs, wantBlocked) {
			t.Errorf("BlockedNewGlobs = %q, want %q", res.Config.Bar.BlockedNewGlobs, wantBlocked)
		}
		if res.Sources["bar.blocked_new_globs"] != "shared" {
			t.Errorf("source[bar.blocked_new_globs] = %q, want shared", res.Sources["bar.blocked_new_globs"])
		}
	})

	t.Run("invalid_globs_rejected", func(t *testing.T) {
		t.Parallel()
		badInputs := []struct {
			name    string
			val     string
			wantSub string
		}{
			{name: "empty", val: "", wantSub: "non-empty"},
			{name: "whitespace_only", val: "   ", wantSub: "non-empty"},
			{name: "control_newline", val: "foo\nbar", wantSub: "control"},
			{name: "control_nul", val: "foo\x00bar", wantSub: "control"},
			{name: "control_esc", val: "foo\x1b[31mbar", wantSub: "control"},
			{name: "traversal_dotdot", val: "../secrets/**", wantSub: ".."},
			{name: "traversal_mid_dotdot", val: "a/../b/**", wantSub: ".."},
			{name: "negated_traversal_dotdot", val: "!../secrets/**", wantSub: ".."},
			{name: "anchored_slash", val: "/etc/passwd", wantSub: "relative glob"},
			{name: "negated_anchored_slash", val: "!/etc/passwd", wantSub: "relative glob"},
			{name: "negated_space_anchored_slash", val: "! /etc/passwd", wantSub: "relative glob"},
			{name: "anchored_backslash", val: `\etc\passwd`, wantSub: "relative glob"},
			{name: "windows_drive_anchored", val: `C:\foo\bar`, wantSub: "relative glob"},
			{name: "windows_drive_relative", val: "C:foo/bar", wantSub: "relative glob"},
			{name: "negated_windows_drive", val: "!D:/foo/**", wantSub: "relative glob"},
			{name: "bare_bang", val: "!", wantSub: "negation pattern must not be empty"},
			{name: "bare_bang_spaces", val: "!   ", wantSub: "negation pattern must not be empty"},
			{name: "dot_only", val: ".", wantSub: "must not be empty"},
			{name: "negated_dot_only", val: "!.", wantSub: "negation pattern must not be empty"},
			{name: "invalid_glob_bracket", val: "src/[unclosed", wantSub: "invalid glob pattern"},
			{name: "negated_invalid_glob_bracket", val: "!src/[unclosed", wantSub: "invalid glob pattern"},
			{name: "invalid_glob_brace", val: "src/{a,b", wantSub: "invalid glob pattern"},
		}
		for _, tc := range badInputs {
			t.Run("blocked_new_globs_"+tc.name, func(t *testing.T) {
				t.Parallel()
				barCfg := config.DefaultBarConfig()
				barCfg.BlockedNewGlobs = []string{tc.val}
				err := barCfg.Validate()
				if err == nil {
					t.Fatalf("BarConfig.Validate() unexpectedly accepted blocked_new_globs = %q", tc.val)
				}
				var cfgErr *config.ConfigError
				if !errors.As(err, &cfgErr) {
					t.Fatalf("expected *ConfigError, got %T (%v)", err, err)
				}
				if !strings.Contains(err.Error(), "bar.blocked_new_globs") {
					t.Errorf("error %q missing field name bar.blocked_new_globs", err.Error())
				}
				if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
					t.Errorf("error %q missing %q", err.Error(), tc.wantSub)
				}
			})
		}
	})

	t.Run("removed_ratchet_no_growth_globs_rejected_as_unknown", func(t *testing.T) {
		t.Parallel()
		// 1. Shared .maldrek.toml rejects removed key.
		repo := t.TempDir()
		home := t.TempDir()
		writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n\n[maldrek.bar]\nratchet_no_growth_globs = [\"legacy/**\"]\n")
		_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err == nil {
			t.Fatalf(".maldrek.toml unexpectedly accepted removed bar.ratchet_no_growth_globs")
		}
		var cfgErr *config.ConfigError
		if !errors.As(err, &cfgErr) {
			t.Fatalf("shared config expected *ConfigError, got %T (%v)", err, err)
		}

		// 2. Local .maldrek.local.toml rejects removed key.
		repo2 := t.TempDir()
		writeTestFile(t, filepath.Join(repo2, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n")
		writeTestFile(t, filepath.Join(repo2, config.LocalConfigFilename), "[maldrek.bar]\nratchet_no_growth_globs = [\"legacy/**\"]\n")
		_, err = config.Load(ctx, repo2, config.LoadOptions{HomeDir: home})
		if err == nil {
			t.Fatalf(".maldrek.local.toml unexpectedly accepted removed bar.ratchet_no_growth_globs")
		}
		if !errors.As(err, &cfgErr) {
			t.Fatalf("local config expected *ConfigError, got %T (%v)", err, err)
		}
	})

	t.Run("local_config_lockout_and_user_config_rejection", func(t *testing.T) {
		t.Parallel()
		line := `blocked_new_globs = ["legacy/**"]`
		// 1. .maldrek.local.toml must reject [maldrek.bar] overrides with *ConfigError.
		repo := t.TempDir()
		home := t.TempDir()
		writeTestFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"strict\"\n")
		writeTestFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek.bar]\n"+line+"\n")
		_, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home})
		if err == nil {
			t.Errorf(".maldrek.local.toml unexpectedly accepted [maldrek.bar] %s", line)
		} else {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Errorf("local override expected *ConfigError, got %T (%v)", err, err)
			}
		}

		// 2. User config (~/.config/maldrek/config.toml) must reject it as a repo-only key.
		uHome := t.TempDir()
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: uHome})
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		writeTestFile(t, ucPath, "[maldrek]\nschema_version = 1\n\n[maldrek.bar]\n"+line+"\n")
		_, err = config.LoadUserConfig(config.ResolveOptions{HomeDir: uHome})
		if err == nil {
			t.Errorf("LoadUserConfig unexpectedly accepted repo-only [maldrek.bar] %s", line)
		} else {
			var cfgErr *config.ConfigError
			if !errors.As(err, &cfgErr) {
				t.Errorf("user config expected *ConfigError, got %T (%v)", err, err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "repo-only") {
				t.Errorf("user config error %q should mention repo-only", err.Error())
			}
		}
	})

	t.Run("global_mode_defaults_and_local_override_deep_clone", func(t *testing.T) {
		t.Parallel()
		globalRepo := t.TempDir()
		home := t.TempDir()
		gRes, err := config.ResolveWithSources(ctx, globalRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Global Mode ResolveWithSources failed: %v", err)
		}
		if gRes.Config.Bar.BlockedNewGlobs == nil || len(gRes.Config.Bar.BlockedNewGlobs) != 0 {
			t.Errorf("Global Mode BlockedNewGlobs = %#v, want non-nil empty []string{}", gRes.Config.Bar.BlockedNewGlobs)
		}
		if gRes.Sources["bar.blocked_new_globs"] != "default" {
			t.Errorf("Global Mode source[bar.blocked_new_globs] = %q, want default", gRes.Sources["bar.blocked_new_globs"])
		}

		// Project Mode with local override on allowed key preserves shared bar globs.
		projRepo := t.TempDir()
		writeTestFile(t, filepath.Join(projRepo, config.ConfigFilename), strings.Join([]string{
			"[maldrek]",
			"schema_version = 1",
			`profile = "strict"`,
			"",
			"[maldrek.bar]",
			`blocked_new_globs = ["vendor/**"]`,
			"",
		}, "\n"))
		writeTestFile(t, filepath.Join(projRepo, config.LocalConfigFilename), "[maldrek]\norchestration_mode = \"single-agent\"\n")
		pCfg, err := config.Load(ctx, projRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Project Mode with local override failed: %v", err)
		}
		if !slices.Equal(pCfg.Bar.BlockedNewGlobs, []string{"vendor/**"}) {
			t.Errorf("bar globs not preserved across local override: %+v", pCfg.Bar)
		}
	})

	t.Run("dump_config_minimal_vs_full", func(t *testing.T) {
		t.Parallel()
		cfg, err := config.DefaultConfigForProfile("strict")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}

		minimal, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(minimal, empty): %v", err)
		}
		if strings.Contains(minimal, "blocked_new_globs") {
			t.Errorf("minimal DumpConfig should omit empty bar glob keys, got:\n%s", minimal)
		}

		fullOut, err := config.DumpConfig(cfg, true)
		if err != nil {
			t.Fatalf("DumpConfig(full, empty): %v", err)
		}
		if !strings.Contains(fullOut, "blocked_new_globs = []\n") {
			t.Errorf("full DumpConfig should emit empty bar glob keys, got:\n%s", fullOut)
		}

		cfg.Bar.BlockedNewGlobs = []string{"legacy/**", "!legacy/ok.go"}
		minimalWithBlocked, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(minimal, blocked set): %v", err)
		}
		if !strings.Contains(minimalWithBlocked, `blocked_new_globs = ["legacy/**", "!legacy/ok.go"]`) {
			t.Errorf("minimal DumpConfig should emit non-empty blocked_new_globs, got:\n%s", minimalWithBlocked)
		}
		// Round-trip parse back via ParseProjectConfigTOML.
		parsed, err := config.ParseProjectConfigTOML(minimalWithBlocked, config.ConfigFilename)
		if err != nil {
			t.Fatalf("ParseProjectConfigTOML(roundtrip): %v", err)
		}
		if !slices.Equal(parsed.Bar.BlockedNewGlobs, cfg.Bar.BlockedNewGlobs) {
			t.Errorf("round-trip mismatch: got %v, want %v",
				parsed.Bar.BlockedNewGlobs, cfg.Bar.BlockedNewGlobs)
		}
	})

	t.Run("to_dict_flat_items_and_redacted_copy_non_nil_slices", func(t *testing.T) {
		t.Parallel()
		// Nil-receiver RedactedCopy must yield non-nil empty slices.
		var nilDict *config.ConfigDict
		nilRedacted := nilDict.RedactedCopy()
		if nilRedacted.Bar.BlockedNewGlobs == nil || len(nilRedacted.Bar.BlockedNewGlobs) != 0 {
			t.Errorf("nil RedactedCopy().Bar.BlockedNewGlobs = %#v, want []string{}", nilRedacted.Bar.BlockedNewGlobs)
		}

		// Config with nil slices -> ToDict() and RedactedCopy() produce non-nil [] in JSON.
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatalf("DefaultConfigForProfile: %v", err)
		}
		cfg.Bar.BlockedNewGlobs = nil
		dict := cfg.ToDict()
		if dict.Bar.BlockedNewGlobs == nil {
			t.Fatalf("ToDict() produced nil bar glob slices: %#v", dict.Bar)
		}
		rawJSON, err := json.Marshal(dict)
		if err != nil {
			t.Fatalf("json.Marshal(dict): %v", err)
		}
		if !strings.Contains(string(rawJSON), `"blocked_new_globs":[]`) {
			t.Errorf("expected non-nil JSON arrays for new bar glob keys, got: %s", string(rawJSON))
		}

		// Non-nil RedactedCopy redacts secrets without mutating receiver.
		ghpTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
		dictWithSecret := cfg.ToDict()
		dictWithSecret.Bar.BlockedNewGlobs = []string{"dir/" + ghpTok + "/**"}
		redacted := dictWithSecret.RedactedCopy()
		if strings.Contains(redacted.Bar.BlockedNewGlobs[0], ghpTok) {
			t.Errorf("RedactedCopy leaked secret in bar globs: %+v", redacted.Bar)
		}
		if !strings.Contains(dictWithSecret.Bar.BlockedNewGlobs[0], ghpTok) {
			t.Errorf("RedactedCopy mutated receiver slice")
		}

		// FlatItems includes blocked_new_globs.
		flatKeys := make(map[string]bool)
		for _, kv := range dict.FlatItems() {
			flatKeys[kv.Key] = true
		}
		if !flatKeys["bar.blocked_new_globs"] {
			t.Errorf("ConfigDict.FlatItems() missing %q", "bar.blocked_new_globs")
		}
	})

	t.Run("load_user_config_with_warnings_masked", func(t *testing.T) {
		tmpHome := t.TempDir()
		xdgTmp, err := os.MkdirTemp("", "stewardkit-xdg-masked-*")
		if err != nil {
			t.Fatalf("MkdirTemp xdgTmp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(xdgTmp) })
		uc, warnings, err := config.LoadUserConfigWithWarnings(config.ResolveOptions{
			HomeDir:  tmpHome,
			Platform: "linux",
			Env: map[string]string{
				"HOME":            tmpHome,
				"XDG_CONFIG_HOME": xdgTmp,
			},
		})
		if err != nil {
			t.Fatalf("LoadUserConfigWithWarnings: %v", err)
		}
		if uc != nil {
			t.Fatalf("expected nil UserConfig when no file exists, got %+v", uc)
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], "user_config_masked") {
			t.Fatalf("expected single user_config_masked warning, got %v", warnings)
		}
		if got := config.DetectMaskedUserConfigWarning(config.ResolveOptions{
			HomeDir:  tmpHome,
			Platform: "linux",
			Env: map[string]string{
				"HOME":            tmpHome,
				"XDG_CONFIG_HOME": xdgTmp,
			},
		}); !strings.Contains(got, "user_config_masked") {
			t.Fatalf("DetectMaskedUserConfigWarning = %q, want user_config_masked", got)
		}

		// I7D-2: temp XDG_CONFIG_HOME WITH an existing maldrek/config.toml MUST return "".
		cfgFile := filepath.Join(xdgTmp, "maldrek", config.UserConfigFilename)
		if err := os.MkdirAll(filepath.Dir(cfgFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgFile, []byte("[maldrek]\nschema_version = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := config.DetectMaskedUserConfigWarning(config.ResolveOptions{
			HomeDir:  tmpHome,
			Platform: "linux",
			Env: map[string]string{
				"HOME":            tmpHome,
				"XDG_CONFIG_HOME": xdgTmp,
			},
		}); got != "" {
			t.Fatalf("DetectMaskedUserConfigWarning with existing config.toml = %q, want empty", got)
		}

		// R4-9: unset and non-temp XDG_CONFIG_HOME short-circuit to "" purely in-memory.
		if got := config.DetectMaskedUserConfigWarning(config.ResolveOptions{
			HomeDir:  tmpHome,
			Platform: "linux",
			Env: map[string]string{
				"HOME": tmpHome,
			},
		}); got != "" {
			t.Fatalf("DetectMaskedUserConfigWarning with unset XDG_CONFIG_HOME = %q, want empty", got)
		}
		if got := config.DetectMaskedUserConfigWarning(config.ResolveOptions{
			HomeDir:  tmpHome,
			Platform: "linux",
			Env: map[string]string{
				"HOME":            tmpHome,
				"XDG_CONFIG_HOME": "/opt/stewardkit-non-temp-xdg",
			},
		}); got != "" {
			t.Fatalf("DetectMaskedUserConfigWarning with non-temp XDG_CONFIG_HOME = %q, want empty", got)
		}
	})

	t.Run("I7B_4_user_config_flat_items_41_key_completeness", func(t *testing.T) {
		u := &config.UserConfig{
			WK: map[string]any{
				"schema_version":                 1,
				"profile":                        "strict",
				"orchestration_mode":             "auto",
				"require_specialist_skills":      true,
				"recommended_specialist_catalog": "example",
			},
			Git: map[string]any{
				"delivery_mode":        "pull-request",
				"push_policy":          "on-delivery",
				"blocked_staged_globs": []string{".env.*"},
			},
			Hygiene: map[string]any{
				"min_free_disk_gb":             5,
				"disk_check_path":              ".",
				"max_followups_before_checkin": 3,
				"allow_overnight_loops":        false,
				"allow_agent_allow_once":       false,
				"auto_clean_on_delivery":       true,
				"receipt_ttl_days":             14,
				"update_check":                 true,
				"update_check_ttl_hours":       24,
				"config_anti_tamper":           "enforce",
			},
			Bar: map[string]any{
				"security_audit":           true,
				"security_audit_mode":      "auto",
				"security_audit_paths":     []string{"auth/**"},
				"performance_audit":        true,
				"performance_audit_mode":   "auto",
				"performance_audit_paths":  []string{"db/**"},
				"verifier_audit_mode":      "auto",
				"verifier_audit_paths":     []string{"cli/**"},
				"release_audit_mode":       "auto",
				"release_audit_paths":      []string{"release/**"},
				"docs_clarity_audit_mode":  "auto",
				"docs_clarity_audit_paths": []string{"site/**"},
				"protected_files_mode":     "enforce",
			},
			Docs: map[string]any{
				"timezone":     "UTC",
				"clock_format": "24h",
			},
			Workflow: map[string]any{
				"state_machine":            "enforce",
				"plan_confirmation":        "always",
				"sweep_gate":               "enforce",
				"independent_triage":       true,
				"fix_verify_mode":          "enforce",
				"siblings_checked_mode":    "enforce",
				"findings_hygiene_mode":    "enforce",
				"non_convergence_mode":     "enforce",
				"lead_delegation_mode":     "enforce",
				"triage_architect_trigger": "auto",
				"multi_lane_partition":     true,
				"context_window_tokens":    0,
			},
			Specialists: map[string]any{
				"tailor_missing":                 "auto",
				"min_match_score":                0.5,
				"ttl_days":                       30,
				"installed_stale_days":           90,
				"architect_handoff":              "auto",
				"require_explicit_model":         "always",
				"model_floor_enforcement":        "enforce",
				"architect_provenance":           "enforce",
				"coordinator_ack_pause":          "escalated",
				"subagent_authority_enforcement": "enforce",
				"model_routing":                  "recommended",
				"coordinator_model_routing":      "advisory",
				"tier_map":                       map[string]any{},
			},
			Simplify: map[string]any{
				"auto_sweep":      true,
				"dedup_prescreen": true,
				"min_lines":       10,
				"test_min_lines":  12,
				"min_tokens":      50,
				"ignore_globs":    []string{},
			},
			ProjectlessRaw: map[string]any{
				"state_mode":    "chat",
				"exclude_paths": []string{},
			},
		}

		expected := make(map[string]bool)
		addSection := func(prefix string, keys map[string]bool) {
			for k := range keys {
				if prefix == "" {
					switch k {
					case "git", "hygiene", "bar", "docs", "workflow", "specialists", "simplify", "projectless":
						continue
					}
					expected[k] = true
				} else {
					expected[prefix+"."+k] = true
				}
			}
		}
		addSection("", config.UserAllowedMaldrekKeys)
		addSection("git", config.UserAllowedGitKeys)
		addSection("hygiene", config.UserAllowedHygieneKeys)
		addSection("bar", config.UserAllowedBarKeys)
		addSection("docs", config.UserAllowedDocsKeys)
		addSection("workflow", config.UserAllowedWorkflowKeys)
		addSection("specialists", config.UserAllowedSpecialistsKeys)
		addSection("simplify", config.UserAllowedSimplifyKeys)
		addSection("projectless", config.UserAllowedProjectlessKeys)

		if len(expected) != 61 {
			t.Fatalf("expected 61 UserAllowed*Keys total, got %d", len(expected))
		}
		items := u.FlatItems()
		got := make(map[string]bool, len(items))
		for _, kv := range items {
			got[kv.Key] = true
		}
		if len(items) != len(expected) {
			t.Errorf("UserConfig.FlatItems() len = %d, want %d", len(items), len(expected))
		}
		for k := range expected {
			if !got[k] {
				t.Errorf("UserConfig.FlatItems() missing key %q", k)
			}
		}
		for k := range got {
			if !expected[k] {
				t.Errorf("UserConfig.FlatItems() unexpected extra key %q", k)
			}
		}
	})

	t.Run("validate_tier_map_models_rejects_invalid_utf8", func(t *testing.T) {
		badUTF8 := "bad-\xff-model"
		if _, err := config.ValidateTierMapModels([]string{badUTF8}, "specialists.tier_map.claude.standard"); err == nil {
			t.Fatalf("expected ValidateTierMapModels to reject invalid UTF-8")
		} else if !strings.Contains(strings.ToLower(err.Error()), "utf-8") {
			t.Errorf("expected UTF-8 error message, got %v", err)
		}
	})
}

func TestExternalStateDirWorktreeCanonicalization(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := t.TempDir()
	opts := config.ResolveOptions{HomeDir: home}

	mainRepo := filepath.Join(base, "my-repo")
	mainGit := filepath.Join(mainRepo, ".git")
	mainSub := filepath.Join(mainRepo, "apps", "web")
	wtGitDir := filepath.Join(mainGit, "worktrees", "swarm-share-1")
	wtRoot := filepath.Join(base, "wt-swarm-1")
	wtSub := filepath.Join(wtRoot, "apps", "web")
	submodGit := filepath.Join(mainGit, "modules", "vendor-sub")
	submodRoot := filepath.Join(mainRepo, "vendor-sub")
	nonGit := filepath.Join(base, "plain-dir")

	for _, d := range []string{mainSub, wtGitDir, wtSub, submodGit, submodRoot, nonGit} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(submodRoot, ".git"), []byte("gitdir: ../.git/modules/vendor-sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mainDir, err := config.ExternalStateDir(mainRepo, opts)
	if err != nil {
		t.Fatal(err)
	}
	wtDir, err := config.ExternalStateDir(wtRoot, opts)
	if err != nil {
		t.Fatal(err)
	}
	if wtDir != mainDir {
		t.Errorf("linked worktree state dir = %q, want main repo state dir %q", wtDir, mainDir)
	}

	mainSubDir, err := config.ExternalStateDir(mainSub, opts)
	if err != nil {
		t.Fatal(err)
	}
	wtSubDir, err := config.ExternalStateDir(wtSub, opts)
	if err != nil {
		t.Fatal(err)
	}
	if wtSubDir != mainSubDir {
		t.Errorf("monorepo sub-project in worktree = %q, want %q", wtSubDir, mainSubDir)
	}
	if mainSubDir == mainDir {
		t.Errorf("monorepo sub-project must stay isolated from repo root: %q", mainSubDir)
	}

	submodDir, err := config.ExternalStateDir(submodRoot, opts)
	if err != nil {
		t.Fatal(err)
	}
	if submodDir == mainDir {
		t.Errorf("submodule without commondir must stay isolated from parent repo: %q", submodDir)
	}

	nonGitDir, err := config.ExternalStateDir(nonGit, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nonGitDir, "plain-dir-") {
		t.Errorf("non-git state dir unexpected: %q", nonGitDir)
	}
}

func TestHarnessTierMapLowestDomainFloor(t *testing.T) {
	t.Parallel()
	hm := config.HarnessTierMap{
		Lightweight: []string{"Model-Lite (Low)"},
		Standard:    []string{"Model-Std (Medium)"},
		Flagship:    []string{"Model-Pro (High)"},
		Frontier:    []string{"Model-Max (XHigh)"},
		Domains: map[string][]string{
			"security-audit": {"Model-Max (XHigh)", "Model-Std (Medium)"},
			"case-fold":      {"model-lite (low)"},
			"unmapped":       {"Custom-X (High)", "Custom-Y (Low)"},
		},
	}

	if tier, eff, ok := hm.LowestDomainFloor(""); ok || tier != "" || eff != "" {
		t.Errorf("empty domain = (%q, %q, %v), want empty/false", tier, eff, ok)
	}
	if tier, eff, ok := hm.LowestDomainFloor("missing"); ok || tier != "" || eff != "" {
		t.Errorf("missing domain = (%q, %q, %v), want empty/false", tier, eff, ok)
	}
	if tier, eff, ok := hm.LowestDomainFloor("security-audit"); !ok || tier != "standard" || eff != "medium" {
		t.Errorf("security-audit = (%q, %q, %v), want (standard, medium, true)", tier, eff, ok)
	}
	if tier, eff, ok := hm.LowestDomainFloor("case-fold"); !ok || tier != "lightweight" || eff != "low" {
		t.Errorf("case-fold = (%q, %q, %v), want (lightweight, low, true)", tier, eff, ok)
	}
	if tier, eff, ok := hm.LowestDomainFloor("unmapped"); !ok || tier != "" || eff != "low" {
		t.Errorf("unmapped = (%q, %q, %v), want (\"\", low, true)", tier, eff, ok)
	}
}

func TestWorkflowAndSpecialistsProfileDefaultsAndDumpOmission(t *testing.T) {
	t.Parallel()
	cases := []struct {
		profile string
		wantWF  config.WorkflowConfig
		wantReq string
		wantFlr string
		wantPrv string
		wantAck string
		wantAut string
	}{
		{
			profile: "light",
			wantWF: config.WorkflowConfig{
				StateMachine: "off", PlanConfirmation: "off", SweepGate: "off",
				IndependentTriage: false, FixVerifyMode: "off", SiblingsCheckedMode: "off",
				FindingsHygieneMode: "off", NonConvergenceMode: "off", LeadDelegationMode: "off",
				TriageArchitectTrigger: "off", MultiLanePartition: false, ContextWindowTokens: 0,
			},
			wantReq: "off", wantFlr: "off", wantPrv: "off", wantAck: "off", wantAut: "off",
		},
		{
			profile: "standard",
			wantWF: config.WorkflowConfig{
				StateMachine: "advisory", PlanConfirmation: "off", SweepGate: "advisory",
				IndependentTriage: true, FixVerifyMode: "advisory", SiblingsCheckedMode: "advisory",
				FindingsHygieneMode: "advisory", NonConvergenceMode: "advisory", LeadDelegationMode: "advisory",
				TriageArchitectTrigger: "auto", MultiLanePartition: true, ContextWindowTokens: 0,
			},
			wantReq: "off", wantFlr: "advisory", wantPrv: "advisory", wantAck: "off", wantAut: "advisory",
		},
		{
			profile: "strict",
			wantWF: config.WorkflowConfig{
				StateMachine: "enforce", PlanConfirmation: "always", SweepGate: "enforce",
				IndependentTriage: true, FixVerifyMode: "enforce", SiblingsCheckedMode: "enforce",
				FindingsHygieneMode: "enforce", NonConvergenceMode: "enforce", LeadDelegationMode: "enforce",
				TriageArchitectTrigger: "auto", MultiLanePartition: true, ContextWindowTokens: 0,
			},
			wantReq: "always", wantFlr: "enforce", wantPrv: "enforce", wantAck: "escalated", wantAut: "enforce",
		},
	}

	for _, tc := range cases {
		cfg, err := config.DefaultConfigForProfile(tc.profile)
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(%s): %v", tc.profile, err)
		}
		if cfg.Workflow != tc.wantWF {
			t.Errorf("%s Workflow = %+v, want %+v", tc.profile, cfg.Workflow, tc.wantWF)
		}
		if cfg.Specialists.RequireExplicitModel != tc.wantReq ||
			cfg.Specialists.ModelFloorEnforcement != tc.wantFlr ||
			cfg.Specialists.ArchitectProvenance != tc.wantPrv ||
			cfg.Specialists.CoordinatorAckPause != tc.wantAck ||
			cfg.Specialists.SubagentAuthorityEnforcement != tc.wantAut {
			t.Errorf("%s Specialists = %+v", tc.profile, cfg.Specialists)
		}
		// full=false omits profile-default [maldrek.workflow] and 5 new specialists keys.
		compact, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(%s, false): %v", tc.profile, err)
		}
		if strings.Contains(compact, "[maldrek.workflow]") || strings.Contains(compact, "require_explicit_model") {
			t.Errorf("%s DumpConfig(false) should omit profile-default workflow/new specialist keys:\n%s", tc.profile, compact)
		}
		// Compact DumpConfig(false) must pass BackfillProjectConfigTOML unchanged (no spurious doctor config_backfill WARN).
		if bf, berr := config.BackfillProjectConfigTOML(compact, config.ConfigFilename); berr != nil || bf.Action != "unchanged" || len(bf.Changes) != 0 {
			t.Errorf("%s DumpConfig(false) triggered project backfill: res=%+v err=%v", tc.profile, bf, berr)
		}
		// full=true emits all 11 workflow keys and all 5 new specialist keys.
		full, err := config.DumpConfig(cfg, true)
		if err != nil {
			t.Fatalf("DumpConfig(%s, true): %v", tc.profile, err)
		}
		for _, want := range []string{"[maldrek.workflow]", "state_machine =", "triage_architect_trigger =", "multi_lane_partition =", "context_window_tokens =", "require_explicit_model =", "subagent_authority_enforcement ="} {
			if !strings.Contains(full, want) {
				t.Errorf("%s DumpConfig(true) missing %q", tc.profile, want)
			}
		}
	}

	// Negative context_window_tokens fails Validate().
	badCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	badCfg.Workflow.ContextWindowTokens = -1
	if err := badCfg.Validate(); err == nil || !strings.Contains(err.Error(), "workflow.context_window_tokens must be >= 0 (0 = auto 200000)") {
		t.Errorf("Validate(context_window_tokens=-1) err = %v, want exact message", err)
	}

	// EffectiveMultiLanePartition, EffectiveContextWindowTokens, and IsStrictEnforcementActive.
	var nilCfg *config.Config
	if !nilCfg.EffectiveMultiLanePartition() {
		t.Error("nil.EffectiveMultiLanePartition() = false, want true")
	}
	if got := nilCfg.EffectiveContextWindowTokens(); got != 0 {
		t.Errorf("nil.EffectiveContextWindowTokens() = %d, want 0", got)
	}
	if config.IsStrictEnforcementActive(nilCfg) {
		t.Error("IsStrictEnforcementActive(nil) = true, want false")
	}
	lightCfg, _ := config.DefaultConfigForProfile("light")
	if lightCfg.EffectiveMultiLanePartition() {
		t.Error("light.EffectiveMultiLanePartition() = true, want false")
	}
	if config.IsStrictEnforcementActive(lightCfg) {
		t.Error("IsStrictEnforcementActive(light) = true, want false")
	}
	strictCfg, _ := config.DefaultConfigForProfile("strict")
	if !config.IsStrictEnforcementActive(strictCfg) {
		t.Error("IsStrictEnforcementActive(strict) = false, want true")
	}
	stdEnf, _ := config.DefaultConfigForProfile("standard")
	stdEnf.Workflow.StateMachine = "enforce"
	if !config.IsStrictEnforcementActive(stdEnf) {
		t.Error("IsStrictEnforcementActive(standard + state_machine=enforce) = false, want true")
	}
}

func TestCrossLayerBarAuditConflictAndLocalOverridePrecedence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Cross-layer shared over user + local workflow override.
	home := t.TempDir()
	repo := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
		t.Fatal(err)
	}
	userTOML := "[maldrek.bar]\nsecurity_audit = false\n\n[maldrek.workflow]\nstate_machine = \"off\"\nfix_verify_mode = \"off\"\n"
	if err := os.WriteFile(ucPath, []byte(userTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	sharedTOML := "[maldrek]\nprofile = \"strict\"\n\n[maldrek.bar]\nsecurity_audit_mode = \"always\"\n\n[maldrek.workflow]\nstate_machine = \"enforce\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(sharedTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	localTOML := "[maldrek.workflow]\nstate_machine = \"advisory\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ResolveWithSources failed: %v", err)
	}
	if res.Config.Bar.SecurityAuditMode != "always" {
		t.Errorf("expected shared security_audit_mode=always to win over retired user security_audit=false, got %+v", res.Config.Bar)
	}
	if res.Config.Workflow.StateMachine != "advisory" || res.Sources["workflow.state_machine"] != "local" {
		t.Errorf("workflow.state_machine = %q (%q), want (advisory, local)", res.Config.Workflow.StateMachine, res.Sources["workflow.state_machine"])
	}
	if res.Config.Workflow.FixVerifyMode != "off" || res.Sources["workflow.fix_verify_mode"] != "user" {
		t.Errorf("workflow.fix_verify_mode = %q (%q), want (off, user)", res.Config.Workflow.FixVerifyMode, res.Sources["workflow.fix_verify_mode"])
	}

	// 2. Retired bools are translated per-file before cross-layer precedence resolves canonical *_audit_mode.
	pairCases := []struct {
		name      string
		lowerTOML string
		upperTOML string
		wantMode  string
		field     string
	}{
		{"local_mode_always_over_shared_false_sec", "security_audit = false", `security_audit_mode = "always"`, "always", "sec"},
		{"local_false_over_shared_mode_always_sec", `security_audit_mode = "always"`, "security_audit = false", "off", "sec"},
		{"local_true_over_shared_mode_off_sec", `security_audit_mode = "off"`, "security_audit = true", "off", "sec"},
		{"local_mode_auto_over_shared_false_perf", "performance_audit = false", `performance_audit_mode = "auto"`, "auto", "perf"},
		{"local_false_over_shared_mode_always_perf", `performance_audit_mode = "always"`, "performance_audit = false", "off", "perf"},
		{"local_true_over_shared_mode_off_perf", `performance_audit_mode = "off"`, "performance_audit = true", "off", "perf"},
	}
	for _, tc := range pairCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := t.TempDir()
			r := t.TempDir()
			shared := "[maldrek]\nprofile = \"strict\"\n\n[maldrek.bar]\n" + tc.lowerTOML + "\n"
			local := "[maldrek.bar]\n" + tc.upperTOML + "\n"
			if err := os.WriteFile(filepath.Join(r, config.ConfigFilename), []byte(shared), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(r, config.LocalConfigFilename), []byte(local), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := config.Load(ctx, r, config.LoadOptions{HomeDir: h, DisableUser: true})
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if len(got.ConfigWarnings) != 0 {
				t.Errorf("expected zero warnings for retired bools, got %v", got.ConfigWarnings)
			}
			if tc.field == "sec" {
				if got.Bar.SecurityAuditMode != tc.wantMode {
					t.Errorf("SecurityAuditMode=%q, want %q", got.Bar.SecurityAuditMode, tc.wantMode)
				}
			} else {
				if got.Bar.PerformanceAuditMode != tc.wantMode {
					t.Errorf("PerformanceAuditMode=%q, want %q", got.Bar.PerformanceAuditMode, tc.wantMode)
				}
			}
		})
	}
}

func TestConfigEffectiveHelpersAndValidateEnumField(t *testing.T) {
	t.Parallel()

	// 1. Nil receiver preserves exact fail-safe defaults across all 10 methods.
	var nilCfg *config.Config
	if got := nilCfg.EffectiveWorkflow(); got != config.DefaultWorkflowConfig() {
		t.Errorf("nil.EffectiveWorkflow() = %+v, want %+v", got, config.DefaultWorkflowConfig())
	}
	if got := nilCfg.EffectiveFindingsHygieneMode(); got != "enforce" {
		t.Errorf("nil.EffectiveFindingsHygieneMode() = %q, want enforce", got)
	}
	if got := nilCfg.EffectiveNonConvergenceMode(); got != "enforce" {
		t.Errorf("nil.EffectiveNonConvergenceMode() = %q, want enforce", got)
	}
	if got := nilCfg.EffectiveArchitectHandoff(); got != config.DefaultSpecialistsArchitectHandoff {
		t.Errorf("nil.EffectiveArchitectHandoff() = %q, want %q", got, config.DefaultSpecialistsArchitectHandoff)
	}
	if got := nilCfg.EffectiveRequireExplicitModel(); got != "always" {
		t.Errorf("nil.EffectiveRequireExplicitModel() = %q, want always", got)
	}
	if got := nilCfg.EffectiveModelFloorEnforcement(); got != "enforce" {
		t.Errorf("nil.EffectiveModelFloorEnforcement() = %q, want enforce", got)
	}
	if got := nilCfg.EffectiveCoordinatorAckPause(); got != config.ProfileDefaultsFor("standard").SpecialistsCoordinatorAckPause {
		t.Errorf("nil.EffectiveCoordinatorAckPause() = %q", got)
	}
	if got := nilCfg.EffectiveSubagentAuthorityEnforcement(); got != config.ProfileDefaultsFor("standard").SpecialistsSubagentAuthorityEnforcement {
		t.Errorf("nil.EffectiveSubagentAuthorityEnforcement() = %q", got)
	}
	if got := nilCfg.EffectiveSiblingsCheckedMode(); got != "enforce" {
		t.Errorf("nil.EffectiveSiblingsCheckedMode() = %q, want enforce", got)
	}
	if got := nilCfg.EffectiveArchitectProvenance(); got != "enforce" {
		t.Errorf("nil.EffectiveArchitectProvenance() = %q, want enforce", got)
	}

	// 2. Profile fallback + explicit whitespace/case normalization + inherit override.
	lightBlank := &config.Config{Profile: " LIGHT "}
	if got := lightBlank.EffectiveWorkflow(); got.StateMachine != "off" || got.PlanConfirmation != "off" || got.SweepGate != "off" {
		t.Errorf("light blank EffectiveWorkflow() = %+v", got)
	}
	if got := lightBlank.EffectiveCoordinatorAckPause(); got != "off" {
		t.Errorf("light blank EffectiveCoordinatorAckPause() = %q, want off", got)
	}
	if got := lightBlank.EffectiveFindingsHygieneMode(); got != "off" {
		t.Errorf("light blank EffectiveFindingsHygieneMode() = %q, want off", got)
	}
	if got := lightBlank.EffectiveNonConvergenceMode(); got != "off" {
		t.Errorf("light blank EffectiveNonConvergenceMode() = %q, want off", got)
	}
	if got := lightBlank.EffectiveArchitectHandoff(); got != "off" {
		t.Errorf("light blank EffectiveArchitectHandoff() = %q, want off", got)
	}
	if got := lightBlank.EffectiveRequireExplicitModel(); got != "off" {
		t.Errorf("light blank EffectiveRequireExplicitModel() = %q, want off", got)
	}
	if got := lightBlank.EffectiveModelFloorEnforcement(); got != "off" {
		t.Errorf("light blank EffectiveModelFloorEnforcement() = %q, want off", got)
	}
	if got := lightBlank.EffectiveSubagentAuthorityEnforcement(); got != "off" {
		t.Errorf("light blank EffectiveSubagentAuthorityEnforcement() = %q, want off", got)
	}
	if got := lightBlank.EffectiveSiblingsCheckedMode(); got != "off" {
		t.Errorf("light blank EffectiveSiblingsCheckedMode() = %q, want off", got)
	}
	if got := lightBlank.EffectiveArchitectProvenance(); got != "off" {
		t.Errorf("light blank EffectiveArchitectProvenance() = %q, want off", got)
	}

	inheritStrict := &config.Config{
		Profile: "strict",
		Specialists: config.SpecialistsConfig{
			ModelRouting:          " INHERIT ",
			ModelFloorEnforcement: "enforce",
		},
	}
	if got := inheritStrict.EffectiveModelFloorEnforcement(); got != "off" {
		t.Errorf("model_routing=inherit EffectiveModelFloorEnforcement() = %q, want off", got)
	}

	// 3. Explicit overrides win over profile defaults.
	strictRelaxed := &config.Config{
		Profile: "strict",
		Workflow: config.WorkflowConfig{
			StateMachine:        " Advisory ",
			FindingsHygieneMode: " OFF ",
			NonConvergenceMode:  " advisory ",
			SiblingsCheckedMode: " OFF ",
		},
		Specialists: config.SpecialistsConfig{
			ArchitectHandoff:             " OFF ",
			RequireExplicitModel:         " OFF ",
			ModelFloorEnforcement:        " ADVISORY ",
			ArchitectProvenance:          " OFF ",
			CoordinatorAckPause:          " ALWAYS ",
			SubagentAuthorityEnforcement: " OFF ",
		},
	}
	if got := strictRelaxed.EffectiveWorkflow(); got.StateMachine != "advisory" || got.FindingsHygieneMode != "off" {
		t.Errorf("strictRelaxed.EffectiveWorkflow() = %+v", got)
	}
	if got := strictRelaxed.EffectiveFindingsHygieneMode(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveFindingsHygieneMode() = %q, want off", got)
	}
	if got := strictRelaxed.EffectiveNonConvergenceMode(); got != "advisory" {
		t.Errorf("strictRelaxed.EffectiveNonConvergenceMode() = %q, want advisory", got)
	}
	if got := strictRelaxed.EffectiveSiblingsCheckedMode(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveSiblingsCheckedMode() = %q, want off", got)
	}
	if got := strictRelaxed.EffectiveArchitectHandoff(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveArchitectHandoff() = %q, want off", got)
	}
	if got := strictRelaxed.EffectiveRequireExplicitModel(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveRequireExplicitModel() = %q, want off", got)
	}
	if got := strictRelaxed.EffectiveModelFloorEnforcement(); got != "advisory" {
		t.Errorf("strictRelaxed.EffectiveModelFloorEnforcement() = %q, want advisory", got)
	}
	if got := strictRelaxed.EffectiveArchitectProvenance(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveArchitectProvenance() = %q, want off", got)
	}
	if got := strictRelaxed.EffectiveCoordinatorAckPause(); got != "always" {
		t.Errorf("strictRelaxed.EffectiveCoordinatorAckPause() = %q, want always", got)
	}
	if got := strictRelaxed.EffectiveSubagentAuthorityEnforcement(); got != "off" {
		t.Errorf("strictRelaxed.EffectiveSubagentAuthorityEnforcement() = %q, want off", got)
	}

	// 4. Empty profile + blank field falls back to "enforce" for hygiene/non-convergence/floor.
	emptyCfg := &config.Config{}
	if got := emptyCfg.EffectiveFindingsHygieneMode(); got != "enforce" {
		t.Errorf("empty.EffectiveFindingsHygieneMode() = %q, want enforce", got)
	}
	if got := emptyCfg.EffectiveNonConvergenceMode(); got != "enforce" {
		t.Errorf("empty.EffectiveNonConvergenceMode() = %q, want enforce", got)
	}
	if got := emptyCfg.EffectiveModelFloorEnforcement(); got != "enforce" {
		t.Errorf("empty.EffectiveModelFloorEnforcement() = %q, want enforce", got)
	}

	// 5. Enum validation rejects invalid values and defaults blank fields cleanly.
	wfCfg := config.WorkflowConfig{}
	if err := wfCfg.Validate(); err != nil {
		t.Fatalf("blank WorkflowConfig.Validate() should apply defaults, got: %v", err)
	}
	wfCfg.StateMachine = "bogus"
	if err := wfCfg.Validate(); err == nil || !strings.Contains(err.Error(), "workflow.state_machine must be one of") {
		t.Fatalf("invalid WorkflowConfig.Validate() = %v", err)
	}
	gitCfg := config.DefaultGitConfig()
	gitCfg.DeliveryMode = ""
	if err := gitCfg.Validate(); err == nil || !strings.Contains(err.Error(), "git.delivery_mode must be one of") {
		t.Fatalf("blank git.delivery_mode should fail closed, got: %v", err)
	}
}

func TestPathsRejectMalformedWindowsPrefixesAndPOSIXSlashOnWindows(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	badWinEnv := []string{
		"/posix/leading/slash",
		`C:relative`,
		`\rootrel`,
		`\\server`,
		`\\`,
		`\\server\\share`,
		`\\\a\b`,
	}
	for _, bad := range badWinEnv {
		uc, err := config.UserConfigPath(config.ResolveOptions{
			HomeDir:  home,
			Env:      map[string]string{"APPDATA": bad},
			Platform: "windows",
		})
		if err != nil {
			t.Fatalf("UserConfigPath(%q) unexpected error: %v", bad, err)
		}
		if !strings.Contains(filepath.ToSlash(uc), "AppData/Roaming/maldrek/config.toml") {
			t.Errorf("UserConfigPath(windows, APPDATA=%q) = %q, want fallback under AppData/Roaming", bad, uc)
		}

		sb, err := config.ExternalStateBase(config.ResolveOptions{
			HomeDir:  home,
			Env:      map[string]string{"LOCALAPPDATA": bad},
			Platform: "windows",
		})
		if err != nil {
			t.Fatalf("ExternalStateBase(%q) unexpected error: %v", bad, err)
		}
		if !strings.HasSuffix(filepath.ToSlash(sb), "AppData/Local") {
			t.Errorf("ExternalStateBase(windows, LOCALAPPDATA=%q) = %q, want fallback under AppData/Local", bad, sb)
		}
	}

	// Valid Windows drive, UNC, and extended-length paths are accepted.
	for _, good := range []string{
		`C:\Users\dev\AppData\Local`,
		`\\server\share\local`,
		`\\?\C:\Users\dev\AppData\Local`,
		`\\?\UNC\server\share\local`,
	} {
		uc, err := config.UserConfigPath(config.ResolveOptions{
			HomeDir:  home,
			Env:      map[string]string{"APPDATA": good},
			Platform: "windows",
		})
		if err != nil {
			t.Fatalf("UserConfigPath(good=%q) unexpected error: %v", good, err)
		}
		if !strings.Contains(uc, good) {
			t.Errorf("UserConfigPath(windows, APPDATA=%q) = %q, want prefix %q", good, uc, good)
		}

		sb, err := config.ExternalStateBase(config.ResolveOptions{
			HomeDir:  home,
			Env:      map[string]string{"LOCALAPPDATA": good},
			Platform: "windows",
		})
		if err != nil {
			t.Fatalf("ExternalStateBase(good=%q) unexpected error: %v", good, err)
		}
		if sb != good {
			t.Errorf("ExternalStateBase(windows, LOCALAPPDATA=%q) = %q, want %q", good, sb, good)
		}
	}

	// Cross-OS IsValidExcludePath & IsPathExcluded reject relative/incomplete Windows
	// prefixes while accepting valid POSIX, drive, and UNC entries.
	malformedExclude := []string{
		`C:relative`,
		`\rootrel`,
		`\\server`,
		`\\server\\share`,
	}
	localTarget := t.TempDir()
	for _, bad := range malformedExclude {
		if config.IsValidExcludePath(bad) {
			t.Errorf("IsValidExcludePath(%q) = true, want false", bad)
		}
		if config.IsPathExcluded(localTarget, []string{bad}, home) {
			t.Errorf("IsPathExcluded(%q, [%q]) = true, want false", localTarget, bad)
		}
	}
	validExclude := []string{
		"/tmp/excluded",
		`C:\Users\dev\excluded`,
		`\\server\share\excluded`,
	}
	for _, good := range validExclude {
		if !config.IsValidExcludePath(good) {
			t.Errorf("IsValidExcludePath(%q) = false, want true", good)
		}
	}
}

func TestCrossOSEqualResolvedPathViaUserConfigPath(t *testing.T) {
	realHome, err := os.UserHomeDir()
	if err != nil || realHome == "" {
		t.Skip("os.UserHomeDir unavailable")
	}
	altHome := strings.ToUpper(realHome)
	if altHome == realHome {
		altHome = strings.ToLower(realHome)
	}
	if altHome == realHome {
		t.Skip("home directory path has no alphabetic characters to toggle case")
	}
	// On POSIX hosts where the filesystem is case-insensitive (e.g. macOS APFS),
	// altHome resolves to the real home dir; test Platform="windows" vs "linux"
	// using ambient env pointing outside home.
	outsideWin := `C:\Other\Config`
	outsidePOSIX := filepath.Join(t.TempDir(), "outside-xdg")
	t.Setenv("APPDATA", outsideWin)
	t.Setenv("XDG_CONFIG_HOME", outsidePOSIX)

	if _, err := os.Stat(altHome); err != nil {
		t.Skip("case-varied home path not resolvable on this filesystem")
	}

	gotWin, err := config.UserConfigPath(config.ResolveOptions{HomeDir: altHome, Platform: "windows"})
	if err != nil {
		t.Fatalf("UserConfigPath(windows) failed: %v", err)
	}
	if !strings.HasPrefix(strings.ToLower(gotWin), strings.ToLower(outsideWin)) {
		t.Errorf("UserConfigPath(windows, case-varied HomeDir) = %q, want APPDATA %q (case-insensitive match)", gotWin, outsideWin)
	}

	gotLinux, err := config.UserConfigPath(config.ResolveOptions{HomeDir: altHome, Platform: "linux"})
	if err != nil {
		t.Fatalf("UserConfigPath(linux) failed: %v", err)
	}
	if strings.HasPrefix(gotLinux, outsidePOSIX) {
		// On case-insensitive macOS APFS, ResolveExistingPrefix may return canonical case.
		// Only assert strict separation when ResolveExistingPrefix preserves distinct case.
		if resAlt, rErr := fsutil.ResolveExistingPrefix(altHome); rErr == nil {
			if resReal, rrErr := fsutil.ResolveExistingPrefix(realHome); rrErr == nil && resAlt != resReal {
				t.Errorf("UserConfigPath(linux, case-varied HomeDir) = %q, must not trust outside XDG_CONFIG_HOME %q", gotLinux, outsidePOSIX)
			}
		}
	}
}

func TestExternalStateDirWorktreeCaseAwareDotGitAndSpoofIsolation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	base := t.TempDir()

	// Create a linked worktree whose common dir basename is uppercase ".GIT".
	// On macOS/Windows case-insensitive platforms it strips ".GIT"; on Linux it preserves ".GIT".
	mainRepo := filepath.Join(base, "my-repo")
	mainGit := filepath.Join(mainRepo, ".GIT")
	wtGitDir := filepath.Join(mainGit, "worktrees", "wt1")
	wtRoot := filepath.Join(base, "wt1")
	for _, d := range []string{wtGitDir, wtRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "gitdir"), []byte(filepath.Join(wtRoot, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mainLinux, err := config.ExternalStateDir(mainRepo, config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	wtLinux, err := config.ExternalStateDir(wtRoot, config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	wtDarwin, err := config.ExternalStateDir(wtRoot, config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	wtWindows, err := config.ExternalStateDir(wtRoot, config.ResolveOptions{HomeDir: home, Env: map[string]string{}, Platform: "windows"})
	if err != nil {
		t.Fatal(err)
	}

	if wtLinux == mainLinux {
		t.Errorf("linux must NOT strip uppercase .GIT basename: wtLinux=%q mainLinux=%q", wtLinux, mainLinux)
	}
	if wtDarwin != mainLinux {
		t.Errorf("darwin must strip uppercase .GIT basename to match main repo: wtDarwin=%q main=%q", wtDarwin, mainLinux)
	}
	if !strings.HasPrefix(filepath.Base(wtWindows), "my-repo-") {
		t.Errorf("windows must strip uppercase .GIT basename: got base %q", filepath.Base(wtWindows))
	}
}

func TestConfigPathsCrossOSPosixAbsOnSimulatedLinux(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	got, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"XDG_CONFIG_HOME": `C:\NotPosixAbs`},
		Platform: "linux",
	})
	if err != nil {
		t.Fatalf("UserConfigPath(linux) error: %v", err)
	}
	if runtime.GOOS == "windows" {
		// On Windows hosts, valid Windows-host absolute paths ARE accepted under Platform="linux".
		if filepath.ToSlash(got) != "C:/NotPosixAbs/maldrek/config.toml" {
			t.Errorf("UserConfigPath(linux, windows host) = %q, want C:/NotPosixAbs/maldrek/config.toml", got)
		}
		for _, bad := range []string{"C:relative", `\rootrel`, `\\server`, "relative/dir"} {
			gotBad, badErr := config.UserConfigPath(config.ResolveOptions{
				HomeDir:  home,
				Env:      map[string]string{"XDG_CONFIG_HOME": bad},
				Platform: "linux",
			})
			if badErr != nil {
				t.Fatalf("UserConfigPath(linux, bad=%q) error: %v", bad, badErr)
			}
			if strings.Contains(gotBad, bad) || !strings.HasSuffix(filepath.ToSlash(gotBad), "/.config/maldrek/config.toml") {
				t.Errorf("UserConfigPath(linux, bad=%q) = %q, want fallback under .config/maldrek/config.toml", bad, gotBad)
			}
		}
	} else {
		// On POSIX hosts, a Windows-style path must NOT be treated as absolute when Platform is "linux".
		if strings.Contains(got, `C:\NotPosixAbs`) {
			t.Errorf("UserConfigPath(linux) accepted Windows path as POSIX abs: %q", got)
		}
		if !strings.HasSuffix(filepath.ToSlash(got), "/.config/maldrek/config.toml") {
			t.Errorf("UserConfigPath(linux) = %q, want fallback under .config/maldrek/config.toml", got)
		}
	}

	// A POSIX absolute path IS unconditionally accepted when Platform is "linux" on all hosts.
	gotAbs, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"XDG_CONFIG_HOME": "/opt/xdg-config"},
		Platform: "linux",
	})
	if err != nil {
		t.Fatalf("UserConfigPath(linux, posix abs) error: %v", err)
	}
	if filepath.ToSlash(gotAbs) != "/opt/xdg-config/maldrek/config.toml" {
		t.Errorf("UserConfigPath(linux, posix abs) = %q, want /opt/xdg-config/maldrek/config.toml", gotAbs)
	}

	// Simulated Windows still rejects POSIX paths on all hosts.
	gotWinReject, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"APPDATA": "/tmp/posix-appdata"},
		Platform: "windows",
	})
	if err != nil {
		t.Fatalf("UserConfigPath(windows, posix path) error: %v", err)
	}
	if strings.Contains(filepath.ToSlash(gotWinReject), "/tmp/posix-appdata") ||
		!strings.HasSuffix(filepath.ToSlash(gotWinReject), "/AppData/Roaming/maldrek/config.toml") {
		t.Errorf("UserConfigPath(windows, posix path) = %q, want fallback under AppData/Roaming/maldrek/config.toml", gotWinReject)
	}
}

func TestResolvePlatformBaseDirWindowsHostXDGFallback(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// Verify POSIX absolute XDG_CONFIG_HOME is accepted when Platform is linux.
	gotPosix, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"XDG_CONFIG_HOME": "/opt/xdg-linux"},
		Platform: "linux",
	})
	if err != nil {
		t.Fatalf("UserConfigPath(linux, posix) error: %v", err)
	}
	if filepath.ToSlash(gotPosix) != "/opt/xdg-linux/maldrek/config.toml" {
		t.Errorf("UserConfigPath(linux, posix) = %q, want /opt/xdg-linux/maldrek/config.toml", gotPosix)
	}
	// Verify host-OS semantics for Windows-style XDG_CONFIG_HOME under Platform=linux:
	// accepted on a Windows host, rejected on a POSIX host.
	gotWinStyle, err := config.UserConfigPath(config.ResolveOptions{
		HomeDir:  home,
		Env:      map[string]string{"XDG_CONFIG_HOME": `C:\xdg-host`},
		Platform: "linux",
	})
	if err != nil {
		t.Fatalf("UserConfigPath(linux, win-style) error: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !strings.Contains(gotWinStyle, `C:\xdg-host`) {
			t.Errorf("UserConfigPath(linux, win-style on windows host) = %q, want accepted C:\\xdg-host", gotWinStyle)
		}
	} else {
		if strings.Contains(gotWinStyle, `C:\xdg-host`) || !strings.HasSuffix(filepath.ToSlash(gotWinStyle), "/.config/maldrek/config.toml") {
			t.Errorf("UserConfigPath(linux, win-style on posix host) = %q, want fallback under .config/maldrek/config.toml", gotWinStyle)
		}
	}
}

func TestDetectGitContextPureFSNonGitAndCancelledCtx(t *testing.T) {
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_WORK_TREE", "")
	t.Setenv("GIT_CEILING_DIRECTORIES", "")
	t.Setenv("PATH", "")

	nonGit := t.TempDir()
	inGit, branch := config.DetectGitContext(context.Background(), nonGit)
	if inGit || branch != "main" {
		t.Fatalf("non-git DetectGitContext = (%v, %q), want (false, \"main\")", inGit, branch)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	inGit, branch = config.DetectGitContext(cancelledCtx, nonGit)
	if inGit || branch != "main" {
		t.Fatalf("cancelled ctx DetectGitContext = (%v, %q), want (false, \"main\")", inGit, branch)
	}
}

func TestHygienePostTaskKeysDefaultsValidationPrecedenceSerializationAndBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Defaults are non-profile-varying across light, standard, strict.
	for _, profile := range config.ValidProfiles {
		cfg, err := config.DefaultConfigForProfile(profile)
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(%q): %v", profile, err)
		}
		if !cfg.Hygiene.AutoCleanOnDelivery {
			t.Errorf("profile %q: AutoCleanOnDelivery = false, want true", profile)
		}
		if cfg.Hygiene.ReceiptTTLDays != 14 {
			t.Errorf("profile %q: ReceiptTTLDays = %d, want 14", profile, cfg.Hygiene.ReceiptTTLDays)
		}
		if !cfg.Hygiene.UpdateCheck {
			t.Errorf("profile %q: UpdateCheck = false, want true", profile)
		}
		if cfg.Hygiene.UpdateCheckTTLHours != 24 {
			t.Errorf("profile %q: UpdateCheckTTLHours = %d, want 24", profile, cfg.Hygiene.UpdateCheckTTLHours)
		}
		dumpedCompact, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(%q, false): %v", profile, err)
		}
		if !strings.Contains(dumpedCompact, "auto_clean_on_delivery = true") ||
			!strings.Contains(dumpedCompact, "receipt_ttl_days = 14") ||
			!strings.Contains(dumpedCompact, "update_check = true") ||
			!strings.Contains(dumpedCompact, "update_check_ttl_hours = 24") {
			t.Errorf("DumpConfig(%q, false) missing hygiene keys:\n%s", profile, dumpedCompact)
		}
		// Compact DumpConfig must already be clean under BackfillProjectConfigTOML.
		if bf, berr := config.BackfillProjectConfigTOML(dumpedCompact, config.ConfigFilename); berr != nil || bf.Action != "unchanged" {
			t.Errorf("DumpConfig(%q, false) backfill = (%+v, %v), want unchanged", profile, bf, berr)
		}
	}

	// 2. receipt_ttl_days = 0 is valid (disables TTL pruning).
	zeroCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	zeroCfg.Hygiene.AutoCleanOnDelivery = false
	zeroCfg.Hygiene.ReceiptTTLDays = 0
	zeroCfg.Hygiene.UpdateCheck = false
	zeroCfg.Hygiene.UpdateCheckTTLHours = 0
	if err := zeroCfg.Validate(); err != nil {
		t.Fatalf("Validate with receipt_ttl_days = 0 / update_check_ttl_hours = 0 failed: %v", err)
	}
	rawDict := zeroCfg.ToDict()
	dict := rawDict.RedactedCopy()
	if dict.Hygiene.AutoCleanOnDelivery != false || dict.Hygiene.ReceiptTTLDays != 0 ||
		dict.Hygiene.UpdateCheck != false || dict.Hygiene.UpdateCheckTTLHours != 0 {
		t.Errorf("RedactedCopy lost hygiene fields: %+v", dict.Hygiene)
	}
	zeroCfg.Hygiene.AutoCleanOnDelivery = true
	zeroCfg.Hygiene.ReceiptTTLDays = 21
	zeroCfg.Hygiene.UpdateCheck = true
	zeroCfg.Hygiene.UpdateCheckTTLHours = 48
	rawDict2 := zeroCfg.ToDict()
	dict2 := rawDict2.RedactedCopy()
	if dict2.Hygiene.AutoCleanOnDelivery != true || dict2.Hygiene.ReceiptTTLDays != 21 ||
		dict2.Hygiene.UpdateCheck != true || dict2.Hygiene.UpdateCheckTTLHours != 48 {
		t.Errorf("RedactedCopy zeroed hygiene fields: %+v", dict2.Hygiene)
	}

	// 3. Invalid values fail closed across user, shared, and local layers.
	badCases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{"negative_ttl", "[maldrek.hygiene]\nreceipt_ttl_days = -1\n", "hygiene.receipt_ttl_days must be >= 0"},
		{"float_ttl", "[maldrek.hygiene]\nreceipt_ttl_days = 1.5\n", "hygiene.receipt_ttl_days must be an integer >= 0"},
		{"string_ttl", "[maldrek.hygiene]\nreceipt_ttl_days = \"14\"\n", "hygiene.receipt_ttl_days must be an integer >= 0"},
		{"bool_ttl", "[maldrek.hygiene]\nreceipt_ttl_days = true\n", "hygiene.receipt_ttl_days must be an integer >= 0"},
		{"string_auto_clean", "[maldrek.hygiene]\nauto_clean_on_delivery = \"true\"\n", "hygiene.auto_clean_on_delivery must be a boolean"},
		{"int_auto_clean", "[maldrek.hygiene]\nauto_clean_on_delivery = 1\n", "hygiene.auto_clean_on_delivery must be a boolean"},
		{"negative_update_ttl", "[maldrek.hygiene]\nupdate_check_ttl_hours = -1\n", "hygiene.update_check_ttl_hours must be >= 0"},
		{"float_update_ttl", "[maldrek.hygiene]\nupdate_check_ttl_hours = 1.5\n", "hygiene.update_check_ttl_hours must be an integer >= 0"},
		{"string_update_ttl", "[maldrek.hygiene]\nupdate_check_ttl_hours = \"24\"\n", "hygiene.update_check_ttl_hours must be an integer >= 0"},
		{"bool_update_ttl", "[maldrek.hygiene]\nupdate_check_ttl_hours = true\n", "hygiene.update_check_ttl_hours must be an integer >= 0"},
		{"string_update_check", "[maldrek.hygiene]\nupdate_check = \"true\"\n", "hygiene.update_check must be a boolean"},
		{"int_update_check", "[maldrek.hygiene]\nupdate_check = 1\n", "hygiene.update_check must be a boolean"},
	}
	for _, tc := range badCases {
		t.Run("bad_project_"+tc.name, func(t *testing.T) {
			if _, err := config.ParseProjectConfigTOML("[maldrek]\nprofile = \"standard\"\n\n"+tc.body, config.ConfigFilename); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("project %s: got err=%v, want substring %q", tc.name, err, tc.wantSub)
			}
		})
		t.Run("bad_user_"+tc.name, func(t *testing.T) {
			h := t.TempDir()
			p, err := config.UserConfigPath(config.ResolveOptions{HomeDir: h})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("[maldrek]\nschema_version = 1\n\n"+tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := config.LoadUserConfig(config.ResolveOptions{HomeDir: h}); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("user %s: got err=%v, want substring %q", tc.name, err, tc.wantSub)
			}
		})
		t.Run("bad_local_"+tc.name, func(t *testing.T) {
			repo := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"standard\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Load(ctx, repo, config.LoadOptions{DisableUser: true}); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("local %s: got err=%v, want substring %q", tc.name, err, tc.wantSub)
			}
		})
	}

	// 4. 4-layer precedence: default (true/14) -> user -> shared -> local.
	home := t.TempDir()
	ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ucPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Global Mode with user defaults omitted -> default (true/14).
	gDef, err := config.ResolveWithSources(ctx, t.TempDir(), config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if !gDef.Config.Hygiene.AutoCleanOnDelivery || gDef.Config.Hygiene.ReceiptTTLDays != 14 ||
		!gDef.Config.Hygiene.UpdateCheck || gDef.Config.Hygiene.UpdateCheckTTLHours != 24 ||
		gDef.Sources["hygiene.auto_clean_on_delivery"] != "default" ||
		gDef.Sources["hygiene.receipt_ttl_days"] != "default" ||
		gDef.Sources["hygiene.update_check"] != "default" ||
		gDef.Sources["hygiene.update_check_ttl_hours"] != "default" {
		t.Errorf("Global default mismatch: %+v sources=%+v", gDef.Config.Hygiene, gDef.Sources)
	}

	// User layer sets both.
	if err := os.WriteFile(ucPath, []byte("[maldrek]\nschema_version = 1\n\n[maldrek.hygiene]\nauto_clean_on_delivery = false\nreceipt_ttl_days = 7\nupdate_check = false\nupdate_check_ttl_hours = 12\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gUser, err := config.ResolveWithSources(ctx, t.TempDir(), config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if gUser.Config.Hygiene.AutoCleanOnDelivery != false || gUser.Config.Hygiene.ReceiptTTLDays != 7 ||
		gUser.Config.Hygiene.UpdateCheck != false || gUser.Config.Hygiene.UpdateCheckTTLHours != 12 ||
		gUser.Sources["hygiene.auto_clean_on_delivery"] != "user" ||
		gUser.Sources["hygiene.receipt_ttl_days"] != "user" ||
		gUser.Sources["hygiene.update_check"] != "user" ||
		gUser.Sources["hygiene.update_check_ttl_hours"] != "user" {
		t.Errorf("Global user override mismatch: %+v sources=%+v", gUser.Config.Hygiene, gUser.Sources)
	}

	// Project inherits user when omitted in shared.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pUser, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if pUser.Config.Hygiene.AutoCleanOnDelivery != false || pUser.Config.Hygiene.ReceiptTTLDays != 7 ||
		pUser.Config.Hygiene.UpdateCheck != false || pUser.Config.Hygiene.UpdateCheckTTLHours != 12 ||
		pUser.Sources["hygiene.auto_clean_on_delivery"] != "user" ||
		pUser.Sources["hygiene.receipt_ttl_days"] != "user" ||
		pUser.Sources["hygiene.update_check"] != "user" ||
		pUser.Sources["hygiene.update_check_ttl_hours"] != "user" {
		t.Errorf("Project user fallback mismatch: %+v sources=%+v", pUser.Config.Hygiene, pUser.Sources)
	}

	// Shared overrides user.
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"strict\"\n\n[maldrek.hygiene]\nauto_clean_on_delivery = true\nreceipt_ttl_days = 30\nupdate_check = true\nupdate_check_ttl_hours = 48\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pShared, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if pShared.Config.Hygiene.AutoCleanOnDelivery != true || pShared.Config.Hygiene.ReceiptTTLDays != 30 ||
		pShared.Config.Hygiene.UpdateCheck != true || pShared.Config.Hygiene.UpdateCheckTTLHours != 48 ||
		pShared.Sources["hygiene.auto_clean_on_delivery"] != "shared" ||
		pShared.Sources["hygiene.receipt_ttl_days"] != "shared" ||
		pShared.Sources["hygiene.update_check"] != "shared" ||
		pShared.Sources["hygiene.update_check_ttl_hours"] != "shared" {
		t.Errorf("Project shared override mismatch: %+v sources=%+v", pShared.Config.Hygiene, pShared.Sources)
	}

	// Local overrides shared.
	if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte("[maldrek.hygiene]\nauto_clean_on_delivery = false\nreceipt_ttl_days = 0\nupdate_check = false\nupdate_check_ttl_hours = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pLocal, err := config.ResolveWithSources(ctx, repo, config.LoadOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if pLocal.Config.Hygiene.AutoCleanOnDelivery != false || pLocal.Config.Hygiene.ReceiptTTLDays != 0 ||
		pLocal.Config.Hygiene.UpdateCheck != false || pLocal.Config.Hygiene.UpdateCheckTTLHours != 0 ||
		pLocal.Sources["hygiene.auto_clean_on_delivery"] != "local" ||
		pLocal.Sources["hygiene.receipt_ttl_days"] != "local" ||
		pLocal.Sources["hygiene.update_check"] != "local" ||
		pLocal.Sources["hygiene.update_check_ttl_hours"] != "local" {
		t.Errorf("Project local override mismatch: %+v sources=%+v", pLocal.Config.Hygiene, pLocal.Sources)
	}

	// 5. DumpUserConfig emits defaults and respects nil/non-nil overrides.
	uOpts := config.DefaultUserConfigInitOptions()
	uDump, err := config.DumpUserConfig(uOpts)
	if err != nil {
		t.Fatalf("DumpUserConfig(default): %v", err)
	}
	if !strings.Contains(uDump, "auto_clean_on_delivery = true") ||
		!strings.Contains(uDump, "receipt_ttl_days = 14") ||
		!strings.Contains(uDump, "update_check = true") ||
		!strings.Contains(uDump, "update_check_ttl_hours = 24") {
		t.Errorf("DumpUserConfig(default) missing hygiene keys:\n%s", uDump)
	}
	if bf, berr := config.BackfillUserConfigTOML(uDump, config.UserConfigFilename); berr != nil || bf.Action != "unchanged" {
		t.Errorf("DumpUserConfig(default) backfill = (%+v, %v), want unchanged", bf, berr)
	}
	uOpts.AutoCleanOnDelivery = nil
	uOpts.ReceiptTTLDays = nil
	uOpts.UpdateCheck = nil
	uOpts.UpdateCheckTTLHours = nil
	uDumpOmit, err := config.DumpUserConfig(uOpts)
	if err != nil {
		t.Fatalf("DumpUserConfig(nil hygiene): %v", err)
	}
	if strings.Contains(uDumpOmit, "auto_clean_on_delivery") ||
		strings.Contains(uDumpOmit, "receipt_ttl_days") ||
		strings.Contains(uDumpOmit, "update_check") ||
		strings.Contains(uDumpOmit, "update_check_ttl_hours") {
		t.Errorf("DumpUserConfig(nil hygiene) should omit keys:\n%s", uDumpOmit)
	}

	// 6. BackfillProjectConfigTOML & BackfillUserConfigTOML insert missing keys and stay idempotent.
	bfProj, err := config.BackfillProjectConfigTOML("[maldrek]\nschema_version = 1\nprofile = \"standard\"\n", config.ConfigFilename)
	if err != nil {
		t.Fatalf("BackfillProjectConfigTOML: %v", err)
	}
	if bfProj.Action != "updated" ||
		!strings.Contains(bfProj.Content, "auto_clean_on_delivery = true") ||
		!strings.Contains(bfProj.Content, "receipt_ttl_days = 14") ||
		!strings.Contains(bfProj.Content, "update_check = true") ||
		!strings.Contains(bfProj.Content, "update_check_ttl_hours = 24") {
		t.Errorf("BackfillProjectConfigTOML missing hygiene defaults:\n%s", bfProj.Content)
	}
	bfProj2, err := config.BackfillProjectConfigTOML(bfProj.Content, config.ConfigFilename)
	if err != nil || bfProj2.Action != "unchanged" {
		t.Errorf("BackfillProjectConfigTOML not idempotent: (%+v, %v)", bfProj2, err)
	}

	bfUser, err := config.BackfillUserConfigTOML("[maldrek]\nschema_version = 1\nprofile = \"standard\"\n", config.UserConfigFilename)
	if err != nil {
		t.Fatalf("BackfillUserConfigTOML: %v", err)
	}
	if bfUser.Action != "updated" ||
		!strings.Contains(bfUser.Content, "auto_clean_on_delivery = true") ||
		!strings.Contains(bfUser.Content, "receipt_ttl_days = 14") ||
		!strings.Contains(bfUser.Content, "update_check = true") ||
		!strings.Contains(bfUser.Content, "update_check_ttl_hours = 24") {
		t.Errorf("BackfillUserConfigTOML missing hygiene defaults:\n%s", bfUser.Content)
	}
	bfUser2, err := config.BackfillUserConfigTOML(bfUser.Content, config.UserConfigFilename)
	if err != nil || bfUser2.Action != "unchanged" {
		t.Errorf("BackfillUserConfigTOML not idempotent: (%+v, %v)", bfUser2, err)
	}
}

func TestWriteUserConfigCreatesOwnerOnlyParentDir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission modes are not enforced on Windows")
	}
	base := t.TempDir()
	parent := filepath.Join(base, "nested", "maldrek-cfg")
	target := filepath.Join(parent, config.UserConfigFilename)
	initOpts := config.DefaultUserConfigInitOptions()
	initOpts.Profile = "standard"
	written, err := config.WriteUserConfig(target, initOpts)
	if err != nil {
		t.Fatalf("WriteUserConfig: %v", err)
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		t.Fatalf("Stat(%s): %v", parent, err)
	}
	if perm := parentInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("parent dir perm = %#o, want 0700", perm)
	}
	fileInfo, err := os.Stat(written)
	if err != nil {
		t.Fatalf("Stat(%s): %v", written, err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("config file perm = %#o, want 0600", perm)
	}
}

func TestResolveOptionsEnvHermeticHomeAndTildeExpansion(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	ambientHome := filepath.Join(base, "ambient")
	sandboxHome := filepath.Join(base, "sandbox")
	xdgCustom := filepath.Join(base, "xdg-custom")
	for _, dir := range []string{ambientHome, sandboxHome, xdgCustom} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	t.Run("expand_user_with_env_posix_and_windows", func(t *testing.T) {
		t.Parallel()

		got, err := config.ExpandUserWithEnv("~/nested/dir", map[string]string{"HOME": sandboxHome}, "linux")
		if err != nil {
			t.Fatalf("ExpandUserWithEnv(linux): %v", err)
		}
		if want := filepath.Join(sandboxHome, "nested", "dir"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}

		winHome := `C:\Users\tester`
		gotWin, err := config.ExpandUserWithEnv(`~\cfg`, map[string]string{"USERPROFILE": winHome}, "windows")
		if err != nil {
			t.Fatalf("ExpandUserWithEnv(windows USERPROFILE): %v", err)
		}
		if want := filepath.Join(winHome, "cfg"); gotWin != want {
			t.Errorf("got %q, want %q", gotWin, want)
		}

		gotDrive, err := config.ExpandUserWithEnv("~/cfg", map[string]string{"HOMEDRIVE": "D:", "HOMEPATH": `\home\u`}, "windows")
		if err != nil {
			t.Fatalf("ExpandUserWithEnv(windows HOMEDRIVE+HOMEPATH): %v", err)
		}
		if want := filepath.Join(`D:\home\u`, "cfg"); gotDrive != want {
			t.Errorf("got %q, want %q", gotDrive, want)
		}

		if _, err := config.ExpandUserWithEnv("~/cfg", map[string]string{}, "linux"); err == nil {
			t.Errorf("expected error expanding '~' with empty explicit env")
		}
	})

	t.Run("resolve_optional_home_dir_with_env", func(t *testing.T) {
		t.Parallel()

		empty, err := config.ResolveOptionalHomeDirWithEnv("", map[string]string{"HOME": sandboxHome}, "linux")
		if err != nil || empty != "" {
			t.Fatalf("ResolveOptionalHomeDirWithEnv('') = (%q, %v), want ('', nil)", empty, err)
		}
		got, err := config.ResolveOptionalHomeDirWithEnv("~/sub", map[string]string{"HOME": sandboxHome}, "linux")
		if err != nil {
			t.Fatalf("ResolveOptionalHomeDirWithEnv('~/sub'): %v", err)
		}
		resolvedSandbox, err := fsutil.ResolveExistingPrefix(sandboxHome)
		if err != nil {
			t.Fatalf("ResolveExistingPrefix: %v", err)
		}
		if want := filepath.Join(resolvedSandbox, "sub"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("custom_home_differs_from_env_home_masks_ambient_xdg", func(t *testing.T) {
		t.Parallel()

		opts := config.ResolveOptions{
			HomeDir: sandboxHome,
			Env: map[string]string{
				"HOME":            ambientHome,
				"XDG_CONFIG_HOME": filepath.Join(ambientHome, ".config"),
				"XDG_STATE_HOME":  filepath.Join(ambientHome, ".local", "state"),
			},
			Platform: "linux",
		}
		resolvedSandbox, err := fsutil.ResolveExistingPrefix(sandboxHome)
		if err != nil {
			t.Fatalf("ResolveExistingPrefix: %v", err)
		}
		ucPath, err := config.UserConfigPath(opts)
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		if want := filepath.Join(resolvedSandbox, ".config", "maldrek", config.UserConfigFilename); ucPath != want {
			t.Errorf("UserConfigPath = %q, want %q", ucPath, want)
		}
		stateBase, err := config.ExternalStateBase(opts)
		if err != nil {
			t.Fatalf("ExternalStateBase: %v", err)
		}
		if want := filepath.Join(resolvedSandbox, ".local", "state"); stateBase != want {
			t.Errorf("ExternalStateBase = %q, want %q", stateBase, want)
		}
	})

	t.Run("home_matches_env_home_honors_xdg_config_home", func(t *testing.T) {
		t.Parallel()

		opts := config.ResolveOptions{
			HomeDir: sandboxHome,
			Env: map[string]string{
				"HOME":            sandboxHome,
				"XDG_CONFIG_HOME": xdgCustom,
			},
			Platform: "linux",
		}
		ucPath, err := config.UserConfigPath(opts)
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		if want := filepath.Join(xdgCustom, "maldrek", config.UserConfigFilename); ucPath != want {
			t.Errorf("UserConfigPath = %q, want %q", ucPath, want)
		}
	})

	t.Run("partial_env_without_home_honors_explicit_xdg", func(t *testing.T) {
		t.Parallel()

		opts := config.ResolveOptions{
			HomeDir: sandboxHome,
			Env: map[string]string{
				"XDG_CONFIG_HOME": xdgCustom,
			},
			Platform: "linux",
		}
		ucPath, err := config.UserConfigPath(opts)
		if err != nil {
			t.Fatalf("UserConfigPath: %v", err)
		}
		if want := filepath.Join(xdgCustom, "maldrek", config.UserConfigFilename); ucPath != want {
			t.Errorf("UserConfigPath = %q, want %q", ucPath, want)
		}
	})

	t.Run("external_state_dir_expands_tilde_with_env", func(t *testing.T) {
		t.Parallel()

		envRepo := filepath.Join(sandboxHome, "tilde-repo")
		ambRepo := filepath.Join(ambientHome, "tilde-repo")
		if err := os.MkdirAll(envRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(ambRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		gotEnv, err := config.ExternalStateDir("~/tilde-repo", config.ResolveOptions{
			Env:      map[string]string{"HOME": sandboxHome},
			Platform: "linux",
		})
		if err != nil {
			t.Fatalf("ExternalStateDir(~/tilde-repo, sandbox env): %v", err)
		}
		gotDirect, err := config.ExternalStateDir(envRepo, config.ResolveOptions{
			Env:      map[string]string{"HOME": sandboxHome},
			Platform: "linux",
		})
		if err != nil {
			t.Fatalf("ExternalStateDir(envRepo, sandbox env): %v", err)
		}
		if gotEnv != gotDirect {
			t.Errorf("ExternalStateDir(~/tilde-repo) = %q, want %q (matching expanded env home)", gotEnv, gotDirect)
		}
		resolvedSandbox, err := fsutil.ResolveExistingPrefix(sandboxHome)
		if err != nil {
			t.Fatalf("ResolveExistingPrefix: %v", err)
		}
		if !strings.HasPrefix(gotEnv, resolvedSandbox) {
			t.Errorf("expected state dir under sandboxHome %q, got %q", resolvedSandbox, gotEnv)
		}
	})

	t.Run("exclude_paths_tilde_expands_with_env_when_home_empty", func(t *testing.T) {
		t.Parallel()

		exclDir := filepath.Join(sandboxHome, "excluded")
		if err := os.MkdirAll(exclDir, 0o755); err != nil {
			t.Fatal(err)
		}
		userCfgDir := filepath.Join(sandboxHome, ".config", "maldrek")
		if err := os.MkdirAll(userCfgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		userCfgPath := filepath.Join(userCfgDir, config.UserConfigFilename)
		if err := os.WriteFile(userCfgPath, []byte("[maldrek.projectless]\nexclude_paths = [\"~/excluded\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		res, err := config.ResolveWithSources(context.Background(), exclDir, config.LoadOptions{
			Env:      map[string]string{"HOME": sandboxHome, "USERPROFILE": sandboxHome},
			Platform: "linux",
		})
		if err != nil {
			t.Fatalf("ResolveWithSources(excluded, empty HomeDir, Env): %v", err)
		}
		if res.Config.Mode != config.ModeExcluded {
			t.Errorf("expected ModeExcluded for ~/excluded under explicit Env, got %q", res.Config.Mode)
		}
	})
}

func TestLookupEnvHome(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		env      map[string]string
		platform string
		want     string
	}{
		{
			name:     "nil_env",
			env:      nil,
			platform: "linux",
			want:     "",
		},
		{
			name:     "empty_env",
			env:      map[string]string{},
			platform: "windows",
			want:     "",
		},
		{
			name:     "posix_home_trimmed",
			env:      map[string]string{"HOME": "  /home/alice  ", "USERPROFILE": `C:\Users\alice`},
			platform: "linux",
			want:     "/home/alice",
		},
		{
			name:     "windows_prefers_userprofile_over_home_and_drive",
			env:      map[string]string{"USERPROFILE": `  C:\Users\win  `, "HOME": "/unix", "HOMEDRIVE": "D:", "HOMEPATH": `\Alt`},
			platform: "windows",
			want:     `C:\Users\win`,
		},
		{
			name:     "windows_falls_back_to_home",
			env:      map[string]string{"USERPROFILE": "   ", "HOME": "  /unix  ", "HOMEDRIVE": "D:", "HOMEPATH": `\Alt`},
			platform: "windows",
			want:     "/unix",
		},
		{
			name:     "windows_falls_back_to_homedrive_homepath",
			env:      map[string]string{"HOMEDRIVE": " D: ", "HOMEPATH": ` \home\u `},
			platform: "windows",
			want:     `D:\home\u`,
		},
		{
			name:     "windows_ignores_incomplete_homedrive",
			env:      map[string]string{"HOMEDRIVE": "D:", "HOMEPATH": "   "},
			platform: "windows",
			want:     "",
		},
	}
	for _, tc := range cases {
		if got := config.LookupEnvHome(tc.env, tc.platform); got != tc.want {
			t.Errorf("%s: LookupEnvHome = %q, want %q", tc.name, got, tc.want)
		}
	}

	// Empty platform defaults to runtime.GOOS.
	if runtime.GOOS == "windows" {
		if got := config.LookupEnvHome(map[string]string{"USERPROFILE": `C:\Def`}, ""); got != `C:\Def` {
			t.Errorf("default platform windows: got %q, want %q", got, `C:\Def`)
		}
	} else {
		if got := config.LookupEnvHome(map[string]string{"HOME": "/def/home"}, ""); got != "/def/home" {
			t.Errorf("default platform posix: got %q, want %q", got, "/def/home")
		}
	}
}

func TestFindRepoRootWithEnv(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	envHome := filepath.Join(tmp, "env-home-sentinel")
	repo := filepath.Join(envHome, "proj")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"light\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		wantRepo = filepath.Clean(repo)
	}

	// POSIX HOME expansion walks upward to .maldrek.toml.
	posixEnv := map[string]string{"HOME": envHome}
	got, err := config.FindRepoRootWithEnv("~/proj/sub", posixEnv, "linux")
	if err != nil {
		t.Fatalf("FindRepoRootWithEnv(posix) error: %v", err)
	}
	if filepath.Clean(got) != filepath.Clean(wantRepo) {
		t.Fatalf("FindRepoRootWithEnv(posix) = %q, want %q", got, wantRepo)
	}

	// Windows USERPROFILE expansion walks upward to .maldrek.toml.
	winEnv := map[string]string{"USERPROFILE": envHome}
	gotWin, err := config.FindRepoRootWithEnv("~/proj/sub", winEnv, "windows")
	if err != nil {
		t.Fatalf("FindRepoRootWithEnv(windows) error: %v", err)
	}
	if filepath.Clean(gotWin) != filepath.Clean(wantRepo) {
		t.Fatalf("FindRepoRootWithEnv(windows) = %q, want %q", gotWin, wantRepo)
	}

	// .git boundary stops upward walk before parent .maldrek.toml.
	parentRepo := filepath.Join(envHome, "parent")
	nestedGit := filepath.Join(parentRepo, "child")
	nestedSub := filepath.Join(nestedGit, "deep")
	if err := os.MkdirAll(filepath.Join(nestedGit, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nestedSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentRepo, config.ConfigFilename), []byte("[maldrek]\nprofile = \"light\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantNested, err := filepath.EvalSymlinks(nestedSub)
	if err != nil {
		wantNested = filepath.Clean(nestedSub)
	}
	gotNested, err := config.FindRepoRootWithEnv("~/parent/child/deep", posixEnv, "linux")
	if err != nil {
		t.Fatalf("FindRepoRootWithEnv(.git boundary) error: %v", err)
	}
	if filepath.Clean(gotNested) != filepath.Clean(wantNested) {
		t.Fatalf("FindRepoRootWithEnv(.git boundary) = %q, want %q", gotNested, wantNested)
	}

	// Empty non-nil env fails closed instead of falling back to host HOME.
	if _, err := config.FindRepoRootWithEnv("~/proj/sub", map[string]string{}, "linux"); err == nil {
		t.Fatal("expected FindRepoRootWithEnv to fail closed when explicit env omits HOME")
	}
}
