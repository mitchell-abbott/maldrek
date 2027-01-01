package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepprep"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func (a *App) newAuditCommand() *cobra.Command {
	return newParentCommand(
		"audit",
		"Prepare, stamp, inspect, or clear iterative blind-audit sessions and per-lane SHA-256 carry-forward state.",
		a.newAuditPrepCommand(),
		a.newAuditStampCommand(),
		a.newAuditStatusCommand(),
		a.newAuditClearCommand(),
	)
}

type auditPrepJSONPayload struct {
	OK                  bool                           `json:"ok"`
	Mode                string                         `json:"mode"`
	Repo                string                         `json:"repo,omitempty"`
	Branch              string                         `json:"branch,omitempty"`
	BaseRef             string                         `json:"base_ref,omitempty"`
	HeadSHA             string                         `json:"head_sha,omitempty"`
	Rubric              string                         `json:"rubric,omitempty"`
	RubricKey           string                         `json:"rubric_key,omitempty"`
	RubricSHA256        string                         `json:"rubric_sha256,omitempty"`
	SpecSHA256          string                         `json:"spec_sha256,omitempty"`
	ScopeMode           string                         `json:"scope_mode,omitempty"`
	Round               int                            `json:"round"`
	Converged           bool                           `json:"converged"`
	TotalLanes          int                            `json:"total_lanes"`
	PendingLanes        int                            `json:"pending_lanes"`
	CarriedForwardLanes int                            `json:"carried_forward_lanes"`
	CleanLanes          int                            `json:"clean_lanes"`
	FindingsLanes       int                            `json:"findings_lanes"`
	ContextTokens       int                            `json:"context_tokens,omitempty"`
	LaneMaxBytes        int                            `json:"lane_max_bytes,omitempty"`
	SessionPath         string                         `json:"session_path,omitempty"`
	BundlePath          string                         `json:"bundle_path,omitempty"`
	Lanes               []sweepreceipt.AuditLaneRecord `json:"lanes"`
	Warnings            []string                       `json:"warnings"`
}

func (p auditPrepJSONPayload) MarshalJSON() ([]byte, error) {
	type alias auditPrepJSONPayload
	lanes := make([]sweepreceipt.AuditLaneRecord, len(p.Lanes))
	for i := range p.Lanes {
		lanes[i] = p.Lanes[i].RedactedCopy()
	}
	return prescreens.MarshalJSONNoEscape(alias{
		OK:                  p.OK,
		Mode:                prescreens.RedactSecretsInText(p.Mode),
		Repo:                prescreens.RedactSecretsInText(p.Repo),
		Branch:              prescreens.RedactSecretsInText(p.Branch),
		BaseRef:             prescreens.RedactSecretsInText(p.BaseRef),
		HeadSHA:             prescreens.RedactSecretsInText(p.HeadSHA),
		Rubric:              prescreens.RedactSecretsInText(p.Rubric),
		RubricKey:           prescreens.RedactSecretsInText(p.RubricKey),
		RubricSHA256:        prescreens.RedactSecretsInText(p.RubricSHA256),
		SpecSHA256:          prescreens.RedactSecretsInText(p.SpecSHA256),
		ScopeMode:           prescreens.RedactSecretsInText(p.ScopeMode),
		Round:               p.Round,
		Converged:           p.Converged,
		TotalLanes:          p.TotalLanes,
		PendingLanes:        p.PendingLanes,
		CarriedForwardLanes: p.CarriedForwardLanes,
		CleanLanes:          p.CleanLanes,
		FindingsLanes:       p.FindingsLanes,
		ContextTokens:       p.ContextTokens,
		LaneMaxBytes:        p.LaneMaxBytes,
		SessionPath:         prescreens.RedactSecretsInText(p.SessionPath),
		BundlePath:          prescreens.RedactSecretsInText(p.BundlePath),
		Lanes:               lanes,
		Warnings:            prescreens.RedactStringSlice(p.Warnings),
	})
}

func (a *App) newAuditPrepCommand() *cobra.Command {
	var (
		rubricFlag        string
		baseFlag          string
		scopeFlags        []string
		baseline          bool
		branchFlag        string
		archSpecFlag      string
		contextTokensFlag int
		maxBytesFlag      int
		outFlag           string
		harnessFlag       string
		cacheDirFlag      string
		common            homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "prep [repo]",
		Short: "Prepare disjoint blind-audit lanes with SHA-256 carry-forward state and render an audit bundle.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if !flags.Changed("rubric") || strings.TrimSpace(rubricFlag) == "" {
				return a.emitUsageError("audit prep", fmt.Errorf("--rubric is required and must be non-empty"), common.asJSON)
			}
			baseSet := flags.Changed("base")
			scopeSet := len(scopeFlags) > 0
			modesSet := 0
			if baseSet {
				modesSet++
			}
			if scopeSet {
				modesSet++
			}
			if baseline {
				modesSet++
			}
			if modesSet > 1 {
				return a.emitUsageError("audit prep", fmt.Errorf("cannot combine --base, --scope, and --baseline (mutually exclusive)"), common.asJSON)
			}
			if baseSet && strings.TrimSpace(baseFlag) == "" {
				return a.emitUsageError("audit prep", fmt.Errorf("--base must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("audit prep", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}
			if flags.Changed("arch-spec") && strings.TrimSpace(archSpecFlag) == "" {
				return a.emitUsageError("audit prep", fmt.Errorf("--arch-spec must be non-empty"), common.asJSON)
			}
			if flags.Changed("out") && strings.TrimSpace(outFlag) == "" {
				return a.emitUsageError("audit prep", fmt.Errorf("--out must be non-empty"), common.asJSON)
			}
			if flags.Changed("context-tokens") && contextTokensFlag <= 0 {
				return a.emitUsageError("audit prep", fmt.Errorf("--context-tokens must be > 0"), common.asJSON)
			}
			if flags.Changed("max-bytes") && maxBytesFlag <= 0 {
				return a.emitUsageError("audit prep", fmt.Errorf("--max-bytes must be > 0"), common.asJSON)
			}

			homeDir, repo, err := resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("audit prep", err, common.asJSON)
			}

			res, err := sweepprep.PrepareAudit(cmd.Context(), sweepprep.AuditPrepOptions{
				RepoRoot:      repo,
				Rubric:        strings.TrimSpace(rubricFlag),
				BaseRef:       strings.TrimSpace(baseFlag),
				ScopeGlobs:    scopeFlags,
				Baseline:      baseline,
				Branch:        strings.TrimSpace(branchFlag),
				ArchSpecPath:  strings.TrimSpace(archSpecFlag),
				ContextTokens: contextTokensFlag,
				MaxBytes:      maxBytesFlag,
				OutPath:       strings.TrimSpace(outFlag),
				Harness:       strings.TrimSpace(harnessFlag),
				CacheDir:      strings.TrimSpace(cacheDirFlag),
				ResolveOpts:   config.ResolveOptions{HomeDir: homeDir},
			})
			if err != nil {
				return a.emitError("audit prep", err, common.asJSON)
			}

			var ctxTokens, laneMaxBytes int
			if res.Mode != config.ModeExcluded {
				if cfg, cerr := config.Load(cmd.Context(), res.RepoRoot, config.LoadOptions{HomeDir: homeDir}); cerr == nil {
					var ctPtr, mbPtr *int
					if contextTokensFlag > 0 {
						ctPtr = sweepprep.Int(contextTokensFlag)
					}
					if maxBytesFlag > 0 {
						mbPtr = sweepprep.Int(maxBytesFlag)
					}
					if tok, _, terr := sweepprep.ResolveEffectiveContextTokens(cfg, sweepprep.SweepOptions{ContextTokens: ctPtr}); terr == nil {
						ctxTokens = tok
						if lmb, _, lerr := sweepprep.ResolveMultiLaneThresholds(tok, mbPtr); lerr == nil {
							laneMaxBytes = lmb
						}
					}
				}
			}

			lanes := res.Lanes
			if lanes == nil {
				lanes = []sweepreceipt.AuditLaneRecord{}
			}
			payload := auditPrepJSONPayload{
				OK:                  res.OK,
				Mode:                res.Mode,
				Repo:                res.RepoRoot,
				Branch:              res.Branch,
				BaseRef:             res.BaseRef,
				HeadSHA:             res.HeadSHA,
				Rubric:              res.Rubric,
				RubricKey:           res.RubricKey,
				RubricSHA256:        res.RubricSHA256,
				SpecSHA256:          res.SpecSHA256,
				ScopeMode:           res.ScopeMode,
				Round:               res.Round,
				Converged:           res.Converged,
				TotalLanes:          res.TotalLanes,
				PendingLanes:        res.PendingLanes,
				CarriedForwardLanes: res.CarriedForwardLanes,
				CleanLanes:          res.CleanLanes,
				FindingsLanes:       res.FindingsLanes,
				ContextTokens:       ctxTokens,
				LaneMaxBytes:        laneMaxBytes,
				SessionPath:         res.SessionPath,
				BundlePath:          res.BundlePath,
				Lanes:               lanes,
				Warnings:            []string{},
			}

			if common.asJSON {
				return a.emitCommandJSONStatus("audit prep", payload, payload.OK)
			}

			if payload.Mode == config.ModeExcluded {
				printTable(a.Stdout, [][3]string{
					{"PASS", "audit_prep", "excluded by user config (projectless.exclude_paths)"},
				})
				return nil
			}

			rows := [][3]string{
				{"PASS", "audit_prep", fmt.Sprintf("rubric=%s (%s) round=%d scope=%s", payload.Rubric, payload.RubricKey, payload.Round, payload.ScopeMode)},
				{"INFO", "branch", fmt.Sprintf("%s (%s mode)", payload.Branch, payload.Mode)},
				{"INFO", "lanes", fmt.Sprintf("%d total | %d pending | %d carried_forward | %d clean | %d findings",
					payload.TotalLanes, payload.PendingLanes, payload.CarriedForwardLanes, payload.CleanLanes, payload.FindingsLanes)},
			}
			if payload.Converged {
				rows = append(rows, [3]string{"PASS", "converged", "true"})
			} else {
				rows = append(rows, [3]string{"INFO", "converged", "false"})
			}
			if payload.SessionPath != "" {
				rows = append(rows, [3]string{"INFO", "session", sanitizeTerminalPath(payload.SessionPath)})
			}
			if payload.BundlePath != "" {
				rows = append(rows, [3]string{"INFO", "bundle", sanitizeTerminalPath(payload.BundlePath)})
			} else {
				rows = append(rows, [3]string{"INFO", "bundle", "not written (pass --out <file>)"})
			}
			for _, l := range payload.Lanes {
				rows = append(rows, [3]string{
					"INFO",
					l.LaneID,
					fmt.Sprintf("status=%s files=%d bytes=%d hash=%s", l.Status, len(l.Files), l.TotalBytes, shortSHA(l.LaneHash)),
				})
			}
			printTable(a.Stdout, rows)
			return statusExitError(payload.OK)
		},
	}

	cmd.Flags().StringVar(&rubricFlag, "rubric", "", "Built-in rubric name (spec-conformance, docs-clarity, security, performance) or path to a custom rubric file (required).")
	cmd.Flags().StringVar(&baseFlag, "base", "", "Base git ref to diff against (mutually exclusive with --scope and --baseline).")
	cmd.Flags().StringArrayVar(&scopeFlags, "scope", nil, "Repository-relative glob pattern to audit (repeatable; mutually exclusive with --base and --baseline).")
	cmd.Flags().BoolVar(&baseline, "baseline", false, "Audit all tracked non-exempt files (mutually exclusive with --base and --scope).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name for the audit session.")
	cmd.Flags().StringVar(&archSpecFlag, "arch-spec", "", "Explicit Architect Spec path when auditing with spec-conformance.")
	cmd.Flags().IntVar(&contextTokensFlag, "context-tokens", 0, "Override context window token budget for lane partitioning.")
	cmd.Flags().IntVar(&maxBytesFlag, "max-bytes", 0, "Override maximum byte budget per audit lane.")
	cmd.Flags().StringVar(&outFlag, "out", "", "Write the blind audit bundle Markdown to this file path.")
	cmd.Flags().StringVar(&harnessFlag, "harness", "", "Optional harness ID hint for model routing metadata.")
	cmd.Flags().StringVar(&cacheDirFlag, "cache-dir", "", "Optional tailored-specialist cache root directory.")
	common.bind(cmd.Flags(), "Output audit preparation results as JSON.")
	return cmd
}

func (a *App) newAuditStampCommand() *cobra.Command {
	var (
		rubricFlag         string
		laneFlag           string
		branchFlag         string
		agentIDFlag        string
		loadedSkillFlag    string
		modelTierFlag      string
		effortFlag         string
		fallbackReasonFlag string
		findingsFlag       int
		severityTallyFlag  string
		summaryFlag        string
		common             homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "stamp [repo]",
		Short: "Stamp the verdict for a single blind-audit lane.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if !flags.Changed("rubric") || strings.TrimSpace(rubricFlag) == "" {
				return a.emitUsageError("audit stamp", fmt.Errorf("--rubric is required and must be non-empty"), common.asJSON)
			}
			if !flags.Changed("lane") || strings.TrimSpace(laneFlag) == "" {
				return a.emitUsageError("audit stamp", fmt.Errorf("--lane is required and must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("audit stamp", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}
			if findingsFlag < 0 {
				return a.emitUsageError("audit stamp", fmt.Errorf("--findings must be >= 0"), common.asJSON)
			}

			homeDir, repo, cfg, branch, err := resolveSpecRepoContext(cmd.Context(), args, common.home, branchFlag, true)
			if err != nil {
				return a.emitError("audit stamp", err, common.asJSON)
			}
			resolved, err := config.ResolveWithSources(cmd.Context(), repo, config.LoadOptions{HomeDir: homeDir})
			if err != nil {
				return a.emitError("audit stamp", err, common.asJSON)
			}
			if resolved.Config == nil {
				resolved.Config = cfg
			}

			rubricKey := sweepreceipt.AuditRubricKey(strings.TrimSpace(rubricFlag))
			res, err := sweepreceipt.StampAuditLane(cmd.Context(), repo, resolved, sweepreceipt.AuditStampOptions{
				Branch:         branch,
				Rubric:         strings.TrimSpace(rubricFlag),
				RubricKey:      rubricKey,
				LaneID:         strings.TrimSpace(laneFlag),
				AgentID:        strings.TrimSpace(agentIDFlag),
				LoadedSkill:    strings.TrimSpace(loadedSkillFlag),
				ModelTier:      strings.TrimSpace(modelTierFlag),
				Effort:         strings.TrimSpace(effortFlag),
				FallbackReason: strings.TrimSpace(fallbackReasonFlag),
				Findings:       findingsFlag,
				SeverityTally:  strings.TrimSpace(severityTallyFlag),
				Summary:        strings.TrimSpace(summaryFlag),
				HomeDir:        homeDir,
			})
			if err != nil {
				return a.emitError("audit stamp", err, common.asJSON)
			}

			if common.asJSON {
				return a.emitCommandJSONStatus("audit stamp", res, res.OK)
			}

			rows := [][3]string{
				{
					"PASS",
					"audit_stamp",
					fmt.Sprintf("rubric=%s lane=%s status=%s round=%d", res.RubricKey, res.LaneID, res.LaneStatus, res.Round),
				},
				{"INFO", "converged", fmt.Sprintf("%t (pending=%d findings=%d)", res.Converged, res.PendingLanes, res.FindingsLanes)},
				{"INFO", "session", sanitizeTerminalPath(res.SessionPath)},
			}
			for _, w := range res.Warnings {
				rows = append(rows, [3]string{"WARN", "warning", w})
			}
			printTable(a.Stdout, rows)
			return statusExitError(res.OK)
		},
	}

	cmd.Flags().StringVar(&rubricFlag, "rubric", "", "Built-in rubric name or custom rubric path matching the prepared session (required).")
	cmd.Flags().StringVar(&laneFlag, "lane", "", "Lane ID to stamp (required, e.g., lane-01).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD or non-git directories).")
	cmd.Flags().StringVar(&agentIDFlag, "agent-id", "", "Identifier of the auditor agent or hat.")
	cmd.Flags().StringVar(&loadedSkillFlag, "loaded-skill", "", "Specialist skill cited during this audit lane.")
	cmd.Flags().StringVar(&modelTierFlag, "model-tier", "", "Model capability tier used for this audit lane.")
	cmd.Flags().StringVar(&effortFlag, "effort", "", "Reasoning effort level used for this audit lane.")
	cmd.Flags().StringVar(&fallbackReasonFlag, "fallback-reason", "", "Reason for using fallback model tier or effort.")
	cmd.Flags().IntVar(&findingsFlag, "findings", 0, "Number of kept findings in this lane (default: 0).")
	cmd.Flags().StringVar(&severityTallyFlag, "severity-tally", "", "C/H/M/L severity tally (e.g. 0/0/0/0; required for security and performance under workflow.independent_triage=true).")
	cmd.Flags().StringVar(&summaryFlag, "summary", "", "Concise summary of the lane audit verdict.")
	common.bind(cmd.Flags(), "Output audit lane stamp results as JSON.")
	return cmd
}

func (a *App) newAuditStatusCommand() *cobra.Command {
	var (
		rubricFlag string
		branchFlag string
		common     homeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "status [repo]",
		Short: "Inspect active iterative blind-audit sessions for a branch.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if flags.Changed("rubric") && strings.TrimSpace(rubricFlag) == "" {
				return a.emitUsageError("audit status", fmt.Errorf("--rubric must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("audit status", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			homeDir, repo, err := resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("audit status", err, common.asJSON)
			}
			cfg, err := config.Load(cmd.Context(), repo, config.LoadOptions{HomeDir: homeDir})
			if err != nil {
				return a.emitError("audit status", err, common.asJSON)
			}
			if cfg.Mode == config.ModeExcluded {
				res := &sweepreceipt.AuditStatusResult{
					OK:           true,
					Mode:         config.ModeExcluded,
					AllConverged: true,
					Sessions:     []sweepreceipt.AuditStatusSessionSummary{},
				}
				if common.asJSON {
					return a.emitCommandJSON("audit status", res)
				}
				printTable(a.Stdout, [][3]string{
					{"PASS", "audit_status", "excluded by user config (projectless.exclude_paths)"},
				})
				return nil
			}

			branch, err := resolveSpecBranch(cmd.Context(), repo, branchFlag)
			if err != nil {
				return a.emitError("audit status", err, common.asJSON)
			}
			rubricKey := ""
			if strings.TrimSpace(rubricFlag) != "" {
				rubricKey = sweepreceipt.AuditRubricKey(strings.TrimSpace(rubricFlag))
			}

			res, err := sweepreceipt.BuildAuditStatus(cmd.Context(), repo, cfg.Mode, branch, rubricKey, config.ResolveOptions{HomeDir: homeDir})
			if err != nil {
				return a.emitError("audit status", err, common.asJSON)
			}
			res.Mode = cfg.Mode

			if common.asJSON {
				return a.emitCommandJSON("audit status", res)
			}

			if len(res.Sessions) == 0 {
				printTable(a.Stdout, [][3]string{
					{"INFO", "audit_status", fmt.Sprintf("no active audit sessions for branch %s", res.Branch)},
				})
				return nil
			}

			rows := [][3]string{
				{"INFO", "branch", fmt.Sprintf("%s (%s mode)", res.Branch, res.Mode)},
				{"INFO", "all_converged", fmt.Sprintf("%t (%d session(s))", res.AllConverged, len(res.Sessions))},
			}
			for _, s := range res.Sessions {
				detail := fmt.Sprintf("round=%d converged=%t total=%d pending=%d carried=%d clean=%d findings=%d",
					s.Round, s.Converged, s.TotalLanes, s.PendingLanes, s.CarriedForwardLanes, s.CleanLanes, s.FindingsLanes)
				if len(s.RemainingLaneIDs) > 0 {
					detail += fmt.Sprintf(" remaining=[%s]", strings.Join(s.RemainingLaneIDs, ", "))
				}
				rows = append(rows, [3]string{"INFO", s.RubricKey, detail})
			}
			printTable(a.Stdout, rows)
			return nil
		},
	}

	cmd.Flags().StringVar(&rubricFlag, "rubric", "", "Optional rubric name or custom path to filter status to one session.")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name (required on detached HEAD or non-git directories).")
	common.bind(cmd.Flags(), "Output audit session status as JSON.")
	return cmd
}

func (a *App) newAuditClearCommand() *cobra.Command {
	var (
		rubricFlag string
		clearAll   bool
		branchFlag string
		common     dryRunHomeJSONFlags
	)

	cmd := &cobra.Command{
		Use:   "clear [repo]",
		Short: "Remove persisted blind-audit session files for a rubric or branch.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			hasRubric := flags.Changed("rubric")
			if hasRubric && clearAll {
				return a.emitUsageError("audit clear", fmt.Errorf("cannot combine --rubric with --all"), common.asJSON)
			}
			if !hasRubric && !clearAll {
				return a.emitUsageError("audit clear", fmt.Errorf("either --rubric or --all is required"), common.asJSON)
			}
			if hasRubric && strings.TrimSpace(rubricFlag) == "" {
				return a.emitUsageError("audit clear", fmt.Errorf("--rubric must be non-empty"), common.asJSON)
			}
			if flags.Changed("branch") && strings.TrimSpace(branchFlag) == "" {
				return a.emitUsageError("audit clear", fmt.Errorf("--branch must be non-empty"), common.asJSON)
			}

			homeDir, repo, err := resolveHomeAndRepo(args, common.home)
			if err != nil {
				return a.emitError("audit clear", err, common.asJSON)
			}
			cfg, err := config.Load(cmd.Context(), repo, config.LoadOptions{HomeDir: homeDir})
			if err != nil {
				return a.emitError("audit clear", err, common.asJSON)
			}
			if cfg.Mode == config.ModeExcluded {
				res := &sweepreceipt.AuditClearResult{
					OK:           true,
					Mode:         config.ModeExcluded,
					DryRun:       common.dryRun,
					RemovedPaths: []string{},
				}
				if common.asJSON {
					return a.emitCommandJSON("audit clear", res)
				}
				printTable(a.Stdout, [][3]string{
					{"PASS", "audit_clear", "excluded by user config (projectless.exclude_paths)"},
				})
				return nil
			}

			branch := strings.TrimSpace(branchFlag)
			if !clearAll || branch != "" {
				branch, err = resolveSpecBranch(cmd.Context(), repo, branch)
				if err != nil {
					return a.emitError("audit clear", err, common.asJSON)
				}
			}

			rubricKey := ""
			if hasRubric {
				rubricKey = sweepreceipt.AuditRubricKey(strings.TrimSpace(rubricFlag))
			}
			res, err := sweepreceipt.ClearAuditSessions(cmd.Context(), repo, sweepreceipt.AuditClearOptions{
				Branch:    branch,
				Rubric:    strings.TrimSpace(rubricFlag),
				RubricKey: rubricKey,
				All:       clearAll,
				DryRun:    common.dryRun,
				Mode:      cfg.Mode,
				HomeDir:   homeDir,
			})
			if err != nil {
				return a.emitError("audit clear", err, common.asJSON)
			}

			if common.asJSON {
				return a.emitCommandJSONStatus("audit clear", res, res.OK)
			}

			prefix := ""
			if res.DryRun {
				prefix = "[dry-run] "
			}
			detail := fmt.Sprintf("%sremoved %d file(s)", prefix, res.RemovedCount)
			if res.RemovedCount == 0 {
				detail = fmt.Sprintf("%salready absent (0 files removed)", prefix)
			}
			rows := [][3]string{
				{"PASS", "audit_clear", detail},
			}
			for _, p := range res.RemovedPaths {
				rows = append(rows, [3]string{"INFO", "removed", sanitizeTerminalPath(p)})
			}
			printTable(a.Stdout, rows)
			return statusExitError(res.OK)
		},
	}

	cmd.Flags().StringVar(&rubricFlag, "rubric", "", "Rubric name or custom path to clear (mutually exclusive with --all).")
	cmd.Flags().BoolVar(&clearAll, "all", false, "Clear all audit sessions for the branch or repository (mutually exclusive with --rubric).")
	cmd.Flags().StringVar(&branchFlag, "branch", "", "Explicit branch name to clear.")
	common.bind(cmd.Flags(), "Preview audit session files that would be removed without deleting them.", "Output audit clear results as JSON.")
	return cmd
}
