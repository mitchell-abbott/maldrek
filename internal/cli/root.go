// Package cli implements Maldrek's Cobra-based command-line interface.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mitchell-abbott/maldrek/v3/internal/checks"
	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/doctor"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/gitutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/hooks"
	"github.com/mitchell-abbott/maldrek/v3/internal/installer"
	"github.com/mitchell-abbott/maldrek/v3/internal/prescreens"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

// SyncDriftChecker optionally checks whether managed harness instruction files
// in repoRoot are out of sync with cfg. Returns (driftedRelPaths, warningMessages).
type SyncDriftChecker func(repoRoot string, cfg *config.Config) ([]string, []string)

// App holds injectable I/O streams and optional command hooks for deterministic,
// in-process CLI execution and testing.
type App struct {
	Stdin                      io.Reader
	Stdout                     io.Writer
	Stderr                     io.Writer
	Env                        map[string]string
	SyncDriftChecker           SyncDriftChecker
	UpdateChecker              doctor.UpdateCheckFunc
	CompactUpdateNoticeChecker hooks.UpdateNoticeFunc
}

func (a *App) envMap() map[string]string {
	if a == nil {
		return nil
	}
	return a.Env
}

func (a *App) envLookup(key string) string {
	if a != nil && a.Env != nil {
		return a.Env[key]
	}
	return os.Getenv(key)
}

func (a *App) resolveHomeFlag(homeFlag string) (string, error) {
	return config.ResolveOptionalHomeDirWithEnv(homeFlag, a.envMap(), "")
}

func (a *App) resolvePathFlag(pathFlag string) (string, error) {
	if pathFlag == "" {
		return "", nil
	}
	expanded, err := config.ExpandUserWithEnv(pathFlag, a.envMap(), "")
	if err != nil {
		return "", err
	}
	return fsutil.ResolveExistingPrefix(expanded)
}

func (a *App) resolveOpts(homeDir string) config.ResolveOptions {
	return config.ResolveOptions{HomeDir: homeDir, Env: a.envMap()}
}

func (a *App) loadOpts(homeDir string) config.LoadOptions {
	return config.LoadOptions{HomeDir: homeDir, Env: a.envMap()}
}

// NewApp constructs an App bound to stdout and stderr with live sync-drift checking enabled.
func NewApp(stdout, stderr io.Writer) *App {
	return &App{
		Stdin:  os.Stdin,
		Stdout: stdout,
		Stderr: stderr,
		SyncDriftChecker: func(repoRoot string, cfg *config.Config) ([]string, []string) {
			return installer.CheckSyncDrift(context.Background(), repoRoot, cfg)
		},
	}
}

func (a *App) stdinReader() io.Reader {
	if a != nil && a.Stdin != nil {
		return a.Stdin
	}
	return os.Stdin
}

// Run executes the Maldrek CLI with args, writing to stdout/stderr, and returns an OS exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	return RunWithProgram("maldrek", args, stdout, stderr)
}

// RunWithProgram executes the Maldrek CLI with argv0 and args. When invoked
// under the legacy "stewardkit" binary name (except for help, completion,
// version, dry-run, uninstall-repo, or install-global), it silently heals
// legacy user-level installations only when legacy artifacts or hooks exist.
func RunWithProgram(argv0 string, args []string, stdout, stderr io.Writer) int {
	return NewApp(stdout, stderr).RunWithProgram(argv0, args)
}

// RunWithProgram executes the Maldrek CLI with argv0 and args on this App,
// honoring injected I/O streams and Env overrides.
func (a *App) RunWithProgram(argv0 string, args []string) int {
	parsed := parseLegacyInvocationArgs(args)
	if hooks.IsLegacyInvocation(argv0) {
		if parsed.shouldHeal {
			healOpts := hooks.LegacyHealOptions{
				HomeDir:  parsed.homeFlag,
				RepoRoot: resolveLegacyHealRepoRootPureFS(parsed, a.envMap()),
				Env:      a.envMap(),
			}
			if hooks.HasLegacyUserArtifacts(healOpts) || (healOpts.RepoRoot != "" && hooks.HasLegacyGitHooks(healOpts.RepoRoot)) {
				if _, err := hooks.HealLegacyUserInstallation(context.Background(), healOpts); err != nil && !parsed.asJSON && a.Stderr != nil {
					fmt.Fprintf(a.Stderr, "WARN  legacy-heal  %s\n", sanitizeStderrError(err.Error()))
				}
			}
		}
	}
	if parsed.shouldAutoMigrate && a.envLookup("MALDREK_NO_AUTO_MIGRATE") != "1" {
		autoRepoRoot := ""
		if parsed.sub != "sync" {
			autoRepoRoot = resolveAutoMigrateRepoRootPureFS(parsed, a.envMap())
		}
		config.AutoMigratePersonalConfigs(config.AutoMigrateOptions{
			ResolveOptions: a.resolveOpts(parsed.homeFlag),
			RepoRoot:       autoRepoRoot,
		})
	}
	return a.Execute(args)
}

type legacyInvocationArgs struct {
	sub               string
	shouldHeal        bool
	shouldAutoMigrate bool
	asJSON            bool
	homeFlag          string
	repoFlag          string
	positional        []string
}

func parseLegacyBoolFlag(tok string) (val bool, ok bool) {
	_, raw, hasEq := strings.Cut(tok, "=")
	if !hasEq {
		return true, true
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return b, true
}

func parseLegacyInvocationArgs(args []string) legacyInvocationArgs {
	var parsed legacyInvocationArgs
	sub := ""
	skip := false
	hasUninstall := false
	hasReadOnlyFlag := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			break
		}
		if tok == "-h" || tok == "--help" || tok == "-v" || tok == "--version" {
			skip = true
			continue
		}
		if tok == "--dry-run" || strings.HasPrefix(tok, "--dry-run=") {
			if b, ok := parseLegacyBoolFlag(tok); ok && b {
				skip = true
			}
			continue
		}
		if tok == "--check" || strings.HasPrefix(tok, "--check=") ||
			tok == "--detect" || strings.HasPrefix(tok, "--detect=") {
			if b, ok := parseLegacyBoolFlag(tok); ok && b {
				hasReadOnlyFlag = true
			}
			continue
		}
		if tok == "--uninstall" || strings.HasPrefix(tok, "--uninstall=") {
			if b, ok := parseLegacyBoolFlag(tok); ok && b {
				hasUninstall = true
			}
			continue
		}
		if tok == "--json" || strings.HasPrefix(tok, "--json=") {
			if b, ok := parseLegacyBoolFlag(tok); ok {
				parsed.asJSON = b
			}
			continue
		}
		if tok == "--home" && i+1 < len(args) {
			parsed.homeFlag = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(tok, "--home=") {
			parsed.homeFlag = strings.TrimPrefix(tok, "--home=")
			continue
		}
		if tok == "--repo" && i+1 < len(args) {
			parsed.repoFlag = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(tok, "--repo=") {
			parsed.repoFlag = strings.TrimPrefix(tok, "--repo=")
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") && hooks.IsStewardkitValueFlag(tok) && i+1 < len(args) {
				i++
			}
			continue
		}
		if sub == "" {
			sub = tok
			continue
		}
		parsed.positional = append(parsed.positional, tok)
	}
	parsed.sub = sub
	if !skip && !hasUninstall {
		switch sub {
		case "", "help", "completion", "uninstall-repo", "install-global":
			parsed.shouldHeal = false
		default:
			parsed.shouldHeal = true
		}
		if !hasReadOnlyFlag {
			switch sub {
			case "", "help", "completion", "uninstall-repo", "install-global", "user-config", "hooks":
				parsed.shouldAutoMigrate = false
			default:
				parsed.shouldAutoMigrate = true
			}
		}
	}
	return parsed
}

func resolveGitRepoRootPureFS(dir string, env map[string]string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if expanded, err := config.ExpandUserWithEnv(dir, env, ""); err == nil {
		dir = expanded
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	if root, err := config.FindRepoRootWithEnv(dir, env, ""); err == nil && root != "" {
		if dirs := gitutil.ResolveGitControlDirsPureFS(root); dirs.GitRoot != "" {
			return dirs.GitRoot
		}
	}
	return gitutil.ResolveGitControlDirsPureFS(dir).GitRoot
}

func resolveLegacyHealRepoRootPureFS(parsed legacyInvocationArgs, env map[string]string) string {
	if parsed.repoFlag != "" {
		return resolveGitRepoRootPureFS(parsed.repoFlag, env)
	}
	for _, tok := range parsed.positional {
		if root := resolveGitRepoRootPureFS(tok, env); root != "" {
			return root
		}
	}
	if parsed.homeFlag != "" {
		return ""
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return resolveGitRepoRootPureFS(wd, env)
	}
	return ""
}

func resolveProjectModeRootPureFS(dir string, env map[string]string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if expanded, err := config.ExpandUserWithEnv(dir, env, ""); err == nil {
		dir = expanded
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	root, err := config.FindRepoRootWithEnv(dir, env, "")
	if err != nil || root == "" {
		return ""
	}
	info, err := os.Lstat(filepath.Join(root, config.ConfigFilename))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return root
}

func resolveAutoMigrateRepoRootPureFS(parsed legacyInvocationArgs, env map[string]string) string {
	if parsed.repoFlag != "" {
		return resolveProjectModeRootPureFS(parsed.repoFlag, env)
	}
	for _, tok := range parsed.positional {
		if root := resolveProjectModeRootPureFS(tok, env); root != "" {
			return root
		}
	}
	if parsed.homeFlag != "" {
		return ""
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return resolveProjectModeRootPureFS(wd, env)
	}
	return ""
}

type exitError struct {
	code     int
	reported bool
	err      error
}

func (e *exitError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("exit status %d", e.code)
}

func (e *exitError) Unwrap() error {
	return e.err
}

// NewRootCommand builds the root Cobra command with all registered subcommands.
func (a *App) NewRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "maldrek",
		Short:         "Multi-harness workflow orchestration, sweep, and test-parity toolkit.",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("maldrek {{.Version}}\n")
	root.SetIn(a.stdinReader())
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)

	// Enable Cobra's built-in shell completion command (bash, zsh, fish, powershell).
	root.InitDefaultCompletionCmd()

	root.AddCommand(
		a.newInstallGlobalCommand(),
		a.newInitCommand(),
		a.newConfigCommand(),
		a.newUserConfigCommand(),
		a.newScaffoldCICommand(),
		a.newSyncCommand(),
		a.newUninstallRepoCommand(),
		a.newCheckTestsCommand(),
		a.newCheckBarCommand(),
		a.newNitsCommand(),
		a.newFindingsCommand(),
		a.newDoctorCommand(),
		a.newSweepPrepCommand(),
		a.newSweepStampCommand(),
		a.newSweepVerifyCommand(),
		a.newSkillsCommand(),
		a.newHooksCommand(),
		a.newSpecCommand(),
		a.newAuditCommand(),
		a.newWorkflowCommand(),
		a.newCleanCommand(),
	)
	return root
}

// multiValueFlagsBySubcommand lists CLI flags that mirror Python argparse's
// nargs="+" semantics (accepting 1+ consecutive space-separated values in
// addition to CSV and repeated-flag forms).
var multiValueFlagsBySubcommand = map[string]map[string]bool{
	"init": {
		"--harnesses":  true,
		"--test-roots": true,
	},
	"install-global": {
		"--harnesses": true,
	},
	"check-tests": {
		"--test-roots":   true,
		"--ignore-globs": true,
	},
}

func isOptionToken(tok string) bool {
	return strings.HasPrefix(tok, "-") && tok != "-"
}

// normalizeMultiValueFlags rewrites argparse nargs="+" flags (e.g.
// `--test-roots e2e tests`) into repeated `--flag val` pairs for pflag while
// preserving `--flag=val`, CSV values, repeated flags, single-value flags whose
// argument looks like a flag name, and the `--` end-of-flags separator.
// Matches argparse's greedy nargs="+" behavior and fails closed when a
// multi-value flag is given zero arguments.
func normalizeMultiValueFlags(root *cobra.Command, args []string) ([]string, error) {
	subIdx := -1
	subName := ""
	for i := 0; i < len(args); {
		tok := args[i]
		if !isOptionToken(tok) {
			subIdx = i
			subName = tok
			break
		}
		if tok == "--" {
			return args, nil
		}
		if tok == "-h" || tok == "--help" || tok == "-v" || tok == "--version" {
			return args[:i+1], nil
		}
		if strings.HasPrefix(tok, "--help=") || strings.HasPrefix(tok, "-h=") ||
			strings.HasPrefix(tok, "--version=") || strings.HasPrefix(tok, "-v=") {
			_, val, _ := strings.Cut(tok, "=")
			if b, err := strconv.ParseBool(val); err == nil && !b {
				return args, nil
			}
			return args[:i+1], nil
		}
		if strings.HasPrefix(tok, "--") {
			name, _, hasEq := strings.Cut(strings.TrimPrefix(tok, "--"), "=")
			f := root.PersistentFlags().Lookup(name)
			if f == nil {
				f = root.Flags().Lookup(name)
			}
			if f == nil {
				return args, nil
			}
			if f.NoOptDefVal == "" && !hasEq {
				i += 2
			} else {
				i++
			}
			continue
		}
		// Short flag(s): e.g. -x, -x=val, -xval, or bundled -ab.
		rest := strings.TrimPrefix(tok, "-")
		consumesNext := false
		for k := 0; k < len(rest); k++ {
			ch := rest[k : k+1]
			if ch == "h" || ch == "v" {
				if k+1 < len(rest) && rest[k+1] == '=' {
					if b, err := strconv.ParseBool(rest[k+2:]); err == nil && !b {
						return args, nil
					}
				}
				return args[:i+1], nil
			}
			f := root.PersistentFlags().ShorthandLookup(ch)
			if f == nil {
				f = root.Flags().ShorthandLookup(ch)
			}
			if f == nil {
				return args, nil
			}
			if f.NoOptDefVal == "" {
				if k == len(rest)-1 {
					consumesNext = true
				}
				break
			}
			if k+1 < len(rest) && rest[k+1] == '=' {
				break
			}
		}
		if consumesNext {
			i += 2
		} else {
			i++
		}
	}
	if subIdx < 0 {
		return args, nil
	}
	multiFlags := multiValueFlagsBySubcommand[subName]
	if len(multiFlags) == 0 {
		return args, nil
	}

	var subCmd *cobra.Command
	for _, c := range root.Commands() {
		if c.Name() == subName {
			subCmd = c
			break
		}
	}

	out := make([]string, 0, len(args)+4)
	out = append(out, args[:subIdx+1]...)

	for i := subIdx + 1; i < len(args); {
		tok := args[i]
		if tok == "--" {
			out = append(out, args[i:]...)
			break
		}
		if multiFlags[tok] {
			j := i + 1
			for j < len(args) && !isOptionToken(args[j]) {
				j++
			}
			if j == i+1 {
				return nil, fmt.Errorf("flag %s requires at least one argument", tok)
			}
			for k := i + 1; k < j; k++ {
				out = append(out, tok, args[k])
			}
			i = j
			continue
		}
		if subCmd != nil && strings.HasPrefix(tok, "--") && !strings.Contains(tok, "=") {
			if f := subCmd.Flags().Lookup(strings.TrimPrefix(tok, "--")); f != nil && f.Value.Type() != "bool" && i+1 < len(args) {
				out = append(out, tok, args[i+1])
				i += 2
				continue
			}
		}
		out = append(out, tok)
		i++
	}
	return out, nil
}

// Execute parses args and executes the matched command, returning the process exit code.
func (a *App) Execute(args []string) int {
	cmd := a.NewRootCommand()
	normArgs, err := normalizeMultiValueFlags(cmd, args)
	if err != nil {
		fmt.Fprintf(a.Stderr, "Error: %s\n", sanitizeStderrError(err.Error()))
		return 2
	}
	cmd.SetArgs(normArgs)

	if err := cmd.Execute(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if !ee.reported && ee.err != nil {
				fmt.Fprintf(a.Stderr, "Error: %s\n", sanitizeStderrError(ee.err.Error()))
			}
			return ee.code
		}
		fmt.Fprintf(a.Stderr, "Error: %s\n", sanitizeStderrError(err.Error()))
		return 2
	}
	return 0
}

var (
	// Linear-time RE2 patterns stripping ANSI/C1 escapes, line-break controls,
	// and disallowed control / Unicode bidi override characters.
	ansiEscapeRE = regexp.MustCompile(
		`(?:\x1b\[[0-?]*[ -/]*[@-~]` +
			`|\x{009b}[0-?]*[ -/]*[@-~]` +
			`|\x1b\][^\x07\x1b\x{009c}]*(?:\x07|\x1b\\|\x{009c})?` +
			`|\x{009d}[^\x07\x1b\x{009c}]*(?:\x07|\x1b\\|\x{009c})?` +
			`|(?:\x1b[PX^_]|[\x{0090}\x{0098}\x{009e}\x{009f}])[^\x1b\x{009c}]*(?:\x1b\\|\x{009c})?` +
			`|\x1b[@-Z\\-_]` +
			`|\x1b)`,
	)
	lineBreakCtrlRE  = regexp.MustCompile(`[\t\n\r\v\f\x{0085}\x{2028}\x{2029}]`)
	disallowedCtrlRE = regexp.MustCompile(
		`[\x00-\x08\x0e-\x1f\x7f-\x{0084}\x{0086}-\x{009f}\x{061c}\x{200e}\x{200f}\x{202a}-\x{202e}\x{2066}-\x{2069}]`,
	)
)

func sanitizeTerminalText(text string) string {
	cleaned := ansiEscapeRE.ReplaceAllString(text, "")
	cleaned = lineBreakCtrlRE.ReplaceAllString(cleaned, " ")
	cleaned = disallowedCtrlRE.ReplaceAllString(cleaned, "")
	return strings.Join(strings.Fields(cleaned), " ")
}

func sanitizeTerminalPath(p string) string {
	cleaned := ansiEscapeRE.ReplaceAllString(p, "")
	cleaned = lineBreakCtrlRE.ReplaceAllString(cleaned, " ")
	cleaned = disallowedCtrlRE.ReplaceAllString(cleaned, "")
	return cleaned
}

func sanitizeMultilineTerminalText(text string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, line := range lines {
		c := ansiEscapeRE.ReplaceAllString(line, "")
		c = lineBreakCtrlRE.ReplaceAllString(c, " ")
		c = disallowedCtrlRE.ReplaceAllString(c, "")
		lines[i] = c
	}
	return strings.Join(lines, "\n")
}

func emitJSON(w io.Writer, payload any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func sanitizeStderrError(msg string) string {
	return prescreens.SanitizeSubprocessErrorText(
		sanitizeTerminalText(
			prescreens.SanitizeSubprocessErrorText(msg),
		),
	)
}

func sanitizeJSONError(msg string) string {
	return prescreens.SanitizeSubprocessErrorText(
		sanitizeMultilineTerminalText(
			prescreens.SanitizeSubprocessErrorText(msg),
		),
	)
}

func (a *App) emitError(command string, err error, asJSON bool) error {
	if asJSON {
		_ = emitJSON(a.Stdout, map[string]any{
			"ok":    false,
			"error": sanitizeJSONError(err.Error()),
		})
	} else {
		fmt.Fprintf(a.Stderr, "FAIL  %s  %s\n", command, sanitizeStderrError(err.Error()))
	}
	return &exitError{code: 1, reported: true, err: err}
}

func (a *App) emitUsageError(command string, err error, asJSON bool) error {
	if asJSON {
		_ = emitJSON(a.Stdout, map[string]any{
			"ok":    false,
			"error": sanitizeJSONError(err.Error()),
		})
	} else {
		fmt.Fprintf(a.Stderr, "Error: %s\n", sanitizeStderrError(err.Error()))
	}
	return &exitError{code: 2, reported: true, err: err}
}

func statusExitError(ok bool) error {
	if !ok {
		return &exitError{code: 1, reported: true}
	}
	return nil
}

func (a *App) emitCommandJSON(command string, payload any) error {
	if err := emitJSON(a.Stdout, payload); err != nil {
		return a.emitError(command, err, false)
	}
	return nil
}

func (a *App) emitCommandJSONStatus(command string, payload any, ok bool) error {
	if err := a.emitCommandJSON(command, payload); err != nil {
		return err
	}
	return statusExitError(ok)
}

func redactedCheckRows(list []checks.CheckResult, extraCap int) [][3]string {
	rows := make([][3]string, 0, len(list)+extraCap)
	for _, c := range list {
		rows = append(rows, [3]string{c.Status, c.Name, prescreens.RedactSecretsInText(c.Detail)})
	}
	return rows
}

func newParentCommand(use, short string, subcommands ...*cobra.Command) *cobra.Command {
	names := make([]string, 0, len(subcommands))
	for _, sub := range subcommands {
		names = append(names, sub.Name())
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return fmt.Errorf("missing subcommand for %s (available: %s)", use, strings.Join(names, ", "))
		},
	}
	cmd.AddCommand(subcommands...)
	return cmd
}

func sanitizeTableCell(text string) string {
	// Redact before terminal sanitization to catch multiline PEM blocks, and
	// again after stripping ANSI/BiDi controls so split tokens cannot reassemble.
	return prescreens.RedactSecretsInText(sanitizeTerminalText(prescreens.RedactSecretsInText(text)))
}

func printTable(w io.Writer, rows [][3]string) {
	if len(rows) == 0 {
		return
	}
	sanitized := make([][3]string, len(rows))
	col1, col2 := 0, 0
	for i, r := range rows {
		s0 := sanitizeTableCell(r[0])
		s1 := sanitizeTableCell(r[1])
		s2 := sanitizeTableCell(r[2])
		sanitized[i] = [3]string{s0, s1, s2}
		if n := utf8.RuneCountInString(s0); n > col1 {
			col1 = n
		}
		if n := utf8.RuneCountInString(s1); n > col2 {
			col2 = n
		}
	}
	for _, r := range sanitized {
		pad1 := strings.Repeat(" ", col1-utf8.RuneCountInString(r[0]))
		pad2 := strings.Repeat(" ", col2-utf8.RuneCountInString(r[1]))
		fmt.Fprintf(w, "%s%s  %s%s  %s\n", r[0], pad1, r[1], pad2, r[2])
	}
}

func formatJSONStringList(vals []string) string {
	if len(vals) == 0 {
		return "[]"
	}
	parts := make([]string, len(vals))
	for i, s := range vals {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s)
		parts[i] = strings.TrimSuffix(buf.String(), "\n")
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func flattenCSV(values []string) []string {
	out := make([]string, 0, len(values))
	for _, item := range values {
		for _, part := range strings.Split(item, ",") {
			if cleaned := strings.TrimSpace(part); cleaned != "" {
				out = append(out, cleaned)
			}
		}
	}
	return out
}

func formatConfigValue(v any) string {
	switch val := v.(type) {
	case bool:
		if val {
			return "true"
		}
		return "false"
	case float64:
		return config.FormatFloat(val)
	case []string:
		return formatJSONStringList(val)
	case string:
		if val == "" {
			return `""`
		}
		return val
	case map[string]config.HarnessTierMap:
		return formatTierMapValue(val)
	case config.HarnessTierMap:
		return formatHarnessTierMapValue(val)
	default:
		return fmt.Sprintf("%v", val)
	}
}

func formatHarnessTierMapValue(hm config.HarnessTierMap) string {
	var parts []string
	for _, tier := range config.ValidModelTiers {
		if models := hm.TierModels(tier); len(models) > 0 {
			parts = append(parts, fmt.Sprintf("%s=%s", tier, formatJSONStringList(models)))
		}
	}
	if len(hm.Domains) > 0 {
		doms := make([]string, 0, len(hm.Domains))
		for d := range hm.Domains {
			doms = append(doms, d)
		}
		slices.Sort(doms)
		for _, d := range doms {
			parts = append(parts, fmt.Sprintf("domains.%s=%s", d, formatJSONStringList(hm.Domains[d])))
		}
	}
	if len(parts) == 0 {
		return "{}"
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func formatTierMapValue(tm map[string]config.HarnessTierMap) string {
	if len(tm) == 0 {
		return "{}"
	}
	harnesses := make([]string, 0, len(tm))
	for h := range tm {
		if !tm[h].IsEmpty() {
			harnesses = append(harnesses, h)
		}
	}
	if len(harnesses) == 0 {
		return "{}"
	}
	slices.Sort(harnesses)
	parts := make([]string, 0, len(harnesses))
	for _, h := range harnesses {
		parts = append(parts, fmt.Sprintf("%s=%s", h, formatHarnessTierMapValue(tm[h])))
	}
	return "{" + strings.Join(parts, "; ") + "}"
}

func resolveRepoArg(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return "."
}

func (a *App) resolveRepoRoot(args []string) (string, error) {
	expandedRepo, err := config.ExpandUserWithEnv(resolveRepoArg(args), a.envMap(), "")
	if err != nil {
		return "", err
	}
	return config.FindRepoRootWithEnv(expandedRepo, a.envMap(), "")
}

func (a *App) resolveRepoArgAndHome(args []string, homeFlag string) (repoArg, homeDir string, err error) {
	homeDir, err = a.resolveHomeFlag(homeFlag)
	if err != nil {
		return "", "", err
	}
	rawRepo := resolveRepoArg(args)
	expandedRepo, err := config.ExpandUserWithEnv(rawRepo, a.envMap(), "")
	if err != nil {
		return "", "", err
	}
	return expandedRepo, homeDir, nil
}

func (a *App) resolveHomeAndRepoFromArg(repoArg, homeFlag string) (homeDir, repo string, err error) {
	homeDir, err = a.resolveHomeFlag(homeFlag)
	if err != nil {
		return "", "", err
	}
	expandedRepo, err := config.ExpandUserWithEnv(repoArg, a.envMap(), "")
	if err != nil {
		return "", "", err
	}
	repo, err = config.FindRepoRootWithEnv(expandedRepo, a.envMap(), "")
	if err != nil {
		return "", "", err
	}
	return homeDir, repo, nil
}

func (a *App) resolveHomeAndRepo(args []string, homeFlag string) (homeDir, repo string, err error) {
	return a.resolveHomeAndRepoFromArg(resolveRepoArg(args), homeFlag)
}

type homeJSONFlags struct {
	home   string
	asJSON bool
}

func (f *homeJSONFlags) bind(flags *pflag.FlagSet, jsonUsage string) {
	flags.StringVar(&f.home, "home", "", "Override user home directory.")
	flags.BoolVar(&f.asJSON, "json", false, jsonUsage)
}

func bindDryRunFlag(flags *pflag.FlagSet, dst *bool, usage string) {
	if usage == "" {
		usage = "Preview without writing."
	}
	flags.BoolVar(dst, "dry-run", false, usage)
}

type dryRunJSONFlags struct {
	dryRun bool
	asJSON bool
}

func (f *dryRunJSONFlags) bind(flags *pflag.FlagSet, dryRunUsage, jsonUsage string) {
	bindDryRunFlag(flags, &f.dryRun, dryRunUsage)
	flags.BoolVar(&f.asJSON, "json", false, jsonUsage)
}

type dryRunHomeJSONFlags struct {
	dryRun bool
	homeJSONFlags
}

func (f *dryRunHomeJSONFlags) bind(flags *pflag.FlagSet, dryRunUsage, jsonUsage string) {
	bindDryRunFlag(flags, &f.dryRun, dryRunUsage)
	f.homeJSONFlags.bind(flags, jsonUsage)
}

func (a *App) newRepoCommand(
	use, short, errName string,
	asJSON *bool,
	run func(cmd *cobra.Command, repo string) error,
) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := a.resolveRepoRoot(args)
			if err != nil {
				return a.emitError(errName, err, *asJSON)
			}
			return run(cmd, repo)
		},
	}
}

func (a *App) newResolvedPairCommand(
	use, short, errName string,
	common *homeJSONFlags,
	resolve func(args []string, homeFlag string) (string, string, error),
	run func(cmd *cobra.Command, first, second string) error,
) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			first, second, err := resolve(args, common.home)
			if err != nil {
				return a.emitError(errName, err, common.asJSON)
			}
			return run(cmd, first, second)
		},
	}
}

func (a *App) newRepoHomeCommand(
	use, short, errName string,
	common *homeJSONFlags,
	run func(cmd *cobra.Command, homeDir, repo string) error,
) *cobra.Command {
	return a.newResolvedPairCommand(use, short, errName, common, a.resolveHomeAndRepo, run)
}

func (a *App) newRepoArgHomeCommand(
	use, short, errName string,
	common *homeJSONFlags,
	run func(cmd *cobra.Command, repoArg, homeDir string) error,
) *cobra.Command {
	return a.newResolvedPairCommand(use, short, errName, common, a.resolveRepoArgAndHome, run)
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func applyChangedFlag[T any](flags *pflag.FlagSet, name string, val T, dst **T) {
	if flags.Changed(name) {
		v := val
		*dst = &v
	}
}

func applyChangedInvertedBool(flags *pflag.FlagSet, name string, val bool, dst **bool) {
	applyChangedFlag(flags, name, !val, dst)
}

func applyChangedBoolPair(flags *pflag.FlagSet, posName string, posVal bool, negName string, negVal bool, dst **bool) {
	if flags.Changed(posName) {
		v := posVal
		*dst = &v
	} else if flags.Changed(negName) {
		v := !negVal
		*dst = &v
	}
}
