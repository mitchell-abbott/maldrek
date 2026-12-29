package hooks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mitchell-abbott/maldrek/v3/internal/fsutil"
)

func TestSubagentStopCanonicalHookCommands(t *testing.T) {
	t.Parallel()
	cpProfile, ok := flatJSONHarnessProfiles["copilot"]
	if !ok {
		t.Fatal("missing copilot flat harness profile")
	}
	foundCopilot := false
	for _, ev := range cpProfile.events {
		if ev.event == "subagentStop" {
			foundCopilot = true
			want := "maldrek hooks guard --event subagentStop --format copilot"
			if ev.command != want {
				t.Fatalf("copilot subagentStop command = %q, want %q", ev.command, want)
			}
		}
	}
	if !foundCopilot {
		t.Fatal("missing copilot subagentStop event entry")
	}

	foundHermes := false
	for _, ev := range canonicalHermesEvents {
		if ev.event == "subagent_stop" {
			foundHermes = true
			want := "maldrek hooks guard --event subagent_stop --format hermes"
			if ev.command != want {
				t.Fatalf("hermes subagent_stop command = %q, want %q", ev.command, want)
			}
		}
	}
	if !foundHermes {
		t.Fatal("missing hermes subagent_stop event entry")
	}
}

func TestResolveHermesHomeOverrideCustomHomeIsolation(t *testing.T) {
	customHome := t.TempDir()
	resolvedCustomHome, err := fsutil.ResolveExistingPrefix(customHome)
	if err != nil {
		t.Fatalf("ResolveExistingPrefix(customHome): %v", err)
	}
	outsideHermes := t.TempDir()
	insideHermes := filepath.Join(customHome, ".hermes")
	if err := os.MkdirAll(insideHermes, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HERMES_HOME", outsideHermes)
	if got := resolveHermesHomeOverride(HarnessHookOptions{HomeDir: customHome, UserLevel: true}, resolvedCustomHome); got != "" {
		t.Fatalf("expected ambient HERMES_HOME outside custom HomeDir to be ignored, got %q", got)
	}
	if got := resolveHermesHomeOverride(HarnessHookOptions{HomeDir: customHome, UserLevel: true, Env: map[string]string{"HERMES_HOME": outsideHermes}}, resolvedCustomHome); got != outsideHermes {
		t.Fatalf("expected explicit opts.Env HERMES_HOME to be honored, got %q", got)
	}
	t.Setenv("HERMES_HOME", insideHermes)
	if got := resolveHermesHomeOverride(HarnessHookOptions{HomeDir: customHome, UserLevel: true}, resolvedCustomHome); got != filepath.Clean(insideHermes) {
		t.Fatalf("expected HERMES_HOME inside custom HomeDir to be honored, got %q", got)
	}
}
