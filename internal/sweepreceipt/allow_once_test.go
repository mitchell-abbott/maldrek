package sweepreceipt

import (
	"context"
	"testing"
	"time"

	"github.com/mitchell-abbott/stewardkit/internal/config"
)

func TestAllowOnceOwnerOnlyIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, home, cfg := initTestRepo(t, "strict", "subagents")

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	// Pure matcher contract (K2 + Catch A).
	if allowOnceTokenMatchesAction(AllowActionAll, AllowActionWorkflowOverride) {
		t.Fatalf("allowOnceTokenMatchesAction(all, workflow-override) = true, want false")
	}
	if !allowOnceTokenMatchesAction(AllowActionWorkflowOverride, AllowActionWorkflowOverride) {
		t.Fatalf("allowOnceTokenMatchesAction(workflow-override, workflow-override) = false, want true")
	}
	if !allowOnceTokenMatchesAction(AllowActionAll, AllowActionLeadEdit) {
		t.Fatalf("allowOnceTokenMatchesAction(all, lead-edit) = false, want true")
	}
	if !allowOnceTokenMatchesAction(AllowActionAll, AllowActionArchitectSpec) {
		t.Fatalf("allowOnceTokenMatchesAction(all, architect-spec) = false, want true")
	}

	loc, _, err := resolveStoreLocationForMode(repo, cfg.Mode, config.ResolveOptions{HomeDir: home})
	if err != nil {
		t.Fatalf("resolveStoreLocationForMode: %v", err)
	}

	// Grant an --action all token and verify it cannot peek or consume workflow-override.
	if _, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionAll,
		Reason:  "broad non-owner override",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(all): %v", err)
	}
	valid, err := peekAllowOnceValid(ctx, loc, AllowActionWorkflowOverride, nowFn)
	if err != nil || valid {
		t.Fatalf("peekAllowOnceValid(workflow-override with all token) = (%v, %v), want (false, nil)", valid, err)
	}
	res, err := ConsumeAllowOnce(ctx, repo, AllowActionWorkflowOverride, AllowOnceOptions{
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	})
	if err != nil || res.Consumed {
		t.Fatalf("ConsumeAllowOnce(workflow-override with all token) = (%+v, %v), want Consumed=false", res, err)
	}

	// Verify the untouched --action all token still peeks and consumes for non-owner-only lead-edit.
	valid, err = peekAllowOnceValid(ctx, loc, AllowActionLeadEdit, nowFn)
	if err != nil || !valid {
		t.Fatalf("peekAllowOnceValid(lead-edit with all token) = (%v, %v), want (true, nil)", valid, err)
	}
	res, err = ConsumeAllowOnce(ctx, repo, AllowActionLeadEdit, AllowOnceOptions{
		HomeDir:         home,
		Config:          cfg,
		CallFingerprint: "fp-lead-1",
		Now:             nowFn,
	})
	if err != nil || !res.Consumed {
		t.Fatalf("ConsumeAllowOnce(lead-edit with all token) = (%+v, %v), want Consumed=true", res, err)
	}
	// Already-marked grace check also rejects workflow-override even with matching fingerprint.
	res, err = ConsumeAllowOnce(ctx, repo, AllowActionWorkflowOverride, AllowOnceOptions{
		HomeDir:         home,
		Config:          cfg,
		CallFingerprint: "fp-lead-1",
		Now:             func() time.Time { return now.Add(time.Second) },
	})
	if err != nil || res.Consumed {
		t.Fatalf("ConsumeAllowOnce(workflow-override grace replay with all token) = (%+v, %v), want Consumed=false", res, err)
	}

	// Exact workflow-override grant peeks and consumes cleanly.
	if _, err := GrantAllowOnce(ctx, repo, AllowOnceOptions{
		Action:  AllowActionWorkflowOverride,
		Reason:  "owner terminal waiver",
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	}); err != nil {
		t.Fatalf("GrantAllowOnce(workflow-override): %v", err)
	}
	valid, err = peekAllowOnceValid(ctx, loc, AllowActionWorkflowOverride, nowFn)
	if err != nil || !valid {
		t.Fatalf("peekAllowOnceValid(workflow-override exact) = (%v, %v), want (true, nil)", valid, err)
	}
	res, err = ConsumeAllowOnce(ctx, repo, AllowActionWorkflowOverride, AllowOnceOptions{
		HomeDir: home,
		Config:  cfg,
		Now:     nowFn,
	})
	if err != nil || !res.Consumed {
		t.Fatalf("ConsumeAllowOnce(workflow-override exact) = (%+v, %v), want Consumed=true", res, err)
	}
}
