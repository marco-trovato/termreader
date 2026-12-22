package main

import (
	"io"
	"strings"
)

const cacheLimit = 6000 // wrapped lines kept in memory (~1 MB)

type mark struct {
	line    int
	title   string
	chapter int
}

// Pager caches a bounded window of wrapped lines. Anything outside the
// window is re-read from the book (which is itself lazy), so memory use does
// not grow with file size or with how far the user has read.
type Pager struct {
	book    Book
	chapter int
	reader  LineReader
	width   int
	height  int
	lines   []string
	gfx     map[int]gfxRow // sixel rows, by absolute line number
	starts  int
	cursor  int
	eof     bool
	marks   []mark
}

func newPager(b Book, width, height int) *Pager {
	p := &Pager{book: b, width: width, height: height}
	p.open(0)
	return p
}

func (p *Pager) bodyHeight() int {
	h := p.height - 3
	if h < 1 {
		h = 1
	}
	return h
}

func (p *Pager) open(ch int) {
	if p.reader != nil {
		p.reader.Close()
		p.reader = nil
	}
	p.chapter = ch
	p.lines = nil
	p.gfx = map[int]gfxRow{}
	p.starts = 0
	p.eof = false
	if s, ok := p.book.(sizedBook); ok {
		s.SetSize(p.width, p.bodyHeight())
	}
	if o, ok := p.book.(outlineBook); ok {
		for i, ln := range o.Outline(ch) {
			p.addMark(i, ln)
		}
	}
	r, err := p.book.OpenChapter(ch)
	if err != nil {
		r = newErrorLines(err.Error())
	}
	p.reader = r
}

func (p *Pager) SetChapter(ch int) {
	if ch < 0 || ch >= p.book.ChapterCount() {
		return
	}
	p.open(ch)
	p.cursor = 0
}

func (p *Pager) SetSize(w, h int) {
	if w == p.width && h == p.height {
		return
	}
	p.width, p.height = w, h
	target := p.cursor
	p.marks = nil // line numbers change with the layout
	p.open(p.chapter)
	p.fillTo(target)
	p.cursor = target
	if p.cursor > p.lastLine()-p.bodyHeight()+1 && p.eof {
		p.cursor = p.lastLine() - p.bodyHeight() + 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
}

func (p *Pager) addMark(abs int, ln Line) {
	if ln.Heading == 0 {
		return
	}
	t := strings.TrimSpace(stripANSI(ln.Text))
	if r := []rune(t); len(r) > 80 {
		t = string(r[:80]) + "…"
	}
	for _, m := range p.marks {
		if m.line == abs && m.chapter == p.chapter {
			return
		}
	}
	p.marks = append(p.marks, mark{line: abs, title: t, chapter: p.chapter})
}

func (p *Pager) fillTo(target int) {
	for target >= p.starts+len(p.lines) && !p.eof {
		ln, err := p.reader.Next()
		if err != nil {
			p.eof = true
			break
		}
		abs := p.starts + len(p.lines)
		p.addMark(abs, ln)
		var g *graphic
		if ln.Image != nil && readerSixel {
			cellW, cellH, _ := termMetrics()
			g = ln.Image.graphic(p.width, p.bodyHeight(), cellW, cellH)
		}
		if g != nil {
			for row, blocks := range ln.Image.cells(g.cols, g.rows, imageColorMode) {
				p.gfx[p.starts+len(p.lines)] = gfxRow{g: g, row: row}
				p.lines = append(p.lines, blocks)
			}
		} else if ln.Image != nil {
			p.lines = append(p.lines, ln.Image.lines(p.width, p.bodyHeight(), imageColorMode)...)
		} else if ln.Pre {
			if ln.Gfx != nil {
				p.gfx[abs] = gfxRow{ln.Gfx, ln.GfxRow, ln.GfxCol}
			}
			p.lines = append(p.lines, ln.Text)
		} else {
			p.lines = append(p.lines, wrapLine(ln.Text, p.width)...)
		}
		if len(p.lines) > cacheLimit {
			drop := cacheLimit / 2
			p.lines = p.lines[drop:]
			for i := p.starts; i < p.starts+drop; i++ {
				delete(p.gfx, i)
			}
			p.starts += drop
		}
	}
}

// gfxRow says that a line shows one row of an image that sixel can redraw.
type gfxRow struct {
	g   *graphic
	row int
	col int
}

func (p *Pager) lineAt(abs int) (string, error) {
	if abs < 0 {
		return "", io.EOF
	}
	if abs < p.starts {
		target := abs
		p.open(p.chapter)
		p.fillTo(target)
	}
	p.fillTo(abs)
	if abs >= p.starts && abs < p.starts+len(p.lines) {
		return p.lines[abs-p.starts], nil
	}
	return "", io.EOF
}

func (p *Pager) lastLine() int { return p.starts + len(p.lines) - 1 }

// AtStart reports that there is no more text before the cursor in this chapter.
func (p *Pager) AtStart() bool { return p.cursor <= 0 }

// GotoEnd positions the cursor at the last screenful of the chapter.
func (p *Pager) GotoEnd() {
	p.fillTo(1 << 30)
	top := p.lastLine() - p.bodyHeight() + 1
	if top < 0 {
		top = 0
	}
	p.cursor = top
}

// AtEnd reports that the reader has reached the end of the current chapter
// and forward keys can no longer reveal more text.
func (p *Pager) AtEnd() bool {
	if !p.eof || p.lastLine() < 0 {
		return false
	}
	top := p.lastLine() - p.bodyHeight() + 1
	if top < 0 {
		top = 0
	}
	return p.cursor >= top
}

func (p *Pager) pageStep() int {
	s := p.bodyHeight() - 1
	if s < 1 {
		s = 1
	}
	return s
}

func (p *Pager) NextPage() {
	target := p.cursor + p.pageStep()
	p.fillTo(target)
	if p.eof {
		maxTop := p.lastLine() - p.bodyHeight() + 1
		if maxTop < 0 {
			maxTop = 0
		}
		if target > maxTop {
			target = maxTop
		}
	}
	if target < p.cursor {
		target = p.cursor
	}
	p.cursor = target
}

func (p *Pager) PrevPage() {
	p.cursor -= p.pageStep()
	if p.cursor < 0 {
		p.cursor = 0
	}
}

func (p *Pager) Scroll(n int) {
	p.cursor += n
	if p.cursor < 0 {
		p.cursor = 0
	}
	p.fillTo(p.cursor)
	if p.eof && p.cursor > p.lastLine()-p.bodyHeight()+1 {
		p.cursor = p.lastLine() - p.bodyHeight() + 1
		if p.cursor < 0 {
			p.cursor = 0
		}
	}
}

func (p *Pager) Goto(abs int) {
	if abs < 0 {
		abs = 0
	}
	p.cursor = abs
	p.fillTo(abs)
}

// Find searches forward from abs, crossing chapter boundaries when the
// book has more than one. It streams through the text and keeps nothing.
func (p *Pager) Find(needle string, from int) (ch, line int, ok bool) {
	if needle == "" {
		return p.chapter, p.cursor, false
	}
	low := strings.ToLower(needle)
	ch = p.chapter
	line = from
	for guards := 0; guards < 1<<24; guards++ {
		s, err := p.lineAt(line)
		if err == nil && strings.Contains(strings.ToLower(stripANSI(s)), low) {
			return ch, line, true
		}
		line++
		if err == io.EOF {
			if ch+1 >= p.book.ChapterCount() {
				return 0, 0, false
			}
			ch++
			p.SetChapter(ch)
			line = 0
		}
	}
	return 0, 0, false
}

func (p *Pager) Chapter() int  { return p.chapter }
func (p *Pager) Cursor() int   { return p.cursor }
func (p *Pager) EOF() bool     { return p.eof }
func (p *Pager) Marks() []mark { return p.marks }
