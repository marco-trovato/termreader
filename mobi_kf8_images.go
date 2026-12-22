package main

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// KF8 markup names an image as "kindle:embed:XXXX?mime=image/jpg", where XXXX
// is the base-32 number, counted from 1, of a resource record. Covers are
// sometimes wrapped in an SVG flow ("kindle:flow:XXXX?mime=image/svg+xml").
var kindleEmbed = regexp.MustCompile(`kindle:embed:([0-9A-Va-v]+)`)

// openKF8Image returns the image record named by src. firstImage is the record
// number from the file's first header: in hybrid files the images belong to
// that part, not to the KF8 one.
func openKF8Image(pdb *pdbFile, firstImage int, src string) (io.ReadCloser, error) {
	m := kindleEmbed.FindStringSubmatch(src)
	if m == nil || firstImage <= 0 {
		return nil, fmt.Errorf("no image record: %s", src)
	}
	n, err := strconv.ParseUint(m[1], 32, 31)
	if err != nil || n == 0 || n > uint64(pdb.count()) {
		return nil, fmt.Errorf("bad image number: %s", src)
	}
	b, err := pdb.read(firstImage + int(n) - 1)
	if err != nil || !isImageBytes(b) {
		return nil, fmt.Errorf("not an image record: %s", src)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// embedSource resolves an SVG flow to the image reference inside it, using
// load to read the flow. Other sources are returned unchanged.
func embedSource(src string, load func(chapter int, href string) ([]byte, error)) string {
	if !strings.HasPrefix(src, "kindle:flow:") {
		return src
	}
	svg, err := load(0, src)
	if err != nil {
		return src
	}
	return string(kindleEmbed.Find(svg))
}
