package main

import (
	"regexp"
	"strconv"
	"strings"
)

// textStyle is the set of text attributes a book can ask for.
type textStyle uint8

const (
	styleBold textStyle = 1 << iota
	styleItalic
	styleUnderline
	styleStrike
)

var styleCodes = []struct {
	style   textStyle
	on, off string
}{
	{styleBold, "1", "22"},
	{styleItalic, "3", "23"},
	{styleUnderline, "4", "24"},
	{styleStrike, "9", "29"},
}

func (s textStyle) sgr() string {
	out := ""
	for _, c := range styleCodes {
		if s&c.style != 0 {
			out += "\x1b[" + c.on + "m"
		}
	}
	return out
}

// styleDecl is what one element or CSS rule changes: attributes it turns on
// and attributes it explicitly turns off.
type styleDecl struct{ set, clear textStyle }

// then returns d overridden by the later declaration o.
func (d styleDecl) then(o styleDecl) styleDecl {
	return styleDecl{d.set&^o.clear | o.set, d.clear&^o.set | o.clear}
}

func (d styleDecl) apply(s textStyle) textStyle { return s&^d.clear | d.set }

// tagStyle is the built-in meaning of an HTML element.
func tagStyle(name string) styleDecl {
	switch name {
	case "b", "strong", "h1", "h2", "h3", "h4", "h5", "h6":
		return styleDecl{set: styleBold}
	case "i", "em", "cite", "dfn", "var":
		return styleDecl{set: styleItalic}
	case "u", "ins":
		return styleDecl{set: styleUnderline}
	case "s", "strike", "del":
		return styleDecl{set: styleStrike}
	}
	return styleDecl{}
}

// parseDecls reads the body of a CSS rule or a style="..." attribute.
func parseDecls(body string) styleDecl {
	var d styleDecl
	for _, part := range strings.Split(body, ";") {
		prop, val, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		val = strings.ToLower(strings.TrimSpace(strings.Split(val, "!")[0]))
		var o styleDecl
		switch strings.ToLower(strings.TrimSpace(prop)) {
		case "font-weight":
			n, _ := strconv.Atoi(val)
			switch {
			case val == "bold" || val == "bolder" || n >= 600:
				o.set = styleBold
			case val == "normal" || val == "lighter" || n > 0:
				o.clear = styleBold
			}
		case "font-style":
			switch {
			case val == "italic" || strings.HasPrefix(val, "oblique"):
				o.set = styleItalic
			case val == "normal":
				o.clear = styleItalic
			}
		case "text-decoration", "text-decoration-line":
			if strings.Contains(val, "underline") {
				o.set |= styleUnderline
			}
			if strings.Contains(val, "line-through") {
				o.set |= styleStrike
			}
			if val == "none" {
				o.clear = styleUnderline | styleStrike
			}
		}
		d = d.then(o)
	}
	return d
}

const maxCSSBytes = 1 << 20

var (
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// One element, one class, or element.class. Anything that depends on
	// context (descendants, pseudo-classes, ids) is left alone.
	cssSelector = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?(\.[-_a-zA-Z0-9]+)?$`)
)

// styleSheet maps simple selectors ("p", ".x", "p.x") to their declarations.
type styleSheet map[string]styleDecl

func (sheet styleSheet) parse(css string) {
	css = cssComment.ReplaceAllString(css, "")
	depth, start := 0, 0
	selector := ""
	for i := 0; i < len(css); i++ {
		switch css[i] {
		case '{':
			if depth == 0 {
				selector, start = css[start:i], i+1
			}
			depth++
		case '}':
			if depth == 0 {
				start = i + 1
				continue
			}
			depth--
			if depth > 0 {
				continue
			}
			body := css[start:i]
			start = i + 1
			// "@charset ...;" may precede a selector; @media and friends
			// are skipped whole.
			selector = strings.TrimSpace(selector[strings.LastIndexByte(selector, ';')+1:])
			if strings.HasPrefix(selector, "@") {
				continue
			}
			d := parseDecls(body)
			if d == (styleDecl{}) {
				continue
			}
			for _, s := range strings.Split(selector, ",") {
				m := cssSelector.FindStringSubmatch(strings.TrimSpace(s))
				if m == nil || m[0] == "" {
					continue
				}
				key := strings.ToLower(m[1]) + m[2]
				sheet[key] = sheet[key].then(d)
			}
		}
	}
}

// elementStyle combines, weakest first, the element's own meaning, the
// stylesheet and the style attribute.
func (sheet styleSheet) elementStyle(name string, attrs map[string]string) styleDecl {
	d := tagStyle(name).then(sheet[name])
	classes := strings.Fields(attrs["class"])
	for _, c := range classes {
		d = d.then(sheet["."+c])
	}
	for _, c := range classes {
		d = d.then(sheet[name+"."+c])
	}
	if s := attrs["style"]; s != "" {
		d = d.then(parseDecls(s))
	}
	return d
}

// styleBook is the optional capability of a Book that can load the stylesheet
// named by a chapter's <link> element.
type styleBook interface {
	Stylesheet(chapter int, href string) ([]byte, error)
}
