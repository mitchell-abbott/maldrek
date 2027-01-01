package hooks

import (
	"context"
	"encoding/json"
	"errors"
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

	// 10. Legacy global rules: kiro renamed file with user content (preserved).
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
	if _, err := os.Stat(kiroRule); err != nil {
		t.Fatalf("DryRun should not remove kiro rule")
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

func TestMigrateAndRefreshRepoHarnessHooksAll15Targets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject

	supported := 0
	for _, capEntry := range HarnessHookRegistry() {
		if capEntry.Status != HarnessHookSupported || capEntry.RepoPathRel == "" {
			continue
		}
		supported++
		fullPath := filepath.Join(repo, filepath.FromSlash(capEntry.RepoPathRel))
		switch capEntry.ConfigKind {
		case "json":
			if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
				t.Fatal(err)
			}
			var content string
			if capEntry.ID == "antigravity" {
				content = "{\n  \"stewardkit-guard\": {\n    \"PreToolUse\": [\n      {\n        \"matcher\": \"write_file\",\n        \"hooks\": [{\"type\": \"command\", \"command\": \"stewardkit hooks guard --event PreToolUse --format antigravity\"}]\n      }\n    ]\n  },\n  \"user-hook\": {\"Stop\": []}\n}\n"
			} else {
				content = "{\n  \"permissions\": {\"allow\": [\"Bash\"]},\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\n        \"command\": \"stewardkit hooks guard --event PreToolUse --format " + capEntry.WireFormat + "\",\n        \"hooks\": [{\"type\": \"command\", \"command\": \"stewardkit hooks guard --event PreToolUse --format " + capEntry.WireFormat + "\"}]\n      }\n    ]\n  }\n}\n"
			}
			if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		case "yaml":
			if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
				t.Fatal(err)
			}
			content := "# custom yaml comment\nhooks:\n  pre_tool_call:\n    - command: \"stewardkit hooks guard --event PreToolUse --format hermes\"\n"
			if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		case "script":
			if err := os.MkdirAll(fullPath, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, ev := range canonicalClineEvents {
				script := "#!/bin/sh\n" + legacyClineManagedHookSentinel + "\nexec stewardkit hooks guard --event PreToolUse --format cline\n"
				if err := os.WriteFile(filepath.Join(fullPath, ev), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if supported != 15 {
		t.Fatalf("expected 15 supported repo harness hook targets, got %d", supported)
	}
	// Also write renamed legacy copilot & kiro files.
	for _, rel := range []string{legacyCopilotRepoHooksRel, legacyKiroUserHooksRel} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{\"hooks\":{\"preToolUse\":[{\"command\":\"stewardkit hooks guard --event PreToolUse\"}]}}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// InspectLegacyRepoHarnessHooks is strictly read-only and finds all legacy paths.
	found := InspectLegacyRepoHarnessHooks(repo)
	if len(found) < 14 {
		t.Fatalf("expected >=14 legacy repo hook files (12 non-plugin targets + 2 renamed), got %d: %v", len(found), found)
	}

	// --check reports drift without mutating disk.
	chkActions, chkWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, true, false)
	if len(chkWarnings) != 0 || len(chkActions) == 0 {
		t.Fatalf("check mode unexpected: actions=%d warnings=%v", len(chkActions), chkWarnings)
	}
	for _, a := range chkActions {
		if a.Action != "drift" {
			t.Errorf("check mode action = %q, want drift (%+v)", a.Action, a)
		}
	}

	// --dry-run reports planned actions without mutating disk.
	dryActions, dryWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, true)
	if len(dryWarnings) != 0 || len(dryActions) == 0 {
		t.Fatalf("dry-run mode unexpected: actions=%d warnings=%v", len(dryActions), dryWarnings)
	}
	if len(InspectLegacyRepoHarnessHooks(repo)) < 14 {
		t.Fatal("dry-run mutated repo hook files")
	}

	// Live migration rewrites all 15 targets + removes renamed legacy files without touching custom entries/comments.
	liveActions, liveWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, false)
	if len(liveWarnings) != 0 || len(liveActions) == 0 {
		t.Fatalf("live mode unexpected: actions=%d warnings=%v", len(liveActions), liveWarnings)
	}
	if rem := InspectLegacyRepoHarnessHooks(repo); len(rem) != 0 {
		t.Fatalf("expected 0 remaining legacy repo hooks, got %v", rem)
	}
	hermesRaw, err := os.ReadFile(filepath.Join(repo, ".hermes", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hermesRaw), "# custom yaml comment") {
		t.Fatalf("hermes YAML comment lost: %q", string(hermesRaw))
	}
	agRaw, err := os.ReadFile(filepath.Join(repo, ".agents", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agRaw), legacyAntigravityHookName) || !strings.Contains(string(agRaw), "user-hook") {
		t.Fatalf("antigravity hooks improperly migrated: %q", string(agRaw))
	}

	// User-only repo settings file (zero stewardkit/maldrek tokens) must remain untouched.
	userOnlyRepo := t.TempDir()
	testutil.CloneGitRepo(t, userOnlyRepo, "main")
	claudeSettings := filepath.Join(userOnlyRepo, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(claudeSettings), 0o755); err != nil {
		t.Fatal(err)
	}
	origUserOnly := "{\"permissions\":{\"allow\":[\"Read\"]}}\n"
	if err := os.WriteFile(claudeSettings, []byte(origUserOnly), 0o644); err != nil {
		t.Fatal(err)
	}
	uActions, uWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, userOnlyRepo, cfg, false, false)
	if len(uActions) != 0 || len(uWarnings) != 0 {
		t.Fatalf("expected user-only settings untouched, got actions=%+v warnings=%v", uActions, uWarnings)
	}
	gotUserOnly, _ := os.ReadFile(claudeSettings)
	if string(gotUserOnly) != origUserOnly {
		t.Fatalf("user-only settings modified: %q", string(gotUserOnly))
	}
	if _, err := os.Stat(filepath.Join(userOnlyRepo, ".codex", "hooks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("must never create hook files for unconfigured harnesses")
	}
}

func TestHealLegacyGitHooksCoreHooksPathAndCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	testutil.CloneGitRepo(t, repo, "main")
	customDir := filepath.Join(repo, ".githooks")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "config", "core.hooksPath", ".githooks")
	hookPath := filepath.Join(customDir, "pre-commit")
	legacyBody := "#!/bin/sh\n" + LegacyManagedHookMarker + " v1 (pre-commit)\nexec stewardkit hooks run pre-commit -- \"$@\"\n"
	if err := os.WriteFile(hookPath, []byte(legacyBody), 0o755); err != nil {
		t.Fatal(err)
	}

	names, found := HasLegacyGitHooksWithContext(ctx, repo)
	if !found || len(names) != 1 || names[0] != "pre-commit" {
		t.Fatalf("HasLegacyGitHooksWithContext = (%v, %v), want ([pre-commit], true)", names, found)
	}

	chkActions, chkWarn := HealLegacyGitHooksWithOptions(ctx, repo, true, false)
	if len(chkWarn) != 0 || len(chkActions) != 1 || chkActions[0].Action != "drift" {
		t.Fatalf("check mode = (%+v, %v), want 1 drift action", chkActions, chkWarn)
	}
	gotAfterCheck, _ := os.ReadFile(hookPath)
	if string(gotAfterCheck) != legacyBody {
		t.Fatal("check mode modified git hook")
	}

	liveActions, liveWarn := HealLegacyGitHooksWithOptions(ctx, repo, false, false)
	if len(liveWarn) != 0 || len(liveActions) != 1 || liveActions[0].Action != "rewritten" {
		t.Fatalf("live mode = (%+v, %v), want 1 rewritten action", liveActions, liveWarn)
	}
	if _, stillFound := HasLegacyGitHooksWithContext(ctx, repo); stillFound {
		t.Fatal("expected legacy git hook to be rewritten")
	}
}

func TestHealLegacyGlobalRulesAll15Harnesses(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"APPDATA":         filepath.Join(home, "AppData", "Roaming"),
		"HERMES_HOME":     filepath.Join(home, ".hermes-custom"),
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"}
	targets := collectGlobalRuleTargets(home, resolveOpts)
	if len(targets) != 13 {
		t.Fatalf("expected 13 global rule targets, got %d", len(targets))
	}
	for _, rt := range targets {
		if err := os.MkdirAll(filepath.Dir(rt.legacyPath), 0o700); err != nil {
			t.Fatal(err)
		}
		legacyContent := "user custom header\n\n<!-- stewardkit:start -->\nold v2 rule\n<!-- stewardkit:end -->\n"
		if err := os.WriteFile(rt.legacyPath, []byte(legacyContent), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyGlobalRulesWithOpts(home, resolveOpts, false, report)
	if !report.Triggered || len(report.Warnings) != 0 || len(report.Actions) != 13 {
		t.Fatalf("unexpected heal report: triggered=%v actions=%d warnings=%v", report.Triggered, len(report.Actions), report.Warnings)
	}
	for _, rt := range targets {
		gotTarget, err := os.ReadFile(rt.targetPath)
		if err != nil {
			t.Fatalf("missing target rule %s (%s): %v", rt.harnessID, rt.targetPath, err)
		}
		if !strings.Contains(string(gotTarget), "<!-- maldrek:start -->") || strings.Contains(string(gotTarget), "old v2 rule") {
			t.Fatalf("target rule %s not upgraded cleanly: %q", rt.harnessID, string(gotTarget))
		}
		if rt.renamed {
			gotLegacy, err := os.ReadFile(rt.legacyPath)
			if err != nil {
				t.Fatalf("expected unmanaged prose preserved in %s: %v", rt.legacyPath, err)
			}
			if !strings.Contains(string(gotLegacy), "user custom header") || strings.Contains(string(gotLegacy), "stewardkit:start") {
				t.Fatalf("legacy renamed rule %s not stripped cleanly: %q", rt.harnessID, string(gotLegacy))
			}
		} else if !strings.Contains(string(gotTarget), "user custom header") {
			t.Fatalf("same-filename rule %s lost user custom header: %q", rt.harnessID, string(gotTarget))
		}
	}
}

func TestHealLegacyAntigravitySymlinkSkillsAndCachePrune(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
	}
	opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"}

	// 1. Symlinked Antigravity plugin pointing to a "maldrek" plugin.json target.
	realPlugin := filepath.Join(home, ".gemini", "config", "plugins", "maldrek")
	legacyLink := filepath.Join(home, ".gemini", "config", "plugins", "stewardkit")
	if err := os.MkdirAll(realPlugin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realPlugin, "plugin.json"), []byte(`{"name":"maldrek"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPlugin, legacyLink); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	// 2. Legacy skill under Antigravity SpecialistSkillDirs (~/.gemini/config/skills/steward-sweep).
	agSkill := filepath.Join(home, ".gemini", "config", "skills", "steward-sweep")
	if err := os.MkdirAll(agSkill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agSkill, "SKILL.md"), []byte("# old\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Stale <cacheBase>/stewardkit/tailored cache.
	parentCache, tailoredCache := resolveLegacyTailoredCachePaths(resolveOpts)
	if tailoredCache == "" {
		t.Fatal("expected non-empty legacy tailored cache path")
	}
	if err := os.MkdirAll(tailoredCache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tailoredCache, "backend.md"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if !HasLegacyUserArtifacts(opts) {
		t.Fatal("expected HasLegacyUserArtifacts to detect symlink/skill/cache artifacts")
	}
	report, err := HealLegacyUserInstallation(context.Background(), opts)
	if err != nil {
		t.Fatalf("HealLegacyUserInstallation: %v", err)
	}
	if !report.Triggered || len(report.Warnings) != 0 {
		t.Fatalf("unexpected heal report: %+v", report)
	}
	if _, err := os.Lstat(legacyLink); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy symlink removed, got err=%v", err)
	}
	if _, err := os.Lstat(realPlugin); err != nil {
		t.Fatalf("target maldrek plugin dir must be preserved, got err=%v", err)
	}
	if _, err := os.Lstat(agSkill); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected Antigravity legacy skill removed, got err=%v", err)
	}
	if _, err := os.Lstat(tailoredCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy tailored cache removed, got err=%v", err)
	}
	if _, err := os.Lstat(parentCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty parent stewardkit cache dir removed, got err=%v", err)
	}
}

func TestHasLegacyClaudeMarketplacePlugin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	opts := LegacyHealOptions{HomeDir: home, Platform: "linux"}
	if ok, path := HasLegacyClaudeMarketplacePlugin(opts); ok || path != "" {
		t.Fatalf("expected false when absent, got (%v, %q)", ok, path)
	}

	instPath := filepath.Join(home, ".claude", "plugins", "installed_plugins.json")
	if err := os.MkdirAll(filepath.Dir(instPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(instPath, []byte(`{"plugins":{"stewardkit@stewardkit":{"version":"2.5.0"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, gotPath := HasLegacyClaudeMarketplacePlugin(opts)
	wantPath := instPath
	if resolved, err := filepath.EvalSymlinks(instPath); err == nil {
		wantPath = resolved
	}
	if !ok || gotPath != wantPath {
		t.Fatalf("HasLegacyClaudeMarketplacePlugin = (%v, %q), want (true, %q)", ok, gotPath, wantPath)
	}
}

func TestMigrateAndRefreshRepoHarnessHooksCoexistingCustomPreserved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeProject

	t.Run("custom coexisting repo hooks preserved and invalid json rejected before check/dry-run", func(t *testing.T) {
		repo := t.TempDir()
		testutil.CloneGitRepo(t, repo, "main")

		for _, pair := range []struct {
			legacy string
			target string
		}{
			{legacy: legacyCopilotRepoHooksRel, target: ".github/hooks/maldrek.json"},
			{legacy: legacyKiroUserHooksRel, target: ".kiro/hooks/maldrek.json"},
		} {
			lp := filepath.Join(repo, filepath.FromSlash(pair.legacy))
			tp := filepath.Join(repo, filepath.FromSlash(pair.target))
			if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
				t.Fatal(err)
			}
			customJSON := "{\"hooks\":{\"preToolUse\":[{\"command\":\"stewardkit hooks guard --event PreToolUse\"},{\"command\":\"echo custom-user-hook\"}]}}\n"
			targetJSON := "{\"hooks\":{\"preToolUse\":[{\"command\":\"maldrek hooks guard --event PreToolUse\"}]}}\n"
			if err := os.WriteFile(lp, []byte(customJSON), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tp, []byte(targetJSON), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// --check reports drift without deleting.
		chkActions, chkWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, true, false)
		if len(chkWarnings) != 0 {
			t.Fatalf("unexpected check warnings: %v", chkWarnings)
		}
		var driftCount int
		for _, a := range chkActions {
			if a.Action == "drift" && strings.Contains(a.Detail, "custom hooks") {
				driftCount++
			}
		}
		if driftCount != 2 {
			t.Fatalf("expected 2 custom-hook drift actions, got %+v", chkActions)
		}

		// --dry-run and live warn and preserve both legacy files intact.
		dryActions, dryWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, true)
		if len(dryWarnings) != 2 {
			t.Fatalf("expected 2 dry-run warnings, got %v (actions=%+v)", dryWarnings, dryActions)
		}
		liveActions, liveWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, false)
		if len(liveWarnings) != 2 {
			t.Fatalf("expected 2 live warnings, got %v (actions=%+v)", liveWarnings, liveActions)
		}
		for _, rel := range []string{legacyCopilotRepoHooksRel, legacyKiroUserHooksRel} {
			if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
				t.Fatalf("expected custom coexisting legacy hook %s preserved: %v", rel, err)
			}
		}

		// Invalid JSON when target does NOT exist warns BEFORE reporting check/dry-run actions.
		invalidRepo := t.TempDir()
		testutil.CloneGitRepo(t, invalidRepo, "main")
		invalidPath := filepath.Join(invalidRepo, filepath.FromSlash(legacyCopilotRepoHooksRel))
		if err := os.MkdirAll(filepath.Dir(invalidPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(invalidPath, []byte("{ invalid stewardkit hooks json"), 0o644); err != nil {
			t.Fatal(err)
		}
		invChkA, invChkW := MigrateAndRefreshRepoHarnessHooks(ctx, invalidRepo, cfg, true, false)
		if len(invChkA) != 0 || len(invChkW) != 1 {
			t.Fatalf("expected 0 check actions and 1 parse warning for invalid json, got actions=%+v warnings=%v", invChkA, invChkW)
		}
		invDryA, invDryW := MigrateAndRefreshRepoHarnessHooks(ctx, invalidRepo, cfg, false, true)
		if len(invDryA) != 0 || len(invDryW) != 1 {
			t.Fatalf("expected 0 dry-run actions and 1 parse warning for invalid json, got actions=%+v warnings=%v", invDryA, invDryW)
		}
	})

	t.Run("purely managed coexisting repo hooks removed as removed_duplicate", func(t *testing.T) {
		repo := t.TempDir()
		testutil.CloneGitRepo(t, repo, "main")
		for _, pair := range []struct {
			legacy string
			target string
		}{
			{legacy: legacyCopilotRepoHooksRel, target: ".github/hooks/maldrek.json"},
			{legacy: legacyKiroUserHooksRel, target: ".kiro/hooks/maldrek.json"},
		} {
			lp := filepath.Join(repo, filepath.FromSlash(pair.legacy))
			tp := filepath.Join(repo, filepath.FromSlash(pair.target))
			if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
				t.Fatal(err)
			}
			managedLegacy := "{\"hooks\":{\"preToolUse\":[{\"command\":\"stewardkit hooks guard --event PreToolUse\"}]}}\n"
			targetJSON := "{\"hooks\":{\"preToolUse\":[{\"command\":\"maldrek hooks guard --event PreToolUse\"}]}}\n"
			if err := os.WriteFile(lp, []byte(managedLegacy), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tp, []byte(targetJSON), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		chkActions, chkWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, true, false)
		if len(chkWarnings) != 0 {
			t.Fatalf("unexpected check warnings: %v", chkWarnings)
		}
		var dupDrift int
		for _, a := range chkActions {
			if a.Action == "drift" && strings.Contains(a.Detail, "duplicate purely managed") {
				dupDrift++
			}
		}
		if dupDrift != 2 {
			t.Fatalf("expected 2 duplicate drift actions, got %+v", chkActions)
		}

		dryActions, dryWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, true)
		if len(dryWarnings) != 0 {
			t.Fatalf("unexpected dry-run warnings: %v", dryWarnings)
		}
		var wouldRemove int
		for _, a := range dryActions {
			if a.Action == "would_remove_duplicate" {
				wouldRemove++
			}
		}
		if wouldRemove != 2 {
			t.Fatalf("expected 2 would_remove_duplicate actions, got %+v", dryActions)
		}

		liveActions, liveWarnings := MigrateAndRefreshRepoHarnessHooks(ctx, repo, cfg, false, false)
		if len(liveWarnings) != 0 {
			t.Fatalf("unexpected live warnings: %v", liveWarnings)
		}
		var removed int
		for _, a := range liveActions {
			if a.Action == "removed_duplicate" {
				removed++
			}
		}
		if removed != 2 {
			t.Fatalf("expected 2 removed_duplicate actions, got %+v", liveActions)
		}
		for _, rel := range []string{legacyCopilotRepoHooksRel, legacyKiroUserHooksRel} {
			if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected purely managed duplicate %s removed, got err=%v", rel, err)
			}
		}
	})

	t.Run("user-level kiro coexisting custom preserved and purely managed removed", func(t *testing.T) {
		home := t.TempDir()
		lp := filepath.Join(home, filepath.FromSlash(legacyKiroUserHooksRel))
		tp := filepath.Join(home, filepath.FromSlash(".kiro/hooks/maldrek.json"))
		if err := os.MkdirAll(filepath.Dir(lp), 0o700); err != nil {
			t.Fatal(err)
		}
		targetJSON := `{"hooks":{"PreToolUse":[{"command":"maldrek hooks guard --event PreToolUse"}]}}`
		customLegacy := `{"hooks":{"PreToolUse":[{"command":"stewardkit hooks guard --event PreToolUse"},{"command":"echo keep-user"}]}}`
		if err := os.WriteFile(tp, []byte(targetJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lp, []byte(customLegacy), 0o600); err != nil {
			t.Fatal(err)
		}

		repCustom := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyUserHooks(home, LegacyHealOptions{HomeDir: home}, repCustom)
		if repCustom.Triggered || len(repCustom.Warnings) != 1 || !strings.Contains(repCustom.Warnings[0], "custom hooks") {
			t.Fatalf("expected custom user Kiro hook preserved with warning, got %+v", repCustom)
		}
		if _, err := os.Stat(lp); err != nil {
			t.Fatalf("custom user Kiro legacy hook deleted: %v", err)
		}

		// Replace with purely managed legacy hook -> removed_duplicate.
		managedLegacy := `{"hooks":{"PreToolUse":[{"command":"stewardkit hooks guard --event PreToolUse"}]}}`
		if err := os.WriteFile(lp, []byte(managedLegacy), 0o600); err != nil {
			t.Fatal(err)
		}
		repManaged := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyUserHooks(home, LegacyHealOptions{HomeDir: home}, repManaged)
		if !repManaged.Triggered || len(repManaged.Warnings) != 0 || len(repManaged.Actions) != 1 || repManaged.Actions[0].Action != "removed_duplicate" {
			t.Fatalf("expected purely managed user Kiro hook removed_duplicate, got %+v", repManaged)
		}
		if _, err := os.Stat(lp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected purely managed user Kiro legacy hook removed, got err=%v", err)
		}
	})
}

func TestHealLegacyTailoredCacheRejectsSymlinkedParent(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	outsideParent := t.TempDir()
	outsideTailored := filepath.Join(outsideParent, "tailored")
	outsideFile := filepath.Join(outsideTailored, "custom.md")
	if err := os.MkdirAll(outsideTailored, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("do not delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
	}
	resolveOpts := config.ResolveOptions{HomeDir: home, Env: env, Platform: "linux"}
	parentDir, _ := resolveLegacyTailoredCachePaths(resolveOpts)
	if parentDir == "" {
		t.Fatal("expected non-empty legacy cache parent path")
	}
	if err := os.MkdirAll(filepath.Dir(parentDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideParent, parentDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
	if HasLegacyUserArtifacts(opts) {
		t.Fatal("expected HasLegacyUserArtifacts to return false when legacy cache parent is a symlink")
	}

	report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
	healLegacyTailoredCache(resolveOpts, false, report)
	if report.Triggered || len(report.Actions) != 0 {
		t.Fatalf("expected no actions for symlinked parent, got %+v", report)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "symlinked parent") {
		t.Fatalf("expected refusal warning for symlinked parent, got %+v", report.Warnings)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("symlink target file was unexpectedly deleted: %v", err)
	}
}

func TestHealLegacyGlobalRulesDualMarkers(t *testing.T) {
	t.Parallel()
	t.Run("non-renamed target strips legacy block and preserves canonical plus prose", func(t *testing.T) {
		home := t.TempDir()
		resolveOpts := config.ResolveOptions{HomeDir: home, Platform: "linux"}
		claudeRule := filepath.Join(home, ".claude", "CLAUDE.md")
		if err := os.MkdirAll(filepath.Dir(claudeRule), 0o700); err != nil {
			t.Fatal(err)
		}
		dual := "# User Header\n\n<!-- maldrek:start -->\nold canonical\n<!-- maldrek:end -->\n\n<!-- stewardkit:start -->\nold legacy\n<!-- stewardkit:end -->\n\nUser Footer\n"
		if err := os.WriteFile(claudeRule, []byte(dual), 0o600); err != nil {
			t.Fatal(err)
		}
		report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyGlobalRulesWithOpts(home, resolveOpts, false, report)
		if !report.Triggered || len(report.Warnings) != 0 {
			t.Fatalf("unexpected report: %+v", report)
		}
		got, err := os.ReadFile(claudeRule)
		if err != nil {
			t.Fatal(err)
		}
		s := string(got)
		if strings.Contains(s, "stewardkit:start") || strings.Contains(s, "old legacy") {
			t.Fatalf("legacy block was not stripped: %q", s)
		}
		if strings.Count(s, "<!-- maldrek:start -->") != 1 {
			t.Fatalf("expected exactly one canonical maldrek block, got: %q", s)
		}
		if !strings.Contains(s, "# User Header") || !strings.Contains(s, "User Footer") {
			t.Fatalf("user prose lost: %q", s)
		}
	})

	t.Run("non-renamed target fails closed on malformed legacy markers", func(t *testing.T) {
		home := t.TempDir()
		resolveOpts := config.ResolveOptions{HomeDir: home, Platform: "linux"}
		claudeRule := filepath.Join(home, ".claude", "CLAUDE.md")
		if err := os.MkdirAll(filepath.Dir(claudeRule), 0o700); err != nil {
			t.Fatal(err)
		}
		bad := "# Header\n<!-- maldrek:start -->\ncanonical\n<!-- maldrek:end -->\n<!-- stewardkit:start -->\nunclosed\n<!-- stewardkit:start -->\n<!-- stewardkit:end -->\n"
		if err := os.WriteFile(claudeRule, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyGlobalRulesWithOpts(home, resolveOpts, false, report)
		if report.Triggered || len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "malformed legacy markers") {
			t.Fatalf("expected fail-closed malformed warning, got %+v", report)
		}
		got, _ := os.ReadFile(claudeRule)
		if string(got) != bad {
			t.Fatalf("file modified despite malformed legacy markers: %q", string(got))
		}

		// Unclosed legacy marker (no end marker) alongside valid canonical block also fails closed.
		unclosed := "# Header\n<!-- maldrek:start -->\ncanonical\n<!-- maldrek:end -->\n<!-- stewardkit:start -->\nunclosed\n"
		if err := os.WriteFile(claudeRule, []byte(unclosed), 0o600); err != nil {
			t.Fatal(err)
		}
		repUnclosed := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyGlobalRulesWithOpts(home, resolveOpts, false, repUnclosed)
		if repUnclosed.Triggered || len(repUnclosed.Warnings) != 1 || !strings.Contains(repUnclosed.Warnings[0], "malformed legacy markers") {
			t.Fatalf("expected fail-closed warning for unclosed legacy marker, got %+v", repUnclosed)
		}
		gotUnclosed, _ := os.ReadFile(claudeRule)
		if string(gotUnclosed) != unclosed {
			t.Fatalf("file modified despite unclosed legacy marker: %q", string(gotUnclosed))
		}

		// Reversed and duplicate malformed-legacy-only markers (no canonical block) fail closed.
		for _, tc := range []struct {
			name    string
			content string
		}{
			{
				name:    "reversed legacy only",
				content: "# Header\n<!-- stewardkit:end -->\nswapped\n<!-- stewardkit:start -->\n",
			},
			{
				name:    "duplicate legacy start only",
				content: "# Header\n<!-- stewardkit:start -->\nfirst\n<!-- stewardkit:start -->\nsecond\n<!-- stewardkit:end -->\n",
			},
		} {
			if err := os.WriteFile(claudeRule, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			repLegacyOnly := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
			healLegacyGlobalRulesWithOpts(home, resolveOpts, false, repLegacyOnly)
			if repLegacyOnly.Triggered || len(repLegacyOnly.Warnings) != 1 || !strings.Contains(repLegacyOnly.Warnings[0], "malformed legacy markers") {
				t.Fatalf("%s: expected fail-closed warning, got %+v", tc.name, repLegacyOnly)
			}
			gotLegacyOnly, _ := os.ReadFile(claudeRule)
			if string(gotLegacyOnly) != tc.content {
				t.Fatalf("%s: file modified despite malformed legacy-only markers: %q", tc.name, string(gotLegacyOnly))
			}
		}
	})

	t.Run("renamed kiro target with dual markers cleans both and fails closed on malformed target", func(t *testing.T) {
		home := t.TempDir()
		resolveOpts := config.ResolveOptions{HomeDir: home, Platform: "linux"}
		legacyKiro := filepath.Join(home, ".kiro", "steering", "stewardkit.md")
		targetKiro := filepath.Join(home, ".kiro", "steering", "maldrek.md")
		if err := os.MkdirAll(filepath.Dir(legacyKiro), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyKiro, []byte("# Legacy Header\n<!-- stewardkit:start -->\nold\n<!-- stewardkit:end -->\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		targetDual := "# Target Header\n<!-- maldrek:start -->\ncanonical\n<!-- maldrek:end -->\n<!-- stewardkit:start -->\ntarget legacy\n<!-- stewardkit:end -->\n"
		if err := os.WriteFile(targetKiro, []byte(targetDual), 0o600); err != nil {
			t.Fatal(err)
		}
		report := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyGlobalRulesWithOpts(home, resolveOpts, false, report)
		if !report.Triggered || len(report.Warnings) != 0 {
			t.Fatalf("unexpected report: %+v", report)
		}
		gotTarget, _ := os.ReadFile(targetKiro)
		if strings.Contains(string(gotTarget), "stewardkit:start") || strings.Count(string(gotTarget), "<!-- maldrek:start -->") != 1 || !strings.Contains(string(gotTarget), "# Target Header") {
			t.Fatalf("unexpected cleaned target Kiro rule: %q", string(gotTarget))
		}
		gotLegacy, _ := os.ReadFile(legacyKiro)
		if strings.Contains(string(gotLegacy), "stewardkit:start") || !strings.Contains(string(gotLegacy), "# Legacy Header") {
			t.Fatalf("unexpected cleaned legacy Kiro rule: %q", string(gotLegacy))
		}

		// Malformed legacy markers in existing target fail closed without modifying either file.
		badLegacyKiro := "<!-- stewardkit:start -->\nold\n<!-- stewardkit:end -->\n"
		badTargetKiro := "<!-- maldrek:start -->\nok\n<!-- maldrek:end -->\n<!-- stewardkit:start -->\nbroken\n<!-- stewardkit:start -->\n<!-- stewardkit:end -->\n"
		if err := os.WriteFile(legacyKiro, []byte(badLegacyKiro), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(targetKiro, []byte(badTargetKiro), 0o600); err != nil {
			t.Fatal(err)
		}
		repBad := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
		healLegacyGlobalRulesWithOpts(home, resolveOpts, false, repBad)
		if repBad.Triggered || len(repBad.Warnings) != 1 || !strings.Contains(repBad.Warnings[0], "malformed legacy markers in target global rule") {
			t.Fatalf("expected fail-closed warning for malformed target, got %+v", repBad)
		}
		afterLeg, _ := os.ReadFile(legacyKiro)
		afterTgt, _ := os.ReadFile(targetKiro)
		if string(afterLeg) != badLegacyKiro || string(afterTgt) != badTargetKiro {
			t.Fatal("expected both files untouched on malformed target legacy markers")
		}

		// Reversed and duplicate malformed-legacy-only markers in existing target (no canonical block) fail closed.
		for _, tc := range []struct {
			name    string
			content string
		}{
			{
				name:    "reversed legacy only in target",
				content: "# Target\n<!-- stewardkit:end -->\nswapped\n<!-- stewardkit:start -->\n",
			},
			{
				name:    "duplicate legacy start only in target",
				content: "# Target\n<!-- stewardkit:start -->\nfirst\n<!-- stewardkit:start -->\nsecond\n<!-- stewardkit:end -->\n",
			},
		} {
			if err := os.WriteFile(legacyKiro, []byte(badLegacyKiro), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(targetKiro, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			repLegOnly := &LegacyHealReport{Actions: []LegacyHealAction{}, Warnings: []string{}}
			healLegacyGlobalRulesWithOpts(home, resolveOpts, false, repLegOnly)
			if repLegOnly.Triggered || len(repLegOnly.Warnings) != 1 || !strings.Contains(repLegOnly.Warnings[0], "malformed legacy markers in target global rule") {
				t.Fatalf("%s: expected fail-closed warning, got %+v", tc.name, repLegOnly)
			}
			gotLeg, _ := os.ReadFile(legacyKiro)
			gotTgt, _ := os.ReadFile(targetKiro)
			if string(gotLeg) != badLegacyKiro || string(gotTgt) != tc.content {
				t.Fatalf("%s: expected both files untouched on malformed legacy-only target markers", tc.name)
			}
		}
	})
}

func TestLegacyHealDevinXDGAndSkipsTSPlugins(t *testing.T) {
	t.Parallel()

	t.Run("POSIX XDG_CONFIG_HOME devin detect heal and sentinel", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		xdgConfig := filepath.Join(home, "custom-xdg-config")
		env := map[string]string{
			"XDG_CONFIG_HOME": xdgConfig,
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
		devinHooks := filepath.Join(xdgConfig, "devin", "hooks.v1.json")
		if err := os.MkdirAll(filepath.Dir(devinHooks), 0o700); err != nil {
			t.Fatal(err)
		}
		legacyJSON := `{"hooks":{"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"stewardkit hooks guard --event PreToolUse --format devin"}]}]}}`
		if err := os.WriteFile(devinHooks, []byte(legacyJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(opts) {
			t.Fatalf("expected HasLegacyUserArtifacts=true for POSIX XDG devin hook at %s", devinHooks)
		}
		rep, err := HealLegacyUserInstallation(context.Background(), opts)
		if err != nil || !rep.Triggered || len(rep.Warnings) != 0 {
			t.Fatalf("HealLegacyUserInstallation = (%+v, %v), want triggered with 0 warnings", rep, err)
		}
		raw, rerr := os.ReadFile(devinHooks)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if !strings.Contains(string(raw), "maldrek hooks guard") || strings.Contains(string(raw), "stewardkit hooks ") {
			t.Fatalf("unexpected healed XDG devin hooks: %s", string(raw))
		}
		sentinelPath := filepath.Join(home, ".local", "state", "maldrek", legacyHealedSentinelRel)
		if _, err := os.Stat(sentinelPath); err != nil {
			t.Fatalf("expected sentinel at %s: %v", sentinelPath, err)
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected HasLegacyUserArtifacts=false after XDG devin heal + sentinel")
		}
	})

	t.Run("Windows APPDATA devin detect heal and sentinel", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		appData := filepath.Join(home, "AppData", "Roaming")
		localAppData := filepath.Join(home, "AppData", "Local")
		env := map[string]string{
			"APPDATA":      appData,
			"LOCALAPPDATA": localAppData,
		}
		opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "windows"}
		devinCap, ok := LookupHarnessHookCapability("devin")
		if !ok {
			t.Fatal("expected devin capability")
		}
		devinHooks := resolveLegacyUserHookPath(home, opts, devinCap)
		if err := os.MkdirAll(filepath.Dir(devinHooks), 0o700); err != nil {
			t.Fatal(err)
		}
		legacyJSON := `{"hooks":{"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"stewardkit hooks guard --event PreToolUse --format devin"}]}]}}`
		if err := os.WriteFile(devinHooks, []byte(legacyJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasLegacyUserArtifacts(opts) {
			t.Fatalf("expected HasLegacyUserArtifacts=true for Windows APPDATA devin hook at %s", devinHooks)
		}
		rep, err := HealLegacyUserInstallation(context.Background(), opts)
		if err != nil || !rep.Triggered || len(rep.Warnings) != 0 {
			t.Fatalf("HealLegacyUserInstallation = (%+v, %v), want triggered with 0 warnings", rep, err)
		}
		raw, rerr := os.ReadFile(devinHooks)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if !strings.Contains(string(raw), "maldrek hooks guard") || strings.Contains(string(raw), "stewardkit hooks ") {
			t.Fatalf("unexpected healed Windows devin hooks: %s", string(raw))
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected HasLegacyUserArtifacts=false after Windows devin heal + sentinel")
		}
	})

	t.Run("skips ConfigKind plugin targets even when comment contains legacy prefix", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		env := map[string]string{
			"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
			"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		}
		opts := LegacyHealOptions{HomeDir: home, Env: env, Platform: "linux"}
		pluginContent := "// maldrek:managed-hook\n// note: stewardkit hooks guard\nexport default function () {}\n"
		pluginPaths := make([]string, 0, 3)
		for _, capEntry := range HarnessHookRegistry() {
			if capEntry.ConfigKind != "plugin" {
				continue
			}
			p := filepath.Join(home, filepath.FromSlash(capEntry.UserPathRel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(pluginContent), 0o600); err != nil {
				t.Fatal(err)
			}
			pluginPaths = append(pluginPaths, filepath.Clean(p))
		}
		if len(pluginPaths) == 0 {
			t.Fatal("expected at least one ConfigKind==plugin harness")
		}
		probed := collectProbedLegacyFiles(home, opts)
		probedSet := make(map[string]bool, len(probed))
		for _, p := range probed {
			probedSet[filepath.Clean(p)] = true
		}
		for _, p := range pluginPaths {
			if probedSet[p] {
				t.Errorf("collectProbedLegacyFiles unexpectedly included TS plugin path %s", p)
			}
		}
		if HasLegacyUserArtifacts(opts) {
			t.Fatal("expected HasLegacyUserArtifacts=false when only TS plugin files contain legacy comment")
		}
		rep, err := HealLegacyUserInstallation(context.Background(), opts)
		if err != nil {
			t.Fatalf("HealLegacyUserInstallation unexpected error: %v", err)
		}
		if rep.Triggered || len(rep.Actions) != 0 || len(rep.Warnings) != 0 {
			t.Fatalf("expected no heal actions for TS plugins, got %+v", rep)
		}
		for _, p := range pluginPaths {
			got, _ := os.ReadFile(p)
			if string(got) != pluginContent {
				t.Errorf("TS plugin file %s was unexpectedly modified", p)
			}
		}
	})
}
