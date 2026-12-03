package ui

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
)

type codeLine struct {
	color      string
	text       string
	sign       byte
	old, new   int
	hunk       bool
	start, end int // changed rune interval within a paired replacement
	tokens     []chroma.Token
}
type preparedDiff struct {
	lines []codeLine
	hunks []diffHunk
	plans [4]diffPlan
	// Widest undecorated hunk gutter (labels and counts) in each width class,
	// so the stream can size one gutter for every file without formatting.
	gutterWide, gutterCompact int
}

// hunkFingerprints counts and fingerprints each hunk of a patch. Displayed
// previews and background baselines both use it: if their fingerprints
// differed, every hunk would look new on the first view after a baseline.
func hunkFingerprints(text string) []diffHunk {
	var hunks []diffHunk
	inside := false
	hash := hmac.New(sha256.New, fingerprintKey())
	finish := func() {
		if inside {
			copy(hunks[len(hunks)-1].fingerprint[:], hash.Sum(nil))
		}
		hash.Reset()
	}
	for _, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(raw, "diff --git ") {
			finish()
			inside = false
		}
		if strings.HasPrefix(raw, "@@ ") {
			finish()
			hunks = append(hunks, diffHunk{})
			inside = true
			continue
		}
		if !inside || (!strings.HasPrefix(raw, "+") && !strings.HasPrefix(raw, "-") && !strings.HasPrefix(raw, "\\ No newline")) {
			continue
		}
		// Ignore ranges and context: line shifts alone do not mean a hunk
		// changed. Hash raw patch text before terminal escaping or lexing.
		hash.Write([]byte(raw))
		hash.Write([]byte{'\n'})
		if raw[0] == '+' {
			hunks[len(hunks)-1].added++
		} else if raw[0] == '-' {
			hunks[len(hunks)-1].deleted++
		}
	}
	finish()
	return hunks
}

// Parse and lex once in the asynchronous diff command, never on each animation
// frame or mouse move. Highlight the old/new hunk fragments independently.
func prepareDiff(text, name string) *preparedDiff {
	p := &preparedDiff{}
	defer func() {
		for i := range p.lines {
			// A lexer is presentation only: never let normalization, incomplete
			// tokens, or unusual source text alter the patch we display.
			var raw strings.Builder
			for _, token := range p.lines[i].tokens {
				raw.WriteString(token.Value)
			}
			if raw.String() != p.lines[i].text {
				p.lines[i].tokens = nil
			}
			p.lines[i].color = p.lines[i].paint()
		}
		for shape := range p.plans {
			p.plans[shape] = p.makePlan(shape&1 != 0, shape&2 == 0)
		}
		for _, hunk := range p.hunks {
			p.gutterWide = max(p.gutterWide, ansi.StringWidth(hunk.gutter()), ansi.StringWidth(hunk.details(" ", "", diffGutterWidth)))
			p.gutterCompact = max(p.gutterCompact, ansi.StringWidth(hunk.compactGutter()), ansi.StringWidth(hunk.details(" ", "", compactDiffGutterWidth)))
		}
	}()
	p.hunks = hunkFingerprints(text)
	inside := false
	old, new := 0, 0
	for _, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		l := codeLine{text: safe(raw), start: -1, end: -1}
		if strings.HasPrefix(raw, "diff --git ") {
			inside = false
		}
		if strings.HasPrefix(raw, "@@ ") {
			f := strings.Fields(raw)
			if len(f) >= 3 {
				old, new = rangeStart(f[1]), rangeStart(f[2])
			}
			l.hunk = true
			inside = true
		} else if inside && len(raw) > 0 && (raw[0] == ' ' || raw[0] == '+' || raw[0] == '-') {
			l.sign = raw[0]
			l.text = safe(raw[1:])
			if l.sign != '+' {
				l.old = old
				old++
			}
			if l.sign != '-' {
				l.new = new
				new++
			}
		}
		p.lines = append(p.lines, l)
	}
	for i := 0; i < len(p.lines); i++ {
		if p.lines[i].sign != '-' && p.lines[i].sign != '+' {
			continue
		}
		var deleted, added []int
		j := i
		for j < len(p.lines) && (p.lines[j].sign == '-' || p.lines[j].sign == '+') {
			if p.lines[j].sign == '-' {
				deleted = append(deleted, j)
			} else {
				added = append(added, j)
			}
			j++
		}
		for k := 0; k < min(len(deleted), len(added)); k++ {
			a, b := &p.lines[deleted[k]], &p.lines[added[k]]
			ar, br := []rune(a.text), []rune(b.text)
			start := 0
			for start < min(len(ar), len(br)) && ar[start] == br[start] {
				start++
			}
			x, y := len(ar), len(br)
			for x > start && y > start && ar[x-1] == br[y-1] {
				x--
				y--
			}
			a.start, a.end, b.start, b.end = start, x, start, y
		}
		i = j - 1
	}
	lexer := lexers.Match(name)
	if lexer == nil {
		return p
	}
	// Reset lexer state across omitted hunk gaps; retain multiline state inside
	// each fragment. Unknown languages retain ordinary readable diff colours.
	for begin := 0; begin < len(p.lines); {
		end := begin + 1
		for end < len(p.lines) && !p.lines[end].hunk {
			end++
		}
		for _, side := range []byte{'-', '+'} {
			var source strings.Builder
			var indexes []int
			for i := begin; i < end; i++ {
				l := p.lines[i]
				if l.sign == ' ' || l.sign == side {
					source.WriteString(l.text)
					source.WriteByte('\n')
					indexes = append(indexes, i)
				}
			}
			if len(indexes) == 0 {
				continue
			}
			it, err := lexer.Tokenise(nil, source.String())
			if err != nil {
				continue
			}
			line := 0
			for token := it(); token != chroma.EOF && line < len(indexes); token = it() {
				parts := strings.Split(token.Value, "\n")
				for j, part := range parts {
					if line >= len(indexes) {
						break
					}
					index := indexes[line]
					if (side == '-' || p.lines[index].sign == '+') && part != "" {
						p.lines[index].tokens = append(p.lines[index].tokens, chroma.Token{Type: token.Type, Value: part})
					}
					if j < len(parts)-1 {
						line++
					}
				}
			}
		}
		begin = end
	}
	return p
}
func tokenColor(t chroma.TokenType) string {
	switch {
	case t >= chroma.Keyword && t < chroma.Name:
		return "\x1b[95m"
	case t >= chroma.LiteralString && t < chroma.LiteralString+100:
		return "\x1b[33m"
	case t >= chroma.LiteralNumber && t < chroma.LiteralNumber+100:
		return "\x1b[96m"
	case t >= chroma.Comment && t < chroma.Comment+1000:
		return muted
	case t >= chroma.NameFunction && t < chroma.NameFunction+100:
		return "\x1b[94m"
	}
	return "\x1b[39m"
}
func (l codeLine) paint() string {
	tokens := l.tokens
	if len(tokens) == 0 {
		tokens = []chroma.Token{{Type: chroma.Text, Value: l.text}}
	}
	bg := "\x1b[49m"
	if l.sign == '-' {
		bg = "\x1b[48;5;52m"
	}
	if l.sign == '+' {
		bg = "\x1b[48;5;22m"
	}
	var b strings.Builder
	position := 0
	lastStyle := ""
	for _, t := range tokens {
		fg := tokenColor(t.Type)
		for _, r := range t.Value {
			background := bg
			if position >= l.start && position < l.end {
				if l.sign == '-' {
					background = "\x1b[48;5;88m"
				}
				if l.sign == '+' {
					background = "\x1b[48;5;28m"
				}
			}
			if style := background + fg; style != lastStyle {
				b.WriteString(style)
				lastStyle = style
			}
			b.WriteRune(r)
			position++
		}
	}
	return b.String() + reset
}
func (l codeLine) colored(horizontal int) string {
	if horizontal == 0 {
		return l.color
	}
	return ansi.Cut(l.color, horizontal, max(horizontal, ansi.StringWidth(l.color))) + reset
}
func (l codeLine) formatted(split bool, horizontal int) string {
	nums := number(l.old) + " " + number(l.new)
	if split {
		n := l.old
		if l.sign == '+' {
			n = l.new
		}
		nums = number(n)
	}
	color := ""
	if l.sign == '-' {
		color = red
	}
	if l.sign == '+' {
		color = green
	}
	return muted + nums + reset + " " + color + string(l.sign) + reset + l.colored(horizontal)
}

// Plans contain source indices, never formatted lines. Build them once with
// syntax preparation, then format just the viewport and its pinned headers.
type plannedRow struct {
	left, right, hunk, omitted int32
	kind                       byte
}
type diffPlan struct {
	rows  []plannedRow
	hunks []int
}

const (
	planMeta byte = iota
	planContext
	planSingle
	planPair
	planFold
	planHunk
	planDetails
)

func (p *preparedDiff) makePlan(split, fold bool) diffPlan {
	plan := diffPlan{}
	hunk := int32(0)
	add := func(kind byte, left, right, omitted int) {
		plan.rows = append(plan.rows, plannedRow{int32(left), int32(right), hunk, int32(omitted), kind})
	}
	for i := 0; i < len(p.lines); i++ {
		l := p.lines[i]
		if l.sign == 0 {
			if strings.HasPrefix(l.text, "diff --git ") || strings.HasPrefix(l.text, "index ") || strings.HasPrefix(l.text, "--- ") || strings.HasPrefix(l.text, "+++ ") {
				continue
			}
			if l.hunk {
				hunk++
				plan.hunks = append(plan.hunks, len(plan.rows))
				add(planHunk, i, -1, 0)
				add(planDetails, -1, -1, 0)
			} else {
				add(planMeta, i, -1, 0)
			}
			continue
		}
		if l.sign == ' ' && fold {
			end := i
			for end < len(p.lines) && p.lines[end].sign == ' ' {
				end++
			}
			if end-i > 5 {
				add(planContext, i, -1, 0)
				add(planContext, i+1, -1, 0)
				add(planFold, -1, -1, end-i-4)
				add(planContext, end-2, -1, 0)
				add(planContext, end-1, -1, 0)
				i = end - 1
				continue
			}
		}
		if split && (l.sign == '-' || l.sign == '+') {
			var deleted, added []int
			for i < len(p.lines) && (p.lines[i].sign == '-' || p.lines[i].sign == '+') {
				if p.lines[i].sign == '-' {
					deleted = append(deleted, i)
				} else {
					added = append(added, i)
				}
				i++
			}
			i--
			for j := 0; j < max(len(deleted), len(added)); j++ {
				left, right := -1, -1
				if j < len(deleted) {
					left = deleted[j]
				}
				if j < len(added) {
					right = added[j]
				}
				add(planPair, left, right, 0)
			}
			continue
		}
		if l.sign == ' ' {
			add(planContext, i, -1, 0)
		} else {
			add(planSingle, i, -1, 0)
		}
	}
	return plan
}
func (p *preparedDiff) plan(split, fold bool) diffPlan {
	shape := 0
	if split {
		shape++
	}
	if !fold {
		shape += 2
	}
	return p.plans[shape]
}
func (p *preparedDiff) rows(split bool, horizontal int, fold bool) []diffRow {
	return p.rowsRange(split, horizontal, fold, 0, len(p.plan(split, fold).rows))
}
func (p *preparedDiff) rowsRange(split bool, horizontal int, fold bool, start, end int) []diffRow {
	plan := p.plan(split, fold)
	start = max(0, start)
	end = min(end, len(plan.rows))
	rows := make([]diffRow, 0, max(0, end-start))
	for i := start; i < end; i++ {
		entry := plan.rows[i]
		row := diffRow{}
		switch entry.kind {
		case planMeta:
			row.unified = muted + p.lines[entry.left].text + reset
		case planContext:
			row = contextRow(p.lines[entry.left], split, horizontal)
		case planSingle:
			row.unified = p.lines[entry.left].formatted(false, horizontal)
		case planPair:
			if entry.left >= 0 {
				row.left = p.lines[entry.left].formatted(true, horizontal)
			}
			if entry.right >= 0 {
				row.right = p.lines[entry.right].formatted(true, horizontal)
			}
		case planFold:
			row.unified = muted + fmt.Sprintf("  ⋯ %d unchanged lines · e to expand", entry.omitted) + reset
			row.fold = true
		case planHunk:
			row.unified = cyan + p.lines[entry.left].text + reset
			row.hunk = true
			hunk := p.hunks[entry.hunk-1]
			row.gutter = hunk.gutter()
			row.compactGutter = hunk.compactGutter()
		case planDetails:
			row.hunkDetails = true
			hunk := p.hunks[entry.hunk-1]
			row.gutter = hunk.details(" ", "", diffGutterWidth)
			row.compactGutter = hunk.details(" ", "", compactDiffGutterWidth)
		}
		row.sourceRow = i
		row.hunkID = int(entry.hunk)
		row.split = split
		if entry.hunk > 0 {
			row.gutterBackground = p.hunks[entry.hunk-1].style().background
		}
		rows = append(rows, row)
	}
	sizeDiffGutters(rows)
	return rows
}
func contextRow(l codeLine, split bool, horizontal int) diffRow {
	if !split {
		return diffRow{unified: l.formatted(false, horizontal)}
	}
	r := l
	r.old = l.new
	return diffRow{left: l.formatted(true, horizontal), right: r.formatted(true, horizontal)}
}

// Conservative retained-size estimate; sharing can make actual use smaller.
func (p *preparedDiff) memoryBytes() int {
	size := 0
	for _, line := range p.lines {
		size += 160 + len(line.text) + len(line.color) + 48*len(line.tokens)
		for _, token := range line.tokens {
			size += len(token.Value)
		}
	}
	for _, plan := range p.plans {
		size += 24*len(plan.rows) + 8*len(plan.hunks)
	}
	return size
}
