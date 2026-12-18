package ui

import (
	"fmt"
	"math"
	"strings"
)

const partialBlocks = " ▏▎▍▌▋▊▉█"

// Eight steps per cell, kept inside Bubble Tea's existing renderer and timer.
func progressBar(width int, fraction float64) string {
	if width <= 0 {
		return ""
	}
	if math.IsNaN(fraction) {
		fraction = 0
	}
	fraction = max(0, min(1, fraction))
	units := int(math.Floor(fraction * float64(width*8)))
	full, part := units/8, units%8
	bar := strings.Repeat("█", full)
	if part > 0 {
		bar += string([]rune(partialBlocks)[part])
		full++
	}
	return bar + strings.Repeat(" ", width-full)
}

// A moving segment conveys an unknown total without inventing a percentage.
// Reverse video draws the leading cell's empty left edge in the terminal's
// background colour, leaving a precisely filled right edge.
func busyBar(width, pulse int) string {
	if width <= 0 {
		return ""
	}
	span := min(3, width) * 8
	travel := width*8 - span
	start := 0
	if travel > 0 {
		start = max(0, pulse) * 3 % (travel * 2)
		if start > travel {
			start = travel*2 - start
		}
	}
	var bar strings.Builder
	blocks := []rune(partialBlocks)
	for cell := 0; cell < width; cell++ {
		left, right := max(cell*8, start), min((cell+1)*8, start+span)
		switch {
		case left >= right:
			bar.WriteByte(' ')
		case left > cell*8:
			bar.WriteString(cyan + selected + string(blocks[left-cell*8]) + reset)
		default:
			bar.WriteString(cyan + string(blocks[right-left]) + reset)
		}
	}
	return bar.String()
}

func (m model) progressLine() string {
	p := m.progress
	if p.Phase == "" {
		// Refreshes for edits report no progress of their own.
		p.Phase = "Refreshing"
		if m.snapshot.Cached || m.snapshot.ObservedAt.IsZero() {
			p.Phase = "Starting scan"
		}
	}
	const width = 22
	bar, count := "", ""
	if p.Total > 0 {
		done := max(0, min(p.Completed, p.Total))
		bar = cyan + progressBar(width, float64(done)/float64(p.Total)) + reset
		count = fmt.Sprintf(" %d/%d", done, p.Total)
	} else {
		bar = busyBar(width, m.pulse)
		if p.Completed > 0 {
			count = fmt.Sprintf(" %d directories · %d repositories", p.Completed, p.Found)
		}
	}
	return " " + muted + "[" + reset + bar + muted + "] " + reset + safe(p.Phase) + count
}
