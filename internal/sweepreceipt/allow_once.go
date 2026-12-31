package sweepreceipt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	allowOnceFileName     = "allow_once.json"
	allowOnceLockFileName = "allow_once.lock"
	allowOnceLockTimeout  = 10 * time.Second
	// AllowOnceLockStaleAge is the threshold after which stale lock files may be reaped.
	AllowOnceLockStaleAge  = 15 * time.Second
	allowOnceLockStaleAge  = AllowOnceLockStaleAge
	allowOnceLockSleepBase = 2 * time.Millisecond
	allowOnceLockSleepMax  = 25 * time.Millisecond
	allowOnceUnlockRetries = 5

	winErrAccessDenied     = syscall.Errno(5)
	winErrSharingViolation = syscall.Errno(32)
	winErrLockViolation    = syscall.Errno(33)

	// Valid single-use escape-hatch action identifiers.
	AllowActionLeadEdit         = "lead-edit"
	AllowActionGitMutate        = "git-mutate"
	AllowActionProtectedFile    = "protected-file"
	AllowActionModelInherit     = "model-inherit"
	AllowActionArchitectSpec    = "architect-spec"
	AllowActionWorkflowOverride = "workflow-override"
	AllowActionAll              = "all"

	// Default and maximum TTL bounds for single-use escape-hatch tokens.
	DefaultAllowOnceTTL = 10 * time.Minute
	MaxAllowOnceTTL     = 60 * time.Minute

	// allowOnceDuplicateHookGrace is the short grace window during which an
	// identical PreToolUse call (exact same CallFingerprint and matching action)
	// may re-pass after the first hook marks allow_once.json consumed, handling
	// harnesses where both user-level and repo-level hooks fire for one call.
	allowOnceDuplicateHookGrace = 5 * time.Second
)

var (
	// ValidAllowActions lists all supported single-use escape-hatch actions in canonical order.
	ValidAllowActions = []string{
		AllowActionLeadEdit,
		AllowActionGitMutate,
		AllowActionProtectedFile,
		AllowActionModelInherit,
		AllowActionArchitectSpec,
		AllowActionWorkflowOverride,
		AllowActionAll,
	}

	validAllowActionSet = map[string]bool{
		AllowActionLeadEdit:         true,
		AllowActionGitMutate:        true,
		AllowActionProtectedFile:    true,
		AllowActionModelInherit:     true,
		AllowActionArchitectSpec:    true,
		AllowActionWorkflowOverride: true,
		AllowActionAll:              true,
	}
)

// IsOwnerTerminalOnlyAllowAction reports whether action is reserved strictly
// for owner-terminal grant and may never be granted or self-bypassed by agents.
func IsOwnerTerminalOnlyAllowAction(action string) bool {
	return strings.TrimSpace(action) == AllowActionWorkflowOverride
}

// allowOnceTokenMatchesAction reports whether a persisted token action satisfies
// cleanAction. Owner-terminal-only actions require an exact match and are never
// satisfied by AllowActionAll.
func allowOnceTokenMatchesAction(tokAction, cleanAction string) bool {
	if IsOwnerTerminalOnlyAllowAction(cleanAction) {
		return tokAction == cleanAction
	}
	return tokAction == AllowActionAll || tokAction == cleanAction
}

// AllowOnceToken is the persisted external single-use, time-bounded escape-hatch
// token stored at `<storeDir>/allow_once.json`.
type AllowOnceToken struct {
	SchemaVersion    int    `json:"schema_version"`
	Action           string `json:"action"`
	Reason           string `json:"reason"`
	CreatedAt        string `json:"created_at"`
	ExpiresAt        string `json:"expires_at"`
	ConsumedAt       string `json:"consumed_at,omitempty"`
	ConsumedCallHash string `json:"consumed_call_hash,omitempty"`
	ConsumedAction   string `json:"consumed_action,omitempty"`
}

// RedactedCopy returns a non-mutating copy of AllowOnceToken with
// defense-in-depth secret redaction applied to every string field.
func (t *AllowOnceToken) RedactedCopy() AllowOnceToken {
	if t == nil {
		return AllowOnceToken{}
	}
	return AllowOnceToken{
		SchemaVersion:    t.SchemaVersion,
		Action:           prescreens.RedactSecretsInText(t.Action),
		Reason:           prescreens.RedactSecretsInText(t.Reason),
		CreatedAt:        prescreens.RedactSecretsInText(t.CreatedAt),
		ExpiresAt:        prescreens.RedactSecretsInText(t.ExpiresAt),
		ConsumedAt:       prescreens.RedactSecretsInText(t.ConsumedAt),
		ConsumedCallHash: prescreens.RedactSecretsInText(t.ConsumedCallHash),
		ConsumedAction:   prescreens.RedactSecretsInText(t.ConsumedAction),
	}
}

type allowOnceTokenAlias AllowOnceToken

// MarshalJSON serializes AllowOnceToken using SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (t AllowOnceToken) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(allowOnceTokenAlias(t.RedactedCopy()))
}

// AllowOnceOptions configures GrantAllowOnce and ConsumeAllowOnce.
type AllowOnceOptions struct {
	Action          string            `json:"action,omitempty"`
	Reason          string            `json:"reason,omitempty"`
	TTL             time.Duration     `json:"ttl,omitempty"`
	HomeDir         string            `json:"home_dir,omitempty"`
	CallFingerprint string            `json:"call_fingerprint,omitempty"`
	Config          *config.Config    `json:"-"`
	Env             map[string]string `json:"-"`
	Platform        string            `json:"-"`
	Now             func() time.Time  `json:"-"`
}

// AllowOnceResult is the structured result returned by GrantAllowOnce and
// ConsumeAllowOnce.
type AllowOnceResult struct {
	OK                 bool            `json:"ok"`
	Mode               string          `json:"mode"`
	Granted            bool            `json:"granted"`
	Consumed           bool            `json:"consumed"`
	TokenPath          string          `json:"token_path,omitempty"`
	Token              *AllowOnceToken `json:"token,omitempty"`
	BranchScoped       bool            `json:"branch_scoped,omitempty"`
	Branch             string          `json:"branch,omitempty"`
	BranchApprovalPath string          `json:"branch_approval_path,omitempty"`
}

// RedactedCopy returns a deep, non-mutating copy of AllowOnceResult with
// defense-in-depth secret redaction across all string fields.
func (r *AllowOnceResult) RedactedCopy() AllowOnceResult {
	if r == nil {
		return AllowOnceResult{}
	}
	var tokenOut *AllowOnceToken
	if r.Token != nil {
		tk := r.Token.RedactedCopy()
		tokenOut = &tk
	}
	return AllowOnceResult{
		OK:                 r.OK,
		Mode:               prescreens.RedactSecretsInText(r.Mode),
		Granted:            r.Granted,
		Consumed:           r.Consumed,
		TokenPath:          prescreens.RedactSecretsInText(r.TokenPath),
		Token:              tokenOut,
		BranchScoped:       r.BranchScoped,
		Branch:             prescreens.RedactSecretsInText(r.Branch),
		BranchApprovalPath: prescreens.RedactSecretsInText(r.BranchApprovalPath),
	}
}

// MarshalJSON serializes AllowOnceResult using SetEscapeHTML(false) and
// single-pass defense-in-depth secret redaction.
func (r AllowOnceResult) MarshalJSON() ([]byte, error) {
	rc := r.RedactedCopy()
	var token *allowOnceTokenAlias
	if rc.Token != nil {
		tk := allowOnceTokenAlias(*rc.Token)
		token = &tk
	}
	wire := struct {
		OK                 bool                 `json:"ok"`
		Mode               string               `json:"mode"`
		Granted            bool                 `json:"granted"`
		Consumed           bool                 `json:"consumed"`
		TokenPath          string               `json:"token_path,omitempty"`
		Token              *allowOnceTokenAlias `json:"token,omitempty"`
		BranchScoped       bool                 `json:"branch_scoped,omitempty"`
		Branch             string               `json:"branch,omitempty"`
		BranchApprovalPath string               `json:"branch_approval_path,omitempty"`
	}{
		OK:                 rc.OK,
		Mode:               rc.Mode,
		Granted:            rc.Granted,
		Consumed:           rc.Consumed,
		TokenPath:          rc.TokenPath,
		Token:              token,
		BranchScoped:       rc.BranchScoped,
		Branch:             rc.Branch,
		BranchApprovalPath: rc.BranchApprovalPath,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// GrantAllowOnce creates and atomically persists a single-use, time-bounded
// escape-hatch token (`allow_once.json`, 0600) in the external sweep store.
// Rejects config.ModeExcluded fail-closed and requires a non-empty Reason,
// valid Action, and valid TTL (0 defaults to 10m; must be > 0 and <= 60m).
func GrantAllowOnce(ctx context.Context, repoRoot string, opts AllowOnceOptions) (*AllowOnceResult, error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	_, cfg, err := prepareMutatingReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, true)
	if err != nil {
		return nil, err
	}

	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		return nil, newReceiptError("allow-once reason must be non-empty")
	}
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		return nil, newReceiptError("allow-once reason exceeds maximum length of %d characters", maxReasonRunes)
	}

	action := strings.TrimSpace(opts.Action)
	if action == "" {
		action = AllowActionAll
	}
	if !validAllowActionSet[action] {
		return nil, newReceiptError(
			"invalid allow-once action %q (expected one of %s)",
			prescreens.RedactSecretsInText(opts.Action),
			strings.Join(ValidAllowActions, ", "),
		)
	}

	ttl := opts.TTL
	if ttl == 0 {
		ttl = DefaultAllowOnceTTL
	}
	if ttl <= 0 || ttl > MaxAllowOnceTTL {
		return nil, newReceiptError("allow-once ttl must be > 0 and <= %s (got %s)", MaxAllowOnceTTL, ttl)
	}

	loc, storeRepo, err := resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	if err != nil {
		return nil, err
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	_, branch := ResolveCurrentBranchPureFS(storeRepo)
	if branch != "" && action == AllowActionProtectedFile {
		branchApprovalPath, _, berr := GrantBranchProtectedApproval(storeRepo, cfg.Mode, branch, action, reason, resolveOpts, nowFn)
		if berr != nil {
			return nil, berr
		}
		return &AllowOnceResult{
			OK:                 true,
			Mode:               cfg.Mode,
			Granted:            true,
			Consumed:           false,
			BranchScoped:       true,
			Branch:             branch,
			BranchApprovalPath: branchApprovalPath,
		}, nil
	}

	unlock, err := acquireStoreLock(ctx, loc, allowOnceLockFileName, "allow-once lock", nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	now := nowFn().UTC()
	tok := &AllowOnceToken{
		SchemaVersion: CurrentSchemaVersion,
		Action:        action,
		Reason:        reason,
		CreatedAt:     now.Format(time.RFC3339),
		ExpiresAt:     now.Add(ttl).Format(time.RFC3339),
	}

	tokenPath, err := writeJSONToStore(loc, allowOnceFileName, "allow-once token", tok)
	if err != nil {
		return nil, err
	}
	res := &AllowOnceResult{
		OK:        true,
		Mode:      cfg.Mode,
		Granted:   true,
		Consumed:  false,
		TokenPath: tokenPath,
		Token:     tok,
	}
	if branch != "" && action == AllowActionAll {
		branchApprovalPath, _, berr := GrantBranchProtectedApproval(storeRepo, cfg.Mode, branch, action, reason, resolveOpts, nowFn)
		if berr != nil {
			return nil, berr
		}
		res.BranchScoped = true
		res.Branch = branch
		res.BranchApprovalPath = branchApprovalPath
	}
	return res, nil
}

// ConsumeAllowOnce checks and atomically consumes a single-use escape-hatch
// token (`allow_once.json`) inside the verified os.Root external sweep store
// if present, unexpired, and matching action (or AllowActionAll for non-owner-only
// actions). Removes expired stale tokens automatically. Honors config.ModeExcluded
// without I/O.
func ConsumeAllowOnce(ctx context.Context, repoRoot string, action string, opts AllowOnceOptions) (*AllowOnceResult, error) {
	resolveOpts := config.ResolveOptions{
		HomeDir:  opts.HomeDir,
		Env:      opts.Env,
		Platform: opts.Platform,
	}
	_, cfg, excluded, err := prepareReceiptConfig(ctx, repoRoot, opts.Config, resolveOpts, true)
	if err != nil {
		return nil, err
	}
	if excluded {
		return &AllowOnceResult{
			OK:       true,
			Mode:     config.ModeExcluded,
			Consumed: false,
		}, nil
	}

	cleanAction := strings.TrimSpace(action)
	if !validAllowActionSet[cleanAction] {
		return nil, newReceiptError(
			"invalid allow-once action %q (expected one of %s)",
			prescreens.RedactSecretsInText(action),
			strings.Join(ValidAllowActions, ", "),
		)
	}

	loc, _, err := resolveStoreLocationForMode(repoRoot, cfg.Mode, resolveOpts)
	if err != nil {
		return nil, err
	}

	fullPath := filepath.Join(loc.storeDir, allowOnceFileName)
	if _, err := os.Stat(loc.storeDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &AllowOnceResult{
				OK:        true,
				Mode:      cfg.Mode,
				Consumed:  false,
				TokenPath: fullPath,
			}, nil
		}
		return nil, wrapReceiptError(err, "unable to inspect sweep receipt store: %s", prescreens.RedactSecretsInText(err.Error()))
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	unlock, err := acquireStoreLock(ctx, loc, allowOnceLockFileName, "allow-once lock", nowFn)
	if err != nil {
		return nil, err
	}
	defer unlock()

	tok, expiresAt, found, err := readAndValidateAllowOnceToken(fullPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return &AllowOnceResult{
			OK:        true,
			Mode:      cfg.Mode,
			Consumed:  false,
			TokenPath: fullPath,
		}, nil
	}

	now := nowFn().UTC()
	if !now.Before(expiresAt) {
		if _, _, rmErr := removeRegularFileFromStore(loc, allowOnceFileName, "expired allow-once token"); rmErr != nil {
			return nil, rmErr
		}
		return &AllowOnceResult{
			OK:        true,
			Mode:      cfg.Mode,
			Consumed:  false,
			TokenPath: fullPath,
		}, nil
	}

	cleanFP := strings.TrimSpace(opts.CallFingerprint)
	consumedHash := strings.TrimSpace(tok.ConsumedCallHash)
	if consumedHash != "" || strings.TrimSpace(tok.ConsumedAt) != "" || strings.TrimSpace(tok.ConsumedAction) != "" {
		return consumeAlreadyMarkedAllowOnce(loc, fullPath, cfg.Mode, cleanAction, cleanFP, consumedHash, now, tok)
	}
	return consumeFreshAllowOnce(loc, fullPath, cfg.Mode, cleanAction, cleanFP, now, tok)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	if ctx == nil {
		<-timer.C
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func acquireStoreLock(
	ctx context.Context,
	loc storeLocation,
	lockFileName, label string,
	nowFn func() time.Time,
) (func(), error) {
	return acquireLockAt(ctx, loc.storeDir, lockFileName, label, nowFn)
}

func isTransientWindowsLockErr(goos string, err error) bool {
	if goos != "windows" || err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case winErrAccessDenied, winErrSharingViolation, winErrLockViolation:
			return true
		}
	}
	return false
}

func acquireLockAt(
	ctx context.Context,
	dir, lockFileName, label string,
	nowFn func() time.Time,
) (func(), error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	if err := os.MkdirAll(dir, receiptStoreDirPerm); err != nil {
		return nil, wrapReceiptError(err, "unable to prepare store directory: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	lockFullPath := filepath.Join(dir, lockFileName)
	deadline := time.Now().Add(allowOnceLockTimeout)
	sleep := allowOnceLockSleepBase
	reapedStale := false

	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		f, err := os.OpenFile(lockFullPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, receiptStoreFilePerm)
		if err == nil {
			_ = f.Close()
			var unlockOnce sync.Once
			return func() {
				unlockOnce.Do(func() {
					unlockSleep := allowOnceLockSleepBase
					for attempt := 0; attempt < allowOnceUnlockRetries; attempt++ {
						rmErr := os.Remove(lockFullPath)
						if rmErr == nil || errors.Is(rmErr, os.ErrNotExist) || !isTransientWindowsLockErr(runtime.GOOS, rmErr) {
							return
						}
						if attempt+1 < allowOnceUnlockRetries {
							time.Sleep(unlockSleep)
							unlockSleep += allowOnceLockSleepBase
							if unlockSleep > allowOnceLockSleepMax {
								unlockSleep = allowOnceLockSleepMax
							}
						}
					}
				})
			}, nil
		}
		isExist := errors.Is(err, os.ErrExist)
		if !isExist && !isTransientWindowsLockErr(runtime.GOOS, err) {
			return nil, wrapReceiptError(
				err,
				"unable to acquire %s %s: %s",
				label,
				prescreens.RedactSecretsInText(lockFullPath),
				prescreens.RedactSecretsInText(err.Error()),
			)
		}
		if isExist {
			if info, serr := os.Stat(lockFullPath); serr == nil && !reapedStale && nowFn().Sub(info.ModTime()) > allowOnceLockStaleAge {
				reapedStale = true
				_ = os.Remove(lockFullPath)
				continue
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, newReceiptError("timed out waiting for %s %s", label, prescreens.RedactSecretsInText(lockFullPath))
		}
		d := sleep
		if d > remaining {
			d = remaining
		}
		if serr := sleepWithContext(ctx, d); serr != nil {
			return nil, serr
		}
		sleep += allowOnceLockSleepBase
		if sleep > allowOnceLockSleepMax {
			sleep = allowOnceLockSleepMax
		}
	}
}

func readAndValidateAllowOnceToken(fullPath string) (*AllowOnceToken, time.Time, bool, error) {
	rawText, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxReceiptBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil, time.Time{}, false, nil
		}
		return nil, time.Time{}, false, wrapReceiptError(
			readErr,
			"unable to read allow-once token %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
		)
	}

	var tok AllowOnceToken
	if jerr := json.Unmarshal([]byte(rawText), &tok); jerr != nil {
		return nil, time.Time{}, false, wrapReceiptError(
			jerr,
			"corrupt allow-once token JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if tok.SchemaVersion != CurrentSchemaVersion {
		return nil, time.Time{}, false, newReceiptError(
			"unsupported allow-once token schema_version %d at %s",
			tok.SchemaVersion,
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	if !validAllowActionSet[tok.Action] {
		return nil, time.Time{}, false, newReceiptError(
			"corrupt allow-once token action %q at %s",
			prescreens.RedactSecretsInText(tok.Action),
			prescreens.RedactSecretsInText(fullPath),
		)
	}

	expiresAt, perr := time.Parse(time.RFC3339, strings.TrimSpace(tok.ExpiresAt))
	if perr != nil {
		return nil, time.Time{}, false, wrapReceiptError(
			perr,
			"corrupt allow-once token expires_at %q at %s",
			prescreens.RedactSecretsInText(tok.ExpiresAt),
			prescreens.RedactSecretsInText(fullPath),
		)
	}
	return &tok, expiresAt, true, nil
}

func parseAllowOnceConsumedAt(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

func consumeAlreadyMarkedAllowOnce(
	loc storeLocation,
	fullPath, mode, cleanAction, cleanFP, consumedHash string,
	now time.Time,
	tok *AllowOnceToken,
) (*AllowOnceResult, error) {
	consumedAt, ok := parseAllowOnceConsumedAt(tok.ConsumedAt)
	consumedAction := strings.TrimSpace(tok.ConsumedAction)
	actionMatch := allowOnceTokenMatchesAction(tok.Action, cleanAction) &&
		consumedAction != "" && consumedAction == cleanAction
	withinGrace := ok && !now.Before(consumedAt) && now.Sub(consumedAt) <= allowOnceDuplicateHookGrace
	fpMatch := cleanFP != "" && consumedHash != "" && cleanFP == consumedHash
	if actionMatch && withinGrace && fpMatch {
		return &AllowOnceResult{
			OK:        true,
			Mode:      mode,
			Consumed:  true,
			TokenPath: fullPath,
			Token:     tok,
		}, nil
	}
	if _, _, rmErr := removeRegularFileFromStore(loc, allowOnceFileName, "consumed allow-once token"); rmErr != nil {
		return nil, rmErr
	}
	return &AllowOnceResult{
		OK:        true,
		Mode:      mode,
		Consumed:  false,
		TokenPath: fullPath,
	}, nil
}

func consumeFreshAllowOnce(
	loc storeLocation,
	fullPath, mode, cleanAction, cleanFP string,
	now time.Time,
	tok *AllowOnceToken,
) (*AllowOnceResult, error) {
	if !allowOnceTokenMatchesAction(tok.Action, cleanAction) {
		return &AllowOnceResult{
			OK:        true,
			Mode:      mode,
			Consumed:  false,
			TokenPath: fullPath,
		}, nil
	}
	if cleanFP == "" {
		_, removed, rmErr := removeRegularFileFromStore(loc, allowOnceFileName, "allow-once token")
		if rmErr != nil {
			return nil, rmErr
		}
		if !removed {
			return &AllowOnceResult{
				OK:        true,
				Mode:      mode,
				Consumed:  false,
				TokenPath: fullPath,
			}, nil
		}
		return &AllowOnceResult{
			OK:        true,
			Mode:      mode,
			Consumed:  true,
			TokenPath: fullPath,
			Token:     tok,
		}, nil
	}
	tok.ConsumedAt = now.Format(time.RFC3339Nano)
	tok.ConsumedCallHash = cleanFP
	tok.ConsumedAction = cleanAction
	if _, werr := writeJSONToStore(loc, allowOnceFileName, "allow-once token", tok); werr != nil {
		return nil, werr
	}
	return &AllowOnceResult{
		OK:        true,
		Mode:      mode,
		Consumed:  true,
		TokenPath: fullPath,
		Token:     tok,
	}, nil
}

// peekAllowOnceValid performs a read-only check for an unexpired, unconsumed
// allow-once token matching action (or AllowActionAll for non-owner-only
// actions) without mutating or consuming the token on disk.
func peekAllowOnceValid(ctx context.Context, loc storeLocation, action string, nowFn func() time.Time) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	cleanAction := strings.TrimSpace(action)
	if !validAllowActionSet[cleanAction] {
		return false, newReceiptError(
			"invalid allow-once action %q (expected one of %s)",
			prescreens.RedactSecretsInText(action),
			strings.Join(ValidAllowActions, ", "),
		)
	}
	fullPath := filepath.Join(loc.storeDir, allowOnceFileName)
	tok, expiresAt, found, err := readAndValidateAllowOnceToken(fullPath)
	if err != nil || !found {
		return false, err
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	if !nowFn().UTC().Before(expiresAt) {
		return false, nil
	}
	if strings.TrimSpace(tok.ConsumedCallHash) != "" || strings.TrimSpace(tok.ConsumedAt) != "" || strings.TrimSpace(tok.ConsumedAction) != "" {
		return false, nil
	}
	return allowOnceTokenMatchesAction(tok.Action, cleanAction), nil
}
