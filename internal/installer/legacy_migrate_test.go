package installer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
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
