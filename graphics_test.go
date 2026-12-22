package main

import (
	"strings"
	"testing"
)

func TestSixelInPager(t *testing.T) {
	readerSixel, keepOriginals = true, true
	defer func() { readerSixel, keepOriginals = false, false }()

	b := newMarkdownBook("z.md", "testdata", []byte("intro\n\n> ![z](zerg-debian.jpg)\n\nend\n"))
	p := newPager(b, 40, 13)
	p.fillTo(1 << 20)
	var first *graphic
	rows := 0
	for i := range p.lines {
		r, ok := p.gfx[i]
		if !ok {
			continue
		}
		if first == nil {
			first = r.g
		}
		if r.g != first || r.row != rows || r.col != 2 ||
			!strings.HasPrefix(stripANSI(p.lines[i]), "│ ") || visibleWidth(p.lines[i]) != 2+r.g.cols {
			t.Fatalf("line %d: row %d text %q", i, r.row, p.lines[i])
		}
		rows++
	}
	if first == nil || rows != first.rows || rows > p.bodyHeight() || first.cols > 38 {
		t.Fatalf("rows = %d, graphic = %+v", rows, first)
	}
	// Both the whole image and a cropped part are sixel data.
	for _, s := range []string{first.sixel(0, rows), first.sixel(2, 3)} {
		if !strings.HasPrefix(s, "\x1bP") {
			t.Fatalf("not sixel: %.20q", s)
		}
	}
}
