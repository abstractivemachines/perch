package ui

import (
	"context"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

const streamCacheFiles = 64
const streamCacheBytes = 8 << 20
const streamCacheMemory = 32 << 20
const streamFileGap = 3

// A section remains in the stream when its preview is evicted. Remembering its
// height keeps other files at the same scroll positions until it is read again.
// Prepared previews are immutable; all slice edits copy the model's backing array.
type diffSection struct {
	key                  diffKey
	change               monitor.Change
	diff                 monitor.Diff
	prepared             *preparedDiff
	err                  string
	ready, dirty, manual bool
	heights              [4]int
	memory               int
}

// streamAnchor records a reading position. Split/unified and folded/unfolded
// layouts of one preview have different row counts, so a row number alone
// pointed at a different line after a layout change; the source line does not.
type streamAnchor struct {
	path     string
	offset   int           // row within the section, in the layout it came from
	line     int           // source line shown on that row, or -1
	past     int           // rows past the plan: the truncation notice and the gap before the next file
	prepared *preparedDiff // the preview and layout the row belongs to
	shape    int
}

func defaultStaged(change monitor.Change, filter string) bool {
	return filter == "staged" || (change.Index != "." && change.Index != "?" && change.Worktree == ".")
}

func (m *model) cancelStreamLoad() {
	if m.cancelDiff != nil {
		m.cancelDiff()
		m.cancelDiff = nil
		m.generation++
	}
	m.loadingKey = diffKey{}
}

// Reconcile only the current worktree's file inventory. Files retain their own
// comparison side: staged-only files open staged, other files open working edits.
// The s toggle changes the current file, not the rest of the stream.
func (m *model) reconcileStream(result *monitor.RefreshResult) {
	w := m.current()
	if w == nil || m.inventoryOnly() || m.snapshot.Cached {
		m.cancelStreamLoad()
		m.stream, m.streamPath, m.streamFilter = nil, "", ""
		m.diff, m.prepared, m.diffError, m.diffBusy = monitor.Diff{}, nil, "", false
		return
	}
	same := m.streamPath == w.Path && m.streamFilter == m.filter
	previous := map[string]diffSection{}
	if same {
		for _, section := range m.stream {
			previous[section.key.path] = section
		}
	} else {
		m.cancelStreamLoad()
		m.scroll, m.horizontal = 0, 0
	}
	changes := m.changes()
	next := make([]diffSection, 0, len(changes))
	keepLoading := false
	for _, change := range changes {
		old, exists := previous[change.Path]
		staged := defaultStaged(change, m.filter)
		if exists && old.manual {
			staged = old.key.staged
		}
		key := diffKey{worktree: w.Path, path: change.Path, original: change.Original, kind: change.Kind, staged: staged}
		section := diffSection{key: key, change: change}
		if exists && old.key == key {
			section = old
			section.change = change
			if old.change != change {
				section.dirty = true
			}
		}
		invalid := result != nil && result.AffectsDiff(w.Path, change.Path)
		if invalid {
			section.dirty = true
		}
		if key == m.loadingKey && !invalid && (!exists || old.change == change) {
			keepLoading = true
		}
		next = append(next, section)
	}
	if m.cancelDiff != nil && !keepLoading {
		m.cancelStreamLoad()
	}
	m.stream, m.streamPath, m.streamFilter = next, w.Path, m.filter
	if len(next) == 0 || m.pendingDiffEnd != next[len(next)-1].key {
		m.pendingDiffEnd = diffKey{}
	}
	if len(next) == 0 {
		m.scroll = 0
		m.diff, m.prepared, m.diffError, m.diffBusy = monitor.Diff{}, nil, "", false
	}
}

func (m model) streamShape() int {
	shape := 0
	if m.split && m.diffWidth() >= 78 {
		shape++
	}
	if m.unfold {
		shape += 2
	}
	return shape
}

func (m model) sectionRows(section diffSection) []diffRow {
	return m.sectionRowsRange(section, 0, m.sectionHeight(section))
}
func (m model) sectionRowsRange(section diffSection, start, end int) []diffRow {
	start = max(0, start)
	end = min(end, m.sectionHeight(section))
	if end <= start {
		return nil
	}
	if section.ready {
		if section.err != "" {
			return []diffRow{{unified: red + safe(section.err) + reset}}
		}
		if section.diff.Text == "" {
			return []diffRow{{unified: muted + "No changes on this side · s switches staged/unstaged" + reset}}
		}
		p := section.prepared
		if p == nil {
			p = prepareDiff(section.diff.Text, section.key.path)
		}
		rows := p.rowsRange(m.split && m.diffWidth() >= 78, m.horizontal, !m.unfold, start, end)
		local := m
		local.diff, local.diffKey = section.diff, section.key
		local.decorateHunks(rows, p)
		body := len(p.plans[m.streamShape()].rows)
		if section.diff.Truncated && start <= body && end > body {
			rows = append(rows, diffRow{unified: muted + "Preview truncated at 512 KiB" + reset})
		}
		return rows
	}
	rows := make([]diffRow, end-start)
	for i := range rows {
		rows[i].unified = muted + "Loading diff…" + reset
	}
	return rows
}
func (m model) streamHeader(i int) diffRow {
	section := m.stream[i]
	mode := "unstaged"
	if section.key.staged {
		mode = "staged"
	}
	if section.change.Kind == "untracked" {
		mode = "untracked"
	}
	name := safe(section.key.path)
	if section.key.original != "" {
		name = safe(section.key.original) + " → " + name
	}
	label := fmt.Sprintf(" %s %s · %s · %d/%d", fileTypeIcon(section.key.path).glyph, name, mode, i+1, len(m.stream))
	if section.dirty && section.ready {
		label += " · updating…"
	}
	return diffRow{unified: bold + cyan + label + reset, fileHeader: true, fileIndex: i}
}
func (m model) streamChunk(i, start, end int) []diffRow {
	end = min(end, m.streamSectionHeight(i))
	start = max(0, start)
	if end <= start {
		return nil
	}
	rows := make([]diffRow, 0, end-start)
	if start == 0 {
		rows = append(rows, m.streamHeader(i))
	}
	body := m.sectionHeight(m.stream[i])
	rows = append(rows, m.sectionRowsRange(m.stream[i], max(0, start-1), min(body, end-1))...)
	for at := max(start, body+1); at < end; at++ {
		rows = append(rows, diffRow{fileDivider: at == body+2, fileSpacer: at != body+2})
	}
	for j := range rows {
		rows[j].fileIndex = i
		rows[j].sourceRow = start + j
	}
	return rows
}
func (m model) streamRows() []diffRow { return m.streamRowsRange(0, len(m.stream)-1) }
func (m model) streamRowsRange(first, last int) []diffRow {
	var rows []diffRow
	for i := first; i <= last; i++ {
		rows = append(rows, m.streamChunk(i, 0, m.streamSectionHeight(i))...)
	}
	wide, compact := m.streamGutterWidths()
	sizeDiffGutters(rows, wide, compact)
	return rows
}

// Include only the requested body range and up to three preceding sticky rows.
// Geometry comes from immutable source indices, so large files are not formatted
// or allocated in full on scroll, mouse movement, or activity ticks.
func (m model) streamWindow(start, end int) ([]diffRow, int) {
	start = max(0, min(start, m.diffRowCount()-1))
	end = min(end, m.diffRowCount())
	first, offset := m.streamLocation(start)
	section := m.stream[first]
	var rows []diffRow
	if offset > 0 {
		rows = append(rows, m.streamHeader(first))
	}
	if section.ready && section.err == "" && section.prepared != nil && section.diff.Text != "" {
		plan := section.prepared.plans[m.streamShape()]
		at, found := slices.BinarySearch(plan.hunks, offset-1)
		if !found {
			at--
		}
		if at >= 0 {
			header := 1 + plan.hunks[at]
			for _, pos := range []int{header, header + 1} {
				if pos < offset {
					rows = append(rows, m.streamChunk(first, pos, pos+1)...)
				}
			}
		}
	}
	origin := start - len(rows)
	base := start - offset
	for i := first; i < len(m.stream) && base < end; i++ {
		height := m.streamSectionHeight(i)
		rows = append(rows, m.streamChunk(i, max(0, start-base), min(height, end-base))...)
		base += height
	}
	wide, compact := m.streamGutterWidths()
	sizeDiffGutters(rows, wide, compact)
	return rows, origin
}
func (m model) diffViewportRows(height int) ([]diffRow, int) {
	if len(m.stream) == 0 {
		return m.renderRows(), m.scroll
	}
	rows, origin := m.streamWindow(m.scroll, m.scroll+max(1, height)+3)
	return rows, m.scroll - origin
}

func (m model) diffAnchor() streamAnchor { return m.anchorAt(m.scroll) }

func (m model) anchorAt(row int) streamAnchor {
	if len(m.stream) == 0 {
		return streamAnchor{}
	}
	index, offset := m.streamLocation(row)
	section := m.stream[index]
	anchor := streamAnchor{path: section.key.path, offset: offset, line: -1, prepared: section.prepared, shape: m.streamShape()}
	if p := planned(section); p != nil && offset >= 1 {
		if rows := p.plans[anchor.shape].rows; offset-1 < len(rows) {
			anchor.line = planRowLine(rows, offset-1)
		} else {
			anchor.past = offset - len(rows)
		}
	}
	return anchor
}

// planned returns a section's prepared preview when its rows come from a plan.
func planned(section diffSection) *preparedDiff {
	if section.ready && section.err == "" && section.diff.Text != "" {
		return section.prepared
	}
	return nil
}

func primaryLine(r plannedRow) int {
	if r.left >= 0 {
		return int(r.left)
	}
	return int(r.right)
}

// planRowLine returns the source line a plan row shows: a fold stands for the
// first line it hides, and a hunk's detail row for the hunk header.
func planRowLine(rows []plannedRow, i int) int {
	if line := primaryLine(rows[i]); line >= 0 {
		return line
	}
	for j := i - 1; j >= 0; j-- {
		if line := primaryLine(rows[j]); line >= 0 {
			if rows[i].kind == planFold {
				return line + 1
			}
			return line
		}
	}
	return -1
}

// planLineRow finds the row showing a source line, or the fold hiding it.
func planLineRow(rows []plannedRow, line int) (int, bool) {
	last := -1
	for i, r := range rows {
		if int(r.left) == line || int(r.right) == line {
			return i, true
		}
		if r.kind == planFold && last >= 0 && last < line {
			next := -1
			for _, after := range rows[i+1:] {
				if next = primaryLine(after); next >= 0 {
					break
				}
			}
			if next < 0 || line < next {
				return i, true
			}
		}
		if l := primaryLine(r); l >= 0 {
			last = l
		}
	}
	return 0, false
}

// anchorRow returns the anchor's stream row in the current layout. A layout
// change of the same preview translates through the source line; refreshed
// content keeps the row offset, as before.
func (m model) anchorRow(anchor streamAnchor) (int, bool) {
	start := 0
	for i, section := range m.stream {
		height := m.streamSectionHeight(i)
		if section.key.path != anchor.path {
			start += height
			continue
		}
		local := anchor.offset
		if p := planned(section); p != nil && p == anchor.prepared && m.streamShape() != anchor.shape {
			if anchor.line >= 0 {
				if row, ok := planLineRow(p.plans[m.streamShape()].rows, anchor.line); ok {
					local = 1 + row
				}
			} else if anchor.past > 0 {
				local = len(p.plans[m.streamShape()].rows) + anchor.past
			}
		}
		return start + min(local, height-1), true
	}
	return 0, false
}

func (m model) sectionStart(index int) int {
	start := 0
	for i := range min(index, len(m.stream)) {
		start += m.streamSectionHeight(i)
	}
	return start
}

func (m model) sectionHeight(section diffSection) int {
	if section.ready && (section.err != "" || section.diff.Text == "") {
		return 1
	}
	if height := section.heights[m.streamShape()]; height > 0 {
		return height
	}
	if section.ready && section.prepared != nil {
		height := len(section.prepared.plans[m.streamShape()].rows)
		if section.diff.Truncated {
			height++
		}
		return height
	}
	return 1
}

func (m model) streamSectionHeight(index int) int {
	height := 1 + m.sectionHeight(m.stream[index])
	if index < len(m.stream)-1 {
		height += streamFileGap
	}
	return height
}

// Navigation uses measured section heights, without formatting every cached
// line on each keypress, mouse movement, timer tick, or load completion.
func (m model) streamLocation(scroll int) (index, offset int) {
	offset = max(0, scroll)
	for i := range m.stream {
		height := m.streamSectionHeight(i)
		if offset < height || i == len(m.stream)-1 {
			return i, min(offset, height-1)
		}
		offset -= height
	}
	return 0, 0
}

func (m model) diffRowCount() int {
	if len(m.stream) == 0 {
		return len(m.renderRows())
	}
	count := 0
	for i := range m.stream {
		count += m.streamSectionHeight(i)
	}
	return count
}

func (m *model) restoreDiffAnchor(anchor streamAnchor) {
	if anchor.path == "" || len(m.stream) == 0 {
		return
	}
	if row, ok := m.anchorRow(anchor); ok {
		m.scroll = row
		return
	}
	// If the current file was committed or removed, show the closest surviving
	// file rather than retaining an offset into an unrelated file's contents.
	m.jumpToDiffFile(min(m.file, len(m.stream)-1))
}

func (m *model) jumpToDiffFile(index int) {
	start := 0
	for i := range m.stream {
		if i == index {
			m.scroll = start
			return
		}
		start += m.streamSectionHeight(i)
	}
}

func (m *model) syncDiffSelection() {
	if len(m.stream) == 0 {
		return
	}
	m.scroll = max(0, min(m.scroll, m.diffRowCount()-1))
	index, _ := m.streamLocation(m.scroll)
	if m.file != index {
		m.fileManual = false
	}
	m.file = index
	section := m.stream[index]
	m.diff, m.prepared, m.diffKey = section.diff, section.prepared, section.key
	m.diffError, m.diffBusy, m.staged = section.err, !section.ready || section.dirty, section.key.staged
}

// Prioritize the viewport, then one neighboring file on either side. Loading is
// serial and cancellable; navigation never launches a process for every file.
func (m model) wantedDiffSections() []int {
	if len(m.stream) == 0 {
		return nil
	}
	_, height := m.paneHeights()
	first, _ := m.streamLocation(m.scroll)
	last, _ := m.streamLocation(m.scroll + height)
	last = min(last, first+streamCacheFiles-3)
	wanted := []int{first}
	for i := first + 1; i <= last; i++ {
		wanted = append(wanted, i)
	}
	if last+1 < len(m.stream) && m.stream[first].memory <= streamCacheMemory && m.stream[last+1].memory <= streamCacheMemory/4 {
		wanted = append(wanted, last+1)
	}
	if first > 0 && m.stream[first].memory <= streamCacheMemory && m.stream[first-1].memory <= streamCacheMemory/4 {
		wanted = append(wanted, first-1)
	}
	return wanted
}

func (m *model) scheduleStream() tea.Cmd {
	if (m.paused && !m.pausedDiff) || m.snapshot.Cached || m.inventoryOnly() || len(m.stream) == 0 {
		return nil
	}
	wanted := m.wantedDiffSections()
	if m.cancelDiff != nil {
		current := m.stream[wanted[0]]
		if current.key == m.loadingKey || (current.ready && !current.dirty) {
			for _, i := range wanted {
				if m.stream[i].key == m.loadingKey {
					return nil
				}
			}
		}
		m.cancelStreamLoad()
	}
	for _, i := range wanted {
		section := m.stream[i]
		if section.ready && !section.dirty {
			continue
		}
		ctx, cancel := context.WithCancel(m.ctx)
		m.generation++
		generation, key, change := m.generation, section.key, section.change
		m.cancelDiff, m.loadingKey = cancel, key
		return func() tea.Msg {
			return readDiffPreview(ctx, generation, key, change)
		}
	}
	return nil
}

// Read and prepare one bounded preview off the UI thread for either view.
func readDiffPreview(ctx context.Context, generation int, key diffKey, change monitor.Change) diffMsg {
	diff, err := monitor.FileDiff(ctx, key.worktree, change, key.staged)
	var prepared *preparedDiff
	heights := [4]int{1, 1, 1, 1}
	if err == nil && ctx.Err() == nil {
		prepared = prepareDiff(diff.Text, key.path)
		if diff.Text != "" {
			for shape := range heights {
				if ctx.Err() != nil {
					break
				}
				heights[shape] = len(prepared.plans[shape].rows)
				if diff.Truncated {
					heights[shape]++
				}
			}
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	memory := len(diff.Text)
	if prepared != nil {
		memory += prepared.memoryBytes()
	}
	return diffMsg{generation: generation, key: key, diff: diff, err: err, prepared: prepared, heights: heights, memory: memory}
}

func (m *model) acceptStreamDiff(msg diffMsg) {
	if msg.key.path == "" || msg.key != m.loadingKey {
		return
	}
	anchor := m.diffAnchor()
	if m.cancelDiff != nil {
		m.cancelDiff()
		m.cancelDiff = nil
	}
	m.loadingKey = diffKey{}
	m.stream = slices.Clone(m.stream)
	for i := range m.stream {
		section := &m.stream[i]
		if section.key != msg.key {
			continue
		}
		section.diff, section.prepared, section.err = msg.diff, msg.prepared, ""
		section.ready, section.dirty = true, false
		if msg.err != nil {
			section.err = msg.err.Error()
		} else if !msg.diff.Truncated && !msg.diff.Binary && msg.prepared != nil {
			m.observeHunks(msg.key, msg.prepared)
		}
		// Geometry is prepared off the UI thread and survives cache eviction.
		section.heights = msg.heights
		section.memory = msg.memory
		break
	}
	m.restoreDiffAnchor(anchor)
	if m.pendingDiffEnd == msg.key {
		m.scroll = m.diffRowCount() - 1
		m.pendingDiffEnd = diffKey{}
	}
	m.evictDiffSections()
	m.syncDiffSelection()
}

func (m *model) evictDiffSections() {
	wanted := m.wantedDiffSections()
	bytes, memory, count := 0, 0, 0
	for _, section := range m.stream {
		if section.ready {
			bytes += len(section.diff.Text)
			memory += section.memory
			count++
		}
	}
	// Evict distant previews first. Visible sections and immediate neighbors may
	// exceed the byte target; each preview still has the monitor's individual cap.
	for bytes > streamCacheBytes || memory > streamCacheMemory || count > streamCacheFiles {
		victim, distance := -1, -1
		for i, section := range m.stream {
			if !section.ready || slices.Contains(wanted, i) {
				continue
			}
			d := i - m.file
			if d < 0 {
				d = -d
			}
			if d > distance {
				victim, distance = i, d
			}
		}
		if victim < 0 {
			break
		}
		section := &m.stream[victim]
		bytes -= len(section.diff.Text)
		memory -= section.memory
		count--
		section.diff, section.prepared, section.err, section.ready = monitor.Diff{}, nil, "", false
	}
}
