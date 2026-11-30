package ui

import "github.com/abstractivemachines/branchwatch/internal/monitor"

const selectionMark = "▌"

// Nerd Fonts' Codicons: repo, git_branch and worktree. These are single-cell
// glyphs in a Nerd Font Mono; text labels retain the actual Git terminology.
const repoIcon = "\uea62"
const branchIcon = "\uec6f"
const worktreeIcon = "\uec7e"

// Material Design status symbols from Nerd Fonts. Keep the two Git states
// separate: the index is first, followed by the working tree.
func statusGlyph(status string) string {
	switch status {
	case "A":
		return "\U000f0419" // plus_circle_outline
	case "M":
		return "\U000f03eb" // pencil
	case "D":
		return "\U000f0377" // minus_circle_outline
	case "R":
		return "\U000f1031" // file_move_outline
	case "C":
		return "\U000f018f" // content_copy
	case "T":
		return "\U000f04e1" // swap_horizontal
	case "U":
		return "\U000f002a" // alert_outline
	case "?":
		return "\U000f0625" // help_circle_outline
	case ".", " ", "":
		return "\U000f0374" // minus
	default:
		return "\U000f002a"
	}
}

func fileStatusGlyphs(change monitor.Change) string {
	if change.Kind == "untracked" {
		return statusGlyph(".") + " " + statusGlyph("?")
	}
	if change.Kind == "conflict" {
		return statusGlyph("U") + "  "
	}
	return statusGlyph(change.Index) + " " + statusGlyph(change.Worktree)
}
