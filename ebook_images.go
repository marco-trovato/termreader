package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif" // register GIF for image.Decode
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	maxImageBytes = 32 << 20 // one image, not the whole book
	maxImageDim   = 8192     // reject decompression bombs
	storedDim     = 256      // pixels kept per image after decoding
	imageCacheMax = 64       // distinct images cached per chapter reader
	paletteSize   = 32       // colors used for error diffusion
)

// imageBook is the optional capability of a Book that can resolve an <img>
// reference. src is an EPUB href; recindex/hirecindex are MOBI image indices.
type imageBook interface {
	OpenImage(chapter int, src, recindex, hirecindex string) (io.ReadCloser, error)
}

type pixel struct{ r, g, b uint8 }

// colorMode selects how block colors are emitted.
type colorMode int

const (
	colorNone colorMode = iota // grayscale ASCII ramp
	color256                   // xterm 256-color palette
	colorTrue                  // 24-bit truecolor
)

// imageColorMode is set once in main from the terminal's advertised support.
var imageColorMode colorMode

// imagesEnabled is cleared by -no-images; images are then skipped entirely.
var imagesEnabled = true

// keepOriginals is set once in main when images may be drawn as sixel.
var keepOriginals bool

func detectColorMode() colorMode {
	if os.Getenv("NO_COLOR") != "" {
		return colorNone
	}
	if truecolorSupported() {
		return colorTrue
	}
	return color256 // TERM with 256color is the common case
}

// sRGB is not linear: comparing raw bytes makes yellow/green look identical
// and picks the wrong colors. Compare in linear light instead.
var srgbLinear [256]float32

func init() {
	for i := range srgbLinear {
		c := float64(i) / 255
		if c <= 0.04045 {
			srgbLinear[i] = float32(c / 12.92)
		} else {
			srgbLinear[i] = float32(math.Pow((c+0.055)/1.055, 2.4))
		}
	}
}

func dist2(a, b pixel) float64 {
	dr := float64(srgbLinear[a.r] - srgbLinear[b.r])
	dg := float64(srgbLinear[a.g] - srgbLinear[b.g])
	db := float64(srgbLinear[a.b] - srgbLinear[b.b])
	return dr*dr + dg*dg + db*db
}

func channel(p pixel, c int) int {
	switch c {
	case 0:
		return int(p.r)
	case 1:
		return int(p.g)
	default:
		return int(p.b)
	}
}

func meanPixel(q []pixel) pixel {
	if len(q) == 0 {
		return pixel{}
	}
	var r, g, b int
	for _, p := range q {
		r += int(p.r)
		g += int(p.g)
		b += int(p.b)
	}
	n := len(q)
	return pixel{uint8(r / n), uint8(g / n), uint8(b / n)}
}

// paletteEntry carries a color and, for 256-color terminals, its ANSI index.
type paletteEntry struct {
	color pixel
	index int // -1 means truecolor
}

type renderKey struct {
	cols, rows int
	mode       colorMode
}

// terminalImage is a downsampled RGB image. It keeps enough detail to render
// at several terminal widths without decoding the original file again.
type terminalImage struct {
	px      []pixel
	w, h    int
	palette []paletteEntry // adaptive palette, built once
	cache   map[renderKey][]string

	// Kept only when sixel may be used, which needs the full resolution.
	data       []byte
	srcW, srcH int
	gfx        *graphic
	gfxKey     [4]int
}

// graphic lays the image out for sixel output, or returns nil if the original
// was not kept.
func (im *terminalImage) graphic(width, maxRows, cellW, cellH int) *graphic {
	if im.data == nil {
		return nil
	}
	if key := [4]int{width, maxRows, cellW, cellH}; im.gfx == nil || key != im.gfxKey {
		data := im.data
		im.gfxKey = key
		im.gfx = newGraphic(im.srcW, im.srcH, width, max(1, maxRows), cellW, cellH, func() (image.Image, error) {
			img, _, err := image.Decode(bytes.NewReader(data))
			return img, err
		})
	}
	return im.gfx
}

// decodeImage reads one bounded image and area-averages it down to storedDim.
func decodeImage(r io.Reader) (*terminalImage, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("image larger than %d bytes", maxImageBytes)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxImageDim || cfg.Height > maxImageDim {
		return nil, fmt.Errorf("implausible image size %dx%d", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w, h := cfg.Width, cfg.Height
	if w > storedDim || h > storedDim {
		s := float64(storedDim) / float64(max(w, h))
		w = max(1, int(float64(w)*s))
		h = max(1, int(float64(h)*s))
	}
	im := &terminalImage{w: w, h: h, cache: make(map[renderKey][]string)}
	im.px = make([]pixel, w*h)
	bounds := img.Bounds()
	for y := 0; y < h; y++ {
		y0 := y * bounds.Dy() / h
		y1 := (y + 1) * bounds.Dy() / h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0 := x * bounds.Dx() / w
			x1 := (x + 1) * bounds.Dx() / w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sr, sg, sb int
			n := 0
			for sy := bounds.Min.Y + y0; sy < bounds.Min.Y+y1 && sy < bounds.Max.Y; sy++ {
				for sx := bounds.Min.X + x0; sx < bounds.Min.X+x1 && sx < bounds.Max.X; sx++ {
					r16, g16, b16, _ := img.At(sx, sy).RGBA()
					sr += int(r16 >> 8)
					sg += int(g16 >> 8)
					sb += int(b16 >> 8)
					n++
				}
			}
			if n > 0 {
				im.px[y*w+x] = pixel{uint8(sr / n), uint8(sg / n), uint8(sb / n)}
			}
		}
	}
	im.palette = buildPalette(im.px, paletteSize)
	if keepOriginals {
		im.data, im.srcW, im.srcH = data, cfg.Width, cfg.Height
	}
	return im, nil
}

// buildPalette uses median cut on an even sample of the image. It preserves
// dominant flat colors and gives dithering nearby shades for gradients.
func buildPalette(px []pixel, k int) []paletteEntry {
	if len(px) == 0 {
		return nil
	}
	sample := make([]pixel, 0, 2048)
	step := max(1, len(px)/2048)
	for i := 0; i < len(px); i += step {
		sample = append(sample, px[i])
	}
	boxes := [][]pixel{sample}
	for len(boxes) < k {
		best, bestRange, bestCh := -1, -1, 0
		for bi, box := range boxes {
			if len(box) < 2 {
				continue
			}
			var lo, hi [3]int
			lo = [3]int{255, 255, 255}
			for _, p := range box {
				v := [3]int{int(p.r), int(p.g), int(p.b)}
				for c := 0; c < 3; c++ {
					if v[c] < lo[c] {
						lo[c] = v[c]
					}
					if v[c] > hi[c] {
						hi[c] = v[c]
					}
				}
			}
			for c := 0; c < 3; c++ {
				if rng := hi[c] - lo[c]; rng > bestRange {
					bestRange, best, bestCh = rng, bi, c
				}
			}
		}
		if best < 0 || bestRange <= 0 {
			break
		}
		box := boxes[best]
		ch := bestCh
		sort.Slice(box, func(i, j int) bool {
			return channel(box[i], ch) < channel(box[j], ch)
		})
		mid := len(box) / 2
		boxes[best] = box[:mid]
		boxes = append(boxes, box[mid:])
	}
	out := make([]paletteEntry, 0, len(boxes))
	for _, box := range boxes {
		out = append(out, paletteEntry{color: meanPixel(box), index: -1})
	}
	return out
}

// xtermPalette is the 6x6x6 color cube plus the 24 grayscale steps.
func xtermPalette() []paletteEntry {
	// First 16 entries align with the ANSI colors so index == color number.
	p := []paletteEntry{
		{pixel{0, 0, 0}, 0}, {pixel{170, 0, 0}, 1}, {pixel{0, 170, 0}, 2}, {pixel{170, 170, 0}, 3},
		{pixel{0, 0, 170}, 4}, {pixel{170, 0, 170}, 5}, {pixel{0, 170, 170}, 6}, {pixel{170, 170, 170}, 7},
		{pixel{85, 85, 85}, 8}, {pixel{255, 85, 85}, 9}, {pixel{85, 255, 85}, 10}, {pixel{255, 255, 85}, 11},
		{pixel{85, 85, 255}, 12}, {pixel{255, 85, 255}, 13}, {pixel{85, 255, 255}, 14}, {pixel{255, 255, 255}, 15},
	}
	for r := 0; r < 6; r++ {
		for g := 0; g < 6; g++ {
			for b := 0; b < 6; b++ {
				v := func(x int) uint8 {
					if x == 0 {
						return 0
					}
					return uint8(55 + x*40)
				}
				p = append(p, paletteEntry{color: pixel{v(r), v(g), v(b)}, index: 16 + 36*r + 6*g + b})
			}
		}
	}
	for i := 0; i < 24; i++ {
		v := uint8(8 + i*10)
		p = append(p, paletteEntry{color: pixel{v, v, v}, index: 232 + i})
	}
	return p
}

func nearestPalette(p pixel, pal []paletteEntry) int {
	best, bestD := 0, math.MaxFloat64
	for i, e := range pal {
		if d := dist2(p, e.color); d < bestD {
			bestD, best = d, i
		}
	}
	return best
}

// ditherGrid applies serpentine Floyd–Steinberg diffusion so quantization
// error from one pixel is spread to its neighbors instead of forming bands.
func ditherGrid(grid []pixel, w, h int, pal []paletteEntry) []pixel {
	buf := make([][3]float32, w*h)
	for i, p := range grid {
		buf[i] = [3]float32{float32(p.r), float32(p.g), float32(p.b)}
	}
	out := make([]pixel, w*h)
	for y := 0; y < h; y++ {
		for step := 0; step < w; step++ {
			x := step
			if y%2 != 0 {
				x = w - 1 - step
			}
			i := y*w + x
			j := nearestPalette(pixel{
				uint8(clampFloat(buf[i][0])),
				uint8(clampFloat(buf[i][1])),
				uint8(clampFloat(buf[i][2])),
			}, pal)
			out[i] = pal[j].color
			err := [3]float32{buf[i][0] - float32(out[i].r), buf[i][1] - float32(out[i].g), buf[i][2] - float32(out[i].b)}
			dx := 1
			if y%2 != 0 {
				dx = -1
			}
			spread := func(nx, ny int, weight float32) {
				if nx < 0 || nx >= w || ny >= h {
					return
				}
				k := ny*w + nx
				buf[k][0] += err[0] * weight
				buf[k][1] += err[1] * weight
				buf[k][2] += err[2] * weight
			}
			spread(x+dx, y, 7.0/16)
			spread(x-dx, y+1, 3.0/16)
			spread(x, y+1, 5.0/16)
			spread(x+dx, y+1, 1.0/16)
		}
	}
	return out
}

func clampFloat(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// resampleGrid area-averages the stored grid down to the target subpixel grid.
func resampleGrid(px []pixel, sw, sh, dw, dh int) []pixel {
	out := make([]pixel, dw*dh)
	for y := 0; y < dh; y++ {
		y0, y1 := y*sh/dh, (y+1)*sh/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0, x1 := x*sw/dw, (x+1)*sw/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sr, sg, sb int
			n := 0
			for sy := y0; sy < y1 && sy < sh; sy++ {
				for sx := x0; sx < x1 && sx < sw; sx++ {
					p := px[sy*sw+sx]
					sr += int(p.r)
					sg += int(p.g)
					sb += int(p.b)
					n++
				}
			}
			if n > 0 {
				out[y*dw+x] = pixel{uint8(sr / n), uint8(sg / n), uint8(sb / n)}
			}
		}
	}
	return out
}

// quadrantGlyphs maps a 2x2 coverage mask (top-left=1, top-right=2,
// bottom-left=4, bottom-right=8) to the Unicode block filling those quarters.
var quadrantGlyphs = [16]rune{
	'█', // 0: solid, handled with fg=bg
	'▘', '▝', '▀',
	'▖', '▌', '▞', '▛',
	'▗', '▚', '▐', '▜',
	'▄', '▙', '▟', '█',
}

const grayRamp = ".:-=+*#%@"

// fitCell tries every coverage mask and returns the one whose least-squares
// fg/bg colors best reconstruct the block in perceptual space.
func fitCell(q [4]pixel) (rune, pixel, pixel) {
	bestMask, bestErr := 0, math.MaxFloat64
	var bestFG, bestBG pixel
	for mask := 0; mask < 16; mask++ {
		var fgGroup, bgGroup []pixel
		for k := 0; k < 4; k++ {
			if mask&(1<<k) != 0 {
				fgGroup = append(fgGroup, q[k])
			} else {
				bgGroup = append(bgGroup, q[k])
			}
		}
		fg, bg := meanPixel(fgGroup), meanPixel(bgGroup)
		if len(bgGroup) == 0 {
			bg = fg
		}
		if len(fgGroup) == 0 {
			fg = bg
		}
		e := 0.0
		for k, p := range q {
			c := bg
			if mask&(1<<k) != 0 {
				c = fg
			}
			e += dist2(p, c)
		}
		if e < bestErr {
			bestErr, bestMask, bestFG, bestBG = e, mask, fg, bg
		}
	}
	return quadrantGlyphs[bestMask], bestFG, bestBG
}

func colorSeq(c pixel, index int, mode colorMode, background bool) string {
	if mode == colorTrue {
		if background {
			return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c.r, c.g, c.b)
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.r, c.g, c.b)
	}
	code := "38"
	if background {
		code = "48"
	}
	return fmt.Sprintf("\x1b[%s;5;%dm", code, index)
}

// lines renders the image at the given column width and row cap. Each cell
// carries two source pixels horizontally and vertically; terminal cells are
// about twice as tall as they are wide, so rows ≈ cols*h/(2*w).
func (im *terminalImage) lines(width, maxRows int, mode colorMode) []string {
	if width < 10 {
		width = 10
	}
	if maxRows < 1 {
		maxRows = 1
	}
	cols := min(width, im.w)
	rows := max(1, (cols*im.h+im.w)/(2*im.w))
	if rows > maxRows {
		rows = maxRows
		cols = max(1, min(cols, (2*im.w*maxRows+im.h-1)/im.h))
	}
	return im.cells(cols, rows, mode)
}

// cells renders the image into exactly cols x rows character cells.
func (im *terminalImage) cells(cols, rows int, mode colorMode) []string {
	if im.cache == nil {
		im.cache = make(map[renderKey][]string)
	}
	key := renderKey{cols: cols, rows: rows, mode: mode}
	if out, ok := im.cache[key]; ok {
		return out
	}

	gw, gh := cols*2, rows*2
	grid := resampleGrid(im.px, im.w, im.h, gw, gh)
	pal := im.palette
	if mode == color256 {
		pal = xtermPalette()
	} else if mode == colorNone {
		pal = make([]paletteEntry, len(grayRamp))
		for i := range pal {
			v := uint8(i * 255 / (len(grayRamp) - 1))
			pal[i] = paletteEntry{color: pixel{v, v, v}, index: i}
		}
	}
	if len(pal) > 0 {
		grid = ditherGrid(grid, gw, gh, pal)
	}

	var out []string
	for cy := 0; cy < rows; cy++ {
		var b strings.Builder
		for cx := 0; cx < cols; cx++ {
			var q [4]pixel
			for k := 0; k < 4; k++ {
				tx := min(cx*2+k%2, gw-1)
				ty := min(cy*2+k/2, gh-1)
				q[k] = grid[ty*gw+tx]
			}
			if mode == colorNone {
				avg := (int(q[0].r) + int(q[1].r) + int(q[2].r) + int(q[3].r)) / 4
				idx := min(len(grayRamp)-1, avg*len(grayRamp)/256)
				b.WriteByte(grayRamp[idx])
				continue
			}
			glyph, fg, bg := fitCell(q)
			fgIdx, bgIdx := 0, 0
			if mode == color256 {
				fgIdx = nearestPalette(fg, pal)
				bgIdx = nearestPalette(bg, pal)
			}
			b.WriteString(colorSeq(fg, fgIdx, mode, false))
			if fg != bg {
				b.WriteString(colorSeq(bg, bgIdx, mode, true))
			}
			b.WriteRune(glyph)
		}
		if mode != colorNone {
			b.WriteString(sgrReset)
		}
		out = append(out, b.String())
	}
	// Keep the cache tiny: resized readers rebuild it on demand.
	if len(im.cache) >= 2 {
		for k := range im.cache {
			delete(im.cache, k)
			break
		}
	}
	im.cache[key] = out
	return out
}

func isImageBytes(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff || // JPEG
		len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" ||
		len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a") ||
		len(b) >= 2 && b[0] == 'B' && b[1] == 'M' // BMP
}

// openPDBImage resolves a MOBI image reference to one PDB record. Publishers
// use absolute record numbers, indices relative to the first image record,
// and (for hi-res images) a second relative list, so probe the usual forms
// and accept the first record that actually contains image data.
func openPDBImage(pdb *pdbFile, imageBase int, recindex, hirecindex string) (io.ReadCloser, error) {
	try := func(idx int) (io.ReadCloser, bool) {
		if idx < 0 || idx >= pdb.count() {
			return nil, false
		}
		b, err := pdb.read(idx)
		if err != nil || !isImageBytes(b) {
			return nil, false
		}
		return io.NopCloser(bytes.NewReader(b)), true
	}
	var candidates []int
	if n, err := strconv.Atoi(strings.TrimSpace(recindex)); err == nil && n >= 0 {
		if imageBase > 0 {
			candidates = append(candidates, imageBase+n-1)
		}
		candidates = append(candidates, n)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(hirecindex)); err == nil && n >= 0 {
		candidates = append(candidates, imageBase+n, imageBase+n-1, n)
	}
	for _, idx := range candidates {
		if rc, ok := try(idx); ok {
			return rc, nil
		}
	}
	return nil, fmt.Errorf("image record not found")
}

// loadImageLine turns an <img> tag into a line carrying the decoded image.
// Failures and 1-pixel spacer images produce no line at all: some books repeat
// them tens of thousands of times. Results are cached per reader so repeated
// images cost one decode, with a bound on how many are held.
func loadImageLine(images imageBook, chapter int, attrs map[string]string, cache map[string]*terminalImage) *Line {
	if !imagesEnabled {
		return nil
	}
	src, rec, hire := attrs["src"], attrs["recindex"], attrs["hirecindex"]
	key := src + "\x00" + rec + "\x00" + hire
	if im, ok := cache[key]; ok {
		if im == nil {
			return nil
		}
		return &Line{Image: im}
	}
	if images == nil {
		return &Line{Text: imagePlaceholder(src, rec, hire)}
	}
	rc, err := images.OpenImage(chapter, src, rec, hire)
	if err == nil {
		im, e := decodeImage(rc)
		rc.Close()
		if e == nil {
			if im.w < 2 || im.h < 2 {
				if len(cache) < imageCacheMax {
					cache[key] = nil // tiny spacer, not worth a line
				}
				return nil
			}
			if len(cache) < imageCacheMax {
				cache[key] = im
			}
			return &Line{Image: im}
		}
	}
	if len(cache) < imageCacheMax {
		cache[key] = nil
	}
	return &Line{Text: imagePlaceholder(src, rec, hire)}
}

// imagePlaceholder is shown when an <img> cannot be loaded (once per reader).
func imagePlaceholder(src, recindex, hirecindex string) string {
	if recindex != "" {
		return "[image recindex=" + recindex + "]"
	}
	if hirecindex != "" {
		return "[image hirecindex=" + hirecindex + "]"
	}
	if src != "" {
		return "[image: " + src + "]"
	}
	return "[image]"
}
