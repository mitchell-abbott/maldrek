// Package sweepprep implements StewardKit's pre-sweep verification and frozen
// review handoff bundle generator (`maldrek sweep-prep` and
// `maldrek sweep-prep --baseline`) with 1:1 parity to Maldrek v3.
package sweepprep

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mitchell-abbott/maldrek/v3/internal/checkbar"
	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/doctor"
	"github.com/mitchell-abbott/maldrek/v3/internal/findings"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/mdutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/perfspecs"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/simplify"
	"github.com/mitchell-abbott/maldrek/v3/internal/skills"
	"github.com/mitchell-abbott/maldrek/v3/internal/sweepreceipt"
	"github.com/mitchell-abbott/maldrek/v3/internal/testparsers"
)

const (
	maxAutoSymbols         = 20
	maxGrepLinesPerQuery   = 25
	maxGrepLineChars       = 512
	maxGrepRawLineBytes    = 4096
	maxBatchedGrepBytes    = 8 * 1024 * 1024
	grepQueryTimeout       = 15 * time.Second
	maxInteractionRefBytes = 32_768
	maxTestOutputBytes     = 16_384
	maxSymbolLineLen       = 512
	defaultTestTimeoutSec  = 300
	defaultBaselineMaxByte = 100_000

	DefaultContextWindowTokens = 200_000
	MinMultiLaneMaxBytes       = 16_000
	MaxMultiLaneMaxBytes       = 250_000
	MinMultiLaneFileTrigger    = 4
	MaxMultiLaneFileTrigger    = 15
)

var (
	oidHexRE     = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
	hunkHeaderRE = regexp.MustCompile(`^@@\s+-[0-9,]+\s+\+[0-9,]+\s+@@\s*(.*)$`)

	// Strictly linear-time RE2 patterns (zero nested quantifiers) covering all 27 canonical languages.
	// Leading declaration modifiers (public/private/static/async/export/pub(...)/etc.) are stripped
	// in O(N) by stripLeadingDeclModifiers before matching.
	symbolDeclPatterns = []*regexp.Regexp{
		// Python / Elixir / Scala / Ruby def/defp
		regexp.MustCompile(`^defp?\s+(?:self\.)?([A-Za-z_][A-Za-z0-9_]*)\b`),
		// Cross-language class/interface/struct/enum/trait/record/object/protocol/actor/module/defmodule
		regexp.MustCompile(`^(?i:class|interface|struct|structure|enum|trait|record|object|protocol|actor|module|defmodule|defprotocol)\s+([A-Za-z_][A-Za-z0-9_.]*)\b`),
		// JS/TS / PHP / Lua / PowerShell / Shell function/filter
		regexp.MustCompile(`(?i)^(?:function|filter)\s+(?:[A-Za-z_][A-Za-z0-9_]*[.:])?([A-Za-z_][A-Za-z0-9_-]*)\b`),
		// Rust / Go / Zig / Gleam / Swift / Kotlin fn/func/fun
		regexp.MustCompile(`^(?:fn|func|fun)\s+(?:\([^)]{0,64}\)\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*[(\[<]`),
		// Perl / VB.NET sub/Sub/Function
		regexp.MustCompile(`(?i)^(?:sub|function)\s+([A-Za-z_][A-Za-z0-9_]*)\b`),
		// Shell / Bats POSIX function declaration: name() {
		regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*\(\s*\)\s*\{`),
		// R function assignment: name <- function( or name = function(
		regexp.MustCompile(`^([A-Za-z_.][A-Za-z0-9_.]*)\s*(?:<-|=)\s*function\s*\(`),
		// SQL DDL: CREATE [OR REPLACE] [TEMP|MATERIALIZED] FUNCTION|PROCEDURE|TABLE|VIEW|TRIGGER
		regexp.MustCompile(`(?i)^create\s+(?:or\s+replace\s+)?(?:temp(?:orary)?\s+)?(?:materialized\s+)?(?:function|procedure|table|view|trigger)\s+(?:if\s+not\s+exists\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)?([A-Za-z_][A-Za-z0-9_]*)\b`),
		// COBOL PROGRAM-ID and user SECTION headers
		regexp.MustCompile(`(?i)^program-id\.\s*([A-Za-z][A-Za-z0-9_-]*)`),
		regexp.MustCompile(`(?i)^([A-Za-z][A-Za-z0-9_-]*)\s+section\s*\.`),
		// Terraform / OpenTofu resource/data/module/variable/output blocks
		regexp.MustCompile(`^(?:resource|data)\s+"[^"]{1,128}"\s+"([A-Za-z_][A-Za-z0-9_-]*)"`),
		regexp.MustCompile(`^(?:module|variable|output)\s+"([A-Za-z_][A-Za-z0-9_-]*)"`),
		// OPA / Rego rule heads (distinct from Go short var decls)
		regexp.MustCompile(`^(?:default\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\([^)]{0,128}\)\s*(?::=|\bif\b)`),
		regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s+(?:contains\s+[A-Za-z_][A-Za-z0-9_]*\s+)?if\s*\{`),
		// Helm template define
		regexp.MustCompile(`^\{\{-?\s*define\s+"([A-Za-z0-9_.-]+)"\s*-?\}\}`),
		// JS/TS / Go const/type
		regexp.MustCompile(`^(?:const|type)\s+([A-Za-z_][A-Za-z0-9_]*)\s*[=:]`),
	}

	// Java / C# / C++ / Dart typed method/function declarations (checked separately
	// so leading control-flow/statement keywords are rejected before extracting the callee).
	typedMethodDeclRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_:<>?,.\[\]*&]{0,64})\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^()]{0,160}\)\s*(?:const\s*)?(?:async\s*)?(?:\{|=>)`)

	nonReturnTypeKeywords = map[string]bool{
		"if": true, "else": true, "elif": true, "for": true, "while": true,
		"until": true, "unless": true, "switch": true, "case": true, "match": true,
		"when": true, "return": true, "yield": true, "await": true, "throw": true,
		"raise": true, "new": true, "delete": true, "with": true, "try": true,
		"catch": true, "do": true, "loop": true, "select": true,
	}

	declModifierWords = map[string]bool{
		"export": true, "pub": true, "public": true, "private": true, "protected": true,
		"internal": true, "open": true, "fileprivate": true, "final": true, "sealed": true,
		"abstract": true, "static": true, "partial": true,
		"async": true, "extern": true, "friend": true, "shared": true,
		"override": true, "overridable": true, "overrides": true, "mustoverride": true,
		"notoverridable": true, "shadows": true, "virtual": true, "mutating": true,
		"suspend": true, "inline": true, "infix": true, "operator": true, "unsafe": true,
		"local": true, "implicit": true, "constexpr": true, "synchronized": true,
		"native": true, "readonly": true,
	}

	// AutoRefSymbolLanguageRegistry declares auto-reference symbol extraction
	// coverage for all 27 canonical languages in exact testparsers.SupportedLanguageNames() order.
	AutoRefSymbolLanguageRegistry = []prescreens.LanguageCapability{
		{Name: "Python", Status: prescreens.LanguageSupported, Extensions: []string{".py", ".pyi"}},
		{Name: "JS/TS/TSX", Status: prescreens.LanguageSupported, Extensions: []string{".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".mts", ".cts"}},
		{Name: "Go", Status: prescreens.LanguageSupported, Extensions: []string{".go"}},
		{Name: "Rust", Status: prescreens.LanguageSupported, Extensions: []string{".rs"}},
		{Name: "Java", Status: prescreens.LanguageSupported, Extensions: []string{".java"}},
		{Name: "Kotlin", Status: prescreens.LanguageSupported, Extensions: []string{".kt", ".kts"}},
		{Name: "C#", Status: prescreens.LanguageSupported, Extensions: []string{".cs"}},
		{Name: "Swift", Status: prescreens.LanguageSupported, Extensions: []string{".swift"}},
		{Name: "PHP", Status: prescreens.LanguageSupported, Extensions: []string{".php", ".phtml"}},
		{Name: "Zig", Status: prescreens.LanguageSupported, Extensions: []string{".zig"}},
		{Name: "C/C++", Status: prescreens.LanguageSupported, Extensions: []string{".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx"}},
		{Name: "Dart", Status: prescreens.LanguageSupported, Extensions: []string{".dart"}},
		{Name: "Gleam", Status: prescreens.LanguageSupported, Extensions: []string{".gleam"}},
		{Name: "Elixir", Status: prescreens.LanguageSupported, Extensions: []string{".ex", ".exs"}},
		{Name: "Scala", Status: prescreens.LanguageSupported, Extensions: []string{".scala", ".sc"}},
		{Name: "Ruby", Status: prescreens.LanguageSupported, Extensions: []string{".rb", ".rake", ".gemspec"}},
		{Name: "Lua", Status: prescreens.LanguageSupported, Extensions: []string{".lua"}},
		{Name: "Perl", Status: prescreens.LanguageSupported, Extensions: []string{".pl", ".pm", ".t"}},
		{Name: "Bats", Status: prescreens.LanguageSupported, Extensions: []string{".bats", ".sh", ".bash", ".zsh"}},
		{Name: "PowerShell", Status: prescreens.LanguageSupported, Extensions: []string{".ps1", ".psm1", ".psd1"}},
		{Name: "R", Status: prescreens.LanguageSupported, Extensions: []string{".r", ".R", ".Rmd"}},
		{Name: "VB.NET", Status: prescreens.LanguageSupported, Extensions: []string{".vb"}},
		{Name: "SQL", Status: prescreens.LanguageSupported, Extensions: []string{".sql"}},
		{Name: "COBOL", Status: prescreens.LanguageSupported, Extensions: []string{".cbl", ".cob", ".cpy", ".cut"}},
		{Name: "Terraform/OpenTofu", Status: prescreens.LanguageSupported, Extensions: []string{".tf", ".tfvars", ".tofu", ".hcl"}},
		{Name: "OPA/Rego", Status: prescreens.LanguageSupported, Extensions: []string{".rego"}},
		{Name: "Helm", Status: prescreens.LanguageSupported, Extensions: []string{".tpl"}},
	}

	trivialSymbols = map[string]bool{
		"main": true, "init": true, "setup": true, "teardown": true,
		"data": true, "item": true, "items": true, "value": true, "values": true,
		"result": true, "results": true, "config": true, "error": true, "errors": true,
		"index": true, "args": true, "kwargs": true, "self": true,
		"true": true, "false": true, "none": true, "null": true,
		"test": true, "tests": true, "mock": true,
		"path": true, "paths": true, "file": true, "files": true,
		"line": true, "lines": true, "text": true, "name": true, "names": true,
		"type": true, "kind": true, "mode": true, "opts": true, "info": true,
		"list": true, "dict": true, "temp": true, "util": true, "utils": true,
		"helper": true, "helpers": true, "default": true, "defaults": true,
		// Control-flow, declaration, and COBOL division boilerplate keywords
		"else": true, "while": true, "switch": true, "catch": true, "return": true,
		"throw": true, "typeof": true, "sizeof": true, "delete": true, "await": true,
		"yield": true, "case": true, "when": true, "match": true, "assert": true,
		"require": true, "print": true, "println": true, "printf": true, "echo": true,
		"local": true, "then": true, "done": true, "begin": true, "select": true,
		"insert": true, "update": true, "create": true, "alter": true, "drop": true,
		"where": true, "from": true, "into": true, "package": true, "import": true,
		"using": true, "include": true, "foreach": true, "until": true,
		"working-storage": true, "linkage": true, "local-storage": true,
		"input-output": true, "configuration": true, "procedure": true,
		"environment": true, "identification": true,
	}

	nonExemptPolicyFilenames = map[string]bool{
		".maldrek.toml":          true,
		".maldrek.local.toml":    true,
		".stewardkit.toml":       true,
		".stewardkit.local.toml": true,
	}
)

// SweepPrepError is returned when PrepareSweep or PrepareBaselineSweep cannot
// validate git/config state, options, or write the handoff bundle safely.
type SweepPrepError struct {
	Msg string
	Err error
}

func (e *SweepPrepError) Error() string {
	if e == nil {
		return ""
	}
	return prescreens.RedactSecretsInText(e.Msg)
}

func (e *SweepPrepError) Unwrap() error {
	return e.Err
}

// Bool returns a pointer to v for optional boolean option fields.
func Bool(v bool) *bool { return &v }

// String returns a pointer to v for optional string option fields.
func String(v string) *string { return &v }

// Int returns a pointer to v for optional integer option fields.
func Int(v int) *int { return &v }

// ChangedFile represents a single file changed between base_sha and head_sha.
type ChangedFile struct {
	Status  string  `json:"status"`
	Path    string  `json:"path"`
	OldPath *string `json:"old_path"`
	Exempt  bool    `json:"-"`
}

// ChangedFileJSON is the exact JSON schema emitted for reviewable_files / exempt_files.
type ChangedFileJSON struct {
	Status  string  `json:"status"`
	Path    string  `json:"path"`
	OldPath *string `json:"old_path"`
}

// InteractionRef holds a bounded repo-wide git grep lookup bundled for read-only reviewers.
type InteractionRef struct {
	Query     string   `json:"query"`
	Source    string   `json:"source"`
	Matches   []string `json:"matches"`
	Truncated bool     `json:"truncated"`
	TimedOut  bool     `json:"timed_out"`
}

// TestRunResult captures the bounded outcome of an opt-in `--run-tests` execution.
type TestRunResult struct {
	Command       []string `json:"command"`
	ExitCode      *int     `json:"exit_code"`
	Passed        bool     `json:"passed"`
	TimedOut      bool     `json:"timed_out"`
	DurationSec   float64  `json:"duration_sec"`
	OutputExcerpt string   `json:"output_excerpt"`
	Truncated     bool     `json:"truncated"`
}

type testRunResultAlias TestRunResult

func (r TestRunResult) redactedCopy() TestRunResult {
	cmd := make([]string, len(r.Command))
	for i, arg := range r.Command {
		cmd[i] = prescreens.SanitizeSubprocessErrorText(arg)
	}
	var ec *int
	if r.ExitCode != nil {
		v := *r.ExitCode
		ec = &v
	}
	return TestRunResult{
		Command:       cmd,
		ExitCode:      ec,
		Passed:        r.Passed,
		TimedOut:      r.TimedOut,
		DurationSec:   r.DurationSec,
		OutputExcerpt: prescreens.SanitizeSubprocessErrorText(r.OutputExcerpt),
		Truncated:     r.Truncated,
	}
}

// MarshalJSON serializes TestRunResult with SetEscapeHTML(false), a guaranteed
// non-nil Command slice (`[]`, never `null`), and non-mutating defense-in-depth
// secret redaction across Command and OutputExcerpt.
func (r TestRunResult) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(testRunResultAlias(r.redactedCopy()))
}

// SiblingSurfaceDir lists bounded tracked/regular sibling files within a
// directory/package touched by a pre-commit diff for whole-class verification.
type SiblingSurfaceDir struct {
	Directory    string   `json:"directory"`
	TouchedFiles []string `json:"touched_files"`
	SiblingFiles []string `json:"sibling_files"`
	Truncated    bool     `json:"truncated,omitempty"`
}

// PreCommitPriorFindings summarizes the active findings ledger for pre-commit
// fix-verification triage (`maldrek sweep-prep --pre-commit`).
type PreCommitPriorFindings struct {
	Exists                    bool                   `json:"exists"`
	StorageMode               string                 `json:"storage_mode"`
	File                      string                 `json:"file"`
	OpenCount                 int                    `json:"open_count"`
	ClosedCount               int                    `json:"closed_count"`
	OpenFollowupCount         int                    `json:"open_followup_count"`
	DroppedCount              int                    `json:"dropped_count"`
	FollowupCheckinRequired   bool                   `json:"followup_checkin_required"`
	MissingDropReasons        []string               `json:"missing_drop_reasons"`
	MissingRealCaseProvenance []string               `json:"missing_real_case_provenance"`
	Items                     []findings.FindingItem `json:"items"`
}

// ArchitectSpecSummary holds resolved Architect Spec metadata and bounded
// render-only content attached to a diff or pre-commit sweep handoff bundle.
type ArchitectSpecSummary struct {
	Present              bool                             `json:"present"`
	Source               string                           `json:"source,omitempty"`
	Path                 string                           `json:"path,omitempty"`
	Branch               string                           `json:"branch,omitempty"`
	Revision             int                              `json:"revision,omitempty"`
	UpdatedAt            string                           `json:"updated_at,omitempty"`
	SpecSHA256           string                           `json:"spec_sha256,omitempty"`
	OwnerCheckinRequired bool                             `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string                         `json:"owner_checkin_reasons"`
	ProposedPaths        []string                         `json:"proposed_paths"`
	Revisions            []sweepreceipt.SpecRevisionEntry `json:"revisions"`
	Truncated            bool                             `json:"truncated"`
	Content              string                           `json:"-"`
}

func sanitizeArchSpecContent(raw string) string {
	return prescreens.RedactSecretsInText(
		skills.SanitizeMultilineTerminalText(
			prescreens.RedactSecretsInText(raw),
		),
	)
}

func sanitizeArchSpecInline(s string) string {
	return mdutil.SanitizeInlineControlChars(prescreens.RedactSecretsInText(s))
}

func sanitizeArchSpecInlineSlice(src []string) []string {
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = sanitizeArchSpecInline(s)
	}
	return out
}

// RedactedCopy returns a deep, non-mutating copy of ArchitectSpecSummary with
// guaranteed non-nil slices, inline BiDi/ANSI + secret sanitization on metadata
// fields, and secret redaction on multiline Content.
func (s *ArchitectSpecSummary) RedactedCopy() ArchitectSpecSummary {
	if s == nil {
		return ArchitectSpecSummary{
			OwnerCheckinReasons: []string{},
			ProposedPaths:       []string{},
			Revisions:           []sweepreceipt.SpecRevisionEntry{},
		}
	}
	revs := make([]sweepreceipt.SpecRevisionEntry, len(s.Revisions))
	for i := range s.Revisions {
		revs[i] = s.Revisions[i].RedactedCopy()
	}
	return ArchitectSpecSummary{
		Present:              s.Present,
		Source:               sanitizeArchSpecInline(s.Source),
		Path:                 sanitizeArchSpecInline(s.Path),
		Branch:               sanitizeArchSpecInline(s.Branch),
		Revision:             s.Revision,
		UpdatedAt:            sanitizeArchSpecInline(s.UpdatedAt),
		SpecSHA256:           sanitizeArchSpecInline(s.SpecSHA256),
		OwnerCheckinRequired: s.OwnerCheckinRequired,
		OwnerCheckinReasons:  sanitizeArchSpecInlineSlice(s.OwnerCheckinReasons),
		ProposedPaths:        sanitizeArchSpecInlineSlice(s.ProposedPaths),
		Revisions:            revs,
		Truncated:            s.Truncated,
		Content:              sanitizeArchSpecContent(s.Content),
	}
}

type specRevisionEntryWire struct {
	Revision      int    `json:"revision"`
	UpdatedAt     string `json:"updated_at"`
	SpecSHA256    string `json:"spec_sha256"`
	Reason        string `json:"reason,omitempty"`
	AuthorAgentID string `json:"author_agent_id,omitempty"`
}

type architectSpecSummaryWire struct {
	Present              bool                    `json:"present"`
	Source               string                  `json:"source,omitempty"`
	Path                 string                  `json:"path,omitempty"`
	Branch               string                  `json:"branch,omitempty"`
	Revision             int                     `json:"revision,omitempty"`
	UpdatedAt            string                  `json:"updated_at,omitempty"`
	SpecSHA256           string                  `json:"spec_sha256,omitempty"`
	OwnerCheckinRequired bool                    `json:"owner_checkin_required"`
	OwnerCheckinReasons  []string                `json:"owner_checkin_reasons"`
	Revisions            []specRevisionEntryWire `json:"revisions"`
	Truncated            bool                    `json:"truncated,omitempty"`
}

// MarshalJSON serializes ArchitectSpecSummary with SetEscapeHTML(false),
// guaranteed non-nil slices (`[]`, never `null`), and single-pass secret
// redaction (avoiding double-redacting Revisions via SpecRevisionEntry.MarshalJSON).
func (s ArchitectSpecSummary) MarshalJSON() ([]byte, error) {
	red := s.RedactedCopy()
	revs := make([]specRevisionEntryWire, len(red.Revisions))
	for i, r := range red.Revisions {
		revs[i] = specRevisionEntryWire{
			Revision:      r.Revision,
			UpdatedAt:     r.UpdatedAt,
			SpecSHA256:    r.SpecSHA256,
			Reason:        r.Reason,
			AuthorAgentID: r.AuthorAgentID,
		}
	}
	return prescreens.MarshalJSONNoEscape(architectSpecSummaryWire{
		Present:              red.Present,
		Source:               red.Source,
		Path:                 red.Path,
		Branch:               red.Branch,
		Revision:             red.Revision,
		UpdatedAt:            red.UpdatedAt,
		SpecSHA256:           red.SpecSHA256,
		OwnerCheckinRequired: red.OwnerCheckinRequired,
		OwnerCheckinReasons:  red.OwnerCheckinReasons,
		Revisions:            revs,
		Truncated:            red.Truncated,
	})
}

// SweepOptions configures PrepareSweep.
// Nil AutoRefs, IncludeSkills, and IncludePrescreens default to true.
// Nil TestTimeout defaults to 300 seconds.
type SweepOptions struct {
	BaseRef               *string
	OutPath               *string
	SkipChecks            bool
	HomeDir               string
	SkillsHome            string
	DiskUsageFn           doctor.DiskUsageFunc
	PrevSHA               *string
	AllowProtected        bool
	AllowDirty            bool
	AckNonConvergence     bool
	GrepPatterns          []string
	AutoRefs              *bool
	IncludeSkills         *bool
	IncludePrescreens     *bool
	RunTests              bool
	TestCmd               *string
	TestTimeout           *int
	PreCommit             bool
	Simplify              bool
	ScopePaths            []string
	Freeze                bool
	ForceSecurityAudit    bool
	ForcePerformanceAudit bool
	ForceVerifierAudit    bool
	ForceReleaseAudit     bool
	ForceDocsClarityAudit bool
	SameSpotConflict      bool
	ArchSpecPath          string
	NoArchSpec            bool
	Harnesses             []string
	CacheDirOverride      string
	ContextTokens         *int
	MaxBytes              *int
	Env                   map[string]string
	Now                   *time.Time
}

// ReviewLaneJSON describes one disjoint subsystem review lane emitted by
// multi-lane diff partitioning.
type ReviewLaneJSON struct {
	Index      int      `json:"index"`
	Subsystems []string `json:"subsystems"`
	Files      []string `json:"files"`
	DiffBytes  int      `json:"diff_bytes"`
	Oversized  bool     `json:"oversized"`
}

// MultiLanePartitionJSON summarizes context-window-scaled multi-lane review
// partitioning for diff-scoped sweeps. Lanes is always non-nil (`[]`).
type MultiLanePartitionJSON struct {
	Enabled             bool             `json:"enabled"`
	Active              bool             `json:"active"`
	ContextTokens       int              `json:"context_tokens"`
	ContextTokensSource string           `json:"context_tokens_source"`
	LaneMaxBytes        int              `json:"lane_max_bytes"`
	LaneFileTrigger     int              `json:"lane_file_trigger"`
	Lanes               []ReviewLaneJSON `json:"lanes"`
}

// UntouchedBranchPackageJSON describes a branch-modified directory omitted from
// the incremental diff or non-convergence oscillating set.
type UntouchedBranchPackageJSON struct {
	Directory string   `json:"directory"`
	Files     []string `json:"files"`
}

// SweepPrepReport is the structured result returned by PrepareSweep.
// All slice fields are guaranteed non-nil so JSON serialization emits `[]`, never `null`.
type SweepPrepReport struct {
	OK                       bool
	Mode                     string
	RepoRoot                 string
	GitToplevel              string
	Branch                   string
	BaseRef                  string
	BaseSHA                  string
	HeadSHA                  string
	MergeBase                *string
	NonExemptTreeHash        string
	DiffSHA256               string
	FreezeActive             bool
	FreezePath               string
	RequiredReviewPasses     []string
	Dirty                    bool
	DirtyFiles               []string
	Checks                   []checks.CheckResult
	ReviewableFiles          []ChangedFile
	ExemptFiles              []ChangedFile
	DiffStat                 string
	DiffText                 string
	DiffBytes                int
	ZeroChangeExit           bool
	BundleMarkdown           string
	BundlePath               *string
	PrevSHA                  *string
	IncrementalDiffStat      string
	IncrementalDiffText      string
	IncrementalDiffBytes     int
	SecurityAuditEnabled     bool
	SecurityAuditRequired    bool
	SecurityTriggers         []skills.SecurityTrigger
	PerformanceAuditEnabled  bool
	PerformanceAuditRequired bool
	PerformanceTriggers      []skills.PerformanceTrigger
	PerformanceDomains       []string
	VerifierAuditEnabled     bool
	VerifierAuditRequired    bool
	VerifierTriggers         []skills.VerifierTrigger
	ReleaseAuditEnabled      bool
	ReleaseAuditRequired     bool
	ReleaseTriggers          []skills.ReleaseTrigger
	DocsClarityAuditEnabled  bool
	DocsClarityAuditRequired bool
	DocsClarityTriggers      []skills.DocsClarityTrigger
	DocsClarityBundlePath    string
	InteractionRefs          []InteractionRef
	SpecialistRouting        *skills.DiffSkillRouting
	LiveRepoContext          *skills.RepoContextPacket
	TestResult               *TestRunResult
	PrescreenFindings        []prescreens.PrescreenFinding
	OrchestrationMode        string
	WorkflowStateMachine     string
	PreCommit                bool
	PriorFindings            *PreCommitPriorFindings
	SiblingSurface           []SiblingSurfaceDir
	BranchSiblingSurface     []SiblingSurfaceDir
	MultiLanePartition       *MultiLanePartitionJSON
	UntouchedBranchPackages  []UntouchedBranchPackageJSON
	SimplifyEnabled          bool
	SimplifyRequired         bool
	SimplifyTriggers         []string
	SimplifyMode             bool
	SimplifyScope            string
	SimplifyScopePaths       []string
	OwnerCheckinRequired     bool
	SimplifyReport           *simplify.SimplifyReport
	ArchitectSpec            *ArchitectSpecSummary
	SpecBoundaryDrift        []string
}

// SweepPrepJSONPayload is the exact snake_case JSON schema emitted by `maldrek sweep-prep --json`.
type SweepPrepJSONPayload struct {
	OK                       bool                          `json:"ok"`
	Mode                     string                        `json:"mode"`
	OrchestrationMode        string                        `json:"orchestration_mode"`
	Repo                     string                        `json:"repo"`
	GitToplevel              string                        `json:"git_toplevel"`
	Branch                   string                        `json:"branch"`
	BaseRef                  string                        `json:"base_ref"`
	BaseSHA                  string                        `json:"base_sha"`
	HeadSHA                  string                        `json:"head_sha"`
	MergeBase                *string                       `json:"merge_base"`
	NonExemptTreeHash        string                        `json:"non_exempt_tree_hash"`
	DiffSHA256               string                        `json:"diff_sha256"`
	FreezeActive             bool                          `json:"freeze_active"`
	FreezePath               string                        `json:"freeze_path,omitempty"`
	RequiredReviewPasses     []string                      `json:"required_review_passes"`
	PrevSHA                  *string                       `json:"prev_sha"`
	Dirty                    bool                          `json:"dirty"`
	DirtyFiles               []string                      `json:"dirty_files"`
	Checks                   []checks.CheckResult          `json:"checks"`
	ReviewableFiles          []ChangedFileJSON             `json:"reviewable_files"`
	ExemptFiles              []ChangedFileJSON             `json:"exempt_files"`
	DiffStat                 string                        `json:"diff_stat"`
	DiffBytes                int                           `json:"diff_bytes"`
	IncrementalDiffStat      string                        `json:"incremental_diff_stat"`
	IncrementalDiffBytes     int                           `json:"incremental_diff_bytes"`
	SecurityAuditEnabled     bool                          `json:"security_audit_enabled"`
	SecurityAuditRequired    bool                          `json:"security_audit_required"`
	SecurityTriggers         []skills.SecurityTrigger      `json:"security_triggers"`
	PerformanceAuditEnabled  bool                          `json:"performance_audit_enabled"`
	PerformanceAuditRequired bool                          `json:"performance_audit_required"`
	PerformanceDomains       []string                      `json:"performance_domains"`
	PerformanceTriggers      []skills.PerformanceTrigger   `json:"performance_triggers"`
	VerifierAuditEnabled     bool                          `json:"verifier_audit_enabled"`
	VerifierAuditRequired    bool                          `json:"verifier_audit_required"`
	VerifierTriggers         []skills.VerifierTrigger      `json:"verifier_triggers"`
	ReleaseAuditEnabled      bool                          `json:"release_audit_enabled"`
	ReleaseAuditRequired     bool                          `json:"release_audit_required"`
	ReleaseTriggers          []skills.ReleaseTrigger       `json:"release_triggers"`
	DocsClarityAuditEnabled  bool                          `json:"docs_clarity_audit_enabled"`
	DocsClarityAuditRequired bool                          `json:"docs_clarity_audit_required"`
	DocsClarityTriggers      []skills.DocsClarityTrigger   `json:"docs_clarity_triggers"`
	DocsClarityBundlePath    string                        `json:"docs_clarity_bundle_path,omitempty"`
	InteractionRefs          []InteractionRef              `json:"interaction_refs"`
	SpecialistRouting        *skills.DiffSkillRoutingJSON  `json:"specialist_routing"`
	LiveRepoContext          *skills.RepoContextPacket     `json:"live_repo_context,omitempty"`
	TestResult               *TestRunResult                `json:"test_result"`
	PrescreenFindings        []prescreens.PrescreenFinding `json:"prescreen_findings"`
	ZeroChangeExit           bool                          `json:"zero_change_exit"`
	BundlePath               *string                       `json:"bundle_path"`
	PreCommit                bool                          `json:"pre_commit,omitempty"`
	PriorFindings            *PreCommitPriorFindings       `json:"prior_findings,omitempty"`
	SiblingSurface           []SiblingSurfaceDir           `json:"sibling_surface"`
	BranchSiblingSurface     []SiblingSurfaceDir           `json:"branch_sibling_surface,omitempty"`
	MultiLanePartition       *MultiLanePartitionJSON       `json:"multi_lane_partition,omitempty"`
	UntouchedBranchPackages  []UntouchedBranchPackageJSON  `json:"untouched_branch_packages,omitempty"`
	SimplifyEnabled          bool                          `json:"simplify_enabled"`
	SimplifyRequired         bool                          `json:"simplify_required"`
	SimplifyTriggers         []string                      `json:"simplify_triggers"`
	SimplifyMode             bool                          `json:"simplify_mode,omitempty"`
	SimplifyScope            string                        `json:"simplify_scope,omitempty"`
	SimplifyScopePaths       *[]string                     `json:"simplify_scope_paths,omitempty"`
	OwnerCheckinRequired     *bool                         `json:"owner_checkin_required,omitempty"`
	SimplifyReport           *simplify.SimplifyReport      `json:"simplify_report,omitempty"`
	ArchitectSpec            *ArchitectSpecSummary         `json:"architect_spec,omitempty"`
	SpecBoundaryDrift        []string                      `json:"spec_boundary_drift,omitempty"`
}

type sweepPrepJSONPayloadAlias SweepPrepJSONPayload

func (p SweepPrepJSONPayload) redactedCopy() SweepPrepJSONPayload {
	revOut := make([]ChangedFileJSON, len(p.ReviewableFiles))
	for i, cf := range p.ReviewableFiles {
		revOut[i] = ChangedFileJSON{
			Status:  prescreens.RedactSecretsInText(cf.Status),
			Path:    prescreens.RedactSecretsInText(cf.Path),
			OldPath: prescreens.RedactStringPtr(cf.OldPath),
		}
	}
	exOut := make([]ChangedFileJSON, len(p.ExemptFiles))
	for i, cf := range p.ExemptFiles {
		exOut[i] = ChangedFileJSON{
			Status:  prescreens.RedactSecretsInText(cf.Status),
			Path:    prescreens.RedactSecretsInText(cf.Path),
			OldPath: prescreens.RedactStringPtr(cf.OldPath),
		}
	}

	refsOut := make([]InteractionRef, len(p.InteractionRefs))
	for i, ref := range p.InteractionRefs {
		refsOut[i] = InteractionRef{
			Query:     prescreens.RedactSecretsInText(ref.Query),
			Source:    prescreens.RedactSecretsInText(ref.Source),
			Matches:   prescreens.RedactStringSlice(ref.Matches),
			Truncated: ref.Truncated,
			TimedOut:  ref.TimedOut,
		}
	}

	var routingOut *skills.DiffSkillRoutingJSON
	if p.SpecialistRouting != nil {
		rc := p.SpecialistRouting.RedactedCopy()
		routingOut = &rc
	}
	var liveCtxOut *skills.RepoContextPacket
	if p.LiveRepoContext != nil {
		lc := p.LiveRepoContext.RedactedCopy()
		liveCtxOut = &lc
	}
	var simplifyScopePathsOut *[]string
	if p.SimplifyScopePaths != nil {
		sp := prescreens.RedactStringSlice(*p.SimplifyScopePaths)
		simplifyScopePathsOut = &sp
	}
	var ownerCheckinOut *bool
	if p.OwnerCheckinRequired != nil {
		oc := *p.OwnerCheckinRequired
		ownerCheckinOut = &oc
	}
	var simplifyReportOut *simplify.SimplifyReport
	if p.SimplifyReport != nil {
		rc := p.SimplifyReport.RedactedCopy()
		simplifyReportOut = &rc
	}
	var archSpecOut *ArchitectSpecSummary
	if p.ArchitectSpec != nil {
		ac := p.ArchitectSpec.RedactedCopy()
		archSpecOut = &ac
	}

	return SweepPrepJSONPayload{
		OK:                       p.OK,
		Mode:                     prescreens.RedactSecretsInText(p.Mode),
		OrchestrationMode:        prescreens.RedactSecretsInText(p.OrchestrationMode),
		Repo:                     prescreens.RedactSecretsInText(p.Repo),
		GitToplevel:              prescreens.RedactSecretsInText(p.GitToplevel),
		Branch:                   prescreens.RedactSecretsInText(p.Branch),
		BaseRef:                  prescreens.RedactSecretsInText(p.BaseRef),
		BaseSHA:                  prescreens.RedactSecretsInText(p.BaseSHA),
		HeadSHA:                  prescreens.RedactSecretsInText(p.HeadSHA),
		MergeBase:                prescreens.RedactStringPtr(p.MergeBase),
		NonExemptTreeHash:        prescreens.RedactSecretsInText(p.NonExemptTreeHash),
		DiffSHA256:               prescreens.RedactSecretsInText(p.DiffSHA256),
		FreezeActive:             p.FreezeActive,
		FreezePath:               prescreens.RedactSecretsInText(p.FreezePath),
		RequiredReviewPasses:     prescreens.RedactStringSlice(p.RequiredReviewPasses),
		PrevSHA:                  prescreens.RedactStringPtr(p.PrevSHA),
		Dirty:                    p.Dirty,
		DirtyFiles:               prescreens.RedactStringSlice(p.DirtyFiles),
		Checks:                   prescreens.RedactCheckResults(p.Checks),
		ReviewableFiles:          revOut,
		ExemptFiles:              exOut,
		DiffStat:                 prescreens.RedactSecretsInText(p.DiffStat),
		DiffBytes:                p.DiffBytes,
		IncrementalDiffStat:      prescreens.RedactSecretsInText(p.IncrementalDiffStat),
		IncrementalDiffBytes:     p.IncrementalDiffBytes,
		SecurityAuditEnabled:     p.SecurityAuditEnabled,
		SecurityAuditRequired:    p.SecurityAuditRequired,
		SecurityTriggers:         cloneSecurityTriggers(p.SecurityTriggers),
		PerformanceAuditEnabled:  p.PerformanceAuditEnabled,
		PerformanceAuditRequired: p.PerformanceAuditRequired,
		PerformanceDomains:       prescreens.RedactStringSlice(p.PerformanceDomains),
		PerformanceTriggers:      clonePerformanceTriggers(p.PerformanceTriggers),
		VerifierAuditEnabled:     p.VerifierAuditEnabled,
		VerifierAuditRequired:    p.VerifierAuditRequired,
		VerifierTriggers:         cloneVerifierTriggers(p.VerifierTriggers),
		ReleaseAuditEnabled:      p.ReleaseAuditEnabled,
		ReleaseAuditRequired:     p.ReleaseAuditRequired,
		ReleaseTriggers:          cloneReleaseTriggers(p.ReleaseTriggers),
		DocsClarityAuditEnabled:  p.DocsClarityAuditEnabled,
		DocsClarityAuditRequired: p.DocsClarityAuditRequired,
		DocsClarityTriggers:      cloneDocsClarityTriggers(p.DocsClarityTriggers),
		DocsClarityBundlePath:    prescreens.RedactSecretsInText(p.DocsClarityBundlePath),
		InteractionRefs:          refsOut,
		SpecialistRouting:        routingOut,
		LiveRepoContext:          liveCtxOut,
		TestResult:               redactTestRunResult(p.TestResult),
		PrescreenFindings:        prescreens.RedactPrescreenFindings(p.PrescreenFindings),
		ZeroChangeExit:           p.ZeroChangeExit,
		BundlePath:               prescreens.RedactStringPtr(p.BundlePath),
		PreCommit:                p.PreCommit,
		PriorFindings:            cloneAndRedactPriorFindings(p.PriorFindings),
		SiblingSurface:           cloneAndRedactSiblingSurface(p.SiblingSurface),
		BranchSiblingSurface:     cloneAndRedactSiblingSurface(p.BranchSiblingSurface),
		MultiLanePartition:       cloneAndRedactMultiLanePartition(p.MultiLanePartition),
		UntouchedBranchPackages:  cloneAndRedactUntouchedBranchPackages(p.UntouchedBranchPackages),
		SimplifyEnabled:          p.SimplifyEnabled,
		SimplifyRequired:         p.SimplifyRequired,
		SimplifyTriggers:         prescreens.RedactStringSlice(p.SimplifyTriggers),
		SimplifyMode:             p.SimplifyMode,
		SimplifyScope:            prescreens.RedactSecretsInText(p.SimplifyScope),
		SimplifyScopePaths:       simplifyScopePathsOut,
		OwnerCheckinRequired:     ownerCheckinOut,
		SimplifyReport:           simplifyReportOut,
		ArchitectSpec:            archSpecOut,
		SpecBoundaryDrift:        prescreens.RedactStringSlice(p.SpecBoundaryDrift),
	}
}

// MarshalJSON serializes SweepPrepJSONPayload with SetEscapeHTML(false),
// guaranteed non-nil slices (`[]`, never `null`), and non-mutating defense-in-depth
// secret redaction.
func (p SweepPrepJSONPayload) MarshalJSON() ([]byte, error) {
	return prescreens.MarshalJSONNoEscape(sweepPrepJSONPayloadAlias(p.redactedCopy()))
}

// ToJSONPayload returns the exact JSON payload matching `maldrek sweep-prep --json`,
// applying mandatory defense-in-depth secret redaction across repo/git metadata, checks,
// interaction_refs, test_result, prescreen_findings, and simplify outputs.
func (r *SweepPrepReport) ToJSONPayload() SweepPrepJSONPayload {
	if r == nil {
		return SweepPrepJSONPayload{}.redactedCopy()
	}

	revOut := make([]ChangedFileJSON, len(r.ReviewableFiles))
	for i, cf := range r.ReviewableFiles {
		revOut[i] = ChangedFileJSON{Status: cf.Status, Path: cf.Path, OldPath: cf.OldPath}
	}
	exOut := make([]ChangedFileJSON, len(r.ExemptFiles))
	for i, cf := range r.ExemptFiles {
		exOut[i] = ChangedFileJSON{Status: cf.Status, Path: cf.Path, OldPath: cf.OldPath}
	}

	var srOut *skills.DiffSkillRoutingJSON
	if r.SpecialistRouting != nil {
		j := r.SpecialistRouting.ToRoutingJSON()
		srOut = &j
	}

	var (
		simplifyScopePathsOut *[]string
		ownerCheckinOut       *bool
		simplifyReportOut     *simplify.SimplifyReport
	)
	if r.SimplifyMode {
		sp := r.SimplifyScopePaths
		simplifyScopePathsOut = &sp
		oc := r.OwnerCheckinRequired
		ownerCheckinOut = &oc
	}
	if (r.SimplifyMode || r.SimplifyRequired) && r.SimplifyReport != nil {
		simplifyReportOut = r.SimplifyReport
	}

	return SweepPrepJSONPayload{
		OK:                       r.OK,
		Mode:                     r.Mode,
		OrchestrationMode:        r.OrchestrationMode,
		Repo:                     r.RepoRoot,
		GitToplevel:              r.GitToplevel,
		Branch:                   r.Branch,
		BaseRef:                  r.BaseRef,
		BaseSHA:                  r.BaseSHA,
		HeadSHA:                  r.HeadSHA,
		MergeBase:                r.MergeBase,
		NonExemptTreeHash:        r.NonExemptTreeHash,
		DiffSHA256:               r.DiffSHA256,
		FreezeActive:             r.FreezeActive,
		FreezePath:               r.FreezePath,
		RequiredReviewPasses:     r.RequiredReviewPasses,
		PrevSHA:                  r.PrevSHA,
		Dirty:                    r.Dirty,
		DirtyFiles:               r.DirtyFiles,
		Checks:                   r.Checks,
		ReviewableFiles:          revOut,
		ExemptFiles:              exOut,
		DiffStat:                 r.DiffStat,
		DiffBytes:                r.DiffBytes,
		IncrementalDiffStat:      r.IncrementalDiffStat,
		IncrementalDiffBytes:     r.IncrementalDiffBytes,
		SecurityAuditEnabled:     r.SecurityAuditEnabled,
		SecurityAuditRequired:    r.SecurityAuditRequired,
		SecurityTriggers:         r.SecurityTriggers,
		PerformanceAuditEnabled:  r.PerformanceAuditEnabled,
		PerformanceAuditRequired: r.PerformanceAuditRequired,
		PerformanceDomains:       r.PerformanceDomains,
		PerformanceTriggers:      r.PerformanceTriggers,
		VerifierAuditEnabled:     r.VerifierAuditEnabled,
		VerifierAuditRequired:    r.VerifierAuditRequired,
		VerifierTriggers:         r.VerifierTriggers,
		ReleaseAuditEnabled:      r.ReleaseAuditEnabled,
		ReleaseAuditRequired:     r.ReleaseAuditRequired,
		ReleaseTriggers:          r.ReleaseTriggers,
		DocsClarityAuditEnabled:  r.DocsClarityAuditEnabled,
		DocsClarityAuditRequired: r.DocsClarityAuditRequired,
		DocsClarityTriggers:      r.DocsClarityTriggers,
		DocsClarityBundlePath:    r.DocsClarityBundlePath,
		InteractionRefs:          r.InteractionRefs,
		SpecialistRouting:        srOut,
		LiveRepoContext:          r.LiveRepoContext,
		TestResult:               r.TestResult,
		PrescreenFindings:        r.PrescreenFindings,
		ZeroChangeExit:           r.ZeroChangeExit,
		BundlePath:               r.BundlePath,
		PreCommit:                r.PreCommit,
		PriorFindings:            r.PriorFindings,
		SiblingSurface:           r.SiblingSurface,
		BranchSiblingSurface:     r.BranchSiblingSurface,
		MultiLanePartition:       r.MultiLanePartition,
		UntouchedBranchPackages:  r.UntouchedBranchPackages,
		SimplifyEnabled:          r.SimplifyEnabled,
		SimplifyRequired:         r.SimplifyRequired,
		SimplifyTriggers:         r.SimplifyTriggers,
		SimplifyMode:             r.SimplifyMode,
		SimplifyScope:            r.SimplifyScope,
		SimplifyScopePaths:       simplifyScopePathsOut,
		OwnerCheckinRequired:     ownerCheckinOut,
		SimplifyReport:           simplifyReportOut,
		ArchitectSpec:            r.ArchitectSpec,
		SpecBoundaryDrift:        r.SpecBoundaryDrift,
	}.redactedCopy()
}

func redactFindingItem(item findings.FindingItem) findings.FindingItem {
	item.ID = prescreens.RedactSecretsInText(item.ID)
	item.Triage = prescreens.RedactSecretsInText(item.Triage)
	item.Bar = prescreens.RedactSecretsInText(item.Bar)
	item.Status = prescreens.RedactSecretsInText(item.Status)
	item.Summary = prescreens.RedactSecretsInText(item.Summary)
	item.Category = prescreens.RedactSecretsInText(item.Category)
	return item
}

func cloneAndRedactSiblingSurface(src []SiblingSurfaceDir) []SiblingSurfaceDir {
	out := make([]SiblingSurfaceDir, len(src))
	for i, d := range src {
		out[i] = SiblingSurfaceDir{
			Directory:    prescreens.RedactSecretsInText(d.Directory),
			TouchedFiles: prescreens.RedactStringSlice(d.TouchedFiles),
			SiblingFiles: prescreens.RedactStringSlice(d.SiblingFiles),
			Truncated:    d.Truncated,
		}
	}
	return out
}

func cloneAndRedactPriorFindings(src *PreCommitPriorFindings) *PreCommitPriorFindings {
	if src == nil {
		return nil
	}
	items := make([]findings.FindingItem, len(src.Items))
	for i, item := range src.Items {
		items[i] = redactFindingItem(item)
	}
	return &PreCommitPriorFindings{
		Exists:                    src.Exists,
		StorageMode:               prescreens.RedactSecretsInText(src.StorageMode),
		File:                      prescreens.RedactSecretsInText(src.File),
		OpenCount:                 src.OpenCount,
		ClosedCount:               src.ClosedCount,
		OpenFollowupCount:         src.OpenFollowupCount,
		DroppedCount:              src.DroppedCount,
		FollowupCheckinRequired:   src.FollowupCheckinRequired,
		MissingDropReasons:        prescreens.RedactStringSlice(src.MissingDropReasons),
		MissingRealCaseProvenance: prescreens.RedactStringSlice(src.MissingRealCaseProvenance),
		Items:                     items,
	}
}

func redactTestRunResult(tr *TestRunResult) *TestRunResult {
	if tr == nil {
		return nil
	}
	cp := tr.redactedCopy()
	return &cp
}

func nonNilStrings(s []string) []string {
	out := make([]string, len(s))
	copy(out, s)
	return out
}

func cloneSecurityTriggers(src []skills.SecurityTrigger) []skills.SecurityTrigger {
	out := make([]skills.SecurityTrigger, len(src))
	for i, t := range src {
		out[i] = skills.SecurityTrigger{
			Category: prescreens.RedactSecretsInText(t.Category),
			Path:     prescreens.RedactSecretsInText(t.Path),
			Reasons:  prescreens.RedactStringSlice(t.Reasons),
		}
	}
	return out
}

func clonePerformanceTriggers(src []skills.PerformanceTrigger) []skills.PerformanceTrigger {
	out := make([]skills.PerformanceTrigger, len(src))
	for i, t := range src {
		out[i] = skills.PerformanceTrigger{
			Category: prescreens.RedactSecretsInText(t.Category),
			Path:     prescreens.RedactSecretsInText(t.Path),
			Reasons:  prescreens.RedactStringSlice(t.Reasons),
		}
	}
	return out
}

func cloneVerifierTriggers(src []skills.VerifierTrigger) []skills.VerifierTrigger {
	out := make([]skills.VerifierTrigger, len(src))
	for i, t := range src {
		out[i] = skills.VerifierTrigger{
			Category: prescreens.RedactSecretsInText(t.Category),
			Path:     prescreens.RedactSecretsInText(t.Path),
			Reasons:  prescreens.RedactStringSlice(t.Reasons),
		}
	}
	return out
}

func cloneReleaseTriggers(src []skills.ReleaseTrigger) []skills.ReleaseTrigger {
	out := make([]skills.ReleaseTrigger, len(src))
	for i, t := range src {
		out[i] = skills.ReleaseTrigger{
			Category: prescreens.RedactSecretsInText(t.Category),
			Path:     prescreens.RedactSecretsInText(t.Path),
			Reasons:  prescreens.RedactStringSlice(t.Reasons),
		}
	}
	return out
}

func cloneDocsClarityTriggers(src []skills.DocsClarityTrigger) []skills.DocsClarityTrigger {
	out := make([]skills.DocsClarityTrigger, len(src))
	for i, t := range src {
		out[i] = skills.DocsClarityTrigger{
			Category: prescreens.RedactSecretsInText(t.Category),
			Path:     prescreens.RedactSecretsInText(t.Path),
			Reasons:  prescreens.RedactStringSlice(t.Reasons),
		}
	}
	return out
}

func validateBaseRef(ref, label string) (string, error) {
	validRef, err := checkbar.ValidateLabeledGitRef(ref, label)
	if err != nil {
		return "", &SweepPrepError{Msg: err.Error(), Err: err}
	}
	return validRef, nil
}

func resolveSweepRepoRoot(repoRoot string) (string, error) {
	root, err := checkbar.ResolveRepoRoot(repoRoot)
	if err != nil {
		return "", wrapCheckBarError(err)
	}
	return root, nil
}

func loadSweepConfig(ctx context.Context, rootPre, resolvedHome string, env map[string]string) (*config.Config, error) {
	resolvedCfg, err := config.ResolveWithSources(ctx, rootPre, config.LoadOptions{
		HomeDir: resolvedHome,
		Env:     env,
	})
	if err != nil {
		return nil, err
	}
	cfg := resolvedCfg.Config
	if cfg.Mode == config.ModeExcluded {
		return nil, &SweepPrepError{
			Msg: "directory is excluded by user config (projectless.exclude_paths)",
		}
	}
	return cfg, nil
}

func resolveRepoAndGitRoot(ctx context.Context, repoRoot string) (root, gitToplevel, repoSubpath, scope string, caseInsensitive bool, err error) {
	root, err = resolveSweepRepoRoot(repoRoot)
	if err != nil {
		return "", "", "", "", false, err
	}

	toplevelStr, topErr := gitutil.RepoRoot(ctx, root)
	if topErr != nil || strings.TrimSpace(toplevelStr) == "" {
		return "", "", "", "", false, &SweepPrepError{Msg: "not a git repository", Err: topErr}
	}
	toplevelStr = strings.TrimSpace(toplevelStr)
	gitToplevel, err = filepath.EvalSymlinks(toplevelStr)
	if err != nil {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("unable to resolve git toplevel %s: %v", toplevelStr, err),
			Err: err,
		}
	}

	relSub, err := filepath.Rel(gitToplevel, root)
	if err != nil || relSub == ".." || strings.HasPrefix(relSub, ".."+string(os.PathSeparator)) || filepath.IsAbs(relSub) {
		return "", "", "", "", false, &SweepPrepError{
			Msg: fmt.Sprintf("repository path %s is outside git worktree %s", root, gitToplevel),
			Err: err,
		}
	}
	caseInsensitive = gitutil.IsGitIgnorecase(ctx, gitToplevel)
	if relSub == "." {
		repoSubpath = ""
	} else {
		repoSubpath = filepath.ToSlash(relSub)
	}
	scope = gitutil.FormatSubpathScope(repoSubpath, caseInsensitive)
	return root, gitToplevel, repoSubpath, scope, caseInsensitive, nil
}

func resolveOptionalHomeDir(homeDir string, env map[string]string) (string, error) {
	resolved, err := config.ResolveOptionalHomeDirWithEnv(homeDir, env, "")
	if err != nil {
		return "", &SweepPrepError{Msg: err.Error(), Err: err}
	}
	return resolved, nil
}

func resolveSweepHomeDirs(homeDir, skillsHome string, env map[string]string) (string, string, error) {
	resolvedHome, err := resolveOptionalHomeDir(homeDir, env)
	if err != nil {
		return "", "", err
	}
	resolvedSkillsHome := resolvedHome
	if skillsHome != "" {
		resolvedSkillsHome, err = resolveOptionalHomeDir(skillsHome, env)
		if err != nil {
			return "", "", err
		}
	}
	return resolvedHome, resolvedSkillsHome, nil
}

func parseDiffNameStatusZ(
	raw string,
	repoSubpath string,
	exemptPatterns []string,
	caseInsensitive bool,
) (reviewable, exempt []ChangedFile, exemptGitPaths, committedPaths []string) {
	reviewable = make([]ChangedFile, 0)
	exempt = make([]ChangedFile, 0)
	committedPaths = make([]string, 0)
	reviewableGitPaths := make(map[string]bool)
	var exemptGitCandidates []string

	skills.ForEachDiffNameStatusZEntry(raw, func(status, pathA, pathB string, isRenameOrCopy bool) {
		if isRenameOrCopy {
			oldGit, newGit := pathA, pathB
			oldRel, oldInside := prescreens.ToRepoRel(oldGit, repoSubpath, caseInsensitive)
			newRel, newInside := prescreens.ToRepoRel(newGit, repoSubpath, caseInsensitive)
			if oldInside && oldRel != "" && oldRel != "." {
				committedPaths = append(committedPaths, oldRel)
			}
			if newInside && newRel != "" && newRel != "." {
				committedPaths = append(committedPaths, newRel)
			}
			isExempt := oldInside && newInside &&
				prescreens.IsPathExempt(oldRel, exemptPatterns) &&
				prescreens.IsPathExempt(newRel, exemptPatterns)
			oldCopy := oldRel
			cf := ChangedFile{Status: status, Path: newRel, OldPath: &oldCopy, Exempt: isExempt}
			if isExempt {
				exempt = append(exempt, cf)
				exemptGitCandidates = append(exemptGitCandidates, oldGit, newGit)
			} else {
				reviewable = append(reviewable, cf)
				reviewableGitPaths[oldGit] = true
				reviewableGitPaths[newGit] = true
			}
			return
		}
		gitPath := pathA
		rel, inside := prescreens.ToRepoRel(gitPath, repoSubpath, caseInsensitive)
		if inside && rel != "" && rel != "." {
			committedPaths = append(committedPaths, rel)
		}
		isExempt := inside && prescreens.IsPathExempt(rel, exemptPatterns)
		cf := ChangedFile{Status: status, Path: rel, OldPath: nil, Exempt: isExempt}
		if isExempt {
			exempt = append(exempt, cf)
			exemptGitCandidates = append(exemptGitCandidates, gitPath)
		} else {
			reviewable = append(reviewable, cf)
			reviewableGitPaths[gitPath] = true
		}
	})

	seenExempt := make(map[string]bool)
	for _, p := range exemptGitCandidates {
		if !reviewableGitPaths[p] && !seenExempt[p] {
			seenExempt[p] = true
			exemptGitPaths = append(exemptGitPaths, p)
		}
	}
	return reviewable, exempt, exemptGitPaths, committedPaths
}

func wrapCheckBarError(err error) error {
	var cbErr *checkbar.CheckBarError
	if errors.As(err, &cbErr) {
		return &SweepPrepError{Msg: cbErr.Error(), Err: cbErr}
	}
	return &SweepPrepError{Msg: err.Error(), Err: err}
}

func runFoldedBarGateChecksWithResolvedGit(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	allowProtected bool,
	protBaseRef *string,
	resolvedGitIn *checkbar.ResolvedGitInput,
	homeDir string,
	currentBranch string,
	env map[string]string,
) ([]checks.CheckResult, error) {
	batchRes, err := checkbar.RunFoldedBarGatesBatch(ctx, repoRoot, cfg, checkbar.FoldedBarGatesBatchOptions{
		AllowProtected: allowProtected,
		BaseRef:        protBaseRef,
		ResolvedGit:    resolvedGitIn,
		HomeDir:        homeDir,
		CurrentBranch:  currentBranch,
		Env:            env,
	})
	if err != nil {
		return nil, wrapCheckBarError(err)
	}
	return []checks.CheckResult{
		batchRes.ProtectedFiles,
		batchRes.BlockedNewGlobs,
		batchRes.NoTestFigures,
		batchRes.SpecialistGeneratedAt,
		batchRes.RepoSpecialistsFresh,
		batchRes.IntentPropagation,
	}, nil
}

func boolPtr(b bool) *bool { return &b }

func shouldIncludeTriage(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	return cfg.OrchestrationMode != "single-agent" && cfg.EffectiveWorkflow().IndependentTriage
}

func shouldIncludeCoordinator(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if cfg.OrchestrationMode == "single-agent" {
		return false
	}
	wf := cfg.EffectiveWorkflow()
	return wf.IndependentTriage ||
		wf.StateMachine != "off" ||
		cfg.EffectiveCoordinatorAckPause() != "off"
}

func resolveSweepNonConvergenceCheckWithMode(nc checks.CheckResult, ack bool, mode string) checks.CheckResult {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "off":
		return checks.CheckResult{
			Name:   "non_convergence",
			Status: checks.StatusPass,
			Detail: "skipped by workflow.non_convergence_mode = off",
		}
	case "advisory":
		if nc.Status == checks.StatusFail {
			nc.Status = checks.StatusWarn
		}
		if nc.Status == checks.StatusWarn && ack {
			nc.Detail += " (acknowledged via --ack-non-convergence)"
		}
		return nc
	default:
		if nc.Status != checks.StatusWarn {
			return nc
		}
		if ack {
			nc.Detail += " (acknowledged via --ack-non-convergence)"
			return nc
		}
		nc.Status = checks.StatusFail
		nc.Detail += " (re-run with --ack-non-convergence only after owner check-in)"
		return nc
	}
}

func runPreSweepChecks(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch string,
	effectiveBase string,
	dirty bool,
	dirtyFiles []string,
	allowProtected bool,
	ackNonConvergence bool,
	homeDir string,
	diskUsageFn doctor.DiskUsageFunc,
	baselineMode bool,
	explicitBaseRef *string,
) ([]checks.CheckResult, error) {
	results, _, err := runPreSweepChecksWithResolvedGit(
		ctx,
		repoRoot,
		cfg,
		branch,
		effectiveBase,
		dirty,
		dirtyFiles,
		allowProtected,
		false,
		ackNonConvergence,
		homeDir,
		"",
		diskUsageFn,
		baselineMode,
		explicitBaseRef,
		nil,
	)
	return results, err
}

func runPreSweepChecksWithResolvedGit(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch string,
	effectiveBase string,
	dirty bool,
	dirtyFiles []string,
	allowProtected bool,
	allowDirty bool,
	ackNonConvergence bool,
	homeDir string,
	resolvedDiffBase string,
	diskUsageFn doctor.DiskUsageFunc,
	baselineMode bool,
	explicitBaseRef *string,
	resolvedGitIn *checkbar.ResolvedGitInput,
) ([]checks.CheckResult, []findings.NonConvergenceWarning, error) {
	return runPreSweepChecksWithEnv(
		ctx,
		repoRoot,
		cfg,
		branch,
		effectiveBase,
		dirty,
		dirtyFiles,
		allowProtected,
		allowDirty,
		ackNonConvergence,
		homeDir,
		nil,
		resolvedDiffBase,
		diskUsageFn,
		baselineMode,
		explicitBaseRef,
		resolvedGitIn,
	)
}

func runPreSweepChecksWithEnv(
	ctx context.Context,
	repoRoot string,
	cfg *config.Config,
	branch string,
	effectiveBase string,
	dirty bool,
	dirtyFiles []string,
	allowProtected bool,
	allowDirty bool,
	ackNonConvergence bool,
	homeDir string,
	env map[string]string,
	resolvedDiffBase string,
	diskUsageFn doctor.DiskUsageFunc,
	baselineMode bool,
	explicitBaseRef *string,
	resolvedGitIn *checkbar.ResolvedGitInput,
) ([]checks.CheckResult, []findings.NonConvergenceWarning, error) {
	results := make([]checks.CheckResult, 0, 16)
	results = append(results, doctor.CheckDiskSpaceWithOptions(repoRoot, cfg, nil, diskUsageFn))

	syncDocChecks, err := checkbar.RunRepoSyncAndDocChecks(ctx, repoRoot, cfg, config.LoadOptions{HomeDir: homeDir, Env: env})
	if err != nil {
		return nil, nil, err
	}
	results = append(results, syncDocChecks...)

	var doctorPre *doctor.GitHygienePreResolved
	if resolvedGitIn != nil && strings.TrimSpace(resolvedGitIn.GitToplevel) != "" {
		treeCleanKnown := resolvedGitIn.RepoSubpath == ""
		doctorPre = &doctor.GitHygienePreResolved{
			Known:          true,
			InGitRepo:      true,
			GitToplevel:    resolvedGitIn.GitToplevel,
			Branch:         branch,
			TreeCleanKnown: treeCleanKnown,
			TreeClean:      treeCleanKnown && !resolvedGitIn.HasWorktreeChanges,
		}
	}
	results = append(results, doctor.CheckGitHygieneWithOptions(ctx, repoRoot, cfg, doctorPre))

	var protBaseRef *string
	gateBaseRef := effectiveBase
	if baselineMode {
		protBaseRef = explicitBaseRef
		if explicitBaseRef != nil {
			gateBaseRef = *explicitBaseRef
		} else {
			gateBaseRef = ""
		}
	} else {
		b := effectiveBase
		protBaseRef = &b
	}
	batchRes, err := checkbar.RunFoldedBarGatesBatch(ctx, repoRoot, cfg, checkbar.FoldedBarGatesBatchOptions{
		AllowProtected:           allowProtected,
		BaseRef:                  protBaseRef,
		ResolvedGit:              resolvedGitIn,
		IncludeGlobalZero:        true,
		IncludeUnconfirmedIntent: true,
		IncludeRealCases:         true,
		HomeDir:                  homeDir,
		CurrentBranch:            branch,
		Env:                      env,
	})
	if err != nil {
		return nil, nil, wrapCheckBarError(err)
	}
	results = append(results,
		batchRes.ProtectedFiles,
		batchRes.BlockedNewGlobs,
		batchRes.NoTestFigures,
		batchRes.SpecialistGeneratedAt,
		batchRes.RepoSpecialistsFresh,
		batchRes.IntentPropagation,
		batchRes.GlobalZeroFootprint,
		batchRes.UnconfirmedIntent,
		batchRes.RealCasesOnly,
	)

	hygDiffBase := strings.TrimSpace(resolvedDiffBase)
	if hygDiffBase == "" && resolvedGitIn != nil {
		hygDiffBase = strings.TrimSpace(resolvedGitIn.DiffBase)
	}
	var hygPre *findings.PreResolvedGit
	if resolvedGitIn != nil && strings.TrimSpace(resolvedGitIn.GitToplevel) != "" {
		hygPre = &findings.PreResolvedGit{
			GitToplevel:       resolvedGitIn.GitToplevel,
			RepoSubpath:       resolvedGitIn.RepoSubpath,
			Branch:            branch,
			TreeClean:         !resolvedGitIn.HasWorktreeChanges,
			ChangedPathsKnown: !baselineMode,
			ChangedPaths:      resolvedGitIn.CommittedChangedPaths,
			CaseInsensitive:   resolvedGitIn.CaseInsensitive,
		}
	}
	var nonConvWarnings []findings.NonConvergenceWarning
	hygRep, hygErr := findings.CheckFindingsHygiene(ctx, repoRoot, findings.HygieneOptions{
		BaseRef:          gateBaseRef,
		DiffBase:         hygDiffBase,
		Branch:           branch,
		RequireZeroOpen:  false,
		RequireCompleted: false,
		HomeDir:          homeDir,
		Config:           cfg,
		PreResolvedGit:   hygPre,
	})
	if hygErr != nil {
		results = append(results, checks.CheckResult{
			Name:   "findings_hygiene",
			Status: checks.StatusFail,
			Detail: prescreens.SanitizeSubprocessErrorText(hygErr.Error()),
		})
	} else {
		results = append(results, hygRep.Check)
		if hygRep.NonConvergenceCheck != nil {
			results = append(results, resolveSweepNonConvergenceCheckWithMode(*hygRep.NonConvergenceCheck, ackNonConvergence, cfg.EffectiveNonConvergenceMode()))
		}
		if cfg.EffectiveNonConvergenceMode() != "off" && hygRep.List != nil && len(hygRep.List.NonConvergenceWarnings) > 0 {
			nonConvWarnings = append([]findings.NonConvergenceWarning(nil), hygRep.List.NonConvergenceWarnings...)
		}
	}

	if !dirty {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusPass,
			Detail: "working tree is clean",
		})
	} else if baselineMode {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusWarn,
			Detail: fmt.Sprintf("%d uncommitted/untracked path(s) \u2014 checkpoint-commit before freezing review", len(dirtyFiles)),
		})
	} else if allowDirty {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusWarn,
			Detail: fmt.Sprintf("%d uncommitted/untracked path(s) (allowed via --allow-dirty preview; commit a checkpoint before freezing review)", len(dirtyFiles)),
		})
	} else {
		results = append(results, checks.CheckResult{
			Name:   "working_tree",
			Status: checks.StatusFail,
			Detail: fmt.Sprintf("uncommitted changes present (%d path(s)); commit a checkpoint first or pass --allow-dirty for preview", len(dirtyFiles)),
		})
	}

	if baselineMode {
		label := fmt.Sprintf("branch '%s'", branch)
		if branch == "HEAD" {
			label = "detached HEAD"
		}
		results = append(results, checks.CheckResult{
			Name:   "branch_target",
			Status: checks.StatusPass,
			Detail: fmt.Sprintf("baseline sweep valid on %s", label),
		})
	} else {
		normalizedBase, normErr := gitutil.NormalizeBaseBranchName(ctx, repoRoot, effectiveBase)
		if normErr != nil || normalizedBase == "" {
			normalizedBase = effectiveBase
		}
		if branch != "HEAD" && (branch == normalizedBase || branch == cfg.Git.DefaultBranch) {
			results = append(results, checks.CheckResult{
				Name:   "branch_target",
				Status: checks.StatusFail,
				Detail: fmt.Sprintf("on default/base branch '%s'; switch to a feature branch before sweeping", branch),
			})
		} else {
			branchLabel := fmt.Sprintf("feature branch '%s'", branch)
			if branch == "HEAD" {
				branchLabel = "detached HEAD"
			}
			results = append(results, checks.CheckResult{
				Name:   "branch_target",
				Status: checks.StatusPass,
				Detail: fmt.Sprintf("%s against '%s'", branchLabel, effectiveBase),
			})
		}
	}

	return results, nonConvWarnings, nil
}

func isNontrivialSymbol(name string) bool {
	if len(name) < 4 {
		return false
	}
	if strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__") {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "test_") || strings.HasPrefix(name, "Test") {
		return false
	}
	stripped := strings.TrimLeft(name, "_")
	if len(stripped) < 4 {
		return false
	}
	return !trivialSymbols[strings.ToLower(stripped)]
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		return "", len(s) > 0
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i], true
		}
		count++
	}
	return s, false
}

func hasLeadingKeywordCI(s, kw string) bool {
	if len(s) <= len(kw) || !strings.EqualFold(s[:len(kw)], kw) {
		return false
	}
	return s[len(kw)] == ' ' || s[len(kw)] == '\t'
}

func stripLeadingDeclModifiers(s string) string {
	rem := strings.TrimSpace(s)
	for step := 0; step < 6 && len(rem) > 0; step++ {
		i := 0
		for i < len(rem) && ((rem[i] >= 'A' && rem[i] <= 'Z') || (rem[i] >= 'a' && rem[i] <= 'z')) {
			i++
		}
		if i == 0 || i >= len(rem) {
			break
		}
		word := strings.ToLower(rem[:i])
		// Handle Rust `pub(crate)` / `pub(super)` visibility scope.
		if word == "pub" && rem[i] == '(' {
			closeIdx := strings.IndexByte(rem[i+1:], ')')
			if closeIdx < 0 || closeIdx > 64 {
				break
			}
			after := i + 1 + closeIdx + 1
			if after >= len(rem) || (rem[after] != ' ' && rem[after] != '\t') {
				break
			}
			rem = strings.TrimLeft(rem[after:], " \t")
			continue
		}
		if rem[i] != ' ' && rem[i] != '\t' {
			break
		}
		next := strings.TrimLeft(rem[i:], " \t")
		switch word {
		case "default":
			if hasLeadingKeywordCI(next, "function") || hasLeadingKeywordCI(next, "async") ||
				hasLeadingKeywordCI(next, "class") || hasLeadingKeywordCI(next, "abstract") {
				rem = next
				continue
			}
			return rem
		case "data":
			// Strip Kotlin/C# `data` ONLY before class/object/struct (preserve Terraform `data "type" "name" {`).
			if hasLeadingKeywordCI(next, "class") || hasLeadingKeywordCI(next, "object") || hasLeadingKeywordCI(next, "struct") {
				rem = next
				continue
			}
			return rem
		case "case":
			// Strip Scala `case` ONLY before class/object.
			if hasLeadingKeywordCI(next, "class") || hasLeadingKeywordCI(next, "object") {
				rem = next
				continue
			}
			return rem
		case "value":
			// Strip Kotlin `value` ONLY before class.
			if hasLeadingKeywordCI(next, "class") {
				rem = next
				continue
			}
			return rem
		}
		if !declModifierWords[word] {
			break
		}
		rem = next
	}
	return rem
}

func extractSymbolFromCodeLine(line string) string {
	snippet, _ := truncateRunes(line, maxSymbolLineLen)
	normalized := stripLeadingDeclModifiers(snippet)
	if normalized == "" {
		return ""
	}
	for _, pat := range symbolDeclPatterns {
		m := pat.FindStringSubmatch(normalized)
		if len(m) >= 2 && m[1] != "" {
			return m[1]
		}
	}
	if m := typedMethodDeclRE.FindStringSubmatch(normalized); len(m) >= 3 && m[2] != "" {
		if !nonReturnTypeKeywords[strings.ToLower(m[1])] {
			return m[2]
		}
	}
	return ""
}

// ExtractChangedSymbols extracts up to maxSymbols nontrivial declared symbols
// from unified diff hunks across all 27 supported languages.
func ExtractChangedSymbols(diffText string, maxSymbols int) []string {
	return extractChangedSymbols(diffText, maxSymbols)
}

func extractChangedSymbols(diffText string, maxSymbols int) []string {
	if diffText == "" || maxSymbols <= 0 {
		return nil
	}
	symbols := make([]string, 0)
	seen := make(map[string]bool)

	record := func(candidate string) bool {
		if candidate == "" || seen[candidate] || !isNontrivialSymbol(candidate) {
			return false
		}
		seen[candidate] = true
		symbols = append(symbols, candidate)
		return len(symbols) >= maxSymbols
	}

	inHunk := false
	rest := diffText
	for len(rest) > 0 {
		var rawLine string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rawLine = rest[:nl]
			rest = rest[nl+1:]
		} else {
			rawLine = rest
			rest = ""
		}
		rawLine = strings.TrimSuffix(rawLine, "\r")
		if strings.HasPrefix(rawLine, "diff --git ") {
			inHunk = false
			continue
		}
		if strings.HasPrefix(rawLine, "@@ ") {
			inHunk = true
			snippet, _ := truncateRunes(rawLine, maxSymbolLineLen)
			if hm := hunkHeaderRE.FindStringSubmatch(snippet); len(hm) >= 2 {
				ctxLine := strings.TrimSpace(hm[1])
				if ctxLine != "" && record(extractSymbolFromCodeLine(ctxLine)) {
					return symbols
				}
			}
			continue
		}
		if !inHunk {
			continue
		}
		if strings.HasPrefix(rawLine, "+") || strings.HasPrefix(rawLine, "-") {
			if record(extractSymbolFromCodeLine(rawLine[1:])) {
				return symbols
			}
		}
	}
	return symbols
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf []byte
	exceeded := false
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf) < maxBytes {
				take := maxBytes - len(buf)
				if len(frag) > take {
					buf = append(buf, frag[:take]...)
					exceeded = true
				} else {
					buf = append(buf, frag...)
				}
			} else {
				exceeded = true
			}
		}
		if err != nil {
			if len(buf) == 0 && len(frag) == 0 {
				return nil, false, err
			}
			return buf, exceeded, nil
		}
		if !isPrefix {
			return buf, exceeded, nil
		}
	}
}

func cleanGitEnv() []string {
	raw := os.Environ()
	env := make([]string, 0, len(raw)+1)
	for _, entry := range raw {
		if key, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "GIT_TERMINAL_PROMPT") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0")
}

func decodeUTF8Replace(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func collectInteractionRefs(
	ctx context.Context,
	gitToplevel string,
	headSHA string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	caseInsensitive bool,
	diffText string,
	grepPatterns []string,
	autoRefs bool,
) ([]InteractionRef, error) {
	return collectInteractionRefsWithFilter(
		ctx,
		gitToplevel,
		headSHA,
		scope,
		repoSubpath,
		exemptPatterns,
		nil,
		caseInsensitive,
		diffText,
		grepPatterns,
		autoRefs,
	)
}

type grepLineFilter struct {
	headPrefix      string
	repoSubpath     string
	caseInsensitive bool
	blockedMatcher  *gitutil.BlockedGlobMatcher
	exemptPatterns  []string
	skipExempt      bool
	lastGitPath     string
	lastRel         string
	lastAllowed     bool
	lastHasCache    bool
}

func (f *grepLineFilter) parseLine(rawLineBytes []byte) (rel, lineNum, text string, ok bool) {
	cleaned := decodeUTF8Replace(bytes.TrimRight(rawLineBytes, "\r\n"))
	if f.headPrefix != "" {
		if !strings.HasPrefix(cleaned, f.headPrefix) {
			return "", "", "", false
		}
		cleaned = cleaned[len(f.headPrefix):]
	}

	gitPath, rest, ok := strings.Cut(cleaned, "\x00")
	if !ok || gitPath == "" {
		return "", "", "", false
	}
	lineNum, text, ok = strings.Cut(rest, "\x00")
	if !ok || lineNum == "" {
		return "", "", "", false
	}

	if !f.lastHasCache || gitPath != f.lastGitPath {
		rel, inside := prescreens.ToRepoRel(gitPath, f.repoSubpath, f.caseInsensitive)
		relArg := ""
		if inside {
			relArg = rel
		}
		allowed := inside &&
			!isPathBlocked(relArg, gitPath, f.blockedMatcher) &&
			!(f.skipExempt && prescreens.IsPathExempt(rel, f.exemptPatterns))
		f.lastGitPath = gitPath
		f.lastRel = rel
		f.lastAllowed = allowed
		f.lastHasCache = true
	}
	if !f.lastAllowed {
		return "", "", "", false
	}
	return f.lastRel, lineNum, text, true
}

func parseGrepOutputStream(
	r io.Reader,
	headPrefix string,
	repoSubpath string,
	caseInsensitive bool,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	exemptPatterns []string,
	querySource string,
	maxLines int,
	remainingBytes int,
) ([]string, int, bool, bool) {
	matchedLines := make([]string, 0)
	truncated := false
	stoppedEarly := false
	filter := grepLineFilter{
		headPrefix:      headPrefix,
		repoSubpath:     repoSubpath,
		caseInsensitive: caseInsensitive,
		blockedMatcher:  blockedMatcher,
		exemptPatterns:  exemptPatterns,
		skipExempt:      querySource == "auto-symbol",
	}

	reader := bufio.NewReaderSize(r, maxGrepRawLineBytes)
	for {
		rawLineBytes, lineExceeded, rerr := readBoundedLine(reader, maxGrepRawLineBytes)
		if rerr != nil {
			break
		}

		rel, lineNum, text, ok := filter.parseLine(rawLineBytes)
		if !ok {
			continue
		}
		displayLine := rel + ":" + lineNum + ":" + text

		displayLine = prescreens.RedactSecretsInText(displayLine)
		truncStr, wasOver := truncateRunes(displayLine, maxGrepLineChars)
		if lineExceeded || wasOver {
			displayLine = truncStr + "..."
		}

		if len(matchedLines) >= maxLines {
			truncated = true
			stoppedEarly = true
			break
		}

		lineBytes := len(displayLine) + 1
		if lineBytes > remainingBytes {
			remainingBytes = 0
			truncated = true
			stoppedEarly = true
			break
		}

		matchedLines = append(matchedLines, displayLine)
		remainingBytes -= lineBytes
	}

	return matchedLines, remainingBytes, truncated, stoppedEarly
}

type interactionQuerySpec struct {
	pattern string
	source  string
}

type boundedStreamReader struct {
	r        io.Reader
	read     int64
	limit    int64
	exceeded bool
}

func (b *boundedStreamReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.read += int64(n)
		if b.read > b.limit {
			b.exceeded = true
			return 0, gitutil.ErrOutputTooLarge
		}
	}
	return n, err
}

func collectBatchedAutoSymbolRefs(
	ctx context.Context,
	gitExe string,
	gitEnv []string,
	gitToplevel string,
	treeRef string,
	scope string,
	headPrefix string,
	repoSubpath string,
	caseInsensitive bool,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	exemptPatterns []string,
	autoQueries []interactionQuerySpec,
	remainingBytes int,
) ([]InteractionRef, error) {
	qCtx, cancel := context.WithTimeout(ctx, grepQueryTimeout)
	defer cancel()

	grepArgs := make([]string, 0, 16+2*len(autoQueries))
	grepArgs = append(grepArgs,
		"-C", gitToplevel,
		"-c", "core.fsmonitor=false",
		"-c", "core.quotepath=false",
		"grep",
		"--no-textconv",
		"-n",
		"-I",
		"-F",
		"-z",
		"--no-color",
	)
	for _, q := range autoQueries {
		grepArgs = append(grepArgs, "-e", q.pattern)
	}
	if treeRef != "" {
		grepArgs = append(grepArgs, treeRef)
	}
	grepArgs = append(grepArgs, "--", scope)

	cmd := exec.CommandContext(qCtx, gitExe, grepArgs...)
	cmd.Env = gitEnv
	cmd.WaitDelay = gitutil.DefaultWaitDelay
	cmd.Stderr = io.Discard
	fsutil.ConfigureProcessGroup(cmd)

	stdout, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		return nil, pipeErr
	}
	if startErr := cmd.Start(); startErr != nil {
		return nil, startErr
	}
	pt, _ := fsutil.AttachProcessTree(cmd)
	stopKill := context.AfterFunc(qCtx, pt.Kill)

	br := &boundedStreamReader{r: stdout, limit: maxBatchedGrepBytes}
	reader := bufio.NewReaderSize(br, maxGrepRawLineBytes)

	matchesBySym := make([][]string, len(autoQueries))
	matchedIdxs := make([]int, 0, len(autoQueries))
	saturatedCount := 0
	stoppedEarly := false
	overflowFallback := false
	filter := grepLineFilter{
		headPrefix:      headPrefix,
		repoSubpath:     repoSubpath,
		caseInsensitive: caseInsensitive,
		blockedMatcher:  blockedMatcher,
		exemptPatterns:  exemptPatterns,
		skipExempt:      true,
	}

	for {
		rawLineBytes, lineExceeded, rerr := readBoundedLine(reader, maxGrepRawLineBytes)
		if br.exceeded {
			overflowFallback = true
			break
		}
		if rerr != nil {
			break
		}

		rel, lineNum, text, ok := filter.parseLine(rawLineBytes)
		if !ok {
			continue
		}

		matchedIdxs = matchedIdxs[:0]
		for i, q := range autoQueries {
			if len(matchesBySym[i]) >= maxGrepLinesPerQuery+1 {
				continue
			}
			if strings.Contains(text, q.pattern) {
				matchedIdxs = append(matchedIdxs, i)
			}
		}
		// If the raw line exceeded maxGrepRawLineBytes, any unsaturated symbol
		// that did not match within the prefix may match past byte 4096.
		if lineExceeded && len(matchedIdxs) < len(autoQueries)-saturatedCount {
			overflowFallback = true
			break
		}
		if len(matchedIdxs) == 0 {
			continue
		}

		displayLine := rel + ":" + lineNum + ":" + text
		displayLine = prescreens.RedactSecretsInText(displayLine)
		truncStr, wasOver := truncateRunes(displayLine, maxGrepLineChars)
		if lineExceeded || wasOver {
			displayLine = truncStr + "..."
		}
		for _, idx := range matchedIdxs {
			matchesBySym[idx] = append(matchesBySym[idx], displayLine)
			if len(matchesBySym[idx]) == maxGrepLinesPerQuery+1 {
				saturatedCount++
			}
		}
		if saturatedCount == len(autoQueries) {
			stoppedEarly = true
			break
		}
	}

	if overflowFallback || stoppedEarly {
		cancel()
	}
	_ = stdout.Close()
	waitErr := cmd.Wait()
	stopKill()
	pt.Close()
	timedOut := !overflowFallback && !stoppedEarly && errors.Is(qCtx.Err(), context.DeadlineExceeded)

	if !stoppedEarly && br.exceeded {
		return nil, gitutil.ErrOutputTooLarge
	}
	if overflowFallback {
		return nil, errors.New("batched auto-symbol grep line overflow")
	}
	if timedOut {
		return nil, context.DeadlineExceeded
	}
	if !stoppedEarly && waitErr != nil {
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		if exitCode != 0 && exitCode != 1 {
			return nil, waitErr
		}
	}

	emitted := make([]InteractionRef, 0, len(autoQueries))
	for i, q := range autoQueries {
		if remainingBytes <= 0 {
			break
		}
		cand := matchesBySym[i]
		if len(cand) == 0 {
			continue
		}
		symTrunc := len(cand) > maxGrepLinesPerQuery
		if symTrunc {
			cand = cand[:maxGrepLinesPerQuery]
		}
		outLines := make([]string, 0, len(cand))
		for _, line := range cand {
			lineBytes := len(line) + 1
			if lineBytes > remainingBytes {
				remainingBytes = 0
				symTrunc = true
				break
			}
			outLines = append(outLines, line)
			remainingBytes -= lineBytes
		}
		if len(outLines) > 0 {
			emitted = append(emitted, InteractionRef{
				Query:     prescreens.RedactSecretsInText(q.pattern),
				Source:    q.source,
				Matches:   outLines,
				Truncated: symTrunc,
				TimedOut:  false,
			})
		}
	}
	return emitted, nil
}

func collectInteractionRefsWithFilter(
	ctx context.Context,
	gitToplevel string,
	treeRef string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	blockedMatcher *gitutil.BlockedGlobMatcher,
	caseInsensitive bool,
	diffText string,
	grepPatterns []string,
	autoRefs bool,
) ([]InteractionRef, error) {
	var explicitQueries []interactionQuerySpec
	var autoQueries []interactionQuerySpec
	seenQueries := make(map[string]bool)

	for _, rawPat := range grepPatterns {
		if strings.TrimSpace(rawPat) == "" {
			return nil, &SweepPrepError{Msg: "--grep pattern must be a non-empty string"}
		}
		if strings.ContainsRune(rawPat, 0) {
			return nil, &SweepPrepError{Msg: "--grep pattern must not contain NUL bytes"}
		}
		if strings.ContainsAny(rawPat, "\n\r") {
			return nil, &SweepPrepError{Msg: "--grep pattern must not contain newline characters"}
		}
		if !seenQueries[rawPat] {
			seenQueries[rawPat] = true
			explicitQueries = append(explicitQueries, interactionQuerySpec{pattern: rawPat, source: "grep"})
		}
	}

	if autoRefs && diffText != "" {
		for _, sym := range extractChangedSymbols(diffText, maxAutoSymbols) {
			if !seenQueries[sym] {
				seenQueries[sym] = true
				autoQueries = append(autoQueries, interactionQuerySpec{pattern: sym, source: "auto-symbol"})
			}
		}
	}

	if len(explicitQueries) == 0 && len(autoQueries) == 0 {
		return []InteractionRef{}, nil
	}

	refs := make([]InteractionRef, 0)
	remainingBytes := maxInteractionRefBytes
	headPrefix := ""
	if treeRef != "" {
		headPrefix = treeRef + ":"
	}
	perFileCap := fmt.Sprintf("%d", maxGrepLinesPerQuery+1)
	gitEnv := cleanGitEnv()

	gitExe, lookErr := gitutil.ResolveGitExecutable()
	if lookErr != nil {
		return nil, &SweepPrepError{Msg: "unable to locate git executable on PATH", Err: lookErr}
	}

	runPerQuery := func(qs []interactionQuerySpec) {
		for _, q := range qs {
			safeQuery := prescreens.RedactSecretsInText(q.pattern)
			if remainingBytes <= 0 {
				if q.source == "auto-symbol" {
					break
				}
				refs = append(refs, InteractionRef{
					Query:     safeQuery,
					Source:    q.source,
					Matches:   []string{},
					Truncated: true,
					TimedOut:  false,
				})
				continue
			}

			qCtx, cancel := context.WithTimeout(ctx, grepQueryTimeout)
			grepArgs := []string{
				"-C", gitToplevel,
				"-c", "core.fsmonitor=false",
				"-c", "core.quotepath=false",
				"grep",
				"--no-textconv",
				"-n",
				"-I",
				"-F",
				"-z",
				"--no-color",
				"-m", perFileCap,
				"-e", q.pattern,
			}
			if treeRef != "" {
				grepArgs = append(grepArgs, treeRef)
			}
			grepArgs = append(grepArgs, "--", scope)
			cmd := exec.CommandContext(qCtx, gitExe, grepArgs...)
			cmd.Env = gitEnv
			cmd.WaitDelay = gitutil.DefaultWaitDelay
			cmd.Stderr = io.Discard
			fsutil.ConfigureProcessGroup(cmd)

			stdout, pipeErr := cmd.StdoutPipe()
			if pipeErr != nil {
				cancel()
				if q.source == "grep" {
					refs = append(refs, InteractionRef{Query: safeQuery, Source: q.source, Matches: []string{}})
				}
				continue
			}
			if startErr := cmd.Start(); startErr != nil {
				cancel()
				if q.source == "grep" {
					refs = append(refs, InteractionRef{Query: safeQuery, Source: q.source, Matches: []string{}})
				}
				continue
			}
			pt, _ := fsutil.AttachProcessTree(cmd)
			stopKill := context.AfterFunc(qCtx, pt.Kill)

			matchedLines, nextRemaining, truncated, stoppedEarly := parseGrepOutputStream(
				stdout,
				headPrefix,
				repoSubpath,
				caseInsensitive,
				blockedMatcher,
				exemptPatterns,
				q.source,
				maxGrepLinesPerQuery,
				remainingBytes,
			)
			remainingBytes = nextRemaining

			if stoppedEarly {
				cancel()
			}
			_ = stdout.Close()
			waitErr := cmd.Wait()
			stopKill()
			pt.Close()
			timedOut := !stoppedEarly && errors.Is(qCtx.Err(), context.DeadlineExceeded)
			cancel()

			if timedOut {
				truncated = true
			} else if !stoppedEarly && waitErr != nil {
				exitCode := -1
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					exitCode = exitErr.ExitCode()
				}
				if exitCode != 0 && exitCode != 1 {
					if q.source == "grep" {
						refs = append(refs, InteractionRef{
							Query:     safeQuery,
							Source:    q.source,
							Matches:   []string{},
							Truncated: false,
							TimedOut:  false,
						})
					}
					continue
				}
			}

			if q.source == "grep" || len(matchedLines) > 0 || timedOut {
				refs = append(refs, InteractionRef{
					Query:     safeQuery,
					Source:    q.source,
					Matches:   matchedLines,
					Truncated: truncated,
					TimedOut:  timedOut,
				})
			}
		}
	}

	runPerQuery(explicitQueries)

	if len(autoQueries) >= 2 && remainingBytes > 0 {
		batchedRefs, batchErr := collectBatchedAutoSymbolRefs(
			ctx, gitExe, gitEnv, gitToplevel, treeRef, scope, headPrefix,
			repoSubpath, caseInsensitive, blockedMatcher, exemptPatterns,
			autoQueries, remainingBytes,
		)
		if batchErr == nil {
			refs = append(refs, batchedRefs...)
			return refs, nil
		}
	}

	if len(autoQueries) > 0 && remainingBytes > 0 {
		runPerQuery(autoQueries)
	}

	return refs, nil
}

func sanitizeAndTruncateTailUTF8(data []byte, maxBytes int, alreadyTruncated bool, headDropped bool) (string, bool) {
	if maxBytes < 0 {
		maxBytes = 0
	}
	wasTruncated := alreadyTruncated || len(data) > maxBytes
	if headDropped && len(data) > 0 {
		skip := 0
		for skip < 3 && skip < len(data) && (data[skip]&0xC0) == 0x80 {
			skip++
		}
		if skip > 0 {
			data = data[skip:]
		}
	}
	redacted := prescreens.SanitizeSubprocessErrorText(decodeUTF8Replace(data))
	if len(redacted) > maxBytes {
		tail := redacted[len(redacted)-maxBytes:]
		skip := 0
		for skip < 3 && skip < len(tail) && !utf8.RuneStart(tail[skip]) {
			skip++
		}
		if skip > 0 {
			tail = tail[skip:]
		}
		redacted = strings.Clone(tail)
		wasTruncated = true
	}
	return redacted, wasTruncated
}

// splitTestCmd splits a `--test-cmd` string into argv without invoking a shell,
// preserving Windows backslash paths when posix is false.
func splitTestCmd(cmd string, posix bool) ([]string, error) {
	argv, err := fsutil.SplitCommandLine(cmd, posix)
	if err != nil {
		return nil, &SweepPrepError{Msg: err.Error(), Err: err}
	}
	return argv, nil
}

type tailBuffer struct {
	mu              sync.Mutex
	buf             []byte
	head            int
	length          int
	seenBytes       int
	streamTruncated bool
	headDropped     bool
	maxKeep         int
}

func (tb *tailBuffer) writeChunk(p []byte) {
	if len(p) == 0 {
		return
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()

	if !tb.streamTruncated {
		if len(p) > maxTestOutputBytes-tb.seenBytes {
			tb.streamTruncated = true
			tb.seenBytes = maxTestOutputBytes + 1
		} else {
			tb.seenBytes += len(p)
		}
	}

	capBytes := tb.maxKeep
	if capBytes <= 0 {
		tb.headDropped = true
		return
	}
	if len(tb.buf) != capBytes {
		tb.buf = make([]byte, capBytes)
		tb.head = 0
		tb.length = 0
	}
	if len(p) >= capBytes {
		if tb.length > 0 || len(p) > capBytes {
			tb.headDropped = true
		}
		copy(tb.buf, p[len(p)-capBytes:])
		tb.head = 0
		tb.length = capBytes
		return
	}
	if overflow := tb.length + len(p) - capBytes; overflow > 0 {
		tb.head = (tb.head + overflow) % capBytes
		tb.length -= overflow
		tb.headDropped = true
	}
	tail := (tb.head + tb.length) % capBytes
	first := capBytes - tail
	if first > len(p) {
		first = len(p)
	}
	copy(tb.buf[tail:tail+first], p[:first])
	if rem := len(p) - first; rem > 0 {
		copy(tb.buf[:rem], p[first:])
	}
	tb.length += len(p)
}

func (tb *tailBuffer) snapshot() ([]byte, bool, bool) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	out := make([]byte, tb.length)
	if tb.length > 0 {
		first := len(tb.buf) - tb.head
		if first > tb.length {
			first = tb.length
		}
		copy(out[:first], tb.buf[tb.head:tb.head+first])
		if rem := tb.length - first; rem > 0 {
			copy(out[first:], tb.buf[:rem])
		}
	}
	return out, tb.streamTruncated, tb.headDropped
}

func runOptInTests(
	ctx context.Context,
	root string,
	cfg *config.Config,
	testCmd *string,
	testTimeoutSec int,
) (*TestRunResult, checks.CheckResult, error) {
	var argv []string
	if testCmd != nil {
		var err error
		argv, err = splitTestCmd(*testCmd, runtime.GOOS != "windows")
		if err != nil {
			return nil, checks.CheckResult{}, err
		}
	} else {
		argv = make([]string, len(cfg.Tests.Command))
		copy(argv, cfg.Tests.Command)
		if len(argv) == 0 {
			return nil, checks.CheckResult{}, &SweepPrepError{
				Msg: "no test command configured; pass --test-cmd <cmd> or set " +
					"[maldrek.tests].command in .maldrek.toml",
			}
		}
	}

	runCtx, cancelRun := context.WithTimeout(ctx, time.Duration(testTimeoutSec)*time.Second)
	defer cancelRun()

	t0 := time.Now()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = root
	cmd.WaitDelay = 2 * time.Second
	fsutil.ConfigureProcessGroup(cmd)

	pr, pw, pipeErr := os.Pipe()
	if pipeErr != nil {
		return nil, checks.CheckResult{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to execute test command %s: %s", checkbar.PythonReprString(prescreens.SanitizeSubprocessErrorText(argv[0])), prescreens.SanitizeSubprocessErrorText(pipeErr.Error())),
			Err: pipeErr,
		}
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, checks.CheckResult{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to execute test command %s: %s", checkbar.PythonReprString(prescreens.SanitizeSubprocessErrorText(argv[0])), prescreens.SanitizeSubprocessErrorText(err.Error())),
			Err: err,
		}
	}
	// Close write end in parent so EOF fires when child (and its descendants) exit.
	_ = pw.Close()

	tree, _ := fsutil.AttachProcessTree(cmd)
	defer tree.Close()
	stopKill := context.AfterFunc(runCtx, tree.Kill)
	defer stopKill()

	// Keep 4 KiB of lookback ahead of the 16 KiB tail boundary (20 KiB total)
	// so secrets straddling the 16 KiB boundary are fully visible to
	// SanitizeSubprocessErrorText before tail-truncation.
	tb := &tailBuffer{
		maxKeep: maxTestOutputBytes + 4096,
	}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer pr.Close()
		buf := make([]byte, 4096)
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				tb.writeChunk(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var (
		timedOut bool
		passed   bool
		exitCode *int
	)

	select {
	case waitErr := <-waitDone:
		if waitErr == nil {
			zero := 0
			exitCode = &zero
			passed = true
		} else if runCtx.Err() != nil {
			timedOut = true
			passed = false
		} else {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				code := ee.ExitCode()
				exitCode = &code
			} else {
				code := -1
				exitCode = &code
			}
			passed = false
		}
	case <-runCtx.Done():
		timedOut = true
		passed = false
		tree.Kill()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
	}
	stopKill()
	tree.Close()

	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
		_ = pr.Close()
	}

	combined, wasStreamTrunc, headDropped := tb.snapshot()
	durationSec := math.Round(time.Since(t0).Seconds()*1000) / 1000
	excerpt, truncated := sanitizeAndTruncateTailUTF8(combined, maxTestOutputBytes, wasStreamTrunc, headDropped)

	sanitizedCmd := make([]string, len(argv))
	for i, arg := range argv {
		sanitizedCmd[i] = prescreens.SanitizeSubprocessErrorText(arg)
	}
	res := &TestRunResult{
		Command:       sanitizedCmd,
		ExitCode:      exitCode,
		Passed:        passed,
		TimedOut:      timedOut,
		DurationSec:   durationSec,
		OutputExcerpt: excerpt,
		Truncated:     truncated,
	}

	cmdLabel := prescreens.SanitizeSubprocessErrorText(strings.Join(sanitizedCmd, " "))
	var detail string
	switch {
	case timedOut:
		detail = fmt.Sprintf("timed out after %ds (%s)", testTimeoutSec, cmdLabel)
	case passed:
		detail = fmt.Sprintf("passed in %.2fs (%s)", durationSec, cmdLabel)
	default:
		codeLabel := "None"
		if exitCode != nil {
			codeLabel = fmt.Sprintf("%d", *exitCode)
		}
		detail = fmt.Sprintf("failed with exit code %s in %.2fs (%s)", codeLabel, durationSec, cmdLabel)
	}
	status := checks.StatusFail
	if passed {
		status = checks.StatusPass
	}
	return res, checks.CheckResult{Name: "test_suite", Status: status, Detail: detail}, nil
}

// writeBundleSafely atomically writes bundleMarkdown to outPath while rejecting
// symlinks/junctions inside repoRoot, symlink leaf targets, dangling/cyclic
// symlinks, non-regular targets, and repository containment escapes.
func writeBundleSafely(outPath, repoRoot, bundleMarkdown string) (string, error) {
	if strings.TrimSpace(outPath) == "" {
		return "", &SweepPrepError{Msg: "output path must be non-empty"}
	}
	if strings.ContainsRune(outPath, 0) {
		return "", &SweepPrepError{Msg: "output path must not contain NUL bytes"}
	}

	expandedOut, err := config.ExpandUser(outPath)
	if err != nil {
		return "", &SweepPrepError{Msg: fmt.Sprintf("unable to resolve output path %s: %s", prescreens.RedactSecretsInText(outPath), prescreens.RedactSecretsInText(err.Error())), Err: err}
	}
	if strings.HasSuffix(outPath, "/") || (runtime.GOOS == "windows" && strings.HasSuffix(outPath, `\`)) {
		return "", &SweepPrepError{Msg: fmt.Sprintf("output path must not end with a path separator: %s", prescreens.RedactSecretsInText(outPath))}
	}

	written, err := fsutil.WriteFileSafelyForRepo(expandedOut, repoRoot, []byte(bundleMarkdown))
	if err != nil {
		return "", &SweepPrepError{Msg: prescreens.RedactSecretsInText(err.Error()), Err: err}
	}
	return written, nil
}

type sweepGitState struct {
	headSHA            string
	baseSHA            string
	resolvedPrevSHA    *string
	branch             string
	mergeBase          *string
	dirtyFiles         []string
	dirty              bool
	hasWorktreeChanges bool
}

type sweepRangeDiff struct {
	reviewable     []ChangedFile
	exempt         []ChangedFile
	committedPaths []string
	diffStat       string
	diffText       string
	diffBytes      int
}

type sweepCollectedDiffs struct {
	reviewableFiles            []ChangedFile
	exemptFiles                []ChangedFile
	committedPaths             []string
	diffStat                   string
	diffText                   string
	diffBytes                  int
	zeroChangeExit             bool
	incrementalReviewableFiles []ChangedFile
	incrementalDiffStat        string
	incrementalDiffText        string
	incrementalDiffBytes       int
}

type sweepAuditResult struct {
	reviewablePaths          []string
	securityAuditEnabled     bool
	performanceAuditEnabled  bool
	securityTriggers         []skills.SecurityTrigger
	securityAuditRequired    bool
	performanceTriggers      []skills.PerformanceTrigger
	performanceAuditRequired bool
	performanceDomains       []string
	verifierAuditEnabled     bool
	verifierAuditRequired    bool
	verifierTriggers         []skills.VerifierTrigger
	releaseAuditEnabled      bool
	releaseAuditRequired     bool
	releaseTriggers          []skills.ReleaseTrigger
	docsClarityAuditEnabled  bool
	docsClarityAuditRequired bool
	docsClarityTriggers      []skills.DocsClarityTrigger
	prescreenFindings        []prescreens.PrescreenFinding
	checkList                []checks.CheckResult
	nonConvWarnings          []findings.NonConvergenceWarning
	ok                       bool
	fusedSimplifyReport      *simplify.SimplifyReport
	fusedSimplifyRan         bool
}

type sweepSimplifyResult struct {
	enabled      bool
	required     bool
	triggers     []string
	triggerFiles []string
	scope        string
	report       *simplify.SimplifyReport
}

func collectReviewablePaths(reviewableFiles []ChangedFile, exemptPatterns []string) []string {
	reviewablePaths := make([]string, 0, len(reviewableFiles))
	seenReviewable := make(map[string]bool)
	for _, cf := range reviewableFiles {
		if cf.Path != "" && !seenReviewable[cf.Path] {
			seenReviewable[cf.Path] = true
			reviewablePaths = append(reviewablePaths, cf.Path)
		}
		if cf.OldPath != nil && *cf.OldPath != "" &&
			!prescreens.IsPathExempt(*cf.OldPath, exemptPatterns) &&
			!seenReviewable[*cf.OldPath] {
			seenReviewable[*cf.OldPath] = true
			reviewablePaths = append(reviewablePaths, *cf.OldPath)
		}
	}
	return reviewablePaths
}

func resolvePerformanceTriggersAndDomains(
	performanceAuditEnabled bool,
	hasReviewableFiles bool,
	surfacePerfTriggers []skills.PerformanceTrigger,
	perfPrescreenFindings []prescreens.PrescreenFinding,
) ([]skills.PerformanceTrigger, bool, []string) {
	performanceTriggers := []skills.PerformanceTrigger{}
	if performanceAuditEnabled {
		var prescreenPerfTriggers []skills.PerformanceTrigger
		if hasReviewableFiles && len(perfPrescreenFindings) > 0 {
			perfByPath := make(map[string][]string)
			for _, pf := range perfPrescreenFindings {
				loc := pf.Path
				if pf.Line != nil {
					loc = fmt.Sprintf("%s:%d", pf.Path, *pf.Line)
				}
				reason := fmt.Sprintf("perf_prescreen [%s] at %s: %s", pf.RuleID, loc, pf.Summary)
				bucket := perfByPath[pf.Path]
				if !containsString(bucket, reason) {
					perfByPath[pf.Path] = append(bucket, reason)
				}
			}
			paths := make([]string, 0, len(perfByPath))
			for p := range perfByPath {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			for _, p := range paths {
				prescreenPerfTriggers = append(prescreenPerfTriggers, skills.PerformanceTrigger{
					Category: "perf_prescreen",
					Path:     p,
					Reasons:  perfByPath[p],
				})
			}
		}
		if hasReviewableFiles || len(surfacePerfTriggers) > 0 {
			performanceTriggers = mergePerformanceTriggers(surfacePerfTriggers, prescreenPerfTriggers)
		}
	}
	performanceAuditRequired := len(performanceTriggers) > 0

	performanceDomains := []string{}
	if performanceAuditRequired {
		for _, fd := range perfspecs.ResolvePerfFocusDomains(toPerfTriggerInputs(performanceTriggers)) {
			performanceDomains = append(performanceDomains, fd[0])
		}
	}
	return performanceTriggers, performanceAuditRequired, performanceDomains
}

func resolveBranchOrHEAD(ctx context.Context, gitToplevel string) (string, error) {
	b, branchErr := gitutil.CurrentBranch(ctx, gitToplevel)
	if branchErr != nil {
		if ctx.Err() != nil || errors.Is(branchErr, exec.ErrNotFound) || errors.Is(branchErr, gitutil.ErrOutputTooLarge) {
			return "", &SweepPrepError{
				Msg: fmt.Sprintf("unable to determine current branch: %s", prescreens.RedactSecretsInText(branchErr.Error())),
				Err: branchErr,
			}
		}
		return "HEAD", nil
	}
	if trimmed := strings.TrimSpace(b); trimmed != "" {
		return trimmed, nil
	}
	return "HEAD", nil
}

func resolveSweepGitState(
	ctx context.Context,
	gitToplevel string,
	scope string,
	repoSubpath string,
	caseInsensitive bool,
	effectiveBase string,
	prevSHA *string,
) (sweepGitState, error) {
	var (
		headSHA         string
		baseSHA         string
		resolvedPrevSHA *string
		validatedPrev   string
		batchedOK       bool
	)
	if prevSHA != nil {
		var perr error
		validatedPrev, perr = validateBaseRef(*prevSHA, "prev sha")
		if perr != nil {
			return sweepGitState{}, perr
		}
		if oids, ok, batchErr := gitutil.BatchResolveRefs(ctx, gitToplevel, "HEAD", effectiveBase, validatedPrev); batchErr == nil && ok && len(oids) == 3 && oidHexRE.MatchString(oids[0]) && oidHexRE.MatchString(oids[1]) && oidHexRE.MatchString(oids[2]) {
			headSHA = oids[0]
			baseSHA = oids[1]
			prevOID := oids[2]
			resolvedPrevSHA = &prevOID
			batchedOK = true
		}
	} else {
		if oids, ok, batchErr := gitutil.BatchResolveRefs(ctx, gitToplevel, "HEAD", effectiveBase); batchErr == nil && ok && len(oids) == 2 && oidHexRE.MatchString(oids[0]) && oidHexRE.MatchString(oids[1]) {
			headSHA = oids[0]
			baseSHA = oids[1]
			batchedOK = true
		}
	}

	if !batchedOK {
		headRes, headErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		headSHA = strings.TrimSpace(headRes.Stdout)
		if headErr != nil || headSHA == "" {
			return sweepGitState{}, &SweepPrepError{Msg: "HEAD has no commits yet", Err: headErr}
		}
		if !oidHexRE.MatchString(headSHA) {
			return sweepGitState{}, &SweepPrepError{Msg: fmt.Sprintf("unexpected HEAD commit OID: %s", checkbar.PythonReprString(headSHA))}
		}

		baseRes, baseErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", effectiveBase+"^{commit}")
		baseSHA = strings.TrimSpace(baseRes.Stdout)
		if baseErr != nil || baseSHA == "" {
			return sweepGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("base ref %s could not be resolved; pass --base <ref>", checkbar.PythonReprString(effectiveBase)),
				Err: baseErr,
			}
		}
		if !oidHexRE.MatchString(baseSHA) {
			return sweepGitState{}, &SweepPrepError{
				Msg: fmt.Sprintf("unexpected base commit OID for %s: %s", checkbar.PythonReprString(effectiveBase), checkbar.PythonReprString(baseSHA)),
			}
		}

		if prevSHA != nil {
			prevRes, prevErr := gitutil.RunGit(ctx, gitToplevel, "rev-parse", "--verify", "--quiet", validatedPrev+"^{commit}")
			prevOID := strings.TrimSpace(prevRes.Stdout)
			if prevErr != nil || prevOID == "" {
				return sweepGitState{}, &SweepPrepError{
					Msg: fmt.Sprintf("prev ref %s could not be resolved to a commit", checkbar.PythonReprString(validatedPrev)),
					Err: prevErr,
				}
			}
			if !oidHexRE.MatchString(prevOID) {
				return sweepGitState{}, &SweepPrepError{
					Msg: fmt.Sprintf("unexpected prev commit OID for %s: %s", checkbar.PythonReprString(validatedPrev), checkbar.PythonReprString(prevOID)),
				}
			}
			resolvedPrevSHA = &prevOID
		}
	}

	branch, err := resolveBranchOrHEAD(ctx, gitToplevel)
	if err != nil {
		return sweepGitState{}, err
	}

	var mergeBase *string
	mbRes, mbErr := gitutil.RunGit(ctx, gitToplevel, "merge-base", baseSHA, headSHA)
	if mbErr != nil && (ctx.Err() != nil || mbRes.ExitCode < 0 || errors.Is(mbErr, exec.ErrNotFound) || errors.Is(mbErr, gitutil.ErrOutputTooLarge)) {
		return sweepGitState{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to compute merge-base for %s and %s: %s", prescreens.RedactSecretsInText(baseSHA), prescreens.RedactSecretsInText(headSHA), gitutil.FormatGitErrDetail(mbErr, mbRes.Stderr)),
			Err: mbErr,
		}
	}
	if mbErr == nil {
		mbText := strings.TrimSpace(mbRes.Stdout)
		if oidHexRE.MatchString(mbText) {
			mergeBase = &mbText
		}
	}

	statusOut, statusErr := gitutil.RunPorcelainStatusZ(ctx, gitToplevel, scope, "normal")
	if statusErr != nil {
		return sweepGitState{}, &SweepPrepError{Msg: statusErr.Error(), Err: statusErr}
	}
	dirtyFiles := gitutil.PorcelainDirtyFiles(gitutil.ParsePorcelainZ(statusOut), repoSubpath, caseInsensitive)

	return sweepGitState{
		headSHA:            headSHA,
		baseSHA:            baseSHA,
		resolvedPrevSHA:    resolvedPrevSHA,
		branch:             branch,
		mergeBase:          mergeBase,
		dirtyFiles:         dirtyFiles,
		dirty:              len(dirtyFiles) > 0,
		hasWorktreeChanges: len(dirtyFiles) > 0 || statusOut != "",
	}, nil
}

func runSweepPreChecksAndTests(
	ctx context.Context,
	root string,
	cfg *config.Config,
	gitState sweepGitState,
	effectiveBase string,
	resolvedHome string,
	opts SweepOptions,
	testTimeout int,
	resolvedGitIn *checkbar.ResolvedGitInput,
) ([]checks.CheckResult, []findings.NonConvergenceWarning, *TestRunResult, bool, error) {
	var (
		checkList       []checks.CheckResult
		nonConvWarnings []findings.NonConvergenceWarning
		err             error
	)
	if opts.SkipChecks {
		checkList = []checks.CheckResult{}
	} else {
		checkList, nonConvWarnings, err = runPreSweepChecksWithEnv(
			ctx,
			root,
			cfg,
			gitState.branch,
			effectiveBase,
			gitState.dirty,
			gitState.dirtyFiles,
			opts.AllowProtected,
			opts.AllowDirty,
			opts.AckNonConvergence,
			resolvedHome,
			opts.Env,
			resolveSweepDiffBase(gitState),
			opts.DiskUsageFn,
			false,
			nil,
			resolvedGitIn,
		)
		if err != nil {
			return nil, nil, nil, false, err
		}
	}

	var testResult *TestRunResult
	if opts.RunTests {
		var testCheck checks.CheckResult
		testResult, testCheck, err = runOptInTests(ctx, root, cfg, opts.TestCmd, testTimeout)
		if err != nil {
			return nil, nil, nil, false, err
		}
		checkList = append(checkList, testCheck)
	}

	return checkList, nonConvWarnings, testResult, !checks.HasFailures(checkList), nil
}

func collectRangeDiff(
	ctx context.Context,
	gitToplevel string,
	diffRange string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	caseInsensitive bool,
	listLabel string,
	statLabel string,
	diffLabel string,
) (sweepRangeDiff, error) {
	nsRes, nsErr := gitutil.RunGit(
		ctx,
		gitToplevel,
		"-c", "core.quotepath=false",
		"diff",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		"--name-status",
		"-z",
		diffRange,
		"--",
		scope,
	)
	if nsErr != nil {
		return sweepRangeDiff{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to list %s: %s", listLabel, prescreens.FormatGitErrDetail(nsErr, nsRes.Stderr)),
			Err: nsErr,
		}
	}

	reviewable, exempt, exemptGitPaths, committedPaths := parseDiffNameStatusZ(
		nsRes.Stdout,
		repoSubpath,
		exemptPatterns,
		caseInsensitive,
	)
	out := sweepRangeDiff{
		reviewable:     reviewable,
		exempt:         exempt,
		committedPaths: committedPaths,
	}
	if len(reviewable) == 0 {
		return out, nil
	}

	pathspecs := make([]string, 0, 2+len(exemptGitPaths))
	pathspecs = append(pathspecs, "--", scope)
	for _, p := range exemptGitPaths {
		pathspecs = append(pathspecs, ":(exclude,literal)"+p)
	}

	statArgs := append([]string{
		"-c", "core.quotepath=false",
		"diff",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		"--stat",
		diffRange,
	}, pathspecs...)
	statRes, statErr := gitutil.RunGit(ctx, gitToplevel, statArgs...)
	if statErr != nil {
		return sweepRangeDiff{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to generate %s: %s", statLabel, prescreens.FormatGitErrDetail(statErr, statRes.Stderr)),
			Err: statErr,
		}
	}
	out.diffStat = strings.TrimRight(statRes.Stdout, "\r\n")

	diffArgs := append([]string{
		"-c", "core.quotepath=false",
		"diff",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		"--src-prefix=a/",
		"--dst-prefix=b/",
		diffRange,
	}, pathspecs...)
	diffRes, diffErr := gitutil.RunGit(ctx, gitToplevel, diffArgs...)
	if diffErr != nil {
		return sweepRangeDiff{}, &SweepPrepError{
			Msg: fmt.Sprintf("unable to generate %s: %s", diffLabel, prescreens.FormatGitErrDetail(diffErr, diffRes.Stderr)),
			Err: diffErr,
		}
	}
	out.diffText = diffRes.Stdout
	out.diffBytes = len(out.diffText)
	return out, nil
}

func resolveSweepDiffBase(gitState sweepGitState) string {
	if gitState.mergeBase != nil && *gitState.mergeBase != "" {
		return *gitState.mergeBase
	}
	return gitState.baseSHA
}

func collectSweepDiffs(
	ctx context.Context,
	gitToplevel string,
	scope string,
	repoSubpath string,
	exemptPatterns []string,
	caseInsensitive bool,
	gitState sweepGitState,
) (sweepCollectedDiffs, error) {
	diffBase := resolveSweepDiffBase(gitState)
	mainDiff, err := collectRangeDiff(
		ctx,
		gitToplevel,
		diffBase+".."+gitState.headSHA,
		scope,
		repoSubpath,
		exemptPatterns,
		caseInsensitive,
		"changed files",
		"diff stat",
		"frozen diff",
	)
	if err != nil {
		return sweepCollectedDiffs{}, err
	}

	collected := sweepCollectedDiffs{
		reviewableFiles: mainDiff.reviewable,
		exemptFiles:     mainDiff.exempt,
		committedPaths:  mainDiff.committedPaths,
		diffStat:        mainDiff.diffStat,
		diffText:        mainDiff.diffText,
		diffBytes:       mainDiff.diffBytes,
		zeroChangeExit:  len(mainDiff.reviewable) == 0,
	}

	if gitState.resolvedPrevSHA != nil {
		incDiff, incErr := collectRangeDiff(
			ctx,
			gitToplevel,
			*gitState.resolvedPrevSHA+".."+gitState.headSHA,
			scope,
			repoSubpath,
			exemptPatterns,
			caseInsensitive,
			"incremental changed files",
			"incremental diff stat",
			"incremental diff",
		)
		if incErr != nil {
			return sweepCollectedDiffs{}, incErr
		}
		collected.incrementalReviewableFiles = incDiff.reviewable
		collected.incrementalDiffStat = incDiff.diffStat
		collected.incrementalDiffText = incDiff.diffText
		collected.incrementalDiffBytes = incDiff.diffBytes
	}

	return collected, nil
}

func runSweepPrescreensAndAudits(
	root string,
	cfg *config.Config,
	repoSubpath string,
	caseInsensitive bool,
	exemptPatterns []string,
	diffs sweepCollectedDiffs,
	checkList []checks.CheckResult,
	ok bool,
	opts SweepOptions,
	includePrescreens bool,
) (sweepAuditResult, error) {
	reviewablePaths := collectReviewablePaths(diffs.reviewableFiles, exemptPatterns)

	hasReviewable := len(diffs.reviewableFiles) > 0 && !diffs.zeroChangeExit
	auditPaths := reviewablePaths
	auditDiff := diffs.diffText
	if !hasReviewable {
		auditPaths = nil
		auditDiff = ""
	}
	auditEval := skills.EvaluateAuditSurfaces(
		auditPaths,
		auditDiff,
		skills.AuditSurfaceOptions{
			RepoSubpath:           repoSubpath,
			IncludeSecurity:       cfg.Bar.EffectiveSecurityAuditEnabled(),
			IncludePerformance:    cfg.Bar.EffectivePerformanceAuditEnabled(),
			IncludeVerifier:       cfg.Bar.EffectiveVerifierAuditEnabled(),
			IncludeRelease:        cfg.Bar.EffectiveReleaseAuditEnabled(),
			IncludeDocsClarity:    cfg.Bar.EffectiveDocsClarityAuditEnabled(),
			CaseInsensitivePaths:  caseInsensitive,
			SecurityAuditMode:     cfg.Bar.EffectiveSecurityAuditMode(),
			PerformanceAuditMode:  cfg.Bar.EffectivePerformanceAuditMode(),
			VerifierAuditMode:     cfg.Bar.EffectiveVerifierAuditMode(),
			ReleaseAuditMode:      cfg.Bar.EffectiveReleaseAuditMode(),
			DocsClarityMode:       cfg.Bar.EffectiveDocsClarityAuditMode(),
			SecurityAuditPaths:    cfg.Bar.SecurityAuditPaths,
			PerformanceAuditPaths: cfg.Bar.PerformanceAuditPaths,
			VerifierAuditPaths:    cfg.Bar.VerifierAuditPaths,
			ReleaseAuditPaths:     cfg.Bar.ReleaseAuditPaths,
			DocsClarityPaths:      cfg.Bar.DocsClarityAuditPaths,
			ForceSecurityAudit:    opts.ForceSecurityAudit && hasReviewable,
			ForcePerformanceAudit: opts.ForcePerformanceAudit && hasReviewable,
			ForceVerifierAudit:    opts.ForceVerifierAudit && hasReviewable,
			ForceReleaseAudit:     opts.ForceReleaseAudit && hasReviewable,
			ForceDocsClarity:      opts.ForceDocsClarityAudit && hasReviewable,
		},
	)
	securityAuditEnabled := auditEval.SecurityAuditEnabled
	performanceAuditEnabled := auditEval.PerformanceAuditEnabled
	securityTriggers := auditEval.SecurityTriggers
	surfacePerfTriggers := auditEval.PerformanceTriggers
	securityAuditRequired := auditEval.SecurityAuditRequired
	verifierAuditEnabled := auditEval.VerifierAuditEnabled
	verifierAuditRequired := auditEval.VerifierAuditRequired
	verifierTriggers := auditEval.VerifierTriggers
	releaseAuditEnabled := auditEval.ReleaseAuditEnabled
	releaseAuditRequired := auditEval.ReleaseAuditRequired
	releaseTriggers := auditEval.ReleaseTriggers
	docsClarityAuditEnabled := auditEval.DocsClarityAuditEnabled
	docsClarityAuditRequired := auditEval.DocsClarityAuditRequired
	docsClarityTriggers := auditEval.DocsClarityTriggers

	prescreenFindings := []prescreens.PrescreenFinding{}
	perfPrescreenFindings := []prescreens.PrescreenFinding{}
	runPrescreens := !opts.SkipChecks && includePrescreens && !diffs.zeroChangeExit
	wantDiffSimplify := opts.Simplify || (!diffs.zeroChangeExit && cfg.Simplify.AutoSweep && len(reviewablePaths) > 0)
	fuseDedupAndSimplify := runPrescreens && cfg.Simplify.DedupPrescreen && wantDiffSimplify

	var (
		fusedSimplifyReport *simplify.SimplifyReport
		fusedSimplifyRan    bool
	)
	if fuseDedupAndSimplify {
		var (
			fusedDedupFindings []prescreens.PrescreenFinding
			err                error
		)
		fusedSimplifyReport, fusedDedupFindings, err = runSimplifyAnalysisWithDiffPrescreen(
			root,
			simplify.ScopeDiff,
			reviewablePaths,
			cfg,
			caseInsensitive,
			&prescreens.DiffDedupFusionOptions{
				DiffText:               diffs.diffText,
				RepoSubpath:            repoSubpath,
				CaseInsensitiveSubpath: caseInsensitive,
			},
		)
		if err != nil {
			return sweepAuditResult{}, err
		}
		fusedSimplifyRan = true

		psReport := runSweepPrescreensWithDedup(root, diffs.diffText, diffs.reviewableFiles, repoSubpath, caseInsensitive, exemptPatterns, cfg, performanceAuditEnabled, false)
		dedupCheck := prescreens.AdvisoryDedupPrescreenCheck(fusedDedupFindings)
		replaced := false
		for i := range psReport.Checks {
			if psReport.Checks[i].Name == "dedup_prescreen" {
				psReport.Checks[i] = dedupCheck
				replaced = true
				break
			}
		}
		if !replaced {
			psReport.Checks = append(psReport.Checks, dedupCheck)
		}
		prescreenFindings = append(psReport.Findings, fusedDedupFindings...)
		perfPrescreenFindings = psReport.PerfFindings
		checkList = append(checkList, psReport.Checks...)
		ok = !checks.HasFailures(checkList)
	} else if runPrescreens {
		psReport := runSweepPrescreens(root, diffs.diffText, diffs.reviewableFiles, repoSubpath, caseInsensitive, exemptPatterns, cfg, performanceAuditEnabled)
		prescreenFindings = psReport.Findings
		perfPrescreenFindings = psReport.PerfFindings
		checkList = append(checkList, psReport.Checks...)
		ok = !checks.HasFailures(checkList)
	}

	performanceTriggers, performanceAuditRequired, performanceDomains := resolvePerformanceTriggersAndDomains(
		performanceAuditEnabled,
		len(diffs.reviewableFiles) > 0,
		surfacePerfTriggers,
		perfPrescreenFindings,
	)

	return sweepAuditResult{
		reviewablePaths:          reviewablePaths,
		securityAuditEnabled:     securityAuditEnabled,
		performanceAuditEnabled:  performanceAuditEnabled,
		securityTriggers:         securityTriggers,
		securityAuditRequired:    securityAuditRequired,
		performanceTriggers:      performanceTriggers,
		performanceAuditRequired: performanceAuditRequired,
		performanceDomains:       performanceDomains,
		verifierAuditEnabled:     verifierAuditEnabled,
		verifierAuditRequired:    verifierAuditRequired,
		verifierTriggers:         verifierTriggers,
		releaseAuditEnabled:      releaseAuditEnabled,
		releaseAuditRequired:     releaseAuditRequired,
		releaseTriggers:          releaseTriggers,
		docsClarityAuditEnabled:  docsClarityAuditEnabled,
		docsClarityAuditRequired: docsClarityAuditRequired,
		docsClarityTriggers:      docsClarityTriggers,
		prescreenFindings:        prescreenFindings,
		checkList:                checkList,
		ok:                       ok,
		fusedSimplifyReport:      fusedSimplifyReport,
		fusedSimplifyRan:         fusedSimplifyRan,
	}, nil
}

func runSweepSimplifyPhase(
	root string,
	cfg *config.Config,
	caseInsensitive bool,
	zeroChangeExit bool,
	audit sweepAuditResult,
	opts SweepOptions,
) (sweepSimplifyResult, error) {
	res := sweepSimplifyResult{
		enabled:  cfg.Simplify.AutoSweep || opts.Simplify,
		triggers: []string{},
	}
	if !opts.Simplify && (zeroChangeExit || !cfg.Simplify.AutoSweep || len(audit.reviewablePaths) == 0) {
		return res, nil
	}

	var (
		report *simplify.SimplifyReport
		err    error
	)
	if audit.fusedSimplifyRan {
		report = audit.fusedSimplifyReport
	} else {
		report, err = runSimplifyAnalysis(root, simplify.ScopeDiff, audit.reviewablePaths, cfg, caseInsensitive)
		if err != nil {
			return sweepSimplifyResult{}, err
		}
	}

	triggers, triggerFiles := collectSimplifyTriggers(report, audit.prescreenFindings)
	if opts.Simplify {
		if len(triggers) == 0 {
			triggers = []string{"explicit --simplify flag"}
		}
		res.required = true
		res.triggers = triggers
		res.triggerFiles = triggerFiles
		res.scope = simplify.ScopeDiff
		res.report = report
		return res, nil
	}

	res.triggers = triggers
	res.triggerFiles = triggerFiles
	if len(triggers) > 0 {
		res.required = true
		res.scope = simplify.ScopeDiff
		res.report = report
	}
	return res, nil
}

func receiptHasKeptSecurityFindings(rec *sweepreceipt.SweepReceipt) bool {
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

func inferSweepRound(prevSHA string, listRes *findings.FindingsListResult) int {
	round := 0
	if prevSHA != "" {
		round = 2
	}
	if listRes != nil {
		if prevSHA != "" && listRes.ClosedCount > 0 && round < 3 {
			round = 3
		}
		for _, w := range listRes.NonConvergenceWarnings {
			for _, r := range w.Rounds {
				if prevSHA != "" && r+1 > round {
					round = r + 1
				} else if r > round {
					round = r
				}
			}
		}
	}
	return round
}

func routeSweepSpecialistsPhase(
	ctx context.Context,
	root string,
	cfg *config.Config,
	skillsHome string,
	resolvedHome string,
	branch string,
	effectiveBase string,
	prevSHA *string,
	nonExemptTreeHash string,
	filterHarnesses []string,
	audit sweepAuditResult,
	simp sweepSimplifyResult,
	opts SweepOptions,
) (*skills.DiffSkillRouting, *skills.RepoContextPacket, error) {
	liveCtx, ctxErr := skills.InspectRepoContext(ctx, root, cfg, skills.TailorContextOptions{})
	if ctxErr != nil {
		return nil, nil, ctxErr
	}
	inventory, serr := skills.DiscoverSkills(ctx, skills.DiscoverOptions{
		RepoRoot:       root,
		Harnesses:      filterHarnesses,
		HomeDir:        skillsHome,
		IncludeManaged: false,
	})
	if serr != nil {
		return nil, nil, serr
	}

	secFiles := uniqueSecurityTriggerPaths(audit.securityTriggers)
	perfFiles := sortedUniquePerfTriggerPaths(audit.performanceTriggers)
	verFiles := uniqueVerifierTriggerPaths(audit.verifierTriggers)
	relFiles := uniqueReleaseTriggerPaths(audit.releaseTriggers)
	dcFiles := uniqueDocsClarityTriggerPaths(audit.docsClarityTriggers)
	var simpFiles []string
	if simp.required {
		simpFiles = prescreens.RedactStringSlice(simp.triggerFiles)
		if len(simpFiles) == 0 && opts.Simplify {
			simpFiles = prescreens.RedactStringSlice(audit.reviewablePaths)
		}
	}

	prevSHAStr := ""
	if prevSHA != nil {
		prevSHAStr = strings.TrimSpace(*prevSHA)
	}
	openFindingsCount := 0
	keptSecurityFindings := false
	var findingsRes *findings.FindingsListResult
	if (cfg.EffectiveFindingsHygieneMode() != "off" || cfg.EffectiveNonConvergenceMode() != "off") && findings.HasActiveLedger(cfg) {
		listOpts := findings.ListOptions{
			StatusFilter: "all",
			HomeDir:      resolvedHome,
		}
		if branch != "" && branch != "HEAD" {
			b := branch
			listOpts.Branch = &b
		}
		if listRes, lerr := findings.ListFindings(ctx, root, listOpts); lerr == nil && listRes != nil {
			findingsRes = listRes
			openFindingsCount = listRes.OpenCount
			keptSecurityFindings = findings.HasOpenSecurityFinding(listRes.Items)
		}
	}
	if !keptSecurityFindings && nonExemptTreeHash != "" {
		if existingRec, found, rerr := sweepreceipt.ReadReceipt(root, cfg.Mode, nonExemptTreeHash, config.ResolveOptions{HomeDir: resolvedHome}); rerr == nil && found {
			keptSecurityFindings = receiptHasKeptSecurityFindings(existingRec)
		}
	}
	round := inferSweepRound(prevSHAStr, findingsRes)

	// Escalate FreezeActive ONLY on a pre-existing freeze lockfile before
	// opts.Freeze acquires a new lock, keeping routine Round 1 clean.
	freezeActiveSignal := false
	if fRes, ferr := sweepreceipt.ReadFreezeState(ctx, root, sweepreceipt.FreezeOptions{
		HomeDir: resolvedHome,
		Config:  cfg,
	}); ferr == nil && fRes != nil && fRes.Active {
		freezeActiveSignal = true
	}

	includeCoordinator := shouldIncludeCoordinator(cfg)
	includeDebugger := prevSHAStr != "" || openFindingsCount > 0
	routing, merr := skills.MatchSkillsFromPaths(audit.reviewablePaths, inventory, skills.MatchFromPathsOptions{
		SecuritySensitive:    audit.securityAuditRequired,
		SecurityFiles:        secFiles,
		PerformanceSensitive: audit.performanceAuditRequired,
		PerformanceFiles:     perfFiles,
		SimplifySensitive:    simp.required,
		SimplifyFiles:        simpFiles,
		VerifierSensitive:    audit.verifierAuditRequired,
		VerifierFiles:        verFiles,
		ReleaseSensitive:     audit.releaseAuditRequired,
		ReleaseFiles:         relFiles,
		DocsClaritySensitive: audit.docsClarityAuditRequired,
		DocsClarityFiles:     dcFiles,
		IncludeCodeReview:    skills.Bool(true),
		IncludeGitWorkflow:   cfg.OrchestrationMode != "single-agent",
		IncludeTriage:        shouldIncludeTriage(cfg),
		IncludeCoordinator:   includeCoordinator,
		IncludeDebugger:      includeDebugger,
		AutoDetectSupporting: true,
		CoordinatorSignals: skills.CoordinatorEscalationSignals{
			SameSpotConflict:      opts.SameSpotConflict,
			Round:                 round,
			PrevSHA:               prevSHAStr,
			OpenFindings:          openFindingsCount,
			FreezeActive:          freezeActiveSignal,
			SecurityAuditRequired: audit.securityAuditRequired,
			StrictEnforcement:     config.IsStrictEnforcementActive(cfg),
			KeptSecurityFindings:  keptSecurityFindings,
		},
		Harnesses:        filterHarnesses,
		Limit:            3,
		BaseRef:          skills.String(effectiveBase),
		RepoRoot:         root,
		Config:           cfg,
		ContextPacket:    liveCtx,
		CacheDirOverride: opts.CacheDirOverride,
		Now:              opts.Now,
		HomeDir:          skillsHome,
	})
	if merr != nil {
		return nil, nil, merr
	}
	return &routing, liveCtx, nil
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func cloneAndRedactMultiLanePartition(mp *MultiLanePartitionJSON) *MultiLanePartitionJSON {
	if mp == nil {
		return nil
	}
	lanes := make([]ReviewLaneJSON, len(mp.Lanes))
	for i, l := range mp.Lanes {
		lanes[i] = ReviewLaneJSON{
			Index:      l.Index,
			Subsystems: prescreens.RedactStringSlice(l.Subsystems),
			Files:      prescreens.RedactStringSlice(l.Files),
			DiffBytes:  l.DiffBytes,
			Oversized:  l.Oversized,
		}
	}
	return &MultiLanePartitionJSON{
		Enabled:             mp.Enabled,
		Active:              mp.Active,
		ContextTokens:       mp.ContextTokens,
		ContextTokensSource: prescreens.RedactSecretsInText(mp.ContextTokensSource),
		LaneMaxBytes:        mp.LaneMaxBytes,
		LaneFileTrigger:     mp.LaneFileTrigger,
		Lanes:               lanes,
	}
}

func cloneAndRedactUntouchedBranchPackages(pkgs []UntouchedBranchPackageJSON) []UntouchedBranchPackageJSON {
	if len(pkgs) == 0 {
		return nil
	}
	out := make([]UntouchedBranchPackageJSON, len(pkgs))
	for i, p := range pkgs {
		out[i] = UntouchedBranchPackageJSON{
			Directory: prescreens.RedactSecretsInText(p.Directory),
			Files:     prescreens.RedactStringSlice(p.Files),
		}
	}
	return out
}

// ResolveEffectiveContextTokens resolves the context window token budget with
// precedence: cli (--context-tokens) > env (MALDREK_CONTEXT_TOKENS) >
// config (workflow.context_window_tokens) > default (200000).
func ResolveEffectiveContextTokens(cfg *config.Config, opts SweepOptions) (int, string, error) {
	if opts.ContextTokens != nil {
		if *opts.ContextTokens <= 0 {
			return 0, "", &SweepPrepError{Msg: "--context-tokens must be a positive integer"}
		}
		return *opts.ContextTokens, "cli", nil
	}
	rawEnv := ""
	if opts.Env != nil {
		rawEnv = strings.TrimSpace(opts.Env["MALDREK_CONTEXT_TOKENS"])
		if rawEnv == "" {
			rawEnv = strings.TrimSpace(opts.Env["STEWARDKIT_CONTEXT_TOKENS"])
		}
	} else {
		rawEnv = strings.TrimSpace(config.GetEnv("MALDREK_CONTEXT_TOKENS"))
	}
	if rawEnv != "" {
		v, err := strconv.Atoi(rawEnv)
		if err != nil || v <= 0 {
			return 0, "", &SweepPrepError{Msg: fmt.Sprintf("invalid MALDREK_CONTEXT_TOKENS=%q: must be a positive integer", prescreens.RedactSecretsInText(rawEnv))}
		}
		return v, "env", nil
	}
	if cfgTokens := cfg.EffectiveContextWindowTokens(); cfgTokens > 0 {
		return cfgTokens, "config", nil
	}
	return DefaultContextWindowTokens, "default", nil
}

// ResolveMultiLaneThresholds derives lane byte and file trigger thresholds from
// the effective context budget and an optional direct --max-bytes override.
func ResolveMultiLaneThresholds(tokens int, maxBytesOverride *int) (int, int, error) {
	var laneMaxBytes int
	if maxBytesOverride != nil {
		if *maxBytesOverride <= 0 {
			return 0, 0, &SweepPrepError{Msg: "--max-bytes must be a positive integer"}
		}
		laneMaxBytes = *maxBytesOverride
	} else {
		laneMaxBytes = tokens / 2
		if laneMaxBytes < MinMultiLaneMaxBytes {
			laneMaxBytes = MinMultiLaneMaxBytes
		}
		if laneMaxBytes > MaxMultiLaneMaxBytes {
			laneMaxBytes = MaxMultiLaneMaxBytes
		}
	}
	laneFileTrigger := laneMaxBytes / 6_500
	if laneFileTrigger < MinMultiLaneFileTrigger {
		laneFileTrigger = MinMultiLaneFileTrigger
	}
	if laneFileTrigger > MaxMultiLaneFileTrigger {
		laneFileTrigger = MaxMultiLaneFileTrigger
	}
	return laneMaxBytes, laneFileTrigger, nil
}

// multiLaneSubsystemKey groups diff-sweep multi-lane review files using a
// 2-segment key under common multi-package container roots while leaving
// baselineSubsystemKey untouched.
func multiLaneSubsystemKey(relPath string) string {
	trimmed := strings.Trim(path.Clean(filepath.ToSlash(relPath)), "/")
	if trimmed == "" || trimmed == "." {
		return "(root)"
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) <= 1 {
		return "(root)"
	}
	if len(parts) >= 3 {
		switch parts[0] {
		case "src", "packages", "apps", "internal", "cmd", "pkg", "lib", "services":
			return parts[0] + "/" + parts[1]
		}
	}
	return parts[0]
}

// extractDiffGitHeaderDestPath parses the destination path from a
// `diff --git <a-path> <b-path>` line as a fallback for mode-only sections
// that carry no `+++`, `rename to`, `copy to`, or `---` headers.
func extractDiffGitHeaderDestPath(trimmedLine, repoSubpath string, caseInsensitive bool) string {
	if !strings.HasPrefix(trimmedLine, "diff --git ") {
		return ""
	}
	rest := trimmedLine[len("diff --git "):]
	var rawDest string
	if idx := strings.LastIndex(rest, " \"b/"); idx >= 0 {
		rawDest = rest[idx+1:]
	} else if idx := strings.LastIndex(rest, " b/"); idx >= 0 {
		rawDest = rest[idx+1:]
	} else {
		return ""
	}
	target := prescreens.ParseDiffTargetPath(rawDest)
	if target == "" || target == "/dev/null" {
		return ""
	}
	gitPath := strings.TrimPrefix(target, "b/")
	rel, inside := prescreens.ToRepoRel(gitPath, repoSubpath, caseInsensitive)
	if !inside || rel == "" || rel == "." {
		return ""
	}
	return strings.TrimPrefix(path.Clean(rel), "./")
}

// countDiffBytesByFile linearly scans unified diff sections and sums raw byte
// length per repo-relative destination path using hunk-aware header parsing.
func countDiffBytesByFile(diffText, repoSubpath string, caseInsensitive bool) map[string]int {
	out := make(map[string]int)
	if diffText == "" {
		return out
	}

	normalizeDiffPath := func(raw, stripPrefix string) string {
		target := prescreens.ParseDiffTargetPath(raw)
		if target == "" || target == "/dev/null" {
			return ""
		}
		gitPath := target
		if stripPrefix != "" {
			gitPath = strings.TrimPrefix(gitPath, stripPrefix)
		}
		rel, inside := prescreens.ToRepoRel(gitPath, repoSubpath, caseInsensitive)
		if !inside || rel == "" || rel == "." {
			return ""
		}
		return strings.TrimPrefix(path.Clean(rel), "./")
	}

	inSection := false
	inHunk := false
	sectionBytes := 0
	plusPath := ""
	renamePath := ""
	minusPath := ""
	headerFallback := ""

	flush := func() {
		if !inSection || sectionBytes == 0 {
			return
		}
		target := plusPath
		if target == "" {
			target = renamePath
		}
		if target == "" {
			target = minusPath
		}
		if target == "" {
			target = headerFallback
		}
		if target != "" {
			key := target
			if caseInsensitive {
				key = strings.ToLower(key)
			}
			out[key] += sectionBytes
		}
	}

	rest := diffText
	for len(rest) > 0 {
		nl := strings.IndexByte(rest, '\n')
		var line string
		if nl < 0 {
			line = rest
			rest = ""
		} else {
			line = rest[:nl+1]
			rest = rest[nl+1:]
		}
		trimmed := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			inSection = true
			inHunk = false
			plusPath = ""
			renamePath = ""
			minusPath = ""
			headerFallback = extractDiffGitHeaderDestPath(trimmed, repoSubpath, caseInsensitive)
			sectionBytes = len(line)
			continue
		}
		if !inSection {
			continue
		}
		if !inHunk {
			switch {
			case strings.HasPrefix(trimmed, "+++ "):
				if p := normalizeDiffPath(trimmed[4:], "b/"); p != "" {
					plusPath = p
				}
			case strings.HasPrefix(trimmed, "--- "):
				if p := normalizeDiffPath(trimmed[4:], "a/"); p != "" {
					minusPath = p
				}
			case strings.HasPrefix(trimmed, "rename to "):
				if p := normalizeDiffPath(trimmed[len("rename to "):], ""); p != "" {
					renamePath = p
				}
			case strings.HasPrefix(trimmed, "copy to "):
				if p := normalizeDiffPath(trimmed[len("copy to "):], ""); p != "" {
					renamePath = p
				}
			case strings.HasPrefix(trimmed, "@@ "):
				inHunk = true
			}
		}
		sectionBytes += len(line)
	}
	flush()
	return out
}

func buildMultiLanePartition(
	cfg *config.Config,
	opts SweepOptions,
	effectiveZeroChange bool,
	diffText string,
	diffBytes int,
	reviewableFiles []ChangedFile,
	repoSubpath string,
	caseInsensitive bool,
) (*MultiLanePartitionJSON, error) {
	tokens, source, err := ResolveEffectiveContextTokens(cfg, opts)
	if err != nil {
		return nil, err
	}
	laneMaxBytes, laneFileTrigger, err := ResolveMultiLaneThresholds(tokens, opts.MaxBytes)
	if err != nil {
		return nil, err
	}
	enabled := cfg.EffectiveMultiLanePartition()
	mp := &MultiLanePartitionJSON{
		Enabled:             enabled,
		Active:              false,
		ContextTokens:       tokens,
		ContextTokensSource: source,
		LaneMaxBytes:        laneMaxBytes,
		LaneFileTrigger:     laneFileTrigger,
		Lanes:               []ReviewLaneJSON{},
	}
	if !enabled || effectiveZeroChange || len(reviewableFiles) == 0 {
		return mp, nil
	}

	perFileBytes := countDiffBytesByFile(diffText, repoSubpath, caseInsensitive)
	type subFileEntry struct {
		path  string
		bytes int
	}
	type subBucket struct {
		subsystem string
		files     []subFileEntry
		bytes     int
		oversized bool
	}
	bucketsByKey := make(map[string]*subBucket)
	for _, cf := range reviewableFiles {
		norm := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(cf.Path))), "./")
		if norm == "" || norm == "." {
			continue
		}
		sub := multiLaneSubsystemKey(norm)
		b, ok := bucketsByKey[sub]
		if !ok {
			b = &subBucket{subsystem: sub}
			bucketsByKey[sub] = b
		}
		lookupKey := norm
		if caseInsensitive {
			lookupKey = strings.ToLower(lookupKey)
		}
		fb := perFileBytes[lookupKey]
		b.files = append(b.files, subFileEntry{path: norm, bytes: fb})
		b.bytes += fb
		if fb > laneMaxBytes {
			b.oversized = true
		}
	}
	distinctSubsystems := len(bucketsByKey)
	if !(diffBytes > laneMaxBytes || (len(reviewableFiles) > laneFileTrigger && distinctSubsystems >= 2)) {
		return mp, nil
	}

	keys := make([]string, 0, len(bucketsByKey))
	for k := range bucketsByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var lanes []ReviewLaneJSON
	var cur *ReviewLaneJSON
	flush := func() {
		if cur != nil {
			sort.Strings(cur.Subsystems)
			sort.Strings(cur.Files)
			cur.Index = len(lanes) + 1
			lanes = append(lanes, *cur)
			cur = nil
		}
	}
	for _, k := range keys {
		b := bucketsByKey[k]
		sort.Slice(b.files, func(i, j int) bool {
			return b.files[i].path < b.files[j].path
		})
		if b.bytes > laneMaxBytes || b.oversized || len(b.files) > laneFileTrigger {
			flush()
			var subFiles []string
			subBytes := 0
			flushSub := func() {
				if len(subFiles) > 0 {
					lanes = append(lanes, ReviewLaneJSON{
						Index:      len(lanes) + 1,
						Subsystems: []string{b.subsystem},
						Files:      subFiles,
						DiffBytes:  subBytes,
						Oversized:  false,
					})
					subFiles = nil
					subBytes = 0
				}
			}
			for _, fe := range b.files {
				if fe.bytes > laneMaxBytes {
					flushSub()
					lanes = append(lanes, ReviewLaneJSON{
						Index:      len(lanes) + 1,
						Subsystems: []string{b.subsystem},
						Files:      []string{fe.path},
						DiffBytes:  fe.bytes,
						Oversized:  true,
					})
					continue
				}
				if len(subFiles) > 0 && (subBytes+fe.bytes > laneMaxBytes || len(subFiles) >= laneFileTrigger) {
					flushSub()
				}
				subFiles = append(subFiles, fe.path)
				subBytes += fe.bytes
			}
			flushSub()
			continue
		}
		if cur != nil && (cur.DiffBytes+b.bytes > laneMaxBytes || len(cur.Files)+len(b.files) > laneFileTrigger) {
			flush()
		}
		if cur == nil {
			cur = &ReviewLaneJSON{
				Subsystems: []string{},
				Files:      []string{},
			}
		}
		cur.Subsystems = append(cur.Subsystems, b.subsystem)
		for _, fe := range b.files {
			cur.Files = append(cur.Files, fe.path)
		}
		cur.DiffBytes += b.bytes
	}
	flush()
	if lanes == nil {
		lanes = []ReviewLaneJSON{}
	}
	active := len(lanes) >= 2 || (len(lanes) == 1 && lanes[0].Oversized)
	if !active {
		mp.Active = false
		mp.Lanes = []ReviewLaneJSON{}
		return mp, nil
	}
	mp.Active = true
	mp.Lanes = lanes
	return mp, nil
}

func buildUntouchedBranchPackages(
	reviewableFiles []ChangedFile,
	effectiveZeroChange bool,
	prevSHA *string,
	incrementalReviewableFiles []ChangedFile,
	cfg *config.Config,
	nonConvActive bool,
	nonConvFiles map[string]bool,
	caseInsensitive bool,
) []UntouchedBranchPackageJSON {
	if effectiveZeroChange || len(reviewableFiles) == 0 {
		return nil
	}
	triggerByPrev := prevSHA != nil && strings.TrimSpace(*prevSHA) != ""
	triggerByNC := nonConvActive && cfg.EffectiveNonConvergenceMode() != "off"
	if !triggerByPrev && !triggerByNC {
		return nil
	}
	dirFiles := make(map[string][]string)
	dirDisplay := make(map[string]string)
	for _, cf := range reviewableFiles {
		norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(cf.Path)), "./")
		if norm == "" {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(norm))
		if dir == "" {
			dir = "."
		}
		key := dir
		if caseInsensitive {
			key = strings.ToLower(dir)
		}
		if prev, ok := dirDisplay[key]; !ok || dir < prev {
			dirDisplay[key] = dir
		}
		dirFiles[key] = append(dirFiles[key], norm)
	}
	if len(dirFiles) < 2 {
		return nil
	}

	touchedDirs := make(map[string]bool)
	markDir := func(p string) {
		norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./")
		if norm == "" {
			return
		}
		dir := filepath.ToSlash(filepath.Dir(norm))
		if dir == "" {
			dir = "."
		}
		if caseInsensitive {
			dir = strings.ToLower(dir)
		}
		touchedDirs[dir] = true
	}

	if triggerByPrev {
		for _, cf := range incrementalReviewableFiles {
			markDir(cf.Path)
		}
	} else {
		for p := range nonConvFiles {
			markDir(p)
		}
	}

	dirKeys := make([]string, 0, len(dirFiles))
	for key := range dirFiles {
		if touchedDirs[key] {
			continue
		}
		dirKeys = append(dirKeys, key)
	}
	if len(dirKeys) == 0 {
		return nil
	}
	sort.Slice(dirKeys, func(i, j int) bool {
		return dirDisplay[dirKeys[i]] < dirDisplay[dirKeys[j]]
	})
	out := make([]UntouchedBranchPackageJSON, 0, len(dirKeys))
	for _, key := range dirKeys {
		files := dirFiles[key]
		sort.Strings(files)
		out = append(out, UntouchedBranchPackageJSON{
			Directory: dirDisplay[key],
			Files:     files,
		})
	}
	return out
}

func resolveArchitectSpecForSweep(
	repoRoot string,
	mode string,
	branch string,
	resolvedHome string,
	zeroChangeExit bool,
	opts SweepOptions,
) (*ArchitectSpecSummary, error) {
	if zeroChangeExit || opts.NoArchSpec {
		return nil, nil
	}
	if specPath := strings.TrimSpace(opts.ArchSpecPath); specPath != "" {
		expanded, err := config.ExpandUser(specPath)
		if err != nil {
			return nil, &SweepPrepError{
				Msg: fmt.Sprintf("unable to resolve --arch-spec path %s: %s", prescreens.RedactSecretsInText(specPath), prescreens.RedactSecretsInText(err.Error())),
				Err: err,
			}
		}
		rawContent, err := sweepreceipt.ReadSpecFileBounded(expanded)
		if err != nil {
			return nil, &SweepPrepError{
				Msg: sanitizeArchSpecInline(err.Error()),
				Err: err,
			}
		}
		redacted := sanitizeArchSpecContent(rawContent)
		specSHA := sha256HexString(redacted)
		return &ArchitectSpecSummary{
			Present:              true,
			Source:               "flag",
			Path:                 sanitizeArchSpecInline(expanded),
			Branch:               sanitizeArchSpecInline(branch),
			SpecSHA256:           specSHA,
			OwnerCheckinRequired: false,
			OwnerCheckinReasons:  []string{},
			Revisions:            []sweepreceipt.SpecRevisionEntry{},
			Truncated:            false,
			Content:              redacted,
		}, nil
	}
	if mode == config.ModeExcluded || branch == "" || branch == "HEAD" {
		return nil, nil
	}
	showRes, err := sweepreceipt.LoadBranchSpec(repoRoot, mode, branch, config.ResolveOptions{HomeDir: resolvedHome})
	if err != nil {
		return nil, &SweepPrepError{
			Msg: sanitizeArchSpecInline(err.Error()),
			Err: err,
		}
	}
	if showRes == nil || !showRes.Exists || showRes.Metadata == nil {
		return nil, nil
	}
	meta := showRes.Metadata.RedactedCopy()
	redacted := sanitizeArchSpecContent(showRes.Content)
	summary := &ArchitectSpecSummary{
		Present:              true,
		Source:               "branch-store",
		Path:                 sanitizeArchSpecInline(showRes.SpecPath),
		Branch:               meta.Branch,
		Revision:             meta.Revision,
		UpdatedAt:            meta.UpdatedAt,
		SpecSHA256:           meta.SpecSHA256,
		OwnerCheckinRequired: meta.OwnerCheckinRequired,
		OwnerCheckinReasons:  meta.OwnerCheckinReasons,
		ProposedPaths:        meta.ProposedPaths,
		Revisions:            meta.Revisions,
		Truncated:            false,
		Content:              redacted,
	}
	rc := summary.RedactedCopy()
	return &rc, nil
}

// PrepareSweep runs folded pre-sweep checks, diff-scoped static pre-screens,
// security/performance audit surface detection, bounded interaction-surface grep,
// specialist skill routing, optional test execution, and renders (and optionally
// writes) the Frozen Review Handoff Bundle.
func pathMatchesOrUnderDir(relPath, target string, caseInsensitive bool, matchDotAll bool) bool {
	p := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(relPath))), "./")
	d := strings.TrimSuffix(strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(target))), "./"), "/")
	if p == "" || p == "." || d == "" {
		return false
	}
	if d == "." {
		return matchDotAll
	}
	if caseInsensitive {
		p = strings.ToLower(p)
		d = strings.ToLower(d)
	}
	return p == d || strings.HasPrefix(p, d+"/")
}

func canReuseCommittedDiffWithExempt(cfg *config.Config, exemptFiles []ChangedFile, caseInsensitive bool) bool {
	if len(exemptFiles) == 0 {
		return true
	}
	if cfg == nil || cfg.Mode != config.ModeProject {
		return false
	}
	checkTests := cfg.Bar.RealCasesOnly && !cfg.Bar.RequireTestsDocParity
	for _, ef := range exemptFiles {
		paths := []string{ef.Path}
		if ef.OldPath != nil && *ef.OldPath != "" {
			paths = append(paths, *ef.OldPath)
		}
		for _, p := range paths {
			if cfg.Docs.Tests != "" && pathMatchesOrUnderDir(p, cfg.Docs.Tests, caseInsensitive, false) {
				return false
			}
			if checkTests && testparsers.MatchesTestPath(p) {
				for _, root := range cfg.Tests.Roots {
					if pathMatchesOrUnderDir(p, root, caseInsensitive, true) {
						return false
					}
				}
			}
		}
	}
	return true
}

func PrepareSweep(ctx context.Context, repoRoot string, opts SweepOptions) (*SweepPrepReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(opts.ArchSpecPath) != "" && opts.NoArchSpec {
		return nil, &SweepPrepError{Msg: "cannot combine --arch-spec with --no-arch-spec"}
	}
	if len(opts.ScopePaths) > 0 && !opts.Simplify {
		return nil, &SweepPrepError{Msg: "--scope requires --simplify"}
	}
	if opts.Simplify && opts.PreCommit {
		return nil, &SweepPrepError{Msg: "cannot combine --simplify with --pre-commit"}
	}
	if opts.Freeze && opts.PreCommit {
		return nil, &SweepPrepError{Msg: "cannot combine --freeze with --pre-commit"}
	}
	if opts.Freeze && len(opts.ScopePaths) > 0 {
		return nil, &SweepPrepError{Msg: "cannot combine --freeze with --scope"}
	}
	if opts.Freeze && opts.SkipChecks {
		return nil, &SweepPrepError{Msg: "cannot combine --freeze with --skip-checks"}
	}
	if opts.Freeze && opts.IncludePrescreens != nil && !*opts.IncludePrescreens {
		return nil, &SweepPrepError{Msg: "cannot combine --freeze with --no-prescreens"}
	}
	if len(opts.ScopePaths) > 0 && opts.PrevSHA != nil {
		return nil, &SweepPrepError{Msg: "cannot combine --scope with --prev-sha"}
	}
	if strings.TrimSpace(opts.ArchSpecPath) != "" && len(opts.ScopePaths) > 0 {
		return nil, &SweepPrepError{Msg: "cannot combine --arch-spec with --scope"}
	}
	if opts.NoArchSpec && len(opts.ScopePaths) > 0 {
		return nil, &SweepPrepError{Msg: "cannot combine --no-arch-spec with --scope"}
	}
	if opts.PreCommit {
		return preparePreCommitSweep(ctx, repoRoot, opts)
	}
	if opts.Simplify && len(opts.ScopePaths) > 0 {
		return prepareSimplifyScopeSweep(ctx, repoRoot, opts)
	}
	if opts.TestCmd != nil && !opts.RunTests {
		return nil, &SweepPrepError{Msg: "--test-cmd requires --run-tests"}
	}
	testTimeout := defaultTestTimeoutSec
	if opts.TestTimeout != nil {
		testTimeout = *opts.TestTimeout
	}
	if testTimeout <= 0 {
		return nil, &SweepPrepError{Msg: "test_timeout must be a positive integer"}
	}

	autoRefs := opts.AutoRefs == nil || *opts.AutoRefs
	includeSkills := opts.IncludeSkills == nil || *opts.IncludeSkills
	includePrescreens := opts.IncludePrescreens == nil || *opts.IncludePrescreens

	resolvedHome, skillsHome, err := resolveSweepHomeDirs(opts.HomeDir, opts.SkillsHome, opts.Env)
	if err != nil {
		return nil, err
	}

	// Validate repo dir and resolve config before git inspection so Excluded Mode
	// fails cleanly even on non-git folders (matching Python prepare_sweep order).
	rootPre, err := resolveSweepRepoRoot(repoRoot)
	if err != nil {
		return nil, err
	}

	cfg, err := loadSweepConfig(ctx, rootPre, resolvedHome, opts.Env)
	if err != nil {
		return nil, err
	}

	filterHarnesses, err := skills.ResolveHarnessFilter(opts.Harnesses, len(opts.Harnesses) > 0, nil)
	if err != nil {
		return nil, &SweepPrepError{Msg: err.Error(), Err: err}
	}

	root, gitToplevel, repoSubpath, scope, caseInsensitive, err := resolveRepoAndGitRoot(ctx, rootPre)
	if err != nil {
		return nil, err
	}
	if cfg.Mode == config.ModeGlobal && repoSubpath != "" {
		root = gitToplevel
		repoSubpath = ""
		scope = "."
	}

	rawBase := cfg.Git.DefaultBranch
	if opts.BaseRef != nil {
		rawBase = *opts.BaseRef
	}
	effectiveBase, err := validateBaseRef(rawBase, "base ref")
	if err != nil {
		return nil, err
	}

	gitState, err := resolveSweepGitState(ctx, gitToplevel, scope, repoSubpath, caseInsensitive, effectiveBase, opts.PrevSHA)
	if err != nil {
		return nil, err
	}
	if opts.Freeze && gitState.dirty {
		return nil, &SweepPrepError{Msg: "--freeze requires a clean working tree"}
	}

	exemptPatterns := prescreens.NormalizeExemptPatterns(cfg.Bar.ExemptReviewFiles)
	diffs, err := collectSweepDiffs(ctx, gitToplevel, scope, repoSubpath, exemptPatterns, caseInsensitive, gitState)
	if err != nil {
		return nil, err
	}

	var resolvedGitIn *checkbar.ResolvedGitInput
	if !opts.SkipChecks {
		diffBase := resolveSweepDiffBase(gitState)
		// Reuse already-resolved git metadata + committed diff paths since
		// collectSweepDiffs inspects the exact same diffBase..headSHA range
		// and :(icase,literal)/:(literal) scope as checkbar.CheckFoldedGitBarGates
		// (0 extra git spawns on clean trees; at most 1 porcelain -z
		// --untracked-files=all on dirty trees).
		// Pass pre-computed DiffText when the working tree is clean and either
		// zero exempt files were excluded OR Project Mode has no exempt file
		// matching docs.tests (or test files under tests.roots when
		// real_cases_only is enabled without require_tests_doc_parity).
		unfilteredDiff := ""
		if !gitState.hasWorktreeChanges && canReuseCommittedDiffWithExempt(cfg, diffs.exemptFiles, caseInsensitive) {
			unfilteredDiff = diffs.diffText
		}
		resolvedGitIn = &checkbar.ResolvedGitInput{
			GitToplevel:           gitToplevel,
			RepoSubpath:           repoSubpath,
			EffectiveBase:         effectiveBase,
			DiffBase:              diffBase,
			HeadSHA:               gitState.headSHA,
			CaseInsensitive:       caseInsensitive,
			CommittedChangedPaths: diffs.committedPaths,
			HasWorktreeChanges:    gitState.hasWorktreeChanges,
			WorktreeChangedPaths:  nil,
			DiffText:              unfilteredDiff,
		}
	}

	checkList, nonConvWarnings, testResult, ok, err := runSweepPreChecksAndTests(ctx, root, cfg, gitState, effectiveBase, resolvedHome, opts, testTimeout, resolvedGitIn)
	if err != nil {
		return nil, err
	}

	audit, err := runSweepPrescreensAndAudits(root, cfg, repoSubpath, caseInsensitive, exemptPatterns, diffs, checkList, ok, opts, includePrescreens)
	if err != nil {
		return nil, err
	}
	audit.nonConvWarnings = nonConvWarnings

	// Unconditionally redact matched secrets ONCE after static pre-screens complete,
	// releasing raw unredacted diff buffers so GC can reclaim them.
	redactedDiffStat := prescreens.RedactSecretsInText(diffs.diffStat)
	redactedDiffText := prescreens.RedactSecretsInText(diffs.diffText)
	diffSHA256 := sha256HexString(redactedDiffText)
	redactedIncStat := prescreens.RedactSecretsInText(diffs.incrementalDiffStat)
	redactedIncText := prescreens.RedactSecretsInText(diffs.incrementalDiffText)
	diffs.diffStat = ""
	diffs.diffText = ""
	diffs.incrementalDiffStat = ""
	diffs.incrementalDiffText = ""
	diffBytes := len(redactedDiffText)
	incrementalDiffBytes := len(redactedIncText)

	diffForAutoRefs := ""
	if autoRefs && redactedDiffText != "" {
		diffForAutoRefs = redactedDiffText
	}
	interactionRefs, err := collectInteractionRefs(
		ctx,
		gitToplevel,
		gitState.headSHA,
		scope,
		repoSubpath,
		exemptPatterns,
		caseInsensitive,
		diffForAutoRefs,
		opts.GrepPatterns,
		autoRefs,
	)
	if err != nil {
		return nil, err
	}

	simp, err := runSweepSimplifyPhase(root, cfg, caseInsensitive, diffs.zeroChangeExit, audit, opts)
	if err != nil {
		return nil, err
	}

	effectiveZeroChange := diffs.zeroChangeExit
	nonExemptTreeHash := ""
	pendingReceiptRecorded := false
	pendingReceiptError := ""
	hasTreeHash := false
	if gitState.headSHA != "" && cfg.Mode != config.ModeExcluded {
		treeHash, hashZeroChange, hashErr := sweepreceipt.ComputeNonExemptTreeHashWithGit(ctx, root, &sweepreceipt.PreResolvedGit{
			GitToplevel:     gitToplevel,
			RepoSubpath:     repoSubpath,
			BaseRef:         effectiveBase,
			DiffBase:        resolveSweepDiffBase(gitState),
			HeadSHA:         gitState.headSHA,
			CaseInsensitive: caseInsensitive,
		}, cfg)
		if hashErr != nil {
			pendingReceiptError = fmt.Sprintf("unable to compute non-exempt tree hash: %s", prescreens.SanitizeSubprocessErrorText(hashErr.Error()))
			audit.checkList = append(audit.checkList, checks.CheckResult{
				Name:   "sweep_receipt",
				Status: checks.StatusWarn,
				Detail: pendingReceiptError,
			})
		} else {
			hasTreeHash = true
			nonExemptTreeHash = treeHash
			// Keep zeroChangeExit aligned between diffs and the live receipt hash
			// so required_review_passes and receipt zeroChangeExit can never diverge.
			effectiveZeroChange = diffs.zeroChangeExit && hashZeroChange
		}
	}

	if effectiveZeroChange {
		audit.securityAuditRequired = false
		audit.securityTriggers = []skills.SecurityTrigger{}
		audit.performanceAuditRequired = false
		audit.performanceTriggers = []skills.PerformanceTrigger{}
		audit.performanceDomains = []string{}
		audit.verifierAuditRequired = false
		audit.verifierTriggers = []skills.VerifierTrigger{}
		audit.releaseAuditRequired = false
		audit.releaseTriggers = []skills.ReleaseTrigger{}
		audit.docsClarityAuditRequired = false
		audit.docsClarityTriggers = []skills.DocsClarityTrigger{}
	}

	requiredReviewPasses := sweepreceipt.ComputeRequiredReviewPassesForWorkflow(
		effectiveZeroChange,
		audit.securityAuditRequired,
		audit.performanceAuditRequired,
		simp.required,
		audit.verifierAuditRequired,
		audit.releaseAuditRequired,
		audit.docsClarityAuditRequired,
		cfg.Workflow.IndependentTriage,
	)

	if hasTreeHash && !gitState.dirty {
		if opts.SkipChecks || !includePrescreens {
			audit.checkList = append(audit.checkList, checks.CheckResult{
				Name:   "sweep_receipt",
				Status: checks.StatusWarn,
				Detail: "skipped recording delivery sweep receipt because --skip-checks or --no-prescreens was set (preview bundle only)",
			})
		} else {
			resolveOpts := config.ResolveOptions{HomeDir: resolvedHome}
			if _, recErr := sweepreceipt.RecordPendingReceipt(
				root,
				effectiveBase,
				gitState.headSHA,
				nonExemptTreeHash,
				effectiveZeroChange,
				requiredReviewPasses,
				cfg,
				resolveOpts,
			); recErr != nil {
				pendingReceiptError = fmt.Sprintf("unable to record pending sweep receipt: %s", prescreens.SanitizeSubprocessErrorText(recErr.Error()))
				audit.checkList = append(audit.checkList, checks.CheckResult{
					Name:   "sweep_receipt",
					Status: checks.StatusWarn,
					Detail: pendingReceiptError,
				})
			} else {
				pendingReceiptRecorded = true
			}
		}
	}

	var (
		specialistRouting *skills.DiffSkillRouting
		liveCtx           *skills.RepoContextPacket
	)
	if includeSkills && !effectiveZeroChange {
		specialistRouting, liveCtx, err = routeSweepSpecialistsPhase(ctx, root, cfg, skillsHome, resolvedHome, gitState.branch, effectiveBase, gitState.resolvedPrevSHA, nonExemptTreeHash, filterHarnesses, audit, simp, opts)
		if err != nil {
			return nil, err
		}
	}

	effectiveOrch := strings.ToLower(strings.TrimSpace(cfg.OrchestrationMode))
	if effectiveOrch == "" && specialistRouting != nil {
		effectiveOrch = strings.ToLower(strings.TrimSpace(specialistRouting.OrchestrationMode))
	}
	pauseRequired := specialistRouting != nil &&
		specialistRouting.PauseRequired &&
		effectiveOrch != "single-agent"

	archSpec, err := resolveArchitectSpecForSweep(root, cfg.Mode, gitState.branch, resolvedHome, effectiveZeroChange, opts)
	if err != nil {
		return nil, err
	}

	multiLanePartition, err := buildMultiLanePartition(cfg, opts, effectiveZeroChange, redactedDiffText, diffBytes, diffs.reviewableFiles, repoSubpath, caseInsensitive)
	if err != nil {
		return nil, err
	}
	nonConvActive := false
	for _, chk := range audit.checkList {
		if chk.Name == "non_convergence" && chk.Status != checks.StatusPass {
			nonConvActive = true
			break
		}
	}
	nonConvFiles := make(map[string]bool)
	if nonConvActive && len(audit.nonConvWarnings) > 0 {
		normalizeRel := func(p string) string {
			n := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./")
			if caseInsensitive {
				n = strings.ToLower(n)
			}
			return n
		}
		warnedPaths := make(map[string]bool, len(audit.nonConvWarnings))
		for _, w := range audit.nonConvWarnings {
			if norm := normalizeRel(w.File); norm != "" {
				warnedPaths[norm] = true
			}
		}
		for _, cf := range diffs.reviewableFiles {
			if warnedPaths[normalizeRel(cf.Path)] {
				nonConvFiles[cf.Path] = true
			}
		}
	}
	untouchedBranchPkgs := buildUntouchedBranchPackages(
		diffs.reviewableFiles,
		effectiveZeroChange,
		gitState.resolvedPrevSHA,
		diffs.incrementalReviewableFiles,
		cfg,
		nonConvActive,
		nonConvFiles,
		caseInsensitive,
	)

	freezeActive := false
	freezePath := ""
	var freezeOpts sweepreceipt.FreezeOptions
	if opts.Freeze && audit.ok && !pauseRequired && !effectiveZeroChange && (!hasTreeHash || pendingReceiptRecorded) {
		freezeOpts = sweepreceipt.FreezeOptions{
			BaseRef: effectiveBase,
			Reason:  "sweep-prep --freeze",
			HomeDir: resolvedHome,
			Config:  cfg,
		}
		if hasTreeHash {
			freezeOpts.Branch = gitState.branch
			freezeOpts.HeadSHA = gitState.headSHA
			freezeOpts.NonExemptTreeHash = nonExemptTreeHash
		}
		if opts.Now != nil {
			nowVal := *opts.Now
			freezeOpts.Now = func() time.Time { return nowVal }
		}
		freezeRes, freezeErr := sweepreceipt.AcquireFreeze(ctx, root, freezeOpts)
		if freezeErr != nil {
			return nil, &SweepPrepError{
				Msg: fmt.Sprintf("unable to acquire sweep freeze lockfile: %s", prescreens.SanitizeSubprocessErrorText(freezeErr.Error())),
				Err: freezeErr,
			}
		}
		freezeActive = freezeRes.Active
		freezePath = freezeRes.FreezePath
	}

	docsClarityBundlePath := ""
	if audit.docsClarityAuditRequired && opts.OutPath != nil && strings.TrimSpace(*opts.OutPath) != "" && !opts.PreCommit {
		dcPaths := uniqueDocsClarityTriggerPaths(audit.docsClarityTriggers)
		if len(dcPaths) == 0 {
			for _, cf := range diffs.reviewableFiles {
				if skills.IsUserFacingDocPath(cf.Path, cfg.Bar.DocsClarityAuditPaths, caseInsensitive) {
					dcPaths = append(dcPaths, cf.Path)
				}
			}
		}
		rubricText, _ := builtInAuditRubricText("docs-clarity")
		dcBundle := RenderDocsClarityBlindBundle(root, dcPaths, rubricText)
		siblingOut := docsClaritySiblingBundlePath(*opts.OutPath)
		writtenDC, werr := writeBundleSafely(siblingOut, root, dcBundle)
		if werr != nil {
			if freezeActive {
				_, _ = sweepreceipt.ReleaseFreeze(ctx, root, freezeOpts)
			}
			return nil, werr
		}
		docsClarityBundlePath = writtenDC
	}

	bundleMarkdown := renderHandoffBundle(HandoffRenderInput{
		Mode:                     cfg.Mode,
		Profile:                  cfg.Profile,
		IndependentTriage:        boolPtr(cfg.Workflow.IndependentTriage),
		Branch:                   gitState.branch,
		BaseRef:                  effectiveBase,
		BaseSHA:                  gitState.baseSHA,
		HeadSHA:                  gitState.headSHA,
		MergeBase:                gitState.mergeBase,
		NonExemptTreeHash:        nonExemptTreeHash,
		DiffSHA256:               diffSHA256,
		FreezeActive:             freezeActive,
		FreezePath:               freezePath,
		RequiredReviewPasses:     requiredReviewPasses,
		PendingReceiptRecorded:   pendingReceiptRecorded,
		PendingReceiptError:      pendingReceiptError,
		Dirty:                    gitState.dirty,
		DirtyFiles:               gitState.dirtyFiles,
		Checks:                   audit.checkList,
		SkipChecks:               opts.SkipChecks,
		ReviewableFiles:          diffs.reviewableFiles,
		ExemptFiles:              diffs.exemptFiles,
		DiffStat:                 redactedDiffStat,
		DiffText:                 redactedDiffText,
		ZeroChangeExit:           effectiveZeroChange,
		PrevSHA:                  gitState.resolvedPrevSHA,
		IncrementalDiffStat:      redactedIncStat,
		IncrementalDiffText:      redactedIncText,
		SecurityAuditEnabled:     audit.securityAuditEnabled,
		SecurityAuditRequired:    audit.securityAuditRequired,
		SecurityTriggers:         audit.securityTriggers,
		PerformanceAuditEnabled:  audit.performanceAuditEnabled,
		PerformanceAuditRequired: audit.performanceAuditRequired,
		PerformanceTriggers:      audit.performanceTriggers,
		VerifierAuditEnabled:     audit.verifierAuditEnabled,
		VerifierAuditRequired:    audit.verifierAuditRequired,
		VerifierTriggers:         audit.verifierTriggers,
		ReleaseAuditEnabled:      audit.releaseAuditEnabled,
		ReleaseAuditRequired:     audit.releaseAuditRequired,
		ReleaseTriggers:          audit.releaseTriggers,
		DocsClarityAuditEnabled:  audit.docsClarityAuditEnabled,
		DocsClarityAuditRequired: audit.docsClarityAuditRequired,
		DocsClarityTriggers:      audit.docsClarityTriggers,
		DocsClarityBundlePath:    docsClarityBundlePath,
		InteractionRefs:          interactionRefs,
		SpecialistRouting:        specialistRouting,
		LiveRepoContext:          liveCtx,
		TestResult:               testResult,
		PrescreenFindings:        audit.prescreenFindings,
		OrchestrationMode:        cfg.OrchestrationMode,
		SimplifyEnabled:          simp.enabled,
		SimplifyRequired:         simp.required,
		SimplifyTriggers:         simp.triggers,
		SimplifyMode:             opts.Simplify,
		SimplifyScope:            simp.scope,
		OwnerCheckinRequired:     false,
		SimplifyReport:           simp.report,
		ArchitectSpec:            archSpec,
		ConfigWarnings:           cfg.ConfigWarnings,
		MultiLanePartition:       multiLanePartition,
		UntouchedBranchPackages:  untouchedBranchPkgs,
	}, true)

	var bundlePath *string
	if opts.OutPath != nil {
		written, werr := writeBundleSafely(*opts.OutPath, root, bundleMarkdown)
		if werr != nil {
			if freezeActive {
				_, _ = sweepreceipt.ReleaseFreeze(ctx, root, freezeOpts)
			}
			return nil, werr
		}
		bundlePath = &written
	}

	return &SweepPrepReport{
		OK:                       audit.ok,
		Mode:                     cfg.Mode,
		WorkflowStateMachine:     cfg.EffectiveWorkflow().StateMachine,
		RepoRoot:                 root,
		GitToplevel:              gitToplevel,
		Branch:                   gitState.branch,
		BaseRef:                  effectiveBase,
		BaseSHA:                  gitState.baseSHA,
		HeadSHA:                  gitState.headSHA,
		MergeBase:                gitState.mergeBase,
		NonExemptTreeHash:        nonExemptTreeHash,
		DiffSHA256:               diffSHA256,
		FreezeActive:             freezeActive,
		FreezePath:               freezePath,
		RequiredReviewPasses:     requiredReviewPasses,
		Dirty:                    gitState.dirty,
		DirtyFiles:               gitState.dirtyFiles,
		Checks:                   audit.checkList,
		ReviewableFiles:          diffs.reviewableFiles,
		ExemptFiles:              diffs.exemptFiles,
		DiffStat:                 redactedDiffStat,
		DiffText:                 redactedDiffText,
		DiffBytes:                diffBytes,
		ZeroChangeExit:           effectiveZeroChange,
		BundleMarkdown:           bundleMarkdown,
		BundlePath:               bundlePath,
		PrevSHA:                  gitState.resolvedPrevSHA,
		IncrementalDiffStat:      redactedIncStat,
		IncrementalDiffText:      redactedIncText,
		IncrementalDiffBytes:     incrementalDiffBytes,
		SecurityAuditEnabled:     audit.securityAuditEnabled,
		SecurityAuditRequired:    audit.securityAuditRequired,
		SecurityTriggers:         audit.securityTriggers,
		PerformanceAuditEnabled:  audit.performanceAuditEnabled,
		PerformanceAuditRequired: audit.performanceAuditRequired,
		PerformanceTriggers:      audit.performanceTriggers,
		PerformanceDomains:       audit.performanceDomains,
		VerifierAuditEnabled:     audit.verifierAuditEnabled,
		VerifierAuditRequired:    audit.verifierAuditRequired,
		VerifierTriggers:         audit.verifierTriggers,
		ReleaseAuditEnabled:      audit.releaseAuditEnabled,
		ReleaseAuditRequired:     audit.releaseAuditRequired,
		ReleaseTriggers:          audit.releaseTriggers,
		DocsClarityAuditEnabled:  audit.docsClarityAuditEnabled,
		DocsClarityAuditRequired: audit.docsClarityAuditRequired,
		DocsClarityTriggers:      audit.docsClarityTriggers,
		DocsClarityBundlePath:    docsClarityBundlePath,
		InteractionRefs:          interactionRefs,
		SpecialistRouting:        specialistRouting,
		LiveRepoContext:          liveCtx,
		TestResult:               testResult,
		PrescreenFindings:        audit.prescreenFindings,
		OrchestrationMode:        cfg.OrchestrationMode,
		SimplifyEnabled:          simp.enabled,
		SimplifyRequired:         simp.required,
		SimplifyTriggers:         simp.triggers,
		SimplifyMode:             opts.Simplify,
		SimplifyScope:            simp.scope,
		SimplifyScopePaths:       []string{},
		OwnerCheckinRequired:     false,
		SimplifyReport:           simp.report,
		ArchitectSpec:            archSpec,
		MultiLanePartition:       multiLanePartition,
		UntouchedBranchPackages:  untouchedBranchPkgs,
	}, nil
}

func runSweepPrescreens(
	root string,
	diffText string,
	reviewableFiles []ChangedFile,
	repoSubpath string,
	caseInsensitive bool,
	exemptPatterns []string,
	cfg *config.Config,
	enablePerfPrescreen bool,
) prescreens.PrescreenReport {
	return runSweepPrescreensWithDedup(root, diffText, reviewableFiles, repoSubpath, caseInsensitive, exemptPatterns, cfg, enablePerfPrescreen, cfg.Simplify.DedupPrescreen)
}

func runSweepPrescreensWithDedup(
	root string,
	diffText string,
	reviewableFiles []ChangedFile,
	repoSubpath string,
	caseInsensitive bool,
	exemptPatterns []string,
	cfg *config.Config,
	enablePerfPrescreen bool,
	enableDedupPrescreen bool,
) prescreens.PrescreenReport {
	changedPaths := make([]string, 0, len(reviewableFiles))
	for _, cf := range reviewableFiles {
		if cf.Path != "" {
			changedPaths = append(changedPaths, cf.Path)
		}
	}
	return prescreens.RunStaticPrescreens(root, prescreens.Options{
		DiffText:               diffText,
		ChangedPaths:           changedPaths,
		RepoSubpath:            repoSubpath,
		CaseInsensitiveSubpath: caseInsensitive,
		ExemptPatterns:         exemptPatterns,
		EnablePerfPrescreen:    prescreens.Bool(enablePerfPrescreen),
		EnableDedupPrescreen:   prescreens.Bool(enableDedupPrescreen),
		DedupMinLines:          cfg.Simplify.MinLines,
		DedupTestMinLines:      cfg.Simplify.TestMinLines,
		DedupMinTokens:         cfg.Simplify.MinTokens,
		DedupIgnoreGlobs:       cfg.Simplify.IgnoreGlobs,
	})
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func uniqueSecurityTriggerPaths(triggers []skills.SecurityTrigger) []string {
	out := make([]string, 0, len(triggers))
	seen := make(map[string]bool)
	for _, t := range triggers {
		if !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	return out
}

func sortedUniquePerfTriggerPaths(triggers []skills.PerformanceTrigger) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(triggers))
	for _, t := range triggers {
		if !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	sort.Strings(out)
	return out
}

func uniqueVerifierTriggerPaths(triggers []skills.VerifierTrigger) []string {
	out := make([]string, 0, len(triggers))
	seen := make(map[string]bool)
	for _, t := range triggers {
		if t.Path != "" && !strings.HasPrefix(t.Path, "(") && !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	return out
}

func uniqueReleaseTriggerPaths(triggers []skills.ReleaseTrigger) []string {
	out := make([]string, 0, len(triggers))
	seen := make(map[string]bool)
	for _, t := range triggers {
		if t.Path != "" && !strings.HasPrefix(t.Path, "(") && !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	return out
}

func uniqueDocsClarityTriggerPaths(triggers []skills.DocsClarityTrigger) []string {
	out := make([]string, 0, len(triggers))
	seen := make(map[string]bool)
	for _, t := range triggers {
		if t.Path != "" && !strings.HasPrefix(t.Path, "(") && !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	sort.Strings(out)
	return out
}
