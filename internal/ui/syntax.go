package ui

import (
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
	}()
	inside := false
	old, new := 0, 0
	hash := sha256.New()
	finishHunk := func() {
		if inside {
			copy(p.hunks[len(p.hunks)-1].fingerprint[:], hash.Sum(nil))
		}
		hash.Reset()
	}
	for _, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		l := codeLine{text: safe(raw), start: -1, end: -1}
		if strings.HasPrefix(raw, "diff --git ") {
			finishHunk()
			inside = false
		}
		if strings.HasPrefix(raw, "@@ ") {
			finishHunk()
			p.hunks = append(p.hunks, diffHunk{})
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
		if inside && (l.sign == '+' || l.sign == '-' || strings.HasPrefix(raw, "\\ No newline")) {
			// Ignore ranges and context: line shifts alone do not mean a hunk
			// changed. Hash raw patch text before terminal escaping or lexing.
			hash.Write([]byte(raw))
			hash.Write([]byte{'\n'})
			hunk := &p.hunks[len(p.hunks)-1]
			if l.sign == '+' {
				hunk.added++
			} else if l.sign == '-' {
				hunk.deleted++
			}
		}
		p.lines = append(p.lines, l)
	}
	finishHunk()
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
func (p *preparedDiff) rows(split bool, horizontal int, fold bool) []diffRow {
	var rows []diffRow
	for i := 0; i < len(p.lines); i++ {
		l := p.lines[i]
		if l.sign == 0 {
			if strings.HasPrefix(l.text, "diff --git ") || strings.HasPrefix(l.text, "index ") || strings.HasPrefix(l.text, "--- ") || strings.HasPrefix(l.text, "+++ ") {
				continue
			}
			color := muted
			if l.hunk {
				color = cyan
			}
			rows = append(rows, diffRow{unified: color + l.text + reset, hunk: l.hunk})
			continue
		}
		if l.sign == ' ' && fold {
			end := i
			for end < len(p.lines) && p.lines[end].sign == ' ' {
				end++
			}
			if end-i > 5 {
				for _, index := range []int{i, i + 1} {
					rows = append(rows, contextRow(p.lines[index], split, horizontal))
				}
				rows = append(rows, diffRow{unified: muted + fmt.Sprintf("  ⋯ %d unchanged lines · e to expand", end-i-4) + reset, fold: true})
				for _, index := range []int{end - 2, end - 1} {
					rows = append(rows, contextRow(p.lines[index], split, horizontal))
				}
				i = end - 1
				continue
			}
		}
		if split && (l.sign == '-' || l.sign == '+') {
			var deleted, added []codeLine
			for i < len(p.lines) && (p.lines[i].sign == '-' || p.lines[i].sign == '+') {
				if p.lines[i].sign == '-' {
					deleted = append(deleted, p.lines[i])
				} else {
					added = append(added, p.lines[i])
				}
				i++
			}
			i--
			for j := 0; j < max(len(deleted), len(added)); j++ {
				row := diffRow{}
				if j < len(deleted) {
					row.left = deleted[j].formatted(true, horizontal)
				}
				if j < len(added) {
					row.right = added[j].formatted(true, horizontal)
				}
				rows = append(rows, row)
			}
			continue
		}
		if l.sign == ' ' {
			rows = append(rows, contextRow(l, split, horizontal))
		} else {
			rows = append(rows, diffRow{unified: l.formatted(false, horizontal)})
		}
	}
	hunkID := 0
	background := ""
	stacked := make([]diffRow, 0, len(rows)+len(p.hunks))
	for _, row := range rows {
		row.split = split
		if row.hunk {
			hunkID++
			hunk := p.hunks[hunkID-1]
			background = hunk.style().background
			row.gutter = hunk.gutter()
			row.compactGutter = hunk.compactGutter()
		}
		row.hunkID = hunkID
		row.gutterBackground = background
		stacked = append(stacked, row)
		if row.hunk {
			hunk := p.hunks[hunkID-1]
			stacked = append(stacked, diffRow{
				hunkDetails: true, hunkID: hunkID, split: split, gutterBackground: background,
				gutter: hunk.details(" ", "", diffGutterWidth), compactGutter: hunk.details(" ", "", compactDiffGutterWidth),
			})
		}
	}
	sizeDiffGutters(stacked)
	return stacked
}
func contextRow(l codeLine, split bool, horizontal int) diffRow {
	if !split {
		return diffRow{unified: l.formatted(false, horizontal)}
	}
	r := l
	r.old = l.new
	return diffRow{left: l.formatted(true, horizontal), right: r.formatted(true, horizontal)}
}
