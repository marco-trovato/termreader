//go:build cgo

package main

/*
#cgo CFLAGS: -I${SRCDIR}/third_party/libmobi/root/usr/include
#cgo LDFLAGS: ${SRCDIR}/third_party/libmobi/root/usr/lib/x86_64-linux-gnu/libmobi.a -lz -lxml2 -lm
#include <mobi.h>
#include <stdio.h>
#include <stdlib.h>

// Dump the decompressed raw markup of a HUFF/CDIC MOBI into a temporary file.
// libmobi writes record by record, so the uncompressed text is never held in
// one memory buffer. Metadata strings are returned to Go for freeing.
static int huff_dump(const char *in, const char *out, char **title, char **author, int *encoding) {
    *title = NULL;
    *author = NULL;
    *encoding = 1252;
    MOBIData *m = mobi_init();
    if (!m) return -1;
    if (mobi_load_filename(m, in) != MOBI_SUCCESS) {
        mobi_free(m);
        return -2;
    }
    if (mobi_is_encrypted(m)) {
        mobi_free(m);
        return -3;
    }
    MOBI_RET ret = mobi_is_kf8(m) ? mobi_parse_kf8(m) : mobi_parse_kf7(m);
    if (ret != MOBI_SUCCESS) {
        mobi_free(m);
        return -4;
    }
    FILE *f = fopen(out, "wb");
    if (!f) {
        mobi_free(m);
        return -5;
    }
    ret = mobi_dump_rawml(m, f);
    fclose(f);
    if (ret != MOBI_SUCCESS) {
        mobi_free(m);
        return -6;
    }
    *title = mobi_meta_get_title(m);
    *author = mobi_meta_get_author(m);
    if (m->mh && m->mh->text_encoding) *encoding = (int)*m->mh->text_encoding;
    mobi_free(m); // release all PDB records before returning to Go
    return 0;
}
*/
import "C"

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// huffBook reads the decompressed markup from a temporary file. The file is
// opened afresh for every chapter, so the reader stays lazy after the one
// initial decoding pass.
type huffBook struct {
	title     string
	author    string
	tmpPath   string
	encoding  uint32
	imageBase int
	pdb       *pdbFile // original records, for <img recindex="...">
	flows     [][2]uint64
}

func openHUFFCDIC(path string, flows [][2]uint64) (Book, error) {
	tmp, err := os.CreateTemp("", "termreader-huff-*.html")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	tmp.Close()

	in := C.CString(path)
	out := C.CString(tmpPath)
	defer C.free(unsafe.Pointer(in))
	defer C.free(unsafe.Pointer(out))
	var ctitle, cauthor *C.char
	var cenc C.int
	rc := C.huff_dump(in, out, &ctitle, &cauthor, &cenc)
	b := &huffBook{flows: flows, tmpPath: tmpPath, encoding: uint32(cenc)}
	if ctitle != nil {
		b.title = C.GoString(ctitle)
		C.free(unsafe.Pointer(ctitle))
	}
	if cauthor != nil {
		b.author = C.GoString(cauthor)
		C.free(unsafe.Pointer(cauthor))
	}
	if rc != 0 {
		os.Remove(tmpPath)
		return nil, fmt.Errorf("%s: libmobi could not decode HUFF/CDIC book (error %d)", path, int(rc))
	}
	// The dumped markup references images by PDB record index; keep a second
	// handle on the original file so those records remain available lazily.
	pf, e := os.Open(path)
	if e != nil {
		os.Remove(tmpPath)
		return nil, e
	}
	pdb, e := openPDB(pf)
	if e != nil {
		pf.Close()
		os.Remove(tmpPath)
		return nil, e
	}
	b.pdb = pdb
	if r0, e := pdb.read(0); e == nil {
		b.imageBase = firstImageRecord(r0, pdb.count())
	}
	if b.title == "" {
		b.title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return b, nil
}

func (b *huffBook) Title() string     { return b.title }
func (b *huffBook) Author() string    { return b.author }
func (b *huffBook) Format() string    { return "MOBI/HUFF" }
func (b *huffBook) ChapterCount() int { return 1 }
func (b *huffBook) ChapterTitle(i int) string {
	if i == 0 {
		return "Book"
	}
	return ""
}

func (b *huffBook) OpenChapter(i int) (LineReader, error) {
	if i != 0 {
		return nil, fmt.Errorf("chapter %d out of range", i+1)
	}
	f, err := os.Open(b.tmpPath)
	if err != nil {
		return newErrorLines(err.Error()), nil
	}
	// libmobi emits the book's original encoding, usually CP1252.
	var src io.Reader = f
	if len(b.flows) > 0 && b.flows[0][1] > 0 {
		// Stop at the end of the text: the CSS flows follow it.
		src = io.NewSectionReader(f, int64(b.flows[0][0]), int64(b.flows[0][1]))
	}
	src = newCharsetReader(src, b.encoding)
	hl := newHTMLLines(bufio.NewReaderSize(src, 16*1024), f)
	hl.images, hl.chapter, hl.styles = b, i, b
	return hl, nil
}

func (b *huffBook) OpenImage(chapter int, src, recindex, hirecindex string) (io.ReadCloser, error) {
	if b.pdb == nil {
		return nil, fmt.Errorf("no image records available")
	}
	if strings.HasPrefix(src, "kindle:") {
		// imageBase already comes from the file's first header.
		return openKF8Image(b.pdb, b.imageBase, embedSource(src, b.Stylesheet))
	}
	return openPDBImage(b.pdb, b.imageBase, recindex, hirecindex)
}

// Stylesheet reads a CSS flow out of the decoded file.
func (b *huffBook) Stylesheet(chapter int, href string) ([]byte, error) {
	start, size, ok := flowRange(b.flows, href)
	if !ok {
		return nil, fmt.Errorf("no such stylesheet: %s", href)
	}
	f, err := os.Open(b.tmpPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	section := io.NewSectionReader(f, int64(start), int64(size))
	return io.ReadAll(newCharsetReader(section, b.encoding))
}

func (b *huffBook) Close() error {
	_ = os.Remove(b.tmpPath)
	if b.pdb != nil {
		return b.pdb.f.Close()
	}
	return nil
}

var _ io.Closer = (*huffBook)(nil)
