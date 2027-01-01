package sweepreceipt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

func auditStoreDir(loc storeLocation) string {
	return filepath.Join(filepath.Dir(loc.storeDir), "audits")
}

// ResolveAuditStoreDir computes the external, zero-footprint audit session
// directory for repoRoot (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/audits`
// on POSIX, `%LOCALAPPDATA%\maldrek\repos\<repo-id>\audits` on Windows),
// strictly respecting resolveOpts.HomeDir without creating directories on disk.
func ResolveAuditStoreDir(repoRoot string, resolveOpts config.ResolveOptions) (string, error) {
	loc, err := resolveStoreLocation(repoRoot, resolveOpts)
	if err != nil {
		return "", err
	}
	return auditStoreDir(loc), nil
}

func validateRubricKey(rubricKey string) error {
	if rubricKey == "" {
		return newReceiptError("audit rubric_key must not be empty")
	}
	if strings.Contains(rubricKey, "..") || strings.ContainsAny(rubricKey, `/\`) {
		return newReceiptError("invalid audit rubric_key %q", prescreens.RedactSecretsInText(rubricKey))
	}
	return nil
}

// AuditSessionPath returns `<auditsDir>/<branchKey>--<rubricKey>.json`.
func AuditSessionPath(auditsDir, branch, rubricKey string) (string, error) {
	branchKey, err := SpecBranchKey(branch)
	if err != nil {
		return "", err
	}
	if err := validateRubricKey(rubricKey); err != nil {
		return "", err
	}
	return filepath.Join(auditsDir, branchKey+"--"+rubricKey+".json"), nil
}

func readAuditSessionFile(fullPath, rubricHint string) (*AuditSession, bool, error) {
	rawText, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxAuditSessionBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, wrapReceiptError(
			readErr,
			"unable to read audit session %s: %s (run 'maldrek audit clear --rubric %s' to reset)",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
			prescreens.RedactSecretsInText(rubricHint),
		)
	}
	var session AuditSession
	if jerr := json.Unmarshal([]byte(rawText), &session); jerr != nil {
		return nil, false, wrapReceiptError(
			jerr,
			"corrupt audit session JSON at %s: %s (run 'maldrek audit clear --rubric %s' to reset)",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
			prescreens.RedactSecretsInText(rubricHint),
		)
	}
	if session.SchemaVersion != AuditSessionSchemaVersion {
		return nil, false, newReceiptError(
			"unsupported audit session schema_version %d at %s (run 'maldrek audit clear --rubric %s' to reset)",
			session.SchemaVersion,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(rubricHint),
		)
	}
	if session.ScopePatterns == nil {
		session.ScopePatterns = []string{}
	}
	if session.Lanes == nil {
		session.Lanes = []AuditLaneRecord{}
	}
	for i := range session.Lanes {
		if session.Lanes[i].Subsystems == nil {
			session.Lanes[i].Subsystems = []string{}
		}
		if session.Lanes[i].Files == nil {
			session.Lanes[i].Files = []string{}
		}
	}
	return &session, true, nil
}

func writeAuditSessionFile(fullPath string, session *AuditSession) error {
	if session == nil {
		return newReceiptError("audit session must not be nil")
	}
	payload, merr := prescreens.MarshalJSONNoEscape(session)
	if merr != nil {
		return wrapReceiptError(merr, "unable to encode audit session JSON: %s", prescreens.RedactSecretsInText(merr.Error()))
	}
	if len(payload) == 0 || payload[len(payload)-1] != '\n' {
		payload = append(payload, '\n')
	}
	if int64(len(payload)) > maxAuditSessionBytes {
		return newReceiptError(
			"audit session JSON exceeds maximum size of %d bytes (got %d bytes)",
			maxAuditSessionBytes,
			len(payload),
		)
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), receiptStoreDirPerm); err != nil {
		return wrapReceiptError(err, "unable to prepare audit store directory: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	if werr := fsutil.WriteFileAtomic(fullPath, payload, receiptStoreFilePerm); werr != nil {
		return wrapReceiptError(werr, "unable to persist audit session: %s", prescreens.RedactSecretsInText(werr.Error()))
	}
	return nil
}

// UpsertAuditSession creates or updates a branch/rubric audit session under
// audit.lock, merging existing CleanHashes so unchanged clean lanes become
// carried_forward even if lane indexes shift. Round increments only when an
// existing session is updated and at least one lane hash, rubric hash, or spec
// hash changed.
func UpsertAuditSession(
	ctx context.Context,
	repoRoot string,
	mode string,
	resolveOpts config.ResolveOptions,
	input AuditSession,
) (*AuditSession, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if mode == config.ModeExcluded {
		return nil, "", newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	if len(input.Lanes) > maxAuditLanes {
		return nil, "", newReceiptError("audit session has %d lanes, exceeding maximum of %d", len(input.Lanes), maxAuditLanes)
	}
	rubricKey := strings.TrimSpace(input.RubricKey)
	if rubricKey == "" {
		rubricKey = AuditRubricKey(input.Rubric)
	}
	if err := validateRubricKey(rubricKey); err != nil {
		return nil, "", err
	}

	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return nil, "", err
	}
	auditsDir := auditStoreDir(loc)
	sessionPath, err := AuditSessionPath(auditsDir, input.Branch, rubricKey)
	if err != nil {
		return nil, "", err
	}

	unlock, err := acquireLockAt(ctx, auditsDir, auditLockFileName, "audit store lock", time.Now)
	if err != nil {
		return nil, "", err
	}
	defer unlock()

	existing, found, err := readAuditSessionFile(sessionPath, rubricKey)
	if err != nil {
		return nil, "", err
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	cleanHashes := make(map[string]AuditCleanVerdict)
	if found && existing != nil && len(existing.CleanHashes) > 0 {
		for k, v := range existing.CleanHashes {
			cleanHashes[k] = v
		}
	}

	nextLanes := make([]AuditLaneRecord, len(input.Lanes))
	nextHashSet := make(map[string]bool, len(input.Lanes))
	for i, inLane := range input.Lanes {
		subs := inLane.Subsystems
		if subs == nil {
			subs = []string{}
		}
		files := inLane.Files
		if files == nil {
			files = []string{}
		}
		nextHashSet[inLane.LaneHash] = true
		rec := AuditLaneRecord{
			LaneID:     inLane.LaneID,
			Subsystems: subs,
			Files:      files,
			TotalBytes: inLane.TotalBytes,
			Oversized:  inLane.Oversized,
			LaneHash:   inLane.LaneHash,
			Status:     AuditLaneStatusPending,
			Findings:   0,
		}
		if verdict, ok := cleanHashes[inLane.LaneHash]; ok {
			rec.Status = AuditLaneStatusCarriedForward
			rec.CarriedFromRound = verdict.Round
			rec.CarriedFromLane = verdict.LaneID
			rec.AgentID = verdict.AgentID
			rec.LoadedSkill = verdict.LoadedSkill
			rec.ModelTier = verdict.ModelTier
			rec.Effort = verdict.Effort
			rec.SeverityTally = verdict.SeverityTally
			rec.StampedAt = verdict.StampedAt
		}
		nextLanes[i] = rec
	}

	round := 1
	createdAt := nowStr
	if found && existing != nil {
		if strings.TrimSpace(existing.CreatedAt) != "" {
			createdAt = existing.CreatedAt
		}
		round = existing.Round
		if round < 1 {
			round = 1
		}
		existingHashSet := make(map[string]bool, len(existing.Lanes))
		for _, el := range existing.Lanes {
			existingHashSet[el.LaneHash] = true
		}
		changed := len(existingHashSet) != len(nextHashSet) ||
			existing.RubricSHA256 != input.RubricSHA256 ||
			existing.SpecSHA256 != input.SpecSHA256
		if !changed {
			for h := range nextHashSet {
				if !existingHashSet[h] {
					changed = true
					break
				}
			}
		}
		if changed {
			round++
		}
	}

	scopePatterns := input.ScopePatterns
	if scopePatterns == nil {
		scopePatterns = []string{}
	}
	repoID := input.RepoID
	if repoID == "" {
		repoID = loc.repoID
	}

	saved := &AuditSession{
		SchemaVersion: AuditSessionSchemaVersion,
		RepoID:        repoID,
		Branch:        input.Branch,
		BaseRef:       input.BaseRef,
		HeadSHA:       input.HeadSHA,
		Rubric:        input.Rubric,
		RubricKey:     rubricKey,
		RubricSHA256:  input.RubricSHA256,
		SpecSHA256:    input.SpecSHA256,
		ScopeMode:     input.ScopeMode,
		ScopePatterns: scopePatterns,
		Round:         round,
		Converged:     computeAuditConverged(nextLanes),
		Lanes:         nextLanes,
		CleanHashes:   cleanHashes,
		CreatedAt:     createdAt,
		UpdatedAt:     nowStr,
	}

	if err := writeAuditSessionFile(sessionPath, saved); err != nil {
		return nil, "", err
	}
	return saved, sessionPath, nil
}

// LoadAuditSession reads a single branch/rubric audit session without creating
// directories on disk.
func LoadAuditSession(repoRoot, mode, branch, rubricKey string, resolveOpts config.ResolveOptions) (*AuditSession, string, bool, error) {
	if mode == config.ModeExcluded {
		return nil, "", false, nil
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return nil, "", false, err
	}
	sessionPath, err := AuditSessionPath(auditStoreDir(loc), branch, rubricKey)
	if err != nil {
		return nil, "", false, err
	}
	session, found, err := readAuditSessionFile(sessionPath, rubricKey)
	if err != nil {
		return nil, sessionPath, false, err
	}
	return session, sessionPath, found, nil
}

// ListBranchAuditSessions loads all `<branchKey>--*.json` sessions sorted
// deterministically by RubricKey. Returns empty slices when the store or
// matching sessions do not exist.
func ListBranchAuditSessions(repoRoot, mode, branch string, resolveOpts config.ResolveOptions) ([]*AuditSession, []string, error) {
	if mode == config.ModeExcluded {
		return []*AuditSession{}, []string{}, nil
	}
	branchKey, err := SpecBranchKey(branch)
	if err != nil {
		return nil, nil, err
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return nil, nil, err
	}
	auditsDir := auditStoreDir(loc)
	entries, err := os.ReadDir(auditsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []*AuditSession{}, []string{}, nil
		}
		return nil, nil, wrapReceiptError(err, "unable to read audit store %s: %s", prescreens.RedactSecretsInText(auditsDir), prescreens.RedactSecretsInText(err.Error()))
	}

	prefix := branchKey + "--"
	type loadedItem struct {
		session *AuditSession
		path    string
	}
	var items []loadedItem
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		rubricHint := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
		fullPath := filepath.Join(auditsDir, name)
		session, found, rerr := readAuditSessionFile(fullPath, rubricHint)
		if rerr != nil {
			return nil, nil, rerr
		}
		if !found || session == nil {
			continue
		}
		items = append(items, loadedItem{session: session, path: fullPath})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].session.RubricKey < items[j].session.RubricKey
	})

	sessions := make([]*AuditSession, len(items))
	paths := make([]string, len(items))
	for i, it := range items {
		sessions[i] = it.session
		paths[i] = it.path
	}
	return sessions, paths, nil
}

// ClearAuditSessions removes a single rubric session or all sessions for a
// branch (or all branches when --all and --branch is empty) under audit.lock,
// using symlink-safe regular-file checks.
func ClearAuditSessions(ctx context.Context, repoRoot string, opts AuditClearOptions) (*AuditClearResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Mode == config.ModeExcluded {
		return &AuditClearResult{
			OK:           true,
			Mode:         config.ModeExcluded,
			DryRun:       opts.DryRun,
			RemovedPaths: []string{},
		}, nil
	}
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, opts.Mode, resolveOpts)
	if err != nil {
		return nil, err
	}
	auditsDir := auditStoreDir(loc)
	mode := opts.Mode
	if mode == "" {
		mode = config.ModeGlobal
	}

	dirInfo, statErr := os.Lstat(auditsDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return &AuditClearResult{
				OK:           true,
				Mode:         mode,
				DryRun:       opts.DryRun,
				RemovedPaths: []string{},
			}, nil
		}
		return nil, wrapReceiptError(statErr, "unable to inspect audit store %s: %s", prescreens.RedactSecretsInText(auditsDir), prescreens.RedactSecretsInText(statErr.Error()))
	}
	if fsutil.IsInfoSymlinkOrJunction(dirInfo) {
		return nil, newReceiptError("refusing to clear symlink or junction audit store at %s", prescreens.RedactSecretsInText(auditsDir))
	}
	if !dirInfo.IsDir() {
		return nil, newReceiptError("audit store path %s is not a directory", prescreens.RedactSecretsInText(auditsDir))
	}

	unlock, err := acquireLockAt(ctx, auditsDir, auditLockFileName, "audit store lock", time.Now)
	if err != nil {
		return nil, err
	}
	defer unlock()

	var targets []string
	if opts.All {
		entries, rerr := os.ReadDir(auditsDir)
		if rerr != nil {
			if errors.Is(rerr, os.ErrNotExist) {
				return &AuditClearResult{
					OK:           true,
					Mode:         mode,
					DryRun:       opts.DryRun,
					RemovedPaths: []string{},
				}, nil
			}
			return nil, wrapReceiptError(rerr, "unable to read audit store %s: %s", prescreens.RedactSecretsInText(auditsDir), prescreens.RedactSecretsInText(rerr.Error()))
		}
		var prefix string
		if strings.TrimSpace(opts.Branch) != "" {
			branchKey, berr := SpecBranchKey(opts.Branch)
			if berr != nil {
				return nil, berr
			}
			prefix = branchKey + "--"
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			if prefix != "" && !strings.HasPrefix(name, prefix) {
				continue
			}
			targets = append(targets, filepath.Join(auditsDir, name))
		}
		sort.Strings(targets)
	} else {
		rubricKey := strings.TrimSpace(opts.RubricKey)
		if rubricKey == "" {
			if strings.TrimSpace(opts.Rubric) == "" {
				return nil, newReceiptError("either --rubric or --all is required")
			}
			rubricKey = AuditRubricKey(opts.Rubric)
		}
		targetPath, perr := AuditSessionPath(auditsDir, opts.Branch, rubricKey)
		if perr != nil {
			return nil, perr
		}
		targets = []string{targetPath}
	}

	removed := make([]string, 0, len(targets))
	for _, target := range targets {
		if opts.DryRun {
			info, serr := os.Lstat(target)
			if errors.Is(serr, os.ErrNotExist) {
				continue
			}
			if serr != nil {
				return nil, wrapReceiptError(serr, "unable to stat audit session %s: %s", prescreens.RedactSecretsInText(target), prescreens.RedactSecretsInText(serr.Error()))
			}
			if fsutil.IsInfoSymlinkOrJunction(info) {
				return nil, newReceiptError("refusing to remove symlink or junction at %s", prescreens.RedactSecretsInText(target))
			}
			if !info.Mode().IsRegular() {
				return nil, newReceiptError("refusing to remove non-regular audit session at %s", prescreens.RedactSecretsInText(target))
			}
			removed = append(removed, target)
			continue
		}
		_, didRemove, rmErr := fsutil.RemoveFileNoFollow(target)
		if rmErr != nil {
			return nil, wrapReceiptError(rmErr, "unable to remove audit session %s: %s", prescreens.RedactSecretsInText(target), prescreens.RedactSecretsInText(rmErr.Error()))
		}
		if didRemove {
			removed = append(removed, target)
		}
	}

	return &AuditClearResult{
		OK:           true,
		Mode:         mode,
		DryRun:       opts.DryRun,
		RemovedCount: len(removed),
		RemovedPaths: removed,
	}, nil
}
