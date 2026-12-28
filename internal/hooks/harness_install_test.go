package hooks

import (
	"testing"
)

func TestSubagentStopCanonicalHookCommands(t *testing.T) {
	cpProfile, ok := flatJSONHarnessProfiles["copilot"]
	if !ok {
		t.Fatal("missing copilot flat harness profile")
	}
	foundCopilot := false
	for _, ev := range cpProfile.events {
		if ev.event == "subagentStop" {
			foundCopilot = true
			want := "stewardkit hooks guard --event subagentStop --format copilot"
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
			want := "stewardkit hooks guard --event subagent_stop --format hermes"
			if ev.command != want {
				t.Fatalf("hermes subagent_stop command = %q, want %q", ev.command, want)
			}
		}
	}
	if !foundHermes {
		t.Fatal("missing hermes subagent_stop event entry")
	}
}
