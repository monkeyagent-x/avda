// Package skills contains the canonical AVDA agent Skills and embeds them in
// the installer so releases do not depend on a source checkout.
package skills

import "embed"

// Files contains avda-* Skill folders and their SKILL.md manifests.
//
//go:embed avda-*/SKILL.md
var Files embed.FS

const Version = "0.1.2"
