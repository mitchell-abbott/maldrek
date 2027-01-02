package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/hygiene"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

func formatHumanBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func (a *App) newCleanCommand() *cobra.Command {
	var (
		repoFlag     string
		cacheDirFlag string
		baseFlag     string
		stateFlag    bool
		cacheFlag    bool
		tempsFlag    bool
		tempPaths    []string
		common       dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "clean [repo]",
		Short: "Prune stale external state, tailored cache entries, and orphaned/managed temp artifacts.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && cmd.Flags().Changed("repo") {
				return a.emitUsageError("clean", fmt.Errorf("cannot specify both positional [repo] and --repo"), common.asJSON)
			}
			repoArg := resolveRepoArg(args)
			if cmd.Flags().Changed("repo") {
				if strings.TrimSpace(repoFlag) == "" {
					return a.emitUsageError("clean", fmt.Errorf("--repo must be non-empty"), common.asJSON)
				}
				repoArg = repoFlag
			}

			homeDir, repo, err := a.resolveHomeAndRepoFromArg(repoArg, common.home)
			if err != nil {
				return a.emitError("clean", err, common.asJSON)
			}

			res, err := hygiene.Clean(cmd.Context(), repo, hygiene.CleanOptions{
				BaseRef:          strings.TrimSpace(baseFlag),
				State:            stateFlag,
				Cache:            cacheFlag,
				Temps:            tempsFlag,
				TempPaths:        tempPaths,
				DryRun:           common.dryRun,
				HomeDir:          homeDir,
				Env:              a.envMap(),
				CacheDirOverride: strings.TrimSpace(cacheDirFlag),
			})
			if err != nil {
				return a.emitError("clean", err, common.asJSON)
			}

			red := res.RedactedCopy()
			if common.asJSON {
				return a.emitCommandJSON("clean", red)
			}

			printTable(a.Stdout, formatCleanRows(red))
			return nil
		},
	}

	cmd.Flags().StringVar(&repoFlag, "repo", "", "Repository root path (alternative to positional [repo]).")
	cmd.Flags().StringVar(&cacheDirFlag, "cache-dir", "", "Override tailored-specialist cache root directory.")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref for determining stale state artifacts.")
	cmd.Flags().BoolVar(&stateFlag, "state", false, "Prune stale external per-repo state (sweeps, specs, workflow, compaction).")
	cmd.Flags().BoolVar(&cacheFlag, "cache", false, "Prune stale/invalid tailored-specialist cache entries.")
	cmd.Flags().BoolVar(&tempsFlag, "temps", false, "Prune orphaned/managed temp artifacts.")
	cmd.Flags().StringArrayVar(&tempPaths, "temp-path", nil, "Explicit temp file or directory path to remove after validation (repeatable).")
	common.bind(cmd.Flags(), "Preview cleanup actions without deleting any files.", "Output cleanup result as JSON.")
	return cmd
}

func formatCleanRows(res hygiene.CleanResult) [][3]string {
	if res.Mode == config.ModeExcluded {
		return [][3]string{
			{"INFO", "clean", "excluded by user config (projectless.exclude_paths)"},
		}
	}

	modeDetail := fmt.Sprintf("mode=%s dry_run=%t", res.Mode, res.DryRun)
	if res.SkippedActiveFreeze {
		modeDetail += " skipped_active_freeze=true"
	}
	rows := [][3]string{
		{"PASS", "clean", modeDetail},
	}
	if res.SkippedActiveFreeze {
		rows = append(rows, [3]string{"WARN", "freeze", "active sweep freeze detected; state cleanup skipped"})
	}

	formatScope := func(name string, s hygiene.CleanScopeResult) {
		if !s.Enabled {
			return
		}
		detail := fmt.Sprintf("pruned=%d freed=%s", s.Pruned, formatHumanBytes(s.FreedBytes))
		if len(s.Skipped) > 0 {
			detail += fmt.Sprintf(" skipped=%d", len(s.Skipped))
		}
		status := "PASS"
		if len(s.Skipped) > 0 && s.Pruned == 0 {
			status = "INFO"
		}
		rows = append(rows, [3]string{status, name, detail})
	}

	formatScope("state", res.State)
	formatScope("cache", res.Cache)
	formatScope("temps", res.Temps)

	rows = append(rows, [3]string{
		"INFO",
		"total",
		fmt.Sprintf("pruned=%d freed=%s", res.TotalPruned, formatHumanBytes(res.TotalFreedBytes)),
	})
	for _, w := range res.Warnings {
		rows = append(rows, [3]string{"WARN", "warning", prescreens.RedactSecretsInText(w)})
	}
	return rows
}
