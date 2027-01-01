package hooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/checkbar"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/findings"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/harnesses"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
)

func resolveRequiredSkillReads(resolvedRepo string) []string {
	candidates := []struct {
		rel  string
		name string
	}{
		{rel: "skills/maldrek-orchestrate/SKILL.md", name: "maldrek-orchestrate"},
		{rel: "skills/maldrek-sweep/SKILL.md", name: "maldrek-sweep"},
	}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		info, err := os.Stat(filepath.Join(resolvedRepo, filepath.FromSlash(c.rel)))
		if err == nil && info.Mode().IsRegular() {
			out = append(out, c.rel)
		} else {
			out = append(out, c.name)
		}
	}
	return out
}

func collectCompactUserConfigWarnings(cfg *config.Config, opts CompactReminderOptions) []string {
	var out []string
	hasUserConfigDiag := false
	if cfg != nil {
		for _, w := range cfg.ConfigWarnings {
			lower := strings.ToLower(w)
			if strings.Contains(lower, "user_config_masked") || strings.Contains(lower, "user_config_inaccessible") {
				if !slices.Contains(out, w) {
					out = append(out, w)
				}
				hasUserConfigDiag = true
			}
		}
	}
	hasLoadedUserConfig := cfg != nil && strings.TrimSpace(cfg.UserConfigPath) != ""
	if !hasLoadedUserConfig && !hasUserConfigDiag {
		if w := config.DetectMaskedUserConfigWarning(config.ResolveOptions{
			HomeDir:  opts.HomeDir,
			Env:      opts.Env,
			Platform: opts.Platform,
		}); w != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func formatCompactReminderMarkdown(res *CompactReminderResult, userConfigWarnings []string) string {
	return formatCompactReminderMarkdownWithSpecWarning(res, userConfigWarnings, "", nil, config.ProfileDefaultsFor(res.Profile).SpecialistsCoordinatorAckPause, false)
}

func formatCompactReminderMarkdownWithSpecWarning(res *CompactReminderResult, userConfigWarnings []string, archSpecWarning string, coordBinding *skills.DomainSkillMatch, ackPause string, legacyFallbackActive bool) string {
	resAckPause := strings.ToLower(strings.TrimSpace(ackPause))
	if resAckPause == "" {
		resAckPause = config.ProfileDefaultsFor(res.Profile).SpecialistsCoordinatorAckPause
	}
	var b strings.Builder
	safeEvent := skills.SanitizeTerminalText(res.Event)
	safeMode := skills.SanitizeTerminalText(res.Mode)
	safeProfile := skills.SanitizeTerminalText(res.Profile)
	safeOrch := skills.SanitizeTerminalText(res.OrchestrationMode)
	safePush := skills.SanitizeTerminalText(res.PushPolicy)
	safeDelivery := skills.SanitizeTerminalText(res.DeliveryMode)
	safeReceipt := skills.SanitizeTerminalText(res.ReceiptStatus)

	fmt.Fprintf(&b, "## Maldrek Workflow Reminder (%s)\n\n", safeEvent)
	if legacyFallbackActive {
		b.WriteString("- **Migration Notice:** Repository is using legacy .stewardkit.toml fallback — run `maldrek sync` to migrate tracked files to `.maldrek.toml`.\n")
	}
	if res.Event == GuardEventSessionStart && res.UpdateNotice != nil && strings.TrimSpace(res.UpdateNotice.LatestVersion) != "" {
		notice := res.UpdateNotice.RedactedCopy()
		curVer := strings.TrimPrefix(strings.TrimSpace(notice.CurrentVersion), "v")
		latVer := strings.TrimPrefix(strings.TrimSpace(notice.LatestVersion), "v")
		relURL := strings.TrimSpace(notice.ReleaseURL)
		upgCmd := strings.TrimSpace(notice.UpgradeCommand)
		b.WriteString("- **Update Available:** maldrek ")
		b.WriteString(mdutil.FormatInlineCode("v" + curVer))
		b.WriteString(" -> ")
		b.WriteString(mdutil.FormatInlineCode("v" + latVer))
		if relURL != "" {
			fmt.Fprintf(&b, " (%s)", relURL)
		}
		if upgCmd != "" {
			b.WriteString(" — upgrade via ")
			b.WriteString(mdutil.FormatInlineCode(upgCmd))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(
		&b,
		"- **Mode:** %s | **Profile:** %s | **Orchestration:** %s\n",
		mdutil.FormatInlineCode(safeMode),
		mdutil.FormatInlineCode(safeProfile),
		mdutil.FormatInlineCode(safeOrch),
	)
	fmt.Fprintf(
		&b,
		"- **Push Policy:** %s | **Delivery Mode:** %s\n",
		mdutil.FormatInlineCode(safePush),
		mdutil.FormatInlineCode(safeDelivery),
	)
	if res.Branch != "" || res.HeadSHA != "" {
		branch := sanitizeCompactSpecInline(res.Branch)
		if branch == "" || strings.EqualFold(branch, "HEAD") {
			branch = "(detached)"
		}
		sha := sanitizeCompactSpecInline(res.HeadSHA)
		if sha == "" {
			sha = "(unborn)"
		}
		fmt.Fprintf(&b, "- **Git State:** branch %s @ %s\n", mdutil.FormatInlineCode(branch), mdutil.FormatInlineCode(sha))
	}
	freezeLabel := "inactive"
	if res.FreezeActive {
		freezeLabel = "ACTIVE (repo edits & git mutations blocked — run `maldrek sweep-prep --unfreeze` after sweep completes)"
	}
	fmt.Fprintf(&b, "- **Sweep State:** freeze=%s | receipt=%s | open_findings=%d\n", freezeLabel, mdutil.FormatInlineCode(safeReceipt), res.OpenFindingsCount)

	safeArchHandoff := sanitizeCompactSpecInline(res.ArchitectHandoff)
	if res.ArchitectSpec != nil && res.ArchitectSpec.Present {
		safeSpecPath := sanitizeCompactSpecInline(res.ArchitectSpec.Path)
		safeUpdatedAt := sanitizeCompactSpecInline(res.ArchitectSpec.UpdatedAt)
		revLabel := fmt.Sprintf("v%d", res.ArchitectSpec.Revision)
		var metaParts []string
		metaParts = append(metaParts, mdutil.FormatInlineCode(revLabel))
		if safeUpdatedAt != "" {
			metaParts = append(metaParts, "updated "+mdutil.FormatInlineCode(safeUpdatedAt))
		}
		metaParts = append(metaParts, fmt.Sprintf("owner_checkin_required=%t", res.ArchitectSpec.OwnerCheckinRequired))
		if safeArchHandoff != "" {
			fmt.Fprintf(
				&b,
				"- **Architect Handoff:** %s | **Architect Spec:** %s (%s)\n",
				mdutil.FormatInlineCode(safeArchHandoff),
				mdutil.FormatInlineCode(safeSpecPath),
				strings.Join(metaParts, ", "),
			)
		} else {
			fmt.Fprintf(
				&b,
				"- **Architect Spec:** %s (%s)\n",
				mdutil.FormatInlineCode(safeSpecPath),
				strings.Join(metaParts, ", "),
			)
		}
	} else if safeArchHandoff != "" {
		if res.ArchitectSpec != nil && !strings.EqualFold(safeArchHandoff, "off") {
			fmt.Fprintf(
				&b,
				"- **Architect Handoff:** %s | **Architect Spec:** none (run `maldrek spec save --file <scratchpad>` for multi-file/feature work)\n",
				mdutil.FormatInlineCode(safeArchHandoff),
			)
		} else {
			fmt.Fprintf(&b, "- **Architect Handoff:** %s\n", mdutil.FormatInlineCode(safeArchHandoff))
		}
	}
	if res.Workflow != nil {
		wf := res.Workflow.RedactedCopy()
		wfLocked := "none"
		if len(wf.LockedTasks) > 0 {
			safeLocked := make([]string, len(wf.LockedTasks))
			for i, lt := range wf.LockedTasks {
				safeLocked[i] = sanitizeCompactSpecInline(lt)
			}
			wfLocked = strings.Join(safeLocked, ", ")
		}
		fmt.Fprintf(
			&b,
			"- **Workflow State:** phase=%s | commit_status=%s | plan_mode=%s | plan_confirmed=%t | locked_tasks=%s | next=%s\n",
			mdutil.FormatInlineCode(sanitizeCompactSpecInline(wf.Phase)),
			mdutil.FormatInlineCode(sanitizeCompactSpecInline(wf.CommitStatus)),
			mdutil.FormatInlineCode(sanitizeCompactSpecInline(wf.PlanMode)),
			wf.PlanConfirmed,
			mdutil.FormatInlineCode(wfLocked),
			sanitizeCompactSpecInline(wf.NextRequiredStep),
		)
	}
	if len(res.ActiveAudits) > 0 {
		parts := make([]string, 0, len(res.ActiveAudits))
		for _, a := range res.ActiveAudits {
			ac := a.RedactedCopy()
			status := "in_progress"
			if ac.Converged {
				status = "converged"
			}
			parts = append(parts, fmt.Sprintf(
				"%s r%d (%s; pending=%d carried=%d clean=%d findings=%d total=%d)",
				mdutil.FormatInlineCode(sanitizeCompactSpecInline(ac.RubricKey)),
				ac.Round,
				status,
				ac.PendingLanes,
				ac.CarriedForwardLanes,
				ac.CleanLanes,
				ac.FindingsLanes,
				ac.TotalLanes,
			))
		}
		fmt.Fprintf(&b, "- **Active Audit:** %s\n", strings.Join(parts, "; "))
	}
	if safeSpecWarn := sanitizeCompactSpecInline(archSpecWarning); safeSpecWarn != "" {
		fmt.Fprintf(&b, "- **WARNING (Architect Spec):** %s\n", safeSpecWarn)
	}
	b.WriteString("\n")

	b.WriteString("### Hard Bans (Always Active — Even After Context Compaction)\n")
	b.WriteString("1. **Lead never edits or mutates git when subagents are active** (`subagents`, or `auto` with subagents): delegate repo edits and git/PR commands to matched specialists.\n")
	b.WriteString("2. **No un-swept post-sweep pushes:** NEVER push any post-sweep code or test edit without a fresh re-sweep (`maldrek sweep-prep` + clean review passes + `maldrek sweep-stamp`).\n")
	b.WriteString("3. **Mandatory independent triage & fix verification:** ALWAYS run independent triage (distinct triager agent/hat; skipped when `workflow.independent_triage = false`, `light` profile default) and Round 2+ pre-commit fix-verification triage.\n")
	b.WriteString("4. **Turn-0, new-branch, & post-compaction re-read:** Re-read `maldrek-orchestrate`, `maldrek-sweep`, and the active `coordinator` `SKILL.md` (repo or external cache, re-citing `Loaded skill: ...`) on session start (Turn 0, including existing branches), before starting a new branch, and after context compaction.\n")
	b.WriteString("5. **Whole-class sibling sweep:** Never patch or report a single hunk site of a multi-site failure class; require a package/surface-wide Sibling-Class Coverage Table in fix briefs and fail closed in pre-commit fix-verify (`--siblings-checked <N>`).\n\n")
	b.WriteString("### Standing Guardrails\n")
	b.WriteString("- **Specialist binding (`require_specialist_skills = true`):** When enforced, every delegated subagent — including built-in read-only `research`/`Explore`/`Plan` subagents — MUST bind a matched specialist `SKILL.md` (via `maldrek skills match` pre-diff) and cite `Loaded skill: <name> (<path>) [tailored]`.\n\n")

	if len(userConfigWarnings) > 0 || res.ModelRouting != "" || res.CoordinatorModelRouting != "" || res.CoordinatorRecommendation != nil || len(res.TierMap) > 0 {
		b.WriteString("### Model Routing & Coordinator State\n")
		for _, w := range userConfigWarnings {
			safeWarn := sanitizeCompactSpecInline(w)
			if safeWarn == "" {
				continue
			}
			fmt.Fprintf(&b, "- **WARNING (User Config):** %s\n", safeWarn)
		}
		safeMR := sanitizeCompactSpecInline(res.ModelRouting)
		if safeMR == "" {
			safeMR = config.DefaultSpecialistsModelRouting
		}
		safeCMR := sanitizeCompactSpecInline(res.CoordinatorModelRouting)
		if safeCMR == "" {
			safeCMR = config.DefaultSpecialistsCoordinatorModelRouting
		}
		fmt.Fprintf(&b, "- **Routing Policy:** model_routing=%s | coordinator_model_routing=%s\n", mdutil.FormatInlineCode(safeMR), mdutil.FormatInlineCode(safeCMR))
		if res.CoordinatorSkillPath != "" {
			safePath := sanitizeCompactSpecInline(res.CoordinatorSkillPath)
			citeHint := fmt.Sprintf("Loaded skill: coordinator (%s)", safePath)
			switch {
			case coordBinding != nil && coordBinding.TailoredSkill != nil:
				safeName := sanitizeCompactSpecInline(coordBinding.TailoredSkill.Name)
				citeHint = fmt.Sprintf("Loaded skill: %s (%s) [tailored]", safeName, safePath)
			case coordBinding != nil && len(coordBinding.Matches) > 0:
				safeName := sanitizeCompactSpecInline(coordBinding.Matches[0].Skill.Name)
				citeHint = fmt.Sprintf("Loaded skill: %s (%s)", safeName, safePath)
			case res.CoordinatorRecommendation != nil && res.CoordinatorRecommendation.Binding != nil:
				bind := res.CoordinatorRecommendation.Binding
				if bind.TailoredSkill != nil {
					safeName := sanitizeCompactSpecInline(bind.TailoredSkill.Name)
					citeHint = fmt.Sprintf("Loaded skill: %s (%s) [tailored]", safeName, safePath)
				} else if len(bind.Matches) > 0 {
					safeName := sanitizeCompactSpecInline(bind.Matches[0].Name)
					citeHint = fmt.Sprintf("Loaded skill: %s (%s)", safeName, safePath)
				}
			}
			fmt.Fprintf(&b, "- **Coordinator Skill:** %s — re-cite %s\n", mdutil.FormatInlineCode(safePath), mdutil.FormatInlineCode(citeHint))
		}
		if res.CoordinatorRecommendation != nil && !strings.EqualFold(strings.TrimSpace(safeCMR), "off") {
			rec := res.CoordinatorRecommendation.RedactedCopy()
			fmt.Fprintf(
				&b,
				"- **Coordinator Recommendation:** phase=%s | tier=%s | effort=%s | reason=%s\n",
				mdutil.FormatInlineCode(sanitizeCompactSpecInline(rec.Phase)),
				mdutil.FormatInlineCode(sanitizeCompactSpecInline(rec.Tier)),
				mdutil.FormatInlineCode(sanitizeCompactSpecInline(rec.Effort)),
				sanitizeCompactSpecInline(rec.Reason),
			)
			if len(rec.TierMapModels) > 0 {
				hKeys := make([]string, 0, len(rec.TierMapModels))
				for k := range rec.TierMapModels {
					hKeys = append(hKeys, k)
				}
				sort.Strings(hKeys)
				var modelSegs []string
				for _, hk := range hKeys {
					models := rec.TierMapModels[hk]
					if len(models) == 0 {
						continue
					}
					mParts := make([]string, len(models))
					for i, m := range models {
						mParts[i] = mdutil.FormatInlineCode(sanitizeCompactSpecInline(m))
					}
					modelSegs = append(modelSegs, fmt.Sprintf("%s=%s", mdutil.FormatInlineCode(sanitizeCompactSpecInline(hk)), strings.Join(mParts, "->")))
				}
				if len(modelSegs) > 0 {
					fmt.Fprintf(&b, "- **Coordinator Tier Map Models:** %s\n", strings.Join(modelSegs, "; "))
				}
			}
		}
		switch strings.ToLower(strings.TrimSpace(safeCMR)) {
		case "off":
			// Omit Coordinator Action completely when coordinator_model_routing = "off".
		case "auto":
			switch resAckPause {
			case "off":
				b.WriteString("- **Coordinator Action:** State a concise 1-line model/effort note only (never pause).\n")
			case "escalated":
				b.WriteString("- **Coordinator Action:** Switch your active model/effort losslessly where natively supported by the harness (stating the reason) on phase escalation; when native lossless self-switching is unavailable, degrade to pausing and verifying with the user on phase escalation and stating a concise 1-line model/effort note on routine Turn 0.\n")
			default:
				b.WriteString("- **Coordinator Action:** Switch your active model/effort losslessly where natively supported by the harness (stating the reason) whenever your active model/effort does not match on Turn 0 or phase escalation; when native lossless self-switching is unavailable, degrade to pausing and verifying with the user (stating current vs. suggested tier/effort, configured `tier_map` models if set, and why).\n")
			}
		default: // "advisory"
			switch resAckPause {
			case "off":
				b.WriteString("- **Coordinator Action:** State a concise 1-line model/effort note only (never pause).\n")
			case "escalated":
				b.WriteString("- **Coordinator Action:** Pause and verify with the user (stating current vs. suggested tier/effort, configured `tier_map` models if set, and why) on phase escalation; state a concise 1-line model/effort note on routine Turn 0.\n")
			default:
				b.WriteString("- **Coordinator Action:** Pause and verify with the user (stating current vs. suggested tier/effort, configured `tier_map` models if set, and why) before proceeding whenever your active model/effort does not match on Turn 0 or phase escalation.\n")
			}
		}
		if len(res.TierMap) == 0 && len(userConfigWarnings) == 0 {
			b.WriteString("- **Optional Tier Map Hint:** No personal `specialists.tier_map` configured; run `maldrek user-config set-tier --harness <id> --tier <tier> --model <model>` (run `maldrek user-config init` in your terminal first if absent) to map concrete harness models (or rely on blueprint default tiers).\n")
		}
		if res.CoordinatorSkillPath == "" &&
			(resAckPause != "off" || res.Workflow != nil) &&
			!strings.EqualFold(strings.TrimSpace(res.OrchestrationMode), "single-agent") {
			b.WriteString("- **Optional Coordinator Skill Hint:** No active `coordinator` `SKILL.md` found; run `maldrek skills tailor-brief --domain coordinator` to tailor one.\n")
		}
		if len(res.TierMap) > 0 {
			for _, h := range harnesses.CanonicalIDs() {
				hm, ok := res.TierMap[h]
				if !ok || hm.IsEmpty() {
					continue
				}
				var segs []string
				for _, t := range config.ValidModelTiers {
					models := hm.TierModels(t)
					if len(models) == 0 {
						continue
					}
					mParts := make([]string, len(models))
					for i, m := range models {
						mParts[i] = mdutil.FormatInlineCode(sanitizeCompactSpecInline(m))
					}
					segs = append(segs, fmt.Sprintf("%s=%s", t, strings.Join(mParts, "->")))
				}
				if len(hm.Domains) > 0 {
					domKeys := make([]string, 0, len(hm.Domains))
					for k := range hm.Domains {
						domKeys = append(domKeys, k)
					}
					sort.Strings(domKeys)
					for _, dk := range domKeys {
						models := hm.Domains[dk]
						if len(models) == 0 {
							continue
						}
						mParts := make([]string, len(models))
						for i, m := range models {
							mParts[i] = mdutil.FormatInlineCode(sanitizeCompactSpecInline(m))
						}
						segs = append(segs, fmt.Sprintf("domain:%s=%s", sanitizeCompactSpecInline(dk), strings.Join(mParts, "->")))
					}
				}
				if len(segs) > 0 {
					fmt.Fprintf(&b, "- **Tier Map (%s):** %s\n", mdutil.FormatInlineCode(h), strings.Join(segs, "; "))
				}
			}
		}
		b.WriteString("- **Zero-Memory Delegation & Chat Reporting:** Always read worker `Model Tier`, `Effort`, and `SKILL.md` paths from the latest `sweep-prep` or `skills match` output rather than memory; when `coordinator_model_routing != \"off\"`, state a concise 1-line coordinator model/effort self-recommendation before starting tasks/phase shifts (pausing and verifying when `Coordinator Action` above requires it), and report each launched subagent/`/swarm` worker's domain and model/effort/tier (or `inherit`/`fallback`) in chat.\n\n")
	}

	if res.CompactionLedger != nil && res.CompactionLedger.Present && strings.TrimSpace(res.CompactionLedger.InlineAnchor) != "" {
		b.WriteString("### Active Compaction Ledger\n")
		b.WriteString(prescreens.RedactSecretsInText(res.CompactionLedger.InlineAnchor))
		b.WriteString("\n\n")
	}
	if res.CompactionLedger == nil || res.CompactionLedger.Role != CompactionRoleCoordinator {
		b.WriteString(formatStandingCoordinatorInlineChecklist())
		b.WriteString("\n\n")
	}

	if len(res.RequiredReads) > 0 {
		b.WriteString("### Mandatory Re-Reads\n")
		for _, r := range res.RequiredReads {
			safeRead := sanitizeCompactSpecInline(r)
			if safeRead == "" {
				continue
			}
			fmt.Fprintf(&b, "- %s\n", mdutil.FormatInlineCode(safeRead))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func sanitizeCompactSpecInline(s string) string {
	return mdutil.SanitizeInlineControlChars(
		prescreens.RedactSecretsInText(
			skills.SanitizeTerminalText(
				prescreens.RedactSecretsInText(s),
			),
		),
	)
}

func buildCompactPreResolvedGit(
	ctx context.Context,
	resolvedRepo, gitTop, fullSHA, explicitBase string,
	cfg *config.Config,
) *sweepreceipt.PreResolvedGit {
	if gitTop == "" || fullSHA == "" || !oidHexRE.MatchString(fullSHA) {
		return nil
	}
	effectiveBase := strings.TrimSpace(explicitBase)
	if effectiveBase == "" && cfg != nil {
		effectiveBase = strings.TrimSpace(cfg.Git.DefaultBranch)
	}
	if effectiveBase == "" {
		inferred, err := gitutil.InferDefaultBranch(ctx, gitTop)
		if err != nil {
			return nil
		}
		effectiveBase = inferred
	}

	baseSHA, err := gitutil.ResolveCommitRef(ctx, gitTop, effectiveBase)
	if err != nil {
		return nil
	}

	diffBase := baseSHA
	if mbRes, mbErr := gitutil.RunGit(ctx, gitTop, "merge-base", baseSHA, fullSHA); mbErr == nil {
		if mbSHA := strings.TrimSpace(mbRes.Stdout); oidHexRE.MatchString(mbSHA) {
			diffBase = mbSHA
		}
	} else if ctx.Err() != nil || mbRes.ExitCode < 0 || errors.Is(mbErr, exec.ErrNotFound) || errors.Is(mbErr, gitutil.ErrOutputTooLarge) {
		return nil
	}

	_, repoSubpath := gitutil.ResolveRepoSubpath(gitTop, resolvedRepo)

	return &sweepreceipt.PreResolvedGit{
		GitToplevel:     gitTop,
		RepoSubpath:     repoSubpath,
		BaseRef:         effectiveBase,
		DiffBase:        diffBase,
		HeadSHA:         fullSHA,
		CaseInsensitive: checkbar.IsGitIgnorecase(ctx, gitTop),
	}
}

func compactReceiptHasKeptSecurityFindings(rec *sweepreceipt.SweepReceipt) bool {
	if rec == nil {
		return false
	}
	for _, st := range rec.Stamps {
		if st.Pass != sweepreceipt.PassSecurityAudit {
			continue
		}
		if st.Findings != 0 {
			return true
		}
		tally := strings.TrimSpace(st.SeverityTally)
		if tally != "" && tally != "0/0/0/0" {
			return true
		}
	}
	return false
}

// BuildCompactReminder assembles a concise post-compaction / session-start
// workflow reminder (Hard Ban #4) containing live repository policy, git state,
// sweep freeze/receipt status, open findings count, and mandatory re-read paths.
// Honors config.ModeExcluded cleanly without disk I/O.
func BuildCompactReminder(
	ctx context.Context,
	repoRoot string,
	opts CompactReminderOptions,
) (*CompactReminderResult, error) {
	event := skills.SanitizeTerminalText(opts.Event)
	if event == "" {
		event = GuardEventPreCompact
	}

	filterHarnesses, herr := skills.ResolveHarnessFilter(opts.Harnesses, len(opts.Harnesses) > 0, opts.Env)
	if herr != nil {
		return nil, wrapHooksError(herr, "invalid harness filter: %s", prescreens.RedactSecretsInText(herr.Error()))
	}

	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	ctx, cfg, resolvedRepo, excluded, err := resolveActiveHookRepoConfig(ctx, repoRoot, opts.Config, resolveOpts, false)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &CompactReminderResult{
			OK:            true,
			Mode:          config.ModeExcluded,
			Event:         event,
			RequiredReads: []string{},
		}, nil
	}

	gitTop := ""
	branch := ""
	fullSHA := ""
	headSHA := ""
	if top, gerr := gitutil.RepoRoot(ctx, resolvedRepo); gerr == nil {
		gitTop = top
		if b, cbErr := currentBranchOrUnborn(ctx, gitTop); cbErr == nil {
			branch = b
		}
		if sha, serr := gitutil.HeadSHA(ctx, gitTop); serr == nil {
			fullSHA = sha
			if len(fullSHA) > 12 {
				headSHA = fullSHA[:12]
			} else {
				headSHA = fullSHA
			}
		}
	}
	if cfg.Mode == config.ModeGlobal && gitTop == "" {
		return &CompactReminderResult{
			OK:            true,
			Mode:          config.ModeGlobal,
			Event:         event,
			RequiredReads: []string{},
		}, nil
	}

	resolvedTop, _ := gitutil.ResolveRepoSubpath(gitTop, resolvedRepo)
	storeRepo := resolvedRepo
	if cfg.Mode == config.ModeGlobal && resolvedTop != "" {
		storeRepo = resolvedTop
	}

	freezeActive := false
	if fRes, ferr := sweepreceipt.ReadFreezeState(ctx, storeRepo, sweepreceipt.FreezeOptions{
		HomeDir:  opts.HomeDir,
		Config:   cfg,
		Env:      opts.Env,
		Platform: opts.Platform,
	}); ferr == nil && fRes != nil {
		freezeActive = fRes.Active
	}

	receiptStatus := ReceiptStatusMissing
	securitySensitive := cfg.Bar.EffectiveSecurityAuditMode() == "always"
	keptSecurityFindings := false
	var (
		verifiedTreeHash        string
		verifiedRequiredPasses  []string
		verifiedCompletedPasses []string
		verifiedMissingPasses   []string
	)
	var preResolvedWFGit *sweepreceipt.PreResolvedWorkflowGit
	effectiveBaseRef := strings.TrimSpace(opts.BaseRef)
	if effectiveBaseRef == "" && gitTop != "" && strings.TrimSpace(branch) != "" && !strings.EqualFold(branch, "HEAD") && cfg.EffectiveWorkflow().StateMachine != "off" {
		if wfState, wfFound, wfErr := readWorkflowStatePureFS(storeRepo, branch, cfg, GuardOptions{
			HomeDir:  opts.HomeDir,
			Config:   cfg,
			Env:      opts.Env,
			Platform: opts.Platform,
		}); wfErr == nil && wfFound && wfState != nil && strings.TrimSpace(wfState.BaseRef) != "" {
			effectiveBaseRef = strings.TrimSpace(wfState.BaseRef)
		}
	}
	preGit := buildCompactPreResolvedGit(ctx, storeRepo, gitTop, fullSHA, effectiveBaseRef, cfg)
	if preGit == nil && effectiveBaseRef != "" && strings.TrimSpace(opts.BaseRef) == "" {
		preGit = buildCompactPreResolvedGit(ctx, storeRepo, gitTop, fullSHA, "", cfg)
	}
	if preGit != nil {
		if vRes, verr := sweepreceipt.VerifyReceipt(ctx, storeRepo, sweepreceipt.VerifyOptions{
			BaseRef:        preGit.BaseRef,
			HomeDir:        opts.HomeDir,
			Config:         cfg,
			Env:            opts.Env,
			Platform:       opts.Platform,
			PreResolvedGit: preGit,
		}); verr == nil && vRes != nil {
			preResolvedWFGit = &sweepreceipt.PreResolvedWorkflowGit{
				HeadSHA:           fullSHA,
				NonExemptTreeHash: vRes.NonExemptTreeHash,
				ZeroChangeExit:    vRes.ZeroChangeExit,
				BaseRef:           preGit.BaseRef,
			}
			verifiedTreeHash = strings.TrimSpace(vRes.NonExemptTreeHash)
			verifiedRequiredPasses = slices.Clone(vRes.RequiredReviewPasses)
			verifiedCompletedPasses = slices.Clone(vRes.CompletedPasses)
			verifiedMissingPasses = slices.Clone(vRes.MissingPasses)
			if slices.Contains(vRes.RequiredReviewPasses, sweepreceipt.PassSecurityAudit) {
				securitySensitive = true
			}
			if slices.Contains(vRes.FailedPasses, sweepreceipt.PassSecurityAudit) {
				keptSecurityFindings = true
			}
			if !keptSecurityFindings && strings.TrimSpace(vRes.NonExemptTreeHash) != "" && (len(vRes.CompletedPasses) > 0 || len(vRes.FailedPasses) > 0) {
				if rec, found, rerr := sweepreceipt.ReadReceipt(storeRepo, cfg.Mode, vRes.NonExemptTreeHash, resolveOpts); rerr == nil && found && compactReceiptHasKeptSecurityFindings(rec) {
					keptSecurityFindings = true
				}
			}
			switch {
			case vRes.ZeroChangeExit:
				receiptStatus = ReceiptStatusZeroChange
			case vRes.OK:
				receiptStatus = ReceiptStatusVerified
			case len(vRes.RequiredReviewPasses) > 0 || len(vRes.CompletedPasses) > 0 || len(vRes.MissingPasses) > 0 || len(vRes.FailedPasses) > 0:
				receiptStatus = ReceiptStatusPending
			default:
				receiptStatus = ReceiptStatusMissing
			}
		}
	}

	openFindingsCount := 0
	if cfg.EffectiveFindingsHygieneMode() != "off" && findings.HasActiveLedger(cfg) {
		listOpts := findings.ListOptions{
			StatusFilter: "all",
			HomeDir:      opts.HomeDir,
			Env:          opts.Env,
			Platform:     opts.Platform,
		}
		if branch != "" && !strings.EqualFold(branch, "HEAD") {
			b := branch
			listOpts.Branch = &b
		}
		if listRes, lerr := findings.ListFindings(ctx, storeRepo, listOpts); lerr == nil && listRes != nil {
			openFindingsCount = listRes.OpenCount
			if !keptSecurityFindings && findings.HasOpenSecurityFinding(listRes.Items) {
				keptSecurityFindings = true
			}
		}
	}

	requiredReads := resolveRequiredSkillReads(resolvedRepo)

	modelRouting := cfg.Specialists.ModelRouting
	if strings.TrimSpace(modelRouting) == "" {
		modelRouting = config.DefaultSpecialistsModelRouting
	}
	coordRouting := cfg.Specialists.CoordinatorModelRouting
	if strings.TrimSpace(coordRouting) == "" {
		coordRouting = config.DefaultSpecialistsCoordinatorModelRouting
	}
	filteredTierMap := skills.FilterTierMapForHarnesses(cfg.Specialists.TierMap, filterHarnesses)

	coordBinding := skills.ResolveCoordinatorBindingReadOnly(ctx, resolvedRepo, cfg, resolveOpts, filterHarnesses)
	coordSkillPath := ""
	if coordBinding != nil {
		if coordBinding.TailoredSkill != nil {
			coordSkillPath = coordBinding.TailoredSkill.Path
		} else if len(coordBinding.Matches) > 0 {
			coordSkillPath = coordBinding.Matches[0].Skill.Path
		}
		if coordSkillPath != "" && !slices.Contains(requiredReads, coordSkillPath) {
			requiredReads = append(requiredReads, coordSkillPath)
		}
	}
	var (
		compactWF    *CompactWorkflowState
		wfIsPlanning bool
		wfRound      int
		wfIsBaseline bool
	)
	if gitTop != "" && strings.TrimSpace(branch) != "" && !strings.EqualFold(branch, "HEAD") && cfg.EffectiveWorkflow().StateMachine != "off" {
		if wfRes, wferr := sweepreceipt.ReadBranchWorkflow(ctx, storeRepo, sweepreceipt.WorkflowOptions{
			Branch:             branch,
			BaseRef:            opts.BaseRef,
			HomeDir:            opts.HomeDir,
			Config:             cfg,
			Env:                opts.Env,
			Platform:           opts.Platform,
			PreResolvedLiveGit: preResolvedWFGit,
		}, false); wferr == nil && wfRes != nil && wfRes.Exists && wfRes.State != nil {
			st := wfRes.State
			locked := make([]string, 0)
			for _, tk := range st.Tasks {
				if tk.OwnerConfirmed || tk.Status == sweepreceipt.TaskStatusFailed {
					locked = append(locked, tk.ID+":"+tk.Slot+":"+tk.Status)
				}
			}
			compactWF = &CompactWorkflowState{
				Phase:            st.Phase,
				CommitStatus:     st.CommitStatus,
				PlanMode:         st.PlanMode,
				PlanConfirmed:    st.PlanConfirmed,
				LockedTasks:      locked,
				NextRequiredStep: wfRes.NextRequiredStep,
			}
			wfIsPlanning = st.Phase == sweepreceipt.WorkflowPhaseS1 ||
				st.Phase == sweepreceipt.WorkflowPhaseS3 ||
				st.Phase == sweepreceipt.WorkflowPhaseS7B
			wfRound = st.Round
		}
	}

	var coordRecPtr *skills.CoordinatorRecommendation
	if !strings.EqualFold(strings.TrimSpace(coordRouting), "off") {
		coordRec := skills.ComputeCoordinatorRecommendationWithConfig(coordBinding, skills.CoordinatorEscalationSignals{
			IsPlanning:            wfIsPlanning,
			Round:                 wfRound,
			IsBaseline:            wfIsBaseline,
			FreezeActive:          freezeActive,
			OpenFindings:          openFindingsCount,
			SecurityAuditRequired: securitySensitive,
			StrictEnforcement:     config.IsStrictEnforcementActive(cfg),
			KeptSecurityFindings:  keptSecurityFindings,
		}, cfg, filteredTierMap, filterHarnesses)
		coordRecPtr = &coordRec
	}
	userConfigWarnings := collectCompactUserConfigWarnings(cfg, opts)

	archHandoff := cfg.EffectiveArchitectHandoff()
	var archSpec *CompactArchitectSpec
	archSpecWarning := ""
	if gitTop != "" && strings.TrimSpace(branch) != "" && !strings.EqualFold(branch, "HEAD") {
		archSpec = &CompactArchitectSpec{Present: false}
		specRes, serr := sweepreceipt.LoadBranchSpec(storeRepo, cfg.Mode, branch, resolveOpts)
		if serr != nil {
			safeBranch := sanitizeCompactSpecInline(branch)
			safeErr := sanitizeCompactSpecInline(serr.Error())
			archSpecWarning = fmt.Sprintf("unable to load external Architect Spec for branch %q (%s)", safeBranch, safeErr)
		} else if specRes != nil && specRes.Exists {
			archSpec.Present = true
			archSpec.Path = specRes.SpecPath
			if specRes.Metadata != nil {
				archSpec.Revision = specRes.Metadata.Revision
				archSpec.UpdatedAt = specRes.Metadata.UpdatedAt
				archSpec.OwnerCheckinRequired = specRes.Metadata.OwnerCheckinRequired
			}
		}
	}

	var activeAudits []CompactAuditSummary
	if gitTop != "" && strings.TrimSpace(branch) != "" && !strings.EqualFold(branch, "HEAD") {
		if sessions, paths, aerr := sweepreceipt.ListBranchAuditSessions(storeRepo, branch, resolveOpts); aerr == nil && len(sessions) > 0 {
			activeAudits = make([]CompactAuditSummary, 0, len(sessions))
			for i, s := range sessions {
				if s == nil {
					continue
				}
				var pending, carried, clean, withFindings int
				for _, l := range s.Lanes {
					switch l.Status {
					case sweepreceipt.AuditLaneStatusClean:
						clean++
					case sweepreceipt.AuditLaneStatusCarriedForward:
						carried++
					case sweepreceipt.AuditLaneStatusFindings:
						withFindings++
					default:
						pending++
					}
				}
				sessPath := ""
				if i < len(paths) {
					sessPath = paths[i]
				}
				activeAudits = append(activeAudits, CompactAuditSummary{
					Rubric:              s.Rubric,
					RubricKey:           s.RubricKey,
					Round:               s.Round,
					Converged:           s.Converged,
					PendingLanes:        pending,
					CarriedForwardLanes: carried,
					CleanLanes:          clean,
					FindingsLanes:       withFindings,
					TotalLanes:          len(s.Lanes),
					SessionPath:         sessPath,
				})
			}
		}
	}

	var compactionLedger *CompactLedgerSummary
	if !isCompactionHookDisabled(opts.Env) {
		effectiveConvID := firstNonEmptyString(opts.ConversationID, opts.SessionID)
		isSubagent := strings.TrimSpace(opts.AgentType) != "" || isNonLeadAntigravitySession(opts.Format, opts.Env, effectiveConvID)
		if strings.TrimSpace(opts.TranscriptPath) != "" || effectiveConvID != "" {
			var isSubEnv bool
			compactionLedger, isSubEnv = loadSubagentCompactLedgerSummary(storeRepo, opts.TranscriptPath, effectiveConvID, opts.Format, cfg, resolveOpts)
			if isSubEnv {
				isSubagent = true
			}
		}
		if compactionLedger == nil && !isSubagent {
			hasUserConfigMasked := false
			for _, w := range userConfigWarnings {
				if strings.Contains(w, "user_config_masked") {
					hasUserConfigMasked = true
					break
				}
			}
			if !hasUserConfigMasked {
				allowCoordConvID := effectiveConvID != "" &&
					!(strings.EqualFold(strings.TrimSpace(opts.Format), HookFormatAntigravity) &&
						strings.EqualFold(event, GuardEventSessionStart) &&
						!isAntigravityLeadSession(opts.Env, effectiveConvID))
				coordConvID := ""
				if allowCoordConvID {
					coordConvID = effectiveConvID
				}
				fa := freezeActive
				of := openFindingsCount
				synced, serr := SyncCoordinatorLedgerSnapshot(ctx, storeRepo, CoordinatorSnapshotHints{
					Branch:                branch,
					BaseRef:               effectiveBaseRef,
					ConversationID:        coordConvID,
					RefreshConversationID: allowCoordConvID,
					LastUserInput:         opts.LastUserInput,
					RecordUserDirective:   strings.TrimSpace(opts.LastUserInput) != "",
					NonExemptTreeHash:     verifiedTreeHash,
					FreezeActive:          &fa,
					ReceiptStatus:         receiptStatus,
					RequiredPasses:        verifiedRequiredPasses,
					CompletedPasses:       verifiedCompletedPasses,
					MissingPasses:         verifiedMissingPasses,
					OpenFindingsCount:     &of,
					Harnesses:             opts.Harnesses,
					HomeDir:               opts.HomeDir,
					Config:                cfg,
					Env:                   opts.Env,
					Platform:              opts.Platform,
				})
				if serr == nil && synced != nil {
					compactionLedger = synced
				} else {
					compactionLedger = loadCoordinatorCompactLedgerSummary(storeRepo, branch, coordConvID, cfg, resolveOpts)
				}
			}
		}
	}

	var updateNotice *CompactUpdateNotice
	if event == GuardEventSessionStart && opts.UpdateNoticeChecker != nil {
		if n := opts.UpdateNoticeChecker(cfg, opts); n != nil && strings.TrimSpace(n.LatestVersion) != "" {
			updateNotice = n
		}
	}

	res := &CompactReminderResult{
		OK:                        true,
		Mode:                      cfg.Mode,
		Event:                     event,
		Profile:                   cfg.Profile,
		OrchestrationMode:         cfg.OrchestrationMode,
		PushPolicy:                cfg.Git.PushPolicy,
		DeliveryMode:              cfg.Git.DeliveryMode,
		ModelRouting:              modelRouting,
		CoordinatorModelRouting:   coordRouting,
		CoordinatorSkillPath:      coordSkillPath,
		CoordinatorRecommendation: coordRecPtr,
		TierMap:                   filteredTierMap,
		ArchitectHandoff:          archHandoff,
		ArchitectSpec:             archSpec,
		Workflow:                  compactWF,
		ActiveAudits:              activeAudits,
		CompactionLedger:          compactionLedger,
		UpdateNotice:              updateNotice,
		Branch:                    branch,
		HeadSHA:                   headSHA,
		FreezeActive:              freezeActive,
		ReceiptStatus:             receiptStatus,
		OpenFindingsCount:         openFindingsCount,
		RequiredReads:             requiredReads,
	}
	md := formatCompactReminderMarkdownWithSpecWarning(res, userConfigWarnings, archSpecWarning, coordBinding, cfg.EffectiveCoordinatorAckPause(), cfg.LegacyConfigActive || cfg.LegacySpecialistsActive)
	res.ReminderMarkdown = md
	res.AdditionalContext = md
	if md != "" {
		res.HookSpecificOutput = &ClaudeHookSpecificOutput{
			HookEventName:     event,
			AdditionalContext: md,
		}
	}
	return res, nil
}

// FormatCompactReminderOutput serializes a CompactReminderOutput into the target
// harness wire protocol across all 15 hook-capable formats with secret redaction
// and SetEscapeHTML(false).
func FormatCompactReminderOutput(out CompactReminderOutput, format string) ([]byte, error) {
	norm, err := NormalizeHookFormat(format)
	if err != nil {
		return nil, err
	}
	if norm == "" {
		norm = HookFormatClaude
	}
	red := out.RedactedCopy()
	msg := strings.TrimSpace(red.ReminderMarkdown)
	emptyOrExcluded := red.Mode == config.ModeExcluded || msg == ""

	switch norm {
	case HookFormatAntigravity:
		return FormatAntigravityCompactOutput(&red)

	case HookFormatCopilot:
		if emptyOrExcluded {
			return []byte("{}"), nil
		}
		return prescreens.MarshalJSONNoEscape(map[string]any{
			"additionalContext": msg,
		})

	case HookFormatHermes:
		if emptyOrExcluded {
			return []byte("{}"), nil
		}
		return prescreens.MarshalJSONNoEscape(map[string]any{
			"additional_context": msg,
			"system_message":     msg,
		})

	case HookFormatCursor:
		if emptyOrExcluded {
			return []byte("{}"), nil
		}
		return prescreens.MarshalJSONNoEscape(map[string]any{
			"additional_context": msg,
		})

	case HookFormatCline:
		if emptyOrExcluded {
			return prescreens.MarshalJSONNoEscape(map[string]any{
				"cancel": false,
			})
		}
		return prescreens.MarshalJSONNoEscape(map[string]any{
			"cancel":              false,
			"contextModification": msg,
		})

	default:
		// Claude-compatible formats: claude, codex, junie, qwen, devin, opencode, pi, amp, kiro, factory.
		return red.MarshalJSON()
	}
}
