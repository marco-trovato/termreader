package main

import (
	"errors"
	"fmt"
)

// multiBook reads several files as one book, chapter after chapter.
type multiBook struct{ books []Book }

// at maps a combined chapter number to its book and chapter within it.
func (m *multiBook) at(ch int) (Book, int) {
	for _, b := range m.books {
		if ch < b.ChapterCount() {
			return b, ch
		}
		ch -= b.ChapterCount()
	}
	last := m.books[len(m.books)-1]
	return last, last.ChapterCount() - 1
}

func (m *multiBook) Title() string  { return fmt.Sprintf("%d files", len(m.books)) }
func (m *multiBook) Author() string { return "" }
func (m *multiBook) Format() string { return "mixed" }

func (m *multiBook) ChapterCount() (n int) {
	for _, b := range m.books {
		n += b.ChapterCount()
	}
	return n
}

func (m *multiBook) ChapterTitle(i int) string {
	b, ch := m.at(i)
	if b.ChapterCount() == 1 {
		return b.Title()
	}
	return b.Title() + ": " + b.ChapterTitle(ch)
}

func (m *multiBook) OpenChapter(i int) (LineReader, error) {
	b, ch := m.at(i)
	return b.OpenChapter(ch)
}

func (m *multiBook) SetSize(w, h int) {
	for _, b := range m.books {
		if s, ok := b.(sizedBook); ok {
			s.SetSize(w, h)
		}
	}
}

func (m *multiBook) Outline(i int) []Line {
	b, ch := m.at(i)
	if o, ok := b.(outlineBook); ok {
		return o.Outline(ch)
	}
	return nil
}

func (m *multiBook) Close() error {
	var errs []error
	for _, b := range m.books {
		errs = append(errs, b.Close())
	}
	return errors.Join(errs...)
}
