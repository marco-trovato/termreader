package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNG(t *testing.T, w, h int, red, green bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{0, 0, 0, 255}
			if red {
				c.R = uint8(255 * x / max(1, w-1))
			}
			if green {
				c.G = uint8(255 * y / max(1, h-1))
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDecodeImage(t *testing.T) {
	im, err := decodeImage(bytes.NewReader(makePNG(t, 17, 9, true, false)))
	if err != nil {
		t.Fatal(err)
	}
	if im.w != 17 || im.h != 9 || len(im.px) != 17*9 {
		t.Fatalf("size = %dx%d, %d pixels", im.w, im.h, len(im.px))
	}
	if im.px[0].r != 0 || im.px[16].r != 255 {
		t.Fatalf("sampling: %+v %+v", im.px[0], im.px[16])
	}
	if _, err := decodeImage(strings.NewReader("not an image")); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestQuadrantGlyphTable(t *testing.T) {
	want := []rune{'█', '▘', '▝', '▀', '▖', '▌', '▞', '▛', '▗', '▚', '▐', '▜', '▄', '▙', '▟', '█'}
	for i, r := range want {
		if quadrantGlyphs[i] != r {
			t.Fatalf("mask %d glyph = %c, want %c", i, quadrantGlyphs[i], r)
		}
	}
}

func TestImageLines(t *testing.T) {
	im := &terminalImage{w: 64, h: 64, px: make([]pixel, 64*64)}
	for i := range im.px {
		im.px[i] = pixel{uint8(i % 256), 80, 160}
	}
	rows := im.lines(20, 8, colorTrue)
	if len(rows) != 8 {
		t.Fatalf("rows = %d, want 8", len(rows))
	}
	for _, s := range rows {
		if strings.Contains(s, " ") {
			t.Fatalf("row contains a space: %q", s)
		}
		if !strings.HasSuffix(s, sgrReset) {
			t.Fatalf("row has no reset: %q", s)
		}
		if !strings.Contains(s, "\x1b[38;2;") || !strings.Contains(s, "\x1b[48;2;") {
			t.Fatalf("row missing color codes: %q", s)
		}
		if got := visibleWidth(stripANSI(s)); got != 16 {
			t.Fatalf("visible width = %d, want 16", got)
		}
	}
	mono := im.lines(20, 8, colorNone)[0]
	if visibleWidth(mono) != 16 || strings.ContainsAny(mono, "\x1b ") {
		t.Fatalf("mono row = %q", mono)
	}
	if !strings.ContainsAny(mono, ".:-=+*#%@") {
		t.Fatalf("mono row has no ramp characters: %q", mono)
	}
}

func TestParseTagAttrs(t *testing.T) {
	attrs := parseTagAttrs(` src="../Images/a>b.png" alt='x/y' recindex = "003"`)
	if attrs["src"] != "../Images/a>b.png" || attrs["alt"] != "x/y" || attrs["recindex"] != "003" {
		t.Fatalf("attrs = %v", attrs)
	}
}

func TestResampleGridAverages(t *testing.T) {
	src := make([]pixel, 16)
	for i := range src {
		src[i] = pixel{uint8(10 + (i/4)*50), 0, 0}
	}
	got := resampleGrid(src, 4, 4, 2, 2)
	want := []pixel{{35, 0, 0}, {35, 0, 0}, {135, 0, 0}, {135, 0, 0}}
	for i, p := range want {
		if got[i] != p {
			t.Fatalf("pixel %d = %+v, want %+v", i, got[i], p)
		}
	}
}

func TestDitherAndPalette(t *testing.T) {
	pal := []paletteEntry{{color: pixel{0, 0, 0}}, {color: pixel{255, 255, 255}}}
	grid := make([]pixel, 16)
	for i := range grid {
		grid[i] = pixel{uint8(i * 17), uint8(i * 17), uint8(i * 17)}
	}
	got := ditherGrid(grid, 16, 1, pal)
	white := 0
	for _, p := range got {
		if p != (pixel{}) && p != (pixel{255, 255, 255}) {
			t.Fatalf("dithered color outside palette: %+v", p)
		}
		if p.r == 255 {
			white++
		}
	}
	if white == 0 || white == len(got) {
		t.Fatalf("dither collapsed the gradient: %d white of %d", white, len(got))
	}
	xp := xtermPalette()
	if xp[16+36*5+6*5+5].color != (pixel{255, 255, 255}) {
		t.Fatalf("xterm white cube = %+v", xp[16+36*5+6*5+5].color)
	}
	if xp[len(xp)-1].index != 255 {
		t.Fatalf("last grayscale index = %d", xp[len(xp)-1].index)
	}
}

func TestDetectColorMode(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if detectColorMode() != colorNone {
		t.Fatal("NO_COLOR must disable color")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")
	if detectColorMode() != colorTrue {
		t.Fatal("COLORTERM=truecolor must select truecolor")
	}
	t.Setenv("COLORTERM", "")
	t.Setenv("WT_SESSION", "")
	t.Setenv("KONSOLE_VERSION", "250402")
	if detectColorMode() != colorTrue {
		t.Fatal("Konsole must select truecolor without COLORTERM")
	}
	t.Setenv("KONSOLE_VERSION", "")
	t.Setenv("TERM", "xterm-256color")
	if detectColorMode() != color256 {
		t.Fatal("expected 256-color fallback")
	}
}

func writeImageEPUB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "withimage.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, data string) {
		w, e := zw.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := io.WriteString(w, data); e != nil {
			t.Fatal(e)
		}
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`)
	add("OEBPS/content.opf", `<package version="2.0"><manifest>
<item id="c1" href="Text/one.xhtml" media-type="application/xhtml+xml"/>
</manifest><spine><itemref idref="c1"/></spine></package>`)
	add("OEBPS/Text/one.xhtml", `<html><body><p>Before</p><img src="../Images/pic.png"/><p>After</p></body></html>`)
	pic := makePNG(t, 30, 10, true, true)
	w, err := zw.Create("OEBPS/Images/pic.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(pic); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEPUBImage(t *testing.T) {
	path := writeImageEPUB(t)
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	var imageLines int
	for _, l := range lines {
		if l.Image != nil {
			imageLines++
		}
	}
	if imageLines != 1 {
		t.Fatalf("image lines = %d, want 1: %v", imageLines, mapLines(lines))
	}
	joined := strings.Join(mapLines(lines), "\n")
	if !strings.Contains(joined, "Before") || !strings.Contains(joined, "After") {
		t.Fatalf("text around image lost: %q", joined)
	}
	oldMode := imageColorMode
	imageColorMode = colorTrue
	defer func() { imageColorMode = oldMode }()
	p := newPager(b, 40, 20)
	_, _ = p.lineAt(0)
	found := false
	for i := 0; i < 20; i++ {
		s, e := p.lineAt(i)
		if e != nil {
			break
		}
		if strings.Contains(s, "\x1b[38;2;") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("pager did not render the image")
	}
}

func TestNoImages(t *testing.T) {
	old := imagesEnabled
	imagesEnabled = false
	defer func() { imagesEnabled = old }()
	b, err := Open(writeImageEPUB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	for _, l := range lines {
		if l.Image != nil || strings.HasPrefix(l.Text, "[image") {
			t.Fatalf("-no-images still produced %+v", l)
		}
	}
	joined := strings.Join(mapLines(lines), "\n")
	if !strings.Contains(joined, "Before") || !strings.Contains(joined, "After") {
		t.Fatalf("text lost: %q", joined)
	}
}

func TestAutoNextChapter(t *testing.T) {
	b, err := Open(writeTestEPUB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	p := newPager(b, 40, 12)
	p.fillTo(1 << 20)
	if !p.eof || p.lastLine() < 0 {
		t.Fatal("chapter did not reach EOF")
	}
	p.Goto(p.lastLine())
	if !p.AtEnd() {
		t.Fatal("AtEnd should be true at the last line")
	}
	u := &UI{book: b, p: p}
	u.nextChapterAtEnd(true)
	if p.Chapter() != 1 || p.Cursor() != 0 {
		t.Fatalf("auto advance: chapter=%d cursor=%d", p.Chapter(), p.Cursor())
	}
	u.nextChapterAtEnd(true) // no wrap past the final chapter
	if p.Chapter() != 1 {
		t.Fatalf("wrapped past last chapter: %d", p.Chapter())
	}
	p.SetChapter(0)
	u.nextChapterAtEnd(false)
	if p.Chapter() != 0 {
		t.Fatalf("advanced without being at end: %d", p.Chapter())
	}

	// The down-arrow branch uses Scroll instead of NextPage.
	p.SetChapter(0)
	p.fillTo(1 << 20)
	p.Goto(p.lastLine() - p.bodyHeight() + 1)
	atEnd := p.AtEnd()
	p.Scroll(1)
	u.nextChapterAtEnd(atEnd)
	if p.Chapter() != 1 {
		t.Fatalf("down key did not advance: %d", p.Chapter())
	}
}

func TestAutoPrevChapter(t *testing.T) {
	b, err := Open(writeTestEPUB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	p := newPager(b, 40, 6) // short body so the previous chapter's end is past line 0
	u := &UI{book: b, p: p}
	u.prevChapterAtStart(true) // no chapter before the first one
	if p.Chapter() != 0 {
		t.Fatalf("wrapped before first chapter: %d", p.Chapter())
	}

	// PgUp branch: from the start of chapter 2 back to the end of chapter 1.
	p.SetChapter(1)
	if !p.AtStart() {
		t.Fatal("new chapter should start at line 0")
	}
	atStart := p.AtStart()
	p.PrevPage()
	u.prevChapterAtStart(atStart)
	if p.Chapter() != 0 || p.Cursor() == 0 {
		t.Fatalf("backward advance: chapter=%d cursor=%d", p.Chapter(), p.Cursor())
	}
	if want := p.lastLine() - p.bodyHeight() + 1; p.Cursor() != want {
		t.Fatalf("cursor = %d, want last screen %d", p.Cursor(), want)
	}

	// Up-arrow branch uses Scroll instead of PrevPage.
	p.SetChapter(1)
	atStart = p.AtStart()
	p.Scroll(-1)
	u.prevChapterAtStart(atStart)
	if p.Chapter() != 0 {
		t.Fatalf("up key did not go back: %d", p.Chapter())
	}
}

func TestMOBIImageRelativeIndices(t *testing.T) {
	// recindex is 1-based from the first image record; hirecindex points at
	// the hi-res record after it. A 1x2 spacer must not produce a line.
	text := []byte(`<img recindex="00001"/><p>Between</p><img hirecindex="00001"/>`)
	r0 := mobiRecord0(t, uint64(len(text)), 4, 6, false)
	binary.BigEndian.PutUint32(r0[108:112], 2) // first image record
	var spacer bytes.Buffer
	if err := gif.Encode(&spacer, image.NewRGBA(image.Rect(0, 0, 1, 2)), nil); err != nil {
		t.Fatal(err)
	}
	recs := [][]byte{r0, palmCompressLiteral(text), spacer.Bytes(), makePNG(t, 20, 20, true, false)}
	path := writePDB(t, t.TempDir(), "relative.mobi", buildPDB(t, recs, "BOOK", "MOBI"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	var images int
	for _, l := range lines {
		if l.Image != nil {
			images++
		}
		if strings.HasPrefix(l.Text, "[image") {
			t.Fatalf("unexpected placeholder: %q", l.Text)
		}
	}
	if images != 1 {
		t.Fatalf("images = %d, want 1: %v", images, mapLines(lines))
	}
}

func TestMOBIImage(t *testing.T) {
	text := []byte("<p>Before</p><img recindex=\"2\"/><img recindex=\"99\"/><p>After</p>")
	r0 := mobiRecord0(t, uint64(len(text)), 3, 6, false)
	binary.BigEndian.PutUint32(r0[80:84], 2) // first non-text record
	recs := [][]byte{r0, palmCompressLiteral(text), makePNG(t, 20, 20, false, true)}
	path := writePDB(t, t.TempDir(), "images.mobi", buildPDB(t, recs, "BOOK", "MOBI"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	var images, placeholders int
	for _, l := range lines {
		if l.Image != nil {
			images++
		}
		if strings.Contains(l.Text, "[image recindex=99]") {
			placeholders++
		}
	}
	if images != 1 || placeholders != 1 {
		t.Fatalf("images=%d placeholders=%d: %v", images, placeholders, mapLines(lines))
	}
}
