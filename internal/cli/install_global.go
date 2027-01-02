package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

type installGlobalJSONPayload struct {
	OK        bool                      `json:"ok"`
	Mode      string                    `json:"mode"`
	DryRun    bool                      `json:"dry_run"`
	Uninstall bool                      `json:"uninstall"`
	Actions   []installer.InstallAction `json:"actions"`
}

func (a *App) newInstallGlobalCommand() *cobra.Command {
	var (
		kitRoot         string
		homeFlag        string
		harnessesFlag   []string
		installAll      bool
		mode            string
		withGlobalRules bool
		noHooks         bool
		uninstall       bool
		dryRun          bool
		asJSON          bool
	)

	cmd := &cobra.Command{
		Use:   "install-global",
		Short: "Install or uninstall maldrek globally across coding harnesses.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			flags := cmd.Flags()
			if installAll && flags.Changed("harnesses") {
				return a.emitError("install-global", fmt.Errorf("cannot combine --all with --harnesses"), asJSON)
			}
			if mode != "auto" && mode != "symlink" && mode != "copy" {
				return a.emitError("install-global", fmt.Errorf("mode must be 'auto', 'symlink', or 'copy' (got %q)", prescreens.RedactSecretsInText(mode)), asJSON)
			}

			var harnessesList []string
			if flags.Changed("harnesses") {
				harnessesList = flattenCSV(harnessesFlag)
			}

			var healActions []installer.InstallAction
			if !uninstall {
				repoRoot := ""
				if !flags.Changed("home") && strings.TrimSpace(homeFlag) == "" {
					if wd, wdErr := os.Getwd(); wdErr == nil && wd != "" {
						repoRoot = gitutil.ResolveGitControlDirsPureFS(wd).GitRoot
					}
				}
				healReport, herr := hooks.HealLegacyUserInstallation(cmd.Context(), hooks.LegacyHealOptions{
					HomeDir:  homeFlag,
					RepoRoot: repoRoot,
					Env:      a.envMap(),
					DryRun:   dryRun,
				})
				if herr != nil {
					return a.emitError("install-global", herr, asJSON)
				}
				if healReport != nil {
					for _, ha := range healReport.Actions {
						harnessName := ha.Harness
						if harnessName == "" {
							harnessName = "legacy"
						}
						target := ha.Target
						if target == "" {
							target = ha.Source
						}
						detail := ha.Detail
						if detail == "" {
							detail = ha.Category
						}
						healActions = append(healActions, installer.InstallAction{
							Harness: harnessName,
							Action:  "legacy_heal:" + ha.Action,
							Target:  prescreens.RedactSecretsInText(target),
							Detail:  prescreens.RedactSecretsInText(detail),
						})
					}
				}
				if migRes, merr := config.MigrateUserConfigOnUpgrade(a.resolveOpts(homeFlag), dryRun); merr == nil && migRes != nil {
					if migRes.Action == "updated" || migRes.Action == "would-update" {
						healActions = append(healActions, installer.InstallAction{
							Harness: "config",
							Action:  "user_config:" + migRes.Action,
							Target:  prescreens.RedactSecretsInText(migRes.Path),
							Detail:  prescreens.RedactSecretsInText(migRes.Detail),
						})
					}
				}
			}

			actions, err := installer.InstallGlobal(cmd.Context(), installer.InstallGlobalOptions{
				KitRoot:         kitRoot,
				HomeDir:         homeFlag,
				Env:             a.envMap(),
				Harnesses:       harnessesList,
				Mode:            mode,
				WithGlobalRules: withGlobalRules,
				Uninstall:       uninstall,
				DryRun:          dryRun,
				InstallAll:      installAll,
			})
			if err != nil {
				return a.emitError("install-global", err, asJSON)
			}

			if !uninstall {
				if !noHooks {
					hookActions, herr := a.installGlobalUserHooks(cmd.Context(), actions, homeFlag, dryRun)
					if herr != nil {
						return a.emitError("install-global", herr, asJSON)
					}
					actions = append(actions, hookActions...)
				} else {
					targetedAntigravity := false
					for _, act := range actions {
						actionLower := strings.ToLower(strings.TrimSpace(act.Action))
						if strings.EqualFold(strings.TrimSpace(act.Harness), hooks.HookFormatAntigravity) &&
							actionLower != "skip" && !strings.HasSuffix(actionLower, ":skip") {
							targetedAntigravity = true
							break
						}
					}
					if targetedAntigravity {
						resolvedHome, herr := a.resolveHomeFlag(homeFlag)
						if herr != nil {
							return a.emitError("install-global", herr, asJSON)
						}
						if resolvedHome == "" {
							rawHome := config.LookupEnvHome(a.envMap(), "")
							if rawHome == "" {
								if h, uerr := os.UserHomeDir(); uerr == nil {
									rawHome = h
								}
							}
							if rawHome != "" {
								if norm, nerr := fsutil.ResolveExistingPrefix(rawHome); nerr == nil {
									resolvedHome = norm
								} else {
									resolvedHome = filepath.Clean(rawHome)
								}
							}
						}
						pluginHooks := filepath.Join(resolvedHome, ".gemini", "config", "plugins", "maldrek", "hooks.json")
						_, statErr := os.Stat(pluginHooks)
						if dryRun || statErr == nil {
							deduplicated, userHooksPath, derr := hooks.DeduplicateAntigravityUserHooks(resolvedHome, a.envMap(), "", dryRun)
							if derr != nil {
								return a.emitError("install-global", derr, asJSON)
							}
							if deduplicated {
								detail := "removed duplicate maldrek-guard from user hooks.json (provided by Antigravity plugin hooks.json)"
								if dryRun {
									detail = "would remove duplicate maldrek-guard from user hooks.json (provided by Antigravity plugin hooks.json)"
								}
								actions = append(actions, installer.InstallAction{
									Harness: hooks.HookFormatAntigravity,
									Action:  "hooks:deduplicated",
									Target:  prescreens.RedactSecretsInText(userHooksPath),
									Detail:  prescreens.RedactSecretsInText(detail),
								})
							}
						}
					}
				}
			}
			if len(healActions) > 0 {
				actions = append(healActions, actions...)
			}

			if asJSON {
				if actions == nil {
					actions = []installer.InstallAction{}
				}
				return a.emitCommandJSON("install-global", installGlobalJSONPayload{
					OK:        true,
					Mode:      prescreens.RedactSecretsInText(mode),
					DryRun:    dryRun,
					Uninstall: uninstall,
					Actions:   actions,
				})
			}

			prefix := ""
			if dryRun {
				prefix = "[dry-run] "
			}
			rows := make([][3]string, len(actions))
			for i, act := range actions {
				status := "PASS"
				if strings.HasSuffix(act.Action, ":skip") || act.Action == "skip" {
					status = "INFO"
				}
				rows[i] = [3]string{
					status,
					fmt.Sprintf("%s:%s", sanitizeTableCell(act.Harness), sanitizeTableCell(act.Action)),
					fmt.Sprintf("%s%s (%s)", prefix, sanitizeTerminalPath(act.Target), sanitizeTableCell(act.Detail)),
				}
			}
			printTable(a.Stdout, rows)
			return nil
		},
	}

	cmd.Flags().StringVar(&kitRoot, "kit-root", "", "Path to maldrek repo root.")
	cmd.Flags().StringVar(&homeFlag, "home", "", "Override user home directory (useful for testing).")
	cmd.Flags().StringArrayVar(&harnessesFlag, "harnesses", nil, fmt.Sprintf("Target harnesses (%s).", strings.Join(config.ValidHarnesses, ", ")))
	cmd.Flags().BoolVar(&installAll, "all", false, "Install across all supported harnesses instead of only auto-detected ones.")
	cmd.Flags().StringVar(&mode, "mode", "auto", "Install mode (default: auto — copy from embedded assets or on Windows; symlink with copy fallback on macOS/Linux when --kit-root or MALDREK_ROOT is set).")
	cmd.Flags().BoolVar(&withGlobalRules, "with-global-rules", false, "Also upsert managed workflow rules into global harness rules files.")
	cmd.Flags().BoolVar(&noHooks, "no-hooks", false, "Skip installing user-level harness lifecycle hooks for detected/selected hook-capable harnesses.")
	cmd.Flags().BoolVar(&uninstall, "uninstall", false, "Remove maldrek's global plugin and workflow skills and strip managed workflow blocks from global harness rules files without touching other skills.")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print actions without writing.")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output install-global actions as JSON.")
	return cmd
}
