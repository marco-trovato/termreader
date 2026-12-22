//go:build cgo

package main

import (
	"slices"
	"strings"
	"testing"
)

func TestHUFFCDIC(t *testing.T) {
	b, err := Open("testdata/sample-huffdic.mobi")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Format() != "MOBI/HUFF" || b.Title() != "Libmobi" {
		t.Fatalf("metadata: %s %q", b.Format(), b.Title())
	}
	r, err := b.OpenChapter(0)
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(r)
	if !slices.ContainsFunc(lines, func(l Line) bool { return l.Image != nil }) {
		t.Fatal("the book's KF8 image was not loaded")
	}
	joined := strings.Join(mapLines(lines), "\n")
	if !strings.Contains(joined, "This is a sample for testing libmobi project") {
		t.Fatalf("unexpected decoded text: %.200q", joined)
	}
}
