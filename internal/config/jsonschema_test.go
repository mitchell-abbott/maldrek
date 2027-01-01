package config

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var updateSchemas = flag.Bool("update-schemas", false, "regenerate committed JSON Schema files under site/public/schemas/")

func collectSchemaLeafKeys(t *testing.T, raw []byte) map[string]bool {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal schema JSON: %v", err)
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok {
		t.Fatalf("root schema missing properties object")
	}
	mk, ok := props["maldrek"].(map[string]any)
	if !ok {
		t.Fatalf("root schema missing properties.maldrek object")
	}
	mkProps, ok := mk["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties.maldrek missing properties object")
	}

	keys := make(map[string]bool)
	for k, v := range mkProps {
		obj, isObj := v.(map[string]any)
		if isObj && obj["type"] == "object" {
			subProps, hasSub := obj["properties"].(map[string]any)
			if hasSub && k != "tier_map" {
				for sk := range subProps {
					keys[k+"."+sk] = true
				}
				continue
			}
		}
		if k == "specialists" {
			subProps, _ := obj["properties"].(map[string]any)
			for sk := range subProps {
				keys[k+"."+sk] = true
			}
			continue
		}
		keys[k] = true
	}
	return keys
}

func collectSchemaDescriptions(t *testing.T, v any, out *[]string) {
	t.Helper()
	switch node := v.(type) {
	case map[string]any:
		if desc, ok := node["description"].(string); ok {
			*out = append(*out, desc)
		}
		if title, ok := node["title"].(string); ok {
			*out = append(*out, title)
		}
		for _, child := range node {
			collectSchemaDescriptions(t, child, out)
		}
	case []any:
		for _, child := range node {
			collectSchemaDescriptions(t, child, out)
		}
	}
}

func assertAdditionalPropertiesFalseRecursive(t *testing.T, path string, obj map[string]any) {
	t.Helper()
	if obj["type"] == "object" {
		if _, hasProps := obj["properties"]; hasProps {
			ap, ok := obj["additionalProperties"].(bool)
			if !ok || ap {
				t.Errorf("%s must set additionalProperties: false", path)
			}
		}
	}
	if props, ok := obj["properties"].(map[string]any); ok {
		for k, v := range props {
			if child, ok := v.(map[string]any); ok {
				assertAdditionalPropertiesFalseRecursive(t, path+".properties."+k, child)
			}
		}
	}
	if defs, ok := obj["$defs"].(map[string]any); ok {
		for k, v := range defs {
			if child, ok := v.(map[string]any); ok {
				assertAdditionalPropertiesFalseRecursive(t, path+".$defs."+k, child)
			}
		}
	}
}

func TestGeneratedJSONSchemasFresh(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	specs := AllJSONSchemaSpecs()
	if len(specs) != 6 {
		t.Fatalf("expected 6 JSON schema specs, got %d", len(specs))
	}

	if *updateSchemas {
		for _, spec := range specs {
			data, err := GenerateJSONSchema(spec.Target, spec.Versioned)
			if err != nil {
				t.Fatalf("GenerateJSONSchema(%s, %v): %v", spec.Target, spec.Versioned, err)
			}
			fullPath := filepath.Join(repoRoot, filepath.FromSlash(spec.RelPath))
			if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
				t.Fatalf("MkdirAll(%s): %v", filepath.Dir(fullPath), err)
			}
			if err := os.WriteFile(fullPath, data, 0o644); err != nil {
				t.Fatalf("WriteFile(%s): %v", fullPath, err)
			}
		}
	}

	retiredKeys := []string{
		"skills_mode",
		"schema_version",
		"recommended_specialist_catalog",
		"hygiene.allow_overnight_loops",
		"bar.security_audit",
		"bar.performance_audit",
	}
	forbiddenJargon := []string{
		"internal/",
		"ProfileDefaults",
		"TestUniversal",
		"S0",
		"S10",
		"Turn-0",
		"scratchpad-propose",
		"not_applicable",
		"hunk",
		"sibling-sink",
	}

	expectedCounts := map[SchemaTarget]int{
		SchemaTargetProject: 78,
		SchemaTargetLocal:   49,
		SchemaTargetUser:    59,
	}
	unionKeys := make(map[string]bool)

	for _, spec := range specs {
		t.Run(spec.RelPath, func(t *testing.T) {
			data, err := GenerateJSONSchema(spec.Target, spec.Versioned)
			if err != nil {
				t.Fatalf("GenerateJSONSchema: %v", err)
			}
			data2, err := GenerateJSONSchema(spec.Target, spec.Versioned)
			if err != nil {
				t.Fatalf("second GenerateJSONSchema: %v", err)
			}
			if !bytes.Equal(data, data2) {
				t.Fatalf("non-deterministic output for %s", spec.RelPath)
			}
			if !bytes.HasSuffix(data, []byte("\n")) {
				t.Errorf("%s must end with trailing newline", spec.RelPath)
			}

			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
				t.Errorf("$schema = %v, want draft 2020-12", doc["$schema"])
			}
			if doc["$id"] != spec.SchemaID {
				t.Errorf("$id = %v, want %q", doc["$id"], spec.SchemaID)
			}
			assertAdditionalPropertiesFalseRecursive(t, spec.RelPath, doc)

			keys := collectSchemaLeafKeys(t, data)
			wantCount := expectedCounts[spec.Target]
			if len(keys) != wantCount {
				t.Errorf("leaf key count = %d, want %d", len(keys), wantCount)
			}
			for k := range keys {
				unionKeys[k] = true
			}
			for _, rk := range retiredKeys {
				if keys[rk] {
					t.Errorf("retired key %q must not appear in %s", rk, spec.RelPath)
				}
			}

			if spec.Target == SchemaTargetProject {
				if keys["specialists.tier_map"] {
					t.Errorf("specialists.tier_map must not appear in %s", spec.RelPath)
				}
				if keys["hygiene.allow_agent_allow_once"] {
					t.Errorf("hygiene.allow_agent_allow_once must not appear in %s", spec.RelPath)
				}
				// Verify harnesses enum matches ValidHarnesses 1:1.
				mkProps := doc["properties"].(map[string]any)["maldrek"].(map[string]any)["properties"].(map[string]any)
				oneOf := mkProps["harnesses"].(map[string]any)["oneOf"].([]any)
				arrSchema := oneOf[1].(map[string]any)
				rawEnum := arrSchema["items"].(map[string]any)["enum"].([]any)
				gotHarnesses := make([]string, 0, len(rawEnum))
				for _, e := range rawEnum {
					gotHarnesses = append(gotHarnesses, e.(string))
				}
				if !slices.Equal(gotHarnesses, ValidHarnesses) {
					t.Errorf("harnesses enum = %v, want %v", gotHarnesses, ValidHarnesses)
				}
			} else {
				if !keys["specialists.tier_map"] {
					t.Errorf("specialists.tier_map missing from %s", spec.RelPath)
				}
				if !keys["hygiene.allow_agent_allow_once"] {
					t.Errorf("hygiene.allow_agent_allow_once missing from %s", spec.RelPath)
				}
				// Verify tier_map property keys match ValidHarnesses 1:1.
				mkProps := doc["properties"].(map[string]any)["maldrek"].(map[string]any)["properties"].(map[string]any)
				spProps := mkProps["specialists"].(map[string]any)["properties"].(map[string]any)
				tmProps := spProps["tier_map"].(map[string]any)["properties"].(map[string]any)
				got := make([]string, 0, len(tmProps))
				for k := range tmProps {
					got = append(got, k)
				}
				want := slices.Clone(ValidHarnesses)
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("tier_map harness keys = %v, want %v", got, want)
				}
			}

			var prose []string
			collectSchemaDescriptions(t, doc, &prose)
			for _, text := range prose {
				for _, term := range forbiddenJargon {
					if strings.Contains(text, term) {
						t.Errorf("plain-English hygiene violation (%q) in %q", term, text)
					}
				}
			}

			fullPath := filepath.Join(repoRoot, filepath.FromSlash(spec.RelPath))
			committed, err := os.ReadFile(fullPath)
			if err != nil {
				t.Fatalf("read committed %s: %v (run: go test ./internal/config -run TestGeneratedJSONSchemasFresh -update-schemas)", spec.RelPath, err)
			}
			if !bytes.Equal(committed, data) {
				t.Fatalf("committed %s is stale; regenerate with: go test ./internal/config -run TestGeneratedJSONSchemasFresh -update-schemas", spec.RelPath)
			}
		})
	}

	if len(unionKeys) != 82 {
		t.Errorf("union leaf key count across all schemas = %d, want 82", len(unionKeys))
	}
}
