package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type renderer struct {
	src   []byte
	color bool
	sb    *strings.Builder
	stack []string
	depth int // list nesting depth
	img   *imageConfig
	marks bool // prefix headings with headingMark for the reader's contents
}

// headingMark precedes the level digit that tags a heading's first line. NUL
// cannot occur in a file that Open accepts as text.
const headingMark = "\x00H"

func newMarkdown() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(
			extension.GFM, // tables, strikethrough, task lists, autolinks
			extension.Footnote,
			extension.DefinitionList,
			extension.Typographer,
		),
		goldmark.WithParserOptions(parser.WithAttribute()),
	)
}

// Render converts markdown source into styled terminal text.
func Render(src []byte, width int, color bool, img *imageConfig) string {
	return render(src, width, color, img, false)
}

func render(src []byte, width int, color bool, img *imageConfig, marks bool) string {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	var front []string
	src, front = splitFrontMatter(src)
	doc := newMarkdown().Parser().Parse(text.NewReader(src))
	r := &renderer{src: src, color: color, sb: &strings.Builder{}, img: img, marks: marks}
	var lines []string
	if len(front) > 0 {
		for _, l := range front {
			lines = append(lines, r.dim("┆ "+l))
		}
		lines = append(lines, "")
	}
	lines = append(lines, r.blocks(doc, width)...)
	if img != nil {
		for i, l := range lines {
			lines[i] = img.expand(l)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func splitFrontMatter(src []byte) ([]byte, []string) {
	if !bytes.HasPrefix(src, []byte("---\n")) {
		return src, nil
	}
	rest := src[4:]
	end := bytes.Index(rest, []byte("\n---\n"))
	if end < 0 {
		return src, nil
	}
	return rest[end+5:], strings.Split(string(rest[:end]), "\n")
}

// ---------- styling helpers ----------

func (r *renderer) sgr(codes string) string {
	if !r.color {
		return ""
	}
	return "\x1b[" + codes + "m"
}

func (r *renderer) paint(codes, s string) string {
	if !r.color || s == "" {
		return s
	}
	return r.sgr(codes) + s + "\x1b[0m"
}

func (r *renderer) dim(s string) string { return r.paint("2", s) }

// with emits `codes`, runs f, then closes and restores enclosing styles.
func (r *renderer) with(codes string, f func()) {
	if !r.color {
		f()
		return
	}
	r.sb.WriteString(r.sgr(codes))
	r.stack = append(r.stack, codes)
	f()
	r.stack = r.stack[:len(r.stack)-1]
	r.sb.WriteString("\x1b[0m")
	for _, c := range r.stack {
		r.sb.WriteString(r.sgr(c))
	}
}

// ---------- inline ----------

func (r *renderer) inlineChildren(n ast.Node) string {
	saved := r.sb
	r.sb = &strings.Builder{}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		r.inline(c)
		// A completed task: show the rest of the item's text struck out.
		if cb, ok := c.(*east.TaskCheckBox); ok && cb.IsChecked {
			rest := func() {
				for d := c.NextSibling(); d != nil; d = d.NextSibling() {
					r.inline(d)
				}
			}
			if r.color {
				r.with("9", rest)
			} else {
				r.sb.WriteString("~~")
				rest()
				r.sb.WriteString("~~")
			}
			break
		}
	}
	s := r.sb.String()
	r.sb = saved
	return s
}

// inlineStyled renders n's children with a base style applied throughout.
func (r *renderer) inlineStyled(n ast.Node, codes string) string {
	saved := r.stack
	r.stack = []string{codes}
	s := r.inlineChildren(n)
	r.stack = saved
	if !r.color {
		return s
	}
	return r.sgr(codes) + s + "\x1b[0m"
}

func (r *renderer) unescape(b []byte) string {
	return string(util.UnescapePunctuations(util.ResolveNumericReferences(util.ResolveEntityNames(b))))
}

func (r *renderer) plain(n ast.Node) string {
	var sb strings.Builder
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		switch t := n.(type) {
		case *ast.Text:
			sb.WriteString(r.unescape(t.Segment.Value(r.src)))
			if t.SoftLineBreak() || t.HardLineBreak() {
				sb.WriteByte(' ')
			}
		case *ast.String:
			sb.WriteString(string(util.ResolveEntityNames(t.Value)))
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}

func (r *renderer) osc8(url string) string {
	if !r.color {
		return ""
	}
	return "\x1b]8;;" + url + "\x1b\\"
}

func (r *renderer) inline(n ast.Node) {
	w := r.sb
	switch t := n.(type) {
	case *ast.Text:
		w.WriteString(r.unescape(t.Segment.Value(r.src)))
		if t.HardLineBreak() {
			w.WriteByte('\n')
		} else if t.SoftLineBreak() {
			w.WriteByte(' ')
		}
	case *ast.String:
		w.WriteString(string(util.ResolveEntityNames(t.Value)))
	case *ast.CodeSpan:
		var raw strings.Builder
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if tx, ok := c.(*ast.Text); ok {
				raw.Write(tx.Segment.Value(r.src))
			}
		}
		s := strings.ReplaceAll(raw.String(), "\n", " ")
		if r.color {
			r.with("38;5;216;48;5;236", func() { w.WriteString(" " + s + " ") })
		} else {
			w.WriteString("`" + s + "`")
		}
	case *ast.Emphasis:
		code := "3"
		if t.Level >= 2 {
			code = "1"
		}
		if !r.color {
			mark := "*"
			if t.Level >= 2 {
				mark = "**"
			}
			w.WriteString(mark)
			r.children(n)
			w.WriteString(mark)
		} else {
			r.with(code, func() { r.children(n) })
		}
	case *east.Strikethrough:
		if !r.color {
			w.WriteString("~~")
			r.children(n)
			w.WriteString("~~")
		} else {
			r.with("9", func() { r.children(n) })
		}
	case *ast.Link:
		url := string(t.Destination)
		label := r.plain(n)
		w.WriteString(r.osc8(url))
		r.with("4;38;5;75", func() { r.children(n) })
		w.WriteString(r.osc8(""))
		if url != "" && label != url && !strings.EqualFold("mailto:"+label, url) {
			w.WriteString(r.dim(" (" + url + ")"))
		}
	case *ast.AutoLink:
		url := string(t.URL(r.src))
		label := string(t.Label(r.src))
		w.WriteString(r.osc8(url))
		w.WriteString(r.paint("4;38;5;75", label))
		w.WriteString(r.osc8(""))
	case *ast.Image:
		alt := r.plain(n)
		if alt == "" {
			alt = "image"
		}
		w.WriteString(r.paint("35", "🖼  "+alt))
		w.WriteString(r.dim(" (" + string(t.Destination) + ")"))
	case *ast.RawHTML:
		var raw strings.Builder
		for i := 0; i < t.Segments.Len(); i++ {
			seg := t.Segments.At(i)
			raw.Write(seg.Value(r.src))
		}
		s := raw.String()
		if l := strings.ToLower(s); strings.HasPrefix(l, "<br") {
			w.WriteByte('\n')
		} else {
			w.WriteString(r.dim(s))
		}
	case *east.TaskCheckBox:
		if t.IsChecked {
			w.WriteString(r.paint("32", "☑ "))
		} else {
			w.WriteString(r.paint("2", "☐ "))
		}
	case *east.FootnoteLink:
		w.WriteString(r.paint("36", "["+strconv.Itoa(t.Index)+"]"))
	case *east.FootnoteBacklink:
		// omitted in the terminal
	default:
		r.children(n)
	}
}

func (r *renderer) children(n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		r.inline(c)
	}
}

// ---------- blocks ----------

func (r *renderer) blocks(parent ast.Node, width int) []string {
	tight := false
	if li, ok := parent.(*ast.ListItem); ok {
		if l, ok := li.Parent().(*ast.List); ok {
			tight = l.IsTight
		}
	}
	var out []string
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		ls := r.block(c, width)
		if len(ls) == 0 {
			continue
		}
		if len(out) > 0 && !tight {
			out = append(out, "")
		}
		out = append(out, ls...)
	}
	return out
}

func maxWidth(lines []string) int {
	m := 0
	for _, l := range lines {
		if w := visibleWidth(l); w > m {
			m = w
		}
	}
	return m
}

func prefixLines(lines []string, first, rest string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		p := rest
		if i == 0 {
			p = first
		}
		out[i] = p + l
	}
	return out
}

func (r *renderer) block(n ast.Node, width int) []string {
	if width < 4 {
		width = 4
	}
	switch t := n.(type) {
	case *ast.Heading:
		return r.heading(t, width)
	case *ast.Paragraph, *ast.TextBlock:
		if r.img != nil {
			return r.paragraphWithImages(n, width)
		}
		return wrap(r.inlineChildren(n), width, false)
	case *ast.Blockquote:
		inner := r.blocks(n, width-2)
		bar := r.paint("2;36", "│") + " "
		out := make([]string, len(inner))
		for i, l := range inner {
			out[i] = bar + l
		}
		return out
	case *ast.List:
		return r.list(t, width)
	case *ast.ThematicBreak:
		return []string{r.dim(strings.Repeat("─", width))}
	case *ast.FencedCodeBlock:
		return r.code(t, string(t.Language(r.src)), width)
	case *ast.CodeBlock:
		return r.code(t, "", width)
	case *ast.HTMLBlock:
		var raw strings.Builder
		for i := 0; i < t.Lines().Len(); i++ {
			seg := t.Lines().At(i)
			raw.Write(seg.Value(r.src))
		}
		if t.HasClosure() {
			raw.Write(t.ClosureLine.Value(r.src))
		}
		var out []string
		for _, l := range strings.Split(strings.TrimRight(raw.String(), "\n"), "\n") {
			for _, w := range wrap(l, width, true) {
				out = append(out, r.dim(w))
			}
		}
		return out
	case *east.Table:
		return r.table(t, width)
	case *east.DefinitionList:
		return r.definitionList(t, width)
	case *east.FootnoteList:
		out := []string{r.dim(strings.Repeat("─", min(width, 20)))}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			out = append(out, r.block(c, width)...)
		}
		return out
	case *east.Footnote:
		label := r.paint("36", "["+strconv.Itoa(t.Index)+"]") + " "
		lw := len(strconv.Itoa(t.Index)) + 3
		return prefixLines(r.blocks(n, width-lw), label, strings.Repeat(" ", lw))
	default:
		return r.blocks(n, width)
	}
}

func (r *renderer) heading(h *ast.Heading, width int) []string {
	var codes string
	switch h.Level {
	case 1:
		codes = "1;38;5;213"
	case 2:
		codes = "1;38;5;81"
	case 3:
		codes = "1;38;5;220"
	case 4:
		codes = "1;38;5;114"
	case 5:
		codes = "1;38;5;250"
	default:
		codes = "3;38;5;245"
	}
	s := r.inlineStyled(h, codes)
	if h.Level >= 3 {
		s = r.paint(codes, strings.Repeat("#", h.Level)+" ") + s
	}
	lines := wrap(s, width, false)
	switch h.Level {
	case 1:
		lines = append(lines, r.paint(codes, strings.Repeat("═", maxWidth(lines))))
	case 2:
		lines = append(lines, r.paint(codes, strings.Repeat("─", maxWidth(lines))))
	}
	if r.marks && len(lines) > 0 {
		lines[0] = headingMark + strconv.Itoa(h.Level) + lines[0]
	}
	return lines
}

func (r *renderer) list(l *ast.List, width int) []string {
	r.depth++
	defer func() { r.depth-- }()
	indent := ""
	if r.depth == 1 {
		indent = "  " // slight indent for top-level lists
		width -= len(indent)
	}
	bullets := []string{"•", "◦", "▪"}
	num := l.Start
	count := 0
	for c := l.FirstChild(); c != nil; c = c.NextSibling() {
		count++
	}
	lastNum := num + count - 1
	var out []string
	i := 0
	for c := l.FirstChild(); c != nil; c = c.NextSibling() {
		var marker string
		if l.IsOrdered() {
			marker = fmt.Sprintf("%*d%c ", len(strconv.Itoa(lastNum)), num+i, l.Marker)
		} else {
			marker = bullets[(r.depth-1)%len(bullets)] + " "
		}
		mw := visibleWidth(marker)
		inner := r.blocks(c, width-mw)
		styled := r.paint("36", marker)
		if len(inner) == 0 {
			inner = []string{""}
		}
		if i > 0 && !l.IsTight {
			out = append(out, "")
		}
		out = append(out, prefixLines(inner, indent+styled, indent+strings.Repeat(" ", mw))...)
		i++
	}
	return out
}

func (r *renderer) definitionList(d *east.DefinitionList, width int) []string {
	var out []string
	first := true
	for c := d.FirstChild(); c != nil; c = c.NextSibling() {
		switch c.(type) {
		case *east.DefinitionTerm:
			if !first {
				out = append(out, "")
			}
			out = append(out, wrap(r.inlineStyled(c, "1;38;5;220"), width, false)...)
		case *east.DefinitionDescription:
			inner := r.blocks(c, width-4)
			out = append(out, prefixLines(inner, r.paint("36", "  : "), "    ")...)
		}
		first = false
	}
	return out
}

const (
	codeBG = "\x1b[38;5;253;48;5;236m" // light text on dark gray
)

func (r *renderer) code(n ast.Node, lang string, width int) []string {
	const indent = "  " // matches top-level list indent
	width -= len(indent)
	var raw strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		raw.Write(seg.Value(r.src))
	}
	code := strings.ReplaceAll(strings.TrimRight(raw.String(), "\n"), "\t", "    ")
	if r.color {
		code = highlight(code, lang)
	}
	src := strings.Split(code, "\n")

	// Box is as wide as the content (within limits), never wider than width.
	inner := 20
	if lw := len(lang); lw > inner {
		inner = lw
	}
	for _, l := range src {
		if w := visibleWidth(l); w > inner {
			inner = w
		}
	}
	if inner > width-4 {
		inner = width - 4
	}
	if inner < 1 {
		inner = 1
	}

	// Background-only box: a padding row above and below, one column of
	// padding on each side. The language (if any) sits in the top row.
	shade := func(content string) string {
		cell := " " + pad(content, inner, alignLeft) + " "
		if r.color {
			cell = codeBG + strings.ReplaceAll(cell, "\x1b[0m", "\x1b[0m"+codeBG) + "\x1b[0m"
		}
		return cell
	}
	label := ""
	if lang != "" {
		label = r.paint("2;3", lang)
	}
	out := []string{shade(label)}
	for _, l := range src {
		pieces := wrap(l, inner, true)
		if len(pieces) == 0 {
			pieces = []string{""}
		}
		for _, p := range pieces {
			out = append(out, shade(p))
		}
	}
	out = append(out, shade(""))
	return prefixLines(out, indent, indent)
}

func highlight(code, lang string) string {
	var lexer chroma.Lexer
	if lang != "" {
		lexer = lexers.Get(lang)
	}
	if lexer == nil {
		return code
	}
	lexer = chroma.Coalesce(lexer)
	it, err := lexer.Tokenise(nil, code)
	if err != nil {
		return code
	}
	var buf bytes.Buffer
	if err := formatters.Get("terminal256").Format(&buf, styles.Get("monokai"), it); err != nil {
		return code
	}
	return strings.TrimRight(buf.String(), "\n")
}

// imageNode returns the image if n is an image, or a link wrapping only one.
func imageNode(n ast.Node) *ast.Image {
	switch t := n.(type) {
	case *ast.Image:
		return t
	case *ast.Link:
		if c := t.FirstChild(); c != nil && c.NextSibling() == nil {
			if im, ok := c.(*ast.Image); ok {
				return im
			}
		}
	}
	return nil
}

// paragraphWithImages renders text runs as wrapped paragraphs and images that
// can be loaded as sixel blocks between them.
func (r *renderer) paragraphWithImages(n ast.Node, width int) []string {
	var out []string
	var pending strings.Builder
	struck := false
	flush := func() {
		if s := strings.TrimSpace(pending.String()); s != "" {
			out = append(out, wrap(s, width, false)...)
		}
		pending.Reset()
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if im := imageNode(c); im != nil {
			if ri := r.img.render(string(im.Destination), width); ri.err == nil {
				flush()
				out = append(out, r.img.block(ri)...)
				continue
			} else if !ri.warned && !r.img.quiet {
				ri.warned = true
				fmt.Fprintf(os.Stderr, "mdterm: cannot show image %q: %v\n", im.Destination, ri.err)
			}
		}
		saved := r.sb
		r.sb = &pending
		if struck {
			r.with("9", func() { r.inline(c) })
		} else {
			r.inline(c)
		}
		if cb, ok := c.(*east.TaskCheckBox); ok && cb.IsChecked {
			struck = true // completed task: strike out the rest of the text
		}
		r.sb = saved
	}
	flush()
	return out
}
