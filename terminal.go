package main

import (
	"os"
	"regexp"
	"strings"

	"github.com/mattn/go-runewidth"
	"golang.org/x/sys/unix"
)

// winsize asks the terminal on stdout for its size; ok is false without one.
func winsize() (ws unix.Winsize, ok bool) {
	p, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return unix.Winsize{}, false
	}
	return *p, true
}

// termSize returns columns and rows, assuming 80x24 when unknown.
func termSize() (int, int) {
	ws, ok := winsize()
	if !ok || ws.Col == 0 || ws.Row == 0 {
		return 80, 24
	}
	return int(ws.Col), int(ws.Row)
}

// termMetrics returns cell size in pixels and the row count of stdout.
func termMetrics() (cellW, cellH, rows int) {
	cellW, cellH, rows = 9, 18, 24
	ws, ok := winsize()
	if !ok {
		return
	}
	if ws.Row > 0 {
		rows = int(ws.Row)
	}
	if ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 && ws.Ypixel > 0 {
		cellW, cellH = int(ws.Xpixel)/int(ws.Col), int(ws.Ypixel)/int(ws.Row)
	}
	return
}

// cellSizeKnown reports whether the terminal says how big its cells are.
func cellSizeKnown() bool {
	ws, ok := winsize()
	return ok && ws.Col > 0 && ws.Row > 0 && ws.Xpixel >= ws.Col && ws.Ypixel >= ws.Row
}

func isTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
	return err == nil
}

// truecolorSupported guesses from the environment whether the terminal shows
// 24-bit colour.
func truecolorSupported() bool {
	ct := strings.ToLower(os.Getenv("COLORTERM"))
	if strings.Contains(ct, "truecolor") || strings.Contains(ct, "24bit") {
		return true
	}
	term := os.Getenv("TERM")
	return os.Getenv("KONSOLE_VERSION") != "" || os.Getenv("WT_SESSION") != "" ||
		strings.Contains(term, "direct") || strings.HasPrefix(term, "kitty")
}

// ansiRe matches CSI sequences (colours, cursor moves) and OSC 8 hyperlinks.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]|\x1b\]8;[^\x1b\a]*(?:\x1b\\|\a)`)

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	return ansiRe.ReplaceAllString(s, "")
}

// visibleWidth is the number of terminal cells s occupies.
func visibleWidth(s string) int { return runewidth.StringWidth(stripANSI(s)) }
