package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Line is one logical text line. Heading is 0 for normal text and 1..6 when
// the line came from an <h1>..<h6> element (used as a chapter mark).
type Line struct {
	Text    string
	Heading int
	Image   *terminalImage // non-nil when this line holds an image
	Pre     bool           // already laid out: the pager must not re-wrap it
	Gfx     *graphic       // with Pre: Text holds, in blocks, row GfxRow of this image
	GfxRow  int
	GfxCol  int // screen column where the image starts
}

// LineReader is a lazy, forward-only stream of lines. Nothing is kept in
// memory except the current line and the buffers of the underlying decoder.
type LineReader interface {
	Next() (Line, error)
	Close() error
}

// Book is the minimal view the UI needs. Opening a chapter never loads the
// whole chapter: it only positions the underlying stream at its start.
type Book interface {
	Title() string
	Author() string
	Format() string
	ChapterCount() int
	ChapterTitle(i int) string
	OpenChapter(i int) (LineReader, error)
	Close() error
}

// sizedBook is implemented by books that lay out their own lines and so need
// the screen size before a chapter is opened.
type sizedBook interface{ SetSize(width, height int) }

// outlineBook is implemented by books whose headings are all known as soon as
// a chapter is laid out, rather than discovered while reading.
type outlineBook interface{ Outline(chapter int) []Line }

var errUnsupported = errors.New("unsupported or encrypted book")

// sniffLen is how much of a file is examined to tell text from binary data.
const sniffLen = 8192

// Open picks a reader from the file's content: EPUB and MOBI by signature,
// and any other text file as Markdown.
func Open(path string) (Book, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	magic := make([]byte, sniffLen)
	n, err := io.ReadFull(f, magic)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	magic = magic[:n]

	// ZIP (EPUB) starts with the local-file-header signature.
	if n >= 4 && string(magic[:4]) == "PK\x03\x04" {
		return openEPUB(path)
	}
	// Palm database: type at offset 60, creator at 64.
	if n >= 78 {
		t, c := string(magic[60:64]), string(magic[64:68])
		if (t == "BOOK" || t == "TEXt") && (c == "MOBI" || c == "REAd") {
			return openMOBI(path)
		}
	}
	if bytes.IndexByte(magic, 0) >= 0 {
		return nil, fmt.Errorf("%s: %w: not EPUB, MOBI/PalmDOC or Markdown/text", path, errUnsupported)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return newMarkdownBook(filepath.Base(path), filepath.Dir(path), data), nil
}

type errorLines struct {
	msg  string
	done bool
}

func newErrorLines(msg string) *errorLines { return &errorLines{msg: msg} }
func (e *errorLines) Next() (Line, error) {
	if e.done {
		return Line{}, io.EOF
	}
	e.done = true
	return Line{Text: "[error: " + e.msg + "]"}, nil
}
func (e *errorLines) Close() error { return nil }
