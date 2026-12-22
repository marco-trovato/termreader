package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := range 16 {
		img.Set(i, i, color.White)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// kf8Records returns a KF8 header, its text and its flow table. The text is
// the HTML followed by any further flows.
func kf8Records(t *testing.T, flows ...string) [][]byte {
	t.Helper()
	flows[0] += strings.Repeat(" ", 4500) // two text records
	stream := []byte(strings.Join(flows, ""))
	fdst := make([]byte, 12+8*len(flows))
	copy(fdst, "FDST")
	binary.BigEndian.PutUint32(fdst[4:], 12)
	binary.BigEndian.PutUint32(fdst[8:], uint32(len(flows)))
	off := 0
	for i, f := range flows {
		binary.BigEndian.PutUint32(fdst[12+8*i:], uint32(off))
		off += len(f)
		binary.BigEndian.PutUint32(fdst[16+8*i:], uint32(off))
	}
	blocks := compressBlocks(stream)
	r0 := mobiRecord0(t, uint64(len(stream)), uint16(len(blocks)), 8, true)
	return append(append([][]byte{r0}, blocks...), fdst)
}

func countImages(t *testing.T, path string) (images int, text string) {
	t.Helper()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range collect(r) {
		if l.Image != nil {
			images++
		}
		text += l.Text + "\n"
	}
	return images, text
}

const kf8Body = `<p>a</p><img src="kindle:embed:0001?mime=image/png"/>` +
	`<p>b</p><svg><image xlink:href="kindle:embed:0001?mime=image/png"/></svg>` +
	`<p>c</p><img src="kindle:flow:0001?mime=image/svg+xml"/>` +
	`<p>d</p><img src="kindle:embed:000V?mime=image/png"/>`

const kf8SVG = `<svg><image xlink:href="kindle:embed:0001?mime=image/png"/></svg>`

func TestKF8Images(t *testing.T) {
	recs := kf8Records(t, kf8Body, kf8SVG)
	// The first image follows the header, two text records and the FDST.
	binary.BigEndian.PutUint32(recs[0][108:], uint32(len(recs)))
	recs = append(recs, testPNG(t))
	n, text := countImages(t, writePDB(t, t.TempDir(), "i.azw3", buildPDB(t, recs, "BOOK", "MOBI")))
	// Three good references; the fourth is out of range and stays as text.
	if n != 3 || !strings.Contains(text, "[image: kindle:embed:000V") {
		t.Fatalf("images = %d, text = %q", n, text)
	}
}

func TestHybridKF8Images(t *testing.T) {
	kf8 := kf8Records(t, kf8Body, kf8SVG)
	// Old-format header, one image, then the KF8 part at record 2.
	old := mobiRecord0(t, 0, 0, 6, false)
	binary.BigEndian.PutUint32(old[108:], 1)
	exth := []byte{'E', 'X', 'T', 'H', 0, 0, 0, 24, 0, 0, 0, 1, 0, 0, 0, 121, 0, 0, 0, 12, 0, 0, 0, 2}
	old = append(old[:16+232:16+232], exth...)
	binary.BigEndian.PutUint32(old[84:], 0)
	binary.BigEndian.PutUint32(old[88:], 0)
	recs := append([][]byte{old, testPNG(t)}, kf8...)
	path := writePDB(t, t.TempDir(), "h.mobi", buildPDB(t, recs, "BOOK", "MOBI"))
	n, text := countImages(t, path)
	if n != 3 || !strings.Contains(text, "a\n") {
		t.Fatalf("images = %d, text = %q", n, text)
	}
}

func TestSVGImageInEPUBMarkup(t *testing.T) {
	h := newHTMLLines(strings.NewReader(`<svg><image xlink:href="c.jpg"/></svg>`), nil)
	if got := mapLines(collect(h)); len(got) == 0 || got[0] != "[image: c.jpg]" {
		t.Fatalf("lines = %q", got)
	}
}
