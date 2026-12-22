package main

import (
	"encoding/binary"
	"io"
	"strings"
	"testing"
)

// chunkReader returns data in fixed-size chunks so read-boundary bugs are
// reproducible deterministically.
type chunkReader struct {
	data []byte
	n    int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := c.n
	if n > len(c.data) {
		n = len(c.data)
	}
	if n > len(p) {
		n = len(p)
	}
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

func readAllRepair(t *testing.T, data []byte, chunk int) string {
	t.Helper()
	r := &utf8RepairReader{r: &chunkReader{data: data, n: chunk}, in: make([]byte, 8)}
	var out []byte
	buf := make([]byte, 7) // deliberately smaller than the reader's input buffer
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if err == io.EOF {
			return string(out)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A multi-byte rune split across reads must survive intact. The Oxford
// dictionary's IPA "ˈbjuːtɪfl" used to turn into "ˈbjuË<U+0090>tɪfl",
// and U+0090 made terminals swallow the rest of the output.
func TestUTF8RepairReadBoundary(t *testing.T) {
	want := "aːb€世z🚀" // includes 2-, 3- and 4-byte runes
	data := []byte(want)
	for chunk := 1; chunk <= len(data); chunk++ {
		if got := readAllRepair(t, data, chunk); got != want {
			t.Fatalf("chunk %d: got %q (% x), want %q", chunk, got, got, want)
		}
	}
}

// Undefined CP1252 bytes must never become C1 controls: terminals interpret
// U+0090 as DCS and hide everything up to the next string terminator.
func TestCP1252UndefinedBytes(t *testing.T) {
	for _, b := range []byte{0x81, 0x8d, 0x8f, 0x90, 0x9d} {
		if got := cp1252Rune(b); got != '\ufffd' {
			t.Fatalf("byte %#02x mapped to %U, want U+FFFD", b, got)
		}
		if got := decodeText([]byte{b}, 1252); got != "\ufffd" {
			t.Fatalf("decodeText(%#02x) = %q, want U+FFFD", b, got)
		}
		if got := readAllRepair(t, []byte{b}, 1); got != "\ufffd" {
			t.Fatalf("repair byte %#02x = %q, want U+FFFD", b, got)
		}
	}
	if got := cp1252Rune(0xcb); got != 'Ë' {
		t.Fatalf("byte 0xcb mapped to %U, want Ë", got)
	}
}

// A stray high byte with no valid continuation is still repaired.
func TestUTF8RepairStrayByte(t *testing.T) {
	if got := readAllRepair(t, []byte("a\xcbb"), 3); got != "aËb" {
		t.Fatalf("got %q, want %q", got, "aËb")
	}
}

func TestTrimTrailing(t *testing.T) {
	// Text, one split-character byte group, then a 3-byte indexing entry.
	rec := []byte{'h', 'i', 0xAA, 0xBB, 0x02, 'x', 'y', 0x83}
	if got := trimTrailing(rec, 3); string(got) != "hi" {
		t.Fatalf("trimmed = %q", got)
	}
	if got := trimTrailing(rec, 0); len(got) != len(rec) {
		t.Fatalf("no flags must keep everything: %q", got)
	}
}

func TestLargeTextRecords(t *testing.T) {
	text := []byte("<p>" + strings.Repeat("word ", 1600) + "THE-END</p>")
	r0 := mobiRecord0(t, uint64(len(text)), 1, 6, false)
	binary.BigEndian.PutUint16(r0[10:12], 8192)
	path := writePDB(t, t.TempDir(), "big.mobi", buildPDB(t, [][]byte{r0, palmCompressLiteral(text)}, "BOOK", "MOBI"))
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(strings.Join(mapLines(collect(r)), "\n")); !strings.HasSuffix(got, "THE-END") {
		t.Fatalf("record was cut short: ...%q", got[max(0, len(got)-40):])
	}
}
