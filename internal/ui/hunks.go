package ui

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const diffGutterWidth = 27
const compactDiffGutterWidth = 23
const diffHistoryLimit = 64
const diffHunkLimit = 4096

type diffHunk struct {
	fingerprint    [32]byte
	added, deleted int
}

// Identity includes both comparison mode and rename source. Observations from
// another file, worktree, or staged/unstaged view must never share timestamps.
type diffKey struct {
	worktree, path, original, kind string
	staged                         bool
}

type observedHunk struct {
	fingerprint [32]byte
	at          time.Time
}

type hunkHistory struct {
	seen  time.Time
	hunks []observedHunk
}

type hunkStyle struct {
	arrow, compact, label, color, background string
}

func (h diffHunk) style() hunkStyle {
	switch {
	case h.added > 0 && h.deleted > 0:
		return hunkStyle{"◀━▶", "↔", "CHANGED", cyan, diffGutterChangedShade}
	case h.added > 0:
		return hunkStyle{"━━▶", "→", "ADDED", green, diffGutterAddedShade}
	case h.deleted > 0:
		return hunkStyle{"◀━━", "←", "REMOVED", red, diffGutterRemovedShade}
	}
	return hunkStyle{"───", "·", "CONTEXT", muted, diffGutterAddedShade}
}

func diffGutterSize(width int) int {
	if width < 120 {
		return compactDiffGutterWidth
	}
	return diffGutterWidth
}

func (h diffHunk) gutter() string {
	style := h.style()
	return borderedHunkText(bold+style.color+style.arrow+" "+style.label+reset, diffGutterWidth)
}

func (h diffHunk) compactGutter() string {
	style := h.style()
	return borderedHunkText(bold+style.color+style.compact+" "+style.label+reset, compactDiffGutterWidth)
}

func borderedHunkText(content string, width int) string {
	return muted + "│" + reset + ansi.Truncate(content, max(0, width-2), "…") + muted + "│" + reset
}

func (h diffHunk) details(activity, age string, width int) string {
	content := ""
	if strings.TrimSpace(ansi.Strip(activity)) != "" {
		content = bold + activity + reset + " "
	}
	timing := ""
	if age != "" {
		timing = " " + bold + age + reset
	}
	counts := fmt.Sprintf("%s+%d%s %s−%d%s", green, h.added, reset, red, h.deleted, reset)
	countWidth := max(0, width-2-ansi.StringWidth(content+timing))
	right := ansi.Truncate(counts, countWidth, "…") + timing
	return borderedHunkText(content+right, width)
}

// Fit the shared column to the longest actual status, rather than spreading
// labels and counts across a preallocated width. All hunks keep aligned code.
// sizeDiffGutters gives every row one gutter width: at least the given widths
// and wide enough for the rows' own gutters.
func sizeDiffGutters(rows []diffRow, minimums ...int) {
	wide, compact := 2, 2
	if len(minimums) == 2 {
		wide, compact = max(wide, minimums[0]), max(compact, minimums[1])
	}
	for _, row := range rows {
		wide = max(wide, ansi.StringWidth(row.gutter))
		compact = max(compact, ansi.StringWidth(row.compactGutter))
	}
	for i := range rows {
		rows[i].gutterWidth, rows[i].compactGutterWidth = wide, compact
	}
}

func (m *model) observeHunks(key diffKey, prepared *preparedDiff) {
	if key.worktree == "" || key.path == "" || m.snapshot.Cached || m.inventoryOnly() {
		return
	}
	m.hunkHistory = maps.Clone(m.hunkHistory)
	if m.hunkHistory == nil {
		m.hunkHistory = map[diffKey]hunkHistory{}
	}
	if len(prepared.hunks) > diffHunkLimit {
		delete(m.hunkHistory, key)
		return
	}
	previous, known := m.hunkHistory[key]
	// A fingerprint may occur more than once; consume matches individually so
	// adding an identical hunk does not reset or duplicate an older timestamp.
	prior := map[[32]byte][]time.Time{}
	for _, hunk := range previous.hunks {
		prior[hunk.fingerprint] = append(prior[hunk.fingerprint], hunk.at)
	}
	now := m.advanceClock(wallNow())
	next := hunkHistory{seen: now, hunks: make([]observedHunk, len(prepared.hunks))}
	for i, hunk := range prepared.hunks {
		at := time.Time{}
		if matches := prior[hunk.fingerprint]; len(matches) > 0 {
			at = matches[0]
			prior[hunk.fingerprint] = matches[1:]
		} else if known && !m.paused && !m.snapshot.Cached {
			at = now
		}
		next.hunks[i] = observedHunk{hunk.fingerprint, at}
	}
	m.hunkHistory[key] = next
	m.historyRevision++
	// Keep only compact fingerprints, never old file contents, and bound both
	// the number of remembered comparisons and the total number of hunks.
	count := 0
	for _, history := range m.hunkHistory {
		count += len(history.hunks)
	}
	for len(m.hunkHistory) > diffHistoryLimit || count > diffHunkLimit {
		var oldest diffKey
		var oldestAt time.Time
		for candidate, history := range m.hunkHistory {
			if candidate != key && (oldestAt.IsZero() || history.seen.Before(oldestAt)) {
				oldest, oldestAt = candidate, history.seen
			}
		}
		count -= len(m.hunkHistory[oldest].hunks)
		delete(m.hunkHistory, oldest)
	}
}

func (m model) decorateHunks(rows []diffRow, prepared *preparedDiff) {
	if m.diff.Truncated || m.diff.Binary || m.snapshot.Cached || m.inventoryOnly() {
		return
	}
	history := m.hunkHistory[m.diffKey]
	for i := range rows {
		row := &rows[i]
		if !row.hunkDetails {
			continue
		}
		if wide, compact, ok := m.hunkGutter(history, prepared, row.hunkID-1); ok {
			row.gutter, row.compactGutter = wide, compact
		}
	}
}

func (m model) hunkGutter(history hunkHistory, prepared *preparedDiff, index int) (wide, compact string, ok bool) {
	if index < 0 || index >= len(history.hunks) || index >= len(prepared.hunks) {
		return "", "", false
	}
	hunk, observed := prepared.hunks[index], history.hunks[index]
	if hunk.fingerprint != observed.fingerprint {
		return "", "", false
	}
	age := strings.TrimSuffix(m.activityTimeLabel(observed.at), " ago")
	marker := m.activityMarker(observed.at, false, reset)
	return hunk.details(marker, age, diffGutterWidth), hunk.details(marker, age, compactDiffGutterWidth), true
}

// streamGutterWidths sizes the hunk gutter over every prepared file in the
// stream: hunk labels, counts and activity details. Sized to the visible rows
// only, the gutter moved the split separator and both code columns whenever a
// hunk with a longer status scrolled past.
func (m model) streamGutterWidths() (wide, compact int) {
	decorate := !m.snapshot.Cached && !m.inventoryOnly()
	for _, section := range m.stream {
		p := planned(section)
		if p == nil {
			continue
		}
		wide, compact = max(wide, p.gutterWide), max(compact, p.gutterCompact)
		if !decorate || section.diff.Truncated || section.diff.Binary {
			continue
		}
		history := m.hunkHistory[section.key]
		for i := range min(len(history.hunks), len(p.hunks)) {
			if w, c, ok := m.hunkGutter(history, p, i); ok {
				wide, compact = max(wide, ansi.StringWidth(w)), max(compact, ansi.StringWidth(c))
			}
		}
	}
	return wide, compact
}
