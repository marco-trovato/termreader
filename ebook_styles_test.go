package main

import (
	"strings"
	"testing"
)

type cssFixture string

func (c cssFixture) Stylesheet(int, string) ([]byte, error) { return []byte(c), nil }

// render returns each non-empty line with its escape codes made readable.
func renderStyled(t *testing.T, doc string, css string) string {
	t.Helper()
	h := newHTMLLines(strings.NewReader(doc), nil)
	h.styles = cssFixture(css)
	var out []string
	for _, l := range mapLines(collect(h)) {
		if l != "" {
			out = append(out, l)
		}
	}
	r := strings.NewReplacer("\x1b[1m", "{b}", "\x1b[3m", "{i}", "\x1b[4m", "{u}", "\x1b[9m", "{s}", "\x1b[0m", "{/}")
	return r.Replace(strings.Join(out, "|"))
}

func TestTextStyles(t *testing.T) {
	css := `@charset "utf-8"; /* c */ .it, p.other { font-style: italic }
		.hard { font-weight: 700 !important; text-decoration: line-through }
		span.u { text-decoration: underline } .plain { font-weight: normal }
		a:hover { font-weight: bold } div .nested { font-weight: bold }
		@media print { .it { font-weight: bold } }`
	for doc, want := range map[string]string{
		`<p><u>a</u> <ins>b</ins> <s>c</s> <strike>d</strike> <del>e</del></p>`: "{u}a{/} {u}b{/} {s}c{/} {s}d{/} {s}e{/}",
		`<p><span class="it">a <span>b</span> c</span> d</p>`:                   "{i}a b c{/} d",
		`<p><span class="hard">a</span> <span class="u">b</span></p>`:           "{b}{s}a{/} {u}b{/}",
		`<p class="it">one</p><p>two</p>`:                                       "{i}one{/}|two",
		`<p class="it">unclosed<p>next</p>`:                                     "{i}unclosed{/}|next",
		`<h2>T <span class="plain">x</span></h2>`:                               "{b}T{/} x",
		`<p style="font-weight:bold;font-style:italic">a</p>`:                   "{b}{i}a{/}",
		`<p><b><i>a</b>b</i>c</p>`:                                              "{b}{i}a{/}{i}b{/}c",
		`<p><a class="nested">a</a><br/><em/>b</p>`:                             "a|b",
		`<div><b>a</div><div>b</div>`:                                           "{b}a{/}|b",
		`<table><tr><td><b>a</td><td><i>b</td></tr></table><p>c</p>`:            "{b}a{/}|{i}b{/}|c",
		`<b>a<mbp:pagebreak/><p>b</p>`:                                          "{b}a{/}|b",
		`<i><p>a</p><p>b</p></i>`:                                               "{i}a{/}|{i}b{/}",
		`<p><u>AT&T</u> x</p>`:                                                  "{u}AT&T{/} x",
		`<p><b>R&D<br/>a &nosuch; b & c</b> d</p>`:                              "{b}R&D{/}|{b}a &nosuch; b & c{/} d",
	} {
		full := `<link rel="stylesheet" href="x.css"/>` + doc
		if got := renderStyled(t, full, css); got != want {
			t.Errorf("%s\n got %q\nwant %q", doc, got, want)
		}
	}
	if got := renderStyled(t, `<style>.q{font-style:italic}</style><p class="q">a</p>`, ""); got != "{i}a{/}" {
		t.Errorf("style element: %q", got)
	}
}

func TestWrapKeepsStyles(t *testing.T) {
	got := wrapLine("\x1b[4m\x1b[9maaaaaa bbbbbb\x1b[0m", 10)
	if len(got) != 2 || !strings.HasPrefix(got[1], "\x1b[4m\x1b[9mbbbbbb") {
		t.Fatalf("wrap = %q", got)
	}
}

func TestKF8FlowRange(t *testing.T) {
	flows := [][2]uint64{{0, 100}, {100, 140}}
	if s, n, ok := flowRange(flows, "kindle:flow:0001?mime=text/css"); !ok || s != 100 || n != 40 {
		t.Fatalf("range = %d %d %v", s, n, ok)
	}
	for _, bad := range []string{"kindle:flow:0000", "kindle:flow:0009", "x.css"} {
		if _, _, ok := flowRange(flows, bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}
