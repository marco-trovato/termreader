package main

import (
	"bufio"
	"bytes"
	"cmp"
	"html"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

const (
	sgrBold   = "\x1b[1m"
	sgrItalic = "\x1b[3m"
	sgrReset  = "\x1b[0m"
)

// sgrLen returns the byte length of the SGR sequence or OSC 8 hyperlink
// sequence starting at i, or 0.
func sgrLen(s string, i int) int {
	if i+1 >= len(s) || s[i] != 0x1b {
		return 0
	}
	switch s[i+1] {
	case '[':
		for j := i + 2; j < len(s); j++ {
			if s[j] == 'm' {
				return j - i + 1
			}
			if s[j] < 0x20 || s[j] > 0x3f {
				return 0
			}
		}
	case ']':
		if !strings.HasPrefix(s[i:], "\x1b]8;") {
			return 0
		}
		for j := i + 4; j < len(s); j++ {
			if s[j] == '\a' {
				return j - i + 1
			}
			if s[j] == 0x1b {
				if j+1 < len(s) && s[j+1] == '\\' {
					return j - i + 2
				}
				return 0
			}
		}
	}
	return 0
}

// htmlLines turns an HTML/XHTML byte stream into text lines. It is a small
// state machine over a bufio.Reader: it never buffers more than one line and
// a few dozen bytes of tag/entity lookahead. Bold/italic are emitted as SGR
// sequences inside the text; width helpers below ignore them.
type htmlLines struct {
	r        *bufio.Reader
	line     []byte
	heading  int
	pending  bool // a whitespace run was seen
	pre      bool
	skip     string // "script" or "style" while inside such an element
	stack    []openElement
	sheet    styleSheet
	css      []byte    // text of the <style> element being read
	styles   styleBook // nil when the book has no stylesheets
	open     textStyle // attributes whose SGR codes are open in line
	queue    []Line
	push     []byte
	closed   io.Closer
	images   imageBook // nil when the book has no image support
	chapter  int
	imgCache map[string]*terminalImage
}

func newHTMLLines(r io.Reader, closer io.Closer) *htmlLines {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, 16*1024)
	}
	return &htmlLines{r: br, closed: closer, imgCache: make(map[string]*terminalImage), sheet: styleSheet{}}
}

func (h *htmlLines) readByte() (byte, error) {
	if len(h.push) > 0 {
		b := h.push[0]
		h.push = h.push[1:]
		return b, nil
	}
	return h.r.ReadByte()
}

// unread puts bytes back in front of whatever is still to be read.
func (h *htmlLines) unread(b []byte) {
	if len(b) > 0 {
		h.push = append(b, h.push...)
	}
}

func tagSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// parseTagAttrs reads the attribute part of a tag, preserving quoted values.
func parseTagAttrs(s string) map[string]string {
	out := make(map[string]string)
	for i := 0; i < len(s); {
		for i < len(s) && tagSpace(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}
		j := i
		for j < len(s) && s[j] != '=' && !tagSpace(s[j]) {
			j++
		}
		key := strings.ToLower(s[i:j])
		i = j
		for i < len(s) && tagSpace(s[i]) {
			i++
		}
		val := ""
		if i < len(s) && s[i] == '=' {
			i++
			for i < len(s) && tagSpace(s[i]) {
				i++
			}
			if i < len(s) && (s[i] == '\'' || s[i] == '"') {
				q := s[i]
				i++
				j = i
				for j < len(s) && s[j] != q {
					j++
				}
				val = s[i:j]
				if j < len(s) {
					i = j + 1
				}
			} else {
				j = i
				for j < len(s) && !tagSpace(s[j]) {
					j++
				}
				val = s[i:j]
				i = j
			}
		}
		if key != "" {
			out[key] = val
		}
	}
	return out
}

// readTag consumes "<...>" and returns the lower-cased element name, whether
// it is an end tag, whether it is self-closing, and its attributes.
func (h *htmlLines) readTag() (name string, end, self bool, attrs map[string]string, err error) {
	var b bytes.Buffer
	var quote byte
	for {
		c, e := h.readByte()
		if e != nil {
			return "", false, false, nil, e
		}
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == '>' {
			break
		}
		if b.Len() < 8192 {
			b.WriteByte(c)
		}
	}
	raw := strings.TrimSpace(b.String())
	end = strings.HasPrefix(raw, "/")
	s := strings.TrimPrefix(raw, "/")
	self = strings.HasSuffix(s, "/")
	if self {
		s = strings.TrimSpace(strings.TrimSuffix(s, "/"))
	}
	i := strings.IndexAny(s, " \t\r\n")
	if i < 0 {
		return strings.ToLower(s), end, self, nil, nil
	}
	return strings.ToLower(s[:i]), end, self, parseTagAttrs(s[i:]), nil
}

// flush emits the current line. blank adds an empty line afterwards to
// separate paragraphs; it is false for <br>/<hr> and at end of input.
// openElement is an element whose end tag has not been seen yet.
type openElement struct {
	name string
	decl styleDecl
}

const maxOpenElements = 256

func (h *htmlLines) style() (s textStyle) {
	for _, e := range h.stack {
		s = e.decl.apply(s)
	}
	return s
}

func (h *htmlLines) closeStyle() {
	if h.open != 0 {
		h.line = append(h.line, sgrReset...)
		h.open = 0
	}
}

func (h *htmlLines) ensureStyle() {
	s := h.style()
	if s == h.open {
		return
	}
	h.closeStyle()
	h.line = append(h.line, s.sgr()...)
	h.open = s
}

// remove drops the innermost open element with this name. Only that one is
// dropped, so that misnested markup (<b><i></b></i>) still works out.
func (h *htmlLines) remove(name string) {
	for i := len(h.stack) - 1; i >= 0; i-- {
		if h.stack[i].name == name {
			h.stack = append(h.stack[:i], h.stack[i+1:]...)
			return
		}
	}
}

func isVoidElement(name string) bool {
	switch name {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link",
		"meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}

// closeBlock drops the innermost open block with this name and everything still
// open inside it: broken books leave <b> or <i> unclosed, and that must not
// spread to the rest of the text.
func (h *htmlLines) closeBlock(name string) {
	for i := len(h.stack) - 1; i >= 0; i-- {
		if h.stack[i].name == name {
			h.stack = h.stack[:i]
			return
		}
	}
}

// newPage forgets all open formatting; only what styles the whole document
// survives.
func (h *htmlLines) newPage() {
	kept := h.stack[:0]
	for _, e := range h.stack {
		if e.name == "html" || e.name == "body" {
			kept = append(kept, e)
		}
	}
	h.stack = kept
}

// track follows element nesting to know which styles apply to the text.
func (h *htmlLines) track(name string, end, self bool, attrs map[string]string) {
	switch {
	case name == "mbp:pagebreak":
		h.newPage()
	case end && h.isBlock(name, true):
		h.closeBlock(name)
	case end:
		h.remove(name)
	case self || isVoidElement(name) || name == "" || name[0] == '!' || name[0] == '?':
		return
	default:
		if h.isBlock(name, false) {
			h.remove("p") // paragraphs are often left unclosed
		}
		if len(h.stack) >= maxOpenElements {
			// Forget an element that styles nothing, else the oldest.
			drop := 0
			for i, e := range h.stack {
				if e.decl == (styleDecl{}) {
					drop = i
					break
				}
			}
			h.stack = append(h.stack[:drop], h.stack[drop+1:]...)
		}
		h.stack = append(h.stack, openElement{name, h.sheet.elementStyle(name, attrs)})
	}
	// Close now, so that a following space is not underlined or struck.
	if h.style() != h.open {
		h.closeStyle()
	}
}

func (h *htmlLines) linkStylesheet(attrs map[string]string) {
	if h.styles == nil || !strings.Contains(strings.ToLower(attrs["rel"]), "stylesheet") {
		return
	}
	if css, err := h.styles.Stylesheet(h.chapter, attrs["href"]); err == nil {
		h.sheet.parse(string(css))
	}
}

func (h *htmlLines) flush(blank bool) {
	h.closeStyle()
	// Normalize NBSP and other Unicode spaces to ordinary spaces.
	line := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, string(h.line)))
	line = strings.Join(strings.Fields(line), " ")
	if stripANSI(line) != "" {
		h.queue = append(h.queue, Line{Text: line, Heading: h.heading})
		if blank {
			h.queue = append(h.queue, Line{})
		}
	}
	h.line = h.line[:0]
	h.heading = 0
	h.pending = false
}

func isHeading(name string) bool {
	return len(name) == 2 && name[0] == 'h' && name[1] >= '1' && name[1] <= '6'
}

func (h *htmlLines) isBlock(name string, end bool) bool {
	switch name {
	case "p", "div", "section", "article", "header", "footer", "nav",
		"ul", "ol", "li", "dl", "dt", "dd", "blockquote", "table",
		"tr", "td", "th", "caption", "figure", "figcaption", "hr",
		"br", "pre", "address", "aside", "details", "summary", "form",
		"body", "html", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	}
	if end && name == "pre" {
		return true
	}
	return false
}

func (h *htmlLines) Next() (Line, error) {
	for len(h.queue) == 0 {
		c, err := h.readByte()
		if err != nil {
			if err == io.EOF {
				if len(h.line) > 0 {
					h.flush(false)
				}
				// A trailing paragraph separator has no following text.
				for len(h.queue) > 0 && h.queue[len(h.queue)-1].Text == "" {
					h.queue = h.queue[:len(h.queue)-1]
				}
				if len(h.queue) > 0 {
					break
				}
				return Line{}, io.EOF
			}
			return Line{}, err
		}

		if h.skip != "" {
			if c == '<' {
				name, end, _, _, e := h.readTag()
				if e != nil {
					return Line{}, e
				}
				if end && name == h.skip {
					h.skip = ""
					h.sheet.parse(string(h.css))
					h.css = h.css[:0]
				}
			} else if h.skip == "style" && len(h.css) < maxCSSBytes {
				h.css = append(h.css, c)
			}
			continue
		}

		if c == '<' {
			name, end, self, attrs, e := h.readTag()
			if e != nil {
				return Line{}, e
			}
			if name == "script" || name == "style" {
				if !end && !self {
					h.skip = name
				}
				continue
			}
			if name == "link" {
				h.linkStylesheet(attrs)
				continue
			}
			// A block's own style starts after the previous line is flushed.
			if isHeading(name) || h.isBlock(name, end) {
				h.flush(name != "br" && name != "hr")
			}
			h.track(name, end, self, attrs)
			if name == "image" && !end && attrs["src"] == "" {
				if ref := cmp.Or(attrs["xlink:href"], attrs["href"]); ref != "" {
					name, attrs = "img", map[string]string{"src": ref}
				}
			}
			if name == "img" && !end {
				l := loadImageLine(h.images, h.chapter, attrs, h.imgCache)
				if l != nil {
					h.flush(true)
					h.queue = append(h.queue, *l, Line{})
				}
				continue
			}
			if name == "pre" {
				h.pre = !end
			}
			if isHeading(name) && !end {
				h.heading = int(name[1] - '0')
			}
			continue
		}

		if c == '&' {
			var ent []byte
			found := false
			for len(ent) < 32 {
				e, err := h.readByte()
				if err != nil {
					if err != io.EOF {
						return Line{}, err
					}
					break
				}
				if e == ';' {
					found = true
					break
				}
				if e == '<' || e == '&' || e == ' ' || e == '\n' {
					h.unread(append(ent, e))
					ent = nil
					break
				}
				ent = append(ent, e)
			}
			if found {
				raw := "&" + string(ent) + ";"
				if dec := html.UnescapeString(raw); dec != raw {
					h.appendText([]byte(dec))
					continue
				}
				ent = append(ent, ';')
			}
			// Not an entity: keep the "&" and read the rest as ordinary text.
			h.unread(ent)
			h.appendText([]byte{'&'})
			continue
		}

		h.appendText([]byte{c})
	}

	out := h.queue[0]
	h.queue = h.queue[1:]
	return out, nil
}

func (h *htmlLines) appendText(b []byte) {
	if h.pre {
		h.ensureStyle()
		h.line = append(h.line, b...)
		return
	}
	for _, c := range b {
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			if len(h.line) > 0 {
				h.pending = true
			}
			continue
		}
		if h.pending {
			h.line = append(h.line, ' ')
			h.pending = false
		}
		h.ensureStyle()
		if len(h.line) < 1<<20 { // protect against a single pathological line
			h.line = append(h.line, c)
		}
	}
}

func (h *htmlLines) Close() error {
	if h.closed != nil {
		return h.closed.Close()
	}
	return nil
}

// applySGR updates the style state from an SGR sequence.
func applySGR(seq string, st *textStyle) {
	if len(seq) < 3 || seq[1] != '[' {
		return
	}
	for _, p := range strings.Split(seq[2:len(seq)-1], ";") {
		if p == "0" {
			*st = 0
		}
		for _, c := range styleCodes {
			switch p {
			case c.on:
				*st |= c.style
			case c.off:
				*st &^= c.style
			}
		}
	}
}

func scanSGR(s string, st *textStyle) {
	for i := 0; i < len(s); {
		if n := sgrLen(s, i); n > 0 {
			applySGR(s[i:i+n], st)
			i += n
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
}

// hardBreakANSI splits an overlong token, reopening style at each new line.
func hardBreakANSI(s string, width int) []string {
	var out []string
	var cur strings.Builder
	cw := 0
	var st textStyle
	for i := 0; i < len(s); {
		if n := sgrLen(s, i); n > 0 {
			cur.WriteString(s[i : i+n])
			applySGR(s[i:i+n], &st)
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := runeWidth(r)
		if cw+rw > width && cw > 0 {
			cur.WriteString(sgrReset)
			out = append(out, cur.String())
			cur.Reset()
			cw = 0
			cur.WriteString(st.sgr())
		}
		cur.WriteString(s[i : i+size])
		cw += rw
		i += size
	}
	cur.WriteString(sgrReset)
	return append(out, cur.String())
}

// wrapLine breaks a line at display width. SGR sequences have zero width and
// are reopened on continuation lines; wide (CJK) runes count as two cells.
func wrapLine(s string, width int) []string {
	if width < 10 {
		width = 10
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	cw := 0
	var st textStyle
	flush := func() {
		cur.WriteString(sgrReset)
		out = append(out, cur.String())
		cur.Reset()
		cw = 0
	}
	for _, w := range words {
		ww := visibleWidth(w)
		if ww > width {
			for _, chunk := range hardBreakANSI(w, width) {
				if cw > 0 {
					flush()
				}
				cur.WriteString(chunk)
				cw = visibleWidth(chunk)
				st = 0
				scanSGR(chunk, &st)
			}
			continue
		}
		if cw > 0 && cw+1+ww > width {
			flush()
		}
		if cw > 0 {
			cur.WriteByte(' ')
			cw++
		} else {
			cur.WriteString(st.sgr())
		}
		cur.WriteString(w)
		scanSGR(w, &st)
		cw += ww
	}
	if cw > 0 {
		flush()
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

func runeWidth(r rune) int {
	if r < 32 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	return runewidth.RuneWidth(r)
}
