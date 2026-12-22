package main

import (
	"strings"

	"github.com/mattn/go-runewidth"
)

// wstate tracks the active SGR styles and OSC-8 hyperlink so they can be
// closed at the end of a line and re-opened at the start of the next.
type wstate struct {
	sgr  []string
	link string
}

func (s *wstate) apply(esc string) {
	switch {
	case strings.HasPrefix(esc, "\x1b]8;"):
		body := strings.TrimSuffix(strings.TrimSuffix(esc[4:], "\x1b\\"), "\a")
		if i := strings.IndexByte(body, ';'); i >= 0 && body[i+1:] != "" {
			s.link = esc
		} else {
			s.link = ""
		}
	case esc == "\x1b[0m" || esc == "\x1b[m":
		s.sgr = nil
	case strings.HasSuffix(esc, "m"):
		s.sgr = append(s.sgr, esc)
	}
}

func (s *wstate) open() string { return strings.Join(s.sgr, "") + s.link }
func (s *wstate) close() string {
	out := ""
	if s.link != "" {
		out += "\x1b]8;;\x1b\\"
	}
	if len(s.sgr) > 0 {
		out += "\x1b[0m"
	}
	return out
}

type tok struct {
	text string
	w    int
	kind byte // 'e' escape, 'r' rune, 's' space, 'n' newline
}

func tokenize(s string) []tok {
	var out []tok
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b && i+1 < len(s) {
			j := i + 2
			switch s[i+1] {
			case '[':
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				j++
			case ']':
				for j < len(s) && s[j] != '\a' && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
					j++
				}
				if j < len(s) && s[j] == '\a' {
					j++
				} else {
					j += 2
				}
			}
			if j > len(s) {
				j = len(s)
			}
			out = append(out, tok{text: s[i:j], kind: 'e'})
			i = j
			continue
		}
		r, size := rune(0), 0
		for _, rr := range s[i:] {
			r = rr
			break
		}
		size = len(string(r))
		if r == 0xFFFD && s[i] != 0xEF { // invalid byte
			size = 1
		}
		switch r {
		case '\n':
			out = append(out, tok{text: "\n", kind: 'n'})
		case ' ', '\t':
			out = append(out, tok{text: " ", kind: 's'})
		default:
			out = append(out, tok{text: s[i : i+size], w: runewidth.RuneWidth(r), kind: 'r'})
		}
		i += size
	}
	return out
}

// wrap word-wraps an ANSI-styled string to width columns. A "\n" forces a
// line break. When preserve is true, whitespace is kept verbatim and lines
// are broken at exactly width columns (used for code).
func wrap(s string, width int, preserve bool) []string {
	if width < 1 {
		width = 1
	}
	var (
		lines []string
		line  strings.Builder
		lineW int
		st    wstate
		word  []tok
		wordW int
		pend  bool
	)
	newline := func() {
		line.WriteString(st.close())
		lines = append(lines, line.String())
		line.Reset()
		line.WriteString(st.open())
		lineW = 0
		pend = false
	}
	put := func(t tok) {
		if t.kind == 'e' {
			st.apply(t.text)
			line.WriteString(t.text)
			return
		}
		if lineW+t.w > width && lineW > 0 {
			newline()
		}
		line.WriteString(t.text)
		lineW += t.w
	}
	flush := func() {
		if len(word) == 0 {
			return
		}
		if wordW == 0 {
			for _, t := range word {
				put(t)
			}
		} else {
			if pend && lineW > 0 {
				if lineW+1+wordW > width {
					newline()
				} else {
					line.WriteByte(' ')
					lineW++
				}
			}
			pend = false
			for _, t := range word {
				put(t)
			}
		}
		word, wordW = nil, 0
	}

	for _, t := range tokenize(s) {
		if preserve {
			if t.kind == 's' {
				t.w = 1
				t.kind = 'r'
			}
			if t.kind == 'n' {
				newline()
				continue
			}
			put(t)
			continue
		}
		switch t.kind {
		case 's':
			flush()
			if lineW > 0 {
				pend = true
			}
		case 'n':
			flush()
			newline()
		default:
			word = append(word, t)
			wordW += t.w
		}
	}
	if !preserve {
		flush()
	}
	if lineW > 0 || len(lines) == 0 && line.Len() > 0 {
		line.WriteString(st.close())
		lines = append(lines, line.String())
	}
	return lines
}

func pad(s string, w int, align int) string {
	gap := w - visibleWidth(s)
	if gap <= 0 {
		return s
	}
	switch align {
	case 2: // right
		return strings.Repeat(" ", gap) + s
	case 3: // center
		l := gap / 2
		return strings.Repeat(" ", l) + s + strings.Repeat(" ", gap-l)
	}
	return s + strings.Repeat(" ", gap)
}
