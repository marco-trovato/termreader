package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, name, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDetectText(t *testing.T) {
	for _, name := range []string{"a.md", "a.txt", "README"} {
		b, err := Open(writeFile(t, name, "# Hi\n"))
		if err != nil || b.Format() != "Markdown" {
			t.Fatalf("%s: %v %v", name, b, err)
		}
	}
	if _, err := Open(writeFile(t, "a.bin", "\x00\x01\x02")); !errors.Is(err, errUnsupported) {
		t.Fatalf("binary: %v", err)
	}
}

func TestMarkdownInPager(t *testing.T) {
	src := "# Top\n\ntext\n\n- item\n\n> ## Quoted\n\n" + strings.Repeat("filler\n\n", 40) + "## Last\n"
	b := newMarkdownBook("d.md", ".", []byte(src))
	p := newPager(b, 40, 12)
	// All headings are listed before anything has been scrolled.
	if m := p.Marks(); len(m) != 3 || m[0].title != "Top" || !strings.Contains(m[2].title, "Last") {
		t.Fatalf("marks = %+v", m)
	}
	var all []string
	for i := 0; ; i++ {
		s, err := p.lineAt(i)
		if err != nil {
			break
		}
		all = append(all, stripANSI(s))
	}
	joined := strings.Join(all, "\n")
	if !strings.Contains(joined, "\n  • item") || strings.ContainsRune(joined, 0) {
		t.Fatalf("layout lost: %q", joined)
	}
	p.SetSize(30, 12)
	if len(p.Marks()) != 3 {
		t.Fatalf("marks after resize = %+v", p.Marks())
	}
}

func TestHyperlinkWidth(t *testing.T) {
	s := "\x1b]8;;http://x.test/1;0\x1b\\\x1b[4mlink\x1b[0m\x1b]8;;\x1b\\"
	if stripANSI(s) != "link" || visibleWidth(s) != 4 {
		t.Fatalf("strip = %q width = %d", stripANSI(s), visibleWidth(s))
	}
	cut := fit(s, 2)
	if stripANSI(cut) != "li" || !strings.HasSuffix(cut, "\x1b]8;;\x1b\\"+sgrReset) {
		t.Fatalf("fit = %q", cut)
	}
}

func TestMultiBook(t *testing.T) {
	epub, err := Open(writeTestEPUB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	m := &multiBook{[]Book{epub, newMarkdownBook("n.md", ".", []byte("# Note\n\nhaystack two\n"))}}
	defer m.Close()
	if m.ChapterCount() != 3 || m.ChapterTitle(2) != "n.md" {
		t.Fatalf("%d %q", m.ChapterCount(), m.ChapterTitle(2))
	}
	p := newPager(m, 60, 12)
	if ch, _, ok := p.Find("haystack two", 0); !ok || ch != 2 {
		t.Fatalf("find: %d %v", ch, ok)
	}
}
