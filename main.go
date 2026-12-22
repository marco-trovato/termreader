// termreader reads EPUB, MOBI, KF8/AZW3, PalmDOC and Markdown files in the
// terminal, either full screen or printed to standard output.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type options struct {
	width, height int
	chapter       int
	resume        bool
	pager         bool
	color         bool
	forceStyle    bool   // -color always was given: style books even when piped
	images        string // auto, sixel, blocks or never
	remote        bool
}

func main() {
	var o options
	flag.IntVar(&o.width, "width", 0, "wrap width (default: terminal width, or $COLUMNS / 80 when printing)")
	flag.IntVar(&o.width, "w", 0, "shorthand for -width")
	flag.IntVar(&o.height, "height", 0, "override terminal height")
	flag.BoolVar(&o.resume, "resume", false, "save and restore reading position (off by default)")
	dump := flag.Bool("dump", false, "print to stdout instead of opening the reader")
	flag.IntVar(&o.chapter, "chapter", -1, "chapter to print (0-based; default: all chapters)")
	noImages := flag.Bool("no-images", false, "same as -images never")
	flag.StringVar(&o.images, "images", "auto", "images: auto (sixel if the terminal supports it, else blocks), sixel, blocks, never")
	colorFlag := flag.String("color", "always", "colour output: always, auto (only on a terminal), never; NO_COLOR is honoured unless -color is given")
	flag.BoolVar(&o.remote, "remote", false, "fetch http(s) images in Markdown")
	flag.BoolVar(&o.pager, "pager", false, "print through a pager ($PAGER, default `less -RFX`)")
	flag.BoolVar(&o.pager, "p", false, "shorthand for -pager")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: termreader [flags] FILE...   (EPUB, MOBI, AZW3, PalmDOC, Markdown, text)\n"+
			"       cat README.md | termreader [flags]")
		flag.PrintDefaults()
	}
	flag.Parse()

	explicit := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	outTTY := isTerminal(os.Stdout.Fd())
	_, noColor := os.LookupEnv("NO_COLOR")
	switch *colorFlag {
	case "always":
		o.color = explicit["color"] || !noColor
		o.forceStyle = explicit["color"]
	case "auto":
		o.color = outTTY && !noColor && os.Getenv("TERM") != "dumb"
	case "never":
	default:
		usageError("invalid -color value: " + *colorFlag)
	}
	switch o.images {
	case "auto", "sixel", "blocks", "never":
	case "always": // historical alias
		o.images = "sixel"
	default:
		usageError("invalid -images value: " + o.images)
	}
	if *noImages {
		o.images = "never"
	}

	imageColorMode = detectColorMode()
	if !o.color {
		imageColorMode = colorNone
	}
	imagesEnabled = o.images != "never"
	mdOptions = markdownOptions{color: o.color, images: imagesEnabled, remote: o.remote}

	inputs := flag.Args()
	if len(inputs) == 0 {
		if isTerminal(os.Stdin.Fd()) {
			flag.Usage()
			os.Exit(2)
		}
		inputs = []string{"-"}
	}

	// Sixel needs colour, and either a terminal known to support it or
	// -images sixel.
	sixelOK := o.color && (o.images == "sixel" || o.images == "auto" && sixelSupported())
	keepOriginals = sixelOK

	if *dump || o.pager || !outTTY {
		os.Exit(printAll(inputs, o, outTTY))
	}
	// The reader has to know the cell size to keep images out of the text.
	readerSixel = sixelOK && (o.images == "sixel" || cellSizeKnown())
	os.Exit(read(inputs, o))
}

func usageError(msg string) {
	fmt.Fprintln(os.Stderr, "termreader:", msg)
	os.Exit(2)
}

func report(err error) {
	fmt.Fprintln(os.Stderr, "termreader:", err)
}

// openInput opens a file, or reads standard input as Markdown for "-".
func openInput(name string) (Book, error) {
	if name == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, err
		}
		return newMarkdownBook("stdin", ".", data), nil
	}
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	return Open(path)
}

// read runs the full-screen reader and returns the exit status.
func read(inputs []string, o options) int {
	var books []Book
	var failed []error
	var key []string // identifies this set of files for -resume
	for _, name := range inputs {
		b, err := openInput(name)
		if err != nil {
			report(err)
			failed = append(failed, err)
			continue
		}
		books = append(books, b)
		if name == "-" {
			o.resume = false // nothing to come back to
		} else if path, err := filepath.Abs(name); err == nil {
			key = append(key, path)
		}
	}
	if len(books) == 0 {
		return 1
	}
	var book Book = books[0]
	if len(books) > 1 {
		book = &multiBook{books}
	}
	defer book.Close()

	// Keys come from the terminal even when the document came from a pipe.
	if !isTerminal(os.Stdin.Fd()) {
		tty, err := os.Open("/dev/tty")
		if err != nil {
			report(fmt.Errorf("no terminal for keyboard input (use -dump): %w", err))
			return 1
		}
		os.Stdin = tty
	}

	ui := &UI{book: book}
	if o.width > 20 {
		ui.fixW = o.width
	}
	if o.height > 6 {
		ui.fixH = o.height
	}
	w, h := ui.size()
	p := newPager(book, w, h)
	ui.p = p

	var positions map[string]savedPos
	id := strings.Join(key, "\n")
	if o.resume {
		positions = loadPositions()
		if pos, ok := positions[id]; ok && pos.Chapter >= 0 && pos.Chapter < book.ChapterCount() {
			p.SetChapter(pos.Chapter)
			p.Goto(pos.Line)
		}
	}

	old, _ := enableRaw()
	fmt.Fprint(os.Stdout, "\x1b[?25l")
	ui.Loop()
	fmt.Fprint(os.Stdout, "\x1b[?25h\x1b[0m\x1b[H\x1b[2J")
	restoreTerm(old)

	if o.resume {
		positions[id] = savedPos{Chapter: p.Chapter(), Line: p.Cursor(), At: time.Now().Unix()}
		savePositions(positions)
	}
	for _, err := range failed {
		report(err)
	}
	if len(failed) > 0 {
		return 1
	}
	return 0
}

// printAll writes every input to stdout, or to a pager, and returns the exit
// status.
func printAll(inputs []string, o options, outTTY bool) int {
	// Take a closed pipe as a write error, so that books still get closed
	// (and temporary files removed).
	signal.Ignore(syscall.SIGPIPE)

	paging := o.pager && outTTY
	var dst io.Writer = os.Stdout
	var spool *os.File // pager input, kept on disk so big books stay off the heap
	if paging {
		f, err := os.CreateTemp("", "termreader-pager-*")
		if err != nil {
			report(err)
			return 1
		}
		defer os.Remove(f.Name())
		defer f.Close()
		spool, dst = f, f
	}
	out := bufio.NewWriterSize(dst, 64*1024)

	md := markdownPrinter(o, outTTY, paging)
	status := 0
	for i, name := range inputs {
		book, err := openInput(name)
		if err != nil {
			report(err)
			status = 1
			continue
		}
		if i > 0 {
			fmt.Fprintln(out)
		}
		if m, ok := book.(*markdownBook); ok {
			if o.chapter > 0 {
				report(fmt.Errorf("chapter %d out of range", o.chapter+1))
				status = 1
			} else {
				_, err = out.WriteString(md(m))
			}
		} else {
			// Pagers can't show sixel; piped output only gets it on request.
			sixel := keepOriginals && !paging && (outTTY || o.images == "sixel")
			err = printBook(book, out, o, paging || outTTY, sixel)
		}
		book.Close()
		if err == nil {
			err = out.Flush()
		}
		if err != nil {
			if !isBrokenPipe(err) {
				report(err)
			}
			return 1
		}
	}

	if paging {
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			report(err)
			return 1
		}
		if !runPager(spool) {
			spool.Seek(0, io.SeekStart)
			if _, err := io.Copy(os.Stdout, spool); err != nil {
				return 1
			}
		}
	}
	return status
}

func printBook(book Book, out *bufio.Writer, o options, colorOK, sixel bool) error {
	w, h := 80, 24
	if o.width > 20 {
		w = o.width
	}
	if o.height > 6 {
		h = o.height
	}
	mode := colorNone
	if colorOK {
		mode = imageColorMode
	}
	styled := o.color && (colorOK || o.forceStyle)
	if sixel {
		cols, rows := termSize()
		if o.width > 20 {
			cols = o.width
		}
		if o.height > 6 {
			rows = o.height
		}
		cellW, cellH, _ := termMetrics()
		draw := func(im *terminalImage) string {
			if g := im.graphic(cols, rows-2, cellW, cellH); g != nil {
				return g.printed()
			}
			return ""
		}
		return dumpChapters(book, out, o.chapter, w, h, mode, styled, draw)
	}
	return dumpChapters(book, out, o.chapter, w, h, mode, styled, nil)
}

// markdownPrinter returns the renderer used for printed Markdown, where sixel
// graphics are possible.
func markdownPrinter(o options, outTTY, paging bool) func(*markdownBook) string {
	w := o.width
	if w <= 0 {
		if outTTY {
			if ws, ok := winsize(); ok {
				w = int(ws.Col)
			}
		}
		if w <= 0 {
			if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 0 {
				w = c
			} else {
				w = 80
			}
		}
	}

	// Pagers can't display sixel graphics, so when paging (or when the terminal
	// lacks sixel) images are drawn with coloured half-block characters instead.
	mode := o.images
	if mode == "auto" {
		if outTTY && !paging && sixelSupported() {
			mode = "sixel"
		} else {
			mode = "blocks"
		}
	}
	if mode == "blocks" && !o.color {
		mode = "never" // half-blocks need colour
	}
	var cfg *imageConfig
	if mode != "never" {
		cfg = &imageConfig{remote: o.remote, cache: map[string]*renderedImage{}, blocks: mode == "blocks", truecolor: truecolorSupported()}
		var rows int
		cfg.cellW, cfg.cellH, rows = termMetrics()
		if o.height > 6 {
			rows = o.height
		}
		cfg.maxRows = max(4, rows-2)
	}
	return func(m *markdownBook) string {
		if cfg != nil {
			cfg.baseDir = m.dir
		}
		return Render(m.src, w, o.color, cfg)
	}
}

// runPager feeds in to $PAGER (default "less -RFX") and reports whether it ran.
func runPager(in *os.File) bool {
	cmdline := os.Getenv("PAGER")
	if strings.TrimSpace(cmdline) == "" {
		cmdline = "less -RFX"
	}
	cmd := exec.Command("sh", "-c", cmdline)
	cmd.Stdin = in
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// Make plain `less` pass colour escapes through.
	cmd.Env = append(os.Environ(), "LESS="+os.Getenv("LESS")+" -R")
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() != 126 && ee.ExitCode() != 127 {
			return true // pager ran and exited non-zero (e.g. interrupted); don't print twice
		}
		return false // pager missing or not executable; fall back to plain output
	}
	return true
}

func isBrokenPipe(err error) bool { return errors.Is(err, syscall.EPIPE) }

// dumpChapters streams the selected chapter, or every chapter when only < 0.
func dumpChapters(book Book, out *bufio.Writer, only, w, h int, mode colorMode, styled bool, draw func(*terminalImage) string) error {
	if only >= book.ChapterCount() {
		return fmt.Errorf("chapter %d out of range", only+1)
	}
	maxRows := max(1, h-3)
	first := true
	for ch := 0; ch < book.ChapterCount(); ch++ {
		if only >= 0 && ch != only {
			continue
		}
		r, err := book.OpenChapter(ch)
		if err != nil {
			return err
		}
		if !first && only < 0 {
			fmt.Fprintln(out) // blank line between chapters
		}
		first = false
		for {
			line, err := r.Next()
			if err != nil {
				break
			}
			if line.Image != nil {
				if draw != nil {
					if s := draw(line.Image); s != "" {
						out.WriteString(s)
						continue
					}
				}
				for _, s := range line.Image.lines(w, maxRows, mode) {
					fmt.Fprintln(out, s)
				}
				continue
			}
			text := line.Text
			if !styled {
				text = stripANSI(text)
			}
			// bufio errors are sticky: stop early once the output is gone.
			if _, err := fmt.Fprintln(out, text); err != nil {
				r.Close()
				return err
			}
		}
		r.Close()
	}
	return nil
}
