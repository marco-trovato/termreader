package main

import (
	"bytes"
	"image"
	"strconv"
	"strings"

	"github.com/mattn/go-sixel"
	"golang.org/x/image/draw"
)

// readerSixel is set once in main when the full-screen reader should draw
// images as sixel graphics instead of character blocks.
var readerSixel bool

// graphic is one image laid out for sixel output: it covers cols x rows
// terminal cells. Lines of the reader refer to one row of it each.
type graphic struct {
	cols, rows   int
	pxW, pxH     int // size drawn, in pixels
	cellH        int
	load         func() (image.Image, error)
	failureShown string // text drawn instead when the image can't be loaded
}

// newGraphic fits a w x h image into at most cols x maxRows cells, without
// upscaling.
func newGraphic(w, h, cols, maxRows, cellW, cellH int, load func() (image.Image, error)) *graphic {
	scale := 1.0
	if max := cols * cellW; w > max {
		scale = float64(max) / float64(w)
	}
	if max := maxRows * cellH; float64(h)*scale > float64(max) {
		scale = float64(max) / float64(h)
	}
	pxW, pxH := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	// Sixel is drawn in bands of 6 pixels; a partial band would spill into the
	// cell below.
	pxH = max(6, pxH-pxH%6)
	return &graphic{
		cols: (pxW + cellW - 1) / cellW, rows: (pxH + cellH - 1) / cellH,
		pxW: pxW, pxH: pxH, cellH: cellH, load: load,
	}
}

type sliceKey struct {
	g        *graphic
	first, n int
}

// Recently drawn slices, so that redrawing a screen costs nothing.
var (
	sliceCache = map[sliceKey]string{}
	sliceOrder []sliceKey
)

const sliceCacheMax = 16

// sixel encodes rows first..first+n-1 of the image.
func (g *graphic) sixel(first, n int) string {
	key := sliceKey{g, first, n}
	if s, ok := sliceCache[key]; ok {
		return s
	}
	top := first * g.cellH
	height := min(n*g.cellH, g.pxH-top)
	height -= height % 6
	out := ""
	if height > 0 {
		out = g.encode(top, height)
	}
	if len(sliceOrder) >= sliceCacheMax {
		delete(sliceCache, sliceOrder[0])
		sliceOrder = sliceOrder[1:]
	}
	sliceCache[key] = out
	sliceOrder = append(sliceOrder, key)
	return out
}

// The last few images at display size: decoding and resizing cost far more
// than encoding the rows in view.
var scaledCache []scaledImage

type scaledImage struct {
	g   *graphic
	img *image.RGBA
}

const scaledCacheMax = 4

func (g *graphic) scaled() (*image.RGBA, error) {
	for _, c := range scaledCache {
		if c.g == g {
			return c.img, nil
		}
	}
	img, err := g.load()
	if err != nil {
		return nil, err
	}
	full := image.NewRGBA(image.Rect(0, 0, g.pxW, g.pxH))
	draw.CatmullRom.Scale(full, full.Bounds(), img, img.Bounds(), draw.Over, nil)
	if len(scaledCache) >= scaledCacheMax {
		scaledCache = scaledCache[1:]
	}
	scaledCache = append(scaledCache, scaledImage{g, full})
	return full, nil
}

func (g *graphic) encode(top, height int) string {
	full, err := g.scaled()
	if err != nil {
		return g.failureShown
	}
	part := image.NewRGBA(image.Rect(0, 0, g.pxW, height))
	draw.Draw(part, part.Bounds(), full, image.Pt(0, top), draw.Src)
	var buf bytes.Buffer
	enc := sixel.NewEncoder(&buf)
	enc.Dither = true
	if err := enc.Encode(part); err != nil {
		return g.failureShown
	}
	return buf.String()
}

// printed returns the whole image as output lines for a scrolling terminal:
// room is reserved first, so that drawing never scrolls the screen.
func (g *graphic) printed() string {
	reserve := ""
	if g.rows > 1 {
		up := strings.Repeat("\n", g.rows-1)
		reserve = up + "\x1b[" + strconv.Itoa(g.rows-1) + "A"
	}
	return reserve + "\x1b7" + g.sixel(0, g.rows) + "\x1b8" + strings.Repeat("\n", g.rows)
}
