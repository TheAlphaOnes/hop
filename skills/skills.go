// Package skills has what coding agents should know about hop.
package skills

import _ "embed"

// Hop is the skill in the format that Claude Code, Codex and others read.
//
//go:embed hop/SKILL.md
var Hop []byte
