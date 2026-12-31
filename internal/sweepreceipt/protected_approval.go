package sweepreceipt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	// ProtectedApprovalSchemaVersion is the current on-disk JSON schema version
	// for branch-scoped protected-file approvals.
	ProtectedApprovalSchemaVersion = 1

	protectedApprovalLockFileName = "protected.lock"
)

// BranchProtectedApproval records a persistent, branch-scoped owner approval
// for edits matching bar.protected_files or bar.blocked_new_globs, stored
// externally at `<stateDir>/protected/<branchKey>.json` (0600).
type BranchProtectedApproval struct {
	SchemaVersion int    `json:"schema_version"`
	Branch        string `json:"branch"`
	Reason        string `json:"reason"`
	GrantedAt     string `json:"granted_at"`
	Action        string `json:"action"` // "protected-file" or "all"
}

// RedactedCopy returns a non-mutating copy of BranchProtectedApproval with
// defense-in-depth secret redaction applied to every string field.
func (a *BranchProtectedApproval) RedactedCopy() BranchProtectedApproval {
	if a == nil {
		return BranchProtectedApproval{}
	}
	return BranchProtectedApproval{
		SchemaVersion: a.SchemaVersion,
		Branch:        prescreens.RedactSecretsInText(a.Branch),
		Reason:        prescreens.RedactSecretsInText(a.Reason),
		GrantedAt:     prescreens.RedactSecretsInText(a.GrantedAt),
		Action:        prescreens.RedactSecretsInText(a.Action),
	}
}

type branchProtectedApprovalAlias BranchProtectedApproval

// MarshalJSON serializes BranchProtectedApproval using SetEscapeHTML(false)
// and single-pass defense-in-depth secret redaction.
func (a BranchProtectedApproval) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(branchProtectedApprovalAlias(a.RedactedCopy()))
}

func protectedStoreDir(loc storeLocation) string {
	return filepath.Join(filepath.Dir(loc.storeDir), "protected")
}

// ResolveCurrentBranchPureFS resolves the enclosing git root and current named
// branch via pure-FS control directory and bounded HEAD inspection (zero git
// subprocesses). Returns (gitRoot, "") on detached HEAD, non-branch refs, or
// invalid branch names, and ("", "") outside a git repository.
func ResolveCurrentBranchPureFS(repoRoot string) (gitRoot, branch string) {
	gitRoots := gitutil.ResolveGitControlDirsPureFS(repoRoot)
	if strings.TrimSpace(gitRoots.GitRoot) == "" || strings.TrimSpace(gitRoots.GitDir) == "" {
		return "", ""
	}
	headLine, ok := gitutil.ReadBoundedGitPointerLine(gitRoots.GitDir, "HEAD")
	if !ok || len(headLine) < 4 || !strings.EqualFold(headLine[:4], "ref:") {
		return gitRoots.GitRoot, ""
	}
	target := strings.TrimLeft(headLine[4:], " \t")
	const headsPrefix = "refs/heads/"
	if !strings.HasPrefix(target, headsPrefix) {
		return gitRoots.GitRoot, ""
	}
	branchName := strings.TrimRight(target[len(headsPrefix):], " \t")
	if branchName == "" || gitutil.ValidateGitRef(branchName) != nil {
		return gitRoots.GitRoot, ""
	}
	return gitRoots.GitRoot, branchName
}

func branchNamesEqual(a, b string) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isValidProtectedApprovalAction(action string) bool {
	return action == AllowActionProtectedFile || action == AllowActionAll
}

// GrantBranchProtectedApproval atomically persists a branch-scoped protected
// file approval record at `<stateDir>/protected/<branchKey>.json` (0700 dir,
// 0600 file). Rejects config.ModeExcluded fail-closed.
func GrantBranchProtectedApproval(
	repoRoot, mode, branch, action, reason string,
	resolveOpts config.ResolveOptions,
	nowFn func() time.Time,
) (string, *BranchProtectedApproval, error) {
	if mode == config.ModeExcluded {
		return "", nil, newReceiptError("directory is excluded by user config (projectless.exclude_paths)")
	}
	cleanBranch := strings.TrimSpace(branch)
	branchKey, err := SpecBranchKey(cleanBranch)
	if err != nil {
		return "", nil, err
	}
	cleanAction := strings.TrimSpace(action)
	if !isValidProtectedApprovalAction(cleanAction) {
		return "", nil, newReceiptError(
			"invalid branch protected approval action %q (expected %s or %s)",
			prescreens.RedactSecretsInText(action),
			AllowActionProtectedFile,
			AllowActionAll,
		)
	}
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		return "", nil, newReceiptError("protected approval reason must be non-empty")
	}
	if utf8.RuneCountInString(cleanReason) > maxReasonRunes {
		return "", nil, newReceiptError("protected approval reason exceeds maximum length of %d characters", maxReasonRunes)
	}

	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return "", nil, err
	}
	protDir := protectedStoreDir(loc)

	if nowFn == nil {
		nowFn = time.Now
	}

	unlock, err := acquireLockAt(context.Background(), protDir, protectedApprovalLockFileName, "protected approval lock", nowFn)
	if err != nil {
		return "", nil, err
	}
	defer unlock()

	approval := &BranchProtectedApproval{
		SchemaVersion: ProtectedApprovalSchemaVersion,
		Branch:        cleanBranch,
		Reason:        cleanReason,
		GrantedAt:     nowFn().UTC().Format(time.RFC3339),
		Action:        cleanAction,
	}

	payload, merr := prescreens.MarshalJSONNoEscape(approval)
	if merr != nil {
		return "", nil, wrapReceiptError(merr, "unable to encode protected approval JSON: %s", prescreens.RedactSecretsInText(merr.Error()))
	}
	needsNewline := len(payload) == 0 || payload[len(payload)-1] != '\n'
	finalLen := int64(len(payload))
	if needsNewline {
		finalLen++
	}
	if finalLen > maxReceiptBytes {
		return "", nil, newReceiptError("protected approval JSON exceeds maximum size of %d bytes (got %d bytes)", maxReceiptBytes, finalLen)
	}
	if needsNewline {
		withNL := make([]byte, len(payload)+1)
		copy(withNL, payload)
		withNL[len(payload)] = '\n'
		payload = withNL
	}

	if err := os.MkdirAll(protDir, receiptStoreDirPerm); err != nil {
		return "", nil, wrapReceiptError(err, "unable to prepare protected approval store: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	fullPath := filepath.Join(protDir, branchKey+".json")
	if werr := fsutil.WriteFileAtomic(fullPath, payload, receiptStoreFilePerm); werr != nil {
		return "", nil, wrapReceiptError(werr, "unable to persist protected approval: %s", prescreens.RedactSecretsInText(werr.Error()))
	}
	return fullPath, approval, nil
}

// ReadBranchProtectedApproval performs a pure-FS read-only lookup of the
// branch-scoped protected-file approval at `<stateDir>/protected/<branchKey>.json`
// without creating directories on disk. Returns (nil, false, nil) with zero
// disk I/O when mode == config.ModeExcluded or branch is empty. Fails closed
// on corrupt JSON, unsupported schema_version, invalid action, or branch mismatch.
func ReadBranchProtectedApproval(
	repoRoot, mode, branch string,
	resolveOpts config.ResolveOptions,
) (*BranchProtectedApproval, bool, error) {
	if mode == config.ModeExcluded {
		return nil, false, nil
	}
	cleanBranch := strings.TrimSpace(branch)
	if cleanBranch == "" {
		return nil, false, nil
	}
	branchKey, err := SpecBranchKey(cleanBranch)
	if err != nil {
		return nil, false, err
	}
	loc, _, err := resolveStoreLocationForMode(repoRoot, mode, resolveOpts)
	if err != nil {
		return nil, false, err
	}
	fullPath := filepath.Join(protectedStoreDir(loc), branchKey+".json")
	rawText, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxReceiptBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, wrapReceiptError(
			readErr,
			"unable to read protected approval %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
		)
	}

	var approval BranchProtectedApproval
	if jerr := json.Unmarshal([]byte(rawText), &approval); jerr != nil {
		return nil, false, wrapReceiptError(
			jerr,
			"corrupt protected approval JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if approval.SchemaVersion != ProtectedApprovalSchemaVersion {
		return nil, false, newReceiptError(
			"unsupported protected approval schema_version %d at %s",
			approval.SchemaVersion,
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	if !isValidProtectedApprovalAction(approval.Action) {
		return nil, false, newReceiptError(
			"corrupt protected approval action %q at %s",
			prescreens.RedactSecretsInText(approval.Action),
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	if !branchNamesEqual(approval.Branch, cleanBranch) {
		return nil, false, newReceiptError(
			"protected approval branch mismatch at %s (expected %q, got %q)",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(cleanBranch),
			prescreens.RedactSecretsInText(approval.Branch),
		)
	}
	return &approval, true, nil
}
