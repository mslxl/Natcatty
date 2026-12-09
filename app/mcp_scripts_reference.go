//go:build !ios && !android

package app

import _ "embed"

// scriptsReferenceMarkdown is the scripts_reference tool result. It keeps the
// upstream reference's structure and API names, edited for this runtime: an
// isolated moejs worker instead of a Node vm, Python as a label only that
// scripts_run rejects, and native desktop dialogs.
//
//go:embed mcp_scripts_reference.md
var scriptsReferenceMarkdown string

// scriptAPIReference returns the reference text. The embedded markdown is
// immutable, so callers may keep the returned string.
func scriptAPIReference() string {
	return scriptsReferenceMarkdown
}
