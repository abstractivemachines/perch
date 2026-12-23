package ui

import (
	"fmt"
	"strings"
	"time"
)

// activityStages holds the ages at which a marker changes. It is a cyan ●
// until filled and a yellow ◐ until half, then a hollow ○ that is sienna,
// maroon, brown and finally dark blue until window, when the marker and its
// age disappear.
type activityStages struct {
	filled, half, sienna, maroon, brown, window time.Duration
}

// activityScales are the time scales T cycles through, from the last hour to
// everything Perch retains. Within a scale each stage ends at 2 to 2.7 times
// the age where the one before it ended, so recent changes stay distinct while
// older ones blur together, and each scale stretches those same stages over a
// longer window.
// After the first minute the age clock ticks once a minute, so every boundary
// must be a whole number of minutes to be drawn on time. No window may exceed
// historyRetention: older observations are discarded.
var activityScales = [...]activityStages{
	{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 25 * time.Minute, time.Hour},
	{3 * time.Minute, 7 * time.Minute, 15 * time.Minute, 40 * time.Minute, 90 * time.Minute, 4 * time.Hour},
	{10 * time.Minute, 25 * time.Minute, time.Hour, 2 * time.Hour, 5 * time.Hour, 12 * time.Hour},
	{20 * time.Minute, 45 * time.Minute, 2 * time.Hour, 4 * time.Hour, 10 * time.Hour, 24 * time.Hour},
	{45 * time.Minute, 90 * time.Minute, 4 * time.Hour, 8 * time.Hour, 20 * time.Hour, historyRetention},
}

const defaultActivityScale = 3

// activityScale is the selected time scale, from 1 to len(activityScales).
func (m model) activityScale() int {
	if m.timeScale < 1 || m.timeScale > len(activityScales) {
		return defaultActivityScale
	}
	return m.timeScale
}

func (m model) activityStages() activityStages { return activityScales[m.activityScale()-1] }

// setActivityScale also moves the presentation clock: it stops once every age
// has left the window, so a longer window would otherwise show ages from the
// moment it stopped.
func (m *model) setActivityScale(scale int) {
	if scale < 1 || scale > len(activityScales) {
		return
	}
	m.timeScale = scale
	m.advanceClock(wallNow())
}

func (m *model) cycleActivityScale() { m.setActivityScale(m.activityScale()%len(activityScales) + 1) }

// scaleControls draws the time scale as one segment per step, filled up to the
// selected one, between its key and the window it covers.
func (m model) scaleControls() []uiControl {
	parts := []uiControl{{muted + "T " + reset, "scale:next"}}
	for scale := 1; scale <= len(activityScales); scale++ {
		segment := muted + "▱" + reset
		if scale <= m.activityScale() {
			segment = cyan + "▰" + reset
		}
		parts = append(parts, uiControl{segment, fmt.Sprintf("scale:%d", scale)})
	}
	// Padded, so the menu button beside it stays put as the window's digits change.
	return append(parts, uiControl{fmt.Sprintf(" %-3s", shortSpan(m.activityStages().window)), "scale:next"})
}

// scaleWidth is the cells scaleControls takes: key, segments and window.
const scaleWidth = 2 + len(activityScales) + 4

// shortSpan writes a whole number of minutes compactly: 45m, 2h or 1h30m.
func shortSpan(d time.Duration) string {
	hours, minutes := int(d.Hours()), int(d.Minutes())%60
	switch {
	case hours == 0:
		return fmt.Sprintf("%dm", minutes)
	case minutes == 0:
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh%dm", hours, minutes)
}

// scaleHelp describes the markers at the selected time scale.
func (m model) scaleHelp() []string {
	s := m.activityStages()
	between := func(from, to time.Duration) string { return shortSpan(from) + "–" + shortSpan(to) }
	windows := make([]string, len(activityScales))
	for i, stages := range activityScales {
		windows[i] = shortSpan(stages.window)
	}
	return []string{
		" Activity: ● cyan <" + shortSpan(s.filled) + " · ◐ yellow " + between(s.filled, s.half) + " · ○ sienna " + between(s.half, s.sienna),
		"           ○ maroon " + between(s.sienna, s.maroon) + " · brown " + between(s.maroon, s.brown) + " · dark blue " + between(s.brown, s.window),
		"           Markers and dashboard ages disappear after " + shortSpan(s.window) + ".",
		fmt.Sprintf("           Time scale %d of %d; T cycles %s.", m.activityScale(), len(activityScales), strings.Join(windows, " / ")),
	}
}
