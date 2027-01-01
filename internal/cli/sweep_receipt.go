package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func resolveOptionalRepoFlagOrArg(cmd *cobra.Command, args []string, repoFlag string) (string, error) {
	if cmd.Flags().Changed("repo") && len(args) > 0 {
		return "", fmt.Errorf("cannot specify both positional repo path and --repo")
	}
	if len(args) == 1 {
		return args[0], nil
	}
	return repoFlag, nil
}

func (a *App) resolveOptionalRepoAndHome(
	cmd *cobra.Command,
	args []string,
	repoFlag string,
	common homeJSONFlags,
	cmdName string,
) (homeDir, repo string, err error) {
	repoArg, err := resolveOptionalRepoFlagOrArg(cmd, args, repoFlag)
	if err != nil {
		return "", "", err
	}
	homeDir, repo, err = resolveHomeAndRepoFromArg(repoArg, common.home)
	if err != nil {
		return "", "", a.emitError(cmdName, err, common.asJSON)
	}
	return homeDir, repo, nil
}

func formatReceiptPassList(passes []string) string {
	if len(passes) == 0 {
		return "none"
	}
	return strings.Join(passes, ", ")
}

func (a *App) newSweepStampCommand() *cobra.Command {
	var (
		repoFlag              string
		baseFlag              string
		passFlag              string
		agentIDFlag           string
		loadedSkillFlag       string
		modelTierFlag         string
		effortFlag            string
		fallbackReasonFlag    string
		findingsFlag          int
		architectRequiredFlag bool
		severityTallyFlag     string
		preCommitFlag         bool
		siblingsCheckedFlag   int
		siblingScopeNoteFlag  string
		common                homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "sweep-stamp [repo]",
		Short: "Stamp a completed review, audit, triage, or fix-verify pass onto the external sweep receipt.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, repo, err := a.resolveOptionalRepoAndHome(cmd, args, repoFlag, common, "sweep-stamp")
			if err != nil {
				return err
			}

			var siblingsChecked *int
			if cmd.Flags().Changed("siblings-checked") || siblingsCheckedFlag >= 0 {
				v := siblingsCheckedFlag
				siblingsChecked = &v
			}

			res, err := sweepreceipt.StampPass(cmd.Context(), repo, sweepreceipt.StampOptions{
				BaseRef:           baseFlag,
				Pass:              passFlag,
				AgentID:           agentIDFlag,
				LoadedSkill:       loadedSkillFlag,
				ModelTier:         modelTierFlag,
				Effort:            effortFlag,
				FallbackReason:    fallbackReasonFlag,
				Findings:          findingsFlag,
				ArchitectRequired: architectRequiredFlag,
				SeverityTally:     severityTallyFlag,
				PreCommit:         preCommitFlag,
				SiblingsChecked:   siblingsChecked,
				SiblingScopeNote:  siblingScopeNoteFlag,
				HomeDir:           homeDir,
			})
			if err != nil {
				return a.emitError("sweep-stamp", err, common.asJSON)
			}

			if strings.EqualFold(strings.TrimSpace(passFlag), sweepreceipt.PassTriage) && findingsFlag > 0 && res.Mode != config.ModeExcluded {
				wfCfg, cfgErr := config.Load(cmd.Context(), repo, config.LoadOptions{HomeDir: homeDir})
				if cfgErr != nil {
					return a.emitError("sweep-stamp", cfgErr, common.asJSON)
				}
				if wfCfg.EffectiveWorkflow().StateMachine != "off" {
					effectiveBase := strings.TrimSpace(baseFlag)
					if effectiveBase == "" {
						effectiveBase = strings.TrimSpace(wfCfg.Git.DefaultBranch)
					}
					if syncErr := sweepreceipt.MarkWorkflowTriageFindings(
						cmd.Context(),
						repo,
						wfCfg,
						"",
						effectiveBase,
						res.HeadSHA,
						res.NonExemptTreeHash,
						findingsFlag,
						architectRequiredFlag,
						config.ResolveOptions{HomeDir: homeDir},
						nil,
					); syncErr != nil {
						return a.emitError("sweep-stamp", syncErr, common.asJSON)
					}
				}
			}

			if res != nil && res.OK && res.Mode != config.ModeExcluded {
				receiptStatus := hooks.ReceiptStatusPending
				if !preCommitFlag && len(res.RequiredReviewPasses) > 0 && len(res.MissingPasses) == 0 {
					receiptStatus = hooks.ReceiptStatusVerified
				}
				hints := hooks.CoordinatorSnapshotHints{
					BaseRef:           baseFlag,
					NonExemptTreeHash: res.NonExemptTreeHash,
					ReceiptStatus:     receiptStatus,
					RequiredPasses:    res.RequiredReviewPasses,
					CompletedPasses:   res.CompletedPasses,
					MissingPasses:     res.MissingPasses,
				}
				if strings.EqualFold(strings.TrimSpace(passFlag), sweepreceipt.PassTriage) {
					ofc := findingsFlag
					hints.OpenFindingsCount = &ofc
				}
				syncCoordinatorLedgerBestEffort(cmd.Context(), repo, homeDir, hints)
			}

			if common.asJSON {
				return a.emitCommandJSONStatus("sweep-stamp", res, res.OK)
			}

			redacted := res.RedactedCopy()
			rows := [][3]string{
				{
					"PASS",
					"sweep_stamp",
					fmt.Sprintf("pass=%s stamped for tree %s (head %s)", redacted.Pass, shortSHA(redacted.NonExemptTreeHash), shortSHA(redacted.HeadSHA)),
				},
				{"INFO", "receipt", sanitizeTerminalPath(redacted.ReceiptPath)},
				{"INFO", "completed", formatReceiptPassList(redacted.CompletedPasses)},
				{"INFO", "missing", formatReceiptPassList(redacted.MissingPasses)},
			}
			printTable(a.Stdout, rows)
			return statusExitError(redacted.OK)
		},
	}

	cmd.Flags().StringVar(&repoFlag, "repo", ".", "Target repository directory (default: .).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref to diff against (default: configured git.default_branch).")
	cmd.Flags().StringVar(&passFlag, "pass", "", "Review or verification pass to stamp (required: code-review, security-audit, performance-audit, docs-clarity, refactoring, verifier, release-manager, triage, fix-verify).")
	cmd.Flags().StringVar(&agentIDFlag, "agent-id", "", "Identifier of the agent or hat that executed this pass.")
	cmd.Flags().StringVar(&loadedSkillFlag, "loaded-skill", "", "Specialist skill cited during this pass (required non-maldrek-* strictly when require_specialist_skills = true and orchestration_mode != single-agent).")
	cmd.Flags().StringVar(&modelTierFlag, "model-tier", "", "Model capability tier used for this pass (lightweight, standard, flagship, frontier, fallback; governed by specialists.require_explicit_model and specialists.model_floor_enforcement).")
	cmd.Flags().StringVar(&effortFlag, "effort", "", "Reasoning effort level used for this pass (low, medium, high, xhigh, fallback; governed by specialists.require_explicit_model and specialists.model_floor_enforcement).")
	cmd.Flags().StringVar(&fallbackReasonFlag, "fallback-reason", "", "Reason for using --model-tier fallback or --effort fallback (required when specialists.model_floor_enforcement=enforce with configured tier_map, specialists.model_routing!=inherit, and specialists.require_explicit_model=always and min floor > lightweight/low).")
	cmd.Flags().IntVar(&findingsFlag, "findings", 0, "Number of kept findings recorded by this pass (must be 0 to clear delivery).")
	cmd.Flags().BoolVar(&architectRequiredFlag, "architect-required", false, "Signal that triage findings require an Architect spec revision (S7A -> S7B; valid only with --pass triage and --findings > 0).")
	cmd.Flags().StringVar(&severityTallyFlag, "severity-tally", "", "C/H/M/L severity tally (e.g. 0/0/0/0; required for security-audit and performance-audit when workflow.independent_triage=true).")
	cmd.Flags().BoolVar(&preCommitFlag, "pre-commit", false, "Mark this pass as a Round 2+ pre-commit fix-verification stamp (governed by workflow.fix_verify_mode).")
	cmd.Flags().IntVar(&siblingsCheckedFlag, "siblings-checked", -1, "Number of sibling sinks/callers verified across the touched package/surface during fix-verify (governed by workflow.siblings_checked_mode; >= 1 required when enforce, or 0 with --sibling-scope-note).")
	cmd.Flags().StringVar(&siblingScopeNoteFlag, "sibling-scope-note", "", "Concise justification required when workflow.siblings_checked_mode=enforce and --siblings-checked 0 confirms no sibling sites exist.")
	common.bind(cmd.Flags(), "Output sweep-stamp results as JSON.")
	_ = cmd.MarkFlagRequired("pass")
	return cmd
}

func (a *App) newSweepVerifyCommand() *cobra.Command {
	var (
		repoFlag string
		baseFlag string
		headFlag string
		common   homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "sweep-verify [repo]",
		Short: "Verify that the external sweep receipt satisfies all required review passes, config-driven model/skill/tally gates, and workflow.independent_triage.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, repo, err := a.resolveOptionalRepoAndHome(cmd, args, repoFlag, common, "sweep-verify")
			if err != nil {
				return err
			}

			res, err := sweepreceipt.VerifyReceipt(cmd.Context(), repo, sweepreceipt.VerifyOptions{
				BaseRef: baseFlag,
				HeadRef: headFlag,
				HomeDir: homeDir,
			})
			if err != nil {
				return a.emitError("sweep-verify", err, common.asJSON)
			}

			if res.OK && res.Mode != config.ModeExcluded && strings.TrimSpace(headFlag) == "" {
				wfCfg, cfgErr := config.Load(cmd.Context(), repo, config.LoadOptions{HomeDir: homeDir})
				if cfgErr != nil {
					return a.emitError("sweep-verify", cfgErr, common.asJSON)
				}
				if wfCfg.EffectiveWorkflow().StateMachine != "off" {
					effectiveBase := strings.TrimSpace(baseFlag)
					if effectiveBase == "" {
						effectiveBase = strings.TrimSpace(res.BaseRef)
					}
					if syncErr := sweepreceipt.MarkWorkflowSweptClean(
						cmd.Context(),
						repo,
						wfCfg,
						"",
						effectiveBase,
						res.HeadSHA,
						res.NonExemptTreeHash,
						res.ZeroChangeExit,
						config.ResolveOptions{HomeDir: homeDir},
						nil,
					); syncErr != nil {
						return a.emitError("sweep-verify", syncErr, common.asJSON)
					}
				}
				receiptStatus := hooks.ReceiptStatusVerified
				if res.ZeroChangeExit {
					receiptStatus = hooks.ReceiptStatusZeroChange
				}
				syncCoordinatorLedgerBestEffort(cmd.Context(), repo, homeDir, hooks.CoordinatorSnapshotHints{
					BaseRef:           firstNonEmptyTrimmedString(baseFlag, res.BaseRef),
					NonExemptTreeHash: res.NonExemptTreeHash,
					ReceiptStatus:     receiptStatus,
					RequiredPasses:    res.RequiredReviewPasses,
					CompletedPasses:   res.CompletedPasses,
					MissingPasses:     res.MissingPasses,
				})
			}

			if common.asJSON {
				return a.emitCommandJSONStatus("sweep-verify", res, res.OK)
			}

			redacted := res.RedactedCopy()
			status := "FAIL"
			detail := fmt.Sprintf(
				"verification failed (%d missing, %d failed, %d issue(s))",
				len(redacted.MissingPasses),
				len(redacted.FailedPasses),
				len(redacted.Issues),
			)
			if redacted.OK {
				status = "PASS"
				switch {
				case redacted.Mode == config.ModeExcluded:
					detail = "excluded by user config (projectless.exclude_paths)"
				case redacted.ZeroChangeExit:
					detail = "zero-change exit (no non-exempt files changed)"
				default:
					detail = fmt.Sprintf(
						"verified %d required pass(es) (%s) for tree %s",
						len(redacted.CompletedPasses),
						formatReceiptPassList(redacted.CompletedPasses),
						shortSHA(redacted.NonExemptTreeHash),
					)
				}
			}

			rows := make([][3]string, 0, 5+len(redacted.Issues))
			rows = append(rows, [3]string{status, "sweep_verify", detail})
			if redacted.NonExemptTreeHash != "" {
				rows = append(rows, [3]string{"INFO", "tree_hash", redacted.NonExemptTreeHash})
			}
			if len(redacted.RequiredReviewPasses) > 0 {
				rows = append(rows, [3]string{"INFO", "required", formatReceiptPassList(redacted.RequiredReviewPasses)})
			}
			if len(redacted.CompletedPasses) > 0 {
				rows = append(rows, [3]string{"INFO", "completed", formatReceiptPassList(redacted.CompletedPasses)})
			}
			if len(redacted.MissingPasses) > 0 {
				rows = append(rows, [3]string{"FAIL", "missing", formatReceiptPassList(redacted.MissingPasses)})
			}
			if len(redacted.FailedPasses) > 0 {
				rows = append(rows, [3]string{"FAIL", "failed", formatReceiptPassList(redacted.FailedPasses)})
			}
			for _, issue := range redacted.Issues {
				rows = append(rows, [3]string{"FAIL", "issue", issue})
			}
			for _, warning := range redacted.Warnings {
				rows = append(rows, [3]string{"WARN", "warning", warning})
			}
			printTable(a.Stdout, rows)
			return statusExitError(redacted.OK)
		},
	}

	cmd.Flags().StringVar(&repoFlag, "repo", ".", "Target repository directory (default: .).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref to diff against (default: configured git.default_branch).")
	cmd.Flags().StringVar(&headFlag, "head", "", "Git commit SHA or ref to verify instead of HEAD.")
	common.bind(cmd.Flags(), "Output sweep-verify results as JSON.")
	return cmd
}
