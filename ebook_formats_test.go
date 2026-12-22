package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestEPUB(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "sample.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, data string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
 <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)
	add("OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="id">
 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>Test Book</dc:title><dc:creator>Anonymous</dc:creator>
 </metadata>
 <manifest>
  <item id="c1" href="Text/one.xhtml" media-type="application/xhtml+xml"/>
  <item id="c2" href="Text/two.xhtml" media-type="application/xhtml+xml"/>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
 </manifest>
 <spine toc="ncx"><itemref idref="c1"/><itemref idref="c2"/></spine>
</package>`)
	add("OEBPS/toc.ncx", `<?xml version="1.0"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
 <docTitle><text>Test Book</text></docTitle>
 <navMap>
  <navPoint id="n1"><navLabel><text>First &amp; Foremost</text></navLabel><content src="Text/one.xhtml"/></navPoint>
  <navPoint id="n2"><navLabel><text>Second Chapter</text></navLabel><content src="Text/two.xhtml"/></navPoint>
 </navMap>
</ncx>`)
	add("OEBPS/Text/one.xhtml", `<html><body><h1>First &amp; Foremost</h1>
<p>Hello <b>world</b>! This is the first chapter. <i>italic words</i> &nbsp;It has entities: &lt;tag&gt; and &amp;.</p>
<script>alert("hidden")</script>
<p>Another paragraph with a line
break that should be collapsed.</p></body></html>`)
	add("OEBPS/Text/two.xhtml", `<html><body><h2>Second Chapter</h2><p>Needle in a haystack.</p><p>The end.</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func collect(r LineReader) []Line {
	var out []Line
	for {
		l, err := r.Next()
		if err != nil {
			return out
		}
		out = append(out, l)
	}
}

func TestEPUB(t *testing.T) {
	path := writeTestEPUB(t, t.TempDir())
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Format() != "EPUB" || b.Title() != "Test Book" || b.Author() != "Anonymous" {
		t.Fatalf("metadata: %q %q %q", b.Format(), b.Title(), b.Author())
	}
	if b.ChapterCount() != 2 {
		t.Fatalf("chapters = %d", b.ChapterCount())
	}
	if got := b.ChapterTitle(0); got != "First & Foremost" {
		t.Fatalf("chapter 0 title = %q", got)
	}
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	joined := stripANSI(strings.Join(mapLines(lines), "\n"))
	for _, want := range []string{"First & Foremost", "Hello world!", "<tag> and &", "Another paragraph with a line break"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %q", want, joined)
		}
	}
	if strings.Contains(joined, "hidden") || strings.Contains(joined, "alert") {
		t.Fatalf("script text leaked: %q", joined)
	}
	if lines[0].Heading != 1 {
		t.Fatalf("expected heading mark, got %+v", lines[0])
	}
	styled := strings.Join(mapLines(lines), "\n")
	if !strings.Contains(styled, sgrBold+"world") || !strings.Contains(styled, sgrItalic+"italic words") {
		t.Fatalf("bold/italic styling missing: %q", styled)
	}
	if !strings.Contains(joined, "italic words") {
		t.Fatalf("italic text missing from plain output: %q", joined)
	}

	p := newPager(b, 60, 12)
	if p.Chapter() != 0 {
		t.Fatal("bad initial chapter")
	}
	ch, line, ok := p.Find("needle", 0)
	if !ok || ch != 1 {
		t.Fatalf("find across chapters: ch=%d line=%d ok=%v", ch, line, ok)
	}
	p.SetChapter(ch)
	p.Goto(line)
	s, err := p.lineAt(line)
	if err != nil || !strings.Contains(s, "Needle") {
		t.Fatalf("found line = %q, %v", s, err)
	}
	wrapped := wrapLine("a bb ccc dddd eeeee ffffff", 10)
	if len(wrapped) < 3 {
		t.Fatalf("wrapping failed: %q", wrapped)
	}
}

func mapLines(ls []Line) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Text
	}
	return out
}

func palmCompressLiteral(src []byte) []byte {
	var out []byte
	for _, b := range src {
		if b >= 9 && b <= 0x7f {
			out = append(out, b)
		} else {
			out = append(out, 1, b)
		}
	}
	return out
}

func compressBlocks(src []byte) [][]byte {
	var out [][]byte
	for len(src) > 0 {
		n := min(len(src), 4096)
		out = append(out, palmCompressLiteral(src[:n]))
		src = src[n:]
	}
	if len(out) == 0 {
		out = append(out, nil)
	}
	return out
}

func buildPDB(t *testing.T, records [][]byte, typ, creator string) []byte {
	t.Helper()
	var buf bytes.Buffer
	hdr := make([]byte, 78)
	copy(hdr[:32], []byte("Test Book"))
	copy(hdr[60:64], []byte(typ))
	copy(hdr[64:68], []byte(creator))
	binary.BigEndian.PutUint16(hdr[76:78], uint16(len(records)))
	buf.Write(hdr)
	off := 78 + 8*len(records) + 2
	list := make([]byte, 8*len(records))
	for i, r := range records {
		binary.BigEndian.PutUint32(list[i*8:i*8+4], uint32(off))
		off += len(r)
	}
	buf.Write(list)
	buf.Write([]byte{0, 0})
	for _, r := range records {
		buf.Write(r)
	}
	return buf.Bytes()
}

func mobiRecord0(t *testing.T, textLen uint64, count uint16, version uint32, kf8 bool) []byte {
	t.Helper()
	rec := make([]byte, 16)
	binary.BigEndian.PutUint16(rec[0:2], 2) // PalmDOC LZ77
	binary.BigEndian.PutUint32(rec[4:8], uint32(textLen))
	binary.BigEndian.PutUint16(rec[8:10], count)
	binary.BigEndian.PutUint16(rec[10:12], 4096)
	mobiLen := uint32(232)
	rec = append(rec, []byte("MOBI")...)
	rec = append(rec, make([]byte, 4)...)
	binary.BigEndian.PutUint32(rec[20:24], mobiLen)
	rec = append(rec, make([]byte, 232-8)...)
	binary.BigEndian.PutUint32(rec[24:28], 2)       // mobi type
	binary.BigEndian.PutUint32(rec[28:32], 65001)   // UTF-8
	binary.BigEndian.PutUint32(rec[36:40], version) // file version
	title := []byte("Synthetic MOBI")
	binary.BigEndian.PutUint32(rec[84:88], uint32(len(rec)))
	binary.BigEndian.PutUint32(rec[88:92], uint32(len(title)))
	if kf8 {
		binary.BigEndian.PutUint32(rec[108:112], 3) // first image / first non-text record
		binary.BigEndian.PutUint32(rec[192:196], 3) // FDST record
		binary.BigEndian.PutUint32(rec[196:200], 1)
	} else {
		binary.BigEndian.PutUint32(rec[80:84], 3)
	}
	return append(rec, title...)
}

func writePDB(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPalmDocRoundTrip(t *testing.T) {
	src := []byte("The quick brown fox jumps over the lazy dog. " +
		"Space+letter pairing and repeated words words words.\x00\x01\x08")
	comp := palmCompressLiteral(src)
	got, err := palmdocDecompress(comp, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, src) {
		t.Fatalf("round trip failed:\n%q\n%q", got, src)
	}
	// LZ77: pair = (distance<<3)|(length-3), with 0x8000 as the tag bit.
	// distance 3, length 6 => 0x801b => bytes 0x80, 0x1b.
	comp = []byte{'a', 'b', 'c', 0x80, 0x1b}
	got, err = palmdocDecompress(comp, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abcabcabc" {
		t.Fatalf("LZ77 decode = %q", got)
	}
}

func TestMOBI6(t *testing.T) {
	text := []byte("<h1>Chapter One</h1><p>Hello from MOBI 6. &amp; welcome.</p><p>SearchTarget here.</p>")
	blocks := compressBlocks(text)
	r0 := mobiRecord0(t, uint64(len(text)), uint16(len(blocks)), 6, false)
	recs := append([][]byte{r0}, blocks...)
	path := writePDB(t, t.TempDir(), "book.mobi", buildPDB(t, recs, "BOOK", "MOBI"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Format() != "MOBI" || b.Title() != "Synthetic MOBI" {
		t.Fatalf("metadata: %s %q", b.Format(), b.Title())
	}
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	r.Close()
	joined := strings.Join(mapLines(lines), "\n")
	if !strings.Contains(joined, "Hello from MOBI 6. & welcome.") || !strings.Contains(joined, "Chapter One") {
		t.Fatalf("text = %q", joined)
	}
	p := newPager(b, 60, 12)
	ch, line, ok := p.Find("searchtarget", 0)
	if !ok || ch != 0 {
		t.Fatalf("find: %d %d %v", ch, line, ok)
	}
	p.Goto(line)
	if s, _ := p.lineAt(line); !strings.Contains(s, "SearchTarget") {
		t.Fatalf("line = %q", s)
	}
}

func TestPageStartLine(t *testing.T) {
	cases := map[int]int{0: 0, 1: 0, 2: 50, 10: 450, 31: 1500}
	for page, want := range cases {
		if got := pageStartLine(page); got != want {
			t.Fatalf("pageStartLine(%d) = %d, want %d", page, got, want)
		}
		if page >= 1 {
			if got := pageOfLine(want); got != page {
				t.Fatalf("pageOfLine(%d) = %d, want %d", want, got, page)
			}
		}
	}
}

func TestPlainPalmDOC(t *testing.T) {
	text := []byte("<p>Plain PalmDOC text, no MOBI header.</p>")
	rec0 := make([]byte, 16)
	binary.BigEndian.PutUint16(rec0[0:2], 2)
	binary.BigEndian.PutUint32(rec0[4:8], uint32(len(text)))
	binary.BigEndian.PutUint16(rec0[8:10], 1)
	binary.BigEndian.PutUint16(rec0[10:12], 4096)
	path := writePDB(t, t.TempDir(), "plain.pdb", buildPDB(t, [][]byte{rec0, palmCompressLiteral(text)}, "TEXt", "REAd"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Format() != "MOBI" {
		t.Fatalf("format = %q", b.Format())
	}
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(strings.Join(mapLines(collect(r)), "\n")); got != "Plain PalmDOC text, no MOBI header." {
		t.Fatalf("text = %q", got)
	}
}

func TestKF8(t *testing.T) {
	// Two 4096-byte text records are needed so that FDST can live at record 3.
	stream := []byte("XX<h1>KF8 Title</h1><p>First flow paragraph.</p>" + strings.Repeat(" ", 5000))
	fdst := make([]byte, 20)
	copy(fdst[:4], []byte("FDST"))
	binary.BigEndian.PutUint32(fdst[4:8], 16)
	binary.BigEndian.PutUint32(fdst[8:12], 1)
	binary.BigEndian.PutUint32(fdst[12:16], 2)                     // flow offset
	binary.BigEndian.PutUint32(fdst[16:20], uint32(len(stream)-2)) // flow length
	blocks := compressBlocks(stream)
	r0 := mobiRecord0(t, uint64(len(stream)), uint16(len(blocks)), 8, true)
	recs := append([][]byte{r0}, blocks...)
	recs = append(recs, fdst)
	path := writePDB(t, t.TempDir(), "book.azw3", buildPDB(t, recs, "BOOK", "MOBI"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Format() != "KF8/AZW3" {
		t.Fatalf("format %q", b.Format())
	}
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(mapLines(collect(r)), "\n")
	if strings.Contains(joined, "XX") || !strings.Contains(joined, "KF8 Title") || !strings.Contains(joined, "First flow paragraph.") {
		t.Fatalf("KF8 text = %q", joined)
	}
}

func TestDumpChapters(t *testing.T) {
	b, err := Open(writeTestEPUB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	dump := func(only int) string {
		var out bytes.Buffer
		w := bufio.NewWriter(&out)
		if err := dumpChapters(b, w, only, 60, 12, colorNone, false, nil); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	all := dump(-1)
	for _, want := range []string{"First & Foremost", "Second Chapter", "Needle in a haystack."} {
		if !strings.Contains(all, want) {
			t.Fatalf("all-chapter dump missing %q: %q", want, all)
		}
	}
	one := dump(1)
	if !strings.Contains(one, "Second Chapter") || strings.Contains(one, "First & Foremost") {
		t.Fatalf("single-chapter dump = %q", one)
	}
	var out bytes.Buffer
	if err := dumpChapters(b, bufio.NewWriter(&out), 9, 60, 12, colorNone, false, nil); err == nil {
		t.Fatal("expected out-of-range chapter error")
	}
}
