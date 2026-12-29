package ui

import (
	"fmt"
	"hash/fnv"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

const historyRetention = 48 * time.Hour
const activityLimit = 4096
const activitySienna = "\x1b[38;2;205;132;94m"
const activityMaroon = "\x1b[38;2;173;86;104m"
const activityBrown = "\x1b[38;2;160;124;82m"
const activityDarkBlue = "\x1b[38;2;91;113;166m"

type ageMsg time.Time

type timedAgeMsg struct {
	at         time.Time
	generation uint64
}

func (m *model) scheduleAgeTick() tea.Cmd {
	if !m.hasActivityAges() {
		if m.ageRunning {
			m.ageGeneration++
		}
		m.ageRunning = false
		m.ageDue = time.Time{}
		return nil
	}
	delay := m.ageDelay()
	due := m.activityNow().Add(delay)
	if m.ageRunning && !m.ageDue.IsZero() && !due.Before(m.ageDue) {
		return nil
	}
	m.ageRunning = true
	m.ageDue = due
	m.ageGeneration++
	generation := m.ageGeneration
	return tea.Tick(delay, func(at time.Time) tea.Msg { return timedAgeMsg{at, generation} })
}

// Old ages change by the minute. Only recent observations need a one-second
// presentation clock; neither clock performs Git or filesystem inspection.
// Each observation reaches its minute at its own moment, and a long time scale
// can show hundreds, so without a recent one the clock waits at least a second
// and draws those that fell due together.
func (m model) ageDelay() time.Duration {
	delay, least := time.Minute, time.Second
	now, dashboard := m.activityNow(), m.activityStages().window
	consider := func(at time.Time, window time.Duration) {
		age := now.Sub(at)
		if at.IsZero() || age < 0 || age >= window {
			return
		}
		unit := time.Minute
		if age < time.Minute {
			unit, least = time.Second, time.Millisecond
		}
		delay = min(delay, unit-age%unit, window-age)
	}
	for _, at := range m.activity {
		consider(at, dashboard)
	}
	for _, history := range m.hunkHistory {
		for _, hunk := range history.hunks {
			consider(hunk.at, dashboard)
		}
	}
	if m.history {
		for _, record := range m.historyRecords {
			consider(record.At, m.historyDuration())
		}
	}
	return max(least, delay)
}

func (m model) hasActivityAges() bool {
	now, dashboard := m.activityNow(), m.activityStages().window
	within := func(at time.Time, window time.Duration) bool {
		return !at.IsZero() && !at.After(now) && now.Sub(at) < window
	}
	for _, at := range m.activity {
		if within(at, dashboard) {
			return true
		}
	}
	for _, history := range m.hunkHistory {
		for _, hunk := range history.hunks {
			if within(hunk.at, dashboard) {
				return true
			}
		}
	}
	if m.history {
		for _, record := range m.historyRecords {
			if within(record.At, m.historyDuration()) {
				return true
			}
		}
	}
	return false
}

func (m model) activityNow() time.Time {
	if !m.clock.IsZero() {
		return m.clock
	}
	return wallNow()
}

// wallNow reads the wall clock without Go's monotonic reading. Ages subtract
// observation times from this clock, and a monotonic reading stops while the
// computer sleeps: an edit before an overnight sleep looked minutes old.
func wallNow() time.Time { return time.Now().Round(0) }

// advanceClock moves the presentation clock forward and returns it. A tick
// delivered after newer activity must not make that activity look like a future
// observation, which hid it and closed its preview. A step back of more than a
// minute is the wall clock itself being corrected, which the clock follows
// rather than freezing every age until real time catches up.
func (m *model) advanceClock(at time.Time) time.Time {
	if at = at.Round(0); at.After(m.clock) || m.clock.Sub(at) > time.Minute {
		m.clock = at
	}
	return m.clock
}

func activityWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// Directory entries are aggregates of their descendants, including deleted
// paths. The activity gutter never needs another filesystem walk or Git query.
func addActivityPath(paths map[string]bool, root, path string) {
	root, path = filepath.Clean(root), filepath.Clean(path)
	if !activityWithin(root, path) {
		return
	}
	for {
		paths[path] = true
		if path == root {
			return
		}
		path = filepath.Dir(path)
	}
}

func (m *model) recordActivity(paths []string) {
	if m.paused || m.snapshot.Cached || len(paths) == 0 {
		return
	}
	scopes := m.activityScopes
	if !scopes.describes(m.snapshot) {
		scopes = resolveActivityScopes(m.snapshot)
		m.activityScopes = scopes
	}
	touched := map[string]bool{}
	for _, path := range paths {
		isMetadata := false
		for _, root := range scopes.metadata {
			isMetadata = isMetadata || activityWithin(root, path)
		}
		if isMetadata {
			continue
		}
		// Scopes are ordered deepest first: a path in a linked worktree nested
		// inside the main checkout belongs to the linked worktree alone.
		for _, w := range scopes.trees {
			rel, err := filepath.Rel(w.path, path)
			if err != nil || !filepath.IsLocal(rel) {
				rel, err = filepath.Rel(w.real, path)
			}
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			gitPath := "/" + filepath.ToSlash(rel) + "/"
			if !strings.Contains(gitPath, "/.git/") {
				addActivityPath(touched, w.path, filepath.Join(w.path, rel))
			}
			break
		}
	}
	m.mergeActivity(touched)
	m.captureHistory(touched, m.snapshot, monitor.Snapshot{})
}

// activityScopes holds a snapshot's worktree and metadata paths with symlinks
// resolved, so mapping event paths needs no filesystem calls in Update.
type activityScopes struct {
	signature uint64 // the snapshot fields the scopes were resolved from
	metadata  []string
	trees     []activityScope // deepest first
}

type activityScope struct{ path, real string }

func activityScopeSignature(snapshot monitor.Snapshot) uint64 {
	h := fnv.New64a()
	for _, repo := range snapshot.Repositories {
		fmt.Fprintf(h, "%q %t\n", repo.CommonDir, repo.InventoryOnly)
		for _, w := range repo.Worktrees {
			fmt.Fprintf(h, "%q %t %t\n", w.Path, w.Bare, w.Missing)
		}
	}
	return h.Sum64()
}

func (s *activityScopes) describes(snapshot monitor.Snapshot) bool {
	return s != nil && s.signature == activityScopeSignature(snapshot)
}

func resolveActivityScopes(snapshot monitor.Snapshot) *activityScopes {
	scopes := &activityScopes{signature: activityScopeSignature(snapshot)}
	for _, repo := range snapshot.Repositories {
		if repo.CommonDir != "" {
			scopes.metadata = append(scopes.metadata, repo.CommonDir)
			if real, err := filepath.EvalSymlinks(repo.CommonDir); err == nil {
				scopes.metadata = append(scopes.metadata, real)
			}
		}
		if repo.InventoryOnly {
			continue
		}
		for _, w := range repo.Worktrees {
			if w.Bare || w.Missing {
				continue
			}
			real, err := filepath.EvalSymlinks(w.Path)
			if err != nil {
				real = w.Path
			}
			scopes.trees = append(scopes.trees, activityScope{w.Path, real})
		}
	}
	// Matching tries both the registered and the resolved path, so order by the
	// deeper of the two: a nested worktree registered through a shallower
	// symlink must still win over its parent.
	depth := func(s activityScope) int {
		return max(strings.Count(filepath.Clean(s.path), string(filepath.Separator)), strings.Count(filepath.Clean(s.real), string(filepath.Separator)))
	}
	slices.SortStableFunc(scopes.trees, func(a, b activityScope) int { return depth(b) - depth(a) })
	return scopes
}

// A live baseline distinguishes newly observed Git changes from the initial
// inventory. Raw .git writes (locks, bookkeeping) never light every checkout.
func (m *model) recordSnapshotActivity(next monitor.Snapshot) { m.recordObservedSnapshot(next, false) }

// recordObservedSnapshot also records a refresh requested with r during a
// pause: its snapshot becomes the baseline, so changes it saw would otherwise
// never be recorded.
func (m *model) recordObservedSnapshot(next monitor.Snapshot, requested bool) {
	previous := m.snapshot
	if (m.paused && !requested) || previous.Cached || next.Cached || previous.SchemaVersion == 0 {
		return
	}
	oldRepos := map[string]monitor.Repository{}
	for _, repo := range previous.Repositories {
		oldRepos[repoKey(repo)] = repo
	}
	touched := map[string]bool{}
	for _, repo := range next.Repositories {
		if repo.InventoryOnly || repo.CommonDir == "" || len(repo.Errors) != 0 {
			continue
		}
		oldRepo, existed := oldRepos[repoKey(repo)]
		if existed && !oldRepo.InventoryOnly && (!slices.Equal(oldRepo.Branches, repo.Branches) || !reflect.DeepEqual(oldRepo.Config, repo.Config)) {
			touched[repoKey(repo)] = true
		}
		oldTrees := map[string]monitor.Worktree{}
		for _, w := range oldRepo.Worktrees {
			oldTrees[w.Path] = w
		}
		for _, w := range repo.Worktrees {
			old, known := oldTrees[w.Path]
			delete(oldTrees, w.Path)
			if !known {
				touched[w.Path] = true
				continue
			}
			if oldRepo.InventoryOnly || old.Error != "" || w.Error != "" {
				continue
			}
			if old.Head != w.Head || old.Branch != w.Branch || old.Detached != w.Detached || old.Operation != w.Operation || old.Locked != w.Locked || old.Missing != w.Missing || !reflect.DeepEqual(old.Config, w.Config) {
				touched[w.Path] = true
			}
			if old.Status == nil || w.Status == nil {
				continue
			}
			before := map[string]monitor.Change{}
			for _, c := range old.Status.Changes {
				before[c.Path] = c
			}
			for _, c := range w.Status.Changes {
				if prior, ok := before[c.Path]; !ok || prior != c {
					addActivityPath(touched, w.Path, filepath.Join(w.Path, c.Path))
				}
				delete(before, c.Path)
			}
			for name := range before {
				addActivityPath(touched, w.Path, filepath.Join(w.Path, name))
			}
		}
		if next.Complete && existed && !oldRepo.InventoryOnly && len(oldTrees) > 0 {
			touched[repoKey(repo)] = true
			for path := range oldTrees {
				touched[path] = true
			}
		}
	}
	if next.Complete {
		seen := map[string]bool{}
		for _, repo := range next.Repositories {
			seen[repoKey(repo)] = true
		}
		for _, repo := range previous.Repositories {
			if !seen[repoKey(repo)] && !repo.InventoryOnly {
				touched[repoKey(repo)] = true
				for _, w := range repo.Worktrees {
					touched[w.Path] = true
				}
			}
		}
	}
	m.mergeActivity(touched)
	m.captureHistory(touched, next, previous)
}

func (m *model) mergeActivity(paths map[string]bool) {
	if len(paths) == 0 {
		return
	}
	m.advanceClock(wallNow())
	m.activity = maps.Clone(m.activity)
	if m.activity == nil {
		m.activity = map[string]time.Time{}
	}
	for path := range paths {
		m.activity[path] = m.clock
	}
	m.pruneActivity()
	m.noteBaselinePaths(paths)
}

func (m *model) pruneActivity() {
	now := m.activityNow()
	var expired []string
	for path, at := range m.activity {
		if now.Sub(at) >= historyRetention {
			expired = append(expired, path)
		}
	}
	if len(expired) != 0 {
		m.activity = maps.Clone(m.activity)
		for _, path := range expired {
			delete(m.activity, path)
		}
	}
	if len(m.activity) <= activityLimit {
		return
	}
	// Keep recent entries and their worktree/repository summaries when a burst
	// exceeds the display budget. Existing entries can still be refreshed.
	roots := map[string]bool{}
	for _, repo := range m.snapshot.Repositories {
		roots[repoKey(repo)] = true
		for _, w := range repo.Worktrees {
			roots[w.Path] = true
		}
	}
	paths := slices.Collect(maps.Keys(m.activity))
	slices.SortFunc(paths, func(a, b string) int {
		if n := m.activity[b].Compare(m.activity[a]); n != 0 {
			return n
		}
		if roots[a] != roots[b] {
			if roots[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	m.activity = maps.Clone(m.activity)
	for _, path := range paths[activityLimit:] {
		delete(m.activity, path)
	}
}

func (m model) hasRecentActivity() bool {
	now, window := m.activityNow(), m.activityStages().window
	for _, at := range m.activity {
		if now.Sub(at) < window {
			return true
		}
	}
	for _, history := range m.hunkHistory {
		for _, hunk := range history.hunks {
			if !hunk.at.IsZero() && now.Sub(hunk.at) < window {
				return true
			}
		}
	}
	return false
}

func (m model) activityGlyph(at time.Time) string {
	if at.IsZero() || at.After(m.activityNow()) || m.snapshot.Cached {
		return " "
	}
	age, stages := m.activityNow().Sub(at), m.activityStages()
	switch {
	case age < stages.filled:
		return "●"
	case age < stages.half:
		return "◐"
	case age < stages.window:
		return "○"
	default:
		return " "
	}
}

func (m model) activityMarker(at time.Time, active bool, restore string) string {
	glyph := m.activityGlyph(at)
	if glyph == " " || active {
		return glyph
	}
	color := cyan
	age, stages := m.activityNow().Sub(at), m.activityStages()
	switch {
	case age < stages.filled:
	case age < stages.half:
		color = iconYellow
	case age < stages.sienna:
		color = activitySienna
	case age < stages.maroon:
		color = activityMaroon
	case age < stages.brown:
		color = activityBrown
	default:
		color = activityDarkBlue
	}
	return color + glyph + restore
}

func (m model) repositoryActivity(repo monitor.Repository) time.Time {
	if repo.InventoryOnly || m.snapshot.Cached {
		return time.Time{}
	}
	latest := m.activity[repoKey(repo)]
	for i, w := range repo.Worktrees {
		if !m.worktreeVisible(repo, w) || !m.shownByFilters(repo, i) {
			continue
		}
		if at := m.activity[w.Path]; at.After(latest) {
			latest = at
		}
	}
	return latest
}

func (m model) activityLabel(path string) string {
	return m.activityTimeLabel(m.activity[path])
}

func (m model) activityTimeLabel(at time.Time) string {
	if m.snapshot.Cached {
		return ""
	}
	return elapsedAge(m.activityNow(), at, m.activityStages().window)
}

// fitAge shortens an age label to its largest unit in a narrow window, where
// "2h 15m ago" would leave no room for the name it belongs to.
func (m model) fitAge(age string) string {
	if m.narrow() {
		age, _, _ = strings.Cut(age, " ")
	}
	return age
}

// ageSuffix ends a row with its age: "changed · 2h 15m ago", or "changed 2h"
// in a narrow window.
func (m model) ageSuffix(age string) string {
	if m.narrow() {
		return " " + m.fitAge(age)
	}
	return " · " + age
}

// ageRoom is the width a row reserves for an age's suffix: the widest label of
// its unit, or the age blinks out and the name beside it reflows as the digits
// change.
func (m model) ageRoom(age string) int {
	if m.narrow() {
		return ansi.StringWidth(m.ageSuffix("59m ago"))
	}
	if strings.Contains(age, "h") {
		return ansi.StringWidth(" · 11h 59m ago")
	}
	return ansi.StringWidth(" · 59m ago")
}

func elapsedAge(now, at time.Time, window time.Duration) string {
	if at.IsZero() || at.After(now) || now.Sub(at) >= window {
		return ""
	}
	seconds := max(0, int(now.Sub(at).Seconds()))
	if seconds < 60 {
		return fmt.Sprintf("%ds ago", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm ago", seconds/60)
	}
	if seconds/60%60 == 0 {
		return fmt.Sprintf("%dh ago", seconds/3600)
	}
	return fmt.Sprintf("%dh %dm ago", seconds/3600, seconds/60%60)
}
