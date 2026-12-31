// Package scaffoldci implements the hardened GitHub Actions CI workflow scaffolder
// (`maldrek scaffold-ci`), generating SHA-pinned, least-privilege,
// `persist-credentials: false`, expression-injection-free workflow files that
// install and execute the SHA-256-verified static Maldrek Go binary.
package scaffoldci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

const (
	// PinnedCheckoutAction is the SHA-pinned actions/checkout reference.
	PinnedCheckoutAction = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1"
	// MaldrekReleaseRepo is the GitHub repository hosting static Maldrek release binaries.
	MaldrekReleaseRepo = "mitchell-abbott/maldrek"
	// MaldrekRunnerBin is the runner-temporary path where scaffolded workflows install maldrek.
	MaldrekRunnerBin = `"${RUNNER_TEMP}/maldrek-bin/maldrek"`

	// CIWorkflowRel is the repo-relative path of the Maldrek CI checks workflow.
	CIWorkflowRel = ".github/workflows/maldrek-ci.yml"
	// LegacyCIWorkflowRel is the pre-v3 scaffolded GitHub Actions workflow path.
	LegacyCIWorkflowRel = ".github/workflows/stewardkit-ci.yml"

	// MaxWorkflowReadBytes bounds reads of existing workflow files (1 MiB).
	MaxWorkflowReadBytes int64 = 1024 * 1024
)

var (
	workflowBranchRE         = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	pinVersionRE             = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	extractPinnedTagRE       = regexp.MustCompile(`(?m)^[ \t]*TAG="\$\{MALDREK_VERSION:-(v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))\}"[ \t]*\r?$`)
	extractLegacyPinnedTagRE = regexp.MustCompile(`(?m)^[ \t]*TAG="\$\{STEWARDKIT_VERSION:-(v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))\}"[ \t]*\r?$`)
)

// LegacyWorkflowInfo holds parameters extracted via go.yaml.in/yaml/v4 from a
// standard scaffolded v2 StewardKit GitHub Actions workflow.
type LegacyWorkflowInfo struct {
	WithCheckBar     bool
	BaseBranch       string // validated via ValidateWorkflowBranch, or "" if absent/invalid
	LegacyPinVersion string // e.g. "v2.0.0", or "" if floating latest
}

// InspectLegacyCIWorkflow parses content with go.yaml.in/yaml/v4 (zero hand-rolled
// YAML parsing) and reports whether it is a standard scaffolded v2 StewardKit
// workflow, along with its extracted parameters. Returns (zero, false) on invalid
// YAML or custom/non-scaffolded workflows.
func InspectLegacyCIWorkflow(content string) (LegacyWorkflowInfo, bool) {
	if strings.TrimSpace(content) == "" {
		return LegacyWorkflowInfo{}, false
	}

	var root yaml.Node
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return LegacyWorkflowInfo{}, false
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return LegacyWorkflowInfo{}, false
	}

	type wfStep struct {
		Run string `yaml:"run"`
	}
	type wfJob struct {
		Steps []wfStep `yaml:"steps"`
	}
	type wfDoc struct {
		Name string           `yaml:"name"`
		Jobs map[string]wfJob `yaml:"jobs"`
	}
	var doc wfDoc
	if err := root.Decode(&doc); err != nil {
		return LegacyWorkflowInfo{}, false
	}

	isNamedStewardKit := strings.EqualFold(strings.TrimSpace(doc.Name), "StewardKit Checks")
	skJob, hasJob := doc.Jobs["stewardkit"]
	if !isNamedStewardKit && !hasJob {
		return LegacyWorkflowInfo{}, false
	}

	isInstallerStep := func(run string) bool {
		if strings.Contains(run, "mitchell-abbott/stewardkit") {
			return true
		}
		return strings.Contains(run, "STEWARDKIT_VERSION") && strings.Contains(strings.ToLower(run), "stewardkit")
	}

	hasInstaller := false
	if hasJob {
		for _, s := range skJob.Steps {
			if isInstallerStep(s.Run) {
				hasInstaller = true
				break
			}
		}
	} else {
		for _, j := range doc.Jobs {
			for _, s := range j.Steps {
				if isInstallerStep(s.Run) {
					hasInstaller = true
					break
				}
			}
			if hasInstaller {
				break
			}
		}
	}
	if !hasInstaller {
		return LegacyWorkflowInfo{}, false
	}

	info := LegacyWorkflowInfo{}
	for _, j := range doc.Jobs {
		for _, s := range j.Steps {
			if strings.Contains(s.Run, "check-bar") {
				info.WithCheckBar = true
				break
			}
		}
		if info.WithCheckBar {
			break
		}
	}

	if branch := extractFirstWorkflowBranch(root.Content[0]); branch != "" {
		if valid, err := ValidateWorkflowBranch(branch); err == nil {
			info.BaseBranch = valid
		}
	}

	if m := extractLegacyPinnedTagRE.FindStringSubmatch(content); len(m) == 2 {
		info.LegacyPinVersion = m[1]
	}
	return info, true
}

func yamlMapValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func extractFirstWorkflowBranch(docMap *yaml.Node) string {
	onNode := yamlMapValue(docMap, "on")
	if onNode == nil || onNode.Kind != yaml.MappingNode {
		return ""
	}
	for _, trigger := range []string{"push", "pull_request"} {
		trigNode := yamlMapValue(onNode, trigger)
		branchesNode := yamlMapValue(trigNode, "branches")
		if branchesNode == nil {
			continue
		}
		if branchesNode.Kind == yaml.ScalarNode && branchesNode.Value != "" {
			return branchesNode.Value
		}
		if branchesNode.Kind == yaml.SequenceNode && len(branchesNode.Content) > 0 && branchesNode.Content[0].Kind == yaml.ScalarNode {
			return branchesNode.Content[0].Value
		}
	}
	return ""
}

// ResolveMigratedPinVersion maps a legacy workflow pin version to the target v3
// pin version:
//   - "" -> "" (floating latest preserved)
//   - "< v3.0.0" -> ValidatePinVersion("current") if version.Version is strict semver, else ""
//   - ">= v3.0.0" -> normalized "vX.Y.Z"
func ResolveMigratedPinVersion(legacyPin string) string {
	trimmed := strings.TrimSpace(legacyPin)
	if trimmed == "" {
		return ""
	}
	m := pinVersionRE.FindStringSubmatch(trimmed)
	if len(m) != 4 {
		return ""
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return ""
	}
	if major < 3 {
		cur, err := ValidatePinVersion("current")
		if err != nil {
			return ""
		}
		return cur
	}
	return "v" + strings.TrimPrefix(trimmed, "v")
}

// ScaffoldCIError is returned when workflow scaffolding inputs, mode, or containment checks fail.
type ScaffoldCIError struct {
	Msg string
	Err error
}

func (e *ScaffoldCIError) Error() string {
	return e.Msg
}

func (e *ScaffoldCIError) Unwrap() error {
	return e.Err
}

func newScaffoldError(format string, args ...any) error {
	return &ScaffoldCIError{Msg: prescreens.RedactSecretsInText(fmt.Sprintf(format, args...))}
}

func wrapScaffoldError(err error, format string, args ...any) error {
	return &ScaffoldCIError{Msg: prescreens.RedactSecretsInText(fmt.Sprintf(format, args...)), Err: err}
}

// Action describes one workflow file action taken (or planned under dry-run) by ScaffoldCI.
type Action struct {
	RelPath  string `json:"path"`
	Status   string `json:"action"` // "created", "updated", "unchanged", "skipped"
	ByteSize int    `json:"byte_size"`
	Detail   string `json:"detail"`
}

// MarshalJSON serializes Action with SetEscapeHTML(false) and mandatory
// defense-in-depth secret redaction across RelPath, Status, and Detail.
func (a Action) MarshalJSON() ([]byte, error) {
	type actionAlias Action
	out := actionAlias(a)
	out.RelPath = prescreens.RedactSecretsInText(out.RelPath)
	out.Status = prescreens.RedactSecretsInText(out.Status)
	out.Detail = prescreens.RedactSecretsInText(out.Detail)
	return prescreens.MarshalJSONNoEscape(out)
}

// Report is the structured result returned by ScaffoldCI and serialized directly
// for `maldrek scaffold-ci --json`.
type Report struct {
	OK            bool     `json:"ok"`
	RepoRoot      string   `json:"repo"`
	BaseBranch    string   `json:"base_branch"`
	DryRun        bool     `json:"dry_run"`
	Force         bool     `json:"force"`
	Check         bool     `json:"check"`
	PinnedVersion string   `json:"pinned_version,omitempty"`
	Drifted       []string `json:"drifted"`
	Actions       []Action `json:"actions"`
}

// RedactedCopy returns a deep-copied Report with guaranteed non-nil Actions and
// Drifted slices (`[]`, never `null`) and mandatory defense-in-depth secret
// redaction across all string fields without mutating the receiver.
func (r *Report) RedactedCopy() Report {
	if r == nil {
		return Report{
			Drifted: []string{},
			Actions: []Action{},
		}
	}
	actions := make([]Action, len(r.Actions))
	for i, a := range r.Actions {
		a.RelPath = prescreens.RedactSecretsInText(a.RelPath)
		a.Status = prescreens.RedactSecretsInText(a.Status)
		a.Detail = prescreens.RedactSecretsInText(a.Detail)
		actions[i] = a
	}
	return Report{
		OK:            r.OK,
		RepoRoot:      prescreens.RedactSecretsInText(r.RepoRoot),
		BaseBranch:    prescreens.RedactSecretsInText(r.BaseBranch),
		DryRun:        r.DryRun,
		Force:         r.Force,
		Check:         r.Check,
		PinnedVersion: prescreens.RedactSecretsInText(r.PinnedVersion),
		Drifted:       prescreens.RedactStringSlice(r.Drifted),
		Actions:       actions,
	}
}

// MarshalJSON serializes Report with SetEscapeHTML(false), a guaranteed non-nil
// Actions slice (`[]`, never `null`), and non-mutating defense-in-depth secret
// redaction.
func (r Report) MarshalJSON() ([]byte, error) {
	type reportAlias Report
	return prescreens.MarshalJSONNoEscape(reportAlias(r.RedactedCopy()))
}

// Options configures ScaffoldCI behavior.
type Options struct {
	WithCheckBar bool
	// BaseBranch overrides cfg.Git.DefaultBranch when non-nil.
	// Passing a pointer to "" fails validation rather than falling back.
	BaseBranch *string
	// PinVersion optionally pins the installed maldrek release tag in scaffolded
	// workflows ("vX.Y.Z", "X.Y.Z", or "current"). Empty string keeps floating latest.
	PinVersion string
	// Check performs a strictly read-only drift verification against existing workflow
	// files without creating directories or writing files. Cannot combine with Force or DryRun.
	Check  bool
	Force  bool
	DryRun bool
	// Config supplies a pre-loaded or constructed Project Mode Config (e.g. from `init --scaffold-ci`).
	// When nil, ScaffoldCI loads `.maldrek.toml` from repoRoot without local or user layers.
	Config *config.Config
}

// ValidatePinVersion validates and normalizes a `--pin-version` value into
// either `""` (floating latest) or strict `"vX.Y.Z"` semver.
func ValidatePinVersion(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.EqualFold(raw, "current") {
		cur := strings.TrimPrefix(strings.TrimSpace(version.Version), "v")
		if !pinVersionRE.MatchString(cur) {
			return "", newScaffoldError("current maldrek version %q is not strict semver", prescreens.RedactSecretsInText(version.Version))
		}
		return "v" + cur, nil
	}
	if !pinVersionRE.MatchString(raw) {
		return "", newScaffoldError(
			"invalid --pin-version %q: expected strict semver vX.Y.Z or 'current'",
			prescreens.RedactSecretsInText(raw),
		)
	}
	return "v" + strings.TrimPrefix(raw, "v"), nil
}

// ExtractPinnedVersionFromWorkflow extracts a pinned release tag (e.g., "v1.2.1")
// from a scaffolded GitHub Actions workflow file, or "" if the workflow tracks latest.
func ExtractPinnedVersionFromWorkflow(content string) string {
	m := extractPinnedTagRE.FindStringSubmatch(content)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

// FormatResyncCommand builds the exact `maldrek scaffold-ci ... --force`
// command preserving the active scaffold-ci flags for drift remediation messages.
func FormatResyncCommand(withCheckBar bool, baseBranch, defaultBranch, pinVersion string) string {
	parts := []string{"maldrek scaffold-ci"}
	if withCheckBar {
		parts = append(parts, "--with-check-bar")
	}
	if baseBranch != "" && baseBranch != defaultBranch {
		parts = append(parts, "--base-branch "+baseBranch)
	}
	if pinVersion != "" {
		parts = append(parts, "--pin-version "+pinVersion)
	}
	parts = append(parts, "--force")
	return strings.Join(parts, " ")
}

func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

// ValidateWorkflowBranch strictly validates a git branch name before embedding it
// in GitHub Actions YAML.
//
// Rejects empty/whitespace strings, leading `-`, `..`, leading/trailing `/` or `.`,
// `//`, `.lock` suffixes, dot-prefixed path components, and any character outside
// ASCII `[A-Za-z0-9._/-]` so branch names can never inject YAML syntax, quotes,
// GitHub Actions expressions, or shell metacharacters.
func ValidateWorkflowBranch(branch string) (string, error) {
	if branch == "" {
		return "", newScaffoldError("workflow base branch must be a non-empty string")
	}
	safeBranch := prescreens.RedactSecretsInText(branch)
	if !workflowBranchRE.MatchString(branch) {
		return "", newScaffoldError(
			"invalid workflow base branch %q: only [A-Za-z0-9._/-] characters are allowed",
			safeBranch,
		)
	}
	if err := gitutil.ValidateGitRef(branch); err != nil {
		return "", wrapScaffoldError(err, "invalid workflow base branch %q", safeBranch)
	}
	if strings.HasPrefix(branch, "-") ||
		strings.Contains(branch, "..") ||
		strings.HasPrefix(branch, "/") ||
		strings.HasPrefix(branch, ".") ||
		strings.HasSuffix(branch, "/") ||
		strings.HasSuffix(branch, ".") ||
		strings.Contains(branch, "//") ||
		strings.HasSuffix(branch, ".lock") {
		return "", newScaffoldError("invalid workflow base branch %q", safeBranch)
	}
	for _, seg := range strings.Split(branch, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return "", newScaffoldError("invalid workflow base branch %q", safeBranch)
		}
	}
	return branch, nil
}

func renderInstallMaldrekStep(pinVersion string) []string {
	lines := []string{
		"      - name: Install maldrek binary",
		"        shell: bash",
		"        run: |",
		"          set -euo pipefail",
		`          REPO="` + MaldrekReleaseRepo + `"`,
		`          TAG="${MALDREK_VERSION:-` + pinVersion + `}"`,
	}
	if pinVersion == "" {
		lines = append(lines,
			`          if [ -z "${TAG}" ]; then`,
			`            API_BODY="$(curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 \`,
			`              --connect-timeout 15 --max-time 30 --retry 3 --retry-delay 2 \`,
			`              -H "Accept: application/vnd.github+json" \`,
			`              -H "User-Agent: maldrek-ci" \`,
			`              "https://api.github.com/repos/${REPO}/releases/latest" || true)"`,
			`            if [ -n "${API_BODY}" ]; then`,
			`              TAG="$(printf '%s\n' "${API_BODY}" | jq -er '.tag_name // empty' 2>/dev/null || true)"`,
			"            fi",
			`            if [ -z "${TAG}" ]; then`,
			`              LATEST_URL="$(curl -fsSLI --proto '=https' --proto-redir '=https' --tlsv1.2 \`,
			`                --connect-timeout 15 --max-time 30 --retry 3 --retry-delay 2 \`,
			`                -H "User-Agent: maldrek-ci" \`,
			`                -o /dev/null -w '%{url_effective}' \`,
			`                "https://github.com/${REPO}/releases/latest" || true)"`,
			`              TAG_PREFIX="https://github.com/${REPO}/releases/tag/"`,
			`              if [[ "${LATEST_URL}" == "${TAG_PREFIX}"* ]]; then`,
			`                TAG="${LATEST_URL#"${TAG_PREFIX}"}"`,
			"              fi",
			"            fi",
			"          fi",
		)
	}
	lines = append(lines,
		`          if [[ ! "${TAG}" =~ ^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then`,
		`            echo "Invalid maldrek release tag: ${TAG}" >&2`,
		"            exit 1",
		"          fi",
		`          VER="${TAG#v}"`,
		`          TAG="v${VER}"`,
		`          ARCHIVE="maldrek_${VER}_linux_amd64.tar.gz"`,
		`          BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"`,
		`          STAGE_DIR="$(mktemp -d "${RUNNER_TEMP}/maldrek-stage.XXXXXX")"`,
		`          trap 'rm -rf "${STAGE_DIR}"' EXIT`,
		`          curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 \`,
		`            --connect-timeout 15 --max-time 120 --retry 3 --retry-delay 2 \`,
		`            -H "User-Agent: maldrek-ci" \`,
		`            -o "${STAGE_DIR}/${ARCHIVE}" "${BASE_URL}/${ARCHIVE}"`,
		`          curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 \`,
		`            --connect-timeout 15 --max-time 30 --retry 3 --retry-delay 2 \`,
		`            -H "User-Agent: maldrek-ci" \`,
		`            -o "${STAGE_DIR}/checksums.txt" "${BASE_URL}/checksums.txt"`,
		`          EXPECTED_SHA="$(awk -v target="${ARCHIVE}" '{ gsub(/\r$/, "", $0); if (NF == 2) { f = $2; sub(/^\*/, "", f); if (f == target) { print tolower($1); found++ } } } END { if (found != 1) exit 1 }' "${STAGE_DIR}/checksums.txt")"`,
		`          if [[ ! "${EXPECTED_SHA}" =~ ^[0-9a-f]{64}$ ]]; then`,
		`            echo "Invalid or missing SHA-256 entry for ${ARCHIVE}" >&2`,
		"            exit 1",
		"          fi",
		`          ACTUAL_SHA="$(sha256sum "${STAGE_DIR}/${ARCHIVE}" | awk '{print tolower($1)}')"`,
		`          if [ "${ACTUAL_SHA}" != "${EXPECTED_SHA}" ]; then`,
		`            echo "SHA-256 mismatch for ${ARCHIVE}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}" >&2`,
		"            exit 1",
		"          fi",
		`          BIN_MEMBER="$(tar -tzf "${STAGE_DIR}/${ARCHIVE}" | awk '$0 == "maldrek" || $0 == "./maldrek" { count++; match_path = $0 } END { if (count == 1) print match_path }')"`,
		`          if [ -z "${BIN_MEMBER}" ]; then`,
		`            echo "Archive ${ARCHIVE} must contain a unique top-level maldrek binary" >&2`,
		"            exit 1",
		"          fi",
		`          mkdir -p "${STAGE_DIR}/extract" "${RUNNER_TEMP}/maldrek-bin"`,
		`          tar --no-same-owner --no-same-permissions -xzf "${STAGE_DIR}/${ARCHIVE}" -C "${STAGE_DIR}/extract" "${BIN_MEMBER}"`,
		`          if [ ! -f "${STAGE_DIR}/extract/maldrek" ] || [ -L "${STAGE_DIR}/extract/maldrek" ]; then`,
		`            echo "Extracted maldrek is not a regular file" >&2`,
		"            exit 1",
		"          fi",
		`          chmod 0755 "${STAGE_DIR}/extract/maldrek"`,
		`          mv -f "${STAGE_DIR}/extract/maldrek" `+MaldrekRunnerBin,
	)
	return lines
}

// RenderCIWorkflow renders `.github/workflows/maldrek-ci.yml` using the
// SHA-256-verified static Maldrek Go binary.
func RenderCIWorkflow(cfg *config.Config, baseBranch string, withCheckBar bool) (string, error) {
	return RenderCIWorkflowWithPin(cfg, baseBranch, withCheckBar, "")
}

// RenderCIWorkflowWithPin renders `.github/workflows/maldrek-ci.yml` with an
// optional pinned Maldrek release version (`""`, `"vX.Y.Z"`, or `"current"`).
func RenderCIWorkflowWithPin(cfg *config.Config, baseBranch string, withCheckBar bool, pinVersion string) (string, error) {
	if cfg == nil {
		return "", newScaffoldError("config must not be nil")
	}
	branch, err := ValidateWorkflowBranch(baseBranch)
	if err != nil {
		return "", err
	}
	normPin, err := ValidatePinVersion(pinVersion)
	if err != nil {
		return "", err
	}
	branchJSON := jsonString(branch)

	lines := []string{
		"name: Maldrek Checks",
		"",
		"on:",
		"  push:",
		"    branches: [" + branchJSON + "]",
		"  pull_request:",
		"    branches: [" + branchJSON + "]",
		"  workflow_dispatch:",
		"",
		"permissions:",
		"  contents: read",
		"",
		"concurrency:",
		"  group: maldrek-ci-${{ github.event.pull_request.number || github.ref }}",
		fmt.Sprintf("  cancel-in-progress: ${{ github.ref != 'refs/heads/%s' }}", branch),
		"",
		"jobs:",
		"  maldrek:",
		"    runs-on: ubuntu-latest",
		"    timeout-minutes: 10",
		"    steps:",
		"      - name: Checkout repository",
		"        uses: " + PinnedCheckoutAction,
		"        with:",
	}
	if withCheckBar {
		lines = append(lines, "          fetch-depth: 0")
	}
	lines = append(lines,
		"          persist-credentials: false",
		"",
	)
	lines = append(lines, renderInstallMaldrekStep(normPin)...)
	lines = append(lines,
		"",
		"      - name: Check managed harness sync",
		"        shell: bash",
		"        run: |",
		"          "+MaldrekRunnerBin+" sync --check --json",
		"",
		"      - name: Run doctor diagnostics",
		"        shell: bash",
		"        run: |",
		"          "+MaldrekRunnerBin+" doctor --allow-missing-specialists --json",
	)

	if cfg.Bar.RequireTestsDocParity {
		lines = append(lines,
			"",
			"      - name: Check test-doc parity",
			"        shell: bash",
			"        run: |",
			"          "+MaldrekRunnerBin+" check-tests --json",
		)
	} else if cfg.Tests.CheckDocReaders && !withCheckBar {
		lines = append(lines,
			"",
			"      - name: Check doc-reading tests",
			"        shell: bash",
			"        run: |",
			"          "+MaldrekRunnerBin+" check-tests --doc-readers-only --json",
		)
	}

	if withCheckBar {
		lines = append(lines,
			"",
			"      - name: Check automated Bar gates",
			"        shell: bash",
			"        env:",
			"          PR_BASE_REF: ${{ github.event.pull_request.base.ref }}",
			"          DEFAULT_BASE_REF: "+branchJSON,
			"        run: |",
			"          set -euo pipefail",
			`          BASE_BRANCH="${PR_BASE_REF:-$DEFAULT_BASE_REF}"`,
			`          `+MaldrekRunnerBin+` check-bar --base "origin/${BASE_BRANCH}" --json`,
		)
	}

	return strings.Join(lines, "\n") + "\n", nil
}

type plannedWorkflow struct {
	relPath string
	content string
}

func resolveScaffoldRootAndConfig(ctx context.Context, repoRoot string, opts Options) (string, bool, *config.Config, error) {
	expanded, err := config.ExpandUser(repoRoot)
	if err != nil {
		return "", false, nil, wrapScaffoldError(err, "unable to resolve repository root %s: %v", repoRoot, err)
	}
	root, err := fsutil.ResolveExistingPrefix(expanded)
	if err != nil {
		return "", false, nil, wrapScaffoldError(err, "unable to resolve repository root %s: %v", repoRoot, err)
	}

	rootExists := false
	if info, statErr := os.Stat(root); statErr == nil {
		if !info.IsDir() {
			return "", false, nil, newScaffoldError("repository path is not a directory: %s", root)
		}
		rootExists = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", false, nil, wrapScaffoldError(statErr, "unable to inspect repository root %s: %v", root, statErr)
	} else if opts.Config == nil || !opts.DryRun {
		return "", false, nil, newScaffoldError("repository directory does not exist: %s", root)
	}

	cfg := opts.Config
	if cfg == nil {
		cfgCandidate := filepath.Join(root, config.ConfigFilename)
		legacyCandidate := filepath.Join(root, config.LegacyConfigFilename)
		_, lErr := os.Lstat(cfgCandidate)
		_, legErr := os.Lstat(legacyCandidate)
		if errors.Is(lErr, os.ErrNotExist) && errors.Is(legErr, os.ErrNotExist) {
			return "", false, nil, newScaffoldError(
				"missing %s; scaffold-ci requires Project Mode — run `maldrek init` first",
				config.ConfigFilename,
			)
		}
		loaded, loadErr := config.Load(ctx, root, config.LoadOptions{
			DisableLocal: true,
			DisableUser:  true,
		})
		if loadErr != nil {
			return "", false, nil, loadErr
		}
		cfg = loaded
	}

	if cfg.Mode != config.ModeProject {
		return "", false, nil, newScaffoldError(
			"scaffold-ci requires Project Mode (got mode=%q); run `maldrek init` first",
			prescreens.RedactSecretsInText(cfg.Mode),
		)
	}
	return root, rootExists, cfg, nil
}

func runScaffoldCheck(root, effectiveBranch, pinVer, resyncCmd string, planned []plannedWorkflow) (*Report, error) {
	actions := make([]Action, 0, len(planned))
	drifted := make([]string, 0)
	for _, item := range planned {
		existing, readErr := fsutil.ReadRegularUTF8InRoot(root, item.relPath, MaxWorkflowReadBytes)
		if errors.Is(readErr, os.ErrNotExist) {
			actions = append(actions, Action{
				RelPath: item.relPath,
				Status:  "missing",
				Detail:  "workflow file missing",
			})
			drifted = append(drifted, item.relPath)
			continue
		}
		if readErr != nil {
			return nil, wrapScaffoldError(readErr, "unable to read existing workflow %s: %v", item.relPath, readErr)
		}
		if strings.ReplaceAll(existing, "\r\n", "\n") == item.content {
			actions = append(actions, Action{
				RelPath:  item.relPath,
				Status:   "up_to_date",
				ByteSize: len(item.content),
				Detail:   "matches .maldrek.toml",
			})
			continue
		}
		actions = append(actions, Action{
			RelPath:  item.relPath,
			Status:   "drifted",
			ByteSize: len(existing),
			Detail:   fmt.Sprintf("differs from expected workflow (run '%s' to resync)", resyncCmd),
		})
		drifted = append(drifted, item.relPath)
	}

	rep := &Report{
		OK:            len(drifted) == 0,
		RepoRoot:      root,
		BaseBranch:    effectiveBranch,
		Check:         true,
		PinnedVersion: pinVer,
		Drifted:       drifted,
		Actions:       actions,
	}
	return rep, nil
}

func applyScaffoldWorkflows(root string, rootExists bool, effectiveBranch, pinVer string, opts Options, planned []plannedWorkflow) (*Report, error) {
	actions := make([]Action, 0, len(planned))
	var writes []plannedWorkflow
	for _, item := range planned {
		desiredBytes := []byte(item.content)
		var existingBytes []byte
		exists := false
		if rootExists {
			existing, readErr := fsutil.ReadRegularUTF8InRoot(root, item.relPath, MaxWorkflowReadBytes)
			if readErr == nil {
				existingBytes = []byte(existing)
				exists = true
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return nil, wrapScaffoldError(readErr, "unable to read existing workflow %s: %v", item.relPath, readErr)
			}
		}

		if !exists {
			actions = append(actions, Action{RelPath: item.relPath, Status: "created", ByteSize: len(desiredBytes), Detail: "generated"})
			writes = append(writes, item)
			continue
		}
		if bytes.Equal(bytes.ReplaceAll(existingBytes, []byte("\r\n"), []byte("\n")), desiredBytes) {
			actions = append(actions, Action{RelPath: item.relPath, Status: "unchanged", ByteSize: len(desiredBytes), Detail: "up to date"})
		} else if !opts.Force {
			actions = append(actions, Action{RelPath: item.relPath, Status: "skipped", ByteSize: len(existingBytes), Detail: "exists (pass --force to overwrite)"})
		} else {
			actions = append(actions, Action{RelPath: item.relPath, Status: "updated", ByteSize: len(desiredBytes), Detail: "overwritten via --force"})
			writes = append(writes, item)
		}
	}

	if !opts.DryRun {
		for _, item := range writes {
			if err := fsutil.WriteFileAtomicInRoot(root, item.relPath, []byte(item.content), 0o644); err != nil {
				return nil, wrapScaffoldError(err, "unable to write workflow %s: %v", item.relPath, err)
			}
		}
	}

	rep := &Report{
		OK:            true,
		RepoRoot:      root,
		BaseBranch:    effectiveBranch,
		DryRun:        opts.DryRun,
		Force:         opts.Force,
		PinnedVersion: pinVer,
		Drifted:       []string{},
		Actions:       actions,
	}
	return rep, nil
}

// ScaffoldCI generates or checks hardened GitHub Actions workflow files for a
// Project Mode repository.
func ScaffoldCI(ctx context.Context, repoRoot string, opts Options) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Check && (opts.Force || opts.DryRun) {
		return nil, newScaffoldError("cannot combine --check with --force or --dry-run")
	}

	pinVer, err := ValidatePinVersion(opts.PinVersion)
	if err != nil {
		return nil, err
	}

	root, rootExists, cfg, err := resolveScaffoldRootAndConfig(ctx, repoRoot, opts)
	if err != nil {
		return nil, err
	}

	rawBranch := cfg.Git.DefaultBranch
	if opts.BaseBranch != nil {
		rawBranch = *opts.BaseBranch
	}
	effectiveBranch, err := ValidateWorkflowBranch(rawBranch)
	if err != nil {
		return nil, err
	}

	ciContent, err := RenderCIWorkflowWithPin(cfg, effectiveBranch, opts.WithCheckBar, pinVer)
	if err != nil {
		return nil, err
	}
	planned := []plannedWorkflow{{relPath: CIWorkflowRel, content: ciContent}}

	if opts.Check {
		resyncCmd := FormatResyncCommand(opts.WithCheckBar, effectiveBranch, cfg.Git.DefaultBranch, pinVer)
		return runScaffoldCheck(root, effectiveBranch, pinVer, resyncCmd, planned)
	}
	return applyScaffoldWorkflows(root, rootExists, effectiveBranch, pinVer, opts, planned)
}
