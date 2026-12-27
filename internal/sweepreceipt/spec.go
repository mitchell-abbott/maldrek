package sweepreceipt

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/fsutil"
	"github.com/mitchell-abbott/stewardkit/internal/gitutil"
	"github.com/mitchell-abbott/stewardkit/internal/mdutil"
	"github.com/mitchell-abbott/stewardkit/internal/prescreens"
	"github.com/mitchell-abbott/stewardkit/internal/skills"
)

const (
	// MaxArchitectSpecBytes caps Architect Spec Markdown files at 64 KiB.
	MaxArchitectSpecBytes int64 = 64 << 10

	// MaxSpecRevisionEntries bounds persisted revision history entries while
	// preserving monotonic Revision counters.
	MaxSpecRevisionEntries = 32

	// ArchitectSpecSchemaVersion is the current on-disk ArchitectSpecMetadata JSON schema version.
	ArchitectSpecSchemaVersion = 1

	// maxSpecReasonRunes bounds --reason strings persisted in SpecRevisionEntry.
	maxSpecReasonRunes = 512
)

// CanonicalArchitectSpecSections defines the exact 6 required top-level H2
// headings in canonical order for every Architect Spec.
var CanonicalArchitectSpecSections = []string{
	"Component & File Map",
	"Interface & Invariant Contracts",
	"Statechart & Failure Modes",
	"Sibling-Sink Inventory",
	"Hard-Blocker & Trust-Boundary Check",
	"Work Slices & Test Matrix",
}

var (
	// Compiled once at package init (linear-time RE2).
	specPathLineSuffixRE = regexp.MustCompile(`(?::[0-9]+(?:-[0-9]+)?|#L[0-9]+(?:-L?[0-9]+)?)$`)
	specFileExtRE        = regexp.MustCompile(`^[a-z0-9]*[a-z][a-z0-9]*$`)
	specPlaceholderRE    = regexp.MustCompile(`(?i)(?:(?:^|[^A-Za-z0-9_])(TBD|TODO|FIXME|XXX)(?:$|[^A-Za-z0-9_])|(<fill[ \t]+in>|<placeholder>|\[TBD\]|\[TODO\]))`)
	specTableSepLineRE   = regexp.MustCompile(`^\s*\|?[\s:]*-{3,}[\s:]*(?:\|[\s:]*-{3,}[\s:]*)+\|?\s*$`)
	specStatelessRE      = regexp.MustCompile(`(?i)\bstateless\b`)
	specNoneSiteRE       = regexp.MustCompile(`(?i)\b(?:none|n/a|single[- ]site|sole)\b`)
	specBeforeLabelRE    = regexp.MustCompile(`(?i)(?:^|[\s*>_-])[*_]{0,2}before[*_]{0,2}\s*:`)
	specAfterLabelRE     = regexp.MustCompile(`(?i)(?:^|[\s*>_-])[*_]{0,2}after[*_]{0,2}\s*:`)

	knownRootFilenames = map[string]bool{
		"Makefile":    true,
		"Dockerfile":  true,
		"LICENSE":     true,
		"NOTICE":      true,
		"Procfile":    true,
		"Jenkinsfile": true,
		"Justfile":    true,
		"Taskfile":    true,
		"Brewfile":    true,
		"Gemfile":     true,
		"Rakefile":    true,
		"Vagrantfile": true,
		"BUILD":       true,
		"WORKSPACE":   true,
	}
)

// SpecRevisionEntry records a single saved Architect Spec revision.
type SpecRevisionEntry struct {
	Revision      int    `json:"revision"`
	UpdatedAt     string `json:"updated_at"`
	Reason        string `json:"reason,omitempty"`
	SpecSHA256    string `json:"spec_sha256"`
	AuthorAgentID string `json:"author_agent_id,omitempty"`
}

// RedactedCopy returns a non-mutating copy of SpecRevisionEntry with
// defense-in-depth secret redaction and inline control-char sanitization.
func (e *SpecRevisionEntry) RedactedCopy() SpecRevisionEntry {
	if e == nil {
		return SpecRevisionEntry{}
	}
	return SpecRevisionEntry{
		Revision:      e.Revision,
		UpdatedAt:     sanitizeSpecInline(e.UpdatedAt),
		Reason:        sanitizeSpecInline(e.Reason),
		SpecSHA256:    sanitizeSpecInline(e.SpecSHA256),
		AuthorAgentID: truncateUTF8Runes(sanitizeSpecInline(e.AuthorAgentID), maxStampFieldRunes),
	}
}

type specRevisionEntryAlias SpecRevisionEntry

// MarshalJSON serializes SpecRevisionEntry using SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (e SpecRevisionEntry) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(specRevisionEntryAlias(e.RedactedCopy()))
}

func redactSpecRevisions(src []SpecRevisionEntry) []SpecRevisionEntry {
	out := make([]SpecRevisionEntry, len(src))
	for i := range src {
		out[i] = src[i].RedactedCopy()
	}
	return out
}

// ArchitectSpecMetadata is the persisted JSON sidecar metadata for a branch's
// external Architect Spec (`<branch-key>.json`).
type ArchitectSpecMetadata struct {
	SchemaVersion        int                 `json:"schema_version"`
	Branch               string              `json:"branch"`
	Revision             int                 `json:"revision"`
	CreatedAt            string              `json:"created_at"`
	UpdatedAt            string              `json:"updated_at"`
	SpecSHA256           string              `json:"spec_sha256"`
	AuthorModelTier      string              `json:"author_model_tier,omitempty"`
	AuthorEffort         string              `json:"author_effort,omitempty"`
	AuthorAgentID        string              `json:"author_agent_id,omitempty"`
	OwnerCheckinRequired bool                `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string            `json:"owner_checkin_reasons"`
	ProposedPaths        []string            `json:"proposed_paths"`
	HasOpenDecisions     bool                `json:"has_open_decisions"`
	Revisions            []SpecRevisionEntry `json:"revisions"`
}

// RedactedCopy returns a deep, non-mutating copy of ArchitectSpecMetadata with
// guaranteed non-nil slices, secret redaction, and inline control sanitization.
func (m *ArchitectSpecMetadata) RedactedCopy() ArchitectSpecMetadata {
	if m == nil {
		return ArchitectSpecMetadata{
			OwnerCheckinReasons: []string{},
			ProposedPaths:       []string{},
			Revisions:           []SpecRevisionEntry{},
		}
	}
	return ArchitectSpecMetadata{
		SchemaVersion:        m.SchemaVersion,
		Branch:               sanitizeSpecInline(m.Branch),
		Revision:             m.Revision,
		CreatedAt:            sanitizeSpecInline(m.CreatedAt),
		UpdatedAt:            sanitizeSpecInline(m.UpdatedAt),
		SpecSHA256:           sanitizeSpecInline(m.SpecSHA256),
		AuthorModelTier:      sanitizeSpecInline(m.AuthorModelTier),
		AuthorEffort:         sanitizeSpecInline(m.AuthorEffort),
		AuthorAgentID:        truncateUTF8Runes(sanitizeSpecInline(m.AuthorAgentID), maxStampFieldRunes),
		OwnerCheckinRequired: m.OwnerCheckinRequired,
		OwnerCheckinReasons:  sanitizeSpecInlineSlice(m.OwnerCheckinReasons),
		ProposedPaths:        sanitizeSpecInlineSlice(m.ProposedPaths),
		HasOpenDecisions:     m.HasOpenDecisions,
		Revisions:            redactSpecRevisions(m.Revisions),
	}
}

type architectSpecMetadataWire struct {
	SchemaVersion        int                      `json:"schema_version"`
	Branch               string                   `json:"branch"`
	Revision             int                      `json:"revision"`
	CreatedAt            string                   `json:"created_at"`
	UpdatedAt            string                   `json:"updated_at"`
	SpecSHA256           string                   `json:"spec_sha256"`
	AuthorModelTier      string                   `json:"author_model_tier,omitempty"`
	AuthorEffort         string                   `json:"author_effort,omitempty"`
	AuthorAgentID        string                   `json:"author_agent_id,omitempty"`
	OwnerCheckinRequired bool                     `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string                 `json:"owner_checkin_reasons"`
	ProposedPaths        []string                 `json:"proposed_paths"`
	HasOpenDecisions     bool                     `json:"has_open_decisions"`
	Revisions            []specRevisionEntryAlias `json:"revisions"`
}

func toArchitectSpecMetadataWire(m ArchitectSpecMetadata) architectSpecMetadataWire {
	revs := make([]specRevisionEntryAlias, len(m.Revisions))
	for i := range m.Revisions {
		revs[i] = specRevisionEntryAlias(m.Revisions[i])
	}
	return architectSpecMetadataWire{
		SchemaVersion:        m.SchemaVersion,
		Branch:               m.Branch,
		Revision:             m.Revision,
		CreatedAt:            m.CreatedAt,
		UpdatedAt:            m.UpdatedAt,
		SpecSHA256:           m.SpecSHA256,
		AuthorModelTier:      m.AuthorModelTier,
		AuthorEffort:         m.AuthorEffort,
		AuthorAgentID:        m.AuthorAgentID,
		OwnerCheckinRequired: m.OwnerCheckinRequired,
		OwnerCheckinReasons:  m.OwnerCheckinReasons,
		ProposedPaths:        m.ProposedPaths,
		HasOpenDecisions:     m.HasOpenDecisions,
		Revisions:            revs,
	}
}

// MarshalJSON serializes ArchitectSpecMetadata using SetEscapeHTML(false),
// guaranteed non-nil slices, and single-pass secret redaction.
func (m ArchitectSpecMetadata) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(toArchitectSpecMetadataWire(m.RedactedCopy()))
}

// ValidateSpecOptions configures optional fields checked by ValidateArchitectSpec.
type ValidateSpecOptions struct {
	ModelTier string
	Effort    string
	Harness   string
	Env       map[string]string
}

// SpecValidationResult is the structured result of ValidateArchitectSpec.
type SpecValidationResult struct {
	OK                   bool     `json:"ok"`
	SpecSHA256           string   `json:"spec_sha256"`
	OwnerCheckinRequired bool     `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string `json:"owner_checkin_reasons"`
	ProposedPaths        []string `json:"proposed_paths"`
	HasOpenDecisions     bool     `json:"has_open_decisions"`
	Errors               []string `json:"errors"`
	Warnings             []string `json:"warnings"`
}

// RedactedCopy returns a deep, non-mutating copy of SpecValidationResult with
// guaranteed non-nil slices and secret redaction.
func (r *SpecValidationResult) RedactedCopy() SpecValidationResult {
	if r == nil {
		return SpecValidationResult{
			OwnerCheckinReasons: []string{},
			ProposedPaths:       []string{},
			Errors:              []string{},
			Warnings:            []string{},
		}
	}
	return SpecValidationResult{
		OK:                   r.OK,
		SpecSHA256:           sanitizeSpecInline(r.SpecSHA256),
		OwnerCheckinRequired: r.OwnerCheckinRequired,
		OwnerCheckinReasons:  sanitizeSpecInlineSlice(r.OwnerCheckinReasons),
		ProposedPaths:        sanitizeSpecInlineSlice(r.ProposedPaths),
		HasOpenDecisions:     r.HasOpenDecisions,
		Errors:               sanitizeSpecInlineSlice(r.Errors),
		Warnings:             sanitizeSpecInlineSlice(r.Warnings),
	}
}

type specValidationResultAlias SpecValidationResult

// MarshalJSON serializes SpecValidationResult using SetEscapeHTML(false),
// guaranteed non-nil slices, and defense-in-depth secret redaction.
func (r SpecValidationResult) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(specValidationResultAlias(r.RedactedCopy()))
}

// SaveSpecOptions configures SaveBranchSpec.
type SaveSpecOptions struct {
	Reason                   string                `json:"reason,omitempty"`
	ModelTier                string                `json:"model_tier,omitempty"`
	Effort                   string                `json:"effort,omitempty"`
	Harness                  string                `json:"harness,omitempty"`
	AgentID                  string                `json:"agent_id,omitempty"`
	DryRun                   bool                  `json:"dry_run,omitempty"`
	SubagentSpawnHooksActive *bool                 `json:"-"`
	ResolveOpts              config.ResolveOptions `json:"-"`
	Now                      func() time.Time      `json:"-"`
}

// RedactedCopy returns a non-mutating copy of SaveSpecOptions with secret
// redaction and inline control-char sanitization.
func (o *SaveSpecOptions) RedactedCopy() SaveSpecOptions {
	if o == nil {
		return SaveSpecOptions{}
	}
	var hooksActive *bool
	if o.SubagentSpawnHooksActive != nil {
		v := *o.SubagentSpawnHooksActive
		hooksActive = &v
	}
	return SaveSpecOptions{
		Reason:                   sanitizeSpecInline(o.Reason),
		ModelTier:                sanitizeSpecInline(o.ModelTier),
		Effort:                   sanitizeSpecInline(o.Effort),
		Harness:                  sanitizeSpecInline(o.Harness),
		AgentID:                  truncateUTF8Runes(sanitizeSpecInline(o.AgentID), maxStampFieldRunes),
		DryRun:                   o.DryRun,
		SubagentSpawnHooksActive: hooksActive,
		ResolveOpts:              o.ResolveOpts,
		Now:                      o.Now,
	}
}

// MarshalJSON serializes SaveSpecOptions using SetEscapeHTML(false) and
// defense-in-depth secret redaction.
func (o SaveSpecOptions) MarshalJSON() ([]byte, error) {
	type saveSpecOptionsAlias SaveSpecOptions
	return prescreens.MarshalJSONNoEscape(saveSpecOptionsAlias(o.RedactedCopy()))
}

// SaveSpecResult is the structured result returned by SaveBranchSpec.
type SaveSpecResult struct {
	OK                   bool                   `json:"ok"`
	Mode                 string                 `json:"mode"`
	DryRun               bool                   `json:"dry_run,omitempty"`
	Branch               string                 `json:"branch"`
	BranchKey            string                 `json:"branch_key"`
	SpecPath             string                 `json:"spec_path"`
	MetaPath             string                 `json:"meta_path"`
	Revision             int                    `json:"revision"`
	OwnerCheckinRequired bool                   `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string               `json:"owner_checkin_reasons"`
	ProposedPaths        []string               `json:"proposed_paths"`
	HasOpenDecisions     bool                   `json:"has_open_decisions"`
	Warnings             []string               `json:"warnings"`
	Metadata             *ArchitectSpecMetadata `json:"metadata,omitempty"`
}

// RedactedCopy returns a deep, non-mutating copy of SaveSpecResult with
// guaranteed non-nil slices and secret redaction.
func (r *SaveSpecResult) RedactedCopy() SaveSpecResult {
	if r == nil {
		return SaveSpecResult{
			OwnerCheckinReasons: []string{},
			ProposedPaths:       []string{},
			Warnings:            []string{},
		}
	}
	var metaOut *ArchitectSpecMetadata
	if r.Metadata != nil {
		mc := r.Metadata.RedactedCopy()
		metaOut = &mc
	}
	return SaveSpecResult{
		OK:                   r.OK,
		Mode:                 sanitizeSpecInline(r.Mode),
		DryRun:               r.DryRun,
		Branch:               sanitizeSpecInline(r.Branch),
		BranchKey:            sanitizeSpecInline(r.BranchKey),
		SpecPath:             sanitizeSpecInline(r.SpecPath),
		MetaPath:             sanitizeSpecInline(r.MetaPath),
		Revision:             r.Revision,
		OwnerCheckinRequired: r.OwnerCheckinRequired,
		OwnerCheckinReasons:  sanitizeSpecInlineSlice(r.OwnerCheckinReasons),
		ProposedPaths:        sanitizeSpecInlineSlice(r.ProposedPaths),
		HasOpenDecisions:     r.HasOpenDecisions,
		Warnings:             sanitizeSpecInlineSlice(r.Warnings),
		Metadata:             metaOut,
	}
}

// MarshalJSON serializes SaveSpecResult using SetEscapeHTML(false), guaranteed
// non-nil slices, and single-pass secret redaction.
func (r SaveSpecResult) MarshalJSON() ([]byte, error) {
	rc := r.RedactedCopy()
	var metaWire *architectSpecMetadataWire
	if rc.Metadata != nil {
		mw := toArchitectSpecMetadataWire(*rc.Metadata)
		metaWire = &mw
	}
	wire := struct {
		OK                   bool                       `json:"ok"`
		Mode                 string                     `json:"mode"`
		DryRun               bool                       `json:"dry_run,omitempty"`
		Branch               string                     `json:"branch"`
		BranchKey            string                     `json:"branch_key"`
		SpecPath             string                     `json:"spec_path"`
		MetaPath             string                     `json:"meta_path"`
		Revision             int                        `json:"revision"`
		OwnerCheckinRequired bool                       `json:"owner_checkin_required"`
		OwnerCheckinReasons  []string                   `json:"owner_checkin_reasons"`
		ProposedPaths        []string                   `json:"proposed_paths"`
		HasOpenDecisions     bool                       `json:"has_open_decisions"`
		Warnings             []string                   `json:"warnings"`
		Metadata             *architectSpecMetadataWire `json:"metadata,omitempty"`
	}{
		OK:                   rc.OK,
		Mode:                 rc.Mode,
		DryRun:               rc.DryRun,
		Branch:               rc.Branch,
		BranchKey:            rc.BranchKey,
		SpecPath:             rc.SpecPath,
		MetaPath:             rc.MetaPath,
		Revision:             rc.Revision,
		OwnerCheckinRequired: rc.OwnerCheckinRequired,
		OwnerCheckinReasons:  rc.OwnerCheckinReasons,
		ProposedPaths:        rc.ProposedPaths,
		HasOpenDecisions:     rc.HasOpenDecisions,
		Warnings:             rc.Warnings,
		Metadata:             metaWire,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// ShowSpecResult is the structured result returned by LoadBranchSpec.
type ShowSpecResult struct {
	OK        bool                   `json:"ok"`
	Mode      string                 `json:"mode"`
	Exists    bool                   `json:"exists"`
	Branch    string                 `json:"branch"`
	BranchKey string                 `json:"branch_key,omitempty"`
	SpecPath  string                 `json:"spec_path,omitempty"`
	MetaPath  string                 `json:"meta_path,omitempty"`
	Metadata  *ArchitectSpecMetadata `json:"metadata,omitempty"`
	Content   string                 `json:"content,omitempty"`
}

// RedactedCopy returns a deep, non-mutating copy of ShowSpecResult with
// defense-in-depth secret redaction.
func (r *ShowSpecResult) RedactedCopy() ShowSpecResult {
	if r == nil {
		return ShowSpecResult{}
	}
	var metaOut *ArchitectSpecMetadata
	if r.Metadata != nil {
		mc := r.Metadata.RedactedCopy()
		metaOut = &mc
	}
	return ShowSpecResult{
		OK:        r.OK,
		Mode:      sanitizeSpecInline(r.Mode),
		Exists:    r.Exists,
		Branch:    sanitizeSpecInline(r.Branch),
		BranchKey: sanitizeSpecInline(r.BranchKey),
		SpecPath:  sanitizeSpecInline(r.SpecPath),
		MetaPath:  sanitizeSpecInline(r.MetaPath),
		Metadata:  metaOut,
		Content: prescreens.RedactSecretsInText(
			skills.SanitizeMultilineTerminalText(
				prescreens.RedactSecretsInText(r.Content),
			),
		),
	}
}

// MarshalJSON serializes ShowSpecResult using SetEscapeHTML(false) and
// single-pass secret redaction.
func (r ShowSpecResult) MarshalJSON() ([]byte, error) {
	rc := r.RedactedCopy()
	var metaWire *architectSpecMetadataWire
	if rc.Metadata != nil {
		mw := toArchitectSpecMetadataWire(*rc.Metadata)
		metaWire = &mw
	}
	wire := struct {
		OK        bool                       `json:"ok"`
		Mode      string                     `json:"mode"`
		Exists    bool                       `json:"exists"`
		Branch    string                     `json:"branch"`
		BranchKey string                     `json:"branch_key,omitempty"`
		SpecPath  string                     `json:"spec_path,omitempty"`
		MetaPath  string                     `json:"meta_path,omitempty"`
		Metadata  *architectSpecMetadataWire `json:"metadata,omitempty"`
		Content   string                     `json:"content,omitempty"`
	}{
		OK:        rc.OK,
		Mode:      rc.Mode,
		Exists:    rc.Exists,
		Branch:    rc.Branch,
		BranchKey: rc.BranchKey,
		SpecPath:  rc.SpecPath,
		MetaPath:  rc.MetaPath,
		Metadata:  metaWire,
		Content:   rc.Content,
	}
	return prescreens.MarshalJSONNoEscape(wire)
}

// ClearSpecResult is the structured result returned by ClearBranchSpec.
type ClearSpecResult struct {
	OK           bool     `json:"ok"`
	Mode         string   `json:"mode"`
	DryRun       bool     `json:"dry_run,omitempty"`
	ClearAll     bool     `json:"clear_all,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	RemovedCount int      `json:"removed_count"`
	RemovedPaths []string `json:"removed_paths"`
}

// RedactedCopy returns a deep, non-mutating copy of ClearSpecResult with
// guaranteed non-nil slices and secret redaction.
func (r *ClearSpecResult) RedactedCopy() ClearSpecResult {
	if r == nil {
		return ClearSpecResult{
			RemovedPaths: []string{},
		}
	}
	return ClearSpecResult{
		OK:           r.OK,
		Mode:         sanitizeSpecInline(r.Mode),
		DryRun:       r.DryRun,
		ClearAll:     r.ClearAll,
		Branch:       sanitizeSpecInline(r.Branch),
		RemovedCount: r.RemovedCount,
		RemovedPaths: sanitizeSpecInlineSlice(r.RemovedPaths),
	}
}

type clearSpecResultAlias ClearSpecResult

// MarshalJSON serializes ClearSpecResult using SetEscapeHTML(false),
// guaranteed non-nil slices, and defense-in-depth secret redaction.
func (r ClearSpecResult) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(clearSpecResultAlias(r.RedactedCopy()))
}

func sanitizeSpecInline(s string) string {
	return mdutil.SanitizeInlineControlChars(
		prescreens.RedactSecretsInText(
			skills.SanitizeTerminalText(
				prescreens.RedactSecretsInText(s),
			),
		),
	)
}

func sanitizeSpecInlineSlice(src []string) []string {
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = sanitizeSpecInline(s)
	}
	return out
}

// ReadSpecFileBounded safely reads a regular Architect Spec Markdown file at
// filePath, rejecting symlinks/NTFS junctions, FIFOs, directories, files larger
// than MaxArchitectSpecBytes (64 KiB), NUL bytes, and invalid UTF-8. All error
// messages are secret-redacted.
func ReadSpecFileBounded(filePath string) (string, error) {
	if strings.TrimSpace(filePath) == "" {
		return "", newReceiptError("architect spec file path must not be empty")
	}
	safePath := prescreens.RedactSecretsInText(filePath)
	linfo, lerr := os.Lstat(filePath)
	if lerr != nil {
		return "", wrapReceiptError(
			lerr,
			"unable to inspect architect spec file %s: %s",
			safePath,
			prescreens.RedactSecretsInText(lerr.Error()),
		)
	}
	if fsutil.IsInfoSymlinkOrJunction(linfo) {
		return "", newReceiptError("refusing to read symlinked or junction architect spec file %s", safePath)
	}
	if !linfo.Mode().IsRegular() {
		return "", newReceiptError("refusing to read non-regular architect spec file %s", safePath)
	}

	raw, err := fsutil.ReadRegularUTF8Bounded(filePath, MaxArchitectSpecBytes)
	if err != nil {
		return "", wrapReceiptError(
			err,
			"unable to read architect spec file %s: %s",
			safePath,
			prescreens.RedactSecretsInText(err.Error()),
		)
	}
	if strings.IndexByte(raw, 0) >= 0 {
		return "", newReceiptError("architect spec file %s contains NUL byte", safePath)
	}
	return raw, nil
}

// ValidateArchitectSpec deterministically validates rawMarkdown against the
// 6-section Architect Spec contract, secret scanner, repo policy globs,
// new package/subsystem detection, open decisions, and architect model floor.
func ValidateArchitectSpec(
	repoRoot string,
	cfg *config.Config,
	rawMarkdown string,
	opts ValidateSpecOptions,
) (*SpecValidationResult, error) {
	if cfg != nil && cfg.Mode == config.ModeExcluded {
		return nil, newReceiptError("cannot validate architect spec in excluded repository")
	}

	res := &SpecValidationResult{
		OwnerCheckinReasons: []string{},
		ProposedPaths:       []string{},
		Errors:              []string{},
		Warnings:            []string{},
	}

	if int64(len(rawMarkdown)) > MaxArchitectSpecBytes {
		res.Errors = append(res.Errors, fmt.Sprintf(
			"architect spec exceeds maximum size of %d bytes (got %d bytes)",
			MaxArchitectSpecBytes,
			len(rawMarkdown),
		))
		return res, nil
	}
	if strings.IndexByte(rawMarkdown, 0) >= 0 {
		res.Errors = append(res.Errors, "architect spec contains NUL byte")
		return res, nil
	}
	if !utf8.ValidString(rawMarkdown) {
		res.Errors = append(res.Errors, "architect spec is not valid UTF-8")
		return res, nil
	}
	if strings.TrimSpace(rawMarkdown) == "" {
		res.Errors = append(res.Errors, "architect spec is empty")
		return res, nil
	}

	sum := sha256.Sum256([]byte(rawMarkdown))
	res.SpecSHA256 = hex.EncodeToString(sum[:])

	// 1. Secret scan via prescreens on both raw and ANSI/BiDi-sanitized text
	// (zero-trust, redacting matches in errors, preventing split-secret evasion).
	res.Errors = append(res.Errors, scanSpecSecrets(rawMarkdown)...)

	// 2. Parse Markdown via goldmark GFM AST and validate the 6 canonical ATX H2s.
	doc := mdutil.ParseGFM(rawMarkdown, mdutil.ParseOptions{StripFrontmatter: true})
	sectionBodies, headingErrors := extractCanonicalSpecSections(doc)
	res.Errors = append(res.Errors, headingErrors...)

	// 3. Extract & validate candidate repo-relative paths from Component & File Map.
	var proposedEntries []proposedPathEntry
	if compBody, ok := sectionBodies[CanonicalArchitectSpecSections[0]]; ok {
		entries, pathErrs := extractAndValidateSpecPaths(compBody)
		proposedEntries = entries
		res.ProposedPaths = make([]string, len(entries))
		for i, entry := range entries {
			res.ProposedPaths[i] = entry.path
		}
		res.Errors = append(res.Errors, pathErrs...)

		// Check explicit "New packages / subsystems:", "New packages:", or "New internal/ packages:" declaration.
		var decl string
		var hasDecl bool
		for _, alias := range []string{"new packages / subsystems", "new packages", "new internal/ packages"} {
			if d, ok := extractLabeledSectionValue(compBody, alias); ok {
				decl = d
				hasDecl = true
				if !isNoneValue(d) {
					break
				}
			}
		}
		if hasDecl && !isNoneValue(decl) {
			res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, fmt.Sprintf(
				"spec declares new packages/subsystems: %s",
				sanitizeSpecInline(decl),
			))
		}
	}

	// 4. Policy checks (canonical literal/dir-prefix protected_files + ordered globs).
	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	var matchedProtected, matchedRatchet, matchedBlocked []string
	if cfg != nil && len(proposedEntries) > 0 {
		protPatterns := prescreens.NormalizeExemptPatterns(cfg.Bar.ProtectedFiles)
		protMatcher := newSpecProtectedPathMatcher(protPatterns, caseInsensitive)
		blockedNewMatcher := gitutil.CompileBlockedStagedGlobs(cfg.Bar.BlockedNewGlobs)
		ratchetMatcher := gitutil.CompileBlockedStagedGlobs(cfg.Bar.RatchetNoGrowthGlobs)

		for _, entry := range proposedEntries {
			p := entry.path
			safePath := prescreens.RedactSecretsInText(p)
			if protMatcher.matches(p) {
				matchedProtected = append(matchedProtected, p)
				res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, fmt.Sprintf(
					"proposed path %q matches bar.protected_files",
					safePath,
				))
			}
			if blockedNewMatcher != nil && (blockedNewMatcher.Match(p) || (entry.isDir && blockedNewMatcher.MatchDir(p))) {
				matchedBlocked = append(matchedBlocked, p)
				res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, fmt.Sprintf(
					"proposed path %q matches bar.blocked_new_globs",
					safePath,
				))
			}
			if ratchetMatcher != nil && (ratchetMatcher.Match(p) || (entry.isDir && ratchetMatcher.MatchDir(p))) {
				matchedRatchet = append(matchedRatchet, p)
				res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, fmt.Sprintf(
					"proposed path %q matches bar.ratchet_no_growth_globs",
					safePath,
				))
			}
		}
	}

	// 4b. Deterministic O(N) Spec-Comprehensiveness Gates (anti-placeholder,
	// structural section anchors, protected-file Before/After or diff explicitness,
	// and ratchet/blocked-new policy explicitness).
	for _, sectionName := range CanonicalArchitectSpecSections {
		if body, ok := sectionBodies[sectionName]; ok && strings.TrimSpace(mdutil.StripHTMLCommentsOutsideCode(body)) != "" {
			res.Errors = append(res.Errors, scanSpecPlaceholders(sectionName, body)...)
		}
	}
	res.Errors = append(res.Errors, validateSpecSectionAnchors(sectionBodies, proposedEntries)...)
	res.Errors = append(res.Errors, validateProtectedFileExplicitness(sectionBodies, matchedProtected, caseInsensitive)...)
	res.Errors = append(res.Errors, validatePolicyGlobExplicitness(sectionBodies[CanonicalArchitectSpecSections[4]], matchedRatchet, matchedBlocked, caseInsensitive)...)

	// 5. New package/subsystem directory detection via os.Root (gracefully skipped if repoRoot == "").
	if strings.TrimSpace(repoRoot) != "" && len(proposedEntries) > 0 {
		res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, detectNewPackagesOrSubsystems(repoRoot, cfg, proposedEntries)...)
	}

	// 6. Open Decisions / Unvetted Dependencies detection under Hard-Blocker & Trust-Boundary Check.
	if hbBody, ok := sectionBodies[CanonicalArchitectSpecSections[4]]; ok {
		if val, found := extractLabeledSectionValue(hbBody, "open decisions / unvetted dependencies"); found && !isNoneValue(val) {
			res.HasOpenDecisions = true
			res.OwnerCheckinReasons = append(res.OwnerCheckinReasons, "spec contains open decisions or unvetted dependencies")
		}
	}

	res.OwnerCheckinReasons = dedupeStringsInOrder(res.OwnerCheckinReasons)
	res.OwnerCheckinRequired = len(res.OwnerCheckinReasons) > 0

	// 7. Optional model_tier / effort validation against effective architect floor (honoring tier_map overrides and model_floor_enforcement).
	activeHarness := resolveActiveHarnessScope(opts.Harness, opts.Env)
	floorErrs, floorWarns := validateArchitectModelFloor(opts.ModelTier, opts.Effort, activeHarness, cfg)
	res.Errors = append(res.Errors, floorErrs...)
	res.Warnings = append(res.Warnings, floorWarns...)

	res.OK = len(res.Errors) == 0
	return res, nil
}

func scanSpecSecrets(rawMarkdown string) []string {
	type secretKey struct {
		line    int
		ruleID  string
		snippet string
	}
	seen := make(map[secretKey]bool)
	var errs []string
	candidates := []string{rawMarkdown}
	if sanitized := skills.SanitizeMultilineTerminalText(rawMarkdown); sanitized != rawMarkdown {
		candidates = append(candidates, sanitized)
	}
	for _, candidate := range candidates {
		for _, f := range prescreens.ScanDiffSecrets(buildSyntheticSpecDiff(candidate), "", nil) {
			lineNo := 0
			if f.Line != nil {
				lineNo = *f.Line
			}
			snippet := prescreens.RedactSecretsInText(f.Snippet)
			key := secretKey{line: lineNo, ruleID: f.RuleID, snippet: snippet}
			if seen[key] {
				continue
			}
			seen[key] = true
			errs = append(errs, fmt.Sprintf(
				"embedded secret detected on line %d (%s: %s)",
				lineNo,
				f.RuleID,
				snippet,
			))
		}
	}
	return errs
}

func buildSyntheticSpecDiff(rawMarkdown string) string {
	lines := mdutil.SplitLFLines(rawMarkdown)
	var b strings.Builder
	b.Grow(len(rawMarkdown) + len(lines) + 80)
	b.WriteString("diff --git a/architect-spec.md b/architect-spec.md\n")
	b.WriteString("--- /dev/null\n")
	b.WriteString("+++ b/architect-spec.md\n")
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		b.WriteByte('+')
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func extractCanonicalSpecSections(doc *mdutil.Document) (map[string]string, []string) {
	canonicalIdx := make(map[string]int, len(CanonicalArchitectSpecSections))
	for i, name := range CanonicalArchitectSpecSections {
		canonicalIdx[name] = i
	}

	type topHeading struct {
		level int
		text  string
		line  int
		isATX bool
	}
	var topHeadings []topHeading
	for _, h := range doc.Headings() {
		if h.TopLevel && (h.Level == 1 || h.Level == 2) {
			topHeadings = append(topHeadings, topHeading{
				level: h.Level,
				text:  strings.TrimSpace(h.Text),
				line:  h.Line,
				isATX: h.IsATX,
			})
		}
	}

	seen := make(map[string]int, len(CanonicalArchitectSpecSections))
	orderSeen := make([]int, 0, len(CanonicalArchitectSpecSections))
	bodies := make(map[string]string, len(CanonicalArchitectSpecSections))
	var errs []string

	for i, h := range topHeadings {
		if !h.isATX {
			errs = append(errs, fmt.Sprintf(
				"Setext heading %q at line %d is not allowed (use ATX headings)",
				prescreens.RedactSecretsInText(h.text),
				h.line,
			))
			continue
		}
		if h.level == 1 {
			if len(orderSeen) > 0 {
				errs = append(errs, fmt.Sprintf(
					"mid-body top-level H1 heading %q at line %d is not allowed after canonical sections",
					prescreens.RedactSecretsInText(h.text),
					h.line,
				))
			}
			continue
		}
		if h.level != 2 {
			continue
		}
		cIdx, isCanonical := canonicalIdx[h.text]
		if !isCanonical {
			errs = append(errs, fmt.Sprintf(
				"non-canonical top-level H2 section %q at line %d is not allowed",
				prescreens.RedactSecretsInText(h.text),
				h.line,
			))
			continue
		}
		if prevLine, dup := seen[h.text]; dup {
			errs = append(errs, fmt.Sprintf(
				"duplicate canonical section %q at line %d (first seen at line %d)",
				prescreens.RedactSecretsInText(h.text),
				h.line,
				prevLine,
			))
			continue
		}
		seen[h.text] = h.line
		orderSeen = append(orderSeen, cIdx)

		startLine := h.line + 1 // 1-based inclusive
		endLine := len(doc.Lines)
		if i+1 < len(topHeadings) {
			endLine = topHeadings[i+1].line - 1
		}
		var body string
		if startLine >= 1 && startLine <= endLine && endLine <= len(doc.Lines) {
			body = strings.Join(doc.Lines[startLine-1:endLine], "\n")
		}
		bodies[h.text] = body
	}

	for _, name := range CanonicalArchitectSpecSections {
		safeName := prescreens.RedactSecretsInText(name)
		if _, ok := seen[name]; !ok {
			errs = append(errs, fmt.Sprintf("missing required section %q", safeName))
			continue
		}
		if strings.TrimSpace(mdutil.StripHTMLCommentsOutsideCode(bodies[name])) == "" {
			errs = append(errs, fmt.Sprintf("section %q has empty body", safeName))
		}
	}

	for i := 1; i < len(orderSeen); i++ {
		if orderSeen[i] < orderSeen[i-1] {
			errs = append(errs, fmt.Sprintf(
				"canonical section %q appears out of order after %q",
				prescreens.RedactSecretsInText(CanonicalArchitectSpecSections[orderSeen[i]]),
				prescreens.RedactSecretsInText(CanonicalArchitectSpecSections[orderSeen[i-1]]),
			))
		}
	}

	return bodies, errs
}

type proposedPathEntry struct {
	path  string
	isDir bool
}

type specProtectedPathMatcher struct {
	caseInsensitive bool
	patterns        []string
	patternSegs     [][]string
}

func newSpecProtectedPathMatcher(protectedPatterns []string, caseInsensitive bool) specProtectedPathMatcher {
	m := specProtectedPathMatcher{
		caseInsensitive: caseInsensitive,
		patterns:        protectedPatterns,
	}
	if caseInsensitive {
		m.patternSegs = make([][]string, len(protectedPatterns))
		for i, prot := range protectedPatterns {
			m.patternSegs[i] = strings.Split(prot, "/")
		}
	}
	return m
}

func (m specProtectedPathMatcher) matches(relPath string) bool {
	if len(m.patterns) == 0 {
		return false
	}
	norm := relPath
	for strings.HasPrefix(norm, "./") {
		norm = norm[2:]
	}
	norm = strings.Trim(norm, "/")
	if norm == "" {
		return false
	}
	if m.caseInsensitive {
		normSegs := strings.Split(norm, "/")
		for _, protSegs := range m.patternSegs {
			if len(normSegs) < len(protSegs) {
				continue
			}
			matched := true
			for i := range protSegs {
				if !strings.EqualFold(normSegs[i], protSegs[i]) {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
		return false
	}
	for _, prot := range m.patterns {
		if norm == prot || strings.HasPrefix(norm, prot+"/") {
			return true
		}
	}
	return false
}

func extractAndValidateSpecPaths(sectionBody string) ([]proposedPathEntry, []string) {
	spans := mdutil.ExtractInlineCodeSpans(sectionBody)
	seen := make(map[string]bool)
	dirByPath := make(map[string]bool)
	var errs []string

	for _, rawSpan := range spans {
		tok := strings.TrimSpace(rawSpan)
		if tok == "" {
			continue
		}
		// Skip multi-word commands/prose, URLs, flags, and code expressions.
		if strings.ContainsAny(tok, " \t\r\n(){}[]=<>,;\"'|") || strings.Contains(tok, "://") || strings.HasPrefix(tok, "-") {
			continue
		}
		// Reject explicit absolute paths (POSIX /foo, Windows \foo, \\server\share, C:\foo, C:/foo, C:foo).
		if isAbsoluteOrDrivePathToken(tok) {
			errs = append(errs, fmt.Sprintf(
				"Component & File Map contains absolute path %q (must be repo-relative)",
				sanitizeSpecInline(tok),
			))
			continue
		}

		// Strip optional line/range suffix (`:42`, `:10-20`, `#L10`, `#L10-L20`).
		cleaned := specPathLineSuffixRE.ReplaceAllString(tok, "")
		// Reject explicit traversal segments (`..`) across both POSIX and Windows separators before lexical cleaning.
		if fsutil.PathHasDotDotSegmentForOS(cleaned, "windows") {
			errs = append(errs, fmt.Sprintf(
				"Component & File Map contains path traversal %q",
				sanitizeSpecInline(tok),
			))
			continue
		}

		// Normalize Windows separators only on Windows so POSIX literal-backslash filenames are preserved.
		norm := cleaned
		if runtime.GOOS == "windows" {
			norm = strings.ReplaceAll(norm, `\`, "/")
		}

		for strings.HasPrefix(norm, "./") {
			norm = norm[2:]
		}
		isDir := strings.HasSuffix(norm, "/")
		norm = strings.TrimRight(norm, "/")
		if norm == "" || norm == "." {
			continue
		}

		// Skip obvious non-path code tokens (e.g. bare function/type names with no `/`
		// and not a known root filename, lowercase file extension, or explicit trailing-slash dir).
		if !isDir && !looksLikeRepoRelativePath(norm) {
			continue
		}

		norm = path.Clean(norm)
		if norm == "." || norm == ".." || strings.HasPrefix(norm, "../") {
			errs = append(errs, fmt.Sprintf(
				"Component & File Map contains path traversal %q",
				sanitizeSpecInline(tok),
			))
			continue
		}
		seen[norm] = true
		if isDir {
			dirByPath[norm] = true
		}
	}

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	entries := make([]proposedPathEntry, len(keys))
	for i, k := range keys {
		entries[i] = proposedPathEntry{path: k, isDir: dirByPath[k]}
	}
	return entries, errs
}

func isAbsoluteOrDrivePathToken(tok string) bool {
	return strings.HasPrefix(tok, "/") ||
		strings.HasPrefix(tok, `\`) ||
		(len(tok) >= 2 && isASCIIAlphaByte(tok[0]) && tok[1] == ':')
}

func isASCIIAlphaByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if isASCIIAlphaByte(s[i]) {
			return true
		}
	}
	return false
}

func looksLikeRepoRelativePath(norm string) bool {
	if strings.Contains(norm, "/") {
		// Reject canonical `<tier>/<effort>` pairs such as `frontier/high` or `standard/medium`.
		if strings.Count(norm, "/") == 1 {
			if a, b, ok := strings.Cut(norm, "/"); ok {
				if config.IsValidModelTier(strings.ToLower(a)) && config.IsValidEffortLevel(strings.ToLower(b)) {
					return false
				}
			}
		}
		return true
	}
	// Reject bare internal lockfile names.
	switch norm {
	case specLockFileName, spawnLogLockFileName, allowOnceLockFileName:
		return false
	}
	if knownRootFilenames[norm] {
		return true
	}
	// Dotfiles at repo root (e.g. `.stewardkit.toml`, `.gitignore`), requiring at least one ASCII letter.
	if strings.HasPrefix(norm, ".") && len(norm) > 1 && !strings.HasPrefix(norm, "..") {
		return hasASCIIAlpha(norm[1:])
	}
	// Bare filename with a lowercase file extension containing at least one ASCII letter
	// (e.g. `go.mod`, `embed.go`, `README.md`, `hooks.json`), avoiding pure-numeric dotted
	// tokens like `1.4`/`2.1.0` and Go package-qualified symbols like `config.Config`.
	dotIdx := strings.LastIndexByte(norm, '.')
	if dotIdx > 0 && dotIdx < len(norm)-1 {
		ext := norm[dotIdx+1:]
		if len(ext) <= 12 && specFileExtRE.MatchString(ext) {
			return true
		}
	}
	return false
}

func resolveEffectiveSpecRepoRoot(repoRoot string, cfg *config.Config) (string, error) {
	expandedRepo, err := config.ExpandUser(repoRoot)
	if err != nil {
		return "", err
	}
	resolvedRepo, err := fsutil.ResolveDirStrictCycles(expandedRepo)
	if err != nil {
		return "", err
	}
	if cfg != nil && cfg.Mode == config.ModeGlobal {
		if gitRoot := gitutil.FindGitRootPureFS(resolvedRepo); gitRoot != "" {
			return gitRoot, nil
		}
	}
	return resolvedRepo, nil
}

var canonicalPackageContainerRoots = []string{
	"internal", "pkg", "cmd", "src", "lib",
	"packages", "crates", "apps", "services", "modules",
}

func detectNewPackagesOrSubsystems(repoRoot string, cfg *config.Config, proposedEntries []proposedPathEntry) []string {
	return detectNewPackagesOrSubsystemsForOS(repoRoot, cfg, proposedEntries, runtime.GOOS == "darwin" || runtime.GOOS == "windows")
}

func detectNewPackagesOrSubsystemsForOS(
	repoRoot string,
	cfg *config.Config,
	proposedEntries []proposedPathEntry,
	caseInsensitive bool,
) []string {
	type pkgCandidate struct {
		container string
		pkgName   string
	}
	pkgMap := make(map[string]pkgCandidate) // dedupKey -> canonical container/pkg
	for _, entry := range proposedEntries {
		p := entry.path
		for _, container := range canonicalPackageContainerRoots {
			prefix := container + "/"
			var rest string
			if caseInsensitive {
				if len(p) <= len(prefix) || !strings.EqualFold(p[:len(prefix)], prefix) {
					continue
				}
				rest = p[len(prefix):]
			} else {
				if !strings.HasPrefix(p, prefix) {
					continue
				}
				rest = strings.TrimPrefix(p, prefix)
			}
			var pkgName string
			if slashIdx := strings.IndexByte(rest, '/'); slashIdx > 0 {
				pkgName = rest[:slashIdx]
			} else if entry.isDir && rest != "" && rest != "." && rest != ".." {
				pkgName = rest
			} else {
				break
			}
			if pkgName == "" || pkgName == "." || pkgName == ".." {
				break
			}
			dedupKey := container + "/" + pkgName
			if caseInsensitive {
				dedupKey = strings.ToLower(dedupKey)
			}
			if _, exists := pkgMap[dedupKey]; !exists {
				pkgMap[dedupKey] = pkgCandidate{container: container, pkgName: pkgName}
			}
			break
		}
	}
	if len(pkgMap) == 0 {
		return nil
	}

	effectiveRoot, err := resolveEffectiveSpecRepoRoot(repoRoot, cfg)
	if err != nil {
		return []string{fmt.Sprintf(
			"unable to inspect repository root for proposed packages/subsystems (%s)",
			prescreens.RedactSecretsInText(err.Error()),
		)}
	}

	root, err := fsutil.OpenVerifiedDirRoot(effectiveRoot)
	if err != nil {
		return []string{fmt.Sprintf(
			"unable to open repository root for proposed packages/subsystems (%s)",
			prescreens.RedactSecretsInText(err.Error()),
		)}
	}
	defer root.Close()

	keys := make([]string, 0, len(pkgMap))
	for k := range pkgMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	type containerCheckState uint8
	const (
		containerAbsent containerCheckState = iota + 1
		containerDir
		containerUnsafe
	)
	containerStates := make(map[string]containerCheckState, len(canonicalPackageContainerRoots))
	var reasons []string
	for _, k := range keys {
		cand := pkgMap[k]
		state, checked := containerStates[cand.container]
		if !checked {
			safeContainer := prescreens.RedactSecretsInText(cand.container)
			cInfo, cErr := root.Lstat(cand.container)
			switch {
			case errors.Is(cErr, os.ErrNotExist):
				state = containerAbsent
			case cErr != nil:
				state = containerUnsafe
				reasons = append(reasons, fmt.Sprintf(
					"unable to verify package/subsystem container directory %q (%s)",
					safeContainer,
					prescreens.SanitizeSubprocessErrorText(cErr.Error()),
				))
			case fsutil.IsInfoSymlinkOrJunction(cInfo) || !cInfo.IsDir():
				state = containerUnsafe
				reasons = append(reasons, fmt.Sprintf(
					"proposed package/subsystem container path %q is a symlink or non-directory",
					safeContainer,
				))
			default:
				state = containerDir
			}
			containerStates[cand.container] = state
		}
		// Only check <container>/<pkg> when <container> is a verified real directory.
		if state != containerDir {
			continue
		}
		rel := cand.container + "/" + cand.pkgName
		safeRel := prescreens.RedactSecretsInText(rel)
		info, statErr := root.Lstat(rel)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			reasons = append(reasons, fmt.Sprintf("proposed new package/subsystem directory %q", safeRel))
		case statErr != nil:
			reasons = append(reasons, fmt.Sprintf(
				"unable to verify existing package/subsystem directory %q (%s)",
				safeRel,
				prescreens.SanitizeSubprocessErrorText(statErr.Error()),
			))
		case fsutil.IsInfoSymlinkOrJunction(info) || !info.IsDir():
			reasons = append(reasons, fmt.Sprintf(
				"proposed package/subsystem path %q is a symlink or non-directory",
				safeRel,
			))
		}
	}
	return reasons
}

func leadingIndentCols(line string) int {
	cols := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			cols++
		case '\t':
			cols += 4 - (cols % 4)
		default:
			return cols
		}
	}
	return cols
}

func stripListMarker(trimmed string) (string, bool) {
	if len(trimmed) >= 2 &&
		(trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') &&
		(trimmed[1] == ' ' || trimmed[1] == '\t') {
		return strings.TrimSpace(trimmed[2:]), true
	}
	digits := 0
	for digits < len(trimmed) && digits < 9 && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits+1 < len(trimmed) &&
		(trimmed[digits] == '.' || trimmed[digits] == ')') &&
		(trimmed[digits+1] == ' ' || trimmed[digits+1] == '\t') {
		return strings.TrimSpace(trimmed[digits+2:]), true
	}
	return trimmed, false
}

func isATXHeadingLine(trimmed string) bool {
	if len(trimmed) == 0 || trimmed[0] != '#' {
		return false
	}
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	return n >= 1 && n <= 6 && (n == len(trimmed) || trimmed[n] == ' ' || trimmed[n] == '\t')
}

func stripATXSubheadingPrefix(trimmed string) (string, bool) {
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	if n >= 3 && n <= 6 && n < len(trimmed) && (trimmed[n] == ' ' || trimmed[n] == '\t') {
		return strings.TrimSpace(trimmed[n+1:]), true
	}
	return trimmed, false
}

// extractLabeledSectionValue searches sectionBody (after stripping HTML
// comments outside code via goldmark AST and skipping fenced/indented code
// blocks via goldmark ParseGFM) for all lines matching labelLower followed by
// `:` / `—` / `-` in strictly O(N) time, evaluating !isNoneValue per
// individual sub-bullet so a leading `- none.` never masks a real item.
func extractLabeledSectionValue(sectionBody, labelLower string) (string, bool) {
	cleaned := mdutil.StripHTMLCommentsOutsideCode(sectionBody)
	doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
	codeMask := doc.AllCodeLineMask()
	lines := doc.Lines

	foundAny := false
	firstMatchVal := ""

	for i := 0; i < len(lines); i++ {
		if i < len(codeMask) && codeMask[i] {
			continue
		}
		rawLine := lines[i]
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		// Strip leading Markdown list marker (`- `, `* `, `+ `, `1. `, `1) `)
		// or ATX subheading prefix (`### `..`###### `) before emphasis stripping.
		stripped, labelIsBullet := stripListMarker(trimmed)
		if !labelIsBullet {
			if headingText, ok := stripATXSubheadingPrefix(stripped); ok {
				stripped = headingText
			}
		}
		// Remove emphasis markers (`**`, `__`, `` ` ``) for label matching.
		plain := strings.ReplaceAll(stripped, "**", "")
		plain = strings.ReplaceAll(plain, "__", "")
		plain = strings.ReplaceAll(plain, "`", "")
		lower := strings.ToLower(plain)

		if !strings.HasPrefix(lower, labelLower) {
			continue
		}
		rest := strings.TrimSpace(plain[len(labelLower):])
		if strings.HasPrefix(rest, ":") {
			rest = strings.TrimSpace(rest[1:])
		} else if strings.HasPrefix(rest, "—") || strings.HasPrefix(rest, "-") {
			// Handle "Open Decisions / Unvetted Dependencies — None"
			rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(rest, "—"), "-"))
		} else if rest != "" {
			continue
		}

		val := rest
		if val == "" {
			// Collect following list items in O(N) by advancing i.
			// Bullet labels keep strict subIndent > labelIndent (preserving sibling isolation);
			// non-bullet labels also collect following bullets at subIndent >= labelIndent and tolerate
			// leading blank lines before the first bullet.
			labelIndent := leadingIndentCols(rawLine)
			var allSub []string
			var nonNoneSub []string
			sawLeadingBlank := false
			j := i + 1
			for ; j < len(lines); j++ {
				if j < len(codeMask) && codeMask[j] {
					break
				}
				subLine := lines[j]
				subTrim := strings.TrimSpace(subLine)
				if subTrim == "" {
					if !labelIsBullet && len(allSub) == 0 {
						sawLeadingBlank = true
						continue
					}
					break
				}
				if isATXHeadingLine(subTrim) {
					break
				}
				subIndent := leadingIndentCols(subLine)
				subStripped, subIsBullet := stripListMarker(subTrim)
				if labelIsBullet {
					if subIndent <= labelIndent {
						break
					}
				} else if subIsBullet {
					if subIndent < labelIndent {
						break
					}
				} else if sawLeadingBlank || subIndent <= labelIndent {
					break
				}
				if subIsBullet {
					subTrim = subStripped
				}
				if subTrim != "" {
					allSub = append(allSub, subTrim)
					if !isNoneValue(subTrim) {
						nonNoneSub = append(nonNoneSub, subTrim)
					}
				}
			}
			i = j - 1
			if len(nonNoneSub) > 0 {
				val = strings.Join(nonNoneSub, "; ")
			} else if len(allSub) > 0 {
				val = allSub[0]
			}
		}

		if !foundAny {
			foundAny = true
			firstMatchVal = val
		}
		if !isNoneValue(val) {
			return val, true
		}
	}
	if foundAny {
		return firstMatchVal, true
	}
	return "", false
}

func isNoneValue(val string) bool {
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(val), "`*_."))
	lower := strings.ToLower(s)
	return lower == "" || lower == "none" || lower == "n/a" || lower == "na" ||
		strings.HasPrefix(lower, "none ") ||
		strings.HasPrefix(lower, "none(") ||
		strings.HasPrefix(lower, "none—") ||
		strings.HasPrefix(lower, "none-") ||
		strings.HasPrefix(lower, "none.")
}

func validateArchitectModelFloor(rawTier, rawEffort, harness string, cfg *config.Config) (errs []string, warns []string) {
	effFloor := skills.ResolveEffectiveDomainFloor("architect", harness, cfg)
	minTier, minEffort := effFloor.EffectiveMinTier, effFloor.EffectiveMinEffort
	tier := strings.ToLower(strings.TrimSpace(rawTier))
	effort := strings.ToLower(strings.TrimSpace(rawEffort))
	enforceFloor := effFloor.EnforcementMode == "enforce"
	advisoryFloor := effFloor.EnforcementMode == "advisory"

	switch {
	case tier == "":
		warns = append(warns, fmt.Sprintf("model_tier omitted (architect minimum floor: %s/%s)", minTier, minEffort))
	case tier == config.ModelTierFallback:
		warns = append(warns, fmt.Sprintf("model_tier=fallback used (architect minimum floor: %s/%s)", minTier, minEffort))
	case !config.IsValidModelTier(tier):
		errs = append(errs, fmt.Sprintf(
			"invalid model_tier %q (expected one of %s, %s)",
			prescreens.RedactSecretsInText(rawTier),
			strings.Join(config.ValidModelTiers, ", "),
			config.ModelTierFallback,
		))
	case !config.ModelTierMeetsFloor(tier, minTier):
		msg := fmt.Sprintf(
			"model_tier %q is below architect minimum floor %q",
			prescreens.RedactSecretsInText(tier),
			prescreens.RedactSecretsInText(minTier),
		)
		if enforceFloor {
			errs = append(errs, msg)
		} else if advisoryFloor {
			warns = append(warns, msg)
		}
	}

	switch {
	case effort == "":
		warns = append(warns, fmt.Sprintf("effort omitted (architect minimum floor: %s/%s)", minTier, minEffort))
	case effort == config.EffortFallback:
		warns = append(warns, fmt.Sprintf("effort=fallback used (architect minimum floor: %s/%s)", minTier, minEffort))
	case !config.IsValidEffortLevel(effort):
		errs = append(errs, fmt.Sprintf(
			"invalid effort %q (expected one of %s, %s)",
			prescreens.RedactSecretsInText(rawEffort),
			strings.Join(config.ValidEffortLevels, ", "),
			config.EffortFallback,
		))
	case !config.EffortMeetsFloor(effort, minEffort):
		msg := fmt.Sprintf(
			"effort %q is below architect minimum floor %q",
			prescreens.RedactSecretsInText(effort),
			prescreens.RedactSecretsInText(minEffort),
		)
		if enforceFloor {
			errs = append(errs, msg)
		} else if advisoryFloor {
			warns = append(warns, msg)
		}
	}

	return errs, warns
}

func dedupeStringsInOrder(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func scanSpecPlaceholders(sectionName, sectionBody string) []string {
	cleaned := mdutil.StripHTMLCommentsOutsideCode(sectionBody)
	doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
	codeMask := doc.AllCodeLineMask()
	var errs []string
	for i, line := range doc.Lines {
		if i < len(codeMask) && codeMask[i] {
			continue
		}
		stripped := mdutil.StripInlineCodeSpans(line)
		if match := specPlaceholderRE.FindString(stripped); match != "" {
			cleanMatch := strings.TrimSpace(match)
			if len(cleanMatch) > 0 && !isASCIIAlphaByte(cleanMatch[0]) && cleanMatch[0] != '<' && cleanMatch[0] != '[' {
				cleanMatch = cleanMatch[1:]
			}
			if len(cleanMatch) > 0 && !isASCIIAlphaByte(cleanMatch[len(cleanMatch)-1]) && cleanMatch[len(cleanMatch)-1] != '>' && cleanMatch[len(cleanMatch)-1] != ']' {
				cleanMatch = cleanMatch[:len(cleanMatch)-1]
			}
			errs = append(errs, fmt.Sprintf(
				"section %q contains unfilled placeholder %q on line %d (resolve all decisions before saving)",
				prescreens.RedactSecretsInText(sectionName),
				prescreens.RedactSecretsInText(cleanMatch),
				i+1,
			))
		}
	}
	return errs
}

func specHasGFMTable(lines []string, codeMask []bool) bool {
	for i := 0; i+2 < len(lines); i++ {
		if i < len(codeMask) && codeMask[i] {
			continue
		}
		if (i+1) < len(codeMask) && codeMask[i+1] {
			continue
		}
		if (i+2) < len(codeMask) && codeMask[i+2] {
			continue
		}
		if strings.Contains(lines[i], "|") && specTableSepLineRE.MatchString(lines[i+1]) && strings.Contains(lines[i+2], "|") {
			return true
		}
	}
	return false
}

func specHasFencedBlock(doc *mdutil.Document) bool {
	for _, span := range doc.CodeBlockSpans() {
		if span.Fenced {
			return true
		}
	}
	return false
}

func specNonCodeNonWhitespaceChars(lines []string, codeMask []bool) int {
	total := 0
	for i, line := range lines {
		if i < len(codeMask) && codeMask[i] {
			continue
		}
		for _, r := range line {
			if r != ' ' && r != '\t' && r != '\r' && r != '\n' {
				total++
			}
		}
	}
	return total
}

func validateSpecSectionAnchors(sectionBodies map[string]string, proposedEntries []proposedPathEntry) []string {
	var errs []string
	isPresent := func(name string) (string, bool) {
		body, ok := sectionBodies[name]
		if !ok {
			return "", false
		}
		cleaned := mdutil.StripHTMLCommentsOutsideCode(body)
		if strings.TrimSpace(cleaned) == "" {
			return "", false
		}
		return cleaned, true
	}

	if _, ok := isPresent(CanonicalArchitectSpecSections[0]); ok && len(proposedEntries) < 1 {
		errs = append(errs, `section "Component & File Map" must list at least one repo-relative file or directory path in inline code`)
	}

	if cleaned, ok := isPresent(CanonicalArchitectSpecSections[1]); ok {
		doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
		codeMask := doc.AllCodeLineMask()
		hasCode := specHasFencedBlock(doc)
		hasTable := specHasGFMTable(doc.Lines, codeMask)
		hasInline := len(mdutil.ExtractInlineCodeSpans(cleaned)) > 0
		if !hasCode && !hasTable && !hasInline {
			errs = append(errs, `section "Interface & Invariant Contracts" must include at least one concrete code block, GFM table, or inline-code symbol/flag/key anchor`)
		}
	}

	if cleaned, ok := isPresent(CanonicalArchitectSpecSections[2]); ok {
		doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
		codeMask := doc.AllCodeLineMask()
		hasTable := specHasGFMTable(doc.Lines, codeMask)
		hasStateless := false
		for i, line := range doc.Lines {
			if i < len(codeMask) && codeMask[i] {
				continue
			}
			if specStatelessRE.MatchString(mdutil.StripInlineCodeSpans(line)) {
				hasStateless = true
				break
			}
		}
		nonWS := specNonCodeNonWhitespaceChars(doc.Lines, codeMask)
		if !hasTable && !(hasStateless && nonWS >= 25) {
			errs = append(errs, `section "Statechart & Failure Modes" must include a GFM statechart table or an explicit Stateless declaration with concrete failure/edge-case detail`)
		}
	}

	if cleaned, ok := isPresent(CanonicalArchitectSpecSections[3]); ok {
		doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
		codeMask := doc.AllCodeLineMask()
		hasTable := specHasGFMTable(doc.Lines, codeMask)
		hasInline := len(mdutil.ExtractInlineCodeSpans(cleaned)) > 0
		hasNone := false
		for i, line := range doc.Lines {
			if i < len(codeMask) && codeMask[i] {
				continue
			}
			if specNoneSiteRE.MatchString(line) {
				hasNone = true
				break
			}
		}
		nonWS := specNonCodeNonWhitespaceChars(doc.Lines, codeMask)
		if !hasInline && !hasTable && !(hasNone && nonWS >= 15) {
			errs = append(errs, `section "Sibling-Sink Inventory" must include at least one inline-code path/symbol anchor, GFM table, or explicit None/single-site rationale`)
		}
	}

	if cleaned, ok := isPresent(CanonicalArchitectSpecSections[5]); ok {
		doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
		codeMask := doc.AllCodeLineMask()
		hasCode := specHasFencedBlock(doc)
		hasTable := specHasGFMTable(doc.Lines, codeMask)
		hasInline := len(mdutil.ExtractInlineCodeSpans(cleaned)) > 0
		if !hasCode && !hasTable && !hasInline {
			errs = append(errs, `section "Work Slices & Test Matrix" must include at least one concrete code block, GFM table, or inline-code slice/test anchor`)
		}
	}

	return errs
}

func validateProtectedFileExplicitness(sectionBodies map[string]string, matchedProtected []string, caseInsensitive bool) []string {
	if len(matchedProtected) == 0 {
		return nil
	}
	type parsedSection struct {
		searchCleaned string
		diffWindows   []string
		hasBA         bool
	}
	var sections []parsedSection
	for i := 1; i < len(CanonicalArchitectSpecSections); i++ {
		raw, ok := sectionBodies[CanonicalArchitectSpecSections[i]]
		if !ok {
			continue
		}
		cleaned := mdutil.StripHTMLCommentsOutsideCode(raw)
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		doc := mdutil.ParseGFM(cleaned, mdutil.ParseOptions{})
		codeMask := doc.AllCodeLineMask()
		hasBefore := false
		hasAfter := false
		for idx, line := range doc.Lines {
			if idx < len(codeMask) && codeMask[idx] {
				continue
			}
			if specBeforeLabelRE.MatchString(line) {
				hasBefore = true
			}
			if specAfterLabelRE.MatchString(line) {
				hasAfter = true
			}
		}
		searchCleaned := cleaned
		if caseInsensitive {
			searchCleaned = strings.ToLower(cleaned)
		}
		var diffWindows []string
		for _, span := range doc.CodeBlockSpans() {
			if !span.Fenced || !strings.EqualFold(strings.TrimSpace(span.Info), "diff") {
				continue
			}
			start := span.StartLine - 4
			if start < 0 {
				start = 0
			}
			end := span.EndLine
			if end > len(doc.Lines) {
				end = len(doc.Lines)
			}
			win := strings.Join(doc.Lines[start:end], "\n")
			if caseInsensitive {
				win = strings.ToLower(win)
			}
			diffWindows = append(diffWindows, win)
		}
		sections = append(sections, parsedSection{
			searchCleaned: searchCleaned,
			diffWindows:   diffWindows,
			hasBA:         hasBefore && hasAfter,
		})
	}

	var errs []string
	seen := make(map[string]bool, len(matchedProtected))
	for _, p := range matchedProtected {
		if seen[p] {
			continue
		}
		seen[p] = true
		needle := p
		if caseInsensitive {
			needle = strings.ToLower(p)
		}
		covered := false
		for _, sec := range sections {
			for _, win := range sec.diffWindows {
				if strings.Contains(win, needle) {
					covered = true
					break
				}
			}
			if covered {
				break
			}
			if sec.hasBA && strings.Contains(sec.searchCleaned, needle) {
				covered = true
				break
			}
		}
		if !covered {
			safePath := prescreens.RedactSecretsInText(p)
			errs = append(errs, fmt.Sprintf(
				"proposed protected path %q matches bar.protected_files but spec lacks verbatim Before/After wording or fenced diff block covering %q",
				safePath,
				safePath,
			))
		}
	}
	return errs
}

func validatePolicyGlobExplicitness(hbBody string, matchedRatchet, matchedBlocked []string, caseInsensitive bool) []string {
	if len(matchedRatchet) == 0 && len(matchedBlocked) == 0 {
		return nil
	}
	cleaned := mdutil.StripHTMLCommentsOutsideCode(hbBody)
	lowerCleaned := strings.ToLower(cleaned)
	searchCleaned := cleaned
	if caseInsensitive {
		searchCleaned = lowerCleaned
	}
	hasRatchetKey := strings.Contains(lowerCleaned, "bar.ratchet_no_growth_globs")
	hasBlockedKey := strings.Contains(lowerCleaned, "bar.blocked_new_globs")

	var errs []string
	seenRatchet := make(map[string]bool, len(matchedRatchet))
	for _, p := range matchedRatchet {
		if seenRatchet[p] {
			continue
		}
		seenRatchet[p] = true
		needle := p
		if caseInsensitive {
			needle = strings.ToLower(p)
		}
		if !hasRatchetKey || !strings.Contains(searchCleaned, needle) {
			errs = append(errs, fmt.Sprintf(
				`section "Hard-Blocker & Trust-Boundary Check" must explicitly name bar.ratchet_no_growth_globs and matched path %q`,
				prescreens.RedactSecretsInText(p),
			))
		}
	}
	seenBlocked := make(map[string]bool, len(matchedBlocked))
	for _, p := range matchedBlocked {
		if seenBlocked[p] {
			continue
		}
		seenBlocked[p] = true
		needle := p
		if caseInsensitive {
			needle = strings.ToLower(p)
		}
		if !hasBlockedKey || !strings.Contains(searchCleaned, needle) {
			errs = append(errs, fmt.Sprintf(
				`section "Hard-Blocker & Trust-Boundary Check" must explicitly name bar.blocked_new_globs and matched path %q`,
				prescreens.RedactSecretsInText(p),
			))
		}
	}
	return errs
}
