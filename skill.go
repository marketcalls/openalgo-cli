// Package openalgocli holds files from the module root that are built into
// the openalgo binary. go:embed cannot reach parent folders, so they are
// embedded here rather than in internal/cmd.
package openalgocli

import _ "embed"

// Skill is the agent skill for this version of the CLI. `openalgo skill
// install` writes it where coding agents look for skills.
//
//go:embed .agents/skills/openalgo-cli/SKILL.md
var Skill string
