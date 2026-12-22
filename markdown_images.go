package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-sixel"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// imageConfig enables inline image rendering via the sixel protocol.
type imageConfig struct {
	baseDir   string // for resolving relative paths
	blocks    bool   // draw with half-block characters instead of sixel
	truecolor bool
	remote    bool // allow fetching http(s) images
	quiet     bool // no warnings on stderr (full-screen reader)
	inline    bool // sixel for the reader: emit tagged rows, not graphics
	graphics  []*graphic
	cellW     int // pixels per terminal cell
	cellH     int
	maxRows   int // never draw taller than this many rows
	payloads  []*renderedImage
	cache     map[string]*renderedImage
}

type renderedImage struct {
	lines  []string // half-block rendering (one string per terminal row)
	rows   int
	sixel  string
	err    error
	warned bool
	gfx    int // with inline: index+1 into imageConfig.graphics
}

// graphicMark tags a line as one row of an image: "\x00G<image>.<row>\x00".
const graphicMark = "\x00G"

// sixelSupported guesses from the environment whether the terminal can draw
// sixel graphics. Konsole gained sixel support in 22.04.
func sixelSupported() bool {
	if v, err := strconv.Atoi(os.Getenv("KONSOLE_VERSION")); err == nil && v >= 220400 {
		return true
	}
	term, prog := os.Getenv("TERM"), os.Getenv("TERM_PROGRAM")
	switch {
	case strings.Contains(term, "sixel"), strings.HasPrefix(term, "foot"),
		strings.HasPrefix(term, "mlterm"), strings.HasPrefix(term, "yaft"),
		prog == "WezTerm", prog == "iTerm.app", os.Getenv("WEZTERM_EXECUTABLE") != "":
		return true
	}
	return false
}

func (c *imageConfig) load(src string) (image.Image, error) {
	var data []byte
	switch {
	case strings.HasPrefix(src, "data:"):
		i := strings.IndexByte(src, ',')
		if i < 0 || !strings.Contains(src[:i], ";base64") {
			return nil, fmt.Errorf("unsupported data URI")
		}
		b, err := base64.StdEncoding.DecodeString(src[i+1:])
		if err != nil {
			return nil, err
		}
		data = b
	case strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://"):
		if !c.remote {
			return nil, fmt.Errorf("remote images disabled (use -remote)")
		}
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(src)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %s", resp.Status)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		if err != nil {
			return nil, err
		}
	default:
		p := src
		if u, err := url.PathUnescape(p); err == nil {
			p = u
		}
		p = strings.TrimPrefix(p, "file://")
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.baseDir, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		data = b
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// render loads, scales and sixel-encodes an image, memoised per source.
func (c *imageConfig) render(src string, cols int) *renderedImage {
	key := fmt.Sprintf("%d|%s", cols, src)
	if r, ok := c.cache[key]; ok {
		return r
	}
	r := &renderedImage{}
	c.cache[key] = r
	img, err := c.load(src)
	if err != nil {
		r.err = err
		return r
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		r.err = fmt.Errorf("empty image")
		return r
	}
	if c.inline {
		g := newGraphic(w, h, cols, c.maxRows, c.cellW, c.cellH, func() (image.Image, error) { return img, nil })
		c.graphics = append(c.graphics, g)
		r.gfx, r.rows = len(c.graphics), g.rows
		// Blocks over the same cells, shown while the reader is scrolling.
		r.lines = c.halfCells(img, g.cols, 2*g.rows)
		return r
	}
	if c.blocks {
		r.lines = c.halfBlocks(img, cols)
		return r
	}
	// Fit within the available width and height; never upscale.
	maxW, maxH := cols*c.cellW, c.maxRows*c.cellH
	scale := 1.0
	if float64(w) > float64(maxW) {
		scale = float64(maxW) / float64(w)
	}
	if float64(h)*scale > float64(maxH) {
		scale = float64(maxH) / float64(h)
	}
	if scale < 1 {
		nw, nh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
		img, h = dst, nh
	}
	var buf bytes.Buffer
	enc := sixel.NewEncoder(&buf)
	enc.Dither = true
	if err := enc.Encode(img); err != nil {
		r.err = err
		return r
	}
	r.sixel = buf.String()
	r.rows = (h + c.cellH - 1) / c.cellH
	return r
}

const imgMark = "\x00IMG"

// block returns the lines for an image occupying rows terminal rows. The first
// line holds a placeholder that Render later expands (once the final column is
// known) into: reserve rows, move back up, position, draw, restore cursor.
func (c *imageConfig) block(r *renderedImage) []string {
	if r.gfx > 0 {
		lines := make([]string, r.rows)
		for row := range lines {
			lines[row] = fmt.Sprintf("%s%d.%d\x00%s", graphicMark, r.gfx-1, row, r.lines[row])
		}
		return lines
	}
	if r.lines != nil {
		return append([]string(nil), r.lines...)
	}
	idx := len(c.payloads)
	c.payloads = append(c.payloads, r)
	lines := make([]string, r.rows)
	lines[0] = fmt.Sprintf("%s%d\x00", imgMark, idx)
	return lines
}

// expand replaces image placeholders in a rendered line.
func (c *imageConfig) expand(line string) string {
	i := strings.Index(line, imgMark)
	if i < 0 {
		return line
	}
	j := strings.IndexByte(line[i+len(imgMark):], 0)
	n, _ := strconv.Atoi(line[i+len(imgMark) : i+len(imgMark)+j])
	col := visibleWidth(line[:i])
	h := c.payloads[n].rows
	var sb strings.Builder
	sb.WriteString(line[:i])
	if h > 1 {
		sb.WriteString(strings.Repeat("\n", h-1))
		fmt.Fprintf(&sb, "\x1b[%dA", h-1)
	}
	fmt.Fprintf(&sb, "\x1b[%dG\x1b7%s\x1b8", col+1, c.payloads[n].sixel)
	return sb.String() + line[i+len(imgMark)+j+1:]
}

// halfBlocks draws img using "▀" cells: the foreground is the upper pixel and
// the background the lower one, giving two square pixels per character cell.
func (c *imageConfig) halfBlocks(img image.Image, cols int) []string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := 1.0
	if w > cols {
		scale = float64(cols) / float64(w)
	}
	if maxH := c.maxRows * 2; float64(h)*scale > float64(maxH) {
		scale = float64(maxH) / float64(h)
	}
	return c.halfCells(img, max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale)))
}

// halfCells draws img scaled to nw x nh pixels, one column and half a row each.
func (c *imageConfig) halfCells(img image.Image, nw, nh int) []string {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)

	code := func(fg bool, p color.NRGBA) string {
		base := 48
		if fg {
			base = 38
		}
		if c.truecolor {
			return fmt.Sprintf("\x1b[%d;2;%d;%d;%dm", base, p.R, p.G, p.B)
		}
		q := func(v uint8) int { return (int(v)*5 + 127) / 255 }
		return fmt.Sprintf("\x1b[%d;5;%dm", base, 16+36*q(p.R)+6*q(p.G)+q(p.B))
	}
	opaque := func(x, y int) (color.NRGBA, bool) {
		if y >= nh {
			return color.NRGBA{}, false
		}
		p := dst.NRGBAAt(x, y)
		return p, p.A >= 128
	}

	var lines []string
	for y := 0; y < nh; y += 2 {
		var sb strings.Builder
		for x := 0; x < nw; x++ {
			top, tok := opaque(x, y)
			bot, bok := opaque(x, y+1)
			switch {
			case tok && bok:
				sb.WriteString(code(true, top) + code(false, bot) + "▀")
			case tok:
				sb.WriteString("\x1b[49m" + code(true, top) + "▀")
			case bok:
				sb.WriteString("\x1b[49m" + code(true, bot) + "▄")
			default:
				sb.WriteString("\x1b[0m ")
			}
		}
		sb.WriteString("\x1b[0m")
		lines = append(lines, sb.String())
	}
	return lines
}
