package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/hygiene"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

const maxWorkflowPlanFileBytes int64 = 256 << 10 // 256 KiB

func (a *App) newWorkflowCommand() *cobra.Command {
	return newParentCommand(
		"workflow",
		"Manage deterministic per-branch workflow state (S0-S10, tasks, plans, and reconciliation).",
		a.newWorkflowInitCommand(),
		a.newWorkflowPlanCommand(),
		a.newWorkflowConfirmCommand(),
		a.newWorkflowStatusCommand(),
		a.newWorkflowAdvanceCommand(),
		a.newWorkflowTaskCommand(),
		a.newWorkflowResetCommand(),
	)
}

type workflowUsageError struct {
	err error
}

func (e workflowUsageError) Error() string { return e.err.Error() }
func (e workflowUsageError) Unwrap() error { return e.err }

func (a *App) emitWorkflowMutationResult(cmdName, rowAction string, res *sweepreceipt.WorkflowMutationResult, asJSON bool) error {
	if asJSON {
		return a.emitCommandJSONStatus(cmdName, res, res.OK)
	}
	printTable(a.Stdout, formatWorkflowMutationRows(rowAction, res))
	return statusExitError(res.OK)
}

func (a *App) syncWorkflowCoordinatorLedger(cmd *cobra.Command, repo, homeDir string, res *sweepreceipt.WorkflowMutationResult) {
	if res == nil || !res.OK || res.DryRun || res.Mode == config.ModeExcluded {
		return
	}
	baseRef := ""
	if res.State != nil {
		baseRef = res.State.BaseRef
	}
	a.syncCoordinatorLedgerBestEffort(cmd.Context(), repo, homeDir, hooks.CoordinatorSnapshotHints{
		Branch:  res.Branch,
		BaseRef: baseRef,
	})
}

func (a *App) resolveWorkflowPlanText(planFlag, planFileFlag string, planSet, planFileSet bool) (string, error) {
	if planSet && planFileSet {
		return "", workflowUsageError{err: fmt.Errorf("cannot combine --plan with --plan-file")}
	}
	if !planFileSet {
		return planFlag, nil
	}
	trimmed := strings.TrimSpace(planFileFlag)
	if trimmed == "" {
		return "", workflowUsageError{err: fmt.Errorf("--plan-file must be non-empty")}
	}
	expanded, err := config.ExpandUserWithEnv(trimmed, a.envMap(), "")
	if err != nil {
		return "", err
	}
	content, err := fsutil.ReadRegularUTF8Bounded(expanded, maxWorkflowPlanFileBytes)
	if err != nil {
		return "", fmt.Errorf("unable to read --plan-file %s: %w", prescreens.RedactSecretsInText(trimmed), err)
	}
	return content, nil
}

func parseWorkflowTaskFlag(raw string) (sweepreceipt.WorkflowTask, error) {
	parts := strings.SplitN(raw, ":", 4)
	if len(parts) != 4 {
		return sweepreceipt.WorkflowTask{}, fmt.Errorf("invalid --task %q (expected slot:id:domain:title)", prescreens.RedactSecretsInText(raw))
	}
	slot := strings.TrimSpace(parts[0])
	id := strings.TrimSpace(parts[1])
	domain := strings.TrimSpace(parts[2])
	title := strings.TrimSpace(parts[3])
	if slot == "" || id == "" || title == "" {
		return sweepreceipt.WorkflowTask{}, fmt.Errorf("invalid --task %q (slot, id, and title must be non-empty; domain may be empty)", prescreens.RedactSecretsInText(raw))
	}
	return sweepreceipt.WorkflowTask{
		Slot:   slot,
		ID:     id,
		Domain: domain,
		Title:  title,
	}, nil
}

func formatWorkflowMutationRows(action string, res *sweepreceipt.WorkflowMutationResult) [][3]string {
	red := res.RedactedCopy()
	prefix := ""
	if red.DryRun {
		prefix = "[dry-run] "
	}
	detail := fmt.Sprintf("%s%s branch=%s", prefix, action, red.Branch)
	if red.State != nil {
		detail = fmt.Sprintf(
			"%s%s branch=%s phase=%s commit_status=%s plan_mode=%s",
			prefix,
			action,
			red.Branch,
			red.State.Phase,
			red.State.CommitStatus,
			red.State.PlanMode,
		)
	}
	rows := [][3]string{
		{"PASS", "workflow_" + action, detail},
	}
	if red.WorkflowPath != "" {
		rows = append(rows, [3]string{"INFO", "workflow_path", sanitizeTerminalPath(red.WorkflowPath)})
	}
	if red.DriftDetected && red.DriftReason != "" {
		rows = append(rows, [3]string{"WARN", "drift", red.DriftReason})
	}
	if red.NextRequiredStep != "" {
		rows = append(rows, [3]string{"INFO", "next", red.NextRequiredStep})
	}
	if red.Cleanup != nil {
		if red.Cleanup.Ran {
			detail := fmt.Sprintf("ran pruned=%d freed=%s", red.Cleanup.PrunedCount, formatHumanBytes(red.Cleanup.FreedBytes))
			if red.Cleanup.SkippedReason != "" {
				detail += " (" + red.Cleanup.SkippedReason + ")"
			}
			rows = append(rows, [3]string{
				"INFO",
				"cleanup",
				detail,
			})
		} else if red.Cleanup.SkippedReason == "" && len(red.Cleanup.Warnings) > 0 {
			rows = append(rows, [3]string{
				"WARN",
				"cleanup",
				"failed (see warnings)",
			})
		} else {
			detail := "skipped"
			if red.Cleanup.SkippedReason != "" {
				detail = fmt.Sprintf("skipped (%s)", red.Cleanup.SkippedReason)
			}
			rows = append(rows, [3]string{
				"INFO",
				"cleanup",
				detail,
			})
		}
	}
	for _, w := range red.Warnings {
		rows = append(rows, [3]string{"WARN", "warning", w})
	}
	return rows
}

func (a *App) newWorkflowInitCommand() *cobra.Command {
	var (
		modeFlag     string
		planFlag     string
		planFileFlag string
		baseFlag     string
		branchFlag   string
		taskFlags    []string
		common       dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "init [repo]",
		Short: "Initialize external per-branch workflow state in S1.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if !flags.Changed("mode") || strings.TrimSpace(modeFlag) == "" {
				return a.emitUsageError("workflow init", fmt.Errorf("--mode is required (detailed or discovery)"), common.asJSON)
			}
			planText, err := a.resolveWorkflowPlanText(planFlag, planFileFlag, flags.Changed("plan"), flags.Changed("plan-file"))
			if err != nil {
				var uerr workflowUsageError
				if errors.As(err, &uerr) {
					return a.emitUsageError("workflow init", err, common.asJSON)
				}
				return a.emitError("workflow init", err, common.asJSON)
			}
			tasks := make([]sweepreceipt.WorkflowTask, 0, len(taskFlags))
			for _, raw := range taskFlags {
				t, terr := parseWorkflowTaskFlag(raw)
				if terr != nil {
					return a.emitUsageError("workflow init", terr, common.asJSON)
				}
				tasks = append(tasks, t)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow init", err, common.asJSON)
			}
			res, err := sweepreceipt.InitBranchWorkflow(cmd.Context(), repo, sweepreceipt.InitWorkflowOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					BaseRef: baseFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
					DryRun:  common.dryRun,
				},
				PlanMode:    modeFlag,
				PlanSummary: planText,
				Tasks:       tasks,
			})
			if err != nil {
				return a.emitError("workflow init", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow init", "init", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&modeFlag, "mode", "", "Workflow plan mode (detailed or discovery; required).")
	cmd.Flags().StringVar(&planFlag, "plan", "", "Inline workflow plan summary text (mutually exclusive with --plan-file).")
	cmd.Flags().StringVar(&planFileFlag, "plan-file", "", "Path to a UTF-8 workflow plan file (mutually exclusive with --plan).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref for diff/tree tracking (default: configured git.default_branch).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	cmd.Flags().StringArrayVar(&taskFlags, "task", nil, "Initial task in slot:id:domain:title format (repeatable; domain may be empty).")
	common.bind(cmd.Flags(), "Preview workflow initialization without writing files.", "Output workflow init result as JSON.")
	return cmd
}

func (a *App) newWorkflowPlanCommand() *cobra.Command {
	var (
		modeFlag     string
		planFlag     string
		planFileFlag string
		baseFlag     string
		branchFlag   string
		common       dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "plan [repo]",
		Short: "Update the S1 workflow plan, promote discovery -> detailed, or retarget --base.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			hasBase := flags.Changed("base")
			if hasBase && strings.TrimSpace(baseFlag) == "" {
				return a.emitUsageError("workflow plan", fmt.Errorf("--base must be non-empty"), common.asJSON)
			}
			if !hasBase && (!flags.Changed("mode") || strings.TrimSpace(modeFlag) == "") {
				return a.emitUsageError("workflow plan", fmt.Errorf("--mode is required (detailed or discovery) unless --base is provided"), common.asJSON)
			}
			if flags.Changed("mode") && strings.TrimSpace(modeFlag) == "" {
				return a.emitUsageError("workflow plan", fmt.Errorf("--mode must be non-empty (detailed or discovery)"), common.asJSON)
			}
			planText, err := a.resolveWorkflowPlanText(planFlag, planFileFlag, flags.Changed("plan"), flags.Changed("plan-file"))
			if err != nil {
				var uerr workflowUsageError
				if errors.As(err, &uerr) {
					return a.emitUsageError("workflow plan", err, common.asJSON)
				}
				return a.emitError("workflow plan", err, common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow plan", err, common.asJSON)
			}
			res, err := sweepreceipt.SetBranchWorkflowPlan(cmd.Context(), repo, sweepreceipt.SetPlanOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					BaseRef: strings.TrimSpace(baseFlag),
					HomeDir: homeDir,
					Env:     a.envMap(),
					DryRun:  common.dryRun,
				},
				PlanMode:    modeFlag,
				PlanSummary: planText,
			})
			if err != nil {
				return a.emitError("workflow plan", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow plan", "plan", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&modeFlag, "mode", "", "Workflow plan mode (detailed or discovery; optional when --base is set).")
	cmd.Flags().StringVar(&planFlag, "plan", "", "Inline workflow plan summary text (mutually exclusive with --plan-file).")
	cmd.Flags().StringVar(&planFileFlag, "plan-file", "", "Path to a UTF-8 workflow plan file (mutually exclusive with --plan).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Retarget the locked workflow base git ref (non-DELIVERED phases only).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Preview workflow plan update without writing files.", "Output workflow plan result as JSON.")
	return cmd
}

func (a *App) newWorkflowConfirmCommand() *cobra.Command {
	var (
		ownerApproved bool
		noteFlag      string
		branchFlag    string
		common        homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "confirm [repo]",
		Short: "Record plan approval after chat sign-off and lock registered tasks (agent-runnable).",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow confirm", err, common.asJSON)
			}
			res, err := sweepreceipt.ConfirmBranchWorkflowPlan(cmd.Context(), repo, sweepreceipt.ConfirmPlanOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
				},
				OwnerApproved: ownerApproved,
				Note:          noteFlag,
			})
			if err != nil {
				return a.emitError("workflow confirm", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow confirm", "confirm", res, common.asJSON)
		},
	}

	cmd.Flags().BoolVar(&ownerApproved, "owner-approved", false, "Confirm explicit chat approval of the plan and registered tasks (run directly by the AI assistant after you approve in chat).")
	cmd.Flags().StringVar(&noteFlag, "note", "", "Optional approval note recorded in transition history.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Output workflow confirm result as JSON.")
	return cmd
}

func (a *App) newWorkflowStatusCommand() *cobra.Command {
	var (
		branchFlag string
		baseFlag   string
		reconcile  bool
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "status [repo]",
		Short: "Show current branch workflow phase, tasks, drift status, and effective workflow config.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow status", err, common.asJSON)
			}
			res, err := sweepreceipt.ReadBranchWorkflow(cmd.Context(), repo, sweepreceipt.WorkflowOptions{
				Branch:  branchFlag,
				BaseRef: baseFlag,
				HomeDir: homeDir,
				Env:     a.envMap(),
			}, reconcile)
			if err != nil {
				return a.emitError("workflow status", err, common.asJSON)
			}
			if common.asJSON {
				return a.emitCommandJSONStatus("workflow status", res, res.OK)
			}
			red := res.RedactedCopy()
			if red.Mode == config.ModeExcluded {
				printTable(a.Stdout, [][3]string{
					{"INFO", "workflow", "excluded by user config (projectless.exclude_paths)"},
				})
				return statusExitError(red.OK)
			}
			if !red.Exists || red.State == nil {
				rows := [][3]string{
					{"INFO", "workflow", fmt.Sprintf("no active branch workflow for %s (%s mode)", red.Branch, red.Mode)},
					{"INFO", "state_machine", red.EffectiveWorkflow.StateMachine},
					{"INFO", "next", red.NextRequiredStep},
				}
				printTable(a.Stdout, rows)
				return statusExitError(red.OK)
			}
			st := red.State
			rows := [][3]string{
				{"INFO", "branch", fmt.Sprintf("%s (%s mode)", red.Branch, red.Mode)},
				{"INFO", "phase", fmt.Sprintf("%s (commit_status=%s, round=%d)", st.Phase, st.CommitStatus, st.Round)},
				{"INFO", "plan", fmt.Sprintf("mode=%s confirmed=%t pending=%t impl_locked=%t", st.PlanMode, st.PlanConfirmed, st.PlanConfirmPending, st.ImplementationLocked)},
				{"INFO", "state_machine", fmt.Sprintf("%s (plan_confirmation=%s, sweep_gate=%s)", red.EffectiveWorkflow.StateMachine, red.EffectiveWorkflow.PlanConfirmation, red.EffectiveWorkflow.SweepGate)},
			}
			if red.WorkflowPath != "" {
				rows = append(rows, [3]string{"INFO", "workflow_path", sanitizeTerminalPath(red.WorkflowPath)})
			}
			if red.DriftDetected && red.DriftReason != "" {
				rows = append(rows, [3]string{"WARN", "drift", red.DriftReason})
			}
			for _, t := range st.Tasks {
				detail := fmt.Sprintf("slot=%s status=%s confirmed=%t", t.Slot, t.Status, t.OwnerConfirmed)
				if t.Domain != "" {
					detail += " domain=" + t.Domain
				}
				if t.Findings > 0 {
					detail += fmt.Sprintf(" findings=%d", t.Findings)
				}
				if t.Title != "" {
					detail += " — " + t.Title
				}
				rows = append(rows, [3]string{"INFO", "task:" + t.ID, detail})
			}
			rows = append(rows, [3]string{"INFO", "next", red.NextRequiredStep})
			for _, w := range red.Warnings {
				rows = append(rows, [3]string{"WARN", "warning", w})
			}
			printTable(a.Stdout, rows)
			return statusExitError(red.OK)
		},
	}

	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref for live drift reconciliation.")
	cmd.Flags().BoolVar(&reconcile, "reconcile", false, "Persist live Git drift reconciliation if detected.")
	common.bind(cmd.Flags(), "Output workflow status as JSON.")
	return cmd
}

func (a *App) newWorkflowAdvanceCommand() *cobra.Command {
	var (
		toFlag            string
		eventFlag         string
		reasonFlag        string
		architectRequired bool
		noClean           bool
		baseFlag          string
		branchFlag        string
		common            dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "advance [repo]",
		Short: "Execute a guarded workflow phase transition (S0-S10, S7A, S7B, S8B).",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("to") || strings.TrimSpace(toFlag) == "" {
				return a.emitUsageError("workflow advance", fmt.Errorf("--to is required"), common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow advance", err, common.asJSON)
			}
			res, err := sweepreceipt.AdvanceBranchWorkflow(cmd.Context(), repo, sweepreceipt.AdvanceWorkflowOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					BaseRef: baseFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
					DryRun:  common.dryRun,
				},
				ToPhase:           toFlag,
				Event:             eventFlag,
				Reason:            reasonFlag,
				ArchitectRequired: architectRequired,
				NoClean:           noClean,
				DeliveryCleaner: func(ctx context.Context, repoRoot string, cfg *config.Config, baseRef string) (*sweepreceipt.WorkflowCleanupSummary, error) {
					freezeRes, freezeErr := sweepreceipt.ReadFreezeState(ctx, repoRoot, sweepreceipt.FreezeOptions{
						HomeDir: homeDir,
						Env:     a.envMap(),
						Config:  cfg,
					})
					if freezeErr != nil {
						return &sweepreceipt.WorkflowCleanupSummary{
							Ran:           false,
							SkippedReason: "active_freeze",
							Warnings: []string{
								"unable to read sweep freeze lockfile; skipping post-delivery cleanup: " +
									prescreens.RedactSecretsInText(freezeErr.Error()),
							},
						}, nil
					}
					if freezeRes != nil && freezeRes.Active {
						return &sweepreceipt.WorkflowCleanupSummary{
							Ran:           false,
							SkippedReason: "active_freeze",
							Warnings:      []string{},
						}, nil
					}
					cleanRes, cleanErr := hygiene.Clean(ctx, repoRoot, hygiene.CleanOptions{
						BaseRef: baseRef,
						State:   true,
						Cache:   true,
						Temps:   true,
						DryRun:  false,
						HomeDir: homeDir,
						Env:     a.envMap(),
						Config:  cfg,
					})
					if cleanErr != nil {
						return nil, cleanErr
					}
					if cleanRes.SkippedActiveFreeze {
						return &sweepreceipt.WorkflowCleanupSummary{
							Ran:           cleanRes.TotalPruned > 0,
							SkippedReason: "active_freeze",
							PrunedCount:   cleanRes.TotalPruned,
							FreedBytes:    cleanRes.TotalFreedBytes,
							Warnings:      cleanRes.Warnings,
						}, nil
					}
					return &sweepreceipt.WorkflowCleanupSummary{
						Ran:         true,
						PrunedCount: cleanRes.TotalPruned,
						FreedBytes:  cleanRes.TotalFreedBytes,
						Warnings:    cleanRes.Warnings,
					}, nil
				},
			})
			if err != nil {
				return a.emitError("workflow advance", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow advance", "advance", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&toFlag, "to", "", "Target workflow phase (S0-S10, S7A, S7B, S8B; required).")
	cmd.Flags().StringVar(&eventFlag, "event", "", "Optional event label recorded in transition history.")
	cmd.Flags().StringVar(&reasonFlag, "reason", "", "Reason or summary for the transition.")
	cmd.Flags().BoolVar(&architectRequired, "architect-required", false, "Signal that triage/findings require an Architect spec revision (S7A -> S7B).")
	cmd.Flags().BoolVar(&noClean, "no-clean", false, "Skip automatic post-delivery hygiene cleanup when advancing to S10.")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref for live drift reconciliation.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Preview workflow transition without writing files.", "Output workflow advance result as JSON.")
	return cmd
}

func (a *App) newWorkflowTaskCommand() *cobra.Command {
	return newParentCommand(
		"task",
		"Add, record, or remove tracked pre_loop, in_loop, and post_loop workflow tasks.",
		a.newWorkflowTaskAddCommand(),
		a.newWorkflowTaskRecordCommand(),
		a.newWorkflowTaskRemoveCommand(),
	)
}

func (a *App) newWorkflowTaskAddCommand() *cobra.Command {
	var (
		idFlag     string
		slotFlag   string
		titleFlag  string
		domainFlag string
		branchFlag string
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "add [repo]",
		Short: "Add a tracked pre_loop, in_loop, or post_loop task to the active branch workflow.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(idFlag) == "" || strings.TrimSpace(slotFlag) == "" || strings.TrimSpace(titleFlag) == "" {
				return a.emitUsageError("workflow task add", fmt.Errorf("--id, --slot, and --title are required"), common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow task add", err, common.asJSON)
			}
			res, err := sweepreceipt.AddWorkflowTask(cmd.Context(), repo, sweepreceipt.AddTaskOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
				},
				Task: sweepreceipt.WorkflowTask{
					ID:     idFlag,
					Slot:   slotFlag,
					Title:  titleFlag,
					Domain: domainFlag,
				},
			})
			if err != nil {
				return a.emitError("workflow task add", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow task add", "task_add", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&idFlag, "id", "", "Task identifier (lowercase alphanumeric, '.', '_', '-'; required).")
	cmd.Flags().StringVar(&slotFlag, "slot", "", "Task slot (pre_loop, in_loop, or post_loop; required).")
	cmd.Flags().StringVar(&titleFlag, "title", "", "Human-readable task title (required).")
	cmd.Flags().StringVar(&domainFlag, "domain", "", "Optional specialist domain slug (required for spawn verification on in_loop tasks).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Output workflow task add result as JSON.")
	return cmd
}

func (a *App) newWorkflowTaskRecordCommand() *cobra.Command {
	var (
		idFlag            string
		statusFlag        string
		findingsFlag      int
		severityTallyFlag string
		agentIDFlag       string
		loadedSkillFlag   string
		noteFlag          string
		baseFlag          string
		branchFlag        string
		common            homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "record [repo]",
		Short: "Record a running, clean, or failed status for a tracked workflow task.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(idFlag) == "" || strings.TrimSpace(statusFlag) == "" {
				return a.emitUsageError("workflow task record", fmt.Errorf("--id and --status are required"), common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow task record", err, common.asJSON)
			}
			hookRepo := repo
			if cfg, cfgErr := config.Load(cmd.Context(), repo, a.loadOpts(homeDir)); cfgErr == nil && cfg.Mode == config.ModeGlobal {
				if gitRoot := gitutil.FindGitRootPureFS(repo); gitRoot != "" {
					hookRepo = gitRoot
				}
			}
			hooksActive := hooks.HasInstalledSubagentSpawnHook(hookRepo, homeDir, a.envMap(), "")
			res, err := sweepreceipt.RecordWorkflowTask(cmd.Context(), repo, sweepreceipt.RecordTaskOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:                   branchFlag,
					BaseRef:                  baseFlag,
					HomeDir:                  homeDir,
					Env:                      a.envMap(),
					SubagentSpawnHooksActive: &hooksActive,
				},
				TaskID:        idFlag,
				Status:        statusFlag,
				Findings:      findingsFlag,
				SeverityTally: severityTallyFlag,
				AgentID:       agentIDFlag,
				LoadedSkill:   loadedSkillFlag,
				Note:          noteFlag,
			})
			if err != nil {
				return a.emitError("workflow task record", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow task record", "task_record", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&idFlag, "id", "", "Task identifier to record (required).")
	cmd.Flags().StringVar(&statusFlag, "status", "", "Task status (running, clean, or failed; required).")
	cmd.Flags().IntVar(&findingsFlag, "findings", 0, "Number of findings recorded (must be 0 for clean).")
	cmd.Flags().StringVar(&severityTallyFlag, "severity-tally", "", "Optional C/H/M/L severity tally (e.g. 0/0/0/0).")
	cmd.Flags().StringVar(&agentIDFlag, "agent-id", "", "Agent ID that executed the task (required for in_loop domain tasks when not single-agent).")
	cmd.Flags().StringVar(&loadedSkillFlag, "loaded-skill", "", "Specialist skill cited during execution.")
	cmd.Flags().StringVar(&noteFlag, "note", "", "Optional short note about the recorded outcome.")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref for live drift reconciliation.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Output workflow task record result as JSON.")
	return cmd
}

func (a *App) newWorkflowTaskRemoveCommand() *cobra.Command {
	var (
		idFlag     string
		reasonFlag string
		branchFlag string
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "remove [repo]",
		Short: "Remove an unlocked workflow task (only S1 pre-confirm or S8B unconfirmed clean unless overridden).",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(idFlag) == "" || strings.TrimSpace(reasonFlag) == "" {
				return a.emitUsageError("workflow task remove", fmt.Errorf("--id and --reason are required"), common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow task remove", err, common.asJSON)
			}
			res, err := sweepreceipt.RemoveWorkflowTask(cmd.Context(), repo, sweepreceipt.RemoveTaskOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
				},
				TaskID: idFlag,
				Reason: reasonFlag,
			})
			if err != nil {
				return a.emitError("workflow task remove", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow task remove", "task_remove", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&idFlag, "id", "", "Task identifier to remove (required).")
	cmd.Flags().StringVar(&reasonFlag, "reason", "", "Required reason for removing the task.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Output workflow task remove result as JSON.")
	return cmd
}

func (a *App) newWorkflowResetCommand() *cobra.Command {
	var (
		reasonFlag string
		branchFlag string
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "reset [repo]",
		Short: "Remove external branch workflow state (owner-terminal-only).",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(reasonFlag) == "" {
				return a.emitUsageError("workflow reset", fmt.Errorf("--reason is required"), common.asJSON)
			}
			homeDir, repo, err := a.resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("workflow reset", err, common.asJSON)
			}
			res, err := sweepreceipt.ResetBranchWorkflow(cmd.Context(), repo, sweepreceipt.ResetWorkflowOptions{
				WorkflowOptions: sweepreceipt.WorkflowOptions{
					Branch:  branchFlag,
					HomeDir: homeDir,
					Env:     a.envMap(),
				},
				Reason: reasonFlag,
			})
			if err != nil {
				return a.emitError("workflow reset", err, common.asJSON)
			}
			a.syncWorkflowCoordinatorLedger(cmd, repo, homeDir, res)
			return a.emitWorkflowMutationResult("workflow reset", "reset", res, common.asJSON)
		},
	}

	cmd.Flags().StringVar(&reasonFlag, "reason", "", "Required reason for resetting the branch workflow.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD).")
	common.bind(cmd.Flags(), "Output workflow reset result as JSON.")
	return cmd
}
