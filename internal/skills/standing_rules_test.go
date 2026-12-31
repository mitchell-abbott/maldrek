package skills

import (
	"slices"
	"testing"
)

func TestBlueprintStandingRulesCoverage(t *testing.T) {
	t.Parallel()

	// All shell-executing blueprints must carry standaloneCommandGuardrail in WorkflowGuardrails.
	standaloneRequired := []string{
		"git-workflow", "coordinator", "verifier", "release-manager", "debugger",
		"refactoring", "documentation", "specialist-author",
		"systems-cli", "ai-ml", "api-design", "desktop", "data-engineering",
		"accessibility", "observability", "prompt-engineering", "backend",
		"frontend", "database", "mobile", "game-dev", "devops", "testing",
	}
	for _, dom := range standaloneRequired {
		bp, ok := canonicalBlueprints[dom]
		if !ok {
			t.Errorf("missing canonical blueprint %q", dom)
			continue
		}
		if !slices.Contains(bp.WorkflowGuardrails, standaloneCommandGuardrail) {
			t.Errorf("blueprint %q missing standaloneCommandGuardrail in WorkflowGuardrails", dom)
		}
	}

	// Build/dependency/review/coordinator blueprints must carry noMonkeyPatchLockfilesGuardrail.
	lockfileRequired := []string{
		"coordinator", "code-review", "security-audit", "release-manager",
		"verifier", "refactoring", "debugger",
		"backend", "frontend", "systems-cli", "mobile", "devops", "testing",
		"ai-ml", "api-design", "desktop", "data-engineering", "game-dev",
		"observability", "database",
	}
	for _, dom := range lockfileRequired {
		bp, ok := canonicalBlueprints[dom]
		if !ok {
			t.Errorf("missing canonical blueprint %q", dom)
			continue
		}
		if !slices.Contains(bp.WorkflowGuardrails, noMonkeyPatchLockfilesGuardrail) {
			t.Errorf("blueprint %q missing noMonkeyPatchLockfilesGuardrail in WorkflowGuardrails", dom)
		}
	}
}
