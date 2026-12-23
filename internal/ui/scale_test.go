package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func (s activityStages) boundaries() []time.Duration {
	return []time.Duration{s.filled, s.half, s.sienna, s.maroon, s.brown, s.window}
}

func TestActivityScalesStretchEveryStage(t *testing.T) {
	previous := make([]time.Duration, 6)
	for i, stages := range activityScales {
		boundaries := stages.boundaries()
		for j, at := range boundaries {
			if at%time.Minute != 0 {
				t.Fatalf("scale %d: the minute clock would draw the %v boundary late", i+1, at)
			}
			if j > 0 && at <= boundaries[j-1] {
				t.Fatalf("scale %d: stage %d does not end after the one before", i+1, j+1)
			}
			if at <= previous[j] {
				t.Fatalf("scale %d: stage %d ends no later than at the scale before", i+1, j+1)
			}
		}
		previous = boundaries
	}
	if longest := activityScales[len(activityScales)-1].window; longest > historyRetention {
		t.Fatalf("the longest scale promises %v but observations are kept for %v", longest, historyRetention)
	}
}

func TestMarkersFollowTheSelectedScale(t *testing.T) {
	stages := []struct{ glyph, color string }{{"●", cyan}, {"◐", iconYellow}, {"○", activitySienna}, {"○", activityMaroon}, {"○", activityBrown}, {"○", activityDarkBlue}}
	m := testModel()
	start := time.Now().Truncate(time.Second)
	m.activity = map[string]time.Time{"/repo": start}
	for i, scale := range activityScales {
		m.timeScale = i + 1
		from := time.Duration(0)
		for j, to := range scale.boundaries() {
			for _, age := range []time.Duration{from, to - time.Second} {
				m.clock = start.Add(age)
				if got, want := m.activityMarker(start, false, reset), stages[j].color+stages[j].glyph+reset; got != want {
					t.Fatalf("scale %d at %v: marker %q, want %q", i+1, age, got, want)
				}
				if m.activityTimeLabel(start) == "" || !m.hasActivityAges() {
					t.Fatalf("scale %d at %v: the age left before its marker", i+1, age)
				}
			}
			from = to
		}
		m.clock = start.Add(scale.window)
		if m.activityMarker(start, false, reset) != " " || m.activityTimeLabel(start) != "" || m.hasActivityAges() {
			t.Fatalf("scale %d: activity outlived its window", i+1)
		}
	}
}

// The reference documents every boundary, so its table must match the code.
func TestReferenceListsEveryScale(t *testing.T) {
	reference, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference.md"))
	if err != nil {
		t.Fatal(err)
	}
	for i, stages := range activityScales {
		name := fmt.Sprint(i + 1)
		if i+1 == defaultActivityScale {
			name += " (default)"
		}
		row := "| " + name + " | under " + shortSpan(stages.filled)
		for _, at := range stages.boundaries()[1:] {
			row += " | to " + shortSpan(at)
		}
		if !strings.Contains(string(reference), row+" |\n") {
			t.Errorf("docs/reference.md lacks %q", row)
		}
	}
}

// Hunks keep the clock running on their own, also past the default window.
func TestHunkAgesRunTheClockAtLongScales(t *testing.T) {
	m := testModel()
	m.timeScale = 5
	m.clock = wallNow()
	at := m.clock.Add(-13*time.Hour - 50*time.Second)
	m.hunkHistory = map[diffKey]hunkHistory{{}: {hunks: []observedHunk{{at: at}}}}
	if !m.hasActivityAges() || m.ageDelay() != 10*time.Second {
		t.Fatalf("clock running=%t, next tick in %v", m.hasActivityAges(), m.ageDelay())
	}
	m.hunkHistory, m.activity = nil, map[string]time.Time{"/repo": at}
	if m.ageDelay() != 10*time.Second {
		t.Fatalf("next tick in %v for a file", m.ageDelay())
	}
}

// Hundreds of old ages each reach their minute at their own moment.
func TestOldAgesTickAtMostOnceASecond(t *testing.T) {
	m := testModel()
	m.clock = wallNow()
	due := m.clock.Add(-time.Hour + 20*time.Millisecond)
	m.activity = map[string]time.Time{"/repo": due}
	if m.ageDelay() != time.Second {
		t.Fatalf("an old age ticks after %v", m.ageDelay())
	}
	m.activity["/repo/new"] = m.clock.Add(-time.Second + 20*time.Millisecond)
	if m.ageDelay() != 20*time.Millisecond {
		t.Fatalf("a recent age ticks after %v", m.ageDelay())
	}
}

// indicator is the time scale as drawn at the top right, beside the menu.
func indicator(m model) string {
	line := ansi.Strip(strings.Split(m.View().Content, "\n")[0])
	if ansi.Cut(line, m.width-8, m.width) != "  m menu" {
		return "menu button moved: " + line
	}
	return ansi.Cut(line, m.width-8-scaleWidth, m.width-8)
}

func TestNarrowTitleKeepsTheObservedTime(t *testing.T) {
	m := testModel()
	m.width, m.paused = 60, true
	line := ansi.Strip(strings.Split(m.View().Content, "\n")[0])
	if !strings.Contains(line, "AUTO-REFRESH PAUSED  ·  "+m.snapshot.ObservedAt.Local().Format("15:04:05")) {
		t.Fatalf("the paused title lost its time: %q", line)
	}
}

func TestTimeScaleKeyRescalesAllThreePanes(t *testing.T) {
	m := activityModel()
	m.worktree, m.width = 1, 200
	m.recordActivity([]string{"/worktrees/topic/linked.txt"})
	at := wallNow().Add(-30 * time.Minute)
	for path := range m.activity {
		m.activity[path] = at
	}
	m.prepared = prepareDiff(m.diff.Text, "")
	hunk := m.prepared.hunks[0]
	m.hunkHistory = map[diffKey]hunkHistory{m.diffKey: {hunks: []observedHunk{{fingerprint: hunk.fingerprint, at: at}}}}
	rows := slices.Clone(m.rows)
	for _, want := range []struct {
		scale     int
		glyph     string
		indicator string
	}{{4, "◐", "T ▰▰▰▰▱ 24h"}, {5, "●", "T ▰▰▰▰▰ 48h"}, {1, "○", "T ▰▱▱▱▱ 1h "}, {2, "○", "T ▰▰▱▱▱ 4h "}, {3, "○", "T ▰▰▰▱▱ 12h"}} {
		m = press(m, 'T')
		if m.activityScale() != want.scale || indicator(m) != want.indicator {
			t.Fatalf("T selected scale %d drawn as %q, want %d as %q", m.activityScale(), indicator(m), want.scale, want.indicator)
		}
		var gutters []string
		for _, line := range append(m.navigationLines(), m.fileEntries(80)...) {
			gutters = append(gutters, ansi.Cut(ansi.Strip(line.text), 2, 3))
		}
		if len(gutters) < 3 || slices.ContainsFunc(gutters, func(g string) bool { return g != want.glyph }) {
			t.Fatalf("scale %d: list markers %q, want every one %s", want.scale, gutters, want.glyph)
		}
		if wide, _, ok := m.hunkGutter(m.hunkHistory[m.diffKey], m.prepared, 0); !ok || !strings.Contains(ansi.Strip(wide), want.glyph+" ") || !strings.Contains(ansi.Strip(wide), "30m") {
			t.Fatalf("scale %d: hunk marker did not follow: %q", want.scale, ansi.Strip(wide))
		}
		if !slices.Equal(rows, m.rows) || m.worktree != 1 || m.busy {
			t.Fatal("changing the time scale moved rows, the selection, or started a scan")
		}
	}
}

// The clock stops once every age has left the window. A longer window must
// show those ages as of now, not as of when the clock stopped.
func TestLongerScaleRestartsAStoppedClock(t *testing.T) {
	m := activityModel()
	m.timeScale = 1
	at := wallNow().Add(-3 * time.Hour)
	m.activity = map[string]time.Time{"/src/team/project": at}
	m.clock = at.Add(time.Hour)
	next, _ := m.Update(ageMsg(m.clock))
	m = next.(model)
	if m.ageRunning || m.activityLabel("/src/team/project") != "" {
		t.Fatal("the clock kept running past the one-hour window")
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'T'})
	m = next.(model)
	if label := m.activityLabel("/src/team/project"); !m.ageRunning || cmd == nil || label != "3h ago" {
		t.Fatalf("the four-hour window shows %q with the clock running=%t", label, m.ageRunning)
	}
	for m.activityScale() != 1 {
		m = press(m, 'T')
	}
	if m.ageRunning {
		t.Fatal("returning to the one-hour window left the clock running")
	}
}

func TestTimeScaleClicksKeepTheCurrentView(t *testing.T) {
	for _, width := range []int{60, 80, 160} {
		for name, open := range map[string]func(*model){
			"dashboard": func(*model) {},
			"help":      func(m *model) { m.help = true },
			"history":   func(m *model) { m.history = true },
			"search":    func(m *model) { m.search = true },
			"menu":      func(m *model) { m.menu = true },
		} {
			t.Run(fmt.Sprintf("%s/%d", name, width), func(t *testing.T) {
				m := testModel()
				m.width = width
				open(&m)
				left := m.width - 8 - scaleWidth
				for scale := 1; scale <= len(activityScales); scale++ {
					if m = clickAt(m, left+1+scale, 0); m.activityScale() != scale {
						t.Fatalf("clicking segment %d selected scale %d", scale, m.activityScale())
					}
					want := fmt.Sprintf("T %s%s %-3s", strings.Repeat("▰", scale), strings.Repeat("▱", len(activityScales)-scale), shortSpan(activityScales[scale-1].window))
					if indicator(m) != want {
						t.Fatalf("scale %d drawn as %q, want %q", scale, indicator(m), want)
					}
				}
				if m = clickAt(m, left, 0); m.activityScale() != 1 {
					t.Fatal("clicking the key did not cycle from 5 to 1")
				}
				if m = clickAt(m, m.width-10, 0); m.activityScale() != 2 {
					t.Fatal("clicking the window did not cycle")
				}
				if m = clickAt(m, left-1, 0); m.activityScale() != 2 {
					t.Fatal("clicking beside the indicator changed the scale")
				}
				if m.help != (name == "help") || m.history != (name == "history") || m.search != (name == "search") || m.menu != (name == "menu") || m.query != "" {
					t.Fatal("clicking the indicator closed the view or typed into it")
				}
			})
		}
	}
}

func TestTimeScaleKeyInOtherViews(t *testing.T) {
	m := historyFixture(t)
	r := activityRecord{RepoKey: repoKey(m.snapshot.Repositories[0]), RepoPath: m.current().Path, RepoName: "project", Group: "owned", Worktree: m.current().Path, File: "a.go", Action: "edited", At: wallNow().Add(-30 * time.Minute)}
	m.historyRecords = map[string]activityRecord{r.key(): r}
	m.history = true
	checkRows := func(glyph string) {
		t.Helper()
		for _, line := range m.historyListLines(m.width, 5) {
			if plain := ansi.Strip(line); ansi.Cut(plain, 2, 3) != glyph || !strings.Contains(plain, "30m ago") {
				t.Fatalf("history row %q, want marker %s and its age", plain, glyph)
			}
		}
	}
	checkRows("○")
	if m = press(m, 'T'); m.activityScale() != 4 || !m.history || m.historyWindow() != 12 {
		t.Fatal("T in history did not change only the time scale")
	}
	checkRows("◐")
	m.history, m.help, m.height = false, true, 100
	if m = press(m, 'T'); !m.help {
		t.Fatal("T closed help")
	}
	help := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"Activity: ● cyan <45m · ◐ yellow 45m–1h30m · ○ sienna 1h30m–4h",
		"○ maroon 4h–8h · brown 8h–20h · dark blue 20h–48h",
		"Markers and dashboard ages disappear after 48h.",
		"Time scale 5 of 5; T cycles 1h / 4h / 12h / 24h / 48h.",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("help lacks %q", want)
		}
	}
	m.help = false
	m = press(m, '/')
	next, _ := m.Update(tea.KeyPressMsg{Code: 'T', Text: "T"})
	if m = next.(model); m.query != "T" || m.activityScale() != 5 {
		t.Fatal("T typed into search changed the time scale")
	}
	m.search = false
	if m = menuChoose(t, m, "Change activity time scale: 5 of 5, last 48h"); m.activityScale() != 1 || m.menu {
		t.Fatal("the menu did not cycle the time scale")
	}
}

func TestTimeScalePersistsAndRejectsUnknownSteps(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := testModel()
	m.restoreUIState()
	if m.activityScale() != 3 {
		t.Fatalf("default scale is %d", m.activityScale())
	}
	m = finishUIStateSaves(t, press(press(m, 'T'), 'T'))
	restarted := testModel()
	restarted.restoreUIState()
	if restarted.activityScale() != 5 || restarted.stateError != "" {
		t.Fatalf("restored scale %d, error %q", restarted.activityScale(), restarted.stateError)
	}
	for _, scale := range []int{-1, len(activityScales) + 1} {
		if err := saveUIState(m.statePath, uiState{Version: 1, TimeScale: scale}); err == nil {
			t.Fatalf("saved unknown scale %d", scale)
		}
		// Such as one a newer version saved: the other settings must survive.
		if err := os.WriteFile(m.statePath, fmt.Appendf(nil, `{"version":1,"stacked":true,"time_scale":%d}`, scale), 0600); err != nil {
			t.Fatal(err)
		}
		restarted := testModel()
		restarted.restoreUIState()
		if restarted.activityScale() != defaultActivityScale || !restarted.stacked || restarted.stateError != "" {
			t.Fatalf("saved scale %d: scale %d, stacked=%t, error %q", scale, restarted.activityScale(), restarted.stacked, restarted.stateError)
		}
	}
}
