package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

func enableRaw() (*syscall.Termios, error) {
	fd := int(os.Stdin.Fd())
	var old syscall.Termios
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), syscall.TCGETS, uintptr(unsafe.Pointer(&old)), 0, 0, 0)
	if errno != 0 {
		return nil, errno
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	_, _, errno = syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), syscall.TCSETS, uintptr(unsafe.Pointer(&raw)), 0, 0, 0)
	if errno != 0 {
		return nil, errno
	}
	return &old, nil
}

func restoreTerm(old *syscall.Termios) {
	if old == nil {
		return
	}
	fd := int(os.Stdin.Fd())
	syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), syscall.TCSETS, uintptr(unsafe.Pointer(old)), 0, 0, 0)
}

func inputReady(d time.Duration) bool {
	fd := int(os.Stdin.Fd())
	if fd >= 16*64 {
		return false
	}
	var set syscall.FdSet
	set.Bits[fd/64] |= 1 << uint(fd%64)
	tv := syscall.NsecToTimeval(int64(d))
	n, err := syscall.Select(fd+1, &set, nil, nil, &tv)
	return err == nil && n > 0
}

func readByte() (byte, error) {
	var b [1]byte
	n, err := os.Stdin.Read(b[:])
	if n == 0 {
		if err == nil {
			err = fmt.Errorf("stdin closed")
		}
		return 0, err
	}
	return b[0], nil
}

func readKey() (string, error) {
	b, err := readByte()
	if err != nil {
		return "", err
	}
	if b != 0x1b {
		return string(b), nil
	}
	if !inputReady(40 * time.Millisecond) {
		return "esc", nil
	}
	b2, err := readByte()
	if err != nil {
		return "", err
	}
	if b2 != '[' && b2 != 'O' {
		return "alt-" + string(b2), nil
	}
	b3, err := readByte()
	if err != nil {
		return "", err
	}
	key := map[byte]string{
		'A': "up", 'B': "down", 'C': "right", 'D': "left",
		'H': "home", 'F': "end",
		'5': "pgup", '6': "pgdn",
	}[b3]
	if key == "" {
		key = "unknown"
	}
	for inputReady(time.Millisecond) {
		readByte() // swallow modifier bytes
	}
	return key, nil
}

// prompt reads a line in raw mode with minimal line editing.
func prompt(label string) string {
	fmt.Fprint(os.Stdout, label)
	var b []byte
	for {
		c, err := readByte()
		if err != nil {
			return ""
		}
		if c == '\r' || c == '\n' {
			fmt.Fprint(os.Stdout, "\r\n")
			return string(b)
		}
		if c == 3 || c == 27 { // Ctrl-C / Esc
			fmt.Fprint(os.Stdout, "\r\n")
			return ""
		}
		if c == 127 || c == 8 {
			if len(b) > 0 {
				b = b[:len(b)-1]
				fmt.Fprint(os.Stdout, "\b \b")
			}
			continue
		}
		if c == 21 { // Ctrl-U
			for range b {
				fmt.Fprint(os.Stdout, "\b \b")
			}
			b = b[:0]
			continue
		}
		if c >= 32 {
			b = append(b, c)
			fmt.Fprint(os.Stdout, string(c))
		}
	}
}

func fit(s string, w int) string {
	if w < 1 {
		return ""
	}
	cw := 0
	var sb strings.Builder
	styled := false
	for i := 0; i < len(s); {
		if n := sgrLen(s, i); n > 0 {
			sb.WriteString(s[i : i+n])
			styled = true
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := runeWidth(r)
		if cw+rw > w {
			// The closing sequences are being cut off: supply them.
			if styled {
				sb.WriteString("\x1b]8;;\x1b\\" + sgrReset)
			}
			break
		}
		sb.WriteString(s[i : i+size])
		cw += rw
		i += size
	}
	return sb.String()
}

type UI struct {
	book    Book
	p       *Pager
	msg     string
	lastPat string
	fixW    int // -width / -height overrides; 0 follows the terminal
	fixH    int
	drawn   bool // the last frame had sixel graphics on it
}

// graphicsDelay is how long the keyboard must be quiet before images are drawn.
// It is longer than the interval of a repeating key, so that scrolling stays
// fast and does not flicker.
const graphicsDelay = 150 * time.Millisecond

// showGraphics paints the images of the frame just rendered, unless another
// key arrives first.
func (u *UI) showGraphics() {
	if len(u.p.gfx) == 0 || inputReady(graphicsDelay) {
		return
	}
	w, _ := u.size()
	out := u.drawGraphics(w, u.p.bodyHeight())
	// Encoding takes a moment: the view may be about to change.
	if out == "" || inputReady(0) {
		return
	}
	fmt.Fprint(os.Stdout, "\x1b[?2026h"+out+"\x1b[?2026l\x1b[0;0H")
	u.drawn = true
}

// drawGraphics returns the output that replaces the block images of the visible
// lines with sixel. An image cut off by an edge of the screen is cropped.
func (u *UI) drawGraphics(width, body int) string {
	var sb strings.Builder
	top := u.p.Cursor()
	for i := 0; i < body; {
		r, ok := u.p.gfx[top+i]
		if !ok {
			i++
			continue
		}
		n := 1
		for i+n < body {
			if next, ok := u.p.gfx[top+i+n]; !ok || next.g != r.g || next.row != r.row+n {
				break
			}
			n++
		}
		if r.col+r.g.cols <= width {
			if data := r.g.sixel(r.row, n); data != "" {
				// Body lines start on the second screen row. Blank the blocks
				// first, or they would show around and through the image.
				for row := range n {
					fmt.Fprintf(&sb, "\x1b[%d;%dH\x1b[%dX", i+2+row, r.col+1, r.g.cols)
				}
				fmt.Fprintf(&sb, "\x1b[%d;%dH%s", i+2, r.col+1, data)
			}
		}
		i += n
	}
	return sb.String()
}

func (u *UI) size() (int, int) {
	w, h := termSize()
	if u.fixW > 0 {
		w = u.fixW
	}
	if u.fixH > 0 {
		h = u.fixH
	}
	return w, h
}

func (u *UI) header(w int) string {
	b := u.book
	ch := u.p.Chapter()
	if m, ok := b.(*multiBook); ok {
		b, _ = m.at(ch)
		ch = u.p.Chapter()
	}
	title := fit(b.Title(), w/2)
	loc := fmt.Sprintf("%s  ch %d/%d", b.Format(), ch+1, u.book.ChapterCount())
	if b.Author() != "" {
		loc = fit(b.Author(), w/3) + "  " + loc
	}
	line := " " + title + " "
	if w-len([]rune(line))-len([]rune(loc)) > 0 {
		line += strings.Repeat(" ", w-len([]rune(line))-len([]rune(loc)))
	}
	return "\x1b[1;36m" + fit(line+loc, w) + "\x1b[0m"
}

func pageOfLine(line int) int {
	return line/gotoPageLines + 1
}

func (u *UI) status(w int) string {
	p := u.p
	known := p.lastLine() + 1
	pos := p.Cursor() + 1
	pct := ""
	if p.EOF() && known > 0 {
		pct = fmt.Sprintf(" %d%%", pos*100/known)
	}
	end := ""
	if p.EOF() && p.Cursor() >= p.lastLine()-p.bodyHeight()+1 {
		end = " [END]"
	}
	pages := "?"
	if p.EOF() {
		n := (known + gotoPageLines - 1) / gotoPageLines
		if n < 1 {
			n = 1
		}
		pages = strconv.Itoa(n)
	}
	s := fmt.Sprintf(" page %d/%s  ·  line %d/%s%s  ·  ch %d/%d  ·  %s%s",
		pageOfLine(p.Cursor()), pages, pos,
		map[bool]string{true: strconv.Itoa(known), false: "?"}[p.EOF()],
		pct, p.Chapter()+1, p.book.ChapterCount(), u.book.ChapterTitle(p.Chapter()), end)
	if u.msg != "" {
		s = " " + u.msg
	}
	return "\x1b[7m" + fit(s, w) + "\x1b[0m"
}

func (u *UI) render() {
	w, h := u.size()
	u.p.SetSize(w, h)
	var sb strings.Builder
	// Erasing a line does not reliably erase graphics, so clear the screen
	// when leaving a frame that had some. Synchronized output hides the flash
	// on terminals that know it.
	sb.WriteString("\x1b[?2026h")
	if u.drawn {
		sb.WriteString("\x1b[2J")
		u.drawn = false
	}
	sb.WriteString("\x1b[H\x1b[?25l\x1b[2K")
	sb.WriteString(u.header(w) + "\r\n")
	body := u.p.bodyHeight()
	for i := 0; i < body; i++ {
		s, err := u.p.lineAt(u.p.Cursor() + i)
		if err != nil {
			s = ""
		}
		// Clear first: ESC[2K erases the whole line, so using it after
		// writing the text would erase the text itself.
		sb.WriteString("\x1b[2K" + fit(s, w) + "\r\n")
	}
	sb.WriteString("\x1b[2K" + u.status(w) + "\r\n")
	help := " n/Space next · p prev · j/k line · ]/[ chapter · / search · t contents · g goto · ? help · q quit"
	sb.WriteString("\x1b[2K\x1b[90m" + fit(help, w) + "\x1b[0m")
	sb.WriteString("\x1b[?2026l")
	fmt.Fprint(os.Stdout, sb.String())

	// Keep the cursor hidden without scrolling the frame.
	fmt.Fprint(os.Stdout, "\x1b[0;0H")
}

func (u *UI) overlay(title string, lines []string) {
	w, h := u.size()
	var sb strings.Builder
	sb.WriteString("\x1b[H\x1b[2J\x1b[1;36m " + fit(title, w) + " \x1b[0m\r\n")
	for i, l := range lines {
		if i >= h-3 {
			break
		}
		sb.WriteString("\x1b[2K" + fit(l, w) + "\r\n")
	}
	sb.WriteString("\x1b[2K\x1b[90m any key to continue \x1b[0m")
	fmt.Fprint(os.Stdout, sb.String())
	fmt.Fprint(os.Stdout, "\x1b[0;0H")
	readKey()
}

func (u *UI) help() {
	u.overlay("help", []string{
		"  Space / n / PgDn   next page",
		"  p / PgUp           previous page",
		"  j / Down           scroll one line down",
		"  k / Up             scroll one line up",
		"  ] / [              next / previous chapter",
		"  at chapter end    forward keys continue into next chapter",
		"  at chapter start  backward keys return to previous chapter",
		"  g                  go to page (50 lines per page)",
		"  /                  search forward (crosses chapters)",
		"  t                  table of contents / discovered headings",
		"  r                  redraw",
		"  q / Ctrl-C         quit and save position",
		"",
		"  Content is decoded on demand: only a small window is held in RAM.",
	})
}

type tocEntry struct {
	ch, line int
	title    string
}

func (u *UI) contents() {
	var entries []tocEntry
	for i := 0; i < u.book.ChapterCount(); i++ {
		entries = append(entries, tocEntry{ch: i, line: 0, title: fmt.Sprintf("%d. %s", i+1, u.book.ChapterTitle(i))})
	}
	for _, m := range u.p.Marks() {
		entries = append(entries, tocEntry{ch: m.chapter, line: m.line, title: fmt.Sprintf("  %s  (line %d)", m.title, m.line+1)})
	}
	lines := make([]string, 0, len(entries))
	for i, e := range entries {
		lines = append(lines, fmt.Sprintf("%4d  %s", i+1, e.title))
	}
	u.overlay("contents  (type a number, Enter to jump)", lines)
	ans := prompt("jump to> ")
	n, err := strconv.Atoi(strings.TrimSpace(ans))
	if err == nil && n >= 1 && n <= len(entries) {
		e := entries[n-1]
		u.p.SetChapter(e.ch)
		u.p.Goto(e.line)
		u.msg = fmt.Sprintf("jumped to %s", e.title)
	}
}

func (u *UI) search() {
	pat := prompt("/")
	if strings.TrimSpace(pat) == "" {
		pat = u.lastPat
	}
	if pat == "" {
		return
	}
	u.lastPat = pat
	origCh, origLine := u.p.Chapter(), u.p.Cursor()
	ch, line, ok := u.p.Find(pat, origLine+1)
	if !ok {
		u.p.SetChapter(origCh)
		u.p.Goto(origLine)
		u.msg = "not found: " + pat
		return
	}
	if u.p.Chapter() != ch {
		u.p.SetChapter(ch)
	}
	u.p.Goto(line)
	u.msg = fmt.Sprintf("found at line %d", line+1)
}

// A page is defined as a fixed 50 decoded lines for the goto command.
const gotoPageLines = 50

func pageStartLine(page int) int {
	if page < 1 {
		return 0
	}
	return (page - 1) * gotoPageLines
}

func (u *UI) goTo() {
	ans := strings.TrimSpace(prompt("page> "))
	if ans == "" {
		return
	}
	v, err := strconv.Atoi(ans)
	if err != nil || v < 1 {
		u.msg = "bad page number"
		return
	}
	line := pageStartLine(v)
	u.p.Goto(line)
	u.msg = fmt.Sprintf("page %d (line %d)", v, line+1)
}

// nextChapterAtEnd continues into the next chapter when a forward key cannot
// move any further in the current one. Chapternless books are left alone.
func (u *UI) nextChapterAtEnd(atEnd bool) {
	if !atEnd || u.p.Chapter()+1 >= u.book.ChapterCount() {
		return
	}
	u.p.SetChapter(u.p.Chapter() + 1)
	u.msg = u.book.ChapterTitle(u.p.Chapter())
}

// prevChapterAtStart is the mirror of nextChapterAtEnd: a backward key that
// cannot move further lands at the end of the previous chapter.
func (u *UI) prevChapterAtStart(atStart bool) {
	if !atStart || u.p.Chapter() <= 0 {
		return
	}
	u.p.SetChapter(u.p.Chapter() - 1)
	u.p.GotoEnd()
	u.msg = u.book.ChapterTitle(u.p.Chapter())
}

func (u *UI) Loop() {
	for {
		u.render()
		u.showGraphics()
		key, err := readKey()
		if err != nil {
			return
		}
		u.msg = ""
		switch key {
		case "q", "\x03":
			return
		case "n", " ", "\r", "\n", "pgdn", "right":
			atEnd := u.p.AtEnd()
			u.p.NextPage()
			u.nextChapterAtEnd(atEnd)
		case "p", "pgup", "left":
			atStart := u.p.AtStart()
			u.p.PrevPage()
			u.prevChapterAtStart(atStart)
		case "j", "down":
			atEnd := u.p.AtEnd()
			u.p.Scroll(1)
			u.nextChapterAtEnd(atEnd)
		case "k", "up":
			atStart := u.p.AtStart()
			u.p.Scroll(-1)
			u.prevChapterAtStart(atStart)
		case "]":
			u.p.SetChapter(u.p.Chapter() + 1)
			u.msg = u.book.ChapterTitle(u.p.Chapter())
		case "[":
			u.p.SetChapter(u.p.Chapter() - 1)
			u.msg = u.book.ChapterTitle(u.p.Chapter())
		case "/":
			u.search()
		case "t":
			u.contents()
		case "g":
			u.goTo()
		case "?", "h":
			u.help()
		case "r":
		default:
		}
	}
}

type savedPos struct {
	Chapter int   `json:"chapter"`
	Line    int   `json:"line"`
	At      int64 `json:"at"`
}

func configPath(app string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, app, "positions.json")
}

func positionsFile() string { return configPath("termreader") }

// loadPositions falls back to ebookterm's file so saved places carry over.
func loadPositions() map[string]savedPos {
	out := make(map[string]savedPos)
	b, err := os.ReadFile(positionsFile())
	if os.IsNotExist(err) {
		b, err = os.ReadFile(configPath("ebookterm"))
	}
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func savePositions(m map[string]savedPos) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	p := positionsFile()
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	_ = os.WriteFile(p, b, 0644)
}
