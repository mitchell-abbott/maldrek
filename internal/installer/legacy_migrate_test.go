package installer_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
	"github.com/mitchell-abbott/maldrek/v3/internal/scaffoldci"
	"github.com/mitchell-abbott/maldrek/v3/internal/templates"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

func writeMigrateFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestMigrateLegacyRepoFullRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()

	// 1. Legacy .stewardkit.toml
	legacyTOML := "[stewardkit]\n" +
		"schema_version = 1\n" +
		"profile = \"standard\"\n" +
		"harnesses = [\"claude\", \"copilot\", \"cursor\"]\n\n" +
		"[stewardkit.bar]\n" +
		"ratchet_no_growth_globs = [\"**/*.go\"]\n\n" +
		"[stewardkit.specialists]\n" +
		"repo_dir = \".stewardkit/specialists\"\n\n" +
		"[stewardkit.git]\n" +
		"blocked_staged_globs = [\".stewardkit.local.toml\", \".env.*\"]\n"
	writeMigrateFile(t, filepath.Join(repo, config.LegacyConfigFilename), legacyTOML)

	// 2. Legacy tailored specialist SKILL.md (must preserve body & generated_at byte-for-byte)
	const specBody = "# Backend Specialist\n\nCustom rule referencing stewardkit-tailored-backend in body must stay intact.\n"
	const specGenAt = "2026-01-15T12:00:00Z"
	legacySkill := "---\n" +
		"name: stewardkit-tailored-backend\n" +
		"stewardkit_version: \"2.0.0\"\n" +
		"generated_at: \"" + specGenAt + "\"\n" +
		"---\n\n" + specBody
	writeMigrateFile(t, filepath.Join(repo, ".stewardkit", "specialists", "backend", "SKILL.md"), legacySkill)

	// 3. Legacy .gitignore referencing .stewardkit.local.toml without .maldrek.local.toml
	writeMigrateFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n.stewardkit.local.toml\n")

	// 4. Legacy renamed instructions, cursor rules, and hooks
	writeMigrateFile(t, filepath.Join(repo, ".github", "instructions", "stewardkit.instructions.md"),
		"---\napplyTo: \"**\"\n---\n"+markers.LegacyStartMarker+"\nold block\n"+markers.LegacyEndMarker+"\n")
	writeMigrateFile(t, filepath.Join(repo, ".cursor", "rules", "stewardkit.mdc"),
		"---\ndescription: rules\n---\n"+markers.LegacyStartMarker+"\nold\n"+markers.LegacyEndMarker+"\n")
	writeMigrateFile(t, filepath.Join(repo, ".github", "hooks", "stewardkit.json"),
		`{"hooks":[{"cmd":"stewardkit hooks guard"}]}`)
	writeMigrateFile(t, filepath.Join(repo, ".kiro", "hooks", "stewardkit.json"),
		`{"hooks":[{"cmd":"stewardkit hooks guard"}]}`)

	// 5. Legacy markers in AGENTS.md with unmanaged content preserved
	writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"),
		"# Team Rules\n\nKeep me untouched.\n\n"+markers.LegacyStartMarker+"\nold contract\n"+markers.LegacyEndMarker+"\n")

	// First: --check reports drift and mutates nothing.
	checkActions, checkCfg, err := installer.MigrateLegacyRepo(ctx, repo, true, false)
	if err != nil {
		t.Fatalf("MigrateLegacyRepo(check): %v", err)
	}
	if checkCfg == nil {
		t.Fatal("expected in-memory migrated config under check=true")
	}
	if len(checkActions) == 0 {
		t.Fatal("expected migration actions under check=true")
	}
	for _, a := range checkActions {
		if a.Action != "drift" {
			t.Errorf("check action = %q for %s, want drift", a.Action, a.Source)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, config.LegacyConfigFilename)); err != nil {
		t.Fatalf("check=true unexpectedly removed legacy config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, config.ConfigFilename)); err == nil {
		t.Fatal("check=true unexpectedly created .maldrek.toml")
	}

	// Second: --dry-run reports would_migrate and mutates nothing.
	dryActions, dryCfg, err := installer.MigrateLegacyRepo(ctx, repo, false, true)
	if err != nil {
		t.Fatalf("MigrateLegacyRepo(dryRun): %v", err)
	}
	if dryCfg == nil {
		t.Fatal("expected in-memory migrated config under dryRun=true")
	}
	for _, a := range dryActions {
		if a.Action != "would_migrate" {
			t.Errorf("dryRun action = %q for %s, want would_migrate", a.Action, a.Source)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, config.ConfigFilename)); err == nil {
		t.Fatal("dryRun=true unexpectedly created .maldrek.toml")
	}

	// Third: SyncRepo runs MigrateLegacyRepo before rendering managed blocks.
	report, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{})
	if err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	if len(report.LegacyMigrations) == 0 {
		t.Fatal("expected SyncReport.LegacyMigrations to be populated")
	}

	// Verify .maldrek.toml created and .stewardkit.toml removed.
	if _, err := os.Stat(filepath.Join(repo, config.LegacyConfigFilename)); !os.IsNotExist(err) {
		t.Errorf("expected .stewardkit.toml removed, stat err = %v", err)
	}
	gotTOML, err := os.ReadFile(filepath.Join(repo, config.ConfigFilename))
	if err != nil {
		t.Fatalf("read .maldrek.toml: %v", err)
	}
	for _, want := range []string{"[maldrek]", ".maldrek/specialists", ".maldrek.local.toml"} {
		if !strings.Contains(string(gotTOML), want) {
			t.Errorf(".maldrek.toml missing %q:\n%s", want, gotTOML)
		}
	}
	if strings.Contains(string(gotTOML), "ratchet_no_growth_globs") {
		t.Errorf(".maldrek.toml retained removed ratchet_no_growth_globs:\n%s", gotTOML)
	}

	// Verify specialist migrated with body + generated_at preserved byte-for-byte, and empty .stewardkit pruned.
	gotSkillBytes, err := os.ReadFile(filepath.Join(repo, ".maldrek", "specialists", "backend", "SKILL.md"))
	if err != nil {
		t.Fatalf("read migrated SKILL.md: %v", err)
	}
	gotSkill := string(gotSkillBytes)
	for _, want := range []string{
		"name: maldrek-tailored-backend",
		`maldrek_version: "2.0.0"`,
		`generated_at: "` + specGenAt + `"`,
		specBody,
	} {
		if !strings.Contains(gotSkill, want) {
			t.Errorf("migrated SKILL.md missing %q:\n%s", want, gotSkill)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".stewardkit")); !os.IsNotExist(err) {
		t.Errorf("expected empty .stewardkit directory pruned, stat err = %v", err)
	}

	// Verify .gitignore updated idempotently.
	gotGI, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	if !strings.Contains(string(gotGI), ".maldrek.local.toml") {
		t.Errorf(".gitignore missing .maldrek.local.toml:\n%s", gotGI)
	}

	// Verify renamed hooks rewritten cleanly.
	for _, rel := range []string{".github/hooks/maldrek.json", ".kiro/hooks/maldrek.json"} {
		data, err := os.ReadFile(filepath.Join(repo, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(data), "maldrek hooks guard") {
			t.Errorf("%s not rewritten: %s", rel, data)
		}
	}

	// Verify AGENTS.md preserves unmanaged rules and now uses maldrek markers.
	gotAgents, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if !strings.Contains(string(gotAgents), "# Team Rules\n\nKeep me untouched.") {
		t.Errorf("AGENTS.md lost unmanaged rules:\n%s", gotAgents)
	}
	if !strings.Contains(string(gotAgents), markers.StartMarker) || strings.Contains(string(gotAgents), markers.LegacyStartMarker) {
		t.Errorf("AGENTS.md markers not migrated:\n%s", gotAgents)
	}

	// Re-running MigrateLegacyRepo is a clean no-op.
	again, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
	if err != nil {
		t.Fatalf("second MigrateLegacyRepo: %v", err)
	}
	if len(again) != 0 {
		t.Errorf("expected idempotent 0 actions on second run, got %+v", again)
	}
}

func TestSyncReportHasDriftIncludesLegacyMigrationDrift(t *testing.T) {
	t.Parallel()
	r := &installer.SyncReport{
		LegacyMigrations: []installer.LegacyRepoMigrationAction{
			{Source: ".stewardkit.toml", Target: ".maldrek.toml", Action: "drift"},
		},
	}
	if !r.HasDrift() {
		t.Error("expected HasDrift() == true for legacy migration drift")
	}
}

func TestSyncRepoPreMigrationCheckDryRunAndGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. ModeExcluded fails closed BEFORE MigrateLegacyRepo.
	exclRepo := t.TempDir()
	writeMigrateFile(t, filepath.Join(exclRepo, config.LegacyConfigFilename), "[stewardkit]\nprofile = \"standard\"\n")
	exclCfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	exclCfg.Mode = config.ModeExcluded
	if _, err := installer.SyncRepo(ctx, exclRepo, installer.SyncOptions{Config: exclCfg}); err == nil {
		t.Fatal("expected SyncRepo to fail closed on ModeExcluded")
	}
	if _, err := os.Stat(filepath.Join(exclRepo, config.LegacyConfigFilename)); err != nil {
		t.Fatalf("ModeExcluded unexpectedly mutated .stewardkit.toml: %v", err)
	}

	// 2. Global Mode (neither config exists) fails closed before MigrateLegacyRepo.
	globalRepo := t.TempDir()
	writeMigrateFile(t, filepath.Join(globalRepo, "AGENTS.md"), markers.LegacyStartMarker+"\nlegacy\n"+markers.LegacyEndMarker+"\n")
	if _, err := installer.SyncRepo(ctx, globalRepo, installer.SyncOptions{}); err == nil {
		t.Fatal("expected SyncRepo to fail closed in Global Mode")
	}
	if raw, err := os.ReadFile(filepath.Join(globalRepo, "AGENTS.md")); err != nil || !strings.Contains(string(raw), markers.LegacyStartMarker) {
		t.Fatalf("Global Mode unexpectedly mutated AGENTS.md: err=%v raw=%q", err, raw)
	}

	// 3. Pre-migration repo: --dry-run --backfill-config --backfill-harnesses, --check,
	//    fenced legacy marker preservation, custom antigravity_file = "GEMINI.md",
	//    and passing canonical_rules on secondary CLAUDE.md.
	repo := t.TempDir()
	legacyTOML := "[stewardkit]\n" +
		"schema_version = 1\n" +
		"profile = \"standard\"\n" +
		"antigravity_file = \"GEMINI.md\"\n" +
		"harnesses = [\"antigravity\", \"claude\", \"copilot\"]\n"
	writeMigrateFile(t, filepath.Join(repo, config.LegacyConfigFilename), legacyTOML)
	fencedExample := "```markdown\n" + markers.LegacyStartMarker + "\nexample\n" + markers.LegacyEndMarker + "\n```\n"
	geminiLegacy := "# Canonical\n\n" + fencedExample + "\n" + markers.LegacyStartMarker + "\nold block\n" + markers.LegacyEndMarker + "\n"
	writeMigrateFile(t, filepath.Join(repo, "GEMINI.md"), geminiLegacy)
	writeMigrateFile(t, filepath.Join(repo, "CLAUDE.md"), markers.LegacyStartMarker+"\nold block\n"+markers.LegacyEndMarker+"\n")
	writeMigrateFile(t, filepath.Join(repo, ".github", "instructions", "stewardkit.instructions.md"),
		"---\napplyTo: \"**\"\n---\n"+markers.LegacyStartMarker+"\nold block\n"+markers.LegacyEndMarker+"\n")

	dryRep, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{
		DryRun:            true,
		BackfillConfig:    true,
		BackfillHarnesses: true,
	})
	if err != nil {
		t.Fatalf("SyncRepo(--dry-run --backfill-config --backfill-harnesses) on legacy repo: %v", err)
	}
	if len(dryRep.Errors) > 0 {
		t.Fatalf("unexpected dry-run errors: %v", dryRep.Errors)
	}
	if dryRep.CanonicalRules != nil && !dryRep.CanonicalRules.OK {
		t.Fatalf("expected canonical_rules OK under dry-run on legacy repo, got %+v", dryRep.CanonicalRules)
	}
	if _, err := os.Stat(filepath.Join(repo, config.ConfigFilename)); err == nil {
		t.Fatal("dry-run unexpectedly created .maldrek.toml")
	}

	checkRep, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{Check: true})
	if err != nil {
		t.Fatalf("SyncRepo(--check) on legacy repo: %v", err)
	}
	if len(checkRep.Errors) > 0 {
		t.Fatalf("unexpected --check errors on legacy repo: %v", checkRep.Errors)
	}
	if checkRep.CanonicalRules != nil && !checkRep.CanonicalRules.OK {
		t.Fatalf("expected canonical_rules OK under --check on legacy repo, got %+v", checkRep.CanonicalRules)
	}

	// Live sync migrates custom GEMINI.md while keeping fenced legacy marker example intact.
	liveRep, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{})
	if err != nil {
		t.Fatalf("SyncRepo(live) on legacy repo: %v", err)
	}
	if len(liveRep.Errors) > 0 {
		t.Fatalf("unexpected live sync errors: %v", liveRep.Errors)
	}
	gotGemini, err := os.ReadFile(filepath.Join(repo, "GEMINI.md"))
	if err != nil {
		t.Fatalf("read GEMINI.md: %v", err)
	}
	if !strings.Contains(string(gotGemini), fencedExample) {
		t.Errorf("GEMINI.md fenced legacy marker example was corrupted:\n%s", gotGemini)
	}
	if !strings.Contains(string(gotGemini), markers.StartMarker) {
		t.Errorf("GEMINI.md missing maldrek start marker:\n%s", gotGemini)
	}
	if strings.Count(string(gotGemini), markers.StartMarker) != 1 {
		t.Errorf("GEMINI.md has duplicate maldrek start markers:\n%s", gotGemini)
	}
}

func TestUninstallRepoLegacyFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	writeMigrateFile(t, filepath.Join(repo, config.LegacyConfigFilename), "[stewardkit]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
	writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"), "# Keep me\n\n"+markers.LegacyStartMarker+"\nlegacy\n"+markers.LegacyEndMarker+"\n")

	actions, err := installer.UninstallRepo(ctx, repo, installer.UninstallRepoOptions{RemoveConfig: true})
	if err != nil {
		t.Fatalf("UninstallRepo(legacy): %v", err)
	}
	if len(actions) == 0 {
		t.Fatal("expected uninstall actions")
	}
	gotAgents, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if strings.Contains(string(gotAgents), markers.LegacyStartMarker) || !strings.Contains(string(gotAgents), "# Keep me") {
		t.Errorf("unexpected AGENTS.md after legacy uninstall:\n%s", gotAgents)
	}
	if _, err := os.Stat(filepath.Join(repo, config.LegacyConfigFilename)); !os.IsNotExist(err) {
		t.Errorf("expected .stewardkit.toml removed, stat err = %v", err)
	}
}

func TestMigrateLegacyCIWorkflow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("scaffolded_workflow_migrated_and_duplicate_removed", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		legacyWF := `name: StewardKit Checks
on:
  pull_request:
    branches: [develop]
jobs:
  stewardkit:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install StewardKit
        run: |
          TAG="${STEWARDKIT_VERSION:-v2.0.0}"
          echo "mitchell-abbott/stewardkit"
      - run: stewardkit check-bar --base origin/develop
`
		writeMigrateFile(t, filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel), legacyWF)

		checkActions, _, err := installer.MigrateLegacyRepo(ctx, repo, true, false)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		foundDrift := false
		for _, a := range checkActions {
			if a.Source == scaffoldci.LegacyCIWorkflowRel && a.Action == "drift" {
				foundDrift = true
			}
		}
		if !foundDrift {
			t.Fatalf("expected drift action for %s, got %+v", scaffoldci.LegacyCIWorkflowRel, checkActions)
		}

		actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		foundMigrated := false
		for _, a := range actions {
			if a.Source == scaffoldci.LegacyCIWorkflowRel && a.Target == scaffoldci.CIWorkflowRel && a.Action == "migrated" {
				foundMigrated = true
			}
		}
		if !foundMigrated {
			t.Fatalf("expected migrated action for CI workflow, got %+v", actions)
		}
		if _, err := os.Stat(filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel)); !os.IsNotExist(err) {
			t.Fatalf("expected legacy workflow removed, err=%v", err)
		}
		got, err := os.ReadFile(filepath.Join(repo, scaffoldci.CIWorkflowRel))
		if err != nil {
			t.Fatalf("read migrated workflow: %v", err)
		}
		if !strings.Contains(string(got), "check-bar") || !strings.Contains(string(got), "develop") {
			t.Errorf("migrated workflow lost check-bar or base branch:\n%s", got)
		}

		// Placing a redundant scaffolded legacy file alongside maldrek-ci.yml removes the duplicate.
		writeMigrateFile(t, filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel), legacyWF)
		dupActions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("dup migrate: %v", err)
		}
		foundDup := false
		for _, a := range dupActions {
			if a.Source == scaffoldci.LegacyCIWorkflowRel && a.Action == "removed_duplicate" {
				foundDup = true
			}
		}
		if !foundDup {
			t.Fatalf("expected removed_duplicate action, got %+v", dupActions)
		}
		if _, err := os.Stat(filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel)); !os.IsNotExist(err) {
			t.Fatalf("expected duplicate legacy workflow removed, err=%v", err)
		}
	})

	t.Run("custom_non_scaffolded_workflow_warns_without_deleting", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		customWF := "name: Custom CI\non: [push]\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo hi\n"
		writeMigrateFile(t, filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel), customWF)

		actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		foundWarn := false
		for _, a := range actions {
			if a.Source == scaffoldci.LegacyCIWorkflowRel && a.Action == "warning" {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("expected warning for custom workflow, got %+v", actions)
		}
		if _, err := os.Stat(filepath.Join(repo, scaffoldci.LegacyCIWorkflowRel)); err != nil {
			t.Fatalf("custom workflow should not be deleted: %v", err)
		}
	})
}

func TestMigrateLegacyPreCommitConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("url_variants_all_5_ids_local_comments_and_args", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		pcYAML := `# keep this comment
repos:
  - repo: https://github.com/mitchell-abbott/stewardkit.git
    rev: v2.1.0
    hooks:
      - id: stewardkit-sync-check
        args: [--strict]
      - id: stewardkit-check-tests
      - id: stewardkit-check-bar
      - id: stewardkit-doctor
      - id: stewardkit-pre-push-guard
  - repo: git@github.com:mitchell-abbott/stewardkit.git
    rev: v3.0.0
    hooks:
      - id: stewardkit-check-bar
  - repo: ssh://git@github.com/mitchell-abbott/maldrek/
    rev: main
    hooks:
      - id: stewardkit-doctor
  - repo: local
    hooks:
      - id: stewardkit-check-tests
        name: StewardKit Tests
        entry: stewardkit check-tests --json
        language: system
      - id: unrelated-hook
        name: Custom Hook
        entry: echo ok
        language: system
`
		writeMigrateFile(t, filepath.Join(repo, installer.PreCommitConfigRel), pcYAML)
		if !installer.HasLegacyPreCommitConfig(repo) {
			t.Fatal("expected HasLegacyPreCommitConfig == true")
		}

		actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		found := false
		for _, a := range actions {
			if a.Source == installer.PreCommitConfigRel && a.Action == "updated" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected updated action for %s, got %+v", installer.PreCommitConfigRel, actions)
		}

		gotBytes, err := os.ReadFile(filepath.Join(repo, installer.PreCommitConfigRel))
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		for _, want := range []string{
			"# keep this comment",
			"https://github.com/mitchell-abbott/maldrek.git",
			"git@github.com:mitchell-abbott/maldrek.git",
			"ssh://git@github.com/mitchell-abbott/maldrek/",
			"rev: v3.0.0",
			"rev: main",
			"maldrek-sync-check",
			"maldrek-check-tests",
			"maldrek-check-bar",
			"maldrek-doctor",
			"maldrek-pre-push-guard",
			"args: [--strict]",
			"name: Maldrek Tests",
			"entry: maldrek check-tests --json",
			"id: unrelated-hook",
			"entry: echo ok",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("migrated .pre-commit-config.yaml missing %q:\n%s", want, got)
			}
		}
		if curTag, err := scaffoldci.ValidatePinVersion("current"); err == nil && strings.HasPrefix(version.Version, "3") {
			if !strings.Contains(got, "rev: "+curTag) {
				t.Errorf("expected < v3 rev bumped to %s:\n%s", curTag, got)
			}
		}
		if installer.HasLegacyPreCommitConfig(repo) {
			t.Errorf("expected HasLegacyPreCommitConfig == false after migration:\n%s", got)
		}
	})

	t.Run("invalid_yaml_fails_safe_with_warning", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		writeMigrateFile(t, filepath.Join(repo, installer.PreCommitConfigRel), "repos: [\n  unclosed\n")
		if installer.HasLegacyPreCommitConfig(repo) {
			t.Fatal("expected HasLegacyPreCommitConfig == false on invalid YAML")
		}
		actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("unexpected error on invalid YAML: %v", err)
		}
		foundWarn := false
		for _, a := range actions {
			if a.Source == installer.PreCommitConfigRel && a.Action == "warning" {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("expected warning action for invalid YAML, got %+v", actions)
		}
	})

	t.Run("preserves_two_space_indent_for_sequence_items", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		pcYAML := "repos:\n  - repo: https://github.com/mitchell-abbott/stewardkit\n    rev: v2.1.0\n    hooks:\n      - id: stewardkit-check-bar\n"
		writeMigrateFile(t, filepath.Join(repo, installer.PreCommitConfigRel), pcYAML)
		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		gotBytes, err := os.ReadFile(filepath.Join(repo, installer.PreCommitConfigRel))
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		if !strings.Contains(got, "\n  - repo: https://github.com/mitchell-abbott/maldrek\n") {
			t.Errorf("expected 2-space indent preserved for sequence item, got:\n%s", got)
		}
		if strings.Contains(got, "\n    - repo:") {
			t.Errorf("unexpected 4-space re-indent of sequence item:\n%s", got)
		}
	})
}

func TestMigrateLegacyProjectAndLocalConfigEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("in_place_maldrek_toml_and_local_config_migration", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[stewardkit]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		writeMigrateFile(t, filepath.Join(repo, config.LegacyLocalConfigFilename), "[stewardkit]\norchestration_mode = \"single-agent\"\n")

		actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		var sawProj, sawLocal bool
		for _, a := range actions {
			if a.Source == config.ConfigFilename && a.Action == "updated" {
				sawProj = true
			}
			if a.Source == config.LegacyLocalConfigFilename && a.Target == config.LocalConfigFilename && a.Action == "migrated" {
				sawLocal = true
			}
		}
		if !sawProj || !sawLocal {
			t.Fatalf("expected both in-place project and local migration, got %+v", actions)
		}
		if _, err := os.Stat(filepath.Join(repo, config.LegacyLocalConfigFilename)); !os.IsNotExist(err) {
			t.Fatalf("expected .stewardkit.local.toml removed, err=%v", err)
		}
		gotLocal, err := os.ReadFile(filepath.Join(repo, config.LocalConfigFilename))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(gotLocal), "[maldrek]") {
			t.Errorf("migrated .maldrek.local.toml missing [maldrek]:\n%s", gotLocal)
		}
	})

	t.Run("coexistence_never_clobbers_and_reports_drift_or_warning", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"strict\"\nharnesses = [\"codex\"]\n")
		writeMigrateFile(t, filepath.Join(repo, config.LegacyConfigFilename), "[stewardkit]\nprofile = \"light\"\n")
		writeMigrateFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek]\norchestration_mode = \"subagents\"\n")
		writeMigrateFile(t, filepath.Join(repo, config.LegacyLocalConfigFilename), "[stewardkit]\norchestration_mode = \"single-agent\"\n")

		checkActions, _, err := installer.MigrateLegacyRepo(ctx, repo, true, false)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		for _, src := range []string{config.LegacyConfigFilename, config.LegacyLocalConfigFilename} {
			found := false
			for _, a := range checkActions {
				if a.Source == src && a.Action == "drift" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected drift for coexisting %s, got %+v", src, checkActions)
			}
		}

		liveActions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
		if err != nil {
			t.Fatalf("live: %v", err)
		}
		for _, src := range []string{config.LegacyConfigFilename, config.LegacyLocalConfigFilename} {
			found := false
			for _, a := range liveActions {
				if a.Source == src && a.Action == "warning" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected warning for coexisting %s, got %+v", src, liveActions)
			}
		}
		gotProj, _ := os.ReadFile(filepath.Join(repo, config.ConfigFilename))
		if !strings.Contains(string(gotProj), `profile = "strict"`) {
			t.Errorf(".maldrek.toml was clobbered:\n%s", gotProj)
		}
	})

	t.Run("symlink_rejected", func(t *testing.T) {
		repo := t.TempDir()
		outside := filepath.Join(t.TempDir(), "outside.local.toml")
		writeMigrateFile(t, outside, "[stewardkit]\norchestration_mode = \"single-agent\"\n")
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
		if err := os.Symlink(outside, filepath.Join(repo, config.LegacyLocalConfigFilename)); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err == nil {
			t.Fatal("expected symlinked .stewardkit.local.toml to be rejected")
		}
	})
}

func TestMigrateLegacyArtifactsDuplicatesCursorAndBOM(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	repo := t.TempDir()
	writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename),
		"[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\", \"copilot\", \"cursor\"]\n\n[maldrek.specialists]\nrepo_dir = \"custom/specs\"\n")

	// Purely managed duplicate Copilot instructions -> removed.
	writeMigrateFile(t, filepath.Join(repo, ".github/instructions/maldrek.instructions.md"),
		"---\napplyTo: \"**\"\n---\n"+markers.StartMarker+"\ncurrent\n"+markers.EndMarker+"\n")
	writeMigrateFile(t, filepath.Join(repo, ".github/instructions/stewardkit.instructions.md"),
		"---\napplyTo: \"**\"\n---\n"+markers.LegacyStartMarker+"\nold\n"+markers.LegacyEndMarker+"\n")

	// Duplicate Kiro hooks with custom hook -> preserved with warning.
	writeMigrateFile(t, filepath.Join(repo, ".kiro/hooks/maldrek.json"),
		`{"hooks":[{"cmd":"maldrek hooks guard"}]}`)
	writeMigrateFile(t, filepath.Join(repo, ".kiro/hooks/stewardkit.json"),
		`{"hooks":[{"cmd":"stewardkit hooks guard"},{"cmd":"echo custom-hook"}]}`)

	// Already-migrated .cursor/rules/maldrek.mdc with stale managed block (no "stewardkit" substring).
	writeMigrateFile(t, filepath.Join(repo, ".cursor/rules/maldrek.mdc"),
		"---\ndescription: rules\n---\n"+markers.StartMarker+"\n## Workflow Contract\nold drifted content\n"+markers.EndMarker+"\n")

	// BOM-prefixed specialist in custom repo_dir + coexistence in .stewardkit/specialists.
	const body = "# Custom Domain\nBody kept byte-for-byte.\n"
	writeMigrateFile(t, filepath.Join(repo, "custom/specs/api/SKILL.md"),
		"\ufeff---\nname: stewardkit-tailored-api\nstewardkit_version: \"2.0.0\"\ngenerated_at: \"2026-01-01T00:00:00Z\"\n---\n"+body)
	writeMigrateFile(t, filepath.Join(repo, ".stewardkit/specialists/dup/SKILL.md"),
		"---\nname: stewardkit-tailored-dup\nstewardkit_version: \"2.0.0\"\n---\n# Old\n")
	writeMigrateFile(t, filepath.Join(repo, ".maldrek/specialists/dup/SKILL.md"),
		"---\nname: maldrek-tailored-dup\nmaldrek_version: \"3.0.0\"\n---\n# New\n")

	// Unconfigured rule file with legacy markers -> swapped & re-rendered.
	writeMigrateFile(t, filepath.Join(repo, "GEMINI.md"),
		"# Gemini Rules\n\n"+markers.LegacyStartMarker+"\nold stewardkit block\n"+markers.LegacyEndMarker+"\n")

	actions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false)
	if err != nil {
		t.Fatalf("MigrateLegacyRepo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".github/instructions/stewardkit.instructions.md")); !os.IsNotExist(err) {
		t.Errorf("expected purely managed duplicate instructions removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".kiro/hooks/stewardkit.json")); err != nil {
		t.Errorf("expected custom-hook duplicate preserved: %v", err)
	}
	gotCursor, _ := os.ReadFile(filepath.Join(repo, ".cursor/rules/maldrek.mdc"))
	if strings.Contains(string(gotCursor), "old drifted content") || !strings.Contains(string(gotCursor), "Workflow Contract (`maldrek`)") {
		t.Errorf(".cursor/rules/maldrek.mdc not refreshed:\n%s", gotCursor)
	}
	gotSpec, _ := os.ReadFile(filepath.Join(repo, "custom/specs/api/SKILL.md"))
	if !strings.HasPrefix(string(gotSpec), "\ufeff") || !strings.Contains(string(gotSpec), "name: maldrek-tailored-api") || !strings.Contains(string(gotSpec), body) {
		t.Errorf("BOM specialist in custom repo_dir not migrated cleanly:\n%q", string(gotSpec))
	}
	gotGemini, _ := os.ReadFile(filepath.Join(repo, "GEMINI.md"))
	if strings.Contains(string(gotGemini), markers.LegacyStartMarker) || !strings.Contains(string(gotGemini), "Workflow Contract (`maldrek`)") {
		t.Errorf("unconfigured rule file not re-rendered:\n%s", gotGemini)
	}
	sawDupWarn := false
	sawSpecCoexist := false
	for _, a := range actions {
		if a.Source == ".kiro/hooks/stewardkit.json" && a.Action == "warning" {
			sawDupWarn = true
		}
		if a.Source == ".stewardkit/specialists/dup/SKILL.md" && a.Action == "warning" {
			sawSpecCoexist = true
		}
	}
	if !sawDupWarn || !sawSpecCoexist {
		t.Fatalf("expected warnings for custom hook dup and specialist coexistence, got %+v", actions)
	}
}

func TestCheckSyncDriftIncludesLegacyMigrations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
	if _, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	writeMigrateFile(t, filepath.Join(repo, installer.PreCommitConfigRel),
		"repos:\n  - repo: https://github.com/mitchell-abbott/stewardkit\n    rev: v2.0.0\n    hooks:\n      - id: stewardkit-check-bar\n")

	cfg, err := config.Load(ctx, repo, config.LoadOptions{DisableLocal: true, DisableUser: true})
	if err != nil {
		t.Fatal(err)
	}
	drifted, _ := installer.CheckSyncDrift(ctx, repo, cfg)
	found := false
	for _, d := range drifted {
		if d == installer.PreCommitConfigRel {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected CheckSyncDrift to include %s, got %v", installer.PreCommitConfigRel, drifted)
	}
}

func TestUninstallRepoLegacyCopilotInstructions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"copilot\"]\n")
	writeMigrateFile(t, filepath.Join(repo, ".github/instructions/stewardkit.instructions.md"),
		"---\napplyTo: \"**\"\n---\n"+markers.LegacyStartMarker+"\nlegacy block\n"+markers.LegacyEndMarker+"\n")

	actions, err := installer.UninstallRepo(ctx, repo, installer.UninstallRepoOptions{})
	if err != nil {
		t.Fatalf("UninstallRepo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".github/instructions/stewardkit.instructions.md")); !os.IsNotExist(err) {
		t.Errorf("expected legacy copilot instructions removed, err=%v actions=%+v", err, actions)
	}
}

func TestInstallGlobalRulesLegacyMarkerSwapAndUninstall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	rulesPath := filepath.Join(home, ".claude", "CLAUDE.md")
	writeMigrateFile(t, rulesPath, "# Personal Rules\n\n"+markers.LegacyStartMarker+"\nold global block\n"+markers.LegacyEndMarker+"\n")

	if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
		HomeDir:         home,
		Harnesses:       []string{"claude"},
		Mode:            "copy",
		WithGlobalRules: true,
	}); err != nil {
		t.Fatalf("InstallGlobal(update): %v", err)
	}
	got, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# Personal Rules") || strings.Contains(string(got), markers.LegacyStartMarker) || !strings.Contains(string(got), markers.StartMarker) {
		t.Errorf("global rules legacy markers not swapped cleanly:\n%s", got)
	}

	// Uninstall also strips a standalone legacy block.
	writeMigrateFile(t, rulesPath, "# Personal Rules\n\n"+markers.LegacyStartMarker+"\nold global block\n"+markers.LegacyEndMarker+"\n")
	if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
		HomeDir:         home,
		Harnesses:       []string{"claude"},
		WithGlobalRules: true,
		Uninstall:       true,
	}); err != nil {
		t.Fatalf("InstallGlobal(uninstall): %v", err)
	}
	after, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), markers.LegacyStartMarker) || !strings.Contains(string(after), "# Personal Rules") {
		t.Errorf("global rules uninstall failed to strip legacy block:\n%s", after)
	}
}

func TestDualMarkerUpsertAndUninstallAcrossAllInstallerSinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dualBlock := func(header string) string {
		return header + "\n\n" +
			markers.StartMarker + "\ncanonical old\n" + markers.EndMarker + "\n\n" +
			markers.LegacyStartMarker + "\nlegacy old\n" + markers.LegacyEndMarker + "\n"
	}
	malformedLegacyBlock := func(header string) string {
		return header + "\n\n" +
			markers.StartMarker + "\ncanonical valid\n" + markers.EndMarker + "\n\n" +
			markers.LegacyStartMarker + "\nunclosed legacy\n"
	}

	t.Run("global_rules_upsert_and_uninstall", func(t *testing.T) {
		home := t.TempDir()
		rulesPath := filepath.Join(home, ".claude", "CLAUDE.md")

		// Dual valid -> upsert strips legacy block and keeps single canonical block.
		writeMigrateFile(t, rulesPath, dualBlock("# Personal"))
		if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
			HomeDir:         home,
			Harnesses:       []string{"claude"},
			Mode:            "copy",
			WithGlobalRules: true,
		}); err != nil {
			t.Fatalf("InstallGlobal upsert dual: %v", err)
		}
		got, err := os.ReadFile(rulesPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), markers.LegacyStartMarker) || !strings.Contains(string(got), markers.StartMarker) || !strings.Contains(string(got), "# Personal") {
			t.Errorf("global upsert dual failed:\n%s", got)
		}

		// Dual valid -> uninstall strips both blocks.
		writeMigrateFile(t, rulesPath, dualBlock("# Personal"))
		if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
			HomeDir:         home,
			Harnesses:       []string{"claude"},
			WithGlobalRules: true,
			Uninstall:       true,
		}); err != nil {
			t.Fatalf("InstallGlobal uninstall dual: %v", err)
		}
		got, err = os.ReadFile(rulesPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), markers.StartMarker) || strings.Contains(string(got), markers.LegacyStartMarker) || !strings.Contains(string(got), "# Personal") {
			t.Errorf("global uninstall dual failed:\n%s", got)
		}

		// Valid canonical + malformed legacy -> upsert & uninstall fail closed.
		malformed := malformedLegacyBlock("# Personal")
		writeMigrateFile(t, rulesPath, malformed)
		if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
			HomeDir:         home,
			Harnesses:       []string{"claude"},
			Mode:            "copy",
			WithGlobalRules: true,
		}); err == nil {
			t.Fatal("expected MarkerError on malformed legacy in global upsert")
		}
		if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
			HomeDir:         home,
			Harnesses:       []string{"claude"},
			WithGlobalRules: true,
			Uninstall:       true,
		}); err == nil {
			t.Fatal("expected MarkerError on malformed legacy in global uninstall")
		}
		after, _ := os.ReadFile(rulesPath)
		if string(after) != malformed {
			t.Errorf("malformed global rules mutated on fail-closed error:\n%s", after)
		}
	})

	t.Run("sync_repo_check_dry_run_and_legacy_copilot_fallback", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\", \"copilot\"]\n")
		writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"), dualBlock("# Repo Rules"))
		writeMigrateFile(t, filepath.Join(repo, ".github/instructions/stewardkit.instructions.md"),
			dualBlock("---\napplyTo: \"**\"\n---"))

		rep, err := installer.SyncRepo(ctx, repo, installer.SyncOptions{Check: true})
		if err != nil {
			t.Fatalf("SyncRepo(Check) dual: %v", err)
		}
		if len(rep.Errors) != 0 {
			t.Fatalf("unexpected errors on valid dual markers: %v", rep.Errors)
		}

		// Malformed legacy alongside valid canonical fails closed (hard MarkerError
		// from MigrateLegacyRepo or report.Errors during SyncRepo renderInput prep).
		writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"), malformedLegacyBlock("# Repo Rules"))
		rep, err = installer.SyncRepo(ctx, repo, installer.SyncOptions{DryRun: true})
		if err == nil && (rep == nil || len(rep.Errors) == 0) {
			t.Fatal("expected fail-closed error for malformed legacy in AGENTS.md during DryRun")
		}
	})

	t.Run("uninstall_repo_managed_and_legacy_copilot_dual_markers", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\", \"copilot\"]\n")
		writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"), dualBlock("# Repo Rules"))
		writeMigrateFile(t, filepath.Join(repo, ".github/instructions/stewardkit.instructions.md"),
			dualBlock("---\napplyTo: \"**\"\n---"))

		if _, err := installer.UninstallRepo(ctx, repo, installer.UninstallRepoOptions{}); err != nil {
			t.Fatalf("UninstallRepo dual: %v", err)
		}
		agentsAfter, _ := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
		if strings.Contains(string(agentsAfter), markers.StartMarker) || strings.Contains(string(agentsAfter), markers.LegacyStartMarker) || !strings.Contains(string(agentsAfter), "# Repo Rules") {
			t.Errorf("UninstallRepo AGENTS.md dual failed:\n%s", agentsAfter)
		}
		if _, err := os.Stat(filepath.Join(repo, ".github/instructions/stewardkit.instructions.md")); !os.IsNotExist(err) {
			t.Errorf("expected legacy copilot instructions removed when only frontmatter remained, err=%v", err)
		}

		// Malformed legacy fails closed.
		writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"), malformedLegacyBlock("# Repo Rules"))
		if _, err := installer.UninstallRepo(ctx, repo, installer.UninstallRepoOptions{}); err == nil {
			t.Fatal("expected MarkerError on malformed legacy in UninstallRepo")
		}
	})

	t.Run("migrate_legacy_rule_markers_and_cursor_mdc_dual_markers", func(t *testing.T) {
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\", \"cursor\"]\n")
		writeMigrateFile(t, filepath.Join(repo, "GEMINI.md"), dualBlock("# Gemini Rules"))
		writeMigrateFile(t, filepath.Join(repo, ".cursor/rules/maldrek.mdc"), dualBlock("---\ndescription: rules\n---"))

		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
			t.Fatalf("MigrateLegacyRepo dual: %v", err)
		}
		for _, rel := range []string{"GEMINI.md", ".cursor/rules/maldrek.mdc"} {
			got, _ := os.ReadFile(filepath.Join(repo, rel))
			if strings.Contains(string(got), markers.LegacyStartMarker) || !strings.Contains(string(got), markers.StartMarker) {
				t.Errorf("%s dual markers not cleaned:\n%s", rel, got)
			}
		}

		// Malformed legacy fails closed.
		writeMigrateFile(t, filepath.Join(repo, "GEMINI.md"), malformedLegacyBlock("# Gemini Rules"))
		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err == nil {
			t.Fatal("expected MarkerError on malformed legacy in migrateLegacyRuleMarkers")
		}
	})

	t.Run("malformed_legacy_only_fails_closed_all_six_sites", func(t *testing.T) {
		malformedCases := []struct {
			name string
			body func(header string) string
		}{
			{
				name: "unclosed",
				body: func(header string) string {
					return header + "\n\n" + markers.LegacyStartMarker + "\nunclosed legacy\n"
				},
			},
			{
				name: "reversed",
				body: func(header string) string {
					return header + "\n\n" + markers.LegacyEndMarker + "\nbody\n" + markers.LegacyStartMarker + "\n"
				},
			},
			{
				name: "duplicate",
				body: func(header string) string {
					return header + "\n\n" +
						markers.LegacyStartMarker + "\none\n" + markers.LegacyEndMarker + "\n" +
						markers.LegacyStartMarker + "\ntwo\n" + markers.LegacyEndMarker + "\n"
				},
			},
		}

		for _, mc := range malformedCases {
			t.Run(mc.name, func(t *testing.T) {
				// 1. upsertGlobalRuleFile
				home := t.TempDir()
				rulesPath := filepath.Join(home, ".claude", "CLAUDE.md")
				rawGlobal := mc.body("# Personal")
				writeMigrateFile(t, rulesPath, rawGlobal)
				if _, err := installer.InstallGlobal(ctx, installer.InstallGlobalOptions{
					HomeDir:         home,
					Harnesses:       []string{"claude"},
					Mode:            "copy",
					WithGlobalRules: true,
				}); err == nil {
					t.Errorf("upsertGlobalRuleFile: expected MarkerError on %s legacy-only", mc.name)
				}
				if got, _ := os.ReadFile(rulesPath); string(got) != rawGlobal {
					t.Errorf("upsertGlobalRuleFile: file mutated on %s legacy-only error", mc.name)
				}

				// 2. migrateLegacyArtifacts (renamed markdown artifact)
				repoRename := t.TempDir()
				writeMigrateFile(t, filepath.Join(repoRename, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"copilot\"]\n")
				rawRename := mc.body("---\napplyTo: \"**\"\n---")
				renamePath := filepath.Join(repoRename, ".github/instructions/stewardkit.instructions.md")
				writeMigrateFile(t, renamePath, rawRename)
				if _, _, err := installer.MigrateLegacyRepo(ctx, repoRename, false, false); err == nil {
					t.Errorf("migrateLegacyArtifacts(renamed): expected MarkerError on %s legacy-only", mc.name)
				}
				if got, _ := os.ReadFile(renamePath); string(got) != rawRename {
					t.Errorf("migrateLegacyArtifacts(renamed): file mutated on %s legacy-only error", mc.name)
				}

				// 3. migrateLegacyArtifacts (.cursor/rules/maldrek.mdc)
				repoCursor := t.TempDir()
				writeMigrateFile(t, filepath.Join(repoCursor, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"cursor\"]\n")
				rawCursor := mc.body("---\ndescription: rules\n---")
				cursorPath := filepath.Join(repoCursor, ".cursor/rules/maldrek.mdc")
				writeMigrateFile(t, cursorPath, rawCursor)
				if _, _, err := installer.MigrateLegacyRepo(ctx, repoCursor, false, false); err == nil {
					t.Errorf("migrateLegacyArtifacts(.cursor/rules/maldrek.mdc): expected MarkerError on %s legacy-only", mc.name)
				}
				if got, _ := os.ReadFile(cursorPath); string(got) != rawCursor {
					t.Errorf("migrateLegacyArtifacts(.cursor/rules/maldrek.mdc): file mutated on %s legacy-only error", mc.name)
				}

				// 4. migrateLegacyRuleMarkers
				repoRule := t.TempDir()
				writeMigrateFile(t, filepath.Join(repoRule, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
				rawRule := mc.body("# Gemini Rules")
				rulePath := filepath.Join(repoRule, "GEMINI.md")
				writeMigrateFile(t, rulePath, rawRule)
				if _, _, err := installer.MigrateLegacyRepo(ctx, repoRule, false, false); err == nil {
					t.Errorf("migrateLegacyRuleMarkers: expected MarkerError on %s legacy-only", mc.name)
				}
				if got, _ := os.ReadFile(rulePath); string(got) != rawRule {
					t.Errorf("migrateLegacyRuleMarkers: file mutated on %s legacy-only error", mc.name)
				}

				// 5. SyncRepo --check / --dry-run (pre.existed)
				repoSync := t.TempDir()
				writeMigrateFile(t, filepath.Join(repoSync, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"codex\"]\n")
				writeMigrateFile(t, filepath.Join(repoSync, "AGENTS.md"), mc.body("# Repo Rules"))
				for _, opts := range []installer.SyncOptions{{Check: true}, {DryRun: true}} {
					rep, err := installer.SyncRepo(ctx, repoSync, opts)
					if err == nil && (rep == nil || len(rep.Errors) == 0) {
						t.Errorf("SyncRepo(%+v, pre.existed): expected fail-closed error on %s legacy-only", opts, mc.name)
					}
				}

				// 6. SyncRepo --check / --dry-run (legacyCopilotRel fallback)
				repoCopilot := t.TempDir()
				writeMigrateFile(t, filepath.Join(repoCopilot, config.ConfigFilename), "[maldrek]\nprofile = \"standard\"\nharnesses = [\"copilot\"]\n")
				writeMigrateFile(t, filepath.Join(repoCopilot, ".github/instructions/stewardkit.instructions.md"), mc.body("---\napplyTo: \"**\"\n---"))
				for _, opts := range []installer.SyncOptions{{Check: true}, {DryRun: true}} {
					rep, err := installer.SyncRepo(ctx, repoCopilot, opts)
					if err == nil && (rep == nil || len(rep.Errors) == 0) {
						t.Errorf("SyncRepo(%+v, legacyCopilotRel): expected fail-closed error on %s legacy-only", opts, mc.name)
					}
				}
			})
		}
	})
}

func TestMigrateLegacyGitignoreModesAndParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("in_place_replace_prefixes_dedup_crlf_and_comment", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n")
		// Leading slash, ./ prefix, bare duplicate, CRLF, and # StewardKit comment.
		initial := "node_modules/\r\n# StewardKit local overrides\r\n/.stewardkit.local.toml\r\n./.stewardkit.local.toml\r\n.stewardkit.local.toml\r\n"
		writeMigrateFile(t, filepath.Join(repo, ".gitignore"), initial)

		if !installer.HasLegacyGitignoreEntries(repo) {
			t.Fatal("expected HasLegacyGitignoreEntries=true before migration")
		}

		// --check parity: mutates nothing
		checkActions, _, err := installer.MigrateLegacyRepo(ctx, repo, true, false)
		if err != nil {
			t.Fatalf("MigrateLegacyRepo(check): %v", err)
		}
		foundCheck := false
		for _, a := range checkActions {
			if a.Source == ".gitignore" && a.Action == "drift" {
				foundCheck = true
			}
		}
		if !foundCheck {
			t.Fatalf("expected .gitignore drift action in check mode, got %+v", checkActions)
		}
		if got, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(got) != initial {
			t.Fatalf("check mode mutated .gitignore: %q", string(got))
		}

		// --dry-run parity: mutates nothing
		dryActions, _, err := installer.MigrateLegacyRepo(ctx, repo, false, true)
		if err != nil {
			t.Fatalf("MigrateLegacyRepo(dryRun): %v", err)
		}
		foundDry := false
		for _, a := range dryActions {
			if a.Source == ".gitignore" && a.Action == "would_migrate" {
				foundDry = true
			}
		}
		if !foundDry {
			t.Fatalf("expected .gitignore would_migrate action in dryRun mode, got %+v", dryActions)
		}
		if got, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(got) != initial {
			t.Fatalf("dryRun mode mutated .gitignore: %q", string(got))
		}

		// Real migration
		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
			t.Fatalf("MigrateLegacyRepo: %v", err)
		}
		gotBytes, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		want := "node_modules/\r\n# Maldrek local overrides\r\n/.maldrek.local.toml\r\n"
		if string(gotBytes) != want {
			t.Fatalf("migrated .gitignore =\n%q\nwant:\n%q", string(gotBytes), want)
		}
		if installer.HasLegacyGitignoreEntries(repo) {
			t.Fatal("expected HasLegacyGitignoreEntries=false after migration")
		}
	})

	t.Run("dedup_remove_and_orphaned_comment_cleanup_when_maldrek_local_present", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n")
		initial := "# Maldrek\n.maldrek.local.toml\n\n# stewardkit local\n.stewardkit.local.toml\n"
		writeMigrateFile(t, filepath.Join(repo, ".gitignore"), initial)

		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
			t.Fatalf("MigrateLegacyRepo: %v", err)
		}
		gotBytes, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		if strings.Contains(got, ".stewardkit.local.toml") {
			t.Errorf("expected legacy entry removed, got %q", got)
		}
		if strings.Contains(strings.ToLower(got), "stewardkit") {
			t.Errorf("expected orphaned legacy comment removed, got %q", got)
		}
		if !strings.Contains(got, ".maldrek.local.toml") {
			t.Errorf("expected .maldrek.local.toml retained, got %q", got)
		}
	})

	t.Run("coexistence_preserved_when_both_local_toml_files_exist_on_disk", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n")
		writeMigrateFile(t, filepath.Join(repo, config.LegacyLocalConfigFilename), "[stewardkit.workflow]\n")
		writeMigrateFile(t, filepath.Join(repo, config.LocalConfigFilename), "[maldrek.workflow]\n")
		writeMigrateFile(t, filepath.Join(repo, ".gitignore"), ".stewardkit.local.toml\n")

		if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
			t.Fatalf("MigrateLegacyRepo: %v", err)
		}
		gotBytes, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(gotBytes)
		if !strings.Contains(got, ".stewardkit.local.toml") {
			t.Errorf("expected .stewardkit.local.toml preserved during coexistence, got %q", got)
		}
		if !strings.Contains(got, ".maldrek.local.toml") {
			t.Errorf("expected .maldrek.local.toml appended during coexistence, got %q", got)
		}
	})
}

func TestMigrateLegacyGitattributesComments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	writeMigrateFile(t, filepath.Join(repo, config.ConfigFilename), "[maldrek]\nschema_version = 1\nprofile = \"standard\"\n")
	initial := "# StewardKit union merge\r\ndocs/nits/*.md merge=union\r\n# stewardkit binary rules\r\n*.bin binary\r\n"
	writeMigrateFile(t, filepath.Join(repo, ".gitattributes"), initial)

	if !installer.HasLegacyGitattributesComments(repo) {
		t.Fatal("expected HasLegacyGitattributesComments=true before migration")
	}

	// check & dryRun mutate nothing
	if _, _, err := installer.MigrateLegacyRepo(ctx, repo, true, false); err != nil {
		t.Fatalf("check: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, ".gitattributes")); string(got) != initial {
		t.Fatalf("check mode mutated .gitattributes: %q", string(got))
	}

	if _, _, err := installer.MigrateLegacyRepo(ctx, repo, false, false); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(repo, ".gitattributes"))
	if err != nil {
		t.Fatal(err)
	}
	want := "# Maldrek union merge\r\ndocs/nits/*.md merge=union\r\n# maldrek binary rules\r\n*.bin binary\r\n"
	if string(gotBytes) != want {
		t.Fatalf("migrated .gitattributes =\n%q\nwant:\n%q", string(gotBytes), want)
	}
	if installer.HasLegacyGitattributesComments(repo) {
		t.Fatal("expected HasLegacyGitattributesComments=false after migration")
	}
}

func TestFindLegacyDocReferencesAndKitSourceRepo(t *testing.T) {
	t.Parallel()

	t.Run("project_mode_hits_strips_managed_blocks_skips_archive_and_changelog", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mode = config.ModeProject
		cfg.Docs.Intent = "docs/intent.md"
		cfg.Docs.HowItWorks = "docs/how-it-works.md"
		cfg.Docs.Tests = "docs/tests.md"
		cfg.Docs.Findings = "docs/findings"
		cfg.Docs.NitsDir = "docs/nits"

		writeMigrateFile(t, filepath.Join(repo, "docs/intent.md"), "# Intent\nUses stewardkit legacy flow.\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/nits/refactor.md"), "# Nits\nClean up .stewardkit and steward-sweep.\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/findings/active.md"), "# Findings\nSeen steward-init issue.\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/findings/archive/old.md"), "# Archived\nstewardkit old history.\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/nits/archive/old.md"), "# Archived\nstewardkit old nit.\n")
		writeMigrateFile(t, filepath.Join(repo, "CHANGELOG.md"), "# Changelog\nMigrated from stewardkit.\n")
		writeMigrateFile(t, filepath.Join(repo, "README.md"), "# App\nRuns steward-orchestrate.\n")
		// Managed block contains stewardkit (must be stripped), unmanaged prose has 0 refs -> no hit.
		writeMigrateFile(t, filepath.Join(repo, "GEMINI.md"),
			"# Clean Rules\n"+markers.StartMarker+"\nstewardkit inside managed block\n"+markers.EndMarker+"\n")
		// Managed block clean, unmanaged prose has 1 ref -> 1 hit.
		writeMigrateFile(t, filepath.Join(repo, "AGENTS.md"),
			"# Unmanaged\nLegacy stewardkit note.\n"+markers.StartMarker+"\nstewardkit inside managed\n"+markers.EndMarker+"\n")

		hits := installer.FindLegacyDocReferences(repo, cfg)
		joined := strings.Join(hits, "\n")
		for _, want := range []string{
			"AGENTS.md (1 legacy stewardkit ref(s))",
			"README.md (1 legacy stewardkit ref(s))",
			"docs/findings/active.md (1 legacy stewardkit ref(s))",
			"docs/intent.md (1 legacy stewardkit ref(s))",
			"docs/nits/refactor.md (2 legacy stewardkit ref(s))",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected legacy doc hit %q in:\n%s", want, joined)
			}
		}
		for _, forbid := range []string{"CHANGELOG.md", "archive/", "GEMINI.md"} {
			if strings.Contains(joined, forbid) {
				t.Errorf("unexpected skipped file %q in:\n%s", forbid, joined)
			}
		}
	})

	t.Run("kit_source_repo_and_non_project_modes_skip", func(t *testing.T) {
		t.Parallel()
		kitRepo := t.TempDir()
		writeMigrateFile(t, filepath.Join(kitRepo, "plugin.json"), `{"name":"maldrek"}`)
		writeMigrateFile(t, filepath.Join(kitRepo, ".claude-plugin/plugin.json"), `{"name":"maldrek"}`)
		writeMigrateFile(t, filepath.Join(kitRepo, "rules/AGENTS.md"), "# Rules\n")
		writeMigrateFile(t, filepath.Join(kitRepo, "embed.go"), "package maldrek\n")
		writeMigrateFile(t, filepath.Join(kitRepo, "skills/maldrek-init/SKILL.md"), "---\nname: maldrek-init\n---\n")
		writeMigrateFile(t, filepath.Join(kitRepo, "docs/intent.md"), "stewardkit migration history\n")

		if !installer.IsMaldrekKitSourceRepo(kitRepo) {
			t.Fatal("expected IsMaldrekKitSourceRepo=true for kit source repo")
		}
		cfg, _ := config.DefaultConfigForProfile("standard")
		cfg.Mode = config.ModeProject
		cfg.Docs.Intent = "docs/intent.md"
		if hits := installer.FindLegacyDocReferences(kitRepo, cfg); len(hits) != 0 {
			t.Errorf("expected kit source repo to skip self-doc scan, got %+v", hits)
		}

		// Global Mode skips cleanly
		normalRepo := t.TempDir()
		writeMigrateFile(t, filepath.Join(normalRepo, "docs/intent.md"), "stewardkit ref\n")
		globalCfg, _ := config.DefaultConfigForProfile("standard")
		globalCfg.Mode = config.ModeGlobal
		globalCfg.Docs.Intent = "docs/intent.md"
		if hits := installer.FindLegacyDocReferences(normalRepo, globalCfg); len(hits) != 0 {
			t.Errorf("expected Global Mode to skip legacy doc scan, got %+v", hits)
		}
	})

	t.Run("skips_default_skip_dirs_and_enforces_depth_dir_and_file_caps", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mode = config.ModeProject
		cfg.Docs.NitsDir = "docs/nits"

		writeMigrateFile(t, filepath.Join(repo, "docs/nits/keep.md"), "stewardkit ref\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/nits/node_modules/pkg/readme.md"), "stewardkit ref\n")
		writeMigrateFile(t, filepath.Join(repo, "docs/nits/_build/out.md"), "stewardkit ref\n")

		// Depth 16 (exactly at maxLegacyDocScanDepth) is scanned; depth 17 is skipped.
		atCapParts := []string{repo, "docs", "nits"}
		for i := 1; i <= 16; i++ {
			atCapParts = append(atCapParts, fmt.Sprintf("d%02d", i))
		}
		writeMigrateFile(t, filepath.Join(append(atCapParts, "at_cap.md")...), "stewardkit ref\n")
		writeMigrateFile(t, filepath.Join(append(atCapParts, "d17", "over_cap.md")...), "stewardkit ref\n")

		hits := installer.FindLegacyDocReferences(repo, cfg)
		joined := strings.Join(hits, "\n")
		if !strings.Contains(joined, "docs/nits/keep.md (1 legacy stewardkit ref(s))") {
			t.Errorf("missing expected hit for keep.md in:\n%s", joined)
		}
		if !strings.Contains(joined, "at_cap.md (1 legacy stewardkit ref(s))") {
			t.Errorf("missing expected hit at depth 16 in:\n%s", joined)
		}
		for _, forbid := range []string{"node_modules/", "_build/", "over_cap.md"} {
			if strings.Contains(joined, forbid) {
				t.Errorf("unexpected skipped/over-depth hit %q in:\n%s", forbid, joined)
			}
		}

		// File cap: > 1000 files under docs/nits/ caps scanned hits at 1000.
		fileCapRepo := t.TempDir()
		for i := 0; i < 1010; i++ {
			writeMigrateFile(t, filepath.Join(fileCapRepo, "docs/nits", fmt.Sprintf("f%04d.md", i)), "stewardkit ref\n")
		}
		fileCapHits := installer.FindLegacyDocReferences(fileCapRepo, cfg)
		if len(fileCapHits) != 1000 {
			t.Errorf("file cap hits = %d, want 1000", len(fileCapHits))
		}

		// Dir cap: root docs/nits (1) + 520 subdirs caps visited dirs at 512 (511 subdir hits).
		dirCapRepo := t.TempDir()
		for i := 0; i < 520; i++ {
			writeMigrateFile(t, filepath.Join(dirCapRepo, "docs/nits", fmt.Sprintf("dir%04d", i), "note.md"), "stewardkit ref\n")
		}
		dirCapHits := installer.FindLegacyDocReferences(dirCapRepo, cfg)
		if len(dirCapHits) != 511 {
			t.Errorf("dir cap hits = %d, want 511", len(dirCapHits))
		}
	})

	t.Run("dedupes_legacy_copilot_frontmatter_but_flags_unmanaged_prose", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		cfg, err := config.DefaultConfigForProfile("standard")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mode = config.ModeProject
		cfg.Harnesses = []string{"copilot"}

		copilotRel := ".github/instructions/maldrek.instructions.md"
		managedOnly := "---\napplyTo: \"**\"\ndescription: \"" + templates.LegacyCopilotDescription + "\"\n---\n" +
			markers.StartMarker + "\nmanaged stewardkit mention\n" + markers.EndMarker + "\n"
		writeMigrateFile(t, filepath.Join(repo, copilotRel), managedOnly)
		if hits := installer.FindLegacyDocReferences(repo, cfg); len(hits) != 0 {
			t.Errorf("expected LegacyCopilotDescription + managed block only to produce 0 hits, got %+v", hits)
		}

		withUnmanaged := managedOnly + "\nCustom unmanaged stewardkit prose.\n"
		writeMigrateFile(t, filepath.Join(repo, copilotRel), withUnmanaged)
		hits := installer.FindLegacyDocReferences(repo, cfg)
		if len(hits) != 1 || hits[0] != copilotRel+" (1 legacy stewardkit ref(s))" {
			t.Errorf("expected exactly 1 unmanaged hit without double-counting frontmatter, got %+v", hits)
		}
	})
}
