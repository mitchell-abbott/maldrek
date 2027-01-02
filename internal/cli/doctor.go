package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/doctor"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/hygiene"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

type doctorCLIJSONPayload struct {
	OK     bool                 `json:"ok"`
	Repo   string               `json:"repo"`
	Checks []checks.CheckResult `json:"checks"`
}

func (a *App) newDoctorCommand() *cobra.Command {
	var (
		kitRootFlag             string
		cacheDirFlag            string
		minFreeDiskGB           float64
		allowMissingSpecialists bool
		common                  homeJSONFlags
	)

	cmd := a.newRepoHomeCommand(
		"doctor [repo]",
		"Run environment, kit manifest, global install, repo sync, git, and test checks.",
		"doctor",
		&common,
		func(cmd *cobra.Command, homeDir, repo string) error {
			kitRoot, err := a.resolvePathFlag(kitRootFlag)
			if err != nil {
				return a.emitError("doctor", err, common.asJSON)
			}

			updateChecker := a.UpdateChecker
			if updateChecker == nil {
				updateChecker = doctorUpdateCheck
			}
			opts := doctor.DoctorOptions{
				HomeDir:                 homeDir,
				Env:                     a.envMap(),
				KitRoot:                 kitRoot,
				AllowMissingSpecialists: allowMissingSpecialists,
				CacheDirOverride:        strings.TrimSpace(cacheDirFlag),
				WorkflowChecker:         doctorWorkflowCheck,
				StateDiskUsageChecker:   doctorStateDiskUsageCheck,
				UpdateChecker:           updateChecker,
				LegacyHooksChecker:      doctorLegacyHooksCheck,
			}
			applyChangedFlag(cmd.Flags(), "min-free-disk-gb", minFreeDiskGB, &opts.MinFreeGB)

			report, err := doctor.RunDoctor(cmd.Context(), repo, opts)
			if err != nil {
				return a.emitError("doctor", err, common.asJSON)
			}

			redacted := report.RedactedCopy()
			results := redacted.Checks
			ok := redacted.OK && !doctor.HasFailures(results)

			if common.asJSON {
				return a.emitCommandJSONStatus("doctor", doctorCLIJSONPayload{
					OK:     ok,
					Repo:   prescreens.RedactSecretsInText(repo),
					Checks: results,
				}, ok)
			}

			printTable(a.Stdout, redactedCheckRows(results, 0))
			return statusExitError(ok)
		},
	)

	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "min-free-gb" {
			return pflag.NormalizedName("min-free-disk-gb")
		}
		return pflag.NormalizedName(name)
	})

	cmd.Flags().StringVar(&kitRootFlag, "kit-root", "", "Optional explicit maldrek root directory.")
	cmd.Flags().StringVar(&cacheDirFlag, "cache-dir", "", "Override tailored-specialist cache root directory.")
	cmd.Flags().Float64Var(&minFreeDiskGB, "min-free-disk-gb", 0, "Override configured hygiene.min_free_disk_gb threshold (0 disables; alias: --min-free-gb).")
	cmd.Flags().BoolVar(
		&allowMissingSpecialists,
		"allow-missing-specialists",
		false,
		"Downgrade missing user-level specialist skills from FAIL to WARN when require_specialist_skills = true (useful for headless CI runners).",
	)
	common.bind(cmd.Flags(), "Output doctor diagnostics as JSON.")
	return cmd
}

func doctorWorkflowCheck(ctx context.Context, repoRoot string, cfg *config.Config, opts doctor.DoctorOptions) checks.CheckResult {
	res, err := sweepreceipt.ReadBranchWorkflow(ctx, repoRoot, sweepreceipt.WorkflowOptions{
		HomeDir:  opts.HomeDir,
		Config:   cfg,
		Env:      opts.Env,
		Platform: opts.Platform,
	}, false)
	if err != nil {
		var werr *sweepreceipt.WorkflowError
		if errors.As(err, &werr) && werr.Code == sweepreceipt.ErrCodeWorkflowDetachedHead {
			return checks.CheckResult{
				Name:   "workflow",
				Status: checks.StatusWarn,
				Detail: prescreens.RedactSecretsInText(werr.Msg),
			}
		}
		return checks.CheckResult{
			Name:   "workflow",
			Status: checks.StatusFail,
			Detail: prescreens.RedactSecretsInText(err.Error()),
		}
	}
	if res == nil || !res.Exists || res.State == nil {
		return checks.CheckResult{
			Name:   "workflow",
			Status: checks.StatusPass,
			Detail: "no active branch workflow",
		}
	}
	if res.DriftDetected {
		return checks.CheckResult{
			Name:   "workflow",
			Status: checks.StatusWarn,
			Detail: prescreens.RedactSecretsInText(fmt.Sprintf(
				"phase=%s commit_status=%s drift=%s",
				res.State.Phase,
				res.State.CommitStatus,
				res.DriftReason,
			)),
		}
	}
	return checks.CheckResult{
		Name:   "workflow",
		Status: checks.StatusPass,
		Detail: prescreens.RedactSecretsInText(fmt.Sprintf(
			"phase=%s commit_status=%s plan_mode=%s",
			res.State.Phase,
			res.State.CommitStatus,
			res.State.PlanMode,
		)),
	}
}

func doctorStateDiskUsageCheck(ctx context.Context, repoRoot string, cfg *config.Config, opts doctor.DoctorOptions) checks.CheckResult {
	var nowFn func() time.Time
	if opts.Now != nil {
		fixed := *opts.Now
		nowFn = func() time.Time { return fixed }
	}
	rep, err := hygiene.InspectStateDiskUsage(ctx, repoRoot, hygiene.CleanOptions{
		HomeDir:          opts.HomeDir,
		CacheDirOverride: opts.CacheDirOverride,
		Config:           cfg,
		Env:              opts.Env,
		Platform:         opts.Platform,
		Now:              nowFn,
	})
	if err != nil {
		return checks.CheckResult{
			Name:   "state_disk_usage",
			Status: checks.StatusWarn,
			Detail: prescreens.RedactSecretsInText(err.Error()),
		}
	}
	if rep == nil {
		return checks.CheckResult{
			Name:   "state_disk_usage",
			Status: checks.StatusPass,
			Detail: "total=0 B (sweeps=0 B, specs=0 B, workflow=0 B, compaction=0 B, cache=0 B)",
		}
	}
	detail := fmt.Sprintf(
		"total=%s (sweeps=%s, specs=%s, workflow=%s, compaction=%s, cache=%s)",
		formatHumanBytes(rep.TotalBytes),
		formatHumanBytes(rep.SweepsBytes),
		formatHumanBytes(rep.SpecsBytes),
		formatHumanBytes(rep.WorkflowBytes),
		formatHumanBytes(rep.CompactionBytes),
		formatHumanBytes(rep.CacheBytes),
	)
	if rep.Truncated {
		detail += ", truncated"
	}
	if rep.PrunableCount > 0 {
		detail += fmt.Sprintf(
			"; %d prunable item(s) (%s) — run 'maldrek clean --dry-run'",
			rep.PrunableCount,
			formatHumanBytes(rep.PrunableBytes),
		)
		return checks.CheckResult{
			Name:   "state_disk_usage",
			Status: checks.StatusWarn,
			Detail: prescreens.RedactSecretsInText(detail),
		}
	}
	return checks.CheckResult{
		Name:   "state_disk_usage",
		Status: checks.StatusPass,
		Detail: prescreens.RedactSecretsInText(detail),
	}
}

func doctorUpdateCheck(ctx context.Context, cfg *config.Config, opts doctor.DoctorOptions) (checks.CheckResult, bool) {
	res := hygiene.CheckUpdate(ctx, hygiene.UpdateCheckOptions{
		Config:   cfg,
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	})
	if !res.UpdateAvailable {
		return checks.CheckResult{}, false
	}
	cur := strings.TrimPrefix(strings.TrimSpace(res.CurrentVersion), "v")
	latest := strings.TrimPrefix(strings.TrimSpace(res.LatestVersion), "v")
	detail := fmt.Sprintf("v%s -> v%s available", cur, latest)
	if u := strings.TrimSpace(res.ReleaseURL); u != "" {
		detail += fmt.Sprintf(" (%s)", u)
	}
	if cmd := strings.TrimSpace(res.UpgradeCommand); cmd != "" {
		detail += fmt.Sprintf(" — upgrade via `%s`", cmd)
	}
	return checks.CheckResult{
		Name:   "update_available",
		Status: checks.StatusWarn,
		Detail: prescreens.RedactSecretsInText(detail),
	}, true
}

func doctorLegacyHooksCheck(ctx context.Context, repoRoot string, cfg *config.Config, opts doctor.DoctorOptions) doctor.LegacyHooksAudit {
	var audit doctor.LegacyHooksAudit
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return audit
	}
	audit.RepoItems = append(audit.RepoItems, hooks.InspectLegacyRepoHarnessHooks(repoRoot)...)
	if gitHooks, hasLegacy := hooks.HasLegacyGitHooksWithContext(ctx, repoRoot); hasLegacy {
		for _, h := range gitHooks {
			if !strings.Contains(h, "/") && !strings.HasPrefix(h, ".git/") {
				h = ".git/hooks/" + h
			}
			audit.RepoItems = append(audit.RepoItems, h)
		}
	}
	healOpts := hooks.LegacyHealOptions{
		HomeDir:  opts.HomeDir,
		RepoRoot: repoRoot,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	if hooks.HasLegacyUserArtifacts(healOpts) {
		audit.UserItems = append(audit.UserItems, "legacy user installation artifacts")
	}
	if ok, pluginPath := hooks.HasLegacyClaudeMarketplacePlugin(healOpts); ok {
		audit.ClaudePlugin = pluginPath
	}
	return audit
}
