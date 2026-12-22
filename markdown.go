package main

import (
	"fmt"
	"io"
	"strings"
)

// markdownOptions is set once in main from the command line and terminal.
type markdownOptions struct {
	color  bool
	images bool
	remote bool
}

var mdOptions = markdownOptions{color: true, images: true}

// markdownBook shows a Markdown or plain-text document in the reader. The
// document is laid out for the current screen size and kept until it changes.
type markdownBook struct {
	name   string
	dir    string // relative image paths resolve against this
	src    []byte
	width  int
	height int
	lines  []Line // nil until laid out
}

func newMarkdownBook(name, dir string, src []byte) *markdownBook {
	return &markdownBook{name: name, dir: dir, src: src, width: 80, height: 21}
}

func (m *markdownBook) Title() string           { return m.name }
func (m *markdownBook) Author() string          { return "" }
func (m *markdownBook) Format() string          { return "Markdown" }
func (m *markdownBook) ChapterCount() int       { return 1 }
func (m *markdownBook) ChapterTitle(int) string { return m.name }
func (m *markdownBook) Close() error            { return nil }

func (m *markdownBook) SetSize(width, height int) {
	if width != m.width || height != m.height {
		m.width, m.height, m.lines = width, height, nil
	}
}

func (m *markdownBook) layout() []Line {
	if m.lines != nil {
		return m.lines
	}
	// Without sixel support, images are drawn with half-blocks.
	var img *imageConfig
	if mdOptions.images && mdOptions.color {
		img = &imageConfig{
			baseDir: m.dir, blocks: true, quiet: true, remote: mdOptions.remote,
			truecolor: truecolorSupported(), maxRows: max(1, m.height),
			cache: map[string]*renderedImage{},
		}
		if readerSixel {
			img.blocks, img.inline = false, true
			img.cellW, img.cellH, _ = termMetrics()
		}
	}
	out := render(m.src, m.width, mdOptions.color, img, true)
	m.lines = []Line{}
	for _, s := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		ln := Line{Text: s, Pre: true}
		if i := strings.Index(s, headingMark); i >= 0 && i+len(headingMark) < len(s) {
			j := i + len(headingMark)
			ln.Heading = int(s[j] - '0')
			ln.Text = s[:i] + s[j+1:]
		}
		if i := strings.Index(ln.Text, graphicMark); i >= 0 {
			var n, row int
			tag, blocks, _ := strings.Cut(ln.Text[i+len(graphicMark):], "\x00")
			if _, err := fmt.Sscanf(tag, "%d.%d", &n, &row); err == nil {
				ln.Gfx, ln.GfxRow = img.graphics[n], row
				ln.GfxCol = visibleWidth(ln.Text[:i]) // after quote bars and indents
				ln.Text = ln.Text[:i] + blocks
			}
		}
		m.lines = append(m.lines, ln)
	}
	return m.lines
}

func (m *markdownBook) Outline(int) []Line { return m.layout() }

func (m *markdownBook) OpenChapter(i int) (LineReader, error) {
	if i != 0 {
		return newErrorLines("chapter out of range"), nil
	}
	return &sliceLines{lines: m.layout()}, nil
}

type sliceLines struct{ lines []Line }

func (s *sliceLines) Next() (Line, error) {
	if len(s.lines) == 0 {
		return Line{}, io.EOF
	}
	l := s.lines[0]
	s.lines = s.lines[1:]
	return l, nil
}

func (s *sliceLines) Close() error { return nil }
