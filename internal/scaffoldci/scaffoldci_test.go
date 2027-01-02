package scaffoldci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/config"
	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
	"github.com/mitchell-abbott/maldrek/v3/internal/version"
)

var (
	pinnedSHAUsesRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}(?:\s+#.*)?$`)
	forbiddenLegacyRE = regexp.MustCompile(`(?i)\b(uv|uvx|setup-uv|python|python3|pip|pip3)\b`)
)

func mustWriteProjectConfig(t *testing.T, repoRoot string, cfg *config.Config) {
	t.Helper()
	if err := os.MkdirAll(repoRoot, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", repoRoot, err)
	}
	if _, err := config.WriteConfig(repoRoot, cfg, false); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func mustDefaultConfigForProfile(t *testing.T, profile string) *config.Config {
	t.Helper()
	cfg, err := config.DefaultConfigForProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func assertWorkflowMatchesLines(t *testing.T, label, got string, wantLines []string) {
	t.Helper()
	want := strings.Join(wantLines, "\n") + "\n"
	if got != want {
		t.Fatalf("%s mismatch:\ngot:\n%s\nwant:\n%s", label, got, want)
	}
}

func extractUsesValues(wf string) []string {
	var vals []string
	for _, line := range strings.Split(wf, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "uses:") {
			vals = append(vals, strings.TrimSpace(strings.TrimPrefix(trimmed, "uses:")))
		}
	}
	return vals
}

type runBlock struct {
	multiline bool
	script    string
}

var runLineRE = regexp.MustCompile(`^(\s*)run:\s*(.*)$`)

func extractRunBlocks(wf string) []runBlock {
	var blocks []runBlock
	lines := strings.Split(wf, "\n")
	for i := 0; i < len(lines); {
		m := runLineRE.FindStringSubmatch(lines[i])
		if m == nil {
			i++
			continue
		}
		baseIndent := len(m[1])
		rest := strings.TrimSpace(m[2])
		if rest == "|" || rest == "|-" || rest == "|+" {
			i++
			var body []string
			bodyIndent := -1
			for i < len(lines) {
				nxt := lines[i]
				if strings.TrimSpace(nxt) == "" {
					body = append(body, "")
					i++
					continue
				}
				curIndent := len(nxt) - len(strings.TrimLeft(nxt, " "))
				if curIndent <= baseIndent {
					break
				}
				if bodyIndent < 0 {
					bodyIndent = curIndent
				}
				if len(nxt) >= bodyIndent {
					body = append(body, nxt[bodyIndent:])
				} else {
					body = append(body, strings.TrimLeft(nxt, " "))
				}
				i++
			}
			blocks = append(blocks, runBlock{multiline: true, script: strings.Join(body, "\n") + "\n"})
		} else {
			blocks = append(blocks, runBlock{multiline: false, script: rest})
			i++
		}
	}
	return blocks
}

func assertWorkflowHardened(t *testing.T, wf string) {
	t.Helper()
	usesVals := extractUsesValues(wf)
	if len(usesVals) < 1 {
		t.Fatalf("expected >= 1 uses: entries, got %v", usesVals)
	}
	for _, u := range usesVals {
		if !pinnedSHAUsesRE.MatchString(u) {
			t.Errorf("unpinned uses: %q", u)
		}
	}
	if !strings.Contains(wf, "persist-credentials: false") {
		t.Error("missing persist-credentials: false")
	}
	if m := forbiddenLegacyRE.FindString(wf); m != "" {
		t.Errorf("workflow contains forbidden legacy Python/uv token %q", m)
	}
	for _, want := range []string{
		"curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2",
		"curl -fsSLI --proto '=https' --proto-redir '=https' --tlsv1.2",
		"--connect-timeout 15",
		"--max-time 30",
		"--max-time 120",
		"--retry 3 --retry-delay 2",
		"https://api.github.com/repos/${REPO}/releases/latest",
		"https://github.com/${REPO}/releases/latest",
		`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`,
		"checksums.txt",
		"sha256sum",
		"--no-same-owner --no-same-permissions",
		MaldrekRunnerBin,
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("hardened Go-binary workflow missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"| head",
		"print; exit",
	} {
		if strings.Contains(wf, forbidden) {
			t.Errorf("hardened workflow contains SIGPIPE-prone early-exit pipe %q", forbidden)
		}
	}

	blocks := extractRunBlocks(wf)
	if len(blocks) == 0 {
		t.Fatal("expected at least one run: step")
	}
	bashBin, _ := exec.LookPath("bash")
	for _, b := range blocks {
		if strings.Contains(b.script, "${{") {
			t.Errorf("expression interpolation inside run: %q", b.script)
		}
		if b.multiline && bashBin != "" {
			cmd := exec.Command(bashBin, "-n")
			cmd.Stdin = strings.NewReader(b.script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("bash -n failed: %v\n%s", err, string(out))
			}
		}
	}
}

func strPtr(s string) *string { return &s }

func TestScaffoldCIDefaultWorkflowSecurityAndExactStructure(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	// 1. Strict profile with custom default_branch "release/next"
	strictCfg := mustDefaultConfigForProfile(t, "strict")
	strictCfg.Harnesses = []string{"claude"}
	strictCfg.Git.DefaultBranch = "release/next"

	strictRepo := filepath.Join(tmp, "strict_repo")
	mustWriteProjectConfig(t, strictRepo, strictCfg)

	strictRep, err := ScaffoldCI(context.Background(), strictRepo, Options{})
	if err != nil {
		t.Fatalf("ScaffoldCI(strict) failed: %v", err)
	}
	if !strictRep.OK || strictRep.BaseBranch != "release/next" || len(strictRep.Actions) != 1 {
		t.Fatalf("unexpected strict report: %+v", strictRep)
	}
	if strictRep.Actions[0].RelPath != CIWorkflowRel || strictRep.Actions[0].Status != "created" {
		t.Fatalf("unexpected strict action: %+v", strictRep.Actions[0])
	}

	strictBytes, err := os.ReadFile(filepath.Join(strictRepo, CIWorkflowRel))
	if err != nil {
		t.Fatal(err)
	}
	strictText := string(strictBytes)
	assertWorkflowHardened(t, strictText)

	wantStrictLines := []string{
		"name: Maldrek Checks",
		"",
		"on:",
		"  push:",
		`    branches: ["release/next"]`,
		"  pull_request:",
		`    branches: ["release/next"]`,
		"  workflow_dispatch:",
		"",
		"permissions:",
		"  contents: read",
		"",
		"concurrency:",
		"  group: maldrek-ci-${{ github.event.pull_request.number || github.ref }}",
		"  cancel-in-progress: ${{ github.ref != 'refs/heads/release/next' }}",
		"",
		"jobs:",
		"  maldrek:",
		"    runs-on: ubuntu-latest",
		"    timeout-minutes: 10",
		"    steps:",
		"      - name: Checkout repository",
		"        uses: " + PinnedCheckoutAction,
		"        with:",
		"          persist-credentials: false",
		"",
	}
	wantStrictLines = append(wantStrictLines, renderInstallMaldrekStep("")...)
	wantStrictLines = append(wantStrictLines,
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
		"",
		"      - name: Check test-doc parity",
		"        shell: bash",
		"        run: |",
		"          "+MaldrekRunnerBin+" check-tests --json",
	)
	assertWorkflowMatchesLines(t, "strict CI workflow", strictText, wantStrictLines)

	// 2. Standard profile: require_tests_doc_parity=false, check_doc_readers=true -> --doc-readers-only
	stdCfg := mustDefaultConfigForProfile(t, "standard")
	stdCfg.Harnesses = []string{"claude"}
	stdRepo := filepath.Join(tmp, "standard_repo")
	mustWriteProjectConfig(t, stdRepo, stdCfg)

	stdRep, err := ScaffoldCI(context.Background(), stdRepo, Options{})
	if err != nil {
		t.Fatalf("ScaffoldCI(standard) failed: %v", err)
	}
	if !stdRep.OK || stdRep.BaseBranch != "main" {
		t.Fatalf("unexpected standard report: %+v", stdRep)
	}
	stdBytes, err := os.ReadFile(filepath.Join(stdRepo, CIWorkflowRel))
	if err != nil {
		t.Fatal(err)
	}
	stdText := string(stdBytes)
	assertWorkflowHardened(t, stdText)
	if !strings.Contains(stdText, MaldrekRunnerBin+" check-tests --doc-readers-only --json") {
		t.Fatalf("expected --doc-readers-only step in standard workflow:\n%s", stdText)
	}
	if strings.Contains(stdText, MaldrekRunnerBin+" check-tests --json") {
		t.Fatalf("unexpected full check-tests step in standard workflow:\n%s", stdText)
	}
}

func TestScaffoldCIWithCheckBarAndSyncNits(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfg := mustDefaultConfigForProfile(t, "standard")
	cfg.Harnesses = []string{"claude"}

	repo := filepath.Join(tmp, "full_opts_repo")
	mustWriteProjectConfig(t, repo, cfg)

	rep, err := ScaffoldCI(context.Background(), repo, Options{
		WithCheckBar: true,
		BaseBranch:   strPtr("release/v2"),
	})
	if err != nil {
		t.Fatalf("ScaffoldCI failed: %v", err)
	}
	if !rep.OK || rep.BaseBranch != "release/v2" || len(rep.Actions) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.Actions[0].RelPath != CIWorkflowRel {
		t.Fatalf("unexpected action paths: %+v", rep.Actions)
	}

	ciBytes, err := os.ReadFile(filepath.Join(repo, CIWorkflowRel))
	if err != nil {
		t.Fatal(err)
	}
	ciText := string(ciBytes)
	assertWorkflowHardened(t, ciText)
	for _, want := range []string{
		"fetch-depth: 0",
		"PR_BASE_REF: ${{ github.event.pull_request.base.ref }}",
		`DEFAULT_BASE_REF: "release/v2"`,
		`BASE_BRANCH="${PR_BASE_REF:-$DEFAULT_BASE_REF}"`,
		MaldrekRunnerBin + ` check-bar --base "origin/${BASE_BRANCH}" --json`,
	} {
		if !strings.Contains(ciText, want) {
			t.Errorf("CI workflow missing %q", want)
		}
	}
	if strings.Contains(ciText, "--doc-readers-only") {
		t.Error("CI workflow must not duplicate --doc-readers-only when withCheckBar is true and parity is false")
	}
}

func TestScaffoldCIIdempotencyDryRunForceAndJSONSchema(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfg, err := config.DefaultConfigForProfile("standard")
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(tmp, "idem_repo")
	mustWriteProjectConfig(t, repo, cfg)

	// 1. Dry-run creates no files or directories
	dry, err := ScaffoldCI(context.Background(), repo, Options{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !dry.DryRun || len(dry.Actions) != 1 || dry.Actions[0].Status != "created" {
		t.Fatalf("unexpected dry-run report: %+v", dry)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".github", "workflows")); err == nil {
		t.Fatal("dry-run must not create .github/workflows")
	}

	// 2. Dry-run on non-existent repo with explicit Config succeeds without creating repo
	nonExistent := filepath.Join(tmp, "brand_new_dry_repo")
	dryNew, err := ScaffoldCI(context.Background(), nonExistent, Options{DryRun: true, Config: cfg})
	if err != nil {
		t.Fatalf("dry-run on non-existent repo with Config failed: %v", err)
	}
	if len(dryNew.Actions) != 1 || dryNew.Actions[0].Status != "created" {
		t.Fatalf("unexpected dry-run new repo report: %+v", dryNew)
	}
	if _, err := os.Lstat(nonExistent); err == nil {
		t.Fatal("dry-run must not create non-existent repo")
	}

	// 3. First real run creates workflow
	first, err := ScaffoldCI(context.Background(), repo, Options{})
	if err != nil {
		t.Fatalf("first real run failed: %v", err)
	}
	if first.Actions[0].Status != "created" {
		t.Fatalf("unexpected first run actions: %+v", first.Actions)
	}
	ciPath := filepath.Join(repo, CIWorkflowRel)
	origCI, err := os.ReadFile(ciPath)
	if err != nil {
		t.Fatal(err)
	}

	// 4. Second run is idempotent -> unchanged
	second, err := ScaffoldCI(context.Background(), repo, Options{})
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	for _, a := range second.Actions {
		if a.Status != "unchanged" || a.Detail != "up to date" {
			t.Fatalf("expected unchanged/up to date, got %+v", a)
		}
	}

	// 5. Windows CRLF checkout of unmodified workflow is recognized as unchanged (never skipped)
	crlfBytes := bytes.ReplaceAll(origCI, []byte("\n"), []byte("\r\n"))
	if err := os.WriteFile(ciPath, crlfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	crlfRep, err := ScaffoldCI(context.Background(), repo, Options{})
	if err != nil {
		t.Fatalf("CRLF run failed: %v", err)
	}
	if crlfRep.Actions[0].Status != "unchanged" {
		t.Fatalf("expected CRLF unchanged, got %+v", crlfRep.Actions)
	}
	afterCRLF, _ := os.ReadFile(ciPath)
	if !bytes.Equal(afterCRLF, crlfBytes) {
		t.Fatal("unchanged CRLF file must not be rewritten")
	}

	// 6. Custom user edit without --force -> skipped without overwriting
	customContent := []byte("# user customized workflow\n")
	if err := os.WriteFile(ciPath, customContent, 0o644); err != nil {
		t.Fatal(err)
	}
	skipped, err := ScaffoldCI(context.Background(), repo, Options{})
	if err != nil {
		t.Fatalf("skip run failed: %v", err)
	}
	if skipped.Actions[0].Status != "skipped" || !strings.Contains(skipped.Actions[0].Detail, "force") {
		t.Fatalf("unexpected skip actions: %+v", skipped.Actions)
	}
	if got, _ := os.ReadFile(ciPath); !bytes.Equal(got, customContent) {
		t.Fatal("skipped file must not be modified")
	}

	// 7. Dry-run with --force reports updated without modifying file
	dryForce, err := ScaffoldCI(context.Background(), repo, Options{Force: true, DryRun: true})
	if err != nil {
		t.Fatalf("dry-force run failed: %v", err)
	}
	if dryForce.Actions[0].Status != "updated" {
		t.Fatalf("expected updated under dry-force, got %+v", dryForce.Actions[0])
	}
	if got, _ := os.ReadFile(ciPath); !bytes.Equal(got, customContent) {
		t.Fatal("dry-run --force must not modify file")
	}

	// 8. Real run with --force overwrites cleanly
	forced, err := ScaffoldCI(context.Background(), repo, Options{Force: true})
	if err != nil {
		t.Fatalf("forced run failed: %v", err)
	}
	if forced.Actions[0].Status != "updated" || forced.Actions[0].Detail != "overwritten via --force" {
		t.Fatalf("unexpected forced actions: %+v", forced.Actions)
	}
	if got, _ := os.ReadFile(ciPath); !bytes.Equal(got, origCI) {
		t.Fatal("--force must restore canonical workflow content")
	}

	// 9. Exact JSON schema parity with `maldrek scaffold-ci --json`
	rawJSON, err := json.Marshal(forced)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	wantTopKeys := []string{"ok", "repo", "base_branch", "dry_run", "force", "check", "drifted", "actions"}
	if len(decoded) != len(wantTopKeys) {
		t.Fatalf("top-level JSON keys mismatch: got %v", decoded)
	}
	for _, k := range wantTopKeys {
		if _, ok := decoded[k]; !ok {
			t.Errorf("missing JSON key %q", k)
		}
	}
	actionsAny, ok := decoded["actions"].([]any)
	if !ok || len(actionsAny) != 1 {
		t.Fatalf("unexpected actions JSON: %v", decoded["actions"])
	}
	firstAct, ok := actionsAny[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected action object: %v", actionsAny[0])
	}
	for _, ak := range []string{"path", "action", "byte_size", "detail"} {
		if _, ok := firstAct[ak]; !ok {
			t.Errorf("missing action JSON key %q", ak)
		}
	}
	if firstAct["path"] != CIWorkflowRel || firstAct["action"] != "updated" {
		t.Fatalf("unexpected first action JSON: %v", firstAct)
	}

	// 10. CMD-09: --pin-version validation, rendering, extraction, and --check drift verification.
	t.Run("pin_version_and_check_drift_mode", func(t *testing.T) {
		ctx := context.Background()
		curWant := "v" + strings.TrimPrefix(strings.TrimSpace(version.Version), "v")
		for _, tc := range []struct {
			raw  string
			want string
		}{
			{"", ""},
			{"current", curWant},
			{"CURRENT", curWant},
			{"v1.2.1", "v1.2.1"},
			{"1.2.1", "v1.2.1"},
			{"v0.9.0", "v0.9.0"},
		} {
			got, verr := ValidatePinVersion(tc.raw)
			if verr != nil || got != tc.want {
				t.Errorf("ValidatePinVersion(%q) = (%q, %v), want (%q, nil)", tc.raw, got, verr, tc.want)
			}
		}

		for _, bad := range []string{
			" v1.2.1",
			"v1.2.1 ",
			"v1.2.1-rc.1",
			"v1.2.1; rm -rf /",
			"$(whoami)",
			"v01.2.3",
			"-v1.2.1",
			"v1.2.1\x00",
			"latest",
		} {
			if got, verr := ValidatePinVersion(bad); verr == nil {
				t.Errorf("ValidatePinVersion(%q) unexpectedly succeeded with %q", bad, got)
			}
		}

		// Fail-closed flag conflicts: --check cannot combine with --force or --dry-run.
		pinRepo := t.TempDir()
		mustWriteProjectConfig(t, pinRepo, cfg)
		if _, cerr := ScaffoldCI(ctx, pinRepo, Options{Check: true, Force: true}); cerr == nil {
			t.Errorf("expected error combining Check with Force")
		}
		if _, cerr := ScaffoldCI(ctx, pinRepo, Options{Check: true, DryRun: true}); cerr == nil {
			t.Errorf("expected error combining Check with DryRun")
		}

		// --check on repo without workflows: strictly read-only (does NOT create .github/), reports missing + OK=false.
		missRep, err := ScaffoldCI(ctx, pinRepo, Options{Check: true, PinVersion: "v1.2.1"})
		if err != nil {
			t.Fatalf("ScaffoldCI --check missing failed: %v", err)
		}
		if missRep.OK || !missRep.Check || missRep.PinnedVersion != "v1.2.1" || len(missRep.Drifted) != 1 || missRep.Drifted[0] != CIWorkflowRel {
			t.Errorf("unexpected missing check report: %+v", missRep)
		}
		if len(missRep.Actions) != 1 || missRep.Actions[0].Status != "missing" {
			t.Errorf("expected missing action, got %+v", missRep.Actions)
		}
		if _, statErr := os.Stat(filepath.Join(pinRepo, ".github")); !os.IsNotExist(statErr) {
			t.Errorf("--check must not create .github directory (err=%v)", statErr)
		}

		// Scaffold pinned workflow (--pin-version current), verify pinned TAG & no /releases/latest curl.
		genRep, err := ScaffoldCI(ctx, pinRepo, Options{WithCheckBar: true, PinVersion: "current"})
		if err != nil {
			t.Fatalf("ScaffoldCI pinned current failed: %v", err)
		}
		if !genRep.OK || genRep.PinnedVersion != curWant {
			t.Fatalf("unexpected pinned report: %+v", genRep)
		}
		ciRaw, err := os.ReadFile(filepath.Join(pinRepo, filepath.FromSlash(CIWorkflowRel)))
		if err != nil {
			t.Fatalf("read generated CI workflow: %v", err)
		}
		ciText := string(ciRaw)
		if !strings.Contains(ciText, `TAG="${MALDREK_VERSION:-`+curWant+`}"`) {
			t.Errorf("pinned workflow missing expected TAG line for %s", curWant)
		}
		if strings.Contains(ciText, "/releases/latest") {
			t.Errorf("pinned workflow should skip /releases/latest curl calls")
		}
		if gotPin := ExtractPinnedVersionFromWorkflow(ciText); gotPin != curWant {
			t.Errorf("ExtractPinnedVersionFromWorkflow(LF CI) = %q, want %q", gotPin, curWant)
		}
		if gotPin := ExtractPinnedVersionFromWorkflow(strings.ReplaceAll(ciText, "\n", "\r\n")); gotPin != curWant {
			t.Errorf("ExtractPinnedVersionFromWorkflow(CRLF CI) = %q, want %q", gotPin, curWant)
		}
		for _, negative := range []string{
			"",
			"TAG=\"${MALDREK_VERSION:-latest}\"\r\n",
			"TAG=\"${MALDREK_VERSION:-v01.2.3}\"\r\n",
			"TAG=\"${MALDREK_VERSION:-1.2.3}\"\n",
			"TAG=\"${MALDREK_VERSION:-v1.2.3}\" # trailing comment\r\n",
		} {
			if gotPin := ExtractPinnedVersionFromWorkflow(negative); gotPin != "" {
				t.Errorf("ExtractPinnedVersionFromWorkflow(%q) = %q, want empty", negative, gotPin)
			}
		}

		// --check returns OK=true when up to date.
		okRep, err := ScaffoldCI(ctx, pinRepo, Options{WithCheckBar: true, PinVersion: "current", Check: true})
		if err != nil {
			t.Fatalf("ScaffoldCI --check up-to-date failed: %v", err)
		}
		if !okRep.OK || len(okRep.Drifted) != 0 || len(okRep.Actions) != 1 {
			t.Errorf("expected OK=true 1 up_to_date action, got %+v", okRep)
		}

		// CRLF checkout on disk must NOT cause false drift under --check.
		crlfCI := strings.ReplaceAll(ciText, "\n", "\r\n")
		if err := os.WriteFile(filepath.Join(pinRepo, filepath.FromSlash(CIWorkflowRel)), []byte(crlfCI), 0o644); err != nil {
			t.Fatal(err)
		}
		crlfRep, err := ScaffoldCI(ctx, pinRepo, Options{WithCheckBar: true, PinVersion: "current", Check: true})
		if err != nil || !crlfRep.OK {
			t.Errorf("CRLF checkout caused false drift: rep=%+v err=%v", crlfRep, err)
		}

		// Drift detection: mutating workflow flips --check to OK=false with status=drifted
		// and preserves active scaffold-ci flags in the resync remediation command (W5B-R1-8).
		if err := os.WriteFile(filepath.Join(pinRepo, filepath.FromSlash(CIWorkflowRel)), []byte(ciText+"# drift\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		driftRep, err := ScaffoldCI(ctx, pinRepo, Options{WithCheckBar: true, PinVersion: "current", Check: true})
		if err != nil {
			t.Fatalf("ScaffoldCI --check drifted failed: %v", err)
		}
		if driftRep.OK || len(driftRep.Drifted) != 1 || driftRep.Drifted[0] != CIWorkflowRel {
			t.Errorf("expected drift on CIWorkflowRel, got %+v", driftRep)
		}
		wantResync := FormatResyncCommand(true, "main", "main", curWant)
		if driftRep.Actions[0].Status != "drifted" || !strings.Contains(driftRep.Actions[0].Detail, wantResync) {
			t.Errorf("expected status=drifted mentioning %q, got %+v", wantResync, driftRep.Actions[0])
		}
		if gotFmt := FormatResyncCommand(true, "release/next", "main", "v1.2.1"); gotFmt != "maldrek scaffold-ci --with-check-bar --base-branch release/next --pin-version v1.2.1 --force" {
			t.Errorf("FormatResyncCommand = %q", gotFmt)
		}
		if gotBase := FormatResyncCommand(false, "main", "main", ""); gotBase != "maldrek scaffold-ci --force" {
			t.Errorf("FormatResyncCommand(default) = %q", gotBase)
		}
	})
}

func TestValidateWorkflowBranchAndNitsDir(t *testing.T) {
	t.Parallel()
	badBranches := []string{
		"",
		"   ",
		"-leading-dash",
		"main branch",
		"main\ninjected: true",
		`main"`,
		"main'",
		"${{ github.ref }}",
		"release/..evil",
		"release//double",
		"/leading-slash",
		"trailing-slash/",
		".hidden",
		"release/.hidden",
		"trailing-dot.",
		"main.lock",
		"a.lock/b",
		"main@{0}",
	}
	var scErr *ScaffoldCIError
	for _, bad := range badBranches {
		if _, err := ValidateWorkflowBranch(bad); !errors.As(err, &scErr) {
			t.Errorf("ValidateWorkflowBranch(%q) should fail with ScaffoldCIError, got %v", bad, err)
		}
	}
	for _, okBranch := range []string{"main", "release/next", "release/v1.2_rc-1"} {
		got, err := ValidateWorkflowBranch(okBranch)
		if err != nil || got != okBranch {
			t.Errorf("ValidateWorkflowBranch(%q) = (%q, %v)", okBranch, got, err)
		}
	}
}

func TestScaffoldCIProjectModeSymlinksNonRegularAndOversized(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	var scErr *ScaffoldCIError

	// 1. Global Mode (no .maldrek.toml) fails closed without touching disk
	globalRepo := filepath.Join(tmp, "global_only")
	if err := os.MkdirAll(globalRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ScaffoldCI(context.Background(), globalRepo, Options{}); !errors.As(err, &scErr) || !strings.Contains(err.Error(), "Project Mode") {
		t.Fatalf("expected Project Mode error, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(globalRepo, ".github")); err == nil {
		t.Fatal("global mode failure must not create .github")
	}

	// 2. Explicit non-project cfg rejected in both dry-run and real mode
	for _, mode := range []string{config.ModeGlobal, config.ModeExcluded} {
		for _, dry := range []bool{false, true} {
			cfg, _ := config.DefaultConfigForProfile("standard")
			cfg.Mode = mode
			if _, err := ScaffoldCI(context.Background(), globalRepo, Options{DryRun: dry, Config: cfg}); !errors.As(err, &scErr) || !strings.Contains(err.Error(), "Project Mode") {
				t.Fatalf("mode=%q dry=%v expected Project Mode error, got %v", mode, dry, err)
			}
		}
	}

	// 3. Existing directory at workflow path fails closed
	cfg, _ := config.DefaultConfigForProfile("standard")
	dirLeafRepo := filepath.Join(tmp, "repo_dir_leaf")
	mustWriteProjectConfig(t, dirLeafRepo, cfg)
	if err := os.MkdirAll(filepath.Join(dirLeafRepo, CIWorkflowRel), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ScaffoldCI(context.Background(), dirLeafRepo, Options{Force: true}); !errors.As(err, &scErr) || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected not a regular file error, got %v", err)
	}

	// 4. Oversized existing workflow (> 1 MiB) fails closed under all dryRun x force combos
	bigRepo := filepath.Join(tmp, "oversized_wf_repo")
	mustWriteProjectConfig(t, bigRepo, cfg)
	bigWF := filepath.Join(bigRepo, CIWorkflowRel)
	if err := os.MkdirAll(filepath.Dir(bigWF), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigWF, bytes.Repeat([]byte("a"), int(MaxWorkflowReadBytes)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		for _, force := range []bool{false, true} {
			_, err := ScaffoldCI(context.Background(), bigRepo, Options{DryRun: dry, Force: force})
			if !errors.As(err, &scErr) || !errors.Is(err, fsutil.ErrFileTooLarge) {
				t.Fatalf("oversized dry=%v force=%v expected FileTooLarge ScaffoldCIError, got %v", dry, force, err)
			}
		}
	}
}

func TestRenderWorkflowsDeterministicGoBinaryContract(t *testing.T) {
	t.Parallel()
	ciCases := []struct {
		profile         string
		parity          bool
		docReaders      bool
		withCheckBar    bool
		branch          string
		wantFullTests   bool
		wantDocReaders  bool
		wantCheckBarCmd bool
	}{
		{"strict", true, true, false, "release/next", true, false, false},
		{"standard", false, true, false, "main", false, true, false},
		{"standard", false, true, true, "release/v2", false, false, true},
		{"strict", true, true, true, "main", true, false, true},
		{"light", false, false, false, "main", false, false, false},
	}
	for _, tc := range ciCases {
		cfg, err := config.DefaultConfigForProfile(tc.profile)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Bar.RequireTestsDocParity = tc.parity
		cfg.Tests.CheckDocReaders = tc.docReaders
		first, err := RenderCIWorkflow(cfg, tc.branch, tc.withCheckBar)
		if err != nil {
			t.Fatalf("RenderCIWorkflow(%+v) failed: %v", tc, err)
		}
		second, err := RenderCIWorkflow(cfg, tc.branch, tc.withCheckBar)
		if err != nil {
			t.Fatalf("RenderCIWorkflow second render(%+v) failed: %v", tc, err)
		}
		sum1 := sha256.Sum256([]byte(first))
		sum2 := sha256.Sum256([]byte(second))
		if hex.EncodeToString(sum1[:]) != hex.EncodeToString(sum2[:]) {
			t.Errorf("CI(%s,bar=%v,%s) is non-deterministic", tc.profile, tc.withCheckBar, tc.branch)
		}
		assertWorkflowHardened(t, first)

		hasFullTests := strings.Contains(first, MaldrekRunnerBin+" check-tests --json")
		hasDocReaders := strings.Contains(first, MaldrekRunnerBin+" check-tests --doc-readers-only --json")
		hasCheckBar := strings.Contains(first, MaldrekRunnerBin+` check-bar --base "origin/${BASE_BRANCH}" --json`)
		if hasFullTests != tc.wantFullTests {
			t.Errorf("CI(%+v) hasFullTests=%v, want %v", tc, hasFullTests, tc.wantFullTests)
		}
		if hasDocReaders != tc.wantDocReaders {
			t.Errorf("CI(%+v) hasDocReaders=%v, want %v", tc, hasDocReaders, tc.wantDocReaders)
		}
		if hasCheckBar != tc.wantCheckBarCmd {
			t.Errorf("CI(%+v) hasCheckBar=%v, want %v", tc, hasCheckBar, tc.wantCheckBarCmd)
		}
	}
}

func writeTestTarGz(t *testing.T, archivePath string, members []string) {
	t.Helper()
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("create %s: %v", archivePath, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	for _, name := range members {
		body := []byte("payload:" + name + "\n")
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	closed = true
	if err := f.Close(); err != nil {
		t.Fatalf("close archive file: %v", err)
	}
}

func TestInstallStepTarMemberCheckNoSigpipeAndRejectsDuplicates(t *testing.T) {
	t.Parallel()
	stepLines := renderInstallMaldrekStep("")
	stepText := strings.Join(stepLines, "\n")

	// Verify all hardening flags and absence of early-exit pipes on the rendered install step.
	for _, want := range []string{
		"--proto-redir '=https'",
		"--connect-timeout 15",
		"--max-time 30",
		"--max-time 120",
		"--retry 3 --retry-delay 2",
		"curl -fsSLI --proto '=https' --proto-redir '=https' --tlsv1.2",
		"https://github.com/${REPO}/releases/latest",
		"tar --no-same-owner --no-same-permissions -xzf",
	} {
		if !strings.Contains(stepText, want) {
			t.Errorf("install step missing %q", want)
		}
	}
	for _, forbidden := range []string{"| head", "print; exit"} {
		if strings.Contains(stepText, forbidden) {
			t.Errorf("install step must not contain %q", forbidden)
		}
	}

	// Every curl command in the rendered step must enforce --proto-redir '=https'.
	curlCount := 0
	for _, line := range stepLines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "curl -") {
			curlCount++
			if !strings.Contains(trimmed, "--proto-redir '=https'") {
				t.Errorf("curl invocation missing --proto-redir '=https': %s", trimmed)
			}
		}
	}
	if curlCount != 4 {
		t.Fatalf("expected 4 curl invocations in install step, found %d", curlCount)
	}

	// Extract the exact rendered BIN_MEMBER inspection block from renderInstallMaldrekStep.
	var binCheckLines []string
	capturing := false
	for _, line := range stepLines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, `BIN_MEMBER="`) {
			capturing = true
		}
		if capturing {
			binCheckLines = append(binCheckLines, trimmed)
			if trimmed == "fi" {
				break
			}
		}
	}
	if len(binCheckLines) < 4 {
		t.Fatalf("failed to extract BIN_MEMBER check from renderInstallMaldrekStep: %v", binCheckLines)
	}
	binCheckSnippet := strings.Join(binCheckLines, "\n")

	if runtime.GOOS == "windows" {
		return
	}
	bashBin, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skipf("tar unavailable: %v", err)
	}

	tmp := t.TempDir()

	// Build a multi-member archive where maldrek is first before LICENSE, README.md,
	// and hundreds of additional entries so an early-exit awk/head would trigger SIGPIPE-141.
	manyMembers := make([]string, 0, 260)
	manyMembers = append(manyMembers, "maldrek", "LICENSE", "README.md")
	for i := 0; i < 250; i++ {
		manyMembers = append(manyMembers, fmt.Sprintf("extra/padding_directory_name/member_%03d_long_filename.txt", i))
	}
	validArchive := "valid.tar.gz"
	writeTestTarGz(t, filepath.Join(tmp, validArchive), manyMembers)

	dotSlashArchive := "dotslash.tar.gz"
	writeTestTarGz(t, filepath.Join(tmp, dotSlashArchive), []string{"./maldrek", "./LICENSE", "./README.md"})

	dupMixedArchive := "dup_mixed.tar.gz"
	writeTestTarGz(t, filepath.Join(tmp, dupMixedArchive), []string{"maldrek", "LICENSE", "./maldrek", "README.md"})

	dupExactArchive := "dup_exact.tar.gz"
	writeTestTarGz(t, filepath.Join(tmp, dupExactArchive), []string{"maldrek", "maldrek", "LICENSE"})

	missingArchive := "missing.tar.gz"
	writeTestTarGz(t, filepath.Join(tmp, missingArchive), []string{"LICENSE", "README.md"})

	runCheck := func(archiveName string) (string, error) {
		script := fmt.Sprintf("set -euo pipefail\nSTAGE_DIR=%q\nARCHIVE=%q\n%s\nprintf '%%s' \"${BIN_MEMBER}\"\n", tmp, archiveName, binCheckSnippet)
		cmd := exec.Command(bashBin, "-c", script)
		out, runErr := cmd.CombinedOutput()
		return string(out), runErr
	}

	if got, err := runCheck(validArchive); err != nil || got != "maldrek" {
		t.Fatalf("valid multi-member archive failed under bash -euo pipefail: got=%q err=%v", got, err)
	}
	if got, err := runCheck(dotSlashArchive); err != nil || got != "./maldrek" {
		t.Fatalf("./maldrek archive failed under bash -euo pipefail: got=%q err=%v", got, err)
	}
	if got, err := runCheck(dupMixedArchive); err == nil {
		t.Fatalf("expected duplicate (maldrek + ./maldrek) archive to fail closed, succeeded with %q", got)
	}
	if got, err := runCheck(dupExactArchive); err == nil {
		t.Fatalf("expected duplicate (maldrek + maldrek) archive to fail closed, succeeded with %q", got)
	}
	if got, err := runCheck(missingArchive); err == nil {
		t.Fatalf("expected archive missing maldrek to fail closed, succeeded with %q", got)
	}
}

func TestScaffoldCIMarshalJSONRedactsSecretsWithoutMutation(t *testing.T) {
	t.Parallel()
	const tok = "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	const htmlMarker = "<script>&>"

	origAction := Action{
		RelPath:  ".github/workflows/ci-" + tok + ".yml",
		Status:   "created-" + tok,
		ByteSize: 128,
		Detail:   "wrote workflow " + htmlMarker + " token=" + tok,
	}
	orig := Report{
		OK:         true,
		RepoRoot:   "/tmp/repo-" + tok + "/" + htmlMarker,
		BaseBranch: "main-" + tok,
		DryRun:     true,
		Force:      false,
		Actions:    []Action{origAction},
	}

	var nilRep *Report
	if rc := nilRep.RedactedCopy(); rc.Actions == nil {
		t.Fatalf("(*Report)(nil).RedactedCopy() returned nil Actions")
	}

	for _, tc := range []struct {
		name string
		val  json.Marshaler
	}{
		{"Action", origAction},
		{"Report", orig},
	} {
		rawDirect, err := tc.val.MarshalJSON()
		if err != nil {
			t.Fatalf("%s: MarshalJSON failed: %v", tc.name, err)
		}
		textDirect := string(rawDirect)
		if strings.Contains(textDirect, tok) {
			t.Errorf("%s: MarshalJSON leaked raw secret token: %s", tc.name, textDirect)
		}
		if !strings.Contains(textDirect, htmlMarker) {
			t.Errorf("%s: MarshalJSON HTML-escaped %q: %s", tc.name, htmlMarker, textDirect)
		}
		if strings.Contains(textDirect, `\u003c`) || strings.Contains(textDirect, `\u003e`) || strings.Contains(textDirect, `\u0026`) {
			t.Errorf("%s: MarshalJSON unexpectedly escaped HTML chars: %s", tc.name, textDirect)
		}

		raw, err := json.Marshal(tc.val)
		if err != nil {
			t.Fatalf("%s: json.Marshal failed: %v", tc.name, err)
		}
		if strings.Contains(string(raw), tok) {
			t.Errorf("%s: json.Marshal leaked raw secret token: %s", tc.name, string(raw))
		}
	}

	// Verify zero-value Report emits [] rather than null for actions and drifted.
	zeroRaw, err := json.Marshal(Report{})
	if err != nil {
		t.Fatalf("json.Marshal(Report{}) failed: %v", err)
	}
	if !strings.Contains(string(zeroRaw), `"actions":[]`) || !strings.Contains(string(zeroRaw), `"drifted":[]`) {
		t.Errorf("zero-value Report did not emit empty actions/drifted arrays: %s", string(zeroRaw))
	}

	// Verify non-mutating semantics on the original Report and Action.
	if !strings.Contains(orig.RepoRoot, tok) ||
		!strings.Contains(orig.BaseBranch, tok) ||
		!strings.Contains(orig.Actions[0].RelPath, tok) ||
		!strings.Contains(orig.Actions[0].Status, tok) ||
		!strings.Contains(orig.Actions[0].Detail, tok) ||
		!strings.Contains(origAction.RelPath, tok) ||
		!strings.Contains(origAction.Status, tok) ||
		!strings.Contains(origAction.Detail, tok) {
		t.Fatalf("RedactedCopy / MarshalJSON mutated original Report or Action: %+v", orig)
	}
}

func TestScaffoldCILegacyConfigFallback(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, config.LegacyConfigFilename),
		[]byte("[stewardkit]\nprofile = \"standard\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := ScaffoldCI(context.Background(), repo, Options{DryRun: true})
	if err != nil {
		t.Fatalf("ScaffoldCI on legacy .stewardkit.toml repo failed: %v", err)
	}
	if rep == nil || len(rep.Actions) == 0 {
		t.Fatalf("expected planned actions from ScaffoldCI on legacy repo, got %+v", rep)
	}
}

func TestInspectLegacyCIWorkflowAndPinResolution(t *testing.T) {
	// Sequential: subtest mutates global version.Version.
	t.Run("scaffolded_with_check_bar_custom_branch_and_v2_pin", func(t *testing.T) {
		wf := strings.Join([]string{
			"name: StewardKit Checks",
			"on:",
			"  push:",
			`    branches: ["release/v2"]`,
			"  pull_request:",
			`    branches: ["release/v2"]`,
			"jobs:",
			"  stewardkit:",
			"    runs-on: ubuntu-latest",
			"    steps:",
			"      - name: Install stewardkit binary",
			"        run: |",
			`          REPO="mitchell-abbott/stewardkit"`,
			`          TAG="${STEWARDKIT_VERSION:-v2.4.1}"`,
			"      - name: Check automated Bar gates",
			"        run: stewardkit check-bar --base origin/release/v2 --json",
			"",
		}, "\n")
		info, ok := InspectLegacyCIWorkflow(wf)
		if !ok {
			t.Fatal("expected scaffolded v2 workflow to be detected")
		}
		if !info.WithCheckBar {
			t.Error("expected WithCheckBar=true")
		}
		if info.BaseBranch != "release/v2" {
			t.Errorf("expected BaseBranch=release/v2, got %q", info.BaseBranch)
		}
		if info.LegacyPinVersion != "v2.4.1" {
			t.Errorf("expected LegacyPinVersion=v2.4.1, got %q", info.LegacyPinVersion)
		}
	})

	t.Run("scaffolded_without_check_bar_unpinned_scalar_branch", func(t *testing.T) {
		wf := strings.Join([]string{
			"name: StewardKit Checks",
			"on:",
			"  pull_request:",
			"    branches: trunk",
			"jobs:",
			"  stewardkit:",
			"    runs-on: ubuntu-latest",
			"    steps:",
			"      - name: Install",
			"        run: |",
			`          TAG="${STEWARDKIT_VERSION:-}"`,
			`          echo "https://github.com/mitchell-abbott/stewardkit/releases"`,
			"",
		}, "\n")
		info, ok := InspectLegacyCIWorkflow(wf)
		if !ok {
			t.Fatal("expected scaffolded v2 workflow to be detected")
		}
		if info.WithCheckBar || info.LegacyPinVersion != "" || info.BaseBranch != "trunk" {
			t.Errorf("unexpected info: %+v", info)
		}
	})

	t.Run("rejects_custom_non_scaffolded_and_invalid_yaml", func(t *testing.T) {
		custom := "name: Custom CI\non:\n  push:\n    branches: [main]\njobs:\n  test:\n    steps:\n      - run: go test ./...\n"
		if _, ok := InspectLegacyCIWorkflow(custom); ok {
			t.Error("expected custom workflow rejected")
		}
		if _, ok := InspectLegacyCIWorkflow("name: StewardKit Checks\njobs:\n  stewardkit:\n    steps:\n      - run: echo hello\n"); ok {
			t.Error("expected workflow without installer signature rejected")
		}
		if _, ok := InspectLegacyCIWorkflow(":::invalid: [yaml"); ok {
			t.Error("expected invalid YAML rejected")
		}
	})

	t.Run("resolve_migrated_pin_version", func(t *testing.T) {
		if got := ResolveMigratedPinVersion(""); got != "" {
			t.Errorf("unpinned: got %q, want empty", got)
		}
		if got := ResolveMigratedPinVersion("v3.2.1"); got != "v3.2.1" {
			t.Errorf("v3 pin: got %q, want v3.2.1", got)
		}
		if got := ResolveMigratedPinVersion("3.2.1"); got != "v3.2.1" {
			t.Errorf("v3 pin without v: got %q, want v3.2.1", got)
		}

		origVer := version.Version
		t.Cleanup(func() { version.Version = origVer })

		version.Version = "3.0.1"
		if got := ResolveMigratedPinVersion("v2.3.0"); got != "v3.0.1" {
			t.Errorf("v2 pin with v3.0.1 binary: got %q, want v3.0.1", got)
		}

		version.Version = "dev"
		if got := ResolveMigratedPinVersion("v2.3.0"); got != "" {
			t.Errorf("v2 pin with dev binary: got %q, want empty", got)
		}
	})
}
