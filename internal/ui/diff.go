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
	hunk                 bool
	fold                 bool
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
func renderDiffRow(row diffRow, width int) string {
	if row.unified != "" {
		return fit(row.unified, width)
	}
	leftWidth := (width - 3) / 2
	return fit(row.left, leftWidth) + muted + " │ " + reset + fit(row.right, width-leftWidth-3)
}
