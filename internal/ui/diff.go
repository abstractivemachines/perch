package ui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const reset = "\x1b[0m"
const muted = "\x1b[90m"
const green = "\x1b[32m"
const red = "\x1b[31m"
const cyan = "\x1b[36m"
const selected = "\x1b[7m"
const listSelected = "\x1b[1;48;5;251;38;5;233m"
const bold = "\x1b[1m"

const diffGutterAddedShade = "\x1b[48;5;236m"
const diffGutterChangedShade = "\x1b[48;5;237m"
const diffGutterRemovedShade = "\x1b[48;5;238m"

func safe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			quoted := strconv.QuoteRune(r)
			b.WriteString(quoted[1 : len(quoted)-1])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

type diffRow struct {
	left, right, unified string
	fileHeader           bool
	fileDivider          bool
	fileSpacer           bool
	fileIndex            int
	sourceRow            int
	hunk                 bool
	hunkDetails          bool
	fold                 bool
	split                bool
	hunkID               int
	gutter               string
	compactGutter        string
	gutterBackground     string
	gutterWidth          int
	compactGutterWidth   int
}

func diffRows(text string, split bool, width, horizontal int) []diffRow {
	return prepareDiff(text, "").rows(split, horizontal, false)
}

func rangeStart(s string) int {
	s, _, _ = strings.Cut(s[1:], ",")
	n, _ := strconv.Atoi(s)
	return n
}

func number(n int) string {
	if n == 0 {
		return "     "
	}
	return fmt.Sprintf("%5d", n)
}
func (row diffRow) gutterSize(width int) int {
	size := row.gutterWidth
	if width < 120 {
		size = row.compactGutterWidth
	}
	if size == 0 {
		return diffGutterSize(width)
	}
	return size
}

// Hunk fields reset their foreground styles independently. Restore the shared
// background after each reset, including the spaces used for centering.
func shadeGutter(content, background string) string {
	return background + strings.ReplaceAll(content, reset, reset+background) + reset
}

func renderDiffRow(row diffRow, width int) string {
	if row.fileDivider {
		return "\x1b[38;5;240m" + strings.Repeat("─", max(0, width)) + reset
	}
	if row.fileSpacer {
		return strings.Repeat(" ", max(0, width))
	}
	gutterWidth := row.gutterSize(width)
	leftWidth := max(0, (width-gutterWidth)/2)
	background := row.gutterBackground
	if background == "" {
		background = diffGutterAddedShade
	}
	separator := muted + "│" + shadeGutter(strings.Repeat(" ", gutterWidth-2), background) + muted + "│" + reset
	if (row.hunk || row.hunkDetails) && row.gutter != "" {
		gutter := row.gutter
		if width < 120 {
			gutter = row.compactGutter
		}
		if width >= 2 {
			content := ansi.Cut(gutter, 1, ansi.StringWidth(gutter)-1)
			contentWidth := min(width, gutterWidth) - 2
			content = ansi.Truncate(content, contentWidth, "…")
			padding := strings.Repeat(" ", max(0, (contentWidth-ansi.StringWidth(content))/2))
			gutter = muted + "│" + reset + shadeGutter(fit(padding+content, contentWidth), background) + muted + "│" + reset
		}
		if row.split {
			return fit(fit(row.unified, leftWidth)+gutter, width)
		}
		return fit(gutter+" "+row.unified, width)
	}
	if row.unified != "" {
		if row.split && row.fold {
			return fit(fit(row.unified, leftWidth)+separator, width)
		}
		return fit(row.unified, width)
	}
	return fit(fit(row.left, leftWidth)+separator+fit(row.right, max(0, width-leftWidth-gutterWidth)), width)
}
