package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
)

type syncActionJSON struct {
	Path     string `json:"path"`
	Action   string `json:"action"`
	ByteSize int    `json:"byte_size"`
}

type syncJSONPayload struct {
	OK                      bool                                  `json:"ok"`
	Repo                    string                                `json:"repo"`
	Check                   bool                                  `json:"check"`
	DryRun                  bool                                  `json:"dry_run"`
	Actions                 []syncActionJSON                      `json:"actions"`
	Errors                  []string                              `json:"errors"`
	HarnessesBackfill       *string                               `json:"harnesses_backfill,omitempty"`
	HarnessesBackfillDetail *string                               `json:"harnesses_backfill_detail,omitempty"`
	ConfigBackfill          *string                               `json:"config_backfill,omitempty"`
	ConfigBackfillDetail    *string                               `json:"config_backfill_detail,omitempty"`
	ConfigBackfillChanges   *[]string                             `json:"config_backfill_changes,omitempty"`
	CanonicalRules          *installer.CanonicalRulesResult       `json:"canonical_rules,omitempty"`
	LegacyMigrations        []installer.LegacyRepoMigrationAction `json:"legacy_migrations,omitempty"`
	Warnings                []string                              `json:"warnings,omitempty"`
}

func toSyncActionJSON(results []installer.FileSyncResult) []syncActionJSON {
	actions := make([]syncActionJSON, len(results))
	for i, res := range results {
		actions[i] = syncActionJSON{
			Path:     prescreens.RedactSecretsInText(res.RelPath),
			Action:   prescreens.RedactSecretsInText(res.Status),
			ByteSize: res.BytesSize,
		}
	}
	return actions
}

func appendSyncResultRows(rows [][3]string, prefix string, report *installer.SyncReport, failOnDrift bool) [][3]string {
	for _, res := range report.Results {
		status := "PASS"
		if res.Status == "error" || (failOnDrift && res.Status == "drift") {
			status = "FAIL"
		}
		rows = append(rows, [3]string{
			status,
			res.RelPath,
			fmt.Sprintf("%s%s (%d bytes)", prefix, res.Status, res.BytesSize),
		})
	}
	for _, errMsg := range report.Errors {
		rows = append(rows, [3]string{"FAIL", "error", errMsg})
	}
	return rows
}

func (a *App) newSyncCommand() *cobra.Command {
	var (
		check             bool
		backfillHarnesses bool
		backfillConfig    bool
		strictCanonical   bool
		common            dryRunJSONFlags
	)

	cmd := a.newRepoCommand(
		"sync [repo]",
		"Idempotently update managed workflow blocks across configured harness files.",
		"sync",
		&common.asJSON,
		func(cmd *cobra.Command, repo string) error {
			report, err := installer.SyncRepo(cmd.Context(), repo, installer.SyncOptions{
				Check:             check,
				DryRun:            common.dryRun,
				BackfillHarnesses: backfillHarnesses,
				BackfillConfig:    backfillConfig,
				StrictCanonical:   strictCanonical,
			})
			if err != nil {
				return a.emitError("sync", err, common.asJSON)
			}

			var syncWarnings []string
			loadedCfg, _ := config.Load(cmd.Context(), repo, config.LoadOptions{
				DisableLocal: true,
				DisableUser:  true,
				Env:          a.envMap(),
			})

			hasLegacyMigration := func(source, target string) bool {
				for _, existing := range report.LegacyMigrations {
					if existing.Source == source && existing.Target == target {
						return true
					}
				}
				return false
			}

			repoHookActions, repoHookWarnings := hooks.MigrateAndRefreshRepoHarnessHooks(
				cmd.Context(),
				repo,
				loadedCfg,
				check,
				common.dryRun,
			)
			for _, ha := range repoHookActions {
				if hasLegacyMigration(ha.Source, ha.Target) {
					continue
				}
				detail := ha.Detail
				if detail == "" {
					detail = "migrated/refreshed repo harness hooks"
				}
				report.LegacyMigrations = append(report.LegacyMigrations, installer.LegacyRepoMigrationAction{
					Source: ha.Source,
					Target: ha.Target,
					Action: ha.Action,
					Detail: detail,
				})
			}
			syncWarnings = append(syncWarnings, repoHookWarnings...)

			healActions, healWarnings := hooks.HealLegacyGitHooksWithOptions(cmd.Context(), repo, check, common.dryRun)
			for _, ha := range healActions {
				if ha.Category == "git_hook" && !hasLegacyMigration(ha.Source, ha.Target) {
					detail := ha.Detail
					if detail == "" {
						detail = "rewrote legacy managed git hook shim"
					}
					report.LegacyMigrations = append(report.LegacyMigrations, installer.LegacyRepoMigrationAction{
						Source: ha.Source,
						Target: ha.Target,
						Action: ha.Action,
						Detail: detail,
					})
				}
			}
			syncWarnings = append(syncWarnings, healWarnings...)

			if !check && loadedCfg != nil && loadedCfg.Specialists.Storage == string(skills.TailoredStorageRepo) {
				hasEntries, _ := skills.TailoredStoreHasEntries(skills.TailorStoreOptions{
					RepoRoot: repo,
					Config:   loadedCfg,
					Env:      a.envMap(),
				})
				if hasEntries {
					metaRes, metaErr := skills.SyncRepoSpecialistsMetadata(cmd.Context(), skills.SyncMetadataOptions{
						RepoRoot: repo,
						Config:   loadedCfg,
						Env:      a.envMap(),
						DryRun:   common.dryRun,
					})
					if metaErr != nil {
						syncWarnings = append(syncWarnings, fmt.Sprintf(
							"repo specialist metadata sync skipped due to validation issue (%v) — delegate to specialist-author to update body and generated_at, then run 'maldrek skills sync-metadata'",
							metaErr,
						))
					} else if metaRes != nil {
						action := "synced_metadata"
						detail := "synced repo specialist frontmatter metadata"
						if common.dryRun {
							action = "would_migrate"
							detail = "would sync repo specialist frontmatter metadata"
						}
						for _, updated := range metaRes.UpdatedFiles {
							if hasLegacyMigration(updated, updated) {
								continue
							}
							report.LegacyMigrations = append(report.LegacyMigrations, installer.LegacyRepoMigrationAction{
								Source: updated,
								Target: updated,
								Action: action,
								Detail: detail,
							})
						}
						syncWarnings = append(syncWarnings, metaRes.Warnings...)
					}
				}
			}

			if common.asJSON {
				payload := syncJSONPayload{
					OK:      report.OK(),
					Repo:    prescreens.RedactSecretsInText(repo),
					Check:   check,
					DryRun:  common.dryRun,
					Actions: toSyncActionJSON(report.Results),
					Errors:  prescreens.RedactStringSlice(report.Errors),
				}
				if report.HarnessesBackfill != nil {
					payload.HarnessesBackfill = prescreens.RedactStringPtr(report.HarnessesBackfill)
					detail := prescreens.RedactSecretsInText(report.HarnessesBackfillDetail)
					payload.HarnessesBackfillDetail = &detail
				}
				if report.ConfigBackfill != nil {
					payload.ConfigBackfill = prescreens.RedactStringPtr(report.ConfigBackfill)
					detail := prescreens.RedactSecretsInText(report.ConfigBackfillDetail)
					payload.ConfigBackfillDetail = &detail
					changes := prescreens.RedactStringSlice(report.ConfigBackfillChanges)
					payload.ConfigBackfillChanges = &changes
				}
				if report.CanonicalRules != nil {
					cr := report.CanonicalRules.RedactedCopy()
					payload.CanonicalRules = &cr
				}
				if len(report.LegacyMigrations) > 0 {
					migs := make([]installer.LegacyRepoMigrationAction, len(report.LegacyMigrations))
					for i, m := range report.LegacyMigrations {
						migs[i] = installer.LegacyRepoMigrationAction{
							Source: prescreens.RedactSecretsInText(m.Source),
							Target: prescreens.RedactSecretsInText(m.Target),
							Action: prescreens.RedactSecretsInText(m.Action),
							Detail: prescreens.RedactSecretsInText(m.Detail),
						}
					}
					payload.LegacyMigrations = migs
				}
				if len(syncWarnings) > 0 {
					payload.Warnings = prescreens.RedactStringSlice(syncWarnings)
				}
				return a.emitCommandJSONStatus("sync", payload, report.OK())
			}

			prefix := ""
			if common.dryRun {
				prefix = "[dry-run] "
			}
			extraCap := 3 + len(report.LegacyMigrations) + len(syncWarnings)
			if report.CanonicalRules != nil {
				extraCap += len(report.CanonicalRules.Violations)
			}
			rows := make([][3]string, 0, len(report.Results)+len(report.Errors)+extraCap)
			for _, m := range report.LegacyMigrations {
				status := "PASS"
				if m.Action == "drift" || m.Action == "warning" {
					status = "WARN"
				}
				label := m.Source
				if m.Target != "" && m.Target != m.Source {
					label = m.Source + " -> " + m.Target
				}
				rows = append(rows, [3]string{
					status,
					label,
					fmt.Sprintf("%s%s (%s)", prefix, m.Action, m.Detail),
				})
			}
			if report.HarnessesBackfill != nil {
				rows = append(rows, [3]string{
					"PASS",
					config.ConfigFilename,
					fmt.Sprintf("%s%s (%s)", prefix, *report.HarnessesBackfill, report.HarnessesBackfillDetail),
				})
			}
			if report.ConfigBackfill != nil {
				rows = append(rows, [3]string{
					"PASS",
					config.ConfigFilename,
					fmt.Sprintf("%s%s (%s)", prefix, *report.ConfigBackfill, report.ConfigBackfillDetail),
				})
			}
			rows = appendSyncResultRows(rows, prefix, report, true)
			if report.CanonicalRules != nil {
				cr := report.CanonicalRules.RedactedCopy()
				rows = append(rows, [3]string{cr.Status, "canonical_rules", cr.Detail})
				for _, v := range cr.Violations {
					rows = append(rows, [3]string{cr.Status, v.Path, v.Detail})
				}
			}
			for _, w := range syncWarnings {
				rows = append(rows, [3]string{"WARN", "warning", prescreens.RedactSecretsInText(w)})
			}
			printTable(a.Stdout, rows)
			return statusExitError(report.OK())
		},
	)

	cmd.Flags().BoolVar(&check, "check", false, "Report drift without writing and exit 1 if out of sync.")
	cmd.Flags().BoolVar(
		&backfillHarnesses,
		"backfill-harnesses",
		false,
		`Migrate a legacy default harnesses list in .maldrek.toml to "all" before syncing (preserves custom subsets).`,
	)
	cmd.Flags().BoolVar(
		&backfillConfig,
		"backfill-config",
		false,
		`Surgically backfill missing [maldrek.bar] audit defaults, [maldrek.specialists], and [maldrek.simplify] defaults, remove retired keys, and ensure the #:schema header in .maldrek.toml before syncing.`,
	)
	cmd.Flags().BoolVar(
		&strictCanonical,
		"strict-canonical",
		false,
		"Promote secondary harness rule duplication or oversized unmanaged prose from WARN to FAIL.",
	)
	common.bind(cmd.Flags(), "", "Output sync results as JSON.")
	return cmd
}
