package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func (a *App) newSpecCommand() *cobra.Command {
	return newParentCommand(
		"spec",
		"Save, validate, inspect, or clear external zero-footprint per-branch Architect Specs.",
		a.newSpecSaveCommand(),
		a.newSpecValidateCommand(),
		a.newSpecShowCommand(),
		a.newSpecClearCommand(),
	)
}

func isGitExecFailure(ctx context.Context, res gitutil.RunResult, err error) bool {
	return ctx.Err() != nil || res.ExitCode < 0 || errors.Is(err, exec.ErrNotFound) || errors.Is(err, gitutil.ErrOutputTooLarge)
}

func resolveSpecBranch(ctx context.Context, repoRoot, explicitBranch string) (string, error) {
	if trimmed := strings.TrimSpace(explicitBranch); trimmed != "" {
		if err := sweepreceipt.ValidateBranchName(trimmed); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	topStr, topErr := gitutil.RepoRoot(ctx, repoRoot)
	if topErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(topErr, gitutil.ErrNotGitRepo) {
			return "", fmt.Errorf("not a git repository; pass --branch <name> to specify a branch explicitly")
		}
		return "", fmt.Errorf("failed to execute git rev-parse --show-toplevel: %w", topErr)
	}
	if strings.TrimSpace(topStr) == "" {
		return "", fmt.Errorf("not a git repository; pass --branch <name> to specify a branch explicitly")
	}
	if os.Getenv("GIT_DIR") == "" &&
		os.Getenv("GIT_WORK_TREE") == "" &&
		os.Getenv("GIT_COMMON_DIR") == "" &&
		os.Getenv("GIT_CEILING_DIRECTORIES") == "" {
		if _, pureBranch := gitutil.ResolveCurrentBranchPureFS(repoRoot); pureBranch != "" {
			if err := sweepreceipt.ValidateBranchName(pureBranch); err != nil {
				return "", err
			}
			return pureBranch, nil
		}
	}
	symRes, symErr := gitutil.RunGit(ctx, repoRoot, "symbolic-ref", "--quiet", "--short", "HEAD")
	if isGitExecFailure(ctx, symRes, symErr) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("failed to execute git symbolic-ref HEAD: %w", symErr)
	}
	if symErr == nil {
		if b := strings.TrimSpace(symRes.Stdout); b != "" {
			if err := sweepreceipt.ValidateBranchName(b); err != nil {
				return "", err
			}
			return b, nil
		}
	}
	headRes, headErr := gitutil.RunGit(ctx, repoRoot, "rev-parse", "--verify", "HEAD")
	if isGitExecFailure(ctx, headRes, headErr) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("failed to execute git rev-parse --verify HEAD: %w", headErr)
	}
	if headErr == nil {
		return "", fmt.Errorf("detached HEAD detected; pass --branch <name> to specify a branch explicitly")
	}
	return "", fmt.Errorf("unable to determine active git branch; pass --branch <name> to specify a branch explicitly")
}

func resolveSpecRepoContext(
	ctx context.Context,
	args []string,
	homeFlag string,
	branchFlag string,
	requireBranch bool,
) (homeDir, repo string, cfg *config.Config, branch string, err error) {
	homeDir, repo, err = resolveHomeAndRepo(args, homeFlag)
	if err != nil {
		return "", "", nil, "", err
	}
	cfg, err = config.Load(ctx, repo, config.LoadOptions{
		HomeDir: homeDir,
	})
	if err != nil {
		return "", "", nil, "", err
	}
	if cfg.Mode == config.ModeExcluded {
		return "", "", nil, "", fmt.Errorf("directory is excluded by user config (projectless.exclude_paths)")
	}
	if cfg.Mode == config.ModeGlobal {
		if gitRoot := gitutil.FindGitRootPureFS(repo); gitRoot != "" {
			repo = gitRoot
		}
	}
	if requireBranch {
		branch, err = resolveSpecBranch(ctx, repo, branchFlag)
		if err != nil {
			return "", "", nil, "", err
		}
	}
	return homeDir, repo, cfg, branch, nil
}

func ownerCheckinRow(required bool, reasons []string) [3]string {
	if required {
		return [3]string{
			"WARN",
			"owner_checkin",
			fmt.Sprintf("required: %s", strings.Join(reasons, "; ")),
		}
	}
	return [3]string{"INFO", "owner_checkin", "not required"}
}

func (a *App) newSpecSaveCommand() *cobra.Command {
	var (
		fileFlag      string
		branchFlag    string
		reasonFlag    string
		modelTierFlag string
		effortFlag    string
		agentIDFlag   string
		common        dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "save [repo]",
		Short: "Validate and save an Architect Spec to external per-branch state.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if !flags.Changed("file") || strings.TrimSpace(fileFlag) == "" {
				return a.emitUsageError("spec save", fmt.Errorf("--file is required and must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("spec save", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			homeDir, repo, cfg, branch, err := resolveSpecRepoContext(cmd.Context(), args, common.home, branchFlag, true)
			if err != nil {
				return a.emitError("spec save", err, common.asJSON)
			}

			expandedFile, err := config.ExpandUser(fileFlag)
			if err != nil {
				return a.emitError("spec save", err, common.asJSON)
			}
			rawMarkdown, err := sweepreceipt.ReadSpecFileBounded(expandedFile)
			if err != nil {
				return a.emitError("spec save", err, common.asJSON)
			}

			hooksActive := hooks.HasInstalledSubagentSpawnHook(repo, homeDir, nil, "")
			res, err := sweepreceipt.SaveBranchSpec(cmd.Context(), repo, cfg, branch, rawMarkdown, sweepreceipt.SaveSpecOptions{
				Reason:                   reasonFlag,
				ModelTier:                modelTierFlag,
				Effort:                   effortFlag,
				AgentID:                  agentIDFlag,
				DryRun:                   common.dryRun,
				SubagentSpawnHooksActive: &hooksActive,
				ResolveOpts:              config.ResolveOptions{HomeDir: homeDir},
			})
			if err != nil {
				return a.emitError("spec save", err, common.asJSON)
			}
			if !common.dryRun && res != nil && res.OK && cfg.Mode != config.ModeExcluded {
				syncCoordinatorLedgerBestEffort(cmd.Context(), repo, homeDir, hooks.CoordinatorSnapshotHints{
					Branch: res.Branch,
					Config: cfg,
				})
			}

			redacted := res.RedactedCopy()
			if common.asJSON {
				return a.emitCommandJSONStatus("spec save", redacted, redacted.OK)
			}

			prefix := ""
			if redacted.DryRun {
				prefix = "[dry-run] "
			}
			rows := [][3]string{
				{
					"PASS",
					"spec_save",
					fmt.Sprintf("%ssaved v%d for branch %s (%s mode)", prefix, redacted.Revision, redacted.Branch, redacted.Mode),
				},
				{"INFO", "spec_path", sanitizeTerminalPath(redacted.SpecPath)},
				{"INFO", "proposed_paths", fmt.Sprintf("%d path(s)", len(redacted.ProposedPaths))},
				ownerCheckinRow(redacted.OwnerCheckinRequired, redacted.OwnerCheckinReasons),
			}
			for _, w := range redacted.Warnings {
				rows = append(rows, [3]string{"WARN", "warning", w})
			}
			printTable(a.Stdout, rows)
			return statusExitError(redacted.OK)
		},
	}

	cmd.Flags().StringVar(&fileFlag, "file", "", "Path to the Architect Spec Markdown file to validate and save (required).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD or non-git directories).")
	cmd.Flags().StringVar(&reasonFlag, "reason", "", "Concise reason for this spec revision (recommended on v2+; required on v2+ in hookless fallback when specialists.architect_provenance=enforce and spawn_log.json is unavailable).")
	cmd.Flags().StringVar(&modelTierFlag, "model-tier", "", "Optional architect model tier used to author this spec (lightweight, standard, flagship, frontier, fallback).")
	cmd.Flags().StringVar(&effortFlag, "effort", "", "Optional architect reasoning effort used to author this spec (low, medium, high, xhigh, fallback).")
	cmd.Flags().StringVar(&agentIDFlag, "agent-id", "", "Authoring architect agent ID recorded in spec metadata (redacted; required in hookless fallback when specialists.architect_provenance=enforce and spawn_log.json is unavailable).")
	common.bind(cmd.Flags(), "Validate and preview spec save without writing files.", "Output spec save results as JSON.")
	return cmd
}

func (a *App) newSpecValidateCommand() *cobra.Command {
	var (
		fileFlag   string
		branchFlag string
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "validate [repo]",
		Short: "Read-only validation of an unsaved Architect Spec file or the active branch's saved spec.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if flags.Changed("file") && flags.Changed("branch") {
				return a.emitUsageError("spec validate", fmt.Errorf("--file and --branch are mutually exclusive"), common.asJSON)
			}
			if flags.Changed("file") && strings.TrimSpace(fileFlag) == "" {
				return a.emitUsageError("spec validate", fmt.Errorf("--file must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("spec validate", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			fromFile := flags.Changed("file")
			homeDir, repo, cfg, branch, err := resolveSpecRepoContext(cmd.Context(), args, common.home, branchFlag, !fromFile)
			if err != nil {
				return a.emitError("spec validate", err, common.asJSON)
			}

			var rawMarkdown string
			var valOpts sweepreceipt.ValidateSpecOptions
			if fromFile {
				expandedFile, expandErr := config.ExpandUser(fileFlag)
				if expandErr != nil {
					return a.emitError("spec validate", expandErr, common.asJSON)
				}
				rawMarkdown, err = sweepreceipt.ReadSpecFileBounded(expandedFile)
				if err != nil {
					return a.emitError("spec validate", err, common.asJSON)
				}
			} else {
				loaded, loadErr := sweepreceipt.LoadBranchSpec(repo, cfg.Mode, branch, config.ResolveOptions{HomeDir: homeDir})
				if loadErr != nil {
					return a.emitError("spec validate", loadErr, common.asJSON)
				}
				if !loaded.Exists {
					return a.emitError("spec validate", fmt.Errorf("no saved architect spec found for branch %q", prescreens.RedactSecretsInText(branch)), common.asJSON)
				}
				rawMarkdown = loaded.Content
				if loaded.Metadata != nil {
					valOpts.ModelTier = loaded.Metadata.AuthorModelTier
					valOpts.Effort = loaded.Metadata.AuthorEffort
				}
				valOpts.Harness = sweepreceipt.ResolveSpecHarnessScope(repo, cfg.Mode, config.ResolveOptions{HomeDir: homeDir})
			}

			valRes, err := sweepreceipt.ValidateArchitectSpec(repo, cfg, rawMarkdown, valOpts)
			if err != nil {
				return a.emitError("spec validate", err, common.asJSON)
			}

			redacted := valRes.RedactedCopy()
			if common.asJSON {
				return a.emitCommandJSONStatus("spec validate", redacted, redacted.OK)
			}

			status := "PASS"
			detail := fmt.Sprintf("valid (%d proposed path(s))", len(redacted.ProposedPaths))
			if !redacted.OK {
				status = "FAIL"
				detail = fmt.Sprintf("validation failed (%d error(s))", len(redacted.Errors))
			}
			rows := [][3]string{
				{status, "spec_validate", detail},
				ownerCheckinRow(redacted.OwnerCheckinRequired, redacted.OwnerCheckinReasons),
			}
			for _, e := range redacted.Errors {
				rows = append(rows, [3]string{"FAIL", "error", e})
			}
			for _, w := range redacted.Warnings {
				rows = append(rows, [3]string{"WARN", "warning", w})
			}
			printTable(a.Stdout, rows)
			return statusExitError(redacted.OK)
		},
	}

	cmd.Flags().StringVar(&fileFlag, "file", "", "Optional path to an unsaved Architect Spec Markdown file to validate (mutually exclusive with --branch).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name when validating the active saved spec (mutually exclusive with --file; required on detached HEAD or non-git directories).")
	common.bind(cmd.Flags(), "Output spec validation results as JSON.")
	return cmd
}

func (a *App) newSpecShowCommand() *cobra.Command {
	var (
		branchFlag string
		metaOnly   bool
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "show [repo]",
		Short: "Show metadata, revision history, and Markdown body of the active branch's saved Architect Spec.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("spec show", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			homeDir, repo, cfg, branch, err := resolveSpecRepoContext(cmd.Context(), args, common.home, branchFlag, true)
			if err != nil {
				return a.emitError("spec show", err, common.asJSON)
			}

			res, err := sweepreceipt.LoadBranchSpec(repo, cfg.Mode, branch, config.ResolveOptions{HomeDir: homeDir})
			if err != nil {
				return a.emitError("spec show", err, common.asJSON)
			}

			redacted := res.RedactedCopy()
			if metaOnly {
				redacted.Content = ""
			}
			if common.asJSON {
				return a.emitCommandJSON("spec show", redacted)
			}

			if !redacted.Exists {
				printTable(a.Stdout, [][3]string{
					{"INFO", "spec_show", fmt.Sprintf("no saved architect spec for branch %s", redacted.Branch)},
				})
				return nil
			}

			rows := [][3]string{
				{"INFO", "branch", redacted.Branch},
				{"INFO", "spec_path", sanitizeTerminalPath(redacted.SpecPath)},
			}
			if redacted.Metadata != nil {
				m := redacted.Metadata
				rows = append(rows,
					[3]string{"INFO", "revision", fmt.Sprintf("v%d (updated %s)", m.Revision, m.UpdatedAt)},
					[3]string{"INFO", "spec_sha256", shortSHA(m.SpecSHA256)},
				)
				if m.AuthorAgentID != "" {
					rows = append(rows, [3]string{"INFO", "author_agent_id", m.AuthorAgentID})
				}
				if m.AuthorModelTier != "" || m.AuthorEffort != "" {
					tierEffort := m.AuthorModelTier
					if m.AuthorEffort != "" {
						if tierEffort != "" {
							tierEffort += "/" + m.AuthorEffort
						} else {
							tierEffort = m.AuthorEffort
						}
					}
					rows = append(rows, [3]string{"INFO", "author_model", tierEffort})
				}
				rows = append(rows, ownerCheckinRow(m.OwnerCheckinRequired, m.OwnerCheckinReasons))
				for _, rev := range m.Revisions {
					revDetail := fmt.Sprintf("v%d @ %s (%s)", rev.Revision, rev.UpdatedAt, shortSHA(rev.SpecSHA256))
					if rev.AuthorAgentID != "" {
						revDetail += " [author_agent_id=" + rev.AuthorAgentID + "]"
					}
					if rev.Reason != "" {
						revDetail += " — " + rev.Reason
					}
					rows = append(rows, [3]string{"INFO", "history", revDetail})
				}
			}
			printTable(a.Stdout, rows)
			if !metaOnly && redacted.Content != "" {
				fmt.Fprintln(a.Stdout)
				fmt.Fprintln(a.Stdout, prescreens.RedactSecretsInText(sanitizeMultilineTerminalText(prescreens.RedactSecretsInText(redacted.Content))))
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD or non-git directories).")
	cmd.Flags().BoolVar(&metaOnly, "meta-only", false, "Display only metadata and revision history without the Markdown body.")
	common.bind(cmd.Flags(), "Output saved Architect Spec metadata and content as JSON.")
	return cmd
}

func (a *App) newSpecClearCommand() *cobra.Command {
	var (
		branchFlag string
		clearAll   bool
		common     dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "clear [repo]",
		Short: "Remove external Architect Spec files for the active/named branch or all branches in the repo.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if flags.Changed("branch") && clearAll {
				return a.emitUsageError("spec clear", fmt.Errorf("cannot combine --branch with --all"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("spec clear", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			homeDir, repo, cfg, branch, err := resolveSpecRepoContext(cmd.Context(), args, common.home, branchFlag, !clearAll)
			if err != nil {
				return a.emitError("spec clear", err, common.asJSON)
			}

			res, err := sweepreceipt.ClearBranchSpec(cmd.Context(), repo, cfg.Mode, branch, clearAll, common.dryRun, config.ResolveOptions{
				HomeDir: homeDir,
			})
			if err != nil {
				return a.emitError("spec clear", err, common.asJSON)
			}
			if !common.dryRun && !clearAll && res != nil && res.OK && cfg.Mode != config.ModeExcluded {
				syncCoordinatorLedgerBestEffort(cmd.Context(), repo, homeDir, hooks.CoordinatorSnapshotHints{
					Branch: branch,
					Config: cfg,
				})
			}

			redacted := res.RedactedCopy()
			if common.asJSON {
				return a.emitCommandJSONStatus("spec clear", redacted, redacted.OK)
			}

			prefix := ""
			if redacted.DryRun {
				prefix = "[dry-run] "
			}
			detail := fmt.Sprintf("%sremoved %d file(s)", prefix, redacted.RemovedCount)
			if redacted.RemovedCount == 0 {
				detail = fmt.Sprintf("%salready absent (0 files removed)", prefix)
			}
			rows := [][3]string{
				{"PASS", "spec_clear", detail},
			}
			for _, p := range redacted.RemovedPaths {
				rows = append(rows, [3]string{"INFO", "removed", sanitizeTerminalPath(p)})
			}
			printTable(a.Stdout, rows)
			return statusExitError(redacted.OK)
		},
	}

	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name to clear (mutually exclusive with --all).")
	cmd.Flags().BoolVar(&clearAll, "all", false, "Clear all saved Architect Specs for this repository (mutually exclusive with --branch).")
	common.bind(cmd.Flags(), "Preview spec files that would be removed without deleting them.", "Output spec clear results as JSON.")
	return cmd
}
