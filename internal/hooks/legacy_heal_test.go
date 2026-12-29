package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/testutil"
)

func TestIsLegacyInvocation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		argv0 string
		want  bool
	}{
		{"stewardkit", true},
		{"STEWARDKIT", true},
		{"/usr/local/bin/stewardkit", true},
		{`C:\Program Files\stewardkit\stewardkit.exe`, true},
		{"stewardkit.EXE", true},
		{"maldrek", false},
		{"/usr/local/bin/maldrek", false},
		{"", false},
		{"other-tool", false},
	}
	for _, tc := range cases {
		if got := IsLegacyInvocation(tc.argv0); got != tc.want {
			t.Errorf("IsLegacyInvocation(%q) = %v, want %v", tc.argv0, got, tc.want)
		}
	}
}

func TestHasLegacyUserArtifacts(t *testing.T) {
	t.Parallel()
	t.Run("clean home", func(t *testing.T) {
		home := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		if HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected false on clean home")
		}
	})

	t.Run("legacy user config", func(t *testing.T) {
		home := t.TempDir()
		cfgPath := filepath.Join(home, ".config", "stewardkit", "config.toml")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, []byte("[stewardkit]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		if !HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected true when legacy user config exists")
		}
	})

	t.Run("legacy antigravity plugin dir", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, ".gemini", "config", "plugins", "stewardkit")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		// Without plugin.json matching stewardkit -> false.
		if HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected false when plugin dir has no stewardkit plugin.json")
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"stewardkit"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected true when legacy plugin dir has stewardkit plugin.json")
		}
	})

	t.Run("already healed home with cline maldrek managed hook returns false", func(t *testing.T) {
		home := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		// Existing maldrek config & state alongside leftover legacy ones -> false.
		for _, rel := range []string{
			".config/stewardkit/config.toml",
			".config/maldrek/config.toml",
			".local/state/stewardkit/old.json",
			".local/state/maldrek/new.json",
		} {
			p := filepath.Join(home, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// Healed Cline script with # maldrek:managed-hook.
		clinePre := filepath.Join(home, "Documents", "Cline", "Hooks", "PreToolUse")
		if err := os.MkdirAll(filepath.Dir(clinePre), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(clinePre, []byte("#!/usr/bin/env bash\n# maldrek:managed-hook\nexec maldrek hooks guard --event PreToolUse --format cline\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		// Preserved .kiro/steering/stewardkit.md without legacy markers.
		kiroRule := filepath.Join(home, ".kiro", "steering", "stewardkit.md")
		if err := os.MkdirAll(filepath.Dir(kiroRule), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kiroRule, []byte("# Custom User Rules\nKeep me\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected false on already-healed home")
		}
	})

	t.Run("legacy steward skill dir detected", func(t *testing.T) {
		home := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		skillDir := filepath.Join(home, ".claude", "skills", "steward-sweep")
		if err := os.MkdirAll(skillDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected true when legacy steward-sweep skill dir exists")
		}
	})

	t.Run("hermes home override detected and sentinel invalidated on edit", func(t *testing.T) {
		home := t.TempDir()
		hermesHome := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
			"HERMES_HOME":     hermesHome,
		}
		opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
		cfgPath := filepath.Join(hermesHome, "config.yaml")
		if err := os.WriteFile(cfgPath, []byte("hooks:\n  pre_tool_call:\n    - command: stewardkit hooks guard --event PreToolUse --format hermes\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(opts) {
			t.Fatal("expected true for legacy hook in $HERMES_HOME/config.yaml")
		}
		rep, err := HealLegacyUserInstallation(context.Background(), opts)
		if err != nil || !rep.Triggered || len(rep.Warnings) != 0 {
			t.Fatalf("HealLegacyUserInstallation = (%+v, %v), want triggered with 0 warnings", rep, err)
		}
		raw, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), "maldrek hooks guard") || strings.Contains(string(raw), "stewardkit hooks ") {
			t.Fatalf("unexpected healed $HERMES_HOME/config.yaml: %s", string(raw))
		}
		// Sentinel should exist and make subsequent check return false.
		sentinelPath := filepath.Join(home, ".local", "state", "maldrek", legacyHealedSentinelRel)
		if _, err := os.Stat(sentinelPath); err != nil {
			t.Fatalf("expected sentinel at %s: %v", sentinelPath, err)
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected false after heal + sentinel recorded")
		}
		// Editing the file re-adding legacy hook invalidates sentinel.
		if err := os.WriteFile(cfgPath, []byte("hooks:\n  pre_tool_call:\n    - command: stewardkit hooks guard --event PreToolUse --format hermes\n  extra: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(opts) {
			t.Fatal("expected true after file modified to re-add legacy hook")
		}
	})

	t.Run("legacy claude hook", func(t *testing.T) {
		home := t.TempDir()
		p := filepath.Join(home, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"hooks":{"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"stewardkit hooks guard --event PreToolUse --format claude"}]}]}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		if !HasLegacyUserArtifacts(LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}) {
			t.Fatal("expected true when legacy claude hook exists")
		}
	})

	t.Run("unmanaged custom cline hook mentioning legacy prefix without sentinel returns false", func(t *testing.T) {
		home := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
		hooksDir := filepath.Join(home, "Documents", "Cline", "Hooks")
		if err := os.MkdirAll(hooksDir, 0o700); err != nil {
			t.Fatal(err)
		}

		// Case A: unmanaged PreToolUse referencing legacy prefix without sentinel.
		prePath := filepath.Join(hooksDir, "PreToolUse")
		preContent := "#!/usr/bin/env bash\n# custom hook referencing stewardkit hooks guard\necho ok\n"
		if err := os.WriteFile(prePath, []byte(preContent), 0o755); err != nil {
			t.Fatal(err)
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected false for unmanaged custom Cline PreToolUse script without sentinel")
		}

		// Case B: unmanaged PostToolUse referencing legacy prefix without sentinel; heal leaves both untouched.
		postPath := filepath.Join(hooksDir, "PostToolUse")
		postContent := "#!/usr/bin/env bash\n# note: stewardkit hooks post-edit\nexit 0\n"
		if err := os.WriteFile(postPath, []byte(postContent), 0o755); err != nil {
			t.Fatal(err)
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected false for unmanaged custom Cline PreToolUse/PostToolUse scripts without sentinel")
		}
		rep, err := HealLegacyUserInstallation(context.Background(), opts)
		if err != nil {
			t.Fatalf("HealLegacyUserInstallation unexpected error: %v", err)
		}
		if rep.Triggered || len(rep.Actions) != 0 || len(rep.Warnings) != 0 {
			t.Fatalf("HealLegacyUserInstallation = %+v, want Triggered=false, 0 actions, 0 warnings", rep)
		}
		if gotPre, _ := os.ReadFile(prePath); string(gotPre) != preContent {
			t.Fatalf("unmanaged PreToolUse modified: got %q, want %q", string(gotPre), preContent)
		}
		if gotPost, _ := os.ReadFile(postPath); string(gotPost) != postContent {
			t.Fatalf("unmanaged PostToolUse modified: got %q, want %q", string(gotPost), postContent)
		}

		// Case C: managed legacy Cline script positive check.
		managedPre := "#!/usr/bin/env bash\n# stewardkit:managed-hook\nexec stewardkit hooks guard --event PreToolUse --format cline\n"
		if err := os.WriteFile(prePath, []byte(managedPre), 0o755); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(opts) {
			t.Fatal("expected true for managed legacy Cline PreToolUse script with sentinel")
		}
	})
}

func TestHealLegacyUserInstallation_DryRunAndFullHeal(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
	}
	opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}

	write := func(rel, content string, perm os.FileMode) string {
		full := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), perm); err != nil {
			t.Fatal(err)
		}
		return full
	}

	// 1. Legacy user config & state dir.
	legacyCfg := write(".config/stewardkit/config.toml", "[stewardkit]\nprofile = \"standard\"\n", 0o600)
	write(".local/state/stewardkit/marker.txt", "ok", 0o600)

	// 2. Antigravity user hook with custom group preserved.
	agPath := write(".gemini/config/hooks.json", `{
  "custom-user-hook": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo hi"}]}]},
  "stewardkit-guard": {"SessionStart": [{"type": "command", "command": "stewardkit hooks compact-reminder --event SessionStart --format antigravity --harness antigravity"}]}
}`, 0o600)

	// 3. Claude grouped JSON with custom hook preserved.
	claudePath := write(".claude/settings.json", `{
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo custom"}]},
      {"matcher": ".*", "hooks": [{"type": "command", "command": "stewardkit hooks guard --event PreToolUse --format claude"}]}
    ]
  }
}`, 0o600)

	// 4. Cursor flat JSON with custom hook preserved.
	cursorPath := write(".cursor/hooks.json", `{
  "hooks": {
    "beforeShellExecution": [
      {"command": "echo custom"},
      {"command": "stewardkit hooks guard --event PreToolUse --format cursor"}
    ]
  }
}`, 0o600)

	// 5. Kiro legacy hook file.
	kiroLegacy := write(".kiro/hooks/stewardkit.json", `{
  "hooks": {
    "PreToolUse": [{"matcher": ".*", "hooks": [{"type": "command", "command": "stewardkit hooks guard --event PreToolUse --format kiro"}]}]
  }
}`, 0o600)

	// 6. Hermes YAML with custom hook preserved.
	hermesPath := write(".hermes/config.yaml", `hooks:
  pre_tool_call:
    - command: echo custom
    - command: stewardkit hooks guard --event PreToolUse --format hermes
`, 0o600)

	// 7. Cline scripts (managed + custom unmanaged).
	clinePre := write("Documents/Cline/Hooks/PreToolUse", "#!/usr/bin/env bash\n# stewardkit:managed-hook\nexec stewardkit hooks guard --event PreToolUse --format cline\n", 0o755)
	clinePost := write("Documents/Cline/Hooks/PostToolUse", "#!/usr/bin/env bash\necho custom-cline-hook\n", 0o755)

	// 8. Antigravity plugin dir with matching plugin.json.
	write(".gemini/config/plugins/stewardkit/plugin.json", `{"name":"stewardkit","version":"2.0.0"}`, 0o600)

	// 9. Exact 5 legacy bundled skills + 1 custom user skill under ~/.claude/skills.
	for _, s := range legacyBundledSkillNames {
		write(".claude/skills/"+s+"/SKILL.md", "legacy", 0o600)
	}
	userSkill := write(".claude/skills/my-custom-skill/SKILL.md", "keep me", 0o600)

	// 10. Legacy global rules: one pure marker block (removed), one with user content (preserved).
	rooRule := write(".roo/rules/stewardkit.md", "<!-- stewardkit:start -->\nold\n<!-- stewardkit:end -->\n", 0o600)
	kiroRule := write(".kiro/steering/stewardkit.md", "# My Custom Rules\n<!-- stewardkit:start -->\nold\n<!-- stewardkit:end -->\nFooter\n", 0o600)

	// DryRun first: must report actions without modifying disk.
	dryOpts := opts
	dryOpts.DryRun = true
	dryReport, err := HealLegacyUserInstallation(context.Background(), dryOpts)
	if err != nil {
		t.Fatalf("DryRun error: %v", err)
	}
	if !dryReport.Triggered || len(dryReport.Actions) == 0 {
		t.Fatalf("expected DryRun to trigger actions, got %+v", dryReport)
	}
	if _, err := os.Stat(legacyCfg); err != nil {
		t.Fatalf("DryRun should preserve legacy config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "maldrek", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("DryRun should not create maldrek config")
	}
	if _, err := os.Stat(rooRule); err != nil {
		t.Fatalf("DryRun should not remove roo rule")
	}

	// Real heal.
	report, err := HealLegacyUserInstallation(context.Background(), opts)
	if err != nil {
		t.Fatalf("HealLegacyUserInstallation error: %v", err)
	}
	if !report.Triggered {
		t.Fatal("expected Triggered=true")
	}
	if report.Actions == nil || report.Warnings == nil {
		t.Fatal("expected non-nil Actions and Warnings slices")
	}

	// Verify user config migrated and header rewritten.
	newCfgBytes, err := os.ReadFile(filepath.Join(home, ".config", "maldrek", "config.toml"))
	if err != nil {
		t.Fatalf("expected migrated user config: %v", err)
	}
	if !strings.Contains(string(newCfgBytes), "[maldrek]") {
		t.Errorf("expected [maldrek] header in migrated user config, got %q", string(newCfgBytes))
	}

	// Verify state dir migrated.
	if _, err := os.Stat(filepath.Join(home, ".local", "state", "maldrek", "marker.txt")); err != nil {
		t.Fatalf("expected migrated state marker: %v", err)
	}

	// Verify Antigravity hook key renamed and custom hook preserved.
	agBytes, _ := os.ReadFile(agPath)
	var agDoc map[string]any
	if err := json.Unmarshal(agBytes, &agDoc); err != nil {
		t.Fatalf("invalid rewritten ag json: %v", err)
	}
	if _, ok := agDoc["stewardkit-guard"]; ok {
		t.Error("expected legacy stewardkit-guard key removed")
	}
	if _, ok := agDoc["maldrek-guard"]; !ok {
		t.Error("expected maldrek-guard key created")
	}
	if _, ok := agDoc["custom-user-hook"]; !ok {
		t.Error("expected custom-user-hook preserved")
	}
	if strings.Contains(string(agBytes), "stewardkit hooks ") {
		t.Errorf("expected legacy command rewritten in ag hooks: %s", string(agBytes))
	}

	// Verify Claude hook rewritten & custom preserved.
	claudeBytes, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(claudeBytes), "echo custom") {
		t.Error("expected Claude custom hook preserved")
	}
	if !strings.Contains(string(claudeBytes), "maldrek hooks guard") || strings.Contains(string(claudeBytes), "stewardkit hooks ") {
		t.Errorf("unexpected Claude hooks content: %s", string(claudeBytes))
	}

	// Verify Cursor flat hook rewritten & custom preserved.
	cursorBytes, _ := os.ReadFile(cursorPath)
	if !strings.Contains(string(cursorBytes), "echo custom") {
		t.Error("expected Cursor custom hook preserved")
	}
	if !strings.Contains(string(cursorBytes), "maldrek hooks guard") || strings.Contains(string(cursorBytes), "stewardkit hooks ") {
		t.Errorf("unexpected Cursor hooks content: %s", string(cursorBytes))
	}

	// Verify Kiro file migrated.
	if _, err := os.Stat(kiroLegacy); !os.IsNotExist(err) {
		t.Error("expected legacy Kiro hooks file removed")
	}
	kiroNewBytes, err := os.ReadFile(filepath.Join(home, ".kiro", "hooks", "maldrek.json"))
	if err != nil {
		t.Fatalf("expected migrated Kiro hooks file: %v", err)
	}
	if !strings.Contains(string(kiroNewBytes), "maldrek hooks guard") {
		t.Errorf("unexpected Kiro hooks content: %s", string(kiroNewBytes))
	}

	// Verify Hermes YAML rewritten & custom preserved.
	hermesBytes, _ := os.ReadFile(hermesPath)
	if !strings.Contains(string(hermesBytes), "echo custom") {
		t.Error("expected Hermes custom hook preserved")
	}
	if !strings.Contains(string(hermesBytes), "maldrek hooks guard") || strings.Contains(string(hermesBytes), "stewardkit hooks ") {
		t.Errorf("unexpected Hermes hooks content: %s", string(hermesBytes))
	}

	// Verify Cline scripts.
	clinePreBytes, _ := os.ReadFile(clinePre)
	if !strings.Contains(string(clinePreBytes), "# maldrek:managed-hook") || !strings.Contains(string(clinePreBytes), "exec maldrek hooks guard") {
		t.Errorf("unexpected Cline PreToolUse script: %s", string(clinePreBytes))
	}
	clinePostBytes, _ := os.ReadFile(clinePost)
	if !strings.Contains(string(clinePostBytes), "echo custom-cline-hook") {
		t.Errorf("expected custom Cline PostToolUse preserved, got %s", string(clinePostBytes))
	}

	// Verify Antigravity plugin dir migrated.
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "plugins", "maldrek", "plugin.json")); err != nil {
		t.Fatalf("expected migrated Antigravity plugin dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "plugins", "stewardkit")); !os.IsNotExist(err) {
		t.Error("expected legacy Antigravity plugin dir gone")
	}

	// Verify legacy bundled skills removed & custom user skill preserved.
	for _, s := range legacyBundledSkillNames {
		p := filepath.Join(home, ".claude", "skills", s)
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected legacy skill %s removed", s)
		}
	}
	if _, err := os.Stat(userSkill); err != nil {
		t.Fatalf("expected custom user skill preserved: %v", err)
	}

	// Verify legacy global rules.
	if _, err := os.Stat(rooRule); !os.IsNotExist(err) {
		t.Error("expected marker-only roo rule file removed")
	}
	kiroRuleBytes, err := os.ReadFile(kiroRule)
	if err != nil {
		t.Fatalf("expected kiro rule file with user content preserved: %v", err)
	}
	if strings.Contains(string(kiroRuleBytes), "stewardkit:start") || !strings.Contains(string(kiroRuleBytes), "# My Custom Rules") || !strings.Contains(string(kiroRuleBytes), "Footer") {
		t.Errorf("unexpected cleaned kiro rule content: %q", string(kiroRuleBytes))
	}
}

func TestHealLegacyAntigravityPluginDir_DuplicateRemovalRequiresMatchingName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	pluginsRoot := filepath.Join(home, ".gemini", "config", "plugins")
	legacyDir := filepath.Join(pluginsRoot, config.LegacyDirName)
	targetDir := filepath.Join(pluginsRoot, "maldrek")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "plugin.json"), []byte(`{"name":"maldrek"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Wrong name -> must NOT remove legacyDir.
	if err := os.WriteFile(filepath.Join(legacyDir, "plugin.json"), []byte(`{"name":"custom-user-plugin"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyAntigravityPluginDir(home, false, report)
	if _, err := os.Stat(legacyDir); err != nil {
		t.Fatal("expected legacyDir preserved when plugin.json name != stewardkit")
	}

	// Matching name -> removes legacyDir.
	if err := os.WriteFile(filepath.Join(legacyDir, "plugin.json"), []byte(`{"name":"stewardkit"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	healLegacyAntigravityPluginDir(home, false, report)
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatal("expected legacyDir removed when target exists and plugin.json name == stewardkit")
	}
}

func TestHealLegacyGitHooks_RepoOnly(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")
	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	preCommit := filepath.Join(hooksDir, "pre-commit")
	prePush := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(preCommit, []byte("#!/bin/sh\n# stewardkit-managed-hook: v1 (pre-commit)\nexec stewardkit hooks run pre-commit -- \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	customPrePush := "#!/bin/sh\necho custom-user-pre-push\n"
	if err := os.WriteFile(prePush, []byte(customPrePush), 0o755); err != nil {
		t.Fatal(err)
	}

	// Empty repoRoot returns non-nil slices.
	emptyActions, emptyWarnings := HealLegacyGitHooks(context.Background(), "", false)
	if emptyActions == nil || emptyWarnings == nil || len(emptyActions) != 0 {
		t.Fatalf("empty repoRoot = (%v, %v), want non-nil empty slices", emptyActions, emptyWarnings)
	}

	// DryRun reports rewrite without mutating disk.
	dryActions, _ := HealLegacyGitHooks(context.Background(), repo, true)
	if len(dryActions) != 1 || dryActions[0].Action != "would_rewritten" {
		t.Fatalf("DryRun actions = %+v, want 1 would_rewritten", dryActions)
	}
	rawDry, _ := os.ReadFile(preCommit)
	if !strings.Contains(string(rawDry), LegacyManagedHookMarker) {
		t.Fatal("DryRun mutated legacy pre-commit hook")
	}

	// Real heal rewrites legacy pre-commit and preserves custom pre-push.
	actions, warnings := HealLegacyGitHooks(context.Background(), repo, false)
	if len(actions) != 1 || len(warnings) != 0 || actions[0].Action != "rewritten" {
		t.Fatalf("heal = (%+v, %+v), want 1 rewritten and 0 warnings", actions, warnings)
	}
	rawAfter, _ := os.ReadFile(preCommit)
	if !strings.Contains(string(rawAfter), ManagedHookMarker) || !strings.Contains(string(rawAfter), "exec maldrek hooks run pre-commit -- \"$@\"") {
		t.Fatalf("unexpected rewritten pre-commit: %q", string(rawAfter))
	}
	rawPush, _ := os.ReadFile(prePush)
	if string(rawPush) != customPrePush {
		t.Fatalf("custom pre-push modified: %q", string(rawPush))
	}
}

func TestHealLegacyBundledSkills_SymlinkUnlink(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	outsideTarget := t.TempDir()
	targetFile := filepath.Join(outsideTarget, "SKILL.md")
	if err := os.WriteFile(targetFile, []byte("do not delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	skillLink := filepath.Join(home, ".claude", "skills", "steward-init")
	if err := os.MkdirAll(filepath.Dir(skillLink), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideTarget, skillLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	resolveOpts := config.ResolveOptions{HomeDir: home, Platform: "linux"}
	healLegacyBundledSkills(resolveOpts, false, report)
	if !report.Triggered || len(report.Actions) != 1 || report.Actions[0].Detail != "unlinked legacy symlink" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if _, err := os.Lstat(skillLink); !os.IsNotExist(err) {
		t.Fatal("expected legacy skill symlink unlinked")
	}
	if _, err := os.Stat(targetFile); err != nil {
		t.Fatalf("symlink target was unexpectedly deleted: %v", err)
	}
}

func TestHealLegacyAntigravityPluginDir_Symlinks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	pluginsRoot := filepath.Join(home, ".gemini", "config", "plugins")
	if err := os.MkdirAll(pluginsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyLink := filepath.Join(pluginsRoot, config.LegacyDirName)

	// 1. Broken symlink -> unlinked.
	if err := os.Symlink(filepath.Join(t.TempDir(), "does-not-exist"), legacyLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if !isLegacyAntigravityPluginArtifact(legacyLink) {
		t.Fatal("expected broken legacy plugin symlink detected")
	}
	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyAntigravityPluginDir(home, false, report)
	if !report.Triggered || len(report.Actions) != 1 || report.Actions[0].Action != "unlinked" {
		t.Fatalf("broken symlink report = %+v", report)
	}
	if _, err := os.Lstat(legacyLink); !os.IsNotExist(err) {
		t.Fatal("expected broken symlink removed")
	}

	// 2. Live symlink to non-stewardkit target -> preserved with warning.
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "plugin.json"), []byte(`{"name":"other-plugin"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDir, legacyLink); err != nil {
		t.Fatal(err)
	}
	if isLegacyAntigravityPluginArtifact(legacyLink) {
		t.Fatal("expected non-stewardkit symlink not detected as legacy artifact")
	}
	report2 := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyAntigravityPluginDir(home, false, report2)
	if report2.Triggered || len(report2.Warnings) == 0 {
		t.Fatalf("expected warning and no trigger for non-stewardkit symlink, got %+v", report2)
	}
	if _, err := os.Lstat(legacyLink); err != nil {
		t.Fatal("expected non-stewardkit symlink preserved")
	}
	_ = os.Remove(legacyLink)

	// 3. Live symlink to stewardkit target -> unlinked without deleting target.
	skDir := t.TempDir()
	skPJ := filepath.Join(skDir, "plugin.json")
	if err := os.WriteFile(skPJ, []byte(`{"name":"stewardkit"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skDir, legacyLink); err != nil {
		t.Fatal(err)
	}
	report3 := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyAntigravityPluginDir(home, false, report3)
	if !report3.Triggered || len(report3.Actions) != 1 || report3.Actions[0].Action != "unlinked" {
		t.Fatalf("matching symlink report = %+v", report3)
	}
	if _, err := os.Lstat(legacyLink); !os.IsNotExist(err) {
		t.Fatal("expected matching stewardkit symlink unlinked")
	}
	if _, err := os.Stat(skPJ); err != nil {
		t.Fatalf("expected symlink target preserved: %v", err)
	}
}

func TestHealLegacyGlobalRules_PreservesFencedMarkers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	rulePath := filepath.Join(home, ".kiro", "steering", "stewardkit.md")
	if err := os.MkdirAll(filepath.Dir(rulePath), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "# Header\n\n```markdown\n<!-- stewardkit:start -->\nexample\n<!-- stewardkit:end -->\n```\n\n<!-- stewardkit:start -->\nreal legacy\n<!-- stewardkit:end -->\n"
	if err := os.WriteFile(rulePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyGlobalRules(home, false, report)
	if !report.Triggered || len(report.Warnings) != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	gotBytes, err := os.ReadFile(rulePath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "```markdown\n<!-- stewardkit:start -->\nexample\n<!-- stewardkit:end -->\n```") {
		t.Fatalf("fenced example markers were clobbered: %q", got)
	}
	if strings.Contains(got, "real legacy") {
		t.Fatalf("real legacy managed block was not stripped: %q", got)
	}
}

func TestHasLegacyGitHooks_PureFSAndWorktree(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "README.md")
	runTestGit(t, repo, "commit", "-m", "init")

	if HasLegacyGitHooks(repo) {
		t.Fatal("expected false before legacy hook exists")
	}
	wt := filepath.Join(t.TempDir(), "wt")
	runTestGit(t, repo, "worktree", "add", "-b", "wt-branch", wt, "main")

	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-commit"), []byte("#!/bin/sh\n# stewardkit-managed-hook: v1 (pre-commit)\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !HasLegacyGitHooks(repo) {
		t.Fatal("expected true on standard repo")
	}
	if !HasLegacyGitHooks(wt) {
		t.Fatal("expected true on linked worktree")
	}
}

func TestHealLegacyRepoGitHooks_ModeExcluded(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")
	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	preCommit := filepath.Join(hooksDir, "pre-commit")
	orig := "#!/bin/sh\n# stewardkit-managed-hook: v1 (pre-commit)\nexec stewardkit hooks run pre-commit -- \"$@\"\n"
	if err := os.WriteFile(preCommit, []byte(orig), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
	}
	userCfg := filepath.Join(home, ".config", "maldrek", "config.toml")
	if err := os.MkdirAll(filepath.Dir(userCfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userCfg, []byte("[maldrek.projectless]\nexclude_paths = [\""+filepath.ToSlash(repo)+"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyRepoGitHooks(context.Background(), repo, LegacyHealOptions{
		HomeDir:  home,
		RepoRoot: repo,
		Env:      env,
		Platform: "linux",
	}, report)
	if report.Triggered || len(report.Actions) != 0 {
		t.Fatalf("expected ModeExcluded repo to be skipped, got %+v", report)
	}
	raw, _ := os.ReadFile(preCommit)
	if string(raw) != orig {
		t.Fatalf("ModeExcluded repo hook was modified: %q", string(raw))
	}
}
