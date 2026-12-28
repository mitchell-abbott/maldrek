package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/config"
	"github.com/mitchell-abbott/stewardkit/internal/doctor"
	"github.com/mitchell-abbott/stewardkit/internal/installer"
	"github.com/mitchell-abbott/stewardkit/internal/sweepreceipt"
)

func runCLIForWorkflowTest(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code = Run(args, &outBuf, &errBuf)
	return code, outBuf.String(), errBuf.String()
}

func initWorkflowGitRepo(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-m", "initial")
	if branch != "" && branch != "main" {
		git("switch", "-c", branch)
	}
}

func commitWorkflowFile(t *testing.T, dir, relPath, content, msg string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", dir, "add", relPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %v\n%s", err, string(out))
	}
	c := exec.Command("git", "-C", dir, "commit", "-m", msg)
	c.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git commit failed: %v\n%s", err, string(out))
	}
}

func workflowTestStrPtr(s string) *string { return &s }

func TestWorkflowCLI(t *testing.T) {
	ctx := context.Background()

	t.Run("FullLifecycleJSONNoEscapeAndAllowOnceOverride", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "feat/wf-cli")
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:      workflowTestStrPtr("strict"),
			ScaffoldDocs: true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		// Keep orchestration single-agent so domain task verification does not need a live spawn hook.
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(
			"[stewardkit]\norchestration_mode = \"single-agent\"\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		commitWorkflowFile(t, repo, "main.go", "package main\nfunc main() {}\n", "feat: add main")

		planFile := filepath.Join(tmp, "plan.md")
		if err := os.WriteFile(planFile, []byte("Plan <alpha> & beta > gamma"), 0o644); err != nil {
			t.Fatal(err)
		}

		// init via --plan-file + --task (colon inside title preserved).
		code, out, stderr := runCLIForWorkflowTest(
			t, "workflow", "init", repo,
			"--home", home,
			"--mode", "discovery",
			"--plan-file", planFile,
			"--task", "pre_loop:prep-1::Check: inputs",
			"--json",
		)
		if code != 0 {
			t.Fatalf("workflow init failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}
		if strings.Contains(out, `\u003c`) || strings.Contains(out, `\u0026`) || strings.Contains(out, `\u003e`) {
			t.Fatalf("expected SetEscapeHTML(false) in JSON output, got: %s", out)
		}
		var initRes sweepreceipt.WorkflowMutationResult
		if err := json.Unmarshal([]byte(out), &initRes); err != nil {
			t.Fatalf("decode init JSON: %v\n%s", err, out)
		}
		if !initRes.OK || initRes.State == nil || initRes.State.Phase != sweepreceipt.WorkflowPhaseS1 || len(initRes.State.Tasks) != 1 {
			t.Fatalf("unexpected init result: %+v", initRes)
		}
		if initRes.State.Tasks[0].Title != "Check: inputs" {
			t.Fatalf("expected colon preserved in task title, got %q", initRes.State.Tasks[0].Title)
		}

		// plan promotes discovery -> detailed.
		code, out, stderr = runCLIForWorkflowTest(
			t, "workflow", "plan", repo,
			"--home", home,
			"--mode", "detailed",
			"--plan", "Detailed <v1> & tests",
			"--json",
		)
		if code != 0 {
			t.Fatalf("workflow plan failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}

		// confirm locks plan and registered task.
		code, out, stderr = runCLIForWorkflowTest(
			t, "workflow", "confirm", repo,
			"--home", home,
			"--owner-approved",
			"--note", "approved in test",
			"--json",
		)
		if code != 0 {
			t.Fatalf("workflow confirm failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}

		// Active confirmed workflow refuses overwrite by workflow init (Defense #4).
		code, out, _ = runCLIForWorkflowTest(
			t, "workflow", "init", repo,
			"--home", home,
			"--mode", "detailed",
			"--json",
		)
		if code != 1 || !strings.Contains(out, sweepreceipt.ErrCodeWorkflowAlreadyActive) {
			t.Fatalf("expected workflow_already_active exit=1, got code=%d out=%s", code, out)
		}

		// Removing owner-confirmed task fails closed without workflow-override allow-once.
		code, out, _ = runCLIForWorkflowTest(
			t, "workflow", "task", "remove", repo,
			"--home", home,
			"--id", "prep-1",
			"--reason", "try prune",
			"--json",
		)
		if code != 1 || !strings.Contains(out, sweepreceipt.ErrCodeWorkflowTaskLocked) {
			t.Fatalf("expected workflow_task_locked exit=1, got code=%d out=%s", code, out)
		}

		// Grant owner-terminal allow-once --action workflow-override and remove locked task.
		code, out, stderr = runCLIForWorkflowTest(
			t, "hooks", "allow-once", repo,
			"--home", home,
			"--action", sweepreceipt.AllowActionWorkflowOverride,
			"--reason", "owner approved removal",
			"--json",
		)
		if code != 0 {
			t.Fatalf("hooks allow-once workflow-override failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(
			t, "workflow", "task", "remove", repo,
			"--home", home,
			"--id", "prep-1",
			"--reason", "owner override",
			"--json",
		)
		if code != 0 {
			t.Fatalf("workflow task remove with override failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}

		// Add task, advance S1 -> S3 -> S4, and check status table output.
		code, out, stderr = runCLIForWorkflowTest(
			t, "workflow", "task", "add", repo,
			"--home", home,
			"--id", "audit-1",
			"--slot", "in_loop",
			"--domain", "security-audit",
			"--title", "Blind audit",
			"--json",
		)
		if code != 0 {
			t.Fatalf("workflow task add failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", "S3", "--json")
		if code != 0 {
			t.Fatalf("workflow advance S3 failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "status", repo, "--home", home)
		if code != 0 || !strings.Contains(out, "S3") || !strings.Contains(out, "audit-1") {
			t.Fatalf("workflow status table unexpected code=%d stderr=%s stdout=%s", code, stderr, out)
		}

		// reset removes workflow state cleanly.
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "reset", repo, "--home", home, "--reason", "cleanup", "--json")
		if code != 0 {
			t.Fatalf("workflow reset failed code=%d stderr=%s stdout=%s", code, stderr, out)
		}
		code, out, _ = runCLIForWorkflowTest(t, "workflow", "status", repo, "--home", home, "--json")
		if code != 0 || !strings.Contains(out, `"exists": false`) {
			t.Fatalf("expected exists=false after reset, got code=%d out=%s", code, out)
		}
	})

	t.Run("UsageErrorsAndEdgeCases", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "feat/edges")

		// Missing --mode -> exit 2.
		code, _, _ := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home)
		if code != 2 {
			t.Fatalf("expected exit 2 for missing --mode, got %d", code)
		}
		// Conflicting --plan and --plan-file -> exit 2.
		code, _, _ = runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--plan", "a", "--plan-file", "b")
		if code != 2 {
			t.Fatalf("expected exit 2 for --plan + --plan-file, got %d", code)
		}
		// Malformed --task -> exit 2.
		code, _, _ = runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--task", "bad")
		if code != 2 {
			t.Fatalf("expected exit 2 for malformed --task, got %d", code)
		}
		// Missing --to -> exit 2.
		code, _, _ = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home)
		if code != 2 {
			t.Fatalf("expected exit 2 for missing --to, got %d", code)
		}
		// Missing --id/--status -> exit 2.
		code, _, _ = runCLIForWorkflowTest(t, "workflow", "task", "record", repo, "--home", home)
		if code != 2 {
			t.Fatalf("expected exit 2 for missing --id/--status, got %d", code)
		}
		// Missing --reason -> exit 2.
		code, _, _ = runCLIForWorkflowTest(t, "workflow", "reset", repo, "--home", home)
		if code != 2 {
			t.Fatalf("expected exit 2 for missing --reason, got %d", code)
		}

		// Detached HEAD fails closed with workflow_detached_head.
		det := exec.Command("git", "-C", repo, "checkout", "--detach", "HEAD")
		if out, err := det.CombinedOutput(); err != nil {
			t.Fatalf("git checkout --detach failed: %v\n%s", err, string(out))
		}
		code, out, _ := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--json")
		if code != 1 || !strings.Contains(out, sweepreceipt.ErrCodeWorkflowDetachedHead) {
			t.Fatalf("expected workflow_detached_head on detached HEAD, got code=%d out=%s", code, out)
		}

		// Unborn branch works cleanly with explicit branch or unborn HEAD.
		unborn := filepath.Join(tmp, "unborn")
		if err := os.MkdirAll(unborn, 0o755); err != nil {
			t.Fatal(err)
		}
		uinit := exec.Command("git", "-C", unborn, "init", "-b", "feat/unborn")
		if out, err := uinit.CombinedOutput(); err != nil {
			t.Fatalf("git init unborn failed: %v\n%s", err, string(out))
		}
		code, out, stderr := runCLIForWorkflowTest(t, "workflow", "init", unborn, "--home", home, "--mode", "detailed", "--json")
		if code != 0 {
			t.Fatalf("expected unborn branch workflow init success, got code=%d stderr=%s out=%s", code, stderr, out)
		}

		// Non-nil JSON arrays on status when workflow does not exist.
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "status", repo, "--home", home, "--branch", "feat/missing", "--json")
		if code != 0 || !strings.Contains(out, `"warnings": []`) {
			t.Fatalf("expected non-nil warnings array, got code=%d stderr=%s out=%s", code, stderr, out)
		}
	})

	t.Run("ConfigMatrixLightStandardStrictAndModes", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}

		// Light profile init preserves light workflow defaults (state_machine=off, findings_hygiene_mode=off).
		lightRepo := filepath.Join(tmp, "light-repo")
		initWorkflowGitRepo(t, lightRepo, "feat/light")
		if _, err := installer.InitRepo(ctx, lightRepo, installer.InitOptions{
			Profile:      workflowTestStrPtr("light"),
			ScaffoldDocs: false,
		}); err != nil {
			t.Fatalf("InitRepo(light): %v", err)
		}
		lightCfg, err := config.Load(ctx, lightRepo, config.LoadOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("Load(light): %v", err)
		}
		if lightCfg.Workflow.StateMachine != "off" || lightCfg.Workflow.FindingsHygieneMode != "off" || lightCfg.Specialists.ModelFloorEnforcement != "off" {
			t.Fatalf("expected light workflow/specialist defaults, got workflow=%+v specialists=%+v", lightCfg.Workflow, lightCfg.Specialists)
		}

		// `stewardkit config --json` exposes workflow.* and new specialists.* keys.
		code, out, stderr := runCLIForWorkflowTest(t, "config", lightRepo, "--home", home, "--json")
		if code != 0 {
			t.Fatalf("config --json failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, needle := range []string{
			`"state_machine": "off"`,
			`"findings_hygiene_mode": "off"`,
			`"require_explicit_model": "off"`,
			`"model_floor_enforcement": "off"`,
			`"architect_provenance": "off"`,
			`"coordinator_ack_pause": "off"`,
			`"subagent_authority_enforcement": "off"`,
		} {
			if !strings.Contains(out, needle) {
				t.Fatalf("config --json missing %s:\n%s", needle, out)
			}
		}

		// Excluded mode stays silent / zero-I/O in workflow status and doctor.
		exclHome := filepath.Join(tmp, "excl-home")
		exclRepo := filepath.Join(tmp, "excl-repo")
		if err := os.MkdirAll(exclHome, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(exclRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		ucPath, err := config.UserConfigPath(config.ResolveOptions{HomeDir: exclHome})
		if err != nil {
			t.Fatal(err)
		}
		uopts := config.DefaultUserConfigInitOptions()
		uopts.ExcludePaths = []string{exclRepo}
		if _, err := config.WriteUserConfig(ucPath, uopts); err != nil {
			t.Fatalf("WriteUserConfig: %v", err)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "status", exclRepo, "--home", exclHome, "--json")
		if code != 0 || !strings.Contains(out, `"mode": "excluded"`) || !strings.Contains(out, `"exists": false`) {
			t.Fatalf("excluded workflow status unexpected code=%d stderr=%s out=%s", code, stderr, out)
		}
		dRep, err := doctor.RunDoctor(ctx, exclRepo, doctor.DoctorOptions{HomeDir: exclHome})
		if err != nil {
			t.Fatalf("RunDoctor(excluded): %v", err)
		}
		for _, ch := range dRep.Checks {
			if ch.Name == "workflow" {
				t.Fatalf("expected workflow check omitted in ModeExcluded, got %+v", ch)
			}
		}

		// Non-git Global Mode doctor skips workflow check cleanly without failing.
		globalNonGit := filepath.Join(tmp, "global-nongit")
		if err := os.MkdirAll(globalNonGit, 0o755); err != nil {
			t.Fatal(err)
		}
		gRep, err := doctor.RunDoctor(ctx, globalNonGit, doctor.DoctorOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("RunDoctor(global non-git): %v", err)
		}
		foundWF := false
		for _, ch := range gRep.Checks {
			if ch.Name == "workflow" {
				foundWF = true
				if ch.Status != "PASS" {
					t.Fatalf("expected PASS for non-git global workflow check, got %+v", ch)
				}
			}
		}
		if !foundWF {
			t.Fatalf("expected workflow check in global non-git doctor report")
		}
	})

	t.Run("AutoPhaseWiringFreezeTriageAndVerify", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "main")
		f := false
		zero := 0.0
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:               workflowTestStrPtr("standard"),
			OrchestrationMode:     workflowTestStrPtr("single-agent"),
			RequireTestsDocParity: &f,
			MinFreeDiskGB:         &zero,
			SecurityAudit:         &f,
			PerformanceAudit:      &f,
			ScaffoldDocs:          true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		// Commit InitRepo files on main, then branch feat/auto-wire with app.go.
		for _, args := range [][]string{
			{"-C", repo, "add", "-A"},
			{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "chore: init stewardkit"},
			{"-C", repo, "switch", "-c", "feat/auto-wire"},
		} {
			c := exec.Command("git", args...)
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() {}\n", "feat: add app")

		// Seed workflow at S6.
		code, out, stderr := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--json")
		if code != 0 {
			t.Fatalf("workflow init failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "confirm", repo, "--home", home, "--owner-approved", "--json")
		if code != 0 {
			t.Fatalf("workflow confirm failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, phase := range []string{"S3", "S4", "S6"} {
			code, out, stderr = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", phase, "--json")
			if code != 0 {
				t.Fatalf("advance %s failed code=%d stderr=%s out=%s", phase, code, stderr, out)
			}
		}

		// sweep-prep --freeze records pending receipt and auto-advances S6 -> S7.
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--freeze", "--no-skills", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --freeze failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		var spPayload struct {
			RequiredReviewPasses []string `json:"required_review_passes"`
		}
		if err := json.Unmarshal([]byte(out), &spPayload); err != nil {
			t.Fatalf("decode sweep-prep JSON: %v\n%s", err, out)
		}
		st, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || !st.Exists || st.State.Phase != sweepreceipt.WorkflowPhaseS7 {
			t.Fatalf("expected auto S6->S7 after sweep-prep --freeze, got err=%v state=%+v", err, st)
		}

		// Unfreeze before stamping clean receipt.
		code, _, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--unfreeze", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --unfreeze failed code=%d stderr=%s", code, stderr)
		}

		// sweep-stamp --pass triage --findings 1 auto-advances S7 -> S7A and locks S4.
		code, out, stderr = runCLIForWorkflowTest(
			t, "sweep-stamp", repo,
			"--home", home,
			"--pass", "triage",
			"--findings", "1",
			"--json",
		)
		if code != 0 {
			t.Fatalf("sweep-stamp triage findings=1 failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		st, err = sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || st.State.Phase != sweepreceipt.WorkflowPhaseS7A || !st.State.ImplementationLocked {
			t.Fatalf("expected auto S7->S7A + locked S4 after triage findings=1, got err=%v state=%+v", err, st)
		}

		// Advance back S7A -> S4 -> S6 -> S7 and verify clean sweep-verify transitions S7 -> S10.
		for _, phase := range []string{"S4", "S6", "S7"} {
			code, out, stderr = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", phase, "--json")
			if code != 0 {
				t.Fatalf("advance %s failed code=%d stderr=%s out=%s", phase, code, stderr, out)
			}
		}
		reqPasses := spPayload.RequiredReviewPasses
		if len(reqPasses) == 0 {
			reqPasses = []string{"code-review", "triage"}
		}
		for _, pass := range reqPasses {
			code, out, stderr = runCLIForWorkflowTest(
				t, "sweep-stamp", repo,
				"--home", home,
				"--pass", pass,
				"--findings", "0",
				"--json",
			)
			if code != 0 {
				t.Fatalf("sweep-stamp %s failed code=%d stderr=%s out=%s", pass, code, stderr, out)
			}
		}
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-verify", repo, "--home", home, "--json")
		if code != 0 {
			t.Fatalf("sweep-verify failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		st, err = sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || st.State.CommitStatus != sweepreceipt.CommitStatusDeliverable || st.State.Phase != sweepreceipt.WorkflowPhaseS10 {
			t.Fatalf("expected DELIVERABLE + S10 after sweep-verify OK (no pending tasks), got err=%v state=%+v", err, st.State)
		}

		// Also verify `stewardkit doctor --json` reports workflow status PASS for active repo.
		_, docOut, _ := runCLIForWorkflowTest(t, "doctor", repo, "--home", home, "--allow-missing-specialists", "--json")
		var docPayload doctorCLIJSONPayload
		if err := json.Unmarshal([]byte(docOut), &docPayload); err != nil {
			t.Fatalf("decode doctor JSON: %v\n%s", err, docOut)
		}
		found := false
		for _, ch := range docPayload.Checks {
			if ch.Name == "workflow" {
				found = true
				if ch.Status != "PASS" || !strings.Contains(ch.Detail, "S10") {
					t.Fatalf("unexpected doctor workflow check: %+v", ch)
				}
			}
		}
		if !found {
			t.Fatalf("expected workflow check in doctor report")
		}
	})

	t.Run("SweepStampArchitectRequiredAndDryRunZeroDiskMutation", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "main")
		f := false
		zero := 0.0
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:               workflowTestStrPtr("standard"),
			OrchestrationMode:     workflowTestStrPtr("single-agent"),
			RequireTestsDocParity: &f,
			MinFreeDiskGB:         &zero,
			SecurityAudit:         &f,
			PerformanceAudit:      &f,
			ScaffoldDocs:          true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		for _, args := range [][]string{
			{"-C", repo, "add", "-A"},
			{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "chore: init stewardkit"},
			{"-C", repo, "switch", "-c", "feat/d2-dryrun"},
		} {
			c := exec.Command("git", args...)
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() {}\n", "feat: add app")

		// K9: workflow init --dry-run must NOT create workflow/ dir or workflow.lock.
		stateDir, err := config.ExternalStateDir(repo, config.ResolveOptions{HomeDir: home})
		if err != nil {
			t.Fatalf("ExternalStateDir: %v", err)
		}
		code, out, stderr := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--dry-run", "--json")
		if code != 0 {
			t.Fatalf("workflow init --dry-run failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, p := range []string{
			filepath.Join(stateDir, "workflow"),
			filepath.Join(stateDir, "workflow.lock"),
		} {
			if _, statErr := os.Lstat(p); !os.IsNotExist(statErr) {
				t.Fatalf("expected %s not to exist after workflow init --dry-run, statErr=%v", p, statErr)
			}
		}

		// D2: initialize workflow and advance to S7.
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--json")
		if code != 0 {
			t.Fatalf("workflow init failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "confirm", repo, "--home", home, "--owner-approved", "--json")
		if code != 0 {
			t.Fatalf("workflow confirm failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, phase := range []string{"S3", "S4", "S6"} {
			code, out, stderr = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", phase, "--json")
			if code != 0 {
				t.Fatalf("advance %s failed code=%d stderr=%s out=%s", phase, code, stderr, out)
			}
		}

		// Record pending sweep receipt via sweep-prep --freeze (auto-advances S6 -> S7), then unfreeze before stamping.
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--freeze", "--no-skills", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --freeze failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, _, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--unfreeze", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --unfreeze failed code=%d stderr=%s", code, stderr)
		}

		// D2 negative: --architect-required rejected on non-triage pass.
		code, out, _ = runCLIForWorkflowTest(
			t, "sweep-stamp", repo, "--home", home,
			"--pass", "code-review", "--findings", "1", "--architect-required", "--json",
		)
		if code != 1 {
			t.Fatalf("expected exit 1 for --architect-required on non-triage pass, got code=%d out=%s", code, out)
		}

		// D2 negative: --architect-required rejected on triage with --findings 0.
		code, out, _ = runCLIForWorkflowTest(
			t, "sweep-stamp", repo, "--home", home,
			"--pass", "triage", "--findings", "0", "--architect-required", "--json",
		)
		if code != 1 {
			t.Fatalf("expected exit 1 for --architect-required with findings=0, got code=%d out=%s", code, out)
		}

		// D2 positive: --pass triage --findings 1 --architect-required persists flag on receipt + workflow state.
		code, out, stderr = runCLIForWorkflowTest(
			t, "sweep-stamp", repo, "--home", home,
			"--pass", "triage", "--findings", "1", "--architect-required", "--json",
		)
		if code != 0 {
			t.Fatalf("sweep-stamp triage --architect-required failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		st, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || !st.Exists || st.State == nil {
			t.Fatalf("ReadBranchWorkflow failed: err=%v st=%+v", err, st)
		}
		if st.State.Phase != sweepreceipt.WorkflowPhaseS7A || !st.State.ArchitectRequired || !st.State.ImplementationLocked {
			t.Fatalf("expected S7A locked with ArchitectRequired=true, got %+v", st.State)
		}

		// Benign --reason cannot bypass ArchitectRequired on S7A -> S4.
		code, out, _ = runCLIForWorkflowTest(
			t, "workflow", "advance", repo, "--home", home,
			"--to", "S4", "--reason", "minor tweak", "--json",
		)
		if code != 1 || !strings.Contains(out, sweepreceipt.ErrCodeWorkflowArchitectRequired) {
			t.Fatalf("expected workflow_architect_required blocking S7A->S4, got code=%d out=%s", code, out)
		}
	})

	t.Run("R2K1_SweepVerifyHeadFlagNoMutationAndS7ATriageAndCorruptConfig", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "main")
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:      workflowTestStrPtr("light"),
			ScaffoldDocs: true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		gitCmd := func(args ...string) {
			t.Helper()
			c := exec.Command("git", append([]string{"-C", repo}, args...)...)
			c.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(config.LocalConfigFilename+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd("add", ".")
		gitCmd("commit", "-m", "chore: init stewardkit")
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(
			"[stewardkit]\norchestration_mode = \"single-agent\"\n[stewardkit.workflow]\nstate_machine = \"enforce\"\ntriage_architect_trigger = \"auto\"\nindependent_triage = false\n[stewardkit.specialists]\narchitect_handoff = \"auto\"\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd("switch", "-c", "feat/r2k1-cli")
		commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() int { return 1 }\n", "feat: app")

		// Initialize and advance active branch to S7.
		for _, args := range [][]string{
			{"workflow", "init", repo, "--home", home, "--mode", "detailed", "--json"},
			{"workflow", "confirm", repo, "--home", home, "--owner-approved", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S4", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S6", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S7", "--json"},
		} {
			code, out, stderr := runCLIForWorkflowTest(t, args...)
			if code != 0 {
				t.Fatalf("%v failed code=%d stderr=%s out=%s", args, code, stderr, out)
			}
		}

		// Create foreign branch feat/other with a valid clean receipt.
		gitCmd("switch", "-c", "feat/other", "main")
		commitWorkflowFile(t, repo, "other.go", "package main\nfunc Other() int { return 2 }\n", "feat: other")
		code, out, stderr := runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--freeze", "--no-skills", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep(feat/other) failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, _, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--unfreeze", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --unfreeze(feat/other) failed code=%d stderr=%s", code, stderr)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-stamp", repo, "--home", home, "--pass", "code-review", "--agent-id", "cr-1", "--findings", "0", "--json")
		if code != 0 {
			t.Fatalf("sweep-stamp(feat/other) failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		gitCmd("switch", "feat/r2k1-cli")

		// sweep-verify --head feat/other clears cleanly WITHOUT mutating active branch workflow state.
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-verify", repo, "--home", home, "--head", "feat/other", "--json")
		if code != 0 {
			t.Fatalf("sweep-verify --head feat/other failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		st, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || st.State == nil {
			t.Fatalf("ReadBranchWorkflow: %v %+v", err, st)
		}
		if st.State.Phase != sweepreceipt.WorkflowPhaseS7 || st.State.CommitStatus != sweepreceipt.CommitStatusCommittedUnswept {
			t.Fatalf("sweep-verify --head mutated active branch state: %+v", st.State)
		}

		// Record pending sweep receipt on feat/r2k1-cli before stamping triage in S7A.
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--freeze", "--no-skills", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep(feat/r2k1-cli) failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, _, stderr = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--unfreeze", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep --unfreeze(feat/r2k1-cli) failed code=%d stderr=%s", code, stderr)
		}

		// Transition to S7A without ArchitectRequired, then stamp triage --findings 5 while already in S7A.
		code, out, stderr = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", "S7A", "--reason", "minor", "--json")
		if code != 0 {
			t.Fatalf("advance S7A failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		code, out, stderr = runCLIForWorkflowTest(t, "sweep-stamp", repo, "--home", home, "--pass", "triage", "--agent-id", "tri-1", "--findings", "5", "--json")
		if code != 0 {
			t.Fatalf("sweep-stamp triage(S7A) failed code=%d stderr=%s out=%s", code, stderr, out)
		}
		stS7A, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || stS7A.State == nil {
			t.Fatalf("ReadBranchWorkflow(S7A): %v %+v", err, stS7A)
		}
		if stS7A.State.Phase != sweepreceipt.WorkflowPhaseS7A || !stS7A.State.ArchitectRequired {
			t.Fatalf("expected S7A with ArchitectRequired=true after triage --findings 5, got %+v", stS7A.State)
		}

		// Corrupt .stewardkit.toml fails closed on both sweep-stamp triage and sweep-verify (exit 1 JSON envelope).
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[stewardkit\nbroken = true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"sweep-stamp", repo, "--home", home, "--pass", "triage", "--findings", "1", "--json"},
			{"sweep-verify", repo, "--home", home, "--json"},
		} {
			c, o, _ := runCLIForWorkflowTest(t, args...)
			if c != 1 || !strings.Contains(o, `"ok": false`) && !strings.Contains(o, `"ok":false`) {
				t.Fatalf("corrupt config %v expected exit 1 ok=false JSON, got code=%d out=%s", args, c, o)
			}
		}
	})
}

func TestWorkflowPlanBaseRetargetCLI(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	initWorkflowGitRepo(t, repo, "main")
	commitWorkflowFile(t, repo, "base.txt", "base\n", "base commit")
	// Create a second valid base branch.
	if out, err := exec.Command("git", "-C", repo, "branch", "release/next").CombinedOutput(); err != nil {
		t.Fatalf("create release/next: %v\n%s", err, string(out))
	}
	if out, err := exec.Command("git", "-C", repo, "switch", "-c", "feat/retarget").CombinedOutput(); err != nil {
		t.Fatalf("switch feat/retarget: %v\n%s", err, string(out))
	}
	commitWorkflowFile(t, repo, "feat.txt", "feat\n", "feat commit")

	code, out, errOut := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--base", "main", "--json")
	if code != 0 {
		t.Fatalf("workflow init failed (%d): out=%s err=%s", code, out, errOut)
	}
	// Retarget --base without repeating --mode.
	code, out, errOut = runCLIForWorkflowTest(t, "workflow", "plan", repo, "--home", home, "--base", "release/next", "--json")
	if code != 0 {
		t.Fatalf("workflow plan --base failed (%d): out=%s err=%s", code, out, errOut)
	}
	var res sweepreceipt.WorkflowMutationResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if !res.OK || res.State == nil || res.State.BaseRef != "release/next" {
		t.Fatalf("expected base_ref=release/next, got %+v", res)
	}
	// Missing both --mode and --base fails with usage error.
	code, out, _ = runCLIForWorkflowTest(t, "workflow", "plan", repo, "--home", home, "--json")
	if code != 2 || !strings.Contains(out, "--mode is required") {
		t.Fatalf("expected exit 2 for missing --mode and --base, got code=%d out=%s", code, out)
	}
}

func TestSweepVerifyOmittedBaseRefRejectsLockedMismatchCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	initWorkflowGitRepo(t, repo, "main")
	f := false
	zero := 0.0
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               workflowTestStrPtr("standard"),
		OrchestrationMode:     workflowTestStrPtr("single-agent"),
		RequireTestsDocParity: &f,
		MinFreeDiskGB:         &zero,
		SecurityAudit:         &f,
		PerformanceAudit:      &f,
		ScaffoldDocs:          true,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	for _, args := range [][]string{
		{"-C", repo, "add", "-A"},
		{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "chore: init stewardkit"},
		{"-C", repo, "branch", "release/next"},
		{"-C", repo, "switch", "-c", "feat/base-lock-verify"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() {}\n", "feat: add app")

	// Lock workflow to release/next and advance to S6.
	code, out, errOut := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--base", "release/next", "--json")
	if code != 0 {
		t.Fatalf("workflow init failed (%d): out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLIForWorkflowTest(t, "workflow", "confirm", repo, "--home", home, "--owner-approved", "--json")
	if code != 0 {
		t.Fatalf("workflow confirm failed (%d): out=%s err=%s", code, out, errOut)
	}
	for _, phase := range []string{"S3", "S4", "S6"} {
		code, out, errOut = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", phase, "--json")
		if code != 0 {
			t.Fatalf("advance %s failed (%d): out=%s err=%s", phase, code, out, errOut)
		}
	}
	// Enter S7 via sweep-prep --freeze against locked base `release/next`, then unfreeze.
	code, out, errOut = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--base", "release/next", "--freeze", "--no-skills", "--json")
	if code != 0 {
		t.Fatalf("sweep-prep --freeze failed (%d): out=%s err=%s", code, out, errOut)
	}
	code, _, errOut = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--unfreeze", "--json")
	if code != 0 {
		t.Fatalf("sweep-prep --unfreeze failed (%d): err=%s", code, errOut)
	}

	// Prepare and stamp a clean receipt against default base `main`.
	code, out, errOut = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--base", "main", "--no-skills", "--json")
	if code != 0 {
		t.Fatalf("sweep-prep failed (%d): out=%s err=%s", code, out, errOut)
	}
	var sp struct {
		RequiredReviewPasses []string `json:"required_review_passes"`
	}
	if err := json.Unmarshal([]byte(out), &sp); err != nil {
		t.Fatalf("decode sweep-prep JSON: %v\n%s", err, out)
	}
	for _, pass := range sp.RequiredReviewPasses {
		code, out, errOut = runCLIForWorkflowTest(t, "sweep-stamp", repo, "--home", home, "--base", "main", "--pass", pass, "--findings", "0", "--json")
		if code != 0 {
			t.Fatalf("sweep-stamp %s failed (%d): out=%s err=%s", pass, code, out, errOut)
		}
	}

	// Run sweep-verify with OMITTED --base (resolving to default `main`) -> must fail closed on mismatch vs locked `release/next`.
	code, out, errOut = runCLIForWorkflowTest(t, "sweep-verify", repo, "--home", home, "--json")
	if code == 0 || !strings.Contains(out, "does not match locked workflow base ref") {
		t.Fatalf("expected sweep-verify with omitted --base to fail closed on base mismatch, got code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestSweepPrepZeroChangeSkipsFreezeAndSyncErrorReleasesFreezeCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	initWorkflowGitRepo(t, repo, "main")
	f := false
	zero := 0.0
	if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
		Profile:               workflowTestStrPtr("standard"),
		OrchestrationMode:     workflowTestStrPtr("single-agent"),
		RequireTestsDocParity: &f,
		MinFreeDiskGB:         &zero,
		SecurityAudit:         &f,
		PerformanceAudit:      &f,
		ScaffoldDocs:          true,
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	for _, args := range [][]string{
		{"-C", repo, "add", "-A"},
		{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "chore: init stewardkit"},
		{"-C", repo, "switch", "-c", "feat/zero-change-freeze"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	// Lock workflow at S6 with zero non-exempt changes on branch.
	code, out, errOut := runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--base", "main", "--json")
	if code != 0 {
		t.Fatalf("workflow init failed (%d): out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLIForWorkflowTest(t, "workflow", "confirm", repo, "--home", home, "--owner-approved", "--json")
	if code != 0 {
		t.Fatalf("workflow confirm failed (%d): out=%s err=%s", code, out, errOut)
	}
	for _, phase := range []string{"S3", "S4", "S6"} {
		code, out, errOut = runCLIForWorkflowTest(t, "workflow", "advance", repo, "--home", home, "--to", phase, "--json")
		if code != 0 {
			t.Fatalf("advance %s failed (%d): out=%s err=%s", phase, code, out, errOut)
		}
	}

	// 1. Zero-change sweep-prep --freeze skips freeze and leaves phase at S6.
	code, out, errOut = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--base", "main", "--freeze", "--no-skills", "--json")
	if code != 0 {
		t.Fatalf("zero-change sweep-prep --freeze failed (%d): out=%s err=%s", code, out, errOut)
	}
	var zc struct {
		ZeroChangeExit bool `json:"zero_change_exit"`
		FreezeActive   bool `json:"freeze_active"`
	}
	if err := json.Unmarshal([]byte(out), &zc); err != nil {
		t.Fatalf("decode zero-change JSON: %v\n%s", err, out)
	}
	if !zc.ZeroChangeExit || zc.FreezeActive {
		t.Fatalf("expected zero_change_exit=true and freeze_active=false, got %+v", zc)
	}
	st, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home, BaseRef: "main"}, false)
	if err != nil || st.State == nil || st.State.Phase != sweepreceipt.WorkflowPhaseS6 {
		t.Fatalf("expected workflow to remain in S6 on ZeroChangeExit, got err=%v st=%+v", err, st)
	}

	// 2. Non-zero change + workflow sync error (corrupt workflow JSON after sweep-prep acquires freeze)
	// fails closed AND releases the acquired freeze lockfile.
	commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() {}\n", "feat: add app")
	wfPath := st.WorkflowPath
	if err := os.WriteFile(wfPath, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatalf("corrupt workflow file: %v", err)
	}
	code, out, errOut = runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--base", "main", "--freeze", "--no-skills", "--json")
	if code == 0 || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("expected sweep-prep --freeze to fail closed on corrupt workflow state, got code=%d out=%s err=%s", code, out, errOut)
	}
	// Verify freeze lockfile was released.
	fs, err := sweepreceipt.ReadFreezeState(ctx, repo, sweepreceipt.FreezeOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("ReadFreezeState: %v", err)
	}
	if fs.Active {
		t.Fatalf("expected freeze lockfile to be released after workflow sync error, got %+v", fs)
	}
}

func TestSweepSyncOffMultiHarnessSpecAndS8BHelpCLI(t *testing.T) {
	ctx := context.Background()

	// 1. L2-F1: workflow.state_machine = "off" in .stewardkit.local.toml skips automatic workflow sync
	//    on sweep-stamp, sweep-verify, and spec save without failing or mutating a stale base_ref workflow.
	t.Run("StateMachineOffSkipsSweepAndSpecWorkflowSync", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "main")
		f := false
		zero := 0.0
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:               workflowTestStrPtr("standard"),
			OrchestrationMode:     workflowTestStrPtr("single-agent"),
			RequireTestsDocParity: &f,
			MinFreeDiskGB:         &zero,
			SecurityAudit:         &f,
			PerformanceAudit:      &f,
			ScaffoldDocs:          true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(config.LocalConfigFilename+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"-C", repo, "add", "-A"},
			{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "chore: init stewardkit"},
			{"-C", repo, "branch", "release/next"},
			{"-C", repo, "switch", "-c", "feat/sync-off-cli"},
		} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		commitWorkflowFile(t, repo, "app.go", "package main\nfunc App() int { return 1 }\n", "feat: add app")

		// Seed a stale branch workflow locked to base_ref="main" in S7.
		for _, args := range [][]string{
			{"workflow", "init", repo, "--home", home, "--mode", "detailed", "--base", "main", "--json"},
			{"workflow", "confirm", repo, "--home", home, "--owner-approved", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S3", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S4", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S6", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S7", "--json"},
		} {
			if code, out, errOut := runCLIForWorkflowTest(t, args...); code != 0 {
				t.Fatalf("%v failed (%d): out=%s err=%s", args, code, out, errOut)
			}
		}
		stBefore, err := sweepreceipt.ReadBranchWorkflow(ctx, repo, sweepreceipt.WorkflowOptions{HomeDir: home}, false)
		if err != nil || !stBefore.Exists {
			t.Fatalf("ReadBranchWorkflow before: err=%v st=%+v", err, stBefore)
		}
		rawBefore, err := os.ReadFile(stBefore.WorkflowPath)
		if err != nil {
			t.Fatal(err)
		}

		// Opt out via .stewardkit.local.toml.
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(
			"[stewardkit.workflow]\nstate_machine = \"off\"\n[stewardkit.specialists]\narchitect_provenance = \"off\"\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}

		// Prepare receipt against mismatched base `release/next`.
		code, out, errOut := runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--base", "release/next", "--no-skills", "--json")
		if code != 0 {
			t.Fatalf("sweep-prep failed (%d): out=%s err=%s", code, out, errOut)
		}
		var sp struct {
			RequiredReviewPasses []string `json:"required_review_passes"`
		}
		if err := json.Unmarshal([]byte(out), &sp); err != nil {
			t.Fatalf("decode sweep-prep JSON: %v\n%s", err, out)
		}

		// sweep-stamp --pass triage --findings 2 --base release/next succeeds with zero workflow mutation.
		code, out, errOut = runCLIForWorkflowTest(t, "sweep-stamp", repo, "--home", home, "--base", "release/next", "--pass", "triage", "--findings", "2", "--json")
		if code != 0 {
			t.Fatalf("sweep-stamp triage findings=2 failed (%d): out=%s err=%s", code, out, errOut)
		}

		// Stamp clean required passes and run sweep-verify --base release/next.
		for _, pass := range sp.RequiredReviewPasses {
			code, out, errOut = runCLIForWorkflowTest(t, "sweep-stamp", repo, "--home", home, "--base", "release/next", "--pass", pass, "--findings", "0", "--json")
			if code != 0 {
				t.Fatalf("sweep-stamp %s failed (%d): out=%s err=%s", pass, code, out, errOut)
			}
		}
		code, out, errOut = runCLIForWorkflowTest(t, "sweep-verify", repo, "--home", home, "--base", "release/next", "--json")
		if code != 0 {
			t.Fatalf("sweep-verify failed (%d): out=%s err=%s", code, out, errOut)
		}

		// spec save also exits 0 without mutating the stale workflow file.
		specFile := filepath.Join(tmp, "spec.md")
		validSpec := "## Component & File Map\n- Edit `src/app.go`\n- New internal/ packages: None\n\n## Interface & Invariant Contracts\n- `Run()` returns nil on clean execution.\n\n## Statechart & Failure Modes\n- Stateless — N/A; invalid input returns an error.\n\n## Sibling-Sink Inventory\n- `src/app.go` is the sole entrypoint.\n\n## Hard-Blocker & Trust-Boundary Check\n- All Hard Blockers pass.\n- Open Decisions / Unvetted Dependencies: None\n\n## Work Slices & Test Matrix\n- Slice 1: update `src/app.go` and run `go test ./...`.\n"
		if err := os.WriteFile(specFile, []byte(validSpec), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut = runCLIForWorkflowTest(t, "spec", "save", repo, "--home", home, "--file", specFile, "--json")
		if code != 0 {
			t.Fatalf("spec save failed (%d): out=%s err=%s", code, out, errOut)
		}

		rawAfter, err := os.ReadFile(stBefore.WorkflowPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(rawBefore, rawAfter) {
			t.Fatalf("expected stale workflow file untouched under state_machine=off;\nbefore: %s\nafter:  %s", string(rawBefore), string(rawAfter))
		}
	})

	// 2. L1-F2: STEWARDKIT_HARNESS=claude scopes architect floor checks to claude despite antigravity override.
	t.Run("MultiHarnessSpecFloorIsolation", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "feat/spec-harness-cli")
		f := false
		if _, err := installer.InitRepo(ctx, repo, installer.InitOptions{
			Profile:               workflowTestStrPtr("strict"),
			OrchestrationMode:     workflowTestStrPtr("subagents"),
			RequireTestsDocParity: &f,
			ScaffoldDocs:          true,
		}); err != nil {
			t.Fatalf("InitRepo: %v", err)
		}
		localTOML := strings.Join([]string{
			"[stewardkit.specialists]",
			`architect_provenance = "off"`,
			`model_floor_enforcement = "enforce"`,
			"",
			"[stewardkit.specialists.tier_map.antigravity]",
			`standard = ["gemini-pro-override (Medium)"]`,
			`flagship = ["gemini-ultra-default (High)"]`,
			"",
			"[stewardkit.specialists.tier_map.antigravity.domains]",
			`architect = ["gemini-pro-override (Medium)"]`,
			"",
			"[stewardkit.specialists.tier_map.claude]",
			`standard = ["claude-sonnet-4"]`,
			`flagship = ["claude-opus-4"]`,
			"",
		}, "\n")
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localTOML), 0o644); err != nil {
			t.Fatal(err)
		}
		specFile := filepath.Join(tmp, "spec.md")
		validSpec := "## Component & File Map\n- Edit `src/app.go`\n- New internal/ packages: None\n\n## Interface & Invariant Contracts\n- `Run()` returns nil on clean execution.\n\n## Statechart & Failure Modes\n- Stateless — N/A; invalid input returns an error.\n\n## Sibling-Sink Inventory\n- `src/app.go` is the sole entrypoint.\n\n## Hard-Blocker & Trust-Boundary Check\n- All Hard Blockers pass.\n- Open Decisions / Unvetted Dependencies: None\n\n## Work Slices & Test Matrix\n- Slice 1: update `src/app.go` and run `go test ./...`.\n"
		if err := os.WriteFile(specFile, []byte(validSpec), 0o600); err != nil {
			t.Fatal(err)
		}

		// Under antigravity, lowered domain floor allows standard/medium.
		t.Setenv("STEWARDKIT_HARNESS", "antigravity")
		code, out, errOut := runCLIForWorkflowTest(t, "spec", "save", repo, "--home", home, "--file", specFile, "--model-tier", "standard", "--effort", "medium", "--json")
		if code != 0 {
			t.Fatalf("antigravity spec save standard/medium failed (%d): out=%s err=%s", code, out, errOut)
		}

		// Seed a stale antigravity architect spawn newer than the saved spec so
		// STEWARDKIT_HARNESS=claude must override spawn_log.json on both save and validate.
		if err := sweepreceipt.RecordObservedSpawn(repo, config.ModeProject, sweepreceipt.ObservedSpawnEntry{
			Timestamp:      time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano),
			Domain:         "architect",
			Harness:        "antigravity",
			Model:          "gemini-pro-override (Medium)",
			ResolvedTier:   "standard",
			ResolvedEffort: "medium",
		}, config.ResolveOptions{HomeDir: home}); err != nil {
			t.Fatalf("RecordObservedSpawn(antigravity): %v", err)
		}

		// Under claude, claude's flagship/high floor rejects standard/medium on both save and validate
		// even with the stale antigravity entry in spawn_log.json.
		t.Setenv("STEWARDKIT_HARNESS", "claude")
		code, out, _ = runCLIForWorkflowTest(t, "spec", "save", repo, "--home", home, "--file", specFile, "--model-tier", "standard", "--effort", "medium", "--json")
		if code == 0 || !strings.Contains(out, "standard") {
			t.Fatalf("claude spec save standard/medium expected floor failure, got code=%d out=%s", code, out)
		}
		code, out, _ = runCLIForWorkflowTest(t, "spec", "validate", repo, "--home", home, "--json")
		if code == 0 || !strings.Contains(out, "standard") {
			t.Fatalf("claude spec validate saved standard/medium spec expected floor failure, got code=%d out=%s", code, out)
		}
	})

	// 3. L2-F2: workflow task remove --help and DescribeWorkflowPhase(S8B) wording accuracy.
	t.Run("S8BTaskRemoveHelpAndDescriptor", func(t *testing.T) {
		code, out, errOut := runCLIForWorkflowTest(t, "workflow", "task", "remove", "--help")
		if code != 0 {
			t.Fatalf("workflow task remove --help failed (%d): out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "S8B unconfirmed clean") || strings.Contains(out, "non-failing") {
			t.Fatalf("unexpected workflow task remove --help output: %s", out)
		}
		desc := sweepreceipt.DescribeWorkflowPhase(&sweepreceipt.BranchWorkflowState{
			Phase: sweepreceipt.WorkflowPhaseS8B,
		}, nil)
		joinedAllowed := strings.Join(desc.AllowedActions, " | ")
		joinedForbidden := strings.Join(desc.ForbiddenActions, " | ")
		if !strings.Contains(joinedAllowed, "workflow task remove (unconfirmed clean)") {
			t.Fatalf("DescribeWorkflowPhase(S8B) allowed = %q, want unconfirmed clean", joinedAllowed)
		}
		if !strings.Contains(joinedForbidden, "removing owner_confirmed or non-clean tasks without workflow-override") {
			t.Fatalf("DescribeWorkflowPhase(S8B) forbidden = %q, want non-clean tasks", joinedForbidden)
		}
	})
}

func TestWorkflowBlueprintsAndHooksCLIRegressions(t *testing.T) {
	t.Run("FreezeConflictsWithSkipChecksAndNoPrescreens", func(t *testing.T) {
		repo := t.TempDir()
		home := t.TempDir()
		for _, tc := range []struct {
			flag string
			want string
		}{
			{"--skip-checks", "cannot combine --freeze with --skip-checks"},
			{"--no-prescreens", "cannot combine --freeze with --no-prescreens"},
		} {
			code, out, _ := runCLIForWorkflowTest(t, "sweep-prep", repo, "--home", home, "--freeze", tc.flag, "--json")
			if code == 0 || !strings.Contains(out, tc.want) {
				t.Errorf("sweep-prep --freeze %s = (code=%d, out=%s), want error containing %q", tc.flag, code, out, tc.want)
			}
		}
	})

	t.Run("HooksGuardAcceptsSubagentStopEvents", func(t *testing.T) {
		repo := t.TempDir()
		home := t.TempDir()
		for _, ev := range []string{"subagentStop", "subagent_stop"} {
			var stdout, stderr strings.Builder
			app := &App{
				Stdin:  strings.NewReader(fmt.Sprintf(`{"event":%q,"cwd":%q}`, ev, repo)),
				Stdout: &stdout,
				Stderr: &stderr,
			}
			code := app.Execute([]string{"hooks", "guard", repo, "--home", home, "--event", ev, "--json"})
			if code != 0 {
				t.Errorf("hooks guard --event %s failed code=%d stdout=%s stderr=%s", ev, code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("SkillsBlueprintsAcceptsHarnessFlag", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/bp\n\ngo 1.26.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, config.ConfigFilename), []byte("[stewardkit]\nprofile = \"strict\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		localCfg := `
[stewardkit.specialists.tier_map.claude]
standard = ["claude-sonnet-4-6 (medium)"]
flagship = ["claude-opus-4-6 (high)"]
domains = { security-audit = ["claude-sonnet-4-6 (medium)"] }

[stewardkit.specialists.tier_map.antigravity]
standard = ["Gemini Helium (Medium)"]
flagship = ["Gemini Neon (High)"]
`
		if err := os.WriteFile(filepath.Join(repo, config.LocalConfigFilename), []byte(localCfg), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := runCLIForWorkflowTest(t, "skills", "blueprints", "--repo", repo, "--home", home, "--harness", "antigravity", "--json")
		if code != 0 {
			t.Fatalf("skills blueprints --harness antigravity failed code=%d out=%s err=%s", code, out, errOut)
		}
		var payload struct {
			Blueprints []struct {
				Domain       string `json:"domain"`
				MinModelTier string `json:"min_model_tier"`
			} `json:"blueprints"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("decode JSON: %v", err)
		}
		found := false
		for _, bp := range payload.Blueprints {
			if bp.Domain == "security-audit" {
				found = true
				if bp.MinModelTier != "flagship" {
					t.Errorf("skills blueprints --harness antigravity security-audit min_model_tier = %q, want flagship", bp.MinModelTier)
				}
			}
		}
		if !found {
			t.Errorf("security-audit missing from blueprints JSON")
		}
	})

	t.Run("WorkflowTaskRecordHelpAndGlobalGitRoot", func(t *testing.T) {
		code, out, errOut := runCLIForWorkflowTest(t, "workflow", "task", "record", "--help")
		if code != 0 {
			t.Fatalf("workflow task record --help failed code=%d out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "Record a running, clean, or failed status for a tracked workflow task.") {
			t.Errorf("unexpected Short help: %s", out)
		}
		if !strings.Contains(out, "Task status (running, clean, or failed; required).") {
			t.Errorf("unexpected --status help: %s", out)
		}

		// Global Mode subdir should resolve git root for hook detection without erroring.
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		repo := filepath.Join(tmp, "repo")
		sub := filepath.Join(repo, "subpkg")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		initWorkflowGitRepo(t, repo, "main")
		commitWorkflowFile(t, repo, "subpkg/a.go", "package subpkg\n", "init")
		if out, err := exec.Command("git", "-C", repo, "switch", "-c", "feat/global-sub").CombinedOutput(); err != nil {
			t.Fatalf("git switch: %v\n%s", err, string(out))
		}
		code, out, errOut = runCLIForWorkflowTest(t, "workflow", "init", repo, "--home", home, "--mode", "detailed", "--json")
		if code != 0 {
			t.Fatalf("workflow init failed code=%d out=%s err=%s", code, out, errOut)
		}
		code, out, errOut = runCLIForWorkflowTest(t, "workflow", "task", "add", repo, "--home", home, "--id", "t1", "--slot", "in_loop", "--title", "Task 1", "--domain", "backend", "--json")
		if code != 0 {
			t.Fatalf("workflow task add failed code=%d out=%s err=%s", code, out, errOut)
		}
		for _, args := range [][]string{
			{"workflow", "confirm", repo, "--home", home, "--owner-approved", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S4", "--json"},
			{"workflow", "advance", repo, "--home", home, "--to", "S6", "--json"},
			{"sweep-prep", repo, "--home", home, "--base", "main", "--freeze", "--no-skills", "--json"},
			{"sweep-prep", repo, "--home", home, "--unfreeze", "--json"},
			{"sweep-stamp", repo, "--home", home, "--base", "main", "--pass", "code-review", "--agent-id", "cr-1", "--findings", "0", "--json"},
			{"sweep-stamp", repo, "--home", home, "--base", "main", "--pass", "security-audit", "--agent-id", "sa-1", "--findings", "0", "--severity-tally", "0/0/0/0", "--json"},
			{"sweep-stamp", repo, "--home", home, "--base", "main", "--pass", "performance-audit", "--agent-id", "pa-1", "--findings", "0", "--severity-tally", "0/0/0/0", "--json"},
			{"sweep-stamp", repo, "--home", home, "--base", "main", "--pass", "triage", "--agent-id", "tr-1", "--findings", "0", "--json"},
			{"sweep-verify", repo, "--home", home, "--base", "main", "--json"},
		} {
			code, out, errOut = runCLIForWorkflowTest(t, args...)
			if code != 0 {
				t.Fatalf("%v failed code=%d out=%s err=%s", args, code, out, errOut)
			}
		}
		code, out, errOut = runCLIForWorkflowTest(t, "workflow", "task", "record", sub, "--home", home, "--id", "t1", "--status", "clean", "--agent-id", "a1", "--json")
		if code != 0 {
			t.Fatalf("workflow task record from Global Mode subdir failed code=%d out=%s err=%s", code, out, errOut)
		}
	})

	t.Run("SweepStampFlagHelpAligned", func(t *testing.T) {
		code, out, errOut := runCLIForWorkflowTest(t, "sweep-stamp", "--help")
		if code != 0 {
			t.Fatalf("sweep-stamp --help failed code=%d out=%s err=%s", code, out, errOut)
		}
		if !strings.Contains(out, "specialists.model_routing!=inherit, and specialists.require_explicit_model=always") || strings.Contains(out, "or specialists.require_explicit_model=always") {
			t.Errorf("--fallback-reason help missing exact conjunctive routing/explicit-model conditions: %s", out)
		}
		if !strings.Contains(out, "required for security-audit and performance-audit when workflow.independent_triage=true") {
			t.Errorf("--severity-tally help missing independent_triage condition: %s", out)
		}
	})

	t.Run("HooksGuardAndSpecSaveFlagHelpAligned", func(t *testing.T) {
		code, out, errOut := runCLIForWorkflowTest(t, "hooks", "guard", "--help")
		if code != 0 {
			t.Fatalf("hooks guard --help failed code=%d out=%s err=%s", code, out, errOut)
		}
		wantGuardEvent := "Hook event name (PreToolUse, PostToolUse, Stop, subagentStop, or subagent_stop)."
		if !strings.Contains(out, wantGuardEvent) {
			t.Errorf("hooks guard --event help missing %q:\n%s", wantGuardEvent, out)
		}

		code, out, errOut = runCLIForWorkflowTest(t, "spec", "save", "--help")
		if code != 0 {
			t.Fatalf("spec save --help failed code=%d out=%s err=%s", code, out, errOut)
		}
		wantReason := "Concise reason for this spec revision (recommended on v2+; required on v2+ in hookless fallback when specialists.architect_provenance=enforce and spawn_log.json is unavailable)."
		if !strings.Contains(out, wantReason) {
			t.Errorf("spec save --reason help missing %q:\n%s", wantReason, out)
		}
		wantAgentID := "Authoring architect agent ID recorded in spec metadata (redacted; required in hookless fallback when specialists.architect_provenance=enforce and spawn_log.json is unavailable)."
		if !strings.Contains(out, wantAgentID) {
			t.Errorf("spec save --agent-id help missing %q:\n%s", wantAgentID, out)
		}
	})
}
