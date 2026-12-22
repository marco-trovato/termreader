//go:build !cgo

package main

import "fmt"

func openHUFFCDIC(path string, _ [][2]uint64) (Book, error) {
	return nil, fmt.Errorf("%s: HUFF/CDIC support requires a cgo build (CGO_ENABLED=1)", path)
}
