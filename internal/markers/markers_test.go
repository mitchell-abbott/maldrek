package markers_test

import (
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/mitchell-abbott/maldrek/v3/internal/markers"
)

func TestUpsertCreatesNewBlockWhenExistingIsEmpty(t *testing.T) {
	t.Parallel()

	got, err := markers.UpsertManagedBlock("", "## Rules\n- Keep it clean", "")
	if err != nil {
		t.Fatal(err)
	}
	want := markers.StartMarker + "\n## Rules\n- Keep it clean\n" + markers.EndMarker + "\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	// Empty block body yields adjacent start/end markers with trailing newline.
	emptyBody, err := markers.UpsertManagedBlock("", "\n\n", "")
	if err != nil {
		t.Fatal(err)
	}
	wantEmpty := markers.StartMarker + "\n" + markers.EndMarker + "\n"
	if emptyBody != wantEmpty {
		t.Errorf("empty body got %q, want %q", emptyBody, wantEmpty)
	}
}

func TestUpsertAppendsWhenMarkersAbsentPreservingExistingLines(t *testing.T) {
	t.Parallel()

	// No trailing newline.
	existing := "# My Project\nCustom line without trailing newline"
	got, err := markers.UpsertManagedBlock(existing, "Managed line", "")
	if err != nil {
		t.Fatal(err)
	}
	want := existing + "\n\n" + markers.StartMarker + "\nManaged line\n" + markers.EndMarker + "\n"
	if got != want {
		t.Errorf("no trailing nl: got %q, want %q", got, want)
	}

	// Single trailing newline.
	existingNL := "# My Project\nLine 2\n"
	gotNL, err := markers.UpsertManagedBlock(existingNL, "Managed line", "")
	if err != nil {
		t.Fatal(err)
	}
	wantNL := existingNL + "\n" + markers.StartMarker + "\nManaged line\n" + markers.EndMarker + "\n"
	if gotNL != wantNL {
		t.Errorf("single trailing nl: got %q, want %q", gotNL, wantNL)
	}

	// Double trailing newline (blank line already present).
	existingBlank := "# My Project\n\n"
	gotBlank, err := markers.UpsertManagedBlock(existingBlank, "Managed line", "")
	if err != nil {
		t.Fatal(err)
	}
	wantBlank := existingBlank + markers.StartMarker + "\nManaged line\n" + markers.EndMarker + "\n"
	if gotBlank != wantBlank {
		t.Errorf("double trailing nl: got %q, want %q", gotBlank, wantBlank)
	}
}

func TestUpsertReplacesOnlyManagedSpanPreservingBytesAndCRLF(t *testing.T) {
	t.Parallel()

	prefix := "Header line 1\r\nHeader line 2\r\n\r\n"
	suffix := "\r\nFooter untouched   \r\nTrailing notes\r\n"
	original := prefix + markers.StartMarker + "\nold body\n" + markers.EndMarker + suffix

	updated, err := markers.UpsertManagedBlock(original, "new body\nsecond line", "AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	want := prefix + markers.StartMarker + "\r\nnew body\r\nsecond line\r\n" + markers.EndMarker + suffix
	if updated != want {
		t.Errorf("got %q, want %q", updated, want)
	}
	if strings.Contains(strings.ReplaceAll(updated, "\r\n", ""), "\n") {
		t.Error("expected pure CRLF output with zero bare LF")
	}
}

func TestUpsertAppendPreservesCRLFDoubleNewlineWithoutExtraBlankLine(t *testing.T) {
	t.Parallel()

	existing := "# Header\r\nLine 2\r\n\r\n"
	got, err := markers.UpsertManagedBlock(existing, "Managed line\nSecond line", "")
	if err != nil {
		t.Fatal(err)
	}
	want := existing + markers.StartMarker + "\r\nManaged line\r\nSecond line\r\n" + markers.EndMarker + "\r\n"
	if got != want {
		t.Errorf("double CRLF: got %q, want %q", got, want)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Error("expected pure CRLF")
	}

	single := "# Header\r\nLine 2\r\n"
	gotSingle, err := markers.UpsertManagedBlock(single, "Managed line", "")
	if err != nil {
		t.Fatal(err)
	}
	wantSingle := single + "\r\n" + markers.StartMarker + "\r\nManaged line\r\n" + markers.EndMarker + "\r\n"
	if gotSingle != wantSingle {
		t.Errorf("single CRLF: got %q, want %q", gotSingle, wantSingle)
	}
	if strings.Contains(strings.ReplaceAll(gotSingle, "\r\n", ""), "\n") {
		t.Error("expected pure CRLF")
	}
}

func TestUpsertIsStrictlyIdempotent(t *testing.T) {
	t.Parallel()

	first, err := markers.UpsertManagedBlock("# Custom header\n", "Line A\nLine B", "CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	second, err := markers.UpsertManagedBlock(first, "Line A\nLine B", "CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Errorf("upsert not idempotent:\nfirst:  %q\nsecond: %q", first, second)
	}
}

func TestExtractManagedBlockReturnsInnerBodyOrFalse(t *testing.T) {
	t.Parallel()

	body, found, err := markers.ExtractManagedBlock("# Plain file without markers\n", "")
	if err != nil || found || body != "" {
		t.Fatalf("plain file: got (%q, %v, %v), want (\"\", false, nil)", body, found, err)
	}

	docLF := "before\n" + markers.StartMarker + "\nalpha\nbeta\n" + markers.EndMarker + "\nafter\n"
	body, found, err = markers.ExtractManagedBlock(docLF, "")
	if err != nil || !found || body != "alpha\nbeta" {
		t.Fatalf("LF block: got (%q, %v, %v), want (\"alpha\\nbeta\", true, nil)", body, found, err)
	}

	docCRLF := "before\r\n" + markers.StartMarker + "\r\nalpha\r\nbeta\r\n" + markers.EndMarker + "\r\nafter\r\n"
	body, found, err = markers.ExtractManagedBlock(docCRLF, "")
	if err != nil || !found || body != "alpha\r\nbeta" {
		t.Fatalf("CRLF block: got (%q, %v, %v), want (\"alpha\\r\\nbeta\", true, nil)", body, found, err)
	}
}

func TestMalformedMarkersReturnMarkerErrorWithFilenameAndLineNumbers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		badText      string
		wantFragment string
	}{
		{
			name:         "unclosed start",
			badText:      "line1\n" + markers.StartMarker + "\nno close here\n",
			wantFragment: "AGENTS.md: unclosed start marker",
		},
		{
			name:         "stray end",
			badText:      "line1\nline2\n" + markers.EndMarker + "\n",
			wantFragment: "AGENTS.md: stray end marker",
		},
		{
			name:         "reversed markers",
			badText:      markers.EndMarker + "\nmiddle\n" + markers.StartMarker + "\n",
			wantFragment: "AGENTS.md: reversed markers",
		},
		{
			name:         "duplicate start",
			badText:      markers.StartMarker + "\na\n" + markers.StartMarker + "\nb\n" + markers.EndMarker + "\n",
			wantFragment: "AGENTS.md: duplicate start marker",
		},
		{
			name:         "duplicate end",
			badText:      markers.StartMarker + "\na\n" + markers.EndMarker + "\n" + markers.EndMarker + "\n",
			wantFragment: "AGENTS.md: duplicate end marker",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := markers.ValidateMarkers(tc.badText, "AGENTS.md")
			var me *markers.MarkerError
			if !errors.As(err, &me) {
				t.Fatalf("ValidateMarkers error = %T (%v), want *MarkerError", err, err)
			}
			msg := me.Error()
			if !strings.Contains(msg, tc.wantFragment) {
				t.Errorf("error %q missing fragment %q", msg, tc.wantFragment)
			}
			hasDigit := false
			for _, r := range msg {
				if unicode.IsDigit(r) {
					hasDigit = true
					break
				}
			}
			if !hasDigit {
				t.Errorf("error %q should include line numbers", msg)
			}

			if _, err := markers.UpsertManagedBlock(tc.badText, "replacement", "AGENTS.md"); !errors.As(err, &me) {
				t.Errorf("UpsertManagedBlock error = %v, want *MarkerError", err)
			}
			if _, _, err := markers.RemoveManagedBlock(tc.badText, "AGENTS.md"); !errors.As(err, &me) {
				t.Errorf("RemoveManagedBlock error = %v, want *MarkerError", err)
			}
		})
	}

	// Nested marker inside blockBody fails closed.
	var me *markers.MarkerError
	if _, err := markers.UpsertManagedBlock("", "nested "+markers.StartMarker, "AGENTS.md"); !errors.As(err, &me) {
		t.Errorf("nested start marker error = %v, want *MarkerError", err)
	}
	if _, err := markers.UpsertManagedBlock("", "nested "+markers.EndMarker, ""); !errors.As(err, &me) || !strings.Contains(me.Error(), "<string>:") {
		t.Errorf("default pathLabel error = %v, want *MarkerError with <string>:", err)
	}
}

func TestRemoveManagedBlockPreservesEOLAndHandlesAllPositions(t *testing.T) {
	t.Parallel()

	// 1. Absent block returns untouched with removed=false.
	plain := "# User Rules\nKeep me.\n"
	updated, removed, err := markers.RemoveManagedBlock(plain, "")
	if err != nil || removed || updated != plain {
		t.Fatalf("absent: got (%q, %v, %v)", updated, removed, err)
	}

	// 2. Standalone block becomes empty string.
	onlyBlock, err := markers.UpsertManagedBlock("", "Line A\nLine B", "")
	if err != nil {
		t.Fatal(err)
	}
	updated, removed, err = markers.RemoveManagedBlock(onlyBlock, "")
	if err != nil || !removed || updated != "" {
		t.Fatalf("standalone: got (%q, %v, %v), want (\"\", true, nil)", updated, removed, err)
	}

	// 3. Header + block round-trips back to header (LF & CRLF).
	withHeaderLF, err := markers.UpsertManagedBlock("# Header\nKeep.\n", "Managed", "")
	if err != nil {
		t.Fatal(err)
	}
	updated, removed, err = markers.RemoveManagedBlock(withHeaderLF, "")
	if err != nil || !removed || updated != "# Header\nKeep.\n" {
		t.Errorf("header LF: got (%q, %v, %v)", updated, removed, err)
	}

	withHeaderCRLF, err := markers.UpsertManagedBlock("# Header\r\nKeep.\r\n", "Managed", "")
	if err != nil {
		t.Fatal(err)
	}
	updated, removed, err = markers.RemoveManagedBlock(withHeaderCRLF, "")
	if err != nil || !removed || updated != "# Header\r\nKeep.\r\n" {
		t.Errorf("header CRLF: got (%q, %v, %v)", updated, removed, err)
	}

	// 4. Block + footer strips leading blank lines cleanly.
	withFooter := markers.StartMarker + "\nManaged\n" + markers.EndMarker + "\n\n# Footer\nEnd.\n"
	updated, removed, err = markers.RemoveManagedBlock(withFooter, "")
	if err != nil || !removed || updated != "# Footer\nEnd.\n" {
		t.Errorf("block+footer: got (%q, %v, %v)", updated, removed, err)
	}

	// 5. Header + block + footer collapses extra blank lines at splice boundary (LF & CRLF).
	middleLF := "# Header\n\n" + markers.StartMarker + "\nManaged\n" + markers.EndMarker + "\n\n# Footer\n"
	updated, removed, err = markers.RemoveManagedBlock(middleLF, "")
	if err != nil || !removed || updated != "# Header\n\n# Footer\n" {
		t.Errorf("middle LF: got (%q, %v, %v)", updated, removed, err)
	}

	middleCRLF := "# Header\r\n\r\n" + markers.StartMarker + "\r\nManaged\r\n" + markers.EndMarker + "\r\n\r\n# Footer\r\n"
	updated, removed, err = markers.RemoveManagedBlock(middleCRLF, "")
	if err != nil || !removed || updated != "# Header\r\n\r\n# Footer\r\n" {
		t.Errorf("middle CRLF: got (%q, %v, %v)", updated, removed, err)
	}
	if strings.Contains(strings.ReplaceAll(updated, "\r\n", ""), "\n") {
		t.Error("expected pure CRLF after removal")
	}

	// 6. Tight splice without blank lines stays tight.
	tight := "Line 1\n" + markers.StartMarker + "\nManaged\n" + markers.EndMarker + "\nLine 2\n"
	updated, removed, err = markers.RemoveManagedBlock(tight, "")
	if err != nil || !removed || updated != "Line 1\nLine 2\n" {
		t.Errorf("tight: got (%q, %v, %v)", updated, removed, err)
	}
}

func TestMarkersIgnoreInlineProseAndFencedCodeBlocks(t *testing.T) {
	t.Parallel()

	proseAndFences := "# Repo Docs\n\n" +
		"Maldrek wraps blocks between `" + markers.StartMarker + "` and `" + markers.EndMarker + "` inline.\n\n" +
		"```markdown\n" +
		markers.StartMarker + "\n" +
		"example inside backtick fence\n" +
		markers.EndMarker + "\n" +
		"```\n\n" +
		"   ~~~~html\n" +
		markers.StartMarker + "\n" +
		"unclosed example inside tilde fence\n" +
		"   ~~~~\n\n" +
		"````markdown\n" +
		"```text\n" +
		markers.EndMarker + "\n" +
		"```\n" +
		"````\n"

	if err := markers.ValidateMarkers(proseAndFences, "AGENTS.md"); err != nil {
		t.Fatalf("unexpected error on prose+fences: %v", err)
	}
	if markers.HasMarkers(proseAndFences) {
		t.Error("HasMarkers should be false when markers only appear in prose/fences")
	}
	if _, found, err := markers.ExtractManagedBlock(proseAndFences, "AGENTS.md"); err != nil || found {
		t.Fatalf("ExtractManagedBlock = (_, %v, %v), want false/nil", found, err)
	}
	if stripped, removed, err := markers.RemoveManagedBlock(proseAndFences, "AGENTS.md"); err != nil || removed || stripped != proseAndFences {
		t.Fatalf("RemoveManagedBlock = (%q, %v, %v), want untouched/false", stripped, removed, err)
	}

	appended, err := markers.UpsertManagedBlock(proseAndFences, "Real managed body", "AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !markers.HasMarkers(appended) {
		t.Error("expected HasMarkers true after upsert")
	}
	body, found, err := markers.ExtractManagedBlock(appended, "AGENTS.md")
	if err != nil || !found || body != "Real managed body" {
		t.Fatalf("extracted = (%q, %v, %v), want Real managed body", body, found, err)
	}

	updated, err := markers.UpsertManagedBlock(appended, "Updated managed body", "AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	body, found, err = markers.ExtractManagedBlock(updated, "AGENTS.md")
	if err != nil || !found || body != "Updated managed body" {
		t.Fatalf("updated extracted = (%q, %v, %v)", body, found, err)
	}
	if !strings.Contains(updated, "example inside backtick fence") || !strings.Contains(updated, "unclosed example inside tilde fence") {
		t.Error("fenced examples were unexpectedly modified")
	}

	stripped, removed, err := markers.RemoveManagedBlock(updated, "AGENTS.md")
	if err != nil || !removed || stripped != proseAndFences {
		t.Errorf("removal did not restore original byte-for-byte:\ngot:  %q\nwant: %q", stripped, proseAndFences)
	}

	// Standalone markers with horizontal whitespace outside fences are recognized.
	spaced := "Header\n  " + markers.StartMarker + "  \nbody\n\t" + markers.EndMarker + "\t\nFooter\n"
	body, found, err = markers.ExtractManagedBlock(spaced, "")
	if err != nil || !found || body != "body" {
		t.Errorf("spaced markers extract = (%q, %v, %v), want body", body, found, err)
	}
	stripped, removed, err = markers.RemoveManagedBlock(spaced, "")
	if err != nil || !removed || stripped != "Header\nFooter\n" {
		t.Errorf("spaced markers remove = (%q, %v, %v), want Header\\nFooter\\n", stripped, removed, err)
	}

	// Shared exported CommonMark fence helpers preserve exact 0-3 indent,
	// >=3 char run, backtick-in-info-string rejection, and closing semantics.
	t.Run("ExportedCommonMarkCodeFenceHelpers", func(t *testing.T) {
		openCases := []struct {
			line   string
			wantCh byte
			wantN  int
			wantOK bool
		}{
			{"```go", '`', 3, true},
			{"   ````markdown", '`', 4, true},
			{"    ```go", 0, 0, false},
			{"``go", 0, 0, false},
			{"```go `bad`", 0, 0, false},
			{"~~~text `ok`", '~', 3, true},
			{"  ~~~~", '~', 4, true},
			{"    ~~~", 0, 0, false},
			{"plain text", 0, 0, false},
		}
		for _, tc := range openCases {
			ch, n, ok := markers.ParseCodeFenceOpen(tc.line)
			if ch != tc.wantCh || n != tc.wantN || ok != tc.wantOK {
				t.Errorf("ParseCodeFenceOpen(%q) = (%q, %d, %v), want (%q, %d, %v)", tc.line, ch, n, ok, tc.wantCh, tc.wantN, tc.wantOK)
			}
		}

		closeCases := []struct {
			line   string
			ch     byte
			minLen int
			want   bool
		}{
			{"```", '`', 3, true},
			{"   ```` \t ", '`', 3, true},
			{"    ```", '`', 3, false},
			{"```", '`', 4, false},
			{"``` info", '`', 3, false},
			{"~~~", '`', 3, false},
			{" ~~~~  ", '~', 4, true},
		}
		for _, tc := range closeCases {
			if got := markers.IsCodeFenceClose(tc.line, tc.ch, tc.minLen); got != tc.want {
				t.Errorf("IsCodeFenceClose(%q, %q, %d) = %v, want %v", tc.line, tc.ch, tc.minLen, got, tc.want)
			}
		}
	})
}

func TestLegacyMarkerHelpers(t *testing.T) {
	t.Parallel()
	fencedExample := strings.Join([]string{
		"```markdown",
		markers.LegacyStartMarker,
		"example",
		markers.LegacyEndMarker,
		"```",
	}, "\n")

	t.Run("ignores_fenced_legacy_markers", func(t *testing.T) {
		doc := "# Docs\n" + fencedExample + "\n"
		if markers.HasLegacyMarkers(doc) {
			t.Fatalf("HasLegacyMarkers should ignore fenced legacy markers")
		}
		swapped, changed := markers.SwapLegacyMarkers(doc)
		if changed || swapped != doc {
			t.Fatalf("SwapLegacyMarkers modified fenced example: changed=%v", changed)
		}
		removed, didRemove, err := markers.RemoveLegacyManagedBlock(doc, "doc.md")
		if err != nil || didRemove || removed != doc {
			t.Fatalf("RemoveLegacyManagedBlock modified fenced example: didRemove=%v err=%v", didRemove, err)
		}
	})

	t.Run("swaps_standalone_preserves_fenced_and_crlf", func(t *testing.T) {
		doc := "# Header\r\n" +
			strings.ReplaceAll(fencedExample, "\n", "\r\n") + "\r\n" +
			markers.LegacyStartMarker + "\r\nbody\r\n" + markers.LegacyEndMarker + "\r\n"
		if !markers.HasLegacyMarkers(doc) {
			t.Fatalf("HasLegacyMarkers = false, want true")
		}
		swapped, changed := markers.SwapLegacyMarkers(doc)
		if !changed {
			t.Fatalf("SwapLegacyMarkers changed = false, want true")
		}
		if !strings.Contains(swapped, markers.StartMarker+"\r\nbody\r\n"+markers.EndMarker) {
			t.Fatalf("expected swapped maldrek block with CRLF, got %q", swapped)
		}
		if !strings.Contains(swapped, strings.ReplaceAll(fencedExample, "\n", "\r\n")) {
			t.Fatalf("fenced legacy example was mutated: %q", swapped)
		}
	})

	t.Run("skips_swap_when_maldrek_markers_exist", func(t *testing.T) {
		doc := markers.StartMarker + "\nm\n" + markers.EndMarker + "\n" + markers.LegacyStartMarker + "\ns\n" + markers.LegacyEndMarker + "\n"
		swapped, changed := markers.SwapLegacyMarkers(doc)
		if changed || swapped != doc {
			t.Fatalf("SwapLegacyMarkers should skip when Maldrek markers already exist")
		}
	})

	t.Run("remove_legacy_block_and_malformed_error", func(t *testing.T) {
		doc := "before\r\n\r\n" + markers.LegacyStartMarker + "\r\nold\r\n" + markers.LegacyEndMarker + "\r\n\r\nafter\r\n"
		got, removed, err := markers.RemoveLegacyManagedBlock(doc, "rule.md")
		if err != nil || !removed {
			t.Fatalf("RemoveLegacyManagedBlock: removed=%v err=%v", removed, err)
		}
		if got != "before\r\n\r\nafter\r\n" {
			t.Fatalf("unexpected removed result: %q", got)
		}
		onlyBlock, removed, err := markers.RemoveLegacyManagedBlock(markers.LegacyStartMarker+"\nx\n"+markers.LegacyEndMarker+"\n", "rule.md")
		if err != nil || !removed || onlyBlock != "" {
			t.Fatalf("only-block removal: got=%q removed=%v err=%v", onlyBlock, removed, err)
		}
		if _, _, err := markers.RemoveLegacyManagedBlock(markers.LegacyStartMarker+"\nunclosed\n", "rule.md"); err == nil {
			t.Fatalf("expected *MarkerError for unclosed legacy marker")
		} else if !strings.Contains(err.Error(), markers.LegacyStartMarker) {
			t.Fatalf("expected legacy marker in error message, got %v", err)
		}
	})
}

func TestPrepareLegacyMarkersForUpsert(t *testing.T) {
	t.Parallel()

	canonBlock := markers.StartMarker + "\ncanon\n" + markers.EndMarker + "\n"
	legBlock := markers.LegacyStartMarker + "\nlegacy\n" + markers.LegacyEndMarker + "\n"
	malformedCanon := markers.StartMarker + "\nunclosed canon\n"

	malformedLegacyShapes := []struct {
		name         string
		body         string
		wantFragment string
	}{
		{"unclosed_start", markers.LegacyStartMarker + "\nbody\n", "unclosed start marker"},
		{"stray_end", "body\n" + markers.LegacyEndMarker + "\n", "stray end marker"},
		{"reversed", markers.LegacyEndMarker + "\nmid\n" + markers.LegacyStartMarker + "\n", "reversed markers"},
		{"duplicate_start", markers.LegacyStartMarker + "\na\n" + markers.LegacyStartMarker + "\nb\n" + markers.LegacyEndMarker + "\n", "duplicate start marker"},
		{"duplicate_end", markers.LegacyStartMarker + "\na\n" + markers.LegacyEndMarker + "\n" + markers.LegacyEndMarker + "\n", "duplicate end marker"},
	}

	t.Run("absent_absent", func(t *testing.T) {
		doc := "# Plain\nUser prose.\n"
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		if err != nil || got != doc {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, doc)
		}
	})

	t.Run("absent_valid_swaps_in_place", func(t *testing.T) {
		doc := "# Header\n" + legBlock + "# Footer\n"
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		want := "# Header\n" + markers.StartMarker + "\nlegacy\n" + markers.EndMarker + "\n# Footer\n"
		if err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
	})

	t.Run("absent_malformed_fails_closed", func(t *testing.T) {
		for _, tc := range malformedLegacyShapes {
			t.Run(tc.name, func(t *testing.T) {
				var me *markers.MarkerError
				_, err := markers.PrepareLegacyMarkersForUpsert("# Header\n"+tc.body, "AGENTS.md")
				if !errors.As(err, &me) || !strings.Contains(me.Error(), tc.wantFragment) {
					t.Fatalf("err = %v, want *MarkerError containing %q", err, tc.wantFragment)
				}
			})
		}
	})

	t.Run("valid_absent", func(t *testing.T) {
		doc := "# Header\n" + canonBlock
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		if err != nil || got != doc {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, doc)
		}
	})

	t.Run("valid_valid_disjoint_canonical_first", func(t *testing.T) {
		doc := "# Header\n\n" + canonBlock + "\n" + legBlock
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		want := "# Header\n\n" + canonBlock
		if err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
	})

	t.Run("valid_valid_disjoint_legacy_first", func(t *testing.T) {
		doc := legBlock + "\n" + canonBlock + "\n# Footer\n"
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		want := canonBlock + "\n# Footer\n"
		if err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
	})

	t.Run("valid_valid_disjoint_adjacent", func(t *testing.T) {
		doc := canonBlock + legBlock
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		if err != nil || got != canonBlock {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, canonBlock)
		}
	})

	t.Run("valid_valid_overlapping_and_interleaved", func(t *testing.T) {
		cases := []struct {
			name string
			doc  string
		}{
			{
				name: "interleaved_canon_first",
				doc:  markers.StartMarker + "\na\n" + markers.LegacyStartMarker + "\nb\n" + markers.EndMarker + "\nc\n" + markers.LegacyEndMarker + "\n",
			},
			{
				name: "interleaved_legacy_first",
				doc:  markers.LegacyStartMarker + "\na\n" + markers.StartMarker + "\nb\n" + markers.LegacyEndMarker + "\nc\n" + markers.EndMarker + "\n",
			},
			{
				name: "legacy_nested_in_canonical",
				doc:  markers.StartMarker + "\na\n" + markers.LegacyStartMarker + "\nb\n" + markers.LegacyEndMarker + "\nc\n" + markers.EndMarker + "\n",
			},
			{
				name: "canonical_nested_in_legacy",
				doc:  markers.LegacyStartMarker + "\na\n" + markers.StartMarker + "\nb\n" + markers.EndMarker + "\nc\n" + markers.LegacyEndMarker + "\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var me *markers.MarkerError
				_, err := markers.PrepareLegacyMarkersForUpsert(tc.doc, "AGENTS.md")
				if !errors.As(err, &me) || !strings.Contains(me.Error(), "overlapping canonical and legacy") {
					t.Fatalf("err = %v, want *MarkerError about overlapping canonical and legacy", err)
				}
			})
		}
	})

	t.Run("valid_malformed_fails_closed", func(t *testing.T) {
		for _, tc := range malformedLegacyShapes {
			t.Run(tc.name, func(t *testing.T) {
				var me *markers.MarkerError
				_, err := markers.PrepareLegacyMarkersForUpsert(canonBlock+"\n"+tc.body, "AGENTS.md")
				if !errors.As(err, &me) || !strings.Contains(me.Error(), tc.wantFragment) {
					t.Fatalf("err = %v, want *MarkerError containing %q", err, tc.wantFragment)
				}
			})
		}
	})

	t.Run("malformed_absent_fails_closed", func(t *testing.T) {
		var me *markers.MarkerError
		_, err := markers.PrepareLegacyMarkersForUpsert(malformedCanon, "AGENTS.md")
		if !errors.As(err, &me) || !strings.Contains(me.Error(), markers.StartMarker) {
			t.Fatalf("err = %v, want *MarkerError for canonical marker", err)
		}
	})

	t.Run("malformed_valid_fails_closed_on_canonical_first", func(t *testing.T) {
		var me *markers.MarkerError
		_, err := markers.PrepareLegacyMarkersForUpsert(malformedCanon+"\n"+legBlock, "AGENTS.md")
		if !errors.As(err, &me) || !strings.Contains(me.Error(), markers.StartMarker) {
			t.Fatalf("err = %v, want *MarkerError for canonical marker", err)
		}
	})

	t.Run("malformed_malformed_fails_closed_on_canonical_first", func(t *testing.T) {
		var me *markers.MarkerError
		_, err := markers.PrepareLegacyMarkersForUpsert(malformedCanon+"\n"+markers.LegacyEndMarker+"\n", "AGENTS.md")
		if !errors.As(err, &me) || !strings.Contains(me.Error(), markers.StartMarker) {
			t.Fatalf("err = %v, want *MarkerError for canonical marker", err)
		}
	})

	t.Run("preserves_crlf_on_swap_and_dual_removal", func(t *testing.T) {
		onlyLegacyCRLF := "# Header\r\n" + markers.LegacyStartMarker + "\r\nlegacy\r\n" + markers.LegacyEndMarker + "\r\n# Footer\r\n"
		swapped, err := markers.PrepareLegacyMarkersForUpsert(onlyLegacyCRLF, "AGENTS.md")
		wantSwapped := "# Header\r\n" + markers.StartMarker + "\r\nlegacy\r\n" + markers.EndMarker + "\r\n# Footer\r\n"
		if err != nil || swapped != wantSwapped {
			t.Fatalf("swap CRLF got (%q, %v), want (%q, nil)", swapped, err, wantSwapped)
		}
		if strings.Contains(strings.ReplaceAll(swapped, "\r\n", ""), "\n") {
			t.Error("expected pure CRLF after swap")
		}

		dualCRLF := "# Header\r\n\r\n" +
			markers.StartMarker + "\r\ncanon\r\n" + markers.EndMarker + "\r\n\r\n" +
			markers.LegacyStartMarker + "\r\nlegacy\r\n" + markers.LegacyEndMarker + "\r\n"
		cleaned, err := markers.PrepareLegacyMarkersForUpsert(dualCRLF, "AGENTS.md")
		wantCleaned := "# Header\r\n\r\n" + markers.StartMarker + "\r\ncanon\r\n" + markers.EndMarker + "\r\n"
		if err != nil || cleaned != wantCleaned {
			t.Fatalf("dual CRLF got (%q, %v), want (%q, nil)", cleaned, err, wantCleaned)
		}
		if strings.Contains(strings.ReplaceAll(cleaned, "\r\n", ""), "\n") {
			t.Error("expected pure CRLF after dual removal")
		}
	})

	t.Run("ignores_fenced_code_blocks", func(t *testing.T) {
		doc := "# Docs\n" +
			"```markdown\n" +
			markers.LegacyStartMarker + "\n" +
			"unclosed example inside backtick fence\n" +
			"```\n\n" +
			"~~~html\n" +
			markers.LegacyEndMarker + "\n" +
			markers.LegacyStartMarker + "\n" +
			"reversed example inside tilde fence\n" +
			"~~~\n"
		got, err := markers.PrepareLegacyMarkersForUpsert(doc, "AGENTS.md")
		if err != nil || got != doc {
			t.Fatalf("fenced doc got (%q, %v), want unchanged (%q, nil)", got, err, doc)
		}
	})

	t.Run("default_path_label_on_overlap", func(t *testing.T) {
		doc := markers.StartMarker + "\n" + markers.LegacyStartMarker + "\n" + markers.EndMarker + "\n" + markers.LegacyEndMarker + "\n"
		var me *markers.MarkerError
		_, err := markers.PrepareLegacyMarkersForUpsert(doc, "")
		if !errors.As(err, &me) || !strings.Contains(me.Error(), "<string>:") {
			t.Fatalf("err = %v, want *MarkerError with <string>:", err)
		}
	})
}
