// Package maldrek embeds the canonical Maldrek plugin assets (skills,
// standing rules, plugin logo, Antigravity and Claude Code hooks manifests, and
// Antigravity / Claude Code plugin manifests) into the compiled binary.
package maldrek

import "embed"

// KitAssets contains the bundled Maldrek skills, standing rules, plugin logo,
// Antigravity and Claude Code hooks manifests, and plugin manifests.
//
//go:embed skills rules/AGENTS.md assets/logo.svg hooks.json hooks/hooks.json plugin.json .claude-plugin/plugin.json .claude-plugin/marketplace.json
var KitAssets embed.FS
