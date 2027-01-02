package sweepreceipt

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
)

const (
	receiptStoreDirPerm  os.FileMode = 0o700
	receiptStoreFilePerm os.FileMode = 0o600
)

type storeLocation struct {
	stateBase string
	repoID    string
	storeDir  string
}

// ResolveReceiptStoreDir computes the external, zero-footprint sweep receipt
// directory for repoRoot (`$XDG_STATE_HOME/maldrek/repos/<repo-id>/sweeps`
// on POSIX, `%LOCALAPPDATA%\maldrek\repos\<repo-id>\sweeps` on Windows),
// strictly respecting resolveOpts.HomeDir without ambient env escape outside
// --home. Never creates directories on disk.
func ResolveReceiptStoreDir(repoRoot string, resolveOpts config.ResolveOptions) (string, error) {
	loc, err := resolveStoreLocation(repoRoot, resolveOpts)
	if err != nil {
		return "", err
	}
	return loc.storeDir, nil
}

func resolveStoreLocation(repoRoot string, resolveOpts config.ResolveOptions) (storeLocation, error) {
	stateBase, err := config.ExternalStateBase(resolveOpts)
	if err != nil {
		return storeLocation{}, err
	}
	extDir, err := config.ExternalStateDir(repoRoot, resolveOpts)
	if err != nil {
		return storeLocation{}, err
	}
	repoID := filepath.Base(extDir)
	if repoID == "" || repoID == "." || repoID == ".." || strings.ContainsAny(repoID, `/\`) {
		return storeLocation{}, newReceiptError("invalid derived repo_id %q", prescreens.RedactSecretsInText(repoID))
	}
	storeDir := filepath.Join(extDir, "sweeps")
	return storeLocation{
		stateBase: stateBase,
		repoID:    repoID,
		storeDir:  storeDir,
	}, nil
}

// resolveStoreLocationForMode resolves repoRoot (expanding "~") and, strictly
// when mode == config.ModeGlobal (after callers have already verified
// cfg.Mode != config.ModeExcluded), normalizes subdirectories to their
// enclosing .git root via pure-FS lookup. Project Mode never walks above
// repoRoot so monorepo sub-project isolation is preserved.
func resolveStoreLocationForMode(repoRoot string, mode string, resolveOpts config.ResolveOptions) (storeLocation, string, error) {
	expandedRepo, err := config.ExpandUserWithEnv(repoRoot, resolveOpts.Env, resolveOpts.Platform)
	if err != nil {
		return storeLocation{}, "", wrapReceiptError(err, "unable to expand repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	absRepo, err := filepath.Abs(expandedRepo)
	if err != nil {
		return storeLocation{}, "", wrapReceiptError(err, "unable to resolve repository root: %s", prescreens.RedactSecretsInText(err.Error()))
	}
	resolvedRepo := absRepo
	if realRepo, rerr := filepath.EvalSymlinks(absRepo); rerr == nil {
		resolvedRepo = realRepo
	}
	storeRepo := resolvedRepo
	if mode == config.ModeGlobal {
		if gitRoot := gitutil.FindGitRootPureFS(resolvedRepo); gitRoot != "" {
			storeRepo = gitRoot
		}
	}
	loc, err := resolveStoreLocation(storeRepo, resolveOpts)
	if err != nil {
		return storeLocation{}, "", err
	}
	return loc, storeRepo, nil
}

func validateTreeHash(treeHash string) error {
	if !sha256HexRE.MatchString(treeHash) {
		return newReceiptError("invalid non_exempt_tree_hash %q (expected 64 lowercase hex characters)", prescreens.RedactSecretsInText(treeHash))
	}
	return nil
}

func readFileFromStore(loc storeLocation, fileName, label string) (string, string, bool, error) {
	fullPath := filepath.Join(loc.storeDir, fileName)
	rawText, readErr := fsutil.ReadRegularUTF8Bounded(fullPath, maxReceiptBytes)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return "", fullPath, false, nil
		}
		return "", fullPath, false, wrapReceiptError(
			readErr,
			"unable to read %s %s: %s",
			label,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(readErr.Error()),
		)
	}
	return rawText, fullPath, true, nil
}

func writeRawJSONToStore(loc storeLocation, fileName, label string, payload []byte) (string, error) {
	needsNewline := len(payload) == 0 || payload[len(payload)-1] != '\n'
	finalLen := int64(len(payload))
	if needsNewline {
		finalLen++
	}
	if finalLen > maxReceiptBytes {
		return "", newReceiptError(
			"%s JSON exceeds maximum size of %d bytes (got %d bytes)",
			label,
			maxReceiptBytes,
			finalLen,
		)
	}
	if needsNewline {
		withNL := make([]byte, len(payload)+1)
		copy(withNL, payload)
		withNL[len(payload)] = '\n'
		payload = withNL
	}

	if err := os.MkdirAll(loc.storeDir, receiptStoreDirPerm); err != nil {
		return "", wrapReceiptError(
			err,
			"unable to prepare sweep receipt store: %s",
			prescreens.RedactSecretsInText(err.Error()),
		)
	}

	fullPath := filepath.Join(loc.storeDir, fileName)
	if werr := fsutil.WriteFileAtomic(fullPath, payload, receiptStoreFilePerm); werr != nil {
		return "", wrapReceiptError(werr, "unable to persist %s: %s", label, prescreens.RedactSecretsInText(werr.Error()))
	}
	return fullPath, nil
}

func writeJSONToStore(loc storeLocation, fileName, label string, value any) (string, error) {
	payload, merr := prescreens.MarshalJSONNoEscape(value)
	if merr != nil {
		return "", wrapReceiptError(merr, "unable to encode %s JSON: %s", label, prescreens.RedactSecretsInText(merr.Error()))
	}
	return writeRawJSONToStore(loc, fileName, label, payload)
}

func removeRegularFileFromStore(loc storeLocation, fileName, label string) (string, bool, error) {
	fullPath := filepath.Join(loc.storeDir, fileName)
	if rmErr := os.Remove(fullPath); rmErr != nil {
		if errors.Is(rmErr, os.ErrNotExist) {
			return fullPath, false, nil
		}
		return fullPath, false, wrapReceiptError(
			rmErr,
			"unable to remove %s %s: %s",
			label,
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(rmErr.Error()),
		)
	}
	return fullPath, true, nil
}

func readReceiptFromStore(loc storeLocation, treeHash string) (*SweepReceipt, string, bool, error) {
	if err := validateTreeHash(treeHash); err != nil {
		return nil, "", false, err
	}
	fileName := treeHash + ".json"
	rawText, fullPath, found, err := readFileFromStore(loc, fileName, "sweep receipt")
	if err != nil || !found {
		return nil, fullPath, found, err
	}

	var rec SweepReceipt
	if jerr := json.Unmarshal([]byte(rawText), &rec); jerr != nil {
		return nil, fullPath, false, wrapReceiptError(
			jerr,
			"corrupt sweep receipt JSON at %s: %s",
			prescreens.RedactSecretsInText(fullPath),
			prescreens.RedactSecretsInText(jerr.Error()),
		)
	}
	if rec.SchemaVersion != CurrentSchemaVersion {
		return nil, fullPath, false, newReceiptError("unsupported sweep receipt schema_version %d at %s", rec.SchemaVersion, prescreens.RedactSecretsInText(fullPath))
	}
	if rec.NonExemptTreeHash != treeHash {
		return nil, fullPath, false, newReceiptError("sweep receipt tree hash mismatch at %s", prescreens.RedactSecretsInText(fullPath))
	}
	if rec.RequiredReviewPasses == nil {
		rec.RequiredReviewPasses = []string{}
	}
	if rec.Stamps == nil {
		rec.Stamps = []PassStamp{}
	}
	return &rec, fullPath, true, nil
}

func writeReceiptToStore(loc storeLocation, treeHash string, rec *SweepReceipt) (string, error) {
	if err := validateTreeHash(treeHash); err != nil {
		return "", err
	}
	if rec == nil {
		return "", newReceiptError("receipt must not be nil")
	}
	// SweepReceipt.MarshalJSON performs single-pass defense-in-depth redaction
	// via RedactedCopy(); marshal rec directly to avoid double-redaction.
	return writeJSONToStore(loc, treeHash+".json", "sweep receipt", rec)
}
