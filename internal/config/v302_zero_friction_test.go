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

func TestV302ZeroHaltStandardDefaultsAndEffectiveHelpers(t *testing.T) {
	t.Parallel()

	// Nil config defaults fail-closed to enforce for anti-tamper and protected files.
	var nilCfg *config.Config
	if got := nilCfg.EffectiveConfigAntiTamper(); got != "enforce" {
		t.Errorf("nil.EffectiveConfigAntiTamper() = %q, want enforce", got)
	}
	if got := nilCfg.EffectiveProtectedFilesMode(); got != "enforce" {
		t.Errorf("nil.EffectiveProtectedFilesMode() = %q, want enforce", got)
	}

	// Profile defaults matrix for the 3 new guard keys + zero-halt standard overrides.
	cases := []struct {
		profile          string
		antiTamper       string
		protectedMode    string
		leadDelegation   string
		maxFollowups     int
		allowAgentAO     bool
		planConfirm      string
		sweepGate        string
		findingsHygiene  string
		nonConvergence   string
		reqExplicitModel string
		coordAckPause    string
		archProvenance   string
	}{
		{
			profile: "light", antiTamper: "off", protectedMode: "off", leadDelegation: "off",
			maxFollowups: 0, allowAgentAO: true, planConfirm: "off", sweepGate: "off",
			findingsHygiene: "off", nonConvergence: "off", reqExplicitModel: "off",
			coordAckPause: "off", archProvenance: "off",
		},
		{
			profile: "standard", antiTamper: "advisory", protectedMode: "advisory", leadDelegation: "advisory",
			maxFollowups: 0, allowAgentAO: true, planConfirm: "off", sweepGate: "advisory",
			findingsHygiene: "advisory", nonConvergence: "advisory", reqExplicitModel: "off",
			coordAckPause: "off", archProvenance: "advisory",
		},
		{
			profile: "strict", antiTamper: "enforce", protectedMode: "enforce", leadDelegation: "enforce",
			maxFollowups: 2, allowAgentAO: false, planConfirm: "always", sweepGate: "enforce",
			findingsHygiene: "enforce", nonConvergence: "enforce", reqExplicitModel: "always",
			coordAckPause: "escalated", archProvenance: "enforce",
		},
	}

	for _, tc := range cases {
		cfg, err := config.DefaultConfigForProfile(tc.profile)
		if err != nil {
			t.Fatalf("DefaultConfigForProfile(%s): %v", tc.profile, err)
		}
		if got := cfg.EffectiveConfigAntiTamper(); got != tc.antiTamper {
			t.Errorf("%s EffectiveConfigAntiTamper = %q, want %q", tc.profile, got, tc.antiTamper)
		}
		if got := cfg.EffectiveProtectedFilesMode(); got != tc.protectedMode {
			t.Errorf("%s EffectiveProtectedFilesMode = %q, want %q", tc.profile, got, tc.protectedMode)
		}
		if got := cfg.EffectiveWorkflow().LeadDelegationMode; got != tc.leadDelegation {
			t.Errorf("%s EffectiveWorkflow().LeadDelegationMode = %q, want %q", tc.profile, got, tc.leadDelegation)
		}
		if cfg.Hygiene.MaxFollowupsBeforeCheckin != tc.maxFollowups {
			t.Errorf("%s MaxFollowupsBeforeCheckin = %d, want %d", tc.profile, cfg.Hygiene.MaxFollowupsBeforeCheckin, tc.maxFollowups)
		}
		if cfg.Hygiene.AllowAgentAllowOnce != tc.allowAgentAO {
			t.Errorf("%s AllowAgentAllowOnce = %v, want %v", tc.profile, cfg.Hygiene.AllowAgentAllowOnce, tc.allowAgentAO)
		}
		if cfg.Workflow.PlanConfirmation != tc.planConfirm {
			t.Errorf("%s PlanConfirmation = %q, want %q", tc.profile, cfg.Workflow.PlanConfirmation, tc.planConfirm)
		}
		if cfg.Workflow.SweepGate != tc.sweepGate {
			t.Errorf("%s SweepGate = %q, want %q", tc.profile, cfg.Workflow.SweepGate, tc.sweepGate)
		}
		if cfg.Workflow.FindingsHygieneMode != tc.findingsHygiene {
			t.Errorf("%s FindingsHygieneMode = %q, want %q", tc.profile, cfg.Workflow.FindingsHygieneMode, tc.findingsHygiene)
		}
		if cfg.Workflow.NonConvergenceMode != tc.nonConvergence {
			t.Errorf("%s NonConvergenceMode = %q, want %q", tc.profile, cfg.Workflow.NonConvergenceMode, tc.nonConvergence)
		}
		if cfg.Specialists.RequireExplicitModel != tc.reqExplicitModel {
			t.Errorf("%s RequireExplicitModel = %q, want %q", tc.profile, cfg.Specialists.RequireExplicitModel, tc.reqExplicitModel)
		}
		if cfg.Specialists.CoordinatorAckPause != tc.coordAckPause {
			t.Errorf("%s CoordinatorAckPause = %q, want %q", tc.profile, cfg.Specialists.CoordinatorAckPause, tc.coordAckPause)
		}
		if cfg.Specialists.ArchitectProvenance != tc.archProvenance {
			t.Errorf("%s ArchitectProvenance = %q, want %q", tc.profile, cfg.Specialists.ArchitectProvenance, tc.archProvenance)
		}

		// DumpConfig(false) omits the 3 new keys when matching profile defaults;
		// DumpConfig(true) emits all 3.
		compact, err := config.DumpConfig(cfg, false)
		if err != nil {
			t.Fatalf("DumpConfig(%s, false): %v", tc.profile, err)
		}
		for _, k := range []string{"config_anti_tamper", "protected_files_mode", "lead_delegation_mode"} {
			if strings.Contains(compact, k) {
				t.Errorf("%s DumpConfig(false) must omit default %s:\n%s", tc.profile, k, compact)
			}
		}
		full, err := config.DumpConfig(cfg, true)
		if err != nil {
			t.Fatalf("DumpConfig(%s, true): %v", tc.profile, err)
		}
		for _, k := range []string{"config_anti_tamper =", "protected_files_mode =", "lead_delegation_mode ="} {
			if !strings.Contains(full, k) {
				t.Errorf("%s DumpConfig(true) missing %q", tc.profile, k)
			}
		}
	}

	// Minimal legacy v2/v3 .maldrek.toml and user config.toml auto-inherit zero-halt standard.
	ctx := context.Background()
	repo := t.TempDir()
	home := t.TempDir()
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config")}
	minimalTOML := "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n[maldrek.git]\ndefault_branch = \"main\"\n"
	if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte(minimalTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	userPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userPath, []byte("[maldrek]\nprofile = \"standard\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux"})
	if err != nil {
		t.Fatalf("config.Load minimal standard: %v", err)
	}
	if loaded.EffectiveConfigAntiTamper() != "advisory" ||
		loaded.EffectiveProtectedFilesMode() != "advisory" ||
		loaded.EffectiveWorkflow().LeadDelegationMode != "advisory" ||
		loaded.Hygiene.MaxFollowupsBeforeCheckin != 0 ||
		!loaded.Hygiene.AllowAgentAllowOnce ||
		loaded.Workflow.PlanConfirmation != "off" ||
		loaded.Workflow.SweepGate != "advisory" ||
		loaded.Specialists.RequireExplicitModel != "off" ||
		loaded.Specialists.CoordinatorAckPause != "off" {
		t.Errorf("minimal standard did not auto-inherit zero-halt defaults: %+v", loaded)
	}
	stdCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	compactStd, err := config.DumpConfig(stdCfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if bf, berr := config.BackfillProjectConfigTOML(compactStd, config.ConfigFilename); berr != nil || bf.Action != "unchanged" || len(bf.Changes) != 0 {
		t.Errorf("compact standard triggered unexpected backfill: res=%+v err=%v", bf, berr)
	}
	// Backfilling minimal legacy v2/v3 TOML must never stamp the 3 profile-governed guard keys.
	if bf, berr := config.BackfillProjectConfigTOML(minimalTOML, config.ConfigFilename); berr != nil {
		t.Errorf("BackfillProjectConfigTOML(minimalTOML) error: %v", berr)
	} else {
		for _, k := range []string{"config_anti_tamper", "protected_files_mode", "lead_delegation_mode"} {
			if strings.Contains(bf.Content, k) {
				t.Errorf("BackfillProjectConfigTOML(minimalTOML) must not stamp %s:\n%s", k, bf.Content)
			}
		}
	}

	// Local override setting repo-locked hygiene.config_anti_tamper must fail closed with *ConfigError.
	if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte("[maldrek.hygiene]\nconfig_anti_tamper = \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, localErr := config.Load(ctx, repo, config.LoadOptions{HomeDir: home, Env: env, Platform: "linux"})
	var cfgErr *config.ConfigError
	if !errors.As(localErr, &cfgErr) || !strings.Contains(localErr.Error(), "config_anti_tamper") {
		t.Fatalf("expected *ConfigError rejecting config_anti_tamper in local config, got: %v", localErr)
	}
}
