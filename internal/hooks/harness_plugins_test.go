package hooks

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTSHookPluginsLifecycleAndGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	pluginHarnesses := []string{"opencode", "pi", "amp"}

	t.Run("InstallIdempotencyCheckDriftRepairAndSubagentProbe", func(t *testing.T) {
		t.Parallel()
		for _, id := range pluginHarnesses {
			id := id
			t.Run(id, func(t *testing.T) {
				t.Parallel()
				repo, home, env := initTestGitRepo(t, minimalProjectTOML)
				capEntry, ok := LookupHarnessHookCapability(id)
				if !ok || capEntry.ConfigKind != "plugin" {
					t.Fatalf("expected plugin capability for %q, got %+v", id, capEntry)
				}
				opts := HarnessHookOptions{Harness: id, HomeDir: home, Env: env}

				// Dry-run does not write files.
				dry, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, DryRun: true, HomeDir: home, Env: env})
				if err != nil || !dry.OK || dry.Action != HarnessActionInstalled {
					t.Fatalf("[%s] dry-run install = (%+v, %v)", id, dry, err)
				}
				if _, serr := os.Lstat(dry.SettingsPath); !os.IsNotExist(serr) {
					t.Fatalf("[%s] dry-run created %s", id, dry.SettingsPath)
				}

				// Check before install -> missing.
				chkMissing, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || chkMissing.OK || chkMissing.Action != HarnessActionMissing {
					t.Fatalf("[%s] check missing = (%+v, %v)", id, chkMissing, err)
				}

				// Install -> installed with sentinel and exact canonical source.
				inst, err := InstallHarnessHooks(ctx, repo, opts)
				if err != nil || !inst.OK || inst.Action != HarnessActionInstalled {
					t.Fatalf("[%s] install = (%+v, %v)", id, inst, err)
				}
				raw, rerr := os.ReadFile(inst.SettingsPath)
				if rerr != nil {
					t.Fatalf("[%s] read plugin: %v", id, rerr)
				}
				if !strings.HasPrefix(string(raw), tsPluginManagedHookSentinel+"\n") {
					t.Fatalf("[%s] plugin missing leading sentinel", id)
				}
				if !HasInstalledSubagentSpawnHook(repo, home, env, "") {
					t.Fatalf("[%s] HasInstalledSubagentSpawnHook returned false after plugin install", id)
				}

				// Second install -> up_to_date.
				inst2, err := InstallHarnessHooks(ctx, repo, opts)
				if err != nil || !inst2.OK || inst2.Action != HarnessActionUpToDate {
					t.Fatalf("[%s] second install = (%+v, %v)", id, inst2, err)
				}

				// Check -> up_to_date.
				chkOK, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || !chkOK.OK || chkOK.Action != HarnessActionUpToDate {
					t.Fatalf("[%s] check up_to_date = (%+v, %v)", id, chkOK, err)
				}

				// Drift detected & repaired.
				writeTestFile(t, inst.SettingsPath, tsPluginManagedHookSentinel+"\n// drifted\n", 0o644)
				chkDrift, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || chkDrift.OK || chkDrift.Action != HarnessActionDrifted {
					t.Fatalf("[%s] check drifted = (%+v, %v)", id, chkDrift, err)
				}
				// MigrateAndRefreshRepoHarnessHooks detects drift on check and repairs on apply.
				chkActions, chkWarns := MigrateAndRefreshRepoHarnessHooks(ctx, repo, defaultGlobalConfig(), true, false)
				if len(chkWarns) != 0 || len(chkActions) != 1 || chkActions[0].Action != "drift" || chkActions[0].Harness != id {
					t.Fatalf("[%s] MigrateAndRefresh check = (%+v, %+v)", id, chkActions, chkWarns)
				}
				fixActions, fixWarns := MigrateAndRefreshRepoHarnessHooks(ctx, repo, defaultGlobalConfig(), false, false)
				if len(fixWarns) != 0 || len(fixActions) != 1 || fixActions[0].Action != "refreshed" || fixActions[0].Harness != id {
					t.Fatalf("[%s] MigrateAndRefresh apply = (%+v, %+v)", id, fixActions, fixWarns)
				}
				chkFixed, err := CheckHarnessHooks(ctx, repo, opts)
				if err != nil || !chkFixed.OK || chkFixed.Action != HarnessActionUpToDate {
					t.Fatalf("[%s] check after refresh = (%+v, %v)", id, chkFixed, err)
				}
			})
		}
	})

	t.Run("UnmanagedRefusalSymlinkRejectionAndCustomSettings", func(t *testing.T) {
		t.Parallel()
		for _, id := range pluginHarnesses {
			repo, home, env := initTestGitRepo(t, minimalProjectTOML)
			capEntry, _ := LookupHarnessHookCapability(id)
			pluginPath := filepath.Join(repo, filepath.FromSlash(capEntry.RepoPathRel))

			// Unmanaged file (missing sentinel) refused on install, dry-run, and skipped by refresh.
			writeTestFile(t, pluginPath, "export default function custom() {}\n", 0o644)
			if _, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, HomeDir: home, Env: env}); err == nil || !strings.Contains(err.Error(), "unmanaged") {
				t.Errorf("[%s] expected unmanaged refusal on install, got %v", id, err)
			}
			if _, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, DryRun: true, HomeDir: home, Env: env}); err == nil || !strings.Contains(err.Error(), "unmanaged") {
				t.Errorf("[%s] expected unmanaged refusal on dry-run, got %v", id, err)
			}
			chkUnmanaged, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, HomeDir: home, Env: env})
			if err != nil || chkUnmanaged.OK || chkUnmanaged.Action != HarnessActionDrifted {
				t.Errorf("[%s] check unmanaged = (%+v, %v), want drifted", id, chkUnmanaged, err)
			}
			actions, warns := MigrateAndRefreshRepoHarnessHooks(ctx, repo, defaultGlobalConfig(), false, false)
			if len(actions) != 0 || len(warns) != 0 {
				t.Errorf("[%s] MigrateAndRefresh should skip unmanaged plugin, got (%+v, %+v)", id, actions, warns)
			}

			// Custom --settings path works.
			customPath := filepath.Join(home, "custom-"+id+"-plugin.ts")
			cInst, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, SettingsPath: customPath, HomeDir: home, Env: env})
			if err != nil || !cInst.OK || cInst.SettingsPath != customPath {
				t.Errorf("[%s] custom settings install = (%+v, %v)", id, cInst, err)
			}
			cChk, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: id, SettingsPath: customPath, HomeDir: home, Env: env})
			if err != nil || !cChk.OK || cChk.Action != HarnessActionUpToDate {
				t.Errorf("[%s] custom settings check = (%+v, %v)", id, cChk, err)
			}

			// Symlink rejection.
			if runtime.GOOS != "windows" {
				symRepo, symHome, symEnv := initTestGitRepo(t, minimalProjectTOML)
				symPath := filepath.Join(symRepo, filepath.FromSlash(capEntry.RepoPathRel))
				if err := os.MkdirAll(filepath.Dir(symPath), 0o755); err != nil {
					t.Fatal(err)
				}
				realTarget := filepath.Join(symHome, "real-"+id+".ts")
				writeTestFile(t, realTarget, tsPluginManagedHookSentinel+"\n", 0o644)
				if err := os.Symlink(realTarget, symPath); err != nil {
					t.Fatal(err)
				}
				if _, err := InstallHarnessHooks(ctx, symRepo, HarnessHookOptions{Harness: id, HomeDir: symHome, Env: symEnv}); err == nil || !strings.Contains(err.Error(), "symlink") {
					t.Errorf("[%s] expected symlink rejection on install, got %v", id, err)
				}
				if _, err := CheckHarnessHooks(ctx, symRepo, HarnessHookOptions{Harness: id, HomeDir: symHome, Env: symEnv}); err == nil || !strings.Contains(err.Error(), "symlink") {
					t.Errorf("[%s] expected symlink rejection on check, got %v", id, err)
				}
			}
		}
	})

	t.Run("UserLevelXDGRoutingForOpenCodeAmpAndDevin", func(t *testing.T) {
		t.Parallel()
		repo, home, baseEnv := initTestGitRepo(t, minimalProjectTOML)
		xdgConfig := filepath.Join(home, "custom-xdg-config")
		env := make(map[string]string, len(baseEnv)+1)
		for k, v := range baseEnv {
			env[k] = v
		}
		env["XDG_CONFIG_HOME"] = xdgConfig

		cases := []struct {
			harness    string
			wantSuffix string
		}{
			{"opencode", "/custom-xdg-config/opencode/plugins/maldrek.ts"},
			{"amp", "/custom-xdg-config/amp/plugins/maldrek.ts"},
			{"devin", "/custom-xdg-config/devin/hooks.v1.json"},
		}
		for _, tc := range cases {
			inst, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{
				Harness:   tc.harness,
				UserLevel: true,
				HomeDir:   home,
				Env:       env,
				Platform:  "linux",
			})
			if err != nil || !inst.OK {
				t.Fatalf("[%s] XDG user install = (%+v, %v)", tc.harness, inst, err)
			}
			if !strings.HasSuffix(filepath.ToSlash(inst.SettingsPath), tc.wantSuffix) {
				t.Errorf("[%s] XDG SettingsPath = %q, want suffix %q", tc.harness, inst.SettingsPath, tc.wantSuffix)
			}
			chk, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{
				Harness:   tc.harness,
				UserLevel: true,
				HomeDir:   home,
				Env:       env,
				Platform:  "linux",
			})
			if err != nil || !chk.OK || chk.Action != HarnessActionUpToDate {
				t.Fatalf("[%s] XDG user check = (%+v, %v)", tc.harness, chk, err)
			}
		}
	})

	t.Run("WindsurfAliasResolvesToDevinAndRetiredHarnessesFailClosed", func(t *testing.T) {
		t.Parallel()
		repo, home, env := initTestGitRepo(t, minimalProjectTOML)
		inst, err := InstallHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "windsurf", HomeDir: home, Env: env})
		if err != nil || !inst.OK || inst.Harness != "devin" || !strings.HasSuffix(filepath.ToSlash(inst.SettingsPath), "/.devin/hooks.v1.json") {
			t.Fatalf("InstallHarnessHooks(windsurf alias) = (%+v, %v), want devin/.devin/hooks.v1.json", inst, err)
		}
		chk, err := CheckHarnessHooks(ctx, repo, HarnessHookOptions{Harness: "windsurf", HomeDir: home, Env: env})
		if err != nil || !chk.OK || chk.Harness != "devin" || chk.Action != HarnessActionUpToDate {
			t.Fatalf("CheckHarnessHooks(windsurf alias) = (%+v, %v), want devin/up_to_date", chk, err)
		}
		for _, retired := range []string{"roo", "gemini"} {
			if _, err := validateHarnessCapability(retired); err == nil || !strings.Contains(strings.ToLower(err.Error()), "removed") {
				t.Errorf("validateHarnessCapability(%q) = %v, want retired error", retired, err)
			}
			if _, err := NormalizeHookFormat(retired); err == nil || !strings.Contains(strings.ToLower(err.Error()), "removed") {
				t.Errorf("NormalizeHookFormat(%q) = %v, want retired error", retired, err)
			}
		}
	})
}
